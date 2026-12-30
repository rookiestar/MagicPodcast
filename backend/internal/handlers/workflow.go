package handlers

import (
	"errors"
	"fmt"
	"magicpodcast/internal/services"
	"net/http"
	"time"

	"magicpodcast/internal/cache"
	"magicpodcast/internal/database"
	"magicpodcast/internal/handlers/dto"
	"magicpodcast/internal/llm"
	"magicpodcast/internal/logger"
	"magicpodcast/internal/middleware"
	"magicpodcast/internal/models"
	"magicpodcast/internal/scheduler"
	"magicpodcast/internal/workflow"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// WorkflowHandler Workflow 处理器
type WorkflowHandler struct {
	executor   *workflow.Executor
	scheduler  *scheduler.Scheduler
	tracker    *workflow.ExecutionTracker
	summarizer workflow.SummarizerInterface
}

// NewWorkflowHandler 创建 Workflow 处理器
func NewWorkflowHandler(executor *workflow.Executor, scheduler *scheduler.Scheduler, summarizer workflow.SummarizerInterface) *WorkflowHandler {
	return &WorkflowHandler{
		executor:   executor,
		scheduler:  scheduler,
		tracker:    workflow.NewExecutionTracker(),
		summarizer: summarizer,
	}
}

// List 获取工作流列表
// @Summary 获取工作流列表
// @Description 获取所有工作流，支持排序和分页；view=summary 时每条附带最近至多 7 次执行摘要 recent_runs（#698），读取失败时以 data.recent_runs_error 标记
// @Tags Workflows
// @Accept json
// @Produce json
// @Param sort_by query string false "排序方式: updated(最近更新，默认), execution(下次执行时间)"
// @Param page query int false "页码（默认1）"
// @Param page_size query int false "每页数量（默认20）"
// @Param view query string false "视图模式: full(默认) 或 summary（附带 recent_runs）"
// @Success 200 {object} map[string]interface{}
// @Router /api/v1/workflows [get]
func (h *WorkflowHandler) List(c *gin.Context) {
	db := database.GetDB()

	// 分页参数（使用辅助函数）
	pagination := ParsePaginationParams(c, 20)
	page := pagination.Page
	pageSize := pagination.PageSize

	// 获取排序参数（默认：updated）
	sortBy := c.DefaultQuery("sort_by", "updated")
	view := c.DefaultQuery("view", "full")
	summaryView := view == "summary"

	cacheKey := fmt.Sprintf("%s:p%d:s%d:%s:%s", cache.NewKeyBuilder().WorkflowList(), page, pageSize, sortBy, view)
	memCache := cache.GetCache()
	if cached, ok := memCache.Get(cacheKey); ok {
		cache.RecordHit()
		cachedResp := copyGinH(cached.(gin.H))
		cachedResp["cached"] = true
		setPrivateCache(c, 60)
		c.JSON(http.StatusOK, cachedResp)
		return
	}
	cache.RecordMiss()

	// 查询总数
	var total int64
	db.Model(&models.Workflow{}).Count(&total)

	// 查询工作流列表（一次性查询所有数据，避免N+1问题）
	var workflows []models.Workflow
	offset := (page - 1) * pageSize

	logger.Debugf("[Workflow] 查询工作流列表: page=%d, pageSize=%d, sortBy=%s, offset=%d", page, pageSize, sortBy, offset)

	// 分步查询以避免N+1问题
	// 1. 查询workflows
	orderClause := h.buildSortOrderClause(sortBy)
	if err := db.Order(orderClause).Limit(pageSize).Offset(offset).Find(&workflows).Error; err != nil {
		logger.Warnf("[Workflow] 查询失败: %v", err)
		middleware.InternalErrorResponseWithCode(c, "INTERNAL_ERROR", "Failed to fetch workflows")
		return
	}

	if !summaryView {
		// 2. 收集所有需要查询的Job IDs
		var jobIDs []uint
		for _, wf := range workflows {
			if wf.LastJobID != nil {
				jobIDs = append(jobIDs, *wf.LastJobID)
			}
		}

		// 3. 一次性查询所有需要的Jobs（从N次查询减少到1次查询）
		var jobs []models.Job
		if len(jobIDs) > 0 {
			if err := db.Where("id IN ?", jobIDs).Find(&jobs).Error; err != nil {
				logger.Warnf("[Workflow] 查询Jobs失败: %v", err)
				// 不中断流程，继续返回workflows
			}
		}

		// 4. 建立Job ID到Job的映射
		jobMap := make(map[uint]*models.Job)
		for i := range jobs {
			jobMap[jobs[i].ID] = &jobs[i]
		}

		// 5. 为每个workflow设置LastJob
		for i := range workflows {
			if workflows[i].LastJobID != nil {
				if job, ok := jobMap[*workflows[i].LastJobID]; ok {
					workflows[i].LastJob = job
				}
			}
		}
	}

	// 6. 批量查询所有workflow的统计数据（优化N+1查询）
	workflowIDs := make([]uint, len(workflows))
	for i, wf := range workflows {
		workflowIDs[i] = wf.ID
	}
	statsMap := h.getBatchWorkflowStats(workflowIDs)

	// 获取订阅节目数（用于ScopeTypeAllSubscribed）
	var subscribedPodcastCount int64
	db.Model(&models.Podcast{}).Where("is_subscribed = ?", true).Count(&subscribedPodcastCount)

	// 转换为响应格式
	response := make([]dto.WorkflowResponse, len(workflows))
	for i, wf := range workflows {
		stats := statsMap[wf.ID]
		response[i] = h.toWorkflowResponseWithStats(&wf, stats, subscribedPodcastCount)
		if summaryView {
			response[i].ScopeConfig = models.ScopeConfig{}
			response[i].RulesConfig = workflowListRulesConfigSummary(wf.RulesConfig)
			response[i].LastJob = nil
		}
	}

	// 7. summary 视图附带每条工作流最近至多 7 次执行摘要（#698）。
	// 一次批量查询完成；读取失败不阻塞列表，降级为 recent_runs_error 标记，
	// 由前端在「最近执行」区域局部展示错误并重试。
	recentRunsError := false
	if summaryView {
		runsMap, err := h.getBatchRecentRuns(workflowIDs, workflowRecentRunsLimit)
		if err != nil {
			logger.Warnf("[Workflow] 批量读取最近执行失败: %v", err)
			recentRunsError = true
		} else {
			for i := range response {
				if runs := runsMap[response[i].ID]; len(runs) > 0 {
					response[i].RecentRuns = runs
				}
			}
		}
	}

	data := gin.H{
		"workflows": response,
		"pagination": gin.H{
			"page":        page,
			"page_size":   pageSize,
			"total":       total,
			"total_pages": (total + int64(pageSize) - 1) / int64(pageSize),
		},
	}
	if recentRunsError {
		data["recent_runs_error"] = true
	}
	resp := gin.H{
		"success": true,
		"data":    data,
	}
	// 读取失败的响应不写入缓存，也禁止浏览器缓存：前端局部重试同 URL
	// 必须真正回源重新读取，否则 max-age 内重试会命中降级响应（#698）。
	if recentRunsError {
		c.Header("Cache-Control", "no-store")
	} else {
		setPrivateCache(c, 60)
	}
	c.JSON(http.StatusOK, resp)
}

// Get 获取单个工作流详情
// @Summary 获取工作流详情
// @Description 根据ID获取工作流详情
// @Tags Workflows
// @Accept json
// @Produce json
// @Param id path int true "工作流ID"
// @Success 200 {object} map[string]interface{}
// @Router /api/v1/workflows/{id} [get]
func (h *WorkflowHandler) Get(c *gin.Context) {
	db := database.GetDB()
	id := c.Param("id")

	var workflow models.Workflow
	if err := db.First(&workflow, id).Error; err != nil {
		middleware.NotFoundResponse(c, "NOT_FOUND", "Workflow not found")
		return
	}

	// 手动加载LastJob
	if workflow.LastJobID != nil {
		var job models.Job
		if err := db.Where("id = ?", *workflow.LastJobID).First(&job).Error; err == nil {
			workflow.LastJob = &job
		}
	}

	middleware.SuccessResponse(c, h.toWorkflowResponse(&workflow))
}

// Create 创建工作流
// @Summary 创建工作流
// @Description 创建新的工作流
// @Tags Workflows
// @Accept json
// @Produce json
// @Param workflow body WorkflowRequest true "工作流信息"
// @Success 201 {object} map[string]interface{}
// @Router /api/v1/workflows [post]
func (h *WorkflowHandler) Create(c *gin.Context) {
	db := database.GetDB()

	var req WorkflowRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		middleware.BadRequestResponse(c, "INVALID_PARAM", err.Error())
		return
	}

	// 验证cron表达式
	if err := models.ValidateCron(req.Schedule); err != nil {
		middleware.BadRequestResponse(c, "INVALID_CRON", err.Error())
		return
	}

	// 验证范围配置
	if err := validateScopeConfig(req.ScopeType, req.ScopeConfig); err != nil {
		middleware.BadRequestResponse(c, "INVALID_SCOPE", err.Error())
		return
	}

	// 验证规则配置（包括LLM参数）
	logger.Debugf("[Create] Received LLM config: enabled=%v, max_episodes=%d, model=%s",
		req.RulesConfig.LLMEnabled,
		req.RulesConfig.LLMMaxEpisodes,
		req.RulesConfig.LLMModel)

	if err := validateRulesConfig(req.RulesConfig); err != nil {
		middleware.BadRequestResponse(c, "INVALID_RULES", err.Error())
		return
	}
	workflow := models.Workflow{
		Name:              req.Name,
		Description:       req.Description,
		Schedule:          req.Schedule,
		ScopeType:         req.ScopeType,
		ScopeConfig:       req.ScopeConfig,
		RulesConfig:       req.RulesConfig,
		IsEnabled:         req.IsEnabled,
		PublishToHomepage: true,
		ReportType:        string(models.InferHomepageReportType(req.Schedule)),
	}

	// 使用 Omit 避免 GORM 的 RETURNING 问题，并手动设置时间
	now := time.Now()
	workflow.CreatedAt = now
	workflow.UpdatedAt = now

	// 计算并设置下次执行时间
	if workflow.IsEnabled && workflow.Schedule != "" {
		nextRun, err := workflow.GetNextRunTime()
		if err == nil {
			workflow.NextRunAt = &nextRun
			logger.Infof("📅 新建工作流下次执行时间 [ID=%d]: %s", workflow.ID, nextRun.Format("2006-01-02 15:04:05"))
		} else {
			logger.Infof("⚠️  计算下次执行时间失败 [ID=%d]: %v", workflow.ID, err)
		}
	}

	if err := saveWorkflowWithHistory(db, nil, &workflow, func(tx *gorm.DB) error {
		return tx.Omit("LastJob", "Jobs").Create(&workflow).Error
	}); err != nil {
		middleware.InternalErrorResponseWithCode(c, "INTERNAL_ERROR", "Failed to create workflow")
		return
	}
	cache.InvalidateWorkflowList()
	// 工作流范围变化影响节目覆盖筛选结果（#419），需同步失效列表缓存。
	cache.InvalidatePodcastList()

	// 如果工作流启用且配置了 schedule,注册到调度器
	if workflow.IsEnabled && workflow.Schedule != "" {
		if err := h.scheduler.AddWorkflow(&workflow); err != nil {
			logger.Infof("⚠️  注册工作流到调度器失败 [ID=%d]: %v", workflow.ID, err)
			// 不返回错误,因为工作流已经创建成功,只是调度注册失败
		} else {
			logger.Infof("✅ 工作流已注册到调度器 [ID=%d, Schedule=%s]", workflow.ID, workflow.Schedule)
		}
	}

	middleware.CreatedResponse(c, h.toWorkflowResponse(&workflow))
}

// Update 更新工作流
// @Summary 更新工作流
// @Description 更新工作流信息
// @Tags Workflows
// @Accept json
// @Produce json
// @Param id path int true "工作流ID"
// @Param workflow body WorkflowRequest true "工作流信息"
// @Success 200 {object} map[string]interface{}
// @Router /api/v1/workflows/{id} [put]
func (h *WorkflowHandler) Update(c *gin.Context) {
	db := database.GetDB()
	id := c.Param("id")

	var workflow models.Workflow
	if err := db.First(&workflow, id).Error; err != nil {
		middleware.NotFoundResponse(c, "NOT_FOUND", "Workflow not found")
		return
	}

	var req WorkflowRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		middleware.BadRequestResponse(c, "INVALID_PARAM", err.Error())
		return
	}
	if !middleware.RequireConfirmationText(
		c,
		req.ConfirmationText,
		fmt.Sprintf("UPDATE WORKFLOW %s", id),
		fmt.Sprintf("覆盖工作流 %q 的范围、规则和调度配置", workflow.Name),
	) {
		return
	}

	// 覆盖入口（#462）：记录编辑前的范围与启用状态，用于计算本次变化
	// 新增覆盖了哪些节目。
	oldWorkflow := workflow

	// 验证cron表达式
	if err := models.ValidateCron(req.Schedule); err != nil {
		middleware.BadRequestResponse(c, "INVALID_CRON", err.Error())
		return
	}

	// 验证范围配置
	logger.Debugf("[Update] Workflow ID=%d, scope_type=%s, scope_config=%+v",
		workflow.ID, req.ScopeType, req.ScopeConfig)

	if req.ScopeType == "specific_podcasts" {
		oldCount := len(workflow.ScopeConfig.PodcastIDs)
		newCount := len(req.ScopeConfig.PodcastIDs)
		logger.Debugf("[Update] specific_podcasts: 旧=%d个播客, 新=%d个播客", oldCount, newCount)
		if newCount == 0 {
			logger.Warnf("[Update] podcast_ids为空，将覆盖原有数据")
		} else if newCount < oldCount/2 {
			logger.Warnf("[Update] podcast_ids大幅减少 (%d -> %d)，可能是数据丢失", oldCount, newCount)
		}
	}

	if err := validateScopeConfig(req.ScopeType, req.ScopeConfig); err != nil {
		middleware.BadRequestResponse(c, "INVALID_SCOPE", err.Error())
		return
	}

	// 验证规则配置（包括LLM参数）
	logger.Debugf("[Update] Received LLM config: enabled=%v, max_episodes=%d, model=%s",
		req.RulesConfig.LLMEnabled,
		req.RulesConfig.LLMMaxEpisodes,
		req.RulesConfig.LLMModel)

	if err := validateRulesConfig(req.RulesConfig); err != nil {
		middleware.BadRequestResponse(c, "INVALID_RULES", err.Error())
		return
	}
	workflow.Name = req.Name
	workflow.Description = req.Description
	scheduleChanged := workflow.Schedule != req.Schedule || workflow.IsEnabled != req.IsEnabled
	workflow.Schedule = req.Schedule
	workflow.ScopeType = req.ScopeType
	workflow.ScopeConfig = req.ScopeConfig

	logger.Debugf("[Update] Original RulesConfig from DB: %+v", workflow.RulesConfig)
	logger.Debugf("[Update] New RulesConfig from request: %+v", req.RulesConfig)

	workflow.RulesConfig = req.RulesConfig

	logger.Debugf("[Update] Workflow RulesConfig after assignment: %+v", workflow.RulesConfig)

	workflow.IsEnabled = req.IsEnabled
	workflow.PublishToHomepage = true
	workflow.ReportType = string(models.InferHomepageReportType(req.Schedule))

	// 如果工作流启用且配置了schedule，计算并更新下次执行时间
	if scheduleChanged && workflow.IsEnabled && workflow.Schedule != "" {
		nextRun, err := workflow.GetNextRunTime()
		if err == nil {
			workflow.NextRunAt = &nextRun
			logger.Infof("📅 更新工作流下次执行时间 [ID=%d]: %s", workflow.ID, nextRun.Format("2006-01-02 15:04:05"))
		} else {
			logger.Infof("⚠️  计算下次执行时间失败 [ID=%d]: %v", workflow.ID, err)
		}
	}

	// 使用Updates而不是Save，明确指定要更新的字段
	updates := map[string]interface{}{
		"name":                workflow.Name,
		"description":         workflow.Description,
		"schedule":            workflow.Schedule,
		"scope_type":          workflow.ScopeType,
		"scope_config":        workflow.ScopeConfig,
		"rules_config":        workflow.RulesConfig,
		"is_enabled":          workflow.IsEnabled,
		"publish_to_homepage": true,
		"report_type":         workflow.ReportType,
	}

	if scheduleChanged {
		changedAt := time.Now().UTC()
		workflow.ScheduleSince = &changedAt
		updates["schedule_since"] = changedAt
		if !workflow.IsEnabled {
			workflow.NextRunAt = nil
			updates["next_run_at"] = nil
		}
	}
	if scheduleChanged && workflow.NextRunAt != nil {
		updates["next_run_at"] = workflow.NextRunAt
	}

	if err := saveWorkflowWithHistory(db, &oldWorkflow, &workflow, func(tx *gorm.DB) error {
		return tx.Model(&models.Workflow{}).Where("id = ?", workflow.ID).Updates(updates).Error
	}); err != nil {
		middleware.InternalErrorResponseWithCode(c, "INTERNAL_ERROR", "Failed to update workflow")
		return
	}
	cache.InvalidateWorkflowDetail(workflow.ID)
	// 范围配置变化影响节目覆盖筛选结果（#419）。
	cache.InvalidatePodcastList()

	// 重新加载调度器以应用更新
	if err := h.scheduler.Reload(); err != nil {
		logger.Infof("⚠️  重新加载调度器失败 [ID=%d]: %v", workflow.ID, err)
		// 不返回错误，因为工作流已经更新成功
	}

	middleware.SuccessResponse(c, h.toWorkflowResponse(&workflow))
}

// Delete 删除工作流
// @Summary 删除工作流
// @Description 删除工作流（软删除）
// @Tags Workflows
// @Accept json
// @Produce json
// @Param id path int true "工作流ID"
// @Success 200 {object} map[string]interface{}
// @Router /api/v1/workflows/{id} [delete]
func (h *WorkflowHandler) Delete(c *gin.Context) {
	db := database.GetDB()
	id := c.Param("id")

	var workflow models.Workflow
	if err := db.First(&workflow, id).Error; err != nil {
		middleware.NotFoundResponse(c, "NOT_FOUND", "Workflow not found")
		return
	}

	var req middleware.ConfirmationRequest
	_ = c.ShouldBindJSON(&req)
	if !middleware.RequireConfirmationText(
		c,
		req.ConfirmationText,
		fmt.Sprintf("DELETE WORKFLOW %s", id),
		fmt.Sprintf("删除工作流 %q及其关联的执行入口，此操作不可恢复", workflow.Name),
	) {
		return
	}

	if err := db.Delete(&workflow).Error; err != nil {
		middleware.InternalErrorResponseWithCode(c, "INTERNAL_ERROR", "Failed to delete workflow")
		return
	}
	cache.InvalidateWorkflowDetail(workflow.ID)
	// 删除工作流释放覆盖关系，影响节目覆盖筛选结果（#419）。
	cache.InvalidatePodcastList()

	middleware.SuccessResponse(c, gin.H{"message": "Workflow deleted successfully"})
}

// Toggle 启用/禁用工作流
// @Summary 启用/禁用工作流
// @Description 切换工作流的启用状态
// @Tags Workflows
// @Accept json
// @Produce json
// @Param id path int true "工作流ID"
// @Success 200 {object} map[string]interface{}
// @Router /api/v1/workflows/{id}/toggle [post]
func (h *WorkflowHandler) Toggle(c *gin.Context) {
	db := database.GetDB()
	id := c.Param("id")

	var workflow models.Workflow
	if err := db.First(&workflow, id).Error; err != nil {
		middleware.NotFoundResponse(c, "NOT_FOUND", "Workflow not found")
		return
	}

	oldWorkflow := workflow
	workflow.IsEnabled = !workflow.IsEnabled
	changedAt := time.Now().UTC()
	workflow.ScheduleSince = &changedAt
	if !workflow.IsEnabled {
		workflow.NextRunAt = nil
	}

	// 如果启用工作流且配置了schedule，计算并更新下次执行时间
	if workflow.IsEnabled && workflow.Schedule != "" {
		nextRun, err := workflow.GetNextRunTime()
		if err == nil {
			workflow.NextRunAt = &nextRun
			logger.Infof("📅 更新工作流下次执行时间 [ID=%d]: %s", workflow.ID, nextRun.Format("2006-01-02 15:04:05"))
		} else {
			logger.Infof("⚠️  计算下次执行时间失败 [ID=%d]: %v", workflow.ID, err)
		}
	}

	if err := saveWorkflowWithHistory(db, &oldWorkflow, &workflow, func(tx *gorm.DB) error {
		return tx.Save(&workflow).Error
	}); err != nil {
		middleware.InternalErrorResponseWithCode(c, "INTERNAL_ERROR", "Failed to toggle workflow")
		return
	}
	cache.InvalidateWorkflowDetail(workflow.ID)

	// 重新加载调度器以应用更新
	if err := h.scheduler.Reload(); err != nil {
		logger.Infof("⚠️  重新加载调度器失败 [ID=%d]: %v", workflow.ID, err)
		// 不返回错误，因为工作流已经更新成功
	}

	middleware.SuccessResponse(c, h.toWorkflowResponse(&workflow))
}

// ListJobs 获取工作流的执行历史
// @Summary 获取工作流执行历史
// @Description 获取指定工作流的所有执行记录
// @Tags Workflows
// @Accept json
// @Produce json
// @Param id path int true "工作流ID"
// @Param page query int false "页码（默认1）"
// @Param page_size query int false "每页数量（默认20）"
// @Param view query string false "视图模式：full 或 summary（默认full）"
// @Success 200 {object} map[string]interface{}
// @Router /api/v1/workflows/{id}/jobs [get]
func (h *WorkflowHandler) ListJobs(c *gin.Context) {
	db := database.GetDB()
	id := c.Param("id")
	isSummaryView := c.DefaultQuery("view", "full") == "summary"

	// 验证工作流是否存在
	var workflow models.Workflow
	if err := db.First(&workflow, id).Error; err != nil {
		middleware.NotFoundResponse(c, "NOT_FOUND", "Workflow not found")
		return
	}

	// 分页参数（使用辅助函数）
	pagination := ParsePaginationParams(c, 20)
	page := pagination.Page
	pageSize := pagination.PageSize

	// 查询总数
	var total int64
	db.Model(&models.Job{}).Where("workflow_id = ?", id).Count(&total)

	// 查询任务列表
	var jobs []models.Job
	offset := (page - 1) * pageSize
	if err := db.Where("workflow_id = ?", id).Order("created_at DESC").Limit(pageSize).Offset(offset).Find(&jobs).Error; err != nil {
		middleware.InternalErrorResponseWithCode(c, "INTERNAL_ERROR", "Failed to fetch jobs")
		return
	}

	// 批量查询所有 Job 的 Report（优化 N+1 查询）
	jobIDs := make([]uint, len(jobs))
	for i, job := range jobs {
		jobIDs[i] = job.ID
	}
	reportMap := h.getBatchReports(jobIDs, !isSummaryView)

	// 转换为响应格式
	coverage, err := services.ReportCoverageByJob(db, jobIDs)
	if err != nil {
		middleware.InternalErrorResponseWithCode(c, "INTERNAL_ERROR", "读取报告进度失败")
		return
	}
	response := make([]dto.JobResponse, len(jobs))
	for i, job := range jobs {
		response[i] = h.toJobResponseWithReport(&job, reportMap[job.ID])
		response[i].Coverage = coverage[job.ID]
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"jobs": response,
			"pagination": gin.H{
				"page":        page,
				"page_size":   pageSize,
				"total":       total,
				"total_pages": (total + int64(pageSize) - 1) / int64(pageSize),
			},
		},
	})
}

// GetJob 获取单个任务详情
// @Summary 获取任务详情
// @Description 根据ID获取任务详情
// @Tags Workflows
// @Accept json
// @Produce json
// @Param id path int true "任务ID"
// @Success 200 {object} map[string]interface{}
// @Router /api/v1/jobs/{id} [get]
func (h *WorkflowHandler) GetJob(c *gin.Context) {
	db := database.GetDB()
	id := c.Param("id")

	var job models.Job
	if err := db.Preload("Executions").First(&job, id).Error; err != nil {
		middleware.NotFoundResponse(c, "NOT_FOUND", "Job not found")
		return
	}

	response := h.toJobResponse(&job)
	coverage, err := services.ReportCoverageByJob(db, []uint{job.ID})
	if err != nil {
		middleware.InternalErrorResponseWithCode(c, "INTERNAL_ERROR", "读取报告进度失败")
		return
	}
	response.Coverage = coverage[job.ID]

	middleware.SuccessResponse(c, response)
}

// CompensateFailedFeeds starts a linked 10-minute batch that only retries
// podcasts whose final result on a partial Job failed (#40/#44). Requires confirmation.
// @Router /api/v1/jobs/{id}/compensate-failed [post]
func (h *WorkflowHandler) CompensateFailedFeeds(c *gin.Context) {
	db := database.GetDB()
	id := c.Param("id")
	var confirmation middleware.ConfirmationRequest
	_ = c.ShouldBindJSON(&confirmation)

	var source models.Job
	if err := db.First(&source, id).Error; err != nil {
		middleware.NotFoundResponse(c, "NOT_FOUND", "Job not found")
		return
	}
	if err := workflow.ValidateCompensationSource(&source); err != nil {
		if errors.Is(err, workflow.ErrCompensationAlreadyExists) {
			middleware.ConflictResponse(c, "COMPENSATION_EXISTS", "该 partial Job 已有补偿任务")
			return
		}
		middleware.BadRequestResponse(c, "COMPENSATION_NOT_ALLOWED", err.Error())
		return
	}
	if !middleware.RequireConfirmationText(
		c,
		confirmation.ConfirmationText,
		fmt.Sprintf("RETRY FAILED FEEDS JOB %s", id),
		fmt.Sprintf("仅为 Job #%s 中最终失败的 Feed 启动新的 10 分钟补偿批次，不会覆盖原 Job 或已有报告", id),
	) {
		return
	}
	if h.executor == nil {
		middleware.InternalErrorResponseWithCode(c, "INTERNAL_ERROR", "executor unavailable")
		return
	}

	// Prevent overlapping workflow runs via tracker when available.
	if h.tracker != nil {
		ctx, started := h.tracker.TryStart(source.WorkflowID, 30*time.Minute)
		if !started {
			middleware.ConflictResponse(c, "JOB_RUNNING", "该工作流正在执行中，请等待当前任务完成")
			return
		}
		go func() {
			defer h.tracker.Complete(source.WorkflowID)
			job, err := h.executor.ExecuteCompensation(ctx, source.ID)
			if err != nil {
				logger.Infof("❌ 补偿批次失败 [SourceJobID=%d]: %v", source.ID, err)
			} else if job != nil {
				logger.Infof("✅ 补偿批次完成 [SourceJobID=%d, CompJobID=%d]", source.ID, job.ID)
			}
		}()
		c.JSON(http.StatusAccepted, gin.H{
			"success": true,
			"message": "已启动「仅重试失败 Feed」补偿批次",
			"data": gin.H{
				"source_job_id": source.ID,
				"triggered_by":  "compensation",
			},
		})
		return
	}

	job, err := h.executor.ExecuteCompensation(c.Request.Context(), source.ID)
	if err != nil {
		middleware.BadRequestResponse(c, "COMPENSATION_FAILED", err.Error())
		return
	}
	middleware.SuccessResponse(c, h.toJobResponse(job))
}

// GetJobReport 获取Job的报告
// @Summary 获取Job报告
// @Description 获取指定Job的执行报告（Markdown格式）
// @Tags Workflows
// @Accept json
// @Produce json
// @Param id path int true "Job ID"
// @Success 200 {object} map[string]interface{}
// @Router /api/v1/jobs/{id}/report [get]
func (h *WorkflowHandler) GetJobReport(c *gin.Context) {
	db := database.GetDB()
	id := c.Param("id")

	// 查找报告
	var report models.Report
	var output gin.H
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("job_id=?", id).First(&report).Error; err != nil {
			return err
		}
		coverage, err := services.ReportCoverageByJob(tx, []uint{report.JobID})
		if err != nil {
			return err
		}
		output = workflowReportResponse(&report)
		output["coverage"] = coverage[report.JobID]
		return nil
	})
	if err == gorm.ErrRecordNotFound {
		middleware.NotFoundResponse(c, "REPORT_NOT_FOUND", "报告不存在或尚未生成")
		return
	}
	if err != nil {
		middleware.InternalErrorResponseWithCode(c, "INTERNAL_ERROR", "读取报告失败")
		return
	}
	c.Header("Cache-Control", "no-store")
	middleware.SuccessResponse(c, output)
}

// RegenerateLLMSummary 重新生成LLM摘要
// @Summary 重新生成LLM摘要
// @Description 为报告重新生成AI智能摘要
// @Tags Workflows
// @Accept json
// @Produce json
// @Param id path int true "Job ID"
// @Success 200 {object} map[string]interface{}
// @Router /api/v1/jobs/{id}/regenerate-llm [post]
func (h *WorkflowHandler) RegenerateLLMSummary(c *gin.Context) {
	db := database.GetDB()
	jobID := c.Param("id")
	var request struct {
		middleware.ConfirmationRequest
		RebuildEpisodes     bool   `json:"rebuild_episodes"`
		Preview             bool   `json:"preview"`
		RecoveredEpisodeIDs []uint `json:"recovered_episode_ids"`
	}
	_ = c.ShouldBindJSON(&request)

	if h.summarizer == nil && !request.RebuildEpisodes {
		middleware.ServiceUnavailableResponse(c, "LLM_NOT_CONFIGURED", "LLM服务未配置，请先配置LLM相关设置")
		return
	}

	// 1. 获取Job
	var job models.Job
	if err := db.Preload("Workflow").First(&job, jobID).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			middleware.NotFoundResponse(c, "JOB_NOT_FOUND", "任务不存在")
			return
		}
		middleware.InternalErrorResponseWithCode(c, "INTERNAL_ERROR", "Failed to fetch job")
		return
	}

	// 2. 获取Report
	var report models.Report
	if err := db.Where("job_id = ?", jobID).First(&report).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			middleware.NotFoundResponse(c, "REPORT_NOT_FOUND", "报告不存在，请先执行工作流生成报告")
			return
		}
		middleware.InternalErrorResponseWithCode(c, "INTERNAL_ERROR", "Failed to fetch report")
		return
	}

	generator := workflow.NewReportGenerator(db, h.summarizer)

	// 历史修正预览（#756 §01）：只读，不写库、不调用摘要服务，无需确认。
	if request.Preview {
		if !request.RebuildEpisodes {
			middleware.BadRequestResponse(c, "PREVIEW_REQUIRES_REBUILD", "预览仅支持 rebuild_episodes 请求")
			return
		}
		preview, err := generator.PreviewStoredReportRebuild(&job, &report, request.RecoveredEpisodeIDs...)
		if err != nil {
			logger.Errorf("Failed to preview stored report rebuild [JobID=%s]: %v", jobID, err)
			middleware.BadRequestResponse(c, "REPORT_REBUILD_PREVIEW_FAILED", err.Error())
			return
		}
		c.JSON(http.StatusOK, gin.H{"success": true, "preview": preview})
		return
	}

	confirmationText := fmt.Sprintf("REGENERATE LLM %s", jobID)
	impact := fmt.Sprintf("为报告 %q 再次调用 LLM 并覆盖摘要内容，可能产生费用", report.Title)
	if request.RebuildEpisodes {
		confirmationText = fmt.Sprintf("REBUILD REPORT %s", jobID)
		impact = fmt.Sprintf("按原有时间窗口核对报告 %q 的单集并重建报告，可能产生摘要费用", report.Title)
	}
	if !middleware.RequireConfirmationText(c, request.ConfirmationText, confirmationText, impact) {
		return
	}

	if db.Migrator().HasTable(&models.ReportRevision{}) {
		var head models.ReportRevision
		if err := db.Select("summary_state").Where("report_id=?", report.ID).Order("version desc").Limit(1).Find(&head).Error; err != nil {
			middleware.InternalErrorResponseWithCode(c, "DATABASE_ERROR", "无法核对本版摘要")
			return
		}
		if head.SummaryState == "pending" || head.SummaryState == "uncertain" {
			c.JSON(http.StatusConflict, gin.H{"success": false, "error": gin.H{"code": "SUMMARY_UNRESOLVED", "message": "本版摘要尚待核实，请先确认处理结果"}})
			return
		}
	}
	owner := fmt.Sprintf("%s-%d", workflow.GenerationInstanceID(), time.Now().UnixNano())
	claimed, claimErr := workflow.ClaimReportVersion(db, report.ID, report.UpdatedAt, owner)
	if claimErr != nil {
		logger.Errorf("Failed to claim summary attempt [JobID=%s]: %v", jobID, claimErr)
		middleware.InternalErrorResponseWithCode(c, "INTERNAL_ERROR", "登记摘要生成失败")
		return
	}
	if !claimed {
		middleware.ConflictResponse(c, "SUMMARY_GENERATION_IN_PROGRESS", "该报告已有摘要生成进行中，请稍后再试")
		return
	}

	if request.RebuildEpisodes {
		defer workflow.ReleaseSummaryAttempt(db, report.ID, owner)
		report.LLMAttemptInstance = owner
		updated, err := generator.RebuildStoredReport(c.Request.Context(), &job, &report, request.RecoveredEpisodeIDs...)
		if err != nil {
			logger.Errorf("Failed to rebuild stored report [JobID=%s]: %v", jobID, err)
			middleware.InternalErrorResponseWithCode(c, "REPORT_REBUILD_FAILED", "报告重建失败，原报告已保留")
			return
		}
		c.JSON(http.StatusOK, gin.H{"success": true, "updated": updated, "data": workflowReportResponse(&report)})
		return
	}

	reportData, err := generator.StoredReportSummaryEpisodes(&job, &report)
	if err != nil {
		logger.Errorf("Failed to read report episodes [JobID=%s]: %v", jobID, err)
		workflow.ReleaseSummaryAttempt(db, report.ID, owner)
		middleware.InternalErrorResponseWithCode(c, "INTERNAL_ERROR", "读取报告单集失败")
		return
	}

	if len(reportData) == 0 {
		workflow.ReleaseSummaryAttempt(db, report.ID, owner)
		middleware.BadRequestResponse(c, "NO_DATA", "没有可用于生成摘要的单集数据")
		return
	}

	// 5. 调用summarizer重新生成摘要
	workflowConfig := job.Workflow
	options := llm.SummaryOptions{
		MaxEpisodes: workflowConfig.RulesConfig.LLMMaxEpisodes,
		Temperature: workflowConfig.RulesConfig.LLMTemperature,
		MaxTokens:   workflowConfig.RulesConfig.LLMMaxTokens,
		Model:       workflowConfig.RulesConfig.LLMModel,
	}

	result, genErr := h.summarizer.GenerateForReport(
		c.Request.Context(),
		workflow.ConvertToLLMReportData(reportData),
		workflowConfig.Name,
		workflowConfig.RulesConfig.LLMUserPrompt,
		options,
	)

	// 结果与在途标记清除同次保存生效；保存失败时标记保留为「结果待核实」，
	// 由下一次显式重试接管（#756 §02）。
	workflow.ApplyLLMOutcomeWithCoverage(&report, generator.CountReportEpisodes(reportData), result, genErr, true)
	report.LLMAttemptStartedAt = nil
	report.LLMAttemptInstance = ""

	saved := db.Model(&models.Report{}).Where("id=? AND updated_at=? AND llm_attempt_instance=?", report.ID, report.UpdatedAt, owner).Select("Content", "LLMSummary", "LLMModelUsed", "LLMTokensUsed", "LLMError", "LLMErrorKind", "LLMSummaryTotal", "LLMSummaryCovered", "LLMCoverageLimited", "LLMAttempts", "LLMAttemptTokens", "LLMAttemptStartedAt", "LLMAttemptInstance", "UpdatedAt").Updates(&report)
	if saved.Error == nil && saved.RowsAffected != 1 {
		workflow.ReleaseSummaryAttempt(db, report.ID, owner)
		middleware.ConflictResponse(c, "REPORT_CHANGED", "报告已更新，保留最新版本")
		return
	}
	if saveErr := saved.Error; saveErr != nil {
		logger.Errorf("Failed to update report: %v", saveErr)
		middleware.InternalErrorResponseWithCode(c, "INTERNAL_ERROR", "Failed to update report")
		return
	}

	if genErr != nil {
		logger.Errorf("Failed to regenerate LLM summary [JobID=%s]: %v", jobID, genErr)
		middleware.InternalErrorResponseWithCode(c, "LLM_ERROR", fmt.Sprintf("LLM摘要生成失败: %v", genErr))
		return
	}

	logger.Infof("✅ LLM摘要重新生成成功 [JobID=%s, Tokens=%d]", jobID, report.LLMTokensUsed)

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "LLM摘要重新生成成功",
		"data":    workflowReportResponse(&report),
	})
}

// Trigger 手动触发工作流
// @Summary 手动触发工作流
// @Description 立即执行工作流
// @Tags Workflows
// @Accept json
// @Produce json
// @Param id path int true "工作流ID"
// @Success 200 {object} map[string]interface{}
// @Router /api/v1/workflows/{id}/trigger [post]
func (h *WorkflowHandler) Trigger(c *gin.Context) {
	db := database.GetDB()
	id := c.Param("id")
	var confirmation middleware.ConfirmationRequest
	_ = c.ShouldBindJSON(&confirmation)

	var workflow models.Workflow
	if err := db.First(&workflow, id).Error; err != nil {
		logger.Infof("Failed to load workflow %s: %v", id, err)
		middleware.NotFoundResponse(c, "NOT_FOUND", "工作流不存在")
		return
	}

	// 检查工作流是否启用
	if !workflow.IsEnabled {
		middleware.BadRequestResponse(c, "WORKFLOW_DISABLED", "工作流未启用，请先启用后再执行")
		return
	}
	if !middleware.RequireConfirmationText(
		c,
		confirmation.ConfirmationText,
		fmt.Sprintf("RUN WORKFLOW %s", id),
		fmt.Sprintf("立即执行工作流 %q，可能抓取网络内容、写入数据库并调用 LLM", workflow.Name),
	) {
		return
	}

	// 使用ExecutionTracker检查是否已有任务在运行
	// 超时时间设置为30分钟
	ctx, started := h.tracker.TryStart(workflow.ID, 30*time.Minute)
	if !started {
		logger.Infof("⚠️  工作流已在执行中 [WorkflowID=%d]", workflow.ID)
		middleware.ConflictResponse(c, "JOB_RUNNING", "该工作流正在执行中，请等待当前任务完成")
		return
	}

	// 异步执行工作流（避免阻塞HTTP请求）
	go func() {
		// 确保执行完成后清理跟踪器
		defer h.tracker.Complete(workflow.ID)

		job, err := h.executor.Execute(ctx, &workflow, "manual")
		if err != nil {
			logger.Infof("❌ 工作流执行失败 [WorkflowID=%d]: %v", workflow.ID, err)
		} else {
			logger.Infof("✅ 工作流执行完成 [WorkflowID=%d, JobID=%d]", workflow.ID, job.ID)
		}
	}()

	// 立即返回202 Accepted，告知用户已开始执行
	c.JSON(http.StatusAccepted, gin.H{
		"success": true,
		"message": "工作流已开始执行，请在执行历史中查看进度",
		"data": gin.H{
			"workflow_id":   workflow.ID,
			"workflow_name": workflow.Name,
			"triggered_by":  "manual",
			"hint":          "使用 GET /api/v1/workflows/:id/jobs 查看执行进度",
		},
	})
}

// WorkflowRequest 创建/更新工作流请求结构
type WorkflowRequest struct {
	Name              string                   `json:"name" binding:"required,min=1,max=200"`
	Description       string                   `json:"description"`
	Schedule          string                   `json:"schedule" binding:"required"`
	ScopeType         models.WorkflowScopeType `json:"scope_type" binding:"required"`
	ScopeConfig       models.ScopeConfig       `json:"scope_config"`
	RulesConfig       models.RulesConfig       `json:"rules_config"`
	IsEnabled         bool                     `json:"is_enabled"`
	PublishToHomepage bool                     `json:"publish_to_homepage"`
	ReportType        string                   `json:"report_type"`
	ConfirmationText  string                   `json:"confirmation_text,omitempty"`
}

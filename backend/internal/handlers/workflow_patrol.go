package handlers

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"magicpodcast/internal/database"
	"magicpodcast/internal/logger"
	"magicpodcast/internal/middleware"
	"magicpodcast/internal/models"
	"magicpodcast/internal/workflow"

	"github.com/gin-gonic/gin"
)

// ListPatrolFindings 工作流巡检结果列表（#756 §04）：管理页集中展示
// 异常、实际影响、判定原因、最近动作与时间，供打开对应任务或报告。
// @Summary 获取工作流巡检结果
// @Description 按状态列出每日巡检的合并异常记录
// @Tags Workflows
// @Produce json
// @Param status query string false "open | archived（默认 open）"
// @Param limit query int false "返回条数（默认 50，上限 200）"
// @Success 200 {object} map[string]interface{}
// @Router /api/v1/workflows/patrol/findings [get]
func (h *WorkflowHandler) ListPatrolFindings(c *gin.Context) {
	db := database.GetDB()
	if c.Query("view") == "cycles" {
		id, idErr := strconv.ParseUint(c.DefaultQuery("workflow", "0"), 10, 32)
		from, fromErr := time.Parse(time.RFC3339, c.DefaultQuery("from", "0001-01-01T00:00:00Z"))
		until, untilErr := time.Parse(time.RFC3339, c.DefaultQuery("until", "0001-01-01T00:00:00Z"))
		if idErr != nil || fromErr != nil || untilErr != nil || (!until.IsZero() && from.After(until)) {
			middleware.BadRequestResponse(c, "INVALID_RANGE", "工作流或日期格式错误")
			return
		}
		page, err := workflow.ReadCycleHistory(db.WithContext(c.Request.Context()), uint(id), from, until, time.Now(), c.Query("history") == "1")
		if err == workflow.ErrCycleRange {
			middleware.BadRequestResponse(c, "INVALID_RANGE", err.Error())
			return
		}
		if err != nil {
			middleware.InternalErrorResponseWithCode(c, "INTERNAL_ERROR", "巡检进度或排期无法读取，请核实")
			return
		}
		c.JSON(http.StatusOK, gin.H{"success": true, "data": page})
		return
	}
	status := c.DefaultQuery("status", models.PatrolStatusOpen)
	if status != models.PatrolStatusOpen && status != models.PatrolStatusArchived {
		middleware.BadRequestResponse(c, "INVALID_STATUS", "status 仅支持 open 或 archived")
		return
	}
	limit := 50
	if parsed, err := strconv.Atoi(c.DefaultQuery("limit", "50")); err == nil && parsed > 0 && parsed <= 200 {
		limit = parsed
	}

	if c.Query("view") == "review" {
		result, err := patrolReview(db.WithContext(c.Request.Context()), c.Query("after"), limit, c.Query("preview") == "1")
		if err != nil {
			middleware.InternalErrorResponseWithCode(c, "INTERNAL_ERROR", "巡检记录读取失败")
			return
		}
		c.JSON(http.StatusOK, gin.H{"success": true, "data": result})
		return
	}
	var rows []models.WorkflowPatrolFinding
	if err := db.Where("status = ? AND deleted_at IS NULL", status).
		Order("last_seen_at DESC,id DESC").Limit(limit).Find(&rows).Error; err != nil {
		middleware.InternalErrorResponseWithCode(c, "INTERNAL_ERROR", "Failed to load patrol findings")
		return
	}

	items := make([]gin.H, 0, len(rows))
	for i := range rows {
		row := &rows[i]
		item := gin.H{
			"id":            row.ID,
			"workflow_id":   row.WorkflowID,
			"cycle_key":     row.CycleKey,
			"kind":          row.Kind,
			"kind_label":    models.PatrolFindingLabel(row.Kind),
			"object_key":    row.ObjectKey,
			"status":        row.Status,
			"impact":        row.Impact,
			"reason":        row.Reason,
			"last_action":   row.LastAction,
			"manual_hint":   row.ManualHint,
			"occurrences":   row.Occurrences,
			"first_seen_at": row.FirstSeenAt,
			"last_seen_at":  row.LastSeenAt,
		}
		if row.ResolvedAt != nil {
			item["resolved_at"] = row.ResolvedAt
		}
		// 可追溯入口：对象键里带任务/报告编号时直接给出跳转目标。
		if _, jobPart, found := strings.Cut(row.ObjectKey, "/job:"); found {
			if jobID, e := strconv.ParseUint(jobPart, 10, 64); e == nil {
				item["job_id"] = jobID
			}
		}
		if jobID, ok := objectKeyID(row.ObjectKey, "job:"); ok {
			item["job_id"] = jobID
		}
		if reportID, ok := objectKeyID(row.ObjectKey, "report:"); ok {
			item["report_id"] = reportID
			var report models.Report
			if err := db.Select("job_id").Where("id = ?", reportID).First(&report).Error; err == nil {
				item["job_id"] = report.JobID
			}
		}
		items = append(items, item)
	}

	// 巡检自身失败可见：workflow_id=0 的失败记录单独提示。
	var patrolFailures int64
	db.Model(&models.WorkflowPatrolFinding{}).
		Where("workflow_id = 0 AND status = ? AND deleted_at IS NULL", models.PatrolStatusOpen).
		Count(&patrolFailures)

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"items":           items,
			"patrol_failures": patrolFailures,
			"checked_at":      time.Now().UTC(),
		},
	})
}

func objectKeyID(objectKey, prefix string) (uint, bool) {
	if len(objectKey) <= len(prefix) || objectKey[:len(prefix)] != prefix {
		return 0, false
	}
	rest := objectKey[len(prefix):]
	for i := 0; i < len(rest); i++ {
		if rest[i] == '/' || rest[i] == ',' {
			rest = rest[:i]
			break
		}
	}
	id, err := strconv.ParseUint(rest, 10, 64)
	if err != nil || id == 0 {
		return 0, false
	}
	return uint(id), true
}

// RunPatrolNow 立即执行一次巡检（观察与安全归档，无外发/计费动作）。
// @Summary 立即执行工作流巡检
// @Tags Workflows
// @Success 200 {object} map[string]interface{}
// @Router /api/v1/workflows/patrol/run [post]
func (h *WorkflowHandler) RunPatrolNow(c *gin.Context) {
	if !workflow.PatrolReady() {
		middleware.ConflictResponse(c, "PATROL_BUSY", "后台尚未稳定接管，请稍后重试")
		return
	}
	if h.scheduler != nil {
		defer h.scheduler.RefreshPatrolTimer()
	}
	summary, err := workflow.RunDailyPatrol(c.Request.Context(), database.GetDB(), time.Now())
	if err == workflow.ErrPatrolBusy {
		middleware.ConflictResponse(c, "PATROL_BUSY", "巡检正在进行中")
		return
	}
	if err != nil {
		logger.Errorf("Patrol run failed: %v", err)
		workflow.RecordPatrolFailure(database.GetDB(), time.Now(), err)
		middleware.InternalErrorResponseWithCode(c, "PATROL_FAILED", "巡检执行失败，已记录；可稍后重试")
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": summary})
}

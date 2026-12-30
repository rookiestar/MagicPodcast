package scheduler

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"magicpodcast/internal/logger"
	"magicpodcast/internal/models"
	"magicpodcast/internal/workflow"

	"github.com/robfig/cron/v3"
	"gorm.io/gorm"
)

// Scheduler 工作流调度器
type Scheduler struct {
	db       *gorm.DB
	executor *workflow.Executor
	cron     *cron.Cron
	jobIDs   map[uint]cron.EntryID // workflowID -> cron.EntryID
	mu       sync.RWMutex

	patrolWake     chan struct{}
	activeRecovery *runningRecovery // guarded by mu
	catchupCancel  context.CancelFunc
	catchupWG      sync.WaitGroup
	patrolCancel   context.CancelFunc
	patrolWG       sync.WaitGroup
}

// NewScheduler 创建调度器
func NewScheduler(db *gorm.DB, executor *workflow.Executor) *Scheduler {
	// 使用本地时区创建cron调度器
	// 这样schedule表达式（如 "0 35 8 * * *"）会按本地时间早上8:35执行
	localLoc := time.Local
	return &Scheduler{
		patrolWake: make(chan struct{}, 1),
		db:         db,
		executor:   executor,
		cron:       cron.New(cron.WithSeconds(), cron.WithLocation(localLoc)),
		jobIDs:     make(map[uint]cron.EntryID),
	}
}

// Start 启动调度器
func (s *Scheduler) Start() error {
	logger.Info("🕐 启动工作流调度器")

	// 0. 先收口上次进程遗留的 running/finalizing Job，再决定补偿调度 (#38)。
	jobsSettled, execsSettled, settleErr := workflow.SettleInterruptedJobs(s.db)
	if settleErr != nil {
		logger.Infof("⚠️  收口遗留 Job 失败: %v", settleErr)
	} else if jobsSettled > 0 {
		logger.Infof("🧹 已收口遗留 Job=%d, Execution=%d", jobsSettled, execsSettled)
	}

	// 加载所有已启用的工作流
	var workflows []models.Workflow
	if err := s.db.Where("is_enabled = ? AND schedule != ?", true, "").
		Find(&workflows).Error; err != nil {
		return fmt.Errorf("加载工作流失败: %w", err)
	}

	if len(workflows) == 0 {
		logger.Info("📭 没有已启用的工作流需要调度")
		s.cron.Start()
		s.startDailyPatrol()
		return nil
	}

	// 1. 注册每个工作流的cron任务
	registeredCount := 0
	for _, wf := range workflows {
		if err := s.registerWorkflow(&wf); err != nil {
			logger.Infof("⚠️  注册工作流失败 [ID=%d]: %v", wf.ID, err)
			continue
		}
		registeredCount++
		logger.Infof("✅ 已注册工作流 [ID=%d, Schedule=%s]", wf.ID, wf.Schedule)
	}

	// 2. 启动cron调度器
	s.cron.Start()
	logger.Infof("🚀 调度器已启动，共注册 %d 个工作流", registeredCount)

	// 3. 检查并补偿错过的任务执行（在遗留 Job 收口之后）
	s.startCatchups(workflows)

	// 4. 每日巡检（#756 §04）：稳定接管后按本地日历日核对；
	// 巡检自身失败可见且不影响下一轮。
	s.startDailyPatrol()

	return nil
}

// A manual check can add a grace deadline while the worker sleeps until midnight.
func (s *Scheduler) RefreshPatrolTimer() {
	select {
	case s.patrolWake <- struct{}{}:
	default:
	}
}

func (s *Scheduler) startDailyPatrol() {
	if s.patrolCancel != nil {
		s.patrolCancel()
		s.patrolWG.Wait()
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.patrolCancel = cancel
	if s.executor != nil {
		s.patrolWG.Add(1)
		go func() {
			defer s.patrolWG.Done()
			s.executor.RunReportRevisions(ctx)
		}()
	}
	s.patrolWG.Add(1)
	go func() {
		defer s.patrolWG.Done()
		runPatrol := func() {
			defer func() {
				if r := recover(); r != nil {
					workflow.RecordPatrolFailure(s.db, time.Now(), fmt.Errorf("巡检异常退出（%T）", r))
					logger.Infof("🚨 每日巡检异常退出，已登记")
				}
			}()
			runCtx, runCancel := context.WithTimeout(ctx, 5*time.Minute)
			defer runCancel()
			summary, err := workflow.RunScheduledPatrol(runCtx, s.db, time.Now())
			if ctx.Err() != nil || err == workflow.ErrPatrolBusy || !workflow.PatrolReady() {
				return
			}
			if err != nil {
				logger.Infof("🚨 每日巡检失败，将按退避时间再核对")
				workflow.RecordPatrolFailure(s.db, time.Now(), err)
				return
			}
			if summary.CheckedAt.IsZero() {
				return
			}
			logger.Infof("✅ 每日巡检: 检测 %d / 更新 %d / 归档 %d / 重开 %d",
				summary.Detected, summary.Updated, summary.Archived, summary.Reopened)
		}
		for ctx.Err() == nil {
			delay := time.Second
			if workflow.PatrolReady() {
				runPatrol()
				if ctx.Err() != nil {
					return
				}
				delay = workflow.NextPatrolCheck(s.db.WithContext(ctx), time.Now())
			}
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-s.patrolWake:
				timer.Stop()
			case <-timer.C:
			}
		}
	}()
}

const workflowBudget = 30 * time.Minute

type runningRecovery struct {
	id   uint
	stop context.CancelFunc
	done chan struct{}
}

// Reserve the execution window for the next regular run. Frequent schedules
// with a shorter interval use a shortened deadline and a handoff at the tick.
func (s *Scheduler) runCatchup(ctx context.Context, wf *models.Workflow) (*models.Job, error) {
	s.mu.Lock()
	entryID, registered := s.jobIDs[wf.ID]
	deadline := time.Now().Add(workflowBudget)
	if registered {
		entry := s.cron.Entry(entryID)
		if !entry.Next.IsZero() && entry.Next.Before(deadline) {
			if entry.Schedule.Next(entry.Next).Sub(entry.Next) > workflowBudget {
				s.mu.Unlock()
				return nil, workflow.ErrWorkflowJobActive
			}
			deadline = entry.Next.Add(-2 * time.Second)
		}
	}
	if !deadline.After(time.Now()) {
		s.mu.Unlock()
		return nil, workflow.ErrWorkflowJobActive
	}
	jobCtx, stop := context.WithDeadline(ctx, deadline)
	active := &runningRecovery{wf.ID, stop, make(chan struct{})}
	s.activeRecovery = active
	s.mu.Unlock()
	defer func() {
		stop()
		s.mu.Lock()
		s.activeRecovery = nil
		close(active.done)
		s.mu.Unlock()
	}()
	return s.executor.Execute(jobCtx, wf, "cron-catchup")
}

func (s *Scheduler) yieldToRegular(id uint) {
	s.mu.RLock()
	active := s.activeRecovery
	s.mu.RUnlock()
	if active != nil && active.id == id {
		active.stop()
		<-active.done
	}
}

// startCatchups keeps a single queue. Delayed ownership or an active job
// leaves the original slot eligible across retries, including process restarts.
func (s *Scheduler) startCatchups(workflows []models.Workflow) {
	if s.catchupCancel != nil {
		s.catchupCancel()
		s.catchupWG.Wait()
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.catchupCancel = cancel
	s.catchupWG.Add(1)
	go func() {
		defer s.catchupWG.Done()
		defer cancel()
		for !workflow.PatrolReady() {
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
		}
		recovered := time.Now()
		queue := make([]models.Workflow, 0)
		for i := range workflows {
			if ctx.Err() != nil || !workflow.PatrolReady() {
				return
			}
			id := workflows[i].ID
			group, pending, err := workflow.FreezeRecovery(s.db.WithContext(ctx), id, recovered)
			if err != nil {
				logger.Errorf("补跑计划核实失败 workflow=%d: %v", id, err)
				continue
			}
			if pending {
				queue = append(queue, models.Workflow{BaseModel: models.BaseModel{ID: id}, NextRunAt: &group.First})
			}
		}
		sort.SliceStable(queue, func(i, j int) bool { return queue[i].NextRunAt.Before(*queue[j].NextRunAt) })
		delay := 2 * time.Second
		const maxAttempts = 8
		for attempt := 0; len(queue) > 0 && attempt < maxAttempts; attempt++ {
			select {
			case <-ctx.Done():
				return
			case <-time.After(delay):
			}
			delay = min(10*time.Minute, time.Minute<<attempt)
			waiting := queue[:0]
			for _, item := range queue {
				if ctx.Err() != nil || !workflow.PatrolReady() {
					return
				}
				wf, err := workflow.PendingRecovery(s.db.WithContext(ctx), item.ID)
				if err != nil {
					if !errors.Is(err, gorm.ErrRecordNotFound) {
						logger.Warnf("补跑暂缓 workflow=%d: %v", item.ID, err)
						waiting = append(waiting, item)
					}
					continue
				}
				if wf == nil {
					continue
				}
				if s.executor == nil {
					logger.Error("补跑执行器未就绪")
					return
				}
				job, err := s.runCatchup(ctx, wf)
				if err != nil {
					logger.Warnf("补跑 workflow=%d: %v", wf.ID, err)
					if job == nil && !errors.Is(err, workflow.ErrCatchupConsumed) {
						waiting = append(waiting, item)
					}
				} else {
					logger.Infof("补跑 workflow=%d job=%d status=%s", wf.ID, job.ID, job.Status)
				}
			}
			queue = waiting
		}
		for _, item := range queue {
			err := workflow.PauseRecovery(s.db.WithContext(ctx), item.ID, *item.NextRunAt)
			logger.Warnf("启动补跑重试已达上限，保留原计划供核实 workflow=%d attempts=%d pause_error=%v", item.ID, maxAttempts, err)
		}
	}()
}

// Stop 停止调度器
func (s *Scheduler) Stop() {
	if s.catchupCancel != nil {
		s.catchupCancel()
		s.catchupWG.Wait()
	}
	logger.Info("🛑 停止工作流调度器")
	if s.patrolCancel != nil {
		s.patrolCancel()
		s.patrolWG.Wait()
	}
	ctx := s.cron.Stop()
	<-ctx.Done() // 等待所有正在运行的job完成
	s.mu.Lock()
	s.jobIDs = make(map[uint]cron.EntryID)
	s.mu.Unlock()
}

// registerWorkflow 注册单个工作流
func (s *Scheduler) registerWorkflow(workflow *models.Workflow) error {
	schedule := workflow.Schedule
	if schedule == "" {
		return fmt.Errorf("schedule为空")
	}

	// 自动兼容5位和6位表达式
	// 统一转换为6位格式（秒 分 时 日 月 周）
	parts := strings.Fields(schedule)
	var originalSchedule string
	if len(parts) == 5 {
		// 5位表达式：分 时 日 月 周 -> 自动添加秒位
		originalSchedule = schedule
		schedule = "0 " + schedule
		logger.Infof("📝 自动转换5位表达式为6位 [ID=%d]: %s -> %s",
			workflow.ID, originalSchedule, schedule)
	} else if len(parts) != 6 {
		return fmt.Errorf("不支持的cron表达式格式: %s (期望5位或6位)", schedule)
	}

	// 封装执行逻辑
	jobFunc := func() {
		s.executeWorkflow(workflow.ID)
	}

	// 添加到cron
	entryID, err := s.cron.AddFunc(schedule, jobFunc)
	if err != nil {
		return fmt.Errorf("添加cron任务失败: %w", err)
	}

	// 记录映射
	s.mu.Lock()
	s.jobIDs[workflow.ID] = entryID
	s.mu.Unlock()

	return nil
}

// executeWorkflow 执行工作流（带重复执行检查和调度历史记录）
func (s *Scheduler) executeWorkflow(workflowID uint) {
	logger.Infof("⏰ [调度] 触发工作流 [ID=%d]", workflowID)

	// Pin the trigger before waiting for a catch-up to relinquish its job.
	s.mu.RLock()
	entryID, registered := s.jobIDs[workflowID]
	s.mu.RUnlock()
	var planned time.Time
	if registered {
		planned = s.cron.Entry(entryID).Prev
	}
	s.yieldToRegular(workflowID)
	// 重新加载工作流（确保获取最新状态）
	var wf models.Workflow
	if err := s.db.First(&wf, workflowID).Error; err != nil {
		logger.Infof("❌ [调度] 工作流不存在 [ID=%d]: %v", workflowID, err)
		return
	}

	// 检查是否启用
	if !wf.IsEnabled {
		logger.Infof("⏭️  [调度] 工作流已禁用，跳过执行 [ID=%d]", workflowID)
		return
	}

	// 检查是否有正在运行的任务
	if wf.LastJobID != nil {
		var lastJob models.Job
		if err := s.db.Where("id = ?", *wf.LastJobID).First(&lastJob).Error; err == nil {
			if lastJob.Status == models.JobStatusRunning {
				logger.Infof("⏭️  [调度] 工作流正在运行，跳过本次执行 [ID=%d, JobID=%d]",
					workflowID, lastJob.ID)
				return
			}
		}
	}

	// 执行工作流
	ctx, cancel := context.WithTimeout(context.Background(), workflowBudget)
	defer cancel()

	// cron.Prev 是本次实际触发的计划点，数据库中的下一次执行可能已推进。
	if !planned.IsZero() {
		if wf.ScheduleSince != nil && !planned.After(*wf.ScheduleSince) {
			return
		}
		wf.NextRunAt = &planned
	}
	job, err := s.executor.Execute(ctx, &wf, "cron")
	if err != nil {
		logger.Infof("❌ [调度] 工作流执行失败 [ID=%d]: %v", workflowID, err)
		s.checkAndAlertFailures(workflowID)
		return
	}

	logger.Infof("✅ [调度] 工作流执行完成 [ID=%d, JobID=%d, 状态=%s]",
		workflowID, job.ID, job.Status)

	// 更新调度状态（持久化到数据库）
	now := time.Now()

	// 关键修复：重新加载工作流以获取最新的schedule配置
	// 因为用户可能在执行过程中修改了schedule
	var updatedWf models.Workflow
	if err := s.db.First(&updatedWf, workflowID).Error; err == nil {
		wf = updatedWf
	}

	// 使用当前时间计算下次执行时间（而不是执行完成时间）
	// 这样可以确保即使执行有延迟，下次执行时间仍然是正确的
	nextRun, err := wf.GetNextRunTime()
	if err != nil {
		logger.Infof("⚠️  [调度] 计算下次执行时间失败 [ID=%d]: %v", workflowID, err)
		nextRun = now.AddDate(0, 0, 1) // 默认明天
	}

	// 统一使用 UTC 时间存储,避免时区混乱
	updates := map[string]interface{}{
		"last_execution_at": now.UTC(),
		"next_run_at":       nextRun.UTC(),
	}

	if err := s.db.Model(&wf).Updates(updates).Error; err != nil {
		logger.Infof("⚠️  [调度] 更新调度状态失败 [ID=%d]: %v", workflowID, err)
	} else {
		logger.Infof("📅 [调度] 已更新调度状态 [ID=%d, LastExecution=%s, NextRun=%s]",
			workflowID,
			now.Local().Format("2006-01-02 15:04:05"),
			nextRun.Local().Format("2006-01-02 15:04:05"))
	}

	// 检查连续失败次数并告警
	s.checkAndAlertFailures(workflowID)
}

// checkAndAlertFailures 检查连续失败并记录告警
func (s *Scheduler) checkAndAlertFailures(workflowID uint) {
	const failureThreshold = 3 // 连续失败3次告警

	// 查询最近的调度记录
	var recentRuns []models.SchedulerRun
	if err := s.db.Where("workflow_id = ?", workflowID).
		Order("created_at DESC").
		Limit(failureThreshold).
		Find(&recentRuns).Error; err != nil {
		logger.Infof("⚠️  [调度] 查询调度记录失败: %v", err)
		return
	}

	// 检查是否连续失败
	allFailed := true
	for _, run := range recentRuns {
		if run.Status != models.SchedulerRunStatusFailed {
			allFailed = false
			break
		}
	}

	if allFailed && len(recentRuns) >= failureThreshold {
		logger.Infof("🚨 [调度] 工作流 [ID=%d] 连续失败 %d 次，需要关注！", workflowID, failureThreshold)
		// 当前仅记录告警日志；邮件或 webhook 通知需要先确认真实使用策略。
	}
}

// Reload 重新加载所有工作流
func (s *Scheduler) Reload() error {
	logger.Info("🔄 重新加载调度器")

	// 保存旧的 jobIDs 映射用于回滚
	s.mu.Lock()
	oldJobIDs := make(map[uint]cron.EntryID)
	for k, v := range s.jobIDs {
		oldJobIDs[k] = v
	}

	// 移除所有现有的 cron 任务
	for wfID, entryID := range oldJobIDs {
		s.cron.Remove(entryID)
		logger.Infof("🗑️  移除工作流 [ID=%d]", wfID)
	}

	// 清空映射
	s.jobIDs = make(map[uint]cron.EntryID)
	// 注意：这里保持锁，避免在清空和重新加载之间有其他操作

	// 加载所有已启用的工作流
	var workflows []models.Workflow
	if err := s.db.Where("is_enabled = ? AND schedule != ?", true, "").
		Find(&workflows).Error; err != nil {
		// 数据库查询失败，回滚：恢复旧的 jobIDs
		logger.Infof("❌ 加载工作流失败，尝试回滚: %v", err)
		s.rollbackReload(oldJobIDs)
		s.mu.Unlock()
		return fmt.Errorf("加载工作流失败: %w", err)
	}

	// 注册每个工作流的 cron 任务
	registeredCount := 0
	var firstErr error
	for _, wf := range workflows {
		if err := s.registerWorkflowLocked(&wf); err != nil {
			logger.Infof("⚠️  注册工作流失败 [ID=%d]: %v", wf.ID, err)
			if firstErr == nil {
				firstErr = err
			}
			// 继续尝试注册其他工作流
		} else {
			registeredCount++
			logger.Infof("✅ 已注册工作流 [ID=%d, Schedule=%s]", wf.ID, wf.Schedule)
		}
	}

	// 如果没有成功注册任何工作流，回滚
	if registeredCount == 0 && len(workflows) > 0 {
		logger.Infof("❌ 所有工作流注册失败，尝试回滚: %v", firstErr)
		s.rollbackReload(oldJobIDs)
		s.mu.Unlock()
		return fmt.Errorf("所有工作流注册失败: %w", firstErr)
	}

	s.mu.Unlock()
	logger.Infof("🚀 调度器重新加载完成，共注册 %d 个工作流", registeredCount)
	return nil
}

// rollbackReload 回滚到之前的 jobIDs 状态
func (s *Scheduler) rollbackReload(oldJobIDs map[uint]cron.EntryID) {
	logger.Infof("🔄 回滚调度器到之前的状态，恢复 %d 个工作流", len(oldJobIDs))

	// 清空当前（可能部分注册的）jobIDs
	s.jobIDs = make(map[uint]cron.EntryID)

	// 恢复旧的 jobIDs 映射
	for wfID := range oldJobIDs {
		// 重新注册到 cron（因为之前被 Remove 了）
		// 注意：这里需要重新获取工作流信息来注册
		var wf models.Workflow
		if err := s.db.First(&wf, wfID).Error; err != nil {
			logger.Infof("⚠️  回滚时找不到工作流 [ID=%d]: %v", wfID, err)
			continue
		}

		// 重新注册
		jobFunc := func() {
			s.executeWorkflow(wf.ID)
		}
		if newEntryID, err := s.cron.AddFunc(wf.Schedule, jobFunc); err == nil {
			s.jobIDs[wf.ID] = newEntryID
			logger.Infof("✅ 回滚：已恢复工作流 [ID=%d]", wfID)
		} else {
			logger.Infof("❌ 回滚：恢复工作流失败 [ID=%d]: %v", wfID, err)
		}
	}
}

// registerWorkflowLocked 注册单个工作流（调用者必须持有锁）
func (s *Scheduler) registerWorkflowLocked(workflow *models.Workflow) error {
	schedule := workflow.Schedule
	if schedule == "" {
		return fmt.Errorf("schedule为空")
	}

	// 自动兼容5位和6位表达式
	// 统一转换为6位格式（秒 分 时 日 月 周）
	parts := strings.Fields(schedule)
	var originalSchedule string
	if len(parts) == 5 {
		// 5位表达式：分 时 日 月 周 -> 自动添加秒位
		originalSchedule = schedule
		schedule = "0 " + schedule
		logger.Infof("📝 自动转换5位表达式为6位 [ID=%d]: %s -> %s",
			workflow.ID, originalSchedule, schedule)
	} else if len(parts) != 6 {
		return fmt.Errorf("不支持的cron表达式格式: %s (期望5位或6位)", schedule)
	}

	// 封装执行逻辑
	jobFunc := func() {
		s.executeWorkflow(workflow.ID)
	}

	// 添加到cron
	entryID, err := s.cron.AddFunc(schedule, jobFunc)
	if err != nil {
		return fmt.Errorf("添加cron任务失败: %w", err)
	}

	// 记录映射（不需要加锁，因为调用者已经持有锁）
	s.jobIDs[workflow.ID] = entryID

	return nil
}

// PauseWorkflow 暂停指定工作流的调度
func (s *Scheduler) PauseWorkflow(workflowID uint) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	entryID, exists := s.jobIDs[workflowID]
	if !exists {
		return fmt.Errorf("工作流未注册调度")
	}

	s.cron.Remove(entryID)
	delete(s.jobIDs, workflowID)

	logger.Infof("⏸️  已暂停工作流调度 [ID=%d]", workflowID)
	return nil
}

// ResumeWorkflow 恢复指定工作流的调度
func (s *Scheduler) ResumeWorkflow(workflowID uint) error {
	var wf models.Workflow
	if err := s.db.First(&wf, workflowID).Error; err != nil {
		return fmt.Errorf("工作流不存在: %w", err)
	}

	if !wf.IsEnabled {
		return fmt.Errorf("工作流未启用")
	}

	if wf.Schedule == "" {
		return fmt.Errorf("工作流未配置schedule")
	}

	return s.registerWorkflow(&wf)
}

// GetStatus 获取调度器状态
func (s *Scheduler) GetStatus() map[string]interface{} {
	s.mu.RLock()
	defer s.mu.RUnlock()

	entries := s.cron.Entries()

	// 构建工作流列表（包含下次执行时间）
	type WorkflowInfo struct {
		EntryID int       `json:"entry_id"`
		NextRun time.Time `json:"next_run,omitempty"`
		PrevRun time.Time `json:"prev_run,omitempty"`
	}

	workflows := make(map[uint]WorkflowInfo)
	for wfID, entryID := range s.jobIDs {
		info := WorkflowInfo{EntryID: int(entryID)}

		// 查找对应的entry获取下次执行时间
		for _, entry := range entries {
			if entry.ID == entryID {
				info.NextRun = entry.Next
				info.PrevRun = entry.Prev
				break
			}
		}

		workflows[wfID] = info
	}

	return map[string]interface{}{
		"is_running": true,
		"total_jobs": len(entries),
		"workflows":  workflows,
	}
}

// GetWorkflowNextRunTime 获取指定工作流的下次执行时间
func (s *Scheduler) GetWorkflowNextRunTime(workflowID uint) (time.Time, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	entryID, exists := s.jobIDs[workflowID]
	if !exists {
		return time.Time{}, fmt.Errorf("工作流未注册调度")
	}

	entries := s.cron.Entries()
	for _, entry := range entries {
		if entry.ID == entryID {
			return entry.Next, nil
		}
	}

	return time.Time{}, fmt.Errorf("未找到调度条目")
}

// AddWorkflow 添加工作流到调度器（公开方法）
func (s *Scheduler) AddWorkflow(workflow *models.Workflow) error {
	if !workflow.IsEnabled {
		return fmt.Errorf("工作流未启用")
	}

	if workflow.Schedule == "" {
		return fmt.Errorf("工作流未配置schedule")
	}

	return s.registerWorkflow(workflow)
}

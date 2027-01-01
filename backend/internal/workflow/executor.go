package workflow

import (
	"context"
	"errors"
	"fmt"
	"magicpodcast/internal/feed"
	"magicpodcast/internal/logger"
	"strings"
	"sync"
	"time"

	"magicpodcast/internal/models"
	"magicpodcast/internal/notifier"
	syncsvc "magicpodcast/internal/sync"

	"gorm.io/gorm"
)

// Executor 工作流执行器
type Executor struct {
	db         *gorm.DB
	syncSvc    *syncsvc.Service
	notifier   *notifier.EmailNotifier
	summarizer SummarizerInterface

	// batchDuration is the hard networking window for one job (#35/#36/#44).
	// Zero means feed.DefaultBatchDuration (10 minutes).
	batchDuration time.Duration
	// workerConcurrency bounds parallel first-pass/retry workers (default 5).
	// Tests may set 1 to avoid SQLite in-memory lock races.
	workerConcurrency int
	// now / sleep are injectable so batch scheduling tests never wait wall-clock minutes.
	now   func() time.Time
	sleep func(time.Duration)
}

// NewExecutor 创建执行器
func NewExecutor(db *gorm.DB, syncSvc *syncsvc.Service, emailNotifier *notifier.EmailNotifier, summarizer SummarizerInterface) *Executor {
	return &Executor{
		db:         db,
		syncSvc:    syncSvc,
		notifier:   emailNotifier,
		summarizer: summarizer,
	}
}

func (e *Executor) batchWindow() time.Duration {
	if e != nil && e.batchDuration > 0 {
		return e.batchDuration
	}
	return feed.DefaultBatchDuration
}

func (e *Executor) clockNow() time.Time {
	if e != nil && e.now != nil {
		return e.now()
	}
	return time.Now()
}

func (e *Executor) clockSleep(d time.Duration) {
	if d <= 0 {
		return
	}
	if e != nil && e.sleep != nil {
		e.sleep(d)
		return
	}
	time.Sleep(d)
}

// UseInstantBatchClock advances the batch clock without wall-clock waits. Tests
// that drive Execute() must call this (or inject now/sleep) so classified
// retries at minutes 2/5/8 do not block the suite for real minutes.
func (e *Executor) UseInstantBatchClock() {
	if e == nil {
		return
	}
	var mu sync.Mutex
	now := time.Now()
	e.now = func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	e.sleep = func(d time.Duration) {
		mu.Lock()
		now = now.Add(d)
		mu.Unlock()
	}
	if e.batchDuration <= 0 {
		e.batchDuration = feed.DefaultBatchDuration
	}
}

// ExecuteCompensation runs a new 10-minute batch that only retries podcasts
// whose final result on the source Job was failed. It uses the current main
// Feed URLs from the DB, links the new Job bidirectionally, and never
// overwrites the original Job, its successes, or its report (#40/#44).
func (e *Executor) ExecuteCompensation(ctx context.Context, sourceJobID uint) (*models.Job, error) {
	var source models.Job
	if err := e.db.First(&source, sourceJobID).Error; err != nil {
		return nil, fmt.Errorf("load source job: %w", err)
	}
	if err := ValidateCompensationSource(&source); err != nil {
		return nil, err
	}
	failedIDs, err := FailedPodcastIDsFromJob(e.db, source.ID)
	if err != nil {
		return nil, err
	}
	if len(failedIDs) == 0 {
		return nil, fmt.Errorf("%w: no failed podcasts", ErrCompensationNotAllowed)
	}

	var workflow models.Workflow
	if err := e.db.First(&workflow, source.WorkflowID).Error; err != nil {
		return nil, fmt.Errorf("load workflow: %w", err)
	}

	// Re-verify alternatives against current main Feeds for failed podcasts.
	if e.syncSvc != nil {
		for _, id := range failedIDs {
			e.syncSvc.InvalidateAlternativeCache(id)
		}
	}

	var job *models.Job
	err = e.db.Transaction(func(tx *gorm.DB) error {
		var currentSource models.Job
		if txErr := tx.First(&currentSource, source.ID).Error; txErr != nil {
			return txErr
		}
		if txErr := ValidateCompensationSource(&currentSource); txErr != nil {
			return txErr
		}
		claimed, txErr := ClaimActiveJob(tx, workflow.ID, "compensation")
		if txErr != nil {
			return txErr
		}
		if txErr = tx.Model(claimed).Update("compensation_of_job_id", currentSource.ID).Error; txErr != nil {
			return txErr
		}
		res := tx.Model(&models.Job{}).
			Where("id = ? AND status = ? AND compensated_by_job_id IS NULL", currentSource.ID, models.JobStatusPartial).
			Update("compensated_by_job_id", claimed.ID)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrCompensationAlreadyExists
		}
		claimed.CompensationOfJobID = &currentSource.ID
		job = claimed
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrWorkflowJobActive) {
			return nil, fmt.Errorf("%w: workflow_id=%d", ErrWorkflowJobActive, workflow.ID)
		}
		return nil, fmt.Errorf("创建补偿 Job 失败: %w", err)
	}

	// Load current main Feeds for the failed set only.
	var podcasts []models.Podcast
	if err := e.db.Where("id IN ?", failedIDs).Find(&podcasts).Error; err != nil {
		e.updateJobStatus(job, models.JobStatusFailed, err.Error())
		return job, err
	}
	if len(podcasts) == 0 {
		e.finalizeJob(ctx, job, []*models.JobExecution{}, &workflow)
		return job, nil
	}

	results := e.executeSync(ctx, &workflow, job, podcasts)
	e.finalizeJob(ctx, job, results, &workflow)

	// Reload links for the response.
	_ = e.db.First(job, job.ID).Error
	return job, nil
}

// Execute 执行工作流
func (e *Executor) Execute(ctx context.Context, workflow *models.Workflow, triggeredBy string) (*models.Job, error) {
	// Use the same rules and schedule for feed selection and report delivery.
	snapshot := *workflow
	workflow = &snapshot
	logger.Infof("🚀 开始执行工作流 [ID=%d, Name=%s]", workflow.ID, workflow.Name)

	// 1. DB-level single-active-job claim (manual / cron / compensation share it).
	var planned *time.Time
	if (triggeredBy == "cron" || triggeredBy == "cron-catchup") && workflow.NextRunAt != nil && !workflow.NextRunAt.After(time.Now()) {
		slot := workflow.NextRunAt.UTC()
		planned = &slot
	}
	claimDB := e.db
	if triggeredBy == "cron-catchup" && ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		claimDB = e.db.WithContext(ctx)
	}
	job, err := claimScheduledJob(claimDB, workflow.ID, triggeredBy, planned)
	if err != nil {
		if errors.Is(err, ErrWorkflowJobActive) {
			return nil, fmt.Errorf("%w: workflow_id=%d", ErrWorkflowJobActive, workflow.ID)
		}
		return nil, fmt.Errorf("创建Job失败: %w", err)
	}

	logger.Infof("✅ Job记录已创建 [ID=%d]", job.ID)
	if triggeredBy == "cron-catchup" {
		defer func() {
			if err := e.db.Transaction(func(tx *gorm.DB) error {
				var final models.Job
				if err := tx.First(&final, job.ID).Error; err != nil {
					return err
				}
				if final.EndTime != nil && !models.IsActiveJobStatus(final.Status) {
					finished := final.EndTime.UTC()
					if err := tx.Model(&models.Workflow{}).Where("id=? AND (last_execution_at IS NULL OR julianday(last_execution_at)<julianday(?))", final.WorkflowID, finished).Update("last_execution_at", finished).Error; err != nil {
						return err
					}
				}
				return reconcileRecovery(tx, &final)
			}); err != nil {
				logger.Warnf("补跑记录待巡检复核 job=%d: %v", job.ID, err)
			}
		}()
	}

	// 2. 解析配置并获取目标播客
	podcasts, err := e.getTargetPodcasts(workflow)
	if err != nil {
		errMsg := fmt.Sprintf("获取目标播客失败: %v", err)
		logger.Infof("❌ %s", errMsg)
		e.updateJobStatus(job, models.JobStatusFailed, errMsg)
		return job, err
	}

	if err := freezeSelection(e.db, job, workflow, podcasts); err != nil {
		e.updateJobStatus(job, models.JobStatusFailed, "固定原期选集依据失败")
		return job, err
	}
	logger.Infof("📊 获取到 %d 个目标播客", len(podcasts))

	if len(podcasts) == 0 {
		logger.Infof("⚠️  没有需要处理的播客")
		e.finalizeJob(ctx, job, []*models.JobExecution{}, workflow)
		return job, nil
	}

	// 周期执行前的有界补偿检查（#462）：为本次范围内缺失历史同步任务的
	// 节目补登记（含自定义源本次落地的节目）。旧库节目受水位线保护，不
	// 因周期运行被无差别回填；任务行是唯一事实来源，避免只依赖内存回调。
	targetIDs := make([]uint, 0, len(podcasts))
	for i := range podcasts {
		targetIDs = append(targetIDs, podcasts[i].ID)
	}
	if _, err := syncsvc.EnsureHistoryTasks(e.db, targetIDs, models.HistorySyncTriggerWorkflow, true); err != nil {
		logger.Warnf("周期补偿登记历史同步任务失败 [workflow=%d]: %v", workflow.ID, err)
	}
	syncsvc.NotifyHistoryTasksEnqueued(targetIDs)

	// 3. 并发执行同步
	results := e.executeSync(ctx, workflow, job, podcasts)

	// 4. 汇总结果并更新Job（含 finalizing → 报告 → 终态，持锁到报告持久化）
	e.finalizeJob(ctx, job, results, workflow)

	logger.Infof("✅ 工作流执行完成 [JobID=%d, 处理=%d, 成功=%d, 失败=%d]",
		job.ID, job.PodcastsProcessed,
		job.PodcastsProcessed-job.ErrorCount, job.ErrorCount)

	return job, nil
}

// getTargetPodcasts 根据配置获取目标播客列表
func (e *Executor) getTargetPodcasts(workflow *models.Workflow) ([]models.Podcast, error) {
	var podcasts []models.Podcast

	switch workflow.ScopeType {
	case models.ScopeTypeSpecificPodcasts:
		// 指定播客
		podcastIDs := workflow.ScopeConfig.PodcastIDs
		if len(podcastIDs) == 0 {
			return nil, fmt.Errorf("未指定任何播客ID")
		}

		// 转换为uint类型
		uintIDs := make([]uint, len(podcastIDs))
		for i, id := range podcastIDs {
			uintIDs[i] = uint(id)
		}

		if err := e.db.Where("id IN ?", uintIDs).Find(&podcasts).Error; err != nil {
			return nil, fmt.Errorf("查询指定播客失败: %w", err)
		}
		logger.Infof("📝 范围类型: 指定播客 (%d个)", len(podcastIDs))

	case models.ScopeTypeAllSubscribed:
		// 所有订阅
		if err := e.db.Where("is_subscribed = ?", true).Find(&podcasts).Error; err != nil {
			return nil, fmt.Errorf("查询订阅播客失败: %w", err)
		}
		logger.Infof("📝 范围类型: 所有订阅 (%d个)", len(podcasts))

	case models.ScopeTypeCustomSources:
		// 自定义源 - 需要先解析URL
		customURLs := workflow.ScopeConfig.CustomURLs
		if len(customURLs) == 0 {
			return nil, fmt.Errorf("未提供任何自定义RSS源")
		}
		return e.fetchCustomPodcasts(customURLs)

	default:
		return nil, fmt.Errorf("不支持的范围类型: %s", workflow.ScopeType)
	}

	return podcasts, nil
}

// fetchCustomPodcasts 从自定义URL获取播客信息
func (e *Executor) fetchCustomPodcasts(urls []string) ([]models.Podcast, error) {
	logger.Infof("📝 范围类型: 自定义源 (%d个URL)", len(urls))

	var podcasts []models.Podcast

	for _, feedURL := range urls {
		logger.Infof("📡 处理自定义RSS源: %s", feedURL)

		// 使用 FirstOrCreate 避免竞态条件
		// 如果多个并发worker同时检测到同一个URL不存在，FirstOrCreate会自动处理唯一约束冲突
		// 生成唯一的XYZ ID，避免空字符串导致的唯一约束冲突
		newPodcast := models.Podcast{
			XYZID:        "custom-" + fmt.Sprintf("%d", time.Now().UnixNano()) + "-" + feedURL,
			FeedURL:      feedURL,
			Title:        "自定义源-" + feedURL[strings.LastIndex(feedURL, "/")+1:],
			IsSubscribed: false, // 自定义源默认不订阅
		}

		// FirstOrCreate 会在冲突时返回已存在的记录
		// 注意：由于XYZID也是唯一的，冲突时我们只基于feed_url判断
		if err := e.db.Where("feed_url = ?", feedURL).
			FirstOrCreate(&newPodcast).Error; err != nil {
			logger.Infof("❌ 创建或查找播客记录失败 [%s]: %v", feedURL, err)
			continue
		}

		logger.Infof("✅ 成功获取播客记录: %s (ID=%d)", newPodcast.Title, newPodcast.ID)
		podcasts = append(podcasts, newPodcast)
	}

	if len(podcasts) == 0 {
		return nil, fmt.Errorf("未能从自定义源获取任何播客")
	}

	logger.Infof("📊 自定义源处理完成，获取到 %d 个播客", len(podcasts))
	return podcasts, nil
}

// batchFeedState tracks one podcast through the first-pass + classified retry
// window of a single workflow job.
type batchFeedState struct {
	podcast             models.Podcast
	execution           *models.JobExecution
	attempt             int
	accessDeniedRetries int
	transientRetries    int
	// lastRetryDecision is the DecideBatchRetry.Reason applied to the most
	// recent failed attempt (empty when success or not yet decided).
	lastRetryDecision string
	// retryNotBefore records the due time for a scheduled retry. Without this
	// durable-in-memory marker, the outer loop would recompute the same positive
	// backoff forever and never admit transient/Retry-After retries.
	retryNotBefore time.Time
	done           bool
}

// executeSync runs a bounded 10-minute batch (#35/#36/#44):
//  1. First-pass primary attempt for every target Feed (fairness before retries)
//  2. Classified retries (403 ≈ min 2/5/8; network/5xx bounded; 429/503 Retry-After)
//  3. Stop networking at the batch deadline and return final per-feed outcomes
func (e *Executor) executeSync(
	ctx context.Context,
	workflow *models.Workflow,
	job *models.Job,
	podcasts []models.Podcast,
) []*models.JobExecution {
	if ctx == nil {
		ctx = context.Background()
	}
	batchStart := e.clockNow()
	deadline := batchStart.Add(e.batchWindow())
	// Bind a real context deadline only when using the wall clock. Tests inject
	// e.now / e.sleep and drive the cutoff via clockNow() comparisons instead.
	batchCtx := ctx
	cancel := func() {}
	if e.now == nil {
		batchCtx, cancel = context.WithDeadline(ctx, deadline)
	}
	defer cancel()
	// The gate is scoped to this workflow batch. Fetcher checks it before any
	// primary HTTP request and records sibling skips without touching the
	// network; alternative-source requests remain independent.
	batchCtx = feed.WithBatchAccessGate(batchCtx, feed.NewBatchAccessGate())
	if job.StartTime != nil && (job.TriggeredBy == "cron" || job.TriggeredBy == "cron-catchup") {
		cycle := *job.StartTime
		if job.PlannedAt != nil {
			cycle = *job.PlannedAt
		}
		if job.TriggeredBy == "cron-catchup" && workflow.NextRunAt != nil {
			cycle = *workflow.NextRunAt
			from := cycle
			if workflow.LastExecutionAt != nil && workflow.LastExecutionAt.Before(from) {
				from = *workflow.LastExecutionAt
			}
			batchCtx = syncsvc.WithMissedFeedWindow(batchCtx, from, *job.StartTime)
		}
		batchCtx = syncsvc.WithScheduledFeedCycle(batchCtx, cycle)
	}

	states := make([]*batchFeedState, 0, len(podcasts))
	for _, podcast := range podcasts {
		states = append(states, &batchFeedState{podcast: podcast})
	}

	logger.Infof("🔄 10 分钟批次开始 [JobID=%d, Feeds=%d, Window=%s]",
		job.ID, len(states), e.batchWindow())

	// --- First pass: every target Feed gets one primary attempt before any retry ---
	e.runBatchPass(batchCtx, workflow, job, states, true /* firstPass */)

	// --- Classified retry rounds until deadline or no remaining work ---
	for {
		now := e.clockNow()
		if !now.Before(deadline) || batchCtx.Err() != nil {
			logger.Infof("⏱️  停止网络重试 [JobID=%d]", job.ID)
			e.finalizeOpenRetryDecisions(job.ID, states, batchExitReason(batchCtx))
			break
		}

		due, minWait := e.collectDueRetries(job.ID, states, batchStart, deadline, now)
		if len(due) == 0 {
			if minWait < 0 {
				break // nothing left to retry
			}
			remaining := deadline.Sub(e.clockNow())
			if remaining <= 0 {
				e.finalizeOpenRetryDecisions(job.ID, states, "batch_deadline")
				break
			}
			if minWait > remaining {
				logger.Infof("⏱️  下一次重试已超过批次截止 [JobID=%d]", job.ID)
				e.finalizeOpenRetryDecisions(job.ID, states, "batch_deadline")
				break
			}
			if e.sleep != nil {
				e.clockSleep(minWait)
			} else {
				select {
				case <-batchCtx.Done():
				case <-time.After(minWait):
				}
			}
			continue
		}

		e.runBatchPass(batchCtx, workflow, job, due, false /* firstPass */)
	}

	// Mark any still-open failed executions as final; leave successes as-is.
	results := make([]*models.JobExecution, 0, len(states))
	for _, state := range states {
		if state.execution == nil {
			// First-pass never ran (deadline before admission).
			state.execution = e.recordSkippedBatchDeadline(job.ID, state.podcast, batchExitReason(batchCtx))
		}
		results = append(results, state.execution)
	}
	return results
}

func (e *Executor) decideRetry(state *batchFeedState, batchStart, deadline, now time.Time) feed.BatchRetryDecision {
	category := feed.ErrorCategory(state.execution.FeedErrorCategory)
	if category == "" || category == "not_observed" {
		category = feed.ErrorCategoryUnknown
	}
	if category == feed.ErrorCategoryAdmission {
		return feed.BatchRetryDecision{Reason: "queue_budget_exhausted"}
	}
	remaining := deadline.Sub(now)
	if remaining < 0 {
		remaining = 0
	}
	return feed.DecideBatchRetry(feed.BatchRetryInput{
		Category:            category,
		Attempt:             state.attempt,
		AccessDeniedRetries: state.accessDeniedRetries,
		TransientRetries:    state.transientRetries,
		BatchElapsed:        now.Sub(batchStart),
		BatchRemaining:      remaining,
		RetryAfter:          state.execution.FeedRetryAfter,
		Now:                 now,
	})
}

// collectDueRetries stamps DecideBatchRetry.Reason onto the latest attempt for
// each failed feed and returns those due for an immediate network retry plus
// the minimum wait among scheduled retries (minWait < 0 means none waiting).
func (e *Executor) collectDueRetries(
	jobID uint,
	states []*batchFeedState,
	batchStart, deadline, now time.Time,
) (due []*batchFeedState, minWait time.Duration) {
	minWait = -1
	for _, state := range states {
		if state.done || state.execution == nil {
			continue
		}
		if state.execution.Status != models.ExecutionStatusFailed {
			if state.execution.Status == models.ExecutionStatusSuccess {
				e.patchLastAttemptRetryDecision(jobID, state.podcast.ID, "not_needed")
				state.lastRetryDecision = "not_needed"
			}
			state.retryNotBefore = time.Time{}
			state.done = true
			continue
		}
		if !state.retryNotBefore.IsZero() {
			if now.Before(state.retryNotBefore) {
				wait := state.retryNotBefore.Sub(now)
				if minWait < 0 || wait < minWait {
					minWait = wait
				}
				continue
			}
			due = append(due, state)
			continue
		}
		decision := e.decideRetry(state, batchStart, deadline, now)
		e.patchLastAttemptRetryDecision(jobID, state.podcast.ID, decision.Reason, decision.Wait)
		state.lastRetryDecision = decision.Reason
		if !decision.Retry {
			state.retryNotBefore = time.Time{}
			state.done = true
			continue
		}
		if decision.Wait <= 0 {
			due = append(due, state)
			continue
		}
		state.retryNotBefore = now.Add(decision.Wait)
		if minWait < 0 || decision.Wait < minWait {
			minWait = decision.Wait
		}
	}
	return due, minWait
}

func (e *Executor) finalizeOpenRetryDecisions(jobID uint, states []*batchFeedState, reason string) {
	for _, state := range states {
		if state.done || state.execution == nil {
			continue
		}
		if state.execution.Status != models.ExecutionStatusFailed {
			continue
		}
		if state.lastRetryDecision == "" || isRetryableDecision(state.lastRetryDecision) {
			e.patchLastAttemptRetryDecision(jobID, state.podcast.ID, reason)
			state.lastRetryDecision = reason
		}
		state.done = true
	}
}

func isRetryableDecision(reason string) bool {
	switch reason {
	case "access_denied_scheduled", "access_denied_slot", "retry_after_or_backoff", "transient_backoff":
		return true
	default:
		return false
	}
}

// patchLastAttemptRetryDecision writes the batch policy Reason onto the
// execution's final-result attempt. A primary failure may be followed by
// diagnostic/alternative attempts that are not the selected final result.
func (e *Executor) patchLastAttemptRetryDecision(jobID, podcastID uint, reason string, waits ...time.Duration) {
	if e == nil || e.db == nil || reason == "" {
		return
	}
	if !e.db.Migrator().HasTable(&models.JobFeedAttempt{}) {
		return
	}
	var last models.JobFeedAttempt
	err := e.db.Where("job_id = ? AND podcast_id = ? AND is_final_result = ?", jobID, podcastID, true).
		Order("attempt_no DESC, id DESC").
		First(&last).Error
	if err != nil {
		return
	}
	updates := map[string]any{"retry_decision": reason, "retry_wait_ms": nil}
	if len(waits) > 0 && waits[0] > 0 {
		updates["retry_wait_ms"] = waits[0].Milliseconds()
	}
	_ = e.db.Model(&last).Updates(updates).Error
}

// runBatchPass executes the given states concurrently (bounded workers).
// firstPass=true means every state is attempted once; otherwise only the
// provided due set is retried and attempt counters advance by classification.
type workerYieldKey struct{}

func workerYield(ctx context.Context) func() func() {
	yield, _ := ctx.Value(workerYieldKey{}).(func() func())
	return yield
}

func (e *Executor) runBatchPass(
	ctx context.Context,
	workflow *models.Workflow,
	job *models.Job,
	states []*batchFeedState,
	firstPass bool,
) {
	if len(states) == 0 {
		return
	}
	// Check deadline before starting network work.
	select {
	case <-ctx.Done():
		return
	default:
	}

	concurrency := 5
	if e != nil && e.workerConcurrency > 0 {
		concurrency = e.workerConcurrency
	}
	if len(states) < concurrency {
		concurrency = len(states)
	}
	if concurrency < 1 {
		concurrency = 1
	}

	workers := make(chan struct{}, concurrency)
	ctx = context.WithValue(ctx, workerYieldKey{}, func() func() {
		<-workers
		return func() { workers <- struct{}{} }
	})
	// Admit in the original order even when a single worker is configured.
	// Queued operations temporarily return their token through workerYield.
	var wg sync.WaitGroup
	defer wg.Wait()
	for _, state := range states {
		if state.done {
			continue
		}
		select {
		case workers <- struct{}{}:
		case <-ctx.Done():
			return
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-workers }()
			if ctx.Err() != nil {
				return
			}
			// On retry, count the classified retry before the attempt so
			// DecideBatchRetry budgets stay accurate even if the process dies.
			if !firstPass && state.execution != nil {
				cat := feed.ErrorCategory(state.execution.FeedErrorCategory)
				switch cat {
				case feed.ErrorCategoryAccessDenied:
					state.accessDeniedRetries++
				case feed.ErrorCategoryRateLimited, feed.ErrorCategoryServiceUnavailable,
					feed.ErrorCategoryTimeout, feed.ErrorCategoryNetwork:
					state.transientRetries++
				}
			}
			state.attempt++
			// Clear prior decision so the new attempt is stamped fresh after.
			state.lastRetryDecision = ""
			state.retryNotBefore = time.Time{}
			var observed []feed.AttemptObservation
			attemptCtx := ctx
			if !firstPass {
				attemptCtx = feed.WithRequestPriority(ctx, feed.RetryAccess)
			}
			if !firstPass && state.execution != nil && state.execution.FeedSourceType == string(feed.AccessSourceAlternative) {
				attemptCtx = syncsvc.RetryFallback(attemptCtx, state.execution.FeedTargetDomain)
			}
			state.execution, observed = e.syncPodcastWithAttempts(attemptCtx, workflow, job.ID, state.podcast)
			if state.execution != nil && state.execution.Status == models.ExecutionStatusSuccess {
				e.recordObservedFeedAttempts(job.ID, &state.podcast, state.execution, observed, "not_needed")
				state.lastRetryDecision = "not_needed"
				state.done = true
			} else if state.execution != nil {
				// Batch expiry and cancellation are stamped by executeSync.
				// A local deadline after actual work has begun is independent
				// of both the batch deadline and the origin timeout.
				if len(observed) > 0 && observed[len(observed)-1].ActiveDeadline {
					state.done = true
					state.lastRetryDecision = "active_deadline"
				}
				e.recordObservedFeedAttempts(job.ID, &state.podcast, state.execution, observed, state.lastRetryDecision)
			}
		}()
	}
}

func batchExitReason(ctx context.Context) string {
	if ctx.Err() != nil && !errors.Is(context.Cause(ctx), context.DeadlineExceeded) {
		return "caller_cancelled"
	}
	return "batch_deadline"
}

func (e *Executor) recordSkippedBatchDeadline(jobID uint, podcast models.Podcast, reason string) *models.JobExecution {
	execution := &models.JobExecution{
		JobID:             jobID,
		PodcastID:         &podcast.ID,
		PodcastTitle:      podcast.Title,
		PodcastFeedURL:    podcast.FeedURL,
		Status:            models.ExecutionStatusFailed,
		ErrorMessage:      "batch deadline reached before first-pass attempt",
		FeedErrorCategory: string(feed.ErrorCategoryUnattempted),
		FeedTargetDomain:  feed.TargetDomain(podcast.FeedURL),
		FeedSourceType:    string(feed.AccessSourceUnknown),
		FeedSourceURL:     feed.SanitizeFeedURL(podcast.FeedURL),
		FeedFailurePhase:  string(feed.FailurePhaseNotObserved),
	}
	if reason == "caller_cancelled" {
		execution.ErrorMessage = "caller cancelled before first-pass attempt"
	}
	if err := e.db.Create(execution).Error; err != nil {
		logger.Infof("❌ 创建批次截止 JobExecution 失败 [PodcastID=%d]: %v", podcast.ID, err)
	}
	if e.db.Migrator().HasTable(&models.JobFeedAttempt{}) {
		attempt := &models.JobFeedAttempt{
			JobID:     jobID,
			PodcastID: &podcast.ID,
			// Negative attempt numbers are reserved for synthetic admission rows;
			// zero would be replaced by the legacy database default of 1.
			AttemptNo:     -1,
			SourceType:    string(feed.AccessSourceUnknown),
			AttemptedAt:   e.clockNow(),
			ErrorCategory: string(feed.ErrorCategoryUnattempted),
			FailurePhase:  string(feed.FailurePhaseNotObserved),
			RetryDecision: reason,
			TargetDomain:  feed.TargetDomain(podcast.FeedURL),
			SourceURL:     feed.SanitizeFeedURL(podcast.FeedURL),
			IsFinalResult: true,
		}
		if err := PersistFeedAttempt(e.db, attempt); err != nil {
			logger.Infof("❌ 创建未尝试 Feed 历史失败 [PodcastID=%d]: %v", podcast.ID, err)
		}
	}
	return execution
}

// syncPodcast 同步单个播客
func (e *Executor) syncPodcast(
	ctx context.Context,
	workflow *models.Workflow,
	jobID uint,
	podcast models.Podcast,
) *models.JobExecution {
	execution, _ := e.syncPodcastWithAttempts(ctx, workflow, jobID, podcast)
	return execution
}

// A skipped or denied primary can be followed by a retryable public page
// error. Use observed outcomes only while the operation is still fetching.
func actionableFailure(primary *feed.AccessOutcome, attempts []feed.AttemptObservation) *feed.AccessOutcome {
	for i := len(attempts) - 1; i >= 0; i-- {
		a := &attempts[i].Outcome
		if a.SourceType != feed.AccessSourceAlternative {
			continue
		}
		switch a.ErrorCategory {
		case feed.ErrorCategoryNetwork, feed.ErrorCategoryTimeout, feed.ErrorCategoryServiceUnavailable, feed.ErrorCategoryRateLimited, feed.ErrorCategoryAdmission:
			return a
		}
	}
	return primary
}

func workflowObservations(collector *feed.AttemptCollector, active, batch context.Context) []feed.AttemptObservation {
	observed := collector.Observations()
	if len(observed) > 0 && errors.Is(context.Cause(active), context.DeadlineExceeded) && batch.Err() == nil {
		last := &observed[len(observed)-1]
		last.ActiveDeadline = last.Outcome.ErrorCategory == feed.ErrorCategoryCancelled || last.Outcome.FailurePhase == feed.FailurePhasePodcastSlot
	}
	return observed
}

func (e *Executor) syncPodcastWithAttempts(
	ctx context.Context,
	workflow *models.Workflow,
	jobID uint,
	podcast models.Podcast,
) (*models.JobExecution, []feed.AttemptObservation) {
	collector := &feed.AttemptCollector{}
	ctx = feed.WithAttemptRecorder(ctx, collector.Record)

	startTime := time.Now()

	// Prefer updating an existing execution row for this job+podcast (retry path)
	// so JobExecution remains the final-result projection; attempt history is #39.
	var execution models.JobExecution
	err := e.db.Where("job_id = ? AND podcast_id = ?", jobID, podcast.ID).
		Order("id DESC").
		First(&execution).Error
	if err != nil {
		execution = models.JobExecution{
			JobID:          jobID,
			PodcastID:      &podcast.ID,
			PodcastTitle:   podcast.Title,
			PodcastFeedURL: podcast.FeedURL,
			Status:         models.ExecutionStatusRunning,
		}
		if createErr := e.db.Create(&execution).Error; createErr != nil {
			logger.Infof("❌ 创建JobExecution失败 [PodcastID=%d]: %v", podcast.ID, createErr)
			execution.Status = models.ExecutionStatusFailed
			execution.ErrorMessage = fmt.Sprintf("创建记录失败: %v", createErr)
			execution.ProcessingTime = int(time.Since(startTime).Milliseconds())
			return &execution, collector.Observations()
		}
	} else {
		execution.Status = models.ExecutionStatusRunning
		execution.ErrorMessage = ""
		_ = e.db.Save(&execution).Error
	}

	logger.Infof("📡 [%s] 开始同步: %s", workflow.Name, podcast.Title)

	// 构建同步配置
	syncConfig := syncsvc.DefaultEpisodeSyncConfig
	syncConfig.WorkflowJobID = jobID
	syncConfig.WorkflowExecutionID = execution.ID
	rules := workflow.RulesConfig
	syncConfig.UsePublicEpisodeList = true

	var job models.Job
	if err := e.db.First(&job, jobID).Error; err != nil {
		execution.Status = models.ExecutionStatusFailed
		execution.ErrorMessage = "读取本轮任务时间失败"
		_ = e.db.Save(&execution).Error
		return &execution, collector.Observations()
	}

	_, windowStart, end, windowErr := jobEpisodeWindow(&job, workflow, rules.TimeRange)
	if windowErr != nil {
		execution.Status = models.ExecutionStatusFailed
		execution.ErrorMessage = "计算本轮时间范围失败"
		_ = e.db.Save(&execution).Error
		return &execution, collector.Observations()
	}
	syncConfig.TimeRangeEnd = &end
	syncConfig.WorkflowRules = &rules
	if models.OfficialReportTrigger(job.TriggeredBy) {
		syncConfig.OfficialWorkflowID = workflow.ID
	}

	// 应用规则配置 - 支持三种时间范围模式
	if rules.SinceLastUpdate() {
		start, err := originalStart(e.db, &job, podcast.ID, podcast.LastEpisodeSyncAt, execution.LogInfo)
		if err == nil && execution.LogInfo == "" {
			var from time.Time
			if start != nil {
				from = start.UTC()
			}
			execution.LogInfo = windowLogPrefix + from.Format(time.RFC3339Nano)
			err = e.db.Model(&execution).Update("log_info", execution.LogInfo).Error
		}
		if err != nil {
			execution.Status = models.ExecutionStatusFailed
			execution.ErrorMessage = "读取或保存增量起点失败"
			_ = e.db.Save(&execution).Error
			return &execution, collector.Observations()
		}
		syncConfig.WorkflowAfter = start
		syncConfig.Mode = syncsvc.SyncModeFull
	} else if rules.TimeRange > 0 && rules.TimeRangeMode != "all_time" {
		// 模式2：最近N天 - 指定天数范围
		syncConfig.Mode = syncsvc.SyncModeIncremental
		// 定时轮次把抓取回看扩展到 N+2/N+3 天（日报 3 / 周报 10 / 14 天 17），
		// 让晚到单集能入库；报告窗口仍按原 N 天合同（#756 §01）。
		fetchLookbackDays := rules.TimeRange
		if scheduledFetchLookbackExtended(&job, workflow) {
			fetchLookbackDays = ScheduledFetchLookbackDays(fetchLookbackDays)
		}
		start := windowStart.AddDate(0, 0, rules.TimeRange-fetchLookbackDays)
		syncConfig.WorkflowStart = &start
		syncConfig.TimeRangeDays = &fetchLookbackDays
		logger.Infof("⏱️  时间范围: %d天 (增量模式, 抓取回看 %d 天)", workflow.RulesConfig.TimeRange, fetchLookbackDays)

	} else {
		// 模式3：全部历史数据
		syncConfig.Mode = syncsvc.SyncModeFull

		logger.Infof("⏱️  时间范围: 全部历史数据")
	}

	// 执行同步。同节目并发边界（#462）：等待历史同步任务释放该节目的
	// 单集同步槽后再执行，避免并发写单集在 GUID 唯一索引上互相造成虚假
	// 失败。单档实际处理与来源准入分开计时，均服从批次截止。
	batchCtx := ctx
	ctx, cancelFeed := feed.WithActiveBudget(batchCtx, syncsvc.WorkflowFeedBudget, workerYield(ctx))
	defer cancelFeed()
	slotStarted := time.Now()
	releaseEpisodeSync, err := e.syncSvc.AcquirePodcastEpisodeSync(ctx, podcast.ID)
	logger.Infof("workflow timing job=%d podcast=%d phase=podcast_slot_wait ms=%d ok=%t",
		jobID, podcast.ID, time.Since(slotStarted).Milliseconds(), err == nil)
	if err != nil {
		execution.Status = models.ExecutionStatusFailed
		execution.ErrorMessage = fmt.Sprintf("等待节目同步槽失败: %v", err)
		execution.ProcessingTime = int(time.Since(startTime).Milliseconds())
		slot := feed.AccessOutcome{
			ErrorCategory: feed.ErrorCategoryUnattempted, FailurePhase: feed.FailurePhasePodcastSlot, SourceType: feed.AccessSourceUnknown,
			Admission: feed.AdmissionTiming{Phase: feed.FailurePhasePodcastSlot, Queue: time.Since(slotStarted)},
		}
		applyFeedAccessOutcome(&execution, &slot)
		collector.Record(slot)
		// The admission context already expired. Persist the terminal projection
		// on the executor's independent DB handle so retries can find it.
		if saveErr := e.db.Save(&execution).Error; saveErr != nil {
			logger.Errorf("同步等待超时后无法写入分项终态 job=%d podcast=%d: %v", jobID, podcast.ID, saveErr)
		}
		return &execution, workflowObservations(collector, ctx, batchCtx)
	}
	defer releaseEpisodeSync()

	result, err := e.syncSvc.SyncWorkflowEpisodes(
		batchCtx, ctx,
		podcast.ID,
		&silentReporter{}, // 不输出详细日志
		syncConfig,
	)
	var access *feed.AccessOutcome
	if result != nil {
		access = result.FeedAccess
		execution.StoreMs = result.StoreMs
	}
	observed := workflowObservations(collector, ctx, batchCtx)
	// 写入阶段中断时，已提交的单集和成功抓取的凭据仍有效。
	// 分项仍按失败处理，不能把部分写入视为已匹配或已收录。
	storeStarted := result != nil && result.StoreMs != nil
	if storeStarted {
		execution.EpisodesFound = result.Created + result.Updated
		execution.EpisodesCreated = result.Created
	}
	if result != nil || len(observed) > 0 || err != nil {
		if err != nil && ctx.Err() != nil && !storeStarted {
			access = &feed.AccessOutcome{ErrorCategory: feed.ErrorCategoryCancelled, FailurePhase: feed.FailurePhaseNotObserved, SourceType: feed.AccessSourceUnknown}
			// 已记录的中断与尚未开始的批次分项必须分开统计。
			if context.Cause(ctx) == context.DeadlineExceeded {
				access.ErrorCategory = feed.ErrorCategoryUnattempted
			}
			if len(observed) > 0 {
				last := &observed[len(observed)-1].Outcome
				switch last.ErrorCategory {
				case feed.ErrorCategoryCancelled, feed.ErrorCategoryUnattempted, feed.ErrorCategoryAdmission:
					access = last
				}
			}
		} else if err != nil && !storeStarted && (access == nil || access.ErrorCategory != feed.ErrorCategoryNone) {
			access = actionableFailure(access, observed)
			if access != nil && (result == nil || access != result.FeedAccess) {
				err = fmt.Errorf("备用来源 %s 抓取失败（%s）", access.TargetDomain, access.ErrorCategory)
			}
		}
		if access == nil {
			access = &feed.AccessOutcome{ErrorCategory: feed.ErrorCategoryNotObserved, SourceType: feed.AccessSourceUnknown, FailurePhase: feed.FailurePhaseNotObserved}
		}
		execution.FeedFailurePhase = ""
		applyFeedAccessOutcome(&execution, access)
	}

	processingTime := int(time.Since(startTime).Milliseconds())

	// 更新执行记录
	if err != nil {
		execution.Status = models.ExecutionStatusFailed
		execution.ErrorMessage = err.Error()
		logger.Infof("❌ [%s] 同步失败: %s - %v", workflow.Name, podcast.Title, err)
	} else {
		execution.Status = models.ExecutionStatusSuccess
		execution.EpisodesMatched = result.Created + result.Updated // 先设置为同步结果

		days := workflow.RulesConfig.TimeRange

		_, start, end, windowErr := jobEpisodeWindow(&job, workflow, days)
		if windowErr == nil {
			var matchedCount int64
			if err := workflowEpisodesInWindow(e.db, start, end).
				Where("podcast_id = ?", podcast.ID).Count(&matchedCount).Error; err == nil {
				execution.EpisodesMatched = int(matchedCount)
			}
		}

		logger.Infof("✅ [%s] 同步完成: %s - 新增:%d, 更新:%d, 匹配:%d (耗时:%dms)",
			workflow.Name, podcast.Title,
			result.Created, result.Updated, execution.EpisodesMatched, processingTime)
	}

	execution.ProcessingTime = processingTime
	e.db.Save(&execution)

	// Attempt history is recorded by runBatchPass so retry decisions from
	// DecideBatchRetry can be attached on the real path (#39).
	return &execution, observed
}

// recordFeedAttempt persists one safe attempt. attemptNo<=0 means "next".
// FailurePhase is copied from the JobExecution final projection (set from
// AccessOutcome via applyFeedAccessOutcome). retryDecision is the batch-policy
// Reason for this attempt (may be empty until collectDueRetries patches it).
func (e *Executor) recordFeedAttempt(jobID uint, podcast *models.Podcast, execution *models.JobExecution, _ int, retryDecision string) {
	e.recordObservedFeedAttempts(jobID, podcast, execution, nil, retryDecision)
}

func (e *Executor) recordObservedFeedAttempts(
	jobID uint,
	podcast *models.Podcast,
	execution *models.JobExecution,
	observations []feed.AttemptObservation,
	retryDecision string,
) {
	if e == nil || e.db == nil || podcast == nil || execution == nil {
		return
	}
	if !e.db.Migrator().HasTable(&models.JobFeedAttempt{}) {
		return
	}
	if len(observations) == 0 {
		observations = []feed.AttemptObservation{{
			Outcome:    accessOutcomeFromExecution(execution),
			ObservedAt: time.Now(),
		}}
	}

	var count int64
	_ = e.db.Model(&models.JobFeedAttempt{}).
		Where("job_id = ? AND podcast_id = ?", jobID, podcast.ID).
		Count(&count).Error

	finalIndex := len(observations) - 1
	for i := len(observations) - 1; i >= 0; i-- {
		if accessOutcomeMatchesExecution(observations[i].Outcome, execution) {
			finalIndex = i
			break
		}
	}
	_ = e.db.Model(&models.JobFeedAttempt{}).
		Where("job_id = ? AND podcast_id = ? AND is_final_result = ?", jobID, podcast.ID, true).
		Update("is_final_result", false).Error

	for i := range observations {
		observation := observations[i]
		outcome := observation.Outcome
		decision := ""
		// A direct UA ACL refusal is already terminal even when a verified
		// alternative later becomes the selected final result. Keep that causal
		// decision on the direct upstream row instead of losing it when the
		// alternative result is projected as final.
		if outcome.ErrorCategory == feed.ErrorCategoryUserAgentDenied {
			decision = "user_agent_denied_no_retry"
		}
		if i == finalIndex {
			if retryDecision != "" {
				decision = retryDecision
			}
			// The sync service may enrich the selected result after the Fetcher
			// returns (notably alternative identity verification).
			outcome.IdentityVerification = execution.FeedIdentityVerification
		}
		attemptedAt := observation.ObservedAt
		if attemptedAt.IsZero() {
			attemptedAt = time.Now()
		}
		attempt := &models.JobFeedAttempt{
			JobID:                jobID,
			PodcastID:            &podcast.ID,
			AttemptNo:            int(count) + i + 1,
			SourceType:           string(outcome.SourceType),
			AttemptedAt:          attemptedAt,
			HTTPStatus:           outcome.HTTPStatus,
			ErrorCategory:        string(outcome.ErrorCategory),
			FailurePhase:         string(outcome.FailurePhase),
			RetryDecision:        decision,
			IdentityVerification: outcome.IdentityVerification,
			TargetDomain:         outcome.TargetDomain,
			SourceURL:            outcome.SourceURL,
			IsFinalResult:        i == finalIndex,
			UserAgentGateState:   outcome.UserAgentGateState,
			UserAgentProbeResult: outcome.UserAgentProbeResult,
			UserAgentApprovedBy:  outcome.UserAgentApprovedBy,
			UserAgentApprovedAt:  outcome.UserAgentApprovedAt,
			UserAgentLastProbeAt: outcome.UserAgentLastProbeAt,
		}
		attempt.ConnectMs, attempt.FirstByteMs = outcome.ConnectMs, outcome.FirstByteMs
		if outcome.Admission.Observed || outcome.Admission.Queue > 0 || outcome.Admission.Spacing > 0 || outcome.Admission.Phase != "" {
			queue, spacing := outcome.Admission.Queue.Milliseconds(), outcome.Admission.Spacing.Milliseconds()
			attempt.QueueMs, attempt.SpacingMs = &queue, &spacing
		}
		if outcome.SourceType != feed.AccessSourceSharedCache && outcome.Admission.Phase == "" && (outcome.ResponseTimeMs > 0 || outcome.HTTPStatus != nil || outcome.FailurePhase == feed.FailurePhaseRequest || outcome.FailurePhase == feed.FailurePhaseSent) {
			ms := int64(outcome.ResponseTimeMs)
			attempt.RequestMs = &ms
		}
		_ = PersistFeedAttempt(e.db, attempt)
	}
}

func accessOutcomeFromExecution(execution *models.JobExecution) feed.AccessOutcome {
	return feed.AccessOutcome{
		HTTPStatus:           execution.FeedHTTPStatus,
		ErrorCategory:        feed.ErrorCategory(execution.FeedErrorCategory),
		FailurePhase:         feed.FailurePhase(execution.FeedFailurePhase),
		TargetDomain:         execution.FeedTargetDomain,
		RetryAfter:           execution.FeedRetryAfter,
		SourceType:           feed.AccessSource(execution.FeedSourceType),
		SourceURL:            execution.FeedSourceURL,
		IdentityVerification: execution.FeedIdentityVerification,
		UserAgentGateState:   execution.FeedUserAgentGateState,
		UserAgentProbeResult: execution.FeedUserAgentProbeResult,
		UserAgentApprovedBy:  execution.FeedUserAgentApprovedBy,
		UserAgentApprovedAt:  execution.FeedUserAgentApprovedAt,
		UserAgentLastProbeAt: execution.FeedUserAgentLastProbeAt,
	}
}

func accessOutcomeMatchesExecution(outcome feed.AccessOutcome, execution *models.JobExecution) bool {
	if execution == nil {
		return false
	}
	return string(outcome.SourceType) == execution.FeedSourceType &&
		string(outcome.ErrorCategory) == execution.FeedErrorCategory &&
		outcome.SourceURL == execution.FeedSourceURL
}

func applyFeedAccessOutcome(execution *models.JobExecution, outcome *feed.AccessOutcome) {
	if execution == nil || outcome == nil {
		return
	}
	execution.FeedHTTPStatus = outcome.HTTPStatus
	execution.FeedErrorCategory = string(outcome.ErrorCategory)
	execution.FeedTargetDomain = outcome.TargetDomain
	execution.FeedResponseTimeMs = outcome.ResponseTimeMs
	execution.FeedRetryAfter = outcome.RetryAfter
	execution.FeedETag = outcome.ETag
	execution.FeedLastModified = outcome.LastModified
	execution.FeedCacheControl = outcome.CacheControl
	execution.FeedExpires = outcome.Expires
	execution.FeedAge = outcome.Age
	execution.FeedResponseBytes = outcome.ResponseBytes
	execution.FeedSourceType = string(outcome.SourceType)
	execution.FeedSourceURL = outcome.SourceURL
	execution.FeedIdentityVerification = outcome.IdentityVerification
	execution.FeedCacheStatus = string(outcome.CacheStatus)
	execution.FeedFreshness = string(outcome.Freshness)
	execution.FeedEgressID = outcome.EgressID
	execution.FeedSnapshotRetrievedAt = outcome.RetrievedAt
	execution.FeedCircuitState = string(outcome.CircuitState)
	execution.FeedUserAgentGateState = outcome.UserAgentGateState
	execution.FeedUserAgentProbeResult = outcome.UserAgentProbeResult
	execution.FeedUserAgentApprovedBy = outcome.UserAgentApprovedBy
	execution.FeedUserAgentApprovedAt = outcome.UserAgentApprovedAt
	execution.FeedUserAgentLastProbeAt = outcome.UserAgentLastProbeAt
	// Copy connection-stage diagnosis from the live fetch onto the final
	// projection and attempt history (#39).
	if outcome.FailurePhase != "" && outcome.FailurePhase != feed.FailurePhaseNotObserved {
		execution.FeedFailurePhase = string(outcome.FailurePhase)
	} else if outcome.FailurePhase == feed.FailurePhaseNotObserved {
		execution.FeedFailurePhase = string(feed.FailurePhaseNotObserved)
	}
}

// finalizeJob aggregates execution outcomes, holds finalizing until one report
// is persisted (or generation fails with an explicit terminal status), then
// releases the active-job slot by writing a terminal status (#38).
func (e *Executor) finalizeJob(ctx context.Context, job *models.Job, executions []*models.JobExecution, workflow *models.Workflow) {
	var successCount, failedCount, skippedCount int
	var totalEpisodes int

	for _, exec := range executions {
		switch exec.Status {
		case models.ExecutionStatusSuccess:
			successCount++
			totalEpisodes += exec.EpisodesCreated
		case models.ExecutionStatusFailed:
			failedCount++
		case models.ExecutionStatusSkipped:
			skippedCount++
		}
	}

	terminal := finalJobStatus(successCount, failedCount, len(executions))

	job.PodcastsProcessed = len(executions)
	job.EpisodesFound = totalEpisodes
	job.EpisodesCreated = totalEpisodes
	job.ErrorCount = failedCount
	if err := MarkJobFinalizing(e.db, job); err != nil {
		logger.Warnf("任务无法进入收尾，停止生成和通知 [JobID=%d]: %v", job.ID, err)
		e.abortPublication(job, models.JobStatusRunning, err)
		e.refreshFinalJob(job)
		return
	}

	logger.Infof("📊 Job 进入 finalizing，生成报告 [ID=%d] - 成功:%d, 失败:%d, 跳过:%d",
		job.ID, successCount, failedCount, skippedCount)

	e.db.Model(&models.Workflow{}).
		Where("id = ?", job.WorkflowID).
		Update("last_job_id", job.ID)

	job.Timing = &models.JobTiming{}
	if job.StartTime != nil {
		elapsed := time.Since(*job.StartTime).Milliseconds()
		job.Timing.Fetch = &elapsed
	}
	for _, execution := range executions {
		if execution != nil && execution.StoreMs != nil && (job.Timing.Store == nil || *execution.StoreMs > *job.Timing.Store) {
			job.Timing.Store = execution.StoreMs
		}
	}
	shouldNotify := e.notifier.Enabled() && terminal == models.JobStatusCompleted && job.TriggeredBy == "cron"
	if shouldNotify {
		job.Timing.MailStatus = models.MailUnconfirmed
	}
	reportGen := NewReportGenerator(e.db, e.summarizer)
	report, err := reportGen.generateForJob(ctx, job, workflow, terminal)
	if err != nil {
		logger.Warnf("报告提交失败 [JobID=%d]: %v", job.ID, err)
		e.abortPublication(job, models.JobStatusFinalizing, err)
		e.refreshFinalJob(job)
		return
	}

	terminal = reportTerminal(job, terminal, report.MatchedCount)
	job.Status = terminal
	job.EndTime = &report.GeneratedAt
	job.EpisodesMatched = report.MatchedCount
	// Notification is outside the publication transaction. A lost response
	// cannot make the committed report unreadable or authorize another send.
	if shouldNotify {
		started := time.Now()
		outcome, err := e.notifier.SendReport(report.Title, reportMailBody(report))
		job.Timing.MailStatus = outcome
		elapsed := time.Since(started).Milliseconds()
		job.Timing.Mail = &elapsed
		if err != nil {
			logger.Warnf("发送邮件通知失败 [JobID=%d]: %v", job.ID, err)
		}
	}
	if err := e.db.Model(&models.Job{}).Where("id=? AND status=?", job.ID, terminal).Select("Timing").Updates(job).Error; err != nil {
		logger.Warnf("记录任务耗时失败 [JobID=%d]: %v", job.ID, err)
	}
}

// The web view renders coverage from report_stats. SMTP gets only Markdown,
// so keep the same coverage facts beside the summary in that copy as well.
func reportMailBody(report *models.Report) string {
	switch report.DeriveAIStatus() {
	case models.AIStatusSampling:
		return fmt.Sprintf("> 本次摘要采用抽样，仅覆盖 %d/%d 集。\n\n%s", report.LLMSummaryCovered, report.LLMSummaryTotal, report.Content)
	case models.AIStatusPartial:
		return fmt.Sprintf("> 本次摘要仅覆盖 %d/%d 集。\n\n%s", report.LLMSummaryCovered, report.LLMSummaryTotal, report.Content)
	default:
		return report.Content
	}
}

func (e *Executor) abortPublication(job *models.Job, expected models.JobStatus, cause error) {
	// A late worker must not override cancellation, another publisher
	// or an ambiguous commit. Preserve the gap for inspection on failure.
	status := models.JobStatusFailed
	if errors.Is(cause, context.Canceled) {
		status = models.JobStatusCancelled
	}
	err := e.db.Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&models.Job{}).
			Where("id=? AND status=?", job.ID, expected).
			Where("NOT EXISTS (SELECT 1 FROM reports WHERE job_id=?)", job.ID).
			Updates(map[string]any{"status": status, "end_time": time.Now()})
		if result.Error != nil || result.RowsAffected == 0 {
			return result.Error
		}
		if models.OfficialReportTrigger(job.TriggeredBy) && tx.Migrator().HasTable(&models.FeedGap{}) {
			return registerReportGaps(tx, job, nil)
		}
		return nil
	})
	if err != nil {
		logger.Warnf("记录报告失败状态异常 [JobID=%d]: %v", job.ID, err)
	}
}

func (e *Executor) refreshFinalJob(job *models.Job) {
	var saved models.Job
	if err := e.db.First(&saved, job.ID).Error; err != nil {
		logger.Warnf("核对任务状态失败 [JobID=%d]: %v", job.ID, err)
		return
	}
	*job = saved
}

func finalJobStatus(successCount, failedCount, executionCount int) models.JobStatus {
	_ = executionCount
	switch feed.BatchTerminalStatus(successCount, failedCount) {
	case "partial":
		return models.JobStatusPartial
	case "failed":
		return models.JobStatusFailed
	default:
		return models.JobStatusCompleted
	}
}

// updateJobStatus 更新Job状态和错误信息
func (e *Executor) updateJobStatus(job *models.Job, status models.JobStatus, errorMsg string) {
	job.Status = status
	job.ErrorCount = 1 // 简单处理，设置为1表示有错误

	endTime := time.Now()
	job.EndTime = &endTime

	if err := e.db.Save(job).Error; err != nil {
		logger.Infof("❌ 更新Job状态失败: %v", err)
	}
}

// silentReporter 静默进度报告器（用于工作流执行，避免日志过多）
type silentReporter struct{}

func (r *silentReporter) Report(msg string)                                {}
func (r *silentReporter) ReportSuccess(msg string)                         {}
func (r *silentReporter) ReportError(msg string)                           {}
func (r *silentReporter) ReportProgress(current, total int, msg string)    {}
func (r *silentReporter) ReportSkip(reason syncsvc.SkipReason, msg string) {}
func (r *silentReporter) ReportSummary(summary *syncsvc.SyncSummary)       {}
func (r *silentReporter) Close()                                           {}

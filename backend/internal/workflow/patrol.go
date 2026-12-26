package workflow

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"magicpodcast/internal/feed"
	"magicpodcast/internal/logger"
	"magicpodcast/internal/models"
	"magicpodcast/internal/utils"

	"github.com/robfig/cron/v3"
	"gorm.io/gorm"
)

// PatrolKindPatrolFailed 巡检自身失败的可见记录（workflow_id=0）。
const PatrolKindPatrolFailed = "patrol_failed"

// PatrolWindow 是每日巡检的核对窗口。
var PatrolWindow = 24 * time.Hour

// slowRunFixedBudget 样本不足时的固定耗时预算：单轮批次网络窗口上限。
// 依据：批次执行器 batchDuration 默认 10 分钟（feed.DefaultBatchDuration）。
var slowRunFixedBudget = 10 * time.Minute

const (
	slowRunMinSamples     = 3
	slowRunMedianMultiple = 2
	patrolSlotTolerance   = 6 * time.Hour
)

// PatrolRunSummary 汇总一次巡检的观察结果。
type PatrolRunSummary struct {
	CheckedAt      time.Time         `json:"checked_at"`
	WindowStart    time.Time         `json:"window_start"`
	Workflows      int               `json:"workflows"`
	Detected       int               `json:"detected"`
	Reopened       int               `json:"reopened"`
	Archived       int               `json:"archived"`
	Updated        int               `json:"updated"`
	ByKind         map[string]int    `json:"by_kind"`
	DisabledSeen   int               `json:"disabled_seen"`
	ManualNotCount int               `json:"manual_runs_not_counted"`
	FixedBudgets   map[string]string `json:"fixed_budgets,omitempty"`
}

type patrolFinding struct {
	WorkflowID  uint
	CycleKey    string
	Kind        string
	ObjectKey   string
	Impact      string
	Reason      string
	ManualHint  string
	historyOnly bool
	recovery    *patrolRecovery
}

var patrolLock sync.Mutex
var ErrPatrolBusy = errors.New("巡检正在运行")

// RunDailyPatrol 手动入口与每日调度共用互斥和断点。
func RunDailyPatrol(ctx context.Context, db *gorm.DB, now time.Time) (PatrolRunSummary, error) {
	return runPatrol(ctx, db, now, false)
}

func (run *patrolRun) inspect(ctx context.Context, db *gorm.DB, now time.Time) (PatrolRunSummary, error) {
	now = now.UTC()
	windowStart := now.Add(-PatrolWindow)
	summary := PatrolRunSummary{
		CheckedAt:      now,
		WindowStart:    windowStart,
		ByKind:         map[string]int{},
		FixedBudgets:   map[string]string{},
		ManualNotCount: -1,
	}

	workflows, err := patrolPages[models.Workflow](db, func(row models.Workflow) uint { return row.ID })
	if err != nil {
		return summary, err
	}
	summary.Workflows = len(workflows)
	windowJobs, err := patrolPages[models.Job](db.Where("julianday(created_at) BETWEEN julianday(?) AND julianday(?)", windowStart, now), func(row models.Job) uint { return row.ID })
	if err != nil {
		return summary, err
	}
	summary.ManualNotCount = 0

	detected := make([]patrolFinding, 0, 8)
	// 每个工作流独立核对；停用工作流不产生漏跑/重复（停用不误报），
	// 但窗口内已有的失败/摘要证据仍然核对。
	for i := range workflows {
		workflow := &workflows[i]
		workflowJobs := jobsForWorkflow(windowJobs, workflow.ID)
		summary.ManualNotCount += countByTrigger(workflowJobs, "manual")
		run.phase("compute", workflow.ID)
		if workflow.IsEnabled {
			detected = append(detected, patrolSlotFindings(workflow, workflowJobs, windowStart, now)...)
		}
		run.phase("workflow", workflow.ID)
		for len(workflowJobs) > 0 {
			n := min(len(workflowJobs), patrolPageSize)
			batch := workflowJobs[:n]
			evidence, err := patrolEvidenceFindings(ctx, db, workflow, batch, summary.FixedBudgets)
			if err != nil {
				return summary, err
			}
			detected = append(detected, evidence...)
			gaps, err := patrolCoverageGaps(db, batch)
			if err != nil {
				return summary, err
			}
			detected = append(detected, gaps...)
			workflowJobs = workflowJobs[n:]
		}
	}
	run.phase("reports", 0)
	summaries, err := patrolSummaryFindings(ctx, db, windowStart, now)
	if err != nil {
		return summary, err
	}
	detected = append(detected, summaries...)
	run.phase("late", 0)
	late, err := patrolLateArrivalFindings(ctx, db, workflows)
	if err != nil {
		return summary, err
	}
	detected = append(detected, late...)

	open, err := loadOpenFindings(db)
	if err != nil {
		return summary, err
	}
	run.phase("plan", 0)
	if err := run.commitFindings(db, open, detected, &summary); err != nil {
		return summary, err
	}
	logger.Infof("🔍 每日巡检完成：工作流 %d，检测 %d，更新 %d，归档 %d，重开 %d",
		summary.Workflows, summary.Detected, summary.Updated, summary.Archived, summary.Reopened)
	return summary, nil
}

// patrolSlotFindings 按计划时刻核对漏跑与重复执行。手动运行只记录数量，
// 不抵扣定时任务；追赶（cron-catchup）视为对应周期的正式轮次。
func patrolSlotFindings(workflow *models.Workflow, jobs []models.Job, windowStart, now time.Time) []patrolFinding {
	schedule, err := parseWorkflowSchedule(workflow.Schedule)
	if err != nil {
		return nil
	}
	// 按调度器本地时区计算，再用绝对时刻关联。每个任务只能归属一个计划点。
	if workflow.CreatedAt.After(windowStart) {
		windowStart = workflow.CreatedAt
	}
	if workflow.ScheduleSince != nil && workflow.ScheduleSince.After(windowStart) {
		windowStart = *workflow.ScheduleSince
	}
	slots := plannedSlots(schedule, windowStart.In(time.Local), now)
	findings := make([]patrolFinding, 0, 2)
	groups := make(map[int][]string)
	manuals := make(map[int]int)
	for _, job := range jobs {
		index := matchPlannedSlot(job, slots)
		if index < 0 {
			continue
		}
		switch job.TriggeredBy {
		case "cron", "cron-catchup":
			groups[index] = append(groups[index], fmt.Sprint(job.ID))
		case "manual":
			manuals[index]++
		}
	}
	for i, slot := range slots {
		slotKey := slot.UTC().Format(time.RFC3339)
		matchedIDs := groups[i]
		matched, manual := len(matchedIDs), manuals[i]
		if matched == 0 {
			findings = append(findings, patrolFinding{
				WorkflowID: workflow.ID,
				CycleKey:   slotKey,
				Kind:       models.PatrolKindMissedRun,
				Impact:     "该计划周期没有执行记录，读者当期未收到报告",
				Reason:     fmt.Sprintf("计划时刻 %s 在窗口内无 cron/cron-catchup 任务（手动 %d 次不抵扣）", slot.Local().Format("2006-01-02 15:04"), manual),
			})
			continue
		}
		if matched > 1 {
			findings = append(findings, patrolFinding{
				WorkflowID: workflow.ID,
				CycleKey:   slotKey,
				Kind:       models.PatrolKindDuplicateRun,
				ObjectKey:  "",
				Impact:     fmt.Sprintf("同一周期执行了 %d 次（任务 %s）", matched, strings.Join(matchedIDs, ", ")),
				Reason:     "同一计划周期存在多个定时/追赶任务；正式收录去重保证报告不重复推荐，但耗时与请求翻倍",
			})
		}
	}
	return findings
}

// patrolEvidenceFindings 核对窗口内任务的节目失败、报告缺失与慢任务。
func patrolEvidenceFindings(ctx context.Context, db *gorm.DB, workflow *models.Workflow, jobs []models.Job, fixedBudgets map[string]string) ([]patrolFinding, error) {
	findings := make([]patrolFinding, 0, 4)
	jobIDs := make([]uint, 0, len(jobs))
	for _, job := range jobs {
		jobIDs = append(jobIDs, job.ID)
	}
	if len(jobIDs) == 0 {
		return findings, nil
	}
	// 报告缺失：终态任务没有报告行。
	var jobsWithReport []uint
	if err := db.Model(&models.Report{}).
		Where("job_id IN ? AND deleted_at IS NULL", jobIDs).
		Distinct("job_id").Pluck("job_id", &jobsWithReport).Error; err != nil {
		return nil, err
	}
	withReport := make(map[uint]bool, len(jobsWithReport))
	for _, id := range jobsWithReport {
		withReport[id] = true
	}
	for _, job := range jobs {
		if job.Status != models.JobStatusCompleted && job.Status != models.JobStatusPartial {
			continue
		}
		if withReport[job.ID] {
			continue
		}
		findings = append(findings, patrolFinding{
			WorkflowID: workflow.ID,
			CycleKey:   jobCycleKey(job),
			Kind:       models.PatrolKindReportMissing,
			ObjectKey:  fmt.Sprintf("job:%d", job.ID),
			Impact:     "任务已完成但没有可读报告",
			Reason:     fmt.Sprintf("任务 %d（%s）终态为 %s 但无报告行", job.ID, job.TriggeredBy, job.Status),
			ManualHint: "可在工作流执行历史打开该任务核对，或对源任务重跑一次",
		})
	}

	// 节目失败：窗口任务中最终失败的执行（按节目合并）。
	failedExecs, err := patrolPages[models.JobExecution](db.Where("job_id IN ? AND status = ? AND podcast_id IS NOT NULL", jobIDs, models.ExecutionStatusFailed), func(row models.JobExecution) uint { return row.ID })
	if err != nil {
		return nil, err
	}
	for _, exec := range failedExecs {
		if exec.PodcastID == nil {
			continue
		}
		key := fmt.Sprintf("podcast:%d/job:%d", *exec.PodcastID, exec.JobID)
		resolved, err := patrolResolved(db, models.WorkflowPatrolFinding{Kind: models.PatrolKindFeedFailed, ObjectKey: key})
		if err != nil {
			return nil, err
		}
		if resolved {
			continue
		}
		var recovery *patrolRecovery
		// 仅从已结束的定时任务取原报告区间，不依据当前改动后的时间范围回填。
		for _, job := range jobs {
			if job.ID != exec.JobID || models.IsActiveJobStatus(job.Status) || (job.TriggeredBy != "cron" && job.TriggeredBy != "cron-catchup") {
				continue
			}
			var report models.Report
			if err := db.Select("id", "job_id", "time_range_start", "time_range_end", "generated_at").Where("job_id=?", job.ID).Limit(1).Find(&report).Error; err != nil {
				return nil, err
			}
			recovery = &patrolRecovery{job: job, report: report, execution: exec, podcastID: *exec.PodcastID, url: exec.PodcastFeedURL, from: report.TimeRangeStart, until: report.TimeRangeEnd}
		}
		findings = append(findings, patrolFinding{
			recovery:   recovery,
			WorkflowID: workflow.ID,
			CycleKey:   jobCycleKeyByIDs(jobs, exec.JobID),
			Kind:       models.PatrolKindFeedFailed,
			ObjectKey:  key,
			Impact:     fmt.Sprintf("节目 %q 当期未抓取成功，报告可能缺该节目内容", exec.PodcastTitle),
			Reason:     truncateReason(exec.ErrorMessage),
		})
	}

	if db.Migrator().HasTable(&models.FeedGap{}) {
		var gaps []models.FeedGap
		if err := db.Where("job_id IN ? AND workflow_id=?", jobIDs, workflow.ID).Find(&gaps).Error; err != nil {
			return nil, err
		}
		for _, g := range gaps {
			if GapComplete(g) {
				continue
			}
			key := fmt.Sprintf("podcast:%d/job:%d", g.PodcastID, g.JobID)
			present := false
			for _, f := range findings {
				if f.ObjectKey == key && f.Kind == models.PatrolKindFeedFailed {
					present = true
					break
				}
			}
			if !present {
				if err := EvaluateGap(db, &g, patrolReferenceTime(db)); err != nil {
					return nil, err
				}
				if !GapComplete(g) {
					findings = append(findings, patrolFinding{WorkflowID: workflow.ID, CycleKey: jobCycleKeyByIDs(jobs, g.JobID), Kind: models.PatrolKindFeedFailed, ObjectKey: key, Impact: fmt.Sprintf("节目 %d 报告范围覆盖不足", g.PodcastID), Reason: g.Evidence})
				}
			}
		}
	}

	// 慢任务：与同工作流同触发方式的近期正常样本比较；样本不足用固定预算。
	for _, job := range jobs {
		if job.TriggeredBy != "cron" && job.TriggeredBy != "cron-catchup" && job.TriggeredBy != "manual" {
			continue
		}
		if !measuredJob(job) {
			continue
		}
		duration := job.EndTime.Sub(*job.StartTime)
		threshold, basis := slowRunThreshold(db, workflow.ID, job.TriggeredBy, fixedBudgets, job)
		if duration <= threshold {
			continue
		}
		isHistory, recoveryErr := patrolResolved(db, models.WorkflowPatrolFinding{WorkflowID: workflow.ID, Kind: models.PatrolKindSlowRun, ObjectKey: fmt.Sprintf("job:%d", job.ID)})
		if recoveryErr != nil {
			return nil, recoveryErr
		}
		if isHistory {
			continue
		}
		findings = append(findings, patrolFinding{
			WorkflowID:  workflow.ID,
			CycleKey:    jobCycleKey(job),
			Kind:        models.PatrolKindSlowRun,
			ObjectKey:   fmt.Sprintf("job:%d", job.ID),
			Impact:      fmt.Sprintf("任务 %d 耗时 %s，超过阈值 %s", job.ID, formatPatrolDuration(duration), formatPatrolDuration(threshold)),
			Reason:      basis + timingReason(job),
			historyOnly: duration <= slowRunFixedBudget && !persistentSlow(db, job, threshold),
		})
	}
	return findings, nil
}

// patrolSummaryFindings 核对窗口内报告的摘要失败与部分覆盖。主动抽样是
// 设计内行为，不作为异常；已发送结果未知（待核实）只提示人工。
func patrolSummaryFindings(ctx context.Context, db *gorm.DB, windowStart, now time.Time) ([]patrolFinding, error) {
	reports, err := patrolPages[models.Report](db.Where("julianday(generated_at) BETWEEN julianday(?) AND julianday(?)", windowStart, now), func(row models.Report) uint { return row.ID })
	if err != nil {
		return nil, err
	}
	findings := make([]patrolFinding, 0, 2)
	for i := range reports {
		report := &reports[i]
		status := report.DeriveAIStatus()
		var workflowID uint
		if err := db.Model(&models.Job{}).Select("workflow_id").Where("id = ?", report.JobID).
			Scan(&workflowID).Error; err != nil {
			return nil, err
		} else if workflowID == 0 {
			continue
		}
		switch status {
		case models.AIStatusPendingVerification, models.AIStatusNotGenerated, models.AIStatusIncomplete:
			hint := ""
			impact := fmt.Sprintf("报告 %q 摘要未生成，完整单集清单仍可阅读", report.Title)
			if status == models.AIStatusPendingVerification {
				impact = fmt.Sprintf("报告 %q 的摘要结果待核实", report.Title)
			}
			if report.LLMErrorKind == "content_rejected" {
				hint = "内容审核拒绝需人工确认后，可在报告页显式重试摘要"
			} else if status == models.AIStatusPendingVerification {
				hint = "生成结果未知，需人工核对后显式重试（系统不会自动重发）"
			}
			findings = append(findings, patrolFinding{
				WorkflowID: workflowID,
				CycleKey:   report.GeneratedAt.UTC().Format(time.RFC3339),
				Kind:       models.PatrolKindSummaryFailed,
				ObjectKey:  fmt.Sprintf("report:%d", report.ID),
				Impact:     impact,
				Reason:     truncateReason(report.LLMError),
				ManualHint: hint,
			})
		case models.AIStatusPartial:
			findings = append(findings, patrolFinding{
				WorkflowID: workflowID,
				CycleKey:   report.GeneratedAt.UTC().Format(time.RFC3339),
				Kind:       models.PatrolKindSummaryPartial,
				ObjectKey:  fmt.Sprintf("report:%d", report.ID),
				Impact:     fmt.Sprintf("报告 %q 摘要覆盖 %d/%d", report.Title, report.LLMSummaryCovered, report.LLMSummaryTotal),
				Reason:     fmt.Sprintf("覆盖缺口原因：%s；错误类别：%s", coverageLimitText(report.LLMCoverageLimited), report.LLMErrorKind),
			})
		}
	}
	return findings, nil
}

// patrolLateArrivalFindings 核对各工作流当前晚到候选中的证据异常
// （available_then：已入库、当期抓取成功却未入选），供人工核对当期执行历史。
func patrolLateArrivalFindings(ctx context.Context, db *gorm.DB, workflows []models.Workflow) ([]patrolFinding, error) {
	findings := make([]patrolFinding, 0, 2)
	for i := range workflows {
		workflow := &workflows[i]
		if run, ok := db.Statement.Context.Value(runContextKey{}).(*patrolRun); ok {
			run.phase("late", workflow.ID)
		}
		if !scheduledLateArrivalEnabled(&models.Job{TriggeredBy: "cron"}, workflow, utils.TimeRangeModeDaily) {
			continue
		}
		var report models.Report
		err := db.Table("reports").
			Select("reports.id,reports.job_id,reports.generated_at,reports.time_range_start").
			Joins("JOIN jobs ON jobs.id = reports.job_id AND jobs.deleted_at IS NULL").
			Where("reports.deleted_at IS NULL AND jobs.workflow_id = ? AND jobs.triggered_by IN ?", workflow.ID, []string{"cron", "cron-catchup"}).
			Order("julianday(reports.time_range_end) DESC,reports.id DESC").Limit(1).Scan(&report).Error
		if err != nil {
			return nil, err
		}
		if report.ID == 0 || report.TimeRangeStart.IsZero() {
			continue
		}
		rg := NewReportGenerator(db, nil)
		lookback := ScheduledFetchLookbackDays(workflow.RulesConfig.TimeRange)
		extendedStart := report.TimeRangeStart.AddDate(0, 0, -(lookback - workflow.RulesConfig.TimeRange))
		var successfulPodcastIDs []uint
		if err := db.Model(&models.JobExecution{}).
			Where("job_id = ? AND status = ? AND podcast_id IS NOT NULL", report.JobID, models.ExecutionStatusSuccess).
			Distinct("podcast_id").Pluck("podcast_id", &successfulPodcastIDs).Error; err != nil {
			return nil, err
		} else if len(successfulPodcastIDs) == 0 {
			continue
		}
		candidates, err := rg.lateArrivalCandidates(successfulPodcastIDs, extendedStart, report.TimeRangeStart)
		if err != nil {
			return nil, err
		}
		if len(candidates) == 0 {
			continue
		}
		decisions, err := rg.DecideLateArrivals(workflow, candidates)
		if err != nil {
			return nil, err
		}
		for _, decision := range decisions {
			if decision.Reason != LateArrivalAvailableThen {
				continue
			}
			findings = append(findings, patrolFinding{
				WorkflowID: workflow.ID,
				CycleKey:   report.GeneratedAt.UTC().Format(time.RFC3339),
				Kind:       models.PatrolKindLateGap,
				ObjectKey:  fmt.Sprintf("podcast:%d/episode:%d", decision.PodcastID, decision.EpisodeID),
				Impact:     fmt.Sprintf("单集 %d 在遗漏期已入库且抓取成功，却未入选当期报告", decision.EpisodeID),
				Reason:     "晚到核对证据异常：需人工核对当期执行历史；系统不会悄悄补收",
				ManualHint: "在执行历史核对该节目当期任务；确认后可用历史修正预览并显式补收",
			})
		}
	}
	return findings, nil
}

func findingIdentity(finding patrolFinding) string {
	return fmt.Sprintf("%d|%s|%s|%s", finding.WorkflowID, finding.CycleKey, finding.Kind, finding.ObjectKey)
}

func loadOpenFindings(db *gorm.DB) (map[string]models.WorkflowPatrolFinding, error) {
	rows, err := patrolPages[models.WorkflowPatrolFinding](db.Where("status = ?", models.PatrolStatusOpen), func(row models.WorkflowPatrolFinding) uint { return row.ID })
	if err != nil {
		return nil, err
	}
	out := make(map[string]models.WorkflowPatrolFinding, len(rows))
	for i := range rows {
		row := rows[i]
		out[findingIdentity(patrolFinding{WorkflowID: row.WorkflowID, CycleKey: row.CycleKey, Kind: row.Kind, ObjectKey: row.ObjectKey})] = row
	}
	return out, nil
}

// updateRecurringFinding 更新复现项：持续异常每次巡检确认都累计次数
// （单次巡检内部由身份映射保证只处理一次）。
func updateRecurringFinding(db *gorm.DB, existing models.WorkflowPatrolFinding, finding patrolFinding, now time.Time) (bool, error) {
	updates := map[string]interface{}{
		"impact":       finding.Impact,
		"reason":       finding.Reason,
		"manual_hint":  finding.ManualHint,
		"last_seen_at": now,
		"occurrences":  existing.Occurrences + 1,
	}
	res := db.Model(&models.WorkflowPatrolFinding{}).Where("id = ?", existing.ID).Updates(updates)
	return res.Error == nil && res.RowsAffected > 0, res.Error
}

// archiveFinding 仅在原对象有明确恢复证据时归档。
func archiveFinding(db *gorm.DB, existing models.WorkflowPatrolFinding, now time.Time, action string) (bool, error) {
	res := db.Model(&models.WorkflowPatrolFinding{}).Where("id = ? AND status = ?", existing.ID, models.PatrolStatusOpen).
		Updates(map[string]interface{}{
			"status":      models.PatrolStatusArchived,
			"resolved_at": now,
			"last_action": action,
		})
	return res.Error == nil && res.RowsAffected > 0, res.Error
}

// reopenOrCreateFinding 处理新检测项：已归档过则重开（occurrences 延续），
// 否则新建 open。
func reopenOrCreateFinding(db *gorm.DB, finding patrolFinding, now time.Time) (bool, error) {
	var archived models.WorkflowPatrolFinding
	err := db.Where("workflow_id = ? AND cycle_key = ? AND kind = ? AND object_key = ? AND status = ?",
		finding.WorkflowID, finding.CycleKey, finding.Kind, finding.ObjectKey, models.PatrolStatusArchived).
		Order("id DESC").First(&archived).Error
	if err == nil {
		res := db.Model(&models.WorkflowPatrolFinding{}).Where("id = ?", archived.ID).
			Updates(map[string]interface{}{
				"status":       models.PatrolStatusOpen,
				"resolved_at":  nil,
				"occurrences":  archived.Occurrences + 1,
				"impact":       finding.Impact,
				"reason":       finding.Reason,
				"manual_hint":  finding.ManualHint,
				"last_action":  "复核复现，重新打开",
				"last_seen_at": now,
			})
		return res.Error == nil && res.RowsAffected > 0, res.Error
	}
	if err != nil && err != gorm.ErrRecordNotFound {
		return false, err
	}
	row := models.WorkflowPatrolFinding{
		WorkflowID: finding.WorkflowID, CycleKey: finding.CycleKey, Kind: finding.Kind,
		ObjectKey: finding.ObjectKey, Status: models.PatrolStatusOpen,
		Impact: finding.Impact, Reason: finding.Reason, ManualHint: finding.ManualHint,
		Occurrences: 1, FirstSeenAt: now, LastSeenAt: now,
	}
	if err := db.Create(&row).Error; err != nil {
		return false, err
	}
	return false, nil
}

// RecordPatrolFailure 记录巡检自身失败（workflow_id=0），保证失败可见且
// 不吞掉下一次巡检。
func RecordPatrolFailure(db *gorm.DB, now time.Time, err error) {
	if db == nil || err == nil {
		return
	}
	finding := patrolFinding{
		CycleKey: now.UTC().Format(time.RFC3339),
		Kind:     PatrolKindPatrolFailed,
		Impact:   "每日巡检未能完成，下次巡检仍会按计划执行",
		Reason:   truncateReason(err.Error()),
	}
	var archived models.WorkflowPatrolFinding
	e := db.Where("workflow_id = 0 AND cycle_key = ? AND kind = ?", finding.CycleKey, finding.Kind).
		Order("id DESC").First(&archived).Error
	if e == nil {
		_ = db.Model(&archived).Updates(map[string]interface{}{"reason": finding.Reason, "last_seen_at": now}).Error
		return
	}
	row := models.WorkflowPatrolFinding{
		WorkflowID: 0, CycleKey: finding.CycleKey, Kind: finding.Kind,
		Status: models.PatrolStatusOpen, Impact: finding.Impact, Reason: finding.Reason,
		Occurrences: 1, FirstSeenAt: now, LastSeenAt: now,
	}
	_ = db.Create(&row).Error
}

// ---- 辅助 ----

func parseWorkflowSchedule(schedule string) (cron.Schedule, error) {
	parts := strings.Fields(schedule)
	if len(parts) == 5 {
		schedule = "0 " + schedule
	}
	parser := cron.NewParser(cron.Second | cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)
	return parser.Parse(schedule)
}

// plannedSlots 枚举窗口内的计划触发时刻。
func plannedSlots(schedule cron.Schedule, windowStart, now time.Time) []time.Time {
	slots := make([]time.Time, 0, 4)
	next := windowStart
	for {
		next = schedule.Next(next)
		if next.IsZero() || next.After(now) {
			break
		}
		slots = append(slots, next)

	}
	return slots
}

func jobsForWorkflow(jobs []models.Job, workflowID uint) []models.Job {
	out := make([]models.Job, 0, len(jobs))
	for _, job := range jobs {
		if job.WorkflowID == workflowID {
			out = append(out, job)
		}
	}
	return out
}

func countByTrigger(jobs []models.Job, triggeredBy string) int {
	count := 0
	for _, job := range jobs {
		if job.TriggeredBy == triggeredBy {
			count++
		}
	}
	return count
}

func jobCycleKey(job models.Job) string {
	if job.PlannedAt != nil {
		return job.PlannedAt.UTC().Format(time.RFC3339)
	}
	if job.StartTime != nil {
		return job.StartTime.UTC().Format(time.RFC3339)
	}
	return job.CreatedAt.UTC().Format(time.RFC3339)
}

func jobCycleKeyByIDs(jobs []models.Job, jobID uint) string {
	for _, job := range jobs {
		if job.ID == jobID {
			return jobCycleKey(job)
		}
	}
	return fmt.Sprintf("job:%d", jobID)
}

// slowRunThreshold 计算慢任务阈值：同工作流同触发方式的近期成功样本中位数
// ×2；样本不足 3 个时用固定预算（10 分钟批次窗口）并注明依据。
func slowRunThreshold(db *gorm.DB, workflowID uint, triggeredBy string, fixedBudgets map[string]string, target models.Job) (time.Duration, string) {
	since := target.StartTime.UTC().AddDate(0, 0, -14)
	var jobs []models.Job
	if err := db.Where("julianday(end_time)<=julianday(?) AND id<>?", target.StartTime, target.ID).Where("workflow_id = ? AND triggered_by = ? AND status IN ? AND start_time IS NOT NULL AND end_time IS NOT NULL AND created_at >= ?",
		workflowID, triggeredBy, []models.JobStatus{models.JobStatusCompleted}, since).
		Order("id DESC").Limit(20).Find(&jobs).Error; err != nil {
		return slowRunFixedBudget, fmt.Sprintf("样本查询失败，按固定预算 %s（批次窗口上限）", formatPatrolDuration(slowRunFixedBudget))
	}
	durations := make([]time.Duration, 0, len(jobs))
	for _, job := range jobs {
		if measuredJob(job) && job.EndTime.Sub(*job.StartTime) <= slowRunFixedBudget {
			durations = append(durations, job.EndTime.Sub(*job.StartTime))
		}
	}
	if len(durations) < slowRunMinSamples {
		key := fmt.Sprintf("%d:%s", workflowID, triggeredBy)
		fixedBudgets[key] = fmt.Sprintf("正常样本 %d 份（<%d），按固定预算 %s（批次窗口上限）",
			len(durations), slowRunMinSamples, formatPatrolDuration(slowRunFixedBudget))
		return slowRunFixedBudget, fmt.Sprintf("正常样本不足（%d 份），按固定预算 %s", len(durations), formatPatrolDuration(slowRunFixedBudget))
	}
	sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })
	median := durations[len(durations)/2]
	threshold := min(median*slowRunMedianMultiple, slowRunFixedBudget)
	return threshold, fmt.Sprintf("同工作流同触发方式 %d 份正常样本中位数 %s 的 %d 倍",
		len(durations), formatPatrolDuration(median), slowRunMedianMultiple)
}

func formatPatrolDuration(d time.Duration) string {
	if d >= time.Hour {
		return fmt.Sprintf("%.1f小时", d.Hours())
	}
	if d >= time.Minute {
		return fmt.Sprintf("%.0f分%d秒", d.Minutes(), int(d.Seconds())%60)
	}
	return fmt.Sprintf("%d毫秒", d.Milliseconds())
}

func truncateReason(reason string) string {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return "（未记录原因）"
	}
	runes := []rune(reason)
	if len(runes) > 160 {
		return string(runes[:160]) + "…"
	}
	return reason
}

func coverageLimitText(limited string) string {
	switch limited {
	case models.CoverageLimitedSampling:
		return "主动抽样"
	case models.CoverageLimitedRejected:
		return "内容拒绝剔除"
	case models.CoverageLimitedService:
		return "服务失败"
	default:
		return "未知"
	}
}

func sameUTCDate(left, right time.Time) bool {
	return left.UTC().Format("2006-01-02") == right.UTC().Format("2006-01-02")
}

// 静态断言：批次窗口常量仍来自 feed 包，避免硬编码漂移。
var _ = feed.DefaultBatchDuration

// 旧记录按最近的已到计划点关联；新记录必须精确匹配持久化的计划时间。
func matchPlannedSlot(job models.Job, slots []time.Time) int {
	if job.PlannedAt != nil {
		for i, slot := range slots {
			if slot.Equal(*job.PlannedAt) {
				return i
			}
		}
		return -1
	}
	if job.StartTime == nil {
		return -1
	}
	for i := len(slots) - 1; i >= 0; i-- {
		if job.StartTime.Before(slots[i]) {
			continue
		}
		if job.StartTime.Sub(slots[i]) <= patrolSlotTolerance {
			return i
		}
		break
	}
	return -1
}

// 仅按原对象的恢复证据关闭告警，超出检测窗口、缺失记录均不能证明恢复。
func patrolResolved(db *gorm.DB, row models.WorkflowPatrolFinding) (bool, error) {
	var n int64
	var id uint
	switch row.Kind {
	case PatrolKindPatrolFailed:
		return true, nil
	case models.PatrolKindSlowRun:
		if _, err := fmt.Sscanf(row.ObjectKey, "job:%d", &id); err != nil {
			return false, nil
		}
		var original models.Job
		if err := db.Where("id=? AND workflow_id=?", id, row.WorkflowID).Limit(1).Find(&original).Error; err != nil {
			return false, err
		}
		if !measuredJob(original) {
			return false, nil
		}
		// Resolve the original incident at the first pair of healthy successors,
		// even when a later batch has started an independent incident.
		normal := 0
		var after time.Time
		var afterID uint
		for {
			var following []models.Job
			q := db.Where("workflow_id=? AND triggered_by=? AND julianday(start_time)>=julianday(?) AND id<>? AND end_time IS NOT NULL", row.WorkflowID, original.TriggeredBy, original.EndTime, id)
			if afterID > 0 {
				q = q.Where("(julianday(start_time),id)>(julianday(?),?)", after, afterID)
			}
			if err := q.Order("julianday(start_time),id").Limit(8).Find(&following).Error; err != nil {
				return false, err
			}
			for _, j := range following {
				after, afterID = *j.StartTime, j.ID
				if !measuredJob(j) || j.Status != models.JobStatusCompleted {
					normal = 0
					continue
				}
				threshold, _ := slowRunThreshold(db, j.WorkflowID, j.TriggeredBy, map[string]string{}, j)
				if j.EndTime.Sub(*j.StartTime) > min(threshold, slowRunFixedBudget) {
					normal = 0
					continue
				}
				var reports int64
				if err := db.Model(&models.Report{}).Where("job_id=?", j.ID).Count(&reports).Error; err != nil {
					return false, err
				}
				if reports == 0 {
					normal = 0
					continue
				}
				normal++
				if normal == 2 {
					return true, nil
				}
			}
			if len(following) < 8 {
				return false, nil
			}
		}
	case models.PatrolKindReportMissing:
		if _, e := fmt.Sscanf(row.ObjectKey, "job:%d", &id); e != nil {
			return false, nil
		}
		err := db.Model(&models.Report{}).Where("job_id=?", id).Count(&n).Error
		return n > 0, err
	case models.PatrolKindSummaryFailed, models.PatrolKindSummaryPartial:
		if _, e := fmt.Sscanf(row.ObjectKey, "report:%d", &id); e != nil {
			return false, nil
		}
		var r models.Report
		q := db.Limit(1).Where("id=?", id).Find(&r)
		if q.Error != nil || q.RowsAffected == 0 {
			return false, q.Error
		}
		status := r.DeriveAIStatus()
		return status == models.AIStatusGenerated || status == models.AIStatusSampling, nil
	case models.PatrolKindMissedRun:
		slot, err := time.Parse(time.RFC3339, row.CycleKey)
		if err != nil {
			return false, nil
		}
		var jobs []models.Job
		if err = db.Where("workflow_id=? AND triggered_by IN ? AND (julianday(planned_at)=julianday(?) OR (planned_at IS NULL AND julianday(start_time) BETWEEN julianday(?) AND julianday(?)))", row.WorkflowID, []string{"cron", "cron-catchup"}, slot, slot, slot.Add(patrolSlotTolerance)).Find(&jobs).Error; err != nil {
			return false, err
		}
		var wf models.Workflow
		if err = db.First(&wf, row.WorkflowID).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return false, err
		}
		for _, j := range jobs {
			if j.PlannedAt != nil {
				return true, nil
			}
			if wf.ID == 0 || (wf.ScheduleSince != nil && wf.ScheduleSince.After(slot)) {
				continue
			}
			if sched, e := parseWorkflowSchedule(wf.Schedule); e == nil && j.StartTime != nil && j.StartTime.Before(sched.Next(slot.In(time.Local))) {
				return true, nil
			}
		}
	case models.PatrolKindLateGap:
		var ep uint
		if _, e := fmt.Sscanf(row.ObjectKey, "podcast:%d/episode:%d", &id, &ep); e != nil {
			return false, nil
		}
		err := db.Model(&models.ReportEpisodeInclusion{}).Where("workflow_id=? AND episode_id=?", row.WorkflowID, ep).Count(&n).Error
		return n > 0, err
	case models.PatrolKindWindowShortfall:
		if _, e := fmt.Sscanf(row.ObjectKey, "podcast:%d", &id); e != nil {
			return false, nil
		}
		err := db.Model(&models.PodcastFeedReview{}).Where("podcast_id=? AND recovery_outcome='covered' AND julianday(recovery_covered_from)<=julianday(?)", id, row.CycleKey).Count(&n).Error
		return n > 0, err
	case models.PatrolKindFeedFailed:
		var original uint
		if _, e := fmt.Sscanf(row.ObjectKey, "podcast:%d/job:%d", &id, &original); e != nil {
			return false, nil
		}
		if db.Migrator().HasTable(&models.FeedGap{}) {
			var gap models.FeedGap
			if err := db.Where("job_id=? AND podcast_id=?", original, id).Limit(1).Find(&gap).Error; err != nil {
				return false, err
			}
			if gap.JobID != 0 {
				if gap.LeaseUntil != nil && gap.LeaseUntil.After(patrolReferenceTime(db)) {
					return false, nil
				}
				if err := EvaluateGap(db, &gap, patrolReferenceTime(db)); err != nil {
					return false, err
				}
				return GapComplete(gap), nil
			}
		}
		err := db.Model(&models.JobExecution{}).Where("podcast_id=? AND status=? AND (job_id=? OR job_id IN (?))", id, models.ExecutionStatusSuccess, original, db.Model(&models.Job{}).Select("compensated_by_job_id").Where("id=?", original)).Count(&n).Error
		return n > 0, err
	}
	return false, nil
}

func patrolCoverageGaps(db *gorm.DB, jobs []models.Job) ([]patrolFinding, error) {
	if len(jobs) == 0 || !db.Migrator().HasTable(&models.PodcastFeedReview{}) {
		return nil, nil
	}
	wfByJob := map[uint]uint{}
	var ids []uint
	for _, j := range jobs {
		wfByJob[j.ID] = j.WorkflowID
		ids = append(ids, j.ID)
	}
	var rows []struct {
		models.PodcastFeedReview
		JobID uint
	}
	err := db.Table("podcast_feed_reviews AS r").Select("r.*,e.job_id").Joins("JOIN job_executions e ON e.podcast_id=r.podcast_id").Where("e.job_id IN ? AND r.recovery_from IS NOT NULL AND r.recovery_outcome<>? AND e.deleted_at IS NULL", ids, "covered").Order("e.job_id DESC").Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	var out []patrolFinding
	seen := map[string]bool{}
	for _, r := range rows {
		f := patrolFinding{WorkflowID: wfByJob[r.JobID], CycleKey: r.RecoveryFrom.UTC().Format(time.RFC3339), Kind: models.PatrolKindWindowShortfall, ObjectKey: fmt.Sprintf("podcast:%d", r.PodcastID), Impact: fmt.Sprintf("节目 %d 来源未能证明覆盖全部时间范围", r.PodcastID), Reason: fmt.Sprintf("已复查 %d 次，保留已抓取内容", r.RecoveryAttempts)}
		if r.RecoveryAttempts >= 3 {
			f.ManualHint = "自动复查次数已用尽，请核对来源"
		}
		if key := findingIdentity(f); !seen[key] {
			out = append(out, f)
			seen[key] = true
		}
	}
	return out, nil
}

func measuredJob(j models.Job) bool {
	return j.StartTime != nil && j.EndTime != nil && j.EndTime.After(*j.StartTime) && (j.Status == models.JobStatusCompleted || j.Status == models.JobStatusPartial)
}

func persistentSlow(db *gorm.DB, target models.Job, threshold time.Duration) bool {
	var previous []models.Job
	if err := db.Where("workflow_id=? AND triggered_by=? AND id<>? AND julianday(end_time)<=julianday(?) AND status IN ?", target.WorkflowID, target.TriggeredBy, target.ID, target.StartTime, []models.JobStatus{models.JobStatusCompleted, models.JobStatusPartial}).Order("julianday(end_time) DESC,id DESC").Limit(4).Find(&previous).Error; err != nil {
		return true
	}
	count := 1
	for i, j := range previous {
		if measuredJob(j) && j.EndTime.Sub(*j.StartTime) > min(threshold, slowRunFixedBudget) {
			if i == 0 {
				return true
			}
			count++
		}
	}
	return count >= 3
}

func timingReason(j models.Job) string {
	if j.Timing == nil {
		return "。分阶段用时未知"
	}
	t := j.Timing
	var parts []string
	for _, phase := range []struct {
		name string
		ms   *int64
	}{{"抓取批次", t.Fetch}, {"报告", t.Report}, {"摘要", t.Summary}, {"邮件", t.Mail}} {
		if phase.ms != nil {
			parts = append(parts, fmt.Sprintf("%s %d 毫秒", phase.name, *phase.ms))
		}
	}
	return "。" + strings.Join(parts, "，")
}

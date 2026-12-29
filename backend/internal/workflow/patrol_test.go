package workflow

import (
	"context"
	"fmt"
	"magicpodcast/internal/testdb"
	"testing"
	"time"

	"magicpodcast/internal/models"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// 巡检夹具：日报工作流（07:30），检查时刻固定为 2026-12-20 07:45（窗口
// 恰好覆盖当天 07:30 的计划时刻）。
var patrolNow = time.Date(2026, 12, 20, 7, 45, 0, 0, time.Local)

func newPatrolDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(fmt.Sprintf("file:patrol_%d?mode=memory&cache=shared", time.Now().UnixNano())), &gorm.Config{})
	require.NoError(t, err)
	// SQLite 巡检版本表只在创建它的连接上可见，保持与运行时相同的单连接配置。
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { require.NoError(t, pool.Close()) })
	require.NoError(t, db.AutoMigrate(
		&models.Workflow{}, &models.Job{}, &models.JobExecution{}, &models.Report{},
		&models.Podcast{}, &models.Episode{}, &models.ReportEpisodeInclusion{},
		&models.SyncConfig{}, &models.WorkflowPatrolFinding{},
	))
	testdb.AddEpisodeChanges(t, db)
	return db
}

func patrolWorkflow(t *testing.T, db *gorm.DB, name string, enabled bool) models.Workflow {
	t.Helper()
	workflow := models.Workflow{
		Name: name, Schedule: "0 30 7 * * *", ScopeType: models.ScopeTypeAllSubscribed,
		IsEnabled: enabled, RulesConfig: models.RulesConfig{TimeRange: 1, LLMEnabled: true},
	}
	require.NoError(t, db.Create(&workflow).Error)
	require.NoError(t, db.Model(&workflow).Update("created_at", patrolNow.Add(-7*24*time.Hour)).Error)
	return workflow
}

func patrolJob(t *testing.T, db *gorm.DB, workflowID uint, triggeredBy string, start time.Time, status models.JobStatus, duration time.Duration) models.Job {
	t.Helper()
	end := start.Add(duration)
	job := models.Job{
		WorkflowID: workflowID, Status: status, TriggeredBy: triggeredBy, StartTime: &start, EndTime: &end,
	}
	require.NoError(t, db.Create(&job).Error)
	require.NoError(t, db.Model(&models.Job{}).Where("id = ?", job.ID).Update("created_at", start.UTC()).Error)
	return job
}

func findingKinds(t *testing.T, db *gorm.DB) map[string]models.WorkflowPatrolFinding {
	t.Helper()
	var rows []models.WorkflowPatrolFinding
	require.NoError(t, db.Where("deleted_at IS NULL").Find(&rows).Error)
	out := map[string]models.WorkflowPatrolFinding{}
	for i := range rows {
		key := fmt.Sprintf("%s|%s", rows[i].Kind, rows[i].CycleKey)
		out[key] = rows[i]
	}
	return out
}

// TestPatrolDetectsMissedAndDuplicateRuns 漏跑与重复执行；手动运行不抵扣。
func TestPatrolDetectsMissedAndDuplicateRuns(t *testing.T) {
	db := newPatrolDB(t)
	workflow := patrolWorkflow(t, db, "漏跑日报", true)
	slot := time.Date(2026, 12, 20, 7, 30, 0, 0, time.Local)

	// 场景 A：只有手动运行（不抵扣定时任务）→ 漏跑。
	patrolJob(t, db, workflow.ID, "manual", slot.Add(3*time.Minute), models.JobStatusCompleted, time.Minute)
	summary, err := RunDailyPatrol(context.Background(), db, patrolNow)
	require.NoError(t, err)
	assert.Equal(t, 1, summary.ByKind[models.PatrolKindMissedRun], "手动运行不抵扣定时任务")
	rows := findingKinds(t, db)
	key := fmt.Sprintf("%s|%s", models.PatrolKindMissedRun, slot.UTC().Format(time.RFC3339))
	require.Contains(t, rows, key)
	assert.Contains(t, rows[key].Reason, "手动 1 次不抵扣")

	// 场景 B：catchup 补上后复核未复现 → 自动归档。
	patrolJob(t, db, workflow.ID, "cron-catchup", slot.Add(time.Hour), models.JobStatusCompleted, time.Minute)
	summary, err = RunDailyPatrol(context.Background(), db, patrolNow.Add(time.Hour))
	require.NoError(t, err)
	assert.Equal(t, 0, summary.ByKind[models.PatrolKindMissedRun])
	assert.Equal(t, 1, summary.Archived, "漏跑被追赶后自动归档")

	// 场景 C：同一周期两个定时任务 → 重复执行。
	patrolJob(t, db, workflow.ID, "cron", slot.Add(time.Hour), models.JobStatusCompleted, time.Minute)
	summary, err = RunDailyPatrol(context.Background(), db, patrolNow.Add(2*time.Hour))
	require.NoError(t, err)
	assert.Equal(t, 1, summary.ByKind[models.PatrolKindDuplicateRun])
}

// TestPatrolDisabledWorkflowNotFlagged 停用工作流不产生漏跑误报。
func TestPatrolDisabledWorkflowNotFlagged(t *testing.T) {
	db := newPatrolDB(t)
	patrolWorkflow(t, db, "停用日报", false)
	summary, err := RunDailyPatrol(context.Background(), db, patrolNow)
	require.NoError(t, err)
	assert.Equal(t, 0, summary.ByKind[models.PatrolKindMissedRun], "停用不误报")
}

// TestPatrolReportMissingAndFeedFailed 报告缺失与节目抓取失败。
func TestPatrolReportMissingAndFeedFailed(t *testing.T) {
	db := newPatrolDB(t)
	workflow := patrolWorkflow(t, db, "失败日报", true)
	slot := time.Date(2026, 12, 20, 7, 30, 0, 0, time.Local)

	podcast := models.Podcast{Title: "失败节目", FeedURL: "https://example.com/pf.xml", XYZID: "patrol-failed", IsSubscribed: true}
	require.NoError(t, db.Create(&podcast).Error)
	job := patrolJob(t, db, workflow.ID, "cron", slot, models.JobStatusPartial, 540*time.Second)
	require.NoError(t, db.Create(&models.JobExecution{
		JobID: job.ID, PodcastID: &podcast.ID, PodcastTitle: podcast.Title,
		Status: models.ExecutionStatusFailed, ErrorMessage: "HTTP 403 (受限)",
	}).Error)

	summary, err := RunDailyPatrol(context.Background(), db, patrolNow)
	require.NoError(t, err)
	assert.Equal(t, 1, summary.ByKind[models.PatrolKindFeedFailed])
	assert.Equal(t, 1, summary.ByKind[models.PatrolKindReportMissing], "partial 终态无报告 → 报告缺失")

	rows := findingKinds(t, db)
	var feedFinding models.WorkflowPatrolFinding
	for _, row := range rows {
		if row.Kind == models.PatrolKindFeedFailed {
			feedFinding = row
		}
	}
	assert.Contains(t, feedFinding.ObjectKey, fmt.Sprintf("podcast:%d", podcast.ID))
	assert.Contains(t, feedFinding.Impact, podcast.Title)

	// 复跑一次：同一对象同一轮同类异常合并（occurrences 不在同日翻倍）。
	summary2, err := RunDailyPatrol(context.Background(), db, patrolNow.Add(time.Hour))
	require.NoError(t, err)
	assert.Equal(t, 1, summary2.ByKind[models.PatrolKindFeedFailed])
	refreshed := findingKinds(t, db)
	for _, row := range refreshed {
		if row.Kind == models.PatrolKindFeedFailed {
			assert.Equal(t, 2, row.Occurrences, "持续异常按巡检确认次数累计")
		}
	}
}

// TestPatrolSummaryFindings 摘要失败与部分覆盖；主动抽样不误报。
func TestPatrolSummaryFindings(t *testing.T) {
	db := newPatrolDB(t)
	workflow := patrolWorkflow(t, db, "摘要日报", true)
	slot := time.Date(2026, 12, 20, 7, 30, 0, 0, time.Local)
	podcast := models.Podcast{Title: "摘要节目", FeedURL: "https://example.com/sm.xml", XYZID: "patrol-summary", IsSubscribed: true}
	require.NoError(t, db.Create(&podcast).Error)

	makeReport := func(title string, at time.Time, summaryText string, errText, errKind string, total, covered int, limited string) models.Report {
		job := patrolJob(t, db, workflow.ID, "cron", at, models.JobStatusCompleted, time.Minute)
		start := at.Add(-time.Hour)
		report := models.Report{
			JobID: job.ID, Title: title, Content: "c", GeneratedAt: at, SelectedAt: &start,
			MatchedCount: 4, EpisodesCount: 4, PodcastsCount: 1, WorkflowName: workflow.Name,
			LLMSummary: summaryText, LLMError: errText, LLMErrorKind: errKind,
			LLMSummaryTotal: total, LLMSummaryCovered: covered, LLMCoverageLimited: limited,
		}
		require.NoError(t, db.Create(&report).Error)
		return report
	}

	failed := makeReport("失败报告", slot.Add(time.Minute), "", "Content Exists Potential Risk", "content_rejected", 4, 0, models.CoverageLimitedService)
	partial := makeReport("部分报告", slot.Add(2*time.Minute), "两集摘要", "", "", 4, 2, models.CoverageLimitedService)
	sampling := makeReport("抽样报告", slot.Add(3*time.Minute), "抽样摘要", "", "", 25, 20, models.CoverageLimitedSampling)

	summary, err := RunDailyPatrol(context.Background(), db, patrolNow)
	require.NoError(t, err)
	assert.Equal(t, 1, summary.ByKind[models.PatrolKindSummaryFailed], "摘要失败记巡检")
	assert.Equal(t, 1, summary.ByKind[models.PatrolKindSummaryPartial], "摘要部分覆盖记巡检")
	assert.Equal(t, 0, summary.ByKind[models.PatrolKindSlowRun])

	rows := findingKinds(t, db)
	var hint string
	for _, row := range rows {
		if row.Kind == models.PatrolKindSummaryFailed {
			hint = row.ManualHint
		}
	}
	assert.Contains(t, hint, "人工确认", "内容拒绝只提示人工处理")
	_ = failed
	_ = partial
	_ = sampling
}

// TestPatrolSlowRunThresholds 慢任务阈值：样本足用中位数×2，样本不足用
// 固定预算并注明依据。
func TestPatrolSlowRunThresholds(t *testing.T) {
	db := newPatrolDB(t)
	workflow := patrolWorkflow(t, db, "慢任务日报", true)

	// 样本不足：窗口内的 9 分钟任务 > 固定预算 10 分钟？不超 → 不报；
	// 11 分钟任务 → 超 → 固定预算依据。
	slot := time.Date(2026, 12, 20, 7, 30, 0, 0, time.Local)
	patrolJob(t, db, workflow.ID, "cron", slot, models.JobStatusCompleted, 11*time.Minute)

	summary, err := RunDailyPatrol(context.Background(), db, patrolNow)
	require.NoError(t, err)
	assert.Equal(t, 1, summary.ByKind[models.PatrolKindSlowRun], "超过固定预算 10 分钟")
	require.Contains(t, summary.FixedBudgets, fmt.Sprintf("%d:cron", workflow.ID))
	assert.Contains(t, summary.FixedBudgets[fmt.Sprintf("%d:cron", workflow.ID)], "固定预算")

	// 样本充足：中位数 5 分钟 ×2 = 10 分钟阈值，6 分钟任务不报、21 分钟报。
	patrolJob(t, db, workflow.ID, "cron", slot.AddDate(0, 0, -1), models.JobStatusCompleted, 5*time.Minute)
	patrolJob(t, db, workflow.ID, "cron", slot.AddDate(0, 0, -2), models.JobStatusCompleted, 5*time.Minute)
	patrolJob(t, db, workflow.ID, "cron", slot.AddDate(0, 0, -3), models.JobStatusCompleted, 5*time.Minute)
	patrolJob(t, db, workflow.ID, "cron", slot.AddDate(0, 0, -4), models.JobStatusCompleted, 21*time.Minute)

	summary, err = RunDailyPatrol(context.Background(), db, patrolNow.Add(2*time.Hour))
	require.NoError(t, err)
	assert.Equal(t, 1, summary.ByKind[models.PatrolKindSlowRun], "仅 21 分钟任务超中位数×2")
}

// TestPatrolMergeArchiveReopen 合并、恢复后自动归档、复现后重开。
func TestPatrolMergeArchiveReopen(t *testing.T) {
	db := newPatrolDB(t)
	workflow := patrolWorkflow(t, db, "合并日报", true)
	slot := time.Date(2026, 12, 20, 7, 30, 0, 0, time.Local)

	// 第一轮：漏跑。
	summary, err := RunDailyPatrol(context.Background(), db, patrolNow)
	require.NoError(t, err)
	require.Equal(t, 1, summary.ByKind[models.PatrolKindMissedRun])

	// 第二轮（同日稍晚、窗口仍覆盖同一周期）：仍未跑 → 持续异常累计次数。
	summary, err = RunDailyPatrol(context.Background(), db, patrolNow.Add(time.Hour))
	require.NoError(t, err)
	rows := findingKinds(t, db)
	for _, row := range rows {
		if row.Kind == models.PatrolKindMissedRun {
			assert.Equal(t, 2, row.Occurrences, "持续异常按巡检确认次数累计")
		}
	}

	// 第三轮：补上任务 → 归档。
	catchup := patrolJob(t, db, workflow.ID, "cron-catchup", slot.Add(24*time.Hour), models.JobStatusCompleted, time.Minute)
	require.NoError(t, db.Model(&catchup).Update("planned_at", slot.UTC()).Error)
	patrolJob(t, db, workflow.ID, "cron", slot.Add(48*time.Hour), models.JobStatusCompleted, time.Minute)
	summary, err = RunDailyPatrol(context.Background(), db, patrolNow.Add(48*time.Hour))
	require.NoError(t, err)
	assert.Equal(t, 1, summary.Archived)
	var archived models.WorkflowPatrolFinding
	require.NoError(t, db.Where("kind = ?", models.PatrolKindMissedRun).First(&archived).Error)
	require.Equal(t, models.PatrolStatusArchived, archived.Status)
	require.NotNil(t, archived.ResolvedAt)
	assert.Contains(t, archived.LastAction, "自动归档")

	// 第四轮：跨过两天，追赶只覆盖第一天，第二天和第四天漏跑→ 新发现；原周期已满足不重开旧档。
	summary, err = RunDailyPatrol(context.Background(), db, patrolNow.Add(72*time.Hour))
	require.NoError(t, err)
	assert.Equal(t, 1, summary.ByKind[models.PatrolKindMissedRun])
	var openCount int64
	require.NoError(t, db.Model(&models.WorkflowPatrolFinding{}).
		Where("kind = ? AND status = ?", models.PatrolKindMissedRun, models.PatrolStatusOpen).
		Count(&openCount).Error)
	assert.Equal(t, int64(2), openCount)
}

// TestPatrolRecordFailureVisible 巡检自身失败可见。
func TestPatrolRecordFailureVisible(t *testing.T) {
	db := newPatrolDB(t)
	RecordPatrolFailure(db, patrolNow, fmt.Errorf("数据库繁忙"))
	var row models.WorkflowPatrolFinding
	require.NoError(t, db.Where("kind = ?", PatrolKindPatrolFailed).First(&row).Error)
	assert.Equal(t, uint(0), row.WorkflowID)
	assert.Contains(t, row.Reason, "数据库繁忙")
	assert.Contains(t, row.Impact, "下次巡检仍会按计划执行")
}

// TestPatrolCycleKeyStableAcrossTimezone 周期键按 UTC 固化，跨时区稳定。
func TestPatrolCycleKeyStableAcrossTimezone(t *testing.T) {
	db := newPatrolDB(t)
	patrolWorkflow(t, db, "时区日报", true)
	summary, err := RunDailyPatrol(context.Background(), db, patrolNow)
	require.NoError(t, err)
	var row models.WorkflowPatrolFinding
	require.NoError(t, db.Where("kind = ?", models.PatrolKindMissedRun).First(&row).Error)
	parsed, parseErr := time.Parse(time.RFC3339, row.CycleKey)
	require.NoError(t, parseErr)
	require.True(t, parsed.Equal(patrolNow.Add(-15*time.Minute).Truncate(time.Minute)), "周期键为计划时刻的 UTC 固化")
	_ = summary
}

func TestPatrolSingleSlotAndUnresolvedHistory(t *testing.T) {
	db := newPatrolDB(t)
	wf := patrolWorkflow(t, db, "多时段", true)
	require.NoError(t, db.Model(&wf).Update("schedule", "0 30 5,7 * * *").Error)
	slot := patrolNow.Add(-15 * time.Minute)
	j := patrolJob(t, db, wf.ID, "cron", slot.UTC(), models.JobStatusCompleted, time.Minute)
	r, e := RunDailyPatrol(t.Context(), db, patrolNow.UTC())
	require.NoError(t, e)
	require.Equal(t, 1, r.ByKind[models.PatrolKindMissedRun])
	for _, f := range findingKinds(t, db) {
		if f.Kind == models.PatrolKindMissedRun {
			require.Equal(t, slot.Add(-2*time.Hour).UTC().Format(time.RFC3339), f.CycleKey)
		}
	}
	_, e = RunDailyPatrol(t.Context(), db, patrolNow.Add(25*time.Hour))
	require.NoError(t, e)
	var row models.WorkflowPatrolFinding
	require.NoError(t, db.Where("kind=?", models.PatrolKindReportMissing).First(&row).Error)
	require.Equal(t, models.PatrolStatusOpen, row.Status)
	require.NoError(t, db.Create(&models.Report{JobID: j.ID, Title: "恢复", GeneratedAt: slot}).Error)
	_, e = RunDailyPatrol(t.Context(), db, patrolNow.Add(26*time.Hour))
	require.NoError(t, e)
	require.NoError(t, db.First(&row, row.ID).Error)
	require.Equal(t, models.PatrolStatusArchived, row.Status)
}
func TestPatrolLateGapAndReadFailure(t *testing.T) {
	f := newLateArrivalFixture(t)
	db := f.db
	require.NoError(t, db.AutoMigrate(&models.SyncConfig{}, &models.WorkflowPatrolFinding{}))
	first := f.createOfficialRound(t, "cron", lateArrivalCutoff(0))
	f.generate(t, &first)
	f.createEpisode(t, "lost", "漏收", lateArrivalCutoff(0).Add(-time.Hour), lateArrivalCutoff(0).Add(-time.Minute))
	second := f.createOfficialRound(t, "cron", lateArrivalCutoff(1))
	f.generate(t, &second)
	r, e := RunDailyPatrol(t.Context(), db, lateArrivalCutoff(1).Add(time.Hour))
	require.NoError(t, e)
	require.Equal(t, 1, r.ByKind[models.PatrolKindLateGap])
	require.NoError(t, db.Migrator().DropTable(&models.Report{}))
	_, e = RunDailyPatrol(t.Context(), db, lateArrivalCutoff(1).Add(2*time.Hour))
	require.Error(t, e)
	var row models.WorkflowPatrolFinding
	require.NoError(t, db.Where("kind=?", models.PatrolKindLateGap).First(&row).Error)
	require.Equal(t, models.PatrolStatusOpen, row.Status)
}

func TestPatrolScheduleChangePendingAndConcurrentTrigger(t *testing.T) {
	db := newPatrolDB(t)
	wf := patrolWorkflow(t, db, "改期", true)
	require.NoError(t, db.Model(&wf).Update("schedule_since", patrolNow.Add(-time.Minute)).Error)
	j := patrolJob(t, db, wf.ID, "manual", patrolNow.Add(-time.Hour), models.JobStatusCompleted, time.Minute)
	report := models.Report{Title: "摘要待核实", GeneratedAt: patrolNow.Add(-time.Minute), JobID: j.ID, LLMErrorKind: "sent_unknown"}
	require.NoError(t, db.Create(&report).Error)
	patrolLock.Lock()
	_, err := RunDailyPatrol(t.Context(), db, patrolNow)
	patrolLock.Unlock()
	require.ErrorIs(t, err, ErrPatrolBusy)
	summary, err := RunDailyPatrol(t.Context(), db, patrolNow)
	require.NoError(t, err)
	require.Zero(t, summary.ByKind[models.PatrolKindMissedRun])
	require.Equal(t, 1, summary.ByKind[models.PatrolKindSummaryFailed])
	var finding models.WorkflowPatrolFinding
	require.NoError(t, db.First(&finding).Error)
	require.Contains(t, finding.ManualHint, "人工")
}

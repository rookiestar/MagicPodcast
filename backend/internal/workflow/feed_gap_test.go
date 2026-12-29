package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"magicpodcast/internal/feed"
	"magicpodcast/internal/models"
	syncsvc "magicpodcast/internal/sync"
	"os"
	"strings"
	"testing"
	"time"
)

func TestPatrolHistoricalPreview43(t *testing.T) {
	raw, err := os.ReadFile("testdata/patrol-43.json")
	require.NoError(t, err)
	var cases []struct {
		Job, Podcast, Workflow, Included, Ms uint
		Later                                uint `json:"later_success"`
		Observed                             string
		Retry                                uint `json:"retry_end_ms"`
	}
	require.NoError(t, json.Unmarshal(raw, &cases))
	require.Len(t, cases, 43)
	db := newPatrolDB(t)
	require.NoError(t, db.AutoMigrate(&models.FeedGap{}))
	ids := map[uint]models.Podcast{}
	jobs := map[uint]models.Job{}
	reports := map[uint]models.Report{}
	now := patrolNow.UTC()
	for _, c := range cases {
		for _, id := range []uint{c.Job, c.Later, c.Included} {
			if id == 0 || jobs[id].ID != 0 {
				continue
			}
			start := now.Add(time.Duration(int(id)-1271) * time.Hour)
			end := start.Add(30 * time.Second)
			j := models.Job{WorkflowID: c.Workflow, StartTime: &start, EndTime: &end, TriggeredBy: "cron", Status: models.JobStatusCompleted}
			j.ID = id
			require.NoError(t, db.Create(&j).Error)
			jobs[id] = j
			r := models.Report{JobID: id, TimeRangeStart: start.Add(-time.Hour), TimeRangeEnd: start, GeneratedAt: end}
			require.NoError(t, db.Create(&r).Error)
			reports[id] = r
		}
		if c.Podcast == 0 {
			continue
		}
		p, exists := ids[c.Podcast]
		if !exists {
			p = models.Podcast{FeedURL: fmt.Sprintf("https://fixture.invalid/%d", c.Podcast), XYZID: fmt.Sprint(c.Podcast), IsSubscribed: true}
			require.NoError(t, db.Create(&p).Error)
			ids[c.Podcast] = p
		}
		j, r := jobs[c.Job], reports[c.Job]
		e := models.JobExecution{JobID: j.ID, PodcastID: &p.ID, PodcastFeedURL: p.FeedURL, Status: models.ExecutionStatusFailed}
		require.NoError(t, db.Create(&e).Error)
		require.NoError(t, syncsvc.RegisterReportGap(db, &j, &r, e))
		if c.Later > 0 {
			later := models.JobExecution{JobID: c.Later, PodcastID: &p.ID, PodcastFeedURL: p.FeedURL, Status: models.ExecutionStatusSuccess}
			require.NoError(t, db.Create(&later).Error)
		}
		if c.Included > 0 {
			ep := models.Episode{PodcastID: p.ID, Title: "fixture", GUID: fmt.Sprint(c.Job), PublishedDate: r.TimeRangeEnd.Add(-time.Minute)}
			require.NoError(t, db.Create(&ep).Error)
			writeGapFixtureReport(t, db, reports[c.Included], p.ID, ep.ID)
			require.NoError(t, db.Create(&models.ReportEpisodeInclusion{EpisodeID: ep.ID, ReportID: reports[c.Included].ID, JobID: c.Included, WorkflowID: j.WorkflowID, Trigger: "cron"}).Error)
		}
	}
	require.Len(t, ids, 33)
	var prior int
	require.NoError(t, db.Raw("SELECT total_changes()").Scan(&prior).Error)
	success, unverified, latest, httpFailures, included, slow := 0, 0, 0, 0, 0, 0
	for _, c := range cases {
		if c.Podcast == 0 {
			require.Greater(t, c.Retry, uint(120000))
			require.Less(t, c.Retry, c.Ms)
			slow++
			t.Logf("job=%d slow=%dms last_retry_end=%dms retain_history", c.Job, c.Ms, c.Retry)
			continue
		}
		if c.Job == 1270 {
			latest++
		}
		// Old timeout rows have no admission clocks. Replay the historical
		// category without assigning a speculative queue phase to any subscriber.
		category := feed.ErrorCategoryTimeout
		if c.Observed == "http_500" {
			httpFailures++
			category = feed.ErrorCategoryServiceUnavailable
		}
		primary := feed.AccessOutcome{ErrorCategory: feed.ErrorCategoryNotObserved}
		public := feed.AccessOutcome{ErrorCategory: category, SourceType: feed.AccessSourceAlternative, TargetDomain: feed.XiaoyuzhouWebDomain}
		selected := actionableFailure(&primary, []feed.AttemptObservation{{Outcome: primary}, {Outcome: public}})
		var execution models.JobExecution
		applyFeedAccessOutcome(&execution, selected)
		require.Equal(t, string(category), execution.FeedErrorCategory)
		require.Empty(t, execution.FeedFailurePhase)
		state := &batchFeedState{execution: &execution, attempt: 1}
		decision := (&Executor{}).decideRetry(state, now, now.Add(time.Minute*3), now)
		require.True(t, decision.Retry)
		require.LessOrEqual(t, decision.Wait, 8*time.Second)
		require.GreaterOrEqual(t, decision.Wait, 3*time.Second)

		p := ids[c.Podcast]
		var g models.FeedGap
		require.NoError(t, db.Where("job_id=? AND podcast_id=?", c.Job, p.ID).First(&g).Error)
		require.NoError(t, EvaluateGap(db, &g, now))
		require.False(t, GapComplete(g))
		require.NoError(t, EvaluateGap(db, &g, now))
		require.False(t, GapComplete(g))
		if c.Later != 0 {
			success++
			require.Contains(t, g.Evidence, "成功")
		} else {
			unverified++
			require.NotContains(t, g.Evidence, "成功")
		}
		if c.Included > 0 {
			included++
			require.Equal(t, reports[c.Included].ID, g.IncludedReportID)
		}
		t.Logf("job=%d show=%d prior=open observed=%s later=%d included=%d suggestion=%s evidence=%s", c.Job, c.Podcast, c.Observed, c.Later, c.Included, g.State, g.Evidence)
	}
	require.Equal(t, []int{31, 10, 5, 3, 3, 2}, []int{success, unverified, latest, httpFailures, included, slow})
	var after int
	require.NoError(t, db.Raw("SELECT total_changes()").Scan(&after).Error)
	require.Equal(t, prior, after)
}

func TestGapEvidenceAndConcurrentCorrection(t *testing.T) {
	db := newPatrolDB(t)
	require.NoError(t, db.AutoMigrate(&models.FeedGap{}))
	now := patrolNow.UTC()
	w := patrolWorkflow(t, db, "日期冻结", true)
	j := patrolJob(t, db, w.ID, "cron", now.Add(-time.Hour), models.JobStatusPartial, 20*time.Second)
	p := models.Podcast{FeedURL: "https://fixture.invalid/program", XYZID: "stable", IsSubscribed: true}
	require.NoError(t, db.Create(&p).Error)
	r := models.Report{JobID: j.ID, TimeRangeStart: now.Add(-25 * time.Hour), TimeRangeEnd: now.Add(-time.Hour), GeneratedAt: now}
	require.NoError(t, db.Create(&r).Error)
	exec := models.JobExecution{JobID: j.ID, PodcastID: &p.ID, PodcastFeedURL: p.FeedURL, Status: models.ExecutionStatusFailed}
	require.NoError(t, db.Create(&exec).Error)
	require.NoError(t, registerReportGaps(db, &j, &r))
	var g models.FeedGap
	require.NoError(t, db.First(&g).Error)
	require.NoError(t, EvaluateGap(db, &g, now))
	require.False(t, GapComplete(g))
	g.RecoveredAt = &now
	require.NoError(t, EvaluateGap(db, &g, now))
	require.Equal(t, models.GapCovered, g.State)
	ep := models.Episode{PodcastID: p.ID, Title: "same boundary", GUID: "episode", PublishedDate: g.Until}
	require.NoError(t, db.Create(&ep).Error)

	// Legacy registration has no recorded filter. The date alone is not a claim.
	require.Nil(t, g.Selection)
	require.NoError(t, EvaluateGap(db, &g, now))
	require.Equal(t, models.GapManual, g.State)
	require.Equal(t, 1, g.Pending)
	require.False(t, GapComplete(g))

	// Report creation records even an unrestricted selection in the same transaction.
	require.NoError(t, db.Model(&g).Update("selection", models.RulesConfig{}).Error)
	require.NoError(t, db.First(&g).Error)
	require.Equal(t, &models.RulesConfig{}, g.Selection)
	require.NoError(t, EvaluateGap(db, &g, now))
	require.Equal(t, models.GapAwaitReport, g.State)
	require.Equal(t, 1, g.Pending)
	writeGapFixtureReport(t, db, r, p.ID, ep.ID)
	require.NoError(t, db.Create(&models.ReportEpisodeInclusion{WorkflowID: w.ID, JobID: j.ID, EpisodeID: ep.ID, ReportID: r.ID, Trigger: "cron"}).Error)
	require.NoError(t, EvaluateGap(db, &g, now))
	require.Equal(t, models.GapIncluded, g.State)
	require.NoError(t, db.Model(&p).Update("feed_url", "https://fixture.invalid/replaced").Error)
	require.NoError(t, EvaluateGap(db, &g, now))
	require.Equal(t, models.GapManual, g.State)
}

func TestScheduledGapFreezesOnlyOriginalEpisodeFilters(t *testing.T) {
	f := newLateArrivalFixture(t)
	pool, err := f.db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pool.Close()) })
	require.NoError(t, f.db.AutoMigrate(&models.FeedGap{}))
	job := f.createOfficialRound(t, "cron", time.Now().UTC().Add(-time.Hour))
	require.NoError(t, f.db.Model(&models.JobExecution{}).Where("job_id=?", job.ID).Update("status", models.ExecutionStatusFailed).Error)
	run := f.workflow
	run.RulesConfig = models.RulesConfig{TimeRange: 1, Keywords: "原词", ExcludeWords: "排除", MinDuration: 1800, MaxResults: 2, LLMUserPrompt: "不应保存"}
	require.NoError(t, f.db.Model(&f.workflow).Update("rules_config", models.RulesConfig{Keywords: "改后"}).Error)
	report, err := NewReportGenerator(f.db, nil).generateForJob(t.Context(), &job, &run, "")
	require.NoError(t, err)
	var saved models.FeedGap
	require.NoError(t, f.db.Where("job_id=? AND podcast_id=?", job.ID, f.podcast.ID).First(&saved).Error)
	require.Equal(t, report.ID, saved.ReportID)
	require.Equal(t, &models.RulesConfig{Keywords: "原词", ExcludeWords: "排除", MinDuration: 1800, MaxResults: 2}, saved.Selection)
}

func TestGapAppliesOriginalSelectionBeforePerShowLimit(t *testing.T) {
	db := newPatrolDB(t)
	require.NoError(t, db.AutoMigrate(&models.FeedGap{}))
	w := patrolWorkflow(t, db, "原规则", true)
	now := patrolNow.UTC()
	p := models.Podcast{FeedURL: "https://fixture.invalid/scope", IsSubscribed: true}
	require.NoError(t, db.Create(&p).Error)
	// A slow attempt can start before this job and publish the catch-up
	// report afterwards. Only claims already published consume no slot.
	later := patrolJob(t, db, w.ID, "cron-catchup", now.Add(-time.Minute), models.JobStatusCompleted, time.Second)
	job := patrolJob(t, db, w.ID, "cron", now.Add(-time.Hour), models.JobStatusPartial, time.Second)
	prior := patrolJob(t, db, w.ID, "cron", now.Add(-48*time.Hour), models.JobStatusCompleted, time.Second)
	from, until := now.Add(-25*time.Hour), now.Add(-time.Hour)
	report := func(j models.Job) models.Report {
		r := models.Report{JobID: j.ID, TimeRangeStart: from, TimeRangeEnd: until, GeneratedAt: now}
		require.NoError(t, db.Create(&r).Error)
		return r
	}
	old, original, catchup := report(prior), report(job), report(later)
	gap := models.FeedGap{JobID: job.ID, WorkflowID: w.ID, PodcastID: p.ID, ReportID: original.ID, Identity: syncsvc.FeedBinding(&p), From: from, Until: until, State: models.GapPending, Selection: &models.RulesConfig{Keywords: "技术", ExcludeWords: "广告", MinDuration: 1800, MaxResults: 1}}
	require.NoError(t, db.Create(&gap).Error)
	insert := func(title string, duration int) uint {
		ep := models.Episode{PodcastID: p.ID, Title: title, GUID: title, ShowNotes: "技术", Duration: duration, PublishedDate: until}
		require.NoError(t, db.Create(&ep).Error)
		return ep.ID
	}
	claim := func(id uint, r models.Report) {
		writeGapFixtureReport(t, db, r, p.ID, id)
		require.NoError(t, db.Create(&models.ReportEpisodeInclusion{WorkflowID: w.ID, JobID: r.JobID, EpisodeID: id, ReportID: r.ID, Trigger: "cron"}).Error)
	}
	insert("超出上限", 1801)
	selected := insert("只在简介命中", 1801)
	claim(insert("旧报告", 2400), old)
	insert("技术广告", 3600)
	insert("恰好门槛", 1800)
	require.NoError(t, db.Model(&w).Update("rules_config", models.RulesConfig{}).Error)
	var saved models.FeedGap
	require.NoError(t, db.First(&saved).Error)
	require.NoError(t, EvaluateGap(db, &saved, now))
	require.Equal(t, 1, saved.Pending)
	claim(selected, catchup)
	require.NoError(t, EvaluateGap(db, &saved, now))
	require.False(t, GapComplete(saved))
	saved.RecoveredAt = &now
	require.NoError(t, EvaluateGap(db, &saved, now))
	require.Equal(t, models.GapIncluded, saved.State)
	require.Zero(t, saved.Pending)
	require.Equal(t, catchup.ID, saved.IncludedReportID)
	require.Contains(t, saved.Evidence, "原规则排除 3 集")
	// No snapshot: do not reinterpret old reports using today's settings.
	saved.Selection = nil
	require.NoError(t, EvaluateGap(db, &saved, now))
	require.Equal(t, 3, saved.Pending)
	require.False(t, GapComplete(saved))
	require.Equal(t, models.GapManual, saved.State)
	require.Contains(t, saved.Evidence, "缺少原筛选条件")
	require.Contains(t, saved.Evidence, "3 集")
	require.NotContains(t, saved.Evidence, "等待正式收录")

	// An explicitly empty snapshot is proof that the original run had no filter.
	saved.Selection = &models.RulesConfig{}
	require.NoError(t, EvaluateGap(db, &saved, now))
	require.Equal(t, models.GapAwaitReport, saved.State)
	require.Equal(t, 3, saved.Pending)
}

func TestPerformanceHistoryAndRecovery(t *testing.T) {
	db := newPatrolDB(t)
	w := patrolWorkflow(t, db, "慢任务复发", true)
	base := patrolNow.Add(-10 * time.Hour)
	add := func(i int, d time.Duration) models.Job {
		j := patrolJob(t, db, w.ID, "cron", base.Add(time.Duration(i)*time.Hour), models.JobStatusCompleted, d)
		require.NoError(t, db.Create(&models.Report{JobID: j.ID, GeneratedAt: *j.EndTime}).Error)
		return j
	}
	for i := 0; i < 4; i++ {
		add(i, time.Minute)
	}
	first := add(4, 126*time.Second)
	var findings []models.WorkflowPatrolFinding
	check := func(n int, want int) {
		_, err := RunDailyPatrol(context.Background(), db, patrolNow.Add(time.Duration(n)*time.Minute))
		require.NoError(t, err)
		require.NoError(t, db.Where("kind=? AND status=?", models.PatrolKindSlowRun, models.PatrolStatusOpen).Find(&findings).Error)
		require.Len(t, findings, want)
	}
	check(0, 0)
	next := add(5, 127*time.Second)
	check(1, 1)
	check(2, 1)
	require.Contains(t, findings[0].ObjectKey, fmt.Sprint(next.ID))
	require.NotEqual(t, first.ID, next.ID)
	add(6, time.Minute)
	check(3, 1)
	add(7, time.Minute)
	var open models.WorkflowPatrolFinding
	require.NoError(t, db.Where("kind=? AND status=?", models.PatrolKindSlowRun, models.PatrolStatusOpen).First(&open).Error)
	recovered, err := patrolResolved(db, open)
	require.NoError(t, err)
	require.True(t, recovered)
	check(4, 0)
	add(8, 12*time.Minute)
	check(5, 1)
}

func TestReviewRechecksAndRollsBack(t *testing.T) {
	db := newPatrolDB(t)
	require.NoError(t, db.AutoMigrate(&models.FeedGap{}))
	now := patrolNow.UTC()
	w := patrolWorkflow(t, db, "预览", true)
	j := patrolJob(t, db, w.ID, "cron", now.Add(-time.Hour), models.JobStatusPartial, time.Minute)
	p := models.Podcast{FeedURL: "https://fixture.invalid/preview", XYZID: "preview", IsSubscribed: true}
	require.NoError(t, db.Create(&p).Error)
	r := models.Report{JobID: j.ID, TimeRangeStart: now.Add(-25 * time.Hour), TimeRangeEnd: now.Add(-time.Hour), GeneratedAt: now}
	require.NoError(t, db.Create(&r).Error)
	exec := models.JobExecution{JobID: j.ID, PodcastID: &p.ID, PodcastFeedURL: p.FeedURL, Status: models.ExecutionStatusFailed}
	require.NoError(t, db.Create(&exec).Error)
	require.NoError(t, registerReportGaps(db, &j, &r))
	require.NoError(t, db.Model(&models.FeedGap{}).Where("job_id=?", j.ID).Updates(map[string]any{"recovered_at": now, "due_at": nil}).Error)
	record := models.WorkflowPatrolFinding{Kind: models.PatrolKindFeedFailed, ObjectKey: fmt.Sprintf("podcast:%d/job:%d", p.ID, j.ID), WorkflowID: w.ID, CycleKey: "fixture", FirstSeenAt: now, LastSeenAt: now, Status: models.PatrolStatusOpen, Occurrences: 1}
	require.NoError(t, db.Create(&record).Error)
	plan, err := PreviewFinding(db, record, now)
	require.NoError(t, err)
	require.True(t, plan.Releasable)
	require.Equal(t, models.GapCovered, plan.State)
	apply := func(tx *gorm.DB, want bool) {
		ok, err := applyReviewedFinding(tx, record, plan, now)
		require.NoError(t, err)
		require.Equal(t, want, ok)
	}
	tx := db.Begin()
	apply(tx, true)
	require.NoError(t, tx.Rollback().Error)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error { apply(tx, true); return nil }))
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error { apply(tx, false); return nil }))
	require.NoError(t, db.Model(&record).Update("status", models.PatrolStatusOpen).Error)
	ep := models.Episode{PodcastID: p.ID, Title: "迟到", GUID: "new", PublishedDate: r.TimeRangeEnd.Add(-time.Minute)}
	require.NoError(t, db.Create(&ep).Error)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error { apply(tx, false); return nil }))
}

func TestGapUsesUnclaimedEpisodeTimeForLateWindow(t *testing.T) {
	db := newPatrolDB(t)
	w := patrolWorkflow(t, db, "晚到复核", true)
	w.RulesConfig.TimeRange = 7
	end := time.Date(2026, 12, 27, 7, 0, 0, 0, time.FixedZone("CST", 8*3600))
	from := end.AddDate(0, 0, -7)
	next := end.AddDate(0, 0, 7)
	p := models.Podcast{FeedURL: "https://fixture.invalid/weekly", IsSubscribed: true}

	require.NoError(t, db.Create(&p).Error)
	require.NoError(t, db.Model(&p).Update("created_at", from.AddDate(0, 0, -7)).Error)
	job := patrolJob(t, db, w.ID, "cron", end, models.JobStatusPartial, time.Second)
	first := models.Report{JobID: job.ID, TimeRangeStart: from, TimeRangeEnd: end, GeneratedAt: end}
	require.NoError(t, db.Create(&first).Error)
	require.NoError(t, db.Create(&models.JobExecution{JobID: job.ID, PodcastID: &p.ID, Status: models.ExecutionStatusFailed}).Error)
	gap := models.FeedGap{WorkflowID: w.ID, PodcastID: p.ID, JobID: job.ID, ReportID: first.ID, Identity: syncsvc.FeedBinding(&p), From: from, Until: end, RecoveredAt: &next, Selection: &models.RulesConfig{}}
	cutoff := next.AddDate(0, 0, -ScheduledFetchLookbackDays(7))
	updated := cutoff
	ep := models.Episode{PodcastID: p.ID, GUID: "late", Title: "修订在回看边界", PublishedDate: from.Add(time.Hour), UpdatedDate: &updated}
	require.NoError(t, db.Create(&ep).Error)
	rg := NewReportGenerator(db, nil)
	arrivals, err := rg.lateArrivalCandidates([]uint{p.ID}, cutoff, end)
	require.NoError(t, err)
	require.Len(t, arrivals, 1)

	selected, err := rg.eligibleLateEpisodeIDs(&w, arrivals)
	require.NoError(t, err)
	require.Equal(t, []uint{ep.ID}, selected)

	// Another unsuccessful fetch in the next scheduled window must
	// not label a candidate which is still inside that window as expired.
	later := patrolJob(t, db, w.ID, "cron-catchup", next, models.JobStatusPartial, time.Second)
	latest := models.Report{JobID: later.ID, TimeRangeStart: end, TimeRangeEnd: next, GeneratedAt: next}
	require.NoError(t, db.Create(&latest).Error)
	require.NoError(t, EvaluateGap(db, &gap, next))
	require.Equal(t, 1, gap.Pending)
	require.Equal(t, models.GapAwaitReport, gap.State, gap.Evidence)

	// A second, older episode has fallen out. It must not be counted
	// as two expired episodes or consume a slot ahead of the newer one.
	early := models.Episode{PodcastID: p.ID, GUID: "expired", Title: "窗口前一秒", PublishedDate: cutoff.Add(-time.Second)}
	require.NoError(t, db.Create(&early).Error)
	require.NoError(t, EvaluateGap(db, &gap, next))
	require.Equal(t, models.GapManual, gap.State)
	require.Equal(t, 2, gap.Pending)
	require.Contains(t, gap.Evidence, "其中 1 集已超出")
	gap.Selection.MaxResults = 1
	require.NoError(t, EvaluateGap(db, &gap, next))
	require.Equal(t, models.GapAwaitReport, gap.State)
	require.Equal(t, 1, gap.Pending)
	require.Contains(t, gap.Evidence, "原规则排除 1 集")

	// A later claim satisfies the selected slot even when a still older
	// episode was left out by the original cap.
	writeGapFixtureReport(t, db, latest, p.ID, ep.ID)
	require.NoError(t, db.Create(&models.ReportEpisodeInclusion{WorkflowID: w.ID, EpisodeID: ep.ID, JobID: later.ID, ReportID: latest.ID, Trigger: "cron-catchup"}).Error)
	require.NoError(t, EvaluateGap(db, &gap, next))
	require.Zero(t, gap.Pending)
	require.Equal(t, models.GapIncluded, gap.State)
	gap.Selection.MaxResults = 0
	require.NoError(t, EvaluateGap(db, &gap, next))
	require.Equal(t, 1, gap.Pending)
	require.Equal(t, models.GapManual, gap.State)
}

func TestGapUsesLatestScheduledCutoffNotLatestStart(t *testing.T) {
	db := newPatrolDB(t)
	w := patrolWorkflow(t, db, "改排期", true)
	end := time.Date(2027, 1, 3, 7, 0, 0, 0, time.FixedZone("CST", 8*3600))
	report := func(trigger string, until time.Time, days int) {
		job := patrolJob(t, db, w.ID, trigger, until, models.JobStatusCompleted, time.Second)
		require.NoError(t, db.Create(&models.Report{JobID: job.ID, TimeRangeStart: until.AddDate(0, 0, -days), TimeRangeEnd: until, GeneratedAt: end}).Error)
	}
	report("cron", end, 7)
	report("cron-catchup", end.AddDate(0, 0, -1), 1)
	report("manual", end.AddDate(0, 0, 1), 1)
	start, err := latestGapWindowStart(db, w.ID)
	require.NoError(t, err)
	require.True(t, start.Equal(end.AddDate(0, 0, -10)), start)
}

func writeGapFixtureReport(t *testing.T, db *gorm.DB, report models.Report, showID, episodeID uint) {
	t.Helper()
	var ep models.Episode
	require.NoError(t, db.First(&ep, episodeID).Error)
	entries := models.ReportEpisodeList{{EpisodeID: episodeID, PodcastID: showID, PodcastTitle: "原节目", EpisodeTitle: ep.Title}}
	body := "# 正式报告\n\n## 📝 单集详情\n\n### 节目名称：原节目\n\n**单集数量**: 1\n\n#### 单集名称：" + ep.Title + "\n\n"
	require.NoError(t, db.Model(&report).Updates(map[string]any{"content": body, "structured_episodes": entries, "episodes_count": 1, "matched_count": 1}).Error)
}
func TestGapRejectsDisputedPublication(t *testing.T) {
	db := newPatrolDB(t)
	require.NoError(t, db.AutoMigrate(&models.FeedGap{}))
	now := patrolNow.UTC()
	w := patrolWorkflow(t, db, "日期冻结", true)
	j := patrolJob(t, db, w.ID, "cron", now.Add(-time.Hour), models.JobStatusPartial, 20*time.Second)
	p := models.Podcast{FeedURL: "https://fixture.invalid/program", XYZID: "stable", IsSubscribed: true}
	require.NoError(t, db.Create(&p).Error)
	r := models.Report{JobID: j.ID, TimeRangeStart: now.Add(-25 * time.Hour), TimeRangeEnd: now.Add(-time.Hour), GeneratedAt: now}
	require.NoError(t, db.Create(&r).Error)
	exec := models.JobExecution{JobID: j.ID, PodcastID: &p.ID, PodcastFeedURL: p.FeedURL, Status: models.ExecutionStatusFailed}
	require.NoError(t, db.Create(&exec).Error)
	require.NoError(t, registerReportGaps(db, &j, &r))
	var g models.FeedGap
	require.NoError(t, db.First(&g).Error)
	require.NoError(t, EvaluateGap(db, &g, now))
	require.False(t, GapComplete(g))
	g.RecoveredAt = &now
	require.NoError(t, EvaluateGap(db, &g, now))
	require.Equal(t, models.GapCovered, g.State)
	ep := models.Episode{PodcastID: p.ID, Title: "same boundary", GUID: "episode", PublishedDate: g.Until}
	require.NoError(t, db.Create(&ep).Error)

	// Legacy registration has no recorded filter. The date alone is not a claim.
	require.Nil(t, g.Selection)
	require.NoError(t, EvaluateGap(db, &g, now))
	require.Equal(t, models.GapManual, g.State)
	require.Equal(t, 1, g.Pending)
	require.False(t, GapComplete(g))

	// Report creation records even an unrestricted selection in the same transaction.
	require.NoError(t, db.Model(&g).Update("selection", models.RulesConfig{}).Error)
	require.NoError(t, db.First(&g).Error)
	require.Equal(t, &models.RulesConfig{}, g.Selection)
	require.NoError(t, EvaluateGap(db, &g, now))
	require.Equal(t, models.GapAwaitReport, g.State)
	require.Equal(t, 1, g.Pending)
	require.NoError(t, db.Create(&models.ReportEpisodeInclusion{WorkflowID: w.ID, JobID: j.ID, EpisodeID: ep.ID, ReportID: r.ID, Trigger: "cron"}).Error)

	mark := "# 正式报告\n\n## 📝 单集详情\n\n### 节目名称：原节目\n\n**单集数量**: 1\n\n#### 单集名称：" + ep.Title + "\n\n"
	entries := models.ReportEpisodeList{{EpisodeID: ep.ID, PodcastID: p.ID, PodcastTitle: "原节目", EpisodeTitle: ep.Title}}
	require.NoError(t, db.Model(&j).Update("episodes_matched", 1).Error)
	require.NoError(t, db.Model(&r).Updates(map[string]any{"content": mark, "episodes_count": 1, "matched_count": 1, "structured_episodes": entries}).Error)
	require.NoError(t, EvaluateGap(db, &g, now))
	require.True(t, GapComplete(g))
	other := entries[0]
	other.PodcastID++
	other.EpisodeID++
	other.PodcastTitle = "共用音频的另一个节目"
	joint := models.ReportEpisodeList{other, entries[0]}
	twin := entries[0]
	twin.EpisodeID++
	ambiguous := models.ReportEpisodeList{entries[0], twin}
	otherBlock := "### 节目名称：" + other.PodcastTitle + "\n\n**单集数量**: 1\n\n#### 单集名称：" + ep.Title + "\n\n"
	// Older imports sometimes put shows in a different order. Use both
	// headings from the saved snapshot instead of a global title lookup.
	require.NoError(t, db.Model(&r).Updates(map[string]any{"content": mark + "---\n\n" + otherBlock, "structured_episodes": joint, "episodes_count": 2, "matched_count": 2}).Error)
	require.NoError(t, EvaluateGap(db, &g, now))
	require.True(t, GapComplete(g))
	for _, tc := range []struct {
		name   string
		body   string
		status models.JobStatus
		list   models.ReportEpisodeList
	}{
		{"same title only under the other show", "# 正式报告\n\n## 📝 单集详情\n\n" + otherBlock, j.Status, joint},
		{"wrong show heading", "# 正式报告\n\n## 📝 单集详情\n\n" + otherBlock, j.Status, entries},
		{"same show twice", mark + "---\n\n#### 单集名称：" + ep.Title + "\n\n", j.Status, entries},
		{"only in summary", "# 正式报告\n\n### 节目名称：原节目\n\n#### 单集名称：" + ep.Title + "\n\n## 📝 单集详情\n\n没有入选", j.Status, entries},
		{"show notes are not a second listing", "# 正式报告\n\n## 📝 单集详情\n\n" + otherBlock +
			"**节目详情**:\n\n### 节目名称：原节目\n\n#### 单集名称：" + ep.Title + "\n", j.Status, joint},
		{"ambiguous IDs within one show", mark, j.Status, ambiguous},
		{"only show title changed", strings.Replace(mark, "节目名称：原节目", "节目名称：转载节目", 1), j.Status, entries},
		{"no body", "  ", j.Status, entries},
		{"quoted heading", "# 正式报告\n\n## 📝 单集详情\n\n### 节目名称：原节目\n\n正文提到了#### 单集名称：" + ep.Title + "\n", j.Status, entries},
		{"missing list", mark, j.Status, nil},
		{"unrelated body", "#### 单集名称：另一集\n\n", j.Status, entries},
		{"wrong episode", mark, j.Status, models.ReportEpisodeList{{EpisodeID: ep.ID + 1, PodcastID: p.ID, PodcastTitle: "原节目", EpisodeTitle: ep.Title}}},
		{"wrong show", mark, j.Status, models.ReportEpisodeList{{EpisodeID: ep.ID, PodcastID: p.ID + 1, PodcastTitle: "原节目", EpisodeTitle: ep.Title}}},
		{"cancelled", mark, models.JobStatusCancelled, entries},
		{"not final", mark, models.JobStatusFinalizing, entries},
		{"duplicate", mark, j.Status, append(entries, entries[0])},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, db.Model(&r).Updates(map[string]any{"content": tc.body, "structured_episodes": tc.list}).Error)
			require.NoError(t, db.Model(&j).Update("status", tc.status).Error)
			require.NoError(t, EvaluateGap(db, &g, now))
			require.False(t, GapComplete(g))
			require.Equal(t, models.GapManual, g.State)
			require.Zero(t, g.IncludedReportID)
			require.Equal(t, 1, g.Pending)
			var claims int64
			require.NoError(t, db.Model(&models.ReportEpisodeInclusion{}).Where("episode_id=?", ep.ID).Count(&claims).Error)
			require.EqualValues(t, 1, claims)
		})
	}

	// SQLite allows an older claim to omit the job. Check the earlier-report
	// exclusion and the later claim separately. Neither case releases the slot.
	require.NoError(t, db.Model(&r).Updates(map[string]any{"content": mark, "structured_episodes": entries}).Error)
	require.NoError(t, db.Model(&models.ReportEpisodeInclusion{}).Where("episode_id=?", ep.ID).Update("job_id", nil).Error)
	for _, rid := range []uint{r.ID, r.ID + 1} {
		clone := g
		clone.Pending = 0
		clone.IncludedReportID = 0
		clone.ReportID = rid
		_, err := evaluateGapSelection(db, &clone)
		require.NoError(t, err)
		require.Equal(t, 1, clone.Pending)
		require.Zero(t, clone.IncludedReportID)
	}
	require.NoError(t, EvaluateGap(db, &g, now))
	require.Equal(t, models.GapManual, g.State)
	require.NoError(t, db.Model(&models.ReportEpisodeInclusion{}).Where("episode_id=?", ep.ID).Update("job_id", j.ID).Error)

	// Bad historical JSON only affects the disputed gap, not the entire patrol.
	require.NoError(t, db.Model(&r).Update("structured_episodes", "{").Error)
	require.NoError(t, EvaluateGap(db, &g, now))
	require.Equal(t, models.GapManual, g.State)
	require.Equal(t, 1, g.Pending)

	// A later correction can close the original gap. Current metadata is not
	// the title that appeared in the earlier report.
	require.NoError(t, db.Model(&ep).Update("title", "后来改的新标题").Error)
	require.NoError(t, db.Model(&r).Updates(map[string]any{"content": mark, "structured_episodes": entries}).Error)
	require.NoError(t, db.Model(&j).Update("status", models.JobStatusCompleted).Error)
	require.NoError(t, EvaluateGap(db, &g, now))
	require.Equal(t, models.GapIncluded, g.State)
	require.Equal(t, r.ID, g.IncludedReportID)
	require.Zero(t, g.Pending)
}

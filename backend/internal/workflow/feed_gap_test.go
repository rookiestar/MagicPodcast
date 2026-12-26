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
	require.NoError(t, EvaluateGap(db, &g, now))
	require.Equal(t, models.GapAwaitReport, g.State)
	require.Equal(t, 1, g.Pending)
	require.NoError(t, db.Create(&models.ReportEpisodeInclusion{WorkflowID: w.ID, JobID: j.ID, EpisodeID: ep.ID, ReportID: r.ID, Trigger: "cron"}).Error)
	require.NoError(t, EvaluateGap(db, &g, now))
	require.Equal(t, models.GapIncluded, g.State)
	require.NoError(t, db.Model(&p).Update("feed_url", "https://fixture.invalid/replaced").Error)
	require.NoError(t, EvaluateGap(db, &g, now))
	require.Equal(t, models.GapManual, g.State)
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

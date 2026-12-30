package workflow

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"magicpodcast/internal/models"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func revisionFixture(t *testing.T, count int, summary ...SummarizerInterface) (*lateArrivalFixture, models.Job, models.Report) {
	t.Helper()
	f := newLateArrivalFixture(t)
	db := f.db
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { require.NoError(t, pool.Close()) })
	require.NoError(t, db.AutoMigrate(&models.FeedGap{}, &models.ReportRevision{}))
	f.workflow.RulesConfig = models.RulesConfig{TimeRange: 7, LLMEnabled: len(summary) > 0}
	require.NoError(t, db.Model(&f.workflow).Update("rules_config", f.workflow.RulesConfig).Error)
	job := f.createOfficialRound(t, "cron", lateArrivalBase)
	require.NoError(t, freezeSelection(db, &job, &f.workflow, []models.Podcast{f.podcast}))
	require.NoError(t, db.Model(&models.JobExecution{}).Where("job_id=?", job.ID).Update("status", models.ExecutionStatusFailed).Error)
	for i := 0; i < count; i++ {
		f.createEpisode(t, fmt.Sprint(i), fmt.Sprintf("原条目%d", i), lateArrivalBase.Add(-time.Hour), lateArrivalBase)
	}
	require.NoError(t, db.Model(&job).Update("status", models.JobStatusFinalizing).Error)
	var provider SummarizerInterface
	if len(summary) > 0 {
		provider = summary[0]
		f.workflow.RulesConfig.LLMEnabled = true
		require.NoError(t, db.Model(&f.workflow).Update("rules_config", f.workflow.RulesConfig).Error)
	}
	report, err := NewReportGenerator(db, provider).generateForJob(t.Context(), &job, &f.workflow, models.JobStatusFailed)
	require.NoError(t, err)
	require.Equal(t, count, report.MatchedCount)
	require.NoError(t, db.First(report, report.ID).Error)
	require.NoError(t, db.First(&job, job.ID).Error)
	now := time.Now().UTC()
	require.NoError(t, db.Model(&models.FeedGap{}).Where("job_id=?", job.ID).Updates(map[string]any{"recovered_at": now, "due_at": nil, "state": models.GapAwaitReport}).Error)
	return f, job, *report
}

func TestRevisionPublishTenAndRollback(t *testing.T) {
	for _, count := range []int{0, 2} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			f, job, r := revisionFixture(t, count)
			db := f.db
			gen := NewReportGenerator(db, nil)
			for i := 0; i < 10; i++ {
				f.createEpisode(t, fmt.Sprint(100+i), fmt.Sprintf("补回第%d集", i), lateArrivalBase.Add(-time.Duration(i)*time.Hour), time.Now())
			}
			diff, err := PreviewReportRevision(db, r.ID, time.Now())
			require.NoError(t, err)
			require.Empty(t, diff.Review)
			require.Len(t, diff.Add, 10)
			require.Len(t, f.inclusionRows(t), count)
			for round := 0; round <= 1; round++ {
				added, err := gen.PublishRevision(t.Context(), r.ID)
				require.NoError(t, err)
				require.Equal(t, 10*(1-round), added)
			}
			var updated models.Report
			require.NoError(t, db.First(&updated, r.ID).Error)
			require.Equal(t, r.JobID, updated.JobID)
			require.Equal(t, r.Title, updated.Title)
			require.Equal(t, r.GeneratedAt.UTC(), updated.GeneratedAt.UTC())
			require.Len(t, updated.StructuredEpisodes, count+10)
			require.Equal(t, count+10, updated.EpisodesCount)
			require.Equal(t, count+10, updated.MatchedCount)
			require.Equal(t, len(updated.Content), updated.FileSize)
			require.Len(t, f.inclusionRows(t), count+10)
			for _, ep := range updated.StructuredEpisodes {
				require.Contains(t, updated.Content, ep.EpisodeTitle)
			}
			require.NoError(t, db.First(&job, job.ID).Error)
			require.Equal(t, models.JobStatusPartial, job.Status)
			require.Equal(t, count+10, job.EpisodesMatched)
			var g models.FeedGap
			require.NoError(t, db.First(&g).Error)
			require.True(t, GapComplete(g), g.Evidence)
			require.NoError(t, db.AutoMigrate(&models.WorkflowPatrolFinding{}))
			finding := models.WorkflowPatrolFinding{WorkflowID: job.WorkflowID, Kind: models.PatrolKindFeedFailed, ObjectKey: fmt.Sprintf("podcast:%d/job:%d", g.PodcastID, job.ID), Status: models.PatrolStatusArchived}
			require.NoError(t, db.Create(&finding).Error)
			require.NoError(t, RollbackReportRevision(db, r.ID, 2))
			require.NoError(t, db.First(&finding, finding.ID).Error)
			require.Equal(t, models.PatrolStatusOpen, finding.Status)
			var restored models.Report
			require.NoError(t, db.First(&restored, r.ID).Error)
			require.Equal(t, r.StructuredEpisodes, restored.StructuredEpisodes)
			require.Equal(t, r.Content, restored.Content)
			require.Len(t, f.inclusionRows(t), count)
			require.NoError(t, db.First(&g).Error)
			require.Equal(t, 10, g.Pending)
			require.ErrorIs(t, RollbackReportRevision(db, r.ID, 2), ErrReportReview)
			_, err = gen.PublishRevision(t.Context(), r.ID)
			require.ErrorIs(t, err, ErrReportReview)
		})
	}
}

func TestRepairAbortBeforeVersionIsAtomic(t *testing.T) {
	f, _, r := revisionFixture(t, 1)
	f.createEpisode(t, "staged", "事务中断", lateArrivalBase, time.Now())
	require.NoError(t, f.db.Exec("CREATE TRIGGER block_version BEFORE INSERT ON report_revisions WHEN NEW.version=2 BEGIN SELECT RAISE(ABORT,'interrupted'); END").Error)
	_, err := NewReportGenerator(f.db, nil).PublishRevision(t.Context(), r.ID)
	require.ErrorContains(t, err, "interrupted")
	var body models.Report
	require.NoError(t, f.db.First(&body, r.ID).Error)
	require.Equal(t, r.Content, body.Content)
	require.Len(t, f.inclusionRows(t), 1)
	require.NoError(t, f.db.Exec("DROP TRIGGER block_version").Error)
	require.NoError(t, f.db.Model(&r).Update("content", "人工修订").Error)
	inspect, err := PreviewReportRevision(f.db, r.ID, time.Now())
	require.NoError(t, err)
	require.Equal(t, "人工修订", inspect.original.Content)
	require.NotEmpty(t, inspect.Review)
	require.Empty(t, inspect.Add)
	require.Equal(t, models.GapManual, inspect.Gaps[0].State)
	_, err = NewReportGenerator(f.db, nil).PublishRevision(t.Context(), r.ID)
	require.ErrorIs(t, err, ErrReportReview)
	require.Len(t, f.inclusionRows(t), 1)
}

func TestRevisionRepeatAfterReopen(t *testing.T) {
	f, _, r := revisionFixture(t, 1)
	f.createEpisode(t, "first", "首期补入", lateArrivalBase, time.Now())
	t.Setenv("MAGICPODCAST_PAUSE_REPORT_REVISIONS", "1")
	n, err := NewReportGenerator(f.db, nil).PublishRevision(t.Context(), r.ID)
	require.NoError(t, err)
	require.Zero(t, n)
	t.Setenv("MAGICPODCAST_PAUSE_REPORT_REVISIONS", "")
	file := filepath.Join(t.TempDir(), "restart.db")
	require.NoError(t, f.db.Exec("VACUUM INTO ?", file).Error)
	for _, expected := range []int{1, 0} {
		fresh, err := gorm.Open(sqlite.Open(file), &gorm.Config{})
		require.NoError(t, err)
		pool, err := fresh.DB()
		require.NoError(t, err)
		n, err = NewReportGenerator(fresh, nil).PublishRevision(t.Context(), r.ID)
		require.NoError(t, pool.Close())
		require.NoError(t, err)
		require.Equal(t, expected, n)
	}
}

func TestRevisionSummaryConflictLeavesQueue(t *testing.T) {
	f, _, r := revisionFixture(t, 1, &stubSummarizer{})
	f.createEpisode(t, "late", "晚到", lateArrivalBase, time.Now())
	client := &stubSummarizer{}
	rg := NewReportGenerator(f.db, client)
	n, err := rg.PublishRevision(t.Context(), r.ID)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.NoError(t, f.db.Model(&models.Report{}).Where("id=?", r.ID).Update("content", "人工改过的正文").Error)
	require.ErrorIs(t, rg.UpdateRevisionSummary(t.Context(), r.ID), ErrReportReview)
	head, err := revisionHead(f.db, r.ID)
	require.NoError(t, err)
	require.Equal(t, "review", head.SummaryState)
	require.NoError(t, rg.UpdateRevisionSummary(t.Context(), r.ID))
	require.Zero(t, client.calls)
	var saved models.Report
	require.NoError(t, f.db.First(&saved, r.ID).Error)
	require.Equal(t, "人工改过的正文", saved.Content)
}

func TestRevisionSummaryOncePerPublication(t *testing.T) {
	for _, outcome := range []string{"ok", "service failure", "interrupted", "unknown", "response lost"} {
		t.Run(outcome, func(t *testing.T) {
			f, job, r := revisionFixture(t, 1, &stubSummarizer{})
			require.NotEmpty(t, r.LLMSummary)
			f.createEpisode(t, "late", "晚到", lateArrivalBase, time.Now())
			client := &stubSummarizer{}
			rg := NewReportGenerator(f.db, client)
			n, err := rg.PublishRevision(t.Context(), r.ID)
			require.NoError(t, err)
			require.Equal(t, 1, n)
			require.Zero(t, client.calls)
			var current models.Report
			require.NoError(t, f.db.First(&current, r.ID).Error)
			require.Empty(t, current.LLMSummary)
			require.NotContains(t, current.Content, r.LLMSummary)
			require.Equal(t, 2, current.EpisodesCount)
			require.Contains(t, current.Content, "晚到")
			state := "ready"
			switch outcome {
			case "service failure":
				client.err = fmt.Errorf("service returned failure")
				state = "failed"
			case "unknown":
				client.err = context.DeadlineExceeded
				state = "uncertain"
			case "response lost":
				require.NoError(t, f.db.Exec("CREATE TRIGGER summary_lost BEFORE UPDATE OF llm_summary ON reports BEGIN SELECT RAISE(ABORT,'summary lost'); END").Error)
				state = "uncertain"
			case "interrupted":
				ctx, cancel := context.WithCancel(t.Context())
				rg.summarizer = &interruptSummary{interrupt: cancel}
				require.ErrorIs(t, rg.UpdateRevisionSummary(ctx, r.ID), context.Canceled)
				state = "uncertain"
			}
			if outcome != "interrupted" {
				err := rg.UpdateRevisionSummary(t.Context(), r.ID)
				if state == "uncertain" {
					require.Error(t, err)
				} else {
					require.NoError(t, err)
				}
			}
			head, err := revisionHead(f.db, r.ID)
			require.NoError(t, err)
			require.Equal(t, state, head.SummaryState)
			require.NoError(t, NewReportGenerator(f.db, client).UpdateRevisionSummary(t.Context(), r.ID))
			if outcome == "interrupted" {
				require.Zero(t, client.calls)
			} else {
				require.Equal(t, 1, client.calls)
			}
			var latest models.Report
			require.NoError(t, f.db.First(&latest, r.ID).Error)
			require.Contains(t, latest.Content, "晚到")
			require.Equal(t, job.ID, latest.JobID)
			if state == "ready" {
				require.Equal(t, 2, latest.LLMSummaryTotal)
				require.Equal(t, "ok", latest.LLMSummary)
				require.Contains(t, latest.Content, latest.LLMSummary)
				require.NoError(t, RollbackReportRevision(f.db, r.ID, 2))
				var restored models.Report
				require.NoError(t, f.db.First(&restored, r.ID).Error)
				require.Equal(t, r.LLMSummary, restored.LLMSummary)
				require.Equal(t, r.Content, restored.Content)
			} else {
				require.Empty(t, latest.LLMSummary)
				require.NotEmpty(t, latest.LLMError)
			}
		})
	}
}

func TestRevisionUsesFirstOfficialPublicationAndManualIndependence(t *testing.T) {
	for _, owner := range []string{"cron", "manual"} {
		t.Run(owner, func(t *testing.T) {
			f, job, r := revisionFixture(t, 1)
			ep := f.createEpisode(t, "shared", "同一候选", lateArrivalBase.Add(-time.Hour), time.Now())
			later := f.createOfficialRound(t, owner, lateArrivalBase.Add(2*time.Hour))
			laterReport := f.generate(t, &later)
			require.Contains(t, structuredIDs(laterReport), ep.ID)
			n, err := NewReportGenerator(f.db, nil).PublishRevision(t.Context(), r.ID)
			require.NoError(t, err)
			var g models.FeedGap
			require.NoError(t, f.db.Where("job_id=?", job.ID).First(&g).Error)
			require.Equal(t, models.GapIncluded, g.State, g.Evidence)
			if owner == "cron" {
				require.Zero(t, n)
				require.Equal(t, laterReport.ID, g.IncludedReportID)
			} else {
				require.Equal(t, 1, n)
				require.Equal(t, r.ID, g.IncludedReportID)
			}
			require.Len(t, f.inclusionRows(t), 2)
		})
	}
}

func TestRevisionScheduledWorkerMergesAndRechecks(t *testing.T) {
	f, _, r := revisionFixture(t, 0)
	f.createEpisode(t, "1", "可读首集", lateArrivalBase, time.Now())
	exec := NewExecutor(f.db, nil, nil, nil)
	require.NoError(t, f.db.Model(&models.FeedGap{}).Where("report_id=?", r.ID).Updates(map[string]any{"checked_at": time.Now().UTC(), "pending": 1}).Error)
	require.NoError(t, exec.reviseDueReports(t.Context()))
	require.NoError(t, exec.reviseDueReports(t.Context()))
	head, err := revisionHead(f.db, r.ID)
	require.NoError(t, err)
	require.Equal(t, 2, head.Version)
	require.Len(t, f.inclusionRows(t), 1)
}

func TestRevisionCapAndDuplicatePublishers(t *testing.T) {
	for _, mode := range []string{"limit", "duplicate", "report edit", "losing publisher", "initial seal"} {
		t.Run(mode, func(t *testing.T) {
			f, job, r := revisionFixture(t, 1)
			db := f.db
			ep := f.createEpisode(t, "second", "待补", lateArrivalBase, time.Now())
			switch mode {
			case "limit":
				job.Selection.Rules.MaxResults = 1
				require.NoError(t, db.Model(&job).Select("Selection").Updates(&job).Error)
				require.NoError(t, db.Model(&models.FeedGap{}).Where("job_id=?", job.ID).Update("selection", models.RulesConfig{MaxResults: 1}).Error)
				plan, err := PreviewReportRevision(db, r.ID, time.Now())
				require.NoError(t, err)
				require.Contains(t, plan.Review, "上限")
				require.Empty(t, plan.Add)
			case "initial seal":
				require.NoError(t, db.Where("report_id=?", r.ID).Delete(&models.ReportRevision{}).Error)
			case "report edit":
				require.NoError(t, db.Model(&r).Update("content", r.Content+"\n人工校注").Error)
			case "losing publisher":
				next := f.createOfficialRound(t, "cron", lateArrivalBase.Add(time.Hour))
				require.NoError(t, db.Model(&next).Update("status", models.JobStatusFinalizing).Error)
				require.NoError(t, db.Exec(fmt.Sprintf("CREATE TRIGGER after_select BEFORE INSERT ON report_episode_inclusions WHEN NEW.job_id=%d AND NEW.episode_id=%d BEGIN SELECT RAISE(ABORT,'competing round'); END", job.ID, ep.ID)).Error)
				_, err := NewReportGenerator(db, nil).PublishRevision(t.Context(), r.ID)
				require.Error(t, err)
				require.NoError(t, db.Exec("DROP TRIGGER after_select").Error)
				winner, err := NewReportGenerator(db, nil).generateForJob(t.Context(), &next, nil, models.JobStatusCompleted)
				require.NoError(t, err)
				require.Contains(t, structuredIDs(winner), ep.ID)
				count, err := NewReportGenerator(db, nil).PublishRevision(t.Context(), r.ID)
				require.Zero(t, count)
				require.NoError(t, err)
				require.Equal(t, winner.ID, f.inclusionIDs(t)[ep.ID].ReportID)
				return
			case "duplicate":
				start := make(chan struct{})
				done := make(chan error, 2)
				for i := 0; i < 2; i++ {
					go func() {
						<-start
						_, err := NewReportGenerator(db, nil).PublishRevision(t.Context(), r.ID)
						done <- err
					}()
				}
				close(start)
				for i := 0; i < 2; i++ {
					err := <-done
					if err != nil {
						require.ErrorIs(t, err, ErrReportReview)
					}
				}
				head, err := revisionHead(db, r.ID)
				require.NoError(t, err)
				require.Equal(t, 2, head.Version)
				require.Len(t, f.inclusionRows(t), 2)
				return
			}
			_, err := NewReportGenerator(db, nil).PublishRevision(t.Context(), r.ID)
			require.ErrorIs(t, err, ErrReportReview)
			require.Len(t, f.inclusionRows(t), 1)
		})
	}
}

func TestRevisionMissingOriginalClaim(t *testing.T) {
	f, _, r := revisionFixture(t, 1)
	f.createEpisode(t, "extra", "补入", lateArrivalBase, time.Now())
	require.NoError(t, f.db.Where("report_id=?", r.ID).Delete(&models.ReportEpisodeInclusion{}).Error)
	_, err := NewReportGenerator(f.db, nil).PublishRevision(t.Context(), r.ID)
	require.ErrorIs(t, err, ErrReportReview)
	require.Empty(t, f.inclusionRows(t))
}

func TestReviewedHistoryBoundToOriginalAndExactList(t *testing.T) {
	f, job, r := revisionFixture(t, 1)
	f.createEpisode(t, "review", "历史候选", lateArrivalBase, time.Now())
	db := f.db
	require.NoError(t, db.Where("report_id=?", r.ID).Delete(&models.ReportRevision{}).Error)
	require.NoError(t, db.Model(&job).Update("selection", nil).Error)
	rg := NewReportGenerator(db, nil)
	_, err := rg.PublishRevision(t.Context(), r.ID)
	require.ErrorIs(t, err, ErrReportReview)
	plan, err := PreviewHistoricalRevision(db, r.ID, time.Now())
	require.NoError(t, err)
	require.Len(t, plan.Add, 1)
	stale := plan
	stale.Add = []uint{999}
	_, err = rg.PublishReviewedHistory(t.Context(), stale)
	require.ErrorIs(t, err, ErrReportReview)
	require.NoError(t, db.Model(&r).Update("title", "人工校对").Error)
	_, err = rg.PublishReviewedHistory(t.Context(), plan)
	require.ErrorIs(t, err, ErrReportReview)
	require.Len(t, f.inclusionRows(t), 1)
	plan, err = PreviewHistoricalRevision(db, r.ID, time.Now())
	require.NoError(t, err)
	for _, want := range []int{1, 0} {
		n, err := rg.PublishReviewedHistory(t.Context(), plan)
		require.NoError(t, err)
		require.Equal(t, want, n)
	}
	require.NoError(t, RollbackReportRevision(db, r.ID, 2))
	var restored models.Report
	require.NoError(t, db.First(&restored, r.ID).Error)
	require.Equal(t, "人工校对", restored.Title)
	require.Len(t, f.inclusionRows(t), 1)
}

// Hold the next scheduled issue in its own summary call while the manual
// and original publications both complete. Re-evaluate the losing selection.
func TestRevisionWinsWhileNextSummaryIsRunning(t *testing.T) {
	f, _, r := revisionFixture(t, 1)
	f.workflow.RulesConfig.LLMEnabled = true
	require.NoError(t, f.db.Model(&f.workflow).Update("rules_config", f.workflow.RulesConfig).Error)
	ep := f.createEpisode(t, "shared", "交叉候选", lateArrivalBase.Add(-time.Hour), time.Now())
	scheduled := f.createOfficialRound(t, "cron", lateArrivalBase.Add(time.Hour))
	manual := f.createOfficialRound(t, "manual", lateArrivalBase.Add(time.Hour))
	require.NoError(t, freezeSelection(f.db, &scheduled, &f.workflow, []models.Podcast{f.podcast}))
	require.NoError(t, f.db.Model(&scheduled).Update("status", models.JobStatusFinalizing).Error)
	provider := &interruptSummary{interrupt: func() {
		manualReport := f.generate(t, &manual)
		require.Contains(t, structuredIDs(manualReport), ep.ID)
		added, err := NewReportGenerator(f.db, nil).PublishRevision(t.Context(), r.ID)
		require.NoError(t, err)
		require.Equal(t, 1, added)
	}}
	next, err := NewReportGenerator(f.db, provider).generateForJob(t.Context(), &scheduled, nil, models.JobStatusCompleted)
	require.NoError(t, err)
	require.Equal(t, 1, provider.calls)
	require.NotContains(t, structuredIDs(next), ep.ID)
	require.NotContains(t, next.Content, ep.Title)
	require.Empty(t, next.LLMSummary)
	require.Equal(t, r.ID, f.inclusionIDs(t)[ep.ID].ReportID)
	require.Len(t, f.inclusionRows(t), 2)
}

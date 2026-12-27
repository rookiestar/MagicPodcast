package workflow

import (
	"context"
	"testing"
	"time"

	"magicpodcast/internal/llm"
	"magicpodcast/internal/models"

	"github.com/stretchr/testify/require"
)

type interruptSummary struct {
	stubSummarizer
	interrupt func()
}

func (s *interruptSummary) GenerateForReport(ctx context.Context, data []llm.EpisodeReportData, workflowName, prompt string, opts llm.SummaryOptions) (*llm.SummaryResult, error) {
	s.interrupt()
	return s.stubSummarizer.GenerateForReport(ctx, data, workflowName, prompt, opts)
}

func TestReportPublicationRequiresActiveJob(t *testing.T) {
	for _, stage := range []string{"already cancelled", "context cancelled", "during summary", "claim rejected", "terminal write rejected", "replay"} {
		t.Run(stage, func(t *testing.T) {
			f := newLateArrivalFixture(t)
			pool, err := f.db.DB()
			require.NoError(t, err)
			defer pool.Close()
			pool.SetMaxOpenConns(1)
			job, exec := seedLLMJob(t, f.db, true)
			stale := *job
			cancel := func() {
				require.NoError(t, f.db.Model(&models.Job{}).Where("id=?", job.ID).Update("status", models.JobStatusCancelled).Error)
			}
			summary := &interruptSummary{interrupt: func() {}}
			ctx, stop := context.WithCancel(t.Context())
			defer stop()
			want := models.JobStatusCancelled
			switch stage {
			case "already cancelled":
				cancel()
			case "context cancelled":
				stop()
			case "claim rejected":
				want = models.JobStatusFailed
				require.NoError(t, f.db.Exec("CREATE TRIGGER stop_claim BEFORE UPDATE OF status ON jobs WHEN NEW.status='finalizing' BEGIN SELECT RAISE(ABORT,'interrupted'); END").Error)
			case "during summary":
				summary.interrupt = cancel
			case "terminal write rejected":
				want = models.JobStatusFailed
				require.NoError(t, f.db.Exec("CREATE TRIGGER stop_publication BEFORE UPDATE OF status ON jobs WHEN NEW.status='completed' BEGIN SELECT RAISE(ABORT,'interrupted'); END").Error)
			case "replay":
				want = models.JobStatusCompleted
			}
			executor := NewExecutor(f.db, nil, nil, summary)
			executor.finalizeJob(ctx, job, []*models.JobExecution{exec}, nil)
			if stage == "replay" {
				executor.finalizeJob(t.Context(), &stale, []*models.JobExecution{exec}, nil)
			}
			var saved models.Job
			require.NoError(t, f.db.First(&saved, job.ID).Error)
			require.Equal(t, want, saved.Status)
			var reports []models.Report
			require.NoError(t, f.db.Where("job_id=?", job.ID).Find(&reports).Error)
			if stage == "replay" {
				require.Len(t, reports, 1)
				require.Len(t, f.inclusionRows(t), 1)
				require.Equal(t, 1, summary.calls)
				require.Equal(t, 1, saved.EpisodesMatched)
				require.NotNil(t, saved.EndTime)
			} else {
				require.Empty(t, reports)
				require.Empty(t, f.inclusionRows(t))
				require.Zero(t, saved.EpisodesMatched)
				if stage == "already cancelled" || stage == "context cancelled" || stage == "claim rejected" {
					require.Zero(t, summary.calls)
				}
			}
		})
	}
}

func TestInterruptedReportLeavesConflictsForReview(t *testing.T) {
	for _, stage := range []string{"missing inclusion", "count mismatch", "different owner", "truncated body", "same count different episode"} {
		t.Run(stage, func(t *testing.T) {
			f := newLateArrivalFixture(t)
			pool, err := f.db.DB()
			require.NoError(t, err)
			defer pool.Close()
			pool.SetMaxOpenConns(1)
			f.createEpisode(t, "old", "中断前的节目", lateArrivalBase.Add(-time.Hour), lateArrivalBase.Add(-time.Minute))
			job := f.createOfficialRound(t, "cron", lateArrivalBase)
			require.NoError(t, f.db.Model(&job).Update("status", models.JobStatusFinalizing).Error)
			report := f.generate(t, &job)
			require.Equal(t, 1, report.MatchedCount)
			switch stage {
			case "missing inclusion":
				require.NoError(t, f.db.Where("report_id=?", report.ID).Delete(&models.ReportEpisodeInclusion{}).Error)
			case "count mismatch":
				require.NoError(t, f.db.Model(report).Update("matched_count", 2).Error)
			case "different owner":
				require.NoError(t, f.db.Model(&models.ReportEpisodeInclusion{}).Where("report_id=?", report.ID).Update("job_id", job.ID+1).Error)
			case "same count different episode":
				require.NoError(t, f.db.Model(&models.ReportEpisodeInclusion{}).Where("report_id=?", report.ID).Update("episode_id", 12345).Error)
			case "truncated body":
				require.NoError(t, f.db.Model(report).Update("content", "片段").Error)
			}
			before := f.inclusionRows(t)
			n, _, err := SettleInterruptedJobs(f.db)
			require.NoError(t, err)
			require.Equal(t, 1, n)
			require.NoError(t, f.db.First(&job, job.ID).Error)
			require.Equal(t, models.JobStatusCancelled, job.Status)
			require.Equal(t, before, f.inclusionRows(t))
			var saved models.Report
			require.NoError(t, f.db.First(&saved, report.ID).Error)
			require.Equal(t, report.Content, saved.Content)
		})
	}
}

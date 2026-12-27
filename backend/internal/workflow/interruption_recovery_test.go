package workflow

import (
	"context"

	"github.com/stretchr/testify/require"
	"magicpodcast/internal/feed"
	"magicpodcast/internal/models"

	"testing"
	"time"
)

func TestCommittedReportRestart(t *testing.T) {
	f := newLateArrivalFixture(t)
	sq, e := f.db.DB()
	require.NoError(t, e)
	defer sq.Close()
	sq.SetMaxOpenConns(1)
	f.createEpisode(t, "must-appear", "Must appear", lateArrivalBase.Add(-time.Hour), lateArrivalBase.Add(-30*time.Minute))
	first := f.createOfficialRound(t, "cron", lateArrivalBase)
	require.NoError(t, f.db.Model(&first).Update("status", models.JobStatusFinalizing).Error)
	initial := f.generate(t, &first)
	require.Equal(t, 1, initial.MatchedCount)
	settled, _, err := SettleInterruptedJobs(f.db)
	require.NoError(t, err)
	require.Equal(t, 1, settled)
	var cancelled models.Job
	require.NoError(t, f.db.First(&cancelled, first.ID).Error)
	second := f.createOfficialRound(t, "cron-catchup", lateArrivalBase)
	catchup := f.generate(t, &second)
	third := f.createOfficialRound(t, "cron", lateArrivalBase.Add(24*time.Hour))
	subsequent := f.generate(t, &third)
	t.Logf("initial=%d status=%s catchup=%d next-day=%d inclusion rows=%d", initial.MatchedCount, cancelled.Status, catchup.MatchedCount, subsequent.MatchedCount, len(f.inclusionRows(t)))
	require.Equal(t, models.JobStatusCompleted, cancelled.Status)
	require.Equal(t, 1, cancelled.EpisodesMatched)
	require.Equal(t, 1, cancelled.EpisodesMatched+catchup.MatchedCount+subsequent.MatchedCount)
	require.Len(t, f.inclusionRows(t), 1)
	settled, _, err = SettleInterruptedJobs(f.db)
	require.NoError(t, err)
	require.Zero(t, settled)
}
func TestHistoryLockOverlap(t *testing.T) {
	f := newLateArrivalFixture(t)
	sq, e := f.db.DB()
	require.NoError(t, e)
	defer sq.Close()
	sq.SetMaxOpenConns(1)
	require.NoError(t, f.db.AutoMigrate(&models.EpisodeExternalRef{}, &models.PodcastHistorySyncTask{}, &models.SyncConfig{}, &models.JobFeedAttempt{}, &models.FeedGap{}))
	executor := newBatchExecutor(t, f.db, feed.NewCoordinator(feed.CoordinatorConfig{}))
	lease, err := executor.syncSvc.AcquirePodcastEpisodeSync(t.Context(), f.podcast.ID)
	require.NoError(t, err)
	defer lease()
	first, err := ClaimActiveJob(f.db, f.workflow.ID, "cron")
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	executions := executor.executeSync(ctx, &f.workflow, first, []models.Podcast{f.podcast})
	require.Len(t, executions, 1)
	executor.finalizeJob(t.Context(), first, executions, nil)
	var stored models.JobExecution
	require.NoError(t, f.db.Where("job_id=?", first.ID).First(&stored).Error)
	var gaps int64
	require.NoError(t, f.db.Model(&models.FeedGap{}).Count(&gaps).Error)
	failed, err := FailedPodcastIDsFromJob(f.db, first.ID)
	require.NoError(t, err)
	t.Logf("job=%s memory=%s db=%s retryable podcast IDs=%v gap count=%d", first.Status, executions[0].Status, stored.Status, failed, gaps)
	require.Equal(t, models.JobStatusFailed, first.Status)
	require.Equal(t, models.ExecutionStatusFailed, executions[0].Status)
	require.Equal(t, models.ExecutionStatusFailed, stored.Status)
	require.Equal(t, []uint{f.podcast.ID}, failed)
	require.Equal(t, int64(1), gaps)
	require.Equal(t, string(feed.ErrorCategoryUnattempted), stored.FeedErrorCategory)
}

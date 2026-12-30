package workflow

import (
	"github.com/stretchr/testify/require"
	"magicpodcast/internal/feed"
	"magicpodcast/internal/models"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWorkflowHistoryPreservesPartialStoreAndRetry(t *testing.T) {
	db := setupBatchTestDB(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveRobotsNotFoundWorkflow(w, r) {
			return
		}
		w.Header().Set("Content-Type", "application/rss+xml")
		item := "<item><title>第二集</title><guid>store-2</guid><pubDate>Wed, 15 Jul 2026 08:00:00 GMT</pubDate></item>"
		_, _ = w.Write([]byte(strings.Replace(batchRSS("健康", "store-1"), "</channel>", item+"</channel>", 1)))
	}))
	t.Cleanup(server.Close)
	podcast := models.Podcast{XYZID: "partial-commit", Title: "健康", FeedURL: server.URL}
	require.NoError(t, db.Create(&podcast).Error)
	wf := models.Workflow{Name: "健康每周精选", ScopeType: models.ScopeTypeSpecificPodcasts, ScopeConfig: models.ScopeConfig{PodcastIDs: []int{int(podcast.ID)}}}
	require.NoError(t, db.Create(&wf).Error)
	job := models.Job{WorkflowID: wf.ID, Status: models.JobStatusRunning, TriggeredBy: "manual"}
	require.NoError(t, db.Create(&job).Error)
	require.NoError(t, db.Exec("CREATE TRIGGER reject_one BEFORE INSERT ON episodes WHEN NEW.guid='store-2' BEGIN SELECT RAISE(ABORT,'rejected episode'); END").Error)
	executor := newBatchExecutor(t, db, feed.NewCoordinator(feed.CoordinatorConfig{}))
	first := executor.syncPodcast(t.Context(), &wf, job.ID, podcast)
	var stored models.JobExecution
	require.NoError(t, db.First(&stored, first.ID).Error)
	require.Equal(t, models.ExecutionStatusFailed, stored.Status)
	require.Equal(t, "none", stored.FeedErrorCategory)
	require.Contains(t, stored.ErrorMessage, "保存未完成")
	require.Equal(t, 1, stored.EpisodesCreated)
	require.Zero(t, stored.EpisodesMatched)
	require.NoError(t, db.First(&podcast, podcast.ID).Error)
	require.Equal(t, 1, podcast.EpisodeCount)
	require.Nil(t, podcast.LastEpisodeSyncAt)
	require.NoError(t, db.Exec("DROP TRIGGER reject_one").Error)
	next := models.Job{WorkflowID: wf.ID, Status: models.JobStatusRunning, TriggeredBy: "manual"}
	require.NoError(t, db.Create(&next).Error)
	execution := executor.syncPodcast(t.Context(), &wf, next.ID, podcast)
	var repaired models.JobExecution
	require.NoError(t, db.First(&repaired, execution.ID).Error)
	require.Equal(t, models.ExecutionStatusSuccess, repaired.Status)
	require.Empty(t, repaired.ErrorMessage)
	require.Equal(t, 1, repaired.EpisodesCreated)
	require.Equal(t, 2, repaired.EpisodesMatched)
	require.NoError(t, db.First(&podcast, podcast.ID).Error)
	require.Equal(t, 2, podcast.EpisodeCount)
	require.NoError(t, db.First(&stored, first.ID).Error)
	require.Equal(t, models.ExecutionStatusFailed, stored.Status)
}

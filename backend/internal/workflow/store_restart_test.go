package workflow

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"magicpodcast/internal/feed"
	"magicpodcast/internal/models"
	"magicpodcast/internal/testdb"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// Stop the writer between two inserts so no cancellation cleanup can run.
// Only the parent owns the feed server and the temporary database directory.
func TestWorkflowCrashAfterCommittedEpisode(t *testing.T) {
	const childDB = "WORKFLOW_RESTART_TEST_DB"
	path := os.Getenv(childDB)
	if path == "" {
		path = filepath.Join(t.TempDir(), "restart.sqlite")
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if serveRobotsNotFoundWorkflow(w, r) {
				return
			}
			w.Header().Set("Content-Type", "application/rss+xml")
			item := "<item><title>第二集</title><guid>store-2</guid><pubDate>Wed, 15 Jul 2026 08:00:00 GMT</pubDate></item>"
			_, _ = w.Write([]byte(strings.Replace(batchRSS("健康", "store-1"), "</channel>", item+"</channel>", 1)))
		}))
		t.Cleanup(server.Close)

		child := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestWorkflowCrashAfterCommittedEpisode$")
		child.Env = append(os.Environ(), childDB+"="+path, "WORKFLOW_RESTART_TEST_FEED="+server.URL)
		output, err := child.CombinedOutput()
		var exit *exec.ExitError
		require.ErrorAs(t, err, &exit, "%s", output)
		require.Equal(t, 74, exit.ExitCode(), "%s", output)
	}
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	if os.Getenv(childDB) != "" {
		require.NoError(t, db.AutoMigrate(&models.Podcast{}, &models.Episode{}, &models.Workflow{}, &models.Job{}, &models.JobExecution{}))
		testdb.AddEpisodeChanges(t, db)
		podcast := models.Podcast{XYZID: "partial-commit", Title: "健康", FeedURL: os.Getenv("WORKFLOW_RESTART_TEST_FEED")}
		require.NoError(t, db.Create(&podcast).Error)
		wf := models.Workflow{Name: "健康每周精选", ScopeType: models.ScopeTypeSpecificPodcasts, ScopeConfig: models.ScopeConfig{PodcastIDs: []int{int(podcast.ID)}}}
		require.NoError(t, db.Create(&wf).Error)
		job := models.Job{WorkflowID: wf.ID, Status: models.JobStatusRunning, TriggeredBy: "manual"}
		require.NoError(t, db.Create(&job).Error)

		require.NoError(t, db.Callback().Create().Before("gorm:create").Register("test:interrupt_second", func(tx *gorm.DB) {
			if ep, ok := tx.Statement.Dest.(*models.Episode); ok && ep.GUID == "store-2" {
				os.Exit(74)
			}
		}))
		executor := newBatchExecutor(t, db, feed.NewCoordinator(feed.CoordinatorConfig{}))
		executor.syncPodcast(t.Context(), &wf, job.ID, podcast)
		t.Fatal("expected interruption before the second insert")
	}
	jobs, executions, err := SettleInterruptedJobs(db)
	require.NoError(t, err)
	require.Equal(t, 1, jobs)
	require.Equal(t, 1, executions)
	var interrupted models.JobExecution
	require.NoError(t, db.First(&interrupted).Error)
	require.Equal(t, models.ExecutionStatusFailed, interrupted.Status)
	require.Equal(t, 1, interrupted.EpisodesCreated)
	require.Equal(t, 1, interrupted.EpisodesFound)
	require.Zero(t, interrupted.EpisodesMatched)
	var podcast models.Podcast
	require.NoError(t, db.First(&podcast).Error)
	require.Equal(t, 1, podcast.EpisodeCount)
	require.False(t, podcast.NewestEpisodeDate.IsZero())
	require.Nil(t, podcast.LastEpisodeSyncAt)
	var wf models.Workflow
	require.NoError(t, db.First(&wf).Error)
	executor := newBatchExecutor(t, db, feed.NewCoordinator(feed.CoordinatorConfig{}))
	for _, created := range []int{1, 0} {
		next := models.Job{WorkflowID: wf.ID, Status: models.JobStatusRunning, TriggeredBy: "manual"}
		require.NoError(t, db.Create(&next).Error)
		execution := executor.syncPodcast(t.Context(), &wf, next.ID, podcast)
		require.Equal(t, models.ExecutionStatusSuccess, execution.Status)
		require.Equal(t, created, execution.EpisodesCreated)
		require.NoError(t, db.First(&podcast, podcast.ID).Error)
		require.Equal(t, 2, podcast.EpisodeCount)
		// Workflow windows keep the primary subscription cursor independent.
		require.Nil(t, podcast.LastEpisodeSyncAt)
		var ids []string
		require.NoError(t, db.Model(&models.Episode{}).Where("podcast_id=?", podcast.ID).Order("guid").Pluck("guid", &ids).Error)
		require.Equal(t, []string{"store-1", "store-2"}, ids)
	}
}

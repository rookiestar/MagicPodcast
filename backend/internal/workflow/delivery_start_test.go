package workflow

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"magicpodcast/internal/feed"
	"magicpodcast/internal/models"
)

func TestFirstIncrementalFailureThenSharedFeed(t *testing.T) {
	at := time.Now().UTC().Truncate(time.Second)
	body := `<?xml version="1.0" encoding="UTF-8"?><rss version="2.0" xmlns:itunes="http://www.itunes.com/dtds/podcast-1.0.dtd"><channel><title>Test Show</title><link>https://example.com</link><description>audit</description>`
	for i, title := range []string{"技术", "广告", "音乐"} {
		body += fmt.Sprintf("<item><guid>guid-%d</guid><title>%s</title><pubDate>%s</pubDate><itunes:duration>%d</itunes:duration><enclosure url=\"https://audio.example.org/%d.mp3\" length=\"100000\" type=\"audio/mpeg\"/></item>", i, title, at.Add(-time.Duration(i+1)*time.Hour).Format(http.TimeFormat), 3600/(1+i), i)
	}
	body += "</channel></rss>"
	var broken atomic.Bool
	f := newLateArrivalFixture(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if broken.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}

		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = w.Write([]byte(body))
	}))
	defer server.Close()
	db := f.db
	sq, e := db.DB()
	require.NoError(t, e)
	defer sq.Close()
	sq.SetMaxOpenConns(1)
	require.NoError(t, db.AutoMigrate(&models.EpisodeExternalRef{}, &models.PodcastHistorySyncTask{}, &models.SyncConfig{}, &models.JobFeedAttempt{}, &models.FeedGap{}))
	require.NoError(t, db.Model(&f.podcast).Updates(map[string]any{"feed_url": server.URL + "/feed.xml"}).Error)
	f.workflow.RulesConfig = models.RulesConfig{TimeRange: -1, TimeRangeMode: "since_last_update"}
	require.NoError(t, db.Save(&f.workflow).Error)
	executor := newBatchExecutor(t, db, feed.NewCoordinator(feed.CoordinatorConfig{DomainPolicies: map[string]feed.DomainPolicy{feed.TargetDomain(server.URL): {MaxConcurrency: 1}}}))
	executor.UseInstantBatchClock()

	ctx := t.Context()
	other := f.workflow
	other.ID = 0
	other.Name = "B shared feed"
	require.NoError(t, db.Create(&other).Error)
	run := func(wf *models.Workflow, pass string, created, matched int) models.Report {
		var loaded models.Workflow
		require.NoError(t, db.First(&loaded, wf.ID).Error)
		job, err := executor.Execute(ctx, &loaded, "cron")
		require.NoError(t, err)
		var report models.Report
		require.NoError(t, db.Where("job_id=?", job.ID).First(&report).Error)
		t.Logf("%s status=%s created=%d matched=%d", pass, job.Status, job.EpisodesCreated, report.MatchedCount)
		require.Equal(t, created, job.EpisodesCreated)
		require.Equal(t, matched, report.MatchedCount)
		return report
	}
	broken.Store(true)
	failed, err := executor.Execute(ctx, &other, "cron")
	require.NoError(t, err)
	require.Equal(t, models.JobStatusFailed, failed.Status)
	var attempt models.JobExecution
	require.NoError(t, db.Where("job_id=?", failed.ID).First(&attempt).Error)
	require.Equal(t, windowLogPrefix+time.Time{}.Format(time.RFC3339Nano), attempt.LogInfo)
	broken.Store(false)
	run(&f.workflow, "A_success", 3, 3)
	require.NoError(t, db.Model(&f.podcast).Update("last_episode_sync_at", at.Add(-15*time.Second)).Error)
	run(&other, "B_retry_first", 0, 3)
	run(&other, "B_same_again", 0, 0)
}

func TestPendingIncrementalBoundaries(t *testing.T) {
	f := newLateArrivalFixture(t)
	base := lateArrivalBase.In(time.FixedZone("east", 8*3600)).Add(123 * time.Millisecond)
	mark := func(trigger string, code models.JobStatus, from time.Time) models.Job {
		t.Helper()
		job := f.createOfficialRound(t, trigger, lateArrivalBase)
		require.NoError(t, f.db.Model(&job).Update("status", code).Error)
		require.NoError(t, f.db.Model(&models.JobExecution{}).Where("job_id=? AND podcast_id=?", job.ID, f.podcast.ID).
			Updates(map[string]any{"status": models.ExecutionStatusFailed, "log_info": windowLogPrefix + from.Format(time.RFC3339Nano)}).Error)
		return job
	}
	mark("manual", models.JobStatusFailed, base.Add(-time.Hour))
	// A completed execution whose report has been removed cannot prove a pending failure.
	archived := mark("cron", models.JobStatusCompleted, base.Add(-2*time.Hour))
	require.NoError(t, f.db.Model(&models.JobExecution{}).Where("job_id=?", archived.ID).Update("status", models.ExecutionStatusSuccess).Error)
	first := mark("cron", models.JobStatusPartial, base)
	mark("cron-catchup", models.JobStatusCancelled, base.Add(time.Minute))
	next := f.createOfficialRound(t, "compensation", lateArrivalBase.Add(time.Hour))
	advanced := base.Add(30 * time.Minute)
	start, err := deliveryStart(f.db, &next, f.podcast.ID, &advanced, "")
	require.NoError(t, err)
	require.NotNil(t, start)
	require.Equal(t, base.UTC(), start.UTC())
	other, err := deliveryStart(f.db, &next, f.podcast.ID+1, &advanced, "")
	require.NoError(t, err)
	require.Equal(t, &advanced, other)
	// A retry of this same job must honor its own durable snapshot.
	frozen, err := deliveryStart(f.db, &next, f.podcast.ID, &advanced, windowLogPrefix+advanced.Format(time.RFC3339Nano))
	require.NoError(t, err)
	require.NotNil(t, frozen)
	require.Equal(t, advanced.UTC(), frozen.UTC())
	// Never advance past a damaged saved bound.
	require.NoError(t, f.db.Model(&models.JobExecution{}).Where("job_id=?", first.ID).Update("log_info", windowLogPrefix+"invalid").Error)
	_, err = deliveryStart(f.db, &next, f.podcast.ID, &advanced, "")
	require.Error(t, err)
}

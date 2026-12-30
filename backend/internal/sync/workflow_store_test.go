package sync

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"magicpodcast/internal/feed"
	"magicpodcast/internal/models"
	"magicpodcast/internal/xyzvideo"

	"github.com/stretchr/testify/require"
)

type delayedPlayback struct {
	started chan struct{}
	release chan struct{}
	failed  bool
}

func (d delayedPlayback) Get(ctx context.Context, _ string) (int, []byte, error) {
	close(d.started)
	select {
	case <-d.release:
		if d.failed {
			return 0, nil, errors.New("video service unavailable")
		}
		return http.StatusNotFound, []byte("Video playback not found"), nil
	case <-ctx.Done():
		return 0, nil, ctx.Err()
	}
}

func TestWorkflowStoresBeforeVideoProbeCompletes(t *testing.T) {
	t.Run("failed", func(t *testing.T) { checkVideoAfterStore(t, true) })
	t.Run("delayed", func(t *testing.T) { checkVideoAfterStore(t, false) })
}

func checkVideoAfterStore(t *testing.T, failed bool) {
	body := strings.Replace(cursorFeedXML(1), "<item>", "<item><link>https://www.xiaoyuzhoufm.com/episode/6a734c29ab3a91c24a1067fa</link>", 1)
	server := newCursorFeedServer(t, body)
	db := setupTestDB(t)
	s, err := NewService(db, "")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.Close()) })
	podcast := &models.Podcast{XYZID: "video-workflow", Title: "健康", FeedURL: server.URL}
	require.NoError(t, db.Create(podcast).Error)
	probe := delayedPlayback{started: make(chan struct{}), release: make(chan struct{}, 1), failed: failed}
	defer close(probe.release)
	s.videoProber = xyzvideo.NewProber(xyzvideo.ProberConfig{Getter: probe})
	cfg := fullSyncConfig()
	cfg.WorkflowJobID = 1276
	done := make(chan error, 1)
	go func() {
		_, err := s.SyncPodcastEpisodesWithContext(t.Context(), podcast.ID, &recordingReporter{}, cfg)
		done <- err
	}()
	select {
	case <-probe.started:
	case <-time.After(3 * time.Second):
		t.Fatal("video probe never started")
	}
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(time.Second):
		t.Fatal("blocked video probe delayed episode delivery")
	}
	require.NoError(t, db.First(podcast, podcast.ID).Error)
	require.Equal(t, 1, podcast.EpisodeCount)
	var ep models.Episode
	require.NoError(t, db.First(&ep).Error)
	require.Equal(t, models.VideoAvailabilityUnknown, models.NormalizeVideoAvailability(ep.VideoAvailability))
	probe.release <- struct{}{}
	if failed {
		s.alternativePrewarmWG.Wait()
		require.NoError(t, db.First(&ep, ep.ID).Error)
		require.Equal(t, models.VideoAvailabilityUnknown, models.NormalizeVideoAvailability(ep.VideoAvailability))
		retry := delayedPlayback{started: make(chan struct{}), release: make(chan struct{})}
		close(retry.release)
		s.videoProber = xyzvideo.NewProber(xyzvideo.ProberConfig{Getter: retry})
		again, err := s.SyncPodcastEpisodesWithContext(t.Context(), podcast.ID, &recordingReporter{}, cfg)
		require.NoError(t, err)
		require.Zero(t, again.Created)
	}
	require.Eventually(t, func() bool {
		var stored models.Episode
		return db.First(&stored, ep.ID).Error == nil && stored.VideoAvailability == models.VideoAvailabilityUnavailable
	}, time.Second, 10*time.Millisecond)
}

type afterFirstWindow struct {
	recordingReporter
	after func()
}

func (r *afterFirstWindow) ReportProgress(current, total int, _ string) {
	if current == 1 && total == 2 {
		r.after()
	}
}

func TestWorkflowCancellationPreservesCommittedSummary(t *testing.T) {
	server := newCursorFeedServer(t, cursorFeedXML(2))
	db := setupTestDB(t)
	s, err := NewService(db, "")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.Close()) })
	podcast := &models.Podcast{XYZID: "partial-store", Title: "健康", FeedURL: server.URL}
	require.NoError(t, db.Create(podcast).Error)
	cfg := fullSyncConfig()
	cfg.WorkflowJobID = 1276
	cfg.MaxEpisodesPerPodcast = 1
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	reporter := &afterFirstWindow{after: cancel}
	result, err := s.SyncPodcastEpisodesWithContext(ctx, podcast.ID, reporter, cfg)
	require.ErrorIs(t, err, context.Canceled)
	require.True(t, result.Incomplete)
	require.Equal(t, 1, result.Created)
	require.NoError(t, db.First(podcast, podcast.ID).Error)
	require.Equal(t, 1, podcast.EpisodeCount)
	require.Nil(t, podcast.LastEpisodeSyncAt)
	restarted, err := NewService(db, "")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, restarted.Close()) })
	retry, err := restarted.SyncPodcastEpisodesWithContext(t.Context(), podcast.ID, &recordingReporter{}, cfg)
	require.NoError(t, err)
	require.False(t, retry.Incomplete)
	require.Equal(t, 1, retry.Created)
	require.NoError(t, db.First(podcast, podcast.ID).Error)
	require.Equal(t, 2, podcast.EpisodeCount)
	require.NotNil(t, podcast.LastEpisodeSyncAt)
}

// Expire the active request timer deterministically during storage, while the
// batch is still live. This models both Health feeds without a 45s sleep.
func TestWorkflowStorageSurvivesFetchExpiry(t *testing.T) {
	db := setupTestDB(t)
	s, err := NewService(db, "")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.Close()) })
	cfg := fullSyncConfig()
	cfg.WorkflowJobID = 1276
	cfg.MaxEpisodesPerPodcast = 1
	for _, title := range []string{"大食话", "about热水频道"} {
		server := newCursorFeedServer(t, strings.ReplaceAll(cursorFeedXML(2), "cursor-ep-", title+"-"))
		p := &models.Podcast{XYZID: title, Title: title, FeedURL: server.URL}
		require.NoError(t, db.Create(p).Error)
		fetch, stop := feed.WithActiveBudget(t.Context(), time.Second, nil)
		reporter := &afterFirstWindow{after: func() { <-fetch.Done() }}
		result, err := s.SyncWorkflowEpisodes(t.Context(), fetch, p.ID, reporter, cfg)
		stop()
		require.ErrorIs(t, context.Cause(fetch), context.DeadlineExceeded)
		require.NoError(t, err)
		require.Equal(t, 2, result.Created)
		require.NotNil(t, result.StoreMs)
		require.False(t, result.Incomplete)
		require.NoError(t, db.First(p, p.ID).Error)
		require.Equal(t, 2, p.EpisodeCount)
	}
}

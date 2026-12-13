package handlers_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"magicpodcast/internal/contentsearch"
	"magicpodcast/internal/feed"
	"magicpodcast/internal/models"
	"magicpodcast/internal/personidentity"
	"magicpodcast/internal/processing"
	podcastsync "magicpodcast/internal/sync"
)

// Replay already captured RSS bodies and the local transcript publication step.
// The test owns the writable clone. Readers can optionally share that clone.
func TestPersonaBackgroundReplay(t *testing.T) {
	root := os.Getenv("PERSONA_FROZEN_DIR")
	output := os.Getenv("PERSONA_BACKGROUND_EVENTS")
	if root == "" || output == "" {
		t.Skip("requires private feed snapshots, transcript artifacts and a new event log")
	}
	duration, err := time.ParseDuration(os.Getenv("PERSONA_BACKGROUND_DURATION"))
	require.NoError(t, err)
	require.Positive(t, duration)
	dbPath := clonePersonaInput(t, filepath.Join(root, "replay.sqlite"))
	readerDirFile := os.Getenv("PERSONA_BACKGROUND_READER_DIR_FILE")
	if readerDirFile != "" {
		// All SQLite connections use the same pathname and therefore the same WAL.
		sharedRoot := filepath.Dir(dbPath)
		sharedDB := filepath.Join(sharedRoot, "replay.sqlite")
		require.NoError(t, os.Rename(dbPath, sharedDB))
		dbPath = sharedDB
		artifacts, err := filepath.Abs(filepath.Join(root, "artifacts"))
		require.NoError(t, err)
		require.NoError(t, os.Symlink(artifacts, filepath.Join(sharedRoot, "artifacts")))
	}
	uri := url.URL{Scheme: "file", Path: dbPath, RawQuery: "mode=rw&_foreign_keys=on&_busy_timeout=5000&_journal_mode=WAL"}
	db, err := gorm.Open(sqlite.Open(uri.String()), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	defer sqlDB.Close()
	sqlDB.SetMaxOpenConns(2)

	var feeds []struct {
		ID   uint
		Body []byte
	}
	require.NoError(t, db.Raw("SELECT p.id,f.raw_content AS body FROM feed_snapshots f JOIN podcasts p ON p.feed_url=f.feed_url WHERE p.deleted_at IS NULL AND length(f.raw_content)>0 ORDER BY p.id LIMIT 30").Scan(&feeds).Error)
	require.NotEmpty(t, feeds)
	fixtures := make(map[string][]byte)
	for _, f := range feeds {
		fixtures[fmt.Sprintf("/feed/%d", f.ID)] = f.Body
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := fixtures[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = w.Write(body)
	}))
	defer server.Close()
	for _, f := range feeds {
		require.NoError(t, db.Model(&models.Podcast{}).Where("id=?", f.ID).UpdateColumn("feed_url", fmt.Sprintf("%s/feed/%d", server.URL, f.ID)).Error)
	}
	syncer, err := podcastsync.NewServiceWithFeedCoordinator(db, "", feed.NewCoordinator(feed.CoordinatorConfig{}))
	require.NoError(t, err)
	store, err := processing.NewDiskArtifactStore(filepath.Join(root, "artifacts"))
	require.NoError(t, err)
	search, err := contentsearch.NewService(db)
	require.NoError(t, err)
	people, err := personidentity.NewService(db, nil, search)
	require.NoError(t, err)
	people.WithArtifactReader(store)
	var artifacts []models.EpisodeArtifactSet
	require.NoError(t, db.Where("is_current=1 AND transcript_timeline_sha256<>''").Order("id").Find(&artifacts).Error)
	require.NotEmpty(t, artifacts)
	out, err := os.OpenFile(output, os.O_EXCL|os.O_CREATE|os.O_WRONLY, 0600)
	require.NoError(t, err)
	defer out.Close()
	enc := json.NewEncoder(out)
	if readerDirFile != "" {
		marker, err := os.OpenFile(readerDirFile, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		require.NoError(t, err)
		_, err = marker.WriteString(filepath.Dir(dbPath))
		require.NoError(t, err)
		require.NoError(t, marker.Close())
	}
	var mu sync.Mutex
	record := func(kind string, from time.Time, count int, problem error) {
		mu.Lock()
		defer mu.Unlock()
		entry := map[string]any{"kind": kind, "started": from.UTC(), "ended": time.Now().UTC(), "items": count, "ok": problem == nil}
		if problem != nil {
			entry["error"] = problem.Error()
		}
		if err := enc.Encode(entry); err != nil {
			t.Error(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), duration)
	defer cancel()
	transcriptStart := os.Getenv("PERSONA_TRANSCRIPT_START_MARKER")
	firstTick := time.Now().Add(50 * time.Millisecond)
	var wg sync.WaitGroup
	for _, kind := range []string{"feed", "transcript"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			interval := 500 * time.Millisecond
			if kind == "transcript" {
				interval = 5 * time.Second
			}
			next := firstTick
			for i := 0; ctx.Err() == nil; i++ {
				select {
				case <-ctx.Done():
					return
				case <-time.After(time.Until(next)):
				}
				next = next.Add(interval)
				started := time.Now()
				var workErr error
				count := 0
				if kind == "feed" {
					f := feeds[i%len(feeds)]
					_, workErr = syncer.SyncPodcastEpisodesWithContext(ctx, f.ID, podcastsync.NewSilentProgressReporter(nil), podcastsync.DefaultEpisodeSyncConfig)
					count = len(f.Body)
				} else {
					a := artifacts[i%len(artifacts)]
					if transcriptStart != "" {
						if err := os.WriteFile(transcriptStart, []byte(next.UTC().Format(time.RFC3339Nano)), 0600); err != nil {
							t.Errorf("record transcript start: %v", err)
							cancel()
							return
						}
					}
					var content processing.ArtifactContent
					content, workErr = store.ReadText(ctx, a, "transcript")
					if workErr == nil {
						count = len(content.Segments)
						workErr = people.IndexPublishedTranscript(ctx, a.EpisodeID, fmt.Sprintf("artifact-%d", a.ID), "", content.Segments)
					}
				}
				record(kind, started, count, workErr)
				if workErr != nil && ctx.Err() == nil {
					t.Errorf("%s replay: %v", kind, workErr)
					cancel()
					return
				}
				for !next.After(time.Now()) {
					next = next.Add(interval)
				}
			}
		}()
	}
	wg.Wait()
}

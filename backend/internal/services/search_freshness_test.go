package services

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"magicpodcast/internal/database"
	"magicpodcast/internal/models"
	"magicpodcast/internal/testdb"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestSearchRejectsChangedSnapshotBeforeExpiry(t *testing.T) {
	for _, damage := range []string{"missing", "outdated", "postings"} {
		t.Run(damage, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "inner-fault.sqlite")
			writer, err := gorm.Open(sqlite.Open(p), &gorm.Config{})
			require.NoError(t, err)
			pool, err := writer.DB()
			require.NoError(t, err)
			defer pool.Close()
			require.NoError(t, writer.AutoMigrate(&models.Podcast{}, &models.Episode{}))
			require.NoError(t, writer.Exec("INSERT INTO podcasts(id,title,feed_url)VALUES(1,'healthy','test')").Error)
			ddl, err := os.ReadFile("../../scripts/migrations/add_search_fts.sql")
			require.NoError(t, err)
			require.NoError(t, writer.Exec(string(ddl)).Error)
			reader, err := database.OpenSearchReader(p)
			require.NoError(t, err)
			readPool, err := reader.DB()
			require.NoError(t, err)
			defer readPool.Close()
			for i, title := range []string{"needle one", "needle two", "needle three"} {
				require.NoError(t, writer.Exec("INSERT INTO episodes(id,podcast_id,title,guid,show_notes) VALUES(?,1,?,?,?)", i+1, title, fmt.Sprint(i), "reference").Error)
			}
			svc := NewSearchServiceWithDB(reader, defaultSearchConfig())
			require.Eventually(t, func() bool {
				return svc.canUseFTS(episodeSearchFTSTable, "needle") && svc.canUseFTS(podcastSearchFTSTable, "healthy")
			}, time.Second, 5*time.Millisecond)
			ids := func(word string, page, size, total int) []uint {
				t.Helper()
				got, err := svc.Search(SearchRequest{Query: word, Type: "episodes", Page: page, PageSize: size, EpisodePage: page, EpisodePageSize: size})
				require.NoError(t, err)
				require.Equal(t, total, got.Pagination.Episodes.Total)
				var result []uint
				for _, episode := range got.Episodes {
					result = append(result, episode.ID)
				}
				return result
			}
			all := ids("needle", 1, 3, 3)
			require.Len(t, all, 3)
			// No intervening commit: repeated searches must reuse the completed check.
			health := svc.indexes[episodeSearchFTSTable]
			checked := func() time.Time {
				health.mu.RLock()
				defer health.mu.RUnlock()
				return health.checked
			}
			initial := checked()
			require.Equal(t, all, ids("needle", 1, 3, 3))
			require.Equal(t, initial, checked())
			require.True(t, svc.canUseFTS(episodeSearchFTSTable, "needle"))
			sqlDamage := map[string]string{
				"missing":  "DELETE FROM episode_search_fts WHERE rowid=2",
				"outdated": "UPDATE episode_search_fts SET title='phantom' WHERE rowid=2",
				"postings": "DELETE FROM episode_search_fts_segdir WHERE level=0 AND idx=1",
			}
			require.NoError(t, writer.Exec(sqlDamage[damage]).Error)
			require.Error(t, auditIndex(reader, episodeSearchFTSTable))
			require.Empty(t, ids("phantom", 1, 10, 0))
			require.Equal(t, all, append(ids("needle", 1, 2, 3), ids("needle", 2, 2, 3)...))
			require.Eventually(t, func() bool {
				h := svc.indexes[episodeSearchFTSTable]
				h.mu.RLock()
				defer h.mu.RUnlock()
				return !h.running && h.reason != ""
			}, 2*time.Second, 5*time.Millisecond)
			require.True(t, svc.canUseFTS(podcastSearchFTSTable, "healthy"))
			require.False(t, svc.canUseFTS(episodeSearchFTSTable, "needle"))
			require.True(t, checked().After(initial))
			// An ordinary update reindexes this episode. Verify recovery without
			// changing the clock, restarting the reader or patching its health.
			if damage == "postings" {
				require.NoError(t, writer.Exec("INSERT INTO episode_search_fts(episode_search_fts) VALUES('rebuild')").Error)
			}
			require.NoError(t, writer.Exec("UPDATE episodes SET title='corrected title' WHERE id=2").Error)
			var group sync.WaitGroup
			for range 6 {
				group.Add(1)
				go func() {
					defer group.Done()
					answer, e := svc.Search(SearchRequest{Type: "episodes", Query: "corrected", Page: 1, PageSize: 10, EpisodePage: 1, EpisodePageSize: 10})
					if e != nil || len(answer.Episodes) != 1 || answer.Episodes[0].ID != 2 {
						t.Errorf("incorrect concurrent response: %v", e)
					}
				}()
			}
			group.Wait()
			require.Len(t, ids("needle", 1, 10, 2), 2)
			require.Eventually(t, func() bool { return svc.canUseFTS(episodeSearchFTSTable, "needle") }, 2*time.Second, 5*time.Millisecond)
			readPool.SetMaxIdleConns(0)
			require.NoError(t, writer.Exec("DELETE FROM episode_search_fts WHERE rowid=2").Error)
			readPool.SetMaxIdleConns(1)
			require.Equal(t, []uint{2}, ids("corrected", 1, 10, 1))
		})
	}
}

func TestSearchInvalidatesOnLocalCommit(t *testing.T) {
	db := testdb.Open(t)
	require.NoError(t, db.AutoMigrate(&models.Podcast{}, &models.Episode{}))
	ddl, err := os.ReadFile("../../scripts/migrations/add_search_fts.sql")
	require.NoError(t, err)
	require.NoError(t, db.Exec(string(ddl)).Error)
	require.NoError(t, db.Exec("INSERT INTO podcasts(id,title,feed_url) VALUES (1,'original name','fixture')").Error)
	svc := NewSearchServiceWithDB(db, defaultSearchConfig())
	require.Eventually(t, func() bool {
		return svc.canUseFTS(podcastSearchFTSTable, "original") && svc.canUseFTS(episodeSearchFTSTable, "original")
	}, time.Second, 5*time.Millisecond)
	require.NoError(t, db.Exec("DELETE FROM podcast_search_fts WHERE rowid=1").Error)
	got, err := svc.Search(SearchRequest{Type: "podcasts", Query: "original", Page: 1, PageSize: 10, EpisodePage: 1, EpisodePageSize: 10})
	require.NoError(t, err)
	require.Len(t, got.Podcasts, 1)
	require.EqualValues(t, 1, got.Podcasts[0].ID)
	require.Equal(t, 1, got.Pagination.Podcasts.Total)
	require.True(t, svc.canUseFTS(episodeSearchFTSTable, "original"))
}

func TestSearchRechecksAfterCancelledFallback(t *testing.T) {

	db := testdb.Open(t)
	require.NoError(t, db.AutoMigrate(&models.Podcast{}, &models.Episode{}))
	ddl, err := os.ReadFile("../../scripts/migrations/add_search_fts.sql")
	require.NoError(t, err)
	require.NoError(t, db.Exec(string(ddl)).Error)
	require.NoError(t, db.Exec("INSERT INTO podcasts(id,title,feed_url) VALUES (1,'original name','fixture')").Error)
	svc := NewSearchServiceWithDB(db, defaultSearchConfig())
	require.Eventually(t, func() bool {
		return svc.canUseFTS(podcastSearchFTSTable, "original") && svc.canUseFTS(episodeSearchFTSTable, "original")
	}, time.Second, 5*time.Millisecond)

	require.NoError(t, db.Exec("UPDATE podcasts SET title='corrected name' WHERE id=1").Error)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	h := svc.indexes[podcastSearchFTSTable]
	// Cancel the source count, after the changed snapshot has been detected.
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:cancel_source_count", func(tx *gorm.DB) {
		if tx.Statement.Table != "podcasts" {
			return
		}
		h.mu.RLock()
		stale := h.checked.IsZero() && h.reason != ""
		h.mu.RUnlock()
		if stale {
			cancel()
			tx.AddError(context.Canceled)
		}
	}))
	_, err = svc.SearchContext(ctx, SearchRequest{Type: "podcasts", Query: "corrected", Page: 1, PageSize: 10, EpisodePage: 1, EpisodePageSize: 10})
	require.ErrorIs(t, err, context.Canceled)
	require.Eventually(t, func() bool { return svc.canUseFTS(podcastSearchFTSTable, "corrected") }, 2*time.Second, 5*time.Millisecond)
}

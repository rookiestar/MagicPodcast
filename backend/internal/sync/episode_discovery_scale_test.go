package sync

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"magicpodcast/internal/database"
	"magicpodcast/internal/models"
	"magicpodcast/internal/services"

	"github.com/mmcdole/gofeed"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// Use the same entry point and single-connection topology as a full subscription check.
// An opt-in large sample keeps regular tests quick. The read loop runs on a different
// goroutine, but never uses another writer connection.
func TestEpisodeDiscoveryScale(t *testing.T) {
	if os.Getenv("EPISODE_DISCOVERY_SCALE") != "1" {
		t.Skip("set EPISODE_DISCOVERY_SCALE=1 for the full replay")
	}
	const size = 17962
	dbPath := filepath.Join(t.TempDir(), "scale.db")
	db, err := gorm.Open(sqlite.Open(dbPath+"?_journal_mode=WAL&_synchronous=NORMAL"), &gorm.Config{})
	require.NoError(t, err)
	conn, err := db.DB()
	require.NoError(t, err)
	conn.SetMaxOpenConns(1)
	defer conn.Close()
	require.NoError(t, database.ApplyMigrations(db))
	service := &Service{db: db}
	reader := services.NewDiscoveryService(db)
	p := models.Podcast{Title: "scale", IsSubscribed: true, FeedURL: "https://feed.invalid/915"}
	require.NoError(t, db.Create(&p).Error)
	old := time.Now().UTC().AddDate(-1, 0, 0).Truncate(time.Second)
	require.NoError(t, db.Exec(`WITH RECURSIVE seq(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM seq WHERE n<78478)
 INSERT INTO episodes(id,podcast_id,title,guid,created_at,fetched_at,published_date,image_url)
 SELECT n,?,'title'||n,'scale-'||n,?,?,?, 'before' FROM seq`, p.ID, old, old, old).Error)
	items := make([]*gofeed.Item, size)
	for i := range items {
		items[i] = &gofeed.Item{Title: fmt.Sprintf("title%d", i+1), GUID: fmt.Sprintf("scale-%d", i+1), PublishedParsed: &old, Image: &gofeed.Image{URL: "after"}}
	}
	run := func(stage string) {
		t.Helper()
		type result struct {
			item *EpisodeSyncResult
			err  error
		}
		completed := make(chan result, 1)
		started := time.Now()
		var ioBefore, ioAfter int64
		require.NoError(t, db.Raw("select total_changes()").Scan(&ioBefore).Error)
		go func() {
			res, e := service.syncPodcastEpisodeItems(&p, items, EpisodeSyncConfig{Mode: SyncModeFull, MaxEpisodesPerPodcast: len(items), UpdateExisting: true})
			completed <- result{res, e}
		}()
		var list, counts []time.Duration
		var failures int
		var final result
	reading:
		for {
			select {
			case final = <-completed:
				break reading
			default:
				tick := time.Now()
				_, err := reader.ListRecentCandidateSummaries(8)
				if err != nil {
					failures++
				}
				list = append(list, time.Since(tick))
				tick = time.Now()
				_, err = reader.RecentTotals(time.Now().UnixMilli())
				if err != nil {
					failures++
				}
				counts = append(counts, time.Since(tick))
				time.Sleep(10 * time.Millisecond)
			}
		}
		duration := time.Since(started)
		require.NoError(t, db.Raw("select total_changes()").Scan(&ioAfter).Error)
		require.NotEmpty(t, list)
		p95 := func(samples []time.Duration) time.Duration {
			slices.Sort(samples)
			return samples[(len(samples)*95-1)/100]
		}
		t.Logf("replay stage=%s sync=%v reads=%d failures=%d list_p95=%s counts_p95=%s writes=%d", stage, duration, len(list), failures, p95(list), p95(counts), ioAfter-ioBefore)
		require.NoError(t, final.err)
		require.Zero(t, failures)
		require.Less(t, slices.Max(list), 8*time.Second)
		require.Less(t, slices.Max(counts), 8*time.Second)

		require.Equal(t, len(items), final.item.Created+final.item.Updated+final.item.Unchanged)
	}
	run("metadata")

	var changes int64
	check := func(want int64, records int64) {
		t.Helper()
		totals, err := reader.RecentTotals(time.Now().Add(time.Millisecond).UnixMilli())
		require.NoError(t, err)
		require.Equal(t, services.RecentCounts{All: want, Unread: want, Uncollected: want}, totals)
		require.NoError(t, db.Table("episode_changes").Count(&changes).Error)
		require.Equal(t, records, changes)
		var bumped int64
		require.NoError(t, db.Table("episode_changes").Where("triggers<>''").Count(&bumped).Error)
		require.Equal(t, max(records-size-2, 0), bumped)
	}
	check(0, size)
	run("repeat")
	check(0, size)
	items[0].Title = "new title"
	items[1].Description = "new notes"
	items[2].Content = "new content"
	items = append(items, &gofeed.Item{Title: "new A", GUID: "new-a", PublishedParsed: &old}, &gofeed.Item{Title: "new B", GUID: "new-b", PublishedParsed: &old})
	run("mixed")
	check(5, size+5)
	run("retry")
	check(5, size+5)
	rows, err := reader.ListRecentCandidateSummaries(8)
	require.NoError(t, err)
	require.Len(t, rows, 5)
	var ids []uint
	for _, r := range rows {
		ids = append(ids, r.EpisodeID)
	}
	require.ElementsMatch(t, []uint{1, 2, 3, 78479, 78480}, ids)
	expired, err := reader.RecentTotals(time.Now().Add(14*24*time.Hour + time.Second).UnixMilli())
	require.NoError(t, err)
	require.Zero(t, expired)
}

package services

import (
	"fmt"
	"github.com/stretchr/testify/require"
	"magicpodcast/internal/models"
	"testing"
	"time"
)

func TestAfterWrite820(t *testing.T) {
	db := setupDiscoveryTestDB(t)
	podcast := createDiscoveryPodcast(t, db, "隔离样本")
	ds := NewDiscoveryService(db)
	cx := NewConsumptionService(db)
	clock := time.Date(2026, 7, 14, 10, 0, 0, 200000000, time.UTC)
	ds.now = func() time.Time { return clock }
	until := ds.RecentBoundary()
	for j := 1; j <= 41; j++ {
		require.NoError(t, db.Exec("insert into episodes(id,podcast_id,title,guid,created_at,fetched_at)values(?,?,?,?,?,?)", j, podcast.ID, fmt.Sprintf("隔离单集%d", j), fmt.Sprint("example-", j), clock, clock).Error)
	}
	read := func(name string, offset int, bound int64) []uint {
		list, err := ds.RecentPage(RecentWindow{Until: bound, Filter: name, Offset: offset}, 20)
		require.NoError(t, err)
		var out []uint
		for _, r := range list {
			out = append(out, r.EpisodeID)
		}
		return out
	}
	check := func(label string, all, unread, uncollected int) {
		total, err := ds.RecentTotals(until)
		require.NoError(t, err)
		require.Equal(t, RecentCounts{int64(all), int64(unread), int64(uncollected)}, total)
		for k, filter := range []string{"all", "unread", "uncollected"} {
			var indexes []uint
			pred := []string{"1=1", "read_at is null", "queue_state is null and dismissed_at is null"}[k]
			require.NoError(t, db.Raw("select e.id from episodes e left join episode_triage_decisions d on d.episode_id=e.id and d.deleted_at is null where e.deleted_at is null and e.fetched_at<=? and e.fetched_at>=? and "+pred+" order by e.fetched_at desc,e.id desc", time.UnixMilli(until).UTC(), time.UnixMilli(until).UTC().AddDate(0, 0, -14)).Scan(&indexes).Error)
			var listed []uint
			for o := 0; o <= len(indexes); o += 20 {
				listed = append(listed, read(filter, o, until)...)
			}
			require.Equal(t, indexes, listed)
		}
		t.Logf("M18 %s %d %d %d", label, total.All, total.Unread, total.Uncollected)
	}
	check("initial", 41, 41, 41)
	require.Equal(t, []uint{1}, read("unread", 40, until))
	_, e := cx.MarkRead(1)
	require.NoError(t, e)
	check("after_read", 41, 40, 41)
	require.Empty(t, read("unread", 40, until))
	require.Equal(t, uint(2), read("unread", 20, until)[19])
	_, e = cx.SetQueue(1, models.QueueStateInbox, QueueWriteOptions{})
	require.NoError(t, e)
	check("in_queue", 41, 40, 40)
	require.Empty(t, read("uncollected", 40, until))
	_, e = cx.ClearQueue(1)
	require.NoError(t, e)
	check("removed", 41, 40, 41)
	require.Equal(t, []uint{1}, read("uncollected", 40, until))
	require.NoError(t, db.Exec("update episodes set deleted_at=? where id=1", clock).Error)
	check("shortened", 40, 40, 40)
	require.Empty(t, read("all", 40, until))
	require.Equal(t, uint(2), read("all", 20, until)[19])
	clock = clock.Add(3 * time.Second)
	require.NoError(t, db.Exec("insert into episodes(id,podcast_id,title,guid,created_at,fetched_at)values(42,?,'后续','later',?,?)", podcast.ID, clock, clock).Error)
	check("frozen", 40, 40, 40)
	require.Equal(t, uint(42), read("all", 0, ds.RecentBoundary())[0])
	t.Log("M18 new_batch invisible_until_refresh=true")
}
func TestWindowReturn802(t *testing.T) {
	db := setupDiscoveryTestDB(t)
	podcast := createDiscoveryPodcast(t, db, "同毫秒")
	asset := NewDiscoveryService(db)
	fixed := time.Date(2026, 7, 14, 10, 0, 0, 200000000, time.UTC)
	asset.now = func() time.Time { return fixed }

	put := func(n int) {
		err := db.Exec("insert into episodes(id,podcast_id,title,guid,created_at,fetched_at)values(?,?,?,?,?,?)", n, podcast.ID, fmt.Sprintf("集%d", n), fmt.Sprint("guid_", n), fixed, fixed).Error
		require.NoError(t, err)
	}
	for n := 1; n <= 41; n++ {
		put(n)
	}
	window, e := asset.RecentReadWindow()
	require.NoError(t, e)
	first, e := asset.RecentPage(window, 20)
	require.NoError(t, e)
	require.Equal(t, 20, len(first))
	put(42)
	window.Offset = 20
	rest, e := asset.RecentPage(window, 20)
	require.NoError(t, e)
	totals, e := asset.RecentWindowTotals(window)
	require.NoError(t, e)
	t.Logf("frozen first=%d previous-tail=%d next=%d old-total=41 observed=%d", first[0].EpisodeID, first[19].EpisodeID, rest[0].EpisodeID, totals.All)
	require.Equal(t, uint(21), rest[0].EpisodeID)
	require.Equal(t, int64(41), totals.All)
}

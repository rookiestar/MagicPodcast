package services

import (
	"github.com/stretchr/testify/require"

	"slices"
	"testing"
	"time"
)

func TestLargeReverseScope820(t *testing.T) {
	db := setupDiscoveryTestDB(t)
	podcast := createDiscoveryPodcast(t, db, "分页")
	service := NewDiscoveryService(db)
	now := time.Now().UTC()
	service.now = func() time.Time { return now }

	var filled int
	for _, capacity := range []int{0, 1000, 1001, 26340} {
		if filled < capacity {
			require.NoError(t, db.Exec(`WITH RECURSIVE nums(n) AS (SELECT ? UNION ALL SELECT n+1 FROM nums WHERE n<?)
 INSERT INTO episodes(id,podcast_id,title,guid,created_at,fetched_at) SELECT n,?,'title'||n,'guid'||n,?,? FROM nums`, filled+1, capacity, podcast.ID, now, now).Error)
			require.NoError(t, db.Exec(`insert into episode_triage_decisions(episode_id,state,decided_at,read_at,dismissed_at,queue_state)
 select id,'pending',?, case when id%4=0 then ? end,case when id%13=0 then ? end,case when id%5=0 then 'inbox' end from episodes where id>?`, now, now, now, filled).Error)
			filled = capacity
		}
		pin, err := service.RecentReadWindow()
		require.NoError(t, err)
		require.Equal(t, int64(capacity), *pin.ThroughID)
		counts, err := service.RecentWindowTotals(pin)
		require.NoError(t, err)
		for _, filter := range []string{"all", "unread", "uncollected"} {
			var expected []uint
			for rank := capacity; rank >= 1; rank-- {
				if filter == "unread" && rank%4 == 0 || filter == "uncollected" && (rank%5 == 0 || rank%13 == 0) {
					continue
				}
				expected = append(expected, uint(rank))
			}
			totals := map[string]int64{"all": counts.All, "unread": counts.Unread, "uncollected": counts.Uncollected}
			require.Equal(t, int64(len(expected)), totals[filter])
			// Verify off-page selections against the independently generated fixture,
			// with ties, filter exclusions and an ID not present in this library.
			lookup := pin
			lookup.Filter = filter
			for _, rankID := range []int64{1, 5, 13, 41, 26340, 999999} {
				snapshot, pos, err := service.RecentCountsWithFocus(lookup, rankID)
				require.NoError(t, err)
				require.Equal(t, counts, snapshot)
				require.Equal(t, int64(slices.Index(expected, uint(rankID))+1), pos, "limit=%d filter=%s id=%d", capacity, filter, rankID)
			}
			if len(expected) > 1000 {
				_, pos, err := service.RecentCountsWithFocus(lookup, int64(expected[1000]))
				require.NoError(t, err)
				require.Equal(t, int64(1001), pos)
			}
			t.Logf("INDEX-DIRECT820 scale=%d filter=%s looked_up=%d", capacity, filter, 6)

			if len(expected) == 0 {
				items, err := service.RecentPage(pin, 100)
				require.NoError(t, err)
				require.Empty(t, items)
				continue
			}
			read := func(w RecentWindow) []DiscoveryCandidate {
				items, err := service.RecentPage(w, 100)
				require.NoError(t, err)
				return items
			}
			var forward []uint
			var reverse []uint
			window := pin
			window.Filter = filter
			boundary := func(item DiscoveryCandidate) *RecentCursor {
				require.NotEmpty(t, item.RecentAfter)
				return &RecentCursor{Millis: item.CandidateTime.Round(time.Millisecond).UnixMilli(), EpisodeID: int64(item.EpisodeID)}
			}
			for n := 0; n < len(expected); n += 100 {
				items := read(window)
				require.NotEmpty(t, items)
				for _, r := range items {
					forward = append(forward, r.EpisodeID)
				}
				window.Offset = n + 100
				window.After = boundary(items[len(items)-1])
			}
			require.Empty(t, read(window))
			require.Equal(t, expected, forward)
			lastPos := ((len(expected) - 1) / 100) * 100
			window.After = nil
			window.Offset = lastPos
			for n := lastPos; n >= 0; n -= 100 {
				items := read(window)
				require.NotEmpty(t, items)
				for q := len(items) - 1; q >= 0; q-- {
					reverse = append(reverse, items[q].EpisodeID)
				}
				window.Before = boundary(items[0])
				window.Offset = max(n-100, 0)
			}
			require.Empty(t, read(window))
			slices.Reverse(reverse)
			require.Equal(t, expected, reverse)
			t.Logf("LARGE820 scale=%d filter=%s expected=%d sequential=%d back=%d first1001=%d last=%d", capacity, filter, len(expected), len(forward), len(reverse), forward[min(1000, len(forward)-1)], reverse[len(reverse)-1])
		}
	}
}

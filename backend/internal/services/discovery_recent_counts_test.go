package services

import (
	"context"
	"strings"
	"testing"
	"time"

	"magicpodcast/internal/models"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestRecentCountsWindowPlanAndFocus(t *testing.T) {
	db := setupDiscoveryTestDB(t)
	podcast := createDiscoveryPodcast(t, db, "统计边界")
	other := createDiscoveryPodcast(t, db, "退订")
	require.NoError(t, db.Model(&other).Update("is_subscribed", false).Error)
	s := NewDiscoveryService(db)
	end := time.Now().UTC().Truncate(time.Millisecond)
	start := end.Add(-discoveryRecentWindow)
	for i, stamp := range []time.Time{start, end, end, start.Add(-time.Millisecond), end.Add(time.Millisecond), end, end, end, end, end} {
		require.NoError(t, db.Exec("INSERT INTO episodes(id,podcast_id,title,guid,created_at) VALUES(?,?,?, ?,?)", i+1, podcast.ID, "单集", i+1, stamp).Error)
	}
	require.NoError(t, db.Exec("UPDATE episodes SET podcast_id=? WHERE id=6", other.ID).Error)
	require.NoError(t, db.Exec("UPDATE episodes SET collection_only=1 WHERE id=7").Error)
	require.NoError(t, db.Exec("UPDATE episodes SET deleted_at=? WHERE id=8", end).Error)
	require.NoError(t, db.Exec(`INSERT INTO episode_triage_decisions(episode_id,state,decided_at,read_at,dismissed_at,deleted_at)
 VALUES(2,'pending',?,?,?,?),(3,'pending',?,?,?,NULL)`, end, end, end, end, end, end, end).Error)

	// Inspect the actual statement, including the nested position query.
	var statement string
	var args []any
	require.NoError(t, db.Callback().Row().After("gorm:row").Register("capture_recent_counts", func(tx *gorm.DB) {
		if strings.Contains(tx.Statement.SQL.String(), "AS uncollected") {
			statement = tx.Statement.SQL.String()
			args = append([]any(nil), tx.Statement.Vars...)
		}
	}))
	high := int64(9)
	window := RecentWindow{Until: end.UnixMilli(), ThroughID: &high, Filter: "unread"}
	for _, focus := range []int64{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10} {
		counts, position, err := s.RecentCountsWithFocus(window, focus)
		require.NoError(t, err)
		require.Equal(t, RecentCounts{4, 3, 3}, counts)
		require.Equal(t, map[int64]int64{9: 1, 2: 2, 1: 3}[focus], position)
		if focus > 1 {
			continue
		}
		var steps []struct{ Detail string }
		require.NoError(t, db.Raw("EXPLAIN QUERY PLAN "+statement, args...).Scan(&steps).Error)
		scans := 0
		for _, step := range steps {
			if strings.Contains(step.Detail, models.EpisodeDiscoveryRecentIndexName) && strings.Contains(step.Detail, "discovery_recent_ms>") {
				scans++
			}
		}
		require.Equal(t, int(focus)+1, scans, steps)
	}
}

func TestRecentCountsCanceledWhileWaiting(t *testing.T) {
	db := setupDiscoveryTestDB(t)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	conn, err := pool.Conn(context.Background())
	require.NoError(t, err)
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err = NewDiscoveryService(db).WithContext(ctx).RecentTotals(time.Now().UnixMilli())
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

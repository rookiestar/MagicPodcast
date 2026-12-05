package database

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestDiscoveryIntegerIndexBackfillsAndTracksSourceTimes(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	defer sqlDB.Close()
	require.NoError(t, db.Exec(`CREATE TABLE episodes (
		id INTEGER PRIMARY KEY, fetched_at DATETIME, created_at DATETIME,
		deleted_at DATETIME, collection_only INTEGER DEFAULT 0)`).Error)
	require.NoError(t, db.Exec(`CREATE INDEX idx_episodes_discovery_recent
		ON episodes(julianday(coalesce(fetched_at, created_at)))`).Error)
	require.NoError(t, db.Exec(`INSERT INTO episodes(id,created_at,fetched_at)
		VALUES (1, '2026-01-21 00:47:45.999943+08:00', NULL)`).Error)
	require.NoError(t, db.Transaction(applyDiscoveryRecentIntegerIndex))
	assertTime := func(id int, expected string) {
		t.Helper()
		want, err := time.Parse(time.RFC3339Nano, expected)
		require.NoError(t, err)
		var key int64
		require.NoError(t, db.Raw("SELECT discovery_recent_ms FROM episodes WHERE id = ?", id).Scan(&key).Error)
		require.Equal(t, want.UnixMilli(), key)
	}
	assertTime(1, "2026-01-20T16:47:46Z")
	require.NoError(t, db.Exec("UPDATE episodes SET fetched_at = '2026-01-21T00:00:01.0015Z' WHERE id = 1").Error)
	assertTime(1, "2026-01-21T00:00:01.002Z")
	require.NoError(t, db.Exec("UPDATE episodes SET fetched_at = NULL WHERE id = 1").Error)
	assertTime(1, "2026-01-20T16:47:46Z")
	require.NoError(t, db.Exec("INSERT INTO episodes (id, created_at) VALUES (2, '2026-01-20T21:47:45.5-03:00')").Error)
	assertTime(2, "2026-01-21T00:47:45.500Z")
}

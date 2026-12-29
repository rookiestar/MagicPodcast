package database

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestEpisodeObservationUpgrade(t *testing.T) {
	db := openMigrationTestDB(t, defaultSQLiteBusyTimeoutMS)
	registry := migrationRegistry()
	require.NoError(t, applyMigrationSet(db, registry[:55]))
	require.NoError(t, db.Exec("INSERT INTO podcasts(id,title,feed_url) VALUES(1,'sub','https://test.invalid')").Error)
	require.NoError(t, db.Exec(`WITH RECURSIVE seq(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM seq WHERE i<78478)
 INSERT INTO episodes(id,podcast_id,title,guid,created_at,fetched_at)
 SELECT i,1,'old','ep-'||i,'2020-01-01 00:00:00Z',
 CASE WHEN i=1 THEN NULL WHEN i>78199 THEN '2026-12-28 23:59:59.999943+08:00' ELSE '2020-01-02T00:00:00Z' END FROM seq`).Error)
	snapshot := func() []int64 {
		var ids []int64
		require.NoError(t, db.Raw(`SELECT id FROM episodes WHERE discovery_recent_ms BETWEEN 1798551639910-1209600000 AND 1798551639910 ORDER BY discovery_recent_ms DESC,id DESC`).Scan(&ids).Error)
		return ids
	}
	before := snapshot()
	require.Len(t, before, 279)
	require.NoError(t, db.Exec("CREATE TEMP TABLE old_recent AS SELECT id,discovery_recent_ms FROM episodes").Error)
	interrupted := errors.New("interrupted")
	require.ErrorIs(t, db.Transaction(func(tx *gorm.DB) error {
		if err := registry[55].Apply(tx); err != nil {
			return err
		}
		return interrupted
	}), interrupted)
	require.Equal(t, 55, mustSchemaStatus(t, db).CurrentVersion)
	require.False(t, db.Migrator().HasTable("episode_changes"))
	require.Equal(t, before, snapshot())
	require.NoError(t, ApplyMigrations(db))
	require.NoError(t, ApplyMigrations(db))
	require.NoError(t, db.Exec("UPDATE episodes SET fetched_at='2026-12-29 12:00:00Z'").Error)
	require.Equal(t, before, snapshot())
	var n int64
	require.NoError(t, db.Raw("SELECT count(*) FROM old_recent JOIN episodes USING(id) WHERE old_recent.discovery_recent_ms IS NOT episodes.discovery_recent_ms OR discovery_basis!='legacy'").Scan(&n).Error)
	require.Zero(t, n)
	require.NoError(t, db.Raw("SELECT count(*) FROM episode_changes").Scan(&n).Error)
	require.Zero(t, n)
}

package database

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestEpisodeSearchRepairResumeAndReplay(t *testing.T) {
	db := openMigrationTestDB(t, defaultSQLiteBusyTimeoutMS)
	require.NoError(t, ApplyMigrations(db))
	require.NoError(t, db.Exec("INSERT INTO podcasts(id,title,feed_url) VALUES(1,'Fixture','https://example.org/fixture')").Error)
	require.NoError(t, db.Exec(`WITH RECURSIVE numbers(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM numbers WHERE n<600)
 INSERT INTO episodes(id,podcast_id,title,guid,show_notes,notes) SELECT n,1,'Birdwatching '||n,'guid-'||n,'Weekly','personal-'||n FROM numbers`).Error)
	before, err := inspectEpisodeSearch(db)
	require.NoError(t, err)
	require.True(t, before.NeedsTable)
	require.EqualValues(t, 600, before.Missing)
	require.ErrorIs(t, repairEpisodeSearch(db, func(last, count int64) error {
		require.EqualValues(t, 256, count)
		return context.Canceled
	}), context.Canceled)
	diff, err := inspectEpisodeSearch(db)
	require.NoError(t, err)
	require.EqualValues(t, 344, diff.Missing)
	require.NoError(t, repairEpisodeSearch(db, nil))
	assertFTSMatchCount(t, db, "episode_search_fts", "Birdwatching", 600)
	require.NoError(t, db.Exec("DROP TRIGGER episode_search_fts_au").Error)
	require.NoError(t, db.Exec("UPDATE episodes SET title='Changed',show_notes='Different' WHERE id=1").Error)
	require.NoError(t, db.Exec("DELETE FROM episode_search_fts WHERE rowid=2").Error)
	require.NoError(t, db.Exec("INSERT INTO episode_search_fts(rowid,title) VALUES(1001,'ghost')").Error)
	diff, err = inspectEpisodeSearch(db)
	require.NoError(t, err)
	require.Equal(t, []string{"episode_search_fts_au"}, diff.MissingRules)
	require.EqualValues(t, 1, diff.TitleMismatch)
	require.EqualValues(t, 1, diff.NotesMismatch)
	require.EqualValues(t, 1, diff.Extra)
	require.EqualValues(t, 1, diff.Missing)
	require.NoError(t, repairEpisodeSearch(db, nil))
	require.NoError(t, repairEpisodeSearch(db, func(last, count int64) error { return errors.New("unexpected repeat write") }))
	assertFTSMatchCount(t, db, "episode_search_fts", "Changed", 1)
	assertFTSMatchCount(t, db, "episode_search_fts", "Different", 1)
	assertFTSMatchCount(t, db, "episode_search_fts", "ghost", 0)
	for _, step := range []struct {
		stmt, term string
		total      int
	}{
		{"INSERT INTO episodes(id,podcast_id,title,guid) VALUES(700,1,'Sparrow','next')", "Sparrow", 1},
		{"UPDATE episodes SET title='Owl',show_notes='Nocturnal' WHERE id=700", "Sparrow", 0},
		{"UPDATE episodes SET deleted_at=CURRENT_TIMESTAMP WHERE id=700", "Owl", 0},
		{"UPDATE episodes SET deleted_at=NULL WHERE id=700", "Nocturnal", 1},
		{"DELETE FROM episodes WHERE id=700", "Owl", 0},
	} {
		require.NoError(t, db.Exec(step.stmt).Error)
		assertFTSMatchCount(t, db, "episode_search_fts", step.term, step.total)
	}
	var unchanged int
	require.NoError(t, db.Raw("SELECT COUNT(*) FROM episodes WHERE notes='personal-'||id").Row().Scan(&unchanged))
	require.Equal(t, 600, unchanged)
	require.False(t, db.Migrator().HasTable("podcast_search_fts"))
}

func TestEpisodeSearchMaintenanceAfterTableReplacement(t *testing.T) {
	db := openMigrationTestDB(t, defaultSQLiteBusyTimeoutMS)
	require.NoError(t, ApplyMigrations(db))
	installSearchFTSMigrationForTest(t, db)
	require.NoError(t, db.Exec("PRAGMA legacy_alter_table=ON").Error)
	require.NoError(t, db.Exec("CREATE TABLE replacement AS SELECT * FROM episodes").Error)
	require.NoError(t, db.Exec("DROP TABLE episodes").Error)
	require.NoError(t, db.Exec("ALTER TABLE replacement RENAME TO episodes").Error)
	state, err := inspectEpisodeSearch(db)
	require.NoError(t, err)
	require.Len(t, state.MissingRules, 3)
	require.NoError(t, repairEpisodeSearch(db, nil))
	state, err = inspectEpisodeSearch(db)
	require.NoError(t, err)
	require.True(t, state.Ready())
}

func TestEpisodeSearchRepairPreflightLeavesSourceUntouched(t *testing.T) {
	db := openMigrationTestDB(t, defaultSQLiteBusyTimeoutMS)
	require.NoError(t, ApplyMigrations(db))
	require.NoError(t, db.Exec("PRAGMA wal_checkpoint(TRUNCATE)").Error)
	const commit = "1234567890abcdef1234567890abcdef12345678"
	options := MigrationPreflightOptions{BackupPath: createVerifiedMigrationBackup(t, db, commit), TargetCommit: commit}
	require.NoError(t, MaintainEpisodeSearch(t.Context(), db, options, false))
	before, err := inspectEpisodeSearch(db)
	require.NoError(t, err)
	require.True(t, before.NeedsTable)
	require.NoError(t, MaintainEpisodeSearch(t.Context(), db, options, true))
	after, err := inspectEpisodeSearch(db)
	require.NoError(t, err)
	require.True(t, after.Ready())
	require.Error(t, MaintainEpisodeSearch(t.Context(), db, options, true), "old backup cannot overwrite subsequent changes")
}

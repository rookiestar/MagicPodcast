package database

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"magicpodcast/scripts/migrations"

	"gorm.io/gorm"
)

// This is an explicit maintenance upgrade of an optional derived store.
// It never changes the application's primary schema or starts during boot.
type EpisodeSearchAudit struct {
	Missing, Extra, TitleMismatch, NotesMismatch int64
	NeedsTable                                   bool
	MissingRules                                 []string
}

func (a EpisodeSearchAudit) Ready() bool {
	return !a.NeedsTable && len(a.MissingRules) == 0 && a.Missing+a.Extra+a.TitleMismatch+a.NotesMismatch == 0
}

func inspectEpisodeSearch(db *gorm.DB) (EpisodeSearchAudit, error) {
	var out EpisodeSearchAudit
	var ddl string
	if err := db.Raw("SELECT coalesce((SELECT sql FROM sqlite_master WHERE name='episode_search_fts' AND type='table'),'')").Row().Scan(&ddl); err != nil {
		return out, err
	}
	table, rules := migrations.EpisodeSearchDefinitions()
	if ddl == "" {
		out.NeedsTable = true
	} else if canonicalFTS(ddl) != canonicalFTS(table) {
		return out, errors.New("unexpected episode search layout; keep source reads and inspect the isolated copy")
	}
	for _, rule := range rules {
		name := strings.Fields(rule)[5]
		var definition string
		if err := db.Raw("SELECT coalesce((SELECT sql FROM sqlite_master WHERE type='trigger' AND name=?),'')", name).Row().Scan(&definition); err != nil {
			return out, err
		}
		if definition == "" {
			out.MissingRules = append(out.MissingRules, name)
		} else if canonicalFTS(definition) != canonicalFTS(rule) {
			return out, fmt.Errorf("unexpected definition of %s", name)
		}
	}
	if out.NeedsTable {
		return out, db.Raw("SELECT count(*) FROM episodes WHERE deleted_at IS NULL").Row().Scan(&out.Missing)
	}
	err := db.Raw(`SELECT count(*) FILTER(WHERE f.rowid IS NULL),
 count(*) FILTER(WHERE f.rowid IS NOT NULL AND s.title IS NOT f.title),
 count(*) FILTER(WHERE f.rowid IS NOT NULL AND s.show_notes IS NOT f.show_notes)
 FROM episodes s LEFT JOIN episode_search_fts f ON f.rowid=s.id WHERE s.deleted_at IS NULL`).Row().Scan(&out.Missing, &out.TitleMismatch, &out.NotesMismatch)
	if err != nil {
		return out, err
	}
	err = db.Raw("SELECT count(*) FROM episode_search_fts f LEFT JOIN episodes s ON s.id=f.rowid WHERE s.id IS NULL OR s.deleted_at IS NOT NULL").Row().Scan(&out.Extra)
	return out, err
}

func canonicalFTS(ddl string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(strings.TrimSuffix(strings.TrimSpace(ddl), ";"), "IF NOT EXISTS ", "")), " ")
}

// Each committed batch eliminates its own discrepancy. Rerunning after an
// interruption rechecks actual rows instead of trusting an external cursor.
func repairEpisodeSearch(db *gorm.DB, progress func(int64, int64) error) error {
	if err := db.Transaction(func(tx *gorm.DB) error {
		status, err := inspectEpisodeSearch(tx)
		if err != nil {
			return err
		}
		table, triggers := migrations.EpisodeSearchDefinitions()
		if status.NeedsTable {
			if err := tx.Exec(table).Error; err != nil {
				return err
			}
		}
		for _, sql := range triggers {
			if err := tx.Exec(sql).Error; err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}

	for _, scan := range []string{
		"SELECT s.id AS id FROM episodes s LEFT JOIN episode_search_fts f ON s.id=f.rowid WHERE s.id>? AND s.deleted_at IS NULL AND (f.rowid IS NULL OR s.title IS NOT f.title OR s.show_notes IS NOT f.show_notes) ORDER BY s.id LIMIT 256",
		"SELECT f.rowid AS id FROM episode_search_fts f LEFT JOIN episodes s ON s.id=f.rowid WHERE f.rowid>? AND (s.id IS NULL OR s.deleted_at IS NOT NULL) ORDER BY f.rowid LIMIT 256",
	} {
		var last, changed int64
		for {
			var ids []int64
			if err := db.Raw(scan, last).Scan(&ids).Error; err != nil {
				return err
			}
			if len(ids) == 0 {
				break
			}
			if err := db.Transaction(func(tx *gorm.DB) error {
				if err := tx.Exec("DELETE FROM episode_search_fts WHERE rowid IN ?", ids).Error; err != nil {
					return err
				}
				return tx.Exec("INSERT INTO episode_search_fts(rowid,title,show_notes) SELECT id,title,show_notes FROM episodes WHERE deleted_at IS NULL AND id IN ?", ids).Error
			}); err != nil {
				return err
			}
			last = ids[len(ids)-1]
			changed += int64(len(ids))
			if progress != nil {
				if err := progress(last, changed); err != nil {
					return err
				}
			}
		}
	}
	after, err := inspectEpisodeSearch(db)
	if err != nil {
		return err
	}
	if !after.Ready() {
		return errors.New("episode index audit failed")
	}
	return db.Exec("INSERT INTO episode_search_fts(episode_search_fts) VALUES('integrity-check')").Error
}

// MaintainEpisodeSearch replays the operation on the same verified backup
// used by the migration runner. Only the guarded maintenance CLI calls apply.
func MaintainEpisodeSearch(ctx context.Context, source *gorm.DB, opts MigrationPreflightOptions, apply bool) error {
	if !migrationCommitPattern.MatchString(opts.TargetCommit) {
		return errors.New("invalid target commit")
	}
	shadowPath, digest, err := restoreVerifiedMigrationBackup(opts.BackupPath)
	if err != nil {
		return err
	}
	defer removeMigrationShadow(shadowPath)
	shadow, closeShadow, err := openMigrationShadow(shadowPath)
	if err != nil {
		return err
	}
	defer closeShadow()
	if err := verifyMigrationSQLite(shadow); err != nil {
		return err
	}
	if err := RequireSchemaReady(source); err != nil {
		return err
	}
	snapshot, err := captureMigrationDatabaseSnapshot(shadow)
	if err != nil {
		return err
	}
	if err := verifyMigrationBackupMetadata(opts.BackupPath, opts.TargetCommit, digest, CurrentSchemaVersion, snapshot); err != nil {
		return err
	}
	actual, err := captureMigrationDatabaseSnapshot(source)
	if err != nil {
		return err
	}
	if migrationDatabaseFingerprint(actual) != migrationDatabaseFingerprint(snapshot) {
		return errors.New("backup differs from current source")
	}
	for _, target := range []*gorm.DB{shadow, source} {
		if target == source && !apply {
			break
		}
		db := target.WithContext(ctx)
		start := time.Now()
		before, err := inspectEpisodeSearch(db)
		if err != nil {
			return err
		}
		fmt.Printf("shadow=%t missing=%d extra=%d titles=%d notes=%d triggers_missing=%d\n", target == shadow, before.Missing, before.Extra, before.TitleMismatch, before.NotesMismatch, len(before.MissingRules))
		if err := repairEpisodeSearch(db, func(last, changed int64) error {
			fmt.Printf("last_id=%d repaired_in_pass=%d\n", last, changed)
			return ctx.Err()
		}); err != nil {
			return err
		}
		if err := verifyMigrationSQLite(db); err != nil {
			return err
		}
		fmt.Printf("shadow=%t verified=true elapsed=%s\n", target == shadow, time.Since(start))
	}
	return nil
}

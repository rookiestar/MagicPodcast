package database

import (
	"magicpodcast/internal/models"

	"gorm.io/gorm"
)

const discoveryRecentInsertTrigger = "set_discovery_recent_time_after_insert"
const discoveryRecentUpdateTrigger = "set_discovery_recent_time_after_update"

// Compute whole UTC seconds separately from the explicitly rounded fraction.
// SQLite versions disagree about rounding fractions near the next second.
// Only the stored integer is indexed, so readers never recompute its value.
func discoveryRecencyMillis(timestamp string) string {
	return `(SELECT CASE WHEN unixepoch(stamp) IS NULL THEN NULL
		WHEN substr(stamp, 20, 1) = '.' THEN
		unixepoch(substr(stamp, 1, 19) || zone) * 1000
		+ (CAST(substr(substr(stamp, 21, length(stamp) - 20 - length(zone)) || '0000', 1, 4) AS INTEGER) + 5) / 10
		ELSE unixepoch(stamp) * 1000 END
		FROM (SELECT stamp, CASE
			WHEN substr(stamp, -6, 1) IN ('+', '-') AND substr(stamp, -3, 1) = ':' THEN substr(stamp, -6)
			WHEN lower(substr(stamp, -1)) = 'z' THEN 'Z'
			ELSE '' END AS zone
		FROM (SELECT trim(` + timestamp + `) AS stamp)))`
}

func applyDiscoveryRecentIntegerIndex(db *gorm.DB) error {
	newMillis := discoveryRecencyMillis("coalesce(NEW.fetched_at, NEW.created_at)")
	for _, statement := range []string{
		"ALTER TABLE episodes ADD COLUMN discovery_recent_ms INTEGER",
		"DROP INDEX " + models.EpisodeDiscoveryRecentLegacyIndexName,
		"UPDATE episodes SET discovery_recent_ms = " + discoveryRecencyMillis("coalesce(fetched_at, created_at)"),
		models.EpisodeDiscoveryRecentIndexSQL,
		"CREATE TRIGGER " + discoveryRecentInsertTrigger + ` AFTER INSERT ON episodes BEGIN
			UPDATE episodes SET discovery_recent_ms = ` + newMillis + ` WHERE id = NEW.id;
		END`,
		"CREATE TRIGGER " + discoveryRecentUpdateTrigger + ` AFTER UPDATE OF fetched_at, created_at ON episodes
		WHEN NEW.fetched_at IS NOT OLD.fetched_at OR NEW.created_at IS NOT OLD.created_at BEGIN
			UPDATE episodes SET discovery_recent_ms = ` + newMillis + ` WHERE id = NEW.id;
		END`,
	} {
		if err := db.Exec(statement).Error; err != nil {
			return err
		}
	}
	return nil
}

// v40 already materialized the exact legacy order, including unknown times.
// Keep those values in place. Old binaries refuse v56 at startup.
func applyEpisodeChanges(db *gorm.DB) error {
	for _, statement := range []string{
		"ALTER TABLE episodes ADD COLUMN discovery_basis TEXT NOT NULL DEFAULT 'legacy'",
		"ALTER TABLE episodes ADD COLUMN source_observed_ns INTEGER NOT NULL DEFAULT 0",
		"DROP TRIGGER " + discoveryRecentUpdateTrigger,
	} {
		if err := db.Exec(statement).Error; err != nil {
			return err
		}
	}
	// GORM emits indexes in map order. A verified preflight and apply must
	// report the same ordered DDL for an identical input.
	if err := db.Exec(`CREATE TABLE episode_changes (
        id INTEGER PRIMARY KEY AUTOINCREMENT, episode_id INTEGER NOT NULL, podcast_id INTEGER NOT NULL,
        batch TEXT NOT NULL, source TEXT NOT NULL, changed_ms INTEGER NOT NULL,
        fields TEXT NOT NULL, triggers TEXT NOT NULL, reason TEXT NOT NULL, rule_version INTEGER NOT NULL,
        before_ms INTEGER, after_ms INTEGER
    )`).Error; err != nil {
		return err
	}
	for _, column := range []string{"episode_id", "batch", "changed_ms"} {
		if err := db.Exec("CREATE INDEX idx_episode_changes_" + column + " ON episode_changes(" + column + ")").Error; err != nil {
			return err
		}
	}
	return nil
}

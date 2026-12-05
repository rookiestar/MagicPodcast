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

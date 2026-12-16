package database

import "gorm.io/gorm"

func applyAIUsageLedger(db *gorm.DB) error {
	for _, stmt := range []string{
		`CREATE TABLE ai_grants (
 id TEXT PRIMARY KEY NOT NULL,org TEXT NOT NULL,project TEXT NOT NULL,
 observed INTEGER NOT NULL,expires INTEGER NOT NULL,remaining INTEGER NOT NULL,
 ceiling INTEGER NOT NULL,verified INTEGER NOT NULL,trial_key TEXT NOT NULL DEFAULT '',frozen INTEGER NOT NULL DEFAULT 0,
 CHECK(ceiling>=0 AND ceiling<=remaining AND expires>observed))`,
		`CREATE TABLE ai_grant_snapshots (
 seq INTEGER PRIMARY KEY,grant_id TEXT NOT NULL REFERENCES ai_grants(id),
 observed INTEGER NOT NULL,remaining INTEGER NOT NULL CHECK(remaining>=0),
 derived INTEGER NOT NULL,settled_at_read INTEGER NOT NULL,
 UNIQUE(grant_id,observed))`,
		`CREATE TABLE ai_attempts (
 id TEXT PRIMARY KEY NOT NULL, grant_id TEXT NOT NULL REFERENCES ai_grants(id),
 step TEXT NOT NULL,model TEXT NOT NULL,fast INTEGER NOT NULL,pilot INTEGER NOT NULL,
 price_version TEXT NOT NULL, reserved INTEGER NOT NULL CHECK(reserved>0),
 created INTEGER NOT NULL,state TEXT NOT NULL CHECK(state IN ('reserved','sent','unknown','settled','released')),
 receipt TEXT NOT NULL DEFAULT '', cost INTEGER NOT NULL DEFAULT 0 CHECK(cost>=0))`,
		`CREATE TABLE ai_routes (
 step TEXT PRIMARY KEY NOT NULL, org TEXT NOT NULL, project TEXT NOT NULL, entry TEXT NOT NULL, profile TEXT NOT NULL, fast INTEGER NOT NULL,
 created INTEGER NOT NULL, api TEXT NOT NULL DEFAULT 'skipped',
 reason TEXT NOT NULL DEFAULT '', subscription TEXT NOT NULL DEFAULT 'skipped',
 actual_tier TEXT NOT NULL DEFAULT '')`,
		`CREATE TABLE ai_pauses (
 scope TEXT PRIMARY KEY NOT NULL,reason TEXT NOT NULL,until_unix INTEGER NOT NULL DEFAULT 0)`,
		`CREATE TABLE ai_adjustments (
 id TEXT PRIMARY KEY NOT NULL,grant_id TEXT NOT NULL REFERENCES ai_grants(id),
 delta INTEGER NOT NULL,actor TEXT NOT NULL,reason TEXT NOT NULL,created INTEGER NOT NULL)`,
	} {
		if err := db.Exec(stmt).Error; err != nil {
			return err
		}
	}
	return nil
}

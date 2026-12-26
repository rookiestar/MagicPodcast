package models

import "time"

// ExpertTracking is also the durable work queue. Each expert / episode has at
// most one current decision. Evidence stores references, never a second transcript.
type ExpertTracking struct {
	ID           uint      `gorm:"primaryKey"`
	ExpertID     uint      `gorm:"not null;uniqueIndex:uniq_expert_tracking_episode"`
	EpisodeID    uint      `gorm:"not null;uniqueIndex:uniq_expert_tracking_episode;index:idx_expert_tracking_episode"`
	Revision     uint      `gorm:"not null"`
	Snapshot     string    `gorm:"not null"`
	Profile      string    `gorm:"not null"`
	Status       string    `gorm:"not null"`
	Decision     string    `gorm:"not null"`
	AppearanceID uint      `gorm:"not null"`
	Requests     int       `gorm:"not null"`
	UpdatedAt    time.Time `gorm:"not null"`
}

func (ExpertTracking) TableName() string { return "expert_tracking" }

const ExpertTrackingCreateTableSQL = `CREATE TABLE IF NOT EXISTS expert_tracking (
id INTEGER PRIMARY KEY AUTOINCREMENT, expert_id INTEGER NOT NULL REFERENCES experts(id) ON DELETE CASCADE,
episode_id INTEGER NOT NULL REFERENCES episodes(id) ON DELETE CASCADE, revision INTEGER NOT NULL,
snapshot TEXT NOT NULL, profile TEXT NOT NULL, status TEXT NOT NULL, decision TEXT NOT NULL,
appearance_id INTEGER NOT NULL, requests INTEGER NOT NULL, updated_at DATETIME NOT NULL)`

var ExpertTrackingIndexSQLs = []string{
	"CREATE UNIQUE INDEX IF NOT EXISTS uniq_expert_tracking_episode ON expert_tracking(expert_id,episode_id)",
	"CREATE INDEX IF NOT EXISTS idx_expert_tracking_episode ON expert_tracking(episode_id)",
}

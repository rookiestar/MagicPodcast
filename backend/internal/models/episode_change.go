package models

// EpisodeChange contains only fixed vocabulary and local identifiers. Never store feed values.
type EpisodeChange struct {
	ID          uint `gorm:"primaryKey"`
	EpisodeID   uint `gorm:"index:idx_episode_changes_episode_id"`
	PodcastID   uint
	Batch       string `gorm:"index:idx_episode_changes_batch"`
	Source      string
	ChangedMS   int64 `gorm:"index:idx_episode_changes_changed_ms"`
	Fields      string
	Triggers    string
	Reason      string
	RuleVersion int
	BeforeMS    *int64
	AfterMS     *int64
}

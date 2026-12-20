package models

import "time"

// PodcastFeedReview holds restart-safe discovery work and the last independent
// observations of each source. The verified address lives in PodcastAlternativeFeed.
type PodcastFeedReview struct {
	RecoveryAttempts       int
	PublicSuccessAt        *time.Time
	PodcastID              uint `gorm:"primaryKey;autoIncrement:false"`
	CheckAfter             *time.Time
	CatalogRevision        string
	Outcome                string
	AlternativeKey         string
	AlternativeCycle       int64
	AlternativeFailures    int
	LastAlternativeSuccess *time.Time
	PrimaryCycle           int64
	PrimaryDenials         int
	PrimaryProbeAfter      *time.Time
	RecoveryFrom           *time.Time
	RecoveryUntil          *time.Time
	RecoveryNext           *time.Time
	RecoveryCoveredFrom    *time.Time
	RecoveryOutcome        string
}

func (PodcastFeedReview) TableName() string { return "podcast_feed_reviews" }

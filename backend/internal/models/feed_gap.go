package models

import "time"

// FeedGap keeps the original report contract even if a later schedule or
// subscription changes. Identity is a local digest, never a raw feed address.
type FeedGap struct {
	JobID            uint `gorm:"primaryKey;autoIncrement:false"`
	PodcastID        uint `gorm:"primaryKey;autoIncrement:false"`
	WorkflowID       uint `gorm:"not null"`
	ReportID         uint
	From, Until      time.Time
	Selection        *RulesConfig `gorm:"type:text" json:"-"`
	Identity         string
	State            string
	Evidence         string
	ScheduledAt      time.Time
	DueAt            *time.Time `gorm:"index:idx_feed_gaps_due"`
	Attempts         int
	LeaseUntil       *time.Time
	RecoveredAt      *time.Time
	CheckedAt        *time.Time
	IncludedReportID uint
	Pending          int
}

const (
	GapPending     = "pending"
	GapUnknown     = "unknown"
	GapManual      = "manual"
	GapCovered     = "covered"
	GapIncluded    = "included"
	GapAwaitReport = "await_report"
)

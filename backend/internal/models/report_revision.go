package models

import "time"

// ReportRevision records the seal on first delivery and a recovery snapshot
// for each subsequent publication. Never include the snapshot in API output.
type ReportRevision struct {
	ReportID     uint      `gorm:"primaryKey;autoIncrement:false" json:"report_id"`
	Version      int       `gorm:"primaryKey;autoIncrement:false" json:"version"`
	Kind         string    `gorm:"not null" json:"kind"`
	CreatedAt    time.Time `json:"created_at"`
	Added        int       `json:"added"`
	Fingerprint  string    `gorm:"not null" json:"-"`
	Previous     []byte    `json:"-"`
	SummaryState string    `json:"summary_state"`
}

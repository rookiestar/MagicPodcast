package models

import "time"

// ExpertPublicSource 只保留一段可定位的公开原文。网页或归属变动时使用新 ID，
// 以免旧对话的引用被悄悄改写。已排除的 URL 保留为永久否决记录。
type ExpertPublicSource struct {
	ID               uint      `gorm:"primaryKey" json:"id"`
	ExpertID         uint      `gorm:"not null" json:"expert_id"`
	URL              string    `gorm:"not null" json:"url"`
	Title            string    `gorm:"not null" json:"title"`
	Kind             string    `gorm:"not null" json:"kind"`
	Author           string    `gorm:"not null" json:"author"`
	Topic            string    `gorm:"not null" json:"topic"`
	Quote            string    `gorm:"not null" json:"quote"`
	PublishedAt      string    `gorm:"not null" json:"published_at"`
	IdentityEvidence string    `gorm:"not null" json:"identity_evidence"`
	Anchor           string    `gorm:"not null" json:"-"`
	Digest           string    `gorm:"not null" json:"-"`
	Status           string    `gorm:"not null" json:"status"`
	CheckedAt        time.Time `gorm:"not null" json:"checked_at"`
}

func (ExpertPublicSource) TableName() string { return "expert_public_sources" }

const ExpertPublicSourceCreateTableSQL = `CREATE TABLE IF NOT EXISTS "expert_public_sources" ("id" integer PRIMARY KEY AUTOINCREMENT,"expert_id" integer NOT NULL,"url" text NOT NULL,"title" text NOT NULL,"kind" text NOT NULL,"author" text NOT NULL,"topic" text NOT NULL,"quote" text NOT NULL,"published_at" text NOT NULL,"identity_evidence" text NOT NULL,"anchor" text NOT NULL,"digest" text NOT NULL,"status" text NOT NULL,"checked_at" datetime NOT NULL)`

// ExpertPublicCheck 每人仅一条，记录下次复查和可恢复的任务租期。
type ExpertPublicCheck struct {
	ExpertID  uint       `gorm:"primaryKey;autoIncrement:false" json:"expert_id"`
	Status    string     `gorm:"not null" json:"status"`
	StartedAt *time.Time `json:"started_at,omitempty"`
	CheckedAt *time.Time `json:"checked_at,omitempty"`
	NextAt    time.Time  `gorm:"not null" json:"next_at"`
	QuotaDay  string     `gorm:"not null;default:''" json:"-"`
	Attempts  int        `gorm:"not null;default:0" json:"-"`
}

func (ExpertPublicCheck) TableName() string { return "expert_public_checks" }

const ExpertPublicCheckCreateTableSQL = `CREATE TABLE IF NOT EXISTS "expert_public_checks" ("expert_id" integer PRIMARY KEY,"status" text NOT NULL,"started_at" datetime,"checked_at" datetime,"next_at" datetime NOT NULL,"quota_day" text NOT NULL DEFAULT '',"attempts" integer NOT NULL DEFAULT 0)`

package models

// ExpertChatWorkspace is private to a browser and expert. One versioned row lets
// confirmation, revision history and deletion commit together without keeping
// any conversation material in the shared expert or search tables.
type ExpertChatWorkspace struct {
	Owner    string `gorm:"primaryKey;not null" json:"-"`
	ExpertID uint   `gorm:"primaryKey;autoIncrement:false;not null"`
	Version  uint   `gorm:"not null"`
	Payload  string `gorm:"type:text;not null" json:"-"`
}

func (ExpertChatWorkspace) TableName() string { return "expert_chat_workspaces" }

const ExpertChatWorkspacesCreateTableSQL = `CREATE TABLE IF NOT EXISTS "expert_chat_workspaces" ("owner" text NOT NULL,"expert_id" integer NOT NULL,"version" integer NOT NULL,"payload" text NOT NULL,PRIMARY KEY ("owner","expert_id"))`

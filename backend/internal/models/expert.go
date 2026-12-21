package models

import (
	"time"
)

// 专家库状态常量（#766 专家库，工单 #768）。
const (
	// ExpertStatusActive 正常追踪。
	ExpertStatusActive = "active"
	// ExpertStatusPaused 暂停追踪：不参与自动补查，但仍响应纠错与删除。
	ExpertStatusPaused = "paused"

	// ExpertBasisUserConfirmed 出场由用户确认的人物归属链接（本票唯一启用路径）。
	ExpertBasisUserConfirmed = "user_confirmed"
	// ExpertBasisSystemVerified 系统核验自动采用（#770 启用）。
	ExpertBasisSystemVerified = "system_verified"
	// ExpertBasisPending 待核对：候选出场尚未通过核验。
	ExpertBasisPending = "pending"

	// ExpertAppearanceActive 出场关联生效。
	ExpertAppearanceActive = "active"
	// ExpertAppearanceWithdrawn 用户移出该出场（保留撤销记录，可恢复）。
	ExpertAppearanceWithdrawn = "withdrawn"

	// ExpertOperationCreate 建档。
	ExpertOperationCreate = "create"
	// ExpertOperationAddAppearances 新增出场关联。
	ExpertOperationAddAppearances = "add_appearances"
	// ExpertOperationRemoveAppearance 移出单集出场。
	ExpertOperationRemoveAppearance = "remove_appearance"
	// ExpertOperationMergeExperts 合并档案。
	ExpertOperationMergeExperts = "merge"
	// ExpertOperationSplitAppearances 拆分出场到另一档案。
	ExpertOperationSplitAppearances = "split"
	// ExpertOperationUpdateProfile 修改档案资料。
	ExpertOperationUpdateProfile = "update"
	// ExpertOperationSetStatus 暂停/恢复追踪。
	ExpertOperationSetStatus = "set_status"
	// ExpertOperationUndo 撤销。
	ExpertOperationUndo = "undo"
	// ExpertOperationDelete 删除档案。
	ExpertOperationDelete = "delete"
)

// Expert 是用户主动追踪的一位人物。姓名与别名允许重复，同名者以独立档案区分；
// 档案不代表资质认证，也不自动为全库人物建立。
type Expert struct {
	BaseModel

	// DisplayName 档案展示名，可与本地人物显示名不同（例如含消歧后缀）。
	DisplayName string `gorm:"size:200;not null" json:"display_name"`
	// Affiliation 机构、职务等身份短句，用于列表区分同名者。
	Affiliation string `gorm:"size:255;not null;default:''" json:"affiliation"`
	// DisambiguationNote 同名消歧说明。
	DisambiguationNote string `gorm:"type:text;not null;default:''" json:"disambiguation_note"`
	// Status active | paused。
	Status string `gorm:"size:16;not null;default:active;index" json:"status"`
}

func (Expert) TableName() string { return "experts" }

// ExpertAlias 专家的别名、曾用名或英文名。唯一约束 (expert_id, alias)。
type ExpertAlias struct {
	ID       uint      `gorm:"primaryKey" json:"id"`
	ExpertID uint      `gorm:"not null;uniqueIndex:uniq_expert_aliases_expert_alias" json:"expert_id"`
	Alias    string    `gorm:"size:200;not null;uniqueIndex:uniq_expert_aliases_expert_alias" json:"alias"`
	CreatedAt time.Time `gorm:"not null" json:"created_at"`
}

func (ExpertAlias) TableName() string { return "expert_aliases" }

// ExpertAppearance 专家与一次单集出场的关联。发言归属仍以人物模块为权威：
// 本表只记录「哪位专家对应哪集的哪位已确认人物」，有效性按当前事实实时判定。
type ExpertAppearance struct {
	BaseModel

	ExpertID uint `gorm:"not null;index:idx_expert_appearances_expert" json:"expert_id"`
	// EpisodeID + PersonID 与人物模块的 (单集, 人物) 精确配对一致，禁止放宽成两个独立集合。
	EpisodeID uint `gorm:"not null;index:idx_expert_appearances_episode" json:"episode_id"`
	PersonID  uint `gorm:"not null" json:"person_id"`

	// SourceVersion 链接生效时的可靠来源版本（artifact-<id>），用于识别换版后的漂移。
	SourceVersion string `gorm:"size:128;not null;default:''" json:"source_version"`
	// Basis user_confirmed | system_verified | pending。
	Basis string `gorm:"size:24;not null;default:user_confirmed" json:"basis"`
	// Status active | withdrawn。withdrawn 行保留撤销历史，可由撤销操作恢复。
	Status string `gorm:"size:16;not null;default:active" json:"status"`
	// AddedVia single_episode | expert_list | merge | split | restore。
	AddedVia string `gorm:"size:24;not null;default:single_episode" json:"added_via"`
	// WithdrawnReason 用户移出时填写的原因（可空）。
	WithdrawnReason string `gorm:"size:255;not null;default:''" json:"withdrawn_reason"`
}

func (ExpertAppearance) TableName() string { return "expert_appearances" }

// 专家出场的部分唯一索引：同一专家在同一单集对同一人物只保留一条生效关联。
const ExpertAppearancesUniqueIndexSQL = `CREATE UNIQUE INDEX IF NOT EXISTS "uniq_expert_appearances_pair" ON "expert_appearances"("expert_id","episode_id","person_id") WHERE "status" = 'active' AND "deleted_at" IS NULL`

// ExpertOperation 档案变更台账：每一步可预览的变更记录其反向信息，支持撤销最近一次变更。
type ExpertOperation struct {
	BaseModel

	// ExpertID 变更归属档案（merge 记录目标档案，split 记录来源档案）。
	ExpertID uint `gorm:"not null;index:idx_expert_operations_expert" json:"expert_id"`
	// Kind 见 ExpertOperation* 常量。
	Kind string `gorm:"size:32;not null" json:"kind"`
	// Summary 人类可读摘要，用于预览与历史列表。
	Summary string `gorm:"size:500;not null;default:''" json:"summary"`
	// Payload JSON：反向执行所需的数据。
	Payload string `gorm:"type:text;not null;default:''" json:"-"`
	// UndoneAt 撤销时间；撤销产生的补记录通过 RefOperationID 关联。
	UndoneAt *time.Time `json:"undone_at,omitempty"`
	// RefOperationID 撤销产生的反向记录指向被撤销的原记录。
	RefOperationID *uint `json:"ref_operation_id,omitempty"`
}

func (ExpertOperation) TableName() string { return "expert_operations" }

// ExpertsCreateTableSQL 与迁移保持单一事实来源（对齐迁移 45 风格）。
const ExpertsCreateTableSQL = `CREATE TABLE IF NOT EXISTS "experts" ("id" integer PRIMARY KEY AUTOINCREMENT,"created_at" datetime,"updated_at" datetime,"deleted_at" datetime,"display_name" text NOT NULL,"affiliation" text NOT NULL DEFAULT '',"disambiguation_note" text NOT NULL DEFAULT '',"status" text NOT NULL DEFAULT 'active')`

// ExpertsIndexSQLs 建档表索引。
var ExpertsIndexSQLs = []string{
	`CREATE INDEX IF NOT EXISTS "idx_experts_deleted_at" ON "experts"("deleted_at")`,
	`CREATE INDEX IF NOT EXISTS "idx_experts_status" ON "experts"("status")`,
}

// ExpertAliasesCreateTableSQL 别名表。
const ExpertAliasesCreateTableSQL = `CREATE TABLE IF NOT EXISTS "expert_aliases" ("id" integer PRIMARY KEY AUTOINCREMENT,"expert_id" integer NOT NULL,"alias" text NOT NULL,"created_at" datetime NOT NULL)`

// ExpertAliasesIndexSQLs 别名表索引。
var ExpertAliasesIndexSQLs = []string{
	`CREATE UNIQUE INDEX IF NOT EXISTS "uniq_expert_aliases_expert_alias" ON "expert_aliases"("expert_id","alias")`,
	`CREATE INDEX IF NOT EXISTS "idx_expert_aliases_alias" ON "expert_aliases"("alias")`,
}

// ExpertAppearancesCreateTableSQL 出场关联表。
const ExpertAppearancesCreateTableSQL = `CREATE TABLE IF NOT EXISTS "expert_appearances" ("id" integer PRIMARY KEY AUTOINCREMENT,"created_at" datetime,"updated_at" datetime,"deleted_at" datetime,"expert_id" integer NOT NULL,"episode_id" integer NOT NULL,"person_id" integer NOT NULL,"source_version" text NOT NULL DEFAULT '',"basis" text NOT NULL DEFAULT 'user_confirmed',"status" text NOT NULL DEFAULT 'active',"added_via" text NOT NULL DEFAULT 'single_episode',"withdrawn_reason" text NOT NULL DEFAULT '')`

// ExpertAppearancesIndexSQLs 出场关联表索引（含部分唯一索引）。
var ExpertAppearancesIndexSQLs = []string{
	ExpertAppearancesUniqueIndexSQL,
	`CREATE INDEX IF NOT EXISTS "idx_expert_appearances_expert" ON "expert_appearances"("expert_id")`,
	`CREATE INDEX IF NOT EXISTS "idx_expert_appearances_episode" ON "expert_appearances"("episode_id")`,
	`CREATE INDEX IF NOT EXISTS "idx_expert_appearances_episode_person" ON "expert_appearances"("episode_id","person_id")`,
}

// ExpertOperationsCreateTableSQL 变更台账表。
const ExpertOperationsCreateTableSQL = `CREATE TABLE IF NOT EXISTS "expert_operations" ("id" integer PRIMARY KEY AUTOINCREMENT,"created_at" datetime,"updated_at" datetime,"deleted_at" datetime,"expert_id" integer NOT NULL,"kind" text NOT NULL,"summary" text NOT NULL DEFAULT '',"payload" text NOT NULL DEFAULT '',"undone_at" datetime,"ref_operation_id" integer)`

// ExpertOperationsIndexSQLs 变更台账索引。
var ExpertOperationsIndexSQLs = []string{
	`CREATE INDEX IF NOT EXISTS "idx_expert_operations_expert" ON "expert_operations"("expert_id")`,
}

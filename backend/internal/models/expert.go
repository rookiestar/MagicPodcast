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
	// ExpertOperationWithdrawStatement 撤销一条观点。
	ExpertOperationWithdrawStatement = "withdraw_statement"
	// ExpertOperationRestoreStatement 恢复一条观点。
	ExpertOperationRestoreStatement = "restore_statement"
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
	ID        uint      `gorm:"primaryKey" json:"id"`
	ExpertID  uint      `gorm:"not null;uniqueIndex:uniq_expert_aliases_expert_alias" json:"expert_id"`
	Alias     string    `gorm:"size:200;not null;uniqueIndex:uniq_expert_aliases_expert_alias" json:"alias"`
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

// ExpertStatementsCreateTableSQL 观点表。
const ExpertStatementsCreateTableSQL = `CREATE TABLE IF NOT EXISTS "expert_statements" ("id" integer PRIMARY KEY AUTOINCREMENT,"created_at" datetime,"updated_at" datetime,"deleted_at" datetime,"expert_id" integer NOT NULL,"episode_id" integer NOT NULL,"person_id" integer NOT NULL,"source_version" text NOT NULL DEFAULT '',"topic" text NOT NULL DEFAULT '',"kind" text NOT NULL,"statement" text NOT NULL,"conditions" text NOT NULL DEFAULT '',"quote" text NOT NULL DEFAULT '',"fragment_orders" text NOT NULL DEFAULT '[]',"start_ms" integer NOT NULL DEFAULT 0,"published_at" datetime NOT NULL DEFAULT '1970-01-01',"status" text NOT NULL DEFAULT 'active',"withdrawn_reason" text NOT NULL DEFAULT '',"extraction_version" text NOT NULL DEFAULT '')`

// ExpertStatementsIndexSQLs 观点表索引。
var ExpertStatementsIndexSQLs = []string{
	`CREATE INDEX IF NOT EXISTS "idx_expert_statements_expert" ON "expert_statements"("expert_id")`,
	`CREATE INDEX IF NOT EXISTS "idx_expert_statements_episode" ON "expert_statements"("episode_id")`,
	`CREATE INDEX IF NOT EXISTS "idx_expert_statements_status" ON "expert_statements"("status")`,
	`CREATE INDEX IF NOT EXISTS "idx_expert_statements_expert_episode_version" ON "expert_statements"("expert_id","episode_id","person_id","source_version")`,
}

// ExpertCareerCreateTableSQL 履历表。
const ExpertCareerCreateTableSQL = `CREATE TABLE IF NOT EXISTS "expert_career_events" ("id" integer PRIMARY KEY AUTOINCREMENT,"created_at" datetime,"updated_at" datetime,"deleted_at" datetime,"expert_id" integer NOT NULL,"title" text NOT NULL,"org" text NOT NULL DEFAULT '',"period_start" datetime NOT NULL DEFAULT '1970-01-01',"period_end" datetime NOT NULL DEFAULT '1970-01-01',"precision" text NOT NULL DEFAULT '',"source_note" text NOT NULL DEFAULT '',"episode_id" integer NOT NULL DEFAULT 0,"status" text NOT NULL DEFAULT 'active',"extraction_version" text NOT NULL DEFAULT '')`

// ExpertCareerIndexSQLs 履历表索引。
var ExpertCareerIndexSQLs = []string{
	`CREATE INDEX IF NOT EXISTS "idx_expert_career_expert" ON "expert_career_events"("expert_id")`,
}

// ExpertExtractionsCreateTableSQL 整理状态表。
const ExpertExtractionsCreateTableSQL = `CREATE TABLE IF NOT EXISTS "expert_extractions" ("id" integer PRIMARY KEY AUTOINCREMENT,"expert_id" integer NOT NULL,"episode_id" integer NOT NULL,"person_id" integer NOT NULL,"source_version" text NOT NULL DEFAULT '',"status" text NOT NULL DEFAULT 'pending',"attempts" integer NOT NULL DEFAULT 0,"run_fingerprint" text NOT NULL DEFAULT '',"last_error" text NOT NULL DEFAULT '',"started_at" datetime,"finished_at" datetime,"created_at" datetime NOT NULL,"updated_at" datetime NOT NULL)`

// ExpertExtractionsIndexSQLs 整理状态表索引。
var ExpertExtractionsIndexSQLs = []string{
	`CREATE UNIQUE INDEX IF NOT EXISTS "uniq_expert_extraction" ON "expert_extractions"("expert_id","episode_id","person_id","source_version")`,
}

// 专家库观点与履历（#766 #769）。
const (
	// ExpertStatementViewpoint 本人观点。
	ExpertStatementViewpoint = "viewpoint"
	// ExpertStatementCondition 限定条件/前提。
	ExpertStatementCondition = "condition"
	// ExpertStatementNegation 明确否定。
	ExpertStatementNegation = "negation"
	// ExpertStatementHypothesis 假设/设问（非本人立场）。
	ExpertStatementHypothesis = "hypothesis"
	// ExpertStatementQuestion 提问。
	ExpertStatementQuestion = "question"
	// ExpertStatementParaphrase 转述他人。
	ExpertStatementParaphrase = "paraphrase"
	// ExpertStatementQuote 引用他人/材料。
	ExpertStatementQuote = "quote"

	// ExpertStatementActive 生效。
	ExpertStatementActive = "active"
	// ExpertStatementWithdrawn 用户撤销（重建不复活）。
	ExpertStatementWithdrawn = "withdrawn"
	// ExpertStatementStale 证据失效，待重算。
	ExpertStatementStale = "stale"

	// ExpertExtractionPending 待整理。
	ExpertExtractionPending = "pending"
	// ExpertExtractionRunning 整理中。
	ExpertExtractionRunning = "running"
	// ExpertExtractionCompleted 已整理。
	ExpertExtractionCompleted = "completed"
	// ExpertExtractionFailed 失败（可重试）。
	ExpertExtractionFailed = "failed"
	// ExpertExtractionPaused 额度暂停。
	ExpertExtractionPaused = "paused"
	// ExpertExtractionStale 证据变化，需重算。
	ExpertExtractionStale = "stale"
)

// ExpertStatement 一条带出处的观点/条件/否定等记录，来自一次单集出场的整理。
// quote 必须逐字存在于该出场的可靠发言中（入库前强校验）；撤销由用户执行，重建不复活。
type ExpertStatement struct {
	BaseModel

	ExpertID  uint `gorm:"not null;index:idx_expert_statements_expert" json:"expert_id"`
	EpisodeID uint `gorm:"not null;index:idx_expert_statements_episode" json:"episode_id"`
	PersonID  uint `gorm:"not null" json:"person_id"`
	// SourceVersion 整理时的可靠版本；失效判定与 #768 出场一致（实时核对）。
	SourceVersion string `gorm:"size:128;not null;default:''" json:"source_version"`

	Topic     string `gorm:"size:120;not null;default:''" json:"topic"`
	Kind      string `gorm:"size:16;not null" json:"kind"`
	Statement string `gorm:"type:text;not null" json:"statement"`
	// Conditions 适用条件/限定（可空）。
	Conditions string `gorm:"type:text;not null;default:''" json:"conditions"`
	// Quote 逐字原话（定位锚）。
	Quote string `gorm:"type:text;not null;default:''" json:"quote"`
	// FragmentOrders 支撑本条的片段序号（JSON 数组）。
	FragmentOrders string `gorm:"type:text;not null;default:'[]'" json:"-"`
	// StartMS 首个支撑片段的时间点（回跳用）。
	StartMS int64 `gorm:"not null;default:0" json:"start_ms"`

	// PublishedAt 单集发布时间（表达时间基线；发生/录制时间未知时不推断）。
	PublishedAt time.Time `gorm:"not null;default:'1970-01-01'" json:"published_at"`

	Status          string `gorm:"size:16;not null;default:active;index" json:"status"`
	WithdrawnReason string `gorm:"size:255;not null;default:''" json:"withdrawn_reason"`
	// ExtractionVersion 生成规则版本；版本升级触发重算标记。
	ExtractionVersion string `gorm:"size:32;not null;default:''" json:"extraction_version"`
}

func (ExpertStatement) TableName() string { return "expert_statements" }

// ExpertCareerEvent 履历事件：一段带时间范围与来源的经历/作品/任职。
type ExpertCareerEvent struct {
	BaseModel

	ExpertID uint   `gorm:"not null;index:idx_expert_career_expert" json:"expert_id"`
	Title    string `gorm:"size:200;not null" json:"title"`
	Org      string `gorm:"size:200;not null;default:''" json:"org"`
	// PeriodStart/PeriodEnd 事件发生时间（精度由 Precision 说明）；未知用零值。
	PeriodStart time.Time `gorm:"not null;default:'1970-01-01'" json:"period_start"`
	PeriodEnd   time.Time `gorm:"not null;default:'1970-01-01'" json:"period_end"`
	Precision   string    `gorm:"size:16;not null;default:''" json:"precision"`
	SourceNote  string    `gorm:"type:text;not null;default:''" json:"source_note"`
	// EpisodeID 佐证单集（可空=0，表示来自本集出处以外需另行核实的线索，#771 扩展）。
	EpisodeID     uint   `gorm:"not null;default:0" json:"episode_id"`
	PersonID      uint   `gorm:"not null" json:"person_id"`
	SourceVersion string `gorm:"not null" json:"source_version"`
	FragmentOrder int    `gorm:"not null" json:"fragment_order"`

	Status            string `gorm:"size:16;not null;default:active" json:"status"`
	ExtractionVersion string `gorm:"size:32;not null;default:''" json:"extraction_version"`
}

func (ExpertCareerEvent) TableName() string { return "expert_career_events" }

// ExpertExtraction 单次「单集出场 → 观点/履历整理」的状态账本（可恢复、去重、防乱序）。
type ExpertExtraction struct {
	// ID 复合主键：expert_id+episode_id+person_id+source_version 在 upsert 中去重。
	ID            uint   `gorm:"primaryKey" json:"id"`
	ExpertID      uint   `gorm:"not null;uniqueIndex:uniq_expert_extraction" json:"expert_id"`
	EpisodeID     uint   `gorm:"not null;uniqueIndex:uniq_expert_extraction" json:"episode_id"`
	PersonID      uint   `gorm:"not null;uniqueIndex:uniq_expert_extraction" json:"person_id"`
	SourceVersion string `gorm:"size:128;not null;default:'';uniqueIndex:uniq_expert_extraction" json:"source_version"`

	Status   string `gorm:"size:16;not null;default:pending" json:"status"`
	Attempts int    `gorm:"not null;default:0" json:"attempts"`
	// RunFingerprint 最近一次成功运行的输入指纹（发言集合哈希）；乱序/重复提交据此幂等。
	RunFingerprint string     `gorm:"size:64;not null;default:''" json:"run_fingerprint"`
	LastError      string     `gorm:"type:text;not null;default:''" json:"last_error"`
	StartedAt      *time.Time `json:"started_at,omitempty"`
	FinishedAt     *time.Time `json:"finished_at,omitempty"`
	CreatedAt      time.Time  `gorm:"not null" json:"created_at"`
	UpdatedAt      time.Time  `gorm:"not null" json:"updated_at"`
}

func (ExpertExtraction) TableName() string { return "expert_extractions" }

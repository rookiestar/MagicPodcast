// Package experts 实现专家库：用户主动追踪的跨集人物档案（#766，工单 #768）。
//
// 专家档案拥有稳定身份，关联经核实的单集出场。发言归属仍以人物模块（personidentity）
// 为权威：本包只记录「哪位专家对应哪集的哪位已确认人物」，证据有效性按当前事实实时判定，
// 归属改判、换版、排除或删除后旧证据立即不可用。所有证据查询都按（单集, 人物）精确配对，
// 禁止按姓名或分别放宽两组编号。
package experts

import (
	"errors"
	"time"
)

var (
	// ErrExpertNotFound 档案不存在。
	ErrExpertNotFound = errors.New("expert not found")
	// ErrInvalidExpertRequest 请求不合法（含未确认出场等需引导核对的情形）。
	ErrInvalidExpertRequest = errors.New("invalid expert request")
	// ErrExpertConflict 目标与他人档案冲突（同名重复建档、跨档案出场等）。
	ErrExpertConflict = errors.New("expert conflict")
	// ErrSourcesChanged 来源或当前事实已变化，需重新预览。
	ErrSourcesChanged = errors.New("expert sources changed")
)

// AppearanceSeed 用户选定的一个具体出场：单集 + 该集已确认人物。
type AppearanceSeed struct {
	PreviewTarget uint   `json:"-"`
	Pending       bool   `json:"pending,omitempty"`
	Reviewed      string `json:"reviewed,omitempty"`
	EpisodeID     uint   `json:"episode_id"`
	PersonID      uint   `json:"person_id"`
}

// CreateRequest 建档请求。至少一个出场；未选人物不建档。
type CreateRequest struct {
	DisplayName        string           `json:"display_name"`
	Affiliation        string           `json:"affiliation"`
	DisambiguationNote string           `json:"disambiguation_note"`
	Aliases            []string         `json:"aliases"`
	Appearances        []AppearanceSeed `json:"appearances"`
	// AddedVia 记录建档入口（single_episode | expert_list），仅作来源标注。
	AddedVia string `json:"-"`
}

// UpdateRequest 修改档案资料。指针为 nil 的字段不改。
type UpdateRequest struct {
	DisplayName        *string  `json:"display_name"`
	Affiliation        *string  `json:"affiliation"`
	DisambiguationNote *string  `json:"disambiguation_note"`
	Aliases            []string `json:"aliases"`
}

// SplitRequest 拆分请求：把选中的出场移到另一个档案（已有或新建）。
type SplitRequest struct {
	AppearanceIDs  []uint         `json:"appearance_ids"`
	TargetExpertID uint           `json:"target_expert_id"`
	NewExpert      *CreateRequest `json:"new_expert"`
}

// ListQuery 列表查询：按姓名、别名、机构等查找。
type ListQuery struct {
	Picker bool
	Topic  string
	Query  string
	Status string // "" / active / paused / all
	Limit  int
	Offset int
}

// SeedPreview 建档/加出场前的一次预览行。
type SeedPreview struct {
	targetRevision  string
	snapshot        string
	source          string
	SourceVersion   string `json:"source_version,omitempty"`
	SamplesDeferred bool   `json:"samples_deferred,omitempty"`
	Revision        string `json:"revision"`
	EpisodeID       uint   `json:"episode_id"`
	PersonID        uint   `json:"person_id"`

	EpisodeTitle      string   `json:"episode_title"`
	PodcastTitle      string   `json:"podcast_title"`
	PublishedAt       string   `json:"published_at"`
	PersonName        string   `json:"person_name"`
	Aliases           []string `json:"aliases,omitempty"`
	Role              string   `json:"role"`
	IdentityConfirmed bool     `json:"identity_confirmed,omitempty"`
	IdentityNote      string   `json:"identity_note"`

	// OK 该出场是否可直接建档（人物已确认且未被排除）。
	OK bool `json:"ok"`
	// Reason 不可直接建档时的引导说明（person_pending / not_participant / excluded / episode_missing）。
	Reason string `json:"reason,omitempty"`

	// Speech 样本与数量（仅确认人物提供）。
	ConfirmedSpeech int            `json:"confirmed_speech"`
	PendingSpeech   int            `json:"pending_speech"`
	Samples         []SpeechSample `json:"samples,omitempty"`

	// Holder 已持有该（单集,人物）出场的生效档案；nil 表示未被任何档案关联。
	Holder *ExpertRef `json:"holder,omitempty"`
}

// SpeechSample 一段可回跳的可靠发言样本。
type SpeechSample struct {
	Speaker       string `json:"speaker,omitempty"`
	Caution       string `json:"caution,omitempty"`
	FragmentOrder int    `json:"fragment_order"`
	StartMS       int64  `json:"start_ms"`
	Text          string `json:"text"`
	SourceVersion string `json:"source_version"`
}

// ExpertRef 档案引用（预览与冲突提示用）。
type ExpertRef struct {
	ID          uint   `json:"id"`
	DisplayName string `json:"display_name"`
	Affiliation string `json:"affiliation,omitempty"`
}

// ExpertList 列表结果。
type ExpertList struct {
	TopicCounts map[string]int   `json:"topic_counts,omitempty"`
	Items       []ExpertListItem `json:"items"`
	Total       int64            `json:"total"`
}

// ExpertListItem 列表行。
type ExpertListItem struct {
	LatestView         string    `json:"latest_view,omitempty"`
	LatestDate         string    `json:"latest_date,omitempty"`
	Topics             []string  `json:"topics"`
	ReviewCount        int64     `json:"review_count"`
	ValidCount         int64     `json:"valid_count"`
	CompletedCount     int       `json:"completed_count"`
	LastExtraction     string    `json:"last_extraction"`
	ID                 uint      `json:"id"`
	DisplayName        string    `json:"display_name"`
	Affiliation        string    `json:"affiliation"`
	DisambiguationNote string    `json:"disambiguation_note"`
	Aliases            []string  `json:"aliases"`
	Status             string    `json:"status"`
	EpisodeCount       int64     `json:"episode_count"`
	CreatedAt          time.Time `json:"created_at"`
	UpdatedAt          time.Time `json:"updated_at"`
}

// 出场有效性：有效性按当前事实实时判定，不落库为准。
const (
	// AppearanceValidityValid 人物确认、未排除、单集可用；样本按当前可靠发言提供。
	AppearanceValidityValid = "valid"
	// AppearanceValidityVersionDrifted 人物仍确认，但当前来源版本已不同于链接时版本。
	AppearanceValidityVersionDrifted = "version_drifted"
	// AppearanceValidityAttributionChanged 人物确认已失效（改判/待核对）。
	AppearanceValidityAttributionChanged = "attribution_changed"
	// AppearanceValidityExcluded 人物在该单集被排除。
	AppearanceValidityExcluded = "excluded"
	// AppearanceValidityEpisodeDeleted 单集或节目已删除。
	AppearanceValidityEpisodeDeleted = "episode_deleted"
)

// AppearanceView 详情页的一行出场。
type AppearanceView struct {
	ID        uint `json:"id"`
	ExpertID  uint `json:"expert_id"`
	EpisodeID uint `json:"episode_id"`
	PersonID  uint `json:"person_id"`

	PersonName    string `json:"person_name"`
	Role          string `json:"role"`
	Basis         string `json:"basis"`
	Status        string `json:"status"`
	AddedVia      string `json:"added_via"`
	SourceVersion string `json:"source_version"`

	EpisodeTitle string `json:"episode_title"`
	PodcastID    uint   `json:"podcast_id"`
	PodcastTitle string `json:"podcast_title"`
	PublishedAt  string `json:"published_at"`

	// Validity 实时判定结果（见 AppearanceValidity* 常量）。
	Validity string `json:"validity"`
	// Valid 为 false 时旧证据不可用，样本为空。
	Valid bool `json:"valid"`
	// ValidityReason 面向用户的失效说明。
	ValidityReason string `json:"validity_reason,omitempty"`

	ConfirmedSpeech int            `json:"confirmed_speech"`
	PendingSpeech   int            `json:"pending_speech"`
	Samples         []SpeechSample `json:"samples,omitempty"`
}

// ExpertDetail 详情。
type ExpertDetail struct {
	ID                 uint             `json:"id"`
	DisplayName        string           `json:"display_name"`
	Affiliation        string           `json:"affiliation"`
	DisambiguationNote string           `json:"disambiguation_note"`
	Aliases            []string         `json:"aliases"`
	Status             string           `json:"status"`
	Appearances        []AppearanceView `json:"appearances"`
	Stats              ExpertStats      `json:"stats"`
	CreatedAt          time.Time        `json:"created_at"`
	UpdatedAt          time.Time        `json:"updated_at"`
}

// ExpertStats 覆盖统计。
type ExpertStats struct {
	PendingCount     int64 `json:"pending_count"`
	EpisodeCount     int64 `json:"episode_count"`
	ValidCount       int64 `json:"valid_count"`
	NeedsReviewCount int64 `json:"needs_review_count"`
}

// MergePreview 合并预览：展示两个档案合并后的具体变化。
type MergePreview struct {
	Target ExpertRef `json:"target"`
	Source ExpertRef `json:"source"`

	// Move 出场将移动到目标档案（目标没有该配对）。
	Move []SeedPreview `json:"move"`
	// Duplicated 配对已在目标档案存在，合并时保留目标、丢弃来源重复行。
	Duplicated []SeedPreview `json:"duplicated"`
	// Aliases 合并后目标档案的别名（并集预览）。
	Aliases []string `json:"aliases"`
	// NameConflict 来源展示名与目标不同，合并后来源名并入别名。
	NameConflict bool `json:"name_conflict"`
	// SourceOps 来源档案既有变更条数（合并后可在目标台账追溯）。
	SourceOps int64 `json:"source_ops"`
}

// SplitPreview 拆分预览。
type SplitPreview struct {
	Source ExpertRef `json:"source"`
	// Target 拆分目标（existing 时给出；new 时为空）。
	Target *ExpertRef `json:"target,omitempty"`
	// NewExpert 拟新建档案的资料。
	NewExpert *CreateRequest `json:"new_expert,omitempty"`
	// Move 将移动的出场预览。
	Move []SeedPreview `json:"move"`
	// CreateTarget 是否会新建档案。
	CreateTarget bool `json:"create_target"`
}

// OperationView 台账行。
type OperationView struct {
	ID        uint       `json:"id"`
	Kind      string     `json:"kind"`
	Summary   string     `json:"summary"`
	CreatedAt time.Time  `json:"created_at"`
	UndoneAt  *time.Time `json:"undone_at,omitempty"`
	Undoable  bool       `json:"undoable"`
}

// UndoPreview 撤销预览：说明将撤销哪一步、影响什么。
type UndoPreview struct {
	Blocked bool `json:"blocked,omitempty"`
	// Operation 将撤销的最近一条未撤销变更；nil 表示无可撤销。
	Operation *OperationView `json:"operation,omitempty"`
	// Effect 面向用户的撤销效果说明。
	Effect string `json:"effect,omitempty"`
	// AppearanceIDs 撤销影响的出场行。
	AppearanceIDs []uint `json:"appearance_ids,omitempty"`
}

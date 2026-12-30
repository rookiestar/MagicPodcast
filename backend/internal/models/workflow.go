package models

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/robfig/cron/v3"
	"gorm.io/gorm"
)

// WorkflowScopeType 工作流范围类型
type WorkflowScopeType string

const (
	ScopeTypeSpecificPodcasts WorkflowScopeType = "specific_podcasts" // 指定节目
	ScopeTypeAllSubscribed    WorkflowScopeType = "all_subscribed"    // 全部订阅
	ScopeTypeCustomSources    WorkflowScopeType = "custom_sources"    // 自定义源
)

// WorkflowStatus 工作流状态
type WorkflowStatus string

const (
	WorkflowStatusEnabled  WorkflowStatus = "enabled"
	WorkflowStatusDisabled WorkflowStatus = "disabled"
)

// ScopeConfig 范围配置
type ScopeConfig struct {
	PodcastIDs []int    `json:"podcast_ids,omitempty"` // 指定节目的ID列表
	CustomURLs []string `json:"custom_urls,omitempty"` // 自定义RSS源URL列表
}

// Scan 实现 sql.Scanner 接口
func (s *ScopeConfig) Scan(value interface{}) error {
	if value == nil {
		return nil
	}

	var bytes []byte
	switch v := value.(type) {
	case []byte:
		bytes = v
	case string:
		bytes = []byte(v)
	default:
		return fmt.Errorf("unsupported type for ScopeConfig.Scan: %T", value)
	}

	return json.Unmarshal(bytes, s)
}

// Value 实现 driver.Valuer 接口
func (s ScopeConfig) Value() (driver.Value, error) {
	if len(s.PodcastIDs) == 0 && len(s.CustomURLs) == 0 {
		return nil, nil
	}
	return json.Marshal(s)
}

// RulesConfig 规则配置
type RulesConfig struct {
	TimeRange     int    `json:"time_range,omitempty"`      // 时间范围（天），0表示不限制，-1表示"自上次更新"
	TimeRangeMode string `json:"time_range_mode,omitempty"` // "days" | "since_last_update" | "all_time"
	MinDuration   int    `json:"min_duration,omitempty"`    // 最小时长（秒），0表示不限制
	MaxResults    int    `json:"max_results,omitempty"`     // 最大结果数，0表示不限制
	Keywords      string `json:"keywords,omitempty"`        // 关键词过滤（逗号分隔）
	ExcludeWords  string `json:"exclude_words,omitempty"`   // 排除词（逗号分隔）

	// LLM智能摘要配置
	LLMEnabled     bool    `json:"llm_enabled,omitempty"`      // 是否启用LLM摘要
	LLMMaxEpisodes int     `json:"llm_max_episodes,omitempty"` // 单次摘要最大单集数，默认20
	LLMModel       string  `json:"llm_model,omitempty"`        // 模型名称（可选，覆盖默认配置）
	LLMTemperature float64 `json:"llm_temperature,omitempty"`  // 温度参数（0.0-1.0，默认0.7）
	LLMMaxTokens   int     `json:"llm_max_tokens,omitempty"`   // 最大生成token数；留空使用全局LLM配置
	LLMUserPrompt  string  `json:"llm_user_prompt,omitempty"`  // 用户提示词模板（可选，留空使用默认）
}

// Scan 实现 sql.Scanner 接口
func (r *RulesConfig) Scan(value interface{}) error {
	if value == nil {
		return nil
	}

	var bytes []byte
	switch v := value.(type) {
	case []byte:
		bytes = v
	case string:
		bytes = []byte(v)
	default:
		return fmt.Errorf("unsupported type for RulesConfig.Scan: %T", value)
	}

	return json.Unmarshal(bytes, r)
}

// Value 实现 driver.Valuer 接口
func (r RulesConfig) Value() (driver.Value, error) {
	return json.Marshal(r)
}

// HomepageReportType is the report cycle shown on the homepage (#89/#90).
type HomepageReportType string

const (
	HomepageReportTypeDaily  HomepageReportType = "daily"
	HomepageReportTypeWeekly HomepageReportType = "weekly"
	HomepageReportTypeCustom HomepageReportType = "custom"
)

// IsValidHomepageReportType reports whether value is a supported publish type.
func IsValidHomepageReportType(value string) bool {
	switch HomepageReportType(value) {
	case HomepageReportTypeDaily, HomepageReportTypeWeekly, HomepageReportTypeCustom:
		return true
	default:
		return false
	}
}

// InferHomepageReportType derives the report cycle from a workflow's cron
// schedule. The schedule describes trigger cadence; RulesConfig.TimeRange is
// the content coverage window and is intentionally not used here.
func InferHomepageReportType(schedule string) HomepageReportType {
	if err := ValidateCron(schedule); err != nil {
		return HomepageReportTypeCustom
	}
	parts := strings.Fields(schedule)
	if len(parts) == 5 {
		parts = append([]string{"0"}, parts...)
	}
	if len(parts) != 6 {
		return HomepageReportTypeCustom
	}

	dayOfMonth, month, dayOfWeek := parts[3], parts[4], parts[5]
	if dayOfMonth == "*" && month == "*" {
		if dayOfWeek == "*" {
			return HomepageReportTypeDaily
		}
		if isSingleCronWeekday(dayOfWeek) {
			return HomepageReportTypeWeekly
		}
	}
	return HomepageReportTypeCustom
}

func isSingleCronWeekday(value string) bool {
	switch strings.ToUpper(strings.TrimSpace(value)) {
	case "SUN", "MON", "TUE", "WED", "THU", "FRI", "SAT":
		return true
	}
	day, err := strconv.Atoi(strings.TrimSpace(value))
	return err == nil && day >= 0 && day <= 7
}

// Workflow 工作流模型
type Workflow struct {
	ScheduleSince *time.Time `json:"-"`
	BaseModel

	Name        string            `gorm:"size:200;not null" json:"name"`
	Description string            `gorm:"size:1000" json:"description"`
	Schedule    string            `gorm:"size:100;not null" json:"schedule"` // cron表达式
	ScopeType   WorkflowScopeType `gorm:"size:50;not null;index" json:"scope_type"`
	ScopeConfig ScopeConfig       `gorm:"type:json" json:"scope_config"`
	RulesConfig RulesConfig       `gorm:"type:json" json:"rules_config"`
	IsEnabled   bool              `gorm:"index;not null" json:"is_enabled"`
	// PublishToHomepage is retained for API and database compatibility. New
	// reports are published automatically; homepage listing no longer treats
	// this legacy flag as an opt-in gate.
	PublishToHomepage bool `gorm:"not null;default:false;index" json:"publish_to_homepage"`
	// ReportType is retained as a compatibility snapshot. New reports derive it
	// from Schedule and may also be "custom"; homepage reads can recalculate it
	// from the current schedule to repair legacy manual values.
	ReportType string `gorm:"size:20;not null;default:''" json:"report_type"`
	LastJobID  *uint  `gorm:"index" json:"last_job_id,omitempty"`
	LastJob    *Job   `gorm:"-" json:"last_job,omitempty"` // 不自动迁移，通过关联查询加载
	Jobs       []Job  `gorm:"foreignKey:WorkflowID" json:"jobs,omitempty"`

	// 调度状态持久化字段（新增）
	LastExecutionAt *time.Time `gorm:"index" json:"last_execution_at,omitempty"` // 上次执行时间
	NextRunAt       *time.Time `gorm:"index" json:"next_run_at,omitempty"`       // 下次执行时间
}

// TableName 指定表名
func (Workflow) TableName() string {
	return "workflows"
}

// JobStatus 任务状态
type JobStatus string

const (
	JobStatusPending JobStatus = "pending"
	JobStatusRunning JobStatus = "running"
	// JobStatusFinalizing means fetch is done and the single report is being
	// persisted; the per-workflow execution lock stays held (#35/#38).
	JobStatusFinalizing JobStatus = "finalizing"
	JobStatusCompleted  JobStatus = "completed"
	// JobStatusPartial means the 10-minute batch finished with a mix of
	// successful and failed Feed outcomes (#35/#36/#44).
	JobStatusPartial   JobStatus = "partial"
	JobStatusFailed    JobStatus = "failed"
	JobStatusCancelled JobStatus = "cancelled"
)

// ActiveJobStatuses are non-terminal statuses that occupy the single-active-job
// slot for a workflow.
var ActiveJobStatuses = []JobStatus{
	JobStatusPending,
	JobStatusRunning,
	JobStatusFinalizing,
}

// ActiveJobUniqueIndexSQL is the SQLite-enforced single-active-Job invariant.
// Terminal Jobs remain unrestricted.
const ActiveJobUniqueIndexSQL = `CREATE UNIQUE INDEX IF NOT EXISTS idx_jobs_one_active_per_workflow
ON jobs(workflow_id)
WHERE deleted_at IS NULL AND status IN ('pending', 'running', 'finalizing')`

// IsActiveJobStatus reports whether status still holds the workflow execution lock.
func IsActiveJobStatus(status JobStatus) bool {
	switch status {
	case JobStatusPending, JobStatusRunning, JobStatusFinalizing:
		return true
	default:
		return false
	}
}

// Job 任务模型（工作流的单次执行）
// MailStatus records only the transport outcome. Acceptance does not prove inbox delivery.
type MailStatus string

const (
	MailUnconfirmed MailStatus = "unconfirmed"
	MailAccepted    MailStatus = "accepted"
	MailRejected    MailStatus = "rejected"
	MailNotSent     MailStatus = "not_sent"
)

// JobTiming contains elapsed milliseconds and the optional mail outcome. Parallel podcasts report maxima,
// never a sum. Missing measurements are distinct from a measured zero.
type JobTiming struct {
	MailStatus MailStatus `json:"mail_status,omitempty"`
	Fetch      *int64     `json:"fetch,omitempty"`
	Store      *int64     `json:"store,omitempty"`
	Report     *int64     `json:"report,omitempty"`
	Summary    *int64     `json:"summary,omitempty"`
	Mail       *int64     `json:"mail,omitempty"`
}
type SelectionTarget struct {
	Identity string     `json:"identity"`
	Since    *time.Time `json:"since"`
}

// A nil selection means this job predates the snapshot. An empty Rules
// object explicitly permits all episodes within the recorded window.
type JobSelection struct {
	Rules   RulesConfig              `json:"rules"`
	Mode    string                   `json:"mode"`
	From    time.Time                `json:"from"`
	Until   time.Time                `json:"until"`
	Order   string                   `json:"order"`
	Targets map[uint]SelectionTarget `json:"targets"`
}

type Job struct {
	Selection *JobSelection `gorm:"serializer:json;type:text" json:"-"`
	Timing    *JobTiming    `gorm:"serializer:json;type:text" json:"timing,omitempty"`
	PlannedAt *time.Time    `json:"planned_at,omitempty"`
	BaseModel
	gorm.DeletedAt `gorm:"index" json:"-"`

	WorkflowID        uint       `gorm:"index;not null" json:"workflow_id"`
	Workflow          Workflow   `gorm:"foreignKey:WorkflowID" json:"workflow,omitempty"`
	Status            JobStatus  `gorm:"size:20;index;not null" json:"status"`
	StartTime         *time.Time `json:"start_time,omitempty"`
	EndTime           *time.Time `json:"end_time,omitempty"`
	PodcastsProcessed int        `gorm:"default:0" json:"podcasts_processed"`
	EpisodesFound     int        `gorm:"default:0" json:"episodes_found"`
	EpisodesCreated   int        `gorm:"default:0" json:"episodes_created"`
	EpisodesMatched   int        `gorm:"default:0" json:"episodes_matched"`
	ErrorCount        int        `gorm:"default:0" json:"error_count"`
	TriggeredBy       string     `gorm:"size:50;default:cron" json:"triggered_by"` // cron/manual
	// CompensationOfJobID links a compensation batch to the partial Job it retries (#40).
	CompensationOfJobID *uint `gorm:"index" json:"compensation_of_job_id,omitempty"`
	// CompensatedByJobID is set on the original partial Job when a compensation Job is created.
	CompensatedByJobID *uint          `gorm:"index" json:"compensated_by_job_id,omitempty"`
	Executions         []JobExecution `gorm:"foreignKey:JobID" json:"executions,omitempty"`
}

// TableName 指定表名
func (Job) TableName() string {
	return "jobs"
}

// ExecutionStatus 执行状态
type ExecutionStatus string

const (
	ExecutionStatusPending ExecutionStatus = "pending"
	ExecutionStatusRunning ExecutionStatus = "running"
	ExecutionStatusSuccess ExecutionStatus = "success"
	ExecutionStatusFailed  ExecutionStatus = "failed"
	ExecutionStatusSkipped ExecutionStatus = "skipped"
)

// JobExecution 任务执行详情（单个节目的处理结果）
type JobExecution struct {
	StoreMs *int64 `gorm:"-" json:"-"`
	BaseModel

	JobID           uint            `gorm:"index;not null" json:"job_id"`
	Job             Job             `gorm:"-" json:"job,omitempty"` // 不持久化到数据库
	PodcastID       *uint           `gorm:"index" json:"podcast_id,omitempty"`
	Podcast         Podcast         `gorm:"-" json:"podcast,omitempty"` // 不持久化到数据库
	PodcastTitle    string          `gorm:"size:500" json:"podcast_title,omitempty"`
	PodcastFeedURL  string          `gorm:"size:1000" json:"podcast_feed_url,omitempty"`
	Status          ExecutionStatus `gorm:"size:20;not null" json:"status"`
	EpisodesFound   int             `gorm:"default:0" json:"episodes_found"`
	EpisodesCreated int             `gorm:"default:0" json:"episodes_created"`
	EpisodesMatched int             `gorm:"default:0" json:"episodes_matched"`
	ErrorMessage    string          `gorm:"type:text" json:"error_message,omitempty"`
	LogInfo         string          `gorm:"type:text" json:"log_info,omitempty"`
	ProcessingTime  int             `gorm:"default:0" json:"processing_time"` // 毫秒

	// Feed access observability. These fields contain bounded metadata only;
	// response bodies, cookies, credentials, and arbitrary headers are never
	// persisted.
	FeedHTTPStatus           *int       `gorm:"column:feed_http_status" json:"feed_http_status"`
	FeedErrorCategory        string     `gorm:"size:40;not null;default:not_observed" json:"feed_error_category"`
	FeedTargetDomain         string     `gorm:"size:255;not null;default:''" json:"feed_target_domain"`
	FeedResponseTimeMs       int        `gorm:"not null;default:0" json:"feed_response_time_ms"`
	FeedRetryAfter           string     `gorm:"size:128;not null;default:''" json:"feed_retry_after"`
	FeedETag                 string     `gorm:"column:feed_etag;size:512;not null;default:''" json:"feed_etag"`
	FeedLastModified         string     `gorm:"size:128;not null;default:''" json:"feed_last_modified"`
	FeedCacheControl         string     `gorm:"size:512;not null;default:''" json:"feed_cache_control"`
	FeedExpires              string     `gorm:"size:128;not null;default:''" json:"feed_expires"`
	FeedAge                  string     `gorm:"size:64;not null;default:''" json:"feed_age"`
	FeedResponseBytes        int64      `gorm:"not null;default:0" json:"feed_response_bytes"`
	FeedSourceType           string     `gorm:"size:32;not null;default:unknown" json:"feed_source_type"`
	FeedSourceURL            string     `gorm:"size:1000;not null;default:''" json:"feed_source_url"`
	FeedIdentityVerification string     `gorm:"size:80;not null;default:not_checked" json:"feed_identity_verification"`
	FeedCacheStatus          string     `gorm:"size:32;not null;default:not_used" json:"feed_cache_status"`
	FeedFreshness            string     `gorm:"size:32;not null;default:unknown" json:"feed_freshness"`
	FeedEgressID             string     `gorm:"size:64;not null;default:unknown" json:"feed_egress_id"`
	FeedSnapshotRetrievedAt  *time.Time `gorm:"column:feed_snapshot_retrieved_at" json:"feed_snapshot_retrieved_at,omitempty"`
	FeedCircuitState         string     `gorm:"size:32;not null;default:not_used" json:"feed_circuit_state"`
	// FeedFailurePhase is the connection stage from AccessOutcome (dns/connect/
	// tls/response_header/body_read). Bounded label only; never request bodies.
	FeedFailurePhase string `gorm:"size:40;not null;default:''" json:"feed_failure_phase"`
	// User-Agent recovery metadata is copied from a claimed probe/recovery
	// outcome. It contains only bounded state, result and operator timestamps.
	FeedUserAgentGateState   string     `gorm:"column:feed_user_agent_gate_state;size:32;not null;default:''" json:"feed_user_agent_gate_state,omitempty"`
	FeedUserAgentProbeResult string     `gorm:"column:feed_user_agent_probe_result;size:40;not null;default:''" json:"feed_user_agent_probe_result,omitempty"`
	FeedUserAgentApprovedBy  string     `gorm:"column:feed_user_agent_approved_by;size:128;not null;default:''" json:"feed_user_agent_approved_by,omitempty"`
	FeedUserAgentApprovedAt  *time.Time `gorm:"column:feed_user_agent_approved_at" json:"feed_user_agent_approved_at,omitempty"`
	FeedUserAgentLastProbeAt *time.Time `gorm:"column:feed_user_agent_last_probe_at" json:"feed_user_agent_last_probe_at,omitempty"`
}

// TableName 指定表名
func (JobExecution) TableName() string {
	return "job_executions"
}

// ReportEpisode is one structured episode carried by a workflow report.
// Homepage expand/shortlist actions must use EpisodeID — never Markdown heuristics (#89/#90/#93).
type ReportEpisode struct {
	EpisodeID       uint   `json:"episode_id"`
	Order           int    `json:"order"`
	PodcastID       uint   `json:"podcast_id"`
	PodcastTitle    string `json:"podcast_title"`
	PodcastCoverURL string `json:"podcast_cover_url,omitempty"`
	EpisodeTitle    string `json:"episode_title"`
	EpisodeNo       string `json:"episode_no,omitempty"`
	Duration        int    `json:"duration,omitempty"`
	PublishedDate   string `json:"published_date,omitempty"`
	ImageURL        string `json:"image_url,omitempty"`
	Link            string `json:"link,omitempty"`
	// Recommendation is report-authored listening rationale for this episode.
	// It must never be filled from ordinary Show Notes (#93).
	Recommendation string `json:"recommendation,omitempty"`
	// Context is program context (e.g. Show Notes excerpt) from the same run.
	Context string `json:"context,omitempty"`
	// Excerpt is a legacy alias retained for older rows; readers prefer Context.
	Excerpt string `json:"excerpt,omitempty"`
}

// ReportEpisodeContext limits the Show Notes excerpt without folding its lines.
func ReportEpisodeContext(notes string) string {
	notes = strings.ReplaceAll(strings.ReplaceAll(notes, "\r\n", "\n"), "\r", "\n")
	return truncateReportEpisodeContext(strings.TrimSpace(notes))
}

// LegacyReportEpisodeContext reproduces the whitespace folding used by old reports.
func LegacyReportEpisodeContext(notes string) string {
	return truncateReportEpisodeContext(strings.Join(strings.Fields(notes), " "))
}

func truncateReportEpisodeContext(notes string) string {
	const maxRunes = 280
	runes := []rune(notes)
	if len(runes) <= maxRunes {
		return notes
	}
	return string(runes[:maxRunes]) + "…"
}

// ReportEpisodeList is a JSON column of structured report episodes.
type ReportEpisodeList []ReportEpisode

// Scan implements sql.Scanner.
func (list *ReportEpisodeList) Scan(value interface{}) error {
	if value == nil {
		*list = nil
		return nil
	}
	var bytes []byte
	switch v := value.(type) {
	case []byte:
		bytes = v
	case string:
		bytes = []byte(v)
	default:
		return fmt.Errorf("unsupported type for ReportEpisodeList.Scan: %T", value)
	}
	if len(bytes) == 0 {
		*list = nil
		return nil
	}
	return json.Unmarshal(bytes, list)
}

// Value implements driver.Valuer.
func (list ReportEpisodeList) Value() (driver.Value, error) {
	if len(list) == 0 {
		return nil, nil
	}
	return json.Marshal(list)
}

// ValidEpisodes returns only items with a real episode identity, preserving order.
func (list ReportEpisodeList) ValidEpisodes() ReportEpisodeList {
	if len(list) == 0 {
		return nil
	}
	out := make(ReportEpisodeList, 0, len(list))
	for _, item := range list {
		if item.EpisodeID == 0 {
			continue
		}
		out = append(out, item)
	}
	return out
}

// Report 工作流执行报告
type Report struct {
	LLMAttemptTokens int `json:"llm_attempt_tokens,omitempty"`
	BaseModel

	JobID uint `gorm:"not null;uniqueIndex" json:"job_id"` // 关联的Job（一对一）
	Job   Job  `gorm:"-" json:"job,omitempty"`             // 关联的Job（不持久化）

	Title   string `gorm:"size:255;not null" json:"title"`    // 报告标题
	Content string `gorm:"type:text;not null" json:"content"` // Markdown内容
	Summary string `gorm:"type:text" json:"summary"`          // 简要摘要

	// 统计字段
	EpisodesCount int `gorm:"default:0" json:"episodes_count"` // 包含的episode数
	PodcastsCount int `gorm:"default:0" json:"podcasts_count"` // 包含的podcast数
	MatchedCount  int `gorm:"default:0" json:"matched_count"`  // 匹配的单集数

	// 时间范围信息
	TimeRangeStart time.Time `json:"time_range_start"`               // 扫描时间范围起始时间
	TimeRangeEnd   time.Time `json:"time_range_end"`                 // 扫描时间范围结束时间
	TimeRangeMode  string    `gorm:"size:20" json:"time_range_mode"` // daily | manual

	GeneratedAt time.Time `gorm:"not null" json:"generated_at"`             // 生成时间
	Format      string    `gorm:"size:20;default:'markdown'" json:"format"` // 报告格式
	FileSize    int       `gorm:"default:0" json:"file_size"`               // 内容大小（字节）

	// SelectedAt is the moment this report's episode selection query ran.
	// Late-arrival eligibility compares episode ingestion time against it
	// (#756 §01): episodes committed after selection belong to the next round
	// even when they land before the report row is persisted. Legacy rows keep
	// NULL and fall back to GeneratedAt.
	SelectedAt *time.Time `json:"selected_at,omitempty"`

	// Legacy homepage compatibility fields captured at generation time (#90).
	// Homepage eligibility is resolved from Job status and structured episodes;
	// the legacy publish flag is no longer an opt-in gate.
	PublishToHomepage  bool              `gorm:"not null;default:false;index" json:"publish_to_homepage"`
	ReportType         string            `gorm:"size:20;not null;default:''" json:"report_type"`
	WorkflowName       string            `gorm:"size:200;not null;default:''" json:"workflow_name"`
	StructuredEpisodes ReportEpisodeList `gorm:"type:json" json:"structured_episodes,omitempty"`

	// LLM相关字段
	LLMSummary    string `gorm:"type:text" json:"llm_summary,omitempty"`     // LLM生成的摘要
	LLMModelUsed  string `gorm:"size:100" json:"llm_model_used,omitempty"`   // 使用的LLM模型
	LLMTokensUsed int    `gorm:"default:0" json:"llm_tokens_used,omitempty"` // 消耗的token数
	LLMError      string `gorm:"type:text" json:"llm_error,omitempty"`       // LLM调用错误信息（如果有）

	// 摘要可恢复性事实（#756 §02）。ErrorKind 区分临时失败/限流/截断/鉴权/
	// 额度/内容拒绝；Coverage 分母为实际报告条目数，covered 为摘要实际覆盖
	// 数（由采样与剔除事实计算，不靠文本猜测）；Attempt 标记一次在途生成，
	// 进程中断后保留为「结果待核实」，不自动重发。
	LLMErrorKind        string     `gorm:"size:32;not null;default:''" json:"llm_error_kind,omitempty"`
	LLMSummaryTotal     int        `gorm:"not null;default:0" json:"llm_summary_total"`
	LLMSummaryCovered   int        `gorm:"not null;default:0" json:"llm_summary_covered"`
	LLMCoverageLimited  string     `gorm:"size:32;not null;default:''" json:"llm_coverage_limited,omitempty"`
	LLMAttempts         int        `gorm:"not null;default:0" json:"llm_attempts"`
	LLMAttemptStartedAt *time.Time `json:"llm_attempt_started_at,omitempty"`
	LLMAttemptInstance  string     `gorm:"size:64;not null;default:''" json:"llm_attempt_instance,omitempty"`
}

// TableName 指定表名
func (Report) TableName() string {
	return "reports"
}

// JSONMap 用于存储 JSON 数据的 map 类型
type JSONMap map[string]interface{}

// Scan 实现 sql.Scanner 接口
func (j *JSONMap) Scan(value interface{}) error {
	if value == nil {
		*j = make(JSONMap)
		return nil
	}
	bytes, ok := value.([]byte)
	if !ok {
		return nil
	}
	return json.Unmarshal(bytes, j)
}

// Value 实现 driver.Valuer 接口
func (j JSONMap) Value() (driver.Value, error) {
	if len(j) == 0 {
		return nil, nil
	}
	return json.Marshal(j)
}

// ValidateCron 验证Cron表达式是否有效（支持5位和6位表达式）
func ValidateCron(schedule string) error {
	if schedule == "" {
		return fmt.Errorf("cron表达式不能为空")
	}

	parts := strings.Fields(schedule)

	// 支持5位和6位表达式
	if len(parts) != 5 && len(parts) != 6 {
		return fmt.Errorf("无效的cron表达式: expected exactly 6 fields, found %d: [%s]", len(parts), schedule)
	}

	// 如果是5位表达式，转换为6位后再验证
	validateSchedule := schedule
	if len(parts) == 5 {
		validateSchedule = "0 " + schedule
	}

	// 使用robfig/cron解析器验证
	// 支持6位表达式（秒 分 时 日 月 周）
	parser := cron.NewParser(cron.Second | cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)
	_, err := parser.Parse(validateSchedule)
	if err != nil {
		return fmt.Errorf("无效的cron表达式: %w", err)
	}

	return nil
}

// BeforeSave GORM hook - 保存前验证
func (w *Workflow) BeforeSave(tx *gorm.DB) error {
	// 如果有schedule，验证cron表达式
	if w.Schedule != "" {
		if err := ValidateCron(w.Schedule); err != nil {
			return err
		}
	}
	return nil
}

// GetNextRunTime 获取下次执行时间（支持5位和6位表达式）
func (w *Workflow) GetNextRunTime() (time.Time, error) {
	if w.Schedule == "" {
		return time.Time{}, fmt.Errorf("未配置schedule")
	}

	// 如果是5位表达式，转换为6位
	scheduleStr := w.Schedule
	parts := strings.Fields(scheduleStr)
	if len(parts) == 5 {
		scheduleStr = "0 " + scheduleStr
	}

	parser := cron.NewParser(cron.Second | cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)
	schedule, err := parser.Parse(scheduleStr)
	if err != nil {
		return time.Time{}, err
	}

	// 使用本地时间计算下次执行时间
	now := time.Now()
	nextRun := schedule.Next(now)

	return nextRun, nil
}

// GetScheduleDescription 获取Cron表达式的可读描述
func (w *Workflow) GetScheduleDescription() string {
	if w.Schedule == "" {
		return "未配置"
	}

	parts := strings.Fields(w.Schedule)
	if len(parts) != 6 {
		return "格式错误"
	}

	// 简化版描述生成
	sec := parts[0]
	min := parts[1]
	hour := parts[2]
	day := parts[3]
	month := parts[4]
	dow := parts[5]

	var desc strings.Builder

	// 处理常见模式
	if sec == "0" && min == "0" && hour != "*" {
		desc.WriteString(fmt.Sprintf("每天 %s 点", hour))
		if min == "0" && hour == "*" {
			desc.WriteString("每小时")
		}
	} else if sec == "0" && min == "0" && hour == "*" && day == "*" && month == "*" && dow == "*" {
		desc.WriteString("每小时")
	} else if sec == "0" && min == "0" && hour == "*" && day == "*" && month == "*" && dow != "*" {
		desc.WriteString(fmt.Sprintf("每周 %s", dow))
	} else {
		desc.WriteString(w.Schedule)
	}

	return desc.String()
}

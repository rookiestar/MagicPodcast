package models

import "time"

// 同步批量任务状态（#603 T5）。互斥：排队 → 执行 →（取消中 →）已取消 /
// 部分完成 / 失败 / 完成。取消与失败保留已提交内容，不自动复活。
const (
	SyncBatchStatusQueued     = "queued"
	SyncBatchStatusRunning    = "running"
	SyncBatchStatusCancelling = "cancelling"
	SyncBatchStatusCancelled  = "cancelled"
	SyncBatchStatusPartial    = "partial"
	SyncBatchStatusFailed     = "failed"
	SyncBatchStatusCompleted  = "completed"

	SyncBatchKindSubscriptions = "subscriptions"

	SyncBatchTriggerManual = "manual"
	SyncBatchTriggerSSE    = "sse"
)

// SyncBatchTask 持久化的「同步已关注节目」批量任务（#603）。
// 一行代表一次批次：启动入口快速返回任务标识，进度与逐档结果可查询，
// 服务重启后由任务管理器恢复，取消与重试只作用于未完成范围。
type SyncBatchTask struct {
	ID     uint   `gorm:"primaryKey" json:"id"`
	Kind   string `gorm:"size:32;index:idx_sync_batch_kind_status" json:"kind"`
	Status string `gorm:"size:16;index:idx_sync_batch_kind_status" json:"status"`
	Trigger string `gorm:"size:16" json:"trigger"`

	// 范围与互斥节目档位（合计 = TotalPodcasts；未完成 = Total - 已分档）。
	TotalPodcasts    int `json:"total_podcasts"`
	SuccessPodcasts  int `json:"success_podcasts"`
	FailedPodcasts   int `json:"failed_podcasts"`
	SkippedPodcasts  int `json:"skipped_podcasts"`
	NoUpdatePodcasts int `json:"no_update_podcasts"`
	// 本轮未派发的节目数（取消或服务重启遗留），保留在未完成口径里。
	PendingPodcasts int `json:"pending_podcasts"`

	// 单集互斥细分（沿用 #601 口径）。
	CreatedEpisodes   int `json:"created_episodes"`
	UpdatedEpisodes   int `json:"updated_episodes"`
	UnchangedEpisodes int `json:"unchanged_episodes"`
	ConflictEpisodes  int `json:"conflict_episodes"`
	SkippedEpisodes   int `json:"skipped_episodes"`
	EpisodeErrors     int `json:"episode_errors"`

	// 逐档进度 JSON：[{id,title,status,created,updated,errors}]。
	// status: pending/running/done/failed/skipped/no_update。
	PodcastProgress string `gorm:"type:text" json:"podcast_progress"`

	// 执行者标识：领取时写入，服务重启后旧执行者不能重复提交或覆盖新执行者。
	InstanceID string `gorm:"size:64;index" json:"instance_id"`
	CancelRequested bool `json:"cancel_requested"`

	BusinessStatus string `gorm:"size:16" json:"business_status"`
	ErrorMessage   string `gorm:"type:text" json:"error_message"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	StartedAt  *time.Time `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at"`
}

func (SyncBatchTask) TableName() string { return "sync_batch_tasks" }

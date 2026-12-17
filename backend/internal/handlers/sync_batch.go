package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"

	"magicpodcast/internal/logger"
	"magicpodcast/internal/middleware"
	"magicpodcast/internal/models"
	"magicpodcast/internal/sync"

	"github.com/gin-gonic/gin"
)

// SyncBatchHandler 持久批量同步任务的查询与操作入口（#603 T5）。
type SyncBatchHandler struct {
	manager *sync.SyncBatchManager
}

func NewSyncBatchHandler(manager *sync.SyncBatchManager) *SyncBatchHandler {
	return &SyncBatchHandler{manager: manager}
}

func parseSyncBatchID(c *gin.Context) (uint, bool) {
	raw := c.Param("id")
	id, err := strconv.ParseUint(raw, 10, 64)
	if err != nil || id == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false,
			"error": gin.H{"code": "INVALID_TASK_ID", "message": "任务 ID 无效"}})
		return 0, false
	}
	return uint(id), true
}

func serializeSyncBatchTask(task models.SyncBatchTask) gin.H {
	progress := []map[string]interface{}{}
	if task.PodcastProgress != "" {
		_ = json.Unmarshal([]byte(task.PodcastProgress), &progress)
	}
	return gin.H{
		"id":                 task.ID,
		"kind":               task.Kind,
		"status":             task.Status,
		"trigger":            task.Trigger,
		"business_status":    task.BusinessStatus,
		"total_podcasts":     task.TotalPodcasts,
		"success_podcasts":   task.SuccessPodcasts,
		"failed_podcasts":    task.FailedPodcasts,
		"skipped_podcasts":   task.SkippedPodcasts,
		"no_update_podcasts": task.NoUpdatePodcasts,
		"pending_podcasts":   task.PendingPodcasts,
		"created_episodes":   task.CreatedEpisodes,
		"updated_episodes":   task.UpdatedEpisodes,
		"unchanged_episodes": task.UnchangedEpisodes,
		"conflict_episodes":  task.ConflictEpisodes,
		"skipped_episodes":   task.SkippedEpisodes,
		"episode_errors":     task.EpisodeErrors,
		"podcast_progress":   progress,
		"error_message":      task.ErrorMessage,
		"cancel_requested":   task.CancelRequested,
		"created_at":         task.CreatedAt,
		"started_at":         task.StartedAt,
		"finished_at":        task.FinishedAt,
	}
}

// StartSyncSubscriptions 启动（或复用进行中的）订阅同步批量任务。
// 快速返回任务标识、范围与是否复用；结果经 GET 查询（#603）。
func (h *SyncBatchHandler) StartSyncSubscriptions(c *gin.Context) {
	trigger := models.SyncBatchTriggerManual
	if c.GetHeader("X-MagicPodcast-Sync-Entry") == "sse" {
		trigger = models.SyncBatchTriggerSSE
	}
	task, reused, err := h.manager.StartBatchTask(trigger)
	if err != nil {
		logger.Errorf("sync-batch: 启动失败: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"success": false,
			"error": gin.H{"code": "SYNC_BATCH_START_ERROR", "message": fmt.Sprintf("启动同步任务失败: %v", err)}})
		return
	}
	message := "同步任务已排队"
	if reused {
		message = "已有进行中的同步任务，已复用"
	}
	c.JSON(http.StatusOK, gin.H{
		"success":        true,
		"reused":         reused,
		"task_id":        task.ID,
		"status":         task.Status,
		"total_podcasts": task.TotalPodcasts,
		"message":        message,
		"data":           gin.H{"task": serializeSyncBatchTask(task)},
	})
}

// GetSyncBatchTask 查询指定批量任务（含逐档进度）。
func (h *SyncBatchHandler) GetSyncBatchTask(c *gin.Context) {
	id, ok := parseSyncBatchID(c)
	if !ok {
		return
	}
	task, err := h.manager.GetBatchTask(id)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"success": false,
			"error": gin.H{"code": "SYNC_BATCH_NOT_FOUND", "message": "同步批量任务不存在"}})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"task": serializeSyncBatchTask(task)}})
}

// GetLatestSyncBatchTask 查询最近一个订阅同步批量任务。
func (h *SyncBatchHandler) GetLatestSyncBatchTask(c *gin.Context) {
	task, err := h.manager.LatestBatchTask(models.SyncBatchKindSubscriptions)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"success": false,
			"error": gin.H{"code": "SYNC_BATCH_NOT_FOUND", "message": "尚无同步批量任务"}})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"task": serializeSyncBatchTask(task)}})
}

// CancelSyncBatchTask 取消批量任务（停止派发、保留已提交内容）。
func (h *SyncBatchHandler) CancelSyncBatchTask(c *gin.Context) {
	id, ok := parseSyncBatchID(c)
	if !ok {
		return
	}
	if err := h.manager.CancelBatchTask(id); err != nil {
		status := http.StatusInternalServerError
		code := "SYNC_BATCH_CANCEL_ERROR"
		if err == sync.ErrSyncBatchTaskNotFound {
			status = http.StatusNotFound
			code = "SYNC_BATCH_NOT_FOUND"
		} else if err == sync.ErrSyncBatchNotActive {
			status = http.StatusConflict
			code = "SYNC_BATCH_NOT_ACTIVE"
		}
		c.JSON(status, gin.H{"success": false,
			"error": gin.H{"code": code, "message": err.Error()}})
		return
	}
	task, err := h.manager.GetBatchTask(id)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{"success": true, "message": "取消请求已受理"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "取消请求已受理", "data": gin.H{"task": serializeSyncBatchTask(task)}})
}

// RetrySyncBatchTask 重试批量任务：只补未完成档，沿用 T3 对账口径。
func (h *SyncBatchHandler) RetrySyncBatchTask(c *gin.Context) {
	id, ok := parseSyncBatchID(c)
	if !ok {
		return
	}
	if err := h.manager.RetryBatchTask(id); err != nil {
		status := http.StatusInternalServerError
		code := "SYNC_BATCH_RETRY_ERROR"
		if err == sync.ErrSyncBatchTaskNotFound {
			status = http.StatusNotFound
			code = "SYNC_BATCH_NOT_FOUND"
		} else if err == sync.ErrSyncBatchNotActive {
			status = http.StatusConflict
			code = "SYNC_BATCH_NOT_ACTIVE"
		}
		c.JSON(status, gin.H{"success": false,
			"error": gin.H{"code": code, "message": err.Error()}})
		return
	}
	task, err := h.manager.GetBatchTask(id)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{"success": true, "message": "重试已排队"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "重试已排队，只补未完成项", "data": gin.H{"task": serializeSyncBatchTask(task)}})
}

// SyncHandler 上的批量任务方法委托（路由统一挂在 syncHandler）。
func (h *SyncHandler) batchHandler() *SyncBatchHandler {
	return NewSyncBatchHandler(h.batchManager)
}

// GetLatestSyncBatchTask 查询最近一个订阅同步批量任务（#603）。
func (h *SyncHandler) GetLatestSyncBatchTask(c *gin.Context) {
	if h.batchManager == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false,
			"error": gin.H{"code": "SYNC_BATCH_UNAVAILABLE", "message": "同步批量任务管理器不可用"}})
		return
	}
	h.batchHandler().GetLatestSyncBatchTask(c)
}

// GetSyncBatchTask 查询指定批量任务（#603）。
func (h *SyncHandler) GetSyncBatchTask(c *gin.Context) {
	if h.batchManager == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false,
			"error": gin.H{"code": "SYNC_BATCH_UNAVAILABLE", "message": "同步批量任务管理器不可用"}})
		return
	}
	h.batchHandler().GetSyncBatchTask(c)
}

// CancelSyncBatchTask 取消批量任务（#603）。
func (h *SyncHandler) CancelSyncBatchTask(c *gin.Context) {
	if h.batchManager == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false,
			"error": gin.H{"code": "SYNC_BATCH_UNAVAILABLE", "message": "同步批量任务管理器不可用"}})
		return
	}
	h.batchHandler().CancelSyncBatchTask(c)
}

// RetrySyncBatchTask 重试批量任务（#603）。
func (h *SyncHandler) RetrySyncBatchTask(c *gin.Context) {
	if h.batchManager == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false,
			"error": gin.H{"code": "SYNC_BATCH_UNAVAILABLE", "message": "同步批量任务管理器不可用"}})
		return
	}
	h.batchHandler().RetrySyncBatchTask(c)
}

// BackfillPreviewEntry 补录候选的逐档预览（#605 T7）。
type BackfillPreviewEntry struct {
	ID            int    `json:"id"`
	Title         string `json:"title"`
	Claimed       int64  `json:"claimed"`
	Actual        int64  `json:"actual"`
	EstimatedNew  int64  `json:"estimated_new"`
	Bucket        string `json:"bucket"` // missing/partial/complete/unknown
	FeedURLValid  bool   `json:"feed_url_valid"`
	FetchErrCount int64  `json:"fetch_error_count"`
	// HistoryStatus 为该节目最新历史同步任务状态（无任务时为空）。
	HistoryStatus string `json:"history_status,omitempty"`
}

// GetBackfillPreview 补录历史入口的预览：只读查询，不写库、不抓取。
// 来源声明集数只取源站报告的 external_episode_count：podcasts.episode_count
// 在每次同步后会被改写为本地实际集数，不能当作来源声明（否则缺历史的节目
// 恒被判为「已完整」）。来源未报告总数时为 unknown，不把未知写成零。
// GET /api/v1/sync/backfill/preview
func (h *SyncHandler) GetBackfillPreview(c *gin.Context) {
	db := h.db
	rows, err := db.Raw(`
		SELECT p.id, p.title, COALESCE(p.external_episode_count, 0) AS claimed,
		       p.feed_url_valid, COALESCE(p.fetch_error_count, 0) AS fetch_error_count,
		       (SELECT count(*) FROM episodes e WHERE e.podcast_id = p.id AND e.deleted_at IS NULL) AS actual,
		       COALESCE((SELECT t.status FROM podcast_history_sync_tasks t
		                 WHERE t.podcast_id = p.id AND t.deleted_at IS NULL
		                 ORDER BY t.id DESC LIMIT 1), '') AS history_status
		FROM podcasts p
		WHERE p.is_subscribed = 1 AND p.deleted_at IS NULL
		ORDER BY actual ASC, p.id ASC`,
	).Rows()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false,
			"error": gin.H{"code": "BACKFILL_PREVIEW_ERROR", "message": fmt.Sprintf("查询补录候选失败: %v", err)}})
		return
	}
	defer rows.Close()

	entries := []BackfillPreviewEntry{}
	for rows.Next() {
		var entry BackfillPreviewEntry
		var feedURLValid bool
		if err := rows.Scan(&entry.ID, &entry.Title, &entry.Claimed, &feedURLValid,
			&entry.FetchErrCount, &entry.Actual, &entry.HistoryStatus); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"success": false,
				"error": gin.H{"code": "BACKFILL_PREVIEW_ERROR", "message": fmt.Sprintf("读取补录候选失败: %v", err)}})
			return
		}
		entry.FeedURLValid = feedURLValid
		entry.Bucket = backfillBucket(entry)
		if entry.Bucket != "unknown" && entry.Actual < entry.Claimed {
			entry.EstimatedNew = entry.Claimed - entry.Actual
		}
		entries = append(entries, entry)
	}
	if err := rows.Err(); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false,
			"error": gin.H{"code": "BACKFILL_PREVIEW_ERROR", "message": fmt.Sprintf("读取补录候选失败: %v", err)}})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{
		"entries": entries,
		"total":   len(entries),
		"note":    "预计新增按源站报告集数与库内活跃单集数之差估算；源站未报告总数时为未知，补录后以实际入库为准。",
	}})
}

// backfillBucket 分桶：零单集为未同步；源站报告了总数时按差额判定部分/完整；
// 历史补录已完成且源站无总数时为完整；其余未知。
func backfillBucket(entry BackfillPreviewEntry) string {
	switch {
	case entry.Actual == 0:
		return "missing"
	case entry.Claimed > 0 && entry.Actual < entry.Claimed:
		return "partial"
	case entry.Claimed > 0:
		return "complete"
	case entry.HistoryStatus == models.HistorySyncStatusCompleted:
		return "complete"
	default:
		return "unknown"
	}
}

// StartBackfillRequest 补录历史入口的批量启动请求（#605 T7）。
type StartBackfillRequest struct {
	PodcastIDs []uint `json:"podcast_ids"`
}

// maxBackfillBatch 单次补录请求的节目上限：与订阅规模同量级，防止误传全库外的 ID 列表。
const maxBackfillBatch = 1000

// StartBackfill 按所选节目批量启动（或复用）持久历史同步任务。一次请求
// 覆盖全部所选节目：逐档调用单节目入口会被 sync 操作组限流（每分钟 2 次）
// 拒绝，导致多选时其余节目静默未启动。
// POST /api/v1/sync/backfill
func (h *SyncHandler) StartBackfill(c *gin.Context) {
	if !middleware.RequireConfirmationText(
		c,
		middleware.ConfirmationTextFromHeaderOrForm(c),
		"BACKFILL HISTORY",
		"为所选节目补录来源当前提供的历史单集（只写资料，不下载音频或加工）",
	) {
		return
	}
	var req StartBackfillRequest
	if err := c.ShouldBindJSON(&req); err != nil || len(req.PodcastIDs) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false,
			"error": gin.H{"code": "INVALID_BACKFILL_SELECTION", "message": "请至少选择一档节目"}})
		return
	}
	if len(req.PodcastIDs) > maxBackfillBatch {
		c.JSON(http.StatusBadRequest, gin.H{"success": false,
			"error": gin.H{"code": "INVALID_BACKFILL_SELECTION", "message": fmt.Sprintf("单次最多补录 %d 档节目", maxBackfillBatch)}})
		return
	}
	seen := make(map[uint]struct{}, len(req.PodcastIDs))
	ids := make([]uint, 0, len(req.PodcastIDs))
	for _, id := range req.PodcastIDs {
		if id == 0 {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	var subscribed []uint
	if err := h.db.Model(&models.Podcast{}).Where("id IN ? AND is_subscribed = ?", ids, true).
		Pluck("id", &subscribed).Error; err != nil {
		middleware.InternalErrorResponseWithCode(c, "BACKFILL_START_ERROR", "核对所选节目失败")
		return
	}
	allowed := make(map[uint]bool, len(subscribed))
	for _, id := range subscribed {
		allowed[id] = true
	}

	type backfillResult struct {
		PodcastID uint   `json:"podcast_id"`
		Outcome   string `json:"outcome"` // created/reused/not_found/error
		TaskID    uint   `json:"task_id,omitempty"`
	}
	results := make([]backfillResult, 0, len(ids))
	started := make([]uint, 0, len(ids))
	created, reused, rejected := 0, 0, 0
	for _, id := range ids {
		if !allowed[id] {
			results = append(results, backfillResult{PodcastID: id, Outcome: "not_found"})
			rejected++
			continue
		}
		task, isNew, err := sync.StartManualHistoryTask(h.db, id)
		if err != nil {
			logger.Warnf("补录历史启动失败 [podcast=%d]: %v", id, err)
			results = append(results, backfillResult{PodcastID: id, Outcome: "error"})
			rejected++
			continue
		}
		outcome := "reused"
		if isNew {
			outcome = "created"
			created++
		} else {
			reused++
		}
		started = append(started, id)
		results = append(results, backfillResult{PodcastID: id, Outcome: outcome, TaskID: task.ID})
	}
	sync.NotifyHistoryTasksEnqueued(started)
	c.JSON(http.StatusOK, gin.H{"success": true,
		"message": fmt.Sprintf("已启动 %d 档、复用 %d 档、未启动 %d 档", created, reused, rejected),
		"data": gin.H{
			"created":  created,
			"reused":   reused,
			"rejected": rejected,
			"results":  results,
		}})
}

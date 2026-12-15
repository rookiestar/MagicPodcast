package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"

	"magicpodcast/internal/logger"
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
		"id":                task.ID,
		"kind":              task.Kind,
		"status":            task.Status,
		"trigger":           task.Trigger,
		"business_status":   task.BusinessStatus,
		"total_podcasts":    task.TotalPodcasts,
		"success_podcasts":  task.SuccessPodcasts,
		"failed_podcasts":   task.FailedPodcasts,
		"skipped_podcasts":  task.SkippedPodcasts,
		"no_update_podcasts": task.NoUpdatePodcasts,
		"pending_podcasts":  task.PendingPodcasts,
		"created_episodes":  task.CreatedEpisodes,
		"updated_episodes":  task.UpdatedEpisodes,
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
		"data": gin.H{"task": serializeSyncBatchTask(task)},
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

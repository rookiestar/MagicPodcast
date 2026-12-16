package sync

import (
	"encoding/json"
	"errors"
	"sync"
	"time"

	"magicpodcast/internal/feed"
	"magicpodcast/internal/logger"
	"magicpodcast/internal/models"

	"gorm.io/gorm"
)

// 同步批量任务的运行边界（#603 T5）。任务行持久化在 sync_batch_tasks，
// 服务重启后由恢复扫描接管旧执行者的 running 行；取消只停派发并保留
// 已提交内容；重试只补未完成档。
const (
	syncBatchProgressSaveInterval = time.Second // 逐档进度落盘节流下限
)

var (
	ErrSyncBatchTaskNotFound = errors.New("同步批量任务不存在")
	ErrSyncBatchNotActive    = errors.New("没有可取消或重试的批量任务")
)

// batchPodcastProgress 逐档进度条目。
type batchPodcastProgress struct {
	ID      uint   `json:"id"`
	Title   string `json:"title"`
	Status  string `json:"status"` // pending/running/done/no_update/failed/skipped/restricted
	Created int    `json:"created,omitempty"`
	Updated int    `json:"updated,omitempty"`
	Errors  int    `json:"errors,omitempty"`
	Detail  string `json:"detail,omitempty"`
}

func decodeBatchProgress(raw string) []batchPodcastProgress {
	if raw == "" {
		return nil
	}
	var entries []batchPodcastProgress
	if err := json.Unmarshal([]byte(raw), &entries); err != nil {
		return nil
	}
	return entries
}

func encodeBatchProgress(entries []batchPodcastProgress) string {
	if entries == nil {
		entries = []batchPodcastProgress{}
	}
	data, err := json.Marshal(entries)
	if err != nil {
		return "[]"
	}
	return string(data)
}

// SyncBatchManager 持久批量任务的领取、执行、恢复、取消与重试。
// 同一时刻至多执行一个批量任务（runner 串行领取）；同节目串行由
// Service 的 episodeSyncSlots 保证，跨节目并发沿用元数据同步的 10 并发。
type SyncBatchManager struct {
	db  *gorm.DB
	svc *Service

	instanceID string

	mu      sync.Mutex
	wake    chan struct{}
	stop    chan struct{}
	started bool
}

func NewSyncBatchManager(db *gorm.DB, svc *Service, instanceID string) *SyncBatchManager {
	return &SyncBatchManager{
		db:         db,
		svc:        svc,
		instanceID: instanceID,
		wake:       make(chan struct{}, 1),
		stop:       make(chan struct{}),
	}
}

// Start 启动 runner 并接管旧执行者遗留的 running 行（服务重启恢复）。
func (m *SyncBatchManager) Start() {
	m.mu.Lock()
	if m.started {
		m.mu.Unlock()
		return
	}
	m.started = true
	m.mu.Unlock()

	// 恢复扫描：running 且 instance_id 不是本实例 → 旧执行者已随进程消失，
	// 回到 queued 保留进度（重试只补未完成档）。本实例 own 的行同样回到
	// queued（进程重启后旧 goroutine 不存在）。
	if err := m.db.Model(&models.SyncBatchTask{}).
		Where("kind = ? AND status IN ?", models.SyncBatchKindSubscriptions,
			[]string{models.SyncBatchStatusRunning, models.SyncBatchStatusCancelling}).
		Update("status", models.SyncBatchStatusQueued).Error; err != nil {
		logger.Errorf("sync-batch: 恢复扫描失败: %v", err)
	} else {
		logger.Info("sync-batch: 恢复扫描完成，遗留执行中的批量任务已回到队列")
	}

	go m.runner()
	m.notify()
}

func (m *SyncBatchManager) notify() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

// Stop 停止 runner（进程退出时调用）。
func (m *SyncBatchManager) Stop() {
	select {
	case <-m.stop:
	default:
		close(m.stop)
	}
}

func (m *SyncBatchManager) runner() {
	for {
		select {
		case <-m.stop:
			return
		case <-m.wake:
		}
		for {
			task, err := m.claimNext()
			if err != nil {
				logger.Errorf("sync-batch: 领取任务失败: %v", err)
				break
			}
			if task == nil {
				break
			}
			m.execute(task)
		}
	}
}

// claimNext 原子领取一个 queued 任务。
func (m *SyncBatchManager) claimNext() (*models.SyncBatchTask, error) {
	var task models.SyncBatchTask
	err := m.db.Where("kind = ? AND status = ?", models.SyncBatchKindSubscriptions, models.SyncBatchStatusQueued).
		Order("id asc").First(&task).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	now := time.Now()
	// #603：领取必须带状态守卫——取消（queued→cancelled）可能并发落地，
	// 无守卫的 UPDATE 会把已取消行覆盖回 running（check-then-act 竞态）。
	result := m.db.Model(&models.SyncBatchTask{}).
		Where("id = ? AND status = ?", task.ID, models.SyncBatchStatusQueued).
		Updates(map[string]interface{}{
			"status":      models.SyncBatchStatusRunning,
			"instance_id": m.instanceID,
			"started_at":  &now,
		})
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected == 0 {
		return nil, nil // 已被取消或被其他执行者抢先
	}
	task.Status = models.SyncBatchStatusRunning
	return &task, nil
}

// StartBatchTask 启动（或复用进行中的）批量任务，快速返回任务标识与范围。
func (m *SyncBatchManager) StartBatchTask(trigger string) (models.SyncBatchTask, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	var active models.SyncBatchTask
	err := m.db.Where("kind = ? AND status IN ?", models.SyncBatchKindSubscriptions,
		[]string{models.SyncBatchStatusQueued, models.SyncBatchStatusRunning, models.SyncBatchStatusCancelling}).
		Order("id desc").First(&active).Error
	if err == nil {
		return active, true, nil // 复用活动任务，保留各来源继续条件
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return models.SyncBatchTask{}, false, err
	}

	var total int64
	if err := m.db.Model(&models.Podcast{}).Where("is_subscribed = ?", true).Count(&total).Error; err != nil {
		return models.SyncBatchTask{}, false, err
	}
	progress := make([]batchPodcastProgress, 0, total)
	var subscribed []models.Podcast
	if err := m.db.Where("is_subscribed = ?", true).Find(&subscribed).Error; err != nil {
		return models.SyncBatchTask{}, false, err
	}
	for _, podcast := range subscribed {
		progress = append(progress, batchPodcastProgress{ID: podcast.ID, Title: podcast.Title, Status: "pending"})
	}

	task := models.SyncBatchTask{
		Kind:            models.SyncBatchKindSubscriptions,
		Status:          models.SyncBatchStatusQueued,
		Trigger:         trigger,
		TotalPodcasts:   int(total),
		PendingPodcasts: int(total),
		PodcastProgress: encodeBatchProgress(progress),
	}
	if err := m.db.Create(&task).Error; err != nil {
		return models.SyncBatchTask{}, false, err
	}
	m.notify()
	return task, false, nil
}

// CancelBatchTask 请求取消：排队任务直接取消；执行中置 cancelling，
// runner 停止派发后落为 cancelled/partial。已提交内容保留，不自动复活。
func (m *SyncBatchManager) CancelBatchTask(id uint) error {
	var task models.SyncBatchTask
	if err := m.db.First(&task, id).Error; err != nil {
		return ErrSyncBatchTaskNotFound
	}
	switch task.Status {
	case models.SyncBatchStatusQueued:
		now := time.Now()
		return m.db.Model(&task).Updates(map[string]interface{}{
			"status":           models.SyncBatchStatusCancelled,
			"cancel_requested": true,
			"finished_at":      &now,
			"error_message":    "排队阶段取消",
		}).Error
	case models.SyncBatchStatusRunning:
		return m.db.Model(&task).Updates(map[string]interface{}{
			"status":           models.SyncBatchStatusCancelling,
			"cancel_requested": true,
		}).Error
	case models.SyncBatchStatusCancelling:
		return nil
	default:
		return ErrSyncBatchNotActive
	}
}

// RetryBatchTask 手动重试：只重置未完成档（已完成档保留），任务回到队列。
func (m *SyncBatchManager) RetryBatchTask(id uint) error {
	var task models.SyncBatchTask
	if err := m.db.First(&task, id).Error; err != nil {
		return ErrSyncBatchTaskNotFound
	}
	switch task.Status {
	case models.SyncBatchStatusRunning, models.SyncBatchStatusCancelling, models.SyncBatchStatusQueued:
		return ErrSyncBatchNotActive // 进行中无需重试
	}
	entries := decodeBatchProgress(task.PodcastProgress)
	for i := range entries {
		if entries[i].Status != "done" {
			entries[i].Status = "pending"
		}
	}
	if err := m.db.Model(&task).Updates(map[string]interface{}{
		"status":           models.SyncBatchStatusQueued,
		"error_message":    "",
		"finished_at":      nil,
		"cancel_requested": false, // 清零取消残留，否则重试轮会立即自我取消（#603）
		"podcast_progress": encodeBatchProgress(entries),
	}).Error; err != nil {
		return err
	}
	m.notify() // runner 可能已在队列空转等待，重试入队后需要唤醒
	return nil
}

// execute 执行一个已领取的批量任务。进度逐档落库；取消停止派发；
// 结束档位：取消→cancelled/partial、有失败→partial/failed、否则 completed。
func (m *SyncBatchManager) execute(task *models.SyncBatchTask) {
	entries := decodeBatchProgress(task.PodcastProgress)
	index := map[uint]int{}
	for i := range entries {
		index[entries[i].ID] = i
		if entries[i].Status == "pending" {
			entries[i].Status = "pending" // 保持
		}
	}
	// 计数器以进度表为权威（重试/恢复后据此续算）。
	resetBatchCounters(task, entries)
	saveTask := func() {
		task.PodcastProgress = encodeBatchProgress(entries)
		if err := m.db.Model(task).Updates(map[string]interface{}{
			"podcast_progress":   task.PodcastProgress,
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
		}).Error; err != nil {
			logger.Errorf("sync-batch: 进度落库失败: %v", err)
		}
	}

	var progressMu sync.Mutex
	lastSave := time.Now().Add(-syncBatchProgressSaveInterval)
	control := &MetadataBatchControl{
		SkipPodcast: func(podcast models.Podcast) bool {
			progressMu.Lock()
			defer progressMu.Unlock()
			i, ok := index[podcast.ID]
			if !ok || entries[i].Status != "done" {
				return false
			}
			return true // 已完成档：恢复时跳过（重试只补未完成项）
		},
		ShouldStopDispatch: func() bool {
			var cancelRequested bool
			_ = m.db.Model(&models.SyncBatchTask{}).Select("cancel_requested").
				Where("id = ?", task.ID).Row().Scan(&cancelRequested)
			if cancelRequested {
				_ = m.db.Model(task).Update("status", models.SyncBatchStatusCancelling).Error
			}
			return cancelRequested
		},
		OnPodcastDone: func(podcast models.Podcast, result metadataSyncResult) {
			progressMu.Lock()
			i, ok := index[podcast.ID]
			if !ok {
				progressMu.Unlock()
				return
			}
			entry := &entries[i]
			switch {
			case result.err != nil:
				if shouldSkip, reasonStr, _ := feed.GetSkipReasonFromError(result.err); shouldSkip {
					if isAccessRestrictedReason(reasonStr) {
						entry.Status = "restricted"
					} else {
						entry.Status = "skipped"
					}
					entry.Detail = result.err.Error()
					task.SkippedPodcasts++
				} else {
					entry.Status = "failed"
					entry.Detail = result.err.Error()
					task.FailedPodcasts++
				}
			case result.noUpdate && !episodeResultWrote(result.episodeResult):
				entry.Status = "no_update"
				task.NoUpdatePodcasts++
			default:
				entry.Status = "done"
				task.SuccessPodcasts++
			}
			if result.episodeResult != nil {
				entry.Created = result.episodeResult.Created
				entry.Updated = result.episodeResult.Updated
				entry.Errors = result.episodeResult.Errors
				task.CreatedEpisodes += result.episodeResult.Created
				task.UpdatedEpisodes += result.episodeResult.Updated
				task.UnchangedEpisodes += result.episodeResult.Unchanged
				task.ConflictEpisodes += result.episodeResult.Conflicts
				task.SkippedEpisodes += result.episodeResult.Skipped
				task.EpisodeErrors += result.episodeResult.Errors
			}
			task.PendingPodcasts = task.TotalPodcasts - task.SuccessPodcasts - task.FailedPodcasts -
				task.SkippedPodcasts - task.NoUpdatePodcasts
			progressMu.Unlock()
			// 进度落库节流：至多每秒一次；最后一次在收尾统一落盘。
			if time.Since(lastSave) >= syncBatchProgressSaveInterval {
				lastSave = time.Now()
				saveTask()
			}
		},
	}

	reporter := NewLogProgressReporter()
	runErr := m.svc.SyncPodcastsMetadataSSEWithControl(reporter, control)

	progressMu.Lock()
	saveTask()
	progressMu.Unlock()

	now := time.Now()
	updates := map[string]interface{}{"finished_at": &now}
	// 取消判定：cancel_requested 或仍有 pending（停派发遗留）。
	var cancelRequested bool
	_ = m.db.Model(&models.SyncBatchTask{}).Select("cancel_requested").
		Where("id = ?", task.ID).Row().Scan(&cancelRequested)
	switch {
	case cancelRequested:
		status := models.SyncBatchStatusCancelled
		business := "cancelled"
		if task.SuccessPodcasts > 0 || task.CreatedEpisodes > 0 || task.UpdatedEpisodes > 0 {
			status = models.SyncBatchStatusPartial
			business = "partial"
		}
		updates["status"] = status
		updates["business_status"] = business
		updates["error_message"] = "已取消；已提交内容保留"
	case runErr != nil:
		updates["status"] = models.SyncBatchStatusPartial
		updates["business_status"] = "partial"
		updates["error_message"] = runErr.Error()
		if task.SuccessPodcasts == 0 && task.CreatedEpisodes == 0 && task.UpdatedEpisodes == 0 {
			updates["status"] = models.SyncBatchStatusFailed
			updates["business_status"] = "failed"
		}
	default:
		updates["status"] = models.SyncBatchStatusCompleted
		updates["business_status"] = "success"
	}
	updates["pending_podcasts"] = pendingProgressCount(entries)
	if err := m.db.Model(task).Updates(updates).Error; err != nil {
		logger.Errorf("sync-batch: 收尾落库失败: %v", err)
	}
	logger.Infof("sync-batch: 批量任务 %d 结束（status=%v business=%v）", task.ID, updates["status"], updates["business_status"])
}

func pendingProgressCount(entries []batchPodcastProgress) int {
	count := 0
	for _, entry := range entries {
		if entry.Status == "pending" {
			count++
		}
	}
	return count
}

// resetBatchCounters 以进度表为权威重算互斥计数（恢复/重试后续算）。
func resetBatchCounters(task *models.SyncBatchTask, entries []batchPodcastProgress) {
	task.SuccessPodcasts, task.FailedPodcasts, task.SkippedPodcasts = 0, 0, 0
	task.NoUpdatePodcasts, task.PendingPodcasts = 0, 0
	task.CreatedEpisodes, task.UpdatedEpisodes, task.UnchangedEpisodes = 0, 0, 0
	task.ConflictEpisodes, task.SkippedEpisodes, task.EpisodeErrors = 0, 0, 0
	task.TotalPodcasts = len(entries)
	for _, entry := range entries {
		switch entry.Status {
		case "done":
			task.SuccessPodcasts++
		case "failed":
			task.FailedPodcasts++
		case "no_update":
			task.NoUpdatePodcasts++
		case "restricted", "skipped":
			task.SkippedPodcasts++
		default:
			task.PendingPodcasts++
		}
		task.CreatedEpisodes += entry.Created
		task.UpdatedEpisodes += entry.Updated
		task.EpisodeErrors += entry.Errors
	}
}

// GetBatchTask 查询指定任务。
func (m *SyncBatchManager) GetBatchTask(id uint) (models.SyncBatchTask, error) {
	var task models.SyncBatchTask
	if err := m.db.First(&task, id).Error; err != nil {
		return models.SyncBatchTask{}, ErrSyncBatchTaskNotFound
	}
	return task, nil
}

// LatestBatchTask 查询最近一个指定类型的批量任务。
func (m *SyncBatchManager) LatestBatchTask(kind string) (models.SyncBatchTask, error) {
	var task models.SyncBatchTask
	err := m.db.Where("kind = ?", kind).Order("id desc").First(&task).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return models.SyncBatchTask{}, ErrSyncBatchTaskNotFound
	}
	if err != nil {
		return models.SyncBatchTask{}, err
	}
	return task, nil
}

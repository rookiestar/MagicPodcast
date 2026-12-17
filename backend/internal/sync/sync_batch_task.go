package sync

import (
	"encoding/json"
	"errors"
	"fmt"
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
	ID        uint   `json:"id"`
	Title     string `json:"title"`
	Status    string `json:"status"` // pending/done/no_update/failed/skipped/restricted
	Created   int    `json:"created,omitempty"`
	Updated   int    `json:"updated,omitempty"`
	Unchanged int    `json:"unchanged,omitempty"`
	Conflicts int    `json:"conflicts,omitempty"`
	Skipped   int    `json:"skipped,omitempty"`
	Errors    int    `json:"errors,omitempty"`
	Detail    string `json:"detail,omitempty"`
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
// 每次状态迁移都带状态守卫：读取后任务可能已被领取或已收尾，无守卫的
// 写入会把终态任务改回 cancelling 并永久阻塞后续批次（复用活动任务）。
func (m *SyncBatchManager) CancelBatchTask(id uint) error {
	for attempt := 0; attempt < 3; attempt++ {
		var task models.SyncBatchTask
		if err := m.db.First(&task, id).Error; err != nil {
			return ErrSyncBatchTaskNotFound
		}
		var result *gorm.DB
		switch task.Status {
		case models.SyncBatchStatusQueued:
			now := time.Now()
			result = m.db.Model(&models.SyncBatchTask{}).
				Where("id = ? AND status = ?", id, models.SyncBatchStatusQueued).
				Updates(map[string]interface{}{
					"status":           models.SyncBatchStatusCancelled,
					"business_status":  "cancelled",
					"cancel_requested": true,
					"finished_at":      &now,
					"error_message":    "排队阶段取消",
				})
		case models.SyncBatchStatusRunning:
			result = m.db.Model(&models.SyncBatchTask{}).
				Where("id = ? AND status = ?", id, models.SyncBatchStatusRunning).
				Updates(map[string]interface{}{
					"status":           models.SyncBatchStatusCancelling,
					"cancel_requested": true,
				})
		case models.SyncBatchStatusCancelling:
			return nil
		default:
			return ErrSyncBatchNotActive
		}
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected > 0 {
			return nil
		}
		// 状态在读取后已变化（被领取或已收尾）：按最新状态重新判定。
	}
	return ErrSyncBatchNotActive
}

// retryableBatchStatus 表示该档在重试时需要重新处理：未派发、执行失败或
// 被跳过/受限（来源可能已恢复）。done 与 no_update 都是本轮已成功核对。
func retryableBatchStatus(status string) bool {
	return status != "done" && status != "no_update"
}

// RetryBatchTask 手动重试：只重置未完成档（成功档保留），任务回到队列。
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
	pending := 0
	for i := range entries {
		if retryableBatchStatus(entries[i].Status) {
			entries[i] = batchPodcastProgress{ID: entries[i].ID, Title: entries[i].Title, Status: "pending"}
			pending++
		}
	}
	if pending == 0 {
		return ErrSyncBatchNotActive // 无未完成档
	}
	result := m.db.Model(&models.SyncBatchTask{}).
		Where("id = ? AND status = ?", id, task.Status).
		Updates(map[string]interface{}{
			"status":           models.SyncBatchStatusQueued,
			"business_status":  "",
			"error_message":    "",
			"finished_at":      nil,
			"cancel_requested": false, // 清零取消残留，否则重试轮会立即自我取消（#603）
			"podcast_progress": encodeBatchProgress(entries),
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return ErrSyncBatchNotActive // 并发重试已抢先入队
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
		if entries[i].Status == "running" {
			// 旧执行者中断时正在处理的档：结果未落盘，重新处理。
			entries[i] = batchPodcastProgress{ID: entries[i].ID, Title: entries[i].Title, Status: "pending"}
		}
	}
	// 计数器以进度表为权威（重试/恢复后据此续算）：每档结果只记录在其
	// 进度条目里，汇总始终由全部条目重算，重复处理同一档不会累加。
	resetBatchCounters(task, entries)
	saveTask := func() {
		resetBatchCounters(task, entries)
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
	// 取消检查按秒节流：worker 在开始每档前都会询问，避免每档一次查库。
	var cancelMu sync.Mutex
	var cancelChecked time.Time
	cancelSeen := false
	control := &MetadataBatchControl{
		SkipPodcast: func(podcast models.Podcast) bool {
			progressMu.Lock()
			defer progressMu.Unlock()
			i, ok := index[podcast.ID]
			// 任务范围在创建时固定：不在进度表内的节目（创建后才关注）不派发；
			// 本轮已有结果的档（恢复前已处理）不重跑，重试另走 RetryBatchTask。
			return !ok || entries[i].Status != "pending"
		},
		ShouldStopDispatch: func() bool {
			cancelMu.Lock()
			defer cancelMu.Unlock()
			if cancelSeen {
				return true
			}
			if time.Since(cancelChecked) < time.Second {
				return false
			}
			cancelChecked = time.Now()
			var cancelRequested bool
			_ = m.db.Model(&models.SyncBatchTask{}).Select("cancel_requested").
				Where("id = ?", task.ID).Row().Scan(&cancelRequested)
			if cancelRequested {
				cancelSeen = true
				_ = m.db.Model(&models.SyncBatchTask{}).
					Where("id = ? AND status = ?", task.ID, models.SyncBatchStatusRunning).
					Update("status", models.SyncBatchStatusCancelling).Error
			}
			return cancelRequested
		},
		OnPodcastDone: func(podcast models.Podcast, result metadataSyncResult) {
			progressMu.Lock()
			defer progressMu.Unlock()
			i, ok := index[podcast.ID]
			if !ok {
				return
			}
			entry := &entries[i]
			*entry = batchPodcastProgress{ID: entry.ID, Title: entry.Title}
			switch {
			case result.err != nil:
				if shouldSkip, reasonStr, _ := feed.GetSkipReasonFromError(result.err); shouldSkip {
					if isAccessRestrictedReason(reasonStr) {
						entry.Status = "restricted"
					} else {
						entry.Status = "skipped"
					}
				} else {
					entry.Status = "failed"
				}
				entry.Detail = result.err.Error()
			case result.noUpdate && !episodeResultWrote(result.episodeResult):
				entry.Status = "no_update"
			default:
				entry.Status = "done"
			}
			if result.episodeResult != nil {
				entry.Created = result.episodeResult.Created
				entry.Updated = result.episodeResult.Updated
				entry.Unchanged = result.episodeResult.Unchanged
				entry.Conflicts = result.episodeResult.Conflicts
				entry.Skipped = result.episodeResult.Skipped
				entry.Errors = result.episodeResult.Errors
			}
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
	pending := pendingProgressCount(entries)
	committed := task.SuccessPodcasts > 0 || task.CreatedEpisodes > 0 || task.UpdatedEpisodes > 0
	var cancelRequested bool
	_ = m.db.Model(&models.SyncBatchTask{}).Select("cancel_requested").
		Where("id = ?", task.ID).Row().Scan(&cancelRequested)
	switch {
	case cancelRequested:
		status := models.SyncBatchStatusCancelled
		business := "cancelled"
		if committed {
			status = models.SyncBatchStatusPartial
			business = "partial"
		}
		updates["status"] = status
		updates["business_status"] = business
		updates["error_message"] = "已取消；已提交内容保留"
	case runErr != nil || task.FailedPodcasts > 0 || pending > 0:
		// 有失败档或仍有未派发档都不是完整完成：保留已提交内容并允许重试。
		updates["status"] = models.SyncBatchStatusPartial
		updates["business_status"] = "partial"
		if runErr != nil {
			updates["error_message"] = runErr.Error()
		} else {
			updates["error_message"] = fmt.Sprintf("%d 档失败、%d 档未处理；已提交内容保留", task.FailedPodcasts, pending)
		}
		if !committed && task.NoUpdatePodcasts == 0 {
			updates["status"] = models.SyncBatchStatusFailed
			updates["business_status"] = "failed"
		}
	default:
		updates["status"] = models.SyncBatchStatusCompleted
		updates["business_status"] = "success"
	}
	updates["pending_podcasts"] = pending
	// 收尾只覆盖本执行者仍持有的行（running/cancelling），不改写他处已落定的终态。
	if err := m.db.Model(&models.SyncBatchTask{}).
		Where("id = ? AND status IN ?", task.ID,
			[]string{models.SyncBatchStatusRunning, models.SyncBatchStatusCancelling}).
		Updates(updates).Error; err != nil {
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
		task.UnchangedEpisodes += entry.Unchanged
		task.ConflictEpisodes += entry.Conflicts
		task.SkippedEpisodes += entry.Skipped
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

package sync

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"magicpodcast/internal/feed"
	"magicpodcast/internal/logger"
	"magicpodcast/internal/models"

	"gorm.io/gorm"
)

type metadataSyncResult struct {
	podcast       *models.Podcast
	err           error
	retries       int
	noUpdate      bool
	episodeResult *EpisodeSyncResult
}

// SyncPodcastsMetadataSSE 同步所有播客的元数据（SSE流式进度报告）
// 这个函数会在线抓取每个播客的RSS feed，更新元数据字段（episode_count, newest_episode_date等）
func (s *Service) SyncPodcastsMetadataSSE(reporter ProgressReporter) error {
	return s.SyncPodcastsMetadataSSEWithControl(reporter, nil)
}

// MetadataBatchControl 给持久批量任务（#603 T5）提供恢复/进度/取消钩子。
// nil 等价于无控制的普通同步。
type MetadataBatchControl struct {
	// SkipPodcast 命中的节目本轮不派发（恢复时跳过已完成档），
	// 计入 pendingPodcasts 保留在未完成口径。
	SkipPodcast func(podcast models.Podcast) bool
	// OnPodcastDone 每档处理完（含失败/跳过）回调，供进度落库。
	OnPodcastDone func(podcast models.Podcast, result metadataSyncResult)
	// ShouldStopDispatch 返回 true 时停止派发剩余节目（取消语义），
	// 已进入通道的节目安全跑完。
	ShouldStopDispatch func() bool
}

func (s *Service) SyncPodcastsMetadataSSEWithControl(reporter ProgressReporter, control *MetadataBatchControl) error {
	startTime := time.Now()
	logger.Info("🚀 开始同步所有播客的元数据...")
	reporter.Report("开始同步所有播客的元数据...")

	// 查询所有已订阅的播客
	var podcasts []models.Podcast
	if err := s.db.Where("is_subscribed = ?", true).Find(&podcasts).Error; err != nil {
		errMsg := fmt.Sprintf("获取播客列表失败: %v", err)
		reporter.ReportError(errMsg)
		return fmt.Errorf("failed to fetch podcasts: %w", err)
	}

	total := len(podcasts)
	if total == 0 {
		reporter.Report("没有已订阅的播客")
		reporter.ReportSummary(&SyncSummary{
			Operation: "sync",
			Duration:  time.Since(startTime),
		})
		return nil
	}

	logger.Infof("📊 共 %d 个播客需要同步元数据", total)
	reporter.Report(fmt.Sprintf("共 %d 个播客需要同步元数据", total))

	// 使用worker pool并发处理
	concurrency := 10
	taskChan := make(chan *models.Podcast, total)
	resultChan := make(chan metadataSyncResult, total)

	// 启动worker。取消（#603）在 worker 开始每一档前检查：派发通道有完整
	// 缓冲，若只在入队时检查，派发瞬间完成，运行中的取消将永远不起作用。
	// 被取消跳过的档不产生结果，保留在批量任务的未完成口径。
	var wg sync.WaitGroup
	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			for podcast := range taskChan {
				if control != nil && control.ShouldStopDispatch != nil && control.ShouldStopDispatch() {
					continue
				}
				logger.Infof("[Worker %d] 处理: %s", workerID, podcast.Title)
				result, started := s.syncPodcastMetadataWithSlot(podcast, workerID, control)
				if !started {
					// 等槽期间收到取消：该档尚未开始同步，不产生结果，保留为未完成。
					continue
				}
				resultChan <- result
			}
		}(i)
	}

	// 分发任务：恢复跳过（#603）。被跳过的节目由批量任务保留为未完成。
	for i := range podcasts {
		if control != nil && control.SkipPodcast != nil && control.SkipPodcast(podcasts[i]) {
			continue
		}
		taskChan <- &podcasts[i]
	}
	close(taskChan)

	// 收集结果
	stats := metadataSyncStats{}
	current := 0

	// 等待所有worker完成
	go func() {
		wg.Wait()
		close(resultChan)
	}()

	// 处理结果
	for result := range resultChan {
		current++
		stats.record(result, current, total, reporter)
		if control != nil && control.OnPodcastDone != nil {
			control.OnPodcastDone(*result.podcast, result)
		}

		// 每50个播客报告一次进度（从10改为50）
		if current%50 == 0 || current == total {
			stats.reportProgress(current, total, reporter)
		}
	}

	// 发送汇总信息
	duration := time.Since(startTime)
	reporter.ReportSummary(stats.summary(total, duration))
	stats.logSummary(duration)

	if stats.failedCount > 0 {
		return fmt.Errorf("元数据同步失败: %d/%d 个播客未完成同步", stats.failedCount, total)
	}
	return nil
}

// slotCancelPollInterval 是等待节目同步槽时轮询批量取消的间隔。取消检查本身
// 按秒节流并在命中后锁存，轮询不会放大查库次数。
const slotCancelPollInterval = 200 * time.Millisecond

// syncPodcastMetadataWithSlot 在节目级单集同步槽内执行一档元数据同步：
// 日常同步与历史补录、工作流共享同一并发边界（#462/#598），同节目串行
// 写入，避免并发写单集在 GUID 唯一索引上互相造成虚假失败。
//
// 等槽可能很长（历史补录会跨多个批次持有槽），所以等待期间轮询批量取消，
// 取得槽后、开始同步前再核对一次。取消时返回 started=false，该档不抓取、
// 不写入，由批量任务保留为未完成。
func (s *Service) syncPodcastMetadataWithSlot(podcast *models.Podcast, workerID int, control *MetadataBatchControl) (metadataSyncResult, bool) {
	stopRequested := func() bool {
		return control != nil && control.ShouldStopDispatch != nil && control.ShouldStopDispatch()
	}

	ctx, cancelWait := context.WithCancel(context.Background())
	defer cancelWait()
	if control != nil && control.ShouldStopDispatch != nil {
		done := make(chan struct{})
		defer close(done)
		go func() {
			ticker := time.NewTicker(slotCancelPollInterval)
			defer ticker.Stop()
			for {
				select {
				case <-done:
					return
				case <-ticker.C:
					if control.ShouldStopDispatch() {
						cancelWait()
						return
					}
				}
			}
		}()
	}

	release, err := s.AcquirePodcastEpisodeSync(ctx, podcast.ID)
	if err != nil {
		if stopRequested() {
			return metadataSyncResult{}, false
		}
		return metadataSyncResult{podcast: podcast, err: fmt.Errorf("等待节目同步槽失败: %w", err)}, true
	}
	defer release()
	if stopRequested() {
		return metadataSyncResult{}, false
	}
	return s.syncPodcastMetadataWithRetry(podcast, workerID), true
}

// syncPodcastMetadataWithUpdateCheck 同步单个播客的元数据，并检测是否有更新
// 返回: 错误, 是否无更新, 单集同步结果
func (s *Service) syncPodcastMetadataWithUpdateCheck(podcast *models.Podcast) (error, bool, *EpisodeSyncResult) {
	return s.syncPodcastMetadataWithBudget(podcast, 30*time.Second)
}

func (s *Service) syncPodcastMetadataWithBudget(podcast *models.Podcast, budget time.Duration) (error, bool, *EpisodeSyncResult) {
	logger.Infof("正在抓取: %s", podcast.Title)

	// 和工作流共用域名排队规则。只在等候小宇宙准入时暂停计时；
	// 排队上限由 Coordinator 控制，实际抓取与后续写入共用剩余时间。
	ctx, cancel := feed.WithActiveBudget(context.Background(), budget, nil)
	defer cancel()

	started := time.Now()
	resultChan := make(chan *feed.FetchResult, 1)
	errChan := make(chan error, 1)

	// 使用带context的goroutine，确保可以被取消
	go func() {
		defer func() {
			if r := recover(); r != nil {
				errChan <- fmt.Errorf("panic in feed fetcher: %v", r)
			}
		}()

		// 在线抓取RSS feed（使用feedFetcher，支持context）
		result, err := s.feedFetcher.FetchFeedWithContextDetailed(ctx, podcast.FeedURL)
		if err != nil {
			if result != nil && result.Access.ErrorCategory == feed.ErrorCategoryAdmission {
				// 仅本地排队耗尽，不应将其记作网络失败或消耗来源重试。
				err = fmt.Errorf("等待订阅源队列超时，尚未发起抓取: %w", context.DeadlineExceeded)
			}
			errChan <- err
			return
		}
		if result == nil || result.Feed == nil {
			errChan <- fmt.Errorf("订阅源未返回节目内容")
			return
		}
		resultChan <- result
	}()

	timeoutErr := func() error { return fmt.Errorf("fetch feed timeout after %s: %w", budget, context.Cause(ctx)) }
	select {
	case <-ctx.Done():
		return timeoutErr(), false, nil
	case fetched := <-resultChan:
		gofeed := fetched.Feed
		// 探测器需要具体的截止时间，父上下文仍在剩余预算耗尽时取消。
		writeCtx, stop := context.WithTimeout(ctx, budget)
		defer stop()
		if err := context.Cause(writeCtx); err != nil {
			return err, false, nil
		}
		// 使用convertGofeedToModel提取元数据
		updatedPodcast := s.convertGofeedToModel(gofeed, podcast.DataSource, podcast.FeedURL)
		updateCheck := detectPodcastMetadataUpdate(podcast, updatedPodcast)

		// Debug日志
		if updateCheck.hasUpdate {
			logger.Infof("🔍 检测到更新: %s | 原因: %s", podcast.Title, strings.Join(updateCheck.reasons, ", "))
		}

		// 无论元数据是否有更新，都要同步单集
		// 因为单集可能比元数据更频繁地更新
		var episodeResult *EpisodeSyncResult

		// 使用事务保护元数据更新，避免并发修改问题
		err := s.db.Transaction(func(tx *gorm.DB) error {
			if updateCheck.hasUpdate {
				// 有更新，保存更新
				// 使用事务内的更新
				if err := tx.Model(podcast).Updates(podcastMetadataUpdates(updatedPodcast)).Error; err != nil {
					return fmt.Errorf("failed to update podcast: %w", err)
				}

				logger.Infof("✅ 成功更新元数据: %s (episode_count=%d)", podcast.Title, updatedPodcast.EpisodeCount)
			} else {
				logger.Infof("✓ 元数据无更新: %s", podcast.Title)
				// 更新last_fetched_at，表示已经检查过
				now := time.Now()
				if err := tx.Model(podcast).Update("last_fetched_at", now).Error; err != nil {
					return fmt.Errorf("failed to update last_fetched_at: %w", err)
				}
			}
			return nil
		})

		if err != nil {
			return fmt.Errorf("transaction failed: %w", err), false, nil
		}
		// Metadata refresh is another healthy-primary seam. Persist any stable
		// identity learned from the live body, invalidate stale bindings when it
		// changes, and prepare the alternative outside the sync critical path.
		s.persistPodcastFeedIdentity(podcast, gofeed)
		s.scheduleAlternativePrewarm(podcast)

		// 确定单集同步模式
		var existingEpisodeCount int64
		s.db.Model(&models.Episode{}).Where("podcast_id = ?", podcast.ID).Count(&existingEpisodeCount)

		// RSS feed中的单集数量
		feedEpisodeCount := int64(updatedPodcast.EpisodeCount)
		syncPlan := planEpisodeSync(podcast.Title, updateCheck.hasUpdate, existingEpisodeCount, feedEpisodeCount)

		if !syncPlan.shouldSync {
			return nil, true, nil
		}

		config := EpisodeSyncConfig{
			Mode:                  syncPlan.mode,
			UpdateExisting:        true,
			MaxEpisodesPerPodcast: 1000, // 限制每个podcast最多1000个单集
		}

		config.startObservation(started, &fetched.Access)
		episodeResult, err = s.syncPodcastEpisodeItemsWithContext(writeCtx, podcast, gofeed.Items, config, true, nil)
		if err != nil {
			return fmt.Errorf("同步单集并写回播客汇总失败: %w", err), false, episodeResult
		}

		// 返回结果：如果元数据无更新，标记为noUpdate=true
		return nil, !updateCheck.hasUpdate, episodeResult

	case err := <-errChan:
		if ctx.Err() != nil {
			return timeoutErr(), false, nil
		}
		return fmt.Errorf("fetch feed failed: %w", err), false, nil
	}
}

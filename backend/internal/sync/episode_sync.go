package sync

import (
	"context"
	"errors"
	"fmt"
	"magicpodcast/internal/cache"
	"magicpodcast/internal/episodesource"
	"magicpodcast/internal/feed"
	"magicpodcast/internal/logger"
	"magicpodcast/internal/originallink"
	"sort"
	"sync"
	"time"

	"magicpodcast/internal/models"

	"github.com/mmcdole/gofeed"
	"gorm.io/gorm"
)

const workflowStoreBudget = 45 * time.Second

const episodeGUIDLookupBatchSize = 500

// maxEpisodeSyncWindows 单次调用内的续批防御上限（#603 T5）：1,201 集乱序
// 来源 2 窗即可完成；40 窗（约 4 万条）只会在来源异常改写时触发。
const maxEpisodeSyncWindows = 40

// #602 T4 写让步节拍：SQLite 单连接运行时，不间断的逐行写入会让同一连接上
// 排队的前台读饿死（T1 基线：持续写入期首页冷开 P95 超预算 +650ms）。
// 每写 syncWriteYieldInterval 行让出连接 syncWriteYieldDuration，前台读的
// 额外等待上界 ≈ interval×写耗时 + 让步时长（约百余毫秒），吞吐代价约 1-2%。
const (
	syncWriteYieldInterval = 16
	syncWriteYieldDuration = 8 * time.Millisecond
)

// yieldAfterWrite 在累计写入达到节拍时短暂休眠，把连接让给前台读；
// 让步窗口内顺带做 PASSIVE checkpoint，把 WAL 收尾工作从「写满 1000 页的
// 隐式停顿」摊到我们自己选的空隙里（T1 历史档尖刺 533/1804ms 的来源）。
func (s *Service) yieldAfterWrite(db *gorm.DB, writes *int) {
	*writes++
	if *writes >= syncWriteYieldInterval {
		*writes = 0
		if err := db.Exec("PRAGMA wal_checkpoint(PASSIVE)").Error; err != nil {
			logger.Debugf("   写让步 checkpoint 跳过: %v", err)
		}
		time.Sleep(syncWriteYieldDuration)
	}
}

// FullSyncEpoch 是全量同步使用的基准时间
// 2000-01-01 之前RSS/播客格式还不普及,足够早覆盖所有现有节目
var FullSyncEpoch = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)

const repeatedPrimaryProbeTimeout = 5 * time.Second

// SyncPodcastEpisodes 同步指定podcast的episodes（智能混合模式）
func (s *Service) SyncPodcastEpisodes(podcastID uint, reporter ProgressReporter, config EpisodeSyncConfig) (*EpisodeSyncResult, error) {
	return s.SyncPodcastEpisodesWithContext(context.Background(), podcastID, reporter, config)
}

// SyncPodcastEpisodesWithContext preserves the caller's cancellation boundary
// and the Feed access outcome for workflow execution history.
func (s *Service) SyncPodcastEpisodesWithContext(ctx context.Context, podcastID uint, reporter ProgressReporter, config EpisodeSyncConfig) (*EpisodeSyncResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	return s.SyncWorkflowEpisodes(ctx, ctx, podcastID, reporter, config)
}

// SyncWorkflowEpisodes accepts the batch cancellation separately from the
// active request budget started before podcast admission. Saving a valid
// response must not race the request timer.
func (s *Service) SyncWorkflowEpisodes(ctx, fetchCtx context.Context, podcastID uint, reporter ProgressReporter, config EpisodeSyncConfig) (*EpisodeSyncResult, error) {
	// 1. 获取podcast信息
	var podcast models.Podcast
	if err := s.db.First(&podcast, podcastID).Error; err != nil {
		return nil, fmt.Errorf("failed to find podcast: %w", err)
	}

	if config.WorkflowJobID != 0 {
		ctx = context.WithValue(ctx, workflowWindowKey{}, config.WorkflowJobID)
		fetchCtx = context.WithValue(fetchCtx, workflowWindowKey{}, config.WorkflowJobID)
	}
	s.queueMissedEpisodeWindow(ctx, &podcast)

	logger.Infof("🔄 开始同步podcast episodes: %s (模式: %s)", podcast.Title, config.Mode)
	reporter.Report(fmt.Sprintf("正在同步: %s", podcast.Title))
	result := &EpisodeSyncResult{
		PodcastID:    podcast.ID,
		PodcastTitle: podcast.Title,
	}

	// 2. 确定同步模式和基准时间。增量/智能模式只信任单集同步游标
	// LastEpisodeSyncAt：导入和资料检查推进的 LastFetchedAt 不代表单集
	// 进度，用它当游标会跳过尚未入库的旧单集（#399 R1）。
	var lastFetchTime time.Time
	useIncremental := false

	switch config.Mode {
	case SyncModeIncremental:
		useIncremental = true
		lastFetchTime = incrementalEpisodeBaseline(&podcast, config)

	case SyncModeFull:
		useIncremental = false
		// 全量模式，使用很早的时间确保获取所有内容
		lastFetchTime = FullSyncEpoch

	case SyncModeSmart:
		// 智能模式（#605 T7）：日常同步永不退回全量。以任务开始为上界，
		// 初始最多回看 7 天；有单集同步进度则取「进度前 24 小时」与
		// 「7 天边界」的较晚者（24 小时重叠保证窗口边界的修订不遗漏，
		// 单集身份使重叠重处理安全）。无进度、进度过旧或异常同样保持
		// 7 天有界——更早的缺口由补录入口（历史同步任务）显式覆盖。
		useIncremental = true
		lastFetchTime = dailyEpisodeWindowStart(&podcast, time.Now())
	}

	// A primary failure may use a public recent list or a verified alternative.
	// Last-good snapshots remain diagnostic only.
	fetchStarted := time.Now()
	var fetchResult *feed.FetchResult
	var err error
	// Keep the batch cancellation and the budget installed before episode admission.
	if config.WorkflowJobID != 0 && !feed.HasActiveBudget(fetchCtx) {
		var cancel context.CancelFunc
		fetchCtx, cancel = feed.WithActiveBudget(fetchCtx, WorkflowFeedBudget, nil)
		defer cancel()
	}
	trackPrimary := s.feedReviewsEnabled && (scheduledFeedCycle(ctx) != 0 || config.WorkflowJobID != 0)
	var deferredPrimary, repeatedlyDenied bool
	if trackPrimary {
		denied, verified := s.primaryProbePlan(podcast.ID)
		deferredPrimary, repeatedlyDenied = denied && verified && config.UsePublicEpisodeList, denied
	}
	retryDomain, _ := ctx.Value(fallbackRetryKey{}).(string)
	if retryDomain != "" {
		err = fmt.Errorf("备用来源重试未取得可用内容")
	} else if deferredPrimary {
		err = fmt.Errorf("原订阅地址暂缓复查")
	} else {
		primaryCtx := fetchCtx
		cancelPrimary := func() {}
		if config.WorkflowJobID != 0 && config.UsePublicEpisodeList {
			// Keep a short primary probe while preserving the page's own
			// network allowance when the shared domain is busy.
			budget := 25 * time.Second
			if repeatedlyDenied {
				budget = repeatedPrimaryProbeTimeout
			}
			if end, ok := fetchCtx.Deadline(); ok && time.Until(end)/2 < budget {
				budget = time.Until(end) / 2
			}
			if feed.SharedQueueDomain(podcast.FeedURL) == feed.XiaoyuzhouFeedDomain && budget > 0 {
				primaryCtx = feed.WithOriginLimit(fetchCtx, budget)
			} else {
				primaryCtx, cancelPrimary = context.WithTimeout(fetchCtx, budget)
			}
		}
		if useIncremental {
			fetchResult, err = s.feedFetcher.FetchIncrementalWithContext(primaryCtx, podcast.FeedURL, lastFetchTime)
		} else {
			fetchResult, err = s.feedFetcher.FetchFeedWithContextDetailed(primaryCtx, podcast.FeedURL)
		}
		cancelPrimary()
	}
	if trackPrimary && !deferredPrimary && retryDomain == "" {
		// 受限原地址的复查成功后先核对身份与近期重叠，符合条件才恢复
		// 优先级；未通过时本轮按原地址失败处理并保持升级复查节奏（#756 §03）。
		if err == nil && repeatedlyDenied && !s.verifyPrimaryRecovery(&podcast, fetchResult) {
			logger.Infof("   ⚠️  [%s] 原地址恢复核对未通过（身份或近期重叠不一致）", podcast.Title)
			s.observePrimaryRecoveryRejected(fetchCtx, podcast.ID)
			fetchResult, err = nil, fmt.Errorf("原订阅地址恢复核对未通过（身份或近期重叠不一致）")
		} else {
			s.observePrimary(fetchCtx, podcast.ID, fetchResult, err)
		}
	}
	var publicList bool
	if err != nil {
		var alternative *feed.FetchResult
		alternative, publicList = s.fetchEpisodeFallback(fetchCtx, &podcast, lastFetchTime, useIncremental, config.UsePublicEpisodeList, fetchResult)
		if alternative != nil {
			fetchResult, err = alternative, nil
		}
	}
	if config.WorkflowJobID != 0 {
		logger.Infof("workflow timing job=%d podcast=%d phase=fetch_and_parse ms=%d ok=%t",
			config.WorkflowJobID, podcast.ID, time.Since(fetchStarted).Milliseconds(), err == nil)
	}
	if fetchResult != nil {
		result.FeedAccess = &fetchResult.Access
	}
	if err != nil {
		if useIncremental {
			return result, fmt.Errorf("增量抓取失败: %w", err)
		}
		return result, fmt.Errorf("全量抓取失败: %w", err)
	}
	if config.WorkflowJobID != 0 {
		var cancelStore context.CancelFunc
		ctx, cancelStore = context.WithTimeout(ctx, workflowStoreBudget)
		defer cancelStore()
	}
	selectedFeed := fetchResult.Feed
	items := selectedFeed.Items
	if useIncremental || publicList {
		items = fetchResult.NewItems
	}
	writeStarted := time.Now()
	if err := ctx.Err(); err != nil {
		result.Incomplete = true
		result.StoreMs = new(int64)
		return result, fmt.Errorf("保存前任务已取消: %w", err)
	}
	publicDuplicates := 0
	usingFallback := result.FeedAccess != nil && result.FeedAccess.SourceType == feed.AccessSourceAlternative
	config.verifiedAlternative = usingFallback
	config.startObservation(fetchStarted, result.FeedAccess)
	if publicList {
		config.observation.Source = "public_list"
	}
	// 主订阅恢复后，热缓存、并发合并和进程重启后的新鲜本地副本都可能重放同一批来条。
	// 不能只在第一轮核验。失败后的过期兜底和公开页补集不据此推断来源。
	if s.feedReviewsEnabled && !publicList && result.FeedAccess != nil {
		switch result.FeedAccess.SourceType {
		case feed.AccessSourcePrimary, feed.AccessSourceSharedCache, feed.AccessSourceLocalCache:
			config.priorAlternate = sync.OnceValue(func() capturedMirror { return s.priorMirror(ctx, &podcast) })
		}
	}
	if usingFallback && s.feedReviewsEnabled {
		config.UpdateExisting = false
		config.DeleteMissing = false
		config.preservePrimaryCursor = true
	}
	if publicList {
		listedCount := len(items)
		items, err = s.missingPublicEpisodes(ctx, &podcast, items)
		if err != nil {
			result.Incomplete = true
			elapsed := time.Since(writeStarted).Milliseconds()
			result.StoreMs = &elapsed
			return result, fmt.Errorf("核对小宇宙已收录单集: %w", err)
		}
		publicDuplicates = listedCount - len(items)
		config.UpdateExisting = false
		config.preservePrimaryCursor = true
		if len(items) == 0 {
			s.finishLinkBatch(&podcast)
			result.Skipped = publicDuplicates
			s.noteScheduledCoverage(ctx, &podcast, config.WorkflowJobID, fetchResult)
			elapsed := time.Since(writeStarted).Milliseconds()
			result.StoreMs = &elapsed
			if config.WorkflowJobID != 0 {
				logger.Infof("workflow timing job=%d podcast=%d phase=deduplicate_and_store ms=%d created=0 updated=0 skipped=%d ok=true",
					config.WorkflowJobID, podcast.ID, time.Since(writeStarted).Milliseconds(), result.Skipped)
			}
			return result, nil
		}
	}
	// Only a primary refresh may establish or change the subscription identity.
	// A verified alternative is temporary content and must never rewrite the
	// primary identity. Prewarming is admitted asynchronously and bounded so
	// optional PodcastIndex work cannot extend the workflow's critical path.
	if result.FeedAccess == nil || result.FeedAccess.SourceType == feed.AccessSourcePrimary || result.FeedAccess.SourceType == feed.AccessSourceSharedCache {
		s.persistPodcastFeedIdentity(&podcast, selectedFeed)
		s.scheduleAlternativePrewarm(&podcast)
	}

	updateLastFetchedAt := !publicList && !(usingFallback && s.feedReviewsEnabled) && (result.FeedAccess == nil ||
		(result.FeedAccess.SourceType != feed.AccessSourceLastGood && result.FeedAccess.SourceType != feed.AccessSourceLocalCache))
	episodeResult, err := s.syncPodcastEpisodeItemsWithContext(ctx, &podcast, items, config, updateLastFetchedAt, reporter)
	episodeResult.FeedAccess = result.FeedAccess
	episodeResult.Skipped += publicDuplicates
	result = episodeResult
	elapsed := time.Since(writeStarted).Milliseconds()
	result.StoreMs = &elapsed
	if config.WorkflowJobID != 0 {
		logger.Infof("workflow timing job=%d podcast=%d phase=deduplicate_and_store ms=%d created=%d updated=%d skipped=%d ok=%t",
			config.WorkflowJobID, podcast.ID, time.Since(writeStarted).Milliseconds(), result.Created, result.Updated, result.Skipped, err == nil)
	}
	if err != nil {
		if config.WorkflowJobID != 0 {
			return result, fmt.Errorf("来源已返回，保存未完成（新增 %d 集，更新 %d 集）: %w", result.Created, result.Updated, err)
		}
		return result, fmt.Errorf("同步单集并写回播客汇总失败: %w", err)
	}

	if result.Errors == 0 {
		s.noteScheduledCoverage(ctx, &podcast, config.WorkflowJobID, fetchResult)
	}
	if s.feedReviewsEnabled && result.Created > 0 {
		now := time.Now().UTC()
		s.db.Model(&models.PodcastFeedReview{}).Where("podcast_id = ? AND outcome = ? AND check_after IS NULL", podcast.ID, "insufficient_evidence").
			Update("check_after", now)
	}
	logger.Infof("单集同步 batch=%s podcast=%d unchanged=%d created=%d updated=%d", result.ChangeBatch, podcast.ID, result.Unchanged, result.Created, result.Updated)
	logger.Infof("✅ 同步完成: %s - 新增: %d, 更新: %d, 跳过: %d, 错误: %d",
		podcast.Title, result.Created, result.Updated, result.Skipped, result.Errors)

	return result, nil
}

func (s *Service) syncPodcastEpisodeItems(podcast *models.Podcast, items []*gofeed.Item, config EpisodeSyncConfig) (*EpisodeSyncResult, error) {
	return s.syncPodcastEpisodeItemsWithContext(context.Background(), podcast, items, config, true, nil)
}

// dailyEpisodeWindowStart 返回日常（智能）同步的窗口下界：最多回看 7 天；
// 有单集同步进度时取「进度前 24 小时」与 7 天边界的较晚者。24 小时重叠
// 保证窗口边界的修订不遗漏，单集身份使重叠重处理安全（#605）。
func dailyEpisodeWindowStart(podcast *models.Podcast, now time.Time) time.Time {
	start := now.AddDate(0, 0, -7)
	if podcast.LastEpisodeSyncAt != nil {
		if withOverlap := podcast.LastEpisodeSyncAt.Add(-24 * time.Hour); withOverlap.After(start) {
			start = withOverlap
		}
	}
	return start
}

// incrementalEpisodeBaseline 返回增量单集同步的时间基准。「自上次更新」
// 使用单集同步游标；配置了最近 N 天范围时使用该窗口起点，保持两种范围
// 语义彼此独立（#399）。
func incrementalEpisodeBaseline(podcast *models.Podcast, config EpisodeSyncConfig) time.Time {
	if config.TimeRangeDays != nil && *config.TimeRangeDays > 0 {
		if config.TimeRangeEnd != nil {
			// Adjacent scheduled runs can start a fraction apart. Recheck a
			// short overlap around the previous cutoff; episode identity makes
			// reprocessing an already stored item safe.
			return config.TimeRangeEnd.AddDate(0, 0, -*config.TimeRangeDays).Add(-time.Minute)
		}
		return time.Now().AddDate(0, 0, -*config.TimeRangeDays)
	}
	if podcast.LastEpisodeSyncAt != nil {
		return *podcast.LastEpisodeSyncAt
	}
	return FullSyncEpoch
}

// syncPodcastEpisodeItemsWithContext 同步单集并在全部所选条目成功提交后推进
// 单集同步游标。单集写入失败、上下文取消或分批截断时游标保持不变，下一次
// 同步重新覆盖未处理范围，保证重试不漏项、不越界（#399）。
// reporter 可为 nil；非 nil 时按窗口上报已按序核对的前缀长度与来源条目总数，
// 供持久任务展示真实处理数量（#462）。
func (s *Service) syncPodcastEpisodeItemsWithContext(ctx context.Context, podcast *models.Podcast, items []*gofeed.Item, config EpisodeSyncConfig, updateLastFetchedAt bool, reporter ProgressReporter) (*EpisodeSyncResult, error) {
	config.startObservation(s.db.NowFunc(), nil)
	result := &EpisodeSyncResult{
		ChangeBatch:  config.observation.Batch,
		PodcastID:    podcast.ID,
		PodcastTitle: podcast.Title,
	}
	defer s.finishLinkBatch(podcast)

	// #605 T7：智能模式在写入前按窗口筛选条目——元数据同步路径直接传入
	// 全量解析结果，没有外层增量视图；这里统一执行 7 天有界过滤，保证
	// 日常入口（批量任务/普通/SSE）的窗口外条目不会被写入。历史补录
	// （HistorySyncManager，Full 模式）不经过此筛选。
	if rules := config.WorkflowRules; rules != nil {
		config.preservePrimaryCursor = true
		eligible := make([]*gofeed.Item, 0, len(items))
		for _, item := range items {
			if item == nil {
				continue
			}
			ep := s.convertGofeedItemToEpisode(podcast, item)
			effective := feedSelectionTime(item)
			if config.WorkflowStart != nil && effective.Before(*config.WorkflowStart) {
				continue
			}
			if config.WorkflowAfter != nil && !effective.After(*config.WorkflowAfter) {
				continue
			}
			if config.TimeRangeEnd != nil && effective.After(*config.TimeRangeEnd) {
				continue
			}
			if rules.MatchesEpisode(ep.Title, ep.ShowNotes, ep.Duration) {
				eligible = append(eligible, item)
			}
		}
		items = eligible
		if rules.MaxResults > 0 && len(items) > 0 {
			times, err := s.workflowSelectionTimes(ctx, podcast.ID, config)
			if err != nil {
				result.Incomplete = true
				return result, fmt.Errorf("读取本轮已有单集失败: %w", err)
			}
			config.workflowSelection = &workflowSelection{stored: times, retryBlocked: config.UpdateExisting}
			sort.SliceStable(items, func(i, j int) bool {
				a, b := feedSelectionTime(items[i]), feedSelectionTime(items[j])
				if a.Equal(b) {
					return sourceEpisodeGUID(podcast.ID, items[i]) > sourceEpisodeGUID(podcast.ID, items[j])
				}
				return a.After(b)
			})
		}
	}
	syncStartedAt := time.Now()
	// 窗口未覆盖到上次游标时（游标缺失或早于窗口），窗口外仍可能有未处理
	// 条目：本次成功也不能推进游标，否则「自上次更新」等依赖游标的范围
	// 会越过未提交区间（#399）。
	windowCoversCursor := true
	if config.Mode == SyncModeSmart {
		windowStart := dailyEpisodeWindowStart(podcast, syncStartedAt)
		windowCoversCursor = podcast.LastEpisodeSyncAt != nil && !windowStart.After(*podcast.LastEpisodeSyncAt)
		filtered := make([]*gofeed.Item, 0, len(items))
		undated := 0
		for _, item := range items {
			if item.PublishedParsed == nil {
				// 日期缺失的条目无法证明在窗口内，不自动当作新集（#605）。
				undated++
				continue
			}
			published := *item.PublishedParsed
			if published.After(windowStart) && !published.After(syncStartedAt) {
				filtered = append(filtered, item)
			}
		}
		if len(filtered) < len(items) {
			logger.Infof("   [%s] 日常同步窗口筛选: %d/%d 条在 7 天窗口内（缺日期 %d 条未处理）",
				podcast.Title, len(filtered), len(items), undated)
		}
		items = filtered
	}

	var cursor *time.Time
	if !config.preservePrimaryCursor && windowCoversCursor {
		cursor = &syncStartedAt
	}
	if err := ctx.Err(); err != nil {
		result.Incomplete = true
		return result, err
	}
	windowSize := config.MaxEpisodesPerPodcast
	if windowSize <= 0 {
		windowSize = len(items)
		if windowSize == 0 {
			windowSize = 1
		}
	}

	var firstWriteErr error
	// 逐窗口处理：只有当前窗口毫无新增/更新且无错误时才继续处理下一窗，
	// 让超过单窗上限的历史尾部能在后续同步中补齐，而不是永远卡在头部。
	// 空抓取结果（如合法空 RSS 或增量无新条目）同样视为覆盖完成并推进游标。
	if len(items) == 0 {
		if err := s.refreshPodcastEpisodeSyncFields(ctx, podcast, updateLastFetchedAt, cursor); err != nil {
			result.Incomplete = true
			return result, err
		}
		return result, nil
	}
	for offset := 0; offset < len(items); offset += windowSize {
		end := offset + windowSize
		truncated := end < len(items)
		if end > len(items) {
			end = len(items)
		}
		window := items[offset:end]

		if ctx.Err() != nil {
			result.Incomplete = true
			firstWriteErr = fmt.Errorf("单集同步被取消: %w", ctx.Err())
			break
		}

		windowErr := s.syncEpisodeWindow(ctx, podcast, window, config, result)
		if firstWriteErr == nil {
			firstWriteErr = windowErr
		}
		if reporter != nil {
			processed := result.Created + result.Updated + result.Skipped
			reporter.ReportProgress(processed, len(items),
				fmt.Sprintf("已核对 %d/%d 个条目", processed, len(items)))
		}
		if windowErr != nil {
			result.Incomplete = true
			break
		}
		if !truncated {
			if err := s.recheckWorkflowLimit(ctx, podcast, config, result, windowSize); err != nil {
				result.Incomplete = true
				firstWriteErr = err
				break
			}
			if err := ctx.Err(); err != nil {
				result.Incomplete = true
				firstWriteErr = err
				break
			}
			// 全部条目成功提交：以本次同步开始时间为游标推进点。
			result.RemainingItems = 0
			if err := s.refreshPodcastEpisodeSyncFields(ctx, podcast, updateLastFetchedAt, cursor); err != nil {
				result.Incomplete = true
				return result, err
			}
			s.scheduleVideoChecks(result.pendingVideo)
			result.pendingVideo = nil
			return result, nil
		}
		// #603 T5：窗口有写入也继续续批（乱序 1,201 集等超窗来源在同一
		// 调用内自动完成，不再要求手动再同步一次）。窗口数受
		// maxEpisodeSyncWindows 防御上限约束；写入让步（#602）保证续批
		// 期间前台读不受饿。游标仍只在全部条目成功提交后推进。
		result.RemainingItems = len(items) - end
		if offset+windowSize >= maxEpisodeSyncWindows*windowSize {
			logger.Infof("   ⚠️  续批达到防御上限 %d 窗，本批处理至 %d/%d，剩余 %d 个待下次同步",
				maxEpisodeSyncWindows, end, len(items), result.RemainingItems)
			result.Incomplete = true
			break
		}
	}

	// Summarize committed rows even after cancellation, with no cursor advance.
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	if err := s.refreshPodcastEpisodeSyncFields(cleanup, podcast, false, nil); err != nil {
		result.Incomplete = true
		return result, errors.Join(firstWriteErr, err)
	}
	if firstWriteErr == nil && config.WorkflowJobID != 0 {
		firstWriteErr = fmt.Errorf("单集保存未完成，剩余 %d 条待复查", result.RemainingItems)
	}
	return result, firstWriteErr
}

// Candidates are already sorted newest first. Keep only references to
// items blocked by the library cutoff until older feed entries are checked.
type workflowSelection struct {
	stored        []time.Time
	deferred      []*gofeed.Item
	alreadyStored int
	retryBlocked  bool
}

func (w *workflowSelection) admit(item *gofeed.Item, slot int) bool {
	if w == nil {
		return true
	}
	// On the second pass the refreshed library includes first-pass inserts.
	boundary := slot + w.alreadyStored
	if boundary > len(w.stored) || feedSelectionTime(item).After(w.stored[boundary-1]) {
		return true
	}
	if w.retryBlocked {
		w.deferred = append(w.deferred, item)
	}
	return false
}

// An existing episode can move down while syncing (e.g. a corrected date).
// Recheck the blocked candidates after all windows, without another fetch.
func (s *Service) recheckWorkflowLimit(ctx context.Context, podcast *models.Podcast, config EpisodeSyncConfig, result *EpisodeSyncResult, windowSize int) error {
	selection := config.workflowSelection
	if selection == nil || len(selection.deferred) == 0 || result.Updated == 0 || result.Created >= config.WorkflowRules.MaxResults {
		return nil
	}
	times, err := s.workflowSelectionTimes(ctx, podcast.ID, config)
	if err != nil {
		return fmt.Errorf("复核节目收录上限失败: %w", err)
	}
	// The best rejected item cannot displace the last available place.
	if len(times) == config.WorkflowRules.MaxResults && !feedSelectionTime(selection.deferred[0]).After(times[len(times)-1]) {
		return nil
	}
	config.workflowSelection = &workflowSelection{stored: times, alreadyStored: result.Created}
	for start := 0; start < len(selection.deferred) && result.Created < config.WorkflowRules.MaxResults; start += windowSize {
		window := selection.deferred[start:min(start+windowSize, len(selection.deferred))]
		// Replace the provisional skips with the actual per-item outcomes.
		result.Skipped -= len(window)
		if err := s.syncEpisodeWindow(ctx, podcast, window, config, result); err != nil {
			return err
		}
	}
	return nil
}

// A retry may receive only the older tail of the feed. Rank it against
// retained library rows, even when their GUIDs are absent from this response.
func (s *Service) workflowSelectionTimes(ctx context.Context, podcastID uint, config EpisodeSyncConfig) ([]time.Time, error) {
	const effective = "julianday(COALESCE(updated_date, published_date))"
	q := s.db.WithContext(ctx).Model(&models.Episode{}).
		Select("published_date,updated_date,title,show_notes,duration").
		Where("podcast_id=? AND collection_only = ?", podcastID, false)
	if config.WorkflowStart != nil {
		q = q.Where(effective+" >= julianday(?)", *config.WorkflowStart)
	}
	if config.WorkflowAfter != nil {
		q = q.Where(effective+" > julianday(?)", *config.WorkflowAfter)
	}
	if config.TimeRangeEnd != nil {
		q = q.Where(effective+" <= julianday(?)", *config.TimeRangeEnd)
	}
	if config.OfficialWorkflowID != 0 {
		claimed := s.db.Model(&models.ReportEpisodeInclusion{}).Select("episode_id").Where("workflow_id=?", config.OfficialWorkflowID)
		q = q.Where("episodes.id NOT IN (?)", claimed)
	}
	rows, err := q.Order(effective + " DESC, id DESC").Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var times []time.Time
	for rows.Next() {
		var ep models.Episode
		if err := q.ScanRows(rows, &ep); err != nil {
			return nil, err
		}
		if !config.WorkflowRules.MatchesEpisode(ep.Title, ep.ShowNotes, ep.Duration) {
			continue
		}
		at := ep.PublishedDate
		if ep.UpdatedDate != nil {
			at = *ep.UpdatedDate
		}
		times = append(times, at)
		if len(times) == config.WorkflowRules.MaxResults {
			break
		}
	}
	return times, rows.Err()
}

func feedSelectionTime(item *gofeed.Item) time.Time {
	if item.UpdatedParsed != nil {
		return *item.UpdatedParsed
	}
	if item.PublishedParsed != nil {
		return *item.PublishedParsed
	}
	return time.Time{}
}

// Keep each committed write visible even when process exit skips cleanup.
// The source cursor and report inclusion are finalized separately.
type workflowProgress struct {
	executionID uint
	result      *EpisodeSyncResult
}

func (p workflowProgress) record(tx *gorm.DB, podcastID uint, created bool) error {
	if p.executionID == 0 {
		return nil
	}
	added := p.result.Created
	if created {
		added++
	}

	history := tx.Model(&models.JobExecution{}).
		Where("id = ? AND podcast_id = ? AND status = ?", p.executionID, podcastID, models.ExecutionStatusRunning).
		UpdateColumns(map[string]any{"episodes_created": added, "episodes_found": p.result.Created + p.result.Updated + 1})
	if history.Error != nil {
		return history.Error
	}
	if history.RowsAffected != 1 {
		return fmt.Errorf("任务执行记录 %d 已失效，停止保存", p.executionID)
	}
	return nil
}

// syncEpisodeWindow 处理一个上限窗口内的单集写入，返回首个写入错误。
func (s *Service) syncEpisodeWindow(ctx context.Context, podcast *models.Podcast, items []*gofeed.Item, config EpisodeSyncConfig, result *EpisodeSyncResult) error {
	config.startObservation(s.db.NowFunc(), nil)
	progress := workflowProgress{executionID: config.WorkflowExecutionID, result: result}
	obs := config.observation
	writtenHere := make(map[uint]bool)
	result.ChangeBatch = obs.Batch
	writesSinceYield := 0
	var checked []uint
	observeCheck := func(id uint) error {
		if id != 0 {
			checked = append(checked, id)
		}
		if len(checked) < 128 && id != 0 {
			return nil
		}
		if len(checked) == 0 {
			return nil
		}
		if err := checkObservedEpisodes(s.db.WithContext(ctx), obs, podcast.ID, checked); err != nil {
			return err
		}
		checked = checked[:0]
		s.yieldAfterWrite(s.db, &writesSinceYield)
		return nil
	}
	episodes := make([]*models.Episode, 0, len(items))
	for _, item := range items {
		episodes = append(episodes, s.convertGofeedItemToEpisode(podcast, item))
	}

	guidLookup := collectEpisodeGUIDs(episodes)
	// 同一批里可能有两集共用旧键。先查新键，旧行只留给原单集。
	oldPublicKeys := make(map[int]string)
	for i, item := range items {
		if item.GUID == "" && xiaoyuzhouEpisodePathSegment(item.Link) != "" {
			key := fallbackEpisodeGUID(podcast.ID, item)
			oldPublicKeys[i] = key
			guidLookup = append(guidLookup, key)
		}
		if key := legacyFallbackGUID(podcast.ID, item); key != "" {
			guidLookup = append(guidLookup, key)
		}
	}
	// A recovered RSS may expose the original ID of a co-production already
	// saved under this show's scoped GUID. Prefer the local record even when
	// the original publisher also has its own copy.
	coProductionGUIDs := make(map[string]string)
	showID := xiaoyuzhouSubscribedPodcastID(podcast)
	if showID != "" {
		for index, item := range items {
			externalID := xiaoyuzhouEpisodeID(item.Link, item.GUID)
			if externalID != "" {
				scopedGUID := feed.XiaoyuzhouCoProductionGUID(showID, externalID)
				if episodes[index].GUID != scopedGUID {
					coProductionGUIDs[episodes[index].GUID] = scopedGUID
					guidLookup = append(guidLookup, scopedGUID)
				}
			}
		}
	}
	existingByGUID, err := s.loadExistingEpisodesByGUID(guidLookup)
	if err != nil {
		logger.Infof("   ❌ 查询已有episodes失败: %v", err)
		result.Errors += len(episodes)
		return fmt.Errorf("查询已有单集失败: %w", err)
	}
	var mirror capturedMirror
	if config.priorAlternate != nil {
		for i, ep := range episodes {
			// 已经按原 GUID 命中和普通 RSS 更新不必读取备用正文。
			if _, found := existingByGUID[ep.GUID]; !found && ep.Duration > 0 && xiaoyuzhouEpisodeID(items[i].Link, items[i].GUID) != "" {
				mirror = config.priorAlternate()
				break
			}
		}
	}
	existingByIdentity, err := s.loadExistingEpisodesByIdentity(podcast.ID, episodes, config.verifiedAlternative, mirror)
	if err != nil {
		logger.Infof("   ❌ 查询已有单集身份失败: %v", err)
		result.Errors += len(episodes)
		return fmt.Errorf("查询已有单集身份失败: %w", err)
	}
	// #600 T2：预解析每条的稳定链接（不带既有值），供「guid 与音频地址同时
	// 变化且缺少期数」时的安全复用核对；只在本窗口出现的链接上批量查询。
	incomingLinks := make([]string, len(items))
	linksForLookup := make([]string, 0, len(items))
	for index, item := range items {
		linkDecision := originallink.Resolve(originallink.Input{
			Feed:    originallink.FeedIdentity{FeedURL: podcast.FeedURL},
			RSSLink: item.Link,
			GUID:    item.GUID,
			Content: item.Content + "\n" + item.Description,
		})
		incomingLinks[index] = linkDecision.URL
		if linkDecision.URL != "" {
			linksForLookup = append(linksForLookup, linkDecision.URL)
		}
	}
	existingByLink, err := s.loadExistingEpisodesByLink(podcast.ID, linksForLookup)
	if err != nil {
		logger.Infof("   ❌ 查询已有单集链接失败: %v", err)
		result.Errors += len(episodes)
		return fmt.Errorf("查询已有单集链接失败: %w", err)
	}
	var priorBackfills map[string]*models.Episode
	if showID != "" && config.UsePublicEpisodeList {
		priorBackfills, err = s.previousXiaoyuzhouBackfills(ctx, podcast.ID, items, episodes, existingByGUID)
		if err != nil {
			result.Errors += len(episodes)
			return fmt.Errorf("核对小宇宙已补回单集: %w", err)
		}
	}
	var firstWriteErr error

	videoCandidates := make([]videoProbeCandidate, 0)

	for index, episode := range episodes {
		if err := ctx.Err(); err != nil {
			return err
		}
		item := items[index]
		if prior := priorBackfills[episode.GUID]; prior != nil {
			if err := s.promoteCollectionEpisode(ctx, prior); err != nil {
				result.Errors++
				return fmt.Errorf("确认小宇宙已补回单集 %d: %w", prior.ID, err)
			}
			result.Skipped++
			continue
		}
		existing, exists := existingByGUID[episode.GUID]
		if item.GUID == "" && xiaoyuzhouEpisodePathSegment(item.Link) == "" {
			candidates := existingByIdentity[episode.GUID]
			if len(candidates) > 1 || (exists && len(candidates) > 0) {
				logger.Infof("节目 %d 缺少单集链接，无法区分同时发布的同名单集，保留原记录待核实", podcast.ID)
				result.Conflicts++
				continue
			}
			if len(candidates) == 1 {
				existing, exists = candidates[0], true
				episode.GUID = existing.GUID
			}
		}
		if key, ok := oldPublicKeys[index]; !exists && ok {
			if prior, found := existingByGUID[key]; found && prior.PodcastID == podcast.ID {
				publicID := xiaoyuzhouEpisodePathSegment(prior.Link)
				if publicID == "" || publicID == xiaoyuzhouEpisodePathSegment(item.Link) {
					existing, exists = prior, true
					episode.GUID = prior.GUID
				}
			}
		}
		if key := legacyFallbackGUID(podcast.ID, item); !exists && key != "" {
			if prior, ok := existingByGUID[key]; ok && matchesLegacyFallback(&prior, episode) {
				// Retain both the ID and the persisted GUID during metadata refresh.
				existing, exists = prior, true
				episode.GUID = prior.GUID
			}
		}
		matchedByIdentity := false
		if !exists || existing.PodcastID != podcast.ID {
			if scoped, ok := existingByGUID[coProductionGUIDs[episode.GUID]]; ok && scoped.PodcastID == podcast.ID {
				existing, exists, matchedByIdentity = scoped, true, true
			}
		}
		ambiguousNumber := false
		if !exists {
			if key, ok := episodeIdentityKey(episode); ok {
				prior, ambiguous := numberedEpisodeMatch(existingByIdentity[key], item)
				ambiguousNumber = ambiguous
				if prior != nil {
					existing, exists, matchedByIdentity = *prior, true, true
				}
			}
		}
		matchedByExternalRef := false
		if !exists {
			// 清单先收录、后续 RSS 提供同一集：创建前复用外部身份映射，
			// 保证笔记、队列和加工产物仍属于同一本地单集（#378）。
			refExisting, refErr := s.findExistingEpisodeByExternalRef(podcast, item)
			if errors.Is(refErr, errExternalRefPodcastMismatch) {
				// 映射归属其他节目：保持既有跨节目拒绝行为，不误合并。
				logger.Infof("   ❌ 跳过episode: %s - 外部身份映射归属其他播客", item.Title)
				result.Errors++
				if firstWriteErr == nil {
					firstWriteErr = fmt.Errorf("外部身份 %q 已属于播客 %d", item.Link, refExisting.PodcastID)
				}
				continue
			}
			if refErr != nil {
				logger.Infof("   ❌ 查询外部身份映射失败: %s - %v", item.Title, refErr)
				result.Errors++
				if firstWriteErr == nil {
					firstWriteErr = fmt.Errorf("查询外部身份映射失败: %w", refErr)
				}
				continue
			}
			if refExisting != nil {
				existing = *refExisting
				exists = true
				matchedByExternalRef = true
			}
		}
		if !exists && ambiguousNumber {
			logger.Infof("   ⚠️  节目 %d 在 %s 有多条同期期号记录，无法确认归属，保留原记录待核实", podcast.ID, episode.PublishedDate.UTC().Format(time.RFC3339Nano))
			result.Conflicts++
			continue
		}
		matchedByLinkFallback := false
		if !exists {
			// #600 T2 安全复用：无期数、guid 与音频地址同时变化的同一集，
			// 仅当同节目内稳定链接唯一命中且标题/发布时间/时长一致时复用原 ID。
			verdict := safeLinkReuse(podcast, episode, incomingLinks[index], existingByLink)
			if verdict.reuse {
				existing = *verdict.existing
				exists = true
				matchedByLinkFallback = true
				logger.Infof("   🔗 稳定链接复用既有单集 %d: %s（%s）", existing.ID, item.Title, verdict.reason)
			} else if verdict.ambiguous {
				// 有歧义（复用链接）时显式记录可查原因，本条不新增不覆盖。
				logger.Infof("   ⚠️ 跳过episode: %s - %s", item.Title, verdict.reason)
				result.AmbiguousLinkConflicts++
				result.Conflicts++
				continue
			}
		}

		if !exists && (config.verifiedAlternative || len(mirror) > 0) {
			key := alternativeReviewKey(episode)
			var prior *models.Episode
			if config.verifiedAlternative {
				prior = alternativeReviewCandidate(existingByIdentity[key], episode, incomingLinks[index])
			} else {
				prior = recoveredMirrorCandidate(existingByIdentity[key], episode, incomingLinks[index])
			}
			if prior != nil {
				logger.Infof("单集跨源冲突：任务=%d 节目=%d 保留原集=%d 来条时间=%s 备用先到=%t，标题、时间、时长及正文或完整音频地址重合，待核实", config.WorkflowJobID, podcast.ID, prior.ID, episode.PublishedDate.UTC().Format(time.RFC3339Nano), !config.verifiedAlternative)
				result.Conflicts++
				continue
			}
		}

		if exists && existing.PodcastID != podcast.ID {
			logger.Infof("   ❌ 跳过episode: %s - GUID已属于其他播客", item.Title)
			result.Errors++
			if firstWriteErr == nil {
				firstWriteErr = fmt.Errorf("GUID %q 已属于播客 %d", episode.GUID, existing.PodcastID)
			}
			continue
		}

		if exists && existing.DeletedAt.Valid {
			// Soft-deleted episodes still occupy the unique GUID index. Do not
			// restore them or try to insert a new row with the same GUID.
			logger.Infof("   ⏭️ 跳过已软删除episode: %s", item.Title)
			result.Skipped++
			continue
		}

		if exists && item.GUID == "" && xiaoyuzhouEpisodePathSegment(item.Link) == "" && xiaoyuzhouEpisodePathSegment(existing.Link) != "" {
			episode.Link = existing.Link
		}
		if exists && item.GUID == "" && conflictingFallbackAudio(&existing, episode) {
			logger.Infof("单集 %d 缺少稳定编号且音频归属有冲突，保留原记录待核实", existing.ID)
			result.Conflicts++
			continue
		}

		if exists && existing.CollectionOnly {
			// 普通同步实际识别同一集后转换工作流候选资格；单纯身份核对
			// 不转换。这里只清标识，不刷新同步时间（新增/实质更新规则不变）。
			if err := s.promoteCollectionEpisode(ctx, &existing); err != nil {
				result.Errors++
				return fmt.Errorf("确认清单单集 %d 归属失败: %w", existing.ID, err)
			} else {
				logger.Infof("   🔁 清单收录单集经同步识别: %s", item.Title)
			}
		}

		// 原节目链接统一由解析入口决定：标准 link 优先，Feed 缺失时保留
		// 已有非空值，空值不清除旧链接，增量与全量共用同一规则。
		originalLinkDecision := originallink.Resolve(originallink.Input{
			Feed:         originallink.FeedIdentity{FeedURL: podcast.FeedURL},
			RSSLink:      item.Link,
			GUID:         item.GUID,
			Content:      item.Content + "\n" + item.Description,
			ExistingLink: existing.Link,
		})
		episode.Link = originalLinkDecision.URL
		if originalLinkDecision.Source == originallink.SourceWavPubGUID ||
			originalLinkDecision.Source == originallink.SourceLibsynContent ||
			originalLinkDecision.Source == originallink.SourceExisting {
			logger.Debugf("   🔗 原节目链接解析: %s - %s", item.Title, originalLinkDecision.String())
		}

		if !exists {
			if rules := config.WorkflowRules; rules != nil && rules.MaxResults > 0 {
				// New rows arrive newest first. On ties keep the stored choice
				// so reversed feeds and retries cannot rotate the selection.
				slot := rules.MaxResults - result.Created
				if slot <= 0 || !config.workflowSelection.admit(item, slot) {
					result.Skipped++
					continue
				}
			}
			// 新增
			episode.HistoryImport = config.historyImport
			if err := s.insertObservedEpisode(ctx, podcast, episode, obs, progress); err != nil {
				logger.Infof("   ❌ 创建episode失败: %s - %v", item.Title, err)
				result.Errors++
				if firstWriteErr == nil {
					firstWriteErr = fmt.Errorf("创建单集 %q 失败: %w", item.Title, err)
				}
			} else {
				logger.Infof("   ✅ 新增episode: %s", item.Title)
				result.Created++
				s.yieldAfterWrite(s.db, &writesSinceYield)
				writtenHere[episode.ID] = true
				existingByGUID[episode.GUID] = *episode
				for _, identityKey := range episodeLookupKeys(episode, config.verifiedAlternative) {
					existingByIdentity[identityKey] = append(existingByIdentity[identityKey], *episode)
				}
				if episode.Link != "" {
					existingByLink[episode.Link] = append(existingByLink[episode.Link], *episode)
				}
				videoCandidates = enqueueVideoProbe(videoCandidates, *episode, true, true)
			}
			continue
		}

		if matchedByIdentity || matchedByExternalRef {
			// A source-specific GUID may change when the same episode is read from
			// another platform. Keep the first record intact, including its GUID,
			// primary-source fields, and user-owned fields. The external-ref match
			// keeps the collection-created record and its user-owned state intact.
			logger.Infof("   🔄 跳过跨源重复episode: %s", item.Title)
			result.Skipped++
			videoCandidates = enqueueVideoProbe(videoCandidates, existing, false, false)
			continue
		}

		if exists {
			// A replay is only valid within this window for a repeated GUID.
			observed := obs.Started.UnixNano()
			replay := existing.SourceObservedNS == observed && !writtenHere[existing.ID]
			if obs.Cached || existing.SourceObservedNS > observed || replay {
				result.Skipped++
				continue
			}
			if config.UpdateExisting {
				mergeSourceFields(&existing, episode, config.confirmedRemoval[item])
				fields, triggers := episodesource.Diff(&existing, episode)
				if len(fields) == 0 {
					if err := observeCheck(existing.ID); err != nil {
						return err
					}
					result.Unchanged++
					videoCandidates = enqueueVideoProbe(videoCandidates, existing, false, false)
					continue
				}
				err := updateObservedEpisode(ctx, s.db, obs, &existing, episode, fields, triggers, progress)
				if err != nil {
					logger.Infof("   ❌ 更新episode失败: %s - %v", item.Title, err)
					result.Errors++
					if firstWriteErr == nil {
						firstWriteErr = fmt.Errorf("更新单集 %q 失败: %w", item.Title, err)
					}
				} else {
					if matchedByLinkFallback {
						logger.Infof("   🔗 更新episode（稳定链接复用原单集 %d）: %s", existing.ID, item.Title)
					} else {
						logger.Infof("   🔄 更新episode: %s", item.Title)
					}
					result.Updated++
					writtenHere[episode.ID] = true
					s.yieldAfterWrite(s.db, &writesSinceYield)
					existingByGUID[episode.GUID] = *episode
					for _, oldKey := range episodeLookupKeys(&existing, config.verifiedAlternative) {
						removeEpisodeFromIndex(existingByIdentity, oldKey, existing.ID)
					}
					for _, identityKey := range episodeLookupKeys(episode, config.verifiedAlternative) {
						existingByIdentity[identityKey] = append(existingByIdentity[identityKey], *episode)
					}
					// 链接索引跟随最新行内容，后续批内条目按最新链接核对。
					removeEpisodeFromIndex(existingByLink, existing.Link, existing.ID)
					if episode.Link != "" {
						existingByLink[episode.Link] = append(existingByLink[episode.Link], *episode)
					}
					videoCandidates = enqueueVideoProbe(videoCandidates, *episode, false, episode.VideoAvailability == "")
				}
			} else {
				if err := observeCheck(existing.ID); err != nil {
					return err
				}
				result.Skipped++
				videoCandidates = enqueueVideoProbe(videoCandidates, existing, false, false)
			}
		}
	}

	if err := observeCheck(0); err != nil {
		return err
	}
	if config.WorkflowJobID == 0 {
		s.probeEpisodeVideoAvailability(ctx, videoCandidates)
	} else {
		// Each podcast shares a single probe limit across all write windows.
		remaining := maxVideoProbesPerPodcast - len(result.pendingVideo)
		result.pendingVideo = append(result.pendingVideo, videoCandidates[:min(len(videoCandidates), remaining)]...)
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	if firstWriteErr != nil {
		return firstWriteErr
	}
	return nil
}

func (s *Service) promoteCollectionEpisode(ctx context.Context, episode *models.Episode) error {
	if episode.DeletedAt.Valid || !episode.CollectionOnly {
		return nil
	}
	// The collection entry can be moved or deleted after the feed read.
	// A concurrent promotion of the same identity is already a success.
	target := s.db.WithContext(ctx).Model(&models.Episode{}).
		Where("id = ? AND podcast_id = ? AND guid = ?", episode.ID, episode.PodcastID, episode.GUID)
	result := target.Session(&gorm.Session{}).Where("collection_only = ?", true).Update("collection_only", false)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		var active int64
		if err := target.Where("collection_only = ?", false).Count(&active).Error; err != nil {
			return err
		}
		if active != 1 {
			return fmt.Errorf("单集 %d 已删除或归属发生变化，请重新同步", episode.ID)
		}
	}
	episode.CollectionOnly = false
	return nil
}

func collectEpisodeGUIDs(episodes []*models.Episode) []string {
	seen := make(map[string]struct{}, len(episodes))
	guids := make([]string, 0, len(episodes))

	for _, episode := range episodes {
		if episode.GUID == "" {
			continue
		}
		if _, exists := seen[episode.GUID]; exists {
			continue
		}
		seen[episode.GUID] = struct{}{}
		guids = append(guids, episode.GUID)
	}

	return guids
}

func (s *Service) loadExistingEpisodesByGUID(guids []string) (map[string]models.Episode, error) {
	existingByGUID := make(map[string]models.Episode, len(guids))
	if len(guids) == 0 {
		return existingByGUID, nil
	}

	for start := 0; start < len(guids); start += episodeGUIDLookupBatchSize {
		end := start + episodeGUIDLookupBatchSize
		if end > len(guids) {
			end = len(guids)
		}

		var existingEpisodes []models.Episode
		if err := s.db.Unscoped().Where("guid IN ?", guids[start:end]).Find(&existingEpisodes).Error; err != nil {
			return nil, err
		}

		for _, episode := range existingEpisodes {
			current, exists := existingByGUID[episode.GUID]
			if !exists || (current.DeletedAt.Valid && !episode.DeletedAt.Valid) {
				existingByGUID[episode.GUID] = episode
			}
		}
	}

	return existingByGUID, nil
}

func (s *Service) loadExistingEpisodesByIdentity(podcastID uint, episodes []*models.Episode, verifiedAlternative bool, recovered capturedMirror) (map[string][]models.Episode, error) {
	existingByIdentity := make(map[string][]models.Episode)
	publishedDates := make([]time.Time, 0, len(episodes))
	seenDates := make(map[int64]struct{}, len(episodes))
	durations := make(map[int]struct{})
	for _, episode := range episodes {
		if episode == nil || episode.PublishedDate.IsZero() {
			continue
		}
		// 备用来源需要长简介；主源恢复还可用快照中的完整媒体地址核查。
		if (verifiedAlternative || len(recovered) != 0) && needsMirrorCheck(episode, len(recovered) != 0) {
			durations[episode.Duration] = struct{}{}
		}
		published := episode.PublishedDate.UTC()
		key := published.UnixNano()
		if _, exists := seenDates[key]; exists {
			continue
		}
		seenDates[key] = struct{}{}
		publishedDates = append(publishedDates, published)
	}
	if len(publishedDates) == 0 {
		return existingByIdentity, nil
	}

	var existingEpisodes []models.Episode
	// 仅在核实过的备用源下扩大同节目候选范围。原有期号、标题及公开编号判断仍沿用精确条件。
	lookup := s.db.Where("podcast_id = ?", podcastID)
	if len(durations) > 0 {
		lengthKeys := make([]int, 0, len(durations))
		for d := range durations {
			lengthKeys = append(lengthKeys, d)
		}
		lookup = lookup.Where("(published_date IN ? OR duration IN ?)", publishedDates, lengthKeys)
	} else {
		lookup = lookup.Where("published_date IN ?", publishedDates)
	}
	if err := lookup.Find(&existingEpisodes).Error; err != nil {
		return nil, err
	}
	for _, episode := range existingEpisodes {
		if recovered.matches(&episode) {
			if k := alternativeReviewKey(&episode); k != "" {
				existingByIdentity[k] = append(existingByIdentity[k], episode)
			}
		}
		for _, identityKey := range episodeLookupKeys(&episode, verifiedAlternative) {
			existingByIdentity[identityKey] = append(existingByIdentity[identityKey], episode)
		}
	}
	return existingByIdentity, nil
}

func (s *Service) loadExistingEpisodesByLink(podcastID uint, links []string) (map[string][]models.Episode, error) {
	existingByLink := make(map[string][]models.Episode)
	uniqueLinks := make([]string, 0, len(links))
	seen := make(map[string]struct{}, len(links))
	for _, link := range links {
		if link == "" {
			continue
		}
		if _, exists := seen[link]; exists {
			continue
		}
		seen[link] = struct{}{}
		uniqueLinks = append(uniqueLinks, link)
	}
	for start := 0; start < len(uniqueLinks); start += episodeGUIDLookupBatchSize {
		end := start + episodeGUIDLookupBatchSize
		if end > len(uniqueLinks) {
			end = len(uniqueLinks)
		}
		var existingEpisodes []models.Episode
		if err := s.db.Where("podcast_id = ? AND deleted_at IS NULL AND link IN ?", podcastID, uniqueLinks[start:end]).
			Find(&existingEpisodes).Error; err != nil {
			return nil, err
		}
		for _, episode := range existingEpisodes {
			existingByLink[episode.Link] = append(existingByLink[episode.Link], episode)
		}
	}
	return existingByLink, nil
}

// refreshPodcastEpisodeSyncFields 重算播客单集汇总。仅当
// cursor 非空（全部所选单集成功提交）时推进单集同步游标；资料检查时间
// 只在完整成功的同步中一并刷新，失败与部分完成不伪装成已检查（#399）。
func (s *Service) refreshPodcastEpisodeSyncFields(ctx context.Context, podcast *models.Podcast, updateLastFetchedAt bool, cursor *time.Time) error {
	now := time.Now()
	updates := map[string]interface{}{}
	if updateLastFetchedAt {
		updates["last_fetched_at"] = now
	}
	if cursor != nil {
		updates["last_episode_sync_at"] = *cursor
	}

	// 每次同步都从实际单集重新计算汇总，避免 feed 抓取时间或 RSS
	// updated 字段污染播客列表“最新单集”的发布时间语义。
	var newestEpisode models.Episode
	newestErr := s.db.WithContext(ctx).Where("podcast_id = ?", podcast.ID).
		Select("published_date").
		Order("published_date DESC, id DESC").
		First(&newestEpisode).Error
	if newestErr != nil && !errors.Is(newestErr, gorm.ErrRecordNotFound) {
		return fmt.Errorf("查询最新单集失败: %w", newestErr)
	}
	if newestErr == nil && !newestEpisode.PublishedDate.IsZero() {
		podcast.NewestEpisodeDate = newestEpisode.PublishedDate
		updates["newest_episode_date"] = podcast.NewestEpisodeDate
		logger.Infof("   📅 更新newest_episode_date: %s", podcast.NewestEpisodeDate.Format("2006-01-02 15:04:05"))
	} else {
		podcast.NewestEpisodeDate = time.Time{}
		updates["newest_episode_date"] = nil
	}

	var actualEpisodeCount int64
	if err := s.db.WithContext(ctx).Model(&models.Episode{}).Where("podcast_id = ?", podcast.ID).Count(&actualEpisodeCount).Error; err == nil {
		oldEpisodeCount := podcast.EpisodeCount
		podcast.EpisodeCount = int(actualEpisodeCount)
		updates["episode_count"] = podcast.EpisodeCount
		if oldEpisodeCount != podcast.EpisodeCount {
			logger.Infof("   📊 更新 episode_count: %d → %d", oldEpisodeCount, podcast.EpisodeCount)
		}
	} else {
		return fmt.Errorf("统计单集数量失败: %w", err)
	}

	if err := s.db.WithContext(ctx).Model(&models.Podcast{}).Where("id = ?", podcast.ID).Updates(updates).Error; err != nil {
		return fmt.Errorf("写回播客汇总失败: %w", err)
	}
	if cursor != nil {
		podcast.LastEpisodeSyncAt = cursor
	}
	cache.InvalidatePodcastDetail(podcast.ID)
	return nil
}

// SyncAllPodcastEpisodes 同步所有已订阅podcast的episodes
func (s *Service) SyncAllPodcastEpisodes(reporter ProgressReporter, config EpisodeSyncConfig) error {
	logger.Info("🚀 开始同步所有podcast的episodes...")
	reporter.Report("开始同步所有podcast的episodes...")

	// 1. 获取所有已订阅的podcast
	var podcasts []models.Podcast
	if err := s.db.Where("is_subscribed = ?", true).Find(&podcasts).Error; err != nil {
		errMsg := fmt.Sprintf("获取podcast列表失败: %v", err)
		reporter.ReportError(errMsg)
		return fmt.Errorf("failed to fetch podcasts: %w", err)
	}

	total := len(podcasts)
	if total == 0 {
		reporter.Report("没有已订阅的podcast")
		return nil
	}

	logger.Infof("📊 共 %d 个podcast需要同步episodes", total)
	reporter.Report(fmt.Sprintf("共 %d 个podcast需要同步episodes", total))

	// 2. 准备并发处理
	concurrency := 10
	taskChan := make(chan *models.Podcast, total)
	resultChan := make(chan *EpisodeSyncResult, total)

	var wg sync.WaitGroup

	// 3. 启动worker pool
	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			for podcast := range taskChan {
				logger.Infof("[Worker %d] 处理: %s", workerID, podcast.Title)
				result, err := s.SyncPodcastEpisodes(podcast.ID, reporter, config)
				if err != nil {
					reporter.ReportError(fmt.Sprintf("%s - %v", podcast.Title, err))
					// 返回一个包含错误的结果
					result = &EpisodeSyncResult{
						PodcastID:    podcast.ID,
						PodcastTitle: podcast.Title,
						Errors:       1,
					}
				}
				resultChan <- result
			}
		}(i)
	}

	// 4. 分发任务
	for i := range podcasts {
		taskChan <- &podcasts[i]
	}
	close(taskChan)

	// 5. 收集结果
	totalCreated := 0
	totalUpdated := 0
	totalSkipped := 0
	totalErrors := 0
	processedCount := 0

	go func() {
		wg.Wait()
		close(resultChan)
	}()

	for result := range resultChan {
		processedCount++
		totalCreated += result.Created
		totalUpdated += result.Updated
		totalSkipped += result.Skipped
		totalErrors += result.Errors

		// 报告进度 - 只在有大量新增或更新时才报告具体播客
		if result.Created > 10 || result.Updated > 50 {
			reporter.ReportSuccess(fmt.Sprintf("[%d/%d] %s - 新增: %d, 更新: %d",
				processedCount, total, result.PodcastTitle, result.Created, result.Updated))
		}

		// 每50个podcast报告一次进度（从10改为50）
		if processedCount%50 == 0 || processedCount == total {
			reporter.ReportProgress(processedCount, total, fmt.Sprintf("已处理 %d/%d (新增: %d, 更新: %d)", processedCount, total, totalCreated, totalUpdated))
		}
	}

	// 6. 发送最终结果
	logger.Infof("✅ 所有podcast的episodes同步完成: 新增: %d, 更新: %d, 跳过: %d, 错误: %d",
		totalCreated, totalUpdated, totalSkipped, totalErrors)

	// 发送汇总统计
	totalSuccess := processedCount - totalErrors
	summary := &SyncSummary{
		TotalPodcasts:    total,
		SuccessPodcasts:  totalSuccess,
		FailedPodcasts:   totalErrors,
		SkippedPodcasts:  0, // 单集同步不会跳过podcast
		NoUpdatePodcasts: 0,
		TotalEpisodes:    totalCreated + totalUpdated,
		NewEpisodes:      totalCreated,
		UpdatedEpisodes:  totalUpdated,
	}
	reporter.ReportSummary(summary)

	if totalErrors > 0 {
		return fmt.Errorf("单集同步失败: %d 个播客未完成同步", totalErrors)
	}
	return nil
}

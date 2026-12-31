package sync

import (
	"context"
	"fmt"
	"github.com/mmcdole/gofeed"
	"magicpodcast/internal/episodesource"
	"magicpodcast/internal/logger"
	"strings"
	"sync"
	"time"

	"magicpodcast/internal/feed"
	"magicpodcast/internal/models"
	"magicpodcast/internal/opml"
	"magicpodcast/internal/podcastindex"
	"magicpodcast/internal/scraper"
	"magicpodcast/internal/xyzvideo"

	"gorm.io/gorm"
)

// ImportConfig 导入配置
type ImportConfig struct {
	Concurrency int // 并发数（默认 10）
}

// DefaultImportConfig 默认导入配置
var DefaultImportConfig = ImportConfig{
	Concurrency: 10,
}

// Service 同步服务
type Service struct {
	links             *linkWorker
	importWriteMu     sync.Mutex // serialize identity checks and writes, not network fetches
	db                *gorm.DB
	opmlParser        *opml.Parser
	feedFetcher       *feed.Fetcher
	podcastIndexQuery *podcastindex.Query
	scraper           *scraper.Scraper
	// retryPolicy is the unified outer-retry policy for every Feed fetch in the
	// sync workflow. It is derived from the startup-loaded FeedConfig and is the
	// single source of retryable classification, Retry-After handling, and
	// bounded full-jitter backoff. Tests override it via applyRetryPolicy to
	// inject a no-op sleeper and fixed randomness for determinism.
	retryPolicy feed.RetryPolicy

	feedReviewsEnabled       bool
	reviewReportGap          func(*gorm.DB, *models.FeedGap, time.Time) error
	publicAlternativeFetcher *feed.Fetcher
	fetchPublicAlternative   func(context.Context, string) (*feed.FetchResult, error)
	// fetchPublicListFn 可注入的公开页单集列表抓取（测试与来源回放复用）。
	fetchPublicListFn func(context.Context, string) (*feed.FetchResult, error)
	// fetchVerifiedAlternativeFn 可注入的可信备选核对（覆盖不足补缺用）。
	fetchVerifiedAlternativeFn func(ctx context.Context, podcast *models.Podcast, since time.Time, incremental bool, failure *feed.FetchResult) (*feed.FetchResult, bool)
	stopFeedReviews            context.CancelFunc

	// alternativePrewarm limits best-effort PodcastIndex verification work so a
	// successful bulk refresh never blocks on fallback preparation or opens an
	// unbounded goroutine/query fan-out.
	alternativePrewarmMu  sync.Mutex
	alternativePrewarmSem chan struct{}

	alternativePrewarmWG     sync.WaitGroup
	alternativePrewarmClosed bool

	// episodeSyncSlots 是进程内按节目互斥的单集同步槽（容量 1 的 channel）：
	// 周期工作流与历史同步任务共享同一并发边界，避免同节目并发写单集在
	// GUID 唯一索引上互相造成虚假失败（#462）。条目数以节目库为上界。
	episodeSyncSlots sync.Map

	videoProber  *xyzvideo.Prober
	videoSlots   chan struct{}
	videoContext context.Context
	stopVideo    context.CancelFunc
}

func (s *Service) podcastEpisodeSyncSlot(podcastID uint) chan struct{} {
	if slot, ok := s.episodeSyncSlots.Load(podcastID); ok {
		return slot.(chan struct{})
	}
	slot := make(chan struct{}, 1)
	actual, _ := s.episodeSyncSlots.LoadOrStore(podcastID, slot)
	return actual.(chan struct{})
}

// TryAcquirePodcastEpisodeSync 尝试占用节目的单集同步互斥槽；被占用时立即
// 返回 false，不等待。
func (s *Service) TryAcquirePodcastEpisodeSync(podcastID uint) bool {
	select {
	case s.podcastEpisodeSyncSlot(podcastID) <- struct{}{}:
		return true
	default:
		return false
	}
}

// ReleasePodcastEpisodeSync 释放节目单集同步互斥槽。
func (s *Service) ReleasePodcastEpisodeSync(podcastID uint) {
	<-s.podcastEpisodeSyncSlot(podcastID)
}

// AcquirePodcastEpisodeSync 阻塞占用节目的单集同步互斥槽；ctx 取消时返回
// 错误。调用方必须在完成后调用返回的 release。
func (s *Service) AcquirePodcastEpisodeSync(ctx context.Context, podcastID uint) (func(), error) {
	slot := s.podcastEpisodeSyncSlot(podcastID)
	select {
	case slot <- struct{}{}:
		return func() { <-slot }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// SyncResult 同步结果
type SyncResult struct {
	TotalPodcasts   int `json:"total_podcasts"`
	SuccessPodcasts int `json:"success_podcasts"`
	FailedPodcasts  int `json:"failed_podcasts"`
	StubPodcasts    int `json:"stub_podcasts"`
	SkippedPodcasts int `json:"skipped_podcasts"`
	NewEpisodes     int `json:"new_episodes"`
	// #601：完整的互斥细分与业务结论。BusinessStatus 区分 HTTP 完成与
	// 业务结果：success=全部完成，partial=有节目未完成（单集写入照实保留）。
	NoUpdatePodcasts         int    `json:"no_update_podcasts,omitempty"`
	AccessRestrictedPodcasts int    `json:"access_restricted_podcasts,omitempty"`
	UpdatedEpisodes          int    `json:"updated_episodes,omitempty"`
	UnchangedEpisodes        int    `json:"unchanged_episodes,omitempty"`
	ConflictEpisodes         int    `json:"conflict_episodes,omitempty"`
	EpisodeErrors            int    `json:"episode_errors,omitempty"`
	BusinessStatus           string `json:"business_status,omitempty"`
	// 导入专用统计：合并/冲突/未变化与逐条结果，用于结果对账（#398 R12）。
	MergedPodcasts    int                 `json:"merged_podcasts,omitempty"`
	ConflictPodcasts  int                 `json:"conflict_podcasts,omitempty"`
	UnchangedPodcasts int                 `json:"unchanged_podcasts,omitempty"`
	Entries           []ImportEntryResult `json:"entries,omitempty"`
	Errors            []string            `json:"errors,omitempty"`
}

// EpisodeSyncMode Episode同步模式
type EpisodeSyncMode string

const (
	SyncModeIncremental EpisodeSyncMode = "incremental" // 增量同步
	SyncModeFull        EpisodeSyncMode = "full"        // 全量同步
	SyncModeSmart       EpisodeSyncMode = "smart"       // 智能模式
)

// EpisodeSyncConfig Episode同步配置
const WorkflowFeedBudget = 45 * time.Second

type EpisodeSyncConfig struct {
	observation episodesource.Observation
	// Only an authoritative source with explicit deletion semantics may set these.
	confirmedRemoval      map[*gofeed.Item]map[string]bool
	WorkflowAfter         *time.Time `json:"-"`
	WorkflowStart         *time.Time `json:"-"`
	OfficialWorkflowID    uint       `json:"-"`
	workflowSelection     *workflowSelection
	WorkflowRules         *models.RulesConfig `json:"-"`
	WorkflowJobID         uint                `json:"-"`
	WorkflowExecutionID   uint                `json:"-"`
	Mode                  EpisodeSyncMode     // 同步模式
	MaxEpisodesPerPodcast int                 // 单次同步最大episode数（防止单个podcast过大）
	UpdateExisting        bool                // 是否更新已存在的episode
	DeleteMissing         bool                // 是否删除feed中不存在的episode（谨慎使用）
	TimeRangeDays         *int                // 时间范围（天数），仅在增量模式下使用
	TimeRangeEnd          *time.Time          // 固定工作流的增量范围，等待期间不移动下界

	UsePublicEpisodeList  bool // 周期同步可使用小宇宙公开页面的近期列表
	historyImport         bool
	priorAlternate        func() capturedMirror // 主源恢复时按需核验，多个窗口共用一次本地读取
	verifiedAlternative   bool                  // 只由已验证的备用订阅入口设置
	preservePrimaryCursor bool                  // 近期列表不能证明原 RSS 历史已覆盖
}

// DefaultEpisodeSyncConfig 默认Episode同步配置
var DefaultEpisodeSyncConfig = EpisodeSyncConfig{
	Mode:                  SyncModeSmart,
	MaxEpisodesPerPodcast: 1000,  // 默认最多同步1000个episode
	UpdateExisting:        true,  // 更新已存在的episode
	DeleteMissing:         false, // 不自动删除（安全考虑）
}

// ParseEpisodeSyncMode 解析同步模式字符串，无效值返回默认的 Smart 模式
func ParseEpisodeSyncMode(mode string) EpisodeSyncMode {
	switch mode {
	case "incremental":
		return SyncModeIncremental
	case "full":
		return SyncModeFull
	case "smart":
		return SyncModeSmart
	default:
		return SyncModeSmart
	}
}

// EpisodeSyncResult Episode同步结果
type EpisodeSyncResult struct {
	pendingVideo []videoProbeCandidate

	ChangeBatch  string `json:"change_batch,omitempty"`
	StoreMs      *int64 `json:"-"`
	PodcastID    uint   `json:"podcast_id"`
	PodcastTitle string `json:"podcast_title"`
	Created      int    `json:"created"`             // 新增数量
	Updated      int    `json:"updated"`             // 更新数量
	Unchanged    int    `json:"unchanged,omitempty"` // 内容未变（与守卫跳过区分，#601）
	Conflicts    int    `json:"conflicts,omitempty"` // 身份/复用歧义冲突（不新增不覆盖，#601）
	Skipped      int    `json:"skipped"`             // 跳过数量（软删除、跨源保留等守卫跳过）
	Deleted      int    `json:"deleted"`             // 删除数量
	Errors       int    `json:"errors"`              // 错误数量
	// Incomplete 表示本次没有覆盖所选范围内的全部条目（写入失败、取消或
	// 分批上限截断）。此时单集同步游标不推进，不得把部分完成报为全部完成。
	Incomplete bool `json:"incomplete,omitempty"`
	// RemainingItems 是因单批上限截断后尚未处理的条目数。
	RemainingItems int `json:"remaining_items,omitempty"`
	// AmbiguousLinkConflicts 记录「稳定链接命中多行」的复用歧义跳过数（#600）。
	// 该类条目不新增、不覆盖，原因写入同步日志供核对。
	AmbiguousLinkConflicts int                 `json:"ambiguous_link_conflicts,omitempty"`
	FeedAccess             *feed.AccessOutcome `json:"feed_access,omitempty"`
}

// NewService 创建同步服务
func NewService(db *gorm.DB, podcastIndexPath string) (*Service, error) {
	coordinator := feed.SharedCoordinator()
	attachPersistentLastGood(db, coordinator)
	return NewServiceWithFeedCoordinator(db, podcastIndexPath, coordinator)
}

// attachPersistentLastGood upgrades the shared coordinator's last-good store
// from in-process-only to a tiered (memory L1 + SQLite L2) store so a verified
// Feed snapshot survives a restart. It is best-effort: if the database handle is
// absent, the feed_snapshots table does not yet exist, or the startup-loaded
// FeedConfig explicitly disabled durable persistence, the coordinator keeps its
// in-process store and continues normally. Capacity bounds come from the
// startup-loaded feed.snapshot.bounds.
func attachPersistentLastGood(db *gorm.DB, coordinator *feed.Coordinator) {
	if db == nil || coordinator == nil {
		return
	}
	durable, bounds := feed.SharedSnapshotConfig()
	if !durable {
		return
	}
	if !db.Migrator().HasTable(feed.FeedSnapshotsTableName) {
		return
	}
	sqlDB, err := db.DB()
	if err != nil || sqlDB == nil {
		logger.Infof("Warning: feed last-good persistence unavailable (no db handle): %v", err)
		return
	}
	store, err := feed.NewSQLiteSnapshotStore(sqlDB, feed.LastGoodStoreConfigFromBounds(bounds))
	if err != nil {
		logger.Infof("Warning: feed last-good persistence unavailable: %v", err)
		return
	}
	coordinator.UsePersistentLastGood(store)
}

// NewServiceWithFeedCoordinator keeps the workflow seam testable while the
// normal constructor uses the process-wide Feed coordination boundary.
func NewServiceWithFeedCoordinator(db *gorm.DB, podcastIndexPath string, coordinator *feed.Coordinator) (*Service, error) {
	// PodcastIndex is optional. An empty path means it is not configured; do
	// not let SQLite turn that into an implicit in-memory database because it
	// would incorrectly enable asynchronous alternative-feed prewarming.
	var podcastIndexQuery *podcastindex.Query
	if strings.TrimSpace(podcastIndexPath) != "" {
		var err error
		podcastIndexQuery, err = podcastindex.NewQuery(podcastIndexPath)
		if err != nil {
			logger.Infof("Warning: Failed to initialize PodcastIndex query: %v", err)
			// 不返回错误，继续创建服务（PodcastIndex是可选的）
			podcastIndexQuery = nil
		}
	}

	feedFetcher := feed.NewFetcherWithCoordinator(30*time.Second, coordinator)
	if gateStore := persistentUserAgentGateStore(db); gateStore != nil {
		feedFetcher.SetUserAgentGateStore(gateStore)
	}

	httpConfig := feed.SharedHTTPConfig()
	publicAlternative := feed.NewPublicAlternativeFetcher(coordinator)
	videoCtx, stopVideo := context.WithCancel(context.Background())
	return &Service{
		db:                       db,
		feedReviewsEnabled:       db != nil && db.Migrator().HasTable(&models.PodcastFeedReview{}),
		publicAlternativeFetcher: publicAlternative,
		fetchPublicAlternative:   publicAlternative.FetchPublicAlternative,
		fetchPublicListFn:        feedFetcher.FetchXiaoyuzhouPublicList,
		opmlParser:               opml.NewParser(),
		feedFetcher:              feedFetcher,
		podcastIndexQuery:        podcastIndexQuery,
		scraper:                  scraper.NewScraper(),
		retryPolicy:              feed.SharedRetryPolicy(),
		alternativePrewarmSem:    make(chan struct{}, 2),
		videoSlots:               make(chan struct{}, 2),
		videoContext:             videoCtx,
		stopVideo:                stopVideo,
		videoProber: xyzvideo.NewProber(xyzvideo.ProberConfig{
			Slotter:   coordinator,
			UserAgent: httpConfig.UserAgent,
		}),
	}, nil
}

func persistentUserAgentGateStore(db *gorm.DB) feed.UserAgentGateStore {
	if db == nil || !db.Migrator().HasTable(feed.FeedUserAgentGatesTableName) {
		return nil
	}
	sqlDB, err := db.DB()
	if err != nil || sqlDB == nil {
		logger.Warnf("persistent User-Agent gate unavailable: %v", err)
		return nil
	}
	store, err := feed.NewSQLiteUserAgentGateStore(sqlDB, feed.SharedUserAgentGateRecoveryConfig())
	if err != nil {
		logger.Warnf("persistent User-Agent gate unavailable: %v", err)
		return nil
	}
	return store
}

// applyRetryPolicy replaces the outer-retry policy. It exists for deterministic
// tests (no-op sleeper, fixed randomness, tight budget); production code never
// overrides the policy derived from the startup-loaded FeedConfig.
func (s *Service) applyRetryPolicy(policy feed.RetryPolicy) {
	s.retryPolicy = policy
}

// Close 关闭服务，释放资源
func (s *Service) Close() error {
	if s == nil {
		return nil
	}
	s.alternativePrewarmMu.Lock()
	s.alternativePrewarmClosed = true
	if s.stopVideo != nil {
		s.stopVideo()
	}
	if s.stopFeedReviews != nil {
		s.stopFeedReviews()
	}
	s.alternativePrewarmMu.Unlock()
	s.alternativePrewarmWG.Wait()
	if s.links != nil {
		s.links.cancel()
		<-s.links.done
	}
	if s.podcastIndexQuery != nil {
		return s.podcastIndexQuery.Close()
	}
	return nil
}

// scheduleAlternativePrewarm starts a bounded, best-effort verification after
// a successful import/refresh. The primary sync path does not wait for the
// optional PodcastIndex query or candidate Feed request; Close waits for work
// already admitted so the query handle is never closed underneath a worker.
func (s *Service) scheduleAlternativePrewarm(podcast *models.Podcast) {
	if s != nil && s.feedReviewsEnabled {
		if podcast != nil && podcast.ID != 0 {
			s.ensureFeedReview(podcast.ID)
		}
		return
	}
	if s == nil || podcast == nil || podcast.ID == 0 || s.podcastIndexQuery == nil {
		return
	}

	s.alternativePrewarmMu.Lock()
	if s.alternativePrewarmClosed || s.alternativePrewarmSem == nil {
		s.alternativePrewarmMu.Unlock()
		return
	}
	select {
	case s.alternativePrewarmSem <- struct{}{}:
		copy := *podcast
		s.alternativePrewarmWG.Add(1)
		s.alternativePrewarmMu.Unlock()
		go func() {
			defer s.alternativePrewarmWG.Done()
			defer func() { <-s.alternativePrewarmSem }()
			ctx, cancel := context.WithTimeout(context.Background(), AlternativeLiveQueryTimeout)
			defer cancel()
			s.EnsureAlternativeVerified(ctx, &copy)
		}()
	default:
		// A full queue is an intentional bounded drop. The next healthy refresh
		// or an explicit maintenance call can retry without delaying the caller.
		s.alternativePrewarmMu.Unlock()
	}
}

// SyncAllPodcasts 同步所有订阅的播客（非SSE版本，用于REST API）。
// #601：本轮的业务结果（含部分失败时的实际提交量）以 Summary 为准随结果返回；
// error 只表示「存在未完成的节目」，调用方据此区分 HTTP 完成与业务部分完成。
func (s *Service) SyncAllPodcasts() (*SyncResult, error) {
	result := &SyncResult{}

	reporter := &progressReporter{
		onProgress: func(msg string) {
			logger.Info(msg)
		},
		onError: func(msg string) {
			result.Errors = append(result.Errors, msg)
		},
		onSummary: func(summary *SyncSummary) {
			applySyncSummary(result, summary)
		},
	}

	// 调用SSE版本的同步方法
	err := s.SyncPodcastsMetadataSSE(reporter)
	if err == nil {
		applySyncSummary(result, reporter.summary)
	}
	return result, err
}

// applySyncSummary 把互斥细分写回结果（HTTP 层据此表达业务结论）。
func applySyncSummary(result *SyncResult, summary *SyncSummary) {
	if summary == nil {
		return
	}
	result.TotalPodcasts = summary.TotalPodcasts
	result.SuccessPodcasts = summary.SuccessPodcasts
	result.FailedPodcasts = summary.FailedPodcasts
	result.SkippedPodcasts = summary.SkippedPodcasts
	result.NoUpdatePodcasts = summary.NoUpdatePodcasts
	result.AccessRestrictedPodcasts = summary.AccessRestrictedPodcasts
	result.NewEpisodes = summary.NewEpisodes
	result.UpdatedEpisodes = summary.UpdatedEpisodes
	result.UnchangedEpisodes = summary.UnchangedEpisodes
	result.ConflictEpisodes = summary.ConflictEpisodes
	result.EpisodeErrors = summary.EpisodeErrors
	if summary.FailedPodcasts > 0 || summary.EpisodeErrors > 0 {
		result.BusinessStatus = "partial"
	} else {
		result.BusinessStatus = "success"
	}
}

// progressReporter 简单的进度报告器实现（用于REST API）
type progressReporter struct {
	totalPodcasts    int
	successPodcasts  int
	failedPodcasts   int
	skippedPodcasts  int
	noUpdatePodcasts int
	newEpisodes      int
	updatedEpisodes  int
	totalEpisodes    int
	summary          *SyncSummary
	onProgress       func(msg string)
	onError          func(msg string)
	onSummary        func(summary *SyncSummary)
}

func (r *progressReporter) Report(msg string) {
	if r.onProgress != nil {
		r.onProgress(msg)
	}
}

func (r *progressReporter) ReportSuccess(msg string) {
	if r.onProgress != nil {
		r.onProgress(msg)
	}
}

func (r *progressReporter) ReportError(msg string) {
	if r.onError != nil {
		r.onError(msg)
	}
}

func (r *progressReporter) ReportProgress(current, total int, message string) {
	r.totalPodcasts = total
	if r.onProgress != nil {
		r.onProgress(fmt.Sprintf("[%d/%d] %s", current, total, message))
	}
}

func (r *progressReporter) ReportSkip(reason SkipReason, message string) {
	r.skippedPodcasts++
	if reason == SkipReasonNoUpdate {
		r.noUpdatePodcasts++
	}
}

func (r *progressReporter) ReportSummary(summary *SyncSummary) {
	r.totalPodcasts = summary.TotalPodcasts
	r.successPodcasts = summary.SuccessPodcasts
	r.failedPodcasts = summary.FailedPodcasts
	r.skippedPodcasts = summary.SkippedPodcasts
	r.noUpdatePodcasts = summary.NoUpdatePodcasts
	r.totalEpisodes = summary.TotalEpisodes
	r.newEpisodes = summary.NewEpisodes
	r.updatedEpisodes = summary.UpdatedEpisodes
	r.summary = summary
	if r.onSummary != nil {
		r.onSummary(summary)
	}
}

func (r *progressReporter) Close() {
	// Nothing to close
}

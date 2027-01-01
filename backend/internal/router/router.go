package router

import (
	"magicpodcast/internal/airouting"
	"os"
	"path/filepath"
	"time"

	"magicpodcast/internal/collection"
	"magicpodcast/internal/config"
	"magicpodcast/internal/database"
	"magicpodcast/internal/episodecopilot"
	"magicpodcast/internal/experts"
	"magicpodcast/internal/feed"
	"magicpodcast/internal/handlers"
	"magicpodcast/internal/llm"
	"magicpodcast/internal/logger"
	"magicpodcast/internal/middleware"
	"magicpodcast/internal/notifier"
	"magicpodcast/internal/personidentity"
	"magicpodcast/internal/processing"
	"magicpodcast/internal/repository"
	"magicpodcast/internal/scheduler"

	"gorm.io/gorm"
	"magicpodcast/internal/services"
	syncsvc "magicpodcast/internal/sync"
	"magicpodcast/internal/workflow"

	"github.com/gin-contrib/gzip"
	"github.com/gin-gonic/gin"
)

// 全局scheduler实例
var globalScheduler *scheduler.Scheduler

// 全局PromptManager实例（用于Prompt模板API）
var globalPromptManager *llm.PromptManager

func WithTrial(v *airouting.Live) Option { return func(d *routerDependencies) { d.trial = v } }

type routerDependencies struct {
	trial               *airouting.Live
	searchReader        *gorm.DB
	reportReader        *gorm.DB
	processingService   *processing.Service
	processingCanceler  processing.RunCanceler
	processingScheduler processing.ScheduleStatusProvider
	episodeCopilot      episodecopilot.Module
	personIdentity      personidentity.Module
	experts             experts.Module
	startBackground     func(func() error)
	backgroundReady     func() bool
	localAdminPort      int
}

type Option func(*routerDependencies)

// WithBackgroundStartup hands scheduler startup to the API process, which can
// wait for release ownership while the router is already serving requests.
func WithBackgroundStartup(start func(func() error)) Option {
	return func(dependencies *routerDependencies) {
		dependencies.startBackground = start
	}
}

func WithBackgroundReadiness(ready func() bool) Option {
	return func(dependencies *routerDependencies) {
		dependencies.backgroundReady = ready
	}
}

func WithProcessingModule(
	service *processing.Service,
	canceler processing.RunCanceler,
	schedulers ...processing.ScheduleStatusProvider,
) Option {
	return func(dependencies *routerDependencies) {
		dependencies.processingService = service
		dependencies.processingCanceler = canceler
		if len(schedulers) > 0 {
			dependencies.processingScheduler = schedulers[0]
		}
	}
}

func WithEpisodeCopilotModule(module episodecopilot.Module) Option {
	return func(dependencies *routerDependencies) {
		dependencies.episodeCopilot = module
	}
}

func WithPersonIdentityModule(module personidentity.Module) Option {
	return func(dependencies *routerDependencies) {
		dependencies.personIdentity = module
	}
}

// WithExpertsModule 注入专家库模块（#766 #768）。
func WithExpertsModule(module experts.Module) Option {
	return func(dependencies *routerDependencies) {
		dependencies.experts = module
	}
}

// WithLocalAdminPort 向页面公示本机回环管理监听端口（0=未启用）。
// 仅是端口号，无敏感信息；页面据此直连归属实例的本地监听（#732）。
func WithLocalAdminPort(port int) Option {
	return func(d *routerDependencies) {
		d.localAdminPort = port
	}
}

// WithReportReader keeps long report snapshots off the single runtime connection.
func WithReportReader(reader *gorm.DB) Option {
	return func(d *routerDependencies) { d.reportReader = reader }
}

func WithSearchReader(reader *gorm.DB) Option {
	return func(dependencies *routerDependencies) {
		dependencies.searchReader = reader
	}
}

func workflowPodcastIndexPath(cfg *config.Config) string {
	if cfg == nil {
		return ""
	}
	return cfg.PodcastIndex.Path
}

// feedDiagnosticsEnabled reports whether the protected Feed diagnostics route
// should be registered. It consults the startup-loaded FeedConfig
// (feed.diagnostics.admin_enabled, default true); the loopback-bind +
// Cloudflare Access trust boundary is unchanged.
func feedDiagnosticsEnabled() bool {
	return feed.SharedDiagnosticsConfig().AdminEnabled
}

// SetupRouter 配置并返回路由器
func SetupRouter(options ...Option) *gin.Engine {
	cfg := config.Get()
	dependencies := &routerDependencies{}
	for _, option := range options {
		if option != nil {
			option(dependencies)
		}
	}

	// 设置 Gin 模式
	if cfg.IsProduction() {
		gin.SetMode(gin.ReleaseMode)
	} else {
		gin.SetMode(gin.DebugMode)
	}

	r := gin.New()

	// 中间件
	r.Use(gin.Recovery()) // 恢复 panic
	// Search emits timing and outcome without putting private terms in the API request log.
	r.Use(gin.LoggerWithConfig(gin.LoggerConfig{SkipPaths: []string{"/api/v1/search"}}))
	r.Use(responseCompression())
	r.Use(middleware.CORS()) // CORS 跨域支持

	// 单人服务的高成本操作采用进程内准入控制：不信任客户端身份头，
	// 通过稳定的 409/413/429 错误让前端能明确区分冲突、超限和过快请求。
	resourceLimiter := middleware.NewOperationLimiter()
	backgroundOperation := func(c *gin.Context) {
		if dependencies.backgroundReady != nil && !dependencies.backgroundReady() {
			middleware.ConflictResponse(c, "BACKGROUND_HANDOVER", "正在交接后台任务，请稍后重试")
			c.Abort()
			return
		}
		c.Next()
	}
	syncOperation := resourceLimiter.Middleware("sync", middleware.OperationPolicy{
		MaxConcurrent: 1,
		MaxRequests:   2,
		Window:        time.Minute,
	})
	// 批量任务的取消/重试只改任务行状态，不执行同步：单独限流组，避免被
	// 长时间占用 sync 并发名额的 SSE 同步连接挡住（运行中的取消必须可达）。
	syncControlOperation := resourceLimiter.Middleware("sync-control", middleware.OperationPolicy{
		MaxConcurrent: 1,
		MaxRequests:   10,
		Window:        time.Minute,
	})
	workflowOperation := resourceLimiter.Middleware("workflow", middleware.OperationPolicy{
		MaxConcurrent: 1,
		MaxRequests:   3,
		Window:        time.Minute,
	})
	llmOperation := resourceLimiter.Middleware("llm", middleware.OperationPolicy{
		MaxConcurrent: 1,
		MaxRequests:   5,
		Window:        time.Minute,
	})
	copilotOperation := resourceLimiter.Middleware("episode-copilot", middleware.OperationPolicy{
		MaxConcurrent: 2,
		MaxRequests:   20,
		Window:        time.Minute,
	})
	// 图片代理和封面共用准入、私网阻断与响应大小/类型校验。首屏会并发
	// 拉取多张封面，这里按真实首屏
	// 规模放宽准入，避免瞬时并发被中间件以 409 拒绝而进入 handler 之前。属调度
	// 行为变更，上限取值见 docs/HUMAN_REVIEW_QUEUE.md（issue #14）。
	imageOperation := resourceLimiter.Middleware("image", middleware.OperationPolicy{
		MaxConcurrent: 12,
		MaxRequests:   300,
		Window:        time.Minute,
	})
	cacheOperation := resourceLimiter.Middleware("cache", middleware.OperationPolicy{
		MaxConcurrent: 1,
		MaxRequests:   30,
		Window:        time.Minute,
	})

	// 健康检查
	healthHandler := handlers.NewHealthHandler()
	r.GET("/health", healthHandler.Health)
	r.GET("/live", healthHandler.Live)
	r.GET("/ready", healthHandler.Ready)
	r.GET("/ping", healthHandler.Ping)

	// 图片代理服务
	imageHandler := handlers.NewImageHandler()
	collectionService := collection.NewService(database.GetDB())
	collectionCollages := handlers.NewCollectionCollages(collectionService, imageHandler,
		filepath.Clean(cfg.Database.Path)+".collection-covers")
	image := r.Group("/images")
	{
		image.GET("/proxy", imageOperation, imageHandler.ProxyImage)
		storedCover := imageHandler.StoredCover(database.GetDB())
		image.GET("/covers/:kind/:id/:version", imageOperation, storedCover)
		image.GET("/covers/:kind/:id/:version/:size", imageOperation, storedCover)
		image.GET("/health", imageHandler.Health)
	}

	// API 路由组
	v1 := r.Group("/api/v1")
	{
		discoveryDB := database.GetDB()
		reportDB := dependencies.reportReader
		if reportDB == nil {
			reportDB = discoveryDB
		}
		discoveryLocation := cfg.DiscoveryLocation()
		discoveryHandler := handlers.NewDiscoveryHandler(
			services.NewDiscoveryService(discoveryDB),
			services.NewTriageService(discoveryDB),
			services.NewHomepageReportServiceWithLocation(reportDB, discoveryLocation),
		)
		v1.GET("/discovery/candidates", discoveryHandler.ListCandidates)
		v1.GET("/discovery/candidates/:episodeID", discoveryHandler.GetCandidate)
		v1.GET("/discovery/reports", discoveryHandler.ListHomepageReports)
		v1.GET("/discovery/reports/:id", discoveryHandler.GetHomepageReport)

		// 播客清单：外部发现资料的导入、浏览与按集收录。
		// 第 2、3 票联合验收已于 2026-09-13 通过（采纳→RSS 同 ID 回读、
		// 最近更新/日报隔离证据齐全），收录入口自此开放。
		collectionAdoptionGateOpen := true
		collectionHandler := handlers.NewCollectionHandlerWithAdoption(
			collectionService,
			services.NewCollectionAdoptionService(discoveryDB),
			collectionAdoptionGateOpen,
		).WithCollages(collectionCollages)
		v1.GET("/collections", collectionHandler.List)
		v1.GET("/collections/cover-status", collectionCollages.Status)
		// The API upstream preserves private cache headers. The general image
		// upstream overwrites them and can cache partial art at the edge.
		v1.GET("/collections/cover-image/:id/:file", imageOperation, collectionCollages.Image)
		v1.POST("/collections/preview", middleware.RequestBodyLimit(middleware.DefaultUploadRequestLimitBytes), collectionHandler.Preview)
		v1.POST("/collections", collectionHandler.ConfirmImport)
		v1.GET("/collections/:id", collectionHandler.Get)
		v1.POST("/collections/:id/refresh-preview", collectionHandler.RefreshPreview)
		v1.POST("/collections/:id/apply-refresh", collectionHandler.ApplyRefresh)
		v1.DELETE("/collections/:id", collectionHandler.Delete)
		v1.POST("/collections/:id/items/:itemID/adopt", collectionHandler.AdoptItem)
		v1.GET("/consumption/summary", discoveryHandler.GetQueueSummary)
		v1.GET("/consumption/queues/:queue", discoveryHandler.ListQueue)
		v1.GET("/consumption/completions", discoveryHandler.ListCompletionHistory)
		v1.GET("/consumption/episodes/:episodeID", discoveryHandler.GetConsumptionItem)
		v1.PUT("/consumption/episodes/:episodeID/queue", discoveryHandler.PutQueue)
		v1.PUT("/consumption/episodes/:episodeID/placement", discoveryHandler.PutPlacement)
		v1.POST("/consumption/episodes/:episodeID/completion/undo", discoveryHandler.UndoCompletion)
		v1.DELETE("/consumption/episodes/:episodeID/queue", discoveryHandler.DeleteQueue)
		v1.PUT("/consumption/episodes/:episodeID/dismissed", discoveryHandler.PutDismissed)
		v1.POST("/consumption/episodes/:episodeID/read", discoveryHandler.MarkRead)
		v1.POST("/consumption/episodes/:episodeID/in-progress", discoveryHandler.MarkInProgress)

		processingService := dependencies.processingService
		if processingService == nil {
			processingService = processing.NewService(discoveryDB)
		}
		// API startup remains read-only. The explicitly started processing
		// worker owns restart recovery before it claims durable work.
		processingHandler := handlers.NewProcessingHandler(
			processingService,
			dependencies.processingCanceler,
			dependencies.processingScheduler,
		)
		v1.POST("/episodes/:id/processing-runs", processingHandler.Start)
		v1.GET("/episodes/:id/processing-runs", processingHandler.ListEpisodeRuns)
		v1.GET("/episodes/:id/audio-assets/latest", processingHandler.GetLatestAudio)
		v1.GET("/processing-schedule", processingHandler.GetScheduleStatus)
		v1.GET("/processing-runs/:id", processingHandler.Get)
		v1.POST("/processing-runs/:id/cancel", processingHandler.Cancel)
		v1.POST("/processing-runs/:id/retry", processingHandler.Retry)
		v1.GET("/artifact-sets/:id/media/:mediaId", processingHandler.GetArtifactMedia)
		v1.GET("/artifact-sets/:id/:kind", processingHandler.GetArtifactContent)
		v1.GET("/episodes/:id/artifact-sets/:artifactID", processingHandler.GetEpisodeArtifact)
		v1.POST("/artifact-sets/:id/audio/download", processingHandler.DownloadArtifactAudio)
		v1.POST("/artifact-sets/:id/audio/recovery", processingHandler.RecoverArtifactAudio)
		v1.HEAD("/artifact-sets/:id/audio", processingHandler.GetArtifactAudio)

		episodeCopilotHandler := handlers.NewEpisodeCopilotHandler(
			dependencies.episodeCopilot,
		)
		v1.GET("/episodes/:id/copilot/context", episodeCopilotHandler.Context)
		v1.POST(
			"/episodes/:id/copilot/questions",
			copilotOperation,
			episodeCopilotHandler.Ask,
		)

		personHandler := handlers.NewPersonHandler(dependencies.personIdentity)
		v1.GET("/episodes/:id/people", personHandler.List)
		v1.POST("/episodes/:id/people/prepare", personHandler.Prepare)
		v1.GET("/episodes/:id/people/drafts", personHandler.ReviewHistory)
		v1.POST("/episodes/:id/people/draft", personHandler.Review)
		v1.POST("/episodes/:id/people/apply", personHandler.ApplyReview)
		v1.POST("/episodes/:id/people/manual", personHandler.Manual)
		v1.POST("/episodes/:id/people/:personId/corrections", personHandler.CorrectName)
		v1.POST("/episodes/:id/people/:personId/appearance-corrections", personHandler.CorrectAppearance)
		v1.POST("/episodes/:id/attributions/corrections", personHandler.CorrectAttribution)

		// 专家库路由（#766 #768）。依赖人物模块，未注入时统一 503。
		expertHandler := handlers.NewExpertHandler(dependencies.experts)
		expertsGroup := v1.Group("/experts")
		{
			{
				expertsGroup.GET("", expertHandler.List)
				expertsGroup.POST("", expertHandler.Create)
				expertsGroup.POST("/check-seed", expertHandler.CheckSeed)
				expertsGroup.POST("/discover", expertHandler.Discover)
				expertsGroup.POST("/preview-seeds", expertHandler.PreviewSeeds)
				expertsGroup.GET("/by-person/:personId", expertHandler.ByPerson)
				expertsGroup.GET("/:id", expertHandler.Get)
				expertsGroup.PATCH("/:id", expertHandler.Update)
				expertsGroup.POST("/:id/status", expertHandler.SetStatus)
				expertsGroup.POST("/:id/appearances", expertHandler.AddAppearances)
				expertsGroup.POST("/:id/appearances/:appearanceId/remove", expertHandler.RemoveAppearance)
				expertsGroup.POST("/:id/merge/preview", expertHandler.MergePreview)
				expertsGroup.POST("/:id/merge", expertHandler.Merge)
				expertsGroup.POST("/:id/split/preview", expertHandler.SplitPreview)
				expertsGroup.POST("/:id/split", expertHandler.Split)
				expertsGroup.GET("/:id/operations", expertHandler.Operations)
				expertsGroup.GET("/:id/evidence/:episodeId", expertHandler.EvidencePeople)
				expertsGroup.GET("/:id/tracking", expertHandler.Tracking)
				expertsGroup.POST("/:id/tracking", expertHandler.ReviewTracking)
				expertsGroup.GET("/:id/public", expertHandler.Public)
				expertsGroup.POST("/:id/public/refresh", expertHandler.RefreshPublic)
				expertsGroup.POST("/:id/public/:source/exclude", expertHandler.ExcludePublic)
				expertsGroup.GET("/:id/chat", expertHandler.Chat)
				expertsGroup.POST("/:id/chat", expertHandler.ChatAction)
				expertsGroup.GET("/:id/timeline", expertHandler.Timeline)
				expertsGroup.POST("/:id/extract", expertHandler.ExtractStatements)
				expertsGroup.POST("/:id/rebuild", expertHandler.RebuildStatements)
				expertsGroup.POST("/:id/statements/:statementId/withdraw", expertHandler.WithdrawStatement)
				expertsGroup.POST("/:id/statements/:statementId/restore", expertHandler.RestoreStatement)
				expertsGroup.POST("/:id/undo/preview", expertHandler.UndoPreview)
				expertsGroup.POST("/:id/undo", expertHandler.Undo)
				expertsGroup.DELETE("/:id", expertHandler.Delete)
			}
		}

		// Podcast 路由
		podcastHandler := handlers.NewPodcastHandler()
		episodeHandler := handlers.NewEpisodeHandler()
		v1.GET("/episodes/:id/show-notes", episodeHandler.GetShowNotes)
		podcasts := v1.Group("/podcasts")
		{
			podcasts.GET("", podcastHandler.List)
			podcasts.POST("/batch", podcastHandler.BatchGet)
			podcasts.GET("/:id", podcastHandler.Get)
			podcasts.GET("/:id/episodes", episodeHandler.ListByPodcast)
			podcasts.PUT("/:id/custom-cover", podcastHandler.UpdateCustomCover) // 更新自定义封面
		}

		// Search 路由
		searchHandler := handlers.NewSearchHandler(dependencies.searchReader)
		v1.GET("/search", searchHandler.Search)

		// Tag 路由
		tagHandler := handlers.NewTagHandler()
		tags := v1.Group("/tags")
		{
			tags.GET("", tagHandler.List)
			tags.POST("", tagHandler.Create)
			tags.GET("/:id", tagHandler.Get)
			tags.PUT("/:id", tagHandler.Update)
			tags.DELETE("/:id", tagHandler.Delete)
		}

		// Note 路由
		noteHandler := handlers.NewNoteHandler()
		v1.PUT("/podcasts/:id/notes", noteHandler.UpdatePodcastNotes)
		v1.GET("/podcasts/:id/notes", noteHandler.GetPodcastNotes)
		v1.PUT("/episodes/:id/notes", noteHandler.UpdateEpisodeNotes)
		v1.GET("/episodes/:id/notes", noteHandler.GetEpisodeNotes)

		// 初始化 Repository 容器
		repos, err := repository.NewRepositories()
		if err != nil {
			panic(err) // Repository 初始化失败，无法继续
		}

		// Tag Relation 路由
		tagRelationService := services.NewTagRelationService(repos)
		tagRelationHandler := handlers.NewTagRelationHandler(tagRelationService)
		podcastTags := v1.Group("/podcasts/:id/tags")
		{
			podcastTags.GET("", tagRelationHandler.GetPodcastTags)
			podcastTags.POST("", tagRelationHandler.AddTagToPodcast)
			podcastTags.DELETE("/:tagId", tagRelationHandler.RemoveTagFromPodcast)
		}

		episodeTags := v1.Group("/episodes/:id/tags")
		{
			episodeTags.GET("", tagRelationHandler.GetEpisodeTags)
			episodeTags.POST("", tagRelationHandler.AddTagToEpisode)
			episodeTags.DELETE("/:tagId", tagRelationHandler.RemoveTagFromEpisode)
		}

		// Sync 路由
		// 手动、定时及历史同步共用同档写入保护与补链队列。
		db := database.GetDB()
		syncService, err := syncsvc.NewService(db, workflowPodcastIndexPath(cfg))
		if err != nil {
			panic(err) // 同步服务初始化失败，无法继续
		}
		if os.Getenv("MAGICPODCAST_DISABLE_SCHEDULER") != "1" {
			syncService.StartOriginalLinkWorker()
		}
		syncHandler := handlers.NewSyncHandler(db, syncService)
		sync := v1.Group("/sync")
		{
			sync.POST("/import/preview", middleware.RequestBodyLimit(middleware.DefaultUploadRequestLimitBytes), syncHandler.PreviewOPMLImport)        // 导入预览（只读，不写库）
			sync.POST("/import", middleware.RequestBodyLimit(middleware.DefaultUploadRequestLimitBytes), syncOperation, syncHandler.ImportOPML)        // 导入OPML文件
			sync.POST("/import-sse", middleware.RequestBodyLimit(middleware.DefaultUploadRequestLimitBytes), syncOperation, syncHandler.ImportOPMLSSE) // 导入OPML文件（SSE流式）
			sync.POST("/subscriptions", syncOperation, syncHandler.SyncSubscriptions)                                                                  // 同步所有订阅（启动持久批量任务，#603）
			sync.GET("/batch/latest", syncHandler.GetLatestSyncBatchTask)                                                                              // 最近一个同步批量任务
			sync.GET("/backfill/preview", syncHandler.GetBackfillPreview)                                                                              // 补录候选预览（只读，#605）
			sync.POST("/backfill", syncOperation, syncHandler.StartBackfill)                                                                           // 按所选节目批量启动历史补录（一次请求，#605）
			sync.GET("/batch/:id", syncHandler.GetSyncBatchTask)                                                                                       // 批量任务详情与逐档进度
			sync.POST("/batch/:id/cancel", syncControlOperation, syncHandler.CancelSyncBatchTask)                                                      // 取消批量任务（保留已提交内容）
			sync.POST("/batch/:id/retry", syncControlOperation, syncHandler.RetrySyncBatchTask)                                                        // 重试只补未完成档
			sync.POST("/import/tasks/:id/retry", syncOperation, syncHandler.RetryImportTask)                                                           // 仅重试失败/待同步条目
			sync.GET("/import/tasks/latest", syncHandler.GetLatestImportTask)                                                                          // 最近一次导入任务（页面恢复）
			sync.GET("/import/tasks/:id", syncHandler.GetImportTaskStatus)                                                                             // 导入任务状态与逐条结果
			sync.GET("/import/tasks/:id/new-podcasts", syncHandler.GetImportTaskNewPodcasts)                                                           // 本批实际新建节目（#418）
			sync.GET("/status", syncHandler.GetSyncStatus)                                                                                             // 获取同步状态
			sync.POST("/podcasts/metadata-sse", syncOperation, syncHandler.SyncPodcastsMetadataSSE)                                                    // 同步所有播客元数据（SSE流式，已包含单集同步）
			sync.POST("/episodes", syncOperation, syncHandler.SyncAllEpisodes)                                                                         // 同步所有podcast的episodes（SSE流式）
			sync.POST("/episodes/sync", syncOperation, syncHandler.SyncAllEpisodesNonStreaming)                                                        // 同步所有podcast的episodes（非流式，用于定时任务）
		}

		// Episode Sync 路由（单个podcast的episode同步）
		v1.POST("/podcasts/:id/episodes/sync", syncOperation, syncHandler.SyncPodcastEpisodes) // 启动/复用/重试指定podcast的历史同步任务
		v1.GET("/podcasts/:id/episodes/sync", syncHandler.GetPodcastSyncTask)                  // 查询指定podcast最新历史同步任务

		// Workflow 路由
		// 创建workflow执行器
		handlers.RegisterGrantAdmin(v1, db, dependencies.trial)
		handlers.RegisterPlaybackAdmin(v1, processingService, false)
		v1.GET("/admin/grant/local-port", handlers.LocalPortHandler(dependencies.localAdminPort))
		// 创建邮件通知器
		var emailNotifier *notifier.EmailNotifier
		if cfg.Email.Enabled {
			emailNotifier = notifier.NewEmailNotifier(&cfg.Email)
			logger.Info("📧 邮件通知器已初始化")
		} else {
			logger.Info("📧 邮件通知未启用")
		}

		// 初始化LLM客户端和摘要生成器
		var summarizer workflow.SummarizerInterface
		if cfg.LLM.Enabled {
			llmClient := llm.NewClient(&cfg.LLM)
			globalPromptManager = llm.NewPromptManager(cfg.LLM.PromptsDir)
			summarizer = llm.NewSummarizer(llmClient, globalPromptManager)
			logger.Infof("✅ LLM客户端初始化成功 (Model: %s)", cfg.LLM.DefaultModel)
		} else {
			logger.Info("ℹ️  LLM功能未启用")
		}

		if syncService != nil {
			syncService.SetReportGapReviewer(workflow.EvaluateGap)
		}
		workflowExecutor := workflow.NewExecutor(db, syncService, emailNotifier, summarizer)

		// 创建全局scheduler实例
		globalScheduler = scheduler.NewScheduler(db, workflowExecutor)

		workflowHandler := handlers.NewWorkflowHandler(workflowExecutor, globalScheduler, summarizer)
		workflows := v1.Group("/workflows")
		{
			workflows.GET("", workflowHandler.List)                                                         // 获取工作流列表
			workflows.POST("", backgroundOperation, workflowHandler.Create)                                 // 创建工作流
			workflows.GET("/:id", workflowHandler.Get)                                                      // 获取工作流详情
			workflows.PUT("/:id", backgroundOperation, workflowHandler.Update)                              // 更新工作流
			workflows.DELETE("/:id", backgroundOperation, workflowHandler.Delete)                           // 删除工作流
			workflows.POST("/:id/toggle", backgroundOperation, workflowHandler.Toggle)                      // 启用/禁用工作流
			workflows.GET("/:id/jobs", workflowHandler.ListJobs)                                            // 获取工作流执行历史
			workflows.GET("/patrol/findings", workflowHandler.ListPatrolFindings)                           // 每日巡检结果（#756 §04）
			workflows.POST("/patrol/run", backgroundOperation, workflowHandler.RunPatrolNow)                // 立即执行巡检
			workflows.POST("/:id/podcasts/append", workflowOperation, workflowHandler.AppendPodcasts)       // 追加指定节目成员（#418）
			workflows.POST("/:id/trigger", backgroundOperation, workflowOperation, workflowHandler.Trigger) // 手动触发工作流
		}

		// Job 路由
		v1.GET("/jobs/:id", workflowHandler.GetJob)                                                                           // 获取任务详情
		v1.GET("/jobs/:id/report", workflowHandler.GetJobReport)                                                              // 获取任务报告
		v1.POST("/jobs/:id/compensate-failed", backgroundOperation, workflowOperation, workflowHandler.CompensateFailedFeeds) // partial 仅重试失败 Feed
		v1.POST("/jobs/:id/regenerate-llm", llmOperation, workflowHandler.RegenerateLLMSummary)                               // 重新生成AI摘要

		// Scheduler 路由
		schedulerHandler := handlers.NewSchedulerHandler(globalScheduler)
		schedulers := v1.Group("/scheduler")
		{
			schedulers.POST("/reload", backgroundOperation, schedulerHandler.Reload)
			schedulers.GET("/status", schedulerHandler.GetStatus)
			schedulers.POST("/workflows/:id/pause", backgroundOperation, schedulerHandler.PauseWorkflow)
			schedulers.POST("/workflows/:id/resume", backgroundOperation, schedulerHandler.ResumeWorkflow)
		}

		// Cache 路由
		cacheHandler := handlers.NewCacheHandler()
		cacheGroup := v1.Group("/cache")
		{
			cacheGroup.GET("/stats", cacheOperation, cacheHandler.GetStats)
			cacheGroup.POST("/clear", cacheOperation, cacheHandler.ClearCache)
		}

		// Admin 诊断路由：Feed 抓取可靠性诊断视图。仅暴露有界白名单聚合
		// （计数、延迟分桶、断路状态/转换、conditional-GET、last-good 命中、
		// last-good 容量），不含完整 Feed URL、正文、Cookie、凭据或任意响应头。
		// 访问控制依赖 loopback 绑定（config.Validate 拒绝非 loopback 绑定）+
		// Cloudflare Access；不新增 /metrics，不改变 /health 与 /ready 语义。
		// 入口开关由 feed.diagnostics.admin_enabled 控制，默认开启；关闭后该
		// 路由不再注册，但 /health 与 /ready 语义保持不变。
		if feedDiagnosticsEnabled() {
			var userAgentGateStore feed.UserAgentGateStore
			var userAgentGateMaintenanceStore feed.UserAgentGateMaintenanceStore
			if db != nil && db.Migrator().HasTable(feed.FeedUserAgentGatesTableName) {
				if sqlDB, err := db.DB(); err == nil && sqlDB != nil {
					if store, err := feed.NewSQLiteUserAgentGateStore(sqlDB, feed.SharedUserAgentGateRecoveryConfig()); err == nil {
						userAgentGateStore = store
						userAgentGateMaintenanceStore = store
					} else {
						logger.Warnf("User-Agent gate diagnostics unavailable: %v", err)
					}
				} else if err != nil {
					logger.Warnf("User-Agent gate diagnostics unavailable: %v", err)
				}
			}
			adminFeedDiagnosticsHandler := handlers.NewAdminFeedDiagnosticsHandlerWithUserAgentGateStore(nil, userAgentGateStore)
			v1.GET("/admin/feed-diagnostics", adminFeedDiagnosticsHandler.GetFeedDiagnostics)
			adminUserAgentGateHandler := handlers.NewAdminUserAgentGateHandler(userAgentGateMaintenanceStore)
			v1.POST("/admin/feed-user-agent-gates/probe", adminUserAgentGateHandler.ApproveProbe)
			v1.POST("/admin/feed-user-agent-gates/migrate", adminUserAgentGateHandler.MigrateIdentity)
		}

		// LLM路由
		if globalPromptManager != nil {
			llmClient := llm.NewClient(&cfg.LLM)

			// LLM统计、健康检查和配置验证
			llmStatsHandler := handlers.NewLLMStatsHandler()
			llmHealthHandler := handlers.NewLLMHealthHandler(llmClient)
			llmConfigHandler := handlers.NewLLMConfigHandler(llmClient)

			llm := v1.Group("/llm")
			{
				llm.GET("/stats", llmStatsHandler.GetGlobalLLMStats)
				llm.GET("/health", llmOperation, llmHealthHandler.GetHealth)
				llm.POST("/validate-key", llmOperation, llmConfigHandler.ValidateKey)
				llm.GET("/models", llmConfigHandler.GetModels)
			}

			// Prompt模板路由
			promptTemplateHandler := handlers.NewPromptTemplateHandler(globalPromptManager)
			promptTemplates := v1.Group("/prompt-templates")
			{
				promptTemplates.GET("", promptTemplateHandler.ListTemplates)
				promptTemplates.GET("/:name", promptTemplateHandler.GetTemplate)
				promptTemplates.POST("", promptTemplateHandler.CreateTemplate)
				promptTemplates.PUT("/:name", promptTemplateHandler.UpdateTemplate)
				promptTemplates.DELETE("/:name", promptTemplateHandler.DeleteTemplate)
				promptTemplates.POST("/:name/reset", promptTemplateHandler.ResetTemplate)
			}
		}

		// 托管 Fixture/Snapshot 只用于离线开发与验收，禁止后台调度、
		// missed-run 补偿和任何由启动触发的站外动作。
		// #603 T5 / #604 T6：批量任务 runner 与历史同步管理器都只由显式
		// 任务/登记驱动（导入登记、手动同步、批量任务），与定时调度无关，
		// 调度器禁用（隔离/离线环境）时同样必须可用。
		syncHandler.StartSyncBatchManager()

		if syncService != nil {
			syncsvc.SetHistoryCoverageGuard(func(gdb *gorm.DB, podcastID uint) bool {
				enabled, err := workflow.EnabledCoverageForPodcasts(gdb, []uint{podcastID})
				return err == nil && enabled[podcastID]
			})
		}
		// 历史同步管理器同样只由显式任务驱动：调度器禁用时保持可用。
		if syncService != nil {
			syncsvc.StartHistorySyncManager(db, syncService)
		}
		workflowScheduler := globalScheduler
		schedulerStart := func() error {
			// Feed 复查是每 15 秒一次的周期性站外动作（PodcastIndex 发现与
			// 单集恢复），仍受调度器门禁约束，托管 Profile 下不启动。
			if syncService != nil {
				syncService.StartFeedReviews()
			}
			return workflowScheduler.Start()
		}
		if os.Getenv("MAGICPODCAST_DISABLE_SCHEDULER") == "1" {
			logger.Info("ℹ️  工作流调度器已由托管数据 Profile 禁用；历史同步管理器保持可用")
		} else {
			if dependencies.startBackground != nil {
				dependencies.startBackground(schedulerStart)
			} else {
				go func() {
					if err := schedulerStart(); err != nil {
						logger.Infof("❌ 启动调度器失败: %v", err)
					}
				}()
			}
		}

		return r
	}
}

// responseCompression keeps the production compression policy shared with stream tests.
func responseCompression() gin.HandlerFunc {
	return gzip.Gzip(
		gzip.DefaultCompression,
		gzip.WithExcludedPathsRegexs([]string{
			// gzip v0.0.6 does not flush its compression buffer on HTTP Flush.
			// Progress and verified evidence must reach the client before a long request finishes.
			`^/api/v1/sync/import-sse$`,
			`^/api/v1/episodes/[1-9][0-9]*/copilot/questions$`,
			`^/api/v1/artifact-sets/[1-9][0-9]*/audio$`,
			`^/api/v1/artifact-sets/[1-9][0-9]*/media/[^/]+$`,
		}),
	)
}

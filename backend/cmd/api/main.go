package main

import (
	"context"
	"errors"
	"magicpodcast/internal/airouting"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/joho/godotenv"
	"magicpodcast/internal/codexruntime"
	"magicpodcast/internal/config"
	"magicpodcast/internal/contentsearch"
	"magicpodcast/internal/database"
	"magicpodcast/internal/episodecopilot"
	"magicpodcast/internal/experts"
	"magicpodcast/internal/feed"
	"magicpodcast/internal/handlers"
	"magicpodcast/internal/logger"
	"magicpodcast/internal/personidentity"
	"magicpodcast/internal/processing"
	"magicpodcast/internal/router"
	"magicpodcast/internal/runtimeprofile"
)

// localAdminPort 返回本机回环管理监听端口：默认主端口+13（每实例
// 主端口唯一，本地管理端口随之唯一，多实例互不串扰）；
// MAGICPODCAST_LOCAL_ADMIN_PORT 可显式指定，=0 关闭，非法值关闭。
func localAdminPort(mainPort int) int {
	raw := strings.TrimSpace(os.Getenv("MAGICPODCAST_LOCAL_ADMIN_PORT"))
	if raw == "" {
		if mainPort <= 0 || mainPort+13 > 65535 {
			return 0
		}
		return mainPort + 13
	}
	port, err := strconv.Atoi(raw)
	if err != nil || port <= 0 || port > 65535 {
		return 0
	}
	return port
}

func main() {
	// 加载 .env 文件（如果存在）
	// 优先从当前目录查找，然后从上级目录查找
	envLoaded := false
	if os.Getenv("MAGICPODCAST_SKIP_DOTENV") == "1" {
		logger.Info("ℹ️  .env loading explicitly disabled for managed data profile")
	} else {
		envPaths := []string{".env", "../.env", "../../.env"}
		for _, envPath := range envPaths {
			if err := godotenv.Load(envPath); err == nil {
				logger.Infof("✅ Loaded .env from: %s", envPath)
				envLoaded = true
				break
			}
		}
	}
	if !envLoaded && os.Getenv("MAGICPODCAST_SKIP_DOTENV") != "1" {
		logger.Info("ℹ️  No .env file found, using config file values only")
	}

	// 获取配置文件路径
	configPath := os.Getenv("CONFIG_PATH")
	if configPath == "" {
		configPath = "./configs/config.yaml"
	}

	// 转换为绝对路径
	absPath, err := filepath.Abs(configPath)
	if err != nil {
		logger.Fatalf("Failed to get absolute path for config: %v", err)
	}

	logger.Info("🚀 MagicPodcast Backend starting...")
	logger.Infof("📝 Loading config from: %s", absPath)

	// 加载配置
	cfg, err := config.Load(absPath)
	if err != nil {
		logger.Fatalf("Failed to load config: %v", err)
	}
	if err := cfg.AssertManagedProfileSafe(); err != nil {
		logger.Fatalf("Managed data profile configuration failed closed: %v", err)
	}
	profileMetadata, err := runtimeprofile.Load(cfg.Database.Path, cfg.Server.Mode)
	if err != nil {
		logger.Fatalf("Data profile validation failed: %v", err)
	}

	// 打印配置信息
	logger.Info("✅ Config loaded successfully")
	logger.Infof("   Server Mode: %s", cfg.Server.Mode)
	logger.Infof("   Server Port: %d", cfg.Server.Port)
	logger.Infof("   Data Profile: %s", profileMetadata.Profile)
	logger.Infof("   XYZ API: %s", cfg.XYZAPI.URL)

	// Apply the startup-loaded Feed fetcher / coordinator configuration to the
	// process-wide coordinator and the shared Fetcher HTTP behavior. This runs
	// exactly once, before any Feed fetch and before router setup, so the
	// configured User-Agent, layered timeouts, honest headers, circuit tuning,
	// snapshot bounds, and configured-egress tag are in effect when the
	// workflow first builds its Fetcher. There is no hot reload: changes
	// require a restart.
	if err := feed.ConfigureSharedRuntime(cfg.Feed); err != nil {
		logger.Fatalf("Failed to apply feed config: %v", err)
	}

	// 初始化日志系统
	logger.Info("\n📝 Initializing logger...")
	logger.Init(cfg.Logging.Level, cfg.Logging.Output, cfg.Server.Mode)

	// 初始化数据库
	logger.Info("\n📊 Initializing database...")
	db := database.GetDB() // 初始化数据库连接
	defer database.Close()

	// 普通服务启动只读检查迁移状态，不静默改写数据库结构。结构变化
	// 必须先通过 scripts/migrate-db.sh 显式执行并记录版本。
	if err := database.RequireSchemaReady(db); err != nil {
		logger.Fatalf("Database schema is not ready: %v", err)
	}
	searchReader, err := database.OpenSearchReader(cfg.Database.Path)
	if err != nil {
		logger.Fatalf("Failed to initialize read-only search connection: %v", err)
	}
	if sqlReader, err := searchReader.DB(); err == nil {
		defer sqlReader.Close()
	}
	reportReader, err := database.OpenReadOnly(cfg.Database.Path)
	if err != nil {
		logger.Fatalf("Failed to initialize read-only report connection: %v", err)
	}
	if pool, err := reportReader.DB(); err == nil {
		defer pool.Close()
	}
	if cfg.LLM.Enabled {
		if err := validatePersistedWorkflowLLMConfigs(db, cfg.LLM); err != nil {
			logger.Fatalf("Workflow LLM configuration is invalid: %v", err)
		}
	}

	// 设置路由
	logger.Info("🔧 Setting up routes...")
	var (
		expertLibrary       *experts.Service
		processingWorker    *processing.Worker
		processingScheduler *processing.Scheduler
		processingRuntime   codexruntime.Runtime
		startRouterJobs     func() error
		backgroundReady     atomic.Bool
		trialLive           *airouting.Live
	)
	activation := os.Getenv("MAGICPODCAST_BACKGROUND_ACTIVATION")
	ownershipLock := os.Getenv("MAGICPODCAST_BACKGROUND_LOCK")
	// 本机回环管理监听端口：主端口+13，随实例唯一（#732）。
	localAdminPortNum := localAdminPort(cfg.Server.Port)
	routerOptions := []router.Option{
		router.WithSearchReader(searchReader),
		router.WithReportReader(reportReader),
		router.WithBackgroundStartup(func(start func() error) { startRouterJobs = start }),
		router.WithLocalAdminPort(localAdminPortNum),
	}
	if activation != "" {
		routerOptions = append(routerOptions, router.WithBackgroundReadiness(backgroundReady.Load))
	}
	var processingService *processing.Service
	if cfg.Processing.Enabled {
		var audioStore *processing.DiskAudioStore
		var err error
		if isolation := strings.TrimSpace(os.Getenv("MAGICPODCAST_AUDIO_ISOLATION")); isolation != "" {
			// 仅限隔离验证栈：把真实下载路径指向本机受控音频源（可控替身）。
			audioStore, err = processing.NewDiskAudioStoreForIsolation(db, cfg.Processing.AudioRoot, isolation,
				cfg.Processing.AudioSourceCompat,
				processing.WithAudioAutoRecovery(cfg.Processing.AudioAutoRecovery),
				processing.WithAudioDurationCheckMode(cfg.Processing.AudioDurationCheckMode))
			if err != nil {
				logger.Fatalf("Failed to initialize managed audio isolation: %v", err)
			}
			logger.Warnf("音频隔离解析覆盖已启用（仅限隔离验证环境）：MAGICPODCAST_AUDIO_ISOLATION")
		} else {
			audioStore, err = processing.NewDiskAudioStore(db, cfg.Processing.AudioRoot,
				processing.WithAudioSourceCompat(cfg.Processing.AudioSourceCompat),
				processing.WithAudioAutoRecovery(cfg.Processing.AudioAutoRecovery),
				processing.WithAudioDurationCheckMode(cfg.Processing.AudioDurationCheckMode))
			if err != nil {
				logger.Fatalf("Failed to initialize managed audio: %v", err)
			}
		}
		inputResolver, err := processing.NewManagedAudioInputResolver(
			audioStore,
			cfg.Processing.PipelineVersion,
		)
		if err != nil {
			logger.Fatalf("Failed to initialize processing input resolver: %v", err)
		}
		artifactStore, err := processing.NewDiskArtifactStore(
			cfg.Processing.ArtifactRoot,
		)
		if err != nil {
			logger.Fatalf("Failed to initialize processing artifacts: %v", err)
		}
		if err := os.MkdirAll(cfg.Processing.Runtime.WorkRoot, 0o700); err != nil {
			logger.Fatalf("Failed to initialize Codex Runtime work root: %v", err)
		}
		if err := os.Chmod(cfg.Processing.Runtime.WorkRoot, 0o700); err != nil {
			logger.Fatalf("Failed to protect Codex Runtime work root: %v", err)
		}
		runtimeHost, err := codexruntime.NewProcessHost(
			codexruntime.ProcessHostConfig{
				Command: []string{
					cfg.Processing.Runtime.Python,
					cfg.Processing.Runtime.HostScript,
				},
				WorkRoot:   cfg.Processing.Runtime.WorkRoot,
				HTTPSProxy: cfg.Processing.Runtime.HTTPSProxy,
				Profiles:   codexruntime.DefaultProfiles(),
			},
		)
		if err != nil {
			logger.Fatalf("Failed to initialize Codex Runtime Host: %v", err)
		}
		processingRuntime = runtimeHost
		trial := airouting.NewLive(db, runtimeHost, cfg.Processing.Runtime.WorkRoot, cfg.Processing.Runtime.HTTPSProxy)
		trialLive = trial
		routerOptions = append(routerOptions, router.WithTrial(trial))
		var runtimeAdapter processing.RuntimeAdapter
		localRuntimeAdapter, err := processing.NewLocalRuntimeAdapter(
			runtimeHost,
			cfg.Processing.Runtime.WorkRoot,
		)
		if err != nil {
			logger.Fatalf("Failed to initialize processing Runtime adapter: %v", err)
		}
		runtimeAdapter = localRuntimeAdapter
		// #666-#677 隔离栈：整集提炼用确定性替身（生产路径不走此开关）。
		if strings.TrimSpace(os.Getenv("MAGICPODCAST_RUNTIME_STUB")) != "" {
			logger.Warnf("整集提炼替身已启用（仅限隔离验证环境）：MAGICPODCAST_RUNTIME_STUB")
			runtimeAdapter = processing.NewStubRuntimeAdapter()
		}
		minutesAdapter, err := processing.NewFeishuMinutesAdapter(
			cfg.Processing.LarkCLI,
			cfg.Processing.LarkWorkRoot,
			func(
				ctx context.Context,
				episodeID uint,
			) (string, string, error) {
				audio, resolveErr := audioStore.ResolveReadyAudio(ctx, episodeID)
				return audio.Path, audio.SHA256, resolveErr
			},
		)
		if err != nil {
			logger.Fatalf("Failed to initialize Feishu minutes adapter: %v", err)
		}
		minutesAdapter = minutesAdapter.WithTranscriptParseCompat(cfg.Processing.TranscriptParseCompat)
		minutesAdapter.SetSynthesis(runtimeAdapter)
		minutesAdapter.Trial = trial
		minutesAdapter.SetAudioPlanner(audioStore.PlanAudioParts)
		audioRecovery, err := processing.NewFeishuDriveAudioRecovery(
			db,
			audioStore,
			cfg.Processing.LarkCLI,
		)
		if err != nil {
			logger.Fatalf("Failed to initialize audio recovery: %v", err)
		}
		processingService = processing.NewService(
			db,
			processing.WithProcessingInputResolver(inputResolver),
			processing.WithAudioPreparer(audioStore),
			processing.WithArtifactReader(artifactStore),
			processing.WithAudioRecovery(audioRecovery),
			processing.WithFeishuRetryRecovery(minutesAdapter),
		)
		librarySearch, err := contentsearch.NewService(db)
		if err != nil {
			logger.Fatalf("Failed to initialize content search: %v", err)
		}
		suggester := personidentity.NewRuntimeSuggester(runtimeHost, cfg.Processing.Runtime.WorkRoot)
		suggester.Trial = trial
		personIdentity, err := personidentity.NewService(db, suggester, librarySearch)
		if err != nil {
			logger.Fatalf("Failed to initialize person identity: %v", err)
		}
		personIdentity.WithArtifactReader(artifactStore)
		engine, err := processing.NewEngine(
			processingService,
			minutesAdapter,
			runtimeAdapter,
			artifactStore,
			nil,
			personIdentity,
		)
		if err != nil {
			logger.Fatalf("Failed to initialize processing engine: %v", err)
		}
		if cfg.Processing.AudioAutoRecovery {
			engine = engine.WithAudioAutoRecovery(true)
		}
		processingWorker, err = processing.NewWorker(
			processingService,
			engine,
			audioStore,
			processing.WorkerConfig{
				ScanInterval:         cfg.Processing.WorkerScanInterval,
				ExternalPollInterval: cfg.Processing.ExternalPollInterval,
				BatchSize:            cfg.Processing.WorkerBatchSize,
			},
		)
		if err != nil {
			logger.Fatalf("Failed to initialize processing worker: %v", err)
		}
		processingScheduler, err = processing.NewScheduler(
			db,
			processingService,
			processing.SchedulerConfig{
				Enabled:   cfg.Processing.Schedule.Enabled,
				Cron:      cfg.Processing.Schedule.Cron,
				Timezone:  cfg.Processing.Schedule.Timezone,
				BatchSize: cfg.Processing.Schedule.BatchSize,
				EpisodeID: cfg.Processing.Schedule.EpisodeID,
			},
		)
		if err != nil {
			logger.Fatalf("Failed to initialize Focus processing scheduler: %v", err)
		}
		copilotContextLoader, err := episodecopilot.NewGORMContextLoader(
			db,
			artifactStore,
		)
		if err != nil {
			logger.Fatalf("Failed to initialize episode Copilot context: %v", err)
		}
		expertPeople := experts.TrackingPeople(db, personIdentity)
		expertLibrary, err = experts.NewService(db, expertPeople)
		if err != nil {
			logger.Fatalf("Failed to initialize expert library: %v", err)
		}
		// 观点整理走 订阅通道，人物事实变化后重新核对。
		expertLibrary = expertLibrary.WithPublicResearch(trial, runtimeHost, cfg.Processing.Runtime.WorkRoot).
			WithChatGenerator(&experts.SubscriptionChat{Trial: trial, Runtime: runtimeHost, WorkRoot: cfg.Processing.Runtime.WorkRoot}).
			WithStatementExtractor(&experts.TrialExtractor{
				Trial:    trial,
				Runtime:  runtimeHost,
				WorkRoot: cfg.Processing.Runtime.WorkRoot,
			})
		personIdentity.WithFactsObserver(expertLibrary)
		episodeCopilot, err := episodecopilot.NewService(
			copilotContextLoader,
			runtimeHost,
			cfg.Processing.Runtime.WorkRoot,
			episodecopilot.WithExperts(expertLibrary, expertPeople), episodecopilot.WithTrial(trial), episodecopilot.WithLibrary(personIdentity, librarySearch),
		)
		if err != nil {
			logger.Fatalf("Failed to initialize episode Copilot: %v", err)
		}
		routerOptions = append(
			routerOptions,
			router.WithProcessingModule(
				processingService,
				processingWorker.Canceler(),
				processingScheduler,
			),
			router.WithEpisodeCopilotModule(episodeCopilot),
			router.WithPersonIdentityModule(personIdentity),
			router.WithExpertsModule(expertLibrary),
		)
	}
	r := router.SetupRouter(routerOptions...)

	quit, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	backgroundContext, cancelBackground := context.WithCancel(context.Background())
	defer cancelBackground()
	backgroundErr := make(chan error, 1)
	go func() {
		backgroundErr <- func() error {
			lease, err := acquireBackgroundLease(backgroundContext, activation, ownershipLock)
			if err != nil {
				return err
			}
			backgroundLease = lease
			if processingScheduler != nil {
				if err := processingScheduler.RecoverIncompleteRuns(backgroundContext, time.Now().UTC()); err != nil {
					return err
				}
			}
			if startRouterJobs != nil {
				if err := startRouterJobs(); err != nil {
					if activation != "" {
						return err
					}
					logger.Errorf("Workflow scheduler failed to start: %v", err)
				}
			}
			var tasks []func(context.Context) error
			if expertLibrary != nil {
				for _, worker := range []func(context.Context){expertLibrary.RunTracking, expertLibrary.RunPublicResearch} {
					tasks = append(tasks, func(ctx context.Context) error { worker(ctx); return nil })
				}
			}
			if processingWorker != nil {
				tasks = append(tasks, processingWorker.Run)
			}
			if processingScheduler != nil && cfg.Processing.Schedule.Enabled {
				tasks = append(tasks, processingScheduler.Run)
			}
			return runBackgroundTasks(backgroundContext, func() error {
				backgroundReady.Store(true)
				if activation != "" {
					// 新版本握手。若接管进程在签发许可前退出，守护进程能识别未完成状态。
					if err := os.WriteFile(activation+".patrol-waiting", []byte(strconv.Itoa(os.Getpid())), 0600); err != nil {
						return err
					}
					return os.WriteFile(activation+".owner", []byte(strconv.Itoa(os.Getpid())), 0600)
				}
				return nil
			}, tasks)
		}()
	}()

	listenAddress := net.JoinHostPort(cfg.Server.Host, strconv.Itoa(cfg.Server.Port))

	// 创建 HTTP 服务器
	srv := &http.Server{
		Addr:         listenAddress,
		Handler:      r,
		ReadTimeout:  time.Duration(cfg.Server.ReadTimeout) * time.Second,
		WriteTimeout: time.Duration(cfg.Server.WriteTimeout) * time.Second,
	}

	// 在 goroutine 中启动服务器
	go func() {
		logger.Info("\n🎉 Server started successfully!")
		logger.Infof("   Listening on: http://%s", listenAddress)
		logger.Infof("   Health check: http://%s/health", listenAddress)
		logger.Infof("   API endpoint: http://%s/api/v1/podcasts\n", listenAddress)

		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logger.Fatalf("Failed to start server: %v", err)
		}
	}()

	// 本机回环管理监听（#732）：仅绑定 127.0.0.1，向本机浏览器提供
	// 免管理口令的赠额管理入口。该端口不进入任何隧道或反代配置，
	// 远程链路永远走带口令的主服务。绑定失败只降级为口令访问。
	var localAdmin *http.Server
	if localAdminPortNum > 0 {
		localAdmin = &http.Server{
			Addr:         net.JoinHostPort("127.0.0.1", strconv.Itoa(localAdminPortNum)),
			Handler:      handlers.LocalAdminWithPlayback(db, trialLive, processingService),
			ReadTimeout:  time.Duration(cfg.Server.ReadTimeout) * time.Second,
			WriteTimeout: time.Duration(cfg.Server.WriteTimeout) * time.Second,
		}
		ln, err := net.Listen("tcp", localAdmin.Addr)
		if err != nil {
			logger.Warnf("本机管理监听 %s 不可用（%v）；本机访问将回退为管理口令。", localAdmin.Addr, err)
			localAdmin = nil
		} else {
			logger.Infof("Local admin listener: http://%s", localAdmin.Addr)
			go func() {
				if err := localAdmin.Serve(ln); err != nil && err != http.ErrServerClosed {
					logger.Warnf("Local admin listener stopped: %v", err)
				}
			}()
		}
	}

	backgroundStopped := false
	select {
	case <-quit.Done():
	case err := <-backgroundErr:
		backgroundStopped = true
		if err != nil {
			logger.Errorf("Background jobs stopped: %v", err)
		}
	}

	logger.Info("\n🛑 Shutting down server...")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	backgroundReady.Store(false)
	cancelBackground()
	if err := srv.Shutdown(ctx); err != nil {
		logger.Errorf("Server forced to shutdown: %v", err)
	}
	if localAdmin != nil {
		if err := localAdmin.Shutdown(ctx); err != nil {
			logger.Errorf("Local admin listener forced to shutdown: %v", err)
		}
	}
	if !backgroundStopped {
		select {
		case err := <-backgroundErr:
			if err != nil && !errors.Is(err, context.Canceled) {
				logger.Errorf("Background shutdown failed: %v", err)
			}
		case <-time.After(10 * time.Second):
			logger.Error("Background shutdown timed out")
		}
	}
	if processingRuntime != nil {
		runtimeCtx, runtimeCancel := context.WithTimeout(
			context.Background(),
			10*time.Second,
		)
		if err := processingRuntime.Close(runtimeCtx); err != nil {
			logger.Errorf("Codex Runtime shutdown failed: %v", err)
		}
		runtimeCancel()
	}

	logger.Info("✅ Server exited gracefully")
}

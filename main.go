package main

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"fmt"
	"github.com/QuantumNous/new-api/pkg/relaycapture"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/oauth"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	"github.com/QuantumNous/new-api/pkg/wsmanager"
	"github.com/QuantumNous/new-api/relay"
	"github.com/QuantumNous/new-api/relay/requestplugin"
	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/router"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	_ "github.com/QuantumNous/new-api/setting/performance_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/gin-gonic/gin"
	"github.com/joho/godotenv"

	_ "net/http/pprof"
)

//go:embed web/dist
var buildFS embed.FS

//go:embed web/dist/index.html
var indexPage []byte

// main 邮箱查询进程必须在常规初始化前分流，避免触发托管站迁移和单例任务。常规启动时初始化服务并等待退出信号；本地预览可限定监听地址，退出时等待在途请求结束。
func main() {
	if len(os.Args) == 2 && os.Args[1] == "site-sso-email" {
		if err := serveIssuerEmail(); err != nil {
			log.Fatal(err)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "plugin" {
		os.Exit(jsplugin.RunCLI(os.Args[2:], os.Stdout, os.Stderr))
	}
	startTime := time.Now()
	kitutil.SetLogging(common.SysLog, func(message string) {
		logger.LogError(nil, message)
	})
	kitutil.SetSystemErrorLogging(common.SysError)

	err := InitResources()
	if err != nil {
		common.FatalLog(common.LogText("failed to initialize resources: %s", err.Error()))
		return
	}

	common.SysLog(common.LogText("New API %s started", common.Version))
	if os.Getenv("GIN_MODE") != "debug" {
		gin.SetMode(gin.ReleaseMode)
	}
	if common.DebugEnabled {
		common.SysLog(common.LogText("running in debug mode"))
	}

	kitutil.Debug.Store(common.DebugEnabled)

	defer func() {
		err := model.CloseDB()
		if err != nil {
			common.FatalLog(common.LogText("failed to close database: %s", err.Error()))
		}
	}()

	if common.RedisEnabled {
		// for compatibility with old versions
		common.MemoryCacheEnabled = true
	}
	if common.MemoryCacheEnabled {
		common.SysLog(common.LogText("memory cache enabled"))
		common.SysLog(common.LogText("sync frequency: %d seconds", common.SyncFrequency))

		// Add panic recovery and retry for InitChannelCache
		func() {
			defer func() {
				if r := recover(); r != nil {
					common.SysLog(common.LogText("InitChannelCache panic: %v, retrying once", r))
					// Retry once
					_, _, fixErr := model.FixAbility()
					if fixErr != nil {
						common.FatalLog(common.LogText("InitChannelCache failed: %s", fixErr.Error()))
					}
				}
			}()
			model.InitChannelCache()
		}()

		go model.SyncChannelCache(common.SyncFrequency)
	}
	wsmanager.StartSubscriber(context.Background())

	// Warm pricing after channel cache initialization so Advanced Custom
	// endpoint inference can read cached route settings on first request.
	model.GetPricing()

	// The first plugin sync finishes before the server accepts requests, so no
	// request runs without the uploaded plugins.
	controller.SyncTaskPluginsOnce()

	// Every node reloads a topic within seconds of a write to it on any node.
	// The periodic reloads below stay for writes that do not bump a topic.
	service.RegisterSyncTopic(model.SyncTopicOptions, func(context.Context) error { return model.LoadOptionsFromDatabase() })
	// 蓝绿节点启动时尚未接管任务，先注册同步回调；执行时再由插件调度器核对任务归属。
	if common.MemoryCacheEnabled || common.IsMasterNode || os.Getenv("RETAIL_SLOT") != "" {
		service.RegisterSyncTopic(model.SyncTopicChannels, func(ctx context.Context) error {
			if common.MemoryCacheEnabled {
				model.InitChannelCache()
			}
			return service.ScanScheduledPlugins(ctx)
		})
	}
	service.RegisterSyncTopic(model.SyncTopicAuthz, func(context.Context) error { return authz.ReloadPolicy() })
	service.RegisterSyncTopic(model.SyncTopicPlugins, controller.SyncTaskPluginsOnceContext)
	service.RegisterSyncTopic(model.SyncTopicOAuthProviders, func(context.Context) error { return oauth.LoadCustomProviders() })
	service.RegisterSyncTopic(model.SyncTopicModels, func(context.Context) error {
		model.RefreshPricing()
		return nil
	})
	if !common.RedisEnabled {
		// With Redis every node shares the plan cache.
		service.RegisterSyncTopic(model.SyncTopicSubscriptionPlans, func(context.Context) error { return model.PurgeSubscriptionPlanCache() })
	}
	service.StartNodeSync()

	// 热更新配置
	go model.SyncOptions(common.SyncFrequency)
	go controller.SyncTaskPlugins()

	// 周期性重载授权策略，保证多节点/多 master 部署下权限变更能传播到每个实例
	go authz.StartPolicySync(common.SyncFrequency)

	// 数据看板
	go model.UpdateQuotaData()

	// Report this process as a system instance so the System Info page can show
	// all currently alive nodes in multi-instance deployments.
	service.StartSystemInstanceReporter()

	// Wire task polling adaptor factory (breaks service -> relay import cycle).
	// Must run before the system task runner starts: the async_task_poll handler
	// calls service.RunTaskPollingOnce, which needs this factory set.
	service.GetTaskAdaptorFunc = func(platform constant.TaskPlatform) service.TaskPollingAdaptor {
		a := relay.GetTaskAdaptor(platform)
		if a == nil {
			return nil
		}
		return a
	}
	service.ReportTaskFunc = requestplugin.ReportTask

	// Register the periodic channel test, balance update, upstream model update,
	// and async task polling (Midjourney / Suno / video) jobs as scheduled system tasks
	// (DB-lease dedup across masters + run history), then start the runner that
	// schedules and executes them. Master-only execution and the UpdateTask
	// switch are enforced inside the runner and each handler's Enabled().
	controller.RegisterScheduledSystemTasks()
	taskContext, stopTasks := context.WithCancel(context.Background())
	defer stopTasks()
	tasksDone := startScheduledTasks(taskContext)
	if common.IsRetailSite() {
		// 诊断文件按槽位隔离，每个实例只清理自己的暂存和采样文件。
		go relaycapture.Default.Maintain(taskContext)
	}

	if os.Getenv("BATCH_UPDATE_ENABLED") == "true" {
		common.BatchUpdateEnabled = true
		common.SysLog(common.LogText("batch update enabled with interval %ss", strconv.Itoa(common.BatchUpdateInterval)))
		model.InitBatchUpdater()
	}

	host := os.Getenv("HOST")
	if os.Getenv("ENABLE_PPROF") == "true" {
		gopool.Go(func() {
			log.Println(http.ListenAndServe(net.JoinHostPort(host, "8005"), nil))
		})
		go common.Monitor()
		common.SysLog(common.LogText("pprof enabled"))
	}

	err = common.StartPyroScope()
	if err != nil {
		common.SysError(common.LogText("start pyroscope error : %v", err))
	}

	// Initialize HTTP server
	server := gin.New()
	if err := middleware.ConfigureTrustedProxies(server); err != nil {
		common.FatalLog(common.LogText("failed to configure trusted proxies: %s", err.Error()))
		return
	}
	server.Use(middleware.PanicRecover())
	// This will cause SSE not to work!!!
	//server.Use(gzip.Gzip(gzip.DefaultCompression))
	server.Use(middleware.RequestId())
	server.Use(middleware.Version())
	server.Use(middleware.I18n())
	middleware.SetUpLogger(server)
	InjectUmamiAnalytics()
	InjectGoogleAnalytics()

	// 设置路由
	router.SetRouter(server, router.WebAssets{
		BuildFS:   buildFS,
		IndexPage: indexPage,
	})
	var port = os.Getenv("PORT")
	if port == "" {
		port = strconv.Itoa(*common.Port)
	}

	drain := middleware.NewRequestDrain(server, func(ctx context.Context) error {
		db, err := model.DB.DB()
		if err != nil {
			return err
		}
		return db.PingContext(ctx)
	})
	srv := &http.Server{
		// 默认仍监听全部网卡；预览实例可通过 BIND_ADDRESS 只接受回环连接。
		Addr:    net.JoinHostPort(os.Getenv("BIND_ADDRESS"), port),
		Handler: drain,
	}

	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			common.FatalLog(common.LogText("failed to start HTTP server: %s", err.Error()))
		}
	}()

	time.Sleep(100 * time.Millisecond)

	common.LogStartupSuccess(startTime, host, port)

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	sig := <-quit
	common.SysLog(common.LogText("received signal: %v, shutting down...", sig))
	drain.BeginDrain()
	stopTasks()
	// 保留监听窗口让负载均衡观察 ready=503；新业务请求会拒绝，已开始的流保持原上下文。
	// 默认单机无需等待；多机部署应设置为覆盖健康探测周期的值，最长一分钟。
	drainDelay := max(0, min(60, common.GetEnvOrDefault("SHUTDOWN_DRAIN_SECONDS", 0)))
	if drainDelay > 0 {
		<-time.After(time.Duration(drainDelay) * time.Second)
	}

	// SSE streams may run for minutes; give them time to finish before forced exit
	shutdownTimeout := time.Duration(common.GetEnvOrDefault("SHUTDOWN_TIMEOUT_SECONDS", 120)) * time.Second
	ctx, cancel := shutdownContext(shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		common.SysError(common.LogText("server forced to shutdown: %v", err))
		_ = srv.Close()
	}
	// 强制断开后仍给处理器留出短暂结算/清理时间；仍未退出时直接结束进程，不能先关闭其数据库。
	cleanup, cancelCleanup := shutdownContext(5 * time.Second)
	defer cancelCleanup()
	if err := drain.Wait(cleanup); err != nil {
		common.SysError(common.LogText("HTTP handlers did not finish after shutdown timeout"))
		os.Exit(1)
	}
	select {
	case <-tasksDone:
	case <-cleanup.Done():
		common.SysError(common.LogText("System tasks did not finish after shutdown timeout"))
		os.Exit(1)
	}
	if os.Getenv("RETAIL_SLOT") != "" {
		controller.WaitForStudioRuns()
	}
	if err := controller.WaitForAccountEmails(cleanup); err != nil {
		common.SysError(common.LogText("Timed out waiting for account emails during shutdown"))
	}
	// 内存中的看板数据保存入库，避免重启丢失未落库数据 (issue #5679)
	if common.DataExportEnabled {
		model.SaveQuotaDataCache()
	}
	common.SysLog(common.LogText("server exited"))
}

// shutdownContext 蓝绿实例已从入口摘除，允许断开下游后仍在结算的处理器自然结束；普通实例保留原超时。
func shutdownContext(timeout time.Duration) (context.Context, context.CancelFunc) {
	if os.Getenv("RETAIL_SLOT") != "" {
		return context.WithCancel(context.Background())
	}
	return context.WithTimeout(context.Background(), timeout)
}

// startScheduledTasks 让新实例先提供 HTTP 服务。交接之前不能调用带 sync.Once 的任务入口，否则之后无法再启动。
func startScheduledTasks(ctx context.Context) <-chan struct{} {
	frequencyText := os.Getenv("CHANNEL_UPDATE_FREQUENCY")
	_, err := strconv.Atoi(frequencyText)
	if frequencyText != "" && err != nil {
		common.FatalLog(common.LogText("failed to parse CHANNEL_UPDATE_FREQUENCY: %s", err.Error()))
	}
	start := func() <-chan struct{} {
		// 渠道余额已由系统任务调度。插件刷新也要等蓝绿任务交接，不能由两台实例同时运行。
		service.StartPluginCredentialRefreshTask()
		service.StartAuthArtifactCleanup()
		service.StartCodexCredentialAutoRefreshTask()
		service.StartSubscriptionQuotaResetTask()
		if common.IsRetailSite() {
			go model.WarmRetailUsageHistory(ctx)
			go controller.RunStudioHistoryCleanup(ctx)
			go logger.RunFileRetention(ctx)
		}
		return service.StartSystemTaskRunner(ctx)
	}
	if os.Getenv("RETAIL_SLOT") == "" {
		return start()
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		// 等待期间收到退出信号时，不再拉起进程级的常驻任务。
		if common.WaitRetailTaskOwner(ctx) && ctx.Err() == nil {
			<-start()
		}
	}()
	return done
}

func InjectUmamiAnalytics() {
	analyticsInjectBuilder := &strings.Builder{}
	if os.Getenv("UMAMI_WEBSITE_ID") != "" {
		umamiSiteID := os.Getenv("UMAMI_WEBSITE_ID")
		umamiScriptURL := os.Getenv("UMAMI_SCRIPT_URL")
		if umamiScriptURL == "" {
			umamiScriptURL = "https://analytics.umami.is/script.js"
		}
		analyticsInjectBuilder.WriteString("<script defer src=\"")
		analyticsInjectBuilder.WriteString(umamiScriptURL)
		analyticsInjectBuilder.WriteString("\" data-website-id=\"")
		analyticsInjectBuilder.WriteString(umamiSiteID)
		analyticsInjectBuilder.WriteString("\"></script>")
	}
	analyticsInjectBuilder.WriteString("<!--Umami QuantumNous-->\n")
	analyticsInject := []byte(analyticsInjectBuilder.String())
	placeholder := []byte("<!--umami-->\n")
	indexPage = bytes.ReplaceAll(indexPage, placeholder, analyticsInject)
}

func InjectGoogleAnalytics() {
	analyticsInjectBuilder := &strings.Builder{}
	if os.Getenv("GOOGLE_ANALYTICS_ID") != "" {
		gaID := os.Getenv("GOOGLE_ANALYTICS_ID")
		// Google Analytics 4 (gtag.js)
		analyticsInjectBuilder.WriteString("<script async src=\"https://www.googletagmanager.com/gtag/js?id=")
		analyticsInjectBuilder.WriteString(gaID)
		analyticsInjectBuilder.WriteString("\"></script>")
		analyticsInjectBuilder.WriteString("<script>")
		analyticsInjectBuilder.WriteString("window.dataLayer = window.dataLayer || [];")
		analyticsInjectBuilder.WriteString("function gtag(){dataLayer.push(arguments);}")
		analyticsInjectBuilder.WriteString("gtag('js', new Date());")
		analyticsInjectBuilder.WriteString("gtag('config', '")
		analyticsInjectBuilder.WriteString(gaID)
		analyticsInjectBuilder.WriteString("');")
		analyticsInjectBuilder.WriteString("</script>")
	}
	analyticsInjectBuilder.WriteString("<!--Google Analytics QuantumNous-->\n")
	analyticsInject := []byte(analyticsInjectBuilder.String())
	placeholder := []byte("<!--Google Analytics-->\n")
	indexPage = bytes.ReplaceAll(indexPage, placeholder, analyticsInject)
}

// InitResources 初始化数据库、认证和后台维护；支付补偿复用已初始化的订单库与固定商户配置。
// InitResources 先验证进程的站点边界，再连接数据库并启动对应业务的后台任务。
func InitResources() error {
	// Initialize resources here if needed
	// This is a placeholder function for future resource initialization
	err := godotenv.Load(".env")
	if err != nil {
		if common.DebugEnabled {
			common.SysLog(common.LogText("No .env file found, using default environment variables. If needed, please create a .env file and set the relevant variables."))
		}
	}

	// 加载环境变量
	common.InitEnv()
	if err := common.ValidateSiteMode(); err != nil {
		return err
	}
	if err := common.ValidateRetailSlot(); err != nil {
		return err
	}
	slot := os.Getenv("RETAIL_SLOT")
	if slot != "" {
		// 旧进程清理采样时会删除同目录的 .pending 文件，不能让两个写入者共用该目录。
		relaycapture.Default = relaycapture.NewStore("relay-diagnostics-" + slot)
		// 新进程不会继承管理后台的内存策略。只在零售蓝绿节点开启全 Key 失败采集，
		// 不继承指定会话。如目录不可用，保持旧版接流，不能带着失效的采集策略上线。
		if err := relaycapture.Default.Configure(relaycapture.Policy{Failures: true}); err != nil {
			return fmt.Errorf("initialize retail failure capture: %w", err)
		}
	}

	logger.SetupLogger()

	// Initialize model settings
	ratio_setting.InitRatioSettings()

	service.InitHttpClient()

	// Initialize SQL Database
	err = model.InitDB()
	if err != nil {
		common.FatalLog(common.LogText("failed to initialize database: %s", err.Error()))
		return err
	}
	if slot != "" && model.GetSetup() == nil {
		return errors.New("retail blue-green requires an initialized database")
	}
	// Before the loads below: a write made while they run is reloaded later.
	service.ReadStartupSyncRevisions()
	if err = authz.Init(model.DB); err != nil {
		common.FatalLog(common.LogText("failed to initialize authorization: %s", err.Error()))
		return err
	}
	if common.IsMasterNode {
		// The master rewrote the built-in role policies.
		model.BumpSyncTopic(model.SyncTopicAuthz)
	}
	if common.PasswordLoginEncryptionEnabled {
		if err = model.InitPasswordEncryption(); err != nil {
			common.FatalLog(common.LogText("failed to initialize password encryption: %s", err.Error()))
			return err
		}
	}

	model.CheckSetup()

	// Initialize options, should after model.InitDB()
	if common.IsMasterNode {
		if err := model.MigrateRetiredFrontendOptions(); err != nil {
			common.SysError(common.LogText("failed to migrate retired frontend options: %s", err.Error()))
		}
		if err := model.MigrateSensitiveWords(); err != nil {
			common.SysError(common.LogText("failed to migrate sensitive words: %s", err.Error()))
		}
	}
	model.InitOptionMap()

	// 清理旧的磁盘缓存文件
	if slot == "" {
		common.CleanupOldCacheFiles()
	}

	// Initialize SQL Database
	err = model.InitLogDB()
	if err != nil {
		return err
	}

	// Initialize Redis
	err = common.InitRedisClient()
	if err != nil {
		return err
	}

	perfmetrics.Init()

	// 启动系统监控
	common.StartSystemMonitor()

	// Initialize i18n
	err = i18n.Init()
	if err != nil {
		common.SysError(common.LogText("failed to initialize i18n: %s", err.Error()))
		// Don't return error, i18n is not critical
	} else {
		common.SysLog(common.LogText("i18n initialized with languages: %s", strings.Join(i18n.SupportedLanguages(), ", ")))
	}
	// Register user language loader for lazy loading
	i18n.SetUserLangLoader(model.GetUserLanguage)

	// Load custom OAuth providers from database
	err = oauth.LoadCustomProviders()
	if err != nil {
		common.SysError(common.LogText("failed to load custom OAuth providers: %s", err.Error()))
		// Don't return error, custom OAuth is not critical
		// The node sync loads them again on its first tick.
		service.SyncTopicLoadFailed(model.SyncTopicOAuthProviders, err)
	}

	return nil
}

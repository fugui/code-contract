package main

import (
	"context"
	"flag"
	"log"
	"os"
	"time"

	commonAudit "code-common/backend/audit"
	commonServer "code-common/backend/server"
	commonVersion "code-common/backend/version"
	contract "code-contract"
	"code-contract/config"
	"code-contract/handlers"
	"code-contract/internal/server/decoder"
	"code-contract/internal/server/discovery"
	"code-contract/internal/server/gitclient"
	"code-contract/internal/server/hub"
	"code-contract/internal/server/notify"
	"code-contract/internal/server/topology"
	"code-contract/internal/server/versions"
	"code-contract/models"

	"github.com/gin-gonic/gin"
)

// securityHeadersMiddleware 为响应统一补充浏览器安全防御头 (CSP, Nosniff, Frame-Options)
func securityHeadersMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Writer.Header().Set("X-Content-Type-Options", "nosniff")
		c.Writer.Header().Set("X-Frame-Options", "SAMEORIGIN")
		c.Writer.Header().Set("Content-Security-Policy", "default-src 'self' 'unsafe-inline' 'unsafe-eval' data: blob:;")
		c.Writer.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		c.Next()
	}
}

// RegisterAPIRoutes 集中注册所有开放路由、受保护业务路由与模块管理员路由
func RegisterAPIRoutes(r *gin.Engine) {
	handlers.RegisterAPIRoutes(r)
}

func main() {
	configPath := flag.String("config", "config.yaml", "配置文件路径")
	poolUpgrade := flag.String("pool-upgrade", "", "契约池停写升级，check 只读预检、rehearse 回滚演练、apply 正式切换")
	showVersion := flag.Bool("version", false, "显示版本信息并退出")
	flag.Parse()

	if *showVersion {
		commonVersion.PrintCLI(config.ServiceName)
		os.Exit(0)
	}

	handlers.AppVersion = commonVersion.Short()
	commonVersion.LogStartup(config.ServiceName, "启动微前端业务子服务")

	// 1. 加载配置
	if err := config.LoadConfig(*configPath); err != nil {
		log.Fatalf("[%s] 加载配置失败: %v", config.ServiceName, err)
	}

	if *poolUpgrade != "" {
		db, err := models.OpenDatabase()
		if err != nil {
			log.Fatalf("无法连接待检查的数据库 %v", err)
		}
		if err := versions.RunUpgrade(db, *poolUpgrade, os.Stdout); err != nil {
			log.Fatalf("契约池升级失败 %v", err)
		}
		if *poolUpgrade == "apply" {
			if err := gitclient.RecoverUpgradedPools(context.Background(), db, config.AppConfig.Storage); err != nil {
				log.Fatalf("数据库已切换，目录或解码器校验失败。请保持停写，排障后重跑 apply。%v", err)
			}
			log.Print("数据库已切换，逐池目录与解码器校验通过。请核对预检清单与代表性报文后恢复写入")
		}
		return
	}

	// 2. 初始化数据库与模型自动迁移
	if err := models.InitDB(); err != nil {
		log.Fatalf("[%s] 初始化数据库失败: %v", config.ServiceName, err)
	}

	if err := gitclient.RecoverVersionPools(context.Background(), models.DB, config.AppConfig.Storage); err != nil {
		log.Fatalf("[%s] 恢复契约池失败: %v", config.ServiceName, err)
	}
	// 3. 初始化异步操作审计引擎
	commonAudit.Init(models.DB)

	// 4. 初始化 Protobuf 解码注册中心与 Agent 调度中枢
	decoderReg, err := decoder.NewRegistry(models.DB)
	if err != nil {
		log.Printf("[%s] 初始化 Protobuf 解码中心警告: %v", config.ServiceName, err)
	} else {
		handlers.ResetGlobalDecoderRegistry(decoderReg)
	}

	hubMgr := hub.NewManager(models.DB, &config.AppConfig)
	handlers.ResetGlobalHubManager(hubMgr)

	// 5. 初始化协同录制双轨管道与双层 Diff 重放调度引擎
	assembler, orchestrator, replaySched := handlers.InitRecorderAndDiff(models.DB, decoderReg)

	// 6. 执行主控启动恢复流水线与后台心跳探活 (ADR-03)
	rootCtx, rootCancel := context.WithCancel(context.Background())
	defer rootCancel()

	if decoderReg != nil {
		attrSem := make(chan struct{}, 4)
		decoderReg.SetBreakingObservedHook(func(obs decoder.SchemaBreakingObservation) {
			if obs.EventID == 0 {
				return
			}
			go func(eventID uint64) {
				defer func() {
					if r := recover(); r != nil {
						log.Printf("[%s] 破坏性变更异步 MR 溯源发生 panic: %v", config.ServiceName, r)
					}
				}()
				select {
				case attrSem <- struct{}{}:
					defer func() { <-attrSem }()
				case <-rootCtx.Done():
					return
				}
				ctx, cancel := context.WithTimeout(rootCtx, 30*time.Second)
				defer cancel()
				attributor := gitclient.NewBreakingAttributor(
					models.DB,
					config.AppConfig.Storage.GetCodesDir(),
					config.AppConfig.Storage.SharedWriteEnabled,
				)
				if attrErr := attributor.AttributeEvent(ctx, eventID); attrErr != nil {
					log.Printf("[%s] 破坏性变更 #%d 异步 MR 溯源警告: %v", config.ServiceName, eventID, attrErr)
				}
			}(obs.EventID)
		})
	}

	if recErr := hubMgr.ServerRecoveryPipeline(rootCtx); recErr != nil {
		log.Printf("[%s] 主控恢复流水线执行警告: %v", config.ServiceName, recErr)
	}
	if err := orchestrator.RestoreRecordings(rootCtx); err != nil {
		log.Printf("[%s] 恢复录制失败: %v", config.ServiceName, err)
	}
	if replaySched != nil {
		if reconciled, recErr := replaySched.ReconcileStaleTasks(rootCtx); recErr != nil {
			log.Printf("[%s] 重放滞留任务启动对账失败: %v", config.ServiceName, recErr)
		} else if reconciled > 0 {
			log.Printf("[%s] 重放滞留任务启动对账收敛 %d 条", config.ServiceName, reconciled)
		}
	}
	go orchestrator.WatchRecordings(rootCtx)
	hubMgr.StartHeartbeatLoop(rootCtx)
	reconciler := discovery.NewPhysicalReconciler(models.DB, handlers.GetDiscoveryService())
	reconciler.SetRearmHook(func(ctx context.Context, agentID uint64) {
		_, _ = hubMgr.AutoRearmAgent(ctx, agentID)
	})
	reconciler.Start(rootCtx)
	topology.NewArchElementSyncReconciler(models.DB, nil).StartPeriodicReconciler(rootCtx, 5*time.Minute)
	attrWorker := handlers.InitGlobalAttributionJobWorker(models.DB, decoderReg, handlers.GetGlobalSSEBroker())
	attrWorker.Start(rootCtx)
	syncSched := gitclient.NewSyncScheduler(
		models.DB,
		decoderReg,
		handlers.MakeSSEEventBroadcaster(handlers.GetGlobalSSEBroker()),
		&config.AppConfig,
	)
	syncSched.SetJobBroadcaster(handlers.MakeSyncJobProgressBroadcaster(handlers.GetGlobalSSEBroker()))
	handlers.InitGlobalSyncScheduler(syncSched)
	syncSched.Start(rootCtx)
	broker := handlers.GetGlobalSSEBroker()
	gitclient.InitGlobalPipelineDebouncer(models.DB, syncSched, decoderReg, &config.AppConfig, func(evt gitclient.PipelineProgressEvent) {
		if broker != nil {
			broker.BroadcastProtoPipelineProgress(evt)
		}
	})
	go func(ctx context.Context) {
		notifier := notify.NewDispatcher(models.DB, broker)
		ticker := time.NewTicker(24 * time.Hour)
		defer ticker.Stop()
		// 启动后延迟 30 秒执行首轮历史归档巡检，随后每 24 小时巡检一次（30 天去重由 DB 控制）
		select {
		case <-ctx.Done():
			return
		case <-time.After(30 * time.Second):
			_, _ = gitclient.RunArchivedSchemaReminderCheck(ctx, models.DB, notifier, time.Now().UTC(), config.AppConfig.ProtoPipeline.ArchiveReminderDays)
		}
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				_, _ = gitclient.RunArchivedSchemaReminderCheck(ctx, models.DB, notifier, time.Now().UTC(), config.AppConfig.ProtoPipeline.ArchiveReminderDays)
			}
		}
	}(rootCtx)

	// 7. 基于 code-common/backend/server 启动服务（自动处理 /<ModuleKey> 网关前缀剥离与前端静态产物内嵌托管）
	// TODO(security): 若独立直接暴露于公网环境，请在网关层配置严格 CORS 白名单与全局 API 速率限制
	// TODO(security): 若未来切换 Cookie 会话须挂载 Double-Submit CSRF Token 中间件
	err = commonServer.Run(commonServer.Options{
		ServiceName:       config.ServiceName,
		Prefix:            config.ModuleKey,
		Port:              config.AppConfig.Server.Port,
		GinLog:            config.AppConfig.Server.GinLog,
		ReadTimeout:       config.AppConfig.Server.ReadTimeout,
		ReadHeaderTimeout: config.AppConfig.Server.ReadHeaderTimeout,
		WriteTimeout:      config.AppConfig.Server.WriteTimeout,
		IdleTimeout:       config.AppConfig.Server.IdleTimeout,
		MaxHeaderBytes:    config.AppConfig.Server.MaxHeaderBytes,
		FrontendFS:        &contract.FrontendFS,
		FrontendDistPath:  "frontend/dist",
		CustomMiddlewares: []gin.HandlerFunc{
			securityHeadersMiddleware(),
			commonAudit.Middleware(config.ModuleKey),
		},
		OnShutdown: func(ctx context.Context) {
			rootCancel()
			if assembler != nil {
				assembler.Close()
			}
			if closeErr := commonAudit.Close(ctx); closeErr != nil {
				log.Printf("[%s] 关闭审计引擎出现异常: %v", config.ServiceName, closeErr)
			}
		},
		RegisterRoutes: RegisterAPIRoutes,
	})
	if err != nil {
		log.Fatalf("[%s] 服务运行异常退出: %v", config.ServiceName, err)
	}
}

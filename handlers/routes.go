package handlers

import (
	commonAudit "code-common/backend/audit"
	commonAuth "code-common/backend/auth"
	"code-contract/config"
	"code-contract/models"

	"github.com/gin-gonic/gin"
)

// RejectQueryTokenMiddleware 严格拦截在 URL Query 中传递敏感 Token 的行为
func RejectQueryTokenMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Query("token") != "" {
			c.AbortWithStatusJSON(401, gin.H{"error": "严禁在 URL Query 参数中传递 Token，必须使用 Authorization: Bearer 标头"})
			return
		}
		c.Next()
	}
}

// BuildAuthMiddleware 构建统一 JWT 鉴权中间件（支持纯 Claims 模式与 DB 关联模式）
func BuildAuthMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		commonAuth.AuthMiddleware(commonAuth.AuthConfig{
			JWTSecretGetter: func() string { return config.AppConfig.Auth.JWTSecret },
			DB:              models.DB,
			PreloadAssocs:   []string{"Department"},
		})(c)
	}
}

// RegisterAPIRoutes 集中注册所有开放路由、受保护业务路由与模块管理员路由
func RegisterAPIRoutes(r *gin.Engine) {
	// 1. 免密开放路由 (Unprotected)
	openAPI := r.Group("/api")
	{
		openAPI.GET("/health", HealthCheck)
		openAPI.GET("/auth/config", GetAuthConfig)
		openAPI.POST("/login", Login)
		openAPI.GET("/oauth2/authorize", StartOAuth2Flow)
		openAPI.GET("/oauth2/callback", OAuth2Callback)
		openAPI.GET("/agent/download", DownloadAgentBinary)
		// M26: GitLab / GitHub MR Webhook 回调入口（常量时间 Secret 验签）
		openAPI.POST("/webhooks/git-mr/:repoId", HandleGitMRWebhook)
		openAPI.POST("/webhooks/git-mr", HandleGitMRWebhook)
		// ADR-26: Git Push 增量同步 Webhook（常量时间验签 + SyncScheduler 调度 + commonAudit.Skip）
		openAPI.POST("/webhooks/git-sync/:repoId", HandleGitSyncWebhook)
	}

	// 2. 受保护业务路由 (Protected - 需携带合法平台 JWT)
	protected := r.Group("/api")
	protected.Use(RejectQueryTokenMiddleware())
	protected.Use(BuildAuthMiddleware())
	protected.Use(commonAudit.Middleware(config.ServiceName))
	{
		// 免产品上下文路由（平台公共认证、产品列表、全局设置、平台级静态规则与标准词库）
		protected.GET("/me", GetMe)
		protected.PATCH("/password", UpdatePassword)
		protected.GET("/users", SearchUsers)
		protected.GET("/arch/products", GetArchProducts)

		requireAdmin := commonAuth.RequireAdmin(config.AdminRole)

		// 3. 模块管理员专属路由：requireAdmin 必须在 ProductContextMiddleware 之前，确保非管理员一律返回 403
		admin := protected.Group("/admin")
		admin.Use(requireAdmin)
		{
			admin.GET("/settings", GetModuleSettings)
			admin.PUT("/settings", UpdateModuleSettings)

			adminProd := admin.Group("")
			adminProd.Use(ProductContextMiddleware())
			{
				adminProd.POST("/ci-token/rotate", RotateCIToken)
				adminProd.DELETE("/ci-token", RevokeCIToken)
				adminProd.POST("/remediation-token/rotate", RotateRemediationToken)
				adminProd.DELETE("/remediation-token", RevokeRemediationToken)
				adminProd.POST("/arch-processes/:id/promote", PromoteArchProcess)
				adminProd.POST("/noise-rules/append", AppendGlobalNoiseRuleHandler)
			}
		}

		// 5.1 平台级 A 类静态检查规则与标准词库（全平台统一标准）
		protected.GET("/check-rules", ListCheckRules)
		protected.POST("/check-rules", requireAdmin, CreateCheckRule)
		protected.PUT("/check-rules/:id", requireAdmin, UpdateCheckRule)
		protected.DELETE("/check-rules/:id", requireAdmin, DeleteCheckRule)

		protected.GET("/vocabulary-terms", ListVocabularyTerms)
		protected.POST("/vocabulary-terms", requireAdmin, CreateVocabularyTerm)
		protected.PUT("/vocabulary-terms/:id", requireAdmin, UpdateVocabularyTerm)
		protected.DELETE("/vocabulary-terms/:id", requireAdmin, DeleteVocabularyTerm)

		// 以下全部为严格按 product_id 隔离的产品域业务路由 (ADR-36 §3.2)
		prod := protected.Group("")
		prod.Use(ProductContextMiddleware(), poolScopeMiddleware)
		// 管理员专属产品域路由：requireAdmin 必须在 ProductContextMiddleware 之前，确保非管理员一律返回 403
		prodAdmin := protected.Group("")
		prodAdmin.Use(requireAdmin, ProductContextMiddleware(), poolScopeMiddleware)
		prod.GET("/product-versions", ListProductVersions)
		prod.GET("/product-versions/diff", CompareProductVersions)
		prodAdmin.POST("/product-versions", CreateProductVersion)
		prodAdmin.PATCH("/product-versions/:id", PatchProductVersion)
		prod.GET("/product-versions/:id/overrides", GetVersionOverrides)
		prodAdmin.PUT("/product-versions/:id/overrides", PutVersionOverrides)
		prod.POST("/product-versions/:id/preview", PreviewProductVersion)
		{
			// 2.1 产品级契约治理全景大盘 (F-24, ADR-14)
			prod.GET("/dashboard/overview", GetDashboardOverview)

			// 4. code-bench 逻辑架构只读树、契约领域扩展与静态拓扑域 (ADR-36 M54, F-01, F-02, F-04)
			prod.GET("/arch/elements/tree", GetArchElementsTree)
			prodAdmin.PUT("/arch/profiles/:elementId", UpsertArchProfileHandler)

			// 兼容期只读查询入口（写接口 POST/PUT/PATCH/DELETE 已按 ADR-36 下线返 404）
			prod.GET("/arch/subsystems", ListSubsystems)
			prod.GET("/arch/functional-groups/tree", GetFunctionalGroupTree)
			prod.GET("/arch/modules", ListModules)
			prod.GET("/arch/modules/:id", GetModule)

			// 4.0b M55/M56 Module <-> ArchProcess N:M 物理绑定与三通道智能推荐域 (ADR-36 §4, §5.2, §6.3)
			prod.GET("/arch/bindings", ListArchBindings)
			prod.POST("/arch/bindings", CreateArchBinding)
			prod.POST("/arch/bindings/batch", BatchCreateArchBindings)
			prod.DELETE("/arch/bindings/:id", DeleteArchBinding)
			prod.GET("/arch/binding-recommendations", GetBindingRecommendations)
			prod.POST("/arch/binding-recommendations/confirm", ConfirmBindingRecommendations)
			prod.POST("/arch/binding-recommendations/ignore", IgnoreBindingRecommendations)

			prod.GET("/arch/modules/:id/services", ListModuleServices)
			prodAdmin.POST("/arch/modules/:id/services", CreateModuleService)
			prodAdmin.PUT("/arch/module-services/:serviceId", UpdateModuleService)
			prodAdmin.DELETE("/arch/module-services/:serviceId", DeleteModuleService)

			prod.GET("/arch/modules/:id/dependencies", ListModuleDependencies)
			prodAdmin.POST("/arch/modules/:id/dependencies", CreateModuleDependency)
			prodAdmin.DELETE("/arch/module-dependencies/:depId", DeleteModuleDependency)

			prod.GET("/arch/services/available", ListAvailableServices)
			prod.GET("/arch/proto-services/claimable", ListClaimableProtoServices)

			// 4.0.1 M32 架构收件箱、认领/拆分/取消认领、逻辑依赖反向审批与归因回补作业 (ADR-24, F-39)
			prod.GET("/arch/inbox", GetArchInbox)
			prod.POST("/arch/services/claim", ClaimArchServices)
			prodAdmin.POST("/arch/services/claim-multi-instance", ClaimMultiInstanceServices)
			prodAdmin.POST("/arch/services/split-multi-impl", SplitMultiImplServices)
			prod.POST("/arch/services/unclaim", UnclaimArchService)
			prodAdmin.POST("/arch/dependency-suggestions/decide", DecideArchDependencySuggestion)
			prod.GET("/attribution-jobs/:id", GetAttributionJobHandler)
			prod.POST("/attribution-jobs/:id/cancel", CancelAttributionJobHandler)

			// 4.0 多实现服务契约域 (ADR-16, M20)
			prod.GET("/arch/service-contracts", ListServiceContracts)
			prod.GET("/arch/service-contracts/:id", GetServiceContract)
			prodAdmin.POST("/arch/service-contracts", CreateServiceContract)
			prodAdmin.PUT("/arch/service-contracts/:id", UpdateServiceContract)
			prodAdmin.DELETE("/arch/service-contracts/:id", DeleteServiceContract)
			prodAdmin.POST("/arch/service-contracts/convert", ConvertExclusiveToMultiImplContract)
			prodAdmin.POST("/arch/service-contracts/:id/attach", AttachExclusiveToMultiImplContract)

			// 4.1 物理进程蓝图域 (ADR-09, M10)
			prod.GET("/arch/process-groups", ListArchProcessGroups)
			prodAdmin.POST("/arch/process-groups", CreateArchProcessGroup)
			prodAdmin.PUT("/arch/process-groups/:id", UpdateArchProcessGroup)
			prodAdmin.DELETE("/arch/process-groups/:id", DeleteArchProcessGroup)

			prod.GET("/arch/processes/tree", GetArchProcessTree)
			prodAdmin.POST("/arch/processes/batch-move", BatchMoveArchProcesses)
			prod.GET("/arch/processes", ListArchProcesses)
			prod.GET("/arch/processes/:id", GetArchProcess)
			prodAdmin.POST("/arch/processes", CreateArchProcess)
			prodAdmin.PUT("/arch/processes/:id", UpdateArchProcess)
			prodAdmin.DELETE("/arch/processes/:id", DeleteArchProcess)

			prod.GET("/arch/topology/graph", GzipMiddleware(), GetTopologyGraph)
			prod.GET("/arch/topology/static", GetStaticTopology)
			prod.GET("/topology/schema-imports", GetTopologySchemaImportsHandler)
			prod.GET("/topology/pubsub-events", GetTopologyPubSubEventsHandler)

			// 4.2 拓扑画布双层布局与个人视图书签域 (F-04.3, ADR-15)
			prod.GET("/arch/topology/layouts", ListTopologyLayouts)
			prod.GET("/arch/topology/layouts/personal/:id", GetPersonalTopologyLayout)
			prodAdmin.PUT("/arch/topology/layouts/canonical", UpsertCanonicalTopologyLayout)
			prodAdmin.DELETE("/arch/topology/layouts/canonical", ResetCanonicalTopologyLayout)
			prod.POST("/arch/topology/layouts/personal", CreatePersonalTopologyLayout)
			prod.PUT("/arch/topology/layouts/personal/:id", UpdatePersonalTopologyLayout)
			prod.DELETE("/arch/topology/layouts/personal/:id", DeletePersonalTopologyLayout)

			// 5. Protobuf 描述集与方法映射域 (F-03, F-03.5~F-03.7, ADR-29 废止历史 upload/compile 入口)
			prod.GET("/proto-schemas", ListProtoSchemas)
			prod.GET("/proto-schemas/dependencies-graph", GetProtoDependenciesGraph)
			prodAdmin.POST("/proto-schemas/batch-activate", BatchActivateProtoSchemas)
			prod.GET("/proto-schemas/:id/download", DownloadProtoSchema)
			prod.GET("/proto-schemas/:id/summary", GetProtoSchemaSummary)
			prod.GET("/proto-schemas/:id/sources", GetProtoSchemaSources)
			prodAdmin.PATCH("/proto-schemas/:id", UpdateProtoSchema)
			prodAdmin.POST("/proto-schemas/:id/activate", ActivateProtoSchema)

			// ADR-29: 四阶段一体化契约流水线编排与单仓拓扑发布域
			prod.GET("/proto-pipeline/overview", GetProtoPipelineOverviewHandler)
			prodAdmin.POST("/proto-pipeline/run", RunProtoPipelineHandler)
			prod.GET("/proto-pipeline/runs/:runId", GetProtoPipelineRunHandler)
			prodAdmin.POST("/proto-pipeline/publish", PublishProtoPipelineHandler)
			prod.GET("/proto-pipeline/publish-runs/latest", GetLatestProtoPublishRunHandler)
			prod.GET("/proto-pipeline/publish-runs/:runId", GetProtoPublishRunHandler)
			prodAdmin.POST("/proto-pipeline/publish-runs/:runId/approve-breaking", ApproveBreakingPublishRunHandler)
			prodAdmin.POST("/proto-pipeline/publish-runs/:runId/confirm", ConfirmPreviewPublishRunHandler)
			prodAdmin.POST("/proto-pipeline/publish-runs/:runId/cancel", poolGone)
			prod.GET("/proto-pipeline/archived-external-schemas", ListArchivedExternalSchemasHandler)
			prodAdmin.POST("/proto-schemas/:id/deactivate", DeactivateProtoSchema)
			prodAdmin.DELETE("/proto-schemas/:id", DeleteProtoSchema)
			prod.GET("/proto-docs/tree", GzipMiddleware(), GetProtoDocsTree)
			prod.GET("/proto-docs/services/:serviceName", GzipMiddleware(), GetProtoServiceDocDetail)
			prod.GET("/proto-docs/export", ExportProtoDocs)
			prod.GET("/proto-files", ListProtoFiles)
			prod.GET("/proto-files/tree", GetProtoFilesTreeHandler)
			prod.GET("/proto-files/:id/content", GetProtoFileContent)
			prod.GET("/proto-files/:id/versions", ListProtoFileVersions)
			prod.GET("/proto-files/:id/diff", GetProtoFileDiff)
			prod.GET("/proto-services", ListProtoServices)

			// ADR-38 M64: Proto 设计期归属物化、缺口派单与重复供给治理闭环
			prodAdmin.POST("/proto-ownership/reconcile", ReconcileProtoOwnershipHandler)
			prod.GET("/proto-ownership/gaps", GetProtoOwnershipGapsHandler)
			prod.PUT("/proto-files/:id/ownership", OverrideProtoFileOwnershipHandler)
			prod.GET("/proto-ownership/duplicate-supplies", ListDuplicateSuppliesHandler)
			prodAdmin.POST("/proto-ownership/duplicate-supplies/exempt", ExemptDuplicateSuppliesHandler)
			prodAdmin.POST("/proto-ownership/duplicate-supplies/remediate", RemediateDuplicateSuppliesHandler)

			// ADR-26: 跨仓导入权威归属与符号冲突仲裁
			prod.GET("/proto-import-owners", ListProtoImportOwnersHandler)
			prodAdmin.PUT("/proto-import-owners", UpsertProtoImportOwnerHandler)
			prodAdmin.POST("/proto-import-owners", UpsertProtoImportOwnerHandler)
			prodAdmin.DELETE("/proto-import-owners/:id", DeleteProtoImportOwnerHandler)
			prod.GET("/proto-conflicts", ListProtoConflictsHandler)
			prodAdmin.POST("/proto-conflicts/resolve", ResolveProtoConflictHandler)

			// 5.0 统一契约服务目录、三级 .pb 撮合与五态健康雷达 (ADR-24, M31)
			prod.GET("/catalog/services", ListCatalogServices)
			prod.POST("/catalog/correlate", CorrelateCatalogServicesHandler)
			prod.POST("/catalog/services/:id/confirm-proto", ConfirmCatalogServiceProtoHandler)

			// 5.0 Git 契约仓（code-bench 唯一真值源）、Monorepo Bundles、500+ 全量同步与一致性对账域 (F-21, F-28, F-29, F-44, ADR-26 r4, ADR-27)
			prodAdmin.POST("/git-repos/sync-all", SyncAllGitReposHandler)
			prod.GET("/git-repos/sync-summary", GetGitReposSyncSummaryHandler)
			prod.GET("/git-repos/sync-jobs/:jobId", GetProtoSyncJobHandler)
			prodAdmin.POST("/git-repos/batch-sync", BatchSyncGitReposHandler)
			prod.GET("/git-repos/baseline-report", GetGitReposBaselineReportHandler)
			prod.GET("/git-repos/arch-suggestions", GetGitReposArchSuggestionsHandler)
			prod.GET("/git-repos", ListGitRepos)
			prodAdmin.PUT("/git-repos/:id", UpdateGitRepo)
			prodAdmin.PUT("/git-repos/:id/governance", UpdateGitRepoGovernanceHandler)
			prod.POST("/git-repos/:id/governance/dry-run", DryRunGitRepoGovernanceHandler)
			prodAdmin.POST("/git-repos/:id/re-normalize", ReNormalizeGitRepoHandler)
			prod.GET("/proto-governance/config", GetProtoGovernanceConfigHandler)
			prodAdmin.PUT("/proto-governance/config", UpdateProtoGovernanceConfigHandler)
			prod.POST("/proto-governance/dry-run", DryRunProtoGovernanceHandler)
			prodAdmin.POST("/proto-governance/apply-and-renormalize", ApplyAndRenormalizeGovernanceHandler)
			prodAdmin.POST("/proto-governance/reconcile-pool", TriggerPoolReconcileHandler)
			prod.GET("/proto-governance/reconcile-runs/latest", GetLatestPoolReconcileRunHandler)
			prod.GET("/proto-governance/reconcile-runs/:id", GetPoolReconcileRunHandler)
			prodAdmin.POST("/proto-governance/reconcile-runs/:id/rollback-auto-fixes", RollbackPoolAutoFixesHandler)
			prodAdmin.POST("/proto-governance/auto-fixes/promote", PromotePoolAutoFixesHandler)
			prodAdmin.POST("/git-repos/:id/bundles", CreateGitRepoBundle)
			prodAdmin.PUT("/git-repos/:id/bundles/:bundleId", UpdateGitRepoBundle)
			prodAdmin.DELETE("/git-repos/:id/bundles/:bundleId", DeleteGitRepoBundle)
			prodAdmin.POST("/git-repos/:id/sync", TriggerGitRepoSync)
			prod.GET("/git-repos/:id/consistency", GetGitRepoConsistency)
			prod.GET("/git-repos/:id/branches", ListGitRepoBranches)
			prod.GET("/proto-operations", ListProtoOperations)
			prod.GET("/proto-operations/:id/schema-tree", GetOperationSchemaTree)
			prodAdmin.PUT("/proto-operations/:id/ignore-paths", UpdateOperationIgnorePaths)

			// 5.1 产品级检查报告扫描域
			prod.POST("/check-reports/scan", TriggerCheckReportScan)
			prod.GET("/check-reports", ListCheckReports)
			prod.GET("/check-reports/:id", GetCheckReportDetail)

			// 5.2 Git MR / PR 自动化契约门禁与站内收件箱域 (F-31, F-32, M26)
			prod.GET("/mr-check-runs", ListMRCheckRuns)
			prod.GET("/mr-check-runs/:id", GetMRCheckRunDetail)
			prodAdmin.POST("/mr-check-runs/:id/override", OverrideMRCheckRun)
			prodAdmin.POST("/mr-check-runs/:id/rerun", RerunMRCheckRun)

			// 5.3 非阻断上线破坏性变更审计域（统一归口至规范与 MR 门禁工作台）
			prod.GET("/breaking-change-events", ListBreakingChangeEventsHandler)
			prod.GET("/breaking-change-events/:id", GetBreakingChangeEventDetailHandler)
			prodAdmin.POST("/breaking-change-events/:id/acknowledge", AcknowledgeBreakingChangeEventHandler)
			prodAdmin.POST("/breaking-change-events/batch-acknowledge", BatchAcknowledgeBreakingChangeEventsHandler)
			prodAdmin.POST("/breaking-change-events/:id/reattribute", ReattributeBreakingChangeEventHandler)
			prodAdmin.POST("/breaking-change-events/reattribute-batch", BatchReattributeBreakingChangeEventsHandler)

			prod.GET("/notifications", ListNotifications)
			prod.GET("/notifications/unread-count", GetUnreadNotificationCount)
			prod.POST("/notifications/:id/read", MarkNotificationRead)
			prod.POST("/notifications/read-all", MarkAllNotificationsRead)

			// 6. 公私域 Agent 纳管与排他租约管控域 (F-06, F-08)
			prod.GET("/agents", ListAgents)
			prod.GET("/agents/:id", GetAgent)
			prod.POST("/agents", RegisterAgent)
			prod.PUT("/agents/:id", UpdateAgent)
			prod.DELETE("/agents/:id", DeleteAgent)
			prod.POST("/agents/:id/handshake", HandshakeAgent)
			prod.GET("/agents/:id/discover-processes", DiscoverAgentProcesses)
			prod.GET("/agents/:id/csg/topology", GetAgentCSGTopology)
			prod.GET("/agents/:id/environments", ListAgentEnvironments)
			prod.GET("/agents/:id/drift-events", ListAgentDriftEvents)
			prod.GET("/agents/:id/event-channel/status", GetAgentEventChannelStatus)
			prod.GET("/agents/:id/event-policies", ListAgentEventPolicies)
			prodAdmin.PUT("/agents/:id/event-policies", PutAgentEventPolicy)

			// 6.1 现网发现工作台、持久化快照与双模 Diff 域 (ADR-24, M30a, M30b, M31, F-36~F-38)
			prod.GET("/discovery/live", GetDiscoveryLive)
			prod.POST("/discovery/enroll", EnrollDiscoveryProcesses)
			prod.POST("/discovery/quick-record", QuickRecordDiscovery)
			prod.POST("/discovery/simulation-plan", BuildDiscoverySimulationPlan)
			prod.GET("/discovery/physical", GetDiscoveryPhysical)
			prod.GET("/discovery/snapshots", ListDiscoverySnapshots)
			prod.POST("/discovery/snapshots", CreateDiscoverySnapshot)
			prod.GET("/discovery/snapshots/diff", DiffDiscoverySnapshots)
			prod.PATCH("/discovery/snapshots/:id", UpdateDiscoverySnapshot)
			prod.DELETE("/discovery/snapshots/:id", DeleteDiscoverySnapshot)
			prodAdmin.POST("/agents/:id/lease/force-unlock", ForceUnlockAgentLease)
			prod.PUT("/agents/:id/process-mounts", BatchUpdateProcessMounts)
			prod.POST("/agents/:id/probes/disarm-all", DisarmAllProbes)
			prod.POST("/agents/:id/probes/arm-all", ArmAllProbes)
			prod.POST("/agents/:id/probes/rearm", RearmAgentProbes)

			// 7. 业务进程部署映射域 (F-02)
			prod.GET("/processes", ListProcesses)
			prod.GET("/processes/:id", GetProcess)
			prod.POST("/processes", CreateProcess)
			prod.PUT("/processes/:id", UpdateProcess)
			prod.DELETE("/processes/:id", DeleteProcess)
			prod.GET("/processes/:id/downstreams", GetProcessDownstreams)
			prod.POST("/processes/:id/disarm", DisarmProcessProbe)
			prod.POST("/processes/:id/arm", ArmProcessProbe)

			// 8. 协同录制与架构拓扑域 (F-05, F-11, F-16)
			prod.GET("/recording-sessions", ListRecordingSessions)
			prod.GET("/recording-sessions/:id", GetRecordingSession)
			prod.POST("/recording-sessions", StartRecordingSession)
			prod.POST("/recording-sessions/event-targets/preview", PreviewRecordingEvents)
			prod.POST("/recording-sessions/:id/stop", StopRecordingSession)
			prod.DELETE("/recording-sessions/:id/processes/:processId", RemoveProcessFromSession)
			prod.PATCH("/recording-sessions/:id/publish", PublishRecordingSession)
			prod.DELETE("/recording-sessions/:id", DeleteRecordingSession)
			prod.GET("/recording-sessions/:id/consistency-report", GetConsistencyReport)
			prod.GET("/recording-sessions/:id/call-chains", GetRecordingSessionCallChains)
			prod.GET("/recording-sessions/:id/call-chains/:rootRecordId/sequence", GetRecordingSessionCallChainSequence)
			prod.GET("/recording-sessions/:id/contract-events", ListRecordingSessionContractEvents)
			prod.GET("/recording-sessions/:id/contract-events/reconcile", ReconcileRecordingSessionContractEvents)
			prod.GET("/recording-sessions/:id/event-injection-plans/suggest", SuggestSessionEventInjectionPlans)
			prod.GET("/recording-sessions/:id/event-cross-side-correlations", GetSessionEventCrossSideCorrelations)
			prod.GET("/recording-sessions/:id/pubsub-observations", ListRecordingSessionPubsubObservations)
			prod.GET("/pubsub-observations/candidates", ListPubsubObservationCandidates)
			prod.POST("/pubsub-observations/candidates/draft-bindings", CreateDraftBindingsFromCandidates)
			prod.GET("/pubsub-observations/promoted-topics", GetObservationPromotedTopics)
			prod.PUT("/pubsub-observations/promoted-topics", UpdateObservationPromotedTopics)
			prod.GET("/pubsub-observations/:id", GetPubsubObservationDetail)
			prod.GET("/contract-event-catalog", ListContractEventCatalogs)
			prod.POST("/contract-event-catalog/import", ImportContractEventCatalog)
			prod.PATCH("/contract-event-catalog/:id", UpdateContractEventCatalog)
			prod.DELETE("/contract-event-catalog/:id", DeleteContractEventCatalog)
			prod.GET("/contract-events/:id/anatomy", GetContractEventAnatomy)
			prod.GET("/contract-event-bindings", ListContractEventBindings)
			prod.GET("/contract-event-bindings/impact", EventBindingImpact)
			prod.GET("/contract-event-bindings/candidates", GetContractEventBindingCandidates)
			prod.POST("/contract-event-bindings", CreateContractEventBinding)
			prod.PUT("/contract-event-bindings/:id", UpdateContractEventBinding)
			prod.DELETE("/contract-event-bindings/:id", DeleteContractEventBinding)

			// 9. RPC 记录检索与解剖域 (F-03, F-11)
			prod.GET("/noise-rules", GetNoiseRulesHandler)
			prod.GET("/infra-mocks", ListInfraMockFixtures)
			prodAdmin.POST("/infra-mocks", CreateInfraMockFixture)
			prodAdmin.PUT("/infra-mocks/:id", UpdateInfraMockFixture)
			prodAdmin.DELETE("/infra-mocks/:id", DeleteInfraMockFixture)
			prod.GET("/rpc-records", ListRpcRecords)
			prod.GET("/rpc-records/:id/anatomy", GetRpcRecordAnatomy)
			prod.GET("/rpc-records/:id/mutation-context", GetRpcRecordMutationContext)
			prod.GET("/rpc-records/:id/replay-closure", GetRpcRecordReplayClosure)
			prod.POST("/rpc-records/:id/redecode", RedecodeRpcRecord)

			// 10. 跨 Agent 同构离线重放与双层回归 Diff 域 (F-12, F-14)
			prod.GET("/replay-tasks/preflight", PreflightReplayTask)
			prod.GET("/replay-tasks", ListReplayTasks)
			prod.GET("/replay-tasks/:id", GetReplayTask)
			prod.POST("/replay-tasks", CreateReplayTask)
			prod.POST("/replay-tasks/mutate-debug", MutateDebugReplay)
			prod.POST("/replay-tasks/:id/cancel", CancelReplayTask)
			prod.GET("/replay-tasks/:id/items", ListReplayItems)
			prod.GET("/replay-tasks/:id/items/:itemId", GetReplayItemDetail)
			prod.POST("/replay-tasks/:id/rediff", RediffReplayTask)

			// 11. SSE 实时事件流 (GET /api/events)
			prod.GET("/events", HandleEventsSSE)

			// 12. 黄金契约套件自包含快照库 (F-25, ADR-14) & ADR-39 用例变异工坊 (F-60)
			prod.GET("/golden-suites", ListGoldenSuites)
			prod.GET("/golden-suites/:id", GetGoldenSuite)
			prod.GET("/golden-suites/:id/items/:itemId/mutation-context", GetGoldenSuiteItemMutationContext)
			prod.POST("/golden-suites/curate", CurateGoldenSuite)
			prod.POST("/golden-suites/mutate", MutateGoldenSuite)
			prod.PUT("/golden-suites/:id/items/:itemId/mutation", UpdateGoldenSuiteItemMutation)
			prod.POST("/golden-suites/:id/items/:itemId/generate-drafts", GenerateMutationDrafts)
			prod.POST("/golden-suites/:id/execute-drafts", ExecuteGoldenSuiteDrafts)
			prod.PATCH("/golden-suites/:id/items/batch-status", BatchUpdateGoldenSuiteItemStatus)
			prod.GET("/proto-operations/schema-tree/by-method", GetOperationSchemaTreeByMethod)
			prod.POST("/mutation-workbench/preview", PreviewMutationWorkbench)
			prodAdmin.PUT("/golden-suites/:id", UpdateGoldenSuite)
			prod.PUT("/golden-suites/:id/items/:itemId", UpdateGoldenSuiteItem)
			prod.DELETE("/golden-suites/:id/items/:itemId", DeleteGoldenSuiteItem)
			prodAdmin.DELETE("/golden-suites/:id", DeleteGoldenSuite)
			prod.POST("/golden-suites/:id/execute", ExecuteGoldenSuite)

			// 12.1 运行态 CI 门禁台账只读追溯 (ADR-32, M49)
			prod.GET("/ci-gate-runs", ListCIGateRuns)
			prod.GET("/ci-gate-runs/:id", GetCIGateRunDetail)

			// 12.2 ADR-35 业务仓 Proto 源码整改控制面写入口 (生成限管理员，审阅/冻结限业务负责人或管理员)
			prodAdmin.POST("/remediation/plans/generate", GenerateRemediationPlansHandler)
			prod.POST("/remediation/plans/:plan_id/decisions", UpdateRemediationDecisionsHandler)
			prod.POST("/remediation/plans/:plan_id/confirm", ConfirmRemediationPlanHandler)
		}
	}

	// 13. CI/CD 自动化强阻断质量门禁评估 (F-27, ADR-14, SC-10)
	gates := r.Group("/api/gates")
	gates.Use(CIOrAdminGuard(), gateProductContext)
	gates.Use(commonAudit.Middleware(config.ServiceName))
	{
		gates.POST("/evaluate", EvaluateGate)
	}

	// 14. ADR-35 业务仓 Proto 源码整改双模鉴权读/回执路由 (支持分产品 X-Remediation-Token 与平台 JWT)
	remediationGroup := r.Group("/api/remediation")
	remediationGroup.Use(RejectQueryTokenMiddleware())
	remediationGroup.Use(RemediationAuthGuard())
	remediationGroup.Use(RemediationProductContextMiddleware(), poolScopeMiddleware)
	remediationGroup.Use(commonAudit.Middleware(config.ServiceName))
	{
		remediationGroup.GET("/plans", ListRemediationPlansHandler)
		remediationGroup.GET("/plans/:plan_id", GetRemediationPlanHandler)
		remediationGroup.POST("/plans/:plan_id/executions", ReportRemediationExecutionHandler)
	}
}

package handlers

import "github.com/gin-gonic/gin"

// registerArchRoutes 注册架构资产、物理进程蓝图、服务契约、认领收件箱与静态/分层拓扑域路由。
func registerArchRoutes(prod, prodAdmin *gin.RouterGroup) {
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
}

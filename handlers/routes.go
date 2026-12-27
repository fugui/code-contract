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

// RegisterAPIRoutes 使用进程默认依赖容器集中注册所有开放路由、受保护业务路由与模块管理员路由。
func RegisterAPIRoutes(r *gin.Engine) {
	RegisterAPIRoutesWithDeps(r, DefaultServerDeps())
}

// RegisterAPIRoutesWithDeps 注入显式 ServerDeps 容器并按业务域注册全部 API 路由。
func RegisterAPIRoutesWithDeps(r *gin.Engine, deps *ServerDeps) {
	if deps != nil {
		r.Use(serverDepsMiddleware(deps))
	}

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

		registerArchRoutes(prod, prodAdmin)
		registerProtoRoutes(prod, prodAdmin)
		registerRuntimeRoutes(prod, prodAdmin)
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

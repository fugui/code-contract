package handlers

import (
	"net/http"
	"time"

	commonVersion "code-common/backend/version"
	"code-contract/config"

	"github.com/gin-gonic/gin"
)

// AppVersion 由启动入口注入构建版本号，默认继承 code-common/backend/version.Short()
var AppVersion = commonVersion.Short()

// HealthCheck 提供免密健康探针接口 GET /api/health
func HealthCheck(c *gin.Context) {
	info := commonVersion.Get()
	c.JSON(http.StatusOK, gin.H{
		"status":       "healthy",
		"service":      config.ServiceName,
		"module_key":   config.ModuleKey,
		"version":      AppVersion,
		"commit_id":    info.CommitID,
		"build_time":   info.BuildTime,
		"full_version": info.Full,
		"timestamp":    time.Now().Format(time.RFC3339),
	})
}

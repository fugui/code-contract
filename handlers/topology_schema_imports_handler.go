package handlers

import (
	"net/http"
	"strconv"
	"strings"

	"code-contract/internal/server/topology"
	"code-contract/models"
	"github.com/gin-gonic/gin"
)

// GetTopologySchemaImportsHandler GET /api/topology/schema-imports (JWT + ProductCtx)
func GetTopologySchemaImportsHandler(c *gin.Context) {
	productID := GetProductID(c)

	var subsystemID uint
	if rawSub := strings.TrimSpace(c.Query("subsystem_id")); rawSub != "" {
		parsed, err := strconv.ParseUint(rawSub, 10, 64)
		if err != nil || parsed == 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "subsystem_id 参数无效"})
			return
		}
		subsystemID = uint(parsed)
	}

	includeBaseLib := false
	if rawInc := strings.TrimSpace(c.Query("include_base_lib")); rawInc != "" {
		b, err := strconv.ParseBool(rawInc)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "include_base_lib 参数必须为布尔值"})
			return
		}
		includeBaseLib = b
	}

	resp, err := topology.BuildSchemaImportGraph(c.Request.Context(), models.DB, productID, subsystemID, includeBaseLib)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "构建跨模块 Proto 引用图失败: " + err.Error()})
		return
	}
	c.JSON(http.StatusOK, resp)
}

package handlers

import (
	"net/http"

	"code-contract/internal/server/topology"
	"github.com/gin-gonic/gin"
)

// GetTopologyPubSubEventsHandler GET /api/topology/pubsub-events (JWT + ProductCtx)
func GetTopologyPubSubEventsHandler(c *gin.Context) {
	productID := GetProductID(c)
	resp, err := topology.BuildPubSubTopologyEdges(c.Request.Context(), poolDB(c), productID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "构建 PUB/SUB 契约事件拓扑边失败: " + err.Error()})
		return
	}
	c.JSON(http.StatusOK, resp)
}

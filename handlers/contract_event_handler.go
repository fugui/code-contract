package handlers

import (
	"net/http"
	"strconv"
	"strings"

	commonAuth "code-common/backend/auth"
	"code-contract/internal/server/recorder"
	"code-contract/models"
	"github.com/gin-gonic/gin"
)

func loadAuthorizedRecordingSession(c *gin.Context, sessionID uint64) (*models.RecordingSession, bool) {
	if models.DB == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "数据库未就绪"})
		return nil, false
	}
	productID := GetProductID(c)
	var session models.RecordingSession
	q := models.DB.WithContext(c.Request.Context()).Where("id = ?", sessionID)
	if productID > 0 {
		q = q.Where("product_id = ?", productID)
	}
	if err := q.First(&session).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "录制批次不存在"})
		return nil, false
	}
	uc := commonAuth.GetUserContext(c)
	isAdmin := isCurrentUserAdmin(uc)
	userID := uint(0)
	if uc != nil {
		userID = uc.UserID
	}
	if session.Scope == models.ScopePrivate && session.OwnerID != userID && !isAdmin {
		c.JSON(http.StatusForbidden, gin.H{"error": "无权访问私有录制批次的契约事件"})
		return nil, false
	}
	return &session, true
}

// ListRecordingSessionContractEvents 查询录制批次捕获的契约事件 (GET /api/recording-sessions/:id/contract-events)
func ListRecordingSessionContractEvents(c *gin.Context) {
	if models.DB == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "数据库未就绪"})
		return
	}
	sessionID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || sessionID == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的录制批次 ID"})
		return
	}
	session, ok := loadAuthorizedRecordingSession(c, sessionID)
	if !ok {
		return
	}

	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	pageSize, _ := strconv.Atoi(c.DefaultQuery("page_size", "50"))
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 200 {
		pageSize = 50
	}

	q := models.DB.WithContext(c.Request.Context()).Model(&models.ContractEventRecord{}).
		Where("session_id = ? AND product_id = ?", session.ID, session.ProductID)
	if topic := strings.TrimSpace(c.Query("topic")); topic != "" {
		q = q.Where("topic = ?", topic)
	}
	if side := strings.ToUpper(strings.TrimSpace(c.Query("side"))); side != "" {
		q = q.Where("side = ?", side)
	}

	var total int64
	if err := q.Count(&total).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "统计契约事件失败: " + err.Error()})
		return
	}

	items := make([]models.ContractEventRecord, 0)
	if err := q.Order("occurred_at ASC, id ASC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&items).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询契约事件失败: " + err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"items":     items,
		"total":     total,
		"page":      page,
		"page_size": pageSize,
	})
}

// ReconcileRecordingSessionContractEvents 对比录制期 PUB 契约事件与同窗口 SCQueueActionRep.actionids (GET /api/recording-sessions/:id/contract-events/reconcile)
func ReconcileRecordingSessionContractEvents(c *gin.Context) {
	if models.DB == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "数据库未就绪"})
		return
	}
	sessionID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || sessionID == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的录制批次 ID"})
		return
	}
	session, ok := loadAuthorizedRecordingSession(c, sessionID)
	if !ok {
		return
	}

	topic := strings.TrimSpace(c.Query("topic"))
	summary, err := recorder.ReconcileSessionEvents(c.Request.Context(), models.DB, session.ID, topic)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "契约事件对账失败: " + err.Error()})
		return
	}
	c.JSON(http.StatusOK, summary)
}

package handlers

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	commonAudit "code-common/backend/audit"
	commonAuth "code-common/backend/auth"
	"code-contract/config"
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// CreateEventInjectionGrantReq 创建带有效期事件注入常设授权请求
type CreateEventInjectionGrantReq struct {
	TargetType      string                          `json:"target_type"`
	TargetID        string                          `json:"target_id"`
	PlanFingerprint string                          `json:"plan_fingerprint"`
	Plans           []agentproto.EventInjectionPlan `json:"plans"`
	ExpiresAt       string                          `json:"expires_at"`
	TTLHours        int                             `json:"ttl_hours"`
	Note            string                          `json:"note"`
}

// AuthorizeEventInjectionGrantAgent 校验是否有权管理目标 Agent 的事件注入常设授权
func AuthorizeEventInjectionGrantAgent(uc *commonAuth.UserContext, agent *models.Agent) bool {
	if agent == nil || uc == nil || uc.UserID == 0 {
		return false
	}
	if isCurrentUserAdmin(uc) {
		return true
	}
	if agent.Scope == models.ScopeShared {
		return false
	}
	return agent.OwnerID != nil && *agent.OwnerID == uc.UserID
}

// ValidateCreateEventInjectionGrantReq 校验并规范化常设授权请求参数 (422)
func ValidateCreateEventInjectionGrantReq(req *CreateEventInjectionGrantReq, now time.Time) (string, time.Time, error) {
	if req == nil {
		return "", time.Time{}, errors.New("请求体不能为空")
	}
	req.TargetType = strings.ToUpper(strings.TrimSpace(req.TargetType))
	if !models.IsValidGrantTargetType(req.TargetType) {
		return "", time.Time{}, errors.New("target_type 必须为 GOLDEN_SUITE、TASK_TEMPLATE 或 SERVICE_CONTRACT")
	}
	req.TargetID = strings.TrimSpace(req.TargetID)
	if req.TargetID == "" || len(req.TargetID) > 128 {
		return "", time.Time{}, errors.New("target_id 不能为空且长度不超过 128")
	}

	fp := strings.ToLower(strings.TrimSpace(req.PlanFingerprint))
	if fp == "" && len(req.Plans) > 0 {
		fp = models.ComputeEventPlanFingerprint(req.Plans)
	}
	if fp == "" {
		return "", time.Time{}, errors.New("plan_fingerprint 或 plans 至少填写一项")
	}

	var expiresAt time.Time
	rawExpires := strings.TrimSpace(req.ExpiresAt)
	if rawExpires != "" {
		parsed, err := time.Parse(time.RFC3339, rawExpires)
		if err != nil {
			return "", time.Time{}, errors.New("expires_at 必须为合法 RFC3339 时间格式")
		}
		expiresAt = parsed
	} else if req.TTLHours > 0 {
		expiresAt = now.Add(time.Duration(req.TTLHours) * time.Hour)
	} else {
		return "", time.Time{}, errors.New("必须指定未来有效期的 expires_at 或大于 0 的 ttl_hours")
	}

	if !expiresAt.After(now) {
		return "", time.Time{}, errors.New("expires_at 必须晚于当前时间")
	}
	return fp, expiresAt, nil
}

// ListAgentEventInjectionGrants 查询目标 Agent 下的契约事件注入常设授权 (GET /api/agents/:id/event-injection-grants)
func ListAgentEventInjectionGrants(c *gin.Context) {
	agentID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || agentID == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的 Agent ID"})
		return
	}
	if models.DB == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "数据库未就绪"})
		return
	}

	productID := GetProductID(c)
	agent, err := findAgentInProduct(models.DB.WithContext(c.Request.Context()), productID, agentID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "Agent 不存在或不属于当前产品"})
		return
	}

	uc := commonAuth.GetUserContext(c)
	if agent.Scope == models.ScopePrivate && !isCurrentUserAdmin(uc) && (agent.OwnerID == nil || uc == nil || *agent.OwnerID != uc.UserID) {
		c.JSON(http.StatusForbidden, gin.H{"error": "无权查看其他用户的 PRIVATE Agent 常设授权"})
		return
	}

	grants := make([]models.ContractEventInjectionGrant, 0)
	if err := models.DB.WithContext(c.Request.Context()).
		Where("product_id = ? AND agent_id = ?", agent.ProductID, agent.ID).
		Order("id DESC").
		Find(&grants).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询常设授权失败: " + err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": grants})
}

// CreateAgentEventInjectionGrant 为 Agent 创建带有效期契约事件注入常设授权 (POST /api/agents/:id/event-injection-grants)
func CreateAgentEventInjectionGrant(c *gin.Context) {
	agentID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || agentID == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的 Agent ID"})
		return
	}
	var req CreateEventInjectionGrantReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数解析失败: " + err.Error()})
		return
	}
	now := time.Now()
	fp, expiresAt, vErr := ValidateCreateEventInjectionGrantReq(&req, now)
	if vErr != nil {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": vErr.Error()})
		return
	}
	if models.DB == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "数据库未就绪"})
		return
	}

	productID := GetProductID(c)
	agent, err := findAgentInProduct(models.DB.WithContext(c.Request.Context()), productID, agentID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "Agent 不存在或不属于当前产品"})
		return
	}

	uc := commonAuth.GetUserContext(c)
	if !AuthorizeEventInjectionGrantAgent(uc, agent) {
		c.JSON(http.StatusForbidden, gin.H{"error": "仅环境所有者（PRIVATE）或管理员（SHARED）可授予事件注入常设授权"})
		return
	}

	actorID := uint(0)
	username := ""
	if uc != nil {
		actorID = uc.UserID
		username = uc.Username
	}
	grant := models.ContractEventInjectionGrant{
		ProductID:       agent.ProductID,
		AgentID:         agent.ID,
		TargetType:      req.TargetType,
		TargetID:        req.TargetID,
		PlanFingerprint: fp,
		AuthorizedBy:    actorID,
		ExpiresAt:       expiresAt,
		Note:            strings.TrimSpace(req.Note),
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := models.DB.WithContext(c.Request.Context()).Create(&grant).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "创建常设授权失败: " + err.Error()})
		return
	}

	commonAudit.Push(&models.SysAuditLog{
		CreatedAt:  now,
		Service:    config.ServiceName,
		Module:     config.ModuleKey,
		Action:     "event_injection_grant_create",
		Level:      "P2",
		Summary:    fmt.Sprintf("授予事件注入常设授权: agent=%d, target=%s:%s, fp=%s, expires=%s", agent.ID, grant.TargetType, grant.TargetID, fp[:minInt(12, len(fp))], expiresAt.Format(time.RFC3339)),
		TargetType: "agent",
		TargetID:   fmt.Sprintf("%d", agent.ID),
		UserID:     actorID,
		Username:   username,
		StatusCode: http.StatusCreated,
	})
	c.JSON(http.StatusCreated, grant)
}

// RevokeAgentEventInjectionGrant 撤销常设授权 (DELETE /api/agents/:id/event-injection-grants/:grantId)
func RevokeAgentEventInjectionGrant(c *gin.Context) {
	agentID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || agentID == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的 Agent ID"})
		return
	}
	grantID, err := strconv.ParseUint(c.Param("grantId"), 10, 64)
	if err != nil || grantID == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的授权 ID"})
		return
	}
	if models.DB == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "数据库未就绪"})
		return
	}

	productID := GetProductID(c)
	agent, err := findAgentInProduct(models.DB.WithContext(c.Request.Context()), productID, agentID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "Agent 不存在或不属于当前产品"})
		return
	}
	uc := commonAuth.GetUserContext(c)
	if !AuthorizeEventInjectionGrantAgent(uc, agent) {
		c.JSON(http.StatusForbidden, gin.H{"error": "仅环境所有者（PRIVATE）或管理员（SHARED）可撤销事件注入常设授权"})
		return
	}

	var grant models.ContractEventInjectionGrant
	if err := models.DB.WithContext(c.Request.Context()).
		Where("id = ? AND agent_id = ? AND product_id = ?", grantID, agent.ID, agent.ProductID).
		First(&grant).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "常设授权记录不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询常设授权失败: " + err.Error()})
		return
	}

	now := time.Now()
	grant.RevokedAt = &now
	grant.UpdatedAt = now
	if err := models.DB.WithContext(c.Request.Context()).Save(&grant).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "撤销常设授权失败: " + err.Error()})
		return
	}

	actorID := uint(0)
	username := ""
	if uc != nil {
		actorID = uc.UserID
		username = uc.Username
	}
	commonAudit.Push(&models.SysAuditLog{
		CreatedAt:  now,
		Service:    config.ServiceName,
		Module:     config.ModuleKey,
		Action:     "event_injection_grant_revoke",
		Level:      "P2",
		Summary:    fmt.Sprintf("撤销事件注入常设授权: agent=%d, grant=%d, target=%s:%s", agent.ID, grant.ID, grant.TargetType, grant.TargetID),
		TargetType: "agent",
		TargetID:   fmt.Sprintf("%d", agent.ID),
		UserID:     actorID,
		Username:   username,
		StatusCode: http.StatusOK,
	})
	c.JSON(http.StatusOK, grant)
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

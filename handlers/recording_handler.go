package handlers

import (
	"code-contract/internal/server/notify"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	commonAuth "code-common/backend/auth"
	commonModels "code-common/backend/models"
	"code-contract/internal/server/hub"
	"code-contract/internal/server/recorder"
	"code-contract/internal/server/topology"
	"code-contract/models"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

var (
	globalOrchestrator   *recorder.Orchestrator
	globalOrchestratorMu sync.RWMutex
)

// InitGlobalOrchestrator 初始化全局录制编排器
func InitGlobalOrchestrator(o *recorder.Orchestrator) {
	globalOrchestratorMu.Lock()
	defer globalOrchestratorMu.Unlock()
	globalOrchestrator = o
}

// GetGlobalOrchestrator 获取全局录制编排器
func GetGlobalOrchestrator() *recorder.Orchestrator {
	globalOrchestratorMu.RLock()
	defer globalOrchestratorMu.RUnlock()
	return globalOrchestrator
}

// ResetGlobalOrchestrator 重置全局录制编排器
func ResetGlobalOrchestrator(o *recorder.Orchestrator) {
	globalOrchestratorMu.Lock()
	defer globalOrchestratorMu.Unlock()
	globalOrchestrator = o
}

// ListRecordingSessions 分页检索录制批次 (GET /api/recording-sessions)
func ListRecordingSessions(c *gin.Context) {
	orch := GetGlobalOrchestrator()
	if orch == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "录制编排器未就绪"})
		return
	}

	uc := commonAuth.GetUserContext(c)
	isAdmin := isCurrentUserAdmin(uc)
	userID := uint(0)
	if uc != nil {
		userID = uc.UserID
	}

	var query recorder.SessionListQuery
	if err := c.ShouldBindQuery(&query); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的查询参数: " + err.Error()})
		return
	}
	query.ProductID = GetProductID(c)
	if name := strings.TrimSpace(query.ServiceName); name != "" {
		names, err := topology.ExpandProtoToRuntimeServiceNamesForProduct(c.Request.Context(), models.DB, query.ProductID, name)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "读取服务与运行实例映射失败"})
			return
		}
		query.RuntimeNames = names
	}

	items, total, err := orch.ListSessions(c.Request.Context(), query, userID, isAdmin)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询录制批次列表失败: " + err.Error()})
		return
	}
	if items == nil {
		items = make([]models.RecordingSession, 0)
	}

	c.JSON(http.StatusOK, gin.H{
		"items":     items,
		"total":     total,
		"page":      query.Page,
		"page_size": query.PageSize,
	})
}

// GetRecordingSession 查询单条录制批次详情 (GET /api/recording-sessions/:id)
func GetRecordingSession(c *gin.Context) {
	orch := GetGlobalOrchestrator()
	if orch == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "录制编排器未就绪"})
		return
	}

	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的批次 ID"})
		return
	}

	uc := commonAuth.GetUserContext(c)
	isAdmin := isCurrentUserAdmin(uc)
	userID := uint(0)
	if uc != nil {
		userID = uc.UserID
	}

	session, err := orch.GetSession(c.Request.Context(), id, userID, isAdmin, GetProductID(c))
	if err != nil {
		if errors.Is(err, recorder.ErrForbiddenPrivateSession) || strings.Contains(err.Error(), "403") {
			c.JSON(http.StatusForbidden, gin.H{"error": err.Error()})
			return
		}
		if errors.Is(err, recorder.ErrSessionNotFound) || strings.Contains(err.Error(), "404") {
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, session)
}

// StartRecordingSession 启动协同录制批次 (POST /api/recording-sessions)
func StartRecordingSession(c *gin.Context) {
	orch := GetGlobalOrchestrator()
	if orch == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "录制编排器未就绪"})
		return
	}

	var req recorder.StartSessionReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数校验失败: " + err.Error()})
		return
	}
	productID := GetProductID(c)
	req.ProductID = productID

	uc := commonAuth.GetUserContext(c)
	isAdmin := isCurrentUserAdmin(uc)
	userID := uint(0)
	userName := ""
	if uc != nil {
		userID = uc.UserID
		userName = uc.Username
	}

	session, err := orch.StartSession(c.Request.Context(), req, userID, isAdmin)
	if err != nil {
		if errors.Is(err, models.ErrVersionConflict) || errors.Is(err, models.ErrPoolBusy) {
			versionError(c, err)
			return
		}
		if errors.Is(err, recorder.ErrForbiddenPrivateAgent) || strings.Contains(err.Error(), "403") {
			c.JSON(http.StatusForbidden, gin.H{"error": err.Error()})
			return
		}
		if errors.Is(err, recorder.ErrTargetProcessesEmpty) || strings.Contains(err.Error(), "400") {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		if errors.Is(err, recorder.ErrInvalidObservationPromotedTopic) {
			c.JSON(http.StatusUnprocessableEntity, gin.H{"error": err.Error()})
			return
		}
		var leaseErr *hub.LeaseConflictError
		if errors.As(err, &leaseErr) || strings.Contains(err.Error(), "already leased") || strings.Contains(err.Error(), "409") {
			c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
			return
		}
		var syncErr *recorder.AgentSyncError
		if errors.As(err, &syncErr) && syncErr.StatusCode == http.StatusServiceUnavailable {
			c.JSON(http.StatusServiceUnavailable, gin.H{
				"error":       syncErr.Error(),
				"diagnostics": syncErr.Diagnostics,
			})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	recordAudit(
		c,
		"start_session",
		commonModels.AuditLevelP2,
		fmt.Sprintf("用户 %s 启动协同录制批次: %s", userName, session.Name),
		"RECORDING_SESSION",
		session.ID,
		session.Name,
		nil,
		session,
	)

	// 广播生命周期事件
	if broker := GetGlobalSSEBroker(); broker != nil {
		broker.BroadcastSessionLifecycleForProduct(productID, session.ID, gin.H{
			"session_id": session.ID,
			"status":     session.Status,
			"event":      "SESSION_STARTED",
		})
	}

	c.JSON(http.StatusCreated, session)
}

// StopRecordingSession 停止协同录制批次 (POST /api/recording-sessions/:id/stop)
func StopRecordingSession(c *gin.Context) { changeRecording(c, false) }

func RemoveProcessFromSession(c *gin.Context) { changeRecording(c, true) }

func changeRecording(c *gin.Context, remove bool) {
	orch := GetGlobalOrchestrator()
	if orch == nil {
		c.JSON(503, gin.H{"error": "录制编排器未就绪"})
		return
	}
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || id == 0 {
		c.JSON(400, gin.H{"error": "无效的录制批次"})
		return
	}
	var processID uint64
	action, verb := "stop_session", "停止录制"
	if remove {
		processID, err = strconv.ParseUint(c.Param("processId"), 10, 64)
		if err != nil || processID == 0 {
			c.JSON(400, gin.H{"error": "无效的进程"})
			return
		}
		action, verb = "remove_recording_process", "移除录制进程"
	}
	uc := commonAuth.GetUserContext(c)
	ctx, pid, admin := c.Request.Context(), GetProductID(c), isCurrentUserAdmin(uc)
	reject := func(err error) {
		code := 500
		for _, n := range []int{403, 404, 409} {
			if strings.HasPrefix(err.Error(), strconv.Itoa(n)) {
				code = n
				break
			}
		}
		c.JSON(code, gin.H{"error": err.Error()})
	}
	before, err := orch.GetSession(ctx, id, uc.UserID, admin, pid)
	if err != nil {
		reject(err)
		return
	}
	if before.Status != models.SessionStatusRecording {
		reject(recorder.ErrSessionAlreadyEnded)
		return
	}
	// 录制素材可分享，操作前仍须校验实际承载录制的私有 Agent。
	if !admin {
		var agents []uint64
		if err = json.Unmarshal(before.LeasedAgentIDs, &agents); err != nil {
			reject(err)
			return
		}
		if len(agents) > 0 {
			var count int64
			if err = models.DB.WithContext(ctx).Model(&models.Agent{}).Where("id IN ? AND product_id=? AND (scope=? OR (scope=? AND owner_id=?))", agents, before.ProductID, models.ScopeShared, models.ScopePrivate, uc.UserID).Count(&count).Error; err != nil {
				reject(err)
				return
			}
			if count != int64(len(agents)) {
				reject(recorder.ErrForbiddenPrivateAgent)
				return
			}
		}
	}
	var targets []uint64
	if err = json.Unmarshal(before.TargetProcessIDs, &targets); err != nil {
		reject(err)
		return
	}
	var snapshots []models.ProcessSnapshotItem
	if err = json.Unmarshal(before.ProcessSnapshots, &snapshots); err != nil {
		reject(err)
		return
	}
	names := map[uint64]string{}
	for _, p := range snapshots {
		names[p.ProcessID] = p.Name
	}
	var affected []string
	for _, target := range targets {
		if remove && target != processID {
			continue
		}
		name := names[target]
		if name == "" {
			name = fmt.Sprintf("进程 #%d", target)
		}
		affected = append(affected, name)
	}
	if remove && len(affected) == 0 {
		c.JSON(404, gin.H{"error": "进程不属于本次录制"})
		return
	}
	cross := before.Scope == models.ScopeShared && before.OwnerID != uc.UserID
	if cross && c.Query("confirm_shared") != "true" {
		var owner models.User
		if err = models.DB.WithContext(ctx).Select("id,name,username").First(&owner, before.OwnerID).Error; err != nil {
			reject(err)
			return
		}
		ownerName := owner.Name
		if ownerName == "" {
			ownerName = owner.Username
		}
		start := before.CreatedAt
		if before.StartedAt != nil {
			start = *before.StartedAt
		}
		c.JSON(409, gin.H{"code": "SHARED_RECORDING_CONFIRM_REQUIRED", "error": "请确认对共享录制的影响", "impact": gin.H{"owner": ownerName, "session_id": id, "name": before.Name, "duration_seconds": max(0, int(time.Since(start).Seconds())), "processes": affected, "ends_session": !remove || len(targets) == 1}})
		return
	}
	var session *models.RecordingSession
	if remove {
		session, err = orch.RemoveProcessFromSession(ctx, id, processID, uc.UserID, admin, pid)
	} else {
		session, err = orch.StopSession(ctx, id, uc.UserID, admin, "USER_STOP", pid)
	}
	result := "SUCCESS"
	if err != nil {
		result = "FAILED"
	}
	outcome := gin.H{"owner_id": before.OwnerID, "operator_id": uc.UserID, "process_id": processID, "processes": affected, "result": result}
	if session != nil {
		outcome["status"] = session.Status
		outcome["target_process_ids"] = session.TargetProcessIDs
	}
	recordAudit(c, action, commonModels.AuditLevelP2, fmt.Sprintf("%s · %s · %s", verb, before.Name, result), "RECORDING_SESSION", id, before.Name, gin.H{"status": before.Status, "target_process_ids": before.TargetProcessIDs}, outcome)
	if err != nil {
		reject(err)
		return
	}
	if cross {
		nctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_, notifyErr := notify.NewDispatcher(models.DB, nil).DispatchSync(nctx, notify.DispatchInput{InboxOnly: true, ProductID: before.ProductID, RecipientUserIDs: []uint{before.OwnerID}, Category: models.NotifCategorySharedRecording, Title: "共享录制已变更", BodyMarkdown: fmt.Sprintf("%s 对「%s」执行了%s。受影响进程为 %s。", uc.Username, before.Name, verb, strings.Join(affected, "、")), SourceType: "RECORDING_SESSION", SourceID: id, LinkURL: fmt.Sprintf("/contract/record?session_id=%d", id), Metadata: outcome})
		if notifyErr != nil {
			log.Printf("录制 #%d 站内通知投递失败 %v", id, notifyErr)
		}
	}
	if broker := GetGlobalSSEBroker(); broker != nil {
		event := "SESSION_STOPPED"
		if session.Status == models.SessionStatusRecording {
			event = "PROCESS_REMOVED"
		}
		broker.BroadcastSessionLifecycleForProduct(pid, id, gin.H{"session_id": id, "status": session.Status, "event": event})
	}
	if remove {
		c.JSON(200, gin.H{"message": "进程监控已移除", "session": session})
		return
	}
	c.JSON(200, session)
}

// PublishRecordingSession 将本人合格的 PRIVATE 录制批次发布为团队 SHARED 素材 (PATCH /api/recording-sessions/:id/publish)
func PublishRecordingSession(c *gin.Context) {
	orch := GetGlobalOrchestrator()
	if orch == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "录制编排器未就绪"})
		return
	}

	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的批次 ID"})
		return
	}

	uc := commonAuth.GetUserContext(c)
	isAdmin := isCurrentUserAdmin(uc)
	userID := uint(0)
	if uc != nil {
		userID = uc.UserID
	}

	session, err := orch.PublishSession(c.Request.Context(), id, userID, isAdmin, GetProductID(c))
	if err != nil {
		if errors.Is(err, recorder.ErrForbiddenPrivateSession) || strings.Contains(err.Error(), "403") {
			c.JSON(http.StatusForbidden, gin.H{"error": err.Error()})
			return
		}
		if errors.Is(err, recorder.ErrSessionNotFound) || strings.Contains(err.Error(), "404") {
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
			return
		}
		if errors.Is(err, recorder.ErrSessionNotCompleted) || strings.Contains(err.Error(), "400") {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	recordAudit(
		c,
		"publish_session",
		commonModels.AuditLevelP2,
		fmt.Sprintf("发布录制批次为共享素材: %s", session.Name),
		"RECORDING_SESSION",
		session.ID,
		session.Name,
		nil,
		session,
	)

	c.JSON(http.StatusOK, session)
}

// DeleteRecordingSession 删除录制批次 (DELETE /api/recording-sessions/:id)
func DeleteRecordingSession(c *gin.Context) {
	orch := GetGlobalOrchestrator()
	if orch == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "录制编排器未就绪"})
		return
	}

	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的批次 ID"})
		return
	}

	uc := commonAuth.GetUserContext(c)
	isAdmin := isCurrentUserAdmin(uc)
	userID := uint(0)
	if uc != nil {
		userID = uc.UserID
	}

	err = orch.DeleteSession(c.Request.Context(), id, userID, isAdmin, GetProductID(c))
	if err != nil {
		if errors.Is(err, recorder.ErrForbiddenPrivateSession) || strings.Contains(err.Error(), "403") {
			c.JSON(http.StatusForbidden, gin.H{"error": err.Error()})
			return
		}
		if errors.Is(err, recorder.ErrSessionNotFound) || strings.Contains(err.Error(), "404") {
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
			return
		}
		if errors.Is(err, recorder.ErrSessionInUse) || strings.Contains(err.Error(), "409") {
			c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	recordAudit(
		c,
		"delete_session",
		commonModels.AuditLevelP1,
		fmt.Sprintf("删除录制批次 [ID=%d]", id),
		"RECORDING_SESSION",
		id,
		"",
		nil,
		nil,
	)

	c.JSON(http.StatusOK, gin.H{"message": "录制批次已删除"})
}

// GetConsistencyReport 架构一致性静态与运行时比对报告 (GET /api/recording-sessions/:id/consistency-report)
func GetConsistencyReport(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的批次 ID"})
		return
	}

	uc := commonAuth.GetUserContext(c)
	isAdmin := isCurrentUserAdmin(uc)
	userID := uint(0)
	if uc != nil {
		userID = uc.UserID
	}

	db := models.DB
	if db == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "数据库未就绪"})
		return
	}

	// 校验批次可见性与分产品归属
	var session models.RecordingSession
	if err := applyProductScope(db.WithContext(c.Request.Context()), GetProductID(c)).Select("id", "scope", "owner_id").Where("id = ?", id).First(&session).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "录制批次不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询批次失败: " + err.Error()})
		return
	}

	if session.Scope == models.ScopePrivate && session.OwnerID != userID && !isAdmin {
		c.JSON(http.StatusForbidden, gin.H{"error": "无权访问该私有录制批次一致性报告"})
		return
	}

	refresh, _ := strconv.ParseBool(c.Query("refresh"))

	report, err := topology.VerifySessionTopology(c.Request.Context(), db, id, refresh)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "生成架构一致性报告失败: " + err.Error()})
		return
	}

	if report != nil && report.Edges == nil {
		report.Edges = make([]topology.ConsistencyEdgeResult, 0)
	}

	c.JSON(http.StatusOK, report)
}

func PreviewRecordingEvents(c *gin.Context) {
	o := GetGlobalOrchestrator()
	if o == nil {
		c.JSON(503, gin.H{"error": "录制编排器未就绪"})
		return
	}
	var req struct {
		IDs []uint64 `json:"target_process_ids" binding:"required,min=1"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(400, gin.H{"error": "请选择录制进程"})
		return
	}
	uc := commonAuth.GetUserContext(c)
	if uc == nil {
		c.JSON(403, gin.H{"error": "缺少访问权限"})
		return
	}
	result, err := o.PreviewEventTargets(c.Request.Context(), recorder.StartSessionReq{ProductID: GetProductID(c), TargetProcessIDs: req.IDs}, uc.UserID, isCurrentUserAdmin(uc))
	if err != nil {
		code := 422
		if errors.Is(err, recorder.ErrForbiddenPrivateAgent) {
			code = 403
		}
		c.JSON(code, gin.H{"error": err.Error()})
		return
	}
	c.JSON(200, result)
}

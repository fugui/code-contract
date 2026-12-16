package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"

	commonAuth "code-common/backend/auth"
	"code-contract/internal/server/hub"
	"code-contract/models"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// SSEEvent SSE 事件载荷（向后兼容别名）
type SSEEvent = hub.UserSSEEvent

var (
	sseKeepAliveInterval = 15 * time.Second
	sseWriteTimeout      = 15 * time.Second
)

// SSEBroker 负责管理 SSE 订阅客户端（绑定 userID）与事件广播
type SSEBroker struct {
	db   *gorm.DB
	core *hub.SSEBroker
}

var (
	globalSSEBroker   *SSEBroker
	globalSSEBrokerMu sync.RWMutex
)

// InitGlobalSSEBroker 初始化全局 SSE Broker 并同步注入 hub 单例
func InitGlobalSSEBroker(db *gorm.DB) *SSEBroker {
	globalSSEBrokerMu.Lock()
	defer globalSSEBrokerMu.Unlock()
	core := hub.NewSSEBroker()
	hub.SetGlobalSSEBroker(core)
	globalSSEBroker = &SSEBroker{
		db:   db,
		core: core,
	}
	return globalSSEBroker
}

// GetGlobalSSEBroker 获取全局 SSE Broker
func GetGlobalSSEBroker() *SSEBroker {
	globalSSEBrokerMu.RLock()
	defer globalSSEBrokerMu.RUnlock()
	return globalSSEBroker
}

// ResetGlobalSSEBroker 测试或重置时使用
func ResetGlobalSSEBroker(b *SSEBroker) {
	globalSSEBrokerMu.Lock()
	defer globalSSEBrokerMu.Unlock()
	globalSSEBroker = b
	if b != nil && b.core != nil {
		hub.SetGlobalSSEBroker(b.core)
	}
}

func (b *SSEBroker) ensureCore() *hub.SSEBroker {
	if b.core == nil {
		b.core = hub.NewSSEBroker()
	}
	return b.core
}

// Subscribe 注册通用订阅客户端 (userID = 0)
func (b *SSEBroker) Subscribe() (uint64, <-chan SSEEvent) {
	return b.SubscribeForUser(0)
}

// SubscribeForUser 注册绑定指定认证用户 userID 的订阅客户端
func (b *SSEBroker) SubscribeForUser(userID uint) (uint64, <-chan SSEEvent) {
	return b.ensureCore().SubscribeForUser(userID)
}

// SubscribeForUserAndProduct 注册绑定指定认证用户与产品域的 SSE 订阅客户端
func (b *SSEBroker) SubscribeForUserAndProduct(userID, productID uint) (uint64, <-chan SSEEvent) {
	return b.ensureCore().SubscribeForUserAndProduct(userID, productID)
}

// SubscribeForPool 注册绑定指定认证用户、产品域与契约版本池的 SSE 订阅客户端
func (b *SSEBroker) SubscribeForPool(userID, productID, versionID uint) (uint64, <-chan SSEEvent) {
	return b.ensureCore().SubscribeForPool(userID, productID, versionID)
}

// Unsubscribe 注销订阅客户端
func (b *SSEBroker) Unsubscribe(id uint64) {
	if b == nil {
		return
	}
	b.ensureCore().Unsubscribe(id)
}

// BroadcastEvent 广播或按 RecipientUserIDs 定向推送事件
func (b *SSEBroker) BroadcastEvent(evt SSEEvent) {
	if b == nil {
		return
	}
	b.ensureCore().Dispatch(evt)
}

// Broadcast 向全体在线客户端广播公共事件
func (b *SSEBroker) Broadcast(eventType string, data any) {
	if b == nil {
		return
	}
	b.ensureCore().Broadcast(eventType, data)
}

// BroadcastToUsers 严格仅向指定 userID 集合在线连接定向推送个人事件（如 notification.created）
func (b *SSEBroker) BroadcastToUsers(userIDs []uint, eventType string, data any) {
	if b == nil {
		return
	}
	b.ensureCore().BroadcastToUsers(userIDs, eventType, data)
}

// BroadcastToUsersForProduct 按 (userID, productID) 隔离定向推送个人事件
func (b *SSEBroker) BroadcastToUsersForProduct(productID uint, userIDs []uint, eventType string, data any) {
	if b == nil {
		return
	}
	b.ensureCore().BroadcastToUsersForProduct(productID, userIDs, eventType, data)
}

// BroadcastNotificationCreated 定向推送新收件箱消息至目标用户连接
func (b *SSEBroker) BroadcastNotificationCreated(userIDs []uint, data interface{}) {
	b.BroadcastToUsers(userIDs, "notification.created", data)
}

// BroadcastNotificationCreatedForProduct 按产品隔离定向推送新收件箱消息
func (b *SSEBroker) BroadcastNotificationCreatedForProduct(productID uint, userIDs []uint, data interface{}) {
	b.BroadcastToUsersForProduct(productID, userIDs, "notification.created", data)
}

// BroadcastMRGateUpdated 广播 MR 质量门禁流水状态更新
func (b *SSEBroker) BroadcastMRGateUpdated(data interface{}) {
	b.BroadcastMRGateUpdatedForProduct(0, data)
}

// BroadcastMRGateUpdatedForProduct 按产品隔离广播 MR 质量门禁流水状态更新
func (b *SSEBroker) BroadcastMRGateUpdatedForProduct(productID uint, data interface{}) {
	if b == nil {
		return
	}
	b.BroadcastEvent(SSEEvent{Event: "mr_gate.updated", ProductID: productID, Data: data})
}

// BroadcastMRGateCompleted 广播 MR 质量门禁检查完成通知
func (b *SSEBroker) BroadcastMRGateCompleted(data interface{}) {
	b.BroadcastMRGateCompletedForProduct(0, data)
}

// BroadcastMRGateCompletedForProduct 按产品隔离广播 MR 质量门禁检查完成通知
func (b *SSEBroker) BroadcastMRGateCompletedForProduct(productID uint, data interface{}) {
	if b == nil {
		return
	}
	b.BroadcastEvent(SSEEvent{Event: "mr_gate.completed", ProductID: productID, Data: data})
}

// BroadcastPreview 实现 recorder.SSEPreviewBroadcaster 接口 (Track A 快轨预览)
func (b *SSEBroker) BroadcastPreview(
	sessionID, processID uint64,
	direction string,
	sno uint64,
	serviceName, operation string,
	capturedAtNs int64,
) {
	b.BroadcastPreviewForProduct(0, sessionID, processID, direction, sno, serviceName, operation, capturedAtNs)
}

// BroadcastPreviewForProduct 按产品隔离推送 Track A 快轨预览事件
func (b *SSEBroker) BroadcastPreviewForProduct(
	productID uint,
	sessionID, processID uint64,
	direction string,
	sno uint64,
	serviceName, operation string,
	capturedAtNs int64,
) {
	b.BroadcastEvent(SSEEvent{
		Event:     "rpc_record.preview",
		ProductID: productID,
		SessionID: sessionID,
		Data: gin.H{
			"session_id":     sessionID,
			"process_id":     processID,
			"direction":      direction,
			"sno":            sno,
			"service_name":   serviceName,
			"operation":      operation,
			"captured_at_ns": capturedAtNs,
		},
	})
}

// BroadcastPersisted 实现 recorder.SSEPreviewBroadcaster 接口 (Track B 落盘完成通知)
func (b *SSEBroker) BroadcastPersisted(
	sessionID, recordID uint64,
	sno uint64,
	exchangeType string,
	latencyUs int64,
	statusCode uint64,
	decodeStatus string,
) {
	b.BroadcastPersistedForProduct(0, sessionID, recordID, sno, exchangeType, latencyUs, statusCode, decodeStatus)
}

// BroadcastPersistedForProduct 按产品隔离推送 Track B 落盘完成事件
func (b *SSEBroker) BroadcastPersistedForProduct(
	productID uint,
	sessionID, recordID uint64,
	sno uint64,
	exchangeType string,
	latencyUs int64,
	statusCode uint64,
	decodeStatus string,
) {
	b.BroadcastEvent(SSEEvent{
		Event:     "rpc_record.persisted",
		ProductID: productID,
		SessionID: sessionID,
		Data: gin.H{
			"session_id":    sessionID,
			"record_id":     recordID,
			"sno":           sno,
			"exchange_type": exchangeType,
			"latency_us":    latencyUs,
			"status_code":   statusCode,
			"decode_status": decodeStatus,
		},
	})
}

// BroadcastSessionLifecycle 广播录制批次生命周期状态变动
func (b *SSEBroker) BroadcastSessionLifecycle(sessionID uint64, data interface{}) {
	b.BroadcastSessionLifecycleForProduct(0, sessionID, data)
}

// BroadcastSessionLifecycleForProduct 按产品隔离广播录制批次生命周期状态变动
func (b *SSEBroker) BroadcastSessionLifecycleForProduct(productID uint, sessionID uint64, data interface{}) {
	b.BroadcastEvent(SSEEvent{
		Event:     "session.lifecycle",
		ProductID: productID,
		SessionID: sessionID,
		Data:      data,
	})
}

// BroadcastAgentLeaseChanged 广播 Agent 租约变动通知
func (b *SSEBroker) BroadcastAgentLeaseChanged(agentID uint64, data interface{}) {
	b.BroadcastAgentLeaseChangedForProduct(0, agentID, data)
}

// BroadcastAgentLeaseChangedForProduct 按产品隔离广播 Agent 租约变动通知
func (b *SSEBroker) BroadcastAgentLeaseChangedForProduct(productID uint, agentID uint64, data interface{}) {
	b.BroadcastEvent(SSEEvent{
		Event:     "agent.lease_changed",
		ProductID: productID,
		Data:      data,
	})
}

// BroadcastGitSyncCompleted 广播 Git 契约同步与编译完成通知
func (b *SSEBroker) BroadcastGitSyncCompleted(data interface{}) {
	b.BroadcastGitSyncCompletedForProduct(0, data)
}

// BroadcastGitSyncCompletedForProduct 按产品隔离广播 Git 契约同步与编译完成通知
func (b *SSEBroker) BroadcastGitSyncCompletedForProduct(productID uint, data interface{}) {
	if b == nil {
		return
	}
	b.BroadcastEvent(SSEEvent{
		Event:     "git_sync.completed",
		ProductID: productID,
		Data:      data,
	})
}

// BroadcastProtoSyncJobProgress 广播 500+ 平台仓批处理同步任务进度 (ADR-27)
func (b *SSEBroker) BroadcastProtoSyncJobProgress(data interface{}) {
	b.BroadcastProtoSyncJobProgressForProduct(0, data)
}

// BroadcastProtoSyncJobProgressForProduct 按产品隔离广播同步批处理进度
func (b *SSEBroker) BroadcastProtoSyncJobProgressForProduct(productID uint, data interface{}) {
	if b == nil {
		return
	}
	b.BroadcastEvent(SSEEvent{
		Event:     "proto_sync_job.progress",
		ProductID: productID,
		Data:      data,
	})
}

// BroadcastProtoPoolReconcileProgress 广播 ADR-28 全池 Stage C+ 协调与 R7/R8 收敛进度
func (b *SSEBroker) BroadcastProtoPoolReconcileProgress(data interface{}) {
	b.BroadcastProtoPoolReconcileProgressForProduct(0, data)
}

// BroadcastProtoPoolReconcileProgressForProduct 按产品隔离广播全池收敛进度
func (b *SSEBroker) BroadcastProtoPoolReconcileProgressForProduct(productID uint, data interface{}) {
	if b == nil {
		return
	}
	b.BroadcastEvent(SSEEvent{
		Event:     "proto_pool_reconcile.progress",
		ProductID: productID,
		Data:      data,
	})
}

// BroadcastProtoPipelineProgress 广播 ADR-29 四阶段可视化流水线编排进度
func (b *SSEBroker) BroadcastProtoPipelineProgress(data interface{}) {
	b.BroadcastProtoPipelineProgressForProduct(0, data)
}

// BroadcastProtoPipelineProgressForProduct 按产品隔离广播四阶段流水线编排进度
func (b *SSEBroker) BroadcastProtoPipelineProgressForProduct(productID uint, data interface{}) {
	if b == nil {
		return
	}
	b.BroadcastEvent(SSEEvent{
		Event:     "proto_pipeline.progress",
		ProductID: productID,
		Data:      data,
	})
}

// BroadcastProtoPublishProgress 广播 ADR-29 阶段 ④ 单仓拓扑编译发布进度
func (b *SSEBroker) BroadcastProtoPublishProgress(data interface{}) {
	b.BroadcastProtoPublishProgressForProduct(0, data)
}

// BroadcastProtoPublishProgressForProduct 按产品隔离广播阶段 ④ 发布进度
func (b *SSEBroker) BroadcastProtoPublishProgressForProduct(productID uint, data interface{}) {
	if b == nil {
		return
	}
	b.BroadcastEvent(SSEEvent{
		Event:     "proto_publish.progress",
		ProductID: productID,
		Data:      data,
	})
}

// BroadcastReplayItemDone 广播单条重放请求执行断言完成
func (b *SSEBroker) BroadcastReplayItemDone(taskID, itemID, recordID uint64, resultStatus string, latencyUs int64) {
	if b == nil {
		return
	}
	b.ensureCore().BroadcastReplayItemDone(taskID, itemID, recordID, resultStatus, latencyUs)
}

// BroadcastReplayItemDoneForProduct 按产品隔离广播单条重放请求执行断言完成
func (b *SSEBroker) BroadcastReplayItemDoneForProduct(productID uint, taskID, itemID, recordID uint64, resultStatus string, latencyUs int64) {
	if b == nil {
		return
	}
	b.ensureCore().BroadcastReplayItemDoneForProduct(productID, taskID, itemID, recordID, resultStatus, latencyUs)
}

// BroadcastReplayCompleted 广播重放任务整包完成汇总
func (b *SSEBroker) BroadcastReplayCompleted(
	taskID uint64,
	lifecycleState, resultStatus string,
	totalRequests, passedRequests, mockHitCount, mockMissCount int,
) {
	if b == nil {
		return
	}
	b.ensureCore().BroadcastReplayCompleted(taskID, lifecycleState, resultStatus, totalRequests, passedRequests, mockHitCount, mockMissCount)
}

// BroadcastReplayCompletedForProduct 按产品隔离广播重放任务完成汇总
func (b *SSEBroker) BroadcastReplayCompletedForProduct(
	productID uint,
	taskID uint64,
	lifecycleState, resultStatus string,
	totalRequests, passedRequests, mockHitCount, mockMissCount int,
) {
	if b == nil {
		return
	}
	b.ensureCore().BroadcastReplayCompletedForProduct(productID, taskID, lifecycleState, resultStatus, totalRequests, passedRequests, mockHitCount, mockMissCount)
}

type sseFlushErrorer interface {
	FlushError() error
}

type sseResponseUnwrapper interface {
	Unwrap() http.ResponseWriter
}

// flushSSEWriter 沿 Unwrap 链查找实现 FlushError() 的底层 Writer，以检测客户端断连或写超时。
// gin.responseWriter 自身实现了 http.Flusher，若直接调用 ResponseController.Flush() 会在碰到
// Flusher 时提前返回而不继续 Unwrap，因此这里显式向下解包调用 FlushError()。
func flushSSEWriter(w http.ResponseWriter) error {
	cur := w
	for cur != nil {
		if fe, ok := cur.(sseFlushErrorer); ok {
			return fe.FlushError()
		}
		u, ok := cur.(sseResponseUnwrapper)
		if !ok {
			break
		}
		cur = u.Unwrap()
	}
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
	return nil
}

// writeAndFlushSSE 为单次 SSE 帧写入设置短时写截止并在完成后清零，
// 既避免 http.Server.WriteTimeout 在 120s 处强杀长连接，又可快速感知半开或阻塞连接。
func writeAndFlushSSE(c *gin.Context, rc *http.ResponseController, payload string) error {
	if sseWriteTimeout > 0 {
		_ = rc.SetWriteDeadline(time.Now().Add(sseWriteTimeout))
		defer func() {
			_ = rc.SetWriteDeadline(time.Time{})
		}()
	}
	if payload != "" {
		if _, err := c.Writer.WriteString(payload); err != nil {
			return err
		}
	}
	return flushSSEWriter(c.Writer)
}

// HandleEventsSSE SSE 实时事件流入口 (GET /api/events)
func HandleEventsSSE(c *gin.Context) {
	broker := GetGlobalSSEBroker()
	if broker == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "SSE Broker 未就绪"})
		return
	}

	uc := commonAuth.GetUserContext(c)
	isAdmin := isCurrentUserAdmin(uc)
	userID := uint(0)
	if uc != nil {
		userID = uc.UserID
	}
	productID := GetProductID(c)
	versionID, err := requestVersion(c)
	if err != nil {
		versionError(c, err)
		return
	}
	if productID > 0 && broker.db != nil {
		db := broker.db.WithContext(c.Request.Context())
		v, err := models.ResolveProductVersion(db, productID, versionID, false)
		if err != nil {
			versionError(c, err)
			return
		}
		versionID = v.ID
	}

	var filterSessionID uint64
	if sIDStr := c.Query("session_id"); sIDStr != "" {
		sID, err := strconv.ParseUint(sIDStr, 10, 64)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "无效的 session_id"})
			return
		}
		filterSessionID = sID

		// 公私域与产品域双重过滤校验：跨产品或他人 PRIVATE 批次禁止订阅
		var session models.RecordingSession
		if err := broker.db.WithContext(c.Request.Context()).Select("id", "product_id", "scope", "owner_id").
			Where("id = ? AND product_id = ?", filterSessionID, productID).First(&session).Error; err != nil {
			c.JSON(http.StatusNotFound, gin.H{"error": "录制批次不存在"})
			return
		}
		if session.Scope == models.ScopePrivate && session.OwnerID != userID && !isAdmin {
			c.JSON(http.StatusForbidden, gin.H{"error": "无权订阅他人的私有录制批次事件"})
			return
		}
	}

	var filterTaskID uint64
	if tIDStr := c.Query("task_id"); tIDStr != "" {
		tID, err := strconv.ParseUint(tIDStr, 10, 64)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "无效的 task_id"})
			return
		}
		filterTaskID = tID

		// 公私域与产品域双重过滤校验：跨产品或他人重放任务禁止订阅
		var task models.ReplayTask
		if err := broker.db.WithContext(c.Request.Context()).Select("id", "product_id", "owner_id").
			Where("id = ? AND product_id = ?", filterTaskID, productID).First(&task).Error; err != nil {
			c.JSON(http.StatusNotFound, gin.H{"error": "重放任务不存在"})
			return
		}
		if task.OwnerID != userID && !isAdmin {
			c.JSON(http.StatusForbidden, gin.H{"error": "无权订阅他人的重放任务事件"})
			return
		}
	}

	rc := http.NewResponseController(c.Writer)
	// 清除 http.Server.WriteTimeout（默认 120s）给连接设置的全局写截止时间
	_ = rc.SetWriteDeadline(time.Time{})

	// 开启 SSE 响应头
	c.Writer.Header().Set("Content-Type", "text/event-stream")
	c.Writer.Header().Set("Cache-Control", "no-cache")
	c.Writer.Header().Set("Connection", "keep-alive")
	c.Writer.Header().Set("X-Accel-Buffering", "no")
	c.Writer.WriteHeader(http.StatusOK)
	c.Writer.WriteHeaderNow()
	if err := writeAndFlushSSE(c, rc, ""); err != nil {
		return
	}

	// 严格将当前连接绑定至认证用户 (userID, productID)，保障跨产品与跨用户零泄露
	subID, eventCh := broker.ensureCore().SubscribeForPool(userID, productID, versionID)
	defer broker.Unsubscribe(subID)

	ticker := time.NewTicker(sseKeepAliveInterval)
	defer ticker.Stop()

	for {
		select {
		case <-c.Request.Context().Done():
			return
		case <-ticker.C:
			if keepAliveErr := writeAndFlushSSE(c, rc, ": keep-alive\n\n"); keepAliveErr != nil {
				return
			}
		case evt, ok := <-eventCh:
			if !ok {
				return
			}
			if filterSessionID > 0 && evt.SessionID > 0 && evt.SessionID != filterSessionID {
				continue
			}
			if filterTaskID > 0 && evt.TaskID > 0 && evt.TaskID != filterTaskID {
				continue
			}

			dataBytes, err := json.Marshal(evt.Data)
			if err != nil {
				continue
			}
			frame := fmt.Sprintf("event: %s\ndata: %s\n\n", evt.Event, string(dataBytes))
			if writeErr := writeAndFlushSSE(c, rc, frame); writeErr != nil {
				return
			}
		}
	}
}

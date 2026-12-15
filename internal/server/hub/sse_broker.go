package hub

import (
	"sync"
)

// EventBroadcaster 通用与按用户定向 SSE 推送接口（解耦 internal/server/* 与 handlers）
type EventBroadcaster interface {
	Broadcast(eventType string, data any)
	BroadcastToUsers(userIDs []uint, eventType string, data any)
}

// ProductEventBroadcaster 可选按产品隔离的 SSE 推送扩展接口。
type ProductEventBroadcaster interface {
	BroadcastForProduct(productID uint, eventType string, data any)
	BroadcastToUsersForProduct(productID uint, userIDs []uint, eventType string, data any)
}

type sseClient struct {
	id        uint64
	userID    uint
	productID uint
	versionID uint
	ch        chan UserSSEEvent
}

// UserSSEEvent 标准化 SSE 事件结构体
type UserSSEEvent struct {
	Event            string
	Data             any
	ProductID        uint
	VersionID        uint
	SessionID        uint64
	TaskID           uint64
	RecipientUserIDs []uint
}

// SSEBroker 负责管理按 userID 绑定的 SSE 订阅客户端与定向/广播投递
type SSEBroker struct {
	mu      sync.RWMutex
	nextID  uint64
	clients map[uint64]*sseClient
}

var (
	globalBroker   *SSEBroker
	globalBrokerMu sync.RWMutex
)

// NewSSEBroker 创建新的 SSEBroker
func NewSSEBroker() *SSEBroker {
	return &SSEBroker{
		clients: make(map[uint64]*sseClient),
	}
}

// GetGlobalSSEBroker 获取全局 SSEBroker 单例
func GetGlobalSSEBroker() *SSEBroker {
	globalBrokerMu.RLock()
	b := globalBroker
	globalBrokerMu.RUnlock()
	if b != nil {
		return b
	}
	globalBrokerMu.Lock()
	defer globalBrokerMu.Unlock()
	if globalBroker == nil {
		globalBroker = NewSSEBroker()
	}
	return globalBroker
}

// SetGlobalSSEBroker 注入或替换全局 SSEBroker
func SetGlobalSSEBroker(b *SSEBroker) {
	globalBrokerMu.Lock()
	defer globalBrokerMu.Unlock()
	globalBroker = b
}

// Subscribe 注册匿名/系统级订阅客户端 (userID = 0)
func (b *SSEBroker) Subscribe() (uint64, <-chan UserSSEEvent) {
	return b.SubscribeForUser(0)
}

// SubscribeForUser 注册绑定指定认证用户 userID 的订阅客户端 (productID = 0)
func (b *SSEBroker) SubscribeForUser(userID uint) (uint64, <-chan UserSSEEvent) {
	return b.SubscribeForUserAndProduct(userID, 0)
}

// SubscribeForUserAndProduct 注册绑定指定认证用户与产品域的 SSE 订阅客户端
func (b *SSEBroker) SubscribeForUserAndProduct(userID, productID uint) (uint64, <-chan UserSSEEvent) {
	return b.SubscribeForPool(userID, productID, 0)
}

func (b *SSEBroker) SubscribeForPool(userID, productID, versionID uint) (uint64, <-chan UserSSEEvent) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.nextID++
	id := b.nextID
	ch := make(chan UserSSEEvent, 128)
	b.clients[id] = &sseClient{
		id:        id,
		userID:    userID,
		productID: productID,
		versionID: versionID,
		ch:        ch,
	}
	return id, ch
}

// Unsubscribe 注销订阅客户端并安全关闭通道
func (b *SSEBroker) Unsubscribe(id uint64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if cli, ok := b.clients[id]; ok {
		delete(b.clients, id)
		close(cli.ch)
	}
}

// Dispatch 分发单条事件：若指定了 RecipientUserIDs 则严格按 userID 白名单定向投递，否则广播给全体在线客户端
func (b *SSEBroker) Dispatch(evt UserSSEEvent) {
	if b == nil {
		return
	}
	var targetUsers map[uint]struct{}
	if len(evt.RecipientUserIDs) > 0 {
		targetUsers = make(map[uint]struct{}, len(evt.RecipientUserIDs))
		for _, uid := range evt.RecipientUserIDs {
			if uid > 0 {
				targetUsers[uid] = struct{}{}
			}
		}
		if len(targetUsers) == 0 {
			return
		}
	}

	b.mu.RLock()
	defer b.mu.RUnlock()
	for _, cli := range b.clients {
		if evt.VersionID != 0 && (evt.ProductID == 0 || evt.VersionID != cli.versionID) {
			continue
		}
		if evt.ProductID > 0 && cli.productID != evt.ProductID {
			continue
		}
		if targetUsers != nil {
			if _, ok := targetUsers[cli.userID]; !ok {
				continue
			}
		}
		select {
		case cli.ch <- evt:
		default:
			// 慢客户端丢弃单帧，不阻塞核心控制面
		}
	}
}

// Broadcast 向全体在线客户端广播公共事件
func (b *SSEBroker) Broadcast(eventType string, data any) {
	b.Dispatch(UserSSEEvent{
		Event: eventType,
		Data:  data,
	})
}

// BroadcastForProduct 按 product_id 隔离广播公共事件。
func (b *SSEBroker) BroadcastForProduct(productID uint, eventType string, data any) {
	b.Dispatch(UserSSEEvent{
		Event:     eventType,
		Data:      data,
		ProductID: productID,
	})
}

// BroadcastToUsers 严格仅向 userID 匹配的在线客户端定向推送个人事件（如 notification.created，杜绝跨用户收件箱泄露）
func (b *SSEBroker) BroadcastToUsers(userIDs []uint, eventType string, data any) {
	b.BroadcastToUsersForProduct(0, userIDs, eventType, data)
}

// BroadcastToUsersForProduct 按 (userID, productID) 隔离定向推送事件
func (b *SSEBroker) BroadcastToUsersForProduct(productID uint, userIDs []uint, eventType string, data any) {
	if len(userIDs) == 0 {
		return
	}
	b.Dispatch(UserSSEEvent{
		Event:            eventType,
		Data:             data,
		ProductID:        productID,
		RecipientUserIDs: userIDs,
	})
}

// BroadcastReplayItemDone 推送单条重放请求执行与断言完成 SSE 事件
func (b *SSEBroker) BroadcastReplayItemDone(taskID, itemID, recordID uint64, resultStatus string, latencyUs int64) {
	b.BroadcastReplayItemDoneForProduct(0, taskID, itemID, recordID, resultStatus, latencyUs)
}

// BroadcastReplayItemDoneForProduct 按 product_id 隔离推送单条重放完成事件
func (b *SSEBroker) BroadcastReplayItemDoneForProduct(productID uint, taskID, itemID, recordID uint64, resultStatus string, latencyUs int64) {
	if b == nil || taskID == 0 {
		return
	}
	b.Dispatch(UserSSEEvent{
		Event:     "replay.item_done",
		ProductID: productID,
		TaskID:    taskID,
		Data: map[string]any{
			"task_id":       taskID,
			"item_id":       itemID,
			"record_id":     recordID,
			"result_status": resultStatus,
			"latency_us":    latencyUs,
		},
	})
}

// BroadcastReplayCompleted 推送重放任务整包完成汇总 SSE 事件
func (b *SSEBroker) BroadcastReplayCompleted(taskID uint64, lifecycleState, resultStatus string, total, passed, mockHit, mockMiss int) {
	b.BroadcastReplayCompletedForProduct(0, taskID, lifecycleState, resultStatus, total, passed, mockHit, mockMiss)
}

// BroadcastReplayCompletedForProduct 按 product_id 隔离推送重放任务完成汇总事件
func (b *SSEBroker) BroadcastReplayCompletedForProduct(productID uint, taskID uint64, lifecycleState, resultStatus string, total, passed, mockHit, mockMiss int) {
	if b == nil || taskID == 0 {
		return
	}
	b.Dispatch(UserSSEEvent{
		Event:     "replay.completed",
		ProductID: productID,
		TaskID:    taskID,
		Data: map[string]any{
			"task_id":         taskID,
			"lifecycle_state": lifecycleState,
			"result_status":   resultStatus,
			"total_requests":  total,
			"passed_requests": passed,
			"mock_hit_count":  mockHit,
			"mock_miss_count": mockMiss,
		},
	})
}

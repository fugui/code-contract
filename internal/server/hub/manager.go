package hub

import (
	"bytes"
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

	commonAudit "code-common/backend/audit"
	"code-contract/config"
	"code-contract/internal/server/topology"
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"golang.org/x/sync/singleflight"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type rearmBackoffState struct {
	nextAllowed time.Time
	backoffIdx  int
}

var rearmBackoffIntervals = []time.Duration{
	10 * time.Second,
	30 * time.Second,
	60 * time.Second,
	300 * time.Second,
}

// AgentRegisterReq 注册 Agent 请求
type AgentRegisterReq struct {
	ProductID   uint   `json:"product_id"`
	Name        string `json:"name"`
	Scope       string `json:"scope"`
	Endpoint    string `json:"endpoint"`
	ClaimCode   string `json:"claim_code"`
	Description string `json:"description"`
}

// AgentUpdateReq 更新 Agent 请求
type AgentUpdateReq struct {
	BoundVersionID json.RawMessage `json:"bound_version_id"`
	Name           *string         `json:"name,omitempty"`
	Endpoint       *string         `json:"endpoint,omitempty"`
	ClaimCode      *string         `json:"claim_code,omitempty"`
	Description    *string         `json:"description,omitempty"`
}

// AgentListQuery 列表查询参数
type AgentListQuery struct {
	Scope     string `form:"scope"`
	Status    string `form:"status"`
	Keyword   string `form:"keyword"`
	AllOwners bool   `form:"all_owners"`
	Page      int    `form:"page"`
	PageSize  int    `form:"page_size"`
}

// ForceUnlockReq 强制解锁租约请求
type ForceUnlockReq struct {
	Reason string `json:"reason" binding:"required"`
}

// AgentEvent SSE 事件定义
type AgentEvent struct {
	Type      string      `json:"type"` // e.g. "STATUS_CHANGE", "LEASE_CHANGE", "DISCOVERED_PROCESSES"
	AgentID   uint64      `json:"agent_id"`
	Timestamp int64       `json:"timestamp"`
	Data      interface{} `json:"data"`
}

// MaxRecordingLeaseMismatches defines consecutive heartbeats where the Agent reports no matching
// RECORDING lease before the control plane reconciles the orphaned RecordingSession to FAILED.
const MaxRecordingLeaseMismatches = 3

type recordingLeaseMismatchState struct {
	refID uint64
	count int
}

// Manager 控制面与 Agent 通信及租约调度中枢
type Manager struct {
	db                    *gorm.DB
	cfg                   *config.Config
	httpClient            *http.Client
	discoveryClient       *http.Client
	failureCounters       sync.Map // agentID (uint64) -> int (consecutive failures)
	leaseMismatchCounters sync.Map // agentID (uint64) -> recordingLeaseMismatchState
	eventSubscribers      sync.Map // subscriberID -> chan AgentEvent
	subCounter            uint64
	subMutex              sync.Mutex
	rearmGroup            singleflight.Group
	rearmBackoffs         sync.Map // agentID -> *rearmBackoffState
	rearmMu               sync.Mutex
}

// recordRecordingLeaseMismatch tracks consecutive mismatches for a RECORDING lease.
// It returns true once the mismatch count reaches MaxRecordingLeaseMismatches.
func (m *Manager) recordRecordingLeaseMismatch(agentID, refID uint64, matched bool) bool {
	if matched {
		m.leaseMismatchCounters.Delete(agentID)
		return false
	}
	next := recordingLeaseMismatchState{refID: refID, count: 1}
	if val, ok := m.leaseMismatchCounters.Load(agentID); ok {
		if prev, ok := val.(recordingLeaseMismatchState); ok && prev.refID == refID {
			next.count = prev.count + 1
		}
	}
	m.leaseMismatchCounters.Store(agentID, next)
	return next.count >= MaxRecordingLeaseMismatches
}

func newAgentHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			// 严格禁止跟随 HTTP 重定向，防御 SSRF 绕过
			return http.ErrUseLastResponse
		},
	}
}

// NewManager 构造 Hub 管理器
func NewManager(db *gorm.DB, cfg *config.Config) *Manager {
	return &Manager{
		db:              db,
		cfg:             cfg,
		httpClient:      newAgentHTTPClient(HeartbeatTimeout),
		discoveryClient: newAgentHTTPClient(DiscoveryTimeout),
	}
}

func (m *Manager) effectiveDiscoveryClient() *http.Client {
	if m.discoveryClient != nil {
		return m.discoveryClient
	}
	return m.httpClient
}

// RegisterAgent 注册并立即握手探活 Agent
func (m *Manager) RegisterAgent(ctx context.Context, req AgentRegisterReq, currentUserID uint, isAdmin bool) (*models.Agent, error) {
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return nil, errors.New("Agent 名称不能为空")
	}

	scope := strings.ToUpper(strings.TrimSpace(req.Scope))
	if scope != models.ScopeShared && scope != models.ScopePrivate {
		scope = models.ScopeShared
	}

	// 权限核验：普通用户严禁创建公共 SHARED Agent (403 Forbidden)
	if scope == models.ScopeShared && !isAdmin {
		return nil, ErrAgentForbidden
	}

	devAllowLoopback := false
	if m.cfg != nil {
		devAllowLoopback = m.cfg.AgentHub.DevAllowLoopback
	}

	validEp, err := ValidateAgentEndpoint(req.Endpoint, devAllowLoopback)
	if err != nil {
		return nil, err
	}

	// 查重：同产品下名称唯一，端点全局唯一
	var nameCount int64
	if err := m.db.Model(&models.Agent{}).Where("product_id = ? AND name = ?", req.ProductID, name).Count(&nameCount).Error; err != nil {
		return nil, err
	}
	if nameCount > 0 {
		return nil, errors.New("Agent 名称已存在")
	}

	var epCount int64
	if err := m.db.Model(&models.Agent{}).Where("endpoint = ?", validEp).Count(&epCount).Error; err != nil {
		return nil, err
	}
	if epCount > 0 {
		return nil, errors.New("Agent 端点已存在")
	}

	// 立即向 Agent 发起握手探活请求，校验认领码与主协议版本
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, validEp+"/agent/v1/health", nil)
	if err != nil {
		return nil, err
	}
	if req.ClaimCode != "" {
		httpReq.Header.Set(agentproto.HeaderClaimCode, req.ClaimCode)
	}

	httpResp, err := m.httpClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("连接 Agent 探针失败: %w", err)
	}
	defer httpResp.Body.Close()

	if httpResp.StatusCode == http.StatusForbidden {
		return nil, ErrAgentClaimCodeMismatch
	}
	if httpResp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Agent 握手异常状态码: %d", httpResp.StatusCode)
	}

	var handshake agentproto.HandshakeResp
	if err := json.NewDecoder(httpResp.Body).Decode(&handshake); err != nil {
		return nil, fmt.Errorf("解析 Agent 握手载荷失败: %w", err)
	}

	// 校验协议版本主版本号必须为 "1.0"
	if handshake.ProtocolVersion != "" && !strings.HasPrefix(handshake.ProtocolVersion, "1.") {
		return nil, ErrAgentVersionMismatch
	}

	var ownerID *uint
	if scope == models.ScopePrivate {
		ownerID = &currentUserID
	}

	now := time.Now()
	eventCapJSON := datatypes.JSON([]byte("{}"))
	if handshake.ContractEvent != nil {
		if b, mErr := json.Marshal(handshake.ContractEvent); mErr == nil {
			eventCapJSON = datatypes.JSON(b)
		}
	}
	agent := &models.Agent{
		ProductID:              req.ProductID,
		Name:                   name,
		Endpoint:               validEp,
		Scope:                  scope,
		OwnerID:                ownerID,
		ClaimCode:              req.ClaimCode,
		Status:                 models.AgentStatusOnline,
		BootID:                 handshake.BootID,
		AgentVersion:           handshake.AgentVersion,
		ProtocolVersion:        handshake.ProtocolVersion,
		KernelVersion:          handshake.KernelVersion,
		HasEbpfCap:             handshake.HasEbpfCap,
		CapDetail:              handshake.CapDetail,
		EventChannelCapability: eventCapJSON,
		LastHeartbeatAt:        &now,
		Description:            req.Description,
		CreatedBy:              currentUserID,
		UpdatedBy:              currentUserID,
	}

	if err := m.db.Create(agent).Error; err != nil {
		if strings.Contains(err.Error(), "duplicate") || strings.Contains(err.Error(), "23505") {
			return nil, errors.New("Agent 名称或端点已存在")
		}
		return nil, err
	}

	m.BroadcastEvent(AgentEvent{
		Type:      "STATUS_CHANGE",
		AgentID:   agent.ID,
		Timestamp: now.Unix(),
		Data:      agent,
	})

	return agent, nil
}

// UpdateAgent 更新 Agent 信息
func (m *Manager) UpdateAgent(ctx context.Context, agentID uint64, req AgentUpdateReq, currentUserID uint, isAdmin bool) (*models.Agent, error) {
	db := m.db.WithContext(ctx)
	update := func(tx *gorm.DB) (*models.Agent, error) {
		return m.updateAgent(tx, agentID, req, currentUserID, isAdmin)
	}
	if req.BoundVersionID == nil && req.Endpoint == nil {
		return update(db)
	}
	var row models.Agent
	if err := db.Select("product_id").First(&row, agentID).Error; err != nil {
		return nil, err
	}
	var result *models.Agent
	err := models.WithProductLock(db, row.ProductID, func(tx *gorm.DB) error {
		var err error
		result, err = update(tx)
		return err
	})
	return result, err
}
func (m *Manager) updateAgent(db *gorm.DB, agentID uint64, req AgentUpdateReq, currentUserID uint, isAdmin bool) (*models.Agent, error) {

	var agent models.Agent
	if err := db.Clauses(clause.Locking{Strength: "UPDATE"}).First(&agent, agentID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrAgentNotFound
		}
		return nil, err
	}

	// ScopeWriteGuard
	if agent.Scope == models.ScopeShared && !isAdmin {
		return nil, ErrAgentForbidden
	}
	if agent.Scope == models.ScopePrivate && !isAdmin && (agent.OwnerID == nil || *agent.OwnerID != currentUserID) {
		return nil, ErrAgentForbidden
	}

	updates := map[string]interface{}{
		"updated_by": currentUserID,
	}

	if req.BoundVersionID != nil {
		if agent.LeaseType != models.AgentLeaseNone {
			return nil, ErrAgentLeaseActive
		}
		var vid *uint
		if err := json.Unmarshal(req.BoundVersionID, &vid); err != nil || vid != nil && (*vid == 0 || uint64(*vid) > 1<<63-1) {
			return nil, models.ErrInvalidVersion
		}
		if vid != nil {
			if _, err := models.ResolveProductVersion(db, agent.ProductID, *vid, true); err != nil {
				return nil, err
			}
		}
		updates["bound_version_id"] = vid
		agent.BoundVersionID = vid
	}
	if req.Name != nil {
		name := strings.TrimSpace(*req.Name)
		if name == "" {
			return nil, errors.New("Agent 名称不能为空")
		}
		if name != agent.Name {
			var count int64
			if err := db.Model(&models.Agent{}).Where("product_id = ? AND name = ? AND id != ?", agent.ProductID, name, agentID).Count(&count).Error; err != nil {
				return nil, err
			}
			if count > 0 {
				return nil, errors.New("Agent 名称已存在冲突")
			}
			updates["name"] = name
			agent.Name = name
		}
	}

	if req.Endpoint != nil {
		if agent.LeaseType != models.AgentLeaseNone {
			return nil, ErrAgentLeaseActive
		}
		devAllowLoopback := false
		if m.cfg != nil {
			devAllowLoopback = m.cfg.AgentHub.DevAllowLoopback
		}
		validEp, err := ValidateAgentEndpoint(*req.Endpoint, devAllowLoopback)
		if err != nil {
			return nil, err
		}
		if validEp != agent.Endpoint {
			var count int64
			if err := db.Model(&models.Agent{}).Where("endpoint = ? AND id != ?", validEp, agentID).Count(&count).Error; err != nil {
				return nil, err
			}
			if count > 0 {
				return nil, errors.New("Agent 访问端点已存在冲突")
			}
			// 切换主机时不能继承原来同名端点、同数字 UID 的注入权限。
			if agent.Scope == models.ScopeShared {
				if err := db.Where("agent_id=? AND product_id=?", agentID, agent.ProductID).Delete(&models.AgentEventPolicy{}).Error; err != nil {
					return nil, err
				}
			}
			updates["endpoint"] = validEp
			agent.Endpoint = validEp
		}
	}

	if req.ClaimCode != nil {
		updates["claim_code"] = *req.ClaimCode
		agent.ClaimCode = *req.ClaimCode
	}
	if req.Description != nil {
		updates["description"] = *req.Description
		agent.Description = *req.Description
	}

	if err := db.Model(&models.Agent{}).Where("id = ?", agentID).Updates(updates).Error; err != nil {
		return nil, err
	}

	return &agent, nil
}

// DeleteAgent 删除 Agent
func (m *Manager) DeleteAgent(ctx context.Context, agentID uint64, currentUserID uint, isAdmin bool) error {
	var agent models.Agent
	if err := m.db.First(&agent, agentID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrAgentNotFound
		}
		return err
	}

	// ScopeWriteGuard
	if agent.Scope == models.ScopeShared && !isAdmin {
		return ErrAgentForbidden
	}
	if agent.Scope == models.ScopePrivate && !isAdmin && (agent.OwnerID == nil || *agent.OwnerID != currentUserID) {
		return ErrAgentForbidden
	}

	if agent.LeaseType != models.AgentLeaseNone {
		return ErrAgentLeaseActive
	}

	var procCount int64
	if err := m.db.Model(&models.Process{}).Where("agent_id = ?", agentID).Count(&procCount).Error; err != nil {
		return err
	}
	if procCount > 0 {
		return ErrAgentHasProcesses
	}

	return m.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("agent_id=? AND product_id=?", agentID, agent.ProductID).Delete(&models.AgentEventPolicy{}).Error; err != nil {
			return err
		}
		return tx.Delete(&agent).Error
	})
}

// GetAgent 获取单个 Agent 详情
func (m *Manager) GetAgent(ctx context.Context, agentID uint64, currentUserID uint, isAdmin bool) (*models.Agent, error) {
	var agent models.Agent
	if err := m.db.Preload("Owner").Preload("LeaseHolder").First(&agent, agentID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrAgentNotFound
		}
		return nil, err
	}

	// ScopeReadGuard
	if !isAdmin && agent.Scope == models.ScopePrivate && (agent.OwnerID == nil || *agent.OwnerID != currentUserID) {
		return nil, ErrAgentForbidden
	}

	if agent.Owner != nil {
		agent.Owner.Email = ""
	}
	if agent.LeaseHolder != nil {
		agent.LeaseHolder.Email = ""
	}

	return &agent, nil
}

// ListAgents 分页查询 Agent 列表
func (m *Manager) ListAgents(ctx context.Context, query AgentListQuery, currentUserID uint, isAdmin bool) ([]models.Agent, int64, error) {
	dbQuery := m.db.Model(&models.Agent{}).Preload("Owner").Preload("LeaseHolder")

	allOwners := query.AllOwners && isAdmin
	scope := strings.ToUpper(strings.TrimSpace(query.Scope))

	// ScopeReadGuard: 严格公私域过滤与本人私有隔离
	if scope == models.ScopeShared {
		dbQuery = dbQuery.Where("scope = ?", models.ScopeShared)
	} else if scope == models.ScopePrivate {
		if allOwners {
			dbQuery = dbQuery.Where("scope = ?", models.ScopePrivate)
		} else {
			dbQuery = dbQuery.Where("scope = ? AND owner_id = ?", models.ScopePrivate, currentUserID)
		}
	} else if scope != "" {
		dbQuery = dbQuery.Where("scope = ?", scope)
	} else {
		if !allOwners {
			dbQuery = dbQuery.Where("scope = ? OR (scope = ? AND owner_id = ?)", models.ScopeShared, models.ScopePrivate, currentUserID)
		}
	}

	if query.Status != "" {
		dbQuery = dbQuery.Where("status = ?", query.Status)
	}
	if query.Keyword != "" {
		k := "%" + query.Keyword + "%"
		dbQuery = dbQuery.Where("name ILIKE ? OR endpoint ILIKE ?", k, k)
	}

	var total int64
	if err := dbQuery.Count(&total).Error; err != nil {
		return nil, 0, err
	}

	page := query.Page
	if page < 1 {
		page = 1
	}
	pageSize := query.PageSize
	if pageSize <= 0 {
		pageSize = 25
	}

	var items []models.Agent
	offset := (page - 1) * pageSize
	if err := dbQuery.Order("id ASC").Offset(offset).Limit(pageSize).Find(&items).Error; err != nil {
		return nil, 0, err
	}

	for i := range items {
		if items[i].Owner != nil {
			items[i].Owner.Email = ""
		}
		if items[i].LeaseHolder != nil {
			items[i].LeaseHolder.Email = ""
		}
	}

	return items, total, nil
}

// HandshakeAgent 主动探测并对齐 Agent 状态
func (m *Manager) HandshakeAgent(ctx context.Context, agentID uint64, currentUserID uint, isAdmin bool) (*agentproto.HandshakeResp, error) {
	agent, err := m.GetAgent(ctx, agentID, currentUserID, isAdmin)
	if err != nil {
		return nil, err
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, agent.Endpoint+"/agent/v1/health", nil)
	if err != nil {
		return nil, err
	}
	if agent.ClaimCode != "" {
		httpReq.Header.Set(agentproto.HeaderClaimCode, agent.ClaimCode)
	}
	if agent.LeaseType != "" {
		httpReq.Header.Set(agentproto.HeaderExpectedLeaseType, agent.LeaseType)
		if agent.LeaseRefID != nil {
			httpReq.Header.Set(agentproto.HeaderExpectedLeaseRef, strconv.FormatUint(*agent.LeaseRefID, 10))
		}
	}

	httpResp, err := m.httpClient.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer httpResp.Body.Close()

	if httpResp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("agent handshake returned status %d", httpResp.StatusCode)
	}

	var handshake agentproto.HandshakeResp
	if err := json.NewDecoder(httpResp.Body).Decode(&handshake); err != nil {
		return nil, err
	}

	m.failureCounters.Store(agentID, 0)
	now := time.Now()
	updates := map[string]interface{}{
		"status":            models.AgentStatusOnline,
		"last_heartbeat_at": &now,
		"boot_id":           handshake.BootID,
		"agent_version":     handshake.AgentVersion,
		"protocol_version":  handshake.ProtocolVersion,
		"kernel_version":    handshake.KernelVersion,
		"has_ebpf_cap":      handshake.HasEbpfCap,
		"cap_detail":        handshake.CapDetail,
	}
	if handshake.ContractEvent != nil {
		if b, mErr := json.Marshal(handshake.ContractEvent); mErr == nil {
			updates["event_channel_capability"] = datatypes.JSON(b)
		}
	}
	_ = m.db.Model(&models.Agent{}).Where("id = ?", agentID).Updates(updates).Error

	m.BroadcastEvent(AgentEvent{
		Type:      "STATUS_CHANGE",
		AgentID:   agentID,
		Timestamp: now.Unix(),
		Data:      map[string]string{"status": models.AgentStatusOnline},
	})

	return &handshake, nil
}

// DiscoverProcesses 触发 Agent 进程发现
func (m *Manager) DiscoverProcesses(ctx context.Context, agentID uint64, currentUserID uint, isAdmin bool) ([]agentproto.DiscoveredProcess, error) {
	var agent models.Agent
	if err := m.db.First(&agent, agentID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrAgentNotFound
		}
		return nil, err
	}

	// ScopeReadGuard: SHARED 仅管理员可触发发现；PRIVATE 仅本人或管理员可触发
	if agent.Scope == models.ScopeShared && !isAdmin {
		return nil, ErrAgentForbidden
	}
	if agent.Scope == models.ScopePrivate && !isAdmin && (agent.OwnerID == nil || *agent.OwnerID != currentUserID) {
		return nil, ErrAgentForbidden
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, agent.Endpoint+"/agent/v1/processes/discover", nil)
	if err != nil {
		return nil, err
	}
	if agent.ClaimCode != "" {
		httpReq.Header.Set(agentproto.HeaderClaimCode, agent.ClaimCode)
	}

	httpResp, err := m.effectiveDiscoveryClient().Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer httpResp.Body.Close()

	if httpResp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("discover processes returned status %d", httpResp.StatusCode)
	}

	var wrapper struct {
		Items []agentproto.DiscoveredProcess `json:"items"`
	}
	if err := json.NewDecoder(httpResp.Body).Decode(&wrapper); err != nil {
		return nil, err
	}

	return wrapper.Items, nil
}

// ProbeAgentOnce 单次探活单个 Agent 并执行租约与 boot_id 状态自愈对齐 (ADR-03)
func (m *Manager) ProbeAgentOnce(ctx context.Context, agentID uint64) error {
	var agent models.Agent
	if err := m.db.First(&agent, agentID).Error; err != nil {
		return err
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, agent.Endpoint+"/agent/v1/health", nil)
	if err != nil {
		return err
	}
	if agent.ClaimCode != "" {
		httpReq.Header.Set(agentproto.HeaderClaimCode, agent.ClaimCode)
	}
	if agent.LeaseType != "" {
		httpReq.Header.Set(agentproto.HeaderExpectedLeaseType, agent.LeaseType)
		if agent.LeaseRefID != nil {
			httpReq.Header.Set(agentproto.HeaderExpectedLeaseRef, strconv.FormatUint(*agent.LeaseRefID, 10))
		}
	}

	httpResp, doErr := m.httpClient.Do(httpReq)

	now := time.Now()

	if doErr != nil || (httpResp != nil && httpResp.StatusCode != http.StatusOK) {
		if httpResp != nil {
			_ = httpResp.Body.Close()
		}

		// 失败计数递增
		val, _ := m.failureCounters.LoadOrStore(agentID, 0)
		fails := val.(int) + 1
		m.failureCounters.Store(agentID, fails)

		if fails >= MaxMissedHeartbeats {
			m.leaseMismatchCounters.Delete(agentID)
			// 连续 3 次探活失败：标记 OFFLINE，释放租约，并将关联进行中的任务标记为 FAILED
			_ = m.db.Transaction(func(tx *gorm.DB) error {
				if agent.LeaseType == models.AgentLeaseRecording && agent.LeaseRefID != nil {
					_ = tx.Model(&models.RecordingSession{}).Where("id = ? AND status = ?", *agent.LeaseRefID, models.SessionStatusRecording).
						Updates(map[string]interface{}{
							"status":      models.SessionStatusFailed,
							"stop_reason": "Agent offline after 3 missed heartbeats",
						}).Error
				} else if agent.LeaseType == models.AgentLeaseReplay && agent.LeaseRefID != nil {
					_ = tx.Model(&models.ReplayTask{}).Where("id = ? AND lifecycle_state NOT IN ('CANCELLED','FAILED','COMPLETED')", *agent.LeaseRefID).
						Updates(map[string]interface{}{
							"lifecycle_state": models.SessionStatusFailed,
							"error_message":   "Agent offline after 3 missed heartbeats",
						}).Error
				}

				return tx.Model(&models.Agent{}).Where("id = ?", agentID).Updates(map[string]interface{}{
					"status":            models.AgentStatusOffline,
					"lease_type":        models.AgentLeaseNone,
					"lease_ref_id":      nil,
					"lease_holder_id":   nil,
					"lease_acquired_at": nil,
					"lease_expires_at":  nil,
				}).Error
			})

			m.BroadcastEvent(AgentEvent{
				Type:      "STATUS_CHANGE",
				AgentID:   agentID,
				Timestamp: now.Unix(),
				Data:      map[string]string{"status": models.AgentStatusOffline},
			})
		}
		return nil
	}

	defer httpResp.Body.Close()
	m.failureCounters.Store(agentID, 0) // 重置失败计数

	var handshake agentproto.HandshakeResp
	if err := json.NewDecoder(httpResp.Body).Decode(&handshake); err != nil {
		return err
	}

	// 检测 Agent 实例重启自愈 (Reboot Detection)
	isRebooted := false
	if agent.BootID != "" && handshake.BootID != "" && handshake.BootID != agent.BootID {
		isRebooted = true
	}

	var shouldReconcilePurgedLease bool
	if isRebooted {
		m.leaseMismatchCounters.Delete(agentID)
	} else if agent.LeaseType == models.AgentLeaseRecording && agent.LeaseRefID != nil {
		// 仅对 RECORDING 租约连续失配执行 /purge 孤儿会话自愈；严禁误伤已完成但主控仍在拉取结果的 REPLAY 租约。
		matched := handshake.ActiveLeaseType == models.AgentLeaseRecording && handshake.ActiveRefID == *agent.LeaseRefID
		shouldReconcilePurgedLease = m.recordRecordingLeaseMismatch(agentID, *agent.LeaseRefID, matched)
	} else {
		m.leaseMismatchCounters.Delete(agentID)
	}

	var reconciledPurgedLease bool
	err = m.db.Transaction(func(tx *gorm.DB) error {
		updates := map[string]interface{}{
			"status":            models.AgentStatusOnline,
			"last_heartbeat_at": &now,
			"boot_id":           handshake.BootID,
			"agent_version":     handshake.AgentVersion,
			"protocol_version":  handshake.ProtocolVersion,
			"kernel_version":    handshake.KernelVersion,
			"has_ebpf_cap":      handshake.HasEbpfCap,
			"cap_detail":        handshake.CapDetail,
		}
		if handshake.ContractEvent != nil {
			if b, mErr := json.Marshal(handshake.ContractEvent); mErr == nil {
				updates["event_channel_capability"] = datatypes.JSON(b)
			}
		}

		if isRebooted {
			// 重启导致内存状态丢失：终止可能存在的未决任务并清空租约
			if agent.LeaseType == models.AgentLeaseRecording && agent.LeaseRefID != nil {
				_ = tx.Model(&models.RecordingSession{}).Where("id = ? AND status = ?", *agent.LeaseRefID, models.SessionStatusRecording).
					Updates(map[string]interface{}{
						"status":      models.SessionStatusFailed,
						"stop_reason": "Agent 实例发生重启导致录制中断",
					}).Error
			} else if agent.LeaseType == models.AgentLeaseReplay && agent.LeaseRefID != nil {
				_ = tx.Model(&models.ReplayTask{}).Where("id = ? AND lifecycle_state NOT IN ('CANCELLED','FAILED','COMPLETED')", *agent.LeaseRefID).
					Updates(map[string]interface{}{
						"lifecycle_state": models.SessionStatusFailed,
						"error_message":   "Agent 实例发生重启导致重放中断",
					}).Error
			}

			updates["lease_type"] = models.AgentLeaseNone
			updates["lease_ref_id"] = nil
			updates["lease_holder_id"] = nil
			updates["lease_acquired_at"] = nil
			updates["lease_expires_at"] = nil

			// 重启自愈：清除历史对账退避，允许立即对账
			m.rearmBackoffs.Delete(agentID)
		} else if shouldReconcilePurgedLease && agent.LeaseRefID != nil {
			var freshAgent models.Agent
			if qErr := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&freshAgent, agentID).Error; qErr != nil {
				return qErr
			}
			if freshAgent.LeaseType == models.AgentLeaseRecording && freshAgent.LeaseRefID != nil && *freshAgent.LeaseRefID == *agent.LeaseRefID {
				_ = tx.Model(&models.RecordingSession{}).
					Where("id = ? AND status = ?", *freshAgent.LeaseRefID, models.SessionStatusRecording).
					Updates(map[string]interface{}{
						"status":      models.SessionStatusFailed,
						"stop_reason": "Agent 本地录制租约已丢失或被强制清理 (Purge)",
					}).Error
				updates["lease_type"] = models.AgentLeaseNone
				updates["lease_ref_id"] = nil
				updates["lease_holder_id"] = nil
				updates["lease_acquired_at"] = nil
				updates["lease_expires_at"] = nil
				reconciledPurgedLease = true
			}
		} else if agent.LeaseType != models.AgentLeaseNone {
			// 正常持锁且存活：滑窗续约
			exp := now.Add(DefaultLeaseTTL)
			updates["lease_expires_at"] = &exp
		}

		if handshake.ArmedDigest != "" {
			updates["armed_digest"] = handshake.ArmedDigest
		}

		return tx.Model(&models.Agent{}).Where("id = ?", agentID).Updates(updates).Error
	})
	if err != nil {
		return err
	}
	if reconciledPurgedLease {
		m.leaseMismatchCounters.Delete(agentID)
		log.Printf("[Hub] Agent %d 连续 %d 次心跳未持有预期录制租约 (session=%d)，已收敛为 FAILED 并释放租约",
			agentID, MaxRecordingLeaseMismatches, *agent.LeaseRefID)
		m.BroadcastEvent(AgentEvent{
			Type:      "LEASE_CHANGE",
			AgentID:   agentID,
			Timestamp: now.Unix(),
			Data:      map[string]interface{}{"lease_type": models.AgentLeaseNone, "reason": "PURGE_RECONCILED"},
		})
	}

	// 检查待命状态对账: 若 Agent 发生重启、存在待同步进程端口漂移，或其实际 ArmedDigest 与预期 ExpectedArmedDigest 不一致，触发 Single-Flight 自动对账
	if isRebooted || handshake.HasProcessDrift || (agent.ExpectedArmedDigest != "" && handshake.ArmedDigest != agent.ExpectedArmedDigest) {
		go func(aid uint64) {
			_, _ = m.AutoRearmAgent(context.Background(), aid)
		}(agentID)
	}

	return nil
}

// ProbeAllAgentsOnce 对全量注册 Agent 进行批量并发探活
func (m *Manager) ProbeAllAgentsOnce(ctx context.Context) error {
	var agents []models.Agent
	if err := m.db.Find(&agents).Error; err != nil {
		return err
	}

	var wg sync.WaitGroup
	for _, agt := range agents {
		wg.Add(1)
		go func(id uint64) {
			defer wg.Done()
			_ = m.ProbeAgentOnce(ctx, id)
		}(agt.ID)
	}
	wg.Wait()
	return nil
}

// StartHeartbeatLoop 启动后台心跳协程
func (m *Manager) StartHeartbeatLoop(ctx context.Context) {
	interval := 5 * time.Second
	if m.cfg != nil && m.cfg.AgentHub.HeartbeatIntervalSec > 0 {
		interval = time.Duration(m.cfg.AgentHub.HeartbeatIntervalSec) * time.Second
	}

	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				_ = m.ProbeAllAgentsOnce(ctx)
			}
		}
	}()
}

// InterruptVersionReplays 主控重启丢失任务快照，中断旧任务，不能按新池继续断言。
func InterruptVersionReplays(ctx context.Context, db *gorm.DB) error {
	return db.WithContext(ctx).Model(&models.ReplayTask{}).Where("version_id>0 AND lifecycle_state NOT IN ?", []string{"FAILED", "CANCELLED", "COMPLETED"}).Updates(map[string]any{"lifecycle_state": "FAILED", "result_status": models.ReplayResultError, "error_message": "主控重启，任务解码器已释放，请重新发起", "finished_at": time.Now()}).Error
}

// ServerRecoveryPipeline 服务启动恢复流水线：修复因主控崩溃留下的孤儿任务与租约
func (m *Manager) ServerRecoveryPipeline(ctx context.Context) error {
	if err := InterruptVersionReplays(ctx, m.db); err != nil {
		return err
	}
	// 查找所有持有活跃租约的 Agent
	var leasedAgents []models.Agent
	if err := m.db.Where("lease_type != ''").Find(&leasedAgents).Error; err != nil {
		return err
	}

	for _, agt := range leasedAgents {
		// 检查关联的 Session 或 Task 是否已结束或悬挂
		needPurge := false
		if agt.LeaseType == models.AgentLeaseRecording && agt.LeaseRefID != nil {
			var sess models.RecordingSession
			if err := m.db.First(&sess, *agt.LeaseRefID).Error; err != nil || sess.Status != models.SessionStatusRecording {
				needPurge = true
			}
		} else if agt.LeaseType == models.AgentLeaseReplay && agt.LeaseRefID != nil {
			var task models.ReplayTask
			if err := m.db.First(&task, *agt.LeaseRefID).Error; err != nil || task.LifecycleState != "RUNNING" {
				needPurge = true
			}
		} else {
			needPurge = true
		}

		if needPurge {
			_ = ForceUnlockAgentLease(ctx, m.db, agt.ID, 0, "主控启动异常恢复流水线清理孤儿租约")
		}
	}

	// 全量探活一次同步真实在线状态
	_ = m.ProbeAllAgentsOnce(ctx)
	_, _ = ReconcileStaleCIGateRuns(ctx, m.db)
	return nil
}

// ReconcileStaleCIGateRuns 将主控重启前遗留处于 RUNNING 状态的 CI 门禁流水对账收敛为 ERROR (ADR-32 M49)。
func ReconcileStaleCIGateRuns(ctx context.Context, db *gorm.DB) (int64, error) {
	if db == nil {
		return 0, nil
	}
	now := time.Now()
	res := db.WithContext(ctx).Model(&models.CIGateRun{}).
		Where("gate_status = ?", models.CIGateStatusRunning).
		Updates(map[string]interface{}{
			"gate_status":   models.CIGateStatusError,
			"error_message": "主控服务重启，原运行中门禁评估中断",
			"finished_at":   &now,
			"updated_at":    now,
		})
	return res.RowsAffected, res.Error
}

// SubscribeEvents 订阅 Agent 状态 SSE 事件
func (m *Manager) SubscribeEvents() (<-chan AgentEvent, func()) {
	m.subMutex.Lock()
	m.subCounter++
	id := m.subCounter
	ch := make(chan AgentEvent, 32)
	m.eventSubscribers.Store(id, ch)
	m.subMutex.Unlock()

	cancel := func() {
		m.eventSubscribers.Delete(id)
		close(ch)
	}
	return ch, cancel
}

// BroadcastEvent 广播事件给所有订阅者
func (m *Manager) BroadcastEvent(event AgentEvent) {
	m.eventSubscribers.Range(func(key, value interface{}) bool {
		if ch, ok := value.(chan AgentEvent); ok {
			select {
			case ch <- event:
			default:
			}
		}
		return true
	})
}

// AutoRearmAgent 对指定 Agent 触发 Single-Flight 预挂载待命对账 (ADR-09, AC-M10-02)
func (m *Manager) AutoRearmAgent(ctx context.Context, agentID uint64) (*agentproto.ArmStandbyResp, error) {
	// 退避检查
	now := time.Now()
	if val, ok := m.rearmBackoffs.Load(agentID); ok {
		state := val.(*rearmBackoffState)
		if now.Before(state.nextAllowed) {
			return nil, fmt.Errorf("Agent %d 处于对账失败退避中，将在 %v 后重试", agentID, state.nextAllowed.Sub(now))
		}
	}

	// Single-Flight 并发防重暴风锁
	res, err, _ := m.rearmGroup.Do(fmt.Sprintf("rearm:%d", agentID), func() (interface{}, error) {
		return m.executeArmStandby(ctx, agentID, true, nil)
	})

	if err != nil {
		return nil, err
	}
	return res.(*agentproto.ArmStandbyResp), nil
}

func (m *Manager) advanceRearmBackoff(agentID uint64) time.Duration {
	idx := 0
	if val, ok := m.rearmBackoffs.Load(agentID); ok {
		idx = val.(*rearmBackoffState).backoffIdx + 1
		if idx >= len(rearmBackoffIntervals) {
			idx = len(rearmBackoffIntervals) - 1
		}
	}
	backoffDur := rearmBackoffIntervals[idx]
	m.rearmBackoffs.Store(agentID, &rearmBackoffState{
		nextAllowed: time.Now().Add(backoffDur),
		backoffIdx:  idx,
	})
	return backoffDur
}

func (m *Manager) executeArmStandby(ctx context.Context, agentID uint64, allowPortDriftAdapt bool, adaptedNotes map[uint64]string) (*agentproto.ArmStandbyResp, error) {
	var agent models.Agent
	if err := m.db.Preload("Processes.ArchProcess").First(&agent, agentID).Error; err != nil {
		return nil, err
	}

	if agent.Status == models.AgentStatusOffline || agent.Endpoint == "" {
		return nil, fmt.Errorf("Agent %d 离线，跳过待命对账", agentID)
	}

	// 编译当前待命规格
	specs := make([]agentproto.ProcessMonitorSpec, 0, len(agent.Processes))
	transportsByProc := make(map[uint64][]string, len(agent.Processes))
	for _, p := range agent.Processes {
		var obsTransports []string
		if len(p.ObservedTransports) > 0 {
			_ = json.Unmarshal(p.ObservedTransports, &obsTransports)
		}
		transportsByProc[p.ID] = obsTransports

		if p.ProbeDesiredState == models.ProbeDesiredStateDisarmed {
			continue
		}
		var obsPIDs []uint32
		if len(p.ObservedPIDs) > 0 {
			_ = json.Unmarshal(p.ObservedPIDs, &obsPIDs)
		}
		downstreams, _ := topology.CompileProcessDownstreams(m.db, p.ID, nil, nil)
		p.FillFromArchProcess()
		specs = append(specs, agentproto.ProcessMonitorSpec{
			ProcessID:   p.ID,
			ListenIP:    p.EffectiveListenIP(),
			ListenPort:  uint16(p.EffectiveListenPort),
			CmdPattern:  p.EffectiveCmdPattern(),
			RootPath:    p.EffectiveRootPath(),
			CSGAddr:     strings.TrimSpace(p.CSGEndpoint),
			TargetPIDs:  obsPIDs,
			Transports:  obsTransports,
			Downstreams: downstreams,
		})
	}

	expectedDigest := agentproto.ComputeArmedDigest(specs)
	armReq := agentproto.ArmStandbyReq{
		Revision:  agent.MountsRevision,
		Processes: specs,
	}

	// 提前固化期望摘要到 Agent，保证即便本次网络/权限失败，后续心跳仍能感知意图并自动自愈
	_ = m.db.Model(&models.Agent{}).Where("id = ?", agentID).Update("expected_armed_digest", expectedDigest).Error

	reqBytes, _ := json.Marshal(armReq)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, agent.Endpoint+"/agent/v1/monitors/arm", bytes.NewReader(reqBytes))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if agent.ClaimCode != "" {
		httpReq.Header.Set(agentproto.HeaderClaimCode, agent.ClaimCode)
	}

	httpResp, doErr := m.httpClient.Do(httpReq)
	if doErr != nil || (httpResp != nil && httpResp.StatusCode != http.StatusOK) {
		// 对账失败：指数退避推进 (10s -> 30s -> 60s -> 300s)
		_ = m.advanceRearmBackoff(agentID)

		errMsg := "对账网络通信失败"
		isCapDenied := false
		var capMsg string

		if doErr != nil {
			errMsg = doErr.Error()
		} else if httpResp != nil {
			errMsg = fmt.Sprintf("HTTP 状态码 %d", httpResp.StatusCode)
			if httpResp.StatusCode == http.StatusServiceUnavailable {
				type armErrResp struct {
					Error       string                         `json:"error"`
					Diagnostics []agentproto.ProcessDiagStatus `json:"diagnostics"`
				}
				var errPayload armErrResp
				if decErr := json.NewDecoder(httpResp.Body).Decode(&errPayload); decErr == nil {
					if errPayload.Error != "" {
						errMsg = errPayload.Error
					}
					for _, d := range errPayload.Diagnostics {
						if d.Status == "CAP_DENIED" {
							isCapDenied = true
							if d.Message != "" {
								capMsg = d.Message
							}
							break
						}
					}
					if strings.Contains(errPayload.Error, "特权") || strings.Contains(errPayload.Error, "CAP_") {
						isCapDenied = true
					}
				}
			}
			_ = httpResp.Body.Close()
		}

		// 标记进程异常状态：若检测到特权缺失，精准标记为 CAP_DENIED，否则标记为 ERROR_FAILED
		failedStatus := models.ProbeStatusErrorFailed
		finalDiag := "自动对账待命失败: " + errMsg
		if isCapDenied {
			failedStatus = models.ProbeStatusCapDenied
			if capMsg != "" {
				finalDiag = capMsg
			} else {
				finalDiag = "缺少必要的 eBPF 内核特权 (CAP_BPF / CAP_NET_ADMIN)，请使用 sudo 启动 Agent"
			}
		}

		_ = m.db.Model(&models.Process{}).Where("agent_id = ? AND probe_desired_state != ?", agentID, models.ProbeDesiredStateDisarmed).
			Updates(map[string]interface{}{
				"probe_status": failedStatus,
				"diag_message": finalDiag,
			}).Error

		return nil, fmt.Errorf("Agent %d 自动对账失败: %s", agentID, errMsg)
	}

	defer httpResp.Body.Close()
	var armResp agentproto.ArmStandbyResp
	if err := json.NewDecoder(httpResp.Body).Decode(&armResp); err != nil {
		return nil, err
	}

	diagMap := make(map[uint64]agentproto.ProcessDiagStatus, len(armResp.Diagnostics))
	for _, d := range armResp.Diagnostics {
		diagMap[d.ProcessID] = d
	}

	// 处理 PORT_DRIFT：若未手工锁定 OverrideListenPort、为 DISCOVERY 纳管且唯一命中新端口且同环境无冲突，自动适配并二次下发
	type portEnvKey struct {
		csgEndpoint string
		port        int
	}
	type portAdaptPlan struct {
		proc    models.Process
		oldPort int
		newPort int
		newIP   string
		newPIDs []uint32
	}
	usedPortsByEnv := make(map[portEnvKey]uint64, len(agent.Processes))
	for _, p := range agent.Processes {
		if p.EffectiveListenPort > 0 {
			usedPortsByEnv[portEnvKey{csgEndpoint: strings.TrimSpace(p.CSGEndpoint), port: p.EffectiveListenPort}] = p.ID
		}
	}

	var adaptPlans []portAdaptPlan
	blockedReasons := make(map[uint64]string)
	for _, p := range agent.Processes {
		if p.ProbeDesiredState == models.ProbeDesiredStateDisarmed {
			continue
		}
		diag, ok := diagMap[p.ID]
		if !ok || diag.Status != "PORT_DRIFT" {
			continue
		}
		if !allowPortDriftAdapt {
			continue
		}
		if p.EnrollSource != models.EnrollSourceDiscovery {
			blockedReasons[p.ID] = "非自动发现纳管进程，未自动改写端口"
			continue
		}
		if p.OverrideListenPort != nil {
			blockedReasons[p.ID] = "已手工配置覆盖端口，未自动改写"
			continue
		}
		if diag.ObservedListenPort == 0 || len(diag.ObservedPorts) > 1 {
			blockedReasons[p.ID] = "检测到多个候选监听端口，未自动改写"
			continue
		}
		newPort := int(diag.ObservedListenPort)
		if newPort == p.EffectiveListenPort {
			continue
		}
		epKey := portEnvKey{csgEndpoint: strings.TrimSpace(p.CSGEndpoint), port: newPort}
		if holderID, occupied := usedPortsByEnv[epKey]; occupied && holderID != p.ID {
			blockedReasons[p.ID] = fmt.Sprintf("新端口 %d 已被同环境其他进程占用，未自动改写", newPort)
			continue
		}
		if p.EffectiveListenPort > 0 {
			oldKey := portEnvKey{csgEndpoint: strings.TrimSpace(p.CSGEndpoint), port: p.EffectiveListenPort}
			if usedPortsByEnv[oldKey] == p.ID {
				delete(usedPortsByEnv, oldKey)
			}
		}
		usedPortsByEnv[epKey] = p.ID
		adaptPlans = append(adaptPlans, portAdaptPlan{
			proc:    p,
			oldPort: p.EffectiveListenPort,
			newPort: newPort,
			newIP:   strings.TrimSpace(diag.ObservedListenIP),
			newPIDs: diag.ResolvedPIDs,
		})
	}

	if len(adaptPlans) > 0 {
		nowAdapt := time.Now()
		nextNotes := make(map[uint64]string, len(adaptPlans)+len(adaptedNotes))
		for k, v := range adaptedNotes {
			nextNotes[k] = v
		}
		if err := m.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			for _, plan := range adaptPlans {
				updates := map[string]interface{}{
					"effective_listen_port": plan.newPort,
					"last_observed_at":      &nowAdapt,
				}
				if len(plan.newPIDs) > 0 {
					if pidsBytes, mErr := json.Marshal(plan.newPIDs); mErr == nil {
						updates["observed_pids"] = datatypes.JSON(pidsBytes)
					}
				}
				if plan.newIP != "" && plan.newIP != "0.0.0.0" && plan.newIP != "::" {
					updates["listen_ip"] = plan.newIP
				}
				if err := tx.Model(&models.Process{}).Where("id = ?", plan.proc.ID).Updates(updates).Error; err != nil {
					return err
				}
				nextNotes[plan.proc.ID] = fmt.Sprintf("端口漂移已自动适配 (%d ➔ %d)", plan.oldPort, plan.newPort)
			}
			return tx.Model(&models.Agent{}).Where("id = ?", agentID).
				Update("mounts_revision", gorm.Expr("mounts_revision + 1")).Error
		}); err != nil {
			return nil, fmt.Errorf("Agent %d 自动适配漂移端口落库失败: %w", agentID, err)
		}

		for _, plan := range adaptPlans {
			commonAudit.Push(&models.SysAuditLog{
				CreatedAt:  nowAdapt,
				Service:    config.ServiceName,
				Module:     config.ModuleKey,
				Action:     "probe_port_drift_adapted",
				Level:      "P2",
				Summary:    fmt.Sprintf("探针端口漂移自动适配: Agent=%s(#%d), Process=#%d, %d -> %d (pids=%v)", agent.Name, agent.ID, plan.proc.ID, plan.oldPort, plan.newPort, plan.newPIDs),
				TargetType: "agent",
				TargetID:   fmt.Sprintf("%d", agent.ID),
				StatusCode: http.StatusOK,
			})
		}

		m.BroadcastEvent(AgentEvent{
			Type:      "STATUS_CHANGE",
			AgentID:   agentID,
			Timestamp: nowAdapt.Unix(),
			Data:      map[string]interface{}{"reason": "PORT_DRIFT_ADAPTED"},
		})
		return m.executeArmStandby(ctx, agentID, false, nextNotes)
	}

	// 摘要一致性校验：若 Agent 返回的 ArmedDigest 与期望不一致（如版本差异），进入退避防止心跳高频重发 arm
	if expectedDigest != "" && armResp.ArmedDigest != "" && armResp.ArmedDigest != expectedDigest {
		backoffDur := m.advanceRearmBackoff(agentID)
		log.Printf("[Hub] Agent %d ArmedDigest 失配 (expected=%s, actual=%s)，已进入指数退避 (%v) 防止心跳高频重试",
			agentID, expectedDigest, armResp.ArmedDigest, backoffDur)
	} else {
		// 成功：清除退避状态
		m.rearmBackoffs.Delete(agentID)
	}

	nowDiag := time.Now()
	_ = m.db.Transaction(func(tx *gorm.DB) error {
		// 更新 Agent 实际与期望摘要
		if err := tx.Model(&models.Agent{}).Where("id = ?", agentID).Updates(map[string]interface{}{
			"armed_digest":          armResp.ArmedDigest,
			"expected_armed_digest": expectedDigest,
		}).Error; err != nil {
			return err
		}

		// 逐一根据最新诊断结果推进各进程 ProbeStatus
		for _, p := range agent.Processes {
			if p.ProbeDesiredState == models.ProbeDesiredStateDisarmed {
				_ = tx.Model(&models.Process{}).Where("id = ?", p.ID).Updates(map[string]interface{}{
					"probe_status": models.ProbeStatusDisarmed,
					"diag_message": "",
				}).Error
				continue
			}

			diag, ok := diagMap[p.ID]
			if !ok {
				continue
			}

			needReconnect := diag.NeedReconnect
			diagMsg := diag.Message
			estConns := diag.EstablishedConns
			if agentproto.IsPureMeshTransports(transportsByProc[p.ID]) && needReconnect {
				needReconnect = false
				estConns = 0
				diagMsg = "dophi_mesh 共享内存环进程就绪（按需 uprobe 旁路采集，无需 TCP 重连）"
			}

			probeStatus := models.ProbeStatusArmed
			if diag.Status == "NOT_FOUND" || diag.Status == "PORT_DRIFT" {
				probeStatus = models.ProbeStatusWaitingProc
				if reason := blockedReasons[p.ID]; reason != "" && !strings.Contains(diagMsg, reason) {
					diagMsg = diagMsg + "（" + reason + "）"
				}
			} else if needReconnect {
				probeStatus = models.ProbeStatusNeedReconnect
			} else if diag.Status == "CAP_DENIED" {
				probeStatus = models.ProbeStatusCapDenied
			} else if diag.Status != "MONITORING" {
				probeStatus = models.ProbeStatusErrorFailed
			}

			if note := adaptedNotes[p.ID]; note != "" {
				if diagMsg == "" {
					diagMsg = note + "，探针就绪"
				} else {
					diagMsg = note + "；" + diagMsg
				}
			}

			procUpdates := map[string]interface{}{
				"probe_status":      probeStatus,
				"resolved_p_id":     diag.ResolvedPID,
				"established_conns": estConns,
				"need_reconnect":    needReconnect,
				"diag_message":      diagMsg,
				"last_diag_at":      &nowDiag,
			}
			if diag.ResolvedUID != nil {
				procUpdates["resolved_uid"] = *diag.ResolvedUID
			}
			_ = tx.Model(&models.Process{}).Where("id = ?", p.ID).Updates(procUpdates).Error
		}
		return nil
	})

	return &armResp, nil
}

// RearmAgentProbes 强制清除退避并立即对 Agent 触发一次探针预挂载对账 (自愈重试)
func (m *Manager) RearmAgentProbes(ctx context.Context, agentID uint64) (*agentproto.ArmStandbyResp, error) {
	m.rearmBackoffs.Delete(agentID)
	return m.AutoRearmAgent(ctx, agentID)
}

// GetAgentEventChannelStatus 查询指定 Agent 的事件通道就绪状态（含 PRIVATE 所有权校验）
func (m *Manager) GetAgentEventChannelStatus(ctx context.Context, agentID uint64, currentUserID uint, isAdmin bool) (map[string]any, error) {
	agent, err := m.GetAgent(ctx, agentID, currentUserID, isAdmin)
	if err != nil {
		return nil, err
	}

	var capMap map[string]any
	if len(agent.EventChannelCapability) > 0 {
		_ = json.Unmarshal(agent.EventChannelCapability, &capMap)
	}
	if capMap == nil {
		capMap = map[string]any{}
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, agent.Endpoint+"/agent/v1/event-channel/status", nil)
	if err != nil {
		return capMap, nil
	}
	if agent.ClaimCode != "" {
		httpReq.Header.Set(agentproto.HeaderClaimCode, agent.ClaimCode)
	}
	httpResp, err := m.httpClient.Do(httpReq)
	if err != nil {
		capMap["agent_reachable"] = false
		capMap["detail"] = err.Error()
		return capMap, nil
	}
	defer httpResp.Body.Close()

	if httpResp.StatusCode == http.StatusOK {
		var live map[string]any
		if decErr := json.NewDecoder(httpResp.Body).Decode(&live); decErr == nil && live != nil {
			live["agent_reachable"] = true
			if b, mErr := json.Marshal(live); mErr == nil {
				_ = m.db.WithContext(ctx).Model(&models.Agent{}).Where("id = ?", agent.ID).
					Update("event_channel_capability", datatypes.JSON(b)).Error
			}
			return live, nil
		}
	}
	return capMap, nil
}

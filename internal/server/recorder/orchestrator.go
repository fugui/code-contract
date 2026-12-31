package recorder

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	commonAudit "code-common/backend/audit"
	"code-contract/config"
	"code-contract/internal/server/decoder"
	"code-contract/internal/server/hub"
	"code-contract/internal/server/noise"
	"code-contract/internal/server/topology"
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"github.com/gorilla/websocket"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrForbiddenPrivateSession         = errors.New("403 Forbidden: 无权访问私有录制批次")
	ErrForbiddenPrivateAgent           = errors.New("403 Forbidden: 包含无权访问的私有 Agent")
	ErrTargetProcessesEmpty            = errors.New("400 Bad Request: 目标进程列表不能为空")
	ErrSessionAlreadyEnded             = errors.New("409 Conflict: 录制批次已处于终态")
	ErrSessionNotFound                 = errors.New("404 Not Found: 录制批次不存在")
	ErrSessionNotCompleted             = errors.New("400 Bad Request: 录制批次未完成，无法发布")
	ErrSessionInUse                    = errors.New("409 Conflict: 录制批次正在录制中或被重放任务引用")
	ErrInvalidObservationPromotedTopic = errors.New("422: 无效的不降采样观测主题")
)

// AgentSyncError 表示向 Agent 下发监控规格 (/agent/v1/monitors/sync) 失败，携带可选的结构化诊断明细。
type AgentSyncError struct {
	AgentID     uint64                         `json:"agent_id"`
	AgentName   string                         `json:"agent_name"`
	StatusCode  int                            `json:"status_code"`
	Message     string                         `json:"message"`
	Diagnostics []agentproto.ProcessDiagStatus `json:"diagnostics,omitempty"`
}

func (e *AgentSyncError) Error() string {
	if e == nil {
		return ""
	}
	if e.AgentName != "" {
		return fmt.Sprintf("Agent [%s] 下发监控失败 (HTTP %d): %s", e.AgentName, e.StatusCode, e.Message)
	}
	return fmt.Sprintf("Agent 下发监控失败 (HTTP %d): %s", e.StatusCode, e.Message)
}

// StartSessionReq 创建协同录制请求
type StartSessionReq struct {
	ProductID                         uint                `json:"-"`
	Name                              string              `json:"name" binding:"required"`
	Scope                             string              `json:"scope"`
	TargetProcessIDs                  []uint64            `json:"target_process_ids" binding:"required"`
	ExcludedEventBindingIDs           []uint64            `json:"excluded_event_binding_ids,omitempty"`
	IncludedEventTargetKeys           []string            `json:"included_event_target_keys"`
	IncludedEventBindingIDs           []uint64            `json:"included_event_binding_ids"`
	TargetPIDsByProcess               map[uint64][]uint32 `json:"target_pids_by_process,omitempty"`
	MaxDurationSec                    int                 `json:"max_duration_sec"`
	MaxFrames                         int                 `json:"max_frames"`
	MaxFrameBytes                     int                 `json:"max_frame_bytes"`
	NoiseFilterEnabled                *bool               `json:"noise_filter_enabled,omitempty"`
	NoiseExcludeRules                 []string            `json:"noise_exclude_rules,omitempty"`
	BlindObservation                  bool                `json:"blind_observation,omitempty"`
	ObservationPromotedTopics         []string            `json:"observation_promoted_topics,omitempty"`
	ObservationPromotedTopicsOverride bool                `json:"observation_promoted_topics_override,omitempty"`
	ObservationRateWindowSec          int                 `json:"observation_rate_window_sec,omitempty"`
	ObservationRateThreshold          uint32              `json:"observation_rate_threshold,omitempty"`
	ObservationSampleRate             uint32              `json:"observation_sample_rate,omitempty"`
	ObservationNoiseRules             []string            `json:"observation_noise_rules,omitempty"`
	Description                       string              `json:"description"`
}

// SessionListQuery 列表检索参数
type SessionListQuery struct {
	SessionID    *uint64  `form:"session_id" binding:"omitempty,gt=0"`
	ServiceName  string   `form:"service_name" binding:"max=512"`
	RuntimeNames []string `form:"-"`
	ProductID    uint     `form:"-"`
	Scope        string   `form:"scope"`
	Status       string   `form:"status"`
	ProcessID    uint64   `form:"process_id"`
	Search       string   `form:"search"`
	Page         int      `form:"page"`
	PageSize     int      `form:"page_size"`
}

// Orchestrator 多进程协同录制中枢编排器
type Orchestrator struct {
	db             *gorm.DB
	assembler      *ExchangeAssembler
	eventIngestor  *EventIngestor
	obsIngestor    *ObservationIngestor
	httpClient     *http.Client
	timers         sync.Map // sessionID (uint64) -> *time.Timer
	streamCancels  sync.Map // sessionID (uint64) -> context.CancelFunc
	streamDrains   sync.Map // sessionID (uint64) -> *sessionDrainTracker
	drainTimeout   time.Duration
	sessionProdIDs sync.Map // sessionID (uint64) -> cachedSessionMeta
	mu             sync.Mutex
}

var errSessionDrained = errors.New("agent stream session drained")

type sessionDrainTracker struct {
	mu        sync.Mutex
	connected int
	drained   int
	waiting   bool
	doneCh    chan struct{}
	closed    bool
}

func newSessionDrainTracker() *sessionDrainTracker {
	return &sessionDrainTracker{
		doneCh: make(chan struct{}),
	}
}

func (t *sessionDrainTracker) registerStream() (markDone func()) {
	t.mu.Lock()
	t.connected++
	t.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			t.mu.Lock()
			t.drained++
			if t.waiting && t.drained >= t.connected && !t.closed {
				t.closed = true
				close(t.doneCh)
			}
			t.mu.Unlock()
		})
	}
}

func (t *sessionDrainTracker) wait(ctx context.Context, timeout time.Duration) {
	t.mu.Lock()
	if t.connected == 0 || t.drained >= t.connected {
		t.mu.Unlock()
		return
	}
	t.waiting = true
	doneCh := t.doneCh
	t.mu.Unlock()

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-doneCh:
	case <-timer.C:
	case <-ctx.Done():
	}
}

func (o *Orchestrator) getOrCreateDrainTracker(sessionID uint64) *sessionDrainTracker {
	if val, ok := o.streamDrains.Load(sessionID); ok {
		return val.(*sessionDrainTracker)
	}
	tr := newSessionDrainTracker()
	actual, _ := o.streamDrains.LoadOrStore(sessionID, tr)
	return actual.(*sessionDrainTracker)
}

// NewOrchestrator 构造 Orchestrator
func NewOrchestrator(db *gorm.DB, assembler *ExchangeAssembler) *Orchestrator {
	client := &http.Client{
		Timeout: 5 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return &Orchestrator{
		db:            db,
		assembler:     assembler,
		eventIngestor: NewEventIngestor(db),
		obsIngestor:   NewObservationIngestor(db, defaultObsQueueCapacity),
		httpClient:    client,
		drainTimeout:  2 * time.Second,
	}
}

// Assembler 返回绑定的 ExchangeAssembler
func (o *Orchestrator) Assembler() *ExchangeAssembler {
	return o.assembler
}

// StartSession 发起多进程协同录制
func (o *Orchestrator) StartSession(
	ctx context.Context,
	req StartSessionReq,
	userID uint,
	isAdmin bool,
) (*models.RecordingSession, error) {
	if len(req.TargetProcessIDs) == 0 {
		return nil, ErrTargetProcessesEmpty
	}

	scope := strings.ToUpper(strings.TrimSpace(req.Scope))
	if scope != models.ScopeShared && scope != models.ScopePrivate {
		scope = models.ScopePrivate
	}

	// 1. 查询目标进程及其所属 Agent
	var procs []models.Process
	if err := o.db.WithContext(ctx).Preload("Agent").Preload("ArchProcess.Bindings").
		Where("id IN ?", req.TargetProcessIDs).Find(&procs).Error; err != nil {
		return nil, fmt.Errorf("查询目标进程失败: %w", err)
	}
	if len(procs) == 0 {
		return nil, errors.New("404 Not Found: 指定目标进程不存在")
	}

	// 2. 权限校验与收集 Agent（同时校验跨产品隔离）
	productID := req.ProductID
	agentMap := make(map[uint64]*models.Agent)
	for i := range procs {
		procs[i].FillFromArchProcess()
		if procs[i].Agent == nil {
			return nil, fmt.Errorf("400 Bad Request: 进程 %s 未关联有效 Agent", procs[i].Name)
		}
		if productID > 0 && procs[i].Agent.ProductID != productID {
			return nil, errors.New("403 Forbidden: 目标进程所属 Agent 不属于当前产品")
		}
		if productID == 0 && procs[i].Agent.ProductID > 0 {
			productID = procs[i].Agent.ProductID
		}
		if procs[i].Agent.Scope == models.ScopePrivate && (procs[i].Agent.OwnerID == nil || *procs[i].Agent.OwnerID != userID) && !isAdmin {
			return nil, ErrForbiddenPrivateAgent
		}
		if procs[i].Agent.Status != models.AgentStatusOnline {
			return nil, fmt.Errorf("400 Bad Request: 目标 Agent [%s] 处于离线状态", procs[i].Agent.Name)
		}
		agentMap[procs[i].AgentID] = procs[i].Agent
	}

	var agentIDs []uint64
	for agtID := range agentMap {
		agentIDs = append(agentIDs, agtID)
	}
	// 严格按升序加锁防死锁
	sort.Slice(agentIDs, func(i, j int) bool { return agentIDs[i] < agentIDs[j] })

	// 3. 初始生成会话记录 (状态 PENDING，固化 ProcessSnapshots)
	maxDur := req.MaxDurationSec
	if maxDur <= 0 {
		maxDur = 1800 // 默认 30 分钟
	}
	maxFrames := req.MaxFrames
	if maxFrames <= 0 {
		maxFrames = 100000
	}
	maxBytes := req.MaxFrameBytes
	if maxBytes <= 0 {
		maxBytes = 4194304 // 默认 4MB
	}

	noiseEnabled := true
	if req.NoiseFilterEnabled != nil {
		noiseEnabled = *req.NoiseFilterEnabled
	}
	effectiveNoiseRules := make([]string, 0)
	if noiseEnabled {
		if req.NoiseExcludeRules != nil {
			normalized := agentproto.NormalizeNoiseRules(req.NoiseExcludeRules)
			if err := agentproto.ValidateNoiseRules(normalized); err != nil {
				return nil, fmt.Errorf("400 Bad Request: %w", err)
			}
			effectiveNoiseRules = normalized
		} else {
			noiseCfg, cfgErr := noise.LoadEffectiveNoiseConfigForProduct(ctx, o.db, productID)
			if cfgErr != nil {
				return nil, fmt.Errorf("加载噪音服务规则失败: %w", cfgErr)
			}
			if noiseCfg != nil && len(noiseCfg.EffectiveRules) > 0 {
				effectiveNoiseRules = noiseCfg.EffectiveRules
			}
		}
	}
	noiseRulesBytes, _ := json.Marshal(effectiveNoiseRules)
	if len(effectiveNoiseRules) == 0 {
		noiseRulesBytes = []byte("[]")
	}

	snapshots := make([]models.ProcessSnapshotItem, 0, len(procs))
	for _, p := range procs {
		var modIDs []uint64
		if p.ArchProcess != nil {
			for _, b := range p.ArchProcess.Bindings {
				modIDs = append(modIDs, uint64(b.ModuleElementID))
			}
		}
		snapshots = append(snapshots, models.ProcessSnapshotItem{
			ProcessID:     p.ID,
			ArchProcessID: p.ArchProcessID,
			Code:          p.Code,
			Name:          p.Name,
			ModuleIDs:     modIDs,
			ListenPort:    p.EffectiveListenPort,
		})
	}
	snapshotBytes, _ := json.Marshal(snapshots)

	epSnapshots, _ := topology.CompileProcessEndpointSnapshots(ctx, o.db, agentIDs, req.TargetProcessIDs)
	epSnapshotBytes, _ := json.Marshal(epSnapshots)
	csgSnapshotBytes := o.collectInitialCSGSnapshots(ctx, agentIDs, userID, isAdmin)

	now := time.Now()
	leasedBytes, _ := json.Marshal(agentIDs)
	targetProcBytes, _ := json.Marshal(req.TargetProcessIDs)
	sessionNo := fmt.Sprintf("REC_%s_%d", time.Now().Format("20060102150405"), time.Now().UnixNano()%1000)

	// 解析会话级「不降采样」观测主题列表 (ADR-46 D2.1)
	var promotedMerged []string
	if req.BlindObservation {
		validated, valErr := NormalizeAndValidatePromotedTopics(req.ObservationPromotedTopics)
		if valErr != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidObservationPromotedTopic, valErr)
		}
		if req.ObservationPromotedTopicsOverride {
			promotedMerged = validated
		} else {
			promotedMerged = mergeUniqueTopics(LoadProductPromotedTopics(ctx, o.db, productID), validated)
		}
	}
	promotedBytes, _ := json.Marshal(promotedMerged)
	if len(promotedMerged) == 0 {
		promotedBytes = []byte("[]")
	}

	session := &models.RecordingSession{
		ProductID:                 productID,
		SessionNo:                 sessionNo,
		Name:                      req.Name,
		Scope:                     scope,
		OwnerID:                   userID,
		Status:                    models.SessionStatusPending,
		LeasedAgentIDs:            datatypes.JSON(leasedBytes),
		TargetProcessIDs:          datatypes.JSON(targetProcBytes),
		ProcessSnapshots:          datatypes.JSON(snapshotBytes),
		EndpointSnapshots:         datatypes.JSON(epSnapshotBytes),
		CSGSnapshots:              datatypes.JSON(csgSnapshotBytes),
		ProcessDiagnostics:        datatypes.JSON([]byte("[]")),
		MaxDurationSec:            maxDur,
		MaxFrames:                 maxFrames,
		MaxFrameBytes:             maxBytes,
		NoiseFilterEnabled:        noiseEnabled,
		NoiseExcludeRules:         datatypes.JSON(noiseRulesBytes),
		BlindObservationEnabled:   req.BlindObservation,
		ObservationPromotedTopics: datatypes.JSON(promotedBytes),
		CreatedBy:                 userID,
		CreatedAt:                 now,
		UpdatedAt:                 now,
		Description:               req.Description,
	}

	if err := o.db.WithContext(ctx).Create(session).Error; err != nil {
		return nil, fmt.Errorf("创建录制会话失败: %w", err)
	}

	// 4. 原子升序获取涉及全部 Agent 的排他录制租约
	leaseTTL := time.Duration(maxDur+300) * time.Second
	if err := hub.AcquireAgentLeases(ctx, o.db, agentIDs, models.AgentLeaseRecording, session.ID, userID, leaseTTL); err != nil {
		// 加锁失败置状态为 FAILED
		o.db.WithContext(ctx).Model(session).Updates(map[string]interface{}{
			"status":      models.SessionStatusFailed,
			"stop_reason": err.Error(),
		})
		return nil, err
	}

	pins, err := decoder.PinRecording(o.db.WithContext(ctx), session, agentIDs)
	if err != nil {
		_ = hub.ReleaseAgentLeases(context.Background(), o.db, agentIDs, models.AgentLeaseRecording, session.ID)
		o.db.Model(session).Updates(map[string]any{"status": models.SessionStatusFailed, "stop_reason": err.Error()})
		return nil, err
	}

	// 5. 并发向所有相关 Agent 下发 /agent/v1/monitors/sync
	var allDiags []agentproto.ProcessDiagStatus
	var syncedAgents []*models.Agent
	for agtID, agt := range agentMap {
		var specs []agentproto.ProcessMonitorSpec
		var agtProcs []models.Process
		for _, p := range procs {
			if p.AgentID == agtID {
				agtProcs = append(agtProcs, p)
				downstreams, _ := topology.CompileProcessDownstreams(o.db, p.ID, req.TargetProcessIDs, nil)
				p.FillFromArchProcess()
				targetPIDs := req.TargetPIDsByProcess[p.ID]
				if len(targetPIDs) == 0 && len(p.ObservedPIDs) > 0 {
					_ = json.Unmarshal(p.ObservedPIDs, &targetPIDs)
				}
				var obsTransports []string
				if len(p.ObservedTransports) > 0 {
					_ = json.Unmarshal(p.ObservedTransports, &obsTransports)
				}
				specs = append(specs, agentproto.ProcessMonitorSpec{
					ProcessID:   p.ID,
					ListenPort:  uint16(p.EffectiveListenPort),
					CmdPattern:  p.CmdPattern,
					RootPath:    p.EffectiveRootPath(),
					TargetPIDs:  targetPIDs,
					Transports:  obsTransports,
					Downstreams: downstreams,
				})
			}
		}

		var agentVerID uint
		if snap, err := session.AgentContract(agtID); err == nil && snap.VersionID > 0 {
			agentVerID = snap.VersionID
		} else if agt.BoundVersionID != nil {
			agentVerID = *agt.BoundVersionID
		}
		targets, eventDiags := o.resolveSessionEventTargets(ctx, agt, agentVerID, agtProcs, req.ExcludedEventBindingIDs)
		if req.IncludedEventTargetKeys != nil {
			targets, eventDiags = restrictEventTargets(agentVerID, targets, eventDiags, req.IncludedEventTargetKeys)
		}
		if req.IncludedEventBindingIDs != nil {
			targets, eventDiags = restrictEventSelection(targets, eventDiags, req.IncludedEventBindingIDs)
		}
		allDiags = append(allDiags, eventDiags...)

		obsTargets, obsDiags := buildObservationTargets(agt, agtProcs, req.BlindObservation)
		allDiags = append(allDiags, obsDiags...)

		syncReq := agentproto.SyncMonitorReq{
			SessionID:                 session.ID,
			Processes:                 specs,
			ExcludeRules:              effectiveNoiseRules,
			EventTargets:              targets,
			BlindObservation:          req.BlindObservation && len(obsTargets) > 0,
			ObservationTargets:        obsTargets,
			ObservationPromotedTopics: promotedMerged,
			ObservationRateWindowSec:  req.ObservationRateWindowSec,
			ObservationRateThreshold:  req.ObservationRateThreshold,
			ObservationSampleRate:     req.ObservationSampleRate,
			ObservationNoiseRules:     req.ObservationNoiseRules,
		}
		// 下发前二次核验 DB 租约仍归属当前会话且未过期（防 PENDING 窗口过期/强解后覆盖新会话探针）
		if leaseErr := hub.VerifyAgentLeases(ctx, o.db, agentIDs, models.AgentLeaseRecording, session.ID); leaseErr != nil {
			for _, prevAgt := range syncedAgents {
				_, _ = o.callAgentStop(context.Background(), prevAgt, session.ID)
			}
			_ = o.db.WithContext(ctx).Model(&models.RecordingSession{}).
				Where("id = ? AND status = ?", session.ID, models.SessionStatusPending).
				Updates(map[string]interface{}{
					"status":      models.SessionStatusFailed,
					"stop_reason": leaseErr.Error(),
				}).Error
			_ = hub.ReleaseAgentLeases(context.Background(), o.db, agentIDs, models.AgentLeaseRecording, session.ID)
			log.Printf("[Orchestrator] 警告: 录制会话 %d 下发前租约已失效或被接管，已中止启动并回滚", session.ID)
			return nil, leaseErr
		}
		diags, syncErr := o.callAgentSync(ctx, agt, syncReq)
		if syncErr != nil {
			if len(diags) > 0 {
				allDiags = append(allDiags, diags...)
			} else {
				allDiags = append(allDiags, agentproto.ProcessDiagStatus{
					ProcessID: 0,
					Status:    "ERROR",
					Message:   syncErr.Error(),
				})
			}
			for _, prevAgt := range syncedAgents {
				_, _ = o.callAgentStop(context.Background(), prevAgt, session.ID)
			}
			diagBytes, _ := json.Marshal(allDiags)
			_ = o.db.WithContext(ctx).Model(session).Updates(map[string]interface{}{
				"status":              models.SessionStatusFailed,
				"stop_reason":         syncErr.Error(),
				"process_diagnostics": datatypes.JSON(diagBytes),
			}).Error
			_ = hub.ReleaseAgentLeases(context.Background(), o.db, agentIDs, models.AgentLeaseRecording, session.ID)
			log.Printf("[Orchestrator] 错误: 向 Agent [%s] 下发监控失败，已中止启动并回滚租约: %v", agt.Name, syncErr)
			return nil, syncErr
		}
		syncedAgents = append(syncedAgents, agt)
		allDiags = append(allDiags, diags...)
	}

	diagBytes, _ := json.Marshal(allDiags)
	startedAt := time.Now()
	session.Status = models.SessionStatusRecording
	session.StartedAt = &startedAt
	session.ProcessDiagnostics = datatypes.JSON(diagBytes)

	if err := o.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if leaseErr := hub.VerifyAgentLeasesTx(tx, agentIDs, models.AgentLeaseRecording, session.ID, startedAt); leaseErr != nil {
			return leaseErr
		}
		res := tx.Model(&models.RecordingSession{}).
			Where("id = ? AND status = ?", session.ID, models.SessionStatusPending).
			Updates(map[string]interface{}{
				"status":              models.SessionStatusRecording,
				"started_at":          session.StartedAt,
				"process_diagnostics": session.ProcessDiagnostics,
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return hub.ErrAgentLeaseLost
		}
		return nil
	}); err != nil {
		for _, prevAgt := range syncedAgents {
			_, _ = o.callAgentStop(context.Background(), prevAgt, session.ID)
		}
		_ = o.db.WithContext(ctx).Model(&models.RecordingSession{}).
			Where("id = ? AND status = ?", session.ID, models.SessionStatusPending).
			Updates(map[string]interface{}{
				"status":      models.SessionStatusFailed,
				"stop_reason": err.Error(),
			}).Error
		_ = hub.ReleaseAgentLeases(context.Background(), o.db, agentIDs, models.AgentLeaseRecording, session.ID)
		if errors.Is(err, hub.ErrAgentLeaseLost) {
			return nil, err
		}
		return nil, fmt.Errorf("更新录制会话状态失败: %w", err)
	}

	agents := make([]models.Agent, 0, len(agentIDs))
	for _, id := range agentIDs {
		agents = append(agents, *agentMap[id])
	}
	o.attachStreams(context.Background(), session, agents, pins, 0)

	// 7. 审计记录
	commonAudit.Push(&models.SysAuditLog{
		CreatedAt:  time.Now(),
		Service:    config.ServiceName,
		Module:     config.ModuleKey,
		Action:     "start_session",
		Level:      "P2",
		Summary:    fmt.Sprintf("启动录制会话: name=%s, scope=%s, agents=%v", session.Name, session.Scope, agentIDs),
		TargetType: "recording_session",
		TargetID:   fmt.Sprintf("%d", session.ID),
		UserID:     userID,
		Username:   fmt.Sprintf("user_%d", userID),
		StatusCode: 200,
	})

	return session, nil
}

// SyncAgentMonitors 向指定 Agent 下发 /agent/v1/monitors/sync（供 quick-record Saga 等复用）
func (o *Orchestrator) SyncAgentMonitors(ctx context.Context, agt *models.Agent, req agentproto.SyncMonitorReq) ([]agentproto.ProcessDiagStatus, error) {
	var ids []uint64
	for _, spec := range req.Processes {
		ids = append(ids, spec.ProcessID)
	}
	var procs []models.Process
	var session models.RecordingSession
	if err := o.db.WithContext(ctx).Preload("ArchProcess").Where("id IN ? AND agent_id=?", ids, agt.ID).Find(&procs).Error; err != nil {
		return nil, err
	}
	for i := range procs {
		procs[i].FillFromArchProcess()
	}
	if err := o.db.WithContext(ctx).Where("id=? AND product_id=?", req.SessionID, agt.ProductID).First(&session).Error; err != nil {
		return nil, err
	}
	snap, err := session.AgentContract(agt.ID)
	if err != nil {
		return nil, err
	}
	targets, warnings := o.resolveSessionEventTargets(ctx, agt, snap.VersionID, procs, nil)
	req.EventTargets = targets

	blindEnabled := req.BlindObservation || session.BlindObservationEnabled
	if blindEnabled {
		obsTargets, obsDiags := buildObservationTargets(agt, procs, true)
		warnings = append(warnings, obsDiags...)
		req.BlindObservation = len(obsTargets) > 0
		req.ObservationTargets = obsTargets
		if len(req.ObservationPromotedTopics) == 0 && len(session.ObservationPromotedTopics) > 0 {
			var saved []string
			if unmarshalErr := json.Unmarshal(session.ObservationPromotedTopics, &saved); unmarshalErr == nil {
				req.ObservationPromotedTopics = saved
			}
		}
		if len(req.ObservationPromotedTopics) == 0 {
			req.ObservationPromotedTopics = mergeUniqueTopics(LoadProductPromotedTopics(ctx, o.db, agt.ProductID))
		} else {
			req.ObservationPromotedTopics = mergeUniqueTopics(req.ObservationPromotedTopics)
		}
	} else {
		req.BlindObservation = false
		req.ObservationTargets = nil
	}

	diags, err := o.callAgentSync(ctx, agt, req)
	return append(diags, warnings...), err
}

// AttachRecordingSession 为外部已启动的录制会话挂载 WebSocket 采集流、帧数上限与自动停录定时器
func (o *Orchestrator) AttachRecordingSession(ctx context.Context, session *models.RecordingSession, agt *models.Agent, pins decoder.RecordingDecoders) {
	if session != nil && agt != nil {
		o.attachStreams(context.Background(), session, []models.Agent{*agt}, pins, 0)
	}
}

// StopSession 停止协同录制并释放租约
func (o *Orchestrator) StopSession(
	ctx context.Context,
	sessionID uint64,
	userID uint,
	isAdmin bool,
	reason string,
	productID ...uint,
) (*models.RecordingSession, error) {
	var session models.RecordingSession
	q := o.db.WithContext(ctx).Where("id = ?", sessionID)
	if len(productID) > 0 && productID[0] > 0 {
		q = q.Where("product_id = ?", productID[0])
	}
	if err := q.First(&session).Error; err != nil {
		return nil, ErrSessionNotFound
	}

	if session.Scope == models.ScopePrivate && session.OwnerID != userID && !isAdmin && userID != 0 {
		return nil, ErrForbiddenPrivateSession
	}

	if session.Status == models.SessionStatusCompleted ||
		session.Status == models.SessionStatusCompletedByLimit ||
		session.Status == models.SessionStatusFailed {
		return nil, ErrSessionAlreadyEnded
	}

	// 先取消自动停录定时器；保持 WebSocket 采集流开启以接收 Agent /stop 排空的尾部帧与 EventSessionDrained
	if tVal, ok := o.timers.LoadAndDelete(sessionID); ok {
		tVal.(*time.Timer).Stop()
	}

	// 1. 解析参与 Agent 列表
	var agentIDs []uint64
	_ = json.Unmarshal(session.LeasedAgentIDs, &agentIDs)

	var agents []models.Agent
	if len(agentIDs) > 0 {
		_ = o.db.WithContext(ctx).Where("id IN ?", agentIDs).Find(&agents).Error
	}

	// 2. 向所有相关 Agent 发送 /stop（触发内核/驱动排空并投递 EventSessionDrained）
	var totalFilteredNoiseFrames int64
	var totalAgentDroppedFrames int64
	type noiseAggKey struct {
		direction string
		service   string
		operation string
		reqType   string
	}
	noiseAgg := make(map[noiseAggKey]int64)
	var agentObsEntries []agentproto.ObservationSuppressionEntry
	var agentObsTotals []agentproto.ObservationStatsTotals
	for _, agt := range agents {
		if stopResp, stopErr := o.callAgentStop(ctx, &agt, session.ID); stopErr == nil && stopResp != nil {
			totalFilteredNoiseFrames += stopResp.FilteredNoiseFrames
			totalAgentDroppedFrames += stopResp.DroppedFrames
			for _, entry := range stopResp.FilteredNoiseSummary {
				k := noiseAggKey{
					direction: entry.Direction,
					service:   entry.ServiceName,
					operation: entry.Operation,
					reqType:   entry.ReqType,
				}
				noiseAgg[k] += entry.Count
			}
			for _, obsEntry := range stopResp.ObservationSuppressionSummary {
				obsEntry.AgentID = agt.ID
				agentObsEntries = append(agentObsEntries, obsEntry)
			}
			if stopResp.ObservationStatsSummary != nil {
				agentObsTotals = append(agentObsTotals, *stopResp.ObservationStatsSummary)
			}
		}
	}
	mergedNoiseSummary := make([]agentproto.FilteredNoiseEntry, 0, len(noiseAgg))
	for k, cnt := range noiseAgg {
		mergedNoiseSummary = append(mergedNoiseSummary, agentproto.FilteredNoiseEntry{
			Direction:   k.direction,
			ServiceName: k.service,
			Operation:   k.operation,
			ReqType:     k.reqType,
			Count:       cnt,
		})
	}
	sort.Slice(mergedNoiseSummary, func(i, j int) bool {
		if mergedNoiseSummary[i].Count != mergedNoiseSummary[j].Count {
			return mergedNoiseSummary[i].Count > mergedNoiseSummary[j].Count
		}
		if mergedNoiseSummary[i].Direction != mergedNoiseSummary[j].Direction {
			return mergedNoiseSummary[i].Direction < mergedNoiseSummary[j].Direction
		}
		if mergedNoiseSummary[i].ServiceName != mergedNoiseSummary[j].ServiceName {
			return mergedNoiseSummary[i].ServiceName < mergedNoiseSummary[j].ServiceName
		}
		return mergedNoiseSummary[i].Operation < mergedNoiseSummary[j].Operation
	})
	if len(mergedNoiseSummary) > 256 {
		mergedNoiseSummary = mergedNoiseSummary[:256]
	}
	filteredNoiseSummaryBytes, _ := json.Marshal(mergedNoiseSummary)
	if len(mergedNoiseSummary) == 0 {
		filteredNoiseSummaryBytes = []byte("[]")
	}

	// 2.5 等待所有已连接的 Agent WebSocket 流收到 EventSessionDrained（兜底超时 2s）
	if trackerVal, ok := o.streamDrains.LoadAndDelete(sessionID); ok {
		timeout := o.drainTimeout
		if timeout <= 0 {
			timeout = 2 * time.Second
		}
		trackerVal.(*sessionDrainTracker).wait(ctx, timeout)
	}

	// 2.6 关闭采集流协程上下文
	defer o.sessionProdIDs.Delete(sessionID)
	if cancelVal, ok := o.streamCancels.LoadAndDelete(sessionID); ok {
		if cancelFn, ok := cancelVal.(context.CancelFunc); ok {
			cancelFn()
		}
	}

	// 3. 刷空 ExchangeAssembler 挂起帧与异步观测批量入库队列
	if o.assembler != nil {
		defer o.assembler.releaseRecording(sessionID)
		o.assembler.RemoveSessionLimit(sessionID)
		o.assembler.drainRecording(sessionID)
	}
	var serverObsStats map[obsServerStatKey]obsServerStat
	if o.obsIngestor != nil {
		flushCtx, flushCancel := context.WithTimeout(ctx, 5*time.Second)
		serverObsStats = o.obsIngestor.FlushSession(flushCtx, sessionID)
		flushCancel()
	}
	mergedObsEntries, mergedObsTotals := MergeObservationSuppressionStats(agentObsEntries, agentObsTotals, serverObsStats)
	obsSuppressionBytes, _ := json.Marshal(mergedObsEntries)
	if len(mergedObsEntries) == 0 {
		obsSuppressionBytes = []byte("[]")
	}
	obsStatsBytes, _ := json.Marshal(mergedObsTotals)

	// 4. 原子释放全部 Agent 排他租约
	if len(agentIDs) > 0 {
		_ = hub.ReleaseAgentLeases(ctx, o.db, agentIDs, models.AgentLeaseRecording, session.ID)
	}

	// 触发离线批量对账引擎结算报文物理进程/逻辑模块归因与解码 (OfflineBatchAttributionWithDecoder)
	var decReg *decoder.Registry
	if o.assembler != nil {
		decReg = o.assembler.Decoder()
	}
	_ = topology.OfflineBatchAttributionWithDecoder(ctx, o.db, session.ID, decReg)

	// 5. 统计总帧数与丢包
	var capturedCount int64
	o.db.WithContext(ctx).Model(&models.RpcRecord{}).Where("session_id = ?", session.ID).Count(&capturedCount)

	finalStatus := models.SessionStatusCompleted
	if reason == "COMPLETED_BY_LIMIT" {
		finalStatus = models.SessionStatusCompletedByLimit
	}
	stoppedAt := time.Now()

	updates := map[string]interface{}{
		"status":                          finalStatus,
		"stopped_at":                      &stoppedAt,
		"stop_reason":                     reason,
		"captured_frames":                 capturedCount,
		"filtered_noise_frames":           totalFilteredNoiseFrames,
		"filtered_noise_summary":          datatypes.JSON(filteredNoiseSummaryBytes),
		"observation_suppression_summary": datatypes.JSON(obsSuppressionBytes),
		"observation_stats_summary":       datatypes.JSON(obsStatsBytes),
	}
	if totalAgentDroppedFrames > session.DroppedFrames {
		updates["dropped_frames"] = totalAgentDroppedFrames
		session.DroppedFrames = totalAgentDroppedFrames
	}

	if err := o.db.WithContext(ctx).Model(&session).Updates(updates).Error; err != nil {
		return nil, fmt.Errorf("更新停录终态失败: %w", err)
	}
	session.Status = finalStatus
	session.StoppedAt = &stoppedAt
	session.StopReason = reason
	session.CapturedFrames = capturedCount
	session.FilteredNoiseFrames = totalFilteredNoiseFrames
	session.FilteredNoiseSummary = datatypes.JSON(filteredNoiseSummaryBytes)
	session.ObservationSuppressionSummary = datatypes.JSON(obsSuppressionBytes)
	session.ObservationStatsSummary = datatypes.JSON(obsStatsBytes)

	// 用户操作由 API 统一记录双方身份和结果。系统自动停录在此留痕。
	if userID == 0 {
		commonAudit.Push(&models.SysAuditLog{
			CreatedAt:  time.Now(),
			Service:    config.ServiceName,
			Module:     config.ModuleKey,
			Action:     "stop_session",
			Level:      "P2",
			Summary:    fmt.Sprintf("停录会话完成: status=%s, reason=%s, frames=%d", finalStatus, reason, capturedCount),
			TargetType: "recording_session",
			TargetID:   fmt.Sprintf("%d", session.ID),
			UserID:     userID,
			Username:   fmt.Sprintf("user_%d", userID),
			StatusCode: 200,
		})
	}

	o.populateCapturedEventCounts(ctx, []*models.RecordingSession{&session})
	return &session, nil
}

// markProcessDiagnosticsRemoved updates monitoring/observation diagnostics for a hot-removed process
// while strictly preserving EVENT_MOUNTED receipts for earlier contract event verification.
func markProcessDiagnosticsRemoved(raw datatypes.JSON, processID uint64) datatypes.JSON {
	if len(raw) == 0 {
		return raw
	}
	var diags []agentproto.ProcessDiagStatus
	if err := json.Unmarshal(raw, &diags); err != nil {
		return raw
	}
	changed := false
	for i := range diags {
		d := &diags[i]
		if d.ProcessID != processID {
			continue
		}
		switch d.Status {
		case "OBS_MOUNTED":
			d.Status = "OBS_REMOVED"
			d.Message = "已从录制会话热移除，盲录观测探针已卸载"
			changed = true
		case "MONITORING":
			d.Status = "REMOVED"
			d.NeedReconnect = false
			d.Message = "已从录制会话热移除"
			changed = true
		}
	}
	if !changed {
		return raw
	}
	b, err := json.Marshal(diags)
	if err != nil {
		return raw
	}
	return datatypes.JSON(b)
}

// RemoveProcessFromSession 录制中热移除某进程监控
func (o *Orchestrator) RemoveProcessFromSession(
	ctx context.Context,
	sessionID, processID uint64,
	userID uint,
	isAdmin bool,
	productID ...uint,
) (*models.RecordingSession, error) {
	var session models.RecordingSession
	q := o.db.WithContext(ctx).Where("id = ?", sessionID)
	if len(productID) > 0 && productID[0] > 0 {
		q = q.Where("product_id = ?", productID[0])
	}
	if err := q.First(&session).Error; err != nil {
		return nil, ErrSessionNotFound
	}
	if session.Scope == models.ScopePrivate && session.OwnerID != userID && !isAdmin {
		return nil, ErrForbiddenPrivateSession
	}

	if session.Status != models.SessionStatusRecording {
		return nil, ErrSessionAlreadyEnded
	}
	var ids []uint64
	if err := json.Unmarshal(session.TargetProcessIDs, &ids); err != nil {
		return nil, err
	}
	i := slices.Index(ids, processID)
	if i < 0 {
		return nil, errors.New("404 进程不属于本次录制")
	}
	var proc models.Process
	if err := o.db.WithContext(ctx).Preload("Agent").First(&proc, processID).Error; err != nil || proc.Agent == nil || proc.Agent.ProductID != session.ProductID {
		return nil, errors.New("404 录制进程不存在")
	}
	a := proc.Agent
	if a.Scope == models.ScopePrivate && (a.OwnerID == nil || *a.OwnerID != userID) && !isAdmin {
		return nil, ErrForbiddenPrivateSession
	}
	if a.LeaseType != models.AgentLeaseRecording || a.LeaseRefID == nil || *a.LeaseRefID != session.ID {
		return nil, errors.New("409 录制租约已变化，请刷新")
	}
	if len(ids) == 1 {
		return o.StopSession(ctx, sessionID, userID, isAdmin, "USER_STOP", session.ProductID)
	}
	url := fmt.Sprintf("%s/agent/v1/monitors/%d/processes/%d", strings.TrimRight(a.Endpoint, "/"), sessionID, processID)
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, url, nil)
	if err != nil {
		return nil, err
	}
	if a.ClaimCode != "" {
		req.Header.Set(agentproto.HeaderClaimCode, a.ClaimCode)
	}
	resp, err := o.httpClient.Do(req)
	if err != nil {
		return nil, errors.New("无法联系录制 Agent，请检查连通性")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New("409 Agent 未确认移除，请刷新录制状态")
	}
	// 在数据库当前数组上原子删除并同步更新 process_diagnostics，避免并发移除误恢复或残留 OBS_MOUNTED。
	err = o.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var cur models.RecordingSession
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND status = ?", session.ID, models.SessionStatusRecording).
			First(&cur).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrSessionAlreadyEnded
			}
			return err
		}
		updatedDiags := markProcessDiagnosticsRemoved(cur.ProcessDiagnostics, processID)
		res := tx.Model(&cur).Where("status = ?", models.SessionStatusRecording).Updates(map[string]interface{}{
			"target_process_ids":  gorm.Expr("COALESCE((SELECT jsonb_agg(v) FROM jsonb_array_elements(target_process_ids) v WHERE v <> to_jsonb(?::bigint)), '[]'::jsonb)", processID),
			"process_diagnostics": updatedDiags,
		})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrSessionAlreadyEnded
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	// 使会话进程授权缓存失效，防止已移除进程继续接收观测帧 (ADR-46 D1)
	o.sessionProdIDs.Delete(sessionID)
	if err := o.db.WithContext(ctx).First(&session, sessionID).Error; err != nil {
		return nil, err
	}
	if string(session.TargetProcessIDs) == "[]" {
		return o.StopSession(ctx, sessionID, userID, isAdmin, "USER_STOP", session.ProductID)
	}
	return &session, nil
}

// PublishSession 将本人私有录制批次发布为团队公共素材
func (o *Orchestrator) PublishSession(
	ctx context.Context,
	sessionID uint64,
	userID uint,
	isAdmin bool,
	productID ...uint,
) (*models.RecordingSession, error) {
	var session models.RecordingSession
	q := o.db.WithContext(ctx).Where("id = ?", sessionID)
	if len(productID) > 0 && productID[0] > 0 {
		q = q.Where("product_id = ?", productID[0])
	}
	if err := q.First(&session).Error; err != nil {
		return nil, ErrSessionNotFound
	}
	if session.Scope == models.ScopePrivate && session.OwnerID != userID && !isAdmin {
		return nil, ErrForbiddenPrivateSession
	}
	if session.Status != models.SessionStatusCompleted && session.Status != models.SessionStatusCompletedByLimit {
		return nil, ErrSessionNotCompleted
	}

	session.Scope = models.ScopeShared
	if err := o.db.WithContext(ctx).Model(&session).Update("scope", models.ScopeShared).Error; err != nil {
		return nil, fmt.Errorf("发布素材失败: %w", err)
	}

	commonAudit.Push(&models.SysAuditLog{
		CreatedAt:  time.Now(),
		Service:    config.ServiceName,
		Module:     config.ModuleKey,
		Action:     "publish_session",
		Level:      "P2",
		Summary:    fmt.Sprintf("将录制素材 [%s] 发布为团队公共共享素材", session.Name),
		TargetType: "recording_session",
		TargetID:   fmt.Sprintf("%d", session.ID),
		UserID:     userID,
		Username:   fmt.Sprintf("user_%d", userID),
		StatusCode: 200,
	})

	return &session, nil
}

// DeleteSession 删除录制批次
func (o *Orchestrator) DeleteSession(
	ctx context.Context,
	sessionID uint64,
	userID uint,
	isAdmin bool,
	productID ...uint,
) error {
	var session models.RecordingSession
	q := o.db.WithContext(ctx).Where("id = ?", sessionID)
	if len(productID) > 0 && productID[0] > 0 {
		q = q.Where("product_id = ?", productID[0])
	}
	if err := q.First(&session).Error; err != nil {
		return ErrSessionNotFound
	}
	if session.Scope == models.ScopePrivate && session.OwnerID != userID && !isAdmin {
		return ErrForbiddenPrivateSession
	}
	if session.Scope == models.ScopeShared && !isAdmin {
		return errors.New("403 Forbidden: 仅管理员可删除团队公共素材")
	}
	if session.Status == models.SessionStatusRecording || session.Status == models.SessionStatusPending {
		return ErrSessionInUse
	}

	// 检查是否有重放任务引用
	var replayCount int64
	o.db.WithContext(ctx).Model(&models.ReplayTask{}).Where("session_id = ?", sessionID).Count(&replayCount)
	if replayCount > 0 {
		return errors.New("409 Conflict: 存在依赖该素材的重放任务，无法删除")
	}

	// 删除关联RPC 记录、契约事件、盲录观测记录与会话 (ADR-46 O-1 级联删除)
	_ = o.db.WithContext(ctx).Where("session_id = ?", sessionID).Delete(&models.RpcRecord{}).Error
	_ = o.db.WithContext(ctx).Where("session_id = ?", sessionID).Delete(&models.ContractEventRecord{}).Error
	if o.db.Migrator().HasTable(&models.PubsubObservationRecord{}) {
		_, _ = (&models.PubsubObservationPartitionManager{}).DeleteBySessionID(o.db.WithContext(ctx), sessionID)
	}
	if err := o.db.WithContext(ctx).Delete(&session).Error; err != nil {
		return fmt.Errorf("删除录制会话失败: %w", err)
	}

	commonAudit.Push(&models.SysAuditLog{
		CreatedAt:  time.Now(),
		Service:    config.ServiceName,
		Module:     config.ModuleKey,
		Action:     "delete_session",
		Level:      "P2",
		Summary:    fmt.Sprintf("删除录制素材: session_id=%d, name=%s", sessionID, session.Name),
		TargetType: "recording_session",
		TargetID:   fmt.Sprintf("%d", sessionID),
		UserID:     userID,
		Username:   fmt.Sprintf("user_%d", userID),
		StatusCode: 200,
	})
	return nil
}

// GetSession 获取单条会话
func (o *Orchestrator) GetSession(
	ctx context.Context,
	sessionID uint64,
	userID uint,
	isAdmin bool,
	productID ...uint,
) (*models.RecordingSession, error) {
	var session models.RecordingSession
	q := o.db.WithContext(ctx).Where("id = ?", sessionID)
	if len(productID) > 0 && productID[0] > 0 {
		q = q.Where("product_id = ?", productID[0])
	}
	if err := q.First(&session).Error; err != nil {
		return nil, ErrSessionNotFound
	}
	if session.Scope == models.ScopePrivate && session.OwnerID != userID && !isAdmin {
		return nil, ErrForbiddenPrivateSession
	}
	o.hydrateLiveCapturedFrames(ctx, []*models.RecordingSession{&session})
	o.populateCapturedEventCounts(ctx, []*models.RecordingSession{&session})
	return &session, nil
}

// ListSessions 分页查询会话
func (o *Orchestrator) ListSessions(
	ctx context.Context,
	query SessionListQuery,
	userID uint,
	isAdmin bool,
) ([]models.RecordingSession, int64, error) {
	db := o.db.WithContext(ctx).Model(&models.RecordingSession{})
	if query.ProductID > 0 {
		db = db.Where("product_id = ?", query.ProductID)
	}

	// 权限过滤：非管理员只能查 SHARED 或本人 PRIVATE
	if !isAdmin {
		db = db.Where("scope = ? OR (scope = ? AND owner_id = ?)", models.ScopeShared, models.ScopePrivate, userID)
	}

	if query.SessionID != nil {
		db = db.Where("id = ?", *query.SessionID)
	}
	if len(query.RuntimeNames) > 0 {
		// 按批次关联，不展开报文，也不改变可见性、计数与分页。
		sessions := models.RecordingSession{}.TableName()
		records := o.db.WithContext(ctx).Model(&models.RpcRecord{}).Select("1").
			Where("session_id = "+sessions+".id AND product_id = "+sessions+".product_id").
			Where("service_name IN ?", query.RuntimeNames)
		db = db.Where("EXISTS (?)", records)
	}
	if query.Scope != "" {
		db = db.Where("scope = ?", query.Scope)
	}
	if query.Status != "" {
		db = db.Where("status = ?", query.Status)
	}
	if query.Search != "" {
		like := "%" + query.Search + "%"
		db = db.Where("name LIKE ? OR session_no LIKE ?", like, like)
	}
	if query.ProcessID > 0 {
		db = db.Where("target_process_ids::jsonb @> ?", fmt.Sprintf("[%d]", query.ProcessID))
	}

	var total int64
	if err := db.Count(&total).Error; err != nil {
		return nil, 0, err
	}

	page := query.Page
	if page <= 0 {
		page = 1
	}
	pageSize := query.PageSize
	if pageSize <= 0 {
		pageSize = 25
	}

	items := make([]models.RecordingSession, 0)
	if err := db.Order("id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&items).Error; err != nil {
		return nil, 0, err
	}
	ptrs := make([]*models.RecordingSession, len(items))
	for i := range items {
		ptrs[i] = &items[i]
	}
	o.hydrateLiveCapturedFrames(ctx, ptrs)
	o.populateCapturedEventCounts(ctx, ptrs)
	return items, total, nil
}

func (o *Orchestrator) hydrateLiveCapturedFrames(ctx context.Context, sessions []*models.RecordingSession) {
	if o.db == nil || len(sessions) == 0 {
		return
	}
	var recordingIDs []uint64
	for _, s := range sessions {
		if s != nil && s.Status == models.SessionStatusRecording {
			recordingIDs = append(recordingIDs, s.ID)
		}
	}
	if len(recordingIDs) == 0 {
		return
	}

	type sessionCountRow struct {
		SessionID uint64 `gorm:"column:session_id"`
		Cnt       int64  `gorm:"column:cnt"`
	}
	var rows []sessionCountRow
	if err := o.db.WithContext(ctx).
		Model(&models.RpcRecord{}).
		Select("session_id, COUNT(*) AS cnt").
		Where("session_id IN ?", recordingIDs).
		Group("session_id").
		Scan(&rows).Error; err != nil {
		log.Printf("[Orchestrator] 实时统计活跃录制会话帧数失败: %v", err)
		return
	}

	cntMap := make(map[uint64]int64, len(rows))
	for _, r := range rows {
		cntMap[r.SessionID] = r.Cnt
	}
	for _, s := range sessions {
		if s != nil && s.Status == models.SessionStatusRecording {
			if liveCnt := cntMap[s.ID]; liveCnt > s.CapturedFrames {
				s.CapturedFrames = liveCnt
			}
		}
	}
}

func (o *Orchestrator) populateCapturedEventCounts(ctx context.Context, sessions []*models.RecordingSession) {
	if o.db == nil || len(sessions) == 0 {
		return
	}
	if !o.db.Migrator().HasTable(&models.ContractEventRecord{}) {
		return
	}
	sessionIDs := make([]uint64, 0, len(sessions))
	for _, s := range sessions {
		if s != nil && s.ID > 0 {
			sessionIDs = append(sessionIDs, s.ID)
		}
	}
	if len(sessionIDs) == 0 {
		return
	}
	type eventCountRow struct {
		SessionID uint64 `gorm:"column:session_id"`
		Cnt       int64  `gorm:"column:cnt"`
	}
	var rows []eventCountRow
	if err := o.db.WithContext(ctx).
		Model(&models.ContractEventRecord{}).
		Select("session_id, COUNT(*) AS cnt").
		Where("session_id IN ?", sessionIDs).
		Group("session_id").
		Scan(&rows).Error; err != nil {
		return
	}
	cntMap := make(map[uint64]int64, len(rows))
	for _, r := range rows {
		cntMap[r.SessionID] = r.Cnt
	}
	for _, s := range sessions {
		if s != nil {
			s.CapturedEventCount = cntMap[s.ID]
		}
	}
	if o.db.Migrator().HasTable(&models.PubsubObservationRecord{}) {
		var obsRows []eventCountRow
		if err := o.db.WithContext(ctx).
			Model(&models.PubsubObservationRecord{}).
			Select("session_id, COUNT(*) AS cnt").
			Where("session_id IN ?", sessionIDs).
			Group("session_id").
			Scan(&obsRows).Error; err == nil {
			obsCntMap := make(map[uint64]int64, len(obsRows))
			for _, r := range obsRows {
				obsCntMap[r.SessionID] = r.Cnt
			}
			for _, s := range sessions {
				if s != nil {
					s.ObservedEventCount = obsCntMap[s.ID]
				}
			}
		}
	}
}

func (o *Orchestrator) callAgentSync(ctx context.Context, agt *models.Agent, req agentproto.SyncMonitorReq) ([]agentproto.ProcessDiagStatus, error) {
	body, _ := json.Marshal(req)
	url := fmt.Sprintf("%s/agent/v1/monitors/sync", agt.Endpoint)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPut, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if agt.ClaimCode != "" {
		httpReq.Header.Set(agentproto.HeaderClaimCode, agt.ClaimCode)
	}

	resp, err := o.httpClient.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		rawBody, _ := io.ReadAll(io.LimitReader(resp.Body, 16*1024))
		var errPayload struct {
			Error       string                         `json:"error"`
			Diagnostics []agentproto.ProcessDiagStatus `json:"diagnostics"`
		}
		msg := strings.TrimSpace(string(rawBody))
		var diags []agentproto.ProcessDiagStatus
		if json.Unmarshal(rawBody, &errPayload) == nil && (errPayload.Error != "" || len(errPayload.Diagnostics) > 0) {
			if errPayload.Error != "" {
				msg = errPayload.Error
			}
			diags = errPayload.Diagnostics
		}
		if msg == "" {
			msg = fmt.Sprintf("status %d", resp.StatusCode)
		}
		return diags, &AgentSyncError{
			AgentID:     agt.ID,
			AgentName:   agt.Name,
			StatusCode:  resp.StatusCode,
			Message:     msg,
			Diagnostics: diags,
		}
	}

	var result struct {
		Diagnostics []agentproto.ProcessDiagStatus `json:"diagnostics"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, err
	}
	return result.Diagnostics, nil
}

func (o *Orchestrator) callAgentStop(ctx context.Context, agt *models.Agent, sessionID uint64) (*agentproto.StopMonitorResp, error) {
	url := fmt.Sprintf("%s/agent/v1/monitors/%d/stop", agt.Endpoint, sessionID)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, nil)
	if err != nil {
		return nil, err
	}
	if agt.ClaimCode != "" {
		httpReq.Header.Set(agentproto.HeaderClaimCode, agt.ClaimCode)
	}
	resp, err := o.httpClient.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var stopResp agentproto.StopMonitorResp
	if resp.StatusCode == http.StatusOK {
		_ = json.NewDecoder(resp.Body).Decode(&stopResp)
	}
	return &stopResp, nil
}

func (o *Orchestrator) startAgentStream(ctx context.Context, sessionID uint64, agt *models.Agent) {
	endpoint := agt.Endpoint
	wsURL := strings.TrimRight(endpoint, "/") + "/agent/v1/stream"
	if strings.HasPrefix(wsURL, "http://") {
		wsURL = "ws://" + strings.TrimPrefix(wsURL, "http://")
	} else if strings.HasPrefix(wsURL, "https://") {
		wsURL = "wss://" + strings.TrimPrefix(wsURL, "https://")
	}

	header := make(http.Header)
	if agt.ClaimCode != "" {
		header.Set(agentproto.HeaderClaimCode, agt.ClaimCode)
	}

	dialer := websocket.Dialer{
		HandshakeTimeout: 5 * time.Second,
	}

	for {
		select {
		case <-ctx.Done():
			return
		default:
		}

		conn, _, err := dialer.DialContext(ctx, wsURL, header)
		if err != nil {
			log.Printf("[Orchestrator] 连接 Agent [%s] stream 失败: %v, 将在 1 秒后重试", agt.Name, err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(1 * time.Second):
				continue
			}
		}

		err = o.readAgentStream(ctx, sessionID, agt.ID, conn)
		_ = conn.Close()
		if errors.Is(err, errSessionDrained) || ctx.Err() != nil {
			return
		}
		time.Sleep(500 * time.Millisecond)
	}
}

func (o *Orchestrator) readAgentStream(ctx context.Context, sessionID uint64, agentID uint64, conn *websocket.Conn) error {
	markDone := o.getOrCreateDrainTracker(sessionID).registerStream()
	defer markDone()

	pingCtx, pingCancel := context.WithCancel(ctx)
	defer pingCancel()

	// 定时向 Agent 发送 ping 帧保持活跃
	go func() {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-pingCtx.Done():
				return
			case <-ticker.C:
				if err := conn.WriteMessage(websocket.PingMessage, nil); err != nil {
					return
				}
			}
		}
	}()

	go func() {
		<-pingCtx.Done()
		_ = conn.Close()
	}()

	for {
		msgType, data, err := conn.ReadMessage()
		if err != nil {
			return err
		}
		if msgType != websocket.BinaryMessage {
			continue
		}

		header, payload, err := agentproto.UnmarshalEnvelope(data)
		if err != nil {
			log.Printf("[Orchestrator] 解析 Agent 信封帧失败: %v", err)
			continue
		}

		if header.SessionOrTaskID != 0 && header.SessionOrTaskID != sessionID {
			continue
		}

		switch header.EventType {
		case agentproto.EventCaptureFrame:
			if o.assembler != nil {
				o.assembler.Feed(agentID, header, payload)
			}
		case agentproto.EventConnClosed:
			if o.assembler != nil {
				o.assembler.FeedConnClosed(agentID, header)
			}
		case agentproto.EventConnPeerInfo:
			if o.assembler != nil {
				o.assembler.FeedPeerInfo(agentID, header, payload)
			}
		case agentproto.EventSessionDrained:
			log.Printf("[Orchestrator] Agent 会话排空信号: session=%d", sessionID)
			markDone()
			return errSessionDrained
		case agentproto.EventCSGObservation:
			o.handleCSGObservationPayload(sessionID, payload)
		case agentproto.EventContractEvent:
			if header.SessionOrTaskID == sessionID && header.ProcessID > 0 {
				o.handleContractEventPayload(ctx, sessionID, agentID, header, payload)
			}
		case agentproto.EventPubsubObservation:
			if header.SessionOrTaskID == sessionID && header.ProcessID > 0 {
				o.handlePubsubObservationPayload(ctx, sessionID, agentID, header, payload)
			}
		}
	}
}

type cachedSessionMeta struct {
	receipts                []agentproto.ProcessDiagStatus
	productID               uint
	snapshots               map[uint64]models.ContractSnapshot
	procArchByID            map[uint64]uint64
	leasedAgentIDs          map[uint64]bool
	targetProcIDs           map[uint64]bool
	blindObservationEnabled bool
}

func (o *Orchestrator) loadCachedSessionMeta(ctx context.Context, sessionID uint64) cachedSessionMeta {
	if val, ok := o.sessionProdIDs.Load(sessionID); ok {
		return val.(cachedSessionMeta)
	}
	var meta cachedSessionMeta
	var sess models.RecordingSession
	if err := o.db.WithContext(ctx).Select(
		"product_id",
		"contract_snapshots",
		"process_diagnostics",
		"process_snapshots",
		"target_process_ids",
		"leased_agent_ids",
		"blind_observation_enabled",
	).Where("id = ?", sessionID).First(&sess).Error; err == nil {
		meta.productID = sess.ProductID
		meta.blindObservationEnabled = sess.BlindObservationEnabled
		_ = json.Unmarshal(sess.ProcessDiagnostics, &meta.receipts)
		if len(sess.ContractSnapshots) > 0 {
			_ = json.Unmarshal(sess.ContractSnapshots, &meta.snapshots)
		}
		if len(sess.ProcessSnapshots) > 0 {
			var pSnaps []models.ProcessSnapshotItem
			if json.Unmarshal(sess.ProcessSnapshots, &pSnaps) == nil {
				meta.procArchByID = make(map[uint64]uint64, len(pSnaps))
				for _, ps := range pSnaps {
					meta.procArchByID[ps.ProcessID] = ps.ArchProcessID
				}
			}
		}
		if len(sess.TargetProcessIDs) > 0 {
			var tIDs []uint64
			if json.Unmarshal(sess.TargetProcessIDs, &tIDs) == nil {
				meta.targetProcIDs = make(map[uint64]bool, len(tIDs))
				for _, tid := range tIDs {
					meta.targetProcIDs[tid] = true
				}
			}
		}
		if len(sess.LeasedAgentIDs) > 0 {
			var aIDs []uint64
			if json.Unmarshal(sess.LeasedAgentIDs, &aIDs) == nil && len(aIDs) > 0 {
				meta.leasedAgentIDs = make(map[uint64]bool, len(aIDs))
				for _, aid := range aIDs {
					meta.leasedAgentIDs[aid] = true
				}
			}
		}
		o.sessionProdIDs.Store(sessionID, meta)
	}
	return meta
}

func (o *Orchestrator) handleContractEventPayload(ctx context.Context, sessionID, agentID uint64, header agentproto.EnvelopeHeader, payload []byte) {
	if o == nil || o.eventIngestor == nil || o.db == nil {
		return
	}
	meta := o.loadCachedSessionMeta(ctx, sessionID)
	snap, ok := meta.snapshots[agentID]
	if !ok || snap.VersionID == 0 {
		return
	}
	versionID := snap.VersionID
	if err := o.eventIngestor.IngestPayload(ctx, meta.productID, versionID, sessionID, agentID, header, payload, meta.receipts); err != nil {
		log.Printf("[Orchestrator] 契约事件入库失败 (session=%d): %v", sessionID, err)
	}
}

func (o *Orchestrator) handlePubsubObservationPayload(ctx context.Context, sessionID, agentID uint64, header agentproto.EnvelopeHeader, payload []byte) {
	if o == nil || o.obsIngestor == nil || o.db == nil {
		return
	}
	meta := o.loadCachedSessionMeta(ctx, sessionID)
	// 严格遵循 ADR-46 D1 授权判定矩阵：盲录未开启、非明选进程（含 auto_publisher_heal 或已移除进程）或 Agent 不属于本会话一律丢弃
	if !meta.blindObservationEnabled || !meta.targetProcIDs[header.ProcessID] {
		return
	}
	if len(meta.leasedAgentIDs) > 0 && !meta.leasedAgentIDs[agentID] {
		return
	}
	var versionID uint
	if snap, ok := meta.snapshots[agentID]; ok {
		versionID = snap.VersionID
	}
	archID := meta.procArchByID[header.ProcessID]
	if err := o.obsIngestor.EnqueuePayload(meta.productID, versionID, sessionID, agentID, header, payload, archID); err != nil {
		log.Printf("[Orchestrator] 盲录观测事件入队失败 (session=%d): %v", sessionID, err)
	}
}

func mergeUniqueTopics(lists ...[]string) []string {
	seen := map[string]bool{}
	var out []string
	for _, list := range lists {
		for _, item := range list {
			t := strings.TrimSpace(item)
			if t == "" || len(t) > models.MaxPubsubTopicLen || strings.ContainsRune(t, 0) || strings.ContainsAny(t, "*?") || seen[t] {
				continue
			}
			seen[t] = true
			out = append(out, t)
		}
	}
	return out
}

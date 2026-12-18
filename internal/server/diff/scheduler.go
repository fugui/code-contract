package diff

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	commonAudit "code-common/backend/audit"
	"code-contract/config"
	"code-contract/internal/server/callgraph"
	"code-contract/internal/server/decoder"
	"code-contract/internal/server/hub"
	"code-contract/internal/server/topology"
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

var (
	ErrTaskNotFound    = errors.New("404 Not Found: 重放任务不存在")
	ErrTaskAlreadyDone = errors.New("409 Conflict: 重放任务已结束")
	ErrRecordNotReplay = errors.New("400 Bad Request: 选定记录包含不可重放或已被截断的报文")
	ErrAgentOffline    = errors.New("503 Service Unavailable: 目标 Agent 处于离线状态")
	ErrEnvBusy         = errors.New("503 Service Unavailable: GATED_ENV_BUSY: 测试环境排他租约等待超时")
)

const (
	defaultReplayItemTimeoutMs = 30000
	maxReplayTaskPollBudget    = 30 * time.Minute
)

// calcReplayTaskTimeoutBudget 计算重放任务的整任务超时预算（按单请求超时 * 请求数线性放大并封顶 30m）
func calcReplayTaskTimeoutBudget(perItemTimeoutMs int, totalRequests int) time.Duration {
	if perItemTimeoutMs <= 0 {
		perItemTimeoutMs = defaultReplayItemTimeoutMs
	}
	if totalRequests <= 0 {
		totalRequests = 1
	}
	budget := time.Duration(perItemTimeoutMs) * time.Millisecond * time.Duration(totalRequests)
	if budget <= 0 || budget > maxReplayTaskPollBudget {
		return maxReplayTaskPollBudget
	}
	return budget
}

// calcReplayPollTimeout 计算控制面轮询整批重放结果的超时上限
func calcReplayPollTimeout(perItemTimeoutMs int, totalRequests int) time.Duration {
	return calcReplayTaskTimeoutBudget(perItemTimeoutMs, totalRequests) + 10*time.Second
}

// calcReplayLeaseTTL 计算重放任务锁定的 Agent 排他租约 TTL
func calcReplayLeaseTTL(perItemTimeoutMs int, totalRequests int) time.Duration {
	return calcReplayTaskTimeoutBudget(perItemTimeoutMs, totalRequests) + 120*time.Second
}

// calcReplayStaleThreshold 计算启动对账判定 ARMED/INJECTING 滞留任务的超时阈值
func calcReplayStaleThreshold(perItemTimeoutMs int, totalRequests int) time.Duration {
	return calcReplayTaskTimeoutBudget(perItemTimeoutMs, totalRequests) + 60*time.Second
}

// CreateReplayTaskReq 创建并下发重放任务请求
type CreateReplayTaskReq struct {
	StatefulException
	VersionID                     uint                            `json:"version_id,omitempty"`
	ProductID                     uint                            `json:"-"`
	Name                          string                          `json:"name" binding:"required"`
	SessionID                     uint64                          `json:"session_id" binding:"required"`
	SourceProcessID               uint64                          `json:"source_process_id" binding:"required"`
	TargetProcessID               uint64                          `json:"target_process_id" binding:"required"`
	SelectedRecordIDs             []uint64                        `json:"selected_record_ids" binding:"required"`
	ExtraIgnorePaths              []string                        `json:"extra_ignore_paths"`
	TimeoutMs                     int                             `json:"timeout_ms"`
	TriggerSource                 string                          `json:"trigger_source"`
	CSGStrategy                   string                          `json:"csg_strategy"`
	CSGAddr                       string                          `json:"csg_addr"`
	ExplicitDialAddr              string                          `json:"explicit_dial_addr"`
	StrictDialTarget              *bool                           `json:"strict_dial_target"`
	EventInjectionPlans           []agentproto.EventInjectionPlan `json:"event_injection_plans,omitempty"`
	AuthorizeSharedEventInjection bool                            `json:"authorize_shared_event_injection,omitempty"`
	GrantTargetType               string                          `json:"grant_target_type,omitempty"`
	GrantTargetID                 string                          `json:"grant_target_id,omitempty"`
	ExpectedTenantUID             *uint32                         `json:"expected_tenant_uid,omitempty"`
}

// GoldenSuiteExecOptions 配置黄金契约套件执行与运行时拨号目标选项 (ADR-37)
type GoldenSuiteExecOptions struct {
	StatefulException
	CIGate                        bool
	VersionID                     uint `json:"version_id,omitempty"`
	CSGStrategy                   string
	CSGAddr                       string
	ExplicitDialAddr              string
	StrictDialTarget              *bool
	ProductID                     uint
	AuthorizeSharedEventInjection bool
}

// ReplayTaskListQuery 任务列表筛选
type ReplayTaskListQuery struct {
	ProductID           uint   `form:"-"`
	SessionID           uint64 `form:"session_id"`
	GoldenSuiteID       uint64 `form:"golden_suite_id"`
	TriggerSource       string `form:"trigger_source"`
	ArchProcessID       uint64 `form:"arch_process_id"`
	TargetProcessID     uint64 `form:"target_process_id"`
	AgentID             uint64 `form:"agent_id"`
	ResolvedCSGEndpoint string `form:"resolved_csg_endpoint"`
	ResolveSource       string `form:"resolve_source"`
	LifecycleState      string `form:"lifecycle_state"`
	ResultStatus        string `form:"result_status"`
	Search              string `form:"search"`
	Page                int    `form:"page"`
	PageSize            int    `form:"page_size"`
}

func canReadReplayTask(ownerID uint, triggerSource string, userID uint, isAdmin bool) bool {
	return isAdmin || ownerID == userID || strings.EqualFold(strings.TrimSpace(triggerSource), models.TriggerSourceCIGate)
}

func normalizeReplayTriggerSource(raw string) (string, error) {
	v := strings.ToUpper(strings.TrimSpace(raw))
	if v == "" {
		return "", nil
	}
	switch v {
	case models.TriggerSourceManual,
		models.TriggerSourceSingleDebug,
		models.TriggerSourceGoldenSuite,
		models.TriggerSourceCIGate:
		return v, nil
	default:
		return "", fmt.Errorf("400 Bad Request: 无效的 trigger_source 参数 %q", raw)
	}
}

// ReplayItemListQuery 单任务请求明细筛选
type ReplayItemListQuery struct {
	RecordID     uint64 `form:"record_id"`
	ResultStatus string `form:"result_status"`
	ServiceName  string `form:"service_name"`
	Operation    string `form:"operation"`
	Search       string `form:"search"`
	Page         int    `form:"page"`
	PageSize     int    `form:"page_size"`
}

// ReplayScheduler 跨 Agent 同构离线重放调度与双层回归断言中枢
type ReplayScheduler struct {
	targetAgent  uint64
	boundVersion uint
	db           *gorm.DB
	dec          *decoder.Registry
	httpClient   *http.Client
}

// NewReplayScheduler 构造调度器
func NewReplayScheduler(db *gorm.DB, dec *decoder.Registry) *ReplayScheduler {
	return &ReplayScheduler{
		db:  db,
		dec: dec,
		httpClient: &http.Client{
			Timeout: 10 * time.Second,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

// CreateAndExecuteTask 创建重放任务、校验同构性、获取排他租约并下发 Agent 执行
func (s *ReplayScheduler) CreateAndExecuteTask(
	ctx context.Context,
	req CreateReplayTaskReq,
	userID uint,
	isAdmin bool,
) (*models.ReplayTask, error) {
	if len(req.SelectedRecordIDs) == 0 {
		return nil, errors.New("400 Bad Request: selected_record_ids 不能为空")
	}
	strategy, sErr := parseCSGStrategyOrErr(req.CSGStrategy)
	if sErr != nil {
		return nil, sErr
	}

	// 1. 加载 Session 并校验 Anti-IDOR 与产品边界
	var session models.RecordingSession
	sessQ := s.db.WithContext(ctx).Where("id = ?", req.SessionID)
	if req.ProductID > 0 {
		sessQ = sessQ.Where("product_id = ?", req.ProductID)
	}
	if err := sessQ.First(&session).Error; err != nil {
		return nil, errors.New("404 Not Found: 录制会话不存在")
	}
	if session.Scope == models.ScopePrivate && session.OwnerID != userID && !isAdmin {
		return nil, ErrForbiddenPrivateSession
	}

	// 2. 加载目标进程与目标 Agent
	var targetProc models.Process
	if err := s.db.WithContext(ctx).Preload("Agent").Preload("ArchProcess").Where("id = ?", req.TargetProcessID).First(&targetProc).Error; err != nil {
		return nil, errors.New("404 Not Found: 目标进程不存在")
	}
	if targetProc.Agent == nil {
		return nil, errors.New("400 Bad Request: 目标进程未关联 Agent")
	}
	if targetProc.Agent.Scope == models.ScopePrivate && (targetProc.Agent.OwnerID == nil || *targetProc.Agent.OwnerID != userID) && !isAdmin {
		return nil, ErrForbiddenPrivateAgent
	}
	taskPID := req.ProductID
	if taskPID == 0 {
		taskPID = session.ProductID
	}
	if targetProc.Agent.ProductID != session.ProductID || (taskPID > 0 && targetProc.Agent.ProductID != taskPID) {
		return nil, errors.New("403 Forbidden: 录制会话与目标 Agent 不属于同一产品")
	}

	// 3. 加载源进程（优先从 session.ProcessSnapshots 获取，解耦源进程被卸载后依然可重放）
	var sourceProc models.Process
	_ = s.db.WithContext(ctx).Preload("ArchProcess").Where("id = ?", req.SourceProcessID).First(&sourceProc).Error

	var sourceSnap *models.ProcessSnapshotItem
	if len(session.ProcessSnapshots) > 0 {
		var snapshots []models.ProcessSnapshotItem
		if err := json.Unmarshal(session.ProcessSnapshots, &snapshots); err == nil {
			for i := range snapshots {
				if snapshots[i].ProcessID == req.SourceProcessID {
					sourceSnap = &snapshots[i]
					break
				}
			}
		}
	}
	if sourceSnap == nil && sourceProc.ID > 0 {
		sourceProc.FillFromArchProcess()
		sourceSnap = &models.ProcessSnapshotItem{
			ProcessID:     sourceProc.ID,
			ArchProcessID: sourceProc.ArchProcessID,
			Code:          sourceProc.Code,
			Name:          sourceProc.Name,
			ListenPort:    sourceProc.EffectiveListenPort,
		}
	}
	if sourceSnap == nil {
		return nil, errors.New("404 Not Found: 源进程不存在且未在录制快照中固化")
	}

	// 4. 加载选定RPC 记录并校验可重放性
	var records []models.RpcRecord
	if err := s.db.WithContext(ctx).Where("id IN ? AND session_id = ?", req.SelectedRecordIDs, req.SessionID).
		Order(models.ReplayCaptureOrder).Find(&records).Error; err != nil {
		return nil, fmt.Errorf("查询选定记录失败: %w", err)
	}
	if len(records) != len(req.SelectedRecordIDs) {
		return nil, errors.New("400 Bad Request: 部分选定记录不存在或不属于该录制批次")
	}

	for _, r := range records {
		if r.Direction != "INGRESS" || r.ProcessID != req.SourceProcessID || !r.IsReplayable || len(r.RawReqPacket) == 0 || r.IsTruncated {
			return nil, ErrRecordNotReplay
		}
	}

	// 5. 跨 Agent 同构进程模块兼容性校验 (F-12.1, ADR-09)
	var provideServices []models.ModuleService
	_ = s.db.WithContext(ctx).Where("product_id = ? AND module_element_id IS NOT NULL", session.ProductID).Find(&provideServices).Error
	provideMap := make(map[string]uint64)
	for _, svc := range provideServices {
		if svc.ModuleElementID == nil || *svc.ModuleElementID == 0 {
			continue
		}
		k := strings.TrimSpace(svc.ServiceName)
		provideMap[k] = uint64(*svc.ModuleElementID)
	}

	archProcModules := make(map[uint64][]uint64)
	var allBindings []models.ModuleProcessBinding
	_ = s.db.WithContext(ctx).
		Where("product_id = ?", session.ProductID).
		Order("id ASC").
		Find(&allBindings).Error
	for _, b := range allBindings {
		archProcModules[b.ArchProcessID] = append(archProcModules[b.ArchProcessID], uint64(b.ModuleElementID))
	}

	allowDynDial := strings.TrimSpace(req.CSGAddr) != "" || strings.TrimSpace(req.ExplicitDialAddr) != "" || strings.TrimSpace(targetProc.CSGEndpoint) != ""
	if err := ValidateReplayProcessCompatibilityWithOptions(
		userID, isAdmin, &session, records, sourceSnap, &targetProc, targetProc.Agent, archProcModules, provideMap, strategy, allowDynDial,
	); err != nil {
		return nil, err
	}

	pinned, pinErr := s.ForAgent(ctx, targetProc.Agent, req.VersionID)
	if pinErr != nil {
		return nil, pinErr
	}
	s = pinned
	for _, r := range records {
		if err := s.validateBaseline(session.ProductID, r.ServiceName, r.Operation, r.RawReqPacket, r.RawRspPacket, r.ExchangeType == models.ExchangeOneway); err != nil {
			return nil, err
		}
	}
	// 6. 创建初始 ReplayTask
	now := time.Now()
	taskNo := fmt.Sprintf("REP_%s_%d", time.Now().Format("20060102150405"), time.Now().UnixNano()%1000)
	orderedIDs := make([]uint64, len(records))
	for i := range records {
		orderedIDs[i] = records[i].ID
	}
	selBytes, _ := json.Marshal(orderedIDs)
	ignoreBytes, _ := json.Marshal(req.ExtraIgnorePaths)
	timeoutMs := req.TimeoutMs
	if timeoutMs <= 0 {
		timeoutMs = 30000
	}

	srcPID := req.SourceProcessID
	tgtPID := req.TargetProcessID
	var srcPIDPtr *uint64
	if srcPID > 0 {
		srcPIDPtr = &srcPID
	}
	var tgtPIDPtr *uint64
	if tgtPID > 0 {
		tgtPIDPtr = &tgtPID
	}
	archPID := targetProc.ArchProcessID
	if archPID == 0 && sourceSnap != nil {
		archPID = sourceSnap.ArchProcessID
	}

	triggerSource := req.TriggerSource
	if triggerSource == "" {
		triggerSource = models.TriggerSourceManual
	}
	sessID := req.SessionID

	effVersionID := s.resolveEffectiveEventVersionID(session.ProductID, req.VersionID, &targetProc)
	activeBindings, err := models.EffectiveEventBindings(s.db.WithContext(ctx), session.ProductID, effVersionID)
	if err != nil {
		return nil, err
	}
	if err := req.StatefulException.Validate(isAdmin || (targetProc.Agent.Scope == models.ScopePrivate && targetProc.Agent.OwnerID != nil && *targetProc.Agent.OwnerID == userID), triggerSource == models.TriggerSourceCIGate); err != nil {
		return nil, err
	}
	egressRecords, modArchCodes, scopedMocks, err := s.buildScopedEgressMocksForSession(session.ProductID, sessID, srcPIDPtr, records, req.EventInjectionPlans)
	if err != nil {
		return nil, err
	}
	if len(req.EventInjectionPlans) > 0 || req.Allow {
		endpoint := strings.TrimSpace(req.CSGAddr)
		if endpoint == "" {
			endpoint = targetProc.CSGEndpoint
		}
		if err := s.checkEventEndpoint(ctx, &targetProc, endpoint); err != nil {
			return nil, err
		}
	}
	var preparedEventPlans []agentproto.EventInjectionPlan
	var eventAuthJSON []byte
	var expectedTenantUID *uint32
	var allowedEventTopics []string
	if len(req.EventInjectionPlans) > 0 {
		hydratedPlans, hErr := HydrateEventInjectionPlans(ctx, s.db, session.ProductID, sessID, req.EventInjectionPlans)
		if hErr != nil {
			return nil, hErr
		}
		mockActionPreview := scopedMocks
		mockActionIDs := ExtractMockActionIDsByPrecondition(s.dec, session.ProductID, mockActionPreview)
		actualUID := s.resolveServerTenantUID(ctx, &targetProc)
		expectedTenantUID = actualUID
		if req.ExpectedTenantUID != nil {
			expectedTenantUID = req.ExpectedTenantUID
		}
		validatedPlans, vErr := ValidateEventInjectionPlans(EventInjectionValidationInput{
			Records:            records,
			MockActionIDs:      mockActionIDs,
			TargetAgent:        targetProc.Agent,
			AuthorizedForShare: true,
			ExpectedTenantUID:  expectedTenantUID,
			ActualTenantUID:    actualUID,
			AllowedBindings:    activeBindings,
			Plans:              hydratedPlans,
		})
		if vErr != nil {
			var evErr *EventInjectionValidationError
			if errors.As(vErr, &evErr) && evErr.HTTPStatus == http.StatusForbidden {
				recordEventInjectionAudit(s.db, 0, userID, "DENIED", hydratedPlans, nil, "DENIED_UID", http.StatusForbidden)
			}
			return nil, vErr
		}
		preparedEventPlans = validatedPlans
	}
	skipped, cErr := CheckReplayCoverage(s.dec, session.ProductID, archPID, records, activeBindings, preparedEventPlans, scopedMocks, req.ItemIDs)
	if cErr != nil {
		return nil, cErr
	}
	if len(preparedEventPlans) > 0 {
		grants := loadActiveEventInjectionGrants(ctx, s.db, session.ProductID, targetProc.AgentID)
		authMeta, authErr := ResolveEventInjectionAuth(targetProc.Agent, userID, isAdmin, req.AuthorizeSharedEventInjection, grants, req.GrantTargetType, req.GrantTargetID, preparedEventPlans, now)
		if authErr != nil {
			recordEventInjectionAudit(s.db, 0, userID, "DENIED", preparedEventPlans, nil, "DENIED_SHARED", http.StatusForbidden)
			return nil, authErr
		}
		allowedEventTopics = extractAllowedTopicsFromBindings(activeBindings)
		eventAuthJSON, _ = json.Marshal(authMeta)
	}
	eventPlansBytes, _ := json.Marshal(preparedEventPlans)
	if len(preparedEventPlans) == 0 {
		eventPlansBytes = []byte("[]")
	}
	if len(eventAuthJSON) == 0 {
		eventAuthJSON = []byte("{}")
	}

	task := &models.ReplayTask{
		ProductID:           session.ProductID,
		TaskNo:              taskNo,
		Name:                req.Name,
		TriggerSource:       triggerSource,
		OwnerID:             userID,
		SessionID:           &sessID,
		ArchProcessID:       archPID,
		SourceProcessID:     srcPIDPtr,
		TargetProcessID:     tgtPIDPtr,
		AgentID:             targetProc.AgentID,
		SelectedRecordIDs:   datatypes.JSON(selBytes),
		ExtraIgnorePaths:    datatypes.JSON(ignoreBytes),
		EventInjectionPlans: datatypes.JSON(eventPlansBytes),
		EventInjectionAuth:  datatypes.JSON(eventAuthJSON),
		TimeoutMs:           timeoutMs,
		CSGStrategy:         string(strategy),
		LifecycleState:      "ARMED",
		TotalRequests:       len(records),
		CreatedBy:           userID,
		CreatedAt:           now,
		UpdatedAt:           now,
	}
	if err := s.createReplay(ctx, task); err != nil {
		return nil, fmt.Errorf("创建重放任务失败: %w", err)
	}
	if len(preparedEventPlans) > 0 {
		preparedEventPlans = AssignServerIdempotencyKeys(task.ID, preparedEventPlans)
		if stampedBytes, mErr := json.Marshal(preparedEventPlans); mErr == nil {
			task.EventInjectionPlans = datatypes.JSON(stampedBytes)
			_ = s.db.WithContext(ctx).Model(&models.ReplayTask{}).Where("id = ?", task.ID).Update("event_injection_plans", task.EventInjectionPlans).Error
		}
	}

	// 7. 锁定目标 Agent 的 REPLAY 排他租约
	leaseTTL := calcReplayLeaseTTL(timeoutMs, len(records))
	if err := hub.AcquireAgentLeases(ctx, s.db, []uint64{targetProc.AgentID}, models.AgentLeaseReplay, task.ID, userID, leaseTTL); err != nil {
		s.db.WithContext(ctx).Model(task).Updates(map[string]interface{}{
			"lifecycle_state": "FAILED",
			"error_message":   err.Error(),
		})
		return nil, err
	}

	// 8. 组装 ScopedMocks 与下发执行 (全策略同步下发 /execute 预检以即时暴露 409/422 冲突，随后异步轮询)
	if err := s.verifyReplayScope(ctx, task, &targetProc, targetProc.CSGEndpoint, req.Allow, req.GrantTargetType, req.GrantTargetID, activeBindings); err != nil {
		return nil, err
	}
	if len(skipped) > 0 {
		auditBlind(s.db, userID, task, req.StatefulException, skipped)
	}
	procCopy := targetProc
	strictPin, strictOverridden := resolveStrictDialTarget(task.TriggerSource, req.StrictDialTarget)
	execReq := s.buildSessionExecReq(task, &procCopy, records, req.CSGAddr, egressRecords, modArchCodes, scopedMocks)
	execReq.ExplicitDialAddr = strings.TrimSpace(req.ExplicitDialAddr)
	execReq.StrictDialTarget = strictPin
	execReq.EventInjectionPlans = preparedEventPlans
	execReq.AllowedTopics = allowedEventTopics
	execReq.ExpectedTenantUID = expectedTenantUID
	initialReport, pErr := postExecuteReplayToAgent(ctx, s.httpClient, procCopy.Agent, execReq)
	if initialReport != nil && strictOverridden {
		initialReport.StrictPinOverridden = true
	}
	if pErr != nil {
		_ = hub.ReleaseAgentLeases(context.Background(), s.db, []uint64{task.AgentID}, models.AgentLeaseReplay, task.ID)
		s.markTaskFailedWithReport(task.ID, pErr.Error(), initialReport)
		var driftErr *CSGConflictError
		if errors.As(pErr, &driftErr) && driftErr.Code == agentproto.ErrCodeDialTargetDrift {
			recordDialTargetAudit(task, initialReport, driftErr, strictOverridden, userID)
		}
		return nil, pErr
	}
	if initialReport != nil {
		reportUpdates := map[string]interface{}{}
		applySandboxReportToTaskUpdates(reportUpdates, task, initialReport)
		if len(reportUpdates) > 0 {
			_ = s.db.WithContext(ctx).Model(&models.ReplayTask{}).Where("id = ?", task.ID).Updates(reportUpdates).Error
		}
		recordDialTargetAudit(task, initialReport, nil, strictOverridden, userID)
	}
	taskCopy := *task
	go s.pollAndEvaluateSessionReplayWithInitialReport(&taskCopy, &procCopy, records, req.ExtraIgnorePaths, initialReport)

	commonAudit.Push(&models.SysAuditLog{
		CreatedAt:  time.Now(),
		Service:    config.ServiceName,
		Module:     config.ModuleKey,
		Action:     "execute_replay",
		Level:      "P2",
		Summary:    fmt.Sprintf("发起跨进程同构重放: task=%s, records=%d, targetProc=%s", task.Name, len(records), targetProc.Name),
		TargetType: "replay_task",
		TargetID:   fmt.Sprintf("%d", task.ID),
		UserID:     userID,
		Username:   fmt.Sprintf("user_%d", userID),
		StatusCode: 201,
	})

	return task, nil
}

func (s *ReplayScheduler) pollAndEvaluateSessionReplay(
	task *models.ReplayTask,
	targetProc *models.Process,
	records []models.RpcRecord,
	extraIgnorePaths []string,
	_ bool,
) {
	s.pollAndEvaluateSessionReplayWithInitialReport(task, targetProc, records, extraIgnorePaths, nil)
}

func (s *ReplayScheduler) pollAndEvaluateSessionReplayWithInitialReport(
	task *models.ReplayTask,
	targetProc *models.Process,
	records []models.RpcRecord,
	extraIgnorePaths []string,
	initialReport *agentproto.CSGSandboxReport,
) {
	itemCount := len(records)
	if itemCount <= 0 {
		itemCount = task.TotalRequests
	}
	ctx, cancel := context.WithTimeout(context.Background(), calcReplayPollTimeout(task.TimeoutMs, itemCount))
	defer cancel()
	s.pollAndEvaluateSessionReplayWithCtx(ctx, task, targetProc, records, extraIgnorePaths, initialReport)
}

func (s *ReplayScheduler) buildScopedEgressMocksForSession(
	productID uint,
	sessionID uint64,
	sourceProcessID *uint64,
	records []models.RpcRecord,
	plans []agentproto.EventInjectionPlan,
) ([]models.RpcRecord, map[uint64]string, map[uint64][]agentproto.MockRuleDownstream, error) {
	db := s.db
	if sourceProcessID != nil && *sourceProcessID > 0 {
		db = db.Where("process_id=?", *sourceProcessID)
	}
	egressRecords, err := LoadReplayEgress(db, productID, sessionID, records, plans)
	if err != nil {
		return nil, nil, nil, err
	}

	var allBindings []models.ModuleProcessBinding
	if err := s.db.Preload("ArchProcess").Where("product_id = ?", productID).Order("id ASC").Find(&allBindings).Error; err != nil {
		return nil, nil, nil, err
	}
	modArchCodes := make(map[uint64]string, len(allBindings))
	for _, b := range allBindings {
		if b.ArchProcess != nil && b.ArchProcess.Code != "" {
			if _, exists := modArchCodes[uint64(b.ModuleElementID)]; !exists {
				modArchCodes[uint64(b.ModuleElementID)] = b.ArchProcess.Code
			}
		}
	}

	scopedEgressMocks := make(map[uint64][]agentproto.MockRuleDownstream)
	for _, r := range records {
		matchedEgress := callgraph.ScopeEgress(r, egressRecords)
		if len(matchedEgress) > 0 {
			scopedEgressMocks[r.ID] = callgraph.BuildScopedMockRulesWithDstTags(matchedEgress, modArchCodes)
		}
	}
	return egressRecords, modArchCodes, scopedEgressMocks, nil
}

func (s *ReplayScheduler) buildSessionExecReq(
	task *models.ReplayTask,
	targetProc *models.Process,
	records []models.RpcRecord,
	csgAddr string,
	egressRecords []models.RpcRecord, modArchCodes map[uint64]string, scopedEgressMocks map[uint64][]agentproto.MockRuleDownstream,
) agentproto.ExecuteReplayReq {
	// 1. 组装输入帧与下游出站 Mocks
	var ingressRequests [][]byte
	var ingressSvcs []string
	for _, r := range records {
		ingressRequests = append(ingressRequests, r.RawReqPacket)
		ingressSvcs = append(ingressSvcs, r.ServiceName)
	}

	var egressMocks [][]byte
	var historyEgressEndpoints []agentproto.DownstreamEndpoint
	seenHistoryEP := make(map[string]bool)

	for _, eg := range egressRecords {
		mockData := eg.RawRspPacket
		if len(mockData) == 0 {
			mockData = eg.RawReqPacket
		}
		if len(mockData) > 0 {
			egressMocks = append(egressMocks, mockData)
		}
		if eg.DstAddr != "" {
			host, portStr, err := net.SplitHostPort(strings.TrimSpace(eg.DstAddr))
			if err == nil {
				port, err := strconv.Atoi(portStr)
				if err == nil && port > 0 && port <= 65535 {
					key := fmt.Sprintf("%s:%d", host, port)
					if !seenHistoryEP[key] {
						seenHistoryEP[key] = true
						historyEgressEndpoints = append(historyEgressEndpoints, agentproto.DownstreamEndpoint{
							IP:   host,
							Port: uint16(port),
						})
					}
				}
			}
		}
	}

	downstreams, _ := topology.CompileProcessDownstreams(s.db, targetProc.ID, nil, historyEgressEndpoints)
	targetProc.FillFromArchProcess()
	var targetPIDs []uint32
	if len(targetProc.ObservedPIDs) > 0 {
		_ = json.Unmarshal(targetProc.ObservedPIDs, &targetPIDs)
	}
	var obsTransports []string
	if len(targetProc.ObservedTransports) > 0 {
		_ = json.Unmarshal(targetProc.ObservedTransports, &obsTransports)
	}
	fallbackHostIP := ""
	if targetProc.Agent != nil {
		fallbackHostIP = extractHostIPFromURL(targetProc.Agent.Endpoint)
	}
	effectiveCSG := strings.TrimSpace(csgAddr)
	if effectiveCSG == "" {
		effectiveCSG = strings.TrimSpace(targetProc.CSGEndpoint)
	}
	spec := agentproto.ProcessMonitorSpec{
		ProcessID:   targetProc.ID,
		ListenIP:    targetProc.EffectiveListenIP(),
		ListenPort:  uint16(targetProc.EffectiveListenPort),
		CmdPattern:  targetProc.CmdPattern,
		RootPath:    targetProc.EffectiveRootPath(),
		TargetPIDs:  targetPIDs,
		Transports:  obsTransports,
		Downstreams: downstreams,
		CSGAddr:     effectiveCSG,
	}

	var ingressItems []agentproto.ReplayIngressItem
	for _, r := range records {
		ingressItems = append(ingressItems, agentproto.ReplayIngressItem{RecordID: r.ID, RawReq: r.RawReqPacket})
	}
	globalFallbackMocks := callgraph.BuildScopedMockRulesWithDstTags(egressRecords, modArchCodes)
	globalFallbackMocks = append(globalFallbackMocks, s.loadProductInfraFallbackMocks(task.ProductID)...)

	strat := agentproto.CSGReplayStrategy(task.CSGStrategy)
	csgSnaps := loadSessionCSGSnapshots(s.db, task.SessionID)
	targetSvcs := collectReplayTargetServices(s.db, strat, task.ArchProcessID, ingressSvcs, egressRecords, scopedEgressMocks, csgSnaps)

	return agentproto.ExecuteReplayReq{
		TaskID:              task.ID,
		ProcessSpec:         spec,
		TimeoutMs:           task.TimeoutMs,
		TriggerSource:       task.TriggerSource,
		CSGStrategy:         strat,
		CSGAddr:             effectiveCSG,
		FallbackHostIP:      fallbackHostIP,
		CSGSnapshots:        csgSnaps,
		TargetServices:      targetSvcs,
		IngressRequests:     ingressRequests,
		EgressMocks:         egressMocks,
		IngressItems:        ingressItems,
		ScopedEgressMocks:   scopedEgressMocks,
		GlobalFallbackMocks: globalFallbackMocks,
	}
}

func (s *ReplayScheduler) pollAndEvaluateSessionReplayWithCtx(
	ctx context.Context,
	task *models.ReplayTask,
	targetProc *models.Process,
	records []models.RpcRecord,
	extraIgnorePaths []string,
	initialReports ...*agentproto.CSGSandboxReport,
) {
	startAt := time.Now()
	persistedTerminal := false
	defer func() {
		// 释放租约
		_ = hub.ReleaseAgentLeases(context.Background(), s.db, []uint64{task.AgentID}, models.AgentLeaseReplay, task.ID)
	}()
	defer func() {
		if rec := recover(); rec != nil {
			log.Printf("[Replay] 任务 %d 评估阶段发生 panic: %v", task.ID, rec)
			s.markTaskFailed(task.ID, fmt.Sprintf("重放结果评估异常: %v", rec))
			persistedTerminal = true
			return
		}
		if !persistedTerminal {
			s.markTaskFailed(task.ID, "重放结果评估异常中止，已按失败收敛")
		}
	}()

	if err := s.advanceReplay(task.ID, map[string]any{"lifecycle_state": "INJECTING", "started_at": time.Now()}); err != nil {
		persistedTerminal = true
		return
	}

	// 2. 轮询拉取结果
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()

	var result *agentproto.ReplayTaskResultResp
	pollURL := fmt.Sprintf("%s/agent/v1/replays/%d/result", targetProc.Agent.Endpoint, task.ID)

	for {
		select {
		case <-ctx.Done():
			s.markTaskFailed(task.ID, "等待重放执行超时")
			persistedTerminal = true
			return
		case <-ticker.C:
			pReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, pollURL, nil)
			if targetProc.Agent.ClaimCode != "" {
				pReq.Header.Set(agentproto.HeaderClaimCode, targetProc.Agent.ClaimCode)
			}
			pResp, pErr := s.httpClient.Do(pReq)
			if pErr == nil {
				if pResp.StatusCode == http.StatusOK {
					var res agentproto.ReplayTaskResultResp
					if decErr := json.NewDecoder(pResp.Body).Decode(&res); decErr == nil {
						_ = pResp.Body.Close()
						result = &res
						log.Printf("[Replay] 任务 %d 拉取执行结果成功: status=%s elapsed_ms=%d mock_hit=%d mock_miss=%d",
							task.ID, res.Status, time.Since(startAt).Milliseconds(), res.MockHitCount, res.MockMissCount)
						goto EVALUATE
					}
				}
				_ = pResp.Body.Close()
			}
		}
	}

EVALUATE:
	// 3. 执行每条请求的双层 Diff 断言并落盘 contract_replay_items (ADR-31 D2 Fail-Closed)
	var itemStatuses []string
	var mockHitCount, mockMissCount int
	if result != nil {
		mockHitCount = result.MockHitCount
		mockMissCount = result.MockMissCount
	}

	detailMap := extractReplayItemDetails(result)

	var taskPlans []agentproto.EventInjectionPlan
	if len(task.EventInjectionPlans) > 0 {
		_ = json.Unmarshal(task.EventInjectionPlans, &taskPlans)
	}
	planByTarget := make(map[uint64][]agentproto.EventInjectionPlan)
	for _, p := range taskPlans {
		planByTarget[p.TargetRecordID] = append(planByTarget[p.TargetRecordID], p)
	}

	for i, rec := range records {
		d, hasDetail := detailMap[rec.ID]
		var detailPtr *agentproto.ReplayItemDetail
		if hasDetail {
			detailPtr = &d
		}
		resultFallback := ""
		if result != nil {
			resultFallback = result.Status
		}

		eval := evaluateReplayItemForProduct(
			s.dec,
			task.ProductID,
			rec.ServiceName,
			rec.Operation,
			rec.ExchangeType,
			rec.RawReqPacket,
			rec.RawRspPacket,
			detailPtr,
			hasDetail,
			resultFallback,
			extraIgnorePaths,
		)

		itemStatuses = append(itemStatuses, eval.ResultStatus)
		diffBytes, _ := json.Marshal(eval.FieldDiffs)
		mockTraceBytes, _ := json.Marshal(eval.MockTrace)
		var eventTraceBytes []byte
		if detailPtr != nil && len(detailPtr.EventTrace) > 0 {
			eventTraceBytes, _ = json.Marshal(detailPtr.EventTrace)
		} else {
			eventTraceBytes = []byte("[]")
		}
		var eventSnapBytes []byte
		if matchedPlans := planByTarget[rec.ID]; len(matchedPlans) > 0 {
			eventSnapBytes, _ = json.Marshal(matchedPlans)
		}
		recID := rec.ID
		replayItem := models.ReplayItem{
			TaskID:                 task.ID,
			RecordID:               &recID,
			SeqNo:                  int64(i + 1),
			ServiceName:            SanitizeTextForPG(rec.ServiceName),
			Operation:              SanitizeTextForPG(rec.Operation),
			ResultStatus:           eval.ResultStatus,
			LatencyUs:              eval.LatencyUs,
			ActualStatus:           models.U64Numeric(eval.ActualStatus),
			BaselineStatus:         rec.StatusCode,
			FailedLayer:            eval.FailedLayer,
			FieldDiffs:             SanitizeJSONBytesOrEmptyArray(diffBytes),
			ActualPayload:          SanitizeNullableJSONBytes(eval.ActualPayload),
			RawActualPacket:        eval.RawActualPacket,
			MockTrace:              SanitizeJSONBytesOrEmptyArray(mockTraceBytes),
			EventInjectionSnapshot: SanitizeNullableJSONBytes(eventSnapBytes),
			EventTrace:             SanitizeJSONBytesOrEmptyArray(eventTraceBytes),
			ErrorMessage:           SanitizeTextForPG(eval.ErrorMessage),
			CreatedAt:              time.Now(),
		}
		if err := s.persistItem(&replayItem); err != nil {
			persistedTerminal = true
			return
		}
		hub.GetGlobalSSEBroker().BroadcastReplayItemDoneForProduct(task.ProductID, task.ID, replayItem.ID, recID, replayItem.ResultStatus, replayItem.LatencyUs)
	}

	// 4. 聚合最终状态并持久化 (带 CANCELLED 条件守卫)
	finalStatus := AggregateReplayStatus(itemStatuses)
	finishedAt := time.Now()
	passedCount := 0
	for _, st := range itemStatuses {
		if st == models.ReplayResultPass {
			passedCount++
		}
	}

	var observedCalls []agentproto.ObservedEgressCall
	if result != nil && len(result.ObservedEgressCalls) > 0 {
		observedCalls = result.ObservedEgressCalls
	}
	observedBytes, _ := json.Marshal(observedCalls)
	var mockEvents []agentproto.MockTraceEvent
	if result != nil && len(result.MockEvents) > 0 {
		mockEvents = result.MockEvents
	}
	mockEventsBytes, _ := json.Marshal(mockEvents)
	var initialReport *agentproto.CSGSandboxReport
	if len(initialReports) > 0 {
		initialReport = initialReports[0]
	}
	if initialReport != nil {
		if result == nil {
			result = &agentproto.ReplayTaskResultResp{CSGSandboxReport: initialReport}
		} else {
			result.CSGSandboxReport = mergeSandboxReports(initialReport, result.CSGSandboxReport)
		}
	}
	sandboxJSON, violations, _ := verifyObservedWithSandbox(ctx, s.db, task.ArchProcessID, observedCalls, result)
	violationCount := len(violations)

	updates := map[string]interface{}{
		"lifecycle_state":       "COMPLETED",
		"result_status":         finalStatus,
		"passed_requests":       passedCount,
		"mock_hit_count":        mockHitCount,
		"mock_miss_count":       mockMissCount,
		"mock_events":           SanitizeJSONBytesOrEmptyArray(mockEventsBytes),
		"violation_count":       violationCount,
		"observed_egress_calls": SanitizeJSONBytesOrEmptyArray(observedBytes),
		"finished_at":           &finishedAt,
	}
	if len(sandboxJSON) > 0 {
		if cleanSandbox := SanitizeNullableJSONBytes(sandboxJSON); len(cleanSandbox) > 0 {
			updates["csg_sandbox_report"] = cleanSandbox
		}
	}
	if result != nil && result.CSGSandboxReport != nil {
		applySandboxReportToTaskUpdates(updates, nil, result.CSGSandboxReport)
	}
	err := s.advanceReplay(task.ID, updates)
	persistedTerminal = true
	if err == nil {
		var eventTraces []agentproto.EventTraceEntry
		if result != nil {
			eventTraces = result.EventTraces
		}
		recordEventInjectionAudit(s.db, task.ID, task.OwnerID, string(task.EventInjectionAuth), taskPlans, eventTraces, "DISPATCHED", http.StatusOK)
		hub.GetGlobalSSEBroker().BroadcastReplayCompletedForProduct(task.ProductID, task.ID, "COMPLETED", finalStatus, len(records), passedCount, mockHitCount, mockMissCount)
	}
}

func sanitizeReplayItemForPG(item *models.ReplayItem) {
	if item == nil {
		return
	}
	item.ServiceName = SanitizeTextForPG(item.ServiceName)
	item.Operation = SanitizeTextForPG(item.Operation)
	item.ErrorMessage = SanitizeTextForPG(item.ErrorMessage)
	item.FieldDiffs = SanitizeJSONBytesOrEmptyArray(item.FieldDiffs)
	item.MockTrace = SanitizeJSONBytesOrEmptyArray(item.MockTrace)
	item.AssertionResults = SanitizeJSONBytesOrEmptyArray(item.AssertionResults)
	item.MockMatchWarnings = SanitizeJSONBytesOrEmptyArray(item.MockMatchWarnings)
	item.ActualPayload = SanitizeNullableJSONBytes(item.ActualPayload)
}

// 迟到的结果不能覆盖终态。只有完整写入明细后才发布结论。
func (s *ReplayScheduler) advanceReplay(id uint64, updates map[string]any) error {
	tx := s.db.Model(&models.ReplayTask{}).Where("id = ? AND lifecycle_state NOT IN ('CANCELLED','FAILED','COMPLETED')", id).Updates(updates)
	if tx.Error != nil {
		log.Printf("[Replay] 任务 %d 状态写入失败: %v", id, tx.Error)
		s.markTaskFailed(id, "任务状态写入失败: "+tx.Error.Error())
		return tx.Error
	}
	if tx.RowsAffected == 0 {
		return ErrTaskAlreadyDone
	}
	return nil
}

func (s *ReplayScheduler) persistItem(item *models.ReplayItem) error {
	sanitizeReplayItemForPG(item)
	err := s.db.Create(item).Error
	if err != nil {
		log.Printf("[Replay] 任务 %d 明细 (seq=%d) 写入失败: %v", item.TaskID, item.SeqNo, err)
		s.markTaskFailed(item.TaskID, "重放明细写入失败: "+err.Error())
	}
	return err
}

func (s *ReplayScheduler) markTaskFailed(taskID uint64, msg string) {
	s.markTaskFailedWithReport(taskID, msg, nil)
}

func (s *ReplayScheduler) markTaskFailedWithReport(taskID uint64, msg string, report *agentproto.CSGSandboxReport) {
	finishedAt := time.Now()
	cleanMsg := SanitizeTextForPG(msg)
	updates := map[string]interface{}{
		"lifecycle_state": "FAILED",
		"result_status":   models.ReplayResultError,
		"error_message":   cleanMsg,
		"finished_at":     &finishedAt,
	}
	applySandboxReportToTaskUpdates(updates, nil, report)
	txRes := s.db.Model(&models.ReplayTask{}).
		Where("id = ? AND lifecycle_state NOT IN ('CANCELLED','FAILED','COMPLETED')", taskID).
		Updates(updates)
	if txRes.Error != nil {
		log.Printf("[Replay] 任务 %d 标记 FAILED 失败（尝试降级无报告更新）: %v", taskID, txRes.Error)
		txRes = s.db.Model(&models.ReplayTask{}).
			Where("id = ? AND lifecycle_state NOT IN ('CANCELLED','FAILED','COMPLETED')", taskID).
			Updates(map[string]interface{}{
				"lifecycle_state": "FAILED",
				"result_status":   models.ReplayResultError,
				"error_message":   cleanMsg,
				"finished_at":     &finishedAt,
			})
		if txRes.Error != nil {
			log.Printf("[Replay] 任务 %d 降级标记 FAILED 仍失败: %v", taskID, txRes.Error)
			return
		}
	}
	if txRes.RowsAffected > 0 {
		var meta struct {
			ProductID           uint
			OwnerID             uint
			TotalRequests       int
			EventInjectionPlans datatypes.JSON
			EventInjectionAuth  datatypes.JSON
		}
		if err := s.db.Model(&models.ReplayTask{}).Select("product_id", "owner_id", "total_requests", "event_injection_plans", "event_injection_auth").Where("id = ?", taskID).Take(&meta).Error; err == nil {
			var failedPlans []agentproto.EventInjectionPlan
			if len(meta.EventInjectionPlans) > 0 {
				_ = json.Unmarshal(meta.EventInjectionPlans, &failedPlans)
			}
			if len(failedPlans) > 0 {
				recordEventInjectionAudit(s.db, taskID, meta.OwnerID, string(meta.EventInjectionAuth), failedPlans, nil, "FAILED", http.StatusInternalServerError)
			}
			hub.GetGlobalSSEBroker().BroadcastReplayCompletedForProduct(
				meta.ProductID, taskID, "FAILED", models.ReplayResultError, meta.TotalRequests, 0, 0, 0,
			)
		}
	}
}

// ReconcileStaleTasks 启动时对账：将超时未回收的 ARMED/INJECTING 滞留任务收敛为 FAILED，释放租约并广播 SSE
func (s *ReplayScheduler) ReconcileStaleTasks(ctx context.Context) (int, error) {
	if s == nil || s.db == nil {
		return 0, nil
	}
	var candidates []models.ReplayTask
	if err := s.db.WithContext(ctx).
		Select("id", "product_id", "agent_id", "timeout_ms", "total_requests", "lifecycle_state", "updated_at").
		Where("lifecycle_state IN ?", []string{"ARMED", "INJECTING"}).
		Find(&candidates).Error; err != nil {
		return 0, err
	}
	now := time.Now()
	reconciled := 0
	for _, t := range candidates {
		staleAfter := calcReplayStaleThreshold(t.TimeoutMs, t.TotalRequests)
		if now.Sub(t.UpdatedAt) <= staleAfter {
			continue
		}
		finishedAt := now
		txRes := s.db.WithContext(ctx).Model(&models.ReplayTask{}).
			Where("id = ? AND lifecycle_state IN ?", t.ID, []string{"ARMED", "INJECTING"}).
			Updates(map[string]interface{}{
				"lifecycle_state": "FAILED",
				"result_status":   models.ReplayResultError,
				"error_message":   "执行结果回收中断，已按失败收敛",
				"finished_at":     &finishedAt,
			})
		if txRes.Error != nil {
			log.Printf("[Replay] 启动对账收敛任务 %d 失败: %v", t.ID, txRes.Error)
			continue
		}
		if txRes.RowsAffected > 0 {
			reconciled++
			if t.AgentID > 0 {
				_ = hub.ReleaseAgentLeases(context.Background(), s.db, []uint64{t.AgentID}, models.AgentLeaseReplay, t.ID)
			}
			hub.GetGlobalSSEBroker().BroadcastReplayCompletedForProduct(
				t.ProductID, t.ID, "FAILED", models.ReplayResultError, t.TotalRequests, 0, 0, 0,
			)
		}
	}
	if reconciled > 0 {
		log.Printf("[Replay] 启动对账已收敛 %d 个滞留重放任务为 FAILED", reconciled)
	}
	return reconciled, nil
}

// CancelTask 取消正在执行的重放任务
func (s *ReplayScheduler) CancelTask(
	ctx context.Context,
	taskID uint64,
	userID uint,
	isAdmin bool,
	productID ...uint,
) (*models.ReplayTask, error) {
	var task models.ReplayTask
	q := s.db.WithContext(ctx).Preload("Agent").Where("id = ?", taskID)
	if len(productID) > 0 && productID[0] > 0 {
		q = q.Where("product_id = ?", productID[0])
	}
	if err := q.First(&task).Error; err != nil {
		return nil, ErrTaskNotFound
	}
	if task.OwnerID != userID && !isAdmin {
		return nil, errors.New("403 Forbidden: 无权取消他人重放任务")
	}
	if task.LifecycleState == "COMPLETED" || task.LifecycleState == "CANCELLED" || task.LifecycleState == "FAILED" {
		return nil, ErrTaskAlreadyDone
	}

	if task.Agent != nil {
		url := fmt.Sprintf("%s/agent/v1/replays/%d/cancel", task.Agent.Endpoint, task.ID)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, nil)
		if err != nil {
			return nil, err
		}
		if task.Agent.ClaimCode != "" {
			req.Header.Set(agentproto.HeaderClaimCode, task.Agent.ClaimCode)
		}
		resp, err := s.httpClient.Do(req)
		if err == nil {
			_ = resp.Body.Close()
		}
	}

	_ = hub.ReleaseAgentLeases(ctx, s.db, []uint64{task.AgentID}, models.AgentLeaseReplay, task.ID)
	finishedAt := time.Now()
	task.LifecycleState = "CANCELLED"
	task.FinishedAt = &finishedAt
	if err := s.advanceReplay(task.ID, map[string]any{
		"lifecycle_state": "CANCELLED",
		"finished_at":     finishedAt,
	}); err != nil {
		return nil, err
	}
	if len(task.EventInjectionPlans) > 0 {
		var cancelPlans []agentproto.EventInjectionPlan
		if json.Unmarshal(task.EventInjectionPlans, &cancelPlans) == nil && len(cancelPlans) > 0 {
			recordEventInjectionAudit(s.db, task.ID, userID, string(task.EventInjectionAuth), cancelPlans, nil, "CANCELLED", 499)
		}
	}

	return &task, nil
}

// GetTask 获取单个任务
func (s *ReplayScheduler) GetTask(ctx context.Context, taskID uint64, userID uint, isAdmin bool, productID ...uint) (*models.ReplayTask, error) {
	var task models.ReplayTask
	q := s.db.WithContext(ctx).Preload("Session").Preload("GoldenSuite").Preload("TargetProcess").Where("id = ?", taskID)
	if len(productID) > 0 && productID[0] > 0 {
		q = q.Where("product_id = ?", productID[0])
	}
	if err := q.First(&task).Error; err != nil {
		return nil, ErrTaskNotFound
	}
	if !canReadReplayTask(task.OwnerID, task.TriggerSource, userID, isAdmin) {
		return nil, errors.New("403 Forbidden")
	}
	hydrated := []models.ReplayTask{task}
	hydrateReplayTasks(ctx, s.db, hydrated)
	task = hydrated[0]
	return &task, nil
}

// ListTasks 分页获取任务
func (s *ReplayScheduler) ListTasks(ctx context.Context, query ReplayTaskListQuery, userID uint, isAdmin bool) ([]models.ReplayTask, int64, error) {
	triggerSource, err := normalizeReplayTriggerSource(query.TriggerSource)
	if err != nil {
		return nil, 0, err
	}

	db := s.db.WithContext(ctx).Model(&models.ReplayTask{})
	if query.ProductID > 0 {
		db = db.Where("product_id = ?", query.ProductID)
	}
	if !isAdmin {
		db = db.Where("(owner_id = ? OR trigger_source = ?)", userID, models.TriggerSourceCIGate)
	}
	if query.SessionID > 0 {
		db = db.Where("session_id = ?", query.SessionID)
	}
	if query.GoldenSuiteID > 0 {
		db = db.Where("golden_suite_id = ?", query.GoldenSuiteID)
	}
	if triggerSource != "" {
		db = db.Where("trigger_source = ?", triggerSource)
	}
	if query.ArchProcessID > 0 {
		db = db.Where("arch_process_id = ?", query.ArchProcessID)
	}
	if query.TargetProcessID > 0 {
		db = db.Where("target_process_id = ?", query.TargetProcessID)
	}
	if query.AgentID > 0 {
		db = db.Where("agent_id = ?", query.AgentID)
	}
	if ep := strings.TrimSpace(query.ResolvedCSGEndpoint); ep != "" {
		db = db.Where("resolved_csg_endpoint = ?", ep)
	}
	if rs := strings.ToUpper(strings.TrimSpace(query.ResolveSource)); rs != "" {
		db = db.Where("resolve_source = ?", rs)
	}
	if query.LifecycleState != "" {
		db = db.Where("lifecycle_state = ?", query.LifecycleState)
	}
	if query.ResultStatus != "" {
		db = db.Where("result_status = ?", query.ResultStatus)
	}
	if search := strings.TrimSpace(query.Search); search != "" {
		like := "%" + search + "%"
		db = db.Where("(task_no ILIKE ? OR name ILIKE ?)", like, like)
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

	items := make([]models.ReplayTask, 0)
	if err := db.Order("id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&items).Error; err != nil {
		return nil, 0, err
	}
	hydrateReplayTasks(ctx, s.db, items)
	return items, total, nil
}

// ListItems 分页获取重放条目 (含任务归属 Anti-IDOR 校验与 record_id 筛选)
func (s *ReplayScheduler) ListItems(ctx context.Context, taskID uint64, query ReplayItemListQuery, userID uint, isAdmin bool, productID ...uint) ([]models.ReplayItem, int64, error) {
	var task models.ReplayTask
	q := s.db.WithContext(ctx).Select("id", "product_id", "owner_id", "trigger_source").Where("id = ?", taskID)
	if len(productID) > 0 && productID[0] > 0 {
		q = q.Where("product_id = ?", productID[0])
	}
	if err := q.First(&task).Error; err != nil {
		return nil, 0, ErrTaskNotFound
	}
	if !canReadReplayTask(task.OwnerID, task.TriggerSource, userID, isAdmin) {
		return nil, 0, errors.New("403 Forbidden: 无权查看他人重放任务明细")
	}

	db := s.db.WithContext(ctx).Model(&models.ReplayItem{}).Where("task_id = ?", taskID)
	if query.RecordID > 0 {
		db = db.Where("record_id = ?", query.RecordID)
	}
	if query.ResultStatus != "" {
		db = db.Where("result_status = ?", query.ResultStatus)
	}
	if svc := strings.TrimSpace(query.ServiceName); svc != "" {
		expanded, expErr := topology.ExpandProtoToRuntimeServiceNamesForProduct(ctx, s.db, task.ProductID, svc)
		if expErr == nil && len(expanded) > 0 {
			db = db.Where("service_name IN ?", expanded)
		} else {
			db = db.Where("service_name = ?", svc)
		}
	}
	if query.Operation != "" {
		db = db.Where("operation = ?", query.Operation)
	}
	if search := strings.TrimSpace(query.Search); search != "" {
		like := "%" + search + "%"
		db = db.Where("(service_name ILIKE ? OR operation ILIKE ?)", like, like)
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

	items := make([]models.ReplayItem, 0)
	if err := db.Order("seq_no ASC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&items).Error; err != nil {
		return nil, 0, err
	}
	hydrateReplayItems(ctx, s.db, items)
	return items, total, nil
}

// GetItem 获取单条重放条目
func (s *ReplayScheduler) GetItem(ctx context.Context, taskID, itemID uint64, userID uint, isAdmin bool, productID ...uint) (*models.ReplayItem, error) {
	var item models.ReplayItem
	if err := s.db.WithContext(ctx).Where("task_id = ? AND id = ?", taskID, itemID).First(&item).Error; err != nil {
		return nil, errors.New("404 Not Found: 重放条目不存在")
	}
	var task models.ReplayTask
	q := s.db.WithContext(ctx).Select("owner_id", "trigger_source").Where("id = ?", taskID)
	if len(productID) > 0 && productID[0] > 0 {
		q = q.Where("product_id = ?", productID[0])
	}
	if err := q.First(&task).Error; err != nil {
		return nil, ErrTaskNotFound
	}
	if !canReadReplayTask(task.OwnerID, task.TriggerSource, userID, isAdmin) {
		return nil, errors.New("403 Forbidden")
	}
	hydrated := []models.ReplayItem{item}
	hydrateReplayItems(ctx, s.db, hydrated)
	item = hydrated[0]
	return &item, nil
}

// ExecuteGoldenSuite 触发黄金契约套件脱机回归执行 (F-25, ADR-14)
func (s *ReplayScheduler) ExecuteGoldenSuite(
	ctx context.Context,
	suiteID uint64,
	envAgentID uint64,
	triggerSource string,
	userID uint,
	isAdmin bool,
	timeoutMs int,
) (*models.ReplayTask, error) {
	return s.ExecuteGoldenSuiteWithCSG(ctx, suiteID, envAgentID, triggerSource, userID, isAdmin, timeoutMs, "", "")
}

// ExecuteGoldenSuiteWithCSG 支持指定 CSG 仿真策略与端点触发黄金契约套件脱机回归 (ADR-21)
func (s *ReplayScheduler) ExecuteGoldenSuiteWithCSG(
	ctx context.Context,
	suiteID uint64,
	envAgentID uint64,
	triggerSource string,
	userID uint,
	isAdmin bool,
	timeoutMs int,
	csgStrategy string,
	csgAddr string,
	productID ...uint,
) (*models.ReplayTask, error) {
	opts := GoldenSuiteExecOptions{
		CSGStrategy: csgStrategy,
		CSGAddr:     csgAddr,
	}
	if len(productID) > 0 {
		opts.ProductID = productID[0]
	}
	return s.ExecuteGoldenSuiteWithOptions(ctx, suiteID, envAgentID, triggerSource, userID, isAdmin, timeoutMs, opts)
}

// ExecuteGoldenSuiteWithOptions 支持指定 CSG 策略、端点、显式拨号地址与 strict_pin 覆盖执行黄金套件回归 (ADR-37)
func (s *ReplayScheduler) ExecuteGoldenSuiteWithOptions(
	ctx context.Context,
	suiteID uint64,
	envAgentID uint64,
	triggerSource string,
	userID uint,
	isAdmin bool,
	timeoutMs int,
	opts GoldenSuiteExecOptions,
) (*models.ReplayTask, error) {
	strategy, sErr := parseCSGStrategyOrErr(opts.CSGStrategy)
	if sErr != nil {
		return nil, sErr
	}
	// 1. 加载套件及仅生效中用例 (ADR-39 D5: DRAFT/DISABLED 严禁进入标准回归与 CI_GATE)
	var suite models.GoldenSuite
	suiteQ := s.db.WithContext(ctx).Preload("ArchProcess").Preload("Items", func(db *gorm.DB) *gorm.DB {
		return db.Where("item_status = ?", models.GoldenItemStatusActive).Order("order_no ASC")
	}).Where("id = ?", suiteID)
	if opts.ProductID > 0 {
		suiteQ = suiteQ.Where("product_id = ?", opts.ProductID)
	}
	if err := suiteQ.First(&suite).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errors.New("404 Not Found: 黄金契约套件不存在")
		}
		return nil, fmt.Errorf("查询黄金套件失败: %w", err)
	}

	if len(suite.Items) == 0 {
		return nil, errors.New("400 Bad Request: 黄金套件中无可用用例")
	}

	// 2. 加载目标 Agent 并进行 Anti-IDOR 校验
	var agent models.Agent
	if err := s.db.WithContext(ctx).Where("id = ?", envAgentID).First(&agent).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errors.New("404 Not Found: 目标环境 Agent 不存在")
		}
		return nil, fmt.Errorf("查询目标 Agent 失败: %w", err)
	}
	if agent.Scope == models.ScopePrivate && (agent.OwnerID == nil || *agent.OwnerID != userID) && !isAdmin {
		return nil, ErrForbiddenPrivateAgent
	}
	if agent.ProductID != suite.ProductID {
		return nil, errors.New("403 Forbidden: 黄金套件与目标 Agent 不属于同一产品")
	}

	// 3. 查找该 Agent 上绑定的与 suite.ArchProcessID 匹配的目标进程（优先按 csg_addr 精确隔离环境）
	foundTargetProc, findErr := findSuiteProcess(s.db.WithContext(ctx), envAgentID, suite.ArchProcessID, opts.CSGAddr, suite.Items, opts.Allow)
	if findErr != nil {
		if errors.Is(findErr, gorm.ErrRecordNotFound) {
			return nil, errors.New("400 Bad Request: 目标环境 Agent 未挂载该黄金套件对应的标准架构进程")
		}
		return nil, fmt.Errorf("查询目标进程失败: %w", findErr)
	}
	targetProc := *foundTargetProc
	targetProc.Agent = &agent

	// 4. 检查进程就绪状态
	if targetProc.ProbeStatus == models.ProbeStatusDisarmed || targetProc.NeedReconnect {
		return nil, errors.New("409 Conflict: 目标进程探针未就绪 (NEED_RECONNECT)")
	}

	if timeoutMs <= 0 {
		timeoutMs = 30000
	}
	if triggerSource == "" {
		triggerSource = models.TriggerSourceGoldenSuite
	}

	// 5. 创建 ReplayTask
	now := time.Now()
	taskNo := fmt.Sprintf("REP_GS_%s_%d", now.Format("20060102150405"), now.UnixNano()%1000)
	tgtPID := targetProc.ID
	pinned, pinErr := s.ForAgent(ctx, targetProc.Agent, opts.VersionID)
	if pinErr != nil {
		return nil, pinErr
	}
	s = pinned
	if err := s.validateCases(suite.ProductID, suite.Items); err != nil {
		return nil, err
	}
	suiteBindings, scopeErr := models.EffectiveEventBindings(s.db.WithContext(ctx), suite.ProductID, s.resolveEffectiveEventVersionID(suite.ProductID, opts.VersionID, &targetProc))
	if scopeErr != nil {
		return nil, scopeErr
	}
	validatedSuitePlans, suiteEventPlansJSON, suiteEventAuthJSON, evErr := s.prepareGoldenSuiteEventPlans(
		ctx, &suite, &targetProc, userID, isAdmin, opts, triggerSource == models.TriggerSourceCIGate, now, suiteBindings,
	)
	if evErr != nil {
		return nil, evErr
	}
	task := &models.ReplayTask{
		ProductID:           suite.ProductID,
		TaskNo:              taskNo,
		Name:                fmt.Sprintf("[%s] %s 脱机回归", suite.Code, suite.Name),
		TriggerSource:       triggerSource,
		OwnerID:             userID,
		SessionID:           nil,
		GoldenSuiteID:       &suite.ID,
		ArchProcessID:       suite.ArchProcessID,
		TargetProcessID:     &tgtPID,
		AgentID:             envAgentID,
		SelectedRecordIDs:   datatypes.JSON([]byte("[]")),
		ExtraIgnorePaths:    suite.ExtraIgnorePaths,
		EventInjectionPlans: suiteEventPlansJSON,
		EventInjectionAuth:  suiteEventAuthJSON,
		TimeoutMs:           timeoutMs,
		CSGStrategy:         string(strategy),
		LifecycleState:      "ARMED",
		TotalRequests:       len(suite.Items),
		CreatedBy:           userID,
		CreatedAt:           now,
		UpdatedAt:           now,
	}

	if err := s.createReplay(ctx, task); err != nil {
		return nil, fmt.Errorf("创建脱机回归任务失败: %w", err)
	}
	if len(validatedSuitePlans) > 0 {
		stampedSuitePlans := AssignServerIdempotencyKeys(task.ID, validatedSuitePlans)
		if stampedBytes, mErr := json.Marshal(stampedSuitePlans); mErr == nil {
			task.EventInjectionPlans = datatypes.JSON(stampedBytes)
			_ = s.db.WithContext(ctx).Model(&models.ReplayTask{}).Where("id = ?", task.ID).Update("event_injection_plans", task.EventInjectionPlans).Error
		}
	}

	// 6. 获取目标 Agent 的排他租约
	leaseTTL := calcReplayLeaseTTL(timeoutMs, len(suite.Items))
	if err := hub.AcquireAgentLeases(ctx, s.db, []uint64{envAgentID}, models.AgentLeaseReplay, task.ID, userID, leaseTTL); err != nil {
		s.db.WithContext(ctx).Model(task).Updates(map[string]interface{}{
			"lifecycle_state": "FAILED",
			"error_message":   err.Error(),
		})
		return nil, err
	}

	// 7. 执行重放与回归断言 (全策略同步发送预检请求以即时暴露 409/422 冲突)
	if err := s.verifyReplayScope(ctx, task, &targetProc, opts.CSGAddr, opts.Allow, models.GrantTargetGoldenSuite, fmt.Sprint(suite.ID), suiteBindings); err != nil {
		return nil, err
	}
	procCopy := targetProc
	suiteCopy := suite
	strictPin, strictOverridden := resolveStrictDialTarget(task.TriggerSource, opts.StrictDialTarget)
	execReq := s.buildSuiteExecReq(task, &procCopy, suite.Items, opts.CSGAddr)
	execReq.ExplicitDialAddr = strings.TrimSpace(opts.ExplicitDialAddr)
	execReq.StrictDialTarget = strictPin
	initialReport, pErr := postExecuteReplayToAgent(ctx, s.httpClient, procCopy.Agent, execReq)
	if initialReport != nil && strictOverridden {
		initialReport.StrictPinOverridden = true
	}
	if pErr != nil {
		_ = hub.ReleaseAgentLeases(context.Background(), s.db, []uint64{task.AgentID}, models.AgentLeaseReplay, task.ID)
		s.markTaskFailedWithReport(task.ID, pErr.Error(), initialReport)
		var driftErr *CSGConflictError
		if errors.As(pErr, &driftErr) && driftErr.Code == agentproto.ErrCodeDialTargetDrift {
			recordDialTargetAudit(task, initialReport, driftErr, strictOverridden, userID)
		}
		return nil, pErr
	}
	if initialReport != nil {
		reportUpdates := map[string]interface{}{}
		applySandboxReportToTaskUpdates(reportUpdates, task, initialReport)
		if len(reportUpdates) > 0 {
			_ = s.db.WithContext(ctx).Model(&models.ReplayTask{}).Where("id = ?", task.ID).Updates(reportUpdates).Error
		}
		recordDialTargetAudit(task, initialReport, nil, strictOverridden, userID)
	}
	taskCopy := *task
	go s.pollGoldenSuiteAsyncWithInitialReport(&taskCopy, &procCopy, &suiteCopy, suite.Items, initialReport)

	commonAudit.Push(&models.SysAuditLog{
		CreatedAt:  time.Now(),
		Service:    config.ServiceName,
		Module:     config.ModuleKey,
		Action:     "execute_golden_suite",
		Level:      "P2",
		Summary:    fmt.Sprintf("发起黄金契约套件脱机回归: suite=%s, items=%d, targetProc=%s", suite.Code, len(suite.Items), targetProc.Name),
		TargetType: "golden_suite",
		TargetID:   fmt.Sprintf("%d", suite.ID),
		UserID:     userID,
		Username:   fmt.Sprintf("user_%d", userID),
		StatusCode: 201,
	})

	return task, nil
}

// ExecuteGoldenSuiteSync 同步阻塞式执行黄金契约套件回归，支持排他租约有界排队 (ADR-14, M17, F-27)
func (s *ReplayScheduler) ExecuteGoldenSuiteSync(
	ctx context.Context,
	suiteID uint64,
	envAgentID uint64,
	triggerSource string,
	userID uint,
	isAdmin bool,
	timeoutMs int,
	waitLeaseSec int,
) (*models.ReplayTask, error) {
	return s.ExecuteGoldenSuiteSyncWithCSG(ctx, suiteID, envAgentID, triggerSource, userID, isAdmin, timeoutMs, waitLeaseSec, "", "")
}

// ExecuteGoldenSuiteSyncWithCSG 支持指定 CSG 仿真策略同步执行门禁黄金套件回归
func (s *ReplayScheduler) ExecuteGoldenSuiteSyncWithCSG(
	ctx context.Context,
	suiteID uint64,
	envAgentID uint64,
	triggerSource string,
	userID uint,
	isAdmin bool,
	timeoutMs int,
	waitLeaseSec int,
	csgStrategy string,
	csgAddr string,
	productID ...uint,
) (*models.ReplayTask, error) {
	opts := GoldenSuiteExecOptions{
		CSGStrategy: csgStrategy,
		CSGAddr:     csgAddr,
	}
	if len(productID) > 0 {
		opts.ProductID = productID[0]
	}
	return s.ExecuteGoldenSuiteSyncWithOptions(ctx, suiteID, envAgentID, triggerSource, userID, isAdmin, timeoutMs, waitLeaseSec, opts)
}

// ExecuteGoldenSuiteSyncWithOptions 支持同步执行门禁黄金套件回归与 strict_pin 覆盖选项 (ADR-37)
func (s *ReplayScheduler) ExecuteGoldenSuiteSyncWithOptions(
	ctx context.Context,
	suiteID uint64,
	envAgentID uint64,
	triggerSource string,
	userID uint,
	isAdmin bool,
	timeoutMs int,
	waitLeaseSec int,
	opts GoldenSuiteExecOptions,
) (*models.ReplayTask, error) {
	strategy, sErr := parseCSGStrategyOrErr(opts.CSGStrategy)
	if sErr != nil {
		return nil, sErr
	}
	// 1. 加载套件及仅生效中用例 (ADR-39 D5: DRAFT/DISABLED 严禁进入标准回归与 CI_GATE)
	var suite models.GoldenSuite
	suiteQ := s.db.WithContext(ctx).Preload("ArchProcess").Preload("Items", func(db *gorm.DB) *gorm.DB {
		return db.Where("item_status = ?", models.GoldenItemStatusActive).Order("order_no ASC")
	}).Where("id = ?", suiteID)
	if opts.ProductID > 0 {
		suiteQ = suiteQ.Where("product_id = ?", opts.ProductID)
	}
	if err := suiteQ.First(&suite).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errors.New("404 Not Found: 黄金契约套件不存在")
		}
		return nil, fmt.Errorf("查询黄金套件失败: %w", err)
	}

	if len(suite.Items) == 0 {
		return nil, errors.New("400 Bad Request: 黄金套件中无可用用例")
	}

	// 2. 加载目标 Agent 并进行 Anti-IDOR 校验
	var agent models.Agent
	if err := s.db.WithContext(ctx).Where("id = ?", envAgentID).First(&agent).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errors.New("404 Not Found: 目标环境 Agent 不存在")
		}
		return nil, fmt.Errorf("查询目标 Agent 失败: %w", err)
	}
	if agent.Scope == models.ScopePrivate && (agent.OwnerID == nil || *agent.OwnerID != userID) && !isAdmin {
		return nil, ErrForbiddenPrivateAgent
	}
	if agent.ProductID != suite.ProductID {
		return nil, errors.New("403 Forbidden: 黄金套件与目标 Agent 不属于同一产品")
	}
	if agent.Status != models.AgentStatusOnline {
		return nil, ErrAgentOffline
	}

	// 3. 查找该 Agent 上绑定的与 suite.ArchProcessID 匹配的目标进程（优先按 csg_addr 精确隔离环境）
	foundTargetProc, findErr := findSuiteProcess(s.db.WithContext(ctx), envAgentID, suite.ArchProcessID, opts.CSGAddr, suite.Items, opts.Allow)
	if findErr != nil {
		if errors.Is(findErr, gorm.ErrRecordNotFound) {
			return nil, errors.New("400 Bad Request: 目标环境 Agent 未挂载该黄金套件对应的标准架构进程")
		}
		return nil, fmt.Errorf("查询目标进程失败: %w", findErr)
	}
	targetProc := *foundTargetProc
	targetProc.Agent = &agent

	// 4. 检查进程就绪状态
	if targetProc.ProbeStatus == models.ProbeStatusDisarmed || targetProc.NeedReconnect {
		return nil, errors.New("503 Service Unavailable: GATED_ENV_NOT_READY: 目标进程探针未就绪 (NEED_RECONNECT)")
	}

	if timeoutMs <= 0 {
		timeoutMs = 30000
	}
	if triggerSource == "" {
		triggerSource = models.TriggerSourceCIGate
	}

	// 5. 创建 ReplayTask
	now := time.Now()
	taskNo := fmt.Sprintf("REP_GATE_%s_%d", now.Format("20060102150405"), now.UnixNano()%1000)
	tgtPID := targetProc.ID
	pinned, pinErr := s.ForAgent(ctx, targetProc.Agent, opts.VersionID)
	if pinErr != nil {
		return nil, pinErr
	}
	s = pinned
	if err := s.validateCases(suite.ProductID, suite.Items); err != nil {
		return nil, err
	}
	suiteBindings, scopeErr := models.EffectiveEventBindings(s.db.WithContext(ctx), suite.ProductID, s.resolveEffectiveEventVersionID(suite.ProductID, opts.VersionID, &targetProc))
	if scopeErr != nil {
		return nil, scopeErr
	}
	validatedGatePlans, suiteEventPlansJSON, suiteEventAuthJSON, evErr := s.prepareGoldenSuiteEventPlans(
		ctx, &suite, &targetProc, userID, isAdmin, opts, triggerSource == models.TriggerSourceCIGate, now, suiteBindings,
	)
	if evErr != nil {
		return nil, evErr
	}
	task := &models.ReplayTask{
		ProductID:           suite.ProductID,
		TaskNo:              taskNo,
		Name:                fmt.Sprintf("[CI/CD Gate] %s 脱机回归", suite.Name),
		TriggerSource:       triggerSource,
		OwnerID:             userID,
		SessionID:           nil,
		GoldenSuiteID:       &suite.ID,
		ArchProcessID:       suite.ArchProcessID,
		TargetProcessID:     &tgtPID,
		AgentID:             envAgentID,
		SelectedRecordIDs:   datatypes.JSON([]byte("[]")),
		ExtraIgnorePaths:    suite.ExtraIgnorePaths,
		EventInjectionPlans: suiteEventPlansJSON,
		EventInjectionAuth:  suiteEventAuthJSON,
		TimeoutMs:           timeoutMs,
		CSGStrategy:         string(strategy),
		LifecycleState:      "ARMED",
		TotalRequests:       len(suite.Items),
		CreatedBy:           userID,
		CreatedAt:           now,
		UpdatedAt:           now,
	}

	if err := s.createReplay(ctx, task); err != nil {
		return nil, fmt.Errorf("创建门禁回归任务失败: %w", err)
	}
	if len(validatedGatePlans) > 0 {
		stampedGatePlans := AssignServerIdempotencyKeys(task.ID, validatedGatePlans)
		if stampedBytes, mErr := json.Marshal(stampedGatePlans); mErr == nil {
			task.EventInjectionPlans = datatypes.JSON(stampedBytes)
			_ = s.db.WithContext(ctx).Model(&models.ReplayTask{}).Where("id = ?", task.ID).Update("event_injection_plans", task.EventInjectionPlans).Error
		}
	}

	// 6. 排他锁有界排队申请 (wait_lease_seconds)
	if waitLeaseSec < 0 {
		waitLeaseSec = 0
	}
	if waitLeaseSec > 300 {
		waitLeaseSec = 300
	}
	leaseTTL := calcReplayLeaseTTL(timeoutMs, len(suite.Items))
	deadline := time.Now().Add(time.Duration(waitLeaseSec) * time.Second)
	backoff := 50 * time.Millisecond

	for {
		leaseErr := hub.AcquireAgentLeases(ctx, s.db, []uint64{envAgentID}, models.AgentLeaseReplay, task.ID, userID, leaseTTL)
		if leaseErr == nil {
			break
		}
		var conflictErr *hub.LeaseConflictError
		if !errors.As(leaseErr, &conflictErr) {
			s.markTaskFailed(task.ID, leaseErr.Error())
			return nil, leaseErr
		}
		if time.Now().After(deadline) {
			s.markTaskFailed(task.ID, "等待 Agent 排他租约超时")
			return nil, ErrEnvBusy
		}
		select {
		case <-ctx.Done():
			s.markTaskFailed(task.ID, "等待租约上下文取消")
			return nil, ctx.Err()
		case <-time.After(backoff):
			backoff *= 2
			if backoff > 500*time.Millisecond {
				backoff = 500 * time.Millisecond
			}
		}
	}

	// 7. 同步执行重放与回归断言
	if err := s.verifyReplayScope(ctx, task, &targetProc, opts.CSGAddr, opts.Allow, models.GrantTargetGoldenSuite, fmt.Sprint(suite.ID), suiteBindings); err != nil {
		return nil, err
	}
	procCopy := targetProc
	suiteCopy := suite
	err := s.runGoldenSuiteReplayWithOptions(ctx, task, &procCopy, &suiteCopy, suite.Items, opts, userID)
	if err != nil {
		return nil, err
	}

	return task, nil
}

func (s *ReplayScheduler) pollGoldenSuiteAsync(
	task *models.ReplayTask,
	targetProc *models.Process,
	suite *models.GoldenSuite,
	items []models.GoldenSuiteItem,
) {
	s.pollGoldenSuiteAsyncWithInitialReport(task, targetProc, suite, items, nil)
}

func (s *ReplayScheduler) pollGoldenSuiteAsyncWithInitialReport(
	task *models.ReplayTask,
	targetProc *models.Process,
	suite *models.GoldenSuite,
	items []models.GoldenSuiteItem,
	initialReport *agentproto.CSGSandboxReport,
) {
	itemCount := len(items)
	if itemCount <= 0 {
		itemCount = task.TotalRequests
	}
	ctx, cancel := context.WithTimeout(context.Background(), calcReplayPollTimeout(task.TimeoutMs, itemCount))
	defer cancel()
	_ = s.pollAndEvaluateSuiteReplay(ctx, task, targetProc, suite, items, initialReport)
}

func (s *ReplayScheduler) executeGoldenSuiteAsync(
	task *models.ReplayTask,
	targetProc *models.Process,
	suite *models.GoldenSuite,
	items []models.GoldenSuiteItem,
	csgAddr string,
) {
	itemCount := len(items)
	if itemCount <= 0 {
		itemCount = task.TotalRequests
	}
	ctx, cancel := context.WithTimeout(context.Background(), calcReplayPollTimeout(task.TimeoutMs, itemCount))
	defer cancel()
	_ = s.runGoldenSuiteReplay(ctx, task, targetProc, suite, items, csgAddr)
}

func (s *ReplayScheduler) buildSuiteExecReq(
	task *models.ReplayTask,
	targetProc *models.Process,
	items []models.GoldenSuiteItem,
	csgAddr string,
) agentproto.ExecuteReplayReq {
	var ingressRequests [][]byte
	var ingressSvcs []string
	var ingressItems []agentproto.ReplayIngressItem
	scopedEgressMocks := make(map[uint64][]agentproto.MockRuleDownstream)
	var historyEgressEndpoints []agentproto.DownstreamEndpoint
	seenHistoryEP := make(map[string]bool)

	for _, item := range items {
		ingressRequests = append(ingressRequests, item.RawReqPacket)
		ingressSvcs = append(ingressSvcs, item.ServiceName)
		ingressItems = append(ingressItems, agentproto.ReplayIngressItem{
			RecordID:        item.ID,
			RawReq:          item.RawReqPacket,
			StrictMockMatch: item.StrictMockMatch,
		})

		if len(item.ScopedMocks) > 0 {
			var mocks []agentproto.MockRuleDownstream
			if err := json.Unmarshal(item.ScopedMocks, &mocks); err == nil && len(mocks) > 0 {
				scopedEgressMocks[item.ID] = mocks
			}
		}

		if len(item.EgressEndpoints) > 0 {
			var eps []agentproto.DownstreamEndpoint
			if err := json.Unmarshal(item.EgressEndpoints, &eps); err == nil {
				for _, ep := range eps {
					key := fmt.Sprintf("%s:%d", ep.IP, ep.Port)
					if !seenHistoryEP[key] {
						seenHistoryEP[key] = true
						historyEgressEndpoints = append(historyEgressEndpoints, ep)
					}
				}
			}
		}
	}

	downstreams, _ := topology.CompileProcessDownstreams(s.db, targetProc.ID, nil, historyEgressEndpoints)
	targetProc.FillFromArchProcess()
	var targetPIDs []uint32
	if len(targetProc.ObservedPIDs) > 0 {
		_ = json.Unmarshal(targetProc.ObservedPIDs, &targetPIDs)
	}
	var obsTransports []string
	if len(targetProc.ObservedTransports) > 0 {
		_ = json.Unmarshal(targetProc.ObservedTransports, &obsTransports)
	}
	fallbackHostIP := ""
	if targetProc.Agent != nil {
		fallbackHostIP = extractHostIPFromURL(targetProc.Agent.Endpoint)
	}
	effectiveCSG := strings.TrimSpace(csgAddr)
	if effectiveCSG == "" {
		effectiveCSG = strings.TrimSpace(targetProc.CSGEndpoint)
	}
	spec := agentproto.ProcessMonitorSpec{
		ProcessID:   targetProc.ID,
		ListenIP:    targetProc.EffectiveListenIP(),
		ListenPort:  uint16(targetProc.EffectiveListenPort),
		CmdPattern:  targetProc.CmdPattern,
		RootPath:    targetProc.EffectiveRootPath(),
		TargetPIDs:  targetPIDs,
		Transports:  obsTransports,
		Downstreams: downstreams,
		CSGAddr:     effectiveCSG,
	}

	strat := agentproto.CSGReplayStrategy(task.CSGStrategy)
	csgSnaps := mergeSuiteItemCSGSnapshots(items)
	targetSvcs := collectReplayTargetServices(s.db, strat, task.ArchProcessID, ingressSvcs, nil, scopedEgressMocks, csgSnaps)

	var taskEventPlans []agentproto.EventInjectionPlan
	if len(task.EventInjectionPlans) > 0 {
		_ = json.Unmarshal(task.EventInjectionPlans, &taskEventPlans)
	}
	var allowedTopics []string
	var expectedTenantUID *uint32
	if len(taskEventPlans) > 0 {
		for _, p := range taskEventPlans {
			allowedTopics = append(allowedTopics, p.Topic)
		}
		expectedTenantUID = targetProc.ResolvedUID
	}

	return agentproto.ExecuteReplayReq{
		TaskID:              task.ID,
		ProcessSpec:         spec,
		TimeoutMs:           task.TimeoutMs,
		TriggerSource:       task.TriggerSource,
		CSGStrategy:         strat,
		CSGAddr:             effectiveCSG,
		FallbackHostIP:      fallbackHostIP,
		CSGSnapshots:        csgSnaps,
		TargetServices:      targetSvcs,
		IngressRequests:     ingressRequests,
		IngressItems:        ingressItems,
		ScopedEgressMocks:   scopedEgressMocks,
		GlobalFallbackMocks: s.loadProductInfraFallbackMocks(task.ProductID),
		EventInjectionPlans: taskEventPlans,
		AllowedTopics:       allowedTopics,
		ExpectedTenantUID:   expectedTenantUID,
	}
}

func (s *ReplayScheduler) resolveEffectiveEventVersionID(productID uint, reqVersionID uint, targetProc *models.Process) uint {
	if reqVersionID > 0 {
		return reqVersionID
	}
	if s != nil && s.dec != nil {
		if ref := s.dec.FrozenVersion(productID); ref.VersionID > 0 {
			return ref.VersionID
		}
	}
	if targetProc != nil && targetProc.Agent != nil && targetProc.Agent.BoundVersionID != nil {
		return *targetProc.Agent.BoundVersionID
	}
	return 0
}

func (s *ReplayScheduler) resolveServerTenantUID(ctx context.Context, targetProc *models.Process) *uint32 {
	if targetProc == nil {
		return nil
	}
	if targetProc.ResolvedUID != nil {
		v := *targetProc.ResolvedUID
		return &v
	}
	if targetProc.Agent != nil && strings.TrimSpace(targetProc.Agent.Endpoint) != "" && s != nil && s.httpClient != nil {
		statusURL := strings.TrimRight(targetProc.Agent.Endpoint, "/") + "/agent/v1/event-channel/status"
		if targetProc.ResolvedPID > 0 {
			statusURL = fmt.Sprintf("%s?pid=%d", statusURL, targetProc.ResolvedPID)
		}
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, statusURL, nil)
		if err == nil {
			if targetProc.Agent.ClaimCode != "" {
				httpReq.Header.Set(agentproto.HeaderClaimCode, targetProc.Agent.ClaimCode)
			}
			if resp, rErr := s.httpClient.Do(httpReq); rErr == nil {
				defer resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					var st struct {
						ResolvedUID *uint32 `json:"resolved_uid"`
					}
					if json.NewDecoder(resp.Body).Decode(&st) == nil && st.ResolvedUID != nil && (*st.ResolvedUID > 0 || targetProc.ResolvedPID > 0) {
						v := *st.ResolvedUID
						targetProc.ResolvedUID = &v
						if s.db != nil && targetProc.ID > 0 {
							_ = s.db.WithContext(ctx).Model(&models.Process{}).Where("id = ?", targetProc.ID).Update("resolved_uid", v).Error
						}
						return &v
					}
				}
			}
		}
	}
	return nil
}

func (s *ReplayScheduler) prepareGoldenSuiteEventPlans(
	ctx context.Context,
	suite *models.GoldenSuite,
	targetProc *models.Process,
	userID uint,
	isAdmin bool,
	opts GoldenSuiteExecOptions, ci bool,
	now time.Time, activeBindings []models.ContractEventBinding,
) ([]agentproto.EventInjectionPlan, datatypes.JSON, datatypes.JSON, error) {
	suiteRecords, rawPlans := BuildGoldenSuiteEventPlans(suite.Items)
	agent := targetProc.Agent
	ci = ci || opts.CIGate
	if err := opts.StatefulException.Validate(isAdmin || (agent != nil && agent.Scope == models.ScopePrivate && agent.OwnerID != nil && *agent.OwnerID == userID), ci); err != nil {
		return nil, nil, nil, err
	}
	scopedMocks, err := GoldenMocks(suite.Items)
	if err != nil {
		return nil, nil, nil, err
	}
	mockActionIDs := ExtractMockActionIDsByPrecondition(s.dec, suite.ProductID, scopedMocks)
	if len(rawPlans) > 0 || opts.Allow {
		if err := s.checkEventEndpoint(ctx, targetProc, opts.CSGAddr); err != nil {
			return nil, nil, nil, err
		}
	}
	actualUID := targetProc.ResolvedUID
	validated, vErr := ValidateEventInjectionPlans(EventInjectionValidationInput{
		Records:            suiteRecords,
		MockActionIDs:      mockActionIDs,
		TargetAgent:        agent,
		AuthorizedForShare: true,
		ExpectedTenantUID:  actualUID,
		ActualTenantUID:    actualUID,
		AllowedBindings:    activeBindings,
		Plans:              rawPlans,
	})
	if vErr != nil {
		var evErr *EventInjectionValidationError
		if errors.As(vErr, &evErr) && evErr.HTTPStatus == http.StatusForbidden {
			recordEventInjectionAudit(s.db, 0, userID, "DENIED", rawPlans, nil, "DENIED_UID", http.StatusForbidden)
		}
		return nil, nil, nil, vErr
	}
	skipped, guardErr := CheckReplayCoverage(s.dec, suite.ProductID, suite.ArchProcessID, suiteRecords, activeBindings, validated, scopedMocks, opts.ItemIDs)
	if guardErr != nil {
		return nil, nil, nil, guardErr
	}
	if len(skipped) > 0 {
		auditBlind(s.db, userID, &models.ReplayTask{GoldenSuiteID: &suite.ID, ProductID: suite.ProductID, AgentID: targetProc.AgentID, TargetProcessID: &targetProc.ID}, opts.StatefulException, skipped)
	}
	if len(validated) == 0 {
		return nil, datatypes.JSON("[]"), datatypes.JSON("{}"), nil
	}
	grants := loadActiveEventInjectionGrants(ctx, s.db, suite.ProductID, targetProc.AgentID)
	authMeta, authErr := ResolveEventInjectionAuth(agent, userID, isAdmin, !ci && opts.AuthorizeSharedEventInjection, grants, models.GrantTargetGoldenSuite, fmt.Sprint(suite.ID), validated, now)
	if authErr != nil {
		recordEventInjectionAudit(s.db, 0, userID, "DENIED", validated, nil, "DENIED_SHARED", http.StatusForbidden)
		return nil, nil, nil, authErr
	}
	plansJSON, _ := json.Marshal(validated)
	if len(plansJSON) == 0 {
		plansJSON = []byte("[]")
	}
	authJSON, _ := json.Marshal(authMeta)
	if len(authJSON) == 0 {
		authJSON = []byte("{}")
	}
	return validated, datatypes.JSON(plansJSON), datatypes.JSON(authJSON), nil
}

func (s *ReplayScheduler) loadProductInfraFallbackMocks(productID uint) []agentproto.MockRuleDownstream {
	if s == nil || s.db == nil {
		return nil
	}
	if !s.db.Migrator().HasTable(&models.InfraMockFixture{}) {
		return nil
	}
	var fixtures []models.InfraMockFixture
	if err := s.db.Where("product_id = ? AND enabled = ?", productID, true).Order("id ASC").Find(&fixtures).Error; err != nil {
		return nil
	}
	var rules []agentproto.MockRuleDownstream
	for _, f := range fixtures {
		if len(f.RawReqPacket) == 0 || len(f.RawRspPacket) == 0 {
			continue
		}
		rules = append(rules, agentproto.MockRuleDownstream{
			ReqPacket:       f.RawReqPacket,
			RspPackets:      [][]byte{f.RawRspPacket},
			Reusable:        true,
			IsInfraFallback: true,
		})
	}
	return rules
}

func (s *ReplayScheduler) runGoldenSuiteReplay(
	ctx context.Context,
	task *models.ReplayTask,
	targetProc *models.Process,
	suite *models.GoldenSuite,
	items []models.GoldenSuiteItem,
	csgAddr string,
) error {
	return s.runGoldenSuiteReplayWithOptions(ctx, task, targetProc, suite, items, GoldenSuiteExecOptions{CSGAddr: csgAddr}, task.OwnerID)
}

func (s *ReplayScheduler) runGoldenSuiteReplayWithOptions(
	ctx context.Context,
	task *models.ReplayTask,
	targetProc *models.Process,
	suite *models.GoldenSuite,
	items []models.GoldenSuiteItem,
	opts GoldenSuiteExecOptions,
	userID uint,
) error {
	strictPin, strictOverridden := resolveStrictDialTarget(task.TriggerSource, opts.StrictDialTarget)
	execReq := s.buildSuiteExecReq(task, targetProc, items, opts.CSGAddr)
	execReq.ExplicitDialAddr = strings.TrimSpace(opts.ExplicitDialAddr)
	execReq.StrictDialTarget = strictPin
	initialReport, err := postExecuteReplayToAgent(ctx, s.httpClient, targetProc.Agent, execReq)
	if initialReport != nil && strictOverridden {
		initialReport.StrictPinOverridden = true
	}
	if err != nil {
		_ = hub.ReleaseAgentLeases(context.Background(), s.db, []uint64{task.AgentID}, models.AgentLeaseReplay, task.ID)
		s.markTaskFailedWithReport(task.ID, err.Error(), initialReport)
		var driftErr *CSGConflictError
		if errors.As(err, &driftErr) && driftErr.Code == agentproto.ErrCodeDialTargetDrift {
			recordDialTargetAudit(task, initialReport, driftErr, strictOverridden, userID)
		}
		return err
	}
	if initialReport != nil {
		reportUpdates := map[string]interface{}{}
		applySandboxReportToTaskUpdates(reportUpdates, task, initialReport)
		if len(reportUpdates) > 0 {
			_ = s.db.WithContext(ctx).Model(&models.ReplayTask{}).Where("id = ?", task.ID).Updates(reportUpdates).Error
		}
		recordDialTargetAudit(task, initialReport, nil, strictOverridden, userID)
	}
	return s.pollAndEvaluateSuiteReplay(ctx, task, targetProc, suite, items, initialReport)
}

func (s *ReplayScheduler) pollAndEvaluateSuiteReplay(
	ctx context.Context,
	task *models.ReplayTask,
	targetProc *models.Process,
	suite *models.GoldenSuite,
	items []models.GoldenSuiteItem,
	initialReports ...*agentproto.CSGSandboxReport,
) error {
	startAt := time.Now()
	persistedTerminal := false
	defer func() {
		_ = hub.ReleaseAgentLeases(context.Background(), s.db, []uint64{task.AgentID}, models.AgentLeaseReplay, task.ID)
	}()
	defer func() {
		if rec := recover(); rec != nil {
			log.Printf("[Replay] 套件任务 %d 评估阶段发生 panic: %v", task.ID, rec)
			s.markTaskFailed(task.ID, fmt.Sprintf("重放结果评估异常: %v", rec))
			task.LifecycleState = "FAILED"
			task.ResultStatus = models.ReplayResultError
			persistedTerminal = true
			return
		}
		if !persistedTerminal {
			s.markTaskFailed(task.ID, "重放结果评估异常中止，已按失败收敛")
			task.LifecycleState = "FAILED"
			task.ResultStatus = models.ReplayResultError
		}
	}()

	if err := s.advanceReplay(task.ID, map[string]any{"lifecycle_state": "INJECTING", "started_at": time.Now()}); err != nil {
		persistedTerminal = true
		return err
	}

	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()

	var result *agentproto.ReplayTaskResultResp
	pollURL := fmt.Sprintf("%s/agent/v1/replays/%d/result", targetProc.Agent.Endpoint, task.ID)

	for {
		select {
		case <-ctx.Done():
			s.markTaskFailed(task.ID, "等待重放执行超时")
			task.LifecycleState = "FAILED"
			task.ResultStatus = models.ReplayResultError
			persistedTerminal = true
			return ctx.Err()
		case <-ticker.C:
			pReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, pollURL, nil)
			if targetProc.Agent.ClaimCode != "" {
				pReq.Header.Set(agentproto.HeaderClaimCode, targetProc.Agent.ClaimCode)
			}
			pResp, pErr := s.httpClient.Do(pReq)
			if pErr == nil {
				if pResp.StatusCode == http.StatusOK {
					var res agentproto.ReplayTaskResultResp
					if decErr := json.NewDecoder(pResp.Body).Decode(&res); decErr == nil {
						_ = pResp.Body.Close()
						result = &res
						log.Printf("[Replay] 套件任务 %d 拉取执行结果成功: status=%s elapsed_ms=%d mock_hit=%d mock_miss=%d",
							task.ID, res.Status, time.Since(startAt).Milliseconds(), res.MockHitCount, res.MockMissCount)
						goto EVALUATE_SUITE
					}
				}
				_ = pResp.Body.Close()
			}
		}
	}

EVALUATE_SUITE:
	var itemStatuses []string
	var mockHitCount, mockMissCount int
	if result != nil {
		mockHitCount = result.MockHitCount
		mockMissCount = result.MockMissCount
	}

	detailMap := extractReplayItemDetails(result)

	var suiteIgnorePaths []string
	if len(suite.ExtraIgnorePaths) > 0 {
		_ = json.Unmarshal(suite.ExtraIgnorePaths, &suiteIgnorePaths)
	}

	var suiteTaskPlans []agentproto.EventInjectionPlan
	if len(task.EventInjectionPlans) > 0 {
		_ = json.Unmarshal(task.EventInjectionPlans, &suiteTaskPlans)
	}
	suitePlanByTarget := make(map[uint64][]agentproto.EventInjectionPlan)
	for _, p := range suiteTaskPlans {
		suitePlanByTarget[p.TargetRecordID] = append(suitePlanByTarget[p.TargetRecordID], p)
	}
	var allSuiteEventTraces []agentproto.EventTraceEntry

	for i, item := range items {
		d, hasDetail := detailMap[item.ID]
		var detailPtr *agentproto.ReplayItemDetail
		if hasDetail {
			detailPtr = &d
		}
		resultFallback := ""
		if result != nil {
			resultFallback = result.Status
		}

		combinedIgnore := append([]string{}, suiteIgnorePaths...)
		if len(item.MaskRulesJSON) > 0 {
			var itemMaskRules []models.MaskRule
			if json.Unmarshal(item.MaskRulesJSON, &itemMaskRules) == nil {
				var maskPaths []string
				for _, mr := range itemMaskRules {
					p := strings.TrimSpace(mr.Path)
					if p != "" {
						maskPaths = append(maskPaths, p)
						if strings.HasPrefix(p, "rsp.") {
							maskPaths = append(maskPaths, strings.TrimPrefix(p, "rsp."))
						}
					}
				}
				combinedIgnore = appendUniqueIgnorePaths(combinedIgnore, maskPaths)
			}
		}

		eval := evaluateGoldenItemForProduct(
			s.dec,
			task.ProductID,
			item,
			detailPtr,
			hasDetail,
			resultFallback,
			combinedIgnore,
		)

		itemStatuses = append(itemStatuses, eval.ResultStatus)
		diffBytes, _ := json.Marshal(eval.FieldDiffs)
		mockTraceBytes, _ := json.Marshal(eval.MockTrace)
		assertionBytes, _ := json.Marshal(eval.AssertionResults)
		if len(eval.AssertionResults) == 0 {
			assertionBytes = []byte("[]")
		}
		warningBytes, _ := json.Marshal(eval.MockMatchWarnings)
		if len(eval.MockMatchWarnings) == 0 {
			warningBytes = []byte("[]")
		}
		verMode := eval.VerificationMode
		if verMode == "" {
			verMode = models.VerificationModeBaselineDiff
		}
		curItemID := item.ID
		reqFP := ""
		if item.ItemStatus == models.GoldenItemStatusDraft {
			reqFP = ComputeGoldenItemFingerprint(item)
		}
		var itemEventTraceBytes []byte
		if detailPtr != nil && len(detailPtr.EventTrace) > 0 {
			allSuiteEventTraces = append(allSuiteEventTraces, detailPtr.EventTrace...)
			itemEventTraceBytes, _ = json.Marshal(detailPtr.EventTrace)
		} else {
			itemEventTraceBytes = []byte("[]")
		}
		var itemEventSnapBytes []byte
		if matchedPlans := suitePlanByTarget[item.ID]; len(matchedPlans) > 0 {
			itemEventSnapBytes, _ = json.Marshal(matchedPlans)
		}
		replayItem := models.ReplayItem{
			TaskID:                 task.ID,
			SuiteItemID:            &curItemID,
			RecordID:               nil,
			SeqNo:                  int64(i + 1),
			ServiceName:            SanitizeTextForPG(item.ServiceName),
			Operation:              SanitizeTextForPG(item.Operation),
			ResultStatus:           eval.ResultStatus,
			LatencyUs:              eval.LatencyUs,
			ActualStatus:           models.U64Numeric(eval.ActualStatus),
			BaselineStatus:         item.BaselineStatus,
			FailedLayer:            eval.FailedLayer,
			VerificationMode:       verMode,
			ReqFingerprint:         reqFP,
			AssertionResults:       SanitizeJSONBytesOrEmptyArray(assertionBytes),
			MockMatchWarnings:      SanitizeJSONBytesOrEmptyArray(warningBytes),
			FieldDiffs:             SanitizeJSONBytesOrEmptyArray(diffBytes),
			ActualPayload:          SanitizeNullableJSONBytes(eval.ActualPayload),
			RawActualPacket:        eval.RawActualPacket,
			MockTrace:              SanitizeJSONBytesOrEmptyArray(mockTraceBytes),
			EventInjectionSnapshot: SanitizeNullableJSONBytes(itemEventSnapBytes),
			EventTrace:             SanitizeJSONBytesOrEmptyArray(itemEventTraceBytes),
			ErrorMessage:           SanitizeTextForPG(eval.ErrorMessage),
			CreatedAt:              time.Now(),
		}
		if err := s.persistItem(&replayItem); err != nil {
			task.LifecycleState = "FAILED"
			task.ResultStatus = models.ReplayResultError
			persistedTerminal = true
			return err
		}
		hub.GetGlobalSSEBroker().BroadcastReplayItemDoneForProduct(task.ProductID, task.ID, replayItem.ID, curItemID, replayItem.ResultStatus, replayItem.LatencyUs)
	}

	finalStatus := AggregateReplayStatus(itemStatuses)
	finishedAt := time.Now()
	passedCount := 0
	for _, st := range itemStatuses {
		if st == models.ReplayResultPass {
			passedCount++
		}
	}

	var observedCalls []agentproto.ObservedEgressCall
	if result != nil && len(result.ObservedEgressCalls) > 0 {
		observedCalls = result.ObservedEgressCalls
	}
	observedBytes, _ := json.Marshal(observedCalls)
	var mockEvents []agentproto.MockTraceEvent
	if result != nil && len(result.MockEvents) > 0 {
		mockEvents = result.MockEvents
	}
	mockEventsBytes, _ := json.Marshal(mockEvents)
	var initialReport *agentproto.CSGSandboxReport
	if len(initialReports) > 0 {
		initialReport = initialReports[0]
	}
	if initialReport != nil {
		if result == nil {
			result = &agentproto.ReplayTaskResultResp{CSGSandboxReport: initialReport}
		} else {
			result.CSGSandboxReport = mergeSandboxReports(initialReport, result.CSGSandboxReport)
		}
	}
	sandboxJSON, violations, _ := verifyObservedWithSandbox(ctx, s.db, task.ArchProcessID, observedCalls, result)
	violationCount := len(violations)

	cleanMockEvents := SanitizeJSONBytesOrEmptyArray(mockEventsBytes)
	cleanObserved := SanitizeJSONBytesOrEmptyArray(observedBytes)
	cleanSandbox := SanitizeNullableJSONBytes(sandboxJSON)

	updates := map[string]interface{}{
		"lifecycle_state":       "COMPLETED",
		"result_status":         finalStatus,
		"finished_at":           &finishedAt,
		"total_requests":        len(items),
		"passed_requests":       passedCount,
		"mock_hit_count":        mockHitCount,
		"mock_miss_count":       mockMissCount,
		"mock_events":           cleanMockEvents,
		"violation_count":       violationCount,
		"observed_egress_calls": cleanObserved,
	}
	if len(cleanSandbox) > 0 {
		updates["csg_sandbox_report"] = cleanSandbox
	}
	if result != nil && result.CSGSandboxReport != nil {
		applySandboxReportToTaskUpdates(updates, nil, result.CSGSandboxReport)
	}
	err := s.advanceReplay(task.ID, updates)
	persistedTerminal = true
	if err != nil {
		if !errors.Is(err, ErrTaskAlreadyDone) {
			task.LifecycleState = "FAILED"
			task.ResultStatus = models.ReplayResultError
		}
		return err
	}

	task.LifecycleState = "COMPLETED"
	task.ResultStatus = finalStatus
	task.FinishedAt = &finishedAt
	task.TotalRequests = len(items)
	task.PassedRequests = passedCount
	task.MockHitCount = mockHitCount
	task.MockMissCount = mockMissCount
	task.MockEvents = cleanMockEvents
	task.ViolationCount = violationCount
	task.ObservedEgressCalls = cleanObserved
	if len(cleanSandbox) > 0 {
		task.CSGSandboxReport = cleanSandbox
	}
	if result != nil && result.CSGSandboxReport != nil {
		applySandboxReportToTaskUpdates(nil, task, result.CSGSandboxReport)
	}
	hub.GetGlobalSSEBroker().BroadcastReplayCompletedForProduct(task.ProductID, task.ID, "COMPLETED", finalStatus, len(items), passedCount, mockHitCount, mockMissCount)
	if len(suiteTaskPlans) > 0 || len(allSuiteEventTraces) > 0 {
		recordEventInjectionAudit(s.db, task.ID, task.OwnerID, string(task.EventInjectionAuth), suiteTaskPlans, allSuiteEventTraces, "DISPATCHED", http.StatusOK)
	}

	return nil
}

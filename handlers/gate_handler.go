package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	commonAudit "code-common/backend/audit"
	commonAuth "code-common/backend/auth"
	commonModels "code-common/backend/models"
	"code-contract/config"
	"code-contract/internal/server/diff"
	"code-contract/internal/server/hub"
	"code-contract/internal/server/topology"
	"code-contract/models"
	"code-contract/pkg/agentproto"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

var ciGateRunSeq atomic.Uint64

// GateEvaluateReq CI/CD 自动化门禁评估入参 (ADR-14, M17, F-27, ADR-32 M49)
type GateEvaluateReq struct {
	diff.StatefulException
	VersionID           uint    `json:"version_id,omitempty"`
	TargetArchProcessID uint64  `json:"target_arch_process_id" binding:"required"`
	EnvAgentID          uint64  `json:"env_agent_id" binding:"required"`
	GoldenSuiteID       *uint64 `json:"golden_suite_id,omitempty"`
	TimeoutSeconds      int     `json:"timeout_seconds"`
	WaitLeaseSeconds    *int    `json:"wait_lease_seconds"`
	CSGStrategy         string  `json:"csg_strategy"`
	CSGAddr             string  `json:"csg_addr"`
	ExplicitDialAddr    string  `json:"explicit_dial_addr,omitempty"`
	StrictDialTarget    *bool   `json:"strict_dial_target,omitempty"`
	CallerRepo          string  `json:"caller_repo,omitempty"`
	CallerCommitSHA     string  `json:"caller_commit_sha,omitempty"`
	CallerMRIID         *int    `json:"caller_mr_iid,omitempty"`
	PipelineURL         string  `json:"pipeline_url,omitempty"`
}

// GateFailedItemDTO 黄金套件回归失败用例明细
type GateFailedItemDTO struct {
	ItemID         uint64           `json:"item_id"`
	SeqNo          int64            `json:"seq_no"`
	ServiceName    string           `json:"service_name"`
	Operation      string           `json:"operation"`
	ResultStatus   string           `json:"result_status"`
	BaselineStatus uint64           `json:"baseline_status"`
	ActualStatus   uint64           `json:"actual_status"`
	FieldDiffs     []diff.FieldDiff `json:"field_diffs,omitempty"`
	ErrorMessage   string           `json:"error_message,omitempty"`
}

// GateUnconsumedEventDTO 门禁检查到的未确认消费事件明细 (ADR-44 §3)
type GateUnconsumedEventDTO struct {
	RecordID           uint64 `json:"record_id"`
	Topic              string `json:"topic"`
	PlanIdempotencyKey string `json:"plan_idempotency_key,omitempty"`
	Status             string `json:"status"`
	Attempts           int    `json:"attempts"`
	EventRecordID      uint64 `json:"event_record_id,omitempty"`
	InjectedActionID   *int32 `json:"injected_action_id,omitempty"`
	ErrorMessage       string `json:"error_message,omitempty"`
}

// GateEvaluateResp 门禁评估响应报文
type GateEvaluateResp struct {
	VersionID          uint                            `json:"version_id,omitempty"`
	DecoderFingerprint string                          `json:"decoder_fingerprint,omitempty"`
	GateStatus         string                          `json:"gate_status"`
	TaskID             uint64                          `json:"task_id"`
	ViolationCount     int                             `json:"violation_count"`
	PassedRequests     int                             `json:"passed_requests"`
	TotalRequests      int                             `json:"total_requests"`
	Violations         []topology.ObservedViolationDTO `json:"violations,omitempty"`
	FailedItems        []GateFailedItemDTO             `json:"failed_items,omitempty"`
	UnconsumedEvents   []GateUnconsumedEventDTO        `json:"unconsumed_events,omitempty"`
	MarkdownReport     string                          `json:"markdown_report"`
}

func truncateGateField(val string, maxLen int) string {
	val = strings.TrimSpace(val)
	if len(val) <= maxLen {
		return val
	}
	return val[:maxLen]
}

// EvaluateGate 同步阻塞式自动化强阻断门禁评估 POST /api/gates/evaluate (CIOrAdminGuard)
func EvaluateGate(c *gin.Context) {
	vid, err := requestVersion(c)
	if err != nil {
		versionError(c, err)
		return
	}
	var req GateEvaluateReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数格式错误: " + err.Error()})
		return
	}

	if req.TargetArchProcessID == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "target_arch_process_id 必填且大于 0"})
		return
	}
	if req.EnvAgentID == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "env_agent_id 必填且大于 0"})
		return
	}

	startedAt := time.Now()
	userID := uint(0)
	if uidVal, exists := c.Get("user_id"); exists {
		if uid, ok := uidVal.(uint); ok {
			userID = uid
		}
	}
	isCIToken := c.GetBool("is_ci_token")
	triggeredBy := strings.TrimSpace(c.GetString("user_name"))
	if triggeredBy == "" {
		if uc := commonAuth.GetUserContext(c); uc != nil {
			triggeredBy = strings.TrimSpace(uc.Username)
		}
	}
	if triggeredBy == "" && isCIToken {
		triggeredBy = "CI-Pipeline"
	}

	csgStrategy := strings.ToUpper(strings.TrimSpace(req.CSGStrategy))
	if csgStrategy == "" {
		csgStrategy = string(agentproto.CSGStrategyPassthrough)
	}

	productID := GetProductID(c)
	if vid == 0 {
		vid = req.VersionID
	}
	// M49: 入参基本合法后立即持久化 RUNNING 流水记录，defer 确保全部前置拦截与终态必落库
	gateRun := models.CIGateRun{
		ProductID:       productID,
		GateRunNo:       fmt.Sprintf("CGR-%d-%d", startedAt.UnixMilli(), ciGateRunSeq.Add(1)),
		ArchProcessID:   req.TargetArchProcessID,
		EnvAgentID:      req.EnvAgentID,
		AgentScope:      models.ScopeShared,
		CSGStrategy:     truncateGateField(csgStrategy, 24),
		CSGAddr:         truncateGateField(req.CSGAddr, 255),
		GateStatus:      models.CIGateStatusRunning,
		CallerRepo:      truncateGateField(req.CallerRepo, 255),
		CallerCommitSHA: truncateGateField(req.CallerCommitSHA, 64),
		CallerMRIID:     req.CallerMRIID,
		PipelineURL:     truncateGateField(req.PipelineURL, 512),
		TriggeredBy:     truncateGateField(triggeredBy, 100),
		IsCIToken:       isCIToken,
		StartedAt:       startedAt,
	}
	selected, err := startGate(models.DB.WithContext(c.Request.Context()), vid, &gateRun)
	if err != nil {
		versionError(c, err)
		return
	}
	buffered := &poolResponse{ResponseWriter: c.Writer, code: 200}
	c.Writer = buffered
	type gateFinalState struct {
		GateStatus      string
		RejectCode      string
		HTTPStatus      int
		ErrorMessage    string
		ArchProcessName string
		AgentName       string
		AgentScope      string
		AgentOwnerID    uint
		GoldenSuiteID   *uint64
		ReplayTaskID    *uint64
		ViolationCount  int
		PassedRequests  int
		TotalRequests   int
		MarkdownReport  string
	}
	finalState := gateFinalState{
		GateStatus: models.CIGateStatusError,
		HTTPStatus: http.StatusInternalServerError,
		AgentScope: gateRun.AgentScope, AgentOwnerID: gateRun.AgentOwnerID,
	}
	defer func() {
		c.Writer = buffered.ResponseWriter
		finishedAt := time.Now()
		durationMs := finishedAt.Sub(startedAt).Milliseconds()
		if durationMs < 0 {
			durationMs = 0
		}
		saveCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		result := models.DB.WithContext(saveCtx).Model(&models.CIGateRun{}).
			Where("id = ? AND gate_status=? AND version_id=?", gateRun.ID, models.CIGateStatusRunning, gateRun.VersionID).
			Updates(map[string]interface{}{
				"gate_status":       finalState.GateStatus,
				"reject_code":       finalState.RejectCode,
				"http_status":       finalState.HTTPStatus,
				"error_message":     finalState.ErrorMessage,
				"arch_process_name": finalState.ArchProcessName,
				"agent_name":        finalState.AgentName,
				"agent_scope":       finalState.AgentScope,
				"agent_owner_id":    finalState.AgentOwnerID,
				"golden_suite_id":   finalState.GoldenSuiteID,
				"replay_task_id":    finalState.ReplayTaskID,
				"violation_count":   finalState.ViolationCount,
				"passed_requests":   finalState.PassedRequests,
				"total_requests":    finalState.TotalRequests,
				"duration_ms":       durationMs,
				"markdown_report":   finalState.MarkdownReport,
				"finished_at":       &finishedAt,
				"updated_at":        finishedAt,
			})
		if result.Error != nil || result.RowsAffected != 1 {
			if result.Error != nil {
				c.Error(result.Error)
				// 终态报告或关联资源不可写时，仅保留最小失败信息，由启动对账兜底。
				if e := models.DB.WithContext(saveCtx).Model(&models.CIGateRun{}).Where("id=? AND version_id=? AND gate_status=?", gateRun.ID, gateRun.VersionID, models.CIGateStatusRunning).Updates(map[string]any{
					"gate_status": models.CIGateStatusError, "http_status": 500, "error_message": "门禁结论写入失败", "finished_at": finishedAt,
				}).Error; e != nil {
					c.Error(e)
				}
			}
			c.JSON(500, gin.H{"error": "门禁结论写入失败，请重新评估"})
			return
		}
		if !buffered.Written() {
			return
		}
		c.Writer.WriteHeader(buffered.code)
		if _, err := buffered.body.WriteTo(c.Writer); err != nil {
			c.Error(err)
		}
	}()
	if err := req.StatefulException.Validate(false, true); err != nil {
		finalState.GateStatus, finalState.RejectCode = models.CIGateStatusRejected, "STATEFUL_BLIND_FORBIDDEN"
		finalState.HTTPStatus, finalState.ErrorMessage = http.StatusForbidden, err.Error()
		eventReject(c, err)
		return
	}
	rejectVersion := func(err error) {
		finalState.GateStatus = models.CIGateStatusRejected
		finalState.HTTPStatus = 409
		finalState.RejectCode = "VERSION_CONFLICT"
		if errors.Is(err, diff.ErrReplayContract) {
			finalState.RejectCode = "REPLAY_CONTRACT_INCOMPATIBLE"
		}
		finalState.ErrorMessage = err.Error()
		c.JSON(409, gin.H{"gate_status": finalState.GateStatus, "code": finalState.RejectCode, "error": err.Error(), "version_id": selected.ID, "decoder_fingerprint": selected.ActiveFingerprint})
	}

	// 1. 校验目标标准架构进程是否存在
	var archProc models.ArchProcess
	if err := applyProductScope(models.DB, productID).First(&archProc, req.TargetArchProcessID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			finalState.GateStatus = models.CIGateStatusRejected
			finalState.RejectCode = models.CIGateRejectArchProcessNotFound
			finalState.HTTPStatus = http.StatusNotFound
			finalState.ErrorMessage = "标准架构进程不存在"
			c.JSON(http.StatusNotFound, gin.H{"error": "标准架构进程不存在"})
			return
		}
		finalState.GateStatus = models.CIGateStatusError
		finalState.HTTPStatus = http.StatusInternalServerError
		finalState.ErrorMessage = "查询架构进程失败"
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询架构进程失败"})
		return
	}
	finalState.ArchProcessName = truncateGateField(archProc.Name, 160)

	// 2. 校验测试环境 Agent
	var agent models.Agent
	if err := applyProductScope(models.DB, productID).First(&agent, req.EnvAgentID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			finalState.GateStatus = models.CIGateStatusRejected
			finalState.RejectCode = models.CIGateRejectAgentNotFound
			finalState.HTTPStatus = http.StatusNotFound
			finalState.ErrorMessage = "测试环境 Agent 不存在"
			c.JSON(http.StatusNotFound, gin.H{"error": "测试环境 Agent 不存在"})
			return
		}
		finalState.GateStatus = models.CIGateStatusError
		finalState.HTTPStatus = http.StatusInternalServerError
		finalState.ErrorMessage = "查询 Agent 失败"
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询 Agent 失败"})
		return
	}
	finalState.AgentName = truncateGateField(agent.Name, 160)
	if strings.TrimSpace(agent.Scope) != "" {
		finalState.AgentScope = agent.Scope
	}
	if agent.OwnerID != nil {
		finalState.AgentOwnerID = *agent.OwnerID
	}

	if agent.Scope != models.ScopeShared {
		finalState.GateStatus = models.CIGateStatusRejected
		finalState.RejectCode = models.CIGateRejectScopeNotShared
		finalState.HTTPStatus = http.StatusForbidden
		finalState.ErrorMessage = "CI 门禁评估仅允许指定团队共享 (SHARED) 环境 Agent"
		c.JSON(http.StatusForbidden, gin.H{"error": "CI 门禁评估仅允许指定团队共享 (SHARED) 环境 Agent"})
		return
	}

	sched := depsFromContext(c).ReplayScheduler()
	if selected.ID != 0 && sched != nil {
		sched, err = sched.ForGate(c.Request.Context(), &agent, selected)
		if err != nil {
			if errors.Is(err, models.ErrVersionConflict) || errors.Is(err, diff.ErrReplayContract) {
				rejectVersion(err)
				return
			}
			finalState.ErrorMessage = "门禁解码器加载失败"
			c.JSON(500, gin.H{"error": finalState.ErrorMessage})
			return
		}
	}
	if agent.Status != models.AgentStatusOnline {
		finalState.GateStatus = models.CIGateStatusGatedEnvNotReady
		finalState.HTTPStatus = http.StatusServiceUnavailable
		finalState.ErrorMessage = "测试环境 Agent 处于离线状态"
		c.JSON(http.StatusServiceUnavailable, gin.H{
			"gate_status": "GATED_ENV_NOT_READY",
			"error":       "测试环境 Agent 处于离线状态",
			"message":     "测试环境 Agent 处于离线状态，请检查 Agent 节点心跳",
		})
		return
	}

	// 3. 校验目标 Agent 上是否挂载了对应的目标进程（按 csg_addr 精确隔离多租户挂载）
	targetProcPtr, findProcErr := diff.FindTargetProcessForEnv(models.DB, req.EnvAgentID, req.TargetArchProcessID, req.CSGAddr)
	if findProcErr != nil {
		if errors.Is(findProcErr, gorm.ErrRecordNotFound) {
			finalState.GateStatus = models.CIGateStatusRejected
			finalState.RejectCode = models.CIGateRejectProcessNotMounted
			finalState.HTTPStatus = http.StatusBadRequest
			finalState.ErrorMessage = "目标环境未挂载对应标准架构进程"
			c.JSON(http.StatusBadRequest, gin.H{"error": "目标环境未挂载对应标准架构进程"})
			return
		}
		finalState.GateStatus = models.CIGateStatusError
		finalState.HTTPStatus = http.StatusInternalServerError
		finalState.ErrorMessage = "查询目标进程挂载失败"
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询目标进程挂载失败"})
		return
	}
	targetProc := *targetProcPtr

	if targetProc.ProbeDesiredState == models.ProbeDesiredStateDisarmed || targetProc.ProbeStatus == models.ProbeStatusNeedReconnect || targetProc.NeedReconnect || targetProc.ProbeStatus == models.ProbeStatusDisarmed {
		finalState.GateStatus = models.CIGateStatusGatedEnvNotReady
		finalState.HTTPStatus = http.StatusServiceUnavailable
		finalState.ErrorMessage = "目标进程已解除待命或需重连"
		c.JSON(http.StatusServiceUnavailable, gin.H{
			"gate_status": "GATED_ENV_NOT_READY",
			"error":       "目标进程已解除待命或需重连，请检查环境进程状态",
			"message":     "目标进程已解除待命或需重连，请检查环境进程状态",
		})
		return
	}

	// 4. 解析或定位黄金契约套件
	var suite models.GoldenSuite
	if req.GoldenSuiteID != nil {
		if err := applyProductScope(models.DB, productID).Where("id = ? AND arch_process_id=? AND status=?", *req.GoldenSuiteID, req.TargetArchProcessID, models.GoldenSuiteStatusActive).First(&suite).Error; err != nil {
			finalState.GateStatus = models.CIGateStatusSuiteNotFound
			finalState.HTTPStatus = http.StatusNotFound
			finalState.ErrorMessage = "指定的黄金契约套件不存在"
			c.JSON(http.StatusNotFound, gin.H{"code": "SUITE_NOT_FOUND", "error": "指定的黄金契约套件不存在"})
			return
		}
	} else {
		if err := applyProductScope(models.DB, productID).Where("arch_process_id = ? AND status = 'ACTIVE'", req.TargetArchProcessID).
			Where("EXISTS (SELECT 1 FROM contract_golden_suite_items i WHERE i.suite_id=contract_golden_suites.id AND i.item_status=?)", models.GoldenItemStatusActive).
			Order("id DESC").First(&suite).Error; err != nil {
			finalState.GateStatus = models.CIGateStatusSuiteNotFound
			finalState.HTTPStatus = http.StatusNotFound
			finalState.ErrorMessage = "目标标准进程未配置生效中的黄金套件"
			c.JSON(http.StatusNotFound, gin.H{"code": "SUITE_NOT_FOUND", "error": "目标标准进程未配置生效中的黄金套件"})
			return
		}
	}
	suiteIDCopy := suite.ID
	finalState.GoldenSuiteID = &suiteIDCopy

	var itemCount int64
	if err := models.DB.Model(&models.GoldenSuiteItem{}).
		Where("suite_id = ? AND item_status = ?", suite.ID, models.GoldenItemStatusActive).
		Count(&itemCount).Error; err != nil {
		finalState.ErrorMessage = "读取黄金套件用例失败"
		c.JSON(500, gin.H{"error": finalState.ErrorMessage})
		return
	}
	if itemCount == 0 {
		finalState.GateStatus = models.CIGateStatusRejected
		finalState.RejectCode = models.CIGateRejectSuiteEmpty
		finalState.HTTPStatus = http.StatusBadRequest
		finalState.ErrorMessage = "指定的黄金套件没有生效用例，请转正用例或改选套件"
		c.JSON(http.StatusBadRequest, gin.H{"code": finalState.RejectCode, "error": finalState.ErrorMessage})
		return
	}

	// 5. 参数规约 (超时与租约等待)
	timeoutSec := req.TimeoutSeconds
	if timeoutSec <= 0 {
		timeoutSec = 60
	}
	if timeoutSec < 5 {
		timeoutSec = 5
	}
	if timeoutSec > 300 {
		timeoutSec = 300
	}

	waitLeaseSec := 60
	if req.WaitLeaseSeconds != nil {
		waitLeaseSec = *req.WaitLeaseSeconds
	}
	if waitLeaseSec < 0 {
		waitLeaseSec = 0
	}
	if waitLeaseSec > 300 {
		waitLeaseSec = 300
	}

	if sched == nil {
		finalState.GateStatus = models.CIGateStatusError
		finalState.RejectCode = models.CIGateRejectSchedulerNotReady
		finalState.HTTPStatus = http.StatusServiceUnavailable
		finalState.ErrorMessage = "重放调度器未就绪"
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "重放调度器未就绪"})
		return
	}

	// 6. 执行同步阻塞式套件回归 (含排他租约有界排队等待)
	task, err := sched.ExecuteGoldenSuiteSyncWithOptions(
		c.Request.Context(),
		suite.ID,
		req.EnvAgentID,
		models.TriggerSourceCIGate,
		userID,
		true,
		timeoutSec*1000,
		waitLeaseSec,
		diff.GoldenSuiteExecOptions{
			CIGate:           true,
			VersionID:        selected.ID,
			CSGStrategy:      req.CSGStrategy,
			CSGAddr:          req.CSGAddr,
			ExplicitDialAddr: req.ExplicitDialAddr,
			StrictDialTarget: req.StrictDialTarget,
			ProductID:        productID,
		},
	)
	if task != nil && task.ID > 0 {
		taskIDCopy := task.ID
		finalState.ReplayTaskID = &taskIDCopy
		finalState.PassedRequests = task.PassedRequests
		finalState.TotalRequests = task.TotalRequests
	}
	if err != nil {
		var evErr *diff.EventInjectionValidationError
		if errors.As(err, &evErr) {
			finalState.GateStatus = models.CIGateStatusRejected
			finalState.RejectCode = evErr.Code
			finalState.HTTPStatus = evErr.HTTPStatus
			finalState.ErrorMessage = evErr.Message
			c.JSON(evErr.HTTPStatus, gin.H{
				"gate_status":    finalState.GateStatus,
				"affected_items": evErr.AffectedItems, "missing_dependencies": evErr.MissingDependencies,
				"code":  evErr.Code,
				"error": evErr.Message,
			})
			return
		}
		if errors.Is(err, models.ErrVersionConflict) || errors.Is(err, diff.ErrReplayContract) {
			rejectVersion(err)
			return
		}
		var csgConflict *diff.CSGConflictError
		if errors.As(err, &csgConflict) {
			finalState.GateStatus = models.CIGateStatusRejected
			switch csgConflict.Code {
			case agentproto.ErrCodeDialTargetDrift:
				finalState.RejectCode = models.CIGateRejectDialTargetDrift
			case agentproto.ErrCodeAmbiguousTarget:
				finalState.RejectCode = models.CIGateRejectAmbiguousTarget
			case agentproto.ErrCodeProcessNotArmed:
				finalState.RejectCode = models.CIGateRejectProcessNotArmed
			default:
				finalState.RejectCode = models.CIGateRejectCSGServiceAlreadyPub
			}
			finalState.HTTPStatus = http.StatusConflict
			finalState.ErrorMessage = csgConflict.Message
			payload := gin.H{"code": csgConflict.Code, "error": csgConflict.Message}
			if len(csgConflict.Candidates) > 0 {
				payload["candidates"] = csgConflict.Candidates
			}
			if csgConflict.SandboxReport != nil {
				payload["csg_sandbox_report"] = csgConflict.SandboxReport
			}
			c.JSON(http.StatusConflict, payload)
			return
		}
		var csgMesh *diff.CSGMeshUnsupportedError
		if errors.As(err, &csgMesh) {
			finalState.GateStatus = models.CIGateStatusRejected
			finalState.RejectCode = models.CIGateRejectCSGDataplaneMeshUnsupp
			finalState.HTTPStatus = http.StatusUnprocessableEntity
			finalState.ErrorMessage = csgMesh.Message
			payload := gin.H{"code": csgMesh.Code, "error": csgMesh.Message}
			if csgMesh.SandboxReport != nil {
				payload["csg_sandbox_report"] = csgMesh.SandboxReport
			}
			c.JSON(http.StatusUnprocessableEntity, payload)
			return
		}
		var csgNotPub *diff.CSGNotPublishedError
		if errors.As(err, &csgNotPub) {
			finalState.GateStatus = models.CIGateStatusRejected
			finalState.RejectCode = models.CIGateRejectServiceNotPublished
			finalState.HTTPStatus = http.StatusNotFound
			finalState.ErrorMessage = csgNotPub.Message
			payload := gin.H{"code": csgNotPub.Code, "error": csgNotPub.Message}
			if csgNotPub.SandboxReport != nil {
				payload["csg_sandbox_report"] = csgNotPub.SandboxReport
			}
			c.JSON(http.StatusNotFound, payload)
			return
		}
		if errors.Is(err, diff.ErrEnvBusy) {
			finalState.GateStatus = models.CIGateStatusGatedEnvBusy
			finalState.HTTPStatus = http.StatusServiceUnavailable
			finalState.ErrorMessage = "测试环境 Agent 排他租约等待超时"
			c.JSON(http.StatusServiceUnavailable, gin.H{
				"gate_status": "GATED_ENV_BUSY",
				"error":       "测试环境 Agent 排他租约等待超时",
				"message":     "测试环境 Agent 排他租约等待超时，请稍后重试",
			})
			return
		}
		if errors.Is(err, diff.ErrAgentOffline) || errors.Is(err, diff.ErrEnvNotReady) {
			finalState.GateStatus = models.CIGateStatusGatedEnvNotReady
			finalState.HTTPStatus = http.StatusServiceUnavailable
			finalState.ErrorMessage = "测试环境 Agent 处于离线状态"
			if errors.Is(err, diff.ErrEnvNotReady) {
				finalState.ErrorMessage = err.Error()
			}
			c.JSON(http.StatusServiceUnavailable, gin.H{
				"gate_status": "GATED_ENV_NOT_READY",
				"error":       finalState.ErrorMessage,
			})
			return
		}
		var conflictErr *hub.LeaseConflictError
		if errors.As(err, &conflictErr) {
			finalState.GateStatus = models.CIGateStatusGatedEnvBusy
			finalState.HTTPStatus = http.StatusServiceUnavailable
			finalState.ErrorMessage = conflictErr.Error()
			c.JSON(http.StatusServiceUnavailable, gin.H{
				"gate_status": "GATED_ENV_BUSY",
				"error":       conflictErr.Error(),
			})
			return
		}
		finalState.GateStatus = models.CIGateStatusError
		finalState.HTTPStatus = http.StatusInternalServerError
		finalState.ErrorMessage = fmt.Sprintf("执行回归任务失败: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": fmt.Sprintf("执行回归任务失败: %v", err)})
		return
	}

	// 7. 双重强阻断关卡判定
	// 第一关：架构防漂移强阻断 (422 GATED_VIOLATION)
	var observedCalls []agentproto.ObservedEgressCall
	if len(task.ObservedEgressCalls) > 0 {
		_ = json.Unmarshal(task.ObservedEgressCalls, &observedCalls)
	}
	var sandboxSubs []string
	if len(task.CSGSandboxReport) > 0 {
		var sbReport agentproto.CSGSandboxReport
		if err := json.Unmarshal(task.CSGSandboxReport, &sbReport); err == nil {
			sandboxSubs = sbReport.SandboxSubscribedSvcs
		}
	}
	violations, verifyErr := topology.VerifyProcessObservedCallsWithSandbox(c.Request.Context(), models.DB, req.TargetArchProcessID, observedCalls, sandboxSubs)
	if verifyErr != nil {
		finalState.ErrorMessage = "架构一致性核验未完成"
		c.JSON(500, gin.H{"error": finalState.ErrorMessage})
		return
	}

	host := c.Request.Host
	if host == "" {
		host = "127.0.0.1:8091"
	}

	if len(violations) > 0 {
		report := renderMarkdownReport("GATED_VIOLATION", &archProc, &agent, &suite, task, violations, nil, nil, host)
		finalState.GateStatus = models.CIGateStatusGatedViolation
		finalState.HTTPStatus = http.StatusUnprocessableEntity
		finalState.ViolationCount = len(violations)
		finalState.MarkdownReport = report
		commonAudit.SetAuditContext(
			c,
			"gate",
			"evaluate",
			commonModels.AuditLevelP2,
			fmt.Sprintf("门禁评估阻断 [GATED_VIOLATION]: 架构进程 %s 检出 %d 处未报备违规调用", archProc.Name, len(violations)),
			"gate_evaluation",
			config.ModuleKey,
			config.ServiceName,
			nil,
			map[string]interface{}{"gate_status": "GATED_VIOLATION", "task_id": task.ID, "violations": len(violations)},
		)
		c.JSON(http.StatusUnprocessableEntity, GateEvaluateResp{
			VersionID: task.VersionID, DecoderFingerprint: task.DecoderFingerprint,
			GateStatus:     "GATED_VIOLATION",
			TaskID:         task.ID,
			ViolationCount: len(violations),
			PassedRequests: task.PassedRequests,
			TotalRequests:  task.TotalRequests,
			Violations:     violations,
			FailedItems:    []GateFailedItemDTO{},
			MarkdownReport: report,
		})
		return
	}

	// 第二关：黄金契约套件防劣化强阻断 (422 GATED_BREAKING_DIFF)
	if task.ResultStatus != models.ReplayResultPass {
		var allReplayItems []models.ReplayItem
		if err := models.DB.Where("task_id = ?", task.ID).
			Order("seq_no ASC").Find(&allReplayItems).Error; err != nil {
			finalState.ErrorMessage = "无法读取门禁回归明细"
			c.JSON(500, gin.H{"error": finalState.ErrorMessage})
			return
		}

		var failedItems []GateFailedItemDTO
		var allTraces []agentproto.EventTraceEntry
		for _, it := range allReplayItems {
			if len(it.EventTrace) > 0 {
				var itemTraces []agentproto.EventTraceEntry
				if json.Unmarshal(it.EventTrace, &itemTraces) == nil {
					allTraces = append(allTraces, itemTraces...)
				}
			}
			if it.ResultStatus == models.ReplayResultPass {
				continue
			}
			var fds []diff.FieldDiff
			if len(it.FieldDiffs) > 0 {
				_ = json.Unmarshal(it.FieldDiffs, &fds)
			}
			failedItems = append(failedItems, GateFailedItemDTO{
				ItemID:         it.ID,
				SeqNo:          it.SeqNo,
				ServiceName:    it.ServiceName,
				Operation:      it.Operation,
				ResultStatus:   it.ResultStatus,
				BaselineStatus: uint64(it.BaselineStatus),
				ActualStatus:   uint64(it.ActualStatus),
				FieldDiffs:     fds, ErrorMessage: it.ErrorMessage,
			})
		}

		var taskPlans []agentproto.EventInjectionPlan
		if len(task.EventInjectionPlans) > 0 {
			_ = json.Unmarshal(task.EventInjectionPlans, &taskPlans)
		}
		var unconsumedEvents []GateUnconsumedEventDTO
		for _, iss := range diff.ConsumptionIssues(taskPlans, allTraces) {
			unconsumedEvents = append(unconsumedEvents, GateUnconsumedEventDTO{
				RecordID:           iss.RecordID,
				Topic:              iss.Topic,
				PlanIdempotencyKey: iss.PlanIdempotencyKey,
				Status:             iss.Status,
				Attempts:           iss.Attempts,
				EventRecordID:      iss.EventRecordID,
				InjectedActionID:   iss.InjectedActionID,
				ErrorMessage:       iss.ErrorMessage,
			})
		}

		finalState.ErrorMessage = task.ErrorMessage
		report := renderMarkdownReport("GATED_BREAKING_DIFF", &archProc, &agent, &suite, task, nil, failedItems, unconsumedEvents, host)
		finalState.GateStatus = models.CIGateStatusGatedBreakingDiff
		finalState.HTTPStatus = http.StatusUnprocessableEntity
		finalState.MarkdownReport = report
		commonAudit.SetAuditContext(
			c,
			"gate",
			"evaluate",
			commonModels.AuditLevelP2,
			fmt.Sprintf("门禁评估阻断 [GATED_BREAKING_DIFF]: 黄金套件 %s 回归失败 (%d/%d)", suite.Code, len(failedItems), task.TotalRequests),
			"gate_evaluation",
			config.ModuleKey,
			config.ServiceName,
			nil,
			map[string]interface{}{"gate_status": "GATED_BREAKING_DIFF", "task_id": task.ID, "failed_items": len(failedItems), "unconsumed_events": len(unconsumedEvents)},
		)
		c.JSON(http.StatusUnprocessableEntity, GateEvaluateResp{
			VersionID: task.VersionID, DecoderFingerprint: task.DecoderFingerprint,
			GateStatus:       "GATED_BREAKING_DIFF",
			TaskID:           task.ID,
			ViolationCount:   0,
			PassedRequests:   task.PassedRequests,
			TotalRequests:    task.TotalRequests,
			Violations:       []topology.ObservedViolationDTO{},
			FailedItems:      failedItems,
			UnconsumedEvents: unconsumedEvents,
			MarkdownReport:   report,
		})
		return
	}

	// 准出通过 (200 PASSED)
	report := renderMarkdownReport("PASSED", &archProc, &agent, &suite, task, nil, nil, nil, host)
	finalState.GateStatus = models.CIGateStatusPassed
	finalState.HTTPStatus = http.StatusOK
	finalState.MarkdownReport = report
	commonAudit.SetAuditContext(
		c,
		"gate",
		"evaluate",
		commonModels.AuditLevelP2,
		fmt.Sprintf("门禁评估全量通过 [PASSED]: 架构进程 %s 黄金套件 %s 全部通过", archProc.Name, suite.Code),
		"gate_evaluation",
		config.ModuleKey,
		config.ServiceName,
		nil,
		map[string]interface{}{"gate_status": "PASSED", "task_id": task.ID, "total_requests": task.TotalRequests},
	)
	c.JSON(http.StatusOK, GateEvaluateResp{
		VersionID: task.VersionID, DecoderFingerprint: task.DecoderFingerprint,
		GateStatus:     "PASSED",
		TaskID:         task.ID,
		ViolationCount: 0,
		PassedRequests: task.PassedRequests,
		TotalRequests:  task.TotalRequests,
		MarkdownReport: report,
	})
}

// renderMarkdownReport 渲染 PR/MR 结构化 Markdown 门禁凭据报告 (ADR-14)
func renderMarkdownReport(
	gateStatus string,
	archProc *models.ArchProcess,
	agent *models.Agent,
	suite *models.GoldenSuite,
	task *models.ReplayTask,
	violations []topology.ObservedViolationDTO,
	failedItems []GateFailedItemDTO,
	unconsumedEvents []GateUnconsumedEventDTO,
	host string,
) string {
	var sb strings.Builder
	callChainURL := fmt.Sprintf("http://%s/contract/call-chains?replay_task_id=%d", host, task.ID)

	switch gateStatus {
	case "PASSED":
		sb.WriteString("### 🛡️ Code-Contract 契约门禁报告: ✅ 通过 (PASSED)\n")
		sb.WriteString(fmt.Sprintf("- **被测标准进程**: `%s` (ID: %d) | **验证环境**: `%s` | **黄金套件**: `%s`\n", archProc.Code, archProc.ID, agent.Name, suite.Name))
		sb.WriteString("- **架构一致性核验**: ✅ 0 Violation（实测出站依赖边全部合规报备）\n")
		sb.WriteString(fmt.Sprintf("- **黄金契约回归**: ✅ 全部 %d 次调用回归通过 (0 Breaking Diff)\n", task.TotalRequests))
		sb.WriteString(fmt.Sprintf("> 🔗 [点击直达 Code-Contract 调用链分析台查看详情](%s)\n", callChainURL))

	case "GATED_VIOLATION":
		sb.WriteString("### 🛡️ Code-Contract 契约门禁报告: ❌ 阻断 (GATED_VIOLATION)\n")
		sb.WriteString(fmt.Sprintf("- **被测标准进程**: `%s` (ID: %d) | **验证环境**: `%s` | **黄金套件**: `%s`\n", archProc.Code, archProc.ID, agent.Name, suite.Name))
		sb.WriteString(fmt.Sprintf("- **架构一致性核验**: ❌ 检出 %d 处未报备违规出站调用（架构漂移阻断）\n", len(violations)))
		sb.WriteString("  | 未声明下游服务 | 接口方法 | 目标地址 | 调用次数 | 匹配状态 | 阻断说明 |\n")
		sb.WriteString("  | :--- | :--- | :--- | :--- | :--- | :--- |\n")
		for _, v := range violations {
			sb.WriteString(fmt.Sprintf("  | `%s` | `%s` | `%s` | %d | `%s` | %s |\n",
				v.ServiceName, v.Operation, v.DstAddr, v.CallCount, v.MatchStatus, v.Reason))
		}
		sb.WriteString(fmt.Sprintf("- **黄金契约回归**: ⚠️ 因第一关架构漂移违规已被直接强阻断\n"))
		sb.WriteString(fmt.Sprintf("> 🔗 [点击直达 Code-Contract 调用链分析台排查根因](%s)\n", callChainURL))

	case "GATED_BREAKING_DIFF":
		sb.WriteString("### 🛡️ Code-Contract 契约门禁报告: ❌ 阻断 (GATED_BREAKING_DIFF)\n")
		sb.WriteString(fmt.Sprintf("- **被测标准进程**: `%s` (ID: %d) | **验证环境**: `%s` | **黄金套件**: `%s`\n", archProc.Code, archProc.ID, agent.Name, suite.Name))
		sb.WriteString("- **架构一致性核验**: ✅ 0 Violation（实测出站依赖边全部合规）\n")
		sb.WriteString(fmt.Sprintf("- **黄金契约回归**: ❌ %d / %d 次调用发生破坏性变更\n", len(failedItems), task.TotalRequests))
		sb.WriteString("  | 接口契约 | 字段路径 | 基线期望值 | 实测返回值 |\n")
		sb.WriteString("  | :--- | :--- | :--- | :--- |\n")
		for _, item := range failedItems {
			if len(item.FieldDiffs) > 0 {
				for _, fd := range item.FieldDiffs {
					sb.WriteString(fmt.Sprintf("  | `%s.%s` | `%s` | `%v` | `%v` |\n",
						item.ServiceName, item.Operation, fd.FieldPath, fd.Expected, fd.Actual))
				}
			} else {
				sb.WriteString(fmt.Sprintf("  | `%s.%s` | `status_code` | `%d` | `%d` |\n",
					item.ServiceName, item.Operation, item.BaselineStatus, item.ActualStatus))
			}
		}
		sb.WriteString(fmt.Sprintf("> 🔗 [点击直达 Code-Contract 调用链分析台排查根因](%s)\n", callChainURL))
	}

	if task.ErrorMessage != "" {
		fmt.Fprintf(&sb, "\n[任务 #%d 执行明细](http://%s/contract/replay?task_id=%d)，RPC 断言通过 %d/%d。%s\n", task.ID, host, task.ID, task.PassedRequests, task.TotalRequests, task.ErrorMessage)
	}
	if len(unconsumedEvents) > 0 {
		sb.WriteString("\n- **未确认消费事件明细**:\n")
		sb.WriteString("  | 条目 | 主题 | 消费状态 | 尝试次数 |\n")
		sb.WriteString("  | :--- | :--- | :--- | :--- |\n")
		for _, ev := range unconsumedEvents {
			sb.WriteString(fmt.Sprintf("  | #%d | `%s` | `%s` | %d |\n", ev.RecordID, ev.Topic, ev.Status, ev.Attempts))
		}
	}
	if task.VersionID > 0 {
		fmt.Fprintf(&sb, "\n契约版本 #%d · 解码指纹 `%s`\n", task.VersionID, task.DecoderFingerprint)
	}
	return sb.String()
}

// startGate 在产品锁内登记任务，归档检查和默认切换可立即看见已固定的版本。
// 不写入尚未验证的套件外键。环境为私有时，连运行中的流水也仅限所有者和管理员可见。
func startGate(db *gorm.DB, requested uint, run *models.CIGateRun) (v models.ProductVersion, err error) {
	err = models.WithProductLock(db, run.ProductID, func(tx *gorm.DB) error {
		selected, e := models.ResolveProductVersion(tx, run.ProductID, requested, true)
		if e != nil {
			return e
		}
		v = selected
		run.VersionID = v.ID
		run.DecoderFingerprint = v.ActiveFingerprint
		var agent models.Agent
		if e := tx.Select("scope,owner_id").Where("id=? AND product_id=?", run.EnvAgentID, run.ProductID).Limit(1).Find(&agent).Error; e != nil {
			return e
		}
		if agent.Scope == models.ScopePrivate {
			run.AgentScope = models.ScopePrivate
			if agent.OwnerID != nil {
				run.AgentOwnerID = *agent.OwnerID
			}
		}
		return tx.Create(run).Error
	})
	return v, err
}

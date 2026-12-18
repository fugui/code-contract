package diff

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	commonAudit "code-common/backend/audit"
	"code-contract/config"
	"code-contract/internal/server/topology"
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"code-contract/pkg/crosrpc"
	"gorm.io/gorm"
)

// CSGConflictError indicates replay preflight conflict (HTTP 409: PUB_STUB / DIAL_TARGET_DRIFT / AMBIGUOUS_TARGET / PROCESS_NOT_ARMED).
type CSGConflictError struct {
	Code          string                           `json:"code"`
	Message       string                           `json:"error"`
	Candidates    []agentproto.DialTargetCandidate `json:"candidates,omitempty"`
	SandboxReport *agentproto.CSGSandboxReport     `json:"csg_sandbox_report,omitempty"`
}

func (e *CSGConflictError) Error() string {
	return fmt.Sprintf("409 Conflict (%s): %s", e.Code, e.Message)
}

// CSGMeshUnsupportedError indicates pure dophi_mesh transport cannot be replayed on TCP data plane (HTTP 422).
type CSGMeshUnsupportedError struct {
	Code          string                       `json:"code"`
	Message       string                       `json:"error"`
	SandboxReport *agentproto.CSGSandboxReport `json:"csg_sandbox_report,omitempty"`
}

func (e *CSGMeshUnsupportedError) Error() string {
	return fmt.Sprintf("422 Unprocessable Entity (%s): %s", e.Code, e.Message)
}

// CSGNotPublishedError indicates target service has 0 live instances on CSG and no fallback port (HTTP 404).
type CSGNotPublishedError struct {
	Code          string                       `json:"code"`
	Message       string                       `json:"error"`
	SandboxReport *agentproto.CSGSandboxReport `json:"csg_sandbox_report,omitempty"`
}

func (e *CSGNotPublishedError) Error() string {
	return fmt.Sprintf("404 Not Found (%s): %s", e.Code, e.Message)
}

func parseCSGStrategyOrErr(raw string) (agentproto.CSGReplayStrategy, error) {
	strat, ok := agentproto.ParseCSGReplayStrategy(strings.TrimSpace(raw))
	if !ok {
		return "", fmt.Errorf("400 Bad Request: 非法的 csg_strategy 值 %q", raw)
	}
	return strat, nil
}

func collectReplayTargetServices(
	db *gorm.DB,
	strat agentproto.CSGReplayStrategy,
	archProcID uint64,
	ingressSvcNames []string,
	egressRecords []models.RpcRecord,
	scopedMocks map[uint64][]agentproto.MockRuleDownstream,
	snapshots []agentproto.CSGSnapshotRecord,
) []string {
	seen := make(map[string]struct{})
	var out []string
	add := func(name string) {
		trimmed := strings.TrimSpace(name)
		if trimmed == "" {
			return
		}
		if _, ok := seen[trimmed]; !ok {
			seen[trimmed] = struct{}{}
			out = append(out, trimmed)
		}
	}

	if strat == agentproto.CSGStrategyClientInject {
		for _, n := range ingressSvcNames {
			add(n)
		}
		if archProcID > 0 && db != nil {
			var svcs []models.ModuleService
			_ = db.Joins("JOIN contract_module_process_bindings mpb ON mpb.module_element_id = contract_module_services.module_element_id").
				Where("mpb.arch_process_id = ?", archProcID).
				Find(&svcs).Error
			for _, s := range svcs {
				add(s.ServiceName)
			}
		}
		return out
	}

	// For PUB_STUB / MOCK_SERVER, target services are downstream dependencies.
	for _, eg := range egressRecords {
		add(eg.ServiceName)
	}
	for _, list := range scopedMocks {
		for _, rule := range list {
			if len(rule.ReqPacket) >= crosrpc.CommHeadLen {
				if parsed, err := crosrpc.ParsePacket(rule.ReqPacket); err == nil && parsed.Req != nil {
					add(parsed.Req.ServiceName)
				}
			}
		}
	}
	for _, snap := range snapshots {
		add(snap.ServiceName)
	}
	if archProcID > 0 && db != nil {
		var bindings []models.ModuleProcessBinding
		if err := db.Where("arch_process_id = ?", archProcID).Find(&bindings).Error; err == nil && len(bindings) > 0 {
			modIDs := make([]uint, 0, len(bindings))
			for _, b := range bindings {
				modIDs = append(modIDs, b.ModuleElementID)
			}
			var deps []models.ModuleDependency
			if err := db.Preload("Service").Preload("Contract").Where("consumer_element_id IN ?", modIDs).Find(&deps).Error; err == nil {
				contractIDs := make([]uint64, 0)
				contractIDSeen := make(map[uint64]struct{})
				for _, d := range deps {
					if d.Service != nil {
						add(d.Service.ServiceName)
					}
					if d.Contract != nil {
						add(d.Contract.ServiceName)
					}
					if d.ContractID != nil && *d.ContractID > 0 {
						if _, ok := contractIDSeen[*d.ContractID]; !ok {
							contractIDSeen[*d.ContractID] = struct{}{}
							contractIDs = append(contractIDs, *d.ContractID)
						}
					}
				}
				if len(contractIDs) > 0 {
					var impls []models.ModuleService
					if err := db.Where("contract_id IN ?", contractIDs).Find(&impls).Error; err == nil {
						for _, impl := range impls {
							add(impl.ServiceName)
						}
					}
				}
			}
		}
	}
	return out
}

func loadSessionCSGSnapshots(db *gorm.DB, sessionID *uint64) []agentproto.CSGSnapshotRecord {
	if db == nil || sessionID == nil || *sessionID == 0 {
		return nil
	}
	var sess models.RecordingSession
	if err := db.Select("id, csg_snapshots").First(&sess, *sessionID).Error; err != nil || len(sess.CSGSnapshots) == 0 {
		return nil
	}
	var snaps []agentproto.CSGSnapshotRecord
	_ = json.Unmarshal(sess.CSGSnapshots, &snaps)
	return snaps
}

func mergeSuiteItemCSGSnapshots(items []models.GoldenSuiteItem) []agentproto.CSGSnapshotRecord {
	var out []agentproto.CSGSnapshotRecord
	seen := make(map[string]struct{})
	for _, item := range items {
		if len(item.CSGSnapshots) == 0 {
			continue
		}
		var list []agentproto.CSGSnapshotRecord
		if err := json.Unmarshal(item.CSGSnapshots, &list); err != nil {
			continue
		}
		for _, snap := range list {
			key := snap.ServiceName + "|" + snap.Addr
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			out = append(out, snap)
		}
	}
	return out
}

func postExecuteReplayToAgent(
	ctx context.Context,
	httpClient *http.Client,
	agent *models.Agent,
	execReq agentproto.ExecuteReplayReq,
) (*agentproto.CSGSandboxReport, error) {
	if agent == nil || agent.Endpoint == "" {
		return nil, errors.New("目标 Agent 端点未配置")
	}
	body, err := json.Marshal(execReq)
	if err != nil {
		return nil, err
	}
	reqURL := fmt.Sprintf("%s/agent/v1/replays/execute", strings.TrimRight(agent.Endpoint, "/"))
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, reqURL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if agent.ClaimCode != "" {
		httpReq.Header.Set(agentproto.HeaderClaimCode, agent.ClaimCode)
	}

	resp, err := httpClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("调用 Agent 失败: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	rawBody, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if resp.StatusCode == http.StatusOK {
		var okResp struct {
			CSGSandboxReport *agentproto.CSGSandboxReport `json:"csg_sandbox_report,omitempty"`
		}
		_ = json.Unmarshal(rawBody, &okResp)
		return okResp.CSGSandboxReport, nil
	}

	var errResp struct {
		Error            string                           `json:"error"`
		Code             string                           `json:"code"`
		Status           string                           `json:"status"`
		DiagMessage      string                           `json:"diag_message"`
		Candidates       []agentproto.DialTargetCandidate `json:"candidates,omitempty"`
		CSGSandboxReport *agentproto.CSGSandboxReport     `json:"csg_sandbox_report,omitempty"`
	}
	_ = json.Unmarshal(rawBody, &errResp)

	msg := errResp.Error
	if msg == "" {
		msg = fmt.Sprintf("Agent 返回状态码 %d", resp.StatusCode)
	}
	if errResp.DiagMessage != "" && !strings.Contains(msg, errResp.DiagMessage) {
		msg = msg + " (" + errResp.DiagMessage + ")"
	}

	if len(execReq.EventInjectionPlans) > 0 && resp.StatusCode == http.StatusForbidden && strings.Contains(string(rawBody), "expected_tenant_uid") {
		return nil, uidMismatch()
	}
	if resp.StatusCode == http.StatusNotFound && errResp.Code == agentproto.ErrCodeServiceNotPublished {
		return errResp.CSGSandboxReport, &CSGNotPublishedError{
			Code:          errResp.Code,
			Message:       msg,
			SandboxReport: errResp.CSGSandboxReport,
		}
	}
	if resp.StatusCode == http.StatusConflict {
		code := errResp.Code
		if code == "" {
			code = errResp.Status
		}
		if code == "" {
			code = "REPLAY_CONFLICT"
		}
		return errResp.CSGSandboxReport, &CSGConflictError{
			Code:          code,
			Message:       "409 Conflict: " + msg,
			Candidates:    errResp.Candidates,
			SandboxReport: errResp.CSGSandboxReport,
		}
	}
	if resp.StatusCode == http.StatusUnprocessableEntity || errResp.Code == agentproto.ErrCodeCSGDataPlaneMeshUnsupported {
		code := errResp.Code
		if code == "" {
			code = agentproto.ErrCodeCSGDataPlaneMeshUnsupported
		}
		return errResp.CSGSandboxReport, &CSGMeshUnsupportedError{
			Code:          code,
			Message:       msg,
			SandboxReport: errResp.CSGSandboxReport,
		}
	}
	return errResp.CSGSandboxReport, errors.New(msg)
}

func extractHostIPFromURL(rawEndpoint string) string {
	trimmed := strings.TrimSpace(rawEndpoint)
	if trimmed == "" {
		return ""
	}
	if u, err := url.Parse(trimmed); err == nil && u.Host != "" {
		host := u.Hostname()
		if ip := net.ParseIP(host); ip != nil {
			if v4 := ip.To4(); v4 != nil && !v4.IsUnspecified() {
				return v4.String()
			}
		}
	}
	if host, _, err := net.SplitHostPort(trimmed); err == nil {
		if ip := net.ParseIP(host); ip != nil {
			if v4 := ip.To4(); v4 != nil && !v4.IsUnspecified() {
				return v4.String()
			}
		}
	}
	return ""
}

// resolveStrictDialTarget 按 ADR-37 Q1 四态规则决定 strict pin 默认值与覆盖标记
func resolveStrictDialTarget(triggerSource string, override *bool) (strict bool, overridden bool) {
	defaultStrict := strings.EqualFold(strings.TrimSpace(triggerSource), models.TriggerSourceCIGate)
	if override == nil {
		return defaultStrict, false
	}
	if *override != defaultStrict {
		return *override, true
	}
	return *override, false
}

func mergeSandboxReports(initial, final *agentproto.CSGSandboxReport) *agentproto.CSGSandboxReport {
	if initial == nil {
		return final
	}
	if final == nil {
		cp := *initial
		return &cp
	}
	merged := *final
	if merged.ResolvedDialAddr == "" {
		merged.ResolvedDialAddr = initial.ResolvedDialAddr
	}
	if merged.ResolvedTransport == "" {
		merged.ResolvedTransport = initial.ResolvedTransport
	}
	if merged.ResolvedPID == 0 {
		merged.ResolvedPID = initial.ResolvedPID
	}
	if merged.ResolvedCSGEndpoint == "" {
		merged.ResolvedCSGEndpoint = initial.ResolvedCSGEndpoint
	}
	if merged.ResolvedTenantRoot == "" {
		merged.ResolvedTenantRoot = initial.ResolvedTenantRoot
	}
	if merged.ResolveSource == "" {
		merged.ResolveSource = initial.ResolveSource
	}
	if merged.RegisteredDialAddr == "" {
		merged.RegisteredDialAddr = initial.RegisteredDialAddr
	}
	if !merged.DialTargetAdapted && initial.DialTargetAdapted {
		merged.DialTargetAdapted = true
	}
	if !merged.StrictPin && initial.StrictPin {
		merged.StrictPin = true
	}
	if !merged.StrictPinOverridden && initial.StrictPinOverridden {
		merged.StrictPinOverridden = true
	}
	if merged.AdaptationNote == "" {
		merged.AdaptationNote = initial.AdaptationNote
	}
	if len(merged.Candidates) == 0 && len(initial.Candidates) > 0 {
		merged.Candidates = append([]agentproto.DialTargetCandidate(nil), initial.Candidates...)
	}
	return &merged
}

func recordDialTargetAudit(task *models.ReplayTask, report *agentproto.CSGSandboxReport, driftErr *CSGConflictError, strictOverridden bool, userID uint) {
	if task == nil {
		return
	}
	if driftErr != nil && driftErr.Code == agentproto.ErrCodeDialTargetDrift {
		summary := fmt.Sprintf("严格拨号目标拦截: task=%s, err=%s", task.TaskNo, driftErr.Message)
		if report != nil && report.RegisteredDialAddr != "" && report.ResolvedDialAddr != "" {
			summary = fmt.Sprintf("严格拨号目标拦截: task=%s, registered=%s, live=%s (%s, csg=%s)",
				task.TaskNo, report.RegisteredDialAddr, report.ResolvedDialAddr, report.ResolveSource, report.ResolvedCSGEndpoint)
		}
		commonAudit.Push(&models.SysAuditLog{
			CreatedAt:  time.Now(),
			Service:    config.ServiceName,
			Module:     config.ModuleKey,
			Action:     "dial_target_drift_blocked",
			Level:      "P2",
			Summary:    summary,
			TargetType: "replay_task",
			TargetID:   fmt.Sprintf("%d", task.ID),
			UserID:     userID,
			Username:   fmt.Sprintf("user_%d", userID),
			StatusCode: http.StatusConflict,
		})
		return
	}
	if report != nil && (report.DialTargetAdapted || strictOverridden) {
		action := "dial_target_adapted"
		summary := fmt.Sprintf("运行时拨号目标自动适配: task=%s, %s -> %s (source=%s, csg=%s, pid=%d, strict_overridden=%v)",
			task.TaskNo, report.RegisteredDialAddr, report.ResolvedDialAddr, report.ResolveSource, report.ResolvedCSGEndpoint, report.ResolvedPID, strictOverridden)
		commonAudit.Push(&models.SysAuditLog{
			CreatedAt:  time.Now(),
			Service:    config.ServiceName,
			Module:     config.ModuleKey,
			Action:     action,
			Level:      "P2",
			Summary:    summary,
			TargetType: "replay_task",
			TargetID:   fmt.Sprintf("%d", task.ID),
			UserID:     userID,
			Username:   fmt.Sprintf("user_%d", userID),
			StatusCode: http.StatusOK,
		})
	}
}

// FindTargetProcessForEnv 按 (agent_id, csg_endpoint, arch_process_id) 精准解析目标挂载进程 (ADR-37 P1)
func FindTargetProcessForEnv(db *gorm.DB, agentID, archProcessID uint64, csgAddr string) (*models.Process, error) {
	if db == nil {
		return nil, errors.New("nil db")
	}
	var procs []models.Process
	if err := db.Preload("ArchProcess").
		Where("agent_id = ? AND arch_process_id = ?", agentID, archProcessID).
		Order("id ASC").
		Find(&procs).Error; err != nil {
		return nil, err
	}
	if len(procs) == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	normCSG := strings.TrimSpace(csgAddr)
	if normCSG != "" {
		for i := range procs {
			if strings.TrimSpace(procs[i].CSGEndpoint) == normCSG {
				p := procs[i]
				return &p, nil
			}
		}
		for i := range procs {
			if strings.TrimSpace(procs[i].CSGEndpoint) == "" {
				p := procs[i]
				return &p, nil
			}
		}
	}
	bestIdx := 0
	bestScore := -1
	for i := range procs {
		score := 0
		if strings.TrimSpace(procs[i].CSGEndpoint) == "" {
			score += 2
		}
		if procs[i].ProbeStatus == models.ProbeStatusReady && !procs[i].NeedReconnect {
			score += 1
		}
		if score > bestScore {
			bestScore = score
			bestIdx = i
		}
	}
	p := procs[bestIdx]
	return &p, nil
}

// applySandboxReportToTaskUpdates 同步将 CSGSandboxReport 写入 JSONB 列与 7 个 D5 审计提升列
func applySandboxReportToTaskUpdates(updates map[string]interface{}, task *models.ReplayTask, report *agentproto.CSGSandboxReport) {
	if report == nil {
		return
	}
	if raw, err := json.Marshal(report); err == nil && len(raw) > 0 {
		if j := SanitizeNullableJSONBytes(raw); len(j) > 0 {
			if updates != nil {
				updates["csg_sandbox_report"] = j
			}
			if task != nil {
				task.CSGSandboxReport = j
			}
		}
	}
	resolvedCSG := SanitizeTextForPG(strings.TrimSpace(report.ResolvedCSGEndpoint))
	if resolvedCSG == "" {
		resolvedCSG = SanitizeTextForPG(strings.TrimSpace(report.CSGAddr))
	}
	resolveSource := SanitizeTextForPG(strings.TrimSpace(report.ResolveSource))
	resolvedDialAddr := SanitizeTextForPG(strings.TrimSpace(report.ResolvedDialAddr))
	resolvedTransport := SanitizeTextForPG(strings.TrimSpace(report.ResolvedTransport))
	resolvedPID := report.ResolvedPID
	registeredDialAddr := SanitizeTextForPG(strings.TrimSpace(report.RegisteredDialAddr))
	dialTargetAdapted := report.DialTargetAdapted

	if updates != nil {
		updates["resolved_csg_endpoint"] = resolvedCSG
		updates["resolve_source"] = resolveSource
		updates["resolved_dial_addr"] = resolvedDialAddr
		updates["resolved_transport"] = resolvedTransport
		updates["resolved_pid"] = resolvedPID
		updates["registered_dial_addr"] = registeredDialAddr
		updates["dial_target_adapted"] = dialTargetAdapted
	}
	if task != nil {
		task.ResolvedCSGEndpoint = resolvedCSG
		task.ResolveSource = resolveSource
		task.ResolvedDialAddr = resolvedDialAddr
		task.ResolvedTransport = resolvedTransport
		task.ResolvedPID = resolvedPID
		task.RegisteredDialAddr = registeredDialAddr
		task.DialTargetAdapted = dialTargetAdapted
	}
}

func extractSandboxInfo(result *agentproto.ReplayTaskResultResp) ([]byte, []string) {
	if result == nil || result.CSGSandboxReport == nil {
		return nil, nil
	}
	raw, err := json.Marshal(result.CSGSandboxReport)
	if err != nil {
		return nil, result.CSGSandboxReport.SandboxSubscribedSvcs
	}
	return SanitizeNullableJSONBytes(raw), result.CSGSandboxReport.SandboxSubscribedSvcs
}

func verifyObservedWithSandbox(
	ctx context.Context,
	db *gorm.DB,
	archProcID uint64,
	observed []agentproto.ObservedEgressCall,
	result *agentproto.ReplayTaskResultResp,
) ([]byte, []topology.ObservedViolationDTO, error) {
	sandboxJSON, sandboxSubs := extractSandboxInfo(result)
	violations, err := topology.VerifyProcessObservedCallsWithSandbox(ctx, db, archProcID, observed, sandboxSubs)
	return sandboxJSON, violations, err
}

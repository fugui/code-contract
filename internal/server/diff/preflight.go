package diff

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"code-contract/internal/server/callgraph"
	"code-contract/models"
	"code-contract/pkg/agentproto"
)

// ReplayPreflightWarning 回放前风险预检告警项
type ReplayPreflightWarning struct {
	Code        string `json:"code"`     // "FILTERED_SYNC_EGRESS" | "STATIC_DEP_FILTERED_BY_NOISE"
	Severity    string `json:"severity"` // "HIGH" | "MEDIUM"
	ServiceName string `json:"service_name"`
	Operation   string `json:"operation,omitempty"`
	Count       int64  `json:"count,omitempty"`
	Message     string `json:"message"`
}

// ReplayPreflightResp 回放前精准风险预检响应 DTO（提示风险，不误杀合法局部重放）
type ReplayPreflightResp struct {
	SessionID          uint64                          `json:"session_id"`
	HasHighRisk        bool                            `json:"has_high_risk"`
	Warnings           []ReplayPreflightWarning        `json:"warnings"`
	FilteredSyncEgress []agentproto.FilteredNoiseEntry `json:"filtered_sync_egress"`
	InfraMockCount     int                             `json:"infra_mock_count"`
	StatefulReplayNote string                          `json:"stateful_replay_note"`
	EventChannelReady  *bool                           `json:"event_channel_ready,omitempty"`
	StatefulBindings   []string                        `json:"stateful_bindings,omitempty"`
}

const defaultStatefulReplayNote = "提示：单进程 Mock 仅隔离下游 CROS RPC，不隔离被测进程自身的内存状态机与内部副作用，严禁指向生产或共享活体进程；若接口依赖共享内存（如 PSSAF）等非 RPC 进程间异步推送，单进程网络层 Mock 无法触发回调，即使串行整链重放也会超时。"

// PreflightSessionReplay 执行基于录制摘要与静态依赖的回放前精准风险预检
func (s *ReplayScheduler) PreflightSessionReplay(
	ctx context.Context,
	productID, sessionID, sourceProcessID, targetProcessID uint64,
	userID uint,
	isAdmin bool,
) (*ReplayPreflightResp, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("503 Service Unavailable: 数据库未就绪")
	}
	var session models.RecordingSession
	q := s.db.WithContext(ctx).Where("id = ?", sessionID)
	if productID > 0 {
		q = q.Where("product_id = ?", productID)
	}
	if err := q.First(&session).Error; err != nil {
		return nil, errors.New("404 Not Found: 录制批次不存在")
	}
	if session.Scope == models.ScopePrivate && session.OwnerID != userID && !isAdmin {
		return nil, ErrForbiddenPrivateSession
	}

	resp := &ReplayPreflightResp{
		SessionID:          session.ID,
		Warnings:           []ReplayPreflightWarning{},
		FilteredSyncEgress: []agentproto.FilteredNoiseEntry{},
		StatefulReplayNote: defaultStatefulReplayNote,
	}

	// 1. 解析录制停录时落库的噪音过滤摘要，精确定位“同步 EGRESS 被丢弃”的高危缺口
	warnedSyncSvcs := make(map[string]bool)
	if len(session.FilteredNoiseSummary) > 0 {
		var entries []agentproto.FilteredNoiseEntry
		if err := json.Unmarshal(session.FilteredNoiseSummary, &entries); err == nil {
			for _, entry := range entries {
				if strings.EqualFold(entry.Direction, "EGRESS") && !strings.EqualFold(entry.ReqType, "ONEWAY") {
					resp.FilteredSyncEgress = append(resp.FilteredSyncEgress, entry)
					resp.HasHighRisk = true
					warnedSyncSvcs[strings.ToLower(strings.TrimSpace(entry.ServiceName))] = true
					opLabel := entry.Operation
					if opLabel == "" {
						opLabel = "*"
					}
					resp.Warnings = append(resp.Warnings, ReplayPreflightWarning{
						Code:        "FILTERED_SYNC_EGRESS",
						Severity:    "HIGH",
						ServiceName: entry.ServiceName,
						Operation:   entry.Operation,
						Count:       entry.Count,
						Message: fmt.Sprintf(
							"录制期源头噪音过滤丢弃了 %d 帧同步出站调用 %s:%s，回放将缺失该依赖的 Mock 规则（可能触发 MOCK_MISS）；建议关闭噪音过滤或从规则移除该服务后重新录制。",
							entry.Count, entry.ServiceName, opLabel,
						),
					})
				}
			}
		}
	}

	// 2. 结合目标/源进程 ArchProcess 静态依赖 ∩ 本批次噪音规则，补充历史未上报摘要批次的风险告警
	var rules []string
	if session.NoiseFilterEnabled && len(session.NoiseExcludeRules) > 0 {
		_ = json.Unmarshal(session.NoiseExcludeRules, &rules)
	}
	if len(rules) > 0 {
		archProcID := s.resolvePreflightArchProcessID(ctx, &session, sourceProcessID, targetProcessID)
		if archProcID > 0 {
			depSvcNames := s.loadArchProcessStaticDependencyServices(ctx, session.ProductID, archProcID)
			if len(depSvcNames) > 0 {
				matcher := agentproto.NewNoiseMatcher(rules)
				recordedEgressSvcs := s.loadSessionUsableEgressServices(ctx, session.ID)
				for _, svcName := range depSvcNames {
					key := strings.ToLower(strings.TrimSpace(svcName))
					if key == "" || warnedSyncSvcs[key] {
						continue
					}
					if !matcher.Match(svcName, "") {
						continue
					}
					if recordedEgressSvcs[key] {
						continue
					}
					resp.HasHighRisk = true
					warnedSyncSvcs[key] = true
					resp.Warnings = append(resp.Warnings, ReplayPreflightWarning{
						Code:        "STATIC_DEP_FILTERED_BY_NOISE",
						Severity:    "HIGH",
						ServiceName: svcName,
						Message: fmt.Sprintf(
							"静态架构依赖 %s 命中了本录制批次的噪音过滤规则且会话内无可用 EGRESS 记录；若被测调用链走同步调用该服务，回放将触发 MOCK_MISS。",
							svcName,
						),
					})
				}
			}
		}
	}

	// 3. 查询本产品启用的基础设施公共兜底 Mock 数量
	effProdID := uint(productID)
	if effProdID == 0 {
		effProdID = session.ProductID
	}
	if s.db.Migrator().HasTable(&models.InfraMockFixture{}) {
		var infraCnt int64
		if err := s.db.WithContext(ctx).Model(&models.InfraMockFixture{}).
			Where("product_id = ? AND enabled = ?", effProdID, true).
			Count(&infraCnt).Error; err == nil {
			resp.InfraMockCount = int(infraCnt)
		}
	}

	// 4. 检查契约事件通道就绪状态与已绑定的有状态事件规则 (ADR-42)
	var effVerID uint
	var pendingPID bool
	if targetProcessID > 0 {
		var proc models.Process
		if err := s.db.WithContext(ctx).Preload("Agent").Preload("ArchProcess").Where("id = ?", targetProcessID).First(&proc).Error; err == nil && proc.Agent != nil {
			if proc.Agent.ProductID != effProdID {
				return nil, errors.New("404 Not Found: 目标进程不存在")
			}
			if proc.Agent.Scope == models.ScopePrivate && (proc.Agent.OwnerID == nil || *proc.Agent.OwnerID != userID) && !isAdmin {
				return nil, ErrForbiddenPrivateAgent
			}
			st, probeErr := s.ProbeTenant(ctx, proc.Agent, proc.ResolvedPID)
			pendingPID = (proc.ResolvedPID == 0 || st.exited) && canResolveEventPID(&proc)
			ready := probeErr == nil && st.Ready
			resp.EventChannelReady = &ready
			if snap, sErr := session.AgentContract(proc.AgentID); sErr == nil && snap.VersionID > 0 {
				effVerID = snap.VersionID
			} else {
				effVerID = s.resolveEffectiveEventVersionID(effProdID, 0, &proc)
			}
		}
	}
	if effVerID == 0 && sourceProcessID > 0 {
		var srcProc models.Process
		if err := s.db.WithContext(ctx).Preload("Agent").Where("id = ?", sourceProcessID).First(&srcProc).Error; err == nil {
			if snap, sErr := session.AgentContract(srcProc.AgentID); sErr == nil && snap.VersionID > 0 {
				effVerID = snap.VersionID
			} else {
				effVerID = s.resolveEffectiveEventVersionID(effProdID, 0, &srcProc)
			}
		}
	}
	if effVerID == 0 {
		if defVer, vErr := models.ResolveProductVersion(s.db.WithContext(ctx), effProdID, 0, false); vErr == nil {
			effVerID = defVer.ID
		}
	}
	bindings, bErr := models.EffectiveEventBindings(s.db.WithContext(ctx), effProdID, effVerID)
	if bErr != nil {
		return nil, bErr
	}
	seenStateful := make(map[string]bool)
	for _, b := range bindings {
		if !b.Enabled || !b.Stateful {
			continue
		}
		entryOpLabel := b.EntryOperation
		if entryOpLabel == "" {
			entryOpLabel = "(未配置入口)"
		}
		label := fmt.Sprintf("%s (%s)", entryOpLabel, b.Topic)
		if !seenStateful[label] {
			seenStateful[label] = true
			resp.StatefulBindings = append(resp.StatefulBindings, label)
		}
	}
	archProcID := s.resolvePreflightArchProcessID(ctx, &session, sourceProcessID, targetProcessID)
	if hasApplicableActionResultBinding(bindings, archProcID) {
		discovered, dErr := callgraph.DiscoverSessionActionResultEntryOps(s.db.WithContext(ctx), effProdID, session.ID, sourceProcessID)
		if dErr == nil {
			for _, item := range discovered {
				matched := false
				for _, b := range bindings {
					if b.Enabled && b.Stateful && b.MatchesEntry(item.Record, archProcID) {
						matched = true
						break
					}
				}
				if !matched {
					resp.HasHighRisk = true
					resp.Warnings = append(resp.Warnings, ReplayPreflightWarning{
						Code:        "UNBOUND_STATEFUL_ENTRY_OPERATION",
						Severity:    "HIGH",
						ServiceName: item.ServiceName,
						Operation:   item.Operation,
						Message: fmt.Sprintf(
							"本批次入口 %s.%s 包含 SCGetActionResultA 异步结果查询，但未命中任何启用的事件绑定，重放时将缺少事件注入计划并超时；请先在契约事件绑定中将该入口方法加入 entry_operation。",
							item.ServiceName, item.Operation,
						),
					})
				}
			}
		}
	}
	if len(resp.StatefulBindings) > 0 && resp.EventChannelReady != nil && !*resp.EventChannelReady {
		warning := ReplayPreflightWarning{
			Code:     ErrCodeEventInjectionAgentNotReady,
			Severity: "HIGH",
			Message:  "暂时无法确认目标租户的事件通道就绪，请检查目标进程和该租户的 Broker。",
		}
		if pendingPID {
			warning.Severity = "MEDIUM"
			warning.Message = "目标 PID 已退出或已清空。新事件任务通过授权后，会尝试在同一端点找回唯一匹配进程并核对租户 UID。"
		}
		resp.Warnings = append(resp.Warnings, warning)
	}

	return resp, nil
}

func (s *ReplayScheduler) resolvePreflightArchProcessID(
	ctx context.Context,
	session *models.RecordingSession,
	sourceProcessID, targetProcessID uint64,
) uint64 {
	for _, pid := range []uint64{targetProcessID, sourceProcessID} {
		if pid == 0 {
			continue
		}
		var proc models.Process
		if err := s.db.WithContext(ctx).Select("id, arch_process_id").Where("id = ?", pid).First(&proc).Error; err == nil && proc.ArchProcessID > 0 {
			return proc.ArchProcessID
		}
	}
	if session != nil && len(session.ProcessSnapshots) > 0 {
		var snaps []models.ProcessSnapshotItem
		if err := json.Unmarshal(session.ProcessSnapshots, &snaps); err == nil {
			for _, sn := range snaps {
				if (sourceProcessID == 0 || sn.ProcessID == sourceProcessID) && sn.ArchProcessID > 0 {
					return sn.ArchProcessID
				}
			}
		}
	}
	return 0
}

func (s *ReplayScheduler) loadArchProcessStaticDependencyServices(ctx context.Context, productID uint, archProcID uint64) []string {
	var bindings []models.ModuleProcessBinding
	if err := s.db.WithContext(ctx).Where("arch_process_id = ?", archProcID).Find(&bindings).Error; err != nil || len(bindings) == 0 {
		return nil
	}
	modIDs := make([]uint, 0, len(bindings))
	for _, b := range bindings {
		modIDs = append(modIDs, b.ModuleElementID)
	}
	var deps []models.ModuleDependency
	q := s.db.WithContext(ctx).Preload("Service").Preload("Contract").Where("consumer_element_id IN ?", modIDs)
	if productID > 0 {
		q = q.Where("product_id = ?", productID)
	}
	if err := q.Find(&deps).Error; err != nil {
		return nil
	}
	seen := make(map[string]struct{})
	var out []string
	add := func(name string) {
		trimmed := strings.TrimSpace(name)
		if trimmed == "" {
			return
		}
		key := strings.ToLower(trimmed)
		if _, ok := seen[key]; !ok {
			seen[key] = struct{}{}
			out = append(out, trimmed)
		}
	}
	for _, d := range deps {
		if d.Service != nil {
			add(d.Service.ServiceName)
			add(d.Service.ProtoServiceName)
		}
		if d.Contract != nil {
			add(d.Contract.ServiceName)
		}
	}
	return out
}

func (s *ReplayScheduler) loadSessionUsableEgressServices(ctx context.Context, sessionID uint64) map[string]bool {
	res := make(map[string]bool)
	var svcs []string
	if err := s.db.WithContext(ctx).Model(&models.RpcRecord{}).
		Where("session_id = ? AND direction = ? AND is_truncated = ? AND exchange_type != ?", sessionID, models.RpcDirEgress, false, "REQ_ONLY").
		Distinct("service_name").
		Pluck("service_name", &svcs).Error; err == nil {
		for _, svc := range svcs {
			if k := strings.ToLower(strings.TrimSpace(svc)); k != "" {
				res[k] = true
			}
		}
	}
	return res
}

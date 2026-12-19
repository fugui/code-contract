package diff

import (
	"context"
	"net/http"
	"net/url"
	"strings"

	"code-contract/internal/server/discovery"
	"code-contract/models"
	"code-contract/pkg/agentproto"
)

func canResolveEventPID(p *models.Process) bool {
	return strings.TrimSpace(p.CSGEndpoint) != "" &&
		p.ProbeDesiredState != models.ProbeDesiredStateDisarmed && p.ProbeStatus != models.ProbeStatusDisarmed &&
		p.ProbeStatus != models.ProbeStatusNeedReconnect && !p.NeedReconnect &&
		(p.EffectiveListenPort > 0 || strings.TrimSpace(p.EffectiveCmdPattern()) != "")
}

// 新任务只解析候选。取得租约后只能复核已固定的 PID，不能替换目标。
func (s *ReplayScheduler) resolveEventTenant(ctx context.Context, p *models.Process, pinnedPID *uint32) (TenantStatus, error) {
	if pinnedPID != nil {
		return s.ProbeTenant(ctx, p.Agent, *pinnedPID)
	}
	if p.ResolvedPID != 0 {
		st, err := s.ProbeTenant(ctx, p.Agent, p.ResolvedPID)
		if !st.exited {
			return st, err
		}
	}
	if !canResolveEventPID(p) {
		return TenantStatus{}, tenantUnavailable()
	}
	ep := strings.TrimSpace(p.CSGEndpoint)
	resp, err := s.eventAgentGet(ctx, p.Agent, "/agent/v1/processes/discover?csg_addr="+url.QueryEscape(ep))
	if err != nil {
		return TenantStatus{}, tenantUnavailable()
	}
	defer resp.Body.Close()
	var result struct {
		Items []agentproto.DiscoveredProcess `json:"items"`
	}
	if resp.StatusCode != http.StatusOK || !decodeEventResponse(resp.Body, &result) {
		return TenantStatus{}, tenantUnavailable()
	}

	// 发现接口可能回退到整机扫描，查询参数不能证明候选所属的端点。
	pattern, port := strings.TrimSpace(p.EffectiveCmdPattern()), p.EffectiveListenPort
	var pid uint32
	for _, dp := range result.Items {
		if dp.PID == 0 || dp.PID == p.ResolvedPID || strings.TrimSpace(dp.CSGEndpoint) != ep ||
			port != 0 && int(dp.ListenPort) != port ||
			pattern != "" && !discovery.MatchCmdPattern(pattern, dp.Cmdline, dp.ExeName) ||
			!agentproto.MatchPathPrefix(p.EffectiveRootPath(), dp.ExePath, dp.WorkDir, dp.Cmdline) {
			continue
		}
		if pid != 0 && pid != dp.PID {
			return TenantStatus{}, tenantUnavailable()
		}
		pid = dp.PID
	}
	if pid == 0 {
		return TenantStatus{}, tenantUnavailable()
	}
	return s.ProbeTenant(ctx, p.Agent, pid)
}

// 复核完成后以预检时的进程快照为条件，避免覆盖排队或自检期间的探活结果。
func (s *ReplayScheduler) commitEventPID(ctx context.Context, p *models.Process, pid uint32) error {
	if pid == p.ResolvedPID {
		return nil
	}
	res := s.db.WithContext(ctx).Model(&models.Process{}).
		Where("id=? AND agent_id=? AND arch_process_id=? AND csg_endpoint=?", p.ID, p.AgentID, p.ArchProcessID, p.CSGEndpoint).
		Where("resolved_p_id=? AND resolved_uid IS NOT DISTINCT FROM ?", p.ResolvedPID, p.ResolvedUID).
		Where("probe_desired_state=? AND probe_status=? AND need_reconnect=?", p.ProbeDesiredState, p.ProbeStatus, p.NeedReconnect).
		Where("effective_listen_port=? AND override_cmd_pattern=? AND observed_exe_path=?", p.EffectiveListenPort, p.OverrideCmdPattern, p.ObservedExePath).
		Update("resolved_p_id", pid)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return invalidChain("事件目标进程已变化，请重新探活并预检")
	}
	p.ResolvedPID = pid
	return nil
}

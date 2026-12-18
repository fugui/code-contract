package diff

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"

	"code-contract/models"
	"code-contract/pkg/agentproto"
)

// refreshRestartedTargetPID 仅在新任务创建且原 PID 已退出时尝试按同端点唯一重新解析新 PID（ADR-44 §2.3 / §4）。
// 绝不在排队后 verifyReplayScope 中调用，也不改写 ResolvedUID，后续仍由 authorizeEvents 严格核对策略与 UID。
func (s *ReplayScheduler) refreshRestartedTargetPID(ctx context.Context, p *models.Process) error {
	if p == nil || p.Agent == nil || strings.TrimSpace(p.Agent.Endpoint) == "" || strings.TrimSpace(p.CSGEndpoint) == "" {
		return tenantUnavailable()
	}
	oldPID := p.ResolvedPID
	if oldPID != 0 {
		if _, err := s.ProbeTenant(ctx, p.Agent, oldPID); err == nil {
			return nil
		}
	}

	if s.db != nil && p.ID > 0 {
		var latest models.Process
		if err := s.db.WithContext(ctx).Select("id", "resolved_p_id").First(&latest, p.ID).Error; err == nil && latest.ResolvedPID > 0 && latest.ResolvedPID != oldPID {
			if _, pErr := s.ProbeTenant(ctx, p.Agent, latest.ResolvedPID); pErr == nil {
				p.ResolvedPID = latest.ResolvedPID
				return nil
			}
		}
	}

	httpCli := s.httpClient
	if httpCli == nil {
		httpCli = &http.Client{Timeout: 5 * time.Second}
	}
	targetEP := strings.TrimSpace(p.CSGEndpoint)
	discoverURL := strings.TrimRight(p.Agent.Endpoint, "/") + "/agent/v1/processes/discover?csg_addr=" + url.QueryEscape(targetEP)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, discoverURL, nil)
	if err != nil {
		return &EventInjectionValidationError{
			HTTPStatus: http.StatusUnprocessableEntity,
			Code:       ErrCodeEventInjectionAgentNotReady,
			Message:    "目标进程已重启且无法唯一确认新进程，请重新探活",
		}
	}
	if p.Agent.ClaimCode != "" {
		req.Header.Set(agentproto.HeaderClaimCode, p.Agent.ClaimCode)
	}
	resp, err := httpCli.Do(req)
	if err != nil {
		return &EventInjectionValidationError{
			HTTPStatus: http.StatusUnprocessableEntity,
			Code:       ErrCodeEventInjectionAgentNotReady,
			Message:    "目标进程已重启且无法唯一确认新进程，请重新探活",
		}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return &EventInjectionValidationError{
			HTTPStatus: http.StatusUnprocessableEntity,
			Code:       ErrCodeEventInjectionAgentNotReady,
			Message:    "目标进程已重启且无法唯一确认新进程，请重新探活",
		}
	}
	var payload struct {
		Items []agentproto.DiscoveredProcess `json:"items"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return &EventInjectionValidationError{
			HTTPStatus: http.StatusUnprocessableEntity,
			Code:       ErrCodeEventInjectionAgentNotReady,
			Message:    "目标进程已重启且无法唯一确认新进程，请重新探活",
		}
	}

	targetPattern := strings.TrimSpace(p.EffectiveCmdPattern())
	targetPort := p.EffectiveListenPort
	seen := make(map[uint32]bool)
	var matched []uint32
	for _, dp := range payload.Items {
		if dp.PID == 0 {
			continue
		}
		if dpEP := strings.TrimSpace(dp.CSGEndpoint); dpEP != "" && dpEP != targetEP {
			continue
		}
		portMatch := targetPort > 0 && dp.ListenPort == uint16(targetPort)
		cmdMatch := targetPattern != "" && (strings.Contains(dp.Cmdline, targetPattern) || strings.Contains(dp.ExeName, targetPattern))
		if portMatch || cmdMatch {
			if !seen[dp.PID] {
				seen[dp.PID] = true
				matched = append(matched, dp.PID)
			}
		}
	}
	if len(matched) != 1 {
		return &EventInjectionValidationError{
			HTTPStatus: http.StatusUnprocessableEntity,
			Code:       ErrCodeEventInjectionAgentNotReady,
			Message:    "目标进程已重启且无法唯一确认新进程，请重新探活",
		}
	}

	newPID := matched[0]
	if _, err := s.ProbeTenant(ctx, p.Agent, newPID); err != nil {
		return err
	}
	if s.db != nil && p.ID > 0 {
		res := s.db.WithContext(ctx).Model(&models.Process{}).
			Where("id = ? AND resolved_p_id = ?", p.ID, oldPID).
			Update("resolved_p_id", newPID)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return invalidChain("事件目标进程已变化，请重新探活并预检")
		}
	}
	p.ResolvedPID = newPID
	return nil
}

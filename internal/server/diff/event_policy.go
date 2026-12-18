package diff

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"code-contract/models"
	"code-contract/pkg/agentproto"
)

type TenantStatus struct {
	PID   uint32  `json:"resolved_pid"`
	UID   *uint32 `json:"resolved_uid"`
	Ready bool    `json:"inject_ready"`
}

func tenantUnavailable() error {
	return &EventInjectionValidationError{HTTPStatus: 422, Code: ErrCodeEventInjectionAgentNotReady, Message: "无法确认目标进程身份，请在 Agent 与进程中重新探活"}
}

func uidMismatch() error {
	return &EventInjectionValidationError{HTTPStatus: 403, Code: ErrCodeEventInjectionUIDMismatch, Message: "租户 UID 已变化，请重新探活并由管理员核实端点策略"}
}

// ProbeTenant 不接受只返回 UID 的旧自检结果，避免指定进程退出后误用默认租户。
func (s *ReplayScheduler) ProbeTenant(ctx context.Context, a *models.Agent, pid uint32) (TenantStatus, error) {
	var st TenantStatus
	if pid == 0 || a == nil || a.Endpoint == "" {
		return st, tenantUnavailable()
	}
	addr := fmt.Sprintf("%s/agent/v1/event-channel/status?pid=%d", strings.TrimRight(a.Endpoint, "/"), pid)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, addr, nil)
	if err != nil {
		return st, tenantUnavailable()
	}
	if a.ClaimCode != "" {
		req.Header.Set(agentproto.HeaderClaimCode, a.ClaimCode)
	}
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return st, tenantUnavailable()
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || json.NewDecoder(resp.Body).Decode(&st) != nil || st.UID == nil || st.PID != pid {
		return TenantStatus{}, tenantUnavailable()
	}
	return st, nil
}

func (s *ReplayScheduler) authorizeEvents(ctx context.Context, p *models.Process, user uint, ci bool, plans []agentproto.EventInjectionPlan, bindings []models.ContractEventBinding) (EventInjectionAuthMetadata, error) {
	a := p.Agent
	meta := EventInjectionAuthMetadata{Endpoint: p.CSGEndpoint, CI: ci, Fingerprint: models.ComputeEventPlanFingerprint(plans)}
	if a == nil || a.ID != p.AgentID || strings.TrimSpace(p.CSGEndpoint) == "" {
		return meta, tenantUnavailable()
	}
	if a.Scope == models.ScopeShared {
		var policy models.AgentEventPolicy
		if err := s.db.WithContext(ctx).Where("product_id=? AND agent_id=? AND csg_endpoint=?", a.ProductID, a.ID, p.CSGEndpoint).Limit(1).Find(&policy).Error; err != nil {
			return meta, err
		}
		if !policy.Allows(ci) {
			reason := "此环境未开启事件注入，请改选已启用的测试环境"
			if policy.Mode == models.EventPolicyManual {
				reason = "此环境仅允许手工重放，请改选允许 CI 的测试环境"
			}
			return meta, &EventInjectionValidationError{HTTPStatus: 403, Code: ErrCodeEventInjectionSharedForbidden, Message: reason}
		}
		meta.Mode, meta.PolicyID, meta.ExpectedUID = policy.Mode, policy.ID, policy.BoundTenantUID
		for _, plan := range plans {
			if !slices.ContainsFunc(bindings, func(b models.ContractEventBinding) bool {
				return b.Enabled && b.ID != 0 && b.Topic == plan.Topic && !b.EntryConflict() && b.PublisherProcessID != nil && *b.PublisherProcessID != 0 && *b.PublisherProcessID == plan.SourcePublisherArchID && b.SubscriberProcessID != nil && *b.SubscriberProcessID == p.ArchProcessID && slices.Contains(plan.SourceBindingIDs, b.ID)
			}) {
				return meta, invalidChain("条目 #%d 的 %s 缺少有效发布者与明确订阅进程的绑定", plan.TargetRecordID, plan.Topic)
			}
		}
	} else {
		if ci || a.Scope != models.ScopePrivate || a.OwnerID == nil || user == 0 || *a.OwnerID != user {
			return meta, ErrForbiddenPrivateAgent
		}
		meta.Mode, meta.ExpectedUID = models.ScopePrivate, p.ResolvedUID
	}
	st, err := s.ProbeTenant(ctx, a, p.ResolvedPID)
	if err != nil {
		return meta, err
	}
	if meta.ExpectedUID == nil || *meta.ExpectedUID != *st.UID || p.ResolvedUID != nil && *p.ResolvedUID != *st.UID {
		return meta, uidMismatch()
	}
	if !st.Ready {
		return meta, &EventInjectionValidationError{HTTPStatus: 422, Code: ErrCodeEventInjectionAgentNotReady, Message: "目标租户事件通道未就绪，请检查该租户的 Broker 或改选环境"}
	}
	return meta, nil
}

// ConsumptionIssue 逐条核对事件注入与消费证据后发现的缺口明细（ADR-44 §3）
type ConsumptionIssue struct {
	RecordID           uint64
	Topic              string
	PlanIdempotencyKey string
	Status             string
	Attempts           int
	EventRecordID      uint64
	InjectedActionID   *int32
	ErrorMessage       string
}

// ConsumptionIssues 按计划逐项核对事件消费轨迹，返回缺失、重复或未确认消费的事件明细。
func ConsumptionIssues(plans []agentproto.EventInjectionPlan, traces []agentproto.EventTraceEntry) []ConsumptionIssue {
	if len(plans) == 0 {
		return nil
	}
	byKey := map[string]agentproto.EventTraceEntry{}
	for _, tr := range traces {
		if _, ok := byKey[tr.PlanIdempotencyKey]; ok {
			return []ConsumptionIssue{{
				RecordID:           tr.RecordID,
				Topic:              tr.Topic,
				PlanIdempotencyKey: tr.PlanIdempotencyKey,
				Status:             "duplicate",
				Attempts:           tr.Attempts,
				EventRecordID:      tr.EventRecordID,
				InjectedActionID:   tr.InjectedActionID,
				ErrorMessage:       "事件消费轨迹重复，请查看执行明细",
			}}
		}
		byKey[tr.PlanIdempotencyKey] = tr
	}
	var issues []ConsumptionIssue
	for _, plan := range plans {
		var planEvtID uint64
		if plan.EventRecordID != nil {
			planEvtID = *plan.EventRecordID
		}
		tr, ok := byKey[plan.IdempotencyKey]
		if !ok || plan.IdempotencyKey == "" {
			issues = append(issues, ConsumptionIssue{
				RecordID:           plan.TargetRecordID,
				Topic:              plan.Topic,
				PlanIdempotencyKey: plan.IdempotencyKey,
				Status:             "missing",
				EventRecordID:      planEvtID,
				ErrorMessage:       "缺少事件消费轨迹",
			})
			continue
		}
		if tr.Status != agentproto.EventTraceStatusConsumed || tr.RecordID != plan.TargetRecordID || tr.Topic != plan.Topic || tr.PreconditionItemID != plan.PreconditionItemID || (plan.EventRecordID != nil && *plan.EventRecordID != tr.EventRecordID) {
			status := tr.Status
			if status == "" {
				status = "missing"
			}
			evtID := tr.EventRecordID
			if evtID == 0 {
				evtID = planEvtID
			}
			issues = append(issues, ConsumptionIssue{
				RecordID:           plan.TargetRecordID,
				Topic:              plan.Topic,
				PlanIdempotencyKey: plan.IdempotencyKey,
				Status:             status,
				Attempts:           tr.Attempts,
				EventRecordID:      evtID,
				InjectedActionID:   tr.InjectedActionID,
				ErrorMessage:       tr.ErrorMessage,
			})
		}
		delete(byKey, plan.IdempotencyKey)
	}
	return issues
}

func consumptionFailure(plans []agentproto.EventInjectionPlan, traces []agentproto.EventTraceEntry) string {
	issues := ConsumptionIssues(plans, traces)
	if len(issues) == 0 {
		return ""
	}
	if issues[0].Status == "duplicate" {
		return "事件消费轨迹重复，请查看执行明细"
	}
	return fmt.Sprintf("条目 #%d 的事件 %s (%s) 未确认消费，请查看执行明细", issues[0].RecordID, issues[0].Topic, issues[0].PlanIdempotencyKey)
}

func (s *ReplayScheduler) stampEventPlans(ctx context.Context, t *models.ReplayTask, plans []agentproto.EventInjectionPlan) error {
	if len(plans) == 0 {
		return nil
	}
	data, err := json.Marshal(AssignServerIdempotencyKeys(t.ID, plans))
	if err == nil {
		t.EventInjectionPlans = data
		err = s.db.WithContext(ctx).Model(t).Update("event_injection_plans", t.EventInjectionPlans).Error
	}
	if err != nil {
		s.markTaskFailed(t.ID, "保存事件计划失败")
	}
	return err
}

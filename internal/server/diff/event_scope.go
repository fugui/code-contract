package diff

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"time"

	"code-contract/internal/server/hub"
	"code-contract/models"
	"code-contract/pkg/agentproto"
)

// 含注入或显式例外的执行不能依赖 RPC 的评分回退。
func (s *ReplayScheduler) checkEventEndpoint(ctx context.Context, p *models.Process, endpoint string) error {
	endpoint = strings.TrimSpace(endpoint)
	if p.ResolvedUID == nil || strings.TrimSpace(p.CSGEndpoint) == "" || endpoint != "" && endpoint != p.CSGEndpoint {
		return invalidChain("事件目标端点或租户身份缺失或不匹配")
	}
	var matches []models.Process
	if err := s.db.WithContext(ctx).Where("agent_id=? AND arch_process_id=? AND csg_endpoint=?", p.AgentID, p.ArchProcessID, p.CSGEndpoint).Limit(2).Find(&matches).Error; err != nil {
		return err
	}
	if len(matches) != 1 || matches[0].ID != p.ID || matches[0].ResolvedUID == nil || *matches[0].ResolvedUID != *p.ResolvedUID || matches[0].ResolvedPID != p.ResolvedPID {
		return invalidChain("事件目标实例不唯一或身份发生变化")
	}
	return nil
}

// 拿到租约后复核，避免排队期间更改租户、绑定或撤销授权仍可执行。
func (s *ReplayScheduler) verifyReplayScope(ctx context.Context, task *models.ReplayTask, p *models.Process, blind bool, grantType, grantTarget string, bindings []models.ContractEventBinding) (err error) {
	if err = s.verifyLease(ctx, task); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			s.markTaskFailed(task.ID, err.Error())
			_ = hub.ReleaseAgentLeases(context.Background(), s.db, []uint64{task.AgentID}, models.AgentLeaseReplay, task.ID)
		}
	}()
	current, err := models.EffectiveEventBindings(s.db.WithContext(ctx), task.ProductID, task.VersionID)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(current, bindings) {
		return invalidChain("等待租约期间事件绑定发生变化，请重新校验")
	}
	var plans []agentproto.EventInjectionPlan
	if err = json.Unmarshal(task.EventInjectionPlans, &plans); err != nil {
		return err
	}
	if len(plans) == 0 && !blind {
		return nil
	}
	if err = s.checkEventEndpoint(ctx, p, p.CSGEndpoint); err != nil {
		return err
	}
	var a models.Agent
	if err = s.db.WithContext(ctx).Where("id=? AND product_id=?", p.AgentID, task.ProductID).First(&a).Error; err != nil {
		return err
	}
	if a.Scope != p.Agent.Scope || !reflect.DeepEqual(a.OwnerID, p.Agent.OwnerID) || a.Endpoint != p.Agent.Endpoint {
		return invalidChain("目标环境或所有权已变更")
	}
	if len(plans) == 0 {
		return nil
	}
	if !AgentEventChannelInjectReady(&a) {
		return invalidChain("目标事件通道已失效")
	}
	var auth EventInjectionAuthMetadata
	if err = json.Unmarshal(task.EventInjectionAuth, &auth); err != nil {
		return err
	}
	if auth.Mode == "STANDING_GRANT" {
		grants := loadActiveEventInjectionGrants(ctx, s.db, task.ProductID, p.AgentID)
		grant := models.MatchActiveEventInjectionGrant(grants, p.AgentID, grantType, grantTarget, models.ComputeEventPlanFingerprint(plans), time.Now())
		if grant == nil || grant.ID != auth.GrantID {
			return &EventInjectionValidationError{403, ErrCodeEventInjectionSharedForbidden, "注入授权已撤销、过期或指纹不符"}
		}
	}
	return nil
}

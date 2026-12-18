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
	"gorm.io/gorm"
)

// 含注入或显式例外的执行不能依赖 RPC 的评分回退。
func findSuiteProcess(db *gorm.DB, agent, arch uint64, endpoint string, items []models.GoldenSuiteItem, blind bool) (*models.Process, error) {
	for _, it := range items {
		raw := strings.TrimSpace(string(it.EventInjectionSnapshots))
		if raw != "" && raw != "[]" && raw != "null" {
			return uniqueEventProcess(db, agent, arch, endpoint)
		}
	}
	if blind {
		return uniqueEventProcess(db, agent, arch, endpoint)
	}
	return FindTargetProcessForEnv(db, agent, arch, endpoint)
}

func uniqueEventProcess(db *gorm.DB, agent, arch uint64, endpoint string) (*models.Process, error) {
	q := db.Where("agent_id=? AND arch_process_id=?", agent, arch)
	if ep := strings.TrimSpace(endpoint); ep != "" {
		q = q.Where("csg_endpoint=?", ep)
	}
	var matches []models.Process
	if err := q.Preload("ArchProcess").Limit(2).Find(&matches).Error; err != nil {
		return nil, err
	}
	if len(matches) != 1 || strings.TrimSpace(matches[0].CSGEndpoint) == "" || matches[0].ResolvedUID == nil {
		return nil, invalidChain("请指定唯一的事件目标端点并核实租户身份")
	}
	return &matches[0], nil
}

func (s *ReplayScheduler) checkEventEndpoint(ctx context.Context, p *models.Process, endpoint string) error {
	actual, err := uniqueEventProcess(s.db.WithContext(ctx), p.AgentID, p.ArchProcessID, endpoint)
	if err != nil {
		return err
	}
	if p.ResolvedUID == nil || actual.ID != p.ID || actual.CSGEndpoint != p.CSGEndpoint || *actual.ResolvedUID != *p.ResolvedUID || actual.ResolvedPID != p.ResolvedPID {
		return invalidChain("事件目标实例不唯一或身份发生变化")
	}
	return nil
}

// 拿到租约后复核，避免排队期间更改租户、绑定或撤销授权仍可执行。
func (s *ReplayScheduler) verifyReplayScope(ctx context.Context, task *models.ReplayTask, p *models.Process, endpoint string, blind bool, grantType, grantTarget string, bindings []models.ContractEventBinding) (err error) {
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
	if err = s.checkEventEndpoint(ctx, p, endpoint); err != nil {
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
			return &EventInjectionValidationError{HTTPStatus: 403, Code: ErrCodeEventInjectionSharedForbidden, Message: "注入授权已撤销、过期或指纹不符"}
		}
	}
	return nil
}

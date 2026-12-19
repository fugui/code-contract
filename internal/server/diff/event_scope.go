package diff

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"

	"code-contract/internal/server/hub"
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"gorm.io/gorm"
)

func hasSuiteEventPlans(items []models.GoldenSuiteItem) bool {
	for _, it := range items {
		raw := strings.TrimSpace(string(it.EventInjectionSnapshots))
		if raw != "" && raw != "[]" && raw != "null" {
			return true
		}
	}
	return false
}

// 含注入或显式例外的执行不能依赖 RPC 的评分回退。
func findSuiteProcess(db *gorm.DB, agent, arch uint64, endpoint string, items []models.GoldenSuiteItem, blind bool) (*models.Process, error) {
	if blind || hasSuiteEventPlans(items) {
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
	if len(matches) != 1 || strings.TrimSpace(matches[0].CSGEndpoint) == "" {
		return nil, invalidChain("请指定唯一的事件目标端点并重新探活")
	}
	return &matches[0], nil
}

func (s *ReplayScheduler) checkEventEndpoint(ctx context.Context, p *models.Process, endpoint string, hasPlans bool) error {
	if !hasPlans && p.ResolvedPID == 0 {
		return invalidChain("请指定唯一的事件目标端点并重新探活")
	}
	actual, err := uniqueEventProcess(s.db.WithContext(ctx), p.AgentID, p.ArchProcessID, endpoint)
	if err != nil {
		return err
	}
	if actual.ID != p.ID || actual.CSGEndpoint != p.CSGEndpoint || actual.ResolvedPID != p.ResolvedPID ||
		actual.ProbeDesiredState != p.ProbeDesiredState || actual.NeedReconnect != p.NeedReconnect ||
		actual.EffectiveListenPort != p.EffectiveListenPort || actual.EffectiveCmdPattern() != p.EffectiveCmdPattern() ||
		actual.EffectiveRootPath() != p.EffectiveRootPath() {
		return invalidChain("事件目标进程已变化，请重新探活并预检")
	}
	if !reflect.DeepEqual(actual.ResolvedUID, p.ResolvedUID) {
		return uidMismatch()
	}
	return nil
}

// 拿到租约后复核，避免排队期间更改租户、绑定或撤销授权仍可执行。
func (s *ReplayScheduler) verifyReplayScope(ctx context.Context, task *models.ReplayTask, p *models.Process, endpoint string, blind bool, bindings []models.ContractEventBinding, entries []models.RpcRecord) (err error) {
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
	// 仅复核本次入口，新增必需绑定同样阻断。其他服务调整不影响纯 RPC。
	relevant := func(all []models.ContractEventBinding) []models.ContractEventBinding {
		var out []models.ContractEventBinding
		for _, b := range all {
			for _, entry := range entries {
				if b.MatchesEntry(entry, p.ArchProcessID) {
					out = append(out, b)
					break
				}
			}
		}
		return out
	}
	if !reflect.DeepEqual(relevant(current), relevant(bindings)) {
		return invalidChain("等待租约期间事件绑定发生变化，请重新校验")
	}
	var plans []agentproto.EventInjectionPlan
	if len(task.EventInjectionPlans) > 0 {
		if err = json.Unmarshal(task.EventInjectionPlans, &plans); err != nil {
			return err
		}
	}
	if len(plans) == 0 && !blind {
		return nil
	}
	if err = s.checkEventEndpoint(ctx, p, endpoint, len(plans) > 0); err != nil {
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
	p.Agent = &a
	var auth EventInjectionAuthMetadata
	if err = json.Unmarshal(task.EventInjectionAuth, &auth); err != nil {
		return err
	}
	fresh, err := s.authorizeEvents(ctx, p, task.OwnerID, auth.CI, plans, current, &auth.TargetPID)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(auth.ExpectedUID, fresh.ExpectedUID) {
		return uidMismatch()
	}
	if auth.Fingerprint != fresh.Fingerprint || auth.Endpoint != fresh.Endpoint || auth.PolicyID != fresh.PolicyID {
		return invalidChain("等待租约期间目标或计划变化，请重新预检")
	}
	return s.commitEventPID(ctx, p, fresh.TargetPID)
}

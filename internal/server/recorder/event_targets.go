package recorder

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"code-contract/internal/server/decoder"
	"code-contract/models"
	"code-contract/pkg/agentproto"
)

func eventWarning(pid uint64, topic, msg string) agentproto.ProcessDiagStatus {
	return agentproto.ProcessDiagStatus{ProcessID: pid, Status: "EVENT_SKIPPED", Message: strings.TrimSpace(topic + " " + msg)}
}

// eventTargets 不改变 RPC 选择。多 PID 时 Agent 再以完整启动参数确认唯一实例。
func eventTargets(agent *models.Agent, selected, candidates []models.Process, bindings []models.ContractEventBinding, excluded []uint64) ([]agentproto.EventTarget, []agentproto.ProcessDiagStatus) {
	out := []agentproto.EventTarget{}
	var diag []agentproto.ProcessDiagStatus
	var capability agentproto.ContractEventCapability
	capable := json.Unmarshal(agent.EventChannelCapability, &capability) == nil && capability.Supported && capability.TargetFilter
	if len(bindings) == 0 {
		return out, []agentproto.ProcessDiagStatus{eventWarning(0, "", "当前版本没有启用的事件绑定")}
	}
	type key struct{ process, binding uint64 }
	seen := map[key]bool{}
	for _, b := range bindings {
		if !b.Enabled {
			continue
		}
		for _, src := range selected {
			if src.AgentID != agent.ID {
				continue
			}
			direct := b.PublisherProcessID != nil && src.ArchProcessID == *b.PublisherProcessID
			if !direct && (b.SubscriberProcessID == nil || src.ArchProcessID != *b.SubscriberProcessID) {
				continue
			}
			skip := func(msg string) { diag = append(diag, eventWarning(src.ID, b.Topic, msg)) }
			if b.EntryConflict() {
				skip("入口服务与订阅者声明矛盾，请核实归属")
				continue
			}
			if slices.Contains(excluded, b.ID) {
				skip("用户取消事件采集")
				continue
			}
			if !capable {
				skip("Agent 不支持按发布者隔离，请升级并刷新握手")
				continue
			}
			if b.PublisherProcessID == nil || strings.TrimSpace(src.CSGEndpoint) == "" || src.ResolvedUID == nil {
				skip("发布者、端点或 UID 未确认")
				continue
			}
			var pub *models.Process
			for i := range candidates {
				p := &candidates[i]
				if p.AgentID == agent.ID && p.CSGEndpoint == src.CSGEndpoint && p.ArchProcessID == *b.PublisherProcessID {
					if pub != nil {
						pub = nil
						break
					}
					pub = p
				}
			}
			if pub == nil || pub.ResolvedUID == nil || *pub.ResolvedUID != *src.ResolvedUID || pub.ProbeDesiredState != "ARMED" {
				skip("同租户发布者未就绪或身份不唯一")
				continue
			}
			k := key{pub.ID, b.ID}
			if seen[k] {
				continue
			}
			seen[k] = true
			var pids []uint32
			if len(pub.ObservedPIDs) > 0 && json.Unmarshal(pub.ObservedPIDs, &pids) != nil {
				skip("PID 清单无效")
				continue
			}
			pids = append(pids, pub.ResolvedPID)
			slices.Sort(pids)
			pids = slices.Compact(pids)
			if len(pids) > 0 && pids[0] == 0 {
				pids = pids[1:]
			}
			if len(pids) == 0 || len(pids) > 1 && b.PublisherArg == "" {
				skip("缺少 PID 或控制器角色参数")
				continue
			}
			source := "auto_publisher_heal"
			if slices.ContainsFunc(selected, func(p models.Process) bool { return p.ID == pub.ID }) {
				source = "selected_publisher"
			}
			out = append(out, agentproto.EventTarget{ProcessID: pub.ID, ArchProcessID: pub.ArchProcessID, ProcessName: pub.Name, Endpoint: pub.CSGEndpoint, PIDs: pids, ExpectedUID: pub.ResolvedUID, Source: source, Topics: []string{b.Topic}, BindingIDs: map[string][]uint64{b.Topic: {b.ID}}, PublisherArg: b.PublisherArg, CmdPattern: pub.EffectiveCmdPattern(), RootPath: pub.EffectiveRootPath()})
		}
	}
	if len(out) == 0 && len(diag) == 0 {
		diag = append(diag, eventWarning(0, "", "所选进程无匹配的事件绑定，请核实订阅方"))
	}
	return out, diag
}

func (o *Orchestrator) resolveSessionEventTargets(ctx context.Context, a *models.Agent, version uint, selected []models.Process, excluded []uint64) ([]agentproto.EventTarget, []agentproto.ProcessDiagStatus) {
	db := o.db.WithContext(ctx)
	bindings, err := models.EffectiveEventBindings(db, a.ProductID, version)
	var pubs []models.Process
	if err == nil {
		err = db.Preload("ArchProcess").Where("agent_id=?", a.ID).Find(&pubs).Error
	}
	if err != nil {
		return []agentproto.EventTarget{}, []agentproto.ProcessDiagStatus{eventWarning(0, "", "查询事件绑定或发布者失败")}
	}
	for i := range pubs {
		pubs[i].FillFromArchProcess()
	}
	return eventTargets(a, selected, pubs, bindings, excluded)
}

// 选择键只在服务端预览和启动时生成，不传给 Agent。
type PreviewTarget struct {
	agentproto.EventTarget
	TargetKey string `json:"target_key"`
}

func eventTargetKey(version uint, t agentproto.EventTarget) string {
	raw, err := json.Marshal(t)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%d-%x", version, sha256.Sum256(raw))
}

func restrictEventTargets(version uint, targets []agentproto.EventTarget, diag []agentproto.ProcessDiagStatus, keys []string) ([]agentproto.EventTarget, []agentproto.ProcessDiagStatus) {
	allowed := make(map[string]bool, len(keys))
	for _, key := range keys {
		if key != "" {
			allowed[key] = true
		}
	}
	kept := []agentproto.EventTarget{}
	for _, t := range targets {
		if allowed[eventTargetKey(version, t)] {
			kept = append(kept, t)
			continue
		}
		diag = append(diag, eventWarning(t.ProcessID, strings.Join(t.Topics, ","), "本次未勾选或发布者身份已变更，请重新预览"))
	}
	return kept, diag
}

type EventPreview struct {
	Targets                   []PreviewTarget                `json:"targets"`
	Diagnostics               []agentproto.ProcessDiagStatus `json:"diagnostics"`
	BlindObservationSupported bool                           `json:"blind_observation_supported"`
}

func (o *Orchestrator) PreviewEventTargets(ctx context.Context, req StartSessionReq, userID uint, admin bool) (EventPreview, error) {
	result := EventPreview{Targets: []PreviewTarget{}, Diagnostics: []agentproto.ProcessDiagStatus{}, BlindObservationSupported: true}
	var procs []models.Process
	if err := o.db.WithContext(ctx).Preload("Agent").Where("id IN ?", req.TargetProcessIDs).Find(&procs).Error; err != nil {
		return result, err
	}
	if len(procs) != len(req.TargetProcessIDs) {
		return result, ErrTargetProcessesEmpty
	}
	groups := map[uint64][]models.Process{}
	for _, p := range procs {
		a := p.Agent
		if a == nil || a.ProductID != req.ProductID || a.Scope == models.ScopePrivate && !admin && (a.OwnerID == nil || *a.OwnerID != userID) {
			return result, ErrForbiddenPrivateAgent
		}
		groups[a.ID] = append(groups[a.ID], p)
	}
	if len(groups) == 0 {
		result.BlindObservationSupported = false
	}
	for _, group := range groups {
		a := group[0].Agent
		var cap agentproto.ContractEventCapability
		if json.Unmarshal(a.EventChannelCapability, &cap) != nil || !cap.BlindObservation {
			result.BlindObservationSupported = false
		}
		v, err := decoder.AgentVersion(o.db.WithContext(ctx), *a, 0)
		if err != nil {
			return result, fmt.Errorf("解析 Agent 版本失败: %w", err)
		}
		targets, diag := o.resolveSessionEventTargets(ctx, a, v.ID, group, nil)
		for _, t := range targets {
			key := eventTargetKey(v.ID, t)
			t.RootPath, t.CmdPattern = "", ""
			result.Targets = append(result.Targets, PreviewTarget{EventTarget: t, TargetKey: key})
		}
		result.Diagnostics = append(result.Diagnostics, diag...)
	}
	return result, nil
}

// 只允许用户看到并保留的绑定。空切片与未指定分开处理，预览后新增的绑定也不会被意外放行。
func restrictEventSelection(targets []agentproto.EventTarget, ds []agentproto.ProcessDiagStatus, ids []uint64) ([]agentproto.EventTarget, []agentproto.ProcessDiagStatus) {
	selected := []agentproto.EventTarget{}
	for _, t := range targets {
		for _, topic := range t.Topics {
			var kept []uint64
			for _, id := range t.BindingIDs[topic] {
				if slices.Contains(ids, id) {
					kept = append(kept, id)
				}
			}
			if len(kept) == 0 {
				ds = append(ds, eventWarning(t.ProcessID, topic, "本次未勾选或预览后绑定已变更"))
				continue
			}
			part := t
			part.Topics = []string{topic}
			part.BindingIDs = map[string][]uint64{topic: kept}
			selected = append(selected, part)
		}
	}
	return selected, ds
}

// buildObservationTargets 仅对明确勾选的被录制进程在显式开启 blind_observation=true 且 Agent 支持盲录时构造观测目标。
// auto_publisher_heal 自动补挂发布者绝不进入此列表 (ADR-46 D1)。
func buildObservationTargets(agent *models.Agent, selected []models.Process, blindEnabled bool) ([]agentproto.ObservationTarget, []agentproto.ProcessDiagStatus) {
	if !blindEnabled || agent == nil || len(selected) == 0 {
		return nil, nil
	}
	var capability agentproto.ContractEventCapability
	if json.Unmarshal(agent.EventChannelCapability, &capability) != nil || !capability.BlindObservation {
		return nil, []agentproto.ProcessDiagStatus{{
			ProcessID: 0,
			Status:    "OBS_DEGRADED",
			Message:   "Agent 未协商 blind_observation 能力，已降级为仅契约模式",
		}}
	}
	out := make([]agentproto.ObservationTarget, 0, len(selected))
	for _, p := range selected {
		if p.AgentID != agent.ID {
			continue
		}
		var pids []uint32
		if len(p.ObservedPIDs) > 0 {
			_ = json.Unmarshal(p.ObservedPIDs, &pids)
		}
		if p.ResolvedPID > 0 {
			pids = append(pids, p.ResolvedPID)
		}
		slices.Sort(pids)
		pids = slices.Compact(pids)
		if len(pids) > 0 && pids[0] == 0 {
			pids = pids[1:]
		}
		if len(pids) == 0 {
			continue
		}
		out = append(out, agentproto.ObservationTarget{
			ProcessID:     p.ID,
			ArchProcessID: p.ArchProcessID,
			ProcessName:   p.Name,
			Endpoint:      p.CSGEndpoint,
			PIDs:          pids,
			ExpectedUID:   p.ResolvedUID,
			AllowPub:      true,
			AllowSub:      true,
			CmdPattern:    p.EffectiveCmdPattern(),
			RootPath:      p.EffectiveRootPath(),
		})
	}
	return out, nil
}

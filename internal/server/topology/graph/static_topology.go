package graph

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"code-contract/internal/server/topology/archsnap"
	"code-contract/models"
	"code-contract/pkg/agentproto"

	"gorm.io/datatypes"
	"gorm.io/gorm"
)

// BuildStaticTopology 编译并聚合静态架构拓扑 (仅包含公共 SHARED 元素)
func BuildStaticTopology(db *gorm.DB, view string, subsystemID *uint64, productID ...uint) (*StaticTopologyDTO, error) {
	if view != TopologyViewLogical && view != TopologyViewPhysical {
		return nil, ErrInvalidTopologyView
	}
	pid := uint(0)
	if len(productID) > 0 {
		pid = productID[0]
	}

	snap, err := archsnap.LoadProductArchSnapshot(db, pid)
	if err != nil {
		return nil, err
	}

	// 仅拉取当前产品公共 SHARED Agent 与其下的公共进程
	var agents []models.Agent
	agQuery := db.Where("scope = ?", models.ScopeShared)
	if pid > 0 {
		agQuery = agQuery.Where("product_id = ?", pid)
	}
	if err := agQuery.Order("id ASC").Find(&agents).Error; err != nil {
		return nil, err
	}

	var processes []models.Process
	procQuery := db.Preload("ArchProcess.Bindings").Joins("JOIN contract_agents ON contract_agents.id = contract_processes.agent_id").
		Where("contract_agents.scope = ?", models.ScopeShared)
	if pid > 0 {
		procQuery = procQuery.Where("contract_agents.product_id = ?", pid)
	}
	if err := procQuery.Order("contract_processes.id ASC").Find(&processes).Error; err != nil {
		return nil, err
	}
	for i := range processes {
		processes[i].FillFromArchProcess()
	}

	archModMap := make(map[uint64][]uint64, len(snap.BindingsByProcID))
	for apID, bindings := range snap.BindingsByProcID {
		for _, b := range bindings {
			archModMap[apID] = append(archModMap[apID], uint64(b.ModuleElementID))
		}
	}
	procModulesMap := make(map[uint64][]uint64) // processID -> []moduleID
	moduleProcMap := make(map[uint64]uint64)    // moduleID -> processID
	for _, p := range processes {
		if mIDs, ok := archModMap[p.ArchProcessID]; ok {
			procModulesMap[p.ID] = append(procModulesMap[p.ID], mIDs...)
			for _, mid := range mIDs {
				moduleProcMap[mid] = p.ID
			}
		}
	}

	var dependencies []models.ModuleDependency
	depQ := db.Preload("Service")
	if pid > 0 {
		depQ = depQ.Where("product_id = ?", pid)
	}
	if err := depQ.Find(&dependencies).Error; err != nil {
		return nil, err
	}

	nodes := make([]StaticTopologyNode, 0)
	edges := make([]StaticTopologyEdge, 0)
	hasExternalNode := false

	// 构建节点（从平台 architecture_elements 读取，支持 module 直挂 subsystem）
	for _, el := range snap.Elements {
		if el.Type == models.ArchElemTypeProduct {
			continue
		}
		if subsystemID != nil {
			sub := snap.SubsystemOf(el.ID)
			if sub == nil || uint64(sub.ID) != *subsystemID {
				continue
			}
		}
		switch el.Type {
		case models.ArchElemTypeSubsystem:
			nodes = append(nodes, StaticTopologyNode{
				ID:       fmt.Sprintf("sub_%d", el.ID),
				NodeType: "SUBSYSTEM",
				EntityID: uint64(el.ID),
				Code:     el.Identifier,
				Name:     el.DisplayName(),
			})
		case models.ArchElemTypeGroup:
			parentNodeID := ""
			if el.ParentID != nil {
				if p, ok := snap.ElementsByID[*el.ParentID]; ok {
					if p.Type == models.ArchElemTypeSubsystem {
						parentNodeID = fmt.Sprintf("sub_%d", p.ID)
					} else if p.Type == models.ArchElemTypeGroup {
						parentNodeID = fmt.Sprintf("grp_%d", p.ID)
					}
				}
			}
			nodes = append(nodes, StaticTopologyNode{
				ID:           fmt.Sprintf("grp_%d", el.ID),
				NodeType:     "FUNCTIONAL_GROUP",
				EntityID:     uint64(el.ID),
				ParentNodeID: parentNodeID,
				Code:         el.Identifier,
				Name:         el.DisplayName(),
				Level:        1,
			})
		case models.ArchElemTypeModule:
			parentNodeID := ""
			if el.ParentID != nil {
				if p, ok := snap.ElementsByID[*el.ParentID]; ok {
					if p.Type == models.ArchElemTypeGroup {
						parentNodeID = fmt.Sprintf("grp_%d", p.ID)
					} else if p.Type == models.ArchElemTypeSubsystem {
						parentNodeID = fmt.Sprintf("sub_%d", p.ID)
					}
				}
			}
			nodes = append(nodes, StaticTopologyNode{
				ID:           fmt.Sprintf("mod_%d", el.ID),
				NodeType:     "MODULE",
				EntityID:     uint64(el.ID),
				ParentNodeID: parentNodeID,
				Code:         el.Identifier,
				Name:         el.DisplayName(),
				ProcessID:    snap.PrimaryArchProcessID(el.ID),
			})
		}
	}

	if view == TopologyViewPhysical {
		for _, a := range agents {
			nodes = append(nodes, StaticTopologyNode{
				ID:       fmt.Sprintf("agt_%d", a.ID),
				NodeType: "AGENT",
				EntityID: a.ID,
				Name:     a.Name,
				Endpoint: a.Endpoint,
			})
		}
		for _, p := range processes {
			nodes = append(nodes, StaticTopologyNode{
				ID:           fmt.Sprintf("proc_%d", p.ID),
				NodeType:     "PROCESS",
				EntityID:     p.ID,
				ParentNodeID: fmt.Sprintf("agt_%d", p.AgentID),
				Name:         p.Name,
				ListenPort:   p.EffectiveListenPort,
				ModuleIDs:    procModulesMap[p.ID],
			})
		}
	}

	// 构建依赖边
	edgeSet := make(map[string]bool)

	for _, dep := range dependencies {
		srcModID := uint64(dep.ConsumerElementID)
		srcProcIDVal, hasSrcProc := moduleProcMap[srcModID]
		var srcProcID *uint64
		if hasSrcProc {
			srcProcID = &srcProcIDVal
		}

		if dep.IsExternal || dep.ServiceID == nil || dep.Service == nil {
			// 指向外部系统
			hasExternalNode = true
			var srcNodeID, tgtNodeID string
			if view == TopologyViewLogical {
				srcNodeID = fmt.Sprintf("mod_%d", srcModID)
				tgtNodeID = VirtualExternalNodeID
			} else {
				if hasSrcProc {
					srcNodeID = fmt.Sprintf("proc_%d", srcProcIDVal)
				} else {
					srcNodeID = fmt.Sprintf("mod_%d", srcModID)
				}
				tgtNodeID = VirtualExternalNodeID
			}

			svcLabel := dep.ExternalService
			if svcLabel == "" {
				svcLabel = "ExternalService"
			}
			edgeID := fmt.Sprintf("edge_ext_%d_%s", srcModID, svcLabel)
			if !edgeSet[edgeID] {
				edgeSet[edgeID] = true
				edges = append(edges, StaticTopologyEdge{
					ID:             edgeID,
					Kind:           EdgeKindExternalUnregistered,
					SourceNodeID:   srcNodeID,
					TargetNodeID:   tgtNodeID,
					SrcModuleID:    srcModID,
					SrcProcessID:   srcProcID,
					ServiceName:    svcLabel,
					ExternalSystem: dep.ExternalSystem,
				})
			}
			continue
		}

		if dep.Service == nil || dep.Service.ModuleElementID == nil {
			continue
		}
		dstModID := uint64(*dep.Service.ModuleElementID)
		dstProcIDVal, hasDstProc := moduleProcMap[dstModID]
		var dstProcID *uint64
		if hasDstProc {
			dstProcID = &dstProcIDVal
		}

		// 判定进程内调用 vs 跨进程调用
		kind := EdgeKindCrossProcess
		if hasSrcProc && hasDstProc && srcProcIDVal == dstProcIDVal {
			kind = EdgeKindIntraProcess
		}

		var srcNodeID, tgtNodeID string
		if view == TopologyViewLogical {
			srcNodeID = fmt.Sprintf("mod_%d", srcModID)
			tgtNodeID = fmt.Sprintf("mod_%d", dstModID)
		} else {
			if hasSrcProc {
				srcNodeID = fmt.Sprintf("proc_%d", srcProcIDVal)
			} else {
				srcNodeID = fmt.Sprintf("mod_%d", srcModID)
			}
			if hasDstProc {
				tgtNodeID = fmt.Sprintf("proc_%d", dstProcIDVal)
			} else {
				tgtNodeID = fmt.Sprintf("mod_%d", dstModID)
			}
		}

		edgeID := fmt.Sprintf("edge_%d_%d_%s", srcModID, dstModID, dep.Service.ServiceName)
		if !edgeSet[edgeID] {
			edgeSet[edgeID] = true
			edges = append(edges, StaticTopologyEdge{
				ID:           edgeID,
				Kind:         kind,
				SourceNodeID: srcNodeID,
				TargetNodeID: tgtNodeID,
				SrcModuleID:  srcModID,
				DstModuleID:  &dstModID,
				SrcProcessID: srcProcID,
				DstProcessID: dstProcID,
				ServiceName:  dep.Service.ServiceName,
			})
		}
	}

	if hasExternalNode {
		nodes = append(nodes, StaticTopologyNode{
			ID:       VirtualExternalNodeID,
			NodeType: "EXTERNAL",
			Name:     "外部未登记系统",
		})
	}

	return &StaticTopologyDTO{
		View:  view,
		Nodes: nodes,
		Edges: edges,
	}, nil
}

// CompileProcessDownstreams 四层聚合编译进程下游依赖端点 (F-02.3, ADR-09)
// 优先级策略：① 同机挂载优先 -> ② FallbackAgentID 绑定 SHARED 环境兜底（多套 SHARED 环境未绑定时绝不串绑）
// -> ③ 同机全部已挂载非零端口 (满足 ArmedDownstreams ⊇ SingleAgentCapturingDownstreams 超集不变量) + ExtraDownstreams + ReplayEgress
func CompileProcessDownstreams(db *gorm.DB, procID uint64, batchProcessIDs []uint64, replayEgress []agentproto.DownstreamEndpoint) ([]agentproto.DownstreamEndpoint, error) {
	var proc models.Process
	if err := db.Preload("Agent").Preload("ArchProcess").First(&proc, procID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrProcessNotFound
		}
		return nil, err
	}
	proc.FillFromArchProcess()

	// 1. 契约声明下游：从所承载模块的 DEPEND 依赖反查提供该服务的 PROVIDE 模块及对应架构进程（支持 N:M 绑定）
	var declaredEndpoints []agentproto.DownstreamEndpoint

	var procBindings []models.ModuleProcessBinding
	_ = db.Where("arch_process_id = ?", proc.ArchProcessID).Find(&procBindings).Error
	moduleIDs := make([]uint, 0, len(procBindings))
	for _, b := range procBindings {
		moduleIDs = append(moduleIDs, b.ModuleElementID)
	}

	if len(moduleIDs) > 0 {
		var deps []models.ModuleDependency
		_ = db.Where("consumer_element_id IN ? AND is_external = false", moduleIDs).Find(&deps).Error

		pid := uint(0)
		if proc.Agent != nil {
			pid = proc.Agent.ProductID
		}
		var allBindings []models.ModuleProcessBinding
		abQ := db.Model(&models.ModuleProcessBinding{})
		if pid > 0 {
			abQ = abQ.Where("product_id = ?", pid)
		}
		_ = abQ.Find(&allBindings).Error
		modToArchProcs := make(map[uint][]uint64)
		for _, b := range allBindings {
			modToArchProcs[b.ModuleElementID] = append(modToArchProcs[b.ModuleElementID], b.ArchProcessID)
		}
		var allArchProcs []models.ArchProcess
		apQ := db.Model(&models.ArchProcess{})
		if pid > 0 {
			apQ = apQ.Where("product_id = ?", pid)
		}
		_ = apQ.Find(&allArchProcs).Error
		archCodeByID := make(map[uint64]string, len(allArchProcs))
		for _, ap := range allArchProcs {
			archCodeByID[ap.ID] = ap.Code
		}

		// 检查同产品 SHARED Agent 数量
		var sharedAgents []models.Agent
		saQ := db.Where("scope = ?", models.ScopeShared)
		if pid > 0 {
			saQ = saQ.Where("product_id = ?", pid)
		}
		_ = saQ.Find(&sharedAgents).Error

		addEndpointsForTargetArchPID := func(targetArchPID uint64, archCode string) {
			if targetArchPID == 0 {
				return
			}
			// 优先检查同机同 csg_endpoint 挂载 (严格按租户环境隔离，绝不跨租户串线)
			var tgtProc models.Process
			procEp := strings.TrimSpace(proc.CSGEndpoint)
			err := db.Preload("Agent").Where("agent_id = ? AND csg_endpoint = ? AND arch_process_id = ?", proc.AgentID, procEp, targetArchPID).First(&tgtProc).Error
			if err != nil && procEp != "" {
				// 允许回落同机未绑定端点的共享底座进程，绝不匹配其他非空 csg_endpoint 租户
				err = db.Preload("Agent").Where("agent_id = ? AND csg_endpoint = '' AND arch_process_id = ?", proc.AgentID, targetArchPID).First(&tgtProc).Error
			}
			if err == nil && tgtProc.EffectiveListenPort > 0 {
				tgtIP := archsnap.ExtractHostFromEndpoint(proc.Agent.Endpoint)
				if effIP := tgtProc.EffectiveListenIP(); effIP != "" {
					tgtIP = effIP
				}
				if tgtIP != "" {
					declaredEndpoints = append(declaredEndpoints, agentproto.DownstreamEndpoint{
						IP:     tgtIP,
						Port:   uint16(tgtProc.EffectiveListenPort),
						DstTag: archCode,
					})
				}
				declaredEndpoints = append(declaredEndpoints, agentproto.DownstreamEndpoint{
					IP:     "127.0.0.1",
					Port:   uint16(tgtProc.EffectiveListenPort),
					DstTag: archCode,
				})
				return
			}

			// 同机未挂载：检查 FallbackAgentID 兜底环境
			var fallbackAgentID uint64
			if proc.Agent != nil && proc.Agent.FallbackAgentID != nil && *proc.Agent.FallbackAgentID > 0 {
				fallbackAgentID = *proc.Agent.FallbackAgentID
			} else if len(sharedAgents) == 1 {
				// 仅当系统中恰好存在唯一 1 套 SHARED Agent 时作为默认 fallback
				fallbackAgentID = sharedAgents[0].ID
			}
			// 若 len(sharedAgents) >= 2 且未指定 FallbackAgentID，严格禁止跨环境串绑

			if fallbackAgentID > 0 {
				var fbProc models.Process
				err := db.Preload("Agent").Where("agent_id = ? AND arch_process_id = ?", fallbackAgentID, targetArchPID).Order("CASE WHEN csg_endpoint = '' THEN 0 ELSE 1 END ASC, id ASC").First(&fbProc).Error
				if err == nil && fbProc.EffectiveListenPort > 0 && fbProc.Agent != nil {
					tgtIP := archsnap.ExtractHostFromEndpoint(fbProc.Agent.Endpoint)
					if effIP := fbProc.EffectiveListenIP(); effIP != "" {
						tgtIP = effIP
					}
					if tgtIP != "" {
						declaredEndpoints = append(declaredEndpoints, agentproto.DownstreamEndpoint{
							IP:     tgtIP,
							Port:   uint16(fbProc.EffectiveListenPort),
							DstTag: archCode,
						})
					}
				}
			}
		}

		addEndpointsForModuleElem := func(modElemID uint) {
			for _, apID := range modToArchProcs[modElemID] {
				addEndpointsForTargetArchPID(apID, archCodeByID[apID])
			}
		}

		for _, dep := range deps {
			if dep.ContractID != nil {
				// DISPATCH 契约依赖：查找实现该契约的所有实现模块及所属 ArchProcess
				var implSvcs []models.ModuleService
				_ = db.Where("contract_id = ?", *dep.ContractID).Find(&implSvcs).Error
				for _, isvc := range implSvcs {
					if isvc.ModuleElementID != nil && *isvc.ModuleElementID > 0 {
						addEndpointsForModuleElem(*isvc.ModuleElementID)
					}
				}
				continue
			}

			if dep.ProviderElementID != nil && *dep.ProviderElementID > 0 {
				addEndpointsForModuleElem(*dep.ProviderElementID)
			} else if dep.ServiceID != nil {
				var svc models.ModuleService
				if err := db.First(&svc, *dep.ServiceID).Error; err == nil && svc.ModuleElementID != nil {
					addEndpointsForModuleElem(*svc.ModuleElementID)
				}
			}
		}
	}

	// 2. 同机同 csg_endpoint 全部已挂载非零端口 (满足 ArmedDownstreams ⊇ SingleAgentCapturingDownstreams 超集不变量，且跨租户不串线)
	var peerEndpoints []agentproto.DownstreamEndpoint
	var peerProcs []models.Process
	_ = db.Preload("Agent").Preload("ArchProcess").
		Where("agent_id = ? AND csg_endpoint = ? AND id != ? AND effective_listen_port > 0", proc.AgentID, strings.TrimSpace(proc.CSGEndpoint), proc.ID).
		Find(&peerProcs).Error
	for _, pp := range peerProcs {
		pIP := archsnap.ExtractHostFromEndpoint(proc.Agent.Endpoint)
		if effIP := pp.EffectiveListenIP(); effIP != "" {
			pIP = effIP
		}
		pCode := ""
		if pp.ArchProcess != nil {
			pCode = pp.ArchProcess.Code
		}
		if pIP != "" {
			peerEndpoints = append(peerEndpoints, agentproto.DownstreamEndpoint{
				IP:     pIP,
				Port:   uint16(pp.EffectiveListenPort),
				DstTag: pCode,
			})
		}
		peerEndpoints = append(peerEndpoints, agentproto.DownstreamEndpoint{
			IP:     "127.0.0.1",
			Port:   uint16(pp.EffectiveListenPort),
			DstTag: pCode,
		})
	}

	// 补充批次协同进程端点 (如果提供)
	if len(batchProcessIDs) > 0 {
		var batchProcs []models.Process
		_ = db.Preload("Agent").Preload("ArchProcess").Where("id IN ? AND id != ?", batchProcessIDs, proc.ID).Find(&batchProcs).Error
		for _, bp := range batchProcs {
			if bp.EffectiveListenPort > 0 && bp.Agent != nil {
				bIP := archsnap.ExtractHostFromEndpoint(bp.Agent.Endpoint)
				if bp.AdvertiseIP != "" {
					bIP = bp.AdvertiseIP
				}
				bCode := ""
				if bp.ArchProcess != nil {
					bCode = bp.ArchProcess.Code
				}
				if bIP != "" {
					peerEndpoints = append(peerEndpoints, agentproto.DownstreamEndpoint{
						IP:     bIP,
						Port:   uint16(bp.EffectiveListenPort),
						DstTag: bCode,
					})
				}
				if bp.AgentID == proc.AgentID {
					peerEndpoints = append(peerEndpoints, agentproto.DownstreamEndpoint{
						IP:     "127.0.0.1",
						Port:   uint16(bp.EffectiveListenPort),
						DstTag: bCode,
					})
				}
			}
		}
	}

	// 3. 补充外部固定下游: ArchProcess.DefaultExtraDownstreams + proc.ExtraDownstreams
	var extraEndpoints []agentproto.DownstreamEndpoint
	addExtras := func(raw datatypes.JSON) {
		if len(raw) > 0 {
			var eps []string
			if err := json.Unmarshal(raw, &eps); err == nil {
				for _, ep := range eps {
					host, portStr, err := net.SplitHostPort(strings.TrimSpace(ep))
					if err == nil {
						port, err := strconv.Atoi(portStr)
						if err == nil && port > 0 && port <= 65535 {
							extraEndpoints = append(extraEndpoints, agentproto.DownstreamEndpoint{
								IP:   host,
								Port: uint16(port),
							})
						}
					}
				}
			}
		}
	}
	if proc.ArchProcess != nil {
		addExtras(proc.ArchProcess.DefaultExtraDownstreams)
	}
	addExtras(proc.ExtraDownstreams)

	// 3.5 M31 discovery.auto_downstreams: 对已常驻布防 (ARMED) 进程自动并入同环境 ACTIVE TCP 订阅边（跳过 dophi_mesh://）
	if proc.ProbeDesiredState == models.ProbeDesiredStateArmed {
		var autoSetting models.ModuleSetting
		if err := db.Select("setting_val").Where("setting_key = ?", "discovery.auto_downstreams").First(&autoSetting).Error; err == nil {
			val := strings.TrimSpace(strings.ToLower(autoSetting.SettingVal))
			if val == "true" || val == "1" {
				var activeDeps []models.ProcessDependency
				_ = db.Where("consumer_process_id = ? AND agent_id = ? AND status = ? AND resolved_endpoint <> ''",
					proc.ID, proc.AgentID, models.PlacementStatusActive).Find(&activeDeps).Error
				for _, ad := range activeDeps {
					rawEP := strings.TrimSpace(ad.ResolvedEndpoint)
					lowerEP := strings.ToLower(rawEP)
					if strings.HasPrefix(lowerEP, "dophi_mesh://") || strings.HasPrefix(lowerEP, "mesh://") {
						continue
					}
					cleanEP := strings.TrimPrefix(rawEP, "tcp://ipv4:")
					cleanEP = strings.TrimPrefix(cleanEP, "tcp://")
					host, portStr, splitErr := net.SplitHostPort(cleanEP)
					if splitErr != nil {
						continue
					}
					port, portErr := strconv.Atoi(portStr)
					if portErr != nil || port <= 0 || port > 65535 {
						continue
					}
					extraEndpoints = append(extraEndpoints, agentproto.DownstreamEndpoint{
						IP:     host,
						Port:   uint16(port),
						DstTag: ad.ServiceName,
					})
				}
			}
		}
	}

	// 4. 合并去重并剔除自身监听端口
	selfPort := uint16(proc.EffectiveListenPort)

	all := append(declaredEndpoints, peerEndpoints...)
	all = append(all, extraEndpoints...)
	all = append(all, replayEgress...)

	mergedMap := make(map[string]agentproto.DownstreamEndpoint)
	for _, ep := range all {
		if selfPort > 0 && ep.Port == selfPort {
			continue
		}
		addrKey := fmt.Sprintf("%s:%d", ep.IP, ep.Port)
		if existing, ok := mergedMap[addrKey]; !ok {
			mergedMap[addrKey] = ep
		} else if existing.DstTag == "" && ep.DstTag != "" {
			mergedMap[addrKey] = ep
		}
	}
	merged := make([]agentproto.DownstreamEndpoint, 0, len(mergedMap))
	for _, ep := range mergedMap {
		merged = append(merged, ep)
	}

	sort.Slice(merged, func(i, j int) bool {
		if merged[i].IP == merged[j].IP {
			if merged[i].Port == merged[j].Port {
				return merged[i].DstTag < merged[j].DstTag
			}
			return merged[i].Port < merged[j].Port
		}
		return merged[i].IP < merged[j].IP
	})

	return merged, nil
}

// CompileProcessEndpointSnapshots 编译会话涉及的全部物理进程端点快照 (3.2)
func CompileProcessEndpointSnapshots(
	ctx context.Context,
	db *gorm.DB,
	agentIDs []uint64,
	targetProcessIDs []uint64,
) ([]models.EndpointSnapshotItem, error) {
	if len(agentIDs) == 0 && len(targetProcessIDs) == 0 {
		return []models.EndpointSnapshotItem{}, nil
	}

	query := db.WithContext(ctx).Preload("Agent").Preload("ArchProcess.Bindings")
	if len(agentIDs) > 0 && len(targetProcessIDs) > 0 {
		query = query.Where("agent_id IN ? OR id IN ?", agentIDs, targetProcessIDs)
	} else if len(agentIDs) > 0 {
		query = query.Where("agent_id IN ?", agentIDs)
	} else {
		query = query.Where("id IN ?", targetProcessIDs)
	}

	var procs []models.Process
	if err := query.Order("id ASC").Find(&procs).Error; err != nil {
		return nil, err
	}

	var snapshots []models.EndpointSnapshotItem
	seen := make(map[string]bool)

	for i := range procs {
		p := &procs[i]
		p.FillFromArchProcess()
		if p.EffectiveListenPort <= 0 {
			continue
		}

		var modIDs []uint64
		var modElemIDs []uint
		if p.ArchProcess != nil {
			for _, b := range p.ArchProcess.Bindings {
				modIDs = append(modIDs, uint64(b.ModuleElementID))
				modElemIDs = append(modElemIDs, b.ModuleElementID)
			}
		}

		var svcNames []string
		var contractIDs []uint64
		if len(modElemIDs) > 0 {
			var svcs []models.ModuleService
			if err := db.WithContext(ctx).Where("module_element_id IN ?", modElemIDs).Find(&svcs).Error; err == nil {
				svcNameSet := make(map[string]bool)
				contractSet := make(map[uint64]bool)
				for _, s := range svcs {
					sName := strings.TrimSpace(s.ServiceName)
					if sName != "" && !svcNameSet[sName] {
						svcNameSet[sName] = true
						svcNames = append(svcNames, sName)
					}
					if s.ContractID != nil && *s.ContractID > 0 && !contractSet[*s.ContractID] {
						contractSet[*s.ContractID] = true
						contractIDs = append(contractIDs, *s.ContractID)
					}
				}
			}
		}

		ips := make([]string, 0)
		if p.AdvertiseIP != "" {
			ips = append(ips, p.AdvertiseIP)
		} else if p.Agent != nil && p.Agent.Endpoint != "" {
			h := archsnap.ExtractHostFromEndpoint(p.Agent.Endpoint)
			if h != "" {
				ips = append(ips, h)
			}
		}

		hasLocal := false
		for _, ip := range ips {
			if ip == "127.0.0.1" {
				hasLocal = true
				break
			}
		}
		if !hasLocal {
			ips = append(ips, "127.0.0.1")
		}

		for _, ip := range ips {
			key := fmt.Sprintf("%s:%d:%d", ip, p.EffectiveListenPort, p.ID)
			if seen[key] {
				continue
			}
			seen[key] = true

			snapshots = append(snapshots, models.EndpointSnapshotItem{
				Endpoint:      fmt.Sprintf("%s:%d", ip, p.EffectiveListenPort),
				IP:            ip,
				Port:          p.EffectiveListenPort,
				ArchProcessID: p.ArchProcessID,
				ProcessID:     p.ID,
				ModuleIDs:     modIDs,
				ServiceNames:  svcNames,
				ContractIDs:   contractIDs,
			})
		}
	}

	sort.Slice(snapshots, func(i, j int) bool {
		if snapshots[i].IP == snapshots[j].IP {
			if snapshots[i].Port == snapshots[j].Port {
				return snapshots[i].ProcessID < snapshots[j].ProcessID
			}
			return snapshots[i].Port < snapshots[j].Port
		}
		return snapshots[i].IP < snapshots[j].IP
	})

	return snapshots, nil
}

func parseHostFromEndpoint(ep string) string {
	if !strings.HasPrefix(ep, "http://") && !strings.HasPrefix(ep, "https://") {
		ep = "http://" + ep
	}
	u, err := url.Parse(ep)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

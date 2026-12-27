package graph

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"code-contract/internal/server/topology/archsnap"
	"code-contract/models"
	"code-contract/pkg/agentproto"

	"gorm.io/gorm"
)

func normalizeDepSource(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return models.DepSourceManual
	}
	return s
}

func mergeEdgeDepSource(edge *GraphEdge, itemSource string) {
	if edge == nil || itemSource == "" {
		return
	}
	if edge.DepSource == "" {
		edge.DepSource = itemSource
		edge.DecisionLocked = itemSource == models.DepSourceManual
		return
	}
	if itemSource == models.DepSourceManual {
		edge.DepSource = models.DepSourceManual
		edge.DecisionLocked = true
	}
}

// buildPhysicalTopologyGraph 物理进程架构蓝图去 Agent 拓扑与可选环境端点叠加 (F-04, ADR-09, ADR-24 M30b V2, ADR-36 M55)
func buildPhysicalTopologyGraph(db *gorm.DB, productID uint, dto *TopologyGraphDTO, envAgentID uint64, groupMode string) error {
	v2Enabled := isDiscoveryV2Enabled(db)

	// 1. 查询当前产品架构进程组与架构进程蓝图
	var pgrps []models.ArchProcessGroup
	pgQ := db.Model(&models.ArchProcessGroup{})
	if productID > 0 {
		pgQ = pgQ.Where("product_id = ?", productID)
	}
	if err := pgQ.Order("sort_order ASC, id ASC").Find(&pgrps).Error; err != nil {
		return err
	}

	var allArchProcs []models.ArchProcess
	apQ := db.Model(&models.ArchProcess{})
	if productID > 0 {
		apQ = apQ.Where("product_id = ?", productID)
	}
	if err := apQ.Order("group_id ASC, id ASC").Find(&allArchProcs).Error; err != nil {
		return err
	}

	// 2. 加载平台逻辑架构快照（功能模块、Profile 层级与 N:M 进程绑定）
	snap, err := archsnap.LoadProductArchSnapshot(db, productID)
	if err != nil {
		return err
	}
	moduleMap := make(map[uint64]models.PlatformArchElement)
	for _, el := range snap.Elements {
		if el.Type == models.ArchElemTypeModule {
			moduleMap[uint64(el.ID)] = el
		}
	}
	archModMap := make(map[uint64][]models.PlatformArchElement)
	for apID, bindings := range snap.BindingsByProcID {
		for _, b := range bindings {
			if el, ok := snap.ElementsByID[b.ModuleElementID]; ok && el.Type == models.ArchElemTypeModule {
				archModMap[apID] = append(archModMap[apID], el)
			}
		}
		sort.Slice(archModMap[apID], func(i, j int) bool { return archModMap[apID][i].ID < archModMap[apID][j].ID })
	}

	// 3. 统计各标准进程被多少套 SHARED 环境挂载
	type sharedCount struct {
		ArchProcessID uint64
		Count         int
	}
	var counts []sharedCount
	cntQ := db.Model(&models.Process{}).
		Select("contract_processes.arch_process_id, count(DISTINCT contract_processes.agent_id) as count").
		Joins("JOIN contract_agents ON contract_agents.id = contract_processes.agent_id").
		Where("contract_agents.scope = ?", models.ScopeShared)
	if productID > 0 {
		cntQ = cntQ.Where("contract_agents.product_id = ?", productID)
	}
	_ = cntQ.Group("contract_processes.arch_process_id").Scan(&counts).Error
	sharedCountMap := make(map[uint64]int)
	for _, c := range counts {
		sharedCountMap[c.ArchProcessID] = c.Count
	}

	// 4. 若指定 envAgentID，加载该环境 Agent 及其挂载实例；全局视图统计权威 SHARED Agent 集合
	var envAgent models.Agent
	agentProcMap := make(map[uint64]models.Process)
	sharedAgentIDs := make([]uint64, 0)
	if envAgentID > 0 {
		_ = db.First(&envAgent, envAgentID).Error
		if productID == 0 || envAgent.ProductID == productID {
			var envProcs []models.Process
			_ = db.Where("agent_id = ?", envAgentID).Find(&envProcs).Error
			for _, p := range envProcs {
				agentProcMap[p.ArchProcessID] = p
			}
		} else {
			envAgent = models.Agent{}
			envAgentID = 0
		}
	} else {
		agQ := db.Model(&models.Agent{}).Where("scope = ?", models.ScopeShared)
		if productID > 0 {
			agQ = agQ.Where("product_id = ?", productID)
		}
		_ = agQ.Pluck("id", &sharedAgentIDs).Error
	}

	// M30b V2 可见性裁剪与规模护栏（envAgentID==0 时剔除 PROVISIONAL；>150 默认折叠；>500 进程截断）
	archProcs := make([]models.ArchProcess, 0, len(allArchProcs))
	for _, ap := range allArchProcs {
		if v2Enabled && ap.Lifecycle == models.ArchProcLifecycleProvisional {
			if envAgentID == 0 {
				continue
			}
			if _, mountedOnEnv := agentProcMap[ap.ID]; !mountedOnEnv {
				continue
			}
		}
		archProcs = append(archProcs, ap)
	}
	if v2Enabled {
		if len(archProcs) > physicalDefaultCollapseThresh {
			dto.DefaultCollapsed = true
		}
		if len(archProcs) > physicalMaxProcessNodes {
			archProcs = archProcs[:physicalMaxProcessNodes]
			dto.Truncated = true
			dto.TruncationReason = "PHYSICAL_SCALE_GUARD_500_2000"
		}
		dto.ProcessNodeCount = len(archProcs)
	}

	visibleArchProcIDs := make(map[uint64]bool, len(archProcs))
	for _, ap := range archProcs {
		visibleArchProcIDs[ap.ID] = true
	}

	// 5. 加载同产品服务供给、契约与依赖关系
	var contracts []models.ServiceContract
	pcQ := db.Model(&models.ServiceContract{})
	if productID > 0 {
		pcQ = pcQ.Where("product_id = ?", productID)
	}
	_ = pcQ.Find(&contracts).Error
	contractMap := make(map[uint64]models.ServiceContract, len(contracts))
	for _, c := range contracts {
		contractMap[c.ID] = c
	}

	var services []models.ModuleService
	psvcQ := db.Model(&models.ModuleService{})
	if productID > 0 {
		psvcQ = psvcQ.Where("product_id = ?", productID)
	}
	if err := psvcQ.Find(&services).Error; err != nil {
		return err
	}
	svcProvideMap := make(map[uint64]uint64)
	svcNameMap := make(map[uint64]string)
	provideCountMap := make(map[uint64]int)
	contractImplsMap := make(map[uint64][]models.ModuleService)
	for _, svc := range services {
		if svc.ModuleElementID == nil || *svc.ModuleElementID == 0 {
			continue
		}
		modID := uint64(*svc.ModuleElementID)
		svcProvideMap[svc.ID] = modID
		svcNameMap[svc.ID] = svc.ServiceName
		provideCountMap[modID]++
		if svc.ContractID != nil && *svc.ContractID > 0 {
			contractImplsMap[*svc.ContractID] = append(contractImplsMap[*svc.ContractID], svc)
		}
	}

	var dependencies []models.ModuleDependency
	pdepQ := db.Preload("Service").Preload("Contract")
	if productID > 0 {
		pdepQ = pdepQ.Where("product_id = ?", productID)
	}
	if err := pdepQ.Find(&dependencies).Error; err != nil {
		return err
	}

	// 6. 按聚类模式组装物理外层容器（SUBSYSTEM 默认按绑定模块所属逻辑子系统；PROCESS_GROUP 按显式进程组 + 未分组容器）
	type physicalContainerSpec struct {
		nodeID    string
		entityID  uint64
		code      string
		name      string
		sortOrder int
		meta      map[string]any
		procs     []models.ArchProcess
	}
	containers := make([]physicalContainerSpec, 0)
	procSubsystemsMap := make(map[uint64][]models.PlatformArchElement)

	if groupMode == TopologyPhysicalGroupModeProcessGroup {
		groupArchProcMap := make(map[uint64][]models.ArchProcess)
		knownGroupIDs := make(map[uint64]bool, len(pgrps))
		for _, g := range pgrps {
			knownGroupIDs[g.ID] = true
		}
		var ungroupedProcs []models.ArchProcess
		for _, ap := range archProcs {
			gid := ap.GroupIDVal()
			if gid > 0 && knownGroupIDs[gid] {
				groupArchProcMap[gid] = append(groupArchProcMap[gid], ap)
			} else {
				ungroupedProcs = append(ungroupedProcs, ap)
			}
		}
		for gIdx, pgrp := range pgrps {
			containers = append(containers, physicalContainerSpec{
				nodeID:    fmt.Sprintf("pgrp_%d", pgrp.ID),
				entityID:  pgrp.ID,
				code:      pgrp.Code,
				name:      pgrp.Name,
				sortOrder: gIdx + 1,
				meta: map[string]any{
					"group_code":  pgrp.Code,
					"description": pgrp.Description,
					"group_mode":  TopologyPhysicalGroupModeProcessGroup,
				},
				procs: groupArchProcMap[pgrp.ID],
			})
		}
		if len(ungroupedProcs) > 0 {
			containers = append(containers, physicalContainerSpec{
				nodeID:    "pgrp_ungrouped",
				code:      "UNGROUPED",
				name:      "未分组进程",
				sortOrder: 7778,
				meta: map[string]any{
					"cluster_kind": "UNGROUPED",
					"group_mode":   TopologyPhysicalGroupModeProcessGroup,
				},
				procs: ungroupedProcs,
			})
		}
	} else {
		subProcsMap := make(map[uint][]models.ArchProcess)
		subElemMap := make(map[uint]models.PlatformArchElement)
		var crossProcs []models.ArchProcess
		var unboundProcs []models.ArchProcess

		for _, ap := range archProcs {
			mountedMods := archModMap[ap.ID]
			seenSubs := make(map[uint]bool)
			var subs []models.PlatformArchElement
			for _, m := range mountedMods {
				if sub := snap.SubsystemOf(m.ID); sub != nil && !seenSubs[sub.ID] {
					seenSubs[sub.ID] = true
					subs = append(subs, *sub)
					subElemMap[sub.ID] = *sub
				}
			}
			sort.Slice(subs, func(i, j int) bool { return subs[i].ID < subs[j].ID })
			if len(subs) > 0 {
				procSubsystemsMap[ap.ID] = subs
			}
			switch len(subs) {
			case 0:
				unboundProcs = append(unboundProcs, ap)
			case 1:
				subProcsMap[subs[0].ID] = append(subProcsMap[subs[0].ID], ap)
			default:
				crossProcs = append(crossProcs, ap)
			}
		}

		subIDs := make([]uint, 0, len(subProcsMap))
		for sid := range subProcsMap {
			subIDs = append(subIDs, sid)
		}
		sort.Slice(subIDs, func(i, j int) bool { return subIDs[i] < subIDs[j] })
		for idx, sid := range subIDs {
			sub := subElemMap[sid]
			containers = append(containers, physicalContainerSpec{
				nodeID:    fmt.Sprintf("pgrp_sub_%d", sub.ID),
				entityID:  uint64(sub.ID),
				code:      sub.Identifier,
				name:      sub.DisplayName(),
				sortOrder: idx + 1,
				meta: map[string]any{
					"cluster_kind": "SUBSYSTEM",
					"subsystem_id": sub.ID,
					"group_mode":   TopologyPhysicalGroupModeSubsystem,
				},
				procs: subProcsMap[sid],
			})
		}
		if len(crossProcs) > 0 {
			containers = append(containers, physicalContainerSpec{
				nodeID:    "pgrp_cross_subsystem",
				code:      "CROSS_SUBSYSTEM",
				name:      "跨子系统共享进程",
				sortOrder: 7776,
				meta: map[string]any{
					"cluster_kind": "CROSS_SUBSYSTEM",
					"group_mode":   TopologyPhysicalGroupModeSubsystem,
				},
				procs: crossProcs,
			})
		}
		if len(unboundProcs) > 0 {
			containers = append(containers, physicalContainerSpec{
				nodeID:    "pgrp_unbound_live",
				code:      "UNBOUND_LIVE",
				name:      "待绑定现网进程",
				sortOrder: 7777,
				meta: map[string]any{
					"cluster_kind": "UNBOUND_LIVE",
					"group_mode":   TopologyPhysicalGroupModeSubsystem,
				},
				procs: unboundProcs,
			})
		}
	}

	deployedModuleIDs := make(map[uint64]bool)

	type procExtraEp struct {
		procID uint64
		ep     string
	}
	var procExtraEps []procExtraEp
	externalEndpoints := make(map[string]bool)

	// 7. 生成 PROCESS_GROUP (depth=0) -> PROCESS (depth=1) -> MODULE (depth=2)
	for _, cont := range containers {
		pgrpID := cont.nodeID
		dto.Nodes = append(dto.Nodes, GraphNode{
			ID:        pgrpID,
			Type:      NodeTypeProcessGroup,
			ParentID:  "",
			Ancestors: []string{},
			Depth:     0,
			EntityID:  cont.entityID,
			Code:      cont.code,
			Name:      cont.name,
			SortOrder: cont.sortOrder,
			Meta:      cont.meta,
		})

		for _, ap := range cont.procs {
			procNodeID := fmt.Sprintf("proc_%d", ap.ID)
			mountedSharedCount := sharedCountMap[ap.ID]

			var procMeta map[string]any
			var extraDownstreams []string
			if len(ap.DefaultExtraDownstreams) > 0 {
				_ = json.Unmarshal(ap.DefaultExtraDownstreams, &extraDownstreams)
			}

			if envAgentID > 0 {
				if procInst, isMounted := agentProcMap[ap.ID]; isMounted {
					var effectiveIP string
					if strings.TrimSpace(procInst.AdvertiseIP) != "" {
						effectiveIP = strings.TrimSpace(procInst.AdvertiseIP)
					} else if envAgent.ID > 0 {
						effectiveIP = archsnap.ExtractHostFromEndpoint(envAgent.Endpoint)
					} else {
						effectiveIP = "127.0.0.1"
					}

					listenPort := procInst.EffectiveListenPort
					var effectiveEndpoint string
					if listenPort > 0 {
						effectiveEndpoint = fmt.Sprintf("%s:%d", effectiveIP, listenPort)
					} else {
						effectiveEndpoint = fmt.Sprintf("%s (纯客户端)", effectiveIP)
					}

					cmdPattern := ap.DefaultCmdPattern
					if procInst.OverrideCmdPattern != "" {
						cmdPattern = procInst.OverrideCmdPattern
					}

					if len(procInst.ExtraDownstreams) > 0 {
						var localExtras []string
						if err := json.Unmarshal(procInst.ExtraDownstreams, &localExtras); err == nil {
							extraDownstreams = append(extraDownstreams, localExtras...)
						}
					}

					procMeta = map[string]any{
						"arch_process_id":          ap.ID,
						"code":                     ap.Code,
						"is_mounted":               true,
						"process_id":               procInst.ID,
						"endpoint":                 effectiveEndpoint,
						"listen_port":              listenPort,
						"default_listen_port":      ap.DefaultListenPort,
						"probe_status":             procInst.ProbeStatus,
						"resolved_pid":             procInst.ResolvedPID,
						"established_conns":        procInst.EstablishedConns,
						"need_reconnect":           procInst.NeedReconnect,
						"cmd_pattern":              cmdPattern,
						"description":              ap.Description,
						"group_name":               cont.name,
						"mounted_shared_env_count": mountedSharedCount,
					}
				} else {
					var effectiveEndpoint string
					if ap.DefaultListenPort > 0 {
						effectiveEndpoint = fmt.Sprintf(":%d", ap.DefaultListenPort)
					} else {
						effectiveEndpoint = ":0 (纯客户端)"
					}
					procMeta = map[string]any{
						"arch_process_id":          ap.ID,
						"code":                     ap.Code,
						"is_mounted":               false,
						"endpoint":                 effectiveEndpoint,
						"listen_port":              ap.DefaultListenPort,
						"default_listen_port":      ap.DefaultListenPort,
						"probe_status":             models.ProbeStatusOffline,
						"cmd_pattern":              ap.DefaultCmdPattern,
						"description":              ap.Description,
						"group_name":               cont.name,
						"mounted_shared_env_count": mountedSharedCount,
					}
				}
			} else {
				var effectiveEndpoint string
				if ap.DefaultListenPort > 0 {
					effectiveEndpoint = fmt.Sprintf(":%d", ap.DefaultListenPort)
				} else {
					effectiveEndpoint = ":0 (纯客户端)"
				}
				procMeta = map[string]any{
					"arch_process_id":          ap.ID,
					"code":                     ap.Code,
					"is_mounted":               false,
					"endpoint":                 effectiveEndpoint,
					"listen_port":              ap.DefaultListenPort,
					"default_listen_port":      ap.DefaultListenPort,
					"cmd_pattern":              ap.DefaultCmdPattern,
					"description":              ap.Description,
					"group_name":               cont.name,
					"mounted_shared_env_count": mountedSharedCount,
				}
			}

			if subs := procSubsystemsMap[ap.ID]; len(subs) > 0 {
				badges := make([]map[string]any, 0, len(subs))
				for _, s := range subs {
					badges = append(badges, map[string]any{
						"id":   s.ID,
						"code": s.Identifier,
						"name": s.DisplayName(),
					})
				}
				procMeta["subsystems"] = badges
			}

			dto.Nodes = append(dto.Nodes, GraphNode{
				ID:        procNodeID,
				Type:      NodeTypeProcess,
				ParentID:  pgrpID,
				Ancestors: []string{pgrpID},
				Depth:     1,
				EntityID:  ap.ID,
				Code:      ap.Code,
				Name:      ap.Name,
				SortOrder: int(ap.ID),
				Meta:      procMeta,
			})

			for _, ep := range extraDownstreams {
				ep = strings.TrimSpace(ep)
				if ep != "" {
					externalEndpoints[ep] = true
					procExtraEps = append(procExtraEps, procExtraEp{procID: ap.ID, ep: ep})
				}
			}

			// 挂载的模块 (depth=2)
			mountedMods := archModMap[ap.ID]
			for idx, mod := range mountedMods {
				modID := uint64(mod.ID)
				nodeID := fmt.Sprintf("mod_%d", modID)
				if deployedModuleIDs[modID] {
					nodeID = fmt.Sprintf("mod_%d_p_%d", modID, ap.ID)
				}
				deployedModuleIDs[modID] = true
				ownLayer := 0
				if prof, hasProf := snap.ProfilesByElemID[mod.ID]; hasProf {
					ownLayer = prof.LayerLevel
				}
				modMeta := map[string]any{
					"is_deployed":           true,
					"arch_process_id":       ap.ID,
					"layer_level":           ownLayer,
					"effective_layer_level": snap.EffectiveLayer(mod.ID),
					"provide_count":         provideCountMap[modID],
					"description":           mod.Description,
				}
				if mod.OwnerID != nil {
					modMeta["owner_id"] = *mod.OwnerID
				}
				dto.Nodes = append(dto.Nodes, GraphNode{
					ID:        nodeID,
					Type:      NodeTypeModule,
					ParentID:  procNodeID,
					Ancestors: []string{pgrpID, procNodeID},
					Depth:     2,
					EntityID:  modID,
					Code:      mod.Identifier,
					Name:      mod.DisplayName(),
					SortOrder: idx + 1,
					Meta:      modMeta,
				})
			}
		}
	}

	// 8. 收集未在任何架构进程中装载的孤立模块 -> UNDEPLOYED_CONTAINER
	var undeployedMods []models.PlatformArchElement
	for _, el := range snap.Elements {
		if el.Type != models.ArchElemTypeModule {
			continue
		}
		if snap.ModuleKind(el.ID) == models.ModuleKindContractLib {
			continue // 纯接口库模块不参与物理部署，严禁进入 undeployed_container！
		}
		if !deployedModuleIDs[uint64(el.ID)] {
			undeployedMods = append(undeployedMods, el)
		}
	}

	if len(undeployedMods) > 0 {
		dto.Nodes = append(dto.Nodes, GraphNode{
			ID:        "undeployed_container",
			Type:      NodeTypeUndeployedContainer,
			ParentID:  "",
			Ancestors: []string{},
			Depth:     0,
			Name:      "未部署模块",
			SortOrder: 8888,
			Meta: map[string]any{
				"module_count": len(undeployedMods),
			},
		})

		for idx, m := range undeployedMods {
			modID := uint64(m.ID)
			ownLayer := 0
			if prof, hasProf := snap.ProfilesByElemID[m.ID]; hasProf {
				ownLayer = prof.LayerLevel
			}
			modMeta := map[string]any{
				"is_deployed":           false,
				"layer_level":           ownLayer,
				"effective_layer_level": snap.EffectiveLayer(m.ID),
				"provide_count":         provideCountMap[modID],
				"description":           m.Description,
			}
			if m.OwnerID != nil {
				modMeta["owner_id"] = *m.OwnerID
			}
			dto.Nodes = append(dto.Nodes, GraphNode{
				ID:        fmt.Sprintf("mod_%d", modID),
				Type:      NodeTypeModule,
				ParentID:  "undeployed_container",
				Ancestors: []string{"undeployed_container"},
				Depth:     1,
				EntityID:  modID,
				Code:      m.Identifier,
				Name:      m.DisplayName(),
				SortOrder: idx + 1,
				Meta:      modMeta,
			})
		}
	}

	// 9. 收集外部依赖与网络端点 (EXTERNAL_CONTAINER + EXTERNAL_SYSTEM + EXTERNAL_ENDPOINT)
	externalSystems := make(map[string]bool)
	for _, dep := range dependencies {
		if dep.IsExternal && strings.TrimSpace(dep.ExternalSystem) != "" {
			externalSystems[strings.TrimSpace(dep.ExternalSystem)] = true
		}
	}

	if len(externalSystems) > 0 || len(externalEndpoints) > 0 {
		dto.Nodes = append(dto.Nodes, GraphNode{
			ID:        "ext_container",
			Type:      NodeTypeExternalContainer,
			ParentID:  "",
			Ancestors: []string{},
			Depth:     0,
			Name:      "外部依赖与网络端点",
			SortOrder: 9999,
		})

		extSysNames := make([]string, 0, len(externalSystems))
		for name := range externalSystems {
			extSysNames = append(extSysNames, name)
		}
		sort.Strings(extSysNames)
		for idx, name := range extSysNames {
			dto.Nodes = append(dto.Nodes, GraphNode{
				ID:        fmt.Sprintf("ext_sys_%s", name),
				Type:      NodeTypeExternalSystem,
				ParentID:  "ext_container",
				Ancestors: []string{"ext_container"},
				Depth:     1,
				Name:      name,
				SortOrder: idx + 1,
			})
		}

		extEpList := make([]string, 0, len(externalEndpoints))
		for ep := range externalEndpoints {
			extEpList = append(extEpList, ep)
		}
		sort.Strings(extEpList)
		for idx, ep := range extEpList {
			dto.Nodes = append(dto.Nodes, GraphNode{
				ID:        fmt.Sprintf("ext_ep_%s", ep),
				Type:      NodeTypeExternalEndpoint,
				ParentID:  "ext_container",
				Ancestors: []string{"ext_container"},
				Depth:     1,
				Name:      ep,
				SortOrder: idx + 1 + len(extSysNames),
				Meta: map[string]any{
					"endpoint": ep,
				},
			})
		}
	}

	// 10. 聚合物理叶子依赖边
	type edgeKey struct {
		src string
		dst string
	}
	edgeMap := make(map[edgeKey]*GraphEdge)

	for _, dep := range dependencies {
		srcModID := uint64(dep.ConsumerElementID)
		if _, ok := moduleMap[srcModID]; !ok {
			continue
		}
		srcNodeID := fmt.Sprintf("mod_%d", srcModID)
		var dstNodeID string
		var kind string
		var dstModID *uint64
		var extSys string
		var srcProcID, dstProcID *uint64

		srcAPs := snap.BoundArchProcessIDs(dep.ConsumerElementID)
		srcProcID = snap.PrimaryArchProcessID(dep.ConsumerElementID)
		var sharedProcIDs []uint64

		if dep.IsExternal {
			sysName := strings.TrimSpace(dep.ExternalSystem)
			if sysName == "" {
				continue
			}
			dstNodeID = fmt.Sprintf("ext_sys_%s", sysName)
			kind = EdgeKindExternalUnregistered
			extSys = sysName
		} else if dep.ContractID != nil {
			// 物理视角：DISPATCH 契约依赖恒展开为消费者到各部署实现模块的真实进程间/内/混合连线 (ADR-16, ADR-36)
			var definerID *uint64
			if c, ok := contractMap[*dep.ContractID]; ok {
				dID := uint64(c.DefinerElementID)
				definerID = &dID
			}
			for _, impl := range contractImplsMap[*dep.ContractID] {
				if impl.ModuleElementID == nil || *impl.ModuleElementID == 0 {
					continue
				}
				implModID := uint64(*impl.ModuleElementID)
				implDstNodeID := fmt.Sprintf("mod_%d", implModID)
				implAPs := snap.BoundArchProcessIDs(*impl.ModuleElementID)
				implDstProcID := snap.PrimaryArchProcessID(*impl.ModuleElementID)
				implKind, implShared := classifyModuleEdgeProcessKind(srcAPs, implAPs)
				key := edgeKey{src: srcNodeID, dst: implDstNodeID}
				edge, exists := edgeMap[key]
				if !exists {
					edge = &GraphEdge{
						ID:               fmt.Sprintf("edge_%s_%s", srcNodeID, implDstNodeID),
						Kind:             implKind,
						SourceNodeID:     srcNodeID,
						TargetNodeID:     implDstNodeID,
						SrcModuleID:      srcModID,
						DstModuleID:      &implModID,
						SrcProcessID:     srcProcID,
						DstProcessID:     implDstProcID,
						SharedProcessIDs: implShared,
						ContractID:       dep.ContractID,
						ImplKey:          impl.ImplKey,
						DefinerModuleID:  definerID,
						Services:         make([]EdgeServiceItem, 0),
					}
					edgeMap[key] = edge
				}
				implSvcID := impl.ID
				edge.Services = append(edge.Services, EdgeServiceItem{
					ServiceID:    &implSvcID,
					ContractID:   dep.ContractID,
					ImplKey:      impl.ImplKey,
					ServiceName:  impl.ServiceName,
					DependencyID: dep.ID,
					Description:  dep.Description,
				})
			}
			continue
		} else {
			if dep.ServiceID == nil {
				continue
			}
			svcIDVal := *dep.ServiceID
			providerID, ok := svcProvideMap[svcIDVal]
			if !ok {
				if dep.ProviderElementID != nil {
					providerID = uint64(*dep.ProviderElementID)
				} else {
					continue
				}
			}
			dstNodeID = fmt.Sprintf("mod_%d", providerID)
			dstModID = &providerID
			dstAPs := snap.BoundArchProcessIDs(uint(providerID))
			dstProcID = snap.PrimaryArchProcessID(uint(providerID))

			kind, sharedProcIDs = classifyModuleEdgeProcessKind(srcAPs, dstAPs)
		}

		var depContractID *uint64
		var depImplKey string
		var definerModID *uint64
		if dep.Service != nil && dep.Service.ContractID != nil {
			depContractID = dep.Service.ContractID
			depImplKey = dep.Service.ImplKey
			if c, ok := contractMap[*dep.Service.ContractID]; ok {
				dID := uint64(c.DefinerElementID)
				definerModID = &dID
			}
		}

		svcName := ""
		if dep.Service != nil && dep.Service.ServiceName != "" {
			svcName = dep.Service.ServiceName
		} else if dep.ServiceID != nil {
			svcName = svcNameMap[*dep.ServiceID]
		}
		if svcName == "" && dep.IsExternal {
			svcName = dep.ExternalService
			if svcName == "" {
				svcName = dep.ExternalSystem
			}
		}

		key := edgeKey{src: srcNodeID, dst: dstNodeID}
		edge, exists := edgeMap[key]
		if !exists {
			edge = &GraphEdge{
				ID:               fmt.Sprintf("edge_%s_%s", srcNodeID, dstNodeID),
				Kind:             kind,
				SourceNodeID:     srcNodeID,
				TargetNodeID:     dstNodeID,
				SrcModuleID:      srcModID,
				DstModuleID:      dstModID,
				SrcProcessID:     srcProcID,
				DstProcessID:     dstProcID,
				SharedProcessIDs: sharedProcIDs,
				ContractID:       depContractID,
				ImplKey:          depImplKey,
				DefinerModuleID:  definerModID,
				Services:         make([]EdgeServiceItem, 0),
				ExternalSystem:   extSys,
			}
			edgeMap[key] = edge
		}

		edgeInstName := ""
		if dep.ContractID == nil && svcName != "" {
			edgeInstName = agentproto.ParseRuntimeServiceName(svcName).InstanceName
		}
		edge.Services = append(edge.Services, EdgeServiceItem{
			ServiceID:    dep.ServiceID,
			ContractID:   depContractID,
			ImplKey:      depImplKey,
			ServiceName:  svcName,
			InstanceName: edgeInstName,
			DependencyID: dep.ID,
			Description:  dep.Description,
		})
	}

	// 补充 Process.ExtraDownstreams 边: proc_<id> -> ext_ep_<ep>
	for _, item := range procExtraEps {
		srcNodeID := fmt.Sprintf("proc_%d", item.procID)
		dstNodeID := fmt.Sprintf("ext_ep_%s", item.ep)
		pCopy := item.procID
		key := edgeKey{src: srcNodeID, dst: dstNodeID}
		edge, exists := edgeMap[key]
		if !exists {
			edge = &GraphEdge{
				ID:           fmt.Sprintf("edge_%s_%s", srcNodeID, dstNodeID),
				Kind:         EdgeKindExternalUnregistered,
				SourceNodeID: srcNodeID,
				TargetNodeID: dstNodeID,
				SrcProcessID: &pCopy,
				Services:     make([]EdgeServiceItem, 0),
			}
			edgeMap[key] = edge
		}
		edge.Services = append(edge.Services, EdgeServiceItem{
			ServiceName: "TCP:" + item.ep,
			Description: "补充外部端点依赖",
		})
	}

	for _, edge := range edgeMap {
		dto.Edges = append(dto.Edges, *edge)
	}

	// 11. M30b V2：在 0 Module 或模块与物理混合态下，从 ProcessDependency 合成 PROCESS->PROCESS / REMOTE_LDC / OFFLINE 边
	if v2Enabled {
		eligibleAgentIDs := sharedAgentIDs
		if envAgentID > 0 {
			eligibleAgentIDs = []uint64{envAgentID}
		}
		if len(eligibleAgentIDs) > 0 {
			var procDeps []models.ProcessDependency
			if err := db.Where("agent_id IN ? AND status IN ?", eligibleAgentIDs, []string{models.PlacementStatusActive, models.PlacementStatusStale}).
				Order("consumer_arch_process_id ASC, service_name ASC, id ASC").
				Find(&procDeps).Error; err != nil {
				return err
			}

			hasExtContainer := false
			existingNodeIDs := make(map[string]bool, len(dto.Nodes))
			for _, n := range dto.Nodes {
				existingNodeIDs[n.ID] = true
				if n.ID == "ext_container" {
					hasExtContainer = true
				}
			}
			ensureExtContainer := func() {
				if !hasExtContainer {
					dto.Nodes = append(dto.Nodes, GraphNode{
						ID:        "ext_container",
						Type:      NodeTypeExternalContainer,
						ParentID:  "",
						Ancestors: []string{},
						Depth:     0,
						Name:      "外部依赖与网络端点",
						SortOrder: 9999,
					})
					hasExtContainer = true
					existingNodeIDs["ext_container"] = true
				}
			}

			v2EdgeMap := make(map[edgeKey]*GraphEdge)
			for _, dep := range procDeps {
				if !visibleArchProcIDs[dep.ConsumerArchProcessID] {
					continue
				}
				srcNodeID := fmt.Sprintf("proc_%d", dep.ConsumerArchProcessID)
				srcArchCopy := dep.ConsumerArchProcessID
				var dstNodeID, kind, extSys string
				var dstArchPtr *uint64

				switch dep.ProviderKind {
				case models.ProviderKindLocalEnrolled:
					if dep.ProviderArchProcessID == nil || *dep.ProviderArchProcessID == 0 || !visibleArchProcIDs[*dep.ProviderArchProcessID] {
						continue
					}
					dstArchCopy := *dep.ProviderArchProcessID
					dstArchPtr = &dstArchCopy
					dstNodeID = fmt.Sprintf("proc_%d", dstArchCopy)
					if srcArchCopy == dstArchCopy {
						kind = EdgeKindIntraProcess
					} else {
						kind = EdgeKindCrossProcess
					}
				case models.ProviderKindRemoteLDC:
					ensureExtContainer()
					remoteName := strings.TrimSpace(dep.RemoteNode)
					if remoteName == "" {
						remoteName = "remote-ldc"
					}
					dstNodeID = "remote_ldc_" + sanitizeVirtualNodeSuffix(remoteName)
					if !existingNodeIDs[dstNodeID] {
						dto.Nodes = append(dto.Nodes, GraphNode{
							ID:        dstNodeID,
							Type:      NodeTypeRemoteLDC,
							ParentID:  "ext_container",
							Ancestors: []string{"ext_container"},
							Depth:     1,
							Name:      remoteName,
							SortOrder: 9100,
						})
						existingNodeIDs[dstNodeID] = true
					}
					kind = EdgeKindExternalUnregistered
					extSys = remoteName
				default:
					ensureExtContainer()
					dstNodeID = "offline_provider_root"
					if !existingNodeIDs[dstNodeID] {
						dto.Nodes = append(dto.Nodes, GraphNode{
							ID:        dstNodeID,
							Type:      NodeTypeOfflineProvider,
							ParentID:  "ext_container",
							Ancestors: []string{"ext_container"},
							Depth:     1,
							Name:      "未上线 / 离线服务提供方",
							SortOrder: 9200,
						})
						existingNodeIDs[dstNodeID] = true
					}
					kind = EdgeKindExternalUnregistered
					extSys = "OFFLINE"
				}

				key := edgeKey{src: srcNodeID, dst: dstNodeID}
				edge, exists := v2EdgeMap[key]
				if !exists {
					edge = &GraphEdge{
						ID:             fmt.Sprintf("edge_phys_%s_%s", srcNodeID, dstNodeID),
						Kind:           kind,
						SourceNodeID:   srcNodeID,
						TargetNodeID:   dstNodeID,
						SrcProcessID:   &srcArchCopy,
						DstProcessID:   dstArchPtr,
						Services:       make([]EdgeServiceItem, 0),
						ExternalSystem: extSys,
					}
					v2EdgeMap[key] = edge
				}
				alreadySvc := false
				for _, item := range edge.Services {
					if item.ServiceName == dep.ServiceName {
						alreadySvc = true
						break
					}
				}
				if !alreadySvc {
					edge.Services = append(edge.Services, EdgeServiceItem{
						ServiceID:   dep.ServiceID,
						ServiceName: dep.ServiceName,
					})
				}
			}

			v2Keys := make([]edgeKey, 0, len(v2EdgeMap))
			for k := range v2EdgeMap {
				v2Keys = append(v2Keys, k)
			}
			sort.Slice(v2Keys, func(i, j int) bool {
				if v2Keys[i].src != v2Keys[j].src {
					return v2Keys[i].src < v2Keys[j].src
				}
				return v2Keys[i].dst < v2Keys[j].dst
			})
			for _, k := range v2Keys {
				dto.Edges = append(dto.Edges, *v2EdgeMap[k])
			}
		}

		if len(dto.Edges) > physicalMaxEdges {
			dto.Edges = dto.Edges[:physicalMaxEdges]
			dto.Truncated = true
			dto.TruncationReason = "PHYSICAL_SCALE_GUARD_500_2000"
		}
	}

	return nil
}

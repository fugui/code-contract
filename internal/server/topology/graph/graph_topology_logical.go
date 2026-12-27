package graph

import (
	"fmt"
	"sort"
	"strings"

	"code-contract/internal/server/topology/archsnap"
	"code-contract/models"
	"code-contract/pkg/agentproto"

	"gorm.io/gorm"
)

// buildLogicalTopologyGraph 逻辑架构视角分层树与叶子依赖边构建（基于 code-bench architecture_elements，兼容 module 直挂 subsystem）
func buildLogicalTopologyGraph(db *gorm.DB, productID uint, dto *TopologyGraphDTO) error {
	snap, err := archsnap.LoadProductArchSnapshot(db, productID)
	if err != nil {
		return err
	}

	var services []models.ModuleService
	svcQ := db.Model(&models.ModuleService{})
	if productID > 0 {
		svcQ = svcQ.Where("product_id = ?", productID)
	}
	if err := svcQ.Find(&services).Error; err != nil {
		return err
	}

	var contracts []models.ServiceContract
	scQ := db.Model(&models.ServiceContract{})
	if productID > 0 {
		scQ = scQ.Where("product_id = ?", productID)
	}
	_ = scQ.Find(&contracts).Error
	contractMap := make(map[uint64]models.ServiceContract, len(contracts))
	contractCountMap := make(map[uint64]int)
	implCountMap := make(map[uint64]int)
	for _, c := range contracts {
		contractMap[c.ID] = c
		contractCountMap[uint64(c.DefinerElementID)]++
	}

	svcProvideMap := make(map[uint64]uint64)                    // serviceID -> moduleID
	svcNameMap := make(map[uint64]string)                       // serviceID -> serviceName
	provideCountMap := make(map[uint64]int)                     // moduleID -> count
	contractImplsMap := make(map[uint64][]models.ModuleService) // contractID -> impl services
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
			if c, ok := contractMap[*svc.ContractID]; ok {
				implCountMap[uint64(c.DefinerElementID)]++
			}
		}
	}

	var dependencies []models.ModuleDependency
	depQ := db.Preload("Service").Preload("Contract")
	if productID > 0 {
		depQ = depQ.Where("product_id = ?", productID)
	}
	if err := depQ.Find(&dependencies).Error; err != nil {
		return err
	}

	// 计算每个平台元素的层级深度与祖先链（忽略最外层 product 根）
	elemNodeID := func(el models.PlatformArchElement) string {
		switch el.Type {
		case models.ArchElemTypeSubsystem:
			return fmt.Sprintf("sub_%d", el.ID)
		case models.ArchElemTypeGroup:
			return fmt.Sprintf("grp_%d", el.ID)
		case models.ArchElemTypeModule:
			return fmt.Sprintf("mod_%d", el.ID)
		default:
			return ""
		}
	}

	computeAncestors := func(el models.PlatformArchElement) (parentID string, ancestors []string) {
		chain := make([]string, 0, 4)
		cur := el.ParentID
		visited := map[uint]bool{el.ID: true}
		for cur != nil && *cur > 0 {
			if visited[*cur] {
				break
			}
			visited[*cur] = true
			p, ok := snap.ElementsByID[*cur]
			if !ok || p.Type == models.ArchElemTypeProduct {
				break
			}
			if nid := elemNodeID(p); nid != "" {
				chain = append(chain, nid)
			}
			cur = p.ParentID
		}
		// reverse chain so top-most ancestor comes first
		for i, j := 0, len(chain)-1; i < j; i, j = i+1, j-1 {
			chain[i], chain[j] = chain[j], chain[i]
		}
		if len(chain) > 0 {
			parentID = chain[len(chain)-1]
		}
		return parentID, chain
	}

	subIdx := 0
	grpIdx := 0
	modIdx := 0
	modElems := make(map[uint64]models.PlatformArchElement)

	for _, el := range snap.Elements {
		if el.Type == models.ArchElemTypeProduct {
			continue
		}
		parentID, ancestors := computeAncestors(el)
		depth := len(ancestors)
		ownLayer := 0
		if prof, hasProf := snap.ProfilesByElemID[el.ID]; hasProf {
			ownLayer = prof.LayerLevel
		}
		effLayer := snap.EffectiveLayer(el.ID)
		subID := uint(0)
		if sub := snap.SubsystemOf(el.ID); sub != nil {
			subID = sub.ID
		}

		switch el.Type {
		case models.ArchElemTypeSubsystem:
			subIdx++
			dto.Nodes = append(dto.Nodes, GraphNode{
				ID:        fmt.Sprintf("sub_%d", el.ID),
				Type:      NodeTypeSubsystem,
				ParentID:  "",
				Ancestors: []string{},
				Depth:     0,
				EntityID:  uint64(el.ID),
				Code:      el.Identifier,
				Name:      el.DisplayName(),
				SortOrder: subIdx,
				Meta: map[string]any{
					"description":           el.Description,
					"owner_id":              el.OwnerID,
					"layer_level":           ownLayer,
					"effective_layer_level": effLayer,
				},
			})
		case models.ArchElemTypeGroup:
			grpIdx++
			dto.Nodes = append(dto.Nodes, GraphNode{
				ID:        fmt.Sprintf("grp_%d", el.ID),
				Type:      NodeTypeFunctionalGroup,
				ParentID:  parentID,
				Ancestors: ancestors,
				Depth:     depth,
				EntityID:  uint64(el.ID),
				Code:      el.Identifier,
				Name:      el.DisplayName(),
				SortOrder: grpIdx,
				Meta: map[string]any{
					"level":        depth,
					"description":  el.Description,
					"subsystem_id": subID,
				},
			})
		case models.ArchElemTypeModule:
			modIdx++
			modID := uint64(el.ID)
			modElems[modID] = el
			boundAPs := snap.BoundArchProcessIDs(el.ID)
			isDeployed := len(boundAPs) > 0
			modKind := snap.ModuleKind(el.ID)
			meta := map[string]any{
				"is_deployed":           isDeployed,
				"module_kind":           modKind,
				"layer_level":           ownLayer,
				"effective_layer_level": effLayer,
				"provide_count":         provideCountMap[modID],
				"description":           el.Description,
				"subsystem_id":          subID,
			}
			if el.ParentID != nil {
				if p, ok := snap.ElementsByID[*el.ParentID]; ok && p.Type == models.ArchElemTypeGroup {
					meta["group_id"] = p.ID
				}
			}
			if modKind == models.ModuleKindContractLib {
				meta["contract_count"] = contractCountMap[modID]
				meta["impl_count"] = implCountMap[modID]
			}
			if isDeployed {
				meta["arch_process_id"] = boundAPs[0]
				meta["arch_process_ids"] = boundAPs
			}
			if el.OwnerID != nil {
				meta["owner_id"] = *el.OwnerID
			}
			dto.Nodes = append(dto.Nodes, GraphNode{
				ID:        fmt.Sprintf("mod_%d", el.ID),
				Type:      NodeTypeModule,
				ParentID:  parentID,
				Ancestors: ancestors,
				Depth:     depth,
				EntityID:  modID,
				Code:      el.Identifier,
				Name:      el.DisplayName(),
				SortOrder: modIdx,
				Meta:      meta,
			})
		}
	}

	// 4. 收集外部依赖节点 (EXTERNAL_CONTAINER + EXTERNAL_SYSTEM)
	externalSystems := make(map[string]bool)
	for _, dep := range dependencies {
		if dep.IsExternal && strings.TrimSpace(dep.ExternalSystem) != "" {
			externalSystems[strings.TrimSpace(dep.ExternalSystem)] = true
		}
	}

	if len(externalSystems) > 0 {
		dto.Nodes = append(dto.Nodes, GraphNode{
			ID:        "ext_container",
			Type:      NodeTypeExternalContainer,
			ParentID:  "",
			Ancestors: []string{},
			Depth:     0,
			Name:      "外部依赖系统",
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
	}

	// 5. 聚合逻辑叶子依赖边与实现边 (REALIZATION)
	type edgeKey struct {
		src  string
		dst  string
		kind string
	}
	edgeMap := make(map[edgeKey]*GraphEdge)

	// 5.1 生成实现边 REALIZATION (实现模块 -> 契约定义库)
	for _, svc := range services {
		if svc.ModuleElementID == nil || *svc.ModuleElementID == 0 {
			continue
		}
		modID := uint64(*svc.ModuleElementID)
		if svc.ContractID != nil && *svc.ContractID > 0 {
			if c, ok := contractMap[*svc.ContractID]; ok {
				srcNodeID := fmt.Sprintf("mod_%d", modID)
				definerID := uint64(c.DefinerElementID)
				dstNodeID := fmt.Sprintf("mod_%d", definerID)
				key := edgeKey{src: srcNodeID, dst: dstNodeID, kind: EdgeKindRealization}
				edge, exists := edgeMap[key]
				cID := c.ID
				if !exists {
					edge = &GraphEdge{
						ID:              fmt.Sprintf("edge_realization_%d_%d", modID, definerID),
						Kind:            EdgeKindRealization,
						SourceNodeID:    srcNodeID,
						TargetNodeID:    dstNodeID,
						SrcModuleID:     modID,
						DstModuleID:     &definerID,
						ContractID:      &cID,
						DefinerModuleID: &definerID,
						Services:        make([]EdgeServiceItem, 0),
					}
					edgeMap[key] = edge
				}
				sID := svc.ID
				desc := fmt.Sprintf("实现契约 %s (impl_key: %s)", c.ServiceName, svc.ImplKey)
				if svc.ServiceName != c.ServiceName {
					desc = fmt.Sprintf("实现契约 %s -> 运行期服务 %s (impl_key: %s)", c.ServiceName, svc.ServiceName, svc.ImplKey)
				}
				edge.Services = append(edge.Services, EdgeServiceItem{
					ServiceID:   &sID,
					ContractID:  &cID,
					ImplKey:     svc.ImplKey,
					ServiceName: svc.ServiceName,
					Description: desc,
				})
			}
		}
	}

	for _, dep := range dependencies {
		srcModID := uint64(dep.ConsumerElementID)
		srcNodeID := fmt.Sprintf("mod_%d", srcModID)
		var dstNodeID string
		var kind string
		var dstModID *uint64
		var extSys string
		var srcProcID, dstProcID *uint64
		var depContractID *uint64
		var depImplKey string
		var definerModID *uint64

		if _, ok := modElems[srcModID]; !ok {
			continue
		}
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
			// DISPATCH 契约依赖 -> 1) 聚合边 (X -> 接口库 A，供 AGG 模式展示)
			c, ok := contractMap[*dep.ContractID]
			if !ok {
				continue
			}
			dID := uint64(c.DefinerElementID)
			dstNodeID = fmt.Sprintf("mod_%d", dID)
			dstModID = &dID
			definerModID = &dID
			depContractID = dep.ContractID
			kind = EdgeKindCrossProcess

			// 2) 同步发射展开边 (X -> 各实际实现模块 B/C，携带 ImplKey 与运行期服务名，供 EXPAND 模式切换)
			for _, impl := range contractImplsMap[*dep.ContractID] {
				if impl.ModuleElementID == nil || *impl.ModuleElementID == 0 {
					continue
				}
				implModID := uint64(*impl.ModuleElementID)
				implDstNodeID := fmt.Sprintf("mod_%d", implModID)
				implAPs := snap.BoundArchProcessIDs(*impl.ModuleElementID)
				implProcID := snap.PrimaryArchProcessID(*impl.ModuleElementID)
				implKind, implShared := classifyModuleEdgeProcessKind(srcAPs, implAPs)
				expKey := edgeKey{src: srcNodeID, dst: implDstNodeID, kind: implKind}
				expEdge, expExists := edgeMap[expKey]
				if !expExists {
					expEdge = &GraphEdge{
						ID:               fmt.Sprintf("edge_%s_%s", srcNodeID, implDstNodeID),
						Kind:             implKind,
						SourceNodeID:     srcNodeID,
						TargetNodeID:     implDstNodeID,
						SrcModuleID:      srcModID,
						DstModuleID:      &implModID,
						SrcProcessID:     srcProcID,
						DstProcessID:     implProcID,
						SharedProcessIDs: implShared,
						ContractID:       dep.ContractID,
						ImplKey:          impl.ImplKey,
						DefinerModuleID:  definerModID,
						Services:         make([]EdgeServiceItem, 0),
					}
					edgeMap[expKey] = expEdge
				}
				depSrc := normalizeDepSource(dep.DepSource)
				mergeEdgeDepSource(expEdge, depSrc)
				implSvcID := impl.ID
				expEdge.Services = append(expEdge.Services, EdgeServiceItem{
					ServiceID:    &implSvcID,
					ContractID:   dep.ContractID,
					ImplKey:      impl.ImplKey,
					ServiceName:  impl.ServiceName,
					InstanceName: agentproto.ParseRuntimeServiceName(impl.ServiceName).InstanceName,
					DependencyID: dep.ID,
					DepSource:    depSrc,
					Description:  dep.Description,
				})
			}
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

			if dep.Service != nil && dep.Service.ContractID != nil {
				depContractID = dep.Service.ContractID
				depImplKey = dep.Service.ImplKey
				if c, ok := contractMap[*dep.Service.ContractID]; ok {
					dID := uint64(c.DefinerElementID)
					definerModID = &dID
				}
			}

			kind, sharedProcIDs = classifyModuleEdgeProcessKind(srcAPs, dstAPs)
		}

		svcName := ""
		if dep.ContractID != nil {
			if c, ok := contractMap[*dep.ContractID]; ok {
				svcName = c.ServiceName
			}
		} else if dep.Service != nil && dep.Service.ServiceName != "" {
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

		key := edgeKey{src: srcNodeID, dst: dstNodeID, kind: kind}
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
		depSrc := normalizeDepSource(dep.DepSource)
		mergeEdgeDepSource(edge, depSrc)
		edge.Services = append(edge.Services, EdgeServiceItem{
			ServiceID:    dep.ServiceID,
			ContractID:   depContractID,
			ImplKey:      depImplKey,
			ServiceName:  svcName,
			InstanceName: edgeInstName,
			DependencyID: dep.ID,
			DepSource:    depSrc,
			Description:  dep.Description,
		})
	}

	for _, edge := range edgeMap {
		dto.Edges = append(dto.Edges, *edge)
	}

	return nil
}

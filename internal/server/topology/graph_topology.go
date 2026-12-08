package topology

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"sort"
	"strings"

	"code-contract/models"
	"code-contract/pkg/agentproto"
	"gorm.io/gorm"
)

// GraphNodeType 全系统分层拓扑节点类型枚举 (零 Agent)
type GraphNodeType string

const (
	NodeTypeSubsystem             GraphNodeType = "SUBSYSTEM"
	NodeTypeFunctionalGroup       GraphNodeType = "FUNCTIONAL_GROUP"
	NodeTypeModule                GraphNodeType = "MODULE"
	NodeTypeExternalContainer     GraphNodeType = "EXTERNAL_CONTAINER"
	NodeTypeExternalSystem        GraphNodeType = "EXTERNAL_SYSTEM"
	NodeTypeProcessGroup          GraphNodeType = "PROCESS_GROUP"
	NodeTypeProcess               GraphNodeType = "PROCESS"
	NodeTypeUndeployedContainer   GraphNodeType = "UNDEPLOYED_CONTAINER"
	NodeTypeExternalEndpoint      GraphNodeType = "EXTERNAL_ENDPOINT"
	NodeTypeRemoteLDC             GraphNodeType = "REMOTE_LDC"
	NodeTypeOfflineProvider       GraphNodeType = "OFFLINE_PROVIDER"
	NodeTypeUnregisteredInterface GraphNodeType = "UNREGISTERED_INTERFACE" // 前端一致性叠加态按需动态注入

	EdgeKindRealization                   = "REALIZATION"
	TopologyPhysicalGroupModeSubsystem    = "SUBSYSTEM"
	TopologyPhysicalGroupModeProcessGroup = "PROCESS_GROUP"
	physicalMaxProcessNodes               = 500
	physicalDefaultCollapseThresh         = 150
	physicalMaxEdges                      = 2000
)

var ErrInvalidTopologyGroupMode = errors.New("物理拓扑聚类模式参数非法，仅允许 SUBSYSTEM 或 PROCESS_GROUP")

// TopologyGraphOptions 构建全系统拓扑图的可选参数
type TopologyGraphOptions struct {
	EnvAgentID uint64
	GroupMode  string
}

// GraphNode 复合图节点传输对象
type GraphNode struct {
	ID        string         `json:"id"`                  // 唯一标识: "sub_1", "grp_10", "mod_101", "pgrp_交易核心", "proc_7"
	Type      GraphNodeType  `json:"type"`                // 节点类型枚举（严禁出现 AGENT）
	ParentID  string         `json:"parent_id,omitempty"` // 父节点 ID，顶层节点 (depth=0) 为空字符串
	Ancestors []string       `json:"ancestors"`           // 从顶层祖先至直接父节点的有序 ID 数组，加速前端 rep() 计算
	Depth     int            `json:"depth"`               // 所在层级深度 (0: 顶层子系统/进程组/虚拟根容器)
	EntityID  uint64         `json:"entity_id,omitempty"` // 对应业务数据库主键 (Subsystem.ID, Module.ID, Process.ID)
	Code      string         `json:"code,omitempty"`      // 业务编码 (如 "TRADE_SYS", "MOD_ORDER")
	Name      string         `json:"name"`                // 展示名称
	SortOrder int            `json:"sort_order"`          // 排序权重，供 ELK considerModelOrder 保持排版稳定
	Meta      map[string]any `json:"meta,omitempty"`      // 视图专有元数据 (如 endpoint, listen_port, provide_count, owner_name；严禁含 agent_id)
}

// EdgeServiceItem 底层服务契约明细
type EdgeServiceItem struct {
	ServiceID    *uint64 `json:"service_id,omitempty"`
	ContractID   *uint64 `json:"contract_id,omitempty"`
	ImplKey      string  `json:"impl_key,omitempty"`
	ServiceName  string  `json:"service_name"`
	InstanceName string  `json:"instance_name,omitempty"`
	DependencyID uint64  `json:"dependency_id,omitempty"`
	DepSource    string  `json:"dep_source,omitempty"`
	Description  string  `json:"description,omitempty"`
}

// GraphEdge 原子叶子依赖边传输对象
type GraphEdge struct {
	ID               string            `json:"id"`                      // 如 "edge_mod_101_mod_102" 或 "edge_mod_101_ext_sys_WeChatPay"
	Kind             string            `json:"kind"`                    // CROSS_PROCESS | INTRA_PROCESS | EXTERNAL_UNREGISTERED | UNDEPLOYED | REALIZATION | SCHEMA_IMPORT
	SourceNodeID     string            `json:"source_node_id"`          // 源叶子节点 ID ("mod_101" 或 "proc_7")
	TargetNodeID     string            `json:"target_node_id"`          // 目标叶子节点 ID ("mod_102" / "ext_sys_WeChatPay" / "ext_ep_10.0.0.8:3306")
	SrcModuleID      uint64            `json:"src_module_id,omitempty"` // 关联源功能模块 ID
	DstModuleID      *uint64           `json:"dst_module_id,omitempty"` // 关联目标功能模块 ID (外部为 nil)
	SrcProcessID     *uint64           `json:"src_process_id,omitempty"`
	DstProcessID     *uint64           `json:"dst_process_id,omitempty"`
	SharedProcessIDs []uint64          `json:"shared_process_ids,omitempty"`
	ContractID       *uint64           `json:"contract_id,omitempty"`
	ImplKey          string            `json:"impl_key,omitempty"`
	DefinerModuleID  *uint64           `json:"definer_module_id,omitempty"`
	DepSource        string            `json:"dep_source,omitempty"`
	DecisionLocked   bool              `json:"decision_locked,omitempty"`
	Services         []EdgeServiceItem `json:"services"` // 聚合的底层服务调用清单
	ExternalSystem   string            `json:"external_system,omitempty"`
}

// TopologyGraphDTO 全量架构拓扑图响应载荷
type TopologyGraphDTO struct {
	View             string      `json:"view"`                 // LOGICAL | PHYSICAL
	GroupMode        string      `json:"group_mode,omitempty"` // SUBSYSTEM | PROCESS_GROUP (仅 PHYSICAL 视角)
	ModelVersion     string      `json:"model_version"`        // 基于规范化 nodes+edges 计算的 SHA-256 内容指纹 (如 "v1-LOGICAL-9f86d081884c7d65")
	StructureVersion string      `json:"structure_version"`    // 仅基于排序后的 (id, parent_id) 树结构计算的 SHA-256 指纹 (如 "s1-LOGICAL-a1b2c3d4e5f60718")
	Nodes            []GraphNode `json:"nodes"`
	Edges            []GraphEdge `json:"edges"`
	Truncated        bool        `json:"truncated,omitempty"`
	TruncationReason string      `json:"truncation_reason,omitempty"`
	DefaultCollapsed bool        `json:"default_collapsed,omitempty"`
	ProcessNodeCount int         `json:"process_node_count,omitempty"`
}

func isDiscoveryV2Enabled(db *gorm.DB) bool {
	if db == nil {
		return true
	}
	var setting models.ModuleSetting
	if err := db.Select("setting_val").Where("setting_key = ?", "discovery.v2_enabled").First(&setting).Error; err != nil {
		return true
	}
	v := strings.TrimSpace(strings.ToLower(setting.SettingVal))
	return v != "false" && v != "0"
}

func sanitizeVirtualNodeSuffix(raw string) string {
	cleaned := strings.TrimSpace(raw)
	if cleaned == "" {
		return "unknown"
	}
	cleaned = nonCodeCharsPattern.ReplaceAllString(cleaned, "_")
	cleaned = strings.Trim(cleaned, "_")
	if cleaned == "" {
		return "unknown"
	}
	return cleaned
}

// extractHostFromEndpoint 提取 Agent 端点中的 Hostname/IP（兼容 http(s):// 或裸 host:port）
func extractHostFromEndpoint(ep string) string {
	ep = strings.TrimSpace(ep)
	if ep == "" {
		return "127.0.0.1"
	}
	if strings.Contains(ep, "://") {
		u, err := url.Parse(ep)
		if err == nil && u.Hostname() != "" {
			return u.Hostname()
		}
	}
	if host, _, err := net.SplitHostPort(ep); err == nil && host != "" {
		return host
	}
	return ep
}

func classifyModuleEdgeProcessKind(srcAPs, dstAPs []uint64) (string, []uint64) {
	if len(srcAPs) == 0 || len(dstAPs) == 0 {
		return "UNDEPLOYED", nil
	}
	dstSet := make(map[uint64]bool, len(dstAPs))
	for _, id := range dstAPs {
		dstSet[id] = true
	}
	srcUnique := make(map[uint64]bool, len(srcAPs))
	var shared []uint64
	for _, id := range srcAPs {
		if srcUnique[id] {
			continue
		}
		srcUnique[id] = true
		if dstSet[id] {
			shared = append(shared, id)
		}
	}
	sort.Slice(shared, func(i, j int) bool { return shared[i] < shared[j] })
	if len(shared) == 0 {
		return EdgeKindCrossProcess, nil
	}
	if len(shared) == len(srcUnique) && len(shared) == len(dstSet) {
		return EdgeKindIntraProcess, shared
	}
	return EdgeKindHybridProcess, shared
}

// BuildTopologyGraph 构建全系统分层复合架构拓扑图 (默认 product_id=0)
func BuildTopologyGraph(db *gorm.DB, view string, envAgentIDs ...uint64) (*TopologyGraphDTO, error) {
	return BuildTopologyGraphForProduct(db, 0, view, envAgentIDs...)
}

// BuildTopologyGraphForProduct 按 product_id 隔离构建分层复合架构拓扑图 (支持 LOGICAL / PHYSICAL 视角)。
func BuildTopologyGraphForProduct(db *gorm.DB, productID uint, view string, envAgentIDs ...uint64) (*TopologyGraphDTO, error) {
	var envAgentID uint64
	if len(envAgentIDs) > 0 {
		envAgentID = envAgentIDs[0]
	}
	return BuildTopologyGraphForProductWithOptions(db, productID, view, TopologyGraphOptions{
		EnvAgentID: envAgentID,
	})
}

// BuildTopologyGraphForProductWithOptions 按 product_id 与聚类选项构建分层复合架构拓扑图 (ADR-36 M55)。
func BuildTopologyGraphForProductWithOptions(db *gorm.DB, productID uint, view string, opts TopologyGraphOptions) (*TopologyGraphDTO, error) {
	if view != TopologyViewLogical && view != TopologyViewPhysical {
		return nil, ErrInvalidTopologyView
	}

	groupMode := strings.ToUpper(strings.TrimSpace(opts.GroupMode))
	if view == TopologyViewPhysical {
		if groupMode == "" {
			groupMode = TopologyPhysicalGroupModeSubsystem
		} else if groupMode != TopologyPhysicalGroupModeSubsystem && groupMode != TopologyPhysicalGroupModeProcessGroup {
			return nil, ErrInvalidTopologyGroupMode
		}
	} else {
		groupMode = ""
	}

	dto := &TopologyGraphDTO{
		View:      view,
		GroupMode: groupMode,
		Nodes:     make([]GraphNode, 0),
		Edges:     make([]GraphEdge, 0),
	}

	if view == TopologyViewLogical {
		if err := buildLogicalTopologyGraph(db, productID, dto); err != nil {
			return nil, err
		}
	} else {
		if err := buildPhysicalTopologyGraph(db, productID, dto, opts.EnvAgentID, groupMode); err != nil {
			return nil, err
		}
	}

	// 规范化确定性排序
	sort.Slice(dto.Nodes, func(i, j int) bool {
		if dto.Nodes[i].Depth != dto.Nodes[j].Depth {
			return dto.Nodes[i].Depth < dto.Nodes[j].Depth
		}
		if dto.Nodes[i].Type != dto.Nodes[j].Type {
			return dto.Nodes[i].Type < dto.Nodes[j].Type
		}
		return dto.Nodes[i].ID < dto.Nodes[j].ID
	})

	sort.Slice(dto.Edges, func(i, j int) bool {
		if dto.Edges[i].SourceNodeID != dto.Edges[j].SourceNodeID {
			return dto.Edges[i].SourceNodeID < dto.Edges[j].SourceNodeID
		}
		return dto.Edges[i].TargetNodeID < dto.Edges[j].TargetNodeID
	})

	for i := range dto.Edges {
		sort.Slice(dto.Edges[i].Services, func(a, b int) bool {
			if dto.Edges[i].Services[a].ServiceName != dto.Edges[i].Services[b].ServiceName {
				return dto.Edges[i].Services[a].ServiceName < dto.Edges[i].Services[b].ServiceName
			}
			return dto.Edges[i].Services[a].DependencyID < dto.Edges[i].Services[b].DependencyID
		})
	}

	// 计算 SHA-256 强内容指纹作为 ModelVersion 与 ETag
	canonicalJSON, err := json.Marshal(struct {
		Nodes []GraphNode `json:"nodes"`
		Edges []GraphEdge `json:"edges"`
	}{
		Nodes: dto.Nodes,
		Edges: dto.Edges,
	})
	if err != nil {
		return nil, fmt.Errorf("序列化拓扑图内容计算指纹失败: %w", err)
	}

	sum := sha256.Sum256(canonicalJSON)
	dto.ModelVersion = fmt.Sprintf("v1-%s-%x", view, sum[:8])

	// 计算仅对排序后的 (id, parent_id) 行序列的 SHA-256 树结构指纹 (F-04.3, ADR-15)
	structPairs := make([]string, 0, len(dto.Nodes))
	for _, n := range dto.Nodes {
		structPairs = append(structPairs, n.ID+"|"+n.ParentID)
	}
	sort.Strings(structPairs)
	structHasher := sha256.New()
	for _, row := range structPairs {
		_, _ = structHasher.Write([]byte(row))
		_, _ = structHasher.Write([]byte{'\n'})
	}
	structSum := structHasher.Sum(nil)
	dto.StructureVersion = fmt.Sprintf("s1-%s-%x", view, structSum[:8])

	return dto, nil
}

// buildLogicalTopologyGraph 逻辑架构视角分层树与叶子依赖边构建（基于 code-bench architecture_elements，兼容 module 直挂 subsystem）
func buildLogicalTopologyGraph(db *gorm.DB, productID uint, dto *TopologyGraphDTO) error {
	snap, err := LoadProductArchSnapshot(db, productID)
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
	snap, err := LoadProductArchSnapshot(db, productID)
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
						effectiveIP = extractHostFromEndpoint(envAgent.Endpoint)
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

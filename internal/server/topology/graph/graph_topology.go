package graph

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"code-contract/internal/server/topology/archsnap"
	"code-contract/models"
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
	cleaned = archsnap.NonCodeCharsPattern.ReplaceAllString(cleaned, "_")
	cleaned = strings.Trim(cleaned, "_")
	if cleaned == "" {
		return "unknown"
	}
	return cleaned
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

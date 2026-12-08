package models

import (
	"time"

	"code-contract/config"
	"gorm.io/datatypes"
)

// ArchProcessGroup 全局架构物理进程组蓝图表 (contract_arch_process_groups)
type ArchProcessGroup struct {
	ID          uint64        `gorm:"primaryKey;autoIncrement" json:"id"`
	ProductID   uint          `gorm:"not null;default:0;uniqueIndex:uk_contract_arch_pgrp_code,priority:1;uniqueIndex:uk_contract_arch_pgrp_name,priority:1;index:idx_contract_arch_pgrp_product" json:"product_id"`
	Code        string        `gorm:"size:64;not null;uniqueIndex:uk_contract_arch_pgrp_code,priority:2" json:"code"` // 产品域内唯一大写编码，如 "CORE_TRADE"
	Name        string        `gorm:"size:128;not null;uniqueIndex:uk_contract_arch_pgrp_name,priority:2" json:"name"`
	SortOrder   int           `gorm:"not null;default:0" json:"sort_order"`
	Description string        `gorm:"type:text" json:"description"`
	Processes   []ArchProcess `gorm:"foreignKey:GroupID;constraint:OnUpdate:CASCADE,OnDelete:SET NULL" json:"processes,omitempty"`
	CreatedBy   uint          `gorm:"not null;default:0" json:"created_by"`
	UpdatedBy   uint          `gorm:"not null;default:0" json:"updated_by"`
	CreatedAt   time.Time     `json:"created_at"`
	UpdatedAt   time.Time     `json:"updated_at"`
}

func (ArchProcessGroup) TableName() string { return config.TablePrefix + "arch_process_groups" }

// ArchProcess 角色、生命周期与来源常量 (ADR-24)
const (
	ArchProcRoleUnknown    = "UNKNOWN"
	ArchProcRoleServer     = "SERVER"
	ArchProcRoleClientOnly = "CLIENT_ONLY"
	ArchProcRoleDual       = "DUAL"

	ArchProcLifecycleProvisional = "PROVISIONAL"
	ArchProcLifecycleConfirmed   = "CONFIRMED"

	ArchProcOriginManual    = "MANUAL"
	ArchProcOriginDiscovery = "DISCOVERY"
	ArchProcOriginMigrated  = "MIGRATED"
)

// ArchProcess 全局架构标准业务进程蓝图表 (contract_arch_processes)
type ArchProcess struct {
	ID                      uint64                 `gorm:"primaryKey;autoIncrement" json:"id"`
	ProductID               uint                   `gorm:"not null;default:0;uniqueIndex:uk_contract_arch_proc_code,priority:1;index:idx_contract_arch_proc_fp,priority:1;index:idx_contract_arch_proc_product" json:"product_id"`
	GroupID                 *uint64                `gorm:"index:idx_contract_arch_proc_group" json:"group_id,omitempty"`
	Group                   *ArchProcessGroup      `gorm:"foreignKey:GroupID;constraint:OnUpdate:CASCADE,OnDelete:SET NULL" json:"group,omitempty"`
	Code                    string                 `gorm:"size:64;not null;uniqueIndex:uk_contract_arch_proc_code,priority:2" json:"code"` // 产品域内唯一标准进程编码，如 "sut-order"
	Name                    string                 `gorm:"size:128;not null;index:idx_contract_arch_proc_name" json:"name"`
	DefaultListenPort       int                    `gorm:"not null;default:0;check:chk_contract_arch_proc_port,default_listen_port >= 0 AND default_listen_port <= 65535" json:"default_listen_port"` // 0 表示纯客户端进程；1..65535 为默认监听端口
	DefaultCmdPattern       string                 `gorm:"size:512;not null;default:''" json:"default_cmd_pattern"`                                                                                   // 默认 /proc/<pid>/cmdline 匹配特征
	DefaultExtraDownstreams datatypes.JSON         `gorm:"type:jsonb;not null;default:'[]'" json:"default_extra_downstreams"`                                                                         // 默认补充下游 ["IP:Port"]
	DeclaredRole            string                 `gorm:"size:16;not null;default:'UNKNOWN'" json:"declared_role"`
	IdentityFingerprint     string                 `gorm:"size:64;not null;default:'';index:idx_contract_arch_proc_fp,priority:3" json:"identity_fingerprint"`
	FingerprintVersion      int16                  `gorm:"not null;default:0;index:idx_contract_arch_proc_fp,priority:2" json:"fingerprint_version"`
	Lifecycle               string                 `gorm:"size:16;not null;default:'CONFIRMED'" json:"lifecycle"`
	Origin                  string                 `gorm:"size:16;not null;default:'MANUAL'" json:"origin"`
	OriginAgentID           *uint64                `gorm:"index:idx_contract_arch_proc_origin_agent" json:"origin_agent_id,omitempty"`
	SortOrder               int                    `gorm:"not null;default:0" json:"sort_order"`
	Description             string                 `gorm:"type:text" json:"description"`
	Bindings                []ModuleProcessBinding `gorm:"foreignKey:ArchProcessID;constraint:OnUpdate:CASCADE,OnDelete:CASCADE" json:"bindings,omitempty"`
	Modules                 []ArchElementSummary   `gorm:"-" json:"modules,omitempty"`
	CreatedBy               uint                   `gorm:"not null;default:0" json:"created_by"`
	UpdatedBy               uint                   `gorm:"not null;default:0" json:"updated_by"`
	CreatedAt               time.Time              `json:"created_at"`
	UpdatedAt               time.Time              `json:"updated_at"`
}

func (ArchProcess) TableName() string { return config.TablePrefix + "arch_processes" }

// GroupIDVal 安全读取可选 GroupID 值（未分组返回 0）。
func (p ArchProcess) GroupIDVal() uint64 {
	if p.GroupID == nil {
		return 0
	}
	return *p.GroupID
}

// Module 模块类型常量 (ADR-16, ADR-36 驻留 contract_arch_profiles.module_kind)
const (
	ModuleKindBusiness    = "BUSINESS"
	ModuleKindContractLib = "CONTRACT_LIB"
)

// ServiceContract 多实现服务契约定义表 (contract_service_contracts, ADR-16, ADR-36)
const (
	ContractProvideModeMultiImpl = "MULTI_IMPL"
)

type ServiceContract struct {
	ID               uint64              `gorm:"primaryKey;autoIncrement" json:"id"`
	ProductID        uint                `gorm:"not null;default:0;uniqueIndex:uk_contract_svc_contract_name,priority:1;index:idx_contract_svc_contract_product" json:"product_id"`
	ServiceName      string              `gorm:"size:128;not null;uniqueIndex:uk_contract_svc_contract_name,priority:2" json:"service_name"` // 格式 {package}.{serviceName}
	DefinerElementID uint                `gorm:"column:definer_element_id;not null;index:idx_contract_svc_contract_definer" json:"definer_module_id"`
	DefinerModule    *ArchElementSummary `gorm:"-" json:"definer_module,omitempty"`
	ProvideMode      string              `gorm:"size:16;not null;default:'MULTI_IMPL'" json:"provide_mode"`
	ImplKeyLabel     string              `gorm:"size:64;not null;default:''" json:"impl_key_label"`
	Description      string              `gorm:"type:text" json:"description"`
	CreatedBy        uint                `gorm:"not null;default:0" json:"created_by"`
	UpdatedBy        uint                `gorm:"not null;default:0" json:"updated_by"`
	CreatedAt        time.Time           `json:"created_at"`
	UpdatedAt        time.Time           `json:"updated_at"`
}

func (ServiceContract) TableName() string { return config.TablePrefix + "service_contracts" }

// DownstreamConsumer 被下游模块依赖结构化摘要
type DownstreamConsumer struct {
	ModuleID      uint64 `json:"module_id"`
	ModuleName    string `json:"module_name"`
	ModuleCode    string `json:"module_code"`
	SubsystemName string `json:"subsystem_name,omitempty"`
}

// ModuleService 来源与 .pb 撮合置信度常量 (ADR-24)
const (
	ServiceSourceManual        = "MANUAL"
	ServiceSourceCSGDiscovered = "CSG_DISCOVERED"
	ServiceSourceMigrated      = "MIGRATED"

	ProtoMatchConfNone        = "NONE"
	ProtoMatchConfFingerprint = "FINGERPRINT"
	ProtoMatchConfHeuristic   = "HEURISTIC"
	ProtoMatchConfExact       = "EXACT"
	ProtoMatchConfManual      = "MANUAL"
)

// Uint64Ptr 构造 uint64 指针辅助函数
func Uint64Ptr(v uint64) *uint64 {
	return &v
}

// ModuleService 模块级对外供给服务契约表 (contract_module_services, ADR-36 软引用 architecture_elements)
type ModuleService struct {
	ID                   uint64               `gorm:"primaryKey;autoIncrement" json:"id"`
	ProductID            uint                 `gorm:"not null;default:0;index:idx_contract_mod_svc_product" json:"product_id"`
	ModuleElementID      *uint                `gorm:"column:module_element_id;index:idx_contract_mod_svc_mod" json:"module_id,omitempty"`
	Module               *ArchElementSummary  `gorm:"-" json:"module,omitempty"`
	ContractID           *uint64              `gorm:"index:idx_contract_mod_svc_contract" json:"contract_id,omitempty"` // 指向多实现服务契约 (ADR-16)，NULL 表示独占服务 (EXCLUSIVE)
	Contract             *ServiceContract     `gorm:"foreignKey:ContractID;constraint:OnUpdate:CASCADE,OnDelete:RESTRICT" json:"contract,omitempty"`
	ServiceName          string               `gorm:"size:128;not null" json:"service_name"`
	ProtoServiceName     string               `gorm:"size:128;not null;default:'';index:idx_contract_mod_svc_proto_name" json:"proto_service_name"`
	ImplKey              string               `gorm:"size:64;not null;default:''" json:"impl_key"`
	IsCustomServiceName  bool                 `gorm:"not null;default:false" json:"is_custom_service_name"`
	Source               string               `gorm:"size:24;not null;default:'MANUAL'" json:"source"`
	ProtoMatchConfidence string               `gorm:"size:16;not null;default:'NONE'" json:"proto_match_confidence"`
	ProtoSuggestedName   string               `gorm:"size:128;not null;default:''" json:"proto_suggested_name"`
	ClaimedAt            *time.Time           `json:"claimed_at,omitempty"`
	ClaimedBy            uint                 `gorm:"not null;default:0" json:"claimed_by"`
	AutoClaimed          bool                 `gorm:"not null;default:false" json:"auto_claimed"`
	ClaimLocked          bool                 `gorm:"not null;default:false" json:"claim_locked"`
	ContractServiceName  string               `gorm:"-" json:"contract_service_name,omitempty"`
	DiffIgnorePaths      datatypes.JSON       `gorm:"type:jsonb;not null;default:'[]'" json:"diff_ignore_paths"`
	IsNoiseService       bool                 `gorm:"not null;default:false;index:idx_contract_mod_svc_noise" json:"is_noise_service"`
	Description          string               `gorm:"type:text" json:"description"`
	DownstreamCount      int                  `gorm:"-" json:"downstream_count"`
	DownstreamModules    []string             `gorm:"-" json:"downstream_modules,omitempty"`
	DownstreamConsumers  []DownstreamConsumer `gorm:"-" json:"downstream_consumers,omitempty"`
	CreatedBy            uint                 `gorm:"not null;default:0" json:"created_by"`
	CreatedAt            time.Time            `json:"created_at"`
	UpdatedAt            time.Time            `json:"updated_at"`
}

// IsClaimed 返回该服务身份是否已被逻辑模块认领
func (m ModuleService) IsClaimed() bool {
	return m.ModuleElementID != nil && *m.ModuleElementID > 0
}

// ModuleElementIDVal 安全返回认领模块元素 ID（未认领时返回 0）
func (m ModuleService) ModuleElementIDVal() uint {
	if m.ModuleElementID == nil {
		return 0
	}
	return *m.ModuleElementID
}

// ModuleIDVal 兼容返回认领模块元素 ID（uint64）
func (m ModuleService) ModuleIDVal() uint64 {
	return uint64(m.ModuleElementIDVal())
}

func (ModuleService) TableName() string { return config.TablePrefix + "module_services" }

// ModuleDependency 逻辑依赖来源常量 (ADR-38 M66)
const (
	DepSourceManual       = "MANUAL"
	DepSourceAutoCSGSynth = "AUTO_CSG_SYNTH"
	DepSourceAutoRPCAttr  = "AUTO_RPC_ATTR"
)

// ModuleDependency 模块间服务依赖关系表 (contract_module_dependencies, ADR-36 软引用 architecture_elements)
type ModuleDependency struct {
	ID                uint64              `gorm:"primaryKey;autoIncrement" json:"id"`
	ProductID         uint                `gorm:"not null;default:0;index:idx_contract_dep_product" json:"product_id"`
	ConsumerElementID uint                `gorm:"column:consumer_element_id;not null;uniqueIndex:uk_contract_dep_tuple,priority:1;index:idx_contract_dep_consumer" json:"consumer_module_id"`
	ConsumerModule    *ArchElementSummary `gorm:"-" json:"consumer_module,omitempty"`
	IsExternal        bool                `gorm:"not null;default:false;index:idx_contract_dep_external" json:"is_external"`
	ExternalSystem    string              `gorm:"size:128;not null;default:''" json:"external_system"`
	ExternalService   string              `gorm:"size:128;not null;default:''" json:"external_service"`
	ServiceID         *uint64             `gorm:"uniqueIndex:uk_contract_dep_tuple,priority:2;index:idx_contract_dep_service" json:"service_id,omitempty"`
	Service           *ModuleService      `gorm:"foreignKey:ServiceID;constraint:OnUpdate:CASCADE,OnDelete:RESTRICT" json:"service,omitempty"`
	ContractID        *uint64             `gorm:"index:idx_contract_dep_contract" json:"contract_id,omitempty"`
	Contract          *ServiceContract    `gorm:"foreignKey:ContractID;constraint:OnUpdate:CASCADE,OnDelete:CASCADE" json:"contract,omitempty"`
	ProviderElementID *uint               `gorm:"column:provider_element_id;index:idx_contract_dep_provider" json:"provider_module_id,omitempty"`
	ProviderModule    *ArchElementSummary `gorm:"-" json:"provider_module,omitempty"`
	DepSource         string              `gorm:"size:24;not null;default:'MANUAL'" json:"dep_source"`
	Description       string              `gorm:"type:text" json:"description"`
	CreatedBy         uint                `gorm:"not null;default:0" json:"created_by"`
	CreatedAt         time.Time           `json:"created_at"`
	UpdatedAt         time.Time           `json:"updated_at"`
}

func (ModuleDependency) TableName() string { return config.TablePrefix + "module_dependencies" }

// TopologyLayout 拓扑画布双层布局表 (contract_topology_layouts)，位置层 + 视角层分离 (ADR-15 v1.1.0 §4.2)
type TopologyLayout struct {
	ID               uint64         `gorm:"primaryKey;autoIncrement" json:"id"`
	ProductID        uint           `gorm:"not null;default:0;index:idx_contract_topo_layout_product" json:"product_id"`
	Scope            string         `gorm:"size:16;not null;default:'PRIVATE';index:idx_contract_topo_layout_owner_view,priority:3" json:"scope"` // SHARED | PRIVATE
	View             string         `gorm:"size:16;not null;index:idx_contract_topo_layout_owner_view,priority:2" json:"view"`                    // LOGICAL | PHYSICAL
	OwnerID          *uint          `gorm:"index:idx_contract_topo_layout_owner_view,priority:1" json:"owner_id"`
	Owner            *User          `gorm:"foreignKey:OwnerID;constraint:OnUpdate:CASCADE,OnDelete:CASCADE" json:"owner,omitempty"`
	Name             string         `gorm:"size:128;not null" json:"name"`
	Description      string         `gorm:"size:512;not null;default:''" json:"description"`
	FocusScope       string         `gorm:"size:64;not null;default:'GLOBAL'" json:"focus_scope"`
	IsDefault        bool           `gorm:"not null;default:false" json:"is_default"`
	SchemaVersion    int            `gorm:"not null;default:1" json:"schema_version"`
	StructureVersion string         `gorm:"size:64;not null;default:''" json:"structure_version"`
	Revision         int            `gorm:"not null;default:1" json:"revision"`
	NodePositions    datatypes.JSON `gorm:"type:jsonb;not null;default:'{}'" json:"node_positions"`
	ExpandState      datatypes.JSON `gorm:"type:jsonb;not null;default:'{}'" json:"expand_state"`
	FilterState      datatypes.JSON `gorm:"type:jsonb;not null;default:'{}'" json:"filter_state"`
	Viewport         datatypes.JSON `gorm:"type:jsonb;not null;default:'{}'" json:"viewport"`
	CreatedBy        uint           `gorm:"not null;default:0" json:"created_by"`
	UpdatedBy        uint           `gorm:"not null;default:0" json:"updated_by"`
	CreatedAt        time.Time      `json:"created_at"`
	UpdatedAt        time.Time      `json:"updated_at"`
}

// SavedNodePosition 单节点相对父容器坐标
type SavedNodePosition struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Pinned bool    `json:"pinned,omitempty"`
}

// SavedExpandState 展开态快照
type SavedExpandState struct {
	Level     int             `json:"level"`
	Overrides map[string]bool `json:"overrides,omitempty"`
}

// SavedFilterState 过滤条件快照
type SavedFilterState struct {
	SubsystemIDs []string `json:"subsystem_ids,omitempty"`
	OnlyMyScope  bool     `json:"only_my_scope,omitempty"`
	Status       string   `json:"status,omitempty"`
	EgoNodeID    string   `json:"ego_node_id,omitempty"`
	EgoHops      int      `json:"ego_hops,omitempty"`
	HideIsolated bool     `json:"hide_isolated,omitempty"`
	HubFold      bool     `json:"hub_fold,omitempty"`
}

// SavedViewport 镜头视口快照
type SavedViewport struct {
	X    float64 `json:"x"`
	Y    float64 `json:"y"`
	Zoom float64 `json:"zoom"`
}

func (TopologyLayout) TableName() string { return config.TablePrefix + "topology_layouts" }

package graph

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"code-contract/internal/server/topology/archsnap"
	"code-contract/models"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

const (
	TopologyViewLogical  = "LOGICAL"
	TopologyViewPhysical = "PHYSICAL"

	EdgeKindCrossProcess         = "CROSS_PROCESS"
	EdgeKindIntraProcess         = "INTRA_PROCESS"
	EdgeKindHybridProcess        = "HYBRID_PROCESS"
	EdgeKindExternalUnregistered = "EXTERNAL_UNREGISTERED"

	VirtualExternalNodeID = "VIRTUAL_EXTERNAL_SYSTEM"
)

var (
	ErrModuleDependencyNotFound  = errors.New("模块服务依赖关系不存在")
	ErrAgentNotFound             = errors.New("目标 Agent 不存在")
	ErrProcessNotFound           = errors.New("目标进程映射不存在")
	ErrInvalidServiceNameFormat  = errors.New("服务名必须符合 {package}.{serviceName} 点分规范且长度为 1..63 位可见字符")
	ErrDuplicateModuleService    = errors.New("该服务已被其他功能模块声明提供 (A-05)")
	ErrDuplicateDependency       = errors.New("当前功能模块已存在相同的服务依赖")
	ErrSelfDependency            = errors.New("功能模块不能依赖自身提供的服务")
	ErrServiceHasDependencies    = errors.New("该服务已被其他功能模块作为依赖引用，请先解除依赖关系")
	ErrInvalidExternalDependency = errors.New("外部服务依赖必须填写外部系统名称或外部服务名称")
	ErrInvalidTopologyView       = errors.New("静态拓扑视角参数非法，仅允许 LOGICAL 或 PHYSICAL")
	ErrInvalidListenPort         = errors.New("进程监听端口必须在 0..65535 之间 (0 表示纯客户端无监听端口)")
	ErrInvalidProcessName        = errors.New("进程名称与命令行匹配模式不能为空")
	ErrEmptyProcessModules       = errors.New("进程至少需挂载 1 个公共功能模块")
	ErrInvalidExtraDownstream    = errors.New("补充外部下游端点格式必须为合法 IPv4:Port")
	ErrDuplicateProcessPort      = errors.New("同一 Agent 下监听端口已被其他进程占用")
	ErrDuplicateProcessName      = errors.New("同一 Agent 下进程名称已存在")
	ErrDuplicateModuleBinding    = errors.New("同一部署域内同一功能模块禁止重复挂载到多个进程")
	ErrAgentHasActiveLease       = errors.New("所属 Agent 当前持有活跃排他租约，禁止变更或删除进程")
	ErrProcessReferencedByReplay = errors.New("进程仍被历史重放任务引用，禁止删除")
)

// serviceNameRegex: 服务名规范 {package}.{serviceName} (1..63 位可见字符)
var serviceNameRegex = regexp.MustCompile(`^[A-Za-z0-9._-]{1,63}$`)

// ProvideConflictError 全局唯一供给冲突详情错误 (A-05)
type ProvideConflictError struct {
	ServiceName      string `json:"service_name"`
	HolderModuleID   uint64 `json:"holder_module_id"`
	HolderModuleCode string `json:"holder_module_code"`
	HolderModuleName string `json:"holder_module_name"`
}

func (e *ProvideConflictError) Error() string {
	return fmt.Sprintf("供给服务 [%s] 已被功能模块 [%s (%s)] 声明占用",
		e.ServiceName, e.HolderModuleCode, e.HolderModuleName)
}

func (e *ProvideConflictError) Unwrap() error {
	return ErrDuplicateModuleService
}

// ModuleServiceInput 模块供给服务新增入参
type ModuleServiceInput struct {
	ModuleID         uint64
	ServiceName      string
	ProtoServiceName string
	ContractID       *uint64
	ImplKey          string
	DiffIgnorePaths  []string
	IsNoiseService   bool
	Description      string
	OperatorID       uint
}

// ModuleDependencyInput 模块依赖下游服务新增入参
type ModuleDependencyInput struct {
	ConsumerModuleID uint64
	IsExternal       bool
	ExternalSystem   string
	ExternalService  string
	ServiceID        *uint64
	ContractID       *uint64
	Description      string
	OperatorID       uint
}

// AvailableServiceDTO 可用服务下拉候选项
type AvailableServiceDTO struct {
	ServiceID           uint64  `json:"service_id"`
	ServiceName         string  `json:"service_name"`
	ContractID          *uint64 `json:"contract_id,omitempty"`
	ContractServiceName string  `json:"contract_service_name,omitempty"`
	ImplKey             string  `json:"impl_key,omitempty"`
	IsCustomServiceName bool    `json:"is_custom_service_name,omitempty"`
	IsMultiImpl         bool    `json:"is_multi_impl,omitempty"`
	ModuleID            uint64  `json:"module_id"`
	ModuleCode          string  `json:"module_code"`
	ModuleName          string  `json:"module_name"`
	SubsystemID         uint64  `json:"subsystem_id"`
	SubsystemName       string  `json:"subsystem_name"`
	Description         string  `json:"description"`
}

// UpdateModuleServiceInput 更新供给服务入参 (ADR-16 v2.0)
type UpdateModuleServiceInput struct {
	ServiceID        uint64
	ServiceName      *string
	ProtoServiceName *string
	ImplKey          *string
	DiffIgnorePaths  []string
	IsNoiseService   *bool
	Description      string
}

// ProcessInput 进程部署与模块承载映射新增/修改入参
type ProcessInput struct {
	AgentID               uint64
	CSGEndpoint           string
	ArchProcessID         uint64
	GroupName             string
	Name                  string
	ListenPort            int
	OverrideListenPort    *int
	OverrideCmdPattern    string
	OverrideCmdPatternSet bool
	AdvertiseIP           string
	ListenIP              string
	CmdPattern            string
	ModuleIDs             []uint64
	ExtraDownstreams      []string
	ProbeDesiredState     string
	Description           string
	OperatorID            uint
}

// StaticTopologyNode 静态架构拓扑节点 DTO
type StaticTopologyNode struct {
	ID           string   `json:"id"`
	NodeType     string   `json:"node_type"` // SUBSYSTEM | FUNCTIONAL_GROUP | MODULE | AGENT | PROCESS | EXTERNAL
	EntityID     uint64   `json:"entity_id,omitempty"`
	ParentNodeID string   `json:"parent_node_id,omitempty"`
	Code         string   `json:"code,omitempty"`
	Name         string   `json:"name"`
	Level        int      `json:"level,omitempty"`
	ListenPort   int      `json:"listen_port,omitempty"`
	Endpoint     string   `json:"endpoint,omitempty"`
	ProcessID    *uint64  `json:"process_id,omitempty"`
	ModuleIDs    []uint64 `json:"module_ids,omitempty"`
}

// StaticTopologyEdge 静态架构拓扑有向边 DTO
type StaticTopologyEdge struct {
	ID             string  `json:"id"`
	Kind           string  `json:"kind"` // CROSS_PROCESS | INTRA_PROCESS | EXTERNAL_UNREGISTERED
	SourceNodeID   string  `json:"source_node_id"`
	TargetNodeID   string  `json:"target_node_id"`
	SrcModuleID    uint64  `json:"src_module_id"`
	DstModuleID    *uint64 `json:"dst_module_id,omitempty"`
	SrcProcessID   *uint64 `json:"src_process_id,omitempty"`
	DstProcessID   *uint64 `json:"dst_process_id,omitempty"`
	ServiceName    string  `json:"service_name"`
	Operation      string  `json:"operation,omitempty"`
	ExternalSystem string  `json:"external_system,omitempty"`
}

// StaticTopologyDTO 静态拓扑响应载荷
type StaticTopologyDTO struct {
	View  string               `json:"view"`
	Nodes []StaticTopologyNode `json:"nodes"`
	Edges []StaticTopologyEdge `json:"edges"`
}

func lookupElementHolder(tx *gorm.DB, elemID *uint) (uint64, string, string) {
	if elemID == nil || *elemID == 0 {
		return 0, "", ""
	}
	var el models.PlatformArchElement
	if err := tx.First(&el, *elemID).Error; err == nil {
		return uint64(el.ID), el.Identifier, el.DisplayName()
	}
	var prof models.ArchProfile
	if err := tx.Where("arch_element_id = ?", *elemID).First(&prof).Error; err == nil {
		return uint64(*elemID), prof.CachedIdentifier, prof.CachedName + " (已移除)"
	}
	return uint64(*elemID), "", ""
}

// CreateModuleService 创建对外供给服务契约并执行唯一性校验 (独占 A-05 或多实现 A-09, ADR-16)
func CreateModuleService(db *gorm.DB, in ModuleServiceInput) (*models.ModuleService, error) {
	elem, prof, vErr := archsnap.ResolveAndValidateModuleElement(db, 0, uint(in.ModuleID))
	if vErr != nil {
		if errors.Is(vErr, archsnap.ErrElementNotFound) || errors.Is(vErr, archsnap.ErrElementTypeInvalid) {
			return nil, archsnap.ErrModuleNotFound
		}
		return nil, vErr
	}

	if prof != nil && prof.ModuleKind == models.ModuleKindContractLib {
		return nil, archsnap.ErrContractLibNoProvide
	}
	pid, _ := models.ResolveElementProductID(db, elem.ID)

	diffPathsJSON, _ := json.Marshal(in.DiffIgnorePaths)
	if in.DiffIgnorePaths == nil {
		diffPathsJSON = []byte("[]")
	}

	// 1. 多实现契约实现分支 (in.ContractID != nil)
	if in.ContractID != nil && *in.ContractID > 0 {
		implKey := strings.TrimSpace(in.ImplKey)
		if !archsnap.ImplKeyRegex.MatchString(implKey) {
			return nil, archsnap.ErrInvalidImplKey
		}

		var created *models.ModuleService
		err := db.Transaction(func(tx *gorm.DB) error {
			var contract models.ServiceContract
			if err := tx.First(&contract, *in.ContractID).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return archsnap.ErrServiceContractNotFound
				}
				return err
			}
			if contract.ProductID != pid {
				return archsnap.ErrServiceContractNotFound
			}

			// 运行期实际发布的 CROS 服务名：留空则沿用契约名；允许用户自定义唯一名（如 DH_SyncService）
			publishedName := strings.TrimSpace(in.ServiceName)
			if publishedName == "" {
				publishedName = contract.ServiceName
			}
			if len(publishedName) == 0 || len(publishedName) > 63 || !serviceNameRegex.MatchString(publishedName) {
				return ErrInvalidServiceNameFormat
			}
			isCustom := publishedName != contract.ServiceName

			if err := archsnap.LockServiceNamesSorted(tx, contract.ServiceName, publishedName); err != nil {
				return err
			}

			if isCustom {
				// 自定义运行期服务名不得与同产品已有服务契约同名，且不得与独占/其他自定义服务名冲突
				var contractCount int64
				if err := tx.Model(&models.ServiceContract{}).Where("product_id = ? AND service_name = ?", pid, publishedName).Count(&contractCount).Error; err != nil {
					return err
				}
				if contractCount > 0 {
					return archsnap.ErrServiceNameOccupiedByContract
				}

				var existing models.ModuleService
				findErr := tx.Where("product_id = ? AND service_name = ? AND (contract_id IS NULL OR is_custom_service_name = true)", pid, publishedName).First(&existing).Error
				if findErr == nil {
					hID, hCode, hName := lookupElementHolder(tx, existing.ModuleElementID)
					return &ProvideConflictError{
						ServiceName:      publishedName,
						HolderModuleID:   hID,
						HolderModuleCode: hCode,
						HolderModuleName: hName,
					}
				} else if !errors.Is(findErr, gorm.ErrRecordNotFound) {
					return findErr
				}
			}

			// 校验同一契约下 impl_key 唯一
			var implCount int64
			if err := tx.Model(&models.ModuleService{}).
				Where("contract_id = ? AND impl_key = ?", *in.ContractID, implKey).
				Count(&implCount).Error; err != nil {
				return err
			}
			if implCount > 0 {
				return archsnap.ErrDuplicateImplKey
			}

			// 校验同一模块对同一契约至多一条实现
			var modImplCount int64
			if err := tx.Model(&models.ModuleService{}).
				Where("contract_id = ? AND module_element_id = ?", *in.ContractID, uint(in.ModuleID)).
				Count(&modImplCount).Error; err != nil {
				return err
			}
			if modImplCount > 0 {
				return archsnap.ErrModuleAlreadyImplementsContract
			}

			// 校验 A-09：仅当多个实现共享同一契约名 (is_custom_service_name = false) 时限制不能部署在同一进程；
			// 自定义唯一运行期服务名（如 DH_SyncService）豁免 A-09
			if !isCustom {
				if err := archsnap.AssertContractImplProcessDisjoint(tx, in.ModuleID, in.ContractID, nil); err != nil {
					return err
				}
			}

			protoSvcName, pErr := archsnap.ValidateProtoServiceName(in.ProtoServiceName)
			if pErr != nil {
				return pErr
			}

			svc := &models.ModuleService{
				ProductID:           pid,
				ModuleElementID:     models.UintPtr(uint(in.ModuleID)),
				ContractID:          in.ContractID,
				ServiceName:         publishedName,
				ProtoServiceName:    protoSvcName,
				ImplKey:             implKey,
				IsCustomServiceName: isCustom,
				ContractServiceName: contract.ServiceName,
				DiffIgnorePaths:     datatypes.JSON(diffPathsJSON),
				IsNoiseService:      in.IsNoiseService,
				Description:         in.Description,
				CreatedBy:           in.OperatorID,
			}
			if err := tx.Create(svc).Error; err != nil {
				if strings.Contains(err.Error(), "duplicate") || strings.Contains(err.Error(), "23505") {
					return ErrDuplicateModuleService
				}
				return err
			}
			if err := archsnap.ValidateContractRealizationGuard(tx, *in.ContractID, uint(in.ModuleID)); err != nil {
				return err
			}
			created = svc
			return nil
		})

		if err != nil {
			return nil, err
		}
		return created, nil
	}

	// 2. 独占服务供给分支 (EXCLUSIVE, in.ContractID == nil)
	if strings.TrimSpace(in.ImplKey) != "" {
		return nil, archsnap.ErrInvalidImplKey
	}
	serviceName := strings.TrimSpace(in.ServiceName)
	if len(serviceName) == 0 || len(serviceName) > 63 || !serviceNameRegex.MatchString(serviceName) {
		return nil, ErrInvalidServiceNameFormat
	}
	protoSvcName, pErr := archsnap.ValidateProtoServiceName(in.ProtoServiceName)
	if pErr != nil {
		return nil, pErr
	}

	var created *models.ModuleService
	err := db.Transaction(func(tx *gorm.DB) error {
		// 咨询锁防并发竞态 (SEC-M20-03)
		if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtext(?))", serviceName).Error; err != nil {
			return err
		}

		// 检查是否已被同产品多实现契约占用
		var contractCount int64
		if err := tx.Model(&models.ServiceContract{}).Where("product_id = ? AND service_name = ?", pid, serviceName).Count(&contractCount).Error; err != nil {
			return err
		}
		if contractCount > 0 {
			return archsnap.ErrServiceNameOccupiedByContract
		}

		// 同产品独占与自定义运行期服务名 PROVIDE 唯一性检查
		var existing models.ModuleService
		err := tx.Where("product_id = ? AND service_name = ? AND (contract_id IS NULL OR is_custom_service_name = true)", pid, serviceName).First(&existing).Error
		if err == nil {
			hID, hCode, hName := lookupElementHolder(tx, existing.ModuleElementID)
			return &ProvideConflictError{
				ServiceName:      serviceName,
				HolderModuleID:   hID,
				HolderModuleCode: hCode,
				HolderModuleName: hName,
			}
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}

		svc := &models.ModuleService{
			ProductID:        pid,
			ModuleElementID:  models.UintPtr(uint(in.ModuleID)),
			ServiceName:      serviceName,
			ProtoServiceName: protoSvcName,
			DiffIgnorePaths:  datatypes.JSON(diffPathsJSON),
			IsNoiseService:   in.IsNoiseService,
			Description:      in.Description,
			CreatedBy:        in.OperatorID,
		}

		if err := tx.Create(svc).Error; err != nil {
			if strings.Contains(err.Error(), "duplicate") || strings.Contains(err.Error(), "23505") {
				return ErrDuplicateModuleService
			}
			return err
		}
		created = svc
		return nil
	})

	if err != nil {
		return nil, err
	}
	return created, nil
}

// UpdateModuleService 更新供给服务忽略路径与描述（向后兼容旧签名）
func UpdateModuleService(db *gorm.DB, serviceID uint64, diffIgnorePaths []string, description string) (*models.ModuleService, *models.ModuleService, error) {
	return UpdateModuleServiceWithOptions(db, UpdateModuleServiceInput{
		ServiceID:       serviceID,
		DiffIgnorePaths: diffIgnorePaths,
		Description:     description,
	})
}

// UpdateModuleServiceWithOptions 更新供给服务（支持多实现调整运行期服务名/impl_key、忽略路径与描述）
func UpdateModuleServiceWithOptions(db *gorm.DB, in UpdateModuleServiceInput) (*models.ModuleService, *models.ModuleService, error) {
	var before models.ModuleService
	if err := db.First(&before, in.ServiceID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, archsnap.ErrModuleServiceNotFound
		}
		return nil, nil, err
	}

	diffPathsJSON, _ := json.Marshal(in.DiffIgnorePaths)
	if in.DiffIgnorePaths == nil {
		diffPathsJSON = []byte("[]")
	}

	var after models.ModuleService
	err := db.Transaction(func(tx *gorm.DB) error {
		newServiceName := before.ServiceName
		if in.ServiceName != nil {
			trimmed := strings.TrimSpace(*in.ServiceName)
			if before.ContractID != nil && trimmed == "" {
				// 多实现传空串回退为契约名
				var contract models.ServiceContract
				if err := tx.First(&contract, *before.ContractID).Error; err != nil {
					return err
				}
				trimmed = contract.ServiceName
			}
			if len(trimmed) == 0 || len(trimmed) > 63 || !serviceNameRegex.MatchString(trimmed) {
				return ErrInvalidServiceNameFormat
			}
			newServiceName = trimmed
		}

		newImplKey := before.ImplKey
		if in.ImplKey != nil {
			newImplKey = strings.TrimSpace(*in.ImplKey)
		}

		newProtoSvcName := before.ProtoServiceName
		if in.ProtoServiceName != nil {
			validatedProto, pErr := archsnap.ValidateProtoServiceName(*in.ProtoServiceName)
			if pErr != nil {
				return pErr
			}
			newProtoSvcName = validatedProto
		}

		newIsNoise := before.IsNoiseService
		if in.IsNoiseService != nil {
			newIsNoise = *in.IsNoiseService
		}

		// 独占服务不允许修改服务名或设置 impl_key
		if before.ContractID == nil {
			if newServiceName != before.ServiceName {
				return ErrInvalidServiceNameFormat
			}
			if newImplKey != "" {
				return archsnap.ErrInvalidImplKey
			}
			after = before
			after.ProtoServiceName = newProtoSvcName
			after.DiffIgnorePaths = datatypes.JSON(diffPathsJSON)
			after.IsNoiseService = newIsNoise
			after.Description = in.Description
			return tx.Model(&models.ModuleService{}).Where("id = ?", in.ServiceID).Updates(map[string]interface{}{
				"proto_service_name": newProtoSvcName,
				"diff_ignore_paths":  datatypes.JSON(diffPathsJSON),
				"is_noise_service":   newIsNoise,
				"description":        in.Description,
			}).Error
		}

		// 多实现契约服务更新分支
		if !archsnap.ImplKeyRegex.MatchString(newImplKey) {
			return archsnap.ErrInvalidImplKey
		}

		var contract models.ServiceContract
		if err := tx.First(&contract, *before.ContractID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return archsnap.ErrServiceContractNotFound
			}
			return err
		}

		newIsCustom := newServiceName != contract.ServiceName
		if err := archsnap.LockServiceNamesSorted(tx, contract.ServiceName, before.ServiceName, newServiceName); err != nil {
			return err
		}

		if newImplKey != before.ImplKey {
			var dupImpl int64
			if err := tx.Model(&models.ModuleService{}).
				Where("contract_id = ? AND impl_key = ? AND id != ?", *before.ContractID, newImplKey, before.ID).
				Count(&dupImpl).Error; err != nil {
				return err
			}
			if dupImpl > 0 {
				return archsnap.ErrDuplicateImplKey
			}
		}

		if newIsCustom && newServiceName != before.ServiceName {
			var contractCount int64
			if err := tx.Model(&models.ServiceContract{}).Where("product_id = ? AND service_name = ?", before.ProductID, newServiceName).Count(&contractCount).Error; err != nil {
				return err
			}
			if contractCount > 0 {
				return archsnap.ErrServiceNameOccupiedByContract
			}

			var existing models.ModuleService
			findErr := tx.Where("product_id = ? AND service_name = ? AND (contract_id IS NULL OR is_custom_service_name = true) AND id != ?", before.ProductID, newServiceName, before.ID).First(&existing).Error
			if findErr == nil {
				hID, hCode, hName := lookupElementHolder(tx, existing.ModuleElementID)
				return &ProvideConflictError{
					ServiceName:      newServiceName,
					HolderModuleID:   hID,
					HolderModuleCode: hCode,
					HolderModuleName: hName,
				}
			} else if !errors.Is(findErr, gorm.ErrRecordNotFound) {
				return findErr
			}
		}

		// 从自定义名切换回共享契约名时，须校验 A-09 进程互斥
		if !newIsCustom && (before.IsCustomServiceName || newServiceName != before.ServiceName) && before.ModuleElementID != nil {
			if err := archsnap.AssertContractImplProcessDisjoint(tx, uint64(*before.ModuleElementID), before.ContractID, nil); err != nil {
				return err
			}
		}

		after = before
		after.ServiceName = newServiceName
		after.ProtoServiceName = newProtoSvcName
		after.ImplKey = newImplKey
		after.IsCustomServiceName = newIsCustom
		after.ContractServiceName = contract.ServiceName
		after.DiffIgnorePaths = datatypes.JSON(diffPathsJSON)
		after.IsNoiseService = newIsNoise
		after.Description = in.Description

		return tx.Model(&models.ModuleService{}).Where("id = ?", in.ServiceID).Updates(map[string]interface{}{
			"service_name":           newServiceName,
			"proto_service_name":     newProtoSvcName,
			"impl_key":               newImplKey,
			"is_custom_service_name": newIsCustom,
			"diff_ignore_paths":      datatypes.JSON(diffPathsJSON),
			"is_noise_service":       newIsNoise,
			"description":            in.Description,
		}).Error
	})
	if err != nil {
		return nil, nil, err
	}

	return &before, &after, nil
}

// DeleteModuleService 删除供给服务契约 (若已被下游模块依赖则返回 ErrServiceHasDependencies 拦截)
func DeleteModuleService(db *gorm.DB, serviceID uint64) (*models.ModuleService, error) {
	var svc models.ModuleService
	if err := db.First(&svc, serviceID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, archsnap.ErrModuleServiceNotFound
		}
		return nil, err
	}

	var depCount int64
	if err := db.Model(&models.ModuleDependency{}).Where("service_id = ?", serviceID).Count(&depCount).Error; err != nil {
		return nil, err
	}
	if depCount > 0 {
		return nil, ErrServiceHasDependencies
	}

	if err := db.Delete(&svc).Error; err != nil {
		return nil, err
	}
	return &svc, nil
}

// ListModuleServices 获取模块提供的服务，并统计被依赖数量
func ListModuleServices(db *gorm.DB, moduleID uint64) ([]models.ModuleService, error) {
	var services []models.ModuleService
	if err := db.Preload("Contract").Where("module_element_id = ?", uint(moduleID)).Order("id ASC").Find(&services).Error; err != nil {
		return nil, err
	}

	pid := uint(0)
	if len(services) > 0 {
		pid = services[0].ProductID
	} else {
		pid, _ = models.ResolveElementProductID(db, uint(moduleID))
	}
	snap, _ := archsnap.LoadProductArchSnapshot(db, pid)

	for i := range services {
		if services[i].Contract != nil {
			services[i].ContractServiceName = services[i].Contract.ServiceName
			if snap != nil {
				services[i].Contract.DefinerModule = snap.ModuleSummary(services[i].Contract.DefinerElementID)
			}
		}
		var deps []models.ModuleDependency
		_ = db.Where("service_id = ?", services[i].ID).Find(&deps).Error
		services[i].DownstreamCount = len(deps)
		modNames := make([]string, 0, len(deps))
		consumers := make([]models.DownstreamConsumer, 0, len(deps))
		for _, d := range deps {
			if d.ConsumerElementID == 0 {
				continue
			}
			var mCode, mName, subName string
			if snap != nil {
				if summary := snap.ModuleSummary(d.ConsumerElementID); summary != nil {
					mCode = summary.Code
					mName = summary.Name
				}
				if sub := snap.SubsystemOf(d.ConsumerElementID); sub != nil {
					subName = sub.DisplayName()
				}
			}
			if mName == "" {
				mName = fmt.Sprintf("module#%d", d.ConsumerElementID)
			}
			name := mName
			if subName != "" {
				name = fmt.Sprintf("%s (%s)", mName, subName)
			}
			modNames = append(modNames, name)
			consumers = append(consumers, models.DownstreamConsumer{
				ModuleID:      uint64(d.ConsumerElementID),
				ModuleName:    mName,
				ModuleCode:    mCode,
				SubsystemName: subName,
			})
		}
		services[i].DownstreamModules = modNames
		services[i].DownstreamConsumers = consumers
	}
	return services, nil
}

// CreateModuleDependency 创建模块对下游服务的依赖 (支持内部具体服务、多实现契约分发或外部三方系统)
func CreateModuleDependency(db *gorm.DB, in ModuleDependencyInput) (*models.ModuleDependency, error) {
	elem, prof, vErr := archsnap.ResolveAndValidateModuleElement(db, 0, uint(in.ConsumerModuleID))
	if vErr != nil {
		if errors.Is(vErr, archsnap.ErrElementNotFound) || errors.Is(vErr, archsnap.ErrElementTypeInvalid) {
			return nil, archsnap.ErrModuleNotFound
		}
		return nil, vErr
	}

	if prof != nil && prof.ModuleKind == models.ModuleKindContractLib {
		return nil, archsnap.ErrContractLibNoDepend
	}
	pid, _ := models.ResolveElementProductID(db, elem.ID)

	dep := &models.ModuleDependency{
		ProductID:         pid,
		ConsumerElementID: uint(in.ConsumerModuleID),
		IsExternal:        in.IsExternal,
		Description:       in.Description,
		CreatedBy:         in.OperatorID,
	}

	err := db.Transaction(func(tx *gorm.DB) error {
		if in.IsExternal {
			extSys := strings.TrimSpace(in.ExternalSystem)
			extSvc := strings.TrimSpace(in.ExternalService)
			if extSys == "" && extSvc == "" {
				return ErrInvalidExternalDependency
			}
			dep.ExternalSystem = extSys
			dep.ExternalService = extSvc
		} else if in.ContractID != nil && *in.ContractID > 0 {
			// 分发依赖 (DISPATCH, ADR-16 §3.5)
			var contract models.ServiceContract
			if err := tx.First(&contract, *in.ContractID).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return archsnap.ErrServiceContractNotFound
				}
				return err
			}

			if contract.ProductID != pid {
				return archsnap.ErrServiceContractNotFound
			}
			// 检查是否已存在对该契约的具体实现依赖（语义重复拦截）
			var conflictCount int64
			if err := tx.Table("contract_module_dependencies d").
				Joins("JOIN contract_module_services s ON s.id = d.service_id").
				Where("d.consumer_element_id = ? AND s.contract_id = ?", uint(in.ConsumerModuleID), *in.ContractID).
				Count(&conflictCount).Error; err != nil {
				return err
			}
			if conflictCount > 0 {
				return archsnap.ErrDuplicateContractDependency
			}

			dep.ContractID = in.ContractID
		} else {
			if in.ServiceID == nil || *in.ServiceID == 0 {
				return errors.New("内部服务依赖必须指定目标 service_id 或 contract_id")
			}
			var targetSvc models.ModuleService
			if err := tx.First(&targetSvc, *in.ServiceID).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return archsnap.ErrModuleServiceNotFound
				}
				return err
			}

			if targetSvc.ModuleElementID == nil || *targetSvc.ModuleElementID == 0 || targetSvc.ProductID != pid {
				return archsnap.ErrModuleServiceNotFound
			}
			if uint64(*targetSvc.ModuleElementID) == in.ConsumerModuleID {
				return ErrSelfDependency
			}

			// 若目标服务属于多实现契约，检查消费方是否已声明了该契约的分发依赖（语义重复拦截）
			if targetSvc.ContractID != nil {
				var dispatchCount int64
				if err := tx.Model(&models.ModuleDependency{}).
					Where("consumer_element_id = ? AND contract_id = ?", uint(in.ConsumerModuleID), *targetSvc.ContractID).
					Count(&dispatchCount).Error; err != nil {
					return err
				}
				if dispatchCount > 0 {
					return archsnap.ErrDuplicateContractDependency
				}
			}

			dep.ServiceID = in.ServiceID
			provModID := *targetSvc.ModuleElementID
			dep.ProviderElementID = &provModID
		}

		if err := tx.Create(dep).Error; err != nil {
			if strings.Contains(err.Error(), "duplicate") || strings.Contains(err.Error(), "23505") {
				return ErrDuplicateDependency
			}
			return err
		}

		if err := archsnap.ValidateDependencyGuard(tx, dep); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	return dep, nil
}

// DeleteModuleDependency 解除模块依赖关系
func DeleteModuleDependency(db *gorm.DB, depID uint64) (*models.ModuleDependency, error) {
	var dep models.ModuleDependency
	if err := db.First(&dep, depID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrModuleDependencyNotFound
		}
		return nil, err
	}

	if err := db.Delete(&dep).Error; err != nil {
		return nil, err
	}
	return &dep, nil
}

// ListModuleDependencies 获取指定模块的所有下游依赖
func ListModuleDependencies(db *gorm.DB, moduleID uint64) ([]models.ModuleDependency, error) {
	var deps []models.ModuleDependency
	if err := db.Preload("Service.Contract").
		Preload("Contract").
		Where("consumer_element_id = ?", uint(moduleID)).
		Order("id ASC").Find(&deps).Error; err != nil {
		return nil, err
	}
	if len(deps) > 0 {
		if snap, err := archsnap.LoadProductArchSnapshot(db, deps[0].ProductID); err == nil && snap != nil {
			for i := range deps {
				if deps[i].ProviderElementID != nil {
					deps[i].ProviderModule = snap.ModuleSummary(*deps[i].ProviderElementID)
				}
				if deps[i].Contract != nil {
					deps[i].Contract.DefinerModule = snap.ModuleSummary(deps[i].Contract.DefinerElementID)
				}
			}
		}
	}
	return deps, nil
}

// ListAvailableServices 查询系统中所有可供依赖的内部服务清单 (排除自身)
func ListAvailableServices(db *gorm.DB, excludeModuleID uint64, productID ...uint) ([]AvailableServiceDTO, error) {
	pid := archsnap.ResolveOptionalProductID(productID...)
	var services []models.ModuleService
	query := db.Preload("Contract").Where("module_element_id IS NOT NULL")
	if pid > 0 {
		query = query.Where("product_id = ?", pid)
	}
	if excludeModuleID > 0 {
		query = query.Where("module_element_id != ?", uint(excludeModuleID))
	}
	if err := query.Order("id ASC").Find(&services).Error; err != nil {
		return nil, err
	}

	snap, _ := archsnap.LoadProductArchSnapshot(db, pid)
	result := make([]AvailableServiceDTO, 0, len(services))
	for _, s := range services {
		item := AvailableServiceDTO{
			ServiceID:           s.ID,
			ServiceName:         s.ServiceName,
			ContractID:          s.ContractID,
			ImplKey:             s.ImplKey,
			IsCustomServiceName: s.IsCustomServiceName,
			IsMultiImpl:         s.ContractID != nil && *s.ContractID > 0,
			ModuleID:            s.ModuleIDVal(),
			Description:         s.Description,
		}
		if s.Contract != nil {
			item.ContractServiceName = s.Contract.ServiceName
		}
		if s.ModuleElementID != nil && snap != nil {
			if summary := snap.ModuleSummary(*s.ModuleElementID); summary != nil {
				item.ModuleCode = summary.Code
				item.ModuleName = summary.Name
			}
			if sub := snap.SubsystemOf(*s.ModuleElementID); sub != nil {
				item.SubsystemID = uint64(sub.ID)
				item.SubsystemName = sub.DisplayName()
			}
		}
		result = append(result, item)
	}
	return result, nil
}

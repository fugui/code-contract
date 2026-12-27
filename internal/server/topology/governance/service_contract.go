package governance

import (
	"errors"
	"strings"
	"time"

	"code-contract/internal/server/topology/archsnap"
	"code-contract/models"
	"gorm.io/gorm"
)

// ServiceContractInput 创建多实现服务契约入参
type ServiceContractInput struct {
	ProductID           uint
	ServiceName         string
	DefinerModuleID     uint64
	ProvideMode         string
	ImplKeyLabel        string
	Description         string
	OperatorID          uint
	SkipProtoValidation bool
}

// UpdateServiceContractInput 更新多实现服务契约入参
type UpdateServiceContractInput struct {
	ImplKeyLabel string
	Description  string
	OperatorID   uint
}

// ConvertExclusiveContractInput 独占服务转多实现契约入参 (ADR-16 §7.4)
type ConvertExclusiveContractInput struct {
	ServiceID                   uint64
	DefinerModuleID             uint64
	ImplKeyLabel                string
	InitialImplKey              string
	ConvertDependentsToDispatch bool
	Description                 string
	OperatorID                  uint
}

// AttachExclusiveToContractInput 将存量独占服务归入既有 LIB 契约的自定义实现入参 (ADR-16 v2.0)
type AttachExclusiveToContractInput struct {
	ContractID                  uint64
	ServiceID                   uint64
	ImplKey                     string
	ConvertDependentsToDispatch bool
	OperatorID                  uint
}

// ServiceContractFilter 列表查询过滤器
type ServiceContractFilter struct {
	ProductID       uint
	DefinerModuleID uint64
	ServiceName     string
	Search          string
	Page            int
	PageSize        int
}

// ServiceContractListItemDTO 列表项 DTO
type ServiceContractListItemDTO struct {
	ID                    uint64    `json:"id"`
	ServiceName           string    `json:"service_name"`
	DefinerModuleID       uint64    `json:"definer_module_id"`
	DefinerModuleCode     string    `json:"definer_module_code"`
	DefinerModuleName     string    `json:"definer_module_name"`
	SubsystemName         string    `json:"subsystem_name,omitempty"`
	ProvideMode           string    `json:"provide_mode"`
	ImplKeyLabel          string    `json:"impl_key_label"`
	Description           string    `json:"description"`
	ImplCount             int       `json:"impl_count"`
	DeployedImplCount     int       `json:"deployed_impl_count"`
	DispatchConsumerCount int       `json:"dispatch_consumer_count"`
	CreatedBy             uint      `json:"created_by"`
	UpdatedBy             uint      `json:"updated_by"`
	CreatedAt             time.Time `json:"created_at"`
	UpdatedAt             time.Time `json:"updated_at"`
}

// ContractImplementationDTO 实现矩阵行 DTO
type ContractImplementationDTO struct {
	ServiceID           uint64    `json:"service_id"`
	ServiceName         string    `json:"service_name"`
	IsCustomServiceName bool      `json:"is_custom_service_name"`
	ImplKey             string    `json:"impl_key"`
	ModuleID            uint64    `json:"module_id"`
	ModuleCode          string    `json:"module_code"`
	ModuleName          string    `json:"module_name"`
	SubsystemName       string    `json:"subsystem_name,omitempty"`
	ArchProcessID       *uint64   `json:"arch_process_id,omitempty"`
	ArchProcessCode     string    `json:"arch_process_code,omitempty"`
	ArchProcessName     string    `json:"arch_process_name,omitempty"`
	Owner               string    `json:"owner,omitempty"`
	CreatedAt           time.Time `json:"created_at"`
}

// ContractDispatchConsumerDTO 分发消费方 DTO
type ContractDispatchConsumerDTO struct {
	DependencyID    uint64    `json:"dependency_id"`
	ModuleID        uint64    `json:"module_id"`
	ModuleCode      string    `json:"module_code"`
	ModuleName      string    `json:"module_name"`
	SubsystemName   string    `json:"subsystem_name,omitempty"`
	ArchProcessID   *uint64   `json:"arch_process_id,omitempty"`
	ArchProcessCode string    `json:"arch_process_code,omitempty"`
	ArchProcessName string    `json:"arch_process_name,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
}

// ServiceContractDetailDTO 契约详情 DTO
type ServiceContractDetailDTO struct {
	ID                uint64                        `json:"id"`
	ServiceName       string                        `json:"service_name"`
	DefinerModuleID   uint64                        `json:"definer_module_id"`
	DefinerModuleCode string                        `json:"definer_module_code"`
	DefinerModuleName string                        `json:"definer_module_name"`
	SubsystemName     string                        `json:"subsystem_name,omitempty"`
	ProvideMode       string                        `json:"provide_mode"`
	ImplKeyLabel      string                        `json:"impl_key_label"`
	Description       string                        `json:"description"`
	CreatedBy         uint                          `json:"created_by"`
	UpdatedBy         uint                          `json:"updated_by"`
	CreatedAt         time.Time                     `json:"created_at"`
	UpdatedAt         time.Time                     `json:"updated_at"`
	Implementations   []ContractImplementationDTO   `json:"implementations"`
	DispatchConsumers []ContractDispatchConsumerDTO `json:"dispatch_consumers"`
}

// CreateServiceContract 登记多实现服务契约
func CreateServiceContract(db *gorm.DB, in ServiceContractInput) (*models.ServiceContract, error) {
	serviceName := strings.TrimSpace(in.ServiceName)
	if len(serviceName) == 0 || len(serviceName) > 63 || !archsnap.ContractServiceNameRegex.MatchString(serviceName) {
		return nil, archsnap.ErrInvalidContractServiceName
	}

	defElem, defProf, err := archsnap.ResolveAndValidateModuleElement(db, in.ProductID, uint(in.DefinerModuleID))
	if err != nil {
		if errors.Is(err, archsnap.ErrElementNotFound) || errors.Is(err, archsnap.ErrElementTypeInvalid) {
			return nil, archsnap.ErrModuleNotFound
		}
		return nil, err
	}
	if defProf == nil || defProf.ModuleKind != models.ModuleKindContractLib {
		return nil, archsnap.ErrDefinerNotContractLib
	}
	pid := in.ProductID
	if resolvedPID, rErr := models.ResolveElementProductID(db, defElem.ID); rErr == nil && resolvedPID > 0 {
		pid = resolvedPID
	}

	provideMode := strings.TrimSpace(in.ProvideMode)
	if provideMode == "" {
		provideMode = models.ContractProvideModeMultiImpl
	}

	var result *models.ServiceContract

	err = db.Transaction(func(tx *gorm.DB) error {
		// 1. 获取 service_name 对应的咨询锁，串行化跨表唯一性判定 (SEC-M20-03)
		if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtext(?))", serviceName).Error; err != nil {
			return err
		}

		// 2. 检查同产品独占服务或自定义唯一运行期服务名是否已占用该 service_name
		var exclCount int64
		if err := tx.Model(&models.ModuleService{}).
			Where("product_id = ? AND service_name = ? AND (contract_id IS NULL OR is_custom_service_name = true)", pid, serviceName).
			Count(&exclCount).Error; err != nil {
			return err
		}
		if exclCount > 0 {
			return archsnap.ErrServiceNameOccupiedByExclusive
		}

		// 3. 检查同产品契约表中是否已存在
		var contractCount int64
		if err := tx.Model(&models.ServiceContract{}).
			Where("product_id = ? AND service_name = ?", pid, serviceName).
			Count(&contractCount).Error; err != nil {
			return err
		}
		if contractCount > 0 {
			return archsnap.ErrServiceNameOccupiedByContract
		}

		contract := &models.ServiceContract{
			ProductID:        pid,
			ServiceName:      serviceName,
			DefinerElementID: uint(in.DefinerModuleID),
			ProvideMode:      provideMode,
			ImplKeyLabel:     strings.TrimSpace(in.ImplKeyLabel),
			Description:      strings.TrimSpace(in.Description),
			CreatedBy:        in.OperatorID,
			UpdatedBy:        in.OperatorID,
		}

		if err := tx.Create(contract).Error; err != nil {
			if strings.Contains(err.Error(), "duplicate") || strings.Contains(err.Error(), "23505") {
				return archsnap.ErrServiceNameOccupiedByContract
			}
			return err
		}

		result = contract
		return nil
	})

	if err != nil {
		return nil, err
	}
	return result, nil
}

// GetServiceContract 查询契约详情及其实现矩阵与分发消费方
func GetServiceContract(db *gorm.DB, id uint64, productID ...uint) (*ServiceContractDetailDTO, error) {
	var contract models.ServiceContract
	q := db.Where("id = ?", id)
	if len(productID) > 0 && productID[0] > 0 {
		q = q.Where("product_id = ?", productID[0])
	}
	if err := q.First(&contract).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, archsnap.ErrServiceContractNotFound
		}
		return nil, err
	}

	snap, _ := archsnap.LoadProductArchSnapshot(db, contract.ProductID)
	subName := ""
	defCode := ""
	defName := ""
	if snap != nil {
		if summary := snap.ModuleSummary(contract.DefinerElementID); summary != nil {
			defCode = summary.Code
			defName = summary.Name
		}
		if sub := snap.SubsystemOf(contract.DefinerElementID); sub != nil {
			subName = sub.DisplayName()
		}
	}

	detail := &ServiceContractDetailDTO{
		ID:                contract.ID,
		ServiceName:       contract.ServiceName,
		DefinerModuleID:   uint64(contract.DefinerElementID),
		DefinerModuleCode: defCode,
		DefinerModuleName: defName,
		SubsystemName:     subName,
		ProvideMode:       contract.ProvideMode,
		ImplKeyLabel:      contract.ImplKeyLabel,
		Description:       contract.Description,
		CreatedBy:         contract.CreatedBy,
		UpdatedBy:         contract.UpdatedBy,
		CreatedAt:         contract.CreatedAt,
		UpdatedAt:         contract.UpdatedAt,
		Implementations:   make([]ContractImplementationDTO, 0),
		DispatchConsumers: make([]ContractDispatchConsumerDTO, 0),
	}

	// 加载本产品标准进程与负责人名映射
	var archProcs []models.ArchProcess
	apQ := db.Model(&models.ArchProcess{})
	if contract.ProductID > 0 {
		apQ = apQ.Where("product_id = ?", contract.ProductID)
	}
	_ = apQ.Find(&archProcs).Error
	archProcByID := make(map[uint64]models.ArchProcess, len(archProcs))
	for _, ap := range archProcs {
		archProcByID[ap.ID] = ap
	}

	ownerNames := make(map[uint]string)
	if snap != nil {
		ownerIDs := make([]uint, 0)
		seenOwner := make(map[uint]struct{})
		for _, el := range snap.Elements {
			if el.OwnerID != nil && *el.OwnerID > 0 {
				if _, ok := seenOwner[*el.OwnerID]; !ok {
					seenOwner[*el.OwnerID] = struct{}{}
					ownerIDs = append(ownerIDs, *el.OwnerID)
				}
			}
		}
		if len(ownerIDs) > 0 {
			var users []models.User
			if uErr := db.Select("id, username").Where("id IN ?", ownerIDs).Find(&users).Error; uErr == nil {
				for _, u := range users {
					ownerNames[u.ID] = u.Username
				}
			}
		}
	}

	// 1. 查询所有实现记录
	var implServices []models.ModuleService
	if err := db.Where("contract_id = ?", id).
		Order("impl_key ASC, id ASC").
		Find(&implServices).Error; err != nil {
		return nil, err
	}

	for _, svc := range implServices {
		item := ContractImplementationDTO{
			ServiceID:           svc.ID,
			ServiceName:         svc.ServiceName,
			IsCustomServiceName: svc.IsCustomServiceName,
			ImplKey:             svc.ImplKey,
			CreatedAt:           svc.CreatedAt,
		}
		if svc.ModuleElementID != nil && *svc.ModuleElementID > 0 {
			modID := *svc.ModuleElementID
			item.ModuleID = uint64(modID)
			if snap != nil {
				if summary := snap.ModuleSummary(modID); summary != nil {
					item.ModuleCode = summary.Code
					item.ModuleName = summary.Name
					if summary.OwnerID != nil {
						item.Owner = ownerNames[*summary.OwnerID]
					}
				}
				if sub := snap.SubsystemOf(modID); sub != nil {
					item.SubsystemName = sub.DisplayName()
				}
				if pID := snap.PrimaryArchProcessID(modID); pID != nil {
					if ap, ok := archProcByID[*pID]; ok {
						apID := ap.ID
						item.ArchProcessID = &apID
						item.ArchProcessCode = ap.Code
						item.ArchProcessName = ap.Name
					}
				}
			}
		}
		detail.Implementations = append(detail.Implementations, item)
	}

	// 2. 查询所有分发依赖
	var deps []models.ModuleDependency
	if err := db.Where("contract_id = ?", id).
		Order("id ASC").
		Find(&deps).Error; err != nil {
		return nil, err
	}

	for _, d := range deps {
		item := ContractDispatchConsumerDTO{
			DependencyID: d.ID,
			ModuleID:     uint64(d.ConsumerElementID),
			CreatedAt:    d.CreatedAt,
		}
		if snap != nil {
			if summary := snap.ModuleSummary(d.ConsumerElementID); summary != nil {
				item.ModuleCode = summary.Code
				item.ModuleName = summary.Name
			}
			if sub := snap.SubsystemOf(d.ConsumerElementID); sub != nil {
				item.SubsystemName = sub.DisplayName()
			}
			if pID := snap.PrimaryArchProcessID(d.ConsumerElementID); pID != nil {
				if ap, ok := archProcByID[*pID]; ok {
					apID := ap.ID
					item.ArchProcessID = &apID
					item.ArchProcessCode = ap.Code
					item.ArchProcessName = ap.Name
				}
			}
		}
		detail.DispatchConsumers = append(detail.DispatchConsumers, item)
	}

	return detail, nil
}

// ListServiceContracts 分页筛选多实现服务契约
func ListServiceContracts(db *gorm.DB, filter ServiceContractFilter) ([]ServiceContractListItemDTO, int64, error) {
	page := filter.Page
	if page < 1 {
		page = 1
	}
	pageSize := filter.PageSize
	if pageSize < 1 || pageSize > 1000 {
		pageSize = 25
	}

	query := db.Model(&models.ServiceContract{})
	if filter.ProductID > 0 {
		query = query.Where("product_id = ?", filter.ProductID)
	}
	if filter.DefinerModuleID > 0 {
		query = query.Where("definer_element_id = ?", filter.DefinerModuleID)
	}
	if filter.ServiceName != "" {
		query = query.Where("service_name = ?", filter.ServiceName)
	}
	if filter.Search != "" {
		s := "%" + filter.Search + "%"
		query = query.Where("service_name ILIKE ? OR description ILIKE ?", s, s)
	}

	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}

	var contracts []models.ServiceContract
	offset := (page - 1) * pageSize
	if err := query.Order("id DESC").Offset(offset).Limit(pageSize).Find(&contracts).Error; err != nil {
		return nil, 0, err
	}

	if len(contracts) == 0 {
		return []ServiceContractListItemDTO{}, total, nil
	}

	contractIDs := make([]uint64, len(contracts))
	for i, c := range contracts {
		contractIDs[i] = c.ID
	}

	// 聚合统计实现数与部署数（已绑定至少 1 个架构进程的实现视为已部署）
	type implAgg struct {
		ContractID    uint64
		TotalCount    int
		DeployedCount int
	}
	var implAggs []implAgg
	_ = db.Table("contract_module_services ms").
		Select("ms.contract_id, COUNT(DISTINCT ms.id) as total_count, COUNT(DISTINCT CASE WHEN mpb.id IS NOT NULL THEN ms.id END) as deployed_count").
		Joins("LEFT JOIN contract_module_process_bindings mpb ON mpb.module_element_id = ms.module_element_id").
		Where("ms.contract_id IN ?", contractIDs).
		Group("ms.contract_id").
		Scan(&implAggs)

	implMap := make(map[uint64]implAgg)
	for _, a := range implAggs {
		implMap[a.ContractID] = a
	}

	// 聚合统计分发消费方数
	type depAgg struct {
		ContractID uint64
		Count      int
	}
	var depAggs []depAgg
	_ = db.Table("contract_module_dependencies").
		Select("contract_id, COUNT(id) as count").
		Where("contract_id IN ?", contractIDs).
		Group("contract_id").
		Scan(&depAggs)

	depMap := make(map[uint64]int)
	for _, a := range depAggs {
		depMap[a.ContractID] = a.Count
	}

	snapByProduct := make(map[uint]*archsnap.ProductArchSnapshot)
	getSnap := func(pid uint) *archsnap.ProductArchSnapshot {
		if s, ok := snapByProduct[pid]; ok {
			return s
		}
		s, _ := archsnap.LoadProductArchSnapshot(db, pid)
		snapByProduct[pid] = s
		return s
	}

	items := make([]ServiceContractListItemDTO, len(contracts))
	for i, c := range contracts {
		subName := ""
		defCode := ""
		defName := ""
		if snap := getSnap(c.ProductID); snap != nil {
			if summary := snap.ModuleSummary(c.DefinerElementID); summary != nil {
				defCode = summary.Code
				defName = summary.Name
			}
			if sub := snap.SubsystemOf(c.DefinerElementID); sub != nil {
				subName = sub.DisplayName()
			}
		}
		agg := implMap[c.ID]
		items[i] = ServiceContractListItemDTO{
			ID:                    c.ID,
			ServiceName:           c.ServiceName,
			DefinerModuleID:       uint64(c.DefinerElementID),
			DefinerModuleCode:     defCode,
			DefinerModuleName:     defName,
			SubsystemName:         subName,
			ProvideMode:           c.ProvideMode,
			ImplKeyLabel:          c.ImplKeyLabel,
			Description:           c.Description,
			ImplCount:             agg.TotalCount,
			DeployedImplCount:     agg.DeployedCount,
			DispatchConsumerCount: depMap[c.ID],
			CreatedBy:             c.CreatedBy,
			UpdatedBy:             c.UpdatedBy,
			CreatedAt:             c.CreatedAt,
			UpdatedAt:             c.UpdatedAt,
		}
	}

	return items, total, nil
}

// UpdateServiceContract 更新契约属性（标签与说明）
func UpdateServiceContract(db *gorm.DB, id uint64, in UpdateServiceContractInput, productID ...uint) (*models.ServiceContract, *models.ServiceContract, error) {
	var before models.ServiceContract
	q := db.Where("id = ?", id)
	if len(productID) > 0 && productID[0] > 0 {
		q = q.Where("product_id = ?", productID[0])
	}
	if err := q.First(&before).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, archsnap.ErrServiceContractNotFound
		}
		return nil, nil, err
	}

	after := before
	after.ImplKeyLabel = strings.TrimSpace(in.ImplKeyLabel)
	after.Description = strings.TrimSpace(in.Description)
	after.UpdatedBy = in.OperatorID

	if err := db.Model(&models.ServiceContract{}).Where("id = ?", id).Updates(map[string]interface{}{
		"impl_key_label": after.ImplKeyLabel,
		"description":    after.Description,
		"updated_by":     after.UpdatedBy,
	}).Error; err != nil {
		return nil, nil, err
	}

	return &before, &after, nil
}

// DeleteServiceContract 删除契约（存在关联实现或分发依赖时阻断）
func DeleteServiceContract(db *gorm.DB, id uint64, productID ...uint) (*models.ServiceContract, error) {
	var contract models.ServiceContract
	q := db.Where("id = ?", id)
	if len(productID) > 0 && productID[0] > 0 {
		q = q.Where("product_id = ?", productID[0])
	}
	if err := q.First(&contract).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, archsnap.ErrServiceContractNotFound
		}
		return nil, err
	}

	var implCount int64
	if err := db.Model(&models.ModuleService{}).Where("contract_id = ?", id).Count(&implCount).Error; err != nil {
		return nil, err
	}
	if implCount > 0 {
		return nil, archsnap.ErrContractHasImplementations
	}

	var depCount int64
	if err := db.Model(&models.ModuleDependency{}).Where("contract_id = ?", id).Count(&depCount).Error; err != nil {
		return nil, err
	}
	if depCount > 0 {
		return nil, archsnap.ErrContractHasDependencies
	}

	if err := db.Delete(&contract).Error; err != nil {
		return nil, err
	}

	return &contract, nil
}

// ConvertExclusiveToMultiImplContract 在单个数据库事务内将既有独占 ModuleService 升级为 ServiceContract + 首个实现 (ADR-16 §7.4)
func ConvertExclusiveToMultiImplContract(db *gorm.DB, in ConvertExclusiveContractInput) (*models.ServiceContract, *models.ModuleService, error) {
	implKey := strings.TrimSpace(in.InitialImplKey)
	if !archsnap.ImplKeyRegex.MatchString(implKey) {
		return nil, nil, archsnap.ErrInvalidImplKey
	}

	var targetSvc models.ModuleService
	if err := db.First(&targetSvc, in.ServiceID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, archsnap.ErrModuleServiceNotFound
		}
		return nil, nil, err
	}
	if targetSvc.ContractID != nil {
		return nil, nil, archsnap.ErrNotExclusiveService
	}

	_, defProf, err := archsnap.ResolveAndValidateModuleElement(db, targetSvc.ProductID, uint(in.DefinerModuleID))
	if err != nil {
		if errors.Is(err, archsnap.ErrElementNotFound) || errors.Is(err, archsnap.ErrElementTypeInvalid) {
			return nil, nil, archsnap.ErrModuleNotFound
		}
		return nil, nil, err
	}
	if defProf == nil || defProf.ModuleKind != models.ModuleKindContractLib {
		return nil, nil, archsnap.ErrDefinerNotContractLib
	}

	var createdContract *models.ServiceContract
	var updatedSvc *models.ModuleService

	err = db.Transaction(func(tx *gorm.DB) error {
		// 1. 获取 service_name 锁
		if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtext(?))", targetSvc.ServiceName).Error; err != nil {
			return err
		}

		// 2. 检查同产品契约是否已存在
		var contractCount int64
		if err := tx.Model(&models.ServiceContract{}).Where("product_id = ? AND service_name = ?", targetSvc.ProductID, targetSvc.ServiceName).Count(&contractCount).Error; err != nil {
			return err
		}
		if contractCount > 0 {
			return archsnap.ErrServiceNameOccupiedByContract
		}

		// 3. 创建 ServiceContract
		contract := &models.ServiceContract{
			ProductID:        targetSvc.ProductID,
			ServiceName:      targetSvc.ServiceName,
			DefinerElementID: uint(in.DefinerModuleID),
			ProvideMode:      models.ContractProvideModeMultiImpl,
			ImplKeyLabel:     strings.TrimSpace(in.ImplKeyLabel),
			Description:      strings.TrimSpace(in.Description),
			CreatedBy:        in.OperatorID,
			UpdatedBy:        in.OperatorID,
		}
		if err := tx.Create(contract).Error; err != nil {
			return err
		}

		// 4. 更新存量 ModuleService 为首个实现记录（保留其原始 service_id）
		if err := tx.Model(&models.ModuleService{}).Where("id = ?", targetSvc.ID).Updates(map[string]interface{}{
			"contract_id":            contract.ID,
			"impl_key":               implKey,
			"is_custom_service_name": false,
		}).Error; err != nil {
			return err
		}

		// 5. 若请求将既有依赖转换为 DISPATCH
		if in.ConvertDependentsToDispatch {
			if err := tx.Model(&models.ModuleDependency{}).
				Where("service_id = ?", targetSvc.ID).
				Updates(map[string]interface{}{
					"service_id":  nil,
					"contract_id": contract.ID,
				}).Error; err != nil {
				return err
			}
		}

		if targetSvc.ModuleElementID != nil {
			if err := archsnap.ValidateContractRealizationGuard(tx, contract.ID, *targetSvc.ModuleElementID); err != nil {
				return err
			}
		}
		if err := archsnap.ValidateAllTopologyLayerAndCycleConstraintsForProduct(tx, targetSvc.ProductID); err != nil {
			return err
		}

		targetSvc.ContractID = &contract.ID
		targetSvc.ImplKey = implKey
		targetSvc.IsCustomServiceName = false
		createdContract = contract
		updatedSvc = &targetSvc
		return nil
	})

	if err != nil {
		return nil, nil, err
	}
	return createdContract, updatedSvc, nil
}

// AttachExclusiveToMultiImplContract 将既有独占 ModuleService（例如 DH_SyncService）无损归入既有 LIB 契约的自定义命名实现 (ADR-16 v2.0)
func AttachExclusiveToMultiImplContract(db *gorm.DB, in AttachExclusiveToContractInput) (*models.ServiceContract, *models.ModuleService, int64, error) {
	implKey := strings.TrimSpace(in.ImplKey)
	if !archsnap.ImplKeyRegex.MatchString(implKey) {
		return nil, nil, 0, archsnap.ErrInvalidImplKey
	}

	var contract models.ServiceContract
	if err := db.First(&contract, in.ContractID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, 0, archsnap.ErrServiceContractNotFound
		}
		return nil, nil, 0, err
	}

	var targetSvc models.ModuleService
	if err := db.First(&targetSvc, in.ServiceID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, 0, archsnap.ErrModuleServiceNotFound
		}
		return nil, nil, 0, err
	}
	if contract.ProductID != targetSvc.ProductID {
		return nil, nil, 0, archsnap.ErrServiceContractNotFound
	}
	if targetSvc.ContractID != nil {
		return nil, nil, 0, archsnap.ErrNotExclusiveService
	}

	isCustom := targetSvc.ServiceName != contract.ServiceName
	var convertedDeps int64

	err := db.Transaction(func(tx *gorm.DB) error {
		if err := archsnap.LockServiceNamesSorted(tx, contract.ServiceName, targetSvc.ServiceName); err != nil {
			return err
		}

		// 检查同一契约下 impl_key 与 module_id 唯一性
		var dupImplCount int64
		if err := tx.Model(&models.ModuleService{}).
			Where("contract_id = ? AND impl_key = ?", contract.ID, implKey).
			Count(&dupImplCount).Error; err != nil {
			return err
		}
		if dupImplCount > 0 {
			return archsnap.ErrDuplicateImplKey
		}

		var dupModCount int64
		if err := tx.Model(&models.ModuleService{}).
			Where("contract_id = ? AND module_element_id = ?", contract.ID, targetSvc.ModuleElementID).
			Count(&dupModCount).Error; err != nil {
			return err
		}
		if dupModCount > 0 {
			return archsnap.ErrModuleAlreadyImplementsContract
		}

		// 若归入后仍采用共享契约名，则须通过 A-09 进程互斥检查；自定义名（如 DH_SyncService）豁免 A-09
		if !isCustom && targetSvc.ModuleElementID != nil {
			if err := archsnap.AssertContractImplProcessDisjoint(tx, uint64(*targetSvc.ModuleElementID), &contract.ID, nil); err != nil {
				return err
			}
		}

		if err := tx.Model(&models.ModuleService{}).Where("id = ?", targetSvc.ID).Updates(map[string]interface{}{
			"contract_id":            contract.ID,
			"impl_key":               implKey,
			"is_custom_service_name": isCustom,
		}).Error; err != nil {
			return err
		}

		if in.ConvertDependentsToDispatch {
			var directDeps []models.ModuleDependency
			if err := tx.Where("service_id = ?", targetSvc.ID).Find(&directDeps).Error; err != nil {
				return err
			}
			for _, dep := range directDeps {
				var existingDispatchCount int64
				if err := tx.Model(&models.ModuleDependency{}).
					Where("consumer_element_id = ? AND contract_id = ?", dep.ConsumerElementID, contract.ID).
					Count(&existingDispatchCount).Error; err != nil {
					return err
				}
				if existingDispatchCount > 0 {
					// 消费方已声明对该契约的 DISPATCH 依赖，删除冗余的直连记录即可
					if err := tx.Delete(&models.ModuleDependency{}, dep.ID).Error; err != nil {
						return err
					}
					continue
				}
				if err := tx.Model(&models.ModuleDependency{}).Where("id = ?", dep.ID).Updates(map[string]interface{}{
					"service_id":  nil,
					"contract_id": contract.ID,
				}).Error; err != nil {
					return err
				}
				convertedDeps++
			}
		}

		if targetSvc.ModuleElementID != nil {
			if err := archsnap.ValidateContractRealizationGuard(tx, contract.ID, *targetSvc.ModuleElementID); err != nil {
				return err
			}
		}
		if err := archsnap.ValidateAllTopologyLayerAndCycleConstraintsForProduct(tx, contract.ProductID); err != nil {
			return err
		}

		targetSvc.ContractID = &contract.ID
		targetSvc.ImplKey = implKey
		targetSvc.IsCustomServiceName = isCustom
		targetSvc.ContractServiceName = contract.ServiceName
		return nil
	})

	if err != nil {
		return nil, nil, 0, err
	}
	return &contract, &targetSvc, convertedDeps, nil
}

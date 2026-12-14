package topology

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"code-contract/models"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrClaimForbidden      = errors.New("无权将服务认领到目标功能模块（仅模块负责人、子系统负责人或管理员可操作）")
	ErrClaimEmptyItems     = errors.New("请至少选择一项待认领服务")
	ErrClaimAlreadyClaimed = errors.New("目标服务已被其他模块认领")
	ErrUnclaimNotClaimed   = errors.New("目标服务尚未被认领，无需取消")
	ErrSplitInvalidInput   = errors.New("多实现拆分参数不合法")
	ErrArchProcessNotFound = errors.New("标准架构物理进程不存在")
)

const (
	UnclaimActionUnclaimed = "UNCLAIMED"
	UnclaimActionMerged    = "MERGED"
	UnclaimActionDeleted   = "DELETED"
)

// ClaimPlacementMismatchError 不变量 I4 阻断错误（HTTP 422 CLAIM_PLACEMENT_MISMATCH）
type ClaimPlacementMismatchError struct {
	Code                   string   `json:"code"`
	Message                string   `json:"error"`
	ServiceID              uint64   `json:"service_id"`
	ServiceName            string   `json:"service_name"`
	ExpectedArchProcessID  *uint64  `json:"expected_arch_process_id,omitempty"`
	ExpectedArchProcessIDs []uint64 `json:"expected_arch_process_ids,omitempty"`
	ActualArchProcessIDs   []uint64 `json:"actual_arch_process_ids,omitempty"`
	MissingArchProcessIDs  []uint64 `json:"missing_arch_process_ids,omitempty"`
}

func (e *ClaimPlacementMismatchError) Error() string {
	return e.Message
}

// ClaimItem 单宿主/多宿主认领条目
type ClaimItem struct {
	ServiceID       uint64 `json:"service_id"`
	ModuleID        uint64 `json:"module_id"`
	ImplKey         string `json:"impl_key,omitempty"`
	AutoBindProcess *bool  `json:"auto_bind_process,omitempty"`
}

// ClaimResult 单宿主批量认领结果
type ClaimResult struct {
	ClaimedCount     int     `json:"claimed_count"`
	AttributionJobID *uint64 `json:"attribution_job_id,omitempty"`
}

// SplitImplInput 多宿主拆分单个物理进程实现配置
type SplitImplInput struct {
	ArchProcessID uint64 `json:"arch_process_id"`
	ModuleID      uint64 `json:"module_id"`
	ImplKey       string `json:"impl_key"`
}

// SplitMultiImplInput 多宿主未认领服务拆分入参
type SplitMultiImplInput struct {
	SourceServiceID uint64           `json:"source_service_id"`
	DefinerModuleID uint64           `json:"definer_module_id"`
	Implementations []SplitImplInput `json:"implementations"`
}

// SplitMultiImplResult 多宿主拆分结果
type SplitMultiImplResult struct {
	Contract         *models.ServiceContract `json:"contract"`
	Implementations  []models.ModuleService  `json:"implementations"`
	AttributionJobID *uint64                 `json:"attribution_job_id,omitempty"`
}

// UnclaimResult 取消认领结果
type UnclaimResult struct {
	Action    string `json:"action"`
	ServiceID uint64 `json:"service_id"`
}

// ClaimMultiInstanceItem 多实例契约批量认领条目
type ClaimMultiInstanceItem struct {
	ServiceID uint64 `json:"service_id"`
	ModuleID  uint64 `json:"module_id"`
	ImplKey   string `json:"impl_key"`
}

// ClaimMultiInstanceInput 多实例归并认领到同一 ServiceContract 的入参
type ClaimMultiInstanceInput struct {
	ProtoServiceName            string                   `json:"proto_service_name"`
	DefinerModuleID             uint64                   `json:"definer_module_id"`
	ConvertDependentsToDispatch bool                     `json:"convert_dependents_to_dispatch"`
	Items                       []ClaimMultiInstanceItem `json:"items"`
}

// ClaimMultiInstanceResult 多实例归并认领结果
type ClaimMultiInstanceResult struct {
	Contract                  *models.ServiceContract `json:"contract"`
	BoundServices             []models.ModuleService  `json:"bound_services"`
	ConvertedDispatchDepCount int                     `json:"converted_dispatch_dep_count"`
	AttributionJobID          *uint64                 `json:"attribution_job_id,omitempty"`
}

func canOperateModuleElement(db *gorm.DB, op Operator, moduleElemID uint) bool {
	if op.IsAdmin {
		return true
	}
	return IsUserElementStakeholder(db, moduleElemID, op.UserID, true)
}

// 普通认领只允许目标模块或所属子系统的负责人及管理员。绑定等操作仍使用通用权限。
func canClaimModule(db *gorm.DB, op Operator, module *models.PlatformArchElement) bool {
	if op.IsAdmin {
		return true
	}
	if op.UserID == 0 {
		return false
	}
	if module.OwnerID != nil && *module.OwnerID == op.UserID {
		return true
	}
	_, subID, err := models.ResolveElementProductAndSubsystemID(db, module.ID)
	if err != nil || subID == 0 {
		return false
	}
	var sub models.PlatformArchElement
	return db.Select("owner_id").First(&sub, subID).Error == nil && sub.OwnerID != nil && *sub.OwnerID == op.UserID
}

func queryBoundProcessIDsTx(tx *gorm.DB, moduleElemID uint) ([]uint64, error) {
	var ids []uint64
	if err := tx.Model(&models.ModuleProcessBinding{}).
		Where("module_element_id = ?", moduleElemID).
		Order("id ASC").
		Pluck("arch_process_id", &ids).Error; err != nil {
		return nil, err
	}
	return ids, nil
}

func containsUint64(slice []uint64, target uint64) bool {
	for _, v := range slice {
		if v == target {
			return true
		}
	}
	return false
}

func ensureAutoBindingTx(tx *gorm.DB, productID uint, moduleElemID uint, archProcessID uint64, operatorID uint) error {
	row := models.ModuleProcessBinding{
		ProductID:       productID,
		ModuleElementID: moduleElemID,
		ArchProcessID:   archProcessID,
		BindingSource:   models.BindingSourceClaimAuto,
		CreatedBy:       operatorID,
	}
	return tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "module_element_id"}, {Name: "arch_process_id"}},
		DoNothing: true,
	}).Create(&row).Error
}

// queryAuthorityActiveArchProcessIDs 查询服务在权威 SHARED + CONFIRMED 环境的 ACTIVE 放置唯一 ArchProcessID 集合
func queryAuthorityActiveArchProcessIDs(tx *gorm.DB, serviceID uint64) ([]uint64, error) {
	var pls []models.ServicePlacement
	if err := tx.Preload("Agent").Preload("ArchProcess").
		Where("module_service_id = ? AND status = ?", serviceID, models.PlacementStatusActive).
		Find(&pls).Error; err != nil {
		return nil, err
	}
	seen := make(map[uint64]struct{})
	out := make([]uint64, 0, len(pls))
	for _, pl := range pls {
		if pl.Agent == nil || pl.Agent.Scope != models.ScopeShared {
			continue
		}
		if pl.ArchProcess == nil || pl.ArchProcess.Lifecycle != models.ArchProcLifecycleConfirmed {
			continue
		}
		if _, ok := seen[pl.ArchProcessID]; !ok {
			seen[pl.ArchProcessID] = struct{}{}
			out = append(out, pl.ArchProcessID)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out, nil
}

func enqueueReattributeJobTx(tx *gorm.DB, productID uint, serviceNames []string, triggerType string, targetID uint64, userID uint) (*uint64, error) {
	if len(serviceNames) == 0 {
		return nil, nil
	}
	seen := make(map[string]struct{}, len(serviceNames))
	uniq := make([]string, 0, len(serviceNames))
	for _, n := range serviceNames {
		trimmed := strings.TrimSpace(n)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; !ok {
			seen[trimmed] = struct{}{}
			uniq = append(uniq, trimmed)
		}
	}
	if len(uniq) == 0 {
		return nil, nil
	}
	scopePayload, _ := json.Marshal(map[string]interface{}{
		"service_names": uniq,
		"trigger_type":  triggerType,
		"target_id":     targetID,
	})
	job := models.AttributionJob{
		ProductID: productID,
		JobType:   models.AttrJobTypeReattribute,
		ScopeJSON: datatypes.JSON(scopePayload),
		Status:    models.AttrJobStatusPending,
		CreatedBy: userID,
	}
	if err := tx.Create(&job).Error; err != nil {
		return nil, err
	}
	jobID := job.ID
	return &jobID, nil
}

// ClaimServices 单宿主批量认领（支持 1 进程 : N 模块、ModuleOwnerOrAdminGuard 与不变量 I4）
func ClaimServices(ctx context.Context, db *gorm.DB, op Operator, items []ClaimItem) (*ClaimResult, error) {
	if len(items) == 0 {
		return nil, ErrClaimEmptyItems
	}
	seenSvc := make(map[uint64]struct{}, len(items))
	for _, it := range items {
		if it.ServiceID == 0 || it.ModuleID == 0 {
			return nil, ErrSplitInvalidInput
		}
		if _, dup := seenSvc[it.ServiceID]; dup {
			return nil, ErrSplitInvalidInput
		}
		seenSvc[it.ServiceID] = struct{}{}
	}

	var result ClaimResult
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		type claimModInfo struct {
			elem     *models.PlatformArchElement
			prof     *models.ArchProfile
			boundAPs []uint64
		}
		modCache := make(map[uint64]*claimModInfo)
		svcList := make([]*models.ModuleService, 0, len(items))

		// 1. 预加载并严格检验存在性与 RBAC（任意一项越权则整批 403 零写入）
		for _, it := range items {
			var svc models.ModuleService
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&svc, it.ServiceID).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrModuleServiceNotFound
				}
				return err
			}
			svcList = append(svcList, &svc)

			if _, ok := modCache[it.ModuleID]; !ok {
				elem, prof, vErr := ResolveAndValidateModuleElement(tx, svc.ProductID, uint(it.ModuleID))
				if vErr != nil {
					if errors.Is(vErr, ErrElementNotFound) || errors.Is(vErr, ErrElementTypeInvalid) {
						return ErrModuleNotFound
					}
					return vErr
				}
				if !canClaimModule(tx, op, elem) {
					return ErrClaimForbidden
				}
				boundAPs, bErr := queryBoundProcessIDsTx(tx, elem.ID)
				if bErr != nil {
					return bErr
				}
				modCache[it.ModuleID] = &claimModInfo{
					elem:     elem,
					prof:     prof,
					boundAPs: boundAPs,
				}
			}
		}

		// 2. 逐项校验业务约束、I4 放置一致性并执行认领与 ModuleProcessBinding 回填
		now := time.Now().UTC()
		svcNames := make([]string, 0, len(items))

		for idx, it := range items {
			svc := svcList[idx]
			mi := modCache[it.ModuleID]
			if mi.prof != nil && mi.prof.ModuleKind == models.ModuleKindContractLib {
				return ErrContractLibNoProvide
			}
			if svc.IsClaimed() {
				return ErrClaimAlreadyClaimed
			}

			apIDs, err := queryAuthorityActiveArchProcessIDs(tx, svc.ID)
			if err != nil {
				return err
			}
			var firstExpected *uint64
			if len(mi.boundAPs) > 0 {
				v := mi.boundAPs[0]
				firstExpected = &v
			}
			missingAPs := make([]uint64, 0, len(apIDs))
			for _, apID := range apIDs {
				if !containsUint64(mi.boundAPs, apID) {
					missingAPs = append(missingAPs, apID)
				}
			}
			if len(missingAPs) > 0 {
				allowAutoBind := false
				if it.AutoBindProcess != nil {
					allowAutoBind = *it.AutoBindProcess
				} else if len(apIDs) == 1 && len(mi.boundAPs) == 0 {
					allowAutoBind = true
				}
				if !allowAutoBind {
					var msg string
					if len(mi.boundAPs) > 0 {
						msg = fmt.Sprintf("服务 [%s] 活跃宿主进程 %v 存在未绑定到目标模块 [%s] (已绑 %v) 的差集 %v", svc.ServiceName, apIDs, mi.elem.DisplayName(), mi.boundAPs, missingAPs)
					} else {
						msg = fmt.Sprintf("服务 [%s] 在权威环境存在 %d 个活跃物理进程 %v，且尚未启用 auto_bind_process 自动补绑", svc.ServiceName, len(apIDs), apIDs)
					}
					return &ClaimPlacementMismatchError{
						Code:                   "CLAIM_PLACEMENT_MISMATCH",
						Message:                msg,
						ServiceID:              svc.ID,
						ServiceName:            svc.ServiceName,
						ExpectedArchProcessID:  firstExpected,
						ExpectedArchProcessIDs: append([]uint64(nil), mi.boundAPs...),
						ActualArchProcessIDs:   apIDs,
						MissingArchProcessIDs:  missingAPs,
					}
				}
				for _, procP := range missingAPs {
					pCopy := procP
					if err := AssertContractImplProcessDisjoint(tx, uint64(mi.elem.ID), nil, &pCopy); err != nil {
						return err
					}
					if err := ensureAutoBindingTx(tx, svc.ProductID, mi.elem.ID, pCopy, op.UserID); err != nil {
						return err
					}
					mi.boundAPs = append(mi.boundAPs, pCopy)
				}
			}

			if err := tx.Model(&models.ModuleService{}).Where("id = ?", svc.ID).Updates(map[string]interface{}{
				"module_element_id": mi.elem.ID,
				"claimed_at":        &now,
				"claimed_by":        op.UserID,
				"auto_claimed":      false,
				"claim_locked":      true,
			}).Error; err != nil {
				return err
			}
			svcNames = append(svcNames, svc.ServiceName)
		}

		attrPID := uint(0)
		if len(svcList) > 0 {
			attrPID = svcList[0].ProductID
		}
		jobID, err := enqueueReattributeJobTx(tx, attrPID, svcNames, "SERVICE_CLAIM", items[0].ServiceID, op.UserID)
		if err != nil {
			return err
		}
		result.ClaimedCount = len(items)
		result.AttributionJobID = jobID
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &result, nil
}

// SplitMultiImpl 管理员将多宿主未认领服务拆分为 ServiceContract + 多个 MULTI_IMPL 实现行并迁移放置
func SplitMultiImpl(ctx context.Context, db *gorm.DB, op Operator, in SplitMultiImplInput) (*SplitMultiImplResult, error) {
	if !op.IsAdmin {
		return nil, ErrClaimForbidden
	}
	if in.SourceServiceID == 0 || in.DefinerModuleID == 0 || len(in.Implementations) < 2 {
		return nil, ErrSplitInvalidInput
	}

	// 基础结构与去重检验
	seenAP := make(map[uint64]struct{}, len(in.Implementations))
	seenMod := make(map[uint64]struct{}, len(in.Implementations))
	seenKey := make(map[string]struct{}, len(in.Implementations))
	for i := range in.Implementations {
		impl := &in.Implementations[i]
		impl.ImplKey = strings.TrimSpace(impl.ImplKey)
		if impl.ArchProcessID == 0 || impl.ModuleID == 0 || !implKeyRegex.MatchString(impl.ImplKey) {
			return nil, ErrSplitInvalidInput
		}
		if _, ok := seenAP[impl.ArchProcessID]; ok {
			return nil, ErrSplitInvalidInput
		}
		if _, ok := seenMod[impl.ModuleID]; ok {
			return nil, ErrSplitInvalidInput
		}
		if _, ok := seenKey[impl.ImplKey]; ok {
			return nil, ErrSplitInvalidInput
		}
		seenAP[impl.ArchProcessID] = struct{}{}
		seenMod[impl.ModuleID] = struct{}{}
		seenKey[impl.ImplKey] = struct{}{}
	}

	var res SplitMultiImplResult
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var src models.ModuleService
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&src, in.SourceServiceID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrModuleServiceNotFound
			}
			return err
		}
		if src.IsClaimed() || src.ContractID != nil {
			return ErrClaimAlreadyClaimed
		}

		_, defProf, vErr := ResolveAndValidateModuleElement(tx, src.ProductID, uint(in.DefinerModuleID))
		if vErr != nil {
			if errors.Is(vErr, ErrElementNotFound) || errors.Is(vErr, ErrElementTypeInvalid) {
				return ErrModuleNotFound
			}
			return vErr
		}
		if defProf == nil || defProf.ModuleKind != models.ModuleKindContractLib {
			return ErrDefinerNotContractLib
		}

		if err := lockServiceNamesSorted(tx, src.ServiceName); err != nil {
			return err
		}

		// 校验源服务权威环境 ACTIVE 放置必须全部被 implementations 覆盖
		activeAPIDs, err := queryAuthorityActiveArchProcessIDs(tx, src.ID)
		if err != nil {
			return err
		}
		for _, apID := range activeAPIDs {
			if _, covered := seenAP[apID]; !covered {
				return ErrSplitInvalidInput
			}
		}

		// 校验每个目标 ArchProcess 与目标 Module 的存在性及 I4 一致性
		type splitModInfo struct {
			elem     *models.PlatformArchElement
			boundAPs []uint64
		}
		targetMods := make(map[uint64]*splitModInfo, len(in.Implementations))
		for _, impl := range in.Implementations {
			var ap models.ArchProcess
			if err := tx.Select("id").Where("id = ? AND product_id = ?", impl.ArchProcessID, src.ProductID).First(&ap).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrSplitInvalidInput
				}
				return err
			}
			elem, prof, mErr := ResolveAndValidateModuleElement(tx, src.ProductID, uint(impl.ModuleID))
			if mErr != nil {
				if errors.Is(mErr, ErrElementNotFound) || errors.Is(mErr, ErrElementTypeInvalid) {
					return ErrModuleNotFound
				}
				return mErr
			}
			if prof != nil && prof.ModuleKind == models.ModuleKindContractLib {
				return ErrContractLibNoProvide
			}
			boundAPs, bErr := queryBoundProcessIDsTx(tx, elem.ID)
			if bErr != nil {
				return bErr
			}
			if len(boundAPs) > 0 && !containsUint64(boundAPs, impl.ArchProcessID) {
				exp := boundAPs[0]
				return &ClaimPlacementMismatchError{
					Code:                  "CLAIM_PLACEMENT_MISMATCH",
					Message:               fmt.Sprintf("模块 [%s] 已绑定进程 #%d，与拆分配对进程 #%d 不一致", elem.DisplayName(), exp, impl.ArchProcessID),
					ServiceID:             src.ID,
					ServiceName:           src.ServiceName,
					ExpectedArchProcessID: &exp,
					ActualArchProcessIDs:  []uint64{impl.ArchProcessID},
				}
			}
			targetMods[impl.ModuleID] = &splitModInfo{elem: elem, boundAPs: boundAPs}
		}

		// 新建或复用 ServiceContract
		var contract models.ServiceContract
		findErr := tx.Where("product_id = ? AND service_name = ?", src.ProductID, src.ServiceName).First(&contract).Error
		if errors.Is(findErr, gorm.ErrRecordNotFound) {
			contract = models.ServiceContract{
				ProductID:        src.ProductID,
				ServiceName:      src.ServiceName,
				DefinerElementID: uint(in.DefinerModuleID),
				ProvideMode:      models.ContractProvideModeMultiImpl,
				CreatedBy:        op.UserID,
				UpdatedBy:        op.UserID,
			}
			if err := tx.Create(&contract).Error; err != nil {
				return err
			}
		} else if findErr != nil {
			return findErr
		} else if uint64(contract.DefinerElementID) != in.DefinerModuleID {
			return ErrServiceNameOccupiedByContract
		}

		now := time.Now().UTC()
		createdImpls := make([]models.ModuleService, 0, len(in.Implementations))
		implByAP := make(map[uint64]uint64, len(in.Implementations))

		for _, item := range in.Implementations {
			mi := targetMods[item.ModuleID]
			if len(mi.boundAPs) == 0 {
				if err := ensureAutoBindingTx(tx, src.ProductID, mi.elem.ID, item.ArchProcessID, op.UserID); err != nil {
					return err
				}
				mi.boundAPs = append(mi.boundAPs, item.ArchProcessID)
			}

			apCopy := item.ArchProcessID
			if err := AssertContractImplProcessDisjoint(tx, uint64(mi.elem.ID), &contract.ID, &apCopy); err != nil {
				return err
			}
			if err := ValidateContractRealizationGuard(tx, contract.ID, mi.elem.ID); err != nil {
				return err
			}

			diffPaths := src.DiffIgnorePaths
			if len(diffPaths) == 0 {
				diffPaths = datatypes.JSON("[]")
			}
			newImpl := models.ModuleService{
				ProductID:            src.ProductID,
				ModuleElementID:      models.UintPtr(mi.elem.ID),
				ContractID:           &contract.ID,
				ServiceName:          src.ServiceName,
				ProtoServiceName:     src.ProtoServiceName,
				ImplKey:              item.ImplKey,
				IsCustomServiceName:  false,
				Source:               src.Source,
				ProtoMatchConfidence: src.ProtoMatchConfidence,
				ProtoSuggestedName:   src.ProtoSuggestedName,
				ClaimedAt:            &now,
				ClaimedBy:            op.UserID,
				DiffIgnorePaths:      diffPaths,
				Description:          src.Description,
				CreatedBy:            op.UserID,
			}
			if err := tx.Create(&newImpl).Error; err != nil {
				return err
			}

			// 按 arch_process_id 将源服务权威放置迁移至对应实现行
			if err := tx.Model(&models.ServicePlacement{}).
				Where("module_service_id = ? AND arch_process_id = ?", src.ID, item.ArchProcessID).
				Update("module_service_id", newImpl.ID).Error; err != nil {
				return err
			}

			implByAP[item.ArchProcessID] = newImpl.ID
			createdImpls = append(createdImpls, newImpl)
		}

		// 若原未认领身份名下无残留放置（如无 PRIVATE 放置），迁移/清空引用并删除原未认领身份行
		var remainingPls int64
		if err := tx.Model(&models.ServicePlacement{}).Where("module_service_id = ?", src.ID).Count(&remainingPls).Error; err != nil {
			return err
		}
		if remainingPls == 0 {
			var pdeps []models.ProcessDependency
			if err := tx.Where("service_id = ?", src.ID).Find(&pdeps).Error; err != nil {
				return err
			}
			for _, pd := range pdeps {
				var targetSvcID *uint64
				if pd.ProviderArchProcessID != nil {
					if mapped, ok := implByAP[*pd.ProviderArchProcessID]; ok {
						idCopy := mapped
						targetSvcID = &idCopy
					}
				}
				if err := tx.Model(&models.ProcessDependency{}).Where("id = ?", pd.ID).Update("service_id", targetSvcID).Error; err != nil {
					return err
				}
			}
			if err := tx.Where("service_id = ?", src.ID).Delete(&models.DependencyDecision{}).Error; err != nil {
				return err
			}
			if err := tx.Delete(&models.ModuleService{}, src.ID).Error; err != nil {
				return err
			}
		}

		jobID, err := enqueueReattributeJobTx(tx, contract.ProductID, []string{src.ServiceName}, "SPLIT_MULTI_IMPL", contract.ID, op.UserID)
		if err != nil {
			return err
		}

		res.Contract = &contract
		res.Implementations = createdImpls
		res.AttributionJobID = jobID
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &res, nil
}

// UnclaimService 取消服务认领（执行 ModuleOwnerOrAdminGuard、不变量 I6 依赖拦截与 I7 回退/合并）
func UnclaimService(ctx context.Context, db *gorm.DB, op Operator, serviceID uint64) (*UnclaimResult, error) {
	if serviceID == 0 {
		return nil, ErrModuleServiceNotFound
	}
	var res UnclaimResult
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var svc models.ModuleService
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&svc, serviceID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrModuleServiceNotFound
			}
			return err
		}
		if !svc.IsClaimed() {
			return ErrUnclaimNotClaimed
		}
		if !canOperateModuleElement(tx, op, *svc.ModuleElementID) {
			return ErrClaimForbidden
		}

		// I6 依赖守卫：被 ModuleDependency.service_id 引用则返回 409 DEPENDENCY_REFERENCED
		var refDeps []models.ModuleDependency
		if err := tx.Where("service_id = ?", svc.ID).Order("id ASC").Find(&refDeps).Error; err != nil {
			return err
		}
		if len(refDeps) > 0 {
			snap, _ := LoadProductArchSnapshot(tx, svc.ProductID)
			refs := make([]ReferencingModuleDTO, 0, len(refDeps))
			for _, d := range refDeps {
				ref := ReferencingModuleDTO{
					ModuleID:    uint64(d.ConsumerElementID),
					ServiceID:   svc.ID,
					ServiceName: svc.ServiceName,
				}
				if snap != nil {
					if summary := snap.ModuleSummary(d.ConsumerElementID); summary != nil {
						ref.ModuleCode = summary.Code
						ref.ModuleName = summary.Name
					}
				}
				refs = append(refs, ref)
			}
			return &DependencyReferencedError{
				Code:               "DEPENDENCY_REFERENCED",
				Message:            fmt.Sprintf("服务 [%s] 正被 %d 个下游模块依赖引用，请先解除逻辑依赖", svc.ServiceName, len(refs)),
				ReferencingModules: refs,
			}
		}

		// I7：无放置的纯手工服务直接删除；否则合并到既有未认领身份或原地回退为 MIGRATED
		var plcCount int64
		if err := tx.Model(&models.ServicePlacement{}).Where("module_service_id = ?", svc.ID).Count(&plcCount).Error; err != nil {
			return err
		}
		if plcCount == 0 && svc.Source == models.ServiceSourceManual {
			if err := tx.Delete(&models.ModuleService{}, svc.ID).Error; err != nil {
				return err
			}
			res = UnclaimResult{Action: UnclaimActionDeleted, ServiceID: svc.ID}
			return nil
		}

		var existingUnclaimed models.ModuleService
		findErr := tx.Where("product_id = ? AND service_name = ? AND module_element_id IS NULL AND id <> ?", svc.ProductID, svc.ServiceName, svc.ID).First(&existingUnclaimed).Error
		if findErr == nil {
			if err := mergeServiceIntoUnclaimedTx(tx, &svc, &existingUnclaimed); err != nil {
				return err
			}
			if err := tx.Model(&models.ModuleService{}).Where("id = ?", existingUnclaimed.ID).Updates(map[string]interface{}{
				"auto_claimed": false,
				"claim_locked": true,
			}).Error; err != nil {
				return err
			}
			res = UnclaimResult{Action: UnclaimActionMerged, ServiceID: existingUnclaimed.ID}
			return nil
		} else if !errors.Is(findErr, gorm.ErrRecordNotFound) {
			return findErr
		}

		if err := tx.Model(&models.ModuleService{}).Where("id = ?", svc.ID).Updates(map[string]interface{}{
			"module_element_id":      nil,
			"contract_id":            nil,
			"impl_key":               "",
			"is_custom_service_name": false,
			"source":                 models.ServiceSourceMigrated,
			"claimed_at":             nil,
			"claimed_by":             0,
			"auto_claimed":           false,
			"claim_locked":           true,
		}).Error; err != nil {
			return err
		}
		res = UnclaimResult{Action: UnclaimActionUnclaimed, ServiceID: svc.ID}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &res, nil
}

// ClaimMultiInstance 管理员将同一 .pb 契约下的多个运行期实例原位认领并归并至同一 ServiceContract（保留各 service_id，ADR-34）
func ClaimMultiInstance(ctx context.Context, db *gorm.DB, op Operator, in ClaimMultiInstanceInput) (*ClaimMultiInstanceResult, error) {
	if !op.IsAdmin {
		return nil, ErrClaimForbidden
	}
	if len(in.Items) == 0 {
		return nil, ErrClaimEmptyItems
	}
	protoName := strings.TrimSpace(in.ProtoServiceName)
	if protoName == "" || !contractServiceNameRegex.MatchString(protoName) {
		return nil, ErrInvalidContractServiceName
	}

	seenSvc := make(map[uint64]struct{}, len(in.Items))
	seenMod := make(map[uint64]struct{}, len(in.Items))
	seenKey := make(map[string]struct{}, len(in.Items))
	itemSvcIDs := make([]uint64, 0, len(in.Items))
	cleanItems := make([]ClaimMultiInstanceItem, 0, len(in.Items))
	for _, it := range in.Items {
		key := strings.TrimSpace(it.ImplKey)
		if it.ServiceID == 0 || it.ModuleID == 0 {
			return nil, ErrSplitInvalidInput
		}
		if !implKeyRegex.MatchString(key) {
			return nil, ErrInvalidImplKey
		}
		if _, dup := seenSvc[it.ServiceID]; dup {
			return nil, ErrSplitInvalidInput
		}
		if _, dup := seenMod[it.ModuleID]; dup {
			return nil, ErrModuleAlreadyImplementsContract
		}
		if _, dup := seenKey[key]; dup {
			return nil, ErrDuplicateImplKey
		}
		seenSvc[it.ServiceID] = struct{}{}
		seenMod[it.ModuleID] = struct{}{}
		seenKey[key] = struct{}{}
		itemSvcIDs = append(itemSvcIDs, it.ServiceID)
		cleanItems = append(cleanItems, ClaimMultiInstanceItem{
			ServiceID: it.ServiceID,
			ModuleID:  it.ModuleID,
			ImplKey:   key,
		})
	}

	var result ClaimMultiInstanceResult
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// 先锁定相关服务记录（按 ID 升序防死锁），再加锁服务名锁
		sortedIDs := append([]uint64(nil), itemSvcIDs...)
		sort.Slice(sortedIDs, func(i, j int) bool { return sortedIDs[i] < sortedIDs[j] })

		svcMap := make(map[uint64]*models.ModuleService, len(sortedIDs))
		lockNames := make([]string, 0, len(sortedIDs)+1)
		lockNames = append(lockNames, protoName)
		for _, sid := range sortedIDs {
			var svc models.ModuleService
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&svc, sid).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrModuleServiceNotFound
				}
				return err
			}
			svcMap[sid] = &svc
			lockNames = append(lockNames, svc.ServiceName)
		}
		if err := lockServiceNamesSorted(tx, lockNames...); err != nil {
			return err
		}

		// 查找或新建多实现 ServiceContract
		svcPID := uint(0)
		for _, s := range svcMap {
			svcPID = s.ProductID
			break
		}
		var contract models.ServiceContract
		findErr := tx.Where("product_id = ? AND service_name = ?", svcPID, protoName).First(&contract).Error
		if errors.Is(findErr, gorm.ErrRecordNotFound) {
			if in.DefinerModuleID == 0 {
				return ErrSplitInvalidInput
			}
			defElem, defProf, dErr := ResolveAndValidateModuleElement(tx, svcPID, uint(in.DefinerModuleID))
			if dErr != nil {
				if errors.Is(dErr, ErrElementNotFound) || errors.Is(dErr, ErrElementTypeInvalid) {
					return ErrModuleNotFound
				}
				return dErr
			}
			if defProf == nil || defProf.ModuleKind != models.ModuleKindContractLib {
				return ErrDefinerNotContractLib
			}
			var exclCount int64
			if err := tx.Model(&models.ModuleService{}).
				Where("product_id = ? AND service_name = ? AND contract_id IS NULL AND module_element_id IS NOT NULL AND id NOT IN ?", svcPID, protoName, sortedIDs).
				Count(&exclCount).Error; err != nil {
				return err
			}
			if exclCount > 0 {
				return ErrServiceNameOccupiedByExclusive
			}
			contract = models.ServiceContract{
				ProductID:        svcPID,
				ServiceName:      protoName,
				DefinerElementID: defElem.ID,
				ProvideMode:      models.ContractProvideModeMultiImpl,
				CreatedBy:        op.UserID,
				UpdatedBy:        op.UserID,
			}
			if err := tx.Create(&contract).Error; err != nil {
				return err
			}
		} else if findErr != nil {
			return findErr
		} else if in.DefinerModuleID > 0 {
			_, defProf, dErr := ResolveAndValidateModuleElement(tx, svcPID, uint(in.DefinerModuleID))
			if dErr != nil {
				if errors.Is(dErr, ErrElementNotFound) || errors.Is(dErr, ErrElementTypeInvalid) {
					return ErrModuleNotFound
				}
				return dErr
			}
			if defProf == nil || defProf.ModuleKind != models.ModuleKindContractLib {
				return ErrDefinerNotContractLib
			}
			if uint64(contract.DefinerElementID) != in.DefinerModuleID {
				return ErrServiceNameOccupiedByContract
			}
		}

		// 按模块 ID 升序校验目标模块
		modIDs := make([]uint64, 0, len(cleanItems))
		for _, it := range cleanItems {
			modIDs = append(modIDs, it.ModuleID)
		}
		sort.Slice(modIDs, func(i, j int) bool { return modIDs[i] < modIDs[j] })
		type multiModInfo struct {
			elem     *models.PlatformArchElement
			boundAPs []uint64
		}
		modMap := make(map[uint64]*multiModInfo, len(modIDs))
		for _, mid := range modIDs {
			elem, prof, mErr := ResolveAndValidateModuleElement(tx, svcPID, uint(mid))
			if mErr != nil {
				if errors.Is(mErr, ErrElementNotFound) || errors.Is(mErr, ErrElementTypeInvalid) {
					return ErrModuleNotFound
				}
				return mErr
			}
			if prof != nil && prof.ModuleKind == models.ModuleKindContractLib {
				return ErrContractLibNoProvide
			}
			boundAPs, bErr := queryBoundProcessIDsTx(tx, elem.ID)
			if bErr != nil {
				return bErr
			}
			modMap[mid] = &multiModInfo{elem: elem, boundAPs: boundAPs}
		}

		now := time.Now().UTC()
		bound := make([]models.ModuleService, 0, len(cleanItems))
		svcNames := make([]string, 0, len(cleanItems))
		convertedDeps := 0

		for _, it := range cleanItems {
			svc := svcMap[it.ServiceID]
			mi := modMap[it.ModuleID]

			if svc.ContractID != nil {
				return ErrClaimAlreadyClaimed
			}
			if svc.ModuleElementID != nil && *svc.ModuleElementID != mi.elem.ID {
				return ErrClaimAlreadyClaimed
			}

			apIDs, err := queryAuthorityActiveArchProcessIDs(tx, svc.ID)
			if err != nil {
				return err
			}
			var firstExpected *uint64
			if len(mi.boundAPs) > 0 {
				v := mi.boundAPs[0]
				firstExpected = &v
			}
			if len(apIDs) > 1 {
				return &ClaimPlacementMismatchError{
					Code:                  "CLAIM_PLACEMENT_MISMATCH",
					Message:               fmt.Sprintf("服务 [%s] 在权威环境存在 %d 个活跃物理进程，不满足单实例归并条件", svc.ServiceName, len(apIDs)),
					ServiceID:             svc.ID,
					ServiceName:           svc.ServiceName,
					ExpectedArchProcessID: firstExpected,
					ActualArchProcessIDs:  apIDs,
				}
			}
			if len(apIDs) == 1 {
				procP := apIDs[0]
				if len(mi.boundAPs) > 0 && !containsUint64(mi.boundAPs, procP) {
					return &ClaimPlacementMismatchError{
						Code:                  "CLAIM_PLACEMENT_MISMATCH",
						Message:               fmt.Sprintf("服务 [%s] 位于进程 #%d，与目标模块 [%s] 绑定的进程 #%d 不一致", svc.ServiceName, procP, mi.elem.DisplayName(), *firstExpected),
						ServiceID:             svc.ID,
						ServiceName:           svc.ServiceName,
						ExpectedArchProcessID: firstExpected,
						ActualArchProcessIDs:  apIDs,
					}
				}
				if len(mi.boundAPs) == 0 {
					if err := ensureAutoBindingTx(tx, svcPID, mi.elem.ID, procP, op.UserID); err != nil {
						return err
					}
					mi.boundAPs = append(mi.boundAPs, procP)
				}
			}

			var dupKeyCount int64
			if err := tx.Model(&models.ModuleService{}).
				Where("contract_id = ? AND impl_key = ? AND id <> ?", contract.ID, it.ImplKey, svc.ID).
				Count(&dupKeyCount).Error; err != nil {
				return err
			}
			if dupKeyCount > 0 {
				return ErrDuplicateImplKey
			}

			var dupModCount int64
			if err := tx.Model(&models.ModuleService{}).
				Where("contract_id = ? AND module_element_id = ? AND id <> ?", contract.ID, mi.elem.ID, svc.ID).
				Count(&dupModCount).Error; err != nil {
				return err
			}
			if dupModCount > 0 {
				return ErrModuleAlreadyImplementsContract
			}

			isCustom := strings.TrimSpace(svc.ServiceName) != protoName
			if !isCustom {
				if err := AssertContractImplProcessDisjoint(tx, uint64(mi.elem.ID), &contract.ID, nil); err != nil {
					return err
				}
			}

			updates := map[string]interface{}{
				"module_element_id":      mi.elem.ID,
				"contract_id":            contract.ID,
				"impl_key":               it.ImplKey,
				"is_custom_service_name": isCustom,
				"proto_service_name":     protoName,
			}
			if svc.ClaimedAt == nil {
				updates["claimed_at"] = &now
				updates["claimed_by"] = op.UserID
			}
			if err := tx.Model(&models.ModuleService{}).Where("id = ?", svc.ID).Updates(updates).Error; err != nil {
				return err
			}

			if err := ValidateContractRealizationGuard(tx, contract.ID, mi.elem.ID); err != nil {
				return err
			}

			if in.ConvertDependentsToDispatch {
				var directDeps []models.ModuleDependency
				if err := tx.Where("service_id = ?", svc.ID).Order("id ASC").Find(&directDeps).Error; err != nil {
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

			svc.ModuleElementID = models.UintPtr(mi.elem.ID)
			svc.ContractID = &contract.ID
			svc.ImplKey = it.ImplKey
			svc.IsCustomServiceName = isCustom
			svc.ProtoServiceName = protoName
			svc.ContractServiceName = contract.ServiceName
			bound = append(bound, *svc)
			svcNames = append(svcNames, svc.ServiceName)
		}

		if err := ValidateAllTopologyLayerAndCycleConstraintsForProduct(tx, contract.ProductID); err != nil {
			return err
		}

		jobID, err := enqueueReattributeJobTx(tx, contract.ProductID, svcNames, "MULTI_INSTANCE_CLAIM", contract.ID, op.UserID)
		if err != nil {
			return err
		}

		result = ClaimMultiInstanceResult{
			Contract:                  &contract,
			BoundServices:             bound,
			ConvertedDispatchDepCount: convertedDeps,
			AttributionJobID:          jobID,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &result, nil
}

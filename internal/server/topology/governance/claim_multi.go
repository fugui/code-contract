package governance

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"code-contract/internal/server/topology/archsnap"
	"code-contract/models"

	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// SplitMultiImpl 管理员将多宿主未认领服务拆分为 ServiceContract + 多个 MULTI_IMPL 实现行并迁移放置
func SplitMultiImpl(ctx context.Context, db *gorm.DB, op archsnap.Operator, in SplitMultiImplInput) (*SplitMultiImplResult, error) {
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
		if impl.ArchProcessID == 0 || impl.ModuleID == 0 || !archsnap.ImplKeyRegex.MatchString(impl.ImplKey) {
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
				return archsnap.ErrModuleServiceNotFound
			}
			return err
		}
		if src.IsClaimed() || src.ContractID != nil {
			return ErrClaimAlreadyClaimed
		}

		_, defProf, vErr := archsnap.ResolveAndValidateModuleElement(tx, src.ProductID, uint(in.DefinerModuleID))
		if vErr != nil {
			if errors.Is(vErr, archsnap.ErrElementNotFound) || errors.Is(vErr, archsnap.ErrElementTypeInvalid) {
				return archsnap.ErrModuleNotFound
			}
			return vErr
		}
		if defProf == nil || defProf.ModuleKind != models.ModuleKindContractLib {
			return archsnap.ErrDefinerNotContractLib
		}

		if err := archsnap.LockServiceNamesSorted(tx, src.ServiceName); err != nil {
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
			elem, prof, mErr := archsnap.ResolveAndValidateModuleElement(tx, src.ProductID, uint(impl.ModuleID))
			if mErr != nil {
				if errors.Is(mErr, archsnap.ErrElementNotFound) || errors.Is(mErr, archsnap.ErrElementTypeInvalid) {
					return archsnap.ErrModuleNotFound
				}
				return mErr
			}
			if prof != nil && prof.ModuleKind == models.ModuleKindContractLib {
				return archsnap.ErrContractLibNoProvide
			}
			boundAPs, bErr := queryBoundProcessIDsTx(tx, elem.ID)
			if bErr != nil {
				return bErr
			}
			if len(boundAPs) > 0 && !archsnap.ContainsUint64(boundAPs, impl.ArchProcessID) {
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
			return archsnap.ErrServiceNameOccupiedByContract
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
			if err := archsnap.AssertContractImplProcessDisjoint(tx, uint64(mi.elem.ID), &contract.ID, &apCopy); err != nil {
				return err
			}
			if err := archsnap.ValidateContractRealizationGuard(tx, contract.ID, mi.elem.ID); err != nil {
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

// ClaimMultiInstance 管理员将同一 .pb 契约下的多个运行期实例原位认领并归并至同一 ServiceContract（保留各 service_id，ADR-34）
func ClaimMultiInstance(ctx context.Context, db *gorm.DB, op archsnap.Operator, in ClaimMultiInstanceInput) (*ClaimMultiInstanceResult, error) {
	if !op.IsAdmin {
		return nil, ErrClaimForbidden
	}
	if len(in.Items) == 0 {
		return nil, ErrClaimEmptyItems
	}
	protoName := strings.TrimSpace(in.ProtoServiceName)
	if protoName == "" || !archsnap.ContractServiceNameRegex.MatchString(protoName) {
		return nil, archsnap.ErrInvalidContractServiceName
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
		if !archsnap.ImplKeyRegex.MatchString(key) {
			return nil, archsnap.ErrInvalidImplKey
		}
		if _, dup := seenSvc[it.ServiceID]; dup {
			return nil, ErrSplitInvalidInput
		}
		if _, dup := seenMod[it.ModuleID]; dup {
			return nil, archsnap.ErrModuleAlreadyImplementsContract
		}
		if _, dup := seenKey[key]; dup {
			return nil, archsnap.ErrDuplicateImplKey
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
					return archsnap.ErrModuleServiceNotFound
				}
				return err
			}
			svcMap[sid] = &svc
			lockNames = append(lockNames, svc.ServiceName)
		}
		if err := archsnap.LockServiceNamesSorted(tx, lockNames...); err != nil {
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
			defElem, defProf, dErr := archsnap.ResolveAndValidateModuleElement(tx, svcPID, uint(in.DefinerModuleID))
			if dErr != nil {
				if errors.Is(dErr, archsnap.ErrElementNotFound) || errors.Is(dErr, archsnap.ErrElementTypeInvalid) {
					return archsnap.ErrModuleNotFound
				}
				return dErr
			}
			if defProf == nil || defProf.ModuleKind != models.ModuleKindContractLib {
				return archsnap.ErrDefinerNotContractLib
			}
			var exclCount int64
			if err := tx.Model(&models.ModuleService{}).
				Where("product_id = ? AND service_name = ? AND contract_id IS NULL AND module_element_id IS NOT NULL AND id NOT IN ?", svcPID, protoName, sortedIDs).
				Count(&exclCount).Error; err != nil {
				return err
			}
			if exclCount > 0 {
				return archsnap.ErrServiceNameOccupiedByExclusive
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
			_, defProf, dErr := archsnap.ResolveAndValidateModuleElement(tx, svcPID, uint(in.DefinerModuleID))
			if dErr != nil {
				if errors.Is(dErr, archsnap.ErrElementNotFound) || errors.Is(dErr, archsnap.ErrElementTypeInvalid) {
					return archsnap.ErrModuleNotFound
				}
				return dErr
			}
			if defProf == nil || defProf.ModuleKind != models.ModuleKindContractLib {
				return archsnap.ErrDefinerNotContractLib
			}
			if uint64(contract.DefinerElementID) != in.DefinerModuleID {
				return archsnap.ErrServiceNameOccupiedByContract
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
			elem, prof, mErr := archsnap.ResolveAndValidateModuleElement(tx, svcPID, uint(mid))
			if mErr != nil {
				if errors.Is(mErr, archsnap.ErrElementNotFound) || errors.Is(mErr, archsnap.ErrElementTypeInvalid) {
					return archsnap.ErrModuleNotFound
				}
				return mErr
			}
			if prof != nil && prof.ModuleKind == models.ModuleKindContractLib {
				return archsnap.ErrContractLibNoProvide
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
				if len(mi.boundAPs) > 0 && !archsnap.ContainsUint64(mi.boundAPs, procP) {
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
				return archsnap.ErrDuplicateImplKey
			}

			var dupModCount int64
			if err := tx.Model(&models.ModuleService{}).
				Where("contract_id = ? AND module_element_id = ? AND id <> ?", contract.ID, mi.elem.ID, svc.ID).
				Count(&dupModCount).Error; err != nil {
				return err
			}
			if dupModCount > 0 {
				return archsnap.ErrModuleAlreadyImplementsContract
			}

			isCustom := strings.TrimSpace(svc.ServiceName) != protoName
			if !isCustom {
				if err := archsnap.AssertContractImplProcessDisjoint(tx, uint64(mi.elem.ID), &contract.ID, nil); err != nil {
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

			if err := archsnap.ValidateContractRealizationGuard(tx, contract.ID, mi.elem.ID); err != nil {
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

		if err := archsnap.ValidateAllTopologyLayerAndCycleConstraintsForProduct(tx, contract.ProductID); err != nil {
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

package governance

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"

	"code-contract/internal/server/topology/archsnap"
	"code-contract/internal/server/topology/graph"
	"code-contract/models"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

// ReferencingModuleDTO 依赖引用阻断时的消费方模块摘要
type ReferencingModuleDTO struct {
	ModuleID    uint64 `json:"module_id"`
	ModuleCode  string `json:"module_code"`
	ModuleName  string `json:"module_name"`
	ServiceID   uint64 `json:"service_id"`
	ServiceName string `json:"service_name"`
}

// DependencyReferencedError 不变量 I6 依赖守卫阻断错误（对应 HTTP 409 DEPENDENCY_REFERENCED）
type DependencyReferencedError struct {
	Code               string                 `json:"code"`
	Message            string                 `json:"error"`
	ReferencingModules []ReferencingModuleDTO `json:"referencing_modules"`
}

func (e *DependencyReferencedError) Error() string {
	return e.Message
}

// CleanupModuleResult 记录清理模块在 code-contract 侧契约关联的原子结果
type CleanupModuleResult struct {
	ModuleElementID  uint `json:"module_element_id"`
	DeletedServices  int  `json:"deleted_services"`
	RevertedServices int  `json:"reverted_services"`
	MergedServices   int  `json:"merged_services"`
	DeletedBindings  int  `json:"deleted_bindings"`
}

// CleanupModuleContractRefsTx 在单事务内清理某逻辑模块在 code-contract 中的契约引用（服务回退未认领/合并、删除无放置手工服务与 N:M 进程绑定），
// 供 DETACHED 孤儿清理或迁移场景使用（严禁修改共享表 architecture_elements）。
func CleanupModuleContractRefsTx(tx *gorm.DB, productID uint, moduleElementID uint) (*CleanupModuleResult, error) {
	archSnap, err := archsnap.LoadProductArchSnapshot(tx, productID)
	if err != nil {
		return nil, err
	}
	modName := fmt.Sprintf("MOD_%d", moduleElementID)
	if sum := archSnap.ModuleSummary(moduleElementID); sum != nil {
		modName = sum.Name
	}

	var contractCount int64
	if err := tx.Model(&models.ServiceContract{}).Where("definer_element_id = ?", moduleElementID).Count(&contractCount).Error; err != nil {
		return nil, err
	}
	if contractCount > 0 {
		return nil, archsnap.ErrContractLibHasContractsCannotDelete
	}

	var consumerDepCount int64
	if err := tx.Model(&models.ModuleDependency{}).Where("consumer_element_id = ?", moduleElementID).Count(&consumerDepCount).Error; err != nil {
		return nil, err
	}
	if consumerDepCount > 0 {
		return nil, graph.ErrModuleNotEmpty
	}

	var svcs []models.ModuleService
	if err := tx.Where("module_element_id = ?", moduleElementID).Order("id ASC").Find(&svcs).Error; err != nil {
		return nil, err
	}

	if len(svcs) > 0 {
		svcIDs := make([]uint64, 0, len(svcs))
		svcNameByID := make(map[uint64]string, len(svcs))
		for _, s := range svcs {
			svcIDs = append(svcIDs, s.ID)
			svcNameByID[s.ID] = s.ServiceName
		}

		var refDeps []models.ModuleDependency
		if err := tx.Where("service_id IN ?", svcIDs).Order("id ASC").Find(&refDeps).Error; err != nil {
			return nil, err
		}
		if len(refDeps) > 0 {
			refs := make([]ReferencingModuleDTO, 0, len(refDeps))
			for _, d := range refDeps {
				ref := ReferencingModuleDTO{
					ModuleID: uint64(d.ConsumerElementID),
				}
				if d.ServiceID != nil {
					ref.ServiceID = *d.ServiceID
					ref.ServiceName = svcNameByID[*d.ServiceID]
				}
				if cSum := archSnap.ModuleSummary(d.ConsumerElementID); cSum != nil {
					ref.ModuleCode = cSum.Code
					ref.ModuleName = cSum.Name
				}
				refs = append(refs, ref)
			}
			return nil, &DependencyReferencedError{
				Code:               "DEPENDENCY_REFERENCED",
				Message:            fmt.Sprintf("模块 [%s] 下存在被 %d 项下游逻辑依赖引用的服务，请先解除相关依赖", modName, len(refs)),
				ReferencingModules: refs,
			}
		}
	}

	res := &CleanupModuleResult{ModuleElementID: moduleElementID}

	for _, svc := range svcs {
		var plcCount int64
		if err := tx.Model(&models.ServicePlacement{}).Where("module_service_id = ?", svc.ID).Count(&plcCount).Error; err != nil {
			return nil, err
		}

		if plcCount == 0 && svc.Source == models.ServiceSourceManual {
			if err := tx.Delete(&models.ModuleService{}, svc.ID).Error; err != nil {
				return nil, err
			}
			res.DeletedServices++
			continue
		}

		var existingUnclaimed models.ModuleService
		findErr := tx.Where("product_id = ? AND service_name = ? AND module_element_id IS NULL", svc.ProductID, svc.ServiceName).First(&existingUnclaimed).Error
		if findErr == nil {
			if err := mergeServiceIntoUnclaimedTx(tx, &svc, &existingUnclaimed); err != nil {
				return nil, err
			}
			res.MergedServices++
			continue
		} else if !errors.Is(findErr, gorm.ErrRecordNotFound) {
			return nil, findErr
		}

		if err := tx.Model(&models.ModuleService{}).Where("id = ?", svc.ID).Updates(map[string]interface{}{
			"module_element_id":      nil,
			"contract_id":            nil,
			"impl_key":               "",
			"is_custom_service_name": false,
			"source":                 models.ServiceSourceMigrated,
			"claimed_at":             nil,
			"claimed_by":             0,
		}).Error; err != nil {
			return nil, err
		}
		res.RevertedServices++
	}

	if err := tx.Model(&models.ModuleDependency{}).Where("provider_element_id = ?", moduleElementID).Update("provider_element_id", nil).Error; err != nil {
		return nil, err
	}

	bindRes := tx.Where("module_element_id = ?", moduleElementID).Delete(&models.ModuleProcessBinding{})
	if bindRes.Error != nil {
		return nil, bindRes.Error
	}
	res.DeletedBindings = int(bindRes.RowsAffected)

	return res, nil
}

func mergeServiceIntoUnclaimedTx(tx *gorm.DB, sourceSvc, targetUnclaimed *models.ModuleService) error {
	var srcPlacements []models.ServicePlacement
	if err := tx.Where("module_service_id = ?", sourceSvc.ID).Order("id ASC").Find(&srcPlacements).Error; err != nil {
		return err
	}

	for _, sp := range srcPlacements {
		var dstSP models.ServicePlacement
		err := tx.Where("module_service_id = ? AND process_id = ?", targetUnclaimed.ID, sp.ProcessID).First(&dstSP).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			if err := tx.Model(&models.ServicePlacement{}).Where("id = ?", sp.ID).
				Update("module_service_id", targetUnclaimed.ID).Error; err != nil {
				return err
			}
			continue
		} else if err != nil {
			return err
		}

		if sp.LastSeenAt.After(dstSP.LastSeenAt) {
			if err := tx.Model(&models.ServicePlacement{}).Where("id = ?", dstSP.ID).Updates(map[string]interface{}{
				"raw_service_name":   sp.RawServiceName,
				"endpoints":          sp.Endpoints,
				"observed_transport": sp.ObservedTransport,
				"instance_count":     sp.InstanceCount,
				"status":             sp.Status,
				"miss_count":         sp.MissCount,
				"last_seen_at":       sp.LastSeenAt,
				"last_snapshot_id":   sp.LastSnapshotID,
			}).Error; err != nil {
				return err
			}
		}
		if err := tx.Delete(&models.ServicePlacement{}, sp.ID).Error; err != nil {
			return err
		}
	}

	mergedPaths := mergeJSONStringLists(targetUnclaimed.DiffIgnorePaths, sourceSvc.DiffIgnorePaths)
	mergedJSON, _ := json.Marshal(mergedPaths)
	if err := tx.Model(&models.ModuleService{}).Where("id = ?", targetUnclaimed.ID).
		Update("diff_ignore_paths", datatypes.JSON(mergedJSON)).Error; err != nil {
		return err
	}

	if err := tx.Model(&models.ProcessDependency{}).Where("service_id = ?", sourceSvc.ID).
		Update("service_id", targetUnclaimed.ID).Error; err != nil {
		return err
	}
	if err := tx.Where("service_id = ?", sourceSvc.ID).Delete(&models.DependencyDecision{}).Error; err != nil {
		return err
	}

	return tx.Delete(&models.ModuleService{}, sourceSvc.ID).Error
}

func mergeJSONStringLists(rawA, rawB datatypes.JSON) []string {
	seen := make(map[string]struct{})
	out := make([]string, 0)
	for _, raw := range []datatypes.JSON{rawA, rawB} {
		if len(raw) == 0 {
			continue
		}
		var list []string
		if err := json.Unmarshal(raw, &list); err != nil {
			continue
		}
		for _, item := range list {
			if item == "" {
				continue
			}
			if _, ok := seen[item]; !ok {
				seen[item] = struct{}{}
				out = append(out, item)
			}
		}
	}
	sort.Strings(out)
	return out
}

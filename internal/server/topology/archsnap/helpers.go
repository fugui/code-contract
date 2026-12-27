package archsnap

import (
	"errors"
	"net"
	"regexp"
	"strings"

	"code-contract/models"
	"code-contract/pkg/agentproto"

	"gorm.io/gorm"
)

var (
	// ErrModuleNotFound 功能模块不存在
	ErrModuleNotFound = errors.New("功能模块不存在")
	// ErrInvalidProtoServiceNameFormat 可选 .pb 服务别名格式非法
	ErrInvalidProtoServiceNameFormat = errors.New("可选 .pb 服务别名必须符合 {package}.{serviceName} 规范且长度为 1..128 位")
	// ErrContractImplProcessConflict A-09 多实现契约共享名进程互斥冲突
	ErrContractImplProcessConflict = errors.New("同一进程内不支持挂载同一服务契约的多个实现模块，请合入单一模块或拆分标准架构进程")
)

var protoServiceNameRegex = regexp.MustCompile(`^[A-Za-z0-9._]{1,128}$`)

// ValidateProtoServiceName 验证可选的 .pb 服务全名格式（允许空串）。
func ValidateProtoServiceName(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if !protoServiceNameRegex.MatchString(trimmed) {
		return "", ErrInvalidProtoServiceNameFormat
	}
	return trimmed, nil
}

// StripCSGPIDSuffix normalizes runtime CSG names such as Svc-0-12345 to Svc-0.
func StripCSGPIDSuffix(name string) string {
	return agentproto.StripRuntimePIDSuffix(name)
}

// ResolveOptionalProductID 解析可变参数中的可选 product_id。
func ResolveOptionalProductID(productID ...uint) uint {
	if len(productID) > 0 {
		return productID[0]
	}
	return 0
}

// ContainsUint64 判断切片是否包含指定 uint64。
func ContainsUint64(slice []uint64, target uint64) bool {
	for _, v := range slice {
		if v == target {
			return true
		}
	}
	return false
}

// FirstNonEmptyString 返回首个非空（去首尾空白后）字符串。
func FirstNonEmptyString(values ...string) string {
	for _, v := range values {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

// ExtractHostFromEndpoint 从 URL 或 host:port 端点字符串中提取主机名。
func ExtractHostFromEndpoint(ep string) string {
	s := strings.TrimSpace(ep)
	if idx := strings.Index(s, "://"); idx >= 0 {
		s = s[idx+3:]
	}
	if idx := strings.Index(s, "/"); idx >= 0 {
		s = s[:idx]
	}
	if host, _, err := net.SplitHostPort(s); err == nil {
		return host
	}
	return s
}

// LockServiceNamesSorted 按字典序加事务级咨询锁，避免多服务名并发修改死锁。
func LockServiceNamesSorted(tx *gorm.DB, names ...string) error {
	seen := make(map[string]struct{}, len(names))
	sorted := make([]string, 0, len(names))
	for _, n := range names {
		trimmed := strings.TrimSpace(n)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; !ok {
			seen[trimmed] = struct{}{}
			sorted = append(sorted, trimmed)
		}
	}
	for i := 1; i < len(sorted); i++ {
		for j := i; j > 0 && sorted[j] < sorted[j-1]; j-- {
			sorted[j], sorted[j-1] = sorted[j-1], sorted[j]
		}
	}
	for _, n := range sorted {
		if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtext(?))", n).Error; err != nil {
			return err
		}
	}
	return nil
}

// AssertContractImplProcessDisjoint 校验 A-09：同一物理进程内禁止承载同一多实现契约的多个共享名实现模块。
func AssertContractImplProcessDisjoint(db *gorm.DB, moduleID uint64, contractID *uint64, targetArchProcID *uint64) error {
	var procIDs []uint64
	if targetArchProcID != nil && *targetArchProcID > 0 {
		procIDs = []uint64{*targetArchProcID}
	} else {
		var boundIDs []uint64
		if err := db.Model(&models.ModuleProcessBinding{}).
			Where("module_element_id = ?", uint(moduleID)).
			Pluck("arch_process_id", &boundIDs).Error; err != nil {
			return err
		}
		var activeIDs []uint64
		if err := db.Table("contract_service_placements sp").
			Joins("JOIN contract_module_services ms ON ms.id = sp.module_service_id").
			Joins("JOIN contract_agents a ON a.id = sp.agent_id").
			Joins("JOIN contract_arch_processes ap ON ap.id = sp.arch_process_id").
			Where("ms.module_element_id = ? AND sp.status = ? AND a.scope = ? AND ap.lifecycle = ?",
				uint(moduleID), models.PlacementStatusActive, models.ScopeShared, models.ArchProcLifecycleConfirmed).
			Distinct("sp.arch_process_id").
			Pluck("sp.arch_process_id", &activeIDs).Error; err != nil {
			return err
		}
		seen := make(map[uint64]bool, len(boundIDs)+len(activeIDs))
		for _, id := range append(boundIDs, activeIDs...) {
			if id > 0 && !seen[id] {
				seen[id] = true
				procIDs = append(procIDs, id)
			}
		}
		if len(procIDs) == 0 {
			return nil
		}
	}

	var contractIDs []uint64
	if contractID != nil && *contractID > 0 {
		contractIDs = []uint64{*contractID}
	} else {
		if err := db.Model(&models.ModuleService{}).
			Where("module_element_id = ? AND contract_id IS NOT NULL AND is_custom_service_name = false", uint(moduleID)).
			Pluck("contract_id", &contractIDs).Error; err != nil {
			return err
		}
	}

	if len(contractIDs) == 0 {
		return nil
	}

	var bindConflict int64
	if err := db.Table("contract_module_services ms").
		Joins("JOIN contract_module_process_bindings mpb ON mpb.module_element_id = ms.module_element_id").
		Where("ms.contract_id IN ? AND ms.module_element_id != ? AND ms.is_custom_service_name = false AND mpb.arch_process_id IN ?", contractIDs, uint(moduleID), procIDs).
		Count(&bindConflict).Error; err != nil {
		return err
	}
	if bindConflict > 0 {
		return ErrContractImplProcessConflict
	}

	var placementConflict int64
	if err := db.Table("contract_module_services ms").
		Joins("JOIN contract_service_placements sp ON sp.module_service_id = ms.id").
		Joins("JOIN contract_agents a ON a.id = sp.agent_id").
		Joins("JOIN contract_arch_processes ap ON ap.id = sp.arch_process_id").
		Where("ms.contract_id IN ? AND ms.module_element_id != ? AND ms.is_custom_service_name = false AND sp.status = ? AND a.scope = ? AND ap.lifecycle = ? AND sp.arch_process_id IN ?",
			contractIDs, uint(moduleID), models.PlacementStatusActive, models.ScopeShared, models.ArchProcLifecycleConfirmed, procIDs).
		Count(&placementConflict).Error; err != nil {
		return err
	}
	if placementConflict > 0 {
		return ErrContractImplProcessConflict
	}
	return nil
}

// IsArchProcessVisibleToUser 按 ADR-24 §5.4 规则 V2 校验 PROVISIONAL 标准进程可见性。
func IsArchProcessVisibleToUser(ap models.ArchProcess, agentByID map[uint64]*models.Agent, userID uint, isAdmin bool) bool {
	if ap.Lifecycle != models.ArchProcLifecycleProvisional {
		return true
	}
	if isAdmin {
		return true
	}
	if ap.OriginAgentID == nil || *ap.OriginAgentID == 0 {
		return false
	}
	ag, ok := agentByID[*ap.OriginAgentID]
	if !ok || ag == nil {
		return false
	}
	if ag.Scope == models.ScopeShared {
		return true
	}
	return ag.OwnerID != nil && *ag.OwnerID == userID
}

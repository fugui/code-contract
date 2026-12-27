package catalog

import (
	"fmt"
	"sort"
	"strings"

	"code-contract/internal/server/topology/archsnap"
	"code-contract/models"
	"gorm.io/gorm"
)

// ============================================================================
// Part 1: 原 claimable_service.go 合并接口与 DTO
// ============================================================================

// ClaimedModuleDTO 认领模块信息 DTO
type ClaimedModuleDTO struct {
	ID   string `json:"id"`
	Code string `json:"code"`
	Name string `json:"name"`
}

// ClaimableProtoServiceDTO 可认领 Proto 服务 DTO
type ClaimableProtoServiceDTO struct {
	ServiceName              string            `json:"service_name"`
	ProtoPackage             string            `json:"proto_package"`
	ProtoService             string            `json:"proto_service"`
	SchemaID                 uint64            `json:"schema_id"`
	SchemaName               string            `json:"schema_name"`
	OperationCount           int               `json:"operation_count"`
	Operations               []string          `json:"operations"`
	IsClaimed                bool              `json:"is_claimed"`
	ClaimedByModule          *ClaimedModuleDTO `json:"claimed_by_module"`
	IsMultiImpl              bool              `json:"is_multi_impl"`
	ContractID               *uint64           `json:"contract_id,omitempty"`
	ImplKeyLabel             string            `json:"impl_key_label,omitempty"`
	DesignOwnerElementID     *uint             `json:"design_owner_element_id,omitempty"`
	DesignOwnerModuleCode    string            `json:"design_owner_module_code,omitempty"`
	DesignOwnerModuleName    string            `json:"design_owner_module_name,omitempty"`
	DesignOwnerSubsystemID   *uint             `json:"design_owner_subsystem_id,omitempty"`
	DesignOwnerSubsystemName string            `json:"design_owner_subsystem_name,omitempty"`
	OwnerMatchStatus         string            `json:"owner_match_status,omitempty"`
	OwnerGapReason           string            `json:"owner_gap_reason,omitempty"`
}

// ListClaimableProtoServices 从已激活的 ProtoOperation 中聚合服务并关联已认领的 FM 信息
func ListClaimableProtoServices(db *gorm.DB, productID ...uint) ([]ClaimableProtoServiceDTO, error) {
	pid := archsnap.ResolveOptionalProductID(productID...)
	var ops []models.ProtoOperation
	q := db.Where("is_active = true AND EXISTS (SELECT 1 FROM contract_proto_schemas ps WHERE ps.id = contract_proto_operations.schema_id AND ps.product_id = ?)", pid)
	if err := q.Order("service_name ASC, operation ASC").Find(&ops).Error; err != nil {
		return nil, err
	}
	if len(ops) == 0 {
		return []ClaimableProtoServiceDTO{}, nil
	}

	schemaIDs := make([]uint64, 0)
	schemaIDMap := make(map[uint64]bool)
	for _, op := range ops {
		if !schemaIDMap[op.SchemaID] {
			schemaIDMap[op.SchemaID] = true
			schemaIDs = append(schemaIDs, op.SchemaID)
		}
	}

	schemaNameMap := make(map[uint64]string)
	schemaRepoMap := make(map[uint64]uint64)
	gitRepoIDSet := make(map[uint64]bool)
	if len(schemaIDs) > 0 {
		var schemas []models.ProtoSchema
		if err := db.Where("id IN ? AND product_id = ?", schemaIDs, pid).Find(&schemas).Error; err != nil {
			return nil, err
		}
		for _, s := range schemas {
			name := s.Name
			if name == "" {
				name = s.FileName
			}
			schemaNameMap[s.ID] = name
			if s.GitRepoID != nil && *s.GitRepoID > 0 {
				schemaRepoMap[s.ID] = *s.GitRepoID
				gitRepoIDSet[*s.GitRepoID] = true
			}
		}
	}

	snap, _ := archsnap.LoadProductArchSnapshot(db, pid)
	var pfLookup map[string]models.ProtoFile
	if len(gitRepoIDSet) > 0 {
		repoIDs := make([]uint64, 0, len(gitRepoIDSet))
		for rid := range gitRepoIDSet {
			repoIDs = append(repoIDs, rid)
		}
		var pfiles []models.ProtoFile
		if err := db.Where("git_repo_id IN ? AND is_deleted = false AND is_external_copy = false", repoIDs).Find(&pfiles).Error; err == nil {
			pfLookup = models.BuildProtoFileLookupMap(pfiles)
		}
	}

	var modSvcs []models.ModuleService
	if err := db.Where("product_id = ?", pid).Find(&modSvcs).Error; err != nil {
		return nil, err
	}

	claimedMap := make(map[string]*models.ArchElementSummary)
	for _, ms := range modSvcs {
		if !ms.IsClaimed() || ms.ModuleElementID == nil || snap == nil {
			continue
		}
		summary := snap.ModuleSummary(*ms.ModuleElementID)
		if summary == nil {
			continue
		}
		if _, exists := claimedMap[ms.ServiceName]; !exists {
			claimedMap[ms.ServiceName] = summary
		}
		if protoSvc := strings.TrimSpace(ms.ProtoServiceName); protoSvc != "" {
			if _, exists := claimedMap[protoSvc]; !exists {
				claimedMap[protoSvc] = summary
			}
		}
	}

	var contracts []models.ServiceContract
	_ = db.Where("product_id = ?", pid).Find(&contracts).Error
	contractMap := make(map[string]*models.ServiceContract)
	for i := range contracts {
		contractMap[contracts[i].ServiceName] = &contracts[i]
	}

	type serviceAgg struct {
		dto       ClaimableProtoServiceDTO
		opSet     map[string]bool
		protoFile string
	}
	aggMap := make(map[string]*serviceAgg)
	var orderList []string

	for _, op := range ops {
		svcName := op.ServiceName
		agg, exists := aggMap[svcName]
		if !exists {
			schName := schemaNameMap[op.SchemaID]
			agg = &serviceAgg{
				dto: ClaimableProtoServiceDTO{
					ServiceName:  svcName,
					ProtoPackage: op.ProtoPackage,
					ProtoService: op.ProtoService,
					SchemaID:     op.SchemaID,
					SchemaName:   schName,
					Operations:   make([]string, 0),
				},
				opSet:     make(map[string]bool),
				protoFile: op.ProtoFile,
			}
			if pf, ok := LookupProtoFileForOp(pfLookup, schemaRepoMap[op.SchemaID], op.ProtoFile); ok {
				applyDesignOwnershipToClaimable(&agg.dto, pf, snap)
			}
			aggMap[svcName] = agg
			orderList = append(orderList, svcName)
		}

		if !agg.opSet[op.Operation] {
			agg.opSet[op.Operation] = true
			agg.dto.Operations = append(agg.dto.Operations, op.Operation)
		}
	}

	sort.Strings(orderList)

	items := make([]ClaimableProtoServiceDTO, 0, len(orderList))
	for _, svcName := range orderList {
		agg := aggMap[svcName]
		agg.dto.OperationCount = len(agg.dto.Operations)
		if mod, ok := claimedMap[svcName]; ok && mod != nil {
			agg.dto.IsClaimed = true
			agg.dto.ClaimedByModule = &ClaimedModuleDTO{
				ID:   fmt.Sprintf("%d", mod.ID),
				Code: mod.Code,
				Name: mod.Name,
			}
		} else {
			agg.dto.IsClaimed = false
			agg.dto.ClaimedByModule = nil
		}

		if c, ok := contractMap[svcName]; ok && c != nil {
			agg.dto.IsMultiImpl = true
			agg.dto.ContractID = &c.ID
			agg.dto.ImplKeyLabel = c.ImplKeyLabel
		} else {
			agg.dto.IsMultiImpl = false
			agg.dto.ContractID = nil
			agg.dto.ImplKeyLabel = ""
		}

		items = append(items, agg.dto)
	}

	return items, nil
}

// ============================================================================
// Part 2: 原 csg_reconcile.go 合并接口与三态对账引擎
// ============================================================================

type designServiceOwnerInfo struct {
	ModuleID      *uint
	ModuleCode    string
	ModuleName    string
	SubsystemID   *uint
	SubsystemName string
	Status        string
	GapReason     string
}

func LookupProtoFileForOp(pfLookup map[string]models.ProtoFile, gitRepoID uint64, protoFile string) (models.ProtoFile, bool) {
	if len(pfLookup) == 0 || gitRepoID == 0 {
		return models.ProtoFile{}, false
	}
	cleaned := models.CleanProtoRelPath(protoFile)
	if cleaned == "" {
		return models.ProtoFile{}, false
	}
	pf, ok := pfLookup[fmt.Sprintf("%d|%s", gitRepoID, cleaned)]
	return pf, ok
}

func buildDesignServiceOwnerInfo(pf models.ProtoFile, snap *archsnap.ProductArchSnapshot) designServiceOwnerInfo {
	info := designServiceOwnerInfo{
		Status:    pf.OwnerMatchStatus,
		GapReason: pf.OwnerGapReason,
	}
	if pf.OwnerElementID != nil && *pf.OwnerElementID > 0 {
		mid := *pf.OwnerElementID
		info.ModuleID = &mid
		if snap != nil {
			if ms := snap.ModuleSummary(mid); ms != nil {
				info.ModuleCode = ms.Code
				info.ModuleName = ms.Name
				if ms.SubsystemID > 0 {
					sid := ms.SubsystemID
					info.SubsystemID = &sid
					info.SubsystemName = ms.SubsystemName
				}
			}
		}
	}
	if info.SubsystemID == nil && pf.OwnerSubsystemElementID != nil && *pf.OwnerSubsystemElementID > 0 {
		sid := *pf.OwnerSubsystemElementID
		info.SubsystemID = &sid
		if snap != nil {
			if subEl, ok := snap.ElementsByID[sid]; ok {
				info.SubsystemName = subEl.DisplayName()
			}
		}
	}
	return info
}

func applyDesignOwnershipToClaimable(dto *ClaimableProtoServiceDTO, pf models.ProtoFile, snap *archsnap.ProductArchSnapshot) {
	if dto == nil {
		return
	}
	info := buildDesignServiceOwnerInfo(pf, snap)
	dto.DesignOwnerElementID = info.ModuleID
	dto.DesignOwnerModuleCode = info.ModuleCode
	dto.DesignOwnerModuleName = info.ModuleName
	dto.DesignOwnerSubsystemID = info.SubsystemID
	dto.DesignOwnerSubsystemName = info.SubsystemName
	dto.OwnerMatchStatus = info.Status
	dto.OwnerGapReason = info.GapReason
}

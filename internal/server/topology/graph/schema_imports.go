package graph

import (
	"context"
	"encoding/json"
	"sort"
	"strings"

	"code-contract/internal/server/topology/archsnap"
	"code-contract/models"
	"gorm.io/gorm"
)

// SchemaImportEdgeDTO 描述只读跨模块 Proto import 引用聚合边（严禁写入 contract_module_dependencies）。
type SchemaImportEdgeDTO struct {
	SourceModuleID    uint     `json:"source_module_id"`
	SourceModuleCode  string   `json:"source_module_code"`
	SourceModuleName  string   `json:"source_module_name"`
	SourceSubsystemID uint     `json:"source_subsystem_id,omitempty"`
	TargetModuleID    uint     `json:"target_module_id"`
	TargetModuleCode  string   `json:"target_module_code"`
	TargetModuleName  string   `json:"target_module_name"`
	TargetSubsystemID uint     `json:"target_subsystem_id,omitempty"`
	ImportPaths       []string `json:"import_paths"`
	FileCount         int      `json:"file_count"`
}

// SchemaImportSummaryDTO 汇总只读 Proto 模型引用图统计信息。
type SchemaImportSummaryDTO struct {
	EdgeCount int `json:"edge_count"`
	FileCount int `json:"file_count"`
}

// SchemaImportsResponseDTO 返回 /api/topology/schema-imports 响应载荷。
type SchemaImportsResponseDTO struct {
	ProductID uint                   `json:"product_id"`
	Edges     []SchemaImportEdgeDTO  `json:"edges"`
	Summary   SchemaImportSummaryDTO `json:"summary"`
}

func isSchemaImportQualifiedOwner(pf models.ProtoFile) bool {
	if pf.IsDeleted || pf.IsExternalCopy || pf.OwnerElementID == nil || *pf.OwnerElementID == 0 {
		return false
	}
	return pf.OwnerMatchStatus == models.OwnerMatchStatusMatchedExact ||
		pf.OwnerMatchStatus == models.OwnerMatchStatusMatchedRepoRoot
}

// BuildSchemaImportGraph 按产品计算只读跨模块 Proto ImportsJSON 引用边，
// 仅纳入非外部副本且归属到模块 (MATCHED_EXACT / MATCHED_REPO_ROOT) 的活跃 ProtoFile，绝不写库。
func BuildSchemaImportGraph(
	ctx context.Context,
	db *gorm.DB,
	productID uint,
	subsystemID uint,
	includeBaseLib bool,
) (*SchemaImportsResponseDTO, error) {
	out := &SchemaImportsResponseDTO{
		ProductID: productID,
		Edges:     []SchemaImportEdgeDTO{},
	}
	if db == nil {
		return out, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	snap, err := archsnap.LoadProductArchSnapshot(db.WithContext(ctx), productID)
	if err != nil {
		return nil, err
	}

	var repos []models.GitRepo
	repoQ := db.WithContext(ctx).Select("id").Order("id ASC")
	if productID > 0 {
		repoQ = repoQ.Where("product_id = ?", productID)
	}
	if err := repoQ.Find(&repos).Error; err != nil {
		return nil, err
	}
	if len(repos) == 0 {
		return out, nil
	}
	repoIDs := make([]uint64, 0, len(repos))
	for _, r := range repos {
		repoIDs = append(repoIDs, r.ID)
	}

	var bundles []models.GitProtoBundle
	if err := db.WithContext(ctx).Select("id, category").Where("git_repo_id IN ?", repoIDs).Find(&bundles).Error; err != nil {
		return nil, err
	}
	bundleCategory := make(map[uint64]string, len(bundles))
	for _, b := range bundles {
		bundleCategory[b.ID] = strings.TrimSpace(b.Category)
	}

	var pfiles []models.ProtoFile
	if err := db.WithContext(ctx).
		Where("git_repo_id IN ? AND is_deleted = false AND is_external_copy = false", repoIDs).
		Order("id ASC").
		Find(&pfiles).Error; err != nil {
		return nil, err
	}
	if len(pfiles) == 0 {
		return out, nil
	}

	// 建立目标路径 -> 已归属非副本 ProtoFile 索引
	targetByPath := make(map[string]models.ProtoFile)
	registerTargetPath := func(raw string, pf models.ProtoFile) {
		p := models.CleanProtoRelPath(raw)
		if p == "" {
			return
		}
		if existing, ok := targetByPath[p]; !ok {
			targetByPath[p] = pf
		} else if existing.OwnerMatchStatus != models.OwnerMatchStatusMatchedExact && pf.OwnerMatchStatus == models.OwnerMatchStatusMatchedExact {
			targetByPath[p] = pf
		}
	}

	for _, pf := range pfiles {
		if !isSchemaImportQualifiedOwner(pf) {
			continue
		}
		registerTargetPath(pf.CleanRelPath, pf)
		registerTargetPath(pf.FilePath, pf)
		registerTargetPath(pf.RepoFilePath, pf)
	}

	type modPairKey struct {
		src uint
		dst uint
	}
	type edgeAccum struct {
		edge     SchemaImportEdgeDTO
		impSet   map[string]bool
		srcFiles map[uint64]bool
	}
	edgeMap := make(map[modPairKey]*edgeAccum)
	globalFiles := make(map[uint64]bool)

	modMeta := func(modID uint) (code, name string, subID uint) {
		if snap != nil {
			if sum := snap.ModuleSummary(modID); sum != nil {
				return sum.Code, sum.Name, sum.SubsystemID
			}
			if el, ok := snap.ElementsByID[modID]; ok {
				if s := snap.SubsystemOf(modID); s != nil {
					subID = s.ID
				}
				return el.Identifier, el.DisplayName(), subID
			}
		}
		return "", "", 0
	}

	isBaseOrContractLib := func(modID uint, bundleID uint64) bool {
		if bundleCategory[bundleID] == models.ProtoCategoryBaseLib {
			return true
		}
		if snap != nil && snap.ModuleKind(modID) == models.ModuleKindContractLib {
			return true
		}
		return false
	}

	for _, pf := range pfiles {
		if !isSchemaImportQualifiedOwner(pf) || len(pf.ImportsJSON) == 0 {
			continue
		}
		srcModID := *pf.OwnerElementID
		if !includeBaseLib && isBaseOrContractLib(srcModID, pf.BundleID) {
			continue
		}

		var imps []string
		if err := json.Unmarshal(pf.ImportsJSON, &imps); err != nil || len(imps) == 0 {
			continue
		}
		srcCode, srcName, srcSubID := modMeta(srcModID)

		for _, rawImp := range imps {
			impPath := models.CleanProtoRelPath(rawImp)
			if impPath == "" {
				continue
			}
			dstPF, ok := targetByPath[impPath]
			if !ok || dstPF.OwnerElementID == nil || *dstPF.OwnerElementID == 0 {
				continue
			}
			dstModID := *dstPF.OwnerElementID
			if dstModID == srcModID {
				continue
			}
			if !includeBaseLib && isBaseOrContractLib(dstModID, dstPF.BundleID) {
				continue
			}

			dstCode, dstName, dstSubID := modMeta(dstModID)
			if subsystemID > 0 && srcSubID != subsystemID && dstSubID != subsystemID {
				continue
			}

			pk := modPairKey{src: srcModID, dst: dstModID}
			acc, exists := edgeMap[pk]
			if !exists {
				acc = &edgeAccum{
					edge: SchemaImportEdgeDTO{
						SourceModuleID:    srcModID,
						SourceModuleCode:  srcCode,
						SourceModuleName:  srcName,
						SourceSubsystemID: srcSubID,
						TargetModuleID:    dstModID,
						TargetModuleCode:  dstCode,
						TargetModuleName:  dstName,
						TargetSubsystemID: dstSubID,
					},
					impSet:   make(map[string]bool),
					srcFiles: make(map[uint64]bool),
				}
				edgeMap[pk] = acc
			}
			acc.impSet[impPath] = true
			acc.srcFiles[pf.ID] = true
			globalFiles[pf.ID] = true
		}
	}

	edges := make([]SchemaImportEdgeDTO, 0, len(edgeMap))
	for _, acc := range edgeMap {
		paths := make([]string, 0, len(acc.impSet))
		for p := range acc.impSet {
			paths = append(paths, p)
		}
		sort.Strings(paths)
		acc.edge.ImportPaths = paths
		acc.edge.FileCount = len(acc.srcFiles)
		edges = append(edges, acc.edge)
	}
	sort.Slice(edges, func(i, j int) bool {
		if edges[i].SourceModuleID != edges[j].SourceModuleID {
			return edges[i].SourceModuleID < edges[j].SourceModuleID
		}
		return edges[i].TargetModuleID < edges[j].TargetModuleID
	})

	out.Edges = edges
	out.Summary = SchemaImportSummaryDTO{
		EdgeCount: len(edges),
		FileCount: len(globalFiles),
	}
	return out, nil
}

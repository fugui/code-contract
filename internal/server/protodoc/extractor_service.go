package protodoc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"code-contract/internal/server/decoder"
	"code-contract/models"
	"code-contract/pkg/agentproto"

	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
	"gorm.io/gorm"
)

func dbCtxErr(db *gorm.DB) error {
	if db == nil || db.Statement == nil || db.Statement.Context == nil {
		return nil
	}
	return db.Statement.Context.Err()
}

func isCtxErr(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// LoadExtraActiveFiles 加载除指定 Schema 外的其余活跃 ProtoSchema 描述集以辅助跨文件类型解析（默认 product_id=0）
func LoadExtraActiveFiles(db *gorm.DB, excludeSchemaID uint64) []*protoregistry.Files {
	return loadCachedActiveFiles(db, excludeSchemaID, 0)
}

// LoadExtraActiveFilesForProduct 按 product_id 加载其余活跃 ProtoSchema 描述集以辅助跨文件类型解析
func LoadExtraActiveFilesForProduct(db *gorm.DB, productID uint, excludeSchemaID uint64) []*protoregistry.Files {
	return loadCachedActiveFiles(db, excludeSchemaID, productID)
}

// RebuildForSchema 抽取指定 ProtoSchema 的全部文档符号并原子重建 contract_proto_doc_symbols 索引
func RebuildForSchema(db *gorm.DB, schema *models.ProtoSchema, extraFiles ...*protoregistry.Files) (int, error) {
	if db == nil || schema == nil || schema.ID == 0 {
		return 0, errors.New("db 或 schema 无效，无法重建文档符号")
	}
	if err := dbCtxErr(db); err != nil {
		return 0, err
	}
	if len(extraFiles) == 0 {
		extraFiles = LoadExtraActiveFilesForProduct(db, schema.ProductID, schema.ID)
		if err := dbCtxErr(db); err != nil {
			return 0, err
		}
	}

	symbols, _, err := ExtractSymbols(schema, extraFiles...)
	if err != nil {
		return 0, err
	}

	err = db.Transaction(func(tx *gorm.DB) error {
		if delErr := tx.Where("schema_id = ?", schema.ID).Delete(&models.ProtoDocSymbol{}).Error; delErr != nil {
			return delErr
		}
		if len(symbols) == 0 {
			return nil
		}
		for i := range symbols {
			symbols[i].ID = 0
			symbols[i].VersionID = schema.VersionID
			symbols[i].SchemaID = schema.ID
		}
		return tx.CreateInBatches(&symbols, 100).Error
	})
	if err != nil {
		return 0, err
	}
	InvalidateDocCacheForProduct(db, schema.ProductID)
	return len(symbols), nil
}

// EnsureSymbolsForSchema 惰性补建尚未建立文档符号的存量 Schema
func EnsureSymbolsForSchema(db *gorm.DB, schema *models.ProtoSchema) {
	if db == nil || schema == nil || schema.ID == 0 || len(schema.DescriptorBytes) == 0 || dbCtxErr(db) != nil {
		return
	}
	var cnt int64
	if err := db.Model(&models.ProtoDocSymbol{}).Where("schema_id = ?", schema.ID).Count(&cnt).Error; err == nil && cnt == 0 {
		_, _ = RebuildForSchema(db, schema)
	}
}

type serviceSubsystemInfo struct {
	SubsystemID    uint64
	SubsystemName  string
	OwnerSource    string // RUNTIME_CLAIMED | DESIGN_MODULE | SUBSYSTEM_FALLBACK
	OwnerModuleID  *uint64
	OwnerGapReason string
}

type protodocArchIndex struct {
	elemByID     map[uint]models.PlatformArchElement
	profByElemID map[uint]models.ArchProfile
	procCodeByEl map[uint]string
	ownerNameByU map[uint]string
}

func loadProtodocArchIndex(db *gorm.DB, productID uint, loadProcAndOwner bool) (*protodocArchIndex, error) {
	idx := &protodocArchIndex{
		elemByID:     make(map[uint]models.PlatformArchElement),
		profByElemID: make(map[uint]models.ArchProfile),
		procCodeByEl: make(map[uint]string),
		ownerNameByU: make(map[uint]string),
	}
	if db == nil {
		return idx, nil
	}
	if err := dbCtxErr(db); err != nil {
		return nil, err
	}
	var elems []models.PlatformArchElement
	if productID > 0 {
		loaded, err := models.LoadProductArchElements(db, productID)
		if err != nil {
			if isCtxErr(err) {
				return nil, err
			}
		} else {
			elems = loaded
		}
	} else {
		if err := db.Order("id ASC").Find(&elems).Error; err != nil && isCtxErr(err) {
			return nil, err
		}
	}
	ownerIDSet := make(map[uint]struct{})
	for _, el := range elems {
		idx.elemByID[el.ID] = el
		if loadProcAndOwner && el.OwnerID != nil && *el.OwnerID > 0 {
			ownerIDSet[*el.OwnerID] = struct{}{}
		}
	}
	if err := dbCtxErr(db); err != nil {
		return nil, err
	}
	var profs []models.ArchProfile
	pq := db.Model(&models.ArchProfile{})
	if productID > 0 {
		pq = pq.Where("product_id = ?", productID)
	}
	if err := pq.Find(&profs).Error; err != nil {
		if isCtxErr(err) {
			return nil, err
		}
	} else {
		for _, p := range profs {
			idx.profByElemID[p.ArchElementID] = p
		}
	}
	if !loadProcAndOwner {
		return idx, nil
	}
	if err := dbCtxErr(db); err != nil {
		return nil, err
	}

	var bindings []models.ModuleProcessBinding
	bq := db.Model(&models.ModuleProcessBinding{})
	if productID > 0 {
		bq = bq.Where("product_id = ?", productID)
	}
	if err := bq.Order("id ASC").Find(&bindings).Error; err != nil {
		if isCtxErr(err) {
			return nil, err
		}
	} else if len(bindings) > 0 {
		apIDs := make([]uint64, 0, len(bindings))
		seenAP := make(map[uint64]struct{})
		for _, b := range bindings {
			if _, ok := seenAP[b.ArchProcessID]; !ok {
				seenAP[b.ArchProcessID] = struct{}{}
				apIDs = append(apIDs, b.ArchProcessID)
			}
		}
		var aps []models.ArchProcess
		if err := db.Select("id", "code").Where("id IN ?", apIDs).Find(&aps).Error; err != nil {
			if isCtxErr(err) {
				return nil, err
			}
		} else {
			apCode := make(map[uint64]string, len(aps))
			for _, ap := range aps {
				apCode[ap.ID] = ap.Code
			}
			for _, b := range bindings {
				if _, exists := idx.procCodeByEl[b.ModuleElementID]; !exists {
					idx.procCodeByEl[b.ModuleElementID] = apCode[b.ArchProcessID]
				}
			}
		}
	}
	if len(ownerIDSet) > 0 {
		if err := dbCtxErr(db); err != nil {
			return nil, err
		}
		uIDs := make([]uint, 0, len(ownerIDSet))
		for id := range ownerIDSet {
			uIDs = append(uIDs, id)
		}
		var users []models.User
		if err := db.Select("id", "name", "username").Where("id IN ?", uIDs).Find(&users).Error; err != nil {
			if isCtxErr(err) {
				return nil, err
			}
		} else {
			for _, u := range users {
				if u.Name != "" {
					idx.ownerNameByU[u.ID] = u.Name
				} else {
					idx.ownerNameByU[u.ID] = u.Username
				}
			}
		}
	}
	return idx, nil
}

func (idx *protodocArchIndex) subsystemOf(elemID uint) (uint64, string) {
	curID := elemID
	visited := make(map[uint]struct{}, 16)
	for depth := 0; depth < 32; depth++ {
		el, ok := idx.elemByID[curID]
		if !ok {
			return 0, ""
		}
		if el.Type == models.ArchElemTypeSubsystem {
			return uint64(el.ID), el.DisplayName()
		}
		if el.ParentID == nil || *el.ParentID == 0 {
			return 0, ""
		}
		if _, seen := visited[curID]; seen {
			return 0, ""
		}
		visited[curID] = struct{}{}
		curID = *el.ParentID
	}
	return 0, ""
}

func (idx *protodocArchIndex) moduleMeta(elemID uint) (code, name string, subID uint64, subName, procCode, ownerName string) {
	if el, ok := idx.elemByID[elemID]; ok {
		code = el.Identifier
		name = el.DisplayName()
		subID, subName = idx.subsystemOf(elemID)
		procCode = idx.procCodeByEl[elemID]
		if el.OwnerID != nil {
			ownerName = idx.ownerNameByU[*el.OwnerID]
		}
		return
	}
	if prof, ok := idx.profByElemID[elemID]; ok {
		code = prof.CachedIdentifier
		name = strings.TrimSpace(prof.CachedName)
		if name == "" {
			name = code
		}
		if name != "" && !strings.HasSuffix(name, "(已移除)") {
			name += " (已移除)"
		}
		procCode = idx.procCodeByEl[elemID]
	}
	return
}

func resolveServiceSubsystemMap(db *gorm.DB, productID uint, svcNamesSet map[string]struct{}) (map[string]serviceSubsystemInfo, error) {
	out := make(map[string]serviceSubsystemInfo)
	if db == nil || len(svcNamesSet) == 0 {
		return out, nil
	}
	if err := dbCtxErr(db); err != nil {
		return nil, err
	}

	idx, err := getCachedProtodocArchIndex(db, productID, false)
	if err != nil {
		return nil, err
	}

	// 1. 先按 ModuleService.service_name 与 proto_service_name 认领记录解析子系统归属
	var modSvcs []models.ModuleService
	msQ := db.Select("id, service_name, proto_service_name, module_element_id").
		Where("product_id = ? AND module_element_id IS NOT NULL", productID).
		Order("id ASC")
	if err := msQ.Find(&modSvcs).Error; err != nil {
		if isCtxErr(err) {
			return nil, err
		}
	} else {
		for _, ms := range modSvcs {
			if ms.ModuleElementID == nil || *ms.ModuleElementID == 0 {
				continue
			}
			subID, subName := idx.subsystemOf(*ms.ModuleElementID)
			if subID == 0 {
				continue
			}
			if _, needed := svcNamesSet[ms.ServiceName]; needed {
				if _, exists := out[ms.ServiceName]; !exists {
					modID64 := uint64(*ms.ModuleElementID)
					out[ms.ServiceName] = serviceSubsystemInfo{
						SubsystemID:   subID,
						SubsystemName: subName,
						OwnerSource:   "RUNTIME_CLAIMED",
						OwnerModuleID: &modID64,
					}
				}
			}
			if protoSvc := strings.TrimSpace(ms.ProtoServiceName); protoSvc != "" {
				if _, needed := svcNamesSet[protoSvc]; needed {
					if _, exists := out[protoSvc]; !exists {
						modID64 := uint64(*ms.ModuleElementID)
						out[protoSvc] = serviceSubsystemInfo{
							SubsystemID:   subID,
							SubsystemName: subName,
							OwnerSource:   "RUNTIME_CLAIMED",
							OwnerModuleID: &modID64,
						}
					}
				}
			}
		}
	}

	if err := dbCtxErr(db); err != nil {
		return nil, err
	}

	// 2. 再补充 ServiceContract 定义方的子系统归属
	var contracts []models.ServiceContract
	if err := db.Select("id, service_name, definer_element_id").
		Where("product_id = ?", productID).
		Order("id ASC").
		Find(&contracts).Error; err != nil {
		if isCtxErr(err) {
			return nil, err
		}
	} else {
		for _, sc := range contracts {
			if _, needed := svcNamesSet[sc.ServiceName]; !needed {
				continue
			}
			if _, exists := out[sc.ServiceName]; exists {
				continue
			}
			subID, subName := idx.subsystemOf(sc.DefinerElementID)
			if subID > 0 {
				modID64 := uint64(sc.DefinerElementID)
				out[sc.ServiceName] = serviceSubsystemInfo{
					SubsystemID:   subID,
					SubsystemName: subName,
					OwnerSource:   "RUNTIME_CLAIMED",
					OwnerModuleID: &modID64,
				}
			}
		}
	}

	// 3. ADR-38 M64 三级只读回退：ProtoFile.owner_element_id (DESIGN_MODULE) -> ProtoFile.owner_subsystem_element_id (SUBSYSTEM_FALLBACK)
	missingNames := make([]string, 0)
	for name := range svcNamesSet {
		if _, exists := out[name]; !exists {
			missingNames = append(missingNames, name)
		}
	}
	if len(missingNames) > 0 {
		if err := dbCtxErr(db); err != nil {
			return nil, err
		}
		type svcFileRow struct {
			ServiceName string
			SchemaID    uint64
			ProtoFile   string
		}
		var rows []svcFileRow
		if err := db.Model(&models.ProtoDocSymbol{}).
			Select("full_name AS service_name, schema_id, proto_file").
			Where("symbol_kind = ? AND full_name IN ?", models.DocSymbolService, missingNames).
			Find(&rows).Error; err != nil && isCtxErr(err) {
			return nil, err
		}
		var ops []models.ProtoOperation
		if err := db.Select("service_name, schema_id, proto_file").
			Where("product_id = ? AND is_active = true AND service_name IN ?", productID, missingNames).
			Find(&ops).Error; err != nil && isCtxErr(err) {
			return nil, err
		}
		for _, op := range ops {
			rows = append(rows, svcFileRow{ServiceName: op.ServiceName, SchemaID: op.SchemaID, ProtoFile: op.ProtoFile})
		}

		schemaIDSet := make(map[uint64]bool)
		for _, r := range rows {
			if r.SchemaID > 0 {
				schemaIDSet[r.SchemaID] = true
			}
		}
		if len(schemaIDSet) > 0 {
			if err := dbCtxErr(db); err != nil {
				return nil, err
			}
			sids := make([]uint64, 0, len(schemaIDSet))
			for id := range schemaIDSet {
				sids = append(sids, id)
			}
			var schemas []models.ProtoSchema
			if err := db.Select("id, product_id, git_repo_id").Where("id IN ? AND product_id = ?", sids, productID).Find(&schemas).Error; err != nil && isCtxErr(err) {
				return nil, err
			}
			schemaRepo := make(map[uint64]uint64, len(schemas))
			repoIDSet := make(map[uint64]bool)
			for _, sc := range schemas {
				if sc.GitRepoID != nil && *sc.GitRepoID > 0 {
					schemaRepo[sc.ID] = *sc.GitRepoID
					repoIDSet[*sc.GitRepoID] = true
				}
			}
			if len(repoIDSet) > 0 {
				if err := dbCtxErr(db); err != nil {
					return nil, err
				}
				rids := make([]uint64, 0, len(repoIDSet))
				for rid := range repoIDSet {
					rids = append(rids, rid)
				}
				var pfiles []models.ProtoFile
				if err := db.Where("git_repo_id IN ? AND is_deleted = false AND is_external_copy = false", rids).Find(&pfiles).Error; err != nil && isCtxErr(err) {
					return nil, err
				}
				pfLookup := models.BuildProtoFileLookupMap(pfiles)

				for _, r := range rows {
					if _, exists := out[r.ServiceName]; exists {
						continue
					}
					gitRepoID := schemaRepo[r.SchemaID]
					cleaned := models.CleanProtoRelPath(r.ProtoFile)
					if gitRepoID == 0 || cleaned == "" {
						continue
					}
					pf, ok := pfLookup[fmt.Sprintf("%d|%s", gitRepoID, cleaned)]
					if !ok {
						continue
					}
					if pf.OwnerElementID != nil && *pf.OwnerElementID > 0 {
						subID, subName := idx.subsystemOf(*pf.OwnerElementID)
						if subID == 0 && pf.OwnerSubsystemElementID != nil && *pf.OwnerSubsystemElementID > 0 {
							subID = uint64(*pf.OwnerSubsystemElementID)
							if el, ok := idx.elemByID[*pf.OwnerSubsystemElementID]; ok {
								subName = el.DisplayName()
							}
						}
						if subID > 0 {
							modID64 := uint64(*pf.OwnerElementID)
							out[r.ServiceName] = serviceSubsystemInfo{
								SubsystemID:   subID,
								SubsystemName: subName,
								OwnerSource:   "DESIGN_MODULE",
								OwnerModuleID: &modID64,
							}
						}
					} else if pf.OwnerSubsystemElementID != nil && *pf.OwnerSubsystemElementID > 0 {
						subID := uint64(*pf.OwnerSubsystemElementID)
						subName := ""
						if el, ok := idx.elemByID[*pf.OwnerSubsystemElementID]; ok {
							subName = el.DisplayName()
						}
						if subName == "" {
							subName = fmt.Sprintf("子系统 #%d", subID)
						}
						out[r.ServiceName] = serviceSubsystemInfo{
							SubsystemID:    subID,
							SubsystemName:  subName,
							OwnerSource:    "SUBSYSTEM_FALLBACK",
							OwnerGapReason: pf.OwnerGapReason,
						}
					}
				}
			}
		}
	}
	return out, nil
}

func resolveRepoSubsystemSlug(repo models.GitRepo) string {
	slug := strings.TrimSpace(repo.ExportTargetSubsystem)
	if slug == "" {
		slug = strings.TrimSpace(repo.SubsystemSlug)
	}
	if slug == "" || slug == "_unassigned" {
		return ""
	}
	return slug
}

type docTreeSchemaRow struct {
	ID         uint64  `gorm:"column:id"`
	Name       string  `gorm:"column:name"`
	Version    int     `gorm:"column:version"`
	Category   string  `gorm:"column:category"`
	GitRepoID  *uint64 `gorm:"column:git_repo_id"`
	FileSHA256 string  `gorm:"column:file_sha256"`
}

func (r docTreeSchemaRow) toLightSchema() models.ProtoSchema {
	return models.ProtoSchema{
		ID:         r.ID,
		Name:       r.Name,
		Version:    r.Version,
		Category:   r.Category,
		GitRepoID:  r.GitRepoID,
		FileSHA256: r.FileSHA256,
	}
}

type schemaHasSourceRow struct {
	SchemaID  uint64 `gorm:"column:schema_id"`
	HasSource bool   `gorm:"column:has_source"`
}

type methodAggRow struct {
	SchemaID        uint64 `gorm:"column:schema_id"`
	ServiceFullName string `gorm:"column:service_full_name"`
	TotalCount      int    `gorm:"column:total_count"`
	DeprecatedCount int    `gorm:"column:deprecated_count"`
}

// BuildDocTree 按子系统 -> 制品包 -> Package -> Service -> Method 聚合构造活体文档导航树
func BuildDocTree(db *gorm.DB, query DocTreeQuery) (*ProtoDocTreeResponse, error) {
	if db == nil {
		return nil, errors.New("db 不能为空")
	}
	if err := dbCtxErr(db); err != nil {
		return nil, err
	}

	var schemaRows []docTreeSchemaRow
	schemaQ := db.Model(&models.ProtoSchema{}).
		Select("id, name, version, category, git_repo_id, file_sha256").
		Where("product_id = ?", query.ProductID)
	if query.SchemaID != nil && *query.SchemaID > 0 {
		schemaQ = schemaQ.Where("id = ?", *query.SchemaID)
	} else {
		schemaQ = schemaQ.Where("is_active = ?", true)
	}
	if strings.TrimSpace(query.Category) != "" {
		schemaQ = schemaQ.Where("category = ?", strings.TrimSpace(query.Category))
	}
	if err := schemaQ.Order("category ASC, name ASC, version DESC").Scan(&schemaRows).Error; err != nil {
		return nil, err
	}

	resp := &ProtoDocTreeResponse{
		Items: make([]ProtoDocTreeNodeDTO, 0),
	}
	if len(schemaRows) == 0 {
		return resp, nil
	}

	schemas := make([]models.ProtoSchema, 0, len(schemaRows))
	schemaIDs := make([]uint64, 0, len(schemaRows))
	schemaSHAByID := make(map[uint64]string, len(schemaRows))
	for _, sr := range schemaRows {
		schemas = append(schemas, sr.toLightSchema())
		schemaIDs = append(schemaIDs, sr.ID)
		schemaSHAByID[sr.ID] = sr.FileSHA256
	}

	// 单次聚合查询识别已有符号的 Schema 与 has_source 状态，彻底消除 N+1 COUNT(*)
	hasSourceMap := make(map[uint64]bool, len(schemaIDs))
	existingSymSchemas := make(map[uint64]bool, len(schemaIDs))
	var hasSourceRows []schemaHasSourceRow
	if err := db.Raw(`
		SELECT schema_id,
		       BOOL_OR(start_line > 0 OR leading_comments <> '') AS has_source
		FROM contract_proto_doc_symbols
		WHERE schema_id IN ?
		GROUP BY schema_id
	`, schemaIDs).Scan(&hasSourceRows).Error; err != nil {
		return nil, err
	}
	for _, r := range hasSourceRows {
		existingSymSchemas[r.SchemaID] = true
		if r.HasSource {
			hasSourceMap[r.SchemaID] = true
		}
	}

	missingIDs := make([]uint64, 0)
	for _, sid := range schemaIDs {
		if existingSymSchemas[sid] {
			continue
		}
		if isEmptySymbolChecked(db, sid, schemaSHAByID[sid], query.ProductID) {
			continue
		}
		missingIDs = append(missingIDs, sid)
	}
	if len(missingIDs) > 0 {
		if err := dbCtxErr(db); err != nil {
			return nil, err
		}
		var missingSchemas []models.ProtoSchema
		if err := db.Where("id IN ?", missingIDs).Find(&missingSchemas).Error; err != nil {
			if isCtxErr(err) {
				return nil, err
			}
		} else if len(missingSchemas) > 0 {
			extraFiles := LoadExtraActiveFilesForProduct(db, query.ProductID, 0)
			if err := dbCtxErr(db); err != nil {
				return nil, err
			}
			rebuiltIDs := make([]uint64, 0, len(missingSchemas))
			for i := range missingSchemas {
				if err := dbCtxErr(db); err != nil {
					return nil, err
				}
				if len(missingSchemas[i].DescriptorBytes) == 0 {
					markEmptySymbolChecked(db, missingSchemas[i].ID, missingSchemas[i].FileSHA256, query.ProductID)
					continue
				}
				cnt, rebuildErr := RebuildForSchema(db, &missingSchemas[i], extraFiles...)
				if rebuildErr != nil && isCtxErr(rebuildErr) {
					return nil, rebuildErr
				}
				if rebuildErr == nil && cnt == 0 {
					markEmptySymbolChecked(db, missingSchemas[i].ID, missingSchemas[i].FileSHA256, query.ProductID)
				} else if rebuildErr == nil && cnt > 0 {
					rebuiltIDs = append(rebuiltIDs, missingSchemas[i].ID)
				}
			}
			if len(rebuiltIDs) > 0 {
				var rebuiltSourceRows []schemaHasSourceRow
				if err := db.Raw(`
					SELECT schema_id,
					       BOOL_OR(start_line > 0 OR leading_comments <> '') AS has_source
					FROM contract_proto_doc_symbols
					WHERE schema_id IN ?
					GROUP BY schema_id
				`, rebuiltIDs).Scan(&rebuiltSourceRows).Error; err != nil {
					if isCtxErr(err) {
						return nil, err
					}
				} else {
					for _, r := range rebuiltSourceRows {
						if r.HasSource {
							hasSourceMap[r.SchemaID] = true
						}
					}
				}
			}
		}
	}

	svcNamesSet := make(map[string]struct{})
	servicesBySchema := make(map[uint64][]models.ProtoDocSymbol)
	methodsBySvcKey := make(map[string][]models.ProtoDocSymbol)
	methodAggBySvcKey := make(map[string]methodAggRow)

	if query.ExcludeMethods {
		var svcSyms []models.ProtoDocSymbol
		if err := db.Model(&models.ProtoDocSymbol{}).
			Select("schema_id, full_name, short_name, package_name, summary, is_deprecated, start_line").
			Where("schema_id IN ? AND symbol_kind = ?", schemaIDs, models.DocSymbolService).
			Order("schema_id ASC, package_name ASC, proto_file ASC, start_line ASC, full_name ASC").
			Find(&svcSyms).Error; err != nil {
			return nil, err
		}
		for _, sym := range svcSyms {
			svcNamesSet[sym.FullName] = struct{}{}
			servicesBySchema[sym.SchemaID] = append(servicesBySchema[sym.SchemaID], sym)
		}

		var aggRows []methodAggRow
		if err := db.Raw(`
			SELECT schema_id,
			       left(full_name, length(full_name) - strpos(reverse(full_name), '.')) AS service_full_name,
			       COUNT(*) AS total_count,
			       COUNT(*) FILTER (WHERE is_deprecated) AS deprecated_count
			FROM contract_proto_doc_symbols
			WHERE schema_id IN ? AND symbol_kind = ? AND position('.' IN full_name) > 0 AND length(full_name) > strpos(reverse(full_name), '.')
			GROUP BY schema_id, service_full_name
		`, schemaIDs, models.DocSymbolMethod).Scan(&aggRows).Error; err != nil {
			return nil, err
		}
		for _, r := range aggRows {
			key := fmt.Sprintf("%d::%s", r.SchemaID, r.ServiceFullName)
			methodAggBySvcKey[key] = r
		}
	} else {
		var allSymbols []models.ProtoDocSymbol
		if err := db.Model(&models.ProtoDocSymbol{}).
			Select("schema_id, symbol_kind, full_name, short_name, package_name, summary, is_deprecated, proto_file, start_line").
			Where("schema_id IN ? AND symbol_kind IN ?", schemaIDs, []string{models.DocSymbolService, models.DocSymbolMethod}).
			Order("schema_id ASC, package_name ASC, proto_file ASC, start_line ASC, full_name ASC").
			Find(&allSymbols).Error; err != nil {
			return nil, err
		}
		for _, sym := range allSymbols {
			switch sym.SymbolKind {
			case models.DocSymbolService:
				svcNamesSet[sym.FullName] = struct{}{}
				servicesBySchema[sym.SchemaID] = append(servicesBySchema[sym.SchemaID], sym)
			case models.DocSymbolMethod:
				svcFull := parentServiceOfMethod(sym.FullName)
				key := fmt.Sprintf("%d::%s", sym.SchemaID, svcFull)
				methodsBySvcKey[key] = append(methodsBySvcKey[key], sym)
			}
		}
	}

	// 若指定了 search，则使用预生成小写 search_text 单列检索（支持 pg_trgm GIN 索引），定位命中的 Schema/Service
	var searchMatchedServices map[string]bool
	var searchMatchedSchemas map[uint64]bool
	trimmedSearch := strings.TrimSpace(query.Search)
	if trimmedSearch != "" {
		if err := dbCtxErr(db); err != nil {
			return nil, err
		}
		searchMatchedServices = make(map[string]bool)
		searchMatchedSchemas = make(map[uint64]bool)
		pattern := "%" + strings.ToLower(trimmedSearch) + "%"

		var matchedSyms []models.ProtoDocSymbol
		if err := db.Model(&models.ProtoDocSymbol{}).
			Select("schema_id, symbol_kind, full_name").
			Where("schema_id IN ? AND search_text LIKE ?", schemaIDs, pattern).
			Find(&matchedSyms).Error; err != nil {
			return nil, err
		}

		// 若制品名匹配搜索词，也纳入
		for _, sc := range schemas {
			if strings.Contains(strings.ToLower(sc.Name), strings.ToLower(trimmedSearch)) {
				searchMatchedSchemas[sc.ID] = true
			}
		}
		for _, ms := range matchedSyms {
			searchMatchedSchemas[ms.SchemaID] = true
			switch ms.SymbolKind {
			case models.DocSymbolService:
				searchMatchedServices[fmt.Sprintf("%d::%s", ms.SchemaID, ms.FullName)] = true
			case models.DocSymbolMethod:
				svcFull := parentServiceOfMethod(ms.FullName)
				if svcFull != "" {
					searchMatchedServices[fmt.Sprintf("%d::%s", ms.SchemaID, svcFull)] = true
				}
			}
		}
	}

	subMap, err := resolveServiceSubsystemMap(db, query.ProductID, svcNamesSet)
	if err != nil {
		return nil, err
	}

	repoIDSet := make(map[uint64]struct{})
	repoIDs := make([]uint64, 0)
	for _, sc := range schemas {
		if sc.GitRepoID != nil && *sc.GitRepoID > 0 {
			if _, exists := repoIDSet[*sc.GitRepoID]; !exists {
				repoIDSet[*sc.GitRepoID] = struct{}{}
				repoIDs = append(repoIDs, *sc.GitRepoID)
			}
		}
	}
	repoSlugBySchemaID := make(map[uint64]string)
	if len(repoIDs) > 0 {
		if err := dbCtxErr(db); err != nil {
			return nil, err
		}
		var repos []models.GitRepo
		if err := db.Select("id", "subsystem_slug", "export_target_subsystem").
			Where("id IN ?", repoIDs).
			Find(&repos).Error; err != nil {
			if isCtxErr(err) {
				return nil, err
			}
		} else {
			repoSlugByID := make(map[uint64]string, len(repos))
			for _, r := range repos {
				if slug := resolveRepoSubsystemSlug(r); slug != "" {
					repoSlugByID[r.ID] = slug
				}
			}
			for _, sc := range schemas {
				if sc.GitRepoID != nil && *sc.GitRepoID > 0 {
					if slug := repoSlugByID[*sc.GitRepoID]; slug != "" {
						repoSlugBySchemaID[sc.ID] = slug
					}
				}
			}
		}
	}

	type subBucket struct {
		Key        string
		ID         uint64
		Name       string
		IsRepoSlug bool
		Schemas    map[uint64]*schemaBucket
	}
	subBuckets := make(map[string]*subBucket)
	getOrCreateSub := func(key string, subID uint64, subName string, isRepoSlug bool) *subBucket {
		if b, ok := subBuckets[key]; ok {
			return b
		}
		b := &subBucket{
			Key:        key,
			ID:         subID,
			Name:       subName,
			IsRepoSlug: isRepoSlug,
			Schemas:    make(map[uint64]*schemaBucket),
		}
		subBuckets[key] = b
		return b
	}
	resolveBucketMeta := func(schemaID uint64, serviceFullName string) (key string, subID uint64, subName string, isRepoSlug bool) {
		if serviceFullName != "" {
			if info, ok := subMap[serviceFullName]; ok {
				return fmt.Sprintf("sub:%d", info.SubsystemID), info.SubsystemID, info.SubsystemName, false
			}
		}
		if slug := repoSlugBySchemaID[schemaID]; slug != "" {
			return "sub:slug:" + slug, 0, slug, true
		}
		return "sub:0", 0, "未认领公共与基础契约", false
	}

	for _, sc := range schemas {
		svcs := servicesBySchema[sc.ID]
		// 若该制品没有 SERVICE（如纯 BASE_LIB 公共类型包），在未限定 search 或命中制品搜索时保留入口展示
		if len(svcs) == 0 && (trimmedSearch == "" || searchMatchedSchemas[sc.ID]) {
			subKey, subID, subName, isRepoSlug := resolveBucketMeta(sc.ID, "")
			if query.SubsystemID != nil && *query.SubsystemID != subID {
				continue
			}
			sb := getOrCreateSub(subKey, subID, subName, isRepoSlug)
			schBucket := getOrCreateSchemaBucket(sb.Schemas, sc, hasSourceMap[sc.ID])
			pkg := "base"
			schBucket.addEmptyPackageIfNeeded(pkg)
			continue
		}

		for _, svc := range svcs {
			svcKey := fmt.Sprintf("%d::%s", sc.ID, svc.FullName)
			if !query.IncludeDeprecated && svc.IsDeprecated {
				continue
			}

			subKey, subID, subName, isRepoSlug := resolveBucketMeta(sc.ID, svc.FullName)
			if trimmedSearch != "" {
				subMatch := strings.Contains(strings.ToLower(subName), strings.ToLower(trimmedSearch))
				schemaMatch := strings.Contains(strings.ToLower(sc.Name), strings.ToLower(trimmedSearch))
				if !subMatch && !schemaMatch && !searchMatchedServices[svcKey] && !searchMatchedSchemas[sc.ID] {
					continue
				}
				// 如果 Schema 内只有部分 Service 命中且 Schema/Sub 名没命中，精确收敛到命中的 Service
				if !subMatch && !schemaMatch && len(searchMatchedServices) > 0 && !searchMatchedServices[svcKey] {
					continue
				}
			}

			if query.SubsystemID != nil && *query.SubsystemID != subID {
				continue
			}

			sb := getOrCreateSub(subKey, subID, subName, isRepoSlug)
			schBucket := getOrCreateSchemaBucket(sb.Schemas, sc, hasSourceMap[sc.ID])

			pkgName := svc.PackageName
			if pkgName == "" {
				pkgName = "default"
			}

			var ownerMeta *serviceSubsystemInfo
			if info, ok := subMap[svc.FullName]; ok {
				cp := info
				ownerMeta = &cp
			}
			if query.ExcludeMethods {
				agg := methodAggBySvcKey[svcKey]
				depMethodCnt := agg.DeprecatedCount
				visibleMethodCnt := agg.TotalCount
				nodeDepCnt := agg.DeprecatedCount
				if !query.IncludeDeprecated {
					visibleMethodCnt = agg.TotalCount - agg.DeprecatedCount
					if visibleMethodCnt < 0 {
						visibleMethodCnt = 0
					}
					nodeDepCnt = 0
				}
				resp.TotalServices++
				resp.TotalMethods += visibleMethodCnt
				if svc.IsDeprecated {
					resp.DeprecatedCount++
				}
				resp.DeprecatedCount += depMethodCnt
				schBucket.addServiceSummary(pkgName, svc, visibleMethodCnt, nodeDepCnt, ownerMeta)
				continue
			}

			methods := methodsBySvcKey[svcKey]
			filteredMethods := make([]models.ProtoDocSymbol, 0, len(methods))
			depMethodCnt := 0
			for _, m := range methods {
				if m.IsDeprecated {
					depMethodCnt++
				}
				if !query.IncludeDeprecated && m.IsDeprecated {
					continue
				}
				filteredMethods = append(filteredMethods, m)
			}

			resp.TotalServices++
			resp.TotalMethods += len(filteredMethods)
			if svc.IsDeprecated {
				resp.DeprecatedCount++
			}
			resp.DeprecatedCount += depMethodCnt

			schBucket.addService(pkgName, svc, filteredMethods, ownerMeta)
		}
	}

	subKeys := make([]string, 0, len(subBuckets))
	for k := range subBuckets {
		subKeys = append(subKeys, k)
	}
	bucketRank := func(b *subBucket) int {
		if b.ID > 0 {
			return 0
		}
		if b.IsRepoSlug {
			return 1
		}
		return 2
	}
	sort.Slice(subKeys, func(i, j int) bool {
		bi := subBuckets[subKeys[i]]
		bj := subBuckets[subKeys[j]]
		ri, rj := bucketRank(bi), bucketRank(bj)
		if ri != rj {
			return ri < rj
		}
		return bi.Name < bj.Name
	})

	for _, key := range subKeys {
		sb := subBuckets[key]
		var subIDPtr *uint64
		if sb.ID > 0 {
			v := sb.ID
			subIDPtr = &v
		}
		subNode := ProtoDocTreeNodeDTO{
			NodeKey:       sb.Key,
			NodeType:      "SUBSYSTEM",
			Label:         sb.Name,
			SubsystemID:   subIDPtr,
			HasSourceInfo: true,
			Children:      make([]ProtoDocTreeNodeDTO, 0, len(sb.Schemas)),
		}

		schIDs := make([]uint64, 0, len(sb.Schemas))
		for sid := range sb.Schemas {
			schIDs = append(schIDs, sid)
		}
		sort.Slice(schIDs, func(i, j int) bool {
			return sb.Schemas[schIDs[i]].Schema.Name < sb.Schemas[schIDs[j]].Schema.Name
		})
		for _, sid := range schIDs {
			schemaNode := sb.Schemas[sid].toDTO()
			subNode.MethodCount += schemaNode.MethodCount
			subNode.DeprecatedCount += schemaNode.DeprecatedCount
			subNode.Children = append(subNode.Children, schemaNode)
		}
		resp.Items = append(resp.Items, subNode)
	}

	return resp, nil
}

type schemaBucket struct {
	Schema        models.ProtoSchema
	HasSourceInfo bool
	Packages      map[string][]ProtoDocTreeNodeDTO
}

func getOrCreateSchemaBucket(m map[uint64]*schemaBucket, sc models.ProtoSchema, hasSource bool) *schemaBucket {
	if b, ok := m[sc.ID]; ok {
		return b
	}
	b := &schemaBucket{
		Schema:        sc,
		HasSourceInfo: hasSource,
		Packages:      make(map[string][]ProtoDocTreeNodeDTO),
	}
	m[sc.ID] = b
	return b
}

func (b *schemaBucket) addEmptyPackageIfNeeded(pkg string) {
	if _, ok := b.Packages[pkg]; !ok {
		b.Packages[pkg] = []ProtoDocTreeNodeDTO{}
	}
}

func (b *schemaBucket) addServiceSummary(pkg string, svc models.ProtoDocSymbol, methodCount int, depMethodCount int, ownerMeta *serviceSubsystemInfo) {
	scID := b.Schema.ID
	node := ProtoDocTreeNodeDTO{
		NodeKey:         fmt.Sprintf("svc:%d:%s", scID, svc.FullName),
		NodeType:        "SERVICE",
		Label:           svc.ShortName,
		SchemaID:        &scID,
		SchemaName:      b.Schema.Name,
		Category:        b.Schema.Category,
		ServiceName:     svc.FullName,
		Summary:         svc.Summary,
		IsDeprecated:    svc.IsDeprecated,
		MethodCount:     methodCount,
		DeprecatedCount: depMethodCount,
		HasSourceInfo:   b.HasSourceInfo,
	}
	if ownerMeta != nil {
		node.OwnerSource = ownerMeta.OwnerSource
		node.OwnerModuleID = ownerMeta.OwnerModuleID
		node.OwnerGapReason = ownerMeta.OwnerGapReason
	}
	b.Packages[pkg] = append(b.Packages[pkg], node)
}

func (b *schemaBucket) addService(pkg string, svc models.ProtoDocSymbol, methods []models.ProtoDocSymbol, ownerMeta *serviceSubsystemInfo) {
	scID := b.Schema.ID
	mNodes := make([]ProtoDocTreeNodeDTO, 0, len(methods))
	depCnt := 0
	for _, m := range methods {
		if m.IsDeprecated {
			depCnt++
		}
		mNodes = append(mNodes, ProtoDocTreeNodeDTO{
			NodeKey:       fmt.Sprintf("method:%d:%s", scID, m.FullName),
			NodeType:      "METHOD",
			Label:         m.ShortName,
			SchemaID:      &scID,
			SchemaName:    b.Schema.Name,
			ServiceName:   svc.FullName,
			Operation:     m.ShortName,
			Summary:       m.Summary,
			IsDeprecated:  m.IsDeprecated,
			HasSourceInfo: b.HasSourceInfo,
		})
	}
	node := ProtoDocTreeNodeDTO{
		NodeKey:         fmt.Sprintf("svc:%d:%s", scID, svc.FullName),
		NodeType:        "SERVICE",
		Label:           svc.ShortName,
		SchemaID:        &scID,
		SchemaName:      b.Schema.Name,
		Category:        b.Schema.Category,
		ServiceName:     svc.FullName,
		Summary:         svc.Summary,
		IsDeprecated:    svc.IsDeprecated,
		MethodCount:     len(mNodes),
		DeprecatedCount: depCnt,
		HasSourceInfo:   b.HasSourceInfo,
		Children:        mNodes,
	}
	if ownerMeta != nil {
		node.OwnerSource = ownerMeta.OwnerSource
		node.OwnerModuleID = ownerMeta.OwnerModuleID
		node.OwnerGapReason = ownerMeta.OwnerGapReason
	}
	b.Packages[pkg] = append(b.Packages[pkg], node)
}

func (b *schemaBucket) toDTO() ProtoDocTreeNodeDTO {
	scID := b.Schema.ID
	schNode := ProtoDocTreeNodeDTO{
		NodeKey:       fmt.Sprintf("schema:%d", scID),
		NodeType:      "SCHEMA",
		Label:         fmt.Sprintf("%s (v%d)", b.Schema.Name, b.Schema.Version),
		SchemaID:      &scID,
		SchemaName:    b.Schema.Name,
		Category:      b.Schema.Category,
		HasSourceInfo: b.HasSourceInfo,
		Children:      make([]ProtoDocTreeNodeDTO, 0, len(b.Packages)),
	}

	pkgs := make([]string, 0, len(b.Packages))
	for p := range b.Packages {
		pkgs = append(pkgs, p)
	}
	sort.Strings(pkgs)

	for _, p := range pkgs {
		svcs := b.Packages[p]
		pkgNode := ProtoDocTreeNodeDTO{
			NodeKey:       fmt.Sprintf("pkg:%d:%s", scID, p),
			NodeType:      "PACKAGE",
			Label:         p,
			SchemaID:      &scID,
			SchemaName:    b.Schema.Name,
			HasSourceInfo: b.HasSourceInfo,
			Children:      svcs,
		}
		for _, s := range svcs {
			pkgNode.MethodCount += s.MethodCount
			pkgNode.DeprecatedCount += s.DeprecatedCount
			if s.IsDeprecated {
				pkgNode.DeprecatedCount++
			}
		}
		schNode.MethodCount += pkgNode.MethodCount
		schNode.DeprecatedCount += pkgNode.DeprecatedCount
		schNode.Children = append(schNode.Children, pkgNode)
	}
	return schNode
}

func parentServiceOfMethod(methodFullName string) string {
	idx := strings.LastIndex(methodFullName, ".")
	if idx <= 0 {
		return ""
	}
	return methodFullName[:idx]
}

// GetServiceDocDetail 查询单服务的完整活体文档详情（默认 product_id=0）
func GetServiceDocDetail(db *gorm.DB, serviceName string, schemaID *uint64) (*ProtoServiceDocDetailDTO, error) {
	return GetServiceDocDetailForProduct(db, 0, serviceName, schemaID)
}

// GetServiceDocDetailForProduct 按 product_id 隔离查询单服务的完整活体文档详情、黄金样本、Enum 字典与 ADR-16 血缘矩阵
func GetServiceDocDetailForProduct(db *gorm.DB, productID uint, serviceName string, schemaID *uint64) (*ProtoServiceDocDetailDTO, error) {
	return getServiceDocDetailForProduct(db, productID, serviceName, schemaID, nil)
}

func getServiceDocDetailForProduct(
	db *gorm.DB,
	productID uint,
	serviceName string,
	schemaID *uint64,
	sharedArchIdx *protodocArchIndex,
) (*ProtoServiceDocDetailDTO, error) {
	if db == nil {
		return nil, errors.New("db 不能为空")
	}
	if err := dbCtxErr(db); err != nil {
		return nil, err
	}
	trimmedSvc := strings.TrimSpace(serviceName)
	if trimmedSvc == "" {
		return nil, ErrServiceDocNotFound
	}

	var schema models.ProtoSchema
	var svcSymbol models.ProtoDocSymbol

	if schemaID != nil && *schemaID > 0 {
		if err := db.Where("product_id = ?", productID).First(&schema, *schemaID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, ErrServiceDocNotFound
			}
			return nil, err
		}
		EnsureSymbolsForSchema(db, &schema)
		if err := dbCtxErr(db); err != nil {
			return nil, err
		}
		if err := db.Where("schema_id = ? AND symbol_kind = ? AND full_name = ?",
			schema.ID, models.DocSymbolService, trimmedSvc).
			First(&svcSymbol).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, ErrServiceDocNotFound
			}
			return nil, err
		}
	} else {
		var syms []models.ProtoDocSymbol
		if err := db.Joins("JOIN contract_proto_schemas s ON s.id = contract_proto_doc_symbols.schema_id").
			Where("s.product_id = ? AND s.is_active = ? AND contract_proto_doc_symbols.symbol_kind = ? AND contract_proto_doc_symbols.full_name = ?",
				productID, true, models.DocSymbolService, trimmedSvc).
			Order("s.id DESC").
			Limit(1).
			Find(&syms).Error; err != nil {
			return nil, err
		}
		if len(syms) > 0 {
			svcSymbol = syms[0]
			if err := db.First(&schema, svcSymbol.SchemaID).Error; err != nil {
				return nil, err
			}
		} else {
			// 惰性触发当前产品所有活跃 Schema 符号提取后再试一次
			var activeSchemas []models.ProtoSchema
			if err := db.Where("product_id = ? AND is_active = ?", productID, true).Find(&activeSchemas).Error; err != nil {
				return nil, err
			}
			for i := range activeSchemas {
				if err := dbCtxErr(db); err != nil {
					return nil, err
				}
				EnsureSymbolsForSchema(db, &activeSchemas[i])
			}
			if err := dbCtxErr(db); err != nil {
				return nil, err
			}
			if err := db.Joins("JOIN contract_proto_schemas s ON s.id = contract_proto_doc_symbols.schema_id").
				Where("s.product_id = ? AND s.is_active = ? AND contract_proto_doc_symbols.symbol_kind = ? AND contract_proto_doc_symbols.full_name = ?",
					productID, true, models.DocSymbolService, trimmedSvc).
				Limit(1).
				First(&svcSymbol).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return nil, ErrServiceDocNotFound
				}
				return nil, err
			}
			if err := db.First(&schema, svcSymbol.SchemaID).Error; err != nil {
				return nil, err
			}
		}
	}

	if err := dbCtxErr(db); err != nil {
		return nil, err
	}

	var allSchemaSyms []models.ProtoDocSymbol
	if err := db.Where("schema_id = ?", schema.ID).
		Order("start_line ASC, full_name ASC").
		Find(&allSchemaSyms).Error; err != nil {
		return nil, err
	}

	var reg *protoregistry.Files
	hasExternalImports := hasSchemaExternalImports(&schema)
	if !hasExternalImports {
		reg, _, _ = buildRegistryFromSchema(&schema, nil)
	}
	if reg == nil {
		if err := dbCtxErr(db); err != nil {
			return nil, err
		}
		extraFiles := LoadExtraActiveFilesForProduct(db, schema.ProductID, schema.ID)
		if err := dbCtxErr(db); err != nil {
			return nil, err
		}
		reg, _, _ = buildRegistryFromSchema(&schema, extraFiles)
	}
	resolveSourceFileID, err := buildSourceFileIDResolver(db, &schema, allSchemaSyms)
	if err != nil {
		return nil, err
	}

	var svcMeta serviceMetaStored
	_ = json.Unmarshal(svcSymbol.FieldsMetaJSON, &svcMeta)
	var svcErrs []ErrorCodeDoc
	_ = json.Unmarshal(svcSymbol.ErrorCodesJSON, &svcErrs)
	if svcErrs == nil {
		svcErrs = []ErrorCodeDoc{}
	}

	hasSourceInfo := svcSymbol.StartLine > 0 || svcSymbol.LeadingComments != "" || svcMeta.FileComments != ""

	msgMetaByFull := make(map[string]MessageDocMeta)
	enumSymByFull := make(map[string]EnumDocDTO)
	var methodSyms []models.ProtoDocSymbol

	for _, sym := range allSchemaSyms {
		if sym.StartLine > 0 || sym.LeadingComments != "" {
			hasSourceInfo = true
		}
		switch sym.SymbolKind {
		case models.DocSymbolMethod:
			if strings.HasPrefix(sym.FullName, svcSymbol.FullName+".") {
				methodSyms = append(methodSyms, sym)
			}
		case models.DocSymbolMessage:
			var mm MessageDocMeta
			if err := json.Unmarshal(sym.FieldsMetaJSON, &mm); err == nil {
				mm.SourceFileID = resolveSourceFileID(mm.ProtoFile)
				msgMetaByFull[sym.FullName] = mm
			}
		case models.DocSymbolEnum:
			var vals []EnumValueDoc
			_ = json.Unmarshal(sym.FieldsMetaJSON, &vals)
			if vals == nil {
				vals = []EnumValueDoc{}
			}
			enumSymByFull[sym.FullName] = EnumDocDTO{
				FullName:          sym.FullName,
				ShortName:         sym.ShortName,
				ProtoFile:         sym.ProtoFile,
				SourceFileID:      resolveSourceFileID(sym.ProtoFile),
				StartLine:         sym.StartLine,
				EndLine:           sym.EndLine,
				Comment:           combineLeadingTrailing(sym.LeadingComments, sym.TrailingComments),
				IsDeprecated:      sym.IsDeprecated,
				DeprecationReason: sym.DeprecationReason,
				Values:            vals,
			}
		}
	}

	goldenCov, methodRegStatus, covErr := AggregateServiceGoldenCoverageForProduct(db, schema.ProductID, svcSymbol.FullName, len(methodSyms))
	if covErr != nil && isCtxErr(covErr) {
		return nil, covErr
	}

	methods := make([]MethodDocDTO, 0, len(methodSyms))
	referencedEnums := make(map[string]EnumDocDTO)
	referencedMsgs := make(map[string]MessageDocMeta)

	// 预先解析方法签名，若自包含路径下发现缺失的跨包 Message 描述符则惰性补充全局活跃池（已走内存缓存）
	methodMetas := make([]methodMetaStored, len(methodSyms))
	needExtraPool := false
	for i, ms := range methodSyms {
		_ = json.Unmarshal(ms.FieldsMetaJSON, &methodMetas[i])
		if !hasExternalImports && !needExtraPool {
			if methodMetas[i].ReqMessageFullName != "" && findMsgDescriptor(reg, methodMetas[i].ReqMessageFullName) == nil {
				needExtraPool = true
			}
			if !needExtraPool && methodMetas[i].RspMessageFullName != "" && findMsgDescriptor(reg, methodMetas[i].RspMessageFullName) == nil {
				needExtraPool = true
			}
		}
	}
	if needExtraPool {
		if err := dbCtxErr(db); err != nil {
			return nil, err
		}
		if extraFiles := LoadExtraActiveFilesForProduct(db, schema.ProductID, schema.ID); len(extraFiles) > 0 {
			if enrichedReg, _, err := buildRegistryFromSchema(&schema, extraFiles); err == nil && enrichedReg != nil {
				reg = enrichedReg
			}
		}
	}

	// 先构建全服务方法的 Req/Rsp 描述符映射，单次批量查询黄金样本（消除 N+1）
	descsByOp := make(map[string][2]protoreflect.MessageDescriptor, len(methodSyms))
	for i, ms := range methodSyms {
		mm := methodMetas[i]
		descsByOp[ms.ShortName] = [2]protoreflect.MessageDescriptor{
			findMsgDescriptor(reg, mm.ReqMessageFullName),
			findMsgDescriptor(reg, mm.RspMessageFullName),
		}
	}
	goldenSamplesByOp, gsErr := MatchGoldenSamplesForService(db, schema.ProductID, svcSymbol.FullName, descsByOp)
	if gsErr != nil && isCtxErr(gsErr) {
		return nil, gsErr
	}

	for i, ms := range methodSyms {
		mm := methodMetas[i]
		var mErrs []ErrorCodeDoc
		_ = json.Unmarshal(ms.ErrorCodesJSON, &mErrs)
		if mErrs == nil {
			mErrs = []ErrorCodeDoc{}
		}

		descs := descsByOp[ms.ShortName]
		reqDesc := descs[0]
		rspDesc := descs[1]

		reqFields := resolveFieldsForMessage(mm.ReqMessageFullName, reqDesc, msgMetaByFull)
		rspFields := resolveFieldsForMessage(mm.RspMessageFullName, rspDesc, msgMetaByFull)

		collectReferencedFromFields(reqFields, enumSymByFull, msgMetaByFull, reg, referencedEnums, referencedMsgs)
		collectReferencedFromFields(rspFields, enumSymByFull, msgMetaByFull, reg, referencedEnums, referencedMsgs)
		if stored, ok := msgMetaByFull[mm.ReqMessageFullName]; ok {
			referencedMsgs[mm.ReqMessageFullName] = stored
		}
		if stored, ok := msgMetaByFull[mm.RspMessageFullName]; ok {
			referencedMsgs[mm.RspMessageFullName] = stored
		}

		defReq := json.RawMessage(ms.DefaultRequestJSON)
		if (len(defReq) == 0 || string(defReq) == "null") && reqDesc != nil {
			if raw, err := BuildDefaultMessageJSON(reqDesc); err == nil {
				defReq = raw
			}
		}
		defRsp := json.RawMessage(ms.DefaultResponseJSON)
		if (len(defRsp) == 0 || string(defRsp) == "null") && rspDesc != nil {
			if raw, err := BuildDefaultMessageJSON(rspDesc); err == nil {
				defRsp = raw
			}
		}

		goldenSamples := goldenSamplesByOp[ms.ShortName]
		if goldenSamples == nil {
			goldenSamples = []GoldenSampleDTO{}
		}

		methods = append(methods, MethodDocDTO{
			Operation:              ms.ShortName,
			FullName:               ms.FullName,
			ProtoFile:              ms.ProtoFile,
			SourceFileID:           resolveSourceFileID(ms.ProtoFile),
			StartLine:              ms.StartLine,
			EndLine:                ms.EndLine,
			Summary:                ms.Summary,
			LeadingComments:        ms.LeadingComments,
			TrailingComments:       ms.TrailingComments,
			IsDeprecated:           ms.IsDeprecated,
			DeprecationReason:      ms.DeprecationReason,
			OwnerTag:               ms.OwnerTag,
			ErrorCodes:             mErrs,
			ReqMessageFullName:     mm.ReqMessageFullName,
			RspMessageFullName:     mm.RspMessageFullName,
			ClientStreaming:        mm.ClientStreaming,
			ServerStreaming:        mm.ServerStreaming,
			ReqFields:              reqFields,
			RspFields:              rspFields,
			DefaultReqJSON:         defReq,
			DefaultRspJSON:         defRsp,
			LatestRegressionStatus: methodRegStatus[ms.ShortName],
			GoldenSamples:          goldenSamples,
		})
	}

	// 同包同文件的其余 Enum 也纳入字典（便于查阅状态定义）
	for full, ed := range enumSymByFull {
		if ed.ProtoFile == svcSymbol.ProtoFile || strings.HasPrefix(full, svcSymbol.PackageName+".") {
			if _, exists := referencedEnums[full]; !exists {
				referencedEnums[full] = ed
			}
		}
	}

	enumsList := make([]EnumDocDTO, 0, len(referencedEnums))
	for _, ed := range referencedEnums {
		enumsList = append(enumsList, ed)
	}
	sort.Slice(enumsList, func(i, j int) bool {
		return enumsList[i].FullName < enumsList[j].FullName
	})

	refMsgsList := make([]MessageDocMeta, 0, len(referencedMsgs))
	for _, m := range referencedMsgs {
		refMsgsList = append(refMsgsList, m)
	}
	sort.Slice(refMsgsList, func(i, j int) bool {
		return refMsgsList[i].FullName < refMsgsList[j].FullName
	})

	lineage, lineageErr := resolveServiceLineageWithIndex(db, schema.ProductID, svcSymbol.FullName, sharedArchIdx)
	if lineageErr != nil && isCtxErr(lineageErr) {
		return nil, lineageErr
	}

	return &ProtoServiceDocDetailDTO{
		SchemaID:          schema.ID,
		SchemaName:        schema.Name,
		SchemaVersion:     schema.Version,
		SchemaCategory:    schema.Category,
		SourceType:        schema.SourceType,
		HasSourceInfo:     hasSourceInfo,
		PackageName:       svcSymbol.PackageName,
		ServiceName:       svcSymbol.FullName,
		ShortName:         svcSymbol.ShortName,
		ProtoFile:         svcSymbol.ProtoFile,
		SourceFileID:      resolveSourceFileID(svcSymbol.ProtoFile),
		StartLine:         svcSymbol.StartLine,
		EndLine:           svcSymbol.EndLine,
		FileComments:      svcMeta.FileComments,
		Summary:           svcSymbol.Summary,
		LeadingComments:   svcSymbol.LeadingComments,
		TrailingComments:  svcSymbol.TrailingComments,
		IsDeprecated:      svcSymbol.IsDeprecated,
		DeprecationReason: svcSymbol.DeprecationReason,
		OwnerTag:          svcSymbol.OwnerTag,
		ErrorCodes:        svcErrs,
		Methods:           methods,
		Enums:             enumsList,
		ReferencedTypes:   refMsgsList,
		GoldenCoverage:    goldenCov,
		Lineage:           lineage,
	}, nil
}

// AggregateServiceGoldenCoverage 计算服务黄金覆盖率（默认 product_id=0）
func AggregateServiceGoldenCoverage(
	db *gorm.DB,
	serviceName string,
	totalMethods int,
) (*ServiceGoldenCoverageDTO, map[string]string, error) {
	return AggregateServiceGoldenCoverageForProduct(db, 0, serviceName, totalMethods)
}

// AggregateServiceGoldenCoverageForProduct 按 product_id 隔离计算服务黄金覆盖率与方法最近权威回归态
func AggregateServiceGoldenCoverageForProduct(
	db *gorm.DB,
	productID uint,
	serviceName string,
	totalMethods int,
) (*ServiceGoldenCoverageDTO, map[string]string, error) {
	methodStatus := make(map[string]string)
	cov := &ServiceGoldenCoverageDTO{
		TotalMethodCount: totalMethods,
	}
	if db == nil || strings.TrimSpace(serviceName) == "" {
		return cov, methodStatus, nil
	}
	if err := dbCtxErr(db); err != nil {
		return cov, methodStatus, err
	}

	type suiteAggRow struct {
		Operation string
		SuiteID   uint64
	}
	var suiteRows []suiteAggRow
	if err := db.Raw(`
		SELECT i.operation AS operation, i.suite_id AS suite_id
		FROM contract_golden_suite_items AS i
		JOIN contract_golden_suites AS s ON s.id = i.suite_id
		WHERE s.product_id = ? AND s.status = 'ACTIVE' AND i.service_name = ?
		GROUP BY i.operation, i.suite_id
	`, productID, serviceName).Scan(&suiteRows).Error; err != nil {
		return cov, methodStatus, err
	}
	coveredOps := make(map[string]struct{})
	activeSuites := make(map[uint64]struct{})
	for _, r := range suiteRows {
		if r.Operation != "" {
			coveredOps[r.Operation] = struct{}{}
		}
		if r.SuiteID > 0 {
			activeSuites[r.SuiteID] = struct{}{}
		}
	}
	cov.CoveredMethodCount = len(coveredOps)
	cov.ActiveSuiteCount = len(activeSuites)

	if err := dbCtxErr(db); err != nil {
		return cov, methodStatus, err
	}
	type replayAggRow struct {
		Operation    string
		TaskID       uint64
		ResultStatus string
		CreatedAt    time.Time
	}
	var replayRows []replayAggRow
	if err := db.Raw(`
		SELECT DISTINCT ON (ri.operation)
		       ri.operation AS operation,
		       t.id AS task_id,
		       ri.result_status AS result_status,
		       t.created_at AS created_at
		FROM contract_replay_items AS ri
		JOIN contract_replay_tasks AS t ON t.id = ri.task_id
		WHERE t.product_id = ?
		  AND ri.service_name = ?
		  AND t.trigger_source IN ('GOLDEN_SUITE', 'CI_GATE')
		  AND t.result_status <> ''
		  AND t.lifecycle_state <> 'CANCELLED'
		ORDER BY ri.operation, t.created_at DESC, t.id DESC, CASE WHEN ri.result_status <> 'PASS' THEN 0 ELSE 1 END, ri.id DESC
	`, productID, serviceName).Scan(&replayRows).Error; err != nil {
		return cov, methodStatus, err
	}

	var latestAt *time.Time
	var latestTaskID uint64
	latestStatus := ""
	for _, r := range replayRows {
		if r.Operation != "" && r.ResultStatus != "" {
			methodStatus[r.Operation] = r.ResultStatus
		}
		isNewer := latestAt == nil ||
			r.CreatedAt.After(*latestAt) ||
			(r.CreatedAt.Equal(*latestAt) && r.TaskID > latestTaskID)
		if isNewer {
			tCopy := r.CreatedAt
			latestAt = &tCopy
			latestTaskID = r.TaskID
			latestStatus = r.ResultStatus
			continue
		}
		// 同一最新任务若包含非 PASS 项，最坏状态优先覆盖 PASS，避免误报绿灯
		if r.TaskID == latestTaskID && r.ResultStatus != "" && r.ResultStatus != models.ReplayResultPass {
			if latestStatus == "" || latestStatus == models.ReplayResultPass {
				latestStatus = r.ResultStatus
			}
		}
	}
	cov.LatestRegressionStatus = latestStatus
	cov.LatestRegressionAt = latestAt
	return cov, methodStatus, nil
}

func buildSourceFileIDResolver(db *gorm.DB, schema *models.ProtoSchema, syms []models.ProtoDocSymbol) (func(string) *uint64, error) {
	byExact := make(map[string]uint64)
	if db != nil && schema != nil {
		if err := dbCtxErr(db); err != nil {
			return nil, err
		}
		var files []models.ProtoFile
		q := db.Model(&models.ProtoFile{})
		switch {
		case schema.SourceBundleID != nil && *schema.SourceBundleID > 0:
			q = q.Where("bundle_id = ?", *schema.SourceBundleID)
		case schema.GitRepoID != nil && *schema.GitRepoID > 0:
			q = q.Where("git_repo_id = ?", *schema.GitRepoID)
		default:
			q = q.Where("target_schema_name = ?", schema.Name)
		}
		if err := q.Order("is_deleted ASC, id DESC").Find(&files).Error; err != nil {
			if isCtxErr(err) {
				return nil, err
			}
		} else {
			for _, f := range files {
				if f.FilePath != "" {
					if _, ok := byExact[f.FilePath]; !ok {
						byExact[f.FilePath] = f.ID
					}
				}
				if f.RepoFilePath != "" {
					if _, ok := byExact[f.RepoFilePath]; !ok {
						byExact[f.RepoFilePath] = f.ID
					}
				}
			}
		}
	}
	if len(byExact) == 0 && schema != nil && (schema.SourceBundleID == nil && schema.GitRepoID == nil) {
		if reconstructed, err := ReconstructProtoSources(schema, syms); err == nil {
			for _, rf := range reconstructed {
				if rf.FilePath != "" {
					byExact[rf.FilePath] = rf.FileID
				}
			}
		}
	}
	return func(protoFile string) *uint64 {
		trimmed := strings.TrimSpace(strings.TrimPrefix(protoFile, "/"))
		if trimmed == "" {
			return nil
		}
		if id, ok := byExact[trimmed]; ok && id > 0 {
			copyID := id
			return &copyID
		}
		return nil
	}, nil
}

func findMsgDescriptor(reg *protoregistry.Files, fullName string) protoreflect.MessageDescriptor {
	if reg == nil || fullName == "" {
		return nil
	}
	d, err := reg.FindDescriptorByName(protoreflect.FullName(strings.TrimPrefix(fullName, ".")))
	if err != nil {
		return nil
	}
	md, _ := d.(protoreflect.MessageDescriptor)
	return md
}

func resolveFieldsForMessage(
	fullName string,
	desc protoreflect.MessageDescriptor,
	stored map[string]MessageDocMeta,
) []FieldDocNode {
	if mm, ok := stored[fullName]; ok && len(mm.Fields) > 0 {
		return mm.Fields
	}
	if desc != nil {
		return ExtractMessageFieldTree(desc, nil, MaxDocFieldDepth)
	}
	return []FieldDocNode{}
}

func collectReferencedFromFields(
	fields []FieldDocNode,
	enumByFull map[string]EnumDocDTO,
	msgByFull map[string]MessageDocMeta,
	reg *protoregistry.Files,
	outEnums map[string]EnumDocDTO,
	outMsgs map[string]MessageDocMeta,
) {
	for _, f := range fields {
		if len(f.EnumValues) > 0 && f.TypeFullName != "" {
			if existing, ok := enumByFull[f.TypeFullName]; ok {
				outEnums[f.TypeFullName] = existing
			} else {
				var cmt string
				if reg != nil {
					if d, err := reg.FindDescriptorByName(protoreflect.FullName(f.TypeFullName)); err == nil {
						lm := lookupDescriptorLocation(d)
						cmt = combineLeadingTrailing(lm.Leading, lm.Trailing)
					}
				}
				outEnums[f.TypeFullName] = EnumDocDTO{
					FullName:  f.TypeFullName,
					ShortName: f.Type,
					ProtoFile: f.ProtoFile,
					Comment:   cmt,
					Values:    f.EnumValues,
				}
			}
		}
		if f.TypeFullName != "" {
			if mm, ok := msgByFull[f.TypeFullName]; ok {
				outMsgs[f.TypeFullName] = mm
			}
		}
		if len(f.Children) > 0 {
			collectReferencedFromFields(f.Children, enumByFull, msgByFull, reg, outEnums, outMsgs)
		}
	}
}

// ResolveServiceLineage 查询服务的 ADR-16 血缘（默认 product_id=0）
func ResolveServiceLineage(db *gorm.DB, serviceName string) ServiceContractLineageDTO {
	return ResolveServiceLineageForProduct(db, 0, serviceName)
}

// ResolveServiceLineageForProduct 按 product_id 隔离查询服务的 ADR-16 公共契约定义方、多实现模块及下游依赖消费方
func ResolveServiceLineageForProduct(db *gorm.DB, productID uint, serviceName string) ServiceContractLineageDTO {
	lineage, _ := resolveServiceLineageWithIndex(db, productID, serviceName, nil)
	return lineage
}

func resolveServiceLineageWithIndex(
	db *gorm.DB,
	productID uint,
	serviceName string,
	sharedArchIdx *protodocArchIndex,
) (ServiceContractLineageDTO, error) {
	lineage := ServiceContractLineageDTO{
		ClaimStatus:     "UNCLAIMED",
		Implementations: make([]ServiceImplementationDTO, 0),
		Consumers:       make([]ServiceConsumerDTO, 0),
	}
	if db == nil || serviceName == "" {
		return lineage, nil
	}
	if err := dbCtxErr(db); err != nil {
		return lineage, err
	}

	var contract models.ServiceContract
	hasContract := false
	if err := db.Where("product_id = ? AND service_name = ?", productID, serviceName).
		First(&contract).Error; err == nil {
		hasContract = true
	} else if !errors.Is(err, gorm.ErrRecordNotFound) && isCtxErr(err) {
		return lineage, err
	}

	if err := dbCtxErr(db); err != nil {
		return lineage, err
	}

	var impls []models.ModuleService
	q := db.Where("product_id = ?", productID)
	if hasContract {
		q = q.Where("contract_id = ? OR service_name = ? OR proto_service_name = ?", contract.ID, serviceName, serviceName)
	} else {
		q = q.Where("service_name = ? OR proto_service_name = ?", serviceName, serviceName)
	}
	if err := q.Order("impl_key ASC, id ASC").Find(&impls).Error; err != nil && isCtxErr(err) {
		return lineage, err
	}

	// 未认领服务（无契约且无实现）直接短路返回，跳过全量架构表查询
	if !hasContract && len(impls) == 0 {
		return lineage, nil
	}

	archIdx := sharedArchIdx
	if archIdx == nil {
		loaded, err := getCachedProtodocArchIndex(db, productID, true)
		if err != nil {
			return lineage, err
		}
		archIdx = loaded
	}

	if hasContract {
		lineage.ClaimStatus = "CONTRACT"
		mCode, mName, subID, subName, _, _ := archIdx.moduleMeta(contract.DefinerElementID)
		lineage.Definer = &ContractDefinerDTO{
			ContractID:      contract.ID,
			ServiceName:     contract.ServiceName,
			DefinerModuleID: uint64(contract.DefinerElementID),
			ModuleCode:      mCode,
			ModuleName:      mName,
			SubsystemID:     subID,
			SubsystemName:   subName,
			ProvideMode:     contract.ProvideMode,
			ImplKeyLabel:    contract.ImplKeyLabel,
		}
	}

	if len(impls) > 0 {
		for _, im := range impls {
			if im.ModuleElementID == nil || *im.ModuleElementID == 0 {
				continue
			}
			mCode, mName, subID, subName, procCode, ownerName := archIdx.moduleMeta(*im.ModuleElementID)
			dto := ServiceImplementationDTO{
				ServiceID:           im.ID,
				ModuleID:            uint64(*im.ModuleElementID),
				ModuleCode:          mCode,
				ModuleName:          mName,
				SubsystemID:         subID,
				SubsystemName:       subName,
				ArchProcessCode:     procCode,
				OwnerName:           ownerName,
				ImplKey:             im.ImplKey,
				InstanceName:        agentproto.ParseRuntimeServiceName(im.ServiceName).InstanceName,
				IsCustomServiceName: im.IsCustomServiceName,
				ServiceName:         im.ServiceName,
			}
			lineage.Implementations = append(lineage.Implementations, dto)
		}
		if !hasContract && len(lineage.Implementations) > 0 {
			lineage.ClaimStatus = "SINGLE_IMPL"
		}
	}

	serviceIDs := make([]uint64, 0, len(impls))
	for _, im := range impls {
		serviceIDs = append(serviceIDs, im.ID)
	}

	if hasContract || len(serviceIDs) > 0 {
		if err := dbCtxErr(db); err != nil {
			return lineage, err
		}
		var deps []models.ModuleDependency
		depQ := db.Model(&models.ModuleDependency{})
		switch {
		case hasContract && len(serviceIDs) > 0:
			depQ = depQ.Where("contract_id = ? OR service_id IN ?", contract.ID, serviceIDs)
		case hasContract:
			depQ = depQ.Where("contract_id = ?", contract.ID)
		default:
			depQ = depQ.Where("service_id IN ?", serviceIDs)
		}
		if err := depQ.Order("id ASC").Find(&deps).Error; err != nil {
			if isCtxErr(err) {
				return lineage, err
			}
		} else {
			seenMod := make(map[uint64]struct{})
			for _, dep := range deps {
				if dep.ConsumerElementID == 0 {
					continue
				}
				cModID := uint64(dep.ConsumerElementID)
				if _, ok := seenMod[cModID]; ok {
					continue
				}
				seenMod[cModID] = struct{}{}
				depType := "DEPEND"
				if dep.ContractID != nil {
					depType = "DISPATCH"
				}
				mCode, mName, subID, subName, procCode, _ := archIdx.moduleMeta(dep.ConsumerElementID)
				dto := ServiceConsumerDTO{
					ModuleID:        cModID,
					ModuleCode:      mCode,
					ModuleName:      mName,
					SubsystemID:     subID,
					SubsystemName:   subName,
					ArchProcessCode: procCode,
					DepType:         depType,
				}
				lineage.Consumers = append(lineage.Consumers, dto)
			}
		}
	}

	return lineage, nil
}

// ExportMarkdown 按 service_name / schema_id / subsystem_id 范围生成离线 Markdown 手册及安全文件名
func ExportMarkdown(db *gorm.DB, req ExportMarkdownRequest) (string, string, error) {
	if db == nil {
		return "", "", errors.New("db 不能为空")
	}
	if err := dbCtxErr(db); err != nil {
		return "", "", err
	}
	format := strings.ToLower(strings.TrimSpace(req.Format))
	if format != "" && format != "markdown" && format != "md" {
		return "", "", ErrInvalidExportFormat
	}
	trimmedSvc := strings.TrimSpace(req.ServiceName)
	if trimmedSvc == "" && req.SchemaID == nil && req.SubsystemID == nil {
		return "", "", ErrMissingExportScope
	}

	var details []*ProtoServiceDocDetailDTO
	var filenameBase string
	var title string

	if trimmedSvc != "" {
		detail, err := getServiceDocDetailForProduct(db, req.ProductID, trimmedSvc, req.SchemaID, nil)
		if err != nil {
			return "", "", err
		}
		details = append(details, detail)
		filenameBase = trimmedSvc
		title = trimmedSvc + " 接口参考手册"
	} else {
		tree, err := BuildDocTree(db, DocTreeQuery{
			ProductID:         req.ProductID,
			SchemaID:          req.SchemaID,
			SubsystemID:       req.SubsystemID,
			IncludeDeprecated: true,
		})
		if err != nil {
			return "", "", err
		}
		type targetSvc struct {
			name     string
			schemaID uint64
		}
		var targets []targetSvc
		walkTreeServices(tree.Items, func(node ProtoDocTreeNodeDTO) {
			if node.NodeType == "SERVICE" && node.ServiceName != "" && node.SchemaID != nil {
				targets = append(targets, targetSvc{name: node.ServiceName, schemaID: *node.SchemaID})
			}
		})
		if len(targets) == 0 {
			return "", "", ErrServiceDocNotFound
		}
		for _, tgt := range targets {
			if err := dbCtxErr(db); err != nil {
				return "", "", err
			}
			sid := tgt.schemaID
			d, err := getServiceDocDetailForProduct(db, req.ProductID, tgt.name, &sid, nil)
			if err != nil {
				if isCtxErr(err) {
					return "", "", err
				}
				continue
			}
			details = append(details, d)
		}
		if len(details) == 0 {
			return "", "", ErrServiceDocNotFound
		}
		if req.SchemaID != nil {
			filenameBase = details[0].SchemaName + "-docs"
			title = details[0].SchemaName + " 接口参考手册"
		} else {
			filenameBase = fmt.Sprintf("subsystem-%d-docs", *req.SubsystemID)
			title = "子系统接口参考手册"
		}
	}

	md := RenderServicesMarkdown(details, title)
	return sanitizeFilename(filenameBase) + ".md", md, nil
}

func walkTreeServices(nodes []ProtoDocTreeNodeDTO, visit func(ProtoDocTreeNodeDTO)) {
	for _, n := range nodes {
		visit(n)
		if len(n.Children) > 0 {
			walkTreeServices(n.Children, visit)
		}
	}
}

func sanitizeFilename(raw string) string {
	var b strings.Builder
	for _, r := range raw {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	res := strings.Trim(b.String(), ".-")
	if res == "" {
		return "proto-reference"
	}
	return res
}

// ReconstructProtoSources 在 M25 Git 原文库上线前，从 ProtoSchema 描述集与 SourceCodeInfo 确定性重构只读源码及行号锚点
func ReconstructProtoSources(schema *models.ProtoSchema, symbols []models.ProtoDocSymbol) ([]ReconstructedProtoFile, error) {
	if schema == nil || len(schema.DescriptorBytes) == 0 {
		return nil, errors.New("schema 或 DescriptorBytes 为空")
	}

	ownFiles, err := decoder.ExtractOwnFilesFromSchema(schema)
	if err != nil {
		return nil, err
	}

	symsByFile := make(map[string][]models.ProtoDocSymbol)
	for _, sym := range symbols {
		symsByFile[sym.ProtoFile] = append(symsByFile[sym.ProtoFile], sym)
	}

	out := make([]ReconstructedProtoFile, 0, len(ownFiles))
	for idx, fdProto := range ownFiles {
		locMap, hasInfo := buildLocationMap(fdProto)
		lines := make([]string, 0, 64)
		anchors := make([]ProtoSymbolAnchorDTO, 0)

		appendLine := func(line string) int {
			lines = append(lines, line)
			return len(lines)
		}
		padToLine := func(targetLine int) {
			if targetLine <= 1 {
				return
			}
			for len(lines)+1 < targetLine {
				lines = append(lines, "")
			}
		}

		syntax := fdProto.GetSyntax()
		if syntax == "" {
			syntax = "proto3"
		}
		appendLine(fmt.Sprintf("syntax = %q;", syntax))
		if pkg := fdProto.GetPackage(); pkg != "" {
			appendLine(fmt.Sprintf("package %s;", pkg))
		}
		for _, dep := range fdProto.Dependency {
			appendLine(fmt.Sprintf("import %q;", dep))
		}

		writeCommentLines := func(comment string) {
			if comment == "" {
				return
			}
			for _, cl := range strings.Split(comment, "\n") {
				appendLine("// " + cl)
			}
		}

		// 查找 DB 中是否有匹配锚点（以符号表 StartLine 为优先参考）
		targetStartMap := make(map[string]int)
		for _, s := range symsByFile[fdProto.GetName()] {
			if s.StartLine > 0 {
				targetStartMap[s.SymbolKind+":"+s.FullName] = s.StartLine
			}
		}

		pkgName := fdProto.GetPackage()

		// 1. 顶层 Enum
		for eIdx, ed := range fdProto.EnumType {
			ePath := []int32{5, int32(eIdx)}
			lm := locMap[formatLocPath(ePath)]
			full := joinFullName(pkgName, ed.GetName())
			desired := targetStartMap[models.DocSymbolEnum+":"+full]
			if desired == 0 {
				desired = lm.StartLine
			}
			if desired > len(lines)+1 && lm.Leading != "" {
				commentLinesCount := len(strings.Split(lm.Leading, "\n"))
				padToLine(desired - commentLinesCount)
			} else if desired > len(lines)+1 {
				padToLine(desired)
			} else {
				appendLine("")
			}
			writeCommentLines(lm.Leading)
			startLn := appendLine(fmt.Sprintf("enum %s {", ed.GetName()))
			for vIdx, ev := range ed.Value {
				vLM := locMap[formatLocPath(appendLocPath(ePath, 2, int32(vIdx)))]
				writeCommentLines(vLM.Leading)
				line := fmt.Sprintf("  %s = %d;", ev.GetName(), ev.GetNumber())
				if ev.Options != nil && ev.Options.GetDeprecated() {
					line = fmt.Sprintf("  %s = %d [deprecated = true];", ev.GetName(), ev.GetNumber())
				}
				if vLM.Trailing != "" {
					line += " // " + strings.ReplaceAll(vLM.Trailing, "\n", " ")
				}
				appendLine(line)
			}
			endLn := appendLine("}")
			anchors = append(anchors, ProtoSymbolAnchorDTO{
				SymbolKind:     models.DocSymbolEnum,
				SymbolFullName: full,
				StartLine:      startLn,
				EndLine:        endLn,
			})
		}

		// 2. 顶层 Message
		for mIdx, md := range fdProto.MessageType {
			anchors = appendReconstructedMessage(&lines, appendLine, padToLine, writeCommentLines, locMap, targetStartMap, pkgName, "", md, []int32{4, int32(mIdx)}, anchors, 0)
		}

		// 3. Service 与 RPC Methods
		for sIdx, sd := range fdProto.Service {
			sPath := []int32{6, int32(sIdx)}
			sLM := locMap[formatLocPath(sPath)]
			svcFull := joinFullName(pkgName, sd.GetName())
			desired := targetStartMap[models.DocSymbolService+":"+svcFull]
			if desired == 0 {
				desired = sLM.StartLine
			}
			if desired > len(lines)+1 && sLM.Leading != "" {
				commentLinesCount := len(strings.Split(sLM.Leading, "\n"))
				padToLine(desired - commentLinesCount)
			} else if desired > len(lines)+1 {
				padToLine(desired)
			} else {
				appendLine("")
			}
			writeCommentLines(sLM.Leading)
			svcStart := appendLine(fmt.Sprintf("service %s {", sd.GetName()))
			for mIdx, md := range sd.Method {
				mLM := locMap[formatLocPath(appendLocPath(sPath, 2, int32(mIdx)))]
				mFull := svcFull + "." + md.GetName()
				mDesired := targetStartMap[models.DocSymbolMethod+":"+mFull]
				if mDesired == 0 {
					mDesired = mLM.StartLine
				}
				if mDesired > len(lines)+1 && mLM.Leading != "" {
					padToLine(mDesired - len(strings.Split(mLM.Leading, "\n")))
				} else if mDesired > len(lines)+1 {
					padToLine(mDesired)
				}
				for _, cl := range splitNonEmpty(mLM.Leading) {
					appendLine("  // " + cl)
				}
				inType := strings.TrimPrefix(md.GetInputType(), ".")
				outType := strings.TrimPrefix(md.GetOutputType(), ".")
				mStart := appendLine(fmt.Sprintf("  rpc %s(%s) returns (%s);", md.GetName(), inType, outType))
				anchors = append(anchors, ProtoSymbolAnchorDTO{
					SymbolKind:     models.DocSymbolMethod,
					SymbolFullName: mFull,
					StartLine:      mStart,
					EndLine:        mStart,
				})
			}
			svcEnd := appendLine("}")
			anchors = append(anchors, ProtoSymbolAnchorDTO{
				SymbolKind:     models.DocSymbolService,
				SymbolFullName: svcFull,
				StartLine:      svcStart,
				EndLine:        svcEnd,
			})
		}

		fileID := schema.ID*1000 + uint64(idx+1)
		out = append(out, ReconstructedProtoFile{
			FileID:        fileID,
			SchemaID:      schema.ID,
			SchemaName:    schema.Name,
			SchemaVersion: schema.Version,
			FilePath:      fdProto.GetName(),
			PackageName:   fdProto.GetPackage(),
			Content:       strings.Join(lines, "\n") + "\n",
			LineCount:     len(lines),
			HasSourceInfo: hasInfo,
			SourceOrigin:  "DESCRIPTOR_RECONSTRUCTED",
			SymbolAnchors: anchors,
		})
	}

	sort.Slice(out, func(i, j int) bool {
		return out[i].FilePath < out[j].FilePath
	})
	return out, nil
}

func appendReconstructedMessage(
	lines *[]string,
	appendLine func(string) int,
	padToLine func(int),
	writeCommentLines func(string),
	locMap map[string]locMeta,
	targetStartMap map[string]int,
	pkgName, parentFull string,
	md *descriptorpb.DescriptorProto,
	msgPath []int32,
	anchors []ProtoSymbolAnchorDTO,
	indentLevel int,
) []ProtoSymbolAnchorDTO {
	if md == nil || (md.Options != nil && md.Options.GetMapEntry()) {
		return anchors
	}
	indent := strings.Repeat("  ", indentLevel)
	prefix := pkgName
	if parentFull != "" {
		prefix = parentFull
	}
	full := joinFullName(prefix, md.GetName())
	lm := locMap[formatLocPath(msgPath)]

	if indentLevel == 0 {
		desired := targetStartMap[models.DocSymbolMessage+":"+full]
		if desired == 0 {
			desired = lm.StartLine
		}
		if desired > len(*lines)+1 && lm.Leading != "" {
			padToLine(desired - len(strings.Split(lm.Leading, "\n")))
		} else if desired > len(*lines)+1 {
			padToLine(desired)
		} else {
			appendLine("")
		}
	}

	for _, cl := range splitNonEmpty(lm.Leading) {
		appendLine(indent + "// " + cl)
	}
	msgStart := appendLine(fmt.Sprintf("%smessage %s {", indent, md.GetName()))

	for nIdx, nested := range md.NestedType {
		anchors = appendReconstructedMessage(
			lines, appendLine, padToLine, writeCommentLines, locMap, targetStartMap,
			pkgName, full, nested, appendLocPath(msgPath, 3, int32(nIdx)), anchors, indentLevel+1,
		)
	}

	for fIdx, f := range md.Field {
		fLM := locMap[formatLocPath(appendLocPath(msgPath, 2, int32(fIdx)))]
		for _, cl := range splitNonEmpty(fLM.Leading) {
			appendLine(indent + "  // " + cl)
		}
		labelPrefix := ""
		if f.GetLabel() == descriptorpb.FieldDescriptorProto_LABEL_REPEATED {
			labelPrefix = "repeated "
		}
		fType := strings.TrimPrefix(strings.ToLower(strings.TrimPrefix(f.GetType().String(), "TYPE_")), ".")
		if f.GetTypeName() != "" {
			fType = strings.TrimPrefix(f.GetTypeName(), ".")
		}
		line := fmt.Sprintf("%s  %s%s %s = %d;", indent, labelPrefix, fType, f.GetName(), f.GetNumber())
		if fLM.Trailing != "" {
			line += " // " + strings.ReplaceAll(fLM.Trailing, "\n", " ")
		}
		appendLine(line)
	}

	msgEnd := appendLine(indent + "}")
	anchors = append(anchors, ProtoSymbolAnchorDTO{
		SymbolKind:     models.DocSymbolMessage,
		SymbolFullName: full,
		StartLine:      msgStart,
		EndLine:        msgEnd,
	})
	return anchors
}

func splitNonEmpty(s string) []string {
	if s == "" {
		return nil
	}
	var out []string
	for _, line := range strings.Split(s, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func hasSchemaExternalImports(schema *models.ProtoSchema) bool {
	if schema == nil {
		return false
	}
	raw := strings.TrimSpace(string(schema.ExternalImports))
	return raw != "" && raw != "null" && raw != "[]"
}

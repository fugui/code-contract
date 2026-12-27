package protodoc

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"code-contract/internal/server/topology/archsnap"
	"code-contract/models"

	"gorm.io/gorm"
)

// LedgerError 表示 Schema 台账查询/更新服务层携带 HTTP 状态码的错误。
type LedgerError struct {
	Status  int
	Message string
}

func (e *LedgerError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

func newLedgerError(status int, msg string) *LedgerError {
	return &LedgerError{Status: status, Message: msg}
}

// ResolvedSchemaDependencyDTO 动态解析出的依赖状态契约。
type ResolvedSchemaDependencyDTO struct {
	SchemaID      *uint64  `json:"schema_id,omitempty"`
	SchemaName    string   `json:"schema_name"`
	Version       *int     `json:"version,omitempty"`
	Category      string   `json:"category,omitempty"`
	MatchedProtos []string `json:"matched_protos"`
	Status        string   `json:"status"` // READY | MISSING
}

// ProtoSchemaLedgerItemDTO 描述集文件资产台账项 DTO。
type ProtoSchemaLedgerItemDTO struct {
	ID                   uint64                        `json:"id"`
	Name                 string                        `json:"name"`
	Version              int                           `json:"version"`
	VersionTag           string                        `json:"version_tag"`
	Category             string                        `json:"category"`
	SourceType           string                        `json:"source_type"`
	GitRepoID            *uint64                       `json:"git_repo_id,omitempty"`
	SourceBundleID       *uint64                       `json:"source_bundle_id,omitempty"`
	SourceCommitSHA      string                        `json:"source_commit_sha,omitempty"`
	SourceMRIID          *int                          `json:"source_mr_iid,omitempty"`
	FileName             string                        `json:"file_name"`
	FileSHA256           string                        `json:"file_sha256"`
	FileSize             int                           `json:"file_size"`
	IsActive             bool                          `json:"is_active"`
	ProtoFileCount       int                           `json:"proto_file_count"`
	ServiceCount         int                           `json:"service_count"`
	OperationCount       int                           `json:"operation_count"`
	ProtoFiles           []string                      `json:"proto_files"`
	ExternalImports      []string                      `json:"external_imports"`
	Description          string                        `json:"description"`
	CreatedBy            uint                          `json:"created_by"`
	CreatedByName        string                        `json:"created_by_name,omitempty"`
	CreatedAt            time.Time                     `json:"created_at"`
	UpdatedAt            time.Time                     `json:"updated_at"`
	VersionCount         int                           `json:"version_count"`
	LatestVersion        int                           `json:"latest_version"`
	ActiveVersion        *int                          `json:"active_version,omitempty"`
	ClaimedServiceCount  int                           `json:"claimed_service_count"`
	ClaimedRatio         float64                       `json:"claimed_ratio"`
	ResolvedDependencies []ResolvedSchemaDependencyDTO `json:"resolved_dependencies"`
}

// ProtoPoolSummaryDTO 全局单一生效池统计摘要。
type ProtoPoolSummaryDTO struct {
	ActiveSchemaCount    int     `json:"active_schema_count"`
	ActiveBaseLibCount   int     `json:"active_base_lib_count"`
	ActiveServiceCount   int     `json:"active_service_count"`
	ActiveOperationCount int     `json:"active_operation_count"`
	ClaimedServiceCount  int     `json:"claimed_service_count"`
	OrphanServiceCount   int     `json:"orphan_service_count"`
	ClaimedRatio         float64 `json:"claimed_ratio"`
	UnresolvedDepCount   int     `json:"unresolved_dep_count"`
}

// ProtoGraphNodeDTO 描述集依赖图节点 DTO。
type ProtoGraphNodeDTO struct {
	ID             uint64  `json:"id"`
	Name           string  `json:"name"`
	Version        int     `json:"version"`
	Category       string  `json:"category"`
	SourceType     string  `json:"source_type"`
	GitRepoID      *uint64 `json:"git_repo_id,omitempty"`
	ProtoFileCount int     `json:"proto_file_count"`
	ServiceCount   int     `json:"service_count"`
	OperationCount int     `json:"operation_count"`
	IsActive       bool    `json:"is_active"`
}

// ProtoGraphEdgeDTO 描述集依赖图边 DTO。
type ProtoGraphEdgeDTO struct {
	FromSchemaID  uint64   `json:"from_schema_id"`
	ToSchemaID    uint64   `json:"to_schema_id"`
	MatchedProtos []string `json:"matched_protos"`
}

// ProtoDependenciesGraphResult 描述集依赖拓扑图结果。
type ProtoDependenciesGraphResult struct {
	PoolSummary ProtoPoolSummaryDTO `json:"pool_summary"`
	Nodes       []ProtoGraphNodeDTO `json:"nodes"`
	Edges       []ProtoGraphEdgeDTO `json:"edges"`
}

// ServiceContractGroupDTO 服务级聚合契约目录项。
type ServiceContractGroupDTO struct {
	ServiceName     string                  `json:"service_name"`
	ProtoFile       string                  `json:"proto_file"`
	ProtoPackage    string                  `json:"proto_package"`
	ProtoService    string                  `json:"proto_service"`
	SourceSchema    map[string]interface{}  `json:"source_schema"`
	ClaimedByModule *ClaimedModuleDTO       `json:"claimed_by_module,omitempty"`
	IsClaimed       bool                    `json:"is_claimed"`
	OperationCount  int                     `json:"operation_count"`
	UnaryCount      int                     `json:"unary_count"`
	StreamCount     int                     `json:"stream_count"`
	Operations      []models.ProtoOperation `json:"operations"`
}

// ClaimedModuleDTO 服务认领的架构模块详情。
type ClaimedModuleDTO struct {
	ModuleID      uint64 `json:"module_id"`
	ModuleName    string `json:"module_name"`
	SubsystemID   uint64 `json:"subsystem_id,omitempty"`
	SubsystemName string `json:"subsystem_name,omitempty"`
}

// ServiceSummaryItem 描述集内单服务聚合与认领摘要。
type ServiceSummaryItem struct {
	ServiceName          string  `json:"service_name"`
	ProtoFile            string  `json:"proto_file"`
	ProtoPackage         string  `json:"proto_package"`
	ProtoService         string  `json:"proto_service"`
	ClaimedModuleID      *uint64 `json:"claimed_module_id,omitempty"`
	ClaimedModuleName    string  `json:"claimed_module_name,omitempty"`
	ClaimedSubsystemName string  `json:"claimed_subsystem_name,omitempty"`
	IsClaimed            bool    `json:"is_claimed"`
	OperationCount       int     `json:"operation_count"`
	UnaryCount           int     `json:"unary_count"`
	StreamCount          int     `json:"stream_count"`
}

// ListProtoSchemasInput 分页查询描述集台账输入。
type ListProtoSchemasInput struct {
	ProductID      uint
	Page           int
	PageSize       int
	LatestOnly     bool
	Name           string
	Category       string
	SourceType     string
	GitRepoID      *uint64
	SourceBundleID *uint64
	ActiveOnly     bool
	Search         string
	SortBy         string
	SortDir        string
}

// ListProtoSchemasResult 分页查询描述集台账结果。
type ListProtoSchemasResult struct {
	Items       []ProtoSchemaLedgerItemDTO `json:"items"`
	Total       int64                      `json:"total"`
	Page        int                        `json:"page"`
	PageSize    int                        `json:"page_size"`
	PoolSummary ProtoPoolSummaryDTO        `json:"pool_summary"`
}

// UpdateProtoSchemaInput 更新描述集元数据输入。
type UpdateProtoSchemaInput struct {
	Category    *string
	VersionTag  *string
	Description *string
}

// ListProtoServicesInput 分页查询服务级聚合契约目录输入。
type ListProtoServicesInput struct {
	ProductID     uint
	Page          int
	PageSize      int
	SchemaID      *uint64
	ActiveOnly    bool
	Category      string
	ClaimedStatus string
	ServiceName   string
	Search        string
}

// ListProtoServicesResult 分页查询服务级聚合契约目录结果。
type ListProtoServicesResult struct {
	Items    []ServiceContractGroupDTO `json:"items"`
	Total    int64                     `json:"total"`
	Page     int                       `json:"page"`
	PageSize int                       `json:"page_size"`
}

// ListProtoOperationsInput 分页查询方法映射输入。
type ListProtoOperationsInput struct {
	ProductID   uint
	Page        int
	PageSize    int
	SchemaID    *uint64
	ActiveOnly  bool
	ServiceName string
	Operation   string
	Search      string
}

// ListProtoOperationsResult 分页查询方法映射结果。
type ListProtoOperationsResult struct {
	Items    []models.ProtoOperation `json:"items"`
	Total    int64                   `json:"total"`
	Page     int                     `json:"page"`
	PageSize int                     `json:"page_size"`
}

// ProtoSchemaSummaryResult 描述集聚合摘要结果。
type ProtoSchemaSummaryResult struct {
	Schema          models.ProtoSchema   `json:"schema"`
	ProtoFiles      []string             `json:"proto_files"`
	ServicesSummary []ServiceSummaryItem `json:"services_summary"`
	ClaimedRatio    float64              `json:"claimed_ratio"`
}

// DownloadProtoSchemaResult 下载描述集二进制结果。
type DownloadProtoSchemaResult struct {
	FileName string
	Data     []byte
}

func scopeProduct(db *gorm.DB, productID uint) *gorm.DB {
	return db.Where("product_id = ?", productID)
}

// BuildPoolSummary 计算当前产品生效池健康汇总。
func BuildPoolSummary(db *gorm.DB, productID uint) ProtoPoolSummaryDTO {
	var summary ProtoPoolSummaryDTO

	var activeSchemas []models.ProtoSchema
	_ = scopeProduct(db.Where("is_active = true"), productID).Find(&activeSchemas).Error
	summary.ActiveSchemaCount = len(activeSchemas)

	activeProtosSet := make(map[string]struct{})
	for _, s := range activeSchemas {
		if s.Category == models.ProtoCategoryBaseLib {
			summary.ActiveBaseLibCount++
		}
		var protos []string
		if len(s.ProtoFiles) > 0 {
			_ = json.Unmarshal(s.ProtoFiles, &protos)
			for _, p := range protos {
				activeProtosSet[p] = struct{}{}
			}
		}
	}

	unresolvedSet := make(map[string]struct{})
	for _, s := range activeSchemas {
		var exts []string
		if len(s.ExternalImports) > 0 {
			_ = json.Unmarshal(s.ExternalImports, &exts)
			for _, ext := range exts {
				if strings.HasPrefix(ext, "google/protobuf/") {
					continue
				}
				if _, ok := activeProtosSet[ext]; !ok {
					unresolvedSet[ext] = struct{}{}
				}
			}
		}
	}
	summary.UnresolvedDepCount = len(unresolvedSet)

	var activeOps []models.ProtoOperation
	if len(activeSchemas) > 0 {
		activeSchemaIDs := make([]uint64, 0, len(activeSchemas))
		for _, s := range activeSchemas {
			activeSchemaIDs = append(activeSchemaIDs, s.ID)
		}
		_ = db.Where("is_active = true AND schema_id IN ?", activeSchemaIDs).Find(&activeOps).Error
	}
	summary.ActiveOperationCount = len(activeOps)

	svcMap := make(map[string]struct{})
	for _, op := range activeOps {
		svcMap[op.ServiceName] = struct{}{}
	}
	summary.ActiveServiceCount = len(svcMap)

	if len(svcMap) > 0 {
		activeSvcNames := make([]string, 0, len(svcMap))
		for name := range svcMap {
			activeSvcNames = append(activeSvcNames, name)
		}
		var claimedRows []struct {
			ServiceName      string
			ProtoServiceName string
		}
		_ = scopeProduct(db.Model(&models.ModuleService{}), productID).
			Select("service_name, proto_service_name").
			Where("(service_name IN ? OR proto_service_name IN ?) AND module_element_id IS NOT NULL", activeSvcNames, activeSvcNames).
			Scan(&claimedRows).Error

		claimedSet := make(map[string]struct{}, len(claimedRows))
		for _, cr := range claimedRows {
			if _, ok := svcMap[cr.ServiceName]; ok {
				claimedSet[cr.ServiceName] = struct{}{}
			}
			if cr.ProtoServiceName != "" {
				if _, ok := svcMap[cr.ProtoServiceName]; ok {
					claimedSet[cr.ProtoServiceName] = struct{}{}
				}
			}
		}

		summary.ClaimedServiceCount = len(claimedSet)
		summary.OrphanServiceCount = summary.ActiveServiceCount - summary.ClaimedServiceCount
		summary.ClaimedRatio = float64(summary.ClaimedServiceCount) / float64(summary.ActiveServiceCount)
	}

	return summary
}

type activeProtoLookupEntry struct {
	schemaID   uint64
	schemaName string
	version    int
	category   string
}

func buildActiveProtoLookup(db *gorm.DB, productID uint) map[string]activeProtoLookupEntry {
	var allActiveSchemas []models.ProtoSchema
	_ = scopeProduct(db.Where("is_active = true"), productID).Find(&allActiveSchemas).Error

	activeProtosLookup := make(map[string]activeProtoLookupEntry)
	for _, as := range allActiveSchemas {
		var apList []string
		if len(as.ProtoFiles) > 0 {
			if err := json.Unmarshal(as.ProtoFiles, &apList); err == nil {
				for _, p := range apList {
					activeProtosLookup[p] = activeProtoLookupEntry{
						schemaID:   as.ID,
						schemaName: as.Name,
						version:    as.Version,
						category:   as.Category,
					}
				}
			}
		}
	}
	return activeProtosLookup
}

func resolveDependenciesWithLookup(externalImports []string, activeProtosLookup map[string]activeProtoLookupEntry) []ResolvedSchemaDependencyDTO {
	resolvedDeps := make([]ResolvedSchemaDependencyDTO, 0)
	for _, imp := range externalImports {
		if strings.HasPrefix(imp, "google/protobuf/") {
			continue
		}
		if match, ok := activeProtosLookup[imp]; ok {
			sid := match.schemaID
			ver := match.version
			resolvedDeps = append(resolvedDeps, ResolvedSchemaDependencyDTO{
				SchemaID:      &sid,
				SchemaName:    match.schemaName,
				Version:       &ver,
				Category:      match.category,
				MatchedProtos: []string{imp},
				Status:        "READY",
			})
		} else {
			resolvedDeps = append(resolvedDeps, ResolvedSchemaDependencyDTO{
				SchemaName:    imp,
				MatchedProtos: []string{imp},
				Status:        "MISSING",
			})
		}
	}
	return resolvedDeps
}

// ListProtoSchemas 分页查询并零 N+1 富化描述集资产台账与生效池摘要。
func ListProtoSchemas(db *gorm.DB, in ListProtoSchemasInput) (*ListProtoSchemasResult, error) {
	if in.Category != "" && in.Category != models.ProtoCategoryBaseLib && in.Category != models.ProtoCategoryBusiness && in.Category != models.ProtoCategoryGateway {
		return nil, newLedgerError(http.StatusBadRequest, "非法的 category 分类")
	}
	if in.SourceType != "" &&
		in.SourceType != models.ProtoSourceUploadPB &&
		in.SourceType != models.ProtoSourceOnlineCompile &&
		in.SourceType != models.ProtoSourceGitSync &&
		in.SourceType != models.ProtoSourceGitMRAuto {
		return nil, newLedgerError(http.StatusBadRequest, "非法的 source_type 来源类型")
	}

	sortByCol := "updated_at"
	switch in.SortBy {
	case "", "updated_at":
		sortByCol = "updated_at"
	case "created_at":
		sortByCol = "created_at"
	case "name":
		sortByCol = "name"
	case "file_size":
		sortByCol = "file_size"
	case "service_count":
		sortByCol = "service_count"
	case "operation_count":
		sortByCol = "operation_count"
	default:
		return nil, newLedgerError(http.StatusBadRequest, "非法的排序字段 sort_by，仅支持 updated_at, created_at, name, file_size, service_count, operation_count")
	}

	sortDir := strings.ToLower(strings.TrimSpace(in.SortDir))
	if sortDir != "asc" && sortDir != "desc" {
		sortDir = "desc"
	}

	poolSummary := BuildPoolSummary(db, in.ProductID)
	baseFilter := func(tx *gorm.DB) *gorm.DB {
		tx = scopeProduct(tx, in.ProductID)
		if in.Name != "" {
			tx = tx.Where("name = ?", in.Name)
		}
		if in.Category != "" {
			tx = tx.Where("category = ?", in.Category)
		}
		if in.SourceType != "" {
			tx = tx.Where("source_type = ?", in.SourceType)
		}
		if in.GitRepoID != nil {
			tx = tx.Where("git_repo_id = ?", *in.GitRepoID)
		}
		if in.SourceBundleID != nil {
			tx = tx.Where("source_bundle_id = ?", *in.SourceBundleID)
		}
		if in.ActiveOnly {
			tx = tx.Where("is_active = true")
		}
		if in.Search != "" {
			s := "%" + in.Search + "%"
			tx = tx.Where(
				"name ILIKE ? OR version_tag ILIKE ? OR file_name ILIKE ? OR source_commit_sha ILIKE ? OR proto_files::text ILIKE ? OR EXISTS (SELECT 1 FROM contract_proto_operations po WHERE po.schema_id = contract_proto_schemas.id AND po.service_name ILIKE ?)",
				s, s, s, s, s, s,
			)
		}
		return tx
	}

	var total int64
	var schemas []models.ProtoSchema
	if in.LatestOnly {
		countQuery := baseFilter(db.Model(&models.ProtoSchema{}))
		if err := countQuery.Select("COUNT(DISTINCT name)").Scan(&total).Error; err != nil {
			return nil, newLedgerError(http.StatusInternalServerError, "统计描述集台账失败")
		}
		if total == 0 {
			return &ListProtoSchemasResult{
				Items:       []ProtoSchemaLedgerItemDTO{},
				Total:       0,
				Page:        in.Page,
				PageSize:    in.PageSize,
				PoolSummary: poolSummary,
			}, nil
		}

		subQuery := baseFilter(db.Model(&models.ProtoSchema{})).
			Select("DISTINCT ON (name) id, name, is_active, version, updated_at, created_at, file_size, service_count, operation_count").
			Order("name ASC, is_active DESC, version DESC")

		var chosenIDs []uint64
		wrapQuery := db.Table("(?) AS chosen", subQuery).
			Order(fmt.Sprintf("%s %s, id DESC", sortByCol, sortDir)).
			Offset((in.Page - 1) * in.PageSize).Limit(in.PageSize)

		if err := wrapQuery.Pluck("id", &chosenIDs).Error; err != nil {
			return nil, newLedgerError(http.StatusInternalServerError, "查询描述集台账失败")
		}

		if len(chosenIDs) > 0 {
			var fetched []models.ProtoSchema
			_ = db.Model(&models.ProtoSchema{}).Omit("descriptor_bytes").Where("id IN ?", chosenIDs).Find(&fetched).Error
			fetchedMap := make(map[uint64]models.ProtoSchema, len(fetched))
			for _, item := range fetched {
				fetchedMap[item.ID] = item
			}
			for _, id := range chosenIDs {
				if item, ok := fetchedMap[id]; ok {
					schemas = append(schemas, item)
				}
			}
		}
	} else {
		query := baseFilter(db.Model(&models.ProtoSchema{})).Omit("descriptor_bytes")
		countQuery := query.Session(&gorm.Session{})
		if err := countQuery.Count(&total).Error; err != nil {
			return nil, newLedgerError(http.StatusInternalServerError, "统计描述集失败")
		}
		offset := (in.Page - 1) * in.PageSize
		if err := query.Order(fmt.Sprintf("%s %s, id DESC", sortByCol, sortDir)).
			Offset(offset).Limit(in.PageSize).Find(&schemas).Error; err != nil {
			return nil, newLedgerError(http.StatusInternalServerError, "查询描述集失败")
		}
	}

	namesSet := make(map[string]struct{})
	userIDsSet := make(map[uint]struct{})
	schemaIDs := make([]uint64, 0, len(schemas))
	for _, s := range schemas {
		namesSet[s.Name] = struct{}{}
		if s.CreatedBy > 0 {
			userIDsSet[s.CreatedBy] = struct{}{}
		}
		schemaIDs = append(schemaIDs, s.ID)
	}

	names := make([]string, 0, len(namesSet))
	for n := range namesSet {
		names = append(names, n)
	}
	userIDs := make([]uint, 0, len(userIDsSet))
	for uid := range userIDsSet {
		userIDs = append(userIDs, uid)
	}

	type nameStats struct {
		Name     string
		VerCount int
		MaxVer   int
		ActVer   *int
	}
	nameStatsMap := make(map[string]nameStats)
	if len(names) > 0 {
		var stats []nameStats
		_ = scopeProduct(db.Model(&models.ProtoSchema{}), in.ProductID).
			Select("name, COUNT(*) AS ver_count, MAX(version) AS max_ver, MAX(CASE WHEN is_active THEN version ELSE NULL END) AS act_ver").
			Where("name IN ?", names).
			Group("name").Scan(&stats).Error
		for _, st := range stats {
			nameStatsMap[st.Name] = st
		}
	}

	userMap := make(map[uint]string)
	if len(userIDs) > 0 {
		var users []models.User
		_ = db.Where("id IN ?", userIDs).Find(&users).Error
		for _, u := range users {
			userMap[u.ID] = u.Name
			if userMap[u.ID] == "" {
				userMap[u.ID] = u.Username
			}
		}
	}

	claimedRatioMap := make(map[uint64]float64)
	claimedCountMap := make(map[uint64]int)
	if len(schemaIDs) > 0 {
		type opSvc struct {
			SchemaID    uint64
			ServiceName string
		}
		var opSvcs []opSvc
		_ = db.Model(&models.ProtoOperation{}).
			Select("DISTINCT schema_id, service_name").
			Where("schema_id IN ?", schemaIDs).
			Scan(&opSvcs).Error

		schemaSvcNames := make(map[uint64][]string)
		allSvcNamesMap := make(map[string]struct{})
		for _, item := range opSvcs {
			schemaSvcNames[item.SchemaID] = append(schemaSvcNames[item.SchemaID], item.ServiceName)
			allSvcNamesMap[item.ServiceName] = struct{}{}
		}

		allSvcNames := make([]string, 0, len(allSvcNamesMap))
		for s := range allSvcNamesMap {
			allSvcNames = append(allSvcNames, s)
		}

		claimedSvcSet := make(map[string]struct{})
		if len(allSvcNames) > 0 {
			var claimedRows []struct {
				ServiceName      string
				ProtoServiceName string
			}
			_ = scopeProduct(db.Model(&models.ModuleService{}), in.ProductID).
				Select("service_name, proto_service_name").
				Where("(service_name IN ? OR proto_service_name IN ?) AND module_element_id IS NOT NULL", allSvcNames, allSvcNames).
				Scan(&claimedRows).Error
			for _, cr := range claimedRows {
				if cr.ServiceName != "" {
					claimedSvcSet[cr.ServiceName] = struct{}{}
				}
				if cr.ProtoServiceName != "" {
					claimedSvcSet[cr.ProtoServiceName] = struct{}{}
				}
			}
		}

		for sid, svcList := range schemaSvcNames {
			if len(svcList) == 0 {
				continue
			}
			claimed := 0
			for _, sn := range svcList {
				if _, ok := claimedSvcSet[sn]; ok {
					claimed++
				}
			}
			claimedCountMap[sid] = claimed
			claimedRatioMap[sid] = float64(claimed) / float64(len(svcList))
		}
	}

	activeProtosLookup := buildActiveProtoLookup(db, in.ProductID)

	items := make([]ProtoSchemaLedgerItemDTO, 0, len(schemas))
	for _, s := range schemas {
		var protoFiles []string
		if len(s.ProtoFiles) > 0 {
			if err := json.Unmarshal(s.ProtoFiles, &protoFiles); err != nil {
				protoFiles = []string{}
			}
		}
		if protoFiles == nil {
			protoFiles = []string{}
		}

		var externalImports []string
		if len(s.ExternalImports) > 0 {
			if err := json.Unmarshal(s.ExternalImports, &externalImports); err != nil {
				externalImports = []string{}
			}
		}
		if externalImports == nil {
			externalImports = []string{}
		}

		resolvedDeps := resolveDependenciesWithLookup(externalImports, activeProtosLookup)
		st := nameStatsMap[s.Name]
		srcType := s.SourceType
		if srcType == "" {
			srcType = models.ProtoSourceUploadPB
		}

		items = append(items, ProtoSchemaLedgerItemDTO{
			ID:                   s.ID,
			Name:                 s.Name,
			Version:              s.Version,
			VersionTag:           s.VersionTag,
			Category:             s.Category,
			SourceType:           srcType,
			GitRepoID:            s.GitRepoID,
			SourceBundleID:       s.SourceBundleID,
			SourceCommitSHA:      s.SourceCommitSHA,
			SourceMRIID:          s.SourceMRIID,
			FileName:             s.FileName,
			FileSHA256:           s.FileSHA256,
			FileSize:             s.FileSize,
			IsActive:             s.IsActive,
			ProtoFileCount:       s.ProtoFileCount,
			ServiceCount:         s.ServiceCount,
			OperationCount:       s.OperationCount,
			ProtoFiles:           protoFiles,
			ExternalImports:      externalImports,
			Description:          s.Description,
			CreatedBy:            s.CreatedBy,
			CreatedByName:        userMap[s.CreatedBy],
			CreatedAt:            s.CreatedAt,
			UpdatedAt:            s.UpdatedAt,
			VersionCount:         st.VerCount,
			LatestVersion:        st.MaxVer,
			ActiveVersion:        st.ActVer,
			ClaimedServiceCount:  claimedCountMap[s.ID],
			ClaimedRatio:         claimedRatioMap[s.ID],
			ResolvedDependencies: resolvedDeps,
		})
	}

	return &ListProtoSchemasResult{
		Items:       items,
		Total:       total,
		Page:        in.Page,
		PageSize:    in.PageSize,
		PoolSummary: poolSummary,
	}, nil
}

// UpdateProtoSchema 更新描述集版本元数据并失效文档缓存。
func UpdateProtoSchema(db *gorm.DB, productID uint, schemaID uint64, in UpdateProtoSchemaInput) (models.ProtoSchema, models.ProtoSchema, error) {
	if in.Category != nil {
		cat := strings.TrimSpace(*in.Category)
		if cat != models.ProtoCategoryBaseLib && cat != models.ProtoCategoryBusiness && cat != models.ProtoCategoryGateway {
			return models.ProtoSchema{}, models.ProtoSchema{}, newLedgerError(http.StatusBadRequest, "非法的 category 分类，仅支持 BASE_LIB, BUSINESS, GATEWAY")
		}
	}

	var schema models.ProtoSchema
	if err := scopeProduct(db, productID).First(&schema, schemaID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return schema, schema, newLedgerError(http.StatusNotFound, "描述集版本不存在")
		}
		return schema, schema, newLedgerError(http.StatusInternalServerError, err.Error())
	}

	before := schema
	updates := make(map[string]interface{})
	if in.Category != nil {
		updates["category"] = strings.TrimSpace(*in.Category)
		schema.Category = updates["category"].(string)
	}
	if in.VersionTag != nil {
		updates["version_tag"] = strings.TrimSpace(*in.VersionTag)
		schema.VersionTag = updates["version_tag"].(string)
	}
	if in.Description != nil {
		updates["description"] = strings.TrimSpace(*in.Description)
		schema.Description = updates["description"].(string)
	}

	if len(updates) > 0 {
		if err := db.Model(&schema).Updates(updates).Error; err != nil {
			return before, schema, newLedgerError(http.StatusInternalServerError, "更新描述集元数据失败")
		}
		InvalidateDocCacheForProduct(db, productID)
	}
	return before, schema, nil
}

// GetProtoDependenciesGraph 构建产品描述集之间的 import 依赖拓扑图。
func GetProtoDependenciesGraph(db *gorm.DB, productID uint, activeOnly bool) *ProtoDependenciesGraphResult {
	var schemas []models.ProtoSchema
	q := scopeProduct(db.Model(&models.ProtoSchema{}).Omit("descriptor_bytes"), productID)
	if activeOnly {
		q = q.Where("is_active = true")
	}
	_ = q.Order("id ASC").Find(&schemas).Error

	nodes := make([]ProtoGraphNodeDTO, 0, len(schemas))
	protoToSchemaID := make(map[string]uint64)
	for _, s := range schemas {
		srcType := s.SourceType
		if srcType == "" {
			srcType = models.ProtoSourceUploadPB
		}
		nodes = append(nodes, ProtoGraphNodeDTO{
			ID:             s.ID,
			Name:           s.Name,
			Version:        s.Version,
			Category:       s.Category,
			SourceType:     srcType,
			GitRepoID:      s.GitRepoID,
			ProtoFileCount: s.ProtoFileCount,
			ServiceCount:   s.ServiceCount,
			OperationCount: s.OperationCount,
			IsActive:       s.IsActive,
		})

		var protos []string
		if len(s.ProtoFiles) > 0 {
			_ = json.Unmarshal(s.ProtoFiles, &protos)
			for _, p := range protos {
				protoToSchemaID[p] = s.ID
			}
		}
	}

	edgesMap := make(map[string]*ProtoGraphEdgeDTO)
	for _, s := range schemas {
		var exts []string
		if len(s.ExternalImports) > 0 {
			_ = json.Unmarshal(s.ExternalImports, &exts)
			for _, ext := range exts {
				if targetID, ok := protoToSchemaID[ext]; ok && targetID != s.ID {
					key := fmt.Sprintf("%d->%d", s.ID, targetID)
					if edge, exists := edgesMap[key]; exists {
						edge.MatchedProtos = append(edge.MatchedProtos, ext)
					} else {
						edgesMap[key] = &ProtoGraphEdgeDTO{
							FromSchemaID:  s.ID,
							ToSchemaID:    targetID,
							MatchedProtos: []string{ext},
						}
					}
				}
			}
		}
	}

	edges := make([]ProtoGraphEdgeDTO, 0, len(edgesMap))
	for _, e := range edgesMap {
		edges = append(edges, *e)
	}

	return &ProtoDependenciesGraphResult{
		PoolSummary: BuildPoolSummary(db, productID),
		Nodes:       nodes,
		Edges:       edges,
	}
}

// LoadProtoSchemaDownload 加载描述集二进制文件并净化下载文件名。
func LoadProtoSchemaDownload(db *gorm.DB, productID uint, schemaID uint64) (*DownloadProtoSchemaResult, error) {
	var schema models.ProtoSchema
	if err := scopeProduct(db, productID).First(&schema, schemaID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, newLedgerError(http.StatusNotFound, "描述集不存在")
		}
		return nil, newLedgerError(http.StatusInternalServerError, "查询描述集失败")
	}

	fileName := schema.FileName
	if fileName == "" {
		fileName = fmt.Sprintf("%s_v%d.pb", schema.Name, schema.Version)
	}
	cleanFileName := filepath.Base(fileName)
	cleanFileName = strings.ReplaceAll(cleanFileName, "\"", "")
	cleanFileName = strings.ReplaceAll(cleanFileName, "\\", "")
	cleanFileName = strings.ReplaceAll(cleanFileName, "\r", "")
	cleanFileName = strings.ReplaceAll(cleanFileName, "\n", "")

	return &DownloadProtoSchemaResult{
		FileName: cleanFileName,
		Data:     schema.DescriptorBytes,
	}, nil
}

// ListProtoServices 按 Service 组级稳定分页查询契约目录树及认领状态。
func ListProtoServices(db *gorm.DB, in ListProtoServicesInput) (*ListProtoServicesResult, error) {
	baseQuery := db.Table("contract_proto_operations AS po").
		Joins("JOIN contract_proto_schemas AS ps ON ps.id = po.schema_id").
		Where("ps.product_id = ?", in.ProductID)

	if in.SchemaID != nil {
		baseQuery = baseQuery.Where("po.schema_id = ?", *in.SchemaID)
	}
	if in.ActiveOnly {
		baseQuery = baseQuery.Where("ps.is_active = true AND po.is_active = true")
	}
	if in.Category != "" {
		baseQuery = baseQuery.Where("ps.category = ?", in.Category)
	}
	if in.ServiceName != "" {
		baseQuery = baseQuery.Where("po.service_name = ?", in.ServiceName)
	}
	if in.Search != "" {
		s := "%" + in.Search + "%"
		baseQuery = baseQuery.Where("po.service_name ILIKE ? OR po.operation ILIKE ? OR po.req_message_full_name ILIKE ? OR po.rsp_message_full_name ILIKE ? OR po.proto_file ILIKE ?", s, s, s, s, s)
	}
	if in.ClaimedStatus == "CLAIMED" {
		baseQuery = baseQuery.Where("EXISTS (SELECT 1 FROM contract_module_services ms WHERE ms.product_id = ? AND ms.module_element_id IS NOT NULL AND (ms.service_name = po.service_name OR ms.proto_service_name = po.service_name))", in.ProductID)
	} else if in.ClaimedStatus == "UNCLAIMED" {
		baseQuery = baseQuery.Where("NOT EXISTS (SELECT 1 FROM contract_module_services ms WHERE ms.product_id = ? AND ms.module_element_id IS NOT NULL AND (ms.service_name = po.service_name OR ms.proto_service_name = po.service_name))", in.ProductID)
	}

	var total int64
	if err := baseQuery.Session(&gorm.Session{}).Select("COUNT(DISTINCT po.service_name)").Scan(&total).Error; err != nil {
		return nil, newLedgerError(http.StatusInternalServerError, "统计服务目录失败")
	}
	if total == 0 {
		return &ListProtoServicesResult{
			Items:    []ServiceContractGroupDTO{},
			Total:    0,
			Page:     in.Page,
			PageSize: in.PageSize,
		}, nil
	}

	offset := (in.Page - 1) * in.PageSize
	var pageServices []string
	if err := baseQuery.Session(&gorm.Session{}).Select("po.service_name").
		Group("po.service_name").
		Order("po.service_name ASC").
		Offset(offset).Limit(in.PageSize).
		Pluck("po.service_name", &pageServices).Error; err != nil {
		return nil, newLedgerError(http.StatusInternalServerError, "分页查询服务目录失败")
	}
	if len(pageServices) == 0 {
		return &ListProtoServicesResult{
			Items:    []ServiceContractGroupDTO{},
			Total:    total,
			Page:     in.Page,
			PageSize: in.PageSize,
		}, nil
	}

	opsQuery := db.Model(&models.ProtoOperation{}).
		Preload("Schema").
		Where("service_name IN ? AND EXISTS (SELECT 1 FROM contract_proto_schemas ps WHERE ps.id = contract_proto_operations.schema_id AND ps.product_id = ?)", pageServices, in.ProductID)
	if in.SchemaID != nil {
		opsQuery = opsQuery.Where("schema_id = ?", *in.SchemaID)
	}
	if in.ActiveOnly {
		opsQuery = opsQuery.Where("is_active = true")
	}

	var allOps []models.ProtoOperation
	if err := opsQuery.Order("service_name ASC, operation ASC").Find(&allOps).Error; err != nil {
		return nil, newLedgerError(http.StatusInternalServerError, "获取服务方法明细失败")
	}

	var moduleSvcs []models.ModuleService
	_ = scopeProduct(db, in.ProductID).
		Where("(service_name IN ? OR proto_service_name IN ?) AND module_element_id IS NOT NULL", pageServices, pageServices).
		Order("id ASC").
		Find(&moduleSvcs).Error
	archSnap, _ := archsnap.LoadProductArchSnapshot(db, in.ProductID)
	claimedMap := make(map[string]*ClaimedModuleDTO)
	for _, ms := range moduleSvcs {
		if ms.ModuleElementID != nil && *ms.ModuleElementID > 0 {
			dto := &ClaimedModuleDTO{
				ModuleID: uint64(*ms.ModuleElementID),
			}
			if archSnap != nil {
				if summary := archSnap.ModuleSummary(*ms.ModuleElementID); summary != nil {
					dto.ModuleName = summary.Name
					dto.SubsystemID = uint64(summary.SubsystemID)
					dto.SubsystemName = summary.SubsystemName
				}
			}
			if ms.ServiceName != "" {
				if _, exists := claimedMap[ms.ServiceName]; !exists {
					claimedMap[ms.ServiceName] = dto
				}
			}
			if protoSvc := strings.TrimSpace(ms.ProtoServiceName); protoSvc != "" {
				if _, exists := claimedMap[protoSvc]; !exists {
					claimedMap[protoSvc] = dto
				}
			}
		}
	}

	svcOpsMap := make(map[string][]models.ProtoOperation)
	for _, op := range allOps {
		svcOpsMap[op.ServiceName] = append(svcOpsMap[op.ServiceName], op)
	}

	items := make([]ServiceContractGroupDTO, 0, len(pageServices))
	for _, sName := range pageServices {
		opsList := svcOpsMap[sName]
		if len(opsList) == 0 {
			continue
		}
		first := opsList[0]
		var sourceSchema map[string]interface{}
		if first.Schema != nil {
			sourceSchema = map[string]interface{}{
				"id":        first.Schema.ID,
				"name":      first.Schema.Name,
				"version":   first.Schema.Version,
				"category":  first.Schema.Category,
				"is_active": first.Schema.IsActive,
			}
		} else {
			sourceSchema = map[string]interface{}{"id": first.SchemaID}
		}

		unaryCount := 0
		streamCount := 0
		for _, op := range opsList {
			if op.ClientStreaming || op.ServerStreaming {
				streamCount++
			} else {
				unaryCount++
			}
		}

		claimedInfo := claimedMap[sName]
		items = append(items, ServiceContractGroupDTO{
			ServiceName:     sName,
			ProtoFile:       first.ProtoFile,
			ProtoPackage:    first.ProtoPackage,
			ProtoService:    first.ProtoService,
			SourceSchema:    sourceSchema,
			ClaimedByModule: claimedInfo,
			IsClaimed:       claimedInfo != nil,
			OperationCount:  len(opsList),
			UnaryCount:      unaryCount,
			StreamCount:     streamCount,
			Operations:      opsList,
		})
	}

	return &ListProtoServicesResult{
		Items:    items,
		Total:    total,
		Page:     in.Page,
		PageSize: in.PageSize,
	}, nil
}

// ListProtoOperations 分页查询方法映射。
func ListProtoOperations(db *gorm.DB, in ListProtoOperationsInput) (*ListProtoOperationsResult, error) {
	query := db.Model(&models.ProtoOperation{}).
		Where("EXISTS (SELECT 1 FROM contract_proto_schemas ps WHERE ps.id = contract_proto_operations.schema_id AND ps.product_id = ?)", in.ProductID)
	if in.SchemaID != nil {
		query = query.Where("schema_id = ?", *in.SchemaID)
	}
	if in.ActiveOnly {
		query = query.Where("is_active = true")
	}
	if in.ServiceName != "" {
		query = query.Where("service_name = ?", in.ServiceName)
	}
	if in.Operation != "" {
		query = query.Where("operation = ?", in.Operation)
	}
	if in.Search != "" {
		s := "%" + in.Search + "%"
		query = query.Where("service_name ILIKE ? OR operation ILIKE ?", s, s)
	}

	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, newLedgerError(http.StatusInternalServerError, "统计方法映射失败")
	}

	items := make([]models.ProtoOperation, 0)
	offset := (in.Page - 1) * in.PageSize
	if err := query.Order("service_name ASC, operation ASC").Offset(offset).Limit(in.PageSize).Find(&items).Error; err != nil {
		return nil, newLedgerError(http.StatusInternalServerError, "查询方法映射失败")
	}

	return &ListProtoOperationsResult{
		Items:    items,
		Total:    total,
		Page:     in.Page,
		PageSize: in.PageSize,
	}, nil
}

// OperationExistsInProduct 校验方法映射是否归属指定产品。
func OperationExistsInProduct(db *gorm.DB, productID uint, opID uint64) bool {
	var opCount int64
	if err := db.Table("contract_proto_operations AS po").
		Joins("JOIN contract_proto_schemas AS ps ON ps.id = po.schema_id").
		Where("po.id = ? AND ps.product_id = ?", opID, productID).
		Count(&opCount).Error; err != nil || opCount == 0 {
		return false
	}
	return true
}

// GetProtoSchemaSummary 查询描述集内各服务聚合与认领摘要。
func GetProtoSchemaSummary(db *gorm.DB, productID uint, schemaID uint64) (*ProtoSchemaSummaryResult, error) {
	var schema models.ProtoSchema
	if err := scopeProduct(db.Omit("descriptor_bytes"), productID).First(&schema, schemaID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, newLedgerError(http.StatusNotFound, "描述集不存在")
		}
		return nil, newLedgerError(http.StatusInternalServerError, "查询描述集失败")
	}

	var ops []models.ProtoOperation
	if err := db.Where("schema_id = ?", schemaID).Order("service_name ASC, operation ASC").Find(&ops).Error; err != nil {
		return nil, newLedgerError(http.StatusInternalServerError, "查询方法列表失败")
	}

	svcMap := make(map[string]*ServiceSummaryItem)
	var orderedSvcNames []string
	for _, op := range ops {
		item, exists := svcMap[op.ServiceName]
		if !exists {
			item = &ServiceSummaryItem{
				ServiceName:  op.ServiceName,
				ProtoFile:    op.ProtoFile,
				ProtoPackage: op.ProtoPackage,
				ProtoService: op.ProtoService,
			}
			svcMap[op.ServiceName] = item
			orderedSvcNames = append(orderedSvcNames, op.ServiceName)
		}
		item.OperationCount++
		if op.ClientStreaming || op.ServerStreaming {
			item.StreamCount++
		} else {
			item.UnaryCount++
		}
	}

	var moduleSvcs []models.ModuleService
	if len(orderedSvcNames) > 0 {
		_ = scopeProduct(db, productID).Where("service_name IN ? AND module_element_id IS NOT NULL", orderedSvcNames).Find(&moduleSvcs).Error
	}
	archSnap, _ := archsnap.LoadProductArchSnapshot(db, productID)

	claimedCount := 0
	claimedModMap := make(map[string]*models.ModuleService)
	for i := range moduleSvcs {
		if moduleSvcs[i].ModuleElementID != nil {
			claimedModMap[moduleSvcs[i].ServiceName] = &moduleSvcs[i]
		}
	}

	servicesSummary := make([]ServiceSummaryItem, 0, len(orderedSvcNames))
	for _, name := range orderedSvcNames {
		item := svcMap[name]
		if ms, ok := claimedModMap[name]; ok && ms.ModuleElementID != nil {
			item.IsClaimed = true
			id64 := uint64(*ms.ModuleElementID)
			item.ClaimedModuleID = &id64
			if archSnap != nil {
				if summary := archSnap.ModuleSummary(*ms.ModuleElementID); summary != nil {
					item.ClaimedModuleName = summary.Name
					item.ClaimedSubsystemName = summary.SubsystemName
				}
			}
			claimedCount++
		}
		servicesSummary = append(servicesSummary, *item)
	}

	var protoFiles []string
	if len(schema.ProtoFiles) > 0 {
		_ = json.Unmarshal(schema.ProtoFiles, &protoFiles)
	}
	if protoFiles == nil {
		protoFiles = []string{}
	}

	claimedRatio := 0.0
	if len(orderedSvcNames) > 0 {
		claimedRatio = float64(claimedCount) / float64(len(orderedSvcNames))
	}

	return &ProtoSchemaSummaryResult{
		Schema:          schema,
		ProtoFiles:      protoFiles,
		ServicesSummary: servicesSummary,
		ClaimedRatio:    claimedRatio,
	}, nil
}

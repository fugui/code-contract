package handlers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	commonModels "code-common/backend/models"
	"code-contract/internal/server/protodoc"
	"code-contract/models"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// ProtoFileDTO 只读 Proto 文件清单 DTO（严格无 locked/locked_by 悲观锁字段；兼容真实 Git 库与 M23 虚拟适配）
type ProtoFileDTO struct {
	ID                uint64    `json:"id"`
	SchemaID          uint64    `json:"schema_id"`
	GitRepoID         *uint64   `json:"git_repo_id,omitempty"`
	GitRepoName       string    `json:"git_repo_name,omitempty"`
	BundleID          *uint64   `json:"bundle_id,omitempty"`
	BundleName        string    `json:"bundle_name,omitempty"`
	TargetSchemaName  string    `json:"target_schema_name"`
	Category          string    `json:"category"`
	FilePath          string    `json:"file_path"`
	RepoFilePath      string    `json:"repo_file_path,omitempty"`
	CleanRelPath      string    `json:"clean_rel_path,omitempty"`
	PackageName       string    `json:"package_name"`
	LatestVersion     int       `json:"latest_version"`
	LatestCommitSHA   string    `json:"latest_commit_sha,omitempty"`
	ContentSHA256     string    `json:"content_sha256,omitempty"`
	IsActiveSchema    bool      `json:"is_active_schema"`
	HasSourceInfo     bool      `json:"has_source_info"`
	IsDeleted         bool      `json:"is_deleted"`
	PipelineStatus    string    `json:"pipeline_status,omitempty"`
	QuarantineStage   string    `json:"quarantine_stage,omitempty"`
	StatusReason      string    `json:"status_reason,omitempty"`
	StatusReasonZH    string    `json:"status_reason_zh,omitempty"`
	NormalizerVersion string    `json:"normalizer_version,omitempty"`
	IsExternalCopy    bool      `json:"is_external_copy,omitempty"`
	IsUServiceSource  bool      `json:"is_uservice_source,omitempty"`
	InServiceClosure  bool      `json:"in_service_closure,omitempty"`
	IsHarvestedBase   bool      `json:"is_harvested_base,omitempty"`
	AutoFixCount      int       `json:"auto_fix_count,omitempty"`
	RawBlobSHA        string    `json:"raw_blob_sha,omitempty"`
	SourceOrigin      string    `json:"source_origin"`
	LineCount         int       `json:"line_count"`
	UpdatedAt         time.Time `json:"updated_at"`
	ArchElementID     *uint     `json:"arch_element_id,omitempty"`
	ArchElementType   string    `json:"arch_element_type,omitempty"`
	ArchElementCode   string    `json:"arch_element_code,omitempty"`
	ArchElementName   string    `json:"arch_element_name,omitempty"`
	ArchSubsystemID   *uint     `json:"arch_subsystem_id,omitempty"`
	ArchSubsystemName string    `json:"arch_subsystem_name,omitempty"`
}

// ProtoFileVersionDTO 只读文件单版本内容元数据 DTO
type ProtoFileVersionDTO struct {
	ID            uint64    `json:"id,omitempty"`
	ProtoFileID   uint64    `json:"proto_file_id,omitempty"`
	SchemaID      uint64    `json:"schema_id"`
	Version       int       `json:"version"`
	VersionTag    string    `json:"version_tag"`
	CommitSHA     string    `json:"commit_sha"`
	CommitMessage string    `json:"commit_message,omitempty"`
	ContentSHA    string    `json:"content_sha256"`
	SourceType    string    `json:"source_type"`
	AuthorName    string    `json:"author_name"`
	AuthorEmail   string    `json:"author_email,omitempty"`
	Summary       string    `json:"summary"`
	CommittedAt   time.Time `json:"committed_at,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
	LineCount     int       `json:"line_count"`
	IsActiveVer   bool      `json:"is_active"`
}

// ProtoFileVersionSummaryDTO 版本历史摘要列表 DTO（不含源码正文）
type ProtoFileVersionSummaryDTO struct {
	ID            uint64    `json:"id,omitempty"`
	ProtoFileID   uint64    `json:"proto_file_id,omitempty"`
	SchemaID      uint64    `json:"schema_id"`
	Version       int       `json:"version"`
	VersionTag    string    `json:"version_tag"`
	CommitSHA     string    `json:"commit_sha"`
	CommitMessage string    `json:"commit_message,omitempty"`
	ContentSHA    string    `json:"content_sha256"`
	SourceType    string    `json:"source_type"`
	AuthorName    string    `json:"author_name"`
	AuthorEmail   string    `json:"author_email,omitempty"`
	Summary       string    `json:"summary"`
	LineCount     int       `json:"line_count"`
	IsActiveVer   bool      `json:"is_active"`
	CommittedAt   time.Time `json:"committed_at,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
}

func parseOptionalUint64Query(c *gin.Context, key string) (*uint64, bool) {
	raw := strings.TrimSpace(c.Query(key))
	if raw == "" {
		return nil, true
	}
	v, err := strconv.ParseUint(raw, 10, 64)
	if err != nil || v == 0 {
		return nil, false
	}
	return &v, true
}

func parseStandardPagination(c *gin.Context) (int, int) {
	page := 1
	if pRaw := strings.TrimSpace(c.Query("page")); pRaw != "" {
		if parsed, err := strconv.Atoi(pRaw); err == nil && parsed > 0 {
			page = parsed
		}
	}
	pageSize := 25
	if psRaw := strings.TrimSpace(c.Query("page_size")); psRaw != "" {
		if parsed, err := strconv.Atoi(psRaw); err == nil {
			switch parsed {
			case 15, 25, 50, 100:
				pageSize = parsed
			}
		}
	}
	return page, pageSize
}

func sha256HexString(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

func resolveCreatorNameMap(db *gorm.DB, schemas []models.ProtoSchema) map[uint]string {
	out := make(map[uint]string)
	if db == nil || len(schemas) == 0 {
		return out
	}
	idSet := make(map[uint]struct{})
	ids := make([]uint, 0, len(schemas))
	for _, sc := range schemas {
		if sc.CreatedBy > 0 {
			if _, ok := idSet[sc.CreatedBy]; !ok {
				idSet[sc.CreatedBy] = struct{}{}
				ids = append(ids, sc.CreatedBy)
			}
		}
	}
	if len(ids) == 0 {
		return out
	}
	var users []commonModels.User
	if err := db.Select("id, username, name").Where("id IN ?", ids).Find(&users).Error; err == nil {
		for _, u := range users {
			if u.Name != "" {
				out[u.ID] = u.Name
			} else {
				out[u.ID] = u.Username
			}
		}
	}
	return out
}

func selectDisplaySchemas(db *gorm.DB, productID uint, targetSchemaName string) ([]models.ProtoSchema, error) {
	var all []models.ProtoSchema
	q := applyProductScope(db.Model(&models.ProtoSchema{}), productID)
	if targetSchemaName != "" {
		q = q.Where("name = ?", targetSchemaName)
	}
	if err := q.Order("name ASC, is_active DESC, version DESC").Find(&all).Error; err != nil {
		return nil, err
	}

	selectedByName := make(map[string]models.ProtoSchema)
	orderedNames := make([]string, 0)
	for _, sc := range all {
		if _, exists := selectedByName[sc.Name]; !exists {
			selectedByName[sc.Name] = sc
			orderedNames = append(orderedNames, sc.Name)
		}
	}
	sort.Strings(orderedNames)
	out := make([]models.ProtoSchema, 0, len(orderedNames))
	for _, name := range orderedNames {
		out = append(out, selectedByName[name])
	}
	return out, nil
}

func matchesETagHeader(ifNoneMatch string, etagToken string) bool {
	if strings.TrimSpace(ifNoneMatch) == "" || etagToken == "" {
		return false
	}
	for _, part := range strings.Split(ifNoneMatch, ",") {
		cand := strings.TrimSpace(part)
		if cand == "*" {
			return true
		}
		cand = strings.TrimPrefix(cand, "W/")
		cand = strings.Trim(cand, "\"")
		if cand == etagToken {
			return true
		}
	}
	return false
}

// GetProtoDocsTree GET /api/proto-docs/tree
// 按子系统 / 制品包 / Package / Service 聚合返回活体接口文档导航树
func GetProtoDocsTree(c *gin.Context) {
	subID, ok := parseOptionalUint64Query(c, "subsystem_id")
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的 subsystem_id 参数"})
		return
	}
	schemaID, ok := parseOptionalUint64Query(c, "schema_id")
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的 schema_id 参数"})
		return
	}

	includeDeprecated := true
	if rawInc := strings.TrimSpace(c.Query("include_deprecated")); rawInc != "" {
		parsed, err := strconv.ParseBool(rawInc)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "非法的 include_deprecated 参数"})
			return
		}
		includeDeprecated = parsed
	}

	includeMethods := true
	if rawMethods := strings.TrimSpace(c.Query("include_methods")); rawMethods != "" {
		parsed, err := strconv.ParseBool(rawMethods)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "非法的 include_methods 参数"})
			return
		}
		includeMethods = parsed
	}

	cached, err := protodoc.GetCachedDocTree(poolDB(c), protodoc.DocTreeQuery{
		ProductID:         GetProductID(c),
		SubsystemID:       subID,
		Category:          strings.TrimSpace(c.Query("category")),
		SchemaID:          schemaID,
		IncludeDeprecated: includeDeprecated,
		ExcludeMethods:    !includeMethods,
		Search:            strings.TrimSpace(c.Query("search")),
	})
	if err != nil {
		if errors.Is(err, context.Canceled) || c.Request.Context().Err() != nil {
			c.Status(499)
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.Header("ETag", fmt.Sprintf("\"%s\"", cached.ETag))
	c.Header("Cache-Control", "private, no-cache")

	if matchesETagHeader(c.GetHeader("If-None-Match"), cached.ETag) {
		c.Status(http.StatusNotModified)
		return
	}

	c.Data(http.StatusOK, "application/json; charset=utf-8", cached.JSONBytes)
}

// GetProtoServiceDocDetail GET /api/proto-docs/services/:serviceName
// 返回指定 Service 的完整活体参考文档、缺省/黄金 JSON 样本、Enum 字典与 ADR-16 血缘
func GetProtoServiceDocDetail(c *gin.Context) {
	serviceName := strings.TrimSpace(c.Param("serviceName"))
	if serviceName == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "serviceName 不能为空"})
		return
	}
	schemaID, ok := parseOptionalUint64Query(c, "schema_id")
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的 schema_id 参数"})
		return
	}

	detail, err := protodoc.GetServiceDocDetailForProduct(poolDB(c), GetProductID(c), serviceName, schemaID)
	if err != nil {
		if errors.Is(err, context.Canceled) || c.Request.Context().Err() != nil {
			c.Status(499)
			return
		}
		if errors.Is(err, protodoc.ErrServiceDocNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, detail)
}

// ExportProtoDocs GET /api/proto-docs/export
// 导出带目录、契约表、Enum 字典与 JSON 示例的离线 text/markdown 手册
func ExportProtoDocs(c *gin.Context) {
	schemaID, ok := parseOptionalUint64Query(c, "schema_id")
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的 schema_id 参数"})
		return
	}
	subsystemID, ok := parseOptionalUint64Query(c, "subsystem_id")
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的 subsystem_id 参数"})
		return
	}

	filename, mdContent, err := protodoc.ExportMarkdown(poolDB(c), protodoc.ExportMarkdownRequest{
		ProductID:   GetProductID(c),
		ServiceName: strings.TrimSpace(c.Query("service_name")),
		SchemaID:    schemaID,
		SubsystemID: subsystemID,
		Format:      strings.TrimSpace(c.Query("format")),
	})
	if err != nil {
		if errors.Is(err, context.Canceled) || c.Request.Context().Err() != nil {
			c.Status(499)
			return
		}
		switch {
		case errors.Is(err, protodoc.ErrMissingExportScope), errors.Is(err, protodoc.ErrInvalidExportFormat):
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		case errors.Is(err, protodoc.ErrServiceDocNotFound):
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		default:
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		}
		return
	}

	c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Cache-Control", "no-store")
	c.Data(http.StatusOK, "text/markdown; charset=utf-8", []byte(mdContent))
}

// GetProtoSchemaSources GET /api/proto-schemas/:id/sources
// M23 过渡只读源码适配器：从已编译描述集重构源码文本与精确行号锚点，供 #L42 定位浏览（无任何锁字段）
func GetProtoSchemaSources(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || id == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的描述集 ID"})
		return
	}

	var schema models.ProtoSchema
	if err := applyProductScope(poolDB(c), GetProductID(c)).First(&schema, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "未找到目标 ProtoSchema"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	protodoc.EnsureSymbolsForSchema(poolDB(c), &schema)
	var syms []models.ProtoDocSymbol
	if findErr := poolDB(c).Where("schema_id = ?", schema.ID).Find(&syms).Error; findErr != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": findErr.Error()})
		return
	}

	files, err := protodoc.ReconstructProtoSources(&schema, syms)
	if err != nil {
		if errors.Is(err, context.Canceled) || c.Request.Context().Err() != nil {
			c.Status(499)
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	filterPath := strings.TrimSpace(c.Query("file_path"))
	if filterPath != "" {
		filtered := make([]protodoc.ReconstructedProtoFile, 0, 1)
		for _, f := range files {
			if f.FilePath == filterPath {
				filtered = append(filtered, f)
			}
		}
		files = filtered
	}

	hasSourceInfo := false
	for _, f := range files {
		if f.HasSourceInfo {
			hasSourceInfo = true
			break
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"schema_id":       schema.ID,
		"schema_name":     schema.Name,
		"schema_version":  schema.Version,
		"source_type":     schema.SourceType,
		"has_source_info": hasSourceInfo,
		"source_origin":   "DESCRIPTOR_RECONSTRUCTED",
		"files":           files,
	})
}

func loadVirtualFilesForSchema(db *gorm.DB, schema *models.ProtoSchema) ([]protodoc.ReconstructedProtoFile, error) {
	protodoc.EnsureSymbolsForSchema(db, schema)
	var syms []models.ProtoDocSymbol
	if err := db.Where("schema_id = ?", schema.ID).Find(&syms).Error; err != nil {
		return nil, err
	}
	return protodoc.ReconstructProtoSources(schema, syms)
}

func resolveVirtualFileByID(db *gorm.DB, productID uint, fileID uint64) (*models.ProtoSchema, *protodoc.ReconstructedProtoFile, error) {
	if fileID < 1000 {
		return nil, nil, protodoc.ErrServiceDocNotFound
	}
	schemaID := fileID / 1000
	var schema models.ProtoSchema
	if err := applyProductScope(db, productID).First(&schema, schemaID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, protodoc.ErrServiceDocNotFound
		}
		return nil, nil, err
	}
	files, err := loadVirtualFilesForSchema(db, &schema)
	if err != nil {
		return nil, nil, err
	}
	for i := range files {
		if files[i].FileID == fileID {
			return &schema, &files[i], nil
		}
	}
	return nil, nil, protodoc.ErrServiceDocNotFound
}

func buildFileDTO(sc models.ProtoSchema, f protodoc.ReconstructedProtoFile) ProtoFileDTO {
	return ProtoFileDTO{
		ID:               f.FileID,
		SchemaID:         sc.ID,
		TargetSchemaName: sc.Name,
		Category:         sc.Category,
		FilePath:         f.FilePath,
		PackageName:      f.PackageName,
		LatestVersion:    sc.Version,
		IsActiveSchema:   sc.IsActive,
		HasSourceInfo:    f.HasSourceInfo,
		SourceOrigin:     f.SourceOrigin,
		LineCount:        f.LineCount,
		UpdatedAt:        sc.UpdatedAt,
	}
}

func buildVersionDTO(sc models.ProtoSchema, f protodoc.ReconstructedProtoFile, authorMap map[uint]string) ProtoFileVersionDTO {
	commitSHA := sc.SourceCommitSHA
	if commitSHA == "" {
		commitSHA = fmt.Sprintf("schema-%d-v%d", sc.ID, sc.Version)
	}
	summary := strings.TrimSpace(sc.Description)
	if summary == "" {
		if sc.VersionTag != "" {
			summary = fmt.Sprintf("制品 %s v%d (%s)", sc.Name, sc.Version, sc.VersionTag)
		} else {
			summary = fmt.Sprintf("制品 %s 版本 v%d", sc.Name, sc.Version)
		}
	}
	author := authorMap[sc.CreatedBy]
	if author == "" {
		author = "system"
	}
	return ProtoFileVersionDTO{
		SchemaID:    sc.ID,
		Version:     sc.Version,
		VersionTag:  sc.VersionTag,
		CommitSHA:   commitSHA,
		ContentSHA:  sha256HexString(f.Content),
		SourceType:  sc.SourceType,
		AuthorName:  author,
		Summary:     summary,
		CreatedAt:   sc.CreatedAt,
		LineCount:   f.LineCount,
		IsActiveVer: sc.IsActive,
	}
}

// listVirtualProtoFileDTOs 返回非 Git 归属 Schema 的 M23 虚拟只读源文件列表供并入列表展示
func listVirtualProtoFileDTOs(db *gorm.DB, productID uint, targetSchema, packageFilter, search string, excludeSchemaNames map[string]struct{}) ([]ProtoFileDTO, error) {
	schemas, err := selectDisplaySchemas(db, productID, targetSchema)
	if err != nil {
		return nil, err
	}

	out := make([]ProtoFileDTO, 0)
	for i := range schemas {
		sc := schemas[i]
		if sc.SourceBundleID != nil || sc.GitRepoID != nil {
			continue
		}
		if _, covered := excludeSchemaNames[sc.Name]; covered {
			continue
		}
		files, err := loadVirtualFilesForSchema(db, &sc)
		if err != nil {
			continue
		}
		for _, f := range files {
			if packageFilter != "" && f.PackageName != packageFilter {
				continue
			}
			if search != "" {
				haystack := strings.ToLower(sc.Name + " " + f.FilePath + " " + f.PackageName)
				if !strings.Contains(haystack, search) {
					continue
				}
			}
			out = append(out, buildFileDTO(sc, f))
		}
	}
	return out, nil
}

// getVirtualProtoFileContent 虚拟 Schema 只读文件正文适配器
func getVirtualProtoFileContent(c *gin.Context, fileID uint64) {
	productID := GetProductID(c)
	baseSchema, baseFile, err := resolveVirtualFileByID(poolDB(c), productID, fileID)
	if err != nil {
		if errors.Is(err, protodoc.ErrServiceDocNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "未找到目标只读 Proto 文件"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	targetSchema := *baseSchema
	targetFile := *baseFile
	if verRaw := strings.TrimSpace(c.Query("version")); verRaw != "" {
		if poolVersion(c).ID != 0 && verRaw == "prev" {
			poolGone(c)
			return
		}
		verNum, parseErr := strconv.Atoi(verRaw)
		if parseErr != nil || verNum <= 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "非法的 version 版本号参数"})
			return
		}
		if poolVersion(c).ID != 0 && verNum != baseSchema.Version {
			poolGone(c)
			return
		}
		var verSchema models.ProtoSchema
		if findErr := applyProductScope(poolDB(c), productID).Where("name = ? AND version = ?", baseSchema.Name, verNum).First(&verSchema).Error; findErr != nil {
			if errors.Is(findErr, gorm.ErrRecordNotFound) {
				c.JSON(http.StatusNotFound, gin.H{"error": "指定版本文件不存在"})
				return
			}
			c.JSON(http.StatusInternalServerError, gin.H{"error": findErr.Error()})
			return
		}
		vFiles, vErr := loadVirtualFilesForSchema(poolDB(c), &verSchema)
		if vErr != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": vErr.Error()})
			return
		}
		matched := false
		for _, vf := range vFiles {
			if vf.FilePath == baseFile.FilePath {
				targetSchema = verSchema
				targetFile = vf
				matched = true
				break
			}
		}
		if !matched {
			c.JSON(http.StatusNotFound, gin.H{"error": "指定版本中不存在该 .proto 文件"})
			return
		}
	}

	authors := resolveCreatorNameMap(poolDB(c), []models.ProtoSchema{targetSchema})
	c.JSON(http.StatusOK, gin.H{
		"file":           buildFileDTO(*baseSchema, *baseFile),
		"version":        buildVersionDTO(targetSchema, targetFile, authors),
		"content":        targetFile.Content,
		"violations":     []any{},
		"symbol_anchors": targetFile.SymbolAnchors,
	})
}

type matchedSchemaFile struct {
	Schema models.ProtoSchema
	File   protodoc.ReconstructedProtoFile
}

func loadAllVersionsForVirtualFile(db *gorm.DB, baseSchema *models.ProtoSchema, filePath string) ([]matchedSchemaFile, error) {
	var schemas []models.ProtoSchema
	if err := applyProductScope(db, baseSchema.ProductID).Where("name = ?", baseSchema.Name).Order("version DESC").Find(&schemas).Error; err != nil {
		return nil, err
	}
	out := make([]matchedSchemaFile, 0, len(schemas))
	for i := range schemas {
		files, err := loadVirtualFilesForSchema(db, &schemas[i])
		if err != nil {
			continue
		}
		for _, f := range files {
			if f.FilePath == filePath {
				out = append(out, matchedSchemaFile{Schema: schemas[i], File: f})
				break
			}
		}
	}
	return out, nil
}

// listVirtualProtoFileVersions 虚拟 Schema 只读版本列表适配器
func listVirtualProtoFileVersions(c *gin.Context, fileID uint64, page, pageSize int) {
	baseSchema, baseFile, err := resolveVirtualFileByID(poolDB(c), GetProductID(c), fileID)
	if err != nil {
		if errors.Is(err, protodoc.ErrServiceDocNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "未找到目标只读 Proto 文件"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	history, err := loadAllVersionsForVirtualFile(poolDB(c), baseSchema, baseFile.FilePath)
	if err != nil {
		if errors.Is(err, context.Canceled) || c.Request.Context().Err() != nil {
			c.Status(499)
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	schemasOnly := make([]models.ProtoSchema, 0, len(history))
	for _, h := range history {
		schemasOnly = append(schemasOnly, h.Schema)
	}
	authors := resolveCreatorNameMap(poolDB(c), schemasOnly)

	items := make([]ProtoFileVersionSummaryDTO, 0, len(history))
	for _, h := range history {
		fullVer := buildVersionDTO(h.Schema, h.File, authors)
		items = append(items, ProtoFileVersionSummaryDTO{
			SchemaID:    fullVer.SchemaID,
			Version:     fullVer.Version,
			VersionTag:  fullVer.VersionTag,
			CommitSHA:   fullVer.CommitSHA,
			ContentSHA:  fullVer.ContentSHA,
			SourceType:  fullVer.SourceType,
			AuthorName:  fullVer.AuthorName,
			Summary:     fullVer.Summary,
			IsActiveVer: fullVer.IsActiveVer,
			CreatedAt:   fullVer.CreatedAt,
		})
	}

	total := len(items)
	start := (page - 1) * pageSize
	if start > total {
		start = total
	}
	end := start + pageSize
	if end > total {
		end = total
	}

	c.JSON(http.StatusOK, gin.H{
		"items":     items[start:end],
		"total":     total,
		"page":      page,
		"page_size": pageSize,
	})
}

// getVirtualProtoFileDiff 虚拟 Schema 只读 Diff 适配器
func getVirtualProtoFileDiff(c *gin.Context, fileID uint64, fromParam, toParam string) {
	baseSchema, baseFile, err := resolveVirtualFileByID(poolDB(c), GetProductID(c), fileID)
	if err != nil {
		if errors.Is(err, protodoc.ErrServiceDocNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "未找到目标只读 Proto 文件"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	history, err := loadAllVersionsForVirtualFile(poolDB(c), baseSchema, baseFile.FilePath)
	if err != nil {
		if errors.Is(err, context.Canceled) || c.Request.Context().Err() != nil {
			c.Status(499)
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if len(history) == 0 {
		c.JSON(http.StatusNotFound, gin.H{"error": "暂无可用文件版本历史"})
		return
	}

	var toIdx int = -1
	if toParam == "" || strings.EqualFold(toParam, "latest") {
		toIdx = 0
	} else {
		toVer, convErr := strconv.Atoi(toParam)
		if convErr != nil || toVer <= 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "非法的 to_version 参数"})
			return
		}
		for i, h := range history {
			if h.Schema.Version == toVer {
				toIdx = i
				break
			}
		}
	}
	if toIdx < 0 {
		c.JSON(http.StatusNotFound, gin.H{"error": "目标对比版本 to_version 不存在"})
		return
	}

	var fromIdx int = -1
	if strings.EqualFold(fromParam, "prev") {
		if toIdx+1 < len(history) {
			fromIdx = toIdx + 1
		} else {
			c.JSON(http.StatusBadRequest, gin.H{"error": "当前已是首个历史版本，无前序 prev 版本可对比"})
			return
		}
	} else {
		fromVer, convErr := strconv.Atoi(fromParam)
		if convErr != nil || fromVer <= 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "非法的 from_version 参数"})
			return
		}
		for i, h := range history {
			if h.Schema.Version == fromVer {
				fromIdx = i
				break
			}
		}
	}
	if fromIdx < 0 {
		c.JSON(http.StatusNotFound, gin.H{"error": "源对比版本 from_version 不存在"})
		return
	}

	fromEntry := history[fromIdx]
	toEntry := history[toIdx]
	authors := resolveCreatorNameMap(poolDB(c), []models.ProtoSchema{fromEntry.Schema, toEntry.Schema})
	unifiedDiff, added, deleted := computeUnifiedDiff(
		fmt.Sprintf("%s@v%d", baseFile.FilePath, fromEntry.Schema.Version),
		fmt.Sprintf("%s@v%d", baseFile.FilePath, toEntry.Schema.Version),
		fromEntry.File.Content,
		toEntry.File.Content,
	)

	c.JSON(http.StatusOK, gin.H{
		"file":          buildFileDTO(*baseSchema, *baseFile),
		"from_version":  buildVersionDTO(fromEntry.Schema, fromEntry.File, authors),
		"to_version":    buildVersionDTO(toEntry.Schema, toEntry.File, authors),
		"unified_diff":  unifiedDiff,
		"added_lines":   added,
		"deleted_lines": deleted,
	})
}

type diffOp struct {
	Kind string // " " | "-" | "+"
	Text string
}

func computeUnifiedDiff(oldLabel, newLabel, oldText, newText string) (string, int, int) {
	oldLines := splitNormalizedLines(oldText)
	newLines := splitNormalizedLines(newText)

	n := len(oldLines)
	m := len(newLines)
	// DP LCS 表（单文件 .proto 仅百行级，空间极小且零第三方依赖）
	dp := make([][]int, n+1)
	for i := range dp {
		dp[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if oldLines[i] == newLines[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}

	ops := make([]diffOp, 0, n+m)
	i, j := 0, 0
	added := 0
	deleted := 0
	for i < n && j < m {
		switch {
		case oldLines[i] == newLines[j]:
			ops = append(ops, diffOp{Kind: " ", Text: oldLines[i]})
			i++
			j++
		case dp[i+1][j] >= dp[i][j+1]:
			ops = append(ops, diffOp{Kind: "-", Text: oldLines[i]})
			deleted++
			i++
		default:
			ops = append(ops, diffOp{Kind: "+", Text: newLines[j]})
			added++
			j++
		}
	}
	for i < n {
		ops = append(ops, diffOp{Kind: "-", Text: oldLines[i]})
		deleted++
		i++
	}
	for j < m {
		ops = append(ops, diffOp{Kind: "+", Text: newLines[j]})
		added++
		j++
	}

	var sb strings.Builder
	sb.WriteString("--- a/" + oldLabel + "\n")
	sb.WriteString("+++ b/" + newLabel + "\n")
	sb.WriteString(fmt.Sprintf("@@ -1,%d +1,%d @@\n", n, m))
	for _, op := range ops {
		sb.WriteString(op.Kind + op.Text + "\n")
	}
	return sb.String(), added, deleted
}

func splitNormalizedLines(text string) []string {
	trimmed := strings.TrimSuffix(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	if trimmed == "" {
		return []string{}
	}
	return strings.Split(trimmed, "\n")
}

// rebuildProtoDocSymbolsForSchema 在描述集上传、编译或激活后重建活体文档符号索引
func rebuildProtoDocSymbolsForSchema(schema *models.ProtoSchema) int {
	if models.DB == nil || schema == nil || schema.ID == 0 {
		return 0
	}
	count, err := protodoc.RebuildForSchema(models.DB, schema)
	if err != nil {
		log.Printf("[ProtoDoc] 重建 Schema(id=%d, name=%s) 文档符号失败: %v", schema.ID, schema.Name, err)
		return 0
	}
	return count
}

package handlers

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	commonModels "code-common/backend/models"
	"code-contract/internal/server/decoder"
	"code-contract/internal/server/protodoc"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func requestDecoder(c *gin.Context) (*decoder.Registry, error) {
	if poolVersion(c).ID != 0 {
		return decoder.NewRegistry(poolDB(c))
	}
	return depsFromContext(c).DecoderRegistry()
}

// 向后兼容 DTO 别名（保持外部测试与调用方零破坏）。
type (
	ResolvedSchemaDependencyDTO = protodoc.ResolvedSchemaDependencyDTO
	ProtoSchemaLedgerItemDTO    = protodoc.ProtoSchemaLedgerItemDTO
	ProtoPoolSummaryDTO         = protodoc.ProtoPoolSummaryDTO
	ServiceContractGroupDTO     = protodoc.ServiceContractGroupDTO
	ClaimedModuleDTO            = protodoc.ClaimedModuleDTO
	ServiceSummaryItem          = protodoc.ServiceSummaryItem
)

func writeProtoLedgerError(c *gin.Context, err error) {
	var lErr *protodoc.LedgerError
	if errors.As(err, &lErr) {
		c.JSON(lErr.Status, gin.H{"error": lErr.Message})
		return
	}
	c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
}

// ListProtoSchemas GET /api/proto-schemas
func ListProtoSchemas(c *gin.Context) {
	page, pageSize := parsePagination(c)
	var gitRepoIDFilter, sourceBundleIDFilter *uint64
	if gitRepoIDStr := strings.TrimSpace(c.Query("git_repo_id")); gitRepoIDStr != "" {
		v, err := strconv.ParseUint(gitRepoIDStr, 10, 64)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "非法的 git_repo_id 参数"})
			return
		}
		gitRepoIDFilter = &v
	}
	if sourceBundleIDStr := strings.TrimSpace(c.Query("source_bundle_id")); sourceBundleIDStr != "" {
		v, err := strconv.ParseUint(sourceBundleIDStr, 10, 64)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "非法的 source_bundle_id 参数"})
			return
		}
		sourceBundleIDFilter = &v
	}

	res, err := protodoc.ListProtoSchemas(poolDB(c), protodoc.ListProtoSchemasInput{
		ProductID:      GetProductID(c),
		Page:           page,
		PageSize:       pageSize,
		LatestOnly:     c.Query("latest_only") != "false",
		Name:           strings.TrimSpace(c.Query("name")),
		Category:       strings.TrimSpace(c.Query("category")),
		SourceType:     strings.TrimSpace(c.Query("source_type")),
		GitRepoID:      gitRepoIDFilter,
		SourceBundleID: sourceBundleIDFilter,
		ActiveOnly:     c.Query("active_only") == "true",
		Search:         strings.TrimSpace(c.Query("search")),
		SortBy:         strings.TrimSpace(c.Query("sort_by")),
		SortDir:        strings.TrimSpace(c.Query("sort_dir")),
	})
	if err != nil {
		writeProtoLedgerError(c, err)
		return
	}
	c.JSON(http.StatusOK, res)
}

// UpdateProtoSchema PATCH /api/proto-schemas/:id (AdminOnly)
func UpdateProtoSchema(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的描述集 ID"})
		return
	}

	var req struct {
		Category    *string `json:"category"`
		VersionTag  *string `json:"version_tag"`
		Description *string `json:"description"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的 JSON 请求体"})
		return
	}

	before, schema, svcErr := protodoc.UpdateProtoSchema(poolDB(c), GetProductID(c), id, protodoc.UpdateProtoSchemaInput{
		Category:    req.Category,
		VersionTag:  req.VersionTag,
		Description: req.Description,
	})
	if svcErr != nil {
		writeProtoLedgerError(c, svcErr)
		return
	}

	recordAudit(c, "update", commonModels.AuditLevelP2, fmt.Sprintf("编辑描述集 [%s] 版本 %d 元数据", schema.Name, schema.Version), "proto_schema", schema.ID, schema.Name, before, schema)
	c.JSON(http.StatusOK, schema)
}

// GetProtoDependenciesGraph GET /api/proto-schemas/dependencies-graph
func GetProtoDependenciesGraph(c *gin.Context) {
	res := protodoc.GetProtoDependenciesGraph(poolDB(c), GetProductID(c), c.Query("active_only") != "false")
	c.JSON(http.StatusOK, res)
}

// DownloadProtoSchema GET /api/proto-schemas/:id/download (带安全强化响应头与文件名净化)
func DownloadProtoSchema(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的描述集 ID"})
		return
	}

	res, svcErr := protodoc.LoadProtoSchemaDownload(poolDB(c), GetProductID(c), id)
	if svcErr != nil {
		writeProtoLedgerError(c, svcErr)
		return
	}

	c.Header("Content-Type", "application/octet-stream")
	c.Header("Content-Disposition", fmt.Sprintf("attachment; filename=%q", res.FileName))
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Cache-Control", "no-store")
	c.Header("Content-Length", strconv.Itoa(len(res.Data)))
	c.Data(http.StatusOK, "application/octet-stream", res.Data)
}

// ListProtoServices GET /api/proto-services (按 Service 组级稳定分页契约目录树)
func ListProtoServices(c *gin.Context) {
	page, pageSize := parsePagination(c)
	var schemaID *uint64
	if sidStr := c.Query("schema_id"); sidStr != "" {
		if sid, err := strconv.ParseUint(sidStr, 10, 64); err == nil {
			schemaID = &sid
		}
	}

	res, err := protodoc.ListProtoServices(poolDB(c), protodoc.ListProtoServicesInput{
		ProductID:     GetProductID(c),
		Page:          page,
		PageSize:      pageSize,
		SchemaID:      schemaID,
		ActiveOnly:    c.Query("active_only") != "false",
		Category:      strings.TrimSpace(c.Query("category")),
		ClaimedStatus: strings.ToUpper(strings.TrimSpace(c.Query("claimed_status"))),
		ServiceName:   strings.TrimSpace(c.Query("service_name")),
		Search:        strings.TrimSpace(c.Query("search")),
	})
	if err != nil {
		writeProtoLedgerError(c, err)
		return
	}
	c.JSON(http.StatusOK, res)
}

// ListProtoOperations GET /api/proto-operations (保留兼容)
func ListProtoOperations(c *gin.Context) {
	page, pageSize := parsePagination(c)
	var schemaID *uint64
	if sidStr := c.Query("schema_id"); sidStr != "" {
		if sid, err := strconv.ParseUint(sidStr, 10, 64); err == nil {
			schemaID = &sid
		}
	}

	res, err := protodoc.ListProtoOperations(poolDB(c), protodoc.ListProtoOperationsInput{
		ProductID:   GetProductID(c),
		Page:        page,
		PageSize:    pageSize,
		SchemaID:    schemaID,
		ActiveOnly:  c.Query("active_only") == "true",
		ServiceName: strings.TrimSpace(c.Query("service_name")),
		Operation:   strings.TrimSpace(c.Query("operation")),
		Search:      strings.TrimSpace(c.Query("search")),
	})
	if err != nil {
		writeProtoLedgerError(c, err)
		return
	}
	c.JSON(http.StatusOK, res)
}

// GetOperationSchemaTree GET /api/proto-operations/:id/schema-tree
func GetOperationSchemaTree(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的方法 ID"})
		return
	}

	if !protodoc.OperationExistsInProduct(poolDB(c), GetProductID(c), id) {
		c.JSON(http.StatusNotFound, gin.H{"error": "方法映射不存在"})
		return
	}

	reg, err := requestDecoder(c)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	tree, err := reg.GetOperationSchemaTree(id)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, tree)
}

// UpdateOperationIgnorePaths PUT /api/proto-operations/:id/ignore-paths (AdminOnly)
func UpdateOperationIgnorePaths(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的方法 ID"})
		return
	}

	var req struct {
		DiffIgnorePaths []string `json:"diff_ignore_paths"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的请求体参数，期望 diff_ignore_paths 字符串数组"})
		return
	}

	if !protodoc.OperationExistsInProduct(poolDB(c), GetProductID(c), id) {
		c.JSON(http.StatusNotFound, gin.H{"error": "方法映射不存在"})
		return
	}

	reg, err := requestDecoder(c)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	beforeOp, afterOp, err := reg.UpdateOperationIgnorePaths(id, req.DiffIgnorePaths)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) || strings.Contains(err.Error(), "不存在") {
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	recordAudit(c, "update_op_ignores", commonModels.AuditLevelP2,
		fmt.Sprintf("更新方法 [%s:%s] Diff 忽略路径", afterOp.ServiceName, afterOp.Operation),
		"proto_operation", afterOp.ID, afterOp.Operation, beforeOp, afterOp)

	c.JSON(http.StatusOK, afterOp)
}

// GetProtoSchemaSummary GET /api/proto-schemas/:id/summary
func GetProtoSchemaSummary(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的描述集 ID"})
		return
	}

	res, svcErr := protodoc.GetProtoSchemaSummary(poolDB(c), GetProductID(c), id)
	if svcErr != nil {
		writeProtoLedgerError(c, svcErr)
		return
	}
	c.JSON(http.StatusOK, res)
}

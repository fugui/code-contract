package handlers

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	commonAuth "code-common/backend/auth"
	commonModels "code-common/backend/models"
	"code-contract/internal/server/decoder"
	"code-contract/internal/server/diff"
	"code-contract/internal/server/hub"
	"code-contract/internal/server/mutation"
	"code-contract/models"

	"github.com/gin-gonic/gin"
)

// GetRpcRecordMutationContext GET /api/rpc-records/:id/mutation-context (入口 A)
func GetRpcRecordMutationContext(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的 RPC 记录 ID"})
		return
	}

	payload, svcErr := mutation.GetRpcRecordMutationContext(
		c.Request.Context(),
		models.DB,
		depsFromContext(c).PeekDecoderRegistry(),
		GetProductID(c),
		id,
		mutationActorFromContext(commonAuth.GetUserContext(c)),
	)
	if svcErr != nil {
		writeMutationErrorResponse(c, svcErr)
		return
	}
	c.JSON(http.StatusOK, payload)
}

// GetGoldenSuiteItemMutationContext GET /api/golden-suites/:id/items/:itemId/mutation-context (入口 B，仅读自包含快照)
func GetGoldenSuiteItemMutationContext(c *gin.Context) {
	suiteID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的套件 ID"})
		return
	}
	itemID, err := strconv.ParseUint(c.Param("itemId"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的用例 ID"})
		return
	}

	payload, svcErr := mutation.GetGoldenSuiteItemMutationContext(
		c.Request.Context(),
		models.DB,
		depsFromContext(c).PeekDecoderRegistry(),
		GetProductID(c),
		suiteID,
		itemID,
		mutationActorFromContext(commonAuth.GetUserContext(c)),
	)
	if svcErr != nil {
		writeMutationErrorResponse(c, svcErr)
		return
	}
	c.JSON(http.StatusOK, payload)
}

// GetOperationSchemaTreeByMethod GET /api/proto-operations/schema-tree/by-method
func GetOperationSchemaTreeByMethod(c *gin.Context) {
	serviceName := strings.TrimSpace(c.Query("service_name"))
	operation := strings.TrimSpace(c.Query("operation"))
	if serviceName == "" || operation == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "必须提供 service_name 与 operation 查询参数"})
		return
	}
	dec, err := requestDecoder(c)
	if err != nil || dec == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Protobuf 解码注册表未就绪"})
		return
	}
	dto, _, err := dec.GetOperationSchemaTreeByMethodForProduct(GetProductID(c), serviceName, operation)
	if err != nil {
		if errors.Is(err, decoder.ErrSchemaNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "未找到匹配的 Protobuf 操作 Schema", "code": diff.ErrCodeSchemaNotFound})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询 Schema 字典树失败: " + err.Error()})
		return
	}
	c.JSON(http.StatusOK, dto)
}

// PreviewMutationWorkbench POST /api/mutation-workbench/preview
func PreviewMutationWorkbench(c *gin.Context) {
	var req mutation.PreviewMutationInput
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数校验失败: " + err.Error()})
		return
	}

	res, err := mutation.PreviewMutationWorkbench(
		c.Request.Context(),
		models.DB,
		depsFromContext(c).PeekDecoderRegistry(),
		GetProductID(c),
		mutationActorFromContext(commonAuth.GetUserContext(c)),
		req,
	)
	if err != nil {
		writeMutationErrorResponse(c, err)
		return
	}
	c.JSON(http.StatusOK, res)
}

// MutateDebugReplay POST /api/replay-tasks/mutate-debug
func MutateDebugReplay(c *gin.Context) {
	sched := depsFromContext(c).ReplayScheduler()
	if sched == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "重放调度器未就绪"})
		return
	}

	var req diff.MutateDebugReq
	vid, versionErr := requestVersion(c)
	if versionErr != nil {
		versionError(c, versionErr)
		return
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的试跑请求体: " + err.Error()})
		return
	}
	if strings.TrimSpace(req.SourceType) == "" || req.SeedSourceID == 0 || req.TargetProcessID == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "source_type、source_id 与 target_process_id 为必填项"})
		return
	}
	if vid != 0 {
		req.VersionID = vid
	}
	req.ProductID = GetProductID(c)

	actor := mutationActorFromContext(commonAuth.GetUserContext(c))
	resp, err := sched.MutateDebug(c.Request.Context(), req, actor.UserID, actor.IsAdmin)
	if err != nil {
		writeMutationErrorResponse(c, err)
		return
	}

	c.JSON(http.StatusCreated, resp)
}

// MutateGoldenSuite POST /api/golden-suites/mutate (保存全新 MUTATED 派生黄金用例)
func MutateGoldenSuite(c *gin.Context) {
	var req mutation.MutateGoldenItemInput
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数校验失败: " + err.Error()})
		return
	}

	res, err := mutation.MutateGoldenSuite(
		c.Request.Context(),
		models.DB,
		depsFromContext(c).PeekDecoderRegistry(),
		GetProductID(c),
		mutationActorFromContext(commonAuth.GetUserContext(c)),
		req,
	)
	if err != nil {
		writeMutationErrorResponse(c, err)
		return
	}

	recordAudit(c, "mutate_golden_suite", commonModels.AuditLevelP2,
		fmt.Sprintf("派生保存黄金契约用例 [%s] (status=%s, mode=%s)", res.Item.Name, res.Item.ItemStatus, res.Item.VerificationMode),
		"golden_suite_item", res.Item.ID, res.Item.Name, nil, res.Item.ToSummary())

	c.JSON(http.StatusCreated, gin.H{
		"suite": res.Suite,
		"item":  res.Item.ToSummary(),
	})
}

// UpdateGoldenSuiteItemMutation PUT /api/golden-suites/:id/items/:itemId/mutation (二次编辑 MUTATED 用例)
func UpdateGoldenSuiteItemMutation(c *gin.Context) {
	suiteID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的套件 ID"})
		return
	}
	itemID, err := strconv.ParseUint(c.Param("itemId"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的用例 ID"})
		return
	}

	var req mutation.UpdateGoldenSuiteItemMutationInput
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数校验失败: " + err.Error()})
		return
	}

	res, svcErr := mutation.UpdateGoldenSuiteItemMutation(
		c.Request.Context(),
		models.DB,
		depsFromContext(c).PeekDecoderRegistry(),
		GetProductID(c),
		suiteID,
		itemID,
		mutationActorFromContext(commonAuth.GetUserContext(c)),
		req,
	)
	if svcErr != nil {
		writeMutationErrorResponse(c, svcErr)
		return
	}

	recordAudit(c, "update_mutated_golden_item", commonModels.AuditLevelP2,
		fmt.Sprintf("编辑派生黄金契约用例 [%s] (status=%s, mode=%s)", res.Item.Name, res.Item.ItemStatus, res.Item.VerificationMode),
		"golden_suite_item", res.Item.ID, res.Item.Name, res.BeforeSummary, res.Item.ToSummary())

	c.JSON(http.StatusOK, gin.H{
		"item": res.Item.ToSummary(),
	})
}

// GenerateMutationDrafts POST /api/golden-suites/:id/items/:itemId/generate-drafts
func GenerateMutationDrafts(c *gin.Context) {
	suiteID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的套件 ID"})
		return
	}
	itemID, err := strconv.ParseUint(c.Param("itemId"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的用例 ID"})
		return
	}

	var req mutation.GenerateDraftsInput
	if c.Request.ContentLength > 0 {
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数格式错误: " + err.Error()})
			return
		}
	}

	res, svcErr := mutation.GenerateMutationDrafts(
		c.Request.Context(),
		models.DB,
		depsFromContext(c).PeekDecoderRegistry(),
		GetProductID(c),
		suiteID,
		itemID,
		mutationActorFromContext(commonAuth.GetUserContext(c)),
		req,
	)
	if svcErr != nil {
		writeMutationErrorResponse(c, svcErr)
		return
	}

	if len(res.Items) > 0 {
		recordAudit(c, "generate_drafts", commonModels.AuditLevelP2, "生成个人草稿", "golden_suite", res.Suite.ID, res.Suite.Name, nil, res.Items)
	}
	c.JSON(http.StatusCreated, gin.H{
		"created_count": len(res.Items),
		"items":         res.Items,
	})
}

// ExecuteGoldenSuiteDrafts POST /api/golden-suites/:id/execute-drafts
func ExecuteGoldenSuiteDrafts(c *gin.Context) {
	suiteID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的套件 ID"})
		return
	}
	var req diff.ExecuteDraftsReq
	vid, versionErr := requestVersion(c)
	if versionErr != nil {
		versionError(c, versionErr)
		return
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数格式错误: " + err.Error()})
		return
	}
	if vid != 0 {
		req.VersionID = vid
	}
	req.ProductID = GetProductID(c)
	req.SuiteID = suiteID

	actor := mutationActorFromContext(commonAuth.GetUserContext(c))
	sched := depsFromContext(c).ReplayScheduler()
	if sched == nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "重放调度器未初始化"})
		return
	}
	task, count, execErr := sched.ExecuteGoldenSuiteDrafts(c.Request.Context(), req, actor.UserID, actor.IsAdmin)
	if execErr != nil {
		writeMutationErrorResponse(c, execErr)
		return
	}
	c.JSON(http.StatusCreated, gin.H{
		"task":       task,
		"item_count": count,
	})
}

// BatchUpdateGoldenSuiteItemStatus PATCH /api/golden-suites/:id/items/batch-status
func BatchUpdateGoldenSuiteItemStatus(c *gin.Context) {
	suiteID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的套件 ID"})
		return
	}
	var req mutation.BatchUpdateStatusInput
	if err := c.ShouldBindJSON(&req); err != nil || len(req.ItemIDs) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请指定有效的 item_ids 与 target_status"})
		return
	}

	res, svcErr := mutation.BatchUpdateGoldenSuiteItemStatus(
		c.Request.Context(),
		models.DB,
		depsFromContext(c).PeekDecoderRegistry(),
		GetProductID(c),
		suiteID,
		mutationActorFromContext(commonAuth.GetUserContext(c)),
		req,
	)
	if svcErr != nil {
		writeMutationErrorResponse(c, svcErr)
		return
	}

	recordAudit(c, "batch_status_golden_items", commonModels.AuditLevelP2,
		fmt.Sprintf("批量变更黄金套件 #%d 的 %d 条用例状态为 %s (生效=%d, 草稿=%d)", res.Suite.ID, len(res.UpdatedSummary), res.TargetStatus, res.ActiveCount, res.DraftCount),
		"golden_suite", res.Suite.ID, res.Suite.Name, nil, gin.H{"target_status": res.TargetStatus, "item_ids": req.ItemIDs})

	c.JSON(http.StatusOK, gin.H{
		"updated_count":    len(res.UpdatedSummary),
		"item_count":       res.ActiveCount,
		"draft_item_count": res.DraftCount,
		"items":            res.UpdatedSummary,
	})
}

func writeMutationErrorResponse(c *gin.Context, err error) {
	var httpErr *mutation.HTTPServiceError
	if errors.As(err, &httpErr) {
		if httpErr.Code != "" {
			c.JSON(httpErr.Status, gin.H{"code": httpErr.Code, "error": httpErr.Message})
			return
		}
		c.JSON(httpErr.Status, gin.H{"error": httpErr.Message})
		return
	}
	var busy *hub.LeaseConflictError
	if errors.As(err, &busy) {
		c.JSON(http.StatusConflict, gin.H{"error": "目标环境已占用，请改选或重试"})
		return
	}
	if replayVersionError(c, err) {
		return
	}
	var evErr *diff.EventInjectionValidationError
	if errors.As(err, &evErr) {
		c.JSON(evErr.HTTPStatus, evErr)
		return
	}
	var valErr *diff.MutationValidationError
	if errors.As(err, &valErr) {
		payload := gin.H{
			"code":  valErr.Code,
			"error": valErr.Message,
		}
		if len(valErr.FieldErrors) > 0 {
			payload["field_errors"] = valErr.FieldErrors
		}
		c.JSON(http.StatusUnprocessableEntity, payload)
		return
	}
	var csgConflict *diff.CSGConflictError
	if errors.As(err, &csgConflict) {
		payload := gin.H{"code": csgConflict.Code, "error": csgConflict.Message, "candidates": csgConflict.Candidates}
		if csgConflict.SandboxReport != nil {
			payload["csg_sandbox_report"] = csgConflict.SandboxReport
		}
		c.JSON(http.StatusConflict, payload)
		return
	}
	var csgMesh *diff.CSGMeshUnsupportedError
	if errors.As(err, &csgMesh) {
		payload := gin.H{"code": csgMesh.Code, "error": csgMesh.Message}
		if csgMesh.SandboxReport != nil {
			payload["csg_sandbox_report"] = csgMesh.SandboxReport
		}
		c.JSON(http.StatusUnprocessableEntity, payload)
		return
	}
	var csgNotPub *diff.CSGNotPublishedError
	if errors.As(err, &csgNotPub) {
		payload := gin.H{"code": csgNotPub.Code, "error": csgNotPub.Message}
		if csgNotPub.SandboxReport != nil {
			payload["csg_sandbox_report"] = csgNotPub.SandboxReport
		}
		c.JSON(http.StatusNotFound, payload)
		return
	}
	if errors.Is(err, mutation.ErrGoldenChanged) {
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
		return
	}
	if errors.Is(err, mutation.ErrGoldenForbidden) {
		c.JSON(http.StatusForbidden, gin.H{"error": err.Error()})
		return
	}
	if strings.Contains(err.Error(), "403") {
		c.JSON(http.StatusForbidden, gin.H{"error": err.Error()})
		return
	}
	if strings.Contains(err.Error(), "404") {
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		return
	}
	if strings.Contains(err.Error(), "409") {
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
		return
	}
	if errors.Is(err, diff.ErrRecordNotReplay) || strings.Contains(err.Error(), "400") {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
}

package handlers

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	commonAuth "code-common/backend/auth"
	commonModels "code-common/backend/models"
	"code-contract/internal/server/diff"
	"code-contract/internal/server/mutation"
	"code-contract/models"

	"github.com/gin-gonic/gin"
)

// 向后兼容类型别名（保持包内/测试引用零破坏）。
type (
	GoldenSuiteDTO       = mutation.GoldenSuiteDTO
	NewGoldenSuiteDTO    = mutation.NewGoldenSuiteDTO
	CurateGoldenSuiteReq = mutation.CurateGoldenSuiteInput
)

// ListGoldenSuites GET /api/golden-suites
func ListGoldenSuites(c *gin.Context) {
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	pageSize, _ := strconv.Atoi(c.DefaultQuery("page_size", "25"))
	var filterArch uint64
	if archPIDStr := c.Query("arch_process_id"); archPIDStr != "" {
		if archPID, err := strconv.ParseUint(archPIDStr, 10, 64); err == nil && archPID > 0 {
			filterArch = archPID
		}
	}

	res, err := mutation.ListGoldenSuites(c.Request.Context(), models.DB, mutation.ListGoldenSuitesInput{
		ProductID:     GetProductID(c),
		Page:          page,
		PageSize:      pageSize,
		ArchProcessID: filterArch,
		Status:        c.Query("status"),
		ServiceName:   c.Query("service_name"),
		Search:        c.Query("search"),
		Actor:         mutationActorFromContext(commonAuth.GetUserContext(c)),
	})
	if err != nil {
		eventReject(c, err)
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"items":                   res.Items,
		"can_manage_active_items": res.CanManageActiveItems,
		"total":                   res.Total,
		"page":                    res.Page,
		"page_size":               res.PageSize,
		"total_pages":             res.TotalPages,
	})
}

// GetGoldenSuite GET /api/golden-suites/:id
func GetGoldenSuite(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的套件 ID"})
		return
	}

	res, svcErr := mutation.GetGoldenSuite(c.Request.Context(), models.DB, GetProductID(c), id, mutationActorFromContext(commonAuth.GetUserContext(c)))
	if svcErr != nil {
		eventReject(c, svcErr)
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"suite":            res.Suite,
		"items":            res.Items,
		"draft_item_count": res.DraftItemCount,
	})
}

// CurateGoldenSuite POST /api/golden-suites/curate
func CurateGoldenSuite(c *gin.Context) {
	var req CurateGoldenSuiteReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数校验失败: " + err.Error()})
		return
	}

	res, err := mutation.CurateGoldenSuite(
		c.Request.Context(),
		models.DB,
		depsFromContext(c).PeekDecoderRegistry(),
		GetProductID(c),
		mutationActorFromContext(commonAuth.GetUserContext(c)),
		req,
	)
	if err != nil {
		eventReject(c, err)
		return
	}

	recordAudit(c, "curate", commonModels.AuditLevelP2,
		fmt.Sprintf("沉淀黄金契约用例: suite=%s, count=%d, drafts=%v, reason=%q", res.Suite.Code, res.AddedItems, res.Skipped, req.Reason),
		"golden_suite", res.Suite.ID, res.Suite.Name, nil, gin.H{"suite": res.Suite, "draft_count": res.DraftCount, "item_status": res.ItemStatus})

	c.JSON(http.StatusCreated, gin.H{
		"suite":       res.Suite,
		"added_items": res.AddedItems,
		"draft_count": res.DraftCount,
		"item_status": res.ItemStatus,
	})
}

// UpdateGoldenSuite PUT /api/golden-suites/:id (AdminOnly)
func UpdateGoldenSuite(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的套件 ID"})
		return
	}

	var req struct {
		Name             string   `json:"name" binding:"required"`
		Version          string   `json:"version"`
		Status           string   `json:"status" binding:"required"`
		ExtraIgnorePaths []string `json:"extra_ignore_paths"`
		Description      string   `json:"description"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "参数校验失败: " + err.Error()})
		return
	}

	before, suite, svcErr := mutation.UpdateGoldenSuite(c.Request.Context(), models.DB, mutation.UpdateGoldenSuiteInput{
		ProductID:        GetProductID(c),
		SuiteID:          id,
		Name:             req.Name,
		Version:          req.Version,
		Status:           req.Status,
		ExtraIgnorePaths: req.ExtraIgnorePaths,
		Description:      req.Description,
		Actor:            mutationActorFromContext(commonAuth.GetUserContext(c)),
	})
	if svcErr != nil {
		eventReject(c, svcErr)
		return
	}

	recordAudit(c, "update", commonModels.AuditLevelP2,
		fmt.Sprintf("更新黄金契约套件 [%s]", suite.Code),
		"golden_suite", suite.ID, suite.Name, before, suite)

	c.JSON(http.StatusOK, suite)
}

// UpdateGoldenSuiteItem PUT /api/golden-suites/:id/items/:itemId 本人草稿或基线维护者
func UpdateGoldenSuiteItem(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的套件 ID"})
		return
	}
	itemID, err := strconv.ParseUint(c.Param("itemId"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的用例 ID"})
		return
	}

	var req struct {
		Name          string            `json:"name"`
		OrderNo       *int              `json:"order_no"`
		MaskRulesJSON []models.MaskRule `json:"mask_rules_json"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "参数校验失败: " + err.Error()})
		return
	}

	before, item, svcErr := mutation.UpdateGoldenSuiteItem(c.Request.Context(), models.DB, depsFromContext(c).PeekDecoderRegistry(), mutation.UpdateGoldenSuiteItemInput{
		ProductID:     GetProductID(c),
		SuiteID:       id,
		ItemID:        itemID,
		Name:          req.Name,
		OrderNo:       req.OrderNo,
		MaskRulesJSON: req.MaskRulesJSON,
		Actor:         mutationActorFromContext(commonAuth.GetUserContext(c)),
	})
	if svcErr != nil {
		eventReject(c, svcErr)
		return
	}

	recordAudit(c, "update_item", commonModels.AuditLevelP2,
		fmt.Sprintf("更新黄金用例 [%s] (ID: %d)", item.Name, item.ID),
		"golden_suite_item", item.ID, item.Name, before, item)

	c.JSON(http.StatusOK, item.ToSummary())
}

// DeleteGoldenSuiteItem DELETE /api/golden-suites/:id/items/:itemId 本人草稿或基线维护者
func DeleteGoldenSuiteItem(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的套件 ID"})
		return
	}
	itemID, err := strconv.ParseUint(c.Param("itemId"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的用例 ID"})
		return
	}

	item, svcErr := mutation.DeleteGoldenSuiteItem(
		c.Request.Context(),
		models.DB,
		depsFromContext(c).PeekDecoderRegistry(),
		GetProductID(c),
		id,
		itemID,
		mutationActorFromContext(commonAuth.GetUserContext(c)),
	)
	if svcErr != nil {
		eventReject(c, svcErr)
		return
	}

	recordAudit(c, "delete_item", commonModels.AuditLevelP2,
		fmt.Sprintf("移除黄金用例 [%s] (ID: %d)", item.Name, item.ID),
		"golden_suite_item", item.ID, item.Name, item, nil)

	c.JSON(http.StatusOK, gin.H{"message": "黄金用例已移除"})
}

// DeleteGoldenSuite DELETE /api/golden-suites/:id (AdminOnly)
func DeleteGoldenSuite(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的套件 ID"})
		return
	}

	suite, svcErr := mutation.DeleteGoldenSuite(c.Request.Context(), models.DB, GetProductID(c), id)
	if svcErr != nil {
		eventReject(c, svcErr)
		return
	}

	recordAudit(c, "delete", commonModels.AuditLevelP2,
		fmt.Sprintf("删除黄金契约套件 [%s] (ID: %d)", suite.Code, suite.ID),
		"golden_suite", suite.ID, suite.Name, suite, nil)

	c.JSON(http.StatusOK, gin.H{"message": "黄金契约套件已删除"})
}

// ExecuteGoldenSuite POST /api/golden-suites/:id/execute
func ExecuteGoldenSuite(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的套件 ID"})
		return
	}

	sched := depsFromContext(c).ReplayScheduler()
	if sched == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "重放调度器未就绪"})
		return
	}

	var req struct {
		diff.StatefulException
		EnvAgentID       uint64 `json:"env_agent_id" binding:"required"`
		TimeoutMs        int    `json:"timeout_ms"`
		CSGStrategy      string `json:"csg_strategy"`
		CSGAddr          string `json:"csg_addr"`
		ExplicitDialAddr string `json:"explicit_dial_addr"`
		StrictDialTarget *bool  `json:"strict_dial_target"`
	}
	vid, versionErr := requestVersion(c)
	if versionErr != nil {
		versionError(c, versionErr)
		return
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "参数校验失败: " + err.Error()})
		return
	}
	productID := GetProductID(c)
	if _, findErr := findGoldenSuiteInProduct(models.DB.WithContext(c.Request.Context()), productID, id); findErr != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "黄金契约套件不存在"})
		return
	}
	if _, findErr := findAgentInProduct(models.DB.WithContext(c.Request.Context()), productID, req.EnvAgentID); findErr != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "目标执行 Agent 不存在或不属于当前产品"})
		return
	}

	actor := mutationActorFromContext(commonAuth.GetUserContext(c))
	task, execErr := sched.ExecuteGoldenSuiteWithOptions(
		c.Request.Context(),
		id,
		req.EnvAgentID,
		models.TriggerSourceGoldenSuite,
		actor.UserID,
		actor.IsAdmin,
		req.TimeoutMs,
		diff.GoldenSuiteExecOptions{
			StatefulException: req.StatefulException,
			VersionID:         vid,
			CSGStrategy:       req.CSGStrategy,
			CSGAddr:           req.CSGAddr,
			ExplicitDialAddr:  req.ExplicitDialAddr,
			StrictDialTarget:  req.StrictDialTarget,
			ProductID:         productID,
		},
	)
	if execErr != nil {
		writeGoldenExecErrorResponse(c, execErr)
		return
	}

	recordAudit(c, "execute", commonModels.AuditLevelP2,
		fmt.Sprintf("执行黄金套件回归: task_id=%d, agent_id=%d", task.ID, req.EnvAgentID),
		"golden_suite", id, task.Name, nil, task)

	c.JSON(http.StatusCreated, task)
}

func writeGoldenExecErrorResponse(c *gin.Context, err error) {
	var evErr *diff.EventInjectionValidationError
	if errors.As(err, &evErr) {
		c.JSON(evErr.HTTPStatus, evErr)
		return
	}
	if replayVersionError(c, err) {
		return
	}
	var csgConflict *diff.CSGConflictError
	if errors.As(err, &csgConflict) {
		payload := gin.H{"code": csgConflict.Code, "error": csgConflict.Message}
		if len(csgConflict.Candidates) > 0 {
			payload["candidates"] = csgConflict.Candidates
		}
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
	if strings.Contains(err.Error(), "404") {
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		return
	}
	if strings.Contains(err.Error(), "403") {
		c.JSON(http.StatusForbidden, gin.H{"error": err.Error()})
		return
	}
	if strings.Contains(err.Error(), "409") || strings.Contains(err.Error(), "offline") || strings.Contains(err.Error(), "leased") {
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
		return
	}
	if strings.Contains(err.Error(), "400") {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
}

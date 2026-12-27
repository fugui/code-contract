package handlers

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	commonAuth "code-common/backend/auth"
	commonModels "code-common/backend/models"
	"code-contract/internal/server/discovery"
	"code-contract/internal/server/topology/governance"
	"code-contract/models"

	"github.com/gin-gonic/gin"
)

// 向后兼容 DTO 别名（保持外部测试与调用方零破坏）。
type (
	AutoPinnedOverrideDTO = governance.AutoPinnedOverrideDTO
	ArchProcessDetailDTO  = governance.ArchProcessDetailDTO
)

// ArchProcessGroupReq 物理进程组创建/修改请求体
type ArchProcessGroupReq struct {
	Code        string `json:"code"`
	Name        string `json:"name"`
	SortOrder   int    `json:"sort_order"`
	Description string `json:"description"`
}

// ArchProcessReq 标准架构业务进程创建请求体
type ArchProcessReq struct {
	GroupID                 *FlexUint64     `json:"group_id"`
	Code                    string          `json:"code"`
	Name                    string          `json:"name"`
	DefaultListenPort       int             `json:"default_listen_port"`
	DefaultCmdPattern       string          `json:"default_cmd_pattern"`
	DefaultExtraDownstreams []string        `json:"default_extra_downstreams"`
	ModuleIDs               FlexUint64Slice `json:"module_ids"`
	SortOrder               int             `json:"sort_order"`
	Description             string          `json:"description"`
}

// ArchProcessUpdateReq 标准架构业务进程修改请求体（支持局部字段按需更新）
type ArchProcessUpdateReq struct {
	GroupID                 *FlexUint64      `json:"group_id"`
	Code                    *string          `json:"code"`
	Name                    *string          `json:"name"`
	DefaultListenPort       *int             `json:"default_listen_port"`
	DefaultCmdPattern       *string          `json:"default_cmd_pattern"`
	DefaultExtraDownstreams *[]string        `json:"default_extra_downstreams"`
	ModuleIDs               *FlexUint64Slice `json:"module_ids"`
	SortOrder               *int             `json:"sort_order"`
	Description             *string          `json:"description"`
}

// ArchProcessBatchMoveReq 批量移动标准架构进程所属组请求体
type ArchProcessBatchMoveReq struct {
	ProcessIDs    FlexUint64Slice `json:"process_ids"`
	TargetGroupID FlexUint64      `json:"target_group_id"`
}

// PromoteArchProcessReq POST /api/admin/arch-processes/:id/promote 请求体（可选）
type PromoteArchProcessReq struct {
	Code string `json:"code"`
	Name string `json:"name"`
}

func writeArchProcessError(c *gin.Context, err error) {
	var apErr *governance.ArchProcessError
	if errors.As(err, &apErr) {
		c.JSON(apErr.Status, gin.H{"error": apErr.Message})
		return
	}
	c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
}

func currentActorIDAndAdmin(c *gin.Context) (uint, bool) {
	uc := commonAuth.GetUserContext(c)
	if uc == nil {
		return 0, false
	}
	return uc.UserID, isCurrentUserAdmin(uc)
}

// ListArchProcessGroups GET /api/arch/process-groups
func ListArchProcessGroups(c *gin.Context) {
	items, err := governance.ListArchProcessGroups(models.DB, GetProductID(c), c.Query("search"))
	if err != nil {
		writeArchProcessError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

// CreateArchProcessGroup POST /api/arch/process-groups (AdminOnly)
func CreateArchProcessGroup(c *gin.Context) {
	var req ArchProcessGroupReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数不合法: " + err.Error()})
		return
	}

	userID, _ := currentActorIDAndAdmin(c)
	grp, err := governance.CreateArchProcessGroup(models.DB, GetProductID(c), userID, governance.ArchProcessGroupInput{
		Code:        req.Code,
		Name:        req.Name,
		SortOrder:   req.SortOrder,
		Description: req.Description,
	})
	if err != nil {
		writeArchProcessError(c, err)
		return
	}

	recordAudit(c, "create", commonModels.AuditLevelP2, fmt.Sprintf("创建架构物理进程组 [%s]", grp.Name), "arch_process_group", grp.ID, grp.Name, nil, grp)
	c.JSON(http.StatusCreated, grp)
}

// UpdateArchProcessGroup PUT /api/arch/process-groups/:id (AdminOnly)
func UpdateArchProcessGroup(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的物理进程组 ID"})
		return
	}
	var req ArchProcessGroupReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数不合法: " + err.Error()})
		return
	}

	userID, _ := currentActorIDAndAdmin(c)
	before, updated, svcErr := governance.UpdateArchProcessGroup(models.DB, GetProductID(c), id, userID, governance.ArchProcessGroupInput{
		Code:        req.Code,
		Name:        req.Name,
		SortOrder:   req.SortOrder,
		Description: req.Description,
	})
	if svcErr != nil {
		writeArchProcessError(c, svcErr)
		return
	}

	recordAudit(c, "update", commonModels.AuditLevelP2, fmt.Sprintf("更新架构物理进程组 [%s]", updated.Name), "arch_process_group", updated.ID, updated.Name, before, updated)
	c.JSON(http.StatusOK, updated)
}

// DeleteArchProcessGroup DELETE /api/arch/process-groups/:id (AdminOnly)
func DeleteArchProcessGroup(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的物理进程组 ID"})
		return
	}

	existing, svcErr := governance.DeleteArchProcessGroup(models.DB, GetProductID(c), id)
	if svcErr != nil {
		writeArchProcessError(c, svcErr)
		return
	}

	recordAudit(c, "delete", commonModels.AuditLevelP2, fmt.Sprintf("删除架构物理进程组 [%s]", existing.Name), "arch_process_group", existing.ID, existing.Name, existing, nil)
	c.JSON(http.StatusOK, gin.H{"message": "物理进程组已删除"})
}

// GetArchProcessTree GET /api/arch/processes/tree
func GetArchProcessTree(c *gin.Context) {
	userID, isAdmin := currentActorIDAndAdmin(c)
	res, err := governance.GetArchProcessTree(models.DB, GetProductID(c), c.Query("search"), userID, isAdmin)
	if err != nil {
		writeArchProcessError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"tree":                    res.Tree,
		"items":                   res.Tree,
		"ungrouped_processes":     res.UngroupedProcesses,
		"unassigned_module_count": res.UnassignedModuleCount,
	})
}

// ListArchProcesses GET /api/arch/processes
func ListArchProcesses(c *gin.Context) {
	page, pageSize := parsePagination(c)
	var groupID *uint64
	if groupIDStr := c.Query("group_id"); groupIDStr != "" {
		if gid, err := strconv.ParseUint(groupIDStr, 10, 64); err == nil {
			groupID = &gid
		}
	}
	var moduleID *uint64
	if moduleIDStr := c.Query("module_id"); moduleIDStr != "" {
		if mid, err := strconv.ParseUint(moduleIDStr, 10, 64); err == nil {
			moduleID = &mid
		}
	}
	userID, isAdmin := currentActorIDAndAdmin(c)

	res, err := governance.ListArchProcesses(models.DB, governance.ListArchProcessesInput{
		ProductID:     GetProductID(c),
		Page:          page,
		PageSize:      pageSize,
		GroupID:       groupID,
		UngroupedOnly: strings.EqualFold(strings.TrimSpace(c.Query("ungrouped")), "true"),
		ModuleID:      moduleID,
		Search:        c.Query("search"),
		UserID:        userID,
		IsAdmin:       isAdmin,
	})
	if err != nil {
		writeArchProcessError(c, err)
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"items":     res.Items,
		"total":     res.Total,
		"page":      res.Page,
		"page_size": res.PageSize,
	})
}

// GetArchProcess GET /api/arch/processes/:id
func GetArchProcess(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的标准架构进程 ID"})
		return
	}

	userID, isAdmin := currentActorIDAndAdmin(c)
	detail, svcErr := governance.GetArchProcess(models.DB, GetProductID(c), id, userID, isAdmin)
	if svcErr != nil {
		writeArchProcessError(c, svcErr)
		return
	}

	c.JSON(http.StatusOK, detail)
}

// CreateArchProcess POST /api/arch/processes (AdminOnly)
func CreateArchProcess(c *gin.Context) {
	var req ArchProcessReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数不合法: " + err.Error()})
		return
	}

	var groupIDPtr *uint64
	if req.GroupID != nil && req.GroupID.Uint64() > 0 {
		gid := req.GroupID.Uint64()
		groupIDPtr = &gid
	}
	userID, _ := currentActorIDAndAdmin(c)
	archProc, err := governance.CreateArchProcess(models.DB, GetProductID(c), userID, governance.CreateArchProcessInput{
		GroupID:                 groupIDPtr,
		Code:                    req.Code,
		Name:                    req.Name,
		DefaultListenPort:       req.DefaultListenPort,
		DefaultCmdPattern:       req.DefaultCmdPattern,
		DefaultExtraDownstreams: req.DefaultExtraDownstreams,
		ModuleIDs:               []uint64(req.ModuleIDs),
		SortOrder:               req.SortOrder,
		Description:             req.Description,
	})
	if err != nil {
		writeArchProcessError(c, err)
		return
	}

	recordAudit(c, "create", commonModels.AuditLevelP2, fmt.Sprintf("创建标准架构进程 [%s]", archProc.Name), "arch_process", archProc.ID, archProc.Name, nil, archProc)
	c.JSON(http.StatusCreated, archProc)
}

// UpdateArchProcess PUT /api/arch/processes/:id (AdminOnly)
func UpdateArchProcess(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的标准架构进程 ID"})
		return
	}
	var req ArchProcessUpdateReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数不合法: " + err.Error()})
		return
	}

	var groupIDPtr *uint64
	if req.GroupID != nil {
		gid := req.GroupID.Uint64()
		groupIDPtr = &gid
	}
	var moduleIDsPtr *[]uint64
	if req.ModuleIDs != nil {
		ids := []uint64(*req.ModuleIDs)
		moduleIDsPtr = &ids
	}

	userID, _ := currentActorIDAndAdmin(c)
	before, updated, autoPinned, svcErr := governance.UpdateArchProcess(models.DB, GetProductID(c), id, userID, governance.UpdateArchProcessInput{
		GroupID:                 groupIDPtr,
		Code:                    req.Code,
		Name:                    req.Name,
		DefaultListenPort:       req.DefaultListenPort,
		DefaultCmdPattern:       req.DefaultCmdPattern,
		DefaultExtraDownstreams: req.DefaultExtraDownstreams,
		ModuleIDs:               moduleIDsPtr,
		SortOrder:               req.SortOrder,
		Description:             req.Description,
	})
	if svcErr != nil {
		writeArchProcessError(c, svcErr)
		return
	}

	recordAudit(c, "update", commonModels.AuditLevelP2, fmt.Sprintf("更新标准架构进程 [%s]", updated.Name), "arch_process", updated.ID, updated.Name, before, updated)
	c.JSON(http.StatusOK, gin.H{
		"arch_process":          updated,
		"auto_pinned_overrides": autoPinned,
	})
}

// BatchMoveArchProcesses POST /api/arch/processes/batch-move (AdminOnly)
func BatchMoveArchProcesses(c *gin.Context) {
	var req ArchProcessBatchMoveReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数不合法: " + err.Error()})
		return
	}

	userID, _ := currentActorIDAndAdmin(c)
	res, err := governance.BatchMoveArchProcesses(models.DB, GetProductID(c), userID, []uint64(req.ProcessIDs), req.TargetGroupID.Uint64())
	if err != nil {
		writeArchProcessError(c, err)
		return
	}

	recordAudit(
		c,
		"batch_move",
		commonModels.AuditLevelP2,
		fmt.Sprintf("批量移动 %d 个标准架构进程至 [%s]", len(res.MovedIDs), res.TargetGroup.Name),
		"arch_process_group",
		res.TargetGroup.ID,
		res.TargetGroup.Name,
		map[string]interface{}{"process_origin_groups": res.BeforeGroups},
		map[string]interface{}{"target_group_id": res.TargetGroup.ID, "moved_ids": res.MovedIDs, "skipped_count": res.SkippedCount},
	)

	c.JSON(http.StatusOK, gin.H{
		"target_group_id":   res.TargetGroup.ID,
		"target_group_name": res.TargetGroup.Name,
		"moved_count":       len(res.MovedIDs),
		"skipped_count":     res.SkippedCount,
		"moved_ids":         res.MovedIDs,
	})
}

// DeleteArchProcess DELETE /api/arch/processes/:id (AdminOnly)
func DeleteArchProcess(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的标准架构进程 ID"})
		return
	}

	existing, svcErr := governance.DeleteArchProcess(models.DB, GetProductID(c), id)
	if svcErr != nil {
		writeArchProcessError(c, svcErr)
		return
	}

	recordAudit(c, "delete", commonModels.AuditLevelP2, fmt.Sprintf("删除标准架构进程 [%s]", existing.Name), "arch_process", existing.ID, existing.Name, existing, nil)
	c.JSON(http.StatusOK, gin.H{"message": "标准架构进程已删除"})
}

// PromoteArchProcess POST /api/admin/arch-processes/:id/promote (AdminOnly)
func PromoteArchProcess(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || id == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的标准架构进程 ID"})
		return
	}
	var req PromoteArchProcessReq
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数错误: " + err.Error()})
		return
	}

	userID, _ := currentActorIDAndAdmin(c)
	before, archProc, svcErr := governance.PromoteArchProcess(models.DB, GetProductID(c), id, userID, req.Code, req.Name, discovery.NormalizeArchProcessCode)
	if svcErr != nil {
		writeArchProcessError(c, svcErr)
		return
	}

	recordAudit(c, "promote_arch_process", commonModels.AuditLevelP1, fmt.Sprintf("将试用标准进程 [%s] 提升为全局 CONFIRMED (%s)", before.Code, archProc.Code), "arch_process", archProc.ID, archProc.Name, before, archProc)
	c.JSON(http.StatusOK, gin.H{"arch_process": archProc})
}

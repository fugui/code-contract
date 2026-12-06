package handlers

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	commonAuth "code-common/backend/auth"
	commonModels "code-common/backend/models"
	"code-contract/internal/server/protodoc"
	"code-contract/internal/server/topology"
	"code-contract/models"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// SubsystemReq 创建/更新子系统请求体
type SubsystemReq struct {
	Code        string `json:"code"`
	Name        string `json:"name"`
	OwnerID     *uint  `json:"owner_id"`
	LayerLevel  *int   `json:"layer_level"`
	Description string `json:"description"`
}

// FunctionalGroupReq 创建/更新功能组请求体
type FunctionalGroupReq struct {
	SubsystemID FlexUint64  `json:"subsystem_id"`
	ParentID    *FlexUint64 `json:"parent_id"`
	Code        string      `json:"code"`
	Name        string      `json:"name"`
	SortOrder   int         `json:"sort_order"`
	Description string      `json:"description"`
}

// MoveFunctionalGroupReq 移动功能组请求体
type MoveFunctionalGroupReq struct {
	NewParentID *FlexUint64 `json:"new_parent_id"`
	SortOrder   *int        `json:"sort_order"`
}

// ModuleReq 创建/更新功能模块请求体
type ModuleReq struct {
	GroupID       FlexUint64  `json:"group_id"`
	Code          string      `json:"code"`
	Name          string      `json:"name"`
	OwnerID       *uint       `json:"owner_id"`
	ArchProcessID *FlexUint64 `json:"arch_process_id"`
	ProcessID     *FlexUint64 `json:"process_id"`
	ModuleKind    string      `json:"module_kind"` // BUSINESS | CONTRACT_LIB (ADR-16)
	LayerLevel    *int        `json:"layer_level"`
	Description   string      `json:"description"`
}

// ModuleServiceReq 创建供给服务请求体
type ModuleServiceReq struct {
	ServiceName      string      `json:"service_name"`
	ProtoServiceName string      `json:"proto_service_name"`
	ContractID       *FlexUint64 `json:"contract_id"`
	ImplKey          string      `json:"impl_key"`
	DiffIgnorePaths  []string    `json:"diff_ignore_paths"`
	IsNoiseService   bool        `json:"is_noise_service"`
	Description      string      `json:"description"`
}

// UpdateModuleServiceReq 更新供给服务请求体 (ADR-16 v2.0 支持调整运行期服务名与 impl_key)
type UpdateModuleServiceReq struct {
	ServiceName      *string  `json:"service_name"`
	ProtoServiceName *string  `json:"proto_service_name"`
	ImplKey          *string  `json:"impl_key"`
	DiffIgnorePaths  []string `json:"diff_ignore_paths"`
	IsNoiseService   *bool    `json:"is_noise_service"`
	Description      string   `json:"description"`
}

// ModuleDependencyReq 创建服务依赖请求体
type ModuleDependencyReq struct {
	IsExternal      bool        `json:"is_external"`
	ExternalSystem  string      `json:"external_system"`
	ExternalService string      `json:"external_service"`
	ServiceID       *FlexUint64 `json:"service_id"`
	ContractID      *FlexUint64 `json:"contract_id"`
	Description     string      `json:"description"`
}

// ServiceContractReq 创建多实现服务契约请求体 (ADR-16, M20)
type ServiceContractReq struct {
	ServiceName     string     `json:"service_name"`
	DefinerModuleID FlexUint64 `json:"definer_module_id"`
	ProvideMode     string     `json:"provide_mode"`
	ImplKeyLabel    string     `json:"impl_key_label"`
	Description     string     `json:"description"`
}

// UpdateServiceContractReq 更新多实现服务契约请求体
type UpdateServiceContractReq struct {
	ImplKeyLabel string `json:"impl_key_label"`
	Description  string `json:"description"`
}

// ConvertExclusiveContractReq 独占服务转多实现契约请求体 (ADR-16 §7.4)
type ConvertExclusiveContractReq struct {
	ServiceID                   FlexUint64 `json:"service_id"`
	DefinerModuleID             FlexUint64 `json:"definer_module_id"`
	TargetDefinerModuleID       FlexUint64 `json:"target_definer_module_id"`
	ImplKeyLabel                string     `json:"impl_key_label"`
	InitialImplKey              string     `json:"initial_impl_key"`
	ImplKeyAlias                string     `json:"impl_key"`
	ConvertDependentsToDispatch bool       `json:"convert_dependents_to_dispatch"`
	SwitchDependentsAlias       bool       `json:"switch_dependencies_to_dispatch"`
	Description                 string     `json:"description"`
}

// AttachExclusiveContractReq 将存量独占服务归入既有多实现契约请求体 (ADR-16 v2.0)
type AttachExclusiveContractReq struct {
	ServiceID                   FlexUint64 `json:"service_id"`
	ImplKey                     string     `json:"impl_key"`
	ConvertDependentsToDispatch bool       `json:"convert_dependents_to_dispatch"`
}

func reloadDecoderRegistryQuietly() {
	if GlobalDecoderRegistry == nil {
		return
	}
	_ = GlobalDecoderRegistry.Reload()
}

func reloadDecoderRegistryForProductQuietly(productID uint) {
	if GlobalDecoderRegistry == nil {
		return
	}
	_ = GlobalDecoderRegistry.ReloadProduct(productID)
}

// ProcessBindingReq 模块进程装载/绑定请求体
type ProcessBindingReq struct {
	ArchProcessID *FlexUint64 `json:"arch_process_id"`
	ProcessID     *FlexUint64 `json:"process_id"`
}

// writeArchLayerOrCycleError 统一映射架构层级校验、越权 409 与内部防环 409 响应
func writeArchLayerOrCycleError(c *gin.Context, err error) bool {
	if errors.Is(err, topology.ErrInvalidLayerLevel) {
		c.JSON(http.StatusBadRequest, gin.H{
			"error": err.Error(),
			"code":  topology.ErrCodeInvalidLayerLevel,
		})
		return true
	}
	var layerErr *topology.LayerViolationError
	if errors.As(err, &layerErr) {
		c.JSON(http.StatusConflict, gin.H{
			"error":              layerErr.Message,
			"code":               layerErr.Code,
			"consumer_module_id": layerErr.ConsumerID,
			"consumer_layer":     layerErr.ConsumerLayer,
			"provider_module_id": layerErr.ProviderID,
			"provider_layer":     layerErr.ProviderLayer,
		})
		return true
	}
	var cycErr *topology.CyclicDependencyError
	if errors.As(err, &cycErr) {
		c.JSON(http.StatusConflict, gin.H{
			"error":      cycErr.Message,
			"code":       cycErr.Code,
			"cycle_path": cycErr.CyclePath,
		})
		return true
	}
	return false
}

// normalizePageSize 通用分页归一化 (15/25/50/100，下拉/批量最大支持 1000，默认 25)
func normalizePageSize(size int) int {
	switch size {
	case 15, 25, 50, 100:
		return size
	default:
		if size > 0 && size <= 1000 {
			return size
		}
		return 25
	}
}

// parsePagination 解析分页参数
func parsePagination(c *gin.Context) (page int, pageSize int) {
	page, _ = strconv.Atoi(c.DefaultQuery("page", "1"))
	if page < 1 {
		page = 1
	}
	pageSize, _ = strconv.Atoi(c.DefaultQuery("page_size", "25"))
	pageSize = normalizePageSize(pageSize)
	return page, pageSize
}

// --- Subsystem Handlers ---

// ListSubsystems GET /api/arch/subsystems
func ListSubsystems(c *gin.Context) {
	page, pageSize := parsePagination(c)
	search := strings.TrimSpace(c.Query("search"))
	ownerIDStr := c.Query("owner_id")

	productID := GetProductID(c)
	query := applyProductScope(models.DB.Model(&models.Subsystem{}), productID).Preload("Owner")
	if search != "" {
		s := "%" + search + "%"
		query = query.Where("code ILIKE ? OR name ILIKE ?", s, s)
	}
	if ownerIDStr != "" {
		if oid, err := strconv.ParseUint(ownerIDStr, 10, 32); err == nil {
			query = query.Where("owner_id = ?", uint(oid))
		}
	}

	var total int64
	if err := query.Count(&total).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "统计子系统失败"})
		return
	}

	items := make([]models.Subsystem, 0)
	offset := (page - 1) * pageSize
	if err := query.Order("id ASC").Offset(offset).Limit(pageSize).Find(&items).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询子系统列表失败"})
		return
	}

	// 敏感字段脱敏
	for i := range items {
		if items[i].Owner != nil {
			items[i].Owner.Email = ""
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"items":     items,
		"total":     total,
		"page":      page,
		"page_size": pageSize,
	})
}

// CreateSubsystem POST /api/arch/subsystems (AdminOnly)
func CreateSubsystem(c *gin.Context) {
	uc := commonAuth.GetUserContext(c)
	var req SubsystemReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数不合法"})
		return
	}

	productID := GetProductID(c)
	item, err := topology.CreateSubsystem(models.DB, topology.SubsystemInput{
		ProductID:   productID,
		Code:        req.Code,
		Name:        req.Name,
		OwnerID:     req.OwnerID,
		LayerLevel:  req.LayerLevel,
		Description: req.Description,
		OperatorID:  uc.UserID,
	})
	if err != nil {
		if writeArchLayerOrCycleError(c, err) {
			return
		}
		if errors.Is(err, topology.ErrDuplicateCode) {
			c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
			return
		}
		if errors.Is(err, topology.ErrInvalidCodeFormat) || errors.Is(err, topology.ErrInvalidName) {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	protodoc.InvalidateDocCacheForProduct(models.DB, productID)
	recordAudit(c, "create", commonModels.AuditLevelP2, fmt.Sprintf("创建子系统 [%s]", item.Name), "subsystem", item.ID, item.Name, nil, item)
	c.JSON(http.StatusCreated, item)
}

// UpdateSubsystem PUT /api/arch/subsystems/:id (AdminOnly)
func UpdateSubsystem(c *gin.Context) {
	uc := commonAuth.GetUserContext(c)
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的子系统 ID"})
		return
	}

	var req SubsystemReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数不合法"})
		return
	}

	productID := GetProductID(c)
	var subCheck models.Subsystem
	if findErr := applyProductScope(models.DB, productID).Select("id").First(&subCheck, id).Error; findErr != nil {
		if errors.Is(findErr, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": topology.ErrSubsystemNotFound.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": findErr.Error()})
		return
	}

	before, after, err := topology.UpdateSubsystem(models.DB, id, topology.SubsystemInput{
		ProductID:   productID,
		Code:        req.Code,
		Name:        req.Name,
		OwnerID:     req.OwnerID,
		LayerLevel:  req.LayerLevel,
		Description: req.Description,
		OperatorID:  uc.UserID,
	})
	if err != nil {
		if writeArchLayerOrCycleError(c, err) {
			return
		}
		if errors.Is(err, topology.ErrSubsystemNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
			return
		}
		if errors.Is(err, topology.ErrDuplicateCode) {
			c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
			return
		}
		if errors.Is(err, topology.ErrInvalidCodeFormat) || errors.Is(err, topology.ErrInvalidName) {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	protodoc.InvalidateDocCacheForProduct(models.DB, productID)
	recordAudit(c, "update", commonModels.AuditLevelP2, fmt.Sprintf("更新子系统 [%s]", after.Name), "subsystem", after.ID, after.Name, before, after)
	c.JSON(http.StatusOK, after)
}

// DeleteSubsystem DELETE /api/arch/subsystems/:id (AdminOnly)
func DeleteSubsystem(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的子系统 ID"})
		return
	}

	productID := GetProductID(c)
	var subCheck models.Subsystem
	if findErr := applyProductScope(models.DB, productID).Select("id").First(&subCheck, id).Error; findErr != nil {
		if errors.Is(findErr, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": topology.ErrSubsystemNotFound.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": findErr.Error()})
		return
	}

	deleted, err := topology.DeleteSubsystem(models.DB, id)
	if err != nil {
		if errors.Is(err, topology.ErrSubsystemNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
			return
		}
		if errors.Is(err, topology.ErrSubsystemNotEmpty) {
			c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	protodoc.InvalidateDocCacheForProduct(models.DB, productID)
	recordAudit(c, "delete", commonModels.AuditLevelP1, fmt.Sprintf("删除子系统 [%s]", deleted.Name), "subsystem", deleted.ID, deleted.Name, deleted, nil)
	c.JSON(http.StatusOK, gin.H{"message": "子系统已删除"})
}

// --- Functional Group Handlers ---

// GetFunctionalGroupTree GET /api/arch/functional-groups/tree?subsystem_id=...
func GetFunctionalGroupTree(c *gin.Context) {
	subsystemID, err := strconv.ParseUint(c.Query("subsystem_id"), 10, 64)
	if err != nil || subsystemID == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "subsystem_id 参数必填且必须合法"})
		return
	}

	var subCheck models.Subsystem
	if findErr := applyProductScope(models.DB, GetProductID(c)).Select("id").First(&subCheck, subsystemID).Error; findErr != nil {
		if errors.Is(findErr, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": topology.ErrSubsystemNotFound.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": findErr.Error()})
		return
	}

	tree, err := topology.GetFunctionalGroupTree(models.DB, subsystemID)
	if err != nil {
		if errors.Is(err, topology.ErrSubsystemNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if tree == nil {
		tree = make([]*topology.FunctionalGroupTreeNode, 0)
	}

	c.JSON(http.StatusOK, gin.H{
		"subsystem_id": subsystemID,
		"tree":         tree,
	})
}

// CreateFunctionalGroup POST /api/arch/functional-groups (AdminOnly)
func CreateFunctionalGroup(c *gin.Context) {
	uc := commonAuth.GetUserContext(c)
	var req FunctionalGroupReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数不合法"})
		return
	}

	productID := GetProductID(c)
	var subCheck models.Subsystem
	if findErr := applyProductScope(models.DB, productID).Select("id").First(&subCheck, req.SubsystemID.Uint64()).Error; findErr != nil {
		if errors.Is(findErr, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": topology.ErrSubsystemNotFound.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": findErr.Error()})
		return
	}

	item, err := topology.CreateFunctionalGroup(models.DB, topology.FunctionalGroupInput{
		SubsystemID: req.SubsystemID.Uint64(),
		ParentID:    req.ParentID.Uint64Ptr(),
		Code:        req.Code,
		Name:        req.Name,
		SortOrder:   req.SortOrder,
		Description: req.Description,
		OperatorID:  uc.UserID,
	})
	if err != nil {
		if errors.Is(err, topology.ErrDuplicateCode) {
			c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
			return
		}
		if errors.Is(err, topology.ErrSubsystemNotFound) || errors.Is(err, topology.ErrParentGroupNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
			return
		}
		if errors.Is(err, topology.ErrCrossSubsystemMove) || errors.Is(err, topology.ErrExceedMaxTreeDepth) ||
			errors.Is(err, topology.ErrInvalidCodeFormat) || errors.Is(err, topology.ErrInvalidName) {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	recordAudit(c, "create", commonModels.AuditLevelP2, fmt.Sprintf("创建功能组 [%s]", item.Name), "functional_group", item.ID, item.Name, nil, item)
	c.JSON(http.StatusCreated, item)
}

// UpdateFunctionalGroup PUT /api/arch/functional-groups/:id (AdminOnly)
func UpdateFunctionalGroup(c *gin.Context) {
	uc := commonAuth.GetUserContext(c)
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的功能组 ID"})
		return
	}

	var req struct {
		Code        string  `json:"code"`
		Name        string  `json:"name"`
		SortOrder   *int    `json:"sort_order"`
		Description *string `json:"description"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数不合法"})
		return
	}

	var grpCheck models.FunctionalGroup
	if findErr := models.DB.Where("id = ? AND EXISTS (SELECT 1 FROM contract_subsystems s WHERE s.id = contract_functional_groups.subsystem_id AND s.product_id = ?)", id, GetProductID(c)).First(&grpCheck).Error; findErr != nil {
		if errors.Is(findErr, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": topology.ErrGroupNotFound.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": findErr.Error()})
		return
	}

	before, after, err := topology.UpdateFunctionalGroup(models.DB, id, req.Code, req.Name, req.SortOrder, req.Description, uc.UserID)
	if err != nil {
		if errors.Is(err, topology.ErrGroupNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
			return
		}
		if errors.Is(err, topology.ErrDuplicateCode) {
			c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
			return
		}
		if errors.Is(err, topology.ErrInvalidCodeFormat) || errors.Is(err, topology.ErrInvalidName) {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	recordAudit(c, "update", commonModels.AuditLevelP2, fmt.Sprintf("更新功能组 [%s]", after.Name), "functional_group", after.ID, after.Name, before, after)
	c.JSON(http.StatusOK, after)
}

// MoveFunctionalGroup PATCH /api/arch/functional-groups/:id/move (AdminOnly)
func MoveFunctionalGroup(c *gin.Context) {
	uc := commonAuth.GetUserContext(c)
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的功能组 ID"})
		return
	}

	var req MoveFunctionalGroupReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数不合法"})
		return
	}

	var grpCheck models.FunctionalGroup
	if findErr := models.DB.Where("id = ? AND EXISTS (SELECT 1 FROM contract_subsystems s WHERE s.id = contract_functional_groups.subsystem_id AND s.product_id = ?)", id, GetProductID(c)).First(&grpCheck).Error; findErr != nil {
		if errors.Is(findErr, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": topology.ErrGroupNotFound.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": findErr.Error()})
		return
	}

	before, after, updatedCount, err := topology.MoveFunctionalGroupWithResult(models.DB, id, req.NewParentID.Uint64Ptr(), req.SortOrder, uc.UserID)
	if err != nil {
		if errors.Is(err, topology.ErrGroupNotFound) || errors.Is(err, topology.ErrParentGroupNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
			return
		}
		if errors.Is(err, topology.ErrCycleMoveToSelf) || errors.Is(err, topology.ErrCycleMoveToDescendant) ||
			errors.Is(err, topology.ErrCrossSubsystemMove) || errors.Is(err, topology.ErrExceedMaxTreeDepth) {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	recordAudit(c, "move", commonModels.AuditLevelP1, fmt.Sprintf("移动功能组 [%s]", after.Name), "functional_group", after.ID, after.Name, before, after)
	c.JSON(http.StatusOK, gin.H{
		"group":               after,
		"updated_descendants": updatedCount,
	})
}

// DeleteFunctionalGroup DELETE /api/arch/functional-groups/:id (AdminOnly)
func DeleteFunctionalGroup(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的功能组 ID"})
		return
	}

	var grpCheck models.FunctionalGroup
	if findErr := models.DB.Where("id = ? AND EXISTS (SELECT 1 FROM contract_subsystems s WHERE s.id = contract_functional_groups.subsystem_id AND s.product_id = ?)", id, GetProductID(c)).First(&grpCheck).Error; findErr != nil {
		if errors.Is(findErr, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": topology.ErrGroupNotFound.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": findErr.Error()})
		return
	}

	deleted, err := topology.DeleteFunctionalGroup(models.DB, id)
	if err != nil {
		if errors.Is(err, topology.ErrGroupNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
			return
		}
		if errors.Is(err, topology.ErrGroupNotEmpty) {
			c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	recordAudit(c, "delete", commonModels.AuditLevelP1, fmt.Sprintf("删除功能组 [%s]", deleted.Name), "functional_group", deleted.ID, deleted.Name, deleted, nil)
	c.JSON(http.StatusOK, gin.H{"message": "功能组已删除"})
}

// --- Module Handlers ---

// ListModules GET /api/arch/modules
func ListModules(c *gin.Context) {
	page, pageSize := parsePagination(c)
	subsystemIDStr := c.Query("subsystem_id")
	groupIDStr := c.Query("group_id")
	archProcessIDStr := c.Query("arch_process_id")
	if archProcessIDStr == "" {
		archProcessIDStr = c.Query("process_id")
	}
	includeDescendants := c.Query("include_descendants") == "true"
	unassignedOnly := c.Query("unassigned_only") == "true"
	search := strings.TrimSpace(c.Query("search"))

	productID := GetProductID(c)
	query := applyModuleProductScope(models.DB.Model(&models.Module{}), productID).
		Preload("Group").
		Preload("Subsystem").
		Preload("ArchProcess.Group").
		Preload("Owner")

	if subsystemIDStr != "" {
		if sid, err := strconv.ParseUint(subsystemIDStr, 10, 64); err == nil {
			query = query.Where("subsystem_id = ?", sid)
		}
	}
	if groupIDStr != "" {
		if gid, err := strconv.ParseUint(groupIDStr, 10, 64); err == nil {
			if includeDescendants {
				var targetGroup models.FunctionalGroup
				if err := models.DB.First(&targetGroup, gid).Error; err == nil && targetGroup.Path != "" {
					query = query.Where("group_id IN (SELECT id FROM "+models.FunctionalGroup{}.TableName()+" WHERE path LIKE ? OR id = ?)", targetGroup.Path+"%", gid)
				} else {
					query = query.Where("group_id = ?", gid)
				}
			} else {
				query = query.Where("group_id = ?", gid)
			}
		}
	}
	if unassignedOnly {
		query = query.Where("arch_process_id IS NULL")
	} else if archProcessIDStr != "" {
		if pid, err := strconv.ParseUint(archProcessIDStr, 10, 64); err == nil {
			query = query.Where("arch_process_id = ?", pid)
		}
	}
	if search != "" {
		s := "%" + search + "%"
		query = query.Where("code ILIKE ? OR name ILIKE ?", s, s)
	}

	var total int64
	if err := query.Count(&total).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "统计模块失败"})
		return
	}

	items := make([]models.Module, 0)
	offset := (page - 1) * pageSize
	if err := query.Order("id ASC").Offset(offset).Limit(pageSize).Find(&items).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询模块列表失败"})
		return
	}

	for i := range items {
		if items[i].Owner != nil {
			items[i].Owner.Email = ""
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"items":     items,
		"total":     total,
		"page":      page,
		"page_size": pageSize,
	})
}

// GetModule GET /api/arch/modules/:id
func GetModule(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的模块 ID"})
		return
	}

	var mod models.Module
	if err := applyModuleProductScope(models.DB.Preload("Group").Preload("Subsystem").Preload("ArchProcess.Group").Preload("Owner"), GetProductID(c)).First(&mod, id).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "功能模块不存在"})
		return
	}
	if mod.Owner != nil {
		mod.Owner.Email = ""
	}

	services, _ := topology.ListModuleServices(models.DB, mod.ID)
	dependencies, _ := topology.ListModuleDependencies(models.DB, mod.ID)

	c.JSON(http.StatusOK, gin.H{
		"module":       mod,
		"services":     services,
		"dependencies": dependencies,
	})
}

// CreateModule POST /api/arch/modules (AdminOnly)
func CreateModule(c *gin.Context) {
	uc := commonAuth.GetUserContext(c)
	var req ModuleReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数不合法"})
		return
	}

	productID := GetProductID(c)
	var grpCnt int64
	if err := models.DB.Model(&models.FunctionalGroup{}).
		Where("id = ? AND EXISTS (SELECT 1 FROM contract_subsystems s WHERE s.id = contract_functional_groups.subsystem_id AND s.product_id = ?)", req.GroupID.Uint64(), productID).
		Count(&grpCnt).Error; err != nil || grpCnt == 0 {
		c.JSON(http.StatusNotFound, gin.H{"error": topology.ErrGroupNotFound.Error()})
		return
	}

	archProcID := req.ArchProcessID.Uint64Ptr()
	if archProcID == nil {
		archProcID = req.ProcessID.Uint64Ptr()
	}
	if archProcID != nil && *archProcID > 0 {
		var apCnt int64
		if err := applyProductScope(models.DB.Model(&models.ArchProcess{}), productID).Where("id = ?", *archProcID).Count(&apCnt).Error; err != nil || apCnt == 0 {
			c.JSON(http.StatusNotFound, gin.H{"error": topology.ErrProcessNotFound.Error()})
			return
		}
	}

	item, err := topology.CreateModule(models.DB, topology.ModuleInput{
		GroupID:          req.GroupID.Uint64(),
		Code:             req.Code,
		Name:             req.Name,
		OwnerID:          req.OwnerID,
		ArchProcessID:    archProcID,
		HasArchProcessID: archProcID != nil,
		ModuleKind:       req.ModuleKind,
		LayerLevel:       req.LayerLevel,
		Description:      req.Description,
		OperatorID:       uc.UserID,
	})
	if err != nil {
		if writeArchLayerOrCycleError(c, err) {
			return
		}
		if errors.Is(err, topology.ErrDuplicateCode) {
			c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
			return
		}
		if errors.Is(err, topology.ErrGroupNotFound) || errors.Is(err, topology.ErrProcessNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
			return
		}
		if errors.Is(err, topology.ErrInvalidCodeFormat) || errors.Is(err, topology.ErrInvalidName) ||
			errors.Is(err, topology.ErrInvalidBaseProcessScope) || errors.Is(err, topology.ErrContractLibNoProcess) {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	protodoc.InvalidateDocCacheForProduct(models.DB, productID)
	recordAudit(c, "create", commonModels.AuditLevelP2, fmt.Sprintf("创建功能模块 [%s]", item.Name), "module", item.ID, item.Name, nil, item)
	c.JSON(http.StatusCreated, item)
}

// UpdateModule PUT /api/arch/modules/:id (AdminOnly)
func UpdateModule(c *gin.Context) {
	uc := commonAuth.GetUserContext(c)
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的模块 ID"})
		return
	}

	var req ModuleReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数不合法"})
		return
	}

	productID := GetProductID(c)
	var modCheck models.Module
	if findErr := applyModuleProductScope(models.DB, productID).Select("id").First(&modCheck, id).Error; findErr != nil {
		if errors.Is(findErr, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": topology.ErrModuleNotFound.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": findErr.Error()})
		return
	}
	if gid := req.GroupID.Uint64(); gid > 0 {
		var grpCnt int64
		if gErr := models.DB.Model(&models.FunctionalGroup{}).
			Where("id = ? AND EXISTS (SELECT 1 FROM contract_subsystems s WHERE s.id = contract_functional_groups.subsystem_id AND s.product_id = ?)", gid, productID).
			Count(&grpCnt).Error; gErr != nil || grpCnt == 0 {
			c.JSON(http.StatusNotFound, gin.H{"error": topology.ErrGroupNotFound.Error()})
			return
		}
	}

	archProcID := req.ArchProcessID.Uint64Ptr()
	hasArch := req.ArchProcessID != nil
	if archProcID == nil && req.ProcessID != nil {
		archProcID = req.ProcessID.Uint64Ptr()
		hasArch = true
	}
	if archProcID != nil && *archProcID > 0 {
		var apCnt int64
		if aErr := applyProductScope(models.DB.Model(&models.ArchProcess{}), productID).Where("id = ?", *archProcID).Count(&apCnt).Error; aErr != nil || apCnt == 0 {
			c.JSON(http.StatusNotFound, gin.H{"error": topology.ErrProcessNotFound.Error()})
			return
		}
	}

	before, after, err := topology.UpdateModule(models.DB, id, topology.ModuleInput{
		GroupID:          req.GroupID.Uint64(),
		Code:             req.Code,
		Name:             req.Name,
		OwnerID:          req.OwnerID,
		ArchProcessID:    archProcID,
		HasArchProcessID: hasArch,
		ModuleKind:       req.ModuleKind,
		LayerLevel:       req.LayerLevel,
		Description:      req.Description,
		OperatorID:       uc.UserID,
	})
	if err != nil {
		if writeArchLayerOrCycleError(c, err) {
			return
		}
		if errors.Is(err, topology.ErrModuleNotFound) || errors.Is(err, topology.ErrGroupNotFound) || errors.Is(err, topology.ErrProcessNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
			return
		}
		if errors.Is(err, topology.ErrDuplicateCode) || errors.Is(err, topology.ErrContractLibCannotSwitchToBusiness) ||
			errors.Is(err, topology.ErrContractImplProcessConflict) {
			c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
			return
		}
		if errors.Is(err, topology.ErrInvalidCodeFormat) || errors.Is(err, topology.ErrInvalidName) ||
			errors.Is(err, topology.ErrInvalidBaseProcessScope) || errors.Is(err, topology.ErrContractLibNoProcess) {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	protodoc.InvalidateDocCacheForProduct(models.DB, productID)
	recordAudit(c, "update", commonModels.AuditLevelP2, fmt.Sprintf("更新功能模块 [%s]", after.Name), "module", after.ID, after.Name, before, after)
	c.JSON(http.StatusOK, after)
}

// DeleteModule DELETE /api/arch/modules/:id (AdminOnly)
func DeleteModule(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的模块 ID"})
		return
	}

	productID := GetProductID(c)
	var modCheck models.Module
	if findErr := applyModuleProductScope(models.DB, productID).Select("id").First(&modCheck, id).Error; findErr != nil {
		if errors.Is(findErr, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": topology.ErrModuleNotFound.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": findErr.Error()})
		return
	}

	var res *topology.DeleteModuleResult
	err = models.DB.Transaction(func(tx *gorm.DB) error {
		var txErr error
		res, txErr = topology.DeleteModuleTx(tx, id)
		return txErr
	})
	if err != nil {
		if errors.Is(err, topology.ErrModuleNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
			return
		}
		var depRefErr *topology.DependencyReferencedError
		if errors.As(err, &depRefErr) {
			c.JSON(http.StatusConflict, depRefErr)
			return
		}
		if errors.Is(err, topology.ErrModuleNotEmpty) || errors.Is(err, topology.ErrContractLibHasContractsCannotDelete) {
			c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	deleted := &res.Module
	protodoc.InvalidateDocCacheForProduct(models.DB, productID)
	recordAudit(c, "delete_module_migrate_services", commonModels.AuditLevelP1, fmt.Sprintf("删除功能模块 [%s]（删除手工服务 %d，回退未认领 %d，合并未认领 %d）", deleted.Name, res.DeletedServices, res.RevertedServices, res.MergedServices), "module", deleted.ID, deleted.Name, deleted, res)
	c.JSON(http.StatusOK, gin.H{"message": "功能模块已删除", "result": res})
}

// --- Module Process Binding Handlers ---

// BindModuleProcess POST /api/arch/modules/:id/process-binding (AdminOnly)
func BindModuleProcess(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的模块 ID"})
		return
	}

	var req ProcessBindingReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数不合法: " + err.Error()})
		return
	}

	productID := GetProductID(c)
	var mod models.Module
	if err := applyModuleProductScope(models.DB, productID).First(&mod, id).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "功能模块不存在"})
		return
	}

	var targetArchProcID *uint64
	if req.ArchProcessID != nil && req.ArchProcessID.Uint64() > 0 {
		pid := req.ArchProcessID.Uint64()
		targetArchProcID = &pid
	} else if req.ProcessID != nil && req.ProcessID.Uint64() > 0 {
		pid := req.ProcessID.Uint64()
		targetArchProcID = &pid
	}

	if mod.ModuleKind == models.ModuleKindContractLib && targetArchProcID != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "接口契约库模块 (CONTRACT_LIB) 禁止绑定架构进程"})
		return
	}

	if targetArchProcID != nil {
		var ap models.ArchProcess
		if err := applyProductScope(models.DB, productID).First(&ap, *targetArchProcID).Error; err != nil {
			c.JSON(http.StatusNotFound, gin.H{"error": "目标标准架构进程不存在"})
			return
		}

		// A-09 跨实现进程不相交校验
		if err := topology.AssertContractImplProcessDisjoint(models.DB, mod.ID, nil, targetArchProcID); err != nil {
			if errors.Is(err, topology.ErrContractImplProcessConflict) {
				c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
				return
			}
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		mod.ArchProcessID = targetArchProcID
	} else {
		mod.ArchProcessID = nil
	}

	if err := models.DB.Model(&mod).Update("arch_process_id", mod.ArchProcessID).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "保存模块架构进程绑定失败: " + err.Error()})
		return
	}

	_ = models.DB.Preload("Group").Preload("Subsystem").Preload("ArchProcess.Group").Preload("Owner").First(&mod, id)
	recordAudit(c, "update", commonModels.AuditLevelP2, fmt.Sprintf("变更模块 [%s] 标准架构进程绑定", mod.Name), "module", mod.ID, mod.Name, nil, mod)
	c.JSON(http.StatusOK, mod)
}

// --- Module Service & Dependency Handlers ---

// ListModuleServices GET /api/arch/modules/:id/services
func ListModuleServices(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的模块 ID"})
		return
	}

	var modCheck models.Module
	if findErr := applyModuleProductScope(models.DB, GetProductID(c)).Select("id").First(&modCheck, id).Error; findErr != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": topology.ErrModuleNotFound.Error()})
		return
	}

	services, err := topology.ListModuleServices(models.DB, id)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询供给服务契约失败"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"items": services})
}

// CreateModuleService POST /api/arch/modules/:id/services (AdminOnly)
func CreateModuleService(c *gin.Context) {
	uc := commonAuth.GetUserContext(c)
	moduleID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的模块 ID"})
		return
	}

	var req ModuleServiceReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数不合法"})
		return
	}

	productID := GetProductID(c)
	var modCheck models.Module
	if findErr := applyModuleProductScope(models.DB, productID).Select("id").First(&modCheck, moduleID).Error; findErr != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": topology.ErrModuleNotFound.Error()})
		return
	}

	var contractID *uint64
	if req.ContractID != nil && req.ContractID.Uint64() > 0 {
		cid := req.ContractID.Uint64()
		var scCheck models.ServiceContract
		if scErr := applyProductScope(models.DB, productID).Select("id").First(&scCheck, cid).Error; scErr != nil {
			c.JSON(http.StatusNotFound, gin.H{"error": topology.ErrServiceContractNotFound.Error()})
			return
		}
		contractID = &cid
	} else if strings.TrimSpace(req.ImplKey) != "" && strings.TrimSpace(req.ServiceName) != "" {
		var matchedContract models.ServiceContract
		if findErr := applyProductScope(models.DB, productID).Where("service_name = ?", strings.TrimSpace(req.ServiceName)).First(&matchedContract).Error; findErr == nil {
			cid := matchedContract.ID
			contractID = &cid
		}
	}

	item, err := topology.CreateModuleService(models.DB, topology.ModuleServiceInput{
		ModuleID:         moduleID,
		ServiceName:      req.ServiceName,
		ProtoServiceName: req.ProtoServiceName,
		ContractID:       contractID,
		ImplKey:          req.ImplKey,
		DiffIgnorePaths:  req.DiffIgnorePaths,
		IsNoiseService:   req.IsNoiseService,
		Description:      req.Description,
		OperatorID:       uc.UserID,
	})
	if err != nil {
		if writeArchLayerOrCycleError(c, err) {
			return
		}
		var conflictErr *topology.ProvideConflictError
		if errors.As(err, &conflictErr) {
			c.JSON(http.StatusConflict, gin.H{
				"error":              conflictErr.Error(),
				"conflict_module_id": conflictErr.HolderModuleID,
				"holder_module_code": conflictErr.HolderModuleCode,
				"holder_module_name": conflictErr.HolderModuleName,
			})
			return
		}
		if errors.Is(err, topology.ErrDuplicateModuleService) || errors.Is(err, topology.ErrDuplicateImplKey) ||
			errors.Is(err, topology.ErrModuleAlreadyImplementsContract) || errors.Is(err, topology.ErrContractImplProcessConflict) ||
			errors.Is(err, topology.ErrServiceNameOccupiedByContract) || errors.Is(err, topology.ErrServiceNameOccupiedByExclusive) {
			c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
			return
		}
		if errors.Is(err, topology.ErrModuleNotFound) || errors.Is(err, topology.ErrServiceContractNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
			return
		}
		if errors.Is(err, topology.ErrInvalidServiceNameFormat) || errors.Is(err, topology.ErrInvalidProtoServiceNameFormat) || errors.Is(err, topology.ErrInvalidImplKey) ||
			errors.Is(err, topology.ErrContractLibNoProvide) {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	reloadDecoderRegistryForProductQuietly(productID)
	protodoc.InvalidateDocCacheForProduct(models.DB, productID)
	recordAudit(c, "create", commonModels.AuditLevelP2, fmt.Sprintf("创建供给服务契约 [%s]", item.ServiceName), "module_service", item.ID, item.ServiceName, nil, item)
	c.JSON(http.StatusCreated, item)
}

// UpdateModuleService PUT /api/arch/module-services/:serviceId (AdminOnly)
func UpdateModuleService(c *gin.Context) {
	serviceID, err := strconv.ParseUint(c.Param("serviceId"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的服务契约 ID"})
		return
	}

	var req UpdateModuleServiceReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数不合法"})
		return
	}

	productID := GetProductID(c)
	var svcCheck models.ModuleService
	if findErr := applyProductScope(models.DB, productID).Select("id").First(&svcCheck, serviceID).Error; findErr != nil {
		if errors.Is(findErr, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": topology.ErrModuleServiceNotFound.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": findErr.Error()})
		return
	}

	before, after, err := topology.UpdateModuleServiceWithOptions(models.DB, topology.UpdateModuleServiceInput{
		ServiceID:        serviceID,
		ServiceName:      req.ServiceName,
		ProtoServiceName: req.ProtoServiceName,
		ImplKey:          req.ImplKey,
		DiffIgnorePaths:  req.DiffIgnorePaths,
		IsNoiseService:   req.IsNoiseService,
		Description:      req.Description,
	})
	if err != nil {
		if writeArchLayerOrCycleError(c, err) {
			return
		}
		var conflictErr *topology.ProvideConflictError
		if errors.As(err, &conflictErr) {
			c.JSON(http.StatusConflict, gin.H{
				"error":              conflictErr.Error(),
				"conflict_module_id": conflictErr.HolderModuleID,
				"holder_module_code": conflictErr.HolderModuleCode,
				"holder_module_name": conflictErr.HolderModuleName,
			})
			return
		}
		if errors.Is(err, topology.ErrModuleServiceNotFound) || errors.Is(err, topology.ErrServiceContractNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
			return
		}
		if errors.Is(err, topology.ErrDuplicateImplKey) || errors.Is(err, topology.ErrServiceNameOccupiedByContract) ||
			errors.Is(err, topology.ErrContractImplProcessConflict) || errors.Is(err, topology.ErrDuplicateModuleService) {
			c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
			return
		}
		if errors.Is(err, topology.ErrInvalidServiceNameFormat) || errors.Is(err, topology.ErrInvalidProtoServiceNameFormat) || errors.Is(err, topology.ErrInvalidImplKey) {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	reloadDecoderRegistryForProductQuietly(productID)
	protodoc.InvalidateDocCacheForProduct(models.DB, productID)
	recordAudit(c, "update", commonModels.AuditLevelP2, fmt.Sprintf("更新供给服务契约 [%s]", after.ServiceName), "module_service", after.ID, after.ServiceName, before, after)
	c.JSON(http.StatusOK, after)
}

// DeleteModuleService DELETE /api/arch/module-services/:serviceId (AdminOnly)
func DeleteModuleService(c *gin.Context) {
	serviceID, err := strconv.ParseUint(c.Param("serviceId"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的服务契约 ID"})
		return
	}

	productID := GetProductID(c)
	var svcCheck models.ModuleService
	if findErr := applyProductScope(models.DB, productID).Select("id").First(&svcCheck, serviceID).Error; findErr != nil {
		if errors.Is(findErr, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": topology.ErrModuleServiceNotFound.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": findErr.Error()})
		return
	}

	deleted, err := topology.DeleteModuleService(models.DB, serviceID)
	if err != nil {
		if errors.Is(err, topology.ErrModuleServiceNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
			return
		}
		if errors.Is(err, topology.ErrServiceHasDependencies) {
			c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	reloadDecoderRegistryForProductQuietly(productID)
	protodoc.InvalidateDocCacheForProduct(models.DB, productID)
	recordAudit(c, "delete", commonModels.AuditLevelP1, fmt.Sprintf("删除供给服务契约 [%s]", deleted.ServiceName), "module_service", deleted.ID, deleted.ServiceName, deleted, nil)
	c.JSON(http.StatusOK, gin.H{"message": "供给服务契约已删除"})
}

// ListModuleDependencies GET /api/arch/modules/:id/dependencies
func ListModuleDependencies(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的模块 ID"})
		return
	}

	var modCheck models.Module
	if findErr := applyModuleProductScope(models.DB, GetProductID(c)).Select("id").First(&modCheck, id).Error; findErr != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": topology.ErrModuleNotFound.Error()})
		return
	}

	deps, err := topology.ListModuleDependencies(models.DB, id)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询服务依赖关系失败"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"items": deps})
}

// CreateModuleDependency POST /api/arch/modules/:id/dependencies (AdminOnly)
func CreateModuleDependency(c *gin.Context) {
	uc := commonAuth.GetUserContext(c)
	moduleID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的模块 ID"})
		return
	}

	var req ModuleDependencyReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数不合法"})
		return
	}

	productID := GetProductID(c)
	var modCheck models.Module
	if findErr := applyModuleProductScope(models.DB, productID).Select("id").First(&modCheck, moduleID).Error; findErr != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": topology.ErrModuleNotFound.Error()})
		return
	}
	if sid := req.ServiceID.Uint64Ptr(); sid != nil && *sid > 0 {
		var msCnt int64
		if err := applyProductScope(models.DB.Model(&models.ModuleService{}), productID).Where("id = ?", *sid).Count(&msCnt).Error; err != nil || msCnt == 0 {
			c.JSON(http.StatusNotFound, gin.H{"error": topology.ErrModuleServiceNotFound.Error()})
			return
		}
	}

	var contractID *uint64
	if req.ContractID != nil && req.ContractID.Uint64() > 0 {
		cid := req.ContractID.Uint64()
		var scCnt int64
		if err := applyProductScope(models.DB.Model(&models.ServiceContract{}), productID).Where("id = ?", cid).Count(&scCnt).Error; err != nil || scCnt == 0 {
			c.JSON(http.StatusNotFound, gin.H{"error": topology.ErrServiceContractNotFound.Error()})
			return
		}
		contractID = &cid
	}

	item, err := topology.CreateModuleDependency(models.DB, topology.ModuleDependencyInput{
		ConsumerModuleID: moduleID,
		IsExternal:       req.IsExternal,
		ExternalSystem:   req.ExternalSystem,
		ExternalService:  req.ExternalService,
		ServiceID:        req.ServiceID.Uint64Ptr(),
		ContractID:       contractID,
		Description:      req.Description,
		OperatorID:       uc.UserID,
	})
	if err != nil {
		if writeArchLayerOrCycleError(c, err) {
			return
		}
		if errors.Is(err, topology.ErrDuplicateDependency) || errors.Is(err, topology.ErrDuplicateContractDependency) {
			c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
			return
		}
		if errors.Is(err, topology.ErrSelfDependency) || errors.Is(err, topology.ErrInvalidExternalDependency) ||
			errors.Is(err, topology.ErrContractLibNoDepend) {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		if errors.Is(err, topology.ErrModuleNotFound) || errors.Is(err, topology.ErrModuleServiceNotFound) ||
			errors.Is(err, topology.ErrServiceContractNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	recordAudit(c, "create", commonModels.AuditLevelP2, fmt.Sprintf("添加服务依赖 [模块ID:%d]", moduleID), "module_dependency", item.ID, fmt.Sprintf("dep_%d", item.ID), nil, item)
	c.JSON(http.StatusCreated, item)
}

// DeleteModuleDependency DELETE /api/arch/module-dependencies/:depId (AdminOnly)
func DeleteModuleDependency(c *gin.Context) {
	depID, err := strconv.ParseUint(c.Param("depId"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的依赖关系 ID"})
		return
	}

	var depCheck models.ModuleDependency
	if findErr := applyProductScope(models.DB, GetProductID(c)).Select("id").First(&depCheck, depID).Error; findErr != nil {
		if errors.Is(findErr, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": topology.ErrModuleDependencyNotFound.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": findErr.Error()})
		return
	}

	deleted, err := topology.DeleteModuleDependency(models.DB, depID)
	if err != nil {
		if errors.Is(err, topology.ErrModuleDependencyNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	recordAudit(c, "delete", commonModels.AuditLevelP1, fmt.Sprintf("解除服务依赖 [ID:%d]", deleted.ID), "module_dependency", deleted.ID, fmt.Sprintf("dep_%d", deleted.ID), deleted, nil)
	c.JSON(http.StatusOK, gin.H{"message": "服务依赖关系已解除"})
}

// ListAvailableServices GET /api/arch/services/available
func ListAvailableServices(c *gin.Context) {
	excludeModID, _ := strconv.ParseUint(c.Query("exclude_module_id"), 10, 64)
	items, err := topology.ListAvailableServices(models.DB, excludeModID, GetProductID(c))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询可用服务列表失败"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

// --- Service Contract Handlers (ADR-16, M20) ---

// ListServiceContracts GET /api/arch/service-contracts
func ListServiceContracts(c *gin.Context) {
	page, pageSize := parsePagination(c)
	var definerModID uint64
	if defStr := c.Query("definer_module_id"); defStr != "" {
		definerModID, _ = strconv.ParseUint(defStr, 10, 64)
	}

	filter := topology.ServiceContractFilter{
		ProductID:       GetProductID(c),
		DefinerModuleID: definerModID,
		ServiceName:     strings.TrimSpace(c.Query("service_name")),
		Search:          strings.TrimSpace(c.Query("search")),
		Page:            page,
		PageSize:        pageSize,
	}

	items, total, err := topology.ListServiceContracts(models.DB, filter)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询多实现服务契约列表失败: " + err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"items":     items,
		"total":     total,
		"page":      page,
		"page_size": pageSize,
	})
}

// GetServiceContract GET /api/arch/service-contracts/:id
func GetServiceContract(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的契约 ID"})
		return
	}

	detail, err := topology.GetServiceContract(models.DB, id, GetProductID(c))
	if err != nil {
		if errors.Is(err, topology.ErrServiceContractNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询服务契约详情失败: " + err.Error()})
		return
	}

	c.JSON(http.StatusOK, detail)
}

// CreateServiceContract POST /api/arch/service-contracts (AdminOnly)
func CreateServiceContract(c *gin.Context) {
	uc := commonAuth.GetUserContext(c)
	var req ServiceContractReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数不合法: " + err.Error()})
		return
	}

	productID := GetProductID(c)
	var defModCheck models.Module
	if findErr := applyModuleProductScope(models.DB, productID).Select("id").First(&defModCheck, req.DefinerModuleID.Uint64()).Error; findErr != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": topology.ErrModuleNotFound.Error()})
		return
	}

	contract, err := topology.CreateServiceContract(models.DB, topology.ServiceContractInput{
		ProductID:       productID,
		ServiceName:     req.ServiceName,
		DefinerModuleID: req.DefinerModuleID.Uint64(),
		ProvideMode:     req.ProvideMode,
		ImplKeyLabel:    req.ImplKeyLabel,
		Description:     req.Description,
		OperatorID:      uc.UserID,
	})
	if err != nil {
		if errors.Is(err, topology.ErrServiceNameOccupiedByExclusive) || errors.Is(err, topology.ErrServiceNameOccupiedByContract) {
			c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
			return
		}
		if errors.Is(err, topology.ErrModuleNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
			return
		}
		if errors.Is(err, topology.ErrDefinerNotContractLib) || errors.Is(err, topology.ErrInvalidContractServiceName) {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	reloadDecoderRegistryForProductQuietly(productID)
	protodoc.InvalidateDocCacheForProduct(models.DB, productID)
	recordAudit(c, "create", commonModels.AuditLevelP2, fmt.Sprintf("创建多实现服务契约 [%s]", contract.ServiceName), "service_contract", contract.ID, contract.ServiceName, nil, contract)
	c.JSON(http.StatusCreated, contract)
}

// UpdateServiceContract PUT /api/arch/service-contracts/:id (AdminOnly)
func UpdateServiceContract(c *gin.Context) {
	uc := commonAuth.GetUserContext(c)
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的契约 ID"})
		return
	}

	var req UpdateServiceContractReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数不合法: " + err.Error()})
		return
	}

	productID := GetProductID(c)
	before, after, err := topology.UpdateServiceContract(models.DB, id, topology.UpdateServiceContractInput{
		ImplKeyLabel: req.ImplKeyLabel,
		Description:  req.Description,
		OperatorID:   uc.UserID,
	}, productID)
	if err != nil {
		if errors.Is(err, topology.ErrServiceContractNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	reloadDecoderRegistryForProductQuietly(productID)
	protodoc.InvalidateDocCacheForProduct(models.DB, productID)
	recordAudit(c, "update", commonModels.AuditLevelP2, fmt.Sprintf("更新多实现服务契约 [%s]", after.ServiceName), "service_contract", after.ID, after.ServiceName, before, after)
	c.JSON(http.StatusOK, after)
}

// DeleteServiceContract DELETE /api/arch/service-contracts/:id (AdminOnly)
func DeleteServiceContract(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的契约 ID"})
		return
	}

	productID := GetProductID(c)
	deleted, err := topology.DeleteServiceContract(models.DB, id, productID)
	if err != nil {
		if errors.Is(err, topology.ErrServiceContractNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
			return
		}
		if errors.Is(err, topology.ErrContractHasImplementations) || errors.Is(err, topology.ErrContractHasDependencies) {
			c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	reloadDecoderRegistryForProductQuietly(productID)
	protodoc.InvalidateDocCacheForProduct(models.DB, productID)
	recordAudit(c, "delete", commonModels.AuditLevelP1, fmt.Sprintf("删除多实现服务契约 [%s]", deleted.ServiceName), "service_contract", deleted.ID, deleted.ServiceName, deleted, nil)
	c.JSON(http.StatusOK, gin.H{"message": "服务契约已删除"})
}

// ConvertExclusiveToMultiImplContract POST /api/arch/service-contracts/convert (AdminOnly, ADR-16 §7.4)
func ConvertExclusiveToMultiImplContract(c *gin.Context) {
	uc := commonAuth.GetUserContext(c)
	var req ConvertExclusiveContractReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数不合法: " + err.Error()})
		return
	}

	var definerID uint64
	if req.DefinerModuleID.Uint64() > 0 {
		definerID = req.DefinerModuleID.Uint64()
	} else if req.TargetDefinerModuleID.Uint64() > 0 {
		definerID = req.TargetDefinerModuleID.Uint64()
	}
	initialImplKey := req.InitialImplKey
	if strings.TrimSpace(initialImplKey) == "" {
		initialImplKey = req.ImplKeyAlias
	}
	convertDeps := req.ConvertDependentsToDispatch || req.SwitchDependentsAlias

	productID := GetProductID(c)
	var msCheck models.ModuleService
	if findErr := applyProductScope(models.DB, productID).Select("id").First(&msCheck, req.ServiceID.Uint64()).Error; findErr != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": topology.ErrModuleServiceNotFound.Error()})
		return
	}
	var defCheck models.Module
	if findErr := applyModuleProductScope(models.DB, productID).Select("id").First(&defCheck, definerID).Error; findErr != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": topology.ErrModuleNotFound.Error()})
		return
	}

	contract, svc, err := topology.ConvertExclusiveToMultiImplContract(models.DB, topology.ConvertExclusiveContractInput{
		ServiceID:                   req.ServiceID.Uint64(),
		DefinerModuleID:             definerID,
		ImplKeyLabel:                req.ImplKeyLabel,
		InitialImplKey:              initialImplKey,
		ConvertDependentsToDispatch: convertDeps,
		Description:                 req.Description,
		OperatorID:                  uc.UserID,
	})
	if err != nil {
		if writeArchLayerOrCycleError(c, err) {
			return
		}
		if errors.Is(err, topology.ErrModuleNotFound) || errors.Is(err, topology.ErrModuleServiceNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
			return
		}
		if errors.Is(err, topology.ErrDefinerNotContractLib) || errors.Is(err, topology.ErrInvalidImplKey) ||
			errors.Is(err, topology.ErrNotExclusiveService) {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		if errors.Is(err, topology.ErrServiceNameOccupiedByContract) {
			c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	reloadDecoderRegistryForProductQuietly(productID)
	protodoc.InvalidateDocCacheForProduct(models.DB, productID)
	recordAudit(c, "create", commonModels.AuditLevelP1, fmt.Sprintf("独占服务升级为多实现契约 [%s]", contract.ServiceName), "service_contract", contract.ID, contract.ServiceName, nil, contract)
	c.JSON(http.StatusOK, gin.H{
		"contract": contract,
		"service":  svc,
	})
}

// AttachExclusiveToMultiImplContract POST /api/arch/service-contracts/:id/attach (AdminOnly, ADR-16 v2.0)
func AttachExclusiveToMultiImplContract(c *gin.Context) {
	uc := commonAuth.GetUserContext(c)
	contractID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || contractID == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的契约 ID"})
		return
	}

	var req AttachExclusiveContractReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数不合法: " + err.Error()})
		return
	}

	productID := GetProductID(c)
	var scCheck models.ServiceContract
	if findErr := applyProductScope(models.DB, productID).Select("id").First(&scCheck, contractID).Error; findErr != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": topology.ErrServiceContractNotFound.Error()})
		return
	}
	var msCheck models.ModuleService
	if findErr := applyProductScope(models.DB, productID).Select("id").First(&msCheck, req.ServiceID.Uint64()).Error; findErr != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": topology.ErrModuleServiceNotFound.Error()})
		return
	}

	contract, svc, convertedDeps, err := topology.AttachExclusiveToMultiImplContract(models.DB, topology.AttachExclusiveToContractInput{
		ContractID:                  contractID,
		ServiceID:                   req.ServiceID.Uint64(),
		ImplKey:                     req.ImplKey,
		ConvertDependentsToDispatch: req.ConvertDependentsToDispatch,
		OperatorID:                  uc.UserID,
	})
	if err != nil {
		if writeArchLayerOrCycleError(c, err) {
			return
		}
		if errors.Is(err, topology.ErrServiceContractNotFound) || errors.Is(err, topology.ErrModuleServiceNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
			return
		}
		if errors.Is(err, topology.ErrInvalidImplKey) || errors.Is(err, topology.ErrNotExclusiveService) {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		if errors.Is(err, topology.ErrDuplicateImplKey) || errors.Is(err, topology.ErrModuleAlreadyImplementsContract) ||
			errors.Is(err, topology.ErrContractImplProcessConflict) {
			c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	reloadDecoderRegistryForProductQuietly(productID)
	protodoc.InvalidateDocCacheForProduct(models.DB, productID)
	recordAudit(c, "update", commonModels.AuditLevelP1, fmt.Sprintf("独占服务 [%s] 归入多实现契约 [%s]", svc.ServiceName, contract.ServiceName), "service_contract", contract.ID, contract.ServiceName, nil, svc)
	c.JSON(http.StatusOK, gin.H{
		"contract":               contract,
		"implementation":         svc,
		"converted_dependencies": convertedDeps,
	})
}

// GetTopologyGraph GET /api/arch/topology/graph
func GetTopologyGraph(c *gin.Context) {
	view := strings.ToUpper(strings.TrimSpace(c.DefaultQuery("view", topology.TopologyViewLogical)))
	if view != topology.TopologyViewLogical && view != topology.TopologyViewPhysical {
		c.JSON(http.StatusBadRequest, gin.H{"error": "静态拓扑视角参数非法，仅允许 LOGICAL 或 PHYSICAL"})
		return
	}

	productID := GetProductID(c)
	var envAgentID uint64
	if envAgentIDStr := c.Query("env_agent_id"); envAgentIDStr != "" {
		parsed, err := strconv.ParseUint(envAgentIDStr, 10, 64)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "非法的 env_agent_id"})
			return
		}
		// ScopeReadGuard: 普通用户仅能叠加 SHARED Agent 或本人 PRIVATE Agent
		uc := commonAuth.GetUserContext(c)
		isAdmin := isCurrentUserAdmin(uc)
		agent, findErr := findAgentInProduct(models.DB, productID, parsed)
		if findErr != nil {
			c.JSON(http.StatusNotFound, gin.H{"error": "指定的叠加环境 Agent 不存在"})
			return
		}
		if !isAdmin && agent.Scope == models.ScopePrivate && (agent.OwnerID == nil || *agent.OwnerID != uc.UserID) {
			c.JSON(http.StatusForbidden, gin.H{"error": "无权访问他人的私有 Agent 环境"})
			return
		}
		envAgentID = parsed
	}

	res, err := topology.BuildTopologyGraphForProduct(models.DB, productID, view, envAgentID)
	if err != nil {
		if errors.Is(err, topology.ErrInvalidTopologyView) {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "构建架构拓扑图失败: " + err.Error()})
		return
	}

	etag := fmt.Sprintf("\"%s\"", res.ModelVersion)
	c.Header("ETag", etag)
	c.Header("Cache-Control", "private, no-cache")

	ifNoneMatch := c.GetHeader("If-None-Match")
	if ifNoneMatch != "" {
		cleaned := strings.Trim(strings.TrimPrefix(ifNoneMatch, "W/"), "\"")
		if cleaned == res.ModelVersion {
			c.Status(http.StatusNotModified)
			return
		}
	}

	c.JSON(http.StatusOK, res)
}

// GetStaticTopology GET /api/arch/topology/static
func GetStaticTopology(c *gin.Context) {
	view := strings.ToUpper(strings.TrimSpace(c.DefaultQuery("view", topology.TopologyViewLogical)))
	if view != topology.TopologyViewLogical && view != topology.TopologyViewPhysical {
		c.JSON(http.StatusBadRequest, gin.H{"error": "静态拓扑视角参数非法，仅允许 LOGICAL 或 PHYSICAL"})
		return
	}

	var subsystemID *uint64
	if sidStr := c.Query("subsystem_id"); sidStr != "" {
		if sid, err := strconv.ParseUint(sidStr, 10, 64); err == nil {
			subsystemID = &sid
		}
	}

	res, err := topology.BuildStaticTopology(models.DB, view, subsystemID, GetProductID(c))
	if err != nil {
		if errors.Is(err, topology.ErrInvalidTopologyView) {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	if res != nil {
		if res.Nodes == nil {
			res.Nodes = make([]topology.StaticTopologyNode, 0)
		}
		if res.Edges == nil {
			res.Edges = make([]topology.StaticTopologyEdge, 0)
		}
	}

	c.JSON(http.StatusOK, res)
}

// ListClaimableProtoServices GET /api/arch/proto-services/claimable
func ListClaimableProtoServices(c *gin.Context) {
	items, err := topology.ListClaimableProtoServices(models.DB, GetProductID(c))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询可认领 Proto 服务列表失败: " + err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

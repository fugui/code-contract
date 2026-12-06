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
	"gorm.io/gorm/clause"
)

// ArchProfileUpsertReq PUT /api/arch/profiles/:elementId 请求体 (ADR-36 §6.2)
type ArchProfileUpsertReq struct {
	LayerLevel *int    `json:"layer_level"`
	ModuleKind *string `json:"module_kind"`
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

// --- code-bench 平台逻辑架构只读树与 Profile 扩展 Handlers (ADR-36 M54) ---

// GetArchElementsTree GET /api/arch/elements/tree
func GetArchElementsTree(c *gin.Context) {
	productID := GetProductID(c)
	search := strings.TrimSpace(c.Query("search"))

	// 惰性对账：确保 DETACHED 状态与缓存展示快照及时收敛
	if reconciler := topology.NewArchElementSyncReconciler(models.DB, nil); reconciler != nil {
		_, _ = reconciler.ReconcileProduct(c.Request.Context(), productID)
	}

	resp, err := topology.BuildProductElementsTree(models.DB, productID, search)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "构建产品逻辑架构树失败: " + err.Error()})
		return
	}
	c.JSON(http.StatusOK, resp)
}

// UpsertArchProfileHandler PUT /api/arch/profiles/:elementId (AdminOnly)
func UpsertArchProfileHandler(c *gin.Context) {
	uc := commonAuth.GetUserContext(c)
	elemID, err := strconv.ParseUint(c.Param("elementId"), 10, 32)
	if err != nil || elemID == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的平台架构元素 ID"})
		return
	}

	var req ArchProfileUpsertReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数不合法: " + err.Error()})
		return
	}

	productID := GetProductID(c)
	prof, err := topology.UpsertArchProfile(models.DB, productID, uint(elemID), topology.UpsertArchProfileInput{
		LayerLevel: req.LayerLevel,
		ModuleKind: req.ModuleKind,
		OperatorID: uc.UserID,
	})
	if err != nil {
		if writeArchLayerOrCycleError(c, err) {
			return
		}
		if errors.Is(err, topology.ErrElementNotFound) || errors.Is(err, topology.ErrModuleNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
			return
		}
		if errors.Is(err, topology.ErrElementDetached) ||
			errors.Is(err, topology.ErrContractLibNoProcess) ||
			errors.Is(err, topology.ErrContractLibNoProvide) ||
			errors.Is(err, topology.ErrContractLibNoDepend) ||
			errors.Is(err, topology.ErrContractLibCannotSwitchToBusiness) {
			c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
			return
		}
		if errors.Is(err, topology.ErrElementTypeInvalid) {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	protodoc.InvalidateDocCacheForProduct(models.DB, productID)
	recordAudit(c, "upsert_arch_profile", commonModels.AuditLevelP1, fmt.Sprintf("更新架构元素 #%d 契约扩展属性 (layer=%d, kind=%s)", elemID, prof.LayerLevel, prof.ModuleKind), "arch_profile", prof.ID, prof.CachedIdentifier, nil, prof)
	c.JSON(http.StatusOK, prof)
}

// --- 兼容期只读查询 Handlers（数据唯一真值源已切换至 architecture_elements + contract_arch_profiles） ---

type compatSubsystemDTO struct {
	ID          uint         `json:"id"`
	ProductID   uint         `json:"product_id"`
	Code        string       `json:"code"`
	Name        string       `json:"name"`
	OwnerID     *uint        `json:"owner_id,omitempty"`
	Owner       *models.User `json:"owner,omitempty"`
	LayerLevel  int          `json:"layer_level"`
	Description string       `json:"description"`
}

type compatGroupTreeNode struct {
	ID          uint                   `json:"id"`
	SubsystemID uint                   `json:"subsystem_id"`
	ParentID    *uint                  `json:"parent_id,omitempty"`
	Code        string                 `json:"code"`
	Name        string                 `json:"name"`
	Level       int                    `json:"level"`
	Description string                 `json:"description"`
	Children    []*compatGroupTreeNode `json:"children"`
}

type compatModuleDTO struct {
	ID             uint                `json:"id"`
	SubsystemID    uint                `json:"subsystem_id"`
	SubsystemName  string              `json:"subsystem_name,omitempty"`
	GroupID        *uint               `json:"group_id,omitempty"`
	Code           string              `json:"code"`
	Name           string              `json:"name"`
	OwnerID        *uint               `json:"owner_id,omitempty"`
	Owner          *models.User        `json:"owner,omitempty"`
	ArchProcessID  *uint64             `json:"arch_process_id,omitempty"`
	ArchProcessIDs []uint64            `json:"arch_process_ids,omitempty"`
	ArchProcess    *models.ArchProcess `json:"arch_process,omitempty"`
	ModuleKind     string              `json:"module_kind"`
	LayerLevel     int                 `json:"layer_level"`
	EffectiveLayer int                 `json:"effective_layer"`
	Status         string              `json:"status"`
	Description    string              `json:"description"`
}

func loadSanitizedUsersMap(ids []uint) map[uint]*models.User {
	out := make(map[uint]*models.User)
	if len(ids) == 0 {
		return out
	}
	var users []models.User
	if err := models.DB.Select("id", "username", "name", "role").Where("id IN ?", ids).Find(&users).Error; err == nil {
		for i := range users {
			u := users[i]
			out[u.ID] = &u
		}
	}
	return out
}

// ListSubsystems GET /api/arch/subsystems (只读兼容入口)
func ListSubsystems(c *gin.Context) {
	page, pageSize := parsePagination(c)
	search := strings.ToLower(strings.TrimSpace(c.Query("search")))
	var ownerFilter uint
	if ownerIDStr := c.Query("owner_id"); ownerIDStr != "" {
		if oid, err := strconv.ParseUint(ownerIDStr, 10, 32); err == nil {
			ownerFilter = uint(oid)
		}
	}

	productID := GetProductID(c)
	snap, err := topology.LoadProductArchSnapshot(models.DB, productID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询子系统列表失败"})
		return
	}

	ownerIDs := make([]uint, 0)
	filtered := make([]models.PlatformArchElement, 0)
	for _, el := range snap.Elements {
		if el.Type != models.ArchElemTypeSubsystem {
			continue
		}
		if ownerFilter > 0 && (el.OwnerID == nil || *el.OwnerID != ownerFilter) {
			continue
		}
		if search != "" {
			if !strings.Contains(strings.ToLower(el.Identifier), search) && !strings.Contains(strings.ToLower(el.DisplayName()), search) {
				continue
			}
		}
		filtered = append(filtered, el)
		if el.OwnerID != nil && *el.OwnerID > 0 {
			ownerIDs = append(ownerIDs, *el.OwnerID)
		}
	}

	usersMap := loadSanitizedUsersMap(ownerIDs)
	total := int64(len(filtered))
	offset := (page - 1) * pageSize
	items := make([]compatSubsystemDTO, 0)
	if offset < len(filtered) {
		end := offset + pageSize
		if end > len(filtered) {
			end = len(filtered)
		}
		for _, el := range filtered[offset:end] {
			layer := 0
			if prof, ok := snap.ProfilesByElemID[el.ID]; ok {
				layer = prof.LayerLevel
			}
			var owner *models.User
			if el.OwnerID != nil {
				owner = usersMap[*el.OwnerID]
			}
			items = append(items, compatSubsystemDTO{
				ID:          el.ID,
				ProductID:   productID,
				Code:        el.Identifier,
				Name:        el.DisplayName(),
				OwnerID:     el.OwnerID,
				Owner:       owner,
				LayerLevel:  layer,
				Description: el.Description,
			})
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"items":     items,
		"total":     total,
		"page":      page,
		"page_size": pageSize,
	})
}

// GetFunctionalGroupTree GET /api/arch/functional-groups/tree?subsystem_id=... (只读兼容入口)
func GetFunctionalGroupTree(c *gin.Context) {
	subsystemID, err := strconv.ParseUint(c.Query("subsystem_id"), 10, 32)
	if err != nil || subsystemID == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "subsystem_id 参数必填且必须合法"})
		return
	}

	productID := GetProductID(c)
	snap, err := topology.LoadProductArchSnapshot(models.DB, productID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	subEl, exists := snap.ElementsByID[uint(subsystemID)]
	if !exists || subEl.Type != models.ArchElemTypeSubsystem {
		c.JSON(http.StatusNotFound, gin.H{"error": topology.ErrSubsystemNotFound.Error()})
		return
	}

	nodeMap := make(map[uint]*compatGroupTreeNode)
	for _, el := range snap.Elements {
		if el.Type != models.ArchElemTypeGroup {
			continue
		}
		sub := snap.SubsystemOf(el.ID)
		if sub == nil || sub.ID != uint(subsystemID) {
			continue
		}
		var parentGrpID *uint
		if el.ParentID != nil && *el.ParentID != uint(subsystemID) {
			p := *el.ParentID
			parentGrpID = &p
		}
		nodeMap[el.ID] = &compatGroupTreeNode{
			ID:          el.ID,
			SubsystemID: uint(subsystemID),
			ParentID:    parentGrpID,
			Code:        el.Identifier,
			Name:        el.DisplayName(),
			Level:       1,
			Description: el.Description,
			Children:    make([]*compatGroupTreeNode, 0),
		}
	}

	roots := make([]*compatGroupTreeNode, 0)
	for _, el := range snap.Elements {
		node, ok := nodeMap[el.ID]
		if !ok {
			continue
		}
		if node.ParentID != nil {
			if p, hasP := nodeMap[*node.ParentID]; hasP {
				node.Level = p.Level + 1
				p.Children = append(p.Children, node)
				continue
			}
		}
		roots = append(roots, node)
	}

	c.JSON(http.StatusOK, gin.H{
		"subsystem_id": subsystemID,
		"tree":         roots,
	})
}

// ListModules GET /api/arch/modules (只读兼容入口)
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
	search := strings.ToLower(strings.TrimSpace(c.Query("search")))

	productID := GetProductID(c)
	snap, err := topology.LoadProductArchSnapshot(models.DB, productID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询模块列表失败"})
		return
	}

	var subFilter, grpFilter uint
	if subsystemIDStr != "" {
		if sid, pErr := strconv.ParseUint(subsystemIDStr, 10, 32); pErr == nil {
			subFilter = uint(sid)
		}
	}
	if groupIDStr != "" {
		if gid, pErr := strconv.ParseUint(groupIDStr, 10, 32); pErr == nil {
			grpFilter = uint(gid)
		}
	}
	var apFilter uint64
	if archProcessIDStr != "" {
		if pid, pErr := strconv.ParseUint(archProcessIDStr, 10, 64); pErr == nil {
			apFilter = pid
		}
	}

	isUnderGroup := func(elem models.PlatformArchElement, targetGrpID uint, recursive bool) bool {
		if elem.ParentID == nil {
			return false
		}
		if !recursive {
			return *elem.ParentID == targetGrpID
		}
		cur := elem.ParentID
		visited := map[uint]bool{elem.ID: true}
		for cur != nil && *cur > 0 {
			if *cur == targetGrpID {
				return true
			}
			if visited[*cur] {
				return false
			}
			visited[*cur] = true
			p, ok := snap.ElementsByID[*cur]
			if !ok {
				return false
			}
			cur = p.ParentID
		}
		return false
	}

	filtered := make([]models.PlatformArchElement, 0)
	ownerIDs := make([]uint, 0)
	apIDs := make([]uint64, 0)
	for _, el := range snap.Elements {
		if el.Type != models.ArchElemTypeModule {
			continue
		}
		if subFilter > 0 {
			sub := snap.SubsystemOf(el.ID)
			if sub == nil || sub.ID != subFilter {
				continue
			}
		}
		if grpFilter > 0 && !isUnderGroup(el, grpFilter, includeDescendants) {
			continue
		}
		boundAPs := snap.BoundArchProcessIDs(el.ID)
		if unassignedOnly && len(boundAPs) > 0 {
			continue
		}
		if !unassignedOnly && apFilter > 0 {
			matched := false
			for _, pid := range boundAPs {
				if pid == apFilter {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		if search != "" {
			if !strings.Contains(strings.ToLower(el.Identifier), search) && !strings.Contains(strings.ToLower(el.DisplayName()), search) {
				continue
			}
		}
		filtered = append(filtered, el)
		if el.OwnerID != nil && *el.OwnerID > 0 {
			ownerIDs = append(ownerIDs, *el.OwnerID)
		}
		if len(boundAPs) > 0 {
			apIDs = append(apIDs, boundAPs[0])
		}
	}

	usersMap := loadSanitizedUsersMap(ownerIDs)
	apMap := make(map[uint64]*models.ArchProcess)
	if len(apIDs) > 0 {
		var aps []models.ArchProcess
		if err := models.DB.Preload("Group").Where("id IN ?", apIDs).Find(&aps).Error; err == nil {
			for i := range aps {
				ap := aps[i]
				apMap[ap.ID] = &ap
			}
		}
	}

	total := int64(len(filtered))
	offset := (page - 1) * pageSize
	items := make([]compatModuleDTO, 0)
	if offset < len(filtered) {
		end := offset + pageSize
		if end > len(filtered) {
			end = len(filtered)
		}
		for _, el := range filtered[offset:end] {
			items = append(items, buildCompatModuleDTO(snap, el, usersMap, apMap))
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"items":     items,
		"total":     total,
		"page":      page,
		"page_size": pageSize,
	})
}

func buildCompatModuleDTO(snap *topology.ProductArchSnapshot, el models.PlatformArchElement, usersMap map[uint]*models.User, apMap map[uint64]*models.ArchProcess) compatModuleDTO {
	var subID uint
	var subName string
	if sub := snap.SubsystemOf(el.ID); sub != nil {
		subID = sub.ID
		subName = sub.DisplayName()
	}
	var grpID *uint
	if el.ParentID != nil {
		if p, ok := snap.ElementsByID[*el.ParentID]; ok && p.Type == models.ArchElemTypeGroup {
			g := p.ID
			grpID = &g
		}
	}
	ownLayer := 0
	if prof, ok := snap.ProfilesByElemID[el.ID]; ok {
		ownLayer = prof.LayerLevel
	}
	boundAPs := snap.BoundArchProcessIDs(el.ID)
	var primaryAP *uint64
	var apObj *models.ArchProcess
	if len(boundAPs) > 0 {
		first := boundAPs[0]
		primaryAP = &first
		apObj = apMap[first]
	}
	var owner *models.User
	if el.OwnerID != nil {
		owner = usersMap[*el.OwnerID]
	}
	return compatModuleDTO{
		ID:             el.ID,
		SubsystemID:    subID,
		SubsystemName:  subName,
		GroupID:        grpID,
		Code:           el.Identifier,
		Name:           el.DisplayName(),
		OwnerID:        el.OwnerID,
		Owner:          owner,
		ArchProcessID:  primaryAP,
		ArchProcessIDs: boundAPs,
		ArchProcess:    apObj,
		ModuleKind:     snap.ModuleKind(el.ID),
		LayerLevel:     ownLayer,
		EffectiveLayer: snap.EffectiveLayer(el.ID),
		Status:         snap.ProfileStatus(el.ID),
		Description:    el.Description,
	}
}

// GetModule GET /api/arch/modules/:id (只读兼容入口)
func GetModule(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的模块 ID"})
		return
	}

	productID := GetProductID(c)
	elem, _, vErr := validateModuleElementInProduct(models.DB, productID, id)
	if vErr != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "功能模块不存在"})
		return
	}
	snap, _ := topology.LoadProductArchSnapshot(models.DB, productID)
	var ownerIDs []uint
	if elem.OwnerID != nil && *elem.OwnerID > 0 {
		ownerIDs = append(ownerIDs, *elem.OwnerID)
	}
	usersMap := loadSanitizedUsersMap(ownerIDs)
	apMap := make(map[uint64]*models.ArchProcess)
	if primaryAP := snap.PrimaryArchProcessID(elem.ID); primaryAP != nil {
		var ap models.ArchProcess
		if err := models.DB.Preload("Group").First(&ap, *primaryAP).Error; err == nil {
			apMap[ap.ID] = &ap
		}
	}
	modDTO := buildCompatModuleDTO(snap, *elem, usersMap, apMap)

	services, _ := topology.ListModuleServices(models.DB, id)
	dependencies, _ := topology.ListModuleDependencies(models.DB, id)

	c.JSON(http.StatusOK, gin.H{
		"module":       modDTO,
		"services":     services,
		"dependencies": dependencies,
	})
}

// --- Module Process Binding Handlers ---

// BindModuleProcess POST /api/arch/modules/:id/process-binding (AdminOnly, M55 将迁移至 /api/arch/bindings)
func BindModuleProcess(c *gin.Context) {
	uc := commonAuth.GetUserContext(c)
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
	elem, prof, vErr := validateModuleElementInProduct(models.DB, productID, id)
	if vErr != nil {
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

	if prof != nil && prof.ModuleKind == models.ModuleKindContractLib && targetArchProcID != nil {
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
		if err := topology.AssertContractImplProcessDisjoint(models.DB, id, nil, targetArchProcID); err != nil {
			if errors.Is(err, topology.ErrContractImplProcessConflict) {
				c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
				return
			}
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
	}

	err = models.DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("module_element_id = ?", elem.ID).Delete(&models.ModuleProcessBinding{}).Error; err != nil {
			return err
		}
		if targetArchProcID != nil {
			b := models.ModuleProcessBinding{
				ProductID:       productID,
				ModuleElementID: elem.ID,
				ArchProcessID:   *targetArchProcID,
				BindingSource:   models.BindingSourceManual,
				CreatedBy:       uc.UserID,
			}
			return tx.Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: "module_element_id"}, {Name: "arch_process_id"}},
				DoNothing: true,
			}).Create(&b).Error
		}
		return nil
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "保存模块架构进程绑定失败: " + err.Error()})
		return
	}

	snap, _ := topology.LoadProductArchSnapshot(models.DB, productID)
	apMap := make(map[uint64]*models.ArchProcess)
	if targetArchProcID != nil {
		var ap models.ArchProcess
		if err := models.DB.Preload("Group").First(&ap, *targetArchProcID).Error; err == nil {
			apMap[ap.ID] = &ap
		}
	}
	var ownerIDs []uint
	if elem.OwnerID != nil && *elem.OwnerID > 0 {
		ownerIDs = append(ownerIDs, *elem.OwnerID)
	}
	modDTO := buildCompatModuleDTO(snap, *elem, loadSanitizedUsersMap(ownerIDs), apMap)
	recordAudit(c, "update", commonModels.AuditLevelP2, fmt.Sprintf("变更模块 [%s] 标准架构进程绑定", elem.DisplayName()), "module", uint64(elem.ID), elem.DisplayName(), nil, modDTO)
	c.JSON(http.StatusOK, modDTO)
}

// --- Module Service & Dependency Handlers ---

// ListModuleServices GET /api/arch/modules/:id/services
func ListModuleServices(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的模块 ID"})
		return
	}

	if _, _, findErr := validateModuleElementInProduct(models.DB, GetProductID(c), id); findErr != nil {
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
	if _, _, findErr := validateModuleElementInProduct(models.DB, productID, moduleID); findErr != nil {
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

	if _, _, findErr := validateModuleElementInProduct(models.DB, GetProductID(c), id); findErr != nil {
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
	if _, _, findErr := validateModuleElementInProduct(models.DB, productID, moduleID); findErr != nil {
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
	if _, _, findErr := validateModuleElementInProduct(models.DB, productID, req.DefinerModuleID.Uint64()); findErr != nil {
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
	if _, _, findErr := validateModuleElementInProduct(models.DB, productID, definerID); findErr != nil {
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

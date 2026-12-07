package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	commonAuth "code-common/backend/auth"
	commonModels "code-common/backend/models"
	"code-contract/internal/server/discovery"
	"code-contract/internal/server/topology"
	"code-contract/models"

	"github.com/gin-gonic/gin"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func loadAgentScopeMapForVisibility(productID uint) map[uint64]*models.Agent {
	var agents []models.Agent
	_ = applyProductScope(models.DB.Select("id", "scope", "owner_id"), productID).Find(&agents).Error
	res := make(map[uint64]*models.Agent, len(agents))
	for i := range agents {
		ag := agents[i]
		res[ag.ID] = &ag
	}
	return res
}

var pgrpCodeRegex = regexp.MustCompile(`^[A-Z0-9_-]{2,64}$`)

// AutoPinnedOverrideDTO 默认端口变更冲突自动固化详情
type AutoPinnedOverrideDTO struct {
	ProcessID          uint64 `json:"process_id"`
	AgentID            uint64 `json:"agent_id"`
	OverrideListenPort int    `json:"override_listen_port"`
}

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

// ListArchProcessGroups GET /api/arch/process-groups
func ListArchProcessGroups(c *gin.Context) {
	productID := GetProductID(c)
	search := strings.TrimSpace(c.Query("search"))
	query := applyProductScope(models.DB.Model(&models.ArchProcessGroup{}), productID)
	if search != "" {
		s := "%" + search + "%"
		query = query.Where("code ILIKE ? OR name ILIKE ?", s, s)
	}

	var groups []models.ArchProcessGroup
	if err := query.Order("sort_order ASC, id ASC").Find(&groups).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询物理进程组列表失败: " + err.Error()})
		return
	}

	// 统计各组下标准进程数量
	type countResult struct {
		GroupID *uint64 `gorm:"column:group_id"`
		Count   int     `gorm:"column:count"`
	}
	var counts []countResult
	_ = applyProductScope(models.DB.Model(&models.ArchProcess{}), productID).
		Select("group_id, count(*) as count").
		Where("group_id IS NOT NULL").
		Group("group_id").
		Scan(&counts).Error
	countMap := make(map[uint64]int)
	for _, cr := range counts {
		if cr.GroupID != nil {
			countMap[*cr.GroupID] = cr.Count
		}
	}

	type ArchProcessGroupDTO struct {
		models.ArchProcessGroup
		ProcessCount int `json:"process_count"`
	}

	res := make([]ArchProcessGroupDTO, len(groups))
	for i, g := range groups {
		res[i] = ArchProcessGroupDTO{
			ArchProcessGroup: g,
			ProcessCount:     countMap[g.ID],
		}
	}

	c.JSON(http.StatusOK, gin.H{"items": res})
}

// CreateArchProcessGroup POST /api/arch/process-groups (AdminOnly)
func CreateArchProcessGroup(c *gin.Context) {
	var req ArchProcessGroupReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数不合法: " + err.Error()})
		return
	}

	code := strings.ToUpper(strings.TrimSpace(req.Code))
	if !pgrpCodeRegex.MatchString(code) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "物理进程组编码格式非法，仅允许 2-64 位大写字母、数字、下划线及减号"})
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "物理进程组名称不能为空"})
		return
	}

	productID := GetProductID(c)
	// 查重
	var count int64
	if err := applyProductScope(models.DB.Model(&models.ArchProcessGroup{}), productID).Where("code = ?", code).Count(&count).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "检查编码重复失败"})
		return
	}
	if count > 0 {
		c.JSON(http.StatusConflict, gin.H{"error": fmt.Sprintf("物理进程组编码 [%s] 已存在", code)})
		return
	}
	if err := applyProductScope(models.DB.Model(&models.ArchProcessGroup{}), productID).Where("name = ?", name).Count(&count).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "检查名称重复失败"})
		return
	}
	if count > 0 {
		c.JSON(http.StatusConflict, gin.H{"error": fmt.Sprintf("物理进程组名称 [%s] 已存在", name)})
		return
	}

	uc := commonAuth.GetUserContext(c)
	grp := models.ArchProcessGroup{
		ProductID:   productID,
		Code:        code,
		Name:        name,
		SortOrder:   req.SortOrder,
		Description: req.Description,
		CreatedBy:   uc.UserID,
		UpdatedBy:   uc.UserID,
	}
	if err := models.DB.Create(&grp).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "创建物理进程组失败: " + err.Error()})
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

	productID := GetProductID(c)
	var existing models.ArchProcessGroup
	if err := applyProductScope(models.DB, productID).First(&existing, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "物理进程组不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询物理进程组失败"})
		return
	}

	code := strings.ToUpper(strings.TrimSpace(req.Code))
	if code != "" && code != existing.Code {
		if !pgrpCodeRegex.MatchString(code) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "物理进程组编码格式非法，仅允许 2-64 位大写字母、数字、下划线及减号"})
			return
		}
		var count int64
		applyProductScope(models.DB.Model(&models.ArchProcessGroup{}), productID).Where("code = ? AND id != ?", code, id).Count(&count)
		if count > 0 {
			c.JSON(http.StatusConflict, gin.H{"error": fmt.Sprintf("物理进程组编码 [%s] 已存在", code)})
			return
		}
		existing.Code = code
	}

	name := strings.TrimSpace(req.Name)
	if name != "" && name != existing.Name {
		var count int64
		applyProductScope(models.DB.Model(&models.ArchProcessGroup{}), productID).Where("name = ? AND id != ?", name, id).Count(&count)
		if count > 0 {
			c.JSON(http.StatusConflict, gin.H{"error": fmt.Sprintf("物理进程组名称 [%s] 已存在", name)})
			return
		}
		existing.Name = name
	}

	uc := commonAuth.GetUserContext(c)
	before := existing
	existing.SortOrder = req.SortOrder
	existing.Description = req.Description
	existing.UpdatedBy = uc.UserID

	if err := models.DB.Save(&existing).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "更新物理进程组失败: " + err.Error()})
		return
	}

	recordAudit(c, "update", commonModels.AuditLevelP2, fmt.Sprintf("更新架构物理进程组 [%s]", existing.Name), "arch_process_group", existing.ID, existing.Name, before, existing)
	c.JSON(http.StatusOK, existing)
}

// DeleteArchProcessGroup DELETE /api/arch/process-groups/:id (AdminOnly)
func DeleteArchProcessGroup(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的物理进程组 ID"})
		return
	}

	productID := GetProductID(c)
	var existing models.ArchProcessGroup
	if err := applyProductScope(models.DB, productID).First(&existing, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "物理进程组不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询物理进程组失败"})
		return
	}

	var procCount int64
	if err := applyProductScope(models.DB.Model(&models.ArchProcess{}), productID).Where("group_id = ?", id).Count(&procCount).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "检查关联进程失败"})
		return
	}
	if procCount > 0 {
		c.JSON(http.StatusConflict, gin.H{"error": "组下仍存在标准架构进程，禁止删除"})
		return
	}

	if err := models.DB.Delete(&existing).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "删除物理进程组失败: " + err.Error()})
		return
	}

	recordAudit(c, "delete", commonModels.AuditLevelP2, fmt.Sprintf("删除架构物理进程组 [%s]", existing.Name), "arch_process_group", existing.ID, existing.Name, existing, nil)
	c.JSON(http.StatusOK, gin.H{"message": "物理进程组已删除"})
}

func hydrateArchProcessModules(snap *topology.ProductArchSnapshot, ap *models.ArchProcess) {
	if ap == nil || snap == nil {
		return
	}
	mods := make([]models.ArchElementSummary, 0, len(ap.Bindings))
	for _, b := range ap.Bindings {
		if summary := snap.ModuleSummary(b.ModuleElementID); summary != nil {
			mods = append(mods, *summary)
		}
	}
	ap.Modules = mods
}

// GetArchProcessTree GET /api/arch/processes/tree
func GetArchProcessTree(c *gin.Context) {
	productID := GetProductID(c)
	search := strings.TrimSpace(c.Query("search"))

	var groups []models.ArchProcessGroup
	gQuery := applyProductScope(models.DB.Model(&models.ArchProcessGroup{}), productID)
	if search != "" {
		s := "%" + search + "%"
		gQuery = gQuery.Where("code ILIKE ? OR name ILIKE ?", s, s)
	}
	if err := gQuery.Order("sort_order ASC, id ASC").Find(&groups).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询物理进程树失败: " + err.Error()})
		return
	}

	var processes []models.ArchProcess
	pQuery := applyProductScope(models.DB.Model(&models.ArchProcess{}), productID).Preload("Bindings")
	if search != "" {
		s := "%" + search + "%"
		pQuery = pQuery.Where("code ILIKE ? OR name ILIKE ?", s, s)
	}
	if err := pQuery.Order("sort_order ASC, id ASC").Find(&processes).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询进程列表失败: " + err.Error()})
		return
	}

	// 统计每个 ArchProcess 在所有环境下的挂载实例总数
	type mountCountResult struct {
		ArchProcessID uint64 `gorm:"column:arch_process_id"`
		Count         int    `gorm:"column:count"`
	}
	var mountCounts []mountCountResult
	_ = applyProcessProductScope(models.DB.Model(&models.Process{}), productID).Select("arch_process_id, count(*) as count").Group("arch_process_id").Scan(&mountCounts).Error
	mountMap := make(map[uint64]int)
	for _, mc := range mountCounts {
		mountMap[mc.ArchProcessID] = mc.Count
	}
	archSnap, _ := topology.LoadProductArchSnapshot(models.DB, productID)
	for i := range processes {
		hydrateArchProcessModules(archSnap, &processes[i])
	}

	// 组织二级树
	type ArchProcessTreeNode struct {
		models.ArchProcess
		MountCount int `json:"mount_count"`
	}
	type ArchProcessGroupTreeNode struct {
		models.ArchProcessGroup
		Processes []ArchProcessTreeNode `json:"processes"`
	}

	uc := commonAuth.GetUserContext(c)
	isAdmin := isCurrentUserAdmin(uc)
	userID := uint(0)
	if uc != nil {
		userID = uc.UserID
	}
	agentMap := loadAgentScopeMapForVisibility(productID)

	groupProcMap := make(map[uint64][]ArchProcessTreeNode)
	ungroupedProcs := make([]ArchProcessTreeNode, 0)
	for _, p := range processes {
		if !discovery.IsArchProcessVisibleToUser(p, agentMap, userID, isAdmin) {
			continue
		}
		node := ArchProcessTreeNode{
			ArchProcess: p,
			MountCount:  mountMap[p.ID],
		}
		if p.GroupID != nil && *p.GroupID > 0 {
			groupProcMap[*p.GroupID] = append(groupProcMap[*p.GroupID], node)
		} else {
			ungroupedProcs = append(ungroupedProcs, node)
		}
	}

	res := make([]ArchProcessGroupTreeNode, 0, len(groups)+1)
	for _, g := range groups {
		procs := groupProcMap[g.ID]
		if procs == nil {
			procs = []ArchProcessTreeNode{}
		}
		res = append(res, ArchProcessGroupTreeNode{
			ArchProcessGroup: g,
			Processes:        procs,
		})
	}
	if len(ungroupedProcs) > 0 {
		res = append(res, ArchProcessGroupTreeNode{
			ArchProcessGroup: models.ArchProcessGroup{
				ID:        0,
				ProductID: productID,
				Code:      "UNGROUPED",
				Name:      "未分组现网进程",
				SortOrder: 9999,
			},
			Processes: ungroupedProcs,
		})
	}

	// 统计孤立未分配至任何架构进程的业务模块
	var unassignedModuleCount int64
	if archSnap != nil {
		for _, el := range archSnap.Elements {
			if el.Type != models.ArchElemTypeModule {
				continue
			}
			if archSnap.ModuleKind(el.ID) == models.ModuleKindContractLib {
				continue
			}
			if len(archSnap.BoundArchProcessIDs(el.ID)) == 0 {
				unassignedModuleCount++
			}
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"tree":                    res,
		"items":                   res,
		"ungrouped_processes":     ungroupedProcs,
		"unassigned_module_count": unassignedModuleCount,
	})
}

// ListArchProcesses GET /api/arch/processes
func ListArchProcesses(c *gin.Context) {
	productID := GetProductID(c)
	page, pageSize := parsePagination(c)
	groupIDStr := c.Query("group_id")
	ungroupedOnly := strings.EqualFold(strings.TrimSpace(c.Query("ungrouped")), "true")
	moduleIDStr := c.Query("module_id")
	search := strings.TrimSpace(c.Query("search"))

	query := models.DB.Model(&models.ArchProcess{}).Preload("Group").Preload("Bindings").
		Where("contract_arch_processes.product_id = ?", productID)
	if ungroupedOnly {
		query = query.Where("contract_arch_processes.group_id IS NULL")
	} else if groupIDStr != "" {
		if gid, err := strconv.ParseUint(groupIDStr, 10, 64); err == nil {
			if gid == 0 {
				query = query.Where("contract_arch_processes.group_id IS NULL")
			} else {
				query = query.Where("group_id = ?", gid)
			}
		}
	}
	if moduleIDStr != "" {
		if mid, err := strconv.ParseUint(moduleIDStr, 10, 64); err == nil {
			query = query.Joins("JOIN contract_module_process_bindings mpb ON mpb.arch_process_id = contract_arch_processes.id").
				Where("mpb.module_element_id = ?", uint(mid))
		}
	}
	if search != "" {
		s := "%" + search + "%"
		query = query.Where("contract_arch_processes.code ILIKE ? OR contract_arch_processes.name ILIKE ?", s, s)
	}

	uc := commonAuth.GetUserContext(c)
	isAdmin := isCurrentUserAdmin(uc)
	userID := uint(0)
	if uc != nil {
		userID = uc.UserID
	}
	agentMap := loadAgentScopeMapForVisibility(productID)

	var allItems []models.ArchProcess
	if err := query.Order("contract_arch_processes.sort_order ASC, contract_arch_processes.id ASC").
		Find(&allItems).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询标准进程列表失败"})
		return
	}

	visible := make([]models.ArchProcess, 0, len(allItems))
	for _, item := range allItems {
		if discovery.IsArchProcessVisibleToUser(item, agentMap, userID, isAdmin) {
			visible = append(visible, item)
		}
	}
	total := int64(len(visible))
	offset := (page - 1) * pageSize
	items := make([]models.ArchProcess, 0)
	if offset < len(visible) {
		end := offset + pageSize
		if end > len(visible) {
			end = len(visible)
		}
		items = visible[offset:end]
	}
	if archSnap, sErr := topology.LoadProductArchSnapshot(models.DB, productID); sErr == nil && archSnap != nil {
		for i := range items {
			hydrateArchProcessModules(archSnap, &items[i])
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"items":     items,
		"total":     total,
		"page":      page,
		"page_size": pageSize,
	})
}

// ArchProcessDetailDTO 标准架构进程详情及挂载血缘 DTO
type ArchProcessDetailDTO struct {
	ArchProcess      models.ArchProcess          `json:"arch_process"`
	Modules          []models.ArchElementSummary `json:"modules"`
	ProvidedServices []models.ModuleService      `json:"provided_services"`
	Dependencies     []models.ModuleDependency   `json:"dependencies"`
	AgentMounts      []models.Process            `json:"agent_mounts"`
}

// GetArchProcess GET /api/arch/processes/:id
func GetArchProcess(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的标准架构进程 ID"})
		return
	}

	productID := GetProductID(c)
	var archProc models.ArchProcess
	if err := applyProductScope(models.DB.Preload("Group").Preload("Bindings"), productID).First(&archProc, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "标准架构进程不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询标准架构进程失败"})
		return
	}

	uc := commonAuth.GetUserContext(c)
	isAdmin := isCurrentUserAdmin(uc)
	userID := uint(0)
	if uc != nil {
		userID = uc.UserID
	}
	if !discovery.IsArchProcessVisibleToUser(archProc, loadAgentScopeMapForVisibility(productID), userID, isAdmin) {
		c.JSON(http.StatusNotFound, gin.H{"error": "标准架构进程不存在"})
		return
	}

	archSnap, _ := topology.LoadProductArchSnapshot(models.DB, productID)
	hydrateArchProcessModules(archSnap, &archProc)

	// 查询该进程承载的功能模块所对外提供的服务与外部依赖
	moduleElemIDs := make([]uint, 0, len(archProc.Bindings))
	for _, b := range archProc.Bindings {
		moduleElemIDs = append(moduleElemIDs, b.ModuleElementID)
	}

	providedServices := make([]models.ModuleService, 0)
	dependencies := make([]models.ModuleDependency, 0)
	if len(moduleElemIDs) > 0 {
		_ = models.DB.Where("module_element_id IN ?", moduleElemIDs).Find(&providedServices).Error
		_ = models.DB.Preload("Service").Where("consumer_element_id IN ?", moduleElemIDs).Find(&dependencies).Error
		if archSnap != nil {
			for i := range providedServices {
				if providedServices[i].ModuleElementID != nil {
					providedServices[i].Module = archSnap.ModuleSummary(*providedServices[i].ModuleElementID)
				}
			}
			for i := range dependencies {
				dependencies[i].ConsumerModule = archSnap.ModuleSummary(dependencies[i].ConsumerElementID)
				if dependencies[i].ProviderElementID != nil {
					dependencies[i].ProviderModule = archSnap.ModuleSummary(*dependencies[i].ProviderElementID)
				}
			}
		}
	}

	// 查询多环境 Agent 挂载血缘，严格经 ScopeReadGuard 过滤！
	var allMounts []models.Process
	_ = applyProcessProductScope(models.DB.Preload("Agent.Owner"), productID).Where("arch_process_id = ?", id).Order("id ASC").Find(&allMounts).Error

	filteredMounts := make([]models.Process, 0, len(allMounts))
	for _, m := range allMounts {
		if m.Agent == nil {
			continue
		}
		// ScopeReadGuard: 普通用户绝不泄露他人 PRIVATE Agent 信息
		if !isAdmin && m.Agent.Scope == models.ScopePrivate && (m.Agent.OwnerID == nil || *m.Agent.OwnerID != uc.UserID) {
			continue
		}
		if m.Agent.Owner != nil {
			m.Agent.Owner.Email = "" // 脱敏
		}
		m.ArchProcess = &archProc
		m.FillFromArchProcess()
		filteredMounts = append(filteredMounts, m)
	}

	c.JSON(http.StatusOK, gin.H{
		"arch_process":      archProc,
		"modules":           archProc.Modules,
		"provided_services": providedServices,
		"dependencies":      dependencies,
		"agent_mounts":      filteredMounts,
	})
}

func validateCmdPattern(pattern string, listenPort int) error {
	trimmed := strings.TrimSpace(pattern)
	if listenPort == 0 && trimmed == "" {
		return errors.New("纯客户端进程 (端口 0) 必须提供默认命令行匹配特征以定位 PID")
	}
	if len(trimmed) > 256 {
		return errors.New("命令行匹配特征长度不能超过 256 字符")
	}
	if strings.HasPrefix(trimmed, "re:") {
		regexStr := strings.TrimPrefix(trimmed, "re:")
		if _, err := regexp.Compile(regexStr); err != nil {
			return fmt.Errorf("正则表达式语法错误: %w", err)
		}
	}
	return nil
}

// CreateArchProcess POST /api/arch/processes (AdminOnly)
func CreateArchProcess(c *gin.Context) {
	var req ArchProcessReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数不合法: " + err.Error()})
		return
	}

	productID := GetProductID(c)
	var groupIDPtr *uint64
	if req.GroupID != nil && req.GroupID.Uint64() > 0 {
		gid := req.GroupID.Uint64()
		var grp models.ArchProcessGroup
		if err := applyProductScope(models.DB, productID).First(&grp, gid).Error; err != nil {
			c.JSON(http.StatusNotFound, gin.H{"error": "所属物理进程组不存在"})
			return
		}
		groupIDPtr = &gid
	}

	code := strings.TrimSpace(req.Code)
	if code == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "标准架构进程编码不能为空"})
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "标准架构进程名称不能为空"})
		return
	}

	if req.DefaultListenPort < 0 || req.DefaultListenPort > 65535 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "默认监听端口必须在 0..65535 范围内"})
		return
	}

	if err := validateCmdPattern(req.DefaultCmdPattern, req.DefaultListenPort); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	// 查重 code
	var count int64
	applyProductScope(models.DB.Model(&models.ArchProcess{}), productID).Where("code = ?", code).Count(&count)
	if count > 0 {
		c.JSON(http.StatusConflict, gin.H{"error": fmt.Sprintf("标准架构进程编码 [%s] 已存在", code)})
		return
	}

	// 校验装载的平台模块属于当前产品且非 CONTRACT_LIB
	moduleIDs := []uint64(req.ModuleIDs)
	for _, mid := range moduleIDs {
		_, prof, mErr := validateModuleElementInProduct(models.DB, productID, mid)
		if mErr != nil {
			c.JSON(http.StatusNotFound, gin.H{"error": "部分功能模块不存在或不属于当前产品"})
			return
		}
		if prof != nil && prof.ModuleKind == models.ModuleKindContractLib {
			c.JSON(http.StatusBadRequest, gin.H{"error": topology.ErrContractLibNoProcess.Error()})
			return
		}
	}

	downstreamsJSON, _ := json.Marshal(req.DefaultExtraDownstreams)
	if req.DefaultExtraDownstreams == nil {
		downstreamsJSON = []byte("[]")
	}

	uc := commonAuth.GetUserContext(c)
	archProc := models.ArchProcess{
		ProductID:               productID,
		GroupID:                 groupIDPtr,
		Code:                    code,
		Name:                    name,
		DefaultListenPort:       req.DefaultListenPort,
		DefaultCmdPattern:       strings.TrimSpace(req.DefaultCmdPattern),
		DefaultExtraDownstreams: datatypes.JSON(downstreamsJSON),
		SortOrder:               req.SortOrder,
		Description:             req.Description,
		CreatedBy:               uc.UserID,
		UpdatedBy:               uc.UserID,
	}

	err := models.DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&archProc).Error; err != nil {
			return err
		}
		for _, mid := range moduleIDs {
			b := models.ModuleProcessBinding{
				ProductID:       productID,
				ModuleElementID: uint(mid),
				ArchProcessID:   archProc.ID,
				BindingSource:   models.BindingSourceManual,
				CreatedBy:       uc.UserID,
			}
			if err := tx.Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: "module_element_id"}, {Name: "arch_process_id"}},
				DoNothing: true,
			}).Create(&b).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "创建标准架构进程失败: " + err.Error()})
		return
	}

	_ = models.DB.Preload("Group").Preload("Bindings").First(&archProc, archProc.ID)
	if archSnap, sErr := topology.LoadProductArchSnapshot(models.DB, productID); sErr == nil && archSnap != nil {
		hydrateArchProcessModules(archSnap, &archProc)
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

	productID := GetProductID(c)
	var existing models.ArchProcess
	if err := applyProductScope(models.DB.Preload("Group").Preload("Bindings"), productID).First(&existing, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "标准架构进程不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询标准架构进程失败"})
		return
	}

	before := existing

	if req.GroupID != nil {
		groupID := req.GroupID.Uint64()
		if groupID == 0 {
			existing.GroupID = nil
		} else if existing.GroupIDVal() != groupID {
			var grp models.ArchProcessGroup
			if err := applyProductScope(models.DB, productID).First(&grp, groupID).Error; err != nil {
				c.JSON(http.StatusNotFound, gin.H{"error": "目标物理进程组不存在"})
				return
			}
			existing.GroupID = &groupID
		}
	}

	if req.Code != nil {
		code := strings.TrimSpace(*req.Code)
		if code == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "标准架构进程编码不能为空"})
			return
		}
		if code != existing.Code {
			var count int64
			if err := applyProductScope(models.DB.Model(&models.ArchProcess{}), productID).Where("code = ? AND id != ?", code, id).Count(&count).Error; err != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"error": "检查进程编码重复失败"})
				return
			}
			if count > 0 {
				c.JSON(http.StatusConflict, gin.H{"error": fmt.Sprintf("标准架构进程编码 [%s] 已存在", code)})
				return
			}
			existing.Code = code
		}
	}

	if req.Name != nil {
		name := strings.TrimSpace(*req.Name)
		if name == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "标准架构进程名称不能为空"})
			return
		}
		existing.Name = name
	}

	oldDefaultPort := existing.DefaultListenPort
	newDefaultPort := existing.DefaultListenPort
	if req.DefaultListenPort != nil {
		newDefaultPort = *req.DefaultListenPort
		if newDefaultPort < 0 || newDefaultPort > 65535 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "默认监听端口必须在 0..65535 范围内"})
			return
		}
	}

	cmdPattern := existing.DefaultCmdPattern
	if req.DefaultCmdPattern != nil {
		cmdPattern = strings.TrimSpace(*req.DefaultCmdPattern)
	}

	if req.DefaultListenPort != nil || req.DefaultCmdPattern != nil {
		if err := validateCmdPattern(cmdPattern, newDefaultPort); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
	}
	existing.DefaultCmdPattern = cmdPattern
	existing.DefaultListenPort = newDefaultPort

	// 校验新模块分配全部属于当前产品且非 CONTRACT_LIB
	var moduleIDs []uint64
	if req.ModuleIDs != nil {
		moduleIDs = []uint64(*req.ModuleIDs)
		for _, mid := range moduleIDs {
			_, prof, mErr := validateModuleElementInProduct(models.DB, productID, mid)
			if mErr != nil {
				c.JSON(http.StatusNotFound, gin.H{"error": "部分功能模块不存在或不属于当前产品"})
				return
			}
			if prof != nil && prof.ModuleKind == models.ModuleKindContractLib {
				c.JSON(http.StatusBadRequest, gin.H{"error": topology.ErrContractLibNoProcess.Error()})
				return
			}
		}
	}

	if req.DefaultExtraDownstreams != nil {
		downstreamsJSON := []byte("[]")
		if *req.DefaultExtraDownstreams != nil {
			marshaled, marshalErr := json.Marshal(*req.DefaultExtraDownstreams)
			if marshalErr != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": "解析下游端点列表失败"})
				return
			}
			downstreamsJSON = marshaled
		}
		existing.DefaultExtraDownstreams = datatypes.JSON(downstreamsJSON)
	}
	if req.SortOrder != nil {
		existing.SortOrder = *req.SortOrder
	}
	if req.Description != nil {
		existing.Description = *req.Description
	}

	uc := commonAuth.GetUserContext(c)
	existing.UpdatedBy = uc.UserID

	// 核心架构特性：默认端口冲突 auto_pinned 保护与单个数据库事务固化
	autoPinnedList := make([]AutoPinnedOverrideDTO, 0)

	txErr := models.DB.Transaction(func(tx *gorm.DB) error {
		// 1. 如果默认端口发生改变且非零，检查所有未设置 override_listen_port 的挂载实例
		if oldDefaultPort != newDefaultPort {
			var mounts []models.Process
			if err := tx.Where("arch_process_id = ?", existing.ID).Find(&mounts).Error; err != nil {
				return err
			}

			for _, m := range mounts {
				if m.OverrideListenPort != nil {
					// 已有本地覆盖端口，不受默认端口变更影响
					continue
				}

				if newDefaultPort > 0 {
					// 检查同机其他进程是否存在新默认端口冲突
					var conflictCount int64
					if err := tx.Model(&models.Process{}).
						Where("agent_id = ? AND csg_endpoint = ? AND id != ? AND effective_listen_port = ?", m.AgentID, m.CSGEndpoint, m.ID, newDefaultPort).
						Count(&conflictCount).Error; err != nil {
						return err
					}

					if conflictCount > 0 {
						// 触发冲突！单个数据库事务自动将该冲突实例的 override_listen_port 固化为原有效端口 (oldDefaultPort)
						pinned := m.EffectiveListenPort
						if pinned <= 0 {
							pinned = oldDefaultPort
						}
						if err := tx.Model(&models.Process{}).Where("id = ?", m.ID).Updates(map[string]any{
							"override_listen_port":  pinned,
							"effective_listen_port": pinned,
						}).Error; err != nil {
							return err
						}
						autoPinnedList = append(autoPinnedList, AutoPinnedOverrideDTO{
							ProcessID:          m.ID,
							AgentID:            m.AgentID,
							OverrideListenPort: pinned,
						})
					} else {
						// 无冲突，物化更新为新默认端口
						if err := tx.Model(&models.Process{}).Where("id = ?", m.ID).Update("effective_listen_port", newDefaultPort).Error; err != nil {
							return err
						}
					}
				} else {
					// 新端口为 0 (纯客户端)，直接更新物化有效端口为 0
					if err := tx.Model(&models.Process{}).Where("id = ?", m.ID).Update("effective_listen_port", 0).Error; err != nil {
						return err
					}
				}
			}
		}

		// 2. 保存 ArchProcess（跳过关联对象保存，防止预加载的旧 Group/Modules 回写覆盖 group_id 等外键）
		if err := tx.Omit(clause.Associations).Save(&existing).Error; err != nil {
			return err
		}

		// 3. 仅当请求显式携带 module_ids 时才更新模块装配关系，避免仅修改进程基本信息时误清空已绑定模块
		if req.ModuleIDs != nil {
			elemIDs := make([]uint, 0, len(moduleIDs)+1)
			elemIDs = append(elemIDs, 0)
			for _, mid := range moduleIDs {
				elemIDs = append(elemIDs, uint(mid))
			}
			if err := tx.Where("arch_process_id = ? AND module_element_id NOT IN ?", existing.ID, elemIDs).
				Delete(&models.ModuleProcessBinding{}).Error; err != nil {
				return err
			}
			for _, mid := range moduleIDs {
				b := models.ModuleProcessBinding{
					ProductID:       productID,
					ModuleElementID: uint(mid),
					ArchProcessID:   existing.ID,
					BindingSource:   models.BindingSourceManual,
					CreatedBy:       uc.UserID,
				}
				if err := tx.Clauses(clause.OnConflict{
					Columns:   []clause.Column{{Name: "module_element_id"}, {Name: "arch_process_id"}},
					DoNothing: true,
				}).Create(&b).Error; err != nil {
					return err
				}
			}
		}

		return nil
	})

	if txErr != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "更新标准架构进程失败: " + txErr.Error()})
		return
	}

	var updated models.ArchProcess
	if err := models.DB.Preload("Group").Preload("Bindings").First(&updated, existing.ID).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "重新加载标准架构进程失败"})
		return
	}
	if archSnap, sErr := topology.LoadProductArchSnapshot(models.DB, productID); sErr == nil && archSnap != nil {
		hydrateArchProcessModules(archSnap, &updated)
	}
	recordAudit(c, "update", commonModels.AuditLevelP2, fmt.Sprintf("更新标准架构进程 [%s]", updated.Name), "arch_process", updated.ID, updated.Name, before, updated)

	c.JSON(http.StatusOK, gin.H{
		"arch_process":          updated,
		"auto_pinned_overrides": autoPinnedList,
	})
}

var errBatchMoveMissingProcs = errors.New("部分标准架构进程不存在")

// BatchMoveArchProcesses POST /api/arch/processes/batch-move (AdminOnly)
func BatchMoveArchProcesses(c *gin.Context) {
	var req ArchProcessBatchMoveReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数不合法: " + err.Error()})
		return
	}

	seen := make(map[uint64]struct{}, len(req.ProcessIDs))
	uniqueIDs := make([]uint64, 0, len(req.ProcessIDs))
	for _, id := range req.ProcessIDs {
		if id == 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		uniqueIDs = append(uniqueIDs, id)
	}
	if len(uniqueIDs) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请选择至少一个待移动的标准架构进程"})
		return
	}

	targetGroupID := req.TargetGroupID.Uint64()
	if targetGroupID == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "目标物理进程组 ID 必填"})
		return
	}

	productID := GetProductID(c)
	var targetGroup models.ArchProcessGroup
	if err := applyProductScope(models.DB, productID).First(&targetGroup, targetGroupID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "目标物理进程组不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询目标物理进程组失败"})
		return
	}

	userID := uint(0)
	if uc := commonAuth.GetUserContext(c); uc != nil {
		userID = uc.UserID
	}

	var movedIDs []uint64
	var skippedCount int
	beforeGroups := make(map[uint64]uint64)

	txErr := models.DB.Transaction(func(tx *gorm.DB) error {
		var procs []models.ArchProcess
		if err := applyProductScope(tx, productID).Where("id IN ?", uniqueIDs).Find(&procs).Error; err != nil {
			return err
		}
		if len(procs) != len(uniqueIDs) {
			return errBatchMoveMissingProcs
		}

		toMoveIDs := make([]uint64, 0, len(procs))
		for _, p := range procs {
			if p.GroupIDVal() == targetGroupID {
				skippedCount++
				continue
			}
			beforeGroups[p.ID] = p.GroupIDVal()
			toMoveIDs = append(toMoveIDs, p.ID)
		}

		if len(toMoveIDs) > 0 {
			if err := tx.Model(&models.ArchProcess{}).
				Where("id IN ?", toMoveIDs).
				Updates(map[string]interface{}{
					"group_id":   targetGroupID,
					"updated_by": userID,
				}).Error; err != nil {
				return err
			}
		}
		movedIDs = toMoveIDs
		return nil
	})

	if txErr != nil {
		if errors.Is(txErr, errBatchMoveMissingProcs) {
			c.JSON(http.StatusNotFound, gin.H{"error": errBatchMoveMissingProcs.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "批量移动标准架构进程失败: " + txErr.Error()})
		return
	}

	if movedIDs == nil {
		movedIDs = []uint64{}
	}

	recordAudit(
		c,
		"batch_move",
		commonModels.AuditLevelP2,
		fmt.Sprintf("批量移动 %d 个标准架构进程至 [%s]", len(movedIDs), targetGroup.Name),
		"arch_process_group",
		targetGroup.ID,
		targetGroup.Name,
		map[string]interface{}{"process_origin_groups": beforeGroups},
		map[string]interface{}{"target_group_id": targetGroup.ID, "moved_ids": movedIDs, "skipped_count": skippedCount},
	)

	c.JSON(http.StatusOK, gin.H{
		"target_group_id":   targetGroup.ID,
		"target_group_name": targetGroup.Name,
		"moved_count":       len(movedIDs),
		"skipped_count":     skippedCount,
		"moved_ids":         movedIDs,
	})
}

// DeleteArchProcess DELETE /api/arch/processes/:id (AdminOnly)
func DeleteArchProcess(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的标准架构进程 ID"})
		return
	}

	productID := GetProductID(c)
	var existing models.ArchProcess
	if err := applyProductScope(models.DB, productID).First(&existing, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "标准架构进程不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询标准架构进程失败"})
		return
	}

	// 校验是否已被任何环境 Agent 挂载实例化
	var mountCount int64
	if err := models.DB.Model(&models.Process{}).Where("arch_process_id = ?", id).Count(&mountCount).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "检查挂载实例失败"})
		return
	}
	if mountCount > 0 {
		c.JSON(http.StatusConflict, gin.H{"error": "该标准架构进程已被宿主机 Agent 挂载实例化，禁止删除"})
		return
	}

	// 校验是否被历史重放任务引用
	var replayCount int64
	if err := models.DB.Model(&models.ReplayTask{}).Where("arch_process_id = ?", id).Count(&replayCount).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "检查重放任务引用失败"})
		return
	}
	if replayCount > 0 {
		c.JSON(http.StatusConflict, gin.H{"error": "该标准架构进程已被历史重放任务引用，禁止删除"})
		return
	}

	// 校验是否被黄金契约套件引用 (F-25, ADR-14)
	var suiteCount int64
	if err := models.DB.Model(&models.GoldenSuite{}).Where("arch_process_id = ?", id).Count(&suiteCount).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "检查黄金套件引用失败"})
		return
	}
	if suiteCount > 0 {
		c.JSON(http.StatusConflict, gin.H{"error": "该标准架构进程已被黄金契约套件引用，禁止删除"})
		return
	}

	// 级联清理该进程的 N:M 模块绑定
	_ = models.DB.Where("arch_process_id = ?", id).Delete(&models.ModuleProcessBinding{}).Error

	if err := models.DB.Delete(&existing).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "删除标准架构进程失败: " + err.Error()})
		return
	}

	recordAudit(c, "delete", commonModels.AuditLevelP2, fmt.Sprintf("删除标准架构进程 [%s]", existing.Name), "arch_process", existing.ID, existing.Name, existing, nil)
	c.JSON(http.StatusOK, gin.H{"message": "标准架构进程已删除"})
}

// PromoteArchProcessReq POST /api/admin/arch-processes/:id/promote 请求体（可选）
type PromoteArchProcessReq struct {
	Code string `json:"code"`
	Name string `json:"name"`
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

	productID := GetProductID(c)
	var archProc models.ArchProcess
	if err := applyProductScope(models.DB, productID).First(&archProc, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "标准架构进程不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询标准架构进程失败"})
		return
	}

	if archProc.Lifecycle == models.ArchProcLifecycleConfirmed {
		c.JSON(http.StatusConflict, gin.H{"error": "该标准架构进程已处于 CONFIRMED 状态"})
		return
	}

	before := archProc
	targetCode := strings.TrimSpace(req.Code)
	if targetCode == "" {
		candidate := archProc.Code
		if archProc.OriginAgentID != nil && *archProc.OriginAgentID > 0 {
			pfx := fmt.Sprintf("prv%d-", *archProc.OriginAgentID)
			candidate = strings.TrimPrefix(candidate, pfx)
		}
		base := discovery.NormalizeArchProcessCode(candidate)
		targetCode = base
		for suffix := 0; suffix < 64; suffix++ {
			if suffix > 0 {
				targetCode = fmt.Sprintf("%s-%d", base, suffix+1)
			}
			var cnt int64
			_ = applyProductScope(models.DB.Model(&models.ArchProcess{}), productID).Where("code = ? AND id != ?", targetCode, archProc.ID).Count(&cnt).Error
			if cnt == 0 {
				break
			}
		}
	} else {
		var dup int64
		_ = applyProductScope(models.DB.Model(&models.ArchProcess{}), productID).Where("code = ? AND id != ?", targetCode, archProc.ID).Count(&dup).Error
		if dup > 0 {
			c.JSON(http.StatusConflict, gin.H{"error": fmt.Sprintf("标准进程编码 %q 已被占用", targetCode)})
			return
		}
	}

	uc := commonAuth.GetUserContext(c)
	userID := uint(0)
	if uc != nil {
		userID = uc.UserID
	}
	updates := map[string]interface{}{
		"lifecycle":  models.ArchProcLifecycleConfirmed,
		"code":       targetCode,
		"updated_by": userID,
	}
	if strings.TrimSpace(req.Name) != "" {
		updates["name"] = strings.TrimSpace(req.Name)
	}
	if err := models.DB.Model(&models.ArchProcess{}).Where("id = ?", archProc.ID).Updates(updates).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "提升标准架构进程失败: " + err.Error()})
		return
	}

	_ = models.DB.Preload("Group").First(&archProc, archProc.ID).Error
	recordAudit(c, "promote_arch_process", commonModels.AuditLevelP1, fmt.Sprintf("将试用标准进程 [%s] 提升为全局 CONFIRMED (%s)", before.Code, archProc.Code), "arch_process", archProc.ID, archProc.Name, before, archProc)

	c.JSON(http.StatusOK, gin.H{"arch_process": archProc})
}

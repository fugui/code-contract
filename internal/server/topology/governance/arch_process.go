package governance

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"code-contract/internal/server/topology/archsnap"
	"code-contract/models"

	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ArchProcessError 表示标准架构进程服务层携带 HTTP 状态码的业务错误。
type ArchProcessError struct {
	Status  int
	Message string
}

func (e *ArchProcessError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

func newArchProcessError(status int, msg string) *ArchProcessError {
	return &ArchProcessError{Status: status, Message: msg}
}

var pgrpCodeRegex = regexp.MustCompile(`^[A-Z0-9_-]{2,64}$`)

// AutoPinnedOverrideDTO 默认端口变更冲突自动固化详情。
type AutoPinnedOverrideDTO struct {
	ProcessID          uint64 `json:"process_id"`
	AgentID            uint64 `json:"agent_id"`
	OverrideListenPort int    `json:"override_listen_port"`
}

// ArchProcessGroupDTO 物理进程组及标准进程数量 DTO。
type ArchProcessGroupDTO struct {
	models.ArchProcessGroup
	ProcessCount int `json:"process_count"`
}

// ArchProcessTreeNode 标准架构进程树节点。
type ArchProcessTreeNode struct {
	models.ArchProcess
	MountCount int `json:"mount_count"`
}

// ArchProcessGroupTreeNode 物理进程组二级树节点。
type ArchProcessGroupTreeNode struct {
	models.ArchProcessGroup
	Processes []ArchProcessTreeNode `json:"processes"`
}

// ArchProcessTreeResult 标准架构进程树响应数据。
type ArchProcessTreeResult struct {
	Tree                  []ArchProcessGroupTreeNode
	UngroupedProcesses    []ArchProcessTreeNode
	UnassignedModuleCount int64
}

// ArchProcessDetailDTO 标准架构进程详情及挂载血缘 DTO。
type ArchProcessDetailDTO struct {
	ArchProcess      models.ArchProcess          `json:"arch_process"`
	Modules          []models.ArchElementSummary `json:"modules"`
	ProvidedServices []models.ModuleService      `json:"provided_services"`
	Dependencies     []models.ModuleDependency   `json:"dependencies"`
	AgentMounts      []models.Process            `json:"agent_mounts"`
}

// ArchProcessGroupInput 物理进程组创建/更新参数。
type ArchProcessGroupInput struct {
	Code        string
	Name        string
	SortOrder   int
	Description string
}

// CreateArchProcessInput 标准架构进程创建参数。
type CreateArchProcessInput struct {
	GroupID                 *uint64
	Code                    string
	Name                    string
	DefaultListenPort       int
	DefaultCmdPattern       string
	DefaultExtraDownstreams []string
	ModuleIDs               []uint64
	SortOrder               int
	Description             string
}

// UpdateArchProcessInput 标准架构进程局部更新参数。
type UpdateArchProcessInput struct {
	GroupID                 *uint64
	Code                    *string
	Name                    *string
	DefaultListenPort       *int
	DefaultCmdPattern       *string
	DefaultExtraDownstreams *[]string
	ModuleIDs               *[]uint64
	SortOrder               *int
	Description             *string
}

// ListArchProcessesInput 分页查询标准进程过滤参数。
type ListArchProcessesInput struct {
	ProductID     uint
	Page          int
	PageSize      int
	GroupID       *uint64
	UngroupedOnly bool
	ModuleID      *uint64
	Search        string
	UserID        uint
	IsAdmin       bool
}

// ListArchProcessesResult 分页查询标准进程结果。
type ListArchProcessesResult struct {
	Items    []models.ArchProcess
	Total    int64
	Page     int
	PageSize int
}

// BatchMoveArchProcessesResult 批量移动标准进程结果。
type BatchMoveArchProcessesResult struct {
	TargetGroup  models.ArchProcessGroup
	MovedIDs     []uint64
	SkippedCount int
	BeforeGroups map[uint64]uint64
}

func applyArchProductScope(db *gorm.DB, productID uint) *gorm.DB {
	return db.Where("product_id = ?", productID)
}

func applyArchProcessScope(db *gorm.DB, productID uint) *gorm.DB {
	return db.Where("EXISTS (SELECT 1 FROM contract_agents a WHERE a.id = contract_processes.agent_id AND a.product_id = ?)", productID)
}

func loadAgentScopeMapForVisibility(db *gorm.DB, productID uint) map[uint64]*models.Agent {
	var agents []models.Agent
	_ = applyArchProductScope(db.Select("id", "scope", "owner_id"), productID).Find(&agents).Error
	res := make(map[uint64]*models.Agent, len(agents))
	for i := range agents {
		ag := agents[i]
		res[ag.ID] = &ag
	}
	return res
}

func hydrateArchProcessModules(snap *archsnap.ProductArchSnapshot, ap *models.ArchProcess) {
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

// ValidateCmdPattern 校验默认命令行匹配模式（纯客户端端口为 0 时必填）。
func ValidateCmdPattern(pattern string, listenPort int) error {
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

// ListArchProcessGroups 查询物理进程组列表并统计各组下标准进程数。
func ListArchProcessGroups(db *gorm.DB, productID uint, search string) ([]ArchProcessGroupDTO, error) {
	query := applyArchProductScope(db.Model(&models.ArchProcessGroup{}), productID)
	if s := strings.TrimSpace(search); s != "" {
		pat := "%" + s + "%"
		query = query.Where("code ILIKE ? OR name ILIKE ?", pat, pat)
	}

	var groups []models.ArchProcessGroup
	if err := query.Order("sort_order ASC, id ASC").Find(&groups).Error; err != nil {
		return nil, newArchProcessError(http.StatusInternalServerError, "查询物理进程组列表失败: "+err.Error())
	}

	type countResult struct {
		GroupID *uint64 `gorm:"column:group_id"`
		Count   int     `gorm:"column:count"`
	}
	var counts []countResult
	_ = applyArchProductScope(db.Model(&models.ArchProcess{}), productID).
		Select("group_id, count(*) as count").
		Where("group_id IS NOT NULL").
		Group("group_id").
		Scan(&counts).Error
	countMap := make(map[uint64]int, len(counts))
	for _, cr := range counts {
		if cr.GroupID != nil {
			countMap[*cr.GroupID] = cr.Count
		}
	}

	res := make([]ArchProcessGroupDTO, len(groups))
	for i, g := range groups {
		res[i] = ArchProcessGroupDTO{
			ArchProcessGroup: g,
			ProcessCount:     countMap[g.ID],
		}
	}
	return res, nil
}

// CreateArchProcessGroup 创建物理进程组。
func CreateArchProcessGroup(db *gorm.DB, productID uint, userID uint, in ArchProcessGroupInput) (*models.ArchProcessGroup, error) {
	code := strings.ToUpper(strings.TrimSpace(in.Code))
	if !pgrpCodeRegex.MatchString(code) {
		return nil, newArchProcessError(http.StatusBadRequest, "物理进程组编码格式非法，仅允许 2-64 位大写字母、数字、下划线及减号")
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return nil, newArchProcessError(http.StatusBadRequest, "物理进程组名称不能为空")
	}

	var count int64
	if err := applyArchProductScope(db.Model(&models.ArchProcessGroup{}), productID).Where("code = ?", code).Count(&count).Error; err != nil {
		return nil, newArchProcessError(http.StatusInternalServerError, "检查编码重复失败")
	}
	if count > 0 {
		return nil, newArchProcessError(http.StatusConflict, fmt.Sprintf("物理进程组编码 [%s] 已存在", code))
	}
	if err := applyArchProductScope(db.Model(&models.ArchProcessGroup{}), productID).Where("name = ?", name).Count(&count).Error; err != nil {
		return nil, newArchProcessError(http.StatusInternalServerError, "检查名称重复失败")
	}
	if count > 0 {
		return nil, newArchProcessError(http.StatusConflict, fmt.Sprintf("物理进程组名称 [%s] 已存在", name))
	}

	grp := models.ArchProcessGroup{
		ProductID:   productID,
		Code:        code,
		Name:        name,
		SortOrder:   in.SortOrder,
		Description: in.Description,
		CreatedBy:   userID,
		UpdatedBy:   userID,
	}
	if err := db.Create(&grp).Error; err != nil {
		return nil, newArchProcessError(http.StatusInternalServerError, "创建物理进程组失败: "+err.Error())
	}
	return &grp, nil
}

// UpdateArchProcessGroup 更新物理进程组。
func UpdateArchProcessGroup(db *gorm.DB, productID uint, groupID uint64, userID uint, in ArchProcessGroupInput) (models.ArchProcessGroup, models.ArchProcessGroup, error) {
	var existing models.ArchProcessGroup
	if err := applyArchProductScope(db, productID).First(&existing, groupID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return existing, existing, newArchProcessError(http.StatusNotFound, "物理进程组不存在")
		}
		return existing, existing, newArchProcessError(http.StatusInternalServerError, "查询物理进程组失败")
	}

	before := existing
	code := strings.ToUpper(strings.TrimSpace(in.Code))
	if code != "" && code != existing.Code {
		if !pgrpCodeRegex.MatchString(code) {
			return before, existing, newArchProcessError(http.StatusBadRequest, "物理进程组编码格式非法，仅允许 2-64 位大写字母、数字、下划线及减号")
		}
		var count int64
		applyArchProductScope(db.Model(&models.ArchProcessGroup{}), productID).Where("code = ? AND id != ?", code, groupID).Count(&count)
		if count > 0 {
			return before, existing, newArchProcessError(http.StatusConflict, fmt.Sprintf("物理进程组编码 [%s] 已存在", code))
		}
		existing.Code = code
	}

	name := strings.TrimSpace(in.Name)
	if name != "" && name != existing.Name {
		var count int64
		applyArchProductScope(db.Model(&models.ArchProcessGroup{}), productID).Where("name = ? AND id != ?", name, groupID).Count(&count)
		if count > 0 {
			return before, existing, newArchProcessError(http.StatusConflict, fmt.Sprintf("物理进程组名称 [%s] 已存在", name))
		}
		existing.Name = name
	}

	existing.SortOrder = in.SortOrder
	existing.Description = in.Description
	existing.UpdatedBy = userID
	if err := db.Save(&existing).Error; err != nil {
		return before, existing, newArchProcessError(http.StatusInternalServerError, "更新物理进程组失败: "+err.Error())
	}
	return before, existing, nil
}

// DeleteArchProcessGroup 删除空物理进程组。
func DeleteArchProcessGroup(db *gorm.DB, productID uint, groupID uint64) (models.ArchProcessGroup, error) {
	var existing models.ArchProcessGroup
	if err := applyArchProductScope(db, productID).First(&existing, groupID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return existing, newArchProcessError(http.StatusNotFound, "物理进程组不存在")
		}
		return existing, newArchProcessError(http.StatusInternalServerError, "查询物理进程组失败")
	}

	var procCount int64
	if err := applyArchProductScope(db.Model(&models.ArchProcess{}), productID).Where("group_id = ?", groupID).Count(&procCount).Error; err != nil {
		return existing, newArchProcessError(http.StatusInternalServerError, "检查关联进程失败")
	}
	if procCount > 0 {
		return existing, newArchProcessError(http.StatusConflict, "组下仍存在标准架构进程，禁止删除")
	}

	if err := db.Delete(&existing).Error; err != nil {
		return existing, newArchProcessError(http.StatusInternalServerError, "删除物理进程组失败: "+err.Error())
	}
	return existing, nil
}

// GetArchProcessTree 组装物理进程组 -> 标准架构进程的二级树，并统计未分配模块数。
func GetArchProcessTree(db *gorm.DB, productID uint, search string, userID uint, isAdmin bool) (*ArchProcessTreeResult, error) {
	s := strings.TrimSpace(search)
	var groups []models.ArchProcessGroup
	gQuery := applyArchProductScope(db.Model(&models.ArchProcessGroup{}), productID)
	if s != "" {
		pat := "%" + s + "%"
		gQuery = gQuery.Where("code ILIKE ? OR name ILIKE ?", pat, pat)
	}
	if err := gQuery.Order("sort_order ASC, id ASC").Find(&groups).Error; err != nil {
		return nil, newArchProcessError(http.StatusInternalServerError, "查询物理进程树失败: "+err.Error())
	}

	var processes []models.ArchProcess
	pQuery := applyArchProductScope(db.Model(&models.ArchProcess{}), productID).Preload("Bindings")
	if s != "" {
		pat := "%" + s + "%"
		pQuery = pQuery.Where("code ILIKE ? OR name ILIKE ?", pat, pat)
	}
	if err := pQuery.Order("sort_order ASC, id ASC").Find(&processes).Error; err != nil {
		return nil, newArchProcessError(http.StatusInternalServerError, "查询进程列表失败: "+err.Error())
	}

	type mountCountResult struct {
		ArchProcessID uint64 `gorm:"column:arch_process_id"`
		Count         int    `gorm:"column:count"`
	}
	var mountCounts []mountCountResult
	_ = applyArchProcessScope(db.Model(&models.Process{}), productID).
		Select("arch_process_id, count(*) as count").
		Group("arch_process_id").
		Scan(&mountCounts).Error
	mountMap := make(map[uint64]int, len(mountCounts))
	for _, mc := range mountCounts {
		mountMap[mc.ArchProcessID] = mc.Count
	}

	archSnap, _ := archsnap.LoadProductArchSnapshot(db, productID)
	for i := range processes {
		hydrateArchProcessModules(archSnap, &processes[i])
	}

	agentMap := loadAgentScopeMapForVisibility(db, productID)
	groupProcMap := make(map[uint64][]ArchProcessTreeNode)
	ungroupedProcs := make([]ArchProcessTreeNode, 0)
	for _, p := range processes {
		if !archsnap.IsArchProcessVisibleToUser(p, agentMap, userID, isAdmin) {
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

	return &ArchProcessTreeResult{
		Tree:                  res,
		UngroupedProcesses:    ungroupedProcs,
		UnassignedModuleCount: unassignedModuleCount,
	}, nil
}

// ListArchProcesses 分页查询对调用者可见的标准架构进程。
func ListArchProcesses(db *gorm.DB, in ListArchProcessesInput) (*ListArchProcessesResult, error) {
	query := db.Model(&models.ArchProcess{}).Preload("Group").Preload("Bindings").
		Where("contract_arch_processes.product_id = ?", in.ProductID)
	if in.UngroupedOnly {
		query = query.Where("contract_arch_processes.group_id IS NULL")
	} else if in.GroupID != nil {
		if *in.GroupID == 0 {
			query = query.Where("contract_arch_processes.group_id IS NULL")
		} else {
			query = query.Where("group_id = ?", *in.GroupID)
		}
	}
	if in.ModuleID != nil {
		query = query.Joins("JOIN contract_module_process_bindings mpb ON mpb.arch_process_id = contract_arch_processes.id").
			Where("mpb.module_element_id = ?", uint(*in.ModuleID))
	}
	if s := strings.TrimSpace(in.Search); s != "" {
		pat := "%" + s + "%"
		query = query.Where("contract_arch_processes.code ILIKE ? OR contract_arch_processes.name ILIKE ?", pat, pat)
	}

	var allItems []models.ArchProcess
	if err := query.Order("contract_arch_processes.sort_order ASC, contract_arch_processes.id ASC").
		Find(&allItems).Error; err != nil {
		return nil, newArchProcessError(http.StatusInternalServerError, "查询标准进程列表失败")
	}

	agentMap := loadAgentScopeMapForVisibility(db, in.ProductID)
	visible := make([]models.ArchProcess, 0, len(allItems))
	for _, item := range allItems {
		if archsnap.IsArchProcessVisibleToUser(item, agentMap, in.UserID, in.IsAdmin) {
			visible = append(visible, item)
		}
	}
	total := int64(len(visible))
	offset := (in.Page - 1) * in.PageSize
	items := make([]models.ArchProcess, 0)
	if offset >= 0 && offset < len(visible) {
		end := offset + in.PageSize
		if end > len(visible) {
			end = len(visible)
		}
		items = visible[offset:end]
	}
	if archSnap, sErr := archsnap.LoadProductArchSnapshot(db, in.ProductID); sErr == nil && archSnap != nil {
		for i := range items {
			hydrateArchProcessModules(archSnap, &items[i])
		}
	}

	return &ListArchProcessesResult{
		Items:    items,
		Total:    total,
		Page:     in.Page,
		PageSize: in.PageSize,
	}, nil
}

// GetArchProcess 查询标准架构进程详情、承载服务、外部依赖及权限过滤后的 Agent 挂载实例。
func GetArchProcess(db *gorm.DB, productID uint, procID uint64, userID uint, isAdmin bool) (*ArchProcessDetailDTO, error) {
	var archProc models.ArchProcess
	if err := applyArchProductScope(db.Preload("Group").Preload("Bindings"), productID).First(&archProc, procID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, newArchProcessError(http.StatusNotFound, "标准架构进程不存在")
		}
		return nil, newArchProcessError(http.StatusInternalServerError, "查询标准架构进程失败")
	}

	if !archsnap.IsArchProcessVisibleToUser(archProc, loadAgentScopeMapForVisibility(db, productID), userID, isAdmin) {
		return nil, newArchProcessError(http.StatusNotFound, "标准架构进程不存在")
	}

	archSnap, _ := archsnap.LoadProductArchSnapshot(db, productID)
	hydrateArchProcessModules(archSnap, &archProc)

	moduleElemIDs := make([]uint, 0, len(archProc.Bindings))
	for _, b := range archProc.Bindings {
		moduleElemIDs = append(moduleElemIDs, b.ModuleElementID)
	}

	providedServices := make([]models.ModuleService, 0)
	dependencies := make([]models.ModuleDependency, 0)
	if len(moduleElemIDs) > 0 {
		_ = db.Where("module_element_id IN ?", moduleElemIDs).Find(&providedServices).Error
		_ = db.Preload("Service").Where("consumer_element_id IN ?", moduleElemIDs).Find(&dependencies).Error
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

	var allMounts []models.Process
	_ = applyArchProcessScope(db.Preload("Agent.Owner"), productID).Where("arch_process_id = ?", procID).Order("id ASC").Find(&allMounts).Error

	filteredMounts := make([]models.Process, 0, len(allMounts))
	for _, m := range allMounts {
		if m.Agent == nil {
			continue
		}
		if !isAdmin && m.Agent.Scope == models.ScopePrivate && (m.Agent.OwnerID == nil || *m.Agent.OwnerID != userID) {
			continue
		}
		if m.Agent.Owner != nil {
			m.Agent.Owner.Email = ""
		}
		m.ArchProcess = &archProc
		m.FillFromArchProcess()
		filteredMounts = append(filteredMounts, m)
	}

	return &ArchProcessDetailDTO{
		ArchProcess:      archProc,
		Modules:          archProc.Modules,
		ProvidedServices: providedServices,
		Dependencies:     dependencies,
		AgentMounts:      filteredMounts,
	}, nil
}

// CreateArchProcess 创建标准架构进程并建立模块绑定。
func CreateArchProcess(db *gorm.DB, productID uint, userID uint, in CreateArchProcessInput) (*models.ArchProcess, error) {
	var groupIDPtr *uint64
	if in.GroupID != nil && *in.GroupID > 0 {
		gid := *in.GroupID
		var grp models.ArchProcessGroup
		if err := applyArchProductScope(db, productID).First(&grp, gid).Error; err != nil {
			return nil, newArchProcessError(http.StatusNotFound, "所属物理进程组不存在")
		}
		groupIDPtr = &gid
	}

	code := strings.TrimSpace(in.Code)
	if code == "" {
		return nil, newArchProcessError(http.StatusBadRequest, "标准架构进程编码不能为空")
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return nil, newArchProcessError(http.StatusBadRequest, "标准架构进程名称不能为空")
	}
	if in.DefaultListenPort < 0 || in.DefaultListenPort > 65535 {
		return nil, newArchProcessError(http.StatusBadRequest, "默认监听端口必须在 0..65535 范围内")
	}
	if err := ValidateCmdPattern(in.DefaultCmdPattern, in.DefaultListenPort); err != nil {
		return nil, newArchProcessError(http.StatusBadRequest, err.Error())
	}

	var count int64
	applyArchProductScope(db.Model(&models.ArchProcess{}), productID).Where("code = ?", code).Count(&count)
	if count > 0 {
		return nil, newArchProcessError(http.StatusConflict, fmt.Sprintf("标准架构进程编码 [%s] 已存在", code))
	}

	for _, mid := range in.ModuleIDs {
		_, prof, mErr := archsnap.ResolveAndValidateModuleElement(db, productID, uint(mid))
		if mErr != nil {
			return nil, newArchProcessError(http.StatusNotFound, "部分功能模块不存在或不属于当前产品")
		}
		if prof != nil && prof.ModuleKind == models.ModuleKindContractLib {
			return nil, newArchProcessError(http.StatusBadRequest, archsnap.ErrContractLibNoProcess.Error())
		}
	}

	downstreamsJSON, _ := json.Marshal(in.DefaultExtraDownstreams)
	if in.DefaultExtraDownstreams == nil {
		downstreamsJSON = []byte("[]")
	}

	archProc := models.ArchProcess{
		ProductID:               productID,
		GroupID:                 groupIDPtr,
		Code:                    code,
		Name:                    name,
		DefaultListenPort:       in.DefaultListenPort,
		DefaultCmdPattern:       strings.TrimSpace(in.DefaultCmdPattern),
		DefaultExtraDownstreams: datatypes.JSON(downstreamsJSON),
		SortOrder:               in.SortOrder,
		Description:             in.Description,
		CreatedBy:               userID,
		UpdatedBy:               userID,
	}

	if err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&archProc).Error; err != nil {
			return err
		}
		for _, mid := range in.ModuleIDs {
			b := models.ModuleProcessBinding{
				ProductID:       productID,
				ModuleElementID: uint(mid),
				ArchProcessID:   archProc.ID,
				BindingSource:   models.BindingSourceManual,
				CreatedBy:       userID,
			}
			if err := tx.Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: "module_element_id"}, {Name: "arch_process_id"}},
				DoNothing: true,
			}).Create(&b).Error; err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return nil, newArchProcessError(http.StatusInternalServerError, "创建标准架构进程失败: "+err.Error())
	}

	_ = db.Preload("Group").Preload("Bindings").First(&archProc, archProc.ID)
	if archSnap, sErr := archsnap.LoadProductArchSnapshot(db, productID); sErr == nil && archSnap != nil {
		hydrateArchProcessModules(archSnap, &archProc)
	}
	return &archProc, nil
}

// UpdateArchProcess 更新标准架构进程（含默认端口冲突 auto_pinned 固化与模块绑定同步事务）。
func UpdateArchProcess(db *gorm.DB, productID uint, procID uint64, userID uint, in UpdateArchProcessInput) (models.ArchProcess, models.ArchProcess, []AutoPinnedOverrideDTO, error) {
	var existing models.ArchProcess
	if err := applyArchProductScope(db.Preload("Group").Preload("Bindings"), productID).First(&existing, procID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return existing, existing, nil, newArchProcessError(http.StatusNotFound, "标准架构进程不存在")
		}
		return existing, existing, nil, newArchProcessError(http.StatusInternalServerError, "查询标准架构进程失败")
	}

	before := existing

	if in.GroupID != nil {
		groupID := *in.GroupID
		if groupID == 0 {
			existing.GroupID = nil
		} else if existing.GroupIDVal() != groupID {
			var grp models.ArchProcessGroup
			if err := applyArchProductScope(db, productID).First(&grp, groupID).Error; err != nil {
				return before, existing, nil, newArchProcessError(http.StatusNotFound, "目标物理进程组不存在")
			}
			existing.GroupID = &groupID
		}
	}

	if in.Code != nil {
		code := strings.TrimSpace(*in.Code)
		if code == "" {
			return before, existing, nil, newArchProcessError(http.StatusBadRequest, "标准架构进程编码不能为空")
		}
		if code != existing.Code {
			var count int64
			if err := applyArchProductScope(db.Model(&models.ArchProcess{}), productID).Where("code = ? AND id != ?", code, procID).Count(&count).Error; err != nil {
				return before, existing, nil, newArchProcessError(http.StatusInternalServerError, "检查进程编码重复失败")
			}
			if count > 0 {
				return before, existing, nil, newArchProcessError(http.StatusConflict, fmt.Sprintf("标准架构进程编码 [%s] 已存在", code))
			}
			existing.Code = code
		}
	}

	if in.Name != nil {
		name := strings.TrimSpace(*in.Name)
		if name == "" {
			return before, existing, nil, newArchProcessError(http.StatusBadRequest, "标准架构进程名称不能为空")
		}
		existing.Name = name
	}

	oldDefaultPort := existing.DefaultListenPort
	newDefaultPort := existing.DefaultListenPort
	if in.DefaultListenPort != nil {
		newDefaultPort = *in.DefaultListenPort
		if newDefaultPort < 0 || newDefaultPort > 65535 {
			return before, existing, nil, newArchProcessError(http.StatusBadRequest, "默认监听端口必须在 0..65535 范围内")
		}
	}

	cmdPattern := existing.DefaultCmdPattern
	if in.DefaultCmdPattern != nil {
		cmdPattern = strings.TrimSpace(*in.DefaultCmdPattern)
	}
	if in.DefaultListenPort != nil || in.DefaultCmdPattern != nil {
		if err := ValidateCmdPattern(cmdPattern, newDefaultPort); err != nil {
			return before, existing, nil, newArchProcessError(http.StatusBadRequest, err.Error())
		}
	}
	existing.DefaultCmdPattern = cmdPattern
	existing.DefaultListenPort = newDefaultPort

	var moduleIDs []uint64
	if in.ModuleIDs != nil {
		moduleIDs = *in.ModuleIDs
		for _, mid := range moduleIDs {
			_, prof, mErr := archsnap.ResolveAndValidateModuleElement(db, productID, uint(mid))
			if mErr != nil {
				return before, existing, nil, newArchProcessError(http.StatusNotFound, "部分功能模块不存在或不属于当前产品")
			}
			if prof != nil && prof.ModuleKind == models.ModuleKindContractLib {
				return before, existing, nil, newArchProcessError(http.StatusBadRequest, archsnap.ErrContractLibNoProcess.Error())
			}
		}
	}

	if in.DefaultExtraDownstreams != nil {
		downstreamsJSON := []byte("[]")
		if *in.DefaultExtraDownstreams != nil {
			marshaled, marshalErr := json.Marshal(*in.DefaultExtraDownstreams)
			if marshalErr != nil {
				return before, existing, nil, newArchProcessError(http.StatusBadRequest, "解析下游端点列表失败")
			}
			downstreamsJSON = marshaled
		}
		existing.DefaultExtraDownstreams = datatypes.JSON(downstreamsJSON)
	}
	if in.SortOrder != nil {
		existing.SortOrder = *in.SortOrder
	}
	if in.Description != nil {
		existing.Description = *in.Description
	}
	existing.UpdatedBy = userID

	autoPinnedList := make([]AutoPinnedOverrideDTO, 0)
	txErr := db.Transaction(func(tx *gorm.DB) error {
		if oldDefaultPort != newDefaultPort {
			var mounts []models.Process
			if err := tx.Where("arch_process_id = ?", existing.ID).Find(&mounts).Error; err != nil {
				return err
			}
			for _, m := range mounts {
				if m.OverrideListenPort != nil {
					continue
				}
				if newDefaultPort > 0 {
					var conflictCount int64
					if err := tx.Model(&models.Process{}).
						Where("agent_id = ? AND csg_endpoint = ? AND id != ? AND effective_listen_port = ?", m.AgentID, m.CSGEndpoint, m.ID, newDefaultPort).
						Count(&conflictCount).Error; err != nil {
						return err
					}
					if conflictCount > 0 {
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
						if err := tx.Model(&models.Process{}).Where("id = ?", m.ID).Update("effective_listen_port", newDefaultPort).Error; err != nil {
							return err
						}
					}
				} else {
					if err := tx.Model(&models.Process{}).Where("id = ?", m.ID).Update("effective_listen_port", 0).Error; err != nil {
						return err
					}
				}
			}
		}

		if err := tx.Omit(clause.Associations).Save(&existing).Error; err != nil {
			return err
		}

		if in.ModuleIDs != nil {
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
					CreatedBy:       userID,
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
		return before, existing, nil, newArchProcessError(http.StatusInternalServerError, "更新标准架构进程失败: "+txErr.Error())
	}

	var updated models.ArchProcess
	if err := db.Preload("Group").Preload("Bindings").First(&updated, existing.ID).Error; err != nil {
		return before, existing, nil, newArchProcessError(http.StatusInternalServerError, "重新加载标准架构进程失败")
	}
	if archSnap, sErr := archsnap.LoadProductArchSnapshot(db, productID); sErr == nil && archSnap != nil {
		hydrateArchProcessModules(archSnap, &updated)
	}
	return before, updated, autoPinnedList, nil
}

// BatchMoveArchProcesses 批量将标准架构进程移动至指定物理进程组。
func BatchMoveArchProcesses(db *gorm.DB, productID uint, userID uint, processIDs []uint64, targetGroupID uint64) (*BatchMoveArchProcessesResult, error) {
	seen := make(map[uint64]struct{}, len(processIDs))
	uniqueIDs := make([]uint64, 0, len(processIDs))
	for _, id := range processIDs {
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
		return nil, newArchProcessError(http.StatusBadRequest, "请选择至少一个待移动的标准架构进程")
	}
	if targetGroupID == 0 {
		return nil, newArchProcessError(http.StatusBadRequest, "目标物理进程组 ID 必填")
	}

	var targetGroup models.ArchProcessGroup
	if err := applyArchProductScope(db, productID).First(&targetGroup, targetGroupID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, newArchProcessError(http.StatusNotFound, "目标物理进程组不存在")
		}
		return nil, newArchProcessError(http.StatusInternalServerError, "查询目标物理进程组失败")
	}

	errMissingProcs := errors.New("部分标准架构进程不存在")
	var movedIDs []uint64
	var skippedCount int
	beforeGroups := make(map[uint64]uint64)

	txErr := db.Transaction(func(tx *gorm.DB) error {
		var procs []models.ArchProcess
		if err := applyArchProductScope(tx, productID).Where("id IN ?", uniqueIDs).Find(&procs).Error; err != nil {
			return err
		}
		if len(procs) != len(uniqueIDs) {
			return errMissingProcs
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
		if errors.Is(txErr, errMissingProcs) {
			return nil, newArchProcessError(http.StatusNotFound, errMissingProcs.Error())
		}
		return nil, newArchProcessError(http.StatusInternalServerError, "批量移动标准架构进程失败: "+txErr.Error())
	}
	if movedIDs == nil {
		movedIDs = []uint64{}
	}

	return &BatchMoveArchProcessesResult{
		TargetGroup:  targetGroup,
		MovedIDs:     movedIDs,
		SkippedCount: skippedCount,
		BeforeGroups: beforeGroups,
	}, nil
}

// DeleteArchProcess 删除无挂载、无重放、无套件引用的标准架构进程并级联清理模块绑定。
func DeleteArchProcess(db *gorm.DB, productID uint, procID uint64) (models.ArchProcess, error) {
	var existing models.ArchProcess
	if err := applyArchProductScope(db, productID).First(&existing, procID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return existing, newArchProcessError(http.StatusNotFound, "标准架构进程不存在")
		}
		return existing, newArchProcessError(http.StatusInternalServerError, "查询标准架构进程失败")
	}

	var mountCount int64
	if err := db.Model(&models.Process{}).Where("arch_process_id = ?", procID).Count(&mountCount).Error; err != nil {
		return existing, newArchProcessError(http.StatusInternalServerError, "检查挂载实例失败")
	}
	if mountCount > 0 {
		return existing, newArchProcessError(http.StatusConflict, "该标准架构进程已被宿主机 Agent 挂载实例化，禁止删除")
	}

	var replayCount int64
	if err := db.Model(&models.ReplayTask{}).Where("arch_process_id = ?", procID).Count(&replayCount).Error; err != nil {
		return existing, newArchProcessError(http.StatusInternalServerError, "检查重放任务引用失败")
	}
	if replayCount > 0 {
		return existing, newArchProcessError(http.StatusConflict, "该标准架构进程已被历史重放任务引用，禁止删除")
	}

	var suiteCount int64
	if err := db.Model(&models.GoldenSuite{}).Where("arch_process_id = ?", procID).Count(&suiteCount).Error; err != nil {
		return existing, newArchProcessError(http.StatusInternalServerError, "检查黄金套件引用失败")
	}
	if suiteCount > 0 {
		return existing, newArchProcessError(http.StatusConflict, "该标准架构进程已被黄金契约套件引用，禁止删除")
	}

	_ = db.Where("arch_process_id = ?", procID).Delete(&models.ModuleProcessBinding{}).Error
	if err := db.Delete(&existing).Error; err != nil {
		return existing, newArchProcessError(http.StatusInternalServerError, "删除标准架构进程失败: "+err.Error())
	}
	return existing, nil
}

// PromoteArchProcess 将 PROVISIONAL 标准架构进程提升为全局 CONFIRMED 状态。
func PromoteArchProcess(db *gorm.DB, productID uint, procID uint64, userID uint, reqCode, reqName string, normalizeCode func(string) string) (models.ArchProcess, models.ArchProcess, error) {
	var archProc models.ArchProcess
	if err := applyArchProductScope(db, productID).First(&archProc, procID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return archProc, archProc, newArchProcessError(http.StatusNotFound, "标准架构进程不存在")
		}
		return archProc, archProc, newArchProcessError(http.StatusInternalServerError, "查询标准架构进程失败")
	}

	if archProc.Lifecycle == models.ArchProcLifecycleConfirmed {
		return archProc, archProc, newArchProcessError(http.StatusConflict, "该标准架构进程已处于 CONFIRMED 状态")
	}

	before := archProc
	targetCode := strings.TrimSpace(reqCode)
	if targetCode == "" {
		candidate := archProc.Code
		if archProc.OriginAgentID != nil && *archProc.OriginAgentID > 0 {
			pfx := fmt.Sprintf("prv%d-", *archProc.OriginAgentID)
			candidate = strings.TrimPrefix(candidate, pfx)
		}
		base := candidate
		if normalizeCode != nil {
			base = normalizeCode(candidate)
		}
		targetCode = base
		for suffix := 0; suffix < 64; suffix++ {
			if suffix > 0 {
				targetCode = fmt.Sprintf("%s-%d", base, suffix+1)
			}
			var cnt int64
			_ = applyArchProductScope(db.Model(&models.ArchProcess{}), productID).Where("code = ? AND id != ?", targetCode, archProc.ID).Count(&cnt).Error
			if cnt == 0 {
				break
			}
		}
	} else {
		var dup int64
		_ = applyArchProductScope(db.Model(&models.ArchProcess{}), productID).Where("code = ? AND id != ?", targetCode, archProc.ID).Count(&dup).Error
		if dup > 0 {
			return before, archProc, newArchProcessError(http.StatusConflict, fmt.Sprintf("标准进程编码 %q 已被占用", targetCode))
		}
	}

	updates := map[string]interface{}{
		"lifecycle":  models.ArchProcLifecycleConfirmed,
		"code":       targetCode,
		"updated_by": userID,
	}
	if strings.TrimSpace(reqName) != "" {
		updates["name"] = strings.TrimSpace(reqName)
	}
	if err := db.Model(&models.ArchProcess{}).Where("id = ?", archProc.ID).Updates(updates).Error; err != nil {
		return before, archProc, newArchProcessError(http.StatusInternalServerError, "提升标准架构进程失败: "+err.Error())
	}

	_ = db.Preload("Group").First(&archProc, archProc.ID).Error
	return before, archProc, nil
}

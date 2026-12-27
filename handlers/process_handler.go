package handlers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	commonAuth "code-common/backend/auth"
	commonModels "code-common/backend/models"
	"code-contract/internal/server/topology"
	"code-contract/models"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// ProcessReq 进程创建/修改请求体
type ProcessReq struct {
	AgentID            FlexUint64      `json:"agent_id"`
	CSGEndpoint        string          `json:"csg_endpoint"`
	ArchProcessID      FlexUint64      `json:"arch_process_id"`
	GroupName          string          `json:"group_name"`
	Name               string          `json:"name"`
	ListenPort         int             `json:"listen_port"`
	OverrideListenPort *int            `json:"override_listen_port"`
	OverrideCmdPattern *string         `json:"override_cmd_pattern"`
	AdvertiseIP        string          `json:"advertise_ip"`
	ListenIP           string          `json:"listen_ip"`
	CmdPattern         string          `json:"cmd_pattern"`
	ModuleIDs          FlexUint64Slice `json:"module_ids"`
	ExtraDownstreams   []string        `json:"extra_downstreams"`
	ProbeDesiredState  string          `json:"probe_desired_state"`
	Description        string          `json:"description"`
}

// ListProcesses GET /api/processes
func ListProcesses(c *gin.Context) {
	uc := commonAuth.GetUserContext(c)
	isAdmin := isCurrentUserAdmin(uc)
	page, pageSize := parsePagination(c)
	agentIDStr := c.Query("agent_id")
	csgEndpoint := strings.TrimSpace(c.Query("csg_endpoint"))
	moduleIDStr := c.Query("module_id")
	search := strings.TrimSpace(c.Query("search"))
	productID := GetProductID(c)

	query := applyProcessProductScope(models.DB.Model(&models.Process{}), productID).Preload("Agent.Owner").Preload("ArchProcess.Group").Preload("ArchProcess.Bindings")

	// ScopeReadGuard: 普通用户仅能看到挂载在 SHARED Agent 或本人 PRIVATE Agent 下的进程
	if !isAdmin {
		query = query.Joins("LEFT JOIN contract_agents ON contract_agents.id = contract_processes.agent_id").
			Where("contract_agents.scope = ? OR (contract_agents.scope = ? AND contract_agents.owner_id = ?)",
				models.ScopeShared, models.ScopePrivate, uc.UserID)
	}

	if agentIDStr != "" {
		if aid, err := strconv.ParseUint(agentIDStr, 10, 64); err == nil {
			query = query.Where("contract_processes.agent_id = ?", aid)
		}
	}
	if csgEndpoint != "" {
		query = query.Where("contract_processes.csg_endpoint = ?", csgEndpoint)
	}
	if raw := c.Query("arch_process_id"); raw != "" {
		archID, err := strconv.ParseUint(raw, 10, 63)
		if err != nil || archID == 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "非法的架构进程 ID"})
			return
		}
		query = query.Where("contract_processes.arch_process_id = ?", archID)
	}
	if moduleIDStr != "" {
		if mid, err := strconv.ParseUint(moduleIDStr, 10, 64); err == nil {
			if _, _, mErr := validateModuleElementInProduct(models.DB, productID, mid); mErr == nil {
				var apIDs []uint64
				_ = models.DB.Model(&models.ModuleProcessBinding{}).
					Where("product_id = ? AND module_element_id = ?", productID, uint(mid)).
					Pluck("arch_process_id", &apIDs).Error
				if len(apIDs) > 0 {
					query = query.Where("contract_processes.arch_process_id IN ?", apIDs)
				} else {
					query = query.Where("1 = 0")
				}
			} else {
				query = query.Where("1 = 0")
			}
		}
	}
	if search != "" {
		s := "%" + search + "%"
		query = query.Joins("LEFT JOIN contract_arch_processes ON contract_arch_processes.id = contract_processes.arch_process_id").
			Where("contract_arch_processes.name ILIKE ? OR contract_arch_processes.code ILIKE ? OR contract_processes.advertise_ip ILIKE ? OR contract_processes.listen_ip ILIKE ? OR contract_processes.csg_endpoint ILIKE ?", s, s, s, s, s)
	}

	var total int64
	if err := query.Count(&total).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "统计进程映射失败"})
		return
	}

	items := make([]models.Process, 0)
	offset := (page - 1) * pageSize
	if err := query.Order("contract_processes.id ASC").Offset(offset).Limit(pageSize).Find(&items).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询进程映射失败"})
		return
	}

	for i := range items {
		items[i].FillFromArchProcess()
		if items[i].Agent != nil && items[i].Agent.Owner != nil {
			items[i].Agent.Owner.Email = ""
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"items":     items,
		"total":     total,
		"page":      page,
		"page_size": pageSize,
	})
}

// GetProcess GET /api/processes/:id
func GetProcess(c *gin.Context) {
	uc := commonAuth.GetUserContext(c)
	isAdmin := isCurrentUserAdmin(uc)
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的进程 ID"})
		return
	}

	var proc models.Process
	if err := applyProcessProductScope(models.DB.Preload("Agent.Owner").Preload("ArchProcess.Group").Preload("ArchProcess.Bindings"), GetProductID(c)).First(&proc, id).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "进程映射不存在"})
		return
	}
	proc.FillFromArchProcess()

	// ScopeReadGuard
	if !isAdmin && proc.Agent != nil && proc.Agent.Scope == models.ScopePrivate && (proc.Agent.OwnerID == nil || *proc.Agent.OwnerID != uc.UserID) {
		c.JSON(http.StatusForbidden, gin.H{"error": "无权访问他人的私有进程"})
		return
	}

	c.JSON(http.StatusOK, proc)
}

// CreateProcess POST /api/processes
func CreateProcess(c *gin.Context) {
	uc := commonAuth.GetUserContext(c)
	isAdmin := isCurrentUserAdmin(uc)
	var req ProcessReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数不合法"})
		return
	}

	// 权限核验：检查目标 Agent 是否为本人 PRIVATE 或 SHARED(仅管理员可写)
	productID := GetProductID(c)
	var targetAgent models.Agent
	agentID := req.AgentID.Uint64()
	if agentID == 0 {
		if isAdmin {
			if err := applyProductScope(models.DB, productID).Where("scope = ?", models.ScopeShared).First(&targetAgent).Error; err != nil {
				_ = applyProductScope(models.DB, productID).First(&targetAgent)
			}
		} else {
			if err := applyProductScope(models.DB, productID).Where("owner_id = ? AND scope = ?", uc.UserID, models.ScopePrivate).First(&targetAgent).Error; err != nil {
				_ = applyProductScope(models.DB, productID).Where("scope = ?", models.ScopeShared).First(&targetAgent)
			}
		}
		if targetAgent.ID > 0 {
			agentID = targetAgent.ID
		}
	}
	if err := applyProductScope(models.DB, productID).First(&targetAgent, agentID).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "所属 Agent 不存在，请先注册或选择有效 Agent"})
		return
	}
	if req.ArchProcessID.Uint64() > 0 {
		var ap models.ArchProcess
		if err := applyProductScope(models.DB, productID).First(&ap, req.ArchProcessID.Uint64()).Error; err != nil {
			c.JSON(http.StatusNotFound, gin.H{"error": "指定的架构进程不存在或不属于当前产品"})
			return
		}
	}
	if len(req.ModuleIDs) > 0 {
		if err := validateModuleElementsInProduct(models.DB, productID, []uint64(req.ModuleIDs)); err != nil {
			c.JSON(http.StatusNotFound, gin.H{"error": "关联模块不存在或不属于当前产品"})
			return
		}
	}

	if targetAgent.Scope == models.ScopeShared && !isAdmin {
		c.JSON(http.StatusForbidden, gin.H{"error": "普通用户无权在公共 SHARED Agent 上创建进程"})
		return
	}
	if targetAgent.Scope == models.ScopePrivate && !isAdmin && (targetAgent.OwnerID == nil || *targetAgent.OwnerID != uc.UserID) {
		c.JSON(http.StatusForbidden, gin.H{"error": "无权在他人私有 Agent 上创建进程"})
		return
	}

	overrideCmd := ""
	overrideCmdSet := req.OverrideCmdPattern != nil
	if overrideCmdSet {
		overrideCmd = *req.OverrideCmdPattern
	}
	proc, err := topology.CreateProcess(models.DB, topology.ProcessInput{
		AgentID:               agentID,
		CSGEndpoint:           req.CSGEndpoint,
		ArchProcessID:         req.ArchProcessID.Uint64(),
		GroupName:             req.GroupName,
		Name:                  req.Name,
		ListenPort:            req.ListenPort,
		OverrideListenPort:    req.OverrideListenPort,
		OverrideCmdPattern:    overrideCmd,
		OverrideCmdPatternSet: overrideCmdSet,
		AdvertiseIP:           req.AdvertiseIP,
		ListenIP:              req.ListenIP,
		CmdPattern:            req.CmdPattern,
		ModuleIDs:             []uint64(req.ModuleIDs),
		ExtraDownstreams:      req.ExtraDownstreams,
		ProbeDesiredState:     req.ProbeDesiredState,
		Description:           req.Description,
		OperatorID:            uc.UserID,
	})
	if err != nil {
		if errors.Is(err, topology.ErrDuplicateProcessPort) || errors.Is(err, topology.ErrDuplicateProcessName) ||
			errors.Is(err, topology.ErrDuplicateModuleBinding) {
			c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
			return
		}
		if errors.Is(err, topology.ErrAgentNotFound) || errors.Is(err, topology.ErrModuleNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
			return
		}
		if errors.Is(err, topology.ErrInvalidListenPort) || errors.Is(err, topology.ErrInvalidProcessName) ||
			errors.Is(err, topology.ErrEmptyProcessModules) || errors.Is(err, topology.ErrInvalidExtraDownstream) {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		if errors.Is(err, topology.ErrAgentHasActiveLease) {
			c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	recordAudit(c, "create", commonModels.AuditLevelP2, fmt.Sprintf("创建进程映射 [%s]", proc.Name), "process", proc.ID, proc.Name, nil, proc)
	c.JSON(http.StatusCreated, proc)
}

// UpdateProcess PUT /api/processes/:id
func UpdateProcess(c *gin.Context) {
	uc := commonAuth.GetUserContext(c)
	isAdmin := isCurrentUserAdmin(uc)
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的进程 ID"})
		return
	}

	var req ProcessReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数不合法"})
		return
	}

	productID := GetProductID(c)
	var existing models.Process
	if err := applyProcessProductScope(models.DB.Preload("Agent"), productID).First(&existing, id).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "进程映射不存在"})
		return
	}
	if req.ArchProcessID.Uint64() > 0 {
		var ap models.ArchProcess
		if err := applyProductScope(models.DB, productID).First(&ap, req.ArchProcessID.Uint64()).Error; err != nil {
			c.JSON(http.StatusNotFound, gin.H{"error": "指定的架构进程不存在或不属于当前产品"})
			return
		}
	}
	if len(req.ModuleIDs) > 0 {
		if err := validateModuleElementsInProduct(models.DB, productID, []uint64(req.ModuleIDs)); err != nil {
			c.JSON(http.StatusNotFound, gin.H{"error": "关联模块不存在或不属于当前产品"})
			return
		}
	}
	if existing.Agent != nil {
		if existing.Agent.Scope == models.ScopeShared && !isAdmin {
			c.JSON(http.StatusForbidden, gin.H{"error": "普通用户无权修改公共 SHARED 进程"})
			return
		}
		if existing.Agent.Scope == models.ScopePrivate && !isAdmin && (existing.Agent.OwnerID == nil || *existing.Agent.OwnerID != uc.UserID) {
			c.JSON(http.StatusForbidden, gin.H{"error": "无权修改他人私有进程"})
			return
		}
	}

	overrideCmd := ""
	overrideCmdSet := req.OverrideCmdPattern != nil
	if overrideCmdSet {
		overrideCmd = *req.OverrideCmdPattern
	}
	before, after, err := topology.UpdateProcess(models.DB, id, topology.ProcessInput{
		AgentID:               existing.AgentID,
		CSGEndpoint:           req.CSGEndpoint,
		ArchProcessID:         req.ArchProcessID.Uint64(),
		GroupName:             req.GroupName,
		Name:                  req.Name,
		ListenPort:            req.ListenPort,
		OverrideListenPort:    req.OverrideListenPort,
		OverrideCmdPattern:    overrideCmd,
		OverrideCmdPatternSet: overrideCmdSet,
		AdvertiseIP:           req.AdvertiseIP,
		ListenIP:              req.ListenIP,
		CmdPattern:            req.CmdPattern,
		ModuleIDs:             []uint64(req.ModuleIDs),
		ExtraDownstreams:      req.ExtraDownstreams,
		ProbeDesiredState:     req.ProbeDesiredState,
		Description:           req.Description,
		OperatorID:            uc.UserID,
	})
	if err != nil {
		if errors.Is(err, topology.ErrProcessNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
			return
		}
		if errors.Is(err, topology.ErrDuplicateProcessPort) || errors.Is(err, topology.ErrDuplicateProcessName) ||
			errors.Is(err, topology.ErrDuplicateModuleBinding) || errors.Is(err, topology.ErrAgentHasActiveLease) {
			c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
			return
		}
		if errors.Is(err, topology.ErrInvalidListenPort) || errors.Is(err, topology.ErrInvalidProcessName) ||
			errors.Is(err, topology.ErrEmptyProcessModules) || errors.Is(err, topology.ErrInvalidExtraDownstream) {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	recordAudit(c, "update", commonModels.AuditLevelP2, fmt.Sprintf("更新进程映射 [%s]", after.Name), "process", after.ID, after.Name, before, after)
	c.JSON(http.StatusOK, after)
}

// DeleteProcess DELETE /api/processes/:id
func DeleteProcess(c *gin.Context) {
	uc := commonAuth.GetUserContext(c)
	isAdmin := isCurrentUserAdmin(uc)
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的进程 ID"})
		return
	}

	var existing models.Process
	if err := applyProcessProductScope(models.DB.Preload("Agent"), GetProductID(c)).First(&existing, id).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "进程映射不存在"})
		return
	}
	if existing.Agent != nil {
		if existing.Agent.Scope == models.ScopeShared && !isAdmin {
			c.JSON(http.StatusForbidden, gin.H{"error": "普通用户无权删除公共 SHARED 进程"})
			return
		}
		if existing.Agent.Scope == models.ScopePrivate && !isAdmin && (existing.Agent.OwnerID == nil || *existing.Agent.OwnerID != uc.UserID) {
			c.JSON(http.StatusForbidden, gin.H{"error": "无权删除他人私有进程"})
			return
		}
	}

	deleted, err := topology.DeleteProcess(models.DB, id)
	if err != nil {
		if errors.Is(err, topology.ErrProcessNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
			return
		}
		if errors.Is(err, topology.ErrAgentHasActiveLease) || errors.Is(err, topology.ErrProcessReferencedByReplay) {
			c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	recordAudit(c, "delete", commonModels.AuditLevelP1, fmt.Sprintf("删除进程映射 [%s]", deleted.Name), "process", deleted.ID, deleted.Name, deleted, nil)
	c.JSON(http.StatusOK, gin.H{"message": "进程映射已删除"})
}

// GetProcessDownstreams GET /api/processes/:id/downstreams
func GetProcessDownstreams(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的进程 ID"})
		return
	}
	if _, err := findProcessInProduct(models.DB, GetProductID(c), id); err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": topology.ErrProcessNotFound.Error()})
		return
	}

	downstreams, err := topology.CompileProcessDownstreams(models.DB, id, nil, nil)
	if err != nil {
		if errors.Is(err, topology.ErrProcessNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{"downstreams": downstreams})
}

// DisarmProcessProbe POST /api/processes/:id/disarm
// 单进程探针卸载，支持 ?force=true 强制卸载（哪怕有正在录制/回放的会话）
func DisarmProcessProbe(c *gin.Context) {
	uc := commonAuth.GetUserContext(c)
	isAdmin := isCurrentUserAdmin(uc)
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的进程 ID"})
		return
	}

	productID := GetProductID(c)
	var proc models.Process
	if err := applyProcessProductScope(models.DB.Preload("Agent").Preload("ArchProcess"), productID).First(&proc, id).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "进程映射不存在"})
		return
	}

	if proc.Agent != nil {
		if proc.Agent.Scope == models.ScopeShared && !isAdmin {
			c.JSON(http.StatusForbidden, gin.H{"error": "普通用户无权操作公共 SHARED 进程"})
			return
		}
		if proc.Agent.Scope == models.ScopePrivate && !isAdmin && (proc.Agent.OwnerID == nil || *proc.Agent.OwnerID != uc.UserID) {
			c.JSON(http.StatusForbidden, gin.H{"error": "无权操作他人私有进程"})
			return
		}
	}

	force := c.Query("force") == "true"
	if !force {
		// 检查是否参与正在进行的录制会话
		var activeRecordingCount int64
		models.DB.Model(&models.RecordingSession{}).
			Where("status = ? AND target_process_ids::jsonb @> ?", models.SessionStatusRecording, fmt.Sprintf("[%d]", id)).
			Count(&activeRecordingCount)
		if activeRecordingCount > 0 {
			c.JSON(http.StatusConflict, gin.H{"error": "该进程正在录制会话中，禁止卸载探针；如确需卸载请携带 ?force=true 强制卸载"})
			return
		}

		// 检查是否参与正在运行的回放任务
		var activeReplayCount int64
		models.DB.Model(&models.ReplayTask{}).
			Where("(source_process_id = ? OR target_process_id = ?) AND lifecycle_state = 'RUNNING'", id, id).
			Count(&activeReplayCount)
		if activeReplayCount > 0 {
			c.JSON(http.StatusConflict, gin.H{"error": "该进程正在回放任务中，禁止卸载探针；如确需卸载请携带 ?force=true 强制卸载"})
			return
		}
	}

	before := proc
	proc.ProbeDesiredState = models.ProbeDesiredStateDisarmed
	proc.ProbeStatus = models.ProbeStatusDisarmed
	proc.DiagMessage = "已手动卸载探针"
	proc.UpdatedBy = uc.UserID

	if err := models.DB.Save(&proc).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "更新进程状态失败: " + err.Error()})
		return
	}

	// 推进 Agent MountsRevision 并触发对账
	_ = models.DB.Model(&models.Agent{}).Where("id = ?", proc.AgentID).Update("mounts_revision", gorm.Expr("mounts_revision + 1")).Error
	hubMgr := depsFromContext(c).HubManager()
	go func(aid uint64) {
		_, _ = hubMgr.AutoRearmAgent(context.Background(), aid)
	}(proc.AgentID)

	proc.FillFromArchProcess()
	recordAudit(c, "disarm_probe", commonModels.AuditLevelP2, fmt.Sprintf("卸载进程 [%s] 探针", proc.Name), "process", proc.ID, proc.Name, before, proc)
	c.JSON(http.StatusOK, proc)
}

// ArmProcessProbe POST /api/processes/:id/arm
// 单进程探针激活，将探针期望状态置为 ARMED，并触发待命预挂载对账与自愈
func ArmProcessProbe(c *gin.Context) {
	uc := commonAuth.GetUserContext(c)
	isAdmin := isCurrentUserAdmin(uc)
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的进程 ID"})
		return
	}

	var proc models.Process
	if err := applyProcessProductScope(models.DB.Preload("Agent").Preload("ArchProcess"), GetProductID(c)).First(&proc, id).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "进程映射不存在"})
		return
	}

	if proc.Agent != nil {
		if proc.Agent.Scope == models.ScopeShared && !isAdmin {
			c.JSON(http.StatusForbidden, gin.H{"error": "普通用户无权操作公共 SHARED 进程"})
			return
		}
		if proc.Agent.Scope == models.ScopePrivate && !isAdmin && (proc.Agent.OwnerID == nil || *proc.Agent.OwnerID != uc.UserID) {
			c.JSON(http.StatusForbidden, gin.H{"error": "无权操作他人私有进程"})
			return
		}
	}

	before := proc
	proc.ProbeDesiredState = models.ProbeDesiredStateArmed
	if proc.Agent != nil && proc.Agent.Status == models.AgentStatusOffline {
		proc.ProbeStatus = models.ProbeStatusOffline
		proc.DiagMessage = "探针已设为待命，等待 Agent 宿主机上线"
	} else {
		proc.ProbeStatus = models.ProbeStatusWaitingProc
		proc.DiagMessage = "探针已激活待命"
	}
	proc.UpdatedBy = uc.UserID

	if err := models.DB.Save(&proc).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "更新进程状态失败: " + err.Error()})
		return
	}

	// 推进 Agent MountsRevision 并清除退避触发对账自愈
	_ = models.DB.Model(&models.Agent{}).Where("id = ?", proc.AgentID).Update("mounts_revision", gorm.Expr("mounts_revision + 1")).Error
	hubMgr := depsFromContext(c).HubManager()
	go func(aid uint64) {
		_, _ = hubMgr.RearmAgentProbes(context.Background(), aid)
	}(proc.AgentID)

	proc.FillFromArchProcess()
	recordAudit(c, "arm_probe", commonModels.AuditLevelP2, fmt.Sprintf("激活进程 [%s] 探针", proc.Name), "process", proc.ID, proc.Name, before, proc)
	c.JSON(http.StatusOK, proc)
}

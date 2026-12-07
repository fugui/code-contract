package handlers

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	commonAuth "code-common/backend/auth"
	"code-contract/internal/server/hub"
	"code-contract/internal/server/topology"
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"github.com/gin-gonic/gin"
)

// AgentMountedProcEnvDTO 描述归属到某 CSG 环境的已挂载进程摘要
type AgentMountedProcEnvDTO struct {
	ProcessID       uint64 `json:"process_id"`
	ArchProcessID   uint64 `json:"arch_process_id"`
	ArchProcessName string `json:"arch_process_name"`
	ListenPort      int    `json:"listen_port"`
	ListenIP        string `json:"listen_ip,omitempty"`
	AdvertiseIP     string `json:"advertise_ip,omitempty"`
	ProbeStatus     string `json:"probe_status"`
	EnrollSource    string `json:"enroll_source"`
}

// AgentEnvironmentDTO 描述目标 Agent 上的单个多租户 CSG 运行环境及挂载进程
type AgentEnvironmentDTO struct {
	CSGEndpoint      string                   `json:"csg_endpoint"`
	UserIDLabel      string                   `json:"user_id_label,omitempty"`
	TenantRoot       string                   `json:"tenant_root,omitempty"`
	DophiPID         uint32                   `json:"dophi_pid,omitempty"`
	Source           string                   `json:"source,omitempty"`
	DisplayLabel     string                   `json:"display_label"`
	IsLive           bool                     `json:"is_live"`
	MountedCount     int                      `json:"mounted_count"`
	MountedProcesses []AgentMountedProcEnvDTO `json:"mounted_processes"`
}

// AgentEnvironmentsResp GET /api/agents/:id/environments 响应体
type AgentEnvironmentsResp struct {
	AgentID       uint64                `json:"agent_id"`
	AgentName     string                `json:"agent_name"`
	AgentScope    string                `json:"agent_scope"`
	LiveReachable bool                  `json:"live_reachable"`
	Warning       string                `json:"warning,omitempty"`
	Environments  []AgentEnvironmentDTO `json:"environments"`
}

func deriveUserIDLabelFromCSGAddr(csgAddr string) string {
	_, portStr, err := net.SplitHostPort(strings.TrimSpace(csgAddr))
	if err != nil {
		return ""
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 31800 || port > 32799 {
		return ""
	}
	return strconv.Itoa(port - 31800)
}

func deriveTenantRootFromEndpointInfo(ep agentproto.CSGEndpointInfo) string {
	hasMinDepth := func(p string) bool {
		cleaned := agentproto.NormalizePathPrefix(p)
		if cleaned == "" || cleaned == "/" {
			return false
		}
		parts := strings.Split(strings.TrimPrefix(cleaned, "/"), "/")
		return len(parts) >= 2
	}

	workDir := agentproto.NormalizePathPrefix(ep.WorkDir)
	exePath := agentproto.NormalizePathPrefix(ep.ExePath)
	if hasMinDepth(workDir) {
		if exePath != "" {
			exeDir := filepath.Dir(exePath)
			if common := agentproto.CommonPathPrefix([]string{workDir, exeDir}); hasMinDepth(common) {
				return common
			}
		}
		return workDir
	}

	if launch := agentproto.InferProcessLaunchPath(ep.ExePath, ep.WorkDir, ep.Cmdline); launch != "" {
		dir := filepath.Dir(launch)
		if hasMinDepth(dir) {
			return dir
		}
	}
	return ""
}

func buildEnvironmentDisplayLabel(env AgentEnvironmentDTO) string {
	if env.CSGEndpoint == "" {
		if env.MountedCount > 0 {
			return fmt.Sprintf("未指定环境 (传统挂载 · %d 个进程)", env.MountedCount)
		}
		return "未指定环境 (传统挂载)"
	}
	parts := []string{env.CSGEndpoint}
	if env.UserIDLabel != "" {
		parts = append(parts, "userId="+env.UserIDLabel)
	}
	if env.TenantRoot != "" {
		parts = append(parts, env.TenantRoot)
	}
	if !env.IsLive {
		parts = append(parts, "离线缓存")
	}
	if env.MountedCount > 0 {
		parts = append(parts, fmt.Sprintf("%d 个已挂载", env.MountedCount))
	}
	return strings.Join(parts, " · ")
}

// ListAgentEnvironments aggregates live CSG endpoints + DB mounted processes per environment.
// GET /api/agents/:id/environments (ADR-37 P1 G-7: strictly proxied through control plane with SHARED/PRIVATE 403 check).
func ListAgentEnvironments(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || id == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的 Agent ID"})
		return
	}

	var archProcessID uint64
	if raw := strings.TrimSpace(c.Query("arch_process_id")); raw != "" {
		parsed, pErr := strconv.ParseUint(raw, 10, 64)
		if pErr != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "无效的 arch_process_id 参数"})
			return
		}
		archProcessID = parsed
	}

	uc := commonAuth.GetUserContext(c)
	isAdmin := isCurrentUserAdmin(uc)
	userID := uint(0)
	if uc != nil {
		userID = uc.UserID
	}

	productID := GetProductID(c)
	agent, findErr := findAgentInProduct(models.DB, productID, id)
	if findErr != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": hub.ErrAgentNotFound.Error()})
		return
	}
	if !isAdmin && agent.Scope == models.ScopePrivate && (agent.OwnerID == nil || *agent.OwnerID != userID) {
		c.JSON(http.StatusForbidden, gin.H{"error": hub.ErrAgentForbidden.Error()})
		return
	}

	liveReachable := false
	warning := ""
	var liveReport *agentproto.CSGTopologyReport
	if agent.Status == models.AgentStatusOnline && agent.Endpoint != "" {
		rep, liveErr := GetHubManager().FetchAgentCSGTopology(c.Request.Context(), id, "", userID, isAdmin)
		if liveErr == nil && rep != nil {
			liveReachable = true
			liveReport = rep
		} else if liveErr != nil {
			if errors.Is(liveErr, hub.ErrAgentForbidden) {
				c.JSON(http.StatusForbidden, gin.H{"error": liveErr.Error()})
				return
			}
			warning = liveErr.Error()
		}
	} else {
		warning = "Agent 当前离线，仅展示已登记挂载环境"
	}

	var procs []models.Process
	procQ := models.DB.Preload("ArchProcess").Where("agent_id = ?", agent.ID)
	if archProcessID > 0 {
		procQ = procQ.Where("arch_process_id = ?", archProcessID)
	}
	if err := procQ.Order("csg_endpoint ASC, effective_listen_port ASC, id ASC").Find(&procs).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询 Agent 挂载进程失败: " + err.Error()})
		return
	}

	envMap := make(map[string]*AgentEnvironmentDTO)
	ensureEnv := func(ep string) *AgentEnvironmentDTO {
		norm := strings.TrimSpace(ep)
		if existing, ok := envMap[norm]; ok {
			return existing
		}
		dto := &AgentEnvironmentDTO{
			CSGEndpoint:      norm,
			UserIDLabel:      deriveUserIDLabelFromCSGAddr(norm),
			MountedProcesses: []AgentMountedProcEnvDTO{},
		}
		envMap[norm] = dto
		return dto
	}

	if liveReport != nil {
		for _, epInfo := range liveReport.CSGEndpoints {
			addr := epInfo.Addr()
			if addr == "" {
				continue
			}
			env := ensureEnv(addr)
			env.IsLive = true
			if env.DophiPID == 0 && epInfo.PID > 0 {
				env.DophiPID = epInfo.PID
			}
			if env.Source == "" && epInfo.Source != "" {
				env.Source = epInfo.Source
			}
			if env.TenantRoot == "" {
				env.TenantRoot = deriveTenantRootFromEndpointInfo(epInfo)
			}
		}
	}

	for i := range procs {
		p := &procs[i]
		p.FillFromArchProcess()
		env := ensureEnv(p.CSGEndpoint)
		apName := p.Name
		if apName == "" && p.ArchProcess != nil {
			apName = p.ArchProcess.Name
		}
		env.MountedProcesses = append(env.MountedProcesses, AgentMountedProcEnvDTO{
			ProcessID:       p.ID,
			ArchProcessID:   p.ArchProcessID,
			ArchProcessName: apName,
			ListenPort:      p.EffectiveListenPort,
			ListenIP:        p.ListenIP,
			AdvertiseIP:     p.AdvertiseIP,
			ProbeStatus:     p.ProbeStatus,
			EnrollSource:    p.EnrollSource,
		})
		env.MountedCount = len(env.MountedProcesses)
	}

	envs := make([]AgentEnvironmentDTO, 0, len(envMap))
	for _, env := range envMap {
		env.DisplayLabel = buildEnvironmentDisplayLabel(*env)
		envs = append(envs, *env)
	}
	sort.Slice(envs, func(i, j int) bool {
		if (envs[i].CSGEndpoint == "") != (envs[j].CSGEndpoint == "") {
			return envs[i].CSGEndpoint != ""
		}
		if envs[i].IsLive != envs[j].IsLive {
			return envs[i].IsLive
		}
		return envs[i].CSGEndpoint < envs[j].CSGEndpoint
	})

	c.JSON(http.StatusOK, AgentEnvironmentsResp{
		AgentID:       agent.ID,
		AgentName:     agent.Name,
		AgentScope:    agent.Scope,
		LiveReachable: liveReachable,
		Warning:       warning,
		Environments:  envs,
	})
}

// GetAgentCSGTopology queries Agent live CSG topology and performs 3-state SSOT reconciliation.
// GET /api/agents/:id/csg/topology
func GetAgentCSGTopology(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || id == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的 Agent ID"})
		return
	}

	uc := commonAuth.GetUserContext(c)
	isAdmin := isCurrentUserAdmin(uc)
	userID := uint(0)
	if uc != nil {
		userID = uc.UserID
	}

	productID := GetProductID(c)
	if _, findErr := findAgentInProduct(models.DB, productID, id); findErr != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": hub.ErrAgentNotFound.Error()})
		return
	}

	csgAddr := strings.TrimSpace(c.Query("csg_addr"))
	live, err := GetHubManager().FetchAgentCSGTopology(c.Request.Context(), id, csgAddr, userID, isAdmin)
	if err != nil {
		switch {
		case errors.Is(err, hub.ErrAgentNotFound):
			c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		case errors.Is(err, hub.ErrAgentForbidden):
			c.JSON(http.StatusForbidden, gin.H{"error": err.Error()})
		default:
			c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		}
		return
	}

	reconciled, err := topology.ReconcileLiveCSGWithSSOT(models.DB, id, live)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, reconciled)
}

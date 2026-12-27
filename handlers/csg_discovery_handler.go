package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	commonAuth "code-common/backend/auth"
	"code-contract/internal/server/hub"
	"code-contract/internal/server/topology"
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const (
	EnvHealthHealthy  = "HEALTHY"
	EnvHealthDrifted  = "DRIFTED"
	EnvHealthDegraded = "DEGRADED"
	EnvHealthOffline  = "OFFLINE"

	DriftEventTypeAdapted      = "DIAL_TARGET_ADAPTED"
	DriftEventTypeDrift        = "DIAL_TARGET_DRIFT"
	DriftEventTypePortDrift    = "PORT_DRIFT"
	DriftEventTypeProcessStale = "PROCESS_STALE"
)

// AgentEnvDriftEventDTO 描述某多租户环境的拨号漂移、门禁拦截或进程失联告警事件 (ADR-37 P2)
type AgentEnvDriftEventDTO struct {
	EventID            string `json:"event_id"`
	EventType          string `json:"event_type"` // DIAL_TARGET_ADAPTED | DIAL_TARGET_DRIFT | PORT_DRIFT | PROCESS_STALE
	CSGEndpoint        string `json:"csg_endpoint"`
	TaskID             uint64 `json:"task_id,omitempty"`
	TaskNo             string `json:"task_no,omitempty"`
	ProcessID          uint64 `json:"process_id,omitempty"`
	ProcessName        string `json:"process_name,omitempty"`
	RegisteredDialAddr string `json:"registered_dial_addr,omitempty"`
	ResolvedDialAddr   string `json:"resolved_dial_addr,omitempty"`
	ResolveSource      string `json:"resolve_source,omitempty"`
	ResolvedPID        uint32 `json:"resolved_pid,omitempty"`
	TriggerSource      string `json:"trigger_source,omitempty"`
	Message            string `json:"message"`
	OccurredAt         string `json:"occurred_at"`
}

// AgentDriftEventsResp GET /api/agents/:id/drift-events 响应体
type AgentDriftEventsResp struct {
	AgentID     uint64                  `json:"agent_id"`
	AgentName   string                  `json:"agent_name"`
	CSGEndpoint string                  `json:"csg_endpoint,omitempty"`
	Total       int                     `json:"total"`
	Events      []AgentEnvDriftEventDTO `json:"events"`
}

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
	CSGEndpoint       string                   `json:"csg_endpoint"`
	UserIDLabel       string                   `json:"user_id_label,omitempty"`
	TenantRoot        string                   `json:"tenant_root,omitempty"`
	DophiPID          uint32                   `json:"dophi_pid,omitempty"`
	Source            string                   `json:"source,omitempty"`
	DisplayLabel      string                   `json:"display_label"`
	IsLive            bool                     `json:"is_live"`
	MountedCount      int                      `json:"mounted_count"`
	HealthStatus      string                   `json:"health_status"` // HEALTHY | DRIFTED | DEGRADED | OFFLINE
	ReadyProcessCount int                      `json:"ready_process_count"`
	StaleProcessCount int                      `json:"stale_process_count"`
	DriftCount        int                      `json:"drift_count"`
	LastDriftAt       string                   `json:"last_drift_at,omitempty"`
	MountedProcesses  []AgentMountedProcEnvDTO `json:"mounted_processes"`
}

// AgentEnvironmentsResp GET /api/agents/:id/environments 响应体
type AgentEnvironmentsResp struct {
	AgentID           uint64                  `json:"agent_id"`
	AgentName         string                  `json:"agent_name"`
	AgentScope        string                  `json:"agent_scope"`
	LiveReachable     bool                    `json:"live_reachable"`
	Warning           string                  `json:"warning,omitempty"`
	Environments      []AgentEnvironmentDTO   `json:"environments"`
	RecentDriftEvents []AgentEnvDriftEventDTO `json:"recent_drift_events"`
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
		rep, liveErr := depsFromContext(c).HubManager().FetchAgentCSGTopology(c.Request.Context(), id, "", userID, isAdmin)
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

	type weightedDriftEvent struct {
		dto AgentEnvDriftEventDTO
		ts  time.Time
	}

	stalePlacementCountByProc := loadStalePlacementCountByProc(models.DB, agent.ID)
	driftEvents, _ := loadAgentDriftEvents(models.DB, agent.ID, "", 30)
	_ = weightedDriftEvent{}

	driftCountByEnv := make(map[string]int)
	lastDriftAtByEnv := make(map[string]string)
	for _, ev := range driftEvents {
		if ev.EventType == DriftEventTypeAdapted || ev.EventType == DriftEventTypeDrift || ev.EventType == DriftEventTypePortDrift {
			ep := strings.TrimSpace(ev.CSGEndpoint)
			driftCountByEnv[ep]++
			if lastDriftAtByEnv[ep] == "" || ev.OccurredAt > lastDriftAtByEnv[ep] {
				lastDriftAtByEnv[ep] = ev.OccurredAt
			}
		}
	}

	for i := range procs {
		p := &procs[i]
		p.FillFromArchProcess()
		epKey := strings.TrimSpace(p.CSGEndpoint)
		env := ensureEnv(epKey)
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
		if isProcessStaleOrUnhealthy(p, stalePlacementCountByProc[p.ID] > 0) {
			env.StaleProcessCount++
		} else if p.ProbeStatus == models.ProbeStatusReady {
			env.ReadyProcessCount++
		}
	}

	envs := make([]AgentEnvironmentDTO, 0, len(envMap))
	for _, env := range envMap {
		epKey := strings.TrimSpace(env.CSGEndpoint)
		env.DriftCount = driftCountByEnv[epKey]
		env.LastDriftAt = lastDriftAtByEnv[epKey]
		switch {
		case !env.IsLive && !liveReachable:
			env.HealthStatus = EnvHealthOffline
		case env.DriftCount > 0:
			env.HealthStatus = EnvHealthDrifted
		case env.StaleProcessCount > 0 || (!env.IsLive && env.MountedCount > 0):
			env.HealthStatus = EnvHealthDegraded
		default:
			env.HealthStatus = EnvHealthHealthy
		}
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
		AgentID:           agent.ID,
		AgentName:         agent.Name,
		AgentScope:        agent.Scope,
		LiveReachable:     liveReachable,
		Warning:           warning,
		Environments:      envs,
		RecentDriftEvents: driftEvents,
	})
}

// ListAgentDriftEvents returns dial-target drift, auto-adaptation and stale process events for an Agent.
// GET /api/agents/:id/drift-events (ADR-37 P2: strict SHARED/PRIVATE Anti-IDOR 403 check).
func ListAgentDriftEvents(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || id == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的 Agent ID"})
		return
	}

	limit := 20
	if rawLimit := strings.TrimSpace(c.Query("limit")); rawLimit != "" {
		parsed, pErr := strconv.Atoi(rawLimit)
		if pErr != nil || parsed <= 0 || parsed > 100 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "limit 参数必须为 1..100 的整数"})
			return
		}
		limit = parsed
	}
	csgEndpoint := strings.TrimSpace(c.Query("csg_endpoint"))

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

	events, err := loadAgentDriftEvents(models.DB, agent.ID, csgEndpoint, limit)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "加载环境漂移事件失败: " + err.Error()})
		return
	}
	c.JSON(http.StatusOK, AgentDriftEventsResp{
		AgentID:     agent.ID,
		AgentName:   agent.Name,
		CSGEndpoint: csgEndpoint,
		Total:       len(events),
		Events:      events,
	})
}

func loadStalePlacementCountByProc(db *gorm.DB, agentID uint64) map[uint64]int {
	res := make(map[uint64]int)
	if db == nil || agentID == 0 {
		return res
	}
	var rows []struct {
		ProcessID uint64
		Cnt       int
	}
	_ = db.Model(&models.ServicePlacement{}).
		Select("process_id, COUNT(*) AS cnt").
		Where("agent_id = ? AND status = ?", agentID, models.PlacementStatusStale).
		Group("process_id").
		Scan(&rows).Error
	for _, r := range rows {
		res[r.ProcessID] = r.Cnt
	}
	return res
}

func isProcessStaleOrUnhealthy(p *models.Process, hasStalePlacement bool) bool {
	if p == nil {
		return false
	}
	if hasStalePlacement {
		return true
	}
	switch p.ProbeStatus {
	case models.ProbeStatusOffline, models.ProbeStatusNeedReconnect, models.ProbeStatusWaitingProc, models.ProbeStatusError:
		return true
	}
	return false
}

func loadAgentDriftEvents(db *gorm.DB, agentID uint64, csgEndpoint string, limit int) ([]AgentEnvDriftEventDTO, error) {
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	events := make([]AgentEnvDriftEventDTO, 0)
	if db == nil || agentID == 0 {
		return events, nil
	}

	type timedEvent struct {
		dto AgentEnvDriftEventDTO
		ts  time.Time
	}
	collected := make([]timedEvent, 0)

	// 1. 重放任务中的自动适配 (DIAL_TARGET_ADAPTED) 与 strict 漂移拦截 (DIAL_TARGET_DRIFT)
	var tasks []models.ReplayTask
	taskQ := db.Where(
		"agent_id = ? AND (dial_target_adapted = ? OR error_message LIKE ? OR CAST(csg_sandbox_report AS TEXT) LIKE ?)",
		agentID, true, "%DIAL_TARGET_DRIFT%", "%DIAL_TARGET_DRIFT%",
	)
	normEP := strings.TrimSpace(csgEndpoint)
	if normEP != "" {
		taskQ = taskQ.Where("resolved_csg_endpoint = ?", normEP)
	}
	if err := taskQ.Order("updated_at DESC, id DESC").Limit(limit).Find(&tasks).Error; err != nil {
		return nil, err
	}
	for i := range tasks {
		t := &tasks[i]
		var rep agentproto.CSGSandboxReport
		if len(t.CSGSandboxReport) > 2 {
			_ = json.Unmarshal(t.CSGSandboxReport, &rep)
		}
		ep := strings.TrimSpace(t.ResolvedCSGEndpoint)
		if ep == "" {
			ep = strings.TrimSpace(rep.ResolvedCSGEndpoint)
		}
		if ep == "" {
			ep = strings.TrimSpace(rep.CSGAddr)
		}
		regDial := strings.TrimSpace(t.RegisteredDialAddr)
		if regDial == "" {
			regDial = strings.TrimSpace(rep.RegisteredDialAddr)
		}
		resDial := strings.TrimSpace(t.ResolvedDialAddr)
		if resDial == "" {
			resDial = strings.TrimSpace(rep.ResolvedDialAddr)
		}
		resSrc := strings.TrimSpace(t.ResolveSource)
		if resSrc == "" {
			resSrc = strings.TrimSpace(rep.ResolveSource)
		}
		resPID := t.ResolvedPID
		if resPID == 0 {
			resPID = rep.ResolvedPID
		}

		evType := DriftEventTypeAdapted
		if !t.DialTargetAdapted && (rep.ErrorCode == agentproto.ErrCodeDialTargetDrift || strings.Contains(t.ErrorMessage, "DIAL_TARGET_DRIFT")) {
			evType = DriftEventTypeDrift
		}
		msg := strings.TrimSpace(t.ErrorMessage)
		if msg == "" && evType == DriftEventTypeAdapted {
			msg = fmt.Sprintf("已自动适配拨号目标：%s ➔ %s (%s)", regDial, resDial, resSrc)
		}
		procID := uint64(0)
		if t.TargetProcessID != nil {
			procID = *t.TargetProcessID
		}
		collected = append(collected, timedEvent{
			ts: t.UpdatedAt,
			dto: AgentEnvDriftEventDTO{
				EventID:            fmt.Sprintf("task-%d", t.ID),
				EventType:          evType,
				CSGEndpoint:        ep,
				TaskID:             t.ID,
				TaskNo:             t.TaskNo,
				ProcessID:          procID,
				RegisteredDialAddr: regDial,
				ResolvedDialAddr:   resDial,
				ResolveSource:      resSrc,
				ResolvedPID:        resPID,
				TriggerSource:      t.TriggerSource,
				Message:            msg,
				OccurredAt:         t.UpdatedAt.UTC().Format(time.RFC3339),
			},
		})
	}

	// 2. 失联/异常进程告警 (PROCESS_STALE)
	stalePlacementCountByProc := loadStalePlacementCountByProc(db, agentID)
	var procs []models.Process
	procQ := db.Preload("ArchProcess").Where("agent_id = ?", agentID)
	if normEP != "" {
		procQ = procQ.Where("csg_endpoint = ?", normEP)
	}
	if err := procQ.Order("updated_at DESC, id DESC").Find(&procs).Error; err != nil {
		return nil, err
	}
	for i := range procs {
		p := &procs[i]
		staleCnt := stalePlacementCountByProc[p.ID]
		if !isProcessStaleOrUnhealthy(p, staleCnt > 0) {
			continue
		}
		p.FillFromArchProcess()
		procName := p.Name
		if procName == "" && p.ArchProcess != nil {
			procName = p.ArchProcess.Name
		}
		reasonParts := []string{}
		if staleCnt > 0 {
			reasonParts = append(reasonParts, fmt.Sprintf("%d 个服务放置在近期对账中标记为 STALE", staleCnt))
		}
		if p.ProbeStatus != "" && p.ProbeStatus != models.ProbeStatusReady && p.ProbeStatus != models.ProbeStatusDisarmed {
			reasonParts = append(reasonParts, fmt.Sprintf("探针状态=%s", p.ProbeStatus))
		}
		if strings.TrimSpace(p.DiagMessage) != "" {
			reasonParts = append(reasonParts, strings.TrimSpace(p.DiagMessage))
		}
		evType := DriftEventTypeProcessStale
		if strings.Contains(p.DiagMessage, "PORT_DRIFT") {
			evType = DriftEventTypePortDrift
		}
		collected = append(collected, timedEvent{
			ts: p.UpdatedAt,
			dto: AgentEnvDriftEventDTO{
				EventID:     fmt.Sprintf("proc-%d", p.ID),
				EventType:   evType,
				CSGEndpoint: strings.TrimSpace(p.CSGEndpoint),
				ProcessID:   p.ID,
				ProcessName: procName,
				Message:     strings.Join(reasonParts, " · "),
				OccurredAt:  p.UpdatedAt.UTC().Format(time.RFC3339),
			},
		})
	}

	sort.Slice(collected, func(i, j int) bool {
		if !collected[i].ts.Equal(collected[j].ts) {
			return collected[i].ts.After(collected[j].ts)
		}
		return collected[i].dto.EventID > collected[j].dto.EventID
	})
	if len(collected) > limit {
		collected = collected[:limit]
	}
	for _, item := range collected {
		events = append(events, item.dto)
	}
	return events, nil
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
	live, err := depsFromContext(c).HubManager().FetchAgentCSGTopology(c.Request.Context(), id, csgAddr, userID, isAdmin)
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

package catalog

import (
	"errors"
	"regexp"
	"strings"

	"code-contract/internal/server/topology/archsnap"
	"code-contract/models"
	"code-contract/pkg/agentproto"

	"gorm.io/gorm"
)

// CSGReconcileState represents the 3-way reconciliation status between live CSG and SSOT.
type CSGReconcileState string

const (
	CSGReconcileMatched       CSGReconcileState = "MATCHED"
	CSGReconcileUndeclared    CSGReconcileState = "UNDECLARED_IN_SSOT"
	CSGReconcileMissingInLive CSGReconcileState = "MISSING_IN_LIVE"
)

var (
	// ErrInvalidGroupTarget indicates the functional group does not belong to the selected subsystem.
	ErrInvalidGroupTarget = errors.New("功能组不属于指定子系统")

	// ErrCatalogForbidden indicates user lacks RBAC permissions to confirm or inspect a catalog service.
	ErrCatalogForbidden = errors.New("无权操作该服务契约的 Proto 映射")

	nonCodeCharsPattern = regexp.MustCompile(`[^A-Za-z0-9_-]+`)
)

// ReconciledCSGService merges a live CSG service instance (or SSOT-declared service missing in live)
// with SSOT relational IDs.
type ReconciledCSGService struct {
	ServiceName       string            `json:"service_name"`
	Addr              string            `json:"addr"`
	Transport         string            `json:"transport"`
	HostIP            string            `json:"host_ip"`
	Port              uint16            `json:"port"`
	ServerPID         uint32            `json:"server_pid"`
	ServerProc        string            `json:"server_proc,omitempty"`
	OsNodeID          uint32            `json:"os_node_id,omitempty"`
	Version           uint64            `json:"version,omitempty"`
	ResolvedBySub     bool              `json:"resolved_by_sub,omitempty"`
	State             CSGReconcileState `json:"state"`
	SSOTServiceID     *uint64           `json:"ssot_service_id,omitempty"`
	SSOTModuleID      *uint64           `json:"ssot_module_id,omitempty"`
	SSOTModuleCode    string            `json:"ssot_module_code,omitempty"`
	SSOTModuleName    string            `json:"ssot_module_name,omitempty"`
	SSOTArchProcessID *uint64           `json:"ssot_arch_process_id,omitempty"`
	SSOTProtoSvc      string            `json:"ssot_proto_svc,omitempty"`
	ExpectedPort      int               `json:"expected_port,omitempty"`
}

// ReconciledCSGSubscription merges a live CSG subscription (or SSOT dependency missing in live).
type ReconciledCSGSubscription struct {
	ClientPID   uint32            `json:"client_pid"`
	ClientProc  string            `json:"client_proc"`
	ClientAddr  string            `json:"client_addr"`
	ServiceName string            `json:"service_name"`
	State       CSGReconcileState `json:"state"`
	SSOTDepID   *uint64           `json:"ssot_dep_id,omitempty"`
}

// CSGReconcileSummary summarizes the 3-state diff counts across services and subscriptions.
type CSGReconcileSummary struct {
	LiveServiceCount   int `json:"live_service_count"`
	MatchedCount       int `json:"matched_count"`
	UndeclaredCount    int `json:"undeclared_count"`
	MissingInLiveCount int `json:"missing_in_live_count"`
	LiveSubCount       int `json:"live_sub_count"`
	SubMatchedCount    int `json:"sub_matched_count"`
	SubUndeclaredCount int `json:"sub_undeclared_count"`
	SubMissingCount    int `json:"sub_missing_count"`
}

// CSGTopologyReconcileResp is returned by GET /api/agents/:id/csg/topology.
type CSGTopologyReconcileResp struct {
	AgentID              uint64                       `json:"agent_id"`
	DiscoveryMode        string                       `json:"discovery_mode"`
	CSGEndpoints         []agentproto.CSGEndpointInfo `json:"csg_endpoints"`
	PortUsages           []agentproto.CSGPortUsage    `json:"port_usages,omitempty"`
	Services             []ReconciledCSGService       `json:"services"`
	Subscriptions        []ReconciledCSGSubscription  `json:"subscriptions"`
	Summary              CSGReconcileSummary          `json:"summary"`
	FilteredRemoteCount  int                          `json:"filtered_remote_count"`
	FilteredTransientCnt int                          `json:"filtered_transient_count"`
	CapturedAt           string                       `json:"captured_at"`
	Errors               []string                     `json:"errors,omitempty"`
}

// ReconcileLiveCSGWithSSOT compares live Agent CSG discovery output against SSOT definitions
// mounted on agentID and global ModuleService declarations.
func ReconcileLiveCSGWithSSOT(db *gorm.DB, agentID uint64, live *agentproto.CSGTopologyReport) (*CSGTopologyReconcileResp, error) {
	if live == nil {
		live = &agentproto.CSGTopologyReport{}
	}

	var agent models.Agent
	_ = db.First(&agent, agentID).Error
	pid := agent.ProductID

	var procs []models.Process
	if err := db.Where("agent_id = ?", agentID).Find(&procs).Error; err != nil {
		return nil, err
	}
	mountedArchProcIDs := make(map[uint64]struct{}, len(procs))
	mountedPortByArchProcID := make(map[uint64]int, len(procs))
	for _, p := range procs {
		mountedArchProcIDs[p.ArchProcessID] = struct{}{}
		if p.EffectiveListenPort > 0 {
			mountedPortByArchProcID[p.ArchProcessID] = p.EffectiveListenPort
		}
	}

	snap, _ := archsnap.LoadProductArchSnapshot(db, pid)

	var archProcs []models.ArchProcess
	apQ := db.Model(&models.ArchProcess{})
	if pid > 0 {
		apQ = apQ.Where("product_id = ?", pid)
	}
	_ = apQ.Find(&archProcs).Error
	archProcByID := make(map[uint64]models.ArchProcess, len(archProcs))
	for _, ap := range archProcs {
		archProcByID[ap.ID] = ap
	}

	var allSvcs []models.ModuleService
	svcQ := db.Model(&models.ModuleService{})
	if pid > 0 {
		svcQ = svcQ.Where("product_id = ?", pid)
	}
	if err := svcQ.Order("id ASC").Find(&allSvcs).Error; err != nil {
		return nil, err
	}

	byExactName := make(map[string]models.ModuleService, len(allSvcs))
	byNormName := make(map[string]models.ModuleService, len(allSvcs))
	mountedServices := make([]models.ModuleService, 0)
	for _, s := range allSvcs {
		byExactName[s.ServiceName] = s
		byNormName[archsnap.StripCSGPIDSuffix(s.ServiceName)] = s
		if protoSvc := strings.TrimSpace(s.ProtoServiceName); protoSvc != "" {
			if _, exists := byExactName[protoSvc]; !exists {
				byExactName[protoSvc] = s
			}
			normProto := archsnap.StripCSGPIDSuffix(protoSvc)
			if _, exists := byNormName[normProto]; !exists {
				byNormName[normProto] = s
			}
		}
		if s.ModuleElementID != nil && snap != nil {
			for _, apID := range snap.BoundArchProcessIDs(*s.ModuleElementID) {
				if _, ok := mountedArchProcIDs[apID]; ok {
					mountedServices = append(mountedServices, s)
					break
				}
			}
		}
	}

	endpoints := live.CSGEndpoints
	if endpoints == nil {
		endpoints = []agentproto.CSGEndpointInfo{}
	}
	resp := &CSGTopologyReconcileResp{
		AgentID:              agentID,
		DiscoveryMode:        live.DiscoveryMode,
		CSGEndpoints:         endpoints,
		PortUsages:           live.PortUsages,
		Services:             []ReconciledCSGService{},
		Subscriptions:        []ReconciledCSGSubscription{},
		FilteredRemoteCount:  live.FilteredRemoteCount,
		FilteredTransientCnt: live.FilteredTransientCnt,
		CapturedAt:           live.CapturedAt,
		Errors:               live.Errors,
	}
	resp.Summary.LiveSubCount = len(live.Subscriptions)

	populateSSOTServiceMeta := func(item *ReconciledCSGService, svc models.ModuleService, includeExpectedPort bool) {
		sid := svc.ID
		item.SSOTServiceID = &sid
		item.SSOTProtoSvc = strings.TrimSpace(svc.ProtoServiceName)
		if svc.ModuleElementID != nil && *svc.ModuleElementID > 0 {
			mid := uint64(*svc.ModuleElementID)
			item.SSOTModuleID = &mid
			if snap != nil {
				if summary := snap.ModuleSummary(*svc.ModuleElementID); summary != nil {
					item.SSOTModuleCode = summary.Code
					item.SSOTModuleName = summary.Name
				}
				if primaryAP := snap.PrimaryArchProcessID(*svc.ModuleElementID); primaryAP != nil {
					item.SSOTArchProcessID = primaryAP
					if includeExpectedPort {
						if p := mountedPortByArchProcID[*primaryAP]; p > 0 {
							item.ExpectedPort = p
						} else if ap, ok := archProcByID[*primaryAP]; ok && ap.DefaultListenPort > 0 {
							item.ExpectedPort = ap.DefaultListenPort
						}
					}
				}
			}
		}
	}

	matchedSvcIDs := make(map[uint64]struct{})
	for _, ls := range live.Services {
		if ls.IsRemoteLDC || (!ls.IsLocal && ls.OsNodeID > 0) {
			continue
		}
		resp.Summary.LiveServiceCount++
		item := ReconciledCSGService{
			ServiceName:   ls.ServiceName,
			Addr:          ls.Addr,
			Transport:     ls.Transport,
			HostIP:        ls.HostIP,
			Port:          ls.Port,
			ServerPID:     ls.ServerPID,
			ServerProc:    ls.ServerProc,
			OsNodeID:      ls.OsNodeID,
			Version:       ls.Version,
			ResolvedBySub: ls.ResolvedBySub,
		}

		matched, ok := byExactName[ls.ServiceName]
		if !ok {
			matched, ok = byNormName[archsnap.StripCSGPIDSuffix(ls.ServiceName)]
		}
		if ok {
			item.State = CSGReconcileMatched
			populateSSOTServiceMeta(&item, matched, false)
			matchedSvcIDs[matched.ID] = struct{}{}
			resp.Summary.MatchedCount++
		} else {
			item.State = CSGReconcileUndeclared
			resp.Summary.UndeclaredCount++
		}
		resp.Services = append(resp.Services, item)
	}

	for _, ms := range mountedServices {
		if _, seen := matchedSvcIDs[ms.ID]; seen {
			continue
		}
		item := ReconciledCSGService{
			ServiceName: ms.ServiceName,
			State:       CSGReconcileMissingInLive,
		}
		populateSSOTServiceMeta(&item, ms, true)
		resp.Summary.MissingInLiveCount++
		resp.Services = append(resp.Services, item)
	}

	var deps []models.ModuleDependency
	depQ := db.Preload("Service").
		Preload("Contract").
		Where("is_external = ?", false)
	if pid > 0 {
		depQ = depQ.Where("product_id = ?", pid)
	}
	if err := depQ.Order("id ASC").Find(&deps).Error; err != nil {
		return nil, err
	}

	type depKey struct {
		procHint string
		svcNorm  string
	}
	depByKey := make(map[depKey]models.ModuleDependency)
	mountedDeps := make([]models.ModuleDependency, 0)
	for _, d := range deps {
		if d.ConsumerElementID == 0 {
			continue
		}
		var targetName string
		if d.Service != nil {
			targetName = d.Service.ServiceName
		} else if d.Contract != nil {
			targetName = d.Contract.ServiceName
		}
		if targetName == "" {
			continue
		}
		normTarget := archsnap.StripCSGPIDSuffix(targetName)
		if snap != nil {
			if summary := snap.ModuleSummary(d.ConsumerElementID); summary != nil {
				depByKey[depKey{procHint: strings.ToLower(summary.Code), svcNorm: normTarget}] = d
			}
			isMounted := false
			for _, apID := range snap.BoundArchProcessIDs(d.ConsumerElementID) {
				if ap, ok := archProcByID[apID]; ok {
					for _, h := range []string{ap.Code, ap.Name, ap.DefaultCmdPattern} {
						if hn := strings.ToLower(strings.TrimSpace(h)); hn != "" {
							depByKey[depKey{procHint: hn, svcNorm: normTarget}] = d
						}
					}
				}
				if _, ok := mountedArchProcIDs[apID]; ok {
					isMounted = true
				}
			}
			if isMounted {
				mountedDeps = append(mountedDeps, d)
			}
		}
	}

	matchedDepIDs := make(map[uint64]struct{})
	for _, lsub := range live.Subscriptions {
		item := ReconciledCSGSubscription{
			ClientPID:   lsub.ClientPID,
			ClientProc:  lsub.ClientProc,
			ClientAddr:  lsub.ClientAddr,
			ServiceName: lsub.ServiceName,
		}
		procHint := strings.ToLower(strings.TrimSpace(lsub.ClientProc))
		normSvc := archsnap.StripCSGPIDSuffix(lsub.ServiceName)
		if d, ok := depByKey[depKey{procHint: procHint, svcNorm: normSvc}]; ok {
			did := d.ID
			item.State = CSGReconcileMatched
			item.SSOTDepID = &did
			matchedDepIDs[d.ID] = struct{}{}
			resp.Summary.SubMatchedCount++
		} else {
			item.State = CSGReconcileUndeclared
			resp.Summary.SubUndeclaredCount++
		}
		resp.Subscriptions = append(resp.Subscriptions, item)
	}

	for _, d := range mountedDeps {
		if _, seen := matchedDepIDs[d.ID]; seen {
			continue
		}
		did := d.ID
		var svcName string
		if d.Service != nil {
			svcName = d.Service.ServiceName
		} else if d.Contract != nil {
			svcName = d.Contract.ServiceName
		}
		procName := ""
		if snap != nil {
			if summary := snap.ModuleSummary(d.ConsumerElementID); summary != nil {
				procName = summary.Code
			}
			if primaryAP := snap.PrimaryArchProcessID(d.ConsumerElementID); primaryAP != nil {
				if ap, ok := archProcByID[*primaryAP]; ok {
					procName = ap.Code
				}
			}
		}
		resp.Summary.SubMissingCount++
		resp.Subscriptions = append(resp.Subscriptions, ReconciledCSGSubscription{
			ClientProc:  procName,
			ServiceName: svcName,
			State:       CSGReconcileMissingInLive,
			SSOTDepID:   &did,
		})
	}

	return resp, nil
}

// ============================================================================
// Part 3: M31 统一契约服务目录、三级 .pb 撮合与权威环境五态健康雷达 (ADR-24 §5.10)
// ============================================================================

const (
	RadarStateHealthy         = "HEALTHY"
	RadarStateShadowLive      = "SHADOW_LIVE"
	RadarStateUnclaimedOrphan = "UNCLAIMED_ORPHAN"
	RadarStatePhantomProto    = "PHANTOM_PROTO"
	RadarStateVanishedClaimed = "VANISHED_CLAIMED"
	RadarStatePlacementDrift  = "PLACEMENT_DRIFT"
)

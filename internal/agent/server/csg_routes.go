package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"code-contract/internal/agent/csg"
	"code-contract/pkg/agentproto"
	"code-contract/pkg/crosrpc"
	"code-contract/pkg/ebpf"
)

func (s *AgentServer) locateCSGEndpoints() []agentproto.CSGEndpointInfo {
	eps, err := csg.LocateCSGEndpoints(csg.LocateOptions{
		CLICSGAddrs: s.cfg.CSGAddrs,
		ProcRoot:    s.cfg.ProcRoot,
		RootPath:    s.cfg.RootPath,
	})
	if err != nil {
		return nil
	}
	return eps
}

func (s *AgentServer) resolveEffectiveCSGAddrForRoot(explicit, processRootPath string) (csgAddr string, tenantRoot string, ambiguous []agentproto.CSGEndpointInfo) {
	eps := s.locateCSGEndpoints()
	normProcRoot := ebpf.NormalizePathPrefix(processRootPath)
	if trimmed := strings.TrimSpace(explicit); trimmed != "" {
		for _, ep := range eps {
			if ep.Addr() == trimmed {
				tenantRoot = csg.DeriveEndpointTenantRoot(ep)
				break
			}
		}
		if tenantRoot == "" {
			tenantRoot = normProcRoot
		}
		return trimmed, tenantRoot, nil
	}

	if normProcRoot != "" {
		var matched []agentproto.CSGEndpointInfo
		for _, ep := range eps {
			epRoot := csg.DeriveEndpointTenantRoot(ep)
			if epRoot != "" && (ebpf.PathWithinPrefix(normProcRoot, epRoot) || ebpf.PathWithinPrefix(epRoot, normProcRoot)) {
				matched = append(matched, ep)
			}
		}
		if len(matched) == 1 {
			return matched[0].Addr(), csg.DeriveEndpointTenantRoot(matched[0]), nil
		}
	}

	if len(s.cfg.CSGAddrs) == 1 && strings.TrimSpace(s.cfg.CSGAddrs[0]) != "" {
		addr := strings.TrimSpace(s.cfg.CSGAddrs[0])
		for _, ep := range eps {
			if ep.Addr() == addr {
				tenantRoot = csg.DeriveEndpointTenantRoot(ep)
				break
			}
		}
		return addr, tenantRoot, nil
	}
	if len(eps) == 1 {
		return eps[0].Addr(), csg.DeriveEndpointTenantRoot(eps[0]), nil
	}
	if len(eps) > 1 {
		// 多租户端点并存且未指定明确端点：禁止静默抽选“第一个”，返回候选由调用策略决定回退或 409 拒猜
		return "", normProcRoot, eps
	}
	return "", normProcRoot, nil
}

func (s *AgentServer) resolveEffectiveCSGAddr(explicit string) string {
	addr, _, _ := s.resolveEffectiveCSGAddrForRoot(explicit, "")
	if addr != "" {
		return addr
	}
	if len(s.cfg.CSGAddrs) > 0 && strings.TrimSpace(s.cfg.CSGAddrs[0]) != "" {
		return strings.TrimSpace(s.cfg.CSGAddrs[0])
	}
	eps := s.locateCSGEndpoints()
	if len(eps) > 0 {
		return eps[0].Addr()
	}
	return ""
}

func (s *AgentServer) discoverCSGAndFuse(ctx context.Context, explicitCSGAddr string, l1Procs []agentproto.DiscoveredProcess, subEnrich bool) (*agentproto.CSGTopologyReport, []agentproto.DiscoveredProcess, error) {
	csgAddr := s.resolveEffectiveCSGAddr(explicitCSGAddr)
	return csg.DiscoverAndFuse(ctx, csg.DiscovererConfig{
		Locate: csg.LocateOptions{
			CLICSGAddrs: s.cfg.CSGAddrs,
			ProcRoot:    s.cfg.ProcRoot,
			RootPath:    s.cfg.RootPath,
		},
		MonitorAddr: s.cfg.CSGMonitorAddr,
		CSGAddr:     csgAddr,
		LocalPIDs:   l1Procs,
		SubEnrich:   subEnrich && csgAddr != "",
	})
}

func (s *AgentServer) handleCSGTopology(w http.ResponseWriter, r *http.Request) {
	procs, l1Err := s.procScanner.ScanListenProcesses()
	subEnrich := true
	if raw := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("sub_enrich"))); raw == "0" || raw == "false" {
		subEnrich = false
	}
	rep, _, err := s.discoverCSGAndFuse(r.Context(), r.URL.Query().Get("csg_addr"), procs, subEnrich)
	if err != nil {
		http.Error(w, fmt.Sprintf("CSG 拓扑发现失败: %v", err), http.StatusInternalServerError)
		return
	}
	if l1Err != nil {
		rep.Errors = append(rep.Errors, fmt.Sprintf("L1 proc scan degraded: %v", l1Err))
	}
	if s.cfg.Verbose {
		s.logf("[Agent][CSGTopo] L1扫描=%d, mode=%s, 发现服务数=%d, 订阅数=%d, errors=%d", len(procs), rep.DiscoveryMode, len(rep.Services), len(rep.Subscriptions), len(rep.Errors))
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(rep)
}

func (s *AgentServer) prepareReplayCSG(ctx context.Context, w http.ResponseWriter, req *agentproto.ExecuteReplayReq) (simCtrl *csg.SimController, simOut *csg.SimPrepareOutput, effectivePort uint16, resolvedIP string, resolvedPID uint32, tenantRoot string, handled bool) {
	effectivePort = req.ProcessSpec.ListenPort
	strat, ok := agentproto.ParseCSGReplayStrategy(string(req.CSGStrategy))
	if !ok {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"error": fmt.Sprintf("非法 CSG 仿真策略: %s", req.CSGStrategy),
		})
		return nil, nil, effectivePort, "", 0, "", true
	}

	var mockPort uint16
	if strat != agentproto.CSGStrategyPassthrough && s.replayExec != nil {
		var lErr error
		mockPort, lErr = s.replayExec.EnsureMockListener()
		if lErr != nil {
			http.Error(w, fmt.Sprintf("初始化 Mock 监听端口失败: %v", lErr), http.StatusInternalServerError)
			return nil, nil, effectivePort, "", 0, "", true
		}
	}

	explicitCSG := strings.TrimSpace(req.CSGAddr)
	if explicitCSG == "" {
		explicitCSG = strings.TrimSpace(req.ProcessSpec.CSGAddr)
	}
	csgAddr, inferredTenantRoot, ambiguousEps := s.resolveEffectiveCSGAddrForRoot(explicitCSG, req.ProcessSpec.RootPath)
	tenantRoot = inferredTenantRoot
	if tenantRoot == "" {
		tenantRoot = ebpf.NormalizePathPrefix(req.ProcessSpec.RootPath)
	}

	if csgAddr == "" && len(ambiguousEps) > 1 && (strat == agentproto.CSGStrategyClientInject || strat == agentproto.CSGStrategyPubStub) {
		if s.replayExec != nil {
			s.replayExec.CloseMockListener()
		}
		cands := make([]agentproto.DialTargetCandidate, 0, len(ambiguousEps))
		for _, ep := range ambiguousEps {
			cands = append(cands, agentproto.DialTargetCandidate{
				ServiceName: ep.Addr(),
				PID:         ep.PID,
				DialAddr:    ep.Addr(),
				WorkDir:     ep.WorkDir,
			})
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"code":       agentproto.ErrCodeAmbiguousTarget,
			"error":      fmt.Sprintf("宿主机存在 %d 个 CSG 租户端点，未指定 csg_addr 且无法从进程根路径唯一确定，拒绝猜测", len(ambiguousEps)),
			"candidates": cands,
		})
		return nil, nil, effectivePort, "", 0, tenantRoot, true
	}

	simCtrl = csg.NewSimController()
	out, err := simCtrl.Prepare(ctx, csg.SimPrepareInput{
		Strategy:         strat,
		CSGAddr:          csgAddr,
		ExplicitDialAddr: req.ExplicitDialAddr,
		FallbackHostIP:   req.FallbackHostIP,
		ProcessSpec:      req.ProcessSpec,
		StrictPin:        req.StrictDialTarget,
		VerifyProc:       true,
		ProcRoot:         s.cfg.ProcRoot,
		RootPath:         s.cfg.RootPath,
		CLICSGAddrs:      s.cfg.CSGAddrs,
		MockDataPort:     mockPort,
		ListenPort:       req.ProcessSpec.ListenPort,
		TargetServices:   req.TargetServices,
		IngressServices:  extractIngressServices(req),
		Snapshots:        req.CSGSnapshots,
		BindAddrBegin:    req.BindAddrBegin,
		BindAddrEnd:      req.BindAddrEnd,
		BindAddrIP:       req.BindAddrIP,
		BindAckFormat:    req.BindAckFormat,
		Timeout:          3 * time.Second,
	})
	if err != nil {
		report := simCtrl.Report()
		_ = simCtrl.Cleanup()
		if s.replayExec != nil {
			s.replayExec.CloseMockListener()
		}
		w.Header().Set("Content-Type", "application/json")
		var notPubErr *csg.ServiceNotPublishedError
		var driftErr *csg.DialTargetDriftError
		var ambigErr *csg.AmbiguousTargetError
		var meshErr *csg.MeshUnsupportedError
		switch {
		case errors.Is(err, csg.ErrInvalidBindConfig):
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"error": err.Error(),
			})
		case errors.As(err, &notPubErr):
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"error":              err.Error(),
				"code":               agentproto.ErrCodeServiceNotPublished,
				"csg_sandbox_report": report,
			})
		case errors.Is(err, csg.ErrServiceAlreadyPublished):
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"error":              err.Error(),
				"code":               csg.ErrCodeServiceAlreadyPublished,
				"csg_sandbox_report": report,
			})
		case errors.As(err, &driftErr):
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"error":              err.Error(),
				"code":               agentproto.ErrCodeDialTargetDrift,
				"csg_sandbox_report": report,
			})
		case errors.As(err, &ambigErr):
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"error":              err.Error(),
				"code":               agentproto.ErrCodeAmbiguousTarget,
				"candidates":         ambigErr.Candidates,
				"csg_sandbox_report": report,
			})
		case errors.As(err, &meshErr) || errors.Is(err, csg.ErrDataPlaneMeshUnsupported):
			w.WriteHeader(http.StatusUnprocessableEntity)
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"error":              err.Error(),
				"code":               csg.ErrCodeDataPlaneMeshUnsupported,
				"csg_sandbox_report": report,
			})
		default:
			w.WriteHeader(http.StatusBadGateway)
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"error":              err.Error(),
				"csg_sandbox_report": report,
			})
		}
		return nil, nil, effectivePort, "", 0, tenantRoot, true
	}

	if out != nil {
		if out.TargetDialAddr != "" {
			if ip, p, ok := csg.ParseCSGAddr(out.TargetDialAddr); ok && p > 0 {
				effectivePort = p
				resolvedIP = ip
			}
		}
		if out.ResolvedPID > 0 {
			resolvedPID = out.ResolvedPID
		}
		if out.Resolution != nil {
			if out.Resolution.TenantRoot != "" {
				tenantRoot = out.Resolution.TenantRoot
			}
			if out.Resolution.DialIP != "" {
				resolvedIP = out.Resolution.DialIP
			}
			if out.Resolution.DialPort > 0 {
				effectivePort = out.Resolution.DialPort
			}
		}
	}
	return simCtrl, out, effectivePort, resolvedIP, resolvedPID, tenantRoot, false
}

func (s *AgentServer) finishCSGSim(sim *csg.SimController, taskID uint64) {
	if s.ebpfMgr != nil {
		s.ebpfMgr.ResetPassthrough()
	}
	if s.replayExec != nil {
		s.replayExec.SetTargetDialOverride("")
		s.replayExec.SetTargetDialResolver(nil)
	}
	if sim == nil {
		return
	}
	_ = sim.Cleanup()
	if s.replayExec != nil && taskID > 0 {
		rep := sim.Report()
		if rep != nil {
			s.replayExec.AttachCSGSandboxReport(taskID, rep, rep.ErrorCode)
		}
	}
	s.mu.Lock()
	if s.activeCSGSim == sim {
		s.activeCSGSim = nil
	}
	s.mu.Unlock()
}

func extractIngressServices(req *agentproto.ExecuteReplayReq) []string {
	if req == nil {
		return nil
	}
	seen := make(map[string]struct{})
	var out []string
	addPacket := func(raw []byte) {
		if len(raw) < crosrpc.CommHeadLen {
			return
		}
		pkt, err := crosrpc.ParsePacket(raw)
		if err != nil || pkt.Req == nil {
			return
		}
		name := strings.TrimSpace(pkt.Req.ServiceName)
		if name == "" {
			return
		}
		if _, ok := seen[name]; !ok {
			seen[name] = struct{}{}
			out = append(out, name)
		}
	}
	for _, it := range req.IngressItems {
		addPacket(it.RawReq)
	}
	for _, raw := range req.IngressRequests {
		addPacket(raw)
	}
	return out
}

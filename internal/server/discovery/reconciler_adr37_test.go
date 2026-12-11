package discovery

import (
	"context"
	"errors"
	"testing"

	"code-contract/models"
	"code-contract/pkg/agentproto"
)

type multiEndpointDiscoveryFetcher struct {
	reportsByCSG map[string]*agentproto.CSGTopologyReport
	procsByCSG   map[string][]agentproto.DiscoveredProcess
	errByCSG     map[string]error
}

func (f *multiEndpointDiscoveryFetcher) FetchAgentCSGTopology(ctx context.Context, agentID uint64, csgAddr string, currentUserID uint, isAdmin bool) (*agentproto.CSGTopologyReport, error) {
	if err := f.errByCSG[csgAddr]; err != nil {
		return nil, err
	}
	return f.reportsByCSG[csgAddr], nil
}

func (f *multiEndpointDiscoveryFetcher) FetchAgentDiscoveredProcesses(ctx context.Context, agentID uint64, currentUserID uint, isAdmin bool) ([]agentproto.DiscoveredProcess, error) {
	if err := f.errByCSG[""]; err != nil {
		return nil, err
	}
	return f.procsByCSG[""], nil
}

func (f *multiEndpointDiscoveryFetcher) FetchAgentDiscoveredProcessesWithCSG(ctx context.Context, agentID uint64, csgAddr string, currentUserID uint, isAdmin bool) ([]agentproto.DiscoveredProcess, error) {
	if err := f.errByCSG[csgAddr]; err != nil {
		return nil, err
	}
	return f.procsByCSG[csgAddr], nil
}

func TestEnrollAndReconcile_MultiTenantEndpointsIsolated_ADR37(t *testing.T) {
	db := setupEnrollBaseDB(t)
	_ = db.Model(&models.ModuleSetting{}).Where("setting_key = ?", "discovery.stale_miss_threshold").Update("setting_val", "2").Error

	agent := models.Agent{Name: "host-a", Endpoint: "http://198.51.100.10:9091", Scope: models.ScopeShared, Status: models.AgentStatusOnline}
	if err := db.Create(&agent).Error; err != nil {
		t.Fatalf("create agent: %v", err)
	}

	epRoot := "198.51.100.10:31800"
	epTenantA := "198.51.100.10:31806"

	fetcher := &multiEndpointDiscoveryFetcher{
		reportsByCSG: map[string]*agentproto.CSGTopologyReport{
			epRoot: {
				DiscoveryMode: "CROSTCP_RPCMON",
				CSGEndpoints:  []agentproto.CSGEndpointInfo{{ListenIP: "198.51.100.10", ListenPort: 31800, WorkDir: "/home/root/SW", Source: "PROC_LISTEN"}},
				Services: []agentproto.CSGServiceInfo{
					{ServiceName: "BizService-BizService", Addr: "tcp://ipv4:198.51.100.10:10053", Transport: "TCP", HostIP: "198.51.100.10", Port: 10053, ServerPID: 20101, ServerProc: "BizProc", IsLocal: true},
				},
			},
			epTenantA: {
				DiscoveryMode: "CROSTCP_RPCMON",
				CSGEndpoints:  []agentproto.CSGEndpointInfo{{ListenIP: "198.51.100.10", ListenPort: 31806, WorkDir: "/home/tenant-a/SW", Source: "PROC_LISTEN"}},
				Services: []agentproto.CSGServiceInfo{
					// 故意复用 10053 验证跨租户端口不冲突，同时测试后续动态漂移到 17278
					{ServiceName: "BizService-BizService", Addr: "tcp://ipv4:198.51.100.10:10053", Transport: "TCP", HostIP: "198.51.100.10", Port: 10053, ServerPID: 20301, ServerProc: "BizProc", IsLocal: true},
				},
			},
		},
		procsByCSG: map[string][]agentproto.DiscoveredProcess{
			epRoot: {
				{PID: 20101, ListenPort: 10053, ListenIP: "198.51.100.10", CSGEndpoint: epRoot, ExeName: "BizProc", ExePath: "/home/root/SW/bin/BizProc", WorkDir: "/home/root/SW", Cmdline: "/home/root/SW/bin/BizProc --env=root", Transports: []string{"TCP"}},
			},
			epTenantA: {
				{PID: 20301, ListenPort: 10053, ListenIP: "198.51.100.10", CSGEndpoint: epTenantA, ExeName: "BizProc", ExePath: "/home/tenant-a/SW/bin/BizProc", WorkDir: "/home/tenant-a/SW", Cmdline: "/home/tenant-a/SW/bin/BizProc --env=tenant-a", Transports: []string{"TCP"}},
			},
		},
		errByCSG: map[string]error{},
	}

	liveSvc := NewLiveDiscoveryService(db, fetcher)

	// 1. 分别在 epRoot 与 epTenantA 纳管同一逻辑进程 (BizProc)
	liveRoot, err := liveSvc.GetLiveDiscovery(context.Background(), agent.ID, epRoot, false, 1, true)
	if err != nil || len(liveRoot.Processes) != 1 {
		t.Fatalf("liveRoot failed: err=%v procs=%d", err, len(liveRoot.Processes))
	}
	enrollRoot, err := Enroll(context.Background(), db, liveSvc, EnrollInput{
		AgentID: agent.ID, CSGAddr: epRoot,
		Items: []EnrollItemInput{{ProcessKey: liveRoot.Processes[0].ProcessKey}}, OperatorID: 1, IsAdmin: true, BypassRateLimit: true,
	})
	if err != nil || len(enrollRoot.Enrolled) != 1 {
		t.Fatalf("enrollRoot failed: err=%v res=%+v", err, enrollRoot)
	}

	liveTenantA, err := liveSvc.GetLiveDiscovery(context.Background(), agent.ID, epTenantA, false, 1, true)
	if err != nil || len(liveTenantA.Processes) != 1 {
		t.Fatalf("liveTenantA failed: err=%v procs=%d", err, len(liveTenantA.Processes))
	}
	// 验证 epTenantA 尚未纳管，不得被 epRoot 污染误判为 ENROLLED
	if liveTenantA.Processes[0].EnrollStatus != "UNENROLLED" {
		t.Fatalf("expected epTenantA process UNENROLLED before enroll, got %s", liveTenantA.Processes[0].EnrollStatus)
	}

	enrollTenantA, err := Enroll(context.Background(), db, liveSvc, EnrollInput{
		AgentID: agent.ID, CSGAddr: epTenantA,
		Items: []EnrollItemInput{{ProcessKey: liveTenantA.Processes[0].ProcessKey}}, OperatorID: 1, IsAdmin: true, BypassRateLimit: true,
	})
	if err != nil || len(enrollTenantA.Enrolled) != 1 {
		t.Fatalf("enrollTenantA failed: err=%v res=%+v", err, enrollTenantA)
	}
	if enrollRoot.Enrolled[0].ProcessID == enrollTenantA.Enrolled[0].ProcessID {
		t.Fatalf("expected distinct Process rows for %s and %s", epRoot, epTenantA)
	}

	var procA models.Process
	_ = db.First(&procA, enrollTenantA.Enrolled[0].ProcessID).Error
	if procA.CSGEndpoint != epTenantA || procA.ListenIP != "198.51.100.10" || procA.EffectiveListenPort != 10053 {
		t.Fatalf("expected csg_endpoint=%s listen_ip=198.51.100.10 port=10053, got %+v", epTenantA, procA)
	}

	// 2. PhysicalReconciler 隔离巡检：epRoot 下线 BizService 且报错，但 epTenantA 服务漂移到新端口 17278 并保持 ACTIVE
	fetcher.reportsByCSG[epRoot].Services = nil
	fetcher.reportsByCSG[epTenantA].Services = []agentproto.CSGServiceInfo{
		{ServiceName: "BizService-BizService", Addr: "tcp://ipv4:198.51.100.10:17278", Transport: "TCP", HostIP: "198.51.100.10", Port: 17278, ServerPID: 20302, ServerProc: "BizProc", IsLocal: true},
	}
	fetcher.procsByCSG[epTenantA] = []agentproto.DiscoveredProcess{
		{PID: 20302, ListenPort: 17278, ListenIP: "198.51.100.10", CSGEndpoint: epTenantA, ExeName: "BizProc", ExePath: "/home/tenant-a/SW/bin/BizProc", WorkDir: "/home/tenant-a/SW", Cmdline: "/home/tenant-a/SW/bin/BizProc --env=tenant-a", Transports: []string{"TCP"}},
	}

	rec := NewPhysicalReconciler(db, liveSvc)
	for round := 0; round < 2; round++ {
		if err := rec.ReconcileAgent(context.Background(), agent.ID); err != nil {
			t.Fatalf("ReconcileAgent round %d failed: %v", round, err)
		}
	}

	var plcRoot, plcTenantA models.ServicePlacement
	_ = db.Where("process_id = ?", enrollRoot.Enrolled[0].ProcessID).First(&plcRoot).Error
	_ = db.Where("process_id = ?", enrollTenantA.Enrolled[0].ProcessID).First(&plcTenantA).Error
	if plcRoot.Status != models.PlacementStatusStale || plcRoot.MissCount != 2 {
		t.Fatalf("expected epRoot placement decayed to STALE(miss=2), got status=%s miss=%d", plcRoot.Status, plcRoot.MissCount)
	}
	if plcTenantA.Status != models.PlacementStatusActive || plcTenantA.MissCount != 0 {
		t.Fatalf("expected epTenantA placement unaffected (ACTIVE, miss=0), got status=%s miss=%d", plcTenantA.Status, plcTenantA.MissCount)
	}

	// 验证 epTenantA DISCOVERY 动态端口已随重启漂移刷新为 17278
	_ = db.First(&procA, procA.ID).Error
	if procA.EffectiveListenPort != 17278 {
		t.Fatalf("expected epTenantA EffectiveListenPort refreshed to 17278, got %d", procA.EffectiveListenPort)
	}

	// 3. 单端点探测失败（epRoot 返回 error）仅冻结 epRoot，不影响 epTenantA
	fetcher.errByCSG[epRoot] = errors.New("dlink timeout on 31800")
	if err := rec.ReconcileAgent(context.Background(), agent.ID); err != nil {
		t.Fatalf("ReconcileAgent with partial endpoint error should not fail: %v", err)
	}
	_ = db.Where("process_id = ?", enrollRoot.Enrolled[0].ProcessID).First(&plcRoot).Error
	if plcRoot.MissCount != 2 {
		t.Fatalf("expected epRoot frozen at miss=2 during error, got %d", plcRoot.MissCount)
	}
}

func TestPhysicalReconciler_RearmHookOnPortDrift(t *testing.T) {
	db := setupEnrollBaseDB(t)
	agent := models.Agent{Name: "host-rearm", Endpoint: "http://198.51.100.10:9091", Scope: models.ScopeShared, Status: models.AgentStatusOnline}
	if err := db.Create(&agent).Error; err != nil {
		t.Fatalf("create agent: %v", err)
	}

	epTenantA := "198.51.100.10:31806"
	fetcher := &multiEndpointDiscoveryFetcher{
		reportsByCSG: map[string]*agentproto.CSGTopologyReport{
			epTenantA: {
				DiscoveryMode: "CROSTCP_RPCMON",
				CSGEndpoints:  []agentproto.CSGEndpointInfo{{ListenIP: "198.51.100.10", ListenPort: 31806, WorkDir: "/home/tenant-a/SW", Source: "PROC_LISTEN"}},
				Services: []agentproto.CSGServiceInfo{
					{ServiceName: "BizService-BizService", Addr: "tcp://ipv4:198.51.100.10:10053", Transport: "TCP", HostIP: "198.51.100.10", Port: 10053, ServerPID: 20301, ServerProc: "BizProc", IsLocal: true},
				},
			},
		},
		procsByCSG: map[string][]agentproto.DiscoveredProcess{
			epTenantA: {
				{PID: 20301, ListenPort: 10053, ListenIP: "198.51.100.10", CSGEndpoint: epTenantA, ExeName: "BizProc", ExePath: "/home/tenant-a/SW/bin/BizProc", WorkDir: "/home/tenant-a/SW", Cmdline: "/home/tenant-a/SW/bin/BizProc", Transports: []string{"TCP"}},
			},
		},
		errByCSG: map[string]error{},
	}

	liveSvc := NewLiveDiscoveryService(db, fetcher)
	liveResp, err := liveSvc.GetLiveDiscovery(context.Background(), agent.ID, epTenantA, false, 1, true)
	if err != nil {
		t.Fatalf("GetLiveDiscovery failed: %v", err)
	}
	enrollRes, err := Enroll(context.Background(), db, liveSvc, EnrollInput{
		AgentID: agent.ID, CSGAddr: epTenantA,
		Items: []EnrollItemInput{{ProcessKey: liveResp.Processes[0].ProcessKey}}, OperatorID: 1, IsAdmin: true, BypassRateLimit: true,
	})
	if err != nil {
		t.Fatalf("Enroll failed: %v", err)
	}
	procID := enrollRes.Enrolled[0].ProcessID
	_ = db.Model(&models.Process{}).Where("id = ?", procID).Updates(map[string]interface{}{
		"probe_desired_state": models.ProbeDesiredStateArmed,
		"probe_status":        models.ProbeStatusReady,
	}).Error

	var hookCalls int
	rec := NewPhysicalReconciler(db, liveSvc)
	rec.SetRearmHook(func(_ context.Context, aid uint64) {
		if aid == agent.ID {
			hookCalls++
		}
	})

	// 1. 端口未变且已是 READY -> 不触发 rearmHook
	if err := rec.ReconcileAgent(context.Background(), agent.ID); err != nil {
		t.Fatalf("ReconcileAgent round 1 failed: %v", err)
	}
	if hookCalls != 0 {
		t.Fatalf("expected 0 rearmHook calls when unchanged, got %d", hookCalls)
	}

	// 2. 端口漂移 10053 -> 17278 -> 触发 rearmHook
	fetcher.reportsByCSG[epTenantA].Services = []agentproto.CSGServiceInfo{
		{ServiceName: "BizService-BizService", Addr: "tcp://ipv4:198.51.100.10:17278", Transport: "TCP", HostIP: "198.51.100.10", Port: 17278, ServerPID: 20302, ServerProc: "BizProc", IsLocal: true},
	}
	fetcher.procsByCSG[epTenantA] = []agentproto.DiscoveredProcess{
		{PID: 20302, ListenPort: 17278, ListenIP: "198.51.100.10", CSGEndpoint: epTenantA, ExeName: "BizProc", ExePath: "/home/tenant-a/SW/bin/BizProc", WorkDir: "/home/tenant-a/SW", Cmdline: "/home/tenant-a/SW/bin/BizProc", Transports: []string{"TCP"}},
	}
	if err := rec.ReconcileAgent(context.Background(), agent.ID); err != nil {
		t.Fatalf("ReconcileAgent round 2 failed: %v", err)
	}
	if hookCalls != 1 {
		t.Fatalf("expected 1 rearmHook call on port drift, got %d", hookCalls)
	}

	// 3. 下轮无变化 -> 不再重复触发
	if err := rec.ReconcileAgent(context.Background(), agent.ID); err != nil {
		t.Fatalf("ReconcileAgent round 3 failed: %v", err)
	}
	if hookCalls != 1 {
		t.Fatalf("expected rearmHook calls stay at 1 when steady, got %d", hookCalls)
	}
}

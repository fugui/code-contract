package csg_test

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"code-contract/internal/agent/csg"
	"code-contract/pkg/agentproto"
	"code-contract/pkg/csgdlink"
	"code-contract/pkg/csgmock"
	"code-contract/pkg/rpcmon"
)

func TestLocateCSGEndpoints_MultiTenantPriority(t *testing.T) {
	procRoot := t.TempDir()
	netDir := filepath.Join(procRoot, "net")
	if err := os.MkdirAll(netDir, 0o755); err != nil {
		t.Fatalf("mkdir proc/net failed: %v", err)
	}

	// Build fake /proc/net/tcp:
	// - LISTEN on 0.0.0.0:31806 (hex 00000000:7C3E) st=0A
	// - ESTABLISHED to 10.29.92.80:31808 (hex 505C1D0A:7C40) st=01
	// - LISTEN outside range on 31999 (7CFF) -> ignored
	fakeTCP := strings.Join([]string{
		"  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode",
		"   0: 00000000:7C3E 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 10001 1 00000000 100 0 0 10 0",
		"   1: 0100007F:9999 505C1D0A:7C40 01 00000000:00000000 00:00000000 00000000  1000        0 10002 1 00000000 20 4 30 10 -1",
		"   2: 00000000:7CFF 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 10003 1 00000000 100 0 0 10 0",
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(netDir, "tcp"), []byte(fakeTCP), 0o644); err != nil {
		t.Fatalf("write fake /proc/net/tcp failed: %v", err)
	}

	// Map socket:[10001] -> pid 4100 (csg_server)
	fdDir := filepath.Join(procRoot, "4100", "fd")
	if err := os.MkdirAll(fdDir, 0o755); err != nil {
		t.Fatalf("mkdir pid fd failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(procRoot, "4100", "comm"), []byte("csg_server\n"), 0o644); err != nil {
		t.Fatalf("write comm failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(procRoot, "4100", "cmdline"), []byte("/opt/dopra/csg_server\x00--port=31806\x00"), 0o644); err != nil {
		t.Fatalf("write cmdline failed: %v", err)
	}
	if err := os.Symlink("socket:[10001]", filepath.Join(fdDir, "5")); err != nil {
		t.Fatalf("symlink socket inode failed: %v", err)
	}

	eps, err := csg.LocateCSGEndpoints(csg.LocateOptions{
		CLICSGAddrs: []string{"127.0.0.1:31801"},
		EnvCSGAddr:  "ipv4:10.29.92.81:31802",
		ProcRoot:    procRoot,
		PortMin:     31800,
		PortMax:     31900,
	})
	if err != nil {
		t.Fatalf("LocateCSGEndpoints failed: %v", err)
	}

	if len(eps) != 4 {
		t.Fatalf("expected 4 endpoints, got %d: %+v", len(eps), eps)
	}
	if eps[0].Source != "CLI_FLAG" || eps[0].Addr() != "127.0.0.1:31801" {
		t.Fatalf("priority[0] mismatch: %+v", eps[0])
	}
	if eps[1].Source != "ENV" || eps[1].Addr() != "10.29.92.81:31802" {
		t.Fatalf("priority[1] mismatch: %+v", eps[1])
	}
	if eps[2].Source != "PROC_LISTEN" || eps[2].Addr() != "127.0.0.1:31806" || eps[2].PID != 4100 || eps[2].ExeName != "csg_server" {
		t.Fatalf("priority[2] mismatch: %+v", eps[2])
	}
	if eps[3].Source != "PROC_ESTABLISHED" || eps[3].Addr() != "10.29.92.80:31808" {
		t.Fatalf("priority[3] mismatch: %+v", eps[3])
	}
}

type scaleSnapshotProvider struct {
	snap rpcmon.Snapshot
}

func (p *scaleSnapshotProvider) Snapshot() rpcmon.Snapshot { return p.snap }

func TestDiscoverAndFuse_709Servers724Clients_RemoteLDCFiltered(t *testing.T) {
	// Spin up an in-process MockCSGServer (dlink) + a large-scale CrosTCP rpcmon server
	// simulating 709 local+remote servers, 724 clients, pure clients (listen_port==0),
	// dophi_mesh:// instances, cross-board remote LDC IPs, and transient rpcmon_probe entries.
	mockCSG := csgmock.NewMockCSGServer("127.0.0.1:0")
	if err := mockCSG.Start(); err != nil {
		t.Fatalf("mockCSG.Start failed: %v", err)
	}
	defer mockCSG.Close()

	var snap rpcmon.Snapshot
	snap.Ports = []rpcmon.PortUsage{{IPAddr: "127.0.0.1", Used: 700, Total: 16384}}

	// Build 709 servers:
	// - [0..698] local tcp://ipv4:127.0.0.1:<20000+i> (699 servers)
	// - [699] local dophi_mesh://ipv4:127.0.0.1:28000 (1 mesh server with no TCP listen socket)
	// - [700..708] remote LDC tcp://ipv4:10.200.99.88:<21000+i> (9 cross-board servers -> filtered!)
	for i := 0; i < 709; i++ {
		svcName := fmt.Sprintf("BizSvc%03d-BizSvc%03d", i, i)
		pid := uint32(5000 + i)
		switch {
		case i < 699:
			addr := fmt.Sprintf("tcp://ipv4:127.0.0.1:%d", 20000+i)
			snap.Servers = append(snap.Servers, rpcmon.ServerEntry{
				ProcName:   fmt.Sprintf("biz_proc_%03d", i),
				Pid:        pid,
				ServerName: svcName,
				ServerAddr: addr,
			})
			if i < 3 {
				// Publish a few to mockCSG so Sub->Unsub enrichment populates OsNodeID & Version!
				mockCSG.SeedInstance(csgdlink.Instance{
					ClientID: uint64(100 + i),
					Version:  99,
					ProcID:   pid,
					OsNodeID: 12,
					Name32:   "Compat" + strconv.Itoa(i),
					Addr:     addr,
					Name64:   svcName,
				})
			}
		case i == 699:
			addr := "dophi_mesh://ipv4:127.0.0.1:28000"
			snap.Servers = append(snap.Servers, rpcmon.ServerEntry{
				ProcName:   "mesh_worker",
				Pid:        pid,
				ServerName: svcName,
				ServerAddr: addr,
			})
			mockCSG.SeedInstance(csgdlink.Instance{
				ClientID: 888,
				Version:  5,
				ProcID:   pid,
				OsNodeID: 3,
				Name32:   "MeshCompat",
				Addr:     addr,
				Name64:   svcName,
			})
		default:
			snap.Servers = append(snap.Servers, rpcmon.ServerEntry{
				ProcName:   "remote_ldc_proc",
				Pid:        pid,
				ServerName: svcName,
				ServerAddr: fmt.Sprintf("tcp://ipv4:10.200.99.88:%d", 21000+i),
			})
		}
	}

	// Build 724 clients:
	// - [0..718] local clients (including pure clients with listen_port==0)
	// - [719..720] transient rpcmon_probe entries -> filtered as transient!
	// - [721..723] remote LDC clients (10.200.99.88) -> filtered as remote LDC!
	for i := 0; i < 724; i++ {
		svcName := fmt.Sprintf("BizSvc%03d-BizSvc%03d", i%3, i%3)
		switch {
		case i == 719 || i == 720:
			snap.Clients = append(snap.Clients, rpcmon.ClientEntry{
				ProcName:   "rpcmon_probe",
				Pid:        uint32(9000 + i),
				ClientAddr: "127.0.0.1",
				ServerName: rpcmon.ServiceName,
			})
		case i >= 721:
			snap.Clients = append(snap.Clients, rpcmon.ClientEntry{
				ProcName:   "remote_client",
				Pid:        uint32(9000 + i),
				ClientAddr: "10.200.99.88",
				ServerName: svcName,
			})
		default:
			snap.Clients = append(snap.Clients, rpcmon.ClientEntry{
				ProcName:   fmt.Sprintf("pure_cli_%03d", i),
				Pid:        uint32(7000 + i),
				ClientAddr: "127.0.0.1",
				ServerName: svcName,
			})
		}
	}

	monLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mon failed: %v", err)
	}
	defer monLn.Close()
	go func() {
		_ = rpcmon.NewServer(&scaleSnapshotProvider{snap: snap}).Serve(monLn)
	}()

	// Local L1 process list intentionally only has a couple TCP listen processes
	// (no pure clients, no mesh_worker). DiscoverAndFuse must backfill all of them!
	l1Procs := []agentproto.DiscoveredProcess{
		{PID: 5000, ListenPort: 20000, ExeName: "biz_proc_000", Cmdline: "/app/biz_proc_000"},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	report, fusedProcs, err := csg.DiscoverAndFuse(ctx, csg.DiscovererConfig{
		MonitorAddr: monLn.Addr().String(),
		CSGAddr:     mockCSG.Addr(),
		LocalIPs:    []string{"127.0.0.1"},
		LocalPIDs:   l1Procs,
		SubEnrich:   true,
	})
	if err != nil {
		t.Fatalf("DiscoverAndFuse failed: %v", err)
	}

	if report.DiscoveryMode != "CROSTCP_RPCMON" {
		t.Fatalf("DiscoveryMode = %q, want CROSTCP_RPCMON", report.DiscoveryMode)
	}
	if len(report.Services) != 709 {
		t.Fatalf("expected 709 services (700 local + 9 remote LDC), got %d", len(report.Services))
	}
	// Remote LDC count: 9 servers + 3 clients = 12
	if report.FilteredRemoteCount != 12 {
		t.Fatalf("FilteredRemoteCount = %d, want 12", report.FilteredRemoteCount)
	}
	if report.FilteredTransientCnt != 2 {
		t.Fatalf("FilteredTransientCnt = %d, want 2", report.FilteredTransientCnt)
	}
	if len(report.Subscriptions) != 719 {
		t.Fatalf("expected 719 local subscriptions, got %d", len(report.Subscriptions))
	}
	for _, sub := range report.Subscriptions {
		if !sub.IsLocal {
			t.Fatalf("non-local subscription leaked into report.Subscriptions: %+v", sub)
		}
	}
	if len(report.RawClients) != 722 {
		t.Fatalf("expected 722 raw clients (719 local + 3 remote LDC), got %d", len(report.RawClients))
	}
	var localClientCnt, remoteClientCnt int
	for _, rc := range report.RawClients {
		if rc.IsLocal && !rc.IsRemoteLDC {
			localClientCnt++
		} else if !rc.IsLocal && rc.IsRemoteLDC {
			remoteClientCnt++
		} else {
			t.Fatalf("unexpected raw client flags: %+v", rc)
		}
	}
	if localClientCnt != 719 || remoteClientCnt != 3 {
		t.Fatalf("raw clients local=%d remote=%d, want 719/3", localClientCnt, remoteClientCnt)
	}

	// Verify dlink Sub->Unsub enrichment happened only for local services and left remote LDC untouched!
	var found0, foundMesh bool
	var localSvcCnt, remoteSvcCnt int
	for _, s := range report.Services {
		if s.IsLocal && !s.IsRemoteLDC {
			localSvcCnt++
		} else if !s.IsLocal && s.IsRemoteLDC {
			remoteSvcCnt++
			if s.HostIP != "10.200.99.88" {
				t.Fatalf("unexpected remote LDC HostIP: %+v", s)
			}
			if s.ResolvedBySub {
				t.Fatalf("remote LDC service must not be enriched via dlink Sub: %+v", s)
			}
		} else {
			t.Fatalf("unexpected service flags: %+v", s)
		}
		if s.ServiceName == "BizSvc000-BizSvc000" {
			found0 = true
			if !s.ResolvedBySub || s.OsNodeID != 12 || s.Version != 99 {
				t.Fatalf("expected BizSvc000 to be enriched via dlink Sub, got %+v", s)
			}
		}
		if s.ServiceName == "BizSvc699-BizSvc699" {
			foundMesh = true
			if s.Transport != "MESH" || s.Port != 28000 || !s.ResolvedBySub {
				t.Fatalf("expected BizSvc699 MESH service enriched, got %+v", s)
			}
		}
	}
	if localSvcCnt != 700 || remoteSvcCnt != 9 {
		t.Fatalf("services local=%d remote=%d, want 700/9", localSvcCnt, remoteSvcCnt)
	}
	if !found0 || !foundMesh {
		t.Fatalf("missing expected services found0=%v foundMesh=%v", found0, foundMesh)
	}

	// Verify fused L1+L2 process list backfilled pure client (listen_port==0) and dophi_mesh worker,
	// and never included remote LDC server/client PIDs.
	procByPID := make(map[uint32]agentproto.DiscoveredProcess, len(fusedProcs))
	for _, p := range fusedProcs {
		procByPID[p.PID] = p
	}
	for pid := uint32(5700); pid <= 5708; pid++ {
		if _, leaked := procByPID[pid]; leaked {
			t.Fatalf("remote LDC server PID %d leaked into fusedProcs: %+v", pid, procByPID[pid])
		}
	}
	for pid := uint32(9721); pid <= 9723; pid++ {
		if _, leaked := procByPID[pid]; leaked {
			t.Fatalf("remote LDC client PID %d leaked into fusedProcs: %+v", pid, procByPID[pid])
		}
	}
	if pMesh, ok := procByPID[5699]; !ok || len(pMesh.ServiceNames) != 1 || pMesh.IsPureClient {
		t.Fatalf("mesh_worker process (PID 5699) not properly backfilled: ok=%v proc=%+v", ok, pMesh)
	}
	if pCli, ok := procByPID[7000]; !ok || !pCli.IsPureClient || pCli.ListenPort != 0 {
		t.Fatalf("pure_cli_000 (PID 7000) not marked IsPureClient with ListenPort=0: ok=%v proc=%+v", ok, pCli)
	}

	// Ensure MockCSGServer has zero dangling subscriptions after Sub->Unsub enrichment!
	if leftovers := mockCSG.Snapshot().Clients; len(leftovers) != 0 {
		t.Fatalf("expected 0 leftover dlink subscriptions after DiscoverAndFuse, got %+v", leftovers)
	}
}

func TestDiscoverAndFuse_DeduplicatesMultiPortLocalPID(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	report, fused, err := csg.DiscoverAndFuse(ctx, csg.DiscovererConfig{
		Locate:   csg.LocateOptions{ProcRoot: t.TempDir()},
		LocalIPs: []string{"127.0.0.1"},
		LocalPIDs: []agentproto.DiscoveredProcess{
			{PID: 4242, ExeName: "multi-port-svc", ListenPort: 31806},
			{PID: 4242, ExeName: "multi-port-svc", ListenPort: 31901, ServiceNames: []string{"ExtraSvc"}},
		},
	})
	if err != nil {
		t.Fatalf("DiscoverAndFuse failed: %v", err)
	}
	if report == nil {
		t.Fatal("expected non-nil report")
	}
	if len(fused) != 1 {
		t.Fatalf("expected 1 deduplicated PID entry, got %d: %+v", len(fused), fused)
	}
	if fused[0].ListenPort != 31806 || len(fused[0].ServiceNames) != 1 || fused[0].ServiceNames[0] != "ExtraSvc" {
		t.Fatalf("unexpected merged process fields: %+v", fused[0])
	}
}

func TestDiscoverAndFuse_BareIPRemoteLDCFilteredAndSubEnrichBackfillsAddr(t *testing.T) {
	mockCSG := csgmock.NewMockCSGServer("127.0.0.1:0")
	if err := mockCSG.Start(); err != nil {
		t.Fatalf("mockCSG.Start failed: %v", err)
	}
	defer mockCSG.Close()

	mockCSG.SeedInstance(csgdlink.Instance{
		ClientID: 11,
		Version:  7,
		ProcID:   6001,
		OsNodeID: 1,
		Name32:   "LocalTCP",
		Addr:     "tcp://ipv4:127.0.0.1:28101",
		Name64:   "LocalTCP-LocalTCP",
	})
	mockCSG.SeedInstance(csgdlink.Instance{
		ClientID: 12,
		Version:  8,
		ProcID:   6002,
		OsNodeID: 2,
		Name32:   "LocalMesh",
		Addr:     "dophi_mesh://ipv4:127.0.0.1:28102",
		Name64:   "LocalMesh-LocalMesh",
	})

	snap := rpcmon.Snapshot{
		Ports: []rpcmon.PortUsage{{IPAddr: "127.0.0.1", Used: 2, Total: 1200}},
		Servers: []rpcmon.ServerEntry{
			{ProcName: "local_tcp_svr", Pid: 6001, ServerName: "LocalTCP-LocalTCP", ServerAddr: "127.0.0.1"},
			{ProcName: "local_mesh_svr", Pid: 6002, ServerName: "LocalMesh-LocalMesh", ServerAddr: "ipv4:127.0.0.1"},
			{ProcName: "remote_ldc_svr", Pid: 900001, ServerName: "RemoteLDC-RemoteLDC", ServerAddr: "10.1.126.150"},
		},
		Clients: []rpcmon.ClientEntry{
			{ProcName: "local_cli", Pid: 6003, ClientAddr: "127.0.0.1", ServerName: "LocalTCP-LocalTCP"},
			{ProcName: "remote_cli", Pid: 900002, ClientAddr: "ipv4:10.1.126.150", ServerName: "LocalTCP-LocalTCP"},
		},
	}

	monLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mon failed: %v", err)
	}
	defer monLn.Close()
	go func() {
		_ = rpcmon.NewServer(&scaleSnapshotProvider{snap: snap}).Serve(monLn)
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	report, fusedProcs, err := csg.DiscoverAndFuse(ctx, csg.DiscovererConfig{
		MonitorAddr: monLn.Addr().String(),
		CSGAddr:     mockCSG.Addr(),
		LocalIPs:    []string{"127.0.0.1"},
		SubEnrich:   true,
	})
	if err != nil {
		t.Fatalf("DiscoverAndFuse failed: %v", err)
	}
	if len(report.Services) != 3 {
		t.Fatalf("expected 3 services (2 local + 1 bare-IP remote LDC), got %d: %+v", len(report.Services), report.Services)
	}
	if len(report.Subscriptions) != 1 {
		t.Fatalf("expected 1 local subscription (1 remote LDC client filtered), got %d: %+v", len(report.Subscriptions), report.Subscriptions)
	}
	if len(report.RawClients) != 2 {
		t.Fatalf("expected 2 raw clients (1 local + 1 remote LDC), got %d: %+v", len(report.RawClients), report.RawClients)
	}
	var rawLocal, rawRemote int
	for _, rc := range report.RawClients {
		if rc.IsLocal && !rc.IsRemoteLDC {
			rawLocal++
		} else if !rc.IsLocal && rc.IsRemoteLDC {
			rawRemote++
		} else {
			t.Fatalf("unexpected raw client flags: %+v", rc)
		}
	}
	if rawLocal != 1 || rawRemote != 1 {
		t.Fatalf("expected raw clients local=1 remote=1, got %d/%d", rawLocal, rawRemote)
	}
	if report.FilteredRemoteCount != 2 {
		t.Fatalf("expected FilteredRemoteCount=2, got %d", report.FilteredRemoteCount)
	}

	byName := make(map[string]agentproto.CSGServiceInfo, len(report.Services))
	for _, s := range report.Services {
		byName[s.ServiceName] = s
	}
	if tcpSvc := byName["LocalTCP-LocalTCP"]; tcpSvc.Addr != "tcp://ipv4:127.0.0.1:28101" || tcpSvc.Transport != "TCP" || tcpSvc.Port != 28101 || !tcpSvc.ResolvedBySub || !tcpSvc.IsLocal || tcpSvc.IsRemoteLDC {
		t.Fatalf("expected LocalTCP bare IP enriched to full tcp URI & port, got %+v", tcpSvc)
	}
	if meshSvc := byName["LocalMesh-LocalMesh"]; meshSvc.Addr != "dophi_mesh://ipv4:127.0.0.1:28102" || meshSvc.Transport != "MESH" || meshSvc.Port != 28102 || !meshSvc.ResolvedBySub || !meshSvc.IsLocal || meshSvc.IsRemoteLDC {
		t.Fatalf("expected LocalMesh bare IP enriched to full dophi_mesh URI & port, got %+v", meshSvc)
	}
	if remoteSvc := byName["RemoteLDC-RemoteLDC"]; remoteSvc.IsLocal || !remoteSvc.IsRemoteLDC || remoteSvc.HostIP != "10.1.126.150" || remoteSvc.ResolvedBySub {
		t.Fatalf("expected RemoteLDC preserved without dlink Sub enrichment, got %+v", remoteSvc)
	}

	procByPID := make(map[uint32]agentproto.DiscoveredProcess, len(fusedProcs))
	for _, p := range fusedProcs {
		procByPID[p.PID] = p
	}
	if _, leaked := procByPID[900001]; leaked {
		t.Fatalf("remote bare-IP server leaked into fusedProcs: %+v", procByPID[900001])
	}
	if _, leaked := procByPID[900002]; leaked {
		t.Fatalf("remote client leaked into fusedProcs: %+v", procByPID[900002])
	}
	if pTCP := procByPID[6001]; pTCP.ListenPort != 28101 {
		t.Fatalf("expected local_tcp_svr ListenPort=28101 backfilled from SubEnrich, got %+v", pTCP)
	}
	if pMesh := procByPID[6002]; pMesh.ListenPort != 0 {
		t.Fatalf("expected local_mesh_svr ListenPort=0 (non-TCP mesh port must not populate TCP ListenPort), got %+v", pMesh)
	}
}

func TestDiscoverAndFuse_MeshMonitorUnreachable_SurfacesExplicitError(t *testing.T) {
	mockCSG := csgmock.NewMockCSGServer("127.0.0.1:0")
	if err := mockCSG.Start(); err != nil {
		t.Fatalf("mockCSG.Start failed: %v", err)
	}
	defer mockCSG.Close()

	// Pick an unused local TCP port so dialing mesh fails deterministically.
	unusedLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen temp failed: %v", err)
	}
	unusedAddr := unusedLn.Addr().String()
	_ = unusedLn.Close()

	// Real-world scenario: CSG publishes RPCMonitorService ONLY via dophi_mesh:// (no tcp://).
	mockCSG.SeedInstance(csgdlink.Instance{
		ClientID: 1,
		ProcID:   4001,
		Addr:     "dophi_mesh://ipv4:" + unusedAddr,
		Name64:   rpcmon.ServiceName,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	report, _, err := csg.DiscoverAndFuse(ctx, csg.DiscovererConfig{
		Locate:   csg.LocateOptions{ProcRoot: t.TempDir()},
		CSGAddr:  mockCSG.Addr(),
		LocalIPs: []string{"127.0.0.1"},
	})
	if err != nil {
		t.Fatalf("DiscoverAndFuse returned error: %v", err)
	}
	if report.DiscoveryMode != "PROC_ONLY" {
		t.Fatalf("DiscoveryMode = %q, want PROC_ONLY", report.DiscoveryMode)
	}
	if len(report.Errors) == 0 {
		t.Fatalf("expected non-empty report.Errors explaining unreachable dophi_mesh:// RPCMonitorService")
	}
	joined := strings.Join(report.Errors, " | ")
	if !strings.Contains(joined, "dophi_mesh://") || !strings.Contains(joined, unusedAddr) {
		t.Fatalf("expected error to mention dophi_mesh:// and %s, got: %s", unusedAddr, joined)
	}
}

func TestDiscoverAndFuse_MeshOnlyMonitor_AutoUsesPureGoCrosMeshAndFusesMeshProc(t *testing.T) {
	mockCSG := csgmock.NewMockCSGServer("127.0.0.1:0")
	if err := mockCSG.Start(); err != nil {
		t.Fatalf("mockCSG.Start failed: %v", err)
	}
	defer mockCSG.Close()

	meshLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mesh rpcmon failed: %v", err)
	}
	defer meshLn.Close()

	snap := rpcmon.Snapshot{
		Ports: []rpcmon.PortUsage{{IPAddr: "127.0.0.1", Used: 12, Total: 1200}},
		Servers: []rpcmon.ServerEntry{
			{ProcName: "optl_mesh_svr", Pid: 7788, ServerName: "OptlMeshSvc-OptlMeshSvc", ServerAddr: "127.0.0.1"},
		},
		Clients: []rpcmon.ClientEntry{
			{ProcName: "optl_mesh_cli", Pid: 7789, ClientAddr: "127.0.0.1", ServerName: "OptlMeshSvc-OptlMeshSvc"},
		},
	}
	go func() {
		_ = rpcmon.NewServer(&scaleSnapshotProvider{snap: snap}).ServeMesh(meshLn)
	}()

	// CSG publishes RPCMonitorService ONLY via dophi_mesh:// (no tcp://) and no MonitorAddr configured.
	mockCSG.SeedInstance(csgdlink.Instance{
		ClientID: 1,
		ProcID:   4001,
		Addr:     "dophi_mesh://ipv4:" + meshLn.Addr().String(),
		Name64:   rpcmon.ServiceName,
	})
	mockCSG.SeedInstance(csgdlink.Instance{
		ClientID: 2,
		ProcID:   7788,
		OsNodeID: 9,
		Version:  12,
		Addr:     "dophi_mesh://ipv4:127.0.0.1:16000",
		Name64:   "OptlMeshSvc-OptlMeshSvc",
	})

	// Build fake /proc/7788 so L2 fusion can enrich cmdline for pure dophi_mesh process.
	procRoot := t.TempDir()
	pidDir := filepath.Join(procRoot, "7788")
	if err := os.MkdirAll(pidDir, 0o755); err != nil {
		t.Fatalf("mkdir fake pid dir failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(pidDir, "comm"), []byte("optl_mesh_svr\n"), 0o644); err != nil {
		t.Fatalf("write comm failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(pidDir, "cmdline"), []byte("/opt/sw/bin/optl_mesh_svr\x00--role=optl\x00"), 0o644); err != nil {
		t.Fatalf("write cmdline failed: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	report, fusedProcs, err := csg.DiscoverAndFuse(ctx, csg.DiscovererConfig{
		Locate:    csg.LocateOptions{ProcRoot: procRoot},
		CSGAddr:   mockCSG.Addr(),
		LocalIPs:  []string{"127.0.0.1"},
		SubEnrich: true,
	})
	if err != nil {
		t.Fatalf("DiscoverAndFuse failed: %v", err)
	}
	if report.DiscoveryMode != "CROSMESH_RPCMON" {
		t.Fatalf("DiscoveryMode = %q, want CROSMESH_RPCMON (errors=%v)", report.DiscoveryMode, report.Errors)
	}
	if len(report.Errors) != 0 {
		t.Fatalf("expected 0 errors on CROSMESH_RPCMON success, got: %v", report.Errors)
	}
	if len(report.Services) != 1 || report.Services[0].Transport != "MESH" || report.Services[0].Addr != "dophi_mesh://ipv4:127.0.0.1:16000" {
		t.Fatalf("unexpected mesh service: %+v", report.Services)
	}
	if len(report.Subscriptions) != 1 || report.Subscriptions[0].ClientProc != "optl_mesh_cli" {
		t.Fatalf("unexpected subscriptions: %+v", report.Subscriptions)
	}

	var foundMeshProc bool
	for _, p := range fusedProcs {
		if p.PID == 7788 {
			foundMeshProc = true
			if p.ListenPort != 0 {
				t.Fatalf("expected mesh proc ListenPort=0, got %d", p.ListenPort)
			}
			if !strings.Contains(p.Cmdline, "optl_mesh_svr --role=optl") {
				t.Fatalf("expected cmdline backfilled from /proc, got %q", p.Cmdline)
			}
			if len(p.Transports) != 1 || p.Transports[0] != "MESH" {
				t.Fatalf("expected Transports=[MESH], got %+v", p.Transports)
			}
		}
	}
	if !foundMeshProc {
		t.Fatalf("expected PID 7788 backfilled in fusedProcs: %+v", fusedProcs)
	}
}

func TestDiscoverAndFuse_TCPMonitorFails_FallbacksToCrosMesh(t *testing.T) {
	mockCSG := csgmock.NewMockCSGServer("127.0.0.1:0")
	if err := mockCSG.Start(); err != nil {
		t.Fatalf("mockCSG.Start failed: %v", err)
	}
	defer mockCSG.Close()

	// Allocate and immediately close a TCP listener to get an unreachable TCP monitor address.
	deadTCPLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen dead tcp failed: %v", err)
	}
	deadTCPAddr := deadTCPLn.Addr().String()
	_ = deadTCPLn.Close()

	meshLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mesh rpcmon failed: %v", err)
	}
	defer meshLn.Close()

	snap := rpcmon.Snapshot{
		Servers: []rpcmon.ServerEntry{
			{ProcName: "fallback_mesh_svr", Pid: 7901, ServerName: "FallbackSvc-FallbackSvc", ServerAddr: "dophi_mesh://ipv4:127.0.0.1:16100"},
		},
	}
	go func() {
		_ = rpcmon.NewServer(&scaleSnapshotProvider{snap: snap}).ServeMesh(meshLn)
	}()

	// Seed BOTH a dead tcp:// instance and a live dophi_mesh:// instance for RPCMonitorService.
	mockCSG.SeedInstance(csgdlink.Instance{
		ClientID: 1,
		ProcID:   4001,
		Addr:     "tcp://ipv4:" + deadTCPAddr,
		Name64:   rpcmon.ServiceName,
	})
	mockCSG.SeedInstance(csgdlink.Instance{
		ClientID: 2,
		ProcID:   4001,
		Addr:     "dophi_mesh://ipv4:" + meshLn.Addr().String(),
		Name64:   rpcmon.ServiceName,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	report, _, err := csg.DiscoverAndFuse(ctx, csg.DiscovererConfig{
		Locate:   csg.LocateOptions{ProcRoot: t.TempDir()},
		CSGAddr:  mockCSG.Addr(),
		LocalIPs: []string{"127.0.0.1"},
	})
	if err != nil {
		t.Fatalf("DiscoverAndFuse failed: %v", err)
	}
	if report.DiscoveryMode != "CROSMESH_RPCMON" {
		t.Fatalf("DiscoveryMode = %q, want CROSMESH_RPCMON after TCP fallback (errors=%v)", report.DiscoveryMode, report.Errors)
	}
	if len(report.Services) != 1 || report.Services[0].ServiceName != "FallbackSvc-FallbackSvc" {
		t.Fatalf("unexpected services after fallback: %+v", report.Services)
	}
	if len(report.Errors) != 1 || !strings.Contains(report.Errors[0], "自动回退 dophi_mesh") {
		t.Fatalf("expected fallback diagnostic in report.Errors, got: %v", report.Errors)
	}
}

func TestLocateCSGEndpoints_FiltersByRootPathAndPopulatesExePath(t *testing.T) {
	procRoot := t.TempDir()
	netDir := filepath.Join(procRoot, "net")
	if err := os.MkdirAll(netDir, 0o755); err != nil {
		t.Fatalf("mkdir proc/net failed: %v", err)
	}

	fakeTCP := strings.Join([]string{
		"  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode",
		"   0: 00000000:7C3E 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 10001", // :31806 LISTEN (env_a)
		"   1: 00000000:7C3F 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 10002", // :31807 LISTEN (env_b)
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(netDir, "tcp"), []byte(fakeTCP), 0o644); err != nil {
		t.Fatalf("write fake /proc/net/tcp failed: %v", err)
	}

	mkCSGProc := func(pid, inode, exeTarget, cwdTarget, cmd string) {
		pDir := filepath.Join(procRoot, pid)
		fdDir := filepath.Join(pDir, "fd")
		_ = os.MkdirAll(fdDir, 0o755)
		_ = os.WriteFile(filepath.Join(pDir, "comm"), []byte("csg_server\n"), 0o644)
		_ = os.WriteFile(filepath.Join(pDir, "cmdline"), []byte(cmd), 0o644)
		_ = os.Symlink(exeTarget, filepath.Join(pDir, "exe"))
		_ = os.Symlink(cwdTarget, filepath.Join(pDir, "cwd"))
		_ = os.Symlink("socket:["+inode+"]", filepath.Join(fdDir, "4"))
	}

	mkCSGProc("4101", "10001", "/opt/env_a/bin/csg_server", "/opt/env_a", "./csg_server\x00--port=31806")
	mkCSGProc("4102", "10002", "/opt/env_b/bin/csg_server", "/opt/env_b", "./csg_server\x00--port=31807")

	epsAll, err := csg.LocateCSGEndpoints(csg.LocateOptions{ProcRoot: procRoot})
	if err != nil || len(epsAll) != 2 {
		t.Fatalf("expected 2 endpoints without RootPath, got %+v (err=%v)", epsAll, err)
	}
	if epsAll[0].ExePath != "/opt/env_a/bin/csg_server" || epsAll[0].WorkDir != "/opt/env_a" {
		t.Fatalf("expected ExePath and WorkDir populated on CSGEndpointInfo, got %+v", epsAll[0])
	}

	epsEnvB, err := csg.LocateCSGEndpoints(csg.LocateOptions{ProcRoot: procRoot, RootPath: "/opt/env_b"})
	if err != nil {
		t.Fatalf("LocateCSGEndpoints with RootPath failed: %v", err)
	}
	if len(epsEnvB) != 1 || epsEnvB[0].ListenPort != 31807 || epsEnvB[0].PID != 4102 {
		t.Fatalf("expected only env_b csg_server on :31807, got %+v", epsEnvB)
	}
}

func TestParseProcMapsBusinessLibs_FiltersSystemAndDedupes(t *testing.T) {
	sample := strings.Join([]string{
		"7f1000-7f1010 r-xp 00000000 08:01 11 /lib/x86_64-linux-gnu/libc-2.31.so",
		"7f1010-7f1020 r-xp 00000000 08:01 12 /usr/lib/x86_64-linux-gnu/libstdc++.so.6",
		"7f1020-7f1030 r-xp 00000000 08:01 13 /usr/local/lib/libssl.so.3",
		"7f1030-7f1040 r-xp 00000000 00:00 0 [vdso]",
		"7f1040-7f1050 r-xp 00000000 08:01 21 /opt/app/lib/libcommon_auth.so",
		"7f1050-7f1060 r--p 00010000 08:01 21 /opt/app/lib/libcommon_auth.so",
		"7f1060-7f1070 r-xp 00000000 08:01 22 /opt/app/plugins/liborder_pricing.so.1.2 (deleted)",
		"7f1070-7f1080 r-xp 00000000 08:01 23 /opt/app/lib/libpthread.so.0",
		"7f1080-7f1090 r-xp 00000000 08:01 24 /opt/app/bin/sut-order",
	}, "\n")

	libs := csg.ParseProcMapsBusinessLibs(strings.NewReader(sample))
	want := []string{"libcommon_auth.so", "liborder_pricing.so.1.2"}
	if len(libs) != len(want) || libs[0] != want[0] || libs[1] != want[1] {
		t.Fatalf("ParseProcMapsBusinessLibs() = %v, want %v", libs, want)
	}
}

func TestDiscoverAndFuse_SamplesLoadedLibsFromProcMaps(t *testing.T) {
	procRoot := t.TempDir()
	pidDir := filepath.Join(procRoot, "5150")
	if err := os.MkdirAll(pidDir, 0o755); err != nil {
		t.Fatalf("mkdir pid dir failed: %v", err)
	}
	_ = os.WriteFile(filepath.Join(pidDir, "comm"), []byte("sut-order\n"), 0o644)
	_ = os.WriteFile(filepath.Join(pidDir, "cmdline"), []byte("/opt/env_a/bin/sut-order\x00--port=9001"), 0o644)
	_ = os.Symlink("/opt/env_a/bin/sut-order", filepath.Join(pidDir, "exe"))
	_ = os.Symlink("/opt/env_a", filepath.Join(pidDir, "cwd"))
	mapsContent := strings.Join([]string{
		"7f0000-7f0010 r-xp 00000000 08:01 1 /lib64/ld-linux-x86-64.so.2",
		"7f0020-7f0030 r-xp 00000000 08:01 2 /opt/env_a/lib/liborder_core.so",
		"7f0040-7f0050 r-xp 00000000 08:01 3 /opt/env_a/lib/libcommon_auth.so",
	}, "\n")
	_ = os.WriteFile(filepath.Join(pidDir, "maps"), []byte(mapsContent), 0o644)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, fused, err := csg.DiscoverAndFuse(ctx, csg.DiscovererConfig{
		Locate: csg.LocateOptions{ProcRoot: procRoot},
		LocalPIDs: []agentproto.DiscoveredProcess{
			{PID: 5150, ListenPort: 9001, ExeName: "sut-order"},
		},
	})
	if err != nil {
		t.Fatalf("DiscoverAndFuse failed: %v", err)
	}
	if len(fused) != 1 {
		t.Fatalf("expected 1 fused process, got %d", len(fused))
	}
	wantLibs := []string{"libcommon_auth.so", "liborder_core.so"}
	if len(fused[0].LoadedLibs) != len(wantLibs) || fused[0].LoadedLibs[0] != wantLibs[0] || fused[0].LoadedLibs[1] != wantLibs[1] {
		t.Fatalf("fused LoadedLibs = %v, want %v", fused[0].LoadedLibs, wantLibs)
	}
}

func TestLocateCSGEndpoints_ListenMetadataWinsOverEstablishedClient(t *testing.T) {
	// G-9 回归：同一 CSG ip:port（198.51.100.10:31806）同时存在客户端 ESTABLISHED 和 DophiServer LISTEN，
	// 必须保留 LISTEN 侧 PID/WorkDir/ExePath，不得被客户端 socket 覆盖。
	// 198.51.100.10 -> 0A6433C6, 31806 -> 7C3E
	procRoot := t.TempDir()
	netDir := filepath.Join(procRoot, "net")
	_ = os.MkdirAll(netDir, 0o755)
	fakeTCP := strings.Join([]string{
		"  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode",
		"   0: 0A6433C6:C351 0A6433C6:7C3E 01 00000000:00000000 00:00000000 00000000  1000        0 10001", // client ESTABLISHED -> 31806
		"   1: 0A6433C6:7C3E 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 10002", // DophiServer LISTEN :31806
	}, "\n") + "\n"
	_ = os.WriteFile(filepath.Join(netDir, "tcp"), []byte(fakeTCP), 0o644)

	mkProc := func(pid, inode, comm, exe, cwd string) {
		pDir := filepath.Join(procRoot, pid)
		_ = os.MkdirAll(filepath.Join(pDir, "fd"), 0o755)
		_ = os.WriteFile(filepath.Join(pDir, "comm"), []byte(comm+"\n"), 0o644)
		_ = os.WriteFile(filepath.Join(pDir, "cmdline"), []byte(exe), 0o644)
		_ = os.Symlink(exe, filepath.Join(pDir, "exe"))
		_ = os.Symlink(cwd, filepath.Join(pDir, "cwd"))
		_ = os.Symlink("socket:["+inode+"]", filepath.Join(pDir, "fd", "3"))
	}
	mkProc("20301", "10001", "BizProc", "/home/tenant-a/SW/bin/BizProc", "/home/tenant-a/SW")
	mkProc("20300", "10002", "DophiServer", "/home/tenant-a/SW/bin/DophiServer", "/home/tenant-a/SW")

	eps, err := csg.LocateCSGEndpoints(csg.LocateOptions{ProcRoot: procRoot})
	if err != nil {
		t.Fatalf("LocateCSGEndpoints failed: %v", err)
	}
	if len(eps) != 1 {
		t.Fatalf("expected 1 deduplicated endpoint, got %d: %+v", len(eps), eps)
	}
	if eps[0].Source != "PROC_LISTEN" || eps[0].PID != 20300 || eps[0].WorkDir != "/home/tenant-a/SW" {
		t.Fatalf("G-9 violated: expected PROC_LISTEN DophiServer PID=20300 WorkDir=/home/tenant-a/SW, got %+v", eps[0])
	}
	if root := csg.DeriveEndpointTenantRoot(eps[0]); root != "/home/tenant-a/SW" {
		t.Fatalf("DeriveEndpointTenantRoot = %q, want /home/tenant-a/SW", root)
	}

	// 即使显式 CLI 传入该端点，也必须补齐 LISTEN 元数据供租户归属推导
	epsCLI, err := csg.LocateCSGEndpoints(csg.LocateOptions{
		ProcRoot:    procRoot,
		CLICSGAddrs: []string{"198.51.100.10:31806"},
	})
	if err != nil || len(epsCLI) != 1 {
		t.Fatalf("LocateCSGEndpoints CLI failed: %v (%+v)", err, epsCLI)
	}
	if epsCLI[0].Source != "CLI_FLAG" || epsCLI[0].PID != 20300 || epsCLI[0].WorkDir != "/home/tenant-a/SW" {
		t.Fatalf("expected CLI_FLAG endpoint enriched with LISTEN metadata, got %+v", epsCLI[0])
	}
}

func TestDiscoverAndFuse_MultiTenantL1IsolationNoCrossStamp(t *testing.T) {
	// G-10 回归：无 --root-path 时，单机并存 root(:31800) 与 tenant-a(:31806)，
	// 指定查询 31806 不得将 /home/root/SW 下的 L1 进程打标为 31806！
	procRoot := t.TempDir()
	netDir := filepath.Join(procRoot, "net")
	_ = os.MkdirAll(netDir, 0o755)
	fakeTCP := strings.Join([]string{
		"  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode",
		"   0: 0A6433C6:7C38 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 20001", // :31800
		"   1: 0A6433C6:7C3E 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 20002", // :31806
	}, "\n") + "\n"
	_ = os.WriteFile(filepath.Join(netDir, "tcp"), []byte(fakeTCP), 0o644)

	mkDophi := func(pid, inode, home string) {
		pDir := filepath.Join(procRoot, pid)
		_ = os.MkdirAll(filepath.Join(pDir, "fd"), 0o755)
		_ = os.WriteFile(filepath.Join(pDir, "comm"), []byte("DophiServer\n"), 0o644)
		_ = os.WriteFile(filepath.Join(pDir, "cmdline"), []byte(home+"/SW/bin/DophiServer"), 0o644)
		_ = os.Symlink(home+"/SW/bin/DophiServer", filepath.Join(pDir, "exe"))
		_ = os.Symlink(home+"/SW", filepath.Join(pDir, "cwd"))
		_ = os.Symlink("socket:["+inode+"]", filepath.Join(pDir, "fd", "3"))
	}
	mkDophi("20100", "20001", "/home/root")
	mkDophi("20300", "20002", "/home/tenant-a")

	localProcs := []agentproto.DiscoveredProcess{
		{PID: 20101, ListenIP: "198.51.100.10", ListenPort: 10053, ExeName: "BizProc", ExePath: "/home/root/SW/bin/BizProc", WorkDir: "/home/root/SW"},
		{PID: 20301, ListenIP: "198.51.100.10", ListenPort: 17278, ExeName: "BizProc", ExePath: "/home/tenant-a/SW/bin/BizProc", WorkDir: "/home/tenant-a/SW"},
		{PID: 99999, ListenIP: "198.51.100.10", ListenPort: 22, ExeName: "sshd", ExePath: "/usr/sbin/sshd", WorkDir: "/"},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	// 1. 选定 31806 环境：仅保留 tenant-a 进程并标记为 31806
	_, fused31806, err := csg.DiscoverAndFuse(ctx, csg.DiscovererConfig{
		Locate:    csg.LocateOptions{ProcRoot: procRoot},
		CSGAddr:   "198.51.100.10:31806",
		LocalPIDs: localProcs,
	})
	if err != nil {
		t.Fatalf("DiscoverAndFuse 31806 failed: %v", err)
	}
	if len(fused31806) != 1 || fused31806[0].PID != 20301 || fused31806[0].CSGEndpoint != "198.51.100.10:31806" {
		t.Fatalf("G-10 violated for 31806: expected only PID 20301 with 31806, got %+v", fused31806)
	}

	// 2. 未显式指定 CSGAddr（全机枚举，默认选到 31800）：各租户 L1 进程仍必须各自按路径归属（绝不全部贴成 31800）
	_, fusedAll, err := csg.DiscoverAndFuse(ctx, csg.DiscovererConfig{
		Locate:    csg.LocateOptions{ProcRoot: procRoot},
		LocalPIDs: localProcs,
	})
	if err != nil {
		t.Fatalf("DiscoverAndFuse all failed: %v", err)
	}
	epByPID := make(map[uint32]string, len(fusedAll))
	for _, p := range fusedAll {
		epByPID[p.PID] = p.CSGEndpoint
	}
	if epByPID[20101] != "198.51.100.10:31800" {
		t.Fatalf("expected PID 20101 stamped 31800, got %q", epByPID[20101])
	}
	if epByPID[20301] != "198.51.100.10:31806" {
		t.Fatalf("G-10 violated: expected PID 20301 stamped 31806 (not 31800), got %q", epByPID[20301])
	}
	if epByPID[99999] != "" {
		t.Fatalf("expected unrelated system proc PID 99999 CSGEndpoint='', got %q", epByPID[99999])
	}
}

func TestLocateCSGEndpoints_TCP6(t *testing.T) {
	// 198.51.100.10 -> 0A6433C6, 31806 -> 7C3E, 31800 -> 7C38
	procRoot := t.TempDir()
	netDir := filepath.Join(procRoot, "net")
	_ = os.MkdirAll(netDir, 0o755)
	_ = os.WriteFile(filepath.Join(netDir, "tcp"), []byte("  sl  local_address rem_address st\n"), 0o644)
	fakeTCP6 := strings.Join([]string{
		"  sl  local_address                         remote_address                        st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode",
		"   0: 0000000000000000FFFF00000A6433C6:7C3E 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 30001",
		"   1: 00000000000000000000000000000000:7C38 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 30002",
	}, "\n") + "\n"
	_ = os.WriteFile(filepath.Join(netDir, "tcp6"), []byte(fakeTCP6), 0o644)

	mkDophi := func(pid, inode, home string) {
		pDir := filepath.Join(procRoot, pid)
		_ = os.MkdirAll(filepath.Join(pDir, "fd"), 0o755)
		_ = os.WriteFile(filepath.Join(pDir, "comm"), []byte("DophiServer\n"), 0o644)
		_ = os.WriteFile(filepath.Join(pDir, "cmdline"), []byte(home+"/SW/bin/DophiServer"), 0o644)
		_ = os.Symlink(home+"/SW/bin/DophiServer", filepath.Join(pDir, "exe"))
		_ = os.Symlink(home+"/SW", filepath.Join(pDir, "cwd"))
		_ = os.Symlink("socket:["+inode+"]", filepath.Join(pDir, "fd", "3"))
	}
	mkDophi("20300", "30001", "/home/tenant-a")
	mkDophi("20100", "30002", "/home/root")

	eps, err := csg.LocateCSGEndpoints(csg.LocateOptions{ProcRoot: procRoot})
	if err != nil {
		t.Fatalf("LocateCSGEndpoints tcp6 failed: %v", err)
	}
	if len(eps) != 2 {
		t.Fatalf("expected 2 tcp6 endpoints, got %d: %+v", len(eps), eps)
	}
	if eps[0].Addr() != "127.0.0.1:31800" || eps[0].PID != 20100 {
		t.Fatalf("expected 127.0.0.1:31800 PID=20100, got %+v", eps[0])
	}
	if eps[1].Addr() != "198.51.100.10:31806" || eps[1].PID != 20300 {
		t.Fatalf("expected 198.51.100.10:31806 PID=20300, got %+v", eps[1])
	}
}

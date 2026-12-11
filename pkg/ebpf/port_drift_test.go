package ebpf

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"code-contract/pkg/agentproto"
)

func TestProcScanner_TCP6_ListenAndEstablished(t *testing.T) {
	// 10.29.92.80 -> 0x0A, 0x1D, 0x5C, 0x50 -> 32-bit LE word: 505C1D0A
	// ::ffff:10.29.92.80 -> 0000000000000000FFFF0000505C1D0A
	// 17295 -> 0x438F, 17296 -> 0x4390, 49154 -> 0xC002, 8080 -> 0x1F90
	root := t.TempDir()
	_ = os.MkdirAll(filepath.Join(root, "net"), 0o755)

	tcp6Content := strings.Join([]string{
		"  sl  local_address                         remote_address                        st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode",
		"   0: 0000000000000000FFFF0000505C1D0A:438F 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 60001 1 0000000000000000 100 0 0 10 0",
		"   1: 00000000000000000000000000000000:4390 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 60002 1 0000000000000000 100 0 0 10 0",
		"   2: 0000000000000000FFFF0000505C1D0A:C002 0000000000000000FFFF0000505C1D0A:1F90 01 00000000:00000000 00:00000000 00000000  1000        0 60003 1 0000000000000000 100 0 0 10 0",
	}, "\n") + "\n"
	_ = os.WriteFile(filepath.Join(root, "net", "tcp6"), []byte(tcp6Content), 0o644)

	// 即使 /proc/net/tcp 存在且为空，也必须能够扫描到 tcp6 进程
	_ = os.WriteFile(filepath.Join(root, "net", "tcp"), []byte("  sl  local_address rem_address st\n"), 0o644)

	p201 := filepath.Join(root, "201")
	_ = os.MkdirAll(filepath.Join(p201, "fd"), 0o755)
	_ = os.WriteFile(filepath.Join(p201, "comm"), []byte("WAL\n"), 0o644)
	_ = os.WriteFile(filepath.Join(p201, "cmdline"), []byte("/opt/sw/bin/WAL\x00--port=17295\x00"), 0o644)
	_ = os.Symlink("/opt/sw/bin/WAL", filepath.Join(p201, "exe"))
	_ = os.Symlink("/opt/sw", filepath.Join(p201, "cwd"))
	_ = os.Symlink("socket:[60001]", filepath.Join(p201, "fd", "3"))
	_ = os.Symlink("socket:[60002]", filepath.Join(p201, "fd", "4"))
	_ = os.Symlink("socket:[60003]", filepath.Join(p201, "fd", "5"))

	scanner := NewProcScanner(root)

	procs, err := scanner.ScanListenProcesses()
	if err != nil {
		t.Fatalf("ScanListenProcesses failed: %v", err)
	}
	if len(procs) != 2 {
		t.Fatalf("expected 2 listen entries (17295 & 17296), got %d: %+v", len(procs), procs)
	}
	gotByPort := map[uint16]agentproto.DiscoveredProcess{}
	for _, p := range procs {
		gotByPort[p.ListenPort] = p
	}
	if gotByPort[17295].ListenIP != "10.29.92.80" || gotByPort[17295].PID != 201 {
		t.Fatalf("expected 17295 normalized IP 10.29.92.80, got %+v", gotByPort[17295])
	}
	if gotByPort[17296].ListenIP != "::" || gotByPort[17296].PID != 201 {
		t.Fatalf("expected 17296 wildcard IP ::, got %+v", gotByPort[17296])
	}

	if ip, ok, readable := scanner.PIDListensOn(201, "10.29.92.80", 17295); !readable || !ok || ip != "10.29.92.80" {
		t.Fatalf("PIDListensOn(17295) = (%q, %v, %v), want (10.29.92.80, true, true)", ip, ok, readable)
	}
	if ip, ok, readable := scanner.PIDListensOn(201, "10.29.92.80", 17296); !readable || !ok || ip != "::" {
		t.Fatalf("PIDListensOn(17296 wildcard ::) = (%q, %v, %v), want (::, true, true)", ip, ok, readable)
	}

	estSocks, err := scanner.ScanProcessEstablishedSockets(201)
	if err != nil {
		t.Fatalf("ScanProcessEstablishedSockets failed: %v", err)
	}
	if len(estSocks) != 1 || estSocks[0].LocalIP != "10.29.92.80" || estSocks[0].LocalPort != 49154 || estSocks[0].RemPort != 8080 {
		t.Fatalf("unexpected tcp6 established sockets: %+v", estSocks)
	}

	peerPID, err := scanner.FindPeerPIDForLocalPort(49154)
	if err != nil || peerPID != 201 {
		t.Fatalf("FindPeerPIDForLocalPort(49154) = (%d, %v), want (201, nil)", peerPID, err)
	}
}

func TestManager_ArmStandby_PortDriftAndWatcher(t *testing.T) {
	// 10.29.92.80 -> 505C1D0A
	// 17290 -> 0x438A, 17295 -> 0x438F, 17296 -> 0x4390, 31806 -> 0x7C3E
	root := t.TempDir()
	_ = os.MkdirAll(filepath.Join(root, "net"), 0o755)
	_ = os.WriteFile(filepath.Join(root, "net", "tcp"), []byte("  sl  local_address rem_address st\n"), 0o644)

	writeTCP6 := func(lines ...string) {
		hdr := "  sl  local_address                         remote_address                        st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode"
		content := strings.Join(append([]string{hdr}, lines...), "\n") + "\n"
		if err := os.WriteFile(filepath.Join(root, "net", "tcp6"), []byte(content), 0o644); err != nil {
			t.Fatalf("write tcp6 failed: %v", err)
		}
	}
	mkWALProc := func(pid string, inodes ...string) {
		pDir := filepath.Join(root, pid)
		_ = os.MkdirAll(filepath.Join(pDir, "fd"), 0o755)
		_ = os.WriteFile(filepath.Join(pDir, "comm"), []byte("WAL\n"), 0o644)
		_ = os.WriteFile(filepath.Join(pDir, "cmdline"), []byte("/home/tenant-a/SW/bin/WAL\x00--env=a\x00"), 0o644)
		_ = os.Symlink("/home/tenant-a/SW/bin/WAL", filepath.Join(pDir, "exe"))
		_ = os.Symlink("/home/tenant-a/SW", filepath.Join(pDir, "cwd"))
		for idx, inode := range inodes {
			_ = os.Symlink("socket:["+inode+"]", filepath.Join(pDir, "fd", string(rune('3'+idx))))
		}
	}

	// 初始：PID 100 监听 17295 和 31806（31806 属 CSG 端口段应被排除）
	writeTCP6(
		"   0: 0000000000000000FFFF0000505C1D0A:438F 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 70001",
		"   1: 0000000000000000FFFF0000505C1D0A:7C3E 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 70002",
	)
	mkWALProc("100", "70001", "70002")

	mgr := NewManager(ManagerConfig{
		ProcRoot:          root,
		CapabilityChecker: &mockCapabilityChecker{hasCaps: true, detail: "mock"},
	})
	mgr.mu.Lock()
	mgr.attached = true
	mgr.mu.Unlock()

	// 1. 单端口漂移 (配置 17290，实测 17295)
	diags, err := mgr.ArmStandby([]agentproto.ProcessMonitorSpec{
		{ProcessID: 101, ListenPort: 17290, CmdPattern: "WAL", RootPath: "/home/tenant-a/SW"},
		{ProcessID: 102, ListenPort: 18000, CmdPattern: "NON_EXISTENT", RootPath: "/home/tenant-a/SW"},
	})
	if err != nil || len(diags) != 2 {
		t.Fatalf("ArmStandby failed: diags=%+v err=%v", diags, err)
	}
	dDrift := diags[0]
	if dDrift.Status != "PORT_DRIFT" || dDrift.ObservedListenPort != 17295 || dDrift.ObservedListenIP != "10.29.92.80" {
		t.Fatalf("expected PORT_DRIFT(10.29.92.80:17295), got %+v", dDrift)
	}
	if !reflect.DeepEqual(dDrift.ObservedPorts, []uint16{17295}) || !reflect.DeepEqual(dDrift.ResolvedPIDs, []uint32{100}) {
		t.Fatalf("unexpected ObservedPorts/ResolvedPIDs: %+v", dDrift)
	}
	if !strings.Contains(dDrift.Message, "PORT_DRIFT") || !strings.Contains(dDrift.Message, "17295") {
		t.Fatalf("expected clear PORT_DRIFT message, got %q", dDrift.Message)
	}
	if diags[1].Status != "NOT_FOUND" {
		t.Fatalf("expected NOT_FOUND for missing process, got %+v", diags[1])
	}
	if pending := mgr.PendingDriftProcessIDs(); len(pending) != 0 {
		t.Fatalf("expected no pending drift immediately after ArmStandby, got %v", pending)
	}

	// 2. 多端口歧义（17295 + 17296）-> ObservedListenPort 必须为 0
	writeTCP6(
		"   0: 0000000000000000FFFF0000505C1D0A:438F 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 70001",
		"   1: 0000000000000000FFFF0000505C1D0A:4390 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 70003",
	)
	_ = os.Symlink("socket:[70003]", filepath.Join(root, "100", "fd", "6"))
	diagsAmbig, err := mgr.ArmStandby([]agentproto.ProcessMonitorSpec{
		{ProcessID: 101, ListenPort: 17290, CmdPattern: "WAL", RootPath: "/home/tenant-a/SW"},
	})
	if err != nil || len(diagsAmbig) != 1 {
		t.Fatalf("ArmStandby ambig failed: %v", err)
	}
	if diagsAmbig[0].Status != "PORT_DRIFT" || diagsAmbig[0].ObservedListenPort != 0 || !reflect.DeepEqual(diagsAmbig[0].ObservedPorts, []uint16{17295, 17296}) {
		t.Fatalf("expected ambiguous PORT_DRIFT with ObservedListenPort=0 and ports [17295 17296], got %+v", diagsAmbig[0])
	}

	// 3. 2s 巡检自感知与零风暴验证：
	// 先以期望端口 17290 正常 ArmStandby (MONITORING)
	writeTCP6("   0: 0000000000000000FFFF0000505C1D0A:438A 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 70001")
	diagsOK, err := mgr.ArmStandby([]agentproto.ProcessMonitorSpec{
		{ProcessID: 101, ListenPort: 17290, CmdPattern: "WAL", RootPath: "/home/tenant-a/SW"},
	})
	if err != nil || diagsOK[0].Status != "MONITORING" {
		t.Fatalf("expected initial MONITORING on 17290, got %+v err=%v", diagsOK, err)
	}

	// WAL 重启并漂移到 17295 (新 PID 200)
	_ = os.RemoveAll(filepath.Join(root, "100"))
	writeTCP6("   0: 0000000000000000FFFF0000505C1D0A:438F 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 70010")
	mkWALProc("200", "70010")

	mgr.checkProcessesRestart()
	if pending := mgr.PendingDriftProcessIDs(); !reflect.DeepEqual(pending, []uint64{101}) {
		t.Fatalf("expected PendingDriftProcessIDs=[101] after port drift, got %v", pending)
	}

	// 主控再次下发 ArmStandby(17290) 收到 PORT_DRIFT 后，PendingSync 必须复位为 false（防心跳风暴）
	diagsAfterArm, _ := mgr.ArmStandby([]agentproto.ProcessMonitorSpec{
		{ProcessID: 101, ListenPort: 17290, CmdPattern: "WAL", RootPath: "/home/tenant-a/SW"},
	})
	if diagsAfterArm[0].Status != "PORT_DRIFT" || diagsAfterArm[0].ObservedListenPort != 17295 {
		t.Fatalf("expected PORT_DRIFT(17295), got %+v", diagsAfterArm[0])
	}
	mgr.checkProcessesRestart()
	if pending := mgr.PendingDriftProcessIDs(); len(pending) != 0 {
		t.Fatalf("expected PendingDriftProcessIDs empty when drift signature unchanged (no storm), got %v", pending)
	}

	// 若 WAL 恢复监听 17290，巡检再次触发 PendingSync 以推动主控更新为 READY
	writeTCP6("   0: 0000000000000000FFFF0000505C1D0A:438A 00000000000000000000000000000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 70010")
	mgr.checkProcessesRestart()
	if pending := mgr.PendingDriftProcessIDs(); !reflect.DeepEqual(pending, []uint64{101}) {
		t.Fatalf("expected PendingDriftProcessIDs=[101] when process recovered on 17290, got %v", pending)
	}
}

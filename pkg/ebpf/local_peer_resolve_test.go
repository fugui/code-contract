package ebpf

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"code-contract/pkg/agentproto"
	"code-contract/pkg/crosrpc"
)

func ipv4ToProcHex(ipStr string, port uint16) string {
	ip := net.ParseIP(ipStr).To4()
	return fmt.Sprintf("%02X%02X%02X%02X:%04X", ip[3], ip[2], ip[1], ip[0], port)
}

func ipv4MappedV6ToProcHex(ipStr string, port uint16) string {
	ip := net.ParseIP(ipStr).To4()
	// /proc/net/tcp6: 4 x 32-bit little-endian words -> ::ffff:a.b.c.d
	return fmt.Sprintf("0000000000000000FFFF0000%02X%02X%02X%02X:%04X", ip[3], ip[2], ip[1], ip[0], port)
}

func writeFakeProcProc(t *testing.T, root string, pid uint32, exeTarget string, comm string, fds map[int]string) {
	t.Helper()
	pidDir := filepath.Join(root, fmt.Sprintf("%d", pid))
	fdDir := filepath.Join(pidDir, "fd")
	if err := os.MkdirAll(fdDir, 0755); err != nil {
		t.Fatalf("mkdir %s: %v", fdDir, err)
	}
	if exeTarget != "" {
		_ = os.Remove(filepath.Join(pidDir, "exe"))
		if err := os.Symlink(exeTarget, filepath.Join(pidDir, "exe")); err != nil {
			t.Fatalf("symlink exe: %v", err)
		}
	}
	if comm != "" {
		if err := os.WriteFile(filepath.Join(pidDir, "comm"), []byte(comm+"\n"), 0644); err != nil {
			t.Fatalf("write comm: %v", err)
		}
	}
	for fd, target := range fds {
		link := filepath.Join(fdDir, fmt.Sprintf("%d", fd))
		_ = os.Remove(link)
		if err := os.Symlink(target, link); err != nil {
			t.Fatalf("symlink fd %d: %v", fd, err)
		}
	}
}

func writeProcNetFile(t *testing.T, root, rel string, lines []string) {
	t.Helper()
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
		t.Fatalf("mkdir %s: %v", p, err)
	}
	content := "  sl  local_address                         remote_address                        st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n"
	for _, l := range lines {
		content += l + "\n"
	}
	if err := os.WriteFile(p, []byte(content), 0644); err != nil {
		t.Fatalf("write %s: %v", p, err)
	}
}

func buildMinimalCrosReq(sno uint64) []byte {
	reqPayload := []byte{0x08, 0x01, 0x10, 0x02}
	reqPkt := make([]byte, 24+160+len(reqPayload))
	copy(reqPkt[0:7], []byte(crosrpc.MagicPrefix))
	reqPkt[7] = crosrpc.TransportTCP
	binary.BigEndian.PutUint64(reqPkt[8:16], sno)
	bodyLen := uint32(160 + len(reqPayload))
	binary.BigEndian.PutUint32(reqPkt[16:20], bodyLen)
	binary.BigEndian.PutUint16(reqPkt[20:22], 160)
	reqPkt[22] = crosrpc.MsgTypeReq
	reqPkt[23] = 1
	copy(reqPkt[24+8:24+72], []byte("WALService-0"))
	copy(reqPkt[24+72:24+136], []byte("OpTest"))
	reqPkt[24+136] = crosrpc.ReqTypeSync
	copy(reqPkt[24+160:], reqPayload)
	return reqPkt
}

func TestProcScanner_ScanSocketByFDAndFindPeerProcessForTuple(t *testing.T) {
	root := t.TempDir()
	// 服务端 PID 100 (fd=12 -> inode 1001, tcp; fd=13 -> inode 1002, tcp6 mapped)
	writeFakeProcProc(t, root, 100, "/opt/wal/WAL", "WAL", map[int]string{
		12: "socket:[1001]",
		13: "socket:[1002]",
	})
	// 客户端 PID 200 (持有 inode 2001, 与 1001 互为对端)
	writeFakeProcProc(t, root, 200, "/opt/client/order_client", "order_cli", map[int]string{
		7: "socket:[2001]",
	})
	// 客户端 PID 300 (持有 inode 2002, 通过 tcp6 mapped 互为对端)
	writeFakeProcProc(t, root, 300, "/opt/client/gw_proxy (deleted)", "gw_proxy", map[int]string{
		9: "socket:[2002]",
	})

	writeProcNetFile(t, root, "net/tcp", []string{
		fmt.Sprintf("   0: %s %s 01 00000000:00000000 00:00000000 00000000 1000 0 1001",
			ipv4ToProcHex("10.29.92.80", 9001), ipv4ToProcHex("10.29.92.80", 45184)),
		fmt.Sprintf("   1: %s %s 01 00000000:00000000 00:00000000 00000000 1000 0 2001",
			ipv4ToProcHex("10.29.92.80", 45184), ipv4ToProcHex("10.29.92.80", 9001)),
	})
	writeProcNetFile(t, root, "net/tcp6", []string{
		fmt.Sprintf("   0: %s %s 01 00000000:00000000 00:00000000 00000000 1000 0 1002",
			ipv4MappedV6ToProcHex("10.29.92.80", 9001), ipv4MappedV6ToProcHex("10.29.92.80", 45185)),
		fmt.Sprintf("   1: %s %s 01 00000000:00000000 00:00000000 00000000 1000 0 2002",
			ipv4MappedV6ToProcHex("10.29.92.80", 45185), ipv4MappedV6ToProcHex("10.29.92.80", 9001)),
	})

	scanner := NewProcScanner(root)
	scanner.SetLocalIPsFunc(func() map[string]bool {
		return map[string]bool{"10.29.92.80": true}
	})

	if !scanner.IsLocalHostIP("127.0.0.1") || !scanner.IsLocalHostIP("10.29.92.80") || scanner.IsLocalHostIP("10.29.92.99") {
		t.Fatalf("IsLocalHostIP judgment mismatch")
	}

	// IPv4 tcp
	sock1, ok := scanner.ScanProcessSocketByFD(100, 12)
	if !ok || sock1.Inode != "1001" || sock1.LocalIP != "10.29.92.80" || sock1.LocalPort != 9001 || sock1.RemIP != "10.29.92.80" || sock1.RemPort != 45184 {
		t.Fatalf("unexpected tcp socket: ok=%v sock=%+v", ok, sock1)
	}
	// IPv4-mapped IPv6 tcp6
	sock2, ok := scanner.ScanProcessSocketByFD(100, 13)
	if !ok || sock2.Inode != "1002" || sock2.LocalIP != "10.29.92.80" || sock2.RemPort != 45185 {
		t.Fatalf("unexpected tcp6 socket: ok=%v sock=%+v", ok, sock2)
	}
	// 不存在的 FD
	if _, ok := scanner.ScanProcessSocketByFD(100, 99); ok {
		t.Fatalf("expected missing FD to return false")
	}

	// 精确四元组反查
	pid, name, err := scanner.FindPeerProcessForTuple("10.29.92.80", 9001, "10.29.92.80", 45184, 100)
	if err != nil || pid != 200 || name != "order_client" {
		t.Fatalf("FindPeerProcessForTuple tcp = (%d, %q, %v), want (200, order_client, nil)", pid, name, err)
	}
	pid6, name6, err := scanner.FindPeerProcessForTuple("10.29.92.80", 9001, "10.29.92.80", 45185, 100)
	if err != nil || pid6 != 300 || name6 != "gw_proxy" {
		t.Fatalf("FindPeerProcessForTuple tcp6 = (%d, %q, %v), want (300, gw_proxy, nil)", pid6, name6, err)
	}
	// 错误四元组不误匹配
	pidMiss, nameMiss, err := scanner.FindPeerProcessForTuple("10.29.92.80", 9001, "10.29.92.80", 59999, 100)
	if err != nil || pidMiss != 0 || nameMiss != "" {
		t.Fatalf("expected miss for wrong tuple, got (%d, %q, %v)", pidMiss, nameMiss, err)
	}
}

func TestEgressProxy_LookupUpstreamOrigin(t *testing.T) {
	// 启动真实回环上游服务，捕捉代理拨号过来的源地址
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen upstream: %v", err)
	}
	defer ln.Close()
	upstreamAddr := ln.Addr().(*net.TCPAddr)

	acceptedAddrCh := make(chan *net.TCPAddr, 1)
	releaseUpstreamCh := make(chan struct{})
	go func() {
		conn, aErr := ln.Accept()
		if aErr != nil {
			return
		}
		defer conn.Close()
		acceptedAddrCh <- conn.RemoteAddr().(*net.TCPAddr)
		<-releaseUpstreamCh
	}()

	proxy, err := NewEgressProxy(func(clientPort uint16) (uint64, uint32, net.IP, uint16, bool) {
		return 77, 4242, net.IPv4(127, 0, 0, 1), uint16(upstreamAddr.Port), true
	}, nil)
	if err != nil {
		t.Fatalf("NewEgressProxy: %v", err)
	}
	defer proxy.Close()

	cliConn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", proxy.ProxyPort()), 2*time.Second)
	if err != nil {
		t.Fatalf("dial proxy: %v", err)
	}

	var proxyLocalAddr *net.TCPAddr
	select {
	case proxyLocalAddr = <-acceptedAddrCh:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for proxy upstream dial")
	}

	procID, origPID, ok := proxy.LookupUpstreamOrigin(
		proxyLocalAddr.IP.String(), uint16(proxyLocalAddr.Port),
		upstreamAddr.IP.String(), uint16(upstreamAddr.Port),
	)
	if !ok || procID != 77 || origPID != 4242 {
		t.Fatalf("LookupUpstreamOrigin = (%d, %d, %v), want (77, 4242, true)", procID, origPID, ok)
	}

	// 关闭连接后自动清理
	_ = cliConn.Close()
	close(releaseUpstreamCh)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, _, stillOK := proxy.LookupUpstreamOrigin(
			proxyLocalAddr.IP.String(), uint16(proxyLocalAddr.Port),
			upstreamAddr.IP.String(), uint16(upstreamAddr.Port),
		); !stillOK {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("expected LookupUpstreamOrigin entry to be cleaned after close")
}

func TestManager_ProcessIngressChunk_LocalPeerAndFDReuse(t *testing.T) {
	root := t.TempDir()
	// 服务端 PID 100, fd=15
	writeFakeProcProc(t, root, 100, "/opt/wal/WAL", "WAL", map[int]string{
		15: "socket:[5001]",
	})
	// 客户端 A PID 200
	writeFakeProcProc(t, root, 200, "/opt/biz/caller_alpha", "caller_alpha", map[int]string{
		8: "socket:[6001]",
	})
	// 客户端 B PID 201 (FD 复用后)
	writeFakeProcProc(t, root, 201, "/opt/biz/caller_beta", "caller_beta", map[int]string{
		8: "socket:[6002]",
	})
	// Agent 自身 PID 999
	writeFakeProcProc(t, root, 999, "/opt/agent/contract-agent", "contract-agent", map[int]string{
		9: "socket:[6003]",
	})

	writeProcNetFile(t, root, "net/tcp", []string{
		fmt.Sprintf("   0: %s %s 01 00000000:00000000 00:00000000 00000000 1000 0 5001",
			ipv4ToProcHex("10.29.92.80", 9001), ipv4ToProcHex("10.29.92.80", 45184)),
		fmt.Sprintf("   1: %s %s 01 00000000:00000000 00:00000000 00000000 1000 0 6001",
			ipv4ToProcHex("10.29.92.80", 45184), ipv4ToProcHex("10.29.92.80", 9001)),
	})

	var mu sync.Mutex
	var emitted [][]byte
	mgr := NewManager(ManagerConfig{
		AgentPID: 999,
		ProcRoot: root,
		FrameSink: func(env []byte) {
			cp := make([]byte, len(env))
			copy(cp, env)
			mu.Lock()
			emitted = append(emitted, cp)
			mu.Unlock()
		},
	})
	mgr.scanner.SetLocalIPsFunc(func() map[string]bool {
		return map[string]bool{"10.29.92.80": true}
	})

	// 1. 新建连接首包 (SrcPort == 0, ConnSeq == fd 15): 补齐真实四元组，并先发 EventConnPeerInfo 再发 EventCaptureFrame
	req1 := buildMinimalCrosReq(1)
	mgr.processIngressChunk(IngressChunk{
		SessionID: 1001,
		ProcessID: 10,
		PID:       100,
		Direction: 1,
		SrcIP:     net.IPv4(127, 0, 0, 1),
		DstIP:     net.IPv4(127, 0, 0, 1),
		SrcPort:   0,
		DstPort:   9001,
		ConnSeq:   15,
		StreamOff: 0,
		Data:      req1,
	})

	if len(emitted) != 2 {
		t.Fatalf("expected 2 envelopes (peer_info + frame), got %d", len(emitted))
	}
	hPeer, pPeer, err := agentproto.UnmarshalEnvelope(emitted[0])
	if err != nil || hPeer.EventType != agentproto.EventConnPeerInfo {
		t.Fatalf("expected first envelope to be EventConnPeerInfo, got hdr=%+v err=%v", hPeer, err)
	}
	if hPeer.SrcIP().String() != "10.29.92.80" || hPeer.SrcPort != 45184 || hPeer.DstIP().String() != "10.29.92.80" || hPeer.DstPort != 9001 || hPeer.ConnSeq != 15 {
		t.Fatalf("peer info tuple mismatch: %+v", hPeer)
	}
	var peerPayload agentproto.ConnPeerInfoPayload
	if err := json.Unmarshal(pPeer, &peerPayload); err != nil {
		t.Fatalf("unmarshal peer payload: %v", err)
	}
	if peerPayload.PeerPID != 200 || peerPayload.PeerProcName != "caller_alpha" || peerPayload.ViaProxy {
		t.Fatalf("unexpected peer payload: %+v", peerPayload)
	}

	hFrame1, _, err := agentproto.UnmarshalEnvelope(emitted[1])
	if err != nil || hFrame1.EventType != agentproto.EventCaptureFrame {
		t.Fatalf("expected second envelope EventCaptureFrame, got %+v err=%v", hFrame1, err)
	}
	if hFrame1.SrcIP().String() != "10.29.92.80" || hFrame1.SrcPort != 45184 || hFrame1.DstPort != 9001 {
		t.Fatalf("rewritten frame tuple mismatch: %+v", hFrame1)
	}

	// 2. 同连接 RSP (Direction == 2): 复用缓存四元组，不重复发送 EventConnPeerInfo
	mgr.processIngressChunk(IngressChunk{
		SessionID: 1001,
		ProcessID: 10,
		PID:       100,
		Direction: 2,
		SrcIP:     net.IPv4(127, 0, 0, 1),
		DstIP:     net.IPv4(127, 0, 0, 1),
		SrcPort:   0,
		DstPort:   9001,
		ConnSeq:   15,
		StreamOff: 0,
		Data:      buildMinimalCrosReq(2),
	})
	if len(emitted) != 3 {
		t.Fatalf("expected 3 envelopes after RSP reuse, got %d", len(emitted))
	}
	hFrame2, _, _ := agentproto.UnmarshalEnvelope(emitted[2])
	if hFrame2.EventType != agentproto.EventCaptureFrame || hFrame2.SrcIP().String() != "10.29.92.80" || hFrame2.SrcPort != 45184 {
		t.Fatalf("expected RSP to reuse cached tuple, got %+v", hFrame2)
	}

	// 3. FD 15 被新连接复用 (新 inode 5002 + Direction == 1 && StreamOff == 0): 刷新四元组并发新的 EventConnPeerInfo
	writeFakeProcProc(t, root, 100, "/opt/wal/WAL", "WAL", map[int]string{
		15: "socket:[5002]",
	})
	writeProcNetFile(t, root, "net/tcp", []string{
		fmt.Sprintf("   0: %s %s 01 00000000:00000000 00:00000000 00000000 1000 0 5002",
			ipv4ToProcHex("10.29.92.80", 9001), ipv4ToProcHex("10.29.92.80", 45186)),
		fmt.Sprintf("   1: %s %s 01 00000000:00000000 00:00000000 00000000 1000 0 6002",
			ipv4ToProcHex("10.29.92.80", 45186), ipv4ToProcHex("10.29.92.80", 9001)),
	})
	mgr.processIngressChunk(IngressChunk{
		SessionID: 1001,
		ProcessID: 10,
		PID:       100,
		Direction: 1,
		SrcIP:     net.IPv4(127, 0, 0, 1),
		DstIP:     net.IPv4(127, 0, 0, 1),
		SrcPort:   0,
		DstPort:   9001,
		ConnSeq:   15,
		StreamOff: 0,
		Data:      buildMinimalCrosReq(3),
	})
	if len(emitted) != 5 {
		t.Fatalf("expected 5 envelopes after FD reuse, got %d", len(emitted))
	}
	hPeer2, pPeer2, _ := agentproto.UnmarshalEnvelope(emitted[3])
	var payload2 agentproto.ConnPeerInfoPayload
	_ = json.Unmarshal(pPeer2, &payload2)
	if hPeer2.EventType != agentproto.EventConnPeerInfo || hPeer2.SrcPort != 45186 || payload2.PeerPID != 201 || payload2.PeerProcName != "caller_beta" {
		t.Fatalf("unexpected FD-reuse peer info: hdr=%+v payload=%+v", hPeer2, payload2)
	}

	// 4. 非本机远端 IP: 不发 EventConnPeerInfo
	before := len(emitted)
	mgr.resolveAndEmitLocalPeerInfo(1001, 10, 100, net.ParseIP("192.168.1.50"), 40000, net.ParseIP("10.29.92.80"), 9001, 20)
	if len(emitted) != before {
		t.Fatalf("expected no EventConnPeerInfo for remote IP")
	}

	// 5. 对端为 Agent 自身 PID 且无 EgressProxy 转发记录: 不误报 Agent 进程名
	writeFakeProcProc(t, root, 100, "/opt/wal/WAL", "WAL", map[int]string{
		16: "socket:[5003]",
	})
	writeProcNetFile(t, root, "net/tcp", []string{
		fmt.Sprintf("   0: %s %s 01 00000000:00000000 00:00000000 00000000 1000 0 5003",
			ipv4ToProcHex("10.29.92.80", 9001), ipv4ToProcHex("10.29.92.80", 45187)),
		fmt.Sprintf("   1: %s %s 01 00000000:00000000 00:00000000 00000000 1000 0 6003",
			ipv4ToProcHex("10.29.92.80", 45187), ipv4ToProcHex("10.29.92.80", 9001)),
	})
	mgr.resolveAndEmitLocalPeerInfo(1001, 10, 100, net.ParseIP("10.29.92.80"), 45187, net.ParseIP("10.29.92.80"), 9001, 16)
	if len(emitted) != before {
		t.Fatalf("expected no EventConnPeerInfo when peer is self Agent without proxy origin")
	}

	// 6. 命中 EgressProxy 穿透记录: 还原真实业务进程 PID 与进程名
	proxy, err := NewEgressProxy(nil, nil)
	if err != nil {
		t.Fatalf("NewEgressProxy: %v", err)
	}
	defer proxy.Close()
	proxy.upstreamPeers.Store(formatEgressPeerKey("10.29.92.80", 45187, "10.29.92.80", 9001), egressPeerOrigin{
		processID: 20,
		pid:       200,
	})
	mgr.egressProxy = proxy
	mgr.resolveAndEmitLocalPeerInfo(1001, 10, 100, net.ParseIP("10.29.92.80"), 45187, net.ParseIP("10.29.92.80"), 9001, 16)
	if len(emitted) != before+1 {
		t.Fatalf("expected EventConnPeerInfo via proxy origin, got %d new envelopes", len(emitted)-before)
	}
	hProxy, pProxy, _ := agentproto.UnmarshalEnvelope(emitted[len(emitted)-1])
	var proxyPayload agentproto.ConnPeerInfoPayload
	_ = json.Unmarshal(pProxy, &proxyPayload)
	if hProxy.EventType != agentproto.EventConnPeerInfo || !proxyPayload.ViaProxy || proxyPayload.PeerPID != 200 || proxyPayload.PeerProcName != "caller_alpha" {
		t.Fatalf("unexpected proxy-resolved peer info: hdr=%+v payload=%+v", hProxy, proxyPayload)
	}
	_ = binary.BigEndian
}

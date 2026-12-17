package ebpf

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"code-contract/pkg/agentproto"
	"code-contract/pkg/crosrpc"
	"code-contract/pkg/replay"

	ciliumebpf "github.com/cilium/ebpf"
)

// mockProcTree 在临时目录下构建伪造的 procfs 结构
func mockProcTree(t *testing.T, entries map[string]string) string {
	dir := t.TempDir()
	for relPath, content := range entries {
		absPath := filepath.Join(dir, relPath)
		if err := os.MkdirAll(filepath.Dir(absPath), 0755); err != nil {
			t.Fatalf("mkdir failed: %v", err)
		}
		if err := os.WriteFile(absPath, []byte(content), 0644); err != nil {
			t.Fatalf("writeFile failed: %v", err)
		}
	}
	return dir
}

// TestProcScannerPIDResolveAndEstablishedConns 测试 /proc 扫描与存量连接诊断
func TestProcScannerPIDResolveAndEstablishedConns(t *testing.T) {
	tempDir := t.TempDir()

	// 1. 创建 /proc/net/tcp 文件
	// 格式: sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
	// port 9001 (0x2329), port 9002 (0x232A), 存量连接到 127.0.0.1:8080 (0x1F90)
	netTcpContent := `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 0100007F:2329 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 50001 1 0000000000000000 100 0 0 10 0
   1: 0100007F:232A 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 50002 1 0000000000000000 100 0 0 10 0
`
	if err := os.MkdirAll(filepath.Join(tempDir, "net"), 0755); err != nil {
		t.Fatalf("mkdir net failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tempDir, "net", "tcp"), []byte(netTcpContent), 0644); err != nil {
		t.Fatalf("write /net/tcp failed: %v", err)
	}

	// 2. 模拟 PID 101 (监听 9001, 有一条到 127.0.0.1:8080 的 ESTABLISHED 连接)
	pid101Dir := filepath.Join(tempDir, "101")
	_ = os.MkdirAll(filepath.Join(pid101Dir, "fd"), 0755)
	_ = os.MkdirAll(filepath.Join(pid101Dir, "net"), 0755)
	_ = os.WriteFile(filepath.Join(pid101Dir, "cmdline"), []byte("payment-service\x00--port=9001\x00"), 0644)
	_ = os.WriteFile(filepath.Join(pid101Dir, "comm"), []byte("payment-svc\n"), 0644)
	_ = os.Symlink("socket:[50001]", filepath.Join(pid101Dir, "fd", "3"))
	_ = os.Symlink("socket:[50003]", filepath.Join(pid101Dir, "fd", "4"))

	// PID 101 的存量已建立长连接
	pid101TcpContent := `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 0100007F:C001 0100007F:1F90 01 00000000:00000000 00:00000000 00000000  1000        0 50003 1 0000000000000000 100 0 0 10 0
`
	_ = os.WriteFile(filepath.Join(pid101Dir, "net", "tcp"), []byte(pid101TcpContent), 0644)

	// 3. 模拟 PID 102 (监听 9002, 无长连接)
	pid102Dir := filepath.Join(tempDir, "102")
	_ = os.MkdirAll(filepath.Join(pid102Dir, "fd"), 0755)
	_ = os.MkdirAll(filepath.Join(pid102Dir, "net"), 0755)
	_ = os.WriteFile(filepath.Join(pid102Dir, "cmdline"), []byte("order-service\x00--port=9002\x00"), 0644)
	_ = os.WriteFile(filepath.Join(pid102Dir, "comm"), []byte("order-svc\n"), 0644)
	_ = os.Symlink("socket:[50002]", filepath.Join(pid102Dir, "fd", "4"))
	_ = os.WriteFile(filepath.Join(pid102Dir, "net", "tcp"), []byte("  sl  local_address rem_address st ...\n"), 0644)

	scanner := NewProcScanner(tempDir)

	// 1. 扫描候选监听进程
	procs, err := scanner.ScanListenProcesses()
	if err != nil {
		t.Fatalf("ScanListenProcesses failed: %v", err)
	}
	if len(procs) != 2 {
		t.Fatalf("expected 2 discovered processes, got %d", len(procs))
	}

	// 2. 诊断已建立连接
	downstreams := []agentproto.DownstreamEndpoint{
		{IP: "127.0.0.1", Port: 8080},
	}
	estConns, needRec, err := scanner.DiagnoseEstablishedConns(101, downstreams)
	if err != nil {
		t.Fatalf("DiagnoseEstablishedConns failed: %v", err)
	}
	if estConns != 1 || !needRec {
		t.Errorf("PID 101 expected 1 established conn with needReconnect=true, got %d, %v", estConns, needRec)
	}

	// 3. 诊断不存在的端口
	pidNotFound, _ := scanner.FindPIDByPortAndCmd(9999, "")
	if pidNotFound != 0 {
		t.Errorf("expected 0 for non-existent port, got %d", pidNotFound)
	}

	// 4. 同机反查对端临时端口所属进程
	// 模拟建立临时端口 0xC001 (49153) 所属进程
	peerPID, err := scanner.FindPeerPIDForLocalPort(49153)
	// 在模拟目录中对端不是监听端口，但验证反查接口运行无异常
	_ = peerPID

	// 5. 纯 dophi_mesh / 纯客户端进程 (listenPort=0) 支持通过 /proc/<pid>/comm 反查 PID
	pidByComm, err := scanner.FindPIDByPortAndCmd(0, "payment-svc")
	if err != nil || pidByComm != 101 {
		t.Errorf("FindPIDByPortAndCmd(0, 'payment-svc') = (%d, %v), want (101, nil)", pidByComm, err)
	}
}

// mockCapabilityChecker 模拟特权探测
type mockCapabilityChecker struct {
	hasCaps bool
	missing []string
	detail  string
}

func (m *mockCapabilityChecker) CheckCapabilities() (bool, []string, string) {
	return m.hasCaps, m.missing, m.detail
}

// TestEbpfCapabilityCheckWithoutPrivilege 测试无特权环境拦截返回 503 与诊断
func TestEbpfCapabilityCheckWithoutPrivilege(t *testing.T) {
	mockChecker := &mockCapabilityChecker{
		hasCaps: false,
		missing: []string{"CAP_BPF", "CAP_NET_ADMIN"},
		detail:  "unprivileged process",
	}

	mgr := NewManager(ManagerConfig{
		CapabilityChecker: mockChecker,
	})

	hasCaps, missing, detail := mgr.CheckPrivileges()
	_ = detail
	if hasCaps {
		t.Fatalf("expected hasCaps=false, got true")
	}
	if len(missing) != 2 || missing[0] != "CAP_BPF" {
		t.Errorf("expected missing CAP_BPF, got %v", missing)
	}

	specs := []agentproto.ProcessMonitorSpec{
		{ProcessID: 1, ListenPort: 8080},
	}
	diags, err := mgr.SyncMonitors(1001, specs)
	if err == nil {
		t.Fatalf("expected error on SyncMonitors without privilege, got nil")
	}
	if len(diags) != 1 || diags[0].Status != "CAP_DENIED" {
		t.Errorf("expected diag status CAP_DENIED, got %+v", diags)
	}
}

// TestGapAwareIngressReaderAndBudgetPool 测试 RingBuf 丢包感知与全局 LRU 内存预算池
func TestGapAwareIngressReaderAndBudgetPool(t *testing.T) {
	// 1. 测试 Gap 感知
	pool := NewGlobalFramerBudgetPool(64 * 1024 * 1024)
	reader := NewGapAwareIngressReader(pool, 4*1024*1024)

	// 构造有效 CROS RPC 请求帧
	framePayload := []byte("hello_cros_rpc_world")
	headLen := uint16(160)
	bodyLen := uint32(headLen) + uint32(len(framePayload))
	totalLen := 24 + bodyLen

	pkt := make([]byte, totalLen)
	copy(pkt[0:7], []byte("CSE.TCP"))
	pkt[7] = 1
	pkt[20] = byte(headLen >> 8)
	pkt[21] = byte(headLen)
	pkt[16] = byte(bodyLen >> 24)
	pkt[17] = byte(bodyLen >> 16)
	pkt[18] = byte(bodyLen >> 8)
	pkt[19] = byte(bodyLen)
	pkt[22] = crosrpc.MsgTypeReq
	pkt[23] = 1

	// ReqHead: service name and operation
	copy(pkt[24+8:24+72], []byte("com.demo.TestService"))
	copy(pkt[24+72:24+136], []byte("Hello"))
	pkt[24+136] = crosrpc.ReqTypeSync
	copy(pkt[24+headLen:], framePayload)

	// 模拟第一个正常 chunk
	chunk1 := IngressChunk{
		SessionID: 1,
		ProcessID: 10,
		PID:       1001,
		Direction: agentproto.DirectionIngress,
		StreamOff: 0,
		Data:      pkt[:30], // 截断的前半部分
	}
	res1, err := reader.FeedChunk(chunk1)
	if err != nil {
		t.Fatalf("feed chunk1 failed: %v", err)
	}
	if res1.HasGap {
		t.Errorf("expected no gap on initial chunk")
	}
	if len(res1.Frames) != 0 {
		t.Errorf("expected 0 frames on partial chunk, got %d", len(res1.Frames))
	}

	// 模拟 RingBuf 丢包导致 StreamOff 跳跃 (期待 30, 实际传来 100)
	chunk2 := IngressChunk{
		SessionID: 1,
		ProcessID: 10,
		PID:       1001,
		Direction: agentproto.DirectionIngress,
		StreamOff: 100, // 发生了 70 字节断流!
		Data:      pkt, // 紧随一条完整的新报文
	}
	res2, err := reader.FeedChunk(chunk2)
	if err != nil {
		t.Fatalf("feed chunk2 failed: %v", err)
	}
	if !res2.HasGap {
		t.Errorf("expected HasGap=true on stream break")
	}
	if len(res2.Frames) != 1 {
		t.Fatalf("expected 1 completed frame after resync, got %d", len(res2.Frames))
	}

	// 检查信封的 FlagHasGap 标记
	envHeader, _, err := agentproto.UnmarshalEnvelope(res2.Frames[0])
	if err != nil {
		t.Fatalf("unmarshal envelope failed: %v", err)
	}
	if !envHeader.HasGap() {
		t.Errorf("expected FlagHasGap set on envelope after stream break")
	}

	// 2. 测试 64MB 全局分帧预算池与 LRU 淘汰
	budgetMax := 1024 * 1024 // 测试用 1MB 预算
	budgetPool := NewGlobalFramerBudgetPool(budgetMax)

	// 模拟插入 200 个连接，每个消耗 8KB 初始内存
	for i := 0; i < 200; i++ {
		key := ConnStreamKey{
			PID:       uint32(1000 + i),
			ConnSeq:   uint32(i),
			Direction: agentproto.DirectionIngress,
		}
		budgetPool.GetOrCreate(key, 4096)
	}

	// 验证总内存严格处于预算内
	if budgetPool.UsedBytes() > budgetMax {
		t.Errorf("used bytes %d exceeded max budget %d", budgetPool.UsedBytes(), budgetMax)
	}
	if budgetPool.EvictCount() == 0 {
		t.Errorf("expected evictions to have occurred")
	}
}

// TestEgressProxy_ThreeModes_NonDisruptiveStopAndReplayZeroLeakage 测试 EgressProxy 三态转换、停录不断连与回放零外泄 (ADR-09, AC-M10-02)
func TestEgressProxy_ThreeModes_NonDisruptiveStopAndReplayZeroLeakage(t *testing.T) {
	// 1. 启动真实后端下游模拟服务
	realBackendLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen real backend failed: %v", err)
	}
	defer realBackendLn.Close()
	realBackendPort := uint16(realBackendLn.Addr().(*net.TCPAddr).Port)

	var backendReceivedBytes int64
	backendDone := make(chan struct{})

	go func() {
		for {
			conn, err := realBackendLn.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				buf := make([]byte, 4096)
				for {
					n, err := c.Read(buf)
					if n > 0 {
						atomic.AddInt64(&backendReceivedBytes, int64(n))
						// Echo 原样回包
						_, _ = c.Write(buf[:n])
					}
					if err != nil {
						return
					}
				}
			}(conn)
		}
	}()
	defer close(backendDone)

	// 2. 构造 EgressProxy 实例
	var capturedEnvelopes [][]byte
	var capMu sync.Mutex

	proxy, err := NewEgressProxy(
		func(clientPort uint16) (uint64, uint32, net.IP, uint16, bool) {
			return 100, 1234, net.IPv4(127, 0, 0, 1), realBackendPort, true
		},
		func(envBytes []byte) {
			capMu.Lock()
			capturedEnvelopes = append(capturedEnvelopes, envBytes)
			capMu.Unlock()
		},
	)
	if err != nil {
		t.Fatalf("NewEgressProxy failed: %v", err)
	}
	defer proxy.Close()

	// 验证初始为 PASSTHROUGH 模式
	if proxy.Mode() != ModePassthrough {
		t.Fatalf("expected initial mode PASSTHROUGH, got %v", proxy.Mode())
	}

	// 3. 阶段一：PASSTHROUGH 待命模式下建立长连接并发送数据
	proxyAddr := fmt.Sprintf("127.0.0.1:%d", proxy.ProxyPort())
	clientConn, err := net.Dial("tcp", proxyAddr)
	if err != nil {
		t.Fatalf("dial proxy failed: %v", err)
	}
	defer clientConn.Close()

	pingMsg := []byte("PASSTHROUGH_PING_MSG")
	if _, err := clientConn.Write(pingMsg); err != nil {
		t.Fatalf("write in passthrough failed: %v", err)
	}
	replyBuf := make([]byte, len(pingMsg))
	if _, err := io.ReadFull(clientConn, replyBuf); err != nil {
		t.Fatalf("read echo in passthrough failed: %v", err)
	}
	if !bytes.Equal(replyBuf, pingMsg) {
		t.Fatalf("expected echo %s, got %s", pingMsg, replyBuf)
	}

	capMu.Lock()
	if len(capturedEnvelopes) != 0 {
		t.Fatalf("passthrough mode must not capture envelopes, got %d", len(capturedEnvelopes))
	}
	capMu.Unlock()

	// 4. 阶段二：切换为 CAPTURING 录制模式 (在同一条长连接上复用)
	proxy.SetMode(ModeCapturing)

	// 构造标准 CROS RPC 请求帧
	framePayload := []byte("test_cros_capture_payload")
	headLen := uint16(160)
	bodyLen := uint32(headLen) + uint32(len(framePayload))
	totalLen := 24 + bodyLen

	pkt := make([]byte, totalLen)
	copy(pkt[0:7], []byte("CSE.TCP"))
	pkt[7] = 1
	pkt[20] = byte(headLen >> 8)
	pkt[21] = byte(headLen)
	pkt[16] = byte(bodyLen >> 24)
	pkt[17] = byte(bodyLen >> 16)
	pkt[18] = byte(bodyLen >> 8)
	pkt[19] = byte(bodyLen)
	pkt[22] = crosrpc.MsgTypeReq
	pkt[23] = 1
	copy(pkt[24+8:24+72], []byte("com.test.OrderService"))
	copy(pkt[24+72:24+136], []byte("CreateOrder"))
	pkt[24+136] = crosrpc.ReqTypeSync
	copy(pkt[24+headLen:], framePayload)

	if _, err := clientConn.Write(pkt); err != nil {
		t.Fatalf("write in capturing failed: %v", err)
	}
	rspBuf := make([]byte, totalLen)
	if _, err := io.ReadFull(clientConn, rspBuf); err != nil {
		t.Fatalf("read echo in capturing failed: %v", err)
	}

	// 等待帧捕获并排空
	time.Sleep(50 * time.Millisecond)
	capMu.Lock()
	if len(capturedEnvelopes) == 0 {
		t.Fatalf("expected captured envelopes in CAPTURING mode, got 0")
	}
	capMu.Unlock()

	// 5. 阶段三：停止录制，调用 DrainAndSetPassthrough 切回待命模式 (停录不断连不变性)
	proxy.DrainAndSetPassthrough(50 * time.Millisecond)
	if proxy.Mode() != ModePassthrough {
		t.Fatalf("expected mode PASSTHROUGH after drain, got %v", proxy.Mode())
	}

	// 核心断言：在完全不重连同一 clientConn 的情况下，连接依旧存活并能正常收发字节流！
	afterStopMsg := []byte("AFTER_STOP_NON_DISRUPTIVE_MSG")
	if _, err := clientConn.Write(afterStopMsg); err != nil {
		t.Fatalf("long connection broken after stop: %v", err)
	}
	afterStopRsp := make([]byte, len(afterStopMsg))
	if _, err := io.ReadFull(clientConn, afterStopRsp); err != nil {
		t.Fatalf("read long connection echo failed: %v", err)
	}
	if !bytes.Equal(afterStopRsp, afterStopMsg) {
		t.Fatalf("expected echo %s, got %s", afterStopMsg, afterStopRsp)
	}
	_ = clientConn.Close()

	// 6. 阶段四：REPLAY_MOCK 模式与 0 字节外泄阻断验证
	atomic.StoreInt64(&backendReceivedBytes, 0) // 重置真实后端字节计数器

	// 构造标准 V01 格式 (156B 会话头) Mock 匹配器与 Mock 响应帧
	matcher := replay.NewScopedMockMatcher()
	mockRspRaw := make([]byte, 156)
	binary.BigEndian.PutUint16(mockRspRaw[0:2], 1)
	binary.BigEndian.PutUint16(mockRspRaw[2:4], 156)
	copy(mockRspRaw[24:88], []byte("com.test.OrderService"))
	copy(mockRspRaw[88:152], []byte("CreateOrder"))

	mockComm := make([]byte, 24)
	copy(mockComm[0:7], []byte("CSE.TCP"))
	mockComm[7] = 1
	mockBodyLen := uint32(156 + len(framePayload))
	mockComm[16] = byte(mockBodyLen >> 24)
	mockComm[17] = byte(mockBodyLen >> 16)
	mockComm[18] = byte(mockBodyLen >> 8)
	mockComm[19] = byte(mockBodyLen)
	mockComm[20] = byte(156 >> 8)
	mockComm[21] = byte(156)
	mockComm[22] = crosrpc.MsgTypeRsp
	mockComm[23] = 1

	var mockRsp []byte
	mockRsp = append(mockRsp, mockComm...)
	mockRsp = append(mockRsp, mockRspRaw...)
	mockRsp = append(mockRsp, framePayload...)

	matcher.AddGlobalFallback("com.test.OrderService", "CreateOrder", framePayload, [][]byte{mockRsp})

	proxy.SetMockMatcher(matcher, []agentproto.DownstreamEndpoint{
		{IP: "127.0.0.1", Port: realBackendPort},
	})
	proxy.SetMode(ModeReplayMock)

	// 新客户端发起调用重放
	replayConn, err := net.Dial("tcp", proxyAddr)
	if err != nil {
		t.Fatalf("dial replay conn failed: %v", err)
	}
	defer replayConn.Close()

	if _, err := replayConn.Write(pkt); err != nil {
		t.Fatalf("write replay request failed: %v", err)
	}
	replayRspBuf := make([]byte, len(mockRsp))
	if _, err := io.ReadFull(replayConn, replayRspBuf); err != nil {
		t.Fatalf("read mock response failed: %v", err)
	}
	if replayRspBuf[22] != crosrpc.MsgTypeRsp {
		t.Fatalf("expected MsgTypeRsp (3), got %d", replayRspBuf[22])
	}

	// 核心红线验证：真实后端接收到的字节数必须严格为 0！0 字节泄漏到被 Mock 的下游服务！
	realLeaked := atomic.LoadInt64(&backendReceivedBytes)
	if realLeaked != 0 {
		t.Fatalf("REPLAY_MOCK mode leaked %d bytes to real target backend! Expected strictly 0", realLeaked)
	}

	// 7. 优雅排空验证 (GracefulDrain)
	_ = replayConn.Close()
	if err := proxy.GracefulDrain(500 * time.Millisecond); err != nil {
		t.Fatalf("GracefulDrain failed: %v", err)
	}
	// 验证排空后新连接被拒绝
	_, err = net.DialTimeout("tcp", proxyAddr, 100*time.Millisecond)
	if err == nil {
		t.Fatalf("expected dial to fail after GracefulDrain")
	}
}

// BenchmarkEgressProxy_ArmedPassthrough 待命模式下透明转发单核性能基准测试 (内存申请 0 B/op)
func BenchmarkEgressProxy_ArmedPassthrough(b *testing.B) {
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		b.Fatalf("listen echo failed: %v", err)
	}
	defer echoLn.Close()
	echoPort := uint16(echoLn.Addr().(*net.TCPAddr).Port)

	go func() {
		for {
			c, err := echoLn.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				buf := make([]byte, 8192)
				for {
					n, err := conn.Read(buf)
					if n > 0 {
						_, _ = conn.Write(buf[:n])
					}
					if err != nil {
						return
					}
				}
			}(c)
		}
	}()

	proxy, err := NewEgressProxy(
		func(clientPort uint16) (uint64, uint32, net.IP, uint16, bool) {
			return 1, 100, net.IPv4(127, 0, 0, 1), echoPort, true
		},
		nil,
	)
	if err != nil {
		b.Fatalf("NewEgressProxy failed: %v", err)
	}
	defer proxy.Close()

	proxyAddr := fmt.Sprintf("127.0.0.1:%d", proxy.ProxyPort())
	client, err := net.Dial("tcp", proxyAddr)
	if err != nil {
		b.Fatalf("dial failed: %v", err)
	}
	defer client.Close()

	req := make([]byte, 1024)
	rsp := make([]byte, 1024)

	b.ReportAllocs()
	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		if _, err := client.Write(req); err != nil {
			b.Fatalf("write failed: %v", err)
		}
		if _, err := io.ReadFull(client, rsp); err != nil {
			b.Fatalf("read failed: %v", err)
		}
	}
}

func TestBPFEndianness_IPv4AndPortSymmetricConversion(t *testing.T) {
	// 1. IP 转换对称性与逐字节网络序断言
	ip1 := net.ParseIP("127.0.0.1")
	bpfVal1 := ipv4ToBPFBe32(ip1)
	// 小端机器上 net.ParseIP("127.0.0.1").To4() 为 [127, 0, 0, 1]，NativeEndian 值为 0x0100007f
	if bpfVal1 != 0x0100007f {
		t.Fatalf("ipv4ToBPFBe32(127.0.0.1) 预期 0x0100007f，实际得到 0x%08x", bpfVal1)
	}
	recoveredIP1 := bpfBe32ToIPv4(bpfVal1)
	if !recoveredIP1.Equal(ip1) {
		t.Fatalf("bpfBe32ToIPv4(0x%08x) 还原失败: 期望 %s，实际 %s", bpfVal1, ip1, recoveredIP1)
	}

	ip2 := net.ParseIP("192.168.56.18")
	bpfVal2 := ipv4ToBPFBe32(ip2)
	recoveredIP2 := bpfBe32ToIPv4(bpfVal2)
	if !recoveredIP2.Equal(ip2) {
		t.Fatalf("bpfBe32ToIPv4 还原 192.168.56.18 失败: 实际 %s", recoveredIP2)
	}

	// 2. 端口 htons / ntohs 往返与网络字节序断言
	// 9001 = 0x2329，htons 预期为 0x2923
	bePort1 := htons(9001)
	if bePort1 != 0x2923 {
		t.Fatalf("htons(9001) 预期 0x2923，实际得到 0x%04x", bePort1)
	}
	if hostPort1 := ntohs(bePort1); hostPort1 != 9001 {
		t.Fatalf("ntohs(htons(9001)) 预期 9001，实际得到 %d", hostPort1)
	}

	port2 := uint16(19091)
	bePort2 := htons(port2)
	if hostPort2 := ntohs(bePort2); hostPort2 != port2 {
		t.Fatalf("ntohs(htons(%d)) 预期 %d，实际得到 %d", port2, port2, hostPort2)
	}
}

func TestIngressReaderAndEgressProxy_ConstantDirection_SessionID_AndNonCrosPassthrough(t *testing.T) {
	// Part 1: IngressReader 恒定 DirectionIngress 与四元组解耦验证
	reader := NewGapAwareIngressReader(nil, crosrpc.DefaultMaxCaptureBytes)

	// 构造 CROS RPC REQ 帧
	reqPayload := []byte("cros_ingress_req_payload")
	reqPkt := make([]byte, 24+160+len(reqPayload))
	copy(reqPkt[0:7], []byte("CSE.TCP"))
	reqPkt[7] = 1
	bodyLen := uint32(160 + len(reqPayload))
	binary.BigEndian.PutUint32(reqPkt[16:20], bodyLen)
	binary.BigEndian.PutUint16(reqPkt[20:22], 160)
	reqPkt[22] = crosrpc.MsgTypeReq
	reqPkt[23] = 1
	copy(reqPkt[24+8:24+72], []byte("com.test.OrderService"))
	copy(reqPkt[24+72:24+136], []byte("CreateOrder"))
	reqPkt[24+136] = crosrpc.ReqTypeSync
	copy(reqPkt[24+160:], reqPayload)

	// 喂入 rw_dir=1 (RX_READ，请求)
	res1, err := reader.FeedChunk(IngressChunk{
		SessionID: 88,
		ProcessID: 10,
		PID:       1001,
		Direction: 1, // BPF 内核读事件
		SrcIP:     net.IPv4(10, 0, 0, 1),
		DstIP:     net.IPv4(127, 0, 0, 1),
		SrcPort:   45678,
		DstPort:   9001,
		ConnSeq:   1,
		StreamOff: 0,
		Data:      reqPkt,
	})
	if err != nil || len(res1.Frames) != 1 {
		t.Fatalf("FeedChunk REQ failed: %v, frames=%d", err, len(res1.Frames))
	}

	envReq, _, err := agentproto.UnmarshalEnvelope(res1.Frames[0])
	if err != nil {
		t.Fatalf("UnmarshalEnvelope REQ failed: %v", err)
	}
	if envReq.Direction != agentproto.DirectionIngress {
		t.Fatalf("IngressReader REQ 预期 DirectionIngress (1)，实际得到 %d", envReq.Direction)
	}
	if envReq.SessionOrTaskID != 88 {
		t.Fatalf("SessionOrTaskID 预期 88，实际得到 %d", envReq.SessionOrTaskID)
	}

	// 构造 CROS RPC RSP 帧
	rspPayload := []byte("cros_ingress_rsp_payload")
	rspPkt := make([]byte, 24+156+len(rspPayload))
	copy(rspPkt[0:7], []byte("CSE.TCP"))
	rspPkt[7] = 1
	rspBodyLen := uint32(156 + len(rspPayload))
	binary.BigEndian.PutUint32(rspPkt[16:20], rspBodyLen)
	binary.BigEndian.PutUint16(rspPkt[20:22], 156)
	rspPkt[22] = crosrpc.MsgTypeRsp
	rspPkt[23] = 1
	copy(rspPkt[24+8:24+72], []byte("com.test.OrderService"))
	copy(rspPkt[24+72:24+136], []byte("CreateOrder"))
	copy(rspPkt[24+156:], rspPayload)

	// 喂入 rw_dir=2 (TX_WRITE，应答)
	res2, err := reader.FeedChunk(IngressChunk{
		SessionID: 88,
		ProcessID: 10,
		PID:       1001,
		Direction: 2, // BPF 内核写事件
		SrcIP:     net.IPv4(10, 0, 0, 1),
		DstIP:     net.IPv4(127, 0, 0, 1),
		SrcPort:   45678,
		DstPort:   9001,
		ConnSeq:   1,
		StreamOff: 0,
		Data:      rspPkt,
	})
	if err != nil || len(res2.Frames) != 1 {
		t.Fatalf("FeedChunk RSP failed: %v, frames=%d", err, len(res2.Frames))
	}

	envRsp, _, err := agentproto.UnmarshalEnvelope(res2.Frames[0])
	if err != nil {
		t.Fatalf("UnmarshalEnvelope RSP failed: %v", err)
	}
	// 关键断言：应答帧信封头 Direction 必须恒定为 DirectionIngress (1)！
	if envRsp.Direction != agentproto.DirectionIngress {
		t.Fatalf("IngressReader RSP 预期 DirectionIngress (1)，实际得到 %d", envRsp.Direction)
	}

	// Part 2: EgressProxy 恒定 DirectionEgress、SessionID 注入与非 CROS 协议无损透传
	crosBackendLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen crosBackendLn failed: %v", err)
	}
	defer crosBackendLn.Close()
	crosPort := uint16(crosBackendLn.Addr().(*net.TCPAddr).Port)

	sqlBackendLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen sqlBackendLn failed: %v", err)
	}
	defer sqlBackendLn.Close()
	sqlPort := uint16(sqlBackendLn.Addr().(*net.TCPAddr).Port)

	// 后端 Echo
	startEchoServer := func(ln net.Listener) {
		go func() {
			for {
				conn, err := ln.Accept()
				if err != nil {
					return
				}
				go func(c net.Conn) {
					defer c.Close()
					buf := make([]byte, 4096)
					for {
						n, err := c.Read(buf)
						if n > 0 {
							_, _ = c.Write(buf[:n])
						}
						if err != nil {
							return
						}
					}
				}(conn)
			}
		}()
	}
	startEchoServer(crosBackendLn)
	startEchoServer(sqlBackendLn)

	var egressEnvelopes [][]byte
	var egMu sync.Mutex

	proxy, err := NewEgressProxy(
		func(clientPort uint16) (uint64, uint32, net.IP, uint16, bool) {
			// 模拟 NAT 反查：根据客户端端口映射到 crosPort 或 sqlPort
			if clientPort%2 == 0 {
				return 20, 2002, net.IPv4(127, 0, 0, 1), crosPort, true
			}
			return 20, 2002, net.IPv4(127, 0, 0, 1), sqlPort, true
		},
		func(envBytes []byte) {
			egMu.Lock()
			egressEnvelopes = append(egressEnvelopes, envBytes)
			egMu.Unlock()
		},
	)
	if err != nil {
		t.Fatalf("NewEgressProxy failed: %v", err)
	}
	defer proxy.Close()

	// 启动录制并注入 SessionID = 88
	proxy.StartCapture(88)
	if proxy.ActiveSessionID() != 88 {
		t.Fatalf("ActiveSessionID 预期 88，实际 %d", proxy.ActiveSessionID())
	}

	proxyAddr := fmt.Sprintf("127.0.0.1:%d", proxy.ProxyPort())

	// 建立一条 CROS RPC 连接
	crosConn, err := net.Dial("tcp", proxyAddr)
	if err != nil {
		t.Fatalf("dial crosConn failed: %v", err)
	}
	defer crosConn.Close()

	// 建立一条 SQL 连接
	sqlConn, err := net.Dial("tcp", proxyAddr)
	if err != nil {
		t.Fatalf("dial sqlConn failed: %v", err)
	}
	defer sqlConn.Close()

	// 发送 SQL 查询并读取回显
	sqlQuery := []byte("SELECT * FROM users WHERE active = 1;")
	if _, err := sqlConn.Write(sqlQuery); err != nil {
		t.Fatalf("write sqlQuery failed: %v", err)
	}
	sqlEcho := make([]byte, len(sqlQuery))
	if _, err := io.ReadFull(sqlConn, sqlEcho); err != nil {
		t.Fatalf("read sqlEcho failed: %v", err)
	}
	if !bytes.Equal(sqlEcho, sqlQuery) {
		t.Fatalf("sqlEcho 不一致")
	}

	// 发送 CROS RPC 请求帧并读取回显
	if _, err := crosConn.Write(reqPkt); err != nil {
		t.Fatalf("write reqPkt to crosConn failed: %v", err)
	}
	crosEcho := make([]byte, len(reqPkt))
	if _, err := io.ReadFull(crosConn, crosEcho); err != nil {
		t.Fatalf("read crosEcho failed: %v", err)
	}

	time.Sleep(50 * time.Millisecond)
	egMu.Lock()
	if len(egressEnvelopes) == 0 {
		t.Fatalf("EgressProxy 预期捕获到信封帧，实际为 0")
	}
	for i, rawEnv := range egressEnvelopes {
		env, _, err := agentproto.UnmarshalEnvelope(rawEnv)
		if err != nil {
			t.Fatalf("UnmarshalEnvelope egress frame %d failed: %v", i, err)
		}
		if env.Direction != agentproto.DirectionEgress {
			t.Fatalf("EgressProxy 信封帧 %d Direction 预期 DirectionEgress (2)，实际得到 %d", i, env.Direction)
		}
		if env.SessionOrTaskID != 88 {
			t.Fatalf("EgressProxy 信封帧 %d SessionOrTaskID 预期 88，实际得到 %d", i, env.SessionOrTaskID)
		}
	}
	egMu.Unlock()

	// 停止录制并排空
	proxy.DrainAndSetPassthrough(50 * time.Millisecond)
	if proxy.ActiveSessionID() != 0 {
		t.Fatalf("DrainAndSetPassthrough 后 ActiveSessionID 预期重置为 0，实际 %d", proxy.ActiveSessionID())
	}

	// 验证停录后长连接不断连且保持正常收发
	moreSQL := []byte("SELECT count(*) FROM orders;")
	if _, err := sqlConn.Write(moreSQL); err != nil {
		t.Fatalf("write moreSQL after stop failed: %v", err)
	}
	moreSQLEcho := make([]byte, len(moreSQL))
	if _, err := io.ReadFull(sqlConn, moreSQLEcho); err != nil {
		t.Fatalf("read moreSQLEcho after stop failed: %v", err)
	}
	if !bytes.Equal(moreSQLEcho, moreSQL) {
		t.Fatalf("moreSQLEcho 不一致")
	}
}

func TestEgressProxy_ReplayMock_HistoricalEndpointsAndMagicWriteGuardZeroLeakage(t *testing.T) {
	var portABackendBytes int64
	var portBBackendBytes int64

	// 下游 A (:9002 已知 Mock 服务)
	lnA, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen lnA failed: %v", err)
	}
	defer lnA.Close()
	portA := uint16(lnA.Addr().(*net.TCPAddr).Port)

	go func() {
		for {
			c, err := lnA.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				buf := make([]byte, 4096)
				for {
					n, err := conn.Read(buf)
					if n > 0 {
						atomic.AddInt64(&portABackendBytes, int64(n))
						_, _ = conn.Write(buf[:n])
					}
					if err != nil {
						return
					}
				}
			}(c)
		}
	}()

	// 下游 B (:9003 未声明端点，测试常驻 DB 连接突变发 RPC 请求)
	lnB, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen lnB failed: %v", err)
	}
	defer lnB.Close()
	portB := uint16(lnB.Addr().(*net.TCPAddr).Port)

	var portBCrosBytes int64
	go func() {
		for {
			c, err := lnB.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				buf := make([]byte, 4096)
				for {
					n, err := conn.Read(buf)
					if n > 0 {
						atomic.AddInt64(&portBBackendBytes, int64(n))
						if bytes.Contains(buf[:n], []byte("CSE.TCP")) {
							atomic.AddInt64(&portBCrosBytes, int64(n))
						}
						_, _ = conn.Write(buf[:n])
					}
					if err != nil {
						return
					}
				}
			}(c)
		}
	}()

	// 构造 EgressProxy 实例
	var portMap sync.Map
	proxy, err := NewEgressProxy(
		func(clientPort uint16) (uint64, uint32, net.IP, uint16, bool) {
			for i := 0; i < 50; i++ {
				if target, ok := portMap.Load(clientPort); ok {
					return 10, 1001, net.IPv4(127, 0, 0, 1), target.(uint16), true
				}
				time.Sleep(2 * time.Millisecond)
			}
			return 10, 1001, net.IPv4(127, 0, 0, 1), portA, true
		},
		nil,
	)
	if err != nil {
		t.Fatalf("NewEgressProxy failed: %v", err)
	}
	defer proxy.Close()

	proxyAddr := fmt.Sprintf("127.0.0.1:%d", proxy.ProxyPort())

	// 在 ARMED / 待命期建立两条代理长连接
	connA, err := net.Dial("tcp", proxyAddr)
	if err != nil {
		t.Fatalf("dial connA failed: %v", err)
	}
	defer connA.Close()
	portMap.Store(uint16(connA.LocalAddr().(*net.TCPAddr).Port), portA)

	connB, err := net.Dial("tcp", proxyAddr)
	if err != nil {
		t.Fatalf("dial connB failed: %v", err)
	}
	defer connB.Close()
	portMap.Store(uint16(connB.LocalAddr().(*net.TCPAddr).Port), portB)

	// 先进行一次预热发包
	if _, err := connA.Write([]byte("ARMED_PING_A")); err != nil {
		t.Fatalf("write connA pre-warm failed: %v", err)
	}
	bufA := make([]byte, 12)
	_, _ = io.ReadFull(connA, bufA)

	if _, err := connB.Write([]byte("ARMED_PING_B")); err != nil {
		t.Fatalf("write connB pre-warm failed: %v", err)
	}
	bufB := make([]byte, 12)
	_, _ = io.ReadFull(connB, bufB)

	// 重置后端接收计数
	atomic.StoreInt64(&portABackendBytes, 0)
	atomic.StoreInt64(&portBBackendBytes, 0)

	// 构造 Mock 匹配器，提供 OrderService Mock 回包
	matcher := replay.NewScopedMockMatcher()
	mockPayload := []byte("order_mock_rsp")
	mockRspRaw := make([]byte, 156)
	binary.BigEndian.PutUint16(mockRspRaw[0:2], 1)
	binary.BigEndian.PutUint16(mockRspRaw[2:4], 156)
	copy(mockRspRaw[24:88], []byte("com.test.OrderService"))
	copy(mockRspRaw[88:152], []byte("CreateOrder"))

	mockComm := make([]byte, 24)
	copy(mockComm[0:7], []byte("CSE.TCP"))
	mockComm[7] = 1
	mBodyLen := uint32(156 + len(mockPayload))
	binary.BigEndian.PutUint32(mockComm[16:20], mBodyLen)
	binary.BigEndian.PutUint16(mockComm[20:22], 156)
	mockComm[22] = crosrpc.MsgTypeRsp
	mockComm[23] = 1

	var fullMockRsp []byte
	fullMockRsp = append(fullMockRsp, mockComm...)
	fullMockRsp = append(fullMockRsp, mockRspRaw...)
	fullMockRsp = append(fullMockRsp, mockPayload...)

	matcher.AddGlobalFallback("com.test.OrderService", "CreateOrder", []byte("req_data"), [][]byte{fullMockRsp})

	// 切入 REPLAY_MOCK 模式，已知下游仅包含 portA
	proxy.SetMockMatcher(matcher, []agentproto.DownstreamEndpoint{
		{IP: "127.0.0.1", Port: portA},
	})
	proxy.SetMode(ModeReplayMock)

	// 构造测试请求报文
	reqPkt := make([]byte, 24+160+8)
	copy(reqPkt[0:7], []byte("CSE.TCP"))
	reqPkt[7] = 1
	binary.BigEndian.PutUint32(reqPkt[16:20], 168)
	binary.BigEndian.PutUint16(reqPkt[20:22], 160)
	reqPkt[22] = crosrpc.MsgTypeReq
	reqPkt[23] = 1
	copy(reqPkt[24+8:24+72], []byte("com.test.OrderService"))
	copy(reqPkt[24+72:24+136], []byte("CreateOrder"))
	reqPkt[24+136] = crosrpc.ReqTypeSync
	copy(reqPkt[24+160:], []byte("req_data"))

	// 1. 验证连接 A (命中已知下游 Mock 端点集):
	if _, err := connA.Write(reqPkt); err != nil {
		t.Fatalf("write connA in replay failed: %v", err)
	}
	rspA := make([]byte, len(fullMockRsp))
	if _, err := io.ReadFull(connA, rspA); err != nil {
		t.Fatalf("read mock response on connA failed: %v", err)
	}
	if !bytes.Equal(rspA, fullMockRsp) {
		t.Fatalf("connA 预期收到 Mock 回包，实际内容不匹配")
	}
	// 断言真实下游 A 严格收到 0 字节！
	if leakedA := atomic.LoadInt64(&portABackendBytes); leakedA != 0 {
		t.Fatalf("真实下游 A 泄漏了 %d 字节，预期严格为 0", leakedA)
	}

	// 2. 验证连接 B (未声明端点，如常驻 DB 连接):
	// 先发非 RPC SQL 字节 -> 正常透传并回包
	sqlData := []byte("SELECT count(*) FROM t_audit_log;")
	if _, err := connB.Write(sqlData); err != nil {
		t.Fatalf("write non-RPC data on connB failed: %v", err)
	}
	sqlEcho := make([]byte, len(sqlData))
	if _, err := io.ReadFull(connB, sqlEcho); err != nil {
		t.Fatalf("read sqlEcho on connB failed: %v", err)
	}
	if !bytes.Equal(sqlEcho, sqlData) {
		t.Fatalf("connB 非 RPC 数据透传回包不一致")
	}

	// 随后突变发出 "CSE.TCP" CROS RPC 请求帧 -> 写前魔术字守卫拦截并切断 targetConn
	if _, err := connB.Write(reqPkt); err != nil {
		t.Fatalf("write cros req on connB failed: %v", err)
	}
	time.Sleep(50 * time.Millisecond)

	// 断言真实下游 B 收到的 CROS RPC 流量严格为 0 字节！
	if leakedCros := atomic.LoadInt64(&portBCrosBytes); leakedCros != 0 {
		t.Fatalf("写前守卫失效！下游 B 接收到了 %d 字节的 CROS RPC 泄漏报文", leakedCros)
	}
	// 验证未匹配的服务被计入 MockMiss
	if matcher.MockMissCount() < 1 && matcher.MockHitCount() < 1 {
		t.Fatalf("预期 ScopedMockMatcher 记录命中或未命中，实际 hit=%d, miss=%d", matcher.MockHitCount(), matcher.MockMissCount())
	}
}

func TestProcScanner_OwnSocketInodesOnly_InboundPrewarm_AndProxyExclusion(t *testing.T) {
	// 构建假 /proc 目录结构
	entries := map[string]string{
		"net/tcp": strings.Join([]string{
			"  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode",
			// agent_pid (9999) 连向 :9002 (rem=127.0.0.1:9002, 232A)
			"   0: 0100007F:C001 0100007F:232A 01 00000000:00000000 00:00000000 00000000     0        0 10001 1 0000000000000000 100 0 0 10 0",
			// 无关进程 8888 连向 :9002
			"   1: 0100007F:C002 0100007F:232A 01 00000000:00000000 00:00000000 00000000     0        0 10002 1 0000000000000000 100 0 0 10 0",
			// 目标 pid 101 在 :9001 (2329) 的存量入站连接 (rem=127.0.0.1:44480, ADC0)
			"   2: 0100007F:2329 0100007F:ADC0 01 00000000:00000000 00:00000000 00000000     0        0 10003 1 0000000000000000 100 0 0 10 0",
			// 目标 pid 101 连向 proxyPort :9091 (2383) 的已代理出站连接 (rem=127.0.0.1:9091)
			"   3: 0100007F:D001 0100007F:2383 01 00000000:00000000 00:00000000 00000000     0        0 10004 1 0000000000000000 100 0 0 10 0",
			// 目标 pid 101 预挂前直连 :9005 (232D) 的存量直连出站连接 (rem=127.0.0.1:9005)
			"   4: 0100007F:D002 0100007F:232D 01 00000000:00000000 00:00000000 00000000     0        0 10005 1 0000000000000000 100 0 0 10 0",
		}, "\n"),
		"101/cmdline": "sut-order-service\x00",
		"101/comm":    "sut-order",
		"9999/comm":   "code-contract-agent",
		"8888/comm":   "other-service",
	}

	root := mockProcTree(t, entries)

	// 创建软链接模拟 /proc/[pid]/fd
	mkSymlink := func(pid string, fd string, target string) {
		fdDir := filepath.Join(root, pid, "fd")
		_ = os.MkdirAll(fdDir, 0755)
		_ = os.Symlink(target, filepath.Join(fdDir, fd))
	}

	mkSymlink("101", "3", "socket:[10003]")
	mkSymlink("101", "4", "socket:[10004]")
	mkSymlink("101", "5", "socket:[10005]")
	mkSymlink("101", "6", "/var/log/app.log") // 非 socket 文件
	mkSymlink("9999", "3", "socket:[10001]")
	mkSymlink("8888", "3", "socket:[10002]")

	scanner := NewProcScanner(root)

	// 1. 验证 ScanProcessEstablishedSockets 仅采集 pid 101 亲身持有的 socket:[inode]
	socks, err := scanner.ScanProcessEstablishedSockets(101)
	if err != nil {
		t.Fatalf("ScanProcessEstablishedSockets failed: %v", err)
	}
	if len(socks) != 3 {
		t.Fatalf("预期采集 3 条 pid=101 自有 Socket，实际得到 %d 条: %+v", len(socks), socks)
	}

	// 验证入站预热提取：筛选 local_port == 9001 的 socket
	var inboundFD int32 = -1
	for _, s := range socks {
		if s.LocalPort == 9001 {
			inboundFD = s.FD
			break
		}
	}
	if inboundFD != 3 {
		t.Fatalf("入站预热预期提取 fd=3，实际得到 %d", inboundFD)
	}

	// 2. 验证 DiagnoseEstablishedConns(downstreams=[]) 全出站诊断：
	// 排除入站端口 9001、排除已代理 127.0.0.1:9091，仅对未代理直连 :9005 计数
	estConns, needRec, err := scanner.DiagnoseEstablishedConns(101, nil, 9001, 9091)
	if err != nil {
		t.Fatalf("DiagnoseEstablishedConns failed: %v", err)
	}
	if estConns != 1 || !needRec {
		t.Fatalf("预期 estConns=1, needRec=true，实际 estConns=%d, needRec=%v", estConns, needRec)
	}

	// 3. 移除直连 :9005 的 fd 5 软链接，模拟业务进程已切断直连或恢复
	_ = os.Remove(filepath.Join(root, "101", "fd", "5"))

	estConns2, needRec2, err := scanner.DiagnoseEstablishedConns(101, nil, 9001, 9091)
	if err != nil {
		t.Fatalf("DiagnoseEstablishedConns after remove failed: %v", err)
	}
	if estConns2 != 0 || needRec2 {
		t.Fatalf("移除直连连接后预期 estConns=0, needRec=false (READY)，实际 estConns=%d, needRec=%v", estConns2, needRec2)
	}
}

func TestMeshMultiPIDScan_PureMeshSkipNeedReconnect_CSGPortExclusion_AndRestartSink(t *testing.T) {
	root := t.TempDir()
	// 构造 /proc/net/tcp:
	// - pid 201 (mesh_svr, 无 TCP_LISTEN) 持有连向 CSG :31806 的控制面长连接 + 连向 DB :5432 的连接
	// - pid 202 (mesh_svr, 无 TCP_LISTEN) 多实例
	// - pid 203 (tcp_svr, 监听 :8080) 仅持有连向 CSG :31806 的控制面长连接
	// - pid 204 (tcp_svr_dirty, 监听 :8082) 持有指向下游 :9005 的未代理直连
	tcpContent := strings.Join([]string{
		"  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode",
		"   0: 0100007F:C001 0100007F:7C3E 01 00000000:00000000 00:00000000 00000000  1000        0 20001", // 127.0.0.1:49153 -> 127.0.0.1:31806 (CSG)
		"   1: 0100007F:C002 0100007F:1538 01 00000000:00000000 00:00000000 00000000  1000        0 20002", // 127.0.0.1:49154 -> 127.0.0.1:5432  (DB)
		"   2: 00000000:1F90 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 20003", // 0.0.0.0:8080 LISTEN
		"   3: 0100007F:C003 0100007F:7C3E 01 00000000:00000000 00:00000000 00000000  1000        0 20004", // 127.0.0.1:49155 -> 127.0.0.1:31806 (CSG)
		"   4: 00000000:1F92 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 20006", // 0.0.0.0:8082 LISTEN
		"   5: 0100007F:C005 0100007F:232D 01 00000000:00000000 00:00000000 00000000  1000        0 20007", // 127.0.0.1:49157 -> 127.0.0.1:9005 (直连下游)
	}, "\n") + "\n"

	_ = os.MkdirAll(filepath.Join(root, "net"), 0755)
	_ = os.WriteFile(filepath.Join(root, "net", "tcp"), []byte(tcpContent), 0644)

	mkProc := func(pid, cmdline, comm string, fds map[string]string) {
		pDir := filepath.Join(root, pid)
		fdDir := filepath.Join(pDir, "fd")
		_ = os.MkdirAll(fdDir, 0755)
		_ = os.WriteFile(filepath.Join(pDir, "cmdline"), []byte(cmdline), 0644)
		_ = os.WriteFile(filepath.Join(pDir, "comm"), []byte(comm+"\n"), 0644)
		for fd, target := range fds {
			_ = os.Symlink(target, filepath.Join(fdDir, fd))
		}
	}

	mkProc("201", "/opt/bin/mesh_svr\x00--role=worker", "mesh_svr", map[string]string{
		"3": "socket:[20001]",
		"4": "socket:[20002]",
	})
	mkProc("202", "/opt/bin/mesh_svr\x00--role=worker", "mesh_svr", nil)
	mkProc("203", "/opt/bin/tcp_svr\x00--port=8080", "tcp_svr", map[string]string{
		"3": "socket:[20003]",
		"4": "socket:[20004]",
	})
	mkProc("204", "/opt/bin/tcp_svr_dirty\x00--port=8082", "tcp_svr_dirty", map[string]string{
		"3": "socket:[20006]",
		"4": "socket:[20007]",
	})

	scanner := NewProcScanner(root)

	// 1. 多 PID 扫描 + 纯 Mesh 动态端口回退 cmd 匹配
	meshPIDs, err := scanner.FindAllPIDsByPortAndCmd(25003, "mesh_svr", true)
	if err != nil {
		t.Fatalf("FindAllPIDsByPortAndCmd failed: %v", err)
	}
	if len(meshPIDs) != 2 || meshPIDs[0] != 201 || meshPIDs[1] != 202 {
		t.Fatalf("expected mesh PIDs [201 202], got %v", meshPIDs)
	}

	// 2. ArmStandby & SyncMonitors：纯 Mesh 进程不报 NeedReconnect；TCP 进程排除 CSG 31806 端口后不误报
	var sinkMu sync.Mutex
	var changedCalls []struct {
		sessID uint64
		procID uint64
		pids   []uint32
	}
	mgr := NewManager(ManagerConfig{
		ProcRoot: root,
		CapabilityChecker: &mockCapabilityChecker{
			hasCaps: true,
			detail:  "mock cap",
		},
		PIDsChangedSink: func(sessionID uint64, processID uint64, pids []uint32) {
			sinkMu.Lock()
			defer sinkMu.Unlock()
			changedCalls = append(changedCalls, struct {
				sessID uint64
				procID uint64
				pids   []uint32
			}{sessionID, processID, append([]uint32(nil), pids...)})
		},
	})
	mgr.mu.Lock()
	mgr.attached = true // 跳过真实内核 BPF 加载以便单测
	mgr.mu.Unlock()

	specs := []agentproto.ProcessMonitorSpec{
		{
			ProcessID:  1,
			ListenPort: 25003, // 模拟历史误存非零端口，纯 Mesh 仍应回退 cmd 定位 201/202 且免除 TCP NEED_RECONNECT
			CmdPattern: "mesh_svr",
			Transports: []string{"MESH"},
			CSGAddr:    "127.0.0.1:31806",
		},
		{
			ProcessID:  2,
			ListenPort: 8080,
			CmdPattern: "tcp_svr",
			Transports: []string{"TCP"},
			CSGAddr:    "127.0.0.1:31806",
		},
		{
			ProcessID:  3,
			ListenPort: 8082,
			CmdPattern: "tcp_svr_dirty",
			Transports: []string{"TCP"},
			CSGAddr:    "127.0.0.1:31806",
		},
	}

	diags, err := mgr.ArmStandby(specs)
	if err != nil {
		t.Fatalf("ArmStandby failed: %v", err)
	}
	if len(diags) != 3 {
		t.Fatalf("expected 3 diagnostics, got %d", len(diags))
	}
	// Process 1: 纯 Mesh -> READY (NeedReconnect=false, ResolvedPIDs=[201, 202])
	if diags[0].Status != "MONITORING" || diags[0].NeedReconnect || len(diags[0].ResolvedPIDs) != 2 {
		t.Fatalf("expected pure mesh proc ready with 2 PIDs and NeedReconnect=false, got %+v", diags[0])
	}
	// Process 2: TCP + 仅连 CSG 31806 -> 排除 CSG 端口后 READY (NeedReconnect=false)
	if diags[1].Status != "MONITORING" || diags[1].NeedReconnect {
		t.Fatalf("expected tcp proc with only CSG conn not to trigger NeedReconnect, got %+v", diags[1])
	}
	// Process 3: TCP + 直连 :9005 -> 准确报警 NEED_RECONNECT
	if diags[2].Status != "MONITORING" || !diags[2].NeedReconnect || diags[2].EstablishedConns != 1 {
		t.Fatalf("expected dirty tcp proc NeedReconnect=true, EstablishedConns=1, got %+v", diags[2])
	}

	// 3. 验证录制期进程重启 / 扩容后 checkProcessesRestart 触发 PIDsChangedSink
	syncDiags, err := mgr.SyncMonitors(77, specs[:1])
	if err != nil || len(syncDiags) != 1 || syncDiags[0].NeedReconnect {
		t.Fatalf("SyncMonitors pure mesh failed: diags=%+v, err=%v", syncDiags, err)
	}
	// 新增一个 mesh_svr 实例 PID 205，并下线 PID 202
	_ = os.RemoveAll(filepath.Join(root, "202"))
	mkProc("205", "/opt/bin/mesh_svr\x00--role=worker", "mesh_svr", nil)

	mgr.checkProcessesRestart()

	sinkMu.Lock()
	defer sinkMu.Unlock()
	if len(changedCalls) != 1 {
		t.Fatalf("expected 1 PIDsChangedSink call, got %d", len(changedCalls))
	}
	if changedCalls[0].sessID != 77 || changedCalls[0].procID != 1 {
		t.Fatalf("unexpected PIDsChangedSink session/process: %+v", changedCalls[0])
	}
	if len(changedCalls[0].pids) != 2 || changedCalls[0].pids[0] != 201 || changedCalls[0].pids[1] != 205 {
		t.Fatalf("expected updated PIDs [201 205], got %v", changedCalls[0].pids)
	}
}

func TestRootPathIsolation_PathHelpers_MultiEnvMeshAndRestartWatcher(t *testing.T) {
	// 1. 严格目录前缀边界校验（严防 /opt/env1 误命中 /opt/env10）
	if !PathWithinPrefix("/opt/env1/bin/order_svr", "/opt/env1") {
		t.Fatalf("expected /opt/env1/bin/order_svr within /opt/env1")
	}
	if PathWithinPrefix("/opt/env10/bin/order_svr", "/opt/env1") {
		t.Fatalf("strict dir boundary failed: /opt/env10/bin/order_svr must NOT match /opt/env1")
	}
	if !MatchPathPrefix("/opt/env_a", "/opt/env_a/bin/order_svr (deleted)", "", "./order_svr") {
		t.Fatalf("expected MatchPathPrefix to clean (deleted) suffix on exePath")
	}
	if !MatchPathPrefix("/opt/env_a", "/usr/bin/java", "/opt/env_a", "java -jar app.jar") {
		t.Fatalf("expected MatchPathPrefix to match via cwd when exePath is /usr/bin/java")
	}
	if !MatchPathPrefix("/opt/env_a", "/usr/bin/python3", "/tmp", "python3 /opt/env_a/worker.py") {
		t.Fatalf("expected MatchPathPrefix to match via cmdline script path")
	}
	if MatchPathPrefix("/opt/env_a", "/opt/env_b/bin/order_svr", "/opt/env_b", "./order_svr") {
		t.Fatalf("expected MatchPathPrefix to reject /opt/env_b under /opt/env_a")
	}

	if got := InferProcessLaunchPath("/opt/env_a/bin/order_svr (deleted)", "/opt/env_a", "./order_svr"); got != "/opt/env_a/bin/order_svr" {
		t.Fatalf("InferProcessLaunchPath native exe got %q", got)
	}
	if got := InferProcessLaunchPath("/usr/bin/java", "/opt/env_a", "java -Xmx512m -jar /opt/env_a/lib/order.jar"); got != "/opt/env_a/lib/order.jar" {
		t.Fatalf("InferProcessLaunchPath java -jar got %q", got)
	}
	if got := CommonPathPrefix([]string{"/opt/env_a/bin/order_svr", "/opt/env_b/bin/order_svr"}); got != "" {
		t.Fatalf("CommonPathPrefix across /opt/env_a and /opt/env_b must not collapse to /opt, got %q", got)
	}

	// 2. 构造同机双环境（环境 A /opt/env_a 与环境 B /opt/env_b，服务名与 CmdPattern 完全相同，无固定端口）
	root := t.TempDir()
	tcpContent := strings.Join([]string{
		"  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode",
		"   0: 00000000:5209 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 30001", // :21001 LISTEN (env_a tcp_svr)
		"   1: 00000000:520A 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 30002", // :21002 LISTEN (env_b tcp_svr)
	}, "\n") + "\n"
	_ = os.MkdirAll(filepath.Join(root, "net"), 0o755)
	_ = os.WriteFile(filepath.Join(root, "net", "tcp"), []byte(tcpContent), 0o644)

	mkEnvProc := func(pid, exeTarget, cwdTarget, cmdline, comm string, fds map[string]string) {
		pDir := filepath.Join(root, pid)
		fdDir := filepath.Join(pDir, "fd")
		_ = os.MkdirAll(fdDir, 0o755)
		_ = os.WriteFile(filepath.Join(pDir, "cmdline"), []byte(cmdline), 0o644)
		_ = os.WriteFile(filepath.Join(pDir, "comm"), []byte(comm+"\n"), 0o644)
		_ = os.Symlink(exeTarget, filepath.Join(pDir, "exe"))
		_ = os.Symlink(cwdTarget, filepath.Join(pDir, "cwd"))
		for fd, target := range fds {
			_ = os.Symlink(target, filepath.Join(fdDir, fd))
		}
	}

	// 同名 mesh_svr 与 tcp_svr 各自在 env_a / env_b 运行，命令行都是相对路径 ./mesh_svr
	mkEnvProc("301", "/opt/env_a/bin/mesh_svr", "/opt/env_a/run", "./mesh_svr\x00--role=worker", "mesh_svr", nil)
	mkEnvProc("302", "/opt/env_b/bin/mesh_svr", "/opt/env_b/run", "./mesh_svr\x00--role=worker", "mesh_svr", nil)
	mkEnvProc("303", "/opt/env_a/bin/tcp_svr", "/opt/env_a/run", "./tcp_svr\x00--port=21001", "tcp_svr", map[string]string{"3": "socket:[30001]"})
	mkEnvProc("304", "/opt/env_b/bin/tcp_svr", "/opt/env_b/run", "./tcp_svr\x00--port=21002", "tcp_svr", map[string]string{"3": "socket:[30002]"})

	// 2.1 全局 RootPath 过滤 ScanListenProcesses 与 FindAllPIDsByPortAndCmd
	scopedScanner := NewProcScannerWithRootPath(root, "/opt/env_a")
	listenProcs, err := scopedScanner.ScanListenProcesses()
	if err != nil {
		t.Fatalf("ScanListenProcesses failed: %v", err)
	}
	if len(listenProcs) != 1 || listenProcs[0].PID != 303 || listenProcs[0].ExePath != "/opt/env_a/bin/tcp_svr" || listenProcs[0].WorkDir != "/opt/env_a/run" {
		t.Fatalf("expected only env_a pid 303 with ExePath/WorkDir, got %+v", listenProcs)
	}
	meshOnlyA, err := scopedScanner.FindAllPIDsByPortAndCmd(0, "mesh_svr", true)
	if err != nil || len(meshOnlyA) != 1 || meshOnlyA[0] != 301 {
		t.Fatalf("expected only env_a mesh pid [301], got %v (err=%v)", meshOnlyA, err)
	}

	// 2.2 未配置全局 RootPath 时，SyncMonitors 仅传入 TargetPIDs=[301]，Manager 自动锚定启动路径；
	//     随后 env_a 的 301 重启为 305，同时 env_b 新增 306，2s 巡检绝不能将 env_b 的 302/306 混入！
	var sinkMu sync.Mutex
	var changedPIDs [][]uint32
	mgr := NewManager(ManagerConfig{
		ProcRoot:          root,
		CapabilityChecker: &mockCapabilityChecker{hasCaps: true, detail: "mock"},
		PIDsChangedSink: func(_ uint64, _ uint64, pids []uint32) {
			sinkMu.Lock()
			changedPIDs = append(changedPIDs, append([]uint32(nil), pids...))
			sinkMu.Unlock()
		},
	})
	mgr.mu.Lock()
	mgr.attached = true
	mgr.mu.Unlock()

	diags, err := mgr.SyncMonitors(99, []agentproto.ProcessMonitorSpec{
		{
			ProcessID:  11,
			ListenPort: 0,
			CmdPattern: "mesh_svr",
			TargetPIDs: []uint32{301},
			Transports: []string{"MESH"},
		},
	})
	if err != nil || len(diags) != 1 {
		t.Fatalf("SyncMonitors failed: diags=%+v err=%v", diags, err)
	}
	if len(diags[0].ResolvedPIDs) != 1 || diags[0].ResolvedPIDs[0] != 301 {
		t.Fatalf("expected initial ResolvedPIDs=[301], got %v", diags[0].ResolvedPIDs)
	}

	// 模拟 env_a 301 -> 305 重启，且 env_b 新增同程序 306
	_ = os.RemoveAll(filepath.Join(root, "301"))
	mkEnvProc("305", "/opt/env_a/bin/mesh_svr", "/opt/env_a/run", "./mesh_svr\x00--role=worker", "mesh_svr", nil)
	mkEnvProc("306", "/opt/env_b/bin/mesh_svr", "/opt/env_b/run", "./mesh_svr\x00--role=worker", "mesh_svr", nil)

	mgr.checkProcessesRestart()

	sinkMu.Lock()
	defer sinkMu.Unlock()
	if len(changedPIDs) != 1 || len(changedPIDs[0]) != 1 || changedPIDs[0][0] != 305 {
		t.Fatalf("expected 2s watcher to track ONLY env_a restarted pid [305], got %v", changedPIDs)
	}
}

func TestADR37_ScanListenIP_PIDListensOn_AndIsPIDArmed(t *testing.T) {
	// 198.51.100.10 -> little-endian hex 0A6433C6
	// 17278 -> hex 437E, 10053 -> hex 2745
	root := t.TempDir()
	_ = os.MkdirAll(filepath.Join(root, "net"), 0755)
	tcpContent := strings.Join([]string{
		"  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode",
		"   0: 0A6433C6:437E 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 80001",
		"   1: 00000000:2745 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 80002",
	}, "\n") + "\n"
	_ = os.WriteFile(filepath.Join(root, "net", "tcp"), []byte(tcpContent), 0644)

	mkListenProc := func(pid, inode, exe, cwd, cmd string) {
		pDir := filepath.Join(root, pid)
		_ = os.MkdirAll(filepath.Join(pDir, "fd"), 0755)
		_ = os.WriteFile(filepath.Join(pDir, "comm"), []byte("BizProc\n"), 0644)
		_ = os.WriteFile(filepath.Join(pDir, "cmdline"), []byte(cmd), 0644)
		_ = os.Symlink(exe, filepath.Join(pDir, "exe"))
		_ = os.Symlink(cwd, filepath.Join(pDir, "cwd"))
		_ = os.Symlink("socket:["+inode+"]", filepath.Join(pDir, "fd", "3"))
	}
	mkListenProc("20301", "80001", "/home/tenant-a/SW/bin/BizProc", "/home/tenant-a/SW", "/home/tenant-a/SW/bin/BizProc")
	mkListenProc("20101", "80002", "/home/root/SW/bin/BizProc", "/home/root/SW", "/home/root/SW/bin/BizProc")

	scanner := NewProcScanner(root)
	procs, err := scanner.ScanListenProcesses()
	if err != nil {
		t.Fatalf("ScanListenProcesses failed: %v", err)
	}
	byPID := make(map[uint32]agentproto.DiscoveredProcess, len(procs))
	for _, p := range procs {
		byPID[p.PID] = p
	}
	if byPID[20301].ListenIP != "198.51.100.10" || byPID[20301].ListenPort != 17278 {
		t.Fatalf("expected PID 20301 ListenIP=198.51.100.10 ListenPort=17278, got %+v", byPID[20301])
	}
	if byPID[20101].ListenIP != "0.0.0.0" || byPID[20101].ListenPort != 10053 {
		t.Fatalf("expected PID 20101 ListenIP=0.0.0.0 ListenPort=10053, got %+v", byPID[20101])
	}

	if ip, ok, readable := scanner.PIDListensOn(20301, "198.51.100.10", 17278); !readable || !ok || ip != "198.51.100.10" {
		t.Fatalf("expected PIDListensOn(20301, 198.51.100.10, 17278) true, got ip=%q ok=%v readable=%v", ip, ok, readable)
	}
	if _, ok, readable := scanner.PIDListensOn(20301, "198.51.100.10", 10053); !readable || ok {
		t.Fatalf("expected PIDListensOn(20301, ..., 10053) false (ghost port), got ok=%v readable=%v", ok, readable)
	}
	if ip, ok, readable := scanner.PIDListensOn(20101, "198.51.100.10", 10053); !readable || !ok || ip != "0.0.0.0" {
		t.Fatalf("expected wildcard 0.0.0.0 match on 10053, got ip=%q ok=%v readable=%v", ip, ok, readable)
	}

	mgr := NewManager(ManagerConfig{
		ProcRoot:          root,
		CapabilityChecker: &mockCapabilityChecker{hasCaps: true, detail: "mock"},
	})
	mgr.mu.Lock()
	mgr.attached = true
	mgr.mu.Unlock()

	if _, err := mgr.ArmStandby([]agentproto.ProcessMonitorSpec{
		{ProcessID: 1, ListenPort: 10053, CmdPattern: "BizProc", RootPath: "/home/root/SW"},
	}); err != nil {
		t.Fatalf("ArmStandby failed: %v", err)
	}
	if !mgr.IsPIDArmed(1, 20101) {
		t.Fatalf("expected PID 20101 to be armed")
	}
	if mgr.IsPIDArmed(1, 20301) {
		t.Fatalf("expected cross-tenant PID 20301 NOT to be armed")
	}
}

func TestGapAwareIngressReader_LargeInboundMultiChunk_NoGapAndFullReassembly(t *testing.T) {
	reader := NewGapAwareIngressReader(nil, crosrpc.DefaultMaxCaptureBytes)
	srcIP := net.IPv4(127, 0, 0, 1)
	dstIP := net.IPv4(127, 0, 0, 1)

	makePattern := func(n int, seed byte) []byte {
		b := make([]byte, n)
		for i := range b {
			b[i] = byte((i + int(seed)) % 251)
		}
		return b
	}

	// 复现 Session 21 同连接双向交互：REQ1 (>4KB) + RSP1 (229B) + REQ2 (285B) + RSP2 (>64KB)
	req1 := buildTestCrosFrame(crosrpc.TransportTCP, crosrpc.MsgTypeReq, 1, makePattern(12*1024, 1))
	rsp1 := buildTestCrosFrame(crosrpc.TransportTCP, crosrpc.MsgTypeRsp, 1, makePattern(229-crosrpc.CommHeadLen-crosrpc.RspHeadMinLen, 2))
	req2 := buildTestCrosFrame(crosrpc.TransportTCP, crosrpc.MsgTypeReq, 2, makePattern(285-crosrpc.CommHeadLen-crosrpc.ReqHeadMinLen, 3))
	rsp2 := buildTestCrosFrame(crosrpc.TransportTCP, crosrpc.MsgTypeRsp, 2, makePattern(72*1024, 4))

	feedChunks := func(dir uint8, startOff uint64, data []byte, chunkSize int) [][]byte {
		var out [][]byte
		for off := 0; off < len(data); off += chunkSize {
			end := off + chunkSize
			if end > len(data) {
				end = len(data)
			}
			res, err := reader.FeedChunk(IngressChunk{
				SessionID: 21,
				ProcessID: 104,
				PID:       10423,
				Direction: dir,
				SrcIP:     srcIP,
				DstIP:     dstIP,
				SrcPort:   0,
				DstPort:   17282,
				ConnSeq:   43,
				StreamOff: startOff + uint64(off),
				Data:      data[off:end],
			})
			if err != nil {
				t.Fatalf("FeedChunk(dir=%d off=%d) failed: %v", dir, startOff+uint64(off), err)
			}
			if res.HasGap {
				t.Fatalf("unexpected gap on continuous multi-chunk stream (dir=%d off=%d)", dir, startOff+uint64(off))
			}
			out = append(out, res.Frames...)
		}
		return out
	}

	rxFrames := feedChunks(1, 0, req1, 4096)
	txFrames1 := feedChunks(2, 0, rsp1, 4096)
	rxFrames = append(rxFrames, feedChunks(1, uint64(len(req1)), req2, 4096)...)
	txFrames2 := feedChunks(2, uint64(len(rsp1)), rsp2, 32768)

	allRx := rxFrames
	allTx := append(txFrames1, txFrames2...)
	if len(allRx) != 2 || len(allTx) != 2 {
		t.Fatalf("expected 2 rx frames and 2 tx frames, got rx=%d tx=%d", len(allRx), len(allTx))
	}

	expected := [][]byte{req1, req2, rsp1, rsp2}
	actual := append(allRx, allTx...)
	for i, rawEnv := range actual {
		env, payload, err := agentproto.UnmarshalEnvelope(rawEnv)
		if err != nil {
			t.Fatalf("UnmarshalEnvelope[%d] failed: %v", i, err)
		}
		if env.Direction != agentproto.DirectionIngress {
			t.Errorf("frame[%d] expected DirectionIngress(1), got %d", i, env.Direction)
		}
		if env.Flags&agentproto.FlagIsTruncated != 0 || env.Flags&agentproto.FlagHasGap != 0 {
			t.Errorf("frame[%d] unexpected flags: 0x%x", i, env.Flags)
		}
		if env.ConnSeq != 43 {
			t.Errorf("frame[%d] expected ConnSeq=43, got %d", i, env.ConnSeq)
		}
		if !bytes.Equal(payload, expected[i]) {
			t.Errorf("frame[%d] payload mismatch: got len=%d want len=%d", i, len(payload), len(expected[i]))
		}
	}

	st := reader.Stats()
	if st.GapCount != 0 || st.TruncatedFrames != 0 || st.ReqFrames != 2 || st.RspFrames != 2 {
		t.Fatalf("unexpected IngressStats: %+v", st)
	}
}

func TestEgressProxy_ExitReplayMock_ClosesMockOnlyConnAndRestoresCapture(t *testing.T) {
	var backendReceived atomic.Int64
	backendLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen backend failed: %v", err)
	}
	defer backendLn.Close()
	backendPort := uint16(backendLn.Addr().(*net.TCPAddr).Port)

	go func() {
		for {
			c, err := backendLn.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				buf := make([]byte, 4096)
				for {
					n, err := conn.Read(buf)
					if n > 0 {
						backendReceived.Add(int64(n))
						_, _ = conn.Write(buf[:n])
					}
					if err != nil {
						return
					}
				}
			}(c)
		}
	}()

	var capturedMu sync.Mutex
	var capturedCount int
	proxy, err := NewEgressProxy(
		func(clientPort uint16) (uint64, uint32, net.IP, uint16, bool) {
			return 1, 1001, net.ParseIP("127.0.0.1"), backendPort, true
		},
		func(_ []byte) {
			capturedMu.Lock()
			capturedCount++
			capturedMu.Unlock()
		},
	)
	if err != nil {
		t.Fatalf("NewEgressProxy failed: %v", err)
	}
	defer proxy.Close()

	reqPkt, rspPkt, err := crosrpc.BuildSynthesizedMockPairFrames("SyncControlService-SCMA_MAIN_M", "SCQueueActionA", []byte("req1"), []byte("rsp1"), 0)
	if err != nil {
		t.Fatalf("BuildSynthesizedMockPairFrames failed: %v", err)
	}
	matcher := replay.NewScopedMockMatcher()
	matcher.AddGlobalFallback("SyncControlService-SCMA_MAIN_M", "SCQueueActionA", []byte("req1"), [][]byte{rspPkt})

	proxy.SetMockMatcher(matcher, []agentproto.DownstreamEndpoint{{IP: "127.0.0.1", Port: backendPort}})
	proxy.SetMode(ModeReplayMock)

	// 1. 回放期建立的连接进入 handleMockConnection，验证命中 Mock 且真实下游零字节泄漏
	mockConn, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", proxy.ProxyPort()))
	if err != nil {
		t.Fatalf("dial mockConn failed: %v", err)
	}
	defer mockConn.Close()

	if _, err := mockConn.Write(reqPkt); err != nil {
		t.Fatalf("write reqPkt to mockConn failed: %v", err)
	}
	rspBuf := make([]byte, len(rspPkt))
	if _, err := io.ReadFull(mockConn, rspBuf); err != nil {
		t.Fatalf("read mock response failed: %v", err)
	}
	if got := backendReceived.Load(); got != 0 {
		t.Fatalf("expected 0 bytes to backend during REPLAY_MOCK, got %d", got)
	}

	// 2. 退出回放模式，验证被 Mock 接管的连接被立即主动关闭，不再滞留静默黑洞
	proxy.ExitReplayMock()
	_ = mockConn.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
	drainBuf := make([]byte, 64)
	if _, rErr := mockConn.Read(drainBuf); rErr == nil {
		t.Fatalf("expected mockConn to be closed after ExitReplayMock")
	}

	// 3. 切入 CAPTURING 后新建连接发送请求，验证真实后端收包且 frameSink 正常捕获
	proxy.StartCapture(99)
	capConn, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", proxy.ProxyPort()))
	if err != nil {
		t.Fatalf("dial capConn failed: %v", err)
	}
	defer capConn.Close()

	if _, err := capConn.Write(reqPkt); err != nil {
		t.Fatalf("write reqPkt to capConn failed: %v", err)
	}
	echoBuf := make([]byte, len(reqPkt))
	if _, err := io.ReadFull(capConn, echoBuf); err != nil {
		t.Fatalf("read echoed reqPkt in capture mode failed: %v", err)
	}
	if got := backendReceived.Load(); got != int64(len(reqPkt)) {
		t.Fatalf("expected backend to receive %d bytes after ExitReplayMock, got %d", len(reqPkt), got)
	}
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		capturedMu.Lock()
		cnt := capturedCount
		capturedMu.Unlock()
		if cnt > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	capturedMu.Lock()
	defer capturedMu.Unlock()
	if capturedCount == 0 {
		t.Fatalf("expected frameSink to capture frames after ExitReplayMock")
	}
}

func TestEgressProxy_ExitReplayMock_ClosesHijackedRelayButKeepsUntouchedConn(t *testing.T) {
	mockLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mockLn failed: %v", err)
	}
	defer mockLn.Close()
	portMock := uint16(mockLn.Addr().(*net.TCPAddr).Port)

	dbLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen dbLn failed: %v", err)
	}
	defer dbLn.Close()
	portDB := uint16(dbLn.Addr().(*net.TCPAddr).Port)

	go func() {
		for {
			c, err := dbLn.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				buf := make([]byte, 4096)
				for {
					n, err := conn.Read(buf)
					if n > 0 {
						_, _ = conn.Write(buf[:n])
					}
					if err != nil {
						return
					}
				}
			}(c)
		}
	}()
	mockAccepted := make(chan struct{}, 4)
	go func() {
		for {
			c, err := mockLn.Accept()
			if err != nil {
				return
			}
			select {
			case mockAccepted <- struct{}{}:
			default:
			}
			go func(conn net.Conn) {
				defer conn.Close()
				buf := make([]byte, 4096)
				for {
					if _, err := conn.Read(buf); err != nil {
						return
					}
				}
			}(c)
		}
	}()

	var routeMu sync.Mutex
	portByClient := make(map[uint16]uint16)
	proxy, err := NewEgressProxy(
		func(clientPort uint16) (uint64, uint32, net.IP, uint16, bool) {
			routeMu.Lock()
			target := portByClient[clientPort]
			routeMu.Unlock()
			if target == 0 {
				return 0, 0, nil, 0, false
			}
			return 1, 1002, net.ParseIP("127.0.0.1"), target, true
		},
		nil,
	)
	if err != nil {
		t.Fatalf("NewEgressProxy failed: %v", err)
	}
	defer proxy.Close()

	dialWithPort := func(target uint16) net.Conn {
		routeMu.Lock()
		c, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", proxy.ProxyPort()))
		if err != nil {
			routeMu.Unlock()
			t.Fatalf("dial proxy failed: %v", err)
		}
		cp := uint16(c.LocalAddr().(*net.TCPAddr).Port)
		portByClient[cp] = target
		routeMu.Unlock()
		return c
	}

	// 1. PASSTHROUGH 阶段先建两条存量连接：connA(Mock目标) 与 connB(DB非Mock目标)
	connA := dialWithPort(portMock)
	defer connA.Close()
	select {
	case <-mockAccepted:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for connA upstream accept in PASSTHROUGH mode")
	}
	connB := dialWithPort(portDB)
	defer connB.Close()
	// 等待 connB accept+dial 完成
	sqlHello := []byte("SELECT 1;")
	if _, err := connB.Write(sqlHello); err != nil {
		t.Fatalf("write hello on connB failed: %v", err)
	}
	echo := make([]byte, len(sqlHello))
	if _, err := io.ReadFull(connB, echo); err != nil {
		t.Fatalf("read hello echo on connB failed: %v", err)
	}

	// 2. 切入 REPLAY_MOCK：在 connA 发送 CROS 请求触发 dst.Close() 接管
	reqPkt, rspPkt, err := crosrpc.BuildSynthesizedMockPairFrames("SyncControlService-SCMA_MAIN_M", "SCQueueActionA", []byte("reqA"), []byte("rspA"), 0)
	if err != nil {
		t.Fatalf("BuildSynthesizedMockPairFrames failed: %v", err)
	}
	matcher := replay.NewScopedMockMatcher()
	matcher.AddGlobalFallback("SyncControlService-SCMA_MAIN_M", "SCQueueActionA", []byte("reqA"), [][]byte{rspPkt})
	proxy.SetMockMatcher(matcher, []agentproto.DownstreamEndpoint{{IP: "127.0.0.1", Port: portMock}})
	proxy.SetMode(ModeReplayMock)

	if _, err := connA.Write(reqPkt); err != nil {
		t.Fatalf("write reqPkt on connA failed: %v", err)
	}
	rspBuf := make([]byte, len(rspPkt))
	if _, err := io.ReadFull(connA, rspBuf); err != nil {
		t.Fatalf("read mock rsp on connA failed: %v", err)
	}

	// 3. 退出回放：connA 应立即被关闭，而未受污染的 connB 必须保持存活并可继续收发 SQL
	proxy.ExitReplayMock()
	_ = connA.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
	if _, rErr := connA.Read(make([]byte, 32)); rErr == nil {
		t.Fatalf("expected hijacked relay connA to be closed after ExitReplayMock")
	}

	sqlAfter := []byte("SELECT 2;")
	if _, err := connB.Write(sqlAfter); err != nil {
		t.Fatalf("expected untouched connB to remain writable after ExitReplayMock: %v", err)
	}
	echoAfter := make([]byte, len(sqlAfter))
	if _, err := io.ReadFull(connB, echoAfter); err != nil {
		t.Fatalf("expected untouched connB to remain readable after ExitReplayMock: %v", err)
	}
	if !bytes.Equal(echoAfter, sqlAfter) {
		t.Fatalf("unexpected connB echo %q", string(echoAfter))
	}
}

func TestCrosProbe_MQExemptPortsMap_AndManagerLifecycle(t *testing.T) {
	spec, err := loadCros_probe()
	if err != nil {
		t.Fatalf("loadCros_probe failed: %v", err)
	}
	if _, ok := spec.Maps["mq_exempt_ports_map"]; !ok {
		t.Fatalf("expected mq_exempt_ports_map in cros_probe CollectionSpec")
	}

	mgr := NewManager(ManagerConfig{})
	if err := mgr.SetReplayMQExemptPorts([]uint16{32506, 32505, 32506, 0}); err != nil {
		t.Fatalf("SetReplayMQExemptPorts failed: %v", err)
	}
	got := mgr.ReplayMQExemptPorts()
	if len(got) != 2 || got[0] != 32505 || got[1] != 32506 {
		t.Fatalf("ReplayMQExemptPorts = %v, want [32505 32506]", got)
	}
	// AddReplayMQExemptPort: 增量追加、幂等去重、忽略 0，不覆盖已有端口
	if err := mgr.AddReplayMQExemptPort(0); err != nil {
		t.Fatalf("AddReplayMQExemptPort(0) failed: %v", err)
	}
	if err := mgr.AddReplayMQExemptPort(32505); err != nil {
		t.Fatalf("AddReplayMQExemptPort(32505) duplicate failed: %v", err)
	}
	if err := mgr.AddReplayMQExemptPort(32508); err != nil {
		t.Fatalf("AddReplayMQExemptPort(32508) failed: %v", err)
	}
	got = mgr.ReplayMQExemptPorts()
	if len(got) != 3 || got[0] != 32505 || got[1] != 32506 || got[2] != 32508 {
		t.Fatalf("ReplayMQExemptPorts after Add = %v, want [32505 32506 32508]", got)
	}
	mgr.ClearReplayMQExemptPorts()
	if after := mgr.ReplayMQExemptPorts(); len(after) != 0 {
		t.Fatalf("expected ClearReplayMQExemptPorts to clear MQ exempt ports, got %v", after)
	}
	if err := mgr.SetReplayMQExemptPorts([]uint16{32507}); err != nil {
		t.Fatalf("re-set SetReplayMQExemptPorts failed: %v", err)
	}
	mgr.ResetPassthrough()
	if after := mgr.ReplayMQExemptPorts(); len(after) != 0 {
		t.Fatalf("expected ResetPassthrough to clear MQ exempt ports, got %v", after)
	}
}

func TestPrefillKprobeKernelVersion_AndClamp(t *testing.T) {
	cases := []struct {
		release string
		want    uint32
		wantErr bool
	}{
		{release: "5.15.0-generic\n", want: (5 << 16) | (15 << 8) | 0},
		{release: "4.19.300-euleros", want: (4 << 16) | (19 << 8) | 255},
		{release: "6.6", want: (6 << 16) | (6 << 8) | 0},
		{release: "6.8.12-42-amd64", want: (6 << 16) | (8 << 8) | 12},
		{release: "", wantErr: true},
		{release: "unknown", wantErr: true},
		{release: "0.0.0", wantErr: true},
	}
	for _, tc := range cases {
		got, err := parseKernelVersionCode(tc.release)
		if tc.wantErr {
			if err == nil {
				t.Fatalf("parseKernelVersionCode(%q) expected error, got 0x%x", tc.release, got)
			}
			continue
		}
		if err != nil {
			t.Fatalf("parseKernelVersionCode(%q) unexpected error: %v", tc.release, err)
		}
		if got != tc.want {
			t.Fatalf("parseKernelVersionCode(%q) = 0x%x, want 0x%x", tc.release, got, tc.want)
		}
	}

	crosSpec, err := loadCros_probe()
	if err != nil {
		t.Fatalf("loadCros_probe failed: %v", err)
	}
	if err := prefillKprobeKernelVersion(crosSpec); err != nil {
		t.Fatalf("prefillKprobeKernelVersion(cros_probe) failed: %v", err)
	}
	for name, prog := range crosSpec.Programs {
		if prog.Type == ciliumebpf.Kprobe && (prog.KernelVersion == 0 || prog.KernelVersion == 0xFFFFFFFE) {
			t.Fatalf("cros_probe kprobe %s still has empty/magic KernelVersion 0x%x", name, prog.KernelVersion)
		}
	}

	pubsubSpec, err := loadPubsub_probe()
	if err != nil {
		t.Fatalf("loadPubsub_probe failed: %v", err)
	}
	if err := prefillKprobeKernelVersion(pubsubSpec); err != nil {
		t.Fatalf("prefillKprobeKernelVersion(pubsub_probe) failed: %v", err)
	}
	for name, prog := range pubsubSpec.Programs {
		if prog.Type == ciliumebpf.Kprobe && (prog.KernelVersion == 0 || prog.KernelVersion == 0xFFFFFFFE) {
			t.Fatalf("pubsub_probe kprobe %s still has empty/magic KernelVersion 0x%x", name, prog.KernelVersion)
		}
	}
}

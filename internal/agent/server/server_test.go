package server

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"code-contract/pkg/agentproto"
	"code-contract/pkg/crosrpc"
	"code-contract/pkg/csgdlink"
	"code-contract/pkg/csgmock"
	"code-contract/pkg/replay"
	"code-contract/pkg/transport"
)

// TestAgentZeroSchemaAndZeroDBDeps 静态架构断言: 数据面零 gorm、零 dynamicpb/protoregistry、零 os/exec
func TestAgentZeroSchemaAndZeroDBDeps(t *testing.T) {
	// 1. 执行 go list -deps 断言数据面依赖闭包
	cmd := exec.Command("go", "list", "-deps", "./pkg/ebpf", "./pkg/replay", "./internal/agent/...")
	cmd.Dir = "../../../" // code-contract root
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go list -deps failed: %v, output: %s", err, string(out))
	}

	forbiddenDeps := []string{
		"gorm.io",
		"code-common/backend/gormdb",
		"google.golang.org/protobuf/types/dynamicpb",
		"google.golang.org/protobuf/reflect/protoregistry",
	}

	for _, line := range strings.Split(string(out), "\n") {
		trimmed := strings.TrimSpace(line)
		for _, forbidden := range forbiddenDeps {
			if strings.Contains(trimmed, forbidden) {
				t.Fatalf("数据面架构红线违背: 引入了禁止的包 %s (命中 %s)", forbidden, trimmed)
			}
		}
	}

	// 2. 扫描 AST 确保源码中没有使用 os/exec (排除测试文件)
	rootDirs := []string{"../../../pkg/ebpf", "../../../pkg/replay", "../../../internal/agent"}
	for _, rootDir := range rootDirs {
		err := filepath.Walk(rootDir, func(path string, info os.FileInfo, err error) error {
			if err != nil {
				return err
			}
			if !info.IsDir() && strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go") {
				fset := token.NewFileSet()
				node, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
				if err != nil {
					return err
				}
				for _, imp := range node.Imports {
					importPath := strings.Trim(imp.Path.Value, `"`)
					if importPath == "os/exec" {
						t.Errorf("源码文件 %s 违规引入了 os/exec 外部命令拼接", path)
					}
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("扫描目录 %s AST 失败: %v", rootDir, err)
		}
	}
}

// TestAgentIPAllowlistAndClaimCode 验证源 IP 白名单过滤与 ClaimCode 校验
func TestAgentIPAllowlistAndClaimCode(t *testing.T) {
	cfg := AgentServerConfig{
		ListenAddr: "127.0.0.1:0",
		AllowIPs:   []string{"127.0.0.1/32"},
		ClaimCode:  "my_secure_claim_code_12345",
	}

	srv, err := NewAgentServer(cfg)
	if err != nil {
		t.Fatalf("NewAgentServer failed: %v", err)
	}

	mux := http.NewServeMux()
	srv.registerRoutes(mux)
	handler := srv.ipAllowlistMiddleware(mux)

	// 1. 模拟非白名单 IP (附带伪造的 X-Forwarded-For: 127.0.0.1)
	reqForbidden := httptest.NewRequest(http.MethodGet, "/agent/v1/handshake", nil)
	reqForbidden.RemoteAddr = "10.20.30.40:54321" // 非白名单 IP
	reqForbidden.Header.Set("X-Forwarded-For", "127.0.0.1")
	recForbidden := httptest.NewRecorder()
	handler.ServeHTTP(recForbidden, reqForbidden)

	if recForbidden.Code != http.StatusForbidden {
		t.Errorf("expected 403 Forbidden for non-whitelisted IP, got %d", recForbidden.Code)
	}

	// 2. 白名单 IP 携带错误的 ClaimCode
	reqBadClaim := httptest.NewRequest(http.MethodGet, "/agent/v1/handshake", nil)
	reqBadClaim.RemoteAddr = "127.0.0.1:54321"
	reqBadClaim.Header.Set(agentproto.HeaderClaimCode, "wrong_claim_code")
	recBadClaim := httptest.NewRecorder()
	handler.ServeHTTP(recBadClaim, reqBadClaim)

	if recBadClaim.Code != http.StatusForbidden {
		t.Errorf("expected 403 Forbidden for wrong ClaimCode, got %d", recBadClaim.Code)
	}

	// 2.5 白名单 IP 未携带 ClaimCode (显式配置了 ClaimCode 时必须拒绝)
	reqEmptyClaim := httptest.NewRequest(http.MethodGet, "/agent/v1/handshake", nil)
	reqEmptyClaim.RemoteAddr = "127.0.0.1:54321"
	recEmptyClaim := httptest.NewRecorder()
	handler.ServeHTTP(recEmptyClaim, reqEmptyClaim)

	if recEmptyClaim.Code != http.StatusForbidden {
		t.Errorf("expected 403 Forbidden for missing ClaimCode when ClaimCode is configured, got %d", recEmptyClaim.Code)
	}

	// 3. 白名单 IP 携带正确的 ClaimCode
	reqOK := httptest.NewRequest(http.MethodGet, "/agent/v1/handshake", nil)
	reqOK.RemoteAddr = "127.0.0.1:54321"
	reqOK.Header.Set(agentproto.HeaderClaimCode, "my_secure_claim_code_12345")
	recOK := httptest.NewRecorder()
	handler.ServeHTTP(recOK, reqOK)

	if recOK.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for valid ClaimCode, got %d", recOK.Code)
	}

	var handshakeResp agentproto.HandshakeResp
	if err := json.Unmarshal(recOK.Body.Bytes(), &handshakeResp); err != nil {
		t.Fatalf("unmarshal HandshakeResp failed: %v", err)
	}
	if handshakeResp.ProtocolVersion != "1.0" {
		t.Errorf("expected ProtocolVersion 1.0, got %s", handshakeResp.ProtocolVersion)
	}
	if handshakeResp.BootID == "" {
		t.Errorf("expected non-empty BootID")
	}
}

// TestAgentIPAllowlistWithProductionControlPlane 验证包含现网主控 IP (10.1.64.178) 白名单准入与隔离
func TestAgentIPAllowlistWithProductionControlPlane(t *testing.T) {
	cfg := AgentServerConfig{
		ListenAddr: "127.0.0.1:0",
		AllowIPs:   []string{"127.0.0.1", "10.1.64.178"},
		ClaimCode:  "prod_claim_code_98765",
	}

	srv, err := NewAgentServer(cfg)
	if err != nil {
		t.Fatalf("NewAgentServer failed: %v", err)
	}

	mux := http.NewServeMux()
	srv.registerRoutes(mux)
	handler := srv.ipAllowlistMiddleware(mux)

	// 1. 模拟来自现网主控 IP (10.1.64.178) 携带合法 ClaimCode 成功握手
	reqProd := httptest.NewRequest(http.MethodGet, "/agent/v1/handshake", nil)
	reqProd.RemoteAddr = "10.1.64.178:54321"
	reqProd.Header.Set(agentproto.HeaderClaimCode, "prod_claim_code_98765")
	recProd := httptest.NewRecorder()
	handler.ServeHTTP(recProd, reqProd)

	if recProd.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for 10.1.64.178, got %d (body: %s)", recProd.Code, recProd.Body.String())
	}

	// 2. 模拟本地 127.0.0.1 同样受允许
	reqLocal := httptest.NewRequest(http.MethodGet, "/agent/v1/handshake", nil)
	reqLocal.RemoteAddr = "127.0.0.1:54322"
	reqLocal.Header.Set(agentproto.HeaderClaimCode, "prod_claim_code_98765")
	recLocal := httptest.NewRecorder()
	handler.ServeHTTP(recLocal, reqLocal)

	if recLocal.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for 127.0.0.1, got %d", recLocal.Code)
	}

	// 3. 模拟非白名单 IP (如 10.20.30.40) 请求被拦截
	reqForbidden := httptest.NewRequest(http.MethodGet, "/agent/v1/handshake", nil)
	reqForbidden.RemoteAddr = "10.20.30.40:54321"
	recForbidden := httptest.NewRecorder()
	handler.ServeHTTP(recForbidden, reqForbidden)

	if recForbidden.Code != http.StatusForbidden {
		t.Errorf("expected 403 Forbidden for non-whitelisted IP, got %d", recForbidden.Code)
	}
}

// TestAgentServer_DefaultNoClaimCodeTrustsAllowlist 验证默认未配置 ClaimCode 时信任白名单主控 IP，并容忍空或历史遗留认领码
func TestAgentServer_DefaultNoClaimCodeTrustsAllowlist(t *testing.T) {
	srv, err := NewAgentServer(AgentServerConfig{
		ListenAddr: "127.0.0.1:0",
		AllowIPs:   []string{"127.0.0.1", "10.1.64.178"},
	})
	if err != nil {
		t.Fatalf("NewAgentServer failed: %v", err)
	}
	if srv.ClaimCode() != "" {
		t.Fatalf("expected empty ClaimCode by default, got %q", srv.ClaimCode())
	}
	srv.eventInjectFactory = func(uid uint32, netnsPath string) eventChannelClient {
		return &stubEventChannelClient{}
	}

	mux := http.NewServeMux()
	srv.registerRoutes(mux)
	handler := srv.ipAllowlistMiddleware(mux)

	for _, tc := range []struct {
		name      string
		claimCode string
	}{
		{name: "empty_claim_code", claimCode: ""},
		{name: "stale_claim_code", claimCode: "stale-old-code"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, path := range []string{"/agent/v1/handshake", "/agent/v1/event-channel/status"} {
				req := httptest.NewRequest(http.MethodGet, path, nil)
				req.RemoteAddr = "10.1.64.178:54321"
				if tc.claimCode != "" {
					req.Header.Set(agentproto.HeaderClaimCode, tc.claimCode)
				}
				rec := httptest.NewRecorder()
				handler.ServeHTTP(rec, req)
				if rec.Code != http.StatusOK {
					t.Fatalf("GET %s from 10.1.64.178 (%s) = %d, want 200 (body: %s)", path, tc.name, rec.Code, rec.Body.String())
				}
			}
		})
	}

	// 非白名单 IP 依然被 ipAllowlistMiddleware 拦截
	for _, path := range []string{"/agent/v1/handshake", "/agent/v1/event-channel/status"} {
		reqForbidden := httptest.NewRequest(http.MethodGet, path, nil)
		reqForbidden.RemoteAddr = "10.20.30.40:54321"
		recForbidden := httptest.NewRecorder()
		handler.ServeHTTP(recForbidden, reqForbidden)
		if recForbidden.Code != http.StatusForbidden {
			t.Fatalf("GET %s from non-allowlisted IP = %d, want 403", path, recForbidden.Code)
		}
	}
}

// TestBoundedSessionBufferBackpressureAndGracePurge 验证有界缓冲背压丢帧与失联看门狗自洁
func TestBoundedSessionBufferBackpressureAndGracePurge(t *testing.T) {
	// 1. 测试 1MB 缓冲上限与非阻塞丢帧
	maxBytes := int64(1024 * 1024) // 1MB
	buf := NewBoundedSessionBuffer(maxBytes)

	// 生成 256KB 的大帧
	frameChunk := make([]byte, 256*1024)

	// 灌入 4 帧 = 1MB 刚好填满
	for i := 0; i < 4; i++ {
		ok := buf.Push(frameChunk)
		if !ok {
			t.Fatalf("frame %d should be pushed", i)
		}
	}

	// 再灌入 4 帧 (共 2MB) -> 触发背压非阻塞丢弃
	for i := 0; i < 4; i++ {
		ok := buf.Push(frameChunk)
		if ok {
			t.Errorf("frame %d should have been dropped due to backpressure", i)
		}
	}

	used, dropped, total := buf.Stats()
	if used > maxBytes {
		t.Errorf("used bytes %d exceeded max buffer %d", used, maxBytes)
	}
	if dropped != 4 {
		t.Errorf("expected exactly 4 dropped frames, got %d", dropped)
	}
	if total != 4 {
		t.Errorf("expected exactly 4 captured frames, got %d", total)
	}

	// 2. 测试失联看门狗宽限期自洁
	cfg := AgentServerConfig{
		ListenAddr:  "127.0.0.1:0",
		GracePeriod: 200 * time.Millisecond,
	}
	srv, err := NewAgentServer(cfg)
	if err != nil {
		t.Fatalf("NewAgentServer failed: %v", err)
	}

	if err := srv.Start(); err != nil {
		t.Fatalf("Start server failed: %v", err)
	}
	defer srv.Shutdown(context.Background())

	// 锁定一个模拟租约
	srv.mu.Lock()
	srv.activeLeaseType = "RECORDING"
	srv.activeRefID = 8888
	srv.lastContactAt = time.Now()
	srv.mu.Unlock()

	// 等待超过 200ms 宽限期且无 WebSocket 活跃连接
	time.Sleep(350 * time.Millisecond)

	leaseType, refID := srv.ActiveLease()
	if leaseType != "" || refID != 0 {
		t.Errorf("expected lease cleared after watchdog grace period, got %s, %d", leaseType, refID)
	}

	// 3. 测试心跳双向对账：下发 X-Expected-Lease-Type: "" 时立即自洁
	srv.mu.Lock()
	srv.activeLeaseType = "RECORDING"
	srv.activeRefID = 9999
	srv.mu.Unlock()

	reqReconcile := httptest.NewRequest(http.MethodGet, "/agent/v1/handshake", nil)
	reqReconcile.RemoteAddr = "127.0.0.1:12345"
	reqReconcile.Header.Set(agentproto.HeaderExpectedLeaseType, "") // 主控期望无租约
	recReconcile := httptest.NewRecorder()

	mux := http.NewServeMux()
	srv.registerRoutes(mux)
	mux.ServeHTTP(recReconcile, reqReconcile)

	leaseTypeAfter, refIDAfter := srv.ActiveLease()
	if leaseTypeAfter != "" || refIDAfter != 0 {
		t.Errorf("expected lease cleared after empty expected lease heartbeat, got %s, %d", leaseTypeAfter, refIDAfter)
	}
}

func TestAgentServer_HandshakeReportsTransportDrivers(t *testing.T) {
	cfg := AgentServerConfig{
		ListenAddr: "127.0.0.1:0",
	}
	srv, err := NewAgentServer(cfg)
	if err != nil {
		t.Fatalf("NewAgentServer failed: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/agent/v1/handshake", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	rec := httptest.NewRecorder()

	mux := http.NewServeMux()
	srv.registerRoutes(mux)
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", rec.Code)
	}

	var resp agentproto.HandshakeResp
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("failed to unmarshal HandshakeResp: %v", err)
	}

	if len(resp.TransportDrivers) == 0 {
		t.Fatalf("expected non-empty TransportDrivers in HandshakeResp, got 0")
	}

	foundTCP := false
	foundDRT := false
	for _, td := range resp.TransportDrivers {
		if td.Name == "builtin-tcp" && td.TransportCode == 1 {
			foundTCP = true
			if td.Capabilities == 0 {
				t.Errorf("expected non-zero capabilities for builtin-tcp")
			}
		}
		if td.Name == "builtin-drt-uprobe" && td.TransportCode == 4 {
			foundDRT = true
			if td.Capabilities == 0 {
				t.Errorf("expected non-zero capabilities for builtin-drt-uprobe")
			}
		}
	}
	if !foundTCP {
		t.Errorf("expected to find builtin-tcp driver in HandshakeResp, got %+v", resp.TransportDrivers)
	}
	if !foundDRT {
		t.Errorf("expected to find builtin-drt-uprobe driver in HandshakeResp, got %+v", resp.TransportDrivers)
	}
}

func TestAgentServer_PureMeshReplaySkipsUnrelatedTCPNeedReconnectAndKeepsExplicitDownstreamGuard(t *testing.T) {
	procRoot := t.TempDir()
	tcpContent := strings.Join([]string{
		"  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode",
		"   0: 0100007F:C001 0100007F:1538 01 00000000:00000000 00:00000000 00000000  1000        0 30001", // 127.0.0.1:49153 -> 127.0.0.1:5432
	}, "\n") + "\n"
	_ = os.MkdirAll(filepath.Join(procRoot, "net"), 0755)
	_ = os.WriteFile(filepath.Join(procRoot, "net", "tcp"), []byte(tcpContent), 0644)

	pDir := filepath.Join(procRoot, "401")
	_ = os.MkdirAll(filepath.Join(pDir, "fd"), 0755)
	_ = os.WriteFile(filepath.Join(pDir, "cmdline"), []byte("/opt/bin/mesh_worker\x00--mesh"), 0644)
	_ = os.WriteFile(filepath.Join(pDir, "comm"), []byte("mesh_worker\n"), 0644)
	_ = os.Symlink("socket:[30001]", filepath.Join(pDir, "fd", "3"))

	srv, err := NewAgentServer(AgentServerConfig{
		ListenAddr: "127.0.0.1:0",
		ProcRoot:   procRoot,
		CSGAddrs:   []string{"127.0.0.1:31806"},
	})
	if err != nil {
		t.Fatalf("NewAgentServer failed: %v", err)
	}
	defer srv.PurgeAll()

	// 1. 验证 enrichSpecsWithCSGAddr 自动注入默认 CSG 端点
	enriched := srv.enrichSpecsWithCSGAddr([]agentproto.ProcessMonitorSpec{{ProcessID: 1}})
	if len(enriched) != 1 || enriched[0].CSGAddr != "127.0.0.1:31806" {
		t.Fatalf("expected CSGAddr enriched to 127.0.0.1:31806, got %+v", enriched)
	}

	mux := http.NewServeMux()
	srv.registerRoutes(mux)

	// 2. 纯 MESH 进程无显式 TCP 下游：携带无关 TCP 长连接 (5432) 不应误报 409 NEED_RECONNECT
	reqBody1, _ := json.Marshal(agentproto.ExecuteReplayReq{
		TaskID: 501,
		ProcessSpec: agentproto.ProcessMonitorSpec{
			ProcessID:  1,
			ListenPort: 0,
			CmdPattern: "mesh_worker",
			TargetPIDs: []uint32{401},
			Transports: []string{"MESH"},
		},
		TimeoutMs: 500,
	})
	req1 := httptest.NewRequest(http.MethodPost, "/agent/v1/replays/execute", bytes.NewReader(reqBody1))
	req1.RemoteAddr = "127.0.0.1:12345"
	rec1 := httptest.NewRecorder()
	mux.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for pure mesh replay without explicit downstreams, got %d (body: %s)", rec1.Code, rec1.Body.String())
	}

	// 释放 TaskID 501 租约后再测试显式下游拦截
	srv.PurgeAll()

	// 3. 若显式指定了指向 127.0.0.1:5432 的 Mock 下游端点，仍必须守住零外泄 409 拦截
	reqBody2, _ := json.Marshal(agentproto.ExecuteReplayReq{
		TaskID: 502,
		ProcessSpec: agentproto.ProcessMonitorSpec{
			ProcessID:   1,
			ListenPort:  0,
			CmdPattern:  "mesh_worker",
			TargetPIDs:  []uint32{401},
			Transports:  []string{"MESH"},
			Downstreams: []agentproto.DownstreamEndpoint{{IP: "127.0.0.1", Port: 5432}},
		},
		TimeoutMs: 500,
	})
	req2 := httptest.NewRequest(http.MethodPost, "/agent/v1/replays/execute", bytes.NewReader(reqBody2))
	req2.RemoteAddr = "127.0.0.1:12345"
	rec2 := httptest.NewRecorder()
	mux.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusConflict || !strings.Contains(rec2.Body.String(), "NEED_RECONNECT") {
		t.Fatalf("expected 409 NEED_RECONNECT when explicit downstream matches live socket, got %d (body: %s)", rec2.Code, rec2.Body.String())
	}
}

func makeMinimalAgentCrosFrame(sno uint64) []byte {
	pkt := make([]byte, crosrpc.CommHeadLen)
	copy(pkt[0:7], []byte(crosrpc.MagicPrefix))
	pkt[7] = crosrpc.TransportMesh
	binary.BigEndian.PutUint64(pkt[8:16], sno)
	binary.BigEndian.PutUint32(pkt[16:20], 0)
	binary.BigEndian.PutUint16(pkt[20:22], 0)
	pkt[22] = crosrpc.MsgTypeReq
	return pkt
}

func TestAgentServer_StopRecordingLeaseRaceDoesNotPurgeOrBrickDrivers(t *testing.T) {
	srv, err := NewAgentServer(AgentServerConfig{
		ListenAddr: "127.0.0.1:0",
	})
	if err != nil {
		t.Fatalf("NewAgentServer failed: %v", err)
	}
	defer srv.Shutdown(context.Background())

	// 模拟处于 ARMED 待命并正在录制 SessionID=777
	srv.mu.Lock()
	srv.armedDigest = "digest-armed-777"
	srv.armedProcesses = []agentproto.ProcessMonitorSpec{{ProcessID: 1, ListenPort: 8001}}
	srv.activeLeaseType = "RECORDING"
	srv.activeRefID = 777
	srv.mu.Unlock()

	if err := srv.transportRegistry.StartCapture(context.Background(), transport.CaptureSpec{
		SessionOrTaskID: 777,
		RefKind:         agentproto.RefKindRecordingSession,
	}); err != nil {
		t.Fatalf("StartCapture 777 failed: %v", err)
	}

	// 模拟 2 帧在途采集帧先入缓冲
	for i := uint64(1); i <= 2; i++ {
		env := agentproto.EnvelopeHeader{
			Magic:           agentproto.EnvelopeMagic,
			ProtoVer:        agentproto.EnvelopeProtoVer,
			EventType:       agentproto.EventCaptureFrame,
			SessionOrTaskID: 777,
			CapturedAtNs:    time.Now().UnixNano(),
		}
		srv.buffer.Push(agentproto.MarshalEnvelope(env, makeMinimalAgentCrosFrame(i)))
	}

	mux := http.NewServeMux()
	srv.registerRoutes(mux)

	// 1. 触发停录 /stop
	stopReq := httptest.NewRequest(http.MethodPost, "/agent/v1/monitors/777/stop", nil)
	stopReq.RemoteAddr = "127.0.0.1:12345"
	stopRec := httptest.NewRecorder()
	mux.ServeHTTP(stopRec, stopReq)
	if stopRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from /stop, got %d", stopRec.Code)
	}

	// 验证缓冲中 EventSessionDrained 严格排在 2 条采集帧之后
	items := srv.buffer.Drain()
	if len(items) != 3 {
		t.Fatalf("expected 3 frames in buffer (2 capture + 1 drained), got %d", len(items))
	}
	lastHdr, _, err := agentproto.UnmarshalEnvelope(items[2])
	if err != nil || lastHdr.EventType != agentproto.EventSessionDrained {
		t.Fatalf("expected last frame to be EventSessionDrained, got %+v (err=%v)", lastHdr, err)
	}

	// 2. 紧接着模拟主控在释放 DB 租约前发起的携带 RECORDING/777 的心跳握手（竞态窗口）
	hsReq := httptest.NewRequest(http.MethodGet, "/agent/v1/handshake", nil)
	hsReq.RemoteAddr = "127.0.0.1:12345"
	hsReq.Header.Set(agentproto.HeaderExpectedLeaseType, "RECORDING")
	hsReq.Header.Set(agentproto.HeaderExpectedLeaseRef, "777")
	hsRec := httptest.NewRecorder()
	mux.ServeHTTP(hsRec, hsReq)
	if hsRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from /handshake, got %d", hsRec.Code)
	}

	var hsResp agentproto.HandshakeResp
	if err := json.Unmarshal(hsRec.Body.Bytes(), &hsResp); err != nil {
		t.Fatalf("unmarshal HandshakeResp failed: %v", err)
	}
	if hsResp.ArmedDigest != "digest-armed-777" {
		t.Fatalf("expected ArmedDigest preserved after stop+handshake race, got %q", hsResp.ArmedDigest)
	}
	if hsResp.ActiveLeaseType != "" || hsResp.ActiveRefID != 0 {
		t.Fatalf("expected empty active lease, got (%q,%d)", hsResp.ActiveLeaseType, hsResp.ActiveRefID)
	}

	// 3. 确认传输驱动未被永久关闭，后续 SessionID=778 录制可正常启动
	if err := srv.transportRegistry.StartCapture(context.Background(), transport.CaptureSpec{
		SessionOrTaskID: 778,
		RefKind:         agentproto.RefKindRecordingSession,
	}); err != nil {
		t.Fatalf("subsequent StartCapture 778 failed (driver bricked?): %v", err)
	}
}

func TestAgentServer_PurgeAllClearsArmedDigestAndKeepsDriversReusable(t *testing.T) {
	srv, err := NewAgentServer(AgentServerConfig{
		ListenAddr: "127.0.0.1:0",
	})
	if err != nil {
		t.Fatalf("NewAgentServer failed: %v", err)
	}

	srv.mu.Lock()
	srv.armedRevision = 3
	srv.armedDigest = "digest-armed-888"
	srv.armedProcesses = []agentproto.ProcessMonitorSpec{{ProcessID: 1, ListenPort: 8001}}
	srv.activeLeaseType = "RECORDING"
	srv.activeRefID = 888
	srv.mu.Unlock()

	srv.PurgeAll()

	mux := http.NewServeMux()
	srv.registerRoutes(mux)

	hsReq := httptest.NewRequest(http.MethodGet, "/agent/v1/handshake", nil)
	hsReq.RemoteAddr = "127.0.0.1:12345"
	hsRec := httptest.NewRecorder()
	mux.ServeHTTP(hsRec, hsReq)
	if hsRec.Code != http.StatusOK {
		t.Fatalf("handshake failed: %d", hsRec.Code)
	}

	var hsResp agentproto.HandshakeResp
	if err := json.Unmarshal(hsRec.Body.Bytes(), &hsResp); err != nil {
		t.Fatalf("unmarshal HandshakeResp failed: %v", err)
	}
	if hsResp.ArmedDigest != "" || hsResp.ArmedProcessCount != 0 {
		t.Fatalf("expected ArmedDigest and ArmedProcessCount cleared after PurgeAll so AutoRearm triggers, got digest=%q count=%d", hsResp.ArmedDigest, hsResp.ArmedProcessCount)
	}

	// PurgeAll 重置驱动后，仍可复用 StartCapture
	if err := srv.transportRegistry.StartCapture(context.Background(), transport.CaptureSpec{
		SessionOrTaskID: 889,
		RefKind:         agentproto.RefKindRecordingSession,
	}); err != nil {
		t.Fatalf("StartCapture after PurgeAll failed: %v", err)
	}

	// Shutdown 进程退出时才会永久关闭驱动
	if err := srv.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
	if err := srv.drtDriver.StartCapture(context.Background(), transport.CaptureSpec{SessionOrTaskID: 890}); err == nil {
		t.Fatalf("expected StartCapture to fail after Shutdown permanently closes driver")
	}
}

func TestHandleExecuteReplay_ProcessNotArmedReturns409_ADR31(t *testing.T) {
	procRoot := t.TempDir()
	tcpContent := strings.Join([]string{
		"  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode",
		"   0: 0100007F:46A0 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 40001", // 127.0.0.1:18080 LISTEN
	}, "\n") + "\n"
	_ = os.MkdirAll(filepath.Join(procRoot, "net"), 0755)
	_ = os.WriteFile(filepath.Join(procRoot, "net", "tcp"), []byte(tcpContent), 0644)

	pDir := filepath.Join(procRoot, "401")
	_ = os.MkdirAll(filepath.Join(pDir, "fd"), 0755)
	_ = os.WriteFile(filepath.Join(pDir, "cmdline"), []byte("/opt/bin/order_svr\x00--port=18080"), 0644)
	_ = os.WriteFile(filepath.Join(pDir, "comm"), []byte("order_svr\n"), 0644)
	_ = os.Symlink("socket:[40001]", filepath.Join(pDir, "fd", "3"))

	srv, err := NewAgentServer(AgentServerConfig{
		ListenAddr: "127.0.0.1:0",
		ProcRoot:   procRoot,
	})
	if err != nil {
		t.Fatalf("NewAgentServer failed: %v", err)
	}
	mux := http.NewServeMux()
	srv.registerRoutes(mux)

	dummyFrame := make([]byte, 32)
	copy(dummyFrame[0:7], []byte(crosrpc.MagicPrefix))
	dummyFrame[7] = crosrpc.TransportTCP

	// 1. PASSTHROUGH 且携带 ScopedEgressMocks，但未调用 ArmStandby -> 必须返回 409 PROCESS_NOT_ARMED 且不残留租约
	reqBody, _ := json.Marshal(agentproto.ExecuteReplayReq{
		TaskID: 9501,
		ProcessSpec: agentproto.ProcessMonitorSpec{
			ProcessID:  401,
			ListenPort: 18080,
			CmdPattern: "order_svr",
		},
		CSGStrategy: agentproto.CSGStrategyPassthrough,
		ScopedEgressMocks: map[uint64][]agentproto.MockRuleDownstream{
			1: {{ReqPacket: dummyFrame, RspPackets: [][]byte{dummyFrame}}},
		},
	})
	req := httptest.NewRequest(http.MethodPost, "/agent/v1/replays/execute", bytes.NewReader(reqBody))
	req.RemoteAddr = "127.0.0.1:12345"
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict when process is not armed, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "PROCESS_NOT_ARMED") {
		t.Fatalf("expected PROCESS_NOT_ARMED in 409 payload, got %s", rec.Body.String())
	}
	if lt, ref := srv.ActiveLease(); lt != "" || ref != 0 {
		t.Fatalf("expected empty active lease after 409 PROCESS_NOT_ARMED, got (%q,%d)", lt, ref)
	}

	// 2. PUB_STUB 不依赖 eBPF 拦截（直接向 MockCSG 抢桩），不应被 PROCESS_NOT_ARMED 误拦
	pubReqBody, _ := json.Marshal(agentproto.ExecuteReplayReq{
		TaskID: 9502,
		ProcessSpec: agentproto.ProcessMonitorSpec{
			ProcessID:  401,
			ListenPort: 18080,
			CmdPattern: "order_svr",
		},
		CSGStrategy: agentproto.CSGStrategyPubStub,
		ScopedEgressMocks: map[uint64][]agentproto.MockRuleDownstream{
			1: {{ReqPacket: dummyFrame, RspPackets: [][]byte{dummyFrame}}},
		},
	})
	pubReq := httptest.NewRequest(http.MethodPost, "/agent/v1/replays/execute", bytes.NewReader(pubReqBody))
	pubReq.RemoteAddr = "127.0.0.1:12345"
	pubRec := httptest.NewRecorder()
	mux.ServeHTTP(pubRec, pubReq)
	if strings.Contains(pubRec.Body.String(), "PROCESS_NOT_ARMED") {
		t.Fatalf("expected PUB_STUB not blocked by PROCESS_NOT_ARMED, got %d: %s", pubRec.Code, pubRec.Body.String())
	}
}

func TestHandleExecuteReplay_ADR37_G3WaitingProc_D4PIDGuard_DualTenantMeshAndDrift(t *testing.T) {
	// 构造双租户 procfs: root(:31800, BizProc PID 20101 -> :10053), tenant-a(:31806, BizProc PID 20301 -> :17278)
	// 198.51.100.10 -> 0A6433C6; 10053 -> 2745; 17278 -> 437E
	procRoot := t.TempDir()
	_ = os.MkdirAll(filepath.Join(procRoot, "net"), 0o755)
	tcpContent := strings.Join([]string{
		"  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode",
		"   0: 0A6433C6:2745 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 50001", // 198.51.100.10:10053 LISTEN
		"   1: 0A6433C6:437E 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 50002", // 198.51.100.10:17278 LISTEN
	}, "\n") + "\n"
	_ = os.WriteFile(filepath.Join(procRoot, "net", "tcp"), []byte(tcpContent), 0o644)

	mkBiz := func(pid, inode, home string) {
		pDir := filepath.Join(procRoot, pid)
		_ = os.MkdirAll(filepath.Join(pDir, "fd"), 0o755)
		_ = os.WriteFile(filepath.Join(pDir, "comm"), []byte("BizProc\n"), 0o644)
		_ = os.WriteFile(filepath.Join(pDir, "cmdline"), []byte(home+"/SW/bin/BizProc"), 0o644)
		_ = os.Symlink(home+"/SW/bin/BizProc", filepath.Join(pDir, "exe"))
		_ = os.Symlink(home+"/SW", filepath.Join(pDir, "cwd"))
		_ = os.Symlink("socket:["+inode+"]", filepath.Join(pDir, "fd", "3"))
	}
	mkBiz("20101", "50001", "/home/root")
	mkBiz("20301", "50002", "/home/tenant-a")

	csgRoot := csgmock.NewMockCSGServer("127.0.0.1:0")
	if err := csgRoot.Start(); err != nil {
		t.Fatalf("start csgRoot: %v", err)
	}
	defer csgRoot.Close()
	csgTenantA := csgmock.NewMockCSGServer("127.0.0.1:0")
	if err := csgTenantA.Start(); err != nil {
		t.Fatalf("start csgTenantA: %v", err)
	}
	defer csgTenantA.Close()

	srv, err := NewAgentServer(AgentServerConfig{
		ListenAddr: "127.0.0.1:0",
		ProcRoot:   procRoot,
		CSGAddrs:   []string{csgRoot.Addr(), csgTenantA.Addr()},
	})
	if err != nil {
		t.Fatalf("NewAgentServer failed: %v", err)
	}
	defer srv.Shutdown(context.Background())
	mux := http.NewServeMux()
	srv.registerRoutes(mux)

	dummyReq := makeMinimalAgentCrosFrame(8801)
	// 把 ReqHead 写上 BizService-BizService 以便 extractIngressServices 识别
	reqHead := make([]byte, 256)
	binary.BigEndian.PutUint16(reqHead[0:2], 5)
	binary.BigEndian.PutUint16(reqHead[2:4], 256)
	copy(reqHead[8:72], []byte("BizService-BizService"))
	copy(reqHead[72:136], []byte("Echo"))
	reqHead[136] = crosrpc.ReqTypeSync
	ingressPkt := make([]byte, 24+len(reqHead))
	copy(ingressPkt[0:7], []byte(crosrpc.MagicPrefix))
	ingressPkt[7] = crosrpc.TransportTCP
	binary.BigEndian.PutUint64(ingressPkt[8:16], 8801)
	binary.BigEndian.PutUint32(ingressPkt[16:20], uint32(len(reqHead)))
	binary.BigEndian.PutUint16(ingressPkt[20:22], 256)
	ingressPkt[22] = crosrpc.MsgTypeReq
	copy(ingressPkt[24:], reqHead)

	// 1. G-3 校验：
	// 1a) TargetPIDs 指向的进程 PID 20101 实际监听 10053，当使用 StrictDialTarget=true 且登记端口为 19999 时 -> L2 L1_SCAN 检测到漂移，必须返回 409 DIAL_TARGET_DRIFT；
	// 1b) ExplicitDialAddr 指定了无进程监听的 198.51.100.10:19999，即使 TargetPIDs=[20101] 存活 -> D4 监听核验拦截，返回 409 WAITING_PROC！
	badStrictReq, _ := json.Marshal(agentproto.ExecuteReplayReq{
		TaskID:           9600,
		StrictDialTarget: true,
		ProcessSpec: agentproto.ProcessMonitorSpec{
			ProcessID:  1,
			ListenPort: 19999,
			CmdPattern: "BizProc",
			TargetPIDs: []uint32{20101},
		},
		CSGStrategy: agentproto.CSGStrategyPassthrough,
	})
	r0 := httptest.NewRequest(http.MethodPost, "/agent/v1/replays/execute", bytes.NewReader(badStrictReq))
	r0.RemoteAddr = "127.0.0.1:12345"
	w0 := httptest.NewRecorder()
	mux.ServeHTTP(w0, r0)
	if w0.Code != http.StatusConflict || !strings.Contains(w0.Body.String(), "DIAL_TARGET_DRIFT") {
		t.Fatalf("expected 409 DIAL_TARGET_DRIFT on strict pin port mismatch, got %d: %s", w0.Code, w0.Body.String())
	}

	badReq, _ := json.Marshal(agentproto.ExecuteReplayReq{
		TaskID:           9601,
		ExplicitDialAddr: "198.51.100.10:19999",
		ProcessSpec: agentproto.ProcessMonitorSpec{
			ProcessID:  1,
			ListenPort: 19999,
			CmdPattern: "BizProc",
			TargetPIDs: []uint32{20101},
		},
		CSGStrategy: agentproto.CSGStrategyPassthrough,
	})
	r1 := httptest.NewRequest(http.MethodPost, "/agent/v1/replays/execute", bytes.NewReader(badReq))
	r1.RemoteAddr = "127.0.0.1:12345"
	w1 := httptest.NewRecorder()
	mux.ServeHTTP(w1, r1)
	if w1.Code != http.StatusConflict || !strings.Contains(w1.Body.String(), "WAITING_PROC") {
		t.Fatalf("G-3 violated: expected 409 WAITING_PROC when TargetPIDs does not listen on target port 19999, got %d: %s", w1.Code, w1.Body.String())
	}

	// 2. P0 AC-1：双租户 CSG 同名服务 BizService-BizService 为 dophi_mesh -> 各自准确解析端口/PID 并返 422
	csgRoot.SeedInstance(csgdlink.Instance{
		ClientID: 1, ProcID: 20101, Addr: "dophi_mesh://ipv4:198.51.100.10:10053", Name64: "BizService-BizService",
	})
	csgTenantA.SeedInstance(csgdlink.Instance{
		ClientID: 2, ProcID: 20301, Addr: "dophi_mesh://ipv4:198.51.100.10:17278", Name64: "BizService-BizService",
	})
	for _, tc := range []struct {
		name     string
		csgAddr  string
		wantPID  uint32
		wantPort string
	}{
		{"tenant-a", csgTenantA.Addr(), 20301, "198.51.100.10:17278"},
		{"root", csgRoot.Addr(), 20101, "198.51.100.10:10053"},
	} {
		body, _ := json.Marshal(agentproto.ExecuteReplayReq{
			TaskID:       9602,
			CSGAddr:      tc.csgAddr,
			CSGStrategy:  agentproto.CSGStrategyPassthrough,
			ProcessSpec:  agentproto.ProcessMonitorSpec{ProcessID: 1, ListenPort: 10053, CmdPattern: "BizProc"},
			IngressItems: []agentproto.ReplayIngressItem{{RecordID: 1, RawReq: ingressPkt}},
		})
		req := httptest.NewRequest(http.MethodPost, "/agent/v1/replays/execute", bytes.NewReader(body))
		req.RemoteAddr = "127.0.0.1:12345"
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "CSG_DATAPLANE_MESH_UNSUPPORTED") {
			t.Fatalf("[%s] expected 422 CSG_DATAPLANE_MESH_UNSUPPORTED, got %d: %s", tc.name, rec.Code, rec.Body.String())
		}
		var errBody struct {
			Report *agentproto.CSGSandboxReport `json:"csg_sandbox_report"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &errBody)
		if errBody.Report == nil || errBody.Report.ResolvedPID != tc.wantPID || errBody.Report.ResolvedDialAddr != tc.wantPort {
			t.Fatalf("[%s] expected report PID=%d Addr=%s, got %+v", tc.name, tc.wantPID, tc.wantPort, errBody.Report)
		}
	}

	// 3. P0 AC-2 & AC-3：切换为 TCP 实例，先验证 StrictPin=true 报 409 DIAL_TARGET_DRIFT；
	// 再验证 ProcessID=1 仅 Arm 了 PID 20101 而跨租户解析出 PID 20301 -> 必须报 409 PROCESS_NOT_ARMED 防外泄！
	csgTenantATCP := csgmock.NewMockCSGServer("127.0.0.1:0")
	_ = csgTenantATCP.Start()
	defer csgTenantATCP.Close()
	csgTenantATCP.SeedInstance(csgdlink.Instance{
		ClientID: 3, ProcID: 20301, Addr: "tcp://ipv4:198.51.100.10:17278", Name64: "BizService-BizService",
	})

	if err := srv.EbpfManager().SeedArmedProcessForTest(agentproto.ProcessMonitorSpec{ProcessID: 1, ListenPort: 10053}, []uint32{20101}); err != nil {
		t.Fatalf("SeedArmedProcessForTest failed: %v", err)
	}

	strictBody, _ := json.Marshal(agentproto.ExecuteReplayReq{
		TaskID:           9603,
		CSGAddr:          csgTenantATCP.Addr(),
		CSGStrategy:      agentproto.CSGStrategyPassthrough,
		StrictDialTarget: true,
		ProcessSpec:      agentproto.ProcessMonitorSpec{ProcessID: 1, ListenPort: 10053, CmdPattern: "BizProc"},
		IngressItems:     []agentproto.ReplayIngressItem{{RecordID: 1, RawReq: ingressPkt}},
	})
	rStrict := httptest.NewRequest(http.MethodPost, "/agent/v1/replays/execute", bytes.NewReader(strictBody))
	rStrict.RemoteAddr = "127.0.0.1:12345"
	wStrict := httptest.NewRecorder()
	mux.ServeHTTP(wStrict, rStrict)
	if wStrict.Code != http.StatusConflict || !strings.Contains(wStrict.Body.String(), "DIAL_TARGET_DRIFT") {
		t.Fatalf("expected 409 DIAL_TARGET_DRIFT, got %d: %s", wStrict.Code, wStrict.Body.String())
	}

	unarmedPIDBody, _ := json.Marshal(agentproto.ExecuteReplayReq{
		TaskID:           9604,
		CSGAddr:          csgTenantATCP.Addr(),
		CSGStrategy:      agentproto.CSGStrategyPassthrough,
		StrictDialTarget: false,
		ProcessSpec:      agentproto.ProcessMonitorSpec{ProcessID: 1, ListenPort: 10053, CmdPattern: "BizProc"},
		IngressItems:     []agentproto.ReplayIngressItem{{RecordID: 1, RawReq: ingressPkt}},
		ScopedEgressMocks: map[uint64][]agentproto.MockRuleDownstream{
			1: {{ReqPacket: dummyReq, RspPackets: [][]byte{dummyReq}}},
		},
	})
	rUnarmed := httptest.NewRequest(http.MethodPost, "/agent/v1/replays/execute", bytes.NewReader(unarmedPIDBody))
	rUnarmed.RemoteAddr = "127.0.0.1:12345"
	wUnarmed := httptest.NewRecorder()
	mux.ServeHTTP(wUnarmed, rUnarmed)
	if wUnarmed.Code != http.StatusConflict || !strings.Contains(wUnarmed.Body.String(), "PROCESS_NOT_ARMED") || !strings.Contains(wUnarmed.Body.String(), "20301") {
		t.Fatalf("expected 409 PROCESS_NOT_ARMED citing cross-tenant PID 20301, got %d: %s", wUnarmed.Code, wUnarmed.Body.String())
	}
	if lt, ref := srv.ActiveLease(); lt != "" || ref != 0 {
		t.Fatalf("expected zero residual lease after 409 PROCESS_NOT_ARMED, got (%q,%d)", lt, ref)
	}

	// 4. 将 PID 20301 纳入托管后，交互模式自动适配成功放行，200 OK 返回完整 D5 快照
	if err := srv.EbpfManager().SeedArmedProcessForTest(agentproto.ProcessMonitorSpec{ProcessID: 1, ListenPort: 17278}, []uint32{20301}); err != nil {
		t.Fatalf("SeedArmedProcessForTest 20301 failed: %v", err)
	}
	wOK := httptest.NewRecorder()
	rOK := httptest.NewRequest(http.MethodPost, "/agent/v1/replays/execute", bytes.NewReader(unarmedPIDBody))
	rOK.RemoteAddr = "127.0.0.1:12345"
	mux.ServeHTTP(wOK, rOK)
	if wOK.Code != http.StatusOK {
		t.Fatalf("expected 200 OK after arming resolved PID 20301, got %d: %s", wOK.Code, wOK.Body.String())
	}
	var okResp struct {
		Status           string                       `json:"status"`
		CSGSandboxReport *agentproto.CSGSandboxReport `json:"csg_sandbox_report"`
	}
	if err := json.Unmarshal(wOK.Body.Bytes(), &okResp); err != nil {
		t.Fatalf("decode 200 resp failed: %v", err)
	}
	if okResp.CSGSandboxReport == nil || !okResp.CSGSandboxReport.DialTargetAdapted ||
		okResp.CSGSandboxReport.ResolvedDialAddr != "198.51.100.10:17278" ||
		okResp.CSGSandboxReport.ResolvedPID != 20301 ||
		okResp.CSGSandboxReport.ResolveSource != agentproto.ResolveSourceCSGSub {
		t.Fatalf("unexpected D5 csg_sandbox_report in 200 OK: %+v", okResp.CSGSandboxReport)
	}
	srv.PurgeAll()
}

func TestAgentReplayResultSanitizationAndPanicRecovery(t *testing.T) {
	exec := replay.NewReplayExecutor()

	// 1. 验证 SaveErrorResult 清除 NUL 与非法 UTF-8，且能产出干净 JSON
	exec.SaveErrorResult(7701, "boom\x00tail\xff")
	resErr, ok := exec.GetResult(7701)
	if !ok || resErr == nil {
		t.Fatalf("expected saved error result for task 7701")
	}
	if resErr.Status != "ERROR" || strings.ContainsRune(resErr.Details, 0) || !strings.Contains(resErr.Details, "\uFFFD") {
		t.Fatalf("unexpected sanitized error result: %+v", resErr)
	}

	// 2. 验证 SanitizeReplayTaskResult + AttachCSGSandboxReport 彻底清除嵌套 NUL 与非法 UTF-8
	sample := &agentproto.ReplayTaskResultResp{
		TaskID:  7702,
		Status:  "MOCK_MISS\x00x",
		Details: "detail\x00y",
		Items: []agentproto.ReplayItemDetail{
			{
				RecordID:     1,
				ServiceName:  "Svc\x00Dirty",
				Operation:    "Op\x00Dirty",
				ErrorMessage: "err\x00tail\xfe",
				MockTrace: []agentproto.MockTraceEvent{
					{ServiceName: "Sub\x00Dirty", Operation: "Call\x00Tail", PeerAddr: "127.0.0.1:9000\x00"},
				},
			},
		},
		MockEvents: []agentproto.MockTraceEvent{
			{ServiceName: "Sub\x00Dirty", Operation: "Call\x00Tail"},
		},
		ObservedEgressCalls: []agentproto.ObservedEgressCall{
			{ServiceName: "Sub\x00Dirty", Operation: "Call\x00Tail", DstAddr: "10.0.0.1:80\x00"},
		},
	}
	replay.SanitizeReplayTaskResult(sample)
	rawBytes, err := json.Marshal(sample)
	if err != nil {
		t.Fatalf("marshal sanitized result failed: %v", err)
	}
	if strings.Contains(string(rawBytes), `\u0000`) || strings.ContainsRune(string(rawBytes), 0) {
		t.Fatalf("sanitized ReplayTaskResultResp still contains NUL: %s", string(rawBytes))
	}

	// 3. 验证 handleGetReplayResult 返回清洗后的 AttachCSGSandboxReport 结果
	srv, err := NewAgentServer(AgentServerConfig{
		ListenAddr: "127.0.0.1:0",
		AllowIPs:   []string{"127.0.0.1/32"},
		ClaimCode:  "test-claim",
	})
	if err != nil {
		t.Fatalf("NewAgentServer failed: %v", err)
	}
	srv.replayExec.SaveErrorResult(7703, "ok\x00tail")
	srv.replayExec.AttachCSGSandboxReport(7703, &agentproto.CSGSandboxReport{
		Strategy:     agentproto.CSGStrategyPassthrough,
		ErrorMessage: "report\x00dirty",
		Candidates:   []agentproto.DialTargetCandidate{{ServiceName: "Svc\x00Tail", DialAddr: "127.0.0.1:1000\x00"}},
	}, "ERR\x00CODE")

	mux := http.NewServeMux()
	srv.registerRoutes(mux)
	req := httptest.NewRequest(http.MethodGet, "/agent/v1/replays/7703/result", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	req.Header.Set(agentproto.HeaderClaimCode, "test-claim")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from handleGetReplayResult, got %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), `\u0000`) {
		t.Fatalf("HTTP result still contains NUL escape: %s", rec.Body.String())
	}
}

func TestHandleSyncMonitors_503JSONDiagnosticsAndLeaseRollback(t *testing.T) {
	srv, err := NewAgentServer(AgentServerConfig{
		ListenAddr: "127.0.0.1:0",
		AllowIPs:   []string{"127.0.0.1/32"},
		ClaimCode:  "test-claim",
	})
	if err != nil {
		t.Fatalf("NewAgentServer failed: %v", err)
	}
	var logLines []string
	srv.cfg.LogFunc = func(format string, args ...interface{}) {
		logLines = append(logLines, format)
	}

	mux := http.NewServeMux()
	srv.registerRoutes(mux)

	postSync := func(sessionID uint64, specs []agentproto.ProcessMonitorSpec) *httptest.ResponseRecorder {
		body, _ := json.Marshal(agentproto.SyncMonitorReq{
			SessionID: sessionID,
			Processes: specs,
		})
		req := httptest.NewRequest(http.MethodPut, "/agent/v1/monitors/sync", bytes.NewReader(body))
		req.RemoteAddr = "127.0.0.1:12345"
		req.Header.Set(agentproto.HeaderClaimCode, "test-claim")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	// 1. 新占租约失败：返回 503 JSON（含 error 与 diagnostics）并回滚本地租约
	srv.syncMonitorsFn = func(sessionID uint64, specs []agentproto.ProcessMonitorSpec) ([]agentproto.ProcessDiagStatus, error) {
		return []agentproto.ProcessDiagStatus{
			{ProcessID: 11, Status: "INGRESS_UNAVAILABLE", Message: "tracefs permission denied"},
		}, errors.New("TCP 入站 tracepoint 挂载失败")
	}

	rec503 := postSync(501, []agentproto.ProcessMonitorSpec{{ProcessID: 11, ListenPort: 8080, Transports: []string{"tcp"}}})
	if rec503.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503, got %d: %s", rec503.Code, rec503.Body.String())
	}
	var errResp struct {
		Error       string                         `json:"error"`
		Diagnostics []agentproto.ProcessDiagStatus `json:"diagnostics"`
	}
	if err := json.Unmarshal(rec503.Body.Bytes(), &errResp); err != nil {
		t.Fatalf("expected JSON 503 body, got err=%v body=%s", err, rec503.Body.String())
	}
	if errResp.Error == "" || len(errResp.Diagnostics) != 1 || errResp.Diagnostics[0].Status != "INGRESS_UNAVAILABLE" {
		t.Fatalf("unexpected 503 payload: %+v", errResp)
	}
	leaseType, refID := srv.ActiveLease()
	if leaseType != "" || refID != 0 {
		t.Fatalf("expected lease rolled back after 503, got (%q, %d)", leaseType, refID)
	}

	// 2. 回滚后以不同 SessionID 重试必须成功（不得 409）
	srv.syncMonitorsFn = func(sessionID uint64, specs []agentproto.ProcessMonitorSpec) ([]agentproto.ProcessDiagStatus, error) {
		return []agentproto.ProcessDiagStatus{{ProcessID: 11, Status: "MONITORING"}}, nil
	}
	recOK := postSync(502, []agentproto.ProcessMonitorSpec{{ProcessID: 11, ListenPort: 8080, Transports: []string{"tcp"}}})
	if recOK.Code != http.StatusOK {
		t.Fatalf("expected 200 after rollback with new SessionID, got %d: %s", recOK.Code, recOK.Body.String())
	}

	// 3. 已有同 SessionID 租约重入失败时不得误清原租约
	srv.syncMonitorsFn = func(sessionID uint64, specs []agentproto.ProcessMonitorSpec) ([]agentproto.ProcessDiagStatus, error) {
		return nil, errors.New("reentrant sync failed")
	}
	recReentrant := postSync(502, []agentproto.ProcessMonitorSpec{{ProcessID: 11, ListenPort: 8080, Transports: []string{"tcp"}}})
	if recReentrant.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 on reentrant failure, got %d", recReentrant.Code)
	}
	leaseType, refID = srv.ActiveLease()
	if leaseType != "RECORDING" || refID != 502 {
		t.Fatalf("reentrant failure must preserve existing lease (RECORDING, 502), got (%q, %d)", leaseType, refID)
	}

	// 4. 停录兜底告警：期望 TCP 入站但活跃 tracepoint 为 0 且 TCP-In=0 时打印告警
	stopReq := httptest.NewRequest(http.MethodPost, "/agent/v1/monitors/502/stop", nil)
	stopReq.RemoteAddr = "127.0.0.1:12345"
	stopReq.Header.Set(agentproto.HeaderClaimCode, "test-claim")
	stopRec := httptest.NewRecorder()
	mux.ServeHTTP(stopRec, stopReq)
	if stopRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on stop, got %d: %s", stopRec.Code, stopRec.Body.String())
	}
	foundAlert := false
	for _, line := range logLines {
		if strings.Contains(line, "入站零采集告警") {
			foundAlert = true
			break
		}
	}
	if !foundAlert {
		t.Fatalf("expected stop alert log for missing TCP tracepoints and TCP-In=0, got logs: %v", logLines)
	}
}

func TestAgentServer_PurgeFencing_RejectsStaleLeaseAndPurgesMatch(t *testing.T) {
	srv, err := NewAgentServer(AgentServerConfig{
		ListenAddr: "127.0.0.1:0",
		ClaimCode:  "fence-claim",
	})
	if err != nil {
		t.Fatalf("NewAgentServer failed: %v", err)
	}
	defer func() { _ = srv.Shutdown(context.Background()) }()

	mux := http.NewServeMux()
	srv.registerRoutes(mux)

	postPurge := func(leaseType, leaseRef string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/agent/v1/purge", nil)
		req.RemoteAddr = "127.0.0.1:12345"
		req.Header.Set(agentproto.HeaderClaimCode, "fence-claim")
		if leaseType != "" {
			req.Header.Set(agentproto.HeaderExpectedLeaseType, leaseType)
		}
		if leaseRef != "" {
			req.Header.Set(agentproto.HeaderExpectedLeaseRef, leaseRef)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	// 模拟新会话 (RECORDING, 200) 已接管本机并挂载探针
	srv.mu.Lock()
	srv.activeLeaseType = "RECORDING"
	srv.activeRefID = 200
	srv.armedDigest = "digest-200"
	srv.mu.Unlock()

	// 1. 迟到的旧会话 (RECORDING, 100) Fencing Purge 必须返回 409 并保留新会话租约
	recStale := postPurge("RECORDING", "100")
	if recStale.Code != http.StatusConflict {
		t.Fatalf("expected 409 for stale fencing purge, got %d: %s", recStale.Code, recStale.Body.String())
	}
	var staleBody map[string]any
	if err := json.Unmarshal(recStale.Body.Bytes(), &staleBody); err != nil {
		t.Fatalf("unmarshal stale body: %v", err)
	}
	if staleBody["purged"] != false || staleBody["skipped"] != true || staleBody["reason"] != "lease_mismatch" {
		t.Fatalf("unexpected stale purge body: %+v", staleBody)
	}
	if lt, ref := srv.ActiveLease(); lt != "RECORDING" || ref != 200 {
		t.Fatalf("stale purge must preserve active lease (RECORDING, 200), got (%q, %d)", lt, ref)
	}

	// 2. 匹配的 Fencing Purge (RECORDING, 200) 必须返回 200 并清理租约
	recMatch := postPurge("RECORDING", "200")
	if recMatch.Code != http.StatusOK {
		t.Fatalf("expected 200 for matching fencing purge, got %d: %s", recMatch.Code, recMatch.Body.String())
	}
	var matchBody map[string]any
	if err := json.Unmarshal(recMatch.Body.Bytes(), &matchBody); err != nil {
		t.Fatalf("unmarshal match body: %v", err)
	}
	if matchBody["purged"] != true {
		t.Fatalf("expected purged=true for matching purge, got %+v", matchBody)
	}
	if lt, ref := srv.ActiveLease(); lt != "" || ref != 0 {
		t.Fatalf("expected active lease cleared after matching purge, got (%q, %d)", lt, ref)
	}

	// 3. 空闲状态下重复携带期望租约头 -> 幂等跳过 (200 purged=false, skipped=true)
	recIdle := postPurge("RECORDING", "200")
	if recIdle.Code != http.StatusOK {
		t.Fatalf("expected 200 for idle fencing purge, got %d: %s", recIdle.Code, recIdle.Body.String())
	}
	var idleBody map[string]any
	if err := json.Unmarshal(recIdle.Body.Bytes(), &idleBody); err != nil {
		t.Fatalf("unmarshal idle body: %v", err)
	}
	if idleBody["purged"] != false || idleBody["skipped"] != true {
		t.Fatalf("expected purged=false skipped=true on idle fencing purge, got %+v", idleBody)
	}

	// 4. 非法期望租约 Ref 头 -> 400 Bad Request
	recBad := postPurge("RECORDING", "not-a-number")
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid expected lease ref, got %d", recBad.Code)
	}

	// 5. 不携带期望租约头的手动 Purge 仍保持无条件清理兼容
	srv.mu.Lock()
	srv.activeLeaseType = "RECORDING"
	srv.activeRefID = 300
	srv.mu.Unlock()

	recUncond := postPurge("", "")
	if recUncond.Code != http.StatusOK {
		t.Fatalf("expected 200 for unconditional purge, got %d: %s", recUncond.Code, recUncond.Body.String())
	}
	if lt, ref := srv.ActiveLease(); lt != "" || ref != 0 {
		t.Fatalf("expected unconditional purge to clear lease, got (%q, %d)", lt, ref)
	}
}

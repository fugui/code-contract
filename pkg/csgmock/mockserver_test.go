package csgmock_test

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"sync"
	"testing"
	"time"

	"code-contract/pkg/crosrpc"
	"code-contract/pkg/csgdlink"
	"code-contract/pkg/csgmock"
	"code-contract/pkg/rpcmon"
)

func TestMockCSGServer_E2E_PubSubCrosRPC_AndRpcmonAll(t *testing.T) {
	mock := csgmock.NewMockCSGServer("127.0.0.1:0")
	if err := mock.Start(); err != nil {
		t.Fatalf("mock.Start failed: %v", err)
	}
	defer mock.Close()

	if err := mock.StartMonitor("127.0.0.1:0"); err != nil {
		t.Fatalf("mock.StartMonitor failed: %v", err)
	}

	// Start real CROS RPC business data-plane listener on loopback.
	bizLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen biz failed: %v", err)
	}
	defer bizLn.Close()

	go func() {
		conn, err := bizLn.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		buf := make([]byte, 4096)
		n, err := conn.Read(buf)
		if err != nil {
			return
		}
		pkt, err := crosrpc.ParsePacket(buf[:n])
		if err != nil || pkt.Req == nil {
			return
		}
		rsp := rpcmon.BuildCrosRspFrame(pkt.Comm.SNO, pkt.Req.ServiceName, pkt.Req.Operation, 0, []byte("ok"))
		_, _ = conn.Write(rsp)
	}()

	// Publisher publishes service to MockCSGServer.
	pubClient, err := csgdlink.Dial(mock.Addr(), 2*time.Second)
	if err != nil {
		t.Fatalf("pub dial failed: %v", err)
	}
	defer pubClient.Close()
	if _, err := pubClient.Register(2 * time.Second); err != nil {
		t.Fatalf("pub register failed: %v", err)
	}
	if _, err := pubClient.ClientID(2 * time.Second); err != nil {
		t.Fatalf("pub clientID failed: %v", err)
	}
	svcAddr := "tcp://ipv4:" + bizLn.Addr().String()
	if err := pubClient.Pub("OrderService-OrderService", svcAddr, 2*time.Second); err != nil {
		t.Fatalf("pub failed: %v", err)
	}

	// Subscriber discovers via SUB.
	subClient, err := csgdlink.Dial(mock.Addr(), 2*time.Second)
	if err != nil {
		t.Fatalf("sub dial failed: %v", err)
	}
	defer subClient.Close()
	if _, err := subClient.Register(2 * time.Second); err != nil {
		t.Fatalf("sub register failed: %v", err)
	}
	if _, err := subClient.ClientID(2 * time.Second); err != nil {
		t.Fatalf("sub clientID failed: %v", err)
	}
	insts, err := subClient.Sub("OrderService-OrderService", 2*time.Second)
	if err != nil {
		t.Fatalf("sub failed: %v", err)
	}
	if len(insts) != 1 || insts[0].Addr != svcAddr {
		t.Fatalf("expected 1 instance with addr %s, got %+v", svcAddr, insts)
	}

	// Direct CROS RPC call against discovered endpoint.
	targetHostPort, ok := csgdlink.ParseTCPTarget(insts[0].Addr)
	if !ok {
		t.Fatalf("ParseTCPTarget failed for %q", insts[0].Addr)
	}
	dataConn, err := net.DialTimeout("tcp", targetHostPort, 2*time.Second)
	if err != nil {
		t.Fatalf("dial biz failed: %v", err)
	}
	defer dataConn.Close()
	reqBytes := rpcmon.BuildCrosReqFrame(99, "OrderService-OrderService", "CreateOrder", []byte("req"))
	if _, err := dataConn.Write(reqBytes); err != nil {
		t.Fatalf("write biz req failed: %v", err)
	}
	rspBuf := make([]byte, 4096)
	_ = dataConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	rn, err := dataConn.Read(rspBuf)
	if err != nil {
		t.Fatalf("read biz rsp failed: %v", err)
	}
	rspPkt, err := crosrpc.ParsePacket(rspBuf[:rn])
	if err != nil || rspPkt.Rsp == nil || string(rspBuf[rspPkt.PayloadOffset:rn]) != "ok" {
		t.Fatalf("unexpected biz rsp: %+v err=%v", rspPkt, err)
	}

	// Monitor query via CrosTCP rpcmon.
	monBackend, err := rpcmon.NewCrosTCP(mock.MonitorAddr(), 2*time.Second)
	if err != nil {
		t.Fatalf("NewCrosTCP failed: %v", err)
	}
	defer monBackend.Close()

	rep, err := rpcmon.Fetch(context.Background(), monBackend, "all")
	if err != nil {
		t.Fatalf("rpcmon.Fetch failed: %v", err)
	}
	if rep.ServerNum != 1 || rep.ClientNum != 1 || len(rep.Ports) != 1 {
		t.Fatalf("unexpected monitor report: %+v", rep)
	}
	if rep.Ports[0].IPAddr != "127.0.0.1" || rep.Ports[0].Used != 1 {
		t.Fatalf("unexpected port usage: %+v", rep.Ports)
	}

	// Verify RPCMonitorService is resolvable via dlink Sub without inflating Snapshot().ServerNum().
	monLookupCli, err := csgdlink.Dial(mock.Addr(), 2*time.Second)
	if err != nil {
		t.Fatalf("monLookupCli dial failed: %v", err)
	}
	defer monLookupCli.Close()
	_, _ = monLookupCli.Register(2 * time.Second)
	_, _ = monLookupCli.ClientID(2 * time.Second)
	monInsts, err := monLookupCli.Sub(rpcmon.ServiceName, 2*time.Second)
	_ = monLookupCli.Unsub(rpcmon.ServiceName, 2*time.Second)
	if err != nil {
		t.Fatalf("sub RPCMonitorService failed: %v", err)
	}
	if len(monInsts) != 1 || monInsts[0].Addr != "tcp://ipv4:"+mock.MonitorAddr() {
		t.Fatalf("expected RPCMonitorService addr tcp://ipv4:%s, got %+v", mock.MonitorAddr(), monInsts)
	}
	if mock.Snapshot().ServerNum() != 1 {
		t.Fatalf("expected ServerNum to remain 1 after transient monitor lookup, got %d", mock.Snapshot().ServerNum())
	}
}

func TestMockCSGServer_PidSuffixMatchAndMeshRewritePreservesAddr(t *testing.T) {
	mock := csgmock.NewMockCSGServer("127.0.0.1:0")
	if err := mock.Start(); err != nil {
		t.Fatalf("mock.Start failed: %v", err)
	}
	defer mock.Close()

	// Verify Mesh-only SUB hook fires when subscriber asks ONLY for dophi_mesh (Trans[4]==1 && Trans[1]==0)
	var meshHookMu sync.Mutex
	var meshOnlySvcs []string
	mock.SetMeshOnlySubHook(func(serviceName string) {
		meshHookMu.Lock()
		defer meshHookMu.Unlock()
		meshOnlySvcs = append(meshOnlySvcs, serviceName)
	})

	pubClient, err := csgdlink.Dial(mock.Addr(), 2*time.Second)
	if err != nil {
		t.Fatalf("pub dial failed: %v", err)
	}
	defer pubClient.Close()
	_, _ = pubClient.Register(2 * time.Second)
	_, _ = pubClient.ClientID(2 * time.Second)

	// Published with PID suffix "-21000" and dophi_mesh:// address
	if err := pubClient.Pub("InventorySvc-1-21000", "dophi_mesh://ipv4:127.0.0.1:19001", 2*time.Second); err != nil {
		t.Fatalf("pub failed: %v", err)
	}

	subClient, err := csgdlink.Dial(mock.Addr(), 2*time.Second)
	if err != nil {
		t.Fatalf("sub dial failed: %v", err)
	}
	defer subClient.Close()
	_, _ = subClient.Register(2 * time.Second)
	cid, _ := subClient.ClientID(2 * time.Second)

	// Normal Sub strips/normalizes PID suffix when exact match misses
	insts, err := subClient.Sub("InventorySvc-1", 2*time.Second)
	if err != nil {
		t.Fatalf("sub failed: %v", err)
	}
	if len(insts) != 1 || insts[0].Addr != "dophi_mesh://ipv4:127.0.0.1:19001" {
		t.Fatalf("expected 1 instance dophi_mesh://ipv4:127.0.0.1:19001 via PID-suffix match, got %+v", insts)
	}

	// Enable Mesh -> TCP rewrite preserving IP:port, then re-SUB.
	mock.EnableMeshToTCPRewrite(true)
	insts, err = subClient.Sub("InventorySvc-1", 2*time.Second)
	if err != nil || len(insts) != 1 || insts[0].Addr != "tcp://ipv4:127.0.0.1:19001" {
		t.Fatalf("expected Mesh rewrite to tcp://ipv4:127.0.0.1:19001, got %+v err=%v", insts, err)
	}

	// Verify raw dlink SUB_ACK has uiSubLen == len(matched)*248 and Mesh-only SUB triggers hook.
	rawConn, err := net.DialTimeout("tcp", mock.Addr(), 2*time.Second)
	if err != nil {
		t.Fatalf("raw dial failed: %v", err)
	}
	defer rawConn.Close()
	meshOnlyReq := csgdlink.SubRequest{
		ClientID: cid,
		Name:     "InventorySvc-1",
	}
	meshOnlyReq.Trans[4] = 1 // ONLY MESH
	body := csgdlink.EncodeSubRequest(meshOnlyReq)
	if err := csgdlink.WriteFrame(rawConn, csgdlink.NewRequestFrame(csgdlink.SubTypeSub, body, 55), body); err != nil {
		t.Fatalf("write mesh-only sub failed: %v", err)
	}
	ackFrame, ackBody, err := csgdlink.ReadFrame(rawConn)
	if err != nil {
		t.Fatalf("read sub ack failed: %v", err)
	}
	if ackFrame.SubType != csgdlink.SubTypeSubAck || len(ackBody) < 16 {
		t.Fatalf("unexpected ack frame: %+v len=%d", ackFrame, len(ackBody))
	}
	count := binary.BigEndian.Uint32(ackBody[0:4])
	uiSubLen := binary.BigEndian.Uint32(ackBody[8:12])
	if count != 1 || uiSubLen != count*csgdlink.ServiceInstLen {
		t.Fatalf("expected uiSubLen=%d, got count=%d uiSubLen=%d", count*csgdlink.ServiceInstLen, count, uiSubLen)
	}

	meshHookMu.Lock()
	defer meshHookMu.Unlock()
	if len(meshOnlySvcs) != 1 || meshOnlySvcs[0] != "InventorySvc-1" {
		t.Fatalf("expected MeshOnlySub hook to capture InventorySvc-1, got %+v", meshOnlySvcs)
	}
}

func TestMockCSGServer_CleanOnConnDrop_AndZeroRealLeak(t *testing.T) {
	mock := csgmock.NewMockCSGServer("127.0.0.1:0")
	if err := mock.Start(); err != nil {
		t.Fatalf("mock.Start failed: %v", err)
	}
	defer mock.Close()

	pubClient, err := csgdlink.Dial(mock.Addr(), 2*time.Second)
	if err != nil {
		t.Fatalf("dial failed: %v", err)
	}
	_, _ = pubClient.Register(2 * time.Second)
	_, _ = pubClient.ClientID(2 * time.Second)
	if err := pubClient.Pub("TempSvc-TempSvc", "tcp://ipv4:127.0.0.1:19999", 2*time.Second); err != nil {
		t.Fatalf("pub failed: %v", err)
	}
	if snap := mock.Snapshot(); len(snap.Servers) != 1 {
		t.Fatalf("expected 1 server while connected, got %d", len(snap.Servers))
	}

	// Abruptly close publisher connection without UNPUB.
	_ = pubClient.Close()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		snap := mock.Snapshot()
		if len(snap.Servers) == 0 && len(snap.Clients) == 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("expected MockCSGServer to clean up reg & sessions on conn drop, got %+v", mock.Snapshot())
}

func TestMockCSGServer_MeshOnlySub_ReceivesRewrittenTCPAndStubInstance(t *testing.T) {
	mock := csgmock.NewMockCSGServer("127.0.0.1:0")
	if err := mock.Start(); err != nil {
		t.Fatalf("mock.Start failed: %v", err)
	}
	defer mock.Close()

	// 1. Seed a pure dophi_mesh instance
	mock.SeedInstance(csgdlink.Instance{
		ClientID: 10,
		ProcID:   1001,
		Addr:     "dophi_mesh://ipv4:10.0.0.1:28001",
		Name64:   "MeshSvc-MeshSvc",
	})

	// 2. Publish a local stub directly on TCP
	mock.SeedInstance(csgdlink.Instance{
		ClientID: 20,
		ProcID:   2001,
		Addr:     "tcp://ipv4:127.0.0.1:39001",
		Name64:   "StubSvc-StubSvc",
	})

	mock.EnableMeshToTCPRewrite(true)

	subClient, err := csgdlink.Dial(mock.Addr(), 2*time.Second)
	if err != nil {
		t.Fatalf("subClient dial failed: %v", err)
	}
	defer subClient.Close()
	_, _ = subClient.Register(2 * time.Second)
	_, _ = subClient.ClientID(2 * time.Second)

	var meshTrans [7]byte
	meshTrans[4] = 1 // Only MESH

	// Pure Mesh SUB for MeshSvc
	insts1, err := subClient.SubWithTrans("MeshSvc-MeshSvc", meshTrans, 2*time.Second)
	if err != nil {
		t.Fatalf("SubWithTrans for MeshSvc failed: %v", err)
	}
	if len(insts1) != 1 {
		t.Fatalf("expected 1 instance for MeshSvc, got %d", len(insts1))
	}
	if insts1[0].Addr != "tcp://ipv4:10.0.0.1:28001" {
		t.Fatalf("expected rewritten tcp addr, got %s", insts1[0].Addr)
	}

	// Pure Mesh SUB for StubSvc (published as tcp://)
	insts2, err := subClient.SubWithTrans("StubSvc-StubSvc", meshTrans, 2*time.Second)
	if err != nil {
		t.Fatalf("SubWithTrans for StubSvc failed: %v", err)
	}
	if len(insts2) != 1 {
		t.Fatalf("expected 1 instance for StubSvc, got %d", len(insts2))
	}
	if insts2[0].Addr != "tcp://ipv4:127.0.0.1:39001" {
		t.Fatalf("expected tcp stub addr, got %s", insts2[0].Addr)
	}
}

func dialAndRegisterMockDlink(t *testing.T, addr string) net.Conn {
	t.Helper()
	conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		t.Fatalf("dial mock %s failed: %v", addr, err)
	}
	regBody := make([]byte, 8)
	binary.BigEndian.PutUint32(regBody[0:4], 0xFFFFFFFF)
	binary.BigEndian.PutUint32(regBody[4:8], 4321)
	if err := csgdlink.WriteFrame(conn, csgdlink.NewRequestFrame(csgdlink.SubTypeRegister, regBody, 1), regBody); err != nil {
		_ = conn.Close()
		t.Fatalf("write REGISTER failed: %v", err)
	}
	ack, _, err := csgdlink.ReadFrame(conn)
	if err != nil || ack.SubType != csgdlink.SubTypeRegisterAck {
		_ = conn.Close()
		t.Fatalf("read REGISTER_ACK failed: ack=%+v err=%v", ack, err)
	}
	return conn
}

func sendGetBindAddr(t *testing.T, conn net.Conn, corrID uint32) (csgdlink.Frame, []byte) {
	t.Helper()
	body := make([]byte, csgdlink.GetBindAddrReqLen)
	if err := csgdlink.WriteFrame(conn, csgdlink.NewRequestFrame(csgdlink.SubTypeGetBindAddr, body, corrID), body); err != nil {
		t.Fatalf("write GET_BIND_ADDR failed: %v", err)
	}
	ack, ackBody, err := csgdlink.ReadFrame(conn)
	if err != nil {
		t.Fatalf("read GET_BIND_ADDR_ACK failed: %v", err)
	}
	return ack, ackBody
}

func sendFreeBindAddr(t *testing.T, conn net.Conn, corrID uint32, port uint16) (csgdlink.Frame, []byte) {
	t.Helper()
	body := make([]byte, csgdlink.FreeBindAddrReqLen)
	binary.BigEndian.PutUint16(body[0:2], port)
	if err := csgdlink.WriteFrame(conn, csgdlink.NewRequestFrame(csgdlink.SubTypeFreeBindAddr, body, corrID), body); err != nil {
		t.Fatalf("write FREE_BIND_ADDR failed: %v", err)
	}
	ack, ackBody, err := csgdlink.ReadFrame(conn)
	if err != nil {
		t.Fatalf("read FREE_BIND_ADDR_ACK failed: %v", err)
	}
	return ack, ackBody
}

func TestMockCSGServer_BindAddr_WireGolden_LongAndShort(t *testing.T) {
	mock := csgmock.NewMockCSGServer("127.0.0.1:0")
	if err := mock.SetBindAddrRange(16000, 16010); err != nil {
		t.Fatalf("SetBindAddrRange failed: %v", err)
	}
	if err := mock.SetBindAddrIP("192.4.4.48"); err != nil {
		t.Fatalf("SetBindAddrIP failed: %v", err)
	}
	if err := mock.Start(); err != nil {
		t.Fatalf("mock.Start failed: %v", err)
	}
	defer mock.Close()

	conn := dialAndRegisterMockDlink(t, mock.Addr())
	defer conn.Close()

	ackL, bodyL := sendGetBindAddr(t, conn, 0x1002)
	if ackL.Type != csgdlink.MsgTypeReply || ackL.SubType != csgdlink.SubTypeGetBindAddrAck {
		t.Fatalf("unexpected format L frame: %+v", ackL)
	}
	wantLongHex := "0000000000000000000000010000000000003e8000000000c0040430000000000000000000000000"
	if got := fmt.Sprintf("%x", bodyL); got != wantLongHex {
		t.Fatalf("format L wire mismatch:\n got: %s\nwant: %s", got, wantLongHex)
	}

	if err := mock.SetBindAckFormat(csgmock.BindAckFormatShort); err != nil {
		t.Fatalf("SetBindAckFormat(short) failed: %v", err)
	}
	if err := mock.SetBindAddrRange(16000, 16010); err != nil {
		t.Fatalf("reset range failed: %v", err)
	}
	ackS, bodyS := sendGetBindAddr(t, conn, 0x1003)
	if ackS.SubType != csgdlink.SubTypeGetBindAddrAck {
		t.Fatalf("unexpected format S frame: %+v", ackS)
	}
	if got := fmt.Sprintf("%x", bodyS); got != "3e80000000000000" {
		t.Fatalf("format S wire mismatch: got %s, want 3e80000000000000", got)
	}
}

func TestMockCSGServer_BindAddr_SequentialAllocWrapAndExhaust(t *testing.T) {
	mock := csgmock.NewMockCSGServer("127.0.0.1:0")
	if err := mock.SetBindAddrRange(20000, 20002); err != nil {
		t.Fatalf("SetBindAddrRange failed: %v", err)
	}
	if err := mock.Start(); err != nil {
		t.Fatalf("mock.Start failed: %v", err)
	}
	defer mock.Close()

	conn := dialAndRegisterMockDlink(t, mock.Addr())
	defer conn.Close()

	for i, wantPort := range []uint16{20000, 20001, 20002} {
		_, body := sendGetBindAddr(t, conn, uint32(10+i))
		if rst := binary.BigEndian.Uint32(body[0:4]); rst != 0 {
			t.Fatalf("req %d expected rst=0, got %d", i, rst)
		}
		if port := binary.BigEndian.Uint16(body[18:20]); port != wantPort {
			t.Fatalf("req %d port=%d, want %d", i, port, wantPort)
		}
	}

	// 4th request must fail when pool [20000,20002] is exhausted.
	_, bodyFail := sendGetBindAddr(t, conn, 13)
	if rst := binary.BigEndian.Uint32(bodyFail[0:4]); rst == 0 {
		t.Fatalf("expected non-zero uiRst on exhausted pool")
	}
	if port := binary.BigEndian.Uint16(bodyFail[18:20]); port != 0 {
		t.Fatalf("expected port=0 on exhausted pool, got %d", port)
	}

	// Free one port and request again -> succeeds with freed port.
	_, freeBody := sendFreeBindAddr(t, conn, 14, 20001)
	if rst := binary.BigEndian.Uint32(freeBody[0:4]); rst != 0 {
		t.Fatalf("free failed: rst=%d", rst)
	}
	_, bodyRecovered := sendGetBindAddr(t, conn, 15)
	if rst := binary.BigEndian.Uint32(bodyRecovered[0:4]); rst != 0 {
		t.Fatalf("expected recovery allocation rst=0, got %d", rst)
	}
	if port := binary.BigEndian.Uint16(bodyRecovered[18:20]); port != 20001 {
		t.Fatalf("expected wrapped freed port 20001, got %d", port)
	}
}

func TestMockCSGServer_BindAddr_FreeSemanticsAndNoRollback(t *testing.T) {
	mock := csgmock.NewMockCSGServer("127.0.0.1:0")
	if err := mock.SetBindAddrRange(20000, 20002); err != nil {
		t.Fatalf("SetBindAddrRange failed: %v", err)
	}
	if err := mock.Start(); err != nil {
		t.Fatalf("mock.Start failed: %v", err)
	}
	defer mock.Close()

	conn := dialAndRegisterMockDlink(t, mock.Addr())
	defer conn.Close()

	// Freeing an unallocated port must succeed (uiRst=0).
	_, freeUnalloc := sendFreeBindAddr(t, conn, 20, 19999)
	if len(freeUnalloc) != csgdlink.FreeBindAddrAckLen || binary.BigEndian.Uint32(freeUnalloc[0:4]) != 0 {
		t.Fatalf("expected 8B rst=0 freeing unallocated port, got %x", freeUnalloc)
	}

	// Allocate 20000, 20001 -> free 20000 -> next allocate must be 20002 (cursor never rolls back).
	_, b1 := sendGetBindAddr(t, conn, 21)
	_, b2 := sendGetBindAddr(t, conn, 22)
	if binary.BigEndian.Uint16(b1[18:20]) != 20000 || binary.BigEndian.Uint16(b2[18:20]) != 20001 {
		t.Fatalf("unexpected initial sequence")
	}
	_, _ = sendFreeBindAddr(t, conn, 23, 20000)
	_, b3 := sendGetBindAddr(t, conn, 24)
	if p3 := binary.BigEndian.Uint16(b3[18:20]); p3 != 20002 {
		t.Fatalf("expected 20002 without cursor rollback, got %d", p3)
	}
	// Wrap around to 20000.
	_, b4 := sendGetBindAddr(t, conn, 25)
	if p4 := binary.BigEndian.Uint16(b4[18:20]); p4 != 20000 {
		t.Fatalf("expected wrap to 20000, got %d", p4)
	}

	// Single-port pool + big-endian check (16000 = 0x3E80, not 0x803E).
	if err := mock.SetBindAddrRange(16000, 16000); err != nil {
		t.Fatalf("SetBindAddrRange(16000,16000) failed: %v", err)
	}
	_, s1 := sendGetBindAddr(t, conn, 26)
	if p := binary.BigEndian.Uint16(s1[18:20]); p != 16000 {
		t.Fatalf("expected 16000, got %d", p)
	}
	_, _ = sendFreeBindAddr(t, conn, 27, 16000)
	_, s2 := sendGetBindAddr(t, conn, 28)
	if rst := binary.BigEndian.Uint32(s2[0:4]); rst != 0 {
		t.Fatalf("expected big-endian 0x3E80 free to succeed, realloc rst=%d", rst)
	}
	if p := binary.BigEndian.Uint16(s2[18:20]); p != 16000 {
		t.Fatalf("expected 16000 reallocated, got %d", p)
	}
}

func TestMockCSGServer_BindAddr_DisconnectReclaim(t *testing.T) {
	mock := csgmock.NewMockCSGServer("127.0.0.1:0")
	if err := mock.SetBindAddrRange(20000, 20001); err != nil {
		t.Fatalf("SetBindAddrRange failed: %v", err)
	}
	if err := mock.Start(); err != nil {
		t.Fatalf("mock.Start failed: %v", err)
	}
	defer mock.Close()

	connA := dialAndRegisterMockDlink(t, mock.Addr())
	_, _ = sendGetBindAddr(t, connA, 31)
	_, _ = sendGetBindAddr(t, connA, 32)
	if snap := mock.Snapshot(); len(snap.Ports) != 1 || snap.Ports[0].Used != 2 || snap.Ports[0].Total != 2 {
		t.Fatalf("expected Snapshot().Ports Used=2/Total=2, got %+v", snap.Ports)
	}
	_ = connA.Close()

	// Wait until disconnect cleanup reclaims both ports.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if len(mock.AllocatedBindPorts()) == 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if ports := mock.AllocatedBindPorts(); len(ports) != 0 {
		t.Fatalf("expected 0 allocated ports after disconnect, got %v", ports)
	}

	connB := dialAndRegisterMockDlink(t, mock.Addr())
	defer connB.Close()
	_, b1 := sendGetBindAddr(t, connB, 33)
	_, b2 := sendGetBindAddr(t, connB, 34)
	if binary.BigEndian.Uint16(b1[18:20]) != 20000 || binary.BigEndian.Uint16(b2[18:20]) != 20001 {
		t.Fatalf("expected connB to reclaim 20000 and 20001, got %d, %d",
			binary.BigEndian.Uint16(b1[18:20]), binary.BigEndian.Uint16(b2[18:20]))
	}
}

func TestMockCSGServer_BindAddr_CorrIDLinkIDEchoAndFormatSwitch(t *testing.T) {
	mock := csgmock.NewMockCSGServer("127.0.0.1:0")
	if err := mock.SetBindAckFormat("short"); err != nil {
		t.Fatalf("SetBindAckFormat(short) failed: %v", err)
	}
	if err := mock.SetBindAckFormat("invalid"); err == nil {
		t.Fatal("expected error for invalid bind ack format")
	}
	if err := mock.SetBindAddrIP("not-an-ip"); err == nil {
		t.Fatal("expected error for invalid bind IP")
	}
	if err := mock.SetBindAddrRange(30000, 29000); err == nil {
		t.Fatal("expected error for begin > end")
	}
	if err := mock.SetBindProtocol(99); err == nil {
		t.Fatal("expected error for invalid bind protocol")
	}
	if err := mock.Start(); err != nil {
		t.Fatalf("mock.Start failed: %v", err)
	}
	defer mock.Close()

	conn := dialAndRegisterMockDlink(t, mock.Addr())
	defer conn.Close()

	reqFrame := csgdlink.Frame{
		Magic:   csgdlink.DlinkMagic,
		Type:    csgdlink.MsgTypeRequest,
		HeadLen: csgdlink.DlinkHeadLen,
		Size:    csgdlink.GetBindAddrReqLen,
		SubType: csgdlink.SubTypeGetBindAddr,
		CorrID:  0xCAFE1234,
		LinkID:  0x020A9999,
	}
	if err := csgdlink.WriteFrame(conn, reqFrame, make([]byte, csgdlink.GetBindAddrReqLen)); err != nil {
		t.Fatalf("WriteFrame GET_BIND_ADDR failed: %v", err)
	}
	ackGet, bodyGet, err := csgdlink.ReadFrame(conn)
	if err != nil {
		t.Fatalf("ReadFrame GET_BIND_ADDR_ACK failed: %v", err)
	}
	if ackGet.Type != csgdlink.MsgTypeReply || ackGet.SubType != csgdlink.SubTypeGetBindAddrAck ||
		ackGet.CorrID != 0xCAFE1234 || ackGet.LinkID != 0x020A9999 {
		t.Fatalf("GET_BIND_ADDR_ACK header mismatch: %+v", ackGet)
	}
	if len(bodyGet) != csgdlink.BindAckLenShort {
		t.Fatalf("expected 8B short ack, got %dB", len(bodyGet))
	}
	port := binary.BigEndian.Uint16(bodyGet[0:2])

	freeReq := reqFrame
	freeReq.SubType = csgdlink.SubTypeFreeBindAddr
	freeReq.CorrID = 0xCAFE1235
	freeBody := make([]byte, csgdlink.FreeBindAddrReqLen)
	binary.BigEndian.PutUint16(freeBody[0:2], port)
	if err := csgdlink.WriteFrame(conn, freeReq, freeBody); err != nil {
		t.Fatalf("WriteFrame FREE_BIND_ADDR failed: %v", err)
	}
	ackFree, _, err := csgdlink.ReadFrame(conn)
	if err != nil {
		t.Fatalf("ReadFrame FREE_BIND_ADDR_ACK failed: %v", err)
	}
	if ackFree.Type != csgdlink.MsgTypeReply || ackFree.SubType != csgdlink.SubTypeFreeBindAddrAck ||
		ackFree.CorrID != 0xCAFE1235 || ackFree.LinkID != 0x020A9999 {
		t.Fatalf("FREE_BIND_ADDR_ACK header mismatch: %+v", ackFree)
	}
}

func TestMockCSGServer_BindAddr_PreferredPortFallback(t *testing.T) {
	mock := csgmock.NewMockCSGServer("127.0.0.1:0")
	if err := mock.SetBindAddrRange(21000, 21005); err != nil {
		t.Fatalf("SetBindAddrRange failed: %v", err)
	}
	mock.SetPreferredBindPort(18888)
	if err := mock.Start(); err != nil {
		t.Fatalf("mock.Start failed: %v", err)
	}
	defer mock.Close()

	conn1 := dialAndRegisterMockDlink(t, mock.Addr())
	_, b1 := sendGetBindAddr(t, conn1, 1)
	if p1 := binary.BigEndian.Uint16(b1[18:20]); p1 != 18888 {
		t.Fatalf("expected preferred port 18888 first, got %d", p1)
	}
	// Second allocation must not collide and falls back to sequential pool cursor.
	_, b2 := sendGetBindAddr(t, conn1, 2)
	if p2 := binary.BigEndian.Uint16(b2[18:20]); p2 != 21000 {
		t.Fatalf("expected fallback sequential port 21000, got %d", p2)
	}
	_ = conn1.Close()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if len(mock.AllocatedBindPorts()) == 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	conn2 := dialAndRegisterMockDlink(t, mock.Addr())
	defer conn2.Close()
	_, b3 := sendGetBindAddr(t, conn2, 3)
	if p3 := binary.BigEndian.Uint16(b3[18:20]); p3 != 18888 {
		t.Fatalf("expected preferred port 18888 reclaimed and reused on new conn, got %d", p3)
	}
}

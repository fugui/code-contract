package replay

import (
	"context"
	"encoding/binary"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"code-contract/pkg/agentproto"
	"code-contract/pkg/crosrpc"
)

func TestFormatMockMissSummary(t *testing.T) {
	traces := []agentproto.MockTraceEvent{
		{ServiceName: "SyncControlService-SCMA_MAIN_M", Operation: "SCQueueActionA", IsMiss: false},
		{ServiceName: "ExceptionHandleService-ExceptionHandleService", Operation: "GetExceptionConfig", PeerAddr: "127.0.0.1:17208", IsMiss: true},
		{ServiceName: "ExceptionHandleService-ExceptionHandleService", Operation: "GetExceptionConfig", PeerAddr: "127.0.0.1:17208", IsMiss: true},
	}
	got := formatMockMissSummary(traces)
	wantSub := "命中 1 次; 未命中: ExceptionHandleService-ExceptionHandleService/GetExceptionConfig@127.0.0.1:17208 ×2"
	if got != wantSub {
		t.Fatalf("formatMockMissSummary() = %q, want %q", got, wantSub)
	}
	if empty := formatMockMissSummary([]agentproto.MockTraceEvent{{IsMiss: false}}); empty != "" {
		t.Fatalf("expected empty summary when no miss, got %q", empty)
	}
}

func TestExecuteWithMatcher_PopulatesMockMissErrorMessageAcrossBranches(t *testing.T) {
	// 构造带 Req 的入站帧，模拟 SUT 收到请求后回调 MockServer 触发 2 次 miss 并仍返回一个业务错误响应（gotRsp && hasMiss 分支）
	exec := NewReplayExecutor()
	mockPort, err := exec.EnsureMockListener()
	if err != nil {
		t.Fatalf("EnsureMockListener failed: %v", err)
	}
	defer exec.CloseMockListener()

	sutLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen sut failed: %v", err)
	}
	defer sutLn.Close()
	sutPort := uint16(sutLn.Addr().(*net.TCPAddr).Port)

	ehReq, _, err := crosrpc.BuildSynthesizedMockPairFrames("ExceptionHandleService-ExceptionHandleService", "GetExceptionConfig", []byte("ex1"), []byte("ok"), 0)
	if err != nil {
		t.Fatalf("BuildSynthesizedMockPairFrames ehReq failed: %v", err)
	}

	// SUT 协程：读取入站请求后，向 mockPort 发送两次 GetExceptionConfig，然后回包给 ReplayExecutor
	go func() {
		conn, aErr := sutLn.Accept()
		if aErr != nil {
			return
		}
		defer conn.Close()
		framer := crosrpc.NewStreamFramer(crosrpc.DefaultMaxCaptureBytes)
		buf := make([]byte, 8192)
		for {
			n, rErr := conn.Read(buf)
			if rErr != nil {
				return
			}
			frames, _ := framer.Feed(buf[:n])
			for _, f := range frames {
				if len(f.Data) >= 24 && f.Data[22] == crosrpc.MsgTypeReq {
					sno := binary.BigEndian.Uint64(f.Data[8:16])
					// 连 MockServer 触发两次 miss（使用短读超时防止阻塞）
					mConn, dErr := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(int(mockPort))))
					if dErr == nil {
						_, _ = mConn.Write(ehReq)
						_, _ = mConn.Write(ehReq)
						time.Sleep(30 * time.Millisecond)
						_ = mConn.Close()
					}
					_, rsp, _ := crosrpc.BuildSynthesizedMockPairFrames("WALService", "WALRequestPeriodicScanA", []byte("in"), []byte("err_rsp"), 0x7ec02)
					binary.BigEndian.PutUint64(rsp[8:16], sno)
					_, _ = conn.Write(rsp)
					return
				}
			}
		}
	}()

	inReq, _, err := crosrpc.BuildSynthesizedMockPairFrames("WALService", "WALRequestPeriodicScanA", []byte("in"), []byte("ok"), 0)
	if err != nil {
		t.Fatalf("BuildSynthesizedMockPairFrames inReq failed: %v", err)
	}

	res, err := exec.Execute(context.Background(), agentproto.ExecuteReplayReq{
		TaskID: 901,
		ProcessSpec: agentproto.ProcessMonitorSpec{
			ProcessID:  1,
			ListenIP:   "127.0.0.1",
			ListenPort: sutPort,
		},
		TimeoutMs: 1000,
		IngressItems: []agentproto.ReplayIngressItem{
			{RecordID: 55, RawReq: inReq},
		},
	})
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if res.Status != "MOCK_MISS" || len(res.Items) != 1 {
		t.Fatalf("expected MOCK_MISS with 1 item, got status=%s items=%d", res.Status, len(res.Items))
	}
	msg := res.Items[0].ErrorMessage
	if !strings.Contains(msg, "ExceptionHandleService-ExceptionHandleService/GetExceptionConfig") || !strings.Contains(msg, "×2") {
		t.Fatalf("expected ErrorMessage to contain miss service/op and ×2, got %q", msg)
	}
}

func TestExecuteWithMatcher_ZeroEgressTimeoutDiagnosticHint(t *testing.T) {
	inReq, _, err := crosrpc.BuildSynthesizedMockPairFrames("WALService", "WALGetResultPeriodicScanA", []byte("in"), []byte("ok"), 0)
	if err != nil {
		t.Fatalf("BuildSynthesizedMockPairFrames failed: %v", err)
	}

	// 子用例 1: SUT 收到请求后零下游 RPC 且不回包直至超时 -> 附加非武断诊断提示
	sutZeroLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen sutZero failed: %v", err)
	}
	defer sutZeroLn.Close()
	go func() {
		conn, aErr := sutZeroLn.Accept()
		if aErr != nil {
			return
		}
		defer conn.Close()
		buf := make([]byte, 4096)
		_, _ = conn.Read(buf)
		time.Sleep(400 * time.Millisecond)
	}()

	exec1 := NewReplayExecutor()
	res1, err := exec1.Execute(context.Background(), agentproto.ExecuteReplayReq{
		TaskID: 902,
		ProcessSpec: agentproto.ProcessMonitorSpec{
			ProcessID:  1,
			ListenIP:   "127.0.0.1",
			ListenPort: uint16(sutZeroLn.Addr().(*net.TCPAddr).Port),
		},
		TimeoutMs: 120,
		IngressItems: []agentproto.ReplayIngressItem{
			{RecordID: 350, RawReq: inReq},
		},
	})
	if err != nil {
		t.Fatalf("Execute zero egress failed: %v", err)
	}
	if res1.Status != "TIMEOUT" || len(res1.Items) != 1 || res1.Items[0].Status != "TIMEOUT" {
		t.Fatalf("expected TIMEOUT item, got status=%s items=%+v", res1.Status, res1.Items)
	}
	hintMsg := res1.Items[0].ErrorMessage
	if !strings.Contains(hintMsg, "期间未观测到下游 CROS RPC 出站调用") || !strings.Contains(hintMsg, "非 RPC 侧通道") {
		t.Fatalf("expected zero-egress timeout diagnostic hint, got %q", hintMsg)
	}

	// 子用例 2: SUT 发起一次命中 Mock 的下游 RPC 但上游仍阻塞超时 -> 不附加零出站提示
	exec2 := NewReplayExecutor()
	mockPort, err := exec2.EnsureMockListener()
	if err != nil {
		t.Fatalf("EnsureMockListener failed: %v", err)
	}
	defer exec2.CloseMockListener()

	scReq, scRsp, err := crosrpc.BuildSynthesizedMockPairFrames("SyncControlService-SCMA_MAIN_M", "SCQueueActionA", []byte("sc_in"), []byte("sc_ack"), 0)
	if err != nil {
		t.Fatalf("BuildSynthesizedMockPairFrames sc failed: %v", err)
	}
	sutHitLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen sutHit failed: %v", err)
	}
	defer sutHitLn.Close()
	go func() {
		conn, aErr := sutHitLn.Accept()
		if aErr != nil {
			return
		}
		defer conn.Close()
		buf := make([]byte, 4096)
		_, _ = conn.Read(buf)
		mConn, dErr := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(int(mockPort))))
		if dErr == nil {
			_, _ = mConn.Write(scReq)
			_ = mConn.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
			_, _ = mConn.Read(buf)
			_ = mConn.Close()
		}
		time.Sleep(400 * time.Millisecond)
	}()

	res2, err := exec2.Execute(context.Background(), agentproto.ExecuteReplayReq{
		TaskID: 903,
		ProcessSpec: agentproto.ProcessMonitorSpec{
			ProcessID:  1,
			ListenIP:   "127.0.0.1",
			ListenPort: uint16(sutHitLn.Addr().(*net.TCPAddr).Port),
		},
		TimeoutMs: 180,
		IngressItems: []agentproto.ReplayIngressItem{
			{RecordID: 351, RawReq: inReq},
		},
		ScopedEgressMocks: map[uint64][]agentproto.MockRuleDownstream{
			351: {
				{
					ReqPacket:  scReq,
					RspPackets: [][]byte{scRsp},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("Execute hit-then-timeout failed: %v", err)
	}
	if res2.Status != "TIMEOUT" || len(res2.Items) != 1 || res2.Items[0].Status != "TIMEOUT" {
		t.Fatalf("expected TIMEOUT item, got status=%s items=%+v", res2.Status, res2.Items)
	}
	if strings.Contains(res2.Items[0].ErrorMessage, "期间未观测到下游 CROS RPC 出站调用") {
		t.Fatalf("unexpected zero-egress hint when mock traces exist: %q", res2.Items[0].ErrorMessage)
	}
}

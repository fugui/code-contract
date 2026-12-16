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

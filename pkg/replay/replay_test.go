package replay

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net"
	"os/exec"
	"strings"
	"testing"
	"time"

	"code-contract/pkg/agentproto"
	"code-contract/pkg/crosrpc"
)

// helper to build a CROS RPC request frame
func buildTestReqPacket(sno uint64, service, operation string, reqType uint8, traceBuff [16]byte, sendTimestamp uint64, payload []byte) []byte {
	// HeadLen for V05 = 256
	headLen := uint16(256)
	bodyLen := uint32(headLen) + uint32(len(payload))
	totalLen := 24 + bodyLen

	buf := make([]byte, totalLen)
	// CommHead (24 bytes)
	copy(buf[0:7], []byte("CSE.TCP"))
	buf[7] = 1 // TransportTCP
	binary.BigEndian.PutUint64(buf[8:16], sno)
	binary.BigEndian.PutUint32(buf[16:20], bodyLen)
	binary.BigEndian.PutUint16(buf[20:22], headLen)
	buf[22] = crosrpc.MsgTypeReq
	buf[23] = 1 // IsPacked

	// ReqHead starting at offset 24
	reqSession := buf[24 : 24+headLen]
	binary.BigEndian.PutUint16(reqSession[0:2], 5)       // MsgStructVer
	binary.BigEndian.PutUint16(reqSession[2:4], headLen) // ReqHeadLen
	binary.BigEndian.PutUint32(reqSession[4:8], 100)     // Dst2ndAddrId
	copy(reqSession[8:72], []byte(service))
	copy(reqSession[72:136], []byte(operation))
	reqSession[136] = reqType
	reqSession[137] = 1 // SubjectType
	binary.BigEndian.PutUint16(reqSession[138:140], 1)
	binary.BigEndian.PutUint32(reqSession[140:144], 42) // SessionId
	copy(reqSession[144:160], traceBuff[:])

	// V05 fields: send timestamp at 248..256
	binary.BigEndian.PutUint64(reqSession[248:256], sendTimestamp)

	// Payload
	copy(buf[24+headLen:], payload)
	return buf
}

// helper to build a CROS RPC response frame
func buildTestRspPacket(sno uint64, msgType uint8, headLen uint16, service, operation string, rspMsgNo uint16, payload []byte) []byte {
	bodyLen := uint32(headLen) + uint32(len(payload))
	totalLen := 24 + bodyLen
	buf := make([]byte, totalLen)

	// CommHead
	copy(buf[0:7], []byte("CSE.TCP"))
	buf[7] = 1 // TransportTCP
	binary.BigEndian.PutUint64(buf[8:16], sno)
	binary.BigEndian.PutUint32(buf[16:20], bodyLen)
	binary.BigEndian.PutUint16(buf[20:22], headLen)
	buf[22] = msgType
	buf[23] = 1

	// RspHead starting at offset 24
	rspSession := buf[24 : 24+headLen]
	binary.BigEndian.PutUint16(rspSession[0:2], 1)
	binary.BigEndian.PutUint16(rspSession[2:4], headLen)

	layout, err := crosrpc.LookupRspLayout(int(headLen))
	if err == nil {
		copy(rspSession[layout.ServiceNameOffset:layout.ServiceNameOffset+len(service)], []byte(service))
		copy(rspSession[layout.OperationOffset:layout.OperationOffset+len(operation)], []byte(operation))
		binary.BigEndian.PutUint16(rspSession[layout.RspMsgNoOffset:layout.RspMsgNoOffset+2], rspMsgNo)
	}

	copy(buf[24+headLen:], payload)
	return buf
}

// helper to build a CROS RPC MNG frame
func buildTestMngPacket(sno uint64, msgType uint8, procName string, payload []byte) []byte {
	headLen := uint16(88)
	bodyLen := uint32(headLen) + uint32(len(payload))
	totalLen := 24 + bodyLen
	buf := make([]byte, totalLen)

	copy(buf[0:7], []byte("CSE.TCP"))
	buf[7] = 1
	binary.BigEndian.PutUint64(buf[8:16], sno)
	binary.BigEndian.PutUint32(buf[16:20], bodyLen)
	binary.BigEndian.PutUint16(buf[20:22], headLen)
	buf[22] = msgType
	buf[23] = 1

	mngSession := buf[24 : 24+headLen]
	copy(mngSession[8:72], []byte(procName))
	copy(buf[24+headLen:], payload)
	return buf
}

// TestHealResponseFramesV1ToV4AndMultiSeg 校验表驱动响应头自愈覆写
func TestHealResponseFramesV1ToV4AndMultiSeg(t *testing.T) {
	liveSNO := uint64(0x000000010009A2B3)
	var liveTrace [16]byte
	if _, err := rand.Read(liveTrace[:]); err != nil {
		t.Fatalf("rand.Read failed: %v", err)
	}
	liveTimestamp := uint64(time.Now().UnixNano())

	liveReq := buildTestReqPacket(liveSNO, "com.demo.PaymentService", "PayOrder", crosrpc.ReqTypeSync, liveTrace, liveTimestamp, []byte("req_payload_data"))

	// 测试各种应答会话头长度: V01 (156B), V02 (164B), V03 (188B), V04 (200B)
	testHeadLens := []uint16{156, 164, 188, 200}
	for _, hl := range testHeadLens {
		recordedSNO := uint64(9999)
		oldPayload := []byte("original_response_payload_12345")
		mockRsp := buildTestRspPacket(recordedSNO, crosrpc.MsgTypeRsp, hl, "old.service", "oldOp", 0, oldPayload)

		healed, err := HealSingleResponseFrame(liveReq, mockRsp)
		if err != nil {
			t.Fatalf("HealSingleResponseFrame failed for headLen %d: %v", hl, err)
		}

		// 1. 验证 SNO 被覆写为 liveSNO
		gotSNO := binary.BigEndian.Uint64(healed[8:16])
		if gotSNO != liveSNO {
			t.Errorf("headLen %d: expected SNO %x, got %x", hl, liveSNO, gotSNO)
		}

		// 2. 验证 TraceBuff 被覆写
		layout, err := crosrpc.LookupRspLayout(int(hl))
		if err != nil {
			t.Fatalf("LookupRspLayout failed: %v", err)
		}
		rspSession := healed[24 : 24+hl]
		gotTrace := rspSession[layout.TraceBuffOffset : layout.TraceBuffOffset+layout.TraceBuffLen]
		if !bytes.Equal(gotTrace, liveTrace[:]) {
			t.Errorf("headLen %d: TraceBuff was not healed correctly", hl)
		}

		// 3. 验证 ClientSendTime (V03/V04)
		if layout.ClientSendTimeOffset > 0 {
			gotTime := binary.BigEndian.Uint64(rspSession[layout.ClientSendTimeOffset : layout.ClientSendTimeOffset+8])
			if gotTime != liveTimestamp {
				t.Errorf("headLen %d: ClientSendTime expected %d, got %d", hl, liveTimestamp, gotTime)
			}
		}

		// 4. 验证服务名与方法名
		gotSvc := string(bytes.TrimRight(rspSession[layout.ServiceNameOffset:layout.ServiceNameOffset+crosrpc.ServiceNameMaxLen], "\x00"))
		if gotSvc != "com.demo.PaymentService" {
			t.Errorf("headLen %d: serviceName expected com.demo.PaymentService, got %s", hl, gotSvc)
		}
		gotOp := string(bytes.TrimRight(rspSession[layout.OperationOffset:layout.OperationOffset+crosrpc.OperationMaxLen], "\x00"))
		if gotOp != "PayOrder" {
			t.Errorf("headLen %d: operation expected PayOrder, got %s", hl, gotOp)
		}

		// 5. 验证 Payload 分毫不差
		gotPayload := healed[24+hl:]
		if !bytes.Equal(gotPayload, oldPayload) {
			t.Errorf("headLen %d: payload altered during heal! expected %s, got %s", hl, oldPayload, gotPayload)
		}
	}

	// 测试 3 段连续 RSP_SEG + RSP 分片应答
	seg0 := buildTestRspPacket(111, crosrpc.MsgTypeRspSeg, 200, "old.svc", "oldOp", 0, []byte("part_0"))
	seg1 := buildTestRspPacket(111, crosrpc.MsgTypeRspSeg, 200, "old.svc", "oldOp", 1, []byte("part_1"))
	seg2 := buildTestRspPacket(111, crosrpc.MsgTypeRsp, 200, "old.svc", "oldOp", 2, []byte("part_2"))

	healedList, err := HealResponseFrames(liveReq, [][]byte{seg0, seg1, seg2})
	if err != nil {
		t.Fatalf("HealResponseFrames multi-seg failed: %v", err)
	}
	if len(healedList) != 3 {
		t.Fatalf("expected 3 healed segments, got %d", len(healedList))
	}
	for i, healedSeg := range healedList {
		gotSNO := binary.BigEndian.Uint64(healedSeg[8:16])
		if gotSNO != liveSNO {
			t.Errorf("seg %d: expected SNO %x, got %x", i, liveSNO, gotSNO)
		}
	}

	// 验证携带 ExtendHead (CommHead.HeadLen = sessionHeadLen + 36B) 的报文也能正确按内嵌 usRspHeadLen 自愈
	reqWithExt := make([]byte, len(liveReq)+36)
	copy(reqWithExt[:24+256], liveReq[:24+256])
	binary.BigEndian.PutUint16(reqWithExt[20:22], 256+36)
	binary.BigEndian.PutUint32(reqWithExt[16:20], uint32(256+36+len("req_payload_data")))
	binary.BigEndian.PutUint16(reqWithExt[24+256:24+258], 32)
	reqWithExt[24+258] = crosrpc.ExtTypeTraceKey
	copy(reqWithExt[24+256+36:], []byte("req_payload_data"))

	baseRspV1 := buildTestRspPacket(777, crosrpc.MsgTypeRsp, 156, "old.svc", "oldOp", 0, []byte("ext_rsp"))
	rspWithExt := make([]byte, len(baseRspV1)+36)
	copy(rspWithExt[:24+156], baseRspV1[:24+156])
	binary.BigEndian.PutUint16(rspWithExt[20:22], 156+36)
	binary.BigEndian.PutUint32(rspWithExt[16:20], uint32(156+36+len("ext_rsp")))
	binary.BigEndian.PutUint16(rspWithExt[24+156:24+158], 32)
	rspWithExt[24+158] = crosrpc.ExtTypeTraceKey
	copy(rspWithExt[24+156+36:], []byte("ext_rsp"))

	healedExt, err := HealSingleResponseFrame(reqWithExt, rspWithExt)
	if err != nil {
		t.Fatalf("HealSingleResponseFrame with ExtendHead failed: %v", err)
	}
	if binary.BigEndian.Uint64(healedExt[8:16]) != liveSNO {
		t.Errorf("ExtendHead heal SNO mismatch")
	}
	if !bytes.Equal(healedExt[24+156+36:], []byte("ext_rsp")) {
		t.Errorf("ExtendHead heal altered payload: %q", string(healedExt[24+156+36:]))
	}
}

// TestScopedMockMatcherExactAndFallback 测试分层局部优先与兜底匹配
func TestScopedMockMatcherExactAndFallback(t *testing.T) {
	matcher := NewScopedMockMatcher()

	// 预置录制素材
	mockPayload1 := []byte("payload_for_user_1")
	mockRsp1 := buildTestRspPacket(101, crosrpc.MsgTypeRsp, 200, "com.demo.UserService", "GetUser", 0, []byte("rsp_user_1"))

	mockPayload2 := []byte("payload_for_user_2")
	mockRsp2 := buildTestRspPacket(102, crosrpc.MsgTypeRsp, 200, "com.demo.UserService", "GetUser", 0, []byte("rsp_user_2"))

	activeRecordID := uint64(5001)

	// 录入专属局部池
	matcher.AddScopedMock(activeRecordID, "com.demo.UserService", "GetUser", mockPayload1, [][]byte{mockRsp1})
	matcher.AddScopedMock(activeRecordID, "com.demo.UserService", "GetUser", mockPayload2, [][]byte{mockRsp2})

	// 录入全局兜底池
	globalRsp := buildTestRspPacket(999, crosrpc.MsgTypeRsp, 200, "com.demo.ConfigService", "GetConfig", 0, []byte("global_config"))
	matcher.AddGlobalFallback("com.demo.ConfigService", "GetConfig", []byte("req_config"), [][]byte{globalRsp})

	// 录入 MNG 消息
	mngRsp := buildTestMngPacket(888, crosrpc.MsgTypeMng, "proc_node", []byte("mng_rsp"))
	matcher.AddMngMock(crosrpc.MsgTypeMng, mngRsp)

	matcher.SetActiveRecordID(activeRecordID)

	// 1. 实时请求 1: 全新随机 SNO, Trace, Timestamp, 但 Payload 相同 -> SCOPED_HIT 精确命中
	liveReq1 := buildTestReqPacket(0x1234, "com.demo.UserService", "GetUser", crosrpc.ReqTypeSync, [16]byte{1, 2, 3}, 1000000, mockPayload1)
	res1, err := matcher.MatchAndHeal(liveReq1)
	if err != nil {
		t.Fatalf("res1 MatchAndHeal failed: %v", err)
	}
	if res1.Result != MatchHitScoped {
		t.Errorf("res1: expected MatchHitScoped, got %v", res1.Result)
	}
	if len(res1.ResponseFrames) != 1 {
		t.Fatalf("res1: expected 1 response frame, got %d", len(res1.ResponseFrames))
	}
	if binary.BigEndian.Uint64(res1.ResponseFrames[0][8:16]) != 0x1234 {
		t.Errorf("res1: SNO not healed")
	}

	// 2. 实时请求 2: Payload 携带动态随机数导致 Hash 未命中 -> 触发同接口顺序队列兜底
	randomPayload := []byte("payload_with_random_token_99999")
	liveReq2 := buildTestReqPacket(0x5678, "com.demo.UserService", "GetUser", crosrpc.ReqTypeSync, [16]byte{4, 5, 6}, 2000000, randomPayload)
	res2, err := matcher.MatchAndHeal(liveReq2)
	if err != nil {
		t.Fatalf("res2 MatchAndHeal failed: %v", err)
	}
	if res2.Result != MatchHitScopedSeq && res2.Result != MatchHitScoped {
		t.Errorf("res2: expected scoped fallback hit, got %v", res2.Result)
	}
	if len(res2.ResponseFrames) != 1 {
		t.Fatalf("res2: expected 1 response frame, got %d", len(res2.ResponseFrames))
	}
	if binary.BigEndian.Uint64(res2.ResponseFrames[0][8:16]) != 0x5678 {
		t.Errorf("res2: SNO not healed")
	}

	// 3. 实时请求 3: 下游多发起第 3 次未录制的调用 -> 产生 MOCK_MISS, 响应切片为空 (静默等待超时)
	liveReq3 := buildTestReqPacket(0x9999, "com.demo.UserService", "GetUser", crosrpc.ReqTypeSync, [16]byte{7, 8, 9}, 3000000, []byte("third_call"))
	res3, err := matcher.MatchAndHeal(liveReq3)
	if err != nil {
		t.Fatalf("res3 MatchAndHeal error: %v", err)
	}
	if res3.Result != MatchMiss {
		t.Errorf("res3: expected MatchMiss, got %v", res3.Result)
	}
	if len(res3.ResponseFrames) != 0 {
		t.Errorf("res3: MatchMiss must return 0 frames (silent timeout), got %d frames", len(res3.ResponseFrames))
	}
	if matcher.MockMissCount() != 1 {
		t.Errorf("expected 1 mock miss count, got %d", matcher.MockMissCount())
	}

	// 4. 发送 Oneway (ucReqType=3) -> 仅记录, 不回包
	liveReqOneway := buildTestReqPacket(0xAAAA, "com.demo.NotifyService", "SendNotice", crosrpc.ReqTypeOneway, [16]byte{}, 4000000, []byte("notice"))
	resOneway, err := matcher.MatchAndHeal(liveReqOneway)
	if err != nil {
		t.Fatalf("resOneway MatchAndHeal error: %v", err)
	}
	if resOneway.Result != MatchOneway {
		t.Errorf("resOneway: expected MatchOneway, got %v", resOneway.Result)
	}
	if len(resOneway.ResponseFrames) != 0 {
		t.Errorf("resOneway: must return 0 frames, got %d", len(resOneway.ResponseFrames))
	}

	// 5. 发送 MNG 消息 -> 同类原样回放并覆写 SNO
	liveMng := buildTestMngPacket(0xBBBB, crosrpc.MsgTypeMng, "proc_node", []byte("mng_req"))
	resMng, err := matcher.MatchAndHeal(liveMng)
	if err != nil {
		t.Fatalf("resMng MatchAndHeal error: %v", err)
	}
	if resMng.Result != MatchHitMng {
		t.Errorf("resMng: expected MatchHitMng, got %v", resMng.Result)
	}
	if len(resMng.ResponseFrames) != 1 {
		t.Fatalf("resMng: expected 1 response frame, got %d", len(resMng.ResponseFrames))
	}
	if binary.BigEndian.Uint64(resMng.ResponseFrames[0][8:16]) != 0xBBBB {
		t.Errorf("resMng: SNO not healed, expected 0xBBBB, got %x", binary.BigEndian.Uint64(resMng.ResponseFrames[0][8:16]))
	}
}

// TestReplayExecutorEndToEnd 测试 ReplayExecutor 真实注入与响应收集
func TestReplayExecutorEndToEnd(t *testing.T) {
	// 启动模拟目标服务
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to listen on 127.0.0.1: %v", err)
	}
	defer ln.Close()

	targetPort := uint16(ln.Addr().(*net.TCPAddr).Port)

	// 模拟目标服务应答逻辑
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				framer := crosrpc.NewStreamFramer(crosrpc.MaxPayloadLen)
				buf := make([]byte, 4096)
				for {
					n, err := c.Read(buf)
					if err != nil {
						return
					}
					frames, err := framer.Feed(buf[:n])
					if err != nil {
						continue
					}
					for _, f := range frames {
						if len(f.Data) >= 24 && f.Data[22] == crosrpc.MsgTypeReq {
							sno := binary.BigEndian.Uint64(f.Data[8:16])
							// 回写对应 SNO 的合法响应
							rsp := buildTestRspPacket(sno, crosrpc.MsgTypeRsp, 200, "com.demo.Test", "Op", 0, []byte("echo_ok"))
							_, _ = c.Write(rsp)
						}
					}
				}
			}(conn)
		}
	}()

	executor := NewReplayExecutor()
	reqPacket1 := buildTestReqPacket(1001, "com.demo.Test", "Op", crosrpc.ReqTypeSync, [16]byte{}, 0, []byte("req1"))
	reqPacket2 := buildTestReqPacket(1002, "com.demo.Test", "Op", crosrpc.ReqTypeSync, [16]byte{}, 0, []byte("req2"))

	execReq := agentproto.ExecuteReplayReq{
		TaskID: 9001,
		ProcessSpec: agentproto.ProcessMonitorSpec{
			ProcessID:  1,
			ListenPort: targetPort,
		},
		TimeoutMs:       2000,
		IngressRequests: [][]byte{reqPacket1, reqPacket2},
	}

	result, err := executor.Execute(context.Background(), execReq)
	if err != nil {
		t.Fatalf("executor.Execute failed: %v", err)
	}
	if result.Status != "PASS" {
		t.Errorf("expected status PASS, got %s, details: %s", result.Status, result.Details)
	}
	if result.TotalRequests != 2 || result.PassedRequests != 2 {
		t.Errorf("expected 2/2 passed, got %d/%d", result.PassedRequests, result.TotalRequests)
	}
}

// TestReplayExecutor_CollectsObservedEgressCalls_HitAndMiss 验证 Agent 零 .pb 实测出站边汇总回传与防腐依赖 (M17, F-27)
func TestReplayExecutor_CollectsObservedEgressCalls_HitAndMiss(t *testing.T) {
	// 1. 物理防腐依赖核验：断言 cmd/agent, pkg/replay 零 gorm、零 dynamicpb、零 protoregistry
	cmd := exec.Command("go", "list", "-deps", "./cmd/agent", "./pkg/replay")
	cmd.Dir = "../.." // code-contract root
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go list -deps 失败: %v, out: %s", err, string(out))
	}
	outStr := string(out)
	for _, forbidden := range []string{"gorm.io", "dynamicpb", "protoregistry"} {
		if strings.Contains(outStr, forbidden) {
			t.Fatalf("Agent 违反物理防腐红线，检测到非法依赖: %s", forbidden)
		}
	}

	executor := NewReplayExecutor()

	// 2. 启动模拟被测进程 (SUT): 接收重放入站请求后，主动向 MockPort 发起出站调用
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to listen on 127.0.0.1: %v", err)
	}
	defer ln.Close()
	targetPort := uint16(ln.Addr().(*net.TCPAddr).Port)

	go func() {
		for {
			conn, acceptErr := ln.Accept()
			if acceptErr != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				framer := crosrpc.NewStreamFramer(crosrpc.MaxPayloadLen)
				buf := make([]byte, 32768)
				for {
					n, rErr := c.Read(buf)
					if rErr != nil {
						return
					}
					frames, fErr := framer.Feed(buf[:n])
					if fErr != nil {
						continue
					}
					for _, f := range frames {
						if len(f.Data) >= 24 && f.Data[22] == crosrpc.MsgTypeReq {
							sno := binary.BigEndian.Uint64(f.Data[8:16])

							// 被测进程向 executor.MockPort 发送两次出站调用:
							// 1) 命中出站: com.demo.Payment:Pay
							// 2) 未命中出站: com.demo.FraudService:Check
							mockPort := executor.MockPort()
							if mockPort > 0 {
								mockConn, mErr := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", mockPort))
								if mErr == nil {
									hitReq := buildTestReqPacket(5001, "com.demo.Payment", "Pay", crosrpc.ReqTypeSync, [16]byte{}, 0, []byte("pay_payload"))
									_, _ = mockConn.Write(hitReq)

									// 等待并读取自愈应答
									rspBuf := make([]byte, 4096)
									_ = mockConn.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
									_, _ = mockConn.Read(rspBuf)

									// 发送第二笔未配置 Mock 的出站请求 (MOCK_MISS)
									missReq := buildTestReqPacket(5002, "com.demo.FraudService", "Check", crosrpc.ReqTypeSync, [16]byte{}, 0, []byte("fraud_check"))
									_, _ = mockConn.Write(missReq)
									time.Sleep(30 * time.Millisecond)
									_ = mockConn.Close()
								}
							}

							time.Sleep(30 * time.Millisecond)
							// 回写主入站应答
							rsp := buildTestRspPacket(sno, crosrpc.MsgTypeRsp, 200, "com.demo.OrderService", "CreateOrder", 0, []byte("order_created"))
							_, _ = c.Write(rsp)
						}
					}
				}
			}(conn)
		}
	}()

	ingressReq := buildTestReqPacket(1001, "com.demo.OrderService", "CreateOrder", crosrpc.ReqTypeSync, [16]byte{}, 0, []byte("create_order_data"))
	downstreamReq := buildTestReqPacket(5001, "com.demo.Payment", "Pay", crosrpc.ReqTypeSync, [16]byte{}, 0, []byte("pay_payload"))
	downstreamRsp := buildTestRspPacket(5001, crosrpc.MsgTypeRsp, 200, "com.demo.Payment", "Pay", 0, []byte("paid_ok"))

	execReq := agentproto.ExecuteReplayReq{
		TaskID: 9901,
		ProcessSpec: agentproto.ProcessMonitorSpec{
			ProcessID:  1,
			ListenPort: targetPort,
		},
		TimeoutMs: 3000,
		IngressItems: []agentproto.ReplayIngressItem{
			{
				RecordID: 101,
				RawReq:   ingressReq,
			},
		},
		ScopedEgressMocks: map[uint64][]agentproto.MockRuleDownstream{
			101: {
				{
					ReqPacket:  downstreamReq,
					RspPackets: [][]byte{downstreamRsp},
				},
			},
		},
	}

	result, err := executor.Execute(context.Background(), execReq)
	if err != nil {
		t.Fatalf("executor.Execute failed: %v", err)
	}

	if result.Status != "MOCK_MISS" {
		t.Errorf("expected result status MOCK_MISS, got %s", result.Status)
	}
	if result.MockHitCount < 1 {
		t.Errorf("expected MockHitCount >= 1, got %d", result.MockHitCount)
	}
	if result.MockMissCount < 1 {
		t.Errorf("expected MockMissCount >= 1, got %d", result.MockMissCount)
	}

	// 3. 断言 ObservedEgressCalls 包含命中与未命中调用
	if len(result.ObservedEgressCalls) == 0 {
		t.Fatalf("expected ObservedEgressCalls not empty")
	}

	var foundHit, foundMiss bool
	for _, call := range result.ObservedEgressCalls {
		if call.ServiceName == "com.demo.Payment" && call.Operation == "Pay" {
			foundHit = true
			if call.MatchStatus != "SCOPED_HIT" {
				t.Errorf("expected Payment:Pay match status SCOPED_HIT, got %s", call.MatchStatus)
			}
			if call.CallCount < 1 {
				t.Errorf("expected Payment:Pay call count >= 1, got %d", call.CallCount)
			}
		}
		if call.ServiceName == "com.demo.FraudService" && call.Operation == "Check" {
			foundMiss = true
			if call.MatchStatus != "MOCK_MISS" {
				t.Errorf("expected FraudService:Check match status MOCK_MISS, got %s", call.MatchStatus)
			}
			if call.CallCount < 1 {
				t.Errorf("expected FraudService:Check call count >= 1, got %d", call.CallCount)
			}
		}
	}

	if !foundHit {
		t.Errorf("expected to observe Payment:Pay in ObservedEgressCalls")
	}
	if !foundMiss {
		t.Errorf("expected to observe FraudService:Check in ObservedEgressCalls")
	}
}

func TestNormalizeFrameTransportForTCP_MeshToTCP_ImmutableOriginal(t *testing.T) {
	orig := buildTestReqPacket(1001, "com.demo.Test", "Op", crosrpc.ReqTypeSync, [16]byte{}, 0, []byte("mesh_req"))
	orig[7] = crosrpc.TransportMesh // 4

	normalized := NormalizeFrameTransportForTCP(orig)
	if normalized[7] != crosrpc.TransportTCP {
		t.Fatalf("expected normalized[7] == TransportTCP (1), got %d", normalized[7])
	}
	if orig[7] != crosrpc.TransportMesh {
		t.Fatalf("expected original[7] to remain immutable TransportMesh (4), got %d", orig[7])
	}

	// When already TCP, returns original slice without copying
	tcpPkt := buildTestReqPacket(1002, "com.demo.Test", "Op", crosrpc.ReqTypeSync, [16]byte{}, 0, []byte("tcp_req"))
	tcpPkt[7] = crosrpc.TransportTCP
	normTCP := NormalizeFrameTransportForTCP(tcpPkt)
	if &normTCP[0] != &tcpPkt[0] {
		t.Fatalf("expected same slice pointer for already-TCP frame")
	}
}

func TestHealResponseFrames_NormalizesMeshProtoToTCP(t *testing.T) {
	liveReq := buildTestReqPacket(0xCAFE, "com.demo.Test", "Op", crosrpc.ReqTypeSync, [16]byte{}, 0, []byte("live_req"))
	liveReq[7] = crosrpc.TransportTCP

	mockRsp := buildTestRspPacket(0x1111, crosrpc.MsgTypeRsp, 200, "com.demo.Test", "Op", 0, []byte("mock_rsp"))
	mockRsp[7] = crosrpc.TransportMesh // 4

	healedFrames, err := HealResponseFrames(liveReq, [][]byte{mockRsp})
	if err != nil {
		t.Fatalf("HealResponseFrames failed: %v", err)
	}
	if len(healedFrames) != 1 {
		t.Fatalf("expected 1 healed frame, got %d", len(healedFrames))
	}
	if healedFrames[0][7] != crosrpc.TransportTCP {
		t.Errorf("expected healedFrames[0][7] == TransportTCP (1), got %d", healedFrames[0][7])
	}
	if mockRsp[7] != crosrpc.TransportMesh {
		t.Errorf("expected original mockRsp[7] to remain TransportMesh (4), got %d", mockRsp[7])
	}
}

func TestReplayExecutor_MeshRecordedAssetReplayedOverTCP_Pass(t *testing.T) {
	// Spin up target TCP server that expects TransportTCP (1) on wire
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen failed: %v", err)
	}
	defer ln.Close()
	targetPort := uint16(ln.Addr().(*net.TCPAddr).Port)

	var receivedProto uint8
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		buf := make([]byte, 4096)
		n, err := conn.Read(buf)
		if err != nil {
			return
		}
		if n >= 24 {
			receivedProto = buf[7]
			sno := binary.BigEndian.Uint64(buf[8:16])
			rsp := buildTestRspPacket(sno, crosrpc.MsgTypeRsp, 200, "com.mesh.Echo", "EchoOp", 0, []byte("echo_mesh_ok"))
			_, _ = conn.Write(rsp)
		}
	}()

	executor := NewReplayExecutor()
	// Ingress request recorded with TransportMesh (4)
	meshReq := buildTestReqPacket(8888, "com.mesh.Echo", "EchoOp", crosrpc.ReqTypeSync, [16]byte{}, 0, []byte("mesh_body"))
	meshReq[7] = crosrpc.TransportMesh

	execReq := agentproto.ExecuteReplayReq{
		TaskID: 7777,
		ProcessSpec: agentproto.ProcessMonitorSpec{
			ProcessID:  10,
			ListenPort: targetPort,
		},
		TimeoutMs: 2000,
		IngressItems: []agentproto.ReplayIngressItem{
			{RecordID: 1, RawReq: meshReq},
		},
	}

	result, err := executor.Execute(context.Background(), execReq)
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if result.Status != "PASS" {
		t.Fatalf("expected status PASS, got %s, details: %s", result.Status, result.Details)
	}
	if result.PassedRequests != 1 {
		t.Fatalf("expected 1 passed request, got %d", result.PassedRequests)
	}
	if receivedProto != crosrpc.TransportTCP {
		t.Fatalf("target TCP server expected proto 1 (TCP), but received %d", receivedProto)
	}
	if meshReq[7] != crosrpc.TransportMesh {
		t.Fatalf("original meshReq asset was mutated, expected 4, got %d", meshReq[7])
	}
}

func TestReplayExecutor_StructuredItemsAndMockEvents_ADR31(t *testing.T) {
	dsLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen downstream failed: %v", err)
	}
	defer dsLn.Close()
	dsPort := uint16(dsLn.Addr().(*net.TCPAddr).Port)

	go func() {
		for {
			conn, cErr := dsLn.Accept()
			if cErr != nil {
				return
			}
			_ = conn.Close()
		}
	}()

	matcher := NewScopedMockMatcher()
	mockExec := NewReplayExecutor()

	// 构建一个支持 2 笔请求的业务服务端（第1笔命中下游 Mock 并正常回包；第2笔为 Oneway 请求）
	sutLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen sut failed: %v", err)
	}
	defer sutLn.Close()
	sutPort := uint16(sutLn.Addr().(*net.TCPAddr).Port)

	req1 := buildTestReqPacket(5001, "com.demo.OrderService", "Create", crosrpc.ReqTypeSync, [16]byte{1, 2, 3}, 1000, []byte("create_req_1"))
	req2 := buildTestReqPacket(5002, "com.demo.OrderService", "AuditLog", crosrpc.ReqTypeOneway, [16]byte{}, 2000, []byte("oneway_req"))

	egReq1 := buildTestReqPacket(6001, "com.demo.PayService", "Charge", crosrpc.ReqTypeSync, [16]byte{4, 5}, 1500, []byte("pay_req_1"))
	egRsp1 := buildTestRspPacket(6001, crosrpc.MsgTypeRsp, 200, "com.demo.PayService", "Charge", 1, []byte("pay_rsp_1"))
	if err := matcher.RegisterScopedDownstreamRule(101, agentproto.MockRuleDownstream{
		ReqPacket:  egReq1,
		RspPackets: [][]byte{egRsp1},
	}); err != nil {
		t.Fatalf("register scoped rule failed: %v", err)
	}

	// 启动测试服务端（先走 MockListener 验证一次 Hit，再回主应答）
	go func() {
		conn, aErr := sutLn.Accept()
		if aErr != nil {
			return
		}
		defer conn.Close()
		framer := crosrpc.NewStreamFramer(crosrpc.MaxPayloadLen)
		buf := make([]byte, 8192)
		for {
			n, rErr := conn.Read(buf)
			if rErr != nil {
				return
			}
			frames, fErr := framer.Feed(buf[:n])
			if fErr != nil {
				continue
			}
			for _, f := range frames {
				sno := binary.BigEndian.Uint64(f.Data[8:16])
				var reqType uint8
				if len(f.Data) > 24+136 {
					reqType = f.Data[24+136]
				}
				if reqType == crosrpc.ReqTypeOneway {
					continue
				}
				// Dial local MockPort and send egReq1 once
				mPort := mockExec.MockPort()
				if mPort > 0 {
					mConn, dErr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", mPort), time.Second)
					if dErr == nil {
						_, _ = mConn.Write(egReq1)
						mBuf := make([]byte, 4096)
						_ = mConn.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
						_, _ = mConn.Read(mBuf)
						_ = mConn.Close()
					}
				} else {
					_ = dsPort
				}
				rsp := buildTestRspPacket(sno, crosrpc.MsgTypeRsp, 200, "com.demo.OrderService", "Create", 1, []byte("order_created_ok"))
				_, _ = conn.Write(rsp)
			}
		}
	}()

	res, err := mockExec.ExecuteWithMatcher(context.Background(), agentproto.ExecuteReplayReq{
		TaskID: 9001,
		ProcessSpec: agentproto.ProcessMonitorSpec{
			ProcessID:  1,
			ListenPort: sutPort,
		},
		TimeoutMs: 2000,
		IngressItems: []agentproto.ReplayIngressItem{
			{RecordID: 101, RawReq: req1},
			{RecordID: 102, RawReq: req2},
		},
	}, matcher)
	if err != nil {
		t.Fatalf("ExecuteWithMatcher failed: %v", err)
	}
	if len(res.Items) != 2 {
		t.Fatalf("expected 2 structured items, got %d", len(res.Items))
	}
	if res.Items[0].RecordID != 101 || res.Items[0].SeqNo != 1 || res.Items[0].ServiceName != "com.demo.OrderService" || res.Items[0].Operation != "Create" {
		t.Fatalf("unexpected item[0] metadata: %+v", res.Items[0])
	}
	if res.Items[0].SNO != "5001" || res.Items[0].ActualRspHex == "" || res.Items[0].Status != "PASS" {
		t.Fatalf("unexpected item[0] execution output: %+v", res.Items[0])
	}
	if len(res.Items[0].MockTrace) != 1 || res.Items[0].MockTrace[0].HitKind != "EXACT_HASH" || res.Items[0].MockTrace[0].IsMiss {
		t.Fatalf("expected item[0] MockTrace with 1 EXACT_HASH hit, got %+v", res.Items[0].MockTrace)
	}
	if len(res.MockEvents) != 1 || res.MockEvents[0].RecordID != 101 {
		t.Fatalf("expected top-level MockEvents length 1 for record 101, got %+v", res.MockEvents)
	}
	if res.Items[1].RecordID != 102 || res.Items[1].SeqNo != 2 || res.Items[1].Status != "PASS" || res.Items[1].ActualRspHex != "" {
		t.Fatalf("expected oneway item[1] PASS without rsp hex, got %+v", res.Items[1])
	}
}

func TestReplayExecutor_MultiSegmentRspSegAggregation_ADR31(t *testing.T) {
	sutLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen sut failed: %v", err)
	}
	defer sutLn.Close()
	sutPort := uint16(sutLn.Addr().(*net.TCPAddr).Port)

	go func() {
		conn, aErr := sutLn.Accept()
		if aErr != nil {
			return
		}
		defer conn.Close()
		framer := crosrpc.NewStreamFramer(crosrpc.MaxPayloadLen)
		buf := make([]byte, 8192)
		for {
			n, rErr := conn.Read(buf)
			if rErr != nil {
				return
			}
			frames, fErr := framer.Feed(buf[:n])
			if fErr != nil {
				continue
			}
			for _, f := range frames {
				sno := binary.BigEndian.Uint64(f.Data[8:16])
				seg1 := buildTestRspPacket(sno, crosrpc.MsgTypeRspSeg, 200, "com.demo.OrderService", "BatchQuery", 1, []byte("chunk-1-"))
				seg2 := buildTestRspPacket(sno, crosrpc.MsgTypeRspSeg, 200, "com.demo.OrderService", "BatchQuery", 2, []byte("chunk-2-"))
				seg3 := buildTestRspPacket(sno, crosrpc.MsgTypeRsp, 200, "com.demo.OrderService", "BatchQuery", 3, []byte("chunk-3"))
				_, _ = conn.Write(seg1)
				_, _ = conn.Write(seg2)
				_, _ = conn.Write(seg3)
			}
		}
	}()

	req := buildTestReqPacket(6101, "com.demo.OrderService", "BatchQuery", crosrpc.ReqTypeSync, [16]byte{9, 8}, 1000, []byte("q"))
	exec := NewReplayExecutor()
	res, err := exec.Execute(context.Background(), agentproto.ExecuteReplayReq{
		TaskID:      9101,
		ProcessSpec: agentproto.ProcessMonitorSpec{ProcessID: 1, ListenPort: sutPort},
		TimeoutMs:   2000,
		IngressItems: []agentproto.ReplayIngressItem{
			{RecordID: 301, RawReq: req},
		},
	})
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if res.Status != "PASS" || res.PassedRequests != 1 || len(res.Items) != 1 {
		t.Fatalf("expected PASS with 1 item, got %+v", res)
	}
	if len(res.Items[0].ActualRspSegsHex) != 3 {
		t.Fatalf("expected 3 ActualRspSegsHex chunks, got %d (%+v)", len(res.Items[0].ActualRspSegsHex), res.Items[0].ActualRspSegsHex)
	}
	rawRsp, decErr := hex.DecodeString(res.Items[0].ActualRspHex)
	if decErr != nil {
		t.Fatalf("decode ActualRspHex failed: %v", decErr)
	}
	frames, splitErr := crosrpc.SplitFrames(rawRsp)
	if splitErr != nil || len(frames) != 3 {
		t.Fatalf("expected SplitFrames to yield 3 frames, got len=%d err=%v", len(frames), splitErr)
	}
}

func TestReplayExecutor_TimeoutAndEOFPerItemIsolationWithReconnect_ADR31(t *testing.T) {
	sutLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen sut failed: %v", err)
	}
	defer sutLn.Close()
	sutPort := uint16(sutLn.Addr().(*net.TCPAddr).Port)

	matcher := NewScopedMockMatcher()
	exec := NewReplayExecutor()

	egReq := buildTestReqPacket(7201, "com.demo.PayService", "Check", crosrpc.ReqTypeSync, [16]byte{}, 1000, []byte("check"))
	egRsp := buildTestRspPacket(7201, crosrpc.MsgTypeRsp, 200, "com.demo.PayService", "Check", 1, []byte("ok"))
	_ = matcher.RegisterScopedDownstreamRule(101, agentproto.MockRuleDownstream{
		ReqPacket:  egReq,
		RspPackets: [][]byte{egRsp},
	})

	req1 := buildTestReqPacket(7101, "com.demo.OrderService", "StepTimeout", crosrpc.ReqTypeSync, [16]byte{}, 1000, []byte("r1"))
	req2 := buildTestReqPacket(7102, "com.demo.OrderService", "StepEOF", crosrpc.ReqTypeSync, [16]byte{}, 1000, []byte("r2"))
	req3 := buildTestReqPacket(7103, "com.demo.OrderService", "StepPass", crosrpc.ReqTypeSync, [16]byte{}, 1000, []byte("r3"))

	// SUT 按连接序号/请求操作依次表现：
	// 第1条触发1次出站Mock调用后挂起不回包（触发150ms TIMEOUT）
	// 重连后第2条收到立即 Close()（触发 io.EOF -> ERROR）
	// 再重连后第3条正常返回 MsgTypeRsp（PASS）
	go func() {
		for {
			conn, aErr := sutLn.Accept()
			if aErr != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				framer := crosrpc.NewStreamFramer(crosrpc.MaxPayloadLen)
				buf := make([]byte, 8192)
				for {
					n, rErr := c.Read(buf)
					if rErr != nil {
						return
					}
					frames, fErr := framer.Feed(buf[:n])
					if fErr != nil {
						continue
					}
					for _, f := range frames {
						sno := binary.BigEndian.Uint64(f.Data[8:16])
						switch sno {
						case 7101:
							if mPort := exec.MockPort(); mPort > 0 {
								if mConn, dErr := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", mPort), time.Second); dErr == nil {
									_, _ = mConn.Write(egReq)
									mBuf := make([]byte, 4096)
									_ = mConn.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
									_, _ = mConn.Read(mBuf)
									_ = mConn.Close()
								}
							}
							time.Sleep(400 * time.Millisecond)
							return
						case 7102:
							_ = c.Close()
							return
						case 7103:
							rsp := buildTestRspPacket(sno, crosrpc.MsgTypeRsp, 200, "com.demo.OrderService", "StepPass", 1, []byte("ok_3"))
							_, _ = c.Write(rsp)
						}
					}
				}
			}(conn)
		}
	}()

	res, err := exec.ExecuteWithMatcher(context.Background(), agentproto.ExecuteReplayReq{
		TaskID:      9102,
		ProcessSpec: agentproto.ProcessMonitorSpec{ProcessID: 1, ListenPort: sutPort},
		TimeoutMs:   150,
		IngressItems: []agentproto.ReplayIngressItem{
			{RecordID: 101, RawReq: req1},
			{RecordID: 102, RawReq: req2},
			{RecordID: 103, RawReq: req3},
		},
	}, matcher)
	if err != nil {
		t.Fatalf("ExecuteWithMatcher failed: %v", err)
	}
	if res.Status != "ERROR" {
		t.Fatalf("expected overall status ERROR (ERROR > TIMEOUT > PASS), got %s (%s)", res.Status, res.Details)
	}
	if len(res.Items) != 3 {
		t.Fatalf("expected 3 per-item results without aborting batch, got %d: %+v", len(res.Items), res.Items)
	}
	if res.Items[0].Status != "TIMEOUT" {
		t.Fatalf("expected item[0] TIMEOUT, got %+v", res.Items[0])
	}
	if res.Items[1].Status != "ERROR" || res.Items[1].ErrorMessage == "" {
		t.Fatalf("expected item[1] ERROR with ErrorMessage, got %+v", res.Items[1])
	}
	if res.Items[2].Status != "PASS" || res.Items[2].ActualRspHex == "" {
		t.Fatalf("expected item[2] PASS with ActualRspHex after reconnect, got %+v", res.Items[2])
	}
	if res.PassedRequests != 1 {
		t.Fatalf("expected PassedRequests=1, got %d", res.PassedRequests)
	}
	if len(res.ObservedEgressCalls) == 0 {
		t.Fatalf("expected ObservedEgressCalls preserved despite item[0] timeout & item[1] EOF")
	}
}

func TestReplayExecutor_ADR37_ListenIPFallbackWildcardAndPureMeshGuard(t *testing.T) {
	// 1. 验证 FallbackHostIP 与 0.0.0.0 回落逻辑（非 loopback 拨号）
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen failed: %v", err)
	}
	defer ln.Close()
	port := uint16(ln.Addr().(*net.TCPAddr).Port)

	go func() {
		conn, aErr := ln.Accept()
		if aErr != nil {
			return
		}
		defer conn.Close()
		buf := make([]byte, 4096)
		n, rErr := conn.Read(buf)
		if rErr != nil || n < 24 {
			return
		}
		sno := binary.BigEndian.Uint64(buf[8:16])
		rsp := buildTestRspPacket(sno, crosrpc.MsgTypeRsp, 200, "BizService-BizService", "Echo", 1, []byte("ok"))
		_, _ = conn.Write(rsp)
	}()

	reqPkt := buildTestReqPacket(8101, "BizService-BizService", "Echo", crosrpc.ReqTypeSync, [16]byte{1}, 1000, []byte("hi"))
	exec := NewReplayExecutor()
	// 模拟 override 传入通配符 0.0.0.0:<port>，应回落到 FallbackHostIP(127.0.0.1) 而非拨 0.0.0.0
	exec.SetTargetDialOverride(net.JoinHostPort("0.0.0.0", fmt.Sprintf("%d", port)))
	res, err := exec.Execute(context.Background(), agentproto.ExecuteReplayReq{
		TaskID:         8101,
		FallbackHostIP: "127.0.0.1",
		ProcessSpec:    agentproto.ProcessMonitorSpec{ProcessID: 1, ListenIP: "0.0.0.0", ListenPort: port},
		TimeoutMs:      1000,
		IngressItems:   []agentproto.ReplayIngressItem{{RecordID: 1, RawReq: reqPkt}},
	})
	if err != nil || res.Status != "PASS" {
		t.Fatalf("expected PASS with 0.0.0.0 fallback, got res=%+v err=%v", res, err)
	}

	// 2. 验证纯 Mesh 在无动态 tcp override 时明确拦截并指向 K7 cros_tcpadapter
	meshExec := NewReplayExecutor()
	resMesh, err := meshExec.Execute(context.Background(), agentproto.ExecuteReplayReq{
		TaskID: 8102,
		ProcessSpec: agentproto.ProcessMonitorSpec{
			ProcessID:  1,
			ListenPort: port,
			Transports: []string{"MESH"},
		},
		TimeoutMs:    500,
		IngressItems: []agentproto.ReplayIngressItem{{RecordID: 2, RawReq: reqPkt}},
	})
	if err != nil {
		t.Fatalf("Execute unexpected error: %v", err)
	}
	if resMesh.Status != "ERROR" || !strings.Contains(resMesh.Details, agentproto.ErrCodeCSGDataPlaneMeshUnsupported) || !strings.Contains(resMesh.Details, "cros_tcpadapter") {
		t.Fatalf("expected pure mesh rejection pointing to cros_tcpadapter, got status=%s details=%s", resMesh.Status, resMesh.Details)
	}
}

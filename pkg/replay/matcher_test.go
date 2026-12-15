package replay

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"os/exec"
	"strings"
	"testing"

	"code-contract/pkg/agentproto"
	"code-contract/pkg/crosrpc"
)

// TestScopedMockMatcher_DstTagIsolation 验证多实现契约下同一接口在不同目的端点 (DstTag) 之间精确隔离绝不串用 (ADR-16, M20)
func TestScopedMockMatcher_DstTagIsolation(t *testing.T) {
	matcher := NewScopedMockMatcher()
	matcher.SetActiveRecordID(100)

	// 设置网络端点到进程 DstTag 映射
	matcher.SetEndpointTags(map[string]string{
		"10.0.0.2:9001": "proc_b",
		"10.0.0.3:9001": "proc_c",
	})

	traceBuff := [16]byte{1, 2, 3}
	reqB := buildTestReqPacket(1, "demo.v1.OrderProcessor", "ProcessOrder", crosrpc.ReqTypeSync, traceBuff, 1000, []byte(`{"order_id":"001"}`))
	rspB := buildTestRspPacket(1, crosrpc.MsgTypeRsp, 156, "demo.v1.OrderProcessor", "ProcessOrder", 0, []byte("from_B"))

	reqC := buildTestReqPacket(2, "demo.v1.OrderProcessor", "ProcessOrder", crosrpc.ReqTypeSync, traceBuff, 1000, []byte(`{"order_id":"001"}`))
	rspC := buildTestRspPacket(2, crosrpc.MsgTypeRsp, 156, "demo.v1.OrderProcessor", "ProcessOrder", 0, []byte("from_C"))

	// 为同一入站 recordID=100 登记两个不同 DstTag 的 Mock
	err := matcher.RegisterScopedDownstreamRule(100, agentproto.MockRuleDownstream{
		ReqPacket:  reqB,
		RspPackets: [][]byte{rspB},
		DstTag:     "proc_b",
	})
	if err != nil {
		t.Fatalf("RegisterScopedDownstreamRule for proc_b failed: %v", err)
	}

	err = matcher.RegisterScopedDownstreamRule(100, agentproto.MockRuleDownstream{
		ReqPacket:  reqC,
		RspPackets: [][]byte{rspC},
		DstTag:     "proc_c",
	})
	if err != nil {
		t.Fatalf("RegisterScopedDownstreamRule for proc_c failed: %v", err)
	}

	// 1. 发往 10.0.0.2:9001 (ProcB) -> 必须精准命中 proc_b 并返回 from_B
	liveReqB := buildTestReqPacket(991, "demo.v1.OrderProcessor", "ProcessOrder", crosrpc.ReqTypeSync, traceBuff, 2000, []byte(`{"order_id":"001"}`))
	resB, err := matcher.MatchAndHealWithDst(liveReqB, "10.0.0.2:9001")
	if err != nil {
		t.Fatalf("MatchAndHealWithDst for ProcB failed: %v", err)
	}
	if resB.Result != MatchHitScoped {
		t.Fatalf("expected MatchHitScoped, got %v", resB.Result)
	}
	if len(resB.ResponseFrames) != 1 {
		t.Fatalf("expected 1 response frame, got %d", len(resB.ResponseFrames))
	}
	if !bytes.Contains(resB.ResponseFrames[0], []byte("from_B")) {
		t.Errorf("expected response containing 'from_B', got: %s", string(resB.ResponseFrames[0]))
	}

	// 2. 发往 10.0.0.3:9001 (ProcC) -> 必须精准命中 proc_c 并返回 from_C
	liveReqC := buildTestReqPacket(992, "demo.v1.OrderProcessor", "ProcessOrder", crosrpc.ReqTypeSync, traceBuff, 2000, []byte(`{"order_id":"001"}`))
	resC, err := matcher.MatchAndHealWithDst(liveReqC, "10.0.0.3:9001")
	if err != nil {
		t.Fatalf("MatchAndHealWithDst for ProcC failed: %v", err)
	}
	if resC.Result != MatchHitScoped {
		t.Fatalf("expected MatchHitScoped, got %v", resC.Result)
	}
	if len(resC.ResponseFrames) != 1 {
		t.Fatalf("expected 1 response frame, got %d", len(resC.ResponseFrames))
	}
	if !bytes.Contains(resC.ResponseFrames[0], []byte("from_C")) {
		t.Errorf("expected response containing 'from_C', got: %s", string(resC.ResponseFrames[0]))
	}

	// 3. 发往 10.0.0.4:9001 (未登记进程) -> 必须返回 MOCK_MISS，0 字节响应，绝不串用
	liveReqD := buildTestReqPacket(993, "demo.v1.OrderProcessor", "ProcessOrder", crosrpc.ReqTypeSync, traceBuff, 2000, []byte(`{"order_id":"001"}`))
	resD, err := matcher.MatchAndHealWithDst(liveReqD, "10.0.0.4:9001")
	if err != nil {
		t.Fatalf("MatchAndHealWithDst for ProcD failed: %v", err)
	}
	if resD.Result != MatchMiss {
		t.Errorf("expected MatchMiss for unregistered destination, got %v", resD.Result)
	}
	if len(resD.ResponseFrames) != 0 {
		t.Errorf("expected 0 response frames on MOCK_MISS, got %d", len(resD.ResponseFrames))
	}

	// 4. 若将某端口显式登记为 PUB_STUB 本地 Stub 端点（如 127.0.0.1:18999），允许回退命中带 DstTag 的规则
	matcher.RegisterScopedDownstreamRule(101, agentproto.MockRuleDownstream{
		ReqPacket:  reqB,
		RspPackets: [][]byte{rspB},
		DstTag:     "proc_b",
	})
	matcher.SetActiveRecordID(101)
	if missCheck, err := matcher.MatchAndHealWithDst(liveReqD, "10.0.0.4:9001"); err != nil || missCheck.Result != MatchMiss {
		t.Fatalf("expected unregistered 10.0.0.4:9001 to stay MatchMiss, got %+v err=%v", missCheck, err)
	}
	matcher.AddStubEndpoint("127.0.0.1:18999")
	liveReqStub := buildTestReqPacket(994, "demo.v1.OrderProcessor", "ProcessOrder", crosrpc.ReqTypeSync, traceBuff, 2000, []byte(`{"order_id":"001"}`))
	resStub, err := matcher.MatchAndHealWithDst(liveReqStub, "127.0.0.1:18999")
	if err != nil {
		t.Fatalf("MatchAndHealWithDst for Stub failed: %v", err)
	}
	if resStub.Result != MatchHitScoped {
		t.Errorf("expected stub endpoint to match tagged rule (MatchHitScoped), got %v", resStub.Result)
	}
}

// TestScopedMockMatcher_DstTagFallbackToUntagged 验证未携带 DstTag 的存量独占 Mock 规则平滑回退，保持向后兼容 (M20)
func TestScopedMockMatcher_DstTagFallbackToUntagged(t *testing.T) {
	matcher := NewScopedMockMatcher()
	matcher.SetActiveRecordID(200)

	matcher.SetEndpointTags(map[string]string{
		"10.0.0.2:9001": "proc_b",
		"10.0.0.3:9001": "proc_c",
	})

	traceBuff := [16]byte{1, 2, 3}
	reqLegacy := buildTestReqPacket(1, "demo.v1.LegacyService", "DoLegacy", crosrpc.ReqTypeSync, traceBuff, 1000, []byte(`{"k":"v"}`))
	rspLegacy := buildTestRspPacket(1, crosrpc.MsgTypeRsp, 156, "demo.v1.LegacyService", "DoLegacy", 0, []byte("from_legacy"))

	// 录入存量无标签 Mock (DstTag == "")
	err := matcher.RegisterScopedDownstreamRule(200, agentproto.MockRuleDownstream{
		ReqPacket:  reqLegacy,
		RspPackets: [][]byte{rspLegacy},
		DstTag:     "",
	})
	if err != nil {
		t.Fatalf("RegisterScopedDownstreamRule failed: %v", err)
	}

	// 请求打向带 DstTag 映射的端点 10.0.0.2:9001 -> 自动回退匹配到无标签规则
	liveReq := buildTestReqPacket(881, "demo.v1.LegacyService", "DoLegacy", crosrpc.ReqTypeSync, traceBuff, 2000, []byte(`{"k":"v"}`))
	res, err := matcher.MatchAndHealWithDst(liveReq, "10.0.0.2:9001")
	if err != nil {
		t.Fatalf("MatchAndHealWithDst failed: %v", err)
	}
	if res.Result != MatchHitScoped {
		t.Fatalf("expected MatchHitScoped, got %v", res.Result)
	}
	if !bytes.Contains(res.ResponseFrames[0], []byte("from_legacy")) {
		t.Errorf("expected response containing 'from_legacy', got: %s", string(res.ResponseFrames[0]))
	}
}

// TestAgentBinaryZeroDBAndZeroPBDependency 验证数据面 Agent 及其依赖库零数据库、零 dynamicpb 物理防腐红线 (AC-M20-02)
func TestAgentBinaryZeroDBAndZeroPBDependency(t *testing.T) {
	cmd := exec.Command("go", "list", "-deps", "./cmd/agent", "./pkg/crosrpc", "./pkg/agentproto", "./pkg/ebpf", "./pkg/replay")
	cmd.Dir = "../.." // code-contract root
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go list -deps failed: %v, out: %s", err, string(out))
	}

	forbiddenKeywords := []string{
		"gorm.io",
		"pgx",
		"dynamicpb",
		"protoregistry",
		"code-contract/internal/server",
		"code-contract/models",
	}

	lines := strings.Split(string(out), "\n")
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		for _, kw := range forbiddenKeywords {
			if strings.Contains(trimmed, kw) {
				t.Errorf("Agent component forbidden dependency detected: %s (matched rule: %s)", trimmed, kw)
			}
		}
	}
}

func TestScopedMockMatcher_StrictMockMatch_BlocksSeqAndGlobalFallback(t *testing.T) {
	matcher := NewScopedMockMatcher()
	matcher.SetActiveRecordID(501)
	matcher.SetRecordStrictMatch(501, true)

	traceBuff := [16]byte{9, 8, 7}
	scopedReq := buildTestReqPacket(1, "dophi.stock.StockService", "Deduct", crosrpc.ReqTypeSync, traceBuff, 1000, []byte(`{"qty":1}`))
	scopedRsp := buildTestRspPacket(1, crosrpc.MsgTypeRsp, 156, "dophi.stock.StockService", "Deduct", 0, []byte("scoped-ok"))
	if err := matcher.RegisterScopedDownstreamRule(501, agentproto.MockRuleDownstream{
		ReqPacket:  scopedReq,
		RspPackets: [][]byte{scopedRsp},
	}); err != nil {
		t.Fatalf("RegisterScopedDownstreamRule failed: %v", err)
	}

	globalReq := buildTestReqPacket(2, "dophi.stock.StockService", "Deduct", crosrpc.ReqTypeSync, traceBuff, 1000, []byte(`{"qty":99}`))
	globalRsp := buildTestRspPacket(2, crosrpc.MsgTypeRsp, 156, "dophi.stock.StockService", "Deduct", 0, []byte("global-rsp"))
	if err := matcher.RegisterGlobalFallbackRule(agentproto.MockRuleDownstream{
		ReqPacket:  globalReq,
		RspPackets: [][]byte{globalRsp},
	}); err != nil {
		t.Fatalf("RegisterGlobalFallbackRule failed: %v", err)
	}

	// 1. Live request with exact payload {"qty":1} -> MatchHitScoped
	exactLive := buildTestReqPacket(10, "dophi.stock.StockService", "Deduct", crosrpc.ReqTypeSync, traceBuff, 2000, []byte(`{"qty":1}`))
	resExact, err := matcher.MatchAndHealWithDst(exactLive, "")
	if err != nil || resExact.Result != MatchHitScoped {
		t.Fatalf("expected MatchHitScoped for exact payload, got res=%+v err=%v", resExact, err)
	}

	// 2. Re-register exact rule under record 502 (strict=true), live request with {"qty":99} ->
	// must NOT hit seqQueue OR globalFallback, must return MatchMiss!
	matcher.SetActiveRecordID(502)
	matcher.SetRecordStrictMatch(502, true)
	if err := matcher.RegisterScopedDownstreamRule(502, agentproto.MockRuleDownstream{
		ReqPacket:  scopedReq,
		RspPackets: [][]byte{scopedRsp},
	}); err != nil {
		t.Fatalf("RegisterScopedDownstreamRule 502 failed: %v", err)
	}

	missLive := buildTestReqPacket(11, "dophi.stock.StockService", "Deduct", crosrpc.ReqTypeSync, traceBuff, 2000, []byte(`{"qty":99}`))
	resMiss, err := matcher.MatchAndHealWithDst(missLive, "")
	if err != nil || resMiss.Result != MatchMiss {
		t.Fatalf("expected MatchMiss under StrictMockMatch=true even when seqQueue & globalFallback have entries, got res=%+v err=%v", resMiss, err)
	}

	// 3. Compare with record 503 (strict=false) -> falls back to seqQueue as before
	matcher.SetActiveRecordID(503)
	matcher.SetRecordStrictMatch(503, false)
	if err := matcher.RegisterScopedDownstreamRule(503, agentproto.MockRuleDownstream{
		ReqPacket:  scopedReq,
		RspPackets: [][]byte{scopedRsp},
	}); err != nil {
		t.Fatalf("RegisterScopedDownstreamRule 503 failed: %v", err)
	}
	resSeq, err := matcher.MatchAndHealWithDst(missLive, "")
	if err != nil || resSeq.Result != MatchHitScopedSeq {
		t.Fatalf("expected MatchHitScopedSeq when StrictMockMatch=false, got res=%+v err=%v", resSeq, err)
	}
}

func TestScopedMockMatcher_DirtyNulAndGarbageInFixedBuffer(t *testing.T) {
	dirtySvcBytes := []byte("SyncControlService-SCMA_MAIN_M\x0027:50.03429216] [EVENT] [wal] [20")
	dirtyOpBytes := []byte("SCQueueActionA\x00clofData.cpp:1054] \xff\xfe[100] [7f2fa5a53f88")

	injectDirtyHeader := func(pkt []byte) {
		// 先填满非零脏字节，再写入带 NUL 尾巴的值，模拟 C++ 未清零栈/堆内存
		for i := 24 + 8; i < 24+136; i++ {
			pkt[i] = 0xAA
		}
		copy(pkt[24+8:24+72], dirtySvcBytes)
		copy(pkt[24+72:24+136], dirtyOpBytes)
	}

	traceBuff := [16]byte{1, 2, 3, 4}
	payload := []byte(`{"tick":1}`)

	// 1. 干净 Mock 规则入池后，携带 NUL+脏尾巴的实时帧必须仍能命中（不能被脏串击穿为 MOCK_MISS）
	matcher := NewScopedMockMatcher()
	matcher.SetActiveRecordID(10)
	cleanReq := buildTestReqPacket(1, "SyncControlService-SCMA_MAIN_M", "SCQueueActionA", crosrpc.ReqTypeSync, traceBuff, 1000, payload)
	cleanRsp := buildTestRspPacket(1, crosrpc.MsgTypeRsp, 156, "SyncControlService-SCMA_MAIN_M", "SCQueueActionA", 0, []byte("ok-rsp"))
	if err := matcher.RegisterScopedDownstreamRule(10, agentproto.MockRuleDownstream{
		ReqPacket:  cleanReq,
		RspPackets: [][]byte{cleanRsp},
	}); err != nil {
		t.Fatalf("RegisterScopedDownstreamRule failed: %v", err)
	}

	liveDirtyHit := buildTestReqPacket(101, "", "", crosrpc.ReqTypeSync, traceBuff, 2000, payload)
	injectDirtyHeader(liveDirtyHit)

	hitRes, err := matcher.MatchAndHealWithDst(liveDirtyHit, "10.29.92.80:17239")
	if err != nil {
		t.Fatalf("MatchAndHealWithDst hit failed: %v", err)
	}
	if hitRes.Result != MatchHitScoped {
		t.Fatalf("expected MatchHitScoped despite dirty tail after NUL, got %s", hitRes.Result)
	}
	if hitRes.ServiceName != "SyncControlService-SCMA_MAIN_M" || hitRes.Operation != "SCQueueActionA" {
		t.Fatalf("unexpected cleaned names: svc=%q op=%q", hitRes.ServiceName, hitRes.Operation)
	}

	// 2. 未命中分支 (MOCK_MISS) 产出的 MockEvents / ObservedEgressCalls / MissRecords 不得包含 \x00 或 \u0000
	liveDirtyMiss := buildTestReqPacket(102, "", "", crosrpc.ReqTypeSync, traceBuff, 3000, []byte(`{"tick":2}`))
	injectDirtyHeader(liveDirtyMiss)
	missRes, err := matcher.MatchAndHealWithDst(liveDirtyMiss, "10.29.92.80:17239")
	if err != nil || missRes.Result != MatchMiss {
		t.Fatalf("expected MatchMiss, got res=%+v err=%v", missRes, err)
	}
	if missRes.ServiceName != "SyncControlService-SCMA_MAIN_M" || missRes.Operation != "SCQueueActionA" {
		t.Fatalf("unexpected miss names: svc=%q op=%q", missRes.ServiceName, missRes.Operation)
	}

	// 3. Oneway 帧也必须截断至首个 NUL
	liveDirtyOneway := buildTestReqPacket(103, "", "", crosrpc.ReqTypeOneway, traceBuff, 4000, []byte(`{"oneway":true}`))
	injectDirtyHeader(liveDirtyOneway)
	owRes, err := matcher.MatchAndHealWithDst(liveDirtyOneway, "10.29.92.80:17239")
	if err != nil || owRes.Result != MatchOneway {
		t.Fatalf("expected MatchOneway, got res=%+v err=%v", owRes, err)
	}
	if owRes.ServiceName != "SyncControlService-SCMA_MAIN_M" || owRes.Operation != "SCQueueActionA" {
		t.Fatalf("unexpected oneway names: svc=%q op=%q", owRes.ServiceName, owRes.Operation)
	}

	// 4. 最小构造帧（非标准魔术字，触发 ParsePacket 回退分支）同样不得保留 NUL 脏尾巴
	minDirty := make([]byte, len(liveDirtyMiss))
	copy(minDirty, liveDirtyMiss)
	copy(minDirty[0:7], []byte("BADMAGI"))
	binary.BigEndian.PutUint16(minDirty[20:22], 256)
	minRes, err := matcher.MatchAndHealWithDst(minDirty, "10.29.92.80:17239")
	if err != nil || minRes.Result != MatchMiss {
		t.Fatalf("expected MatchMiss on fallback frame, got res=%+v err=%v", minRes, err)
	}
	if minRes.ServiceName != "SyncControlService-SCMA_MAIN_M" || minRes.Operation != "SCQueueActionA" {
		t.Fatalf("fallback path kept dirty tail: svc=%q op=%q", minRes.ServiceName, minRes.Operation)
	}

	eventsJSON, _ := json.Marshal(matcher.MockEvents())
	observedJSON, _ := json.Marshal(matcher.ObservedEgressCalls())
	missJSON, _ := json.Marshal(matcher.MissRecords())
	for label, raw := range map[string][]byte{
		"mock_events":           eventsJSON,
		"observed_egress_calls": observedJSON,
		"miss_records":          missJSON,
	} {
		s := string(raw)
		if strings.Contains(s, `\u0000`) || strings.ContainsRune(s, 0) {
			t.Fatalf("%s JSON contains NUL escape: %s", label, s)
		}
		if strings.Contains(s, "clofData.cpp") || strings.Contains(s, "27:50.03429216") {
			t.Fatalf("%s JSON leaked dirty buffer tail: %s", label, s)
		}
	}
}

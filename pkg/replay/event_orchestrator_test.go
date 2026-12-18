package replay

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"sync"
	"testing"
	"time"

	"code-contract/pkg/agentproto"
	"code-contract/pkg/crosrpc"
)

func buildTestActionResult16B(actionID int32) []byte {
	b := make([]byte, 16)
	binary.LittleEndian.PutUint32(b[8:12], uint32(actionID))
	return b
}

func buildTestGetActionResultReq(t *testing.T, sno uint64, actionID int32) []byte {
	t.Helper()
	var protoPayload []byte
	protoPayload = append(protoPayload, 0x08) // field 1: actionId
	protoPayload = binary.AppendUvarint(protoPayload, uint64(actionID))
	req, _, err := crosrpc.BuildSynthesizedMockPairFrames("SyncControlService-SC", "SCGetActionResultA", protoPayload, []byte("ok"), sno)
	if err != nil {
		t.Fatalf("BuildSynthesizedMockPairFrames req failed: %v", err)
	}
	return req
}

func buildTestGetActionResultPair(t *testing.T, actionID int32) ([]byte, []byte) {
	t.Helper()
	var protoPayload []byte
	protoPayload = append(protoPayload, 0x08)
	protoPayload = binary.AppendUvarint(protoPayload, uint64(actionID))
	req, rsp, err := crosrpc.BuildSynthesizedMockPairFrames("SyncControlService-SC", "SCGetActionResultA", protoPayload, []byte("ok"), 0)
	if err != nil {
		t.Fatalf("BuildSynthesizedMockPairFrames pair failed: %v", err)
	}
	return req, rsp
}

func TestWaitWindowCalculation(t *testing.T) {
	if got := EventConsumptionWaitWindow(30 * time.Second); got != 2*time.Second {
		t.Fatalf("wait window(30s) = %v, want 2s", got)
	}
	if got := EventConsumptionWaitWindow(3 * time.Second); got != 1*time.Second {
		t.Fatalf("wait window(3s) = %v, want 1s", got)
	}
}

func TestReplayExecutor_EventInjection_CausalAnchor_ConsumeAndRetry(t *testing.T) {
	req343, rsp343, err := crosrpc.BuildSynthesizedMockPairFrames("WALService", "WALRequestPeriodicScanA", []byte("req343"), []byte("rsp343"), 343)
	if err != nil {
		t.Fatalf("build 343 failed: %v", err)
	}
	req350, rsp350, err := crosrpc.BuildSynthesizedMockPairFrames("WALService", "WALGetResultPeriodicScanA", []byte("req350"), []byte("rsp350"), 350)
	if err != nil {
		t.Fatalf("build 350 failed: %v", err)
	}
	mockGetReq, mockGetRsp := buildTestGetActionResultPair(t, 1000113)

	// 场景 1: 正常因果锚定 -> item 343 完成后且 SetActiveRecordID(350) 后注入 -> WAL 回调 SCGetActionResultA (SCOPED_HIT) -> consumed (1 次) -> PASS
	t.Run("HappyPath_AnchoredAfterPreconditionAndSetActiveRecordID", func(t *testing.T) {
		exec := NewReplayExecutor()
		mockPort, err := exec.EnsureMockListener()
		if err != nil {
			t.Fatalf("EnsureMockListener failed: %v", err)
		}

		// 启动模拟 SUT (WAL) TCP 服务端
		sutLn, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen SUT failed: %v", err)
		}
		defer sutLn.Close()

		eventArrived := make(chan int32, 4)
		var mu sync.Mutex
		var timeline []string

		exec.SetEventInjector(func(ctx context.Context, plan agentproto.EventInjectionPlan, payload []byte, attempt int) (uint64, uint32, error) {
			mu.Lock()
			timeline = append(timeline, "inject")
			mu.Unlock()
			aid := int32(binary.LittleEndian.Uint32(payload[8:12]))
			eventArrived <- aid
			return 0x9999, 1006, nil
		})

		go func() {
			conn, aErr := sutLn.Accept()
			if aErr != nil {
				return
			}
			defer conn.Close()
			framer := crosrpc.NewStreamFramer(crosrpc.MaxPayloadLen)
			buf := make([]byte, 32768)
			for {
				n, rErr := conn.Read(buf)
				if rErr != nil {
					return
				}
				frames, _ := framer.Feed(buf[:n])
				for _, fr := range frames {
					parsed, _ := crosrpc.ParsePacket(fr.Data)
					if parsed == nil || parsed.Req == nil {
						continue
					}
					if parsed.Req.Operation == "WALRequestPeriodicScanA" {
						mu.Lock()
						timeline = append(timeline, "343_done")
						mu.Unlock()
						healed, _ := HealResponseFrames(fr.Data, [][]byte{rsp343})
						_, _ = conn.Write(healed[0])
					} else if parsed.Req.Operation == "WALGetResultPeriodicScanA" {
						// 等待契约事件注入到达后发起 SCGetActionResultA 到 MockServer
						aid := <-eventArrived
						mc, mErr := net.Dial("tcp", net.JoinHostPort("127.0.0.1", itoa(int(mockPort))))
						if mErr == nil {
							getReq := buildTestGetActionResultReq(t, 777, aid)
							_, _ = mc.Write(getReq)
							rb := make([]byte, 4096)
							_, _ = mc.Read(rb)
							_ = mc.Close()
						}
						healed, _ := HealResponseFrames(fr.Data, [][]byte{rsp350})
						_, _ = conn.Write(healed[0])
					}
				}
			}
		}()

		req := agentproto.ExecuteReplayReq{
			TaskID:           801,
			ExplicitDialAddr: sutLn.Addr().String(),
			TimeoutMs:        3000,
			IngressItems: []agentproto.ReplayIngressItem{
				{RecordID: 343, RawReq: req343},
				{RecordID: 350, RawReq: req350},
			},
			ScopedEgressMocks: map[uint64][]agentproto.MockRuleDownstream{
				350: {
					{
						ReqPacket:  mockGetReq,
						RspPackets: [][]byte{mockGetRsp},
					},
				},
			},
			EventInjectionPlans: []agentproto.EventInjectionPlan{
				{
					TargetRecordID:     350,
					PreconditionItemID: 343,
					Topic:              "MSC_PARA_EVENT",
					PayloadSnapshot:    buildTestActionResult16B(1000113),
					CorrelationField:   "actionId",
					CorrelationOffset:  8,
					ConsumerOperation:  "SCGetActionResultA",
					ConsumerFieldNum:   1,
					RecordedTraceID:    0x34,
					IdempotencyKey:     "801:350:1:1",
				},
			},
		}

		res, err := exec.Execute(context.Background(), req)
		if err != nil {
			t.Fatalf("Execute failed: %v", err)
		}
		if res.Status != "PASS" {
			t.Fatalf("expected PASS, got %s (%s)", res.Status, res.Details)
		}
		if len(res.Items) != 2 || len(res.Items[1].EventTrace) != 1 {
			t.Fatalf("expected 1 event_trace on item 350, got items=%+v", res.Items)
		}
		et := res.Items[1].EventTrace[0]
		if et.Status != agentproto.EventTraceStatusConsumed || et.Attempts != 1 || et.ReplayTraceID != 0x9999 {
			t.Fatalf("unexpected event_trace: %+v", et)
		}
		if len(timeline) < 2 || timeline[0] != "343_done" || timeline[1] != "inject" {
			t.Fatalf("causal ordering violated: %v", timeline)
		}
		// 校验 SCGetActionResultA SCOPED_HIT 归属于 item 350 而非 343
		if len(res.Items[0].MockTrace) != 0 || len(res.Items[1].MockTrace) != 1 || res.Items[1].MockTrace[0].Tier != "SCOPED_HIT" {
			t.Fatalf("expected SCOPED_HIT scoped to item 350, got 343=%+v 350=%+v", res.Items[0].MockTrace, res.Items[1].MockTrace)
		}
	})

	// 场景 2: 超时未消费触发最多 1 次重试 (总计 2 次)，仍未消费标 injected_not_consumed 且不新增 ResultStatus
	t.Run("TimeoutRetriesOnce_AndMarksInjectedNotConsumedWithoutNewStatus", func(t *testing.T) {
		exec := NewReplayExecutor()
		sutLn, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen SUT failed: %v", err)
		}
		defer sutLn.Close()

		var injectAttempts int
		var seenKeys []string
		var mu sync.Mutex
		exec.SetEventInjector(func(ctx context.Context, plan agentproto.EventInjectionPlan, payload []byte, attempt int) (uint64, uint32, error) {
			mu.Lock()
			injectAttempts++
			seenKeys = append(seenKeys, plan.IdempotencyKey)
			mu.Unlock()
			return uint64(0x5000 + attempt), 1006, nil
		})

		go func() {
			conn, aErr := sutLn.Accept()
			if aErr != nil {
				return
			}
			defer conn.Close()
			framer := crosrpc.NewStreamFramer(crosrpc.MaxPayloadLen)
			buf := make([]byte, 32768)
			for {
				n, rErr := conn.Read(buf)
				if rErr != nil {
					return
				}
				frames, _ := framer.Feed(buf[:n])
				for _, fr := range frames {
					parsed, _ := crosrpc.ParsePacket(fr.Data)
					if parsed == nil || parsed.Req == nil {
						continue
					}
					if parsed.Req.Operation == "WALRequestPeriodicScanA" {
						healed, _ := HealResponseFrames(fr.Data, [][]byte{rsp343})
						_, _ = conn.Write(healed[0])
					}
					// 350 故意不响应、不消费，等待超时收口
				}
			}
		}()

		req := agentproto.ExecuteReplayReq{
			TaskID:           802,
			ExplicitDialAddr: sutLn.Addr().String(),
			TimeoutMs:        300, // waitWindow = min(2s, 100ms) = 100ms
			IngressItems: []agentproto.ReplayIngressItem{
				{RecordID: 343, RawReq: req343},
				{RecordID: 350, RawReq: req350},
			},
			EventInjectionPlans: []agentproto.EventInjectionPlan{
				{
					TargetRecordID:     350,
					PreconditionItemID: 343,
					Topic:              "MSC_PARA_EVENT",
					PayloadSnapshot:    buildTestActionResult16B(1000113),
					CorrelationField:   "actionId",
					CorrelationOffset:  8,
					ConsumerOperation:  "SCGetActionResultA",
					ConsumerFieldNum:   1,
					IdempotencyKey:     "802:350:9",
				},
			},
		}

		res, err := exec.Execute(context.Background(), req)
		if err != nil {
			t.Fatalf("Execute failed: %v", err)
		}
		if res.Status != "TIMEOUT" || res.Items[1].Status != "TIMEOUT" {
			t.Fatalf("expected standard TIMEOUT status (no new enum), got task=%s item=%s", res.Status, res.Items[1].Status)
		}
		mu.Lock()
		attempts := injectAttempts
		keysCopy := append([]string(nil), seenKeys...)
		mu.Unlock()
		if attempts != 2 {
			t.Fatalf("expected exactly 2 injection attempts (1 initial + 1 retry), got %d", attempts)
		}
		if len(keysCopy) != 2 || keysCopy[0] != "802:350:9:1" || keysCopy[1] != "802:350:9:2" {
			t.Fatalf("expected attempt-scoped idempotency keys [802:350:9:1 802:350:9:2], got %v", keysCopy)
		}
		if len(res.Items[1].EventTrace) != 1 || res.Items[1].EventTrace[0].Status != agentproto.EventTraceStatusInjectedNotConsumed || res.Items[1].EventTrace[0].Attempts != 2 {
			t.Fatalf("unexpected event_trace on timeout: %+v", res.Items[1].EventTrace)
		}
	})

	// 场景 3: 前置 precondition_item_id 未完成 (FAILED/ERROR/TIMEOUT 或不存在) 时绝不触发注入
	t.Run("PreconditionNotCompleted_SkipsInjection", func(t *testing.T) {
		exec := NewReplayExecutor()
		sutLn, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen SUT failed: %v", err)
		}
		defer sutLn.Close()

		called := false
		exec.SetEventInjector(func(ctx context.Context, plan agentproto.EventInjectionPlan, payload []byte, attempt int) (uint64, uint32, error) {
			called = true
			return 1, 1006, nil
		})

		go func() {
			conn, aErr := sutLn.Accept()
			if aErr != nil {
				return
			}
			defer conn.Close()
			buf := make([]byte, 32768)
			for {
				if _, rErr := conn.Read(buf); rErr != nil {
					return
				}
			}
		}()

		req := agentproto.ExecuteReplayReq{
			TaskID:           803,
			ExplicitDialAddr: sutLn.Addr().String(),
			TimeoutMs:        120,
			IngressItems: []agentproto.ReplayIngressItem{
				{RecordID: 343, RawReq: req343}, // 343 将 TIMEOUT，未完成 PASS
				{RecordID: 350, RawReq: req350},
			},
			EventInjectionPlans: []agentproto.EventInjectionPlan{
				{
					TargetRecordID:     350,
					PreconditionItemID: 343,
					Topic:              "MSC_PARA_EVENT",
					PayloadSnapshot:    buildTestActionResult16B(1000113),
				},
			},
		}
		res, err := exec.Execute(context.Background(), req)
		if err != nil {
			t.Fatalf("Execute failed: %v", err)
		}
		if called {
			t.Fatalf("injector must NOT run when precondition_item_id did not complete PASS")
		}
		if len(res.Items[1].EventTrace) != 1 || res.Items[1].EventTrace[0].Status != agentproto.EventTraceStatusInjectDisabled {
			t.Fatalf("expected inject_disabled event_trace when precondition incomplete, got %+v", res.Items[1].EventTrace)
		}
	})
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

func TestOnlyConsumeAfterSend(t *testing.T) {
	p := agentproto.EventInjectionPlan{TargetRecordID: 3, Topic: "X", ConsumerServiceName: "measure", PayloadSnapshot: buildTestActionResult16B(7), CorrelationOffset: 8, ConsumerFieldNum: 1, IdempotencyKey: "plan"}
	var o *EventOrchestrator
	o = NewEventOrchestrator([]agentproto.EventInjectionPlan{p}, func(_ context.Context, _ agentproto.EventInjectionPlan, _ []byte, attempt int) (uint64, uint32, error) {
		if attempt == 1 {
			o.ObserveMockHit(3, MatchHitScoped, "expose", "SCGetActionResultA", []byte{8, 7})
		}
		if attempt == 2 {
			o.ObserveMockHit(3, MatchHitScoped, "measure", "SCGetActionResultA", []byte{8, 7})
		}
		return 1, 2, nil
	})
	o.ObserveMockHit(3, MatchHitScoped, "measure", "SCGetActionResultA", []byte{8, 7})
	e := o.runSinglePlan(context.Background(), p, 5*time.Millisecond)
	if e.Status != "consumed" || e.Attempts != 2 || e.IdempotencyKey != "plan:2" {
		t.Fatalf("早到命中被误认: %+v", e)
	}
}

func TestMultipleNotificationsBeforeConsumption(t *testing.T) {
	plans := []agentproto.EventInjectionPlan{}
	for _, v := range []int32{7, 8} {
		plans = append(plans, agentproto.EventInjectionPlan{TargetRecordID: 3, Topic: "X", PayloadSnapshot: buildTestActionResult16B(v), CorrelationOffset: 8, ConsumerFieldNum: 1, IdempotencyKey: fmt.Sprint(v)})
	}
	var o *EventOrchestrator
	var order string
	o = NewEventOrchestrator(plans, func(_ context.Context, p agentproto.EventInjectionPlan, _ []byte, _ int) (uint64, uint32, error) {
		order += p.IdempotencyKey[:1]
		if len(order) == 2 {
			for _, v := range []byte{8, 7} {
				o.ObserveMockHit(3, MatchHitScoped, "", "SCGetActionResultA", []byte{8, v})
			}
		}
		return 1, 2, nil
	})
	traces := o.ExecuteForItem(context.Background(), 3, time.Second)
	if len(traces) != 2 || order != "78" || traces[0].Status != "consumed" || traces[1].Status != "consumed" {
		t.Fatalf("多通知发送或等待异常 %s %+v", order, traces)
	}
}

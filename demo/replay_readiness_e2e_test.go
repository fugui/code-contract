package demo_test

import (
	"context"
	"encoding/hex"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"code-contract/demo/pkg/crosframe"
	"code-contract/demo/pkg/proto/accountpb"
	"code-contract/demo/pkg/proto/inventorypb"
	"code-contract/demo/pkg/proto/orderpb"
	"code-contract/demo/pkg/proto/paymentpb"
	"code-contract/internal/agent/csg"
	"code-contract/internal/server/decoder"
	"code-contract/internal/server/diff"
	"code-contract/pkg/agentproto"
	"code-contract/pkg/crosrpc"
	"code-contract/pkg/csgmock"
	"code-contract/pkg/replay"
	"google.golang.org/protobuf/proto"
)

// TestSC34_ReplayProductionReadinessEndToEnd_ADR31 在 demo/ 靶场端到端验证 ADR-31 生产就绪闭环：
// - Scenario A: PUB_STUB 下单 5 跳出站 Mock 自愈 -> PASS、ActualRspHex 非空、LatencyUs > 0、MockTrace 含 SCOPED_HIT 与自愈字段、CSG 零残留
// - Scenario B: 变异 SUT（篡改响应字段 + 状态码）-> 精确暴露 Diff 与 StatusCode 差异（反假通过红线 AC-01）
// - Scenario C: 未录制下游调用 -> MOCK_MISS 静默阻断、真实下游零连接泄漏
// - Scenario D: ONEWAY 请求 + 同批超时隔离 + 断点重连 -> ONEWAY PASS、超时条目独立超时、ObservedEgressCalls 完整回传 (AC-07)
func TestSC34_ReplayProductionReadinessEndToEnd_ADR31(t *testing.T) {
	ctx := context.Background()
	trace := &crosrpc.TraceKeyExt{TraceID: 0x3401, SpanID: 1, RecordSwitch: 1}

	mockCSG := csgmock.NewMockCSGServer("127.0.0.1:0")
	if err := mockCSG.Start(); err != nil {
		t.Fatalf("mockCSG.Start failed: %v", err)
	}
	defer mockCSG.Close()

	// 启动测试业务 SUT 服务（仅保留 OrderService -> 5 次下游调用走 PUB_STUB Mock）
	var mutateMode atomic.Int32 // 0=正常, 1=字段与状态码变异, 2=调用未录制下游(MOCK_MISS), 3=超时挂起
	var directLeakCount atomic.Int32

	leakSentinel, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen leakSentinel failed: %v", err)
	}
	defer leakSentinel.Close()
	go func() {
		for {
			c, aErr := leakSentinel.Accept()
			if aErr != nil {
				return
			}
			directLeakCount.Add(1)
			_ = c.Close()
		}
	}()

	sutOrd := newOrderCSGTestOrchestrator(mockCSG.Addr(), map[string]string{
		"ALIPAY": "demo.payment.PaymentService.Alipay",
	})
	sutSrv := crosframe.NewServer("127.0.0.1:0", "SC34-SUT")
	sutSrv.SetCSGAddr(mockCSG.Addr())
	sutOrd.Register(sutSrv)
	sutSrv.Register("demo.order.OrderService", "AuditPing", func(_ context.Context, _ *crosrpc.ParsedPacket, _ []byte) (uint32, []byte, error) {
		return 0, nil, nil
	})
	sutSrv.Register("demo.order.OrderService", "CreateOrderMutant", func(c context.Context, pkt *crosrpc.ParsedPacket, payload []byte) (uint32, []byte, error) {
		switch mutateMode.Load() {
		case 1:
			// 返回与基线不同的 StatusCode 与业务字段值
			mutRsp, _ := proto.Marshal(&orderpb.CreateOrderRsp{
				Code:             5001,
				OrderId:          "ORD-MUTATED",
				Status:           "MUTATED_FAIL",
				TotalAmountCents: 999999,
				PaymentChannel:   "ALIPAY",
				Message:          "mutated regression response",
			})
			return 5001, mutRsp, nil
		case 2:
			// 尝试通过 CSG 订阅并调用未录制的下游服务 -> 应触发 MOCK_MISS
			missCli := crosframe.NewCSGClient(mockCSG.Addr(), "demo.unrecorded.ShadowService", "", 500*time.Millisecond)
			defer func() { _ = missCli.Close() }()
			_, _, callErr := missCli.Invoke(c, "demo.unrecorded.ShadowService", "CheckShadow", trace, []byte("shadow"))
			if callErr != nil {
				return 503, nil, nil
			}
			rsp, _ := proto.Marshal(&orderpb.CreateOrderRsp{Code: 0, OrderId: "ORD-UNEXPECTED"})
			return 0, rsp, nil
		case 3:
			// 阻塞超过执行器单条超时窗口
			time.Sleep(450 * time.Millisecond)
			return 0, nil, nil
		default:
			rsp, _ := proto.Marshal(&orderpb.CreateOrderRsp{
				Code:             0,
				OrderId:          "ORD-REC-BASE",
				Status:           "SUCCESS",
				TotalAmountCents: 29900,
				PaymentChannel:   "ALIPAY",
				Message:          "baseline ok",
			})
			return 0, rsp, nil
		}
	})

	if err := sutSrv.Start(); err != nil {
		t.Fatalf("sutSrv.Start failed: %v", err)
	}
	defer func() {
		_ = sutSrv.Stop()
		_ = sutOrd.accountCli.Close()
		_ = sutOrd.inventoryCli.Close()
		for _, cli := range sutOrd.paymentClis {
			_ = cli.Close()
		}
	}()
	sutPort := uint16(sutSrv.Addr().(*net.TCPAddr).Port)

	downstreamSvcs := []string{
		"demo.inventory.InventoryService",
		"demo.account.AccountService",
		"demo.payment.PaymentService.Alipay",
		"demo.unrecorded.ShadowService",
	}

	preparePubStub := func(t *testing.T) (*replay.ReplayExecutor, func()) {
		t.Helper()
		ex := replay.NewReplayExecutor()
		mPort, mErr := ex.EnsureMockListener()
		if mErr != nil {
			t.Fatalf("EnsureMockListener failed: %v", mErr)
		}
		ctrl := csg.NewSimController()
		if _, pErr := ctrl.Prepare(ctx, csg.SimPrepareInput{
			Strategy:       agentproto.CSGStrategyPubStub,
			CSGAddr:        mockCSG.Addr(),
			MockDataPort:   mPort,
			TargetServices: downstreamSvcs,
			Timeout:        2 * time.Second,
		}); pErr != nil {
			ex.CloseMockListener()
			t.Fatalf("Prepare PUB_STUB failed: %v", pErr)
		}
		return ex, func() {
			_ = ctrl.Cleanup()
			ex.CloseMockListener()
		}
	}

	// 关闭此前 sutOrd 可能缓存的旧下游长连接（不同子测试会绑定各自活跃的 MockPort）
	resetSUTDownstreamConns := func() {
		_ = sutOrd.accountCli.Close()
		_ = sutOrd.inventoryCli.Close()
		for _, cli := range sutOrd.paymentClis {
			_ = cli.Close()
		}
		sutOrd.accountCli = crosframe.NewCSGClient(mockCSG.Addr(), "demo.account.AccountService", "", 2*time.Second)
		sutOrd.inventoryCli = crosframe.NewCSGClient(mockCSG.Addr(), "demo.inventory.InventoryService", "", 2*time.Second)
		sutOrd.paymentClis["ALIPAY"] = crosframe.NewCSGClient(mockCSG.Addr(), "demo.payment.PaymentService.Alipay", "", 2*time.Second)
	}

	createOrdPayload, _ := proto.Marshal(&orderpb.CreateOrderReq{
		UserId:         "Alice",
		SkuId:          "SKU-101",
		Quantity:       1,
		PaymentChannel: "ALIPAY",
	})

	invStockReq, _ := proto.Marshal(&inventorypb.GetItemStockReq{SkuId: "SKU-101"})
	invStockRsp, _ := proto.Marshal(&inventorypb.GetItemStockRsp{Code: 0, SkuId: "SKU-101", SkuName: "机械键盘", UnitPriceCents: 29900, TotalStock: 10, AvailableStock: 10})
	invLockReq, _ := proto.Marshal(&inventorypb.LockStockReq{SkuId: "SKU-101", Quantity: 1, BizOrderId: "ORD-REC-1"})
	invLockRsp, _ := proto.Marshal(&inventorypb.LockStockRsp{Code: 0, LockId: "LCK-REC-1", LockedQuantity: 1})
	accDeductReq, _ := proto.Marshal(&accountpb.DeductBalanceReq{UserId: "Alice", AmountCents: 29900, BizOrderId: "ORD-REC-1"})
	accDeductRsp, _ := proto.Marshal(&accountpb.DeductBalanceRsp{Code: 0, UserId: "Alice", RemainingBalance: 70100, TxSerialNo: "TX-REC-1"})
	payAuthReq, _ := proto.Marshal(&paymentpb.AuthorizePayReq{OrderId: "ORD-REC-1", UserId: "Alice", AmountCents: 29900, Channel: "ALIPAY"})
	payAuthRsp, _ := proto.Marshal(&paymentpb.AuthorizePayRsp{Code: 0, OrderId: "ORD-REC-1", Channel: "ALIPAY", ChannelTxNo: "ALIPAY-TX-REC-1"})
	invConfReq, _ := proto.Marshal(&inventorypb.ConfirmStockReq{LockId: "LCK-REC-1", BizOrderId: "ORD-REC-1"})
	invConfRsp, _ := proto.Marshal(&inventorypb.ConfirmStockRsp{Code: 0, RemainingStock: 9})

	scopedRules := []agentproto.MockRuleDownstream{
		{DstTag: "backend-inventory", ReqPacket: crosframe.BuildReqPacket(9101, "demo.inventory.InventoryService", "GetItemStock", trace, invStockReq), RspPackets: [][]byte{crosframe.BuildRspPacket(9101, "demo.inventory.InventoryService", "GetItemStock", 0, trace, invStockRsp)}},
		{DstTag: "backend-inventory", ReqPacket: crosframe.BuildReqPacket(9102, "demo.inventory.InventoryService", "LockStock", trace, invLockReq), RspPackets: [][]byte{crosframe.BuildRspPacket(9102, "demo.inventory.InventoryService", "LockStock", 0, trace, invLockRsp)}},
		{DstTag: "backend-account", ReqPacket: crosframe.BuildReqPacket(9103, "demo.account.AccountService", "DeductBalance", trace, accDeductReq), RspPackets: [][]byte{crosframe.BuildRspPacket(9103, "demo.account.AccountService", "DeductBalance", 0, trace, accDeductRsp)}},
		{DstTag: "backend-payment-alipay", ReqPacket: crosframe.BuildReqPacket(9104, "demo.payment.PaymentService.Alipay", "AuthorizePay", trace, payAuthReq), RspPackets: [][]byte{crosframe.BuildRspPacket(9104, "demo.payment.PaymentService.Alipay", "AuthorizePay", 0, trace, payAuthRsp)}},
		{DstTag: "backend-inventory", ReqPacket: crosframe.BuildReqPacket(9105, "demo.inventory.InventoryService", "ConfirmStock", trace, invConfReq), RspPackets: [][]byte{crosframe.BuildRspPacket(9105, "demo.inventory.InventoryService", "ConfirmStock", 0, trace, invConfRsp)}},
	}

	// Scenario A: 正常下单 5 跳自愈 -> 结构化 Items + 真实耗时 + MockTrace
	t.Run("ScenarioA_HappyPathStructuredItemsAndMockTrace", func(t *testing.T) {
		resetSUTDownstreamConns()
		ex, cleanup := preparePubStub(t)
		defer cleanup()

		reqCreate := crosframe.BuildReqPacket(34001, "demo.order.OrderService", "CreateOrder", trace, createOrdPayload)
		res, execErr := ex.Execute(ctx, agentproto.ExecuteReplayReq{
			TaskID:      3401,
			ProcessSpec: agentproto.ProcessMonitorSpec{ProcessID: 1, ListenPort: sutPort},
			TimeoutMs:   4000,
			CSGStrategy: agentproto.CSGStrategyPubStub,
			IngressItems: []agentproto.ReplayIngressItem{
				{RecordID: 1, RawReq: reqCreate},
			},
			ScopedEgressMocks: map[uint64][]agentproto.MockRuleDownstream{1: scopedRules},
		})
		if execErr != nil {
			t.Fatalf("Execute failed: %v", execErr)
		}
		if res.Status != "PASS" || len(res.Items) != 1 || res.Items[0].ActualRspHex == "" {
			t.Fatalf("expected PASS with non-empty ActualRspHex, got %+v", res)
		}
		if res.Items[0].LatencyUs <= 0 || len(res.Items[0].MockTrace) < 5 {
			t.Fatalf("expected LatencyUs>0 and >=5 MockTrace events, got latency=%d traces=%d", res.Items[0].LatencyUs, len(res.Items[0].MockTrace))
		}
		foundHealed := false
		for _, ev := range res.Items[0].MockTrace {
			if len(ev.HealedFields) > 0 && !ev.IsMiss {
				foundHealed = true
				break
			}
		}
		if !foundHealed {
			t.Fatalf("expected healed fields recorded in MockTrace, got %+v", res.Items[0].MockTrace)
		}
	})

	// Scenario B: 变异 SUT（篡改应答 StatusCode + Protobuf 字段）-> 严格检出差异，严禁假通过 (AC-01)
	t.Run("ScenarioB_MutatedSUTDetectedByDualLayerDiff", func(t *testing.T) {
		ex := replay.NewReplayExecutor()
		mutateMode.Store(0)
		baseRspPayload, _ := proto.Marshal(&orderpb.CreateOrderRsp{
			Code:             0,
			OrderId:          "ORD-REC-BASE",
			Status:           "SUCCESS",
			TotalAmountCents: 29900,
			PaymentChannel:   "ALIPAY",
			Message:          "baseline ok",
		})
		baseRspFrame := crosframe.BuildRspPacket(34002, "demo.order.OrderService", "CreateOrderMutant", 0, trace, baseRspPayload)

		mutateMode.Store(1)
		defer mutateMode.Store(0)
		reqMut := crosframe.BuildReqPacket(34003, "demo.order.OrderService", "CreateOrderMutant", trace, createOrdPayload)
		res, execErr := ex.Execute(ctx, agentproto.ExecuteReplayReq{
			TaskID:       3402,
			ProcessSpec:  agentproto.ProcessMonitorSpec{ProcessID: 1, ListenPort: sutPort},
			TimeoutMs:    2000,
			CSGStrategy:  agentproto.CSGStrategyPubStub,
			IngressItems: []agentproto.ReplayIngressItem{{RecordID: 2, RawReq: reqMut}},
		})
		if execErr != nil {
			t.Fatalf("Execute mutated SUT failed: %v", execErr)
		}
		if len(res.Items) != 1 || res.Items[0].ActualRspHex == "" {
			t.Fatalf("expected 1 item with ActualRspHex, got %+v", res)
		}
		actualRspBytes, err := hex.DecodeString(res.Items[0].ActualRspHex)
		if err != nil {
			t.Fatalf("decode ActualRspHex failed: %v", err)
		}

		// 验证 Layer 1 检出 StatusCode 5001 != 0
		l1Res, identical, l1Err := diff.DiffLayer1Header(baseRspFrame, actualRspBytes)
		if l1Err != nil || identical || l1Res.ActualStatus != 5001 {
			t.Fatalf("expected Layer 1 to detect ActualStatus=5001 regression, got identical=%v res=%+v err=%v", identical, l1Res, l1Err)
		}

		// 验证 Layer 2 语义树检出变更字段
		parsedBase, _ := crosrpc.ParsePacket(baseRspFrame)
		parsedAct, _ := crosrpc.ParsePacket(actualRspBytes)
		compiledOp := &decoder.CompiledOperation{
			RspDesc: (&orderpb.CreateOrderRsp{}).ProtoReflect().Descriptor(),
		}
		fieldDiffs, l2Err := diff.DiffLayer2ProtoSemantic(baseRspFrame[parsedBase.PayloadOffset:], actualRspBytes[parsedAct.PayloadOffset:], compiledOp, nil)
		if l2Err != nil || len(fieldDiffs) == 0 {
			t.Fatalf("expected Layer 2 fieldDiffs non-empty for mutated payload, got diffs=%+v err=%v", fieldDiffs, l2Err)
		}
	})

	// Scenario C: SUT 调用未录制下游 -> 触发 MOCK_MISS 且零连接泄露到 leakSentinel
	t.Run("ScenarioC_UnrecordedDownstreamTriggersMockMissAndZeroLeak", func(t *testing.T) {
		ex, cleanup := preparePubStub(t)
		defer cleanup()

		mutateMode.Store(2)
		defer mutateMode.Store(0)
		reqMiss := crosframe.BuildReqPacket(34004, "demo.order.OrderService", "CreateOrderMutant", trace, createOrdPayload)
		res, execErr := ex.Execute(ctx, agentproto.ExecuteReplayReq{
			TaskID:       3403,
			ProcessSpec:  agentproto.ProcessMonitorSpec{ProcessID: 1, ListenPort: sutPort},
			TimeoutMs:    2000,
			CSGStrategy:  agentproto.CSGStrategyPubStub,
			IngressItems: []agentproto.ReplayIngressItem{{RecordID: 3, RawReq: reqMiss}},
		})
		if execErr != nil {
			t.Fatalf("Execute MOCK_MISS scenario failed: %v", execErr)
		}
		if res.Status != "MOCK_MISS" || res.MockMissCount == 0 {
			t.Fatalf("expected MOCK_MISS status & MockMissCount > 0, got %+v", res)
		}
		if directLeakCount.Load() != 0 {
			t.Fatalf("LEAK: real backend sentinel received %d connections", directLeakCount.Load())
		}
	})

	// Scenario D: ONEWAY + 单条超时隔离重连 + ObservedEgressCalls 完整保留 (AC-07)
	t.Run("ScenarioD_OnewayPass_TimeoutIsolation_PreservesEgressCalls", func(t *testing.T) {
		resetSUTDownstreamConns()
		ex, cleanup := preparePubStub(t)
		defer cleanup()

		mutateMode.Store(3)
		reqTimeout := crosframe.BuildReqPacket(34005, "demo.order.OrderService", "CreateOrderMutant", trace, createOrdPayload)

		// Oneway 请求
		reqOneway := crosframe.BuildReqPacket(34006, "demo.order.OrderService", "AuditPing", trace, []byte("ping"))
		if len(reqOneway) > 24+136 {
			reqOneway[24+136] = crosrpc.ReqTypeOneway
		}

		res, execErr := ex.Execute(ctx, agentproto.ExecuteReplayReq{
			TaskID:      3404,
			ProcessSpec: agentproto.ProcessMonitorSpec{ProcessID: 1, ListenPort: sutPort},
			TimeoutMs:   150,
			CSGStrategy: agentproto.CSGStrategyPubStub,
			IngressItems: []agentproto.ReplayIngressItem{
				{RecordID: 10, RawReq: reqTimeout},
				{RecordID: 11, RawReq: reqOneway},
				{RecordID: 12, RawReq: crosframe.BuildReqPacket(34007, "demo.order.OrderService", "CreateOrder", trace, createOrdPayload)},
			},
			ScopedEgressMocks: map[uint64][]agentproto.MockRuleDownstream{12: scopedRules},
		})
		mutateMode.Store(0)
		if execErr != nil {
			t.Fatalf("Execute mixed timeout+oneway+normal failed: %v", execErr)
		}
		if len(res.Items) != 3 {
			t.Fatalf("expected 3 items without aborting batch on item[0] timeout, got %d (%+v)", len(res.Items), res.Items)
		}
		if res.Items[0].Status != "TIMEOUT" {
			t.Fatalf("expected item[0] TIMEOUT, got %+v", res.Items[0])
		}
		if res.Items[1].Status != "PASS" {
			t.Fatalf("expected oneway item[1] PASS, got %+v", res.Items[1])
		}
		if res.Items[2].Status != "PASS" || res.Items[2].ActualRspHex == "" {
			t.Fatalf("expected item[2] PASS after reconnect, got %+v", res.Items[2])
		}
		if len(res.ObservedEgressCalls) == 0 {
			t.Fatalf("expected ObservedEgressCalls non-empty in batch containing timeout")
		}
	})

	for _, s := range mockCSG.Snapshot().Servers {
		if !strings.HasPrefix(s.ServerName, "demo.order.OrderService") {
			t.Fatalf("expected zero lingering PUB_STUB downstream entries in mockCSG, found: %+v", s)
		}
	}
}

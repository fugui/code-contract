package demo_test

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"code-contract/demo/pkg/crosframe"
	"code-contract/demo/pkg/payment"
	"code-contract/demo/pkg/proto/accountpb"
	"code-contract/demo/pkg/proto/inventorypb"
	"code-contract/demo/pkg/proto/orderpb"
	"code-contract/demo/pkg/proto/paymentpb"
	"code-contract/internal/agent/csg"
	"code-contract/internal/server/decoder"
	"code-contract/internal/server/diff"
	"code-contract/internal/server/discovery"
	"code-contract/internal/testutil"
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"code-contract/pkg/crosrpc"
	"code-contract/pkg/csgdlink"
	"code-contract/pkg/csgmock"
	"code-contract/pkg/ebpf"
	"code-contract/pkg/replay"
	"code-contract/pkg/rpcmon"
	"google.golang.org/protobuf/proto"
	"gorm.io/gorm"
)

func newOrderCSGTestOrchestrator(csgAddr string, paySvcNames map[string]string) *orderTestOrchestrator {
	pClis := make(map[string]*crosframe.Client, len(paySvcNames))
	pSvcs := make(map[string]string, len(paySvcNames))
	for ch, svc := range paySvcNames {
		pClis[ch] = crosframe.NewCSGClient(csgAddr, svc, "", 2*time.Second)
		pSvcs[ch] = svc
	}
	return &orderTestOrchestrator{
		accountCli:     crosframe.NewCSGClient(csgAddr, "AccountService-AccountService", "", 2*time.Second),
		inventoryCli:   crosframe.NewCSGClient(csgAddr, "InventoryService-InventoryService", "", 2*time.Second),
		paymentClis:    pClis,
		paymentSvcName: pSvcs,
		orders:         make(map[string]*orderTestRecord),
	}
}

func TestDemoCSGCluster_PubSubRpcmonAndDiscoverAndFuse(t *testing.T) {
	mockCSG := csgmock.NewMockCSGServer("127.0.0.1:0")
	if err := mockCSG.Start(); err != nil {
		t.Fatalf("mockCSG.Start failed: %v", err)
	}
	defer mockCSG.Close()
	if err := mockCSG.StartMonitor("127.0.0.1:0"); err != nil {
		t.Fatalf("mockCSG.StartMonitor failed: %v", err)
	}

	// 1. 启动 4 个下游服务端并自动向 CSG PUB
	accStore := newAccountTestStore()
	accSrv := crosframe.NewServer("127.0.0.1:0", "CSGAccount")
	accSrv.SetCSGAddr(mockCSG.Addr())
	accStore.Register(accSrv)
	if err := accSrv.Start(); err != nil {
		t.Fatalf("accSrv.Start failed: %v", err)
	}
	defer func() { _ = accSrv.Stop() }()

	invStore := newInventoryTestStore()
	invSrv := crosframe.NewServer("127.0.0.1:0", "CSGInventory")
	invSrv.SetCSGAddr(mockCSG.Addr())
	invStore.Register(invSrv)
	if err := invSrv.Start(); err != nil {
		t.Fatalf("invSrv.Start failed: %v", err)
	}
	defer func() { _ = invSrv.Stop() }()

	payAlipayGW := payment.NewPaymentGateway(payment.ChannelAlipay, "")
	payAlipaySrv := crosframe.NewServer("127.0.0.1:0", "CSGPayAlipay")
	payAlipaySrv.SetCSGAddr(mockCSG.Addr())
	payAlipayGW.RegisterHandlers(payAlipaySrv)
	if err := payAlipaySrv.Start(); err != nil {
		t.Fatalf("payAlipaySrv.Start failed: %v", err)
	}
	defer func() { _ = payAlipaySrv.Stop() }()

	payWechatGW := payment.NewPaymentGateway(payment.ChannelWechat, "")
	payWechatSrv := crosframe.NewServer("127.0.0.1:0", "CSGPayWechat")
	payWechatSrv.SetCSGAddr(mockCSG.Addr())
	payWechatGW.RegisterHandlers(payWechatSrv)
	if err := payWechatSrv.Start(); err != nil {
		t.Fatalf("payWechatSrv.Start failed: %v", err)
	}
	defer func() { _ = payWechatSrv.Stop() }()

	// 2. 启动 SUT (OrderService) 并通过 CSG SUB 连接 4 个下游
	sutOrchestrator := newOrderCSGTestOrchestrator(mockCSG.Addr(), map[string]string{
		payment.ChannelAlipay: payAlipayGW.ServiceName(),
		payment.ChannelWechat: payWechatGW.ServiceName(),
	})
	sutSrv := crosframe.NewServer("127.0.0.1:0", "CSGSUT")
	sutSrv.SetCSGAddr(mockCSG.Addr())
	sutOrchestrator.Register(sutSrv)
	if err := sutSrv.Start(); err != nil {
		t.Fatalf("sutSrv.Start failed: %v", err)
	}
	defer func() {
		_ = sutSrv.Stop()
		_ = sutOrchestrator.accountCli.Close()
		_ = sutOrchestrator.inventoryCli.Close()
		for _, cli := range sutOrchestrator.paymentClis {
			_ = cli.Close()
		}
	}()

	// 3. 启动纯客户端 Client 并经 CSG SUB 发现 OrderService
	client := crosframe.NewCSGClient(mockCSG.Addr(), "OrderService-OrderService", "", 3*time.Second)
	defer func() { _ = client.Close() }()

	ctx := context.Background()
	trace := &crosrpc.TraceKeyExt{TraceID: 0xAA01, SpanID: 1, RecordSwitch: 1}

	// 验证 RPCMonitorService 可完整观测到 5 个已发布服务与 5 条订阅关系
	monBackend, err := rpcmon.NewCrosTCP(mockCSG.MonitorAddr(), 2*time.Second)
	if err != nil {
		t.Fatalf("NewCrosTCP failed: %v", err)
	}
	defer monBackend.Close()

	monRep, err := rpcmon.Fetch(ctx, monBackend, "all")
	if err != nil {
		t.Fatalf("rpcmon.Fetch failed: %v", err)
	}
	if monRep.ServerNum != 5 || monRep.ClientNum != 5 {
		t.Fatalf("expected 5 servers & 5 client subscriptions, got servers=%d clients=%d (%+v)",
			monRep.ServerNum, monRep.ClientNum, monRep)
	}

	// 执行正向下单与补偿流，验证全链路通过 CSG 动态服务发现完成
	quoteReq, _ := proto.Marshal(&orderpb.CompositeQuoteReq{UserId: "Alice", SkuId: "SKU-101"})
	_, quoteRspB, err := client.Invoke(ctx, "OrderService-OrderService", "GetCompositeQuote", trace, quoteReq)
	if err != nil {
		t.Fatalf("GetCompositeQuote over CSG failed: %v", err)
	}
	var quoteRsp orderpb.CompositeQuoteRsp
	_ = proto.Unmarshal(quoteRspB, &quoteRsp)
	if quoteRsp.Code != 0 || quoteRsp.BalanceCents != 100000 || quoteRsp.AvailableStock != 10 {
		t.Fatalf("unexpected GetCompositeQuote rsp: %+v", &quoteRsp)
	}

	ordReq, _ := proto.Marshal(&orderpb.CreateOrderReq{UserId: "Alice", SkuId: "SKU-101", Quantity: 1, PaymentChannel: "WECHAT"})
	_, ordRspB, err := client.Invoke(ctx, "OrderService-OrderService", "CreateOrder", trace, ordReq)
	if err != nil {
		t.Fatalf("CreateOrder (WECHAT) over CSG failed: %v", err)
	}
	var ordRsp orderpb.CreateOrderRsp
	_ = proto.Unmarshal(ordRspB, &ordRsp)
	if ordRsp.Code != 0 || ordRsp.Status != "SUCCESS" || ordRsp.PaymentChannel != "WECHAT" {
		t.Fatalf("unexpected CreateOrder rsp: %+v", &ordRsp)
	}

	// 验证 Agent DiscoverAndFuse 无需手动配置 MonitorAddr 即可通过 dlink Sub 自动解析 RPCMonitorService 并完成双层融合
	discRep, fusedProcs, err := csg.DiscoverAndFuse(ctx, csg.DiscovererConfig{
		CSGAddr:   mockCSG.Addr(),
		LocalIPs:  []string{"127.0.0.1"},
		SubEnrich: true,
	})
	if err != nil {
		t.Fatalf("DiscoverAndFuse failed: %v", err)
	}
	if discRep.DiscoveryMode != "CROSTCP_RPCMON" {
		t.Fatalf("expected DiscoveryMode CROSTCP_RPCMON via dlink auto-resolve, got %q (errors=%v)", discRep.DiscoveryMode, discRep.Errors)
	}
	if len(discRep.Services) != 5 || len(discRep.Subscriptions) != 5 {
		t.Fatalf("expected 5 services and 5 subscriptions in fused report, got %d/%d", len(discRep.Services), len(discRep.Subscriptions))
	}
	for _, s := range discRep.Services {
		if !s.ResolvedBySub {
			t.Fatalf("expected service %s to have ResolvedBySub=true", s.ServiceName)
		}
	}
	if len(fusedProcs) == 0 {
		t.Fatalf("expected non-empty fused processes")
	}
}

func TestDemoCSG_ThreeModeSimulation_ClientInject_PubStub_MockServer(t *testing.T) {
	mockCSG := csgmock.NewMockCSGServer("127.0.0.1:0")
	if err := mockCSG.Start(); err != nil {
		t.Fatalf("mockCSG.Start failed: %v", err)
	}
	defer mockCSG.Close()
	if err := mockCSG.StartMonitor("127.0.0.1:0"); err != nil {
		t.Fatalf("mockCSG.StartMonitor failed: %v", err)
	}

	// 启动真实下游
	accStore := newAccountTestStore()
	accSrv := crosframe.NewServer("127.0.0.1:0", "SimAccount")
	accSrv.SetCSGAddr(mockCSG.Addr())
	accStore.Register(accSrv)
	if err := accSrv.Start(); err != nil {
		t.Fatalf("accSrv.Start failed: %v", err)
	}
	accStopped := false
	defer func() {
		if !accStopped {
			_ = accSrv.Stop()
		}
	}()

	invStore := newInventoryTestStore()
	invSrv := crosframe.NewServer("127.0.0.1:0", "SimInventory")
	invSrv.SetCSGAddr(mockCSG.Addr())
	invStore.Register(invSrv)
	if err := invSrv.Start(); err != nil {
		t.Fatalf("invSrv.Start failed: %v", err)
	}
	invStopped := false
	defer func() {
		if !invStopped {
			_ = invSrv.Stop()
		}
	}()

	payAlipayGW := payment.NewPaymentGateway(payment.ChannelAlipay, "")
	payAlipaySrv := crosframe.NewServer("127.0.0.1:0", "SimPayAlipay")
	payAlipaySrv.SetCSGAddr(mockCSG.Addr())
	payAlipayGW.RegisterHandlers(payAlipaySrv)
	if err := payAlipaySrv.Start(); err != nil {
		t.Fatalf("payAlipaySrv.Start failed: %v", err)
	}
	payStopped := false
	defer func() {
		if !payStopped {
			_ = payAlipaySrv.Stop()
		}
	}()

	// 启动真实 SUT (OrderService)
	sutOrch := newOrderCSGTestOrchestrator(mockCSG.Addr(), map[string]string{
		payment.ChannelAlipay: payAlipayGW.ServiceName(),
	})
	sutSrv := crosframe.NewServer("127.0.0.1:0", "SimSUT")
	sutSrv.SetCSGAddr(mockCSG.Addr())
	sutOrch.Register(sutSrv)
	if err := sutSrv.Start(); err != nil {
		t.Fatalf("sutSrv.Start failed: %v", err)
	}
	defer func() {
		_ = sutSrv.Stop()
		_ = sutOrch.accountCli.Close()
		_ = sutOrch.inventoryCli.Close()
		for _, cli := range sutOrch.paymentClis {
			_ = cli.Close()
		}
	}()

	ctx := context.Background()
	trace := &crosrpc.TraceKeyExt{TraceID: 0xBB01, SpanID: 1, RecordSwitch: 1}
	createOrdPayload, _ := proto.Marshal(&orderpb.CreateOrderReq{
		UserId:         "Alice",
		SkuId:          "SKU-101",
		Quantity:       1,
		PaymentChannel: "ALIPAY",
	})
	ingressCreateOrder := crosframe.BuildReqPacket(5001, "OrderService-OrderService", "CreateOrder", trace, createOrdPayload)

	// === 模式 1: CLIENT_INJECT（ProcessSpec.ListenPort 故意为过期端口 19999，依靠 CSG 动态解析 SUT 实际端口） ===
	t.Run("Mode1_CLIENT_INJECT_DynamicPortResolution", func(t *testing.T) {
		simCtrl := csg.NewSimController()
		simOut, err := simCtrl.Prepare(ctx, csg.SimPrepareInput{
			Strategy:       agentproto.CSGStrategyClientInject,
			CSGAddr:        mockCSG.Addr(),
			ListenPort:     19999,
			TargetServices: []string{"OrderService-OrderService"},
			Timeout:        2 * time.Second,
		})
		if err != nil {
			t.Fatalf("Prepare CLIENT_INJECT failed: %v", err)
		}
		defer func() { _ = simCtrl.Cleanup() }()

		expectedAddr := sutSrv.Addr().String()
		if simOut.TargetDialAddr != expectedAddr {
			t.Fatalf("TargetDialAddr = %q, want %q", simOut.TargetDialAddr, expectedAddr)
		}

		exec := replay.NewReplayExecutor()
		exec.SetTargetDialOverride(simOut.TargetDialAddr)
		res, err := exec.Execute(ctx, agentproto.ExecuteReplayReq{
			TaskID: 1001,
			ProcessSpec: agentproto.ProcessMonitorSpec{
				ProcessID:  1,
				ListenPort: 19999,
			},
			TimeoutMs:       3000,
			CSGStrategy:     agentproto.CSGStrategyClientInject,
			IngressRequests: [][]byte{ingressCreateOrder},
		})
		if err != nil {
			t.Fatalf("ReplayExecutor CLIENT_INJECT failed: %v", err)
		}
		if res.Status != "PASS" || res.PassedRequests != 1 {
			t.Fatalf("expected CLIENT_INJECT PASS 1/1, got %+v", res)
		}
	})

	// === 模式 2: PUB_STUB（先在线冲突返 409，下线真实后端后由 Agent 发布 Stub 并执行 ullSNO 自愈，结束后 0 残留） ===
	t.Run("Mode2_PUB_STUB_Conflict409_ThenOfflineMockHealAndCleanup", func(t *testing.T) {
		exec := replay.NewReplayExecutor()
		mockPort, err := exec.EnsureMockListener()
		if err != nil {
			t.Fatalf("EnsureMockListener failed: %v", err)
		}

		downstreamSvcs := []string{
			"InventoryService-InventoryService",
			"AccountService-AccountService",
			payAlipayGW.ServiceName(),
		}

		// 2.1 下游在线时必须触发 409 CSG_SERVICE_ALREADY_PUBLISHED
		conflictCtrl := csg.NewSimController()
		_, err = conflictCtrl.Prepare(ctx, csg.SimPrepareInput{
			Strategy:       agentproto.CSGStrategyPubStub,
			CSGAddr:        mockCSG.Addr(),
			MockDataPort:   mockPort,
			TargetServices: downstreamSvcs,
			Timeout:        2 * time.Second,
		})
		_ = conflictCtrl.Cleanup()
		if !errors.Is(err, csg.ErrServiceAlreadyPublished) {
			t.Fatalf("expected ErrServiceAlreadyPublished (409) when backends online, got %v", err)
		}

		// 2.2 关闭所有真实后端（模拟离线），验证 CSG 注册表已清空
		_ = accSrv.Stop()
		accStopped = true
		_ = invSrv.Stop()
		invStopped = true
		_ = payAlipaySrv.Stop()
		payStopped = true

		// 2.3 重新发起 PUB_STUB 筹备并下发带 DstTag 的录制 Mock 规则
		pubCtrl := csg.NewSimController()
		_, err = pubCtrl.Prepare(ctx, csg.SimPrepareInput{
			Strategy:       agentproto.CSGStrategyPubStub,
			CSGAddr:        mockCSG.Addr(),
			MockDataPort:   mockPort,
			TargetServices: downstreamSvcs,
			Timeout:        2 * time.Second,
		})
		if err != nil {
			exec.CloseMockListener()
			t.Fatalf("Prepare PUB_STUB after backend offline failed: %v", err)
		}

		// 构造一次完整 CreateOrder 所需的 5 对出站录制规则（包含不同 SNO 与 DstTag）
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
			{
				DstTag:     "backend-inventory",
				ReqPacket:  crosframe.BuildReqPacket(9101, "InventoryService-InventoryService", "GetItemStock", trace, invStockReq),
				RspPackets: [][]byte{crosframe.BuildRspPacket(9101, "InventoryService-InventoryService", "GetItemStock", 0, trace, invStockRsp)},
			},
			{
				DstTag:     "backend-inventory",
				ReqPacket:  crosframe.BuildReqPacket(9102, "InventoryService-InventoryService", "LockStock", trace, invLockReq),
				RspPackets: [][]byte{crosframe.BuildRspPacket(9102, "InventoryService-InventoryService", "LockStock", 0, trace, invLockRsp)},
			},
			{
				DstTag:     "backend-account",
				ReqPacket:  crosframe.BuildReqPacket(9103, "AccountService-AccountService", "DeductBalance", trace, accDeductReq),
				RspPackets: [][]byte{crosframe.BuildRspPacket(9103, "AccountService-AccountService", "DeductBalance", 0, trace, accDeductRsp)},
			},
			{
				DstTag:     "backend-payment-alipay",
				ReqPacket:  crosframe.BuildReqPacket(9104, payAlipayGW.ServiceName(), "AuthorizePay", trace, payAuthReq),
				RspPackets: [][]byte{crosframe.BuildRspPacket(9104, payAlipayGW.ServiceName(), "AuthorizePay", 0, trace, payAuthRsp)},
			},
			{
				DstTag:     "backend-inventory",
				ReqPacket:  crosframe.BuildReqPacket(9105, "InventoryService-InventoryService", "ConfirmStock", trace, invConfReq),
				RspPackets: [][]byte{crosframe.BuildRspPacket(9105, "InventoryService-InventoryService", "ConfirmStock", 0, trace, invConfRsp)},
			},
		}

		// 以全新 SNO 注入 CreateOrder 重放，迫使 SUT 断线重连至 CSG PUB_STUB MockPort
		freshReq := crosframe.BuildReqPacket(88888, "OrderService-OrderService", "CreateOrder", trace, createOrdPayload)
		sutPort := uint16(sutSrv.Addr().(*net.TCPAddr).Port)
		res, err := exec.Execute(ctx, agentproto.ExecuteReplayReq{
			TaskID: 2002,
			ProcessSpec: agentproto.ProcessMonitorSpec{
				ProcessID:  2,
				ListenPort: sutPort,
			},
			TimeoutMs:   4000,
			CSGStrategy: agentproto.CSGStrategyPubStub,
			IngressItems: []agentproto.ReplayIngressItem{
				{RecordID: 1, RawReq: freshReq},
			},
			ScopedEgressMocks: map[uint64][]agentproto.MockRuleDownstream{
				1: scopedRules,
			},
		})
		_ = pubCtrl.Cleanup()
		if err != nil {
			t.Fatalf("PUB_STUB replay failed: %v", err)
		}
		if res.Status != "PASS" || res.PassedRequests != 1 || res.MockHitCount < 5 || res.MockMissCount != 0 {
			t.Fatalf("expected PUB_STUB PASS with >=5 healed hits and 0 misses, got %+v", res)
		}
		// 校验退出清理后 CSG 无任何 Stub 残留
		for _, s := range mockCSG.Snapshot().Servers {
			if s.ServerName != "OrderService-OrderService" {
				t.Fatalf("expected 0 leftover downstream stubs in CSG after cleanup, found: %+v", s)
			}
		}
	})

	// === 模式 3: MOCK_SERVER（通过 EgressProxy 全隔离接管 dlink 控制面与数据面，真实 CSG 零连接泄漏） ===
	t.Run("Mode3_MOCK_SERVER_FullSandboxZeroRealCSGLeak", func(t *testing.T) {
		sentinelRealCSG, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen sentinel real CSG failed: %v", err)
		}
		defer sentinelRealCSG.Close()
		var sentinelAccepted atomic.Int32
		go func() {
			for {
				c, aErr := sentinelRealCSG.Accept()
				if aErr != nil {
					return
				}
				sentinelAccepted.Add(1)
				_ = c.Close()
			}
		}()

		sentinelPort := uint16(sentinelRealCSG.Addr().(*net.TCPAddr).Port)
		simCtrl := csg.NewSimController()
		simOut, err := simCtrl.Prepare(ctx, csg.SimPrepareInput{
			Strategy: agentproto.CSGStrategyMockServer,
			CSGAddr:  sentinelRealCSG.Addr().String(),
			Snapshots: []agentproto.CSGSnapshotRecord{
				{
					ServiceName: "AccountService-AccountService",
					Addr:        "dophi_mesh://ipv4:127.0.0.1:39202",
					Transport:   "MESH",
					HostIP:      "127.0.0.1",
					Port:        39202,
				},
			},
			Timeout: 2 * time.Second,
		})
		if err != nil {
			t.Fatalf("Prepare MOCK_SERVER failed: %v", err)
		}
		defer func() { _ = simCtrl.Cleanup() }()

		// 搭建带 MockMatcher + SetCSGHandler 的 EgressProxy 模拟 eBPF 数据面分流
		matcher := replay.NewScopedMockMatcher()
		accBalReq, _ := proto.Marshal(&accountpb.GetBalanceReq{UserId: "Alice"})
		accBalRsp, _ := proto.Marshal(&accountpb.GetBalanceRsp{Code: 0, UserId: "Alice", UserName: "Alice", BalanceCents: 99900})
		matcher.AddGlobalFallback("AccountService-AccountService", "GetBalance", accBalReq, [][]byte{
			crosframe.BuildRspPacket(777, "AccountService-AccountService", "GetBalance", 0, trace, accBalRsp),
		})

		var useDataPlane atomic.Bool
		proxy, err := ebpf.NewEgressProxy(
			func(_ uint16) (uint64, uint32, net.IP, uint16, bool) {
				if useDataPlane.Load() {
					return 1, uint32(os.Getpid()), net.IPv4(127, 0, 0, 1), 39202, true
				}
				return 1, uint32(os.Getpid()), net.IPv4(127, 0, 0, 1), sentinelPort, true
			},
			nil,
		)
		if err != nil {
			t.Fatalf("NewEgressProxy failed: %v", err)
		}
		defer proxy.Close()

		proxy.SetCSGHandler(
			func(_ net.IP, port uint16) bool { return port == sentinelPort },
			func(conn net.Conn) { simOut.MockCSGServer.ServeConn(conn) },
		)
		proxy.SetMockMatcher(matcher, []agentproto.DownstreamEndpoint{{IP: "127.0.0.1", Port: 39202}})
		proxy.SetMode(ebpf.ModeReplayMock)

		proxyAddr := fmt.Sprintf("127.0.0.1:%d", proxy.ProxyPort())

		// 1) 通过代理发起 CSG 服务发现（模拟 SUT 发起 dlink SUB）-> 命中沙箱 MockCSGServer 并改写 dophi_mesh -> tcp://
		cli := crosframe.NewCSGClient(proxyAddr, "AccountService-AccountService", "", 2*time.Second)
		if !strings.HasPrefix(cli.ResolvedAddr(), "127.0.0.1:39202") {
			_ = cli.Close()
			t.Fatalf("expected Mesh->TCP rewritten addr 127.0.0.1:39202 from sandbox MockCSGServer, got %q", cli.ResolvedAddr())
		}
		_ = cli.Close()

		// 2) 通过代理发起 CROS RPC 出站调用 -> 命中 ScopedMockMatcher 并完成 SNO 自愈
		useDataPlane.Store(true)
		dataCli := crosframe.NewClient(proxyAddr, 2*time.Second)
		defer func() { _ = dataCli.Close() }()
		pkt, rspBytes, err := dataCli.Invoke(ctx, "AccountService-AccountService", "GetBalance", trace, accBalReq)
		if err != nil {
			t.Fatalf("MOCK_SERVER data-plane Invoke failed: %v", err)
		}
		if pkt.Rsp.StatusCode != 0 {
			t.Fatalf("unexpected status code %d", pkt.Rsp.StatusCode)
		}
		var gotRsp accountpb.GetBalanceRsp
		_ = proto.Unmarshal(rspBytes, &gotRsp)
		if gotRsp.BalanceCents != 99900 {
			t.Fatalf("expected healed mock balance 99900, got %d", gotRsp.BalanceCents)
		}

		if err := simCtrl.Cleanup(); err != nil {
			t.Fatalf("MOCK_SERVER Cleanup failed: %v", err)
		}
		if sentinelAccepted.Load() != 0 {
			t.Fatalf("LEAK: real CSG sentinel received %d connections in MOCK_SERVER mode", sentinelAccepted.Load())
		}
		rep := simCtrl.Report()
		if !rep.CleanupCompleted || rep.RealCSGLeakCount != 0 || rep.MeshRewrites == 0 || len(rep.SandboxSubscribedSvcs) == 0 {
			t.Fatalf("unexpected MOCK_SERVER sandbox report: %+v", rep)
		}
	})
}

func TestDemoCSG_LocateEndpointAndDiagnoseExcludesCSGDlinkPort(t *testing.T) {
	procRoot := t.TempDir()
	netDir := filepath.Join(procRoot, "net")
	fdDir := filepath.Join(procRoot, "202", "fd")
	_ = os.MkdirAll(netDir, 0o755)
	_ = os.MkdirAll(fdDir, 0o755)
	_ = os.MkdirAll(filepath.Join(procRoot, "202", "net"), 0o755)

	// 模拟 sut-order(pid=202) 监听 :9001 (2329)，持有对 csgserver :31806 (7C3E) 的 dlink 长连接，无任何直连业务下游
	tcpTable := strings.Join([]string{
		"  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode",
		"   0: 0100007F:2329 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 20001 1 00000000 100 0 0 10 0",
		"   1: 0100007F:C111 0100007F:7C3E 01 00000000:00000000 00:00000000 00000000  1000        0 20002 1 00000000 100 0 0 10 0",
	}, "\n") + "\n"
	_ = os.WriteFile(filepath.Join(netDir, "tcp"), []byte(tcpTable), 0o644)
	_ = os.WriteFile(filepath.Join(procRoot, "202", "net", "tcp"), []byte(tcpTable), 0o644)
	_ = os.Symlink("socket:[20001]", filepath.Join(fdDir, "3"))
	_ = os.Symlink("socket:[20002]", filepath.Join(fdDir, "4"))

	scanner := ebpf.NewProcScanner(procRoot)
	estConns, needRec, err := scanner.DiagnoseEstablishedConns(202, nil, 9001, 0, 31806)
	if err != nil {
		t.Fatalf("DiagnoseEstablishedConns failed: %v", err)
	}
	if estConns != 0 || needRec {
		t.Fatalf("expected CSG dlink port 31806 to be excluded from established downstream conns, got estConns=%d needRec=%v", estConns, needRec)
	}
}

func TestDemoCSG_MockServer_GetBindAddrPubAndReplayClosure(t *testing.T) {
	for _, ackFmt := range []string{csgmock.BindAckFormatLong, csgmock.BindAckFormatShort} {
		t.Run("format="+ackFmt, func(t *testing.T) {
			probeLn, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatalf("reserve free port failed: %v", err)
			}
			basePort := uint16(probeLn.Addr().(*net.TCPAddr).Port)
			_ = probeLn.Close()

			ctrl := csg.NewSimController()
			out, err := ctrl.Prepare(context.Background(), csg.SimPrepareInput{
				Strategy:        agentproto.CSGStrategyMockServer,
				IngressServices: []string{"OrderService-OrderService"},
				BindAddrBegin:   basePort,
				BindAddrEnd:     basePort + 3,
				BindAddrIP:      "127.0.0.1",
				BindAckFormat:   ackFmt,
				Timeout:         3 * time.Second,
			})
			if err != nil {
				t.Fatalf("Prepare MOCK_SERVER failed: %v", err)
			}
			defer func() { _ = ctrl.Cleanup() }()

			// Build realistic inbound request frame.
			reqBytes := rpcmon.BuildCrosReqFrame(7001, "OrderService-OrderService", "CreateOrder", []byte("order-req"))

			exec := replay.NewReplayExecutor()
			exec.SetTargetDialResolver(ctrl.ResolveTargetDialAddr)
			defer exec.SetTargetDialResolver(nil)

			// Launch simulated SUT asynchronously: REGISTER -> CLIENT_ID -> GET_BIND_ADDR -> Listen -> PUB.
			sutErrCh := make(chan error, 1)
			sutDoneCh := make(chan struct{})
			go func() {
				defer close(sutDoneCh)
				conn, dErr := net.DialTimeout("tcp", out.MockCSGServer.Addr(), 2*time.Second)
				if dErr != nil {
					sutErrCh <- fmt.Errorf("dial MockCSGServer: %w", dErr)
					return
				}
				defer conn.Close()

				regBody := make([]byte, 8)
				binary.BigEndian.PutUint32(regBody[0:4], 0xFFFFFFFF)
				binary.BigEndian.PutUint32(regBody[4:8], 5555)
				if wErr := csgdlink.WriteFrame(conn, csgdlink.NewRequestFrame(csgdlink.SubTypeRegister, regBody, 1), regBody); wErr != nil {
					sutErrCh <- wErr
					return
				}
				if _, _, rErr := csgdlink.ReadFrame(conn); rErr != nil {
					sutErrCh <- rErr
					return
				}

				dlinkCli := csgdlink.NewClient(conn)
				if _, cErr := dlinkCli.ClientID(2 * time.Second); cErr != nil {
					sutErrCh <- cErr
					return
				}

				bindReq := make([]byte, csgdlink.GetBindAddrReqLen)
				if wErr := csgdlink.WriteFrame(conn, csgdlink.NewRequestFrame(csgdlink.SubTypeGetBindAddr, bindReq, 10), bindReq); wErr != nil {
					sutErrCh <- wErr
					return
				}
				ackFrame, ackBody, rErr := csgdlink.ReadFrame(conn)
				if rErr != nil || ackFrame.SubType != csgdlink.SubTypeGetBindAddrAck {
					sutErrCh <- fmt.Errorf("unexpected GET_BIND_ADDR_ACK: frame=%+v err=%v", ackFrame, rErr)
					return
				}

				var allocatedPort uint16
				var bindHost string
				if ackFmt == csgmock.BindAckFormatShort {
					allocatedPort = binary.BigEndian.Uint16(ackBody[0:2])
					bindHost = "127.0.0.1"
				} else {
					if rst := binary.BigEndian.Uint32(ackBody[0:4]); rst != 0 {
						sutErrCh <- fmt.Errorf("GET_BIND_ADDR_ACK uiRst=%d", rst)
						return
					}
					allocatedPort = binary.BigEndian.Uint16(ackBody[18:20])
					bindHost = net.IP(ackBody[24:28]).String()
				}
				if allocatedPort != basePort {
					sutErrCh <- fmt.Errorf("allocatedPort=%d, want %d", allocatedPort, basePort)
					return
				}

				bizLn, lErr := net.Listen("tcp", fmt.Sprintf("%s:%d", bindHost, allocatedPort))
				if lErr != nil {
					sutErrCh <- fmt.Errorf("sut listen %s:%d: %w", bindHost, allocatedPort, lErr)
					return
				}
				defer bizLn.Close()

				srvDone := make(chan struct{})
				go func() {
					defer close(srvDone)
					bizConn, aErr := bizLn.Accept()
					if aErr != nil {
						return
					}
					defer bizConn.Close()
					buf := make([]byte, 4096)
					n, rErr := bizConn.Read(buf)
					if rErr != nil || n == 0 {
						return
					}
					pkt, pErr := crosrpc.ParsePacket(buf[:n])
					if pErr != nil || pkt.Req == nil {
						return
					}
					rsp := rpcmon.BuildCrosRspFrame(pkt.Comm.SNO, pkt.Req.ServiceName, pkt.Req.Operation, 0, []byte("order-rsp"))
					_, _ = bizConn.Write(rsp)
				}()

				pubURI := fmt.Sprintf("tcp://ipv4:%s:%d", bindHost, allocatedPort)
				if pErr := dlinkCli.Pub("OrderService-OrderService", pubURI, 2*time.Second); pErr != nil {
					sutErrCh <- fmt.Errorf("sut PUB: %w", pErr)
					return
				}

				<-srvDone

				_ = dlinkCli.Unpub("OrderService-OrderService", pubURI, 2*time.Second)
				freeReq := make([]byte, csgdlink.FreeBindAddrReqLen)
				binary.BigEndian.PutUint16(freeReq[0:2], allocatedPort)
				if wErr := csgdlink.WriteFrame(conn, csgdlink.NewRequestFrame(csgdlink.SubTypeFreeBindAddr, freeReq, 11), freeReq); wErr != nil {
					sutErrCh <- wErr
					return
				}
				if _, _, rErr := csgdlink.ReadFrame(conn); rErr != nil {
					sutErrCh <- rErr
					return
				}
				sutErrCh <- nil
			}()

			// Execute replay with ListenPort=0; ReplayExecutor polls ResolveTargetDialAddr until SUT PUB arrives.
			res, err := exec.Execute(context.Background(), agentproto.ExecuteReplayReq{
				TaskID:    uint64(9100 + len(ackFmt)),
				TimeoutMs: 5000,
				IngressItems: []agentproto.ReplayIngressItem{
					{
						RecordID: 1,
						RawReq:   reqBytes,
					},
				},
			})
			if err != nil {
				t.Fatalf("ReplayExecutor.Execute failed: %v", err)
			}
			if res.Status != "PASS" || res.PassedRequests != 1 {
				t.Fatalf("expected replay PASS/1, got status=%s passed=%d details=%s", res.Status, res.PassedRequests, res.Details)
			}
			<-sutDoneCh
			if sErr := <-sutErrCh; sErr != nil {
				t.Fatalf("simulated SUT error: %v", sErr)
			}
			if ports := out.MockCSGServer.AllocatedBindPorts(); len(ports) != 0 {
				t.Fatalf("expected 0 remaining allocated ports after FREE_BIND_ADDR, got %v", ports)
			}
			if err := ctrl.Cleanup(); err != nil {
				t.Fatalf("Cleanup failed: %v", err)
			}
		})
	}
}

func TestDemoCSG_ADR37_DualEnvLivePassthroughAdaptationAndMesh422(t *testing.T) {
	// 搭建两套独立租户环境模拟：EnvA (TCP :dynPortA, PID 20301) 与 EnvB (TCP :dynPortB, PID 20101)
	// 以及各自独立的 MockCSGServer 注册中心，均发布同名服务 BizService-BizService。
	csgA := csgmock.NewMockCSGServer("127.0.0.1:0")
	if err := csgA.Start(); err != nil {
		t.Fatalf("start csgA: %v", err)
	}
	defer csgA.Close()

	csgB := csgmock.NewMockCSGServer("127.0.0.1:0")
	if err := csgB.Start(); err != nil {
		t.Fatalf("start csgB: %v", err)
	}
	defer csgB.Close()

	startEchoServer := func(tag string) (net.Listener, string) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen %s: %v", tag, err)
		}
		go func() {
			for {
				c, aErr := ln.Accept()
				if aErr != nil {
					return
				}
				go func(conn net.Conn) {
					defer conn.Close()
					buf := make([]byte, 4096)
					n, rErr := conn.Read(buf)
					if rErr != nil || n < 24 {
						return
					}
					pkt, pErr := crosrpc.ParsePacket(buf[:n])
					if pErr != nil || pkt.Req == nil {
						return
					}
					rsp := rpcmon.BuildCrosRspFrame(pkt.Comm.SNO, pkt.Req.ServiceName, pkt.Req.Operation, 0, []byte("from-"+tag))
					_, _ = conn.Write(rsp)
				}(c)
			}
		}()
		return ln, ln.Addr().String()
	}

	lnA, addrA := startEchoServer("envA")
	defer lnA.Close()
	lnB, addrB := startEchoServer("envB")
	defer lnB.Close()

	csgA.SeedInstance(csgdlink.Instance{
		ClientID: 1, ProcID: 20301, Addr: "tcp://ipv4:" + addrA, Name64: "BizService-BizService",
	})
	csgB.SeedInstance(csgdlink.Instance{
		ClientID: 2, ProcID: 20101, Addr: "tcp://ipv4:" + addrB, Name64: "BizService-BizService",
	})

	reqBytes := rpcmon.BuildCrosReqFrame(9001, "BizService-BizService", "Echo", []byte("ping"))
	ctx := context.Background()

	// 1. PASSTHROUGH 在 DB 端口故意填错（10053）时，通过 D1 自动适配到 EnvA 实时端口并完成直通回放
	ctrl := csg.NewSimController()
	out, err := ctrl.Prepare(ctx, csg.SimPrepareInput{
		Strategy:        agentproto.CSGStrategyPassthrough,
		CSGAddr:         csgA.Addr(),
		IngressServices: []string{"BizService-BizService"},
		ProcessSpec: agentproto.ProcessMonitorSpec{
			ProcessID:  1,
			ListenPort: 10053, // 过期/错误端口
		},
		StrictPin: false,
		Timeout:   2 * time.Second,
	})
	if err != nil {
		t.Fatalf("Prepare PASSTHROUGH failed: %v", err)
	}
	defer func() { _ = ctrl.Cleanup() }()
	if out.TargetDialAddr != addrA || out.Resolution == nil || !out.Resolution.Adapted {
		t.Fatalf("expected adapted target %s, got out=%+v", addrA, out)
	}

	exec := replay.NewReplayExecutor()
	exec.SetTargetDialOverride(out.TargetDialAddr)
	res, err := exec.Execute(ctx, agentproto.ExecuteReplayReq{
		TaskID:       9901,
		CSGStrategy:  agentproto.CSGStrategyPassthrough,
		IngressItems: []agentproto.ReplayIngressItem{{RecordID: 1, RawReq: reqBytes}},
	})
	if err != nil || res.Status != "PASS" || res.PassedRequests != 1 {
		t.Fatalf("expected PASSTHROUGH E2E PASS, got res=%+v err=%v", res, err)
	}
	if !strings.Contains(res.Items[0].ActualRspHex, "66726f6d2d656e7641") { // "from-envA"
		t.Fatalf("expected response from envA, got %s", res.Items[0].ActualRspHex)
	}

	// 2. 切换 StrictPin=true (CI_GATE 模式) 时必须拦截 409 DIAL_TARGET_DRIFT
	strictCtrl := csg.NewSimController()
	_, errStrict := strictCtrl.Prepare(ctx, csg.SimPrepareInput{
		Strategy:        agentproto.CSGStrategyPassthrough,
		CSGAddr:         csgB.Addr(),
		IngressServices: []string{"BizService-BizService"},
		ProcessSpec:     agentproto.ProcessMonitorSpec{ProcessID: 1, ListenPort: 10053},
		StrictPin:       true,
		Timeout:         2 * time.Second,
	})
	var driftErr *csg.DialTargetDriftError
	if !errors.As(errStrict, &driftErr) || driftErr.ResolvedAddr != addrB {
		t.Fatalf("expected DialTargetDriftError for envB (%s), got %v", addrB, errStrict)
	}
}

type demoMultiTenantFetcher struct {
	reportsByCSG map[string]*agentproto.CSGTopologyReport
	procsByCSG   map[string][]agentproto.DiscoveredProcess
}

func (f *demoMultiTenantFetcher) FetchAgentCSGTopology(_ context.Context, _ uint64, csgAddr string, _ uint, _ bool) (*agentproto.CSGTopologyReport, error) {
	return f.reportsByCSG[csgAddr], nil
}

func (f *demoMultiTenantFetcher) FetchAgentDiscoveredProcesses(_ context.Context, _ uint64, _ uint, _ bool) ([]agentproto.DiscoveredProcess, error) {
	return f.procsByCSG[""], nil
}

func (f *demoMultiTenantFetcher) FetchAgentDiscoveredProcessesWithCSG(_ context.Context, _ uint64, csgAddr string, _ uint, _ bool) ([]agentproto.DiscoveredProcess, error) {
	return f.procsByCSG[csgAddr], nil
}

// TestDemoCSG_ADR37_P1_MultiTenantMountReconcileAndExecute 端到端验证 ADR-37 P1：
// 同一宿主机 Agent 上同时存在 root 与 tenant-a 两套 CSG 控制面及双实例 SUT，
// 完成多租户并发纳管、Reconciler 分桶保活互不覆盖、以及按 TargetCSGAddr 精准路由真实拨号与 D5 提升列持久化。
func TestDemoCSG_ADR37_P1_MultiTenantMountReconcileAndExecute(t *testing.T) {
	ctx := context.Background()

	// 1. 启动双 CSG 模拟节点与双实例 OrderService SUT
	csgRoot := csgmock.NewMockCSGServer("127.0.0.1:0")
	if err := csgRoot.Start(); err != nil {
		t.Fatalf("csgRoot.Start failed: %v", err)
	}
	defer csgRoot.Close()

	csgTenantA := csgmock.NewMockCSGServer("127.0.0.1:0")
	if err := csgTenantA.Start(); err != nil {
		t.Fatalf("csgTenantA.Start failed: %v", err)
	}
	defer csgTenantA.Close()

	var rootHits, tenantAHits atomic.Int32
	sutRoot := crosframe.NewServer("127.0.0.1:0", "ADR37-ROOT")
	sutRoot.SetCSGAddr(csgRoot.Addr())
	sutRoot.Register("OrderService-OrderService", "CreateOrder", func(_ context.Context, _ *crosrpc.ParsedPacket, _ []byte) (uint32, []byte, error) {
		rootHits.Add(1)
		b, _ := proto.Marshal(&orderpb.CreateOrderRsp{Code: 0, OrderId: "ROOT-ORD", Status: "CREATED"})
		return 0, b, nil
	})
	if err := sutRoot.Start(); err != nil {
		t.Fatalf("sutRoot.Start failed: %v", err)
	}
	defer func() { _ = sutRoot.Stop() }()

	sutTenantA := crosframe.NewServer("127.0.0.1:0", "ADR37-TENANT-A")
	sutTenantA.SetCSGAddr(csgTenantA.Addr())
	sutTenantA.Register("OrderService-OrderService", "CreateOrder", func(_ context.Context, _ *crosrpc.ParsedPacket, _ []byte) (uint32, []byte, error) {
		tenantAHits.Add(1)
		b, _ := proto.Marshal(&orderpb.CreateOrderRsp{Code: 0, OrderId: "TENANT-A-ORD", Status: "CREATED"})
		return 0, b, nil
	})
	if err := sutTenantA.Start(); err != nil {
		t.Fatalf("sutTenantA.Start failed: %v", err)
	}
	defer func() { _ = sutTenantA.Stop() }()

	rootAddr := sutRoot.Addr().String()
	tenantAAddr := sutTenantA.Addr().String()
	rootTCPPort := uint16(sutRoot.Addr().(*net.TCPAddr).Port)
	tenantATCPPort := uint16(sutTenantA.Addr().(*net.TCPAddr).Port)

	// 2. 启动仿真 Agent HTTP 端点：收到执行请求后使用真实 csg.ResolveDialTarget + crosframe TCP 拨号
	var resultsMu sync.Mutex
	resultsByTaskID := make(map[string]agentproto.ReplayTaskResultResp)
	agentSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/agent/v1/replays/execute" && r.Method == http.MethodPost {
			var req agentproto.ExecuteReplayReq
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			resolved, resErr := csg.ResolveDialTarget(r.Context(), csg.DialTargetResolveInput{
				Strategy:        req.CSGStrategy,
				CSGAddr:         req.CSGAddr,
				FallbackHostIP:  "127.0.0.1",
				ProcessSpec:     req.ProcessSpec,
				IngressServices: []string{"OrderService-OrderService"},
				StrictPin:       req.StrictDialTarget,
				Timeout:         2 * time.Second,
			})
			if resErr != nil {
				http.Error(w, resErr.Error(), http.StatusConflict)
				return
			}
			cli := crosframe.NewClient(resolved.DialAddr, 2*time.Second)
			defer func() { _ = cli.Close() }()
			reqPayload, _ := proto.Marshal(&orderpb.CreateOrderReq{UserId: "u-37", SkuId: "sku-1", Quantity: 1})
			_, rspBytes, invErr := cli.Invoke(r.Context(), "OrderService-OrderService", "CreateOrder", &crosrpc.TraceKeyExt{TraceID: 0x3701, SpanID: 1}, reqPayload)
			if invErr != nil {
				http.Error(w, invErr.Error(), http.StatusBadGateway)
				return
			}
			var rspProto orderpb.CreateOrderRsp
			_ = proto.Unmarshal(rspBytes, &rspProto)

			var items []agentproto.ReplayItemDetail
			for idx, it := range req.IngressItems {
				items = append(items, agentproto.ReplayItemDetail{
					RecordID:     it.RecordID,
					SeqNo:        int64(idx + 1),
					ServiceName:  "OrderService-OrderService",
					Operation:    "CreateOrder",
					Status:       "PASS",
					LatencyUs:    500,
					ActualRspHex: hex.EncodeToString(crosframe.BuildRspPacket(1, "OrderService-OrderService", "CreateOrder", 0, nil, rspBytes)),
				})
			}
			sandbox := agentproto.CSGSandboxReport{
				Strategy:            req.CSGStrategy,
				CSGAddr:             req.CSGAddr,
				ResolvedCSGEndpoint: resolved.CSGEndpoint,
				ResolveSource:       resolved.ResolveSource,
				ResolvedDialAddr:    resolved.DialAddr,
				ResolvedTransport:   resolved.Transport,
				ResolvedPID:         resolved.ResolvedPID,
				RegisteredDialAddr:  resolved.RegisteredDialAddr,
				DialTargetAdapted:   resolved.Adapted,
				CleanupCompleted:    true,
			}
			resultsMu.Lock()
			resultsByTaskID[fmt.Sprintf("%d", req.TaskID)] = agentproto.ReplayTaskResultResp{
				TaskID:           req.TaskID,
				Status:           "PASS",
				TotalRequests:    len(items),
				PassedRequests:   len(items),
				Items:            items,
				CSGSandboxReport: &sandbox,
			}
			resultsMu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status":             "ARMED",
				"csg_sandbox_report": sandbox,
				"extra_order_id":     rspProto.OrderId,
			})
			return
		}
		if strings.HasPrefix(r.URL.Path, "/agent/v1/replays/") && strings.HasSuffix(r.URL.Path, "/result") {
			trimmed := strings.TrimPrefix(r.URL.Path, "/agent/v1/replays/")
			taskIDStr := strings.TrimSuffix(trimmed, "/result")
			resultsMu.Lock()
			resp, ok := resultsByTaskID[taskIDStr]
			resultsMu.Unlock()
			if !ok {
				http.NotFound(w, r)
				return
			}
			_ = json.NewEncoder(w).Encode(resp)
			return
		}
		http.NotFound(w, r)
	}))
	defer agentSrv.Close()

	// 3. 初始化隔离库、Agent、逻辑 ArchProcess 与双租户 Enroll + Reconcile
	db := testutil.SetupContractDB(t)
	tree, _ := testutil.SeedDefaultPool(t, db, "DEMO_ADR37")
	ver := testutil.PublishDefaultVersion(t, db, tree.Product.ID, "fp-demo-adr37")
	var adminUser models.User
	if err := db.First(&adminUser).Error; err != nil {
		t.Fatalf("load seed user failed: %v", err)
	}
	orderProto := `syntax = "proto3";
package demo.order;
service OrderService {
  rpc CreateOrder (CreateOrderReq) returns (CreateOrderRsp);
}
message CreateOrderReq {
  string user_id = 1;
  string sku_id = 2;
  int32 quantity = 3;
  string client_order_ref = 4;
  string payment_channel = 5;
}
message CreateOrderRsp {
  int32 code = 1;
  string message = 2;
  string order_id = 3;
  int64 total_amount_cents = 4;
  string status = 5;
}
`
	if err := models.WithPool(db, tree.Product.ID, ver.ID, func(tx *gorm.DB) error {
		scopedReg, rErr := decoder.NewRegistry(tx)
		if rErr != nil {
			return rErr
		}
		_, _, _, cErr := scopedReg.CompileAndSaveSchema(ctx, decoder.CompileProtoBundleInput{
			ProductID:    tree.Product.ID,
			Name:         "demo-order-adr37",
			Category:     models.ProtoCategoryBusiness,
			Files:        map[string]string{"demo/order.proto": orderProto},
			AutoActivate: true,
			OperatorID:   adminUser.ID,
		})
		return cErr
	}); err != nil {
		t.Fatalf("CompileAndSaveSchema failed: %v", err)
	}
	grp := models.ArchProcessGroup{ProductID: tree.Product.ID, Code: "PG_DEMO_ADR37", Name: "多租户演示"}
	if err := db.Create(&grp).Error; err != nil {
		t.Fatalf("create grp failed: %v", err)
	}
	archProc := models.ArchProcess{
		ProductID: tree.Product.ID,
		GroupID:   models.Uint64Ptr(grp.ID), Code: "OrderService", Name: "订单服务",
		DefaultListenPort: int(rootTCPPort), DefaultCmdPattern: "OrderService",
	}
	if err := db.Create(&archProc).Error; err != nil {
		t.Fatalf("create archProc failed: %v", err)
	}
	agent := models.Agent{
		ProductID: tree.Product.ID,
		Name:      "demo-host-shared", Endpoint: agentSrv.URL, Scope: models.ScopeShared,
		Status: models.AgentStatusOnline, CreatedBy: adminUser.ID, UpdatedBy: adminUser.ID,
	}
	if err := db.Create(&agent).Error; err != nil {
		t.Fatalf("create agent failed: %v", err)
	}

	epRoot := csgRoot.Addr()
	epTenantA := csgTenantA.Addr()
	fetcher := &demoMultiTenantFetcher{
		reportsByCSG: map[string]*agentproto.CSGTopologyReport{
			epRoot: {
				DiscoveryMode: "CROSTCP_RPCMON",
				CSGEndpoints:  []agentproto.CSGEndpointInfo{{ListenIP: "127.0.0.1", WorkDir: "/home/root/SW", Source: "PROC_LISTEN"}},
				Services: []agentproto.CSGServiceInfo{
					{ServiceName: "OrderService-OrderService", Addr: "tcp://ipv4:" + rootAddr, Transport: "TCP", HostIP: "127.0.0.1", Port: rootTCPPort, ServerPID: 31001, ServerProc: "OrderService", IsLocal: true},
				},
			},
			epTenantA: {
				DiscoveryMode: "CROSTCP_RPCMON",
				CSGEndpoints:  []agentproto.CSGEndpointInfo{{ListenIP: "127.0.0.1", WorkDir: "/home/tenant-a/SW", Source: "PROC_LISTEN"}},
				Services: []agentproto.CSGServiceInfo{
					{ServiceName: "OrderService-OrderService", Addr: "tcp://ipv4:" + tenantAAddr, Transport: "TCP", HostIP: "127.0.0.1", Port: tenantATCPPort, ServerPID: 32001, ServerProc: "OrderService", IsLocal: true},
				},
			},
		},
		procsByCSG: map[string][]agentproto.DiscoveredProcess{
			epRoot:    {{PID: 31001, ListenPort: rootTCPPort, ListenIP: "127.0.0.1", CSGEndpoint: epRoot, ExeName: "OrderService", Cmdline: "/home/root/SW/bin/OrderService --env=root", Transports: []string{"TCP"}}},
			epTenantA: {{PID: 32001, ListenPort: tenantATCPPort, ListenIP: "127.0.0.1", CSGEndpoint: epTenantA, ExeName: "OrderService", Cmdline: "/home/tenant-a/SW/bin/OrderService --env=tenant-a", Transports: []string{"TCP"}}},
		},
	}

	liveSvc := discovery.NewLiveDiscoveryService(db, fetcher)
	for _, ep := range []string{epRoot, epTenantA} {
		live, lErr := liveSvc.GetLiveDiscovery(ctx, agent.ID, ep, false, adminUser.ID, true)
		if lErr != nil || len(live.Processes) != 1 {
			t.Fatalf("GetLiveDiscovery(%s) failed: err=%v procs=%+v", ep, lErr, live)
		}
		res, eErr := discovery.Enroll(ctx, db, liveSvc, discovery.EnrollInput{
			AgentID: agent.ID, CSGAddr: ep,
			Items:      []discovery.EnrollItemInput{{ProcessKey: live.Processes[0].ProcessKey}},
			OperatorID: adminUser.ID, IsAdmin: true, BypassRateLimit: true,
		})
		if eErr != nil || len(res.Enrolled) != 1 {
			t.Fatalf("Enroll(%s) failed: err=%v res=%+v", ep, eErr, res)
		}
	}

	reconciler := discovery.NewPhysicalReconciler(db, liveSvc)
	if err := reconciler.ReconcileAgent(ctx, agent.ID); err != nil {
		t.Fatalf("ReconcileAgent failed: %v", err)
	}

	var procs []models.Process
	if err := db.Where("agent_id = ? AND arch_process_id = ?", agent.ID, archProc.ID).Order("csg_endpoint ASC").Find(&procs).Error; err != nil {
		t.Fatalf("query mounted processes failed: %v", err)
	}
	if len(procs) != 2 {
		t.Fatalf("expected 2 concurrent Process mounts for same ArchProcess, got %d (%+v)", len(procs), procs)
	}
	// 置为 READY 模拟探针已激活待命
	if err := db.Model(&models.Process{}).Where("agent_id = ?", agent.ID).Update("probe_status", models.ProbeStatusReady).Error; err != nil {
		t.Fatalf("mark READY failed: %v", err)
	}

	// 4. 创建黄金套件并通过 ReplayScheduler 指定 epTenantA 执行
	suite := models.GoldenSuite{
		ProductID: tree.Product.ID,
		Code:      "GS_DEMO_ADR37", Name: "多租户实测闭环套件", ArchProcessID: archProc.ID,
		Status: models.GoldenSuiteStatusActive, ItemCount: 1, CreatedBy: adminUser.ID, UpdatedBy: adminUser.ID,
	}
	if err := db.Create(&suite).Error; err != nil {
		t.Fatalf("create suite failed: %v", err)
	}
	reqPayload, _ := proto.Marshal(&orderpb.CreateOrderReq{UserId: "u-37", SkuId: "sku-1", Quantity: 1})
	rspPayload, _ := proto.Marshal(&orderpb.CreateOrderRsp{Code: 0, OrderId: "TENANT-A-ORD", Status: "CREATED"})
	reqPkt := crosframe.BuildReqPacket(1, "OrderService-OrderService", "CreateOrder", nil, reqPayload)
	rspPkt := crosframe.BuildRspPacket(1, "OrderService-OrderService", "CreateOrder", 0, nil, rspPayload)
	if err := db.Create(&models.GoldenSuiteItem{
		SuiteID: suite.ID, OrderNo: 1, Name: "CreateOrderCase",
		ServiceName: "OrderService-OrderService", Operation: "CreateOrder",
		RawReqPacket: reqPkt, RawRspPacket: rspPkt,
	}).Error; err != nil {
		t.Fatalf("create golden item failed: %v", err)
	}

	decReg, err := decoder.NewRegistry(db)
	if err != nil {
		t.Fatalf("NewRegistry failed: %v", err)
	}
	sched := diff.NewReplayScheduler(db, decReg)
	task, err := sched.ExecuteGoldenSuiteWithOptions(ctx, suite.ID, agent.ID, "MANUAL", adminUser.ID, true, 5000, diff.GoldenSuiteExecOptions{
		CSGStrategy: "PASSTHROUGH",
		CSGAddr:     epTenantA,
	})
	if err != nil {
		t.Fatalf("ExecuteGoldenSuiteWithOptions failed: %v", err)
	}

	if tenantAHits.Load() != 1 || rootHits.Load() != 0 {
		t.Fatalf("expected request routed exclusively to sutTenantA (root=%d tenantA=%d)", rootHits.Load(), tenantAHits.Load())
	}
	if task.ResolvedCSGEndpoint != epTenantA || task.ResolveSource != agentproto.ResolveSourceCSGSub ||
		task.ResolvedDialAddr != tenantAAddr || task.ResolvedTransport != "TCP" ||
		task.RegisteredDialAddr != tenantAAddr || task.DialTargetAdapted {
		t.Fatalf("unexpected D5 promoted columns on ReplayTask: %+v", task)
	}

	filtered, total, err := sched.ListTasks(ctx, diff.ReplayTaskListQuery{
		ResolvedCSGEndpoint: epTenantA,
		ResolveSource:       agentproto.ResolveSourceCSGSub,
	}, adminUser.ID, true)
	if err != nil || total != 1 || len(filtered) != 1 || filtered[0].ID != task.ID {
		t.Fatalf("expected ListTasks filter to return task %d, got err=%v total=%d items=%+v", task.ID, err, total, filtered)
	}
}

package callgraph

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"testing"
	"time"

	"code-contract/internal/testutil"
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"gorm.io/datatypes"
)

// T-M13-05: DOTR 建树、并发/补偿分类与破环防爆
func TestCallGraph_DOTR_BuildTree_Parallel_Compensation_AndCycleProtection(t *testing.T) {
	traceID := "trace-ord-001"
	tBase := int64(1700000000000000000)

	// 1. 构造三级调用集:
	// Root INGRESS: CreateOrder (SpanID: span-1, FatherSpanID: "")
	//   Child 1 EGRESS: LockStock (SpanID: span-2, FatherSpanID: span-1, t=tBase+10ms, dur=20ms) -> 失败 (status_code=500)
	//   Child 2 EGRESS: QueryCoupon (SpanID: span-3, FatherSpanID: span-1, t=tBase+15ms, dur=10ms) -> 与 Child 1 时间重叠 (PARALLEL)
	//   Child 3 EGRESS: ReleaseStock (SpanID: span-4, FatherSpanID: span-1, t=tBase+35ms, dur=10ms) -> 前序失败后的补偿 (COMPENSATION)
	latRoot := int64(60000)
	lat1 := int64(20000)
	lat2 := int64(10000)
	lat3 := int64(10000)

	rspT0 := tBase + latRoot*1000
	rspT1 := tBase + 10_000_000 + lat1*1000
	rspT2 := tBase + 15_000_000 + lat2*1000
	rspT3 := tBase + 35_000_000 + lat3*1000

	records := []models.RpcRecord{
		{
			ID:              101,
			SessionID:       1,
			SeqNo:           1,
			ProcessID:       10,
			Direction:       "INGRESS",
			ServiceName:     "OrderService",
			Operation:       "CreateOrder",
			TraceID:         traceID,
			SpanID:          "span-1",
			FatherSpanID:    "",
			ReqCapturedAtNs: tBase,
			RspCapturedAtNs: &rspT0,
			LatencyUs:       &latRoot,
			StatusCode:      models.U64Numeric(0),
			CreatedAt:       time.Now(),
		},
		{
			ID:              102,
			SessionID:       1,
			SeqNo:           2,
			ProcessID:       10,
			Direction:       "EGRESS",
			ServiceName:     "StockService",
			Operation:       "LockStock",
			TraceID:         traceID,
			SpanID:          "span-2",
			FatherSpanID:    "span-1",
			ReqCapturedAtNs: tBase + 10_000_000,
			RspCapturedAtNs: &rspT1,
			LatencyUs:       &lat1,
			StatusCode:      models.U64Numeric(500), // 协议错误
			CreatedAt:       time.Now(),
		},
		{
			ID:              103,
			SessionID:       1,
			SeqNo:           3,
			ProcessID:       10,
			Direction:       "EGRESS",
			ServiceName:     "CouponService",
			Operation:       "QueryCoupon",
			TraceID:         traceID,
			SpanID:          "span-3",
			FatherSpanID:    "span-1",
			ReqCapturedAtNs: tBase + 15_000_000, // 与 102 重叠 (10ms+20ms=30ms, 15ms < 30ms-50us)
			RspCapturedAtNs: &rspT2,
			LatencyUs:       &lat2,
			StatusCode:      models.U64Numeric(0),
			CreatedAt:       time.Now(),
		},
		{
			ID:              104,
			SessionID:       1,
			SeqNo:           4,
			ProcessID:       10,
			Direction:       "EGRESS",
			ServiceName:     "StockService",
			Operation:       "ReleaseStock", // 命中补偿方法名正则且发生在前序失败之后
			TraceID:         traceID,
			SpanID:          "span-4",
			FatherSpanID:    "span-1",
			ReqCapturedAtNs: tBase + 35_000_000,
			RspCapturedAtNs: &rspT3,
			LatencyUs:       &lat3,
			StatusCode:      models.U64Numeric(0),
			CreatedAt:       time.Now(),
		},
	}

	trees := BuildCallChains(nil, records, nil, nil)
	if len(trees) != 1 {
		t.Fatalf("expected 1 tree group, got %d", len(trees))
	}

	group := trees[0]
	if group.RootRecordID != "101" {
		t.Errorf("expected root record ID 101, got %s", group.RootRecordID)
	}
	if len(group.Root.Children) != 3 {
		t.Fatalf("expected 3 children, got %d", len(group.Root.Children))
	}

	// 断言兄弟关系
	c1 := group.Root.Children[0]
	c2 := group.Root.Children[1]
	c3 := group.Root.Children[2]

	if c1.Record.ID != "102" || c1.SiblingRelation != SiblingSequential {
		t.Errorf("child 1 expected SEQUENTIAL, got id=%s relation=%s", c1.Record.ID, c1.SiblingRelation)
	}
	if c2.Record.ID != "103" || c2.SiblingRelation != SiblingParallel {
		t.Errorf("child 2 expected PARALLEL, got id=%s relation=%s", c2.Record.ID, c2.SiblingRelation)
	}
	if c3.Record.ID != "104" || c3.SiblingRelation != SiblingCompensation {
		t.Errorf("child 3 expected COMPENSATION, got id=%s relation=%s", c3.Record.ID, c3.SiblingRelation)
	}

	// 断言瀑布百分比有效区间 [0, 100]
	if group.Root.WaterfallOffsetPct != 0 || group.Root.WaterfallWidthPct <= 0 {
		t.Errorf("invalid root waterfall: offset=%.2f width=%.2f", group.Root.WaterfallOffsetPct, group.Root.WaterfallWidthPct)
	}
	if c1.WaterfallOffsetPct < 0 || c1.WaterfallWidthPct <= 0 {
		t.Errorf("invalid c1 waterfall: offset=%.2f width=%.2f", c1.WaterfallOffsetPct, c1.WaterfallWidthPct)
	}

	// 2. 构造恶意环路 SpanA <-> SpanB 与 30 层超深链
	loopRecords := []models.RpcRecord{
		{
			ID:              201,
			SessionID:       2,
			SeqNo:           1,
			ProcessID:       10,
			Direction:       "INGRESS",
			ServiceName:     "LoopService",
			Operation:       "Entry",
			TraceID:         "trace-loop",
			SpanID:          "span-root",
			FatherSpanID:    "",
			ReqCapturedAtNs: tBase,
			CreatedAt:       time.Now(),
		},
		{
			ID:              202,
			SessionID:       2,
			SeqNo:           2,
			ProcessID:       10,
			Direction:       "EGRESS",
			ServiceName:     "LoopService",
			Operation:       "StepA",
			TraceID:         "trace-loop",
			SpanID:          "span-A",
			FatherSpanID:    "span-B", // 互环 A->B
			ReqCapturedAtNs: tBase + 1000,
			CreatedAt:       time.Now(),
		},
		{
			ID:              203,
			SessionID:       2,
			SeqNo:           3,
			ProcessID:       10,
			Direction:       "EGRESS",
			ServiceName:     "LoopService",
			Operation:       "StepB",
			TraceID:         "trace-loop",
			SpanID:          "span-B",
			FatherSpanID:    "span-A", // 互环 B->A
			ReqCapturedAtNs: tBase + 2000,
			CreatedAt:       time.Now(),
		},
	}

	// 补充 30 层超深链挂在 span-root 下
	prevSpan := "span-root"
	for depth := 1; depth <= 30; depth++ {
		curSpan := fmt.Sprintf("deep-%d", depth)
		loopRecords = append(loopRecords, models.RpcRecord{
			ID:              uint64(300 + depth),
			SessionID:       2,
			SeqNo:           int64(10 + depth),
			ProcessID:       10,
			Direction:       "EGRESS",
			ServiceName:     "DeepService",
			Operation:       fmt.Sprintf("Depth_%d", depth),
			TraceID:         "trace-loop",
			SpanID:          curSpan,
			FatherSpanID:    prevSpan,
			ReqCapturedAtNs: tBase + int64(depth)*10000,
			CreatedAt:       time.Now(),
		})
		prevSpan = curSpan
	}

	// 执行建树，必须在毫秒内返回且不崩溃、不无限递归
	start := time.Now()
	loopTrees := BuildCallChains(nil, loopRecords, nil, nil)
	duration := time.Since(start)

	if duration > 1*time.Second {
		t.Fatalf("tree build took too long: %v, possible cycle hang", duration)
	}

	// 验证最大深度不超过 MaxTreeDepth (16)
	var maxDepthFound int
	var checkMaxDepth func(n *CallChainNodeDTO)
	checkMaxDepth = func(n *CallChainNodeDTO) {
		if n.Depth > maxDepthFound {
			maxDepthFound = n.Depth
		}
		for i := range n.Children {
			checkMaxDepth(&n.Children[i])
		}
	}
	for i := range loopTrees {
		checkMaxDepth(&loopTrees[i].Root)
	}

	if maxDepthFound > MaxTreeDepth {
		t.Errorf("max depth %d exceeded limit %d", maxDepthFound, MaxTreeDepth)
	}
}

// T-M13-06: 多进程 EgressProxy 跨跳缝合
func TestCallGraph_CrossProcessHopStitching(t *testing.T) {
	tBase := int64(1700000000000000000)

	// 1. DOTR 精确跨跳缝合:
	// Proc_Order (EGRESS, EphemeralPort=51234) ➔ Proc_Inv (INGRESS, Port=58901)
	latEg := int64(3500)
	latIn := int64(2800)
	rspEg := tBase + latEg*1000
	rspIn := tBase + 300_000 + latIn*1000

	dotrRecords := []models.RpcRecord{
		{
			ID:              401,
			SessionID:       10,
			SeqNo:           1,
			ProcessID:       11, // Proc_Order
			Direction:       "EGRESS",
			ServiceName:     "dophi.inventory.v1.InventoryService",
			Operation:       "LockStock",
			TraceID:         "trace-stitch-1",
			SpanID:          "span-stitch-1",
			FatherSpanID:    "span-root",
			SrcAddr:         "127.0.0.1:51234",
			DstAddr:         "127.0.0.1:58901",
			ReqCapturedAtNs: tBase,
			RspCapturedAtNs: &rspEg,
			LatencyUs:       &latEg,
			StatusCode:      models.U64Numeric(0),
			CreatedAt:       time.Now(),
		},
		{
			ID:              402,
			SessionID:       10,
			SeqNo:           2,
			ProcessID:       12, // Proc_Inv
			Direction:       "INGRESS",
			ServiceName:     "dophi.inventory.v1.InventoryService",
			Operation:       "LockStock",
			TraceID:         "trace-stitch-1",
			SpanID:          "span-stitch-1", // 同 Trace 同 Span
			FatherSpanID:    "span-root",
			SrcAddr:         "127.0.0.1:51234",
			DstAddr:         "127.0.0.1:58901",
			ReqCapturedAtNs: tBase + 300_000, // 300μs 后到达下游
			RspCapturedAtNs: &rspIn,
			LatencyUs:       &latIn,
			StatusCode:      models.U64Numeric(0),
			CreatedAt:       time.Now(),
		},
	}

	hydrated := HydrateRecords(nil, nil, dotrRecords)
	hMap := make(map[uint64]*RpcRecordSummary)
	for i := range dotrRecords {
		hMap[dotrRecords[i].ID] = &hydrated[i]
	}

	stitchedMap, netHopMap, confMap, consumed := StitchCrossHops(dotrRecords, hMap)
	if stitchedMap[401] == nil {
		t.Fatalf("expected record 401 to be stitched")
	}
	if stitchedMap[401].ID != "402" {
		t.Errorf("expected stitched ingress ID 402, got %s", stitchedMap[401].ID)
	}
	if !consumed[402] {
		t.Errorf("expected ingress 402 to be marked consumed")
	}
	if confMap[401] != ConfidenceDOTRExact {
		t.Errorf("expected confidence DOTR_EXACT, got %s", confMap[401])
	}
	expectedHopUs := latEg - latIn // 3500 - 2800 = 700us
	if netHopMap[401] != expectedHopUs {
		t.Errorf("expected netHopUs=%d, got %d", expectedHopUs, netHopMap[401])
	}

	// 2. 无 Trace 场景下的 SHA256 指纹兜底缝合
	reqPayload := []byte(`{"sku_id":"SKU_888","count":2}`)
	hash := sha256.Sum256(reqPayload)
	hashHex := hex.EncodeToString(hash[:])

	fpRecords := []models.RpcRecord{
		{
			ID:               501,
			SessionID:        20,
			SeqNo:            1,
			ProcessID:        21,
			Direction:        "EGRESS",
			ServiceName:      "ConfigService",
			Operation:        "GetConfig",
			TraceID:          "", // 无 Trace
			SpanID:           "",
			SrcAddr:          "192.168.1.10:43210",
			DstAddr:          "192.168.1.20:8090",
			ReqPayloadSHA256: hashHex,
			ReqCapturedAtNs:  tBase,
			LatencyUs:        &latEg,
			StatusCode:       models.U64Numeric(0),
			CreatedAt:        time.Now(),
		},
		{
			ID:               502,
			SessionID:        20,
			SeqNo:            2,
			ProcessID:        22,
			Direction:        "INGRESS",
			ServiceName:      "ConfigService",
			Operation:        "GetConfig",
			TraceID:          "", // 无 Trace
			SpanID:           "",
			SrcAddr:          "192.168.1.10:43210",
			DstAddr:          "192.168.1.20:8090",
			ReqPayloadSHA256: hashHex,
			ReqCapturedAtNs:  tBase + 2_000_000, // 2ms 延迟 (<= 50ms)
			LatencyUs:        &latIn,
			StatusCode:       models.U64Numeric(0),
			CreatedAt:        time.Now(),
		},
	}

	fpHydrated := HydrateRecords(nil, nil, fpRecords)
	fpHMap := make(map[uint64]*RpcRecordSummary)
	for i := range fpRecords {
		fpHMap[fpRecords[i].ID] = &fpHydrated[i]
	}

	fpStitched, _, fpConf, fpConsumed := StitchCrossHops(fpRecords, fpHMap)
	if fpStitched[501] == nil || fpStitched[501].ID != "502" {
		t.Fatalf("expected fingerprint stitch 501 -> 502")
	}
	if !fpConsumed[502] {
		t.Errorf("expected 502 to be consumed")
	}
	if fpConf[501] != ConfidenceFingerprintInferred {
		t.Errorf("expected FINGERPRINT_INFERRED, got %s", fpConf[501])
	}
}

// T-M13-07: 参数血缘与跨调用链实体链
func TestCallGraph_ParameterLineage_AndEntityLifecycleChains(t *testing.T) {
	// 1. 单条调用链内参数传递血缘
	pldLock := []byte(`{"req":{"sku_id":"SKU-1001","qty":1},"rsp":{"code":0,"lock_id":"LK_778899","status":"LOCKED"}}`)
	pldConfirm := []byte(`{"req":{"lock_id":"LK_778899","user_id":"U123","flag":true,"count":1},"rsp":{"code":0,"success":true}}`)

	singleTxRecords := []models.RpcRecord{
		{
			ID:          601,
			SeqNo:       1,
			PayloadJSON: datatypes.JSON(pldLock),
			CreatedAt:   time.Now(),
		},
		{
			ID:          602,
			SeqNo:       2,
			PayloadJSON: datatypes.JSON(pldConfirm),
			CreatedAt:   time.Now(),
		},
	}

	lineages := ExtractParameterLineage(singleTxRecords)
	if len(lineages) == 0 {
		t.Fatalf("expected parameter lineage edges, got none")
	}

	// 验证精确匹配到了 lock_id = "LK_778899"
	foundLockLineage := false
	for _, l := range lineages {
		if l.FromRecordID == "601" && l.ToRecordID == "602" && l.SampleValue == "LK_778899" {
			foundLockLineage = true
			if l.FromFieldPath != "rsp.lock_id" || l.ToFieldPath != "req.lock_id" {
				t.Errorf("unexpected field paths: from=%s to=%s", l.FromFieldPath, l.ToFieldPath)
			}
		}
		// 断言低熵值未生成血缘
		if l.SampleValue == "true" || l.SampleValue == "1" || l.SampleValue == "0" {
			t.Errorf("low entropy value leaked into lineage: %s", l.SampleValue)
		}
	}

	if !foundLockLineage {
		t.Errorf("did not find expected lock_id lineage edge")
	}

	// 2. 跨调用链实体链与噪声过滤:
	// Tx 1: CreateOrder (rsp 产出 order_id="ORD_9981", user_id="U123") -> PRODUCER
	// Tx 2: GetOrder (req 消费 order_id="ORD_9981", user_id="U123") -> CONSUMER
	// Tx 3: CancelOrder (req 消费 order_id="ORD_9981", user_id="U123") -> CONSUMER
	pldCreate := []byte(`{"req":{"amount":99},"rsp":{"order_id":"ORD_9981","user_id":"U123"}}`)
	pldGet := []byte(`{"req":{"order_id":"ORD_9981","user_id":"U123"},"rsp":{"status":"PENDING"}}`)
	pldCancel := []byte(`{"req":{"order_id":"ORD_9981","user_id":"U123"},"rsp":{"status":"CANCELLED"}}`)

	multiTxRecords := []models.RpcRecord{
		{
			ID:          701,
			SeqNo:       1,
			Operation:   "CreateOrder",
			PayloadJSON: datatypes.JSON(pldCreate),
			CreatedAt:   time.Now(),
		},
		{
			ID:          702,
			SeqNo:       2,
			Operation:   "GetOrder",
			PayloadJSON: datatypes.JSON(pldGet),
			CreatedAt:   time.Now(),
		},
		{
			ID:          703,
			SeqNo:       3,
			Operation:   "CancelOrder",
			PayloadJSON: datatypes.JSON(pldCancel),
			CreatedAt:   time.Now(),
		},
	}

	chains := BuildEntityChains(multiTxRecords)
	if len(chains) == 0 {
		t.Fatalf("expected entity chains, got none")
	}

	var orderChain *EntityLifecycleChainDTO
	for i := range chains {
		if chains[i].FieldName == "order_id" && chains[i].EntityValue == "ORD_9981" {
			orderChain = &chains[i]
		}
		// 断言 user_id 被噪声词表过滤
		if chains[i].FieldName == "user_id" {
			t.Errorf("user_id should be filtered by noise blacklist")
		}
	}

	if orderChain == nil {
		t.Fatalf("expected order_id entity chain not found")
	}

	if len(orderChain.Steps) != 3 {
		t.Fatalf("expected 3 steps in orderChain, got %d", len(orderChain.Steps))
	}

	if orderChain.Steps[0].Role != "PRODUCER" || orderChain.Steps[0].Operation != "CreateOrder" {
		t.Errorf("step 0 expected PRODUCER CreateOrder, got role=%s op=%s", orderChain.Steps[0].Role, orderChain.Steps[0].Operation)
	}
	if orderChain.Steps[1].Role != "CONSUMER" || orderChain.Steps[1].Operation != "GetOrder" {
		t.Errorf("step 1 expected CONSUMER GetOrder, got role=%s op=%s", orderChain.Steps[1].Role, orderChain.Steps[1].Operation)
	}
	if orderChain.Steps[2].Role != "CONSUMER" || orderChain.Steps[2].Operation != "CancelOrder" {
		t.Errorf("step 2 expected CONSUMER CancelOrder, got role=%s op=%s", orderChain.Steps[2].Role, orderChain.Steps[2].Operation)
	}
}

// AC-01: 树构建水合透传真实 db 实例，断言 Record.SrcModuleName 与 DstModuleName 正确填充
func TestBuildCallChains_WithDBHydration(t *testing.T) {
	db := testutil.SetupContractDB(t)

	// 1. 创建平台产品树（产品 -> 子系统 -> 功能组 -> 模块）
	prod := models.PlatformArchElement{Identifier: "PROD_HYDRATE", NameCn: "水合产品", NameEn: "PROD_HYDRATE", Type: models.ArchElemTypeProduct}
	if err := db.Create(&prod).Error; err != nil {
		t.Fatalf("创建产品失败: %v", err)
	}
	subsystem := models.PlatformArchElement{Identifier: "COMMERCE", NameCn: "电商交易子系统", NameEn: "COMMERCE", Type: models.ArchElemTypeSubsystem, ParentID: models.UintPtr(prod.ID)}
	if err := db.Create(&subsystem).Error; err != nil {
		t.Fatalf("创建子系统失败: %v", err)
	}
	fnGroup := models.PlatformArchElement{Identifier: "COMM_FN", NameCn: "电商功能组", NameEn: "COMM_FN", Type: models.ArchElemTypeGroup, ParentID: models.UintPtr(subsystem.ID)}
	if err := db.Create(&fnGroup).Error; err != nil {
		t.Fatalf("创建功能组失败: %v", err)
	}

	// 2. 创建进程组与架构进程蓝图
	pgrp := models.ArchProcessGroup{ProductID: prod.ID, Code: "PGRP_TEST", Name: "测试进程组"}
	if err := db.Create(&pgrp).Error; err != nil {
		t.Fatalf("创建进程组失败: %v", err)
	}
	archOrder := models.ArchProcess{ProductID: prod.ID, GroupID: models.Uint64Ptr(pgrp.ID), Code: "order-svc", Name: "订单交易服务"}
	if err := db.Create(&archOrder).Error; err != nil {
		t.Fatalf("创建架构进程失败: %v", err)
	}

	// 3. 创建测试模块及 N:M 进程绑定
	modOrder := models.PlatformArchElement{Identifier: "MOD_ORDER", NameCn: "订单交易核心模块", NameEn: "MOD_ORDER", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(fnGroup.ID)}
	modStock := models.PlatformArchElement{Identifier: "MOD_STOCK", NameCn: "仓储库存履约模块", NameEn: "MOD_STOCK", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(fnGroup.ID)}
	if err := db.Create(&modOrder).Error; err != nil {
		t.Fatalf("创建模块 modOrder 失败: %v", err)
	}
	if err := db.Create(&modStock).Error; err != nil {
		t.Fatalf("创建模块 modStock 失败: %v", err)
	}
	if _, err := models.EnsureArchProfile(db, prod.ID, modOrder, 1); err != nil {
		t.Fatalf("创建 modOrder ArchProfile 失败: %v", err)
	}
	if _, err := models.EnsureArchProfile(db, prod.ID, modStock, 1); err != nil {
		t.Fatalf("创建 modStock ArchProfile 失败: %v", err)
	}
	if err := db.Create(&models.ModuleProcessBinding{
		ProductID:       prod.ID,
		ModuleElementID: modOrder.ID,
		ArchProcessID:   archOrder.ID,
		BindingSource:   models.BindingSourceManual,
	}).Error; err != nil {
		t.Fatalf("创建 ModuleProcessBinding 失败: %v", err)
	}

	// 4. 创建物理 Agent 与 Process 实例
	agent := models.Agent{ProductID: prod.ID, Name: "agt-test", Endpoint: "127.0.0.1:8090", Status: models.AgentStatusOnline, Scope: models.ScopeShared}
	if err := db.Create(&agent).Error; err != nil {
		t.Fatalf("创建 Agent 失败: %v", err)
	}
	procOrder := models.Process{AgentID: agent.ID, ArchProcessID: archOrder.ID, EffectiveListenPort: 9001}
	if err := db.Create(&procOrder).Error; err != nil {
		t.Fatalf("创建 Process 失败: %v", err)
	}

	targetProcIDs, _ := json.Marshal([]uint64{procOrder.ID})
	session := models.RecordingSession{
		ProductID:        prod.ID,
		SessionNo:        "REC_TEST_HYDRATE",
		Name:             "水合测试会话",
		Scope:            models.ScopeShared,
		Status:           models.SessionStatusCompleted,
		TargetProcessIDs: datatypes.JSON(targetProcIDs),
	}
	if err := db.Create(&session).Error; err != nil {
		t.Fatalf("创建 Session 失败: %v", err)
	}

	// 5. 构造 records
	modOrderID := uint64(modOrder.ID)
	modStockID := uint64(modStock.ID)
	lat := int64(15000)
	rspT := int64(1700000000015000000)
	records := []models.RpcRecord{
		{
			ID:              201,
			ProductID:       prod.ID,
			SessionID:       session.ID,
			ProcessID:       procOrder.ID,
			TraceID:         "trace-hydrate-01",
			SpanID:          "span-root",
			Direction:       "INGRESS",
			ServiceName:     "demo.order.OrderService",
			Operation:       "CreateOrder",
			SrcModuleID:     nil, // 外部请求
			DstModuleID:     &modOrderID,
			ReqCapturedAtNs: 1700000000000000000,
			RspCapturedAtNs: &rspT,
			LatencyUs:       &lat,
			StatusCode:      models.U64Numeric(0),
			CreatedAt:       time.Now(),
		},
		{
			ID:              202,
			ProductID:       prod.ID,
			SessionID:       session.ID,
			ProcessID:       procOrder.ID,
			TraceID:         "trace-hydrate-01",
			SpanID:          "span-child",
			FatherSpanID:    "span-root",
			Direction:       "EGRESS",
			ServiceName:     "demo.inventory.InventoryService",
			Operation:       "LockStock",
			SrcModuleID:     &modOrderID,
			DstModuleID:     &modStockID,
			ReqCapturedAtNs: 1700000000005000000,
			RspCapturedAtNs: &rspT,
			LatencyUs:       &lat,
			StatusCode:      models.U64Numeric(0),
			CreatedAt:       time.Now(),
		},
	}

	trees := BuildCallChains(db, records, &session, nil)
	if len(trees) != 1 {
		t.Fatalf("expected 1 tree, got %d", len(trees))
	}

	root := trees[0].Root

	// 断言根节点 (INGRESS)
	if root.Record.DstModuleName != "订单交易核心模块" {
		t.Errorf("expected DstModuleName '订单交易核心模块', got '%s'", root.Record.DstModuleName)
	}
	if root.Record.ProcessName != "订单交易服务" {
		t.Errorf("expected ProcessName '订单交易服务', got '%s'", root.Record.ProcessName)
	}
	if root.Record.ArchProcessName != "订单交易服务" {
		t.Errorf("expected ArchProcessName '订单交易服务', got '%s'", root.Record.ArchProcessName)
	}

	// 断言子节点 (EGRESS)
	if len(root.Children) != 1 {
		t.Fatalf("expected 1 child, got %d", len(root.Children))
	}
	child := root.Children[0]
	if child.Record.SrcModuleName != "订单交易核心模块" {
		t.Errorf("expected child SrcModuleName '订单交易核心模块', got '%s'", child.Record.SrcModuleName)
	}
	if child.Record.DstModuleName != "仓储库存履约模块" {
		t.Errorf("expected child DstModuleName '仓储库存履约模块', got '%s'", child.Record.DstModuleName)
	}
}

func TestOrderSequenceParticipants_LeftToRightAndCycleHandling(t *testing.T) {
	countBackwardEdges := func(participants []SequenceParticipantDTO, steps []SequenceStepDTO) int {
		pos := make(map[string]int, len(participants))
		for i, p := range participants {
			pos[p.ParticipantKey] = i
		}
		bw := 0
		for _, s := range steps {
			if s.FromParticipant == s.ToParticipant {
				continue
			}
			if pos[s.FromParticipant] > pos[s.ToParticipant] {
				bw++
			}
		}
		return bw
	}

	assertOrder := func(name string, got []SequenceParticipantDTO, want []string) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("%s: participant count mismatch: got %d (%+v), want %d (%v)", name, len(got), got, len(want), want)
		}
		for i, k := range want {
			if got[i].ParticipantKey != k {
				t.Fatalf("%s: index %d got %s, want %s (full=%v)", name, i, got[i].ParticipantKey, k, got)
			}
		}
	}

	// 场景 1: 根为 EGRESS 跨跳缝合，包含未被引用的幽灵 caller:client
	s1Map := map[string]*SequenceParticipantDTO{
		"caller:client": {ParticipantKey: "caller:client", Title: "外部调用方", Kind: "EXTERNAL_CALLER"},
		"proc:1":        {ParticipantKey: "proc:1", Title: "client", Kind: "MONITORED_PROCESS"},
		"proc:2":        {ParticipantKey: "proc:2", Title: "backend-order", Kind: "MONITORED_PROCESS"},
		"proc:3":        {ParticipantKey: "proc:3", Title: "backend-inventory", Kind: "MONITORED_PROCESS"},
		"proc:4":        {ParticipantKey: "proc:4", Title: "backend-account", Kind: "MONITORED_PROCESS"},
	}
	s1Steps := []SequenceStepDTO{
		{StepIndex: 1, FromParticipant: "proc:1", ToParticipant: "proc:2"},
		{StepIndex: 2, FromParticipant: "proc:2", ToParticipant: "proc:3"},
		{StepIndex: 3, FromParticipant: "proc:2", ToParticipant: "proc:4"},
	}
	s1Got := orderSequenceParticipants(s1Map, s1Steps)
	assertOrder("场景1-根EGRESS去幽灵", s1Got, []string{"proc:1", "proc:2", "proc:3", "proc:4"})
	if bw := countBackwardEdges(s1Got, s1Steps); bw != 0 {
		t.Errorf("场景1期望零逆向边，实际 %d", bw)
	}

	// 场景 2: 根为 INGRESS 时保留 caller:client 且排在首位
	s2Map := map[string]*SequenceParticipantDTO{
		"caller:client": {ParticipantKey: "caller:client", Title: "外部调用方", Kind: "EXTERNAL_CALLER"},
		"proc:10":       {ParticipantKey: "proc:10", Title: "order", Kind: "MONITORED_PROCESS"},
		"proc:11":       {ParticipantKey: "proc:11", Title: "inventory", Kind: "MONITORED_PROCESS"},
	}
	s2Steps := []SequenceStepDTO{
		{StepIndex: 1, FromParticipant: "caller:client", ToParticipant: "proc:10"},
		{StepIndex: 2, FromParticipant: "proc:10", ToParticipant: "proc:11"},
	}
	s2Got := orderSequenceParticipants(s2Map, s2Steps)
	assertOrder("场景2-根INGRESS", s2Got, []string{"caller:client", "proc:10", "proc:11"})
	if bw := countBackwardEdges(s2Got, s2Steps); bw != 0 {
		t.Errorf("场景2期望零逆向边，实际 %d", bw)
	}

	// 场景 3: 菱形/早跳深层下游 DAG (gw->cache, gw->order, order->cache) 应排为 [gw, order, cache]
	s3Map := map[string]*SequenceParticipantDTO{
		"gw":    {ParticipantKey: "gw", Title: "gw"},
		"cache": {ParticipantKey: "cache", Title: "cache"},
		"order": {ParticipantKey: "order", Title: "order"},
	}
	s3Steps := []SequenceStepDTO{
		{StepIndex: 1, FromParticipant: "gw", ToParticipant: "cache"},
		{StepIndex: 2, FromParticipant: "gw", ToParticipant: "order"},
		{StepIndex: 3, FromParticipant: "order", ToParticipant: "cache"},
	}
	s3Got := orderSequenceParticipants(s3Map, s3Steps)
	assertOrder("场景3-菱形DAG", s3Got, []string{"gw", "order", "cache"})
	if bw := countBackwardEdges(s3Got, s3Steps); bw != 0 {
		t.Errorf("场景3期望零逆向边，实际 %d", bw)
	}

	// 场景 4: 回调环 (client->A, A->B x2, B->A x1) 应排为 [client, A, B] 且仅 1 条逆向边
	s4Map := map[string]*SequenceParticipantDTO{
		"client": {ParticipantKey: "client", Title: "client"},
		"A":      {ParticipantKey: "A", Title: "A"},
		"B":      {ParticipantKey: "B", Title: "B"},
	}
	s4Steps := []SequenceStepDTO{
		{StepIndex: 1, FromParticipant: "client", ToParticipant: "A"},
		{StepIndex: 2, FromParticipant: "A", ToParticipant: "B"},
		{StepIndex: 3, FromParticipant: "A", ToParticipant: "B"},
		{StepIndex: 4, FromParticipant: "B", ToParticipant: "A"},
	}
	s4Got := orderSequenceParticipants(s4Map, s4Steps)
	assertOrder("场景4-回调环", s4Got, []string{"client", "A", "B"})
	if bw := countBackwardEdges(s4Got, s4Steps); bw != 1 {
		t.Errorf("场景4期望最小逆向边 1，实际 %d", bw)
	}

	// 场景 5: 多次调用保持 100% 确定性，不受 Go map 遍历随机性影响
	for i := 0; i < 50; i++ {
		again := orderSequenceParticipants(s1Map, s1Steps)
		assertOrder("场景5-确定性", again, []string{"proc:1", "proc:2", "proc:3", "proc:4"})
	}

	// 场景 6: 进程副标题地址解析（纯 EGRESS 取 SrcAddr；混合时优先保留 INGRESS 的 DstAddr）
	sub1, fromIn1 := resolveMonitoredProcessSubtitle("", false, models.RpcRecord{
		Direction: "EGRESS",
		SrcAddr:   "127.0.0.1:9001",
		DstAddr:   "127.0.0.1:9003",
	})
	if sub1 != "127.0.0.1:9001" || fromIn1 {
		t.Errorf("纯 EGRESS 期望取 SrcAddr 127.0.0.1:9001 且 fromIngress=false，实际 %s %v", sub1, fromIn1)
	}

	sub2, fromIn2 := resolveMonitoredProcessSubtitle(sub1, fromIn1, models.RpcRecord{
		Direction: "INGRESS",
		SrcAddr:   "127.0.0.1:55766",
		DstAddr:   "127.0.0.1:9002",
	})
	if sub2 != "127.0.0.1:9002" || !fromIn2 {
		t.Errorf("INGRESS 应覆盖 EGRESS SrcAddr 为监听 DstAddr 127.0.0.1:9002，实际 %s %v", sub2, fromIn2)
	}

	sub3, fromIn3 := resolveMonitoredProcessSubtitle(sub2, fromIn2, models.RpcRecord{
		Direction: "EGRESS",
		SrcAddr:   "127.0.0.1:51234",
		DstAddr:   "127.0.0.1:9003",
	})
	if sub3 != "127.0.0.1:9002" || !fromIn3 {
		t.Errorf("已有 INGRESS 地址时后续 EGRESS 不得覆盖，实际 %s %v", sub3, fromIn3)
	}
}

func TestCallGraph_NoiseFiltering_Folding_SelfExec_AndExceptionOverride(t *testing.T) {
	tBase := int64(1700000000000000000)
	latRoot := int64(10000)
	latLog1 := int64(2000)
	latLog2 := int64(1000)
	latLogErr := int64(500)
	latNoiseRoot := int64(400)

	records := []models.RpcRecord{
		// 1. 业务根调用
		{
			ID: 1, SessionID: 99, SeqNo: 1, ProcessID: 10, Direction: "INGRESS",
			ExchangeType: "UNARY", ServiceName: "biz.OrderService", Operation: "CreateOrder",
			TraceID: "trace-biz", SpanID: "s-root", FatherSpanID: "",
			ReqCapturedAtNs: tBase, LatencyUs: &latRoot, StatusCode: models.U64Numeric(0),
			CreatedAt: time.Now(),
		},
		// 1.1 两条正常 Log 子调用（应折叠，且耗时仍须从父 SelfExecUs 扣除）
		{
			ID: 2, SessionID: 99, SeqNo: 2, ProcessID: 10, Direction: "EGRESS",
			ExchangeType: "ONEWAY", ServiceName: "infra.LogService", Operation: "Write",
			TraceID: "trace-biz", SpanID: "s-log-1", FatherSpanID: "s-root",
			ReqCapturedAtNs: tBase + 1000, LatencyUs: &latLog1, StatusCode: models.U64Numeric(0),
			CreatedAt: time.Now(),
		},
		{
			ID: 3, SessionID: 99, SeqNo: 3, ProcessID: 10, Direction: "EGRESS",
			ExchangeType: "ONEWAY", ServiceName: "infra.LogService", Operation: "Write",
			TraceID: "trace-biz", SpanID: "s-log-2", FatherSpanID: "s-root",
			ReqCapturedAtNs: tBase + 4000, LatencyUs: &latLog2, StatusCode: models.U64Numeric(0),
			CreatedAt: time.Now(),
		},
		// 1.2 异常 Log 子调用（必须破格保留在 Children 中，不得折叠）
		{
			ID: 4, SessionID: 99, SeqNo: 4, ProcessID: 10, Direction: "EGRESS",
			ExchangeType: "UNARY", ServiceName: "infra.LogService", Operation: "FlushErr",
			TraceID: "trace-biz", SpanID: "s-log-err", FatherSpanID: "s-root",
			ReqCapturedAtNs: tBase + 6000, LatencyUs: &latLogErr, StatusCode: models.U64Numeric(500),
			CreatedAt: time.Now(),
		},
		// 2. 纯噪音独立根调用（在独立时间窗外，应整棵隐藏）
		{
			ID: 5, SessionID: 99, SeqNo: 5, ProcessID: 10, Direction: "EGRESS",
			ExchangeType: "ONEWAY", ServiceName: "infra.MonitorService", Operation: "Beat",
			TraceID: "trace-mon", SpanID: "s-mon", FatherSpanID: "",
			ReqCapturedAtNs: tBase + 20_000_000, LatencyUs: &latNoiseRoot, StatusCode: models.U64Numeric(0),
			CreatedAt: time.Now(),
		},
	}

	matcher := agentproto.NewNoiseMatcher([]string{"*LogService*", "*MonitorService*"})
	res := BuildCallChainsWithStats(nil, records, nil, &TreeFilterOptions{
		HideNoise:    true,
		NoiseMatcher: matcher,
	})

	if res.HiddenNoiseRootCount != 1 {
		t.Fatalf("expected 1 hidden noise root, got %d", res.HiddenNoiseRootCount)
	}
	if res.FoldedNoiseChildCount != 2 {
		t.Fatalf("expected 2 folded noise children, got %d", res.FoldedNoiseChildCount)
	}
	if len(res.Groups) != 1 {
		t.Fatalf("expected 1 visible root group, got %d", len(res.Groups))
	}

	root := res.Groups[0].Root
	if root.SelfExecUs == nil || *root.SelfExecUs != 6500 {
		t.Fatalf("expected SelfExecUs=6500 (10000 - 2000 - 1000 - 500), got %v", root.SelfExecUs)
	}
	if len(root.Children) != 1 || root.Children[0].Record.ID != "4" {
		t.Fatalf("expected only abnormal child id=4 to remain visible, got %+v", root.Children)
	}
	if !root.Children[0].Record.IsNoise {
		t.Fatalf("expected abnormal child id=4 to still carry is_noise=true badge")
	}
	if root.FoldedNoiseSummary == nil || root.FoldedNoiseSummary.TotalCount != 2 || root.FoldedNoiseSummary.TotalDurationUs != 3000 {
		t.Fatalf("unexpected FoldedNoiseSummary: %+v", root.FoldedNoiseSummary)
	}
	if len(root.FoldedNoiseChildren) != 2 {
		t.Fatalf("expected 2 FoldedNoiseChildren, got %d", len(root.FoldedNoiseChildren))
	}
}

func TestBuildCallChainSequenceWithOptions_HidesNoiseParticipants(t *testing.T) {
	db := testutil.SetupContractDB(t)

	tBase := int64(1700000000000000000)
	lat := int64(5000)
	latLog := int64(1000)
	recs := []models.RpcRecord{
		{
			ID: 901, SessionID: 88, SeqNo: 1, ProcessID: 1, Direction: "INGRESS",
			ExchangeType: "UNARY", ServiceName: "biz.PayService", Operation: "Pay",
			TraceID: "tr-seq-noise", SpanID: "sp-1", FatherSpanID: "",
			ReqCapturedAtNs: tBase, LatencyUs: &lat, StatusCode: models.U64Numeric(0),
			CreatedAt: time.Now(),
		},
		{
			ID: 902, SessionID: 88, SeqNo: 2, ProcessID: 1, Direction: "EGRESS",
			ExchangeType: "ONEWAY", ServiceName: "infra.LogService", Operation: "Log",
			TraceID: "tr-seq-noise", SpanID: "sp-2", FatherSpanID: "sp-1",
			ReqCapturedAtNs: tBase + 1000, LatencyUs: &latLog, StatusCode: models.U64Numeric(0),
			CreatedAt: time.Now(),
		},
	}
	for i := range recs {
		if err := db.Create(&recs[i]).Error; err != nil {
			t.Fatalf("insert record failed: %v", err)
		}
	}

	matcher := agentproto.NewNoiseMatcher([]string{"*LogService*"})
	dto, err := BuildCallChainSequenceWithOptions(db, 88, 901, 0, SequenceOptions{
		HideNoise:    true,
		NoiseMatcher: matcher,
	})
	if err != nil {
		t.Fatalf("BuildCallChainSequenceWithOptions failed: %v", err)
	}
	if dto.HiddenNoiseStepCount != 1 {
		t.Fatalf("expected HiddenNoiseStepCount=1, got %d", dto.HiddenNoiseStepCount)
	}
	if len(dto.Steps) != 1 {
		t.Fatalf("expected 1 visible step, got %d", len(dto.Steps))
	}
	for _, p := range dto.Participants {
		if p.ParticipantKey == "downstream:infra.LogService" {
			t.Fatalf("expected noise participant infra.LogService to be pruned")
		}
	}
}

func TestCallGraph_EntityKeyFilter_AndVisibleEntityChains(t *testing.T) {
	tBase := int64(1700000000000000000)
	lat := int64(5000)
	rspT := tBase + lat*1000

	records := []models.RpcRecord{
		// 树 A: meta 中的 field=val (根) + 跨跳缝合节点携带 field:val + PayloadJSON 回退实体
		{
			ID: 1001, SessionID: 1, SeqNo: 1, ProcessID: 10, Direction: "INGRESS",
			ExchangeType: "UNARY", ServiceName: "biz.OrderService", Operation: "CreateOrder",
			TraceID: "tr-a", SpanID: "sp-a-1", FatherSpanID: "",
			HeadersJSON:     datatypes.JSON(`{"meta":{"produced_entities":["biz_order_id=ORD-A-100"]}}`),
			PayloadJSON:     datatypes.JSON(`{"req":{"sku_id":"SKU-101"},"rsp":{"biz_order_id":"ORD-A-100"}}`),
			ReqCapturedAtNs: tBase, RspCapturedAtNs: &rspT, LatencyUs: &lat, StatusCode: models.U64Numeric(0),
			CreatedAt: time.Now(),
		},
		{
			ID: 1002, SessionID: 1, SeqNo: 2, ProcessID: 10, Direction: "EGRESS",
			ExchangeType: "UNARY", ServiceName: "biz.StockService", Operation: "LockStock",
			TraceID: "tr-a", SpanID: "sp-a-2", FatherSpanID: "sp-a-1",
			PayloadJSON:     datatypes.JSON(`{"req":{"sku_id":"SKU-101"},"rsp":{"lock_id":"LCK-A-200"}}`),
			ReqCapturedAtNs: tBase + 1_000_000, RspCapturedAtNs: &rspT, LatencyUs: &lat, StatusCode: models.U64Numeric(0),
			CreatedAt: time.Now(),
		},
		// 被 1002 跨跳缝合的下游 INGRESS，携带冒号格式实体 lock_note_id:NOTE-A-300
		{
			ID: 1003, SessionID: 1, SeqNo: 3, ProcessID: 20, Direction: "INGRESS",
			ExchangeType: "UNARY", ServiceName: "biz.StockService", Operation: "LockStock",
			TraceID: "tr-a", SpanID: "sp-a-2", FatherSpanID: "sp-a-1",
			HeadersJSON:     datatypes.JSON(`{"meta":{"produced_entities":["lock_note_id:NOTE-A-300"]}}`),
			ReqCapturedAtNs: tBase + 1_100_000, RspCapturedAtNs: &rspT, LatencyUs: &lat, StatusCode: models.U64Numeric(0),
			CreatedAt: time.Now(),
		},
		// 树 B: 独立业务链（用于验证降噪开启时筛选某实体不会导致其它实体从 VisibleRecordIDs 消失）
		{
			ID: 2001, SessionID: 1, SeqNo: 4, ProcessID: 10, Direction: "INGRESS",
			ExchangeType: "UNARY", ServiceName: "biz.OrderService", Operation: "PayOrder",
			TraceID: "tr-b", SpanID: "sp-b-1", FatherSpanID: "",
			HeadersJSON:     datatypes.JSON(`{"meta":{"consumed_entities":["biz_order_id=ORD-B-999"]}}`),
			PayloadJSON:     datatypes.JSON(`{"req":{"biz_order_id":"ORD-B-999"},"rsp":{"payment_tx_no":"PAY-B-1"}}`),
			ReqCapturedAtNs: tBase + 10_000_000, RspCapturedAtNs: &rspT, LatencyUs: &lat, StatusCode: models.U64Numeric(0),
			CreatedAt: time.Now(),
		},
		// 纯噪音根调用（开启 HideNoise 时应被隐藏且不进入 VisibleRecordIDs）
		{
			ID: 3001, SessionID: 1, SeqNo: 5, ProcessID: 10, Direction: "EGRESS",
			ExchangeType: "ONEWAY", ServiceName: "infra.LogService", Operation: "Beat",
			TraceID: "tr-noise", SpanID: "sp-n-1", FatherSpanID: "",
			PayloadJSON:     datatypes.JSON(`{"req":{"trace_log_id":"LOG-999"}}`),
			ReqCapturedAtNs: tBase + 20_000_000, LatencyUs: &lat, StatusCode: models.U64Numeric(0),
			CreatedAt: time.Now(),
		},
	}

	matcher := agentproto.NewNoiseMatcher([]string{"*LogService*"})

	// 1. 无业务筛选条件（仅含 HideNoise）时：所有节点 MatchedFilter=false
	noFilterRes := BuildCallChainsWithStats(nil, records, nil, &TreeFilterOptions{
		HideNoise:    true,
		NoiseMatcher: matcher,
	})
	if len(noFilterRes.Groups) != 2 {
		t.Fatalf("expected 2 non-noise groups, got %d", len(noFilterRes.Groups))
	}
	for _, g := range noFilterRes.Groups {
		if g.Root.MatchedFilter {
			t.Errorf("expected MatchedFilter=false when no filter criteria active, got true on root %s", g.RootRecordID)
		}
		for _, ch := range g.Root.Children {
			if ch.MatchedFilter {
				t.Errorf("expected MatchedFilter=false on child %s", ch.Record.ID)
			}
		}
	}

	// 2. 按 meta 中冒号实体键 biz_order_id:ORD-A-100 筛选 + 开启降噪
	resOrderA := BuildCallChainsWithStats(nil, records, nil, &TreeFilterOptions{
		EntityKey:    "biz_order_id:ORD-A-100",
		HideNoise:    true,
		NoiseMatcher: matcher,
	})
	if len(resOrderA.Groups) != 1 || resOrderA.Groups[0].RootRecordID != "1001" {
		t.Fatalf("expected only group 1001 matched for biz_order_id:ORD-A-100, got %+v", resOrderA.Groups)
	}
	// 仅携带该实体的根节点标亮，无关子节点不标亮
	if !resOrderA.Groups[0].Root.MatchedFilter {
		t.Errorf("expected root 1001 MatchedFilter=true")
	}
	if len(resOrderA.Groups[0].Root.Children) != 1 || resOrderA.Groups[0].Root.Children[0].MatchedFilter {
		t.Errorf("expected child 1002 MatchedFilter=false when only root carries biz_order_id:ORD-A-100")
	}
	// VisibleRecordIDs 必须仍包含树 B (2001) 以便顶部实体胶囊条不消失，且排除噪音 3001
	if !resOrderA.VisibleRecordIDs[2001] {
		t.Errorf("expected VisibleRecordIDs to keep non-noise group 2001 even when filtered")
	}
	if resOrderA.VisibleRecordIDs[3001] {
		t.Errorf("expected noise record 3001 excluded from VisibleRecordIDs")
	}

	// 3. 按 PayloadJSON 回退提取的实体 lock_id:LCK-A-200 筛选（同时验证 field=val 与 field:val 兼容）
	for _, queryKey := range []string{"lock_id:LCK-A-200", "lock_id=LCK-A-200"} {
		resLock := BuildCallChainsWithStats(nil, records, nil, &TreeFilterOptions{
			EntityKey: queryKey,
		})
		if len(resLock.Groups) != 1 || resLock.Groups[0].RootRecordID != "1001" {
			t.Fatalf("query %s: expected group 1001, got %+v", queryKey, resLock.Groups)
		}
		if resLock.Groups[0].Root.MatchedFilter {
			t.Errorf("query %s: root 1001 should not highlight", queryKey)
		}
		if !resLock.Groups[0].Root.Children[0].MatchedFilter {
			t.Errorf("query %s: child 1002 should highlight", queryKey)
		}
	}

	// 4. 按跨跳缝合节点携带的实体 lock_note_id=NOTE-A-300 筛选
	resStitched := BuildCallChainsWithStats(nil, records, nil, &TreeFilterOptions{
		EntityKey: "lock_note_id=NOTE-A-300",
	})
	if len(resStitched.Groups) != 1 || !resStitched.Groups[0].Root.Children[0].MatchedFilter {
		t.Fatalf("expected stitched child 1002 to match stitched entity lock_note_id=NOTE-A-300")
	}

	// 5. EntityKey + Operation 组合筛选
	resCombo := BuildCallChainsWithStats(nil, records, nil, &TreeFilterOptions{
		EntityKey: "biz_order_id:ORD-A-100",
		Operation: "lock",
	})
	if len(resCombo.Groups) != 1 {
		t.Fatalf("expected combo filter to keep group 1001, got %d", len(resCombo.Groups))
	}
	if resCombo.Groups[0].Root.MatchedFilter || !resCombo.Groups[0].Root.Children[0].MatchedFilter {
		t.Errorf("expected combo filter to highlight child LockStock only")
	}
}

func TestCallGraph_TreeFilters_AllFields(t *testing.T) {
	tBase := int64(1700000000000000000)
	lat := int64(2000)
	rspT := tBase + lat*1000
	sub1 := uint64(11)
	sub2 := uint64(22)
	mod1 := uint64(101)
	mod2 := uint64(202)

	records := []models.RpcRecord{
		{
			ID: 1, SessionID: 1, SeqNo: 1, ProcessID: 10, SubsystemID: &sub1,
			SrcModuleID: &mod1, SNO: models.U64Numeric(8001),
			Direction: "INGRESS", ExchangeType: "UNARY",
			ServiceName: "demo.OrderService", Operation: "CreateOrder",
			TraceID: "Trace-Alpha-001", SpanID: "sp-1",
			PayloadJSON:     datatypes.JSON(`{"req":{"voucher":"VOUCHER_XYZ"},"rsp":{"code":0}}`),
			ReqCapturedAtNs: tBase, RspCapturedAtNs: &rspT, LatencyUs: &lat,
			StatusCode: models.U64Numeric(0), IsReplayable: true, CreatedAt: time.Now(),
		},
		{
			ID: 2, SessionID: 1, SeqNo: 2, ProcessID: 20, SubsystemID: &sub2,
			DstModuleID: &mod2, SNO: models.U64Numeric(8002),
			Direction: "EGRESS", ExchangeType: "ONEWAY",
			ServiceName: "demo.PaymentService", Operation: "RefundPayment",
			TraceID: "Trace-Beta-002", SpanID: "sp-2",
			PayloadJSON:     datatypes.JSON(`{"req":{"channel":"ALIPAY_VIP"},"rsp":{}}`),
			ReqCapturedAtNs: tBase + 5_000_000, LatencyUs: &lat,
			StatusCode: models.U64Numeric(500), IsReplayable: false, CreatedAt: time.Now(),
		},
	}

	assertRoot := func(name string, f *TreeFilterOptions, wantID string) {
		t.Helper()
		res := BuildCallChainsWithStats(nil, records, nil, f)
		if len(res.Groups) != 1 || res.Groups[0].RootRecordID != wantID {
			t.Fatalf("%s: want root %s, got %+v", name, wantID, res.Groups)
		}
	}

	assertRoot("SNO", &TreeFilterOptions{SNO: 8002}, "2")
	assertRoot("Keyword_Payload", &TreeFilterOptions{Keyword: "voucher_xyz"}, "1")
	assertRoot("Keyword_Operation", &TreeFilterOptions{Keyword: "refund"}, "2")
	assertRoot("ServiceName_Substring_CaseInsensitive", &TreeFilterOptions{ServiceName: "paymentservice"}, "2")
	assertRoot("Operation_Substring_CaseInsensitive", &TreeFilterOptions{Operation: "create"}, "1")
	assertRoot("TraceID_Substring_CaseInsensitive", &TreeFilterOptions{TraceID: "alpha-001"}, "1")
	assertRoot("ProcessID", &TreeFilterOptions{ProcessID: 20}, "2")
	assertRoot("ModuleID_Src", &TreeFilterOptions{ModuleID: 101}, "1")
	assertRoot("ModuleID_Dst", &TreeFilterOptions{ModuleID: 202}, "2")
	assertRoot("SubsystemID", &TreeFilterOptions{SubsystemID: 22}, "2")
	assertRoot("Direction", &TreeFilterOptions{Direction: "EGRESS"}, "2")
	assertRoot("ExchangeType", &TreeFilterOptions{ExchangeType: "ONEWAY"}, "2")
	hasErrTrue := true
	assertRoot("HasError_True", &TreeFilterOptions{HasError: &hasErrTrue}, "2")
	replayTrue := true
	assertRoot("IsReplayable_True", &TreeFilterOptions{IsReplayable: &replayTrue}, "1")
}

// 验证单链参数血缘去噪、禁止同记录自环与嵌套逆时序边、跨跳缝合不产生重复血缘
func TestCallGraph_ParameterLineage_CausalityAndStitchedDedup(t *testing.T) {
	// 1. 构造父调用包含两个子调用（GetItemStock, GetBalance）的真实时间戳场景
	tBase := int64(1700000000000000000)
	rootRspT := tBase + 76_725_000
	rootLat := int64(76725)

	c1RspT := tBase + 12_000_000
	c1Lat := int64(11752)

	c2RspT := tBase + 25_000_000
	c2Lat := int64(10240)

	rootRec := models.RpcRecord{
		ID: 801, SeqNo: 1, Direction: "INGRESS",
		ServiceName: "demo.order.OrderService", Operation: "GetCompositeQuote",
		TraceID: "tr-quote-1", SpanID: "sp-root",
		PayloadJSON:     datatypes.JSON(`{"req":{"user_id":"Alice","sku_id":"SKU-101"},"rsp":{"code":200,"status":"OK","user_id":"Alice","stock":88,"balance":9500}}`),
		ReqCapturedAtNs: tBase, RspCapturedAtNs: &rootRspT, LatencyUs: &rootLat,
	}
	childStock := models.RpcRecord{
		ID: 802, SeqNo: 2, Direction: "EGRESS",
		ServiceName: "demo.inventory.InventoryService", Operation: "GetItemStock",
		TraceID: "tr-quote-1", SpanID: "sp-stock", FatherSpanID: "sp-root",
		PayloadJSON:     datatypes.JSON(`{"req":{"sku_id":"SKU-101"},"rsp":{"code":200,"status":"OK","stock":88}}`),
		ReqCapturedAtNs: tBase + 200_000, RspCapturedAtNs: &c1RspT, LatencyUs: &c1Lat,
	}
	childBalance := models.RpcRecord{
		ID: 803, SeqNo: 3, Direction: "EGRESS",
		ServiceName: "demo.account.AccountService", Operation: "GetBalance",
		TraceID: "tr-quote-1", SpanID: "sp-bal", FatherSpanID: "sp-root",
		PayloadJSON:     datatypes.JSON(`{"req":{"user_id":"Alice"},"rsp":{"code":200,"status":"OK","balance":9500}}`),
		ReqCapturedAtNs: tBase + 14_000_000, RspCapturedAtNs: &c2RspT, LatencyUs: &c2Lat,
	}

	edges := ExtractParameterLineage([]models.RpcRecord{rootRec, childStock, childBalance})

	edgeSet := make(map[string]bool)
	for _, e := range edges {
		if e.FromRecordID == e.ToRecordID {
			t.Fatalf("unexpected self-loop lineage edge: %+v", e)
		}
		if e.SampleValue == "200" || e.SampleValue == "OK" {
			t.Fatalf("noise field leaked into lineage: %+v", e)
		}
		key := fmt.Sprintf("%s:%s->%s:%s(%s)", e.FromRecordID, e.FromFieldPath, e.ToRecordID, e.ToFieldPath, e.SampleValue)
		edgeSet[key] = true
	}

	// 应包含:
	// - 801.req.sku_id -> 802.req.sku_id (SKU-101)
	// - 801.req.user_id -> 803.req.user_id (Alice)
	// - 803.rsp.balance -> 801.rsp.balance (9500)
	// 不应包含 801.rsp.user_id -> 803.req.user_id 逆时序边或 803.rsp -> 801.rsp 回显 user_id
	wantEdges := []string{
		"801:req.sku_id->802:req.sku_id(SKU-101)",
		"801:req.user_id->803:req.user_id(Alice)",
		"803:rsp.balance->801:rsp.balance(9500)",
	}
	for _, w := range wantEdges {
		if !edgeSet[w] {
			t.Errorf("missing expected lineage edge %s; got %+v", w, edges)
		}
	}
	if len(edges) != len(wantEdges) {
		t.Errorf("expected exactly %d clean lineage edges, got %d: %+v", len(wantEdges), len(edges), edges)
	}

	// 2. 纯内存验证跨跳缝合 (EGRESS + StitchedIngressRecord) 步骤去重提取，确保无自环与重复血缘边
	stitchedIngMem := models.RpcRecord{
		ID: 812, SeqNo: 2, Direction: "INGRESS",
		ServiceName: "demo.inventory.InventoryService", Operation: "GetItemStock",
		PayloadJSON:     datatypes.JSON(`{"req":{"sku_id":"SKU-101"},"rsp":{"code":200,"stock":88}}`),
		ReqCapturedAtNs: tBase + 250_000, RspCapturedAtNs: &c1RspT, LatencyUs: &c1Lat,
	}
	recMapMem := map[uint64]*models.RpcRecord{
		801: &rootRec,
		802: &childStock,
		812: &stitchedIngMem,
	}
	stepsMem := []SequenceStepDTO{
		{
			StepIndex: 1,
			Record:    RpcRecordSummary{ID: "801"},
		},
		{
			StepIndex:             2,
			Record:                RpcRecordSummary{ID: "802"},
			StitchedIngressRecord: &RpcRecordSummary{ID: "812"},
		},
	}
	dedupStepRecs := extractSequenceStepRecords(stepsMem, recMapMem)
	if len(dedupStepRecs) != 2 {
		t.Fatalf("expected 2 deduplicated step records, got %d", len(dedupStepRecs))
	}
	stitchedEdges := ExtractParameterLineage(dedupStepRecs)
	if len(stitchedEdges) != 1 {
		t.Fatalf("expected exactly 1 lineage edge after stitched dedup, got %d: %+v", len(stitchedEdges), stitchedEdges)
	}
	if stitchedEdges[0].FromRecordID != "801" || stitchedEdges[0].ToRecordID != "802" || stitchedEdges[0].SampleValue != "SKU-101" {
		t.Errorf("unexpected stitched lineage edge: %+v", stitchedEdges[0])
	}
}

// 集成验证 BuildCallChainSequence 在存在跨跳缝合 (EGRESS + StitchedIngressRecord) 时不产生自环或重复边
func TestBuildCallChainSequence_StitchedDedup(t *testing.T) {
	tBase := int64(1700000000000000000)
	rootRspT := tBase + 76_725_000
	rootLat := int64(76725)
	c1RspT := tBase + 12_000_000
	c1Lat := int64(11752)

	rootRec := models.RpcRecord{
		SeqNo: 1, Direction: "INGRESS",
		ServiceName: "demo.order.OrderService", Operation: "GetCompositeQuote",
		TraceID: "tr-quote-1", SpanID: "sp-root",
		PayloadJSON:     datatypes.JSON(`{"req":{"user_id":"Alice","sku_id":"SKU-101"},"rsp":{"code":200,"status":"OK","user_id":"Alice","stock":88}}`),
		ReqCapturedAtNs: tBase, RspCapturedAtNs: &rootRspT, LatencyUs: &rootLat,
	}
	childStock := models.RpcRecord{
		SeqNo: 2, Direction: "EGRESS",
		ServiceName: "demo.inventory.InventoryService", Operation: "GetItemStock",
		TraceID: "tr-quote-1", SpanID: "sp-stock", FatherSpanID: "sp-root",
		PayloadJSON:     datatypes.JSON(`{"req":{"sku_id":"SKU-101"},"rsp":{"code":200,"status":"OK","stock":88}}`),
		ReqCapturedAtNs: tBase + 200_000, RspCapturedAtNs: &c1RspT, LatencyUs: &c1Lat,
	}

	db := testutil.SetupContractDB(t)
	sess := models.RecordingSession{SessionNo: "S-LINEAGE-01", Name: "lineage-test", Scope: "PRIVATE", Status: "COMPLETED"}
	if err := db.Create(&sess).Error; err != nil {
		t.Fatalf("创建会话失败: %v", err)
	}

	stitchedIng := models.RpcRecord{
		SessionID: sess.ID, SeqNo: 2, ProcessID: 20, Direction: "INGRESS", ExchangeType: "UNARY",
		ServiceName: "demo.inventory.InventoryService", Operation: "GetItemStock",
		TraceID: "tr-quote-1", SpanID: "sp-stock", FatherSpanID: "sp-root",
		ConnKey: "127.0.0.1:50001->127.0.0.1:9003", SrcAddr: "127.0.0.1:50001", DstAddr: "127.0.0.1:9003",
		PayloadJSON:     datatypes.JSON(`{"req":{"sku_id":"SKU-101"},"rsp":{"code":200,"stock":88}}`),
		ReqCapturedAtNs: tBase + 250_000, RspCapturedAtNs: &c1RspT, LatencyUs: &c1Lat,
		StatusCode: models.U64Numeric(0), CreatedAt: time.Now(),
	}
	rootDB := rootRec
	rootDB.ID = 0
	rootDB.SessionID = sess.ID
	rootDB.ProcessID = 10
	rootDB.ExchangeType = "UNARY"
	rootDB.ConnKey = "127.0.0.1:50332->127.0.0.1:9001"
	rootDB.SrcAddr = "127.0.0.1:50332"
	rootDB.DstAddr = "127.0.0.1:9001"
	rootDB.StatusCode = models.U64Numeric(0)
	rootDB.CreatedAt = time.Now()

	childStockDB := childStock
	childStockDB.ID = 0
	childStockDB.SessionID = sess.ID
	childStockDB.ProcessID = 10
	childStockDB.ExchangeType = "UNARY"
	childStockDB.ConnKey = "127.0.0.1:50001->127.0.0.1:9003"
	childStockDB.SrcAddr = "127.0.0.1:50001"
	childStockDB.DstAddr = "127.0.0.1:9003"
	childStockDB.StatusCode = models.U64Numeric(0)
	childStockDB.CreatedAt = time.Now()

	if err := db.Create(&rootDB).Error; err != nil {
		t.Fatalf("插入 rootDB 失败: %v", err)
	}
	if err := db.Create(&childStockDB).Error; err != nil {
		t.Fatalf("插入 childStockDB 失败: %v", err)
	}
	if err := db.Create(&stitchedIng).Error; err != nil {
		t.Fatalf("插入 stitchedIng 失败: %v", err)
	}

	seqDTO, err := BuildCallChainSequence(db, sess.ID, rootDB.ID, 0)
	if err != nil {
		t.Fatalf("BuildCallChainSequence 失败: %v", err)
	}
	if len(seqDTO.Steps) != 2 {
		t.Fatalf("expected 2 stitched steps, got %d", len(seqDTO.Steps))
	}
	if len(seqDTO.ParameterLineages) != 1 {
		t.Fatalf("expected exactly 1 deduplicated lineage edge after stitching, got %d: %+v", len(seqDTO.ParameterLineages), seqDTO.ParameterLineages)
	}
	onlyEdge := seqDTO.ParameterLineages[0]
	if onlyEdge.FromRecordID != strconv.FormatUint(rootDB.ID, 10) || onlyEdge.ToRecordID != strconv.FormatUint(childStockDB.ID, 10) || onlyEdge.SampleValue != "SKU-101" {
		t.Errorf("unexpected stitched lineage edge: %+v", onlyEdge)
	}
}

// ADR-36: 当平台 architecture_elements 中某模块被删除而 contract_arch_profiles 仍保留快照时，
// callgraph/hydrate 应回退渲染 "<CachedName> (已移除)"。
func TestHydrateRecords_DeletedPlatformArchElementRendersRemovedSuffix(t *testing.T) {
	db := testutil.SetupContractDB(t)

	tree, err := models.SeedTestProductTree(db, "HYDRATE_DETACHED", nil)
	if err != nil {
		t.Fatalf("SeedTestProductTree 失败: %v", err)
	}

	deletedMod := models.PlatformArchElement{
		Identifier: "MOD_LEGACY_SETTLE",
		NameCn:     "历史结算模块",
		NameEn:     "MOD_LEGACY_SETTLE",
		Type:       models.ArchElemTypeModule,
		ParentID:   models.UintPtr(tree.Group.ID),
	}
	if err := db.Create(&deletedMod).Error; err != nil {
		t.Fatalf("创建测试模块失败: %v", err)
	}
	if _, err := models.EnsureArchProfile(db, tree.Product.ID, deletedMod, 1); err != nil {
		t.Fatalf("EnsureArchProfile 失败: %v", err)
	}
	if _, err := models.EnsureArchProfile(db, tree.Product.ID, tree.Module, 1); err != nil {
		t.Fatalf("EnsureArchProfile(tree.Module) 失败: %v", err)
	}

	// 从平台共享表 architecture_elements 物理删除 deletedMod，保留 ArchProfile 快照
	if err := db.Delete(&deletedMod).Error; err != nil {
		t.Fatalf("删除 PlatformArchElement 失败: %v", err)
	}

	activeModID := uint64(tree.Module.ID)
	deletedModID := uint64(deletedMod.ID)
	lat := int64(5000)
	rspT := int64(1700000000005000000)
	records := []models.RpcRecord{
		{
			ID:              301,
			ProductID:       tree.Product.ID,
			SessionID:       1,
			Direction:       "EGRESS",
			ServiceName:     "demo.settle.SettleService",
			Operation:       "CloseLedger",
			SrcModuleID:     &activeModID,
			DstModuleID:     &deletedModID,
			ReqCapturedAtNs: 1700000000000000000,
			RspCapturedAtNs: &rspT,
			LatencyUs:       &lat,
			StatusCode:      models.U64Numeric(0),
			CreatedAt:       time.Now(),
		},
	}

	hydrated := HydrateRecords(db, nil, records)
	if len(hydrated) != 1 {
		t.Fatalf("expected 1 hydrated record, got %d", len(hydrated))
	}
	if hydrated[0].SrcModuleName != tree.Module.DisplayName() {
		t.Errorf("expected active SrcModuleName %q, got %q", tree.Module.DisplayName(), hydrated[0].SrcModuleName)
	}
	wantRemoved := "历史结算模块 (已移除)"
	if hydrated[0].DstModuleName != wantRemoved {
		t.Errorf("expected deleted DstModuleName %q, got %q", wantRemoved, hydrated[0].DstModuleName)
	}
}

func TestBuildCallChainsWithStats_MngBuiltInNoiseAndIsolation(t *testing.T) {
	tBase := int64(1700000000000000000)
	lat := int64(500)
	rspT := tBase + 500_000
	rspResultFalse := false
	rspResultTrue := true

	records := []models.RpcRecord{
		{
			ID: 1, SessionID: 26, SeqNo: 1, ProcessID: 10, ConnKey: "c-wal", Direction: models.RpcDirIngress,
			ExchangeType: models.ExchangeMng, SNO: models.U64Numeric(0),
			HeadersJSON:     datatypes.JSON(`{"meta":{"mng_type_name":"CROS_AUTHORIZE_CONN","mng_proc_name":"WALST","mng_rsp_result":false}}`),
			ReqCapturedAtNs: tBase, StatusCode: models.U64Numeric(0), CreatedAt: time.Now(),
		},
		{
			ID: 2, SessionID: 26, SeqNo: 2, ProcessID: 10, ConnKey: "c-wal", Direction: models.RpcDirIngress,
			ExchangeType: models.ExchangeMng, SNO: models.U64Numeric(0),
			HeadersJSON:     datatypes.JSON(`{"meta":{"mng_type_name":"CROS_AUTHORIZE_CONN","mng_proc_name":"WAL","mng_rsp_result":true}}`),
			ReqCapturedAtNs: tBase + 100_000, StatusCode: models.U64Numeric(0), CreatedAt: time.Now(),
		},
		{
			ID: 3, SessionID: 26, SeqNo: 3, ProcessID: 10, ConnKey: "c-wal", Direction: models.RpcDirIngress,
			ExchangeType: models.ExchangeUnary, SNO: models.U64Numeric(1),
			ServiceName: "WALService-WALService", Operation: "WALRequestPeriodicScanA",
			HeadersJSON:     datatypes.JSON(`{"meta":{"peer_proc_name":"WALST"}}`),
			ReqCapturedAtNs: tBase + 200_000, RspCapturedAtNs: &rspT, LatencyUs: &lat,
			StatusCode: models.U64Numeric(0), CreatedAt: time.Now(),
		},
		{
			ID: 4, SessionID: 26, SeqNo: 4, ProcessID: 10, ConnKey: "c-wal-err", Direction: models.RpcDirIngress,
			ExchangeType: models.ExchangeMng, SNO: models.U64Numeric(0),
			HeadersJSON:     datatypes.JSON(`{"meta":{"mng_type_name":"CROS_AUTHORIZE_CONN","mng_proc_name":"BADCLI","mng_rsp_result":true}}`),
			ReqCapturedAtNs: tBase + 10_000_000, StatusCode: models.U64Numeric(5001), CreatedAt: time.Now(),
		},
	}

	// 1. 即使 NoiseMatcher 为 nil，HideNoise=true 也自动隐藏正常 MNG (1, 2)，破格展示鉴权失败 MNG (4) 与业务调用 (3)
	resHide := BuildCallChainsWithStats(nil, records, nil, &TreeFilterOptions{
		HideNoise:    true,
		NoiseMatcher: nil,
	})
	if resHide.HiddenNoiseRootCount != 2 || resHide.HiddenNoiseCount != 2 {
		t.Fatalf("expected 2 hidden MNG roots, got root=%d total=%d", resHide.HiddenNoiseRootCount, resHide.HiddenNoiseCount)
	}
	if len(resHide.Groups) != 2 {
		t.Fatalf("expected 2 visible groups (biz 3 + failed MNG 4), got %d", len(resHide.Groups))
	}
	if resHide.Groups[0].RootRecordID != "3" || len(resHide.Groups[0].Root.Children) != 0 {
		t.Fatalf("expected biz record 3 as standalone root without MNG children, got %+v", resHide.Groups[0])
	}
	if resHide.Groups[1].RootRecordID != "4" || !resHide.Groups[1].Root.Record.IsNoise {
		t.Fatalf("expected failed MNG 4 visible and marked IsNoise=true, got %+v", resHide.Groups[1])
	}

	// 2. HideNoise=false 显示全部 4 条，且正常 MNG 带上摘要字段与 IsNoise=true
	resShow := BuildCallChainsWithStats(nil, records, nil, &TreeFilterOptions{
		HideNoise: false,
	})
	if len(resShow.Groups) != 4 {
		t.Fatalf("expected 4 groups when HideNoise=false, got %d", len(resShow.Groups))
	}
	r0 := resShow.Groups[0].Root.Record
	if !r0.IsNoise || r0.MngTypeName != "CROS_AUTHORIZE_CONN" || r0.MngProcName != "WALST" || r0.MngRspResult == nil || *r0.MngRspResult != rspResultFalse {
		t.Fatalf("unexpected hydrated MNG summary on record 1: %+v", r0)
	}
	r1 := resShow.Groups[1].Root.Record
	if r1.MngRspResult == nil || *r1.MngRspResult != rspResultTrue {
		t.Fatalf("unexpected hydrated MNG rsp_result on record 2: %+v", r1)
	}

	// 3. HideNoise=true 但显式筛选 ExchangeType="MNG" 时放行全部 MNG
	resFilterMng := BuildCallChainsWithStats(nil, records, nil, &TreeFilterOptions{
		HideNoise:    true,
		ExchangeType: models.ExchangeMng,
	})
	if len(resFilterMng.Groups) != 3 {
		t.Fatalf("expected all 3 MNG groups when ExchangeType=MNG, got %d", len(resFilterMng.Groups))
	}
}

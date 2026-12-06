package topology

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"code-common/backend/testdb"
	"code-contract/config"
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func setupIsolatedConsistencyDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := testdb.SetupIsolatedDB(t, config.ServiceName)
	if err := models.SetupWithDB(db); err != nil {
		t.Fatalf("SetupWithDB 失败: %v", err)
	}
	return db
}

// TestResolveSourceModuleThreeTierPriority 验证出站请求三级优先级来源模块判定 (F-05.2)
func TestResolveSourceModuleThreeTierPriority(t *testing.T) {
	db := setupIsolatedConsistencyDB(t)
	ctx := context.Background()

	prod := seedTestProduct(t, db, "CONS_PROD")
	sub := seedTestSubsystem(t, db, prod.ID, "SUB_ORDER", "订单子系统", nil, nil)
	grp := seedTestGroup(t, db, sub.ID, "GRP_CORE", "核心组", nil)

	modA := seedTestModule(t, db, prod.ID, grp.ID, "MOD_ORDER_A", "订单模块A")
	modB := seedTestModule(t, db, prod.ID, grp.ID, "MOD_ORDER_B", "订单模块B")

	agt := models.Agent{ProductID: prod.ID, Name: "agt-node-1", Endpoint: "http://127.0.0.1:9091", Scope: models.ScopeShared, Status: models.AgentStatusOnline, CreatedBy: 1}
	if err := db.Create(&agt).Error; err != nil {
		t.Fatalf("创建 Agent 失败: %v", err)
	}

	pgrp := models.ArchProcessGroup{ProductID: prod.ID, Code: "PGRP_TEST", Name: "测试组"}
	db.Create(&pgrp)
	archMulti := models.ArchProcess{
		ProductID:         prod.ID,
		GroupID:           models.Uint64Ptr(pgrp.ID),
		Code:              "PROC_MULTI",
		Name:              "proc-multi-service",
		DefaultListenPort: 18001,
		DefaultCmdPattern: "/opt/bin/multi_proc",
	}
	db.Create(&archMulti)

	procMulti := models.Process{
		AgentID:             agt.ID,
		ArchProcessID:       archMulti.ID,
		EffectiveListenPort: 18001,
		ProbeDesiredState:   models.ProbeDesiredStateArmed,
		ProbeStatus:         models.ProbeStatusReady,
		CreatedBy:           1,
	}
	if err := db.Create(&procMulti).Error; err != nil {
		t.Fatalf("创建进程失败: %v", err)
	}

	seedTestBinding(t, db, prod.ID, modA.ID, archMulti.ID)
	seedTestBinding(t, db, prod.ID, modB.ID, archMulti.ID)

	depB := models.ModuleDependency{
		ProductID:         prod.ID,
		ConsumerElementID: modB.ID,
		IsExternal:        true,
		ExternalService:   "dophi.stock-StockService",
		CreatedBy:         1,
	}
	if err := db.Create(&depB).Error; err != nil {
		t.Fatalf("创建 Mod_B DEPEND 契约失败: %v", err)
	}

	modAID := uint64(modA.ID)
	modBID := uint64(modB.ID)

	processModules := map[uint64][]uint64{
		procMulti.ID: {modAID, modBID},
	}
	dependMap := map[uint64]map[string]bool{
		modBID: {
			"dophi.stock-StockService":             true,
			"dophi.stock-StockService:DeductStock": true,
		},
	}

	// 场景 1: TRACE_SPAN
	parentIngress := &models.RpcRecord{
		ID:          101,
		ProcessID:   procMulti.ID,
		Direction:   models.RpcDirIngress,
		SpanID:      "SPAN_ORDER_001",
		DstModuleID: &modAID,
	}
	ingressMap := map[string]*models.RpcRecord{
		"SPAN_ORDER_001": parentIngress,
	}

	egress1 := &models.RpcRecord{
		ProcessID:    procMulti.ID,
		Direction:    models.RpcDirEgress,
		TraceID:      "TRACE_001",
		FatherSpanID: "SPAN_ORDER_001",
		ServiceName:  "dophi.pay-PaymentService",
		Operation:    "PreAuth",
	}

	srcMod1, mode1, cands1 := ResolveSourceModule(processModules, ingressMap, egress1, dependMap)
	if mode1 != AttributionTraceSpan {
		t.Fatalf("场景1 预期模式 TRACE_SPAN，实际: %s", mode1)
	}
	if srcMod1 == nil || *srcMod1 != modAID {
		t.Fatalf("场景1 预期归属 Mod_A (%d)，实际: %v", modAID, srcMod1)
	}
	if len(cands1) != 0 {
		t.Fatalf("场景1 candidates 预期为空，实际: %+v", cands1)
	}

	// 场景 2: UNIQUE_DEPEND
	egress2 := &models.RpcRecord{
		ProcessID:   procMulti.ID,
		Direction:   models.RpcDirEgress,
		ServiceName: "dophi.stock-StockService",
		Operation:   "DeductStock",
	}
	srcMod2, mode2, cands2 := ResolveSourceModule(processModules, ingressMap, egress2, dependMap)
	if mode2 != AttributionUniqueDepend {
		t.Fatalf("场景2 预期模式 UNIQUE_DEPEND，实际: %s", mode2)
	}
	if srcMod2 == nil || *srcMod2 != modBID {
		t.Fatalf("场景2 预期归属 Mod_B (%d)，实际: %v", modBID, srcMod2)
	}
	if len(cands2) != 0 {
		t.Fatalf("场景2 candidates 预期为空，实际: %+v", cands2)
	}

	// 场景 3: PROCESS_LEVEL
	egress3 := &models.RpcRecord{
		ProcessID:   procMulti.ID,
		Direction:   models.RpcDirEgress,
		ServiceName: "dophi.notify-NotifyService",
		Operation:   "SendSMS",
	}
	srcMod3, mode3, cands3 := ResolveSourceModule(processModules, ingressMap, egress3, dependMap)
	if mode3 != AttributionProcessLevel {
		t.Fatalf("场景3 预期模式 PROCESS_LEVEL，实际: %s", mode3)
	}
	if srcMod3 != nil {
		t.Fatalf("场景3 预期 SrcModule 为 nil，实际: %v", *srcMod3)
	}
	if len(cands3) != 2 || cands3[0] != modAID || cands3[1] != modBID {
		t.Fatalf("场景3 预期候选集包含 [Mod_A, Mod_B]，实际: %+v", cands3)
	}

	_ = ctx
}

// TestSC06_ArchitectureConsistencyVerification 验收场景 SC-06: 架构一致性验证引擎全分类精准比对
func TestSC06_ArchitectureConsistencyVerification(t *testing.T) {
	db := setupIsolatedConsistencyDB(t)
	ctx := context.Background()

	prod := seedTestProduct(t, db, "SC06_PROD")
	sub := seedTestSubsystem(t, db, prod.ID, "SUB_BIZ", "业务子系统", nil, nil)
	grp := seedTestGroup(t, db, sub.ID, "GRP_BIZ", "业务功能组", nil)

	mod1 := seedTestModule(t, db, prod.ID, grp.ID, "MOD_1", "模块1")
	mod2 := seedTestModule(t, db, prod.ID, grp.ID, "MOD_2", "模块2")
	mod3 := seedTestModule(t, db, prod.ID, grp.ID, "MOD_3", "模块3")
	mod4 := seedTestModule(t, db, prod.ID, grp.ID, "MOD_4", "模块4")
	modUnmon := seedTestModule(t, db, prod.ID, grp.ID, "MOD_UNMON", "未监控模块")

	agt := models.Agent{ProductID: prod.ID, Name: "agt-sc06", Endpoint: "http://127.0.0.1:9092", Scope: models.ScopeShared, Status: models.AgentStatusOnline, CreatedBy: 1}
	db.Create(&agt)

	pgrpSc := models.ArchProcessGroup{ProductID: prod.ID, Code: "PGRP_SC", Name: "SC进程组"}
	db.Create(&pgrpSc)

	archA := models.ArchProcess{ProductID: prod.ID, GroupID: models.Uint64Ptr(pgrpSc.ID), Code: "PROC_A", Name: "proc-A", DefaultListenPort: 19001, DefaultCmdPattern: "proc-a"}
	archB := models.ArchProcess{ProductID: prod.ID, GroupID: models.Uint64Ptr(pgrpSc.ID), Code: "PROC_B", Name: "proc-B", DefaultListenPort: 19002, DefaultCmdPattern: "proc-b"}
	archC := models.ArchProcess{ProductID: prod.ID, GroupID: models.Uint64Ptr(pgrpSc.ID), Code: "PROC_C", Name: "proc-C", DefaultListenPort: 19003, DefaultCmdPattern: "proc-c"}
	archUnmon := models.ArchProcess{ProductID: prod.ID, GroupID: models.Uint64Ptr(pgrpSc.ID), Code: "PROC_UNMON", Name: "proc-unmon", DefaultListenPort: 19004, DefaultCmdPattern: "proc-unmon"}
	db.Create(&archA)
	db.Create(&archB)
	db.Create(&archC)
	db.Create(&archUnmon)

	procA := models.Process{AgentID: agt.ID, ArchProcessID: archA.ID, EffectiveListenPort: 19001, ProbeDesiredState: models.ProbeDesiredStateArmed, ProbeStatus: models.ProbeStatusReady, CreatedBy: 1}
	procB := models.Process{AgentID: agt.ID, ArchProcessID: archB.ID, EffectiveListenPort: 19002, ProbeDesiredState: models.ProbeDesiredStateArmed, ProbeStatus: models.ProbeStatusReady, CreatedBy: 1}
	procC := models.Process{AgentID: agt.ID, ArchProcessID: archC.ID, EffectiveListenPort: 19003, ProbeDesiredState: models.ProbeDesiredStateArmed, ProbeStatus: models.ProbeStatusReady, CreatedBy: 1}
	procUnmon := models.Process{AgentID: agt.ID, ArchProcessID: archUnmon.ID, EffectiveListenPort: 19004, ProbeDesiredState: models.ProbeDesiredStateArmed, ProbeStatus: models.ProbeStatusReady, CreatedBy: 1}
	db.Create(&procA)
	db.Create(&procB)
	db.Create(&procC)
	db.Create(&procUnmon)

	seedTestBinding(t, db, prod.ID, mod1.ID, archA.ID)
	seedTestBinding(t, db, prod.ID, mod2.ID, archA.ID)
	seedTestBinding(t, db, prod.ID, mod3.ID, archB.ID)
	seedTestBinding(t, db, prod.ID, mod4.ID, archC.ID)
	seedTestBinding(t, db, prod.ID, modUnmon.ID, archUnmon.ID)

	svcB := models.ModuleService{ProductID: prod.ID, ModuleElementID: models.UintPtr(mod3.ID), ServiceName: "dophi.b-ServiceB", CreatedBy: 1}
	db.Create(&svcB)
	svcA2 := models.ModuleService{ProductID: prod.ID, ModuleElementID: models.UintPtr(mod2.ID), ServiceName: "dophi.a-ServiceA2", CreatedBy: 1}
	db.Create(&svcA2)
	svcUnmon := models.ModuleService{ProductID: prod.ID, ModuleElementID: models.UintPtr(modUnmon.ID), ServiceName: "dophi.unmon-ServiceUnmon", CreatedBy: 1}
	db.Create(&svcUnmon)
	svcUnmonOutbound := models.ModuleService{ProductID: prod.ID, ModuleElementID: models.UintPtr(modUnmon.ID), ServiceName: "dophi.unmon-OutboundService", CreatedBy: 1}
	db.Create(&svcUnmonOutbound)
	svcC := models.ModuleService{ProductID: prod.ID, ModuleElementID: models.UintPtr(mod4.ID), ServiceName: "dophi.c-ServiceC", CreatedBy: 1}
	db.Create(&svcC)
	svcV := models.ModuleService{ProductID: prod.ID, ModuleElementID: models.UintPtr(mod3.ID), ServiceName: "dophi.v-ViolationService", CreatedBy: 1}
	db.Create(&svcV)

	db.Create(&models.ModuleDependency{ProductID: prod.ID, ConsumerElementID: mod1.ID, ServiceID: &svcB.ID, ProviderElementID: models.UintPtr(mod3.ID), CreatedBy: 1})
	db.Create(&models.ModuleDependency{ProductID: prod.ID, ConsumerElementID: mod1.ID, IsExternal: true, ExternalService: "pay.v1.ExternalGateway", CreatedBy: 1})
	db.Create(&models.ModuleDependency{ProductID: prod.ID, ConsumerElementID: mod1.ID, ServiceID: &svcUnmonOutbound.ID, ProviderElementID: models.UintPtr(modUnmon.ID), CreatedBy: 1})
	db.Create(&models.ModuleDependency{ProductID: prod.ID, ConsumerElementID: mod1.ID, ServiceID: &svcA2.ID, ProviderElementID: models.UintPtr(mod2.ID), CreatedBy: 1})
	db.Create(&models.ModuleDependency{ProductID: prod.ID, ConsumerElementID: mod1.ID, ServiceID: &svcUnmon.ID, ProviderElementID: models.UintPtr(modUnmon.ID), CreatedBy: 1})
	db.Create(&models.ModuleDependency{ProductID: prod.ID, ConsumerElementID: mod1.ID, ServiceID: &svcC.ID, ProviderElementID: models.UintPtr(mod4.ID), CreatedBy: 1})

	targetProcBytes, _ := json.Marshal([]uint64{procA.ID, procB.ID, procC.ID})
	session := models.RecordingSession{
		ProductID:        prod.ID,
		SessionNo:        "REC_SC06_TEST_001",
		Name:             "SC-06 架构一致性验证会话",
		Scope:            models.ScopeShared,
		OwnerID:          1,
		Status:           models.SessionStatusCompleted,
		TargetProcessIDs: datatypes.JSON(targetProcBytes),
		CreatedBy:        1,
	}
	if err := db.Create(&session).Error; err != nil {
		t.Fatalf("创建录制会话失败: %v", err)
	}

	now := time.Now()
	m1ID := uint64(mod1.ID)
	m2ID := uint64(mod2.ID)
	m3ID := uint64(mod3.ID)
	mUnmonID := uint64(modUnmon.ID)

	rec1 := models.RpcRecord{
		SessionID: session.ID, CreatedAt: now, AgentID: agt.ID, ProcessID: procA.ID, Direction: models.RpcDirEgress,
		ServiceName: "dophi.b-ServiceB", Operation: "MethodB", SrcModuleID: &m1ID, DstModuleID: &m3ID,
		SrcAttributionMode: AttributionUniqueDepend, ExchangeType: models.ExchangeUnary, SNO: models.U64Numeric(1001),
	}
	db.Create(&rec1)

	recExternal := models.RpcRecord{
		SessionID: session.ID, CreatedAt: now, AgentID: agt.ID, ProcessID: procA.ID, Direction: models.RpcDirEgress,
		ServiceName: "pay.v1.ExternalGateway", Operation: "PayMethod", SrcModuleID: &m1ID, DstModuleID: nil,
		SrcAttributionMode: AttributionSingleModuleProc, ExchangeType: models.ExchangeUnary, SNO: models.U64Numeric(1004),
	}
	db.Create(&recExternal)

	recOutbound := models.RpcRecord{
		SessionID: session.ID, CreatedAt: now, AgentID: agt.ID, ProcessID: procA.ID, Direction: models.RpcDirEgress,
		ServiceName: "dophi.unmon-OutboundService", Operation: "MethodOutbound", SrcModuleID: &m1ID, DstModuleID: &mUnmonID,
		SrcAttributionMode: AttributionUniqueDepend, ExchangeType: models.ExchangeUnary, SNO: models.U64Numeric(1005),
	}
	db.Create(&recOutbound)

	rec2 := models.RpcRecord{
		SessionID: session.ID, CreatedAt: now, AgentID: agt.ID, ProcessID: procA.ID, Direction: models.RpcDirEgress,
		ServiceName: "dophi.v-ViolationService", Operation: "UndeclaredMethod", SrcModuleID: &m1ID, DstModuleID: &m3ID,
		SrcAttributionMode: AttributionSingleModuleProc, ExchangeType: models.ExchangeUnary, SNO: models.U64Numeric(1002),
	}
	db.Create(&rec2)

	candBytes, _ := json.Marshal([]uint64{m1ID, m2ID})
	rec3 := models.RpcRecord{
		SessionID: session.ID, CreatedAt: now, AgentID: agt.ID, ProcessID: procA.ID, Direction: models.RpcDirEgress,
		ServiceName: "dophi.x-AmbiguousService", Operation: "AmbiguousMethod", SrcModuleID: nil,
		SrcAttributionMode: AttributionProcessLevel, SrcCandidateModuleIDs: datatypes.JSON(candBytes),
		ExchangeType: models.ExchangeUnary, SNO: models.U64Numeric(1003),
	}
	db.Create(&rec3)

	report, err := VerifySessionTopology(ctx, db, session.ID, true)
	if err != nil {
		t.Fatalf("VerifySessionTopology 失败: %v", err)
	}

	t.Logf("一致性比对结果: Verified=%d, OutboundVerified=%d, Violation=%d, NotObservable=%d, NotMonitored=%d, Uncovered=%d, Unattributed=%d",
		report.VerifiedCount, report.OutboundVerifiedCount, report.ViolationCount, report.NotObservableCount,
		report.NotMonitoredCount, report.UncoveredCount, report.UnattributedCount)

	if report.VerifiedCount != 2 {
		t.Errorf("预期 VerifiedCount=2 (内部闭环1+外部出站1)，实际: %d", report.VerifiedCount)
	}
	if report.OutboundVerifiedCount != 1 {
		t.Errorf("预期 OutboundVerifiedCount=1，实际: %d", report.OutboundVerifiedCount)
	}
	if report.ViolationCount != 1 {
		t.Errorf("预期 ViolationCount=1，实际: %d", report.ViolationCount)
	}
	if report.NotObservableCount != 1 {
		t.Errorf("预期 NotObservableCount=1，实际: %d", report.NotObservableCount)
	}
	if report.NotMonitoredCount != 1 {
		t.Errorf("预期 NotMonitoredCount=1，实际: %d", report.NotMonitoredCount)
	}
	if report.UncoveredCount != 1 {
		t.Errorf("预期 UncoveredCount=1，实际: %d", report.UncoveredCount)
	}
	if report.UnattributedCount != 1 {
		t.Errorf("预期 UnattributedCount=1，实际: %d", report.UnattributedCount)
	}
}

func TestVerifySessionTopology_DispatchAndImplUnresolved(t *testing.T) {
	db := setupIsolatedConsistencyDB(t)
	ctx := context.Background()

	prod := seedTestProduct(t, db, "DISP_PROD")
	sub := seedTestSubsystem(t, db, prod.ID, "SUB_DISP", "分发一致性子系统", nil, nil)
	grp := seedTestGroup(t, db, sub.ID, "GRP_DISP", "功能组", nil)

	libA := seedTestModule(t, db, prod.ID, grp.ID, "MOD_LIB_A", "定义库A", testModuleOpts{ModuleKind: models.ModuleKindContractLib})
	modB := seedTestModule(t, db, prod.ID, grp.ID, "MOD_IMPL_B", "实现模块B")
	modC := seedTestModule(t, db, prod.ID, grp.ID, "MOD_IMPL_C", "实现模块C")
	modX := seedTestModule(t, db, prod.ID, grp.ID, "MOD_DISP_X", "分发网关X")

	pgrp := models.ArchProcessGroup{ProductID: prod.ID, Code: "PGRP_DISP", Name: "进程组"}
	db.Create(&pgrp)
	apX := models.ArchProcess{ProductID: prod.ID, GroupID: models.Uint64Ptr(pgrp.ID), Code: "ARCH_X", Name: "网关进程X", DefaultListenPort: 18020}
	apB := models.ArchProcess{ProductID: prod.ID, GroupID: models.Uint64Ptr(pgrp.ID), Code: "ARCH_B", Name: "实现进程B", DefaultListenPort: 18021}
	apC := models.ArchProcess{ProductID: prod.ID, GroupID: models.Uint64Ptr(pgrp.ID), Code: "ARCH_C", Name: "实现进程C", DefaultListenPort: 18022}
	db.Create(&apX)
	db.Create(&apB)
	db.Create(&apC)

	seedTestBinding(t, db, prod.ID, modX.ID, apX.ID)
	seedTestBinding(t, db, prod.ID, modB.ID, apB.ID)
	seedTestBinding(t, db, prod.ID, modC.ID, apC.ID)

	agt := models.Agent{ProductID: prod.ID, Name: "agt-disp", Endpoint: "http://127.0.0.1:18029", Scope: models.ScopeShared, Status: models.AgentStatusOnline, CreatedBy: 1}
	db.Create(&agt)
	procX := models.Process{AgentID: agt.ID, Agent: &agt, ArchProcessID: apX.ID, EffectiveListenPort: 18020, CreatedBy: 1}
	procB := models.Process{AgentID: agt.ID, Agent: &agt, ArchProcessID: apB.ID, EffectiveListenPort: 18021, CreatedBy: 1}
	procC := models.Process{AgentID: agt.ID, Agent: &agt, ArchProcessID: apC.ID, EffectiveListenPort: 18022, CreatedBy: 1}
	db.Create(&procX)
	db.Create(&procB)
	db.Create(&procC)

	contract := models.ServiceContract{
		ProductID:        prod.ID,
		ServiceName:      "cros.dispatch.PayService",
		DefinerElementID: libA.ID,
		ProvideMode:      models.ContractProvideModeMultiImpl,
		CreatedBy:        1,
	}
	db.Create(&contract)

	msB := models.ModuleService{ProductID: prod.ID, ModuleElementID: models.UintPtr(modB.ID), ContractID: &contract.ID, ServiceName: contract.ServiceName, ImplKey: "alipay", CreatedBy: 1}
	msC := models.ModuleService{ProductID: prod.ID, ModuleElementID: models.UintPtr(modC.ID), ContractID: &contract.ID, ServiceName: contract.ServiceName, ImplKey: "wechat", CreatedBy: 1}
	db.Create(&msB)
	db.Create(&msC)

	depX := models.ModuleDependency{ProductID: prod.ID, ConsumerElementID: modX.ID, ContractID: &contract.ID, CreatedBy: 1}
	db.Create(&depX)

	targetPIDs, _ := json.Marshal([]uint64{procX.ID, procB.ID})
	session := models.RecordingSession{
		ProductID:          prod.ID,
		SessionNo:          "REC_DISP_01",
		Name:               "分发一致性会话",
		Scope:              models.ScopeShared,
		Status:             models.SessionStatusCompleted,
		TargetProcessIDs:   datatypes.JSON(targetPIDs),
		LeasedAgentIDs:     datatypes.JSON([]byte("[]")),
		ProcessSnapshots:   datatypes.JSON([]byte("[]")),
		EndpointSnapshots:  datatypes.JSON([]byte("[]")),
		ProcessDiagnostics: datatypes.JSON([]byte("[]")),
		CreatedBy:          1,
	}
	db.Create(&session)

	now := time.Now()
	mXID := uint64(modX.ID)
	mBID := uint64(modB.ID)

	rec1 := models.RpcRecord{
		SessionID: session.ID, CreatedAt: now, AgentID: agt.ID, ProcessID: procX.ID, Direction: models.RpcDirEgress,
		ServiceName: contract.ServiceName, Operation: "Pay", SrcModuleID: &mXID, DstModuleID: &mBID,
		DstContractID: &contract.ID, SrcAttributionMode: AttributionUniqueDepend,
	}
	rec2 := models.RpcRecord{
		SessionID: session.ID, CreatedAt: now, AgentID: agt.ID, ProcessID: procX.ID, Direction: models.RpcDirEgress,
		ServiceName: contract.ServiceName, Operation: "Pay", SrcModuleID: &mXID, DstModuleID: nil,
		DstContractID: &contract.ID, SrcAttributionMode: AttributionUniqueDepend,
	}
	db.Create(&rec1)
	db.Create(&rec2)

	report, err := VerifySessionTopology(ctx, db, session.ID, true)
	if err != nil {
		t.Fatalf("VerifySessionTopology 失败: %v", err)
	}

	foundUnresolved := false
	foundVerified := false
	for _, edge := range report.Edges {
		if edge.Status == StatusImplUnresolved {
			foundUnresolved = true
			if edge.DstModuleID == nil || *edge.DstModuleID != uint64(libA.ID) {
				t.Errorf("IMPL_UNRESOLVED 边的目标模块应为定义库 FM A (%d), got %v", libA.ID, edge.DstModuleID)
			}
			if edge.ContractID == nil || *edge.ContractID != contract.ID {
				t.Errorf("IMPL_UNRESOLVED 边应携带 ContractID=%d, got %v", contract.ID, edge.ContractID)
			}
		}
		if edge.Status == StatusVerified && edge.DstModuleID != nil && *edge.DstModuleID == mBID {
			foundVerified = true
		}
	}

	if !foundUnresolved {
		t.Errorf("预期生成 IMPL_UNRESOLVED 边，实际未检出")
	}
	if !foundVerified {
		t.Errorf("预期 X -> B 为 VERIFIED 边，实际未检出")
	}
	if report.ImplUnresolvedCount != 1 {
		t.Errorf("预期 ImplUnresolvedCount=1，实际: %d", report.ImplUnresolvedCount)
	}
}

func TestVerifySessionTopology_SpecificImplCrossCallViolation(t *testing.T) {
	db := setupIsolatedConsistencyDB(t)
	ctx := context.Background()

	prod := seedTestProduct(t, db, "CROSS_PROD")
	sub := seedTestSubsystem(t, db, prod.ID, "SUB_CROSS", "越权调用子系统", nil, nil)
	grp := seedTestGroup(t, db, sub.ID, "GRP_CROSS", "功能组", nil)

	libA := seedTestModule(t, db, prod.ID, grp.ID, "MOD_LIB_AC", "定义库AC", testModuleOpts{ModuleKind: models.ModuleKindContractLib})
	modB := seedTestModule(t, db, prod.ID, grp.ID, "MOD_B_ONLY", "模块B")
	modC := seedTestModule(t, db, prod.ID, grp.ID, "MOD_C_OTHER", "模块C")
	modX := seedTestModule(t, db, prod.ID, grp.ID, "MOD_X_CALLER", "调用方X")

	pgrp := models.ArchProcessGroup{ProductID: prod.ID, Code: "PGRP_CROSS", Name: "进程组"}
	db.Create(&pgrp)
	apX := models.ArchProcess{ProductID: prod.ID, GroupID: models.Uint64Ptr(pgrp.ID), Code: "ARCH_X2", Name: "网关进程X2", DefaultListenPort: 18030}
	apB := models.ArchProcess{ProductID: prod.ID, GroupID: models.Uint64Ptr(pgrp.ID), Code: "ARCH_B2", Name: "实现进程B2", DefaultListenPort: 18031}
	apC := models.ArchProcess{ProductID: prod.ID, GroupID: models.Uint64Ptr(pgrp.ID), Code: "ARCH_C2", Name: "实现进程C2", DefaultListenPort: 18032}
	db.Create(&apX)
	db.Create(&apB)
	db.Create(&apC)

	seedTestBinding(t, db, prod.ID, modX.ID, apX.ID)
	seedTestBinding(t, db, prod.ID, modB.ID, apB.ID)
	seedTestBinding(t, db, prod.ID, modC.ID, apC.ID)

	agt := models.Agent{ProductID: prod.ID, Name: "agt-cross", Endpoint: "http://127.0.0.1:18039", Scope: models.ScopeShared, Status: models.AgentStatusOnline, CreatedBy: 1}
	db.Create(&agt)
	procX := models.Process{AgentID: agt.ID, Agent: &agt, ArchProcessID: apX.ID, EffectiveListenPort: 18030, CreatedBy: 1}
	procB := models.Process{AgentID: agt.ID, Agent: &agt, ArchProcessID: apB.ID, EffectiveListenPort: 18031, CreatedBy: 1}
	procC := models.Process{AgentID: agt.ID, Agent: &agt, ArchProcessID: apC.ID, EffectiveListenPort: 18032, CreatedBy: 1}
	db.Create(&procX)
	db.Create(&procB)
	db.Create(&procC)

	contract := models.ServiceContract{
		ProductID:        prod.ID,
		ServiceName:      "cros.cross.PayService",
		DefinerElementID: libA.ID,
		ProvideMode:      models.ContractProvideModeMultiImpl,
		CreatedBy:        1,
	}
	db.Create(&contract)

	msB := models.ModuleService{ProductID: prod.ID, ModuleElementID: models.UintPtr(modB.ID), ContractID: &contract.ID, ServiceName: contract.ServiceName, ImplKey: "alipay", CreatedBy: 1}
	msC := models.ModuleService{ProductID: prod.ID, ModuleElementID: models.UintPtr(modC.ID), ContractID: &contract.ID, ServiceName: contract.ServiceName, ImplKey: "wechat", CreatedBy: 1}
	db.Create(&msB)
	db.Create(&msC)

	depXtoB := models.ModuleDependency{ProductID: prod.ID, ConsumerElementID: modX.ID, ServiceID: &msB.ID, ProviderElementID: models.UintPtr(modB.ID), CreatedBy: 1}
	db.Create(&depXtoB)

	targetPIDs, _ := json.Marshal([]uint64{procX.ID, procB.ID, procC.ID})
	session := models.RecordingSession{
		ProductID:          prod.ID,
		SessionNo:          "REC_CROSS_01",
		Name:               "越权调用测试会话",
		Scope:              models.ScopeShared,
		Status:             models.SessionStatusCompleted,
		TargetProcessIDs:   datatypes.JSON(targetPIDs),
		LeasedAgentIDs:     datatypes.JSON([]byte("[]")),
		ProcessSnapshots:   datatypes.JSON([]byte("[]")),
		EndpointSnapshots:  datatypes.JSON([]byte("[]")),
		ProcessDiagnostics: datatypes.JSON([]byte("[]")),
		CreatedBy:          1,
	}
	db.Create(&session)

	now := time.Now()
	mXID := uint64(modX.ID)
	mCID := uint64(modC.ID)
	recCallC := models.RpcRecord{
		SessionID: session.ID, CreatedAt: now, AgentID: agt.ID, ProcessID: procX.ID, Direction: models.RpcDirEgress,
		ServiceName: contract.ServiceName, Operation: "Pay", SrcModuleID: &mXID, DstModuleID: &mCID,
		DstContractID: &contract.ID, SrcAttributionMode: AttributionUniqueDepend,
	}
	db.Create(&recCallC)

	report, err := VerifySessionTopology(ctx, db, session.ID, true)
	if err != nil {
		t.Fatalf("VerifySessionTopology 失败: %v", err)
	}

	foundViolationC := false
	foundUncoveredB := false
	for _, edge := range report.Edges {
		if edge.Status == StatusViolation && edge.DstModuleID != nil && *edge.DstModuleID == mCID {
			foundViolationC = true
		}
		if edge.Status == StatusUncovered && edge.DstModuleID != nil && *edge.DstModuleID == uint64(modB.ID) {
			foundUncoveredB = true
		}
	}

	if !foundViolationC {
		t.Errorf("针对未声明的实现 C 调用必须判定为 VIOLATION，实际未检出")
	}
	if !foundUncoveredB {
		t.Errorf("已声明但未调用的实现 B 必须判定为 UNCOVERED，实际未检出")
	}
}

func TestVerifyProcessObservedCalls_ExpandsDispatchContractInstances_G06(t *testing.T) {
	db := setupIsolatedConsistencyDB(t)
	ctx := context.Background()

	prod := seedTestProduct(t, db, "F27_PROD")
	sub := seedTestSubsystem(t, db, prod.ID, "SUB_F27_EXP", "F27展开子系统", nil, nil)
	grp := seedTestGroup(t, db, sub.ID, "GRP_F27_EXP", "功能组", nil)
	pgrp := models.ArchProcessGroup{ProductID: prod.ID, Code: "PGRP_F27_EXP", Name: "进程组"}
	_ = db.Create(&pgrp).Error
	apOrder := models.ArchProcess{ProductID: prod.ID, GroupID: models.Uint64Ptr(pgrp.ID), Code: "ap-order-f27", Name: "订单进程"}
	_ = db.Create(&apOrder).Error

	modLib := seedTestModule(t, db, prod.ID, grp.ID, "MOD_LIB_F27", "契约库", testModuleOpts{ModuleKind: models.ModuleKindContractLib})
	modOrder := seedTestModule(t, db, prod.ID, grp.ID, "MOD_ORDER_F27", "订单模块", testModuleOpts{ArchProcessID: &apOrder.ID})
	modWechat := seedTestModule(t, db, prod.ID, grp.ID, "MOD_WECHAT_F27", "微信支付模块")
	modAlipay := seedTestModule(t, db, prod.ID, grp.ID, "MOD_ALIPAY_F27", "支付宝模块")

	contract := models.ServiceContract{ProductID: prod.ID, ServiceName: "demo.payment.PaymentService", DefinerElementID: modLib.ID, ProvideMode: models.ContractProvideModeMultiImpl}
	_ = db.Create(&contract).Error
	_ = db.Create(&models.ModuleService{ProductID: prod.ID, ModuleElementID: models.UintPtr(modWechat.ID), ContractID: &contract.ID, ServiceName: "PaymentService-WeChat", ProtoServiceName: "demo.payment.PaymentService", ImplKey: "WeChat", IsCustomServiceName: true}).Error
	_ = db.Create(&models.ModuleService{ProductID: prod.ID, ModuleElementID: models.UintPtr(modAlipay.ID), ContractID: &contract.ID, ServiceName: "PaymentService-Alipay", ProtoServiceName: "demo.payment.PaymentService", ImplKey: "Alipay", IsCustomServiceName: true}).Error

	_ = db.Create(&models.ModuleDependency{
		ProductID:         prod.ID,
		ConsumerElementID: modOrder.ID,
		ContractID:        &contract.ID,
	}).Error

	observed := []agentproto.ObservedEgressCall{
		{ServiceName: "PaymentService-WeChat", Operation: "Pay", CallCount: 1},
		{ServiceName: "PaymentService-Alipay", Operation: "Pay", CallCount: 1},
	}
	violations, err := VerifyProcessObservedCalls(ctx, db, apOrder.ID, observed)
	if err != nil {
		t.Fatalf("VerifyProcessObservedCalls failed: %v", err)
	}
	if len(violations) != 0 {
		t.Fatalf("DISPATCH 依赖应自动放行全部契约实现实例，实际误报违规: %+v", violations)
	}

	violations2, err := VerifyProcessObservedCalls(ctx, db, apOrder.ID, append(observed, agentproto.ObservedEgressCall{
		ServiceName: "UnknownService-X", Operation: "Ping", CallCount: 1,
	}))
	if err != nil {
		t.Fatalf("VerifyProcessObservedCalls 2 failed: %v", err)
	}
	if len(violations2) != 1 || violations2[0].ServiceName != "UnknownService-X" {
		t.Fatalf("expected 1 violation for UnknownService-X, got %+v", violations2)
	}
}

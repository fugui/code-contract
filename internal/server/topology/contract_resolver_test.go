package topology

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"code-contract/models"
	"gorm.io/datatypes"
)

func TestResolveDestinationModule_MultiImplThreeTierFallback(t *testing.T) {
	db := setupIsolatedTopologyDB(t)
	ctx := context.Background()

	prod := seedTestProduct(t, db, "RES_PROD")
	sub := seedTestSubsystem(t, db, prod.ID, "SUB_RES", "解析器测试子系统", nil, nil)
	grp := seedTestGroup(t, db, sub.ID, "GRP_RES", "解析器功能组", nil)

	// 定义库 A
	libA := seedTestModule(t, db, prod.ID, grp.ID, "MOD_LIB_A", "接口定义库A", testModuleOpts{
		ModuleKind: models.ModuleKindContractLib,
	})

	// 架构进程 B 与 C
	apg := models.ArchProcessGroup{ProductID: prod.ID, Code: "APG_RES", Name: "进程组"}
	db.Create(&apg)
	apB := models.ArchProcess{ProductID: prod.ID, GroupID: models.Uint64Ptr(apg.ID), Code: "PROC_B", Name: "进程B", DefaultListenPort: 8081}
	apC := models.ArchProcess{ProductID: prod.ID, GroupID: models.Uint64Ptr(apg.ID), Code: "PROC_C", Name: "进程C", DefaultListenPort: 8082}
	db.Create(&apB)
	db.Create(&apC)

	// 业务模块 B 与 C
	modB := seedTestModule(t, db, prod.ID, grp.ID, "MOD_BIZ_B", "业务实现模块B", testModuleOpts{ArchProcessID: &apB.ID})
	modC := seedTestModule(t, db, prod.ID, grp.ID, "MOD_BIZ_C", "业务实现模块C", testModuleOpts{ArchProcessID: &apC.ID})

	// 2. 注册多实现契约
	contract, err := CreateServiceContract(db, ServiceContractInput{
		ProductID:       prod.ID,
		ServiceName:     "cros.trade.PayService",
		DefinerModuleID: uint64(libA.ID),
	})
	if err != nil {
		t.Fatalf("注册契约失败: %v", err)
	}

	// 模块 B 登记实现 alipay
	_, err = CreateModuleService(db, ModuleServiceInput{
		ModuleID:    uint64(modB.ID),
		ServiceName: "cros.trade.PayService",
		ContractID:  &contract.ID,
		ImplKey:     "alipay",
	})
	if err != nil {
		t.Fatalf("注册实现 alipay 失败: %v", err)
	}

	// 模块 C 登记实现 wechat
	_, err = CreateModuleService(db, ModuleServiceInput{
		ModuleID:    uint64(modC.ID),
		ServiceName: "cros.trade.PayService",
		ContractID:  &contract.ID,
		ImplKey:     "wechat",
	})
	if err != nil {
		t.Fatalf("注册实现 wechat 失败: %v", err)
	}

	// 模块 B 登记独占服务 RefundService
	_, err = CreateModuleService(db, ModuleServiceInput{
		ModuleID:    uint64(modB.ID),
		ServiceName: "cros.trade.RefundService",
	})
	if err != nil {
		t.Fatalf("注册独占服务失败: %v", err)
	}

	// 3. 加载解析器
	resolver, err := LoadContractResolverForProduct(ctx, db, prod.ID)
	if err != nil {
		t.Fatalf("LoadContractResolverForProduct 失败: %v", err)
	}

	// --- Tier 1 验证：独占服务直穿模块 B，ContractID 为 nil ---
	mID, cID := resolver.ResolveDestinationFull("cros.trade.RefundService", models.RpcDirEgress, 0, "127.0.0.1:8081", nil, nil, nil)
	if mID == nil || *mID != uint64(modB.ID) || cID != nil {
		t.Fatalf("Tier 1 独占服务定位失败, got mod=%v, contract=%v", mID, cID)
	}

	// --- Tier 2a 验证：多实现契约 INGRESS 调用，通过 targetArchProcID 直穿模块 B ---
	mID, cID = resolver.ResolveDestinationFull("cros.trade.PayService", models.RpcDirIngress, apB.ID, "127.0.0.1:8081", nil, nil, nil)
	if mID == nil || *mID != uint64(modB.ID) {
		t.Fatalf("Tier 2a INGRESS 模块B判定失败, got mod=%v", mID)
	}
	if cID == nil || *cID != contract.ID {
		t.Fatalf("Tier 2a 期望 contractID=%d, got %v", contract.ID, cID)
	}

	// --- Tier 2b 验证：多实现契约 EGRESS 调用，通过 endpoint_snapshots 匹配 port 8082 直穿模块 C ---
	snapshots := []models.EndpointSnapshotItem{
		{
			IP:            "127.0.0.1",
			Port:          8082,
			ArchProcessID: apC.ID,
			ModuleIDs:     []uint64{uint64(modC.ID)},
		},
	}
	mID, cID = resolver.ResolveDestinationFull("cros.trade.PayService", models.RpcDirEgress, 0, "127.0.0.1:8082", snapshots, nil, nil)
	if mID == nil || *mID != uint64(modC.ID) {
		t.Fatalf("Tier 2b 快照直穿模块C判定失败, got mod=%v", mID)
	}
	if cID == nil || *cID != contract.ID {
		t.Fatalf("Tier 2b 期望 contractID=%d, got %v", contract.ID, cID)
	}

	// --- Tier 2c 验证：多实现契约 EGRESS 调用，通过 envProcesses 直穿模块 B ---
	envProcs := map[string]uint64{
		"192.168.1.100:8081": apB.ID,
	}
	mID, cID = resolver.ResolveDestinationFull("cros.trade.PayService", models.RpcDirEgress, 0, "192.168.1.100:8081", nil, envProcs, nil)
	if mID == nil || *mID != uint64(modB.ID) {
		t.Fatalf("Tier 2c envProcesses 直穿模块B判定失败, got mod=%v", mID)
	}
	if cID == nil || *cID != contract.ID {
		t.Fatalf("Tier 2c 期望 contractID=%d, got %v", contract.ID, cID)
	}

	// --- Tier 2e 验证：无法裁决实现时，返回 dstModuleID=nil, dstContractID=contract.ID (严禁盲分 FM A) ---
	mID, cID = resolver.ResolveDestinationFull("cros.trade.PayService", models.RpcDirEgress, 0, "10.0.0.99:9999", nil, nil, nil)
	if mID != nil {
		t.Fatalf("Tier 2e 无法裁决时 dstModuleID 必须为 nil, got %v", *mID)
	}
	if cID == nil || *cID != contract.ID {
		t.Fatalf("Tier 2e 期望保留 contractID=%d, got %v", contract.ID, cID)
	}

	// --- Tier 3 验证：未登记服务，返回 nil, nil ---
	mID, cID = resolver.ResolveDestinationFull("unknown.Service", models.RpcDirEgress, 0, "127.0.0.1:8081", nil, nil, nil)
	if mID != nil || cID != nil {
		t.Fatalf("Tier 3 未知服务期望 nil, nil, got mod=%v, contract=%v", mID, cID)
	}
}

func TestCompileProcessDownstreams_ExpandDispatchContract(t *testing.T) {
	db := setupIsolatedTopologyDB(t)

	prod := seedTestProduct(t, db, "DS_PROD")
	sub := seedTestSubsystem(t, db, prod.ID, "SUB_DS", "下游展开子系统", nil, nil)
	grp := seedTestGroup(t, db, sub.ID, "GRP_DS", "下游展开功能组", nil)

	libA := seedTestModule(t, db, prod.ID, grp.ID, "MOD_LIB_A2", "接口库A2", testModuleOpts{
		ModuleKind: models.ModuleKindContractLib,
	})

	apg := models.ArchProcessGroup{ProductID: prod.ID, Code: "APG_DS", Name: "进程组"}
	db.Create(&apg)
	apX := models.ArchProcess{ProductID: prod.ID, GroupID: models.Uint64Ptr(apg.ID), Code: "PROC_X", Name: "分发网关进程X", DefaultListenPort: 8080}
	apB := models.ArchProcess{ProductID: prod.ID, GroupID: models.Uint64Ptr(apg.ID), Code: "PROC_B", Name: "实现进程B", DefaultListenPort: 8081}
	apC := models.ArchProcess{ProductID: prod.ID, GroupID: models.Uint64Ptr(apg.ID), Code: "PROC_C", Name: "实现进程C", DefaultListenPort: 8082}
	db.Create(&apX)
	db.Create(&apB)
	db.Create(&apC)

	modX := seedTestModule(t, db, prod.ID, grp.ID, "MOD_GW_X", "分发网关模块X", testModuleOpts{ArchProcessID: &apX.ID})
	modB := seedTestModule(t, db, prod.ID, grp.ID, "MOD_IMPL_B", "实现模块B", testModuleOpts{ArchProcessID: &apB.ID})
	modC := seedTestModule(t, db, prod.ID, grp.ID, "MOD_IMPL_C", "实现模块C", testModuleOpts{ArchProcessID: &apC.ID})

	agt := models.Agent{ProductID: prod.ID, Name: "agt-local", Endpoint: "127.0.0.1:8090", Scope: models.ScopeShared, Status: models.AgentStatusOnline}
	db.Create(&agt)

	pX, _ := CreateProcess(db, ProcessInput{AgentID: agt.ID, ArchProcessID: apX.ID, ListenPort: 8080})
	_, _ = CreateProcess(db, ProcessInput{AgentID: agt.ID, ArchProcessID: apB.ID, ListenPort: 8081})
	_, _ = CreateProcess(db, ProcessInput{AgentID: agt.ID, ArchProcessID: apC.ID, ListenPort: 8082})

	contract, _ := CreateServiceContract(db, ServiceContractInput{
		ProductID:       prod.ID,
		ServiceName:     "cros.dispatch.OrderService",
		DefinerModuleID: uint64(libA.ID),
	})
	_, _ = CreateModuleService(db, ModuleServiceInput{
		ModuleID:    uint64(modB.ID),
		ServiceName: "cros.dispatch.OrderService",
		ContractID:  &contract.ID,
		ImplKey:     "impl_b",
	})
	_, _ = CreateModuleService(db, ModuleServiceInput{
		ModuleID:    uint64(modC.ID),
		ServiceName: "cros.dispatch.OrderService",
		ContractID:  &contract.ID,
		ImplKey:     "impl_c",
	})

	_, err := CreateModuleDependency(db, ModuleDependencyInput{
		ConsumerModuleID: uint64(modX.ID),
		ContractID:       &contract.ID,
	})
	if err != nil {
		t.Fatalf("声明 DISPATCH 契约依赖失败: %v", err)
	}

	downstreams, err := CompileProcessDownstreams(db, pX.ID, nil, nil)
	if err != nil {
		t.Fatalf("CompileProcessDownstreams 失败: %v", err)
	}

	foundB := false
	foundC := false
	for _, ds := range downstreams {
		if ds.Port == 8081 && ds.DstTag == apB.Code {
			foundB = true
		}
		if ds.Port == 8082 && ds.DstTag == apC.Code {
			foundC = true
		}
	}

	if !foundB {
		t.Fatalf("下游清单中缺少实现进程 B 的端点 (8081, DstTag=%s), downstreams=%+v", apB.Code, downstreams)
	}
	if !foundC {
		t.Fatalf("下游清单中缺少实现进程 C 的端点 (8082, DstTag=%s), downstreams=%+v", apC.Code, downstreams)
	}
}

func TestOfflineBatchAttribution_MultiImplThreeTier(t *testing.T) {
	db := setupIsolatedTopologyDB(t)
	ctx := context.Background()

	prod := seedTestProduct(t, db, "ATTR_PROD")
	sub := seedTestSubsystem(t, db, prod.ID, "SUB_ATTR", "归集测试子系统", nil, nil)
	grp := seedTestGroup(t, db, sub.ID, "GRP_ATTR", "归集功能组", nil)

	libA := seedTestModule(t, db, prod.ID, grp.ID, "MOD_LIB_ATTR", "接口库ATTR", testModuleOpts{
		ModuleKind: models.ModuleKindContractLib,
	})

	apg := models.ArchProcessGroup{ProductID: prod.ID, Code: "APG_ATTR", Name: "归集进程组"}
	db.Create(&apg)
	apB := models.ArchProcess{ProductID: prod.ID, GroupID: models.Uint64Ptr(apg.ID), Code: "PROC_ATTR_B", Name: "进程B", DefaultListenPort: 8081}
	apC := models.ArchProcess{ProductID: prod.ID, GroupID: models.Uint64Ptr(apg.ID), Code: "PROC_ATTR_C", Name: "进程C", DefaultListenPort: 8082}
	db.Create(&apB)
	db.Create(&apC)

	modB := seedTestModule(t, db, prod.ID, grp.ID, "MOD_B", "模块B", testModuleOpts{ArchProcessID: &apB.ID})
	modC := seedTestModule(t, db, prod.ID, grp.ID, "MOD_C", "模块C", testModuleOpts{ArchProcessID: &apC.ID})

	agt := models.Agent{ProductID: prod.ID, Name: "agt-attr", Endpoint: "127.0.0.1:8090", Scope: models.ScopeShared, Status: models.AgentStatusOnline}
	db.Create(&agt)
	pB, _ := CreateProcess(db, ProcessInput{AgentID: agt.ID, ArchProcessID: apB.ID, ListenPort: 8081})
	pC, _ := CreateProcess(db, ProcessInput{AgentID: agt.ID, ArchProcessID: apC.ID, ListenPort: 8082})

	contract, _ := CreateServiceContract(db, ServiceContractInput{
		ProductID:       prod.ID,
		ServiceName:     "cros.attr.PaymentService",
		DefinerModuleID: uint64(libA.ID),
	})
	_, _ = CreateModuleService(db, ModuleServiceInput{
		ModuleID:    uint64(modB.ID),
		ServiceName: "cros.attr.PaymentService",
		ContractID:  &contract.ID,
		ImplKey:     "alipay",
	})
	_, _ = CreateModuleService(db, ModuleServiceInput{
		ModuleID:    uint64(modC.ID),
		ServiceName: "cros.attr.PaymentService",
		ContractID:  &contract.ID,
		ImplKey:     "wechat",
	})

	epSnapshots := []models.EndpointSnapshotItem{
		{
			IP:            "127.0.0.1",
			Port:          8082,
			ArchProcessID: apC.ID,
			ProcessID:     pC.ID,
			ModuleIDs:     []uint64{uint64(modC.ID)},
		},
	}
	epBytes, _ := json.Marshal(epSnapshots)
	session := models.RecordingSession{
		ProductID:          prod.ID,
		SessionNo:          "REC_ATTR_01",
		Name:               "归集测试批次",
		Scope:              models.ScopeShared,
		Status:             models.SessionStatusCompleted,
		TargetProcessIDs:   datatypes.JSON([]byte("[]")),
		LeasedAgentIDs:     datatypes.JSON([]byte("[]")),
		ProcessSnapshots:   datatypes.JSON([]byte("[]")),
		ProcessDiagnostics: datatypes.JSON([]byte("[]")),
		EndpointSnapshots:  datatypes.JSON(epBytes),
	}
	db.Create(&session)

	now := time.Now()
	rec1 := models.RpcRecord{
		CreatedAt:   now,
		SessionID:   session.ID,
		ProcessID:   pB.ID,
		Direction:   models.RpcDirIngress,
		ServiceName: "cros.attr.PaymentService",
		Operation:   "Pay",
		DstAddr:     "127.0.0.1:8081",
	}
	rec2 := models.RpcRecord{
		CreatedAt:   now,
		SessionID:   session.ID,
		ProcessID:   pB.ID,
		Direction:   models.RpcDirEgress,
		ServiceName: "cros.attr.PaymentService",
		Operation:   "Pay",
		DstAddr:     "127.0.0.1:8082",
	}
	rec3 := models.RpcRecord{
		CreatedAt:   now,
		SessionID:   session.ID,
		ProcessID:   pB.ID,
		Direction:   models.RpcDirEgress,
		ServiceName: "cros.attr.PaymentService",
		Operation:   "Pay",
		DstAddr:     "10.10.10.10:9999",
	}
	db.Create(&rec1)
	db.Create(&rec2)
	db.Create(&rec3)

	err := OfflineBatchAttribution(ctx, db, session.ID)
	if err != nil {
		t.Fatalf("OfflineBatchAttribution 失败: %v", err)
	}

	var res1, res2, res3 models.RpcRecord
	db.First(&res1, rec1.ID)
	db.First(&res2, rec2.ID)
	db.First(&res3, rec3.ID)

	if res1.DstModuleID == nil || *res1.DstModuleID != uint64(modB.ID) || res1.DstContractID == nil || *res1.DstContractID != contract.ID {
		t.Fatalf("rec1 归集不符合预期: mod=%v, contract=%v", res1.DstModuleID, res1.DstContractID)
	}
	if res2.DstModuleID == nil || *res2.DstModuleID != uint64(modC.ID) || res2.DstContractID == nil || *res2.DstContractID != contract.ID {
		t.Fatalf("rec2 归集不符合预期: mod=%v, contract=%v", res2.DstModuleID, res2.DstContractID)
	}
	if res3.DstModuleID != nil || res3.DstContractID == nil || *res3.DstContractID != contract.ID {
		t.Fatalf("rec3 归集不符合预期 (应为 nil, contractID): mod=%v, contract=%v", res3.DstModuleID, res3.DstContractID)
	}
}

func TestCustomServiceName_Tier1bAttributionAndConsistencyAndGraph(t *testing.T) {
	db := setupIsolatedTopologyDB(t)
	ctx := context.Background()

	prod := seedTestProduct(t, db, "ALIAS_PROD")
	sub := seedTestSubsystem(t, db, prod.ID, "SUB_ALIAS", "自定义名子系统", nil, nil)
	grp := seedTestGroup(t, db, sub.ID, "GRP_ALIAS", "自定义名功能组", nil)

	libA := seedTestModule(t, db, prod.ID, grp.ID, "LIB_SYNC_E2E", "SyncService LIB", testModuleOpts{
		ModuleKind: models.ModuleKindContractLib,
	})

	apg := models.ArchProcessGroup{ProductID: prod.ID, Code: "APG_ALIAS", Name: "Alias进程组"}
	db.Create(&apg)
	apCaller := models.ArchProcess{ProductID: prod.ID, GroupID: models.Uint64Ptr(apg.ID), Code: "PROC_CALLER", Name: "调度进程", DefaultListenPort: 19100}
	apShared := models.ArchProcess{ProductID: prod.ID, GroupID: models.Uint64Ptr(apg.ID), Code: "PROC_WORKERS", Name: "共署实现进程", DefaultListenPort: 19101}
	db.Create(&apCaller)
	db.Create(&apShared)

	modCaller := seedTestModule(t, db, prod.ID, grp.ID, "MOD_CALLER", "调度模块", testModuleOpts{ArchProcessID: &apCaller.ID})
	modDH := seedTestModule(t, db, prod.ID, grp.ID, "MOD_DH_E2E", "DH实现", testModuleOpts{ArchProcessID: &apShared.ID})
	modKH := seedTestModule(t, db, prod.ID, grp.ID, "MOD_KH_E2E", "KH实现", testModuleOpts{ArchProcessID: &apShared.ID})

	agt := models.Agent{ProductID: prod.ID, Name: "agt-alias", Endpoint: "127.0.0.1:19190", Scope: models.ScopeShared, Status: models.AgentStatusOnline}
	db.Create(&agt)
	pCaller, _ := CreateProcess(db, ProcessInput{AgentID: agt.ID, ArchProcessID: apCaller.ID, ListenPort: 19100})
	pShared, _ := CreateProcess(db, ProcessInput{AgentID: agt.ID, ArchProcessID: apShared.ID, ListenPort: 19101})

	contract, _ := CreateServiceContract(db, ServiceContractInput{
		ProductID:       prod.ID,
		ServiceName:     "SyncService",
		DefinerModuleID: uint64(libA.ID),
	})
	if _, err := CreateModuleService(db, ModuleServiceInput{
		ModuleID:    uint64(modDH.ID),
		ContractID:  &contract.ID,
		ImplKey:     "DH",
		ServiceName: "DH_SyncService",
	}); err != nil {
		t.Fatalf("创建 DH_SyncService 失败: %v", err)
	}
	if _, err := CreateModuleService(db, ModuleServiceInput{
		ModuleID:    uint64(modKH.ID),
		ContractID:  &contract.ID,
		ImplKey:     "KH",
		ServiceName: "KH_SyncService",
	}); err != nil {
		t.Fatalf("创建 KH_SyncService 失败: %v", err)
	}

	if _, err := CreateModuleDependency(db, ModuleDependencyInput{
		ConsumerModuleID: uint64(modCaller.ID),
		ContractID:       &contract.ID,
	}); err != nil {
		t.Fatalf("声明 DISPATCH 依赖失败: %v", err)
	}

	// 1. OfflineBatchAttribution Tier 1b
	targetBytes, _ := json.Marshal([]uint64{pCaller.ID, pShared.ID})
	session := models.RecordingSession{
		ProductID:          prod.ID,
		SessionNo:          "REC_ALIAS_01",
		Name:               "别名归因会话",
		Scope:              models.ScopeShared,
		Status:             models.SessionStatusCompleted,
		TargetProcessIDs:   datatypes.JSON(targetBytes),
		LeasedAgentIDs:     datatypes.JSON([]byte("[]")),
		ProcessSnapshots:   datatypes.JSON([]byte("[]")),
		EndpointSnapshots:  datatypes.JSON([]byte("[]")),
		ProcessDiagnostics: datatypes.JSON([]byte("[]")),
	}
	db.Create(&session)

	rec := models.RpcRecord{
		CreatedAt:   time.Now(),
		SessionID:   session.ID,
		ProcessID:   pCaller.ID,
		Direction:   models.RpcDirEgress,
		ServiceName: "DH_SyncService",
		Operation:   "Sync",
		DstAddr:     "10.99.99.99:9999",
	}
	db.Create(&rec)

	if err := OfflineBatchAttribution(ctx, db, session.ID); err != nil {
		t.Fatalf("OfflineBatchAttribution 失败: %v", err)
	}

	var updatedRec models.RpcRecord
	db.First(&updatedRec, rec.ID)
	if updatedRec.SrcModuleID == nil || *updatedRec.SrcModuleID != uint64(modCaller.ID) {
		t.Fatalf("期望 SrcModuleID=%d, got %v", modCaller.ID, updatedRec.SrcModuleID)
	}
	if updatedRec.DstModuleID == nil || *updatedRec.DstModuleID != uint64(modDH.ID) || updatedRec.DstContractID == nil || *updatedRec.DstContractID != contract.ID {
		t.Fatalf("Tier 1b 归因失败: dstMod=%v, dstContract=%v", updatedRec.DstModuleID, updatedRec.DstContractID)
	}

	// 2. VerifySessionTopology
	report, err := VerifySessionTopology(ctx, db, session.ID, true)
	if err != nil {
		t.Fatalf("VerifySessionTopology 失败: %v", err)
	}
	foundDHVerified := false
	foundKHUncovered := false
	for _, edge := range report.Edges {
		if edge.ServiceName == "DH_SyncService" && edge.Status == StatusVerified {
			foundDHVerified = true
			if edge.ContractServiceName != "SyncService" {
				t.Errorf("期望 ContractServiceName=SyncService, got %s", edge.ContractServiceName)
			}
		}
		if edge.ServiceName == "KH_SyncService" && edge.Status == StatusUncovered {
			foundKHUncovered = true
		}
	}
	if !foundDHVerified || !foundKHUncovered {
		t.Fatalf("一致性边结果不符: dhVerified=%v khUncovered=%v edges=%+v", foundDHVerified, foundKHUncovered, report.Edges)
	}

	// 3. BuildTopologyGraphForProduct
	gLog, err := BuildTopologyGraphForProduct(db, prod.ID, TopologyViewLogical)
	if err != nil {
		t.Fatalf("BuildTopologyGraphForProduct(LOGICAL) 失败: %v", err)
	}
	var foundAgg, foundExpDH, foundExpKH bool
	for _, edge := range gLog.Edges {
		if edge.SourceNodeID == "mod_"+stringUint(uint64(modCaller.ID)) && edge.ContractID != nil && *edge.ContractID == contract.ID {
			if edge.TargetNodeID == "mod_"+stringUint(uint64(libA.ID)) && edge.ImplKey == "" {
				foundAgg = true
			}
			if edge.TargetNodeID == "mod_"+stringUint(uint64(modDH.ID)) && edge.ImplKey == "DH" {
				foundExpDH = true
			}
			if edge.TargetNodeID == "mod_"+stringUint(uint64(modKH.ID)) && edge.ImplKey == "KH" {
				foundExpKH = true
			}
		}
	}
	if !foundAgg || !foundExpDH || !foundExpKH {
		t.Fatalf("逻辑拓扑图缺少聚合或展开边: agg=%v dh=%v kh=%v", foundAgg, foundExpDH, foundExpKH)
	}

	gPhys, err := BuildTopologyGraphForProduct(db, prod.ID, TopologyViewPhysical)
	if err != nil {
		t.Fatalf("BuildTopologyGraphForProduct(PHYSICAL) 失败: %v", err)
	}
	var foundPhysDH, foundPhysKH bool
	for _, edge := range gPhys.Edges {
		if edge.SourceNodeID == "mod_"+stringUint(uint64(modCaller.ID)) && edge.ContractID != nil && *edge.ContractID == contract.ID {
			if edge.TargetNodeID == "mod_"+stringUint(uint64(modDH.ID)) && edge.ImplKey == "DH" {
				foundPhysDH = true
			}
			if edge.TargetNodeID == "mod_"+stringUint(uint64(modKH.ID)) && edge.ImplKey == "KH" {
				foundPhysKH = true
			}
		}
	}
	if !foundPhysDH || !foundPhysKH {
		t.Fatalf("物理拓扑图缺少展开边: physDH=%v physKH=%v", foundPhysDH, foundPhysKH)
	}
}

func stringUint(v uint64) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestContractResolver_ShortNameContractFallback_AndNoAliasOverwrite(t *testing.T) {
	db := setupIsolatedTopologyDB(t)
	ctx := context.Background()

	prod := seedTestProduct(t, db, "RES_SHORT_PROD")
	sub := seedTestSubsystem(t, db, prod.ID, "SUB_RES_SHORT", "短名解析测试子系统", nil, nil)
	grp := seedTestGroup(t, db, sub.ID, "GRP_RES_SHORT", "短名解析功能组", nil)
	libMod := seedTestModule(t, db, prod.ID, grp.ID, "MOD_LIB_SHORT", "短名契约库", testModuleOpts{ModuleKind: models.ModuleKindContractLib})
	modAlipay := seedTestModule(t, db, prod.ID, grp.ID, "MOD_ALIPAY", "支付宝模块")
	modWechat := seedTestModule(t, db, prod.ID, grp.ID, "MOD_WECHAT", "微信模块")
	modAcc1 := seedTestModule(t, db, prod.ID, grp.ID, "MOD_ACC1", "账户1模块")
	modAcc2 := seedTestModule(t, db, prod.ID, grp.ID, "MOD_ACC2", "账户2模块")
	modSingleExcl := seedTestModule(t, db, prod.ID, grp.ID, "MOD_SINGLE_EXCL", "单独占模块")

	// 1. 多实现契约 demo.payment.PaymentService
	contract := models.ServiceContract{
		ProductID:        prod.ID,
		ServiceName:      "demo.payment.PaymentService",
		DefinerElementID: libMod.ID,
		ProvideMode:      models.ContractProvideModeMultiImpl,
	}
	if err := db.Create(&contract).Error; err != nil {
		t.Fatalf("create contract: %v", err)
	}
	_ = db.Create(&models.ModuleService{
		ProductID:           prod.ID,
		ModuleElementID:     models.UintPtr(modAlipay.ID),
		ContractID:          &contract.ID,
		ServiceName:         "PaymentService-Alipay",
		ProtoServiceName:    "demo.payment.PaymentService",
		ImplKey:             "Alipay",
		IsCustomServiceName: true,
	}).Error
	_ = db.Create(&models.ModuleService{
		ProductID:           prod.ID,
		ModuleElementID:     models.UintPtr(modWechat.ID),
		ContractID:          &contract.ID,
		ServiceName:         "PaymentService-WeChat",
		ProtoServiceName:    "demo.payment.PaymentService",
		ImplKey:             "WeChat",
		IsCustomServiceName: true,
	}).Error

	// 2. 多包同名短名冲突契约：v1.DupContract 与 v2.DupContract
	cDup1 := models.ServiceContract{ProductID: prod.ID, ServiceName: "v1.DupContract", DefinerElementID: libMod.ID, ProvideMode: models.ContractProvideModeMultiImpl}
	cDup2 := models.ServiceContract{ProductID: prod.ID, ServiceName: "v2.DupContract", DefinerElementID: libMod.ID, ProvideMode: models.ContractProvideModeMultiImpl}
	_ = db.Create(&cDup1).Error
	_ = db.Create(&cDup2).Error

	// 3. 独占单条 ProtoServiceName vs 独占双条相同 ProtoServiceName
	_ = db.Create(&models.ModuleService{
		ProductID:        prod.ID,
		ModuleElementID:  models.UintPtr(modSingleExcl.ID),
		ServiceName:      "OrderService-OrderService",
		ProtoServiceName: "demo.order.OrderService",
	}).Error
	_ = db.Create(&models.ModuleService{
		ProductID:        prod.ID,
		ModuleElementID:  models.UintPtr(modAcc1.ID),
		ServiceName:      "AccountService-A",
		ProtoServiceName: "demo.account.AccountService",
	}).Error
	_ = db.Create(&models.ModuleService{
		ProductID:        prod.ID,
		ModuleElementID:  models.UintPtr(modAcc2.ID),
		ServiceName:      "AccountService-B",
		ProtoServiceName: "demo.account.AccountService",
	}).Error

	resolver, err := LoadContractResolverForProduct(ctx, db, prod.ID)
	if err != nil {
		t.Fatalf("LoadContractResolverForProduct failed: %v", err)
	}

	mAlipay, cAlipay := resolver.ResolveDestinationFull("PaymentService-Alipay", models.RpcDirEgress, 0, "", nil, nil, nil)
	if mAlipay == nil || *mAlipay != uint64(modAlipay.ID) || cAlipay == nil || *cAlipay != contract.ID {
		t.Fatalf("PaymentService-Alipay expected mod=%d contract=%d, got mod=%v contract=%v", modAlipay.ID, contract.ID, mAlipay, cAlipay)
	}
	mWechat, cWechat := resolver.ResolveDestinationFull("PaymentService-WeChat", models.RpcDirEgress, 0, "", nil, nil, nil)
	if mWechat == nil || *mWechat != uint64(modWechat.ID) || cWechat == nil || *cWechat != contract.ID {
		t.Fatalf("PaymentService-WeChat expected mod=%d contract=%d, got mod=%v contract=%v", modWechat.ID, contract.ID, mWechat, cWechat)
	}

	mContract, cContract := resolver.ResolveDestinationFull("demo.payment.PaymentService", models.RpcDirEgress, 0, "", nil, nil, nil)
	if mContract != nil || cContract == nil || *cContract != contract.ID {
		t.Fatalf("demo.payment.PaymentService expected (nil, contract=%d), got mod=%v contract=%v", contract.ID, mContract, cContract)
	}

	mUnion, cUnion := resolver.ResolveDestinationFull("PaymentService-UnionPay", models.RpcDirEgress, 0, "", nil, nil, nil)
	if mUnion != nil || cUnion == nil || *cUnion != contract.ID {
		t.Fatalf("PaymentService-UnionPay expected IMPL_UNRESOLVED (nil, contract=%d), got mod=%v contract=%v", contract.ID, mUnion, cUnion)
	}

	mDup, cDup := resolver.ResolveDestinationFull("DupContract-X", models.RpcDirEgress, 0, "", nil, nil, nil)
	if mDup != nil || cDup != nil {
		t.Fatalf("ambiguous short contract DupContract-X expected (nil, nil), got mod=%v contract=%v", mDup, cDup)
	}

	mSingle, cSingle := resolver.ResolveDestinationFull("demo.order.OrderService", models.RpcDirEgress, 0, "", nil, nil, nil)
	if mSingle == nil || *mSingle != uint64(modSingleExcl.ID) || cSingle != nil {
		t.Fatalf("unique exclusive ProtoServiceName expected mod=%d, got mod=%v contract=%v", modSingleExcl.ID, mSingle, cSingle)
	}
	mDualExcl, cDualExcl := resolver.ResolveDestinationFull("demo.account.AccountService", models.RpcDirEgress, 0, "", nil, nil, nil)
	if mDualExcl != nil || cDualExcl != nil {
		t.Fatalf("duplicate exclusive ProtoServiceName must not pick blindly, got mod=%v contract=%v", mDualExcl, cDualExcl)
	}
}

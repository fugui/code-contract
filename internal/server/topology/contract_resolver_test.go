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

	// 1. 架构拓扑搭建
	sub, _ := CreateSubsystem(db, SubsystemInput{Code: "SUB_RES", Name: "解析器测试子系统"})
	grp, _ := CreateFunctionalGroup(db, FunctionalGroupInput{SubsystemID: sub.ID, Code: "GRP_RES", Name: "解析器功能组"})

	// 定义库 A
	libA, err := CreateModule(db, ModuleInput{
		GroupID:    grp.ID,
		Code:       "MOD_LIB_A",
		Name:       "接口定义库A",
		ModuleKind: models.ModuleKindContractLib,
	})
	if err != nil {
		t.Fatalf("创建接口库失败: %v", err)
	}

	// 架构进程 B 与 C
	apg := models.ArchProcessGroup{Code: "APG_RES", Name: "进程组"}
	db.Create(&apg)
	apB := models.ArchProcess{GroupID: apg.ID, Code: "PROC_B", Name: "进程B", DefaultListenPort: 8081}
	apC := models.ArchProcess{GroupID: apg.ID, Code: "PROC_C", Name: "进程C", DefaultListenPort: 8082}
	db.Create(&apB)
	db.Create(&apC)

	// 业务模块 B 与 C
	modB, err := CreateModule(db, ModuleInput{
		GroupID:       grp.ID,
		Code:          "MOD_BIZ_B",
		Name:          "业务实现模块B",
		ModuleKind:    models.ModuleKindBusiness,
		ArchProcessID: &apB.ID,
	})
	if err != nil {
		t.Fatalf("创建模块B失败: %v", err)
	}
	modC, err := CreateModule(db, ModuleInput{
		GroupID:       grp.ID,
		Code:          "MOD_BIZ_C",
		Name:          "业务实现模块C",
		ModuleKind:    models.ModuleKindBusiness,
		ArchProcessID: &apC.ID,
	})
	if err != nil {
		t.Fatalf("创建模块C失败: %v", err)
	}

	// 2. 注册多实现契约
	contract, err := CreateServiceContract(db, ServiceContractInput{
		ServiceName:     "cros.trade.PayService",
		DefinerModuleID: libA.ID,
	})
	if err != nil {
		t.Fatalf("注册契约失败: %v", err)
	}

	// 模块 B 登记实现 alipay
	_, err = CreateModuleService(db, ModuleServiceInput{
		ModuleID:    modB.ID,
		ServiceName: "cros.trade.PayService",
		ContractID:  &contract.ID,
		ImplKey:     "alipay",
	})
	if err != nil {
		t.Fatalf("注册实现 alipay 失败: %v", err)
	}

	// 模块 C 登记实现 wechat
	_, err = CreateModuleService(db, ModuleServiceInput{
		ModuleID:    modC.ID,
		ServiceName: "cros.trade.PayService",
		ContractID:  &contract.ID,
		ImplKey:     "wechat",
	})
	if err != nil {
		t.Fatalf("注册实现 wechat 失败: %v", err)
	}

	// 模块 B 登记独占服务 RefundService
	_, err = CreateModuleService(db, ModuleServiceInput{
		ModuleID:    modB.ID,
		ServiceName: "cros.trade.RefundService",
	})
	if err != nil {
		t.Fatalf("注册独占服务失败: %v", err)
	}

	// 3. 加载解析器
	resolver, err := LoadContractResolver(ctx, db)
	if err != nil {
		t.Fatalf("LoadContractResolver 失败: %v", err)
	}

	// --- Tier 1 验证：独占服务直穿模块 B，ContractID 为 nil ---
	mID, cID := resolver.ResolveDestinationFull("cros.trade.RefundService", models.RpcDirEgress, 0, "127.0.0.1:8081", nil, nil, nil)
	if mID == nil || *mID != modB.ID || cID != nil {
		t.Fatalf("Tier 1 独占服务定位失败, got mod=%v, contract=%v", mID, cID)
	}

	// --- Tier 2a 验证：多实现契约 INGRESS 调用，通过 targetArchProcID 直穿模块 B ---
	mID, cID = resolver.ResolveDestinationFull("cros.trade.PayService", models.RpcDirIngress, apB.ID, "127.0.0.1:8081", nil, nil, nil)
	if mID == nil || *mID != modB.ID {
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
			ModuleIDs:     []uint64{modC.ID},
		},
	}
	mID, cID = resolver.ResolveDestinationFull("cros.trade.PayService", models.RpcDirEgress, 0, "127.0.0.1:8082", snapshots, nil, nil)
	if mID == nil || *mID != modC.ID {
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
	if mID == nil || *mID != modB.ID {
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

	sub, _ := CreateSubsystem(db, SubsystemInput{Code: "SUB_DS", Name: "下游展开子系统"})
	grp, _ := CreateFunctionalGroup(db, FunctionalGroupInput{SubsystemID: sub.ID, Code: "GRP_DS", Name: "下游展开功能组"})

	// 定义库 A
	libA, _ := CreateModule(db, ModuleInput{
		GroupID:    grp.ID,
		Code:       "MOD_LIB_A2",
		Name:       "接口库A2",
		ModuleKind: models.ModuleKindContractLib,
	})

	// 架构进程 X, B, C
	apg := models.ArchProcessGroup{Code: "APG_DS", Name: "进程组"}
	db.Create(&apg)
	apX := models.ArchProcess{GroupID: apg.ID, Code: "PROC_X", Name: "分发网关进程X", DefaultListenPort: 8080}
	apB := models.ArchProcess{GroupID: apg.ID, Code: "PROC_B", Name: "实现进程B", DefaultListenPort: 8081}
	apC := models.ArchProcess{GroupID: apg.ID, Code: "PROC_C", Name: "实现进程C", DefaultListenPort: 8082}
	db.Create(&apX)
	db.Create(&apB)
	db.Create(&apC)

	// 模块 X, B, C
	modX, _ := CreateModule(db, ModuleInput{
		GroupID:       grp.ID,
		Code:          "MOD_GW_X",
		Name:          "分发网关模块X",
		ModuleKind:    models.ModuleKindBusiness,
		ArchProcessID: &apX.ID,
	})
	modB, _ := CreateModule(db, ModuleInput{
		GroupID:       grp.ID,
		Code:          "MOD_IMPL_B",
		Name:          "实现模块B",
		ModuleKind:    models.ModuleKindBusiness,
		ArchProcessID: &apB.ID,
	})
	modC, _ := CreateModule(db, ModuleInput{
		GroupID:       grp.ID,
		Code:          "MOD_IMPL_C",
		Name:          "实现模块C",
		ModuleKind:    models.ModuleKindBusiness,
		ArchProcessID: &apC.ID,
	})

	// 物理 Agent
	agt := models.Agent{Name: "agt-local", Endpoint: "127.0.0.1:8090", Scope: models.ScopeShared, Status: models.AgentStatusOnline}
	db.Create(&agt)

	// 物理进程 X, B, C
	pX, _ := CreateProcess(db, ProcessInput{AgentID: agt.ID, ArchProcessID: apX.ID, ListenPort: 8080})
	_, _ = CreateProcess(db, ProcessInput{AgentID: agt.ID, ArchProcessID: apB.ID, ListenPort: 8081})
	_, _ = CreateProcess(db, ProcessInput{AgentID: agt.ID, ArchProcessID: apC.ID, ListenPort: 8082})

	// 契约与实现
	contract, _ := CreateServiceContract(db, ServiceContractInput{
		ServiceName:     "cros.dispatch.OrderService",
		DefinerModuleID: libA.ID,
	})
	_, _ = CreateModuleService(db, ModuleServiceInput{
		ModuleID:    modB.ID,
		ServiceName: "cros.dispatch.OrderService",
		ContractID:  &contract.ID,
		ImplKey:     "impl_b",
	})
	_, _ = CreateModuleService(db, ModuleServiceInput{
		ModuleID:    modC.ID,
		ServiceName: "cros.dispatch.OrderService",
		ContractID:  &contract.ID,
		ImplKey:     "impl_c",
	})

	// 网关 X 声明 DISPATCH 契约依赖
	_, err := CreateModuleDependency(db, ModuleDependencyInput{
		ConsumerModuleID: modX.ID,
		ContractID:       &contract.ID,
	})
	if err != nil {
		t.Fatalf("声明 DISPATCH 契约依赖失败: %v", err)
	}

	// 编译网关进程 X 的下游端点
	downstreams, err := CompileProcessDownstreams(db, pX.ID, nil, nil)
	if err != nil {
		t.Fatalf("CompileProcessDownstreams 失败: %v", err)
	}

	// 验证：下游端点中必须同时包含进程 B (8081) 和进程 C (8082)，且携带对应的 DstTag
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

	sub, _ := CreateSubsystem(db, SubsystemInput{Code: "SUB_ATTR", Name: "归集测试子系统"})
	grp, _ := CreateFunctionalGroup(db, FunctionalGroupInput{SubsystemID: sub.ID, Code: "GRP_ATTR", Name: "归集功能组"})

	libA, _ := CreateModule(db, ModuleInput{
		GroupID:    grp.ID,
		Code:       "MOD_LIB_ATTR",
		Name:       "接口库ATTR",
		ModuleKind: models.ModuleKindContractLib,
	})

	apg := models.ArchProcessGroup{Code: "APG_ATTR", Name: "归集进程组"}
	db.Create(&apg)
	apB := models.ArchProcess{GroupID: apg.ID, Code: "PROC_ATTR_B", Name: "进程B", DefaultListenPort: 8081}
	apC := models.ArchProcess{GroupID: apg.ID, Code: "PROC_ATTR_C", Name: "进程C", DefaultListenPort: 8082}
	db.Create(&apB)
	db.Create(&apC)

	modB, _ := CreateModule(db, ModuleInput{
		GroupID:       grp.ID,
		Code:          "MOD_B",
		Name:          "模块B",
		ModuleKind:    models.ModuleKindBusiness,
		ArchProcessID: &apB.ID,
	})
	modC, _ := CreateModule(db, ModuleInput{
		GroupID:       grp.ID,
		Code:          "MOD_C",
		Name:          "模块C",
		ModuleKind:    models.ModuleKindBusiness,
		ArchProcessID: &apC.ID,
	})

	agt := models.Agent{Name: "agt-attr", Endpoint: "127.0.0.1:8090", Scope: models.ScopeShared, Status: models.AgentStatusOnline}
	db.Create(&agt)
	pB, _ := CreateProcess(db, ProcessInput{AgentID: agt.ID, ArchProcessID: apB.ID, ListenPort: 8081})
	pC, _ := CreateProcess(db, ProcessInput{AgentID: agt.ID, ArchProcessID: apC.ID, ListenPort: 8082})

	contract, _ := CreateServiceContract(db, ServiceContractInput{
		ServiceName:     "cros.attr.PaymentService",
		DefinerModuleID: libA.ID,
	})
	_, _ = CreateModuleService(db, ModuleServiceInput{
		ModuleID:    modB.ID,
		ServiceName: "cros.attr.PaymentService",
		ContractID:  &contract.ID,
		ImplKey:     "alipay",
	})
	_, _ = CreateModuleService(db, ModuleServiceInput{
		ModuleID:    modC.ID,
		ServiceName: "cros.attr.PaymentService",
		ContractID:  &contract.ID,
		ImplKey:     "wechat",
	})

	// 录制会话，包含 EndpointSnapshots
	epSnapshots := []models.EndpointSnapshotItem{
		{
			IP:            "127.0.0.1",
			Port:          8082,
			ArchProcessID: apC.ID,
			ProcessID:     pC.ID,
			ModuleIDs:     []uint64{modC.ID},
		},
	}
	epBytes, _ := json.Marshal(epSnapshots)
	session := models.RecordingSession{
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

	// 3条记录：
	// rec1: INGRESS 到 pB (应该归集到 modB, contract)
	// rec2: EGRESS 到 127.0.0.1:8082 (匹配快照，应该归集到 modC, contract)
	// rec3: EGRESS 到 10.10.10.10:9999 (未解析实现，归集到 nil, contract)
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

	// 执行离线批量结算
	err := OfflineBatchAttribution(ctx, db, session.ID)
	if err != nil {
		t.Fatalf("OfflineBatchAttribution 失败: %v", err)
	}

	var res1, res2, res3 models.RpcRecord
	db.First(&res1, rec1.ID)
	db.First(&res2, rec2.ID)
	db.First(&res3, rec3.ID)

	if res1.DstModuleID == nil || *res1.DstModuleID != modB.ID || res1.DstContractID == nil || *res1.DstContractID != contract.ID {
		t.Fatalf("rec1 归集不符合预期: mod=%v, contract=%v", res1.DstModuleID, res1.DstContractID)
	}
	if res2.DstModuleID == nil || *res2.DstModuleID != modC.ID || res2.DstContractID == nil || *res2.DstContractID != contract.ID {
		t.Fatalf("rec2 归集不符合预期: mod=%v, contract=%v", res2.DstModuleID, res2.DstContractID)
	}
	if res3.DstModuleID != nil || res3.DstContractID == nil || *res3.DstContractID != contract.ID {
		t.Fatalf("rec3 归集不符合预期 (应为 nil, contractID): mod=%v, contract=%v", res3.DstModuleID, res3.DstContractID)
	}
}

func TestCustomServiceName_Tier1bAttributionAndConsistencyAndGraph(t *testing.T) {
	db := setupIsolatedTopologyDB(t)
	ctx := context.Background()

	sub, _ := CreateSubsystem(db, SubsystemInput{Code: "SUB_ALIAS", Name: "自定义名子系统"})
	grp, _ := CreateFunctionalGroup(db, FunctionalGroupInput{SubsystemID: sub.ID, Code: "GRP_ALIAS", Name: "自定义名功能组"})

	libA, _ := CreateModule(db, ModuleInput{
		GroupID:    grp.ID,
		Code:       "LIB_SYNC_E2E",
		Name:       "SyncService LIB",
		ModuleKind: models.ModuleKindContractLib,
	})

	apg := models.ArchProcessGroup{Code: "APG_ALIAS", Name: "Alias进程组"}
	db.Create(&apg)
	apCaller := models.ArchProcess{GroupID: apg.ID, Code: "PROC_CALLER", Name: "调度进程", DefaultListenPort: 19100}
	apShared := models.ArchProcess{GroupID: apg.ID, Code: "PROC_WORKERS", Name: "共署实现进程", DefaultListenPort: 19101}
	db.Create(&apCaller)
	db.Create(&apShared)

	modCaller, _ := CreateModule(db, ModuleInput{GroupID: grp.ID, Code: "MOD_CALLER", Name: "调度模块", ArchProcessID: &apCaller.ID})
	modDH, _ := CreateModule(db, ModuleInput{GroupID: grp.ID, Code: "MOD_DH_E2E", Name: "DH实现", ArchProcessID: &apShared.ID})
	modKH, _ := CreateModule(db, ModuleInput{GroupID: grp.ID, Code: "MOD_KH_E2E", Name: "KH实现", ArchProcessID: &apShared.ID})

	agt := models.Agent{Name: "agt-alias", Endpoint: "127.0.0.1:19190", Scope: models.ScopeShared, Status: models.AgentStatusOnline}
	db.Create(&agt)
	pCaller, _ := CreateProcess(db, ProcessInput{AgentID: agt.ID, ArchProcessID: apCaller.ID, ListenPort: 19100})
	pShared, _ := CreateProcess(db, ProcessInput{AgentID: agt.ID, ArchProcessID: apShared.ID, ListenPort: 19101})

	contract, _ := CreateServiceContract(db, ServiceContractInput{
		ServiceName:     "SyncService",
		DefinerModuleID: libA.ID,
	})
	if _, err := CreateModuleService(db, ModuleServiceInput{
		ModuleID:    modDH.ID,
		ContractID:  &contract.ID,
		ImplKey:     "DH",
		ServiceName: "DH_SyncService",
	}); err != nil {
		t.Fatalf("创建 DH_SyncService 失败: %v", err)
	}
	if _, err := CreateModuleService(db, ModuleServiceInput{
		ModuleID:    modKH.ID,
		ContractID:  &contract.ID,
		ImplKey:     "KH",
		ServiceName: "KH_SyncService",
	}); err != nil {
		t.Fatalf("创建 KH_SyncService 失败: %v", err)
	}

	if _, err := CreateModuleDependency(db, ModuleDependencyInput{
		ConsumerModuleID: modCaller.ID,
		ContractID:       &contract.ID,
	}); err != nil {
		t.Fatalf("声明 DISPATCH 依赖失败: %v", err)
	}

	// 1. OfflineBatchAttribution Tier 1b：仅凭 DH_SyncService  wire name（无需端点快照）精确归因至 modDH 与 contract
	targetBytes, _ := json.Marshal([]uint64{pCaller.ID, pShared.ID})
	session := models.RecordingSession{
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
	if updatedRec.SrcModuleID == nil || *updatedRec.SrcModuleID != modCaller.ID {
		t.Fatalf("期望 SrcModuleID=%d, got %v", modCaller.ID, updatedRec.SrcModuleID)
	}
	if updatedRec.DstModuleID == nil || *updatedRec.DstModuleID != modDH.ID || updatedRec.DstContractID == nil || *updatedRec.DstContractID != contract.ID {
		t.Fatalf("Tier 1b 归因失败: dstMod=%v, dstContract=%v", updatedRec.DstModuleID, updatedRec.DstContractID)
	}

	// 2. VerifySessionTopology：DISPATCH 按 impl.ServiceName 展开，DH_SyncService 为 VERIFIED，KH_SyncService 为 UNCOVERED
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

	// 3. BuildTopologyGraph：LOGICAL 同时输出 AGG (X->LIB) 和 EXPAND (X->DH/KH)，PHYSICAL 仅输出 X->DH/KH
	gLog, err := BuildTopologyGraph(db, TopologyViewLogical)
	if err != nil {
		t.Fatalf("BuildTopologyGraph(LOGICAL) 失败: %v", err)
	}
	var foundAgg, foundExpDH, foundExpKH bool
	for _, edge := range gLog.Edges {
		if edge.SourceNodeID == "mod_"+stringUint(modCaller.ID) && edge.ContractID != nil && *edge.ContractID == contract.ID {
			if edge.TargetNodeID == "mod_"+stringUint(libA.ID) && edge.ImplKey == "" {
				foundAgg = true
			}
			if edge.TargetNodeID == "mod_"+stringUint(modDH.ID) && edge.ImplKey == "DH" {
				foundExpDH = true
			}
			if edge.TargetNodeID == "mod_"+stringUint(modKH.ID) && edge.ImplKey == "KH" {
				foundExpKH = true
			}
		}
	}
	if !foundAgg || !foundExpDH || !foundExpKH {
		t.Fatalf("逻辑拓扑图缺少聚合或展开边: agg=%v dh=%v kh=%v", foundAgg, foundExpDH, foundExpKH)
	}

	gPhys, err := BuildTopologyGraph(db, TopologyViewPhysical)
	if err != nil {
		t.Fatalf("BuildTopologyGraph(PHYSICAL) 失败: %v", err)
	}
	var foundPhysDH, foundPhysKH bool
	for _, edge := range gPhys.Edges {
		if edge.SourceNodeID == "mod_"+stringUint(modCaller.ID) && edge.ContractID != nil && *edge.ContractID == contract.ID {
			if edge.TargetNodeID == "mod_"+stringUint(modDH.ID) && edge.ImplKey == "DH" {
				foundPhysDH = true
			}
			if edge.TargetNodeID == "mod_"+stringUint(modKH.ID) && edge.ImplKey == "KH" {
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

	sub, _ := CreateSubsystem(db, SubsystemInput{Code: "SUB_RES_SHORT", Name: "短名解析测试子系统"})
	grp, _ := CreateFunctionalGroup(db, FunctionalGroupInput{SubsystemID: sub.ID, Code: "GRP_RES_SHORT", Name: "短名解析功能组"})
	libMod, err := CreateModule(db, ModuleInput{GroupID: grp.ID, Code: "MOD_LIB_SHORT", Name: "短名契约库", ModuleKind: models.ModuleKindContractLib})
	if err != nil {
		t.Fatalf("CreateModule libMod: %v", err)
	}
	modAlipay, _ := CreateModule(db, ModuleInput{GroupID: grp.ID, Code: "MOD_ALIPAY", Name: "支付宝模块"})
	modWechat, _ := CreateModule(db, ModuleInput{GroupID: grp.ID, Code: "MOD_WECHAT", Name: "微信模块"})
	modAcc1, _ := CreateModule(db, ModuleInput{GroupID: grp.ID, Code: "MOD_ACC1", Name: "账户1模块"})
	modAcc2, _ := CreateModule(db, ModuleInput{GroupID: grp.ID, Code: "MOD_ACC2", Name: "账户2模块"})
	modSingleExcl, _ := CreateModule(db, ModuleInput{GroupID: grp.ID, Code: "MOD_SINGLE_EXCL", Name: "单独占模块"})

	// 1. 多实现契约 demo.payment.PaymentService，旗下 2 个短名自定义实例共享同一个 ProtoServiceName
	contract := models.ServiceContract{
		ServiceName:     "demo.payment.PaymentService",
		DefinerModuleID: libMod.ID,
		ProvideMode:     models.ContractProvideModeMultiImpl,
	}
	if err := db.Create(&contract).Error; err != nil {
		t.Fatalf("create contract: %v", err)
	}
	_ = db.Create(&models.ModuleService{
		ModuleID:            models.Uint64Ptr(modAlipay.ID),
		ContractID:          &contract.ID,
		ServiceName:         "PaymentService-Alipay",
		ProtoServiceName:    "demo.payment.PaymentService",
		ImplKey:             "Alipay",
		IsCustomServiceName: true,
	}).Error
	_ = db.Create(&models.ModuleService{
		ModuleID:            models.Uint64Ptr(modWechat.ID),
		ContractID:          &contract.ID,
		ServiceName:         "PaymentService-WeChat",
		ProtoServiceName:    "demo.payment.PaymentService",
		ImplKey:             "WeChat",
		IsCustomServiceName: true,
	}).Error

	// 2. 多包同名短名冲突契约：v1.DupContract 与 v2.DupContract
	cDup1 := models.ServiceContract{ServiceName: "v1.DupContract", DefinerModuleID: libMod.ID, ProvideMode: models.ContractProvideModeMultiImpl}
	cDup2 := models.ServiceContract{ServiceName: "v2.DupContract", DefinerModuleID: libMod.ID, ProvideMode: models.ContractProvideModeMultiImpl}
	_ = db.Create(&cDup1).Error
	_ = db.Create(&cDup2).Error

	// 3. 独占单条 ProtoServiceName（允许回退）vs 独占双条相同 ProtoServiceName（禁止覆盖盲选）
	_ = db.Create(&models.ModuleService{
		ModuleID:         models.Uint64Ptr(modSingleExcl.ID),
		ServiceName:      "OrderService-OrderService",
		ProtoServiceName: "demo.order.OrderService",
	}).Error
	_ = db.Create(&models.ModuleService{
		ModuleID:         models.Uint64Ptr(modAcc1.ID),
		ServiceName:      "AccountService-A",
		ProtoServiceName: "demo.account.AccountService",
	}).Error
	_ = db.Create(&models.ModuleService{
		ModuleID:         models.Uint64Ptr(modAcc2.ID),
		ServiceName:      "AccountService-B",
		ProtoServiceName: "demo.account.AccountService",
	}).Error

	resolver, err := LoadContractResolver(ctx, db)
	if err != nil {
		t.Fatalf("LoadContractResolver failed: %v", err)
	}

	// (a) 已登记实例精准路由到各自模块与契约
	mAlipay, cAlipay := resolver.ResolveDestinationFull("PaymentService-Alipay", models.RpcDirEgress, 0, "", nil, nil, nil)
	if mAlipay == nil || *mAlipay != modAlipay.ID || cAlipay == nil || *cAlipay != contract.ID {
		t.Fatalf("PaymentService-Alipay expected mod=%d contract=%d, got mod=%v contract=%v", modAlipay.ID, contract.ID, mAlipay, cAlipay)
	}
	mWechat, cWechat := resolver.ResolveDestinationFull("PaymentService-WeChat", models.RpcDirEgress, 0, "", nil, nil, nil)
	if mWechat == nil || *mWechat != modWechat.ID || cWechat == nil || *cWechat != contract.ID {
		t.Fatalf("PaymentService-WeChat expected mod=%d contract=%d, got mod=%v contract=%v", modWechat.ID, contract.ID, mWechat, cWechat)
	}

	// (b) 契约全名调用严禁被 aliasedImplMap 盲配到某个固定实现，应返回 (nil, &contract.ID)
	mContract, cContract := resolver.ResolveDestinationFull("demo.payment.PaymentService", models.RpcDirEgress, 0, "", nil, nil, nil)
	if mContract != nil || cContract == nil || *cContract != contract.ID {
		t.Fatalf("demo.payment.PaymentService expected (nil, contract=%d), got mod=%v contract=%v", contract.ID, mContract, cContract)
	}

	// (c) 新上线未登记短名实例 PaymentService-UnionPay 应通过短名契约回退索引落入 (nil, &contract.ID) 即 IMPL_UNRESOLVED
	mUnion, cUnion := resolver.ResolveDestinationFull("PaymentService-UnionPay", models.RpcDirEgress, 0, "", nil, nil, nil)
	if mUnion != nil || cUnion == nil || *cUnion != contract.ID {
		t.Fatalf("PaymentService-UnionPay expected IMPL_UNRESOLVED (nil, contract=%d), got mod=%v contract=%v", contract.ID, mUnion, cUnion)
	}

	// (d) 多包同名短名契约冲突（v1/v2.DupContract）不盲选
	mDup, cDup := resolver.ResolveDestinationFull("DupContract-X", models.RpcDirEgress, 0, "", nil, nil, nil)
	if mDup != nil || cDup != nil {
		t.Fatalf("ambiguous short contract DupContract-X expected (nil, nil), got mod=%v contract=%v", mDup, cDup)
	}

	// (e) 唯一独占 ProtoServiceName 回退命中，双独占不覆盖盲选
	mSingle, cSingle := resolver.ResolveDestinationFull("demo.order.OrderService", models.RpcDirEgress, 0, "", nil, nil, nil)
	if mSingle == nil || *mSingle != modSingleExcl.ID || cSingle != nil {
		t.Fatalf("unique exclusive ProtoServiceName expected mod=%d, got mod=%v contract=%v", modSingleExcl.ID, mSingle, cSingle)
	}
	mDualExcl, cDualExcl := resolver.ResolveDestinationFull("demo.account.AccountService", models.RpcDirEgress, 0, "", nil, nil, nil)
	if mDualExcl != nil || cDualExcl != nil {
		t.Fatalf("duplicate exclusive ProtoServiceName must not pick blindly, got mod=%v contract=%v", mDualExcl, cDualExcl)
	}
}

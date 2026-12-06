package topology

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"code-common/backend/testdb"
	"code-contract/config"
	"code-contract/internal/server/decoder"
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"code-contract/pkg/crosrpc"
	"gorm.io/datatypes"
)

func TestModuleProcessBinding_NM_RBAC_Isolation_And_A09(t *testing.T) {
	db := testdb.SetupIsolatedDB(t, config.ServiceName)
	if err := models.SetupWithDB(db); err != nil {
		t.Fatalf("SetupWithDB failed: %v", err)
	}

	mkUser := func(name string) *models.User {
		u := &models.User{Username: name, Name: name, Email: name + "@example.com", Password: "x", Roles: datatypes.JSON(`["developer"]`)}
		mustCreate(t, db, u)
		return u
	}
	adminUser := mkUser("m55_bind_admin")
	subOwner := mkUser("m55_bind_sub_owner")
	otherUser := mkUser("m55_bind_other")

	prod := models.PlatformArchElement{Identifier: "M55_BIND_PROD", NameCn: "M55绑定产品", NameEn: "M55_BIND_PROD", Type: models.ArchElemTypeProduct}
	mustCreate(t, db, &prod)
	otherProd := models.PlatformArchElement{Identifier: "M55_OTHER_PROD", NameCn: "其他产品", NameEn: "M55_OTHER_PROD", Type: models.ArchElemTypeProduct}
	mustCreate(t, db, &otherProd)

	sub := models.PlatformArchElement{Identifier: "M55_SUB_COMMON", NameCn: "公共基础子系统", NameEn: "M55_SUB_COMMON", Type: models.ArchElemTypeSubsystem, ParentID: models.UintPtr(prod.ID), OwnerID: &subOwner.ID}
	mustCreate(t, db, &sub)
	modCommon := models.PlatformArchElement{Identifier: "MOD_COMMON_LOG", NameCn: "公共日志组件", NameEn: "MOD_COMMON_LOG", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(sub.ID)}
	mustCreate(t, db, &modCommon)
	modLib := models.PlatformArchElement{Identifier: "LIB_SHARED_PROTO", NameCn: "公共接口库", NameEn: "LIB_SHARED_PROTO", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(sub.ID)}
	mustCreate(t, db, &modLib)
	mustCreate(t, db, &models.ArchProfile{
		ProductID:        prod.ID,
		ArchElementID:    modLib.ID,
		ElementType:      models.ArchElemTypeModule,
		ModuleKind:       models.ModuleKindContractLib,
		Status:           models.ArchProfileStatusActive,
		CachedIdentifier: modLib.Identifier,
		CachedName:       modLib.NameCn,
	})
	modDetached := models.PlatformArchElement{Identifier: "MOD_DETACHED", NameCn: "已失效模块", NameEn: "MOD_DETACHED", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(sub.ID)}
	mustCreate(t, db, &modDetached)
	mustCreate(t, db, &models.ArchProfile{
		ProductID:        prod.ID,
		ArchElementID:    modDetached.ID,
		ElementType:      models.ArchElemTypeModule,
		ModuleKind:       models.ModuleKindBusiness,
		Status:           models.ArchProfileStatusDetached,
		DetachedReason:   models.DetachedReasonElementDeleted,
		CachedIdentifier: modDetached.Identifier,
		CachedName:       modDetached.NameCn,
	})

	ap1 := models.ArchProcess{ProductID: prod.ID, GroupID: nil, Code: "m55-ap-1", Name: "TradeSvr", Lifecycle: models.ArchProcLifecycleConfirmed}
	ap2 := models.ArchProcess{ProductID: prod.ID, GroupID: nil, Code: "m55-ap-2", Name: "PaySvr", Lifecycle: models.ArchProcLifecycleConfirmed}
	ap3 := models.ArchProcess{ProductID: prod.ID, GroupID: nil, Code: "m55-ap-3", Name: "RiskSvr", Lifecycle: models.ArchProcLifecycleConfirmed}
	apOtherProd := models.ArchProcess{ProductID: otherProd.ID, GroupID: nil, Code: "m55-ap-other", Name: "OtherProdSvr", Lifecycle: models.ArchProcLifecycleConfirmed}
	mustCreate(t, db, &ap1)
	mustCreate(t, db, &ap2)
	mustCreate(t, db, &ap3)
	mustCreate(t, db, &apOtherProd)

	opAdmin := Operator{UserID: adminUser.ID, IsAdmin: true}
	opSubOwner := Operator{UserID: subOwner.ID, IsAdmin: false}
	opOther := Operator{UserID: otherUser.ID, IsAdmin: false}

	// 1. 祖先链路负责人权限 (subOwner -> modCommon) 创建第 1 条绑定，非负责人 otherUser 被拒绝
	if _, err := CreateModuleProcessBinding(db, CreateBindingInput{
		ProductID: prod.ID, ModuleElementID: modCommon.ID, ArchProcessID: ap1.ID, Operator: opOther,
	}); !errors.Is(err, ErrBindingForbidden) {
		t.Fatalf("非负责人绑定期望 ErrBindingForbidden，实际: %v", err)
	}
	res1, err := CreateModuleProcessBinding(db, CreateBindingInput{
		ProductID: prod.ID, ModuleElementID: modCommon.ID, ArchProcessID: ap1.ID, Operator: opSubOwner,
	})
	if err != nil || !res1.Created || res1.Binding.BindingSource != models.BindingSourceManual {
		t.Fatalf("祖先负责人首条绑定失败: res=%+v err=%v", res1, err)
	}

	// 2. 幂等重复创建 -> Created=false
	resDup, err := CreateModuleProcessBinding(db, CreateBindingInput{
		ProductID: prod.ID, ModuleElementID: modCommon.ID, ArchProcessID: ap1.ID, Operator: opSubOwner,
	})
	if err != nil || resDup.Created || resDup.Binding.ID != res1.Binding.ID {
		t.Fatalf("重复绑定期望幂等 Created=false，实际: res=%+v err=%v", resDup, err)
	}

	// 3. 批量补充绑定至第 2、3 个进程（含 1 个重复条目），验证 1 公共模块绑 3 进程
	batchRes, err := BatchCreateModuleProcessBindings(db, prod.ID, opSubOwner, []CreateBindingInput{
		{ModuleElementID: modCommon.ID, ArchProcessID: ap1.ID}, // 已存在
		{ModuleElementID: modCommon.ID, ArchProcessID: ap2.ID, BindingSource: models.BindingSourceArtifactMatch, Confidence: models.BindingConfidenceHigh, ArtifactHint: "libcommon_log.so"},
		{ModuleElementID: modCommon.ID, ArchProcessID: ap3.ID},
		{ModuleElementID: modCommon.ID, ArchProcessID: ap3.ID}, // 批内重复
	})
	if err != nil {
		t.Fatalf("批量绑定失败: %v", err)
	}
	if batchRes.CreatedCount != 2 || batchRes.SkippedCount != 2 || len(batchRes.Items) != 3 {
		t.Fatalf("批量统计期望 created=2, skipped=2, items=3，实际: %+v", batchRes)
	}

	listed, err := ListModuleProcessBindings(db, BindingQuery{ProductID: prod.ID, ModuleElementID: &modCommon.ID})
	if err != nil || len(listed) != 3 {
		t.Fatalf("期望 modCommon 共有 3 条进程绑定，实际: len=%d err=%v", len(listed), err)
	}

	// 4. 校验跨产品、CONTRACT_LIB、DETACHED 阻断
	if _, err := CreateModuleProcessBinding(db, CreateBindingInput{
		ProductID: prod.ID, ModuleElementID: modCommon.ID, ArchProcessID: apOtherProd.ID, Operator: opAdmin,
	}); !errors.Is(err, ErrBindingCrossProduct) {
		t.Fatalf("跨产品绑定期望 ErrBindingCrossProduct，实际: %v", err)
	}
	if _, err := CreateModuleProcessBinding(db, CreateBindingInput{
		ProductID: prod.ID, ModuleElementID: modLib.ID, ArchProcessID: ap1.ID, Operator: opAdmin,
	}); !errors.Is(err, ErrContractLibNoProcess) {
		t.Fatalf("CONTRACT_LIB 绑定期望 ErrContractLibNoProcess，实际: %v", err)
	}
	if _, err := CreateModuleProcessBinding(db, CreateBindingInput{
		ProductID: prod.ID, ModuleElementID: modDetached.ID, ArchProcessID: ap1.ID, Operator: opAdmin,
	}); !errors.Is(err, ErrElementDetached) {
		t.Fatalf("DETACHED 模块绑定期望 ErrElementDetached，实际: %v", err)
	}

	// 5. ADR-16 A-09 互斥：同契约共享名多实现模块不仅通过绑定表校验，也通过活跃 ServicePlacement 校验
	modImplA := models.PlatformArchElement{Identifier: "MOD_IMPL_A", NameCn: "实现A", NameEn: "MOD_IMPL_A", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(sub.ID)}
	modImplB := models.PlatformArchElement{Identifier: "MOD_IMPL_B", NameCn: "实现B", NameEn: "MOD_IMPL_B", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(sub.ID)}
	mustCreate(t, db, &modImplA)
	mustCreate(t, db, &modImplB)
	sc := models.ServiceContract{ProductID: prod.ID, ServiceName: "m55.v1.SharedContract", DefinerElementID: modLib.ID, ProvideMode: models.ContractProvideModeMultiImpl}
	mustCreate(t, db, &sc)
	svcA := models.ModuleService{ProductID: prod.ID, ModuleElementID: models.UintPtr(modImplA.ID), ContractID: &sc.ID, ImplKey: "a", ServiceName: "m55.v1.SharedContract", Source: models.ServiceSourceManual}
	svcB := models.ModuleService{ProductID: prod.ID, ModuleElementID: models.UintPtr(modImplB.ID), ContractID: &sc.ID, ImplKey: "b", ServiceName: "m55.v1.SharedContract", Source: models.ServiceSourceManual}
	mustCreate(t, db, &svcA)
	mustCreate(t, db, &svcB)
	// 让 implA 仅通过活跃 SHARED CONFIRMED ServicePlacement 落在 ap2（无 ModuleProcessBinding）
	ag := models.Agent{ProductID: prod.ID, Name: "m55-shared-a09", Endpoint: "10.60.0.1:8090", Scope: models.ScopeShared, Status: models.AgentStatusOnline}
	mustCreate(t, db, &ag)
	p2 := models.Process{AgentID: ag.ID, ArchProcessID: ap2.ID, EffectiveListenPort: 22002, ExtraDownstreams: datatypes.JSON("[]"), EnrollSource: models.EnrollSourceDiscovery}
	mustCreate(t, db, &p2)
	mustCreate(t, db, &models.ServicePlacement{ModuleServiceID: svcA.ID, ProcessID: p2.ID, Status: models.PlacementStatusActive})

	if _, err := CreateModuleProcessBinding(db, CreateBindingInput{
		ProductID: prod.ID, ModuleElementID: modImplB.ID, ArchProcessID: ap2.ID, Operator: opAdmin,
	}); !errors.Is(err, ErrContractImplProcessConflict) {
		t.Fatalf("同契约另一实现已在 ap2 上存在活跃放置时，绑定 modImplB 至 ap2 期望 ErrContractImplProcessConflict，实际: %v", err)
	}

	// 6. 删除绑定校验：非负责人 403，祖先负责人可删除
	if _, err := DeleteModuleProcessBinding(db, prod.ID, res1.Binding.ID, opOther); !errors.Is(err, ErrBindingForbidden) {
		t.Fatalf("非负责人删除绑定期望 ErrBindingForbidden，实际: %v", err)
	}
	deletedDTO, err := DeleteModuleProcessBinding(db, prod.ID, res1.Binding.ID, opSubOwner)
	if err != nil || deletedDTO.ID != res1.Binding.ID {
		t.Fatalf("负责人删除绑定失败: %v", err)
	}
}

func TestClaimServices_AutoBindProcess_And_MultiHostInbox(t *testing.T) {
	e := newInboxEnv(t)
	ctx := context.Background()
	admin := e.op(e.adminUser, true)
	trueVal := true
	falseVal := false

	ap3 := models.ArchProcess{ProductID: e.product.ID, GroupID: nil, Code: "ap-m55-3", Name: "M55 进程3", Lifecycle: models.ArchProcLifecycleConfirmed}
	mustCreate(t, e.db, &ap3)
	proc3 := models.Process{AgentID: e.sharedAgent.ID, ArchProcessID: ap3.ID, EffectiveListenPort: 19003, ExtraDownstreams: datatypes.JSON("[]"), EnrollSource: models.EnrollSourceDiscovery, ProbeDesiredState: models.ProbeDesiredStateDisarmed, ProbeStatus: models.ProbeStatusDisarmed}
	mustCreate(t, e.db, &proc3)

	svc := e.newUnclaimedSvc(t, "m55.v1.CommonLogger")
	e.place(t, svc.ID, e.proc1.ID, models.PlacementStatusActive)
	e.place(t, svc.ID, e.proc2.ID, models.PlacementStatusActive)

	// 1. auto_bind_process=false -> 422 CLAIM_PLACEMENT_MISMATCH + 列出差集 MissingArchProcessIDs
	_, err := ClaimServices(ctx, e.db, admin, []ClaimItem{{
		ServiceID:       svc.ID,
		ModuleID:        uint64(e.modA.ID),
		AutoBindProcess: &falseVal,
	}})
	var mismatch *ClaimPlacementMismatchError
	if !errors.As(err, &mismatch) || len(mismatch.MissingArchProcessIDs) != 2 {
		t.Fatalf("auto_bind_process=false 期望返回 422 且含 2 个 MissingArchProcessIDs，实际: err=%v mismatch=%+v", err, mismatch)
	}

	// 2. auto_bind_process=true -> 同事务自动写 CLAIM_AUTO 绑定 [ap1, ap2] 并认领成功
	res, err := ClaimServices(ctx, e.db, admin, []ClaimItem{{
		ServiceID:       svc.ID,
		ModuleID:        uint64(e.modA.ID),
		AutoBindProcess: &trueVal,
	}})
	if err != nil || res.ClaimedCount != 1 {
		t.Fatalf("auto_bind_process=true 认领失败: res=%+v err=%v", res, err)
	}
	var binds []models.ModuleProcessBinding
	if err := e.db.Where("module_element_id = ?", e.modA.ID).Order("arch_process_id ASC").Find(&binds).Error; err != nil {
		t.Fatalf("查询 modA 绑定失败: %v", err)
	}
	if len(binds) != 2 || binds[0].BindingSource != models.BindingSourceClaimAuto || binds[1].BindingSource != models.BindingSourceClaimAuto {
		t.Fatalf("期望同事务自动写 2 条 CLAIM_AUTO 绑定，实际: %+v", binds)
	}

	// 3. 已认领公共模块多宿主服务，若 P_act(S) ⊆ B(modA) -> 0 PLACEMENT_DRIFT
	svc2 := models.ModuleService{ProductID: e.product.ID, ModuleElementID: models.UintPtr(e.modA.ID), ServiceName: "m55.v1.CommonMetrics", Source: models.ServiceSourceManual, DiffIgnorePaths: datatypes.JSON("[]")}
	mustCreate(t, e.db, &svc2)
	e.place(t, svc2.ID, e.proc1.ID, models.PlacementStatusActive)
	e.place(t, svc2.ID, e.proc2.ID, models.PlacementStatusActive)

	inboxOK, err := BuildArchInbox(ctx, e.db, InboxQuery{ProductID: e.product.ID})
	if err != nil {
		t.Fatalf("BuildArchInbox 失败: %v", err)
	}
	if inboxOK.Summary.PlacementDriftCount != 0 {
		t.Fatalf("公共模块合法多宿主部署不应触发 PLACEMENT_DRIFT，实际 count=%d", inboxOK.Summary.PlacementDriftCount)
	}

	// 4. 若该已认领服务新出现在未绑定的 ap3 -> 触发 PLACEMENT_DRIFT 且返回 BoundArchProcessIDs / MissingArchProcessIDs
	e.place(t, svc2.ID, proc3.ID, models.PlacementStatusActive)
	inboxDrift, err := BuildArchInbox(ctx, e.db, InboxQuery{ProductID: e.product.ID, Kind: InboxKindPlacementDrift})
	if err != nil {
		t.Fatalf("BuildArchInbox(PLACEMENT_DRIFT) 失败: %v", err)
	}
	if inboxDrift.Summary.PlacementDriftCount != 1 || len(inboxDrift.ProcessGroups) != 1 || len(inboxDrift.ProcessGroups[0].Items) != 1 {
		t.Fatalf("期望 1 条 PLACEMENT_DRIFT 告警，实际: %+v", inboxDrift)
	}
	driftItem := inboxDrift.ProcessGroups[0].Items[0]
	if len(driftItem.BoundArchProcessIDs) != 2 || len(driftItem.MissingArchProcessIDs) != 1 || driftItem.MissingArchProcessIDs[0] != ap3.ID {
		t.Fatalf("PLACEMENT_DRIFT Bound/MissingArchProcessIDs 不符预期: %+v", driftItem)
	}
}

func TestTopologyGraph_M55_HybridProcessEdges_And_PhysicalClustering(t *testing.T) {
	db := setupIsolatedTopologyDB(t)
	prod := models.PlatformArchElement{Identifier: "M55_TOPO_PROD", NameCn: "M55拓扑产品", NameEn: "M55_TOPO_PROD", Type: models.ArchElemTypeProduct}
	mustCreate(t, db, &prod)

	sub1 := seedTestSubsystem(t, db, prod.ID, "SUB_ORDER", "订单子系统", nil, nil)
	sub2 := seedTestSubsystem(t, db, prod.ID, "SUB_PAY", "支付子系统", nil, nil)
	grp1 := seedTestGroup(t, db, sub1.ID, "GRP_1", "组1", nil)
	grp2 := seedTestGroup(t, db, sub2.ID, "GRP_2", "组2", nil)

	pgrp := models.ArchProcessGroup{ProductID: prod.ID, Code: "PG_EXPLICIT", Name: "显式进程组"}
	mustCreate(t, db, &pgrp)

	ap1 := models.ArchProcess{ProductID: prod.ID, GroupID: models.Uint64Ptr(pgrp.ID), Code: "ap-1", Name: "OrderProc1", Lifecycle: models.ArchProcLifecycleConfirmed}
	ap2 := models.ArchProcess{ProductID: prod.ID, GroupID: nil, Code: "ap-2", Name: "SharedProc2", Lifecycle: models.ArchProcLifecycleConfirmed}
	ap3 := models.ArchProcess{ProductID: prod.ID, GroupID: nil, Code: "ap-3", Name: "PayProc3", Lifecycle: models.ArchProcLifecycleConfirmed}
	ap4 := models.ArchProcess{ProductID: prod.ID, GroupID: nil, Code: "ap-4", Name: "RiskProc4", Lifecycle: models.ArchProcLifecycleConfirmed}
	apUnbound := models.ArchProcess{ProductID: prod.ID, GroupID: nil, Code: "ap-unbound", Name: "LiveUnbound", Lifecycle: models.ArchProcLifecycleConfirmed}
	mustCreate(t, db, &ap1)
	mustCreate(t, db, &ap2)
	mustCreate(t, db, &ap3)
	mustCreate(t, db, &ap4)
	mustCreate(t, db, &apUnbound)

	modC := seedTestModule(t, db, prod.ID, grp1.ID, "MOD_C", "消费模块C")
	modPHybrid := seedTestModule(t, db, prod.ID, grp2.ID, "MOD_P_HYBRID", "混合公共模块")
	modPIntra := seedTestModule(t, db, prod.ID, grp1.ID, "MOD_P_INTRA", "同宿模块")
	modPCross := seedTestModule(t, db, prod.ID, grp2.ID, "MOD_P_CROSS", "跨进程模块")
	modUndeployed := seedTestModule(t, db, prod.ID, grp1.ID, "MOD_UNDEP", "未部署模块")

	bind := func(modID uint, apID uint64) {
		mustCreate(t, db, &models.ModuleProcessBinding{
			ProductID: prod.ID, ModuleElementID: modID, ArchProcessID: apID, BindingSource: models.BindingSourceManual,
		})
	}
	// modC -> {ap1, ap2}; modPHybrid -> {ap2, ap3} (与 modC 交集 ap2，局部重合 -> HYBRID_PROCESS; ap2 跨 sub1 & sub2)
	// modPIntra -> {ap1, ap2} (与 modC 完全重合 -> INTRA_PROCESS)
	// modPCross -> {ap4} (无交集 -> CROSS_PROCESS)
	bind(modC.ID, ap1.ID)
	bind(modC.ID, ap2.ID)
	bind(modPHybrid.ID, ap2.ID)
	bind(modPHybrid.ID, ap3.ID)
	bind(modPIntra.ID, ap1.ID)
	bind(modPIntra.ID, ap2.ID)
	bind(modPCross.ID, ap4.ID)

	svcHybrid, err := CreateModuleService(db, ModuleServiceInput{ModuleID: uint64(modPHybrid.ID), ServiceName: "m55.v1.HybridSvc"})
	if err != nil {
		t.Fatalf("CreateModuleService hybrid failed: %v", err)
	}
	svcIntra, _ := CreateModuleService(db, ModuleServiceInput{ModuleID: uint64(modPIntra.ID), ServiceName: "m55.v1.IntraSvc"})
	svcCross, _ := CreateModuleService(db, ModuleServiceInput{ModuleID: uint64(modPCross.ID), ServiceName: "m55.v1.CrossSvc"})
	svcUndep, _ := CreateModuleService(db, ModuleServiceInput{ModuleID: uint64(modUndeployed.ID), ServiceName: "m55.v1.UndepSvc"})

	_, _ = CreateModuleDependency(db, ModuleDependencyInput{ConsumerModuleID: uint64(modC.ID), ServiceID: &svcHybrid.ID})
	_, _ = CreateModuleDependency(db, ModuleDependencyInput{ConsumerModuleID: uint64(modC.ID), ServiceID: &svcIntra.ID})
	_, _ = CreateModuleDependency(db, ModuleDependencyInput{ConsumerModuleID: uint64(modC.ID), ServiceID: &svcCross.ID})
	_, _ = CreateModuleDependency(db, ModuleDependencyInput{ConsumerModuleID: uint64(modC.ID), ServiceID: &svcUndep.ID})

	// 1. 逻辑视图边类型校验 (HYBRID_PROCESS / INTRA_PROCESS / CROSS_PROCESS / UNDEPLOYED)
	gLog, err := BuildTopologyGraphForProduct(db, prod.ID, TopologyViewLogical)
	if err != nil {
		t.Fatalf("BuildTopologyGraph(LOGICAL) failed: %v", err)
	}
	edgeByTarget := make(map[string]GraphEdge)
	for _, e := range gLog.Edges {
		edgeByTarget[e.TargetNodeID] = e
	}
	eHybrid := edgeByTarget[fmt.Sprintf("mod_%d", modPHybrid.ID)]
	if eHybrid.Kind != EdgeKindHybridProcess || len(eHybrid.SharedProcessIDs) != 1 || eHybrid.SharedProcessIDs[0] != ap2.ID {
		t.Fatalf("期望 HYBRID_PROCESS 且 shared=[%d]，实际: %+v", ap2.ID, eHybrid)
	}
	eIntra := edgeByTarget[fmt.Sprintf("mod_%d", modPIntra.ID)]
	if eIntra.Kind != EdgeKindIntraProcess || len(eIntra.SharedProcessIDs) != 2 {
		t.Fatalf("期望 INTRA_PROCESS 且 shared=2，实际: %+v", eIntra)
	}
	eCross := edgeByTarget[fmt.Sprintf("mod_%d", modPCross.ID)]
	if eCross.Kind != EdgeKindCrossProcess || len(eCross.SharedProcessIDs) != 0 {
		t.Fatalf("期望 CROSS_PROCESS 且 shared=0，实际: %+v", eCross)
	}
	eUndep := edgeByTarget[fmt.Sprintf("mod_%d", modUndeployed.ID)]
	if eUndep.Kind != "UNDEPLOYED" {
		t.Fatalf("期望 UNDEPLOYED，实际: %+v", eUndep)
	}

	// 2. 物理视图默认 SUBSYSTEM 动态聚类校验
	gPhysSub, err := BuildTopologyGraphForProduct(db, prod.ID, TopologyViewPhysical)
	if err != nil {
		t.Fatalf("BuildTopologyGraph(PHYSICAL default) failed: %v", err)
	}
	if gPhysSub.GroupMode != TopologyPhysicalGroupModeSubsystem {
		t.Fatalf("默认 GroupMode 期望 SUBSYSTEM，实际 %s", gPhysSub.GroupMode)
	}
	nodeSubMap := make(map[string]GraphNode)
	for _, n := range gPhysSub.Nodes {
		nodeSubMap[n.ID] = n
	}
	if nodeSubMap[fmt.Sprintf("proc_%d", ap1.ID)].ParentID != fmt.Sprintf("pgrp_sub_%d", sub1.ID) {
		t.Fatalf("ap1 仅承载 sub1 模块，期望归入 pgrp_sub_%d，实际: %s", sub1.ID, nodeSubMap[fmt.Sprintf("proc_%d", ap1.ID)].ParentID)
	}
	ap2Node := nodeSubMap[fmt.Sprintf("proc_%d", ap2.ID)]
	if ap2Node.ParentID != "pgrp_cross_subsystem" {
		t.Fatalf("ap2 跨 sub1/sub2，期望归入 pgrp_cross_subsystem，实际: %s", ap2Node.ParentID)
	}
	if subsMeta, ok := ap2Node.Meta["subsystems"].([]map[string]any); !ok || len(subsMeta) != 2 {
		t.Fatalf("ap2 跨子系统节点期望 meta.subsystems 含 2 项徽章，实际: %#v", ap2Node.Meta["subsystems"])
	}
	if nodeSubMap[fmt.Sprintf("proc_%d", apUnbound.ID)].ParentID != "pgrp_unbound_live" {
		t.Fatalf("apUnbound 未绑定模块，期望归入 pgrp_unbound_live，实际: %s", nodeSubMap[fmt.Sprintf("proc_%d", apUnbound.ID)].ParentID)
	}

	// 3. 物理视图 PROCESS_GROUP 聚类模式校验（含未分组进程 pgrp_ungrouped）
	gPhysGrp, err := BuildTopologyGraphForProductWithOptions(db, prod.ID, TopologyViewPhysical, TopologyGraphOptions{
		GroupMode: TopologyPhysicalGroupModeProcessGroup,
	})
	if err != nil {
		t.Fatalf("BuildTopologyGraph(PHYSICAL PROCESS_GROUP) failed: %v", err)
	}
	if gPhysGrp.GroupMode != TopologyPhysicalGroupModeProcessGroup {
		t.Fatalf("GroupMode 期望 PROCESS_GROUP，实际 %s", gPhysGrp.GroupMode)
	}
	nodeGrpMap := make(map[string]GraphNode)
	for _, n := range gPhysGrp.Nodes {
		nodeGrpMap[n.ID] = n
	}
	if nodeGrpMap[fmt.Sprintf("proc_%d", ap1.ID)].ParentID != fmt.Sprintf("pgrp_%d", pgrp.ID) {
		t.Fatalf("ap1 期望归入显式进程组 pgrp_%d，实际: %s", pgrp.ID, nodeGrpMap[fmt.Sprintf("proc_%d", ap1.ID)].ParentID)
	}
	if nodeGrpMap[fmt.Sprintf("proc_%d", apUnbound.ID)].ParentID != "pgrp_ungrouped" {
		t.Fatalf("GroupID=nil 进程在 PROCESS_GROUP 模式期望归入 pgrp_ungrouped，实际: %s", nodeGrpMap[fmt.Sprintf("proc_%d", apUnbound.ID)].ParentID)
	}
}

func TestStage2Attribution_M55_NM_MultiImpl_And_AmbiguousSource(t *testing.T) {
	db := testdb.SetupIsolatedDB(t, config.ServiceName)
	if err := models.SetupWithDB(db); err != nil {
		t.Fatalf("SetupWithDB failed: %v", err)
	}

	prod := models.PlatformArchElement{Identifier: "M55_ATTR_PROD", NameCn: "M55归因产品", NameEn: "M55_ATTR_PROD", Type: models.ArchElemTypeProduct}
	mustCreate(t, db, &prod)
	sub := seedTestSubsystem(t, db, prod.ID, "M55_ATTR_SUB", "归因子系统", nil, nil)
	grp := seedTestGroup(t, db, sub.ID, "M55_ATTR_GRP", "归因组", nil)

	modLib := seedTestModule(t, db, prod.ID, grp.ID, "LIB_M55", "契约库", testModuleOpts{ModuleKind: models.ModuleKindContractLib})
	modSrc1 := seedTestModule(t, db, prod.ID, grp.ID, "MOD_SRC_1", "消费模块1")
	modSrc2 := seedTestModule(t, db, prod.ID, grp.ID, "MOD_SRC_2", "消费模块2")
	modImplB := seedTestModule(t, db, prod.ID, grp.ID, "MOD_IMPL_B", "实现B")
	modImplC := seedTestModule(t, db, prod.ID, grp.ID, "MOD_IMPL_C", "实现C")

	apCaller := models.ArchProcess{ProductID: prod.ID, Code: "ap-caller", Name: "CallerProc", DefaultListenPort: 23001, Lifecycle: models.ArchProcLifecycleConfirmed}
	apImplB := models.ArchProcess{ProductID: prod.ID, Code: "ap-impl-b", Name: "ImplBProc", DefaultListenPort: 23002, Lifecycle: models.ArchProcLifecycleConfirmed}
	apImplC := models.ArchProcess{ProductID: prod.ID, Code: "ap-impl-c", Name: "ImplCProc", DefaultListenPort: 23003, Lifecycle: models.ArchProcLifecycleConfirmed}
	mustCreate(t, db, &apCaller)
	mustCreate(t, db, &apImplB)
	mustCreate(t, db, &apImplC)

	bind := func(modID uint, apID uint64) {
		mustCreate(t, db, &models.ModuleProcessBinding{
			ProductID: prod.ID, ModuleElementID: modID, ArchProcessID: apID, BindingSource: models.BindingSourceManual,
		})
	}
	bind(modSrc1.ID, apCaller.ID)
	bind(modSrc2.ID, apCaller.ID)
	bind(modImplB.ID, apImplB.ID)
	bind(modImplC.ID, apImplC.ID)

	contract, err := CreateServiceContract(db, ServiceContractInput{
		ProductID: prod.ID, ServiceName: "m55.v1.PayDispatch", DefinerModuleID: uint64(modLib.ID),
	})
	if err != nil {
		t.Fatalf("CreateServiceContract failed: %v", err)
	}
	svcImplB, err := CreateModuleService(db, ModuleServiceInput{ModuleID: uint64(modImplB.ID), ServiceName: "m55.v1.PayDispatch", ContractID: &contract.ID, ImplKey: "b"})
	if err != nil {
		t.Fatalf("CreateModuleService implB failed: %v", err)
	}
	svcImplC, err := CreateModuleService(db, ModuleServiceInput{ModuleID: uint64(modImplC.ID), ServiceName: "m55.v1.PayDispatch", ContractID: &contract.ID, ImplKey: "c"})
	if err != nil {
		t.Fatalf("CreateModuleService implC failed: %v", err)
	}
	// 仅 modSrc1 声明消费 contract -> 主调方应从 [modSrc1, modSrc2] 收口至 modSrc1
	if _, err := CreateModuleDependency(db, ModuleDependencyInput{ConsumerModuleID: uint64(modSrc1.ID), ContractID: &contract.ID}); err != nil {
		t.Fatalf("CreateModuleDependency dispatch failed: %v", err)
	}

	ag := models.Agent{ProductID: prod.ID, Name: "m55-attr-agent", Endpoint: "10.70.0.1:8090", Scope: models.ScopeShared, Status: models.AgentStatusOnline}
	mustCreate(t, db, &ag)
	procCaller := models.Process{AgentID: ag.ID, ArchProcessID: apCaller.ID, EffectiveListenPort: 23001, ExtraDownstreams: datatypes.JSON("[]"), ProbeStatus: models.ProbeStatusReady}
	procImplB := models.Process{AgentID: ag.ID, ArchProcessID: apImplB.ID, EffectiveListenPort: 23002, ExtraDownstreams: datatypes.JSON("[]"), ProbeStatus: models.ProbeStatusReady}
	procImplC := models.Process{AgentID: ag.ID, ArchProcessID: apImplC.ID, EffectiveListenPort: 23003, ExtraDownstreams: datatypes.JSON("[]"), ProbeStatus: models.ProbeStatusReady}
	mustCreate(t, db, &procCaller)
	mustCreate(t, db, &procImplB)
	mustCreate(t, db, &procImplC)
	mustCreate(t, db, &models.ServicePlacement{ModuleServiceID: svcImplB.ID, ProcessID: procImplB.ID, Endpoints: datatypes.JSON(`["tcp://ipv4:10.70.0.1:23002"]`), ObservedTransport: models.ObservedTransportTCP, Status: models.PlacementStatusActive})
	mustCreate(t, db, &models.ServicePlacement{ModuleServiceID: svcImplC.ID, ProcessID: procImplC.ID, Endpoints: datatypes.JSON(`["tcp://ipv4:10.70.0.1:23003"]`), ObservedTransport: models.ObservedTransportTCP, Status: models.PlacementStatusActive})

	csgSnaps, _ := json.Marshal([]agentproto.CSGSnapshotRecord{
		{ServiceName: "m55.v1.PayDispatch", Addr: "tcp://ipv4:10.70.0.1:23003", Transport: "TCP", HostIP: "10.70.0.1", Port: 23003, Source: "QUICK_RECORD"},
	})
	sess := models.RecordingSession{
		ProductID:        prod.ID,
		SessionNo:        "M55_ATTR_01",
		Name:             "M55Attr",
		Scope:            models.ScopeShared,
		OwnerID:          1,
		Status:           models.SessionStatusRecording,
		LeasedAgentIDs:   datatypes.JSON("[]"),
		TargetProcessIDs: datatypes.JSON("[]"),
		CSGSnapshots:     datatypes.JSON(csgSnaps),
	}
	mustCreate(t, db, &sess)

	now := time.Now().UTC()
	pm := &models.PartitionManager{}
	if _, err := pm.EnsureDailyPartition(db, now); err != nil {
		t.Fatalf("EnsureDailyPartition failed: %v", err)
	}

	// 无 EndpointSnapshots：仅靠 Stage 1 CSGSnapshots 解析 DstArchProcessID=apImplC，再在 Stage 2 按 binding 交集消歧至 modImplC！
	recEgress := models.RpcRecord{
		ProductID:       prod.ID,
		CreatedAt:       now,
		SessionID:       sess.ID,
		SeqNo:           1,
		AgentID:         ag.ID,
		ProcessID:       procCaller.ID,
		CapturedPID:     2001,
		ConnKey:         "conn-m55-1",
		Direction:       models.RpcDirEgress,
		ExchangeType:    models.ExchangeUnary,
		SrcAddr:         "10.70.0.1:50001",
		DstAddr:         "10.70.0.1:23003",
		ReqCapturedAtNs: now.UnixNano(),
		TransportProto:  crosrpc.TransportTCP,
		SNO:             models.U64Numeric(1),
		ServiceName:     "m55.v1.PayDispatch",
		Operation:       "Pay",
		DecodeStatus:    decoder.DecodeStatusNoSchemaRawHex,
	}
	// 无声明消费的未知服务 -> 多模块主调方进入 AMBIGUOUS_MULTI_MODULE 并写入 SrcCandidateModuleIDs
	recAmbig := models.RpcRecord{
		ProductID:       prod.ID,
		CreatedAt:       now,
		SessionID:       sess.ID,
		SeqNo:           2,
		AgentID:         ag.ID,
		ProcessID:       procCaller.ID,
		CapturedPID:     2002,
		ConnKey:         "conn-m55-2",
		Direction:       models.RpcDirEgress,
		ExchangeType:    models.ExchangeUnary,
		SrcAddr:         "10.70.0.1:50002",
		DstAddr:         "10.70.0.9:29999",
		ReqCapturedAtNs: now.UnixNano() + 1,
		TransportProto:  crosrpc.TransportTCP,
		SNO:             models.U64Numeric(2),
		ServiceName:     "m55.v1.UnknownSvc",
		Operation:       "Ping",
		DecodeStatus:    decoder.DecodeStatusNoSchemaRawHex,
	}
	mustCreate(t, db, &recEgress)
	mustCreate(t, db, &recAmbig)

	if err := OfflineBatchAttributionWithDecoder(context.Background(), db, sess.ID, nil); err != nil {
		t.Fatalf("OfflineBatchAttributionWithDecoder failed: %v", err)
	}

	var out []models.RpcRecord
	if err := db.Where("session_id = ?", sess.ID).Order("seq_no ASC").Find(&out).Error; err != nil {
		t.Fatalf("reload records failed: %v", err)
	}
	if out[0].DstArchProcessID == nil || *out[0].DstArchProcessID != apImplC.ID {
		t.Fatalf("rec1 DstArchProcessID 期望 %d，实际 %v", apImplC.ID, out[0].DstArchProcessID)
	}
	if out[0].DstContractID == nil || *out[0].DstContractID != contract.ID || out[0].DstModuleID == nil || *out[0].DstModuleID != uint64(modImplC.ID) {
		t.Fatalf("rec1 Stage 2 MULTI_IMPL 消歧期望 contract=%d mod=%d，实际 contract=%v mod=%v", contract.ID, modImplC.ID, out[0].DstContractID, out[0].DstModuleID)
	}
	if out[0].SrcModuleID == nil || *out[0].SrcModuleID != uint64(modSrc1.ID) {
		t.Fatalf("rec1 主调方期望收口至 modSrc1(%d)，实际 %v (mode=%s)", modSrc1.ID, out[0].SrcModuleID, out[0].SrcAttributionMode)
	}

	if out[1].SrcAttributionMode != AttributionProcessLevel || out[1].SrcModuleID != nil {
		t.Fatalf("rec2 期望 %s 且 SrcModuleID=nil，实际 mode=%s mod=%v", AttributionProcessLevel, out[1].SrcAttributionMode, out[1].SrcModuleID)
	}
	var cands []uint64
	if err := json.Unmarshal(out[1].SrcCandidateModuleIDs, &cands); err != nil || len(cands) != 2 {
		t.Fatalf("rec2 期望 2 个 SrcCandidateModuleIDs，实际: %s err=%v", string(out[1].SrcCandidateModuleIDs), err)
	}
}

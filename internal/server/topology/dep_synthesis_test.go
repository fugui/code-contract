package topology

import (
	"context"
	"errors"
	"testing"
	"time"

	"code-contract/models"
	"gorm.io/datatypes"
)

// seedSession 创建录制会话
func (e *inboxEnv) seedSession(t *testing.T, no, scope string) models.RecordingSession {
	t.Helper()
	s := models.RecordingSession{
		ProductID: e.product.ID, SessionNo: no, Name: no, Scope: scope, OwnerID: e.modOwner.ID, Status: models.SessionStatusCompleted,
		LeasedAgentIDs: datatypes.JSON("[]"), TargetProcessIDs: datatypes.JSON("[]"),
	}
	mustCreate(t, e.db, &s)
	return s
}

// seedRpcRecords 写入一条出站调用；src/dst 模块可空
func (e *inboxEnv) seedRpcRecords(t *testing.T, sess models.RecordingSession, seq int64, procID uint64, dir, svcName string, src, dst *uint64) {
	t.Helper()
	now := time.Now().UTC()
	rec := models.RpcRecord{
		ProductID: e.product.ID,
		CreatedAt: now, SessionID: sess.ID, SeqNo: seq, AgentID: e.sharedAgent.ID, ProcessID: procID,
		CapturedPID: uint32(2000 + seq), ConnKey: "conn-m32", Direction: dir, ExchangeType: models.ExchangeUnary,
		SrcAddr: "10.50.1.1:50001", DstAddr: "10.50.1.1:31001", ReqCapturedAtNs: now.UnixNano() + seq,
		TransportProto: 1, SNO: models.U64Numeric(1000 + seq), ServiceName: svcName, Operation: "Op",
		SrcModuleID: src, DstModuleID: dst, IsReplayable: true,
	}
	if src != nil {
		rec.SrcAttributionMode = AttributionTraceSpan
	}
	mustCreate(t, e.db, &rec)
}

func TestDepSynthesis_MultiModuleConsumerReturnsCandidates_AndStage2Prefill(t *testing.T) {
	e := newInboxEnv(t)
	ctx := context.Background()

	// 提供方：modA 认领服务 S（ap1 放置）；同时 modA 绑定 ap1
	e.bindMod(t, e.modA.ID, e.ap1.ID)
	svc := e.newClaimedSvc(t, "dep.v1.Provider", e.modA.ID)
	e.place(t, svc.ID, e.proc1.ID, models.PlacementStatusActive)

	// 消费方进程 ap2 承载 modC + modC2（多模块）
	modC2 := models.PlatformArchElement{
		Identifier: "M32_MOD_C2", NameCn: "模块C2", NameEn: "M32_MOD_C2",
		Type: models.ArchElemTypeModule, ParentID: models.UintPtr(e.fg.ID),
	}
	mustCreate(t, e.db, &modC2)
	e.bindMod(t, modC2.ID, e.ap2.ID)
	e.subscribe(t, e.proc2.ID, svc.ID, svc.ServiceName, models.PlacementStatusActive)

	modAID := uint64(e.modA.ID)
	modCID := uint64(e.modC.ID)
	modC2ID := uint64(modC2.ID)

	// Stage 2 调用：modC2 4 条、modC 1 条（SHARED 会话）；modC 另有 10 条 PRIVATE 会话调用（不得影响推荐）
	shared := e.seedSession(t, "DS_SHARED", models.ScopeShared)
	priv := e.seedSession(t, "DS_PRIV", models.ScopePrivate)
	for i := int64(1); i <= 4; i++ {
		e.seedRpcRecords(t, shared, i, e.proc2.ID, models.RpcDirEgress, svc.ServiceName, &modC2ID, &modAID)
	}
	e.seedRpcRecords(t, shared, 5, e.proc2.ID, models.RpcDirEgress, svc.ServiceName, &modCID, &modAID)
	for i := int64(1); i <= 10; i++ {
		e.seedRpcRecords(t, priv, i, e.proc2.ID, models.RpcDirEgress, svc.ServiceName, &modCID, &modAID)
	}

	// 噪声：PRIVATE agent 订阅边、RETIRED 订阅边、未认领服务订阅边 均不得产生建议
	privSvc := e.newClaimedSvc(t, "dep.v1.PrivProv", e.modB.ID)
	e.subscribe(t, e.procPriv.ID, privSvc.ID, privSvc.ServiceName, models.PlacementStatusActive)
	retSvc := e.newClaimedSvc(t, "dep.v1.RetiredProv", e.modB.ID)
	e.subscribe(t, e.proc2.ID, retSvc.ID, retSvc.ServiceName, models.PlacementStatusRetired)
	unclSvc := e.newUnclaimedSvc(t, "dep.v1.Unclaimed")
	e.subscribe(t, e.proc2.ID, unclSvc.ID, unclSvc.ServiceName, models.PlacementStatusActive)

	sugs, err := SynthesizeDependencySuggestions(ctx, e.db, e.product.ID)
	if err != nil {
		t.Fatalf("SynthesizeDependencySuggestions 失败: %v", err)
	}
	if len(sugs) != 1 {
		t.Fatalf("应仅有 1 条建议（PRIVATE/RETIRED/未认领均排除），实际 %d: %+v", len(sugs), sugs)
	}
	s := sugs[0]
	if s.ConsumerArchProcessID != e.ap2.ID || s.ServiceID != svc.ID || s.ProviderModuleID != modAID {
		t.Fatalf("建议主键不符: %+v", s)
	}
	if len(s.CandidateConsumerModules) != 2 {
		t.Fatalf("多模块消费方应列出全部候选 (2)，实际 %d", len(s.CandidateConsumerModules))
	}
	if s.RecommendedConsumerModuleID == nil || *s.RecommendedConsumerModuleID != modC2ID || s.RecommendationSource != RecommendSourceStage2Rpc {
		t.Fatalf("应按 SHARED Stage 2 归因推荐 modC2: %+v", s)
	}

	// 单模块消费方 (构造 ap3 单模块) -> SINGLE_MODULE 推荐
	ap3 := models.ArchProcess{ProductID: e.product.ID, GroupID: models.Uint64Ptr(e.pgrp.ID), Code: "ap-m32-3", Name: "M32 进程3", Lifecycle: models.ArchProcLifecycleConfirmed}
	mustCreate(t, e.db, &ap3)
	proc3 := models.Process{AgentID: e.sharedAgent.ID, ArchProcessID: ap3.ID, EffectiveListenPort: 31009, ExtraDownstreams: datatypes.JSON("[]"),
		EnrollSource: models.EnrollSourceDiscovery, ProbeDesiredState: models.ProbeDesiredStateDisarmed, ProbeStatus: models.ProbeStatusDisarmed}
	mustCreate(t, e.db, &proc3)
	modSolo := models.PlatformArchElement{
		Identifier: "M32_SOLO", NameCn: "独占模块", NameEn: "M32_SOLO",
		Type: models.ArchElemTypeModule, ParentID: models.UintPtr(e.fg.ID),
	}
	mustCreate(t, e.db, &modSolo)
	e.bindMod(t, modSolo.ID, ap3.ID)
	e.subscribe(t, proc3.ID, svc.ID, svc.ServiceName, models.PlacementStatusActive)

	sugs, err = SynthesizeDependencySuggestions(ctx, e.db, e.product.ID)
	if err != nil || len(sugs) != 2 {
		t.Fatalf("应有 2 条建议: %d err=%v", len(sugs), err)
	}
	var solo *DepSuggestionDTO
	for i := range sugs {
		if sugs[i].ConsumerArchProcessID == ap3.ID {
			solo = &sugs[i]
		}
	}
	if solo == nil || solo.RecommendedConsumerModuleID == nil || *solo.RecommendedConsumerModuleID != uint64(modSolo.ID) || solo.RecommendationSource != RecommendSourceSingleModule {
		t.Fatalf("单模块消费方应推荐唯一模块: %+v", solo)
	}

	// 无业务模块的消费进程不产生建议：删除 modSolo 的进程绑定
	e.db.Where("module_element_id = ? AND arch_process_id = ?", modSolo.ID, ap3.ID).Delete(&models.ModuleProcessBinding{})
	sugs, _ = SynthesizeDependencySuggestions(ctx, e.db, e.product.ID)
	if len(sugs) != 1 {
		t.Fatalf("消费进程无承载模块时不应产生建议，实际 %d", len(sugs))
	}
}

func TestDepSynthesis_DecideApproveRunsLayerAndCycleGuard_IgnoreSuppressesNextQuery(t *testing.T) {
	e := newInboxEnv(t)
	ctx := context.Background()
	admin := e.op(e.adminUser, true)

	e.bindMod(t, e.modA.ID, e.ap1.ID)
	svc := e.newClaimedSvc(t, "dec.v1.Provider", e.modA.ID)
	e.place(t, svc.ID, e.proc1.ID, models.PlacementStatusActive)
	modC2 := models.PlatformArchElement{
		Identifier: "M32_DEC_C2", NameCn: "模块C2", NameEn: "M32_DEC_C2",
		Type: models.ArchElemTypeModule, ParentID: models.UintPtr(e.fg.ID),
	}
	mustCreate(t, e.db, &modC2)
	e.bindMod(t, modC2.ID, e.ap2.ID)
	e.subscribe(t, e.proc2.ID, svc.ID, svc.ServiceName, models.PlacementStatusActive)

	// 参数校验
	if _, err := DecideDependencySuggestion(ctx, e.db, admin, DecideInput{ConsumerArchProcessID: e.ap2.ID, ServiceID: svc.ID, Decision: "NOPE"}); !errors.Is(err, ErrDecideInvalidInput) {
		t.Fatalf("非法 decision 期望 ErrDecideInvalidInput，实际: %v", err)
	}
	// 多模块消费方 APPROVE 未指定 consumer_module_id -> 400
	if _, err := DecideDependencySuggestion(ctx, e.db, admin, DecideInput{ConsumerArchProcessID: e.ap2.ID, ServiceID: svc.ID, Decision: DecisionApprove}); !errors.Is(err, ErrDecideConsumerModuleRequired) {
		t.Fatalf("多模块 APPROVE 缺 consumer_module_id 期望 ErrDecideConsumerModuleRequired，实际: %v", err)
	}
	// consumer_module_id 不属于消费进程 -> 400
	if _, err := DecideDependencySuggestion(ctx, e.db, admin, DecideInput{ConsumerArchProcessID: e.ap2.ID, ServiceID: svc.ID, Decision: DecisionApprove, ConsumerModuleID: uint64(e.modB.ID)}); !errors.Is(err, ErrDecideConsumerModuleNotInProcess) {
		t.Fatalf("越进程 consumer_module_id 期望 ErrDecideConsumerModuleNotInProcess，实际: %v", err)
	}
	if _, err := DecideDependencySuggestion(ctx, e.db, admin, DecideInput{ConsumerArchProcessID: 987654, ServiceID: svc.ID, Decision: DecisionIgnore}); !errors.Is(err, ErrArchProcessNotFound) {
		t.Fatalf("不存在进程期望 ErrArchProcessNotFound，实际: %v", err)
	}

	// 越层 409：consumer(modC 层级 1) < provider(modA 层级 5)
	if _, err := UpsertArchProfile(e.db, e.product.ID, e.modC.ID, UpsertArchProfileInput{LayerLevel: intPtr(1)}); err != nil {
		t.Fatalf("UpsertArchProfile modC L1 失败: %v", err)
	}
	if _, err := UpsertArchProfile(e.db, e.product.ID, e.modA.ID, UpsertArchProfileInput{LayerLevel: intPtr(5)}); err != nil {
		t.Fatalf("UpsertArchProfile modA L5 失败: %v", err)
	}
	_, err := DecideDependencySuggestion(ctx, e.db, admin, DecideInput{ConsumerArchProcessID: e.ap2.ID, ServiceID: svc.ID, Decision: DecisionApprove, ConsumerModuleID: uint64(e.modC.ID)})
	var layerErr *LayerViolationError
	if !errors.As(err, &layerErr) || layerErr.Code != ErrCodeLayerViolation {
		t.Fatalf("越层批准期望 ERR_LAYER_VIOLATION，实际: %v", err)
	}
	var depCnt int64
	e.db.Model(&models.ModuleDependency{}).Count(&depCnt)
	if depCnt != 0 {
		t.Fatalf("越层批准失败不得落库 ModuleDependency，实际 %d", depCnt)
	}
	if _, err := UpsertArchProfile(e.db, e.product.ID, e.modC.ID, UpsertArchProfileInput{LayerLevel: intPtr(0)}); err != nil {
		t.Fatalf("重置 modC L0 失败: %v", err)
	}
	if _, err := UpsertArchProfile(e.db, e.product.ID, e.modA.ID, UpsertArchProfileInput{LayerLevel: intPtr(0)}); err != nil {
		t.Fatalf("重置 modA L0 失败: %v", err)
	}

	// 成环 409：modA 已依赖 modC2 的服务，批准 modC2 -> modA 的服务 将成环
	c2Svc := e.newClaimedSvc(t, "dec.v1.C2Provider", modC2.ID)
	mustCreate(t, e.db, &models.ModuleDependency{ProductID: e.product.ID, ConsumerElementID: e.modA.ID, ServiceID: &c2Svc.ID, ProviderElementID: models.UintPtr(modC2.ID)})
	_, err = DecideDependencySuggestion(ctx, e.db, admin, DecideInput{ConsumerArchProcessID: e.ap2.ID, ServiceID: svc.ID, Decision: DecisionApprove, ConsumerModuleID: uint64(modC2.ID)})
	var cycErr *CyclicDependencyError
	if !errors.As(err, &cycErr) || cycErr.Code != ErrCodeCyclicDependency {
		t.Fatalf("成环批准期望 ERR_CYCLIC_DEPENDENCY，实际: %v", err)
	}

	// 合法批准 modC -> svc：创建 ModuleDependency，建议仅剩 modC2 候选
	res, err := DecideDependencySuggestion(ctx, e.db, admin, DecideInput{ConsumerArchProcessID: e.ap2.ID, ServiceID: svc.ID, Decision: DecisionApprove, ConsumerModuleID: uint64(e.modC.ID)})
	if err != nil || res.ModuleDependencyID == nil || res.Decision != "APPROVED" {
		t.Fatalf("合法批准失败: %+v err=%v", res, err)
	}
	var md models.ModuleDependency
	if err := e.db.First(&md, *res.ModuleDependencyID).Error; err != nil || md.ConsumerElementID != e.modC.ID || md.ServiceID == nil || *md.ServiceID != svc.ID || md.ProviderElementID == nil || *md.ProviderElementID != e.modA.ID {
		t.Fatalf("ModuleDependency 不符: %+v err=%v", md, err)
	}
	sugs, _ := SynthesizeDependencySuggestions(ctx, e.db, e.product.ID)
	if len(sugs) != 1 || len(sugs[0].CandidateConsumerModules) != 1 || sugs[0].CandidateConsumerModules[0].ModuleID != uint64(modC2.ID) {
		t.Fatalf("批准后候选应剩 modC2: %+v", sugs)
	}
	// 批准幂等：重复批准返回既有依赖
	res2, err := DecideDependencySuggestion(ctx, e.db, admin, DecideInput{ConsumerArchProcessID: e.ap2.ID, ServiceID: svc.ID, Decision: DecisionApprove, ConsumerModuleID: uint64(e.modC.ID)})
	if err != nil || res2.ModuleDependencyID == nil || *res2.ModuleDependencyID != *res.ModuleDependencyID {
		t.Fatalf("重复批准应幂等: %+v err=%v", res2, err)
	}

	// IGNORE modC2 -> 落表 #34 且不再复现
	ign, err := DecideDependencySuggestion(ctx, e.db, admin, DecideInput{ConsumerArchProcessID: e.ap2.ID, ServiceID: svc.ID, Decision: DecisionIgnore, ConsumerModuleID: uint64(modC2.ID), Rationale: "测试用途"})
	if err != nil || ign.Decision != models.DepDecisionIgnored {
		t.Fatalf("IGNORE 失败: %+v err=%v", ign, err)
	}
	var dd models.DependencyDecision
	if err := e.db.Where("consumer_element_id = ? AND service_id = ?", modC2.ID, svc.ID).First(&dd).Error; err != nil || dd.Decision != models.DepDecisionIgnored || dd.Reason != "测试用途" || dd.DecidedBy != e.adminUser.ID {
		t.Fatalf("DependencyDecision 不符: %+v err=%v", dd, err)
	}
	sugs, _ = SynthesizeDependencySuggestions(ctx, e.db, e.product.ID)
	if len(sugs) != 0 {
		t.Fatalf("IGNORE 后不应再推荐: %+v", sugs)
	}
	// Upsert：改标 VIOLATION，仍唯一一行
	if _, err := DecideDependencySuggestion(ctx, e.db, admin, DecideInput{ConsumerArchProcessID: e.ap2.ID, ServiceID: svc.ID, Decision: DecisionViolation, ConsumerModuleID: uint64(modC2.ID)}); err != nil {
		t.Fatalf("VIOLATION 失败: %v", err)
	}
	var ddCnt int64
	e.db.Model(&models.DependencyDecision{}).Where("service_id = ?", svc.ID).Count(&ddCnt)
	_ = e.db.Where("consumer_element_id = ? AND service_id = ?", modC2.ID, svc.ID).First(&dd).Error
	if ddCnt != 1 || dd.Decision != models.DepDecisionViolation {
		t.Fatalf("应 Upsert 为 VIOLATION 且唯一: cnt=%d %+v", ddCnt, dd)
	}

	// 进程级 IGNORE（不指定 consumer_module_id）对进程下全部模块生效
	svcB := e.newClaimedSvc(t, "dec.v1.ProviderB", e.modA.ID)
	e.place(t, svcB.ID, e.proc1.ID, models.PlacementStatusActive)
	e.subscribe(t, e.proc2.ID, svcB.ID, svcB.ServiceName, models.PlacementStatusActive)
	sugs, _ = SynthesizeDependencySuggestions(ctx, e.db, e.product.ID)
	if len(sugs) != 1 || sugs[0].ServiceID != svcB.ID {
		t.Fatalf("应出现 svcB 新建议: %+v", sugs)
	}
	if _, err := DecideDependencySuggestion(ctx, e.db, admin, DecideInput{ConsumerArchProcessID: e.ap2.ID, ServiceID: svcB.ID, Decision: DecisionIgnore}); err != nil {
		t.Fatalf("进程级 IGNORE 失败: %v", err)
	}
	e.db.Model(&models.DependencyDecision{}).Where("service_id = ?", svcB.ID).Count(&ddCnt)
	if ddCnt != 2 {
		t.Fatalf("进程级 IGNORE 应覆盖 ap2 全部 2 个模块，实际 %d 行", ddCnt)
	}
	sugs, _ = SynthesizeDependencySuggestions(ctx, e.db, e.product.ID)
	if len(sugs) != 0 {
		t.Fatalf("进程级 IGNORE 后不应再推荐: %+v", sugs)
	}
}

func TestDecideDependencySuggestion_DispatchScopeUpgrade(t *testing.T) {
	e := newInboxEnv(t)
	ctx := context.Background()
	admin := e.op(e.adminUser, true)

	contract := models.ServiceContract{
		ProductID:        e.product.ID,
		ServiceName:      "dec.v1.PaymentContract",
		DefinerElementID: e.libMod.ID,
		ProvideMode:      models.ContractProvideModeMultiImpl,
	}
	mustCreate(t, e.db, &contract)

	impl1 := models.ModuleService{
		ProductID:           e.product.ID,
		ModuleElementID:     models.UintPtr(e.modA.ID),
		ContractID:          &contract.ID,
		ImplKey:             "wechat",
		ServiceName:         "dec.v1.PaymentContract-WeChat",
		ProtoServiceName:    contract.ServiceName,
		IsCustomServiceName: true,
		DiffIgnorePaths:     []byte("[]"),
	}
	impl2 := models.ModuleService{
		ProductID:           e.product.ID,
		ModuleElementID:     models.UintPtr(e.modB.ID),
		ContractID:          &contract.ID,
		ImplKey:             "alipay",
		ServiceName:         "dec.v1.PaymentContract-Alipay",
		ProtoServiceName:    contract.ServiceName,
		IsCustomServiceName: true,
		DiffIgnorePaths:     []byte("[]"),
	}
	mustCreate(t, e.db, &impl1)
	mustCreate(t, e.db, &impl2)
	e.place(t, impl1.ID, e.proc1.ID, models.PlacementStatusActive)
	e.place(t, impl2.ID, e.proc1.ID, models.PlacementStatusActive)
	e.subscribe(t, e.proc2.ID, impl1.ID, impl1.ServiceName, models.PlacementStatusActive)

	// 预先插入一条 modC -> impl2 的旧实例级依赖，验证 DISPATCH 批准会自动清理冗余直连
	mustCreate(t, e.db, &models.ModuleDependency{
		ProductID:         e.product.ID,
		ConsumerElementID: e.modC.ID,
		ServiceID:         &impl2.ID,
		ProviderElementID: models.UintPtr(e.modB.ID),
	})

	sugs, err := SynthesizeDependencySuggestions(ctx, e.db, e.product.ID)
	if err != nil || len(sugs) != 1 {
		t.Fatalf("期望 1 条带契约信息的建议，实际 err=%v sugs=%+v", err, sugs)
	}
	if sugs[0].ContractID == nil || *sugs[0].ContractID != contract.ID || sugs[0].ContractServiceName != contract.ServiceName {
		t.Fatalf("建议 DTO 应透传 ContractID 与 ContractServiceName: %+v", sugs[0])
	}

	res, err := DecideDependencySuggestion(ctx, e.db, admin, DecideInput{
		ConsumerArchProcessID: e.ap2.ID,
		ServiceID:             impl1.ID,
		Decision:              DecisionApprove,
		DecisionScope:         "DISPATCH",
		ConsumerModuleID:      uint64(e.modC.ID),
		Rationale:             "统一契约分发",
	})
	if err != nil || res.ModuleDependencyID == nil || res.Decision != "APPROVED" {
		t.Fatalf("DISPATCH 批准失败: err=%v res=%+v", err, res)
	}

	var deps []models.ModuleDependency
	_ = e.db.Where("consumer_element_id = ?", e.modC.ID).Find(&deps).Error
	if len(deps) != 1 || deps[0].ContractID == nil || *deps[0].ContractID != contract.ID || deps[0].ServiceID != nil {
		t.Fatalf("应仅剩 1 条 DISPATCH 依赖并清理旧实例依赖，实际: %+v", deps)
	}

	// DISPATCH 重复提交应幂等
	res2, err := DecideDependencySuggestion(ctx, e.db, admin, DecideInput{
		ConsumerArchProcessID: e.ap2.ID,
		ServiceID:             impl1.ID,
		Decision:              DecisionApprove,
		DecisionScope:         "DISPATCH",
		ConsumerModuleID:      uint64(e.modC.ID),
	})
	if err != nil || res2.ModuleDependencyID == nil || *res2.ModuleDependencyID != *res.ModuleDependencyID {
		t.Fatalf("DISPATCH 重复批准应幂等: err=%v res2=%+v", err, res2)
	}
}

func TestAutoSynthesizeDependencies_SingleModule_LayerGuard_AndIgnoredViolationLock(t *testing.T) {
	e := newInboxEnv(t)
	ctx := context.Background()
	admin := e.op(e.adminUser, true)

	// 1. 构造层次与服务：modA (ap1) 消费 svcB (modB), 同时构造循环 svcC (modA) 被 modB(proc2) 消费但 modB layer 禁止或环路守卫
	// 先确保 ap1 只绑定 modA，ap2 绑定 modC（已默认绑定）+ modC2（多模块进程）
	e.bindMod(t, e.modA.ID, e.ap1.ID)
	svcB := e.newClaimedSvc(t, "auto.v1.ServiceB", e.modB.ID)
	e.place(t, svcB.ID, e.proc2.ID, models.PlacementStatusActive)
	svcLayer := e.newClaimedSvc(t, "auto.v1.ServiceLocked", e.modB.ID)
	e.place(t, svcLayer.ID, e.proc2.ID, models.PlacementStatusActive)

	// proc1 (单模块 modA) 订阅 svcB（可自动合成）与 svcLayer（预先锁定 IGNORED）
	e.subscribe(t, e.proc1.ID, svcB.ID, svcB.ServiceName, models.PlacementStatusActive)
	e.subscribe(t, e.proc1.ID, svcLayer.ID, svcLayer.ServiceName, models.PlacementStatusActive)

	// proc1 同时订阅 svcInverse（由低层 modLow 消费高层 modA -> 违反 layer_level 守卫，必须跳过）
	modLow := models.PlatformArchElement{
		Identifier: "M66_MOD_LOW", NameCn: "底层模块", NameEn: "M66_MOD_LOW",
		Type: models.ArchElemTypeModule, ParentID: models.UintPtr(e.fg.ID),
	}
	mustCreate(t, e.db, &modLow)
	e.db.Model(&models.ArchProfile{}).Create(&models.ArchProfile{
		ProductID: e.product.ID, ArchElementID: modLow.ID, ElementType: models.ArchElemTypeModule,
		Status: models.ArchProfileStatusActive, LayerLevel: 1,
	})
	e.db.Model(&models.ArchProfile{}).Create(&models.ArchProfile{
		ProductID: e.product.ID, ArchElementID: e.modA.ID, ElementType: models.ArchElemTypeModule,
		Status: models.ArchProfileStatusActive, LayerLevel: 2,
	})
	apLow := models.ArchProcess{ProductID: e.product.ID, Code: "ap-low", Name: "LowProc", Lifecycle: models.ArchProcLifecycleConfirmed}
	mustCreate(t, e.db, &apLow)
	e.bindMod(t, modLow.ID, apLow.ID)
	procLow := models.Process{AgentID: e.sharedAgent.ID, ArchProcessID: apLow.ID}
	mustCreate(t, e.db, &procLow)
	svcFromHigh := e.newClaimedSvc(t, "auto.v1.HighToLowViolation", e.modA.ID)
	e.place(t, svcFromHigh.ID, e.proc1.ID, models.PlacementStatusActive)
	e.subscribe(t, procLow.ID, svcFromHigh.ID, svcFromHigh.ServiceName, models.PlacementStatusActive)

	// proc2 额外绑一个 modC2 变成多模块进程，订阅 svcMulti -> 跳过自动合成
	modC2 := models.PlatformArchElement{
		Identifier: "M66_MOD_C2", NameCn: "模块C2", NameEn: "M66_MOD_C2",
		Type: models.ArchElemTypeModule, ParentID: models.UintPtr(e.fg.ID),
	}
	mustCreate(t, e.db, &modC2)
	e.bindMod(t, modC2.ID, e.ap2.ID)
	svcMulti := e.newClaimedSvc(t, "auto.v1.MultiSkip", e.modB.ID)
	e.place(t, svcMulti.ID, e.proc2.ID, models.PlacementStatusActive)
	e.subscribe(t, e.proc2.ID, svcMulti.ID, svcMulti.ServiceName, models.PlacementStatusActive)

	// 预先对 svcLayer 写入 IGNORED 决策锁
	if _, err := DecideDependencySuggestion(ctx, e.db, admin, DecideInput{
		ConsumerArchProcessID: e.ap1.ID,
		ServiceID:             svcLayer.ID,
		Decision:              DecisionIgnore,
		Rationale:             "误报忽略锁",
	}); err != nil {
		t.Fatalf("预置 IGNORED 决策锁失败: %v", err)
	}

	// 2. 配置默认 auto_synthesize_single_module_dep=false -> 零自动合成
	offRes, err := AutoSynthesizeSingleModuleDependencies(ctx, e.db, e.product.ID, admin.UserID)
	if err != nil || offRes.CreatedCount != 0 {
		t.Fatalf("开关默认关闭时期望 CreatedCount=0，实际 res=%+v err=%v", offRes, err)
	}

	// 3. 开启 auto_synthesize_single_module_dep=true -> 仅合成 svcB (AUTO_CSG_SYNTH)
	mustCreate(t, e.db, &models.ProtoGovernanceConfig{
		ProductID:    e.product.ID,
		VersionID:    e.verPool.ID,
		Revision:     1,
		ConfigSHA256: "m66-auto-dep-on",
		IsActive:     true,
		ConfigJSON:   datatypes.JSON(`{"version":"v2","global":{"ownership_attribution":{"auto_synthesize_single_module_dep":true}}}`),
	})
	onRes, err := AutoSynthesizeSingleModuleDependencies(ctx, e.db, e.product.ID, admin.UserID)
	if err != nil {
		t.Fatalf("AutoSynthesizeSingleModuleDependencies 失败: %v", err)
	}
	if onRes.CreatedCount != 1 || onRes.SkippedLockedCount != 1 || onRes.SkippedGuardCount != 1 || onRes.SkippedMultiModuleCount < 1 {
		t.Fatalf("期望 Created=1, SkippedLocked=1, SkippedGuard=1, SkippedMulti>=1, 实际 %+v", onRes)
	}

	var autoDep models.ModuleDependency
	if err := e.db.First(&autoDep, onRes.CreatedDepIDs[0]).Error; err != nil {
		t.Fatalf("查询自动合成依赖失败: %v", err)
	}
	if autoDep.DepSource != models.DepSourceAutoCSGSynth || autoDep.ConsumerElementID != e.modA.ID || *autoDep.ServiceID != svcB.ID {
		t.Fatalf("自动合成依赖属性不符: %+v", autoDep)
	}

	// 4. 验证 BuildTopologyGraphForProduct 透出 dep_source=AUTO_CSG_SYNTH 与 decision_locked=false
	graph, err := BuildTopologyGraphForProduct(e.db, e.product.ID, TopologyViewLogical)
	if err != nil {
		t.Fatalf("BuildTopologyGraph 失败: %v", err)
	}
	foundAutoEdge := false
	for _, ed := range graph.Edges {
		if ed.SrcModuleID == uint64(e.modA.ID) && ed.DstModuleID != nil && *ed.DstModuleID == uint64(e.modB.ID) {
			if ed.DepSource != models.DepSourceAutoCSGSynth || ed.DecisionLocked {
				t.Fatalf("期望拓扑边 dep_source=AUTO_CSG_SYNTH 且 decision_locked=false, 实际 %+v", ed)
			}
			if len(ed.Services) == 0 || ed.Services[0].DepSource != models.DepSourceAutoCSGSynth {
				t.Fatalf("期望服务明细透出 dep_source, 实际 %+v", ed.Services)
			}
			foundAutoEdge = true
		}
	}
	if !foundAutoEdge {
		t.Fatalf("拓扑图未找到自动合成边 modA -> modB: %+v", graph.Edges)
	}

	// 5. 逻辑拓扑原地改判 VIOLATION（consumer_arch_process_id=0, consumer_module_id=modA）-> 删除自动边且永久不复活
	if _, err := DecideDependencySuggestion(ctx, e.db, admin, DecideInput{
		ConsumerArchProcessID: 0,
		ConsumerModuleID:      uint64(e.modA.ID),
		ServiceID:             svcB.ID,
		Decision:              DecisionViolation,
		Rationale:             "架构禁止跨模块直调",
	}); err != nil {
		t.Fatalf("原地 VIOLATION 改判失败: %v", err)
	}
	var remCnt int64
	e.db.Model(&models.ModuleDependency{}).Where("id = ?", autoDep.ID).Count(&remCnt)
	if remCnt != 0 {
		t.Fatalf("原地改判 VIOLATION 后应立即删除 AUTO_CSG_SYNTH 依赖边，剩余=%d", remCnt)
	}
	reRes, err := AutoSynthesizeSingleModuleDependencies(ctx, e.db, e.product.ID, admin.UserID)
	if err != nil {
		t.Fatalf("重跑自动合成失败: %v", err)
	}
	if reRes.CreatedCount != 0 || reRes.SkippedLockedCount != 2 {
		t.Fatalf("VIOLATION/IGNORED 锁定边永久不得复活 (Created=0, Locked=2)，实际 %+v", reRes)
	}
}

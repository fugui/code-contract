package topology

import (
	"context"
	"testing"

	"code-contract/internal/testutil"
	"code-contract/models"
	"gorm.io/datatypes"
)

func TestBindingRecommendations_ThreeChannels_Confidence_And_ZeroSilentWrite(t *testing.T) {
	db := testutil.SetupContractDB(t)

	prod := models.PlatformArchElement{Identifier: "M56_PROD", NameCn: "M56产品", NameEn: "M56_PROD", Type: models.ArchElemTypeProduct}
	mustCreate(t, db, &prod)
	sub := seedTestSubsystem(t, db, prod.ID, "M56_SUB", "M56子系统", nil, nil)

	// 平台仓 501
	repoID := uint(501)
	modOrder := models.PlatformArchElement{
		Identifier: "MOD_ORDER", NameCn: "订单模块", NameEn: "MOD_ORDER",
		Type: models.ArchElemTypeModule, ParentID: models.UintPtr(sub.ID),
		RepoID: &repoID, Subdirectory: "services/order", Artifacts: "sut-order:SCH",
	}
	// 同仓更短前缀模块（验证通道 3 最长前缀胜出 MOD_ORDER，且含冲突产物名验证 MEDIUM）
	modRoot := models.PlatformArchElement{
		Identifier: "MOD_ROOT", NameCn: "根目录模块", NameEn: "MOD_ROOT",
		Type: models.ArchElemTypeModule, ParentID: models.UintPtr(sub.ID),
		RepoID: &repoID, Subdirectory: "services", Artifacts: "dup_worker",
	}
	modDup2 := models.PlatformArchElement{
		Identifier: "MOD_DUP2", NameCn: "同产物模块2", NameEn: "MOD_DUP2",
		Type: models.ArchElemTypeModule, ParentID: models.UintPtr(sub.ID),
		Artifacts: "dup_worker",
	}
	// 通道 2 .so 共署双模块
	modCommonAuth := models.PlatformArchElement{
		Identifier: "MOD_COMMON_AUTH", NameCn: "鉴权动态库", NameEn: "MOD_COMMON_AUTH",
		Type: models.ArchElemTypeModule, ParentID: models.UintPtr(sub.ID),
		Artifacts: "libcommon_auth.so:SCH;common-auth",
	}
	modCommonMetrics := models.PlatformArchElement{
		Identifier: "MOD_COMMON_METRICS", NameCn: "指标动态库", NameEn: "MOD_COMMON_METRICS",
		Type: models.ArchElemTypeModule, ParentID: models.UintPtr(sub.ID),
		Artifacts: "libcommon_metrics.so",
	}
	// CONTRACT_LIB 禁推；DETACHED 禁推
	modLib := models.PlatformArchElement{
		Identifier: "MOD_LIB", NameCn: "接口库", NameEn: "MOD_LIB",
		Type: models.ArchElemTypeModule, ParentID: models.UintPtr(sub.ID),
		Artifacts: "sut-order",
	}
	modDet := models.PlatformArchElement{
		Identifier: "MOD_DET", NameCn: "失效模块", NameEn: "MOD_DET",
		Type: models.ArchElemTypeModule, ParentID: models.UintPtr(sub.ID),
		Artifacts: "sut-order",
	}
	for _, el := range []*models.PlatformArchElement{&modOrder, &modRoot, &modDup2, &modCommonAuth, &modCommonMetrics, &modLib, &modDet} {
		mustCreate(t, db, el)
	}
	mustCreate(t, db, &models.ArchProfile{
		ProductID: prod.ID, ArchElementID: modLib.ID, ElementType: models.ArchElemTypeModule,
		ModuleKind: models.ModuleKindContractLib, Status: models.ArchProfileStatusActive,
		CachedIdentifier: modLib.Identifier, CachedName: modLib.NameCn,
	})
	mustCreate(t, db, &models.ArchProfile{
		ProductID: prod.ID, ArchElementID: modDet.ID, ElementType: models.ArchElemTypeModule,
		ModuleKind: models.ModuleKindBusiness, Status: models.ArchProfileStatusDetached,
		DetachedReason: models.DetachedReasonElementDeleted, CachedIdentifier: modDet.Identifier, CachedName: modDet.NameCn,
	})

	apOrder := models.ArchProcess{ProductID: prod.ID, Code: "ap-order", Name: "OrderProc", Lifecycle: models.ArchProcLifecycleConfirmed}
	apDup := models.ArchProcess{ProductID: prod.ID, Code: "dup_worker", Name: "WorkerProc", Lifecycle: models.ArchProcLifecycleConfirmed}
	apProtoOnly := models.ArchProcess{ProductID: prod.ID, Code: "ap-gateway-node", Name: "GatewayNode", Lifecycle: models.ArchProcLifecycleConfirmed}
	mustCreate(t, db, &apOrder)
	mustCreate(t, db, &apDup)
	mustCreate(t, db, &apProtoOnly)

	ag := models.Agent{ProductID: prod.ID, Name: "m56-shared", Endpoint: "10.90.0.1:8090", Scope: models.ScopeShared, Status: models.AgentStatusOnline}
	mustCreate(t, db, &ag)
	pOrder := models.Process{
		AgentID: ag.ID, ArchProcessID: apOrder.ID, EffectiveListenPort: 26001,
		ObservedExePath:    "/opt/app/bin/sut-order",
		ObservedLoadedLibs: datatypes.JSON(`["libcommon_auth.so","libcommon_metrics.so"]`),
		ExtraDownstreams:   datatypes.JSON("[]"),
	}
	pProtoOnly := models.Process{
		AgentID: ag.ID, ArchProcessID: apProtoOnly.ID, EffectiveListenPort: 26002,
		ExtraDownstreams: datatypes.JSON("[]"),
	}
	mustCreate(t, db, &pOrder)
	mustCreate(t, db, &pProtoOnly)

	// Proto 血缘：GitRepo (PlatformRepoID=501) -> ProtoSchema -> ProtoOperation + ProtoFile -> Unclaimed Service
	verPool := testutil.EnsureDefaultVersion(t, db, prod.ID)
	gr := models.GitRepo{
		ProductID: &prod.ID, VersionID: verPool.ID, PlatformRepoID: uint64(repoID), Name: "m56-order-repo",
		RepoURL: "file:///tmp/m56-order-repo", DefaultBranch: "main",
	}
	mustCreate(t, db, &gr)
	bun := models.GitProtoBundle{ProductID: prod.ID, VersionID: verPool.ID, GitRepoID: gr.ID, BundleName: "order_bundle", TargetSchemaName: "order_bundle", SubdirPath: "."}
	mustCreate(t, db, &bun)
	pf := models.ProtoFile{
		GitRepoID: gr.ID, BundleID: bun.ID, TargetSchemaName: "order_bundle",
		FilePath: "demo/order/order.proto", RepoFilePath: "services/order/proto/order.proto",
	}
	mustCreate(t, db, &pf)
	// ADR-38 M64: 通道 3 直读已物化的 ProtoFile 归属列，构建推荐前先完成物化
	if _, err := ReconcileProtoFileOwnership(context.Background(), db, ReconcileOwnershipOptions{ProductID: prod.ID}); err != nil {
		t.Fatalf("ReconcileProtoFileOwnership failed: %v", err)
	}
	sc := models.ProtoSchema{
		ProductID: prod.ID, VersionID: verPool.ID, Name: "order_bundle", Version: 1, GitRepoID: &gr.ID,
		SourceType: models.ProtoSourceGitPipeline, FileName: "order.pb", FileSHA256: "abc", FileSize: 16,
		DescriptorBytes: []byte{1}, IsActive: true,
	}
	mustCreate(t, db, &sc)
	op := models.ProtoOperation{
		ProductID: prod.ID, VersionID: verPool.ID, SchemaID: sc.ID, ProtoFile: "demo/order/order.proto",
		ProtoPackage: "demo.order.v1", ProtoService: "OrderService",
		ServiceName: "demo.order.v1.OrderService", Operation: "CreateOrder", IsActive: true,
	}
	mustCreate(t, db, &op)

	// pProtoOnly 发布 OrderService-OrderService，验证通道 3 既推服务认领又反向推 apProtoOnly <-> modOrder
	svcUnclaimed := models.ModuleService{
		ProductID: prod.ID, ModuleElementID: nil, ServiceName: "OrderService-OrderService", Source: models.ServiceSourceCSGDiscovered,
	}
	mustCreate(t, db, &svcUnclaimed)
	mustCreate(t, db, &models.ServicePlacement{ModuleServiceID: svcUnclaimed.ID, ProcessID: pProtoOnly.ID, Status: models.PlacementStatusActive})

	resp, err := BuildBindingRecommendations(context.Background(), db, BindingRecommendationQuery{ProductID: prod.ID})
	if err != nil {
		t.Fatalf("BuildBindingRecommendations failed: %v", err)
	}

	procRecsByKey := make(map[string]ProcessModuleRecommendationDTO, len(resp.ProcessModuleRecs))
	for _, r := range resp.ProcessModuleRecs {
		procRecsByKey[r.RecKey] = r
		if r.ModuleElementID == modLib.ID || r.ModuleElementID == modDet.ID {
			t.Fatalf("CONTRACT_LIB/DETACHED 模块绝不应出现在推荐中: %+v", r)
		}
		if r.BindingSource == models.BindingSourceSoMapMatch {
			t.Fatalf("已停用的 SO_MAP_MATCH 不应出现在推荐结果中: %+v", r)
		}
	}

	// 1. 通道 1 HIGH: apOrder <-> modOrder (ARTIFACT_MATCH HIGH)
	rOrder, ok := procRecsByKey[recKeyProc(apOrder.ID, modOrder.ID)]
	if !ok || rOrder.BindingSource != models.BindingSourceArtifactMatch || rOrder.Confidence != models.BindingConfidenceHigh {
		t.Fatalf("期望 apOrder<->modOrder 命中 ARTIFACT_MATCH HIGH，实际: %+v ok=%v", rOrder, ok)
	}
	// 通道 1 多模块重名降级 MEDIUM: apDup <-> modRoot & modDup2
	rDup1, ok1 := procRecsByKey[recKeyProc(apDup.ID, modRoot.ID)]
	rDup2, ok2 := procRecsByKey[recKeyProc(apDup.ID, modDup2.ID)]
	if !ok1 || !ok2 || rDup1.Confidence != models.BindingConfidenceMedium || rDup2.Confidence != models.BindingConfidenceMedium {
		t.Fatalf("同产物命中多模块期望降级 MEDIUM，实际: r1=%+v r2=%+v", rDup1, rDup2)
	}

	// 2. 通道 2 已停用: 进程加载 libcommon_auth.so & libcommon_metrics.so 不应推荐绑定对应模块
	if rSo1, okSo1 := procRecsByKey[recKeyProc(apOrder.ID, modCommonAuth.ID)]; okSo1 {
		t.Fatalf("加载的 .so 依赖库不应推荐绑定模块 modCommonAuth，实际: %+v", rSo1)
	}
	if rSo2, okSo2 := procRecsByKey[recKeyProc(apOrder.ID, modCommonMetrics.ID)]; okSo2 {
		t.Fatalf("加载的 .so 依赖库不应推荐绑定模块 modCommonMetrics，实际: %+v", rSo2)
	}

	// 3. 通道 3 最长前缀 HIGH: svcUnclaimed -> modOrder + 反向补充 apProtoOnly <-> modOrder
	if len(resp.ServiceClaimRecs) != 1 || resp.ServiceClaimRecs[0].ModuleElementID != modOrder.ID ||
		resp.ServiceClaimRecs[0].BindingSource != models.BindingSourceProtoInferred || resp.ServiceClaimRecs[0].Confidence != models.BindingConfidenceHigh {
		t.Fatalf("期望通道 3 服务认领最深前缀命中 modOrder HIGH，实际: %+v", resp.ServiceClaimRecs)
	}
	rProtoRev, okRev := procRecsByKey[recKeyProc(apProtoOnly.ID, modOrder.ID)]
	if !okRev || rProtoRev.BindingSource != models.BindingSourceProtoInferred || rProtoRev.Confidence != models.BindingConfidenceHigh {
		t.Fatalf("期望通道 3 反向补充 apProtoOnly<->modOrder (PROTO_INFERRED HIGH)，实际: %+v ok=%v", rProtoRev, okRev)
	}

	// 4. 红线校验：BuildBindingRecommendations 严禁静默落库
	var bindCnt, claimedCnt int64
	db.Model(&models.ModuleProcessBinding{}).Count(&bindCnt)
	db.Model(&models.ModuleService{}).Where("module_element_id IS NOT NULL").Count(&claimedCnt)
	if bindCnt != 0 || claimedCnt != 0 {
		t.Fatalf("推荐计算严禁静默落库: bindings=%d claimed=%d", bindCnt, claimedCnt)
	}
}

func TestBindingRecommendations_Channel3ReadsMaterializedOwner_IgnoresFallbackAndCopy_ADR38(t *testing.T) {
	db := testutil.SetupContractDB(t)
	prod := models.PlatformArchElement{Identifier: "BR_ADR38_PROD", NameCn: "推荐产品", NameEn: "BR_ADR38_PROD", Type: models.ArchElemTypeProduct}
	mustCreate(t, db, &prod)
	sub := seedTestSubsystem(t, db, prod.ID, "BR_ADR38_SUB", "推荐子系统", nil, nil)
	mod := models.PlatformArchElement{Identifier: "BR_ADR38_MOD", NameCn: "目标模块", NameEn: "BR_ADR38_MOD", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(sub.ID)}
	mustCreate(t, db, &mod)

	pid := prod.ID
	verPool := testutil.EnsureDefaultVersion(t, db, pid)
	subID := sub.ID
	gr := models.GitRepo{ProductID: &pid, VersionID: verPool.ID, SubsystemElementID: &subID, Name: "br-repo", Provider: models.GitProviderGitLab, RepoURL: "https://git.example.com/br.git", PlatformRepoID: 6501, SourceMode: models.GitSourceModePlatformShared, SyncEnabled: true}
	mustCreate(t, db, &gr)
	bun := models.GitProtoBundle{ProductID: pid, VersionID: verPool.ID, GitRepoID: gr.ID, BundleName: "b1", TargetSchemaName: "br-s1"}
	mustCreate(t, db, &bun)

	// 1. 子系统回退 (MATCHED_SUBSYSTEM_FALLBACK) 严禁进入通道 3
	mustCreate(t, db, &models.ProtoFile{
		GitRepoID: gr.ID, BundleID: bun.ID, TargetSchemaName: "br-s1",
		FilePath: "fb/fb.proto", OwnerElementID: nil, OwnerSubsystemElementID: &subID,
		OwnerMatchStatus: models.OwnerMatchStatusMatchedSubsystemFallback,
	})
	// 2. 外部副本 (is_external_copy=true) 即使有遗留字段也严禁进入通道 3
	modID := mod.ID
	mustCreate(t, db, &models.ProtoFile{
		GitRepoID: gr.ID, BundleID: bun.ID, TargetSchemaName: "br-s1",
		FilePath: "copy/copy.proto", IsExternalCopy: true, OwnerElementID: &modID,
		OwnerMatchStatus: models.OwnerMatchStatusExternalCopy,
	})

	sc := models.ProtoSchema{ProductID: pid, VersionID: verPool.ID, Name: "br-s1", Version: 1, GitRepoID: &gr.ID, SourceBundleID: &bun.ID, SourceType: models.ProtoSourceGitPipeline, FileName: "br.pb", FileSize: 32, DescriptorBytes: []byte{1}, IsActive: true}
	mustCreate(t, db, &sc)
	mustCreate(t, db, &models.ProtoOperation{ProductID: pid, VersionID: verPool.ID, SchemaID: sc.ID, ProtoFile: "fb/fb.proto", ProtoPackage: "fb.v1", ProtoService: "FallbackOnlySvc", ServiceName: "fb.v1.FallbackOnlySvc", Operation: "Op", IsActive: true})
	mustCreate(t, db, &models.ProtoOperation{ProductID: pid, VersionID: verPool.ID, SchemaID: sc.ID, ProtoFile: "copy/copy.proto", ProtoPackage: "copy.v1", ProtoService: "CopyOnlySvc", ServiceName: "copy.v1.CopyOnlySvc", Operation: "Op", IsActive: true})
	mustCreate(t, db, &models.ModuleService{ProductID: pid, ServiceName: "FallbackOnlySvc-Main", Source: models.ServiceSourceCSGDiscovered})
	mustCreate(t, db, &models.ModuleService{ProductID: pid, ServiceName: "CopyOnlySvc-Main", Source: models.ServiceSourceCSGDiscovered})

	resp, err := BuildBindingRecommendations(context.Background(), db, BindingRecommendationQuery{ProductID: pid})
	if err != nil {
		t.Fatalf("BuildBindingRecommendations failed: %v", err)
	}
	if len(resp.ServiceClaimRecs) != 0 {
		t.Fatalf("expected 0 service claim recs for MATCHED_SUBSYSTEM_FALLBACK & EXTERNAL_COPY, got %+v", resp.ServiceClaimRecs)
	}
}

func TestBindingRecommendations_OnlyMine_Confirm_Ignore_And_Inbox(t *testing.T) {
	db := testutil.SetupContractDB(t)
	mkUser := func(name string) *models.User {
		u := &models.User{Username: name, Name: name, Email: name + "@example.com", Password: "x", Roles: datatypes.JSON(`["developer"]`)}
		mustCreate(t, db, u)
		return u
	}
	ownerMine := mkUser("m56_owner_mine")
	ownerDev := mkUser("m56_dev_mine")
	ownerOther := mkUser("m56_owner_other")

	prod := models.PlatformArchElement{Identifier: "M56_MINE_PROD", NameCn: "M56过滤产品", NameEn: "M56_MINE_PROD", Type: models.ArchElemTypeProduct}
	mustCreate(t, db, &prod)
	subMine := seedTestSubsystem(t, db, prod.ID, "SUB_MINE", "我的子系统", &ownerMine.ID, nil)
	subOther := seedTestSubsystem(t, db, prod.ID, "SUB_OTHER", "他人子系统", &ownerOther.ID, nil)

	modMine := models.PlatformArchElement{
		Identifier: "MOD_MINE", NameCn: "我的模块", NameEn: "MOD_MINE",
		Type: models.ArchElemTypeModule, ParentID: models.UintPtr(subMine.ID),
		Artifacts: "svc-mine", RelatedDevelopers: datatypes.JSON("[2]"),
	}
	modDev := models.PlatformArchElement{
		Identifier: "MOD_DEV", NameCn: "协作模块", NameEn: "MOD_DEV",
		Type: models.ArchElemTypeModule, ParentID: models.UintPtr(subOther.ID),
		Artifacts: "svc-dev", RelatedDevelopers: datatypes.JSON("[2]"),
	}
	// 改为实际 ownerDev.ID
	devJSON := jsonMarshalUintSlice([]uint{ownerDev.ID})
	modDev.RelatedDevelopers = devJSON
	modOther := models.PlatformArchElement{
		Identifier: "MOD_OTHER", NameCn: "他人模块", NameEn: "MOD_OTHER",
		Type: models.ArchElemTypeModule, ParentID: models.UintPtr(subOther.ID),
		Artifacts: "svc-other",
	}
	mustCreate(t, db, &modMine)
	mustCreate(t, db, &modDev)
	mustCreate(t, db, &modOther)

	// 同时构造一条 DETACHED Profile 验证 BuildArchInbox detached_profiles
	mustCreate(t, db, &models.ArchProfile{
		ProductID: prod.ID, ArchElementID: 999999, ElementType: models.ArchElemTypeModule,
		Status: models.ArchProfileStatusDetached, DetachedReason: models.DetachedReasonElementDeleted,
		CachedIdentifier: "MOD_GHOST", CachedName: "幽灵模块",
	})

	apMine := models.ArchProcess{ProductID: prod.ID, Code: "svc-mine", Name: "MineProc", Lifecycle: models.ArchProcLifecycleConfirmed}
	apDev := models.ArchProcess{ProductID: prod.ID, Code: "svc-dev", Name: "DevProc", Lifecycle: models.ArchProcLifecycleConfirmed}
	apOther := models.ArchProcess{ProductID: prod.ID, Code: "svc-other", Name: "OtherProc", Lifecycle: models.ArchProcLifecycleConfirmed}
	mustCreate(t, db, &apMine)
	mustCreate(t, db, &apDev)
	mustCreate(t, db, &apOther)

	// 1. only_mine 分别按祖先 owner_id 与 related_developers 精确过滤
	resMine, err := BuildBindingRecommendations(context.Background(), db, BindingRecommendationQuery{
		ProductID: prod.ID, UserID: ownerMine.ID, OnlyMine: true,
	})
	if err != nil {
		t.Fatalf("only_mine query failed: %v", err)
	}
	if len(resMine.ProcessModuleRecs) != 1 || resMine.ProcessModuleRecs[0].ModuleElementID != modMine.ID {
		t.Fatalf("ownerMine only_mine 期望仅 1 项 MOD_MINE，实际: %+v", resMine.ProcessModuleRecs)
	}

	resDev, err := BuildBindingRecommendations(context.Background(), db, BindingRecommendationQuery{
		ProductID: prod.ID, UserID: ownerDev.ID, OnlyMine: true,
	})
	if err != nil {
		t.Fatalf("ownerDev only_mine query failed: %v", err)
	}
	if len(resDev.ProcessModuleRecs) != 1 || resDev.ProcessModuleRecs[0].ModuleElementID != modDev.ID {
		t.Fatalf("related_developers only_mine 期望命中 MOD_DEV，实际: %+v", resDev.ProcessModuleRecs)
	}

	// 2. BuildArchInbox 集成返回 detached_profiles 与 binding_recommendations
	inbox, err := BuildArchInbox(context.Background(), db, InboxQuery{
		ProductID: prod.ID, UserID: ownerMine.ID, OnlyMine: true,
	})
	if err != nil {
		t.Fatalf("BuildArchInbox(only_mine) failed: %v", err)
	}
	if inbox.Summary.DetachedCount != 1 || len(inbox.DetachedProfiles) != 1 ||
		inbox.Summary.RecommendationCount != 1 || inbox.BindingRecommendations == nil || len(inbox.BindingRecommendations.ProcessModuleRecs) != 1 {
		t.Fatalf("收件箱推荐与 DETACHED 汇总不符预期: summary=%+v detached=%+v recs=%+v", inbox.Summary, inbox.DetachedProfiles, inbox.BindingRecommendations)
	}

	// 3. Ignore 持久化隐藏
	recKey := resDev.ProcessModuleRecs[0].RecKey
	if _, err := IgnoreBindingRecommendations(db, prod.ID, []string{recKey}, ownerDev.ID); err != nil {
		t.Fatalf("IgnoreBindingRecommendations failed: %v", err)
	}
	resAfterIgnore, err := BuildBindingRecommendations(context.Background(), db, BindingRecommendationQuery{
		ProductID: prod.ID, UserID: ownerDev.ID, OnlyMine: true,
	})
	if err != nil || len(resAfterIgnore.ProcessModuleRecs) != 0 || resAfterIgnore.IgnoredCount != 1 {
		t.Fatalf("忽略后期望 0 条有效推荐且 ignored=1，实际: %+v err=%v", resAfterIgnore, err)
	}

	// 4. Confirm 批量确认写入绑定并在后续推荐中自动消失
	cRes, err := ConfirmBindingRecommendations(context.Background(), db, prod.ID, Operator{UserID: ownerMine.ID}, []ConfirmRecommendationItem{
		{
			Kind:            RecKindProcessModule,
			ModuleElementID: modMine.ID,
			ArchProcessID:   apMine.ID,
			BindingSource:   models.BindingSourceArtifactMatch,
			Confidence:      models.BindingConfidenceHigh,
		},
	})
	if err != nil || cRes.ConfirmedBindingCount != 1 {
		t.Fatalf("ConfirmBindingRecommendations failed: res=%+v err=%v", cRes, err)
	}
	resAfterConfirm, _ := BuildBindingRecommendations(context.Background(), db, BindingRecommendationQuery{
		ProductID: prod.ID, UserID: ownerMine.ID, OnlyMine: true,
	})
	if len(resAfterConfirm.ProcessModuleRecs) != 0 {
		t.Fatalf("已确认绑定不应重复出现在推荐列表，实际: %+v", resAfterConfirm.ProcessModuleRecs)
	}
}

func recKeyProc(apID uint64, modID uint) string {
	return "proc:" + uint64ToStr(apID) + ":mod:" + uint64ToStr(uint64(modID))
}

func uint64ToStr(v uint64) string {
	if v == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return string(buf[i:])
}

func jsonMarshalUintSlice(vals []uint) datatypes.JSON {
	b := []byte("[")
	for i, v := range vals {
		if i > 0 {
			b = append(b, ',')
		}
		b = append(b, uint64ToStr(uint64(v))...)
	}
	b = append(b, ']')
	return datatypes.JSON(b)
}

func TestAutoConvergeBindings_UniqueHighConf_ConflictFallback_AndDeleteIgnoreLock(t *testing.T) {
	db := testutil.SetupContractDB(t)
	ctx := context.Background()

	prod := models.PlatformArchElement{Identifier: "M65_BIND_PROD", NameCn: "M65自动绑定产品", NameEn: "M65_BIND_PROD", Type: models.ArchElemTypeProduct}
	mustCreate(t, db, &prod)
	sub := seedTestSubsystem(t, db, prod.ID, "M65_BIND_SUB", "M65子系统", nil, nil)

	repoConfID := uint(6502)
	modHigh := models.PlatformArchElement{
		Identifier: "MOD_HIGH", NameCn: "高置信唯一模块", NameEn: "MOD_HIGH",
		Type: models.ArchElemTypeModule, ParentID: models.UintPtr(sub.ID),
		Artifacts: "high_svr",
	}
	modConfA := models.PlatformArchElement{
		Identifier: "MOD_CONF_A", NameCn: "冲突模块A", NameEn: "MOD_CONF_A",
		Type: models.ArchElemTypeModule, ParentID: models.UintPtr(sub.ID),
		Artifacts: "conf_svr",
	}
	modConfB := models.PlatformArchElement{
		Identifier: "MOD_CONF_B", NameCn: "冲突模块B", NameEn: "MOD_CONF_B",
		Type: models.ArchElemTypeModule, ParentID: models.UintPtr(sub.ID),
		RepoID: &repoConfID, Subdirectory: "services/conf_b",
	}
	modConfSo := models.PlatformArchElement{
		Identifier: "MOD_CONF_SO", NameCn: "仅SO依赖模块", NameEn: "MOD_CONF_SO",
		Type: models.ArchElemTypeModule, ParentID: models.UintPtr(sub.ID),
		Artifacts: "libconflict.so",
	}
	modLib := models.PlatformArchElement{
		Identifier: "MOD_LIB_IGNORE", NameCn: "接口库", NameEn: "MOD_LIB_IGNORE",
		Type: models.ArchElemTypeModule, ParentID: models.UintPtr(sub.ID),
		Artifacts: "lib_svr",
	}
	mustCreate(t, db, &modHigh)
	mustCreate(t, db, &modConfA)
	mustCreate(t, db, &modConfB)
	mustCreate(t, db, &modConfSo)
	mustCreate(t, db, &modLib)
	mustCreate(t, db, &models.ArchProfile{
		ProductID: prod.ID, ArchElementID: modLib.ID, ElementType: models.ArchElemTypeModule,
		ModuleKind: models.ModuleKindContractLib, Status: models.ArchProfileStatusActive,
	})

	agent := models.Agent{ProductID: prod.ID, Name: "m65-bind-ag", Endpoint: "127.0.0.1:18651", Scope: models.ScopeShared, Status: models.AgentStatusOnline}
	mustCreate(t, db, &agent)

	apHigh := models.ArchProcess{ProductID: prod.ID, Code: "high_svr", Name: "HighProc", Lifecycle: models.ArchProcLifecycleConfirmed}
	apConf := models.ArchProcess{ProductID: prod.ID, Code: "conf_svr", Name: "ConfProc", Lifecycle: models.ArchProcLifecycleConfirmed}
	apLib := models.ArchProcess{ProductID: prod.ID, Code: "lib_svr", Name: "LibProc", Lifecycle: models.ArchProcLifecycleConfirmed}
	mustCreate(t, db, &apHigh)
	mustCreate(t, db, &apConf)
	mustCreate(t, db, &apLib)

	// high_svr 加载 libconflict.so (命中 modConfSo 产物) 不应造成冲突，仍唯一自动绑定 modHigh
	mustCreate(t, db, &models.Process{
		AgentID: agent.ID, ArchProcessID: apHigh.ID,
		ObservedExePath:    "/opt/bin/high_svr",
		ObservedLoadedLibs: datatypes.JSON(`["/opt/lib/libconflict.so"]`),
	})

	// conf_svr 在通道 1 命中 modConfA (HIGH)，又在通道 3 PROTO_INFERRED 命中 modConfB (HIGH) -> 跨通道冲突应跳过
	pConf := models.Process{
		AgentID: agent.ID, ArchProcessID: apConf.ID,
		ObservedExePath: "/opt/bin/conf_svr",
	}
	mustCreate(t, db, &pConf)
	verPool := testutil.EnsureDefaultVersion(t, db, prod.ID)
	grConf := models.GitRepo{
		ProductID: &prod.ID, VersionID: verPool.ID, PlatformRepoID: uint64(repoConfID), Name: "m65-conf-repo",
		RepoURL: "file:///tmp/m65-conf-repo", DefaultBranch: "main",
	}
	mustCreate(t, db, &grConf)
	bunConf := models.GitProtoBundle{ProductID: prod.ID, VersionID: verPool.ID, GitRepoID: grConf.ID, BundleName: "conf_bundle", TargetSchemaName: "conf_bundle", SubdirPath: "."}
	mustCreate(t, db, &bunConf)
	mustCreate(t, db, &models.ProtoFile{
		GitRepoID: grConf.ID, BundleID: bunConf.ID, TargetSchemaName: "conf_bundle",
		FilePath: "services/conf_b/conf.proto", RepoFilePath: "services/conf_b/conf.proto", CleanRelPath: "services/conf_b/conf.proto",
		OwnerElementID: models.UintPtr(modConfB.ID), OwnerSubsystemElementID: models.UintPtr(sub.ID),
		OwnerMatchStatus: models.OwnerMatchStatusMatchedExact, OwnerMatchedSubdir: "services/conf_b",
	})
	scConf := models.ProtoSchema{
		ProductID: prod.ID, VersionID: verPool.ID, Name: "conf_bundle", Version: 1, GitRepoID: &grConf.ID,
		SourceType: models.ProtoSourceGitPipeline, FileName: "conf.pb", FileSHA256: "conf", FileSize: 16,
		DescriptorBytes: []byte{1}, IsActive: true,
	}
	mustCreate(t, db, &scConf)
	mustCreate(t, db, &models.ProtoOperation{
		ProductID: prod.ID, VersionID: verPool.ID, SchemaID: scConf.ID, ProtoFile: "services/conf_b/conf.proto",
		ProtoPackage: "conf.v1", ProtoService: "ConfConflictService",
		ServiceName: "conf.v1.ConfConflictService", Operation: "Ping", IsActive: true,
	})
	svcConf := models.ModuleService{
		ProductID: prod.ID, ModuleElementID: nil, ServiceName: "ConfConflictService-Main", Source: models.ServiceSourceCSGDiscovered,
	}
	mustCreate(t, db, &svcConf)
	mustCreate(t, db, &models.ServicePlacement{ModuleServiceID: svcConf.ID, ProcessID: pConf.ID, Status: models.PlacementStatusActive})

	// 1. 开关关闭时不自动绑定
	mustCreate(t, db, &models.ProtoGovernanceConfig{
		ProductID:    prod.ID,
		VersionID:    verPool.ID,
		Revision:     1,
		ConfigSHA256: "sha-off",
		IsActive:     true,
		ConfigJSON:   datatypes.JSON(`{"version":"v2","global":{"ownership_attribution":{"auto_bind_process_high_conf":false}}}`),
	})
	offRes, err := AutoConvergeHighConfProcessBindings(ctx, db, prod.ID, 1)
	if err != nil || offRes.CreatedCount != 0 {
		t.Fatalf("expected 0 bindings when auto_bind_process_high_conf=false, got res=%+v err=%v", offRes, err)
	}

	// 2. 开关开启：apHigh 唯一 HIGH 自动绑定，apConf 跨通道冲突拦截，modLib 忽略
	db.Model(&models.ProtoGovernanceConfig{}).Where("product_id = ? AND revision = 1", prod.ID).Update("is_active", false)
	mustCreate(t, db, &models.ProtoGovernanceConfig{
		ProductID:    prod.ID,
		VersionID:    verPool.ID,
		Revision:     2,
		ConfigSHA256: "sha-on",
		IsActive:     true,
		ConfigJSON:   datatypes.JSON(`{"version":"v2","global":{"ownership_attribution":{"auto_bind_process_high_conf":true}}}`),
	})

	onRes, err := AutoConvergeHighConfProcessBindings(ctx, db, prod.ID, 1)
	if err != nil {
		t.Fatalf("AutoConvergeHighConfProcessBindings failed: %v", err)
	}
	if onRes.CreatedCount != 1 || onRes.SkippedConflictCount != 1 {
		t.Fatalf("expected CreatedCount=1 and SkippedConflictCount=1, got %+v", onRes)
	}
	if onRes.CreatedBindings[0].ModuleElementID != modHigh.ID || onRes.CreatedBindings[0].ArchProcessID != apHigh.ID {
		t.Fatalf("unexpected bound pair: %+v", onRes.CreatedBindings[0])
	}

	// 3. 人工 DeleteModuleProcessBinding 自动将推荐键写入 ignored_binding_recs，再次收敛零重绑
	if _, delErr := DeleteModuleProcessBinding(db, prod.ID, onRes.CreatedBindings[0].ID, Operator{UserID: 1, IsAdmin: true}); delErr != nil {
		t.Fatalf("DeleteModuleProcessBinding failed: %v", delErr)
	}
	reRes, err := AutoConvergeHighConfProcessBindings(ctx, db, prod.ID, 1)
	if err != nil {
		t.Fatalf("re-converge failed: %v", err)
	}
	if reRes.CreatedCount != 0 || reRes.SkippedIgnoredCount < 1 {
		t.Fatalf("expected deleted binding locked in ignored_binding_recs (Created=0, SkippedIgnored>=1), got %+v", reRes)
	}
}

func TestBuildProcessSupplyHints_IgnoresLoadedSoLibs(t *testing.T) {
	db := testutil.SetupContractDB(t)
	ctx := context.Background()

	prod := models.PlatformArchElement{Identifier: "SUPPLY_NO_SO_PROD", NameCn: "供给线索去SO产品", NameEn: "SUPPLY_NO_SO_PROD", Type: models.ArchElemTypeProduct}
	mustCreate(t, db, &prod)
	sub := seedTestSubsystem(t, db, prod.ID, "SUPPLY_NO_SO_SUB", "子系统", nil, nil)

	repoClient := uint(7101)
	repoDep := uint(7102)
	modClient := models.PlatformArchElement{
		Identifier: "MOD_CLIENT_HOST", NameCn: "客户端宿主模块", NameEn: "MOD_CLIENT_HOST",
		Type: models.ArchElemTypeModule, ParentID: models.UintPtr(sub.ID),
		RepoID: &repoClient, Artifacts: "client_svr",
	}
	modDep := models.PlatformArchElement{
		Identifier: "MOD_DEP_SDK", NameCn: "下游依赖SDK模块", NameEn: "MOD_DEP_SDK",
		Type: models.ArchElemTypeModule, ParentID: models.UintPtr(sub.ID),
		RepoID: &repoDep, Artifacts: "libdep_sdk.so",
	}
	mustCreate(t, db, &modClient)
	mustCreate(t, db, &modDep)

	agent := models.Agent{ProductID: prod.ID, Name: "supply-no-so-ag", Endpoint: "127.0.0.1:18710", Scope: models.ScopeShared, Status: models.AgentStatusOnline}
	mustCreate(t, db, &agent)

	apClient := models.ArchProcess{ProductID: prod.ID, Code: "client_svr", Name: "ClientProc", Lifecycle: models.ArchProcLifecycleConfirmed}
	apPureLib := models.ArchProcess{ProductID: prod.ID, Code: "unknown_consumer", Name: "UnknownConsumer", Lifecycle: models.ArchProcLifecycleConfirmed}
	mustCreate(t, db, &apClient)
	mustCreate(t, db, &apPureLib)

	mustCreate(t, db, &models.Process{
		AgentID: agent.ID, ArchProcessID: apClient.ID,
		ObservedExePath:    "/opt/bin/client_svr",
		ObservedLoadedLibs: datatypes.JSON(`["/opt/lib/libdep_sdk.so"]`),
	})
	mustCreate(t, db, &models.Process{
		AgentID: agent.ID, ArchProcessID: apPureLib.ID,
		ObservedExePath:    "/opt/bin/unknown_consumer",
		ObservedLoadedLibs: datatypes.JSON(`["/opt/lib/libdep_sdk.so"]`),
	})

	hints, err := BuildProcessSupplyHints(ctx, db, prod.ID, []uint64{apClient.ID, apPureLib.ID})
	if err != nil {
		t.Fatalf("BuildProcessSupplyHints failed: %v", err)
	}

	hClient, ok := hints[apClient.ID]
	if !ok || len(hClient.ConfidentModuleIDs) != 1 || hClient.ConfidentModuleIDs[0] != modClient.ID {
		t.Fatalf("期望 apClient 仅命中自身可执行产物模块 modClient(%d)，不应包含依赖 .so 模块 modDep(%d)，实际: %+v ok=%v", modClient.ID, modDep.ID, hClient, ok)
	}
	if hPure, exists := hints[apPureLib.ID]; exists {
		t.Fatalf("期望仅加载依赖 .so 的 apPureLib 不产出任何供给线索，实际: %+v", hPure)
	}
}

package dashboard

import (
	"context"
	"testing"
	"time"

	"code-contract/internal/testutil"
	"code-contract/models"
	"gorm.io/datatypes"
)

func TestGetOverview_ShortNameClaimRatioAndSubsystemNoDoubleCount_G13(t *testing.T) {
	db := testutil.SetupContractDB(t)

	prod := models.PlatformArchElement{Identifier: "PROD_OV_G13", NameCn: "支付大盘产品", NameEn: "PROD_OV_G13", Type: models.ArchElemTypeProduct}
	if err := db.Create(&prod).Error; err != nil {
		t.Fatalf("create prod: %v", err)
	}
	sub := models.PlatformArchElement{Identifier: "SUB_OV_G13", NameCn: "支付大盘子系统", NameEn: "SUB_OV_G13", Type: models.ArchElemTypeSubsystem, ParentID: models.UintPtr(prod.ID)}
	if err := db.Create(&sub).Error; err != nil {
		t.Fatalf("create sub: %v", err)
	}
	fg := models.PlatformArchElement{Identifier: "FG_OV_G13", NameCn: "功能组", NameEn: "FG_OV_G13", Type: models.ArchElemTypeGroup, ParentID: models.UintPtr(sub.ID)}
	if err := db.Create(&fg).Error; err != nil {
		t.Fatalf("create fg: %v", err)
	}

	modLib := models.PlatformArchElement{Identifier: "MOD_LIB_OV", NameCn: "契约库", NameEn: "MOD_LIB_OV", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(fg.ID)}
	modOrder := models.PlatformArchElement{Identifier: "MOD_ORD_OV", NameCn: "订单模块", NameEn: "MOD_ORD_OV", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(fg.ID)}
	modPayA := models.PlatformArchElement{Identifier: "MOD_PAYA_OV", NameCn: "支付A模块", NameEn: "MOD_PAYA_OV", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(fg.ID)}
	modPayB := models.PlatformArchElement{Identifier: "MOD_PAYB_OV", NameCn: "支付B模块", NameEn: "MOD_PAYB_OV", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(fg.ID)}
	_ = db.Create(&modLib).Error
	_ = db.Create(&modOrder).Error
	_ = db.Create(&modPayA).Error
	_ = db.Create(&modPayB).Error
	if prof, err := models.EnsureArchProfile(db, prod.ID, modLib, 1); err == nil {
		_ = db.Model(prof).Update("module_kind", models.ModuleKindContractLib).Error
	}
	_, _ = models.EnsureArchProfile(db, prod.ID, modOrder, 1)
	_, _ = models.EnsureArchProfile(db, prod.ID, modPayA, 1)
	_, _ = models.EnsureArchProfile(db, prod.ID, modPayB, 1)

	verPool := testutil.EnsureDefaultVersion(t, db, prod.ID)
	schema := models.ProtoSchema{
		ProductID:       prod.ID,
		VersionID:       verPool.ID,
		Name:            "ov_g13_pb",
		Version:         1,
		Category:        models.ProtoCategoryBusiness,
		FileName:        "ov.pb",
		FileSize:        64,
		DescriptorBytes: []byte{0x0a, 0x00},
		IsActive:        true,
	}
	_ = db.Create(&schema).Error
	_ = db.Create(&models.ProtoOperation{ProductID: prod.ID, VersionID: verPool.ID, SchemaID: schema.ID, ServiceName: "demo.order.OrderService", ProtoPackage: "demo.order", ProtoService: "OrderService", Operation: "Create", IsActive: true}).Error
	_ = db.Create(&models.ProtoOperation{ProductID: prod.ID, VersionID: verPool.ID, SchemaID: schema.ID, ServiceName: "demo.payment.PaymentService", ProtoPackage: "demo.payment", ProtoService: "PaymentService", Operation: "Pay", IsActive: true}).Error

	contract := models.ServiceContract{ProductID: prod.ID, ServiceName: "demo.payment.PaymentService", DefinerElementID: modLib.ID, ProvideMode: models.ContractProvideModeMultiImpl}
	_ = db.Create(&contract).Error

	// 独占短名通过 ProtoServiceName 映射 demo.order.OrderService
	_ = db.Create(&models.ModuleService{
		ProductID:        prod.ID,
		ModuleElementID:  models.UintPtr(modOrder.ID),
		ServiceName:      "OrderService-OrderService",
		ProtoServiceName: "demo.order.OrderService",
		DiffIgnorePaths:  datatypes.JSON("[]"),
	}).Error
	// 多实现短名通过 Contract + ProtoServiceName 映射 demo.payment.PaymentService
	_ = db.Create(&models.ModuleService{
		ProductID:           prod.ID,
		ModuleElementID:     models.UintPtr(modPayA.ID),
		ContractID:          &contract.ID,
		ServiceName:         "PaymentService-Alipay",
		ProtoServiceName:    "demo.payment.PaymentService",
		ImplKey:             "Alipay",
		IsCustomServiceName: true,
		DiffIgnorePaths:     datatypes.JSON("[]"),
	}).Error
	_ = db.Create(&models.ModuleService{
		ProductID:           prod.ID,
		ModuleElementID:     models.UintPtr(modPayB.ID),
		ContractID:          &contract.ID,
		ServiceName:         "PaymentService-WeChat",
		ProtoServiceName:    "demo.payment.PaymentService",
		ImplKey:             "WeChat",
		IsCustomServiceName: true,
		DiffIgnorePaths:     datatypes.JSON("[]"),
	}).Error

	// 1. 全局视角：2 个 .pb 均应视为已认领（100% 认领率、AssetSubScore == 30、OrphanServices == 0）
	globalOV, err := GetOverviewForProduct(context.Background(), db, prod.ID, nil)
	if err != nil {
		t.Fatalf("GetOverview(global) failed: %v", err)
	}
	if globalOV.ContractAssets.TotalActiveServices != 2 ||
		globalOV.ContractAssets.ClaimedServices != 2 ||
		globalOV.ContractAssets.OrphanServices != 0 ||
		globalOV.ContractAssets.ClaimedRatio != 1.0 ||
		globalOV.HealthScore.AssetSubScore != 30 {
		t.Fatalf("global overview assets mismatch: assets=%+v score=%+v", globalOV.ContractAssets, globalOV.HealthScore)
	}

	// 2. 子系统视角：OrderService 与 PaymentService 按规范服务名去重后计数应为 2（严禁双计为 3）
	subID := uint64(sub.ID)
	subOV, err := GetOverviewForProduct(context.Background(), db, prod.ID, &subID)
	if err != nil {
		t.Fatalf("GetOverview(subsystem) failed: %v", err)
	}
	if subOV.ContractAssets.ClaimedServices != 2 {
		t.Fatalf("subsystem ClaimedServices expected 2 (deduped by canonical proto/contract name), got %d", subOV.ContractAssets.ClaimedServices)
	}
}

func TestGetOverview_RemediationConvergence_ProductIsolation_AndUnchangedHealthScore(t *testing.T) {
	db := testutil.SetupContractDB(t)
	treeA, err := models.SeedTestProductTree(db, "DASH_REM_A", nil)
	if err != nil {
		t.Fatalf("SeedTestProductTree A 失败: %v", err)
	}
	treeB, err := models.SeedTestProductTree(db, "DASH_REM_B", nil)
	if err != nil {
		t.Fatalf("SeedTestProductTree B 失败: %v", err)
	}
	pidA, subA := treeA.Product.ID, treeA.Subsystem.ID
	pidB, subB := treeB.Product.ID, treeB.Subsystem.ID
	verA := testutil.EnsureDefaultVersion(t, db, pidA)
	verB := testutil.EnsureDefaultVersion(t, db, pidB)

	repoA1 := models.GitRepo{
		ProductID: &pidA, VersionID: verA.ID, SubsystemElementID: &subA, PlatformRepoID: 8001,
		Name: "rem-svc-a1", RepoURL: "https://git.example.internal/a/1.git",
	}
	repoA2 := models.GitRepo{
		ProductID: &pidA, VersionID: verA.ID, SubsystemElementID: &subA, PlatformRepoID: 8002,
		Name: "rem-svc-a2", RepoURL: "https://git.example.internal/a/2.git",
	}
	repoB1 := models.GitRepo{
		ProductID: &pidB, VersionID: verB.ID, SubsystemElementID: &subB, PlatformRepoID: 8003,
		Name: "rem-svc-b1", RepoURL: "https://git.example.internal/b/1.git",
	}
	db.Create(&repoA1)
	db.Create(&repoA2)
	db.Create(&repoB1)

	now := time.Now().UTC()
	exp := now.Add(14 * 24 * time.Hour)

	// repoA1: 已被替代 v1 + 已核销 v2 (2/2 核销)
	db.Create(&models.RemediationPlan{
		ProductID: pidA, VersionID: verA.ID, SubsystemElementID: &subA, PlanID: "remp_dash_a1_v1", GitRepoID: repoA1.ID,
		RepoName: "rem-svc-a1", PlanVersion: 1, Wave: "WAVE_1", Status: models.RemediationStatusSuperseded,
		L1Count: 5, ApprovedAutoFixCount: 5, VerifiedCount: 0, GeneratedAt: now, ExpiresAt: exp,
	})
	db.Create(&models.RemediationPlan{
		ProductID: pidA, VersionID: verA.ID, SubsystemElementID: &subA, PlanID: "remp_dash_a1_v2", GitRepoID: repoA1.ID,
		RepoName: "rem-svc-a1", PlanVersion: 2, Wave: "WAVE_1", Status: models.RemediationStatusVerified,
		L1Count: 2, ApprovedAutoFixCount: 2, VerifiedCount: 2, GeneratedAt: now, ExpiresAt: exp,
	})
	// repoA2: 已批准待合入 (2 项待核销)
	db.Create(&models.RemediationPlan{
		ProductID: pidA, VersionID: verA.ID, SubsystemElementID: &subA, PlanID: "remp_dash_a2_v1", GitRepoID: repoA2.ID,
		RepoName: "rem-svc-a2", PlanVersion: 1, Wave: "WAVE_1", Status: models.RemediationStatusApproved,
		L1Count: 2, ApprovedAutoFixCount: 2, VerifiedCount: 0, GeneratedAt: now, ExpiresAt: exp,
	})
	// repoB1: 另一产品待审阅（不得混入产品 A）
	db.Create(&models.RemediationPlan{
		ProductID: pidB, VersionID: verB.ID, SubsystemElementID: &subB, PlanID: "remp_dash_b1_v1", GitRepoID: repoB1.ID,
		RepoName: "rem-svc-b1", PlanVersion: 1, Wave: "WAVE_1", Status: models.RemediationStatusDraft,
		L1Count: 4, ApprovedAutoFixCount: 0, VerifiedCount: 0, GeneratedAt: now, ExpiresAt: exp,
	})

	ovA, err := GetOverviewForProduct(context.Background(), db, pidA, nil)
	if err != nil {
		t.Fatalf("GetOverviewForProduct A 失败: %v", err)
	}
	rcA := ovA.StaticCompliance.RemediationConvergence
	if rcA == nil {
		t.Fatalf("预期 StaticCompliance.RemediationConvergence 非空")
	}
	if rcA.TotalReposWithPlans != 2 || rcA.VerifiedPlanCount != 1 || rcA.ReadyOrInProgress != 1 ||
		rcA.TotalAutoFixItems != 4 || rcA.VerifiedAutoFixItems != 2 || rcA.ConvergenceRate != 50.0 {
		t.Fatalf("产品 A 收敛率统计异常: %+v", rcA)
	}
	// 主健康分公式 40+30+30 绝不受整改数据干扰
	if ovA.HealthScore.Total != ovA.HealthScore.ArchSubScore+ovA.HealthScore.AssetSubScore+ovA.HealthScore.RegressionSubScore {
		t.Fatalf("主健康分 40+30+30 公式被破坏: %+v", ovA.HealthScore)
	}

	ovB, err := GetOverviewForProduct(context.Background(), db, pidB, nil)
	if err != nil {
		t.Fatalf("GetOverviewForProduct B 失败: %v", err)
	}
	rcB := ovB.StaticCompliance.RemediationConvergence
	if rcB == nil || rcB.TotalReposWithPlans != 1 || rcB.PendingReviewCount != 1 || rcB.ConvergenceRate != 0.0 {
		t.Fatalf("产品 B 收敛率统计异常: %+v", rcB)
	}
}

func TestDashboardOverview_DesignCoverageMetrics_ADR38(t *testing.T) {
	db := testutil.SetupContractDB(t)
	prod := models.PlatformArchElement{Identifier: "DASH_ADR38", NameCn: "大盘产品", NameEn: "DASH_ADR38", Type: models.ArchElemTypeProduct}
	_ = db.Create(&prod).Error
	sub := models.PlatformArchElement{Identifier: "DASH_ADR38_SUB", NameCn: "大盘子系统", NameEn: "DASH_ADR38_SUB", Type: models.ArchElemTypeSubsystem, ParentID: models.UintPtr(prod.ID)}
	_ = db.Create(&sub).Error
	mod := models.PlatformArchElement{Identifier: "DASH_ADR38_MOD", NameCn: "大盘模块", NameEn: "DASH_ADR38_MOD", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(sub.ID)}
	_ = db.Create(&mod).Error

	pid := prod.ID
	verPool := testutil.EnsureDefaultVersion(t, db, pid)
	subID := sub.ID
	modID := mod.ID
	repo := models.GitRepo{ProductID: &pid, VersionID: verPool.ID, SubsystemElementID: &subID, Name: "dash-repo", Provider: models.GitProviderGitLab, RepoURL: "https://git.example.com/dash.git", PlatformRepoID: 6401, SourceMode: models.GitSourceModePlatformShared, SyncEnabled: true}
	_ = db.Create(&repo).Error
	bundle := models.GitProtoBundle{ProductID: pid, VersionID: verPool.ID, GitRepoID: repo.ID, BundleName: "b1", TargetSchemaName: "dash-s1"}
	_ = db.Create(&bundle).Error

	_ = db.Create(&models.ProtoFile{
		GitRepoID: repo.ID, BundleID: bundle.ID, TargetSchemaName: bundle.TargetSchemaName,
		FilePath: "a/a.proto", OwnerElementID: &modID, OwnerSubsystemElementID: &subID, OwnerMatchStatus: models.OwnerMatchStatusMatchedExact,
	}).Error
	_ = db.Create(&models.ProtoFile{
		GitRepoID: repo.ID, BundleID: bundle.ID, TargetSchemaName: bundle.TargetSchemaName,
		FilePath: "b/b.proto", OwnerElementID: nil, OwnerSubsystemElementID: &subID, OwnerMatchStatus: models.OwnerMatchStatusMatchedSubsystemFallback,
	}).Error

	sc := models.ProtoSchema{ProductID: pid, VersionID: verPool.ID, Name: "dash-s1", Version: 1, GitRepoID: &repo.ID, SourceBundleID: &bundle.ID, SourceType: models.ProtoSourceGitPipeline, FileName: "dash.pb", FileSize: 64, DescriptorBytes: []byte{1}, IsActive: true}
	_ = db.Create(&sc).Error
	_ = db.Create(&models.ProtoOperation{ProductID: pid, VersionID: verPool.ID, SchemaID: sc.ID, ProtoFile: "a/a.proto", ServiceName: "a.v1.SvcA", ProtoPackage: "a.v1", ProtoService: "SvcA", Operation: "Op", IsActive: true}).Error
	_ = db.Create(&models.ProtoOperation{ProductID: pid, VersionID: verPool.ID, SchemaID: sc.ID, ProtoFile: "b/b.proto", ServiceName: "b.v1.SvcB", ProtoPackage: "b.v1", ProtoService: "SvcB", Operation: "Op", IsActive: true}).Error

	ov, err := GetOverviewForProduct(context.Background(), db, pid, nil)
	if err != nil {
		t.Fatalf("GetOverviewForProduct failed: %v", err)
	}
	if ov.ContractAssets.TotalActiveServices != 2 ||
		ov.ContractAssets.DesignModuleOwnedServices != 1 ||
		ov.ContractAssets.DesignSubsystemCoveredServices != 2 ||
		ov.ContractAssets.DesignCoverageRatio != 0.5 {
		t.Fatalf("unexpected ADR-38 design coverage metrics: %+v", ov.ContractAssets)
	}
	// 主健康分 40+30+30 公式零破坏
	if ov.HealthScore.Total != ov.HealthScore.ArchSubScore+ov.HealthScore.AssetSubScore+ov.HealthScore.RegressionSubScore {
		t.Fatalf("HealthScore 40+30+30 formula broken: %+v", ov.HealthScore)
	}
}

func TestDashboardOverview_EventChannelSummary_ZeroHealthScoreImpact(t *testing.T) {
	db := testutil.SetupContractDB(t)
	prod := models.PlatformArchElement{Identifier: "DASH_EV_CH", NameCn: "事件通道产品", NameEn: "DASH_EV_CH", Type: models.ArchElemTypeProduct}
	_ = db.Create(&prod).Error
	pid := prod.ID

	b := models.ContractEventBinding{
		ProductID:         pid,
		Topic:             models.DefaultTopicMSCParaEvent,
		CorrelationField:  "actionId",
		CorrelationOffset: 8,
		PayloadSchema:     models.DefaultActionResultSchema,
		Stateful:          true,
		Enabled:           true,
	}
	_ = db.Create(&b).Error
	_ = db.Create(&models.ContractEventRecord{
		OccurredAt:    time.Now().UTC(),
		ProductID:     pid,
		SessionID:     1,
		Topic:         models.DefaultTopicMSCParaEvent,
		Side:          models.EventSidePub,
		PayloadBytes:  make([]byte, 16),
		PayloadSHA256: "sha-dash-1",
		BindingID:     &b.ID,
	}).Error
	_ = db.Create(&models.ContractEventRecord{
		OccurredAt:    time.Now().UTC(),
		ProductID:     pid,
		SessionID:     1,
		Topic:         "CUSTOM_UNATTR_EVENT",
		Side:          models.EventSidePub,
		PayloadBytes:  make([]byte, 16),
		PayloadSHA256: "sha-dash-2",
	}).Error
	_ = db.Create(&models.Agent{
		ProductID:              pid,
		Name:                   "ag-ev-1",
		Endpoint:               "http://127.0.0.1:19991",
		Scope:                  models.ScopeShared,
		Status:                 "ONLINE",
		EventChannelCapability: datatypes.JSON(`{"supported":true,"probe_ready":true,"inject_ready":true}`),
	}).Error
	_ = db.Create(&models.ContractEventInjectionGrant{
		ProductID:       pid,
		AgentID:         1,
		TargetType:      models.GrantTargetGoldenSuite,
		TargetID:        "10",
		PlanFingerprint: "fp-1",
		ExpiresAt:       time.Now().UTC().Add(24 * time.Hour),
	}).Error

	ov, err := GetOverviewForProduct(context.Background(), db, pid, nil)
	if err != nil {
		t.Fatalf("GetOverviewForProduct failed: %v", err)
	}
	if ov.EventChannel == nil {
		t.Fatalf("expected non-nil EventChannel summary")
	}
	if ov.EventChannel.TotalBindings != 1 || ov.EventChannel.EnabledBindings != 1 || ov.EventChannel.StatefulBindings != 1 {
		t.Fatalf("unexpected binding stats: %+v", ov.EventChannel)
	}
	if ov.EventChannel.CapturedEvents7d != 2 || ov.EventChannel.AttributedEvents7d != 1 || ov.EventChannel.UnattributedEvents7d != 1 {
		t.Fatalf("unexpected event 7d stats: %+v", ov.EventChannel)
	}
	if ov.EventChannel.ProbeReadyAgents != 1 || ov.EventChannel.InjectReadyAgents != 1 || ov.EventChannel.ActiveGrants != 1 {
		t.Fatalf("unexpected agent/grant stats: %+v", ov.EventChannel)
	}
	if ov.HealthScore.Total != 100 {
		t.Fatalf("HealthScore must remain untouched (100), got %d", ov.HealthScore.Total)
	}
}

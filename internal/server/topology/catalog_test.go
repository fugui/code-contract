package topology

import (
	"context"
	"strings"
	"testing"
	"time"

	"code-contract/internal/testutil"
	"code-contract/models"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func TestCatalogCorrelate_ExactAuto_HeuristicAndFingerprintSuggestOnly(t *testing.T) {
	db := testutil.SetupContractDB(t)
	_, verPool := testutil.SeedDefaultPool(t, db, "CAT_CORR")
	pid := verPool.ProductID

	// 1. 构造激活态 ProtoSchema 与 ProtoOperation 字典
	schema := models.ProtoSchema{
		ProductID:       pid,
		VersionID:       verPool.ID,
		Name:            "catalog_correlate",
		Version:         1,
		Category:        models.ProtoCategoryBusiness,
		FileName:        "catalog.pb",
		FileSize:        128,
		DescriptorBytes: []byte{0x0a, 0x00},
		IsActive:        true,
		ServiceCount:    7,
	}
	if err := db.Create(&schema).Error; err != nil {
		t.Fatalf("create schema: %v", err)
	}

	ops := []models.ProtoOperation{
		// Tier 1a: 全名直中
		{ProductID: pid, VersionID: verPool.ID, SchemaID: schema.ID, ServiceName: "com.acme.ExactSvc", ProtoPackage: "com.acme", ProtoService: "ExactSvc", Operation: "Get", IsActive: true},
		// Tier 1b: 带 package 全限定前缀直中 (com.acme.AccountService-LocalAccountService)
		{ProductID: pid, VersionID: verPool.ID, SchemaID: schema.ID, ServiceName: "com.acme.AccountService", ProtoPackage: "com.acme", ProtoService: "AccountService", Operation: "GetAccount", IsActive: true},
		// Tier 1c: 无 package 短名全库唯一命中 (OrderService-OrderService -> com.acme.OrderService)
		{ProductID: pid, VersionID: verPool.ID, SchemaID: schema.ID, ServiceName: "com.acme.OrderService", ProtoPackage: "com.acme", ProtoService: "OrderService", Operation: "Create", IsActive: true},
		// 多包同名短名冲突: com.a.DupSvc 与 com.b.DupSvc
		{ProductID: pid, VersionID: verPool.ID, SchemaID: schema.ID, ServiceName: "com.a.DupSvc", ProtoPackage: "com.a", ProtoService: "DupSvc", Operation: "CallA", IsActive: true},
		{ProductID: pid, VersionID: verPool.ID, SchemaID: schema.ID, ServiceName: "com.b.DupSvc", ProtoPackage: "com.b", ProtoService: "DupSvc", Operation: "CallB", IsActive: true},
		// Tier 2: DOPRA 31B 截断前缀启发 (len("EquipmentDataCollectTrafficServ") == 31)
		{ProductID: pid, VersionID: verPool.ID, SchemaID: schema.ID, ServiceName: "pkg.EquipmentDataCollectTrafficService", ProtoPackage: "pkg", ProtoService: "EquipmentDataCollectTrafficService", Operation: "Collect", IsActive: true},
		// Tier 3 FINGERPRINT 命中 (5 个方法，录制命中 >= 4 个即 >= 80%)
		{ProductID: pid, VersionID: verPool.ID, SchemaID: schema.ID, ServiceName: "com.acme.PaymentService", ProtoPackage: "com.acme", ProtoService: "PaymentService", Operation: "Pay", IsActive: true},
		{ProductID: pid, VersionID: verPool.ID, SchemaID: schema.ID, ServiceName: "com.acme.PaymentService", ProtoPackage: "com.acme", ProtoService: "PaymentService", Operation: "Refund", IsActive: true},
		{ProductID: pid, VersionID: verPool.ID, SchemaID: schema.ID, ServiceName: "com.acme.PaymentService", ProtoPackage: "com.acme", ProtoService: "PaymentService", Operation: "Query", IsActive: true},
		{ProductID: pid, VersionID: verPool.ID, SchemaID: schema.ID, ServiceName: "com.acme.PaymentService", ProtoPackage: "com.acme", ProtoService: "PaymentService", Operation: "Cancel", IsActive: true},
		{ProductID: pid, VersionID: verPool.ID, SchemaID: schema.ID, ServiceName: "com.acme.PaymentService", ProtoPackage: "com.acme", ProtoService: "PaymentService", Operation: "Settle", IsActive: true},
		// Tier 3 FINGERPRINT 不足 80% (5 个方法，仅录制 2 个 = 40%)
		{ProductID: pid, VersionID: verPool.ID, SchemaID: schema.ID, ServiceName: "com.acme.InventoryService", ProtoPackage: "com.acme", ProtoService: "InventoryService", Operation: "Reserve", IsActive: true},
		{ProductID: pid, VersionID: verPool.ID, SchemaID: schema.ID, ServiceName: "com.acme.InventoryService", ProtoPackage: "com.acme", ProtoService: "InventoryService", Operation: "Release", IsActive: true},
		{ProductID: pid, VersionID: verPool.ID, SchemaID: schema.ID, ServiceName: "com.acme.InventoryService", ProtoPackage: "com.acme", ProtoService: "InventoryService", Operation: "Commit", IsActive: true},
		{ProductID: pid, VersionID: verPool.ID, SchemaID: schema.ID, ServiceName: "com.acme.InventoryService", ProtoPackage: "com.acme", ProtoService: "InventoryService", Operation: "Check", IsActive: true},
		{ProductID: pid, VersionID: verPool.ID, SchemaID: schema.ID, ServiceName: "com.acme.InventoryService", ProtoPackage: "com.acme", ProtoService: "InventoryService", Operation: "List", IsActive: true},
	}
	for i := range ops {
		if err := db.Create(&ops[i]).Error; err != nil {
			t.Fatalf("create proto op: %v", err)
		}
	}

	// 2. 创建 9 个待撮合的未认领 ModuleService
	svcTier1a := models.ModuleService{ProductID: pid, ServiceName: "com.acme.ExactSvc", Source: models.ServiceSourceCSGDiscovered, DiffIgnorePaths: datatypes.JSON("[]")}
	svcTier1b := models.ModuleService{ProductID: pid, ServiceName: "com.acme.AccountService-LocalAccountService", Source: models.ServiceSourceCSGDiscovered, DiffIgnorePaths: datatypes.JSON("[]")}
	svcTier1c := models.ModuleService{ProductID: pid, ServiceName: "OrderService-OrderService", Source: models.ServiceSourceCSGDiscovered, DiffIgnorePaths: datatypes.JSON("[]")}
	svcConflictNoFP := models.ModuleService{ProductID: pid, ServiceName: "DupSvc-Alpha", Source: models.ServiceSourceCSGDiscovered, DiffIgnorePaths: datatypes.JSON("[]")}
	svcConflictWithFP := models.ModuleService{ProductID: pid, ServiceName: "DupSvc-Beta", Source: models.ServiceSourceCSGDiscovered, DiffIgnorePaths: datatypes.JSON("[]")}
	svcDopra31 := models.ModuleService{ProductID: pid, ServiceName: "EquipmentDataCollectTrafficServ-EquipmentDataCollectTrafficServ", Source: models.ServiceSourceCSGDiscovered, DiffIgnorePaths: datatypes.JSON("[]")}
	svcLegacyReverse := models.ModuleService{ProductID: pid, ServiceName: "OrderServiceImpl-OrderService", Source: models.ServiceSourceCSGDiscovered, DiffIgnorePaths: datatypes.JSON("[]")}
	svcFPPass := models.ModuleService{ProductID: pid, ServiceName: "PayRuntime64B", Source: models.ServiceSourceCSGDiscovered, DiffIgnorePaths: datatypes.JSON("[]")}
	svcFPFail := models.ModuleService{ProductID: pid, ServiceName: "InvRuntime64B", Source: models.ServiceSourceCSGDiscovered, DiffIgnorePaths: datatypes.JSON("[]")}
	for _, s := range []*models.ModuleService{
		&svcTier1a, &svcTier1b, &svcTier1c,
		&svcConflictNoFP, &svcConflictWithFP,
		&svcDopra31, &svcLegacyReverse,
		&svcFPPass, &svcFPFail,
	} {
		if err := db.Create(s).Error; err != nil {
			t.Fatalf("create module service %s: %v", s.ServiceName, err)
		}
	}

	// 3. 注入录制调用操作集合
	now := time.Now().UTC()
	pm := &models.PartitionManager{}
	if _, err := pm.EnsureDailyPartition(db, now); err != nil {
		t.Fatalf("EnsureDailyPartition: %v", err)
	}
	sess := models.RecordingSession{
		ProductID: pid, SessionNo: "CORR_01", Name: "CorrelateTest", Scope: models.ScopeShared, OwnerID: 1,
		Status: models.SessionStatusCompleted, LeasedAgentIDs: datatypes.JSON("[]"), TargetProcessIDs: datatypes.JSON("[]"),
	}
	if err := db.Create(&sess).Error; err != nil {
		t.Fatalf("create recording session: %v", err)
	}

	insertRpcRecordOp := func(seq int64, svcName, opName string) {
		tr := models.RpcRecord{
			ProductID: pid,
			CreatedAt: now, SessionID: sess.ID, SeqNo: seq, AgentID: 1, ProcessID: 1, CapturedPID: 100,
			ConnKey: "c1", Direction: models.RpcDirIngress, ExchangeType: models.ExchangeUnary,
			SrcAddr: "127.0.0.1:1000", DstAddr: "127.0.0.1:2000", ReqCapturedAtNs: now.UnixNano() + seq,
			ServiceName: svcName, Operation: opName, IsReplayable: true,
		}
		if err := db.Create(&tr).Error; err != nil {
			t.Fatalf("insert rpc record: %v", err)
		}
	}
	insertRpcRecordOp(1, "PayRuntime64B", "Pay")
	insertRpcRecordOp(2, "PayRuntime64B", "Refund")
	insertRpcRecordOp(3, "PayRuntime64B", "Query")
	insertRpcRecordOp(4, "PayRuntime64B", "Cancel") // 4/5 = 80% -> 命中 Tier 3 FINGERPRINT
	insertRpcRecordOp(5, "InvRuntime64B", "Reserve")
	insertRpcRecordOp(6, "InvRuntime64B", "Release") // 2/5 = 40% -> 不命中
	insertRpcRecordOp(7, "DupSvc-Beta", "CallB")     // 1/1 = 100% -> 冲突子集指纹收敛为建议

	// 4. 执行四级撮合
	corrRes, err := CorrelateCatalogServicesForProduct(context.Background(), db, pid, nil)
	if err != nil {
		t.Fatalf("CorrelateCatalogServices failed: %v", err)
	}
	// EXACT: Tier1a + Tier1b + Tier1c = 3
	// SUGGESTED: DupSvc-Beta (FINGERPRINT) + Dopra31 (HEURISTIC) + PayRuntime64B (FINGERPRINT) = 3
	if corrRes.ExactMatched != 3 || corrRes.SuggestedCount != 3 || !corrRes.Reloaded {
		t.Fatalf("unexpected correlate counts: %+v", corrRes)
	}

	reload := func(id uint64) models.ModuleService {
		var m models.ModuleService
		if err := db.First(&m, id).Error; err != nil {
			t.Fatalf("reload ModuleService %d: %v", id, err)
		}
		return m
	}

	if got := reload(svcTier1a.ID); got.ProtoServiceName != "com.acme.ExactSvc" || got.ProtoMatchConfidence != models.ProtoMatchConfExact {
		t.Fatalf("Tier 1a EXACT mismatch: %+v", got)
	}
	if got := reload(svcTier1b.ID); got.ProtoServiceName != "com.acme.AccountService" || got.ProtoMatchConfidence != models.ProtoMatchConfExact {
		t.Fatalf("Tier 1b EXACT mismatch: %+v", got)
	}
	if got := reload(svcTier1c.ID); got.ProtoServiceName != "com.acme.OrderService" || got.ProtoMatchConfidence != models.ProtoMatchConfExact {
		t.Fatalf("Tier 1c short name EXACT mismatch: %+v", got)
	}
	if got := reload(svcConflictNoFP.ID); got.ProtoServiceName != "" || got.ProtoSuggestedName != "" {
		t.Fatalf("conflict without fingerprint must stay unmatched, got: %+v", got)
	}
	if got := reload(svcConflictWithFP.ID); got.ProtoServiceName != "" || got.ProtoSuggestedName != "com.b.DupSvc" || got.ProtoMatchConfidence != models.ProtoMatchConfFingerprint {
		t.Fatalf("conflict with fingerprint must suggest com.b.DupSvc only, got: %+v", got)
	}
	if got := reload(svcDopra31.ID); got.ProtoServiceName != "" || got.ProtoSuggestedName != "pkg.EquipmentDataCollectTrafficService" || got.ProtoMatchConfidence != models.ProtoMatchConfHeuristic {
		t.Fatalf("Tier 2 31B DOPRA heuristic mismatch: %+v", got)
	}
	if got := reload(svcLegacyReverse.ID); got.ProtoServiceName != "" || got.ProtoSuggestedName != "" {
		t.Fatalf("legacy reverse OrderServiceImpl-OrderService must be abolished and stay unmatched, got: %+v", got)
	}
	if got := reload(svcFPPass.ID); got.ProtoServiceName != "" || got.ProtoSuggestedName != "com.acme.PaymentService" || got.ProtoMatchConfidence != models.ProtoMatchConfFingerprint {
		t.Fatalf("Tier 3 FINGERPRINT >= 80%% mismatch: %+v", got)
	}
	if got := reload(svcFPFail.ID); got.ProtoServiceName != "" || got.ProtoSuggestedName != "" {
		t.Fatalf("Tier 3 FINGERPRINT < 80%% must stay unmatched: %+v", got)
	}

	// 5. 验证目录列表透出派生字段与冲突候选列表
	listRes, err := ListUnifiedCatalogServices(context.Background(), db, CatalogServicesQuery{ProductID: pid, Page: 1, PageSize: 50}, 1, true)
	if err != nil {
		t.Fatalf("ListUnifiedCatalogServices failed: %v", err)
	}
	byName := make(map[string]UnifiedServiceCatalogDTO, len(listRes.Items))
	for _, it := range listRes.Items {
		byName[it.ServiceName] = it
	}
	if dto := byName["OrderService-OrderService"]; dto.BaseServiceName != "OrderService" || dto.InstanceName != "OrderService" || !dto.IsDefaultInstance {
		t.Fatalf("OrderService-OrderService parsed DTO fields mismatch: %+v", dto)
	}
	if dto := byName["DupSvc-Alpha"]; len(dto.ProtoConflictCandidates) != 2 || dto.ProtoConflictCandidates[0] != "com.a.DupSvc" || dto.ProtoConflictCandidates[1] != "com.b.DupSvc" {
		t.Fatalf("DupSvc-Alpha expected conflict candidates [com.a.DupSvc, com.b.DupSvc], got: %+v", dto)
	}
}

func TestFiveStateRadar_AuthoritySharedOnly_ExcludesPrivate(t *testing.T) {
	db := testutil.SetupContractDB(t)

	prod := seedTestProduct(t, db, "RADAR_PROD")
	privOwner := uint(88)
	sharedAgent := models.Agent{ProductID: prod.ID, Name: "radar-shared", Endpoint: "http://10.30.1.1:19001", Scope: models.ScopeShared, Status: models.AgentStatusOnline}
	privAgent := models.Agent{ProductID: prod.ID, Name: "radar-priv", Endpoint: "http://10.30.2.1:19001", Scope: models.ScopePrivate, OwnerID: &privOwner, Status: models.AgentStatusOnline}
	_ = db.Create(&sharedAgent).Error
	_ = db.Create(&privAgent).Error

	sub := seedTestSubsystem(t, db, prod.ID, "SUB_R", "雷达子系统", nil, nil)
	fg := seedTestGroup(t, db, sub.ID, "FG_R", "雷达组", nil)
	pgrp := models.ArchProcessGroup{ProductID: prod.ID, Code: "PGRP_R", Name: "雷达进程组"}
	_ = db.Create(&pgrp).Error

	ap1 := models.ArchProcess{ProductID: prod.ID, GroupID: models.Uint64Ptr(pgrp.ID), Code: "ap-r1", Name: "R1", Lifecycle: models.ArchProcLifecycleConfirmed}
	ap2 := models.ArchProcess{ProductID: prod.ID, GroupID: models.Uint64Ptr(pgrp.ID), Code: "ap-r2", Name: "R2", Lifecycle: models.ArchProcLifecycleConfirmed}
	apProv := models.ArchProcess{ProductID: prod.ID, GroupID: models.Uint64Ptr(pgrp.ID), Code: "prv-r", Name: "PrivR", Lifecycle: models.ArchProcLifecycleProvisional, OriginAgentID: &privAgent.ID}
	_ = db.Create(&ap1).Error
	_ = db.Create(&ap2).Error
	_ = db.Create(&apProv).Error

	mod1 := seedTestModule(t, db, prod.ID, fg.ID, "MOD_R1", "模块R1", testModuleOpts{ArchProcessID: &ap1.ID})

	proc1 := models.Process{AgentID: sharedAgent.ID, ArchProcessID: ap1.ID, EffectiveListenPort: 24001, ExtraDownstreams: datatypes.JSON("[]")}
	proc2 := models.Process{AgentID: sharedAgent.ID, ArchProcessID: ap2.ID, EffectiveListenPort: 24002, ExtraDownstreams: datatypes.JSON("[]")}
	procPriv := models.Process{AgentID: privAgent.ID, ArchProcessID: apProv.ID, EffectiveListenPort: 24003, ExtraDownstreams: datatypes.JSON("[]")}
	_ = db.Create(&proc1).Error
	_ = db.Create(&proc2).Error
	_ = db.Create(&procPriv).Error

	// 激活 .pb：包含 UnclaimedOrphan 对应服务 与 PhantomProto 纸面僵尸服务
	verPool := testutil.EnsureDefaultVersion(t, db, prod.ID)
	schema := models.ProtoSchema{ProductID: prod.ID, VersionID: verPool.ID, Name: "radar_pb", Version: 1, Category: models.ProtoCategoryBusiness, FileName: "radar.pb", FileSize: 128, DescriptorBytes: []byte{0x0a, 0x00}, IsActive: true, ServiceCount: 3}
	if err := db.Create(&schema).Error; err != nil {
		t.Fatalf("create radar schema: %v", err)
	}
	_ = db.Create(&models.ProtoOperation{ProductID: prod.ID, VersionID: verPool.ID, SchemaID: schema.ID, ServiceName: "radar.v1.OrphanProtoSvc", ProtoPackage: "radar.v1", ProtoService: "OrphanProtoSvc", Operation: "Ping", IsActive: true}).Error
	_ = db.Create(&models.ProtoOperation{ProductID: prod.ID, VersionID: verPool.ID, SchemaID: schema.ID, ServiceName: "radar.v1.PhantomSvc", ProtoPackage: "radar.v1", ProtoService: "PhantomSvc", Operation: "Ghost", IsActive: true}).Error
	_ = db.Create(&models.ProtoOperation{ProductID: prod.ID, VersionID: verPool.ID, SchemaID: schema.ID, ServiceName: "radar.v1.PrivOnlySubscribed", ProtoPackage: "radar.v1", ProtoService: "PrivOnlySubscribed", Operation: "Call", IsActive: true}).Error

	now := time.Now().UTC()

	// 1. SHADOW_LIVE: 权威 SHARED 有 ACTIVE 放置，无 proto 映射
	svcShadow := models.ModuleService{ProductID: prod.ID, ServiceName: "radar.v1.ShadowLive", Source: models.ServiceSourceCSGDiscovered, DiffIgnorePaths: datatypes.JSON("[]")}
	// 2. UNCLAIMED_ORPHAN: 权威 SHARED 有 ACTIVE 放置 + 已确认 proto 映射，但 module_element_id IS NULL
	svcOrphan := models.ModuleService{ProductID: prod.ID, ServiceName: "radar.v1.OrphanProtoSvc", ProtoServiceName: "radar.v1.OrphanProtoSvc", ProtoMatchConfidence: models.ProtoMatchConfExact, Source: models.ServiceSourceCSGDiscovered, DiffIgnorePaths: datatypes.JSON("[]")}
	// 4. VANISHED_CLAIMED: 已认领，但权威 SHARED 放置全部 RETIRED
	svcVanished := models.ModuleService{ProductID: prod.ID, ModuleElementID: models.UintPtr(mod1.ID), ServiceName: "radar.v1.VanishedClaimed", ProtoServiceName: "radar.v1.OrphanProtoSvc", Source: models.ServiceSourceManual, DiffIgnorePaths: datatypes.JSON("[]")}
	// 5. PLACEMENT_DRIFT: 已认领进 mod1 (ap1)，但在权威 SHARED 出现 ap2 的 ACTIVE 放置
	svcDrift := models.ModuleService{ProductID: prod.ID, ModuleElementID: models.UintPtr(mod1.ID), ServiceName: "radar.v1.PlacementDrift", ProtoServiceName: "radar.v1.OrphanProtoSvc", Source: models.ServiceSourceManual, DiffIgnorePaths: datatypes.JSON("[]")}
	// 噪音: 仅在 PRIVATE 环境放置的未认领服务（绝不能进入五态雷达计数，且对他人不可见）
	svcPrivNoise := models.ModuleService{ProductID: prod.ID, ServiceName: "radar.v1.PrivOnlySubscribed", Source: models.ServiceSourceCSGDiscovered, DiffIgnorePaths: datatypes.JSON("[]")}

	for _, s := range []*models.ModuleService{&svcShadow, &svcOrphan, &svcVanished, &svcDrift, &svcPrivNoise} {
		_ = db.Create(s).Error
	}

	_ = db.Create(&models.ServicePlacement{ModuleServiceID: svcShadow.ID, ProcessID: proc1.ID, Status: models.PlacementStatusActive, FirstSeenAt: now, LastSeenAt: now}).Error
	_ = db.Create(&models.ServicePlacement{ModuleServiceID: svcOrphan.ID, ProcessID: proc1.ID, Status: models.PlacementStatusActive, FirstSeenAt: now, LastSeenAt: now}).Error
	_ = db.Create(&models.ServicePlacement{ModuleServiceID: svcVanished.ID, ProcessID: proc1.ID, Status: models.PlacementStatusRetired, FirstSeenAt: now, LastSeenAt: now}).Error
	_ = db.Create(&models.ServicePlacement{ModuleServiceID: svcDrift.ID, ProcessID: proc2.ID, Status: models.PlacementStatusActive, FirstSeenAt: now, LastSeenAt: now}).Error
	// PRIVATE 放置噪音（SHADOW_LIVE 噪音，且 PRIVATE 订阅了一个 PHANTOM 服务 PrivOnlySubscribed -> 该服务在权威环境仍应为 PHANTOM_PROTO）
	_ = db.Create(&models.ServicePlacement{ModuleServiceID: svcPrivNoise.ID, ProcessID: procPriv.ID, Status: models.PlacementStatusActive, FirstSeenAt: now, LastSeenAt: now}).Error
	_ = db.Create(&models.ProcessDependency{ConsumerProcessID: procPriv.ID, ServiceName: "radar.v1.PrivOnlySubscribed", ProviderKind: models.ProviderKindLocalEnrolled, Status: models.PlacementStatusActive}).Error

	radar, err := ComputeFiveStateRadarForProduct(context.Background(), db, prod.ID)
	if err != nil {
		t.Fatalf("ComputeFiveStateRadar failed: %v", err)
	}
	if radar.ShadowLiveCount != 1 {
		t.Fatalf("ShadowLiveCount want 1 (excluding PRIVATE), got %d", radar.ShadowLiveCount)
	}
	if radar.UnclaimedOrphanCount != 1 {
		t.Fatalf("UnclaimedOrphanCount want 1, got %d", radar.UnclaimedOrphanCount)
	}
	// PhantomSvc + PrivOnlySubscribed (因仅在 PRIVATE 存在，在权威环境属于纸面僵尸) = 2
	if radar.PhantomProtoCount != 2 {
		t.Fatalf("PhantomProtoCount want 2 (PhantomSvc + PrivOnlySubscribed), got %d", radar.PhantomProtoCount)
	}
	if radar.VanishedClaimedCount != 1 {
		t.Fatalf("VanishedClaimedCount want 1, got %d", radar.VanishedClaimedCount)
	}
	if radar.PlacementDriftCount != 1 {
		t.Fatalf("PlacementDriftCount want 1, got %d", radar.PlacementDriftCount)
	}

	// 验证 V3 可见性：其他普通用户在目录列表中看不到纯 PRIVATE 的 svcPrivNoise
	listOther, err := ListUnifiedCatalogServices(context.Background(), db, CatalogServicesQuery{ProductID: prod.ID, Page: 1, PageSize: 50}, 999, false)
	if err != nil {
		t.Fatalf("ListUnifiedCatalogServices failed: %v", err)
	}
	for _, it := range listOther.Items {
		if it.ServiceName == "radar.v1.PrivOnlySubscribed" && it.ID == svcPrivNoise.ID {
			t.Fatalf("pure PRIVATE service must not be visible to other users in catalog")
		}
	}
}

func TestCatalogGoldenCoverageAndUnprotectedFilter_O1ZeroBytea(t *testing.T) {
	db := testutil.SetupContractDB(t)

	prod := seedTestProduct(t, db, "CAT_GOLD_PROD")
	sub := seedTestSubsystem(t, db, prod.ID, "SUB_CAT_GOLD", "目录黄金子系统", nil, nil)
	fg := seedTestGroup(t, db, sub.ID, "FG_CAT_GOLD", "分组", nil)
	grp := models.ArchProcessGroup{ProductID: prod.ID, Code: "PGRP_CAT_GOLD", Name: "进程组"}
	_ = db.Create(&grp).Error
	ap := models.ArchProcess{ProductID: prod.ID, GroupID: models.Uint64Ptr(grp.ID), Code: "AP_CAT_GOLD", Name: "标准进程", DefaultListenPort: 19401}
	_ = db.Create(&ap).Error
	mod := seedTestModule(t, db, prod.ID, fg.ID, "MOD_CAT_GOLD", "核心模块", testModuleOpts{ArchProcessID: &ap.ID})

	verPool := testutil.EnsureDefaultVersion(t, db, prod.ID)
	schema := models.ProtoSchema{
		ProductID:       prod.ID,
		VersionID:       verPool.ID,
		Name:            "cat_gold_schema",
		Version:         1,
		Category:        models.ProtoCategoryBusiness,
		FileName:        "cat_gold.pb",
		FileSHA256:      "cat_gold_sha256",
		FileSize:        2,
		IsActive:        true,
		DescriptorBytes: []byte{0x0a, 0x00},
	}
	if err := db.Create(&schema).Error; err != nil {
		t.Fatalf("create schema failed: %v", err)
	}
	_ = db.Create(&models.ProtoOperation{ProductID: prod.ID, VersionID: verPool.ID, SchemaID: schema.ID, ServiceName: "cat.v1.ProtectedSvc", ProtoPackage: "cat.v1", ProtoService: "ProtectedSvc", Operation: "Run", IsActive: true}).Error
	_ = db.Create(&models.ProtoOperation{ProductID: prod.ID, VersionID: verPool.ID, SchemaID: schema.ID, ServiceName: "cat.v1.ProtectedSvc", ProtoPackage: "cat.v1", ProtoService: "ProtectedSvc", Operation: "Stop", IsActive: true}).Error
	_ = db.Create(&models.ProtoOperation{ProductID: prod.ID, VersionID: verPool.ID, SchemaID: schema.ID, ServiceName: "cat.v1.UnprotectedSvc", ProtoPackage: "cat.v1", ProtoService: "UnprotectedSvc", Operation: "Ping", IsActive: true}).Error

	modID := mod.ID
	svcProtected := models.ModuleService{ProductID: prod.ID, ModuleElementID: &modID, ServiceName: "cat.v1.ProtectedSvc", ProtoServiceName: "cat.v1.ProtectedSvc", Source: "MANUAL"}
	svcUnprotected := models.ModuleService{ProductID: prod.ID, ModuleElementID: &modID, ServiceName: "cat.v1.UnprotectedSvc", ProtoServiceName: "cat.v1.UnprotectedSvc", Source: "MANUAL"}
	svcUnclaimed := models.ModuleService{ProductID: prod.ID, ServiceName: "cat.v1.UnclaimedSvc", Source: "CSG_DISCOVERED"}
	_ = db.Create(&svcProtected).Error
	_ = db.Create(&svcUnprotected).Error
	_ = db.Create(&svcUnclaimed).Error

	agt := models.Agent{ProductID: prod.ID, Name: "Agt-Cat-Gold", Endpoint: "http://127.0.0.1:19402", Scope: models.ScopeShared, Status: models.AgentStatusOnline}
	_ = db.Create(&agt).Error
	suite := models.GoldenSuite{ProductID: prod.ID, Code: "GS-CAT-01", Name: "目录黄金套件", ArchProcessID: ap.ID, Status: models.GoldenSuiteStatusActive, ItemCount: 1}
	_ = db.Create(&suite).Error
	_ = db.Create(&models.GoldenSuiteItem{SuiteID: suite.ID, OrderNo: 1, ServiceName: "cat.v1.ProtectedSvc", Operation: "Run", RawReqPacket: []byte{1}, RawRspPacket: []byte{2}}).Error

	task := models.ReplayTask{ProductID: prod.ID, TaskNo: "T_CAT_01", Name: "CI 回归", TriggerSource: models.TriggerSourceCIGate, ArchProcessID: ap.ID, AgentID: agt.ID, LifecycleState: "COMPLETED", ResultStatus: models.ReplayResultFailed}
	_ = db.Create(&task).Error
	_ = db.Create(&models.ReplayItem{TaskID: task.ID, SeqNo: 1, ServiceName: "cat.v1.ProtectedSvc", Operation: "Run", ResultStatus: models.ReplayResultFailed}).Error

	// 校验聚合 helper 常数 SQL <= 2 且零 bytea 投影
	var sqlCount int
	var byteaHit bool
	cbName := "test_catalog_gold_counter"
	_ = db.Callback().Query().After("gorm:query").Register(cbName, func(tx *gorm.DB) {
		sqlCount++
		sqlLower := strings.ToLower(tx.Statement.SQL.String())
		if strings.Contains(sqlLower, "raw_req_packet") || strings.Contains(sqlLower, "raw_rsp_packet") || strings.Contains(sqlLower, "raw_actual_packet") {
			byteaHit = true
		}
	})
	_, err := aggregateCatalogGoldenCoverage(context.Background(), db, prod.ID)
	_ = db.Callback().Query().Remove(cbName)
	if err != nil {
		t.Fatalf("aggregateCatalogGoldenCoverage failed: %v", err)
	}
	if sqlCount > 2 || byteaHit {
		t.Fatalf("覆盖率聚合违反性能红线: sqlCount=%d byteaHit=%v", sqlCount, byteaHit)
	}

	// 验证 UNPROTECTED_CLAIMED 筛选仅返回已认领且无黄金用例保护的服务
	res, err := ListUnifiedCatalogServices(context.Background(), db, CatalogServicesQuery{
		ProductID:    prod.ID,
		GoldenFilter: "UNPROTECTED_CLAIMED",
		Page:         1,
		PageSize:     25,
	}, 1, true)
	if err != nil {
		t.Fatalf("ListUnifiedCatalogServices failed: %v", err)
	}
	if res.Total != 1 || len(res.Items) != 1 || res.Items[0].ServiceName != "cat.v1.UnprotectedSvc" {
		t.Fatalf("UNPROTECTED_CLAIMED 期望仅命中 cat.v1.UnprotectedSvc，实际 %+v", res.Items)
	}

	// 验证全部目录返回覆盖率与最近回归态
	allRes, err := ListUnifiedCatalogServices(context.Background(), db, CatalogServicesQuery{ProductID: prod.ID, Page: 1, PageSize: 25}, 1, true)
	if err != nil {
		t.Fatalf("ListUnifiedCatalogServices all failed: %v", err)
	}
	var foundProtected bool
	for _, it := range allRes.Items {
		if it.ServiceName == "cat.v1.ProtectedSvc" {
			foundProtected = true
			if it.GoldenSuiteCount != 1 || it.GoldenItemCount != 1 || it.GoldenMethodCoverage != 0.5 || it.LatestRegressionStatus != models.ReplayResultFailed {
				t.Fatalf("ProtectedSvc 黄金指标异常: %+v", it)
			}
		}
	}
	if !foundProtected {
		t.Fatalf("未找到 cat.v1.ProtectedSvc")
	}
}

func TestCatalogCoverage_InstancePriorityAndRadarShortNameExactConvergence(t *testing.T) {
	// 1. 验证 lookupCatalogServiceCoverage 优先匹配实例 serviceName，防止单实例黄金用例串扰至同契约其他实例
	covMap := map[string]*catalogGoldenCoverage{
		"demo.payment.PaymentService": {suiteCount: 1, itemCount: 5, coveredMethods: 5, latestRegressionStatus: models.ReplayResultPass},
		"PaymentService-Alipay":       {suiteCount: 1, itemCount: 2, coveredMethods: 2, latestRegressionStatus: models.ReplayResultFailed},
	}
	alipayCov, ok := lookupCatalogServiceCoverage(covMap, "demo.payment.PaymentService", "PaymentService-Alipay")
	if !ok || alipayCov.coveredMethods != 2 || alipayCov.latestRegressionStatus != models.ReplayResultFailed {
		t.Fatalf("Alipay 实例应优先命中实例专属覆盖率，实际: %+v (ok=%v)", alipayCov, ok)
	}
	wechatCov, ok := lookupCatalogServiceCoverage(covMap, "demo.payment.PaymentService", "PaymentService-WeChat")
	if !ok || wechatCov.coveredMethods != 5 {
		t.Fatalf("无实例专属覆盖时应回退至契约名，实际: %+v (ok=%v)", wechatCov, ok)
	}

	// 2. 验证短名自动 EXACT 确认后，五态雷达同时消除 SHADOW_LIVE 与 PHANTOM_PROTO
	db := testutil.SetupContractDB(t)
	_, verPool := testutil.SeedDefaultPool(t, db, "PAY_SHORT")
	pid := verPool.ProductID
	agent := models.Agent{ProductID: pid, Name: "radar-short-shared", Endpoint: "http://127.0.0.1:19411", Scope: models.ScopeShared, Status: models.AgentStatusOnline}
	_ = db.Create(&agent).Error
	grp := models.ArchProcessGroup{ProductID: pid, Code: "PGRP_SHORT", Name: "短名组"}
	_ = db.Create(&grp).Error
	ap := models.ArchProcess{ProductID: pid, GroupID: models.Uint64Ptr(grp.ID), Code: "AP_SHORT", Name: "支付进程", Lifecycle: models.ArchProcLifecycleConfirmed}
	_ = db.Create(&ap).Error
	proc := models.Process{AgentID: agent.ID, ArchProcessID: ap.ID, EffectiveListenPort: 24100, ExtraDownstreams: datatypes.JSON("[]")}
	_ = db.Create(&proc).Error

	schema := models.ProtoSchema{ProductID: pid, VersionID: verPool.ID, Name: "pay_short_pb", Version: 1, Category: models.ProtoCategoryBusiness, FileName: "pay.pb", FileSize: 64, DescriptorBytes: []byte{0x0a, 0x00}, IsActive: true}
	_ = db.Create(&schema).Error
	_ = db.Create(&models.ProtoOperation{ProductID: pid, VersionID: verPool.ID, SchemaID: schema.ID, ServiceName: "demo.payment.PaymentService", ProtoPackage: "demo.payment", ProtoService: "PaymentService", Operation: "Pay", IsActive: true}).Error

	svcAlipay := models.ModuleService{ProductID: pid, ServiceName: "PaymentService-Alipay", Source: models.ServiceSourceCSGDiscovered}
	svcWechat := models.ModuleService{ProductID: pid, ServiceName: "PaymentService-WeChat", Source: models.ServiceSourceCSGDiscovered}
	_ = db.Create(&svcAlipay).Error
	_ = db.Create(&svcWechat).Error
	now := time.Now().UTC()
	_ = db.Create(&models.ServicePlacement{ModuleServiceID: svcAlipay.ID, ProcessID: proc.ID, AgentID: agent.ID, ArchProcessID: ap.ID, Status: models.PlacementStatusActive, FirstSeenAt: now, LastSeenAt: now}).Error
	_ = db.Create(&models.ServicePlacement{ModuleServiceID: svcWechat.ID, ProcessID: proc.ID, AgentID: agent.ID, ArchProcessID: ap.ID, Status: models.PlacementStatusActive, FirstSeenAt: now, LastSeenAt: now}).Error

	if _, err := CorrelateCatalogServicesForProduct(context.Background(), db, pid, nil); err != nil {
		t.Fatalf("CorrelateCatalogServices failed: %v", err)
	}
	radar, err := ComputeFiveStateRadarForProduct(context.Background(), db, pid)
	if err != nil {
		t.Fatalf("ComputeFiveStateRadar failed: %v", err)
	}
	if radar.ShadowLiveCount != 0 || radar.PhantomProtoCount != 0 || radar.UnclaimedOrphanCount != 2 {
		t.Fatalf("短名 EXACT 撮合后应消除 ShadowLive/PhantomProto，实际 radar=%+v", radar)
	}
}

func TestCatalog_DesignOwnershipAndSubsystemFallback_ADR38(t *testing.T) {
	db := testutil.SetupContractDB(t)
	ctx := context.Background()

	prod := models.PlatformArchElement{Identifier: "CAT_ADR38_PROD", NameCn: "目录产品", NameEn: "CAT_ADR38_PROD", Type: models.ArchElemTypeProduct}
	mustCreate(t, db, &prod)
	sub := seedTestSubsystem(t, db, prod.ID, "CAT_SUB", "目录子系统", nil, nil)
	repoModID := uint(6101)
	repoSubOnlyID := uint(6102)
	mod := models.PlatformArchElement{
		Identifier: "CAT_MOD", NameCn: "订单服务模块", NameEn: "CAT_MOD",
		Type: models.ArchElemTypeModule, ParentID: models.UintPtr(sub.ID),
		RepoID: &repoModID, Subdirectory: "services/order",
	}
	mustCreate(t, db, &mod)

	pidCopy := prod.ID
	verPool := testutil.EnsureDefaultVersion(t, db, pidCopy)
	subIDCopy := sub.ID
	r1 := models.GitRepo{ProductID: &pidCopy, VersionID: verPool.ID, SubsystemElementID: &subIDCopy, Name: "cat-r1", Provider: models.GitProviderGitLab, RepoURL: "https://git.example.com/r1.git", PlatformRepoID: uint64(repoModID), SourceMode: models.GitSourceModePlatformShared, SyncEnabled: true}
	r2 := models.GitRepo{ProductID: &pidCopy, VersionID: verPool.ID, SubsystemElementID: &subIDCopy, Name: "cat-r2", Provider: models.GitProviderGitLab, RepoURL: "https://git.example.com/r2.git", PlatformRepoID: uint64(repoSubOnlyID), SourceMode: models.GitSourceModePlatformShared, SyncEnabled: true}
	mustCreate(t, db, &r1)
	mustCreate(t, db, &r2)
	b1 := models.GitProtoBundle{ProductID: prod.ID, VersionID: verPool.ID, GitRepoID: r1.ID, BundleName: "b1", TargetSchemaName: "cat-s1"}
	b2 := models.GitProtoBundle{ProductID: prod.ID, VersionID: verPool.ID, GitRepoID: r2.ID, BundleName: "b2", TargetSchemaName: "cat-s2"}
	mustCreate(t, db, &b1)
	mustCreate(t, db, &b2)

	mustCreate(t, db, &models.ProtoFile{
		GitRepoID: r1.ID, BundleID: b1.ID, TargetSchemaName: b1.TargetSchemaName,
		FilePath: "order/v1/svc.proto", RepoFilePath: "services/order/svc.proto", CleanRelPath: "order/v1/svc.proto",
	})
	mustCreate(t, db, &models.ProtoFile{
		GitRepoID: r2.ID, BundleID: b2.ID, TargetSchemaName: b2.TargetSchemaName,
		FilePath: "legacy/fb.proto", RepoFilePath: "proto/legacy/fb.proto", CleanRelPath: "legacy/fb.proto",
	})
	if _, err := ReconcileProtoFileOwnership(ctx, db, ReconcileOwnershipOptions{ProductID: prod.ID}); err != nil {
		t.Fatalf("ReconcileProtoFileOwnership failed: %v", err)
	}

	sc1 := models.ProtoSchema{ProductID: prod.ID, VersionID: verPool.ID, Name: b1.TargetSchemaName, Version: 1, GitRepoID: &r1.ID, SourceBundleID: &b1.ID, SourceType: models.ProtoSourceGitPipeline, FileName: "s1.pb", FileSize: 32, DescriptorBytes: []byte{1}, IsActive: true}
	sc2 := models.ProtoSchema{ProductID: prod.ID, VersionID: verPool.ID, Name: b2.TargetSchemaName, Version: 1, GitRepoID: &r2.ID, SourceBundleID: &b2.ID, SourceType: models.ProtoSourceGitPipeline, FileName: "s2.pb", FileSize: 32, DescriptorBytes: []byte{1}, IsActive: true}
	mustCreate(t, db, &sc1)
	mustCreate(t, db, &sc2)
	mustCreate(t, db, &models.ProtoOperation{ProductID: prod.ID, VersionID: verPool.ID, SchemaID: sc1.ID, ProtoFile: "order/v1/svc.proto", ProtoPackage: "order.v1", ProtoService: "OrderSvc", ServiceName: "order.v1.OrderSvc", Operation: "Get", IsActive: true})
	mustCreate(t, db, &models.ProtoOperation{ProductID: prod.ID, VersionID: verPool.ID, SchemaID: sc2.ID, ProtoFile: "legacy/fb.proto", ProtoPackage: "legacy.v1", ProtoService: "LegacySvc", ServiceName: "legacy.v1.LegacySvc", Operation: "Ping", IsActive: true})

	claimables, err := ListClaimableProtoServices(db, prod.ID)
	if err != nil {
		t.Fatalf("ListClaimableProtoServices failed: %v", err)
	}
	byName := map[string]ClaimableProtoServiceDTO{}
	for _, c := range claimables {
		byName[c.ServiceName] = c
	}
	if got := byName["order.v1.OrderSvc"]; got.DesignOwnerElementID == nil || *got.DesignOwnerElementID != mod.ID || got.OwnerMatchStatus != models.OwnerMatchStatusMatchedExact {
		t.Fatalf("expected OrderSvc design owner=%d MATCHED_EXACT, got %+v", mod.ID, got)
	}
	if got := byName["legacy.v1.LegacySvc"]; got.DesignOwnerElementID != nil || got.DesignOwnerSubsystemID == nil || *got.DesignOwnerSubsystemID != sub.ID || got.OwnerMatchStatus != models.OwnerMatchStatusMatchedSubsystemFallback || got.OwnerGapReason != models.OwnerGapReasonNoRepoModule {
		t.Fatalf("expected LegacySvc subsystem fallback=%d with nil module, got %+v", sub.ID, got)
	}

	catResp, err := ListUnifiedCatalogServices(ctx, db, CatalogServicesQuery{ProductID: prod.ID, Page: 1, PageSize: 25}, 1, true)
	if err != nil {
		t.Fatalf("ListUnifiedCatalogServices failed: %v", err)
	}
	uByName := map[string]UnifiedServiceCatalogDTO{}
	for _, it := range catResp.Items {
		uByName[it.ServiceName] = it
	}
	if got := uByName["order.v1.OrderSvc"]; got.DesignOwnerElementID == nil || *got.DesignOwnerElementID != mod.ID {
		t.Fatalf("expected catalog OrderSvc design owner=%d, got %+v", mod.ID, got)
	}
	if got := uByName["legacy.v1.LegacySvc"]; got.DesignOwnerElementID != nil || got.DesignOwnerSubsystemID == nil || *got.DesignOwnerSubsystemID != sub.ID {
		t.Fatalf("expected catalog LegacySvc subsystem fallback=%d, got %+v", sub.ID, got)
	}
}

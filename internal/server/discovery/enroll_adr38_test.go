package discovery

import (
	"context"
	"testing"

	"code-contract/internal/server/topology"
	"code-contract/internal/testutil"
	"code-contract/models"
	"code-contract/pkg/agentproto"
)

func TestEnroll_AutoClaimWithSupplyHint_ContractLibGuard_AndClaimLock(t *testing.T) {
	db := setupEnrollBaseDB(t)
	ctx := context.Background()

	// 1. 构造产品 -> 子系统 -> 模块（alpha 业务模块、beta 业务模块、lib 接口库模块）
	prod := models.PlatformArchElement{Identifier: "M65_PROD", NameCn: "M65产品", NameEn: "M65_PROD", Type: models.ArchElemTypeProduct}
	if err := db.Create(&prod).Error; err != nil {
		t.Fatalf("create prod: %v", err)
	}
	sub := models.PlatformArchElement{
		Identifier: "M65_SUB", NameCn: "M65子系统", NameEn: "M65_SUB",
		Type: models.ArchElemTypeSubsystem, ParentID: models.UintPtr(prod.ID),
	}
	if err := db.Create(&sub).Error; err != nil {
		t.Fatalf("create sub: %v", err)
	}
	grp := models.PlatformArchElement{
		Identifier: "M65_GRP", NameCn: "M65分组", NameEn: "M65_GRP",
		Type: models.ArchElemTypeGroup, ParentID: models.UintPtr(sub.ID),
	}
	if err := db.Create(&grp).Error; err != nil {
		t.Fatalf("create grp: %v", err)
	}

	repoAlphaID := uint(6501)
	repoBetaID := uint(6502)
	repoFallbackID := uint(6503)

	modAlpha := models.PlatformArchElement{
		Identifier: "MOD_ALPHA", NameCn: "Alpha业务模块", NameEn: "MOD_ALPHA",
		Type: models.ArchElemTypeModule, ParentID: models.UintPtr(grp.ID),
		RepoID: &repoAlphaID, Subdirectory: "services/alpha", Artifacts: "alpha_svr,libalpha_biz.so",
	}
	modBeta := models.PlatformArchElement{
		Identifier: "MOD_BETA", NameCn: "Beta业务模块", NameEn: "MOD_BETA",
		Type: models.ArchElemTypeModule, ParentID: models.UintPtr(grp.ID),
		RepoID: &repoBetaID, Subdirectory: "services/beta", Artifacts: "beta_svr",
	}
	modLib := models.PlatformArchElement{
		Identifier: "MOD_LIB", NameCn: "公共契约库", NameEn: "MOD_LIB",
		Type: models.ArchElemTypeModule, ParentID: models.UintPtr(grp.ID),
		RepoID: &repoAlphaID, Subdirectory: "services/lib",
	}
	for _, m := range []*models.PlatformArchElement{&modAlpha, &modBeta, &modLib} {
		if err := db.Create(m).Error; err != nil {
			t.Fatalf("create module %s: %v", m.Identifier, err)
		}
	}
	if err := db.Create(&models.ArchProfile{
		ProductID: prod.ID, ArchElementID: modLib.ID, ElementType: models.ArchElemTypeModule,
		ModuleKind: models.ModuleKindContractLib, Status: models.ArchProfileStatusActive,
	}).Error; err != nil {
		t.Fatalf("create CONTRACT_LIB profile: %v", err)
	}

	// 2. 构造 GitRepo / Bundle / Schema / ProtoOperation / 已物化 ProtoFile（含 MATCHED_EXACT 与 MATCHED_SUBSYSTEM_FALLBACK）
	verPool := testutil.EnsureDefaultVersion(t, db, prod.ID)
	pAlpha := uint64(repoAlphaID)
	pBeta := uint64(repoBetaID)
	pFb := uint64(repoFallbackID)
	grAlpha := models.GitRepo{ProductID: &prod.ID, VersionID: verPool.ID, PlatformRepoID: pAlpha, Name: "repo-alpha", SubsystemElementID: models.UintPtr(sub.ID)}
	grBeta := models.GitRepo{ProductID: &prod.ID, VersionID: verPool.ID, PlatformRepoID: pBeta, Name: "repo-beta", SubsystemElementID: models.UintPtr(sub.ID)}
	grFallback := models.GitRepo{ProductID: &prod.ID, VersionID: verPool.ID, PlatformRepoID: pFb, Name: "repo-fallback", SubsystemElementID: models.UintPtr(sub.ID)}
	for _, r := range []*models.GitRepo{&grAlpha, &grBeta, &grFallback} {
		if err := db.Create(r).Error; err != nil {
			t.Fatalf("create git repo %s: %v", r.Name, err)
		}
	}
	bdAlpha := models.GitProtoBundle{ProductID: prod.ID, VersionID: verPool.ID, GitRepoID: grAlpha.ID, BundleName: "alpha", TargetSchemaName: "alpha-schema", Category: models.ProtoCategoryBusiness}
	bdBeta := models.GitProtoBundle{ProductID: prod.ID, VersionID: verPool.ID, GitRepoID: grBeta.ID, BundleName: "beta", TargetSchemaName: "beta-schema", Category: models.ProtoCategoryBusiness}
	bdFb := models.GitProtoBundle{ProductID: prod.ID, VersionID: verPool.ID, GitRepoID: grFallback.ID, BundleName: "fb", TargetSchemaName: "fb-schema", Category: models.ProtoCategoryBusiness}
	for _, b := range []*models.GitProtoBundle{&bdAlpha, &bdBeta, &bdFb} {
		if err := db.Create(b).Error; err != nil {
			t.Fatalf("create bundle %s: %v", b.BundleName, err)
		}
	}

	scAlpha := models.ProtoSchema{ProductID: prod.ID, VersionID: verPool.ID, GitRepoID: &grAlpha.ID, SourceBundleID: &bdAlpha.ID, Name: "alpha-schema", Version: 1, Category: models.ProtoCategoryBusiness, FileName: "alpha.pb", FileSize: 32, DescriptorBytes: []byte{0x0a, 0x00}, IsActive: true}
	scBeta := models.ProtoSchema{ProductID: prod.ID, VersionID: verPool.ID, GitRepoID: &grBeta.ID, SourceBundleID: &bdBeta.ID, Name: "beta-schema", Version: 1, Category: models.ProtoCategoryBusiness, FileName: "beta.pb", FileSize: 32, DescriptorBytes: []byte{0x0a, 0x00}, IsActive: true}
	scFb := models.ProtoSchema{ProductID: prod.ID, VersionID: verPool.ID, GitRepoID: &grFallback.ID, SourceBundleID: &bdFb.ID, Name: "fb-schema", Version: 1, Category: models.ProtoCategoryBusiness, FileName: "fb.pb", FileSize: 32, DescriptorBytes: []byte{0x0a, 0x00}, IsActive: true}
	for _, s := range []*models.ProtoSchema{&scAlpha, &scBeta, &scFb} {
		if err := db.Create(s).Error; err != nil {
			t.Fatalf("create schema %s: %v", s.Name, err)
		}
	}

	// 同名短名 OrderService 同时存在于 alpha.v1 与 beta.v1
	ops := []models.ProtoOperation{
		{ProductID: prod.ID, VersionID: verPool.ID, SchemaID: scAlpha.ID, ProtoFile: "services/alpha/order.proto", ProtoPackage: "alpha.v1", ProtoService: "OrderService", ServiceName: "alpha.v1.OrderService", Operation: "Create", IsActive: true},
		{ProductID: prod.ID, VersionID: verPool.ID, SchemaID: scBeta.ID, ProtoFile: "services/beta/order.proto", ProtoPackage: "beta.v1", ProtoService: "OrderService", ServiceName: "beta.v1.OrderService", Operation: "Create", IsActive: true},
		{ProductID: prod.ID, VersionID: verPool.ID, SchemaID: scAlpha.ID, ProtoFile: "services/alpha/multi.proto", ProtoPackage: "alpha.v1", ProtoService: "MultiHostSvc", ServiceName: "alpha.v1.MultiHostSvc", Operation: "Ping", IsActive: true},
		{ProductID: prod.ID, VersionID: verPool.ID, SchemaID: scAlpha.ID, ProtoFile: "services/lib/shared.proto", ProtoPackage: "lib.v1", ProtoService: "SharedContractSvc", ServiceName: "lib.v1.SharedContractSvc", Operation: "Exec", IsActive: true},
		{ProductID: prod.ID, VersionID: verPool.ID, SchemaID: scFb.ID, ProtoFile: "legacy/fallback.proto", ProtoPackage: "fb.v1", ProtoService: "FallbackSvc", ServiceName: "fb.v1.FallbackSvc", Operation: "Run", IsActive: true},
	}
	for i := range ops {
		if err := db.Create(&ops[i]).Error; err != nil {
			t.Fatalf("create op %s: %v", ops[i].ServiceName, err)
		}
	}

	pfiles := []models.ProtoFile{
		{
			GitRepoID: grAlpha.ID, BundleID: bdAlpha.ID, TargetSchemaName: bdAlpha.TargetSchemaName,
			FilePath: "services/alpha/order.proto", RepoFilePath: "services/alpha/order.proto", CleanRelPath: "services/alpha/order.proto",
			OwnerElementID: models.UintPtr(modAlpha.ID), OwnerSubsystemElementID: models.UintPtr(sub.ID),
			OwnerMatchStatus: models.OwnerMatchStatusMatchedExact, OwnerMatchedSubdir: "services/alpha",
		},
		{
			GitRepoID: grBeta.ID, BundleID: bdBeta.ID, TargetSchemaName: bdBeta.TargetSchemaName,
			FilePath: "services/beta/order.proto", RepoFilePath: "services/beta/order.proto", CleanRelPath: "services/beta/order.proto",
			OwnerElementID: models.UintPtr(modBeta.ID), OwnerSubsystemElementID: models.UintPtr(sub.ID),
			OwnerMatchStatus: models.OwnerMatchStatusMatchedExact, OwnerMatchedSubdir: "services/beta",
		},
		{
			GitRepoID: grAlpha.ID, BundleID: bdAlpha.ID, TargetSchemaName: bdAlpha.TargetSchemaName,
			FilePath: "services/alpha/multi.proto", RepoFilePath: "services/alpha/multi.proto", CleanRelPath: "services/alpha/multi.proto",
			OwnerElementID: models.UintPtr(modAlpha.ID), OwnerSubsystemElementID: models.UintPtr(sub.ID),
			OwnerMatchStatus: models.OwnerMatchStatusMatchedExact, OwnerMatchedSubdir: "services/alpha",
		},
		{
			GitRepoID: grAlpha.ID, BundleID: bdAlpha.ID, TargetSchemaName: bdAlpha.TargetSchemaName,
			FilePath: "services/lib/shared.proto", RepoFilePath: "services/lib/shared.proto", CleanRelPath: "services/lib/shared.proto",
			OwnerElementID: models.UintPtr(modLib.ID), OwnerSubsystemElementID: models.UintPtr(sub.ID),
			OwnerMatchStatus: models.OwnerMatchStatusMatchedExact, OwnerMatchedSubdir: "services/lib",
		},
		{
			GitRepoID: grFallback.ID, BundleID: bdFb.ID, TargetSchemaName: bdFb.TargetSchemaName,
			FilePath: "legacy/fallback.proto", RepoFilePath: "legacy/fallback.proto", CleanRelPath: "legacy/fallback.proto",
			OwnerElementID: nil, OwnerSubsystemElementID: models.UintPtr(sub.ID),
			OwnerMatchStatus: models.OwnerMatchStatusMatchedSubsystemFallback, OwnerGapReason: models.OwnerGapReasonNoSubdir,
		},
	}
	for i := range pfiles {
		if err := db.Create(&pfiles[i]).Error; err != nil {
			t.Fatalf("create proto file %s: %v", pfiles[i].FilePath, err)
		}
	}

	// 3. 构造 Agent 与 2 个活跃进程：
	//    - proc1 (/opt/bin/alpha_svr + libalpha_biz.so)：发布 OrderService-Alpha（消歧 + 自动认领 + 补绑进程）、
	//      SharedContractSvc-Alpha（CONTRACT_LIB 拦截）、FallbackSvc-Alpha（SUBSYSTEM_FALLBACK 拦截）以及 MultiHostSvc-Host1
	//    - proc2 (/opt/bin/extra_svr)：也发布 MultiHostSvc-Host1（制造多宿主 O-3 拦截）
	agent := models.Agent{ProductID: prod.ID, Name: "m65-shared", Endpoint: "127.0.0.1:18650", Scope: models.ScopeShared, Status: models.AgentStatusOnline}
	if err := db.Create(&agent).Error; err != nil {
		t.Fatalf("create agent: %v", err)
	}
	report := &agentproto.CSGTopologyReport{
		DiscoveryMode: "CROSTCP_RPCMON",
		Services: []agentproto.CSGServiceInfo{
			{ServiceName: "OrderService-Alpha", Addr: "tcp://ipv4:127.0.0.1:28001", Transport: "TCP", ServerPID: 601, ServerProc: "alpha_svr", IsLocal: true},
			{ServiceName: "SharedContractSvc-Alpha", Addr: "tcp://ipv4:127.0.0.1:28001", Transport: "TCP", ServerPID: 601, ServerProc: "alpha_svr", IsLocal: true},
			{ServiceName: "FallbackSvc-Alpha", Addr: "tcp://ipv4:127.0.0.1:28001", Transport: "TCP", ServerPID: 601, ServerProc: "alpha_svr", IsLocal: true},
			{ServiceName: "MultiHostSvc-Shared", Addr: "tcp://ipv4:127.0.0.1:28001", Transport: "TCP", ServerPID: 601, ServerProc: "alpha_svr", IsLocal: true},
			{ServiceName: "MultiHostSvc-Shared", Addr: "tcp://ipv4:127.0.0.1:28002", Transport: "TCP", ServerPID: 602, ServerProc: "extra_svr", IsLocal: true},
		},
	}
	disc := []agentproto.DiscoveredProcess{
		{PID: 601, ListenPort: 28001, ExeName: "/opt/bin/alpha_svr", Cmdline: "/opt/bin/alpha_svr --port=28001", Transports: []string{"TCP"}, LoadedLibs: []string{"/opt/lib/libalpha_biz.so"}},
		{PID: 602, ListenPort: 28002, ExeName: "/opt/bin/extra_svr", Cmdline: "/opt/bin/extra_svr --port=28002", Transports: []string{"TCP"}},
	}
	fetcher := &routeByAgentFetcher{
		reports: map[uint64]*agentproto.CSGTopologyReport{agent.ID: report},
		procs:   map[uint64][]agentproto.DiscoveredProcess{agent.ID: disc},
	}
	liveSvc := NewLiveDiscoveryService(db, fetcher)
	live, err := liveSvc.GetLiveDiscovery(ctx, agent.ID, "", false, 1, true)
	if err != nil {
		t.Fatalf("GetLiveDiscovery failed: %v", err)
	}
	items := make([]EnrollItemInput, 0, len(live.Processes))
	for _, p := range live.Processes {
		items = append(items, EnrollItemInput{ProcessKey: p.ProcessKey})
	}

	res, err := Enroll(ctx, db, liveSvc, EnrollInput{
		AgentID:    agent.ID,
		Items:      items,
		OperatorID: 1,
		IsAdmin:    true,
	})
	if err != nil {
		t.Fatalf("Enroll failed: %v", err)
	}
	if res.DisambiguatedCount != 1 || res.AutoClaimedCount != 1 {
		t.Fatalf("expected DisambiguatedCount=1 and AutoClaimedCount=1, got %+v", res)
	}

	// 验证 OrderService-Alpha：通过 SupplyHint 消歧至 alpha.v1.OrderService，并同步自动认领到 modAlpha
	var orderSvc models.ModuleService
	if err := db.Where("product_id = ? AND service_name = ?", prod.ID, "OrderService-Alpha").First(&orderSvc).Error; err != nil {
		t.Fatalf("find OrderService-Alpha: %v", err)
	}
	if orderSvc.ProtoServiceName != "alpha.v1.OrderService" || orderSvc.ProtoMatchConfidence != models.ProtoMatchConfExact {
		t.Fatalf("expected alpha.v1.OrderService EXACT, got %+v", orderSvc)
	}
	if !orderSvc.IsClaimed() || *orderSvc.ModuleElementID != modAlpha.ID || !orderSvc.AutoClaimed || orderSvc.ClaimLocked {
		t.Fatalf("expected OrderService-Alpha auto_claimed=true claim_locked=false under modAlpha(%d), got %+v", modAlpha.ID, orderSvc)
	}

	// 验证单宿主绑定回填到 ModuleProcessBinding
	var alphaProc models.ArchProcess
	if err := db.Where("product_id = ? AND code = ?", prod.ID, "alpha_svr").First(&alphaProc).Error; err != nil {
		t.Fatalf("find alpha_svr arch process: %v", err)
	}
	var bindCnt int64
	db.Model(&models.ModuleProcessBinding{}).
		Where("product_id = ? AND module_element_id = ? AND arch_process_id = ?", prod.ID, modAlpha.ID, alphaProc.ID).
		Count(&bindCnt)
	if bindCnt != 1 {
		t.Fatalf("expected auto host binding between modAlpha and alpha_svr, count=%d", bindCnt)
	}

	// 验证 CONTRACT_LIB / MATCHED_SUBSYSTEM_FALLBACK / 多宿主 O-3 一律未自动认领
	for _, svcName := range []string{"SharedContractSvc-Alpha", "FallbackSvc-Alpha", "MultiHostSvc-Shared"} {
		var s models.ModuleService
		if err := db.Where("product_id = ? AND service_name = ?", prod.ID, svcName).First(&s).Error; err != nil {
			t.Fatalf("find %s: %v", svcName, err)
		}
		if s.IsClaimed() || s.AutoClaimed {
			t.Fatalf("guard violated: %s should NOT be auto-claimed, got %+v", svcName, s)
		}
	}

	// 验证 Unclaim 置 claim_locked=true 且后续重新 Enroll 不会再次自动认领
	if _, err := topology.UnclaimService(ctx, db, topology.Operator{UserID: 1, IsAdmin: true}, orderSvc.ID); err != nil {
		t.Fatalf("UnclaimService failed: %v", err)
	}
	var lockedOrder models.ModuleService
	_ = db.First(&lockedOrder, orderSvc.ID).Error
	if lockedOrder.IsClaimed() || !lockedOrder.ClaimLocked || lockedOrder.AutoClaimed {
		t.Fatalf("expected claim_locked=true after Unclaim, got %+v", lockedOrder)
	}

	ResetEnrollRateLimiter()
	live2, err := liveSvc.GetLiveDiscovery(ctx, agent.ID, "", true, 1, true)
	if err != nil {
		t.Fatalf("GetLiveDiscovery 2 failed: %v", err)
	}
	items2 := make([]EnrollItemInput, 0, len(live2.Processes))
	for _, p := range live2.Processes {
		items2 = append(items2, EnrollItemInput{ProcessKey: p.ProcessKey})
	}
	res2, err := Enroll(ctx, db, liveSvc, EnrollInput{
		AgentID:         agent.ID,
		Items:           items2,
		OperatorID:      1,
		IsAdmin:         true,
		BypassRateLimit: true,
	})
	if err != nil {
		t.Fatalf("re-Enroll failed: %v", err)
	}
	if res2.AutoClaimedCount != 0 {
		t.Fatalf("expected AutoClaimedCount=0 when claim_locked=true, got %+v", res2)
	}
	_ = db.First(&lockedOrder, orderSvc.ID).Error
	if lockedOrder.IsClaimed() || !lockedOrder.ClaimLocked {
		t.Fatalf("claim_locked service must never be re-claimed on subsequent Enroll: %+v", lockedOrder)
	}
}

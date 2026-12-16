package handlers_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"code-contract/config"
	"code-contract/internal/server/discovery"
	"code-contract/internal/server/topology"
	"code-contract/internal/testutil"
	"code-contract/models"
	"code-contract/pkg/agentproto"
)

func TestM65_Tier1cSupplyHint_AutoClaim_AndBindingConvergence_ADR38(t *testing.T) {
	discovery.ResetEnrollRateLimiter()
	r, db := setupRouterAndDB(t)
	_ = db.Model(&models.ModuleSetting{}).Where("setting_key = ?", "discovery.v2_enabled").Update("setting_val", "true").Error

	adminUser := createTestUserInDB(t, db, "m65_admin", config.AdminRole)
	adminToken := generateTestJWT(t, adminUser)

	// 1. 构建产品 -> 子系统 -> 业务模块（modAlpha, modBeta, modRepoRoot）+ CONTRACT_LIB 模块（modLib）
	prod := models.PlatformArchElement{Identifier: "M65_E2E_PROD", NameCn: "M65端到端产品", NameEn: "M65_E2E_PROD", Type: models.ArchElemTypeProduct}
	if err := db.Create(&prod).Error; err != nil {
		t.Fatalf("create prod: %v", err)
	}
	sub := models.PlatformArchElement{Identifier: "M65_E2E_SUB", NameCn: "交易子系统", NameEn: "M65_E2E_SUB", Type: models.ArchElemTypeSubsystem, ParentID: models.UintPtr(prod.ID)}
	if err := db.Create(&sub).Error; err != nil {
		t.Fatalf("create sub: %v", err)
	}
	grp := models.PlatformArchElement{Identifier: "M65_E2E_GRP", NameCn: "核心组", NameEn: "M65_E2E_GRP", Type: models.ArchElemTypeGroup, ParentID: models.UintPtr(sub.ID)}
	if err := db.Create(&grp).Error; err != nil {
		t.Fatalf("create grp: %v", err)
	}

	platAlpha, platBeta, platFb := uint(7501), uint(7502), uint(7503)
	modAlpha := models.PlatformArchElement{
		Identifier: "MOD_E2E_ALPHA", NameCn: "Alpha交易模块", NameEn: "MOD_E2E_ALPHA",
		Type: models.ArchElemTypeModule, ParentID: models.UintPtr(grp.ID),
		RepoID: &platAlpha, Subdirectory: "services/alpha", Artifacts: "alpha_e2e_svr,libalpha_e2e.so",
	}
	modBeta := models.PlatformArchElement{
		Identifier: "MOD_E2E_BETA", NameCn: "Beta账务模块", NameEn: "MOD_E2E_BETA",
		Type: models.ArchElemTypeModule, ParentID: models.UintPtr(grp.ID),
		RepoID: &platBeta, Subdirectory: "services/beta", Artifacts: "beta_e2e_svr",
	}
	modLib := models.PlatformArchElement{
		Identifier: "MOD_E2E_LIB", NameCn: "共享接口库", NameEn: "MOD_E2E_LIB",
		Type: models.ArchElemTypeModule, ParentID: models.UintPtr(grp.ID),
		RepoID: &platAlpha, Subdirectory: "services/lib",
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

	// 2. 构建 GitRepo / Bundle / Schema / 20 个 Alpha 业务服务（验证 >95% SQL-4 自动认领率）+ 同名冲突 + Lib + Fallback
	ver := testutil.EnsureDefaultVersion(t, db, prod.ID)
	grAlpha := models.GitRepo{ProductID: &prod.ID, VersionID: ver.ID, PlatformRepoID: uint64(platAlpha), Name: "alpha-repo", SubsystemElementID: models.UintPtr(sub.ID)}
	grBeta := models.GitRepo{ProductID: &prod.ID, VersionID: ver.ID, PlatformRepoID: uint64(platBeta), Name: "beta-repo", SubsystemElementID: models.UintPtr(sub.ID)}
	grFb := models.GitRepo{ProductID: &prod.ID, VersionID: ver.ID, PlatformRepoID: uint64(platFb), Name: "fb-repo", SubsystemElementID: models.UintPtr(sub.ID)}
	for _, gr := range []*models.GitRepo{&grAlpha, &grBeta, &grFb} {
		if err := db.Create(gr).Error; err != nil {
			t.Fatalf("create git repo %s: %v", gr.Name, err)
		}
	}
	bdAlpha := models.GitProtoBundle{ProductID: prod.ID, VersionID: ver.ID, GitRepoID: grAlpha.ID, BundleName: "alpha", TargetSchemaName: "alpha-e2e", Category: models.ProtoCategoryBusiness}
	bdBeta := models.GitProtoBundle{ProductID: prod.ID, VersionID: ver.ID, GitRepoID: grBeta.ID, BundleName: "beta", TargetSchemaName: "beta-e2e", Category: models.ProtoCategoryBusiness}
	bdFb := models.GitProtoBundle{ProductID: prod.ID, VersionID: ver.ID, GitRepoID: grFb.ID, BundleName: "fb", TargetSchemaName: "fb-e2e", Category: models.ProtoCategoryBusiness}
	for _, bd := range []*models.GitProtoBundle{&bdAlpha, &bdBeta, &bdFb} {
		if err := db.Create(bd).Error; err != nil {
			t.Fatalf("create bundle %s: %v", bd.BundleName, err)
		}
	}
	scAlpha := models.ProtoSchema{ProductID: prod.ID, VersionID: ver.ID, GitRepoID: &grAlpha.ID, SourceBundleID: &bdAlpha.ID, Name: "alpha-e2e", Version: 1, Category: models.ProtoCategoryBusiness, FileName: "alpha.pb", FileSize: 32, DescriptorBytes: []byte{0x0a, 0x00}, IsActive: true}
	scBeta := models.ProtoSchema{ProductID: prod.ID, VersionID: ver.ID, GitRepoID: &grBeta.ID, SourceBundleID: &bdBeta.ID, Name: "beta-e2e", Version: 1, Category: models.ProtoCategoryBusiness, FileName: "beta.pb", FileSize: 32, DescriptorBytes: []byte{0x0a, 0x00}, IsActive: true}
	scFb := models.ProtoSchema{ProductID: prod.ID, VersionID: ver.ID, GitRepoID: &grFb.ID, SourceBundleID: &bdFb.ID, Name: "fb-e2e", Version: 1, Category: models.ProtoCategoryBusiness, FileName: "fb.pb", FileSize: 32, DescriptorBytes: []byte{0x0a, 0x00}, IsActive: true}
	for _, sc := range []*models.ProtoSchema{&scAlpha, &scBeta, &scFb} {
		if err := db.Create(sc).Error; err != nil {
			t.Fatalf("create schema %s: %v", sc.Name, err)
		}
	}

	var liveServices []agentproto.CSGServiceInfo
	for i := 1; i <= 20; i++ {
		shortName := fmt.Sprintf("AlphaBiz%02dService", i)
		if i == 1 {
			shortName = "SharedDupNameService" // 同名短名同时存在 beta
		}
		fullAlpha := fmt.Sprintf("alpha.v1.%s", shortName)
		relPath := fmt.Sprintf("services/alpha/svc_%02d.proto", i)
		_ = db.Create(&models.ProtoOperation{
			ProductID: prod.ID, VersionID: ver.ID, SchemaID: scAlpha.ID, ProtoFile: relPath,
			ProtoPackage: "alpha.v1", ProtoService: shortName, ServiceName: fullAlpha, Operation: "DoWork", IsActive: true,
		}).Error
		_ = db.Create(&models.ProtoFile{
			GitRepoID: grAlpha.ID, BundleID: bdAlpha.ID, TargetSchemaName: bdAlpha.TargetSchemaName,
			FilePath: relPath, RepoFilePath: relPath, CleanRelPath: relPath,
			OwnerElementID: models.UintPtr(modAlpha.ID), OwnerSubsystemElementID: models.UintPtr(sub.ID),
			OwnerMatchStatus: models.OwnerMatchStatusMatchedExact, OwnerMatchedSubdir: "services/alpha",
		}).Error
		liveServices = append(liveServices, agentproto.CSGServiceInfo{
			ServiceName: shortName + "-AlphaInst",
			Addr:        "tcp://ipv4:127.0.0.1:28101",
			Transport:   "TCP",
			ServerPID:   7101,
			ServerProc:  "alpha_e2e_svr",
			IsLocal:     true,
		})
	}

	// 同名短名 SharedDupNameService 在 beta 存在冲突定义
	_ = db.Create(&models.ProtoOperation{
		ProductID: prod.ID, VersionID: ver.ID, SchemaID: scBeta.ID, ProtoFile: "services/beta/dup.proto",
		ProtoPackage: "beta.v1", ProtoService: "SharedDupNameService", ServiceName: "beta.v1.SharedDupNameService", Operation: "DoWork", IsActive: true,
	}).Error
	_ = db.Create(&models.ProtoFile{
		GitRepoID: grBeta.ID, BundleID: bdBeta.ID, TargetSchemaName: bdBeta.TargetSchemaName,
		FilePath: "services/beta/dup.proto", RepoFilePath: "services/beta/dup.proto", CleanRelPath: "services/beta/dup.proto",
		OwnerElementID: models.UintPtr(modBeta.ID), OwnerSubsystemElementID: models.UintPtr(sub.ID),
		OwnerMatchStatus: models.OwnerMatchStatusMatchedExact, OwnerMatchedSubdir: "services/beta",
	}).Error

	// CONTRACT_LIB 与 MATCHED_SUBSYSTEM_FALLBACK 护栏对象
	_ = db.Create(&models.ProtoOperation{
		ProductID: prod.ID, VersionID: ver.ID, SchemaID: scAlpha.ID, ProtoFile: "services/lib/lib_api.proto",
		ProtoPackage: "lib.v1", ProtoService: "LibOnlyService", ServiceName: "lib.v1.LibOnlyService", Operation: "Call", IsActive: true,
	}).Error
	_ = db.Create(&models.ProtoFile{
		GitRepoID: grAlpha.ID, BundleID: bdAlpha.ID, TargetSchemaName: bdAlpha.TargetSchemaName,
		FilePath: "services/lib/lib_api.proto", RepoFilePath: "services/lib/lib_api.proto", CleanRelPath: "services/lib/lib_api.proto",
		OwnerElementID: models.UintPtr(modLib.ID), OwnerSubsystemElementID: models.UintPtr(sub.ID),
		OwnerMatchStatus: models.OwnerMatchStatusMatchedExact, OwnerMatchedSubdir: "services/lib",
	}).Error

	_ = db.Create(&models.ProtoOperation{
		ProductID: prod.ID, VersionID: ver.ID, SchemaID: scFb.ID, ProtoFile: "legacy/fb_only.proto",
		ProtoPackage: "fb.v1", ProtoService: "SubFallbackOnlyService", ServiceName: "fb.v1.SubFallbackOnlyService", Operation: "Ping", IsActive: true,
	}).Error
	_ = db.Create(&models.ProtoFile{
		GitRepoID: grFb.ID, BundleID: bdFb.ID, TargetSchemaName: bdFb.TargetSchemaName,
		FilePath: "legacy/fb_only.proto", RepoFilePath: "legacy/fb_only.proto", CleanRelPath: "legacy/fb_only.proto",
		OwnerElementID: nil, OwnerSubsystemElementID: models.UintPtr(sub.ID),
		OwnerMatchStatus: models.OwnerMatchStatusMatchedSubsystemFallback, OwnerGapReason: models.OwnerGapReasonNoSubdir,
	}).Error

	liveServices = append(liveServices,
		agentproto.CSGServiceInfo{ServiceName: "LibOnlyService-Inst", Addr: "tcp://ipv4:127.0.0.1:28101", Transport: "TCP", ServerPID: 7101, ServerProc: "alpha_e2e_svr", IsLocal: true},
		agentproto.CSGServiceInfo{ServiceName: "SubFallbackOnlyService-Inst", Addr: "tcp://ipv4:127.0.0.1:28101", Transport: "TCP", ServerPID: 7101, ServerProc: "alpha_e2e_svr", IsLocal: true},
	)

	topo := agentproto.CSGTopologyReport{
		DiscoveryMode: "CROSTCP_RPCMON",
		Services:      liveServices,
		Subscriptions: []agentproto.CSGSubscription{
			{ClientPID: 7102, ClientProc: "beta_e2e_svr", ClientAddr: "127.0.0.1", ServiceName: "AlphaBiz02Service-AlphaInst", IsLocal: true},
		},
	}
	procs := []agentproto.DiscoveredProcess{
		{PID: 7101, ListenPort: 28101, ExeName: "/opt/bin/alpha_e2e_svr", Cmdline: "/opt/bin/alpha_e2e_svr --port=28101", Transports: []string{"TCP"}, LoadedLibs: []string{"/opt/lib/libalpha_e2e.so"}},
		// 第二个纯匹配通道进程：用于验证三通道 HIGH 绑定自动收敛及删绑后 ignored_binding_recs 锁定
		{PID: 7102, ListenPort: 28102, ExeName: "/opt/bin/beta_e2e_svr", Cmdline: "/opt/bin/beta_e2e_svr --port=28102", Transports: []string{"TCP"}},
	}
	agentSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch req.URL.Path {
		case "/agent/v1/csg/topology":
			_ = json.NewEncoder(w).Encode(topo)
		case "/agent/v1/processes/discover":
			_ = json.NewEncoder(w).Encode(map[string]any{"items": procs})
		default:
			http.NotFound(w, req)
		}
	}))
	defer agentSrv.Close()

	agent := models.Agent{ProductID: prod.ID, Name: "m65-e2e-agent", Endpoint: agentSrv.URL, Scope: models.ScopeShared, Status: models.AgentStatusOnline}
	if err := db.Create(&agent).Error; err != nil {
		t.Fatalf("create agent: %v", err)
	}

	// 3. 通过 HTTP GET /api/discovery/live + POST /api/discovery/enroll 纳管全部 2 个进程
	liveW := doProdReq(r, http.MethodGet, fmt.Sprintf("/api/discovery/live?agent_id=%d", agent.ID), adminToken, prod.ID, nil)
	if liveW.Code != http.StatusOK {
		t.Fatalf("GET /api/discovery/live failed: %d %s", liveW.Code, liveW.Body.String())
	}
	var liveBody struct {
		Processes []struct {
			ProcessKey string `json:"process_key"`
		} `json:"processes"`
	}
	_ = json.Unmarshal(liveW.Body.Bytes(), &liveBody)
	if len(liveBody.Processes) != 2 {
		t.Fatalf("expected 2 discovered processes, got %d", len(liveBody.Processes))
	}

	enrollItems := make([]map[string]any, 0, len(liveBody.Processes))
	for _, p := range liveBody.Processes {
		enrollItems = append(enrollItems, map[string]any{"process_key": p.ProcessKey})
	}
	enrollW := doProdReq(r, http.MethodPost, "/api/discovery/enroll", adminToken, prod.ID, map[string]any{
		"agent_id": agent.ID,
		"items":    enrollItems,
	})
	if enrollW.Code != http.StatusOK {
		t.Fatalf("POST /api/discovery/enroll failed: %d %s", enrollW.Code, enrollW.Body.String())
	}
	var enrollResp struct {
		DisambiguatedCount    int `json:"disambiguated_count"`
		AutoClaimedCount      int `json:"auto_claimed_count"`
		AutoBoundProcessCount int `json:"auto_bound_process_count"`
	}
	_ = json.Unmarshal(enrollW.Body.Bytes(), &enrollResp)
	if enrollResp.DisambiguatedCount != 1 || enrollResp.AutoClaimedCount != 20 {
		t.Fatalf("expected DisambiguatedCount=1 and AutoClaimedCount=20 (>95%% SQL-4 coverage), got %+v", enrollResp)
	}

	// 4. 断言 SharedDupNameService-AlphaInst 被消歧到 alpha.v1 且 auto_claimed=true，Lib/Fallback 未被自动认领
	var dupSvc, libSvc, fbSvc models.ModuleService
	_ = db.Where("product_id = ? AND service_name = ?", prod.ID, "SharedDupNameService-AlphaInst").First(&dupSvc).Error
	_ = db.Where("product_id = ? AND service_name = ?", prod.ID, "LibOnlyService-Inst").First(&libSvc).Error
	_ = db.Where("product_id = ? AND service_name = ?", prod.ID, "SubFallbackOnlyService-Inst").First(&fbSvc).Error
	if dupSvc.ProtoServiceName != "alpha.v1.SharedDupNameService" || !dupSvc.AutoClaimed || !dupSvc.IsClaimed() {
		t.Fatalf("expected SharedDupNameService-AlphaInst disambiguated & auto_claimed=true, got %+v", dupSvc)
	}
	if libSvc.IsClaimed() || libSvc.AutoClaimed {
		t.Fatalf("CONTRACT_LIB service must never auto-claim: %+v", libSvc)
	}
	if fbSvc.IsClaimed() || fbSvc.AutoClaimed {
		t.Fatalf("MATCHED_SUBSYSTEM_FALLBACK service must never auto-claim: %+v", fbSvc)
	}

	// 5. 校验 GET /api/catalog/services 与 GET /api/arch/inbox 透出 auto_claimed 及自动收敛汇总
	catW := doProdReq(r, http.MethodGet, "/api/catalog/services?search=SharedDupNameService-AlphaInst", adminToken, prod.ID, nil)
	if catW.Code != http.StatusOK {
		t.Fatalf("GET /api/catalog/services failed: %d", catW.Code)
	}
	var catBody struct {
		Items []struct {
			ID          uint64 `json:"id"`
			AutoClaimed bool   `json:"auto_claimed"`
			ClaimLocked bool   `json:"claim_locked"`
		} `json:"items"`
	}
	_ = json.Unmarshal(catW.Body.Bytes(), &catBody)
	if len(catBody.Items) != 1 || !catBody.Items[0].AutoClaimed || catBody.Items[0].ClaimLocked {
		t.Fatalf("expected catalog item auto_claimed=true claim_locked=false, got %+v", catBody.Items)
	}

	inboxW := doProdReq(r, http.MethodGet, "/api/arch/inbox", adminToken, prod.ID, nil)
	if inboxW.Code != http.StatusOK {
		t.Fatalf("GET /api/arch/inbox failed: %d", inboxW.Code)
	}
	var inboxBody struct {
		Summary struct {
			AutoClaimedCount      int `json:"auto_claimed_count"`
			AutoBoundProcessCount int `json:"auto_bound_process_count"`
		} `json:"summary"`
	}
	_ = json.Unmarshal(inboxW.Body.Bytes(), &inboxBody)
	if inboxBody.Summary.AutoClaimedCount != 20 || inboxBody.Summary.AutoBoundProcessCount < 2 {
		t.Fatalf("expected inbox summary auto_claimed_count=20 & auto_bound_process_count>=2, got %+v", inboxBody.Summary)
	}

	// 6. 人工 Unclaim HTTP 接口置 claim_locked=true，再次 Enroll 不会重新认领
	uncW := doProdReq(r, http.MethodPost, "/api/arch/services/unclaim", adminToken, prod.ID, map[string]any{
		"service_id": dupSvc.ID,
	})
	if uncW.Code != http.StatusOK {
		t.Fatalf("POST unclaim failed: %d %s", uncW.Code, uncW.Body.String())
	}
	discovery.ResetEnrollRateLimiter()
	reEnrollW := doProdReq(r, http.MethodPost, "/api/discovery/enroll", adminToken, prod.ID, map[string]any{
		"agent_id": agent.ID,
		"items":    enrollItems,
	})
	if reEnrollW.Code != http.StatusOK {
		t.Fatalf("re-enroll failed: %d %s", reEnrollW.Code, reEnrollW.Body.String())
	}
	_ = db.First(&dupSvc, dupSvc.ID).Error
	if dupSvc.IsClaimed() || !dupSvc.ClaimLocked {
		t.Fatalf("expected unclaim lock to survive re-enroll, got %+v", dupSvc)
	}

	// 验证 catalog 返回 claim_locked=true 且 auto_claimed=false
	catLockedW := doProdReq(r, http.MethodGet, "/api/catalog/services?search=SharedDupNameService-AlphaInst", adminToken, prod.ID, nil)
	var catLockedBody struct {
		Items []struct {
			ID          uint64 `json:"id"`
			AutoClaimed bool   `json:"auto_claimed"`
			ClaimLocked bool   `json:"claim_locked"`
		} `json:"items"`
	}
	_ = json.Unmarshal(catLockedW.Body.Bytes(), &catLockedBody)
	if len(catLockedBody.Items) != 1 || catLockedBody.Items[0].AutoClaimed || !catLockedBody.Items[0].ClaimLocked {
		t.Fatalf("expected catalog item claim_locked=true & auto_claimed=false after unclaim, got %+v", catLockedBody.Items)
	}

	// 7. 删除 beta_e2e_svr 的自动绑定 -> 写入 ignored_binding_recs -> 再次自动收敛零重绑
	var betaBinding models.ModuleProcessBinding
	if err := db.Where("product_id = ? AND module_element_id = ?", prod.ID, modBeta.ID).First(&betaBinding).Error; err != nil {
		t.Fatalf("expected modBeta auto-bound to beta_e2e_svr: %v", err)
	}
	delW := doProdReq(r, http.MethodDelete, fmt.Sprintf("/api/arch/bindings/%d", betaBinding.ID), adminToken, prod.ID, nil)
	if delW.Code != http.StatusOK {
		t.Fatalf("DELETE /api/arch/bindings/%d failed: %d %s", betaBinding.ID, delW.Code, delW.Body.String())
	}
	convRes, err := topology.AutoConvergeHighConfProcessBindings(context.Background(), db, prod.ID, adminUser.ID)
	if err != nil {
		t.Fatalf("AutoConvergeHighConfProcessBindings after delete failed: %v", err)
	}
	if convRes.CreatedCount != 0 || convRes.SkippedIgnoredCount < 1 {
		t.Fatalf("expected deleted binding locked in ignored_binding_recs, got %+v", convRes)
	}
}

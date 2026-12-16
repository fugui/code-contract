package contract_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	commonAuth "code-common/backend/auth"
	"code-contract/config"
	"code-contract/handlers"
	"code-contract/internal/server/discovery"
	"code-contract/internal/testutil"
	"code-contract/models"
	"code-contract/pkg/agentproto"

	"github.com/gin-gonic/gin"
	"gorm.io/datatypes"
)

// TestSC39_ProtoOwnershipToAutomatedTopologyEndToEnd 端到端贯通 ADR-38 (M64 -> M65 -> M66)：
// ① Proto Ownership Reconcile（精确匹配 + 子系统回退 + 幂等）
// ② Discovery Live SupplyHint + Enroll（自动认领 + 进程高置信收敛）
// ③ 逻辑依赖自动合成 AUTO_CSG_SYNTH + /api/arch/topology/graph
// ④ /api/topology/schema-imports 只读跨模块引用图层（零污染 ModuleDependency）
// ⑤ /api/arch/dependency-suggestions/decide 逻辑边 IGNORE 锁定并在重纳管后持续抑制
func TestSC39_ProtoOwnershipToAutomatedTopologyEndToEnd(t *testing.T) {
	discovery.ResetEnrollRateLimiter()
	db := testutil.SetupContractDB(t)

	origDB := models.DB
	origCfg := config.AppConfig
	t.Cleanup(func() {
		models.DB = origDB
		config.AppConfig = origCfg
	})
	models.DB = db
	config.AppConfig = config.Config{
		Auth: config.AuthSection{
			JWTSecret: "sc39-e2e-jwt-secret-key-0123456789",
		},
	}

	_ = db.Model(&models.ModuleSetting{}).Where("setting_key = ?", "discovery.v2_enabled").Update("setting_val", "true").Error

	// 1. 构建管理员用户与产品架构树
	adminRoles, _ := json.Marshal([]string{config.AdminRole})
	adminUser := models.User{
		Username: "sc39_admin", Name: "SC39管理员", Email: "sc39_admin@example.com",
		IsActive: true, Roles: datatypes.JSON(adminRoles),
	}
	if err := db.Create(&adminUser).Error; err != nil {
		t.Fatalf("创建测试用户失败: %v", err)
	}
	adminJWT, err := commonAuth.GenerateToken(
		adminUser.ID, adminUser.Username, adminUser.Email, adminUser.Name,
		true, []string{config.AdminRole}, config.AppConfig.Auth.JWTSecret, time.Hour,
	)
	if err != nil {
		t.Fatalf("签发 JWT 失败: %v", err)
	}

	prod := models.PlatformArchElement{
		Identifier: "SC39_PROD", NameCn: "SC39自动化产品", NameEn: "SC39_PROD", Type: models.ArchElemTypeProduct,
	}
	if err := db.Create(&prod).Error; err != nil {
		t.Fatalf("create prod: %v", err)
	}
	ver := testutil.EnsureDefaultVersion(t, db, prod.ID)
	subRepoID := uint(8103)
	sub := models.PlatformArchElement{
		Identifier: "SC39_SUB", NameCn: "SC39核心子系统", NameEn: "SC39_SUB",
		Type: models.ArchElemTypeSubsystem, ParentID: models.UintPtr(prod.ID), RepoID: &subRepoID,
	}
	if err := db.Create(&sub).Error; err != nil {
		t.Fatalf("create sub: %v", err)
	}
	grp := models.PlatformArchElement{
		Identifier: "SC39_GRP", NameCn: "SC39业务组", NameEn: "SC39_GRP",
		Type: models.ArchElemTypeGroup, ParentID: models.UintPtr(sub.ID),
	}
	if err := db.Create(&grp).Error; err != nil {
		t.Fatalf("create grp: %v", err)
	}

	repoConsumerID, repoProviderID := uint(8101), uint(8102)
	modConsumer := models.PlatformArchElement{
		Identifier: "SC39_MOD_CONSUMER", NameCn: "订单消费模块", NameEn: "SC39_MOD_CONSUMER",
		Type: models.ArchElemTypeModule, ParentID: models.UintPtr(grp.ID),
		RepoID: &repoConsumerID, Subdirectory: "services/consumer", Artifacts: "consumer_svr",
	}
	modProvider := models.PlatformArchElement{
		Identifier: "SC39_MOD_PROVIDER", NameCn: "支付提供模块", NameEn: "SC39_MOD_PROVIDER",
		Type: models.ArchElemTypeModule, ParentID: models.UintPtr(grp.ID),
		RepoID: &repoProviderID, Subdirectory: "services/provider", Artifacts: "provider_svr",
	}
	for _, m := range []*models.PlatformArchElement{&modConsumer, &modProvider} {
		if err := db.Create(m).Error; err != nil {
			t.Fatalf("create module %s: %v", m.Identifier, err)
		}
	}

	// 高层 modConsumer(LayerLevel=2) -> 低层 modProvider(LayerLevel=1) 合法分层方向
	for _, p := range []models.ArchProfile{
		{ProductID: prod.ID, ArchElementID: modConsumer.ID, ElementType: models.ArchElemTypeModule, Status: models.ArchProfileStatusActive, LayerLevel: 2},
		{ProductID: prod.ID, ArchElementID: modProvider.ID, ElementType: models.ArchElemTypeModule, Status: models.ArchProfileStatusActive, LayerLevel: 1},
	} {
		if err := db.Create(&p).Error; err != nil {
			t.Fatalf("create profile: %v", err)
		}
	}

	gov := models.ProtoGovernanceConfig{
		VersionID:    ver.ID,
		ProductID:    prod.ID,
		Revision:     1,
		ConfigSHA256: "sc39-auto-dep-on",
		IsActive:     true,
		ConfigJSON:   datatypes.JSON(`{"version":"v2","global":{"ownership_attribution":{"auto_synthesize_single_module_dep":true}}}`),
	}
	if err := db.Create(&gov).Error; err != nil {
		t.Fatalf("create ProtoGovernanceConfig: %v", err)
	}

	// 2. 构建 GitRepo / Bundle / Schema / ProtoFile (含跨模块 ImportsJSON) / ProtoOperation
	grConsumer := models.GitRepo{VersionID: ver.ID, ProductID: &prod.ID, PlatformRepoID: uint64(repoConsumerID), Name: "consumer-repo", SubsystemElementID: models.UintPtr(sub.ID)}
	grProvider := models.GitRepo{VersionID: ver.ID, ProductID: &prod.ID, PlatformRepoID: uint64(repoProviderID), Name: "provider-repo", SubsystemElementID: models.UintPtr(sub.ID)}
	grFallback := models.GitRepo{VersionID: ver.ID, ProductID: &prod.ID, PlatformRepoID: uint64(subRepoID), Name: "fallback-repo", SubsystemElementID: models.UintPtr(sub.ID)}
	for _, gr := range []*models.GitRepo{&grConsumer, &grProvider, &grFallback} {
		if err := db.Create(gr).Error; err != nil {
			t.Fatalf("create git repo: %v", err)
		}
	}
	bdConsumer := models.GitProtoBundle{VersionID: ver.ID, ProductID: prod.ID, GitRepoID: grConsumer.ID, BundleName: "consumer", TargetSchemaName: "sc39-consumer", Category: models.ProtoCategoryBusiness}
	bdProvider := models.GitProtoBundle{VersionID: ver.ID, ProductID: prod.ID, GitRepoID: grProvider.ID, BundleName: "provider", TargetSchemaName: "sc39-provider", Category: models.ProtoCategoryBusiness}
	bdFallback := models.GitProtoBundle{VersionID: ver.ID, ProductID: prod.ID, GitRepoID: grFallback.ID, BundleName: "fallback", TargetSchemaName: "sc39-fallback", Category: models.ProtoCategoryBusiness}
	for _, bd := range []*models.GitProtoBundle{&bdConsumer, &bdProvider, &bdFallback} {
		if err := db.Create(bd).Error; err != nil {
			t.Fatalf("create bundle: %v", err)
		}
	}

	scConsumer := models.ProtoSchema{VersionID: ver.ID, ProductID: prod.ID, GitRepoID: &grConsumer.ID, SourceBundleID: &bdConsumer.ID, Name: "sc39-consumer", Version: 1, Category: models.ProtoCategoryBusiness, FileName: "consumer.pb", FileSize: 32, DescriptorBytes: []byte{0x0a, 0x00}, IsActive: true}
	scProvider := models.ProtoSchema{VersionID: ver.ID, ProductID: prod.ID, GitRepoID: &grProvider.ID, SourceBundleID: &bdProvider.ID, Name: "sc39-provider", Version: 1, Category: models.ProtoCategoryBusiness, FileName: "provider.pb", FileSize: 32, DescriptorBytes: []byte{0x0a, 0x00}, IsActive: true}
	for _, sc := range []*models.ProtoSchema{&scConsumer, &scProvider} {
		if err := db.Create(sc).Error; err != nil {
			t.Fatalf("create schema: %v", err)
		}
	}

	importsRaw, _ := json.Marshal([]string{"services/provider/pay.proto"})
	pfConsumer := models.ProtoFile{
		GitRepoID: grConsumer.ID, BundleID: bdConsumer.ID, TargetSchemaName: bdConsumer.TargetSchemaName,
		FilePath: "services/consumer/order.proto", RepoFilePath: "services/consumer/order.proto",
		ImportsJSON: datatypes.JSON(importsRaw),
	}
	pfProvider := models.ProtoFile{
		GitRepoID: grProvider.ID, BundleID: bdProvider.ID, TargetSchemaName: bdProvider.TargetSchemaName,
		FilePath: "services/provider/pay.proto", RepoFilePath: "services/provider/pay.proto",
	}
	pfFallback := models.ProtoFile{
		GitRepoID: grFallback.ID, BundleID: bdFallback.ID, TargetSchemaName: bdFallback.TargetSchemaName,
		FilePath: "legacy/shared.proto", RepoFilePath: "legacy/shared.proto",
	}
	for _, pf := range []*models.ProtoFile{&pfConsumer, &pfProvider, &pfFallback} {
		if err := db.Create(pf).Error; err != nil {
			t.Fatalf("create proto file: %v", err)
		}
	}

	if err := db.Create(&models.ProtoOperation{
		VersionID: ver.ID, ProductID: prod.ID, SchemaID: scProvider.ID, ProtoFile: "services/provider/pay.proto",
		ProtoPackage: "pay.v1", ProtoService: "PaymentService", ServiceName: "pay.v1.PaymentService", Operation: "Pay", IsActive: true,
	}).Error; err != nil {
		t.Fatalf("create proto operation: %v", err)
	}

	// 3. 启动真实 Gin 路由
	gin.SetMode(gin.TestMode)
	r := gin.New()
	handlers.RegisterAPIRoutes(r)

	doReq := func(method, path string, body any) *httptest.ResponseRecorder {
		var rd *bytes.Reader
		if body != nil {
			raw, _ := json.Marshal(body)
			rd = bytes.NewReader(raw)
		} else {
			rd = bytes.NewReader(nil)
		}
		req := httptest.NewRequest(method, path, rd)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		req.Header.Set("Authorization", "Bearer "+adminJWT)
		req.Header.Set("X-Product-Id", fmt.Sprintf("%d", prod.ID))
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	// =========================================================================
	// M64: 设计期 Proto 归属物化与缺口识别
	// =========================================================================
	wRec := doReq(http.MethodPost, "/api/proto-ownership/reconcile", map[string]any{})
	if wRec.Code != http.StatusOK {
		t.Fatalf("POST /api/proto-ownership/reconcile failed: %d %s", wRec.Code, wRec.Body.String())
	}
	var recCheckConsumer, recCheckProvider, recCheckFallback models.ProtoFile
	_ = db.First(&recCheckConsumer, pfConsumer.ID).Error
	_ = db.First(&recCheckProvider, pfProvider.ID).Error
	_ = db.First(&recCheckFallback, pfFallback.ID).Error
	if recCheckConsumer.OwnerMatchStatus != models.OwnerMatchStatusMatchedExact || recCheckConsumer.OwnerElementID == nil || *recCheckConsumer.OwnerElementID != modConsumer.ID {
		t.Fatalf("pfConsumer 归属物化异常: %+v", recCheckConsumer)
	}
	if recCheckProvider.OwnerMatchStatus != models.OwnerMatchStatusMatchedExact || recCheckProvider.OwnerElementID == nil || *recCheckProvider.OwnerElementID != modProvider.ID {
		t.Fatalf("pfProvider 归属物化异常: %+v", recCheckProvider)
	}
	if recCheckFallback.OwnerMatchStatus != models.OwnerMatchStatusMatchedSubsystemFallback || recCheckFallback.OwnerSubsystemElementID == nil || *recCheckFallback.OwnerSubsystemElementID != sub.ID {
		t.Fatalf("pfFallback 子系统回退物化异常: %+v", recCheckFallback)
	}

	// 二次对账幂等性
	wRec2 := doReq(http.MethodPost, "/api/proto-ownership/reconcile", map[string]any{})
	if wRec2.Code != http.StatusOK {
		t.Fatalf("二次 reconcile 失败: %d %s", wRec2.Code, wRec2.Body.String())
	}

	wGaps := doReq(http.MethodGet, "/api/proto-ownership/gaps", nil)
	if wGaps.Code != http.StatusOK {
		t.Fatalf("GET /api/proto-ownership/gaps failed: %d %s", wGaps.Code, wGaps.Body.String())
	}
	var gapsBody struct {
		Summary struct {
			TotalGapFiles          int `json:"total_gap_files"`
			SubsystemFallbackFiles int `json:"subsystem_fallback_files"`
			MatchedExactFiles      int `json:"matched_exact_files"`
		} `json:"summary"`
	}
	_ = json.Unmarshal(wGaps.Body.Bytes(), &gapsBody)
	if gapsBody.Summary.TotalGapFiles != 1 || gapsBody.Summary.SubsystemFallbackFiles != 1 || gapsBody.Summary.MatchedExactFiles != 2 {
		t.Fatalf("期望 1 条子系统回退缺口与 2 条精确归属，实际 body=%s", wGaps.Body.String())
	}

	// =========================================================================
	// M65: 运行期 L1 Live SupplyHint + Enroll（自动认领 + 进程绑定自动收敛）
	// =========================================================================
	topo := agentproto.CSGTopologyReport{
		DiscoveryMode: "CROSTCP_RPCMON",
		Services: []agentproto.CSGServiceInfo{
			{
				ServiceName: "PaymentService-ProdInst",
				Addr:        "tcp://ipv4:127.0.0.1:29101",
				Transport:   "TCP",
				ServerPID:   9101,
				ServerProc:  "provider_svr",
				IsLocal:     true,
			},
		},
		Subscriptions: []agentproto.CSGSubscription{
			{
				ClientPID:   9102,
				ClientProc:  "consumer_svr",
				ClientAddr:  "127.0.0.1",
				ServiceName: "PaymentService-ProdInst",
				IsLocal:     true,
			},
		},
	}
	procs := []agentproto.DiscoveredProcess{
		{PID: 9101, ListenPort: 29101, ExeName: "/opt/bin/provider_svr", Cmdline: "/opt/bin/provider_svr --port=29101", Transports: []string{"TCP"}},
		{PID: 9102, ListenPort: 0, ExeName: "/opt/bin/consumer_svr", Cmdline: "/opt/bin/consumer_svr --client", Transports: []string{"TCP"}},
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

	agent := models.Agent{ProductID: prod.ID, Name: "sc39-agent", Endpoint: agentSrv.URL, Scope: models.ScopeShared, Status: models.AgentStatusOnline}
	if err := db.Create(&agent).Error; err != nil {
		t.Fatalf("create agent: %v", err)
	}

	wLive := doReq(http.MethodGet, fmt.Sprintf("/api/discovery/live?agent_id=%d", agent.ID), nil)
	if wLive.Code != http.StatusOK {
		t.Fatalf("GET /api/discovery/live failed: %d %s", wLive.Code, wLive.Body.String())
	}
	var liveBody struct {
		Processes []struct {
			ProcessKey string `json:"process_key"`
		} `json:"processes"`
	}
	_ = json.Unmarshal(wLive.Body.Bytes(), &liveBody)
	if len(liveBody.Processes) != 2 {
		t.Fatalf("期望发现 2 个进程，实际=%d body=%s", len(liveBody.Processes), wLive.Body.String())
	}
	enrollItems := make([]map[string]any, 0, len(liveBody.Processes))
	for _, p := range liveBody.Processes {
		enrollItems = append(enrollItems, map[string]any{"process_key": p.ProcessKey})
	}

	wEnroll := doReq(http.MethodPost, "/api/discovery/enroll", map[string]any{
		"agent_id": agent.ID,
		"items":    enrollItems,
	})
	if wEnroll.Code != http.StatusOK {
		t.Fatalf("POST /api/discovery/enroll failed: %d %s", wEnroll.Code, wEnroll.Body.String())
	}
	var enrollRes struct {
		AutoClaimedCount         int `json:"auto_claimed_count"`
		AutoBoundProcessCount    int `json:"auto_bound_process_count"`
		AutoSynthesizedDepsCount int `json:"auto_synthesized_deps_count"`
	}
	_ = json.Unmarshal(wEnroll.Body.Bytes(), &enrollRes)
	if enrollRes.AutoClaimedCount != 1 || enrollRes.AutoBoundProcessCount != 1 || enrollRes.AutoSynthesizedDepsCount != 1 {
		t.Fatalf("期望 Enroll 闭环自动认领=1、高置信收敛补充绑定=1、自动合成依赖=1，实际=%+v body=%s", enrollRes, wEnroll.Body.String())
	}

	var bindingCount int64
	_ = db.Model(&models.ModuleProcessBinding{}).Where("product_id = ?", prod.ID).Count(&bindingCount).Error
	if bindingCount != 2 {
		t.Fatalf("期望生产/消费两侧进程均完成模块绑定 (count=2)，实际=%d", bindingCount)
	}

	// =========================================================================
	// M66: 逻辑依赖 AUTO_CSG_SYNTH + /api/arch/topology/graph + /api/topology/schema-imports
	// =========================================================================
	var claimedSvc models.ModuleService
	if err := db.Where("service_name = ?", "PaymentService-ProdInst").First(&claimedSvc).Error; err != nil {
		t.Fatalf("查询自动认领服务失败: %v", err)
	}
	if !claimedSvc.AutoClaimed || claimedSvc.ModuleElementID == nil || *claimedSvc.ModuleElementID != modProvider.ID {
		t.Fatalf("PaymentService-ProdInst 应自动认领至 modProvider，实际: %+v", claimedSvc)
	}

	var deps []models.ModuleDependency
	if err := db.Where("consumer_element_id = ? AND service_id = ?", modConsumer.ID, claimedSvc.ID).Find(&deps).Error; err != nil {
		t.Fatalf("查询自动合成依赖失败: %v", err)
	}
	if len(deps) != 1 || deps[0].DepSource != models.DepSourceAutoCSGSynth {
		t.Fatalf("期望 1 条 AUTO_CSG_SYNTH 逻辑依赖，实际: %+v", deps)
	}

	// 检查逻辑拓扑图 Edge 携带 dep_source=AUTO_CSG_SYNTH, decision_locked=false
	wTopo := doReq(http.MethodGet, "/api/arch/topology/graph?view=LOGICAL", nil)
	if wTopo.Code != http.StatusOK {
		t.Fatalf("GET /api/arch/topology/graph failed: %d %s", wTopo.Code, wTopo.Body.String())
	}
	var topoBody struct {
		Edges []struct {
			SourceNodeID   string  `json:"source_node_id"`
			TargetNodeID   string  `json:"target_node_id"`
			SrcModuleID    uint64  `json:"src_module_id"`
			DstModuleID    *uint64 `json:"dst_module_id"`
			Kind           string  `json:"kind"`
			DepSource      string  `json:"dep_source"`
			DecisionLocked bool    `json:"decision_locked"`
		} `json:"edges"`
	}
	_ = json.Unmarshal(wTopo.Body.Bytes(), &topoBody)
	foundAutoEdge := false
	for _, e := range topoBody.Edges {
		if e.SourceNodeID == fmt.Sprintf("mod_%d", modConsumer.ID) &&
			e.TargetNodeID == fmt.Sprintf("mod_%d", modProvider.ID) &&
			e.SrcModuleID == uint64(modConsumer.ID) &&
			e.DstModuleID != nil && *e.DstModuleID == uint64(modProvider.ID) &&
			e.Kind != "SCHEMA_IMPORT" {
			foundAutoEdge = true
			if e.DepSource != models.DepSourceAutoCSGSynth || e.DecisionLocked {
				t.Fatalf("逻辑边 dep_source/decision_locked 异常: %+v", e)
			}
		}
	}
	if !foundAutoEdge {
		t.Fatalf("逻辑拓扑未包含自动合成的 RPC 边: %+v", topoBody.Edges)
	}

	// 检查只读 SCHEMA_IMPORT 图层：返回 consumer -> provider，且零污染 contract_module_dependencies
	wSchema := doReq(http.MethodGet, "/api/topology/schema-imports", nil)
	if wSchema.Code != http.StatusOK {
		t.Fatalf("GET /api/topology/schema-imports failed: %d %s", wSchema.Code, wSchema.Body.String())
	}
	var schemaBody struct {
		Edges []struct {
			SourceModuleID uint `json:"source_module_id"`
			TargetModuleID uint `json:"target_module_id"`
			FileCount      int  `json:"file_count"`
		} `json:"edges"`
		Summary struct {
			EdgeCount int `json:"edge_count"`
		} `json:"summary"`
	}
	_ = json.Unmarshal(wSchema.Body.Bytes(), &schemaBody)
	if schemaBody.Summary.EdgeCount != 1 || len(schemaBody.Edges) != 1 ||
		schemaBody.Edges[0].SourceModuleID != modConsumer.ID || schemaBody.Edges[0].TargetModuleID != modProvider.ID {
		t.Fatalf("期望 1 条 consumer->provider SCHEMA_IMPORT 边，实际: %s", wSchema.Body.String())
	}

	var totalDepCount int64
	_ = db.Model(&models.ModuleDependency{}).Count(&totalDepCount).Error
	if totalDepCount != 1 {
		t.Fatalf("SCHEMA_IMPORT 查询不得向 contract_module_dependencies 写表，期望 total=1，实际=%d", totalDepCount)
	}

	// =========================================================================
	// M66 管理员就地覆写为 IGNORE 锁定 + 再次 Enroll 持续抑制验证
	// =========================================================================
	wDecide := doReq(http.MethodPost, "/api/arch/dependency-suggestions/decide", map[string]any{
		"consumer_arch_process_id": 0,
		"consumer_module_id":       modConsumer.ID,
		"service_id":               claimedSvc.ID,
		"decision":                 "IGNORE",
		"rationale":                "SC-39 E2E 管理员锁定忽略",
	})
	if wDecide.Code != http.StatusOK {
		t.Fatalf("POST /api/arch/dependency-suggestions/decide IGNORE failed: %d %s", wDecide.Code, wDecide.Body.String())
	}

	var afterIgnoreCount int64
	_ = db.Model(&models.ModuleDependency{}).Where("consumer_element_id = ? AND service_id = ?", modConsumer.ID, claimedSvc.ID).Count(&afterIgnoreCount).Error
	if afterIgnoreCount != 0 {
		t.Fatalf("IGNORE 锁定后应清理 AUTO_CSG_SYNTH 依赖，实际残留=%d", afterIgnoreCount)
	}

	// 验证逻辑视图已移除该边
	wTopoAfter := doReq(http.MethodGet, "/api/arch/topology/graph?view=LOGICAL", nil)
	if wTopoAfter.Code != http.StatusOK {
		t.Fatalf("IGNORE 后 GET /api/arch/topology/graph failed: %d %s", wTopoAfter.Code, wTopoAfter.Body.String())
	}
	var topoAfterBody struct {
		Edges []struct {
			SourceNodeID string `json:"source_node_id"`
			TargetNodeID string `json:"target_node_id"`
			Kind         string `json:"kind"`
		} `json:"edges"`
	}
	_ = json.Unmarshal(wTopoAfter.Body.Bytes(), &topoAfterBody)
	for _, e := range topoAfterBody.Edges {
		if e.SourceNodeID == fmt.Sprintf("mod_%d", modConsumer.ID) &&
			e.TargetNodeID == fmt.Sprintf("mod_%d", modProvider.ID) &&
			e.Kind != "SCHEMA_IMPORT" {
			t.Fatalf("IGNORE 锁定后逻辑视图不应继续返回该边: %+v", e)
		}
	}

	// 二次 Enroll 不得推翻人工 IGNORE 决策锁
	discovery.ResetEnrollRateLimiter()
	wReEnroll := doReq(http.MethodPost, "/api/discovery/enroll", map[string]any{
		"agent_id": agent.ID,
		"items":    enrollItems,
	})
	if wReEnroll.Code != http.StatusOK {
		t.Fatalf("二次 Enroll 失败: %d %s", wReEnroll.Code, wReEnroll.Body.String())
	}
	var reEnrollRes struct {
		AutoSynthesizedDepsCount int `json:"auto_synthesized_deps_count"`
	}
	_ = json.Unmarshal(wReEnroll.Body.Bytes(), &reEnrollRes)
	if reEnrollRes.AutoSynthesizedDepsCount != 0 {
		t.Fatalf("已被 IGNORED 锁定的边重纳管时不得再次自动合成，实际=%+v", reEnrollRes)
	}
}

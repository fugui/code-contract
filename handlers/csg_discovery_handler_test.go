package handlers_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"

	"code-contract/config"
	"code-contract/internal/server/topology"
	"code-contract/models"
	"code-contract/pkg/agentproto"
)

func TestCSGImportBlueprint_IdempotentAdminOnlyLayerGuardAndAudit(t *testing.T) {
	if os.Getenv("TEST_DB_DSN") == "" {
		t.Skip("TEST_DB_DSN 未配置，跳过隔离集成测试")
	}

	r, db := setupRouterAndDB(t)

	var topoMu sync.RWMutex
	liveTopo := agentproto.CSGTopologyReport{
		DiscoveryMode: "CROSTCP_RPCMON",
		CSGEndpoints: []agentproto.CSGEndpointInfo{
			{ListenIP: "127.0.0.1", ListenPort: 31806, Source: "CLI_FLAG"},
		},
		Services: []agentproto.CSGServiceInfo{
			{
				ServiceName: "BillingService-BillingService",
				Addr:        "tcp://ipv4:127.0.0.1:21001",
				Transport:   "TCP",
				HostIP:      "127.0.0.1",
				Port:        21001,
				ServerPID:   4001,
				ServerProc:  "billing_svr",
				IsLocal:     true,
			},
			{
				ServiceName: "LedgerService-LedgerService",
				Addr:        "dophi_mesh://ipv4:127.0.0.1:21002",
				Transport:   "MESH",
				HostIP:      "127.0.0.1",
				Port:        21002,
				ServerPID:   4002,
				ServerProc:  "ledger_svr",
				IsLocal:     true,
			},
		},
		Subscriptions: []agentproto.CSGSubscription{
			{
				ClientPID:   4001,
				ClientProc:  "billing_svr",
				ClientAddr:  "127.0.0.1",
				ServiceName: "LedgerService-LedgerService",
				IsLocal:     true,
			},
		},
	}

	agentSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/agent/v1/csg/topology":
			topoMu.RLock()
			defer topoMu.RUnlock()
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(liveTopo)
		default:
			http.NotFound(w, req)
		}
	}))
	defer agentSrv.Close()

	adminUser := createTestUserInDB(t, db, "csg_admin", config.AdminRole)
	normalUser := createTestUserInDB(t, db, "csg_user", "operator")
	adminToken := generateTestJWT(t, adminUser)
	normalToken := generateTestJWT(t, normalUser)

	agent := models.Agent{
		Name:      "csg-bp-agent",
		Endpoint:  agentSrv.URL,
		ClaimCode: "claim-123",
		Status:    models.AgentStatusOnline,
		Scope:     models.ScopeShared,
	}
	if err := db.Create(&agent).Error; err != nil {
		t.Fatalf("create agent failed: %v", err)
	}

	tree, err := models.SeedTestProductTree(db, "FINANCE", &adminUser.ID)
	if err != nil {
		t.Fatalf("SeedTestProductTree failed: %v", err)
	}
	pid := tree.Product.ID
	if err := db.Model(&agent).Update("product_id", pid).Error; err != nil {
		t.Fatalf("update agent product_id failed: %v", err)
	}

	// 1. Non-admin can query GET /api/agents/:id/csg/topology on SHARED agent
	reqGet := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/agents/%d/csg/topology", agent.ID), nil)
	reqGet.Header.Set("Authorization", "Bearer "+normalToken)
	wGet := httptest.NewRecorder()
	r.ServeHTTP(wGet, reqGet)
	if wGet.Code != http.StatusOK {
		t.Fatalf("GET csg topology status = %d body=%s", wGet.Code, wGet.Body.String())
	}

	// 2. M31/M54: POST /api/agents/:id/csg/import-blueprint 路由已下线，返回 404 Not Found
	importBody := map[string]interface{}{
		"subsystem_id":        tree.Subsystem.ID,
		"import_dependencies": true,
	}
	rawBody, _ := json.Marshal(importBody)
	for _, tok := range []string{normalToken, adminToken} {
		reqDead := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/agents/%d/csg/import-blueprint", agent.ID), bytes.NewReader(rawBody))
		reqDead.Header.Set("Authorization", "Bearer "+tok)
		reqDead.Header.Set("Content-Type", "application/json")
		wDead := httptest.NewRecorder()
		r.ServeHTTP(wDead, reqDead)
		if wDead.Code != http.StatusNotFound {
			t.Fatalf("expected 404 for decommissioned import-blueprint, got %d body=%s", wDead.Code, wDead.Body.String())
		}
	}

	// 3. M54: 直接构造 PlatformArchElement + ArchProfile + ArchProcess + ModuleProcessBinding + ModuleService，
	//    验证 ReconcileLiveCSGWithSSOT 对账命中 (MATCHED) 与 CreateModuleDependency 跨层守卫 (ERR_LAYER_VIOLATION)
	layer20 := 20
	if _, err := topology.UpsertArchProfile(db, pid, tree.Subsystem.ID, topology.UpsertArchProfileInput{
		LayerLevel: &layer20,
		OperatorID: adminUser.ID,
	}); err != nil {
		t.Fatalf("UpsertArchProfile(sub) failed: %v", err)
	}

	modBilling := tree.Module
	modLedger := models.PlatformArchElement{
		Identifier: "MOD_LEDGER",
		NameCn:     "LedgerModule",
		NameEn:     "MOD_LEDGER",
		Type:       models.ArchElemTypeModule,
		ParentID:   models.UintPtr(tree.Group.ID),
	}
	if err := db.Create(&modLedger).Error; err != nil {
		t.Fatalf("create modLedger failed: %v", err)
	}
	_, _ = models.EnsureArchProfile(db, pid, modBilling, adminUser.ID)
	_, _ = models.EnsureArchProfile(db, pid, modLedger, adminUser.ID)

	pgrp := models.ArchProcessGroup{ProductID: pid, Code: "PG_CSG_DISC", Name: "CSG发现进程组"}
	_ = db.Create(&pgrp).Error
	apBilling := models.ArchProcess{ProductID: pid, GroupID: models.Uint64Ptr(pgrp.ID), Code: "billing_svr", Name: "BillingSvr", DefaultListenPort: 21001}
	apLedger := models.ArchProcess{ProductID: pid, GroupID: models.Uint64Ptr(pgrp.ID), Code: "ledger_svr", Name: "LedgerSvr", DefaultListenPort: 21002}
	_ = db.Create(&apBilling).Error
	_ = db.Create(&apLedger).Error
	_ = db.Create(&models.ModuleProcessBinding{ProductID: pid, ModuleElementID: modBilling.ID, ArchProcessID: apBilling.ID, BindingSource: models.BindingSourceManual}).Error
	_ = db.Create(&models.ModuleProcessBinding{ProductID: pid, ModuleElementID: modLedger.ID, ArchProcessID: apLedger.ID, BindingSource: models.BindingSourceManual}).Error

	billingSvc, err := topology.CreateModuleService(db, topology.ModuleServiceInput{
		ModuleID:    uint64(modBilling.ID),
		ServiceName: "BillingService-BillingService",
		OperatorID:  adminUser.ID,
	})
	if err != nil {
		t.Fatalf("CreateModuleService billing failed: %v", err)
	}
	ledgerSvc, err := topology.CreateModuleService(db, topology.ModuleServiceInput{
		ModuleID:    uint64(modLedger.ID),
		ServiceName: "LedgerService-LedgerService",
		OperatorID:  adminUser.ID,
	})
	if err != nil {
		t.Fatalf("CreateModuleService ledger failed: %v", err)
	}
	if _, err := topology.CreateModuleDependency(db, topology.ModuleDependencyInput{
		ConsumerModuleID: uint64(modBilling.ID),
		ServiceID:        &ledgerSvc.ID,
		OperatorID:       adminUser.ID,
	}); err != nil {
		t.Fatalf("CreateModuleDependency billing->ledger failed: %v", err)
	}

	topoMu.RLock()
	liveCopy1 := liveTopo
	topoMu.RUnlock()
	recResp, err := topology.ReconcileLiveCSGWithSSOT(db, agent.ID, &liveCopy1)
	if err != nil {
		t.Fatalf("ReconcileLiveCSGWithSSOT failed: %v", err)
	}
	if recResp.Summary.MatchedCount < 2 || recResp.Summary.UndeclaredCount != 0 {
		t.Fatalf("expected 2 MATCHED services and 0 undeclared, got %+v", recResp.Summary)
	}

	// 4. Layer violation guard (ErrLayerViolation) rejects when lower-layer module tries to depend on higher-layer provider
	lowSub := models.PlatformArchElement{
		Identifier: "low_infra",
		NameCn:     "LowInfra",
		NameEn:     "low_infra",
		Type:       models.ArchElemTypeSubsystem,
		ParentID:   models.UintPtr(pid),
	}
	if err := db.Create(&lowSub).Error; err != nil {
		t.Fatalf("create lowSub failed: %v", err)
	}
	layer10 := 10
	if _, err := topology.UpsertArchProfile(db, pid, lowSub.ID, topology.UpsertArchProfileInput{
		LayerLevel: &layer10,
		OperatorID: adminUser.ID,
	}); err != nil {
		t.Fatalf("UpsertArchProfile(lowSub) failed: %v", err)
	}
	lowMod := models.PlatformArchElement{
		Identifier: "MOD_LOW_INFRA",
		NameCn:     "LowInfraMod",
		NameEn:     "MOD_LOW_INFRA",
		Type:       models.ArchElemTypeModule,
		ParentID:   models.UintPtr(lowSub.ID),
	}
	if err := db.Create(&lowMod).Error; err != nil {
		t.Fatalf("create lowMod failed: %v", err)
	}
	_, _ = models.EnsureArchProfile(db, pid, lowMod, adminUser.ID)

	var layerErr *topology.LayerViolationError
	if _, err := topology.CreateModuleDependency(db, topology.ModuleDependencyInput{
		ConsumerModuleID: uint64(lowMod.ID),
		ServiceID:        &billingSvc.ID, // L10 -> L20 violates layer guard!
		OperatorID:       adminUser.ID,
	}); !errors.As(err, &layerErr) || layerErr.Code != topology.ErrCodeLayerViolation {
		t.Fatalf("expected ErrCodeLayerViolation on L10->L20 dependency, got %v", err)
	}
}

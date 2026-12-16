package handlers_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"code-contract/config"
	"code-contract/handlers"
	"code-contract/internal/server/hub"
	"code-contract/internal/testutil"
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"code-contract/pkg/crosrpc"
)

func TestAgentEnvironments_MultiTenantProxy_AntiIDOR403_AndGateEvaluateRouting_ADR37(t *testing.T) {
	db := testutil.SetupContractDB(t)
	handlers.ResetGlobalHubManager(hub.NewManager(db, &config.AppConfig))
	t.Cleanup(func() { handlers.ResetGlobalHubManager(nil) })
	r, _ := setupGoldenSuiteTestServer(t, db)

	admin, adminToken := createTestUser(t, db, "adr37_admin", config.AdminRole)
	userA, userAToken := createTestUser(t, db, "adr37_userA", "developer")
	_, userBToken := createTestUser(t, db, "adr37_userB", "developer")

	tree, _ := testutil.SeedDefaultPool(t, db, "ADR37_ENV")
	pid := tree.Product.ID
	_ = testutil.PublishDefaultVersion(t, db, pid, "")
	if _, _, _, err := compileTestProtoSchemaForProduct(t, db, pid, "adr37_env_biz", models.ProtoCategoryBusiness, "v1", map[string]string{
		"biz.proto": `syntax = "proto3"; package biz.v1; message EchoReq {} message EchoRsp {} service BizService { rpc Echo (EchoReq) returns (EchoRsp); }`,
	}, true, false, ""); err != nil {
		t.Fatalf("compileTestProtoSchemaForProduct failed: %v", err)
	}
	_ = db.Create(&models.ModuleService{
		ProductID:        pid,
		ModuleElementID:  models.UintPtr(tree.Module.ID),
		ServiceName:      "BizService-BizService",
		ProtoServiceName: "biz.v1.BizService",
	}).Error

	var gateReqCSG string
	var gateReqPort uint16
	mockAgent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch req.URL.Path {
		case "/agent/v1/csg/topology":
			_ = json.NewEncoder(w).Encode(agentproto.CSGTopologyReport{
				DiscoveryMode: "CROSTCP_RPCMON",
				CSGEndpoints: []agentproto.CSGEndpointInfo{
					{PID: 20100, ExePath: "/home/root/SW/bin/DophiServer", WorkDir: "/home/root/SW", ListenIP: "198.51.100.10", ListenPort: 31800, Source: "PROC_LISTEN"},
					{PID: 20300, ExePath: "/home/tenant-a/SW/bin/DophiServer", WorkDir: "/home/tenant-a/SW", ListenIP: "198.51.100.10", ListenPort: 31806, Source: "PROC_LISTEN"},
				},
			})
		case "/agent/v1/replays/execute":
			var body agentproto.ExecuteReplayReq
			_ = json.NewDecoder(req.Body).Decode(&body)
			gateReqCSG = body.CSGAddr
			gateReqPort = body.ProcessSpec.ListenPort
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": "ARMED",
				"csg_sandbox_report": agentproto.CSGSandboxReport{
					Strategy:            agentproto.CSGStrategyPassthrough,
					CSGAddr:             "198.51.100.10:31806",
					ResolvedCSGEndpoint: "198.51.100.10:31806",
					ResolveSource:       agentproto.ResolveSourceCSGSub,
					ResolvedDialAddr:    "198.51.100.10:17278",
					ResolvedTransport:   "TCP",
					ResolvedPID:         20301,
					RegisteredDialAddr:  "198.51.100.10:17278",
					CleanupCompleted:    true,
				},
			})
		default:
			_ = json.NewEncoder(w).Encode(agentproto.ReplayTaskResultResp{
				TaskID:         1,
				Status:         "PASS",
				PassedRequests: 1,
				Items: []agentproto.ReplayItemDetail{
					{RecordID: 1, Status: "PASS"},
				},
				CSGSandboxReport: &agentproto.CSGSandboxReport{
					Strategy:            agentproto.CSGStrategyPassthrough,
					CSGAddr:             "198.51.100.10:31806",
					ResolvedCSGEndpoint: "198.51.100.10:31806",
					ResolveSource:       agentproto.ResolveSourceCSGSub,
					ResolvedDialAddr:    "198.51.100.10:17278",
					ResolvedTransport:   "TCP",
					ResolvedPID:         20301,
					RegisteredDialAddr:  "198.51.100.10:17278",
					CleanupCompleted:    true,
				},
			})
		}
	}))
	defer mockAgent.Close()

	sharedAgent := models.Agent{
		ProductID: pid, Name: "host-a-shared", Endpoint: mockAgent.URL, Scope: models.ScopeShared,
		Status: models.AgentStatusOnline, CreatedBy: admin.ID, UpdatedBy: admin.ID,
	}
	if err := db.Create(&sharedAgent).Error; err != nil {
		t.Fatalf("create sharedAgent: %v", err)
	}
	ownerUID := userA.ID
	privAgent := models.Agent{
		ProductID: pid, Name: "host-a-priv-userA", Endpoint: mockAgent.URL + "#priv", Scope: models.ScopePrivate,
		OwnerID: &ownerUID, Status: models.AgentStatusOffline, CreatedBy: userA.ID, UpdatedBy: userA.ID,
	}
	if err := db.Create(&privAgent).Error; err != nil {
		t.Fatalf("create privAgent: %v", err)
	}

	grp := models.ArchProcessGroup{ProductID: pid, Code: "PG_ENV_37", Name: "环境组"}
	_ = db.Create(&grp).Error
	archProc := models.ArchProcess{ProductID: pid, GroupID: models.Uint64Ptr(grp.ID), Code: "BizProc", Name: "业务进程", DefaultListenPort: 10053}
	_ = db.Create(&archProc).Error

	procRoot := models.Process{
		AgentID: sharedAgent.ID, CSGEndpoint: "198.51.100.10:31800", ArchProcessID: archProc.ID,
		EffectiveListenPort: 10053, ListenIP: "198.51.100.10", ProbeStatus: models.ProbeStatusReady,
		EnrollSource: models.EnrollSourceDiscovery,
	}
	procTenantA := models.Process{
		AgentID: sharedAgent.ID, CSGEndpoint: "198.51.100.10:31806", ArchProcessID: archProc.ID,
		EffectiveListenPort: 17278, ListenIP: "198.51.100.10", ProbeStatus: models.ProbeStatusReady,
		EnrollSource: models.EnrollSourceDiscovery,
	}
	procPriv := models.Process{
		AgentID: privAgent.ID, CSGEndpoint: "198.51.100.10:31810", ArchProcessID: archProc.ID,
		EffectiveListenPort: 18001, ListenIP: "198.51.100.10", ProbeStatus: models.ProbeStatusOffline,
	}
	db.Create(&procRoot)
	db.Create(&procTenantA)
	db.Create(&procPriv)

	// 1. 普通用户 A 经主控代理获取 SHARED Agent 多租户环境列表（实时 + DB 挂载聚合）
	reqEnv := httptest.NewRequest(http.MethodGet, "/api/agents/"+strconv.FormatUint(sharedAgent.ID, 10)+"/environments", nil)
	reqEnv.Header.Set("Authorization", "Bearer "+userAToken)
	wEnv := httptest.NewRecorder()
	r.ServeHTTP(wEnv, reqEnv)
	if wEnv.Code != http.StatusOK {
		t.Fatalf("GET /api/agents/:id/environments failed: code=%d body=%s", wEnv.Code, wEnv.Body.String())
	}
	var envResp handlers.AgentEnvironmentsResp
	if err := json.Unmarshal(wEnv.Body.Bytes(), &envResp); err != nil {
		t.Fatalf("unmarshal envResp failed: %v", err)
	}
	if !envResp.LiveReachable || len(envResp.Environments) != 2 {
		t.Fatalf("expected live_reachable=true and 2 environments, got %+v", envResp)
	}
	env31806 := envResp.Environments[1]
	if env31806.CSGEndpoint != "198.51.100.10:31806" || env31806.UserIDLabel != "6" || env31806.TenantRoot != "/home/tenant-a/SW" || env31806.MountedCount != 1 || env31806.MountedProcesses[0].ListenPort != 17278 {
		t.Fatalf("unexpected 31806 environment DTO: %+v", env31806)
	}

	// 2. Anti-IDOR: userB 无权查询 userA 的 PRIVATE Agent -> 403 Forbidden
	reqPrivB := httptest.NewRequest(http.MethodGet, "/api/agents/"+strconv.FormatUint(privAgent.ID, 10)+"/environments", nil)
	reqPrivB.Header.Set("Authorization", "Bearer "+userBToken)
	wPrivB := httptest.NewRecorder()
	r.ServeHTTP(wPrivB, reqPrivB)
	if wPrivB.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for cross-user PRIVATE agent environments, got %d body=%s", wPrivB.Code, wPrivB.Body.String())
	}

	// 3. userA 查询自己离线的 PRIVATE Agent -> 200 OK 且优雅降级返回 DB 已挂载端点
	reqPrivA := httptest.NewRequest(http.MethodGet, "/api/agents/"+strconv.FormatUint(privAgent.ID, 10)+"/environments", nil)
	reqPrivA.Header.Set("Authorization", "Bearer "+userAToken)
	wPrivA := httptest.NewRecorder()
	r.ServeHTTP(wPrivA, reqPrivA)
	if wPrivA.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for owner offline PRIVATE agent, got %d body=%s", wPrivA.Code, wPrivA.Body.String())
	}
	var privEnvResp handlers.AgentEnvironmentsResp
	_ = json.Unmarshal(wPrivA.Body.Bytes(), &privEnvResp)
	if privEnvResp.LiveReachable || len(privEnvResp.Environments) != 1 || privEnvResp.Environments[0].CSGEndpoint != "198.51.100.10:31810" {
		t.Fatalf("unexpected offline PRIVATE env fallback: %+v", privEnvResp)
	}

	// 4. POST /api/gates/evaluate 指定 csg_addr=198.51.100.10:31806 在双环境共存时精准路由到 17278
	suite := models.GoldenSuite{
		ProductID: pid, Code: "SUITE_GATE_37", Name: "门禁多租户套件", ArchProcessID: archProc.ID,
		Status: models.GoldenSuiteStatusActive, ItemCount: 1, CreatedBy: admin.ID, UpdatedBy: admin.ID,
	}
	db.Create(&suite)
	db.Create(&models.GoldenSuiteItem{
		SuiteID: suite.ID, OrderNo: 1, Name: "BizGate", ServiceName: "BizService-BizService", Operation: "Echo",
		RawReqPacket: buildTestCrosReqFrame(1, crosrpc.ReqTypeSync, "BizService-BizService", "Echo", nil),
		RawRspPacket: buildTestCrosRspFrame(1, crosrpc.MsgTypeRsp, 1, 0, "BizService-BizService", "Echo", nil),
	})

	gatePayload, _ := json.Marshal(map[string]any{
		"target_arch_process_id": archProc.ID,
		"env_agent_id":           sharedAgent.ID,
		"golden_suite_id":        suite.ID,
		"csg_strategy":           "PASSTHROUGH",
		"csg_addr":               "198.51.100.10:31806",
	})
	reqGate := httptest.NewRequest(http.MethodPost, "/api/gates/evaluate", bytes.NewReader(gatePayload))
	reqGate.Header.Set("Authorization", "Bearer "+adminToken)
	reqGate.Header.Set("Content-Type", "application/json")
	wGate := httptest.NewRecorder()
	r.ServeHTTP(wGate, reqGate)
	if gateReqCSG != "198.51.100.10:31806" || gateReqPort != 17278 {
		t.Fatalf("expected POST /api/gates/evaluate to route to 31806 / port 17278, got csg=%q port=%d status=%d body=%s",
			gateReqCSG, gateReqPort, wGate.Code, wGate.Body.String())
	}
}

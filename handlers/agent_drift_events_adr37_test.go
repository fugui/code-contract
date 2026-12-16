package handlers_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"

	"code-contract/config"
	"code-contract/handlers"
	"code-contract/internal/server/hub"
	"code-contract/internal/testutil"
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"code-contract/pkg/crosrpc"
)

func TestAgentDriftEvents_EnvHealthBadges_AntiIDOR403_AndAmbiguousTarget409_ADR37(t *testing.T) {
	db := testutil.SetupContractDB(t)
	handlers.ResetGlobalHubManager(hub.NewManager(db, &config.AppConfig))
	t.Cleanup(func() { handlers.ResetGlobalHubManager(nil) })
	r, _ := setupGoldenSuiteTestServer(t, db)

	admin, adminToken := createTestUser(t, db, "adr37_p2_admin", config.AdminRole)
	userA, userAToken := createTestUser(t, db, "adr37_p2_userA", "developer")
	_, userBToken := createTestUser(t, db, "adr37_p2_userB", "developer")

	tree, _ := testutil.SeedDefaultPool(t, db, "ADR37_P2")
	pid := tree.Product.ID
	_ = testutil.PublishDefaultVersion(t, db, pid, "")
	if _, _, _, err := compileTestProtoSchemaForProduct(t, db, pid, "adr37_p2_biz", models.ProtoCategoryBusiness, "v1", map[string]string{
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

	var execAttempt atomic.Int32
	var receivedExplicitDial string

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
			attempt := execAttempt.Add(1)
			if attempt == 1 && body.ExplicitDialAddr == "" {
				w.WriteHeader(http.StatusConflict)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code":  agentproto.ErrCodeAmbiguousTarget,
					"error": "同环境存在 2 个同名服务实例，请指定具体候选地址",
					"candidates": []agentproto.DialTargetCandidate{
						{
							ServiceName: "BizService-BizService-1",
							DialAddr:    "198.51.100.10:17278",
							RawAddr:     "tcp://ipv4:198.51.100.10:17278",
							Transport:   "TCP",
							PID:         20301,
							WorkDir:     "/home/tenant-a/SW",
						},
						{
							ServiceName: "BizService-BizService-2",
							DialAddr:    "198.51.100.10:17279",
							RawAddr:     "tcp://ipv4:198.51.100.10:17279",
							Transport:   "TCP",
							PID:         20302,
							WorkDir:     "/home/tenant-a/SW",
						},
					},
				})
				return
			}
			receivedExplicitDial = body.ExplicitDialAddr
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": "ARMED",
				"csg_sandbox_report": agentproto.CSGSandboxReport{
					Strategy:            agentproto.CSGStrategyPassthrough,
					CSGAddr:             "198.51.100.10:31806",
					ResolvedCSGEndpoint: "198.51.100.10:31806",
					ResolveSource:       agentproto.ResolveSourceExplicit,
					ResolvedDialAddr:    body.ExplicitDialAddr,
					ResolvedTransport:   "TCP",
					ResolvedPID:         20302,
					RegisteredDialAddr:  "198.51.100.10:17278",
					DialTargetAdapted:   true,
					CleanupCompleted:    true,
				},
			})
		default:
			_ = json.NewEncoder(w).Encode(agentproto.ReplayTaskResultResp{
				TaskID:         1,
				Status:         "PASS",
				TotalRequests:  1,
				PassedRequests: 1,
				Items: []agentproto.ReplayItemDetail{
					{RecordID: 1, Status: "PASS"},
				},
				CSGSandboxReport: &agentproto.CSGSandboxReport{
					Strategy:            agentproto.CSGStrategyPassthrough,
					CSGAddr:             "198.51.100.10:31806",
					ResolvedCSGEndpoint: "198.51.100.10:31806",
					ResolveSource:       agentproto.ResolveSourceExplicit,
					ResolvedDialAddr:    receivedExplicitDial,
					ResolvedTransport:   "TCP",
					ResolvedPID:         20302,
					RegisteredDialAddr:  "198.51.100.10:17278",
					DialTargetAdapted:   true,
					CleanupCompleted:    true,
				},
			})
		}
	}))
	defer mockAgent.Close()

	sharedAgent := models.Agent{
		ProductID: pid, Name: "host-p2-shared", Endpoint: mockAgent.URL, Scope: models.ScopeShared,
		Status: models.AgentStatusOnline, CreatedBy: admin.ID, UpdatedBy: admin.ID,
	}
	if err := db.Create(&sharedAgent).Error; err != nil {
		t.Fatalf("create sharedAgent: %v", err)
	}
	ownerUID := userA.ID
	privAgent := models.Agent{
		ProductID: pid, Name: "host-p2-priv", Endpoint: mockAgent.URL + "#priv", Scope: models.ScopePrivate,
		OwnerID: &ownerUID, Status: models.AgentStatusOffline, CreatedBy: userA.ID, UpdatedBy: userA.ID,
	}
	if err := db.Create(&privAgent).Error; err != nil {
		t.Fatalf("create privAgent: %v", err)
	}

	grp := models.ArchProcessGroup{ProductID: pid, Code: "PG_P2_37", Name: "P2环境组"}
	_ = db.Create(&grp).Error
	archProc := models.ArchProcess{ProductID: pid, GroupID: models.Uint64Ptr(grp.ID), Code: "BizProcP2", Name: "业务进程P2", DefaultListenPort: 10053}
	_ = db.Create(&archProc).Error

	procRoot := models.Process{
		AgentID: sharedAgent.ID, CSGEndpoint: "198.51.100.10:31800", ArchProcessID: archProc.ID,
		EffectiveListenPort: 10053, ListenIP: "198.51.100.10", ProbeStatus: models.ProbeStatusReady,
		EnrollSource: models.EnrollSourceDiscovery,
	}
	procTenantA := models.Process{
		AgentID: sharedAgent.ID, CSGEndpoint: "198.51.100.10:31806", ArchProcessID: archProc.ID,
		EffectiveListenPort: 17278, ListenIP: "198.51.100.10", ProbeStatus: models.ProbeStatusNeedReconnect,
		DiagMessage: "存量直连数 > 0 且发生目标漂移", EnrollSource: models.EnrollSourceDiscovery,
	}
	db.Create(&procRoot)
	db.Create(&procTenantA)

	// 插入一条 31806 环境的已适配历史 ReplayTask 与 1 条 STALE placement，供环境健康聚合与漂移流返回
	db.Create(&models.ReplayTask{
		ProductID: pid, TaskNo: "REP_P2_DRIFT_01", Name: "历史漂移任务", AgentID: sharedAgent.ID,
		TargetProcessID: &procTenantA.ID, ArchProcessID: archProc.ID,
		LifecycleState: "COMPLETED", ResultStatus: "PASS",
		TriggerSource: models.TriggerSourceGoldenSuite, CSGStrategy: "PASSTHROUGH",
		ResolvedCSGEndpoint: "198.51.100.10:31806", ResolveSource: agentproto.ResolveSourceCSGSub,
		ResolvedDialAddr: "198.51.100.10:17288", ResolvedTransport: "TCP", ResolvedPID: 20309,
		RegisteredDialAddr: "198.51.100.10:17278", DialTargetAdapted: true,
		OwnerID: admin.ID,
	})

	// 1. 验证 GET /api/agents/:id/environments 健康徽标聚合（31800=HEALTHY, 31806=DRIFTED）
	reqEnv := httptest.NewRequest(http.MethodGet, "/api/agents/"+strconv.FormatUint(sharedAgent.ID, 10)+"/environments", nil)
	reqEnv.Header.Set("Authorization", "Bearer "+userAToken)
	wEnv := httptest.NewRecorder()
	r.ServeHTTP(wEnv, reqEnv)
	if wEnv.Code != http.StatusOK {
		t.Fatalf("GET /api/agents/:id/environments failed: %d body=%s", wEnv.Code, wEnv.Body.String())
	}
	var envResp handlers.AgentEnvironmentsResp
	if err := json.Unmarshal(wEnv.Body.Bytes(), &envResp); err != nil {
		t.Fatalf("unmarshal envResp: %v", err)
	}
	if len(envResp.Environments) != 2 {
		t.Fatalf("expected 2 environments, got %+v", envResp.Environments)
	}
	envMap := map[string]handlers.AgentEnvironmentDTO{}
	for _, e := range envResp.Environments {
		envMap[e.CSGEndpoint] = e
	}
	if envMap["198.51.100.10:31800"].HealthStatus != handlers.EnvHealthHealthy || envMap["198.51.100.10:31800"].ReadyProcessCount != 1 {
		t.Fatalf("expected 31800 HEALTHY with ready=1, got %+v", envMap["198.51.100.10:31800"])
	}
	if envMap["198.51.100.10:31806"].HealthStatus != handlers.EnvHealthDrifted || envMap["198.51.100.10:31806"].DriftCount != 1 || envMap["198.51.100.10:31806"].StaleProcessCount != 1 {
		t.Fatalf("expected 31806 DRIFTED with drift=1 stale=1, got %+v", envMap["198.51.100.10:31806"])
	}
	if len(envResp.RecentDriftEvents) < 2 {
		t.Fatalf("expected >=2 recent_drift_events, got %+v", envResp.RecentDriftEvents)
	}

	// 2. 验证 GET /api/agents/:id/drift-events?csg_endpoint=198.51.100.10:31806 与 Anti-IDOR 403
	reqDrift := httptest.NewRequest(http.MethodGet, "/api/agents/"+strconv.FormatUint(sharedAgent.ID, 10)+"/drift-events?csg_endpoint=198.51.100.10:31806", nil)
	reqDrift.Header.Set("Authorization", "Bearer "+userAToken)
	wDrift := httptest.NewRecorder()
	r.ServeHTTP(wDrift, reqDrift)
	if wDrift.Code != http.StatusOK {
		t.Fatalf("GET /api/agents/:id/drift-events failed: %d body=%s", wDrift.Code, wDrift.Body.String())
	}
	var driftResp handlers.AgentDriftEventsResp
	if err := json.Unmarshal(wDrift.Body.Bytes(), &driftResp); err != nil {
		t.Fatalf("unmarshal driftResp: %v", err)
	}
	if driftResp.Total != 2 || len(driftResp.Events) != 2 {
		t.Fatalf("expected 2 drift events for 31806 (task adapt + stale proc), got %+v", driftResp)
	}

	reqPrivB := httptest.NewRequest(http.MethodGet, "/api/agents/"+strconv.FormatUint(privAgent.ID, 10)+"/drift-events", nil)
	reqPrivB.Header.Set("Authorization", "Bearer "+userBToken)
	wPrivB := httptest.NewRecorder()
	r.ServeHTTP(wPrivB, reqPrivB)
	if wPrivB.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for cross-user PRIVATE drift-events, got %d body=%s", wPrivB.Code, wPrivB.Body.String())
	}

	// 3. 验证 POST /api/golden-suites/:id/execute 透传 409 AMBIGUOUS_TARGET candidates，携带 explicit_dial_addr 重试成功
	db.Model(&models.Process{}).Where("id = ?", procTenantA.ID).Update("probe_status", models.ProbeStatusReady)
	suite := models.GoldenSuite{
		ProductID: pid, Code: "SUITE_P2_AMBIG", Name: "P2消歧套件", ArchProcessID: archProc.ID,
		Status: models.GoldenSuiteStatusActive, ItemCount: 1, CreatedBy: admin.ID, UpdatedBy: admin.ID,
	}
	db.Create(&suite)
	db.Create(&models.GoldenSuiteItem{
		SuiteID: suite.ID, OrderNo: 1, Name: "AmbigCase", ServiceName: "BizService-BizService", Operation: "Echo",
		RawReqPacket: buildTestCrosReqFrame(1, crosrpc.ReqTypeSync, "BizService-BizService", "Echo", nil),
		RawRspPacket: buildTestCrosRspFrame(1, crosrpc.MsgTypeRsp, 1, 0, "BizService-BizService", "Echo", nil),
	})

	execBody1, _ := json.Marshal(map[string]any{
		"env_agent_id": sharedAgent.ID,
		"csg_strategy": "PASSTHROUGH",
		"csg_addr":     "198.51.100.10:31806",
	})
	reqExec1 := httptest.NewRequest(http.MethodPost, "/api/golden-suites/"+strconv.FormatUint(suite.ID, 10)+"/execute", bytes.NewReader(execBody1))
	reqExec1.Header.Set("Authorization", "Bearer "+adminToken)
	reqExec1.Header.Set("Content-Type", "application/json")
	wExec1 := httptest.NewRecorder()
	r.ServeHTTP(wExec1, reqExec1)
	if wExec1.Code != http.StatusConflict {
		t.Fatalf("expected 409 AMBIGUOUS_TARGET, got %d body=%s", wExec1.Code, wExec1.Body.String())
	}
	var ambigResp struct {
		Code       string                           `json:"code"`
		Error      string                           `json:"error"`
		Candidates []agentproto.DialTargetCandidate `json:"candidates"`
	}
	if err := json.Unmarshal(wExec1.Body.Bytes(), &ambigResp); err != nil {
		t.Fatalf("unmarshal ambigResp: %v", err)
	}
	if ambigResp.Code != agentproto.ErrCodeAmbiguousTarget || len(ambigResp.Candidates) != 2 {
		t.Fatalf("expected AMBIGUOUS_TARGET with 2 candidates, got %+v", ambigResp)
	}

	execBody2, _ := json.Marshal(map[string]any{
		"env_agent_id":       sharedAgent.ID,
		"csg_strategy":       "PASSTHROUGH",
		"csg_addr":           "198.51.100.10:31806",
		"explicit_dial_addr": "198.51.100.10:17279",
	})
	reqExec2 := httptest.NewRequest(http.MethodPost, "/api/golden-suites/"+strconv.FormatUint(suite.ID, 10)+"/execute", bytes.NewReader(execBody2))
	reqExec2.Header.Set("Authorization", "Bearer "+adminToken)
	reqExec2.Header.Set("Content-Type", "application/json")
	wExec2 := httptest.NewRecorder()
	r.ServeHTTP(wExec2, reqExec2)
	if wExec2.Code != http.StatusCreated && wExec2.Code != http.StatusOK {
		t.Fatalf("expected 200/201 after picking explicit_dial_addr, got %d body=%s", wExec2.Code, wExec2.Body.String())
	}
	if receivedExplicitDial != "198.51.100.10:17279" {
		t.Fatalf("expected Agent to receive explicit_dial_addr=198.51.100.10:17279, got %q", receivedExplicitDial)
	}

	// 4. 验证带有 PORT_DRIFT 诊断信息的 WAITING_PROC 进程在 drift-events 中归类为 PORT_DRIFT 且计入环境漂移计数
	db.Model(&models.Process{}).Where("id = ?", procTenantA.ID).Updates(map[string]any{
		"probe_status": models.ProbeStatusWaitingProc,
		"diag_message": "检测到端口漂移 (PORT_DRIFT): 特征进程 [BizProc] (PID=[20309]) 实际监听端口 17295 ≠ 配置端口 17278",
	})
	reqPortDrift := httptest.NewRequest(http.MethodGet, "/api/agents/"+strconv.FormatUint(sharedAgent.ID, 10)+"/drift-events?csg_endpoint=198.51.100.10:31806", nil)
	reqPortDrift.Header.Set("Authorization", "Bearer "+userAToken)
	wPortDrift := httptest.NewRecorder()
	r.ServeHTTP(wPortDrift, reqPortDrift)
	if wPortDrift.Code != http.StatusOK {
		t.Fatalf("GET /api/agents/:id/drift-events failed: %d body=%s", wPortDrift.Code, wPortDrift.Body.String())
	}
	var pdResp handlers.AgentDriftEventsResp
	if err := json.Unmarshal(wPortDrift.Body.Bytes(), &pdResp); err != nil {
		t.Fatalf("unmarshal pdResp: %v", err)
	}
	foundPortDrift := false
	for _, ev := range pdResp.Events {
		if ev.ProcessID == procTenantA.ID && ev.EventType == handlers.DriftEventTypePortDrift {
			foundPortDrift = true
		}
	}
	if !foundPortDrift {
		t.Fatalf("expected PORT_DRIFT event in drift-events response, got %+v", pdResp.Events)
	}
}

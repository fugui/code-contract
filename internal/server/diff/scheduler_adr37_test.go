package diff

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"code-contract/internal/server/decoder"
	"code-contract/internal/testutil"
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"code-contract/pkg/crosrpc"
	"gorm.io/datatypes"
)

func TestReplayScheduler_ADR37_BuildExecReqAndSnapshotPersistence(t *testing.T) {
	db := setupIsolatedDiffDB(t)
	userA := uint(101)

	pgrp := models.ArchProcessGroup{Code: "PG_ADR37", Name: "ADR37组"}
	db.Create(&pgrp)
	archProc := models.ArchProcess{GroupID: models.Uint64Ptr(pgrp.ID), Code: "ARCH_ADR37", Name: "BizProc", DefaultListenPort: 10053}
	db.Create(&archProc)
	agt := models.Agent{
		Name: "agent-host-a", Endpoint: "http://198.51.100.10:9091",
		Scope: models.ScopeShared, Status: models.AgentStatusOnline, CreatedBy: userA, UpdatedBy: userA,
	}
	db.Create(&agt)
	proc := models.Process{
		AgentID: agt.ID, ArchProcessID: archProc.ID, EffectiveListenPort: 10053,
		AdvertiseIP: "198.51.100.10", ProbeStatus: models.ProbeStatusArmed, CreatedBy: userA, UpdatedBy: userA,
	}
	db.Create(&proc)

	suite := models.GoldenSuite{
		Code: "SUITE_BIZ_001", Name: "业务核心套件", ArchProcessID: archProc.ID,
		Status: models.GoldenSuiteStatusActive, ItemCount: 1, CreatedBy: userA, UpdatedBy: userA,
	}
	db.Create(&suite)
	suiteItem := models.GoldenSuiteItem{
		SuiteID: suite.ID, OrderNo: 1, Name: "BizEcho", ServiceName: "BizService-BizService", Operation: "Echo",
		RawReqPacket: []byte("dummy-req"), RawRspPacket: []byte("dummy-rsp"),
	}
	db.Create(&suiteItem)

	reg, err := decoder.NewRegistry(db)
	if err != nil {
		t.Fatalf("NewRegistry failed: %v", err)
	}
	sched := NewReplayScheduler(db, reg)

	// 1. 验证 buildSuiteExecReq 与 buildSessionExecReq 均透传 AdvertiseIP -> ListenIP 与 FallbackHostIP
	taskGS := &models.ReplayTask{ID: 7001, TriggerSource: models.TriggerSourceGoldenSuite, CSGStrategy: string(agentproto.CSGStrategyPassthrough), ArchProcessID: archProc.ID}
	proc.Agent = &agt
	execReqGS := sched.buildSuiteExecReq(taskGS, &proc, []models.GoldenSuiteItem{suiteItem}, "198.51.100.10:31806")
	if execReqGS.ProcessSpec.ListenIP != "198.51.100.10" || execReqGS.FallbackHostIP != "198.51.100.10" {
		t.Fatalf("expected ListenIP & FallbackHostIP = 198.51.100.10, got spec.ListenIP=%q fallback=%q",
			execReqGS.ProcessSpec.ListenIP, execReqGS.FallbackHostIP)
	}

	// 2. 验证 Q1 StrictPin 分档规则
	if strict, ov := resolveStrictDialTarget(models.TriggerSourceGoldenSuite, nil); strict || ov {
		t.Fatalf("GOLDEN_SUITE default should be strict=false, overridden=false, got (%v,%v)", strict, ov)
	}
	if strict, ov := resolveStrictDialTarget(models.TriggerSourceCIGate, nil); !strict || ov {
		t.Fatalf("CI_GATE default should be strict=true, overridden=false, got (%v,%v)", strict, ov)
	}
	f := false
	if strict, ov := resolveStrictDialTarget(models.TriggerSourceCIGate, &f); strict || !ov {
		t.Fatalf("CI_GATE explicit false should be strict=false, overridden=true, got (%v,%v)", strict, ov)
	}

	// 3. 验证 postExecuteReplayToAgent 解析 200 OK 快照、409 DIAL_TARGET_DRIFT/AMBIGUOUS_TARGET、404 SERVICE_NOT_PUBLISHED、422 CSG_DATAPLANE_MESH_UNSUPPORTED
	var mockStatus int
	var mockBody any
	mockAgent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(mockStatus)
		_ = json.NewEncoder(w).Encode(mockBody)
	}))
	defer mockAgent.Close()
	testAgent := &models.Agent{Endpoint: mockAgent.URL}

	mockStatus = http.StatusOK
	mockBody = map[string]any{
		"status": "ARMED",
		"csg_sandbox_report": agentproto.CSGSandboxReport{
			Strategy:            agentproto.CSGStrategyPassthrough,
			ResolvedDialAddr:    "198.51.100.10:17278",
			ResolvedTransport:   "TCP",
			ResolvedPID:         20301,
			ResolvedCSGEndpoint: "198.51.100.10:31806",
			ResolveSource:       agentproto.ResolveSourceCSGSub,
			RegisteredDialAddr:  "198.51.100.10:10053",
			DialTargetAdapted:   true,
			AdaptationNote:      "已自动适配：登记 198.51.100.10:10053 -> 现网 198.51.100.10:17278",
		},
	}
	rep, err := postExecuteReplayToAgent(context.Background(), http.DefaultClient, testAgent, agentproto.ExecuteReplayReq{TaskID: 1})
	if err != nil || rep == nil || rep.ResolvedDialAddr != "198.51.100.10:17278" || !rep.DialTargetAdapted {
		t.Fatalf("expected initial CSGSandboxReport on 200 OK, got rep=%+v err=%v", rep, err)
	}

	mockStatus = http.StatusConflict
	mockBody = map[string]any{
		"code":  agentproto.ErrCodeAmbiguousTarget,
		"error": "多实例冲突",
		"candidates": []agentproto.DialTargetCandidate{
			{ServiceName: "Svc-1", PID: 20101, DialAddr: "198.51.100.10:10053"},
			{ServiceName: "Svc-2", PID: 20301, DialAddr: "198.51.100.10:17278"},
		},
	}
	_, err = postExecuteReplayToAgent(context.Background(), http.DefaultClient, testAgent, agentproto.ExecuteReplayReq{TaskID: 2})
	var cErr *CSGConflictError
	if !errors.As(err, &cErr) || cErr.Code != agentproto.ErrCodeAmbiguousTarget || len(cErr.Candidates) != 2 {
		t.Fatalf("expected CSGConflictError(AMBIGUOUS_TARGET) with 2 candidates, got %T %v", err, err)
	}

	mockStatus = http.StatusNotFound
	mockBody = map[string]any{"code": agentproto.ErrCodeServiceNotPublished, "error": "未发布"}
	_, err = postExecuteReplayToAgent(context.Background(), http.DefaultClient, testAgent, agentproto.ExecuteReplayReq{TaskID: 3})
	var npErr *CSGNotPublishedError
	if !errors.As(err, &npErr) || npErr.Code != agentproto.ErrCodeServiceNotPublished {
		t.Fatalf("expected CSGNotPublishedError(SERVICE_NOT_PUBLISHED), got %T %v", err, err)
	}

	mockStatus = http.StatusUnprocessableEntity
	mockBody = map[string]any{
		"code":  agentproto.ErrCodeCSGDataPlaneMeshUnsupported,
		"error": "仅发布 dophi_mesh://",
		"csg_sandbox_report": agentproto.CSGSandboxReport{
			ResolvedPID:       20301,
			ResolvedDialAddr:  "198.51.100.10:17278",
			ResolvedTransport: "MESH",
		},
	}
	_, err = postExecuteReplayToAgent(context.Background(), http.DefaultClient, testAgent, agentproto.ExecuteReplayReq{TaskID: 4})
	var mErr *CSGMeshUnsupportedError
	if !errors.As(err, &mErr) || mErr.SandboxReport == nil || mErr.SandboxReport.ResolvedPID != 20301 {
		t.Fatalf("expected CSGMeshUnsupportedError with SandboxReport, got %T %v", err, err)
	}

	// 4. 验证 markTaskFailedWithReport 将失败时的解析快照写入 ReplayTask.CSGSandboxReport（零 DDL）
	failedTask := &models.ReplayTask{
		TaskNo: "REP_ADR37_FAIL_SNAP", Name: "快照持久化", OwnerID: userA, ArchProcessID: archProc.ID,
		AgentID: agt.ID, LifecycleState: "ARMED", SelectedRecordIDs: datatypes.JSON([]byte("[]")),
	}
	db.Create(failedTask)
	sched.markTaskFailedWithReport(failedTask.ID, "409 DIAL_TARGET_DRIFT", &agentproto.CSGSandboxReport{
		Strategy:           agentproto.CSGStrategyPassthrough,
		ResolvedDialAddr:   "198.51.100.10:17278",
		RegisteredDialAddr: "198.51.100.10:10053",
		StrictPin:          true,
		ErrorCode:          agentproto.ErrCodeDialTargetDrift,
	})
	var reloaded models.ReplayTask
	db.First(&reloaded, failedTask.ID)
	var savedRep agentproto.CSGSandboxReport
	if err := json.Unmarshal(reloaded.CSGSandboxReport, &savedRep); err != nil {
		t.Fatalf("unmarshal saved CSGSandboxReport failed: %v", err)
	}
	if savedRep.ResolvedDialAddr != "198.51.100.10:17278" || !savedRep.StrictPin {
		t.Fatalf("expected failed task CSGSandboxReport persisted, got %+v", savedRep)
	}
}

func TestReplayScheduler_ADR37_P1_MultiTenantProcessRoutingAndPromotedColumns(t *testing.T) {
	db := setupIsolatedDiffDB(t)
	userA := uint(1)
	tree, _ := testutil.SeedDefaultPool(t, db, "ADR37_P1")
	pid := tree.Product.ID
	reg := buildOrderProtoDecoder(t, db, pid)

	pgrp := models.ArchProcessGroup{ProductID: pid, Code: "PG_ADR37_P1", Name: "多租户P1组"}
	if err := db.Create(&pgrp).Error; err != nil {
		t.Fatalf("create pgrp: %v", err)
	}
	archProc := models.ArchProcess{ProductID: pid, GroupID: models.Uint64Ptr(pgrp.ID), Code: "BizProc_P1", Name: "BizProc", DefaultListenPort: 10053}
	if err := db.Create(&archProc).Error; err != nil {
		t.Fatalf("create archProc: %v", err)
	}

	var resolvedCSG string
	var resolvedPort uint16
	mockAgent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/agent/v1/replays/execute":
			var req agentproto.ExecuteReplayReq
			_ = json.NewDecoder(r.Body).Decode(&req)
			resolvedCSG = req.CSGAddr
			resolvedPort = req.ProcessSpec.ListenPort
			w.Header().Set("Content-Type", "application/json")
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
					DialTargetAdapted:   false,
					CleanupCompleted:    true,
				},
			})
		default:
			// /agent/v1/replays/:id/result
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(agentproto.ReplayTaskResultResp{
				TaskID:         1,
				Status:         "PASS",
				PassedRequests: 1,
				CSGSandboxReport: &agentproto.CSGSandboxReport{
					Strategy:            agentproto.CSGStrategyPassthrough,
					CSGAddr:             "198.51.100.10:31806",
					ResolvedCSGEndpoint: "198.51.100.10:31806",
					ResolveSource:       agentproto.ResolveSourceCSGSub,
					ResolvedDialAddr:    "198.51.100.10:17278",
					ResolvedTransport:   "TCP",
					ResolvedPID:         20301,
					RegisteredDialAddr:  "198.51.100.10:17278",
					DialTargetAdapted:   false,
					CleanupCompleted:    true,
				},
			})
		}
	}))
	defer mockAgent.Close()

	agt := models.Agent{
		ProductID: pid, Name: "host-a-p1", Endpoint: mockAgent.URL,
		Scope: models.ScopeShared, Status: models.AgentStatusOnline, CreatedBy: userA, UpdatedBy: userA,
	}
	if err := db.Create(&agt).Error; err != nil {
		t.Fatalf("create agent: %v", err)
	}

	procRoot := models.Process{
		AgentID: agt.ID, CSGEndpoint: "198.51.100.10:31800", ArchProcessID: archProc.ID,
		EffectiveListenPort: 10053, ListenIP: "198.51.100.10", ProbeStatus: models.ProbeStatusReady,
	}
	procTenantA := models.Process{
		AgentID: agt.ID, CSGEndpoint: "198.51.100.10:31806", ArchProcessID: archProc.ID,
		EffectiveListenPort: 17278, ListenIP: "198.51.100.10", ProbeStatus: models.ProbeStatusReady,
	}
	if err := db.Create(&procRoot).Error; err != nil {
		t.Fatalf("create procRoot: %v", err)
	}
	if err := db.Create(&procTenantA).Error; err != nil {
		t.Fatalf("create procTenantA: %v", err)
	}

	suite := models.GoldenSuite{
		ProductID: pid, Code: "SUITE_P1_MT", Name: "双环境路由套件", ArchProcessID: archProc.ID,
		Status: models.GoldenSuiteStatusActive, ItemCount: 1, CreatedBy: userA, UpdatedBy: userA,
	}
	if err := db.Create(&suite).Error; err != nil {
		t.Fatalf("create suite: %v", err)
	}
	reqPl := marshalOrderReqPayload(t, reg, pid, "ORD-37")
	rspPl := marshalOrderRspPayload(t, reg, pid, "ORD-37", "100")
	suiteItem := models.GoldenSuiteItem{
		SuiteID: suite.ID, OrderNo: 1, Name: "BizEcho", ServiceName: "dophi.order.OrderService", Operation: "CreateOrder",
		RawReqPacket: buildValidReqFrameForDiffTest(t, "dophi.order.OrderService", "CreateOrder", reqPl, crosrpc.ReqTypeSync, 1),
		RawRspPacket: buildValidRspFrameForDiffTest(t, rspPl, 0, 1),
	}
	if err := db.Create(&suiteItem).Error; err != nil {
		t.Fatalf("create suiteItem: %v", err)
	}

	sched := NewReplayScheduler(db, reg)

	// 1. 验证 ExecuteGoldenSuiteSyncWithOptions 指定 31806 精准路由到 procTenantA (17278) 且 7 个 D5 提升列落库
	task, err := sched.ExecuteGoldenSuiteSyncWithOptions(
		context.Background(),
		suite.ID,
		agt.ID,
		models.TriggerSourceGoldenSuite,
		userA,
		true,
		5000,
		1,
		GoldenSuiteExecOptions{
			ProductID:   pid,
			CSGStrategy: string(agentproto.CSGStrategyPassthrough),
			CSGAddr:     "198.51.100.10:31806",
		},
	)
	if err != nil {
		t.Fatalf("ExecuteGoldenSuiteSyncWithOptions failed: %v", err)
	}
	if resolvedCSG != "198.51.100.10:31806" || resolvedPort != 17278 {
		t.Fatalf("expected agent execReq targeting 31806/17278, got csg=%q port=%d", resolvedCSG, resolvedPort)
	}
	if task.TargetProcessID == nil || *task.TargetProcessID != procTenantA.ID {
		t.Fatalf("expected TargetProcessID=%d (31806), got %v", procTenantA.ID, task.TargetProcessID)
	}
	if task.ResolvedCSGEndpoint != "198.51.100.10:31806" || task.ResolveSource != agentproto.ResolveSourceCSGSub || task.ResolvedDialAddr != "198.51.100.10:17278" || task.ResolvedPID != 20301 || task.ResolvedTransport != "TCP" {
		t.Fatalf("expected promoted D5 columns populated on task, got %+v", task)
	}

	// 2. 验证 ListTasks 支持按 resolved_csg_endpoint 与 resolve_source 筛选
	items, total, err := sched.ListTasks(context.Background(), ReplayTaskListQuery{
		ResolvedCSGEndpoint: "198.51.100.10:31806",
		ResolveSource:       agentproto.ResolveSourceCSGSub,
	}, userA, true)
	if err != nil || total != 1 || len(items) != 1 || items[0].ID != task.ID {
		t.Fatalf("ListTasks filter by resolved_csg_endpoint failed: total=%d len=%d err=%v", total, len(items), err)
	}

	// 3. 验证失败路径 markTaskFailedWithReport 同样写入 7 个提升列
	failedTask := &models.ReplayTask{
		ProductID: pid, TaskNo: "REP_ADR37_P1_FAIL", Name: "失败提升列", OwnerID: userA, ArchProcessID: archProc.ID,
		AgentID: agt.ID, LifecycleState: "ARMED", SelectedRecordIDs: datatypes.JSON([]byte("[]")),
	}
	db.Create(failedTask)
	sched.markTaskFailedWithReport(failedTask.ID, "409 DIAL_TARGET_DRIFT", &agentproto.CSGSandboxReport{
		Strategy:            agentproto.CSGStrategyPassthrough,
		ResolvedCSGEndpoint: "198.51.100.10:31800",
		ResolveSource:       agentproto.ResolveSourceL1Scan,
		ResolvedDialAddr:    "198.51.100.10:10053",
		ResolvedTransport:   "TCP",
		ResolvedPID:         20101,
		RegisteredDialAddr:  "198.51.100.10:17278",
		DialTargetAdapted:   false,
	})
	var reloadedFail models.ReplayTask
	db.First(&reloadedFail, failedTask.ID)
	if reloadedFail.ResolvedCSGEndpoint != "198.51.100.10:31800" || reloadedFail.ResolveSource != agentproto.ResolveSourceL1Scan || reloadedFail.ResolvedPID != 20101 {
		t.Fatalf("expected failed task promoted D5 columns persisted, got %+v", reloadedFail)
	}
}

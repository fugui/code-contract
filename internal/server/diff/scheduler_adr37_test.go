package diff

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"code-contract/internal/server/decoder"
	"code-contract/models"
	"code-contract/pkg/agentproto"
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

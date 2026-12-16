package handlers_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"code-contract/config"
	"code-contract/handlers"
	"code-contract/internal/server/hub"
	"code-contract/internal/testutil"
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"code-contract/pkg/crosrpc"
)

func rotateTestCIToken(t *testing.T, r http.Handler, adminToken string) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/admin/ci-token/rotate", bytes.NewReader([]byte("{}")))
	req.Header.Set("Authorization", "Bearer "+adminToken)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("轮换 CI Token 失败: %d %s", w.Code, w.Body.String())
	}
	var resp struct {
		CIToken string `json:"ci_token"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	return resp.CIToken
}

func TestCIGateRuns_BusinessTables_EvaluateAudit_AntiIDOR_AndRecovery(t *testing.T) {
	// 1. 校验 BusinessTableNames() 外键拓扑倒序：contract_ci_gate_runs 位于 golden_suites 与 replay_tasks 之前
	tables := models.BusinessTableNames()
	cgrIdx, gsIdx, rtIdx := -1, -1, -1
	for i, name := range tables {
		switch name {
		case (models.CIGateRun{}).TableName():
			cgrIdx = i
		case (models.GoldenSuite{}).TableName():
			gsIdx = i
		case (models.ReplayTask{}).TableName():
			rtIdx = i
		}
	}
	if cgrIdx == -1 || gsIdx == -1 || rtIdx == -1 || cgrIdx >= gsIdx || cgrIdx >= rtIdx {
		t.Fatalf("BusinessTableNames() 顺序错误: cgr=%d, gs=%d, rt=%d (%v)", cgrIdx, gsIdx, rtIdx, tables)
	}

	db := testutil.SetupContractDB(t)
	r, _ := setupGoldenSuiteTestServer(t, db)
	adminUser, adminToken := createTestUser(t, db, "cgr_admin", config.AdminRole)
	ownerUser, ownerToken := createTestUser(t, db, "cgr_owner", "developer")
	_, otherToken := createTestUser(t, db, "cgr_other", "developer")

	// 基础架构与黄金套件（先创建产品域确保 CI Token 与后续请求处于同一产品上下文）
	prodTree, err := models.SeedTestProductTree(db, "CGR_PROD", &adminUser.ID)
	if err != nil {
		t.Fatalf("SeedTestProductTree 失败: %v", err)
	}
	pid := prodTree.Product.ID
	ver := testutil.PublishDefaultVersion(t, db, pid, "")
	if _, _, _, err := compileTestProtoSchemaForProduct(t, db, pid, "cgr_order_schema", models.ProtoCategoryBusiness, "v1", map[string]string{
		"order.proto": `syntax = "proto3"; package com.demo; message CreateReq { string order_id = 1; } message CreateRsp { int32 code = 1; } service OrderService { rpc Create (CreateReq) returns (CreateRsp); }`,
	}, true, false, ""); err != nil {
		t.Fatalf("compileTestProtoSchemaForProduct failed: %v", err)
	}
	ciToken := rotateTestCIToken(t, r, adminToken)

	mod := prodTree.Module
	if _, err := models.EnsureArchProfile(db, pid, mod, adminUser.ID); err != nil {
		t.Fatalf("EnsureArchProfile(mod) 失败: %v", err)
	}
	grp := models.ArchProcessGroup{ProductID: pid, Code: "GRP_CGR", Name: "门禁进程组"}
	db.Create(&grp)
	archProc := models.ArchProcess{
		ProductID:         pid,
		Code:              "sut-cgr-order",
		Name:              "订单门禁进程",
		GroupID:           models.Uint64Ptr(grp.ID),
		DefaultListenPort: 19601,
	}
	db.Create(&archProc)
	db.Create(&models.ModuleProcessBinding{
		ProductID:       pid,
		ModuleElementID: mod.ID,
		ArchProcessID:   archProc.ID,
		BindingSource:   models.BindingSourceManual,
	})

	invMod := models.PlatformArchElement{
		Identifier: "MOD_CGR_INV",
		NameCn:     "库存模块",
		NameEn:     "MOD_CGR_INV",
		Type:       models.ArchElemTypeModule,
		ParentID:   models.UintPtr(prodTree.Group.ID),
	}
	db.Create(&invMod)
	_, _ = models.EnsureArchProfile(db, pid, invMod, adminUser.ID)
	invSvc := models.ModuleService{ProductID: pid, ModuleElementID: models.UintPtr(invMod.ID), ServiceName: "com.demo.CgrInventoryService"}
	db.Create(&invSvc)
	db.Create(&models.ModuleDependency{
		ProductID:         pid,
		ConsumerElementID: mod.ID,
		ServiceID:         &invSvc.ID,
		ProviderElementID: models.UintPtr(invMod.ID),
	})

	// 2. 非法 JSON 400 -> 不产生 contract_ci_gate_runs 记录
	reqInvalid := httptest.NewRequest(http.MethodPost, "/api/gates/evaluate", bytes.NewReader([]byte("{invalid-json")))
	reqInvalid.Header.Set("X-Contract-CI-Token", ciToken)
	reqInvalid.Header.Set("Content-Type", "application/json")
	wInvalid := httptest.NewRecorder()
	r.ServeHTTP(wInvalid, reqInvalid)
	if wInvalid.Code != http.StatusBadRequest {
		t.Fatalf("非法 JSON 期望 400，实际 %d", wInvalid.Code)
	}
	var countAfterInvalid int64
	db.Model(&models.CIGateRun{}).Count(&countAfterInvalid)
	if countAfterInvalid != 0 {
		t.Fatalf("非法 JSON 不应落库门禁流水，实际 %d", countAfterInvalid)
	}

	callEvaluate := func(body handlers.GateEvaluateReq) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, "/api/gates/evaluate", bytes.NewReader(raw))
		req.Header.Set("X-Contract-CI-Token", ciToken)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	// 3. ARCH_PROCESS_NOT_FOUND (404)
	wProc404 := callEvaluate(handlers.GateEvaluateReq{TargetArchProcessID: 999991, EnvAgentID: 999992})
	if wProc404.Code != http.StatusNotFound {
		t.Fatalf("不存在进程期望 404，实际 %d", wProc404.Code)
	}

	// 4. AGENT_NOT_FOUND (404)
	wAgent404 := callEvaluate(handlers.GateEvaluateReq{TargetArchProcessID: archProc.ID, EnvAgentID: 999992})
	if wAgent404.Code != http.StatusNotFound {
		t.Fatalf("不存在 Agent 期望 404，实际 %d", wAgent404.Code)
	}

	// 5. PRIVATE Agent -> 403 REJECTED / SCOPE_NOT_SHARED (记录 owner 快照用于 Anti-IDOR)
	privAgent := models.Agent{
		ProductID: pid,
		Name:      "AGENT_PRIV_CGR",
		Endpoint:  "http://127.0.0.1:19699",
		Scope:     models.ScopePrivate,
		OwnerID:   &ownerUser.ID,
		Status:    models.AgentStatusOnline,
	}
	db.Create(&privAgent)
	wPriv := callEvaluate(handlers.GateEvaluateReq{TargetArchProcessID: archProc.ID, EnvAgentID: privAgent.ID})
	if wPriv.Code != http.StatusForbidden {
		t.Fatalf("PRIVATE Agent 期望 403，实际 %d", wPriv.Code)
	}

	// 6. Offline SHARED Agent -> 503 GATED_ENV_NOT_READY
	offAgent := models.Agent{
		ProductID: pid,
		Name:      "AGENT_OFF_CGR",
		Endpoint:  "http://127.0.0.1:19698",
		Scope:     models.ScopeShared,
		Status:    models.AgentStatusOffline,
	}
	db.Create(&offAgent)
	wOff := callEvaluate(handlers.GateEvaluateReq{TargetArchProcessID: archProc.ID, EnvAgentID: offAgent.ID})
	if wOff.Code != http.StatusServiceUnavailable {
		t.Fatalf("离线 Agent 期望 503，实际 %d", wOff.Code)
	}

	// 7. Mock Online Agent Server（切换返回值：PASS / VIOLATION / BREAKING）
	reqPkt := buildTestCrosReqFrame(8101, crosrpc.ReqTypeSync, "com.demo.OrderService", "Create", nil)
	rspGood := buildTestCrosRspFrame(8101, crosrpc.MsgTypeRsp, 1, 0, "com.demo.OrderService", "Create", nil)
	rspBad := buildTestCrosRspFrame(8101, crosrpc.MsgTypeRsp, 1, 99, "com.demo.OrderService", "Create", nil)

	mode := "PASS"
	agentSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/agent/v1/replays/execute" {
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"status": "RUNNING"})
			return
		}
		w.WriteHeader(http.StatusOK)
		switch mode {
		case "VIOLATION":
			_ = json.NewEncoder(w).Encode(agentproto.ReplayTaskResultResp{
				TaskID:         1,
				Status:         models.ReplayResultPass,
				TotalRequests:  1,
				PassedRequests: 1,
				ObservedEgressCalls: []agentproto.ObservedEgressCall{
					{ServiceName: "com.rogue.ShadowService", Operation: "Hack", DstAddr: "10.0.0.9:80", CallCount: 1, MatchStatus: "UNDECLARED"},
				},
				Details: fmt.Sprintf(`[{"record_id":1,"status":"PASS","actual_rsp_hex":"%x"}]`, rspGood),
			})
		case "BREAKING":
			_ = json.NewEncoder(w).Encode(agentproto.ReplayTaskResultResp{
				TaskID:         2,
				Status:         models.ReplayResultFailed,
				TotalRequests:  1,
				PassedRequests: 0,
				ObservedEgressCalls: []agentproto.ObservedEgressCall{
					{ServiceName: "com.demo.CgrInventoryService", Operation: "Check", DstAddr: "10.0.0.5:90", CallCount: 1, MatchStatus: "SCOPED_HIT"},
				},
				Details: fmt.Sprintf(`[{"record_id":1,"status":"FAILED","actual_rsp_hex":"%x"}]`, rspBad),
			})
		default:
			_ = json.NewEncoder(w).Encode(agentproto.ReplayTaskResultResp{
				TaskID:         3,
				Status:         models.ReplayResultPass,
				TotalRequests:  1,
				PassedRequests: 1,
				ObservedEgressCalls: []agentproto.ObservedEgressCall{
					{ServiceName: "com.demo.CgrInventoryService", Operation: "Check", DstAddr: "10.0.0.5:90", CallCount: 1, MatchStatus: "SCOPED_HIT"},
				},
				Details: fmt.Sprintf(`[{"record_id":1,"status":"PASS","actual_rsp_hex":"%x"}]`, rspGood),
			})
		}
	}))
	defer agentSrv.Close()

	sharedAgent := models.Agent{
		ProductID: pid,
		Name:      "AGENT_SHARED_CGR",
		Endpoint:  agentSrv.URL,
		Scope:     models.ScopeShared,
		Status:    models.AgentStatusOnline,
		ClaimCode: "cgr-claim",
	}
	db.Create(&sharedAgent)

	// 8. PROCESS_NOT_MOUNTED (400)
	wNotMounted := callEvaluate(handlers.GateEvaluateReq{TargetArchProcessID: archProc.ID, EnvAgentID: sharedAgent.ID})
	if wNotMounted.Code != http.StatusBadRequest {
		t.Fatalf("未挂载进程期望 400，实际 %d", wNotMounted.Code)
	}

	// 9. Process DISARMED -> 503 GATED_ENV_NOT_READY
	proc := models.Process{
		AgentID:             sharedAgent.ID,
		ArchProcessID:       archProc.ID,
		EffectiveListenPort: 19601,
		ProbeStatus:         models.ProbeStatusDisarmed,
	}
	db.Create(&proc)
	wDisarmed := callEvaluate(handlers.GateEvaluateReq{TargetArchProcessID: archProc.ID, EnvAgentID: sharedAgent.ID})
	if wDisarmed.Code != http.StatusServiceUnavailable {
		t.Fatalf("进程未就绪期望 503，实际 %d", wDisarmed.Code)
	}

	// 10. SUITE_NOT_FOUND (404)
	db.Model(&proc).Update("probe_status", models.ProbeStatusArmed)
	wNoSuite := callEvaluate(handlers.GateEvaluateReq{TargetArchProcessID: archProc.ID, EnvAgentID: sharedAgent.ID})
	if wNoSuite.Code != http.StatusNotFound {
		t.Fatalf("无套件期望 404，实际 %d", wNoSuite.Code)
	}

	// 11. SUITE_EMPTY (400)
	emptySuite := models.GoldenSuite{
		ProductID: pid, Code: "SUITE_CGR_EMPTY", Name: "空套件", ArchProcessID: archProc.ID, Status: "ACTIVE",
	}
	db.Create(&emptySuite)
	wEmpty := callEvaluate(handlers.GateEvaluateReq{
		TargetArchProcessID: archProc.ID, EnvAgentID: sharedAgent.ID, GoldenSuiteID: &emptySuite.ID,
	})
	if wEmpty.Code != http.StatusBadRequest {
		t.Fatalf("空套件期望 400，实际 %d", wEmpty.Code)
	}

	// 准备非空活跃套件
	validSuite := models.GoldenSuite{
		ProductID: pid, Code: "SUITE_CGR_VALID", Name: "有效套件", ArchProcessID: archProc.ID, Status: "ACTIVE",
	}
	db.Create(&validSuite)
	db.Create(&models.GoldenSuiteItem{
		SuiteID: validSuite.ID, OrderNo: 1, Name: "CGR Case", ServiceName: "com.demo.OrderService",
		Operation: "Create", RawReqPacket: reqPkt, RawRspPacket: rspGood, BaselineStatus: 0,
	})

	// 12. 422 GATED_VIOLATION / 422 GATED_BREAKING_DIFF / 200 PASSED（携带调用上下文）
	mode = "VIOLATION"
	wViol := callEvaluate(handlers.GateEvaluateReq{
		TargetArchProcessID: archProc.ID, EnvAgentID: sharedAgent.ID, GoldenSuiteID: &validSuite.ID, TimeoutSeconds: 10,
	})
	if wViol.Code != http.StatusUnprocessableEntity {
		t.Fatalf("违规调用期望 422，实际 %d: %s", wViol.Code, wViol.Body.String())
	}

	mode = "BREAKING"
	wBreak := callEvaluate(handlers.GateEvaluateReq{
		TargetArchProcessID: archProc.ID, EnvAgentID: sharedAgent.ID, GoldenSuiteID: &validSuite.ID, TimeoutSeconds: 10,
	})
	if wBreak.Code != http.StatusUnprocessableEntity {
		t.Fatalf("破坏性回归期望 422，实际 %d: %s", wBreak.Code, wBreak.Body.String())
	}

	mode = "PASS"
	mrIID := 909
	wPass := callEvaluate(handlers.GateEvaluateReq{
		TargetArchProcessID: archProc.ID,
		EnvAgentID:          sharedAgent.ID,
		GoldenSuiteID:       &validSuite.ID,
		TimeoutSeconds:      10,
		CallerRepo:          "arch/order-service",
		CallerCommitSHA:     "deadbeef1234567890abcdef",
		CallerMRIID:         &mrIID,
		PipelineURL:         "https://ci.example.com/pipelines/9988",
	})
	if wPass.Code != http.StatusOK {
		t.Fatalf("全量通过期望 200，实际 %d: %s", wPass.Code, wPass.Body.String())
	}

	// 验证落库台账准确性
	var allRuns []models.CIGateRun
	if err := db.Order("id ASC").Find(&allRuns).Error; err != nil {
		t.Fatalf("查询 CIGateRun 失败: %v", err)
	}
	if len(allRuns) != 11 {
		t.Fatalf("期望 11 条门禁流水（含前置拦截与终态），实际 %d", len(allRuns))
	}
	lastRun := allRuns[len(allRuns)-1]
	if lastRun.GateStatus != models.CIGateStatusPassed ||
		lastRun.ReplayTaskID == nil ||
		lastRun.GoldenSuiteID == nil ||
		lastRun.CallerRepo != "arch/order-service" ||
		lastRun.CallerCommitSHA != "deadbeef1234567890abcdef" ||
		lastRun.CallerMRIID == nil || *lastRun.CallerMRIID != 909 ||
		lastRun.PipelineURL != "https://ci.example.com/pipelines/9988" ||
		!strings.Contains(lastRun.MarkdownReport, "PASSED") ||
		lastRun.FinishedAt == nil {
		t.Fatalf("PASSED 台账字段不完整: %+v", lastRun)
	}

	// 13. 只读列表与详情 Anti-IDOR 验证
	reqListOther := httptest.NewRequest(http.MethodGet, "/api/ci-gate-runs?page=1&page_size=25", nil)
	reqListOther.Header.Set("Authorization", "Bearer "+otherToken)
	wListOther := httptest.NewRecorder()
	r.ServeHTTP(wListOther, reqListOther)
	if wListOther.Code != http.StatusOK {
		t.Fatalf("普通用户查询共享流水期望 200，实际 %d: %s", wListOther.Code, wListOther.Body.String())
	}
	var listOtherResp struct {
		Items []models.CIGateRun `json:"items"`
		Total int64              `json:"total"`
	}
	_ = json.Unmarshal(wListOther.Body.Bytes(), &listOtherResp)
	if listOtherResp.Total != 10 {
		t.Fatalf("第三方用户期望隐藏 1 条 PRIVATE Agent 拒绝流水仅见 10 条，实际 %d", listOtherResp.Total)
	}

	// 查找 PRIVATE 拒绝流水 ID
	var privRun models.CIGateRun
	if err := db.Where("agent_scope = ?", models.ScopePrivate).First(&privRun).Error; err != nil {
		t.Fatalf("未找到 PRIVATE 拒绝流水: %v", err)
	}
	// 第三方用户访问 PRIVATE 流水详情 -> 403
	reqDetOther := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/ci-gate-runs/%d", privRun.ID), nil)
	reqDetOther.Header.Set("Authorization", "Bearer "+otherToken)
	wDetOther := httptest.NewRecorder()
	r.ServeHTTP(wDetOther, reqDetOther)
	if wDetOther.Code != http.StatusForbidden {
		t.Fatalf("第三方用户越权查看 PRIVATE 拒绝流水期望 403，实际 %d", wDetOther.Code)
	}
	// PRIVATE Agent Owner 查看自己流水 -> 200
	reqDetOwner := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/ci-gate-runs/%d", privRun.ID), nil)
	reqDetOwner.Header.Set("Authorization", "Bearer "+ownerToken)
	wDetOwner := httptest.NewRecorder()
	r.ServeHTTP(wDetOwner, reqDetOwner)
	if wDetOwner.Code != http.StatusOK {
		t.Fatalf("PRIVATE Agent owner 查看流水期望 200，实际 %d", wDetOwner.Code)
	}
	// 管理员按 gate_status=PASSED 过滤 -> 仅 1 条
	reqFilter := httptest.NewRequest(http.MethodGet, "/api/ci-gate-runs?gate_status=PASSED&search=order-service", nil)
	reqFilter.Header.Set("Authorization", "Bearer "+adminToken)
	wFilter := httptest.NewRecorder()
	r.ServeHTTP(wFilter, reqFilter)
	var filterResp struct {
		Total int64 `json:"total"`
	}
	_ = json.Unmarshal(wFilter.Body.Bytes(), &filterResp)
	if filterResp.Total != 1 {
		t.Fatalf("按 PASSED + caller_repo 过滤期望 1 条，实际 %d", filterResp.Total)
	}

	// 14. 主控重启遗留 RUNNING 对账为 ERROR
	staleRun := models.CIGateRun{
		ProductID:       pid,
		VersionID:       ver.ID,
		GateRunNo:       "CGR_STALE_RUNNING",
		ArchProcessID:   archProc.ID,
		EnvAgentID:      sharedAgent.ID,
		ArchProcessName: archProc.Name,
		AgentName:       sharedAgent.Name,
		AgentScope:      models.ScopeShared,
		GateStatus:      models.CIGateStatusRunning,
		StartedAt:       time.Now().Add(-5 * time.Minute),
	}
	if err := db.Create(&staleRun).Error; err != nil {
		t.Fatalf("创建遗留 RUNNING 流水失败: %v", err)
	}
	reconciled, err := hub.ReconcileStaleCIGateRuns(context.Background(), db)
	if err != nil {
		t.Fatalf("ReconcileStaleCIGateRuns 失败: %v", err)
	}
	if reconciled != 1 {
		t.Fatalf("期望对账 1 条 RUNNING 流水，实际 %d", reconciled)
	}
	var afterStale models.CIGateRun
	db.First(&afterStale, staleRun.ID)
	if afterStale.GateStatus != models.CIGateStatusError || afterStale.FinishedAt == nil || afterStale.ErrorMessage == "" {
		t.Fatalf("期望遗留 RUNNING 转为 ERROR 且填充 finished_at/error_message，实际 %+v", afterStale)
	}
}

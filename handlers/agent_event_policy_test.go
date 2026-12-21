package handlers_test

import (
	"bytes"
	"code-contract/internal/server/hub"
	"code-contract/pkg/agentproto"
	"code-contract/pkg/crosrpc"
	"context"
	"encoding/json"
	"fmt"
	"gorm.io/datatypes"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	commonAudit "code-common/backend/audit"
	"code-contract/config"
	"code-contract/internal/testutil"
	"code-contract/models"
)

func TestAgentEventPolicies(t *testing.T) {
	db := testutil.SetupContractDB(t)
	_ = commonAudit.Close(context.Background())
	commonAudit.Init(db, commonAudit.InitOptions{BatchSize: 1, FlushPeriod: 20 * time.Millisecond})
	defer commonAudit.Close(context.Background())
	r, _ := setupGoldenSuiteTestServer(t, db)
	user, admin := createTestUser(t, db, "policy_admin", config.AdminRole)
	_, member := createTestUser(t, db, "policy_user", "user")
	tree, _ := testutil.SeedDefaultPool(t, db, "POLICY")
	product := tree.Product.ID
	testutil.PublishDefaultVersion(t, db, product, "fp-policy")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("pid") != "55" {
			http.Error(w, "gone", 422)
			return
		}
		fmt.Fprint(w, `{"resolved_uid":77,"resolved_pid":55,"inject_ready":true}`)
	}))
	defer srv.Close()
	a := models.Agent{ProductID: product, Name: "shared", Scope: models.ScopeShared, Endpoint: srv.URL, Status: models.AgentStatusOnline}
	arch := models.ArchProcess{ProductID: product, Code: "wal", Name: "wal"}
	for _, o := range []any{&a, &arch} {
		if err := db.Create(o).Error; err != nil {
			t.Fatal(err)
		}
	}
	for i, ep := range []string{"A", "B"} {
		p := models.Process{AgentID: a.ID, ArchProcessID: arch.ID, CSGEndpoint: ep, ResolvedPID: uint32(55 + i)}
		if err := db.Create(&p).Error; err != nil {
			t.Fatal(err)
		}
	}
	url := fmt.Sprintf("/api/agents/%d/event-policies", a.ID)
	call := func(token, method, path, body string, code int) string {
		t.Helper()
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		if w.Code != code {
			t.Fatalf("%s %s 期望 %d 返回 %d %s", path, body, code, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	if strings.Count(call(member, "GET", url, "", 200), `"mode":"OFF"`) != 2 {
		t.Fatal("未配置应关闭")
	}
	for _, route := range r.Routes() {
		if strings.Contains(route.Path, "event-injection-grants") {
			t.Fatal("仍注册旧接口")
		}
	}
	body := `{"csg_endpoint":"A","mode":"MANUAL_CI","bound_tenant_uid":99}`
	call(member, "PUT", url, body, 403)
	for _, invalid := range []string{`{"mode":"MANUAL"}`, `{"mode":"foo","csg_endpoint":"A"}`, `{"mode":"MANUAL","csg_endpoint":"B"}`} {
		call(admin, "PUT", url, invalid, 422)
	}
	if !strings.Contains(call(admin, "PUT", url, body, 200), `"bound_tenant_uid":77`) {
		t.Fatal("应保存实际目标 UID")
	}
	if !strings.Contains(call(member, "GET", "/api/contract-event-bindings/impact", "", 200), "MANUAL_CI") {
		t.Fatal("缺少 CI 影响")
	}
	body = fmt.Sprintf(`{"topic":"notify","payload_schema":"custom","publisher_process_id":%d,"subscriber_process_id":%d,"entry_operation":"Get","enabled":true}`, arch.ID, arch.ID)
	call(admin, "POST", "/api/contract-event-bindings", body, 201)
	if err := commonAudit.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	var log models.SysAuditLog
	if err := db.Where("target_type=? AND action=?", "event_binding", "create").First(&log).Error; err != nil || log.UserID != user.ID || !strings.Contains(log.AfterData, "affected_environments") || !strings.Contains(log.AfterData, "MANUAL_CI") {
		t.Fatalf("绑定影响未留痕 %v %+v", err, log)
	}
	srv.Close()
	call(admin, "PUT", url, `{"mode":"OFF","csg_endpoint":"A"}`, 200)
}

// 通过正式门禁、实际版本描述符和模拟 Agent，区分预检失败与 RPC 通过但缺消费。
func TestEventGateEvidenceAndLease(t *testing.T) {
	db := testutil.SetupContractDB(t)
	r, _ := setupGoldenSuiteTestServer(t, db)
	admin, jwt := createTestUser(t, db, "event_gate_admin", config.AdminRole)
	tree, _ := testutil.SeedDefaultPool(t, db, "EVENTGATE")
	pid := tree.Product.ID
	v := testutil.PublishDefaultVersion(t, db, pid, "")
	if _, _, _, err := compileTestProtoSchemaForProduct(t, db, pid, "event_gate", models.ProtoCategoryBusiness, "v1", map[string]string{"wal.proto": `syntax="proto3"; package demo;
 message Req {int32 action_id=1;} message Reply {repeated int32 action_ids=1;}
 service WAL {rpc Start(Req) returns(Reply);rpc WALGetResultPeriodicScanA(Req) returns(Reply);}
 service SC {rpc SCQueueActionA(Req) returns(Reply);rpc SCGetActionResultA(Req) returns(Reply);}`}, true, false, ""); err != nil {
		t.Fatal(err)
	}
	ci := rotateTestCIToken(t, r, jwt)
	create := func(x any) {
		t.Helper()
		if err := db.Create(x).Error; err != nil {
			t.Fatal(err)
		}
	}
	arch := models.ArchProcess{ProductID: pid, Name: "WAL", Code: "wal"}
	create(&arch)
	sc := models.ArchProcess{ProductID: pid, Name: "SC", Code: "sc"}
	create(&sc)
	b := models.DefaultContractEventBindingTemplates()[0]
	b.ProductID, b.VersionID, b.PublisherProcessID, b.SubscriberProcessID = pid, v.ID, &sc.ID, &arch.ID
	b.EntryOperation = "WALGetResultPeriodicScanA"
	create(&b)
	suite := models.GoldenSuite{ProductID: pid, ArchProcessID: arch.ID, Name: "回归", Code: "gs"}
	create(&suite)
	encode := func(x any) []byte {
		v, err := json.Marshal(x)
		if err != nil {
			t.Error(err)
		}
		return v
	}
	mockEvidence := func(mock string, action byte) datatypes.JSON {
		mq, mr, err := crosrpc.BuildSynthesizedMockPairFrames("demo.SC", mock, []byte{8, action}, []byte{10, 1, action}, 0)
		if err != nil {
			t.Fatal(err)
		}
		return encode([]agentproto.MockRuleDownstream{{ReqPacket: mq, RspPackets: [][]byte{mr}}})
	}
	item := func(i int, op, mock string) models.GoldenSuiteItem {
		it := models.GoldenSuiteItem{SuiteID: suite.ID, CreatedBy: admin.ID, OrderNo: i, ServiceName: "demo.WAL", Operation: op, Name: op,
			RawReqPacket: buildTestCrosReqFrame(uint64(i), crosrpc.ReqTypeSync, "demo.WAL", op, nil),
			RawRspPacket: buildTestCrosRspFrame(uint64(i), crosrpc.MsgTypeRsp, 1, 0, "demo.WAL", op, nil),
			ScopedMocks:  mockEvidence(mock, 17)}
		create(&it)
		return it
	}
	pre, target := item(1, "Start", "SCQueueActionA"), item(2, b.EntryOperation, "SCGetActionResultA")
	var mu sync.Mutex
	status := ""
	var sent agentproto.ExecuteReplayReq
	dispatches := 0
	var queued func()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch req.URL.Path {
		case "/agent/v1/event-channel/status":
			if queued != nil {
				queued()
				queued = nil
			}
			fmt.Fprintf(w, `{"resolved_uid":33,"resolved_pid":%s,"inject_ready":true}`, req.URL.Query().Get("pid"))
		case "/agent/v1/replays/execute":
			dispatches++
			sent = agentproto.ExecuteReplayReq{}
			if err := json.NewDecoder(req.Body).Decode(&sent); err != nil {
				t.Error(err)
			}
			fmt.Fprint(w, `{"status":"RUNNING"}`)
		default:
			var trace []agentproto.EventTraceEntry
			if status != "" && len(sent.EventInjectionPlans) > 0 {
				trace = []agentproto.EventTraceEntry{{PlanIdempotencyKey: sent.EventInjectionPlans[0].IdempotencyKey, PreconditionItemID: pre.ID, RecordID: target.ID, EventRecordID: 99, Topic: b.Topic, Status: status, Attempts: 2, TargetUID: 33}}
			}
			details := []map[string]any{}
			for _, it := range []models.GoldenSuiteItem{pre, target} {
				d := map[string]any{"status": "PASS", "record_id": it.ID, "actual_rsp_hex": fmt.Sprintf("%x", it.RawRspPacket)}
				if it.ID == target.ID {
					d["event_trace"] = trace
				}
				details = append(details, d)
			}
			json.NewEncoder(w).Encode(agentproto.ReplayTaskResultResp{TaskID: sent.TaskID, Status: "PASS", TotalRequests: 2, PassedRequests: 2, Details: string(encode(details))})
		}
	}))
	defer srv.Close()
	a := models.Agent{ProductID: pid, Name: "A", Endpoint: srv.URL, Scope: models.ScopeShared, Status: models.AgentStatusOnline}
	create(&a)
	uid := uint32(33)
	proc := models.Process{AgentID: a.ID, ArchProcessID: arch.ID, CSGEndpoint: "A", ResolvedPID: 55, ResolvedUID: &uid, ProbeStatus: models.ProbeStatusArmed, EffectiveListenPort: 19087}
	create(&proc)
	policy := models.AgentEventPolicy{ProductID: pid, AgentID: a.ID, CSGEndpoint: "A", BoundTenantUID: &uid, Mode: models.EventPolicyManual}
	create(&policy)
	endpoint := "A"
	gate := func(token string, code int, want string) {
		t.Helper()
		req := httptest.NewRequest("POST", "/api/gates/evaluate", bytes.NewReader(encode(map[string]any{"target_arch_process_id": arch.ID, "env_agent_id": a.ID, "csg_addr": endpoint, "wait_lease_seconds": 2})))
		req.Header.Set("Content-Type", "application/json")
		if token == jwt {
			req.Header.Set("Authorization", "Bearer "+jwt)
		} else {
			req.Header.Set("X-Contract-CI-Token", token)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != code || !strings.Contains(w.Body.String(), want) {
			t.Fatalf("期望 %d %s 得到 %d %s", code, want, w.Code, w.Body.String())
		}
		var fresh models.Agent
		if db.First(&fresh, a.ID).Error != nil || fresh.LeaseType != "" {
			t.Fatal("门禁未释放租约")
		}
	}
	gate(ci, 422, "STATEFUL_OPERATION_REQUIRES_EVENT_CHAIN")
	update := func(row any, col string, value any) {
		if err := db.Model(row).Update(col, value).Error; err != nil {
			t.Error(err)
		}
	}
	update(&target, "item_status", models.GoldenItemStatusDraft)
	resp := doAuthedJSONReq(r, "POST", fmt.Sprintf("/api/golden-suites/%d/execute-drafts", suite.ID), jwt, pid, map[string]any{"env_agent_id": a.ID, "item_ids": []uint64{target.ID}, "csg_addr": "A"})
	if resp.Code != 422 || !strings.Contains(resp.Body.String(), "STATEFUL_OPERATION_REQUIRES_EVENT_CHAIN") {
		t.Fatalf("草稿缺计划 %d %s", resp.Code, resp.Body.String())
	}
	update(&target, "item_status", models.GoldenItemStatusActive)
	payload := make([]byte, 16)
	payload[8] = 17
	update(&target, "event_injection_snapshots", datatypes.JSON(encode([]agentproto.EventInjectionPlan{{ReferenceType: "SUITE_ITEM", TargetRecordID: target.ID, EventRecordID: models.Uint64Ptr(99), SourcePublisherArchID: sc.ID, SourceBindingIDs: []uint64{b.ID}, PreconditionItemID: pre.ID, Topic: b.Topic, PayloadSnapshot: payload}})))
	for _, token := range []string{ci, jwt} {
		gate(token, 403, "EVENT_INJECTION_SHARED_FORBIDDEN")
	}
	update(&policy, "mode", models.EventPolicyOff)
	resp = doAuthedJSONReq(r, "POST", fmt.Sprintf("/api/golden-suites/%d/execute", suite.ID), jwt, pid, map[string]any{"env_agent_id": a.ID, "csg_addr": "A", "authorize_shared_event_injection": true, "grant_target_type": "GOLDEN_SUITE", "grant_target_id": suite.ID})
	if resp.Code != 403 || !strings.Contains(resp.Body.String(), "EVENT_INJECTION_SHARED_FORBIDDEN") {
		t.Fatalf("旧参数越权 %d %s", resp.Code, resp.Body.String())
	}
	update(&policy, "mode", models.EventPolicyManualCI)
	if err := hub.AcquireAgentLeases(context.Background(), db, []uint64{a.ID}, models.AgentLeaseRecording, 999, 1, 10*time.Second); err != nil {
		t.Fatal(err)
	}
	resp = doAuthedJSONReq(r, "POST", fmt.Sprintf("/api/golden-suites/%d/execute", suite.ID), jwt, pid, map[string]any{"env_agent_id": a.ID, "csg_addr": "A"})
	var held models.Agent
	if resp.Code != 409 || db.First(&held, a.ID).Error != nil || held.LeaseType != models.AgentLeaseRecording || held.LeaseRefID == nil || *held.LeaseRefID != 999 {
		t.Fatalf("管理员手工回归不得抢占租约 %d %s", resp.Code, resp.Body.String())
	}
	if err := hub.ReleaseAgentLeases(context.Background(), db, []uint64{a.ID}, models.AgentLeaseRecording, 999); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		row            any
		col            string
		value, restore any
		code           int
		reason         string
	}{
		{&policy, "mode", "OFF", "MANUAL_CI", 403, "EVENT_INJECTION_SHARED_FORBIDDEN"},
		{&policy, "mode", "MANUAL", "MANUAL_CI", 403, "EVENT_INJECTION_SHARED_FORBIDDEN"},
		{&b, "enabled", false, true, 422, "EVENT_INJECTION_PLAN_INVALID"},
		{&proc, "resolved_p_id", 56, 57, 422, "EVENT_INJECTION_PLAN_INVALID"},
	} {
		if err := hub.AcquireAgentLeases(context.Background(), db, []uint64{a.ID}, models.AgentLeaseReplay, 998, 1, 10*time.Second); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		queued = func() {
			go func() {
				time.Sleep(80 * time.Millisecond)
				update(tc.row, tc.col, tc.value)
				if err := hub.ReleaseAgentLeases(context.Background(), db, []uint64{a.ID}, models.AgentLeaseReplay, 998); err != nil {
					t.Error(err)
				}
			}()
		}
		mu.Unlock()
		gate(ci, tc.code, tc.reason)
		update(tc.row, tc.col, tc.restore)
	}
	if dispatches != 0 {
		t.Fatal("预检或复核失败仍然下发")
	}
	gate(ci, 422, "未确认消费")
	mu.Lock()
	status = agentproto.EventTraceStatusInjectedNotConsumed
	mu.Unlock()
	gate(jwt, 422, "未确认消费")
	var result models.ReplayItem
	if err := db.Where("task_id=? AND suite_item_id=?", sent.TaskID, target.ID).First(&result).Error; err != nil || result.ResultStatus != "PASS" || !strings.Contains(string(result.EventTrace), "injected_not_consumed") {
		t.Fatalf("未保留断言和消费证据 %v %s %s", err, result.ResultStatus, result.EventTrace)
	}
	mu.Lock()
	status = agentproto.EventTraceStatusConsumed
	mu.Unlock()
	gate(ci, 200, "PASSED")
	if sent.ExpectedTargetPID != 57 || sent.ExpectedTenantUID == nil || *sent.ExpectedTenantUID != 33 || len(sent.AllowedTopics) != 1 || sent.AllowedTopics[0] != b.Topic {
		t.Fatalf("下发范围错误 %+v", sent.AllowedTopics)
	}

	// 同一策略下重录另一组完整的排队应答、通知及结果查询。
	_, member := createTestUser(t, db, "event_member", "user")
	manual := func(code int) {
		t.Helper()
		w := doAuthedJSONReq(r, "POST", fmt.Sprintf("/api/golden-suites/%d/execute", suite.ID), member, pid, map[string]any{"env_agent_id": a.ID, "csg_addr": endpoint})
		if w.Code != code {
			t.Fatalf("手工 %s 返回 %d %s", endpoint, w.Code, w.Body.String())
		}
		if code != 201 {
			return
		}
		var task models.ReplayTask
		if err := json.Unmarshal(w.Body.Bytes(), &task); err != nil || task.ID == 0 {
			t.Fatalf("任务 %v %s", err, w.Body.String())
		}
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(30 * time.Millisecond) {
			var agent models.Agent
			if db.First(&agent, a.ID).Error == nil && agent.LeaseType == "" {
				if db.First(&task, task.ID).Error != nil || task.ResultStatus != "PASS" {
					t.Fatalf("手工回归未通过 %s %s", task.ResultStatus, task.ErrorMessage)
				}
				return
			}
		}
		t.Fatal("手工任务未释放租约")
	}
	update(&policy, "mode", models.EventPolicyManual)
	manual(201)
	before := models.ComputeEventPlanFingerprint(sent.EventInjectionPlans)
	update(&pre, "scoped_mocks", mockEvidence("SCQueueActionA", 27))
	update(&target, "scoped_mocks", mockEvidence("SCGetActionResultA", 27))
	payload[8] = 27
	plan := sent.EventInjectionPlans[0]
	plan.PayloadSnapshot = payload
	plan.IdempotencyKey = ""
	update(&target, "event_injection_snapshots", datatypes.JSON(encode([]agentproto.EventInjectionPlan{plan})))
	manual(201)
	if before == models.ComputeEventPlanFingerprint(sent.EventInjectionPlans) {
		t.Fatal("重录后计划摘要未变")
	}
	other := models.Process{AgentID: a.ID, ArchProcessID: arch.ID, CSGEndpoint: "B", ResolvedPID: 66, ResolvedUID: &uid, ProbeStatus: models.ProbeStatusArmed, EffectiveListenPort: 19088}
	create(&other)
	endpoint = "B"
	manual(403)
	gate(ci, 403, "EVENT_INJECTION_SHARED_FORBIDDEN")
	update(&target, "event_injection_snapshots", datatypes.JSON("[]"))
	update(&b, "enabled", false)
	for _, ep := range []string{"A", "B"} {
		endpoint = ep
		manual(201)
		gate(ci, 200, "PASSED")
		if len(sent.AllowedTopics)+len(sent.EventInjectionPlans) != 0 {
			t.Fatal("纯 RPC 携带额外主题或计划")
		}
	}
}

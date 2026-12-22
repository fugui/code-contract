package diff

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"code-contract/internal/testutil"
	"code-contract/models"
	"code-contract/pkg/agentproto"
)

func TestTenantPolicyMatrixAndDrift(t *testing.T) {
	db := testutil.SetupContractDB(t)
	uid := uint32(17)
	ready := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("pid") != "88" || r.Header.Get(agentproto.HeaderClaimCode) != "test" {
			http.Error(w, "missing", 422)
			return
		}
		fmt.Fprintf(w, `{"resolved_uid":%d,"resolved_pid":88,"inject_ready":%t}`, uid, ready)
	}))
	defer srv.Close()
	ag := models.Agent{ID: 1, ProductID: 1, Endpoint: srv.URL, Scope: models.ScopeShared, ClaimCode: "test"}
	bound := uid
	p := models.Process{AgentID: ag.ID, Agent: &ag, CSGEndpoint: "A", ResolvedPID: 88, ResolvedUID: &bound, ArchProcessID: 2}
	s := NewReplayScheduler(db, nil)
	pol := models.AgentEventPolicy{ProductID: 1, AgentID: 1, CSGEndpoint: "A", BoundTenantUID: &bound}
	plans := []agentproto.EventInjectionPlan{{Topic: "t", SourcePublisherArchID: 3, SourceBindingIDs: []uint64{1}}}
	bindings := []models.ContractEventBinding{{ID: 1, Topic: "t", Status: models.EventBindingStatusEnabled, Enabled: true, Stateful: true, InjectEnabled: true, PublisherProcessID: models.Uint64Ptr(3), SubscriberProcessID: models.Uint64Ptr(2)}}
	check := func(ci bool, code string) string {
		t.Helper()
		meta, err := s.authorizeEvents(context.Background(), &p, 7, ci, plans, bindings, nil)
		if code == "" {
			if err != nil || meta.ExpectedUID == nil || *meta.ExpectedUID != bound {
				t.Fatalf("授权异常 %+v %v", meta, err)
			}
			return meta.Fingerprint
		}
		if err == nil || !strings.Contains(err.Error(), code) {
			t.Fatalf("期望 %s 得到 %v", code, err)
		}
		return ""
	}
	check(false, ErrCodeEventInjectionSharedForbidden)
	for _, mode := range []string{"OFF", "MANUAL", "MANUAL_CI"} {
		pol.Mode = mode
		if err := db.Save(&pol).Error; err != nil {
			t.Fatal(err)
		}
		for _, ci := range []bool{false, true} {
			p.CSGEndpoint = "B"
			check(ci, ErrCodeEventInjectionSharedForbidden)
			p.CSGEndpoint = "A"
			if mode == "OFF" || mode == "MANUAL" && ci {
				check(ci, ErrCodeEventInjectionSharedForbidden)
			} else {
				check(ci, "")
			}
		}
	}
	first := check(true, "")
	bindings[0].PublisherProcessID = models.Uint64Ptr(4)
	check(false, ErrCodeEventInjectionPlanInvalid)
	bindings[0].PublisherProcessID = models.Uint64Ptr(3)
	plans[0].PayloadSnapshot = []byte{42}
	if first == check(true, "") {
		t.Fatal("重录未改变指纹")
	}
	uid++
	check(true, ErrCodeEventInjectionUIDMismatch)
	uid--
	ready = false
	check(false, ErrCodeEventInjectionAgentNotReady)
	ready = true
	p.ResolvedPID = 99
	check(false, ErrCodeEventInjectionAgentNotReady)
	p.ResolvedPID = 88
	bindings[0].SubscriberProcessID = nil
	check(false, ErrCodeEventInjectionPlanInvalid)
	bindings[0].SubscriberProcessID = models.Uint64Ptr(2)
	bindings[0].InjectEnabled = false
	check(false, ErrCodeEventInjectionPlanInvalid)
	bindings[0].InjectEnabled = true
	if db.First(&pol, pol.ID).Error != nil || *pol.BoundTenantUID != bound {
		t.Fatal("错误改写 UID")
	}
	owner := uint(7)
	ag.Scope, ag.OwnerID = models.ScopePrivate, &owner
	check(false, "")
	check(true, "403")
	owner = 8
	check(false, "403")
	owner = 7
	p.ResolvedUID = nil
	check(false, ErrCodeEventInjectionUIDMismatch)
}

func TestConsumptionIndependentOfRPC(t *testing.T) {
	plans := []agentproto.EventInjectionPlan{{IdempotencyKey: "1", Topic: "A", TargetRecordID: 1}, {IdempotencyKey: "2", Topic: "B", TargetRecordID: 1}}
	entries := []agentproto.EventTraceEntry{{PlanIdempotencyKey: "1", RecordID: 1, Topic: "A", Status: agentproto.EventTraceStatusConsumed}, {PlanIdempotencyKey: "2", RecordID: 1, Topic: "B", Status: agentproto.EventTraceStatusInjectedNotConsumed}}
	for _, trace := range [][]agentproto.EventTraceEntry{nil, entries[:1], entries, {entries[0], entries[0]}} {
		if consumptionFailure(plans, trace) == "" {
			t.Fatal("漏检缺失或未消费通知")
		}
	}
	entries[1].Status = agentproto.EventTraceStatusConsumed
	if consumptionFailure(plans, entries) != "" {
		t.Fatal("完整消费被误拒绝")
	}
	var req CreateReplayTaskReq
	if err := json.Unmarshal([]byte(`{"trigger_source":" ci_gate ","authorize_shared_event_injection":true}`), &req); err != nil {
		t.Fatal(err)
	}
	if _, err := (&ReplayScheduler{}).CreateAndExecuteTask(context.Background(), req, 1, true); err == nil || !strings.Contains(err.Error(), ErrCodeTriggerSourceForbidden) {
		t.Fatalf("未拒绝伪造来源 %v", err)
	}
}

func TestConsumptionIssuesReportAllPlanGaps(t *testing.T) {
	plans := []agentproto.EventInjectionPlan{}
	var traces []agentproto.EventTraceEntry
	for _, key := range []string{"重复", "缺失", "目标", "主题", "前置", "事件", "未消费", "成功"} {
		plans = append(plans, agentproto.EventInjectionPlan{IdempotencyKey: key, TargetRecordID: 2, Topic: "A", PreconditionItemID: 1, EventRecordID: models.Uint64Ptr(3)})
		tr := agentproto.EventTraceEntry{PlanIdempotencyKey: key, RecordID: 2, Topic: "A", PreconditionItemID: 1, EventRecordID: 3, Status: agentproto.EventTraceStatusConsumed, Attempts: 2}
		switch key {
		case "缺失":
			continue
		case "重复":
			traces = append(traces, tr, tr)
		case "目标":
			tr.RecordID++
		case "主题":
			tr.Topic = "B"
		case "前置":
			tr.PreconditionItemID++
		case "事件":
			tr.EventRecordID++
		case "未消费":
			tr.Status = agentproto.EventTraceStatusInjectedNotConsumed
		}
		traces = append(traces, tr)
	}
	want := []string{"duplicate", "missing", "mismatch", "mismatch", "mismatch", "mismatch", agentproto.EventTraceStatusInjectedNotConsumed}
	got := ConsumptionIssues(plans, traces)
	if len(got) != len(want) {
		t.Fatalf("未完整报告消费缺口 %+v", got)
	}
	logs := buildEventInjectionAuditLogs(nil, 1, 7, "MANUAL", plans, traces, "DISPATCHED", http.StatusOK)
	if len(logs) != len(plans) || !strings.Contains(logs[len(logs)-1].Summary, "result=consumed,") {
		t.Fatal("正常消费的审计不符")
	}
	for i, issue := range got {
		if !strings.Contains(logs[i].Summary, "result="+want[i]+",") || !strings.Contains(logs[i].Summary, "event=3,") {
			t.Errorf("计划 %s 的审计与消费缺口不符 %s", plans[i].IdempotencyKey, logs[i].Summary)
		}
		if issue.Status != want[i] || issue.PlanIdempotencyKey != plans[i].IdempotencyKey || issue.RecordID != 2 || issue.Topic != "A" || issue.EventRecordID != 3 || (issue.Status != "missing" && issue.Attempts != 2) {
			t.Errorf("计划 %s 缺口不符 %+v", plans[i].IdempotencyKey, issue)
		}
	}
}

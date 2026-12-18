package handlers_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	commonAudit "code-common/backend/audit"
	commonModels "code-common/backend/models"
	"code-contract/config"
	"code-contract/handlers"
	"code-contract/internal/server/hub"
	"code-contract/internal/server/recorder"
	"code-contract/internal/testutil"
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"code-contract/pkg/crosrpc"

	"github.com/gin-gonic/gin"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func setupADR44Server(t *testing.T, db *gorm.DB) *gin.Engine {
	t.Helper()
	r, _ := setupGoldenSuiteTestServer(t, db)
	handlers.ResetGlobalHubManager(hub.NewManager(db, &config.AppConfig))
	t.Cleanup(func() { handlers.ResetGlobalHubManager(nil) })
	return r
}

func adr44Req(r *gin.Engine, method, path, jwtTok string, pid uint, body any) *httptest.ResponseRecorder {
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	if jwtTok != "" {
		req.Header.Set("Authorization", "Bearer "+jwtTok)
	}
	if pid > 0 {
		req.Header.Set("X-Product-Id", fmt.Sprint(pid))
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func adr44CIReq(r *gin.Engine, method, path, ciToken string, body any) *httptest.ResponseRecorder {
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Contract-CI-Token", ciToken)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func buildADR44ActionPayload16(actionID int32) []byte {
	b := make([]byte, 16)
	binary.LittleEndian.PutUint32(b[8:12], uint32(actionID))
	return b
}

// buildADR44Tag1Varint 编码 tag=1 varint（适用于 SCQueueActionRep.action_ids 与 SCGetActionResultReq.action_id）
func buildADR44Tag1Varint(actionID uint8) []byte {
	return []byte{0x08, actionID}
}

func compileADR44TestProto(t *testing.T, db *gorm.DB, pid uint, suffix string) {
	t.Helper()
	const src = `syntax = "proto3";
package adr44.v1;
message Empty {}
message SCQueueActionRep { repeated int32 action_ids = 1 [json_name = "actionIds"]; }
message SCGetActionResultReq { int32 action_id = 1 [json_name = "actionId"]; }
service WALService {
  rpc WALRequestPeriodicScanA (Empty) returns (Empty);
  rpc WALGetResultPeriodicScanA (Empty) returns (Empty);
}
service SyncControlService {
  rpc SCQueueActionA (Empty) returns (SCQueueActionRep);
  rpc SCGetActionResultA (SCGetActionResultReq) returns (Empty);
}
service OrderSvc {
  rpc Ping (Empty) returns (Empty);
}
service Svc {
  rpc Op (Empty) returns (Empty);
}`
	if _, _, _, err := compileTestProtoSchemaForProduct(
		t, db, pid, "adr44_proto_"+suffix, models.ProtoCategoryBusiness, "v1",
		map[string]string{"adr44.proto": src}, true, false, "",
	); err != nil {
		t.Fatalf("compileADR44TestProto failed: %v", err)
	}
}

type adr44ChainFixture struct {
	ProductID uint
	VersionID uint
	ArchProc  models.ArchProcess
	PubProc   models.ArchProcess
	Module    models.PlatformArchElement
	Admin     *commonModels.User
	AdminTok  string
	Dev       *commonModels.User
	DevTok    string
	Session   models.RecordingSession
	RPre      models.RpcRecord
	RTarget   models.RpcRecord
	Event     models.ContractEventRecord
	Binding   models.ContractEventBinding
}

func seedADR44StatefulChainFixtures(t *testing.T, db *gorm.DB, suffix string) adr44ChainFixture {
	t.Helper()
	tree, _ := testutil.SeedDefaultPool(t, db, "ADR44_"+suffix)
	pid := tree.Product.ID
	ver := testutil.PublishDefaultVersion(t, db, pid, "")
	compileADR44TestProto(t, db, pid, suffix)

	adminUser, adminTok := createTestUser(t, db, "adr44_admin_"+suffix, config.AdminRole)
	devUser, devTok := createTestUser(t, db, "adr44_dev_"+suffix, "developer")

	archProc := models.ArchProcess{
		ProductID:         pid,
		Code:              "wal-proc-" + suffix,
		Name:              "WAL 标准进程 " + suffix,
		DefaultListenPort: 18080,
	}
	if err := db.Create(&archProc).Error; err != nil {
		t.Fatal(err)
	}
	pubProc := models.ArchProcess{
		ProductID:         pid,
		Code:              "sc-proc-" + suffix,
		Name:              "SC 发布进程 " + suffix,
		DefaultListenPort: 18081,
	}
	if err := db.Create(&pubProc).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&models.ModuleProcessBinding{
		ProductID:       pid,
		ModuleElementID: tree.Module.ID,
		ArchProcessID:   archProc.ID,
		BindingSource:   models.BindingSourceManual,
	}).Error; err != nil {
		t.Fatal(err)
	}

	scSvc := models.ModuleService{
		ProductID:       pid,
		ModuleElementID: models.UintPtr(tree.Module.ID),
		ServiceName:     "SyncControlService-SC",
	}
	_ = db.Create(&scSvc).Error
	_ = db.Create(&models.ModuleDependency{
		ProductID:         pid,
		ConsumerElementID: tree.Module.ID,
		ServiceID:         &scSvc.ID,
		ProviderElementID: models.UintPtr(tree.Module.ID),
	}).Error

	session := models.RecordingSession{
		ProductID: pid,
		SessionNo: "REC-ADR44-" + suffix,
		Name:      "adr44-session-" + suffix,
		Scope:     models.ScopeShared,
		Status:    models.SessionStatusCompleted,
		OwnerID:   devUser.ID,
	}
	if err := db.Create(&session).Error; err != nil {
		t.Fatal(err)
	}

	preReq := buildTestCrosReqFrame(100, crosrpc.ReqTypeSync, "WALService", "WALRequestPeriodicScanA", nil)
	preRsp := buildTestCrosRspFrame(100, crosrpc.MsgTypeRsp, 1, 0, "WALService", "WALRequestPeriodicScanA", nil)
	subReq := buildTestCrosReqFrame(101, crosrpc.ReqTypeSync, "SyncControlService-SC", "SCQueueActionA", nil)
	subRsp := buildTestCrosRspFrame(101, crosrpc.MsgTypeRsp, 1, 0, "SyncControlService-SC", "SCQueueActionA", buildADR44Tag1Varint(42))
	getReq := buildTestCrosReqFrame(102, crosrpc.ReqTypeSync, "WALService", "WALGetResultPeriodicScanA", nil)
	getRsp := buildTestCrosRspFrame(102, crosrpc.MsgTypeRsp, 1, 0, "WALService", "WALGetResultPeriodicScanA", nil)

	recAgent := models.Agent{ProductID: pid, Name: "rec-agent-" + suffix, Endpoint: "http://127.0.0.1:19991/" + suffix, Scope: models.ScopeShared, Status: models.AgentStatusOnline}
	if err := db.Create(&recAgent).Error; err != nil {
		t.Fatal(err)
	}
	recProc := models.Process{AgentID: recAgent.ID, ArchProcessID: archProc.ID, CmdPattern: "wal_rec", EffectiveListenPort: 18080}
	if err := db.Create(&recProc).Error; err != nil {
		t.Fatal(err)
	}

	rPre := models.RpcRecord{
		ProductID: pid, SessionID: session.ID, ProcessID: recProc.ID, Direction: models.RpcDirIngress,
		SeqNo: 1, ReqCapturedAtNs: 1000, TraceID: "501", ServiceName: "WALService", Operation: "WALRequestPeriodicScanA",
		IsReplayable: true, RawReqPacket: preReq, RawRspPacket: preRsp,
	}
	if err := db.Create(&rPre).Error; err != nil {
		t.Fatal(err)
	}
	rPreEg := models.RpcRecord{
		ProductID: pid, SessionID: session.ID, ProcessID: recProc.ID, Direction: models.RpcDirEgress,
		SeqNo: 1, ReqCapturedAtNs: 1100, TraceID: "501", ServiceName: "SyncControlService-SC", Operation: "SCQueueActionA",
		IsReplayable: true, RawReqPacket: subReq, RawRspPacket: subRsp,
	}
	if err := db.Create(&rPreEg).Error; err != nil {
		t.Fatal(err)
	}
	rTarget := models.RpcRecord{
		ProductID: pid, SessionID: session.ID, ProcessID: recProc.ID, Direction: models.RpcDirIngress,
		SeqNo: 2, ReqCapturedAtNs: 2000, TraceID: "502", ServiceName: "WALService", Operation: "WALGetResultPeriodicScanA",
		IsReplayable: true, RawReqPacket: getReq, RawRspPacket: getRsp,
	}
	if err := db.Create(&rTarget).Error; err != nil {
		t.Fatal(err)
	}
	rTargetEg := models.RpcRecord{
		ProductID: pid, SessionID: session.ID, ProcessID: recProc.ID, Direction: models.RpcDirEgress,
		SeqNo: 2, ReqCapturedAtNs: 2100, TraceID: "502", ServiceName: "SyncControlService-SC", Operation: "SCGetActionResultA",
		IsReplayable: true,
		RawReqPacket: buildTestCrosReqFrame(103, crosrpc.ReqTypeSync, "SyncControlService-SC", "SCGetActionResultA", buildADR44Tag1Varint(42)),
		RawRspPacket: buildTestCrosRspFrame(103, crosrpc.MsgTypeRsp, 1, 0, "SyncControlService-SC", "SCGetActionResultA", nil),
	}
	if err := db.Create(&rTargetEg).Error; err != nil {
		t.Fatal(err)
	}

	binding := models.ContractEventBinding{
		ProductID:           pid,
		VersionID:           ver.ID,
		Topic:               models.DefaultTopicMSCParaEvent,
		CorrelationField:    "actionId",
		CorrelationOffset:   8,
		PayloadSchema:       "SCActionResultAvailableMsg",
		PublisherProcessID:  &pubProc.ID,
		SubscriberProcessID: &archProc.ID,
		EntryServiceName:    "WALService",
		EntryOperation:      "WALGetResultPeriodicScanA",
		Stateful:            true,
		Enabled:             true,
	}
	if err := db.Create(&binding).Error; err != nil {
		t.Fatal(err)
	}
	evt := models.ContractEventRecord{
		ProductID:              pid,
		OccurredAt:             time.Now(),
		SessionID:              session.ID,
		Topic:                  models.DefaultTopicMSCParaEvent,
		Side:                   models.EventSidePub,
		BindingID:              &binding.ID,
		PublisherArchProcessID: pubProc.ID,
		PayloadBytes:           buildADR44ActionPayload16(42),
		Correlation:            datatypes.JSON(`{"actionId":42}`),
		TraceID:                "501",
		PID:                    3001,
	}
	if err := db.Create(&evt).Error; err != nil {
		t.Fatal(err)
	}

	return adr44ChainFixture{
		ProductID: pid,
		VersionID: ver.ID,
		ArchProc:  archProc,
		PubProc:   pubProc,
		Module:    tree.Module,
		Admin:     adminUser,
		AdminTok:  adminTok,
		Dev:       devUser,
		DevTok:    devTok,
		Session:   session,
		RPre:      rPre,
		RTarget:   rTarget,
		Event:     evt,
		Binding:   binding,
	}
}

func makeADR44EventPlanBody(preID, tgtID, evtID uint64, payload []byte) []map[string]any {
	return []map[string]any{{
		"target_record_id":     tgtID,
		"precondition_item_id": preID,
		"event_record_id":      evtID,
		"topic":                models.DefaultTopicMSCParaEvent,
		"correlation_field":    "actionId",
		"correlation_offset":   8,
		"payload_snapshot":     payload,
	}}
}

// Scenario 1: 日常操作免额外审批、PRIVATE 隔离与纯 RPC 兼容
func TestADR44_S01_DailyOpsAndPrivateIsolation(t *testing.T) {
	db := testutil.SetupContractDB(t)
	r := setupADR44Server(t, db)
	tree, _ := testutil.SeedDefaultPool(t, db, "ADR44_S01")
	pid := tree.Product.ID
	_ = testutil.PublishDefaultVersion(t, db, pid, "")
	compileADR44TestProto(t, db, pid, "S01")

	devA, devATok := createTestUser(t, db, "s01_deva", "developer")
	_, devBTok := createTestUser(t, db, "s01_devb", "developer")

	archProc := models.ArchProcess{ProductID: pid, Code: "s01-rpc", Name: "S01 RPC", DefaultListenPort: 19001}
	if err := db.Create(&archProc).Error; err != nil {
		t.Fatal(err)
	}

	newRPCMock := func() *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.URL.Path == "/agent/v1/replays/execute" {
				_ = json.NewEncoder(w).Encode(map[string]any{"status": "RUNNING"})
				return
			}
			_ = json.NewEncoder(w).Encode(agentproto.ReplayTaskResultResp{Status: models.ReplayResultPass, TotalRequests: 1, PassedRequests: 1})
		}))
	}
	privMock := newRPCMock()
	defer privMock.Close()
	sharedMock := newRPCMock()
	defer sharedMock.Close()

	privAgent := models.Agent{ProductID: pid, Name: "priv-a", Endpoint: privMock.URL, Scope: models.ScopePrivate, OwnerID: &devA.ID, Status: models.AgentStatusOnline}
	sharedAgent := models.Agent{ProductID: pid, Name: "shared-no-policy", Endpoint: sharedMock.URL, Scope: models.ScopeShared, Status: models.AgentStatusOnline}
	if err := db.Create(&privAgent).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&sharedAgent).Error; err != nil {
		t.Fatal(err)
	}
	privProc := models.Process{AgentID: privAgent.ID, ArchProcessID: archProc.ID, CmdPattern: "priv_rpc", CSGEndpoint: "127.0.0.1:19001", ProbeStatus: models.ProbeStatusArmed}
	sharedProc := models.Process{AgentID: sharedAgent.ID, ArchProcessID: archProc.ID, CmdPattern: "shared_rpc", CSGEndpoint: "127.0.0.1:19002", ProbeStatus: models.ProbeStatusArmed}
	if err := db.Create(&privProc).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&sharedProc).Error; err != nil {
		t.Fatal(err)
	}

	privSess := models.RecordingSession{ProductID: pid, SessionNo: "S01-PRIV", Name: "priv-sess", Scope: models.ScopePrivate, Status: models.SessionStatusCompleted, OwnerID: devA.ID}
	db.Create(&privSess)
	rec := models.RpcRecord{
		ProductID: pid, SessionID: privSess.ID, ProcessID: privProc.ID, Direction: models.RpcDirIngress, SeqNo: 1,
		ServiceName: "OrderSvc", Operation: "Ping", IsReplayable: true,
		RawReqPacket: buildTestCrosReqFrame(1, crosrpc.ReqTypeSync, "OrderSvc", "Ping", nil),
		RawRspPacket: buildTestCrosRspFrame(1, crosrpc.MsgTypeRsp, 1, 0, "OrderSvc", "Ping", nil),
	}
	db.Create(&rec)

	wOwner := adr44Req(r, http.MethodPost, "/api/replay-tasks", devATok, pid, map[string]any{
		"name": "priv-manual", "session_id": privSess.ID, "source_process_id": privProc.ID, "target_process_id": privProc.ID, "selected_record_ids": []uint64{rec.ID},
	})
	if wOwner.Code != http.StatusCreated {
		t.Fatalf("expected 201 for owner PRIVATE replay, got %d %s", wOwner.Code, wOwner.Body.String())
	}
	var t1 struct {
		ID uint64 `json:"id"`
	}
	_ = json.Unmarshal(wOwner.Body.Bytes(), &t1)
	_ = hub.ReleaseAgentLeases(context.Background(), db, []uint64{privAgent.ID}, models.AgentLeaseReplay, t1.ID)

	if wIDOR := adr44Req(r, http.MethodPost, "/api/replay-tasks", devBTok, pid, map[string]any{
		"name": "priv-idor", "session_id": privSess.ID, "source_process_id": privProc.ID, "target_process_id": privProc.ID, "selected_record_ids": []uint64{rec.ID},
	}); wIDOR.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-user PRIVATE access, got %d %s", wIDOR.Code, wIDOR.Body.String())
	}

	sharedSess := models.RecordingSession{ProductID: pid, SessionNo: "S01-SH", Name: "sh-sess", Scope: models.ScopeShared, Status: models.SessionStatusCompleted, OwnerID: devA.ID}
	db.Create(&sharedSess)
	shRec := rec
	shRec.ID = 0
	shRec.SessionID = sharedSess.ID
	shRec.ProcessID = sharedProc.ID
	db.Create(&shRec)
	if wPure := adr44Req(r, http.MethodPost, "/api/replay-tasks", devBTok, pid, map[string]any{
		"name": "shared-pure-rpc", "session_id": sharedSess.ID, "source_process_id": sharedProc.ID, "target_process_id": sharedProc.ID, "selected_record_ids": []uint64{shRec.ID},
	}); wPure.Code != http.StatusCreated {
		t.Fatalf("expected 201 for pure RPC on SHARED without event policy, got %d %s", wPure.Code, wPure.Body.String())
	}
}

// Scenario 2: 隔离重置移除旧授权、默认关闭，配置一次后重录两次不同指纹均无需续签
func TestADR44_S02_IsolatedDBResetAndFreshPolicy(t *testing.T) {
	db := testutil.SetupContractDB(t)
	if err := db.Exec(`CREATE TABLE IF NOT EXISTS contract_event_injection_grants (id BIGSERIAL PRIMARY KEY)`).Error; err != nil {
		t.Fatal(err)
	}
	if err := models.SetupAfterReset(db); err != nil {
		t.Fatalf("SetupAfterReset failed: %v", err)
	}
	if db.Migrator().HasTable("contract_event_injection_grants") {
		t.Fatal("expected legacy contract_event_injection_grants table to be dropped after reset")
	}
	if !db.Migrator().HasTable(&models.AgentEventPolicy{}) {
		t.Fatal("expected contract_agent_event_policies table to exist after reset")
	}

	r := setupADR44Server(t, db)
	fx := seedADR44StatefulChainFixtures(t, db, "S02")

	var uid uint32 = 1001
	mockSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/agent/v1/event-channel/status":
			_ = json.NewEncoder(w).Encode(map[string]any{"supported": true, "probe_ready": true, "inject_ready": true, "resolved_pid": 4001, "resolved_uid": uid})
		case "/agent/v1/replays/execute":
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "RUNNING"})
		default:
			_ = json.NewEncoder(w).Encode(agentproto.ReplayTaskResultResp{Status: models.ReplayResultPass})
		}
	}))
	defer mockSrv.Close()

	agent := models.Agent{ProductID: fx.ProductID, Name: "s02-env", Endpoint: mockSrv.URL, Scope: models.ScopeShared, Status: models.AgentStatusOnline}
	if err := db.Create(&agent).Error; err != nil {
		t.Fatal(err)
	}
	proc := models.Process{AgentID: agent.ID, ArchProcessID: fx.ArchProc.ID, CmdPattern: "wal_s02", CSGEndpoint: "10.0.0.2:18080", ResolvedPID: 4001, ResolvedUID: &uid, ProbeStatus: models.ProbeStatusArmed}
	if err := db.Create(&proc).Error; err != nil {
		t.Fatal(err)
	}

	// 默认 OFF，即使带旧参数 authorize_shared_event_injection 也必须 403
	if wOff := adr44Req(r, http.MethodPost, "/api/replay-tasks", fx.DevTok, fx.ProductID, map[string]any{
		"name": "no-policy-legacy-flag", "session_id": fx.Session.ID, "source_process_id": fx.RPre.ProcessID, "target_process_id": proc.ID,
		"selected_record_ids": []uint64{fx.RPre.ID, fx.RTarget.ID}, "authorize_shared_event_injection": true,
		"event_injection_plans": makeADR44EventPlanBody(fx.RPre.ID, fx.RTarget.ID, fx.Event.ID, fx.Event.PayloadBytes),
	}); wOff.Code != http.StatusForbidden {
		t.Fatalf("expected 403 before policy enabled, got %d %s", wOff.Code, wOff.Body.String())
	}

	// 旧授权接口已移除 -> 404
	if wGone := adr44Req(r, http.MethodGet, fmt.Sprintf("/api/agents/%d/event-injection-grants", agent.ID), fx.AdminTok, fx.ProductID, nil); wGone.Code != http.StatusNotFound {
		t.Fatalf("expected removed legacy grant route to return 404, got %d", wGone.Code)
	}

	// 管理员配置一次 MANUAL
	if wPol := adr44Req(r, http.MethodPut, fmt.Sprintf("/api/agents/%d/event-policies", agent.ID), fx.AdminTok, fx.ProductID, map[string]any{
		"csg_endpoint": proc.CSGEndpoint, "mode": models.EventPolicyManual,
	}); wPol.Code != http.StatusOK {
		t.Fatalf("upsert MANUAL policy failed: %d %s", wPol.Code, wPol.Body.String())
	}

	// 第一轮录制（actionId=42）-> 201
	wRun1 := adr44Req(r, http.MethodPost, "/api/replay-tasks", fx.DevTok, fx.ProductID, map[string]any{
		"name": "run1", "session_id": fx.Session.ID, "source_process_id": fx.RPre.ProcessID, "target_process_id": proc.ID,
		"selected_record_ids":   []uint64{fx.RPre.ID, fx.RTarget.ID},
		"event_injection_plans": makeADR44EventPlanBody(fx.RPre.ID, fx.RTarget.ID, fx.Event.ID, fx.Event.PayloadBytes),
	})
	if wRun1.Code != http.StatusCreated {
		t.Fatalf("run1 expected 201, got %d %s", wRun1.Code, wRun1.Body.String())
	}
	var run1 struct {
		ID uint64 `json:"id"`
	}
	_ = json.Unmarshal(wRun1.Body.Bytes(), &run1)
	_ = hub.ReleaseAgentLeases(context.Background(), db, []uint64{agent.ID}, models.AgentLeaseReplay, run1.ID)

	// 重录第二轮（actionId=99 -> 不同指纹），无需管理员续签 -> 201
	sess2 := models.RecordingSession{ProductID: fx.ProductID, SessionNo: "REC-S02-2", Name: "rerec-2", Scope: models.ScopeShared, Status: models.SessionStatusCompleted, OwnerID: fx.Session.OwnerID}
	db.Create(&sess2)
	rPre2 := models.RpcRecord{ProductID: fx.ProductID, SessionID: sess2.ID, ProcessID: fx.RPre.ProcessID, Direction: models.RpcDirIngress, SeqNo: 1, ReqCapturedAtNs: 1000, TraceID: "601", ServiceName: "WALService", Operation: "WALRequestPeriodicScanA", IsReplayable: true, RawReqPacket: fx.RPre.RawReqPacket, RawRspPacket: fx.RPre.RawRspPacket}
	rPreEg2 := models.RpcRecord{ProductID: fx.ProductID, SessionID: sess2.ID, ProcessID: fx.RPre.ProcessID, Direction: models.RpcDirEgress, SeqNo: 1, ReqCapturedAtNs: 1100, TraceID: "601", ServiceName: "SyncControlService-SC", Operation: "SCQueueActionA", IsReplayable: true, RawReqPacket: buildTestCrosReqFrame(201, crosrpc.ReqTypeSync, "SyncControlService-SC", "SCQueueActionA", nil), RawRspPacket: buildTestCrosRspFrame(201, crosrpc.MsgTypeRsp, 1, 0, "SyncControlService-SC", "SCQueueActionA", buildADR44Tag1Varint(99))}
	rTgt2 := models.RpcRecord{ProductID: fx.ProductID, SessionID: sess2.ID, ProcessID: fx.RPre.ProcessID, Direction: models.RpcDirIngress, SeqNo: 2, ReqCapturedAtNs: 2000, TraceID: "602", ServiceName: "WALService", Operation: "WALGetResultPeriodicScanA", IsReplayable: true, RawReqPacket: fx.RTarget.RawReqPacket, RawRspPacket: fx.RTarget.RawRspPacket}
	rTgt2Eg := models.RpcRecord{ProductID: fx.ProductID, SessionID: sess2.ID, ProcessID: fx.RPre.ProcessID, Direction: models.RpcDirEgress, SeqNo: 2, ReqCapturedAtNs: 2100, TraceID: "602", ServiceName: "SyncControlService-SC", Operation: "SCGetActionResultA", IsReplayable: true, RawReqPacket: buildTestCrosReqFrame(203, crosrpc.ReqTypeSync, "SyncControlService-SC", "SCGetActionResultA", buildADR44Tag1Varint(99)), RawRspPacket: buildTestCrosRspFrame(203, crosrpc.MsgTypeRsp, 1, 0, "SyncControlService-SC", "SCGetActionResultA", nil)}
	db.Create(&rPre2)
	db.Create(&rPreEg2)
	db.Create(&rTgt2)
	db.Create(&rTgt2Eg)
	evt2 := models.ContractEventRecord{ProductID: fx.ProductID, OccurredAt: time.Now(), SessionID: sess2.ID, Topic: models.DefaultTopicMSCParaEvent, Side: models.EventSidePub, BindingID: &fx.Binding.ID, PublisherArchProcessID: fx.PubProc.ID, PayloadBytes: buildADR44ActionPayload16(99), Correlation: datatypes.JSON(`{"actionId":99}`), TraceID: "601", PID: 3001}
	db.Create(&evt2)

	if wRun2 := adr44Req(r, http.MethodPost, "/api/replay-tasks", fx.DevTok, fx.ProductID, map[string]any{
		"name": "run2-new-fp", "session_id": sess2.ID, "source_process_id": rPre2.ProcessID, "target_process_id": proc.ID,
		"selected_record_ids":   []uint64{rPre2.ID, rTgt2.ID},
		"event_injection_plans": makeADR44EventPlanBody(rPre2.ID, rTgt2.ID, evt2.ID, evt2.PayloadBytes),
	}); wRun2.Code != http.StatusCreated {
		t.Fatalf("expected re-recorded run2 with new fingerprint to succeed (201), got %d %s", wRun2.Code, wRun2.Body.String())
	}
}

// Scenario 3: 同机多环境三档矩阵（A=MANUAL, B=OFF, C=MANUAL_CI）与纯 RPC 兼容
func TestADR44_S03_ColocatedMultiEnvPolicyMatrix(t *testing.T) {
	db := testutil.SetupContractDB(t)
	r := setupADR44Server(t, db)
	fx := seedADR44StatefulChainFixtures(t, db, "S03")

	uidA, uidB, uidC := uint32(2001), uint32(2002), uint32(2003)
	var lastExec agentproto.ExecuteReplayReq
	var mu sync.Mutex
	mockSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/agent/v1/event-channel/status":
			uidByPID := map[string]struct {
				pid uint32
				uid uint32
			}{
				"5001": {5001, uidA},
				"5002": {5002, uidB},
				"5003": {5003, uidC},
			}
			v, ok := uidByPID[req.URL.Query().Get("pid")]
			if !ok {
				http.Error(w, "pid missing", http.StatusUnprocessableEntity)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"supported": true, "probe_ready": true, "inject_ready": true, "resolved_pid": v.pid, "resolved_uid": v.uid})
		case "/agent/v1/replays/execute":
			mu.Lock()
			_ = json.NewDecoder(req.Body).Decode(&lastExec)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "RUNNING"})
		default:
			mu.Lock()
			execCopy := lastExec
			mu.Unlock()
			var items []models.GoldenSuiteItem
			var lastTask models.ReplayTask
			db.Order("id DESC").First(&lastTask)
			if lastTask.GoldenSuiteID != nil {
				db.Where("suite_id = ? AND item_status = ?", *lastTask.GoldenSuiteID, models.GoldenItemStatusActive).Order("order_no ASC").Find(&items)
			}
			var details []map[string]any
			for _, it := range items {
				d := map[string]any{"record_id": it.ID, "status": models.ReplayResultPass, "actual_rsp_hex": fmt.Sprintf("%x", it.RawRspPacket)}
				for _, p := range execCopy.EventInjectionPlans {
					if p.TargetRecordID == it.ID {
						d["event_trace"] = []agentproto.EventTraceEntry{{
							PlanIdempotencyKey: p.IdempotencyKey,
							PreconditionItemID: p.PreconditionItemID,
							RecordID:           it.ID,
							EventRecordID:      fx.Event.ID,
							Topic:              p.Topic,
							Status:             agentproto.EventTraceStatusConsumed,
							Attempts:           1,
						}}
					}
				}
				details = append(details, d)
			}
			b, _ := json.Marshal(details)
			_ = json.NewEncoder(w).Encode(agentproto.ReplayTaskResultResp{Status: models.ReplayResultPass, TotalRequests: len(items), PassedRequests: len(items), Details: string(b)})
		}
	}))
	defer mockSrv.Close()

	agent := models.Agent{ProductID: fx.ProductID, Name: "s03-colocated", Endpoint: mockSrv.URL, Scope: models.ScopeShared, Status: models.AgentStatusOnline}
	db.Create(&agent)
	procA := models.Process{AgentID: agent.ID, ArchProcessID: fx.ArchProc.ID, CmdPattern: "wal_a", CSGEndpoint: "10.0.1.1:18080", ResolvedPID: 5001, ResolvedUID: &uidA, ProbeStatus: models.ProbeStatusArmed}
	procB := models.Process{AgentID: agent.ID, ArchProcessID: fx.ArchProc.ID, CmdPattern: "wal_b", CSGEndpoint: "10.0.1.2:18080", ResolvedPID: 5002, ResolvedUID: &uidB, ProbeStatus: models.ProbeStatusArmed}
	procC := models.Process{AgentID: agent.ID, ArchProcessID: fx.ArchProc.ID, CmdPattern: "wal_c", CSGEndpoint: "10.0.1.3:18080", ResolvedPID: 5003, ResolvedUID: &uidC, ProbeStatus: models.ProbeStatusArmed}
	db.Create(&procA)
	db.Create(&procB)
	db.Create(&procC)

	if w := adr44Req(r, http.MethodPut, fmt.Sprintf("/api/agents/%d/event-policies", agent.ID), fx.AdminTok, fx.ProductID, map[string]any{"csg_endpoint": procA.CSGEndpoint, "mode": models.EventPolicyManual}); w.Code != http.StatusOK {
		t.Fatalf("policy A failed: %d %s", w.Code, w.Body.String())
	}
	if w := adr44Req(r, http.MethodPut, fmt.Sprintf("/api/agents/%d/event-policies", agent.ID), fx.AdminTok, fx.ProductID, map[string]any{"csg_endpoint": procB.CSGEndpoint, "mode": models.EventPolicyOff}); w.Code != http.StatusOK {
		t.Fatalf("policy B failed: %d %s", w.Code, w.Body.String())
	}
	if w := adr44Req(r, http.MethodPut, fmt.Sprintf("/api/agents/%d/event-policies", agent.ID), fx.AdminTok, fx.ProductID, map[string]any{"csg_endpoint": procC.CSGEndpoint, "mode": models.EventPolicyManualCI}); w.Code != http.StatusOK {
		t.Fatalf("policy C failed: %d %s", w.Code, w.Body.String())
	}

	plans := makeADR44EventPlanBody(fx.RPre.ID, fx.RTarget.ID, fx.Event.ID, fx.Event.PayloadBytes)
	if wCur := adr44Req(r, http.MethodPost, "/api/golden-suites/curate", fx.AdminTok, fx.ProductID, map[string]any{
		"session_id": fx.Session.ID, "record_ids": []uint64{fx.RPre.ID, fx.RTarget.ID},
		"new_suite": map[string]any{"code": "GS_S03", "name": "S03 Suite", "arch_process_id": fx.ArchProc.ID}, "event_injection_plans": plans,
	}); wCur.Code != http.StatusCreated {
		t.Fatalf("curate suite failed: %d %s", wCur.Code, wCur.Body.String())
	}
	var suiteRow models.GoldenSuite
	db.Where("code = ?", "GS_S03").First(&suiteRow)

	// A 手工允许 -> 201
	wAMan := adr44Req(r, http.MethodPost, fmt.Sprintf("/api/golden-suites/%d/execute", suiteRow.ID), fx.DevTok, fx.ProductID, map[string]any{
		"env_agent_id": agent.ID, "csg_addr": procA.CSGEndpoint,
	})
	if wAMan.Code != http.StatusCreated {
		t.Fatalf("expected A manual 201, got %d %s", wAMan.Code, wAMan.Body.String())
	}
	var manTask struct {
		ID uint64 `json:"id"`
	}
	_ = json.Unmarshal(wAMan.Body.Bytes(), &manTask)
	_ = hub.ReleaseAgentLeases(context.Background(), db, []uint64{agent.ID}, models.AgentLeaseReplay, manTask.ID)

	// A CI 拒绝 -> 403
	if wACI := adr44Req(r, http.MethodPost, "/api/gates/evaluate", fx.AdminTok, fx.ProductID, map[string]any{
		"target_arch_process_id": fx.ArchProc.ID, "golden_suite_id": suiteRow.ID, "env_agent_id": agent.ID, "csg_addr": procA.CSGEndpoint,
	}); wACI.Code != http.StatusForbidden {
		t.Fatalf("expected A CI 403, got %d %s", wACI.Code, wACI.Body.String())
	}

	// B 手工和 CI 均拒绝 -> 403
	if wBMan := adr44Req(r, http.MethodPost, fmt.Sprintf("/api/golden-suites/%d/execute", suiteRow.ID), fx.DevTok, fx.ProductID, map[string]any{
		"env_agent_id": agent.ID, "csg_addr": procB.CSGEndpoint,
	}); wBMan.Code != http.StatusForbidden {
		t.Fatalf("expected B manual 403, got %d %s", wBMan.Code, wBMan.Body.String())
	}
	if wBCI := adr44Req(r, http.MethodPost, "/api/gates/evaluate", fx.AdminTok, fx.ProductID, map[string]any{
		"target_arch_process_id": fx.ArchProc.ID, "golden_suite_id": suiteRow.ID, "env_agent_id": agent.ID, "csg_addr": procB.CSGEndpoint,
	}); wBCI.Code != http.StatusForbidden {
		t.Fatalf("expected B CI 403, got %d %s", wBCI.Code, wBCI.Body.String())
	}

	// C CI 允许 -> 200
	if wCCI := adr44Req(r, http.MethodPost, "/api/gates/evaluate", fx.AdminTok, fx.ProductID, map[string]any{
		"target_arch_process_id": fx.ArchProc.ID, "golden_suite_id": suiteRow.ID, "env_agent_id": agent.ID, "csg_addr": procC.CSGEndpoint,
	}); wCCI.Code != http.StatusOK {
		t.Fatalf("expected C CI 200, got %d %s", wCCI.Code, wCCI.Body.String())
	}

	// A 和 B 上的纯 RPC 重放均不受事件策略限制 -> 201
	for _, p := range []models.Process{procA, procB} {
		wPure := adr44Req(r, http.MethodPost, "/api/replay-tasks", fx.DevTok, fx.ProductID, map[string]any{
			"name": "pure-" + p.CmdPattern, "session_id": fx.Session.ID, "source_process_id": fx.RPre.ProcessID, "target_process_id": p.ID,
			"selected_record_ids": []uint64{fx.RPre.ID},
		})
		if wPure.Code != http.StatusCreated {
			t.Fatalf("expected pure RPC on %s 201, got %d %s", p.CSGEndpoint, wPure.Code, wPure.Body.String())
		}
		var pt struct {
			ID uint64 `json:"id"`
		}
		_ = json.Unmarshal(wPure.Body.Bytes(), &pt)
		_ = hub.ReleaseAgentLeases(context.Background(), db, []uint64{agent.ID}, models.AgentLeaseReplay, pt.ID)
	}
}

// Scenario 4: 租户级自检隔离、空端点阻断、已退出 PID 拒绝、UID 漂移 403 与重启同/异 UID 自动解析
func TestADR44_S04_TenantSelfCheckUIDDriftAndPIDRefresh(t *testing.T) {
	db := testutil.SetupContractDB(t)
	r := setupADR44Server(t, db)
	fx := seedADR44StatefulChainFixtures(t, db, "S04")

	var (
		mu         sync.Mutex
		pidAlive   = map[string]bool{"6001": true, "6002": true, "6003": false, "6004": false}
		pidReady   = map[string]bool{"6001": true, "6002": false, "6003": true, "6004": true}
		pidUID     = map[string]uint32{"6001": 3001, "6002": 3002, "6003": 3001, "6004": 3999}
		discovered []agentproto.DiscoveredProcess
	)
	mockSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/agent/v1/event-channel/status":
			pidStr := req.URL.Query().Get("pid")
			mu.Lock()
			alive := pidAlive[pidStr]
			ready := pidReady[pidStr]
			u := pidUID[pidStr]
			mu.Unlock()
			if !alive {
				http.Error(w, "pid exited", http.StatusUnprocessableEntity)
				return
			}
			var pidNum uint32
			_, _ = fmt.Sscanf(pidStr, "%d", &pidNum)
			_ = json.NewEncoder(w).Encode(map[string]any{"supported": true, "probe_ready": true, "inject_ready": ready, "resolved_pid": pidNum, "resolved_uid": u})
		case "/agent/v1/processes/discover":
			mu.Lock()
			items := append([]agentproto.DiscoveredProcess(nil), discovered...)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"items": items})
		case "/agent/v1/replays/execute":
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "RUNNING"})
		default:
			_ = json.NewEncoder(w).Encode(agentproto.ReplayTaskResultResp{Status: models.ReplayResultPass})
		}
	}))
	defer mockSrv.Close()

	uidA, uidB := uint32(3001), uint32(3002)
	agent := models.Agent{ProductID: fx.ProductID, Name: "s04-agent", Endpoint: mockSrv.URL, Scope: models.ScopeShared, Status: models.AgentStatusOnline}
	db.Create(&agent)
	procA := models.Process{AgentID: agent.ID, ArchProcessID: fx.ArchProc.ID, CmdPattern: "wal_a", EffectiveListenPort: 18080, CSGEndpoint: "10.0.2.1:18080", ResolvedPID: 6001, ResolvedUID: &uidA, ProbeStatus: models.ProbeStatusArmed}
	procB := models.Process{AgentID: agent.ID, ArchProcessID: fx.ArchProc.ID, CmdPattern: "wal_b", EffectiveListenPort: 18081, CSGEndpoint: "10.0.2.2:18080", ResolvedPID: 6002, ResolvedUID: &uidB, ProbeStatus: models.ProbeStatusArmed}
	db.Create(&procA)
	db.Create(&procB)

	// 1. 空端点不能启用 -> 422
	if wEmpty := adr44Req(r, http.MethodPut, fmt.Sprintf("/api/agents/%d/event-policies", agent.ID), fx.AdminTok, fx.ProductID, map[string]any{"csg_endpoint": "   ", "mode": models.EventPolicyManual}); wEmpty.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 on empty endpoint, got %d %s", wEmpty.Code, wEmpty.Body.String())
	}

	// 2. A 就绪、B 未就绪交替查询，各自独立（通过真实回放预检接口触发租户级 ProbeTenant）
	wStA1 := adr44Req(r, http.MethodGet, fmt.Sprintf("/api/replay-tasks/preflight?session_id=%d&source_process_id=%d&target_process_id=%d", fx.Session.ID, fx.RPre.ProcessID, procA.ID), fx.AdminTok, fx.ProductID, nil)
	wStB := adr44Req(r, http.MethodGet, fmt.Sprintf("/api/replay-tasks/preflight?session_id=%d&source_process_id=%d&target_process_id=%d", fx.Session.ID, fx.RPre.ProcessID, procB.ID), fx.AdminTok, fx.ProductID, nil)
	wStA2 := adr44Req(r, http.MethodGet, fmt.Sprintf("/api/replay-tasks/preflight?session_id=%d&source_process_id=%d&target_process_id=%d", fx.Session.ID, fx.RPre.ProcessID, procA.ID), fx.AdminTok, fx.ProductID, nil)
	if wStA1.Code != http.StatusOK || !bytes.Contains(wStA1.Body.Bytes(), []byte(`"event_channel_ready":true`)) {
		t.Fatalf("expected tenant A ready, got %d %s", wStA1.Code, wStA1.Body.String())
	}
	if wStB.Code != http.StatusOK || !bytes.Contains(wStB.Body.Bytes(), []byte(`"event_channel_ready":false`)) {
		t.Fatalf("expected tenant B not ready, got %d %s", wStB.Code, wStB.Body.String())
	}
	if wStA2.Code != http.StatusOK || !bytes.Contains(wStA2.Body.Bytes(), []byte(`"event_channel_ready":true`)) {
		t.Fatalf("expected tenant A still ready after querying B, got %d %s", wStA2.Code, wStA2.Body.String())
	}

	// 3. 指定 PID 已退出时（即使 A 在线），不能保存策略或写入 A 的 UID -> 422
	mu.Lock()
	pidAlive["6002"] = false
	mu.Unlock()
	if wDead := adr44Req(r, http.MethodPut, fmt.Sprintf("/api/agents/%d/event-policies", agent.ID), fx.AdminTok, fx.ProductID, map[string]any{"csg_endpoint": procB.CSGEndpoint, "mode": models.EventPolicyManual}); wDead.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 saving policy on exited PID, got %d %s", wDead.Code, wDead.Body.String())
	}
	var cntB int64
	db.Model(&models.AgentEventPolicy{}).Where("agent_id = ? AND csg_endpoint = ?", agent.ID, procB.CSGEndpoint).Count(&cntB)
	if cntB != 0 {
		t.Fatalf("policy B must not be saved when PID exited, count=%d", cntB)
	}

	// 启用 A（绑定 UID 3001）
	if wPolA := adr44Req(r, http.MethodPut, fmt.Sprintf("/api/agents/%d/event-policies", agent.ID), fx.AdminTok, fx.ProductID, map[string]any{"csg_endpoint": procA.CSGEndpoint, "mode": models.EventPolicyManual}); wPolA.Code != http.StatusOK {
		t.Fatalf("enable policy A failed: %d %s", wPolA.Code, wPolA.Body.String())
	}

	// 4. UID 漂移 -> 403 EVENT_INJECTION_UID_MISMATCH 且原绑定 UID 不变
	mu.Lock()
	pidUID["6001"] = 3999
	mu.Unlock()
	plans := makeADR44EventPlanBody(fx.RPre.ID, fx.RTarget.ID, fx.Event.ID, fx.Event.PayloadBytes)
	if wDrift := adr44Req(r, http.MethodPost, "/api/replay-tasks", fx.DevTok, fx.ProductID, map[string]any{
		"name": "uid-drift", "session_id": fx.Session.ID, "source_process_id": fx.RPre.ProcessID, "target_process_id": procA.ID,
		"selected_record_ids": []uint64{fx.RPre.ID, fx.RTarget.ID}, "event_injection_plans": plans,
	}); wDrift.Code != http.StatusForbidden || !bytes.Contains(wDrift.Body.Bytes(), []byte("EVENT_INJECTION_UID_MISMATCH")) {
		t.Fatalf("expected 403 EVENT_INJECTION_UID_MISMATCH on UID drift, got %d %s", wDrift.Code, wDrift.Body.String())
	}
	var polRow models.AgentEventPolicy
	db.Where("agent_id = ? AND csg_endpoint = ?", agent.ID, procA.CSGEndpoint).First(&polRow)
	if polRow.BoundTenantUID == nil || *polRow.BoundTenantUID != 3001 {
		t.Fatalf("expected bound UID to stay 3001 after drift, got %v", polRow.BoundTenantUID)
	}

	// 5. 同 UID 重启（6001 退出 -> 新进程 6003 保持 UID 3001）-> 新任务自动解析并写回 resolved_p_id=6003，返回 201
	mu.Lock()
	pidAlive["6001"] = false
	pidAlive["6003"] = true
	discovered = []agentproto.DiscoveredProcess{{PID: 6003, ListenPort: 18080, Cmdline: "/opt/bin/wal_a --run", CSGEndpoint: procA.CSGEndpoint}}
	mu.Unlock()
	wRestartOK := adr44Req(r, http.MethodPost, "/api/replay-tasks", fx.DevTok, fx.ProductID, map[string]any{
		"name": "restart-same-uid", "session_id": fx.Session.ID, "source_process_id": fx.RPre.ProcessID, "target_process_id": procA.ID,
		"selected_record_ids": []uint64{fx.RPre.ID, fx.RTarget.ID}, "event_injection_plans": plans,
	})
	if wRestartOK.Code != http.StatusCreated {
		t.Fatalf("expected 201 after same-UID PID restart auto-refresh, got %d %s", wRestartOK.Code, wRestartOK.Body.String())
	}
	var refreshedProc models.Process
	db.First(&refreshedProc, procA.ID)
	if refreshedProc.ResolvedPID != 6003 {
		t.Fatalf("expected DB resolved_p_id refreshed to 6003, got %d", refreshedProc.ResolvedPID)
	}
	var okTask struct {
		ID uint64 `json:"id"`
	}
	_ = json.Unmarshal(wRestartOK.Body.Bytes(), &okTask)
	_ = hub.ReleaseAgentLeases(context.Background(), db, []uint64{agent.ID}, models.AgentLeaseReplay, okTask.ID)

	// 6. 异 UID 重启（6003 退出 -> 新进程 6004 为 UID 3999）-> 403 EVENT_INJECTION_UID_MISMATCH
	mu.Lock()
	pidAlive["6003"] = false
	pidAlive["6004"] = true
	discovered = []agentproto.DiscoveredProcess{{PID: 6004, ListenPort: 18080, Cmdline: "/opt/bin/wal_a --other", CSGEndpoint: procA.CSGEndpoint}}
	mu.Unlock()
	if wRestartBadUID := adr44Req(r, http.MethodPost, "/api/replay-tasks", fx.DevTok, fx.ProductID, map[string]any{
		"name": "restart-diff-uid", "session_id": fx.Session.ID, "source_process_id": fx.RPre.ProcessID, "target_process_id": procA.ID,
		"selected_record_ids": []uint64{fx.RPre.ID, fx.RTarget.ID}, "event_injection_plans": plans,
	}); wRestartBadUID.Code != http.StatusForbidden || !bytes.Contains(wRestartBadUID.Body.Bytes(), []byte("EVENT_INJECTION_UID_MISMATCH")) {
		t.Fatalf("expected 403 EVENT_INJECTION_UID_MISMATCH on different-UID restart, got %d %s", wRestartBadUID.Code, wRestartBadUID.Body.String())
	}
}

// Scenario 5: 手工冲突 409、CI 等待超时 503、排队期间撤销策略 403 并释放租约且零下发
func TestADR44_S05_QueuedPolicyRevocationAndLeaseRelease(t *testing.T) {
	db := testutil.SetupContractDB(t)
	r := setupADR44Server(t, db)
	fx := seedADR44StatefulChainFixtures(t, db, "S05")

	var uid uint32 = 1001
	var execCalls atomic.Int32
	mockSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/agent/v1/event-channel/status":
			_ = json.NewEncoder(w).Encode(map[string]any{"supported": true, "probe_ready": true, "inject_ready": true, "resolved_pid": 7001, "resolved_uid": uid})
		case "/agent/v1/replays/execute":
			execCalls.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "RUNNING"})
		default:
			_ = json.NewEncoder(w).Encode(agentproto.ReplayTaskResultResp{Status: models.ReplayResultPass})
		}
	}))
	defer mockSrv.Close()

	agent := models.Agent{ProductID: fx.ProductID, Name: "s05-agent", Endpoint: mockSrv.URL, Scope: models.ScopeShared, Status: models.AgentStatusOnline}
	db.Create(&agent)
	proc := models.Process{AgentID: agent.ID, ArchProcessID: fx.ArchProc.ID, CmdPattern: "wal_s05", CSGEndpoint: "10.0.0.30:18080", ResolvedPID: 7001, ResolvedUID: &uid, ProbeStatus: models.ProbeStatusArmed}
	db.Create(&proc)
	if w := adr44Req(r, http.MethodPut, fmt.Sprintf("/api/agents/%d/event-policies", agent.ID), fx.AdminTok, fx.ProductID, map[string]any{
		"csg_endpoint": proc.CSGEndpoint, "mode": models.EventPolicyManualCI,
	}); w.Code != http.StatusOK {
		t.Fatalf("policy S05 failed: %d %s", w.Code, w.Body.String())
	}

	plans := makeADR44EventPlanBody(fx.RPre.ID, fx.RTarget.ID, fx.Event.ID, fx.Event.PayloadBytes)
	if wCur := adr44Req(r, http.MethodPost, "/api/golden-suites/curate", fx.AdminTok, fx.ProductID, map[string]any{
		"session_id": fx.Session.ID, "record_ids": []uint64{fx.RPre.ID, fx.RTarget.ID},
		"new_suite": map[string]any{"code": "GS_S05", "name": "S05 Suite", "arch_process_id": fx.ArchProc.ID}, "event_injection_plans": plans,
	}); wCur.Code != http.StatusCreated {
		t.Fatalf("curate S05 failed: %d %s", wCur.Code, wCur.Body.String())
	}
	var suiteRow models.GoldenSuite
	db.Where("code = ?", "GS_S05").First(&suiteRow)

	// 预先占用租约
	if err := hub.AcquireAgentLeases(context.Background(), db, []uint64{agent.ID}, models.AgentLeaseReplay, 9901, fx.Admin.ID, 30*time.Second); err != nil {
		t.Fatal(err)
	}
	// 手工任务遇到租约占用 -> 409
	if w409 := adr44Req(r, http.MethodPost, "/api/replay-tasks", fx.DevTok, fx.ProductID, map[string]any{
		"name": "manual-busy", "session_id": fx.Session.ID, "source_process_id": fx.RPre.ProcessID, "target_process_id": proc.ID,
		"selected_record_ids": []uint64{fx.RPre.ID, fx.RTarget.ID}, "event_injection_plans": plans,
	}); w409.Code != http.StatusConflict {
		t.Fatalf("expected 409 on manual lease conflict, got %d %s", w409.Code, w409.Body.String())
	}
	// CI 等待超时 -> 503
	if w503 := adr44Req(r, http.MethodPost, "/api/gates/evaluate", fx.AdminTok, fx.ProductID, map[string]any{
		"target_arch_process_id": fx.ArchProc.ID, "golden_suite_id": suiteRow.ID, "env_agent_id": agent.ID, "csg_addr": proc.CSGEndpoint, "wait_lease_seconds": 0,
	}); w503.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 on CI lease wait timeout, got %d %s", w503.Code, w503.Body.String())
	}

	// 排队期间撤销策略为 OFF 后释放租约 -> 403，零下发，且租约已释放
	doneRevoke := make(chan struct{})
	go func() {
		defer close(doneRevoke)
		time.Sleep(120 * time.Millisecond)
		db.Model(&models.AgentEventPolicy{}).Where("agent_id = ?", agent.ID).Update("mode", models.EventPolicyOff)
		_ = hub.ReleaseAgentLeases(context.Background(), db, []uint64{agent.ID}, models.AgentLeaseReplay, 9901)
	}()
	wRevoked := adr44Req(r, http.MethodPost, "/api/gates/evaluate", fx.AdminTok, fx.ProductID, map[string]any{
		"target_arch_process_id": fx.ArchProc.ID, "golden_suite_id": suiteRow.ID, "env_agent_id": agent.ID, "csg_addr": proc.CSGEndpoint, "wait_lease_seconds": 5,
	})
	<-doneRevoke
	if wRevoked.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when policy revoked during queue, got %d %s", wRevoked.Code, wRevoked.Body.String())
	}
	if execCalls.Load() != 0 {
		t.Fatalf("expected 0 /replays/execute calls after revocation, got %d", execCalls.Load())
	}
	var freshAgent models.Agent
	db.First(&freshAgent, agent.ID)
	if freshAgent.LeaseType != models.AgentLeaseNone {
		t.Fatalf("expected lease released after revocation, got %s", freshAgent.LeaseType)
	}
}

// Scenario 6: 触发来源伪造 403、受限 allowed_topics、绑定影响范围预览与草稿试跑缺依赖阻断
func TestADR44_S06_TriggerSourceAllowedTopicsBindingImpactAndDrafts(t *testing.T) {
	db := testutil.SetupContractDB(t)
	r := setupADR44Server(t, db)
	fx := seedADR44StatefulChainFixtures(t, db, "S06")

	// 增加一条无关绑定，验证下发 allowed_topics 仅含本次计划主题
	extraBinding := models.ContractEventBinding{
		ProductID: fx.ProductID, VersionID: fx.VersionID, Topic: "UNRELATED_EXTRA_TOPIC",
		CorrelationField: "actionId", CorrelationOffset: 8, PayloadSchema: "SCActionResultAvailableMsg",
		PublisherProcessID: &fx.PubProc.ID, SubscriberProcessID: &fx.ArchProc.ID,
		EntryServiceName: "OtherSvc", EntryOperation: "OtherOp", Stateful: false, Enabled: true,
	}
	db.Create(&extraBinding)

	var uid uint32 = 1001
	var capturedExec agentproto.ExecuteReplayReq
	var mu sync.Mutex
	mockSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/agent/v1/event-channel/status":
			_ = json.NewEncoder(w).Encode(map[string]any{"supported": true, "probe_ready": true, "inject_ready": true, "resolved_pid": 8001, "resolved_uid": uid})
		case "/agent/v1/replays/execute":
			mu.Lock()
			_ = json.NewDecoder(req.Body).Decode(&capturedExec)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "RUNNING"})
		default:
			_ = json.NewEncoder(w).Encode(agentproto.ReplayTaskResultResp{Status: models.ReplayResultPass})
		}
	}))
	defer mockSrv.Close()

	agent := models.Agent{ProductID: fx.ProductID, Name: "s06-agent", Endpoint: mockSrv.URL, Scope: models.ScopeShared, Status: models.AgentStatusOnline}
	db.Create(&agent)
	proc := models.Process{AgentID: agent.ID, ArchProcessID: fx.ArchProc.ID, CmdPattern: "wal_s06", CSGEndpoint: "10.0.0.40:18080", ResolvedPID: 8001, ResolvedUID: &uid, ProbeStatus: models.ProbeStatusArmed}
	db.Create(&proc)
	if w := adr44Req(r, http.MethodPut, fmt.Sprintf("/api/agents/%d/event-policies", agent.ID), fx.AdminTok, fx.ProductID, map[string]any{
		"csg_endpoint": proc.CSGEndpoint, "mode": models.EventPolicyManual,
	}); w.Code != http.StatusOK {
		t.Fatalf("policy S06 failed: %d %s", w.Code, w.Body.String())
	}

	plans := makeADR44EventPlanBody(fx.RPre.ID, fx.RTarget.ID, fx.Event.ID, fx.Event.PayloadBytes)

	// 1. 普通重放自报 trigger_source=CI_GATE -> 403 TRIGGER_SOURCE_FORBIDDEN
	if wSpoof := adr44Req(r, http.MethodPost, "/api/replay-tasks", fx.AdminTok, fx.ProductID, map[string]any{
		"name": "spoof-ci", "trigger_source": "CI_GATE", "session_id": fx.Session.ID, "source_process_id": fx.RPre.ProcessID, "target_process_id": proc.ID,
		"selected_record_ids": []uint64{fx.RPre.ID, fx.RTarget.ID}, "event_injection_plans": plans,
	}); wSpoof.Code != http.StatusForbidden || !bytes.Contains(wSpoof.Body.Bytes(), []byte("TRIGGER_SOURCE_FORBIDDEN")) {
		t.Fatalf("expected 403 TRIGGER_SOURCE_FORBIDDEN, got %d %s", wSpoof.Code, wSpoof.Body.String())
	}

	// 2. 正常手工重放下发到 Agent 的 allowed_topics 仅含本次计划主题
	wOK := adr44Req(r, http.MethodPost, "/api/replay-tasks", fx.DevTok, fx.ProductID, map[string]any{
		"name": "scoped-topics", "session_id": fx.Session.ID, "source_process_id": fx.RPre.ProcessID, "target_process_id": proc.ID,
		"selected_record_ids": []uint64{fx.RPre.ID, fx.RTarget.ID}, "event_injection_plans": plans,
	})
	if wOK.Code != http.StatusCreated {
		t.Fatalf("expected 201 replay, got %d %s", wOK.Code, wOK.Body.String())
	}
	mu.Lock()
	topics := append([]string(nil), capturedExec.AllowedTopics...)
	mu.Unlock()
	if len(topics) != 1 || topics[0] != models.DefaultTopicMSCParaEvent {
		t.Fatalf("expected allowed_topics=[%s], got %v", models.DefaultTopicMSCParaEvent, topics)
	}
	var t6 struct {
		ID uint64 `json:"id"`
	}
	_ = json.Unmarshal(wOK.Body.Bytes(), &t6)
	_ = hub.ReleaseAgentLeases(context.Background(), db, []uint64{agent.ID}, models.AgentLeaseReplay, t6.ID)

	// 3. 绑定影响范围查询列出已启用的共享环境端点
	if wImp := adr44Req(r, http.MethodGet, fmt.Sprintf("/api/contract-event-bindings/impact?subscriber_process_id=%d", fx.ArchProc.ID), fx.AdminTok, fx.ProductID, nil); wImp.Code != http.StatusOK || !bytes.Contains(wImp.Body.Bytes(), []byte(proc.CSGEndpoint)) {
		t.Fatalf("expected binding impact containing %s, got %d %s", proc.CSGEndpoint, wImp.Code, wImp.Body.String())
	}

	// 4. 草稿试跑缺少事件链依赖 -> 422 STATEFUL_OPERATION_REQUIRES_EVENT_CHAIN
	draftSuite := models.GoldenSuite{ProductID: fx.ProductID, Code: "GS_S06_DRAFT", Name: "DraftStateful", ArchProcessID: fx.ArchProc.ID, Status: models.GoldenSuiteStatusActive, CreatedBy: fx.Dev.ID}
	db.Create(&draftSuite)
	draftItem := models.GoldenSuiteItem{
		SuiteID: draftSuite.ID, OrderNo: 1, Name: "stateful-draft-no-plan", ServiceName: "WALService", Operation: "WALGetResultPeriodicScanA",
		RawReqPacket: fx.RTarget.RawReqPacket, RawRspPacket: fx.RTarget.RawRspPacket, ItemStatus: models.GoldenItemStatusDraft, OriginType: models.GoldenItemOriginMutated, CreatedBy: fx.Dev.ID,
	}
	if err := db.Create(&draftItem).Error; err != nil {
		t.Fatal(err)
	}
	if wDraft := adr44Req(r, http.MethodPost, fmt.Sprintf("/api/golden-suites/%d/execute-drafts", draftSuite.ID), fx.DevTok, fx.ProductID, map[string]any{
		"env_agent_id": agent.ID, "csg_addr": proc.CSGEndpoint, "item_ids": []uint64{draftItem.ID},
	}); wDraft.Code != http.StatusUnprocessableEntity || !bytes.Contains(wDraft.Body.Bytes(), []byte("STATEFUL_OPERATION_REQUIRES_EVENT_CHAIN")) {
		t.Fatalf("expected 422 STATEFUL_OPERATION_REQUIRES_EVENT_CHAIN on draft trial without event chain, got %d %s", wDraft.Code, wDraft.Body.String())
	}
}

// Scenario 7: CI 消费证据对照（RPC Pass 但事件未消费返回结构化 unconsumed_events / 缺快照预检阻断 / 全消费通过）
func TestADR44_S07_CIGateEventConsumptionEvidence(t *testing.T) {
	db := testutil.SetupContractDB(t)
	r := setupADR44Server(t, db)
	fx := seedADR44StatefulChainFixtures(t, db, "S07")
	ciToken := rotateTestCIToken(t, r, fx.AdminTok)

	var (
		uid         uint32 = 1001
		mu          sync.Mutex
		traceStatus = agentproto.EventTraceStatusInjectedNotConsumed
		lastExec    agentproto.ExecuteReplayReq
	)
	mockSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/agent/v1/event-channel/status":
			_ = json.NewEncoder(w).Encode(map[string]any{"supported": true, "probe_ready": true, "inject_ready": true, "resolved_pid": 9001, "resolved_uid": uid})
		case "/agent/v1/replays/execute":
			mu.Lock()
			_ = json.NewDecoder(req.Body).Decode(&lastExec)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "RUNNING"})
		default:
			mu.Lock()
			execCopy := lastExec
			st := traceStatus
			mu.Unlock()
			var lastTask models.ReplayTask
			db.Order("id DESC").First(&lastTask)
			var items []models.GoldenSuiteItem
			db.Where("suite_id = ? AND item_status = ?", *lastTask.GoldenSuiteID, models.GoldenItemStatusActive).Order("order_no ASC").Find(&items)
			var details []map[string]any
			for _, it := range items {
				d := map[string]any{"record_id": it.ID, "status": models.ReplayResultPass, "actual_rsp_hex": fmt.Sprintf("%x", it.RawRspPacket)}
				for _, p := range execCopy.EventInjectionPlans {
					if p.TargetRecordID == it.ID {
						d["event_trace"] = []agentproto.EventTraceEntry{{
							PlanIdempotencyKey: p.IdempotencyKey,
							PreconditionItemID: p.PreconditionItemID,
							RecordID:           it.ID,
							EventRecordID:      fx.Event.ID,
							Topic:              p.Topic,
							Status:             st,
							Attempts:           3,
						}}
					}
				}
				details = append(details, d)
			}
			b, _ := json.Marshal(details)
			_ = json.NewEncoder(w).Encode(agentproto.ReplayTaskResultResp{Status: models.ReplayResultPass, TotalRequests: len(items), PassedRequests: len(items), Details: string(b)})
		}
	}))
	defer mockSrv.Close()

	agent := models.Agent{ProductID: fx.ProductID, Name: "s07-agent", Endpoint: mockSrv.URL, Scope: models.ScopeShared, Status: models.AgentStatusOnline}
	db.Create(&agent)
	proc := models.Process{AgentID: agent.ID, ArchProcessID: fx.ArchProc.ID, CmdPattern: "wal_s07", CSGEndpoint: "10.0.0.50:18080", ResolvedPID: 9001, ResolvedUID: &uid, ProbeStatus: models.ProbeStatusArmed}
	db.Create(&proc)
	if w := adr44Req(r, http.MethodPut, fmt.Sprintf("/api/agents/%d/event-policies", agent.ID), fx.AdminTok, fx.ProductID, map[string]any{
		"csg_endpoint": proc.CSGEndpoint, "mode": models.EventPolicyManualCI,
	}); w.Code != http.StatusOK {
		t.Fatalf("policy S07 failed: %d %s", w.Code, w.Body.String())
	}

	plans := makeADR44EventPlanBody(fx.RPre.ID, fx.RTarget.ID, fx.Event.ID, fx.Event.PayloadBytes)
	if wCur := adr44Req(r, http.MethodPost, "/api/golden-suites/curate", fx.AdminTok, fx.ProductID, map[string]any{
		"session_id": fx.Session.ID, "record_ids": []uint64{fx.RPre.ID, fx.RTarget.ID},
		"new_suite": map[string]any{"code": "GS_S07", "name": "S07 Suite", "arch_process_id": fx.ArchProc.ID}, "event_injection_plans": plans,
	}); wCur.Code != http.StatusCreated {
		t.Fatalf("curate S07 failed: %d %s", wCur.Code, wCur.Body.String())
	}
	var suiteRow models.GoldenSuite
	db.Where("code = ?", "GS_S07").First(&suiteRow)
	var tgtItem models.GoldenSuiteItem
	db.Where("suite_id = ? AND operation = ?", suiteRow.ID, "WALGetResultPeriodicScanA").First(&tgtItem)

	// 1. RPC 全 PASS 但事件 injected_not_consumed -> 422 GATED_BREAKING_DIFF 且包含结构化 unconsumed_events
	wUncons := adr44CIReq(r, http.MethodPost, "/api/gates/evaluate", ciToken, map[string]any{
		"target_arch_process_id": fx.ArchProc.ID, "golden_suite_id": suiteRow.ID, "env_agent_id": agent.ID, "csg_addr": proc.CSGEndpoint,
	})
	if wUncons.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 GATED_BREAKING_DIFF when event not consumed, got %d %s", wUncons.Code, wUncons.Body.String())
	}
	var gateResp struct {
		GateStatus       string `json:"gate_status"`
		UnconsumedEvents []struct {
			RecordID uint64 `json:"record_id"`
			Topic    string `json:"topic"`
			Status   string `json:"status"`
			Attempts int    `json:"attempts"`
		} `json:"unconsumed_events"`
		MarkdownReport string `json:"markdown_report"`
	}
	if err := json.Unmarshal(wUncons.Body.Bytes(), &gateResp); err != nil {
		t.Fatalf("decode gate response failed: %v %s", err, wUncons.Body.String())
	}
	if gateResp.GateStatus != "GATED_BREAKING_DIFF" || len(gateResp.UnconsumedEvents) != 1 {
		t.Fatalf("expected GATED_BREAKING_DIFF with 1 unconsumed event, got %+v", gateResp)
	}
	ev := gateResp.UnconsumedEvents[0]
	if ev.RecordID != tgtItem.ID || ev.Topic != models.DefaultTopicMSCParaEvent || ev.Status != agentproto.EventTraceStatusInjectedNotConsumed || ev.Attempts != 3 {
		t.Fatalf("unexpected unconsumed_events entry: %+v", ev)
	}
	if !strings.Contains(gateResp.MarkdownReport, "未确认消费事件明细") {
		t.Fatalf("expected markdown report to contain unconsumed events table, got %s", gateResp.MarkdownReport)
	}

	// 2. 全部确认消费 -> 200 PASSED
	mu.Lock()
	traceStatus = agentproto.EventTraceStatusConsumed
	mu.Unlock()
	if wPass := adr44CIReq(r, http.MethodPost, "/api/gates/evaluate", ciToken, map[string]any{
		"target_arch_process_id": fx.ArchProc.ID, "golden_suite_id": suiteRow.ID, "env_agent_id": agent.ID, "csg_addr": proc.CSGEndpoint,
	}); wPass.Code != http.StatusOK {
		t.Fatalf("expected 200 PASSED when all events consumed, got %d %s", wPass.Code, wPass.Body.String())
	}

	// 3. 缺事件快照 -> 预检 422 STATEFUL_OPERATION_REQUIRES_EVENT_CHAIN
	db.Model(&models.GoldenSuiteItem{}).Where("id = ?", tgtItem.ID).Update("event_injection_snapshots", datatypes.JSON(`[]`))
	if wPre := adr44CIReq(r, http.MethodPost, "/api/gates/evaluate", ciToken, map[string]any{
		"target_arch_process_id": fx.ArchProc.ID, "golden_suite_id": suiteRow.ID, "env_agent_id": agent.ID, "csg_addr": proc.CSGEndpoint,
	}); wPre.Code != http.StatusUnprocessableEntity || !bytes.Contains(wPre.Body.Bytes(), []byte("STATEFUL_OPERATION_REQUIRES_EVENT_CHAIN")) {
		t.Fatalf("expected pre-check 422 STATEFUL_OPERATION_REQUIRES_EVENT_CHAIN for missing snapshot, got %d %s", wPre.Code, wPre.Body.String())
	}
}

// Scenario 8: 个人草稿隔离与默认 CI 套件选择切换
func TestADR44_S08_DraftIsolationAndDefaultCISuiteSelection(t *testing.T) {
	db := testutil.SetupContractDB(t)
	r := setupADR44Server(t, db)
	tree, _ := testutil.SeedDefaultPool(t, db, "ADR44_S08")
	pid := tree.Product.ID
	_ = testutil.PublishDefaultVersion(t, db, pid, "")
	compileADR44TestProto(t, db, pid, "S08")
	_, adminTok := createTestUser(t, db, "s08_admin", config.AdminRole)
	_, devTok := createTestUser(t, db, "s08_dev", "developer")

	archProc := models.ArchProcess{ProductID: pid, Code: "s08-arch", Name: "S08 Proc", DefaultListenPort: 18080}
	db.Create(&archProc)
	mockSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/agent/v1/replays/execute" {
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "RUNNING"})
			return
		}
		var lastTask models.ReplayTask
		db.Order("id DESC").First(&lastTask)
		var items []models.GoldenSuiteItem
		db.Where("suite_id = ? AND item_status = ?", *lastTask.GoldenSuiteID, models.GoldenItemStatusActive).Find(&items)
		var details []map[string]any
		for _, it := range items {
			details = append(details, map[string]any{"record_id": it.ID, "status": models.ReplayResultPass, "actual_rsp_hex": fmt.Sprintf("%x", it.RawRspPacket)})
		}
		b, _ := json.Marshal(details)
		_ = json.NewEncoder(w).Encode(agentproto.ReplayTaskResultResp{Status: models.ReplayResultPass, PassedRequests: len(items), TotalRequests: len(items), Details: string(b)})
	}))
	defer mockSrv.Close()

	agent := models.Agent{ProductID: pid, Name: "s08-agent", Endpoint: mockSrv.URL, Scope: models.ScopeShared, Status: models.AgentStatusOnline}
	db.Create(&agent)
	proc := models.Process{AgentID: agent.ID, ArchProcessID: archProc.ID, CmdPattern: "s08_srv", CSGEndpoint: "10.0.0.60:18080", ProbeStatus: models.ProbeStatusArmed}
	db.Create(&proc)

	reqPkt := buildTestCrosReqFrame(1, crosrpc.ReqTypeSync, "Svc", "Op", nil)
	rspPkt := buildTestCrosRspFrame(1, crosrpc.MsgTypeRsp, 1, 0, "Svc", "Op", nil)
	sess := models.RecordingSession{ProductID: pid, SessionNo: "S08-REC", Name: "s08", Scope: models.ScopeShared, Status: models.SessionStatusCompleted, OwnerID: 1}
	db.Create(&sess)
	rec := models.RpcRecord{ProductID: pid, SessionID: sess.ID, ProcessID: proc.ID, Direction: models.RpcDirIngress, SeqNo: 1, ServiceName: "Svc", Operation: "Op", IsReplayable: true, RawReqPacket: reqPkt, RawRspPacket: rspPkt}
	db.Create(&rec)

	// 套件 A：生效用例
	if w := adr44Req(r, http.MethodPost, "/api/golden-suites/curate", adminTok, pid, map[string]any{
		"session_id": sess.ID, "record_ids": []uint64{rec.ID},
		"new_suite": map[string]any{"code": "GS_S08_A", "name": "Suite A", "arch_process_id": archProc.ID},
	}); w.Code != http.StatusCreated {
		t.Fatalf("curate A failed: %d %s", w.Code, w.Body.String())
	}
	var suiteA models.GoldenSuite
	db.Where("code = ?", "GS_S08_A").First(&suiteA)

	// 更新的套件 B：无基线维护权限成员仅保存草稿
	if w := adr44Req(r, http.MethodPost, "/api/golden-suites/curate", devTok, pid, map[string]any{
		"session_id": sess.ID, "record_ids": []uint64{rec.ID},
		"new_suite": map[string]any{"code": "GS_S08_B", "name": "Suite B", "arch_process_id": archProc.ID},
	}); w.Code != http.StatusCreated {
		t.Fatalf("dev curate B draft failed: %d %s", w.Code, w.Body.String())
	}
	var suiteB models.GoldenSuite
	var itemB models.GoldenSuiteItem
	db.Where("code = ?", "GS_S08_B").First(&suiteB)
	db.Where("suite_id = ?", suiteB.ID).First(&itemB)
	if itemB.ItemStatus != models.GoldenItemStatusDraft {
		t.Fatalf("expected non-owner curate to default DRAFT, got %s", itemB.ItemStatus)
	}

	// 默认 CI 排除纯草稿 B，选 A
	if wDef1 := adr44Req(r, http.MethodPost, "/api/gates/evaluate", adminTok, pid, map[string]any{"target_arch_process_id": archProc.ID, "env_agent_id": agent.ID}); wDef1.Code != http.StatusOK {
		t.Fatalf("expected default CI to choose A (200), got %d %s", wDef1.Code, wDef1.Body.String())
	}
	var run1 models.CIGateRun
	db.Order("id DESC").First(&run1)
	if run1.GoldenSuiteID == nil || *run1.GoldenSuiteID != suiteA.ID {
		t.Fatalf("expected default CI to run Suite A (%d), got %v", suiteA.ID, run1.GoldenSuiteID)
	}

	// 显式指定纯草稿 B -> 400 SUITE_EMPTY
	if wExpB := adr44Req(r, http.MethodPost, "/api/gates/evaluate", adminTok, pid, map[string]any{"target_arch_process_id": archProc.ID, "golden_suite_id": suiteB.ID, "env_agent_id": agent.ID}); wExpB.Code != http.StatusBadRequest || !bytes.Contains(wExpB.Body.Bytes(), []byte("SUITE_EMPTY")) {
		t.Fatalf("expected 400 SUITE_EMPTY for explicit draft-only B, got %d %s", wExpB.Code, wExpB.Body.String())
	}

	// B 转正首条用例后，默认 CI 切至 B
	if wProm := adr44Req(r, http.MethodPatch, fmt.Sprintf("/api/golden-suites/%d/items/batch-status", suiteB.ID), adminTok, pid, map[string]any{"item_ids": []uint64{itemB.ID}, "target_status": "ACTIVE"}); wProm.Code != http.StatusOK {
		t.Fatalf("promote B item failed: %d %s", wProm.Code, wProm.Body.String())
	}
	if wDef2 := adr44Req(r, http.MethodPost, "/api/gates/evaluate", adminTok, pid, map[string]any{"target_arch_process_id": archProc.ID, "env_agent_id": agent.ID}); wDef2.Code != http.StatusOK {
		t.Fatalf("expected default CI to run Suite B (200), got %d %s", wDef2.Code, wDef2.Body.String())
	}
	var run2 models.CIGateRun
	db.Order("id DESC").First(&run2)
	if run2.GoldenSuiteID == nil || *run2.GoldenSuiteID != suiteB.ID {
		t.Fatalf("expected default CI to switch to Suite B (%d), got %v", suiteB.ID, run2.GoldenSuiteID)
	}

	// B 末条用例退回草稿后，默认 CI 回退至 A
	if wDem := adr44Req(r, http.MethodPatch, fmt.Sprintf("/api/golden-suites/%d/items/batch-status", suiteB.ID), adminTok, pid, map[string]any{"item_ids": []uint64{itemB.ID}, "target_status": "DRAFT"}); wDem.Code != http.StatusOK {
		t.Fatalf("demote B item failed: %d %s", wDem.Code, wDem.Body.String())
	}
	if wDef3 := adr44Req(r, http.MethodPost, "/api/gates/evaluate", adminTok, pid, map[string]any{"target_arch_process_id": archProc.ID, "env_agent_id": agent.ID}); wDef3.Code != http.StatusOK {
		t.Fatalf("expected default CI to fall back to Suite A (200), got %d %s", wDef3.Code, wDef3.Body.String())
	}
	var run3 models.CIGateRun
	db.Order("id DESC").First(&run3)
	if run3.GoldenSuiteID == nil || *run3.GoldenSuiteID != suiteA.ID {
		t.Fatalf("expected default CI to fall back to Suite A (%d), got %v", suiteA.ID, run3.GoldenSuiteID)
	}
}

// Scenario 9: 统一基线维护权限、关联开发者边界与服务认领边界
func TestADR44_S09_UnifiedBaselineRBACAndServiceClaimBoundary(t *testing.T) {
	db := testutil.SetupContractDB(t)
	r := setupADR44Server(t, db)
	tree, _ := testutil.SeedDefaultPool(t, db, "ADR44_S09")
	pid := tree.Product.ID
	_ = testutil.PublishDefaultVersion(t, db, pid, "")
	compileADR44TestProto(t, db, pid, "S09")

	relDev, relDevTok := createTestUser(t, db, "s09_reldev", "developer")
	otherDev, otherDevTok := createTestUser(t, db, "s09_other", "developer")

	relJSON, _ := json.Marshal([]uint{relDev.ID})
	db.Model(&tree.Module).Update("related_developers", datatypes.JSON(relJSON))

	archProc := models.ArchProcess{ProductID: pid, Code: "s09-arch", Name: "S09", DefaultListenPort: 18080}
	if err := db.Create(&archProc).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&models.ModuleProcessBinding{ProductID: pid, ModuleElementID: tree.Module.ID, ArchProcessID: archProc.ID, BindingSource: models.BindingSourceManual}).Error; err != nil {
		t.Fatal(err)
	}

	svc := models.ModuleService{ProductID: pid, ServiceName: "UnclaimedSvc", Source: models.ServiceSourceCSGDiscovered}
	if err := db.Create(&svc).Error; err != nil {
		t.Fatal(err)
	}

	agent := models.Agent{ProductID: pid, Name: "s09-agent", Endpoint: "http://127.0.0.1:19999/s09", Scope: models.ScopeShared, Status: models.AgentStatusOnline}
	if err := db.Create(&agent).Error; err != nil {
		t.Fatal(err)
	}
	proc := models.Process{AgentID: agent.ID, ArchProcessID: archProc.ID, CmdPattern: "s09"}
	if err := db.Create(&proc).Error; err != nil {
		t.Fatal(err)
	}

	reqPkt := buildTestCrosReqFrame(1, crosrpc.ReqTypeSync, "Svc", "Op", nil)
	rspPkt := buildTestCrosRspFrame(1, crosrpc.MsgTypeRsp, 1, 0, "Svc", "Op", nil)
	sess := models.RecordingSession{ProductID: pid, SessionNo: "S09-REC", Name: "s09", Scope: models.ScopeShared, Status: models.SessionStatusCompleted, OwnerID: relDev.ID}
	db.Create(&sess)
	rec := models.RpcRecord{ProductID: pid, SessionID: sess.ID, ProcessID: proc.ID, Direction: models.RpcDirIngress, SeqNo: 1, ServiceName: "Svc", Operation: "Op", IsReplayable: true, RawReqPacket: reqPkt, RawRspPacket: rspPkt}
	db.Create(&rec)

	// 1. 模块关联开发者可维护该模块基线：默认固化即为 ACTIVE
	if wRel := adr44Req(r, http.MethodPost, "/api/golden-suites/curate", relDevTok, pid, map[string]any{
		"session_id": sess.ID, "record_ids": []uint64{rec.ID},
		"new_suite": map[string]any{"code": "GS_S09", "name": "S09 Suite", "arch_process_id": archProc.ID},
	}); wRel.Code != http.StatusCreated {
		t.Fatalf("related developer curate failed: %d %s", wRel.Code, wRel.Body.String())
	}
	var suite models.GoldenSuite
	var activeItem models.GoldenSuiteItem
	db.Where("code = ?", "GS_S09").First(&suite)
	db.Where("suite_id = ?", suite.ID).First(&activeItem)
	if activeItem.ItemStatus != models.GoldenItemStatusActive {
		t.Fatalf("expected related developer curate to be ACTIVE, got %s", activeItem.ItemStatus)
	}

	// 2. 无维护权成员默认落为 DRAFT，显式指定 ACTIVE 或转正/退回生效条目均返回 403
	if wAct := adr44Req(r, http.MethodPost, "/api/golden-suites/curate", otherDevTok, pid, map[string]any{
		"suite_id": suite.ID, "session_id": sess.ID, "record_ids": []uint64{rec.ID}, "item_status": "ACTIVE",
	}); wAct.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-maintainer explicit ACTIVE curate, got %d %s", wAct.Code, wAct.Body.String())
	}
	if wDraft := adr44Req(r, http.MethodPost, "/api/golden-suites/curate", otherDevTok, pid, map[string]any{
		"suite_id": suite.ID, "session_id": sess.ID, "record_ids": []uint64{rec.ID},
	}); wDraft.Code != http.StatusCreated {
		t.Fatalf("expected 201 for non-maintainer DRAFT curate, got %d %s", wDraft.Code, wDraft.Body.String())
	}
	var ownDraft models.GoldenSuiteItem
	db.Where("suite_id = ? AND created_by = ? AND item_status = ?", suite.ID, otherDev.ID, models.GoldenItemStatusDraft).First(&ownDraft)
	if ownDraft.ID == 0 {
		t.Fatal("expected non-maintainer curate item to be saved as DRAFT")
	}

	if wProm := adr44Req(r, http.MethodPatch, fmt.Sprintf("/api/golden-suites/%d/items/batch-status", suite.ID), otherDevTok, pid, map[string]any{
		"item_ids": []uint64{ownDraft.ID}, "target_status": "ACTIVE",
	}); wProm.Code != http.StatusForbidden {
		t.Fatalf("expected 403 promoting draft without baseline permission, got %d %s", wProm.Code, wProm.Body.String())
	}
	if wDem := adr44Req(r, http.MethodPatch, fmt.Sprintf("/api/golden-suites/%d/items/batch-status", suite.ID), otherDevTok, pid, map[string]any{
		"item_ids": []uint64{activeItem.ID}, "target_status": "DRAFT",
	}); wDem.Code != http.StatusForbidden {
		t.Fatalf("expected 403 demoting active item without baseline permission, got %d %s", wDem.Code, wDem.Body.String())
	}

	// 本人可修改和删除自己的 DRAFT
	if wEdit := adr44Req(r, http.MethodPut, fmt.Sprintf("/api/golden-suites/%d/items/%d", suite.ID, ownDraft.ID), otherDevTok, pid, map[string]any{"name": "my-draft-renamed"}); wEdit.Code != http.StatusOK {
		t.Fatalf("expected draft owner to update own DRAFT (200), got %d %s", wEdit.Code, wEdit.Body.String())
	}
	if wDel := adr44Req(r, http.MethodDelete, fmt.Sprintf("/api/golden-suites/%d/items/%d", suite.ID, ownDraft.ID), otherDevTok, pid, nil); wDel.Code != http.StatusOK {
		t.Fatalf("expected draft owner to delete own DRAFT (200), got %d %s", wDel.Code, wDel.Body.String())
	}

	// 3. 关联开发者可维护该模块基线，但仅凭开发者身份不能认领服务 -> 403
	if wClaim := adr44Req(r, http.MethodPost, "/api/arch/services/claim", relDevTok, pid, map[string]any{
		"items": []map[string]any{{"service_id": svc.ID, "module_id": tree.Module.ID}},
	}); wClaim.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on service claim by related developer (non-owner), got %d %s", wClaim.Code, wClaim.Body.String())
	}
}

// Scenario 10: 共享操作确认流（409 影响预览 + confirm_shared=true）、跨操作人审计与站内通知失败非阻塞
func TestADR44_S10_SharedRecordingImpactConfirmAuditAndNonBlockingNotify(t *testing.T) {
	db := testutil.SetupContractDB(t)
	r := setupADR44Server(t, db)
	_ = commonAudit.Close(context.Background())
	commonAudit.Init(db, commonAudit.InitOptions{BatchSize: 1, FlushPeriod: 20 * time.Millisecond})
	defer commonAudit.Close(context.Background())
	handlers.ResetGlobalOrchestrator(recorder.NewOrchestrator(db, nil))
	defer handlers.ResetGlobalOrchestrator(nil)

	tree, _ := testutil.SeedDefaultPool(t, db, "ADR44_S10")
	pid := tree.Product.ID
	_ = testutil.PublishDefaultVersion(t, db, pid, "")
	owner, _ := createTestUser(t, db, "s10_owner", "developer")
	actor, actorTok := createTestUser(t, db, "s10_actor", "developer")

	agentSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"removed": true, "remaining_processes": 1})
	}))
	defer agentSrv.Close()

	arch1 := models.ArchProcess{ProductID: pid, Code: "s10-a1", Name: "S10 Worker", DefaultListenPort: 18080}
	arch2 := models.ArchProcess{ProductID: pid, Code: "s10-a2", Name: "S10 Reader", DefaultListenPort: 18081}
	db.Create(&arch1)
	db.Create(&arch2)

	now := time.Now().Add(-time.Minute)
	sess := models.RecordingSession{
		ProductID: pid, SessionNo: "S10-REC-1", Name: "shared-s10-1", Scope: models.ScopeShared,
		Status: models.SessionStatusRecording, OwnerID: owner.ID, StartedAt: &now,
	}
	db.Create(&sess)
	agent := models.Agent{
		ProductID: pid, Name: "s10-shared-agent", Endpoint: agentSrv.URL, Scope: models.ScopeShared,
		Status: models.AgentStatusOnline, LeaseType: models.AgentLeaseRecording, LeaseRefID: &sess.ID,
	}
	db.Create(&agent)
	p1 := models.Process{AgentID: agent.ID, ArchProcessID: arch1.ID, Name: "s10-worker", CmdPattern: "s10_w", CSGEndpoint: "10.0.0.70:18080"}
	p2 := models.Process{AgentID: agent.ID, ArchProcessID: arch2.ID, Name: "s10-reader", CmdPattern: "s10_r", CSGEndpoint: "10.0.0.70:18081"}
	db.Create(&p1)
	db.Create(&p2)
	sess.TargetProcessIDs = datatypes.JSON(fmt.Sprintf("[%d,%d]", p1.ID, p2.ID))
	sess.ProcessSnapshots = datatypes.JSON(fmt.Sprintf(`[{"process_id":%d,"name":"s10-worker"},{"process_id":%d,"name":"s10-reader"}]`, p1.ID, p2.ID))
	sess.LeasedAgentIDs = datatypes.JSON(fmt.Sprintf("[%d]", agent.ID))
	db.Save(&sess)

	// 1. 普通成员不得强制清理租约或修改共享挂载 -> 403
	if w := adr44Req(r, http.MethodPost, fmt.Sprintf("/api/agents/%d/lease/force-unlock", agent.ID), actorTok, pid, map[string]any{"reason": "test"}); w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin force-unlock, got %d %s", w.Code, w.Body.String())
	}
	if w := adr44Req(r, http.MethodPut, fmt.Sprintf("/api/processes/%d", p1.ID), actorTok, pid, map[string]any{"name": "hijack", "agent_id": agent.ID}); w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 modifying shared mount as member, got %d %s", w.Code, w.Body.String())
	}

	// 2. 跨操作人停止/移除共享录制未确认 -> 409 SHARED_RECORDING_CONFIRM_REQUIRED（含发起人与受影响进程）
	w409 := adr44Req(r, http.MethodPost, fmt.Sprintf("/api/recording-sessions/%d/stop", sess.ID), actorTok, pid, nil)
	if w409.Code != http.StatusConflict || !strings.Contains(w409.Body.String(), "SHARED_RECORDING_CONFIRM_REQUIRED") || !strings.Contains(w409.Body.String(), "s10_owner") || !strings.Contains(w409.Body.String(), "s10-worker") {
		t.Fatalf("expected 409 with impact preview, got %d %s", w409.Code, w409.Body.String())
	}

	// 3. 确认后移除单个进程 -> 200 且通知发起人
	if wRm := adr44Req(r, http.MethodDelete, fmt.Sprintf("/api/recording-sessions/%d/processes/%d?confirm_shared=true", sess.ID, p1.ID), actorTok, pid, nil); wRm.Code != http.StatusOK {
		t.Fatalf("expected 200 removing process with confirm_shared=true, got %d %s", wRm.Code, wRm.Body.String())
	}
	var notif models.Notification
	if err := db.Where("recipient_user_id = ? AND source_id = ? AND category = ?", owner.ID, sess.ID, models.NotifCategorySharedRecording).First(&notif).Error; err != nil {
		t.Fatalf("expected shared recording notification for owner: %v", err)
	}

	// 4. 模拟站内信投递失败不阻断停录，且审计记录保留实际操作人与动作
	if err := db.Exec("DROP TABLE contract_notifications").Error; err != nil {
		t.Fatal(err)
	}
	if wStop := adr44Req(r, http.MethodPost, fmt.Sprintf("/api/recording-sessions/%d/stop?confirm_shared=true", sess.ID), actorTok, pid, nil); wStop.Code != http.StatusOK {
		t.Fatalf("expected 200 stopping session even when notification fails, got %d %s", wStop.Code, wStop.Body.String())
	}
	if err := commonAudit.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"remove_recording_process", "stop_session"} {
		var auditRow models.SysAuditLog
		if err := db.Where("action = ? AND user_id = ? AND status_code = 200", action, actor.ID).First(&auditRow).Error; err != nil {
			t.Fatalf("expected audit log for action=%s actor=%d: %v", action, actor.ID, err)
		}
	}
	var ended models.RecordingSession
	db.First(&ended, sess.ID)
	if ended.Status != models.SessionStatusCompleted {
		t.Fatalf("expected session COMPLETED after non-blocking inbox failure, got %s", ended.Status)
	}
}

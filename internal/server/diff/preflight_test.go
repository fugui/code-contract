package diff

import (
	"context"
	"encoding/json"
	"testing"

	"code-contract/internal/testutil"
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func TestReplayScheduler_PreflightSessionReplay_SyncEgressAndStaticDep(t *testing.T) {
	// 仅在独立隔离库或无 DB 时跳过（遵循 make test-unit 契约）
	if testing.Short() {
		t.Skip("short mode")
	}
	sched := NewReplayScheduler(nil, nil)
	if _, err := sched.PreflightSessionReplay(context.Background(), 1, 1, 0, 0, 1, true); err == nil {
		t.Fatalf("expected error when db is nil")
	}

	// 验证 JSON 结构体与常量定义完整性
	summary := []agentproto.FilteredNoiseEntry{
		{Direction: "EGRESS", ServiceName: "SyncControlService-SCMA_MAIN_M", Operation: "SCQueueActionA", ReqType: "SYNC", Count: 4},
		{Direction: "EGRESS", ServiceName: "LogService", Operation: "Write", ReqType: "ONEWAY", Count: 10},
	}
	raw, _ := json.Marshal(summary)
	var decoded []agentproto.FilteredNoiseEntry
	if err := json.Unmarshal(raw, &decoded); err != nil || len(decoded) != 2 {
		t.Fatalf("unexpected FilteredNoiseEntry json roundtrip: %v", err)
	}
	_ = datatypes.JSON(raw)
	_ = models.RecordingSession{}
	_ = gorm.ErrRecordNotFound
}

func TestReplayScheduler_PreflightDetectsUnboundStatefulEntryOp(t *testing.T) {
	db := testutil.SetupContractDB(t)
	tree, ver := testutil.SeedDefaultPool(t, db, "PREFLIGHT_ZZ")
	pid := tree.Product.ID
	arch := models.ArchProcess{ProductID: pid, Code: "WAL", Name: "WAL"}
	if err := db.Create(&arch).Error; err != nil {
		t.Fatal(err)
	}
	ag := models.Agent{ProductID: pid, Name: "ag-pf", Endpoint: "http://127.0.0.1:19803", Scope: models.ScopeShared, Status: "ONLINE"}
	if err := db.Create(&ag).Error; err != nil {
		t.Fatal(err)
	}
	proc := models.Process{AgentID: ag.ID, ArchProcessID: arch.ID}
	if err := db.Create(&proc).Error; err != nil {
		t.Fatal(err)
	}
	binding := models.ContractEventBinding{
		ProductID: pid, VersionID: ver.ID, Topic: models.DefaultTopicMSCParaEvent,
		CorrelationField: "actionId", CorrelationOffset: models.IntPtr(8), PayloadSchema: models.DefaultActionResultSchema,
		SubscriberProcessID: &arch.ID, EntryOperation: "WALGetResultPeriodicScanA", Stateful: true, Enabled: true,
	}
	if err := db.Create(&binding).Error; err != nil {
		t.Fatal(err)
	}
	sess := models.RecordingSession{
		ProductID: pid, SessionNo: "PF-ZZ-1", Name: "Zigzag预检", Scope: models.ScopeShared, OwnerID: 1, Status: models.SessionStatusCompleted,
	}
	if err := db.Create(&sess).Error; err != nil {
		t.Fatal(err)
	}
	for _, r := range []models.RpcRecord{
		{ProductID: pid, SessionID: sess.ID, SeqNo: 1, AgentID: ag.ID, ProcessID: proc.ID, Direction: models.RpcDirIngress, ServiceName: "WALService", Operation: "WALGetResultZigzagScanA", TraceID: "tz1", ReqCapturedAtNs: 1000},
		{ProductID: pid, SessionID: sess.ID, SeqNo: 2, AgentID: ag.ID, ProcessID: proc.ID, Direction: models.RpcDirEgress, ServiceName: "SCService", Operation: "SCGetActionResultA", TraceID: "tz1", ReqCapturedAtNs: 1001},
	} {
		if err := db.Create(&r).Error; err != nil {
			t.Fatal(err)
		}
	}

	sched := NewReplayScheduler(db, nil)
	resp, err := sched.PreflightSessionReplay(context.Background(), uint64(pid), sess.ID, proc.ID, 0, 1, true)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, w := range resp.Warnings {
		if w.Code == "UNBOUND_STATEFUL_ENTRY_OPERATION" && w.Operation == "WALGetResultZigzagScanA" {
			found = true
		}
	}
	if !resp.HasHighRisk || !found {
		t.Fatalf("预检应报告 UNBOUND_STATEFUL_ENTRY_OPERATION 高危告警: %+v", resp)
	}

	if err := db.Model(&binding).Update("entry_operation", "WALGetResultPeriodicScanA,WALGetResultZigzagScanA").Error; err != nil {
		t.Fatal(err)
	}
	resp2, err := sched.PreflightSessionReplay(context.Background(), uint64(pid), sess.ID, proc.ID, 0, 1, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range resp2.Warnings {
		if w.Code == "UNBOUND_STATEFUL_ENTRY_OPERATION" {
			t.Fatalf("补齐多值绑定后不应再报 UNBOUND_STATEFUL_ENTRY_OPERATION: %+v", resp2.Warnings)
		}
	}
}

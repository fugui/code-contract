package diff

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"code-contract/internal/server/hub"
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func TestReplayScheduler_SanitizesDirtyResult_InjectedDBFailure_AndReconcileStaleTasks(t *testing.T) {
	db := setupIsolatedDiffDB(t)
	reg := buildOrderProtoDecoder(t, db)

	sseBroker := hub.NewSSEBroker()
	hub.SetGlobalSSEBroker(sseBroker)
	subID, sseCh := sseBroker.SubscribeForUser(200)
	defer sseBroker.Unsubscribe(subID)

	var agentResp agentproto.ReplayTaskResultResp
	agentSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/agent/v1/replays/execute":
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "ARMED"})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/agent/v1/replays/"):
			_ = json.NewEncoder(w).Encode(agentResp)
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer agentSrv.Close()

	pgrp := models.ArchProcessGroup{Code: "PG_PERSIST", Name: "持久化测试组"}
	db.Create(&pgrp)
	archProc := models.ArchProcess{GroupID: models.Uint64Ptr(pgrp.ID), Code: "ARCH_PERSIST", Name: "订单进程", DefaultListenPort: 19101}
	db.Create(&archProc)
	prod := models.PlatformArchElement{Identifier: "PROD_PERSIST", NameCn: "持久化测试产品", NameEn: "PROD_PERSIST", Type: models.ArchElemTypeProduct}
	db.Create(&prod)
	sub := models.PlatformArchElement{Identifier: "SUB_PERSIST", NameCn: "子系统", NameEn: "SUB_PERSIST", Type: models.ArchElemTypeSubsystem, ParentID: models.UintPtr(prod.ID)}
	db.Create(&sub)
	grp := models.PlatformArchElement{Identifier: "GRP_PERSIST", NameCn: "功能组", NameEn: "GRP_PERSIST", Type: models.ArchElemTypeGroup, ParentID: models.UintPtr(sub.ID)}
	db.Create(&grp)
	mod := models.PlatformArchElement{Identifier: "MOD_PERSIST", NameCn: "模块", NameEn: "MOD_PERSIST", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(grp.ID)}
	db.Create(&mod)
	_, _ = models.EnsureArchProfile(db, 0, mod, 200)
	db.Create(&models.ModuleProcessBinding{ProductID: 0, ModuleElementID: mod.ID, ArchProcessID: archProc.ID, BindingSource: models.BindingSourceManual})
	db.Create(&models.ModuleService{ProductID: 0, ModuleElementID: models.UintPtr(mod.ID), ServiceName: "dophi.order.OrderService"})

	userID := uint(200)
	agt := models.Agent{Name: "agt-persist", Endpoint: agentSrv.URL, Scope: models.ScopeShared, Status: models.AgentStatusOnline, CreatedBy: userID}
	db.Create(&agt)
	proc := models.Process{
		AgentID: agt.ID, ArchProcessID: archProc.ID, EffectiveListenPort: 19101,
		ProbeDesiredState: models.ProbeDesiredStateArmed, ProbeStatus: models.ProbeStatusReady, CreatedBy: userID,
	}
	db.Create(&proc)

	snapBytes, _ := json.Marshal([]models.ProcessSnapshotItem{{
		ProcessID: proc.ID, ArchProcessID: archProc.ID, Code: archProc.Code, Name: archProc.Name, ModuleIDs: []uint64{uint64(mod.ID)}, ListenPort: 19101,
	}})
	sess := models.RecordingSession{
		SessionNo: "SESS_PERSIST", Name: "脏串清洗验证", Scope: models.ScopeShared, OwnerID: userID, Status: models.SessionStatusCompleted,
		TargetProcessIDs: datatypes.JSON([]byte("[]")), LeasedAgentIDs: datatypes.JSON([]byte("[]")),
		ProcessSnapshots: datatypes.JSON(snapBytes), EndpointSnapshots: datatypes.JSON([]byte("[]")),
		CSGSnapshots: datatypes.JSON([]byte("[]")), ProcessDiagnostics: datatypes.JSON([]byte("[]")),
		NoiseExcludeRules: datatypes.JSON([]byte("[]")), CreatedBy: userID,
	}
	if err := db.Create(&sess).Error; err != nil {
		t.Fatalf("create session failed: %v", err)
	}

	now := time.Now().UTC()
	_, _ = (&models.PartitionManager{}).EnsureDailyPartition(db, now)
	var trace1 [16]byte
	basePl := marshalOrderRspPayload(t, reg, "ORD-1", "100")
	baseRsp := buildRspPacketWithAllTiming(1001, 0, trace1, 1, 2, 3, 4, basePl)
	rec := models.RpcRecord{
		CreatedAt: now, SessionID: sess.ID, SeqNo: 1, AgentID: agt.ID, ProcessID: proc.ID,
		Direction: models.RpcDirIngress, ExchangeType: models.ExchangeUnary,
		SNO: 1001, ServiceName: "dophi.order.OrderService", Operation: "CreateOrder",
		ReqCapturedAtNs: now.UnixNano(), RawReqPacket: []byte("REQ1"), RawRspPacket: baseRsp,
		IsReplayable: true, HeadersJSON: datatypes.JSON(`{}`), PayloadJSON: datatypes.JSON(`{}`),
	}
	db.Create(&rec)

	sched := NewReplayScheduler(db, reg)

	// 1. 构造携带 \x00 的 Agent 返回（模拟旧版本 Agent），验证服务端清洗后可成功落库 COMPLETED
	agentResp = agentproto.ReplayTaskResultResp{
		TaskID: 1,
		Status: models.ReplayResultMockMiss,
		Items: []agentproto.ReplayItemDetail{{
			RecordID:     rec.ID,
			SeqNo:        1,
			Status:       models.ReplayResultMockMiss,
			ActualRspHex: hex.EncodeToString(baseRsp),
			LatencyUs:    120,
			ErrorMessage: "miss\x00tail",
			MockTrace: []agentproto.MockTraceEvent{{
				RecordID:    rec.ID,
				ServiceName: "SyncControlService-SCMA_MAIN_M\x0027:50.03429216",
				Operation:   "SCQueueActionA\x00clofData.cpp:1054",
				HitKind:     "MISS",
				IsMiss:      true,
				TimestampNs: 1797312168123456789,
			}},
		}},
		MockEvents: []agentproto.MockTraceEvent{{
			RecordID:    rec.ID,
			ServiceName: "SyncControlService-SCMA_MAIN_M\x0027:50.03429216",
			Operation:   "SCQueueActionA\x00clofData.cpp:1054",
			HitKind:     "MISS",
			IsMiss:      true,
			TimestampNs: 1797312168123456789,
		}},
		ObservedEgressCalls: []agentproto.ObservedEgressCall{{
			ServiceName: "SyncControlService-SCMA_MAIN_M\x0027:50.03429216",
			Operation:   "SCQueueActionA\x00clofData.cpp:1054",
			DstAddr:     "10.29.92.80:17239",
			CallCount:   1,
			MatchStatus: "MOCK_MISS",
		}},
	}

	task1, err := sched.CreateAndExecuteTask(context.Background(), CreateReplayTaskReq{
		Name: "NUL清洗落库测试", SessionID: sess.ID, SourceProcessID: proc.ID, TargetProcessID: proc.ID,
		SelectedRecordIDs: []uint64{rec.ID}, TimeoutMs: 3000,
	}, userID, false)
	if err != nil {
		t.Fatalf("CreateAndExecuteTask failed: %v", err)
	}

	var doneTask1 models.ReplayTask
	for i := 0; i < 40; i++ {
		time.Sleep(50 * time.Millisecond)
		_ = db.First(&doneTask1, task1.ID).Error
		if doneTask1.LifecycleState == "COMPLETED" || doneTask1.LifecycleState == "FAILED" {
			break
		}
	}
	if doneTask1.LifecycleState != "COMPLETED" {
		t.Fatalf("expected COMPLETED after sanitizing NUL result, got %s (err=%s)", doneTask1.LifecycleState, doneTask1.ErrorMessage)
	}
	if strings.Contains(string(doneTask1.MockEvents), `\u0000`) || strings.Contains(string(doneTask1.ObservedEgressCalls), `\u0000`) {
		t.Fatalf("persisted JSONB still contains \\u0000: events=%s calls=%s", string(doneTask1.MockEvents), string(doneTask1.ObservedEgressCalls))
	}

	// 2. 注入 COMPLETED 更新 DB 错误：任务必须收敛为 FAILED 且发送 FAILED SSE 广播，绝不滞留 INJECTING
	var failInjected atomic.Bool
	failInjected.Store(true)
	const cbName = "test:inject_completed_update_err"
	_ = db.Callback().Update().Before("gorm:update").Register(cbName, func(tx *gorm.DB) {
		if !failInjected.Load() || tx.Statement == nil || tx.Statement.Table != (models.ReplayTask{}).TableName() {
			return
		}
		if dest, ok := tx.Statement.Dest.(map[string]interface{}); ok {
			if st, _ := dest["lifecycle_state"].(string); st == "COMPLETED" {
				_ = tx.AddError(errors.New("injected jsonb write error"))
			}
		}
	})
	defer func() { _ = db.Callback().Update().Remove(cbName) }()

	task2, err := sched.CreateAndExecuteTask(context.Background(), CreateReplayTaskReq{
		Name: "DB写库失败收敛测试", SessionID: sess.ID, SourceProcessID: proc.ID, TargetProcessID: proc.ID,
		SelectedRecordIDs: []uint64{rec.ID}, TimeoutMs: 3000,
	}, userID, false)
	if err != nil {
		t.Fatalf("CreateAndExecuteTask task2 failed: %v", err)
	}

	var doneTask2 models.ReplayTask
	for i := 0; i < 40; i++ {
		time.Sleep(50 * time.Millisecond)
		_ = db.First(&doneTask2, task2.ID).Error
		if doneTask2.LifecycleState == "FAILED" || doneTask2.LifecycleState == "COMPLETED" {
			break
		}
	}
	failInjected.Store(false)
	if doneTask2.LifecycleState != "FAILED" || doneTask2.ResultStatus != models.ReplayResultError {
		t.Fatalf("expected FAILED/ERROR on injected DB write failure, got %s/%s", doneTask2.LifecycleState, doneTask2.ResultStatus)
	}
	if !strings.Contains(doneTask2.ErrorMessage, "injected jsonb write error") {
		t.Fatalf("expected error_message to carry DB error, got %q", doneTask2.ErrorMessage)
	}

	gotFailedSSE := false
	drainDeadline := time.After(500 * time.Millisecond)
drainSSE:
	for {
		select {
		case evt := <-sseCh:
			if evt.Event == "replay.completed" && evt.TaskID == task2.ID {
				if m, ok := evt.Data.(map[string]any); ok {
					if st, _ := m["lifecycle_state"].(string); st == "FAILED" {
						gotFailedSSE = true
					}
				}
			}
		case <-drainDeadline:
			break drainSSE
		}
	}
	if !gotFailedSSE {
		t.Fatalf("expected replay.completed(FAILED) SSE broadcast for task %d", task2.ID)
	}

	// 3. ReconcileStaleTasks：超时滞留任务被收敛为 FAILED，活跃未超时任务保持 INJECTING
	staleTask := models.ReplayTask{
		TaskNo: "REP_STALE_01", Name: "超时滞留任务", OwnerID: userID, SessionID: &sess.ID,
		ArchProcessID: archProc.ID, AgentID: agt.ID, TimeoutMs: 5000, LifecycleState: "INJECTING",
	}
	activeTask := models.ReplayTask{
		TaskNo: "REP_ACTIVE_01", Name: "活跃任务", OwnerID: userID, SessionID: &sess.ID,
		ArchProcessID: archProc.ID, AgentID: agt.ID, TimeoutMs: 30000, LifecycleState: "INJECTING",
	}
	db.Create(&staleTask)
	db.Create(&activeTask)
	db.Model(&models.ReplayTask{}).Where("id = ?", staleTask.ID).UpdateColumn("updated_at", time.Now().Add(-2*time.Minute))

	reconciled, err := sched.ReconcileStaleTasks(context.Background())
	if err != nil {
		t.Fatalf("ReconcileStaleTasks failed: %v", err)
	}
	if reconciled != 1 {
		t.Fatalf("expected 1 reconciled task, got %d", reconciled)
	}
	var reloadedStale, reloadedActive models.ReplayTask
	db.First(&reloadedStale, staleTask.ID)
	db.First(&reloadedActive, activeTask.ID)
	if reloadedStale.LifecycleState != "FAILED" || reloadedStale.FinishedAt == nil {
		t.Fatalf("expected stale task FAILED with finished_at, got %s %v", reloadedStale.LifecycleState, reloadedStale.FinishedAt)
	}
	if reloadedActive.LifecycleState != "INJECTING" {
		t.Fatalf("expected active task kept INJECTING, got %s", reloadedActive.LifecycleState)
	}
}

package diff

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"code-contract/internal/server/decoder"
	"code-contract/internal/server/hub"
	"code-contract/internal/testutil"
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"code-contract/pkg/crosrpc"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func orderDescriptor(t *testing.T) []byte {
	t.Helper()
	fds := &descriptorpb.FileDescriptorSet{
		File: []*descriptorpb.FileDescriptorProto{
			{
				Name:    proto.String("order.proto"),
				Package: proto.String("dophi.order"),
				Syntax:  proto.String("proto3"),
				MessageType: []*descriptorpb.DescriptorProto{
					{
						Name: proto.String("OrderReq"),
						Field: []*descriptorpb.FieldDescriptorProto{
							{Name: proto.String("order_id"), Number: proto.Int32(1), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum()},
						},
					},
					{
						Name: proto.String("OrderRsp"),
						Field: []*descriptorpb.FieldDescriptorProto{
							{Name: proto.String("order_id"), Number: proto.Int32(1), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum()},
							{Name: proto.String("trace_ts"), Number: proto.Int32(2), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum()},
						},
					},
				},
				Service: []*descriptorpb.ServiceDescriptorProto{
					{
						Name: proto.String("OrderService"),
						Method: []*descriptorpb.MethodDescriptorProto{
							{
								Name:       proto.String("CreateOrder"),
								InputType:  proto.String(".dophi.order.OrderReq"),
								OutputType: proto.String(".dophi.order.OrderRsp"),
							},
						},
					},
				},
			},
		},
	}
	rawFDS, err := proto.Marshal(fds)
	if err != nil {
		t.Fatalf("marshal fds failed: %v", err)
	}
	return rawFDS
}

func buildOrderProtoDecoder(t *testing.T, db *gorm.DB, productID uint) *decoder.Registry {
	t.Helper()
	rawFDS := orderDescriptor(t)
	ver := testutil.PublishDefaultVersion(t, db, productID, "fp-order")
	if err := models.WithPool(db, productID, ver.ID, func(tx *gorm.DB) error {
		r, err := decoder.NewRegistry(tx)
		if err != nil {
			return err
		}
		_, _, _, err = r.UploadSchema(decoder.UploadSchemaInput{
			ProductID:    productID,
			Name:         "order_v1_adr31",
			FileName:     "order.pb",
			RawBytes:     rawFDS,
			AutoActivate: true,
			SourceType:   "GIT_SYNC",
		})
		return err
	}); err != nil {
		t.Fatalf("UploadSchema failed: %v", err)
	}
	reg, err := decoder.NewRegistry(db)
	if err != nil {
		t.Fatalf("decoder.NewRegistry failed: %v", err)
	}
	if err := reg.ReloadProduct(productID); err != nil {
		t.Fatalf("ReloadProduct failed: %v", err)
	}
	return reg
}

func marshalOrderReqPayload(t *testing.T, reg *decoder.Registry, productID uint, orderID string) []byte {
	t.Helper()
	op := reg.LookupOperationForProduct(productID, "dophi.order.OrderService", "CreateOrder")
	if op == nil || op.ReqDesc == nil {
		t.Fatalf("OrderService.CreateOrder request descriptor missing for product %d", productID)
	}
	msg := dynamicpb.NewMessage(op.ReqDesc)
	msg.Set(op.ReqDesc.Fields().ByName("order_id"), protoreflect.ValueOfString(orderID))
	b, err := proto.Marshal(msg)
	if err != nil {
		t.Fatalf("marshal dynamicpb req failed: %v", err)
	}
	return b
}

func marshalOrderRspPayload(t *testing.T, reg *decoder.Registry, productID uint, orderID, traceTs string) []byte {
	t.Helper()
	op := reg.LookupOperationForProduct(productID, "dophi.order.OrderService", "CreateOrder")
	if op == nil || op.RspDesc == nil {
		t.Fatalf("OrderService.CreateOrder descriptor missing for product %d", productID)
	}
	msg := dynamicpb.NewMessage(op.RspDesc)
	msg.Set(op.RspDesc.Fields().ByName("order_id"), protoreflect.ValueOfString(orderID))
	msg.Set(op.RspDesc.Fields().ByName("trace_ts"), protoreflect.ValueOfString(traceTs))
	b, err := proto.Marshal(msg)
	if err != nil {
		t.Fatalf("marshal dynamicpb failed: %v", err)
	}
	return b
}

func TestReplayScheduler_FailClosed_Rediff_CancelGuard_AndSSE_ADR31(t *testing.T) {
	db := setupIsolatedDiffDB(t)
	tree, _ := testutil.SeedDefaultPool(t, db, "ADR31")
	pid := tree.Product.ID
	reg := buildOrderProtoDecoder(t, db, pid)

	// 注册独立 hub SSE 订阅验证回放 SSE 事件推流
	sseBroker := hub.NewSSEBroker()
	hub.SetGlobalSSEBroker(sseBroker)
	subID, sseCh := sseBroker.SubscribeForUserAndProduct(100, pid)
	defer sseBroker.Unsubscribe(subID)

	var agentResp agentproto.ReplayTaskResultResp
	sent := make(chan []uint64, 1)
	var executeStatus int = http.StatusOK
	var executeBody map[string]any
	agentSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/agent/v1/replays/execute":
			if executeStatus != http.StatusOK {
				w.WriteHeader(executeStatus)
				_ = json.NewEncoder(w).Encode(executeBody)
				return
			}
			var req agentproto.ExecuteReplayReq
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
				w.WriteHeader(400)
				return
			}
			var ids []uint64
			for _, it := range req.IngressItems {
				ids = append(ids, it.RecordID)
			}
			sent <- ids
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "ARMED"})
		case r.Method == http.MethodGet && r.URL.Path[:17] == "/agent/v1/replays":
			_ = json.NewEncoder(w).Encode(agentResp)
		case r.Method == http.MethodPost && r.URL.Path[:17] == "/agent/v1/replays":
			_ = json.NewEncoder(w).Encode(map[string]any{"cancelled": true})
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer agentSrv.Close()

	// 基础建模数据
	pgrp := models.ArchProcessGroup{ProductID: pid, Code: "PG_ADR31", Name: "ADR31组"}
	db.Create(&pgrp)
	archProc := models.ArchProcess{ProductID: pid, GroupID: models.Uint64Ptr(pgrp.ID), Code: "ARCH_ADR31", Name: "订单进程", DefaultListenPort: 19001}
	db.Create(&archProc)
	mod := tree.Module
	_, _ = models.EnsureArchProfile(db, pid, mod, 100)
	db.Create(&models.ModuleProcessBinding{ProductID: pid, ModuleElementID: mod.ID, ArchProcessID: archProc.ID, BindingSource: models.BindingSourceManual})
	db.Create(&models.ModuleService{ProductID: pid, ModuleElementID: models.UintPtr(mod.ID), ServiceName: "dophi.order.OrderService"})

	userA := uint(100)
	agt := models.Agent{
		ProductID: pid,
		Name:      "agt-adr31",
		Endpoint:  agentSrv.URL,
		Scope:     models.ScopeShared,
		Status:    models.AgentStatusOnline,
		CreatedBy: userA,
	}
	db.Create(&agt)
	proc := models.Process{
		AgentID:             agt.ID,
		ArchProcessID:       archProc.ID,
		EffectiveListenPort: 19001,
		ProbeDesiredState:   models.ProbeDesiredStateArmed,
		ProbeStatus:         models.ProbeStatusReady,
		CreatedBy:           userA,
	}
	db.Create(&proc)

	snapBytes, _ := json.Marshal([]models.ProcessSnapshotItem{{
		ProcessID: proc.ID, ArchProcessID: archProc.ID, Code: archProc.Code, Name: archProc.Name, ModuleIDs: []uint64{uint64(mod.ID)}, ListenPort: 19001,
	}})
	sess := models.RecordingSession{
		ProductID:          pid,
		SessionNo:          "SESS_ADR31",
		Name:               "ADR31 测试录制",
		Scope:              models.ScopeShared,
		OwnerID:            userA,
		Status:             models.SessionStatusCompleted,
		TargetProcessIDs:   datatypes.JSON([]byte("[]")),
		LeasedAgentIDs:     datatypes.JSON([]byte("[]")),
		ProcessSnapshots:   datatypes.JSON(snapBytes),
		EndpointSnapshots:  datatypes.JSON([]byte("[]")),
		CSGSnapshots:       datatypes.JSON([]byte("[]")),
		ProcessDiagnostics: datatypes.JSON([]byte("[]")),
		NoiseExcludeRules:  datatypes.JSON([]byte("[]")),
		CreatedBy:          userA,
	}
	if err := db.Create(&sess).Error; err != nil {
		t.Fatalf("create recording session failed: %v", err)
	}

	now := time.Now().UTC()
	_, _ = (&models.PartitionManager{}).EnsureDailyPartition(db, now)

	var trace1 [16]byte
	reqPl1 := marshalOrderReqPayload(t, reg, pid, "ORD-1")
	reqPl2 := marshalOrderReqPayload(t, reg, pid, "ORD-2")
	reqPl3 := marshalOrderReqPayload(t, reg, pid, "ORD-3")
	basePl := marshalOrderRspPayload(t, reg, pid, "ORD-1", "100")
	mutPl := marshalOrderRspPayload(t, reg, pid, "ORD-1", "999")
	baseRsp := buildRspPacketWithAllTiming(1001, 0, trace1, 1, 2, 3, 4, basePl)
	mutRsp := buildRspPacketWithAllTiming(1001, 0, trace1, 1, 2, 3, 4, mutPl)

	recPass := models.RpcRecord{
		CreatedAt: now, ProductID: pid, SessionID: sess.ID, SeqNo: 1, AgentID: agt.ID, ProcessID: proc.ID,
		Direction: models.RpcDirIngress, ExchangeType: models.ExchangeUnary,
		SNO: 1001, ServiceName: "dophi.order.OrderService", Operation: "CreateOrder",
		ReqCapturedAtNs: now.UnixNano(),
		RawReqPacket:    buildValidReqFrameForDiffTest(t, "dophi.order.OrderService", "CreateOrder", reqPl1, crosrpc.ReqTypeSync, 1001),
		RawRspPacket:    baseRsp,
		IsReplayable:    true, HeadersJSON: datatypes.JSON(`{}`), PayloadJSON: datatypes.JSON(`{}`),
	}
	recMissHex := models.RpcRecord{
		CreatedAt: now, ProductID: pid, SessionID: sess.ID, SeqNo: 2, AgentID: agt.ID, ProcessID: proc.ID,
		Direction: models.RpcDirIngress, ExchangeType: models.ExchangeUnary,
		SNO: 1002, ServiceName: "dophi.order.OrderService", Operation: "CreateOrder",
		ReqCapturedAtNs: now.UnixNano() + 100,
		RawReqPacket:    buildValidReqFrameForDiffTest(t, "dophi.order.OrderService", "CreateOrder", reqPl2, crosrpc.ReqTypeSync, 1002),
		RawRspPacket:    baseRsp,
		IsReplayable:    true, HeadersJSON: datatypes.JSON(`{}`), PayloadJSON: datatypes.JSON(`{}`),
	}
	recOneway := models.RpcRecord{
		CreatedAt: now, ProductID: pid, SessionID: sess.ID, SeqNo: 3, AgentID: agt.ID, ProcessID: proc.ID,
		Direction: models.RpcDirIngress, ExchangeType: models.ExchangeOneway,
		SNO: 1003, ServiceName: "dophi.order.OrderService", Operation: "CreateOrder",
		ReqCapturedAtNs: now.UnixNano() + 200,
		RawReqPacket:    buildValidReqFrameForDiffTest(t, "dophi.order.OrderService", "CreateOrder", reqPl3, crosrpc.ReqTypeOneway, 1003),
		RawRspPacket:    nil,
		IsReplayable:    true, HeadersJSON: datatypes.JSON(`{}`), PayloadJSON: datatypes.JSON(`{}`),
	}
	db.Create(&recOneway)
	db.Create(&recMissHex)
	db.Create(&recPass)

	sched := NewReplayScheduler(db, reg)

	// 1. Fail-Closed: 空白 actual_rsp_hex 不得回退自比较为 PASS，必须判为 ERROR (FailedLayer=1)
	agentResp = agentproto.ReplayTaskResultResp{
		TaskID: 1,
		Status: models.ReplayResultPass,
		Items: []agentproto.ReplayItemDetail{
			{RecordID: recPass.ID, SeqNo: 1, Status: "PASS", ActualRspHex: hex.EncodeToString(mutRsp), LatencyUs: 320, MockTrace: []agentproto.MockTraceEvent{{RecordID: recPass.ID, ServiceName: "dophi.stock", Operation: "Lock", HitKind: "EXACT_HASH", SNO: "2001"}}},
			{RecordID: recMissHex.ID, SeqNo: 2, Status: "PASS", ActualRspHex: "", LatencyUs: 10},
			{RecordID: recOneway.ID, SeqNo: 3, Status: "PASS", ActualRspHex: "", LatencyUs: 5},
		},
	}

	task, err := sched.CreateAndExecuteTask(context.Background(), CreateReplayTaskReq{
		ProductID: pid, Name: "FailClosed验证", SessionID: sess.ID, SourceProcessID: proc.ID, TargetProcessID: proc.ID,
		SelectedRecordIDs: []uint64{recOneway.ID, recMissHex.ID, recPass.ID}, TimeoutMs: 3000,
	}, userA, false)
	if err != nil {
		t.Fatalf("CreateAndExecuteTask failed: %v", err)
	}

	// 反向插入并反向勾选，核对实际下发和任务存档使用同一采集顺序。
	want := []uint64{recPass.ID, recMissHex.ID, recOneway.ID}
	var saved []uint64
	if err := json.Unmarshal(task.SelectedRecordIDs, &saved); err != nil || !slices.Equal(saved, want) {
		t.Fatalf("任务顺序 %v %v", saved, err)
	}
	select {
	case got := <-sent:
		if !slices.Equal(got, want) {
			t.Fatalf("下发顺序 %v，期望 %v", got, want)
		}
	default:
		t.Fatal("未下发重放请求")
	}
	// 轮询等待 COMPLETED
	var doneTask models.ReplayTask
	for i := 0; i < 40; i++ {
		time.Sleep(50 * time.Millisecond)
		_ = db.First(&doneTask, task.ID).Error
		if doneTask.LifecycleState == "COMPLETED" {
			break
		}
	}
	if doneTask.LifecycleState != "COMPLETED" {
		t.Fatalf("expected COMPLETED, got %s", doneTask.LifecycleState)
	}
	if doneTask.ResultStatus != models.ReplayResultError {
		t.Fatalf("expected Fail-Closed ERROR overall status, got %s", doneTask.ResultStatus)
	}

	var items []models.ReplayItem
	db.Where("task_id = ?", task.ID).Order("seq_no ASC").Find(&items)
	if len(items) != 3 {
		t.Fatalf("expected 3 items, got %d", len(items))
	}
	if items[0].ResultStatus != models.ReplayResultFailed || items[0].FailedLayer != 2 || len(items[0].ActualPayload) == 0 {
		t.Fatalf("expected item[0] FAILED at layer 2 with ActualPayload decoded, got status=%s layer=%d payload=%s", items[0].ResultStatus, items[0].FailedLayer, string(items[0].ActualPayload))
	}
	if items[1].ResultStatus != models.ReplayResultError || items[1].FailedLayer != 1 || items[1].ErrorMessage == "" {
		t.Fatalf("expected item[1] empty hex Fail-Closed ERROR at layer 1, got status=%s layer=%d err=%s", items[1].ResultStatus, items[1].FailedLayer, items[1].ErrorMessage)
	}
	if items[2].ResultStatus != models.ReplayResultPass {
		t.Fatalf("expected ONEWAY item[2] PASS, got %s", items[2].ResultStatus)
	}

	// 验证 SSE 事件推流 (replay.item_done & replay.completed)
	gotItemDone, gotCompleted := 0, false
	drainDeadline := time.After(500 * time.Millisecond)
drainLoop:
	for {
		select {
		case evt := <-sseCh:
			if evt.Event == "replay.item_done" && evt.TaskID == task.ID {
				gotItemDone++
			}
			if evt.Event == "replay.completed" && evt.TaskID == task.ID {
				gotCompleted = true
			}
		case <-drainDeadline:
			break drainLoop
		}
	}
	if gotItemDone != 3 || !gotCompleted {
		t.Fatalf("expected 3 replay.item_done and 1 replay.completed SSE events, got itemDone=%d completed=%v", gotItemDone, gotCompleted)
	}

	// 2. Anti-IDOR ListItems & AgentID ListTasks & RecordID filter
	if _, _, err := sched.ListItems(context.Background(), task.ID, ReplayItemListQuery{}, 999, false); err == nil {
		t.Fatalf("expected ListItems 403 for unrelated user")
	}
	filteredItems, fTotal, err := sched.ListItems(context.Background(), task.ID, ReplayItemListQuery{RecordID: recPass.ID}, userA, false)
	if err != nil || fTotal != 1 || len(filteredItems) != 1 || filteredItems[0].ID != items[0].ID {
		t.Fatalf("expected RecordID filter to return item[0], got err=%v total=%d", err, fTotal)
	}
	listedTasks, tTotal, err := sched.ListTasks(context.Background(), ReplayTaskListQuery{AgentID: agt.ID}, userA, false)
	if err != nil || tTotal == 0 || len(listedTasks) == 0 {
		t.Fatalf("expected ListTasks AgentID filter to return tasks, got err=%v total=%d", err, tTotal)
	}

	// 3. RediffTask: 忽略 trace_ts 使 item[0] 转 PASS，但严禁洗白 item[1] ERROR
	rediffed, err := sched.RediffTask(context.Background(), task.ID, []string{"trace_ts"}, userA, false)
	if err != nil {
		t.Fatalf("RediffTask failed: %v", err)
	}
	if rediffed.ResultStatus != models.ReplayResultError {
		t.Fatalf("expected RediffTask to preserve ERROR item[1] so task stays ERROR, got %s", rediffed.ResultStatus)
	}
	var afterItems []models.ReplayItem
	if rediffed.ID == task.ID {
		t.Fatal("离线重比覆盖了原任务")
	}
	db.Where("task_id = ?", rediffed.ID).Order("seq_no ASC").Find(&afterItems)
	if afterItems[0].ResultStatus != models.ReplayResultPass {
		t.Fatalf("expected item[0] to become PASS after ignoring trace_ts, got %s", afterItems[0].ResultStatus)
	}
	if afterItems[1].ResultStatus != models.ReplayResultError {
		t.Fatalf("expected item[1] ERROR preserved after RediffTask, got %s", afterItems[1].ResultStatus)
	}

	// 4. CANCELLED 防并发覆写守卫
	cancelTask := &models.ReplayTask{
		ProductID: pid, TaskNo: "REP_CANCEL_GUARD", Name: "取消守卫测试", OwnerID: userA, SessionID: &sess.ID,
		ArchProcessID: archProc.ID, AgentID: agt.ID, LifecycleState: "CANCELLED",
	}
	db.Create(cancelTask)
	sched.markTaskFailed(cancelTask.ID, "late failure")
	var reloadedCancel models.ReplayTask
	db.First(&reloadedCancel, cancelTask.ID)
	if reloadedCancel.LifecycleState != "CANCELLED" {
		t.Fatalf("expected CANCELLED state not overwritten by markTaskFailed, got %s", reloadedCancel.LifecycleState)
	}

	// 5. 409 结构化错误透传
	executeStatus = http.StatusConflict
	executeBody = map[string]any{"code": "PROCESS_NOT_ARMED", "status": "DISARMED", "error": "探针未布防"}
	if _, err := postExecuteReplayToAgent(context.Background(), http.DefaultClient, &agt, agentproto.ExecuteReplayReq{TaskID: 99}); err == nil {
		t.Fatalf("expected 409 error from postExecuteReplayToAgent")
	} else {
		var csgErr *CSGConflictError
		if !errors.As(err, &csgErr) || csgErr.Code != "PROCESS_NOT_ARMED" {
			t.Fatalf("expected CSGConflictError(PROCESS_NOT_ARMED), got %T %v", err, err)
		}
	}
}

func TestReplayScheduler_DerivedCountsAndItemHydration_ADR31(t *testing.T) {
	db := setupIsolatedDiffDB(t)
	userA := uint(101)

	pgrp := models.ArchProcessGroup{Code: "PG_DERIVED", Name: "派生组"}
	db.Create(&pgrp)
	archProc := models.ArchProcess{GroupID: models.Uint64Ptr(pgrp.ID), Code: "ARCH_DERIVED", Name: "派生标准进程", DefaultListenPort: 19010}
	db.Create(&archProc)
	agt := models.Agent{Name: "agt-derived", Endpoint: "http://127.0.0.1:19991", Scope: models.ScopeShared, Status: models.AgentStatusOnline, CreatedBy: userA}
	db.Create(&agt)
	proc := models.Process{AgentID: agt.ID, ArchProcessID: archProc.ID, EffectiveListenPort: 19010, CreatedBy: userA}
	db.Create(&proc)

	now := time.Now().UTC()
	_, _ = (&models.PartitionManager{}).EnsureDailyPartition(db, now)

	sess := models.RecordingSession{
		SessionNo: "SESS_DERIVED", Name: "派生统计录制", Scope: models.ScopeShared, OwnerID: userA,
		Status: models.SessionStatusCompleted, TargetProcessIDs: datatypes.JSON([]byte("[]")),
		LeasedAgentIDs: datatypes.JSON([]byte("[]")), ProcessSnapshots: datatypes.JSON([]byte("[]")),
		EndpointSnapshots: datatypes.JSON([]byte("[]")), CSGSnapshots: datatypes.JSON([]byte("[]")),
		ProcessDiagnostics: datatypes.JSON([]byte("[]")), NoiseExcludeRules: datatypes.JSON([]byte("[]")), CreatedBy: userA,
	}
	db.Create(&sess)

	rec1 := models.RpcRecord{
		CreatedAt: now, SessionID: sess.ID, SeqNo: 1, AgentID: agt.ID, ProcessID: proc.ID,
		Direction: models.RpcDirIngress, ExchangeType: models.ExchangeUnary,
		SNO: 77001, ServiceName: "order.Svc", Operation: "Op1", ReqCapturedAtNs: now.UnixNano(),
		HeadersJSON: datatypes.JSON(`{}`), PayloadJSON: datatypes.JSON(`{}`),
	}
	db.Create(&rec1)

	task := models.ReplayTask{
		TaskNo: "REP_DERIVED_1", Name: "派生字段验证", TriggerSource: models.TriggerSourceManual,
		OwnerID: userA, SessionID: &sess.ID, ArchProcessID: archProc.ID, AgentID: agt.ID,
		LifecycleState: "COMPLETED", ResultStatus: models.ReplayResultError, TotalRequests: 5, PassedRequests: 1,
		SelectedRecordIDs: datatypes.JSON([]byte("[]")), ExtraIgnorePaths: datatypes.JSON([]byte("[]")),
		ObservedEgressCalls: datatypes.JSON([]byte("[]")), MockEvents: datatypes.JSON([]byte("[]")),
	}
	db.Create(&task)

	rID := rec1.ID
	seedItems := []models.ReplayItem{
		{TaskID: task.ID, RecordID: &rID, SeqNo: 1, ServiceName: "order.Svc", Operation: "Op1", ResultStatus: models.ReplayResultPass, LatencyUs: 100, ActualStatus: 0, BaselineStatus: 0, FailedLayer: 0},
		{TaskID: task.ID, RecordID: &rID, SeqNo: 2, ServiceName: "order.Svc", Operation: "Op1", ResultStatus: models.ReplayResultFailed, LatencyUs: 120, ActualStatus: 500, BaselineStatus: 0, FailedLayer: 1},
		{TaskID: task.ID, RecordID: &rID, SeqNo: 3, ServiceName: "order.Svc", Operation: "Op1", ResultStatus: models.ReplayResultMockMiss, LatencyUs: 200, ActualStatus: 0, BaselineStatus: 0, FailedLayer: 1},
		{TaskID: task.ID, RecordID: &rID, SeqNo: 4, ServiceName: "order.Svc", Operation: "Op1", ResultStatus: models.ReplayResultTimeout, LatencyUs: 3000, ActualStatus: 0, BaselineStatus: 0, FailedLayer: 1},
		{TaskID: task.ID, RecordID: &rID, SeqNo: 5, ServiceName: "order.Svc", Operation: "Op1", ResultStatus: models.ReplayResultError, LatencyUs: 10, ActualStatus: 0, BaselineStatus: 0, FailedLayer: 1},
	}
	for i := range seedItems {
		db.Create(&seedItems[i])
	}

	sched := NewReplayScheduler(db, nil)
	gotTask, err := sched.GetTask(context.Background(), task.ID, userA, false)
	if err != nil {
		t.Fatalf("GetTask failed: %v", err)
	}
	if gotTask.FailedRequests != 1 || gotTask.MockMissRequests != 1 || gotTask.TimeoutRequests != 1 || gotTask.ErrorRequests != 1 {
		t.Fatalf("expected derived counts (1,1,1,1), got (%d,%d,%d,%d)", gotTask.FailedRequests, gotTask.MockMissRequests, gotTask.TimeoutRequests, gotTask.ErrorRequests)
	}

	gotTasks, _, err := sched.ListTasks(context.Background(), ReplayTaskListQuery{AgentID: agt.ID}, userA, false)
	if err != nil || len(gotTasks) != 1 || gotTasks[0].TimeoutRequests != 1 || gotTasks[0].FailedRequests != 1 {
		t.Fatalf("expected ListTasks derived counts hydrated, got err=%v tasks=%+v", err, gotTasks)
	}

	items, total, err := sched.ListItems(context.Background(), task.ID, ReplayItemListQuery{}, userA, false)
	if err != nil || total != 5 || len(items) != 5 {
		t.Fatalf("ListItems failed: err=%v total=%d", err, total)
	}
	if items[0].SNO != "77001" || !items[0].HeaderDiffPassed || items[0].ActualStatusCode != 0 {
		t.Fatalf("expected item[0] hydrated SNO=77001 & HeaderDiffPassed=true, got %+v", items[0])
	}
	if items[1].HeaderDiffPassed || items[1].ActualStatusCode != 500 || items[1].BaselineStatusCode != 0 {
		t.Fatalf("expected item[1] hydrated HeaderDiffPassed=false & ActualStatusCode=500, got %+v", items[1])
	}

	singleItem, err := sched.GetItem(context.Background(), task.ID, items[1].ID, userA, false)
	if err != nil || singleItem.SNO != "77001" || singleItem.HeaderDiffPassed || singleItem.ActualStatusCode != 500 {
		t.Fatalf("expected GetItem hydrated fields, got err=%v item=%+v", err, singleItem)
	}

	// 验证 ListTasks 与 ListItems 的 search 模糊检索
	hitTasks, hitTotal, err := sched.ListTasks(context.Background(), ReplayTaskListQuery{AgentID: agt.ID, Search: "rep_derived"}, userA, false)
	if err != nil || hitTotal != 1 || len(hitTasks) != 1 {
		t.Fatalf("ListTasks search 命中异常: err=%v total=%d", err, hitTotal)
	}
	missTasks, missTotal, err := sched.ListTasks(context.Background(), ReplayTaskListQuery{AgentID: agt.ID, Search: "non-existent-task"}, userA, false)
	if err != nil || missTotal != 0 || len(missTasks) != 0 {
		t.Fatalf("ListTasks search 未命中应返回 0: err=%v total=%d", err, missTotal)
	}

	hitItems, hitItemTotal, err := sched.ListItems(context.Background(), task.ID, ReplayItemListQuery{Search: "op1"}, userA, false)
	if err != nil || hitItemTotal != 5 || len(hitItems) != 5 {
		t.Fatalf("ListItems search 命中异常: err=%v total=%d", err, hitItemTotal)
	}
	missItems, missItemTotal, err := sched.ListItems(context.Background(), task.ID, ReplayItemListQuery{Search: "NoSuchOp"}, userA, false)
	if err != nil || missItemTotal != 0 || len(missItems) != 0 {
		t.Fatalf("ListItems search 未命中应返回 0: err=%v total=%d", err, missItemTotal)
	}
}

func TestReplayScheduler_ListItems_ProtoServiceExpansion_ADR34(t *testing.T) {
	db := setupIsolatedDiffDB(t)
	userA := uint(201)

	if err := db.Create(&models.ModuleService{
		ServiceName:      "PaySvc-WeChat",
		ProtoServiceName: "demo.pay.v1.PayService",
		Source:           models.ServiceSourceCSGDiscovered,
		DiffIgnorePaths:  datatypes.JSON("[]"),
	}).Error; err != nil {
		t.Fatalf("create module service: %v", err)
	}

	pgrp := models.ArchProcessGroup{Code: "PG_DIFF_EXP", Name: "重放展开组"}
	_ = db.Create(&pgrp).Error
	archProc := models.ArchProcess{GroupID: models.Uint64Ptr(pgrp.ID), Code: "ARCH_DIFF_EXP", Name: "重放展开进程", DefaultListenPort: 19019}
	_ = db.Create(&archProc).Error
	agt := models.Agent{Name: "agt-diff-exp", Endpoint: "http://127.0.0.1:19999", Scope: models.ScopeShared, Status: models.AgentStatusOnline, CreatedBy: userA}
	_ = db.Create(&agt).Error

	task := models.ReplayTask{
		TaskNo: "REP_EXP_01", Name: "ADR34 展开过滤验证", TriggerSource: models.TriggerSourceManual,
		OwnerID: userA, ArchProcessID: archProc.ID, AgentID: agt.ID,
		LifecycleState: "COMPLETED", ResultStatus: models.ReplayResultPass, TotalRequests: 1, PassedRequests: 1,
		SelectedRecordIDs: datatypes.JSON("[]"), ExtraIgnorePaths: datatypes.JSON("[]"),
		ObservedEgressCalls: datatypes.JSON("[]"), MockEvents: datatypes.JSON("[]"),
	}
	_ = db.Create(&task).Error
	_ = db.Create(&models.ReplayItem{
		TaskID: task.ID, SeqNo: 1, ServiceName: "PaySvc-WeChat", Operation: "Pay", ResultStatus: models.ReplayResultPass,
	}).Error

	sched := NewReplayScheduler(db, nil)
	items, total, err := sched.ListItems(context.Background(), task.ID, ReplayItemListQuery{ServiceName: "demo.pay.v1.PayService"}, userA, false)
	if err != nil || total != 1 || len(items) != 1 || items[0].ServiceName != "PaySvc-WeChat" {
		t.Fatalf("ListItems 按 .pb 服务名展开期望命中 PaySvc-WeChat，实际 err=%v total=%d items=%+v", err, total, items)
	}
}

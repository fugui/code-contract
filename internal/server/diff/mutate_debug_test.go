package diff

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"code-contract/internal/server/decoder"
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

func buildValidReqFrameForDiffTest(t *testing.T, svcName, opName string, reqPayload []byte, reqType uint8, sno uint64) []byte {
	t.Helper()
	var reqHead [crosrpc.ReqHeadMinLen]byte
	reqHead[0] = 0
	reqHead[1] = 1
	reqHead[2] = 0
	reqHead[3] = byte(crosrpc.ReqHeadMinLen)
	copy(reqHead[8:72], svcName)
	copy(reqHead[72:136], opName)
	reqHead[136] = reqType

	headLen := uint16(crosrpc.ReqHeadMinLen)
	totalLen := uint32(headLen) + uint32(len(reqPayload))
	var comm [crosrpc.CommHeadLen]byte
	copy(comm[:7], crosrpc.MagicPrefix)
	comm[7] = crosrpc.TransportTCP
	comm[8] = byte(sno >> 56)
	comm[9] = byte(sno >> 48)
	comm[10] = byte(sno >> 40)
	comm[11] = byte(sno >> 32)
	comm[12] = byte(sno >> 24)
	comm[13] = byte(sno >> 16)
	comm[14] = byte(sno >> 8)
	comm[15] = byte(sno)
	comm[16] = byte(totalLen >> 24)
	comm[17] = byte(totalLen >> 16)
	comm[18] = byte(totalLen >> 8)
	comm[19] = byte(totalLen)
	comm[20] = byte(headLen >> 8)
	comm[21] = byte(headLen)
	comm[22] = crosrpc.MsgTypeReq
	comm[23] = 1

	out := make([]byte, 0, len(comm)+len(reqHead)+len(reqPayload))
	out = append(out, comm[:]...)
	out = append(out, reqHead[:]...)
	out = append(out, reqPayload...)
	return out
}

func buildValidRspFrameForDiffTest(t *testing.T, rspPayload []byte, statusCode uint32, sno uint64) []byte {
	t.Helper()
	headLen := uint16(crosrpc.RspHeadMinLen)
	var rspHead [crosrpc.RspHeadMinLen]byte
	rspHead[0] = 0
	rspHead[1] = 1
	rspHead[2] = 0
	rspHead[3] = byte(crosrpc.RspHeadMinLen)
	rspHead[4] = byte(statusCode >> 24)
	rspHead[5] = byte(statusCode >> 16)
	rspHead[6] = byte(statusCode >> 8)
	rspHead[7] = byte(statusCode)

	totalLen := uint32(headLen) + uint32(len(rspPayload))
	var comm [crosrpc.CommHeadLen]byte
	copy(comm[:7], crosrpc.MagicPrefix)
	comm[7] = crosrpc.TransportTCP
	comm[15] = byte(sno)
	comm[16] = byte(totalLen >> 24)
	comm[17] = byte(totalLen >> 16)
	comm[18] = byte(totalLen >> 8)
	comm[19] = byte(totalLen)
	comm[20] = byte(headLen >> 8)
	comm[21] = byte(headLen)
	comm[22] = crosrpc.MsgTypeRsp
	comm[23] = 1

	out := make([]byte, 0, len(comm)+len(rspHead)+len(rspPayload))
	out = append(out, comm[:]...)
	out = append(out, rspHead[:]...)
	out = append(out, rspPayload...)
	return out
}

func TestComputeMutationReqFingerprint_Deterministic(t *testing.T) {
	payload := []byte("req-payload-1")
	m1 := []agentproto.MockRuleDownstream{
		{DstTag: "svcB", ReqPacket: []byte("b")},
		{DstTag: "svcA", ReqPacket: []byte("a"), RspPackets: [][]byte{[]byte("r1")}},
	}
	m2 := []agentproto.MockRuleDownstream{
		{DstTag: "svcA", ReqPacket: []byte("a"), RspPackets: [][]byte{[]byte("r1")}},
		{DstTag: "svcB", ReqPacket: []byte("b")},
	}
	fp1 := ComputeMutationReqFingerprint(payload, m1)
	fp2 := ComputeMutationReqFingerprint(payload, m2)
	if fp1 == "" || fp1 != fp2 {
		t.Fatalf("expected identical deterministic fingerprint across reordered slices, got fp1=%q fp2=%q", fp1, fp2)
	}
	fpDiff := ComputeMutationReqFingerprint([]byte("req-payload-2"), m1)
	if fpDiff == fp1 {
		t.Fatalf("expected different payload to produce different fingerprint")
	}
}

func buildOrderProtoDecoderForProduct(t *testing.T, db *gorm.DB, productID uint) (*decoder.Registry, *decoder.CompiledOperation) {
	t.Helper()
	fds := &descriptorpb.FileDescriptorSet{
		File: []*descriptorpb.FileDescriptorProto{
			{
				Name:    proto.String("order_md.proto"),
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
	ver := testutil.PublishDefaultVersion(t, db, productID, "fp-md-v1")
	if err := models.WithPool(db, productID, ver.ID, func(tx *gorm.DB) error {
		r, err := decoder.NewRegistry(tx)
		if err != nil {
			return err
		}
		_, _, _, err = r.UploadSchema(decoder.UploadSchemaInput{
			ProductID:    productID,
			Name:         "order_v1_adr39_md",
			FileName:     "order_md.pb",
			RawBytes:     rawFDS,
			AutoActivate: true,
			SourceType:   "GIT_SYNC",
		})
		return err
	}); err != nil {
		t.Fatalf("UploadSchema for product failed: %v", err)
	}
	reg, err := decoder.NewRegistry(db)
	if err != nil {
		t.Fatalf("decoder.NewRegistry failed: %v", err)
	}
	if err := reg.ReloadProduct(productID); err != nil {
		t.Fatalf("ReloadProduct failed: %v", err)
	}
	op := reg.LookupOperationForProduct(productID, "dophi.order.OrderService", "CreateOrder")
	if op == nil || op.ReqDesc == nil || op.RspDesc == nil {
		t.Fatalf("missing OrderService.CreateOrder for product %d", productID)
	}
	return reg, op
}

func TestMutateDebug_PassEvenWhenResponseDiffers_ZeroEgressLeak_AndGuards(t *testing.T) {
	db := setupIsolatedDiffDB(t)
	prod := models.PlatformArchElement{Identifier: "PROD_MD", NameCn: "产品", NameEn: "PROD_MD", Type: models.ArchElemTypeProduct}
	db.Create(&prod)
	reg, op := buildOrderProtoDecoderForProduct(t, db, prod.ID)

	reqMsg := dynamicpb.NewMessage(op.ReqDesc)
	reqMsg.Set(op.ReqDesc.Fields().ByName("order_id"), protoreflect.ValueOfString("ORD-SEED-1"))
	seedReqPl, _ := proto.Marshal(reqMsg)

	seedRawReq := buildValidReqFrameForDiffTest(t, "dophi.order.OrderService", "CreateOrder", seedReqPl, crosrpc.ReqTypeSync, 1001)
	seedRspMsg := dynamicpb.NewMessage(op.RspDesc)
	seedRspMsg.Set(op.RspDesc.Fields().ByName("order_id"), protoreflect.ValueOfString("ORD-SEED-1"))
	seedRspMsg.Set(op.RspDesc.Fields().ByName("trace_ts"), protoreflect.ValueOfString("100"))
	seedRspPl, _ := proto.Marshal(seedRspMsg)
	seedRawRsp := buildValidRspFrameForDiffTest(t, seedRspPl, 0, 1001)

	mutRspMsg := dynamicpb.NewMessage(op.RspDesc)
	mutRspMsg.Set(op.RspDesc.Fields().ByName("order_id"), protoreflect.ValueOfString("ORD-MUT-99"))
	mutRspMsg.Set(op.RspDesc.Fields().ByName("trace_ts"), protoreflect.ValueOfString("999"))
	mutRspPl, _ := proto.Marshal(mutRspMsg)
	mutRawRsp := buildValidRspFrameForDiffTest(t, mutRspPl, 0, 1001)

	var (
		mu            sync.Mutex
		capturedExec  *agentproto.ExecuteReplayReq
		executeStatus = http.StatusOK
		executeBody   map[string]any
		agentResult   agentproto.ReplayTaskResultResp
	)
	agentSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/agent/v1/replays/execute":
			var req agentproto.ExecuteReplayReq
			_ = json.NewDecoder(r.Body).Decode(&req)
			mu.Lock()
			capturedExec = &req
			st := executeStatus
			eb := executeBody
			mu.Unlock()
			if st != http.StatusOK {
				w.WriteHeader(st)
				_ = json.NewEncoder(w).Encode(eb)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "ARMED"})
		case r.Method == http.MethodGet:
			mu.Lock()
			res := agentResult
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(res)
		}
	}))
	defer agentSrv.Close()

	pgrp := models.ArchProcessGroup{ProductID: prod.ID, Code: "PG_MD", Name: "MD组"}
	db.Create(&pgrp)
	archProc := models.ArchProcess{ProductID: prod.ID, GroupID: models.Uint64Ptr(pgrp.ID), Code: "ARCH_MD", Name: "订单进程", DefaultListenPort: 19101}
	db.Create(&archProc)
	mod := models.PlatformArchElement{Identifier: "MOD_MD", NameCn: "模块", NameEn: "MOD_MD", Type: models.ArchElemTypeModule, ParentID: models.UintPtr(prod.ID)}
	db.Create(&mod)
	_, _ = models.EnsureArchProfile(db, prod.ID, mod, 100)
	db.Create(&models.ModuleProcessBinding{ProductID: prod.ID, ModuleElementID: mod.ID, ArchProcessID: archProc.ID, BindingSource: models.BindingSourceManual})

	ownerID := uint(100)
	otherID := uint(200)
	agt := models.Agent{
		ProductID: prod.ID,
		Name:      "agt-md",
		Endpoint:  agentSrv.URL,
		Scope:     models.ScopeShared,
		Status:    models.AgentStatusOnline,
		CreatedBy: ownerID,
	}
	db.Create(&agt)
	privAgt := models.Agent{
		ProductID: prod.ID,
		Name:      "agt-md-priv",
		Endpoint:  agentSrv.URL + "/priv",
		Scope:     models.ScopePrivate,
		OwnerID:   &otherID,
		Status:    models.AgentStatusOnline,
		CreatedBy: otherID,
	}
	db.Create(&privAgt)

	proc := models.Process{
		AgentID:             agt.ID,
		ArchProcessID:       archProc.ID,
		EffectiveListenPort: 19101,
		ProbeDesiredState:   models.ProbeDesiredStateArmed,
		ProbeStatus:         models.ProbeStatusReady,
		CreatedBy:           ownerID,
	}
	db.Create(&proc)
	privProc := models.Process{
		AgentID:             privAgt.ID,
		ArchProcessID:       archProc.ID,
		EffectiveListenPort: 19102,
		ProbeDesiredState:   models.ProbeDesiredStateArmed,
		ProbeStatus:         models.ProbeStatusReady,
		CreatedBy:           otherID,
	}
	db.Create(&privProc)

	sess := models.RecordingSession{
		ProductID:        prod.ID,
		SessionNo:        "SESS_MD_1",
		Name:             "MutateDebug Session",
		Scope:            models.ScopeShared,
		OwnerID:          ownerID,
		Status:           models.SessionStatusCompleted,
		TargetProcessIDs: datatypes.JSON([]byte("[]")),
		LeasedAgentIDs:   datatypes.JSON([]byte("[]")),
		ProcessSnapshots: datatypes.JSON([]byte("[]")),
	}
	db.Create(&sess)

	recValid := models.RpcRecord{
		ProductID:       prod.ID,
		SessionID:       sess.ID,
		ProcessID:       proc.ID,
		Direction:       models.RpcDirIngress,
		SNO:             models.U64Numeric(1001),
		ServiceName:     "dophi.order.OrderService",
		Operation:       "CreateOrder",
		ExchangeType:    models.ExchangeUnary,
		IsReplayable:    true,
		IsTruncated:     false,
		RawReqPacket:    seedRawReq,
		RawRspPacket:    seedRawRsp,
		ReqCapturedAtNs: 1000,
	}
	db.Create(&recValid)

	recTrunc := models.RpcRecord{
		ProductID:       prod.ID,
		SessionID:       sess.ID,
		ProcessID:       proc.ID,
		Direction:       models.RpcDirIngress,
		SNO:             models.U64Numeric(1002),
		ServiceName:     "dophi.order.OrderService",
		Operation:       "CreateOrder",
		ExchangeType:    models.ExchangeUnary,
		IsReplayable:    true,
		IsTruncated:     true,
		RawReqPacket:    seedRawReq,
		ReqCapturedAtNs: 2000,
	}
	db.Create(&recTrunc)

	recOneway := models.RpcRecord{
		ProductID:       prod.ID,
		SessionID:       sess.ID,
		ProcessID:       proc.ID,
		Direction:       models.RpcDirIngress,
		SNO:             models.U64Numeric(1003),
		ServiceName:     "dophi.order.OrderService",
		Operation:       "CreateOrder",
		ExchangeType:    models.ExchangeOneway,
		IsReplayable:    true,
		IsTruncated:     false,
		RawReqPacket:    buildValidReqFrameForDiffTest(t, "dophi.order.OrderService", "CreateOrder", seedReqPl, crosrpc.ReqTypeOneway, 1003),
		ReqCapturedAtNs: 3000,
	}
	db.Create(&recOneway)

	scheduler := NewReplayScheduler(db, reg)
	ctx := context.Background()

	// 1. 截断帧 -> 422 SEED_FRAME_TRUNCATED
	_, err := scheduler.MutateDebug(ctx, MutateDebugReq{
		ProductID:       prod.ID,
		SourceType:      "RECORD",
		SeedSourceID:    recTrunc.ID,
		TargetProcessID: proc.ID,
		ReqPayloadJSON:  json.RawMessage(`{"order_id":"ORD-X"}`),
	}, ownerID, false)
	var mErr *MutationValidationError
	if !errors.As(err, &mErr) || mErr.Code != ErrCodeSeedFrameTruncated {
		t.Fatalf("expected 422 %s, got %v", ErrCodeSeedFrameTruncated, err)
	}

	// 2. Oneway 帧 -> 422 ONEWAY_MUTATION_UNSUPPORTED
	_, err = scheduler.MutateDebug(ctx, MutateDebugReq{
		ProductID:       prod.ID,
		SourceType:      "RECORD",
		SeedSourceID:    recOneway.ID,
		TargetProcessID: proc.ID,
		ReqPayloadJSON:  json.RawMessage(`{"order_id":"ORD-X"}`),
	}, ownerID, false)
	if !errors.As(err, &mErr) || mErr.Code != ErrCodeOnewayUnsupported {
		t.Fatalf("expected 422 %s, got %v", ErrCodeOnewayUnsupported, err)
	}

	// 3. Anti-IDOR 私有 Agent -> 403
	_, err = scheduler.MutateDebug(ctx, MutateDebugReq{
		ProductID:       prod.ID,
		SourceType:      "RECORD",
		SeedSourceID:    recValid.ID,
		TargetProcessID: privProc.ID,
		ReqPayloadJSON:  json.RawMessage(`{"order_id":"ORD-X"}`),
	}, ownerID, false)
	if !errors.Is(err, ErrForbiddenPrivateAgent) {
		t.Fatalf("expected ErrForbiddenPrivateAgent, got %v", err)
	}

	// 4. CSG 422 CSG_DATAPLANE_MESH_UNSUPPORTED
	mu.Lock()
	executeStatus = http.StatusUnprocessableEntity
	executeBody = map[string]any{"code": "CSG_DATAPLANE_MESH_UNSUPPORTED", "error": "pure mesh"}
	mu.Unlock()
	_, err = scheduler.MutateDebug(ctx, MutateDebugReq{
		ProductID:       prod.ID,
		SourceType:      "RECORD",
		SeedSourceID:    recValid.ID,
		TargetProcessID: proc.ID,
		CSGStrategy:     string(agentproto.CSGStrategyClientInject),
		ReqPayloadJSON:  json.RawMessage(`{"order_id":"ORD-MUT-99"}`),
	}, ownerID, false)
	var meshErr *CSGMeshUnsupportedError
	if !errors.As(err, &meshErr) {
		t.Fatalf("expected CSGMeshUnsupportedError, got %v", err)
	}

	// 5. 成功试跑：新响应不同于种子响应，仍须 PASS 且保留参考 FieldDiffs、ReqFingerprint，并严禁填充 EgressMocks
	customMocks := []agentproto.MockRuleDownstream{{
		DstTag:     "stock_proc",
		ReqPacket:  []byte("mock-req"),
		RspPackets: [][]byte{[]byte("mock-rsp")},
	}}
	mu.Lock()
	executeStatus = http.StatusOK
	executeBody = nil
	agentResult = agentproto.ReplayTaskResultResp{
		Status:       models.ReplayResultPass,
		MockHitCount: 1,
		Items: []agentproto.ReplayItemDetail{{
			RecordID:     recValid.ID,
			Status:       models.ReplayResultPass,
			ActualRspHex: hex.EncodeToString(mutRawRsp),
			LatencyUs:    420,
		}},
	}
	mu.Unlock()

	resp, err := scheduler.MutateDebug(ctx, MutateDebugReq{
		ProductID:           prod.ID,
		SourceType:          "RECORD",
		SeedSourceID:        recValid.ID,
		TargetProcessID:     proc.ID,
		ReqPayloadJSON:      json.RawMessage(`{"order_id":"ORD-MUT-99"}`),
		ScopedMockOverrides: customMocks,
	}, ownerID, false)
	if err != nil {
		t.Fatalf("MutateDebug failed: %v", err)
	}
	if resp.Task.TriggerSource != models.TriggerSourceSingleDebug {
		t.Fatalf("expected TriggerSource=SINGLE_DEBUG, got %s", resp.Task.TriggerSource)
	}
	if resp.ReqFingerprint == "" {
		t.Fatalf("expected non-empty ReqFingerprint")
	}

	mu.Lock()
	execSnap := capturedExec
	mu.Unlock()
	if execSnap == nil {
		t.Fatalf("expected Agent /execute to be called")
	}
	if len(execSnap.EgressMocks) != 0 {
		t.Fatalf("expected zero global EgressMocks pollution, got %d", len(execSnap.EgressMocks))
	}
	if len(execSnap.ScopedEgressMocks[recValid.ID]) != 1 {
		t.Fatalf("expected 1 scoped mock on key %d, got %v", recValid.ID, execSnap.ScopedEgressMocks)
	}

	// 等待后台异步回收落库
	deadline := time.Now().Add(4 * time.Second)
	var doneTask models.ReplayTask
	for time.Now().Before(deadline) {
		db.First(&doneTask, resp.Task.ID)
		if doneTask.LifecycleState == "COMPLETED" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if doneTask.LifecycleState != "COMPLETED" || doneTask.ResultStatus != models.ReplayResultPass {
		t.Fatalf("expected COMPLETED+PASS, got %s/%s (err=%s)", doneTask.LifecycleState, doneTask.ResultStatus, doneTask.ErrorMessage)
	}

	var rItem models.ReplayItem
	if err := db.Where("task_id = ?", resp.Task.ID).First(&rItem).Error; err != nil {
		t.Fatalf("query replay_item failed: %v", err)
	}
	if rItem.ReqFingerprint != resp.ReqFingerprint {
		t.Fatalf("fingerprint mismatch: task=%s item=%s", resp.ReqFingerprint, rItem.ReqFingerprint)
	}
	if rItem.ResultStatus != models.ReplayResultPass {
		t.Fatalf("expected trial ReplayItem PASS even with changed response, got %s", rItem.ResultStatus)
	}
	var refDiffs []FieldDiff
	_ = json.Unmarshal(rItem.FieldDiffs, &refDiffs)
	if len(refDiffs) == 0 {
		t.Fatalf("expected non-blocking reference FieldDiffs to be populated against seed response")
	}
}

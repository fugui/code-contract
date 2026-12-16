package diff

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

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

func buildRichAssertionDecoder(t *testing.T, db *gorm.DB, productID uint) (*decoder.Registry, *decoder.CompiledOperation) {
	t.Helper()
	fds := &descriptorpb.FileDescriptorSet{
		File: []*descriptorpb.FileDescriptorProto{
			{
				Name:    proto.String("assert_rich.proto"),
				Package: proto.String("dophi.assert"),
				Syntax:  proto.String("proto3"),
				EnumType: []*descriptorpb.EnumDescriptorProto{
					{
						Name: proto.String("ErrCode"),
						Value: []*descriptorpb.EnumValueDescriptorProto{
							{Name: proto.String("ERR_OK"), Number: proto.Int32(0)},
							{Name: proto.String("ERR_REJECTED"), Number: proto.Int32(7)},
						},
					},
				},
				MessageType: []*descriptorpb.DescriptorProto{
					{
						Name: proto.String("Meta"),
						Field: []*descriptorpb.FieldDescriptorProto{
							{Name: proto.String("trace_id"), Number: proto.Int32(1), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum()},
						},
					},
					{
						Name: proto.String("RichReq"),
						Field: []*descriptorpb.FieldDescriptorProto{
							{Name: proto.String("req_id"), Number: proto.Int32(1), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum()},
						},
					},
					{
						Name: proto.String("RichRsp"),
						NestedType: []*descriptorpb.DescriptorProto{
							{
								Name:    proto.String("LabelsEntry"),
								Options: &descriptorpb.MessageOptions{MapEntry: proto.Bool(true)},
								Field: []*descriptorpb.FieldDescriptorProto{
									{Name: proto.String("key"), Number: proto.Int32(1), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum()},
									{Name: proto.String("value"), Number: proto.Int32(2), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum()},
								},
							},
						},
						Field: []*descriptorpb.FieldDescriptorProto{
							{Name: proto.String("big_id"), Number: proto.Int32(1), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_INT64.Enum()},
							{Name: proto.String("ok"), Number: proto.Int32(2), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_BOOL.Enum()},
							{Name: proto.String("err_code"), Number: proto.Int32(3), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_ENUM.Enum(), TypeName: proto.String(".dophi.assert.ErrCode")},
							{Name: proto.String("err_msg"), Number: proto.Int32(4), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum()},
							{Name: proto.String("raw_sig"), Number: proto.Int32(5), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_BYTES.Enum()},
							{Name: proto.String("tags"), Number: proto.Int32(6), Label: descriptorpb.FieldDescriptorProto_LABEL_REPEATED.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum()},
							{Name: proto.String("labels"), Number: proto.Int32(7), Label: descriptorpb.FieldDescriptorProto_LABEL_REPEATED.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(), TypeName: proto.String(".dophi.assert.RichRsp.LabelsEntry")},
							{Name: proto.String("meta"), Number: proto.Int32(8), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(), TypeName: proto.String(".dophi.assert.Meta")},
						},
					},
				},
				Service: []*descriptorpb.ServiceDescriptorProto{
					{
						Name: proto.String("AssertService"),
						Method: []*descriptorpb.MethodDescriptorProto{
							{
								Name:       proto.String("Check"),
								InputType:  proto.String(".dophi.assert.RichReq"),
								OutputType: proto.String(".dophi.assert.RichRsp"),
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
	ver := testutil.PublishDefaultVersion(t, db, productID, "fp-assert")
	if err := models.WithPool(db, productID, ver.ID, func(tx *gorm.DB) error {
		r, err := decoder.NewRegistry(tx)
		if err != nil {
			return err
		}
		_, _, _, err = r.UploadSchema(decoder.UploadSchemaInput{
			ProductID:    productID,
			Name:         "assert_rich_v1",
			FileName:     "assert_rich.pb",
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
	op := reg.LookupOperationForProduct(productID, "dophi.assert.AssertService", "Check")
	if op == nil || op.RspDesc == nil {
		t.Fatalf("missing AssertService.Check descriptor")
	}
	return reg, op
}

func TestAssertionEngine_ValidateAndEvaluateMatrix_AndRule0(t *testing.T) {
	db := setupIsolatedDiffDB(t)
	tree, _ := testutil.SeedDefaultPool(t, db, "ASRT_MATRIX")
	pid := tree.Product.ID
	reg, op := buildRichAssertionDecoder(t, db, pid)

	// 1. ValidateAssertionRules checks
	if err := ValidateAssertionRules(reg, pid, "dophi.assert.AssertService", "Check", nil); err == nil {
		t.Fatalf("expected error on empty rules")
	}
	badRules := []models.AssertionRule{
		{Target: "RSP_FIELD", Path: "non_existent", Operator: "EQ", Expected: "x"},
	}
	if err := ValidateAssertionRules(reg, pid, "dophi.assert.AssertService", "Check", badRules); err == nil {
		t.Fatalf("expected error on unknown field path")
	}
	badOpRules := []models.AssertionRule{
		{Target: "RSP_FIELD", Path: "big_id", Operator: "REGEX", Expected: ".*"},
	}
	if err := ValidateAssertionRules(reg, pid, "dophi.assert.AssertService", "Check", badOpRules); err == nil {
		t.Fatalf("expected error on disallowed REGEX for INT64")
	}
	badMsgOp := []models.AssertionRule{
		{Target: "RSP_FIELD", Path: "meta", Operator: "EQ", Expected: "{}"},
	}
	if err := ValidateAssertionRules(reg, pid, "dophi.assert.AssertService", "Check", badMsgOp); err == nil {
		t.Fatalf("expected error on disallowed EQ for MESSAGE")
	}

	validRules := []models.AssertionRule{
		{Target: "STATUS_CODE", Operator: "EQ", Expected: uint64(4001)},
		{Target: "RSP_FIELD", Path: "big_id", Operator: "EQ", Expected: "9007199254740993"},
		{Target: "RSP_FIELD", Path: "ok", Operator: "EQ", Expected: false},
		{Target: "RSP_FIELD", Path: "err_code", Operator: "IN", Expected: []any{"ERR_REJECTED", 9}},
		{Target: "RSP_FIELD", Path: "err_msg", Operator: "PREFIX", Expected: "limit"},
		{Target: "RSP_FIELD", Path: "err_msg", Operator: "REGEX", Expected: "^limit_exceeded:\\s+\\d+$"},
		{Target: "RSP_FIELD", Path: "raw_sig", Operator: "LEN_EQ", Expected: 4},
		{Target: "RSP_FIELD", Path: "tags", Operator: "CONTAINS", Expected: "quota"},
		{Target: "RSP_FIELD", Path: "labels", Operator: "LEN_GT", Expected: 0},
		{Target: "RSP_FIELD", Path: "meta", Operator: "EXISTS"},
		{Target: "RSP_FIELD", Path: "meta.trace_id", Operator: "NOT_EMPTY"},
	}
	if err := ValidateAssertionRules(reg, pid, "dophi.assert.AssertService", "Check", validRules); err != nil {
		t.Fatalf("expected validRules to validate cleanly, got %v", err)
	}

	// 2. Rule #0 fails on empty or malformed packet
	allPassed, results, errMsg := EvaluateAssertionRules(reg, pid, "dophi.assert.AssertService", "Check", nil, validRules)
	if allPassed || len(results) == 0 || results[0].Target != "SCHEMA" || results[0].RuleIndex != 0 || results[0].Passed {
		t.Fatalf("expected Rule #0 failure on nil packet, got passed=%v results=%+v err=%s", allPassed, results, errMsg)
	}

	// 3. Construct valid Protobuf response packet matching validRules
	rspMsg := dynamicpb.NewMessage(op.RspDesc)
	rspMsg.Set(op.RspDesc.Fields().ByName("big_id"), protoreflect.ValueOfInt64(9007199254740993))
	rspMsg.Set(op.RspDesc.Fields().ByName("ok"), protoreflect.ValueOfBool(false))
	rspMsg.Set(op.RspDesc.Fields().ByName("err_code"), protoreflect.ValueOfEnum(7))
	rspMsg.Set(op.RspDesc.Fields().ByName("err_msg"), protoreflect.ValueOfString("limit_exceeded: 42"))
	rspMsg.Set(op.RspDesc.Fields().ByName("raw_sig"), protoreflect.ValueOfBytes([]byte("abcd")))
	listVal := rspMsg.Mutable(op.RspDesc.Fields().ByName("tags")).List()
	listVal.Append(protoreflect.ValueOfString("quota"))
	listVal.Append(protoreflect.ValueOfString("vip"))
	mapVal := rspMsg.Mutable(op.RspDesc.Fields().ByName("labels")).Map()
	mapVal.Set(protoreflect.ValueOfString("env").MapKey(), protoreflect.ValueOfString("test"))
	metaDesc := op.RspDesc.Fields().ByName("meta").Message()
	metaMsg := dynamicpb.NewMessage(metaDesc)
	metaMsg.Set(metaDesc.Fields().ByName("trace_id"), protoreflect.ValueOfString("tr-001"))
	rspMsg.Set(op.RspDesc.Fields().ByName("meta"), protoreflect.ValueOfMessage(metaMsg))
	rspPl, _ := proto.MarshalOptions{Deterministic: true}.Marshal(rspMsg)
	rawRsp := buildValidRspFrameForDiffTest(t, rspPl, 4001, 3001)

	allPassed, results, errMsg = EvaluateAssertionRules(reg, pid, "dophi.assert.AssertService", "Check", rawRsp, validRules)
	if !allPassed {
		t.Fatalf("expected all assertions to pass, err=%s results=%+v", errMsg, results)
	}

	// 4. Failing status code rule
	failRules := append([]models.AssertionRule{}, validRules...)
	failRules[0] = models.AssertionRule{Target: "STATUS_CODE", Operator: "EQ", Expected: uint64(0)}
	allPassed, results, _ = EvaluateAssertionRules(reg, pid, "dophi.assert.AssertService", "Check", rawRsp, failRules)
	if allPassed || results[1].Passed {
		t.Fatalf("expected STATUS_CODE rule to fail, got results=%+v", results)
	}
}

func TestAssertionOnly_SuiteEval_Rediff_Warnings_AndStrictFallback(t *testing.T) {
	db := setupIsolatedDiffDB(t)
	tree, _ := testutil.SeedDefaultPool(t, db, "ASRT_SUITE")
	pid := tree.Product.ID
	reg, op := buildRichAssertionDecoder(t, db, pid)

	pgrp := models.ArchProcessGroup{ProductID: pid, Code: "PG_ASRT", Name: "AssertGroup"}
	db.Create(&pgrp)
	archProc := models.ArchProcess{ProductID: pid, GroupID: models.Uint64Ptr(pgrp.ID), Code: "ARCH_ASRT", Name: "AssertProc", DefaultListenPort: 19301}
	db.Create(&archProc)
	_, _ = models.EnsureArchProfile(db, pid, tree.Module, 1)
	db.Create(&models.ModuleProcessBinding{ProductID: pid, ModuleElementID: tree.Module.ID, ArchProcessID: archProc.ID, BindingSource: models.BindingSourceManual})

	reqMsg := dynamicpb.NewMessage(op.ReqDesc)
	reqMsg.Set(op.ReqDesc.Fields().ByName("req_id"), protoreflect.ValueOfString("REQ-1"))
	reqPl, _ := proto.Marshal(reqMsg)
	rawReq1 := buildValidReqFrameForDiffTest(t, "dophi.assert.AssertService", "Check", reqPl, crosrpc.ReqTypeSync, 1)
	rawReq2 := buildValidReqFrameForDiffTest(t, "dophi.assert.AssertService", "Check", reqPl, crosrpc.ReqTypeSync, 2)

	rspMsg := dynamicpb.NewMessage(op.RspDesc)
	rspMsg.Set(op.RspDesc.Fields().ByName("err_code"), protoreflect.ValueOfEnum(7))
	rspMsg.Set(op.RspDesc.Fields().ByName("err_msg"), protoreflect.ValueOfString("insufficient balance"))
	rspPl, _ := proto.Marshal(rspMsg)
	rawActualRsp := buildValidRspFrameForDiffTest(t, rspPl, 500, 1)

	rules1Bytes, _ := json.Marshal([]models.AssertionRule{
		{Target: "STATUS_CODE", Operator: "EQ", Expected: 500},
		{Target: "RSP_FIELD", Path: "err_msg", Operator: "CONTAINS", Expected: "insufficient"},
	})

	suite := models.GoldenSuite{
		ProductID:     pid,
		Code:          "SUITE_ASRT",
		Name:          "Assertion Suite",
		ArchProcessID: archProc.ID,
		Status:        models.GoldenSuiteStatusActive,
		ItemCount:     2,
	}
	db.Create(&suite)

	itemAssertion := models.GoldenSuiteItem{
		SuiteID:            suite.ID,
		OrderNo:            1,
		Name:               "item-assertion",
		OriginType:         models.GoldenItemOriginMutated,
		ItemStatus:         models.GoldenItemStatusActive,
		VerificationMode:   models.VerificationModeAssertionOnly,
		AssertionRulesJSON: datatypes.JSON(rules1Bytes),
		ServiceName:        "dophi.assert.AssertService",
		Operation:          "Check",
		RawReqPacket:       rawReq1,
		RawRspPacket:       []byte{},
		ScopedMocks:        datatypes.JSON([]byte("[]")),
		EgressEndpoints:    datatypes.JSON([]byte("[]")),
		CSGSnapshots:       datatypes.JSON([]byte("[]")),
		MaskRulesJSON:      datatypes.JSON([]byte("[]")),
	}
	db.Create(&itemAssertion)

	itemStrict := models.GoldenSuiteItem{
		SuiteID:            suite.ID,
		OrderNo:            2,
		Name:               "item-strict-fallback",
		OriginType:         models.GoldenItemOriginMutated,
		ItemStatus:         models.GoldenItemStatusActive,
		VerificationMode:   models.VerificationModeAssertionOnly,
		AssertionRulesJSON: datatypes.JSON(rules1Bytes),
		StrictMockMatch:    true,
		ServiceName:        "dophi.assert.AssertService",
		Operation:          "Check",
		RawReqPacket:       rawReq2,
		RawRspPacket:       []byte{},
		ScopedMocks:        datatypes.JSON([]byte("[]")),
		EgressEndpoints:    datatypes.JSON([]byte("[]")),
		CSGSnapshots:       datatypes.JSON([]byte("[]")),
		MaskRulesJSON:      datatypes.JSON([]byte("[]")),
	}
	db.Create(&itemStrict)

	var mu sync.Mutex
	var resultPayload agentproto.ReplayTaskResultResp
	agentSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost && r.URL.Path == "/agent/v1/replays/execute" {
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "ARMED"})
			return
		}
		mu.Lock()
		res := resultPayload
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(res)
	}))
	defer agentSrv.Close()

	agt := models.Agent{ProductID: pid, Name: "agt-asrt", Endpoint: agentSrv.URL, Scope: models.ScopeShared, Status: models.AgentStatusOnline, CreatedBy: 1}
	db.Create(&agt)
	proc := models.Process{AgentID: agt.ID, Agent: &agt, ArchProcessID: archProc.ID, EffectiveListenPort: 19301, ProbeDesiredState: models.ProbeDesiredStateArmed, ProbeStatus: models.ProbeStatusReady, CreatedBy: 1}
	db.Create(&proc)

	// Simulate an un-upgraded Agent returning SCOPED_SEQ_HIT for itemAssertion (warning only) & GLOBAL_FALLBACK_HIT for itemStrict (server Fail-Closed -> MOCK_MISS)
	mu.Lock()
	resultPayload = agentproto.ReplayTaskResultResp{
		Status: models.ReplayResultPass,
		Items: []agentproto.ReplayItemDetail{
			{
				RecordID:     itemAssertion.ID,
				Status:       models.ReplayResultPass,
				ActualRspHex: hex.EncodeToString(rawActualRsp),
				LatencyUs:    100,
				MockTrace: []agentproto.MockTraceEvent{{
					ServiceName: "dophi.stock.Stock",
					Operation:   "Reserve",
					Tier:        "SCOPED_SEQ_HIT",
					HitKind:     "ORDER_FALLBACK",
				}},
			},
			{
				RecordID:     itemStrict.ID,
				Status:       models.ReplayResultPass,
				ActualRspHex: hex.EncodeToString(rawActualRsp),
				LatencyUs:    110,
				MockTrace: []agentproto.MockTraceEvent{{
					ServiceName: "dophi.stock.Stock",
					Operation:   "Reserve",
					Tier:        "GLOBAL_FALLBACK_HIT",
					HitKind:     "EXACT_HASH",
				}},
			},
		},
	}
	mu.Unlock()

	scheduler := NewReplayScheduler(db, reg)
	task := &models.ReplayTask{
		ProductID:      pid,
		TaskNo:         "RPL-ASRT-1",
		Name:           "assertion-suite-run",
		TriggerSource:  models.TriggerSourceGoldenSuite,
		OwnerID:        1,
		GoldenSuiteID:  &suite.ID,
		ArchProcessID:  archProc.ID,
		AgentID:        agt.ID,
		TimeoutMs:      5000,
		LifecycleState: "ARMED",
		TotalRequests:  2,
	}
	db.Create(task)

	if err := scheduler.pollAndEvaluateSuiteReplay(context.Background(), task, &proc, &suite, []models.GoldenSuiteItem{itemAssertion, itemStrict}); err != nil {
		t.Fatalf("pollAndEvaluateSuiteReplay failed: %v", err)
	}

	var rItems []models.ReplayItem
	db.Where("task_id = ?", task.ID).Order("seq_no ASC").Find(&rItems)
	if len(rItems) != 2 {
		t.Fatalf("expected 2 replay items, got %d", len(rItems))
	}

	// Item 1: ASSERTION_ONLY PASS + SCOPED_SEQ_FALLBACK_ON_MUTATED warning
	if rItems[0].VerificationMode != models.VerificationModeAssertionOnly || rItems[0].ResultStatus != models.ReplayResultPass {
		t.Fatalf("expected item 0 ASSERTION_ONLY PASS, got mode=%s status=%s err=%s", rItems[0].VerificationMode, rItems[0].ResultStatus, rItems[0].ErrorMessage)
	}
	var w0 []models.MockMatchWarning
	_ = json.Unmarshal(rItems[0].MockMatchWarnings, &w0)
	if len(w0) != 1 || w0[0].Code != "SCOPED_SEQ_FALLBACK_ON_MUTATED" {
		t.Fatalf("expected SCOPED_SEQ_FALLBACK_ON_MUTATED warning, got %+v", w0)
	}

	// Item 2: StrictMockMatch == true + GLOBAL_FALLBACK_HIT -> Server Fail-Closed downgrade to MOCK_MISS
	if rItems[1].ResultStatus != models.ReplayResultMockMiss {
		t.Fatalf("expected item 1 strict mock fallback downgraded to MOCK_MISS, got %s", rItems[1].ResultStatus)
	}

	// Now edit itemAssertion's rule to expect status 200 and invoke RediffTask -> itemAssertion flips from PASS to FAILED!
	updatedRulesBytes, _ := json.Marshal([]models.AssertionRule{
		{Target: "STATUS_CODE", Operator: "EQ", Expected: 200},
	})
	db.Model(&itemAssertion).Update("assertion_rules_json", datatypes.JSON(updatedRulesBytes))

	rediffTask, err := scheduler.RediffTask(context.Background(), task.ID, nil, 1, true)
	if err != nil {
		t.Fatalf("RediffTask failed: %v", err)
	}
	var refreshedItem0 models.ReplayItem
	db.First(&refreshedItem0, rItems[0].ID)
	if refreshedItem0.ResultStatus != rItems[0].ResultStatus {
		t.Fatal("离线重比篡改了历史断言结论")
	}
	refreshedItem0 = models.ReplayItem{}
	db.Where("task_id=? AND suite_item_id=?", rediffTask.ID, itemAssertion.ID).First(&refreshedItem0)
	if refreshedItem0.ResultStatus != models.ReplayResultFailed {
		t.Fatalf("expected RediffTask on ASSERTION_ONLY to flip status to FAILED, got %s (task=%s)", refreshedItem0.ResultStatus, rediffTask.ResultStatus)
	}
}

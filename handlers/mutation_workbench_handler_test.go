package handlers_test

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"code-contract/config"
	"code-contract/handlers"
	"code-contract/internal/server/decoder"
	"code-contract/internal/server/diff"
	"code-contract/internal/testutil"
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"code-contract/pkg/crosrpc"
	"github.com/gin-gonic/gin"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func buildADR39HandlerReqFrame(t *testing.T, svcName, opName string, payload []byte, reqType uint8, sno uint64) []byte {
	t.Helper()
	var reqHead [crosrpc.ReqHeadMinLen]byte
	reqHead[1] = 1
	reqHead[3] = byte(crosrpc.ReqHeadMinLen)
	copy(reqHead[8:72], svcName)
	copy(reqHead[72:136], opName)
	reqHead[136] = reqType

	headLen := uint16(crosrpc.ReqHeadMinLen)
	totalLen := uint32(headLen) + uint32(len(payload))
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

	out := make([]byte, 0, len(comm)+len(reqHead)+len(payload))
	out = append(out, comm[:]...)
	out = append(out, reqHead[:]...)
	out = append(out, payload...)
	return out
}

func buildADR39HandlerRspFrame(t *testing.T, payload []byte, statusCode uint32, sno uint64) []byte {
	t.Helper()
	var rspHead [crosrpc.RspHeadMinLen]byte
	rspHead[1] = 1
	rspHead[3] = byte(crosrpc.RspHeadMinLen)
	rspHead[4] = byte(statusCode >> 24)
	rspHead[5] = byte(statusCode >> 16)
	rspHead[6] = byte(statusCode >> 8)
	rspHead[7] = byte(statusCode)

	headLen := uint16(crosrpc.RspHeadMinLen)
	totalLen := uint32(headLen) + uint32(len(payload))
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

	out := make([]byte, 0, len(comm)+len(rspHead)+len(payload))
	out = append(out, comm[:]...)
	out = append(out, rspHead[:]...)
	out = append(out, payload...)
	return out
}

func setupMutationSchemaForProduct(t *testing.T, db *gorm.DB, reg *decoder.Registry, productID uint) *decoder.CompiledOperation {
	t.Helper()
	fds := &descriptorpb.FileDescriptorSet{
		File: []*descriptorpb.FileDescriptorProto{
			{
				Name:    proto.String("trade_mut.proto"),
				Package: proto.String("dophi.trade"),
				Syntax:  proto.String("proto3"),
				EnumType: []*descriptorpb.EnumDescriptorProto{
					{
						Name: proto.String("Currency"),
						Value: []*descriptorpb.EnumValueDescriptorProto{
							{Name: proto.String("CURRENCY_UNSPECIFIED"), Number: proto.Int32(0)},
							{Name: proto.String("CURRENCY_CNY"), Number: proto.Int32(1)},
							{Name: proto.String("CURRENCY_USD"), Number: proto.Int32(2)},
						},
					},
				},
				MessageType: []*descriptorpb.DescriptorProto{
					{
						Name: proto.String("TradeReq"),
						Field: []*descriptorpb.FieldDescriptorProto{
							{Name: proto.String("trade_id"), Number: proto.Int32(1), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum()},
							{Name: proto.String("quantity"), Number: proto.Int32(2), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_UINT32.Enum()},
							{Name: proto.String("currency"), Number: proto.Int32(3), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_ENUM.Enum(), TypeName: proto.String(".dophi.trade.Currency")},
						},
					},
					{
						Name: proto.String("TradeRsp"),
						Field: []*descriptorpb.FieldDescriptorProto{
							{Name: proto.String("trade_id"), Number: proto.Int32(1), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum()},
							{Name: proto.String("total_amount"), Number: proto.Int32(2), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Type: descriptorpb.FieldDescriptorProto_TYPE_INT64.Enum()},
						},
					},
				},
				Service: []*descriptorpb.ServiceDescriptorProto{
					{
						Name: proto.String("TradeService"),
						Method: []*descriptorpb.MethodDescriptorProto{
							{
								Name:       proto.String("PlaceOrder"),
								InputType:  proto.String(".dophi.trade.TradeReq"),
								OutputType: proto.String(".dophi.trade.TradeRsp"),
							},
						},
					},
				},
			},
		},
	}
	rawFDS, err := proto.Marshal(fds)
	if err != nil {
		t.Fatalf("marshal fds: %v", err)
	}
	ver := testutil.PublishDefaultVersion(t, db, productID, "")
	if err := models.WithPool(db, productID, ver.ID, func(tx *gorm.DB) error {
		scopedReg, rErr := decoder.NewRegistry(tx)
		if rErr != nil {
			return rErr
		}
		_, _, _, uErr := scopedReg.UploadSchema(decoder.UploadSchemaInput{
			ProductID:    productID,
			Name:         fmt.Sprintf("trade_mut_p%d", productID),
			FileName:     "trade_mut.pb",
			RawBytes:     rawFDS,
			AutoActivate: true,
			SourceType:   "GIT_SYNC",
		})
		return uErr
	}); err != nil {
		t.Fatalf("upload schema: %v", err)
	}
	_ = reg.ReloadProduct(productID)
	op := reg.LookupOperationForProduct(productID, "dophi.trade.TradeService", "PlaceOrder")
	if op == nil || op.ReqDesc == nil || op.RspDesc == nil {
		t.Fatalf("missing TradeService.PlaceOrder op")
	}
	return op
}

func doAuthedJSONReq(r *gin.Engine, method, path, token string, productID uint, body any) *httptest.ResponseRecorder {
	var bodyReader *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		bodyReader = bytes.NewReader(b)
	} else {
		bodyReader = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, bodyReader)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if productID > 0 {
		req.Header.Set("X-Product-Id", fmt.Sprintf("%d", productID))
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestMutationWorkbench_M67_EndToEndAPIs_D1D3D6_AndConcurrency(t *testing.T) {
	db := testutil.SetupContractDB(t)
	r, _ := setupGoldenSuiteTestServer(t, db)
	reg, _ := handlers.GetDecoderRegistry()

	adminUser, adminToken := createTestUser(t, db, "mut_admin", config.AdminRole)
	ownerUser, ownerToken := createTestUser(t, db, "mut_owner", "developer")
	otherUser, otherToken := createTestUser(t, db, "mut_other", "developer")
	_ = adminUser
	_ = otherUser

	// 产品、子系统、模块与标准架构进程
	prod := models.PlatformArchElement{Identifier: "PROD_MUT", NameCn: "变异产品", NameEn: "PROD_MUT", Type: models.ArchElemTypeProduct}
	db.Create(&prod)
	sub := models.PlatformArchElement{Identifier: "SUB_MUT", NameCn: "交易子系统", NameEn: "SUB_MUT", Type: models.ArchElemTypeSubsystem, ParentID: models.UintPtr(prod.ID)}
	db.Create(&sub)
	grp := models.PlatformArchElement{Identifier: "GRP_MUT", NameCn: "交易组", NameEn: "GRP_MUT", Type: models.ArchElemTypeGroup, ParentID: models.UintPtr(sub.ID)}
	db.Create(&grp)
	mod := models.PlatformArchElement{
		Identifier: "MOD_MUT",
		NameCn:     "交易模块",
		NameEn:     "MOD_MUT",
		Type:       models.ArchElemTypeModule,
		ParentID:   models.UintPtr(grp.ID),
		OwnerID:    models.UintPtr(ownerUser.ID),
	}
	db.Create(&mod)
	_, _ = models.EnsureArchProfile(db, prod.ID, mod, ownerUser.ID)

	pgrp := models.ArchProcessGroup{ProductID: prod.ID, Code: "PG_MUT", Name: "PG_MUT"}
	db.Create(&pgrp)
	archProc := models.ArchProcess{ProductID: prod.ID, GroupID: models.Uint64Ptr(pgrp.ID), Code: "AP_TRADE_MUT", Name: "TradeProc", DefaultListenPort: 19201}
	db.Create(&archProc)
	db.Create(&models.ModuleProcessBinding{ProductID: prod.ID, ModuleElementID: mod.ID, ArchProcessID: archProc.ID, BindingSource: models.BindingSourceManual})

	op := setupMutationSchemaForProduct(t, db, reg, prod.ID)

	reqMsg := dynamicpb.NewMessage(op.ReqDesc)
	reqMsg.Set(op.ReqDesc.Fields().ByName("trade_id"), protoreflect.ValueOfString("TR-SEED-1"))
	reqMsg.Set(op.ReqDesc.Fields().ByName("quantity"), protoreflect.ValueOfUint32(1))
	reqMsg.Set(op.ReqDesc.Fields().ByName("currency"), protoreflect.ValueOfEnum(1))
	seedReqPl, _ := proto.Marshal(reqMsg)

	rspMsg := dynamicpb.NewMessage(op.RspDesc)
	rspMsg.Set(op.RspDesc.Fields().ByName("trade_id"), protoreflect.ValueOfString("TR-SEED-1"))
	rspMsg.Set(op.RspDesc.Fields().ByName("total_amount"), protoreflect.ValueOfInt64(100))
	seedRspPl, _ := proto.Marshal(rspMsg)

	seedRawReq := buildADR39HandlerReqFrame(t, "dophi.trade.TradeService", "PlaceOrder", seedReqPl, crosrpc.ReqTypeSync, 2001)
	seedRawRsp := buildADR39HandlerRspFrame(t, seedRspPl, 0, 2001)

	mutRspMsg := dynamicpb.NewMessage(op.RspDesc)
	mutRspMsg.Set(op.RspDesc.Fields().ByName("trade_id"), protoreflect.ValueOfString("TR-MUT-88"))
	mutRspMsg.Set(op.RspDesc.Fields().ByName("total_amount"), protoreflect.ValueOfInt64(8800))
	mutRspPl, _ := proto.Marshal(mutRspMsg)
	mutRawRsp := buildADR39HandlerRspFrame(t, mutRspPl, 0, 2001)

	agentSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case req.Method == http.MethodPost && req.URL.Path == "/agent/v1/replays/execute":
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "ARMED"})
		case req.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(agentproto.ReplayTaskResultResp{
				Status: models.ReplayResultPass,
				Items: []agentproto.ReplayItemDetail{{
					Status:       models.ReplayResultPass,
					ActualRspHex: hex.EncodeToString(mutRawRsp),
					LatencyUs:    320,
				}},
			})
		}
	}))
	defer agentSrv.Close()

	agt := models.Agent{ProductID: prod.ID, Name: "agt-mut-handler", Endpoint: agentSrv.URL, Scope: models.ScopeShared, Status: models.AgentStatusOnline, CreatedBy: ownerUser.ID}
	db.Create(&agt)
	proc := models.Process{AgentID: agt.ID, ArchProcessID: archProc.ID, EffectiveListenPort: 19201, ProbeDesiredState: models.ProbeDesiredStateArmed, ProbeStatus: models.ProbeStatusReady, CreatedBy: ownerUser.ID}
	db.Create(&proc)

	sessShared := models.RecordingSession{
		ProductID: prod.ID, SessionNo: "SESS_MUT_SHARED", Name: "Shared", Scope: models.ScopeShared, OwnerID: ownerUser.ID,
		Status: models.SessionStatusCompleted, TargetProcessIDs: datatypes.JSON([]byte("[]")), LeasedAgentIDs: datatypes.JSON([]byte("[]")), ProcessSnapshots: datatypes.JSON([]byte("[]")),
	}
	db.Create(&sessShared)
	sessPrivate := models.RecordingSession{
		ProductID: prod.ID, SessionNo: "SESS_MUT_PRIV", Name: "Private", Scope: models.ScopePrivate, OwnerID: ownerUser.ID,
		Status: models.SessionStatusCompleted, TargetProcessIDs: datatypes.JSON([]byte("[]")), LeasedAgentIDs: datatypes.JSON([]byte("[]")), ProcessSnapshots: datatypes.JSON([]byte("[]")),
	}
	db.Create(&sessPrivate)

	recShared := models.RpcRecord{
		ProductID: prod.ID, SessionID: sessShared.ID, ProcessID: proc.ID, Direction: models.RpcDirIngress,
		SNO: models.U64Numeric(2001), ServiceName: "dophi.trade.TradeService", Operation: "PlaceOrder",
		ExchangeType: models.ExchangeUnary, IsReplayable: true, IsTruncated: false,
		RawReqPacket: seedRawReq, RawRspPacket: seedRawRsp, ReqCapturedAtNs: 1000,
	}
	db.Create(&recShared)
	recPriv := models.RpcRecord{
		ProductID: prod.ID, SessionID: sessPrivate.ID, ProcessID: proc.ID, Direction: models.RpcDirIngress,
		SNO: models.U64Numeric(2002), ServiceName: "dophi.trade.TradeService", Operation: "PlaceOrder",
		ExchangeType: models.ExchangeUnary, IsReplayable: true, IsTruncated: false,
		RawReqPacket: seedRawReq, RawRspPacket: seedRawRsp, ReqCapturedAtNs: 2000,
	}
	db.Create(&recPriv)
	recTrunc := models.RpcRecord{
		ProductID: prod.ID, SessionID: sessShared.ID, ProcessID: proc.ID, Direction: models.RpcDirIngress,
		SNO: models.U64Numeric(2003), ServiceName: "dophi.trade.TradeService", Operation: "PlaceOrder",
		ExchangeType: models.ExchangeUnary, IsReplayable: false, IsTruncated: true,
		RawReqPacket: seedRawReq, RawRspPacket: seedRawRsp, ReqCapturedAtNs: 3000,
	}
	db.Create(&recTrunc)

	// 1. Schema Tree by method
	wSchema := doAuthedJSONReq(r, http.MethodGet, "/api/proto-operations/schema-tree/by-method?service_name=dophi.trade.TradeService&operation=PlaceOrder", otherToken, prod.ID, nil)
	if wSchema.Code != http.StatusOK {
		t.Fatalf("schema-tree/by-method got %d: %s", wSchema.Code, wSchema.Body.String())
	}

	// 2. Entry A mutation-context: shared OK, private Anti-IDOR 403, truncated eligible=false
	wCtxA := doAuthedJSONReq(r, http.MethodGet, fmt.Sprintf("/api/rpc-records/%d/mutation-context", recShared.ID), otherToken, prod.ID, nil)
	if wCtxA.Code != http.StatusOK {
		t.Fatalf("entry A context got %d: %s", wCtxA.Code, wCtxA.Body.String())
	}
	var ctxABody struct {
		Eligible bool `json:"eligible"`
	}
	_ = json.Unmarshal(wCtxA.Body.Bytes(), &ctxABody)
	if !ctxABody.Eligible {
		t.Fatalf("expected shared record eligible=true")
	}

	wCtxPriv := doAuthedJSONReq(r, http.MethodGet, fmt.Sprintf("/api/rpc-records/%d/mutation-context", recPriv.ID), otherToken, prod.ID, nil)
	if wCtxPriv.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for private session record, got %d", wCtxPriv.Code)
	}

	wCtxTrunc := doAuthedJSONReq(r, http.MethodGet, fmt.Sprintf("/api/rpc-records/%d/mutation-context", recTrunc.ID), otherToken, prod.ID, nil)
	if wCtxTrunc.Code != http.StatusOK {
		t.Fatalf("expected 200 with eligible=false for truncated record, got %d", wCtxTrunc.Code)
	}
	var ctxTruncBody struct {
		Eligible         bool   `json:"eligible"`
		IneligibleReason string `json:"ineligible_reason"`
	}
	_ = json.Unmarshal(wCtxTrunc.Body.Bytes(), &ctxTruncBody)
	if ctxTruncBody.Eligible || ctxTruncBody.IneligibleReason == "" {
		t.Fatalf("expected eligible=false with reason, got %+v", ctxTruncBody)
	}

	// 3. Preview validation: negative uint32, invalid enum, unknown field -> 422 field_errors
	wPrevBad := doAuthedJSONReq(r, http.MethodPost, "/api/mutation-workbench/preview", otherToken, prod.ID, map[string]any{
		"source_type": "RECORD",
		"source_id":   recShared.ID,
		"req_payload_json": map[string]any{
			"trade_id":   "TR-1",
			"quantity":   -5,
			"currency":   "INVALID_CUR",
			"extra_junk": 123,
		},
	})
	if wPrevBad.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 on invalid payload, got %d: %s", wPrevBad.Code, wPrevBad.Body.String())
	}
	var badResp struct {
		Code        string                         `json:"code"`
		FieldErrors []decoder.FieldValidationError `json:"field_errors"`
	}
	_ = json.Unmarshal(wPrevBad.Body.Bytes(), &badResp)
	if badResp.Code != diff.ErrCodeSchemaValidationFailed || len(badResp.FieldErrors) < 2 {
		t.Fatalf("expected SCHEMA_VALIDATION_FAILED with multiple field_errors, got %+v", badResp)
	}

	// 4. Valid Preview + Single Debug Trial Run
	mutPayloadObj := map[string]any{
		"trade_id": "TR-MUT-88",
		"quantity": 88,
		"currency": "CURRENCY_USD",
	}
	wPrevOK := doAuthedJSONReq(r, http.MethodPost, "/api/mutation-workbench/preview", otherToken, prod.ID, map[string]any{
		"source_type":      "RECORD",
		"source_id":        recShared.ID,
		"req_payload_json": mutPayloadObj,
	})
	if wPrevOK.Code != http.StatusOK {
		t.Fatalf("preview OK got %d: %s", wPrevOK.Code, wPrevOK.Body.String())
	}
	var prevOKBody struct {
		ReqFingerprint  string                 `json:"req_fingerprint"`
		MutationPatches []models.MutationPatch `json:"mutation_patches"`
	}
	_ = json.Unmarshal(wPrevOK.Body.Bytes(), &prevOKBody)
	if prevOKBody.ReqFingerprint == "" || len(prevOKBody.MutationPatches) == 0 {
		t.Fatalf("expected non-empty fingerprint and patches, got %+v", prevOKBody)
	}

	debugInput := map[string]any{
		"source_type":       "RECORD",
		"source_id":         recShared.ID,
		"target_process_id": proc.ID,
		"csg_strategy":      "PASSTHROUGH",
		"req_payload_json":  mutPayloadObj,
	}
	ver := testutil.EnsureDefaultVersion(t, db, prod.ID)
	binding := models.DefaultContractEventBindingTemplates()[0]
	binding.ProductID, binding.VersionID = prod.ID, ver.ID
	binding.EntryServiceName, binding.EntryOperation = recShared.ServiceName, recShared.Operation
	binding.PublisherProcessID, binding.SubscriberProcessID = &archProc.ID, &archProc.ID
	binding.Enabled, binding.Stateful = true, true
	if err := db.Create(&binding).Error; err != nil {
		t.Fatal(err)
	}
	missing := doAuthedJSONReq(r, http.MethodPost, "/api/replay-tasks/mutate-debug", otherToken, prod.ID, debugInput)
	var rejection struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(missing.Body.Bytes(), &rejection); err != nil || missing.Code != 422 || rejection.Code != "STATEFUL_OPERATION_REQUIRES_EVENT_CHAIN" {
		t.Fatalf("改参试跑必须拒绝依赖不完整的入口 %d %s", missing.Code, missing.Body.String())
	}
	if err := db.Model(&binding).Update("enabled", false).Error; err != nil {
		t.Fatal(err)
	}
	wDbg := doAuthedJSONReq(r, http.MethodPost, "/api/replay-tasks/mutate-debug", otherToken, prod.ID, debugInput)
	if wDbg.Code != http.StatusCreated {
		t.Fatalf("mutate-debug got %d: %s", wDbg.Code, wDbg.Body.String())
	}
	var dbgResp struct {
		Task           models.ReplayTask `json:"task"`
		ReqFingerprint string            `json:"req_fingerprint"`
	}
	_ = json.Unmarshal(wDbg.Body.Bytes(), &dbgResp)
	if dbgResp.ReqFingerprint != prevOKBody.ReqFingerprint {
		t.Fatalf("preview fingerprint %s != debug fingerprint %s", prevOKBody.ReqFingerprint, dbgResp.ReqFingerprint)
	}

	// Wait for trial ReplayItem completion
	var replayItem models.ReplayItem
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if err := db.Where("task_id = ?", dbgResp.Task.ID).First(&replayItem).Error; err == nil && replayItem.ResultStatus == models.ReplayResultPass {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if replayItem.ID == 0 || replayItem.ResultStatus != models.ReplayResultPass {
		t.Fatalf("trial replay item did not finish PASS: %+v", replayItem)
	}

	// Create base suite + RECORDED item via /curate so Entry B + D1/D3/D6 can be tested
	wCurate := doAuthedJSONReq(r, http.MethodPost, "/api/golden-suites/curate", adminToken, prod.ID, map[string]any{
		"new_suite": map[string]any{
			"code":            "SUITE_MUT_1",
			"name":            "Trade Golden Suite",
			"arch_process_id": archProc.ID,
		},
		"session_id": sessShared.ID,
		"record_ids": []uint64{recShared.ID},
	})
	if wCurate.Code != http.StatusCreated {
		t.Fatalf("curate got %d: %s", wCurate.Code, wCurate.Body.String())
	}
	var curateBody struct {
		Suite models.GoldenSuite `json:"suite"`
	}
	_ = json.Unmarshal(wCurate.Body.Bytes(), &curateBody)
	var recordedItem models.GoldenSuiteItem
	db.Where("suite_id = ?", curateBody.Suite.ID).First(&recordedItem)

	// 5. D6 RBAC: non-stakeholder (otherToken) saving ACTIVE -> 403
	wMutForbidden := doAuthedJSONReq(r, http.MethodPost, "/api/golden-suites/mutate", otherToken, prod.ID, map[string]any{
		"suite_id":               curateBody.Suite.ID,
		"source_type":            "SUITE_ITEM",
		"source_id":              recordedItem.ID,
		"name":                   "mutated-forbidden",
		"item_status":            "ACTIVE",
		"verification_mode":      "BASELINE_DIFF",
		"adopted_replay_item_id": replayItem.ID,
		"req_payload_json":       mutPayloadObj,
	})
	if wMutForbidden.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-stakeholder saving ACTIVE, got %d: %s", wMutForbidden.Code, wMutForbidden.Body.String())
	}

	// Non-stakeholder saving DRAFT -> 201 (and item_count stays 1!)
	wMutDraft := doAuthedJSONReq(r, http.MethodPost, "/api/golden-suites/mutate", otherToken, prod.ID, map[string]any{
		"suite_id":    curateBody.Suite.ID,
		"source_type": "SUITE_ITEM",
		"source_id":   recordedItem.ID,
		"name":        "mutated-draft-by-dev",

		"verification_mode": "BASELINE_DIFF",
		"req_payload_json":  mutPayloadObj,
	})
	if wMutDraft.Code != http.StatusCreated {
		t.Fatalf("expected 201 for dev saving DRAFT, got %d: %s", wMutDraft.Code, wMutDraft.Body.String())
	}

	// 6. D3 Consistency Check: modified payload after trial run -> 422 FINGERPRINT_MISMATCH
	wMutMismatch := doAuthedJSONReq(r, http.MethodPost, "/api/golden-suites/mutate", adminToken, prod.ID, map[string]any{
		"suite_id":               curateBody.Suite.ID,
		"source_type":            "SUITE_ITEM",
		"source_id":              recordedItem.ID,
		"name":                   "mutated-mismatch",
		"item_status":            "ACTIVE",
		"verification_mode":      "BASELINE_DIFF",
		"adopted_replay_item_id": replayItem.ID,
		"req_payload_json": map[string]any{
			"trade_id": "TR-TAMPERED-999",
			"quantity": 999,
			"currency": "CURRENCY_USD",
		},
	})
	if wMutMismatch.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 FINGERPRINT_MISMATCH, got %d: %s", wMutMismatch.Code, wMutMismatch.Body.String())
	}

	// 7. Anti-IDOR on adoption: ownerUser cannot adopt otherUser's SINGLE_DEBUG ReplayItem -> 422;
	// after ownerUser runs their own mutate-debug, ownerUser (module stakeholder) adopts & saves ACTIVE -> 201
	wAdoptOther := doAuthedJSONReq(r, http.MethodPost, "/api/golden-suites/mutate", ownerToken, prod.ID, map[string]any{
		"suite_id":               curateBody.Suite.ID,
		"source_type":            "SUITE_ITEM",
		"source_id":              recordedItem.ID,
		"name":                   "mutated-adopt-other-422",
		"item_status":            "ACTIVE",
		"verification_mode":      "BASELINE_DIFF",
		"adopted_replay_item_id": replayItem.ID,
		"req_payload_json":       mutPayloadObj,
	})
	if wAdoptOther.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 adopting another user's trial item, got %d: %s", wAdoptOther.Code, wAdoptOther.Body.String())
	}

	wOwnerDbg := doAuthedJSONReq(r, http.MethodPost, "/api/replay-tasks/mutate-debug", ownerToken, prod.ID, map[string]any{
		"source_type":       "RECORD",
		"source_id":         recShared.ID,
		"target_process_id": proc.ID,
		"csg_strategy":      "PASSTHROUGH",
		"req_payload_json":  mutPayloadObj,
	})
	if wOwnerDbg.Code != http.StatusCreated {
		t.Fatalf("owner mutate-debug got %d: %s", wOwnerDbg.Code, wOwnerDbg.Body.String())
	}
	var ownerDbgResp struct {
		Task models.ReplayTask `json:"task"`
	}
	_ = json.Unmarshal(wOwnerDbg.Body.Bytes(), &ownerDbgResp)
	var ownerReplayItem models.ReplayItem
	deadline = time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if err := db.Where("task_id = ?", ownerDbgResp.Task.ID).First(&ownerReplayItem).Error; err == nil && ownerReplayItem.ResultStatus == models.ReplayResultPass {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if ownerReplayItem.ID == 0 || ownerReplayItem.ResultStatus != models.ReplayResultPass {
		t.Fatalf("owner trial replay item did not finish PASS: %+v", ownerReplayItem)
	}

	wMutOK := doAuthedJSONReq(r, http.MethodPost, "/api/golden-suites/mutate", ownerToken, prod.ID, map[string]any{
		"suite_id":               curateBody.Suite.ID,
		"source_type":            "SUITE_ITEM",
		"source_id":              recordedItem.ID,
		"name":                   "mutated-active-ok",
		"item_status":            "ACTIVE",
		"verification_mode":      "BASELINE_DIFF",
		"adopted_replay_item_id": ownerReplayItem.ID,
		"req_payload_json":       mutPayloadObj,
	})
	if wMutOK.Code != http.StatusCreated {
		t.Fatalf("expected 201 for module owner saving ACTIVE, got %d: %s", wMutOK.Code, wMutOK.Body.String())
	}
	var mutOKBody struct {
		Item models.GoldenSuiteItemSummary `json:"item"`
	}
	_ = json.Unmarshal(wMutOK.Body.Bytes(), &mutOKBody)
	if mutOKBody.Item.OriginType != models.GoldenItemOriginMutated || mutOKBody.Item.ParentItemID == nil || *mutOKBody.Item.ParentItemID != recordedItem.ID {
		t.Fatalf("expected MUTATED child linked to parent %d, got %+v", recordedItem.ID, mutOKBody.Item)
	}

	// Verify frozen RawRspPacket == mutRawRsp and D1 immutability of seed RpcRecord & RECORDED item
	var savedMutItem models.GoldenSuiteItem
	db.First(&savedMutItem, mutOKBody.Item.ID)
	if !bytes.Equal(savedMutItem.RawRspPacket, mutRawRsp) {
		t.Fatalf("expected adopted RawRspPacket to equal trial mutRawRsp")
	}
	var reloadRec models.RpcRecord
	db.First(&reloadRec, recShared.ID)
	if !bytes.Equal(reloadRec.RawReqPacket, seedRawReq) || !bytes.Equal(reloadRec.RawRspPacket, seedRawRsp) {
		t.Fatalf("seed RpcRecord bytes mutated!")
	}
	var reloadRecItem models.GoldenSuiteItem
	db.First(&reloadRecItem, recordedItem.ID)
	if !bytes.Equal(reloadRecItem.RawReqPacket, seedRawReq) || !bytes.Equal(reloadRecItem.RawRspPacket, seedRawRsp) {
		t.Fatalf("parent RECORDED item bytes mutated!")
	}

	// 8. D1 Guard: PUT .../mutation on RECORDED item -> 422
	wEditRecorded := doAuthedJSONReq(r, http.MethodPut, fmt.Sprintf("/api/golden-suites/%d/items/%d/mutation", curateBody.Suite.ID, recordedItem.ID), adminToken, prod.ID, map[string]any{
		"name":              "illegal-edit-recorded",
		"verification_mode": "BASELINE_DIFF",
		"req_payload_json":  mutPayloadObj,
	})
	if wEditRecorded.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 editing RECORDED item, got %d: %s", wEditRecorded.Code, wEditRecorded.Body.String())
	}

	// 9. Entry B Snapshot Independence: physically delete source RpcRecord & Session, then load Entry B context!
	db.Unscoped().Delete(&recShared)
	wCtxB := doAuthedJSONReq(r, http.MethodGet, fmt.Sprintf("/api/golden-suites/%d/items/%d/mutation-context", curateBody.Suite.ID, savedMutItem.ID), ownerToken, prod.ID, nil)
	if wCtxB.Code != http.StatusOK {
		t.Fatalf("expected Entry B context 200 after deleting source RpcRecord, got %d: %s", wCtxB.Code, wCtxB.Body.String())
	}

	// 10. PUT .../mutation on MUTATED item (updating metadata with matching fingerprint OR editing name)
	wEditMut := doAuthedJSONReq(r, http.MethodPut, fmt.Sprintf("/api/golden-suites/%d/items/%d/mutation", curateBody.Suite.ID, savedMutItem.ID), ownerToken, prod.ID, map[string]any{
		"name":              "mutated-active-renamed",
		"verification_mode": "BASELINE_DIFF",
		"req_payload_json":  mutPayloadObj,
	})
	if wEditMut.Code != http.StatusOK {
		t.Fatalf("expected 200 updating MUTATED item with same payload, got %d: %s", wEditMut.Code, wEditMut.Body.String())
	}

	// 11. Concurrency SELECT ... FOR UPDATE test: 5 parallel /mutate DRAFT saves on same suite -> zero duplicate order_no errors
	var wg sync.WaitGroup
	errCh := make(chan string, 5)
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			wConc := doAuthedJSONReq(r, http.MethodPost, "/api/golden-suites/mutate", otherToken, prod.ID, map[string]any{
				"suite_id":          curateBody.Suite.ID,
				"source_type":       "SUITE_ITEM",
				"source_id":         savedMutItem.ID,
				"name":              fmt.Sprintf("conc-draft-%d", idx),
				"item_status":       "DRAFT",
				"verification_mode": "BASELINE_DIFF",
				"req_payload_json":  mutPayloadObj,
			})
			if wConc.Code != http.StatusCreated {
				errCh <- fmt.Sprintf("idx=%d status=%d body=%s", idx, wConc.Code, wConc.Body.String())
			}
		}(i)
	}
	wg.Wait()
	close(errCh)
	for msg := range errCh {
		t.Fatalf("concurrent mutate failed: %s", msg)
	}

	// 12. M68: ASSERTION_ONLY 验证（非法规则返 422；合法规则保存非 nil 空 RawRspPacket + MOCK_RSP 合成与改包）
	wBadAssertion := doAuthedJSONReq(r, http.MethodPost, "/api/golden-suites/mutate", ownerToken, prod.ID, map[string]any{
		"suite_id":          curateBody.Suite.ID,
		"source_type":       "SUITE_ITEM",
		"source_id":         recordedItem.ID,
		"name":              "bad-assertion",
		"item_status":       "ACTIVE",
		"verification_mode": "ASSERTION_ONLY",
		"assertion_rules_json": []map[string]any{
			{"target": "RSP_FIELD", "path": "nonexistent_field", "operator": "EQ", "expected": 1},
		},
		"req_payload_json": mutPayloadObj,
	})
	if wBadAssertion.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 for invalid assertion rule path, got %d: %s", wBadAssertion.Code, wBadAssertion.Body.String())
	}

	// ADD 下游离线 Mock（SynthesizeMockPair）+ strict_mock_match=true + ASSERTION_ONLY 保存
	wAddMockSave := doAuthedJSONReq(r, http.MethodPost, "/api/golden-suites/mutate", ownerToken, prod.ID, map[string]any{
		"suite_id":          curateBody.Suite.ID,
		"source_type":       "SUITE_ITEM",
		"source_id":         recordedItem.ID,
		"name":              "assertion-with-synthesized-mock",
		"item_status":       "ACTIVE",
		"verification_mode": "ASSERTION_ONLY",
		"strict_mock_match": true,
		"assertion_rules_json": []map[string]any{
			{"target": "STATUS_CODE", "operator": "EQ", "expected": 0},
			{"target": "RSP_FIELD", "path": "total_amount", "operator": "GT", "expected": "0"},
		},
		"req_payload_json": mutPayloadObj,
		"scoped_mock_mutations": []map[string]any{
			{
				"action":           "ADD",
				"service_name":     "dophi.trade.TradeService",
				"operation":        "PlaceOrder",
				"dst_tag":          "mock_sub",
				"status_code":      503,
				"req_payload_json": mutPayloadObj,
				"rsp_payload_json": map[string]any{"trade_id": "TR-MOCK-503", "total_amount": "0"},
			},
		},
	})
	if wAddMockSave.Code != http.StatusCreated {
		t.Fatalf("expected 201 for ASSERTION_ONLY + ADD mock, got %d: %s", wAddMockSave.Code, wAddMockSave.Body.String())
	}
	var addMockResp struct {
		Item models.GoldenSuiteItemSummary `json:"item"`
	}
	_ = json.Unmarshal(wAddMockSave.Body.Bytes(), &addMockResp)
	if !addMockResp.Item.StrictMockMatch || addMockResp.Item.VerificationMode != models.VerificationModeAssertionOnly || addMockResp.Item.ScopedMockCount != 1 {
		t.Fatalf("unexpected M68 item summary: %+v", addMockResp.Item)
	}

	// Entry B 上下文应透出 decoded_scoped_mocks，并可用 UPDATE Mutation 重封包下游 Mock 应答状态码与载荷
	wCtxBMock := doAuthedJSONReq(r, http.MethodGet, fmt.Sprintf("/api/golden-suites/%d/items/%d/mutation-context", curateBody.Suite.ID, addMockResp.Item.ID), ownerToken, prod.ID, nil)
	if wCtxBMock.Code != http.StatusOK {
		t.Fatalf("Entry B context got %d: %s", wCtxBMock.Code, wCtxBMock.Body.String())
	}
	var ctxBMockBody struct {
		DecodedScopedMocks []diff.DecodedScopedMockDTO `json:"decoded_scoped_mocks"`
	}
	_ = json.Unmarshal(wCtxBMock.Body.Bytes(), &ctxBMockBody)
	if len(ctxBMockBody.DecodedScopedMocks) != 1 || ctxBMockBody.DecodedScopedMocks[0].StatusCode != 503 {
		t.Fatalf("expected 1 decoded scoped mock with status 503, got %+v", ctxBMockBody.DecodedScopedMocks)
	}

	wUpdMock := doAuthedJSONReq(r, http.MethodPut, fmt.Sprintf("/api/golden-suites/%d/items/%d/mutation", curateBody.Suite.ID, addMockResp.Item.ID), ownerToken, prod.ID, map[string]any{
		"verification_mode": "ASSERTION_ONLY",
		"req_payload_json":  mutPayloadObj,
		"scoped_mock_mutations": []map[string]any{
			{
				"action":           "UPDATE",
				"index":            0,
				"status_code":      429,
				"rsp_payload_json": map[string]any{"trade_id": "TR-MOCK-429", "total_amount": "123"},
			},
		},
	})
	if wUpdMock.Code != http.StatusOK {
		t.Fatalf("expected 200 updating MOCK_RSP on ASSERTION_ONLY item, got %d: %s", wUpdMock.Code, wUpdMock.Body.String())
	}
	var updatedMockItem models.GoldenSuiteItem
	db.First(&updatedMockItem, addMockResp.Item.ID)
	var updatedPatches []models.MutationPatch
	_ = json.Unmarshal(updatedMockItem.MutationPatchJSON, &updatedPatches)
	hasMockPatch := false
	for _, p := range updatedPatches {
		if p.TargetScope == "MOCK_RSP" {
			hasMockPatch = true
			break
		}
	}
	if !hasMockPatch {
		t.Fatalf("expected MOCK_RSP patch recorded after mock mutation, got %+v", updatedPatches)
	}
}

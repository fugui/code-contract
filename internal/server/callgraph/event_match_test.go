package callgraph

import (
	"encoding/binary"
	"reflect"
	"strings"
	"testing"
	"time"

	"code-contract/internal/testutil"
	"code-contract/models"
	"gorm.io/datatypes"
)

func TestCallgraphEventMatch_ClosureSuggestionTreeAndSequenceFusion(t *testing.T) {
	db := testutil.SetupContractDB(t)
	now := time.Now().UTC()

	prod := models.PlatformArchElement{Identifier: "PROD_CG_EV", NameCn: "EventTest", NameEn: "PROD_CG_EV", Type: models.ArchElemTypeProduct}
	if err := db.Create(&prod).Error; err != nil {
		t.Fatalf("create prod: %v", err)
	}
	ag := models.Agent{
		ProductID: prod.ID,
		Name:      "ag-cg-ev",
		Endpoint:  "http://127.0.0.1:19801",
		Scope:     models.ScopeShared,
		Status:    "ONLINE",
	}
	_ = db.Create(&ag).Error

	apSC := models.ArchProcess{ProductID: prod.ID, Code: "SC", Name: "SCProcess"}
	apWAL := models.ArchProcess{ProductID: prod.ID, Code: "WAL", Name: "WALProcess"}
	_ = db.Create(&apSC).Error
	_ = db.Create(&apWAL).Error

	procWAL := models.Process{AgentID: ag.ID, ArchProcessID: apWAL.ID}
	procSC := models.Process{AgentID: ag.ID, ArchProcessID: apSC.ID}
	_ = db.Create(&procWAL).Error
	_ = db.Create(&procSC).Error

	sess := models.RecordingSession{
		ProductID: prod.ID,
		SessionNo: "REC-EV-1",
		Name:      "PubSub链路录制",
		Scope:     models.ScopeShared,
		OwnerID:   1,
		Status:    models.SessionStatusCompleted,
	}
	if err := db.Create(&sess).Error; err != nil {
		t.Fatalf("create session: %v", err)
	}

	binding := models.ContractEventBinding{
		ProductID:           prod.ID,
		Topic:               models.DefaultTopicMSCParaEvent,
		CorrelationField:    "actionId",
		CorrelationOffset:   models.IntPtr(8),
		PayloadSchema:       models.DefaultActionResultSchema,
		PublisherProcessID:  &apSC.ID,
		SubscriberProcessID: &apWAL.ID,
		EntryOperation:      "WALGetResultPeriodicScanA",
		Stateful:            true,
		Enabled:             true,
	}
	if err := db.Create(&binding).Error; err != nil {
		t.Fatalf("create binding: %v", err)
	}

	t0 := now.Add(-2 * time.Second).UnixNano()
	lat5ms := int64(5000)

	// Item 343: INGRESS WALRequestPeriodicScanA -> EGRESS SCQueueActionA (rsp actionids=[1000113])
	rec343 := models.RpcRecord{
		ID:              343,
		CreatedAt:       now,
		ProductID:       prod.ID,
		SessionID:       sess.ID,
		SeqNo:           1,
		AgentID:         1,
		ProcessID:       procWAL.ID,
		ConnKey:         "conn-1",
		Direction:       "INGRESS",
		ExchangeType:    "UNARY",
		ReqCapturedAtNs: t0,
		LatencyUs:       &lat5ms,
		SNO:             1,
		ServiceName:     "WALService",
		Operation:       "WALRequestPeriodicScanA",
		TraceID:         "500",
		SpanID:          "1",
		FatherSpanID:    "",
		PayloadJSON:     datatypes.JSON(`{"req":{"scanMode":1},"rsp":{"ret":0}}`),
	}
	rec344 := models.RpcRecord{
		ID:              344,
		CreatedAt:       now,
		ProductID:       prod.ID,
		SessionID:       sess.ID,
		SeqNo:           2,
		AgentID:         1,
		ProcessID:       procWAL.ID,
		ConnKey:         "conn-1",
		Direction:       "EGRESS",
		ExchangeType:    "UNARY",
		ReqCapturedAtNs: t0 + int64(time.Millisecond),
		LatencyUs:       &lat5ms,
		SNO:             2,
		ServiceName:     "SCService",
		Operation:       "SCQueueActionA",
		RawReqPacket:    []byte{1}, RawRspPacket: []byte{2},
		TraceID:      "500",
		SpanID:       "2",
		FatherSpanID: "1",
		PayloadJSON:  datatypes.JSON(`{"req":{},"rsp":{"actionids":[1000113]}}`),
	}
	// Item 350: INGRESS WALGetResultPeriodicScanA -> EGRESS SCGetActionResultA (req actionId=1000113)
	rec350 := models.RpcRecord{
		ID:              350,
		CreatedAt:       now,
		ProductID:       prod.ID,
		SessionID:       sess.ID,
		SeqNo:           3,
		AgentID:         1,
		ProcessID:       procWAL.ID,
		ConnKey:         "conn-2",
		Direction:       "INGRESS",
		ExchangeType:    "UNARY",
		ReqCapturedAtNs: t0 + int64(500*time.Millisecond),
		LatencyUs:       &lat5ms,
		SNO:             3,
		ServiceName:     "WALService",
		Operation:       "WALGetResultPeriodicScanA",
		TraceID:         "501",
		SpanID:          "10",
		FatherSpanID:    "",
		PayloadJSON:     datatypes.JSON(`{"req":{},"rsp":{"ret":0}}`),
	}
	rec351 := models.RpcRecord{
		ID:              351,
		CreatedAt:       now,
		ProductID:       prod.ID,
		SessionID:       sess.ID,
		SeqNo:           4,
		AgentID:         1,
		ProcessID:       procWAL.ID,
		ConnKey:         "conn-2",
		Direction:       "EGRESS",
		ExchangeType:    "UNARY",
		ReqCapturedAtNs: t0 + int64(501*time.Millisecond),
		LatencyUs:       &lat5ms,
		SNO:             4,
		ServiceName:     "SCService",
		Operation:       "SCGetActionResultA",
		RawReqPacket:    []byte{1}, RawRspPacket: []byte{2},
		TraceID:      "501",
		SpanID:       "11",
		FatherSpanID: "10",
		PayloadJSON:  datatypes.JSON(`{"req":{"actionId":1000113},"rsp":{"ret":0}}`),
	}
	for _, r := range []*models.RpcRecord{&rec343, &rec344, &rec350, &rec351} {
		if err := db.Create(r).Error; err != nil {
			t.Fatalf("create rpc record %d: %v", r.ID, err)
		}
	}

	raw16 := make([]byte, 16)
	binary.LittleEndian.PutUint32(raw16[8:12], uint32(1000113))
	ev := models.ContractEventRecord{
		ID:            901,
		OccurredAt:    time.Unix(0, t0+int64(250*time.Millisecond)).UTC(),
		ProductID:     prod.ID,
		SessionID:     sess.ID,
		Topic:         models.DefaultTopicMSCParaEvent,
		Side:          models.EventSidePub,
		PayloadBytes:  raw16,
		PayloadSHA256: "sha-ev-901",
		PayloadJSON:   datatypes.JSON(`{"errorCode":0,"actionId":1000113,"isCancelled":0}`),
		TraceID:       "500",
		Correlation:   datatypes.JSON(`{"actionId":1000113}`),
		PID:           11697,
		ProcessName:   "sc_proc",
		BindingID:     &binding.ID,
	}
	if err := db.Create(&ev).Error; err != nil {
		t.Fatalf("create event record: %v", err)
	}

	plans, _, warnings, suggestErr := SuggestEventInjectionPlans(db, prod.ID, sess.ID, []uint64{350, 343})
	if suggestErr != nil || len(plans) != 1 || len(warnings) > 0 {
		t.Errorf("逆序选择不能改变依赖: %v %v %v", plans, warnings, suggestErr)
	}
	for _, kind := range []string{"REQ_ONLY", "截断", "缺帧"} {
		bad := rec351
		bad.ID, bad.SeqNo = 352, 5
		bad.PayloadJSON = datatypes.JSON(`{"req":{"actionId":22}}`)
		switch kind {
		case "REQ_ONLY":
			bad.ExchangeType = kind
		case "截断":
			bad.IsTruncated = true
		case "缺帧":
			bad.RawRspPacket = nil
		}
		if err := db.Create(&bad).Error; err != nil {
			t.Fatal(err)
		}
		got, _, warn, err := SuggestEventInjectionPlans(db, prod.ID, sess.ID, []uint64{343, 350})
		if err != nil || len(got) != 0 || len(warn) == 0 {
			t.Errorf("%s 不应推荐部分计划 %v %v %v", kind, got, warn, err)
		}
		if err := db.Where("session_id=? AND id=?", sess.ID, bad.ID).Delete(&models.RpcRecord{}).Error; err != nil {
			t.Fatal(err)
		}
	}
	// 1. 闭包预览必须自动补充前置 343 并推荐 EventInjectionPlan
	closure, err := BuildReplayClosurePreview(db, sess.ID, 350)
	if err != nil {
		t.Fatalf("BuildReplayClosurePreview failed: %v", err)
	}
	if len(closure.RecommendedRecordIDs) != 2 || closure.RecommendedRecordIDs[0] != "343" || closure.RecommendedRecordIDs[1] != "350" {
		t.Fatalf("expected recommended [343, 350], got %v", closure.RecommendedRecordIDs)
	}
	if len(closure.EventInjectionPlans) != 1 {
		t.Fatalf("expected 1 suggested event injection plan, got %d", len(closure.EventInjectionPlans))
	}
	if closure.EventInjectionPlans[0].PreconditionItemID != 343 || closure.EventInjectionPlans[0].TargetRecordID != 350 {
		t.Fatalf("unexpected plan endpoints: %+v", closure.EventInjectionPlans[0])
	}

	// 2. 调用树列表事件挂载
	records := []models.RpcRecord{rec343, rec344, rec350, rec351}
	groups := BuildCallChains(db, records, &sess, nil)
	cnt := AttachEventsToCallChains(db, prod.ID, sess.ID, groups, records)
	if cnt != 1 {
		t.Fatalf("expected session event count 1, got %d", cnt)
	}
	if groups[0].EventCount != 1 || len(groups[0].ContractEvents) != 1 {
		t.Fatalf("expected root group 343 to have 1 attached event, got %+v", groups[0].ContractEvents)
	}

	// 3. 时序泳道融合 CONTRACT_EVENT 步骤及血缘边
	seq, err := BuildCallChainSequence(db, sess.ID, 350, 0)
	if err != nil {
		t.Fatalf("BuildCallChainSequence failed: %v", err)
	}
	if seq.EventStepCount != 1 {
		t.Fatalf("expected EventStepCount=1 in sequence for 350, got %d", seq.EventStepCount)
	}
	foundEventStep := false
	for _, st := range seq.Steps {
		if st.StepKind == "CONTRACT_EVENT" && st.Event != nil && st.Event.ID == "901" {
			foundEventStep = true
		}
	}
	if !foundEventStep {
		t.Fatalf("expected CONTRACT_EVENT step 901 in sequence steps: %+v", seq.Steps)
	}
	foundLineage := false
	for _, edge := range seq.ParameterLineages {
		if edge.FromRecordID == "event:901" && edge.ToRecordID == "351" && edge.SampleValue == "1000113" {
			foundLineage = true
		}
	}
	if !foundLineage {
		t.Fatalf("expected event:901 -> 351 lineage edge, got %+v", seq.ParameterLineages)
	}
	// 序号由组帧器分配。录制时间优先，完全相同再用 ID。
	for _, tc := range []struct {
		ns, seq int64
		want    int
	}{{t0, 9, 1}, {rec350.ReqCapturedAtNs, 3, 1}, {rec350.ReqCapturedAtNs + 1, 1, 0}} {
		if err := db.Model(&models.RpcRecord{}).Where("id = ? AND session_id = ?", rec343.ID, sess.ID).Updates(map[string]any{"req_captured_at_ns": tc.ns, "seq_no": tc.seq}).Error; err != nil {
			t.Fatal(err)
		}
		got, _, _, err := SuggestEventInjectionPlans(db, prod.ID, sess.ID, []uint64{350, 343})
		if err != nil || len(got) != tc.want {
			t.Fatalf("时序 %+v 推荐 %d 条: %v", tc, len(got), err)
		}
	}

}

func TestExtractCorrelationValuesFromJSON_NestedActionIDs(t *testing.T) {
	rawNested := []byte(`{
		"req": {"action_ids": ["1000025", "0", "3000000000"]},
		"rsp": {"actionIds": {"actionIds": [1000026, 1000027, 1000026, 0, 12.5, 3000000001], "ret": 0}}
	}`)
	reqVals, rspVals := extractCorrelationValuesFromJSON(rawNested, "")
	if !reflect.DeepEqual(reqVals, []int32{1000025}) {
		t.Fatalf("reqVals got %v, want [1000025]", reqVals)
	}
	if !reflect.DeepEqual(rspVals, []int32{1000026, 1000027}) {
		t.Fatalf("rspVals got %v, want [1000026 1000027]", rspVals)
	}

	rawObjArray := []byte(`{"req":{},"rsp":{"actionIds":[{"actionId":1000028},{"action_ids":["1000029"]}]}}`)
	reqVals2, rspVals2 := extractCorrelationValuesFromJSON(rawObjArray, "")
	if len(reqVals2) != 0 {
		t.Fatalf("reqVals2 got %v, want empty", reqVals2)
	}
	if !reflect.DeepEqual(rspVals2, []int32{1000028, 1000029}) {
		t.Fatalf("rspVals2 got %v, want [1000028 1000029]", rspVals2)
	}
}

func TestCallgraphEventMatch_MultiOpZigzagAndUnboundWarning(t *testing.T) {
	db := testutil.SetupContractDB(t)
	now := time.Now().UTC()

	prod := models.PlatformArchElement{Identifier: "PROD_CG_ZZ", NameCn: "ZigzagTest", NameEn: "PROD_CG_ZZ", Type: models.ArchElemTypeProduct}
	if err := db.Create(&prod).Error; err != nil {
		t.Fatal(err)
	}
	ag := models.Agent{ProductID: prod.ID, Name: "ag-zz", Endpoint: "http://127.0.0.1:19802", Scope: models.ScopeShared, Status: "ONLINE"}
	_ = db.Create(&ag).Error
	apSC := models.ArchProcess{ProductID: prod.ID, Code: "SC", Name: "SCProcess"}
	apWAL := models.ArchProcess{ProductID: prod.ID, Code: "WAL", Name: "WALProcess"}
	_ = db.Create(&apSC).Error
	_ = db.Create(&apWAL).Error
	procWAL := models.Process{AgentID: ag.ID, ArchProcessID: apWAL.ID}
	_ = db.Create(&procWAL).Error

	sess := models.RecordingSession{ProductID: prod.ID, SessionNo: "REC-ZZ-1", Name: "Zigzag录制", Scope: models.ScopeShared, OwnerID: 1, Status: models.SessionStatusCompleted}
	if err := db.Create(&sess).Error; err != nil {
		t.Fatal(err)
	}
	binding := models.ContractEventBinding{
		ProductID: prod.ID, Topic: models.DefaultTopicMSCParaEvent, CorrelationField: "actionId", CorrelationOffset: models.IntPtr(8),
		PayloadSchema: models.DefaultActionResultSchema, PublisherProcessID: &apSC.ID, SubscriberProcessID: &apWAL.ID,
		EntryOperation: "WALGetResultPeriodicScanA", Stateful: true, Enabled: true,
	}
	if err := db.Create(&binding).Error; err != nil {
		t.Fatal(err)
	}

	t0 := now.Add(-2 * time.Second).UnixNano()
	lat := int64(5000)
	for _, r := range []*models.RpcRecord{
		{ID: 1313, CreatedAt: now, ProductID: prod.ID, SessionID: sess.ID, SeqNo: 1, AgentID: ag.ID, ProcessID: procWAL.ID, ConnKey: "c1", Direction: "INGRESS", ExchangeType: "UNARY", ReqCapturedAtNs: t0, LatencyUs: &lat, SNO: 1, ServiceName: "WALService", Operation: "WALRequestZigzagScanA", TraceID: "700", SpanID: "1", PayloadJSON: datatypes.JSON(`{"req":{},"rsp":{"ret":0}}`)},
		{ID: 1314, CreatedAt: now, ProductID: prod.ID, SessionID: sess.ID, SeqNo: 2, AgentID: ag.ID, ProcessID: procWAL.ID, ConnKey: "c1", Direction: "EGRESS", ExchangeType: "UNARY", ReqCapturedAtNs: t0 + int64(time.Millisecond), LatencyUs: &lat, SNO: 2, ServiceName: "SCService", Operation: "SCQueueActionA", RawReqPacket: []byte{1}, RawRspPacket: []byte{2}, TraceID: "700", SpanID: "2", FatherSpanID: "1", PayloadJSON: datatypes.JSON(`{"req":{},"rsp":{"actionids":[2000101]}}`)},
		{ID: 1371, CreatedAt: now, ProductID: prod.ID, SessionID: sess.ID, SeqNo: 3, AgentID: ag.ID, ProcessID: procWAL.ID, ConnKey: "c2", Direction: "INGRESS", ExchangeType: "UNARY", ReqCapturedAtNs: t0 + int64(200*time.Millisecond), LatencyUs: &lat, SNO: 3, ServiceName: "WALService", Operation: "WALGetResultZigzagScanA", TraceID: "701", SpanID: "10", PayloadJSON: datatypes.JSON(`{"req":{},"rsp":{"ret":0}}`)},
		{ID: 1372, CreatedAt: now, ProductID: prod.ID, SessionID: sess.ID, SeqNo: 4, AgentID: ag.ID, ProcessID: procWAL.ID, ConnKey: "c2", Direction: "EGRESS", ExchangeType: "UNARY", ReqCapturedAtNs: t0 + int64(201*time.Millisecond), LatencyUs: &lat, SNO: 4, ServiceName: "SCService", Operation: "SCGetActionResultA", RawReqPacket: []byte{1}, RawRspPacket: []byte{2}, TraceID: "701", SpanID: "11", FatherSpanID: "10", PayloadJSON: datatypes.JSON(`{"req":{"actionId":2000101},"rsp":{"ret":0}}`)},
	} {
		if err := db.Create(r).Error; err != nil {
			t.Fatal(err)
		}
	}
	raw16 := make([]byte, 16)
	binary.LittleEndian.PutUint32(raw16[8:12], uint32(2000101))
	ev := models.ContractEventRecord{
		ID: 991, OccurredAt: time.Unix(0, t0+int64(100*time.Millisecond)).UTC(), ProductID: prod.ID, SessionID: sess.ID,
		Topic: models.DefaultTopicMSCParaEvent, Side: models.EventSidePub, PayloadBytes: raw16, PayloadSHA256: "sha-zz-991",
		PayloadJSON: datatypes.JSON(`{"errorCode":0,"actionId":2000101,"isCancelled":0}`), TraceID: "700",
		Correlation: datatypes.JSON(`{"actionId":2000101}`), PID: 12000, ProcessName: "sc_proc", BindingID: &binding.ID,
	}
	if err := db.Create(&ev).Error; err != nil {
		t.Fatal(err)
	}

	// 1. 仅绑定 Periodic 时，Zigzag 必须产出明确警告而非静默
	plans, _, warns, err := SuggestEventInjectionPlans(db, prod.ID, sess.ID, []uint64{1313, 1371})
	if err != nil {
		t.Fatal(err)
	}
	if len(plans) != 0 || len(warns) == 0 || !strings.Contains(warns[0], "#3 (ID:1371, WALGetResultZigzagScanA)") {
		t.Fatalf("仅绑 Periodic 时 Zigzag 应产出带 seq_no 与记录 ID 的警告: plans=%v warns=%v", plans, warns)
	}

	// 2. 扩为多值后，Zigzag 必须产出事件注入计划且零警告
	if err := db.Model(&binding).Update("entry_operation", "WALGetResultPeriodicScanA,WALGetResultZigzagScanA").Error; err != nil {
		t.Fatal(err)
	}
	plans2, _, warns2, err := SuggestEventInjectionPlans(db, prod.ID, sess.ID, []uint64{1313, 1371})
	if err != nil {
		t.Fatal(err)
	}
	if len(plans2) != 1 || plans2[0].PreconditionItemID != 1313 || plans2[0].TargetRecordID != 1371 || len(warns2) != 0 {
		t.Fatalf("多值绑定后 Zigzag 应产出 1 条计划且零警告: plans=%+v warns=%v", plans2, warns2)
	}
	closure, err := BuildReplayClosurePreview(db, sess.ID, 1371)
	if err != nil || len(closure.EventInjectionPlans) != 1 || len(closure.StatefulTopics) != 1 {
		t.Fatalf("多值绑定后闭包预览异常: closure=%+v err=%v", closure, err)
	}
	discovered, err := DiscoverSessionActionResultEntryOps(db, prod.ID, sess.ID, procWAL.ID)
	if err != nil || len(discovered) != 1 || discovered[0].Operation != "WALGetResultZigzagScanA" {
		t.Fatalf("DiscoverSessionActionResultEntryOps 异常: %+v err=%v", discovered, err)
	}
}

func TestFormatRecordRef_WithAndWithoutSeqNo(t *testing.T) {
	rec := &models.RpcRecord{ID: 1381, SeqNo: 8, Operation: "WALGetResultObliqueScanA"}
	if got := formatRecordRef(rec, rec.ID, true); got != "#8 (ID:1381, WALGetResultObliqueScanA)" {
		t.Fatalf("got %q", got)
	}
	if got := formatRecordRef(rec, rec.ID, false); got != "#8 (ID:1381)" {
		t.Fatalf("got %q", got)
	}
	noSeq := &models.RpcRecord{ID: 1381, SeqNo: 0, Operation: "WALGetResultObliqueScanA"}
	if got := formatRecordRef(noSeq, noSeq.ID, true); got != "ID:1381 (WALGetResultObliqueScanA)" {
		t.Fatalf("got %q", got)
	}
	if got := formatRecordRef(nil, 1381, false); got != "ID:1381" {
		t.Fatalf("got %q", got)
	}
}

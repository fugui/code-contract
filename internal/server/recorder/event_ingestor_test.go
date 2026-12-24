package recorder

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"code-contract/internal/testutil"
	"code-contract/models"
	"code-contract/pkg/agentproto"
)

func TestParseAndBuildContractEventRecord_16BLayoutAndDataWithTrace(t *testing.T) {
	raw16 := make([]byte, 16)
	binary.LittleEndian.PutUint64(raw16[0:8], 0)
	binary.LittleEndian.PutUint32(raw16[8:12], uint32(1000113))
	binary.LittleEndian.PutUint32(raw16[12:16], 0)

	wire := append([]byte{0x0a, 0x10}, raw16...)
	wire = append(wire, 0x10, 0x34, 0x18, 0x02, 0x20, 0x01)

	// 场景 1: Agent 已预解包 PayloadBytes，无绑定回退至默认模板 (MSC_PARA_EVENT)
	frame := agentproto.ContractEventFrame{
		Topic:            "MSC_PARA_EVENT",
		Side:             "PUB",
		RawDataWithTrace: wire,
		PayloadBytes:     raw16,
		TraceID:          0x34,
		SpanID:           2,
		FatherSpanID:     1,
		PID:              11697,
		ProcessName:      "sc_proc",
		TenantRoot:       "/opt/tenant_a",
		CapturedAtNs:     1734400000000000000,
	}
	rec, err := BuildContractEventRecord(9, 88, frame, nil)
	if err != nil {
		t.Fatalf("BuildContractEventRecord failed: %v", err)
	}
	if rec.ProductID != 9 || rec.SessionID != 88 || rec.Topic != "MSC_PARA_EVENT" || rec.Side != models.EventSidePub {
		t.Fatalf("unexpected record metadata: %+v", rec)
	}
	if rec.TraceID != "52" || rec.SpanID != "2" || rec.FatherSpanID != "1" {
		t.Fatalf("unexpected trace strings: trace=%s span=%s father=%s", rec.TraceID, rec.SpanID, rec.FatherSpanID)
	}
	var corr map[string]any
	if err := json.Unmarshal(rec.Correlation, &corr); err != nil {
		t.Fatalf("unmarshal correlation failed: %v", err)
	}
	if int(corr["actionId"].(float64)) != 1000113 {
		t.Fatalf("correlation.actionId = %#v, want 1000113", corr["actionId"])
	}

	// 场景 2: 仅提供 RawDataWithTrace (未预解包 PayloadBytes)，ESC_PARA_EVENT 兄弟绑定
	frame2 := agentproto.ContractEventFrame{
		Topic:            "ESC_PARA_EVENT",
		Side:             "PUB",
		RawDataWithTrace: wire,
		PID:              11697,
		CapturedAtNs:     1734400000000000001,
	}
	rec2, err := BuildContractEventRecord(9, 88, frame2, nil)
	if err != nil {
		t.Fatalf("BuildContractEventRecord ESC_PARA_EVENT failed: %v", err)
	}
	if len(rec2.PayloadBytes) != 16 || rec2.TraceID != "52" {
		t.Fatalf("expected wire unwrap of 16B payload and traceId=52, got len=%d trace=%s", len(rec2.PayloadBytes), rec2.TraceID)
	}

	// 场景 3 (S1): 即使旧版 Agent 上报了小于 2020 年的 ktime (如 999999 ns)，BuildContractEventRecord 必须兜底为当前时间，严禁落入 1970 年代分区
	frameKtime := agentproto.ContractEventFrame{
		Topic:            "MSC_PARA_EVENT",
		Side:             "PUB",
		RawDataWithTrace: wire,
		UID:              1006,
		CapturedAtNs:     999999,
	}
	rec3, err := BuildContractEventRecord(9, 88, frameKtime, nil)
	if err != nil {
		t.Fatalf("BuildContractEventRecord ktime fallback failed: %v", err)
	}
	if rec3.OccurredAt.Year() < 2024 || rec3.OccurredAt.After(time.Now().UTC().Add(time.Minute)) {
		t.Fatalf("S1 guard failed: occurred_at=%v should be clamped to current wall clock", rec3.OccurredAt)
	}
	if rec3.UID != 1006 {
		t.Fatalf("expected UID=1006 propagated, got %d", rec3.UID)
	}
}

func TestReconcileEventActionIDs_MatchesAndDetectsDelta(t *testing.T) {
	eventIDs := []int32{1000110, 1000111, 1000112, 1000113}
	rpcIDs := []int32{1000110, 1000111, 1000112, 1000113}

	summary := ReconcileActionIDLists("MSC_PARA_EVENT", eventIDs, rpcIDs)
	if summary.PubCount != 4 || summary.RpcActionCount != 4 || summary.MatchedCount != 4 || summary.Delta != 0 {
		t.Fatalf("expected zero delta match, got %+v", summary)
	}

	// 缺少 1 个事件时计算 delta = -1 并列出 missing_rpc_action_ids
	summaryMiss := ReconcileActionIDLists("MSC_PARA_EVENT", []int32{1000110, 1000111, 1000112}, rpcIDs)
	if summaryMiss.Delta != -1 || len(summaryMiss.MissingRPCActionIDs) != 1 || summaryMiss.MissingRPCActionIDs[0] != 1000113 {
		t.Fatalf("unexpected miss summary: %+v", summaryMiss)
	}
}

func TestExtractSCQueueActionRepActionIDs(t *testing.T) {
	payloads := []string{
		`{"actionids":[1000110,1000111]}`,
		`{"action_ids":["1000112",1000113]}`,
		`{"actionId":1000114}`,
		// 真实 SCQueueActionRep 同名嵌套对象 + 数组包对象 + 去重 + 非法小数/超 int32 边界过滤
		`{"actionIds":{"actionIds":[1000026,1000110,12.5,3000000000],"ret":0}}`,
		`{"actionIds":[{"actionId":1000027},{"action_ids":["1000028","9999999999"]}]}`,
	}
	got := ExtractActionIDsFromPayloads(payloads)
	want := []int32{1000026, 1000027, 1000028, 1000110, 1000111, 1000112, 1000113, 1000114}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("expected %v extracted actionIds, got %v", want, got)
	}
}

func TestEventIngestor_IngestPayload_PostgresOnConflict7Cols(t *testing.T) {
	db := testutil.SetupContractDB(t)
	if err := (&models.EventPartitionManager{}).EnsureParentTable(db); err != nil {
		t.Fatalf("ensure contract_event_records parent table: %v", err)
	}

	const productID uint = 42
	const versionID uint = 7
	const sessionID uint64 = 9001

	arch := models.ArchProcess{
		ProductID: productID,
		Code:      "sc_onconflict",
		Name:      "SCOnConflict",
	}
	if err := db.Create(&arch).Error; err != nil {
		t.Fatalf("create arch process: %v", err)
	}
	agt := models.Agent{
		ProductID: productID,
		Name:      "agt-onconflict",
		Endpoint:  "http://127.0.0.1:18080",
		Scope:     models.ScopeShared,
		Status:    models.AgentStatusOnline,
	}
	if err := db.Create(&agt).Error; err != nil {
		t.Fatalf("create agent: %v", err)
	}

	uid := uint32(1006)
	p1 := models.Process{
		AgentID:       agt.ID,
		ArchProcessID: arch.ID,
		Name:          "sc-proc-1",
		CSGEndpoint:   "tcp://127.0.0.1:31001",
		ResolvedPID:   21001,
		ResolvedUID:   &uid,
	}
	p2 := models.Process{
		AgentID:       agt.ID,
		ArchProcessID: arch.ID,
		Name:          "sc-proc-2",
		CSGEndpoint:   "tcp://127.0.0.1:31002",
		ResolvedPID:   21002,
		ResolvedUID:   &uid,
	}
	if err := db.Create(&p1).Error; err != nil {
		t.Fatalf("create p1: %v", err)
	}
	if err := db.Create(&p2).Error; err != nil {
		t.Fatalf("create p2: %v", err)
	}

	subArch := models.ArchProcess{ProductID: productID, Code: "ARCH_WAL_SUB", Name: "wal-sub"}
	if err := db.Create(&subArch).Error; err != nil {
		t.Fatalf("create sub arch: %v", err)
	}
	binding := models.ContractEventBinding{
		ProductID:           productID,
		VersionID:           versionID,
		Topic:               models.DefaultTopicMSCParaEvent,
		PublisherProcessID:  &arch.ID,
		SubscriberProcessID: &subArch.ID,
		CorrelationField:    models.DefaultActionResultCorrelationField,
		CorrelationOffset:   models.IntPtr(models.DefaultActionResultCorrelationOffset),
		PayloadSchema:       models.DefaultActionResultSchema,
		Status:              models.EventBindingStatusEnabled,
		Enabled:             true,
		Stateful:            true,
	}
	if err := db.Create(&binding).Error; err != nil {
		t.Fatalf("create binding: %v", err)
	}

	raw16 := make([]byte, 16)
	binary.LittleEndian.PutUint32(raw16[8:12], 1000888)
	capturedAtNs := time.Now().UTC().Truncate(time.Microsecond).UnixNano()

	makeEnvelope := func(proc models.Process, procArchID uint64, side string, sourceSeq uint64, verifiedPubArchID uint64) (agentproto.EnvelopeHeader, []byte, []agentproto.ProcessDiagStatus) {
		frame := agentproto.ContractEventFrame{
			Topic:          models.DefaultTopicMSCParaEvent,
			BindingIDs:     []uint64{binding.ID},
			SourceSeq:      sourceSeq,
			Side:           side,
			EnvelopeStatus: agentproto.EnvelopeStatusOK,
			PayloadBytes:   raw16,
			TraceID:        123456,
			SpanID:         2,
			FatherSpanID:   1,
			PID:            proc.ResolvedPID,
			UID:            uid,
			ProcessName:    proc.Name,
			CapturedAtNs:   capturedAtNs,
		}
		envBytes, err := agentproto.EncodeContractEventEnvelope(sessionID, proc.ID, frame)
		if err != nil {
			t.Fatalf("encode envelope: %v", err)
		}
		hdr, payload, err := agentproto.UnmarshalEnvelope(envBytes)
		if err != nil {
			t.Fatalf("unmarshal envelope: %v", err)
		}
		hdr.CapturedPID = proc.ResolvedPID
		uidCopy := uid
		receipts := []agentproto.ProcessDiagStatus{
			{
				ProcessID:   proc.ID,
				Status:      "EVENT_MOUNTED",
				ResolvedPID: proc.ResolvedPID,
				ResolvedUID: &uidCopy,
				EventTarget: &agentproto.EventTarget{
					ProcessID:               proc.ID,
					ArchProcessID:           procArchID,
					Endpoint:                proc.CSGEndpoint,
					Topics:                  []string{models.DefaultTopicMSCParaEvent},
					BindingIDs:              map[string][]uint64{models.DefaultTopicMSCParaEvent: {binding.ID}},
					Side:                    side,
					VerifiedPublisherArchID: verifiedPubArchID,
				},
			},
		}
		return hdr, payload, receipts
	}

	ing := NewEventIngestor(db)
	ctx := context.Background()

	assertCount := func(want int64) {
		t.Helper()
		var cnt int64
		if err := db.Model(&models.ContractEventRecord{}).Where("session_id = ?", sessionID).Count(&cnt).Error; err != nil {
			t.Fatalf("count contract_event_records: %v", err)
		}
		if cnt != want {
			t.Fatalf("contract_event_records count = %d, want %d", cnt, want)
		}
	}

	// 1. 首次写入 (p1, PUB) -> 成功，计数 1
	hdr, payload, receipts := makeEnvelope(p1, arch.ID, models.EventSidePub, 1, 0)
	if err := ing.IngestPayload(ctx, productID, versionID, sessionID, agt.ID, hdr, payload, receipts); err != nil {
		t.Fatalf("first ingest (p1, PUB) failed: %v", err)
	}
	assertCount(1)

	// 2. 重复写入相同 8 键 (p1, PUB, source_seq=1) -> 幂等忽略，计数仍为 1
	if err := ing.IngestPayload(ctx, productID, versionID, sessionID, agt.ID, hdr, payload, receipts); err != nil {
		t.Fatalf("duplicate ingest (p1, PUB) failed: %v", err)
	}
	assertCount(1)

	// 3. 相同 6 键但不同 side (pSub, DELIVER) 且携带独立核实发布者 -> 不误冲突，计数增至 2
	pSub := models.Process{AgentID: agt.ID, ArchProcessID: subArch.ID, Name: "wal-sub-proc", CSGEndpoint: "127.0.0.1:31802", ResolvedPID: 4003, ResolvedUID: &uid}
	if err := db.Create(&pSub).Error; err != nil {
		t.Fatalf("create pSub: %v", err)
	}
	hdrUnverified, payloadUnverified, receiptsUnverified := makeEnvelope(pSub, subArch.ID, models.EventSideDeliver, 2, 0)
	if err := ing.IngestPayload(ctx, productID, versionID, sessionID, agt.ID, hdrUnverified, payloadUnverified, receiptsUnverified); err == nil {
		t.Fatalf("expected unverified DELIVER without VerifiedPublisherArchID to be rejected")
	}
	hdrDeliv, payloadDeliv, receiptsDeliv := makeEnvelope(pSub, subArch.ID, models.EventSideDeliver, 2, arch.ID)
	if err := ing.IngestPayload(ctx, productID, versionID, sessionID, agt.ID, hdrDeliv, payloadDeliv, receiptsDeliv); err != nil {
		t.Fatalf("ingest (pSub, DELIVER) failed: %v", err)
	}
	assertCount(2)

	// 4. 相同 6 键与 side=PUB 但不同 process_id (p2, PUB) -> 不误冲突，计数增至 3
	hdrP2, payloadP2, receiptsP2 := makeEnvelope(p2, arch.ID, models.EventSidePub, 3, 0)
	if err := ing.IngestPayload(ctx, productID, versionID, sessionID, agt.ID, hdrP2, payloadP2, receiptsP2); err != nil {
		t.Fatalf("ingest (p2, PUB) failed: %v", err)
	}
	assertCount(3)

	var recs []models.ContractEventRecord
	if err := db.Where("session_id = ?", sessionID).Order("id ASC").Find(&recs).Error; err != nil {
		t.Fatalf("query contract_event_records: %v", err)
	}
	gotPairs := make(map[string]bool, len(recs))
	for _, r := range recs {
		gotPairs[fmt.Sprintf("%s:%d", r.Side, r.ProcessID)] = true
	}
	wantPairs := []string{
		fmt.Sprintf("%s:%d", models.EventSidePub, p1.ID),
		fmt.Sprintf("%s:%d", models.EventSideDeliver, pSub.ID),
		fmt.Sprintf("%s:%d", models.EventSidePub, p2.ID),
	}
	for _, wp := range wantPairs {
		if !gotPairs[wp] {
			t.Fatalf("missing expected (side:process_id) pair %s, got %+v", wp, gotPairs)
		}
	}
}

func TestADR46_C1a_DeliverProvenanceGuardAndDedup(t *testing.T) {
	ddl := (&models.EventPartitionManager{}).EventParentTableDDL()
	for _, want := range []string{
		"source_seq BIGINT NOT NULL DEFAULT 0",
		"subscriber_arch_process_id BIGINT NOT NULL DEFAULT 0",
		"(session_id, side, process_id, topic, trace_id, payload_sha256, occurred_at, source_seq)",
		"indexdef NOT LIKE '%source_seq%'",
	} {
		if !strings.Contains(ddl, want) {
			t.Fatalf("EventParentTableDDL missing %q", want)
		}
	}

	db := testutil.SetupContractDB(t)
	uid := uint32(1006)
	const productID uint = 78
	const versionID uint = 1
	const sessionID uint64 = 99002

	pubArch := models.ArchProcess{ProductID: productID, Code: "ARCH_C1A_PUB", Name: "sc-pub"}
	subArch := models.ArchProcess{ProductID: productID, Code: "ARCH_C1A_SUB", Name: "wal-sub"}
	if err := db.Create(&pubArch).Error; err != nil {
		t.Fatalf("create pubArch: %v", err)
	}
	if err := db.Create(&subArch).Error; err != nil {
		t.Fatalf("create subArch: %v", err)
	}
	agt := models.Agent{ProductID: productID, Name: "agt-c1a", Endpoint: "http://127.0.0.1:19802", Scope: models.ScopeShared, Status: models.AgentStatusOnline}
	if err := db.Create(&agt).Error; err != nil {
		t.Fatalf("create agt: %v", err)
	}
	subProc := models.Process{AgentID: agt.ID, ArchProcessID: subArch.ID, Name: "wal-sub", CSGEndpoint: "127.0.0.1:31810", ResolvedPID: 5001, ResolvedUID: &uid}
	if err := db.Create(&subProc).Error; err != nil {
		t.Fatalf("create subProc: %v", err)
	}
	binding := models.ContractEventBinding{
		ProductID:           productID,
		VersionID:           versionID,
		Topic:               models.DefaultTopicESCParaEvent,
		PublisherProcessID:  &pubArch.ID,
		SubscriberProcessID: &subArch.ID,
		CorrelationField:    models.DefaultActionResultCorrelationField,
		CorrelationOffset:   models.IntPtr(models.DefaultActionResultCorrelationOffset),
		PayloadSchema:       models.DefaultActionResultSchema,
		Status:              models.EventBindingStatusEnabled,
		Enabled:             true,
		Stateful:            true,
	}
	if err := db.Create(&binding).Error; err != nil {
		t.Fatalf("create binding: %v", err)
	}

	raw16 := make([]byte, 16)
	binary.LittleEndian.PutUint32(raw16[8:12], 2000001)
	ts := time.Now().UTC().Truncate(time.Microsecond).UnixNano()

	build := func(seq uint64, verifiedPub uint64) (agentproto.EnvelopeHeader, []byte, []agentproto.ProcessDiagStatus) {
		f := agentproto.ContractEventFrame{
			Topic:          models.DefaultTopicESCParaEvent,
			BindingIDs:     []uint64{binding.ID},
			SourceSeq:      seq,
			Side:           models.EventSideDeliver,
			EnvelopeStatus: agentproto.EnvelopeStatusOK,
			PayloadBytes:   raw16,
			TraceID:        50001,
			SpanID:         99,
			PID:            subProc.ResolvedPID,
			UID:            uid,
			ProcessName:    subProc.Name,
			CapturedAtNs:   ts,
		}
		env, err := agentproto.EncodeContractEventEnvelope(sessionID, subProc.ID, f)
		if err != nil {
			t.Fatalf("encode: %v", err)
		}
		hdr, payload, err := agentproto.UnmarshalEnvelope(env)
		if err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		hdr.CapturedPID = subProc.ResolvedPID
		uidCopy := uid
		diags := []agentproto.ProcessDiagStatus{{
			ProcessID:   subProc.ID,
			Status:      "EVENT_MOUNTED",
			ResolvedPID: subProc.ResolvedPID,
			ResolvedUID: &uidCopy,
			EventTarget: &agentproto.EventTarget{
				ProcessID:               subProc.ID,
				ArchProcessID:           subArch.ID,
				Endpoint:                subProc.CSGEndpoint,
				Topics:                  []string{models.DefaultTopicESCParaEvent},
				BindingIDs:              map[string][]uint64{models.DefaultTopicESCParaEvent: {binding.ID}},
				Side:                    models.EventSideDeliver,
				VerifiedPublisherArchID: verifiedPub,
			},
		}}
		return hdr, payload, diags
	}

	ing := NewEventIngestor(db)
	ctx := context.Background()

	// 1. 无独立核实发布者 (0) -> 拒收
	h0, p0, d0 := build(1, 0)
	if err := ing.IngestPayload(ctx, productID, versionID, sessionID, agt.ID, h0, p0, d0); err == nil {
		t.Fatal("expected DELIVER without VerifiedPublisherArchID to fail")
	}
	// 2. 将订阅者误填为发布者 -> 拒收
	hSub, pSub, dSub := build(2, subArch.ID)
	if err := ing.IngestPayload(ctx, productID, versionID, sessionID, agt.ID, hSub, pSub, dSub); err == nil {
		t.Fatal("expected DELIVER with subscriber filled as publisher to fail")
	}
	// 3. 合法核实回执连发 2 条同一微秒同一载荷不同 source_seq -> 两条均保留且三元组身份分离
	for _, seq := range []uint64{10, 11} {
		h, p, d := build(seq, pubArch.ID)
		if err := ing.IngestPayload(ctx, productID, versionID, sessionID, agt.ID, h, p, d); err != nil {
			t.Fatalf("valid DELIVER seq=%d failed: %v", seq, err)
		}
	}
	var got []models.ContractEventRecord
	if err := db.Where("session_id = ?", sessionID).Order("source_seq ASC").Find(&got).Error; err != nil {
		t.Fatalf("query: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 identical DELIVER rows preserved by source_seq, got %d", len(got))
	}
	for i, r := range got {
		if r.ProcessID != subProc.ID || r.SubscriberArchProcessID != subArch.ID || r.PublisherArchProcessID != pubArch.ID {
			t.Fatalf("row %d identity triple mismatch: proc=%d sub=%d pub=%d", i, r.ProcessID, r.SubscriberArchProcessID, r.PublisherArchProcessID)
		}
	}
	if got[0].SourceSeq != 10 || got[1].SourceSeq != 11 {
		t.Fatalf("unexpected source_seq values: %d, %d", got[0].SourceSeq, got[1].SourceSeq)
	}
}

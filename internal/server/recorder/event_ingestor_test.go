package recorder

import (
	"encoding/binary"
	"encoding/json"
	"reflect"
	"testing"
	"time"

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

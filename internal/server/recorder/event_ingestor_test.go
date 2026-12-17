package recorder

import (
	"encoding/binary"
	"encoding/json"
	"testing"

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
	}
	got := ExtractActionIDsFromPayloads(payloads)
	if len(got) != 5 {
		t.Fatalf("expected 5 extracted actionIds, got %v", got)
	}
}

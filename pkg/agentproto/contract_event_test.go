package agentproto

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestContractEvent_EnvelopeRoundtripAndConstants(t *testing.T) {
	if EventContractEvent != uint8(0x09) {
		t.Fatalf("EventContractEvent = 0x%02x, want 0x09", EventContractEvent)
	}
	// 确认不占用 ADR-22 传输驱动 Cap* 位图
	if CapDiscover != 1 || CapCapture != 2 || CapInject != 4 || CapStub != 8 {
		t.Fatalf("ADR-22 Cap* bitmap modified unexpectedly: %d %d %d %d", CapDiscover, CapCapture, CapInject, CapStub)
	}

	raw16 := []byte{
		0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, // errorCode = 0
		0x41, 0x42, 0x0f, 0x00, // actionId = 1000001
		0x00, 0x00, 0x00, 0x00, // isCancelled = 0
	}
	frame := ContractEventFrame{
		Topic:            "MSC_PARA_EVENT",
		Side:             "PUB",
		RawDataWithTrace: append([]byte{0x0a, 0x10}, raw16...),
		PayloadBytes:     raw16,
		TraceID:          0x34,
		SpanID:           2,
		FatherSpanID:     1,
		PID:              11697,
		TID:              11698,
		ProcessName:      "sc_proc",
		TenantRoot:       "/opt/tenant_a",
		UID:              1006,
		Truncated:        false,
		OrigLen:          24,
		CapturedAtNs:     1734400000123456789,
	}

	envBytes, err := EncodeContractEventEnvelope(88, 12, frame)
	if err != nil {
		t.Fatalf("EncodeContractEventEnvelope failed: %v", err)
	}
	hdr, payload, err := UnmarshalEnvelope(envBytes)
	if err != nil {
		t.Fatalf("UnmarshalEnvelope failed: %v", err)
	}
	if hdr.EventType != EventContractEvent {
		t.Fatalf("hdr.EventType = 0x%02x, want 0x09", hdr.EventType)
	}
	if hdr.SessionOrTaskID != 88 || hdr.ProcessID != 12 || hdr.CapturedPID != 11697 {
		t.Fatalf("unexpected header metadata: %+v", hdr)
	}
	decoded, err := DecodeContractEventPayload(payload)
	if err != nil {
		t.Fatalf("DecodeContractEventPayload failed: %v", err)
	}
	if decoded.Topic != frame.Topic || decoded.Side != "PUB" {
		t.Fatalf("topic/side mismatch: %+v", decoded)
	}
	if !bytes.Equal(decoded.PayloadBytes, raw16) {
		t.Fatalf("payload bytes mismatch: %x != %x", decoded.PayloadBytes, raw16)
	}
	if decoded.TraceID != 0x34 || decoded.SpanID != 2 || decoded.FatherSpanID != 1 {
		t.Fatalf("trace context mismatch: %+v", decoded)
	}
}

func TestHandshakeResp_ContractEventJSON(t *testing.T) {
	resp := HandshakeResp{
		AgentVersion:    "1.0.0",
		ProtocolVersion: ProtocolVersion,
		ContractEvent: &ContractEventCapability{
			Supported:   true,
			ProbeReady:  true,
			InjectReady: false,
			MountPoints: []string{"PUBSUB_ProduceDataOneWay"},
		},
	}
	b, err := json.Marshal(resp)
	if err != nil {
		t.Fatalf("marshal HandshakeResp failed: %v", err)
	}
	var raw map[string]any
	if err := json.Unmarshal(b, &raw); err != nil {
		t.Fatalf("unmarshal HandshakeResp raw failed: %v", err)
	}
	ce, ok := raw["contract_event"].(map[string]any)
	if !ok {
		t.Fatalf("expected top-level contract_event object in HandshakeResp: %s", string(b))
	}
	if ce["supported"] != true || ce["probe_ready"] != true || ce["inject_ready"] != false {
		t.Fatalf("unexpected contract_event fields: %#v", ce)
	}

	var roundtrip HandshakeResp
	if err := json.Unmarshal(b, &roundtrip); err != nil {
		t.Fatalf("unmarshal HandshakeResp struct failed: %v", err)
	}
	if roundtrip.ContractEvent == nil || len(roundtrip.ContractEvent.MountPoints) != 1 || roundtrip.ContractEvent.MountPoints[0] != "PUBSUB_ProduceDataOneWay" {
		t.Fatalf("roundtrip contract_event mismatch: %+v", roundtrip.ContractEvent)
	}
}

func TestSyncMonitorReq_BackwardCompatibilityAndDigestUnchanged(t *testing.T) {
	legacyJSON := `{"session_id":42,"max_frame_bytes":4096,"max_buffer_bytes":65536,"processes":[{"process_id":1,"listen_port":8001,"cmd_pattern":"wal","downstreams":[]}]}`
	var req SyncMonitorReq
	if err := json.Unmarshal([]byte(legacyJSON), &req); err != nil {
		t.Fatalf("unmarshal legacy SyncMonitorReq failed: %v", err)
	}
	if req.SessionID != 42 || len(req.EventTopics) != 0 || len(req.EventTargetPIDs) != 0 {
		t.Fatalf("unexpected legacy decode: %+v", req)
	}

	specsNoTopics := []ProcessMonitorSpec{{ProcessID: 1, ListenPort: 8001, CmdPattern: "wal"}}
	specsWithTopics := []ProcessMonitorSpec{{ProcessID: 1, ListenPort: 8001, CmdPattern: "wal", EventTopics: []string{"MSC_PARA_EVENT"}}}
	if ComputeArmedDigest(specsNoTopics) != ComputeArmedDigest(specsWithTopics) {
		t.Fatalf("EventTopics must not mutate ComputeArmedDigest")
	}
}

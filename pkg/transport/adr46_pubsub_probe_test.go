package transport_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"testing"

	"code-contract/pkg/agentproto"
	"code-contract/pkg/ebpf"
	"code-contract/pkg/transport"
)

func buildDataWithTraceWire(raw []byte, traceID, spanID, fatherSpanID uint64) []byte {
	var out []byte
	if len(raw) > 0 {
		out = append(out, 0x0a)
		out = appendVarint(out, uint64(len(raw)))
		out = append(out, raw...)
	}
	if traceID != 0 {
		out = append(out, 0x10)
		out = appendVarint(out, traceID)
	}
	if spanID != 0 {
		out = append(out, 0x18)
		out = appendVarint(out, spanID)
	}
	if fatherSpanID != 0 {
		out = append(out, 0x20)
		out = appendVarint(out, fatherSpanID)
	}
	return out
}

func appendVarint(b []byte, v uint64) []byte {
	var tmp [10]byte
	n := binary.PutUvarint(tmp[:], v)
	return append(b, tmp[:n]...)
}

func TestADR46_AuthorizationMatrix_SelfPubSubAndAutoHealIsolation(t *testing.T) {
	attached := map[ebpf.PubsubLinkKey]*fakeCloser{}
	ctrl := transport.NewPubsubCaptureController(transport.PubsubCaptureConfig{
		AttachHookEx: func(pid uint32, hook ebpf.PubsubHookKind, _ []string) (io.Closer, error) {
			c := &fakeCloser{}
			attached[ebpf.PubsubLinkKey{PID: pid, Hook: hook}] = c
			return c, nil
		},
	})

	uid := uint32(1001)
	var contractFrames []agentproto.ContractEventFrame
	var obsFrames []agentproto.PubsubObservationFrame

	contractSink := transport.FrameSinkFunc(func(h agentproto.EnvelopeHeader, payload []byte) error {
		if h.EventType != agentproto.EventContractEvent {
			t.Fatalf("unexpected contract sink event type 0x%02x", h.EventType)
		}
		f, err := agentproto.DecodeContractEventPayload(payload)
		if err != nil {
			return err
		}
		contractFrames = append(contractFrames, f)
		return nil
	})
	obsSink := transport.FrameSinkFunc(func(h agentproto.EnvelopeHeader, payload []byte) error {
		if h.EventType != agentproto.EventPubsubObservation {
			t.Fatalf("unexpected obs sink event type 0x%02x", h.EventType)
		}
		f, err := agentproto.DecodePubsubObservationPayload(payload)
		if err != nil {
			return err
		}
		obsFrames = append(obsFrames, f)
		return nil
	})

	// PID 101: explicitly selected process with contract PUB binding on "MSC_PARA_EVENT" + blind PUB/SUB
	// PID 202: auto_publisher_heal ONLY (contract PUB on "ESC_PARA_EVENT", NEVER blind, NEVER P-2!)
	_, err := ctrl.StartSession(context.Background(), 55, transport.PubsubSessionOptions{
		BlindObservation: true,
		ContractTargets: []agentproto.EventTarget{
			{ProcessID: 10, ArchProcessID: 100, PIDs: []uint32{101}, ExpectedUID: &uid, Topics: []string{"MSC_PARA_EVENT"}, BindingIDs: map[string][]uint64{"MSC_PARA_EVENT": {1}}},
			{ProcessID: 20, ArchProcessID: 200, PIDs: []uint32{202}, ExpectedUID: &uid, Topics: []string{"ESC_PARA_EVENT"}, BindingIDs: map[string][]uint64{"ESC_PARA_EVENT": {2}}, Source: "auto_publisher_heal"},
		},
		ObservationTargets: []agentproto.ObservationTarget{
			{ProcessID: 10, ArchProcessID: 100, PIDs: []uint32{101}, ExpectedUID: &uid, AllowPub: true, AllowSub: true},
		},
		ContractSink:    contractSink,
		ObservationSink: obsSink,
	})
	if err != nil {
		t.Fatalf("StartSession failed: %v", err)
	}

	// Verify auto_publisher_heal PID 202 ONLY attached P-1, NEVER P-2!
	if attached[ebpf.PubsubLinkKey{PID: 202, Hook: ebpf.PubsubHookProduceOneWay}] == nil {
		t.Fatal("auto_publisher_heal PID 202 must attach P-1")
	}
	if attached[ebpf.PubsubLinkKey{PID: 202, Hook: ebpf.PubsubHookSubscribePassive}] != nil {
		t.Fatal("auto_publisher_heal PID 202 MUST NEVER attach P-2")
	}
	// Verify explicitly selected PID 101 attached BOTH P-1 and P-2
	if attached[ebpf.PubsubLinkKey{PID: 101, Hook: ebpf.PubsubHookProduceOneWay}] == nil ||
		attached[ebpf.PubsubLinkKey{PID: 101, Hook: ebpf.PubsubHookSubscribePassive}] == nil {
		t.Fatal("explicit blind PID 101 must attach both P-1 and P-2")
	}

	wire := buildDataWithTraceWire([]byte{1, 2, 3, 4}, 0x7f1f8cd13f88, 0x8cd14070, 0x7f1f)

	// Self-pub / self-sub on PID 101 topic "MSC_PARA_EVENT":
	// PUB -> 0x09 contract ONLY (NOT duplicated into 0x0A)
	ctrl.HandleRawEvent(ebpf.PubsubUprobeEvent{SessionID: 55, ProcessID: 10, PID: 101, UID: uid, Side: ebpf.PubsubSidePub, Topic: "MSC_PARA_EVENT", Data: wire})
	// DELIVER -> 0x0A observation ONLY
	ctrl.HandleRawEvent(ebpf.PubsubUprobeEvent{SessionID: 55, ProcessID: 10, PID: 101, UID: uid, Side: ebpf.PubsubSideDeliver, Topic: "MSC_PARA_EVENT", Data: wire})
	// Other PUB on PID 101 -> 0x0A observation
	ctrl.HandleRawEvent(ebpf.PubsubUprobeEvent{SessionID: 55, ProcessID: 10, PID: 101, UID: uid, Side: ebpf.PubsubSidePub, Topic: "UNKNOWN_TOPIC", Data: wire})

	// auto_publisher_heal PID 202:
	// Authorized contract topic -> 0x09
	ctrl.HandleRawEvent(ebpf.PubsubUprobeEvent{SessionID: 55, ProcessID: 20, PID: 202, UID: uid, Side: ebpf.PubsubSidePub, Topic: "ESC_PARA_EVENT", Data: wire})
	// Unauthorized topic on auto_publisher_heal -> MUST be dropped (neither 0x09 nor 0x0A!)
	ctrl.HandleRawEvent(ebpf.PubsubUprobeEvent{SessionID: 55, ProcessID: 20, PID: 202, UID: uid, Side: ebpf.PubsubSidePub, Topic: "SECRET_OTHER_TOPIC", Data: wire})
	ctrl.HandleRawEvent(ebpf.PubsubUprobeEvent{SessionID: 55, ProcessID: 20, PID: 202, UID: uid, Side: ebpf.PubsubSideDeliver, Topic: "ESC_PARA_EVENT", Data: wire})

	if len(contractFrames) != 2 {
		t.Fatalf("expected 2 contract frames (MSC on 101, ESC on 202), got %d", len(contractFrames))
	}
	if len(obsFrames) != 2 {
		t.Fatalf("expected 2 obs frames (DELIVER MSC on 101, PUB UNKNOWN on 101), got %d: %+v", len(obsFrames), obsFrames)
	}
	if obsFrames[0].Side != "DELIVER" || obsFrames[0].Topic != "MSC_PARA_EVENT" || obsFrames[1].Side != "PUB" || obsFrames[1].Topic != "UNKNOWN_TOPIC" {
		t.Fatalf("unexpected obs routing: %+v", obsFrames)
	}
	// V-5 trace verification
	if obsFrames[0].TraceID != 0x7f1f8cd13f88 || obsFrames[0].SpanID != 0x8cd14070 || obsFrames[0].FatherSpanID != 0x7f1f {
		t.Fatalf("V-5 trace mismatch: %+v", obsFrames[0])
	}
	_ = ctrl.StopCapture(context.Background())
}

func TestADR46_EnvelopeStatus_OK_EmptyRaw_DecodeFailed(t *testing.T) {
	ctrl := transport.NewPubsubCaptureController(transport.PubsubCaptureConfig{
		AttachHookEx: func(uint32, ebpf.PubsubHookKind, []string) (io.Closer, error) { return &fakeCloser{}, nil },
	})
	var obs []agentproto.PubsubObservationFrame
	var contracts []agentproto.ContractEventFrame
	uid := uint32(1001)
	_, err := ctrl.StartSession(context.Background(), 66, transport.PubsubSessionOptions{
		BlindObservation: true,
		ContractTargets: []agentproto.EventTarget{
			{ProcessID: 10, ArchProcessID: 100, PIDs: []uint32{101}, ExpectedUID: &uid, Topics: []string{"MSC_PARA_EVENT"}, BindingIDs: map[string][]uint64{"MSC_PARA_EVENT": {1}}},
		},
		ObservationTargets: []agentproto.ObservationTarget{
			{ProcessID: 10, ArchProcessID: 100, PIDs: []uint32{101}, ExpectedUID: &uid, AllowPub: true, AllowSub: true},
		},
		ContractSink: transport.FrameSinkFunc(func(_ agentproto.EnvelopeHeader, b []byte) error {
			f, err := agentproto.DecodeContractEventPayload(b)
			if err == nil {
				contracts = append(contracts, f)
			}
			return err
		}),
		ObservationSink: transport.FrameSinkFunc(func(_ agentproto.EnvelopeHeader, b []byte) error {
			f, err := agentproto.DecodePubsubObservationPayload(b)
			if err == nil {
				obs = append(obs, f)
			}
			return err
		}),
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. DECODE_FAILED: 16B garbage with offset 8 == 7 (ADR-46 §4.2 #5: must NOT leak into PayloadBytes!)
	bad16 := make([]byte, 16)
	bad16[0] = 0xFF // invalid protobuf wire type
	binary.LittleEndian.PutUint32(bad16[8:12], 7)
	ctrl.HandleRawEvent(ebpf.PubsubUprobeEvent{SessionID: 66, ProcessID: 10, PID: 101, UID: uid, Side: ebpf.PubsubSidePub, Topic: "MSC_PARA_EVENT", Data: bad16})
	ctrl.HandleRawEvent(ebpf.PubsubUprobeEvent{SessionID: 66, ProcessID: 10, PID: 101, UID: uid, Side: ebpf.PubsubSideDeliver, Topic: "OBS_BAD", Data: bad16})

	// 2. EMPTY_RAW: valid DataWithTrace with traceId=0x55 and zero-byte rawData
	emptyRawWire := buildDataWithTraceWire(nil, 0x55, 0x66, 0x77)
	ctrl.HandleRawEvent(ebpf.PubsubUprobeEvent{SessionID: 66, ProcessID: 10, PID: 101, UID: uid, Side: ebpf.PubsubSideDeliver, Topic: "OBS_EMPTY", Data: emptyRawWire})

	// 3. OK: valid DataWithTrace with 16B rawData
	okRaw := []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 0, 0, 0, 0, 0, 0, 0}
	okWire := buildDataWithTraceWire(okRaw, 0x11, 0x22, 0x33)
	ctrl.HandleRawEvent(ebpf.PubsubUprobeEvent{SessionID: 66, ProcessID: 10, PID: 101, UID: uid, Side: ebpf.PubsubSideDeliver, Topic: "OBS_OK", Data: okWire})

	if len(contracts) != 1 || contracts[0].EnvelopeStatus != agentproto.EnvelopeStatusDecodeFailed || len(contracts[0].PayloadBytes) != 0 {
		t.Fatalf("DECODE_FAILED contract frame must have nil PayloadBytes and DECODE_FAILED status: %+v", contracts)
	}
	if len(obs) != 3 {
		t.Fatalf("expected 3 obs frames, got %d", len(obs))
	}
	if obs[0].EnvelopeStatus != agentproto.EnvelopeStatusDecodeFailed || len(obs[0].PayloadBytes) != 0 || obs[0].TraceID != 0 {
		t.Fatalf("obs[0] expected DECODE_FAILED with nil PayloadBytes: %+v", obs[0])
	}
	if obs[1].EnvelopeStatus != agentproto.EnvelopeStatusEmptyRaw || len(obs[1].PayloadBytes) != 0 || obs[1].TraceID != 0x55 {
		t.Fatalf("obs[1] expected EMPTY_RAW with traceId=0x55: %+v", obs[1])
	}
	if obs[2].EnvelopeStatus != agentproto.EnvelopeStatusOK || !bytes.Equal(obs[2].PayloadBytes, okRaw) || obs[2].TraceID != 0x11 {
		t.Fatalf("obs[2] expected OK with raw16: %+v", obs[2])
	}
	_ = ctrl.StopCapture(context.Background())
}

func TestADR46_P2RuntimeABIDegradationAndDualSideNoiseDownsampling(t *testing.T) {
	links := map[ebpf.PubsubLinkKey]*fakeCloser{}
	ctrl := transport.NewPubsubCaptureController(transport.PubsubCaptureConfig{
		P2ABIErrThreshold: 2,
		AttachHookEx: func(pid uint32, hook ebpf.PubsubHookKind, _ []string) (io.Closer, error) {
			c := &fakeCloser{}
			links[ebpf.PubsubLinkKey{PID: pid, Hook: hook}] = c
			return c, nil
		},
	})
	uid := uint32(1001)
	var obs []agentproto.PubsubObservationFrame
	_, err := ctrl.StartSession(context.Background(), 77, transport.PubsubSessionOptions{
		BlindObservation: true,
		ObservationTargets: []agentproto.ObservationTarget{
			{ProcessID: 10, ArchProcessID: 100, PIDs: []uint32{101}, ExpectedUID: &uid, AllowPub: true, AllowSub: true},
		},
		PromotedTopics: []string{"GV_PROMOTED"},
		RateConfig:     ebpf.PubsubRateConfig{WindowSec: 5, Threshold: 100, SampleEveryN: 5},
		ObservationSink: transport.FrameSinkFunc(func(_ agentproto.EnvelopeHeader, b []byte) error {
			f, err := agentproto.DecodePubsubObservationPayload(b)
			if err == nil {
				obs = append(obs, f)
			}
			return err
		}),
	})
	if err != nil {
		t.Fatal(err)
	}

	wire := buildDataWithTraceWire([]byte{1, 2, 3, 4}, 1, 2, 3)
	// Dual-side prefix noise rule GV*: 10 hits -> sample 1/5 => 2 kept, 8 suppressed
	for i := 0; i < 10; i++ {
		ctrl.HandleRawEvent(ebpf.PubsubUprobeEvent{SessionID: 77, ProcessID: 10, PID: 101, UID: uid, Side: ebpf.PubsubSidePub, Topic: "GVVACGP_DEVICES_DATAS", Data: wire})
	}
	// Promoted GV_PROMOTED: 5 hits -> all 5 kept (0 suppressed)
	for i := 0; i < 5; i++ {
		ctrl.HandleRawEvent(ebpf.PubsubUprobeEvent{SessionID: 77, ProcessID: 10, PID: 101, UID: uid, Side: ebpf.PubsubSidePub, Topic: "GV_PROMOTED", Data: wire})
	}
	if len(obs) != 7 {
		t.Fatalf("expected 2 sampled GV* + 5 promoted = 7 obs frames, got %d", len(obs))
	}

	// Trigger 2 consecutive P-2 ABI errors -> P-2 degraded & closed, P-1 still active!
	ctrl.HandleRawEvent(ebpf.PubsubUprobeEvent{SessionID: 77, ProcessID: 10, PID: 101, Side: ebpf.PubsubSideDeliver, ABIErr: ebpf.PubsubABIErrExtHead})
	ctrl.HandleRawEvent(ebpf.PubsubUprobeEvent{SessionID: 77, ProcessID: 10, PID: 101, Side: ebpf.PubsubSideDeliver, ABIErr: ebpf.PubsubABIErrExtHead})
	if links[ebpf.PubsubLinkKey{PID: 101, Hook: ebpf.PubsubHookSubscribePassive}].closed.Load() != 1 {
		t.Fatal("expected P-2 link closed after hitting ABI error threshold")
	}
	if links[ebpf.PubsubLinkKey{PID: 101, Hook: ebpf.PubsubHookProduceOneWay}].closed.Load() != 0 {
		t.Fatal("P-1 link MUST remain alive after P-2 degradation")
	}
	if _, ok := ctrl.P2DegradedPIDs()[101]; !ok {
		t.Fatal("expected PID 101 recorded in P2DegradedPIDs")
	}

	// P-1 still captures while P-2 is blocked
	before := len(obs)
	ctrl.HandleRawEvent(ebpf.PubsubUprobeEvent{SessionID: 77, ProcessID: 10, PID: 101, UID: uid, Side: ebpf.PubsubSideDeliver, Topic: "ANY", Data: wire})
	ctrl.HandleRawEvent(ebpf.PubsubUprobeEvent{SessionID: 77, ProcessID: 10, PID: 101, UID: uid, Side: ebpf.PubsubSidePub, Topic: "NORMAL_BIZ", Data: wire})
	if len(obs) != before+1 || obs[len(obs)-1].Topic != "NORMAL_BIZ" {
		t.Fatalf("expected P-1 to keep capturing after P-2 degradation, obs=%+v", obs[before:])
	}

	entries, totals := ctrl.SuppressionSummary(0, 0)
	if len(entries) < 2 || totals.ActiveSuppressed != 8 {
		t.Fatalf("unexpected suppression summary: entries=%+v totals=%+v", entries, totals)
	}

	// Trailing kernel pubsub_rate_map suppressed hits (e.g., stopped mid-window before next emitted sample)
	// must be reconciled into per-(pid, topic, side) entries & totals.
	ctrl.Manager().SetTestRateStats([]ebpf.PubsubRateEntry{
		{PID: 101, Side: ebpf.PubsubSideDeliver, Topic: "AllProcessInfo", TotalHits: 120, TotalSuppressed: 108},
	})
	entries2, totals2 := ctrl.SuppressionSummary(0, 0)
	foundAll := false
	for _, e := range entries2 {
		if e.PID == 101 && e.Topic == "AllProcessInfo" && e.Side == "DELIVER" {
			foundAll = true
			if e.PreSampleHits != 120 || e.ActiveSuppressed != 108 || !e.SampledOnlyEstimate {
				t.Fatalf("expected reconciled kernel rate entry (120/108), got %+v", e)
			}
		}
	}
	if !foundAll || totals2.ActiveSuppressed < 116 {
		t.Fatalf("expected AllProcessInfo kernel rate entry reconciled into summary: entries=%+v totals=%+v", entries2, totals2)
	}
	_ = ctrl.StopCapture(context.Background())
}

func TestADR46_PrecheckSymbolsRejectsUnavailableAnonPMU(t *testing.T) {
	ctrl := transport.NewPubsubCaptureController(transport.PubsubCaptureConfig{})
	ctrl.Manager().SetTestHooks(
		func() error { return ebpf.ErrAnonUprobePMUUnavailable },
		nil,
		nil,
	)
	ready, detail := ctrl.PrecheckSymbols([]uint32{1234})
	if ready || detail == "" {
		t.Fatalf("expected PrecheckSymbols to fail when anon uprobe PMU is unavailable, got ready=%v detail=%q", ready, detail)
	}
}

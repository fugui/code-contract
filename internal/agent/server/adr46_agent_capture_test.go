package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"code-contract/pkg/agentproto"
	"github.com/gorilla/websocket"
)

func TestADR46_HandshakeDeclaresBlindObservationAndMountPoints(t *testing.T) {
	srv, err := NewAgentServer(AgentServerConfig{
		ListenAddr:   "127.0.0.1:0",
		AllowIPs:     []string{"127.0.0.1"},
		ProcRoot:     t.TempDir(),
		AgentVersion: "test-adr46",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Shutdown(t.Context())

	req := httptest.NewRequest(http.MethodGet, "/agent/v1/handshake", nil)
	req.RemoteAddr = "127.0.0.1:54321"
	w := httptest.NewRecorder()
	srv.handleHandshake(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("handshake status = %d, want 200", w.Code)
	}
	var resp agentproto.HandshakeResp
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.ContractEvent == nil || !resp.ContractEvent.BlindObservation {
		t.Fatalf("expected contract_event.blind_observation=true, got %+v", resp.ContractEvent)
	}
	if !slices.Contains(resp.ContractEvent.MountPoints, agentproto.PubsubMountPointProduceOneWay) ||
		!slices.Contains(resp.ContractEvent.MountPoints, agentproto.PubsubMountPointSubscribePassive) {
		t.Fatalf("expected both P-1 and P-2 mount points, got %v", resp.ContractEvent.MountPoints)
	}
}

func TestADR46_ObservationBufferBackpressureIsolatesCoreBuffer(t *testing.T) {
	srv, err := NewAgentServer(AgentServerConfig{
		ListenAddr:            "127.0.0.1:0",
		AllowIPs:              []string{"127.0.0.1"},
		ProcRoot:              t.TempDir(),
		MaxSessionBufferBytes: 1024 * 1024,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Shutdown(t.Context())

	// Shrink obsBuffer to 256 bytes so observation flood triggers drops immediately
	srv.obsBuffer = NewBoundedSessionBuffer(256)

	obsFrame, _ := agentproto.EncodePubsubObservationEnvelope(1, 10, agentproto.PubsubObservationFrame{
		SourceSeq: 1, Side: "DELIVER", Topic: "AllProcessInfo", EnvelopeStatus: agentproto.EnvelopeStatusOK, PayloadBytes: bytes.Repeat([]byte("A"), 120),
	})
	obsDropped := 0
	for i := 0; i < 10; i++ {
		if !srv.obsBuffer.Push(obsFrame) {
			obsDropped++
		}
	}
	if obsDropped == 0 {
		t.Fatal("expected obsBuffer to drop frames under flood")
	}

	// Core buffer (RPC + 0x09 contract) MUST remain completely unaffected with zero drops!
	coreFrame, _ := agentproto.EncodeContractEventEnvelope(1, 10, agentproto.ContractEventFrame{
		Topic: "MSC_PARA_EVENT", Side: "PUB", EnvelopeStatus: agentproto.EnvelopeStatusOK, PayloadBytes: make([]byte, 16),
	})
	for i := 0; i < 50; i++ {
		if !srv.buffer.Push(coreFrame) {
			t.Fatalf("core buffer must NEVER be dropped by obsBuffer flood (failed at %d)", i)
		}
	}
	_, coreDropped, coreTotal := srv.buffer.Stats()
	if coreDropped != 0 || coreTotal != 50 {
		t.Fatalf("core buffer stats corrupted: dropped=%d total=%d", coreDropped, coreTotal)
	}
}

func TestADR46_StopDrainOrder_DrainsCoreAndObservationBefore0x07(t *testing.T) {
	srv, err := NewAgentServer(AgentServerConfig{
		ListenAddr: "127.0.0.1:0",
		AllowIPs:   []string{"127.0.0.1"},
		ProcRoot:   t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Shutdown(t.Context())
	srv.stopDrainTimeout = 500 * time.Millisecond

	mux := http.NewServeMux()
	srv.registerRoutes(mux)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	// Connect WS stream first
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/agent/v1/stream"
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("WS dial failed: %v", err)
	}
	defer conn.Close()

	// Wait briefly for handleStream to set wsActive=1
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if srv.wsActive == 1 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	// Simulate active session & enqueue both 0x09 contract and 0x0A observation frames
	srv.mu.Lock()
	srv.activeLeaseType = "RECORDING"
	srv.activeRefID = 42
	srv.mu.Unlock()

	cEnv, _ := agentproto.EncodeContractEventEnvelope(42, 10, agentproto.ContractEventFrame{Topic: "MSC_PARA_EVENT", Side: "PUB"})
	oEnv1, _ := agentproto.EncodePubsubObservationEnvelope(42, 10, agentproto.PubsubObservationFrame{SourceSeq: 1, Topic: "OBS_1", Side: "DELIVER", EnvelopeStatus: agentproto.EnvelopeStatusOK})
	oEnv2, _ := agentproto.EncodePubsubObservationEnvelope(42, 10, agentproto.PubsubObservationFrame{SourceSeq: 2, Topic: "OBS_2", Side: "PUB", EnvelopeStatus: agentproto.EnvelopeStatusOK})
	srv.buffer.Push(cEnv)
	srv.obsBuffer.Push(oEnv1)
	srv.obsBuffer.Push(oEnv2)

	// Read frames in background until 0x07 EventSessionDrained arrives
	var eventTypes []uint8
	readDone := make(chan error, 1)
	go func() {
		_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
		for {
			_, msg, rErr := conn.ReadMessage()
			if rErr != nil {
				readDone <- rErr
				return
			}
			hdr, _, uErr := agentproto.UnmarshalEnvelope(msg)
			if uErr != nil {
				readDone <- uErr
				return
			}
			eventTypes = append(eventTypes, hdr.EventType)
			if hdr.EventType == agentproto.EventSessionDrained {
				readDone <- nil
				return
			}
		}
	}()

	// Trigger stop
	resp, err := http.Post(ts.URL+"/agent/v1/monitors/42/stop", "application/json", nil)
	if err != nil {
		t.Fatalf("POST stop failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stop status = %d, want 200", resp.StatusCode)
	}

	if err := <-readDone; err != nil {
		t.Fatalf("WS read failed: %v", err)
	}

	// Verify 0x09 and both 0x0A arrived BEFORE 0x07 EventSessionDrained!
	if len(eventTypes) != 4 {
		t.Fatalf("expected 4 frames (1 contract + 2 obs + 1 drained), got %v", eventTypes)
	}
	if eventTypes[0] != agentproto.EventContractEvent {
		t.Fatalf("expected core/contract frame 0x09 prioritized first, got %v", eventTypes)
	}
	if eventTypes[1] != agentproto.EventPubsubObservation || eventTypes[2] != agentproto.EventPubsubObservation {
		t.Fatalf("expected both 0x0A observation frames drained before 0x07, got %v", eventTypes)
	}
	if eventTypes[3] != agentproto.EventSessionDrained {
		t.Fatalf("expected 0x07 EventSessionDrained LAST, got %v", eventTypes)
	}
}

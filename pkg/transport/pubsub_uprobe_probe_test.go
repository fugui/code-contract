package transport_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sync/atomic"
	"testing"

	"code-contract/pkg/agentproto"
	"code-contract/pkg/ebpf"
	"code-contract/pkg/transport"
)

type fakeCloser struct {
	closed atomic.Int32
}

func (f *fakeCloser) Close() error {
	f.closed.Add(1)
	return nil
}

func TestDecodeDataWithTrace_MatchesSpikeWireLayout(t *testing.T) {
	// 对齐 ADR-42 附录 A.3: 0A 10 <16B rawData> 10 34 18 02 20 01
	raw16 := []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}
	wire := append([]byte{0x0a, 0x10}, raw16...)
	wire = append(wire, 0x10, 0x34, 0x18, 0x02, 0x20, 0x01)

	decoded, err := transport.DecodeDataWithTrace(wire)
	if err != nil {
		t.Fatalf("DecodeDataWithTrace failed: %v", err)
	}
	if !bytes.Equal(decoded.RawData, raw16) {
		t.Fatalf("RawData mismatch: %x != %x", decoded.RawData, raw16)
	}
	if decoded.TraceID != 0x34 || decoded.SpanID != 2 || decoded.FatherSpanID != 1 {
		t.Fatalf("trace ids mismatch: %+v", decoded)
	}
}

func TestPubsubCaptureController_ArmedZeroAttach_CaptureAndFiveExitCleanup(t *testing.T) {
	attachCount := 0
	var closers []*fakeCloser

	ctrl := transport.NewPubsubCaptureController(transport.PubsubCaptureConfig{
		AttachHook: func(pid uint32, topics []string) (io.Closer, error) {
			attachCount++
			c := &fakeCloser{}
			closers = append(closers, c)
			return c, nil
		},
		ProbeCheckHook: func() (bool, string) {
			return true, "ok"
		},
	})

	// ARMED 期零 uprobe 挂载
	if ctrl.ActiveLinkCount() != 0 {
		t.Fatalf("ARMED phase must have 0 uprobe links, got %d", ctrl.ActiveLinkCount())
	}
	ready, _ := ctrl.ProbeReady()
	if !ready {
		t.Fatalf("expected probe_ready=true")
	}

	var received [][]byte
	sink := transport.FrameSinkFunc(func(h agentproto.EnvelopeHeader, payload []byte) error {
		received = append(received, agentproto.MarshalEnvelope(h, payload))
		return nil
	})

	// CAPTURING 期间仅针对目标 PID + 白名单 topic 挂载
	if err := ctrl.StartCapture(context.Background(), 101, []uint64{10}, []uint32{11697}, []string{"MSC_PARA_EVENT", "ESC_PARA_EVENT"}, sink); err != nil {
		t.Fatalf("StartCapture failed: %v", err)
	}
	if attachCount != 1 || ctrl.ActiveLinkCount() != 1 {
		t.Fatalf("expected 1 active link in CAPTURING, attach=%d active=%d", attachCount, ctrl.ActiveLinkCount())
	}

	// 模拟收到一条 pubsub ringbuf 事件并上行封装为 0x09 信封
	raw16 := []byte{0, 0, 0, 0, 0, 0, 0, 0, 0x41, 0x42, 0x0f, 0x00, 0, 0, 0, 0}
	wire := append([]byte{0x0a, 0x10}, raw16...)
	wire = append(wire, 0x10, 0x34, 0x18, 0x02, 0x20, 0x01)
	ctrl.HandleRawEvent(ebpf.PubsubUprobeEvent{
		SessionID:   101,
		ProcessID:   10,
		TimestampNs: 999999,
		PID:         11697,
		TID:         11698,
		UID:         1006,
		OrigLen:     uint32(len(wire)),
		Topic:       "MSC_PARA_EVENT",
		Data:        wire,
	})
	if len(received) != 1 {
		t.Fatalf("expected 1 emitted 0x09 envelope, got %d", len(received))
	}
	hdr, payload, err := agentproto.UnmarshalEnvelope(received[0])
	if err != nil {
		t.Fatalf("UnmarshalEnvelope failed: %v", err)
	}
	if hdr.EventType != agentproto.EventContractEvent || hdr.SessionOrTaskID != 101 {
		t.Fatalf("unexpected envelope header: %+v", hdr)
	}
	ce, err := agentproto.DecodeContractEventPayload(payload)
	if err != nil || ce.Topic != "MSC_PARA_EVENT" || ce.Side != "PUB" || ce.TraceID != 0x34 {
		t.Fatalf("unexpected decoded contract event: %+v, err=%v", ce, err)
	}
	// S1 回归验证：即使 eBPF evt.TimestampNs 为开机单调纳秒 999999，上行 CapturedAtNs 必须是真实 Unix epoch（>= 2023 年）
	if ce.CapturedAtNs < 1_700_000_000_000_000_000 || hdr.CapturedAtNs < 1_700_000_000_000_000_000 {
		t.Fatalf("S1 regression: expected wall-clock epoch ns (>= 2023), got ce=%d hdr=%d", ce.CapturedAtNs, hdr.CapturedAtNs)
	}

	// 非白名单 topic 在 Go 兜底层也应被过滤
	ctrl.HandleRawEvent(ebpf.PubsubUprobeEvent{
		SessionID: 101,
		Topic:     "UNRELATED_TOPIC",
		Data:      wire,
	})
	if len(received) != 1 {
		t.Fatalf("expected non-whitelisted topic to be filtered")
	}

	// 五出口幂等清理：多次调用 StopCapture / Purge 不会 panic 且链接归零
	if err := ctrl.StopCapture(context.Background()); err != nil {
		t.Fatalf("first StopCapture failed: %v", err)
	}
	if err := ctrl.StopCapture(context.Background()); err != nil {
		t.Fatalf("second StopCapture should be idempotent: %v", err)
	}
	if err := ctrl.Purge(); err != nil {
		t.Fatalf("Purge should be idempotent: %v", err)
	}
	if ctrl.ActiveLinkCount() != 0 || closers[0].closed.Load() != 1 {
		t.Fatalf("expected idempotent single close and 0 active links, active=%d closed=%d", ctrl.ActiveLinkCount(), closers[0].closed.Load())
	}
}

func TestPubsubCaptureController_DegradesGracefullyWhenSymbolMissing(t *testing.T) {
	ctrl := transport.NewPubsubCaptureController(transport.PubsubCaptureConfig{
		AttachHook: func(pid uint32, topics []string) (io.Closer, error) {
			return nil, transport.ErrSymbolNotFound
		},
		ProbeCheckHook: func() (bool, string) {
			return false, "PUBSUB_ProduceDataOneWay symbol missing"
		},
	})
	ready, detail := ctrl.ProbeReady()
	if ready || detail == "" {
		t.Fatalf("expected probe_ready=false with detail, got ready=%v detail=%q", ready, detail)
	}
	// StartCapture 缺失符号时应显式降级置 probe_ready=false，但不返回阻塞性致命错误
	if err := ctrl.StartCapture(context.Background(), 101, []uint64{10}, []uint32{11697}, []string{"MSC_PARA_EVENT"}, nil); err != nil && !errors.Is(err, transport.ErrSymbolNotFound) {
		t.Fatalf("unexpected error: %v", err)
	}
	readyAfter, _ := ctrl.ProbeReady()
	if readyAfter {
		t.Fatalf("expected probe_ready=false after attach symbol failure")
	}
}

func TestPubsubCaptureController_ArmedPrecheckSymbols_ZeroLinksAndDegradesOnMissingProc(t *testing.T) {
	ctrl := transport.NewPubsubCaptureController(transport.PubsubCaptureConfig{
		ProcRoot: "/nonexistent-proc-root-for-test",
	})
	ready, detail := ctrl.PrecheckSymbols([]uint32{999999})
	if ready || detail == "" {
		t.Fatalf("expected precheck to degrade when libdophipubsub.so missing, got ready=%v detail=%q", ready, detail)
	}
	if ctrl.ActiveLinkCount() != 0 {
		t.Fatalf("ARMED precheck MUST keep 0 uprobe links, got %d", ctrl.ActiveLinkCount())
	}
	pr, _ := ctrl.ProbeReady()
	if pr {
		t.Fatalf("expected ProbeReady()=false after failed precheck")
	}
	st := ctrl.Stats()
	if st.Captured != 0 || st.Filtered != 0 || st.Dropped != 0 || st.ReadErr != 0 {
		t.Fatalf("expected zero stats before capture, got %+v", st)
	}
}

func TestEventTargetsIsolatePIDTopicAndBinding(t *testing.T) {
	c := transport.NewPubsubCaptureController(transport.PubsubCaptureConfig{AttachHook: func(uint32, []string) (io.Closer, error) { return &fakeCloser{}, nil }})
	ctx := context.Background()
	defer c.StopCapture(ctx)
	var got []uint64
	uid := uint32(42)
	targets := []agentproto.EventTarget{
		{PIDs: []uint32{1}, ProcessID: 9, ExpectedUID: &uid, Topics: []string{"X"}, BindingIDs: map[string][]uint64{"X": {111}}},
		{PIDs: []uint32{2}, ProcessID: 9, ExpectedUID: &uid, Topics: []string{"Y"}, BindingIDs: map[string][]uint64{"Y": {222}}},
	}
	err := c.StartTargets(ctx, 11, targets, transport.FrameSinkFunc(func(h agentproto.EnvelopeHeader, b []byte) error {
		f, err := agentproto.DecodeContractEventPayload(b)
		if err != nil || h.ProcessID != 9 || h.CapturedPID != f.PID || len(f.BindingIDs) != 1 {
			t.Fatalf("错误的事件归属 %+v %v", h, err)
		}
		got = append(got, f.BindingIDs[0])
		return nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	for _, pid := range []uint32{1, 2} {
		for _, topic := range []string{"X", "Y"} {
			e := ebpf.PubsubUprobeEvent{PID: pid, UID: 42, ProcessID: 9, SessionID: 11, Topic: topic, Data: append([]byte{10, 16}, make([]byte, 16)...)}
			c.HandleRawEvent(e)
			e.UID = 43
			c.HandleRawEvent(e)
		}
	}
	if len(got) != 2 || got[0] != 111 || got[1] != 222 {
		t.Fatalf("交叉放行 %v", got)
	}
	if err := c.StartTargets(ctx, 11, []agentproto.EventTarget{}, nil); err != nil || c.ActiveLinkCount() != 0 {
		t.Fatalf("清空失败 %v", err)
	}
}

func TestRemoveSinglePublisherPreservesOtherProbes(t *testing.T) {
	links := map[uint32]*fakeCloser{}
	ctrl := transport.NewPubsubCaptureController(transport.PubsubCaptureConfig{AttachHook: func(pid uint32, _ []string) (io.Closer, error) { links[pid] = &fakeCloser{}; return links[pid], nil }})
	if err := ctrl.StartTargets(context.Background(), 7, []agentproto.EventTarget{{ProcessID: 1, PIDs: []uint32{11}, Topics: []string{"a"}}, {ProcessID: 2, PIDs: []uint32{12}, Topics: []string{"b"}}}, nil); err != nil {
		t.Fatal(err)
	}
	ctrl.RemoveTarget(8, 1)
	if ctrl.ActiveLinkCount() != 2 {
		t.Fatal("跨会话误移除")
	}
	ctrl.RemoveTarget(7, 1)
	ctrl.RemoveTarget(7, 1)
	if ctrl.ActiveLinkCount() != 1 || links[11].closed.Load() != 1 || links[12].closed.Load() != 0 {
		t.Fatal("未按目标移除")
	}
	if err := ctrl.Purge(); err != nil || links[12].closed.Load() != 1 {
		t.Fatal("未清理剩余目标")
	}
}

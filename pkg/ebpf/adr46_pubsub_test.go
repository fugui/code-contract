package ebpf

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"sync/atomic"
	"testing"
)

type testCloser struct {
	closed atomic.Int32
}

func (c *testCloser) Close() error {
	c.closed.Add(1)
	return nil
}

func TestADR46_SpecContainsDualProgramsDualRingbufsAndMaps(t *testing.T) {
	spec, err := LoadPubsubProbeSpec()
	if err != nil {
		t.Fatalf("LoadPubsubProbeSpec failed: %v", err)
	}
	for _, prog := range []string{"pubsub_produce_oneway", "pubsub_subscribe_passive"} {
		if _, ok := spec.Programs[prog]; !ok {
			t.Fatalf("missing BPF program %s", prog)
		}
	}
	for _, m := range []string{
		"pubsub_target_pids_map",
		"pubsub_topic_whitelist_map",
		"pubsub_config_map",
		"pubsub_rate_map",
		"pubsub_ringbuf",
		"pubsub_obs_ringbuf",
		"pubsub_stats_map",
	} {
		if _, ok := spec.Maps[m]; !ok {
			t.Fatalf("missing BPF map %s", m)
		}
	}
	if got := spec.Maps["pubsub_rate_map"].MaxEntries; got != 2048 {
		t.Fatalf("pubsub_rate_map MaxEntries = %d, want 2048", got)
	}
}

func TestADR46_MultiHookAttachRollbackDegradeAndRemovePID(t *testing.T) {
	// 1. Dual hook attach on same PID + second PID, then RemovePID removes BOTH hooks on PID 100 only
	m := NewPubsubManager()
	closers := map[PubsubLinkKey]*testCloser{}
	m.SetTestHooks(
		func() error { return nil },
		func() error { return nil },
		func(_ string, _ uint64, pid uint32, hook PubsubHookKind) (io.Closer, error) {
			c := &testCloser{}
			closers[PubsubLinkKey{PID: pid, Hook: hook}] = c
			return c, nil
		},
	)
	targets := []PubsubAttachTarget{
		{
			SessionID: 1, ProcessID: 10, PID: 100, SoPath: "/fake/libdophipubsub.so",
			Offset: 0x1000, SubOffset: 0x2000,
			ModeFlags: PubsubModeContractPub | PubsubModeBlindPub | PubsubModeBlindSub,
			Topics:    []string{"MSC_PARA_EVENT"},
		},
		{
			SessionID: 1, ProcessID: 20, PID: 200, SoPath: "/fake/libdophipubsub.so",
			Offset: 0x1000, SubOffset: 0x2000,
			ModeFlags: PubsubModeBlindPub | PubsubModeBlindSub,
		},
	}
	rep, err := m.StartCaptureWithOptions(targets, PubsubCaptureOptions{}, nil, nil)
	if err != nil {
		t.Fatalf("StartCaptureWithOptions failed: %v", err)
	}
	if m.ActiveLinkCount() != 4 || len(rep.AttachedLinks) != 4 {
		t.Fatalf("expected 4 active links (2 PIDs x 2 hooks), got %d", m.ActiveLinkCount())
	}

	// DegradeP2ForPID(200) closes ONLY P-2 on PID 200 and preserves P-1
	if !m.DegradeP2ForPID(200) {
		t.Fatal("DegradeP2ForPID(200) expected true")
	}
	if !m.HasLink(200, PubsubHookProduceOneWay) || m.HasLink(200, PubsubHookSubscribePassive) {
		t.Fatal("DegradeP2ForPID must preserve P-1 and detach P-2")
	}
	if closers[PubsubLinkKey{PID: 200, Hook: PubsubHookSubscribePassive}].closed.Load() != 1 {
		t.Fatal("expected P-2 closer closed once")
	}

	// RemovePID(100) detaches BOTH P-1 and P-2 on PID 100 while leaving PID 200 P-1 untouched
	m.RemovePID(100)
	if m.ActiveLinkCount() != 1 || !m.HasLink(200, PubsubHookProduceOneWay) {
		t.Fatalf("RemovePID(100) should leave only PID 200 P-1, active=%d", m.ActiveLinkCount())
	}
	if closers[PubsubLinkKey{PID: 100, Hook: PubsubHookProduceOneWay}].closed.Load() != 1 ||
		closers[PubsubLinkKey{PID: 100, Hook: PubsubHookSubscribePassive}].closed.Load() != 1 {
		t.Fatal("RemovePID(100) must close both P-1 and P-2 links")
	}

	// Five-exit idempotent cleanup
	_ = m.StopCapture()
	_ = m.Purge()
	if m.ActiveLinkCount() != 0 || closers[PubsubLinkKey{PID: 200, Hook: PubsubHookProduceOneWay}].closed.Load() != 1 {
		t.Fatal("StopCapture/Purge must close remaining links idempotently")
	}

	// 2. Second hook failure rollback when AllowP2Degrade == false
	m2 := NewPubsubManager()
	p1Closer := &testCloser{}
	m2.SetTestHooks(
		func() error { return nil },
		func() error { return nil },
		func(_ string, _ uint64, pid uint32, hook PubsubHookKind) (io.Closer, error) {
			if hook == PubsubHookProduceOneWay {
				return p1Closer, nil
			}
			return nil, errors.New("p2 attach rejected")
		},
	)
	if _, err := m2.StartCaptureWithOptions(targets[:1], PubsubCaptureOptions{AllowP2Degrade: false}, nil, nil); err == nil {
		t.Fatal("expected error when P-2 attach fails with AllowP2Degrade=false")
	}
	if p1Closer.closed.Load() != 1 || m2.ActiveLinkCount() != 0 {
		t.Fatalf("expected P-1 link rolled back on P-2 failure: closed=%d active=%d", p1Closer.closed.Load(), m2.ActiveLinkCount())
	}

	// 3. Second hook failure graceful degradation when AllowP2Degrade == true
	m3 := NewPubsubManager()
	p1Keep := &testCloser{}
	m3.SetTestHooks(
		func() error { return nil },
		func() error { return nil },
		func(_ string, _ uint64, pid uint32, hook PubsubHookKind) (io.Closer, error) {
			if hook == PubsubHookProduceOneWay {
				return p1Keep, nil
			}
			return nil, errors.New("p2 attach rejected")
		},
	)
	rep3, err := m3.StartCaptureWithOptions(targets[:1], PubsubCaptureOptions{AllowP2Degrade: true}, nil, nil)
	if err != nil {
		t.Fatalf("expected graceful P-2 degrade with AllowP2Degrade=true, got %v", err)
	}
	if !m3.HasLink(100, PubsubHookProduceOneWay) || m3.HasLink(100, PubsubHookSubscribePassive) || rep3.DegradedP2[100] == "" {
		t.Fatalf("expected P-1 active and P-2 degraded diagnostic: rep=%+v", rep3)
	}
	_ = m3.Purge()
}

func TestADR46_ZeroTracefsFallbackAndMemlockDiagnostic(t *testing.T) {
	// Anonymous PMU unavailable -> refuse immediately, NEVER invoke attachFn (no global tracefs fallback!)
	m := NewPubsubManager()
	attachCalled := false
	m.SetTestHooks(
		func() error { return ErrAnonUprobePMUUnavailable },
		func() error { return nil },
		func(string, uint64, uint32, PubsubHookKind) (io.Closer, error) {
			attachCalled = true
			return &testCloser{}, nil
		},
	)
	target := []PubsubAttachTarget{{SessionID: 1, ProcessID: 1, PID: 100, SoPath: "/fake.so", Offset: 0x100, Topics: []string{"T"}}}
	_, err := m.StartCaptureWithOptions(target, PubsubCaptureOptions{}, nil, nil)
	if !errors.Is(err, ErrAnonUprobePMUUnavailable) || attachCalled {
		t.Fatalf("expected ErrAnonUprobePMUUnavailable without invoking attach, err=%v called=%v", err, attachCalled)
	}
	if m.DegradedDiagnostic() == "" {
		t.Fatal("expected non-empty degraded diagnostic")
	}

	// Non-existent sysfs path check helper also returns ErrAnonUprobePMUUnavailable
	if err := checkAnonUprobePMUAt("/nonexistent-sysfs-uprobe-type-path"); !errors.Is(err, ErrAnonUprobePMUUnavailable) {
		t.Fatalf("expected ErrAnonUprobePMUUnavailable for missing sysfs path, got %v", err)
	}

	// rlimit.RemoveMemlock() failure -> explicit degraded diagnostic, attach never called
	m2 := NewPubsubManager()
	attachCalled2 := false
	m2.SetTestHooks(
		func() error { return nil },
		func() error { return errors.New("EPERM memlock") },
		func(string, uint64, uint32, PubsubHookKind) (io.Closer, error) {
			attachCalled2 = true
			return &testCloser{}, nil
		},
	)
	_, err = m2.StartCaptureWithOptions(target, PubsubCaptureOptions{}, nil, nil)
	if !errors.Is(err, ErrMemlockRemoveFailed) || attachCalled2 || m2.DegradedDiagnostic() == "" {
		t.Fatalf("expected ErrMemlockRemoveFailed with degraded diag, err=%v called=%v diag=%q", err, attachCalled2, m2.DegradedDiagnostic())
	}
}

func TestADR46_KernelStripAndTruncateBoundaryMatrix(t *testing.T) {
	// Exact 4095 / 4096 / 4097B net DataWithTrace x usExternHeadLen = 0 / 20B (ADR-46 D1.5 & §4.2)
	for _, extLen := range []uint16{0, 20} {
		for _, netLen := range []int{4095, 4096, 4097} {
			raw := make([]byte, int(extLen)+netLen)
			// Fill extern head with sentinel 0xEE so we verify it is stripped!
			for i := 0; i < int(extLen); i++ {
				raw[i] = 0xEE
			}
			// Fill net DataWithTrace with deterministic pattern
			for i := 0; i < netLen; i++ {
				raw[int(extLen)+i] = byte((i % 251) + 1)
			}

			stripped, origLen, truncated, err := SimulateKernelStripAndTruncate(raw, extLen)
			if err != nil {
				t.Fatalf("ext=%d net=%d unexpected err: %v", extLen, netLen, err)
			}
			wantTrunc := netLen > PubsubMaxPayloadBytes
			wantCopy := netLen
			if wantCopy > PubsubMaxPayloadBytes {
				wantCopy = PubsubMaxPayloadBytes
			}
			if truncated != wantTrunc || int(origLen) != netLen || len(stripped) != wantCopy {
				t.Fatalf("ext=%d net=%d: got (orig=%d, len=%d, trunc=%v), want (orig=%d, len=%d, trunc=%v)",
					extLen, netLen, origLen, len(stripped), truncated, netLen, wantCopy, wantTrunc)
			}
			if !bytes.Equal(stripped, raw[extLen:int(extLen)+wantCopy]) {
				t.Fatalf("ext=%d net=%d: stripped bytes mismatch", extLen, netLen)
			}
		}
	}
	// Invalid extern head lengths (> uiMsgLen or > 256) rejected
	if _, _, _, err := SimulateKernelStripAndTruncate(make([]byte, 10), 20); err == nil {
		t.Fatal("expected error when extHeadLen > uiMsgLen")
	}
	if _, _, _, err := SimulateKernelStripAndTruncate(make([]byte, 512), 257); err == nil {
		t.Fatal("expected error when extHeadLen > 256")
	}
}

func TestADR46_ParseFullTrailerEventAndPolicyPrecedence(t *testing.T) {
	raw := make([]byte, PubsubUprobeEventFullLen)
	binary.LittleEndian.PutUint64(raw[0:8], 77)
	binary.LittleEndian.PutUint64(raw[8:16], 88)
	binary.LittleEndian.PutUint32(raw[24:28], 1234)
	binary.LittleEndian.PutUint32(raw[36:40], 4096)
	binary.LittleEndian.PutUint32(raw[40:44], 4096)
	raw[44] = 0 // not truncated!
	raw[45] = PubsubSideDeliver
	raw[46] = PubsubChannelObservation
	raw[47] = PubsubABIOK
	copy(raw[48:112], []byte("AllProcessInfo\x00"))
	raw[112] = 0xAA
	raw[112+4095] = 0xBB
	trailerOff := PubsubUprobeEventHeaderLen + PubsubMaxPayloadBytes
	binary.LittleEndian.PutUint64(raw[trailerOff:trailerOff+8], 0x1014e)
	binary.LittleEndian.PutUint32(raw[trailerOff+8:trailerOff+12], 10)
	binary.LittleEndian.PutUint32(raw[trailerOff+12:trailerOff+16], 20)
	binary.LittleEndian.PutUint64(raw[trailerOff+16:trailerOff+24], 9)

	evt, err := ParsePubsubUprobeEvent(raw)
	if err != nil {
		t.Fatalf("ParsePubsubUprobeEvent full failed: %v", err)
	}
	if evt.Side != PubsubSideDeliver || evt.Channel != PubsubChannelObservation || evt.Truncated || len(evt.Data) != 4096 {
		t.Fatalf("unexpected parsed full event: side=%d chan=%d trunc=%v len=%d", evt.Side, evt.Channel, evt.Truncated, len(evt.Data))
	}
	if evt.TopicID != 0x1014e || evt.SampleRate != 10 || evt.ExtHeadLen != 20 || evt.SuppressedCount != 9 {
		t.Fatalf("unexpected trailer metadata: %+v", evt)
	}
	if evt.Data[0] != 0xAA || evt.Data[4095] != 0xBB {
		t.Fatal("4096B boundary bytes corrupted")
	}

	// Policy precedence: CONTRACT_EXEMPT(1) > USER_PROMOTED(2) > DEFAULT_DOWNSAMPLE(3)
	_, policies, err := buildPubsubPolicyEntries([]PubsubAttachTarget{{
		SessionID:               1,
		ProcessID:               10,
		PID:                     500,
		ModeFlags:               PubsubModeContractPub | PubsubModeBlindPub | PubsubModeBlindSub,
		Topics:                  []string{"AllProcessInfo"},
		PromotedTopics:          []string{"AllProcessInfo", "ProcessInfo"},
		DefaultDownsampleTopics: []string{"AllProcessInfo", "ProcessInfo", "SWP_EH_EVENT"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if policies[makePubsubTopicKey(500, PubsubSidePub, "AllProcessInfo")] != PubsubPolicyContractExempt {
		t.Fatal("PUB AllProcessInfo must stay CONTRACT_EXEMPT(1)")
	}
	if policies[makePubsubTopicKey(500, PubsubSideDeliver, "AllProcessInfo")] != PubsubPolicyUserPromoted {
		t.Fatal("DELIVER AllProcessInfo must be USER_PROMOTED(2)")
	}
	if policies[makePubsubTopicKey(500, PubsubSidePub, "ProcessInfo")] != PubsubPolicyUserPromoted {
		t.Fatal("ProcessInfo promoted must override default downsample")
	}
	if policies[makePubsubTopicKey(500, PubsubSideDeliver, "SWP_EH_EVENT")] != PubsubPolicyDefaultDownsample {
		t.Fatal("SWP_EH_EVENT must default to DEFAULT_DOWNSAMPLE(3)")
	}
}

package ebpf

import (
	"encoding/binary"
	"testing"
)

func TestLoadPubsubProbeSpec_ContainsExpectedProgramAndMaps(t *testing.T) {
	spec, err := LoadPubsubProbeSpec()
	if err != nil {
		t.Fatalf("LoadPubsubProbeSpec failed: %v", err)
	}
	if _, ok := spec.Programs["pubsub_produce_oneway"]; !ok {
		t.Fatalf("expected BPF program pubsub_produce_oneway in spec")
	}
	for _, mapName := range []string{
		"pubsub_target_pids_map",
		"pubsub_topic_whitelist_map",
		"pubsub_ringbuf",
		"pubsub_stats_map",
	} {
		if _, ok := spec.Maps[mapName]; !ok {
			t.Fatalf("expected BPF map %s in spec", mapName)
		}
	}
}

func TestParsePubsubUprobeEvent_RoundtripAndTruncation(t *testing.T) {
	// 构造 pubsub_uprobe_event 二进制布局 (对齐 pubsub_probe.c):
	// 0..8: session_id, 8..16: process_id, 16..24: timestamp_ns
	// 24..28: pid, 28..32: tid, 32..36: uid, 36..40: orig_len, 40..44: data_len
	// 44: truncated, 45..48: pad[3], 48..112: topic[64], 112..4208: data[4096]
	raw := make([]byte, PubsubUprobeEventHeaderLen+PubsubMaxPayloadBytes)
	binary.LittleEndian.PutUint64(raw[0:8], 99)
	binary.LittleEndian.PutUint64(raw[8:16], 7)
	binary.LittleEndian.PutUint64(raw[16:24], 123456789)
	binary.LittleEndian.PutUint32(raw[24:28], 11697)
	binary.LittleEndian.PutUint32(raw[28:32], 11698)
	binary.LittleEndian.PutUint32(raw[32:36], 1006)
	binary.LittleEndian.PutUint32(raw[36:40], 24)
	binary.LittleEndian.PutUint32(raw[40:44], 24)
	raw[44] = 0
	copy(raw[48:112], []byte("MSC_PARA_EVENT\x00"))
	sample := []byte{0x0a, 0x10, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 0x10, 0x34, 0x18, 0x02, 0x20, 0x01}
	copy(raw[112:], sample)

	evt, err := ParsePubsubUprobeEvent(raw)
	if err != nil {
		t.Fatalf("ParsePubsubUprobeEvent failed: %v", err)
	}
	if evt.SessionID != 99 || evt.ProcessID != 7 || evt.PID != 11697 || evt.UID != 1006 {
		t.Fatalf("unexpected metadata: %+v", evt)
	}
	if evt.Topic != "MSC_PARA_EVENT" {
		t.Fatalf("topic = %q, want MSC_PARA_EVENT", evt.Topic)
	}
	if len(evt.Data) != 24 || evt.Truncated {
		t.Fatalf("unexpected payload slice len=%d truncated=%v", len(evt.Data), evt.Truncated)
	}

	// 短缓冲区拒绝
	if _, err := ParsePubsubUprobeEvent(raw[:32]); err == nil {
		t.Fatalf("expected error for short event buffer")
	}
}

func TestPubsubManager_StatsZeroSafe(t *testing.T) {
	m := NewPubsubManager()
	st := m.Stats()
	if st.Captured != 0 || st.Filtered != 0 || st.Dropped != 0 || st.ReadErr != 0 {
		t.Fatalf("expected zero stats before capture, got %+v", st)
	}
	if err := m.StopCapture(); err != nil {
		t.Fatalf("StopCapture failed: %v", err)
	}
	if err := m.Purge(); err != nil {
		t.Fatalf("Purge failed: %v", err)
	}
}

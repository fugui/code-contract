package hub

import "testing"

func TestRecordRecordingLeaseMismatch(t *testing.T) {
	m := NewManager(nil, nil)

	// 1, 2 consecutive mismatches must NOT trigger reconciliation yet.
	if m.recordRecordingLeaseMismatch(1, 100, false) {
		t.Fatalf("mismatch #1 must not reconcile")
	}
	if m.recordRecordingLeaseMismatch(1, 100, false) {
		t.Fatalf("mismatch #2 must not reconcile")
	}

	// A matching heartbeat resets the counter.
	if m.recordRecordingLeaseMismatch(1, 100, true) {
		t.Fatalf("matched heartbeat must not reconcile")
	}
	if m.recordRecordingLeaseMismatch(1, 100, false) {
		t.Fatalf("mismatch #1 after reset must not reconcile")
	}
	if m.recordRecordingLeaseMismatch(1, 100, false) {
		t.Fatalf("mismatch #2 after reset must not reconcile")
	}

	// Switching refID resets the counter instead of accumulating across sessions.
	if m.recordRecordingLeaseMismatch(1, 200, false) {
		t.Fatalf("mismatch #1 for new refID must not reconcile")
	}
	// Another agent's counter must remain isolated.
	if m.recordRecordingLeaseMismatch(2, 200, false) {
		t.Fatalf("agent 2 mismatch #1 must not reconcile")
	}
	if m.recordRecordingLeaseMismatch(1, 200, false) {
		t.Fatalf("mismatch #2 for new refID must not reconcile")
	}
	if !m.recordRecordingLeaseMismatch(1, 200, false) {
		t.Fatalf("mismatch #%d for agent 1 refID 200 must reconcile", MaxRecordingLeaseMismatches)
	}
	if m.recordRecordingLeaseMismatch(2, 200, false) {
		t.Fatalf("agent 2 mismatch #2 must still not reconcile")
	}
}

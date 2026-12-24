package transport

import (
	"strings"
	"testing"

	"code-contract/pkg/ebpf"
)

type stubCapChecker struct {
	hasCaps bool
	missing []string
	detail  string
}

func (s *stubCapChecker) CheckCapabilities() (bool, []string, string) {
	return s.hasCaps, s.missing, s.detail
}

func TestTCPDriverAndDRTDriver_LayeredAvailability(t *testing.T) {
	mgrNoTracefs := ebpf.NewManager(ebpf.ManagerConfig{
		CapabilityChecker: &stubCapChecker{hasCaps: true, detail: "4-cap ok"},
		TracefsProbe: func() (bool, string) {
			return false, "tracefs 不可读"
		},
	})

	tcpDrv := NewTCPDriver(mgrNoTracefs)
	drtDrv := NewDRTUprobeDriver(mgrNoTracefs, DRTUprobeConfig{})

	if ok, reason := tcpDrv.IsAvailable(); ok || !strings.Contains(reason, "tracefs") {
		t.Fatalf("expected TCPDriver unavailable when tracefs unreadable, got ok=%v reason=%q", ok, reason)
	}
	if ok, reason := drtDrv.IsAvailable(); !ok {
		t.Fatalf("expected DRTUprobeDriver still available when only tracefs unreadable, got ok=%v reason=%q", ok, reason)
	}

	mgrAllOK := ebpf.NewManager(ebpf.ManagerConfig{
		CapabilityChecker: &stubCapChecker{hasCaps: true, detail: "4-cap ok"},
		TracefsProbe: func() (bool, string) {
			return true, "tracefs ok"
		},
	})
	if ok, _ := NewTCPDriver(mgrAllOK).IsAvailable(); !ok {
		t.Fatalf("expected TCPDriver available when base caps and tracefs are ok")
	}
}

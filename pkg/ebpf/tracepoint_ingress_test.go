package ebpf

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"code-contract/pkg/agentproto"
	"github.com/cilium/ebpf"
)

type fakeTracepointLink struct {
	name   string
	closed atomic.Bool
}

func (f *fakeTracepointLink) Close() error {
	f.closed.Store(true)
	return nil
}

func TestProbeTracefsReadable_MountinfoFallbackAndFailure(t *testing.T) {
	tmp := t.TempDir()
	primaryRoot := filepath.Join(tmp, "custom-tracefs")
	fallbackRoot := filepath.Join(tmp, "fallback-tracefs")
	missingRoot := filepath.Join(tmp, "missing-tracefs")

	writeIDFile := func(root string) {
		p := filepath.Join(root, "events", "syscalls", "sys_enter_recvfrom", "id")
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatalf("mkdir %s: %v", p, err)
		}
		if err := os.WriteFile(p, []byte("42\n"), 0644); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
	}

	writeIDFile(primaryRoot)
	writeIDFile(fallbackRoot)

	mountInfo := filepath.Join(tmp, "mountinfo")
	content := fmt.Sprintf(
		"100 1 0:12 / %s rw,nosuid,nodev - tracefs tracefs rw\n"+
			"101 1 0:13 / %s rw - ext4 /dev/sda1 rw\n",
		primaryRoot, missingRoot,
	)
	if err := os.WriteFile(mountInfo, []byte(content), 0644); err != nil {
		t.Fatalf("write mountinfo: %v", err)
	}

	// 1. mountinfo 优先命中
	ok, detail := ProbeTracefsReadable(mountInfo, []string{fallbackRoot})
	if !ok || !strings.Contains(detail, primaryRoot) {
		t.Fatalf("expected primary tracefs root %s, got ok=%v detail=%q", primaryRoot, ok, detail)
	}

	// 2. mountinfo 为空时回退至 fallbackRoot
	ok, detail = ProbeTracefsReadable(filepath.Join(tmp, "nonexistent-mountinfo"), []string{missingRoot, fallbackRoot})
	if !ok || !strings.Contains(detail, fallbackRoot) {
		t.Fatalf("expected fallback tracefs root %s, got ok=%v detail=%q", fallbackRoot, ok, detail)
	}

	// 3. 全部不可读时返回 false 与错误指引
	ok, detail = ProbeTracefsReadable(filepath.Join(tmp, "nonexistent-mountinfo"), []string{missingRoot})
	if ok || !strings.Contains(detail, "CAP_DAC_READ_SEARCH") {
		t.Fatalf("expected failure mentioning CAP_DAC_READ_SEARCH, got ok=%v detail=%q", ok, detail)
	}
}

func TestManager_LayeredCapabilitiesDecoupled(t *testing.T) {
	mgr := NewManager(ManagerConfig{
		CapabilityChecker: &mockCapabilityChecker{hasCaps: true, detail: "mock 4-cap"},
		TracefsProbe: func() (bool, string) {
			return false, "tracefs denied"
		},
	})

	hasCaps, _, _ := mgr.CheckCapabilities()
	if !hasCaps {
		t.Fatalf("base CheckCapabilities must stay true when only tracefs is unreadable")
	}
	tcpOK, tcpDetail := mgr.CheckTCPIngressCapabilities()
	if tcpOK || !strings.Contains(tcpDetail, "tracefs denied") {
		t.Fatalf("expected TCP ingress cap false with tracefs denied, got ok=%v detail=%q", tcpOK, tcpDetail)
	}

	mgrNoBase := NewManager(ManagerConfig{
		CapabilityChecker: &mockCapabilityChecker{hasCaps: false, missing: []string{"CAP_BPF"}, detail: "no bpf"},
		TracefsProbe: func() (bool, string) {
			t.Fatalf("tracefs probe should not run when base caps are missing")
			return true, ""
		},
	})
	if ok, _ := mgrNoBase.CheckTCPIngressCapabilities(); ok {
		t.Fatalf("expected false when base caps missing")
	}
}

func TestManager_AttachCaptureTracepoints_CriticalSetAcceptAltAndPartialCleanup(t *testing.T) {
	// 1. 全 11 项成功
	mgr := NewManager(ManagerConfig{
		CapabilityChecker: &mockCapabilityChecker{hasCaps: true, detail: "ok"},
	})
	var links []*fakeTracepointLink
	mgr.attachTracepointFn = func(group, name string, prog *ebpf.Program) (io.Closer, error) {
		l := &fakeTracepointLink{name: group + "/" + name}
		links = append(links, l)
		return l, nil
	}
	mgr.mu.Lock()
	err := mgr.attachCaptureTracepointsLocked()
	mgr.mu.Unlock()
	if err != nil {
		t.Fatalf("expected all 11 attach success, got %v", err)
	}
	if mgr.ActiveRWLinkCount() != 11 {
		t.Fatalf("expected 11 active links, got %d", mgr.ActiveRWLinkCount())
	}

	// 2. arm64 兼容：sys_exit_accept 不存在，sys_exit_accept4 成功 -> 放行
	mgr.mu.Lock()
	mgr.detachCaptureTracepointsLocked()
	mgr.attachTracepointFn = func(group, name string, prog *ebpf.Program) (io.Closer, error) {
		if name == "sys_exit_accept" {
			return nil, errors.New("no such file or directory")
		}
		return &fakeTracepointLink{name: name}, nil
	}
	err = mgr.attachCaptureTracepointsLocked()
	mgr.mu.Unlock()
	if err != nil {
		t.Fatalf("expected arm64 accept4-only attach to succeed, got %v", err)
	}
	if mgr.ActiveRWLinkCount() != 10 {
		t.Fatalf("expected 10 active links, got %d", mgr.ActiveRWLinkCount())
	}

	// 3. 必选集任一失败（包括 read/write/sendto/close）-> 全部已挂 link Close、rwLinks==nil、可重试恢复
	for _, failName := range []string{"sys_enter_read", "sys_exit_write", "sys_enter_recvfrom", "sys_exit_sendto", "sys_enter_close"} {
		t.Run("required_fail_"+failName, func(t *testing.T) {
			m := NewManager(ManagerConfig{
				CapabilityChecker: &mockCapabilityChecker{hasCaps: true, detail: "ok"},
			})
			var created []*fakeTracepointLink
			shouldFail := true
			m.attachTracepointFn = func(group, name string, prog *ebpf.Program) (io.Closer, error) {
				if shouldFail && name == failName {
					return nil, errors.New("permission denied")
				}
				l := &fakeTracepointLink{name: name}
				created = append(created, l)
				return l, nil
			}
			m.mu.Lock()
			attachErr := m.attachCaptureTracepointsLocked()
			m.mu.Unlock()
			if attachErr == nil || !strings.Contains(attachErr.Error(), failName) || !strings.Contains(attachErr.Error(), "permission denied") {
				t.Fatalf("expected error mentioning %s and permission denied, got %v", failName, attachErr)
			}
			if m.ActiveRWLinkCount() != 0 {
				t.Fatalf("expected rwLinks cleared after partial failure, got %d", m.ActiveRWLinkCount())
			}
			for _, l := range created {
				if !l.closed.Load() {
					t.Fatalf("partial link %s was not closed on rollback", l.name)
				}
			}

			// 权限恢复后重试应完整挂载 11 个
			shouldFail = false
			m.mu.Lock()
			retryErr := m.attachCaptureTracepointsLocked()
			m.mu.Unlock()
			if retryErr != nil || m.ActiveRWLinkCount() != 11 {
				t.Fatalf("expected retry to attach 11 links, got err=%v count=%d", retryErr, m.ActiveRWLinkCount())
			}
		})
	}

	// 4. accept4 与 accept 双双失败 -> 回滚报错
	mBoth := NewManager(ManagerConfig{
		CapabilityChecker: &mockCapabilityChecker{hasCaps: true, detail: "ok"},
	})
	var createdBoth []*fakeTracepointLink
	mBoth.attachTracepointFn = func(group, name string, prog *ebpf.Program) (io.Closer, error) {
		if name == "sys_exit_accept4" || name == "sys_exit_accept" {
			return nil, errors.New("permission denied")
		}
		l := &fakeTracepointLink{name: name}
		createdBoth = append(createdBoth, l)
		return l, nil
	}
	mBoth.mu.Lock()
	errBoth := mBoth.attachCaptureTracepointsLocked()
	mBoth.mu.Unlock()
	if errBoth == nil || !strings.Contains(errBoth.Error(), "accept") {
		t.Fatalf("expected accept group failure, got %v", errBoth)
	}
	if mBoth.ActiveRWLinkCount() != 0 {
		t.Fatalf("expected 0 active links after accept failure, got %d", mBoth.ActiveRWLinkCount())
	}
	for _, l := range createdBoth {
		if !l.closed.Load() {
			t.Fatalf("link %s not closed after accept group failure", l.name)
		}
	}
}

func TestManager_SyncMonitors_PureMeshSkipsTCP_TCPFailReturnsIngressUnavailable(t *testing.T) {
	mgr := NewManager(ManagerConfig{
		CapabilityChecker: &mockCapabilityChecker{hasCaps: true, detail: "ok"},
	})
	mgr.attached = true
	attachCalls := 0
	mgr.attachTracepointFn = func(group, name string, prog *ebpf.Program) (io.Closer, error) {
		attachCalls++
		return nil, errors.New("permission denied")
	}

	// 1. 纯 Mesh 进程：不挂 TCP tracepoints，直接成功
	if _, err := mgr.SyncMonitors(101, []agentproto.ProcessMonitorSpec{
		{ProcessID: 1, Transports: []string{"dophi_mesh"}},
	}); err != nil {
		t.Fatalf("pure mesh SyncMonitors should not fail on TCP tracepoint error, got %v", err)
	}
	if attachCalls != 0 {
		t.Fatalf("expected 0 tracepoint attach calls for pure mesh, got %d", attachCalls)
	}

	// 2. 空 specs：不挂 TCP tracepoints
	if _, err := mgr.SyncMonitors(102, nil); err != nil {
		t.Fatalf("empty specs SyncMonitors should not fail, got %v", err)
	}
	if attachCalls != 0 {
		t.Fatalf("expected 0 tracepoint attach calls for empty specs, got %d", attachCalls)
	}

	// 3. 混合/TCP 进程：挂载失败必须 fail-fast 返回 INGRESS_UNAVAILABLE 并复位 sessionID
	diags, err := mgr.SyncMonitors(103, []agentproto.ProcessMonitorSpec{
		{ProcessID: 10, Transports: []string{"dophi_mesh"}},
		{ProcessID: 20, ListenPort: 8080, Transports: []string{"tcp"}},
	})
	if err == nil {
		t.Fatalf("expected TCP SyncMonitors to fail-fast when tracepoints fail")
	}
	if len(diags) != 1 || diags[0].ProcessID != 20 || diags[0].Status != "INGRESS_UNAVAILABLE" {
		t.Fatalf("expected INGRESS_UNAVAILABLE diag for process 20, got %+v", diags)
	}
	mgr.mu.Lock()
	sid := mgr.sessionID
	mgr.mu.Unlock()
	if sid != 0 {
		t.Fatalf("expected sessionID reset to 0 on fail-fast, got %d", sid)
	}
}

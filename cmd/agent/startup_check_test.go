package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestDefaultRequireCapsIsTrue(t *testing.T) {
	if !defaultRequireCaps {
		t.Fatalf("expected defaultRequireCaps=true so agent fails fast on missing permissions")
	}
}

func TestEvaluateStartupPrerequisites(t *testing.T) {
	validProc := t.TempDir()
	missingProc := filepath.Join(validProc, "nonexistent-proc")

	okDeps := func() startupCheckDeps {
		return startupCheckDeps{
			goos:     "linux",
			euid:     0,
			procRoot: validProc,
			checkCaps: func() (bool, []string, string) {
				return true, nil, "EUID=0 (Full root privileges)"
			},
			checkTracefs: func() (bool, string) {
				return true, "tracefs 可读 (/sys/kernel/tracing/events/syscalls/sys_enter_recvfrom/id)"
			},
			detectCgroupV2: func() (string, string) {
				return "/sys/fs/cgroup", "cgroup2"
			},
		}
	}

	t.Run("all_pass", func(t *testing.T) {
		failures, capSummary, tracefsSummary := evaluateStartupPrerequisites(okDeps())
		if len(failures) != 0 {
			t.Fatalf("expected 0 failures, got %+v", failures)
		}
		if capSummary == "" || tracefsSummary == "" {
			t.Fatalf("expected summaries populated, got cap=%q tracefs=%q", capSummary, tracefsSummary)
		}
	})

	t.Run("non_linux", func(t *testing.T) {
		d := okDeps()
		d.goos = "darwin"
		failures, _, _ := evaluateStartupPrerequisites(d)
		if len(failures) != 1 || failures[0].Item != "操作系统" {
			t.Fatalf("expected OS failure, got %+v", failures)
		}
	})

	t.Run("missing_base_caps", func(t *testing.T) {
		d := okDeps()
		d.euid = 1006
		d.checkCaps = func() (bool, []string, string) {
			return false, []string{"CAP_BPF", "CAP_NET_ADMIN"}, "CapEff=0x0"
		}
		failures, _, _ := evaluateStartupPrerequisites(d)
		if len(failures) != 1 || !strings.Contains(failures[0].Reason, "CAP_BPF") {
			t.Fatalf("expected base cap failure, got %+v", failures)
		}
	})

	t.Run("four_caps_without_tracefs", func(t *testing.T) {
		d := okDeps()
		d.euid = 1006
		d.checkCaps = func() (bool, []string, string) {
			return true, nil, "特权完整 (CapEff: 0xc000081000)"
		}
		d.checkTracefs = func() (bool, string) {
			return false, "tracefs 不可读: permission denied"
		}
		failures, _, _ := evaluateStartupPrerequisites(d)
		if len(failures) != 1 || !strings.Contains(failures[0].Item, "Tracefs") {
			t.Fatalf("expected tracefs failure when 4-cap present but tracefs unreadable, got %+v", failures)
		}
		report := formatStartupFailureReport("./code-contract-agent", 1006, failures)
		if !strings.Contains(report, "sudo ./code-contract-agent") || !strings.Contains(report, "cap_dac_read_search") || !strings.Contains(report, "--doctor") {
			t.Fatalf("report missing actionable guidance: %s", report)
		}
	})

	t.Run("missing_cgroup2", func(t *testing.T) {
		d := okDeps()
		d.detectCgroupV2 = func() (string, string) {
			return "/sys/fs/cgroup", "tmpfs"
		}
		failures, _, _ := evaluateStartupPrerequisites(d)
		if len(failures) != 1 || !strings.Contains(failures[0].Item, "Cgroup v2") {
			t.Fatalf("expected cgroup2 failure, got %+v", failures)
		}
	})

	t.Run("missing_procroot", func(t *testing.T) {
		d := okDeps()
		d.procRoot = missingProc
		failures, _, _ := evaluateStartupPrerequisites(d)
		if len(failures) != 1 || !strings.Contains(failures[0].Item, "Procfs") {
			t.Fatalf("expected procfs failure, got %+v", failures)
		}
	})

	t.Run("multiple_failures_all_reported", func(t *testing.T) {
		d := okDeps()
		d.goos = "darwin"
		d.euid = 1006
		d.procRoot = missingProc
		d.checkCaps = func() (bool, []string, string) {
			return false, []string{"CAP_BPF"}, "no caps"
		}
		d.checkTracefs = func() (bool, string) {
			return false, "permission denied"
		}
		d.detectCgroupV2 = func() (string, string) {
			return "/sys/fs/cgroup", "cgroup"
		}
		failures, _, _ := evaluateStartupPrerequisites(d)
		if len(failures) != 5 {
			t.Fatalf("expected all 5 failures reported without short-circuit, got %d: %+v", len(failures), failures)
		}
	})
}

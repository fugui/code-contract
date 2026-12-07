package csg_test

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"code-contract/internal/agent/csg"
	"code-contract/pkg/agentproto"
	"code-contract/pkg/csgdlink"
	"code-contract/pkg/csgmock"
)

func setupDualTenantProcFS(t *testing.T) string {
	t.Helper()
	// 198.51.100.10 -> 0A6433C6
	// 31800 -> 7C38, 31806 -> 7C3E, 10053 -> 2745, 17278 -> 437E
	procRoot := t.TempDir()
	_ = os.MkdirAll(filepath.Join(procRoot, "net"), 0o755)
	fakeTCP := strings.Join([]string{
		"  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode",
		"   0: 0A6433C6:7C38 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 30001", // DophiServer root :31800
		"   1: 0A6433C6:7C3E 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 30002", // DophiServer tenant-a :31806
		"   2: 0A6433C6:2745 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 30003", // BizProc root :10053
		"   3: 0A6433C6:437E 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 30004", // BizProc tenant-a :17278
	}, "\n") + "\n"
	_ = os.WriteFile(filepath.Join(procRoot, "net", "tcp"), []byte(fakeTCP), 0o644)

	mkProc := func(pid, inode, comm, home string) {
		pDir := filepath.Join(procRoot, pid)
		_ = os.MkdirAll(filepath.Join(pDir, "fd"), 0o755)
		_ = os.WriteFile(filepath.Join(pDir, "comm"), []byte(comm+"\n"), 0o644)
		_ = os.WriteFile(filepath.Join(pDir, "cmdline"), []byte(home+"/SW/bin/"+comm), 0o644)
		_ = os.Symlink(home+"/SW/bin/"+comm, filepath.Join(pDir, "exe"))
		_ = os.Symlink(home+"/SW", filepath.Join(pDir, "cwd"))
		_ = os.Symlink("socket:["+inode+"]", filepath.Join(pDir, "fd", "3"))
	}
	mkProc("20100", "30001", "DophiServer", "/home/root")
	mkProc("20300", "30002", "DophiServer", "/home/tenant-a")
	mkProc("20101", "30003", "BizProc", "/home/root")
	mkProc("20301", "30004", "BizProc", "/home/tenant-a")
	return procRoot
}

func TestResolveDialTarget_FourTierPipelineAndEdgeCases(t *testing.T) {
	ctx := context.Background()

	t.Run("L0_ExplicitOverridesAll_AndWildcardFallsBack", func(t *testing.T) {
		res, err := csg.ResolveDialTarget(ctx, csg.DialTargetResolveInput{
			Strategy:         agentproto.CSGStrategyPassthrough,
			ExplicitDialAddr: "0.0.0.0:17278",
			FallbackHostIP:   "198.51.100.10",
			ProcessSpec: agentproto.ProcessMonitorSpec{
				ProcessID:  1,
				ListenPort: 10053,
			},
			IngressServices: []string{"BizService-BizService"},
		})
		if err != nil {
			t.Fatalf("L0 explicit failed: %v", err)
		}
		if res.DialAddr != "198.51.100.10:17278" || res.ResolveSource != agentproto.ResolveSourceExplicit || !res.Adapted {
			t.Fatalf("unexpected L0 resolution: %+v", res)
		}
	})

	t.Run("L1_CSGSub_DualTenantMeshReturns422WithExactPIDAndPort", func(t *testing.T) {
		csgRoot := csgmock.NewMockCSGServer("127.0.0.1:0")
		if err := csgRoot.Start(); err != nil {
			t.Fatalf("start csgRoot: %v", err)
		}
		defer csgRoot.Close()

		csgTenantA := csgmock.NewMockCSGServer("127.0.0.1:0")
		if err := csgTenantA.Start(); err != nil {
			t.Fatalf("start csgTenantA: %v", err)
		}
		defer csgTenantA.Close()

		csgRoot.SeedInstance(csgdlink.Instance{
			ClientID: 1, ProcID: 20101, Addr: "dophi_mesh://ipv4:198.51.100.10:10053", Name64: "BizService-BizService",
		})
		csgTenantA.SeedInstance(csgdlink.Instance{
			ClientID: 2, ProcID: 20301, Addr: "dophi_mesh://ipv4:198.51.100.10:17278", Name64: "BizService-BizService",
		})

		_, errA := csg.ResolveDialTarget(ctx, csg.DialTargetResolveInput{
			Strategy:        agentproto.CSGStrategyPassthrough,
			CSGAddr:         csgTenantA.Addr(),
			IngressServices: []string{"BizService-BizService"},
			ProcessSpec:     agentproto.ProcessMonitorSpec{ProcessID: 1, ListenPort: 10053},
		})
		var meshErrA *csg.MeshUnsupportedError
		if !errors.As(errA, &meshErrA) || !errors.Is(errA, csg.ErrDataPlaneMeshUnsupported) {
			t.Fatalf("expected MeshUnsupportedError for tenant-a, got %v", errA)
		}
		if meshErrA.Snapshot.ResolvedPID != 20301 || meshErrA.Snapshot.DialPort != 17278 {
			t.Fatalf("expected tenant-a PID 20301 / port 17278, got %+v", meshErrA.Snapshot)
		}
		if strings.Contains(meshErrA.Error(), "MOCK_SERVER") || !strings.Contains(meshErrA.Error(), "cros_tcpadapter") {
			t.Fatalf("422 error message must point to cros_tcpadapter without MOCK_SERVER hint: %q", meshErrA.Error())
		}

		_, errR := csg.ResolveDialTarget(ctx, csg.DialTargetResolveInput{
			Strategy:        agentproto.CSGStrategyMockServer,
			CSGAddr:         csgRoot.Addr(),
			IngressServices: []string{"BizService-BizService"},
			ProcessSpec:     agentproto.ProcessMonitorSpec{ProcessID: 1, Transports: []string{"MESH"}},
		})
		var meshErrR *csg.MeshUnsupportedError
		if !errors.As(errR, &meshErrR) {
			t.Fatalf("expected MeshUnsupportedError even in MOCK_SERVER for pure mesh SUT, got %v", errR)
		}
	})

	t.Run("L1_CSGSub_GhostRegistrationRejected_FallsBackToL2ProcScan", func(t *testing.T) {
		procRoot := setupDualTenantProcFS(t)
		mockCSG := csgmock.NewMockCSGServer("127.0.0.1:0")
		if err := mockCSG.Start(); err != nil {
			t.Fatalf("start mockCSG: %v", err)
		}
		defer mockCSG.Close()

		// 注册一个 PID 99999 已退出或 PID 20301 但监听端口写错成 19999 的幽灵记录
		mockCSG.SeedInstance(csgdlink.Instance{
			ClientID: 1, ProcID: 20301, Addr: "tcp://ipv4:198.51.100.10:19999", Name64: "BizService-BizService",
		})

		res, err := csg.ResolveDialTarget(ctx, csg.DialTargetResolveInput{
			Strategy:        agentproto.CSGStrategyPassthrough,
			CSGAddr:         mockCSG.Addr(),
			ProcRoot:        procRoot,
			VerifyProc:      true,
			IngressServices: []string{"BizService-BizService"},
			ProcessSpec: agentproto.ProcessMonitorSpec{
				ProcessID:  1,
				ListenPort: 17278,
				CmdPattern: "BizProc",
				RootPath:   "/home/tenant-a/SW",
			},
		})
		if err != nil {
			t.Fatalf("expected L2 /proc scan fallback to succeed, got %v", err)
		}
		if res.ResolveSource != agentproto.ResolveSourceL1Scan || res.DialAddr != "198.51.100.10:17278" || res.ResolvedPID != 20301 {
			t.Fatalf("unexpected L2 fallback resolution: %+v", res)
		}
	})

	t.Run("L1_CSGSub_AmbiguousMultiInstanceRefusesToGuess_AndExactDisambiguates", func(t *testing.T) {
		procRoot := setupDualTenantProcFS(t)
		mockCSG := csgmock.NewMockCSGServer("127.0.0.1:0")
		if err := mockCSG.Start(); err != nil {
			t.Fatalf("start mockCSG: %v", err)
		}
		defer mockCSG.Close()

		// 同一套环境并存两个真实实例（注册在同一服务名或同前缀下，模拟多实例歧义）
		mockCSG.SeedInstance(csgdlink.Instance{
			ClientID: 1, ProcID: 20101, Addr: "tcp://ipv4:198.51.100.10:10053", Name64: "SSPMonitorService-1-20101",
		})
		mockCSG.SeedInstance(csgdlink.Instance{
			ClientID: 2, ProcID: 20301, Addr: "tcp://ipv4:198.51.100.10:17278", Name64: "SSPMonitorService-1-20301",
		})

		// 1. 若按其中之一（MockCSGServer 归一化后返回 2 个同前缀实例）且均无精确 Name64 匹配 -> 拒绝猜测返回 409 AMBIGUOUS_TARGET
		_, err := csg.ResolveDialTarget(ctx, csg.DialTargetResolveInput{
			Strategy:        agentproto.CSGStrategyPassthrough,
			CSGAddr:         mockCSG.Addr(),
			ProcRoot:        procRoot,
			VerifyProc:      true,
			IngressServices: []string{"SSPMonitorService-1"},
		})
		var ambErr *csg.AmbiguousTargetError
		if !errors.As(err, &ambErr) || len(ambErr.Candidates) != 2 {
			t.Fatalf("expected AmbiguousTargetError with 2 candidates, got err=%v", err)
		}

		// 2. 精确全名在 Name64 精确匹配后必唯一
		// 用不同服务名但在同一套多实例场景下：如果其中一个 Name64 == svc，则精确匹配胜出
		mockCSG2 := csgmock.NewMockCSGServer("127.0.0.1:0")
		_ = mockCSG2.Start()
		defer mockCSG2.Close()
		mockCSG2.SeedInstance(csgdlink.Instance{
			ClientID: 1, ProcID: 20101, Addr: "tcp://ipv4:198.51.100.10:10053", Name64: "BizService-Root",
		})
		mockCSG2.SeedInstance(csgdlink.Instance{
			ClientID: 2, ProcID: 20301, Addr: "tcp://ipv4:198.51.100.10:17278", Name64: "BizService-TenantA",
		})
		resExact, err := csg.ResolveDialTarget(ctx, csg.DialTargetResolveInput{
			Strategy:        agentproto.CSGStrategyPassthrough,
			CSGAddr:         mockCSG2.Addr(),
			ProcRoot:        procRoot,
			VerifyProc:      true,
			IngressServices: []string{"BizService-TenantA"},
		})
		if err != nil || resExact.DialAddr != "198.51.100.10:17278" || resExact.ResolvedPID != 20301 {
			t.Fatalf("expected exact Name64 match to win, got res=%+v err=%v", resExact, err)
		}
	})

	t.Run("MultiServiceConsistencyCheck_RejectsSplitPIDs", func(t *testing.T) {
		procRoot := setupDualTenantProcFS(t)
		mockCSG := csgmock.NewMockCSGServer("127.0.0.1:0")
		_ = mockCSG.Start()
		defer mockCSG.Close()
		mockCSG.SeedInstance(csgdlink.Instance{
			ClientID: 1, ProcID: 20101, Addr: "tcp://ipv4:198.51.100.10:10053", Name64: "SvcA-SvcA",
		})
		mockCSG.SeedInstance(csgdlink.Instance{
			ClientID: 2, ProcID: 20301, Addr: "tcp://ipv4:198.51.100.10:17278", Name64: "SvcB-SvcB",
		})
		_, err := csg.ResolveDialTarget(ctx, csg.DialTargetResolveInput{
			Strategy:        agentproto.CSGStrategyPassthrough,
			CSGAddr:         mockCSG.Addr(),
			ProcRoot:        procRoot,
			VerifyProc:      true,
			IngressServices: []string{"SvcA-SvcA", "SvcB-SvcB"},
		})
		var ambErr *csg.AmbiguousTargetError
		if !errors.As(err, &ambErr) || len(ambErr.Candidates) != 2 {
			t.Fatalf("expected AmbiguousTargetError for split multi-service PIDs, got %v", err)
		}
	})

	t.Run("DriftAdaptation_Vs_StrictPin409_AndSubZero404", func(t *testing.T) {
		mockCSG := csgmock.NewMockCSGServer("127.0.0.1:0")
		_ = mockCSG.Start()
		defer mockCSG.Close()
		mockCSG.SeedInstance(csgdlink.Instance{
			ClientID: 1, ProcID: 20301, Addr: "tcp://ipv4:198.51.100.10:17278", Name64: "BizService-BizService",
		})

		// 1. 交互式默认自动适配
		res, err := csg.ResolveDialTarget(ctx, csg.DialTargetResolveInput{
			Strategy:        agentproto.CSGStrategyPassthrough,
			CSGAddr:         mockCSG.Addr(),
			IngressServices: []string{"BizService-BizService"},
			ProcessSpec:     agentproto.ProcessMonitorSpec{ProcessID: 1, ListenPort: 10053},
			StrictPin:       false,
		})
		if err != nil {
			t.Fatalf("expected auto-adapt success, got %v", err)
		}
		if !res.Adapted || res.DialAddr != "198.51.100.10:17278" || res.RegisteredDialAddr != "127.0.0.1:10053" {
			t.Fatalf("unexpected adapted snapshot: %+v", res)
		}

		// 2. StrictPin=true 时返回 409 DialTargetDriftError
		_, errStrict := csg.ResolveDialTarget(ctx, csg.DialTargetResolveInput{
			Strategy:        agentproto.CSGStrategyPassthrough,
			CSGAddr:         mockCSG.Addr(),
			IngressServices: []string{"BizService-BizService"},
			ProcessSpec:     agentproto.ProcessMonitorSpec{ProcessID: 1, ListenPort: 10053},
			StrictPin:       true,
		})
		var driftErr *csg.DialTargetDriftError
		if !errors.As(errStrict, &driftErr) || driftErr.ResolvedAddr != "198.51.100.10:17278" {
			t.Fatalf("expected DialTargetDriftError, got %v", errStrict)
		}

		// 3. SUB 零命中且无兜底 ListenPort -> 404 ServiceNotPublishedError
		_, err404 := csg.ResolveDialTarget(ctx, csg.DialTargetResolveInput{
			Strategy:        agentproto.CSGStrategyPassthrough,
			CSGAddr:         mockCSG.Addr(),
			IngressServices: []string{"UnpublishedSvc-UnpublishedSvc"},
			ProcessSpec:     agentproto.ProcessMonitorSpec{ProcessID: 1, ListenPort: 0},
		})
		var notPubErr *csg.ServiceNotPublishedError
		if !errors.As(err404, &notPubErr) {
			t.Fatalf("expected ServiceNotPublishedError (404), got %v", err404)
		}

		// 4. L3 DB 缓存兜底 + 0.0.0.0 回落 FallbackHostIP
		resDB, errDB := csg.ResolveDialTarget(ctx, csg.DialTargetResolveInput{
			Strategy:        agentproto.CSGStrategyPassthrough,
			FallbackHostIP:  "198.51.100.10",
			IngressServices: []string{"UnpublishedSvc-UnpublishedSvc"},
			ProcessSpec:     agentproto.ProcessMonitorSpec{ProcessID: 1, ListenIP: "0.0.0.0", ListenPort: 18080},
		})
		if errDB != nil || resDB.ResolveSource != agentproto.ResolveSourceDBCache || resDB.DialAddr != "198.51.100.10:18080" {
			t.Fatalf("expected DB_CACHE fallback with 0.0.0.0 -> 198.51.100.10:18080, got res=%+v err=%v", resDB, errDB)
		}
	})
}

func TestResolveNonWildcardIP(t *testing.T) {
	if got := csg.ResolveNonWildcardIP("", "0.0.0.0", "::", "198.51.100.10", "127.0.0.1"); got != "198.51.100.10" {
		t.Fatalf("ResolveNonWildcardIP got %q, want 198.51.100.10", got)
	}
	if got := csg.ResolveNonWildcardIP("0.0.0.0", ""); got != "127.0.0.1" {
		t.Fatalf("ResolveNonWildcardIP fallback got %q, want 127.0.0.1", got)
	}
	_ = net.IPv4(127, 0, 0, 1)
}

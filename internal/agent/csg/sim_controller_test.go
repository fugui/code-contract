package csg_test

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"code-contract/internal/agent/csg"
	"code-contract/pkg/agentproto"
	"code-contract/pkg/csgdlink"
	"code-contract/pkg/csgmock"
)

func TestSimController_ClientInject_DynamicPortNoRestart(t *testing.T) {
	mockCSG := csgmock.NewMockCSGServer("127.0.0.1:0")
	if err := mockCSG.Start(); err != nil {
		t.Fatalf("mockCSG.Start failed: %v", err)
	}
	defer mockCSG.Close()

	mockCSG.SeedInstance(csgdlink.Instance{
		ClientID: 11,
		ProcID:   6001,
		Addr:     "tcp://ipv4:127.0.0.1:38888",
		Name64:   "TradeSvc-TradeSvc",
	})

	ctrl := csg.NewSimController()
	out, err := ctrl.Prepare(context.Background(), csg.SimPrepareInput{
		Strategy:       agentproto.CSGStrategyClientInject,
		CSGAddr:        mockCSG.Addr(),
		ListenPort:     20001, // stale SSOT port
		TargetServices: []string{"TradeSvc-TradeSvc"},
		Timeout:        2 * time.Second,
	})
	if err != nil {
		t.Fatalf("Prepare CLIENT_INJECT failed: %v", err)
	}
	defer func() { _ = ctrl.Cleanup() }()

	if out.TargetDialAddr != "127.0.0.1:38888" {
		t.Fatalf("TargetDialAddr = %q, want 127.0.0.1:38888", out.TargetDialAddr)
	}
	if err := ctrl.Cleanup(); err != nil {
		t.Fatalf("Cleanup failed: %v", err)
	}

	// Zero GET_BIND_ADDR / FREE_BIND_ADDR must be sent, and no lingering SUB remains.
	for _, st := range mockCSG.ObservedControlSubtypes() {
		if st == csgdlink.SubTypeGetBindAddr || st == csgdlink.SubTypeFreeBindAddr {
			t.Fatalf("FORBIDDEN bind addr call observed: subtype=%d", st)
		}
	}
	if len(mockCSG.Snapshot().Clients) != 0 {
		t.Fatalf("expected 0 dangling CSG subscriptions after CLIENT_INJECT, got %+v", mockCSG.Snapshot().Clients)
	}
}

func TestSimController_ClientInject_PureMeshReturns422(t *testing.T) {
	mockCSG := csgmock.NewMockCSGServer("127.0.0.1:0")
	if err := mockCSG.Start(); err != nil {
		t.Fatalf("mockCSG.Start failed: %v", err)
	}
	defer mockCSG.Close()

	mockCSG.SeedInstance(csgdlink.Instance{
		ClientID: 12,
		ProcID:   6002,
		Addr:     "dophi_mesh://ipv4:127.0.0.1:39001",
		Name64:   "MeshOnlySvc-MeshOnlySvc",
	})

	ctrl := csg.NewSimController()
	_, err := ctrl.Prepare(context.Background(), csg.SimPrepareInput{
		Strategy:       agentproto.CSGStrategyClientInject,
		CSGAddr:        mockCSG.Addr(),
		TargetServices: []string{"MeshOnlySvc-MeshOnlySvc"},
		Timeout:        2 * time.Second,
	})
	if !errors.Is(err, csg.ErrDataPlaneMeshUnsupported) {
		t.Fatalf("expected ErrDataPlaneMeshUnsupported (422), got %v", err)
	}
	rep := ctrl.Report()
	if rep == nil || rep.ErrorCode != csg.ErrCodeDataPlaneMeshUnsupported {
		t.Fatalf("expected error_code %s, got %+v", csg.ErrCodeDataPlaneMeshUnsupported, rep)
	}
}

func TestSimController_PubStub_ConflictReturns409_AbsenceZeroBindAddrAnd5ExitCleanup(t *testing.T) {
	t.Run("ConflictReturns409WithoutCallingPub", func(t *testing.T) {
		mockCSG := csgmock.NewMockCSGServer("127.0.0.1:0")
		if err := mockCSG.Start(); err != nil {
			t.Fatalf("mockCSG.Start failed: %v", err)
		}
		defer mockCSG.Close()

		mockCSG.SeedInstance(csgdlink.Instance{
			ClientID: 21,
			ProcID:   7001,
			Addr:     "tcp://ipv4:127.0.0.1:28001",
			Name64:   "DownstreamSvc-DownstreamSvc",
		})

		ctrl := csg.NewSimController()
		_, err := ctrl.Prepare(context.Background(), csg.SimPrepareInput{
			Strategy:       agentproto.CSGStrategyPubStub,
			CSGAddr:        mockCSG.Addr(),
			MockDataPort:   18999,
			TargetServices: []string{"DownstreamSvc-DownstreamSvc"},
			Timeout:        2 * time.Second,
		})
		if !errors.Is(err, csg.ErrServiceAlreadyPublished) {
			t.Fatalf("expected ErrServiceAlreadyPublished (409), got %v", err)
		}
		for _, st := range mockCSG.ObservedControlSubtypes() {
			if st == csgdlink.SubTypePub || st == csgdlink.SubTypeGetBindAddr || st == csgdlink.SubTypeFreeBindAddr {
				t.Fatalf("unexpected mutation frame %d after conflict 409", st)
			}
		}
	})

	t.Run("AbsencePublishesAndCleansUpIdempotently", func(t *testing.T) {
		mockCSG := csgmock.NewMockCSGServer("127.0.0.1:0")
		if err := mockCSG.Start(); err != nil {
			t.Fatalf("mockCSG.Start failed: %v", err)
		}
		defer mockCSG.Close()

		ctrl := csg.NewSimController()
		_, err := ctrl.Prepare(context.Background(), csg.SimPrepareInput{
			Strategy:       agentproto.CSGStrategyPubStub,
			CSGAddr:        mockCSG.Addr(),
			MockDataPort:   18999,
			TargetServices: []string{"DownstreamSvc-DownstreamSvc"},
			Timeout:        2 * time.Second,
		})
		if err != nil {
			t.Fatalf("Prepare PUB_STUB failed: %v", err)
		}

		snap := mockCSG.Snapshot()
		if len(snap.Servers) != 1 || snap.Servers[0].ServerAddr != "tcp://ipv4:127.0.0.1:18999" {
			t.Fatalf("expected published stub on 18999, got %+v", snap.Servers)
		}
		for _, st := range mockCSG.ObservedControlSubtypes() {
			if st == csgdlink.SubTypeGetBindAddr || st == csgdlink.SubTypeFreeBindAddr {
				t.Fatalf("FORBIDDEN bind addr call observed in PUB_STUB: subtype=%d", st)
			}
		}

		// Idempotent cleanup across repeated exits (complete/cancel/purge/watchdog/signal)
		if err := ctrl.Cleanup(); err != nil {
			t.Fatalf("first Cleanup failed: %v", err)
		}
		if err := ctrl.Cleanup(); err != nil {
			t.Fatalf("second idempotent Cleanup failed: %v", err)
		}

		if len(mockCSG.Snapshot().Servers) != 0 {
			t.Fatalf("expected stub Unpub on Cleanup, remaining servers: %+v", mockCSG.Snapshot().Servers)
		}
		rep := ctrl.Report()
		if !rep.CleanupCompleted || len(rep.UnpublishedStubs) != 1 {
			t.Fatalf("unexpected PUB_STUB cleanup report: %+v", rep)
		}
	})
}

func TestSimController_MockServer_ZeroLeakAndSandboxReport(t *testing.T) {
	// Sentinel listener representing a real CSG server that MUST receive 0 connections.
	realCSG, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen sentinel realCSG failed: %v", err)
	}
	defer realCSG.Close()

	var realAccepted atomic.Int32
	go func() {
		for {
			c, aErr := realCSG.Accept()
			if aErr != nil {
				return
			}
			realAccepted.Add(1)
			_ = c.Close()
		}
	}()

	ctrl := csg.NewSimController()
	out, err := ctrl.Prepare(context.Background(), csg.SimPrepareInput{
		Strategy:     agentproto.CSGStrategyMockServer,
		CSGAddr:      realCSG.Addr().String(),
		MockDataPort: 19100,
		Snapshots: []agentproto.CSGSnapshotRecord{
			{
				ServiceName: "DownstreamSvc-DownstreamSvc",
				Addr:        "dophi_mesh://ipv4:10.0.0.9:33001",
				Transport:   "MESH",
			},
		},
		Timeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatalf("Prepare MOCK_SERVER failed: %v", err)
	}
	if out.MockCSGServer == nil {
		t.Fatalf("expected non-nil MockCSGServer")
	}

	// Route an SUT dlink connection into the in-process MockCSGServer via pipe (simulating EgressProxy mux)
	serverSide, clientSide := net.Pipe()
	go out.MockCSGServer.ServeConn(serverSide)

	dlinkCli := csgdlink.NewClient(clientSide)
	if _, err := dlinkCli.Register(2 * time.Second); err != nil {
		t.Fatalf("mock sandbox Register failed: %v", err)
	}
	if _, err := dlinkCli.ClientID(2 * time.Second); err != nil {
		t.Fatalf("mock sandbox ClientID failed: %v", err)
	}
	insts, err := dlinkCli.Sub("DownstreamSvc-DownstreamSvc", 2*time.Second)
	if err != nil {
		t.Fatalf("mock sandbox Sub failed: %v", err)
	}
	_ = dlinkCli.Close()

	if len(insts) != 1 || insts[0].Addr != "tcp://ipv4:10.0.0.9:33001" {
		t.Fatalf("expected Mesh->TCP rewritten addr in sandbox, got %+v", insts)
	}

	if err := ctrl.Cleanup(); err != nil {
		t.Fatalf("Cleanup MOCK_SERVER failed: %v", err)
	}
	if realAccepted.Load() != 0 {
		t.Fatalf("LEAK: sentinel realCSG received %d connections in MOCK_SERVER mode", realAccepted.Load())
	}
	rep := ctrl.Report()
	if !rep.CleanupCompleted || rep.RealCSGLeakCount != 0 || rep.MeshRewrites == 0 {
		t.Fatalf("unexpected sandbox report: %+v", rep)
	}
	if len(rep.SandboxSubscribedSvcs) != 1 || rep.SandboxSubscribedSvcs[0] != "DownstreamSvc-DownstreamSvc" {
		t.Fatalf("expected SandboxSubscribedSvcs [DownstreamSvc-DownstreamSvc], got %+v", rep.SandboxSubscribedSvcs)
	}
}

func TestSimController_MockServer_AllowsMeshToTCPRewriteWithout422(t *testing.T) {
	ctrl := csg.NewSimController()
	out, err := ctrl.Prepare(context.Background(), csg.SimPrepareInput{
		Strategy:     agentproto.CSGStrategyMockServer,
		CSGAddr:      "127.0.0.1:49999",
		MockDataPort: 19101,
		Snapshots: []agentproto.CSGSnapshotRecord{
			{
				ServiceName: "PureMeshSvc-PureMeshSvc",
				Addr:        "dophi_mesh://ipv4:192.168.1.50:41001",
				Transport:   "MESH",
			},
		},
		Timeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatalf("Prepare MOCK_SERVER failed: %v", err)
	}
	defer ctrl.Cleanup()

	serverSide, clientSide := net.Pipe()
	go out.MockCSGServer.ServeConn(serverSide)

	dlinkCli := csgdlink.NewClient(clientSide)
	_, _ = dlinkCli.Register(2 * time.Second)
	_, _ = dlinkCli.ClientID(2 * time.Second)

	var meshTrans [7]byte
	meshTrans[4] = 1 // ONLY MESH (Trans[1] == 0)

	insts, err := dlinkCli.SubWithTrans("PureMeshSvc-PureMeshSvc", meshTrans, 2*time.Second)
	if err != nil {
		t.Fatalf("SubWithTrans pure mesh failed: %v", err)
	}
	_ = dlinkCli.Close()

	if len(insts) != 1 || insts[0].Addr != "tcp://ipv4:192.168.1.50:41001" {
		t.Fatalf("expected Mesh->TCP rewritten address, got %+v", insts)
	}

	rep := ctrl.Report()
	if rep == nil {
		t.Fatalf("expected non-nil report")
	}
	if rep.ErrorCode != "" {
		t.Fatalf("expected ErrorCode to be empty, got %s: %s", rep.ErrorCode, rep.ErrorMessage)
	}
	if rep.MeshRewrites != 1 {
		t.Fatalf("expected MeshRewrites == 1, got %d", rep.MeshRewrites)
	}
}

func TestSimController_MockServer_BindAddrConfigAndDynamicPubTarget(t *testing.T) {
	t.Run("InvalidBindConfigReturnsErrInvalidBindConfig", func(t *testing.T) {
		ctrl := csg.NewSimController()
		_, err := ctrl.Prepare(context.Background(), csg.SimPrepareInput{
			Strategy:      agentproto.CSGStrategyMockServer,
			BindAckFormat: "invalid-format",
		})
		if !errors.Is(err, csg.ErrInvalidBindConfig) {
			t.Fatalf("expected ErrInvalidBindConfig, got %v", err)
		}
		_ = ctrl.Cleanup()
	})

	t.Run("PreferredPortInRangeAndDynamicPubUpdatesTarget", func(t *testing.T) {
		ctrl := csg.NewSimController()
		out, err := ctrl.Prepare(context.Background(), csg.SimPrepareInput{
			Strategy:        agentproto.CSGStrategyMockServer,
			ListenPort:      22105,
			IngressServices: []string{"OrderSvc-1"},
			BindAddrBegin:   22100,
			BindAddrEnd:     22110,
			BindAddrIP:      "127.0.0.1",
			BindAckFormat:   "short",
			Timeout:         2 * time.Second,
		})
		if err != nil {
			t.Fatalf("Prepare MOCK_SERVER failed: %v", err)
		}
		defer ctrl.Cleanup()

		conn, err := net.DialTimeout("tcp", out.MockCSGServer.Addr(), 2*time.Second)
		if err != nil {
			t.Fatalf("dial mock failed: %v", err)
		}
		defer conn.Close()

		regBody := make([]byte, 8)
		binary.BigEndian.PutUint32(regBody[0:4], 0xFFFFFFFF)
		binary.BigEndian.PutUint32(regBody[4:8], 9001)
		if err := csgdlink.WriteFrame(conn, csgdlink.NewRequestFrame(csgdlink.SubTypeRegister, regBody, 1), regBody); err != nil {
			t.Fatalf("write REGISTER failed: %v", err)
		}
		if _, _, err := csgdlink.ReadFrame(conn); err != nil {
			t.Fatalf("read REGISTER_ACK failed: %v", err)
		}

		// GET_BIND_ADDR -> preferred port 22105 in 8B format S.
		reqBody := make([]byte, csgdlink.GetBindAddrReqLen)
		if err := csgdlink.WriteFrame(conn, csgdlink.NewRequestFrame(csgdlink.SubTypeGetBindAddr, reqBody, 2), reqBody); err != nil {
			t.Fatalf("write GET_BIND_ADDR failed: %v", err)
		}
		ack, ackBody, err := csgdlink.ReadFrame(conn)
		if err != nil || ack.SubType != csgdlink.SubTypeGetBindAddrAck || len(ackBody) != csgdlink.BindAckLenShort {
			t.Fatalf("unexpected GET_BIND_ADDR_ACK: ack=%+v len=%d err=%v", ack, len(ackBody), err)
		}
		allocPort := binary.BigEndian.Uint16(ackBody[0:2])
		if allocPort != 22105 {
			t.Fatalf("expected preferred port 22105, got %d", allocPort)
		}

		// SUT publishes its newly bound ingress service -> ResolveTargetDialAddr updates dynamically.
		pubClient := csgdlink.NewClient(conn)
		_, _ = pubClient.ClientID(2 * time.Second)
		if err := pubClient.Pub("OrderSvc-1-9001", fmt.Sprintf("tcp://ipv4:127.0.0.1:%d", allocPort), 2*time.Second); err != nil {
			t.Fatalf("PUB failed: %v", err)
		}
		if got := ctrl.ResolveTargetDialAddr(); got != fmt.Sprintf("127.0.0.1:%d", allocPort) {
			t.Fatalf("ResolveTargetDialAddr = %q, want 127.0.0.1:%d", got, allocPort)
		}

		rep := ctrl.Report()
		if len(rep.SandboxPublishedSvcs) != 1 || rep.SandboxPublishedSvcs[0] != "OrderSvc-1-9001" {
			t.Fatalf("unexpected SandboxPublishedSvcs: %+v", rep.SandboxPublishedSvcs)
		}
		if len(rep.AllocatedBindPorts) != 1 || rep.AllocatedBindPorts[0] != 22105 {
			t.Fatalf("unexpected AllocatedBindPorts: %+v", rep.AllocatedBindPorts)
		}
	})
}

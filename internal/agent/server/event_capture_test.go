package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"code-contract/pkg/agentproto"
	"code-contract/pkg/ebpf"
	"code-contract/pkg/transport"
)

type stubEventCapChecker struct {
	hasCaps bool
	detail  string
}

func (s *stubEventCapChecker) CheckCapabilities() (bool, []string, string) {
	return s.hasCaps, nil, s.detail
}

type stubPubsubLink struct {
	closed atomic.Int32
}

func (l *stubPubsubLink) Close() error {
	l.closed.Add(1)
	return nil
}

func TestAgentServer_HandshakeContractEvent_AndSyncLifecycle(t *testing.T) {
	root := t.TempDir()
	for _, p := range []string{"77177", "77178"} {
		if err := os.Mkdir(filepath.Join(root, p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, p, "cmdline"), []byte("sc_proc\x00--role="+p+"\x00"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	srv, err := NewAgentServer(AgentServerConfig{
		ProcRoot:          root,
		ListenAddr:        "127.0.0.1:0",
		AllowIPs:          []string{"127.0.0.1"},
		CapabilityChecker: &stubEventCapChecker{hasCaps: true, detail: "mock ok"},
	})
	if err != nil {
		t.Fatalf("NewAgentServer failed: %v", err)
	}

	var uid uint32
	srv.pidUIDLookup = func(uint32) (uint32, string, error) { return 0, "", nil }
	var attachedPIDs []uint32
	var attachedTopics []string
	var link *stubPubsubLink
	srv.syncMonitorsFn = func(sessionID uint64, specs []agentproto.ProcessMonitorSpec) ([]agentproto.ProcessDiagStatus, error) {
		return []agentproto.ProcessDiagStatus{{ProcessID: 1, Status: "MONITORING", ResolvedPID: 77177}}, nil
	}
	srv.pubsubCtrl = transport.NewPubsubCaptureController(transport.PubsubCaptureConfig{
		AttachHook: func(pid uint32, topics []string) (io.Closer, error) {
			attachedPIDs = append(attachedPIDs, pid)
			attachedTopics = append([]string(nil), topics...)
			link = &stubPubsubLink{}
			return link, nil
		},
		ProbeCheckHook: func() (bool, string) {
			return true, "mock pubsub probe ready"
		},
	})

	// 1. HandshakeResp 必须顶层携带 contract_event
	mux := http.NewServeMux()
	srv.registerRoutes(mux)

	req := httptest.NewRequest(http.MethodGet, "/agent/v1/handshake", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("handshake status = %d, want 200", w.Code)
	}
	var hs agentproto.HandshakeResp
	if err := json.NewDecoder(w.Body).Decode(&hs); err != nil {
		t.Fatalf("decode HandshakeResp failed: %v", err)
	}
	if hs.ContractEvent == nil || !hs.ContractEvent.TargetFilter || !hs.ContractEvent.Supported || !hs.ContractEvent.ProbeReady {
		t.Fatalf("expected HandshakeResp.ContractEvent supported & probe_ready, got %+v", hs.ContractEvent)
	}
	if len(hs.ContractEvent.MountPoints) == 0 || hs.ContractEvent.MountPoints[0] != agentproto.PubsubMountPointProduceOneWay {
		t.Fatalf("expected mount_points=[PUBSUB_ProduceDataOneWay], got %+v", hs.ContractEvent.MountPoints)
	}

	// 2. ARMED 期零 uprobe 挂载
	if srv.pubsubCtrl.ActiveLinkCount() != 0 {
		t.Fatalf("expected 0 pubsub links in ARMED, got %d", srv.pubsubCtrl.ActiveLinkCount())
	}

	// 3. SyncMonitors 只按指定角色挂载，忽略旧字段和 RPC 默认 PID
	syncPayload, _ := json.Marshal(agentproto.SyncMonitorReq{
		SessionID:       501,
		EventTargets:    []agentproto.EventTarget{{ProcessID: 2, ArchProcessID: 3, ProcessName: "sc", CmdPattern: "sc_proc", Endpoint: "tenant", PIDs: []uint32{77177, 77178}, ExpectedUID: &uid, PublisherArg: "--role=77177", Source: "auto_publisher_heal", Topics: []string{"MSC_PARA_EVENT", "ESC_PARA_EVENT"}, BindingIDs: map[string][]uint64{"MSC_PARA_EVENT": {1}, "ESC_PARA_EVENT": {2}}}},
		EventTopics:     []string{"forbidden"},
		EventTargetPIDs: []uint32{77177},
		Processes: []agentproto.ProcessMonitorSpec{
			{ProcessID: 1, ListenPort: 0, CmdPattern: "sc_proc"},
		},
	})
	syncReq := httptest.NewRequest(http.MethodPut, "/agent/v1/monitors/sync", bytes.NewReader(syncPayload))
	syncReq.RemoteAddr = "127.0.0.1:12345"
	syncW := httptest.NewRecorder()
	mux.ServeHTTP(syncW, syncReq)
	if syncW.Code != http.StatusOK {
		t.Fatalf("sync monitors status = %d, body=%s", syncW.Code, syncW.Body.String())
	}
	var resp struct {
		Diagnostics []agentproto.ProcessDiagStatus
	}
	if json.Unmarshal(syncW.Body.Bytes(), &resp) != nil || len(resp.Diagnostics) != 2 || resp.Diagnostics[1].Status != "EVENT_MOUNTED" || resp.Diagnostics[1].ProcessID != 2 || resp.Diagnostics[1].ResolvedPID != 77177 {
		t.Fatalf("回执错误 %s", syncW.Body)
	}
	if len(attachedPIDs) != 1 || attachedPIDs[0] != 77177 || len(attachedTopics) != 2 {
		t.Fatalf("expected pubsub attach pid=77177 topics=2, got pids=%v topics=%v", attachedPIDs, attachedTopics)
	}

	// 模拟采集到事件后应推送 0x09 至 buffer
	raw16 := make([]byte, 16)
	srv.pubsubCtrl.HandleRawEvent(ebpf.PubsubUprobeEvent{
		SessionID: 501,
		ProcessID: 2,
		PID:       77177,
		Topic:     "MSC_PARA_EVENT",
		Data:      append([]byte{0x0a, 0x10}, raw16...),
	})
	_, _, total := srv.buffer.Stats()
	if total == 0 {
		t.Fatalf("expected 0x09 event frame pushed to agent buffer")
	}

	// 4. StopMonitor 卸载 pubsub uprobe
	stopReq := httptest.NewRequest(http.MethodPost, "/agent/v1/monitors/501/stop", nil)
	stopReq.RemoteAddr = "127.0.0.1:12345"
	stopW := httptest.NewRecorder()
	mux.ServeHTTP(stopW, stopReq)
	if stopW.Code != http.StatusOK {
		t.Fatalf("stop monitor status = %d", stopW.Code)
	}
	if got := srv.startEventTargets(t.Context(), agentproto.SyncMonitorReq{SessionID: 502, EventTopics: []string{"X"}, EventTargetPIDs: []uint32{77177}, EventTargets: []agentproto.EventTarget{}}); len(got) != 0 || len(attachedPIDs) != 1 {
		t.Fatalf("显式空列表误挂 %v", got)
	}
	var blocked agentproto.SyncMonitorReq
	if err := json.Unmarshal(syncPayload, &blocked); err != nil {
		t.Fatal(err)
	}
	blocked.EventTargets[0].PublisherArg = "--role=7717"
	tests := srv.startEventTargets(t.Context(), blocked)
	if len(tests) != 1 || tests[0].Status != "EVENT_SKIPPED" || len(attachedPIDs) != 1 {
		t.Fatal("部分参数匹配误挂")
	}
	blocked.EventTargets[0].PublisherArg = "--role=77177"
	other := uint32(42)
	blocked.EventTargets[0].ExpectedUID = &other
	if got := srv.startEventTargets(t.Context(), blocked); len(got) != 1 || got[0].Status != "EVENT_SKIPPED" || len(attachedPIDs) != 1 {
		t.Fatal("UID 漂移误挂")
	}
	if srv.pubsubCtrl.ActiveLinkCount() != 0 || link == nil || link.closed.Load() != 1 {
		t.Fatalf("expected pubsub link detached on stop, active=%d", srv.pubsubCtrl.ActiveLinkCount())
	}
}

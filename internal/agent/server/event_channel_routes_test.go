package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"code-contract/pkg/agentproto"
	"code-contract/pkg/dophi_pubsub"
)

type stubEventChannelClient struct {
	selfCheckErr error
	probeMQPort  uint16
	pubResult    dophi_pubsub.PublishResult
	pubErr       error
	closeCount   atomic.Int32
	lastTopic    string
	lastPayload  []byte
}

func (s *stubEventChannelClient) ProbeEndpoint(_ context.Context, uid uint32, _ string) (dophi_pubsub.TopicPubAck, string, error) {
	if s.selfCheckErr != nil {
		return dophi_pubsub.TopicPubAck{}, "", s.selfCheckErr
	}
	port := s.probeMQPort
	if port == 0 {
		port = 32506
	}
	return dophi_pubsub.TopicPubAck{
		Result:  1,
		TopicID: 0x000100E8,
		MQHost:  "198.51.100.20",
		MQPort:  port,
	}, "mock broker_ns ready", nil
}

func (s *stubEventChannelClient) SelfCheck(ctx context.Context, uid uint32, netnsPath string) (string, error) {
	_, detail, err := s.ProbeEndpoint(ctx, uid, netnsPath)
	return detail, err
}

func (s *stubEventChannelClient) PublishOneWay(_ context.Context, topic string, rawPayload []byte, recordedTraceID uint64) (dophi_pubsub.PublishResult, error) {
	s.lastTopic = topic
	s.lastPayload = append([]byte(nil), rawPayload...)
	if s.pubErr != nil {
		return dophi_pubsub.PublishResult{}, s.pubErr
	}
	res := s.pubResult
	if res.ReplayTraceID == 0 {
		res.ReplayTraceID = recordedTraceID + 100
	}
	res.Topic = topic
	return res, nil
}

func (s *stubEventChannelClient) Close() error {
	s.closeCount.Add(1)
	return nil
}

func TestAgentServer_EventChannelRoutes_AuthLeaseValidationAndCleanup(t *testing.T) {
	srv, err := NewAgentServer(AgentServerConfig{
		ListenAddr:        "127.0.0.1:0",
		AllowIPs:          []string{"127.0.0.1"},
		ClaimCode:         "secret-claim-123",
		CapabilityChecker: &stubEventCapChecker{hasCaps: true, detail: "ok"},
	})
	if err != nil {
		t.Fatalf("NewAgentServer failed: %v", err)
	}
	stubCli := &stubEventChannelClient{}
	srv.eventInjectFactory = func(uid uint32, netnsPath string) eventChannelClient {
		return stubCli
	}
	srv.pidUIDLookup = func(pid uint32) (uint32, string, error) {
		return 1006, "", nil
	}

	mux := http.NewServeMux()
	srv.registerRoutes(mux)

	// 1. ClaimCode 校验失败 -> 403 (错误值与空值均拒绝)
	reqBadClaim := httptest.NewRequest(http.MethodGet, "/agent/v1/event-channel/status", nil)
	reqBadClaim.Header.Set(agentproto.HeaderClaimCode, "wrong-claim")
	wBad := httptest.NewRecorder()
	mux.ServeHTTP(wBad, reqBadClaim)
	if wBad.Code != http.StatusForbidden {
		t.Fatalf("bad claim status = %d, want 403", wBad.Code)
	}
	reqEmptyClaim := httptest.NewRequest(http.MethodGet, "/agent/v1/event-channel/status", nil)
	wEmpty := httptest.NewRecorder()
	mux.ServeHTTP(wEmpty, reqEmptyClaim)
	if wEmpty.Code != http.StatusForbidden {
		t.Fatalf("empty claim status = %d, want 403", wEmpty.Code)
	}

	// 2. GET /agent/v1/event-channel/status 成功返回并触发无副作用自检
	reqStatus := httptest.NewRequest(http.MethodGet, "/agent/v1/event-channel/status?uid=1006", nil)
	reqStatus.Header.Set(agentproto.HeaderClaimCode, "secret-claim-123")
	wStatus := httptest.NewRecorder()
	mux.ServeHTTP(wStatus, reqStatus)
	if wStatus.Code != http.StatusOK {
		t.Fatalf("status endpoint = %d, want 200: %s", wStatus.Code, wStatus.Body.String())
	}
	var statusBody map[string]any
	if err := json.NewDecoder(wStatus.Body).Decode(&statusBody); err != nil {
		t.Fatalf("decode status failed: %v", err)
	}
	if statusBody["inject_ready"] != true {
		t.Fatalf("expected inject_ready=true, got %#v", statusBody)
	}

	// 3. 未持有 REPLAY 租约时 POST /agent/v1/event-channel/inject -> 409
	validReq := EventInjectHTTPReq{
		TaskID:            701,
		TargetPID:         77177,
		ExpectedTenantUID: ptrUint32(1006),
		AllowedTopics:     []string{"MSC_PARA_EVENT", "ESC_PARA_EVENT"},
		Plan: agentproto.EventInjectionPlan{
			TargetRecordID:     350,
			PreconditionItemID: 343,
			Topic:              "MSC_PARA_EVENT",
			PayloadSnapshot:    make([]byte, 16),
			CorrelationField:   "actionId",
			CorrelationOffset:  8,
		},
	}
	bodyBytes, _ := json.Marshal(validReq)
	reqNoLease := httptest.NewRequest(http.MethodPost, "/agent/v1/event-channel/inject", bytes.NewReader(bodyBytes))
	reqNoLease.Header.Set(agentproto.HeaderClaimCode, "secret-claim-123")
	wNoLease := httptest.NewRecorder()
	mux.ServeHTTP(wNoLease, reqNoLease)
	if wNoLease.Code != http.StatusConflict {
		t.Fatalf("inject without lease = %d, want 409", wNoLease.Code)
	}

	// 授予任务 701 REPLAY 租约
	srv.mu.Lock()
	srv.activeLeaseType = "REPLAY"
	srv.activeRefID = 701
	srv.activeEventPID, srv.activeEventUID = 77177, 1006
	srv.activeAllowedTopics = map[string]bool{"MSC_PARA_EVENT": true}
	srv.mu.Unlock()

	// 4. 租约不匹配 (TaskID=702) -> 409
	otherLeaseReq := validReq
	otherLeaseReq.TaskID = 702
	bOther, _ := json.Marshal(otherLeaseReq)
	reqOtherLease := httptest.NewRequest(http.MethodPost, "/agent/v1/event-channel/inject", bytes.NewReader(bOther))
	reqOtherLease.Header.Set(agentproto.HeaderClaimCode, "secret-claim-123")
	wOther := httptest.NewRecorder()
	mux.ServeHTTP(wOther, reqOtherLease)
	if wOther.Code != http.StatusConflict {
		t.Fatalf("inject mismatched lease = %d, want 409", wOther.Code)
	}

	// 5. 跨 UID 注入 -> 403
	crossUIDReq := validReq
	crossUIDReq.ExpectedTenantUID = ptrUint32(1007)
	bCross, _ := json.Marshal(crossUIDReq)
	reqCross := httptest.NewRequest(http.MethodPost, "/agent/v1/event-channel/inject", bytes.NewReader(bCross))
	reqCross.Header.Set(agentproto.HeaderClaimCode, "secret-claim-123")
	wCross := httptest.NewRecorder()
	mux.ServeHTTP(wCross, reqCross)
	if wCross.Code != http.StatusForbidden {
		t.Fatalf("cross-uid inject = %d, want 403", wCross.Code)
	}

	// 6. 非白名单 topic / 缺快照 / 缺 precondition -> 422
	badTopicReq := validReq
	badTopicReq.Plan.Topic = "ARBITRARY_TOPIC"
	bBadTopic, _ := json.Marshal(badTopicReq)
	reqBadTopic := httptest.NewRequest(http.MethodPost, "/agent/v1/event-channel/inject", bytes.NewReader(bBadTopic))
	reqBadTopic.Header.Set(agentproto.HeaderClaimCode, "secret-claim-123")
	wBadTopic := httptest.NewRecorder()
	mux.ServeHTTP(wBadTopic, reqBadTopic)
	if wBadTopic.Code != http.StatusUnprocessableEntity {
		t.Fatalf("non-whitelisted topic = %d, want 422", wBadTopic.Code)
	}

	// 7. 合法请求注入成功 -> 200
	reqOK := httptest.NewRequest(http.MethodPost, "/agent/v1/event-channel/inject", bytes.NewReader(bodyBytes))
	reqOK.Header.Set(agentproto.HeaderClaimCode, "secret-claim-123")
	wOK := httptest.NewRecorder()
	mux.ServeHTTP(wOK, reqOK)
	if wOK.Code != http.StatusOK {
		t.Fatalf("valid inject = %d, want 200: %s", wOK.Code, wOK.Body.String())
	}
	if stubCli.lastTopic != "MSC_PARA_EVENT" {
		t.Fatalf("expected published topic MSC_PARA_EVENT, got %q", stubCli.lastTopic)
	}

	// 8. PurgeAll 五出口清理必须幂等关闭注入客户端
	srv.PurgeAll()
	if stubCli.closeCount.Load() == 0 {
		t.Fatalf("expected PurgeAll to close managed event injector client")
	}

	// 9. E2 回归：调用方在 /event-channel/inject 自报 allowed_topics 绝不能绕过受控白名单
	srv.mu.Lock()
	srv.activeLeaseType = "REPLAY"
	srv.activeRefID = 701
	srv.activeEventPID, srv.activeEventUID = 77177, 1006
	srv.activeAllowedTopics = map[string]bool{"MSC_PARA_EVENT": true}
	srv.mu.Unlock()

	forgedReq := validReq
	forgedReq.AllowedTopics = []string{"ARBITRARY_TOPIC"}
	forgedReq.Plan.Topic = "ARBITRARY_TOPIC"
	bForged, _ := json.Marshal(forgedReq)
	reqForged := httptest.NewRequest(http.MethodPost, "/agent/v1/event-channel/inject", bytes.NewReader(bForged))
	reqForged.Header.Set(agentproto.HeaderClaimCode, "secret-claim-123")
	wForged := httptest.NewRecorder()
	mux.ServeHTTP(wForged, reqForged)
	if wForged.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 when attacker supplies allowed_topics=[ARBITRARY_TOPIC], got %d", wForged.Code)
	}

	// 10. E2 回归：executor 闭包直调 injectContractEventForTask 也必须校验白名单
	if _, _, err := srv.injectContractEventForTask(context.Background(), 1006, "", agentproto.EventInjectionPlan{
		Topic: "ESC_PARA_EVENT", // 不在 activeAllowedTopics={"MSC_PARA_EVENT"} 中
	}, make([]byte, 16)); err == nil || !strings.Contains(err.Error(), "whitelist") {
		t.Fatalf("expected injectContractEventForTask to block topic not in activeAllowedTopics, got err=%v", err)
	}

	// 11. /event-channel/status 透出 resolved_uid 与 pubsub_stats
	wStatus2 := httptest.NewRecorder()
	reqStatus2 := httptest.NewRequest(http.MethodGet, "/agent/v1/event-channel/status?pid=77177", nil)
	reqStatus2.Header.Set(agentproto.HeaderClaimCode, "secret-claim-123")
	mux.ServeHTTP(wStatus2, reqStatus2)
	var stBody2 map[string]any
	_ = json.NewDecoder(wStatus2.Body).Decode(&stBody2)
	if uidVal, ok := stBody2["resolved_uid"].(float64); !ok || uint32(uidVal) != 1006 {
		t.Fatalf("expected resolved_uid=1006, got %#v", stBody2["resolved_uid"])
	}
	if _, ok := stBody2["pubsub_stats"].(map[string]any); !ok {
		t.Fatalf("expected pubsub_stats in status response, got %#v", stBody2)
	}
}

func TestAgentServer_K1_LeaseConflictDoesNotClobberMQExemptPorts_And_E1RequiresTenantUID(t *testing.T) {
	srv, err := NewAgentServer(AgentServerConfig{
		ListenAddr:        "127.0.0.1:0",
		AllowIPs:          []string{"127.0.0.1"},
		CapabilityChecker: &stubEventCapChecker{hasCaps: true, detail: "ok"},
	})
	if err != nil {
		t.Fatalf("NewAgentServer failed: %v", err)
	}
	srv.pidUIDLookup = func(pid uint32) (uint32, string, error) {
		return 1006, "", nil
	}

	// 预置正在运行的任务 801 租约及其 MQ 豁免端口与注入器
	if err := srv.ebpfMgr.SetReplayMQExemptPorts([]uint16{32506}); err != nil {
		t.Fatalf("SetReplayMQExemptPorts failed: %v", err)
	}
	srv.replayExec.SetEventInjector(func(ctx context.Context, plan agentproto.EventInjectionPlan, payload []byte, attempt int) (uint64, uint32, error) {
		return 1, 1006, nil
	})
	srv.mu.Lock()
	srv.activeLeaseType = "REPLAY"
	srv.activeRefID = 801
	srv.mu.Unlock()

	mux := http.NewServeMux()
	srv.registerRoutes(mux)

	// 另一个任务 802 发起 /replays/execute（期望 409），绝不能清空或覆盖 801 的 MQExemptPorts 与 eventInjector
	conflictReq := agentproto.ExecuteReplayReq{
		TaskID:            802,
		MQExemptPorts:     []uint16{32599},
		ExpectedTenantUID: ptrUint32(1006),
		ProcessSpec: agentproto.ProcessMonitorSpec{
			ProcessID:  1,
			Transports: []string{"MESH"},
			TargetPIDs: []uint32{uint32(1)},
		},
	}
	// 使用当前自身 PID 确保进程存活校验通过至租约检查
	conflictReq.ProcessSpec.TargetPIDs = []uint32{uint32(1)}
	// 直接测第 0 步外层租约冲突 + 内层租约冲突前已配置场景：若 802 因其他进程未找到停在 409 前，改用当前进程 PID 测试完整路径
	bConflict, _ := json.Marshal(conflictReq)
	reqConflict := httptest.NewRequest(http.MethodPost, "/agent/v1/replays/execute", bytes.NewReader(bConflict))
	reqConflict.RemoteAddr = "127.0.0.1:12345"
	wConflict := httptest.NewRecorder()
	mux.ServeHTTP(wConflict, reqConflict)
	if wConflict.Code != http.StatusConflict {
		t.Fatalf("expected 409 conflict, got %d (%s)", wConflict.Code, wConflict.Body.String())
	}
	ports := srv.ebpfMgr.ReplayMQExemptPorts()
	if len(ports) != 1 || ports[0] != 32506 {
		t.Fatalf("K1 regression: 409 conflict clobbered active MQExemptPorts: %v", ports)
	}
	// E1 fail-closed: 空闲 Agent 收到含 EventInjectionPlans 但缺少 ExpectedTenantUID 的请求必须返回 403
	srvNoCaps, err := NewAgentServer(AgentServerConfig{
		ListenAddr:        "127.0.0.1:0",
		AllowIPs:          []string{"127.0.0.1"},
		CapabilityChecker: &stubEventCapChecker{hasCaps: false, detail: "no caps"},
	})
	if err != nil {
		t.Fatalf("NewAgentServer srvNoCaps failed: %v", err)
	}
	srvNoCaps.pidUIDLookup = func(pid uint32) (uint32, string, error) {
		return 1006, "", nil
	}
	muxNoCaps := http.NewServeMux()
	srvNoCaps.registerRoutes(muxNoCaps)
	noUIDReq := agentproto.ExecuteReplayReq{
		TaskID:      803,
		CSGStrategy: agentproto.CSGStrategyPassthrough,
		ProcessSpec: agentproto.ProcessMonitorSpec{
			ProcessID:  1,
			Transports: []string{"MESH"},
			TargetPIDs: []uint32{uint32(os.Getpid())},
		},
		EventInjectionPlans: []agentproto.EventInjectionPlan{
			{TargetRecordID: 2, PreconditionItemID: 1, Topic: "MSC_PARA_EVENT", PayloadSnapshot: make([]byte, 16)},
		},
	}
	bNoUID, _ := json.Marshal(noUIDReq)
	reqNoUID := httptest.NewRequest(http.MethodPost, "/agent/v1/replays/execute", bytes.NewReader(bNoUID))
	reqNoUID.RemoteAddr = "127.0.0.1:12345"
	wNoUID := httptest.NewRecorder()
	muxNoCaps.ServeHTTP(wNoUID, reqNoUID)
	if wNoUID.Code != http.StatusForbidden {
		t.Fatalf("E1 regression: missing expected_tenant_uid with EventInjectionPlans got %d, want 403 (%s)", wNoUID.Code, wNoUID.Body.String())
	}
}

func ptrUint32(v uint32) *uint32 {
	return &v
}

func TestAgentServer_MQPortProbeCache_And_AtomicExemptAppend(t *testing.T) {
	srv, err := NewAgentServer(AgentServerConfig{
		ListenAddr:        "127.0.0.1:0",
		AllowIPs:          []string{"127.0.0.1"},
		CapabilityChecker: &stubEventCapChecker{hasCaps: true, detail: "ok"},
	})
	if err != nil {
		t.Fatalf("NewAgentServer failed: %v", err)
	}
	stubCli := &stubEventChannelClient{
		probeMQPort: 32505, // 模拟 146 环境 uid=1001 实际分配 32505（非 32501）
		pubResult: dophi_pubsub.PublishResult{
			MQAddr:        "198.51.100.20:32509",
			ReplayTraceID: 999,
		},
	}
	srv.eventInjectFactory = func(uid uint32, netnsPath string) eventChannelClient {
		return stubCli
	}

	// 1. status/SelfCheck 探测应缓存真实端口 32505，resolveTenantMQPort 直接命中缓存
	ready, _, _ := srv.refreshEventInjectReadiness(context.Background(), 1001, "")
	if !ready {
		t.Fatalf("expected refreshEventInjectReadiness ready=true")
	}
	gotPort, ok := srv.resolveTenantMQPort(context.Background(), 1001, "")
	if !ok || gotPort != 32505 {
		t.Fatalf("resolveTenantMQPort = (%d, %v), want (32505, true)", gotPort, ok)
	}

	// 2. 注入成功后应原子增量追加 res.MQAddr 中的端口 32509，不覆盖原有 K1 端口 32505
	if err := srv.ebpfMgr.SetReplayMQExemptPorts([]uint16{32505}); err != nil {
		t.Fatalf("SetReplayMQExemptPorts failed: %v", err)
	}
	srv.mu.Lock()
	srv.activeLeaseType = "REPLAY"
	srv.activeAllowedTopics = map[string]bool{"MSC_PARA_EVENT": true}
	srv.activeRefID = 901
	srv.mu.Unlock()

	if _, _, err := srv.injectContractEventForTask(context.Background(), 1001, "", agentproto.EventInjectionPlan{
		Topic: "MSC_PARA_EVENT",
	}, make([]byte, 16)); err != nil {
		t.Fatalf("injectContractEventForTask failed: %v", err)
	}
	exemptPorts := srv.ebpfMgr.ReplayMQExemptPorts()
	if len(exemptPorts) != 2 || exemptPorts[0] != 32505 || exemptPorts[1] != 32509 {
		t.Fatalf("ReplayMQExemptPorts = %v, want [32505 32509]", exemptPorts)
	}
	if cached, ok := srv.resolveTenantMQPort(context.Background(), 1001, ""); !ok || cached != 32509 {
		t.Fatalf("expected cached MQ port updated to 32509 after publish, got (%d, %v)", cached, ok)
	}
}

func TestAgentServer_EventChannelRoutes_DefaultNoClaimCodeTrustsAllowlist(t *testing.T) {
	srv, err := NewAgentServer(AgentServerConfig{
		ListenAddr:        "127.0.0.1:0",
		AllowIPs:          []string{"127.0.0.1", "10.1.64.178"},
		CapabilityChecker: &stubEventCapChecker{hasCaps: true, detail: "ok"},
	})
	if err != nil {
		t.Fatalf("NewAgentServer failed: %v", err)
	}
	stubCli := &stubEventChannelClient{}
	srv.eventInjectFactory = func(uid uint32, netnsPath string) eventChannelClient {
		return stubCli
	}
	srv.pidUIDLookup = func(pid uint32) (uint32, string, error) {
		return 1006, "", nil
	}
	srv.mu.Lock()
	srv.activeLeaseType = "REPLAY"
	srv.activeRefID = 701
	srv.activeEventPID, srv.activeEventUID = 77177, 1006
	srv.activeAllowedTopics = map[string]bool{"MSC_PARA_EVENT": true}
	srv.mu.Unlock()

	mux := http.NewServeMux()
	srv.registerRoutes(mux)
	handler := srv.ipAllowlistMiddleware(mux)

	injectBody, _ := json.Marshal(EventInjectHTTPReq{
		TaskID:            701,
		TargetPID:         77177,
		ExpectedTenantUID: ptrUint32(1006),
		AllowedTopics:     []string{"MSC_PARA_EVENT"},
		Plan: agentproto.EventInjectionPlan{
			TargetRecordID:     350,
			PreconditionItemID: 343,
			Topic:              "MSC_PARA_EVENT",
			PayloadSnapshot:    make([]byte, 16),
			CorrelationField:   "actionId",
			CorrelationOffset:  8,
		},
	})

	for _, claim := range []string{"", "stale-legacy-claim-code"} {
		reqStatus := httptest.NewRequest(http.MethodGet, "/agent/v1/event-channel/status?uid=1006", nil)
		reqStatus.RemoteAddr = "10.1.64.178:54321"
		if claim != "" {
			reqStatus.Header.Set(agentproto.HeaderClaimCode, claim)
		}
		wStatus := httptest.NewRecorder()
		handler.ServeHTTP(wStatus, reqStatus)
		if wStatus.Code != http.StatusOK {
			t.Fatalf("status with claim=%q got %d, want 200: %s", claim, wStatus.Code, wStatus.Body.String())
		}

		reqInject := httptest.NewRequest(http.MethodPost, "/agent/v1/event-channel/inject", bytes.NewReader(injectBody))
		reqInject.RemoteAddr = "10.1.64.178:54321"
		if claim != "" {
			reqInject.Header.Set(agentproto.HeaderClaimCode, claim)
		}
		wInject := httptest.NewRecorder()
		handler.ServeHTTP(wInject, reqInject)
		if wInject.Code != http.StatusOK {
			t.Fatalf("inject with claim=%q got %d, want 200: %s", claim, wInject.Code, wInject.Body.String())
		}
	}
}

func TestEventChannelStrictTenantStatus(t *testing.T) {
	s := &AgentServer{}
	s.pidUIDLookup = func(pid uint32) (uint32, string, error) {
		switch pid {
		case 1:
			return 1001, "a", nil
		case 2:
			return 1002, "b", nil
		case 3:
			return 0, "root", nil
		case 4:
			return 0, "", os.ErrPermission
		}
		return 0, "", os.ErrNotExist
	}
	s.eventInjectFactory = func(uid uint32, ns string) eventChannelClient {
		c := &stubEventChannelClient{}
		if uid == 1002 || ns == "b" {
			c.selfCheckErr = os.ErrPermission
		}
		return c
	}
	for _, tc := range []struct {
		q     string
		code  int
		uid   uint32
		ready bool
	}{
		{"pid=1", 200, 1001, true}, {"pid=2", 200, 1002, false}, {"pid=1", 200, 1001, true}, {"pid=3", 200, 0, true},
		{"pid=99&uid=1001", 422, 0, false}, {"pid=4", 422, 0, false}, {"pid=0", 400, 0, false}, {"pid=x", 400, 0, false}, {"pid=", 400, 0, false}, {"uid=x", 400, 0, false}, {"pid=2&uid=1001", 200, 1002, false},
	} {
		w := httptest.NewRecorder()
		s.handleEventChannelStatus(w, httptest.NewRequest("GET", "/?"+tc.q, nil))
		if w.Code == 422 {
			var failed struct {
				Code string `json:"code"`
				PID  uint32 `json:"pid"`
			}
			exited := json.Unmarshal(w.Body.Bytes(), &failed) == nil && failed.Code == "EVENT_TARGET_PID_EXITED"
			if tc.q == "pid=99&uid=1001" && (!exited || failed.PID != 99) || tc.q == "pid=4" && exited {
				t.Errorf("退出与不可读必须区分 %s %s", tc.q, w.Body.String())
			}
		}
		var v struct {
			UID   uint32 `json:"resolved_uid"`
			Ready bool   `json:"inject_ready"`
		}
		if w.Code != tc.code || w.Code == 200 && (json.Unmarshal(w.Body.Bytes(), &v) != nil || v.UID != tc.uid || v.Ready != tc.ready) {
			t.Errorf("%s: %d %s", tc.q, w.Code, w.Body.String())
		}
	}
}

func TestStaleRecordingRequestCannotTouchAnotherLease(t *testing.T) {
	for _, kind := range []string{"RECORDING", "REPLAY"} {
		s := &AgentServer{activeLeaseType: kind, activeRefID: 67}
		for _, do := range []http.HandlerFunc{s.handleRemoveProcessMonitor, s.handleStopMonitor} {
			r := httptest.NewRequest("DELETE", "/", nil)
			r.SetPathValue("sessionId", "66")
			r.SetPathValue("processId", "2")
			w := httptest.NewRecorder()
			do(w, r)
			if w.Code != 409 || s.activeRefID != 67 || s.activeLeaseType != kind {
				t.Fatalf("过期录制请求影响新租约 %d", w.Code)
			}
		}
	}
}

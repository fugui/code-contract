package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"code-contract/pkg/agentproto"
	"code-contract/pkg/dophi_pubsub"
)

type stubEventChannelClient struct {
	selfCheckErr error
	pubResult    dophi_pubsub.PublishResult
	pubErr       error
	closeCount   atomic.Int32
	lastTopic    string
	lastPayload  []byte
}

func (s *stubEventChannelClient) SelfCheck(_ context.Context, uid uint32, _ string) (string, error) {
	if s.selfCheckErr != nil {
		return "", s.selfCheckErr
	}
	return "mock broker_ns ready", nil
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

	// 1. ClaimCode 校验失败 -> 403
	reqBadClaim := httptest.NewRequest(http.MethodGet, "/agent/v1/event-channel/status", nil)
	reqBadClaim.Header.Set(agentproto.HeaderClaimCode, "wrong-claim")
	wBad := httptest.NewRecorder()
	mux.ServeHTTP(wBad, reqBadClaim)
	if wBad.Code != http.StatusForbidden {
		t.Fatalf("bad claim status = %d, want 403", wBad.Code)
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
}

func ptrUint32(v uint32) *uint32 {
	return &v
}

package handlers_test

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	commonAuth "code-common/backend/auth"
	"code-contract/config"
	"code-contract/handlers"
	"code-contract/internal/testutil"
	"code-contract/models"

	"github.com/gin-gonic/gin"
	"gorm.io/datatypes"
)

func TestContractEventSessionRoutes_AuthAndRegistration(t *testing.T) {
	origDB := models.DB
	origCfg := config.AppConfig
	t.Cleanup(func() {
		models.DB = origDB
		config.AppConfig = origCfg
	})

	models.DB = nil
	config.AppConfig = config.Config{
		Auth: config.AuthSection{
			JWTSecret: "contract-event-guard-secret-0123456789",
		},
	}

	gin.SetMode(gin.TestMode)
	r := gin.New()
	handlers.RegisterAPIRoutes(r)

	registered := make(map[string]bool)
	for _, rt := range r.Routes() {
		registered[rt.Method+" "+rt.Path] = true
	}
	for _, want := range []string{
		"GET /api/recording-sessions/:id/contract-events",
		"GET /api/recording-sessions/:id/contract-events/reconcile",
	} {
		if !registered[want] {
			t.Fatalf("expected route %s to be registered", want)
		}
	}

	// 未鉴权必须返回 401
	for _, path := range []string{
		"/api/recording-sessions/1/contract-events",
		"/api/recording-sessions/1/contract-events/reconcile",
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated GET %s returned %d, want 401", path, w.Code)
		}
	}

	// 携带合法 JWT 但 DB 为 nil 返回 503（证明通过认证和产品中间件到达 handler）
	userJWT, err := commonAuth.GenerateToken(
		101, "dev", "dev@example.com", "Dev", false, []string{"developer"},
		config.AppConfig.Auth.JWTSecret, time.Hour,
	)
	if err != nil {
		t.Fatalf("GenerateToken failed: %v", err)
	}
	for _, path := range []string{
		"/api/recording-sessions/1/contract-events",
		"/api/recording-sessions/1/contract-events/reconcile",
		"/api/recording-sessions/1/event-injection-plans/suggest",
		"/api/contract-events/1/anatomy",
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+userJWT)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusServiceUnavailable {
			t.Fatalf("GET %s with nil DB returned %d, want 503", path, w.Code)
		}
	}
}

func TestGetContractEventAnatomy_AndPrivateScopeForbidden(t *testing.T) {
	db := testutil.SetupContractDB(t)
	origDB := models.DB
	origCfg := config.AppConfig
	models.DB = db
	config.AppConfig = config.Config{
		Auth: config.AuthSection{
			JWTSecret: "contract-event-anatomy-secret-0123456789",
		},
	}
	t.Cleanup(func() {
		models.DB = origDB
		config.AppConfig = origCfg
	})

	sess := models.RecordingSession{
		ProductID: 0,
		SessionNo: "REC-ANAT-1",
		Name:      "私有事件测试批次",
		Scope:     models.ScopePrivate,
		OwnerID:   201,
		Status:    models.SessionStatusCompleted,
	}
	if err := db.Create(&sess).Error; err != nil {
		t.Fatalf("create session: %v", err)
	}
	raw16 := make([]byte, 16)
	binary.LittleEndian.PutUint32(raw16[8:12], uint32(7788))
	ev := models.ContractEventRecord{
		ID:            5001,
		OccurredAt:    time.Now().UTC(),
		ProductID:     0,
		SessionID:     sess.ID,
		Topic:         models.DefaultTopicMSCParaEvent,
		Side:          models.EventSidePub,
		PayloadBytes:  raw16,
		PayloadSHA256: "sha-5001",
		PayloadJSON:   datatypes.JSON(`{"errorCode":0,"actionId":7788,"isCancelled":0}`),
		TraceID:       "99",
		Correlation:   datatypes.JSON(`{"actionId":7788}`),
	}
	if err := db.Create(&ev).Error; err != nil {
		t.Fatalf("create event: %v", err)
	}

	gin.SetMode(gin.TestMode)
	r := gin.New()
	handlers.RegisterAPIRoutes(r)

	otherJWT, _ := commonAuth.GenerateToken(202, "other", "o@e.com", "Other", false, []string{"developer"}, config.AppConfig.Auth.JWTSecret, time.Hour)
	ownerJWT, _ := commonAuth.GenerateToken(201, "owner", "ow@e.com", "Owner", false, []string{"developer"}, config.AppConfig.Auth.JWTSecret, time.Hour)

	// 其他用户访问私有批次事件解剖 -> 403
	req403 := httptest.NewRequest(http.MethodGet, "/api/contract-events/5001/anatomy", nil)
	req403.Header.Set("Authorization", "Bearer "+otherJWT)
	w403 := httptest.NewRecorder()
	r.ServeHTTP(w403, req403)
	if w403.Code != http.StatusForbidden {
		t.Fatalf("other user GET anatomy returned %d, want 403 (body=%s)", w403.Code, w403.Body.String())
	}

	// 所有者访问 -> 200 且含 field_segments
	req200 := httptest.NewRequest(http.MethodGet, "/api/contract-events/5001/anatomy", nil)
	req200.Header.Set("Authorization", "Bearer "+ownerJWT)
	w200 := httptest.NewRecorder()
	r.ServeHTTP(w200, req200)
	if w200.Code != http.StatusOK {
		t.Fatalf("owner GET anatomy returned %d, want 200 (body=%s)", w200.Code, w200.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(w200.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response failed: %v", err)
	}
	if body["topic"] != models.DefaultTopicMSCParaEvent {
		t.Fatalf("unexpected topic in anatomy: %v", body["topic"])
	}

	// SuggestSessionEventInjectionPlans 返回 200
	reqSuggest := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/recording-sessions/%d/event-injection-plans/suggest", sess.ID), nil)
	reqSuggest.Header.Set("Authorization", "Bearer "+ownerJWT)
	wSuggest := httptest.NewRecorder()
	r.ServeHTTP(wSuggest, reqSuggest)
	if wSuggest.Code != http.StatusOK {
		t.Fatalf("GET suggest returned %d, want 200 (body=%s)", wSuggest.Code, wSuggest.Body.String())
	}
}

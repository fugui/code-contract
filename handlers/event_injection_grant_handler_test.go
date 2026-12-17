package handlers_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	commonAuth "code-common/backend/auth"
	"code-contract/config"
	"code-contract/handlers"
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"github.com/gin-gonic/gin"
)

func TestEventInjectionGrantRoutes_AuthAndValidation(t *testing.T) {
	origDB := models.DB
	origCfg := config.AppConfig
	t.Cleanup(func() {
		models.DB = origDB
		config.AppConfig = origCfg
	})

	models.DB = nil
	config.AppConfig = config.Config{
		Auth: config.AuthSection{
			JWTSecret: "grant-guard-secret-0123456789",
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
		"GET /api/agents/:id/event-injection-grants",
		"POST /api/agents/:id/event-injection-grants",
		"DELETE /api/agents/:id/event-injection-grants/:grantId",
	} {
		if !registered[want] {
			t.Fatalf("expected route %s to be registered", want)
		}
	}

	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/agents/1/event-injection-grants"},
		{http.MethodPost, "/api/agents/1/event-injection-grants"},
		{http.MethodDelete, "/api/agents/1/event-injection-grants/2"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated %s %s = %d, want 401", tc.method, tc.path, w.Code)
		}
	}

	userJWT, err := commonAuth.GenerateToken(
		101, "dev", "dev@example.com", "Dev", false, []string{"developer"},
		config.AppConfig.Auth.JWTSecret, time.Hour,
	)
	if err != nil {
		t.Fatalf("GenerateToken failed: %v", err)
	}

	past := time.Now().Add(-time.Hour).Format(time.RFC3339)
	future := time.Now().Add(24 * time.Hour).Format(time.RFC3339)
	authReq := httptest.NewRequest(http.MethodGet, "/api/agents/1/event-injection-grants", nil)
	authReq.Header.Set("Authorization", "Bearer "+userJWT)
	authW := httptest.NewRecorder()
	r.ServeHTTP(authW, authReq)
	if authW.Code != http.StatusServiceUnavailable {
		t.Fatalf("authenticated GET with nil DB = %d, want 503", authW.Code)
	}

	direct := gin.New()
	direct.POST("/api/agents/:id/event-injection-grants", handlers.CreateAgentEventInjectionGrant)

	invalidBodies := []map[string]any{
		{"target_type": "UNKNOWN", "target_id": "10", "plan_fingerprint": "abc", "expires_at": future},
		{"target_type": "GOLDEN_SUITE", "target_id": "", "plan_fingerprint": "abc", "expires_at": future},
		{"target_type": "GOLDEN_SUITE", "target_id": "10", "plan_fingerprint": "", "expires_at": future},
		{"target_type": "GOLDEN_SUITE", "target_id": "10", "plan_fingerprint": "abc", "expires_at": past},
	}
	for _, body := range invalidBodies {
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, "/api/agents/1/event-injection-grants", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		direct.ServeHTTP(w, req)
		if w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("invalid grant payload %+v = %d (%s), want 422", body, w.Code, w.Body.String())
		}
	}

	validRaw, _ := json.Marshal(map[string]any{
		"target_type":      "GOLDEN_SUITE",
		"target_id":        "10",
		"plan_fingerprint": "abc123",
		"expires_at":       future,
	})
	validReq := httptest.NewRequest(http.MethodPost, "/api/agents/1/event-injection-grants", bytes.NewReader(validRaw))
	validReq.Header.Set("Content-Type", "application/json")
	validW := httptest.NewRecorder()
	direct.ServeHTTP(validW, validReq)
	if validW.Code != http.StatusServiceUnavailable {
		t.Fatalf("valid direct POST with nil DB = %d, want 503", validW.Code)
	}
}

func TestAuthorizeEventInjectionGrantAgent_AndMatch(t *testing.T) {
	adminUC := &commonAuth.UserContext{UserID: 1, Roles: []string{config.AdminRole}}
	ownerUC := &commonAuth.UserContext{UserID: 10, Roles: []string{"developer"}}
	otherUC := &commonAuth.UserContext{UserID: 20, Roles: []string{"developer"}}

	ownerID := uint(10)
	sharedAgent := &models.Agent{ID: 7, Scope: models.ScopeShared, OwnerID: &ownerID}
	privateAgent := &models.Agent{ID: 8, Scope: models.ScopePrivate, OwnerID: &ownerID}

	if handlers.AuthorizeEventInjectionGrantAgent(otherUC, sharedAgent) {
		t.Fatalf("non-admin must not grant on SHARED agent")
	}
	if !handlers.AuthorizeEventInjectionGrantAgent(adminUC, sharedAgent) {
		t.Fatalf("admin must be able to grant on SHARED agent")
	}
	if handlers.AuthorizeEventInjectionGrantAgent(otherUC, privateAgent) {
		t.Fatalf("non-owner must not grant on PRIVATE agent")
	}
	if !handlers.AuthorizeEventInjectionGrantAgent(ownerUC, privateAgent) {
		t.Fatalf("private agent owner must be able to grant on PRIVATE agent")
	}

	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	plans := []agentproto.EventInjectionPlan{
		{
			PreconditionItemID: 1,
			TargetRecordID:     2,
			Topic:              models.DefaultTopicMSCParaEvent,
			CorrelationOffset:  8,
			PayloadSnapshot:    []byte{0, 0, 0, 0, 0, 0, 0, 0, 99, 0, 0, 0, 0, 0, 0, 0},
		},
	}
	fp := models.ComputeEventPlanFingerprint(plans)
	expiredAt := now.Add(-time.Minute)
	revokedAt := now.Add(-time.Minute)

	grants := []models.ContractEventInjectionGrant{
		{ID: 1, AgentID: 7, TargetType: models.GrantTargetGoldenSuite, TargetID: "55", PlanFingerprint: fp, ExpiresAt: expiredAt},
		{ID: 2, AgentID: 7, TargetType: models.GrantTargetGoldenSuite, TargetID: "55", PlanFingerprint: fp, ExpiresAt: now.Add(time.Hour), RevokedAt: &revokedAt},
		{ID: 3, AgentID: 7, TargetType: models.GrantTargetGoldenSuite, TargetID: "55", PlanFingerprint: "wrong", ExpiresAt: now.Add(time.Hour)},
		{ID: 4, AgentID: 7, TargetType: models.GrantTargetGoldenSuite, TargetID: "55", PlanFingerprint: fp, ExpiresAt: now.Add(time.Hour), AuthorizedBy: 1},
	}

	matched := models.MatchActiveEventInjectionGrant(grants, 7, models.GrantTargetGoldenSuite, "55", fp, now)
	if matched == nil || matched.ID != 4 {
		t.Fatalf("expected active grant ID=4, got %+v", matched)
	}
	if got := models.MatchActiveEventInjectionGrant(grants[:3], 7, models.GrantTargetGoldenSuite, "55", fp, now); got != nil {
		t.Fatalf("expected nil when only expired/revoked/mismatched grants exist, got %+v", got)
	}
}

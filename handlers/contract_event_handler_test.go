package handlers_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	commonAuth "code-common/backend/auth"
	"code-contract/config"
	"code-contract/handlers"
	"code-contract/models"

	"github.com/gin-gonic/gin"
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

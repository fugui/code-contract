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
	"github.com/gin-gonic/gin"
)

func TestContractEventBindingRoutes_AuthValidationAndRBAC(t *testing.T) {
	origDB := models.DB
	origCfg := config.AppConfig
	t.Cleanup(func() {
		models.DB = origDB
		config.AppConfig = origCfg
	})

	models.DB = nil
	config.AppConfig = config.Config{
		Auth: config.AuthSection{
			JWTSecret: "binding-guard-secret-0123456789",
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
		"GET /api/contract-event-bindings",
		"POST /api/contract-event-bindings",
		"PUT /api/contract-event-bindings/:id",
		"DELETE /api/contract-event-bindings/:id",
	} {
		if !registered[want] {
			t.Fatalf("expected route %s to be registered", want)
		}
	}

	// Unauthenticated requests must get 401
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/contract-event-bindings"},
		{http.MethodPost, "/api/contract-event-bindings"},
		{http.MethodPut, "/api/contract-event-bindings/1"},
		{http.MethodDelete, "/api/contract-event-bindings/1"},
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

	// Valid auth on RegisterAPIRoutes reaches product middleware (503 when DB is nil)
	validRaw, _ := json.Marshal(map[string]any{
		"topic":              models.DefaultTopicMSCParaEvent,
		"correlation_field":  models.DefaultActionResultCorrelationField,
		"correlation_offset": 8,
		"payload_schema":     models.DefaultActionResultSchema,
		"entry_operation":    models.DefaultActionResultEntryOp,
		"stateful":           true,
	})
	authReq := httptest.NewRequest(http.MethodPost, "/api/contract-event-bindings", bytes.NewReader(validRaw))
	authReq.Header.Set("Authorization", "Bearer "+userJWT)
	authReq.Header.Set("Content-Type", "application/json")
	authW := httptest.NewRecorder()
	r.ServeHTTP(authW, authReq)
	if authW.Code != http.StatusServiceUnavailable {
		t.Fatalf("authenticated POST with nil DB = %d, want 503", authW.Code)
	}

	// Direct handler invocation verifies 422 payload validation rules before DB access
	direct := gin.New()
	direct.POST("/api/contract-event-bindings", handlers.CreateContractEventBinding)

	invalidPayloads := []map[string]any{
		{"topic": "", "correlation_offset": 8, "payload_schema": models.DefaultActionResultSchema},
		{"topic": models.DefaultTopicMSCParaEvent, "correlation_offset": -1, "payload_schema": models.DefaultActionResultSchema},
		{"topic": models.DefaultTopicMSCParaEvent, "correlation_offset": 13, "payload_schema": models.DefaultActionResultSchema},
		{"topic": models.DefaultTopicMSCParaEvent, "correlation_offset": 8, "payload_schema": ""},
	}
	for _, body := range invalidPayloads {
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, "/api/contract-event-bindings", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		direct.ServeHTTP(w, req)
		if w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("invalid binding payload %+v = %d (%s), want 422", body, w.Code, w.Body.String())
		}
	}

	req := httptest.NewRequest(http.MethodPost, "/api/contract-event-bindings", bytes.NewReader(validRaw))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	direct.ServeHTTP(w, req)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("valid direct POST with nil DB = %d, want 503", w.Code)
	}
}

func TestAuthorizeContractEventBindingMutation(t *testing.T) {
	adminUC := &commonAuth.UserContext{UserID: 1, Roles: []string{config.AdminRole}}
	ownerUC := &commonAuth.UserContext{UserID: 10, Roles: []string{"developer"}}
	otherUC := &commonAuth.UserContext{UserID: 20, Roles: []string{"developer"}}

	pubProc := uint64(50)
	binding := &models.ContractEventBinding{
		PublisherProcessID: &pubProc,
	}

	stakeholderChecker := func(archProcID uint64, userID uint) bool {
		return archProcID == 50 && userID == 10
	}

	if err := handlers.AuthorizeContractEventBindingMutation(adminUC, binding, stakeholderChecker); err != nil {
		t.Fatalf("admin should be allowed: %v", err)
	}
	if err := handlers.AuthorizeContractEventBindingMutation(ownerUC, binding, stakeholderChecker); err != nil {
		t.Fatalf("module/subsystem owner should be allowed: %v", err)
	}
	if err := handlers.AuthorizeContractEventBindingMutation(otherUC, binding, stakeholderChecker); err == nil {
		t.Fatalf("non-owner non-admin developer must be denied with 403")
	}
	// Binding without publisher/subscriber process can only be edited by admin
	unbound := &models.ContractEventBinding{}
	if err := handlers.AuthorizeContractEventBindingMutation(ownerUC, unbound, stakeholderChecker); err == nil {
		t.Fatalf("unbound global binding must only be edited by admin")
	}
}

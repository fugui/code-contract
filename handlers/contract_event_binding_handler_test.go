package handlers_test

import (
	"bytes"
	"code-contract/internal/testutil"
	"encoding/json"
	"fmt"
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
		"GET /api/contract-event-bindings/candidates",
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
		{http.MethodGet, "/api/contract-event-bindings/candidates"},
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

func TestEventBindingCandidatesUseClaimedInstances(t *testing.T) {
	db := testutil.SetupContractDB(t)
	r, _ := setupGoldenSuiteTestServer(t, db)
	_, token := createTestUser(t, db, "binding_admin", config.AdminRole)
	tree, _ := testutil.SeedDefaultPool(t, db, "BINDING")
	pid := tree.Product.ID
	v := testutil.PublishDefaultVersion(t, db, pid, "fp-binding")
	if _, _, _, err := compileTestProtoSchemaForProduct(t, db, pid, "binding", models.ProtoCategoryBusiness, "v1", map[string]string{
		"wal.proto": `syntax = "proto3"; package dophi; message Empty {} service WAL { rpc Get (Empty) returns (Empty); }`,
	}, true, false, ""); err != nil {
		t.Fatal(err)
	}
	arch := models.ArchProcess{ProductID: pid, Code: "WAL", Name: "订阅者"}
	if err := db.Create(&arch).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&models.ModuleProcessBinding{ProductID: pid, ModuleElementID: tree.Module.ID, ArchProcessID: arch.ID, BindingSource: models.BindingSourceManual}).Error; err != nil {
		t.Fatal(err)
	}
	add := func(name, protoName string) {
		t.Helper()
		row := models.ModuleService{ProductID: pid, ModuleElementID: models.UintPtr(tree.Module.ID), ServiceName: name, ProtoServiceName: protoName, Source: models.ServiceSourceManual}
		if err := db.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
	}
	add("WAL-Fake", "dophi.Other")
	add("WAL-Main", "dophi.WAL")
	query := func(params string, code int) []models.EventServiceOwner {
		t.Helper()
		req := httptest.NewRequest("GET", "/api/contract-event-bindings/candidates?"+params, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != code {
			t.Fatalf("%s 返回 %d %s", params, w.Code, w.Body.String())
		}
		var body struct {
			Candidates []models.EventServiceOwner `json:"candidates"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body.Candidates
	}
	rows := query(fmt.Sprintf("entry_operation=Get&version_id=%d", v.ID), 200)
	if len(rows) != 1 || rows[0].ServiceName != "WAL-Main" || rows[0].ArchProcessID != arch.ID {
		t.Fatalf("错误候选 %+v", rows)
	}
	if len(query("entry_operation=Other", 200)) != 0 {
		t.Fatal("错误入口")
	}
	query("entry_operation=Get&version_id=987654", 404)
	query("entry_operation=", 400)
	// 候选建档只写入已核实的版本，拒绝不存在或不属于当前产品的版本。
	for _, tc := range []struct {
		vid    uint
		status int
	}{{987654, 404}, {v.ID, 201}} {
		raw, err := json.Marshal(map[string]any{"version_id": tc.vid, "topic": "MEASURE", "entry_service_name": "WAL-Main", "entry_operation": "Get", "controller_service_name": "SC-Main", "controller_role": "measure", "dependency_group": "ready", "subscriber_process_id": arch.ID, "publisher_process_id": arch.ID, "publisher_arg": "--role=measure", "correlation_offset": 8, "payload_schema": models.DefaultActionResultSchema})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("POST", "/api/contract-event-bindings", bytes.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != tc.status {
			t.Fatalf("版本 %d 返回 %d %s", tc.vid, w.Code, w.Body.String())
		}
	}
	var row models.ContractEventBinding
	if err := db.Where("version_id=?", v.ID).First(&row).Error; err != nil || row.ControllerRole != "measure" || row.ControllerServiceName != "SC-Main" || row.DependencyGroup != "ready" || row.PublisherArg != "--role=measure" {
		t.Fatalf("绑定信息缺失 %+v %v", row, err)
	}
}

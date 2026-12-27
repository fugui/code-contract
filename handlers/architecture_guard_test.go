package handlers_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	commonAuth "code-common/backend/auth"
	"code-contract/config"
	"code-contract/handlers"
	"code-contract/models"

	"github.com/gin-gonic/gin"
)

func TestArchitectureGuard_RBACAndRouteHygiene(t *testing.T) {
	t.Run("AST_RequireAdminUsesConfigAdminRole_AndNoDirectQueryToken", func(t *testing.T) {
		files, err := filepath.Glob("*.go")
		if err != nil {
			t.Fatalf("glob *.go failed: %v", err)
		}
		fset := token.NewFileSet()
		for _, path := range files {
			if strings.HasSuffix(path, "_test.go") {
				continue
			}
			src, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read %s failed: %v", path, err)
			}
			file, err := parser.ParseFile(fset, path, src, 0)
			if err != nil {
				t.Fatalf("parse %s failed: %v", path, err)
			}
			for _, decl := range file.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok {
					continue
				}
				fnName := ""
				if fn.Name != nil {
					fnName = fn.Name.Name
				}
				ast.Inspect(fn, func(n ast.Node) bool {
					call, ok := n.(*ast.CallExpr)
					if !ok {
						return true
					}
					sel, ok := call.Fun.(*ast.SelectorExpr)
					if !ok || sel.Sel == nil {
						return true
					}
					if sel.Sel.Name == "RequireAdmin" && len(call.Args) == 1 {
						argSel, ok := call.Args[0].(*ast.SelectorExpr)
						pkgIdent, okPkg := func() (*ast.Ident, bool) {
							if !ok {
								return nil, false
							}
							id, ok2 := argSel.X.(*ast.Ident)
							return id, ok2
						}()
						if !ok || !okPkg || pkgIdent.Name != "config" || argSel.Sel.Name != "AdminRole" {
							t.Fatalf("%s: RequireAdmin must pass config.AdminRole (found %T)", path, call.Args[0])
						}
					}
					if sel.Sel.Name == "Query" && len(call.Args) == 1 && fnName != "RejectQueryTokenMiddleware" && fnName != "CIOrAdminGuard" {
						if lit, ok := call.Args[0].(*ast.BasicLit); ok && strings.Trim(lit.Value, `"`) == "token" {
							t.Fatalf("%s (%s): forbidden direct c.Query(\"token\") outside RejectQueryTokenMiddleware", path, fnName)
						}
					}
					return true
				})
			}
		}
	})

	t.Run("AST_NoGlobalServerDepsBypassInHandlers", func(t *testing.T) {
		forbidden := map[string]bool{
			"GetHubManager":                 true,
			"GetDecoderRegistry":            true,
			"GetGlobalSSEBroker":            true,
			"GetGlobalOrchestrator":         true,
			"GetGlobalReplayScheduler":      true,
			"GetGlobalAttributionJobWorker": true,
			"GetGlobalSyncScheduler":        true,
			"EnsureSyncScheduler":           true,
			"GetDiscoveryService":           true,
		}
		files, err := filepath.Glob("*.go")
		if err != nil {
			t.Fatalf("glob *.go failed: %v", err)
		}
		fset := token.NewFileSet()
		for _, path := range files {
			if strings.HasSuffix(path, "_test.go") || path == "deps.go" {
				continue
			}
			file, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				t.Fatalf("parse %s failed: %v", path, err)
			}
			ast.Inspect(file, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				ident, ok := call.Fun.(*ast.Ident)
				if !ok {
					return true
				}
				if forbidden[ident.Name] {
					pos := fset.Position(call.Pos())
					t.Errorf("%s:%d must resolve %s via depsFromContext(c) instead of global accessor", path, pos.Line, ident.Name)
				}
				return true
			})
		}
	})

	t.Run("Routes_AdminGuards_QueryTokenReject_AndEnrollOpenToUsers", func(t *testing.T) {
		origDB := models.DB
		origCfg := config.AppConfig
		t.Cleanup(func() {
			models.DB = origDB
			config.AppConfig = origCfg
		})

		models.DB = nil
		config.AppConfig = config.Config{
			Auth: config.AuthSection{
				JWTSecret: "guard-test-secret-key-0123456789",
			},
		}

		gin.SetMode(gin.TestMode)
		r := gin.New()
		handlers.RegisterAPIRoutes(r)

		nonAdminJWT, err := commonAuth.GenerateToken(
			101,
			"normal_user",
			"normal@example.com",
			"Normal User",
			false,
			[]string{"developer"},
			config.AppConfig.Auth.JWTSecret,
			time.Hour,
		)
		if err != nil {
			t.Fatalf("GenerateToken failed: %v", err)
		}

		adminJWT, err := commonAuth.GenerateToken(
			100,
			"admin_user",
			"admin@example.com",
			"Admin User",
			true,
			[]string{config.AdminRole},
			config.AppConfig.Auth.JWTSecret,
			time.Hour,
		)
		if err != nil {
			t.Fatalf("GenerateToken (admin) failed: %v", err)
		}

		// 1. All /api/admin/* and L2 structural mutation endpoints must reject non-admin JWT with 403
		adminProtectedRoutes := []struct {
			method string
			path   string
		}{
			{http.MethodGet, "/api/admin/settings"},
			{http.MethodPut, "/api/admin/settings"},
			{http.MethodPost, "/api/admin/ci-token/rotate"},
			{http.MethodDelete, "/api/admin/ci-token"},
			{http.MethodPost, "/api/admin/remediation-token/rotate"},
			{http.MethodDelete, "/api/admin/remediation-token"},
			{http.MethodPost, "/api/admin/arch-processes/1/promote"},
			{http.MethodPost, "/api/admin/noise-rules/append"},
			{http.MethodPost, "/api/remediation/plans/generate"},
			{http.MethodPut, "/api/arch/profiles/1"},
			{http.MethodPost, "/api/arch/modules/1/services"},
			{http.MethodPut, "/api/arch/module-services/1"},
			{http.MethodDelete, "/api/arch/module-services/1"},
			{http.MethodPost, "/api/arch/modules/1/dependencies"},
			{http.MethodDelete, "/api/arch/module-dependencies/1"},
			{http.MethodPost, "/api/arch/services/claim-multi-instance"},
			{http.MethodPost, "/api/arch/services/split-multi-impl"},
			{http.MethodPost, "/api/arch/dependency-suggestions/decide"},
			{http.MethodPost, "/api/arch/service-contracts"},
			{http.MethodPut, "/api/arch/service-contracts/1"},
			{http.MethodDelete, "/api/arch/service-contracts/1"},
			{http.MethodPost, "/api/arch/service-contracts/convert"},
			{http.MethodPost, "/api/arch/service-contracts/1/attach"},
			{http.MethodPost, "/api/arch/process-groups"},
			{http.MethodPut, "/api/arch/process-groups/1"},
			{http.MethodDelete, "/api/arch/process-groups/1"},
			{http.MethodPost, "/api/arch/processes/batch-move"},
			{http.MethodPost, "/api/arch/processes"},
			{http.MethodPut, "/api/arch/processes/1"},
			{http.MethodDelete, "/api/arch/processes/1"},
			{http.MethodPut, "/api/arch/topology/layouts/canonical"},
			{http.MethodDelete, "/api/arch/topology/layouts/canonical"},
			{http.MethodPost, "/api/proto-ownership/reconcile"},
			{http.MethodPost, "/api/proto-ownership/duplicate-supplies/exempt"},
			{http.MethodPost, "/api/proto-ownership/duplicate-supplies/remediate"},
			{http.MethodPost, "/api/infra-mocks"},
			{http.MethodPut, "/api/infra-mocks/1"},
			{http.MethodDelete, "/api/infra-mocks/1"},
		}
		for _, tc := range adminProtectedRoutes {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			req.Header.Set("Authorization", "Bearer "+nonAdminJWT)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != http.StatusForbidden {
				t.Errorf("%s %s with non-admin JWT returned %d, want 403 (body=%s)", tc.method, tc.path, w.Code, w.Body.String())
			}
		}

		// 1b. ADR-36 M54: Deprecated write routes must NOT be registered on the router
		registered := make(map[string]bool)
		for _, rt := range r.Routes() {
			registered[rt.Method+" "+rt.Path] = true
		}
		deprecatedM54Routes := []struct {
			method     string
			routePath  string
			samplePath string
		}{
			{http.MethodPost, "/api/arch/subsystems", "/api/arch/subsystems"},
			{http.MethodPut, "/api/arch/subsystems/:id", "/api/arch/subsystems/1"},
			{http.MethodDelete, "/api/arch/subsystems/:id", "/api/arch/subsystems/1"},
			{http.MethodPost, "/api/arch/functional-groups", "/api/arch/functional-groups"},
			{http.MethodPut, "/api/arch/functional-groups/:id", "/api/arch/functional-groups/1"},
			{http.MethodPatch, "/api/arch/functional-groups/:id/move", "/api/arch/functional-groups/1/move"},
			{http.MethodDelete, "/api/arch/functional-groups/:id", "/api/arch/functional-groups/1"},
			{http.MethodPost, "/api/arch/modules", "/api/arch/modules"},
			{http.MethodPut, "/api/arch/modules/:id", "/api/arch/modules/1"},
			{http.MethodDelete, "/api/arch/modules/:id", "/api/arch/modules/1"},
			{http.MethodPost, "/api/arch/modules/:id/process-binding", "/api/arch/modules/1/process-binding"},
			{http.MethodPost, "/api/admin/migrations/csg-placeholder-modules", "/api/admin/migrations/csg-placeholder-modules"},
		}
		for _, dep := range deprecatedM54Routes {
			if registered[dep.method+" "+dep.routePath] {
				t.Errorf("deprecated M54 route %s %s must NOT be registered", dep.method, dep.routePath)
			}
			req := httptest.NewRequest(dep.method, dep.samplePath, nil)
			req.Header.Set("Authorization", "Bearer "+adminJWT)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != http.StatusNotFound {
				t.Errorf("deprecated M54 route %s %s returned %d, want 404", dep.method, dep.samplePath, w.Code)
			}
		}

		// 1c. ADR-36 M54/M55/M56: New routes must be registered with auth + product middleware
		for _, want := range []string{
			"GET /api/arch/elements/tree",
			"PUT /api/arch/profiles/:elementId",
			"GET /api/arch/bindings",
			"POST /api/arch/bindings",
			"POST /api/arch/bindings/batch",
			"DELETE /api/arch/bindings/:id",
			"GET /api/arch/binding-recommendations",
			"POST /api/arch/binding-recommendations/confirm",
			"POST /api/arch/binding-recommendations/ignore",
			"GET /api/agents/:id/environments",
			"GET /api/agents/:id/drift-events",
			"POST /api/proto-ownership/reconcile",
			"GET /api/proto-ownership/gaps",
			"PUT /api/proto-files/:id/ownership",
			"GET /api/proto-ownership/duplicate-supplies",
			"POST /api/proto-ownership/duplicate-supplies/exempt",
			"POST /api/proto-ownership/duplicate-supplies/remediate",
			"GET /api/topology/schema-imports",
			"GET /api/replay-tasks/preflight",
			"GET /api/infra-mocks",
			"POST /api/infra-mocks",
			"PUT /api/infra-mocks/:id",
			"DELETE /api/infra-mocks/:id",
			"GET /api/rpc-records/:id/mutation-context",
			"GET /api/golden-suites/:id/items/:itemId/mutation-context",
			"GET /api/proto-operations/schema-tree/by-method",
			"POST /api/mutation-workbench/preview",
			"POST /api/replay-tasks/mutate-debug",
			"POST /api/golden-suites/mutate",
			"PUT /api/golden-suites/:id/items/:itemId/mutation",
			"POST /api/golden-suites/:id/items/:itemId/generate-drafts",
			"POST /api/golden-suites/:id/execute-drafts",
			"PATCH /api/golden-suites/:id/items/batch-status",
			"GET /api/recording-sessions/:id/contract-events",
			"GET /api/recording-sessions/:id/contract-events/reconcile",
			"GET /api/recording-sessions/:id/event-injection-plans/suggest",
			"GET /api/recording-sessions/:id/event-cross-side-correlations",
			"GET /api/recording-sessions/:id/pubsub-observations",
			"GET /api/pubsub-observations/candidates",
			"POST /api/pubsub-observations/candidates/draft-bindings",
			"GET /api/pubsub-observations/promoted-topics",
			"PUT /api/pubsub-observations/promoted-topics",
			"GET /api/pubsub-observations/:id",
			"GET /api/contract-event-catalog",
			"POST /api/contract-event-catalog/import",
			"PATCH /api/contract-event-catalog/:id",
			"DELETE /api/contract-event-catalog/:id",
			"GET /api/contract-events/:id/anatomy",
			"GET /api/topology/pubsub-events",
			"GET /api/agents/:id/event-channel/status",
		} {
			if !registered[want] {
				t.Errorf("expected ADR-36 route %s to be registered", want)
			}
		}
		// Unauthenticated -> 401
		for _, tc := range []struct{ method, path string }{
			{http.MethodGet, "/api/arch/elements/tree"},
			{http.MethodPut, "/api/arch/profiles/1"},
			{http.MethodGet, "/api/arch/bindings"},
			{http.MethodPost, "/api/arch/bindings"},
			{http.MethodPost, "/api/arch/bindings/batch"},
			{http.MethodDelete, "/api/arch/bindings/1"},
			{http.MethodGet, "/api/arch/binding-recommendations"},
			{http.MethodPost, "/api/arch/binding-recommendations/confirm"},
			{http.MethodPost, "/api/arch/binding-recommendations/ignore"},
			{http.MethodGet, "/api/agents/1/environments"},
			{http.MethodGet, "/api/agents/1/drift-events"},
			{http.MethodPost, "/api/proto-ownership/reconcile"},
			{http.MethodGet, "/api/proto-ownership/gaps"},
			{http.MethodPut, "/api/proto-files/1/ownership"},
			{http.MethodGet, "/api/proto-ownership/duplicate-supplies"},
			{http.MethodPost, "/api/proto-ownership/duplicate-supplies/exempt"},
			{http.MethodPost, "/api/proto-ownership/duplicate-supplies/remediate"},
			{http.MethodGet, "/api/topology/schema-imports"},
			{http.MethodGet, "/api/replay-tasks/preflight?session_id=1"},
			{http.MethodGet, "/api/infra-mocks"},
			{http.MethodPost, "/api/infra-mocks"},
			{http.MethodPut, "/api/infra-mocks/1"},
			{http.MethodDelete, "/api/infra-mocks/1"},
			{http.MethodGet, "/api/rpc-records/1/mutation-context"},
			{http.MethodGet, "/api/golden-suites/1/items/1/mutation-context"},
			{http.MethodGet, "/api/proto-operations/schema-tree/by-method"},
			{http.MethodPost, "/api/mutation-workbench/preview"},
			{http.MethodPost, "/api/replay-tasks/mutate-debug"},
			{http.MethodPost, "/api/golden-suites/mutate"},
			{http.MethodPut, "/api/golden-suites/1/items/1/mutation"},
			{http.MethodPost, "/api/golden-suites/1/items/1/generate-drafts"},
			{http.MethodPost, "/api/golden-suites/1/execute-drafts"},
			{http.MethodPatch, "/api/golden-suites/1/items/batch-status"},
			{http.MethodGet, "/api/recording-sessions/1/contract-events"},
			{http.MethodGet, "/api/recording-sessions/1/contract-events/reconcile"},
			{http.MethodGet, "/api/recording-sessions/1/event-injection-plans/suggest"},
			{http.MethodGet, "/api/recording-sessions/1/event-cross-side-correlations"},
			{http.MethodGet, "/api/recording-sessions/1/pubsub-observations"},
			{http.MethodGet, "/api/pubsub-observations/candidates"},
			{http.MethodPost, "/api/pubsub-observations/candidates/draft-bindings"},
			{http.MethodGet, "/api/pubsub-observations/promoted-topics"},
			{http.MethodPut, "/api/pubsub-observations/promoted-topics"},
			{http.MethodGet, "/api/pubsub-observations/1"},
			{http.MethodGet, "/api/contract-event-catalog"},
			{http.MethodPost, "/api/contract-event-catalog/import"},
			{http.MethodPatch, "/api/contract-event-catalog/1"},
			{http.MethodDelete, "/api/contract-event-catalog/1"},
			{http.MethodGet, "/api/contract-events/1/anatomy"},
			{http.MethodGet, "/api/topology/pubsub-events"},
			{http.MethodGet, "/api/agents/1/event-channel/status"},
		} {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != http.StatusUnauthorized {
				t.Errorf("unauthenticated %s %s returned %d, want 401", tc.method, tc.path, w.Code)
			}
		}
		// GET /api/arch/elements/tree open to authenticated non-admin, passes auth into ProductContextMiddleware (503 when DB is nil)
		{
			req := httptest.NewRequest(http.MethodGet, "/api/arch/elements/tree", nil)
			req.Header.Set("Authorization", "Bearer "+nonAdminJWT)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != http.StatusServiceUnavailable {
				t.Errorf("GET /api/arch/elements/tree with non-admin JWT & nil DB returned %d, want 503 (proving auth passed & ProductContextMiddleware ran)", w.Code)
			}
		}
		// PUT /api/arch/profiles/1 with admin JWT passes auth & requireAdmin into ProductContextMiddleware (503 when DB is nil)
		{
			req := httptest.NewRequest(http.MethodPut, "/api/arch/profiles/1", strings.NewReader(`{}`))
			req.Header.Set("Authorization", "Bearer "+adminJWT)
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != http.StatusServiceUnavailable {
				t.Errorf("PUT /api/arch/profiles/1 with admin JWT & nil DB returned %d, want 503 (proving requireAdmin passed & ProductContextMiddleware ran)", w.Code)
			}
		}

		// Verify every registered /api/admin/* route is covered
		covered := make(map[string]bool, len(adminProtectedRoutes))
		for _, tc := range adminProtectedRoutes {
			covered[tc.method+" "+tc.path] = true
		}
		for _, rt := range r.Routes() {
			if strings.HasPrefix(rt.Path, "/api/admin/") {
				samplePath := strings.ReplaceAll(rt.Path, ":id", "1")
				if !covered[rt.Method+" "+samplePath] {
					req := httptest.NewRequest(rt.Method, samplePath, nil)
					req.Header.Set("Authorization", "Bearer "+nonAdminJWT)
					w := httptest.NewRecorder()
					r.ServeHTTP(w, req)
					if w.Code != http.StatusForbidden {
						t.Errorf("admin route %s %s returned %d for non-admin JWT, want 403", rt.Method, rt.Path, w.Code)
					}
				}
			}
		}

		// 2. L1 discovery enroll must remain open to authenticated non-admin users (must NOT return 401/403)
		enrollReq := httptest.NewRequest(http.MethodPost, "/api/discovery/enroll", strings.NewReader(`{}`))
		enrollReq.Header.Set("Authorization", "Bearer "+nonAdminJWT)
		enrollReq.Header.Set("Content-Type", "application/json")
		enrollW := httptest.NewRecorder()
		r.ServeHTTP(enrollW, enrollReq)
		if enrollW.Code == http.StatusUnauthorized || enrollW.Code == http.StatusForbidden {
			t.Errorf("POST /api/discovery/enroll must be open to authenticated users, got %d", enrollW.Code)
		}

		// 3. Protected routes, CI gate routes and remediation routes must reject ?token= in URL query with 401
		for _, urlPath := range []string{
			"/api/me?token=" + nonAdminJWT,
			"/api/gates/evaluate?token=" + nonAdminJWT,
			"/api/remediation/plans?token=" + nonAdminJWT,
		} {
			method := http.MethodGet
			if strings.HasPrefix(urlPath, "/api/gates/") {
				method = http.MethodPost
			}
			qReq := httptest.NewRequest(method, urlPath, nil)
			qW := httptest.NewRecorder()
			r.ServeHTTP(qW, qReq)
			if qW.Code != http.StatusUnauthorized {
				t.Errorf("%s %s returned %d, want 401", method, urlPath, qW.Code)
			}
		}
	})
}

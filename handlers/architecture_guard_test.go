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

		// 1. All /api/admin/* and L2 structural mutation endpoints must reject non-admin JWT with 403
		adminProtectedRoutes := []struct {
			method string
			path   string
		}{
			{http.MethodGet, "/api/admin/settings"},
			{http.MethodPut, "/api/admin/settings"},
			{http.MethodPost, "/api/admin/ci-token/rotate"},
			{http.MethodDelete, "/api/admin/ci-token"},
			{http.MethodPost, "/api/admin/arch-processes/1/promote"},
			{http.MethodPost, "/api/admin/migrations/csg-placeholder-modules"},
			{http.MethodPost, "/api/admin/noise-rules/append"},
			{http.MethodPost, "/api/arch/subsystems"},
			{http.MethodPut, "/api/arch/subsystems/1"},
			{http.MethodDelete, "/api/arch/subsystems/1"},
			{http.MethodPost, "/api/arch/functional-groups"},
			{http.MethodPut, "/api/arch/functional-groups/1"},
			{http.MethodPatch, "/api/arch/functional-groups/1/move"},
			{http.MethodDelete, "/api/arch/functional-groups/1"},
			{http.MethodPost, "/api/arch/modules"},
			{http.MethodPut, "/api/arch/modules/1"},
			{http.MethodDelete, "/api/arch/modules/1"},
			{http.MethodPost, "/api/arch/modules/1/process-binding"},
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

		// 3. Protected routes and CI gate routes must reject ?token= in URL query with 401
		for _, urlPath := range []string{"/api/me?token=" + nonAdminJWT, "/api/gates/evaluate?token=" + nonAdminJWT} {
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

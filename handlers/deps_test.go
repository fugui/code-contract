package handlers

import (
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"code-contract/config"
	"code-contract/internal/server/hub"

	"github.com/gin-gonic/gin"
)

func TestServerDeps_IsolationAcrossRouters(t *testing.T) {
	gin.SetMode(gin.TestMode)

	cfg := &config.Config{}
	depsA := NewServerDeps(nil, cfg)
	depsB := NewServerDeps(nil, cfg)

	mgrA := hub.NewManager(nil, cfg)
	mgrB := hub.NewManager(nil, cfg)
	depsA.SetHubManager(mgrA)
	depsB.SetHubManager(mgrB)

	if depsA.HubManager() != mgrA {
		t.Fatalf("depsA should return mgrA")
	}
	if depsB.HubManager() != mgrB {
		t.Fatalf("depsB should return mgrB")
	}
	if depsA.HubManager() == depsB.HubManager() {
		t.Fatalf("independent ServerDeps instances must not share HubManager state")
	}

	var seenA, seenB *ServerDeps
	rA := gin.New()
	rA.Use(serverDepsMiddleware(depsA))
	rA.GET("/probe", func(c *gin.Context) {
		seenA = depsFromContext(c)
		c.Status(http.StatusOK)
	})

	rB := gin.New()
	rB.Use(serverDepsMiddleware(depsB))
	rB.GET("/probe", func(c *gin.Context) {
		seenB = depsFromContext(c)
		c.Status(http.StatusOK)
	})

	wA := httptest.NewRecorder()
	rA.ServeHTTP(wA, httptest.NewRequest(http.MethodGet, "/probe", nil))
	if wA.Code != http.StatusOK || seenA != depsA {
		t.Fatalf("router A expected depsA, got status=%d deps=%p", wA.Code, seenA)
	}

	wB := httptest.NewRecorder()
	rB.ServeHTTP(wB, httptest.NewRequest(http.MethodGet, "/probe", nil))
	if wB.Code != http.StatusOK || seenB != depsB {
		t.Fatalf("router B expected depsB, got status=%d deps=%p", wB.Code, seenB)
	}
}

func TestServerDeps_DefaultFallbackWhenNoMiddleware(t *testing.T) {
	gin.SetMode(gin.TestMode)

	orig := DefaultServerDeps()
	defer SetDefaultServerDeps(orig)

	custom := NewServerDeps(nil, &config.Config{})
	SetDefaultServerDeps(custom)

	var seen *ServerDeps
	r := gin.New()
	r.GET("/probe", func(c *gin.Context) {
		seen = depsFromContext(c)
		c.Status(http.StatusOK)
	})

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/probe", nil))
	if w.Code != http.StatusOK || seen != custom {
		t.Fatalf("expected fallback to DefaultServerDeps, got status=%d deps=%p", w.Code, seen)
	}
}

func TestServerDeps_DiscoveryService_LazyInitNoDeadlock(t *testing.T) {
	deps := NewServerDeps(nil, &config.Config{})
	svc := deps.DiscoveryService()
	if svc == nil {
		t.Fatalf("expected non-nil DiscoveryService from lazy init")
	}
	if deps.HubManager() == nil {
		t.Fatalf("expected HubManager to be lazily initialized alongside DiscoveryService")
	}
}

func TestServerDeps_RealHandlersRespectContextDeps(t *testing.T) {
	gin.SetMode(gin.TestMode)

	orig := DefaultServerDeps()
	defer SetDefaultServerDeps(orig)

	// DefaultServerDeps has a non-nil SSEBroker, while routerA gets an isolated ServerDeps with nil SSEBroker.
	// If HandleEventsSSE bypassed depsFromContext(c), it would read DefaultServerDeps().SSEBroker() instead of returning 503.
	defaultWithBroker := NewServerDeps(nil, &config.Config{})
	defaultWithBroker.SetSSEBroker(&SSEBroker{core: hub.NewSSEBroker()})
	SetDefaultServerDeps(defaultWithBroker)

	isolatedWithoutBroker := NewServerDeps(nil, &config.Config{})
	rA := gin.New()
	rA.Use(serverDepsMiddleware(isolatedWithoutBroker))
	rA.GET("/api/events", HandleEventsSSE)

	wA := httptest.NewRecorder()
	rA.ServeHTTP(wA, httptest.NewRequest(http.MethodGet, "/api/events", nil))
	if wA.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when router ServerDeps has nil SSEBroker (even if DefaultServerDeps has one), got %d: %s", wA.Code, wA.Body.String())
	}

	// Same isolation check for ReplayScheduler: isolated nil scheduler returns 503.
	rB := gin.New()
	rB.Use(serverDepsMiddleware(isolatedWithoutBroker))
	rB.GET("/api/replay-tasks", ListReplayTasks)
	wB := httptest.NewRecorder()
	rB.ServeHTTP(wB, httptest.NewRequest(http.MethodGet, "/api/replay-tasks", nil))
	if wB.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when router ServerDeps has nil ReplayScheduler, got %d: %s", wB.Code, wB.Body.String())
	}
}

func TestServerDeps_NoGlobalAccessorBypassInHandlers(t *testing.T) {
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
				t.Errorf("%s:%d calls global accessor %s(); resolve via depsFromContext(c) instead", path, pos.Line, ident.Name)
			}
			return true
		})
	}
}

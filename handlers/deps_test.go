package handlers

import (
	"net/http"
	"net/http/httptest"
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

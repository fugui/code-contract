package diff

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"code-contract/internal/testutil"
	"code-contract/models"
	"code-contract/pkg/agentproto"
)

func TestRefreshRestartedTargetPID(t *testing.T) {
	db := testutil.SetupContractDB(t)
	tree, _ := testutil.SeedDefaultPool(t, db, "PIDREF")
	arch := models.ArchProcess{ProductID: tree.Product.ID, Code: "wal_pidref", Name: "WAL PID Refresh", DefaultListenPort: 19101}
	if err := db.Create(&arch).Error; err != nil {
		t.Fatal(err)
	}

	var (
		alivePID  uint32 = 5001
		tenantUID uint32 = 1001
		items     []agentproto.DiscoveredProcess
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/agent/v1/event-channel/status":
			if r.URL.Query().Get("pid") != fmt.Sprint(alivePID) {
				http.Error(w, "pid gone", http.StatusUnprocessableEntity)
				return
			}
			fmt.Fprintf(w, `{"resolved_pid":%d,"resolved_uid":%d,"inject_ready":true}`, alivePID, tenantUID)
		case "/agent/v1/processes/discover":
			_ = json.NewEncoder(w).Encode(map[string]any{"items": items})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	ag := models.Agent{ProductID: tree.Product.ID, Name: "pidref-agent", Endpoint: srv.URL, Scope: models.ScopeShared, Status: models.AgentStatusOnline}
	if err := db.Create(&ag).Error; err != nil {
		t.Fatal(err)
	}
	proc := models.Process{
		AgentID:             ag.ID,
		ArchProcessID:       arch.ID,
		CSGEndpoint:         "10.0.0.88:19101",
		CmdPattern:          "wal_service",
		EffectiveListenPort: 19101,
		ResolvedPID:         5001,
		ResolvedUID:         &tenantUID,
		ProbeStatus:         models.ProbeStatusArmed,
	}
	if err := db.Create(&proc).Error; err != nil {
		t.Fatal(err)
	}
	proc.Agent = &ag
	sched := NewReplayScheduler(db, nil)

	// 1. 原 PID 仍存活：保持不变
	if err := sched.refreshRestartedTargetPID(context.Background(), &proc); err != nil {
		t.Fatalf("alive PID should succeed without change, got %v", err)
	}
	if proc.ResolvedPID != 5001 {
		t.Fatalf("expected PID 5001 unchanged, got %d", proc.ResolvedPID)
	}

	// 2. 原 PID 已退出且发现 2 个候选进程：返回 422 且不改写 DB
	alivePID = 6002
	items = []agentproto.DiscoveredProcess{
		{PID: 6002, ListenPort: 19101, Cmdline: "/opt/bin/wal_service --env=a", CSGEndpoint: "10.0.0.88:19101"},
		{PID: 6003, ListenPort: 19101, Cmdline: "/opt/bin/wal_service --env=a2", CSGEndpoint: "10.0.0.88:19101"},
	}
	err := sched.refreshRestartedTargetPID(context.Background(), &proc)
	if err == nil || !strings.Contains(err.Error(), "422") || !strings.Contains(err.Error(), ErrCodeEventInjectionAgentNotReady) {
		t.Fatalf("expected 422 EVENT_INJECTION_AGENT_NOT_READY on ambiguous candidates, got %v", err)
	}
	var dbRow models.Process
	if db.First(&dbRow, proc.ID).Error != nil || dbRow.ResolvedPID != 5001 {
		t.Fatalf("DB PID must remain 5001 on ambiguous discover, got %d", dbRow.ResolvedPID)
	}

	// 3. 发现唯一匹配新 PID：同时更新内存与 DB（不改写 ResolvedUID）
	items = []agentproto.DiscoveredProcess{
		{PID: 6002, ListenPort: 19101, Cmdline: "/opt/bin/wal_service --env=a", CSGEndpoint: "10.0.0.88:19101"},
		{PID: 7001, ListenPort: 19999, Cmdline: "/opt/bin/other_service", CSGEndpoint: "10.0.0.89:19999"},
	}
	if err := sched.refreshRestartedTargetPID(context.Background(), &proc); err != nil {
		t.Fatalf("unique restarted PID should refresh cleanly, got %v", err)
	}
	if proc.ResolvedPID != 6002 {
		t.Fatalf("expected in-memory PID 6002, got %d", proc.ResolvedPID)
	}
	var refreshed models.Process
	if db.First(&refreshed, proc.ID).Error != nil || refreshed.ResolvedPID != 6002 {
		t.Fatalf("expected DB PID 6002, got %d", refreshed.ResolvedPID)
	}
	if refreshed.ResolvedUID == nil || *refreshed.ResolvedUID != tenantUID {
		t.Fatalf("expected DB ResolvedUID unchanged (%d), got %v", tenantUID, refreshed.ResolvedUID)
	}
}

package hub_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"code-contract/internal/server/hub"
	"code-contract/models"
	"code-contract/pkg/agentproto"

	"gorm.io/datatypes"
)

type capturedPurge struct {
	claimCode string
	leaseType string
	leaseRef  string
}

func startPurgeRecorderServer(t *testing.T, ch chan<- capturedPurge) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/agent/v1/purge" {
			ch <- capturedPurge{
				claimCode: r.Header.Get(agentproto.HeaderClaimCode),
				leaseType: r.Header.Get(agentproto.HeaderExpectedLeaseType),
				leaseRef:  r.Header.Get(agentproto.HeaderExpectedLeaseRef),
			}
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func waitPurge(t *testing.T, ch <-chan capturedPurge, name string) capturedPurge {
	t.Helper()
	select {
	case p := <-ch:
		return p
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for /agent/v1/purge on %s", name)
		return capturedPurge{}
	}
}

func TestForceUnlock_CascadesMultiAgentAndPendingSession_WithFencedPurge(t *testing.T) {
	db := setupTestDB(t)
	user := createTestUser(t, db, "tla_unlock_user", "contract_admin")

	p1Ch := make(chan capturedPurge, 4)
	p2Ch := make(chan capturedPurge, 4)
	s1Srv := startPurgeRecorderServer(t, p1Ch)
	s2Srv := startPurgeRecorderServer(t, p2Ch)

	a1 := models.Agent{
		Name:      "tla-unlock-a1",
		Endpoint:  s1Srv.URL,
		Scope:     models.ScopeShared,
		ClaimCode: "claim-a1",
		Status:    models.AgentStatusOnline,
	}
	a2 := models.Agent{
		Name:      "tla-unlock-a2",
		Endpoint:  s2Srv.URL,
		Scope:     models.ScopeShared,
		ClaimCode: "claim-a2",
		Status:    models.AgentStatusOnline,
	}
	if err := db.Create(&a1).Error; err != nil {
		t.Fatalf("create a1: %v", err)
	}
	if err := db.Create(&a2).Error; err != nil {
		t.Fatalf("create a2: %v", err)
	}

	// Case A: 多 Agent 处于 RECORDING 状态，强解 a1 必须级联标 s1=FAILED、释放 a1+a2，并双端发带 ClaimCode+Fencing 的 /purge
	sessRec := models.RecordingSession{
		SessionNo:        "REC-TLA-UNLOCK-REC",
		Name:             "MultiAgentRecording",
		Scope:            models.ScopeShared,
		OwnerID:          user.ID,
		Status:           models.SessionStatusRecording,
		TargetProcessIDs: datatypes.JSON([]byte("[]")),
		CreatedBy:        user.ID,
	}
	if err := db.Create(&sessRec).Error; err != nil {
		t.Fatalf("create sessRec: %v", err)
	}
	if err := hub.AcquireAgentLeases(context.Background(), db, []uint64{a1.ID, a2.ID}, models.AgentLeaseRecording, sessRec.ID, user.ID, 30*time.Second); err != nil {
		t.Fatalf("acquire leases for sessRec: %v", err)
	}
	if err := hub.ForceUnlockAgentLease(context.Background(), db, a1.ID, user.ID, "tla-test"); err != nil {
		t.Fatalf("ForceUnlockAgentLease(a1) failed: %v", err)
	}

	var refreshedSess models.RecordingSession
	if err := db.First(&refreshedSess, sessRec.ID).Error; err != nil {
		t.Fatalf("reload sessRec: %v", err)
	}
	if refreshedSess.Status != models.SessionStatusFailed {
		t.Fatalf("expected sessRec FAILED, got %s", refreshedSess.Status)
	}

	var ra1, ra2 models.Agent
	_ = db.First(&ra1, a1.ID).Error
	_ = db.First(&ra2, a2.ID).Error
	if ra1.LeaseType != "" || ra2.LeaseType != "" {
		t.Fatalf("expected both a1 and a2 leases cleared, got a1=%q a2=%q", ra1.LeaseType, ra2.LeaseType)
	}

	wantRef := fmt.Sprintf("%d", sessRec.ID)
	got1 := waitPurge(t, p1Ch, "a1")
	got2 := waitPurge(t, p2Ch, "a2")
	if got1.claimCode != "claim-a1" || got1.leaseType != models.AgentLeaseRecording || got1.leaseRef != wantRef {
		t.Fatalf("unexpected fenced purge on a1: %+v (want ref=%s)", got1, wantRef)
	}
	if got2.claimCode != "claim-a2" || got2.leaseType != models.AgentLeaseRecording || got2.leaseRef != wantRef {
		t.Fatalf("unexpected fenced purge on a2: %+v (want ref=%s)", got2, wantRef)
	}

	// Case B: PENDING 会话强解 a1 也必须标 FAILED 并释放全部关联 Agent
	sessPending := models.RecordingSession{
		SessionNo:        "REC-TLA-UNLOCK-PEND",
		Name:             "MultiAgentPending",
		Scope:            models.ScopeShared,
		OwnerID:          user.ID,
		Status:           models.SessionStatusPending,
		TargetProcessIDs: datatypes.JSON([]byte("[]")),
		CreatedBy:        user.ID,
	}
	if err := db.Create(&sessPending).Error; err != nil {
		t.Fatalf("create sessPending: %v", err)
	}
	if err := hub.AcquireAgentLeases(context.Background(), db, []uint64{a1.ID, a2.ID}, models.AgentLeaseRecording, sessPending.ID, user.ID, 30*time.Second); err != nil {
		t.Fatalf("acquire leases for sessPending: %v", err)
	}
	if err := hub.ForceUnlockAgentLease(context.Background(), db, a1.ID, user.ID, "tla-pending-test"); err != nil {
		t.Fatalf("ForceUnlockAgentLease(pending a1) failed: %v", err)
	}

	var refreshedPending models.RecordingSession
	if err := db.First(&refreshedPending, sessPending.ID).Error; err != nil {
		t.Fatalf("reload sessPending: %v", err)
	}
	if refreshedPending.Status != models.SessionStatusFailed {
		t.Fatalf("expected sessPending FAILED, got %s", refreshedPending.Status)
	}
	_ = db.First(&ra1, a1.ID).Error
	_ = db.First(&ra2, a2.ID).Error
	if ra1.LeaseType != "" || ra2.LeaseType != "" {
		t.Fatalf("expected both a1 and a2 released after pending unlock, got a1=%q a2=%q", ra1.LeaseType, ra2.LeaseType)
	}
}

func TestAcquireAgentLeases_ExpiredTakeover_CascadesEvictedMultiAgentSession(t *testing.T) {
	db := setupTestDB(t)
	user := createTestUser(t, db, "tla_takeover_user", "operator")

	p1Ch := make(chan capturedPurge, 2)
	p2Ch := make(chan capturedPurge, 2)
	s1Srv := startPurgeRecorderServer(t, p1Ch)
	s2Srv := startPurgeRecorderServer(t, p2Ch)

	a1 := models.Agent{
		Name:      "tla-takeover-a1",
		Endpoint:  s1Srv.URL,
		Scope:     models.ScopeShared,
		ClaimCode: "claim-to-1",
		Status:    models.AgentStatusOnline,
	}
	a2 := models.Agent{
		Name:      "tla-takeover-a2",
		Endpoint:  s2Srv.URL,
		Scope:     models.ScopeShared,
		ClaimCode: "claim-to-2",
		Status:    models.AgentStatusOnline,
	}
	if err := db.Create(&a1).Error; err != nil {
		t.Fatalf("create a1: %v", err)
	}
	if err := db.Create(&a2).Error; err != nil {
		t.Fatalf("create a2: %v", err)
	}

	s1 := models.RecordingSession{
		SessionNo:        "REC-TLA-TO-S1",
		Name:             "EvictedMultiAgent",
		Scope:            models.ScopeShared,
		OwnerID:          user.ID,
		Status:           models.SessionStatusRecording,
		TargetProcessIDs: datatypes.JSON([]byte("[]")),
		CreatedBy:        user.ID,
	}
	s2 := models.RecordingSession{
		SessionNo:        "REC-TLA-TO-S2",
		Name:             "TakeoverSession",
		Scope:            models.ScopeShared,
		OwnerID:          user.ID,
		Status:           models.SessionStatusPending,
		TargetProcessIDs: datatypes.JSON([]byte("[]")),
		CreatedBy:        user.ID,
	}
	_ = db.Create(&s1).Error
	_ = db.Create(&s2).Error

	if err := hub.AcquireAgentLeases(context.Background(), db, []uint64{a1.ID, a2.ID}, models.AgentLeaseRecording, s1.ID, user.ID, 30*time.Second); err != nil {
		t.Fatalf("acquire s1 leases: %v", err)
	}

	// 仅让 a1 的租约过期，模拟 s2 只申请 a1 触发惰性自愈接管
	expiredAt := time.Now().Add(-10 * time.Second)
	if err := db.Model(&models.Agent{}).Where("id = ?", a1.ID).Update("lease_expires_at", &expiredAt).Error; err != nil {
		t.Fatalf("expire a1 lease: %v", err)
	}

	if err := hub.AcquireAgentLeases(context.Background(), db, []uint64{a1.ID}, models.AgentLeaseRecording, s2.ID, user.ID, 30*time.Second); err != nil {
		t.Fatalf("s2 AcquireAgentLeases(a1) failed: %v", err)
	}

	var rs1 models.RecordingSession
	_ = db.First(&rs1, s1.ID).Error
	if rs1.Status != models.SessionStatusFailed {
		t.Fatalf("expected evicted multi-agent session s1 FAILED, got %s", rs1.Status)
	}

	var ra1, ra2 models.Agent
	_ = db.First(&ra1, a1.ID).Error
	_ = db.First(&ra2, a2.ID).Error
	if ra1.LeaseType != models.AgentLeaseRecording || ra1.LeaseRefID == nil || *ra1.LeaseRefID != s2.ID {
		t.Fatalf("expected a1 leased by s2 (%d), got type=%q ref=%v", s2.ID, ra1.LeaseType, ra1.LeaseRefID)
	}
	if ra2.LeaseType != "" || ra2.LeaseRefID != nil {
		t.Fatalf("expected sibling a2 released after s1 eviction, got type=%q ref=%v", ra2.LeaseType, ra2.LeaseRefID)
	}

	got2 := waitPurge(t, p2Ch, "sibling a2")
	wantS1Ref := fmt.Sprintf("%d", s1.ID)
	if got2.claimCode != "claim-to-2" || got2.leaseType != models.AgentLeaseRecording || got2.leaseRef != wantS1Ref {
		t.Fatalf("unexpected fenced purge on sibling a2: %+v (want ref=%s)", got2, wantS1Ref)
	}
}

func TestVerifyAgentLeases_DetectsLostOrExpiredLease(t *testing.T) {
	db := setupTestDB(t)
	user := createTestUser(t, db, "tla_verify_user", "operator")

	agt := models.Agent{
		Name:     "tla-verify-a1",
		Endpoint: "http://127.0.0.1:19991",
		Scope:    models.ScopeShared,
		Status:   models.AgentStatusOnline,
	}
	if err := db.Create(&agt).Error; err != nil {
		t.Fatalf("create agent: %v", err)
	}

	if err := hub.AcquireAgentLeases(context.Background(), db, []uint64{agt.ID}, models.AgentLeaseRecording, 501, user.ID, 30*time.Second); err != nil {
		t.Fatalf("acquire lease: %v", err)
	}

	if err := hub.VerifyAgentLeases(context.Background(), db, []uint64{agt.ID}, models.AgentLeaseRecording, 501); err != nil {
		t.Fatalf("expected valid lease check to pass, got %v", err)
	}
	if err := hub.VerifyAgentLeases(context.Background(), db, []uint64{agt.ID}, models.AgentLeaseRecording, 502); !errors.Is(err, hub.ErrAgentLeaseLost) {
		t.Fatalf("expected ErrAgentLeaseLost for wrong refID, got %v", err)
	}

	past := time.Now().Add(-time.Second)
	_ = db.Model(&models.Agent{}).Where("id = ?", agt.ID).Update("lease_expires_at", &past).Error
	if err := hub.VerifyAgentLeases(context.Background(), db, []uint64{agt.ID}, models.AgentLeaseRecording, 501); !errors.Is(err, hub.ErrAgentLeaseLost) {
		t.Fatalf("expected ErrAgentLeaseLost for expired lease, got %v", err)
	}
}

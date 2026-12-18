package models_test

import (
	"testing"
	"time"

	"code-contract/config"
	"code-contract/models"
	"code-contract/pkg/agentproto"
)

func TestContractEventInjectionGrant_IsActiveAndFingerprint(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)

	if got := (models.ContractEventInjectionGrant{}).TableName(); got != config.TablePrefix+"event_injection_grants" {
		t.Fatalf("TableName() = %q, want %q", got, config.TablePrefix+"event_injection_grants")
	}

	active := models.ContractEventInjectionGrant{
		ExpiresAt: now.Add(time.Hour),
	}
	if !active.IsActive(now) {
		t.Fatalf("expected non-expired, non-revoked grant to be active")
	}

	expired := models.ContractEventInjectionGrant{
		ExpiresAt: now.Add(-time.Second),
	}
	if expired.IsActive(now) {
		t.Fatalf("expected expired grant to be inactive")
	}

	revokedAt := now.Add(-time.Minute)
	revoked := models.ContractEventInjectionGrant{
		ExpiresAt: now.Add(time.Hour),
		RevokedAt: &revokedAt,
	}
	if revoked.IsActive(now) {
		t.Fatalf("expected revoked grant to be inactive")
	}

	payload := []byte{1, 0, 0, 0, 0, 0, 0, 0, 42, 0, 0, 0, 0, 0, 0, 0}
	p1 := []agentproto.EventInjectionPlan{
		{
			PreconditionItemID: 10,
			TargetRecordID:     20,
			Topic:              models.DefaultTopicMSCParaEvent,
			CorrelationOffset:  8,
			PayloadSnapshot:    payload,
		},
	}
	p2 := []agentproto.EventInjectionPlan{
		{
			PreconditionItemID: 10,
			TargetRecordID:     20,
			Topic:              models.DefaultTopicMSCParaEvent,
			CorrelationOffset:  8,
			PayloadSnapshot:    append([]byte(nil), payload...),
		},
	}
	p3 := []agentproto.EventInjectionPlan{
		{
			PreconditionItemID: 10,
			TargetRecordID:     20,
			Topic:              models.DefaultTopicESCParaEvent,
			CorrelationOffset:  8,
			PayloadSnapshot:    payload,
		},
	}

	fp1 := models.ComputeEventPlanFingerprint(p1)
	fp2 := models.ComputeEventPlanFingerprint(p2)
	fp3 := models.ComputeEventPlanFingerprint(p3)
	if len(fp1) != 64 {
		t.Fatalf("expected 64-char sha256 fingerprint, got %q", fp1)
	}
	if fp1 != fp2 {
		t.Fatalf("expected deterministic fingerprint, got %q != %q", fp1, fp2)
	}
	p2[0].ConsumerServiceName = "SC-Main"
	if fp1 == models.ComputeEventPlanFingerprint(p2) {
		t.Fatal("变更结果服务须重新授权")
	}
	if fp1 == fp3 {
		t.Fatalf("expected different topic plans to yield distinct fingerprints")
	}
}

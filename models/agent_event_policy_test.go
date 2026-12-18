package models_test

import (
	"testing"

	"code-contract/models"
	"code-contract/pkg/agentproto"
)

func TestEventFingerprint(t *testing.T) {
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
		t.Fatal("变更结果服务必须改变审计摘要")
	}
	if fp1 == fp3 {
		t.Fatalf("expected different topic plans to yield distinct fingerprints")
	}
}

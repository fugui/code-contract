package diff

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"code-contract/internal/testutil"
	"code-contract/models"
	"code-contract/pkg/agentproto"
)

func TestADR46_C1a_ValidateAndHydrateEventPlans_Guards(t *testing.T) {
	// Pure check (no DB required): OBSERVATION reference_type is immediately rejected with 422.
	_, err := HydrateEventInjectionPlans(context.Background(), nil, 1, 1, []agentproto.EventInjectionPlan{
		{ReferenceType: "OBSERVATION", EventRecordID: models.Uint64Ptr(1), Topic: "MSC_PARA_EVENT"},
	})
	var valErr *EventInjectionValidationError
	if !errors.As(err, &valErr) || valErr.HTTPStatus != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 for OBSERVATION reference_type, got %v", err)
	}

	db := testutil.SetupContractDB(t)
	now := time.Now().UTC()

	// Unverified DELIVER (missing subscriber_arch_process_id) -> 422
	unverified := models.ContractEventRecord{
		OccurredAt:             now,
		ProductID:              1,
		SessionID:              10,
		Topic:                  models.DefaultTopicESCParaEvent,
		Side:                   models.EventSideDeliver,
		PayloadBytes:           buildTestEventPayload16(2000001),
		PayloadSHA256:          "sha-unverified",
		PublisherArchProcessID: 100,
		SubscriberArchProcessID: 0,
	}
	if err := db.Create(&unverified).Error; err != nil {
		t.Fatalf("create unverified deliver: %v", err)
	}
	_, err = HydrateEventInjectionPlans(context.Background(), db, 1, 10, []agentproto.EventInjectionPlan{
		{EventRecordID: &unverified.ID, Topic: unverified.Topic},
	})
	if !errors.As(err, &valErr) || valErr.HTTPStatus != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 for DELIVER missing subscriber provenance, got %v", err)
	}

	// Empty payload -> 422
	empty := models.ContractEventRecord{
		OccurredAt:             now.Add(time.Millisecond),
		ProductID:              1,
		SessionID:              10,
		Topic:                  models.DefaultTopicESCParaEvent,
		Side:                   models.EventSidePub,
		PayloadBytes:           []byte{},
		PayloadSHA256:          "sha-empty",
		PublisherArchProcessID: 100,
	}
	if err := db.Create(&empty).Error; err != nil {
		t.Fatalf("create empty event: %v", err)
	}
	_, err = HydrateEventInjectionPlans(context.Background(), db, 1, 10, []agentproto.EventInjectionPlan{
		{EventRecordID: &empty.ID, Topic: empty.Topic},
	})
	if !errors.As(err, &valErr) || valErr.HTTPStatus != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 for empty payload, got %v", err)
	}

	// Verified DELIVER with full 16B SCActionResultAvailableMsg payload -> allowed
	verified := models.ContractEventRecord{
		OccurredAt:              now.Add(2 * time.Millisecond),
		ProductID:               1,
		SessionID:               10,
		Topic:                   models.DefaultTopicESCParaEvent,
		Side:                    models.EventSideDeliver,
		PayloadBytes:            buildTestEventPayload16(2000002),
		PayloadSHA256:           "",
		PublisherArchProcessID:  100,
		SubscriberArchProcessID: 200,
	}
	if err := db.Create(&verified).Error; err != nil {
		t.Fatalf("create verified deliver: %v", err)
	}
	hydrated, err := HydrateEventInjectionPlans(context.Background(), db, 1, 10, []agentproto.EventInjectionPlan{
		{EventRecordID: &verified.ID, Topic: verified.Topic},
	})
	if err != nil {
		t.Fatalf("expected verified DELIVER to pass hydration, got %v", err)
	}
	if len(hydrated) != 1 || hydrated[0].SourcePublisherArchID != 100 {
		t.Fatalf("unexpected hydrated plan: %+v", hydrated)
	}
}

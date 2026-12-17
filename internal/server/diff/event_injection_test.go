package diff

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"code-contract/models"
	"code-contract/pkg/agentproto"
	"code-contract/pkg/crosrpc"
	"gorm.io/datatypes"
)

func testReadyAgent(scope string) *models.Agent {
	return &models.Agent{
		ID:                     1,
		Scope:                  scope,
		EventChannelCapability: datatypes.JSON(`{"supported":true,"probe_ready":true,"inject_ready":true}`),
	}
}

func buildTestEventPayload16(actionID int32) []byte {
	b := make([]byte, 16)
	binary.LittleEndian.PutUint32(b[8:12], uint32(actionID))
	return b
}

func TestValidateAndPrepareEventInjectionPlans_CausalActionIDAndAuth(t *testing.T) {
	// 构造前置 SCQueueActionA 出站 Mock 应答 (actionids = [1000113])
	mockReq, mockRsp, err := crosrpc.BuildSynthesizedMockPairFrames("SyncControlService-SC", "SCQueueActionA", []byte("req"), []byte("rsp"), 1)
	if err != nil {
		t.Fatalf("BuildSynthesizedMockPairFrames failed: %v", err)
	}
	_ = mockReq

	rec343 := models.RpcRecord{ID: 343, ServiceName: "WALService", Operation: "WALRequestPeriodicScanA"}
	rec350 := models.RpcRecord{ID: 350, ServiceName: "WALService", Operation: "WALGetResultPeriodicScanA"}
	records := []models.RpcRecord{rec343, rec350}

	mockActionIDsByPrecond := map[uint64][]int32{
		343: {1000113},
	}

	// 1. precondition_item_id 不在 selected_record_ids 或在 target 之后 -> 422 EVENT_INJECTION_PLAN_INVALID
	_, err = ValidateEventInjectionPlans(EventInjectionValidationInput{
		Records:            records,
		MockActionIDs:      mockActionIDsByPrecond,
		TargetAgent:        testReadyAgent(models.ScopePrivate),
		AuthorizedForShare: false,
		Plans: []agentproto.EventInjectionPlan{
			{
				TargetRecordID:     350,
				PreconditionItemID: 999, // 悬空
				Topic:              "MSC_PARA_EVENT",
				PayloadSnapshot:    buildTestEventPayload16(1000113),
				CorrelationField:   "actionId",
				CorrelationOffset:  8,
			},
		},
	})
	var planErr *EventInjectionValidationError
	if !errors.As(err, &planErr) || planErr.HTTPStatus != 422 || planErr.Code != ErrCodeEventInjectionPlanInvalid {
		t.Fatalf("expected 422 %s for dangling precondition, got %v", ErrCodeEventInjectionPlanInvalid, err)
	}

	// 2. actionId 与前置 Mock 应答不一致且未配置 action_id_rewrite_map -> 422
	_, err = ValidateEventInjectionPlans(EventInjectionValidationInput{
		Records:       records,
		MockActionIDs: mockActionIDsByPrecond,
		TargetAgent:   testReadyAgent(models.ScopePrivate),
		Plans: []agentproto.EventInjectionPlan{
			{
				TargetRecordID:     350,
				PreconditionItemID: 343,
				Topic:              "MSC_PARA_EVENT",
				PayloadSnapshot:    buildTestEventPayload16(2000999), // 与 1000113 不一致
				CorrelationField:   "actionId",
				CorrelationOffset:  8,
			},
		},
	})
	if !errors.As(err, &planErr) || planErr.HTTPStatus != 422 || planErr.Code != ErrCodeEventInjectionPlanInvalid {
		t.Fatalf("expected 422 %s for mismatched actionId without rewrite map, got %v", ErrCodeEventInjectionPlanInvalid, err)
	}

	// 3. 配置显式 action_id_rewrite_map 时允许通过并改写 offset 8
	prepared, err := ValidateEventInjectionPlans(EventInjectionValidationInput{
		Records:       records,
		MockActionIDs: mockActionIDsByPrecond,
		TargetAgent:   testReadyAgent(models.ScopePrivate),
		Plans: []agentproto.EventInjectionPlan{
			{
				TargetRecordID:     350,
				PreconditionItemID: 343,
				Topic:              "MSC_PARA_EVENT",
				PayloadSnapshot:    buildTestEventPayload16(2000999),
				CorrelationField:   "actionId",
				CorrelationOffset:  8,
				ActionIDRewriteMap: map[int32]int32{2000999: 1000113},
			},
		},
	})
	if err != nil {
		t.Fatalf("expected valid plan with rewrite map, got %v", err)
	}
	rewrittenID := int32(binary.LittleEndian.Uint32(prepared[0].PayloadSnapshot[8:12]))
	if rewrittenID != 1000113 {
		t.Fatalf("expected offset 8 rewritten to 1000113, got %d", rewrittenID)
	}

	// 4. SHARED 环境未获显式或常设授权 -> 403 EVENT_INJECTION_SHARED_FORBIDDEN
	_, err = ValidateEventInjectionPlans(EventInjectionValidationInput{
		Records:            records,
		MockActionIDs:      mockActionIDsByPrecond,
		TargetAgent:        testReadyAgent(models.ScopeShared),
		AuthorizedForShare: false,
		Plans: []agentproto.EventInjectionPlan{
			{
				TargetRecordID:     350,
				PreconditionItemID: 343,
				Topic:              "MSC_PARA_EVENT",
				PayloadSnapshot:    buildTestEventPayload16(1000113),
				CorrelationField:   "actionId",
				CorrelationOffset:  8,
			},
		},
	})
	if !errors.As(err, &planErr) || planErr.HTTPStatus != 403 || planErr.Code != ErrCodeEventInjectionSharedForbidden {
		t.Fatalf("expected 403 %s for unauthorized SHARED, got %v", ErrCodeEventInjectionSharedForbidden, err)
	}

	// 5. 租户 UID 交叉校验不一致 -> 403 EVENT_INJECTION_UID_MISMATCH
	u1, u2 := uint32(1006), uint32(1007)
	_, err = ValidateEventInjectionPlans(EventInjectionValidationInput{
		Records:           records,
		MockActionIDs:     mockActionIDsByPrecond,
		TargetAgent:       testReadyAgent(models.ScopePrivate),
		ExpectedTenantUID: &u1,
		ActualTenantUID:   &u2,
		Plans: []agentproto.EventInjectionPlan{
			{
				TargetRecordID:     350,
				PreconditionItemID: 343,
				Topic:              "MSC_PARA_EVENT",
				PayloadSnapshot:    buildTestEventPayload16(1000113),
				CorrelationField:   "actionId",
				CorrelationOffset:  8,
			},
		},
	})
	if !errors.As(err, &planErr) || planErr.HTTPStatus != 403 || planErr.Code != ErrCodeEventInjectionUIDMismatch {
		t.Fatalf("expected 403 %s for UID mismatch, got %v", ErrCodeEventInjectionUIDMismatch, err)
	}
	_ = mockRsp
}

func TestValidateEventInjectionPlans_RejectsAgentNotReady(t *testing.T) {
	records := []models.RpcRecord{
		{ID: 10, Operation: "WALRequestPeriodicScanA"},
		{ID: 20, Operation: "WALGetResultPeriodicScanA"},
	}
	plan := agentproto.EventInjectionPlan{
		TargetRecordID:     20,
		PreconditionItemID: 10,
		Topic:              models.DefaultTopicMSCParaEvent,
		PayloadSnapshot:    buildTestEventPayload16(7),
		CorrelationField:   "actionId",
		CorrelationOffset:  8,
	}

	for _, capJSON := range []datatypes.JSON{
		nil,
		datatypes.JSON(`{"supported":true,"probe_ready":true,"inject_ready":false}`),
	} {
		_, err := ValidateEventInjectionPlans(EventInjectionValidationInput{
			Records:     records,
			TargetAgent: &models.Agent{ID: 1, Scope: models.ScopePrivate, EventChannelCapability: capJSON},
			Plans:       []agentproto.EventInjectionPlan{plan},
		})
		var evErr *EventInjectionValidationError
		if !errors.As(err, &evErr) || evErr.HTTPStatus != 422 || evErr.Code != ErrCodeEventInjectionAgentNotReady {
			t.Fatalf("expected 422 %s for cap=%s, got %v", ErrCodeEventInjectionAgentNotReady, string(capJSON), err)
		}
	}
}

func TestValidateStatefulSinglePacketReplayGuard(t *testing.T) {
	bindings := []models.ContractEventBinding{
		{
			ID:             1,
			Topic:          models.DefaultTopicMSCParaEvent,
			EntryOperation: models.DefaultActionResultEntryOp,
			Stateful:       true,
			Enabled:        true,
		},
	}

	// Single-packet blind replay on stateful op without injection plan -> 422
	err := CheckStatefulSinglePacketGuard(
		[]models.RpcRecord{{ID: 20, ServiceName: "WALService", Operation: models.DefaultActionResultEntryOp}},
		nil,
		bindings,
	)
	var evErr *EventInjectionValidationError
	if !errors.As(err, &evErr) || evErr.HTTPStatus != 422 || evErr.Code != ErrCodeStatefulOpRequiresEventChain {
		t.Fatalf("expected 422 %s, got %v", ErrCodeStatefulOpRequiresEventChain, err)
	}

	// Passes if multi-record causal chain OR non-stateful binding OR event plan supplied
	if err := CheckStatefulSinglePacketGuard(
		[]models.RpcRecord{
			{ID: 10, Operation: "WALRequestPeriodicScanA"},
			{ID: 20, Operation: models.DefaultActionResultEntryOp},
		},
		nil,
		bindings,
	); err != nil {
		t.Fatalf("expected causal chain with multiple records to pass, got %v", err)
	}
	if err := CheckStatefulSinglePacketGuard(
		[]models.RpcRecord{{ID: 20, Operation: "NonStatefulOp"}},
		nil,
		bindings,
	); err != nil {
		t.Fatalf("expected non-stateful op to pass, got %v", err)
	}
}

func TestValidateMutationPatchScopes(t *testing.T) {
	if err := ValidateMutationPatches([]models.MutationPatch{
		{TargetScope: "REQ", FieldPath: "foo"},
		{TargetScope: "MOCK_RSP", FieldPath: "bar"},
	}); err != nil {
		t.Fatalf("REQ/MOCK_RSP patches should pass: %v", err)
	}

	for _, badScope := range []string{"EVENT", "EVENT_PAYLOAD", "PUBSUB", "OTHER"} {
		err := ValidateMutationPatches([]models.MutationPatch{
			{TargetScope: badScope, FieldPath: "actionId"},
		})
		var evErr *EventInjectionValidationError
		if !errors.As(err, &evErr) || evErr.HTTPStatus != 422 {
			t.Fatalf("expected 422 for forbidden MutationPatch scope %q, got %v", badScope, err)
		}
	}
}

func TestResolveEventInjectionAuthorization_StandingGrant(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	plans := []agentproto.EventInjectionPlan{
		{
			TargetRecordID:     20,
			PreconditionItemID: 10,
			Topic:              models.DefaultTopicMSCParaEvent,
			CorrelationOffset:  8,
			PayloadSnapshot:    buildTestEventPayload16(42),
		},
	}
	fp := models.ComputeEventPlanFingerprint(plans)
	sharedAgent := &models.Agent{ID: 7, Scope: models.ScopeShared}

	grants := []models.ContractEventInjectionGrant{
		{
			ID:              88,
			AgentID:         7,
			TargetType:      models.GrantTargetGoldenSuite,
			TargetID:        "101",
			PlanFingerprint: fp,
			AuthorizedBy:    1,
			ExpiresAt:       now.Add(2 * time.Hour),
		},
	}

	meta, err := ResolveEventInjectionAuth(sharedAgent, 50, false, false, grants, models.GrantTargetGoldenSuite, "101", plans, now)
	if err != nil {
		t.Fatalf("expected active standing grant to authorize SHARED agent, got %v", err)
	}
	if meta.Mode != "STANDING_GRANT" || meta.GrantID != 88 {
		t.Fatalf("expected STANDING_GRANT GrantID=88, got %+v", meta)
	}

	// Expired grant must be rejected with 403
	grants[0].ExpiresAt = now.Add(-time.Minute)
	_, err = ResolveEventInjectionAuth(sharedAgent, 50, false, false, grants, models.GrantTargetGoldenSuite, "101", plans, now)
	var evErr *EventInjectionValidationError
	if !errors.As(err, &evErr) || evErr.HTTPStatus != 403 || evErr.Code != ErrCodeEventInjectionSharedForbidden {
		t.Fatalf("expected 403 %s for expired grant, got %v", ErrCodeEventInjectionSharedForbidden, err)
	}
}

func TestGoldenSuiteEventInjectionSnapshot_ImmuneToPartitionDrop(t *testing.T) {
	recID1 := uint64(1001)
	recID2 := uint64(1002)
	missingEvtID := uint64(999999) // Dropped from contract_event_records partition
	snapBytes, _ := json.Marshal([]agentproto.EventInjectionPlan{
		{
			TargetRecordID:     recID2,
			PreconditionItemID: recID1,
			EventRecordID:      &missingEvtID,
			Topic:              models.DefaultTopicMSCParaEvent,
			PayloadSnapshot:    buildTestEventPayload16(777),
			CorrelationField:   "actionId",
			CorrelationOffset:  8,
			IdempotencyKey:     "gs-snap-1",
		},
	})

	items := []models.GoldenSuiteItem{
		{ID: 11, SourceRecordID: &recID1},
		{ID: 12, SourceRecordID: &recID2, EventInjectionSnapshots: datatypes.JSON(snapBytes)},
	}

	suiteRecords, suitePlans := BuildGoldenSuiteEventPlans(items)
	if len(suiteRecords) != 2 || suiteRecords[0].ID != 11 || suiteRecords[1].ID != 12 {
		t.Fatalf("expected suite item records [11, 12], got %+v", suiteRecords)
	}
	if len(suitePlans) != 1 {
		t.Fatalf("expected 1 hydrated suite event plan, got %d", len(suitePlans))
	}
	if suitePlans[0].TargetRecordID != 12 || suitePlans[0].PreconditionItemID != 11 {
		t.Fatalf("expected remapped suite IDs target=12 precond=11, got target=%d precond=%d", suitePlans[0].TargetRecordID, suitePlans[0].PreconditionItemID)
	}
	if len(suitePlans[0].PayloadSnapshot) != 16 {
		t.Fatalf("expected self-contained 16B payload snapshot preserved without DB lookup")
	}
}

package diff

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"code-contract/internal/testutil"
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
	mockReq, mockRsp, err := crosrpc.BuildSynthesizedMockPairFrames("SyncControlService-SC", "SCQueueActionA", []byte("req"), []byte("rsp"), 1)
	if err != nil {
		t.Fatalf("BuildSynthesizedMockPairFrames failed: %v", err)
	}
	_ = mockReq

	rec343 := models.RpcRecord{ID: 343, ServiceName: "WALService", Operation: "WALRequestPeriodicScanA"}
	rec350 := models.RpcRecord{ID: 350, ServiceName: "WALService", Operation: "WALGetResultPeriodicScanA"}
	records := []models.RpcRecord{rec343, rec350}
	bindings := models.DefaultContractEventBindingTemplates()
	uid := uint32(1006)

	mockActionIDsByPrecond := map[uint64][]int32{
		343: {1000113},
	}

	// 1. precondition_item_id 不在 selected_record_ids 或在 target 之后 -> 422 EVENT_INJECTION_PLAN_INVALID
	_, err = ValidateEventInjectionPlans(EventInjectionValidationInput{
		Records:            records,
		MockActionIDs:      mockActionIDsByPrecond,
		TargetAgent:        testReadyAgent(models.ScopePrivate),
		AuthorizedForShare: false,
		ExpectedTenantUID:  &uid,
		ActualTenantUID:    &uid,
		AllowedBindings:    bindings,
		Plans: []agentproto.EventInjectionPlan{
			{
				TargetRecordID:     350,
				PreconditionItemID: 999,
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
		Records:           records,
		MockActionIDs:     mockActionIDsByPrecond,
		TargetAgent:       testReadyAgent(models.ScopePrivate),
		ExpectedTenantUID: &uid,
		ActualTenantUID:   &uid,
		AllowedBindings:   bindings,
		Plans: []agentproto.EventInjectionPlan{
			{
				TargetRecordID:     350,
				PreconditionItemID: 343,
				Topic:              "MSC_PARA_EVENT",
				PayloadSnapshot:    buildTestEventPayload16(2000999),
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
		Records:           records,
		MockActionIDs:     mockActionIDsByPrecond,
		TargetAgent:       testReadyAgent(models.ScopePrivate),
		ExpectedTenantUID: &uid,
		ActualTenantUID:   &uid,
		AllowedBindings:   bindings,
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
		ExpectedTenantUID:  &uid,
		ActualTenantUID:    &uid,
		AllowedBindings:    bindings,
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

	// 5. 租户 UID 交叉校验不一致或缺失 -> 403 EVENT_INJECTION_UID_MISMATCH (E1)
	u1, u2 := uint32(1006), uint32(1007)
	_, err = ValidateEventInjectionPlans(EventInjectionValidationInput{
		Records:           records,
		MockActionIDs:     mockActionIDsByPrecond,
		TargetAgent:       testReadyAgent(models.ScopePrivate),
		ExpectedTenantUID: &u1,
		ActualTenantUID:   &u2,
		AllowedBindings:   bindings,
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
	_, err = ValidateEventInjectionPlans(EventInjectionValidationInput{
		Records:         records,
		MockActionIDs:   mockActionIDsByPrecond,
		TargetAgent:     testReadyAgent(models.ScopePrivate),
		AllowedBindings: bindings,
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
		t.Fatalf("expected 403 %s when Expected/ActualTenantUID nil (fail-closed E1), got %v", ErrCodeEventInjectionUIDMismatch, err)
	}

	// 6. E2: 未在 contract_event_bindings 白名单注册的 topic -> 422
	_, err = ValidateEventInjectionPlans(EventInjectionValidationInput{
		Records:           records,
		MockActionIDs:     mockActionIDsByPrecond,
		TargetAgent:       testReadyAgent(models.ScopePrivate),
		ExpectedTenantUID: &uid,
		ActualTenantUID:   &uid,
		AllowedBindings:   bindings,
		Plans: []agentproto.EventInjectionPlan{
			{
				TargetRecordID:     350,
				PreconditionItemID: 343,
				Topic:              "ARBITRARY_UNBOUND_TOPIC",
				PayloadSnapshot:    buildTestEventPayload16(1000113),
				CorrelationField:   "actionId",
				CorrelationOffset:  8,
			},
		},
	})
	if !errors.As(err, &planErr) || planErr.HTTPStatus != 422 || planErr.Code != ErrCodeEventInjectionPlanInvalid {
		t.Fatalf("expected 422 %s for non-whitelisted topic (E2), got %v", ErrCodeEventInjectionPlanInvalid, err)
	}

	// 7. E4: MockActionIDs 为空时必须 fail-closed 拒绝（禁止跳过 actionId 校验）
	_, err = ValidateEventInjectionPlans(EventInjectionValidationInput{
		Records:           records,
		MockActionIDs:     map[uint64][]int32{},
		TargetAgent:       testReadyAgent(models.ScopePrivate),
		ExpectedTenantUID: &uid,
		ActualTenantUID:   &uid,
		AllowedBindings:   bindings,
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
	if !errors.As(err, &planErr) || planErr.HTTPStatus != 422 || planErr.Code != ErrCodeEventInjectionPlanInvalid {
		t.Fatalf("expected 422 %s when MockActionIDs missing (E4 fail-closed), got %v", ErrCodeEventInjectionPlanInvalid, err)
	}

	// 8. P2-2: Oneway 目标条目禁止挂载事件注入计划 -> 422
	onewayRecords := []models.RpcRecord{
		rec343,
		{ID: 351, ServiceName: "WALService", Operation: "NotifyOneway", ExchangeType: models.ExchangeOneway, ReqType: crosrpc.ReqTypeOneway},
	}
	_, err = ValidateEventInjectionPlans(EventInjectionValidationInput{
		Records:           onewayRecords,
		MockActionIDs:     mockActionIDsByPrecond,
		TargetAgent:       testReadyAgent(models.ScopePrivate),
		ExpectedTenantUID: &uid,
		ActualTenantUID:   &uid,
		AllowedBindings:   bindings,
		Plans: []agentproto.EventInjectionPlan{
			{
				TargetRecordID:     351,
				PreconditionItemID: 343,
				Topic:              "MSC_PARA_EVENT",
				PayloadSnapshot:    buildTestEventPayload16(1000113),
				CorrelationField:   "actionId",
				CorrelationOffset:  8,
			},
		},
	})
	if !errors.As(err, &planErr) || planErr.HTTPStatus != 422 || planErr.Code != ErrCodeEventInjectionPlanInvalid {
		t.Fatalf("expected 422 %s for oneway target record (P2-2), got %v", ErrCodeEventInjectionPlanInvalid, err)
	}
	_ = mockRsp
}

func TestValidateEventInjectionPlans_RejectsAgentNotReady(t *testing.T) {
	records := []models.RpcRecord{
		{ID: 10, Operation: "WALRequestPeriodicScanA"},
		{ID: 20, Operation: "WALGetResultPeriodicScanA"},
	}
	uid := uint32(1006)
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
			Records:           records,
			TargetAgent:       &models.Agent{ID: 1, Scope: models.ScopePrivate, EventChannelCapability: capJSON},
			ExpectedTenantUID: &uid,
			ActualTenantUID:   &uid,
			AllowedBindings:   models.DefaultContractEventBindingTemplates(),
			Plans:             []agentproto.EventInjectionPlan{plan},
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

	guard := func(records []models.RpcRecord, plans []agentproto.EventInjectionPlan, bindings []models.ContractEventBinding) error {
		_, err := CheckReplayCoverage(nil, 1, 1, records, bindings, plans, nil, false)
		return err
	}
	err := guard(
		[]models.RpcRecord{{ID: 20, ServiceName: "WALService", Operation: models.DefaultActionResultEntryOp}},
		nil,
		bindings,
	)
	var evErr *EventInjectionValidationError
	if !errors.As(err, &evErr) || evErr.HTTPStatus != 422 || evErr.Code != ErrCodeStatefulOpRequiresEventChain {
		t.Fatalf("expected 422 %s, got %v", ErrCodeStatefulOpRequiresEventChain, err)
	}

	if err := guard(
		[]models.RpcRecord{
			{ID: 10, Operation: "WALRequestPeriodicScanA"},
			{ID: 20, Operation: models.DefaultActionResultEntryOp},
		},
		nil,
		bindings,
	); err == nil {
		t.Fatalf("多条也应拒绝无计划重放, got %v", err)
	}
	if err := guard(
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
	missingEvtID := uint64(999999)
	snapBytes, _ := json.Marshal([]agentproto.EventInjectionPlan{
		{
			ReferenceType: "SUITE_ITEM", TargetRecordID: 12,
			PreconditionItemID: 11,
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

func TestAssignServerIdempotencyKeys_And_AuditFullSHA256AndFailures(t *testing.T) {
	evID := uint64(55)
	payload := buildTestEventPayload16(1000113)
	stamped := AssignServerIdempotencyKeys(9001, []agentproto.EventInjectionPlan{
		{
			TargetRecordID:  350,
			EventRecordID:   &evID,
			Topic:           "MSC_PARA_EVENT",
			PayloadSnapshot: payload,
			IdempotencyKey:  "client-forged-key",
		},
	})
	if stamped[0].IdempotencyKey != "9001:350:55" {
		t.Fatalf("P2-1: expected server idempotency key 9001:350:55, got %q", stamped[0].IdempotencyKey)
	}

	sum := sha256.Sum256(payload)
	wantSHA := hex.EncodeToString(sum[:])

	// E6: 完整 64 位 SHA-256 + FAILED / CANCELLED / DENIED 落审计
	logsFail := buildEventInjectionAuditLogs(nil, 9001, 7, "PRIVATE", stamped, nil, "FAILED", http.StatusInternalServerError)
	if len(logsFail) != 1 || !strings.Contains(logsFail[0].Summary, "sha256="+wantSHA) || !strings.Contains(logsFail[0].Summary, "result=FAILED") || logsFail[0].StatusCode != 500 {
		t.Fatalf("E6 FAILED audit mismatch: %+v", logsFail)
	}
	logsCancel := buildEventInjectionAuditLogs(nil, 9001, 7, "PRIVATE", stamped, nil, "CANCELLED", 499)
	if len(logsCancel) != 1 || !strings.Contains(logsCancel[0].Summary, "result=CANCELLED") || logsCancel[0].StatusCode != 499 {
		t.Fatalf("E6 CANCELLED audit mismatch: %+v", logsCancel)
	}
	logsDenied := buildEventInjectionAuditLogs(nil, 0, 7, "DENIED", stamped, nil, "DENIED_SHARED", http.StatusForbidden)
	if len(logsDenied) != 1 || !strings.Contains(logsDenied[0].Summary, "result=DENIED_SHARED") || logsDenied[0].StatusCode != 403 {
		t.Fatalf("E6 DENIED audit mismatch: %+v", logsDenied)
	}
}

func TestHydrateEventInjectionPlans_E3_S6_E6_WithIsolatedDB(t *testing.T) {
	db := testutil.SetupContractDB(t)
	pm := &models.EventPartitionManager{}
	if err := pm.EnsureParentTable(db); err != nil {
		t.Fatalf("EnsureParentTable failed: %v", err)
	}
	now := time.Now().UTC()
	if _, err := pm.EnsureDailyPartition(db, now); err != nil {
		t.Fatalf("EnsureDailyPartition failed: %v", err)
	}

	user := models.User{Username: "alice_reviewer", Email: "alice@example.com", Name: "Alice"}
	if err := db.Create(&user).Error; err != nil {
		t.Fatalf("create user failed: %v", err)
	}

	payload := buildTestEventPayload16(1000113)
	sum := sha256.Sum256(payload)
	shaHex := hex.EncodeToString(sum[:])

	rec := models.ContractEventRecord{
		OccurredAt:    now,
		ProductID:     10,
		SessionID:     200,
		Topic:         "MSC_PARA_EVENT",
		Side:          models.EventSidePub,
		PayloadBytes:  payload,
		PayloadSHA256: shaHex,
		TraceID:       "52",
	}
	if err := db.Create(&rec).Error; err != nil {
		t.Fatalf("create contract_event_record failed: %v", err)
	}

	// E3-1: 缺失 event_record_id 必须拒绝
	_, err := HydrateEventInjectionPlans(context.Background(), db, 10, 200, []agentproto.EventInjectionPlan{
		{TargetRecordID: 350, PreconditionItemID: 343, Topic: "MSC_PARA_EVENT", PayloadSnapshot: payload},
	})
	if err == nil {
		t.Fatalf("E3: expected missing event_record_id to fail")
	}

	// E3-2: 伪造载荷 (SHA-256 不匹配) 必须拒绝
	tampered := buildTestEventPayload16(9999999)
	_, err = HydrateEventInjectionPlans(context.Background(), db, 10, 200, []agentproto.EventInjectionPlan{
		{TargetRecordID: 350, PreconditionItemID: 343, EventRecordID: &rec.ID, Topic: "MSC_PARA_EVENT", PayloadSnapshot: tampered},
	})
	if err == nil {
		t.Fatalf("E3: expected tampered payload_snapshot SHA-256 mismatch to fail")
	}

	// E3-3: 跨产品 / 跨会话越权引用必须拒绝
	_, err = HydrateEventInjectionPlans(context.Background(), db, 99, 200, []agentproto.EventInjectionPlan{
		{TargetRecordID: 350, PreconditionItemID: 343, EventRecordID: &rec.ID, Topic: "MSC_PARA_EVENT"},
	})
	if err == nil {
		t.Fatalf("E3: expected cross-product event_record_id reference to fail")
	}

	// E3-4: 合法来源补齐与哈希一致校验通过
	hydrated, err := HydrateEventInjectionPlans(context.Background(), db, 10, 200, []agentproto.EventInjectionPlan{
		{TargetRecordID: 350, PreconditionItemID: 343, EventRecordID: &rec.ID, Topic: "MSC_PARA_EVENT", PayloadSnapshot: payload},
	})
	if err != nil || len(hydrated) != 1 || hydrated[0].RecordedTraceID != 52 {
		t.Fatalf("expected valid hydration with traceId=52, got err=%v hydrated=%+v", err, hydrated)
	}

	// S6: 版本优先加载绑定 (version_id=5 优先于 version_id=0)
	bGlobal := models.ContractEventBinding{
		ProductID: 10, VersionID: 0, Topic: "MSC_PARA_EVENT",
		CorrelationField: "actionId", CorrelationOffset: 8, EntryOperation: "WALGetResultPeriodicScanA",
		Description: "global", Enabled: true,
	}
	bV5 := models.ContractEventBinding{
		ProductID: 10, VersionID: 5, Topic: "MSC_PARA_EVENT",
		CorrelationField: "actionId", CorrelationOffset: 8, EntryOperation: "WALGetResultPeriodicScanA",
		Description: "v5-override", Enabled: true,
	}
	if err := db.Create(&bGlobal).Error; err != nil {
		t.Fatalf("create global binding failed: %v", err)
	}
	if err := db.Create(&bV5).Error; err != nil {
		t.Fatalf("create v5 binding failed: %v", err)
	}
	activeV5, err := models.EffectiveEventBindings(db, 10, 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(activeV5) != 1 || activeV5[0].Description != "v5-override" {
		t.Fatalf("S6: expected version_id=5 binding to override global, got %+v", activeV5)
	}

	// E6: 审计日志解析真实用户名
	auditLogs := buildEventInjectionAuditLogs(db, 9001, user.ID, "PRIVATE", hydrated, nil, "DISPATCHED", http.StatusOK)
	if len(auditLogs) != 1 || auditLogs[0].Username != "alice_reviewer" {
		t.Fatalf("E6: expected real username alice_reviewer, got %+v", auditLogs)
	}
}

func TestWalkActionIDFields_NestedSCQueueActionRepAndBounds(t *testing.T) {
	raw := `{
		"actionIds": {
			"actionIds": [1000026, 1000027, 1000026, 12.5, 3000000000],
			"ret": 0
		},
		"nested": {
			"actionIds": [
				{"actionId": 1000028},
				{"action_ids": ["1000029", "invalid", "3000000001"]}
			]
		}
	}`
	var doc any
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	seen := make(map[int32]bool)
	var got []int32
	walkActionIDFields(doc, func(id int32) {
		if !seen[id] {
			seen[id] = true
			got = append(got, id)
		}
	})
	sort.Slice(got, func(i, j int) bool { return got[i] < got[j] })
	want := []int32{1000026, 1000027, 1000028, 1000029}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("walkActionIDFields got %v, want %v", got, want)
	}
}

func TestGoldenEventExecutionOrder(t *testing.T) {
	records, _ := BuildGoldenSuiteEventPlans([]models.GoldenSuiteItem{{ID: 22, OrderNo: 1, RawReqPacket: []byte{42}}, {ID: 11, OrderNo: 2}})
	if records[0].ID != 22 || records[0].SeqNo != 1 || records[1].SeqNo != 2 || len(records[0].RawReqPacket) != 1 {
		t.Fatalf("编排序号与原始帧未保留: %+v", records)
	}
}

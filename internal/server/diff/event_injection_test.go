package diff

import (
	"encoding/binary"
	"errors"
	"testing"

	"code-contract/models"
	"code-contract/pkg/agentproto"
	"code-contract/pkg/crosrpc"
)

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
		TargetAgent:        &models.Agent{ID: 1, Scope: models.ScopePrivate},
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
		TargetAgent:   &models.Agent{ID: 1, Scope: models.ScopePrivate},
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
		TargetAgent:   &models.Agent{ID: 1, Scope: models.ScopePrivate},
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
		TargetAgent:        &models.Agent{ID: 1, Scope: models.ScopeShared},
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
		TargetAgent:       &models.Agent{ID: 1, Scope: models.ScopePrivate},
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

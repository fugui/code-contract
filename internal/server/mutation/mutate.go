package mutation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"code-contract/internal/server/decoder"
	"code-contract/internal/server/diff"
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"code-contract/pkg/crosrpc"

	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// MutateGoldenItemInput 保存全新 MUTATED 派生黄金用例的请求输入。
type MutateGoldenItemInput struct {
	SuiteID             *uint64                         `json:"suite_id"`
	NewSuite            *NewGoldenSuiteDTO              `json:"new_suite"`
	SourceType          string                          `json:"source_type" binding:"required"`
	SourceID            uint64                          `json:"source_id" binding:"required"`
	Name                string                          `json:"name" binding:"required"`
	ItemStatus          string                          `json:"item_status"`
	VerificationMode    string                          `json:"verification_mode"`
	AdoptedReplayItemID *uint64                         `json:"adopted_replay_item_id"`
	AssertionRulesJSON  []models.AssertionRule          `json:"assertion_rules_json"`
	ReqPayloadJSON      json.RawMessage                 `json:"req_payload_json" binding:"required"`
	ScopedMockOverrides []agentproto.MockRuleDownstream `json:"scoped_mock_overrides"`
	ScopedMockMutations []diff.StructuredMockMutation   `json:"scoped_mock_mutations"`
	StrictMockMatch     bool                            `json:"strict_mock_match"`
	MaskRulesJSON       []models.MaskRule               `json:"mask_rules_json"`
}

// MutateGoldenSuiteResult 保存派生黄金用例结果。
type MutateGoldenSuiteResult struct {
	Suite models.GoldenSuite
	Item  models.GoldenSuiteItem
}

// UpdateGoldenSuiteItemMutationInput 二次编辑 MUTATED 用例的请求输入。
type UpdateGoldenSuiteItemMutationInput struct {
	Name                string                          `json:"name"`
	ItemStatus          string                          `json:"item_status"`
	VerificationMode    string                          `json:"verification_mode"`
	AdoptedReplayItemID *uint64                         `json:"adopted_replay_item_id"`
	AssertionRulesJSON  []models.AssertionRule          `json:"assertion_rules_json"`
	ReqPayloadJSON      json.RawMessage                 `json:"req_payload_json" binding:"required"`
	ScopedMockOverrides []agentproto.MockRuleDownstream `json:"scoped_mock_overrides"`
	ScopedMockMutations []diff.StructuredMockMutation   `json:"scoped_mock_mutations"`
	StrictMockMatch     *bool                           `json:"strict_mock_match"`
	MaskRulesJSON       []models.MaskRule               `json:"mask_rules_json"`
}

// UpdateGoldenSuiteItemMutationResult 二次编辑 MUTATED 用例结果。
type UpdateGoldenSuiteItemMutationResult struct {
	BeforeSummary models.GoldenSuiteItemSummary
	Item          models.GoldenSuiteItem
}

// BatchUpdateStatusInput 批量变更黄金用例状态的输入。
type BatchUpdateStatusInput struct {
	ItemIDs           []uint64 `json:"item_ids" binding:"required"`
	TargetStatus      string   `json:"target_status" binding:"required"`
	AdoptReplayTaskID *uint64  `json:"adopt_replay_task_id"`
}

// BatchUpdateStatusResult 批量变更黄金用例状态的结果。
type BatchUpdateStatusResult struct {
	Suite          models.GoldenSuite
	TargetStatus   string
	ActiveCount    int
	DraftCount     int
	UpdatedSummary []models.GoldenSuiteItemSummary
}

// MutateGoldenSuite 在事务内校验并持久化全新的 MUTATED 派生黄金用例。
func MutateGoldenSuite(ctx context.Context, db *gorm.DB, dec *decoder.Registry, productID uint, actor Actor, req MutateGoldenItemInput) (*MutateGoldenSuiteResult, error) {
	verMode, vmErr := NormalizeVerificationMode(req.VerificationMode, models.VerificationModeBaselineDiff)
	if vmErr != nil {
		return nil, NewHTTPServiceError(http.StatusBadRequest, vmErr.Error())
	}

	snap, err := LoadWorkbenchSeedSnapshot(ctx, db, dec, productID, req.SourceType, req.SourceID, actor)
	if err != nil {
		return nil, err
	}

	var targetSuite models.GoldenSuite
	creatingNewSuite := false
	var targetArchProcID uint64
	if req.SuiteID != nil && *req.SuiteID > 0 {
		if err := applyProductScope(db.WithContext(ctx), productID).First(&targetSuite, *req.SuiteID).Error; err != nil {
			return nil, NewHTTPServiceError(http.StatusNotFound, "目标黄金契约套件不存在")
		}
		if snap.ArchProcessID > 0 && targetSuite.ArchProcessID != snap.ArchProcessID {
			return nil, NewHTTPServiceError(http.StatusBadRequest, "种子来源所属架构进程与目标套件不一致")
		}
		targetArchProcID = targetSuite.ArchProcessID
	} else if req.NewSuite != nil {
		creatingNewSuite = true
		if req.NewSuite.ArchProcessID == 0 {
			req.NewSuite.ArchProcessID = snap.ArchProcessID
		}
		if req.NewSuite.ArchProcessID == 0 {
			return nil, NewHTTPServiceError(http.StatusBadRequest, "新建套件必须指定 arch_process_id")
		}
		if snap.ArchProcessID > 0 && req.NewSuite.ArchProcessID != snap.ArchProcessID {
			return nil, NewHTTPServiceError(http.StatusBadRequest, "种子来源所属架构进程与新建套件不一致")
		}
		var ap models.ArchProcess
		if err := applyProductScope(db.WithContext(ctx), productID).First(&ap, req.NewSuite.ArchProcessID).Error; err != nil {
			return nil, NewHTTPServiceError(http.StatusNotFound, "指定的架构进程不存在或不属于当前产品")
		}
		var existingCount int64
		applyProductScope(db.WithContext(ctx).Model(&models.GoldenSuite{}), productID).
			Where("code = ?", req.NewSuite.Code).Count(&existingCount)
		if existingCount > 0 {
			return nil, NewHTTPServiceError(http.StatusConflict, fmt.Sprintf("套件编码 [%s] 已被占用", req.NewSuite.Code))
		}
		targetArchProcID = req.NewSuite.ArchProcessID
	} else {
		return nil, NewHTTPServiceError(http.StatusBadRequest, "必须提供 suite_id 或 new_suite 参数")
	}

	itemStatus, stErr := ResolveNewGoldenItemStatus(req.ItemStatus, CanManageGoldenSuiteActiveItems(ctx, db, targetArchProcID, actor), true)
	if stErr != nil {
		return nil, stErr
	}

	effPID := productID
	if effPID == 0 {
		effPID = snap.ProductID
	}
	built, bErr := diff.ValidateAndRebuildMutationSeed(
		dec,
		effPID,
		snap.ServiceName,
		snap.Operation,
		snap.RawReqPacket,
		snap.IsTruncated,
		snap.ExchangeType,
		req.ReqPayloadJSON,
	)
	if bErr != nil {
		return nil, bErr
	}

	effectiveMocks := snap.ScopedMocks
	if req.ScopedMockOverrides != nil {
		effectiveMocks = req.ScopedMockOverrides
	}
	allPatches := append([]models.MutationPatch{}, built.Patches...)
	if len(req.ScopedMockMutations) > 0 {
		mutMocks, mockPatches, mErr := diff.ApplyStructuredMockMutations(dec, effPID, effectiveMocks, req.ScopedMockMutations)
		if mErr != nil {
			return nil, mErr
		}
		effectiveMocks = mutMocks
		allPatches = append(allPatches, mockPatches...)
	}
	if err := diff.ValidateMutationPatches(allPatches); err != nil {
		return nil, err
	}
	reqFingerprint := diff.ComputeMutationReqFingerprint(built.MutatedPayload, effectiveMocks)

	rawRspPacket, baselineStatus, rspSegCount, oracleErr := ResolveMutationOracleForSave(
		ctx,
		db,
		dec,
		effPID,
		targetArchProcID,
		snap.ServiceName,
		snap.Operation,
		itemStatus,
		verMode,
		reqFingerprint,
		req.AdoptedReplayItemID,
		req.AssertionRulesJSON,
		actor,
	)
	if oracleErr != nil {
		return nil, oracleErr
	}

	scopedMocksJSON, err := json.Marshal(effectiveMocks)
	if err != nil {
		return nil, NewHTTPServiceError(http.StatusInternalServerError, "序列化 ScopedMocks 失败: "+err.Error())
	}
	egressEPsJSON, err := json.Marshal(snap.EgressEndpoints)
	if err != nil {
		egressEPsJSON = []byte("[]")
	}
	csgSnapsJSON, err := json.Marshal(snap.CSGSnapshots)
	if err != nil || len(snap.CSGSnapshots) == 0 {
		csgSnapsJSON = []byte("[]")
	}
	patchesJSON, err := json.Marshal(allPatches)
	if err != nil || len(allPatches) == 0 {
		patchesJSON = []byte("[]")
	}
	assertionsJSON, err := json.Marshal(req.AssertionRulesJSON)
	if err != nil || len(req.AssertionRulesJSON) == 0 {
		assertionsJSON = []byte("[]")
	}
	masksJSON, err := json.Marshal(req.MaskRulesJSON)
	if err != nil || len(req.MaskRulesJSON) == 0 {
		masksJSON = []byte("[]")
	}

	now := time.Now()
	var createdItem models.GoldenSuiteItem
	txErr := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if creatingNewSuite {
			version := strings.TrimSpace(req.NewSuite.Version)
			if version == "" {
				version = "v1.0.0"
			}
			suiteIgnoresJSON, mErr := json.Marshal(req.NewSuite.ExtraIgnorePaths)
			if mErr != nil || len(req.NewSuite.ExtraIgnorePaths) == 0 {
				suiteIgnoresJSON = []byte("[]")
			}
			targetSuite = models.GoldenSuite{
				ProductID:        productID,
				Code:             req.NewSuite.Code,
				Name:             req.NewSuite.Name,
				ArchProcessID:    req.NewSuite.ArchProcessID,
				Version:          version,
				Status:           models.GoldenSuiteStatusActive,
				ExtraIgnorePaths: datatypes.JSON(suiteIgnoresJSON),
				Description:      req.NewSuite.Description,
				CreatedBy:        actor.UserID,
				CreatedAt:        now,
				UpdatedAt:        now,
			}
			if err := tx.Create(&targetSuite).Error; err != nil {
				return err
			}
		}

		nextOrder, err := AllocateNextOrderNoLocked(tx, targetSuite.ID)
		if err != nil {
			return err
		}

		parentEventSnaps := datatypes.JSON([]byte("[]"))
		if snap.ParentItemID != nil && *snap.ParentItemID > 0 {
			var parentItem models.GoldenSuiteItem
			if pErr := tx.Select("id, event_injection_snapshots").First(&parentItem, *snap.ParentItemID).Error; pErr == nil && len(parentItem.EventInjectionSnapshots) > 0 {
				parentEventSnaps = parentItem.EventInjectionSnapshots
			}
		}

		createdItem = models.GoldenSuiteItem{
			SuiteID:                 targetSuite.ID,
			OrderNo:                 nextOrder,
			Name:                    strings.TrimSpace(req.Name),
			SourceSessionID:         snap.SessionID,
			SourceRecordID:          snap.RecordID,
			ServiceName:             snap.ServiceName,
			Operation:               snap.Operation,
			BaselineStatus:          models.U64Numeric(baselineStatus),
			RspSegCount:             rspSegCount,
			RawReqPacket:            built.RebuiltReqFrame,
			RawRspPacket:            rawRspPacket,
			ScopedMocks:             datatypes.JSON(scopedMocksJSON),
			EgressEndpoints:         datatypes.JSON(egressEPsJSON),
			CSGSnapshots:            datatypes.JSON(csgSnapsJSON),
			MaskRulesJSON:           datatypes.JSON(masksJSON),
			EventInjectionSnapshots: parentEventSnaps,
			OriginType:              models.GoldenItemOriginMutated,
			ItemStatus:              itemStatus,
			ParentItemID:            snap.ParentItemID,
			MutationPatchJSON:       datatypes.JSON(patchesJSON),
			VerificationMode:        verMode,
			AssertionRulesJSON:      datatypes.JSON(assertionsJSON),
			StrictMockMatch:         req.StrictMockMatch,
			CreatedBy:               actor.UserID,
			CreatedAt:               now,
			UpdatedAt:               now,
		}
		if err := tx.Create(&createdItem).Error; err != nil {
			return err
		}
		if itemStatus == models.GoldenItemStatusDraft {
			return nil
		}
		activeCount, err := RefreshSuiteActiveItemCountTx(tx, dec, targetSuite.ID)
		if err != nil {
			return err
		}
		targetSuite.ItemCount = activeCount
		return nil
	})
	if txErr != nil {
		if errors.Is(txErr, gorm.ErrRecordNotFound) {
			return nil, NewHTTPServiceError(http.StatusNotFound, "目标黄金契约套件不存在")
		}
		return nil, txErr
	}

	return &MutateGoldenSuiteResult{
		Suite: targetSuite,
		Item:  createdItem,
	}, nil
}

// UpdateGoldenSuiteItemMutation 二次编辑已存在的 MUTATED 派生黄金用例。
func UpdateGoldenSuiteItemMutation(ctx context.Context, db *gorm.DB, dec *decoder.Registry, productID uint, suiteID, itemID uint64, actor Actor, req UpdateGoldenSuiteItemMutationInput) (*UpdateGoldenSuiteItemMutationResult, error) {
	var suite models.GoldenSuite
	if err := applyProductScope(db.WithContext(ctx), productID).First(&suite, suiteID).Error; err != nil {
		return nil, NewHTTPServiceError(http.StatusNotFound, "黄金契约套件不存在")
	}
	var item models.GoldenSuiteItem
	if err := db.WithContext(ctx).Where("suite_id = ? AND id = ?", suiteID, itemID).First(&item).Error; err != nil {
		return nil, NewHTTPServiceError(http.StatusNotFound, "黄金契约用例不存在")
	}

	if item.OriginType == models.GoldenItemOriginRecorded {
		return nil, NewCodedHTTPServiceError(
			http.StatusUnprocessableEntity,
			"RECORDED_ITEM_IMMUTABLE",
			"原生 RECORDED 黄金用例二进制帧只读，禁止通过变异接口修改；请使用“克隆并改参”或常规元数据接口",
		)
	}

	targetStatus, stErr := NormalizeMutatedItemStatus(req.ItemStatus, item.ItemStatus)
	if stErr != nil {
		return nil, NewHTTPServiceError(http.StatusBadRequest, stErr.Error())
	}
	verMode, vmErr := NormalizeVerificationMode(req.VerificationMode, item.VerificationMode)
	if vmErr != nil {
		return nil, NewHTTPServiceError(http.StatusBadRequest, vmErr.Error())
	}

	if item.ItemStatus != models.GoldenItemStatusDraft || targetStatus != models.GoldenItemStatusDraft {
		if !CanManageGoldenSuiteActiveItems(ctx, db, suite.ArchProcessID, actor) {
			return nil, NewHTTPServiceError(http.StatusForbidden, "需要团队基线维护权限才能修改生效或停用的用例")
		}
	} else if item.CreatedBy != actor.UserID && !CanManageGoldenSuiteActiveItems(ctx, db, suite.ArchProcessID, actor) {
		return nil, NewHTTPServiceError(http.StatusForbidden, "无权编辑他人未激活的草稿用例")
	}

	effPID := productID
	if effPID == 0 {
		effPID = suite.ProductID
	}
	built, bErr := diff.ValidateAndRebuildMutationSeed(
		dec,
		effPID,
		item.ServiceName,
		item.Operation,
		item.RawReqPacket,
		false,
		models.ExchangeUnary,
		req.ReqPayloadJSON,
	)
	if bErr != nil {
		return nil, bErr
	}

	patches := built.Patches
	if item.ParentItemID != nil && *item.ParentItemID > 0 {
		var parent models.GoldenSuiteItem
		if pErr := db.WithContext(ctx).First(&parent, *item.ParentItemID).Error; pErr == nil {
			parentJSON, _ := DecodePacketPayloadToRawJSON(dec, effPID, parent.ServiceName, parent.Operation, crosrpc.MsgTypeReq, parent.RawReqPacket)
			patches = decoder.ComputeMutationPatches(parentJSON, req.ReqPayloadJSON)
		}
	}

	var currentMocks []agentproto.MockRuleDownstream
	if len(item.ScopedMocks) > 0 {
		if uErr := json.Unmarshal(item.ScopedMocks, &currentMocks); uErr != nil {
			currentMocks = nil
		}
	}
	effectiveMocks := currentMocks
	if req.ScopedMockOverrides != nil {
		effectiveMocks = req.ScopedMockOverrides
	}
	if len(req.ScopedMockMutations) > 0 {
		mutMocks, mockPatches, mErr := diff.ApplyStructuredMockMutations(dec, effPID, effectiveMocks, req.ScopedMockMutations)
		if mErr != nil {
			return nil, mErr
		}
		effectiveMocks = mutMocks
		patches = append(patches, mockPatches...)
	}
	if err := diff.ValidateMutationPatches(patches); err != nil {
		return nil, err
	}
	newFingerprint := diff.ComputeMutationReqFingerprint(built.MutatedPayload, effectiveMocks)

	var prevPayload []byte
	if parsedPrev, pErr := crosrpc.ParsePacket(item.RawReqPacket); pErr == nil && parsedPrev != nil && len(item.RawReqPacket) >= parsedPrev.PayloadOffset {
		prevPayload = item.RawReqPacket[parsedPrev.PayloadOffset:]
	}
	prevFingerprint := diff.ComputeMutationReqFingerprint(prevPayload, currentMocks)

	rawRspPacket := item.RawRspPacket
	if rawRspPacket == nil {
		rawRspPacket = []byte{}
	}
	baselineStatus := uint64(item.BaselineStatus)
	rspSegCount := item.RspSegCount
	if rspSegCount <= 0 {
		rspSegCount = 1
	}

	switch verMode {
	case models.VerificationModeBaselineDiff:
		if req.AdoptedReplayItemID != nil && *req.AdoptedReplayItemID > 0 {
			adoptedRsp, adoptedSt, adoptedSegs, aErr := VerifyAndAdoptReplayItem(
				ctx,
				db,
				effPID,
				suite.ArchProcessID,
				item.ServiceName,
				item.Operation,
				newFingerprint,
				*req.AdoptedReplayItemID,
				actor,
			)
			if aErr != nil {
				return nil, aErr
			}
			rawRspPacket = adoptedRsp
			baselineStatus = adoptedSt
			rspSegCount = adoptedSegs
		} else if targetStatus == models.GoldenItemStatusDraft && (len(item.RawRspPacket) == 0 || newFingerprint != prevFingerprint) {
			rawRspPacket = []byte{}
			baselineStatus = 0
		} else if newFingerprint != prevFingerprint || len(item.RawRspPacket) == 0 {
			return nil, &diff.MutationValidationError{
				Code:    diff.ErrCodeFingerprintMismatch,
				Message: "入参或下游 Mock 已变更且未提供匹配当前载荷的新试跑采纳回执，请先试跑再保存",
			}
		}
	case models.VerificationModeAssertionOnly:
		var rules []models.AssertionRule
		if req.AssertionRulesJSON != nil {
			rules = req.AssertionRulesJSON
		} else if len(item.AssertionRulesJSON) > 0 {
			if uErr := json.Unmarshal(item.AssertionRulesJSON, &rules); uErr != nil {
				rules = nil
			}
		}
		if vErr := diff.ValidateAssertionRules(dec, effPID, item.ServiceName, item.Operation, rules); vErr != nil {
			return nil, vErr
		}
		rawRspPacket = []byte{}
		baselineStatus = 0
		rspSegCount = 1
	}

	beforeSummary := item.ToSummary()
	if strings.TrimSpace(req.Name) != "" {
		item.Name = strings.TrimSpace(req.Name)
	}
	item.ItemStatus = targetStatus
	item.VerificationMode = verMode
	item.RawReqPacket = built.RebuiltReqFrame
	item.RawRspPacket = rawRspPacket
	item.BaselineStatus = models.U64Numeric(baselineStatus)
	item.RspSegCount = rspSegCount

	if smBytes, mErr := json.Marshal(effectiveMocks); mErr == nil {
		item.ScopedMocks = datatypes.JSON(smBytes)
	}
	if pBytes, mErr := json.Marshal(patches); mErr == nil {
		item.MutationPatchJSON = datatypes.JSON(pBytes)
	}
	if req.AssertionRulesJSON != nil {
		if aBytes, mErr := json.Marshal(req.AssertionRulesJSON); mErr == nil {
			item.AssertionRulesJSON = datatypes.JSON(aBytes)
		}
	}
	if req.StrictMockMatch != nil {
		item.StrictMockMatch = *req.StrictMockMatch
	}
	if req.MaskRulesJSON != nil {
		if mrBytes, mErr := json.Marshal(req.MaskRulesJSON); mErr == nil {
			item.MaskRulesJSON = datatypes.JSON(mrBytes)
		}
	}
	item.UpdatedAt = time.Now()

	txErr := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := CheckGoldenEdit(tx, actor, &item, beforeSummary.ItemStatus, targetStatus); err != nil {
			return err
		}
		if err := tx.Save(&item).Error; err != nil {
			return err
		}
		if targetStatus == models.GoldenItemStatusDraft && beforeSummary.ItemStatus == models.GoldenItemStatusDraft {
			return nil
		}
		_, err := RefreshSuiteActiveItemCountTx(tx, dec, suite.ID)
		return err
	})
	if txErr != nil {
		return nil, txErr
	}

	return &UpdateGoldenSuiteItemMutationResult{
		BeforeSummary: beforeSummary,
		Item:          item,
	}, nil
}

// ResolveMutationOracleForSave 依据校验模式与目标状态解析保存时使用的基线应答或校验断言规则。
func ResolveMutationOracleForSave(
	ctx context.Context,
	db *gorm.DB,
	dec *decoder.Registry,
	productID uint,
	archProcID uint64,
	serviceName, operation string,
	itemStatus, verMode, expectedFingerprint string,
	adoptedReplayItemID *uint64,
	assertionRules []models.AssertionRule,
	actor Actor,
) ([]byte, uint64, int, error) {
	switch verMode {
	case models.VerificationModeBaselineDiff:
		if adoptedReplayItemID == nil || *adoptedReplayItemID == 0 {
			if itemStatus == models.GoldenItemStatusDraft {
				return []byte{}, 0, 1, nil
			}
			return nil, 0, 1, &diff.MutationValidationError{
				Code:    diff.ErrCodeFingerprintMismatch,
				Message: "BASELINE_DIFF 模式保存 ACTIVE 用例前必须先执行单包试跑并采纳有效响应 (adopted_replay_item_id)",
			}
		}
		return VerifyAndAdoptReplayItem(ctx, db, productID, archProcID, serviceName, operation, expectedFingerprint, *adoptedReplayItemID, actor)

	case models.VerificationModeAssertionOnly:
		if err := diff.ValidateAssertionRules(dec, productID, serviceName, operation, assertionRules); err != nil {
			return nil, 0, 1, err
		}
		return []byte{}, 0, 1, nil

	default:
		return nil, 0, 1, fmt.Errorf("400 Bad Request: 未知校验模式 %s", verMode)
	}
}

// VerifyAndAdoptReplayItem 校验指定试跑条目归属、状态与指纹一致性并采纳其原始应答报文。
func VerifyAndAdoptReplayItem(
	ctx context.Context,
	db *gorm.DB,
	productID uint,
	archProcID uint64,
	serviceName, operation string,
	expectedFingerprint string,
	replayItemID uint64,
	actor Actor,
) ([]byte, uint64, int, error) {
	var rItem models.ReplayItem
	if err := db.WithContext(ctx).First(&rItem, replayItemID).Error; err != nil {
		return nil, 0, 1, &diff.MutationValidationError{
			Code:    diff.ErrCodeFingerprintMismatch,
			Message: "指定采纳的试跑记录条目不存在",
		}
	}
	var rTask models.ReplayTask
	if err := db.WithContext(ctx).First(&rTask, rItem.TaskID).Error; err != nil {
		return nil, 0, 1, &diff.MutationValidationError{
			Code:    diff.ErrCodeFingerprintMismatch,
			Message: "指定采纳的试跑任务不存在",
		}
	}

	if (productID > 0 && rTask.ProductID != productID) || (!actor.IsAdmin && rTask.OwnerID != actor.UserID && rTask.TriggerSource != models.TriggerSourceCIGate) {
		return nil, 0, 1, &diff.MutationValidationError{
			Code:    diff.ErrCodeFingerprintMismatch,
			Message: "无权采纳跨产品或他人私有试跑结果",
		}
	}
	if rItem.ResultStatus != models.ReplayResultPass || len(rItem.RawActualPacket) == 0 {
		return nil, 0, 1, &diff.MutationValidationError{
			Code:    diff.ErrCodeFingerprintMismatch,
			Message: fmt.Sprintf("仅允许采纳 PASS 且已捕获有效应答的试跑记录 (当前状态: %s)", rItem.ResultStatus),
		}
	}
	if rItem.ServiceName != serviceName || rItem.Operation != operation || (archProcID > 0 && rTask.ArchProcessID != archProcID) {
		return nil, 0, 1, &diff.MutationValidationError{
			Code:    diff.ErrCodeFingerprintMismatch,
			Message: "采纳的试跑记录与目标接口或架构进程不匹配",
		}
	}
	if rItem.ReqFingerprint == "" || rItem.ReqFingerprint != expectedFingerprint {
		return nil, 0, 1, &diff.MutationValidationError{
			Code:    diff.ErrCodeFingerprintMismatch,
			Message: "待保存请求载荷或下游 Mock 与该次试跑指纹不一致，请重新执行试跑后再保存",
		}
	}

	copied := make([]byte, len(rItem.RawActualPacket))
	copy(copied, rItem.RawActualPacket)
	segCount := 1
	if frames, err := crosrpc.SplitFrames(copied); err == nil && len(frames) > 1 {
		segCount = len(frames)
	}
	return copied, uint64(rItem.ActualStatus), segCount, nil
}

// BatchUpdateGoldenSuiteItemStatus 在套件行锁事务内批量转正、降级或停用黄金用例。
func BatchUpdateGoldenSuiteItemStatus(ctx context.Context, db *gorm.DB, dec *decoder.Registry, productID uint, suiteID uint64, actor Actor, req BatchUpdateStatusInput) (*BatchUpdateStatusResult, error) {
	if len(req.ItemIDs) == 0 {
		return nil, NewHTTPServiceError(http.StatusBadRequest, "请指定有效的 item_ids 与 target_status")
	}
	targetStatus := strings.ToUpper(strings.TrimSpace(req.TargetStatus))
	if targetStatus != models.GoldenItemStatusActive &&
		targetStatus != models.GoldenItemStatusDraft &&
		targetStatus != models.GoldenItemStatusDisabled {
		return nil, NewHTTPServiceError(http.StatusBadRequest, fmt.Sprintf("非法的目标状态 %s", req.TargetStatus))
	}

	suite, findErr := findGoldenSuiteInProduct(db.WithContext(ctx), productID, suiteID)
	if findErr != nil {
		return nil, NewHTTPServiceError(http.StatusNotFound, "黄金契约套件不存在")
	}

	var updatedItems []models.GoldenSuiteItem
	var newActiveCount, newDraftCount int
	txErr := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var lockedSuite models.GoldenSuite
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&lockedSuite, suite.ID).Error; err != nil {
			return err
		}

		var items []models.GoldenSuiteItem
		if err := tx.Where("suite_id = ? AND id IN ?", suite.ID, req.ItemIDs).Find(&items).Error; err != nil {
			return err
		}
		if len(items) != len(req.ItemIDs) {
			return errors.New("400 Bad Request: 存在重复或不属于本套件的用例")
		}

		if !CanManageGoldenSuiteActiveItems(ctx, tx, lockedSuite.ArchProcessID, actor) {
			return ErrGoldenForbidden
		}
		for i := range items {
			it := &items[i]
			if targetStatus == models.GoldenItemStatusActive {
				verMode := it.VerificationMode
				if verMode == "" {
					verMode = models.VerificationModeBaselineDiff
				}
				switch verMode {
				case models.VerificationModeAssertionOnly:
					var rules []models.AssertionRule
					if len(it.AssertionRulesJSON) > 0 {
						if uErr := json.Unmarshal(it.AssertionRulesJSON, &rules); uErr != nil {
							return &diff.MutationValidationError{Code: diff.ErrCodeSchemaValidationFailed, Message: "断言规则 JSON 非法"}
						}
					}
					if vErr := diff.ValidateAssertionRules(dec, productID, it.ServiceName, it.Operation, rules); vErr != nil {
						return vErr
					}
				case models.VerificationModeBaselineDiff:
					if len(it.RawRspPacket) > 0 {
						// 已有合法基线应答，可直接转正
					} else if req.AdoptReplayTaskID != nil && *req.AdoptReplayTaskID > 0 {
						var rItem models.ReplayItem
						if findRErr := tx.Where("task_id = ? AND suite_item_id = ?", *req.AdoptReplayTaskID, it.ID).First(&rItem).Error; findRErr != nil {
							return &diff.MutationValidationError{
								Code:    diff.ErrCodeFingerprintMismatch,
								Message: fmt.Sprintf("草稿 [%s] 在试跑任务 #%d 中无执行记录，禁止转正为 ACTIVE", it.Name, *req.AdoptReplayTaskID),
							}
						}
						if rItem.ResultStatus != models.ReplayResultPass || len(rItem.RawActualPacket) == 0 {
							return &diff.MutationValidationError{
								Code:    diff.ErrCodeFingerprintMismatch,
								Message: fmt.Sprintf("草稿 [%s] 试跑结果非 PASS 或缺少应答包 (状态: %s)", it.Name, rItem.ResultStatus),
							}
						}
						expectedFP := diff.ComputeGoldenItemFingerprint(*it)
						if rItem.ReqFingerprint == "" || rItem.ReqFingerprint != expectedFP {
							return &diff.MutationValidationError{
								Code:    diff.ErrCodeFingerprintMismatch,
								Message: fmt.Sprintf("草稿 [%s] 入参或 Mock 指纹与试跑记录不一致，请重新试跑", it.Name),
							}
						}
						copied := make([]byte, len(rItem.RawActualPacket))
						copy(copied, rItem.RawActualPacket)
						segCount := 1
						if frames, fErr := crosrpc.SplitFrames(copied); fErr == nil && len(frames) > 1 {
							segCount = len(frames)
						}
						it.RawRspPacket = copied
						it.BaselineStatus = rItem.ActualStatus
						it.RspSegCount = segCount
					} else {
						return &diff.MutationValidationError{
							Code:    diff.ErrCodeFingerprintMismatch,
							Message: fmt.Sprintf("草稿 [%s] 缺少有效基线响应，请先批量试跑并传入 adopt_replay_task_id 或改用 ASSERTION_ONLY", it.Name),
						}
					}
				}
			}

			it.ItemStatus = targetStatus
			if uErr := tx.Save(it).Error; uErr != nil {
				return uErr
			}
			updatedItems = append(updatedItems, *it)
		}

		cnt, cntErr := RefreshSuiteActiveItemCountTx(tx, dec, suite.ID)
		if cntErr != nil {
			return cntErr
		}
		newActiveCount = cnt
		var draftCnt int64
		if err := tx.Model(&models.GoldenSuiteItem{}).
			Where("suite_id = ? AND item_status = ?", suite.ID, models.GoldenItemStatusDraft).
			Count(&draftCnt).Error; err != nil {
			return err
		}
		newDraftCount = int(draftCnt)
		return nil
	})
	if txErr != nil {
		return nil, txErr
	}

	summaries := make([]models.GoldenSuiteItemSummary, 0, len(updatedItems))
	for _, it := range updatedItems {
		summaries = append(summaries, it.ToSummary())
	}

	return &BatchUpdateStatusResult{
		Suite:          *suite,
		TargetStatus:   targetStatus,
		ActiveCount:    newActiveCount,
		DraftCount:     newDraftCount,
		UpdatedSummary: summaries,
	}, nil
}

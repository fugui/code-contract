package mutation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"code-contract/internal/server/callgraph"
	"code-contract/internal/server/decoder"
	"code-contract/internal/server/diff"
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"code-contract/pkg/crosrpc"

	"gorm.io/gorm"
)

// WorkbenchSeedSnapshot 变异工作台统一的种子快照抽象（兼容 RECORD 与 SUITE_ITEM）。
type WorkbenchSeedSnapshot struct {
	SourceType       string
	ProductID        uint
	ArchProcessID    uint64
	SessionID        *uint64
	RecordID         *uint64
	SuiteID          *uint64
	ParentItemID     *uint64
	ServiceName      string
	Operation        string
	ExchangeType     string
	IsTruncated      bool
	RawReqPacket     []byte
	RawRspPacket     []byte
	BaselineStatus   uint64
	ScopedMocks      []agentproto.MockRuleDownstream
	CSGSnapshots     []agentproto.CSGSnapshotRecord
	EgressEndpoints  []agentproto.DownstreamEndpoint
	SeedJSON         []byte
	SeedHasUnknown   bool
	StrictMockMatch  bool
	MutationPatches  []models.MutationPatch
	VerificationMode string
	AssertionRules   []models.AssertionRule
}

// PreviewMutationInput 变异工作台预演输入。
type PreviewMutationInput struct {
	SourceType          string                          `json:"source_type" binding:"required"`
	SourceID            uint64                          `json:"source_id" binding:"required"`
	ReqPayloadJSON      json.RawMessage                 `json:"req_payload_json" binding:"required"`
	ScopedMockOverrides []agentproto.MockRuleDownstream `json:"scoped_mock_overrides"`
	ScopedMockMutations []diff.StructuredMockMutation   `json:"scoped_mock_mutations"`
}

// PreviewMutationResult 变异工作台预演输出。
type PreviewMutationResult struct {
	ReqPayloadBytes    int                             `json:"req_payload_bytes"`
	ReqPayloadSHA256   string                          `json:"req_payload_sha256"`
	ReqFingerprint     string                          `json:"req_fingerprint"`
	MutationPatches    []models.MutationPatch          `json:"mutation_patches"`
	ScopedMocks        []agentproto.MockRuleDownstream `json:"scoped_mocks"`
	DecodedScopedMocks interface{}                     `json:"decoded_scoped_mocks"`
}

// LoadWorkbenchSeedSnapshot 按来源类型加载并权限校验变异工作台种子快照。
func LoadWorkbenchSeedSnapshot(
	ctx context.Context,
	db *gorm.DB,
	dec *decoder.Registry,
	productID uint,
	sourceType string,
	sourceID uint64,
	actor Actor,
) (*WorkbenchSeedSnapshot, error) {
	norm := strings.ToUpper(strings.TrimSpace(sourceType))
	switch norm {
	case "RECORD", "RPC_RECORD":
		var rec models.RpcRecord
		if err := applyProductScope(db.WithContext(ctx), productID).First(&rec, sourceID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, NewHTTPServiceError(http.StatusNotFound, "种子 RPC 记录不存在")
			}
			return nil, NewHTTPServiceError(http.StatusInternalServerError, "查询 RPC 记录失败: "+err.Error())
		}
		var sess models.RecordingSession
		if err := db.WithContext(ctx).First(&sess, rec.SessionID).Error; err != nil {
			return nil, NewHTTPServiceError(http.StatusNotFound, "关联录制会话不存在")
		}
		if sess.Scope == models.ScopePrivate && sess.OwnerID != actor.UserID && !actor.IsAdmin {
			return nil, NewHTTPServiceError(http.StatusForbidden, "无权访问他人私有录制会话 (Anti-IDOR)")
		}

		var recProc models.Process
		var archProcID uint64
		if err := db.WithContext(ctx).Select("id, arch_process_id").First(&recProc, rec.ProcessID).Error; err == nil {
			archProcID = recProc.ArchProcessID
		}

		var egressRecords []models.RpcRecord
		if qErr := db.WithContext(ctx).
			Where("session_id = ? AND direction = ? AND is_truncated = false AND exchange_type != ?", rec.SessionID, models.RpcDirEgress, models.ExchangeReqOnly).
			Limit(500).
			Find(&egressRecords).Error; qErr != nil {
			egressRecords = nil
		}

		var matchedEgress []models.RpcRecord
		for _, eg := range egressRecords {
			if rec.TraceID != "" && rec.TraceID != "0" && eg.TraceID == rec.TraceID {
				matchedEgress = append(matchedEgress, eg)
			} else if eg.ReqCapturedAtNs >= rec.ReqCapturedAtNs {
				rEnd := rec.ReqCapturedAtNs + 500_000_000
				if rec.RspCapturedAtNs != nil {
					rEnd = *rec.RspCapturedAtNs + 10_000_000
				}
				if eg.ReqCapturedAtNs <= rEnd {
					matchedEgress = append(matchedEgress, eg)
				}
			}
		}

		scopedMocks := callgraph.BuildScopedMockRules(matchedEgress)
		if scopedMocks == nil {
			scopedMocks = []agentproto.MockRuleDownstream{}
		}
		var snaps []agentproto.CSGSnapshotRecord
		if len(sess.CSGSnapshots) > 0 {
			if uErr := json.Unmarshal(sess.CSGSnapshots, &snaps); uErr != nil {
				snaps = nil
			}
		}
		eps := ExtractDownstreamEPs(matchedEgress)
		reqJSON, hasUnknown := DecodePacketPayloadToRawJSON(dec, rec.ProductID, rec.ServiceName, rec.Operation, crosrpc.MsgTypeReq, rec.RawReqPacket)
		sessID := sess.ID
		recID := rec.ID

		return &WorkbenchSeedSnapshot{
			SourceType:      "RECORD",
			ProductID:       rec.ProductID,
			ArchProcessID:   archProcID,
			SessionID:       &sessID,
			RecordID:        &recID,
			ServiceName:     rec.ServiceName,
			Operation:       rec.Operation,
			ExchangeType:    rec.ExchangeType,
			IsTruncated:     rec.IsTruncated,
			RawReqPacket:    rec.RawReqPacket,
			RawRspPacket:    rec.RawRspPacket,
			BaselineStatus:  uint64(rec.StatusCode),
			ScopedMocks:     scopedMocks,
			CSGSnapshots:    snaps,
			EgressEndpoints: eps,
			SeedJSON:        reqJSON,
			SeedHasUnknown:  hasUnknown,
		}, nil

	case "SUITE_ITEM":
		var item models.GoldenSuiteItem
		if err := db.WithContext(ctx).First(&item, sourceID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, NewHTTPServiceError(http.StatusNotFound, "黄金契约用例不存在")
			}
			return nil, NewHTTPServiceError(http.StatusInternalServerError, "查询黄金用例失败: "+err.Error())
		}
		var suite models.GoldenSuite
		if err := applyProductScope(db.WithContext(ctx), productID).First(&suite, item.SuiteID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, NewHTTPServiceError(http.StatusNotFound, "所属黄金契约套件不存在")
			}
			return nil, NewHTTPServiceError(http.StatusInternalServerError, "查询黄金套件失败: "+err.Error())
		}
		if item.ItemStatus == models.GoldenItemStatusDraft && item.CreatedBy != actor.UserID && !actor.IsAdmin && !CanManageGoldenSuiteActiveItems(ctx, db, suite.ArchProcessID, Actor{UserID: actor.UserID}) {
			return nil, NewHTTPServiceError(http.StatusForbidden, "无权读取他人草稿")
		}

		scopedMocks := make([]agentproto.MockRuleDownstream, 0)
		if len(item.ScopedMocks) > 0 {
			if uErr := json.Unmarshal(item.ScopedMocks, &scopedMocks); uErr != nil {
				scopedMocks = []agentproto.MockRuleDownstream{}
			}
		}
		var snaps []agentproto.CSGSnapshotRecord
		if len(item.CSGSnapshots) > 0 {
			if uErr := json.Unmarshal(item.CSGSnapshots, &snaps); uErr != nil {
				snaps = nil
			}
		}
		var eps []agentproto.DownstreamEndpoint
		if len(item.EgressEndpoints) > 0 {
			if uErr := json.Unmarshal(item.EgressEndpoints, &eps); uErr != nil {
				eps = nil
			}
		}
		patches := make([]models.MutationPatch, 0)
		if len(item.MutationPatchJSON) > 0 {
			if uErr := json.Unmarshal(item.MutationPatchJSON, &patches); uErr != nil {
				patches = []models.MutationPatch{}
			}
		}
		rules := make([]models.AssertionRule, 0)
		if len(item.AssertionRulesJSON) > 0 {
			if uErr := json.Unmarshal(item.AssertionRulesJSON, &rules); uErr != nil {
				rules = []models.AssertionRule{}
			}
		}

		effPID := productID
		if effPID == 0 {
			effPID = suite.ProductID
		}
		reqJSON, hasUnknown := DecodePacketPayloadToRawJSON(dec, effPID, item.ServiceName, item.Operation, crosrpc.MsgTypeReq, item.RawReqPacket)
		sID := suite.ID
		pID := item.ID
		return &WorkbenchSeedSnapshot{
			SourceType:       "SUITE_ITEM",
			ProductID:        suite.ProductID,
			ArchProcessID:    suite.ArchProcessID,
			SessionID:        item.SourceSessionID,
			RecordID:         item.SourceRecordID,
			SuiteID:          &sID,
			ParentItemID:     &pID,
			ServiceName:      item.ServiceName,
			Operation:        item.Operation,
			RawReqPacket:     item.RawReqPacket,
			RawRspPacket:     item.RawRspPacket,
			BaselineStatus:   uint64(item.BaselineStatus),
			ScopedMocks:      scopedMocks,
			CSGSnapshots:     snaps,
			EgressEndpoints:  eps,
			SeedJSON:         reqJSON,
			SeedHasUnknown:   hasUnknown,
			StrictMockMatch:  item.StrictMockMatch,
			MutationPatches:  patches,
			VerificationMode: item.VerificationMode,
			AssertionRules:   rules,
		}, nil

	default:
		return nil, NewHTTPServiceError(http.StatusBadRequest, fmt.Sprintf("无效的 source_type %q (必须为 RECORD 或 SUITE_ITEM)", sourceType))
	}
}

// GetRpcRecordMutationContext 组装单条 RPC 记录的变异上下文（入口 A）。
func GetRpcRecordMutationContext(ctx context.Context, db *gorm.DB, dec *decoder.Registry, productID uint, recordID uint64, actor Actor) (map[string]any, error) {
	snap, err := LoadWorkbenchSeedSnapshot(ctx, db, dec, productID, "RECORD", recordID, actor)
	if err != nil {
		return nil, err
	}

	var rec models.RpcRecord
	if err := applyProductScope(db.WithContext(ctx), productID).First(&rec, recordID).Error; err != nil {
		return nil, NewHTTPServiceError(http.StatusNotFound, "RPC 记录不存在")
	}

	effPID := productID
	if effPID == 0 {
		effPID = snap.ProductID
	}
	eligible, reason, tree := EvaluateContextEligibility(
		dec,
		effPID,
		rec.ServiceName,
		rec.Operation,
		rec.Direction,
		rec.ExchangeType,
		rec.IsReplayable,
		rec.IsTruncated,
		rec.RawReqPacket,
	)

	rspJSON, _ := DecodePacketPayloadToRawJSON(dec, effPID, rec.ServiceName, rec.Operation, crosrpc.MsgTypeRsp, rec.RawRspPacket)

	return map[string]any{
		"seed_meta": map[string]any{
			"source_type":     "RECORD",
			"source_id":       rec.ID,
			"session_id":      rec.SessionID,
			"process_id":      rec.ProcessID,
			"arch_process_id": snap.ArchProcessID,
			"service_name":    rec.ServiceName,
			"operation":       rec.Operation,
			"direction":       rec.Direction,
			"exchange_type":   rec.ExchangeType,
			"is_replayable":   rec.IsReplayable,
			"is_truncated":    rec.IsTruncated,
			"sno":             rec.SNO,
		},
		"req_payload_json":        snap.SeedJSON,
		"rsp_payload_json":        rspJSON,
		"baseline_status":         rec.StatusCode,
		"req_head_summary":        BuildReqHeadSummary(rec.RawReqPacket),
		"scoped_mocks":            snap.ScopedMocks,
		"decoded_scoped_mocks":    diff.DecodeScopedMocksForContext(dec, effPID, snap.ScopedMocks),
		"schema_tree":             tree,
		"seed_has_unknown_fields": snap.SeedHasUnknown,
		"eligible":                eligible,
		"ineligible_reason":       reason,
	}, nil
}

// GetGoldenSuiteItemMutationContext 组装黄金用例的自包含变异上下文（入口 B）。
func GetGoldenSuiteItemMutationContext(ctx context.Context, db *gorm.DB, dec *decoder.Registry, productID uint, suiteID, itemID uint64, actor Actor) (map[string]any, error) {
	var suite models.GoldenSuite
	if err := applyProductScope(db.WithContext(ctx), productID).First(&suite, suiteID).Error; err != nil {
		return nil, NewHTTPServiceError(http.StatusNotFound, "黄金契约套件不存在")
	}
	var item models.GoldenSuiteItem
	if err := db.WithContext(ctx).Where("suite_id = ? AND id = ?", suiteID, itemID).First(&item).Error; err != nil {
		return nil, NewHTTPServiceError(http.StatusNotFound, "黄金契约用例不存在")
	}

	snap, err := LoadWorkbenchSeedSnapshot(ctx, db, dec, productID, "SUITE_ITEM", itemID, actor)
	if err != nil {
		return nil, err
	}

	effPID := productID
	if effPID == 0 {
		effPID = suite.ProductID
	}
	eligible, reason, tree := EvaluateContextEligibility(
		dec,
		effPID,
		item.ServiceName,
		item.Operation,
		models.RpcDirIngress,
		models.ExchangeUnary,
		true,
		false,
		item.RawReqPacket,
	)

	rspJSON := json.RawMessage(`{}`)
	if len(item.RawRspPacket) > 0 {
		decodedRsp, rspHasUnknown := DecodePacketPayloadToRawJSON(dec, effPID, item.ServiceName, item.Operation, crosrpc.MsgTypeRsp, item.RawRspPacket)
		rspJSON = decodedRsp
		if rspHasUnknown {
			snap.SeedHasUnknown = true
		}
	}
	driftedPaths := decoder.DetectSchemaDriftedPaths(tree, snap.MutationPatches)
	if driftedPaths == nil {
		driftedPaths = []string{}
	}

	return map[string]any{
		"seed_meta": map[string]any{
			"source_type":     "SUITE_ITEM",
			"source_id":       item.ID,
			"suite_id":        suite.ID,
			"session_id":      item.SourceSessionID,
			"record_id":       item.SourceRecordID,
			"arch_process_id": suite.ArchProcessID,
			"service_name":    item.ServiceName,
			"operation":       item.Operation,
			"origin_type":     item.OriginType,
			"item_status":     item.ItemStatus,
		},
		"item_summary":            item.ToSummary(),
		"req_payload_json":        snap.SeedJSON,
		"rsp_payload_json":        rspJSON,
		"baseline_status":         item.BaselineStatus,
		"req_head_summary":        BuildReqHeadSummary(item.RawReqPacket),
		"scoped_mocks":            snap.ScopedMocks,
		"decoded_scoped_mocks":    diff.DecodeScopedMocksForContext(dec, effPID, snap.ScopedMocks),
		"schema_tree":             tree,
		"seed_has_unknown_fields": snap.SeedHasUnknown,
		"mutation_patch_json":     snap.MutationPatches,
		"verification_mode":       item.VerificationMode,
		"assertion_rules_json":    snap.AssertionRules,
		"strict_mock_match":       item.StrictMockMatch,
		"schema_drifted_paths":    driftedPaths,
		"eligible":                eligible,
		"ineligible_reason":       reason,
	}, nil
}

// PreviewMutationWorkbench 校验并预演变异后的载荷、补丁、Mock 与请求指纹。
func PreviewMutationWorkbench(ctx context.Context, db *gorm.DB, dec *decoder.Registry, productID uint, actor Actor, req PreviewMutationInput) (*PreviewMutationResult, error) {
	snap, err := LoadWorkbenchSeedSnapshot(ctx, db, dec, productID, req.SourceType, req.SourceID, actor)
	if err != nil {
		return nil, err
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
	fingerprint := diff.ComputeMutationReqFingerprint(built.MutatedPayload, effectiveMocks)

	return &PreviewMutationResult{
		ReqPayloadBytes:    len(built.MutatedPayload),
		ReqPayloadSHA256:   built.MutatedPayloadSHA256,
		ReqFingerprint:     fingerprint,
		MutationPatches:    allPatches,
		ScopedMocks:        effectiveMocks,
		DecodedScopedMocks: diff.DecodeScopedMocksForContext(dec, effPID, effectiveMocks),
	}, nil
}

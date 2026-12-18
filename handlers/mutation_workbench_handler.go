package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	commonAuth "code-common/backend/auth"
	commonModels "code-common/backend/models"
	"code-contract/internal/server/callgraph"
	"code-contract/internal/server/decoder"
	"code-contract/internal/server/diff"
	"code-contract/internal/server/hub"
	"code-contract/internal/server/topology"
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"code-contract/pkg/crosrpc"

	"github.com/gin-gonic/gin"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type workbenchSeedSnapshot struct {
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

type reqHeadSummaryDTO struct {
	SNO             uint64 `json:"sno"`
	MsgStructVer    uint16 `json:"msg_struct_ver"`
	ReqHeadLen      uint16 `json:"req_head_len"`
	ReqType         uint8  `json:"req_type"`
	TransportProto  uint8  `json:"transport_proto"`
	ServiceName     string `json:"service_name"`
	Operation       string `json:"operation"`
	ExtendHeadCount int    `json:"extend_head_count"`
	HasSendTime     bool   `json:"has_send_timestamp"`
}

func canManageGoldenSuiteActiveItems(ctx context.Context, db *gorm.DB, archProcID uint64, uc *commonAuth.UserContext) bool {
	if isCurrentUserAdmin(uc) {
		return true
	}
	if uc == nil || uc.UserID == 0 || db == nil || archProcID == 0 {
		return false
	}
	var bindings []models.ModuleProcessBinding
	if err := db.WithContext(ctx).Where("arch_process_id = ?", archProcID).Find(&bindings).Error; err != nil {
		return false
	}
	for _, b := range bindings {
		if topology.IsUserElementStakeholder(db.WithContext(ctx), b.ModuleElementID, uc.UserID, true) {
			return true
		}
	}
	return false
}

func allocateNextOrderNoLocked(tx *gorm.DB, suiteID uint64) (int, error) {
	var lockedSuite models.GoldenSuite
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&lockedSuite, suiteID).Error; err != nil {
		return 0, err
	}
	var maxOrder int
	if err := tx.Model(&models.GoldenSuiteItem{}).
		Where("suite_id = ?", suiteID).
		Select("COALESCE(MAX(order_no), 0)").
		Scan(&maxOrder).Error; err != nil {
		return 0, err
	}
	return maxOrder + 1, nil
}

func refreshSuiteActiveItemCountTx(tx *gorm.DB, suiteID uint64) (int, error) {
	if err := validateActiveEvents(tx, suiteID); err != nil {
		return 0, err
	}
	var activeCount int64
	if err := tx.Model(&models.GoldenSuiteItem{}).
		Where("suite_id = ? AND item_status = ?", suiteID, models.GoldenItemStatusActive).
		Count(&activeCount).Error; err != nil {
		return 0, err
	}
	if err := tx.Model(&models.GoldenSuite{}).
		Where("id = ?", suiteID).
		Update("item_count", int(activeCount)).Error; err != nil {
		return 0, err
	}
	return int(activeCount), nil
}

func buildReqHeadSummary(rawReq []byte) *reqHeadSummaryDTO {
	parsed, err := crosrpc.ParsePacket(rawReq)
	if err != nil || parsed == nil || parsed.Req == nil {
		return nil
	}
	return &reqHeadSummaryDTO{
		SNO:             parsed.Comm.SNO,
		MsgStructVer:    parsed.Req.MsgStructVer,
		ReqHeadLen:      parsed.Req.ReqHeadLen,
		ReqType:         parsed.Req.ReqType,
		TransportProto:  parsed.Comm.TransportProto,
		ServiceName:     parsed.Req.ServiceName,
		Operation:       parsed.Req.Operation,
		ExtendHeadCount: len(parsed.ExtendHeads),
		HasSendTime:     parsed.Req.SendTimeStamp != nil,
	}
}

func decodePacketPayloadToRawJSON(
	dec *decoder.Registry,
	productID uint,
	serviceName, operation string,
	msgType uint8,
	rawPacket []byte,
) (json.RawMessage, bool) {
	if dec == nil || len(rawPacket) < crosrpc.CommHeadLen {
		return json.RawMessage(`{}`), false
	}
	var mergedPayload []byte
	frames, splitErr := crosrpc.SplitFrames(rawPacket)
	if splitErr == nil && len(frames) > 0 {
		for _, fr := range frames {
			parsed, pErr := crosrpc.ParsePacket(fr)
			if pErr == nil && parsed != nil && len(fr) >= parsed.PayloadOffset {
				mergedPayload = append(mergedPayload, fr[parsed.PayloadOffset:]...)
			}
		}
	} else {
		parsed, pErr := crosrpc.ParsePacket(rawPacket)
		if pErr == nil && parsed != nil && len(rawPacket) >= parsed.PayloadOffset {
			mergedPayload = rawPacket[parsed.PayloadOffset:]
		}
	}

	res, hasUnknown := dec.DecodePayloadWithUnknownCheckForProduct(productID, serviceName, operation, msgType, mergedPayload)
	if len(res.JSONBytes) > 0 && json.Valid(res.JSONBytes) {
		return json.RawMessage(res.JSONBytes), hasUnknown
	}
	return json.RawMessage(`{}`), hasUnknown
}

func evaluateContextEligibility(
	dec *decoder.Registry,
	productID uint,
	serviceName, operation, direction, exchangeType string,
	isReplayable, isTruncated bool,
	rawReq []byte,
) (bool, string, *decoder.OperationSchemaTreeDTO) {
	var tree *decoder.OperationSchemaTreeDTO
	var op *decoder.CompiledOperation
	if dec != nil && serviceName != "" && operation != "" {
		tDTO, foundOp, tErr := dec.GetOperationSchemaTreeByMethodForProduct(productID, serviceName, operation)
		if tErr == nil {
			tree = tDTO
			op = foundOp
		}
	}

	if direction != "" && direction != models.RpcDirIngress {
		return false, "仅支持基于 INGRESS 入站记录派生黄金用例", tree
	}
	if isTruncated {
		return false, fmt.Sprintf("种子请求帧已被截断 (%s)", diff.ErrCodeSeedFrameTruncated), tree
	}
	if !isReplayable || len(rawReq) < crosrpc.CommHeadLen {
		return false, fmt.Sprintf("种子记录不可重放或请求帧缺失 (%s)", diff.ErrCodeSeedFrameTruncated), tree
	}
	parsed, err := crosrpc.ParsePacket(rawReq)
	if err != nil || parsed == nil || parsed.IsTruncated {
		return false, fmt.Sprintf("种子请求帧头解析失败 (%s)", diff.ErrCodeSeedFrameTruncated), tree
	}
	if parsed.Comm.MsgType != crosrpc.MsgTypeReq || parsed.Req == nil {
		return false, fmt.Sprintf("仅支持普通 CROS 请求帧 (%s)", diff.ErrCodeUnsupportedMsgType), tree
	}
	if exchangeType == models.ExchangeOneway || parsed.Req.ReqType == crosrpc.ReqTypeOneway {
		return false, fmt.Sprintf("单向 Oneway 请求暂不支持变异派生 (%s)", diff.ErrCodeOnewayUnsupported), tree
	}
	if op != nil && (op.ClientStreaming || op.ServerStreaming) {
		return false, fmt.Sprintf("流式接口暂不支持单包变异派生 (%s)", diff.ErrCodeStreamingUnsupported), tree
	}
	if op == nil || op.ReqDesc == nil {
		return false, fmt.Sprintf("未找到有效的 Protobuf 请求描述符 (%s)", diff.ErrCodeSchemaNotFound), tree
	}
	return true, "", tree
}

func loadWorkbenchSeedSnapshot(
	ctx context.Context,
	db *gorm.DB,
	dec *decoder.Registry,
	productID uint,
	sourceType string,
	sourceID uint64,
	userID uint,
	isAdmin bool,
) (*workbenchSeedSnapshot, int, string) {
	norm := strings.ToUpper(strings.TrimSpace(sourceType))
	switch norm {
	case "RECORD", "RPC_RECORD":
		var rec models.RpcRecord
		q := applyProductScope(db.WithContext(ctx), productID)
		if err := q.First(&rec, sourceID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, http.StatusNotFound, "种子 RPC 记录不存在"
			}
			return nil, http.StatusInternalServerError, "查询 RPC 记录失败: " + err.Error()
		}
		var sess models.RecordingSession
		if err := db.WithContext(ctx).First(&sess, rec.SessionID).Error; err != nil {
			return nil, http.StatusNotFound, "关联录制会话不存在"
		}
		if sess.Scope == models.ScopePrivate && sess.OwnerID != userID && !isAdmin {
			return nil, http.StatusForbidden, "无权访问他人私有录制会话 (Anti-IDOR)"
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
		eps := extractHandlerDownstreamEPs(matchedEgress)
		reqJSON, hasUnknown := decodePacketPayloadToRawJSON(dec, rec.ProductID, rec.ServiceName, rec.Operation, crosrpc.MsgTypeReq, rec.RawReqPacket)
		sessID := sess.ID
		recID := rec.ID

		return &workbenchSeedSnapshot{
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
		}, 0, ""

	case "SUITE_ITEM":
		var item models.GoldenSuiteItem
		if err := db.WithContext(ctx).First(&item, sourceID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, http.StatusNotFound, "黄金契约用例不存在"
			}
			return nil, http.StatusInternalServerError, "查询黄金用例失败: " + err.Error()
		}
		var suite models.GoldenSuite
		if err := applyProductScope(db.WithContext(ctx), productID).First(&suite, item.SuiteID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, http.StatusNotFound, "所属黄金契约套件不存在"
			}
			return nil, http.StatusInternalServerError, "查询黄金套件失败: " + err.Error()
		}
		if item.ItemStatus == models.GoldenItemStatusDraft && item.CreatedBy != userID && !isAdmin && !canManageGoldenSuiteActiveItems(ctx, db, suite.ArchProcessID, &commonAuth.UserContext{UserID: userID}) {
			return nil, 403, "无权读取他人草稿"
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
		reqJSON, hasUnknown := decodePacketPayloadToRawJSON(dec, effPID, item.ServiceName, item.Operation, crosrpc.MsgTypeReq, item.RawReqPacket)
		sID := suite.ID
		pID := item.ID
		return &workbenchSeedSnapshot{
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
		}, 0, ""

	default:
		return nil, http.StatusBadRequest, fmt.Sprintf("无效的 source_type %q (必须为 RECORD 或 SUITE_ITEM)", sourceType)
	}
}

func extractHandlerDownstreamEPs(egressRecords []models.RpcRecord) []agentproto.DownstreamEndpoint {
	seen := make(map[string]bool)
	var out []agentproto.DownstreamEndpoint
	for _, eg := range egressRecords {
		if eg.DstAddr == "" {
			continue
		}
		host, portStr, err := net.SplitHostPort(strings.TrimSpace(eg.DstAddr))
		if err != nil {
			continue
		}
		port, err := strconv.Atoi(portStr)
		if err != nil || port <= 0 || port > 65535 {
			continue
		}
		key := fmt.Sprintf("%s:%d", host, port)
		if !seen[key] {
			seen[key] = true
			out = append(out, agentproto.DownstreamEndpoint{IP: host, Port: uint16(port)})
		}
	}
	return out
}

// GetRpcRecordMutationContext GET /api/rpc-records/:id/mutation-context (入口 A)
func GetRpcRecordMutationContext(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的 RPC 记录 ID"})
		return
	}

	uc := commonAuth.GetUserContext(c)
	isAdmin := isCurrentUserAdmin(uc)
	userID := uint(0)
	if uc != nil {
		userID = uc.UserID
	}
	productID := GetProductID(c)
	dec := GlobalDecoderRegistry

	snap, statusCode, errMsg := loadWorkbenchSeedSnapshot(c.Request.Context(), models.DB, dec, productID, "RECORD", id, userID, isAdmin)
	if statusCode != 0 {
		c.JSON(statusCode, gin.H{"error": errMsg})
		return
	}

	var rec models.RpcRecord
	if err := applyProductScope(models.DB.WithContext(c.Request.Context()), productID).First(&rec, id).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "RPC 记录不存在"})
		return
	}

	effPID := productID
	if effPID == 0 {
		effPID = snap.ProductID
	}
	eligible, reason, tree := evaluateContextEligibility(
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

	rspJSON, _ := decodePacketPayloadToRawJSON(dec, effPID, rec.ServiceName, rec.Operation, crosrpc.MsgTypeRsp, rec.RawRspPacket)

	c.JSON(http.StatusOK, gin.H{
		"seed_meta": gin.H{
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
		"req_head_summary":        buildReqHeadSummary(rec.RawReqPacket),
		"scoped_mocks":            snap.ScopedMocks,
		"decoded_scoped_mocks":    diff.DecodeScopedMocksForContext(dec, effPID, snap.ScopedMocks),
		"schema_tree":             tree,
		"seed_has_unknown_fields": snap.SeedHasUnknown,
		"eligible":                eligible,
		"ineligible_reason":       reason,
	})
}

// GetGoldenSuiteItemMutationContext GET /api/golden-suites/:id/items/:itemId/mutation-context (入口 B，仅读自包含快照)
func GetGoldenSuiteItemMutationContext(c *gin.Context) {
	suiteID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的套件 ID"})
		return
	}
	itemID, err := strconv.ParseUint(c.Param("itemId"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的用例 ID"})
		return
	}

	productID := GetProductID(c)
	var suite models.GoldenSuite
	if err := applyProductScope(models.DB.WithContext(c.Request.Context()), productID).First(&suite, suiteID).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "黄金契约套件不存在"})
		return
	}
	var item models.GoldenSuiteItem
	if err := models.DB.WithContext(c.Request.Context()).
		Where("suite_id = ? AND id = ?", suiteID, itemID).
		First(&item).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "黄金契约用例不存在"})
		return
	}

	uc := commonAuth.GetUserContext(c)
	isAdmin := isCurrentUserAdmin(uc)
	userID := uint(0)
	if uc != nil {
		userID = uc.UserID
	}
	dec := GlobalDecoderRegistry

	snap, statusCode, errMsg := loadWorkbenchSeedSnapshot(c.Request.Context(), models.DB, dec, productID, "SUITE_ITEM", itemID, userID, isAdmin)
	if statusCode != 0 {
		c.JSON(statusCode, gin.H{"error": errMsg})
		return
	}

	effPID := productID
	if effPID == 0 {
		effPID = suite.ProductID
	}
	eligible, reason, tree := evaluateContextEligibility(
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
		decodedRsp, rspHasUnknown := decodePacketPayloadToRawJSON(dec, effPID, item.ServiceName, item.Operation, crosrpc.MsgTypeRsp, item.RawRspPacket)
		rspJSON = decodedRsp
		if rspHasUnknown {
			snap.SeedHasUnknown = true
		}
	}
	driftedPaths := decoder.DetectSchemaDriftedPaths(tree, snap.MutationPatches)
	if driftedPaths == nil {
		driftedPaths = []string{}
	}

	c.JSON(http.StatusOK, gin.H{
		"seed_meta": gin.H{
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
		"req_head_summary":        buildReqHeadSummary(item.RawReqPacket),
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
	})
}

// GetOperationSchemaTreeByMethod GET /api/proto-operations/schema-tree/by-method
func GetOperationSchemaTreeByMethod(c *gin.Context) {
	serviceName := strings.TrimSpace(c.Query("service_name"))
	operation := strings.TrimSpace(c.Query("operation"))
	if serviceName == "" || operation == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "必须提供 service_name 与 operation 查询参数"})
		return
	}
	dec, err := requestDecoder(c)
	if err != nil || dec == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Protobuf 解码注册表未就绪"})
		return
	}
	dto, _, err := dec.GetOperationSchemaTreeByMethodForProduct(GetProductID(c), serviceName, operation)
	if err != nil {
		if errors.Is(err, decoder.ErrSchemaNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "未找到匹配的 Protobuf 操作 Schema", "code": diff.ErrCodeSchemaNotFound})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询 Schema 字典树失败: " + err.Error()})
		return
	}
	c.JSON(http.StatusOK, dto)
}

// PreviewMutationWorkbench POST /api/mutation-workbench/preview
func PreviewMutationWorkbench(c *gin.Context) {
	var req struct {
		SourceType          string                          `json:"source_type" binding:"required"`
		SourceID            uint64                          `json:"source_id" binding:"required"`
		ReqPayloadJSON      json.RawMessage                 `json:"req_payload_json" binding:"required"`
		ScopedMockOverrides []agentproto.MockRuleDownstream `json:"scoped_mock_overrides"`
		ScopedMockMutations []diff.StructuredMockMutation   `json:"scoped_mock_mutations"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数校验失败: " + err.Error()})
		return
	}

	uc := commonAuth.GetUserContext(c)
	isAdmin := isCurrentUserAdmin(uc)
	userID := uint(0)
	if uc != nil {
		userID = uc.UserID
	}
	productID := GetProductID(c)
	dec := GlobalDecoderRegistry

	snap, statusCode, errMsg := loadWorkbenchSeedSnapshot(c.Request.Context(), models.DB, dec, productID, req.SourceType, req.SourceID, userID, isAdmin)
	if statusCode != 0 {
		c.JSON(statusCode, gin.H{"error": errMsg})
		return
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
		writeMutationErrorResponse(c, bErr)
		return
	}

	effectiveMocks := snap.ScopedMocks
	if req.ScopedMockOverrides != nil {
		effectiveMocks = req.ScopedMockOverrides
	}
	allPatches := append([]models.MutationPatch{}, built.Patches...)
	if len(req.ScopedMockMutations) > 0 {
		mutMocks, mockPatches, mErr := diff.ApplyStructuredMockMutations(dec, effPID, effectiveMocks, req.ScopedMockMutations)
		if mErr != nil {
			writeMutationErrorResponse(c, mErr)
			return
		}
		effectiveMocks = mutMocks
		allPatches = append(allPatches, mockPatches...)
	}
	if err := diff.ValidateMutationPatches(allPatches); err != nil {
		writeMutationErrorResponse(c, err)
		return
	}
	fingerprint := diff.ComputeMutationReqFingerprint(built.MutatedPayload, effectiveMocks)

	c.JSON(http.StatusOK, gin.H{
		"req_payload_bytes":    len(built.MutatedPayload),
		"req_payload_sha256":   built.MutatedPayloadSHA256,
		"req_fingerprint":      fingerprint,
		"mutation_patches":     allPatches,
		"scoped_mocks":         effectiveMocks,
		"decoded_scoped_mocks": diff.DecodeScopedMocksForContext(dec, effPID, effectiveMocks),
	})
}

// MutateDebugReplay POST /api/replay-tasks/mutate-debug
func MutateDebugReplay(c *gin.Context) {
	sched := GetGlobalReplayScheduler()
	if sched == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "重放调度器未就绪"})
		return
	}

	var req diff.MutateDebugReq
	vid, versionErr := requestVersion(c)
	if versionErr != nil {
		versionError(c, versionErr)
		return
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "无效的试跑请求体: " + err.Error()})
		return
	}
	if strings.TrimSpace(req.SourceType) == "" || req.SeedSourceID == 0 || req.TargetProcessID == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "source_type、source_id 与 target_process_id 为必填项"})
		return
	}
	if vid != 0 {
		req.VersionID = vid
	}
	req.ProductID = GetProductID(c)

	uc := commonAuth.GetUserContext(c)
	isAdmin := isCurrentUserAdmin(uc)
	userID := uint(0)
	if uc != nil {
		userID = uc.UserID
	}

	resp, err := sched.MutateDebug(c.Request.Context(), req, userID, isAdmin)
	if err != nil {
		writeMutationErrorResponse(c, err)
		return
	}

	c.JSON(http.StatusCreated, resp)
}

type mutateGoldenItemReq struct {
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

// MutateGoldenSuite POST /api/golden-suites/mutate (保存全新 MUTATED 派生黄金用例)
func MutateGoldenSuite(c *gin.Context) {
	var req mutateGoldenItemReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数校验失败: " + err.Error()})
		return
	}

	verMode, vmErr := normalizeVerificationMode(req.VerificationMode, models.VerificationModeBaselineDiff)
	if vmErr != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": vmErr.Error()})
		return
	}

	uc := commonAuth.GetUserContext(c)
	isAdmin := isCurrentUserAdmin(uc)
	userID := uint(0)
	if uc != nil {
		userID = uc.UserID
	}
	productID := GetProductID(c)
	dec := GlobalDecoderRegistry

	snap, statusCode, errMsg := loadWorkbenchSeedSnapshot(c.Request.Context(), models.DB, dec, productID, req.SourceType, req.SourceID, userID, isAdmin)
	if statusCode != 0 {
		c.JSON(statusCode, gin.H{"error": errMsg})
		return
	}

	// 解析目标套件与架构进程归属
	var targetSuite models.GoldenSuite
	creatingNewSuite := false
	var targetArchProcID uint64
	if req.SuiteID != nil && *req.SuiteID > 0 {
		if err := applyProductScope(models.DB.WithContext(c.Request.Context()), productID).First(&targetSuite, *req.SuiteID).Error; err != nil {
			c.JSON(http.StatusNotFound, gin.H{"error": "目标黄金契约套件不存在"})
			return
		}
		if snap.ArchProcessID > 0 && targetSuite.ArchProcessID != snap.ArchProcessID {
			c.JSON(http.StatusBadRequest, gin.H{"error": "种子来源所属架构进程与目标套件不一致"})
			return
		}
		targetArchProcID = targetSuite.ArchProcessID
	} else if req.NewSuite != nil {
		creatingNewSuite = true
		if req.NewSuite.ArchProcessID == 0 {
			req.NewSuite.ArchProcessID = snap.ArchProcessID
		}
		if req.NewSuite.ArchProcessID == 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "新建套件必须指定 arch_process_id"})
			return
		}
		if snap.ArchProcessID > 0 && req.NewSuite.ArchProcessID != snap.ArchProcessID {
			c.JSON(http.StatusBadRequest, gin.H{"error": "种子来源所属架构进程与新建套件不一致"})
			return
		}
		var ap models.ArchProcess
		if err := applyProductScope(models.DB.WithContext(c.Request.Context()), productID).First(&ap, req.NewSuite.ArchProcessID).Error; err != nil {
			c.JSON(http.StatusNotFound, gin.H{"error": "指定的架构进程不存在或不属于当前产品"})
			return
		}
		var existingCount int64
		applyProductScope(models.DB.WithContext(c.Request.Context()).Model(&models.GoldenSuite{}), productID).
			Where("code = ?", req.NewSuite.Code).Count(&existingCount)
		if existingCount > 0 {
			c.JSON(http.StatusConflict, gin.H{"error": fmt.Sprintf("套件编码 [%s] 已被占用", req.NewSuite.Code)})
			return
		}
		targetArchProcID = req.NewSuite.ArchProcessID
	} else {
		c.JSON(http.StatusBadRequest, gin.H{"error": "必须提供 suite_id 或 new_suite 参数"})
		return
	}

	itemStatus, ok := newGoldenItemStatus(c, req.ItemStatus, canManageGoldenSuiteActiveItems(c.Request.Context(), models.DB, targetArchProcID, uc), true)
	if !ok {
		return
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
		writeMutationErrorResponse(c, bErr)
		return
	}

	effectiveMocks := snap.ScopedMocks
	if req.ScopedMockOverrides != nil {
		effectiveMocks = req.ScopedMockOverrides
	}
	allPatches := append([]models.MutationPatch{}, built.Patches...)
	if len(req.ScopedMockMutations) > 0 {
		mutMocks, mockPatches, mErr := diff.ApplyStructuredMockMutations(dec, effPID, effectiveMocks, req.ScopedMockMutations)
		if mErr != nil {
			writeMutationErrorResponse(c, mErr)
			return
		}
		effectiveMocks = mutMocks
		allPatches = append(allPatches, mockPatches...)
	}
	if err := diff.ValidateMutationPatches(allPatches); err != nil {
		writeMutationErrorResponse(c, err)
		return
	}
	reqFingerprint := diff.ComputeMutationReqFingerprint(built.MutatedPayload, effectiveMocks)

	rawRspPacket, baselineStatus, rspSegCount, oracleErr := resolveMutationOracleForSave(
		c.Request.Context(),
		models.DB,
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
		userID,
		isAdmin,
	)
	if oracleErr != nil {
		writeMutationErrorResponse(c, oracleErr)
		return
	}

	scopedMocksJSON, err := json.Marshal(effectiveMocks)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "序列化 ScopedMocks 失败: " + err.Error()})
		return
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
	txErr := models.DB.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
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
				CreatedBy:        userID,
				CreatedAt:        now,
				UpdatedAt:        now,
			}
			if err := tx.Create(&targetSuite).Error; err != nil {
				return err
			}
		}

		nextOrder, err := allocateNextOrderNoLocked(tx, targetSuite.ID)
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
			CreatedBy:               userID,
			CreatedAt:               now,
			UpdatedAt:               now,
		}
		if err := tx.Create(&createdItem).Error; err != nil {
			return err
		}
		if itemStatus == models.GoldenItemStatusDraft {
			return nil
		}
		activeCount, err := refreshSuiteActiveItemCountTx(tx, targetSuite.ID)
		if err != nil {
			return err
		}
		targetSuite.ItemCount = activeCount
		return nil
	})
	if txErr != nil {
		if errors.Is(txErr, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "目标黄金契约套件不存在"})
			return
		}
		writeMutationErrorResponse(c, txErr)
		return
	}

	recordAudit(c, "mutate_golden_suite", commonModels.AuditLevelP2,
		fmt.Sprintf("派生保存黄金契约用例 [%s] (status=%s, mode=%s)", createdItem.Name, createdItem.ItemStatus, createdItem.VerificationMode),
		"golden_suite_item", createdItem.ID, createdItem.Name, nil, createdItem.ToSummary())

	c.JSON(http.StatusCreated, gin.H{
		"suite": targetSuite,
		"item":  createdItem.ToSummary(),
	})
}

// UpdateGoldenSuiteItemMutation PUT /api/golden-suites/:id/items/:itemId/mutation (二次编辑 MUTATED 用例)
func UpdateGoldenSuiteItemMutation(c *gin.Context) {
	suiteID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的套件 ID"})
		return
	}
	itemID, err := strconv.ParseUint(c.Param("itemId"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的用例 ID"})
		return
	}

	productID := GetProductID(c)
	var suite models.GoldenSuite
	if err := applyProductScope(models.DB.WithContext(c.Request.Context()), productID).First(&suite, suiteID).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "黄金契约套件不存在"})
		return
	}
	var item models.GoldenSuiteItem
	if err := models.DB.WithContext(c.Request.Context()).
		Where("suite_id = ? AND id = ?", suiteID, itemID).
		First(&item).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "黄金契约用例不存在"})
		return
	}

	// D1: 严禁修改原生 RECORDED 用例二进制帧
	if item.OriginType == models.GoldenItemOriginRecorded {
		c.JSON(http.StatusUnprocessableEntity, gin.H{
			"code":  "RECORDED_ITEM_IMMUTABLE",
			"error": "原生 RECORDED 黄金用例二进制帧只读，禁止通过变异接口修改；请使用“克隆并改参”或常规元数据接口",
		})
		return
	}

	var req struct {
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
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数校验失败: " + err.Error()})
		return
	}

	targetStatus, stErr := normalizeMutatedItemStatus(req.ItemStatus, item.ItemStatus)
	if stErr != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": stErr.Error()})
		return
	}
	verMode, vmErr := normalizeVerificationMode(req.VerificationMode, item.VerificationMode)
	if vmErr != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": vmErr.Error()})
		return
	}

	uc := commonAuth.GetUserContext(c)
	isAdmin := isCurrentUserAdmin(uc)
	userID := uint(0)
	if uc != nil {
		userID = uc.UserID
	}

	// D6 RBAC: 若涉及非 DRAFT 状态，要求绑定模块负责人或管理员；若仅 DRAFT->DRAFT，也需是本人草稿或负责人/管理员
	if item.ItemStatus != models.GoldenItemStatusDraft || targetStatus != models.GoldenItemStatusDraft {
		if !canManageGoldenSuiteActiveItems(c.Request.Context(), models.DB, suite.ArchProcessID, uc) {
			c.JSON(http.StatusForbidden, gin.H{"error": "需要团队基线维护权限才能修改生效或停用的用例"})
			return
		}
	} else if item.CreatedBy != userID && !canManageGoldenSuiteActiveItems(c.Request.Context(), models.DB, suite.ArchProcessID, uc) {
		c.JSON(http.StatusForbidden, gin.H{"error": "无权编辑他人未激活的草稿用例"})
		return
	}

	dec := GlobalDecoderRegistry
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
		writeMutationErrorResponse(c, bErr)
		return
	}

	// 如果存在父用例，以父用例 JSON 作为 patch 基准
	patches := built.Patches
	if item.ParentItemID != nil && *item.ParentItemID > 0 {
		var parent models.GoldenSuiteItem
		if pErr := models.DB.WithContext(c.Request.Context()).First(&parent, *item.ParentItemID).Error; pErr == nil {
			parentJSON, _ := decodePacketPayloadToRawJSON(dec, effPID, parent.ServiceName, parent.Operation, crosrpc.MsgTypeReq, parent.RawReqPacket)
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
			writeMutationErrorResponse(c, mErr)
			return
		}
		effectiveMocks = mutMocks
		patches = append(patches, mockPatches...)
	}
	if err := diff.ValidateMutationPatches(patches); err != nil {
		writeMutationErrorResponse(c, err)
		return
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
			adoptedRsp, adoptedSt, adoptedSegs, aErr := verifyAndAdoptReplayItem(
				c.Request.Context(),
				models.DB,
				effPID,
				suite.ArchProcessID,
				item.ServiceName,
				item.Operation,
				newFingerprint,
				*req.AdoptedReplayItemID,
				userID,
				isAdmin,
			)
			if aErr != nil {
				writeMutationErrorResponse(c, aErr)
				return
			}
			rawRspPacket = adoptedRsp
			baselineStatus = adoptedSt
			rspSegCount = adoptedSegs
		} else if targetStatus == models.GoldenItemStatusDraft && (len(item.RawRspPacket) == 0 || newFingerprint != prevFingerprint) {
			rawRspPacket = []byte{}
			baselineStatus = 0
		} else if newFingerprint != prevFingerprint || len(item.RawRspPacket) == 0 {
			writeMutationErrorResponse(c, &diff.MutationValidationError{
				Code:    diff.ErrCodeFingerprintMismatch,
				Message: "入参或下游 Mock 已变更且未提供匹配当前载荷的新试跑采纳回执，请先试跑再保存",
			})
			return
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
			writeMutationErrorResponse(c, vErr)
			return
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

	txErr := models.DB.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		if err := checkGoldenEdit(tx, uc, &item, beforeSummary.ItemStatus, targetStatus); err != nil {
			return err
		}
		if err := tx.Save(&item).Error; err != nil {
			return err
		}
		if targetStatus == models.GoldenItemStatusDraft && beforeSummary.ItemStatus == models.GoldenItemStatusDraft {
			return nil
		}
		_, err := refreshSuiteActiveItemCountTx(tx, suite.ID)
		return err
	})
	if txErr != nil {
		writeMutationErrorResponse(c, txErr)
		return
	}

	recordAudit(c, "update_mutated_golden_item", commonModels.AuditLevelP2,
		fmt.Sprintf("编辑派生黄金契约用例 [%s] (status=%s, mode=%s)", item.Name, item.ItemStatus, item.VerificationMode),
		"golden_suite_item", item.ID, item.Name, beforeSummary, item.ToSummary())

	c.JSON(http.StatusOK, gin.H{
		"item": item.ToSummary(),
	})
}

func normalizeMutatedItemStatus(raw, fallback string) (string, error) {
	v := strings.ToUpper(strings.TrimSpace(raw))
	if v == "" {
		v = fallback
	}
	switch v {
	case models.GoldenItemStatusActive, models.GoldenItemStatusDraft, models.GoldenItemStatusDisabled:
		return v, nil
	default:
		return "", fmt.Errorf("非法的 item_status 值 %q", raw)
	}
}

func normalizeVerificationMode(raw, fallback string) (string, error) {
	v := strings.ToUpper(strings.TrimSpace(raw))
	if v == "" {
		v = fallback
	}
	switch v {
	case models.VerificationModeBaselineDiff, models.VerificationModeAssertionOnly:
		return v, nil
	default:
		return "", fmt.Errorf("非法的 verification_mode 值 %q", raw)
	}
}

func resolveMutationOracleForSave(
	ctx context.Context,
	db *gorm.DB,
	dec *decoder.Registry,
	productID uint,
	archProcID uint64,
	serviceName, operation string,
	itemStatus, verMode, expectedFingerprint string,
	adoptedReplayItemID *uint64,
	assertionRules []models.AssertionRule,
	userID uint,
	isAdmin bool,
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
		return verifyAndAdoptReplayItem(ctx, db, productID, archProcID, serviceName, operation, expectedFingerprint, *adoptedReplayItemID, userID, isAdmin)

	case models.VerificationModeAssertionOnly:
		if err := diff.ValidateAssertionRules(dec, productID, serviceName, operation, assertionRules); err != nil {
			return nil, 0, 1, err
		}
		return []byte{}, 0, 1, nil

	default:
		return nil, 0, 1, fmt.Errorf("400 Bad Request: 未知校验模式 %s", verMode)
	}
}

func verifyAndAdoptReplayItem(
	ctx context.Context,
	db *gorm.DB,
	productID uint,
	archProcID uint64,
	serviceName, operation string,
	expectedFingerprint string,
	replayItemID uint64,
	userID uint,
	isAdmin bool,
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

	// D3 Check 1: 产品归属与可读性
	if (productID > 0 && rTask.ProductID != productID) || (!isAdmin && rTask.OwnerID != userID && rTask.TriggerSource != models.TriggerSourceCIGate) {
		return nil, 0, 1, &diff.MutationValidationError{
			Code:    diff.ErrCodeFingerprintMismatch,
			Message: "无权采纳跨产品或他人私有试跑结果",
		}
	}
	// D3 Check 2: PASS 且实际应答报文非空
	if rItem.ResultStatus != models.ReplayResultPass || len(rItem.RawActualPacket) == 0 {
		return nil, 0, 1, &diff.MutationValidationError{
			Code:    diff.ErrCodeFingerprintMismatch,
			Message: fmt.Sprintf("仅允许采纳 PASS 且已捕获有效应答的试跑记录 (当前状态: %s)", rItem.ResultStatus),
		}
	}
	// D3 Check 3: 服务/接口/架构进程一致
	if rItem.ServiceName != serviceName || rItem.Operation != operation || (archProcID > 0 && rTask.ArchProcessID != archProcID) {
		return nil, 0, 1, &diff.MutationValidationError{
			Code:    diff.ErrCodeFingerprintMismatch,
			Message: "采纳的试跑记录与目标接口或架构进程不匹配",
		}
	}
	// D3 Check 4: req_fingerprint 完全一致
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

func writeMutationErrorResponse(c *gin.Context, err error) {
	var busy *hub.LeaseConflictError
	if errors.As(err, &busy) {
		c.JSON(409, gin.H{"error": "目标环境已占用，请改选或重试"})
		return
	}
	if replayVersionError(c, err) {
		return
	}
	var evErr *diff.EventInjectionValidationError
	if errors.As(err, &evErr) {
		c.JSON(evErr.HTTPStatus, evErr)
		return
	}
	var valErr *diff.MutationValidationError
	if errors.As(err, &valErr) {
		payload := gin.H{
			"code":  valErr.Code,
			"error": valErr.Message,
		}
		if len(valErr.FieldErrors) > 0 {
			payload["field_errors"] = valErr.FieldErrors
		}
		c.JSON(http.StatusUnprocessableEntity, payload)
		return
	}
	var csgConflict *diff.CSGConflictError
	if errors.As(err, &csgConflict) {
		payload := gin.H{"code": csgConflict.Code, "error": csgConflict.Message, "candidates": csgConflict.Candidates}
		if csgConflict.SandboxReport != nil {
			payload["csg_sandbox_report"] = csgConflict.SandboxReport
		}
		c.JSON(http.StatusConflict, payload)
		return
	}
	var csgMesh *diff.CSGMeshUnsupportedError
	if errors.As(err, &csgMesh) {
		payload := gin.H{"code": csgMesh.Code, "error": csgMesh.Message}
		if csgMesh.SandboxReport != nil {
			payload["csg_sandbox_report"] = csgMesh.SandboxReport
		}
		c.JSON(http.StatusUnprocessableEntity, payload)
		return
	}
	var csgNotPub *diff.CSGNotPublishedError
	if errors.As(err, &csgNotPub) {
		payload := gin.H{"code": csgNotPub.Code, "error": csgNotPub.Message}
		if csgNotPub.SandboxReport != nil {
			payload["csg_sandbox_report"] = csgNotPub.SandboxReport
		}
		c.JSON(http.StatusNotFound, payload)
		return
	}
	if strings.Contains(err.Error(), "403") {
		c.JSON(http.StatusForbidden, gin.H{"error": err.Error()})
		return
	}
	if strings.Contains(err.Error(), "404") {
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		return
	}
	if strings.Contains(err.Error(), "409") {
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
		return
	}
	if errors.Is(err, diff.ErrRecordNotReplay) || strings.Contains(err.Error(), "400") {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
}

// ---------- ADR-39 Phase 3 (M69): 边界草稿批量生成、草稿试跑与批量转正 ----------

type generateDraftsReq struct {
	FieldPaths []string `json:"field_paths"`
	MaxDrafts  int      `json:"max_drafts"`
}

type boundaryDraftSpec struct {
	FieldPath string
	NewVal    interface{}
	Label     string
}

func cloneJSONObject(src map[string]interface{}) map[string]interface{} {
	if len(src) == 0 {
		return map[string]interface{}{}
	}
	raw, err := json.Marshal(src)
	if err != nil {
		return map[string]interface{}{}
	}
	var dst map[string]interface{}
	if err := json.Unmarshal(raw, &dst); err != nil || dst == nil {
		return map[string]interface{}{}
	}
	return dst
}

func setNestedJSONValue(root map[string]interface{}, fieldPath string, val interface{}) {
	parts := strings.Split(strings.TrimSpace(fieldPath), ".")
	if len(parts) == 0 {
		return
	}
	cur := root
	for i := 0; i < len(parts)-1; i++ {
		p := parts[i]
		nextMap, ok := cur[p].(map[string]interface{})
		if !ok || nextMap == nil {
			nextMap = map[string]interface{}{}
			cur[p] = nextMap
		}
		cur = nextMap
	}
	cur[parts[len(parts)-1]] = val
}

func getNestedJSONValue(root map[string]interface{}, fieldPath string) interface{} {
	parts := strings.Split(strings.TrimSpace(fieldPath), ".")
	var cur interface{} = root
	for _, p := range parts {
		m, ok := cur.(map[string]interface{})
		if !ok || m == nil {
			return nil
		}
		cur = m[p]
	}
	return cur
}

func collectBoundarySpecs(
	fields []decoder.ProtoFieldNodeDTO,
	coveredEnums map[string]map[string]bool,
	filterSet map[string]bool,
) []boundaryDraftSpec {
	var specs []boundaryDraftSpec
	var walk func(list []decoder.ProtoFieldNodeDTO)
	walk = func(list []decoder.ProtoFieldNodeDTO) {
		for _, f := range list {
			fp := strings.TrimSpace(f.FieldPath)
			if fp == "" {
				fp = f.Name
			}
			if f.Kind == "MESSAGE" && f.Cardinality != "REPEATED" && len(f.Children) > 0 {
				walk(f.Children)
				continue
			}
			if len(filterSet) > 0 && !filterSet[fp] {
				continue
			}
			if f.IsMap {
				continue
			}
			if f.Cardinality == "REPEATED" {
				specs = append(specs, boundaryDraftSpec{FieldPath: fp, NewVal: []interface{}{}, Label: "empty-list"})
				continue
			}
			switch f.Kind {
			case "INT32", "SINT32", "SFIXED32":
				specs = append(specs,
					boundaryDraftSpec{FieldPath: fp, NewVal: 0, Label: "0"},
					boundaryDraftSpec{FieldPath: fp, NewVal: -1, Label: "-1"},
				)
			case "INT64", "SINT64", "SFIXED64":
				specs = append(specs,
					boundaryDraftSpec{FieldPath: fp, NewVal: "0", Label: "0"},
					boundaryDraftSpec{FieldPath: fp, NewVal: "-1", Label: "-1"},
				)
			case "UINT32", "FIXED32":
				specs = append(specs, boundaryDraftSpec{FieldPath: fp, NewVal: 0, Label: "0"})
			case "UINT64", "FIXED64":
				specs = append(specs, boundaryDraftSpec{FieldPath: fp, NewVal: "0", Label: "0"})
			case "FLOAT", "DOUBLE":
				specs = append(specs, boundaryDraftSpec{FieldPath: fp, NewVal: 0, Label: "0"})
			case "STRING":
				specs = append(specs, boundaryDraftSpec{FieldPath: fp, NewVal: "", Label: "empty"})
			case "ENUM":
				cov := coveredEnums[fp]
				for _, ev := range f.EnumValues {
					numKey := fmt.Sprintf("%d", ev.Number)
					if cov != nil && (cov[ev.Name] || cov[numKey]) {
						continue
					}
					specs = append(specs, boundaryDraftSpec{FieldPath: fp, NewVal: ev.Name, Label: ev.Name})
				}
			}
		}
	}
	walk(fields)
	return specs
}

// GenerateMutationDrafts POST /api/golden-suites/:id/items/:itemId/generate-drafts
func GenerateMutationDrafts(c *gin.Context) {
	suiteID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的套件 ID"})
		return
	}
	itemID, err := strconv.ParseUint(c.Param("itemId"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的用例 ID"})
		return
	}

	var req generateDraftsReq
	if c.Request.ContentLength > 0 {
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数格式错误: " + err.Error()})
			return
		}
	}
	maxDrafts := req.MaxDrafts
	if maxDrafts <= 0 {
		maxDrafts = 20
	}
	if maxDrafts > 50 {
		maxDrafts = 50
	}

	productID := GetProductID(c)
	ctx := c.Request.Context()
	suite, findErr := findGoldenSuiteInProduct(models.DB.WithContext(ctx), productID, suiteID)
	if findErr != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "黄金契约套件不存在"})
		return
	}

	var seedItem models.GoldenSuiteItem
	if err := models.DB.WithContext(ctx).Where("suite_id = ? AND id = ?", suite.ID, itemID).First(&seedItem).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "种子黄金用例不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询种子用例失败: " + err.Error()})
		return
	}

	uc := commonAuth.GetUserContext(c)
	if seedItem.ItemStatus == models.GoldenItemStatusDraft && seedItem.CreatedBy != uc.UserID {
		c.JSON(403, gin.H{"error": "只能使用本人草稿生成用例"})
		return
	}
	parsedSeed, pErr := crosrpc.ParsePacket(seedItem.RawReqPacket)
	if pErr != nil || parsedSeed == nil || parsedSeed.Req == nil {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"code": diff.ErrCodeSeedFrameTruncated, "error": "种子请求帧无法解析"})
		return
	}
	if parsedSeed.Req.ReqType == crosrpc.ReqTypeOneway {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"code": diff.ErrCodeOnewayUnsupported, "error": "单向接口不支持生成变异草稿"})
		return
	}

	reg := GlobalDecoderRegistry
	if reg == nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Schema 解码注册表未就绪"})
		return
	}
	tree, foundOp, tErr := reg.GetOperationSchemaTreeByMethodForProduct(productID, seedItem.ServiceName, seedItem.Operation)
	if tErr != nil || tree == nil || tree.ReqMessage == nil {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"code": diff.ErrCodeSchemaNotFound, "error": "未找到目标接口的请求 Schema 定义"})
		return
	}
	if foundOp != nil && (foundOp.ClientStreaming || foundOp.ServerStreaming) {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"code": diff.ErrCodeStreamingUnsupported, "error": "流式接口不支持生成变异草稿"})
		return
	}

	seedPayloadBytes := seedItem.RawReqPacket[parsedSeed.PayloadOffset:]
	decRes, _ := reg.DecodePayloadWithUnknownCheckForProduct(productID, seedItem.ServiceName, seedItem.Operation, crosrpc.MsgTypeReq, seedPayloadBytes)
	var seedMap map[string]interface{}
	if len(decRes.JSONBytes) > 0 {
		if uErr := json.Unmarshal(decRes.JSONBytes, &seedMap); uErr != nil {
			seedMap = map[string]interface{}{}
		}
	}
	if seedMap == nil {
		seedMap = map[string]interface{}{}
	}

	// 统计同接口既有套件用例已覆盖的枚举值，优先裂变未覆盖枚举
	var sameOpItems []models.GoldenSuiteItem
	models.DB.WithContext(ctx).
		Where("suite_id = ? AND service_name = ? AND operation = ? AND (item_status<>? OR created_by=?)", suite.ID, seedItem.ServiceName, seedItem.Operation, models.GoldenItemStatusDraft, uc.UserID).
		Find(&sameOpItems)
	coveredEnums := make(map[string]map[string]bool)
	for _, it := range sameOpItems {
		pIt, err := crosrpc.ParsePacket(it.RawReqPacket)
		if err != nil || pIt == nil || len(it.RawReqPacket) < pIt.PayloadOffset {
			continue
		}
		dIt, _ := reg.DecodePayloadWithUnknownCheckForProduct(productID, it.ServiceName, it.Operation, crosrpc.MsgTypeReq, it.RawReqPacket[pIt.PayloadOffset:])
		if len(dIt.JSONBytes) == 0 {
			continue
		}
		var mIt map[string]interface{}
		if json.Unmarshal(dIt.JSONBytes, &mIt) != nil || mIt == nil {
			continue
		}
		for _, f := range tree.ReqMessage.Fields {
			if f.Kind != "ENUM" {
				continue
			}
			fp := strings.TrimSpace(f.FieldPath)
			if fp == "" {
				fp = f.Name
			}
			if val := getNestedJSONValue(mIt, fp); val != nil {
				if coveredEnums[fp] == nil {
					coveredEnums[fp] = make(map[string]bool)
				}
				coveredEnums[fp][fmt.Sprintf("%v", val)] = true
			}
		}
	}

	filterSet := make(map[string]bool, len(req.FieldPaths))
	for _, p := range req.FieldPaths {
		if tp := strings.TrimSpace(p); tp != "" {
			filterSet[tp] = true
		}
	}

	var existingMocks []agentproto.MockRuleDownstream
	if len(seedItem.ScopedMocks) > 0 {
		if uErr := json.Unmarshal(seedItem.ScopedMocks, &existingMocks); uErr != nil {
			existingMocks = nil
		}
	}
	seedFP := diff.ComputeMutationReqFingerprint(seedPayloadBytes, existingMocks)
	seenFPs := map[string]bool{seedFP: true}

	specs := collectBoundarySpecs(tree.ReqMessage.Fields, coveredEnums, filterSet)

	type preparedDraft struct {
		Name      string
		ReqFrame  []byte
		PatchJSON datatypes.JSON
	}
	var toCreate []preparedDraft
	for _, spec := range specs {
		if len(toCreate) >= maxDrafts {
			break
		}
		candMap := cloneJSONObject(seedMap)
		oldVal := getNestedJSONValue(seedMap, spec.FieldPath)
		setNestedJSONValue(candMap, spec.FieldPath, spec.NewVal)
		candJSONBytes, mErr := json.Marshal(candMap)
		if mErr != nil {
			continue
		}
		pbPayload, _, eErr := reg.EncodeJSONToProtoPayloadForProduct(productID, seedItem.ServiceName, seedItem.Operation, crosrpc.MsgTypeReq, candJSONBytes)
		if eErr != nil {
			continue
		}
		fp := diff.ComputeMutationReqFingerprint(pbPayload, existingMocks)
		if seenFPs[fp] {
			continue
		}
		seenFPs[fp] = true

		rebuiltFrame, fErr := crosrpc.RebuildReqFrame(seedItem.RawReqPacket, pbPayload, 0, true)
		if fErr != nil {
			continue
		}
		patches := []models.MutationPatch{{
			TargetScope: "REQ",
			FieldPath:   spec.FieldPath,
			Action:      "SET",
			OldValue:    oldVal,
			NewValue:    spec.NewVal,
		}}
		patchRaw, _ := json.Marshal(patches)
		toCreate = append(toCreate, preparedDraft{
			Name:      fmt.Sprintf("%s [边界:%s=%s]", seedItem.Name, spec.FieldPath, spec.Label),
			ReqFrame:  rebuiltFrame,
			PatchJSON: datatypes.JSON(patchRaw),
		})
	}

	if len(toCreate) == 0 {
		c.JSON(http.StatusCreated, gin.H{
			"created_count": 0,
			"items":         []models.GoldenSuiteItemSummary{},
		})
		return
	}

	var createdItems []models.GoldenSuiteItem
	if txErr := models.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		nextOrder, ordErr := allocateNextOrderNoLocked(tx, suite.ID)
		if ordErr != nil {
			return ordErr
		}
		for i, pd := range toCreate {
			parentID := seedItem.ID
			rec := models.GoldenSuiteItem{
				SuiteID:                 suite.ID,
				OrderNo:                 nextOrder + i,
				Name:                    pd.Name,
				OriginType:              models.GoldenItemOriginMutated,
				ItemStatus:              models.GoldenItemStatusDraft,
				CreatedBy:               uc.UserID,
				EventInjectionSnapshots: seedItem.EventInjectionSnapshots,
				CSGSnapshots:            seedItem.CSGSnapshots,
				ParentItemID:            &parentID,
				MutationPatchJSON:       pd.PatchJSON,
				VerificationMode:        models.VerificationModeBaselineDiff,
				StrictMockMatch:         seedItem.StrictMockMatch,
				SourceSessionID:         seedItem.SourceSessionID,
				SourceRecordID:          seedItem.SourceRecordID,
				ServiceName:             seedItem.ServiceName,
				Operation:               seedItem.Operation,
				RawReqPacket:            pd.ReqFrame,
				RawRspPacket:            []byte{},
				BaselineStatus:          0,
				RspSegCount:             1,
				ScopedMocks:             seedItem.ScopedMocks,
				EgressEndpoints:         seedItem.EgressEndpoints,
				MaskRulesJSON:           seedItem.MaskRulesJSON,
			}
			if cErr := tx.Create(&rec).Error; cErr != nil {
				return cErr
			}
			createdItems = append(createdItems, rec)
		}
		// D5: 仅写 DRAFT 用例，绝对不递增 GoldenSuite.ItemCount
		return nil
	}); txErr != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "持久化边界草稿用例失败: " + txErr.Error()})
		return
	}

	summaries := make([]models.GoldenSuiteItemSummary, 0, len(createdItems))
	for _, it := range createdItems {
		summaries = append(summaries, it.ToSummary())
	}
	recordAudit(c, "generate_drafts", commonModels.AuditLevelP2, "生成个人草稿", "golden_suite", suite.ID, suite.Name, nil, summaries)
	c.JSON(http.StatusCreated, gin.H{
		"created_count": len(summaries),
		"items":         summaries,
	})
}

// ExecuteGoldenSuiteDrafts POST /api/golden-suites/:id/execute-drafts
func ExecuteGoldenSuiteDrafts(c *gin.Context) {
	suiteID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的套件 ID"})
		return
	}
	var req diff.ExecuteDraftsReq
	vid, versionErr := requestVersion(c)
	if versionErr != nil {
		versionError(c, versionErr)
		return
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求参数格式错误: " + err.Error()})
		return
	}
	if vid != 0 {
		req.VersionID = vid
	}
	req.ProductID = GetProductID(c)
	req.SuiteID = suiteID

	uc := commonAuth.GetUserContext(c)
	userID := uint(0)
	isAdmin := isCurrentUserAdmin(uc)
	if uc != nil {
		userID = uc.UserID
	}

	sched := GetGlobalReplayScheduler()
	if sched == nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "重放调度器未初始化"})
		return
	}
	task, count, execErr := sched.ExecuteGoldenSuiteDrafts(c.Request.Context(), req, userID, isAdmin)
	if execErr != nil {
		writeMutationErrorResponse(c, execErr)
		return
	}
	c.JSON(http.StatusCreated, gin.H{
		"task":       task,
		"item_count": count,
	})
}

type batchStatusReq struct {
	ItemIDs           []uint64 `json:"item_ids" binding:"required"`
	TargetStatus      string   `json:"target_status" binding:"required"`
	AdoptReplayTaskID *uint64  `json:"adopt_replay_task_id"`
}

// BatchUpdateGoldenSuiteItemStatus PATCH /api/golden-suites/:id/items/batch-status
func BatchUpdateGoldenSuiteItemStatus(c *gin.Context) {
	suiteID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "非法的套件 ID"})
		return
	}
	var req batchStatusReq
	if err := c.ShouldBindJSON(&req); err != nil || len(req.ItemIDs) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请指定有效的 item_ids 与 target_status"})
		return
	}
	targetStatus := strings.ToUpper(strings.TrimSpace(req.TargetStatus))
	if targetStatus != models.GoldenItemStatusActive &&
		targetStatus != models.GoldenItemStatusDraft &&
		targetStatus != models.GoldenItemStatusDisabled {
		c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("非法的目标状态 %s", req.TargetStatus)})
		return
	}

	uc := commonAuth.GetUserContext(c)
	productID := GetProductID(c)
	ctx := c.Request.Context()

	suite, findErr := findGoldenSuiteInProduct(models.DB.WithContext(ctx), productID, suiteID)
	if findErr != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "黄金契约套件不存在"})
		return
	}

	var updatedItems []models.GoldenSuiteItem
	var newActiveCount, newDraftCount int
	txErr := models.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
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

		if !canManageGoldenSuiteActiveItems(ctx, tx, lockedSuite.ArchProcessID, uc) {
			return errGoldenForbidden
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
					if vErr := diff.ValidateAssertionRules(GlobalDecoderRegistry, productID, it.ServiceName, it.Operation, rules); vErr != nil {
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

		cnt, cntErr := refreshSuiteActiveItemCountTx(tx, suite.ID)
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
		writeMutationErrorResponse(c, txErr)
		return
	}

	summaries := make([]models.GoldenSuiteItemSummary, 0, len(updatedItems))
	for _, it := range updatedItems {
		summaries = append(summaries, it.ToSummary())
	}

	recordAudit(c, "batch_status_golden_items", commonModels.AuditLevelP2,
		fmt.Sprintf("批量变更黄金套件 #%d 的 %d 条用例状态为 %s (生效=%d, 草稿=%d)", suite.ID, len(summaries), targetStatus, newActiveCount, newDraftCount),
		"golden_suite", suite.ID, suite.Name, nil, gin.H{"target_status": targetStatus, "item_ids": req.ItemIDs})

	c.JSON(http.StatusOK, gin.H{
		"updated_count":    len(summaries),
		"item_count":       newActiveCount,
		"draft_item_count": newDraftCount,
		"items":            summaries,
	})
}

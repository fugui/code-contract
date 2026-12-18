package diff

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	commonAudit "code-common/backend/audit"
	"code-contract/config"
	"code-contract/internal/server/callgraph"
	"code-contract/internal/server/decoder"
	"code-contract/internal/server/hub"
	"code-contract/internal/server/topology"
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"code-contract/pkg/crosrpc"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

const (
	// ErrCodeSeedFrameTruncated 种子请求帧截断，禁止重封包
	ErrCodeSeedFrameTruncated = "SEED_FRAME_TRUNCATED"
	// ErrCodeUnsupportedMsgType 种子帧消息类型不支持重封包
	ErrCodeUnsupportedMsgType = "UNSUPPORTED_MSG_TYPE"
	// ErrCodeStreamingUnsupported 流式接口暂不支持单包变异派生
	ErrCodeStreamingUnsupported = "STREAMING_UNSUPPORTED"
	// ErrCodeSchemaNotFound 目标方法缺少生效 Protobuf 描述符
	ErrCodeSchemaNotFound = "SCHEMA_NOT_FOUND"
	// ErrCodeOnewayUnsupported 单向 Oneway 请求暂不支持变异派生
	ErrCodeOnewayUnsupported = "ONEWAY_MUTATION_UNSUPPORTED"
	// ErrCodePayloadTooLarge 变异后载荷超出 CROS 帧长度上限
	ErrCodePayloadTooLarge = "PAYLOAD_TOO_LARGE"
	// ErrCodeFingerprintMismatch 试跑请求指纹与待保存请求载荷或 Mock 不一致
	ErrCodeFingerprintMismatch = "FINGERPRINT_MISMATCH"
	// ErrCodeSchemaValidationFailed JSON 参数强校验失败
	ErrCodeSchemaValidationFailed = "SCHEMA_VALIDATION_FAILED"
)

// MutationValidationError 表示用例变异流水线中的 422 语义与 Schema 校验失败
type MutationValidationError struct {
	Code        string                         `json:"code"`
	Message     string                         `json:"error"`
	FieldErrors []decoder.FieldValidationError `json:"field_errors,omitempty"`
}

func (e *MutationValidationError) Error() string {
	return fmt.Sprintf("422 Unprocessable Entity (%s): %s", e.Code, e.Message)
}

// MutatedSeedBuildResult 承载经 Schema 校验并完成 CROS 重封包后的请求构建结果
type MutatedSeedBuildResult struct {
	RebuiltReqFrame      []byte
	MutatedPayload       []byte
	MutatedPayloadSHA256 string
	SeedJSON             []byte
	Patches              []models.MutationPatch
}

// DecodedScopedMockDTO 供工坊 Tab 2 编辑下游 Mock 应答使用的解码摘要 (ADR-39 D4)
type DecodedScopedMockDTO struct {
	Index          int             `json:"index"`
	DstTag         string          `json:"dst_tag,omitempty"`
	ServiceName    string          `json:"service_name"`
	Operation      string          `json:"operation"`
	StatusCode     uint64          `json:"status_code"`
	ReqPayloadJSON json.RawMessage `json:"req_payload_json"`
	RspPayloadJSON json.RawMessage `json:"rsp_payload_json"`
}

// StructuredMockMutation 声明从工坊 Tab 2 发起的结构化下游 Mock 增改删操作
type StructuredMockMutation struct {
	Action         string          `json:"action"` // "UPDATE" | "ADD" | "REMOVE"
	Index          *int            `json:"index,omitempty"`
	ServiceName    string          `json:"service_name"`
	Operation      string          `json:"operation"`
	DstTag         string          `json:"dst_tag,omitempty"`
	StatusCode     *uint64         `json:"status_code,omitempty"`
	ReqPayloadJSON json.RawMessage `json:"req_payload_json,omitempty"`
	RspPayloadJSON json.RawMessage `json:"rsp_payload_json,omitempty"`
}

// MutateDebugReq 单包变异试跑请求 (ADR-39 §4)
type MutateDebugReq struct {
	VersionID           uint                            `json:"version_id,omitempty"`
	ProductID           uint                            `json:"-"`
	SourceType          string                          `json:"source_type"`
	SeedSourceID        uint64                          `json:"source_id"`
	TargetProcessID     uint64                          `json:"target_process_id"`
	Name                string                          `json:"name"`
	CSGStrategy         string                          `json:"csg_strategy"`
	CSGAddr             string                          `json:"csg_addr"`
	ExplicitDialAddr    string                          `json:"explicit_dial_addr"`
	StrictDialTarget    *bool                           `json:"strict_dial_target"`
	ReqPayloadJSON      json.RawMessage                 `json:"req_payload_json"`
	ScopedMockOverrides []agentproto.MockRuleDownstream `json:"scoped_mock_overrides"`
	ScopedMockMutations []StructuredMockMutation        `json:"scoped_mock_mutations"`
	StrictMockMatch     bool                            `json:"strict_mock_match"`
	ExtraIgnorePaths    []string                        `json:"extra_ignore_paths"`
	TimeoutMs           int                             `json:"timeout_ms"`
}

// MutateDebugResp 单包变异试跑响应
type MutateDebugResp struct {
	Task            *models.ReplayTask     `json:"task"`
	ReqFingerprint  string                 `json:"req_fingerprint"`
	MutationPatches []models.MutationPatch `json:"mutation_patches"`
}

type canonicalMockDigestItem struct {
	DstTag   string   `json:"dst_tag"`
	ReqHex   string   `json:"req_hex"`
	RspHexes []string `json:"rsp_hexes"`
}

// ComputeReqPayloadSHA256 计算请求 Protobuf 载荷 SHA-256 摘要
func ComputeReqPayloadSHA256(reqPayload []byte) string {
	sum := sha256.Sum256(reqPayload)
	return hex.EncodeToString(sum[:])
}

// ComputeMutationReqFingerprint 计算单次试跑请求指纹 SHA-256(mutatedReqPayload || 0x00 || canonicalScopedMocksDigest)
func ComputeMutationReqFingerprint(reqPayload []byte, scopedMocks []agentproto.MockRuleDownstream) string {
	canonical := make([]canonicalMockDigestItem, 0, len(scopedMocks))
	for _, m := range scopedMocks {
		rspHexes := make([]string, 0, len(m.RspPackets))
		for _, rp := range m.RspPackets {
			rspHexes = append(rspHexes, hex.EncodeToString(rp))
		}
		canonical = append(canonical, canonicalMockDigestItem{
			DstTag:   m.DstTag,
			ReqHex:   hex.EncodeToString(m.ReqPacket),
			RspHexes: rspHexes,
		})
	}
	sort.Slice(canonical, func(i, j int) bool {
		if canonical[i].DstTag != canonical[j].DstTag {
			return canonical[i].DstTag < canonical[j].DstTag
		}
		if canonical[i].ReqHex != canonical[j].ReqHex {
			return canonical[i].ReqHex < canonical[j].ReqHex
		}
		return strings.Join(canonical[i].RspHexes, ",") < strings.Join(canonical[j].RspHexes, ",")
	})
	mocksJSON, err := json.Marshal(canonical)
	if err != nil {
		mocksJSON = []byte("[]")
	}

	h := sha256.New()
	h.Write(reqPayload)
	h.Write([]byte{0x00})
	h.Write(mocksJSON)
	return hex.EncodeToString(h.Sum(nil))
}

// ValidateAndRebuildMutationSeed 执行前置 422 拒收、Protobuf Schema 严格编码及 CROS 请求帧无损重封包
func ValidateAndRebuildMutationSeed(
	dec *decoder.Registry,
	productID uint,
	serviceName, operation string,
	seedRawReq []byte,
	isTruncated bool,
	exchangeType string,
	mutatedReqJSON []byte,
) (*MutatedSeedBuildResult, error) {
	if isTruncated || len(seedRawReq) < crosrpc.CommHeadLen {
		return nil, &MutationValidationError{
			Code:    ErrCodeSeedFrameTruncated,
			Message: "种子请求帧已被截断或长度不足，禁止变异重封包",
		}
	}

	parsed, parseErr := crosrpc.ParsePacket(seedRawReq)
	if parseErr != nil || parsed == nil || parsed.IsTruncated {
		return nil, &MutationValidationError{
			Code:    ErrCodeSeedFrameTruncated,
			Message: fmt.Sprintf("种子请求帧解析失败或为截断帧: %v", parseErr),
		}
	}
	if parsed.Comm.MsgType != crosrpc.MsgTypeReq || parsed.Req == nil {
		return nil, &MutationValidationError{
			Code:    ErrCodeUnsupportedMsgType,
			Message: fmt.Sprintf("仅支持普通请求帧 (MsgType=2)，当前帧类型为 %d", parsed.Comm.MsgType),
		}
	}
	if exchangeType == models.ExchangeOneway || parsed.Req.ReqType == crosrpc.ReqTypeOneway {
		return nil, &MutationValidationError{
			Code:    ErrCodeOnewayUnsupported,
			Message: "单向 Oneway 请求无应答契约语义，暂不支持变异派生",
		}
	}

	if dec == nil {
		return nil, &MutationValidationError{
			Code:    ErrCodeSchemaNotFound,
			Message: "Schema 解码注册表未就绪",
		}
	}
	op := dec.LookupOperationForProduct(productID, strings.TrimSpace(serviceName), strings.TrimSpace(operation))
	if op == nil || op.ReqDesc == nil {
		return nil, &MutationValidationError{
			Code:    ErrCodeSchemaNotFound,
			Message: fmt.Sprintf("未找到方法 [%s.%s] 的有效 Protobuf Schema", serviceName, operation),
		}
	}
	if op.ClientStreaming || op.ServerStreaming {
		return nil, &MutationValidationError{
			Code:    ErrCodeStreamingUnsupported,
			Message: "流式 gRPC/CROS 接口暂不支持单包变异派生",
		}
	}

	seedPayload := seedRawReq[parsed.PayloadOffset:]
	seedDec, _ := dec.DecodePayloadWithUnknownCheckForProduct(productID, serviceName, operation, crosrpc.MsgTypeReq, seedPayload)

	mutPayload, fieldErrs, encErr := dec.EncodeJSONToProtoPayloadForProduct(productID, serviceName, operation, crosrpc.MsgTypeReq, mutatedReqJSON)
	if encErr != nil {
		if errors.Is(encErr, decoder.ErrSchemaNotFound) {
			return nil, &MutationValidationError{
				Code:    ErrCodeSchemaNotFound,
				Message: fmt.Sprintf("未找到方法 [%s.%s] 的请求 Schema", serviceName, operation),
			}
		}
		return nil, &MutationValidationError{
			Code:        ErrCodeSchemaValidationFailed,
			Message:     encErr.Error(),
			FieldErrors: fieldErrs,
		}
	}

	rebuiltReq, rebErr := crosrpc.RebuildReqFrame(seedRawReq, mutPayload, 0, true)
	if rebErr != nil {
		switch {
		case errors.Is(rebErr, crosrpc.ErrSeedFrameTruncated):
			return nil, &MutationValidationError{Code: ErrCodeSeedFrameTruncated, Message: rebErr.Error()}
		case errors.Is(rebErr, crosrpc.ErrUnsupportedMsgType):
			return nil, &MutationValidationError{Code: ErrCodeUnsupportedMsgType, Message: rebErr.Error()}
		case errors.Is(rebErr, crosrpc.ErrLengthTooLarge):
			return nil, &MutationValidationError{Code: ErrCodePayloadTooLarge, Message: rebErr.Error()}
		default:
			return nil, &MutationValidationError{Code: ErrCodeSeedFrameTruncated, Message: rebErr.Error()}
		}
	}

	patches := decoder.ComputeMutationPatches(seedDec.JSONBytes, mutatedReqJSON)
	return &MutatedSeedBuildResult{
		RebuiltReqFrame:      rebuiltReq,
		MutatedPayload:       mutPayload,
		MutatedPayloadSHA256: ComputeReqPayloadSHA256(mutPayload),
		SeedJSON:             seedDec.JSONBytes,
		Patches:              patches,
	}, nil
}

type resolvedMutationSeed struct {
	SourceType        string
	SyntheticKey      uint64
	ProductID         uint
	ArchProcessID     uint64
	SessionID         *uint64
	GoldenSuiteID     *uint64
	SourceRecordID    *uint64
	SuiteItemID       *uint64
	ServiceName       string
	Operation         string
	ExchangeType      string
	IsTruncated       bool
	RawReqPacket      []byte
	RawRspPacket      []byte
	BaselineStatus    uint64
	ScopedMocks       []agentproto.MockRuleDownstream
	CSGSnapshots      []agentproto.CSGSnapshotRecord
	HistoryEgressEPs  []agentproto.DownstreamEndpoint
	StrictMockDefault bool
}

func (s *ReplayScheduler) resolveMutationSeed(
	ctx context.Context,
	productID uint,
	sourceType string,
	sourceID uint64,
	userID uint,
	isAdmin bool,
) (*resolvedMutationSeed, error) {
	normType := strings.ToUpper(strings.TrimSpace(sourceType))
	switch normType {
	case "RECORD", "RPC_RECORD":
		var rec models.RpcRecord
		recQ := s.db.WithContext(ctx).Where("id = ?", sourceID)
		if productID > 0 {
			recQ = recQ.Where("product_id = ?", productID)
		}
		if err := recQ.First(&rec).Error; err != nil {
			return nil, errors.New("404 Not Found: 种子录制记录不存在")
		}
		if rec.Direction != models.RpcDirIngress || !rec.IsReplayable {
			return nil, ErrRecordNotReplay
		}

		var sess models.RecordingSession
		if err := s.db.WithContext(ctx).Where("id = ?", rec.SessionID).First(&sess).Error; err != nil {
			return nil, errors.New("404 Not Found: 关联录制会话不存在")
		}
		if sess.Scope == models.ScopePrivate && sess.OwnerID != userID && !isAdmin {
			return nil, ErrForbiddenPrivateSession
		}

		var recProc models.Process
		var archProcID uint64
		if err := s.db.WithContext(ctx).Select("id, arch_process_id").First(&recProc, rec.ProcessID).Error; err == nil {
			archProcID = recProc.ArchProcessID
		}

		var egressRecords []models.RpcRecord
		if qErr := s.db.WithContext(ctx).
			Where("session_id = ? AND direction = ? AND is_truncated = false AND exchange_type != ?", rec.SessionID, models.RpcDirEgress, models.ExchangeReqOnly).
			Limit(500).
			Find(&egressRecords).Error; qErr != nil {
			log.Printf("[MutateDebug] query egress records for session=%d failed: %v", rec.SessionID, qErr)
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
		var snaps []agentproto.CSGSnapshotRecord
		if len(sess.CSGSnapshots) > 0 {
			if uErr := json.Unmarshal(sess.CSGSnapshots, &snaps); uErr != nil {
				log.Printf("[MutateDebug] unmarshal session csg_snapshots=%d failed: %v", sess.ID, uErr)
			}
		}
		historyEPs := extractDownstreamEPsFromEgress(matchedEgress)
		sessID := sess.ID
		recID := rec.ID
		return &resolvedMutationSeed{
			SourceType:       "RECORD",
			SyntheticKey:     rec.ID,
			ProductID:        rec.ProductID,
			ArchProcessID:    archProcID,
			SessionID:        &sessID,
			SourceRecordID:   &recID,
			ServiceName:      rec.ServiceName,
			Operation:        rec.Operation,
			ExchangeType:     rec.ExchangeType,
			IsTruncated:      rec.IsTruncated,
			RawReqPacket:     rec.RawReqPacket,
			RawRspPacket:     rec.RawRspPacket,
			BaselineStatus:   uint64(rec.StatusCode),
			ScopedMocks:      scopedMocks,
			CSGSnapshots:     snaps,
			HistoryEgressEPs: historyEPs,
		}, nil

	case "SUITE_ITEM":
		var item models.GoldenSuiteItem
		if err := s.db.WithContext(ctx).Where("id = ?", sourceID).First(&item).Error; err != nil {
			return nil, errors.New("404 Not Found: 黄金契约种子用例不存在")
		}
		var suite models.GoldenSuite
		suiteQ := s.db.WithContext(ctx).Where("id = ?", item.SuiteID)
		if productID > 0 {
			suiteQ = suiteQ.Where("product_id = ?", productID)
		}
		if err := suiteQ.First(&suite).Error; err != nil {
			return nil, errors.New("404 Not Found: 所属黄金契约套件不存在")
		}
		if item.ItemStatus == models.GoldenItemStatusDraft && item.CreatedBy != userID {
			return nil, errors.New("403 只能调试本人草稿")
		}

		var scopedMocks []agentproto.MockRuleDownstream
		if len(item.ScopedMocks) > 0 {
			if uErr := json.Unmarshal(item.ScopedMocks, &scopedMocks); uErr != nil {
				log.Printf("[MutateDebug] unmarshal item scoped_mocks=%d failed: %v", item.ID, uErr)
			}
		}
		var snaps []agentproto.CSGSnapshotRecord
		if len(item.CSGSnapshots) > 0 {
			if uErr := json.Unmarshal(item.CSGSnapshots, &snaps); uErr != nil {
				log.Printf("[MutateDebug] unmarshal item csg_snapshots=%d failed: %v", item.ID, uErr)
			}
		}
		var eps []agentproto.DownstreamEndpoint
		if len(item.EgressEndpoints) > 0 {
			if uErr := json.Unmarshal(item.EgressEndpoints, &eps); uErr != nil {
				log.Printf("[MutateDebug] unmarshal item egress_endpoints=%d failed: %v", item.ID, uErr)
			}
		}
		suiteID := suite.ID
		itemID := item.ID
		return &resolvedMutationSeed{
			SourceType:        "SUITE_ITEM",
			SyntheticKey:      item.ID,
			ProductID:         suite.ProductID,
			ArchProcessID:     suite.ArchProcessID,
			SessionID:         item.SourceSessionID,
			GoldenSuiteID:     &suiteID,
			SourceRecordID:    item.SourceRecordID,
			SuiteItemID:       &itemID,
			ServiceName:       item.ServiceName,
			Operation:         item.Operation,
			RawReqPacket:      item.RawReqPacket,
			RawRspPacket:      item.RawRspPacket,
			BaselineStatus:    uint64(item.BaselineStatus),
			ScopedMocks:       scopedMocks,
			CSGSnapshots:      snaps,
			HistoryEgressEPs:  eps,
			StrictMockDefault: item.StrictMockMatch,
		}, nil

	default:
		return nil, fmt.Errorf("400 Bad Request: 无效的 source_type %q (必须为 RECORD 或 SUITE_ITEM)", sourceType)
	}
}

func extractDownstreamEPsFromEgress(egressRecords []models.RpcRecord) []agentproto.DownstreamEndpoint {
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

// MutateDebug 创建并调度一次触发源为 SINGLE_DEBUG 的单包变异试跑 (ADR-39 D2/D3)
func (s *ReplayScheduler) MutateDebug(
	ctx context.Context,
	req MutateDebugReq,
	userID uint,
	isAdmin bool,
) (*MutateDebugResp, error) {
	strategy, sErr := parseCSGStrategyOrErr(req.CSGStrategy)
	if sErr != nil {
		return nil, sErr
	}

	seed, err := s.resolveMutationSeed(ctx, req.ProductID, req.SourceType, req.SeedSourceID, userID, isAdmin)
	if err != nil {
		return nil, err
	}

	var targetProc models.Process
	if err := s.db.WithContext(ctx).Preload("Agent").Preload("ArchProcess").Where("id = ?", req.TargetProcessID).First(&targetProc).Error; err != nil {
		return nil, errors.New("404 Not Found: 目标进程不存在")
	}
	if targetProc.Agent == nil {
		return nil, errors.New("400 Bad Request: 目标进程未关联 Agent")
	}
	if targetProc.Agent.Scope == models.ScopePrivate && (targetProc.Agent.OwnerID == nil || *targetProc.Agent.OwnerID != userID) && !isAdmin {
		return nil, ErrForbiddenPrivateAgent
	}
	taskPID := req.ProductID
	if taskPID == 0 {
		taskPID = seed.ProductID
	}
	if targetProc.Agent.ProductID != seed.ProductID || (taskPID > 0 && targetProc.Agent.ProductID != taskPID) {
		return nil, errors.New("403 Forbidden: 种子来源与目标 Agent 不属于同一产品")
	}
	if seed.ArchProcessID > 0 && targetProc.ArchProcessID > 0 && seed.ArchProcessID != targetProc.ArchProcessID {
		return nil, fmt.Errorf("400 Bad Request: 架构同构校验失败，种子归属 ArchProcess(%d) 与目标实例 ArchProcess(%d) 不一致", seed.ArchProcessID, targetProc.ArchProcessID)
	}

	pinned, pinErr := s.ForAgent(ctx, targetProc.Agent, req.VersionID)
	if pinErr != nil {
		return nil, pinErr
	}
	s = pinned
	if err := s.validateBaseline(taskPID, seed.ServiceName, seed.Operation, seed.RawReqPacket, seed.RawRspPacket, len(seed.RawRspPacket) == 0); err != nil {
		return nil, err
	}
	built, bErr := ValidateAndRebuildMutationSeed(
		s.dec,
		taskPID,
		seed.ServiceName,
		seed.Operation,
		seed.RawReqPacket,
		seed.IsTruncated,
		seed.ExchangeType,
		req.ReqPayloadJSON,
	)
	if bErr != nil {
		return nil, bErr
	}

	effectiveMocks := seed.ScopedMocks
	if req.ScopedMockOverrides != nil {
		effectiveMocks = req.ScopedMockOverrides
	}
	allPatches := append([]models.MutationPatch{}, built.Patches...)
	if len(req.ScopedMockMutations) > 0 {
		mutMocks, mockPatches, mErr := ApplyStructuredMockMutations(s.dec, taskPID, effectiveMocks, req.ScopedMockMutations)
		if mErr != nil {
			return nil, mErr
		}
		effectiveMocks = mutMocks
		allPatches = append(allPatches, mockPatches...)
	}
	fingerprint := ComputeMutationReqFingerprint(built.MutatedPayload, effectiveMocks)

	timeoutMs := req.TimeoutMs
	if timeoutMs <= 0 {
		timeoutMs = 30000
	}
	taskName := strings.TrimSpace(req.Name)
	if taskName == "" {
		taskName = fmt.Sprintf("mutate-debug:%s.%s", seed.ServiceName, seed.Operation)
	}
	ignoreBytes, mErr := json.Marshal(req.ExtraIgnorePaths)
	if mErr != nil || len(req.ExtraIgnorePaths) == 0 {
		ignoreBytes = []byte("[]")
	}
	selIDsBytes, sMarshErr := json.Marshal([]uint64{seed.SyntheticKey})
	if sMarshErr != nil {
		selIDsBytes = []byte("[]")
	}

	archPID := targetProc.ArchProcessID
	if archPID == 0 {
		archPID = seed.ArchProcessID
	}
	bindings, err := models.EffectiveEventBindings(s.db.WithContext(ctx), taskPID, s.resolveEffectiveEventVersionID(taskPID, req.VersionID, &targetProc))
	if err != nil {
		return nil, err
	}
	entries := []models.RpcRecord{{ID: seed.SyntheticKey, ServiceName: seed.ServiceName, Operation: seed.Operation}}
	if _, err = CheckReplayCoverage(s.dec, taskPID, archPID, entries, bindings, nil, nil, nil); err != nil {
		return nil, err
	}
	tgtPID := targetProc.ID
	now := time.Now()
	task := &models.ReplayTask{
		ProductID:         taskPID,
		TaskNo:            fmt.Sprintf("RPL-%d", time.Now().UnixNano()),
		Name:              taskName,
		TriggerSource:     models.TriggerSourceSingleDebug,
		OwnerID:           userID,
		SessionID:         seed.SessionID,
		GoldenSuiteID:     seed.GoldenSuiteID,
		ArchProcessID:     archPID,
		TargetProcessID:   &tgtPID,
		AgentID:           targetProc.AgentID,
		SelectedRecordIDs: datatypes.JSON(selIDsBytes),
		ExtraIgnorePaths:  datatypes.JSON(ignoreBytes),
		TimeoutMs:         timeoutMs,
		CSGStrategy:       string(strategy),
		LifecycleState:    "ARMED",
		TotalRequests:     1,
		CreatedBy:         userID,
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	if err := s.createReplay(ctx, task); err != nil {
		return nil, fmt.Errorf("创建单包试跑任务失败: %w", err)
	}

	leaseTTL := calcReplayLeaseTTL(timeoutMs, 1)
	if err := hub.AcquireAgentLeases(ctx, s.db, []uint64{targetProc.AgentID}, models.AgentLeaseReplay, task.ID, userID, leaseTTL); err != nil {
		s.db.WithContext(ctx).Model(task).Updates(map[string]interface{}{
			"lifecycle_state": "FAILED",
			"error_message":   err.Error(),
		})
		return nil, err
	}

	if err := s.verifyReplayScope(ctx, task, &targetProc, req.CSGAddr, false, bindings, entries); err != nil {
		return nil, err
	}
	procCopy := targetProc
	execReq := s.buildMutateDebugExecReq(task, &procCopy, seed, built.RebuiltReqFrame, effectiveMocks, req.StrictMockMatch || seed.StrictMockDefault, req.CSGAddr)
	execReq.ExplicitDialAddr = strings.TrimSpace(req.ExplicitDialAddr)
	strictPin, strictOverridden := resolveStrictDialTarget(task.TriggerSource, req.StrictDialTarget)
	execReq.StrictDialTarget = strictPin

	initialReport, pErr := postExecuteReplayToAgent(ctx, s.httpClient, procCopy.Agent, execReq)
	if initialReport != nil && strictOverridden {
		initialReport.StrictPinOverridden = true
	}
	if pErr != nil {
		if relErr := hub.ReleaseAgentLeases(context.Background(), s.db, []uint64{task.AgentID}, models.AgentLeaseReplay, task.ID); relErr != nil {
			log.Printf("[MutateDebug] release agent lease task=%d failed: %v", task.ID, relErr)
		}
		s.markTaskFailedWithReport(task.ID, pErr.Error(), initialReport)
		var driftErr *CSGConflictError
		if errors.As(pErr, &driftErr) && driftErr.Code == agentproto.ErrCodeDialTargetDrift {
			recordDialTargetAudit(task, initialReport, driftErr, strictOverridden, userID)
		}
		return nil, pErr
	}
	if initialReport != nil {
		reportUpdates := map[string]interface{}{}
		applySandboxReportToTaskUpdates(reportUpdates, task, initialReport)
		if len(reportUpdates) > 0 {
			if upErr := s.db.WithContext(ctx).Model(&models.ReplayTask{}).Where("id = ?", task.ID).Updates(reportUpdates).Error; upErr != nil {
				log.Printf("[MutateDebug] update sandbox report task=%d failed: %v", task.ID, upErr)
			}
		}
		recordDialTargetAudit(task, initialReport, nil, strictOverridden, userID)
	}

	taskCopy := *task
	go s.pollAndEvaluateMutateDebug(&taskCopy, &procCopy, seed, fingerprint, req.ExtraIgnorePaths, initialReport)

	commonAudit.Push(&models.SysAuditLog{
		CreatedAt:  time.Now(),
		Service:    config.ServiceName,
		Module:     config.ModuleKey,
		Action:     "mutate_debug_replay",
		Level:      "P3",
		Summary:    fmt.Sprintf("发起单包变异试跑: task=%s, source=%s:%d, targetProc=%s", task.Name, seed.SourceType, req.SeedSourceID, targetProc.Name),
		TargetType: "replay_task",
		TargetID:   fmt.Sprintf("%d", task.ID),
		UserID:     userID,
		Username:   fmt.Sprintf("user_%d", userID),
		StatusCode: 201,
	})

	return &MutateDebugResp{
		Task:            task,
		ReqFingerprint:  fingerprint,
		MutationPatches: allPatches,
	}, nil
}

func (s *ReplayScheduler) buildMutateDebugExecReq(
	task *models.ReplayTask,
	targetProc *models.Process,
	seed *resolvedMutationSeed,
	rebuiltReq []byte,
	effectiveMocks []agentproto.MockRuleDownstream,
	strictMock bool,
	csgAddr string,
) agentproto.ExecuteReplayReq {
	downstreams, _ := topology.CompileProcessDownstreams(s.db, targetProc.ID, nil, seed.HistoryEgressEPs)
	targetProc.FillFromArchProcess()

	var targetPIDs []uint32
	if len(targetProc.ObservedPIDs) > 0 {
		if uErr := json.Unmarshal(targetProc.ObservedPIDs, &targetPIDs); uErr != nil {
			log.Printf("[MutateDebug] unmarshal observed_pids proc=%d failed: %v", targetProc.ID, uErr)
		}
	}
	var obsTransports []string
	if len(targetProc.ObservedTransports) > 0 {
		if uErr := json.Unmarshal(targetProc.ObservedTransports, &obsTransports); uErr != nil {
			log.Printf("[MutateDebug] unmarshal observed_transports proc=%d failed: %v", targetProc.ID, uErr)
		}
	}
	fallbackHostIP := ""
	if targetProc.Agent != nil {
		fallbackHostIP = extractHostIPFromURL(targetProc.Agent.Endpoint)
	}
	effectiveCSG := strings.TrimSpace(csgAddr)
	if effectiveCSG == "" {
		effectiveCSG = strings.TrimSpace(targetProc.CSGEndpoint)
	}

	spec := agentproto.ProcessMonitorSpec{
		ProcessID:   targetProc.ID,
		ListenIP:    targetProc.EffectiveListenIP(),
		ListenPort:  uint16(targetProc.EffectiveListenPort),
		CmdPattern:  targetProc.CmdPattern,
		RootPath:    targetProc.EffectiveRootPath(),
		TargetPIDs:  targetPIDs,
		Transports:  obsTransports,
		Downstreams: downstreams,
		CSGAddr:     effectiveCSG,
	}

	scopedMap := make(map[uint64][]agentproto.MockRuleDownstream)
	if len(effectiveMocks) > 0 {
		scopedMap[seed.SyntheticKey] = effectiveMocks
	}
	strat := agentproto.CSGReplayStrategy(task.CSGStrategy)
	targetSvcs := collectReplayTargetServices(s.db, strat, task.ArchProcessID, []string{seed.ServiceName}, nil, scopedMap, seed.CSGSnapshots)

	return agentproto.ExecuteReplayReq{
		TaskID:         task.ID,
		ProcessSpec:    spec,
		TimeoutMs:      task.TimeoutMs,
		TriggerSource:  task.TriggerSource,
		CSGStrategy:    strat,
		CSGAddr:        effectiveCSG,
		FallbackHostIP: fallbackHostIP,
		CSGSnapshots:   seed.CSGSnapshots,
		TargetServices: targetSvcs,
		IngressRequests: [][]byte{
			rebuiltReq,
		},
		// 严禁填充 EgressMocks，防止全局兜底跨用例混池污染 (ADR-39 D4)
		IngressItems: []agentproto.ReplayIngressItem{{
			RecordID:        seed.SyntheticKey,
			RawReq:          rebuiltReq,
			StrictMockMatch: strictMock,
		}},
		ScopedEgressMocks: scopedMap,
	}
}

func (s *ReplayScheduler) pollAndEvaluateMutateDebug(
	task *models.ReplayTask,
	targetProc *models.Process,
	seed *resolvedMutationSeed,
	fingerprint string,
	ignorePaths []string,
	initialReport *agentproto.CSGSandboxReport,
) {
	startAt := time.Now()
	persistedTerminal := false
	ctx, cancel := context.WithTimeout(context.Background(), calcReplayPollTimeout(task.TimeoutMs, 1))
	defer cancel()
	defer func() {
		if relErr := hub.ReleaseAgentLeases(context.Background(), s.db, []uint64{task.AgentID}, models.AgentLeaseReplay, task.ID); relErr != nil {
			log.Printf("[MutateDebug] deferred release lease task=%d failed: %v", task.ID, relErr)
		}
	}()
	defer func() {
		if rec := recover(); rec != nil {
			log.Printf("[MutateDebug] 任务 %d 评估阶段发生 panic: %v", task.ID, rec)
			s.markTaskFailed(task.ID, fmt.Sprintf("单包试跑评估异常: %v", rec))
			persistedTerminal = true
			return
		}
		if !persistedTerminal {
			s.markTaskFailed(task.ID, "单包试跑评估异常中止，已按失败收敛")
		}
	}()

	if err := s.advanceReplay(task.ID, map[string]any{"lifecycle_state": "INJECTING", "started_at": time.Now()}); err != nil {
		persistedTerminal = true
		return
	}

	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()

	var result *agentproto.ReplayTaskResultResp
	pollURL := fmt.Sprintf("%s/agent/v1/replays/%d/result", targetProc.Agent.Endpoint, task.ID)

	for {
		select {
		case <-ctx.Done():
			s.markTaskFailed(task.ID, "等待单包试跑执行超时")
			persistedTerminal = true
			return
		case <-ticker.C:
			pReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, pollURL, nil)
			if targetProc.Agent.ClaimCode != "" {
				pReq.Header.Set(agentproto.HeaderClaimCode, targetProc.Agent.ClaimCode)
			}
			pResp, pErr := s.httpClient.Do(pReq)
			if pErr == nil {
				if pResp.StatusCode == http.StatusOK {
					var res agentproto.ReplayTaskResultResp
					if decErr := json.NewDecoder(pResp.Body).Decode(&res); decErr == nil {
						_ = pResp.Body.Close()
						result = &res
						log.Printf("[MutateDebug] 任务 %d 拉取执行结果成功: status=%s elapsed_ms=%d mock_hit=%d mock_miss=%d",
							task.ID, res.Status, time.Since(startAt).Milliseconds(), res.MockHitCount, res.MockMissCount)
						goto EVALUATE_MUTATE
					}
				}
				_ = pResp.Body.Close()
			}
		}
	}

EVALUATE_MUTATE:
	detailMap := extractReplayItemDetails(result)
	d, hasDetail := detailMap[seed.SyntheticKey]
	if !hasDetail && result != nil && len(result.Items) == 1 {
		d = result.Items[0]
		hasDetail = true
	}

	resultFallback := ""
	if result != nil {
		resultFallback = result.Status
	}

	eval := evaluateMutateDebugItem(s.dec, task.ProductID, seed, &d, hasDetail, resultFallback, ignorePaths)

	diffBytes, mDiffErr := json.Marshal(eval.FieldDiffs)
	if mDiffErr != nil {
		diffBytes = []byte("[]")
	}
	mockTraceBytes, mTraceErr := json.Marshal(eval.MockTrace)
	if mTraceErr != nil {
		mockTraceBytes = []byte("[]")
	}

	rItem := models.ReplayItem{
		TaskID:           task.ID,
		RecordID:         seed.SourceRecordID,
		SuiteItemID:      seed.SuiteItemID,
		SeqNo:            1,
		ServiceName:      SanitizeTextForPG(seed.ServiceName),
		Operation:        SanitizeTextForPG(seed.Operation),
		ResultStatus:     eval.ResultStatus,
		LatencyUs:        eval.LatencyUs,
		ActualStatus:     models.U64Numeric(eval.ActualStatus),
		BaselineStatus:   models.U64Numeric(seed.BaselineStatus),
		FailedLayer:      eval.FailedLayer,
		FieldDiffs:       SanitizeJSONBytesOrEmptyArray(diffBytes),
		ActualPayload:    SanitizeNullableJSONBytes(eval.ActualPayload),
		RawActualPacket:  eval.RawActualPacket,
		MockTrace:        SanitizeJSONBytesOrEmptyArray(mockTraceBytes),
		ErrorMessage:     SanitizeTextForPG(eval.ErrorMessage),
		ReqFingerprint:   fingerprint,
		VerificationMode: models.VerificationModeBaselineDiff,
		CreatedAt:        time.Now(),
	}
	if err := s.persistItem(&rItem); err != nil {
		persistedTerminal = true
		return
	}
	targetRefID := seed.SyntheticKey
	hub.GetGlobalSSEBroker().BroadcastReplayItemDoneForProduct(task.ProductID, task.ID, rItem.ID, targetRefID, rItem.ResultStatus, rItem.LatencyUs)

	finalStatus := AggregateReplayStatus([]string{eval.ResultStatus})
	passedCount := 0
	if eval.ResultStatus == models.ReplayResultPass {
		passedCount = 1
	}

	var mockHitCount, mockMissCount int
	var observedCalls []agentproto.ObservedEgressCall
	var mockEvents []agentproto.MockTraceEvent
	if result != nil {
		mockHitCount = result.MockHitCount
		mockMissCount = result.MockMissCount
		observedCalls = result.ObservedEgressCalls
		mockEvents = result.MockEvents
	}
	observedBytes, mObsErr := json.Marshal(observedCalls)
	if mObsErr != nil {
		observedBytes = []byte("[]")
	}
	mockEventsBytes, mEvErr := json.Marshal(mockEvents)
	if mEvErr != nil {
		mockEventsBytes = []byte("[]")
	}

	if initialReport != nil {
		if result == nil {
			result = &agentproto.ReplayTaskResultResp{CSGSandboxReport: initialReport}
		} else {
			result.CSGSandboxReport = mergeSandboxReports(initialReport, result.CSGSandboxReport)
		}
	}
	sandboxJSON, violations, _ := verifyObservedWithSandbox(ctx, s.db, task.ArchProcessID, observedCalls, result)
	violationCount := len(violations)

	finishedAt := time.Now()
	updates := map[string]interface{}{
		"lifecycle_state":       "COMPLETED",
		"result_status":         finalStatus,
		"finished_at":           &finishedAt,
		"total_requests":        1,
		"passed_requests":       passedCount,
		"mock_hit_count":        mockHitCount,
		"mock_miss_count":       mockMissCount,
		"mock_events":           SanitizeJSONBytesOrEmptyArray(mockEventsBytes),
		"violation_count":       violationCount,
		"observed_egress_calls": SanitizeJSONBytesOrEmptyArray(observedBytes),
	}
	if len(sandboxJSON) > 0 {
		if cleanSandbox := SanitizeNullableJSONBytes(sandboxJSON); len(cleanSandbox) > 0 {
			updates["csg_sandbox_report"] = cleanSandbox
		}
	}
	if result != nil && result.CSGSandboxReport != nil {
		applySandboxReportToTaskUpdates(updates, nil, result.CSGSandboxReport)
	}
	err := s.advanceReplay(task.ID, updates)
	persistedTerminal = true
	if err == nil {
		hub.GetGlobalSSEBroker().BroadcastReplayCompletedForProduct(task.ProductID, task.ID, "COMPLETED", finalStatus, 1, passedCount, mockHitCount, mockMissCount)
	}
}

// evaluateMutateDebugItem 评估试跑结果：若真实执行返回了有效应答报文，保留 PASS 状态以支持采纳定基线，
// 同时计算与原始种子响应之间的参考 FieldDiffs（非阻断展示）(ADR-39 D3)。
func evaluateMutateDebugItem(
	dec *decoder.Registry,
	productID uint,
	seed *resolvedMutationSeed,
	detail *agentproto.ReplayItemDetail,
	hasDetail bool,
	resultFallbackStatus string,
	ignorePaths []string,
) evaluatedReplayItem {
	out := evaluatedReplayItem{
		ResultStatus: models.ReplayResultPass,
		LatencyUs:    1,
	}
	if detail != nil {
		if detail.LatencyUs > 0 {
			out.LatencyUs = detail.LatencyUs
		}
		out.MockTrace = detail.MockTrace
		out.ErrorMessage = detail.ErrorMessage
	}

	if hasDetail && detail != nil && len(detail.ActualRspHex) > 0 {
		if hBytes, hErr := hex.DecodeString(detail.ActualRspHex); hErr == nil && len(hBytes) > 0 {
			out.RawActualPacket = hBytes
			out.ActualPayload = decodeActualPayloadJSONForProduct(dec, productID, seed.ServiceName, seed.Operation, hBytes)
			if parsed, pErr := crosrpc.ParsePacket(hBytes); pErr == nil && parsed != nil && parsed.Rsp != nil {
				out.ActualStatus = parsed.Rsp.StatusCode
			}
		} else if hErr != nil {
			out.ErrorMessage = fmt.Sprintf("actual_rsp_hex 十六进制解码失败: %v", hErr)
		}
	}

	if !hasDetail || detail == nil {
		if resultFallbackStatus == models.ReplayResultMockMiss || resultFallbackStatus == models.ReplayResultTimeout {
			out.ResultStatus = resultFallbackStatus
		} else {
			out.ResultStatus = models.ReplayResultError
		}
		out.FailedLayer = 1
		if out.ErrorMessage == "" {
			out.ErrorMessage = "Agent 未返回单包试跑执行明细 (Fail-Closed)"
		}
		return out
	}

	if detail.Status == models.ReplayResultMockMiss || detail.Status == models.ReplayResultTimeout || detail.Status == models.ReplayResultError {
		out.ResultStatus = detail.Status
		out.FailedLayer = 1
		if out.ErrorMessage == "" {
			out.ErrorMessage = fmt.Sprintf("单包试跑异常状态: %s", detail.Status)
		}
		return out
	}

	if len(out.RawActualPacket) == 0 {
		out.ResultStatus = models.ReplayResultError
		out.FailedLayer = 1
		if out.ErrorMessage == "" {
			out.ErrorMessage = "未捕获到实际应答报文 (actual_rsp_hex 为空，已禁止空包采纳)"
		}
		return out
	}

	if err := checkPacket(dec, productID, seed.ServiceName, seed.Operation, out.RawActualPacket, false); err != nil {
		out.ResultStatus = models.ReplayResultError
		out.FailedLayer = 2
		out.ErrorMessage = err.Error()
		return out
	}
	// 计算相对原始种子响应的非阻断参考差异，用于工坊右栏预览对比，不阻断 PASS 采纳态
	if len(seed.RawRspPacket) > 0 {
		diffRes, diffs, _, _ := diffHeadersAndPayloadsForProduct(dec, productID, seed.ServiceName, seed.Operation, seed.RawRspPacket, out.RawActualPacket, ignorePaths)
		if diffRes != nil && out.ActualStatus == 0 {
			out.ActualStatus = diffRes.ActualStatus
		}
		out.FieldDiffs = diffs
	}
	return out
}

// SynthesizeMockPair 为缺失的下游调用严格编码入参/应答 JSON 并合成合法成对 MockRuleDownstream (ADR-39 D4)
func SynthesizeMockPair(
	dec *decoder.Registry,
	productID uint,
	serviceName, operation, dstTag string,
	reqJSON, rspJSON json.RawMessage,
	statusCode uint64,
) (agentproto.MockRuleDownstream, error) {
	if dec == nil {
		return agentproto.MockRuleDownstream{}, &MutationValidationError{
			Code:    ErrCodeSchemaNotFound,
			Message: "Schema 解码注册表未就绪",
		}
	}
	svc := strings.TrimSpace(serviceName)
	opName := strings.TrimSpace(operation)
	if svc == "" || opName == "" {
		return agentproto.MockRuleDownstream{}, &MutationValidationError{
			Code:    ErrCodeSchemaValidationFailed,
			Message: "合成下游 Mock 必须指定 service_name 与 operation",
		}
	}

	reqPl, reqErrs, rErr := dec.EncodeJSONToProtoPayloadForProduct(productID, svc, opName, crosrpc.MsgTypeReq, reqJSON)
	if rErr != nil {
		if errors.Is(rErr, decoder.ErrSchemaNotFound) {
			return agentproto.MockRuleDownstream{}, &MutationValidationError{
				Code:    ErrCodeSchemaNotFound,
				Message: fmt.Sprintf("未找到下游方法 [%s.%s] 的请求 Schema", svc, opName),
			}
		}
		return agentproto.MockRuleDownstream{}, &MutationValidationError{
			Code:        ErrCodeSchemaValidationFailed,
			Message:     rErr.Error(),
			FieldErrors: reqErrs,
		}
	}

	rspPl, rspErrs, pErr := dec.EncodeJSONToProtoPayloadForProduct(productID, svc, opName, crosrpc.MsgTypeRsp, rspJSON)
	if pErr != nil {
		if errors.Is(pErr, decoder.ErrSchemaNotFound) {
			return agentproto.MockRuleDownstream{}, &MutationValidationError{
				Code:    ErrCodeSchemaNotFound,
				Message: fmt.Sprintf("未找到下游方法 [%s.%s] 的应答 Schema", svc, opName),
			}
		}
		return agentproto.MockRuleDownstream{}, &MutationValidationError{
			Code:        ErrCodeSchemaValidationFailed,
			Message:     pErr.Error(),
			FieldErrors: rspErrs,
		}
	}

	reqFrame, rspFrame, bErr := crosrpc.BuildSynthesizedMockPairFrames(svc, opName, reqPl, rspPl, statusCode)
	if bErr != nil {
		if errors.Is(bErr, crosrpc.ErrLengthTooLarge) {
			return agentproto.MockRuleDownstream{}, &MutationValidationError{Code: ErrCodePayloadTooLarge, Message: bErr.Error()}
		}
		return agentproto.MockRuleDownstream{}, &MutationValidationError{Code: ErrCodeSchemaValidationFailed, Message: bErr.Error()}
	}

	return agentproto.MockRuleDownstream{
		DstTag:     strings.TrimSpace(dstTag),
		ReqPacket:  reqFrame,
		RspPackets: [][]byte{rspFrame},
	}, nil
}

// DecodeScopedMocksForContext 将二进制 ScopedMocks 切片解码为供 Tab 2 编辑的 DTO 列表
func DecodeScopedMocksForContext(dec *decoder.Registry, productID uint, mocks []agentproto.MockRuleDownstream) []DecodedScopedMockDTO {
	out := make([]DecodedScopedMockDTO, 0, len(mocks))
	for idx, m := range mocks {
		dto := DecodedScopedMockDTO{
			Index:          idx,
			DstTag:         m.DstTag,
			ReqPayloadJSON: json.RawMessage(`{}`),
			RspPayloadJSON: json.RawMessage(`{}`),
		}
		if parsedReq, err := crosrpc.ParsePacket(m.ReqPacket); err == nil && parsedReq != nil && parsedReq.Req != nil {
			dto.ServiceName = parsedReq.Req.ServiceName
			dto.Operation = parsedReq.Req.Operation
			if dec != nil && len(m.ReqPacket) >= parsedReq.PayloadOffset {
				reqDec, _ := dec.DecodePayloadWithUnknownCheckForProduct(productID, dto.ServiceName, dto.Operation, crosrpc.MsgTypeReq, m.ReqPacket[parsedReq.PayloadOffset:])
				if len(reqDec.JSONBytes) > 0 && json.Valid(reqDec.JSONBytes) {
					dto.ReqPayloadJSON = json.RawMessage(reqDec.JSONBytes)
				}
			}
		}
		if len(m.RspPackets) > 0 {
			combined := make([]byte, 0)
			for _, rp := range m.RspPackets {
				combined = append(combined, rp...)
			}
			var mergedPl []byte
			if frames, sErr := crosrpc.SplitFrames(combined); sErr == nil && len(frames) > 0 {
				for _, fr := range frames {
					if parsedRsp, pErr := crosrpc.ParsePacket(fr); pErr == nil && parsedRsp != nil {
						if parsedRsp.Rsp != nil {
							dto.StatusCode = parsedRsp.Rsp.StatusCode
							if dto.ServiceName == "" {
								dto.ServiceName = parsedRsp.Rsp.ServiceName
							}
							if dto.Operation == "" {
								dto.Operation = parsedRsp.Rsp.Operation
							}
						}
						if len(fr) >= parsedRsp.PayloadOffset {
							mergedPl = append(mergedPl, fr[parsedRsp.PayloadOffset:]...)
						}
					}
				}
			}
			if dec != nil && dto.ServiceName != "" && dto.Operation != "" {
				rspDec, _ := dec.DecodePayloadWithUnknownCheckForProduct(productID, dto.ServiceName, dto.Operation, crosrpc.MsgTypeRsp, mergedPl)
				if len(rspDec.JSONBytes) > 0 && json.Valid(rspDec.JSONBytes) {
					dto.RspPayloadJSON = json.RawMessage(rspDec.JSONBytes)
				}
			}
		}
		out = append(out, dto)
	}
	return out
}

// ApplyStructuredMockMutations 按结构化增改删操作重封包下游 Mock 应答帧并生成 MOCK_RSP 变更摘要
func ApplyStructuredMockMutations(
	dec *decoder.Registry,
	productID uint,
	baseMocks []agentproto.MockRuleDownstream,
	mutations []StructuredMockMutation,
) ([]agentproto.MockRuleDownstream, []models.MutationPatch, error) {
	working := make([]agentproto.MockRuleDownstream, len(baseMocks))
	for i, m := range baseMocks {
		reqCopy := append([]byte(nil), m.ReqPacket...)
		rspCopy := make([][]byte, len(m.RspPackets))
		for j, rp := range m.RspPackets {
			rspCopy[j] = append([]byte(nil), rp...)
		}
		working[i] = agentproto.MockRuleDownstream{
			DstTag:     m.DstTag,
			ReqPacket:  reqCopy,
			RspPackets: rspCopy,
		}
	}

	var patches []models.MutationPatch
	removeIndices := make(map[int]bool)

	for _, mut := range mutations {
		action := strings.ToUpper(strings.TrimSpace(mut.Action))
		switch action {
		case "ADD":
			var st uint64
			if mut.StatusCode != nil {
				st = *mut.StatusCode
			}
			pair, err := SynthesizeMockPair(dec, productID, mut.ServiceName, mut.Operation, mut.DstTag, mut.ReqPayloadJSON, mut.RspPayloadJSON, st)
			if err != nil {
				return nil, nil, err
			}
			newIdx := len(working)
			working = append(working, pair)
			idxCopy := newIdx
			patches = append(patches, models.MutationPatch{
				TargetScope: "MOCK_RSP",
				MockIndex:   &idxCopy,
				FieldPath:   fmt.Sprintf("%s.%s", mut.ServiceName, mut.Operation),
				Action:      "ADD_MOCK",
				NewValue:    st,
			})

		case "REMOVE":
			if mut.Index == nil || *mut.Index < 0 || *mut.Index >= len(working) {
				return nil, nil, &MutationValidationError{
					Code:    ErrCodeSchemaValidationFailed,
					Message: "REMOVE 下游 Mock 时缺少有效 index",
				}
			}
			idx := *mut.Index
			removeIndices[idx] = true
			svc, opName := mut.ServiceName, mut.Operation
			if parsed, pErr := crosrpc.ParsePacket(working[idx].ReqPacket); pErr == nil && parsed != nil && parsed.Req != nil {
				if svc == "" {
					svc = parsed.Req.ServiceName
				}
				if opName == "" {
					opName = parsed.Req.Operation
				}
			}
			patches = append(patches, models.MutationPatch{
				TargetScope: "MOCK_RSP",
				MockIndex:   &idx,
				FieldPath:   fmt.Sprintf("%s.%s", svc, opName),
				Action:      "REMOVE_MOCK",
			})

		case "UPDATE":
			if mut.Index == nil || *mut.Index < 0 || *mut.Index >= len(working) {
				return nil, nil, &MutationValidationError{
					Code:    ErrCodeSchemaValidationFailed,
					Message: "UPDATE 下游 Mock 时缺少有效 index",
				}
			}
			idx := *mut.Index
			targetRule := &working[idx]
			if mut.DstTag != "" {
				targetRule.DstTag = strings.TrimSpace(mut.DstTag)
			}

			svc := strings.TrimSpace(mut.ServiceName)
			opName := strings.TrimSpace(mut.Operation)
			if parsedReq, err := crosrpc.ParsePacket(targetRule.ReqPacket); err == nil && parsedReq != nil && parsedReq.Req != nil {
				if svc == "" {
					svc = parsedReq.Req.ServiceName
				}
				if opName == "" {
					opName = parsedReq.Req.Operation
				}
			}
			if svc == "" || opName == "" {
				return nil, nil, &MutationValidationError{
					Code:    ErrCodeSchemaValidationFailed,
					Message: "无法解析下游 Mock 规则的方法名",
				}
			}

			var combinedSeedRsp []byte
			for _, rp := range targetRule.RspPackets {
				combinedSeedRsp = append(combinedSeedRsp, rp...)
			}
			var oldStatus uint64
			var oldRspJSON []byte
			if len(combinedSeedRsp) > 0 {
				var mergedSeedPl []byte
				if frames, sErr := crosrpc.SplitFrames(combinedSeedRsp); sErr == nil && len(frames) > 0 {
					for _, fr := range frames {
						if p, pErr := crosrpc.ParsePacket(fr); pErr == nil && p != nil {
							if p.Rsp != nil {
								oldStatus = p.Rsp.StatusCode
							}
							if len(fr) >= p.PayloadOffset {
								mergedSeedPl = append(mergedSeedPl, fr[p.PayloadOffset:]...)
							}
						}
					}
				}
				if dec != nil {
					decRes, _ := dec.DecodePayloadWithUnknownCheckForProduct(productID, svc, opName, crosrpc.MsgTypeRsp, mergedSeedPl)
					oldRspJSON = decRes.JSONBytes
				}
			}

			newStatus := oldStatus
			if mut.StatusCode != nil {
				newStatus = *mut.StatusCode
			}
			if dec == nil {
				return nil, nil, &MutationValidationError{Code: ErrCodeSchemaNotFound, Message: "Schema 解码注册表未就绪"}
			}
			rspJSONToEncode := mut.RspPayloadJSON
			if len(rspJSONToEncode) == 0 && len(oldRspJSON) > 0 {
				rspJSONToEncode = oldRspJSON
			}
			newRspPl, fieldErrs, encErr := dec.EncodeJSONToProtoPayloadForProduct(productID, svc, opName, crosrpc.MsgTypeRsp, rspJSONToEncode)
			if encErr != nil {
				return nil, nil, &MutationValidationError{
					Code:        ErrCodeSchemaValidationFailed,
					Message:     encErr.Error(),
					FieldErrors: fieldErrs,
				}
			}

			var rebuiltRsp []byte
			var rebErr error
			if len(combinedSeedRsp) > 0 {
				rebuiltRsp, rebErr = crosrpc.RebuildRspFrame(combinedSeedRsp, newStatus, newRspPl)
			} else {
				var reqPl []byte
				if pReq, pErr := crosrpc.ParsePacket(targetRule.ReqPacket); pErr == nil && pReq != nil && len(targetRule.ReqPacket) >= pReq.PayloadOffset {
					reqPl = targetRule.ReqPacket[pReq.PayloadOffset:]
				}
				_, rebuiltRsp, rebErr = crosrpc.BuildSynthesizedMockPairFrames(svc, opName, reqPl, newRspPl, newStatus)
			}
			if rebErr != nil {
				return nil, nil, &MutationValidationError{Code: ErrCodeSchemaValidationFailed, Message: rebErr.Error()}
			}
			targetRule.RspPackets = [][]byte{rebuiltRsp}

			if newStatus != oldStatus {
				idxCopy := idx
				patches = append(patches, models.MutationPatch{
					TargetScope: "MOCK_RSP",
					MockIndex:   &idxCopy,
					FieldPath:   "status_code",
					Action:      "SET",
					OldValue:    oldStatus,
					NewValue:    newStatus,
				})
			}
			if len(rspJSONToEncode) > 0 {
				rspPatches := decoder.ComputeMutationPatches(oldRspJSON, rspJSONToEncode)
				for _, rp := range rspPatches {
					idxCopy := idx
					rp.TargetScope = "MOCK_RSP"
					rp.MockIndex = &idxCopy
					patches = append(patches, rp)
				}
			}

		default:
			return nil, nil, &MutationValidationError{
				Code:    ErrCodeSchemaValidationFailed,
				Message: fmt.Sprintf("未知的下游 Mock 操作 %q (仅支持 UPDATE / ADD / REMOVE)", mut.Action),
			}
		}
	}

	if len(removeIndices) > 0 {
		filtered := make([]agentproto.MockRuleDownstream, 0, len(working))
		for i, item := range working {
			if !removeIndices[i] {
				filtered = append(filtered, item)
			}
		}
		working = filtered
	}
	return working, patches, nil
}

// ExecuteDraftsReq 批量试跑 DRAFT 草稿用例请求 (ADR-39 §4 / Phase 3)
type ExecuteDraftsReq struct {
	VersionID        uint     `json:"version_id,omitempty"`
	ProductID        uint     `json:"-"`
	SuiteID          uint64   `json:"-"`
	EnvAgentID       uint64   `json:"env_agent_id" binding:"required"`
	ItemIDs          []uint64 `json:"item_ids" binding:"required"`
	CSGStrategy      string   `json:"csg_strategy"`
	CSGAddr          string   `json:"csg_addr"`
	ExplicitDialAddr string   `json:"explicit_dial_addr"`
	StrictDialTarget *bool    `json:"strict_dial_target"`
	TimeoutMs        int      `json:"timeout_ms"`
}

// ComputeGoldenItemFingerprint 计算既有用例的规范请求+Mock指纹（用于 execute-drafts 与 batch-status 转正防篡改）
func ComputeGoldenItemFingerprint(item models.GoldenSuiteItem) string {
	var reqPl []byte
	if parsed, err := crosrpc.ParsePacket(item.RawReqPacket); err == nil && parsed != nil && len(item.RawReqPacket) >= parsed.PayloadOffset {
		reqPl = item.RawReqPacket[parsed.PayloadOffset:]
	} else {
		reqPl = item.RawReqPacket
	}
	var mocks []agentproto.MockRuleDownstream
	if len(item.ScopedMocks) > 0 {
		if err := json.Unmarshal(item.ScopedMocks, &mocks); err != nil {
			mocks = nil
		}
	}
	return ComputeMutationReqFingerprint(reqPl, mocks)
}

// ExecuteGoldenSuiteDrafts 仅触发选定 DRAFT 用例试跑，强制 TriggerSource=SINGLE_DEBUG 以零污染大盘统计 (ADR-39 D5)
func (s *ReplayScheduler) ExecuteGoldenSuiteDrafts(
	ctx context.Context,
	req ExecuteDraftsReq,
	userID uint,
	isAdmin bool,
) (*models.ReplayTask, int, error) {
	if req.SuiteID == 0 || req.EnvAgentID == 0 || len(req.ItemIDs) == 0 {
		return nil, 0, errors.New("400 Bad Request: suite_id、env_agent_id 与 item_ids 均不能为空")
	}
	strategy, sErr := parseCSGStrategyOrErr(req.CSGStrategy)
	if sErr != nil {
		return nil, 0, sErr
	}

	var suite models.GoldenSuite
	suiteQ := s.db.WithContext(ctx).Preload("ArchProcess").Where("id = ?", req.SuiteID)
	if req.ProductID > 0 {
		suiteQ = suiteQ.Where("product_id = ?", req.ProductID)
	}
	if err := suiteQ.First(&suite).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, 0, errors.New("404 Not Found: 黄金契约套件不存在")
		}
		return nil, 0, fmt.Errorf("查询黄金套件失败: %w", err)
	}

	var draftItems []models.GoldenSuiteItem
	if err := s.db.WithContext(ctx).
		Where("suite_id = ? AND id IN ? AND item_status = ?", req.SuiteID, req.ItemIDs, models.GoldenItemStatusDraft).
		Order("order_no ASC").
		Find(&draftItems).Error; err != nil {
		return nil, 0, fmt.Errorf("查询草稿用例失败: %w", err)
	}
	if len(draftItems) != len(req.ItemIDs) || len(draftItems) == 0 {
		return nil, 0, errors.New("400 Bad Request: 请选择同一套件内不重复的草稿")
	}
	for _, item := range draftItems {
		if item.CreatedBy != userID {
			return nil, 0, errors.New("403 只能试跑本人草稿")
		}
	}

	var agent models.Agent
	if err := s.db.WithContext(ctx).Where("id = ?", req.EnvAgentID).First(&agent).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, 0, errors.New("404 Not Found: 目标环境 Agent 不存在")
		}
		return nil, 0, fmt.Errorf("查询目标 Agent 失败: %w", err)
	}
	if agent.Scope == models.ScopePrivate && (agent.OwnerID == nil || *agent.OwnerID != userID) && !isAdmin {
		return nil, 0, ErrForbiddenPrivateAgent
	}
	if agent.ProductID != suite.ProductID {
		return nil, 0, errors.New("403 Forbidden: 黄金套件与目标 Agent 不属于同一产品")
	}

	foundTargetProc, findErr := findSuiteProcess(s.db.WithContext(ctx), req.EnvAgentID, suite.ArchProcessID, req.CSGAddr, draftItems, false)
	if findErr != nil {
		if errors.Is(findErr, gorm.ErrRecordNotFound) {
			return nil, 0, errors.New("400 Bad Request: 目标环境 Agent 未挂载该黄金套件对应的标准架构进程")
		}
		return nil, 0, fmt.Errorf("查询目标进程失败: %w", findErr)
	}
	targetProc := *foundTargetProc
	targetProc.Agent = &agent

	timeoutMs := req.TimeoutMs
	if timeoutMs <= 0 {
		timeoutMs = 15000
	}

	pinned, pinErr := s.ForAgent(ctx, targetProc.Agent, req.VersionID)
	if pinErr != nil {
		return nil, 0, pinErr
	}
	s = pinned
	if err := s.validateCases(suite.ProductID, draftItems); err != nil {
		return nil, 0, err
	}
	suite.Items = draftItems
	entries := suiteEntries(draftItems)
	bindings, err := models.EffectiveEventBindings(s.db.WithContext(ctx), suite.ProductID, s.resolveEffectiveEventVersionID(suite.ProductID, req.VersionID, &targetProc))
	if err != nil {
		return nil, 0, err
	}
	plans, planJSON, authJSON, err := s.prepareGoldenSuiteEventPlans(ctx, &suite, &targetProc, userID, isAdmin, GoldenSuiteExecOptions{CSGAddr: req.CSGAddr}, false, bindings)
	if err != nil {
		return nil, 0, err
	}
	selIDs := make([]uint64, 0, len(draftItems))
	for _, it := range draftItems {
		selIDs = append(selIDs, it.ID)
	}
	selIDsBytes, sMarshErr := json.Marshal(selIDs)
	if sMarshErr != nil {
		selIDsBytes = []byte("[]")
	}

	tgtPID := targetProc.ID
	now := time.Now()
	taskNo := fmt.Sprintf("DRAFT-RPL-%d", now.UnixNano())
	suiteIDCopy := suite.ID
	task := &models.ReplayTask{
		ProductID: suite.ProductID,
		TaskNo:    taskNo, EventInjectionPlans: planJSON, EventInjectionAuth: authJSON,
		Name:              fmt.Sprintf("草稿批量试跑: %s (%d条)", suite.Name, len(draftItems)),
		SessionID:         nil,
		GoldenSuiteID:     &suiteIDCopy,
		ArchProcessID:     suite.ArchProcessID,
		TargetProcessID:   &tgtPID,
		AgentID:           agent.ID,
		SelectedRecordIDs: datatypes.JSON(selIDsBytes),
		ExtraIgnorePaths:  datatypes.JSON([]byte("[]")),
		CSGStrategy:       string(strategy),
		TriggerSource:     models.TriggerSourceSingleDebug,
		LifecycleState:    "ARMED",
		TotalRequests:     len(draftItems),
		OwnerID:           userID,
		TimeoutMs:         timeoutMs,
		CreatedBy:         userID,
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	if err := s.createReplay(ctx, task); err != nil {
		return nil, 0, fmt.Errorf("创建草稿试跑任务失败: %w", err)
	}

	if err := s.stampEventPlans(ctx, task, plans); err != nil {
		return nil, 0, err
	}
	leaseTTL := calcReplayLeaseTTL(timeoutMs, len(draftItems))
	if err := hub.AcquireAgentLeases(ctx, s.db, []uint64{agent.ID}, models.AgentLeaseReplay, task.ID, userID, leaseTTL); err != nil {
		s.db.Model(task).Updates(map[string]interface{}{
			"lifecycle_state": "FAILED",
			"result_status":   models.ReplayResultError,
			"error_message":   "租约锁定失败: " + err.Error(),
		})
		return nil, 0, err
	}

	if err := s.verifyReplayScope(ctx, task, &targetProc, req.CSGAddr, false, bindings, entries); err != nil {
		return nil, 0, err
	}
	strictPin, strictOverridden := resolveStrictDialTarget(models.TriggerSourceSingleDebug, req.StrictDialTarget)
	execReq := s.buildSuiteExecReq(task, &targetProc, draftItems, req.CSGAddr)
	execReq.ExplicitDialAddr = strings.TrimSpace(req.ExplicitDialAddr)
	execReq.StrictDialTarget = strictPin
	initialReport, pErr := postExecuteReplayToAgent(ctx, s.httpClient, targetProc.Agent, execReq)
	if initialReport != nil && strictOverridden {
		initialReport.StrictPinOverridden = true
	}
	if pErr != nil {
		if relErr := hub.ReleaseAgentLeases(context.Background(), s.db, []uint64{task.AgentID}, models.AgentLeaseReplay, task.ID); relErr != nil {
			log.Printf("[ExecuteDrafts] release agent lease task=%d failed: %v", task.ID, relErr)
		}
		s.markTaskFailedWithReport(task.ID, pErr.Error(), initialReport)
		var driftErr *CSGConflictError
		if errors.As(pErr, &driftErr) && driftErr.Code == agentproto.ErrCodeDialTargetDrift {
			recordDialTargetAudit(task, initialReport, driftErr, strictOverridden, userID)
		}
		return nil, 0, pErr
	}
	if initialReport != nil {
		reportUpdates := map[string]interface{}{}
		applySandboxReportToTaskUpdates(reportUpdates, task, initialReport)
		if len(reportUpdates) > 0 {
			if uErr := s.db.WithContext(ctx).Model(&models.ReplayTask{}).Where("id = ?", task.ID).Updates(reportUpdates).Error; uErr != nil {
				log.Printf("[ExecuteDrafts] save sandbox report task=%d failed: %v", task.ID, uErr)
			}
		}
		recordDialTargetAudit(task, initialReport, nil, strictOverridden, userID)
	}

	taskCopy := *task
	go func(t *models.ReplayTask, tp models.Process, su models.GoldenSuite, items []models.GoldenSuiteItem, ir *agentproto.CSGSandboxReport) {
		itemCount := len(items)
		if itemCount <= 0 {
			itemCount = t.TotalRequests
		}
		bgCtx, cancel := context.WithTimeout(context.Background(), calcReplayPollTimeout(t.TimeoutMs, itemCount))
		defer cancel()
		if pErr := s.pollAndEvaluateSuiteReplay(bgCtx, t, &tp, &su, items, ir); pErr != nil {
			log.Printf("[ExecuteDrafts] pollAndEvaluateSuiteReplay task=%d failed: %v", t.ID, pErr)
		}
	}(&taskCopy, targetProc, suite, draftItems, initialReport)

	return task, len(draftItems), nil
}

package diff

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"code-contract/internal/server/decoder"
	"code-contract/models"
	"code-contract/pkg/agentproto"
	"code-contract/pkg/crosrpc"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

type evaluatedReplayItem struct {
	ResultStatus      string
	FailedLayer       int
	FieldDiffs        []FieldDiff
	ActualStatus      uint64
	ActualPayload     datatypes.JSON
	RawActualPacket   []byte
	MockTrace         []agentproto.MockTraceEvent
	VerificationMode  string
	AssertionResults  []models.AssertionEvalResult
	MockMatchWarnings []models.MockMatchWarning
	LatencyUs         int64
	ErrorMessage      string
}

// extractReplayItemDetails 优先读取结构化 Items 字段，并向后兼容反序列化 Details JSON 数组
func extractReplayItemDetails(result *agentproto.ReplayTaskResultResp) map[uint64]agentproto.ReplayItemDetail {
	detailMap := make(map[uint64]agentproto.ReplayItemDetail)
	if result == nil {
		return detailMap
	}
	if len(result.Items) > 0 {
		for _, d := range result.Items {
			detailMap[d.RecordID] = d
		}
		return detailMap
	}
	if strings.TrimSpace(result.Details) != "" && strings.HasPrefix(strings.TrimSpace(result.Details), "[") {
		var details []agentproto.ReplayItemDetail
		if err := json.Unmarshal([]byte(result.Details), &details); err == nil {
			for _, d := range details {
				detailMap[d.RecordID] = d
			}
		}
	}
	return detailMap
}

func isOnewayRequestFrame(rawReq []byte) bool {
	if len(rawReq) > 24+136 {
		return rawReq[24+136] == crosrpc.ReqTypeOneway
	}
	return false
}

func decodeActualPayloadJSON(dec *decoder.Registry, serviceName, operation string, rawRsp []byte) datatypes.JSON {
	return decodeActualPayloadJSONForProduct(dec, 0, serviceName, operation, rawRsp)
}

func decodeActualPayloadJSONForProduct(dec *decoder.Registry, productID uint, serviceName, operation string, rawRsp []byte) datatypes.JSON {
	if dec == nil || len(rawRsp) == 0 {
		return nil
	}
	frames, err := crosrpc.SplitFrames(rawRsp)
	if err == nil && len(frames) > 1 {
		var merged []byte
		for _, fr := range frames {
			if parsed, pErr := crosrpc.ParsePacket(fr); pErr == nil && len(fr) > parsed.PayloadOffset {
				merged = append(merged, fr[parsed.PayloadOffset:]...)
			}
		}
		if len(merged) > 0 && serviceName != "" && operation != "" {
			res := dec.DecodePayloadToJSONForProduct(productID, serviceName, operation, crosrpc.MsgTypeRsp, merged)
			if len(res.JSONBytes) > 0 {
				return datatypes.JSON(res.JSONBytes)
			}
		}
	}
	decRes, dErr := dec.DecodeCrosFrameForProduct(productID, rawRsp, false)
	if dErr == nil && decRes != nil && len(decRes.Decode.JSONBytes) > 0 {
		return datatypes.JSON(decRes.Decode.JSONBytes)
	}
	if serviceName != "" && operation != "" {
		if parsed, pErr := crosrpc.ParsePacket(rawRsp); pErr == nil && len(rawRsp) > parsed.PayloadOffset {
			res := dec.DecodePayloadToJSONForProduct(productID, serviceName, operation, crosrpc.MsgTypeRsp, rawRsp[parsed.PayloadOffset:])
			if len(res.JSONBytes) > 0 {
				return datatypes.JSON(res.JSONBytes)
			}
		}
	}
	return nil
}

// diffHeadersAndPayloads 支持单帧与多段 RSP_SEG 拼接缓冲的双层回归比对
func diffHeadersAndPayloads(
	dec *decoder.Registry,
	serviceName, operation string,
	expectedRsp, actualRsp []byte,
	ignorePaths []string,
) (diffResult *DiffResult, fieldDiffs []FieldDiff, failedLayer int, errMsg string) {
	return diffHeadersAndPayloadsForProduct(dec, 0, serviceName, operation, expectedRsp, actualRsp, ignorePaths)
}

func diffHeadersAndPayloadsForProduct(
	dec *decoder.Registry,
	productID uint,
	serviceName, operation string,
	expectedRsp, actualRsp []byte,
	ignorePaths []string,
) (diffResult *DiffResult, fieldDiffs []FieldDiff, failedLayer int, errMsg string) {
	for _, raw := range [][]byte{expectedRsp, actualRsp} {
		if err := checkPacket(dec, productID, serviceName, operation, raw, false); err != nil {
			return nil, nil, 2, err.Error()
		}
	}
	expHeadFrame := expectedRsp
	actHeadFrame := actualRsp
	var expMergedPayload, actMergedPayload []byte

	if expFrames, err := crosrpc.SplitFrames(expectedRsp); err == nil && len(expFrames) > 1 {
		expHeadFrame = expFrames[len(expFrames)-1]
		for _, fr := range expFrames {
			if parsed, pErr := crosrpc.ParsePacket(fr); pErr == nil && len(fr) > parsed.PayloadOffset {
				expMergedPayload = append(expMergedPayload, fr[parsed.PayloadOffset:]...)
			}
		}
	}
	if actFrames, err := crosrpc.SplitFrames(actualRsp); err == nil && len(actFrames) > 1 {
		actHeadFrame = actFrames[len(actFrames)-1]
		for _, fr := range actFrames {
			if parsed, pErr := crosrpc.ParsePacket(fr); pErr == nil && len(fr) > parsed.PayloadOffset {
				actMergedPayload = append(actMergedPayload, fr[parsed.PayloadOffset:]...)
			}
		}
	}

	var payloadIdentical bool
	if len(expMergedPayload) > 0 || len(actMergedPayload) > 0 {
		// 多段帧先比对终结帧头部一致性，再比对合并后的完整 Payload
		dr, _, l1Err := DiffLayer1Header(expHeadFrame, actHeadFrame)
		diffResult = dr
		if l1Err != nil || (dr != nil && dr.Status == models.ReplayResultFailed && len(dr.FieldDiffs) > 0) {
			if dr != nil {
				fieldDiffs = dr.FieldDiffs
				errMsg = dr.FailureReason
			}
			return diffResult, fieldDiffs, 1, errMsg
		}
		payloadIdentical = bytes.Equal(expMergedPayload, actMergedPayload)
		if !payloadIdentical {
			var op *decoder.CompiledOperation
			if dec != nil {
				op = dec.LookupOperationForProduct(productID, serviceName, operation)
			}
			fd, fErr := DiffLayer2ProtoSemantic(expMergedPayload, actMergedPayload, op, ignorePaths)
			if len(fd) > 0 || fErr != nil {
				fieldDiffs = append(fieldDiffs, fd...)
				if fErr != nil {
					errMsg = fErr.Error()
				}
				return diffResult, fieldDiffs, 2, errMsg
			}
		}
		return diffResult, nil, 0, ""
	}

	dr, identical, dErr := DiffLayer1Header(expectedRsp, actualRsp)
	diffResult = dr
	payloadIdentical = identical
	if dErr != nil {
		return diffResult, nil, 1, dErr.Error()
	}
	if diffResult != nil && diffResult.Status == models.ReplayResultFailed {
		return diffResult, diffResult.FieldDiffs, 1, diffResult.FailureReason
	}
	if !payloadIdentical {
		var op *decoder.CompiledOperation
		if dec != nil {
			op = dec.LookupOperationForProduct(productID, serviceName, operation)
		}
		parsedExp, errExp := crosrpc.ParsePacket(expectedRsp)
		parsedAct, errAct := crosrpc.ParsePacket(actualRsp)
		if errExp != nil || errAct != nil || parsedExp == nil || parsedAct == nil {
			return diffResult, []FieldDiff{{FieldPath: "header.frame", DiffKind: "MODIFIED", Expected: "valid crosrpc", Actual: fmt.Sprintf("expErr=%v,actErr=%v", errExp, errAct)}}, 1, "CROS 帧头解析失败"
		}
		expPl := expectedRsp[parsedExp.PayloadOffset:]
		actPl := actualRsp[parsedAct.PayloadOffset:]
		fd, fErr := DiffLayer2ProtoSemantic(expPl, actPl, op, ignorePaths)
		if len(fd) > 0 || fErr != nil {
			fieldDiffs = append(fieldDiffs, fd...)
			if fErr != nil {
				errMsg = fErr.Error()
			}
			return diffResult, fieldDiffs, 2, errMsg
		}
	}
	return diffResult, nil, 0, ""
}

// evaluateReplayItem 共享重放单条Fail-Closed回收、解码与双层断言评估管线 (ADR-31 D2)
func evaluateReplayItem(
	dec *decoder.Registry,
	serviceName, operation, exchangeType string,
	rawReq, expectedRsp []byte,
	detail *agentproto.ReplayItemDetail,
	hasDetail bool,
	resultFallbackStatus string,
	ignorePaths []string,
) evaluatedReplayItem {
	return evaluateReplayItemForProduct(dec, 0, serviceName, operation, exchangeType, rawReq, expectedRsp, detail, hasDetail, resultFallbackStatus, ignorePaths)
}

func evaluateReplayItemForProduct(
	dec *decoder.Registry,
	productID uint,
	serviceName, operation, exchangeType string,
	rawReq, expectedRsp []byte,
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
			out.ActualPayload = decodeActualPayloadJSONForProduct(dec, productID, serviceName, operation, hBytes)
		} else if hErr != nil {
			out.ErrorMessage = fmt.Sprintf("actual_rsp_hex 十六进制解码失败: %v", hErr)
		}
	}

	isOneway := exchangeType == models.ExchangeOneway || isOnewayRequestFrame(rawReq)
	if isOneway {
		if hasDetail && detail != nil && (detail.Status == models.ReplayResultMockMiss || detail.Status == models.ReplayResultTimeout || detail.Status == models.ReplayResultError) {
			out.ResultStatus = detail.Status
			out.FailedLayer = 1
		}
		return out
	}

	// Fail-Closed：无明细或明细显式失败
	if !hasDetail || detail == nil {
		if resultFallbackStatus == models.ReplayResultMockMiss || resultFallbackStatus == models.ReplayResultTimeout {
			out.ResultStatus = resultFallbackStatus
		} else {
			out.ResultStatus = models.ReplayResultError
		}
		out.FailedLayer = 1
		if out.ErrorMessage == "" {
			out.ErrorMessage = "Agent 未返回该条请求的重放执行明细 (Fail-Closed)"
		}
		return out
	}

	if detail.Status == models.ReplayResultMockMiss || detail.Status == models.ReplayResultTimeout || detail.Status == models.ReplayResultError {
		out.ResultStatus = detail.Status
		out.FailedLayer = 1
		if out.ErrorMessage == "" {
			out.ErrorMessage = fmt.Sprintf("Agent 上报重放异常状态: %s", detail.Status)
		}
		return out
	}

	if len(out.RawActualPacket) == 0 {
		out.ResultStatus = models.ReplayResultError
		out.FailedLayer = 1
		if out.ErrorMessage == "" {
			out.ErrorMessage = "未捕获到实际应答报文 (actual_rsp_hex 为空，已禁止自比较伪绿)"
		}
		return out
	}

	diffRes, diffs, layer, errMsg := diffHeadersAndPayloadsForProduct(dec, productID, serviceName, operation, expectedRsp, out.RawActualPacket, ignorePaths)
	if diffRes != nil {
		out.ActualStatus = diffRes.ActualStatus
	}
	if layer > 0 {
		out.ResultStatus = models.ReplayResultFailed
		out.FailedLayer = layer
		out.FieldDiffs = diffs
		if out.ErrorMessage == "" {
			out.ErrorMessage = errMsg
		}
	}
	return out
}

// evaluateGoldenItemForProduct 评估黄金套件条目：支持 BASELINE_DIFF 与 ASSERTION_ONLY (Rule #0 + 规则矩阵)，
// 并在 MUTATED 派生用例上执行 Mock 兜底告警与服务端 Fail-Closed strict_mock_match 兜底拦截 (ADR-39 D3/D4)。
func evaluateGoldenItemForProduct(
	dec *decoder.Registry,
	productID uint,
	item models.GoldenSuiteItem,
	detail *agentproto.ReplayItemDetail,
	hasDetail bool,
	resultFallbackStatus string,
	ignorePaths []string,
) evaluatedReplayItem {
	verMode := item.VerificationMode
	if verMode == "" {
		verMode = models.VerificationModeBaselineDiff
	}

	out := evaluatedReplayItem{
		ResultStatus:     models.ReplayResultPass,
		VerificationMode: verMode,
		LatencyUs:        1,
	}
	if detail != nil {
		if detail.LatencyUs > 0 {
			out.LatencyUs = detail.LatencyUs
		}
		out.MockTrace = detail.MockTrace
		out.ErrorMessage = detail.ErrorMessage
	}

	warnings, strictViolated := AnalyzeMutatedMockTraceWarnings(item.OriginType, item.StrictMockMatch, out.MockTrace)
	out.MockMatchWarnings = warnings

	if hasDetail && detail != nil && len(detail.ActualRspHex) > 0 {
		if hBytes, hErr := hex.DecodeString(detail.ActualRspHex); hErr == nil && len(hBytes) > 0 {
			out.RawActualPacket = hBytes
			out.ActualPayload = decodeActualPayloadJSONForProduct(dec, productID, item.ServiceName, item.Operation, hBytes)
			if parsed, pErr := crosrpc.ParsePacket(hBytes); pErr == nil && parsed != nil && parsed.Rsp != nil {
				out.ActualStatus = parsed.Rsp.StatusCode
			}
		} else if hErr != nil {
			out.ErrorMessage = fmt.Sprintf("actual_rsp_hex 十六进制解码失败: %v", hErr)
		}
	}

	if isOnewayRequestFrame(item.RawReqPacket) {
		if hasDetail && detail != nil && (detail.Status == models.ReplayResultMockMiss || detail.Status == models.ReplayResultTimeout || detail.Status == models.ReplayResultError) {
			out.ResultStatus = detail.Status
			out.FailedLayer = 1
		}
		return out
	}

	if !hasDetail || detail == nil {
		if resultFallbackStatus == models.ReplayResultMockMiss || resultFallbackStatus == models.ReplayResultTimeout {
			out.ResultStatus = resultFallbackStatus
		} else {
			out.ResultStatus = models.ReplayResultError
		}
		out.FailedLayer = 1
		if out.ErrorMessage == "" {
			out.ErrorMessage = "Agent 未返回该条请求的重放执行明细 (Fail-Closed)"
		}
		return out
	}

	if detail.Status == models.ReplayResultMockMiss || detail.Status == models.ReplayResultTimeout || detail.Status == models.ReplayResultError {
		out.ResultStatus = detail.Status
		out.FailedLayer = 1
		if out.ErrorMessage == "" {
			out.ErrorMessage = fmt.Sprintf("Agent 上报重放异常状态: %s", detail.Status)
		}
		return out
	}

	// 服务端 Fail-Closed 兜底拦截：若开启 strict_mock_match 但 Agent（含未升级旧版 Agent）触发了顺序或全局兜底命中，直接判定 MOCK_MISS
	if strictViolated {
		out.ResultStatus = models.ReplayResultMockMiss
		out.FailedLayer = 1
		out.ErrorMessage = "strict_mock_match 已启用，检测到禁止的顺序/全局兜底命中 (Fail-Closed 判定 MOCK_MISS)"
		return out
	}

	if len(out.RawActualPacket) == 0 {
		out.ResultStatus = models.ReplayResultError
		out.FailedLayer = 1
		if out.ErrorMessage == "" {
			out.ErrorMessage = "未捕获到实际应答报文 (actual_rsp_hex 为空，已禁止空包伪绿)"
		}
		return out
	}

	if verMode == models.VerificationModeAssertionOnly {
		if err := checkPacket(dec, productID, item.ServiceName, item.Operation, out.RawActualPacket, false); err != nil {
			out.ResultStatus = models.ReplayResultError
			out.FailedLayer = 2
			out.ErrorMessage = err.Error()
			return out
		}
		var rules []models.AssertionRule
		if len(item.AssertionRulesJSON) > 0 {
			if err := json.Unmarshal(item.AssertionRulesJSON, &rules); err != nil {
				out.ResultStatus = models.ReplayResultError
				out.FailedLayer = 2
				out.ErrorMessage = fmt.Sprintf("反序列化断言规则失败: %v", err)
				return out
			}
		}
		passed, evalResults, reason := EvaluateAssertionRules(dec, productID, item.ServiceName, item.Operation, out.RawActualPacket, rules)
		out.AssertionResults = evalResults
		if !passed {
			out.ResultStatus = models.ReplayResultFailed
			if len(evalResults) > 0 && !evalResults[0].Passed {
				out.FailedLayer = 1
			} else {
				out.FailedLayer = 2
			}
			out.ErrorMessage = reason
		}
		return out
	}

	// DRAFT 草稿试跑尚未固化基线应答时，在通过连通性、Mock 匹配与非空应答校验后直接返回 PASS 供批量转正采纳
	if item.ItemStatus == models.GoldenItemStatusDraft && len(item.RawRspPacket) == 0 {
		if err := checkPacket(dec, productID, item.ServiceName, item.Operation, out.RawActualPacket, false); err != nil {
			out.ResultStatus = models.ReplayResultError
			out.FailedLayer = 2
			out.ErrorMessage = err.Error()
		}
		return out
	}

	diffRes, diffs, layer, errMsg := diffHeadersAndPayloadsForProduct(dec, productID, item.ServiceName, item.Operation, item.RawRspPacket, out.RawActualPacket, ignorePaths)
	if diffRes != nil {
		out.ActualStatus = diffRes.ActualStatus
	}
	if layer > 0 {
		out.ResultStatus = models.ReplayResultFailed
		out.FailedLayer = layer
		out.FieldDiffs = diffs
		if out.ErrorMessage == "" {
			out.ErrorMessage = errMsg
		}
	}
	return out
}

func appendUniqueIgnorePaths(base []string, extra []string) []string {
	seen := make(map[string]bool, len(base)+len(extra))
	var out []string
	for _, p := range base {
		p = strings.TrimSpace(p)
		if p != "" && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	for _, p := range extra {
		p = strings.TrimSpace(p)
		if p != "" && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}

// hydrateReplayTasks 批量从 contract_replay_items 聚合派生 5 态异常计数（零 N+1 查询，ADR-31 D3）
func hydrateReplayTasks(ctx context.Context, db *gorm.DB, tasks []models.ReplayTask) {
	if db == nil || len(tasks) == 0 {
		return
	}
	taskIDs := make([]uint64, 0, len(tasks))
	for _, t := range tasks {
		if t.ID > 0 {
			taskIDs = append(taskIDs, t.ID)
		}
	}
	if len(taskIDs) == 0 {
		return
	}

	type statusAggRow struct {
		TaskID       uint64
		ResultStatus string
		Cnt          int
	}
	var rows []statusAggRow
	if err := db.WithContext(ctx).
		Model(&models.ReplayItem{}).
		Select("task_id, result_status, COUNT(*) AS cnt").
		Where("task_id IN ?", taskIDs).
		Group("task_id, result_status").
		Scan(&rows).Error; err != nil {
		return
	}

	countsByTask := make(map[uint64]map[string]int, len(taskIDs))
	for _, r := range rows {
		m, ok := countsByTask[r.TaskID]
		if !ok {
			m = make(map[string]int)
			countsByTask[r.TaskID] = m
		}
		m[r.ResultStatus] = r.Cnt
	}

	for i := range tasks {
		if m, ok := countsByTask[tasks[i].ID]; ok {
			tasks[i].FailedRequests = m[models.ReplayResultFailed]
			tasks[i].MockMissRequests = m[models.ReplayResultMockMiss]
			tasks[i].TimeoutRequests = m[models.ReplayResultTimeout]
			tasks[i].ErrorRequests = m[models.ReplayResultError]
		}
	}
}

// hydrateReplayItems 批量派生填充前端报告所需的 sno / header_diff_passed / status_code 别名 (ADR-31 D3)
func hydrateReplayItems(ctx context.Context, db *gorm.DB, items []models.ReplayItem) {
	if len(items) == 0 {
		return
	}
	recSNO := make(map[uint64]string)
	suiteSNO := make(map[uint64]string)

	if db != nil {
		var recIDs, suiteIDs []uint64
		for _, it := range items {
			if it.RecordID != nil && *it.RecordID > 0 {
				recIDs = append(recIDs, *it.RecordID)
			}
			if it.SuiteItemID != nil && *it.SuiteItemID > 0 {
				suiteIDs = append(suiteIDs, *it.SuiteItemID)
			}
		}
		if len(recIDs) > 0 {
			type recRow struct {
				ID  uint64
				SNO models.U64Numeric
			}
			var rRows []recRow
			if err := db.WithContext(ctx).Model(&models.RpcRecord{}).Select("id, sno").Where("id IN ?", recIDs).Scan(&rRows).Error; err == nil {
				for _, r := range rRows {
					recSNO[r.ID] = r.SNO.String()
				}
			}
		}
		if len(suiteIDs) > 0 {
			var sItems []models.GoldenSuiteItem
			if err := db.WithContext(ctx).Select("id, raw_req_packet").Where("id IN ?", suiteIDs).Find(&sItems).Error; err == nil {
				for _, si := range sItems {
					if len(si.RawReqPacket) >= 16 {
						suiteSNO[si.ID] = strconv.FormatUint(binary.BigEndian.Uint64(si.RawReqPacket[8:16]), 10)
					}
				}
			}
		}
	}

	for i := range items {
		it := &items[i]
		it.ActualStatusCode = uint64(it.ActualStatus)
		it.BaselineStatusCode = uint64(it.BaselineStatus)
		it.HeaderDiffPassed = it.FailedLayer != 1 &&
			it.ResultStatus != models.ReplayResultError &&
			it.ResultStatus != models.ReplayResultTimeout &&
			it.ResultStatus != models.ReplayResultMockMiss

		if it.RecordID != nil && recSNO[*it.RecordID] != "" {
			it.SNO = recSNO[*it.RecordID]
		} else if it.SuiteItemID != nil && suiteSNO[*it.SuiteItemID] != "" {
			it.SNO = suiteSNO[*it.SuiteItemID]
		} else if len(it.RawActualPacket) >= 16 {
			it.SNO = strconv.FormatUint(binary.BigEndian.Uint64(it.RawActualPacket[8:16]), 10)
		}
	}
}

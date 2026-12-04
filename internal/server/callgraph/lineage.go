package callgraph

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"code-contract/models"
)

var noiseEntityFields = map[string]bool{
	"user_id":        true,
	"tenant_id":      true,
	"page":           true,
	"page_size":      true,
	"page_no":        true,
	"limit":          true,
	"offset":         true,
	"token":          true,
	"app_id":         true,
	"version":        true,
	"client_ip":      true,
	"trace_id":       true,
	"span_id":        true,
	"father_span_id": true,
}

// lineageNoiseFields 单链参数传递血缘专用噪音字段（排除协议追踪、分页与通用状态码回显，保留 user_id 等业务入参）
var lineageNoiseFields = map[string]bool{
	"trace_id":       true,
	"span_id":        true,
	"father_span_id": true,
	"page":           true,
	"page_size":      true,
	"page_no":        true,
	"limit":          true,
	"offset":         true,
	"version":        true,
	"client_ip":      true,
	"app_id":         true,
	"ret":            true,
	"code":           true,
	"err_code":       true,
	"error_code":     true,
	"status":         true,
	"status_code":    true,
	"msg":            true,
	"message":        true,
}

var lowEntropyValues = map[string]bool{
	"":        true,
	"0":       true,
	"1":       true,
	"-1":      true,
	"true":    true,
	"false":   true,
	"null":    true,
	"nil":     true,
	"ok":      true,
	"success": true,
	"failed":  true,
	"error":   true,
}

// ExtractEntitiesFromMeta 从 HeadersJSON.meta 提取已识别实体
func ExtractEntitiesFromMeta(headersJSON []byte) ([]string, []string) {
	if len(headersJSON) == 0 {
		return nil, nil
	}
	var wrapper struct {
		Meta struct {
			ProducedEntities []string `json:"produced_entities"`
			ConsumedEntities []string `json:"consumed_entities"`
		} `json:"meta"`
	}
	if err := json.Unmarshal(headersJSON, &wrapper); err == nil {
		return wrapper.Meta.ProducedEntities, wrapper.Meta.ConsumedEntities
	}
	return nil, nil
}

// splitEntityPair 解析 "field=value" 或 "field:value"（按最先出现的分隔符拆分）
func splitEntityPair(raw string) (string, string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", false
	}
	idxEq := strings.IndexByte(trimmed, '=')
	idxColon := strings.IndexByte(trimmed, ':')
	idx := -1
	switch {
	case idxEq >= 0 && idxColon >= 0:
		if idxEq < idxColon {
			idx = idxEq
		} else {
			idx = idxColon
		}
	case idxEq >= 0:
		idx = idxEq
	case idxColon >= 0:
		idx = idxColon
	}
	if idx <= 0 {
		return "", "", false
	}
	fn := strings.TrimSpace(trimmed[:idx])
	ev := strings.TrimSpace(trimmed[idx+1:])
	if fn == "" || ev == "" {
		return "", "", false
	}
	return fn, ev, true
}

// NormalizeEntityKey 将实体键规范化为 "lower(field):value"，兼容 "field=value" 与 "field:value"
func NormalizeEntityKey(raw string) string {
	fn, ev, ok := splitEntityPair(raw)
	if !ok {
		return strings.TrimSpace(raw)
	}
	return strings.ToLower(fn) + ":" + ev
}

func formatScalarEntityValue(val interface{}) (string, bool) {
	switch v := val.(type) {
	case string:
		s := strings.TrimSpace(v)
		if !isScalarEligible(s) {
			return "", false
		}
		return s, true
	case float64:
		var s string
		if v == float64(int64(v)) {
			s = strconv.FormatInt(int64(v), 10)
		} else {
			s = strconv.FormatFloat(v, 'f', -1, 64)
		}
		if !isScalarEligible(s) {
			return "", false
		}
		return s, true
	default:
		return "", false
	}
}

func extractEntitiesFromPayloadNode(val interface{}, depth int, seen map[string]bool, out *[]string) {
	if val == nil || depth > 4 || len(*out) >= 50 {
		return
	}
	switch m := val.(type) {
	case map[string]interface{}:
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fv := m[k]
			if isEntityKeyCandidate(k) && !noiseEntityFields[strings.ToLower(strings.TrimSpace(k))] {
				if valStr, ok := formatScalarEntityValue(fv); ok {
					tag := fmt.Sprintf("%s=%s", strings.TrimSpace(k), valStr)
					norm := NormalizeEntityKey(tag)
					if !seen[norm] {
						seen[norm] = true
						*out = append(*out, tag)
					}
				}
			}
			extractEntitiesFromPayloadNode(fv, depth+1, seen, out)
		}
	case []interface{}:
		for idx, item := range m {
			if idx >= 10 {
				break
			}
			extractEntitiesFromPayloadNode(item, depth+1, seen, out)
		}
	}
}

func normalizeEntityList(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		fn, ev, ok := splitEntityPair(item)
		if !ok {
			continue
		}
		if noiseEntityFields[strings.ToLower(fn)] {
			continue
		}
		norm := strings.ToLower(fn) + ":" + ev
		if seen[norm] {
			continue
		}
		seen[norm] = true
		out = append(out, fn+"="+ev)
	}
	return out
}

// ExtractRecordEntities 从单条 RpcRecord 提取产出/消费实体（优先 meta，缺失时回退 PayloadJSON，统一输出 field=value 并过滤噪音字段）
func ExtractRecordEntities(r *models.RpcRecord) ([]string, []string) {
	if r == nil {
		return nil, nil
	}
	metaProduced, metaConsumed := ExtractEntitiesFromMeta(r.HeadersJSON)
	if len(metaProduced) > 0 || len(metaConsumed) > 0 {
		return normalizeEntityList(metaProduced), normalizeEntityList(metaConsumed)
	}

	if len(r.PayloadJSON) == 0 {
		return nil, nil
	}
	var payload struct {
		Req interface{} `json:"req"`
		Rsp interface{} `json:"rsp"`
	}
	if err := json.Unmarshal(r.PayloadJSON, &payload); err != nil {
		return nil, nil
	}

	var produced, consumed []string
	if payload.Rsp != nil {
		seenRsp := make(map[string]bool)
		extractEntitiesFromPayloadNode(payload.Rsp, 1, seenRsp, &produced)
	}
	if payload.Req != nil {
		seenReq := make(map[string]bool)
		extractEntitiesFromPayloadNode(payload.Req, 1, seenReq, &consumed)
	}
	return produced, consumed
}

type scalarLeaf struct {
	Side      string // REQ | RSP
	FieldPath string // req.xxx or rsp.yyy
	Value     string
}

// ExtractParameterLineage 提取单条调用链内参数流转血缘边
func ExtractParameterLineage(records []models.RpcRecord) []ParameterLineageEdgeDTO {
	if len(records) == 0 {
		return nil
	}

	limit := len(records)
	if limit > MaxLineageRecords {
		limit = MaxLineageRecords
	}
	subRecords := records[:limit]

	// 记录每条 record 的标量叶子
	leavesByRecord := make(map[uint64][]scalarLeaf)

	for _, r := range subRecords {
		if len(r.PayloadJSON) == 0 {
			continue
		}
		var payload struct {
			Req interface{} `json:"req"`
			Rsp interface{} `json:"rsp"`
		}
		if err := json.Unmarshal(r.PayloadJSON, &payload); err != nil {
			continue
		}

		var leaves []scalarLeaf
		leafCount := 0
		if payload.Req != nil {
			flattenScalars("req", payload.Req, 1, &leafCount, &leaves)
		}
		if payload.Rsp != nil {
			flattenScalars("rsp", payload.Rsp, 1, &leafCount, &leaves)
		}
		leavesByRecord[r.ID] = leaves
	}

	var edges []ParameterLineageEdgeDTO
	seenEdge := make(map[string]bool)

	appendLineageEdge := func(fromID uint64, fromSide, fromPath string, toID uint64, toSide, toPath, value string) {
		edgeKey := fmt.Sprintf("%d:%s->%d:%s", fromID, fromPath, toID, toPath)
		if seenEdge[edgeKey] {
			return
		}
		seenEdge[edgeKey] = true
		sampleVal := value
		if len(sampleVal) > 64 {
			sampleVal = sampleVal[:61] + "..."
		}
		edges = append(edges, ParameterLineageEdgeDTO{
			FromRecordID:  strconv.FormatUint(fromID, 10),
			FromSide:      fromSide,
			FromFieldPath: fromPath,
			ToRecordID:    strconv.FormatUint(toID, 10),
			ToSide:        toSide,
			ToFieldPath:   toPath,
			SampleValue:   sampleVal,
		})
	}

	// 双重循环寻找真实因果方向的参数流转（禁止同记录自环与未返回父调用 rsp->子 req 逆时序边）
	for i := 0; i < len(subRecords); i++ {
		rA := subRecords[i]
		leavesA := leavesByRecord[rA.ID]
		if len(leavesA) == 0 {
			continue
		}

		// 收集 rA 请求侧已有的标量值，过滤 child.rsp 与 parent.req 原样回显的噪音回流边
		aReqValues := make(map[string]bool)
		for _, l := range leavesA {
			if l.Side == "REQ" {
				aReqValues[l.Value] = true
			}
		}

		for j := i + 1; j < len(subRecords); j++ {
			rB := subRecords[j]
			if rA.ID == rB.ID {
				continue
			}
			leavesB := leavesByRecord[rB.ID]
			if len(leavesB) == 0 {
				continue
			}

			// 若 rA 结束时间晚于 rB 发起时间，说明 rA 是包含 rB 的外层父调用
			aEnclosesB := rA.RspCapturedAtNs != nil && rB.ReqCapturedAtNs > 0 && *rA.RspCapturedAtNs > rB.ReqCapturedAtNs
			bFinishedBeforeA := rB.RspCapturedAtNs == nil || (rA.RspCapturedAtNs != nil && *rA.RspCapturedAtNs >= *rB.RspCapturedAtNs)

			for _, lA := range leavesA {
				for _, lB := range leavesB {
					if lA.Value != lB.Value {
						continue
					}
					switch {
					case lA.Side == "REQ" && lB.Side == "REQ":
						// 1. 上游请求参数向下透传给下游请求
						appendLineageEdge(rA.ID, lA.Side, lA.FieldPath, rB.ID, lB.Side, lB.FieldPath, lA.Value)
					case lA.Side == "RSP" && lB.Side == "REQ" && !aEnclosesB:
						// 2. 已返回的前序兄弟调用应答产出传给后续调用入参
						appendLineageEdge(rA.ID, lA.Side, lA.FieldPath, rB.ID, lB.Side, lB.FieldPath, lA.Value)
					case lA.Side == "RSP" && lB.Side == "RSP" && aEnclosesB && bFinishedBeforeA && !aReqValues[lB.Value]:
						// 3. 嵌套子调用应答结果回流聚合至外层父调用应答（排除父请求原样回显）
						appendLineageEdge(rB.ID, lB.Side, lB.FieldPath, rA.ID, lA.Side, lA.FieldPath, lB.Value)
					}
				}
			}
		}
	}

	sort.Slice(edges, func(i, j int) bool {
		if edges[i].FromRecordID != edges[j].FromRecordID {
			return edges[i].FromRecordID < edges[j].FromRecordID
		}
		if edges[i].ToRecordID != edges[j].ToRecordID {
			return edges[i].ToRecordID < edges[j].ToRecordID
		}
		if edges[i].FromFieldPath != edges[j].FromFieldPath {
			return edges[i].FromFieldPath < edges[j].FromFieldPath
		}
		return edges[i].ToFieldPath < edges[j].ToFieldPath
	})

	if edges == nil {
		edges = []ParameterLineageEdgeDTO{}
	}
	return edges
}

func extractLeafFieldName(path string) string {
	lastDot := strings.LastIndexByte(path, '.')
	seg := path
	if lastDot >= 0 {
		seg = path[lastDot+1:]
	}
	if bracketIdx := strings.IndexByte(seg, '['); bracketIdx >= 0 {
		seg = seg[:bracketIdx]
	}
	return strings.ToLower(strings.TrimSpace(seg))
}

func appendEligibleScalar(prefix, raw string, count *int, out *[]scalarLeaf) {
	s := strings.TrimSpace(raw)
	if !isScalarEligible(s) || lineageNoiseFields[extractLeafFieldName(prefix)] {
		return
	}
	side := "REQ"
	if strings.HasPrefix(prefix, "rsp") {
		side = "RSP"
	}
	*out = append(*out, scalarLeaf{Side: side, FieldPath: prefix, Value: s})
	*count++
}

func flattenScalars(prefix string, val interface{}, depth int, count *int, out *[]scalarLeaf) {
	if depth > MaxLineageDepth || *count >= MaxScalarLeaves {
		return
	}

	switch v := val.(type) {
	case map[string]interface{}:
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			field := k
			if prefix != "" {
				field = prefix + "." + k
			}
			flattenScalars(field, v[k], depth+1, count, out)
		}
	case []interface{}:
		for idx, item := range v {
			if idx > 10 {
				break // 数组仅探查前 10 个元素
			}
			field := fmt.Sprintf("%s[%d]", prefix, idx)
			flattenScalars(field, item, depth+1, count, out)
		}
	case string:
		appendEligibleScalar(prefix, v, count, out)
	case float64:
		// 数字转换为整型或浮点字符串
		var s string
		if v == float64(int64(v)) {
			s = strconv.FormatInt(int64(v), 10)
		} else {
			s = strconv.FormatFloat(v, 'f', -1, 64)
		}
		appendEligibleScalar(prefix, s, count, out)
	case bool:
		// 布尔值归为低熵忽略
	}
}

func isScalarEligible(s string) bool {
	if len(s) < 3 {
		return false
	}
	lower := strings.ToLower(s)
	if lowEntropyValues[lower] {
		return false
	}
	return true
}

// BuildEntityChains 构建跨调用链业务实体生命周期链
func BuildEntityChains(records []models.RpcRecord) []EntityLifecycleChainDTO {
	// 实体主键 -> chain
	chainsMap := make(map[string]*EntityLifecycleChainDTO)

	addStep := func(pair string, r *models.RpcRecord, role string) {
		fn, ev, ok := splitEntityPair(pair)
		if !ok || noiseEntityFields[strings.ToLower(fn)] {
			return
		}
		ek := fmt.Sprintf("%s:%s", fn, ev)
		rootIDStr := strconv.FormatUint(r.ID, 10)
		chain, exists := chainsMap[ek]
		if !exists {
			chain = &EntityLifecycleChainDTO{
				EntityKey:   ek,
				FieldName:   fn,
				EntityValue: ev,
				Steps:       make([]EntityLifecycleStepDTO, 0),
			}
			chainsMap[ek] = chain
		}
		if role == "PRODUCER" && chain.ProducerRootRecordID == "" {
			chain.ProducerRootRecordID = rootIDStr
		}
		chain.Steps = append(chain.Steps, EntityLifecycleStepDTO{
			RootRecordID: rootIDStr,
			SeqNo:        r.SeqNo,
			Operation:    r.Operation,
			Role:         role,
		})
	}

	for i := range records {
		r := &records[i]
		produced, consumed := ExtractRecordEntities(r)
		for _, p := range produced {
			addStep(p, r, "PRODUCER")
		}
		for _, c := range consumed {
			addStep(c, r, "CONSUMER")
		}
	}

	result := make([]EntityLifecycleChainDTO, 0, len(chainsMap))
	for _, chain := range chainsMap {
		// 仅保留跨步实体（至少有 2 个步骤，或包含 PRODUCER）
		if len(chain.Steps) >= 2 || chain.ProducerRootRecordID != "" {
			sort.Slice(chain.Steps, func(i, j int) bool {
				return chain.Steps[i].SeqNo < chain.Steps[j].SeqNo
			})
			result = append(result, *chain)
		}
	}

	sort.Slice(result, func(i, j int) bool {
		return result[i].EntityKey < result[j].EntityKey
	})

	if result == nil {
		result = []EntityLifecycleChainDTO{}
	}
	return result
}

func isEntityKeyCandidate(key string) bool {
	lk := strings.ToLower(key)
	if noiseEntityFields[lk] {
		return false
	}
	return strings.HasSuffix(lk, "_id") || strings.HasSuffix(lk, "_no") || strings.HasSuffix(lk, "id") || strings.HasSuffix(lk, "no")
}

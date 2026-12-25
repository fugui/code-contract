package callgraph

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"code-contract/models"
	"code-contract/pkg/agentproto"
	"gorm.io/gorm"
)

// 展示只读取已启用的绑定，模板不自动参与采集或推荐。
func LoadEffectiveEventBindings(db *gorm.DB, productID uint) []models.ContractEventBinding {
	var rows []models.ContractEventBinding
	if db == nil || db.Where("product_id=? AND enabled", productID).Order("id").Find(&rows).Error != nil {
		return nil
	}
	return rows
}

func entryBinding(ev *models.ContractEventRecord, bindings []models.ContractEventBinding, r models.RpcRecord, arch uint64) *models.ContractEventBinding {
	var match *models.ContractEventBinding
	for i := range bindings {
		b := &bindings[i]
		if b.Topic != ev.Topic || !b.MatchesEntry(r, arch) || !ev.AppliesTo(b.ID) {
			continue
		}
		if match != nil {
			return nil
		}
		match = b
	}
	return match
}

func loadSessionContractEvents(db *gorm.DB, productID uint, sessionID uint64) []models.ContractEventRecord {
	if db == nil || sessionID == 0 || !db.Migrator().HasTable(&models.ContractEventRecord{}) {
		return nil
	}
	var events []models.ContractEventRecord
	q := db.Where("session_id = ?", sessionID)
	if productID > 0 {
		q = q.Where("product_id = ?", productID)
	}
	_ = q.Order("occurred_at ASC, id ASC").Find(&events).Error
	return events
}

func parseEventCorrelationAndJSON(ev *models.ContractEventRecord) (map[string]interface{}, map[string]interface{}) {
	corr := make(map[string]interface{})
	if len(ev.Correlation) > 0 {
		_ = json.Unmarshal(ev.Correlation, &corr)
	}
	payload := make(map[string]interface{})
	if len(ev.PayloadJSON) > 0 {
		_ = json.Unmarshal(ev.PayloadJSON, &payload)
	}
	return corr, payload
}

func toInt32Safe(v interface{}) (int32, bool) {
	switch val := v.(type) {
	case float64:
		if math.Trunc(val) == val && val >= math.MinInt32 && val <= math.MaxInt32 {
			return int32(val), true
		}
	case int64:
		if val >= math.MinInt32 && val <= math.MaxInt32 {
			return int32(val), true
		}
	case int32:
		return val, true
	case int:
		if val >= math.MinInt32 && val <= math.MaxInt32 {
			return int32(val), true
		}
	case string:
		if parsed, err := strconv.ParseInt(strings.TrimSpace(val), 10, 32); err == nil {
			return int32(parsed), true
		}
	case json.Number:
		if parsed, err := val.Int64(); err == nil && parsed >= math.MinInt32 && parsed <= math.MaxInt32 {
			return int32(parsed), true
		}
	}
	return 0, false
}

// extractCorrelationValuesFromJSON 从 RPC payload_json 的 req/rsp 递归抽取整数关联键值
func extractCorrelationValuesFromJSON(raw []byte, extraField string) (reqVals []int32, rspVals []int32) {
	if len(raw) == 0 {
		return nil, nil
	}
	var obj map[string]interface{}
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return nil, nil
	}
	targetFields := map[string]bool{
		"actionid":   true,
		"action_id":  true,
		"actionids":  true,
		"action_ids": true,
	}
	if ef := strings.ToLower(strings.TrimSpace(extraField)); ef != "" {
		targetFields[ef] = true
		targetFields[ef+"s"] = true
	}
	var walk func(node interface{}, out *[]int32, seen map[int32]bool)
	walk = func(node interface{}, out *[]int32, seen map[int32]bool) {
		switch cur := node.(type) {
		case map[string]interface{}:
			for k, v := range cur {
				lk := strings.ToLower(strings.TrimSpace(k))
				if targetFields[lk] {
					switch val := v.(type) {
					case []interface{}:
						for _, elem := range val {
							if n, ok := toInt32Safe(elem); ok {
								if n != 0 && !seen[n] {
									seen[n] = true
									*out = append(*out, n)
								}
							} else {
								walk(elem, out, seen)
							}
						}
					case map[string]interface{}:
						// 同名嵌套对象（如 {"actionIds": {"actionIds": [1000026]}}）继续下钻
						walk(val, out, seen)
					default:
						if n, ok := toInt32Safe(v); ok && n != 0 && !seen[n] {
							seen[n] = true
							*out = append(*out, n)
						}
					}
				} else {
					walk(v, out, seen)
				}
			}
		case []interface{}:
			for _, elem := range cur {
				walk(elem, out, seen)
			}
		}
	}

	reqSeen := make(map[int32]bool)
	rspSeen := make(map[int32]bool)
	if reqNode, ok := obj["req"]; ok {
		walk(reqNode, &reqVals, reqSeen)
	}
	if rspNode, ok := obj["rsp"]; ok {
		walk(rspNode, &rspVals, rspSeen)
	}
	if len(reqVals) == 0 && len(rspVals) == 0 {
		walk(obj, &reqVals, reqSeen)
	}
	return reqVals, rspVals
}

func extractEventCorrelationValue(ev *models.ContractEventRecord, corrField string) (int32, bool) {
	corr, payload := parseEventCorrelationAndJSON(ev)
	if corrField == "" {
		corrField = models.DefaultActionResultCorrelationField
	}
	for k, v := range corr {
		if strings.EqualFold(k, corrField) || strings.EqualFold(k, "actionId") {
			if n, ok := toInt32Safe(v); ok {
				return n, true
			}
		}
	}
	for _, v := range corr {
		if n, ok := toInt32Safe(v); ok && n != 0 {
			return n, true
		}
	}
	for k, v := range payload {
		if strings.EqualFold(k, corrField) || strings.EqualFold(k, "actionId") {
			if n, ok := toInt32Safe(v); ok {
				return n, true
			}
		}
	}
	return 0, false
}

func resolveBindingForEvent(ev *models.ContractEventRecord, bindings []models.ContractEventBinding) *models.ContractEventBinding {
	var match *models.ContractEventBinding
	for i := range bindings {
		if bindings[i].Topic == ev.Topic && ev.AppliesTo(bindings[i].ID) {
			if match != nil {
				return nil
			}
			match = &bindings[i]
		}
	}
	return match
}

func buildCallChainEventNodeDTO(
	ev *models.ContractEventRecord,
	binding *models.ContractEventBinding,
	linkedRecordID string,
	linkReason string,
) CallChainEventNodeDTO {
	corr, payload := parseEventCorrelationAndJSON(ev)
	attributed := (binding != nil && binding.ID > 0) || (ev.BindingID != nil && *ev.BindingID > 0)
	var bindingIDStr *string
	if ev.BindingID != nil && *ev.BindingID > 0 {
		s := strconv.FormatUint(*ev.BindingID, 10)
		bindingIDStr = &s
	} else if binding != nil && binding.ID > 0 {
		s := strconv.FormatUint(binding.ID, 10)
		bindingIDStr = &s
	}
	entryOp := ""
	if binding != nil {
		entryOp = binding.EntryOperation
	}
	return CallChainEventNodeDTO{
		ID:             strconv.FormatUint(ev.ID, 10),
		OccurredAt:     ev.OccurredAt.UTC().Format(time.RFC3339Nano),
		OccurredAtNs:   ev.OccurredAt.UnixNano(),
		Topic:          ev.Topic,
		Side:           ev.Side,
		Attributed:     attributed,
		PayloadSHA256:  ev.PayloadSHA256,
		PayloadJSON:    payload,
		TraceID:        ev.TraceID,
		SpanID:         ev.SpanID,
		FatherSpanID:   ev.FatherSpanID,
		Correlation:    corr,
		PID:            ev.PID,
		ProcessName:    ev.ProcessName,
		BindingID:      bindingIDStr,
		EntryOperation: entryOp,
		LinkedRecordID: linkedRecordID,
		LinkReason:     linkReason,
	}
}

func collectTreeNodeIDs(node *CallChainNodeDTO, out *[]uint64) {
	if node == nil {
		return
	}
	if id, err := strconv.ParseUint(node.Record.ID, 10, 64); err == nil && id > 0 {
		*out = append(*out, id)
	}
	if node.StitchedIngressRecord != nil {
		if sid, err := strconv.ParseUint(node.StitchedIngressRecord.ID, 10, 64); err == nil && sid > 0 {
			*out = append(*out, sid)
		}
	}
	for i := range node.Children {
		collectTreeNodeIDs(&node.Children[i], out)
	}
}

var (
	// CORRELATION_MATCH 宽松软告警时间窗（仅用于同角色去重与软告警，不硬丢弃合法异步事件）
	correlationSoftWindowBefore = 5 * time.Minute
	correlationSoftWindowAfter  = 10 * time.Minute
)

type matchedTreeEvent struct {
	ev             *models.ContractEventRecord
	binding        *models.ContractEventBinding
	linkedRecordID string
	linkReason     string
	dto            CallChainEventNodeDTO
}

type treeEventIndex struct {
	rootRecordID   string
	rootStartNs    int64
	rootEndNs      int64
	traceSet       map[string]string
	producerByCorr map[int32]string
	consumerByCorr map[int32]string
	ops            map[string]struct{}
}

func formatWindowDurationZh(deltaNs int64) string {
	d := time.Duration(deltaNs)
	if d < 0 {
		d = -d
	}
	if d >= time.Minute {
		return fmt.Sprintf("%.1f 分钟", d.Minutes())
	}
	if d >= time.Second {
		return fmt.Sprintf("%.1f 秒", d.Seconds())
	}
	return fmt.Sprintf("%.1fms", float64(d)/float64(time.Millisecond))
}

func populateEventWindowMeta(dto *CallChainEventNodeDTO, evNs, rootStartNs, rootEndNs int64, linkReason string) {
	if dto == nil || rootStartNs <= 0 {
		return
	}
	relUs := (evNs - rootStartNs) / 1000
	dto.RelativeOffsetUs = &relUs

	if evNs < rootStartNs {
		dto.WindowStatus = EventWindowBeforeRoot
		deltaUs := (rootStartNs - evNs) / 1000
		dto.WindowDeltaUs = &deltaUs
	} else if rootEndNs > 0 && evNs > rootEndNs {
		dto.WindowStatus = EventWindowAfterChain
		deltaUs := (evNs - rootEndNs) / 1000
		dto.WindowDeltaUs = &deltaUs
	} else {
		dto.WindowStatus = EventWindowInWindow
	}

	if linkReason == "CORRELATION_MATCH" {
		if evNs < rootStartNs-int64(correlationSoftWindowBefore) {
			dto.WindowWarning = fmt.Sprintf(
				"事件早于根调用 %s（超出宽松窗口 %s），可能存在关联键复用",
				formatWindowDurationZh(rootStartNs-evNs),
				formatWindowDurationZh(int64(correlationSoftWindowBefore)),
			)
		} else if rootEndNs > 0 && evNs > rootEndNs+int64(correlationSoftWindowAfter) {
			dto.WindowWarning = fmt.Sprintf(
				"事件晚于链路结束 %s（超出宽松窗口 %s），可能存在关联键复用",
				formatWindowDurationZh(evNs-rootEndNs),
				formatWindowDurationZh(int64(correlationSoftWindowAfter)),
			)
		}
	}
}

func distanceToChainWindow(evNs, rootStartNs, rootEndNs int64) int64 {
	if evNs < rootStartNs {
		return rootStartNs - evNs
	}
	if rootEndNs > 0 && evNs > rootEndNs {
		return evNs - rootEndNs
	}
	return 0
}

func isWithinSoftWindow(evNs, rootStartNs, rootEndNs int64) bool {
	if rootStartNs <= 0 {
		return true
	}
	if evNs < rootStartNs-int64(correlationSoftWindowBefore) {
		return false
	}
	if rootEndNs > 0 && evNs > rootEndNs+int64(correlationSoftWindowAfter) {
		return false
	}
	return true
}

type corrRoleCandidate struct {
	treeIdx int
	recID   string
}

func selectCorrelationRoleTrees(candidates []corrRoleCandidate, evNs int64, indices []treeEventIndex) []corrRoleCandidate {
	if len(candidates) <= 1 {
		return candidates
	}
	inWindow := make([]corrRoleCandidate, 0, len(candidates))
	for _, c := range candidates {
		ti := indices[c.treeIdx]
		if isWithinSoftWindow(evNs, ti.rootStartNs, ti.rootEndNs) {
			inWindow = append(inWindow, c)
		}
	}
	if len(inWindow) > 0 {
		return inWindow
	}
	// 全部超窗时仅保留时间距离最近的一棵（不硬丢弃）
	best := candidates[0]
	bestDist := distanceToChainWindow(evNs, indices[best.treeIdx].rootStartNs, indices[best.treeIdx].rootEndNs)
	for _, c := range candidates[1:] {
		d := distanceToChainWindow(evNs, indices[c.treeIdx].rootStartNs, indices[c.treeIdx].rootEndNs)
		if d < bestDist {
			best = c
			bestDist = d
		}
	}
	return []corrRoleCandidate{best}
}

// matchSessionEventsToTrees 统一计算会话契约事件到各调用树的归属（表格与泳道单一事实源）
func matchSessionEventsToTrees(
	events []models.ContractEventRecord,
	bindings []models.ContractEventBinding,
	pairedContractDeliverIDs map[string]bool,
	deliverByPubID map[string]crossSidePubAttachment,
	groups []CallChainGroupDTO,
	recByID map[uint64]*models.RpcRecord,
) map[int][]matchedTreeEvent {
	result := make(map[int][]matchedTreeEvent)
	if len(events) == 0 || len(groups) == 0 {
		return result
	}

	indices := make([]treeEventIndex, len(groups))
	for gi := range groups {
		grp := &groups[gi]
		var ids []uint64
		collectTreeNodeIDs(&grp.Root, &ids)
		var rootStartNs, rootEndNs int64
		if hasValidTreeRecords(&grp.Root, recByID) {
			rootStartNs, rootEndNs = computeTimeSpan(&grp.Root, recByID)
		}
		ti := treeEventIndex{
			rootRecordID:   grp.RootRecordID,
			rootStartNs:    rootStartNs,
			rootEndNs:      rootEndNs,
			traceSet:       make(map[string]string),
			producerByCorr: make(map[int32]string),
			consumerByCorr: make(map[int32]string),
			ops:            make(map[string]struct{}),
		}
		for _, rid := range ids {
			rec := recByID[rid]
			if rec == nil {
				continue
			}
			ridStr := strconv.FormatUint(rec.ID, 10)
			if rec.TraceID != "" && rec.TraceID != "0" {
				ti.traceSet[rec.TraceID] = ridStr
			}
			if rec.Operation != "" {
				ti.ops[rec.Operation] = struct{}{}
			}
			reqVals, rspVals := extractCorrelationValuesFromJSON(rec.PayloadJSON, "")
			for _, v := range reqVals {
				if _, ok := ti.consumerByCorr[v]; !ok {
					ti.consumerByCorr[v] = ridStr
				}
			}
			for _, v := range rspVals {
				if _, ok := ti.producerByCorr[v]; !ok {
					ti.producerByCorr[v] = ridStr
				}
			}
		}
		indices[gi] = ti
	}

	appendMatch := func(treeIdx int, ev *models.ContractEventRecord, evIDStr string, b *models.ContractEventBinding, linkedID, reason string) {
		ti := indices[treeIdx]
		dto := buildCallChainEventNodeDTO(ev, b, linkedID, reason)
		populateEventWindowMeta(&dto, ev.OccurredAt.UnixNano(), ti.rootStartNs, ti.rootEndNs, reason)
		if strings.EqualFold(ev.Side, models.EventSidePub) && deliverByPubID != nil {
			if att, ok := deliverByPubID[evIDStr]; ok {
				dto.CrossSideDeliverCount = len(att.refs)
				dto.CrossSideConfidence = att.confidence
				dto.CrossSideDelivers = att.refs
			}
		}
		result[treeIdx] = append(result[treeIdx], matchedTreeEvent{
			ev:             ev,
			binding:        b,
			linkedRecordID: linkedID,
			linkReason:     reason,
			dto:            dto,
		})
	}

	for ei := range events {
		ev := &events[ei]
		evIDStr := strconv.FormatUint(ev.ID, 10)
		// 同批次已捕获对应 PUB 时，默认主展示 PUB，DELIVER 作为辅通道挂接在 PUB 上 (ADR-46 D4.4)
		if strings.EqualFold(ev.Side, models.EventSideDeliver) && pairedContractDeliverIDs[evIDStr] {
			continue
		}
		evNs := ev.OccurredAt.UnixNano()
		b := resolveBindingForEvent(ev, bindings)
		corrField := ""
		if b != nil {
			corrField = b.CorrelationField
		}

		matchedByTree := make(map[int]bool)

		// L1: TRACE_EXACT
		if ev.TraceID != "" && ev.TraceID != "0" {
			for gi := range indices {
				if rStr, ok := indices[gi].traceSet[ev.TraceID]; ok {
					matchedByTree[gi] = true
					appendMatch(gi, ev, evIDStr, b, rStr, "TRACE_EXACT")
				}
			}
		}

		// L2: CORRELATION_MATCH（区分 Producer/Consumer 角色，同角色按宽松窗口就近归属）
		if val, ok := extractEventCorrelationValue(ev, corrField); ok {
			var prodCandidates []corrRoleCandidate
			var consCandidates []corrRoleCandidate
			for gi := range indices {
				if matchedByTree[gi] {
					continue
				}
				if rStr, hit := indices[gi].producerByCorr[val]; hit {
					prodCandidates = append(prodCandidates, corrRoleCandidate{treeIdx: gi, recID: rStr})
				}
				if rStr, hit := indices[gi].consumerByCorr[val]; hit {
					consCandidates = append(consCandidates, corrRoleCandidate{treeIdx: gi, recID: rStr})
				}
			}
			chosen := make(map[int]string)
			for _, c := range selectCorrelationRoleTrees(prodCandidates, evNs, indices) {
				chosen[c.treeIdx] = c.recID
			}
			// 同一棵树同时具备产出与消费角色时，优先保留 consumer 记录 ID（与历史行为一致）
			for _, c := range selectCorrelationRoleTrees(consCandidates, evNs, indices) {
				chosen[c.treeIdx] = c.recID
			}
			for gi := range indices {
				if rStr, ok := chosen[gi]; ok {
					matchedByTree[gi] = true
					appendMatch(gi, ev, evIDStr, b, rStr, "CORRELATION_MATCH")
				}
			}
		}

		// L3: TEMPORAL_BINDING（仅对未命中 L1/L2 的树生效，与泳道口径统一）
		if b != nil {
			entryOps := b.EntryOperations()
			if len(entryOps) > 0 {
				for gi := range indices {
					if matchedByTree[gi] {
						continue
					}
					ti := indices[gi]
					if ti.rootStartNs <= 0 {
						continue
					}
					if !slices.ContainsFunc(entryOps, func(op string) bool {
						_, ok := ti.ops[op]
						return ok
					}) {
						continue
					}
					if evNs >= ti.rootStartNs-int64(60*time.Second) && (ti.rootEndNs == 0 || evNs <= ti.rootEndNs+int64(5*time.Second)) {
						matchedByTree[gi] = true
						appendMatch(gi, ev, evIDStr, b, "", "TEMPORAL_BINDING")
					}
				}
			}
		}
	}

	return result
}

func hasValidTreeRecords(node *CallChainNodeDTO, recByID map[uint64]*models.RpcRecord) bool {
	if node == nil {
		return false
	}
	if id, err := strconv.ParseUint(node.Record.ID, 10, 64); err == nil && recByID[id] != nil {
		return true
	}
	return false
}

// AttachEventsToCallChains 将同会话的契约事件统一挂载到对应调用树分组上（表格与泳道 SSOT）
func AttachEventsToCallChains(
	db *gorm.DB,
	productID uint,
	sessionID uint64,
	groups []CallChainGroupDTO,
	records []models.RpcRecord,
) int {
	events := loadSessionContractEvents(db, productID, sessionID)
	if len(events) == 0 || len(groups) == 0 {
		return len(events)
	}
	crossReport, _ := LoadSessionCrossSideCorrelations(db, productID, sessionID, "", "")
	deliverByPubID, pairedContractDeliverIDs := indexCrossSideDeliveriesForContractPubs(crossReport)
	bindings := LoadEffectiveEventBindings(db, productID)
	recByID := make(map[uint64]*models.RpcRecord, len(records))
	for i := range records {
		recByID[records[i].ID] = &records[i]
	}

	matchedByTree := matchSessionEventsToTrees(events, bindings, pairedContractDeliverIDs, deliverByPubID, groups, recByID)
	for gi := range groups {
		items := matchedByTree[gi]
		if len(items) == 0 {
			continue
		}
		dtos := make([]CallChainEventNodeDTO, 0, len(items))
		for _, it := range items {
			dtos = append(dtos, it.dto)
		}
		groups[gi].ContractEvents = dtos
		groups[gi].EventCount = len(dtos)
	}
	return len(events)
}

// SessionActionResultEntryOp 表示录制批次中消费了 SCGetActionResultA 的入口方法样本。
type SessionActionResultEntryOp struct {
	ServiceName string
	Operation   string
	Record      models.RpcRecord
}

// DiscoverSessionActionResultEntryOps 发现指定批次中调用过 SCGetActionResultA 的 INGRESS 入口（轻量投影，按服务+操作去重）。
func DiscoverSessionActionResultEntryOps(db *gorm.DB, productID uint, sessionID, sourceProcessID uint64) ([]SessionActionResultEntryOp, error) {
	if db == nil || sessionID == 0 {
		return nil, nil
	}
	egQuery := db.Model(&models.RpcRecord{}).
		Select("id, process_id, trace_id, req_captured_at_ns").
		Where("session_id = ? AND direction = ? AND operation = ?", sessionID, models.RpcDirEgress, "SCGetActionResultA")
	if productID > 0 {
		egQuery = egQuery.Where("product_id = ?", productID)
	}
	if sourceProcessID > 0 {
		egQuery = egQuery.Where("process_id = ?", sourceProcessID)
	}
	var scGetEgress []models.RpcRecord
	if err := egQuery.Order(models.ReplayCaptureOrder).Find(&scGetEgress).Error; err != nil {
		return nil, err
	}
	if len(scGetEgress) == 0 {
		return nil, nil
	}

	inQuery := db.Model(&models.RpcRecord{}).
		Select("id, process_id, agent_id, service_name, operation, direction, trace_id, req_captured_at_ns, rsp_captured_at_ns").
		Where("session_id = ? AND direction = ?", sessionID, models.RpcDirIngress)
	if productID > 0 {
		inQuery = inQuery.Where("product_id = ?", productID)
	}
	if sourceProcessID > 0 {
		inQuery = inQuery.Where("process_id = ?", sourceProcessID)
	}
	var ingressRecords []models.RpcRecord
	if err := inQuery.Order(models.ReplayCaptureOrder).Find(&ingressRecords).Error; err != nil {
		return nil, err
	}

	type entryKey struct{ service, operation string }
	seen := make(map[entryKey]bool)
	out := make([]SessionActionResultEntryOp, 0)
	for _, inRec := range ingressRecords {
		if len(ScopeEgress(inRec, scGetEgress)) == 0 {
			continue
		}
		k := entryKey{service: inRec.ServiceName, operation: inRec.Operation}
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, SessionActionResultEntryOp{
			ServiceName: inRec.ServiceName,
			Operation:   inRec.Operation,
			Record:      inRec,
		})
	}
	return out, nil
}

func defaultConsumerOperationForBinding(b *models.ContractEventBinding) string {
	if b != nil && strings.EqualFold(strings.TrimSpace(b.PayloadSchema), models.DefaultActionResultSchema) {
		return "SCGetActionResultA"
	}
	return ""
}

func formatRecordRef(rec *models.RpcRecord, fallbackID uint64, includeOp bool) string {
	id := fallbackID
	seq := int64(0)
	op := ""
	if rec != nil {
		if id == 0 {
			id = rec.ID
		}
		seq = rec.SeqNo
		op = rec.Operation
	}
	if includeOp && op != "" {
		if seq > 0 {
			return fmt.Sprintf("#%d (ID:%d, %s)", seq, id, op)
		}
		return fmt.Sprintf("ID:%d (%s)", id, op)
	}
	if seq > 0 {
		return fmt.Sprintf("#%d (ID:%d)", seq, id)
	}
	return fmt.Sprintf("ID:%d", id)
}

// SuggestEventInjectionPlans 为重放任务与闭包预览自动匹配并构造契约事件注入计划 (ADR-42)
func SuggestEventInjectionPlans(
	db *gorm.DB,
	productID uint,
	sessionID uint64,
	selectedRecordIDs []uint64,
) ([]agentproto.EventInjectionPlan, []ReplayClosureEventItemDTO, []string, error) {
	if db == nil || sessionID == 0 {
		return nil, nil, nil, nil
	}

	var events []models.ContractEventRecord
	if err := db.Where("product_id=? AND session_id=?", productID, sessionID).Order("occurred_at,id").Find(&events).Error; err != nil {
		return nil, nil, nil, err
	}

	var sessionRecords []models.RpcRecord
	if err := db.Model(&models.RpcRecord{}).
		Select(`id, seq_no, process_id, agent_id, service_name, operation, direction, trace_id, req_captured_at_ns, rsp_captured_at_ns, payload_json,
  (is_truncated OR exchange_type='REQ_ONLY' OR COALESCE(octet_length(raw_req_packet),0)=0 OR COALESCE(octet_length(raw_rsp_packet),0)=0) AS is_truncated`).
		Where("product_id=? AND session_id=?", productID, sessionID).
		Order(models.ReplayCaptureOrder).
		Find(&sessionRecords).Error; err != nil {
		return nil, nil, nil, err
	}
	if len(sessionRecords) == 0 {
		return nil, nil, nil, nil
	}

	var session models.RecordingSession
	if err := db.Where("product_id=? AND id=?", productID, sessionID).First(&session).Error; err != nil {
		return nil, nil, nil, err
	}
	cache := make(map[uint][]models.ContractEventBinding)
	var egress []models.RpcRecord
	for _, r := range sessionRecords {
		if r.Direction == "EGRESS" {
			egress = append(egress, r)
		}
	}
	recByID := make(map[uint64]*models.RpcRecord, len(sessionRecords))
	for i := range sessionRecords {
		recByID[sessionRecords[i].ID] = &sessionRecords[i]
	}

	// 将每条 INGRESS 根记录及其子孙记录提取出消费与产出的 correlation 值
	type rootEventMeta struct {
		rootRec         *models.RpcRecord
		incompleteQuery uint64
		consumedVals    map[int32]string
		producedVals    map[int32][]string
		allOps          map[string]bool
	}
	var rootOrder []uint64
	rootMetaMap := make(map[uint64]*rootEventMeta)
	for i := range sessionRecords {
		rootRec := &sessionRecords[i]
		if rootRec.Direction != "INGRESS" {
			continue
		}
		rootID := rootRec.ID
		meta := &rootEventMeta{
			rootRec:      rootRec,
			consumedVals: make(map[int32]string),
			producedVals: make(map[int32][]string),
			allOps:       make(map[string]bool),
		}
		for _, nr := range ScopeEgress(*rootRec, egress) {
			if nr.IsTruncated {
				if nr.Operation == "SCGetActionResultA" {
					meta.incompleteQuery = nr.ID
				}
				continue
			}
			if nr.Operation != "" {
				meta.allOps[nr.Operation] = true
			}
			reqV, rspV := extractCorrelationValuesFromJSON(nr.PayloadJSON, "")
			if nr.Operation != "SCGetActionResultA" {
				reqV = nil
			} else if len(reqV) == 0 {
				meta.incompleteQuery = nr.ID
			}
			if nr.Operation != "SCQueueActionA" {
				rspV = nil
			}
			for _, v := range reqV {
				if prev, ok := meta.consumedVals[v]; ok && prev != nr.ServiceName {
					meta.incompleteQuery = nr.ID
				}
				meta.consumedVals[v] = nr.ServiceName
			}
			for _, v := range rspV {
				meta.producedVals[v] = append(meta.producedVals[v], nr.ServiceName)
			}
		}
		rootMetaMap[rootID] = meta
	}

	// 选择只决定成员。根节点的展示顺序可能与下发顺序不同。
	selected := make(map[uint64]bool, len(selectedRecordIDs))
	for _, id := range selectedRecordIDs {
		selected[id] = true
	}
	var effectiveSelected []uint64
	for _, r := range sessionRecords {
		if rootMetaMap[r.ID] == nil {
			continue
		}
		rootOrder = append(rootOrder, r.ID)
		if len(selectedRecordIDs) == 0 || selected[r.ID] {
			selected[r.ID] = true
			effectiveSelected = append(effectiveSelected, r.ID)
		}
	}
	plans := make([]agentproto.EventInjectionPlan, 0)
	items := make([]ReplayClosureEventItemDTO, 0)
	warnings := make([]string, 0)
	seenPlanKey := make(map[string]bool)

	for _, targetID := range effectiveSelected {
		targetRec := recByID[targetID]
		if targetRec == nil || targetRec.Direction != "INGRESS" {
			continue
		}
		targetMeta := rootMetaMap[targetID]
		if targetMeta == nil {
			continue
		}

		ver, arch, err := session.EventScope(db, *targetRec)
		if err != nil {
			return nil, nil, nil, err
		}
		bindings, ok := cache[ver]
		if !ok {
			bindings, err = models.EffectiveEventBindings(db, productID, ver)
			if err != nil {
				return nil, nil, nil, err
			}
			cache[ver] = bindings
		}
		start := len(plans)
		var matches []models.ContractEventBinding
		for _, b := range bindings {
			if !b.MatchesEntry(*targetRec, arch) {
				continue
			}
			matches = append(matches, b)
		}
		groups, err := models.StatefulDependencyGroups(matches)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("入口 %s %v", formatRecordRef(targetRec, targetID, false), err))
			continue
		}
		if len(groups) > 0 && targetMeta.incompleteQuery != 0 {
			warnings = append(warnings, fmt.Sprintf("入口 %s 的结果查询 %s 缺少完整应答或无法确认唯一 actionId，请重录", formatRecordRef(targetRec, targetID, false), formatRecordRef(recByID[targetMeta.incompleteQuery], targetMeta.incompleteQuery, false)))
			continue
		}
		for _, g := range groups {
			b := g[0]
			if !slices.ContainsFunc(events, func(ev models.ContractEventRecord) bool {
				return ev.Side == models.EventSidePub && slices.ContainsFunc(g, func(x models.ContractEventBinding) bool { return x.Topic == ev.Topic && ev.AppliesTo(x.ID) })
			}) {
				state := "没有发布者挂载回执"
				var diags []agentproto.ProcessDiagStatus
				if json.Unmarshal(session.ProcessDiagnostics, &diags) == nil {
					for _, d := range diags {
						if d.Status == "EVENT_MOUNTED" && d.EventTarget != nil && slices.Contains(d.EventTarget.BindingIDs[b.Topic], b.ID) {
							state = "发布者已挂载但没有匹配的入库事件"
							break
						}
						if d.Status == "EVENT_SKIPPED" && strings.HasPrefix(d.Message, b.Topic+" ") {
							state = d.Message
						}
					}
				}
				warnings = append(warnings, fmt.Sprintf("入口 %s 未捕获 %s（%s），请核实发布者后重录", formatRecordRef(targetRec, targetID, false), b.Topic, state))
			}
		}
		if len(matches) == 0 && (len(targetMeta.consumedVals) > 0 || targetMeta.incompleteQuery != 0) {
			warnings = append(warnings, fmt.Sprintf(
				"入口 %s 已消费 SCGetActionResultA (actionId) 但无匹配的启用事件绑定，重放将缺少异步结果，请将该入口方法加入契约事件绑定的 entry_operation",
				formatRecordRef(targetRec, targetID, true),
			))
		}

		orderedEvents := make([]*models.ContractEventRecord, 0, len(events))
		for ei := range events {
			if !strings.EqualFold(events[ei].Side, models.EventSideDeliver) {
				orderedEvents = append(orderedEvents, &events[ei])
			}
		}
		for ei := range events {
			ev := &events[ei]
			if strings.EqualFold(ev.Side, models.EventSideDeliver) && ev.PublisherArchProcessID > 0 && ev.SubscriberArchProcessID > 0 {
				orderedEvents = append(orderedEvents, ev)
			}
		}

		for _, ev := range orderedEvents {
			b := entryBinding(ev, bindings, *targetRec, arch)
			if b == nil || !b.Enabled {
				continue
			}
			if strings.EqualFold(ev.Side, models.EventSideDeliver) {
				if !b.IsEffectiveEnabled() || !b.InjectEnabled || !b.Stateful ||
					!strings.EqualFold(strings.TrimSpace(b.PayloadSchema), models.DefaultActionResultSchema) ||
					b.PublisherProcessID == nil || *b.PublisherProcessID != ev.PublisherArchProcessID ||
					b.SubscriberProcessID == nil || *b.SubscriberProcessID != ev.SubscriberArchProcessID {
					continue
				}
			}
			corrField := b.CorrelationField
			if corrField == "" {
				corrField = models.DefaultActionResultCorrelationField
			}
			corrOffset := models.DefaultActionResultCorrelationOffset
			if off, ok := b.CorrelationOffsetValue(); ok {
				corrOffset = off
			}
			corrVal, hasCorr := extractEventCorrelationValue(ev, corrField)

			opMatched := b.MatchesOperation(targetRec.Operation) || slices.ContainsFunc(b.EntryOperations(), func(op string) bool { return targetMeta.allOps[op] })
			service, consumed := targetMeta.consumedVals[corrVal]
			valMatched := hasCorr && consumed && (b.ControllerServiceName == "" || b.ControllerServiceName == service)

			if b.Stateful && !valMatched {
				continue
			}
			if !valMatched && !opMatched {
				continue
			}
			// 若目标匹配入口操作，但该事件属于其他 actionId（明确被别的请求消费而目标自己有不同 consumedVals 且都不等于 corrVal），避免误配
			if !valMatched && opMatched && hasCorr && len(targetMeta.consumedVals) > 0 && !consumed {
				continue
			}

			// 查找产出该 correlation 值的前置 INGRESS 记录
			var selectedPrecondID uint64
			var missingPrecondID uint64
			for _, candID := range rootOrder {
				if candID == targetID {
					break
				}
				candMeta := rootMetaMap[candID]
				if candMeta == nil || candMeta.rootRec.ProcessID != targetRec.ProcessID {
					continue
				}
				producedHit := hasCorr && slices.Contains(candMeta.producedVals[corrVal], service)
				// 兜底：同链路时间早且无其他明确生产者时，匹配 SCQueueActionA
				if !producedHit && candMeta.allOps["SCQueueActionA"] && strings.EqualFold(strings.TrimSpace(b.PayloadSchema), models.DefaultActionResultSchema) {
					producedHit = !hasCorr
				}
				if producedHit {
					if selected[candID] {
						selectedPrecondID = candID
						break
					}
					if missingPrecondID == 0 {
						missingPrecondID = candID
					}
				}
			}

			if selectedPrecondID == 0 {
				if missingPrecondID > 0 {
					missingRec := recByID[missingPrecondID]
					warnings = append(warnings, fmt.Sprintf(
						"目标请求 %s 依赖事件 %s (%s=%d)，请一并勾选前置请求 %s",
						formatRecordRef(targetRec, targetID, true), ev.Topic, corrField, corrVal, formatRecordRef(missingRec, missingPrecondID, true),
					))
				}
				continue
			}

			planKey := fmt.Sprintf("%d:%d:%d", selectedPrecondID, targetID, ev.ID)
			if b.Stateful {
				planKey = fmt.Sprintf("stateful:%d:%d", targetID, corrVal)
			}
			if seenPlanKey[planKey] {
				continue
			}
			seenPlanKey[planKey] = true

			evID := ev.ID
			var recTraceID uint64
			if ev.TraceID != "" {
				if parsed, pErr := strconv.ParseUint(ev.TraceID, 10, 64); pErr == nil {
					recTraceID = parsed
				}
			}
			sha := strings.TrimSpace(ev.PayloadSHA256)
			if sha == "" && len(ev.PayloadBytes) > 0 {
				sum := sha256.Sum256(ev.PayloadBytes)
				sha = hex.EncodeToString(sum[:])
			}

			consumerOp := defaultConsumerOperationForBinding(b)
			plans = append(plans, agentproto.EventInjectionPlan{
				TargetRecordID:      targetID,
				PreconditionItemID:  selectedPrecondID,
				EventRecordID:       &evID,
				Topic:               ev.Topic,
				PayloadSnapshot:     append([]byte(nil), ev.PayloadBytes...),
				CorrelationField:    corrField,
				CorrelationOffset:   corrOffset,
				ConsumerServiceName: service,
				ConsumerOperation:   consumerOp,
				RecordedTraceID:     recTraceID,
				IdempotencyKey:      fmt.Sprintf("suggest:%d:%d:%d", selectedPrecondID, targetID, ev.ID),
			})

			_, payloadJSON := parseEventCorrelationAndJSON(ev)
			var valPtr *int32
			if hasCorr {
				vCopy := corrVal
				valPtr = &vCopy
			}
			var bIDStr *string
			if b.ID > 0 {
				s := strconv.FormatUint(b.ID, 10)
				bIDStr = &s
			}
			items = append(items, ReplayClosureEventItemDTO{
				EventRecordID:        strconv.FormatUint(ev.ID, 10),
				OccurredAt:           ev.OccurredAt.UTC().Format(time.RFC3339Nano),
				Topic:                ev.Topic,
				Side:                 ev.Side,
				PayloadSHA256:        sha,
				CorrelationField:     corrField,
				CorrelationOffset:    corrOffset,
				CorrelationValue:     valPtr,
				PayloadJSON:          payloadJSON,
				TraceID:              ev.TraceID,
				PreconditionRecordID: strconv.FormatUint(selectedPrecondID, 10),
				TargetRecordID:       strconv.FormatUint(targetID, 10),
				Attributed:           b.ID > 0,
				BindingID:            bIDStr,
				ConsumerOperation:    consumerOp,
			})
		}
		for _, g := range groups {
			if len(events) == 0 {
				continue
			}
			b := g[0]
			left := map[int32]bool{}
			for id, service := range targetMeta.consumedVals {
				if b.ControllerServiceName == "" || b.ControllerServiceName == service {
					left[id] = true
				}
			}
			required := len(left)
			for _, p := range plans[start:] {
				if slices.ContainsFunc(g, func(x models.ContractEventBinding) bool { return x.Topic == p.Topic }) {
					_, id, _, e := models.ParseSCActionResultAvailableMsg(p.PayloadSnapshot)
					if e == nil {
						delete(left, id)
					}
				}
			}
			if required == 0 || len(left) > 0 {
				warnings = append(warnings, fmt.Sprintf("入口 %s 的 %s 缺少匹配的前置、通知或结果查询，请核实后重录", formatRecordRef(targetRec, targetID, false), b.Topic))
			}
		}
	}
	return plans, items, warnings, nil
}

// buildSequenceEventStepsAndLineages 为时序泳道融合契约事件步与 RPC<->Event 参数血缘边 (ADR-42)
func buildSequenceEventStepsAndLineages(
	db *gorm.DB,
	session *models.RecordingSession,
	sessionID uint64,
	allTrees []CallChainGroupDTO,
	targetRootID string,
	recMap map[uint64]*models.RpcRecord,
	treeRecords []models.RpcRecord,
	rootStartNs int64,
	rootEndNs int64,
	participantsMap map[string]*SequenceParticipantDTO,
	replayItems []models.ReplayItem,
) ([]SequenceStepDTO, []ParameterLineageEdgeDTO) {
	var productID uint
	if session != nil {
		productID = session.ProductID
	}
	events := loadSessionContractEvents(db, productID, sessionID)
	if len(events) == 0 {
		return nil, nil
	}
	crossReport, _ := LoadSessionCrossSideCorrelations(db, productID, sessionID, "", "")
	deliverByPubID, pairedContractDeliverIDs := indexCrossSideDeliveriesForContractPubs(crossReport)
	bindings := LoadEffectiveEventBindings(db, productID)

	targetIdx := -1
	for i := range allTrees {
		if allTrees[i].RootRecordID == targetRootID {
			targetIdx = i
			break
		}
	}
	if targetIdx < 0 {
		return nil, nil
	}
	matchedByTree := matchSessionEventsToTrees(events, bindings, pairedContractDeliverIDs, deliverByPubID, allTrees, recMap)
	targetMatches := matchedByTree[targetIdx]
	if len(targetMatches) == 0 {
		return nil, nil
	}

	producerByCorr := make(map[int32][]uint64)
	consumerByCorr := make(map[int32][]uint64)
	allOps := make(map[string]uint64) // op -> ProcessID
	pidToProcKey := make(map[uint32]string)
	archProcToKey := make(map[uint64]string)

	for _, r := range treeRecords {
		if r.Operation != "" && r.ProcessID > 0 {
			if _, exists := allOps[r.Operation]; !exists {
				allOps[r.Operation] = r.ProcessID
			}
		}
		if r.CapturedPID > 0 && r.ProcessID > 0 {
			pidToProcKey[r.CapturedPID] = fmt.Sprintf("proc:%d", r.ProcessID)
		}
		if r.DstArchProcessID != nil && *r.DstArchProcessID > 0 && r.Direction == "INGRESS" && r.ProcessID > 0 {
			archProcToKey[*r.DstArchProcessID] = fmt.Sprintf("proc:%d", r.ProcessID)
		}
		if r.SrcArchProcessID != nil && *r.SrcArchProcessID > 0 && r.Direction == "EGRESS" && r.ProcessID > 0 {
			archProcToKey[*r.SrcArchProcessID] = fmt.Sprintf("proc:%d", r.ProcessID)
		}
		reqV, rspV := extractCorrelationValuesFromJSON(r.PayloadJSON, "")
		for _, v := range rspV {
			producerByCorr[v] = append(producerByCorr[v], r.ID)
		}
		for _, v := range reqV {
			consumerByCorr[v] = append(consumerByCorr[v], r.ID)
		}
	}

	// 若存在重放条目，索引其 EventTrace
	eventTraceByEventID := make(map[uint64]*agentproto.EventTraceEntry)
	eventTraceByTopic := make(map[string]*agentproto.EventTraceEntry)
	for i := range replayItems {
		if len(replayItems[i].EventTrace) == 0 {
			continue
		}
		var entries []agentproto.EventTraceEntry
		if json.Unmarshal(replayItems[i].EventTrace, &entries) == nil {
			for ei := range entries {
				e := entries[ei]
				if e.EventRecordID > 0 {
					eventTraceByEventID[e.EventRecordID] = &e
				}
				if e.Topic != "" {
					eventTraceByTopic[e.Topic] = &e
				}
			}
		}
	}

	eventSteps := make([]SequenceStepDTO, 0, len(targetMatches))
	eventLineages := make([]ParameterLineageEdgeDTO, 0)

	for _, match := range targetMatches {
		ev := match.ev
		b := match.binding
		evDTO := match.dto
		corrField := models.DefaultActionResultCorrelationField
		if b != nil && strings.TrimSpace(b.CorrelationField) != "" {
			corrField = strings.TrimSpace(b.CorrelationField)
		}
		corrVal, hasCorr := extractEventCorrelationValue(ev, corrField)

		// 确定发布方与订阅方泳道参与者
		fromPart := ""
		if ev.PID > 0 {
			if pk, ok := pidToProcKey[ev.PID]; ok {
				fromPart = pk
			}
		}
		if fromPart == "" && b != nil && b.PublisherProcessID != nil {
			if pk, ok := archProcToKey[*b.PublisherProcessID]; ok {
				fromPart = pk
			}
		}
		if fromPart == "" {
			procLabel := strings.TrimSpace(ev.ProcessName)
			if procLabel == "" {
				procLabel = "Pub/Sub 发布端"
			}
			fromPart = fmt.Sprintf("event_pub:%s", procLabel)
			if _, exists := participantsMap[fromPart]; !exists {
				sub := fmt.Sprintf("Topic: %s", ev.Topic)
				if ev.PID > 0 {
					sub = fmt.Sprintf("PID %d", ev.PID)
				}
				participantsMap[fromPart] = &SequenceParticipantDTO{
					ParticipantKey: fromPart,
					Title:          procLabel,
					Subtitle:       sub,
					Kind:           "EVENT_BROKER",
				}
			}
		}

		toPart := ""
		if b != nil && b.SubscriberProcessID != nil {
			if pk, ok := archProcToKey[*b.SubscriberProcessID]; ok {
				toPart = pk
			}
		}
		if toPart == "" && b != nil {
			for _, op := range b.EntryOperations() {
				if pid, ok := allOps[op]; ok && pid > 0 {
					toPart = fmt.Sprintf("proc:%d", pid)
					break
				}
			}
		}
		if toPart == "" && hasCorr && len(consumerByCorr[corrVal]) > 0 {
			cID := consumerByCorr[corrVal][0]
			for _, tr := range treeRecords {
				if tr.ID == cID && tr.ProcessID > 0 {
					toPart = fmt.Sprintf("proc:%d", tr.ProcessID)
					break
				}
			}
		}
		if toPart == "" {
			toPart = "broker:pubsub"
			if _, exists := participantsMap[toPart]; !exists {
				participantsMap[toPart] = &SequenceParticipantDTO{
					ParticipantKey: toPart,
					Title:          "Dophi Pub/Sub Broker",
					Subtitle:       ev.Topic,
					Kind:           "EVENT_BROKER",
				}
			}
		}

		offsetUs := (ev.OccurredAt.UnixNano() - rootStartNs) / 1000
		if offsetUs < 0 {
			offsetUs = 0
		}

		var replayOverlay *SequenceReplayOverlayDTO
		tr := eventTraceByEventID[ev.ID]
		if tr == nil {
			tr = eventTraceByTopic[ev.Topic]
		}
		if tr != nil {
			status := "PASS"
			if tr.Status == agentproto.EventTraceStatusInjectedNotConsumed || tr.Status == agentproto.EventTraceStatusInjectFailed {
				status = "FAILED"
			} else if tr.Status == agentproto.EventTraceStatusInjectDisabled {
				status = "TIMEOUT"
			}
			summary := fmt.Sprintf("事件 %s (%d 次)", tr.Status, tr.Attempts)
			if tr.ErrorMessage != "" {
				summary = tr.ErrorMessage
			}
			replayOverlay = &SequenceReplayOverlayDTO{
				Status:  status,
				Summary: summary,
			}
		}

		if evDTO.RelativeOffsetUs == nil {
			populateEventWindowMeta(&evDTO, ev.OccurredAt.UnixNano(), rootStartNs, rootEndNs, evDTO.LinkReason)
		}
		eventNodeID := "event:" + evDTO.ID
		eventSteps = append(eventSteps, SequenceStepDTO{
			StepKind: "CONTRACT_EVENT",
			Record: RpcRecordSummary{
				ID:           eventNodeID,
				SessionID:    strconv.FormatUint(sessionID, 10),
				Direction:    "EGRESS",
				ExchangeType: "ONEWAY",
				ServiceName:  ev.Topic,
				Operation:    ev.Topic,
				StatusCode:   "0",
				TraceID:      ev.TraceID,
				SpanID:       ev.SpanID,
				FatherSpanID: ev.FatherSpanID,
				ProcessName:  ev.ProcessName,
			},
			Event:           &evDTO,
			FromParticipant: fromPart,
			ToParticipant:   toPart,
			SiblingRelation: SiblingParallel,
			OffsetUs:        offsetUs,
			DurationUs:      0,
			ReplayOverlay:   replayOverlay,
		})

		if hasCorr {
			valStr := strconv.FormatInt(int64(corrVal), 10)
			for _, prodID := range producerByCorr[corrVal] {
				eventLineages = append(eventLineages, ParameterLineageEdgeDTO{
					FromRecordID:  strconv.FormatUint(prodID, 10),
					FromSide:      "RSP",
					FromFieldPath: corrField,
					ToRecordID:    eventNodeID,
					ToSide:        "EVENT",
					ToFieldPath:   corrField,
					SampleValue:   valStr,
				})
			}
			for _, consID := range consumerByCorr[corrVal] {
				eventLineages = append(eventLineages, ParameterLineageEdgeDTO{
					FromRecordID:  eventNodeID,
					FromSide:      "EVENT",
					FromFieldPath: corrField,
					ToRecordID:    strconv.FormatUint(consID, 10),
					ToSide:        "REQ",
					ToFieldPath:   corrField,
					SampleValue:   valStr,
				})
			}
		}
	}

	return eventSteps, eventLineages
}

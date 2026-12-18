package callgraph

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"code-contract/models"
	"code-contract/pkg/agentproto"
	"gorm.io/gorm"
)

// BuildReplayClosurePreview 构建单根调用的重放闭包预览与前置依赖分析
func BuildReplayClosurePreview(
	db *gorm.DB,
	sessionID uint64,
	ingressRecordID uint64,
) (*ReplayClosurePreviewDTO, error) {
	if db == nil {
		return nil, errors.New("数据库未就绪")
	}

	// 1. 加载目标 INGRESS 记录
	var inRec models.RpcRecord
	if err := db.Where("id = ? AND session_id = ?", ingressRecordID, sessionID).First(&inRec).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errors.New("目标RPC 记录不存在")
		}
		return nil, fmt.Errorf("查询RPC 记录失败: %w", err)
	}

	if inRec.Direction != "INGRESS" {
		return nil, errors.New("400 Bad Request: 仅 INGRESS 入口记录支持调用链闭包重放")
	}

	// 2. 加载同会话的全部记录 (轻量投影)
	var sessionRecords []models.RpcRecord
	if err := db.Model(&models.RpcRecord{}).
		Omit("raw_req_packet", "raw_rsp_packet").
		Where("session_id = ?", sessionID).
		Order(models.ReplayCaptureOrder).
		Find(&sessionRecords).Error; err != nil {
		return nil, fmt.Errorf("查询会话记录失败: %w", err)
	}

	// 加载 session 快照
	var session models.RecordingSession
	if err := db.Where("id = ?", sessionID).First(&session).Error; err != nil {
		return nil, err
	}

	hydratedList := HydrateRecords(db, &session, []models.RpcRecord{inRec})
	ingressSummary := hydratedList[0]

	// 3. 构建调用树以找出当前 INGRESS 节点的全部下游子孙 EGRESS 记录
	trees := BuildCallChains(db, sessionRecords, &session, nil)

	var targetNode *CallChainNodeDTO
	for i := range trees {
		if trees[i].RootRecordID == strconv.FormatUint(inRec.ID, 10) {
			targetNode = &trees[i].Root
			break
		}
		// 递归搜索子树
		if found := findNodeByID(&trees[i].Root, inRec.ID); found != nil {
			targetNode = found
			break
		}
	}

	// 收集该节点下的全部 EGRESS 子孙
	var descendantEgressIDs []uint64
	if targetNode != nil {
		collectDescendantEgress(targetNode, &descendantEgressIDs)
	}

	// 查询子孙记录的完整字段（包括 raw_req_packet / raw_rsp_packet 状态）
	var scopedMocks []ReplayClosureMockItemDTO
	if len(descendantEgressIDs) > 0 {
		var egressRecords []models.RpcRecord
		if err := db.Where("session_id=? AND id IN ?", sessionID, descendantEgressIDs).Order(models.ReplayCaptureOrder).Find(&egressRecords).Error; err != nil {
			return nil, err
		}
		for _, eg := range egressRecords {
			usable := !eg.IsTruncated && eg.ExchangeType != "REQ_ONLY" && len(eg.RawReqPacket) > 0 && len(eg.RawRspPacket) > 0
			warning := ""
			if !usable {
				warning = "出站请求或应答缺失或被截断，无法作为完整 Mock"
			}
			scopedMocks = append(scopedMocks, ReplayClosureMockItemDTO{
				RecordID:       strconv.FormatUint(eg.ID, 10),
				SeqNo:          eg.SeqNo,
				ServiceName:    eg.ServiceName,
				Operation:      eg.Operation,
				ExchangeType:   eg.ExchangeType,
				StatusCode:     eg.StatusCode.String(),
				LinkConfidence: ConfidenceDOTRExact,
				UsableAsMock:   usable,
				Warning:        warning,
			})
		}
	}

	// 4. 分析前置状态依赖链:
	// 当前 INGRESS 消费了哪些实体? 查找会话内较早的 PRODUCER
	_, consumedEntities := ExtractEntitiesFromMeta(inRec.HeadersJSON)
	if len(consumedEntities) == 0 && len(inRec.PayloadJSON) > 0 {
		var payload struct {
			Req map[string]interface{} `json:"req"`
		}
		if err := json.Unmarshal(inRec.PayloadJSON, &payload); err == nil && payload.Req != nil {
			for k, v := range payload.Req {
				if isEntityKeyCandidate(k) {
					consumedEntities = append(consumedEntities, fmt.Sprintf("%s=%v", k, v))
				}
			}
		}
	}

	var prereqs []ReplayClosurePrerequisiteDTO
	recommendedIDs := make([]string, 0)
	position := make(map[string]int, len(sessionRecords))
	for i, r := range sessionRecords {
		position[strconv.FormatUint(r.ID, 10)] = i
	}
	beforeTarget := func(id uint64) bool {
		return position[strconv.FormatUint(id, 10)] < position[strconv.FormatUint(inRec.ID, 10)]
	}
	seenPrereqID := make(map[uint64]bool)

	if len(consumedEntities) > 0 {
		for _, ce := range consumedEntities {
			parts := strings.SplitN(ce, "=", 2)
			if len(parts) != 2 {
				continue
			}
			fn, fv := parts[0], parts[1]
			if noiseEntityFields[strings.ToLower(fn)] {
				continue
			}

			// 在较早记录中查找 PRODUCER
			for _, prev := range sessionRecords {
				if !beforeTarget(prev.ID) || prev.Direction != "INGRESS" {
					continue
				}
				prod, _ := ExtractEntitiesFromMeta(prev.HeadersJSON)
				isProd := false
				for _, p := range prod {
					if p == ce {
						isProd = true
						break
					}
				}
				if !isProd && len(prev.PayloadJSON) > 0 {
					var pld struct {
						Rsp map[string]interface{} `json:"rsp"`
					}
					if err := json.Unmarshal(prev.PayloadJSON, &pld); err == nil && pld.Rsp != nil {
						if fmt.Sprintf("%v", pld.Rsp[fn]) == fv {
							isProd = true
						}
					}
				}

				if isProd && !seenPrereqID[prev.ID] {
					seenPrereqID[prev.ID] = true
					prereqs = append(prereqs, ReplayClosurePrerequisiteDTO{
						RecordID:        strconv.FormatUint(prev.ID, 10),
						SeqNo:           prev.SeqNo,
						ServiceName:     prev.ServiceName,
						Operation:       prev.Operation,
						SharedEntityKey: ce,
						Role:            "PRODUCER",
					})

				}
			}
		}
	}

	// 4.5 契约事件关联前置分析 (ADR-42): 若当前入口消费了同会话契约事件的 actionId，补充产出该 actionId 的前置 INGRESS
	sessionEvents := loadSessionContractEvents(db, session.ProductID, sessionID)
	var suggestedEventPlans []agentproto.EventInjectionPlan
	var relatedContractEvents []ReplayClosureEventItemDTO
	var statefulTopics []string
	{
		ver, arch, err := session.EventScope(db, inRec)
		if err != nil {
			return nil, err
		}
		eventBindings, err := models.EffectiveEventBindings(db, session.ProductID, ver)
		if err != nil {
			return nil, err
		}
		for _, b := range eventBindings {
			if b.Stateful && b.MatchesEntry(inRec, arch) {
				statefulTopics = append(statefulTopics, b.Topic)
			}
		}
		targetCorrVals := make(map[int32]bool)
		var targetNodeIDs []uint64
		if targetNode != nil {
			collectTreeNodeIDs(targetNode, &targetNodeIDs)
		} else {
			targetNodeIDs = []uint64{inRec.ID}
		}
		recByID := make(map[uint64]*models.RpcRecord, len(sessionRecords))
		for i := range sessionRecords {
			recByID[sessionRecords[i].ID] = &sessionRecords[i]
		}
		for _, tid := range targetNodeIDs {
			if tr := recByID[tid]; tr != nil {
				reqV, _ := extractCorrelationValuesFromJSON(tr.PayloadJSON, "")
				for _, v := range reqV {
					targetCorrVals[v] = true
				}
			}
		}

		// 查找与当前节点相关的事件及其关联值
		matchedCorrVals := make(map[int32]string) // val -> topic
		for ei := range sessionEvents {
			ev := &sessionEvents[ei]
			if strings.EqualFold(ev.Side, models.EventSideDeliver) {
				continue
			}
			b := entryBinding(ev, eventBindings, inRec, arch)
			if b == nil || !b.Enabled {
				continue
			}
			corrField := b.CorrelationField
			val, hasVal := extractEventCorrelationValue(ev, corrField)
			if !hasVal {
				continue
			}
			opMatch := b.EntryOperation != "" && strings.EqualFold(inRec.Operation, b.EntryOperation)
			if targetCorrVals[val] || (opMatch && len(targetCorrVals) == 0) {
				matchedCorrVals[val] = ev.Topic
			}
		}

		if len(matchedCorrVals) > 0 {
			for i := range trees {
				rootID, pErr := strconv.ParseUint(trees[i].RootRecordID, 10, 64)
				if pErr != nil || rootID == 0 || rootID == inRec.ID || seenPrereqID[rootID] {
					continue
				}
				rootRec := recByID[rootID]
				if rootRec == nil || rootRec.ProcessID != inRec.ProcessID || rootRec.Direction != "INGRESS" || !beforeTarget(rootRec.ID) {
					continue
				}
				var rootNodeIDs []uint64
				collectTreeNodeIDs(&trees[i].Root, &rootNodeIDs)
				matchedKey := ""
				for _, nid := range rootNodeIDs {
					nr := recByID[nid]
					if nr == nil {
						continue
					}
					_, rspV := extractCorrelationValuesFromJSON(nr.PayloadJSON, "")
					for _, v := range rspV {
						if topic, ok := matchedCorrVals[v]; ok {
							matchedKey = fmt.Sprintf("%s:%s=%d", topic, models.DefaultActionResultCorrelationField, v)
							break
						}
					}
					if matchedKey != "" {
						break
					}
				}
				if matchedKey != "" {
					seenPrereqID[rootID] = true
					prereqs = append(prereqs, ReplayClosurePrerequisiteDTO{
						RecordID:        strconv.FormatUint(rootRec.ID, 10),
						SeqNo:           rootRec.SeqNo,
						ServiceName:     rootRec.ServiceName,
						Operation:       rootRec.Operation,
						SharedEntityKey: matchedKey,
						Role:            "PRODUCER",
					})

				}
			}
		}
	}

	sort.Slice(prereqs, func(i, j int) bool { return position[prereqs[i].RecordID] < position[prereqs[j].RecordID] })
	for _, pre := range prereqs {
		recommendedIDs = append(recommendedIDs, pre.RecordID)
	}
	recommendedIDs = append(recommendedIDs, strconv.FormatUint(inRec.ID, 10))

	var eventWarnings []string
	{
		recUintIDs := make([]uint64, 0, len(recommendedIDs))
		for _, idStr := range recommendedIDs {
			if id, pErr := strconv.ParseUint(idStr, 10, 64); pErr == nil && id > 0 {
				recUintIDs = append(recUintIDs, id)
			}
		}
		if plans, evItems, warns, sErr := SuggestEventInjectionPlans(db, session.ProductID, sessionID, recUintIDs); sErr != nil {
			return nil, sErr
		} else {
			eventWarnings = warns
			suggestedEventPlans = plans
			relatedContractEvents = evItems
		}
	}

	if scopedMocks == nil {
		scopedMocks = []ReplayClosureMockItemDTO{}
	}
	if prereqs == nil {
		prereqs = []ReplayClosurePrerequisiteDTO{}
	}

	var noiseWarnings []string
	if len(session.FilteredNoiseSummary) > 0 {
		var entries []agentproto.FilteredNoiseEntry
		if err := json.Unmarshal(session.FilteredNoiseSummary, &entries); err == nil {
			for _, e := range entries {
				if strings.EqualFold(e.Direction, "EGRESS") && !strings.EqualFold(e.ReqType, "ONEWAY") {
					opLabel := e.Operation
					if opLabel == "" {
						opLabel = "*"
					}
					noiseWarnings = append(noiseWarnings, fmt.Sprintf(
						"所属录制批次在源头噪音过滤期间丢弃了 %d 帧同步出站调用 %s:%s，闭包中将缺失该依赖 Mock（若被调用将触发 MOCK_MISS）",
						e.Count, e.ServiceName, opLabel,
					))
				}
			}
		}
	}

	return &ReplayClosurePreviewDTO{
		IngressRecord:        ingressSummary,
		ScopedEgressMocks:    scopedMocks,
		PrerequisiteChain:    prereqs,
		RecommendedRecordIDs: recommendedIDs,
		NoiseFilterWarnings:  noiseWarnings,
		EventWarnings:        eventWarnings, StatefulTopics: statefulTopics,
		EventInjectionPlans:   suggestedEventPlans,
		RelatedContractEvents: relatedContractEvents,
	}, nil
}

func findNodeByID(node *CallChainNodeDTO, id uint64) *CallChainNodeDTO {
	idStr := strconv.FormatUint(id, 10)
	if node.Record.ID == idStr {
		return node
	}
	for i := range node.Children {
		if found := findNodeByID(&node.Children[i], id); found != nil {
			return found
		}
	}
	return nil
}

func collectDescendantEgress(node *CallChainNodeDTO, out *[]uint64) {
	for i := range node.Children {
		child := &node.Children[i]
		if child.Record.Direction == "EGRESS" {
			cid, _ := strconv.ParseUint(child.Record.ID, 10, 64)
			if cid > 0 {
				*out = append(*out, cid)
			}
		}
		collectDescendantEgress(child, out)
	}
}

// BuildScopedMockRules 组装用于 Agent 下发的 MockRuleDownstream
func BuildScopedMockRules(egressRecords []models.RpcRecord) []agentproto.MockRuleDownstream {
	return BuildScopedMockRulesWithDstTags(egressRecords, nil)
}

// BuildScopedMockRulesWithDstTags 组装用于 Agent 下发的 MockRuleDownstream 并注入 DstTag 隔离标识
func BuildScopedMockRulesWithDstTags(egressRecords []models.RpcRecord, modArchCodes map[uint64]string) []agentproto.MockRuleDownstream {
	var rules []agentproto.MockRuleDownstream
	for _, eg := range egressRecords {
		if len(eg.RawReqPacket) == 0 {
			continue
		}
		var rspPackets [][]byte
		if len(eg.RawRspPacket) > 0 {
			rspPackets = append(rspPackets, eg.RawRspPacket)
		}
		dstTag := ""
		if eg.DstModuleID != nil && modArchCodes != nil {
			dstTag = modArchCodes[*eg.DstModuleID]
		}
		rules = append(rules, agentproto.MockRuleDownstream{
			DstTag:     dstTag,
			ReqPacket:  eg.RawReqPacket,
			RspPackets: rspPackets,
		})
	}
	return rules
}

// ScopeEgress 限定源进程和调用链。有明确 Trace 时不借用相邻请求的结果。
func ScopeEgress(r models.RpcRecord, egress []models.RpcRecord) []models.RpcRecord {
	var out []models.RpcRecord
	end := r.ReqCapturedAtNs + 500_000_000
	if r.RspCapturedAtNs != nil {
		end = *r.RspCapturedAtNs + 10_000_000
	}
	for _, eg := range egress {
		if eg.ProcessID != r.ProcessID {
			continue
		}
		if r.TraceID != "" && r.TraceID != "0" && eg.TraceID != "" && eg.TraceID != "0" {
			if eg.TraceID == r.TraceID {
				out = append(out, eg)
			}
			continue
		}
		if eg.ReqCapturedAtNs >= r.ReqCapturedAtNs && eg.ReqCapturedAtNs <= end {
			out = append(out, eg)
		}
	}
	return out
}

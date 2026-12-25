package callgraph

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"

	"code-contract/models"
	"code-contract/pkg/agentproto"
	"gorm.io/gorm"
)

// SequenceOptions 时序泳道降噪选项
type SequenceOptions struct {
	HideNoise    bool
	NoiseMatcher *agentproto.NoiseMatcher
}

// BuildCallChainSequence 构建单条调用链的时序泳道响应 DTO（向后兼容旧签名）
func BuildCallChainSequence(
	db *gorm.DB,
	sessionID uint64,
	rootRecordID uint64,
	replayTaskID uint64,
) (*CallChainSequenceDTO, error) {
	return BuildCallChainSequenceWithOptions(db, sessionID, rootRecordID, replayTaskID, SequenceOptions{})
}

// BuildCallChainSequenceWithOptions 构建单条调用链时序泳道 DTO（支持隐藏非异常噪音服务及泳道裁剪）
func BuildCallChainSequenceWithOptions(
	db *gorm.DB,
	sessionID uint64,
	rootRecordID uint64,
	replayTaskID uint64,
	opts SequenceOptions,
) (*CallChainSequenceDTO, error) {
	// 1. 加载批次全部记录
	var records []models.RpcRecord
	query := db.Model(&models.RpcRecord{}).Where("session_id = ?", sessionID).Order("req_captured_at_ns ASC, seq_no ASC, id ASC")
	if err := query.Find(&records).Error; err != nil {
		return nil, fmt.Errorf("查询会话记录失败: %w", err)
	}

	var session models.RecordingSession
	_ = db.Where("id = ?", sessionID).First(&session).Error

	// 2. 建树并找到指定根调用
	trees := BuildCallChains(db, records, &session, nil)
	var rootGroup *CallChainGroupDTO
	for i := range trees {
		if trees[i].RootRecordID == strconv.FormatUint(rootRecordID, 10) {
			rootGroup = &trees[i]
			break
		}
	}
	if rootGroup == nil {
		return nil, fmt.Errorf("未找到根记录 ID=%d 对应的调用树", rootRecordID)
	}

	hiddenNoiseSteps := 0
	annotateNoiseFlags(&rootGroup.Root, opts.NoiseMatcher)
	if opts.HideNoise {
		hiddenNoiseSteps = foldNoiseChildren(&rootGroup.Root, false)
	}

	// 3. 收集该调用树中包含的全部记录
	recMap := make(map[uint64]*models.RpcRecord)
	for i := range records {
		recMap[records[i].ID] = &records[i]
	}

	var treeRecords []models.RpcRecord
	var collectNodes func(n *CallChainNodeDTO)
	collectNodes = func(n *CallChainNodeDTO) {
		id, _ := strconv.ParseUint(n.Record.ID, 10, 64)
		if r, ok := recMap[id]; ok {
			treeRecords = append(treeRecords, *r)
		}
		if n.StitchedIngressRecord != nil {
			sid, _ := strconv.ParseUint(n.StitchedIngressRecord.ID, 10, 64)
			if sr, ok := recMap[sid]; ok {
				treeRecords = append(treeRecords, *sr)
			}
		}
		for i := range n.Children {
			collectNodes(&n.Children[i])
		}
	}
	collectNodes(&rootGroup.Root)

	// 4. 分析参与者
	participantsMap := make(map[string]*SequenceParticipantDTO)
	callerTitle := "外部调用方"
	if rootGroup.Root.Record.PeerProcName != "" {
		callerTitle = rootGroup.Root.Record.PeerProcName
	}
	callerKey := "caller:client"
	participantsMap[callerKey] = &SequenceParticipantDTO{
		ParticipantKey: callerKey,
		Title:          callerTitle,
		Subtitle:       rootGroup.Root.Record.SrcAddr,
		Kind:           "EXTERNAL_CALLER",
	}

	procSubtitleFromIngress := make(map[string]bool)
	for _, r := range treeRecords {
		pKey := fmt.Sprintf("proc:%d", r.ProcessID)
		if existing, exists := participantsMap[pKey]; !exists {
			title := fmt.Sprintf("进程 #%d", r.ProcessID)
			if r.ProcessID > 0 {
				var proc models.Process
				if err := db.Select("id", "arch_process_id").Where("id = ?", r.ProcessID).First(&proc).Error; err == nil && proc.ArchProcessID > 0 {
					var ap models.ArchProcess
					if err := db.Select("id", "name").Where("id = ?", proc.ArchProcessID).First(&ap).Error; err == nil && ap.Name != "" {
						title = ap.Name
					}
				}
			}
			sub, fromIngress := resolveMonitoredProcessSubtitle("", false, r)
			procSubtitleFromIngress[pKey] = fromIngress
			participantsMap[pKey] = &SequenceParticipantDTO{
				ParticipantKey: pKey,
				Title:          title,
				Subtitle:       sub,
				Kind:           "MONITORED_PROCESS",
			}
		} else {
			sub, fromIngress := resolveMonitoredProcessSubtitle(existing.Subtitle, procSubtitleFromIngress[pKey], r)
			existing.Subtitle = sub
			procSubtitleFromIngress[pKey] = fromIngress
		}
	}

	// 5. 加载可选的重放任务结果覆盖
	replayItemMap := make(map[uint64]*models.ReplayItem)
	var replayItems []models.ReplayItem
	if replayTaskID > 0 {
		if err := db.Where("task_id = ?", replayTaskID).Find(&replayItems).Error; err == nil {
			for i := range replayItems {
				if replayItems[i].RecordID != nil {
					replayItemMap[*replayItems[i].RecordID] = &replayItems[i]
				}
			}
		}
	}

	// 6. 生成泳道步骤（RPC 严格保持 DOTR DFS 因果序）
	var steps []SequenceStepDTO
	var rpcCapturedAtNs []int64
	stepIdx := 1
	rootStartNs, rootEndNs := computeTimeSpan(&rootGroup.Root, recMap)

	var walkTree func(n *CallChainNodeDTO, parentParticipant string)
	walkTree = func(n *CallChainNodeDTO, parentParticipant string) {
		id, _ := strconv.ParseUint(n.Record.ID, 10, 64)
		rec := recMap[id]

		fromPart := parentParticipant
		toPart := fmt.Sprintf("proc:%d", rec.ProcessID)
		if rec.Direction == "EGRESS" {
			fromPart = fmt.Sprintf("proc:%d", rec.ProcessID)
			if n.StitchedIngressRecord != nil {
				sid, _ := strconv.ParseUint(n.StitchedIngressRecord.ID, 10, 64)
				srec := recMap[sid]
				toPart = fmt.Sprintf("proc:%d", srec.ProcessID)
			} else {
				toPart = fmt.Sprintf("downstream:%s", rec.ServiceName)
				if _, exists := participantsMap[toPart]; !exists {
					participantsMap[toPart] = &SequenceParticipantDTO{
						ParticipantKey: toPart,
						Title:          rec.ServiceName,
						Subtitle:       rec.DstAddr,
						Kind:           "EXTERNAL_DOWNSTREAM",
					}
				}
			}
		}

		offsetUs := (rec.ReqCapturedAtNs - rootStartNs) / 1000
		if offsetUs < 0 {
			offsetUs = 0
		}
		durationUs := int64(0)
		if rec.LatencyUs != nil {
			durationUs = *rec.LatencyUs
		}

		// 阶段耗时
		var stageTiming *SequenceStageTimingDTO
		if len(rec.HeadersJSON) > 0 {
			var hw struct {
				Timing *struct {
					NetworkAndFramingUs *int64 `json:"network_and_framing_us"`
					QueueWaitUs         *int64 `json:"queue_wait_us"`
					ServerExecUs        *int64 `json:"server_exec_us"`
				} `json:"timing"`
			}
			if err := json.Unmarshal(rec.HeadersJSON, &hw); err == nil && hw.Timing != nil {
				stageTiming = &SequenceStageTimingDTO{
					NetworkAndFramingUs: hw.Timing.NetworkAndFramingUs,
					QueueWaitUs:         hw.Timing.QueueWaitUs,
					ServerExecUs:        hw.Timing.ServerExecUs,
				}
			}
		}

		// 重放叠加
		var replayOverlay *SequenceReplayOverlayDTO
		if ri, ok := replayItemMap[rec.ID]; ok {
			diffCnt := 0
			if len(ri.FieldDiffs) > 0 {
				var diffList []interface{}
				if err := json.Unmarshal(ri.FieldDiffs, &diffList); err == nil {
					diffCnt = len(diffList)
				}
			}
			summary := ri.ErrorMessage
			if summary == "" && diffCnt > 0 {
				summary = fmt.Sprintf("%d 处字段差异", diffCnt)
			}
			replayOverlay = &SequenceReplayOverlayDTO{
				Status:    ri.ResultStatus,
				DiffCount: &diffCnt,
				Summary:   summary,
			}
		}

		step := SequenceStepDTO{
			StepIndex:             stepIdx,
			Record:                n.Record,
			StitchedIngressRecord: n.StitchedIngressRecord,
			FromParticipant:       fromPart,
			ToParticipant:         toPart,
			SiblingRelation:       n.SiblingRelation,
			OffsetUs:              offsetUs,
			DurationUs:            durationUs,
			StageTiming:           stageTiming,
			ReplayOverlay:         replayOverlay,
		}
		steps = append(steps, step)
		rpcCapturedAtNs = append(rpcCapturedAtNs, rec.ReqCapturedAtNs)
		stepIdx++

		for i := range n.Children {
			walkTree(&n.Children[i], toPart)
		}
	}

	walkTree(&rootGroup.Root, callerKey)

	// 6.5 融合契约事件异步步骤与参数血缘 (ADR-42)：RPC 保 DFS 因果序，事件按发生时刻插入
	eventSteps, eventLineages := buildSequenceEventStepsAndLineages(
		db,
		&session,
		sessionID,
		trees,
		rootGroup.RootRecordID,
		recMap,
		treeRecords,
		rootStartNs,
		rootEndNs,
		participantsMap,
		replayItems,
	)
	if len(eventSteps) > 0 {
		steps = mergeEventStepsIntoSequence(steps, rpcCapturedAtNs, eventSteps)
	}

	// 7. 构建每步唯一的规范记录列表并计算血缘边与实体链
	stepRecords := extractSequenceStepRecords(steps, recMap)
	lineages := ExtractParameterLineage(stepRecords)
	if len(eventLineages) > 0 {
		lineages = append(lineages, eventLineages...)
	}
	entityChains := BuildEntityChains(treeRecords)

	// 过滤幽灵参与者并按调用拓扑尽量从左到右排序
	participants := orderSequenceParticipants(participantsMap, steps)

	if lineages == nil {
		lineages = []ParameterLineageEdgeDTO{}
	}
	if entityChains == nil {
		entityChains = []EntityLifecycleChainDTO{}
	}
	if steps == nil {
		steps = []SequenceStepDTO{}
	}

	return &CallChainSequenceDTO{
		RootRecordID:         rootGroup.RootRecordID,
		TraceID:              rootGroup.TraceID,
		TotalDurationUs:      rootGroup.TotalDurationUs,
		HiddenNoiseStepCount: hiddenNoiseSteps,
		EventStepCount:       len(eventSteps),
		Participants:         participants,
		Steps:                steps,
		ParameterLineages:    lineages,
		EntityChains:         entityChains,
	}, nil
}

// mergeEventStepsIntoSequence 保持 RPC 步骤 DFS 因果序不变，按发生时刻将契约事件插入对应槽位并重编号
func mergeEventStepsIntoSequence(
	rpcSteps []SequenceStepDTO,
	rpcCapturedAtNs []int64,
	eventSteps []SequenceStepDTO,
) []SequenceStepDTO {
	if len(eventSteps) == 0 {
		return rpcSteps
	}
	sortedEvents := make([]SequenceStepDTO, len(eventSteps))
	copy(sortedEvents, eventSteps)
	sort.SliceStable(sortedEvents, func(i, j int) bool {
		var nsI, nsJ int64
		if sortedEvents[i].Event != nil {
			nsI = sortedEvents[i].Event.OccurredAtNs
		}
		if sortedEvents[j].Event != nil {
			nsJ = sortedEvents[j].Event.OccurredAtNs
		}
		if nsI != nsJ && nsI > 0 && nsJ > 0 {
			return nsI < nsJ
		}
		return sortedEvents[i].OffsetUs < sortedEvents[j].OffsetUs
	})

	buckets := make([][]SequenceStepDTO, len(rpcSteps)+1)
	for _, es := range sortedEvents {
		var evNs int64
		if es.Event != nil {
			evNs = es.Event.OccurredAtNs
		}
		pos := -1
		if evNs > 0 {
			for i := 0; i < len(rpcCapturedAtNs); i++ {
				if rpcCapturedAtNs[i] <= evNs {
					pos = i
				}
			}
		}
		buckets[pos+1] = append(buckets[pos+1], es)
	}

	merged := make([]SequenceStepDTO, 0, len(rpcSteps)+len(sortedEvents))
	merged = append(merged, buckets[0]...)
	for i := range rpcSteps {
		merged = append(merged, rpcSteps[i])
		merged = append(merged, buckets[i+1]...)
	}
	for i := range merged {
		merged[i].StepIndex = i + 1
	}
	return merged
}

// extractSequenceStepRecords 按泳道步骤提取每步唯一的规范记录（避免跨跳缝合 EGRESS+INGRESS 双记录导致自环或重复血缘边）
func extractSequenceStepRecords(steps []SequenceStepDTO, recMap map[uint64]*models.RpcRecord) []models.RpcRecord {
	stepRecords := make([]models.RpcRecord, 0, len(steps))
	seenStepRecID := make(map[uint64]bool, len(steps))
	for _, s := range steps {
		var chosen *models.RpcRecord
		if rid, err := strconv.ParseUint(s.Record.ID, 10, 64); err == nil {
			if rec, ok := recMap[rid]; ok {
				chosen = rec
			}
		}
		if (chosen == nil || len(chosen.PayloadJSON) == 0) && s.StitchedIngressRecord != nil {
			if sid, sErr := strconv.ParseUint(s.StitchedIngressRecord.ID, 10, 64); sErr == nil {
				if sRec, ok := recMap[sid]; ok && len(sRec.PayloadJSON) > 0 {
					chosen = sRec
				}
			}
		}
		if chosen != nil && !seenStepRecID[chosen.ID] {
			seenStepRecID[chosen.ID] = true
			stepRecords = append(stepRecords, *chosen)
		}
	}
	return stepRecords
}

// resolveMonitoredProcessSubtitle 根据调用方向解析被观测进程自身地址，优先保留 INGRESS 的 DstAddr（监听地址）
func resolveMonitoredProcessSubtitle(existing string, existingFromIngress bool, rec models.RpcRecord) (string, bool) {
	if rec.Direction == "INGRESS" {
		if rec.DstAddr != "" {
			return rec.DstAddr, true
		}
		return existing, existingFromIngress
	}
	if existingFromIngress && existing != "" {
		return existing, true
	}
	candidate := rec.SrcAddr
	if candidate == "" {
		candidate = rec.DstAddr
	}
	if existing == "" && candidate != "" {
		return candidate, false
	}
	return existing, existingFromIngress
}

// orderSequenceParticipants 过滤未在步骤中出现的参与者，并结合 Kahn 拓扑排序与 Eades-Lin-Smyth 破环启发式，
// 使调用方尽量处于被调用方左侧（无环 DAG 100% 零逆向箭头，有环时最小化逆向边权重）。
func orderSequenceParticipants(
	participantsMap map[string]*SequenceParticipantDTO,
	steps []SequenceStepDTO,
) []SequenceParticipantDTO {
	if len(steps) == 0 || len(participantsMap) == 0 {
		return []SequenceParticipantDTO{}
	}

	activeSet := make(map[string]bool)
	firstSeen := make(map[string]int)
	seenCounter := 0
	recordSeen := func(key string) {
		if key == "" {
			return
		}
		if _, ok := participantsMap[key]; !ok {
			return
		}
		if !activeSet[key] {
			activeSet[key] = true
			firstSeen[key] = seenCounter
			seenCounter++
		}
	}

	for _, s := range steps {
		recordSeen(s.FromParticipant)
		recordSeen(s.ToParticipant)
	}
	if len(activeSet) == 0 {
		return []SequenceParticipantDTO{}
	}

	keys := make([]string, 0, len(activeSet))
	for k := range activeSet {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	edgeWeight := make(map[string]map[string]int)
	remInWeight := make(map[string]int, len(activeSet))
	remOutWeight := make(map[string]int, len(activeSet))
	for _, s := range steps {
		u := s.FromParticipant
		v := s.ToParticipant
		if u == "" || v == "" || u == v || !activeSet[u] || !activeSet[v] {
			continue
		}
		if edgeWeight[u] == nil {
			edgeWeight[u] = make(map[string]int)
		}
		edgeWeight[u][v]++
		remOutWeight[u]++
		remInWeight[v]++
	}

	placed := make(map[string]bool, len(activeSet))
	orderedKeys := make([]string, 0, len(activeSet))

	for len(orderedKeys) < len(keys) {
		chosen := ""
		// 1. 优先挑选入度为 0 且首次出现最早的节点
		for _, k := range keys {
			if placed[k] || remInWeight[k] != 0 {
				continue
			}
			if chosen == "" || firstSeen[k] < firstSeen[chosen] || (firstSeen[k] == firstSeen[chosen] && k < chosen) {
				chosen = k
			}
		}

		// 2. 存在环路时，按 Eades-Lin-Smyth 选择 (remOut - remIn) 最大的节点破环
		if chosen == "" {
			for _, k := range keys {
				if placed[k] {
					continue
				}
				if chosen == "" {
					chosen = k
					continue
				}
				diffK := remOutWeight[k] - remInWeight[k]
				diffC := remOutWeight[chosen] - remInWeight[chosen]
				if diffK != diffC {
					if diffK > diffC {
						chosen = k
					}
					continue
				}
				if remOutWeight[k] != remOutWeight[chosen] {
					if remOutWeight[k] > remOutWeight[chosen] {
						chosen = k
					}
					continue
				}
				if firstSeen[k] != firstSeen[chosen] {
					if firstSeen[k] < firstSeen[chosen] {
						chosen = k
					}
					continue
				}
				if k < chosen {
					chosen = k
				}
			}
		}

		placed[chosen] = true
		orderedKeys = append(orderedKeys, chosen)

		for v, w := range edgeWeight[chosen] {
			if !placed[v] {
				remInWeight[v] -= w
			}
		}
		for _, u := range keys {
			if !placed[u] {
				if w := edgeWeight[u][chosen]; w > 0 {
					remOutWeight[u] -= w
				}
			}
		}
	}

	calcBackwardWeight := func(order []string) int {
		pos := make(map[string]int, len(order))
		for idx, k := range order {
			pos[k] = idx
		}
		bw := 0
		for u, targets := range edgeWeight {
			pu := pos[u]
			for v, w := range targets {
				if pu > pos[v] {
					bw += w
				}
			}
		}
		return bw
	}

	// 3. 存在逆向边且规模可控时，通过局部移位进一步压低逆向边权重
	if len(orderedKeys) <= 64 && calcBackwardWeight(orderedKeys) > 0 {
		for round := 0; round < len(orderedKeys); round++ {
			curBW := calcBackwardWeight(orderedKeys)
			if curBW == 0 {
				break
			}
			bestBW := curBW
			bestFrom := -1
			bestTo := -1

			for fromIdx := 0; fromIdx < len(orderedKeys); fromIdx++ {
				for toIdx := 0; toIdx < len(orderedKeys); toIdx++ {
					if fromIdx == toIdx {
						continue
					}
					candidate := make([]string, 0, len(orderedKeys))
					moving := orderedKeys[fromIdx]
					for i, k := range orderedKeys {
						if i != fromIdx {
							candidate = append(candidate, k)
						}
					}
					candidate = append(candidate, "")
					copy(candidate[toIdx+1:], candidate[toIdx:])
					candidate[toIdx] = moving

					bw := calcBackwardWeight(candidate)
					if bw < bestBW {
						bestBW = bw
						bestFrom = fromIdx
						bestTo = toIdx
					}
				}
			}

			if bestFrom < 0 {
				break
			}
			moving := orderedKeys[bestFrom]
			nextOrder := make([]string, 0, len(orderedKeys))
			for i, k := range orderedKeys {
				if i != bestFrom {
					nextOrder = append(nextOrder, k)
				}
			}
			nextOrder = append(nextOrder, "")
			copy(nextOrder[bestTo+1:], nextOrder[bestTo:])
			nextOrder[bestTo] = moving
			orderedKeys = nextOrder
		}
	}

	participants := make([]SequenceParticipantDTO, 0, len(orderedKeys))
	for _, k := range orderedKeys {
		participants = append(participants, *participantsMap[k])
	}
	return participants
}

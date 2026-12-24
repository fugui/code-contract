package recorder

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"code-contract/models"
	"code-contract/pkg/agentproto"
	"code-contract/pkg/dophi_pubsub"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// minValidEventEpochNs 防止历史/旧版 Agent 上报的 monotonic ktime 被误认为 1970 年代 epoch 而落入过期分区被清删 (S1)
const minValidEventEpochNs int64 = 1577836800_000_000_000 // 2020-01-01T00:00:00Z

// EventReconcileSummary 录制期 PUB 契约事件与同窗口 SCQueueActionRep.actionids 对账结果
type EventReconcileSummary struct {
	SessionID              uint64  `json:"session_id"`
	Topic                  string  `json:"topic"`
	PubCount               int     `json:"pub_count"`
	RpcActionCount         int     `json:"rpc_action_count"`
	MatchedCount           int     `json:"matched_count"`
	Delta                  int     `json:"delta"`
	MatchedActionIDs       []int32 `json:"matched_action_ids"`
	UnmatchedEventActionID []int32 `json:"unmatched_event_action_ids"`
	MissingRPCActionIDs    []int32 `json:"missing_rpc_action_ids"`
}

// EventIngestor 负责消费 0x09 契约事件信封、解包载荷、归因绑定并按日分区幂等落库
type EventIngestor struct {
	db       *gorm.DB
	pm       *models.EventPartitionManager
	mu       sync.Mutex
	ensuredD map[string]bool
}

// NewEventIngestor 创建契约事件入库器
func NewEventIngestor(db *gorm.DB) *EventIngestor {
	return &EventIngestor{
		db:       db,
		pm:       &models.EventPartitionManager{},
		ensuredD: make(map[string]bool),
	}
}

// BuildContractEventRecord 从 0x09 采集帧与绑定定义构造可入库的 ContractEventRecord
func BuildContractEventRecord(
	productID uint,
	sessionID uint64,
	frame agentproto.ContractEventFrame,
	binding *models.ContractEventBinding,
) (*models.ContractEventRecord, error) {
	envStatus := strings.ToUpper(strings.TrimSpace(frame.EnvelopeStatus))
	if envStatus == agentproto.EnvelopeStatusDecodeFailed {
		return nil, errors.New("剥壳失败帧 (DECODE_FAILED) 严禁提取关联键或写入契约事件层")
	}
	if frame.Truncated {
		return nil, errors.New("截断事件帧严禁提取关联键或写入契约事件层")
	}

	payloadBytes := frame.PayloadBytes
	traceID := frame.TraceID
	spanID := frame.SpanID
	fatherSpanID := frame.FatherSpanID
	if (len(payloadBytes) == 0 || traceID == 0) && len(frame.RawDataWithTrace) > 0 && envStatus != agentproto.EnvelopeStatusEmptyRaw {
		dec, err := dophi_pubsub.DecodeDataWithTrace(frame.RawDataWithTrace)
		if err != nil {
			if len(payloadBytes) == 0 {
				return nil, errors.New("DataWithTrace 剥壳失败 (DECODE_FAILED)，严禁提取关联键或写入契约层")
			}
		} else {
			if len(payloadBytes) == 0 && len(dec.RawData) > 0 {
				payloadBytes = dec.RawData
			}
			if traceID == 0 {
				traceID = dec.TraceID
			}
			if spanID == 0 {
				spanID = dec.SpanID
			}
			if fatherSpanID == 0 {
				fatherSpanID = dec.FatherSpanID
			}
		}
	}
	if envStatus == agentproto.EnvelopeStatusEmptyRaw {
		payloadBytes = nil
	}

	side := strings.ToUpper(strings.TrimSpace(frame.Side))
	if side != models.EventSideDeliver {
		side = models.EventSidePub
	}

	occurredAt := time.Now().UTC()
	if frame.CapturedAtNs >= minValidEventEpochNs {
		occurredAt = time.Unix(0, frame.CapturedAtNs).UTC()
	}

	corrField := models.DefaultActionResultCorrelationField
	corrOffset := models.DefaultActionResultCorrelationOffset
	hasCorrOffset := false
	schema := ""
	var bindingID *uint64
	if binding != nil {
		corrField = binding.CorrelationField
		if off, ok := binding.CorrelationOffsetValue(); ok {
			corrOffset = off
			hasCorrOffset = true
		} else if strings.EqualFold(strings.TrimSpace(binding.PayloadSchema), models.DefaultActionResultSchema) {
			hasCorrOffset = true
		}
		schema = binding.PayloadSchema
		idCopy := binding.ID
		bindingID = &idCopy
	} else {
		for _, tmpl := range models.DefaultContractEventBindingTemplates() {
			if tmpl.Topic == frame.Topic {
				corrField = tmpl.CorrelationField
				if off, ok := tmpl.CorrelationOffsetValue(); ok {
					corrOffset = off
					hasCorrOffset = true
				}
				schema = tmpl.PayloadSchema
				break
			}
		}
	}

	corrJSONBytes := []byte("{}")
	payloadJSONBytes := []byte("{}")
	if len(payloadBytes) > 0 && (hasCorrOffset || strings.EqualFold(strings.TrimSpace(schema), models.DefaultActionResultSchema)) {
		if corrMap, payloadMap, err := models.BuildEventCorrelation(payloadBytes, corrField, corrOffset, schema); err == nil {
			if b, mErr := json.Marshal(corrMap); mErr == nil {
				corrJSONBytes = b
			}
			if b, mErr := json.Marshal(payloadMap); mErr == nil {
				payloadJSONBytes = b
			}
		}
	}

	sum := sha256.Sum256(payloadBytes)
	traceStr := ""
	if traceID != 0 {
		traceStr = strconv.FormatUint(traceID, 10)
	}
	spanStr := ""
	if spanID != 0 {
		spanStr = strconv.FormatUint(spanID, 10)
	}
	fatherStr := ""
	if fatherSpanID != 0 {
		fatherStr = strconv.FormatUint(fatherSpanID, 10)
	}

	return &models.ContractEventRecord{
		OccurredAt:    occurredAt,
		ProductID:     productID,
		SessionID:     sessionID,
		Topic:         strings.TrimSpace(frame.Topic),
		Side:          side,
		PayloadBytes:  payloadBytes,
		PayloadSHA256: hex.EncodeToString(sum[:]),
		PayloadJSON:   datatypes.JSON(payloadJSONBytes),
		TraceID:       traceStr,
		SpanID:        spanStr,
		FatherSpanID:  fatherStr,
		Correlation:   datatypes.JSON(corrJSONBytes),
		PID:           frame.PID,
		UID:           frame.UID,
		ProcessName:   frame.ProcessName,
		TenantRoot:    frame.TenantRoot,
		SourceSeq:     frame.SourceSeq,
		BindingID:     bindingID,
	}, nil
}

// IngestPayload 解析 0x09 载荷并幂等写入当日物理分区
func (ing *EventIngestor) IngestPayload(ctx context.Context, productID uint, versionID uint, sessionID, agentID uint64, header agentproto.EnvelopeHeader, payload []byte, receipts []agentproto.ProcessDiagStatus) error {
	if ing == nil || ing.db == nil {
		return nil
	}
	frame, err := agentproto.DecodeContractEventPayload(payload)
	if err != nil {
		return err
	}
	if frame.Truncated || frame.PID != header.CapturedPID || len(frame.BindingIDs) == 0 {
		return errors.New("事件截断或信封不完整")
	}
	if strings.EqualFold(strings.TrimSpace(frame.EnvelopeStatus), agentproto.EnvelopeStatusDecodeFailed) {
		return errors.New("剥壳失败帧 (DECODE_FAILED) 严禁写入契约事件层")
	}
	side := strings.ToUpper(strings.TrimSpace(frame.Side))
	if side == "" {
		side = models.EventSidePub
	}
	if side != models.EventSidePub && side != models.EventSideDeliver {
		return errors.New("非法的事件方向 side")
	}

	db := ing.db.WithContext(ctx)
	var p models.Process
	if err := db.Where("id=? AND agent_id=?", header.ProcessID, agentID).First(&p).Error; err != nil {
		return err
	}
	if p.ResolvedUID == nil || *p.ResolvedUID != frame.UID {
		return errors.New("采集进程 UID 不符")
	}
	bindings, err := models.EffectiveEventBindings(db, productID, versionID)
	if err != nil {
		return err
	}
	allowed := map[uint64]*models.ContractEventBinding{}
	for i, b := range bindings {
		if b.Topic != frame.Topic {
			continue
		}
		if side == models.EventSideDeliver {
			// ADR-46 M46-C1a / D4.3: 契约层 DELIVER 首期仅限 SCActionResultAvailableMsg 且须同时具备订阅者与独立核实的发布者架构进程
			if strings.EqualFold(strings.TrimSpace(b.PayloadSchema), models.DefaultActionResultSchema) &&
				b.SubscriberProcessID != nil && *b.SubscriberProcessID == p.ArchProcessID &&
				b.PublisherProcessID != nil && *b.PublisherProcessID > 0 {
				allowed[b.ID] = &bindings[i]
			}
		} else {
			if b.PublisherProcessID != nil && *b.PublisherProcessID == p.ArchProcessID {
				allowed[b.ID] = &bindings[i]
			}
		}
	}
	bindingPtr := allowed[frame.BindingIDs[0]]
	var verifiedPubArchID uint64
	for _, id := range frame.BindingIDs {
		b := allowed[id]
		if b == nil || bindingPtr == nil || b.CorrelationField != bindingPtr.CorrelationField || !b.SameCorrelationOffset(*bindingPtr) || b.PayloadSchema != bindingPtr.PayloadSchema {
			return errors.New("事件绑定范围或载荷定义不一致")
		}
		if side == models.EventSideDeliver {
			confirmed := slices.ContainsFunc(receipts, func(d agentproto.ProcessDiagStatus) bool {
				t := d.EventTarget
				if d.Status != "EVENT_MOUNTED" || d.ProcessID != p.ID || d.ResolvedPID != frame.PID || d.ResolvedUID == nil || *d.ResolvedUID != frame.UID || t == nil {
					return false
				}
				return strings.EqualFold(strings.TrimSpace(t.Side), models.EventSideDeliver) &&
					t.ProcessID == p.ID &&
					t.ArchProcessID == p.ArchProcessID &&
					t.Endpoint == p.CSGEndpoint &&
					t.VerifiedPublisherArchID > 0 &&
					b.PublisherProcessID != nil &&
					t.VerifiedPublisherArchID == *b.PublisherProcessID &&
					slices.Contains(t.Topics, frame.Topic) &&
					slices.Contains(t.BindingIDs[frame.Topic], id)
			})
			if !confirmed {
				return errors.New("DELIVER 契约事件缺少独立核实的发布者来源证明或订阅挂载回执（ADR-46 D4.3）")
			}
			if verifiedPubArchID == 0 {
				verifiedPubArchID = *b.PublisherProcessID
			} else if verifiedPubArchID != *b.PublisherProcessID {
				return errors.New("DELIVER 契约事件多绑定对应的核实发布者不一致")
			}
		} else {
			confirmed := slices.ContainsFunc(receipts, func(d agentproto.ProcessDiagStatus) bool {
				t := d.EventTarget
				if d.Status != "EVENT_MOUNTED" || d.ProcessID != p.ID || d.ResolvedPID != frame.PID || d.ResolvedUID == nil || *d.ResolvedUID != frame.UID || t == nil {
					return false
				}
				tSide := strings.ToUpper(strings.TrimSpace(t.Side))
				if tSide != "" && tSide != models.EventSidePub {
					return false
				}
				return t.ProcessID == p.ID &&
					t.ArchProcessID == p.ArchProcessID &&
					t.Endpoint == p.CSGEndpoint &&
					slices.Contains(t.Topics, frame.Topic) &&
					slices.Contains(t.BindingIDs[frame.Topic], id)
			})
			if !confirmed {
				return errors.New("事件来源与本会话挂载回执不符")
			}
		}
	}

	rec, err := BuildContractEventRecord(productID, sessionID, frame, bindingPtr)
	if err != nil {
		return err
	}

	rec.ProcessID = header.ProcessID
	rec.SourceSeq = frame.SourceSeq
	if side == models.EventSideDeliver {
		rec.SubscriberArchProcessID = p.ArchProcessID
		rec.PublisherArchProcessID = verifiedPubArchID
	} else {
		rec.PublisherArchProcessID = p.ArchProcessID
		rec.SubscriberArchProcessID = 0
	}
	rec.BindingIDs, err = json.Marshal(frame.BindingIDs)
	if err != nil {
		return err
	}
	if len(frame.BindingIDs) > 1 {
		rec.BindingID = nil
	}
	dayKey := ing.pm.FormatPartitionName(rec.OccurredAt)
	ing.mu.Lock()
	alreadyEnsured := ing.ensuredD[dayKey]
	ing.mu.Unlock()
	if !alreadyEnsured {
		if _, pErr := ing.pm.EnsureDailyPartition(ing.db, rec.OccurredAt); pErr == nil {
			ing.mu.Lock()
			ing.ensuredD[dayKey] = true
			ing.mu.Unlock()
		}
	}

	return ing.db.WithContext(ctx).
		Clauses(clause.OnConflict{
			Columns: []clause.Column{
				{Name: "session_id"},
				{Name: "side"},
				{Name: "process_id"},
				{Name: "topic"},
				{Name: "trace_id"},
				{Name: "payload_sha256"},
				{Name: "occurred_at"},
				{Name: "source_seq"},
			},
			DoNothing: true,
		}).
		Create(rec).Error
}

// ExtractActionIDsFromPayloads 从 SCQueueActionA / SCQueueActionRep payload_json 切片中提取全部 actionId
func ExtractActionIDsFromPayloads(payloadJSONs []string) []int32 {
	var out []int32
	seen := make(map[int32]bool)
	addID := func(v int32) {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	var walk func(node any)
	walk = func(node any) {
		switch typed := node.(type) {
		case map[string]any:
			for k, v := range typed {
				lk := strings.ToLower(strings.TrimSpace(k))
				if lk == "actionids" || lk == "action_ids" || lk == "actionid" || lk == "action_id" {
					switch val := v.(type) {
					case []any:
						for _, elem := range val {
							if id, ok := coerceInt32(elem); ok {
								addID(id)
							} else {
								walk(elem)
							}
						}
					case map[string]any:
						// 同名嵌套对象（如 {"actionIds": {"actionIds": [1000026]}}）继续下钻
						walk(val)
					default:
						if id, ok := coerceInt32(v); ok {
							addID(id)
						}
					}
				} else {
					walk(v)
				}
			}
		case []any:
			for _, elem := range typed {
				walk(elem)
			}
		}
	}

	for _, raw := range payloadJSONs {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		var doc any
		if err := json.Unmarshal([]byte(raw), &doc); err != nil {
			continue
		}
		walk(doc)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func coerceInt32(v any) (int32, bool) {
	switch n := v.(type) {
	case float64:
		if math.Trunc(n) == n && n >= math.MinInt32 && n <= math.MaxInt32 {
			return int32(n), true
		}
	case int64:
		if n >= math.MinInt32 && n <= math.MaxInt32 {
			return int32(n), true
		}
	case int32:
		return n, true
	case int:
		if n >= math.MinInt32 && n <= math.MaxInt32 {
			return int32(n), true
		}
	case string:
		parsed, err := strconv.ParseInt(strings.TrimSpace(n), 10, 32)
		if err != nil {
			return 0, false
		}
		return int32(parsed), true
	case json.Number:
		if parsed, err := n.Int64(); err == nil && parsed >= math.MinInt32 && parsed <= math.MaxInt32 {
			return int32(parsed), true
		}
	}
	return 0, false
}

// ReconcileActionIDLists 对比契约事件 PUB actionId 集合与 SCQueueActionRep actionId 集合
func ReconcileActionIDLists(topic string, eventIDs, rpcIDs []int32) EventReconcileSummary {
	rpcSet := make(map[int32]bool, len(rpcIDs))
	for _, id := range rpcIDs {
		rpcSet[id] = true
	}
	evtSet := make(map[int32]bool, len(eventIDs))
	for _, id := range eventIDs {
		evtSet[id] = true
	}

	matched := make([]int32, 0)
	unmatchedEvt := make([]int32, 0)
	for _, id := range eventIDs {
		if rpcSet[id] {
			matched = append(matched, id)
		} else {
			unmatchedEvt = append(unmatchedEvt, id)
		}
	}
	missingRPC := make([]int32, 0)
	for _, id := range rpcIDs {
		if !evtSet[id] {
			missingRPC = append(missingRPC, id)
		}
	}

	return EventReconcileSummary{
		Topic:                  topic,
		PubCount:               len(eventIDs),
		RpcActionCount:         len(rpcIDs),
		MatchedCount:           len(matched),
		Delta:                  len(eventIDs) - len(rpcIDs),
		MatchedActionIDs:       matched,
		UnmatchedEventActionID: unmatchedEvt,
		MissingRPCActionIDs:    missingRPC,
	}
}

// ReconcileSessionEvents 执行数据库内录制批次的契约事件与 SCQueueActionRep 对账
func ReconcileSessionEvents(ctx context.Context, db *gorm.DB, sessionID uint64, topic string) (*EventReconcileSummary, error) {
	if db == nil {
		return nil, errors.New("503 Service Unavailable: 数据库未就绪")
	}
	if strings.TrimSpace(topic) == "" {
		topic = models.DefaultTopicMSCParaEvent
	}
	var events []models.ContractEventRecord
	if err := db.WithContext(ctx).
		Where("session_id = ? AND topic = ? AND side = ?", sessionID, topic, models.EventSidePub).
		Order("occurred_at ASC, id ASC").
		Find(&events).Error; err != nil {
		return nil, err
	}

	var eventIDs []int32
	for _, ev := range events {
		var corr map[string]any
		if err := json.Unmarshal(ev.Correlation, &corr); err == nil {
			if id, ok := coerceInt32(corr["actionId"]); ok {
				eventIDs = append(eventIDs, id)
			}
		}
	}

	var payloadTexts []string
	if err := db.WithContext(ctx).Model(&models.RpcRecord{}).
		Where("session_id = ? AND (operation ILIKE ? OR service_name ILIKE ?)", sessionID, "%SCQueueAction%", "%SyncControl%").
		Pluck("payload_json::text", &payloadTexts).Error; err != nil {
		return nil, err
	}
	rpcIDs := ExtractActionIDsFromPayloads(payloadTexts)
	summary := ReconcileActionIDLists(topic, eventIDs, rpcIDs)
	summary.SessionID = sessionID
	return &summary, nil
}

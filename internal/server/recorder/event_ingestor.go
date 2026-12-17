package recorder

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"code-contract/models"
	"code-contract/pkg/agentproto"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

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

func decodeDataWithTraceWire(wire []byte) (rawData []byte, traceID, spanID, fatherSpanID uint64, err error) {
	if len(wire) == 0 {
		return nil, 0, 0, 0, errors.New("empty DataWithTrace wire")
	}
	pos := 0
	for pos < len(wire) {
		tag, n := binary.Uvarint(wire[pos:])
		if n <= 0 {
			return nil, 0, 0, 0, errors.New("invalid DataWithTrace tag")
		}
		pos += n
		fieldNum := tag >> 3
		wireType := tag & 0x7
		switch wireType {
		case 0:
			val, vn := binary.Uvarint(wire[pos:])
			if vn <= 0 {
				return nil, 0, 0, 0, errors.New("truncated varint")
			}
			pos += vn
			switch fieldNum {
			case 2:
				traceID = val
			case 3:
				spanID = val
			case 4:
				fatherSpanID = val
			}
		case 2:
			l, ln := binary.Uvarint(wire[pos:])
			if ln <= 0 || pos+ln+int(l) > len(wire) {
				return nil, 0, 0, 0, errors.New("truncated bytes field")
			}
			pos += ln
			if fieldNum == 1 {
				rawData = make([]byte, int(l))
				copy(rawData, wire[pos:pos+int(l)])
			}
			pos += int(l)
		case 1:
			if pos+8 > len(wire) {
				return nil, 0, 0, 0, errors.New("truncated fixed64")
			}
			pos += 8
		case 5:
			if pos+4 > len(wire) {
				return nil, 0, 0, 0, errors.New("truncated fixed32")
			}
			pos += 4
		default:
			return nil, 0, 0, 0, fmt.Errorf("unsupported wire type %d", wireType)
		}
	}
	return rawData, traceID, spanID, fatherSpanID, nil
}

// BuildContractEventRecord 从 0x09 采集帧与绑定定义构造可入库的 ContractEventRecord
func BuildContractEventRecord(
	productID uint,
	sessionID uint64,
	frame agentproto.ContractEventFrame,
	binding *models.ContractEventBinding,
) (*models.ContractEventRecord, error) {
	payloadBytes := frame.PayloadBytes
	traceID := frame.TraceID
	spanID := frame.SpanID
	fatherSpanID := frame.FatherSpanID
	if (len(payloadBytes) == 0 || traceID == 0) && len(frame.RawDataWithTrace) > 0 {
		if raw, tid, sid, fsid, err := decodeDataWithTraceWire(frame.RawDataWithTrace); err == nil {
			if len(payloadBytes) == 0 && len(raw) > 0 {
				payloadBytes = raw
			}
			if traceID == 0 {
				traceID = tid
			}
			if spanID == 0 {
				spanID = sid
			}
			if fatherSpanID == 0 {
				fatherSpanID = fsid
			}
		}
	}
	if len(payloadBytes) == 0 {
		payloadBytes = frame.RawDataWithTrace
	}

	side := strings.ToUpper(strings.TrimSpace(frame.Side))
	if side != models.EventSideDeliver {
		side = models.EventSidePub
	}

	occurredAt := time.Now().UTC()
	if frame.CapturedAtNs > 0 {
		occurredAt = time.Unix(0, frame.CapturedAtNs).UTC()
	}

	corrField := models.DefaultActionResultCorrelationField
	corrOffset := models.DefaultActionResultCorrelationOffset
	schema := ""
	var bindingID *uint64
	if binding != nil {
		corrField = binding.CorrelationField
		corrOffset = binding.CorrelationOffset
		schema = binding.PayloadSchema
		idCopy := binding.ID
		bindingID = &idCopy
	} else {
		for _, tmpl := range models.DefaultContractEventBindingTemplates() {
			if tmpl.Topic == frame.Topic {
				corrField = tmpl.CorrelationField
				corrOffset = tmpl.CorrelationOffset
				schema = tmpl.PayloadSchema
				break
			}
		}
	}

	corrJSONBytes := []byte("{}")
	payloadJSONBytes := []byte("{}")
	if len(payloadBytes) > 0 {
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
		ProcessName:   frame.ProcessName,
		TenantRoot:    frame.TenantRoot,
		BindingID:     bindingID,
	}, nil
}

// IngestPayload 解析 0x09 载荷并幂等写入当日物理分区
func (ing *EventIngestor) IngestPayload(ctx context.Context, productID uint, sessionID uint64, payload []byte) error {
	if ing == nil || ing.db == nil {
		return nil
	}
	frame, err := agentproto.DecodeContractEventPayload(payload)
	if err != nil {
		return err
	}
	var binding models.ContractEventBinding
	var bindingPtr *models.ContractEventBinding
	if err := ing.db.WithContext(ctx).
		Where("product_id = ? AND topic = ? AND enabled = ?", productID, frame.Topic, true).
		Order("id ASC").
		First(&binding).Error; err == nil {
		bindingPtr = &binding
	}

	rec, err := BuildContractEventRecord(productID, sessionID, frame, bindingPtr)
	if err != nil {
		return err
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
				{Name: "topic"},
				{Name: "trace_id"},
				{Name: "payload_sha256"},
				{Name: "occurred_at"},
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
					switch arr := v.(type) {
					case []any:
						for _, elem := range arr {
							if id, ok := coerceInt32(elem); ok {
								addID(id)
							}
						}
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
		return int32(n), true
	case int64:
		return int32(n), true
	case int32:
		return n, true
	case int:
		return int32(n), true
	case string:
		parsed, err := strconv.ParseInt(strings.TrimSpace(n), 10, 32)
		if err != nil {
			return 0, false
		}
		return int32(parsed), true
	default:
		return 0, false
	}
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

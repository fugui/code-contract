package callgraph

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"code-contract/models"
	"gorm.io/gorm"
)

// CrossSideEventItem 跨侧候选关联中的单条事件元数据（严格不含原始载荷/Hex/解码 JSON，天然满足 ADR-46 O-1）
type CrossSideEventItem struct {
	SourceLayer             string `json:"source_layer"` // "CONTRACT" | "OBSERVATION"
	RecordID                string `json:"record_id"`
	SourceSeq               uint64 `json:"source_seq"`
	OccurredAt              string `json:"occurred_at"`
	OccurredAtNs            int64  `json:"occurred_at_ns"`
	Side                    string `json:"side"` // "PUB" | "DELIVER"
	Topic                   string `json:"topic"`
	ProcessID               uint64 `json:"process_id"`
	ArchProcessID           uint64 `json:"arch_process_id,omitempty"`
	ProcessName             string `json:"process_name,omitempty"`
	PID                     uint32 `json:"pid,omitempty"`
	TraceID                 string `json:"trace_id,omitempty"`
	SpanID                  string `json:"span_id,omitempty"`
	PayloadSHA256           string `json:"payload_sha256,omitempty"`
	Truncated               bool   `json:"truncated,omitempty"`
	EnvelopeStatus          string `json:"envelope_status,omitempty"`
	PublisherArchProcessID  uint64 `json:"publisher_arch_process_id,omitempty"`
	SubscriberArchProcessID uint64 `json:"subscriber_arch_process_id,omitempty"`
}

// CrossSideDeliveryRefDTO 供调用链/时序泳道 PUB 主节点挂载的 DELIVER 辅通道轻量引用
type CrossSideDeliveryRefDTO struct {
	SourceLayer   string `json:"source_layer"`
	RecordID      string `json:"record_id"`
	SourceSeq     uint64 `json:"source_seq"`
	OccurredAt    string `json:"occurred_at"`
	ProcessID     uint64 `json:"process_id"`
	ArchProcessID uint64 `json:"arch_process_id,omitempty"`
	ProcessName   string `json:"process_name,omitempty"`
	PID           uint32 `json:"pid,omitempty"`
	Confidence    string `json:"confidence"` // EXACT_QUAD | WEAK_CANDIDATE
}

// CrossSideCorrelationGroupDTO 四元组 / 弱键跨侧一对多候选关联分组（严禁自动合并原始记录，ADR-46 D4.4）
type CrossSideCorrelationGroupDTO struct {
	GroupKey          string               `json:"group_key"`
	Topic             string               `json:"topic"`
	TraceID           string               `json:"trace_id,omitempty"`
	SpanID            string               `json:"span_id,omitempty"`
	PayloadSHA256     string               `json:"payload_sha256,omitempty"`
	Confidence        string               `json:"confidence"`            // EXACT_QUAD | WEAK_CANDIDATE | PUB_ONLY | DELIVER_ONLY
	WeakReason        string               `json:"weak_reason,omitempty"` // "" | MULTI_PUB_SAME_KEY | MISSING_TRACE_OR_SPAN | TRUNCATED_PAYLOAD | DECODE_FAILED
	MultiPubAmbiguous bool                 `json:"multi_pub_ambiguous,omitempty"`
	CanAutoMerge      bool                 `json:"can_auto_merge"` // 恒为 false
	Pubs              []CrossSideEventItem `json:"pubs"`
	Delivers          []CrossSideEventItem `json:"delivers"`
}

// CrossSideCorrelationSummaryDTO 会话跨侧关联统计摘要
type CrossSideCorrelationSummaryDTO struct {
	TotalPubCount     int `json:"total_pub_count"`
	TotalDeliverCount int `json:"total_deliver_count"`
	ExactGroupCount   int `json:"exact_group_count"`
	WeakGroupCount    int `json:"weak_group_count"`
	PubOnlyCount      int `json:"pub_only_count"`
	DeliverOnlyCount  int `json:"deliver_only_count"`
}

// CrossSideCorrelationReportDTO 会话级跨侧候选关联响应 DTO
type CrossSideCorrelationReportDTO struct {
	SessionID uint64                         `json:"session_id"`
	Summary   CrossSideCorrelationSummaryDTO `json:"summary"`
	Groups    []CrossSideCorrelationGroupDTO `json:"groups"`
}

// normalizeInnerSpanID 按 ADR-46 V-5 规则规范化内层 DataWithTrace.spanId（高 32 bit 恒 0；"0" 视为缺失）。
func normalizeInnerSpanID(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || s == "0" {
		return ""
	}
	if v, err := strconv.ParseUint(s, 10, 64); err == nil {
		if v == 0 || (v>>32) != 0 {
			return ""
		}
		return strconv.FormatUint(v, 10)
	}
	return s
}

func sortCrossSideItems(items []CrossSideEventItem) {
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].OccurredAtNs != items[j].OccurredAtNs {
			return items[i].OccurredAtNs < items[j].OccurredAtNs
		}
		if items[i].SourceSeq != items[j].SourceSeq {
			return items[i].SourceSeq < items[j].SourceSeq
		}
		if items[i].SourceLayer != items[j].SourceLayer {
			return items[i].SourceLayer < items[j].SourceLayer
		}
		return items[i].RecordID < items[j].RecordID
	})
}

func weakReasonForItems(items []CrossSideEventItem) string {
	hasDecodeFailed := false
	hasTruncated := false
	for _, it := range items {
		if strings.EqualFold(it.EnvelopeStatus, models.EnvelopeStatusDecodeFailed) {
			hasDecodeFailed = true
		}
		if it.Truncated {
			hasTruncated = true
		}
	}
	if hasDecodeFailed {
		return "DECODE_FAILED"
	}
	if hasTruncated {
		return "TRUNCATED_PAYLOAD"
	}
	return "MISSING_TRACE_OR_SPAN"
}

// BuildCrossSideCorrelations 构建跨侧一对多候选关联视图：
// - 四元组 (topic, trace_id, span_id, payload_sha256) 仅作候选关联键，严禁强制去重或合并；
// - 同一 span 多条 PUB 与多条 DELIVER（例如 2 PUB + 4 DELIVER）全部保留并标记 MULTI_PUB_SAME_KEY；
// - 缺失 trace/span、截断或 DECODE_FAILED 帧绝不进入 EXACT_QUAD。
func BuildCrossSideCorrelations(sessionID uint64, items []CrossSideEventItem, topicFilter, confidenceFilter string) CrossSideCorrelationReportDTO {
	report := CrossSideCorrelationReportDTO{
		SessionID: sessionID,
		Groups:    make([]CrossSideCorrelationGroupDTO, 0),
	}
	topicFilter = strings.TrimSpace(topicFilter)
	confidenceFilter = strings.ToUpper(strings.TrimSpace(confidenceFilter))

	type bucket struct {
		key      string
		topic    string
		traceID  string
		spanID   string
		sha256   string
		isQuad   bool
		pubs     []CrossSideEventItem
		delivers []CrossSideEventItem
	}

	buckets := make(map[string]*bucket)
	var bucketOrder []string

	for _, raw := range items {
		it := raw
		it.Topic = strings.TrimSpace(it.Topic)
		it.Side = strings.ToUpper(strings.TrimSpace(it.Side))
		if it.Side != models.EventSideDeliver {
			it.Side = models.EventSidePub
		}
		if topicFilter != "" && it.Topic != topicFilter {
			continue
		}
		if it.Side == models.EventSidePub {
			report.Summary.TotalPubCount++
		} else {
			report.Summary.TotalDeliverCount++
		}

		traceID := strings.TrimSpace(it.TraceID)
		if traceID == "0" {
			traceID = ""
		}
		spanID := normalizeInnerSpanID(it.SpanID)
		sha := strings.ToLower(strings.TrimSpace(it.PayloadSHA256))
		envFailed := strings.EqualFold(strings.TrimSpace(it.EnvelopeStatus), models.EnvelopeStatusDecodeFailed)

		var gKey string
		isQuad := !it.Truncated && !envFailed && it.Topic != "" && traceID != "" && spanID != "" && sha != ""
		if isQuad {
			gKey = fmt.Sprintf("quad:%s|%s|%s|%s", it.Topic, traceID, spanID, sha)
		} else if sha != "" && it.Topic != "" {
			gKey = fmt.Sprintf("weak:%s|%s", it.Topic, sha)
		} else {
			gKey = fmt.Sprintf("single:%s|%s|%s|%d|%s", it.Topic, it.Side, it.SourceLayer, it.SourceSeq, it.RecordID)
		}

		b := buckets[gKey]
		if b == nil {
			b = &bucket{
				key:     gKey,
				topic:   it.Topic,
				traceID: traceID,
				spanID:  spanID,
				sha256:  sha,
				isQuad:  isQuad,
			}
			buckets[gKey] = b
			bucketOrder = append(bucketOrder, gKey)
		}
		if it.Side == models.EventSidePub {
			b.pubs = append(b.pubs, it)
		} else {
			b.delivers = append(b.delivers, it)
		}
	}

	allGroups := make([]CrossSideCorrelationGroupDTO, 0, len(bucketOrder))
	for _, k := range bucketOrder {
		b := buckets[k]
		sortCrossSideItems(b.pubs)
		sortCrossSideItems(b.delivers)
		if b.pubs == nil {
			b.pubs = []CrossSideEventItem{}
		}
		if b.delivers == nil {
			b.delivers = []CrossSideEventItem{}
		}

		grp := CrossSideCorrelationGroupDTO{
			GroupKey:      b.key,
			Topic:         b.topic,
			TraceID:       b.traceID,
			SpanID:        b.spanID,
			PayloadSHA256: b.sha256,
			CanAutoMerge:  false,
			Pubs:          b.pubs,
			Delivers:      b.delivers,
		}

		switch {
		case len(b.pubs) > 0 && len(b.delivers) > 0:
			if b.isQuad && len(b.pubs) == 1 {
				grp.Confidence = "EXACT_QUAD"
				report.Summary.ExactGroupCount++
			} else if b.isQuad && len(b.pubs) > 1 {
				grp.Confidence = "WEAK_CANDIDATE"
				grp.WeakReason = "MULTI_PUB_SAME_KEY"
				grp.MultiPubAmbiguous = true
				report.Summary.WeakGroupCount++
			} else {
				combined := make([]CrossSideEventItem, 0, len(b.pubs)+len(b.delivers))
				combined = append(combined, b.pubs...)
				combined = append(combined, b.delivers...)
				grp.Confidence = "WEAK_CANDIDATE"
				grp.WeakReason = weakReasonForItems(combined)
				if len(b.pubs) > 1 {
					grp.MultiPubAmbiguous = true
				}
				report.Summary.WeakGroupCount++
			}
		case len(b.pubs) > 0:
			grp.Confidence = "PUB_ONLY"
			report.Summary.PubOnlyCount++
		default:
			grp.Confidence = "DELIVER_ONLY"
			report.Summary.DeliverOnlyCount++
		}

		allGroups = append(allGroups, grp)
	}

	sort.SliceStable(allGroups, func(i, j int) bool {
		firstTs := func(g CrossSideCorrelationGroupDTO) int64 {
			if len(g.Pubs) > 0 {
				return g.Pubs[0].OccurredAtNs
			}
			if len(g.Delivers) > 0 {
				return g.Delivers[0].OccurredAtNs
			}
			return 0
		}
		ti, tj := firstTs(allGroups[i]), firstTs(allGroups[j])
		if ti != tj {
			return ti < tj
		}
		return allGroups[i].GroupKey < allGroups[j].GroupKey
	})

	for _, g := range allGroups {
		if confidenceFilter != "" && g.Confidence != confidenceFilter {
			continue
		}
		report.Groups = append(report.Groups, g)
	}
	return report
}

// LoadSessionCrossSideCorrelations 从契约层与盲录观测层加载元数据并构建跨侧候选关联报告（零载荷列投影，满足 ADR-46 O-1）。
func LoadSessionCrossSideCorrelations(db *gorm.DB, productID uint, sessionID uint64, topicFilter, confidenceFilter string) (*CrossSideCorrelationReportDTO, error) {
	items := make([]CrossSideEventItem, 0)
	if db == nil || sessionID == 0 {
		rep := BuildCrossSideCorrelations(sessionID, items, topicFilter, confidenceFilter)
		return &rep, nil
	}

	if db.Migrator().HasTable(&models.ContractEventRecord{}) {
		var contractEvents []models.ContractEventRecord
		q := db.Omit("payload_bytes").Where("session_id = ?", sessionID)
		if productID > 0 {
			q = q.Where("product_id = ?", productID)
		}
		if strings.TrimSpace(topicFilter) != "" {
			q = q.Where("topic = ?", strings.TrimSpace(topicFilter))
		}
		if err := q.Order("occurred_at ASC, source_seq ASC, id ASC").Find(&contractEvents).Error; err != nil {
			return nil, err
		}
		for _, ev := range contractEvents {
			archID := ev.PublisherArchProcessID
			if strings.EqualFold(ev.Side, models.EventSideDeliver) && ev.SubscriberArchProcessID > 0 {
				archID = ev.SubscriberArchProcessID
			}
			items = append(items, CrossSideEventItem{
				SourceLayer:             "CONTRACT",
				RecordID:                strconv.FormatUint(ev.ID, 10),
				SourceSeq:               ev.SourceSeq,
				OccurredAt:              ev.OccurredAt.UTC().Format(time.RFC3339Nano),
				OccurredAtNs:            ev.OccurredAt.UnixNano(),
				Side:                    ev.Side,
				Topic:                   ev.Topic,
				ProcessID:               ev.ProcessID,
				ArchProcessID:           archID,
				ProcessName:             ev.ProcessName,
				PID:                     ev.PID,
				TraceID:                 ev.TraceID,
				SpanID:                  ev.SpanID,
				PayloadSHA256:           ev.PayloadSHA256,
				Truncated:               false,
				EnvelopeStatus:          models.EnvelopeStatusOK,
				PublisherArchProcessID:  ev.PublisherArchProcessID,
				SubscriberArchProcessID: ev.SubscriberArchProcessID,
			})
		}
	}

	if db.Migrator().HasTable(&models.PubsubObservationRecord{}) {
		var obsRecords []models.PubsubObservationRecord
		q := db.Omit("payload_bytes").Where("session_id = ?", sessionID)
		if productID > 0 {
			q = q.Where("product_id = ?", productID)
		}
		if strings.TrimSpace(topicFilter) != "" {
			q = q.Where("topic = ?", strings.TrimSpace(topicFilter))
		}
		if err := q.Order("occurred_at ASC, source_seq ASC, id ASC").Find(&obsRecords).Error; err != nil {
			return nil, err
		}
		for _, ob := range obsRecords {
			items = append(items, CrossSideEventItem{
				SourceLayer:    "OBSERVATION",
				RecordID:       strconv.FormatUint(ob.ID, 10),
				SourceSeq:      ob.SourceSeq,
				OccurredAt:     ob.OccurredAt.UTC().Format(time.RFC3339Nano),
				OccurredAtNs:   ob.OccurredAt.UnixNano(),
				Side:           ob.Side,
				Topic:          ob.Topic,
				ProcessID:      ob.ProcessID,
				ArchProcessID:  ob.ArchProcessID,
				ProcessName:    ob.ProcessName,
				PID:            ob.PID,
				TraceID:        ob.TraceID,
				SpanID:         ob.SpanID,
				PayloadSHA256:  ob.PayloadSHA256,
				Truncated:      ob.Truncated,
				EnvelopeStatus: ob.EnvelopeStatus,
			})
		}
	}

	rep := BuildCrossSideCorrelations(sessionID, items, topicFilter, confidenceFilter)
	return &rep, nil
}

type crossSidePubAttachment struct {
	confidence string
	refs       []CrossSideDeliveryRefDTO
}

func indexCrossSideDeliveriesForContractPubs(report *CrossSideCorrelationReportDTO) (map[string]crossSidePubAttachment, map[string]bool) {
	byPubID := make(map[string]crossSidePubAttachment)
	pairedContractDeliverIDs := make(map[string]bool)
	if report == nil {
		return byPubID, pairedContractDeliverIDs
	}
	for _, g := range report.Groups {
		if len(g.Pubs) == 0 || len(g.Delivers) == 0 {
			continue
		}
		refs := make([]CrossSideDeliveryRefDTO, 0, len(g.Delivers))
		for _, d := range g.Delivers {
			refs = append(refs, CrossSideDeliveryRefDTO{
				SourceLayer:   d.SourceLayer,
				RecordID:      d.RecordID,
				SourceSeq:     d.SourceSeq,
				OccurredAt:    d.OccurredAt,
				ProcessID:     d.ProcessID,
				ArchProcessID: d.ArchProcessID,
				ProcessName:   d.ProcessName,
				PID:           d.PID,
				Confidence:    g.Confidence,
			})
			if d.SourceLayer == "CONTRACT" {
				pairedContractDeliverIDs[d.RecordID] = true
			}
		}
		for _, p := range g.Pubs {
			if p.SourceLayer != "CONTRACT" {
				continue
			}
			byPubID[p.RecordID] = crossSidePubAttachment{
				confidence: g.Confidence,
				refs:       refs,
			}
		}
	}
	return byPubID, pairedContractDeliverIDs
}

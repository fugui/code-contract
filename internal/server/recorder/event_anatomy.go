package recorder

import (
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"code-contract/models"
)

// EventFieldSegmentDTO 契约事件载荷字段偏移切片段
type EventFieldSegmentDTO struct {
	OffsetStart   int    `json:"offset_start"`
	ByteLength    int    `json:"byte_length"`
	FieldName     string `json:"field_name"`
	TypeName      string `json:"type_name"`
	RawHex        string `json:"raw_hex"`
	DisplayValue  string `json:"display_value"`
	IsCorrelation bool   `json:"is_correlation,omitempty"`
}

// EventHexLineDTO 16B 对齐事件载荷 Hex/ASCII 对照行
type EventHexLineDTO struct {
	OffsetHex      string `json:"offset_hex"`
	HexCols        string `json:"hex_cols"`
	ASCIICols      string `json:"ascii_cols"`
	HighlightStart int    `json:"highlight_start"`
	HighlightEnd   int    `json:"highlight_end"`
}

// EventDataWithTraceDTO SWP DataWithTrace 追踪信封摘要
type EventDataWithTraceDTO struct {
	TraceID      string `json:"trace_id"`
	SpanID       string `json:"span_id"`
	FatherSpanID string `json:"father_span_id"`
	RawDataLen   int    `json:"raw_data_len"`
}

// EventCorrelationAnatomyDTO 契约事件关联键剖析
type EventCorrelationAnatomyDTO struct {
	Field  string         `json:"field"`
	Offset int            `json:"offset"`
	Value  any            `json:"value,omitempty"`
	RawMap map[string]any `json:"raw_map,omitempty"`
}

// RelatedEventRpcDTO 同批次关联因果 RPC 摘要
type RelatedEventRpcDTO struct {
	RecordID    string `json:"record_id"`
	SeqNo       int64  `json:"seq_no"`
	Direction   string `json:"direction"`
	ServiceName string `json:"service_name"`
	Operation   string `json:"operation"`
	Relation    string `json:"relation"` // TRACE_MATCH | CORRELATION_PRODUCER | CORRELATION_CONSUMER | ENTRY_OPERATION
}

// ContractEventAnatomyDTO 契约事件单条报文解剖 DTO (ADR-42)
type ContractEventAnatomyDTO struct {
	ID                  string                     `json:"id"`
	SessionID           string                     `json:"session_id"`
	OccurredAt          string                     `json:"occurred_at"`
	Topic               string                     `json:"topic"`
	Side                string                     `json:"side"`
	Attributed          bool                       `json:"attributed"`
	AttributionLabel    string                     `json:"attribution_label"`
	PayloadSchema       string                     `json:"payload_schema"`
	PayloadSHA256       string                     `json:"payload_sha256"`
	PayloadLength       int                        `json:"payload_length"`
	PID                 uint32                     `json:"pid"`
	UID                 uint32                     `json:"uid"`
	ProcessName         string                     `json:"process_name"`
	TenantRoot          string                     `json:"tenant_root,omitempty"`
	BindingID           *string                    `json:"binding_id,omitempty"`
	PublisherProcessID  *string                    `json:"publisher_process_id,omitempty"`
	SubscriberProcessID *string                    `json:"subscriber_process_id,omitempty"`
	EntryServiceName    string                     `json:"entry_service_name,omitempty"`
	EntryOperation      string                     `json:"entry_operation,omitempty"`
	Stateful            bool                       `json:"stateful"`
	DataWithTrace       EventDataWithTraceDTO      `json:"data_with_trace"`
	Correlation         EventCorrelationAnatomyDTO `json:"correlation"`
	DecodedJSON         map[string]any             `json:"decoded_json"`
	FieldSegments       []EventFieldSegmentDTO     `json:"field_segments"`
	RawHexLines         []EventHexLineDTO          `json:"raw_hex_lines"`
	RelatedRpcs         []RelatedEventRpcDTO       `json:"related_rpcs"`
}

// BuildContractEventAnatomy 从 ContractEventRecord 与绑定配置组装契约事件单条解剖 DTO
func BuildContractEventAnatomy(
	rec *models.ContractEventRecord,
	binding *models.ContractEventBinding,
	relatedRpcs []RelatedEventRpcDTO,
) *ContractEventAnatomyDTO {
	if rec == nil {
		return nil
	}
	attributed := binding != nil && binding.ID > 0
	attrLabel := "未归因事件"
	if attributed {
		attrLabel = "契约事件"
	}

	corrField := models.DefaultActionResultCorrelationField
	corrOffset := models.DefaultActionResultCorrelationOffset
	payloadSchema := ""
	var bindingIDStr *string
	var pubProcStr *string
	var subProcStr *string
	entryService := ""
	entryOp := ""
	stateful := false

	if binding != nil {
		if strings.TrimSpace(binding.CorrelationField) != "" {
			corrField = strings.TrimSpace(binding.CorrelationField)
		}
		if off, ok := binding.CorrelationOffsetValue(); ok {
			corrOffset = off
		}
		payloadSchema = strings.TrimSpace(binding.PayloadSchema)
		entryService = binding.EntryServiceName
		entryOp = binding.EntryOperation
		stateful = binding.Stateful
		if binding.ID > 0 {
			s := strconv.FormatUint(binding.ID, 10)
			bindingIDStr = &s
		}
		if binding.PublisherProcessID != nil && *binding.PublisherProcessID > 0 {
			s := strconv.FormatUint(*binding.PublisherProcessID, 10)
			pubProcStr = &s
		}
		if binding.SubscriberProcessID != nil && *binding.SubscriberProcessID > 0 {
			s := strconv.FormatUint(*binding.SubscriberProcessID, 10)
			subProcStr = &s
		}
	} else if rec.BindingID != nil && *rec.BindingID > 0 {
		attributed = true
		attrLabel = "契约事件"
		s := strconv.FormatUint(*rec.BindingID, 10)
		bindingIDStr = &s
	}

	corrMap := make(map[string]any)
	if len(rec.Correlation) > 0 {
		_ = json.Unmarshal(rec.Correlation, &corrMap)
	}
	decodedJSON := make(map[string]any)
	if len(rec.PayloadJSON) > 0 {
		_ = json.Unmarshal(rec.PayloadJSON, &decodedJSON)
	}

	raw := rec.PayloadBytes
	segments, highlightStart, highlightEnd := buildEventFieldSegments(raw, payloadSchema, corrField, corrOffset)
	hexLines := buildEventHexLines(raw, highlightStart, highlightEnd)

	corrVal, hasCorrVal := corrMap[corrField]
	if !hasCorrVal {
		for _, seg := range segments {
			if seg.IsCorrelation {
				corrVal = seg.DisplayValue
				break
			}
		}
	}

	if relatedRpcs == nil {
		relatedRpcs = []RelatedEventRpcDTO{}
	}

	return &ContractEventAnatomyDTO{
		ID:                  strconv.FormatUint(rec.ID, 10),
		SessionID:           strconv.FormatUint(rec.SessionID, 10),
		OccurredAt:          rec.OccurredAt.UTC().Format(time.RFC3339Nano),
		Topic:               rec.Topic,
		Side:                rec.Side,
		Attributed:          attributed,
		AttributionLabel:    attrLabel,
		PayloadSchema:       payloadSchema,
		PayloadSHA256:       rec.PayloadSHA256,
		PayloadLength:       len(raw),
		PID:                 rec.PID,
		UID:                 rec.UID,
		ProcessName:         rec.ProcessName,
		TenantRoot:          rec.TenantRoot,
		BindingID:           bindingIDStr,
		PublisherProcessID:  pubProcStr,
		SubscriberProcessID: subProcStr,
		EntryServiceName:    entryService,
		EntryOperation:      entryOp,
		Stateful:            stateful,
		DataWithTrace: EventDataWithTraceDTO{
			TraceID:      rec.TraceID,
			SpanID:       rec.SpanID,
			FatherSpanID: rec.FatherSpanID,
			RawDataLen:   len(raw),
		},
		Correlation: EventCorrelationAnatomyDTO{
			Field:  corrField,
			Offset: corrOffset,
			Value:  corrVal,
			RawMap: corrMap,
		},
		DecodedJSON:   decodedJSON,
		FieldSegments: segments,
		RawHexLines:   hexLines,
		RelatedRpcs:   relatedRpcs,
	}
}

func buildEventFieldSegments(raw []byte, schema string, corrField string, corrOffset int) ([]EventFieldSegmentDTO, int, int) {
	if len(raw) == 0 {
		return []EventFieldSegmentDTO{}, -1, -1
	}

	isActionResult := strings.EqualFold(schema, models.DefaultActionResultSchema) ||
		(len(raw) == models.DefaultActionResultPayloadLen && corrOffset == models.DefaultActionResultCorrelationOffset)
	if isActionResult && len(raw) == models.DefaultActionResultPayloadLen {
		errCode := binary.LittleEndian.Uint64(raw[0:8])
		actionID := int32(binary.LittleEndian.Uint32(raw[8:12]))
		isCancelled := int32(binary.LittleEndian.Uint32(raw[12:16]))
		fieldLabel := corrField
		if fieldLabel == "" {
			fieldLabel = models.DefaultActionResultCorrelationField
		}
		return []EventFieldSegmentDTO{
			{
				OffsetStart:  0,
				ByteLength:   8,
				FieldName:    "errorCode",
				TypeName:     "uint64 (LE)",
				RawHex:       formatSpacedHex(raw[0:8]),
				DisplayValue: fmt.Sprintf("%d (0x%x)", errCode, errCode),
			},
			{
				OffsetStart:   8,
				ByteLength:    4,
				FieldName:     fieldLabel,
				TypeName:      "int32 (LE)",
				RawHex:        formatSpacedHex(raw[8:12]),
				DisplayValue:  strconv.FormatInt(int64(actionID), 10),
				IsCorrelation: true,
			},
			{
				OffsetStart:  12,
				ByteLength:   4,
				FieldName:    "isCancelled",
				TypeName:     "int32 (LE)",
				RawHex:       formatSpacedHex(raw[12:16]),
				DisplayValue: strconv.FormatInt(int64(isCancelled), 10),
			},
		}, 8, 12
	}

	segments := make([]EventFieldSegmentDTO, 0, 3)
	hlStart, hlEnd := -1, -1
	if corrOffset >= 0 && corrOffset+4 <= len(raw) {
		hlStart = corrOffset
		hlEnd = corrOffset + 4
		if corrOffset > 0 {
			segments = append(segments, EventFieldSegmentDTO{
				OffsetStart:  0,
				ByteLength:   corrOffset,
				FieldName:    "prefix_bytes",
				TypeName:     "bytes",
				RawHex:       formatSpacedHex(raw[0:corrOffset]),
				DisplayValue: fmt.Sprintf("%d B", corrOffset),
			})
		}
		val := int32(binary.LittleEndian.Uint32(raw[corrOffset : corrOffset+4]))
		fieldLabel := corrField
		if fieldLabel == "" {
			fieldLabel = "correlation"
		}
		segments = append(segments, EventFieldSegmentDTO{
			OffsetStart:   corrOffset,
			ByteLength:    4,
			FieldName:     fieldLabel,
			TypeName:      "int32 (LE)",
			RawHex:        formatSpacedHex(raw[corrOffset : corrOffset+4]),
			DisplayValue:  strconv.FormatInt(int64(val), 10),
			IsCorrelation: true,
		})
		if corrOffset+4 < len(raw) {
			rem := len(raw) - (corrOffset + 4)
			segments = append(segments, EventFieldSegmentDTO{
				OffsetStart:  corrOffset + 4,
				ByteLength:   rem,
				FieldName:    "suffix_bytes",
				TypeName:     "bytes",
				RawHex:       formatSpacedHex(raw[corrOffset+4:]),
				DisplayValue: fmt.Sprintf("%d B", rem),
			})
		}
		return segments, hlStart, hlEnd
	}

	segments = append(segments, EventFieldSegmentDTO{
		OffsetStart:  0,
		ByteLength:   len(raw),
		FieldName:    "raw_payload",
		TypeName:     "bytes",
		RawHex:       formatSpacedHex(raw),
		DisplayValue: fmt.Sprintf("%d B", len(raw)),
	})
	return segments, -1, -1
}

func formatSpacedHex(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	parts := make([]string, len(b))
	for i, v := range b {
		parts[i] = strings.ToUpper(hex.EncodeToString([]byte{v}))
	}
	return strings.Join(parts, " ")
}

func buildEventHexLines(raw []byte, highlightStart, highlightEnd int) []EventHexLineDTO {
	if len(raw) == 0 {
		return []EventHexLineDTO{}
	}
	lines := make([]EventHexLineDTO, 0, (len(raw)+15)/16)
	for off := 0; off < len(raw); off += 16 {
		end := off + 16
		if end > len(raw) {
			end = len(raw)
		}
		slice := raw[off:end]
		hexCols := make([]string, len(slice))
		var ascii strings.Builder
		for i, b := range slice {
			hexCols[i] = strings.ToUpper(hex.EncodeToString([]byte{b}))
			if b >= 0x20 && b <= 0x7e {
				ascii.WriteByte(b)
			} else {
				ascii.WriteByte('.')
			}
		}
		hlS, hlE := -1, -1
		if highlightStart >= 0 && highlightEnd > highlightStart {
			if highlightStart < end && highlightEnd > off {
				hlS = highlightStart - off
				if hlS < 0 {
					hlS = 0
				}
				hlE = highlightEnd - off
				if hlE > len(slice) {
					hlE = len(slice)
				}
			}
		}
		lines = append(lines, EventHexLineDTO{
			OffsetHex:      fmt.Sprintf("%04X", off),
			HexCols:        strings.Join(hexCols, " "),
			ASCIICols:      ascii.String(),
			HighlightStart: hlS,
			HighlightEnd:   hlE,
		})
	}
	return lines
}

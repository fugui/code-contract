package recorder

import (
	"encoding/binary"
	"testing"
	"time"

	"code-contract/models"
	"gorm.io/datatypes"
)

func TestBuildContractEventAnatomy_16BSegmentsAndHexHighlight(t *testing.T) {
	raw16 := make([]byte, 16)
	binary.LittleEndian.PutUint64(raw16[0:8], 0)
	binary.LittleEndian.PutUint32(raw16[8:12], uint32(1000113))
	binary.LittleEndian.PutUint32(raw16[12:16], 0)

	bid := uint64(7)
	pubID := uint64(11)
	subID := uint64(22)
	rec := &models.ContractEventRecord{
		ID:            101,
		OccurredAt:    time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC),
		ProductID:     1,
		SessionID:     55,
		Topic:         models.DefaultTopicMSCParaEvent,
		Side:          models.EventSidePub,
		PayloadBytes:  raw16,
		PayloadSHA256: "abc123def456",
		PayloadJSON:   datatypes.JSON(`{"errorCode":0,"actionId":1000113,"isCancelled":0}`),
		TraceID:       "52",
		SpanID:        "2",
		FatherSpanID:  "1",
		Correlation:   datatypes.JSON(`{"actionId":1000113}`),
		PID:           11697,
		UID:           1006,
		ProcessName:   "sc_proc",
		BindingID:     &bid,
	}
	binding := &models.ContractEventBinding{
		ID:                  bid,
		Topic:               models.DefaultTopicMSCParaEvent,
		CorrelationField:    "actionId",
		CorrelationOffset:   models.IntPtr(8),
		PayloadSchema:       models.DefaultActionResultSchema,
		PublisherProcessID:  &pubID,
		SubscriberProcessID: &subID,
		EntryOperation:      "WALGetResultPeriodicScanA",
		Stateful:            true,
	}
	related := []RelatedEventRpcDTO{
		{
			RecordID:    "350",
			SeqNo:       12,
			Direction:   "INGRESS",
			ServiceName: "wal",
			Operation:   "WALGetResultPeriodicScanA",
			Relation:    "CORRELATION_CONSUMER",
		},
	}

	dto := BuildContractEventAnatomy(rec, binding, related)
	if dto == nil {
		t.Fatalf("expected non-nil anatomy dto")
	}
	if !dto.Attributed || dto.AttributionLabel != "契约事件" {
		t.Fatalf("expected attributed=true label=契约事件, got %v %q", dto.Attributed, dto.AttributionLabel)
	}
	if len(dto.FieldSegments) != 3 {
		t.Fatalf("expected 3 segments for 16B SCActionResultAvailableMsg, got %d", len(dto.FieldSegments))
	}
	if !dto.FieldSegments[1].IsCorrelation || dto.FieldSegments[1].FieldName != "actionId" || dto.FieldSegments[1].DisplayValue != "1000113" {
		t.Fatalf("unexpected correlation segment: %+v", dto.FieldSegments[1])
	}
	if len(dto.RawHexLines) != 1 || dto.RawHexLines[0].HighlightStart != 8 || dto.RawHexLines[0].HighlightEnd != 12 {
		t.Fatalf("unexpected hex highlight range: %+v", dto.RawHexLines)
	}
	if len(dto.RelatedRpcs) != 1 || dto.RelatedRpcs[0].RecordID != "350" {
		t.Fatalf("unexpected related rpcs: %+v", dto.RelatedRpcs)
	}

	// 未归因事件回退测试
	unattributedRec := *rec
	unattributedRec.BindingID = nil
	unattributedDTO := BuildContractEventAnatomy(&unattributedRec, nil, nil)
	if unattributedDTO.Attributed || unattributedDTO.AttributionLabel != "未归因事件" {
		t.Fatalf("expected unattributed label, got attributed=%v label=%q", unattributedDTO.Attributed, unattributedDTO.AttributionLabel)
	}
}

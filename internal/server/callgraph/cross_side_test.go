package callgraph

import (
	"testing"
)

func TestBuildCrossSideCorrelations_2Pub4DeliverSameSpanPreservesAll(t *testing.T) {
	// ADR-46 §4.2 #3: 同一 span 连发 2 条完全相同的消息且 2 个订阅者各收 2 次，必须保留全部 2 条 PUB 与 4 条 DELIVER
	sha := "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789"
	items := []CrossSideEventItem{
		{SourceLayer: "CONTRACT", RecordID: "1", SourceSeq: 1, OccurredAtNs: 1000, Side: "PUB", Topic: "MSC_PARA_EVENT", ProcessID: 8, ProcessName: "sc", TraceID: "500", SpanID: "123", PayloadSHA256: sha, EnvelopeStatus: "OK"},
		{SourceLayer: "CONTRACT", RecordID: "2", SourceSeq: 2, OccurredAtNs: 1001, Side: "PUB", Topic: "MSC_PARA_EVENT", ProcessID: 8, ProcessName: "sc", TraceID: "500", SpanID: "123", PayloadSHA256: sha, EnvelopeStatus: "OK"},
		{SourceLayer: "OBSERVATION", RecordID: "10", SourceSeq: 1, OccurredAtNs: 1002, Side: "DELIVER", Topic: "MSC_PARA_EVENT", ProcessID: 10, ProcessName: "wal", TraceID: "500", SpanID: "123", PayloadSHA256: sha, EnvelopeStatus: "OK"},
		{SourceLayer: "OBSERVATION", RecordID: "11", SourceSeq: 2, OccurredAtNs: 1003, Side: "DELIVER", Topic: "MSC_PARA_EVENT", ProcessID: 10, ProcessName: "wal", TraceID: "500", SpanID: "123", PayloadSHA256: sha, EnvelopeStatus: "OK"},
		{SourceLayer: "OBSERVATION", RecordID: "12", SourceSeq: 1, OccurredAtNs: 1004, Side: "DELIVER", Topic: "MSC_PARA_EVENT", ProcessID: 11, ProcessName: "csdrl", TraceID: "500", SpanID: "123", PayloadSHA256: sha, EnvelopeStatus: "OK"},
		{SourceLayer: "OBSERVATION", RecordID: "13", SourceSeq: 2, OccurredAtNs: 1005, Side: "DELIVER", Topic: "MSC_PARA_EVENT", ProcessID: 11, ProcessName: "csdrl", TraceID: "500", SpanID: "123", PayloadSHA256: sha, EnvelopeStatus: "OK"},
	}

	rep := BuildCrossSideCorrelations(99, items, "", "")
	if rep.Summary.TotalPubCount != 2 || rep.Summary.TotalDeliverCount != 4 {
		t.Fatalf("must preserve all 2 PUB + 4 DELIVER, got summary=%+v", rep.Summary)
	}
	if rep.Summary.WeakGroupCount != 1 || rep.Summary.ExactGroupCount != 0 {
		t.Fatalf("expected 1 weak ambiguous group, got summary=%+v", rep.Summary)
	}
	if len(rep.Groups) != 1 {
		t.Fatalf("expected 1 group, got %d", len(rep.Groups))
	}
	g := rep.Groups[0]
	if g.Confidence != "WEAK_CANDIDATE" || g.WeakReason != "MULTI_PUB_SAME_KEY" || !g.MultiPubAmbiguous || g.CanAutoMerge {
		t.Fatalf("unexpected multi-pub group metadata: %+v", g)
	}
	if len(g.Pubs) != 2 || len(g.Delivers) != 4 {
		t.Fatalf("expected 2 pubs and 4 delivers kept intact, got %d/%d", len(g.Pubs), len(g.Delivers))
	}
}

func TestBuildCrossSideCorrelations_1PubToNDeliversExactQuad(t *testing.T) {
	sha := "1111111111111111111111111111111111111111111111111111111111111111"
	items := []CrossSideEventItem{
		{SourceLayer: "CONTRACT", RecordID: "100", SourceSeq: 5, OccurredAtNs: 2000, Side: "PUB", Topic: "ESC_PARA_EVENT", ProcessID: 9, ProcessName: "esnc", TraceID: "700", SpanID: "42", PayloadSHA256: sha, EnvelopeStatus: "OK"},
		{SourceLayer: "OBSERVATION", RecordID: "203", SourceSeq: 3, OccurredAtNs: 2003, Side: "DELIVER", Topic: "ESC_PARA_EVENT", ProcessID: 12, ProcessName: "sub", TraceID: "700", SpanID: "42", PayloadSHA256: sha, EnvelopeStatus: "OK"},
		{SourceLayer: "OBSERVATION", RecordID: "201", SourceSeq: 1, OccurredAtNs: 2001, Side: "DELIVER", Topic: "ESC_PARA_EVENT", ProcessID: 12, ProcessName: "sub", TraceID: "700", SpanID: "42", PayloadSHA256: sha, EnvelopeStatus: "OK"},
		{SourceLayer: "CONTRACT", RecordID: "202", SourceSeq: 2, OccurredAtNs: 2002, Side: "DELIVER", Topic: "ESC_PARA_EVENT", ProcessID: 12, ProcessName: "sub", TraceID: "700", SpanID: "42", PayloadSHA256: sha, EnvelopeStatus: "OK"},
	}

	rep := BuildCrossSideCorrelations(101, items, "ESC_PARA_EVENT", "EXACT_QUAD")
	if rep.Summary.ExactGroupCount != 1 || len(rep.Groups) != 1 {
		t.Fatalf("expected 1 EXACT_QUAD group, got %+v", rep)
	}
	g := rep.Groups[0]
	if g.CanAutoMerge || len(g.Pubs) != 1 || len(g.Delivers) != 3 {
		t.Fatalf("expected 1:3 preserved delivers, got %+v", g)
	}
	if g.Delivers[0].SourceSeq != 1 || g.Delivers[1].SourceSeq != 2 || g.Delivers[2].SourceSeq != 3 {
		t.Fatalf("expected delivers ordered by occurred_at/source_seq, got %+v", g.Delivers)
	}
	pubMap, paired := indexCrossSideDeliveriesForContractPubs(&rep)
	if len(pubMap["100"].refs) != 3 || !paired["202"] {
		t.Fatalf("unexpected pub delivery attachment index: pubMap=%+v paired=%+v", pubMap, paired)
	}
}

func TestBuildCrossSideCorrelations_WeakMissingTraceOrTruncatedAndSingleSide(t *testing.T) {
	shaA := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	shaB := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	shaC := "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
	shaD := "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"
	items := []CrossSideEventItem{
		// Missing span -> WEAK_CANDIDATE (never EXACT_QUAD)
		{SourceLayer: "OBSERVATION", RecordID: "1", SourceSeq: 1, OccurredAtNs: 10, Side: "PUB", Topic: "T_NO_SPAN", TraceID: "10", SpanID: "", PayloadSHA256: shaA, EnvelopeStatus: "OK"},
		{SourceLayer: "OBSERVATION", RecordID: "2", SourceSeq: 1, OccurredAtNs: 11, Side: "DELIVER", Topic: "T_NO_SPAN", TraceID: "10", SpanID: "0", PayloadSHA256: shaA, EnvelopeStatus: "OK"},
		// Truncated -> WEAK_CANDIDATE TRUNCATED_PAYLOAD
		{SourceLayer: "OBSERVATION", RecordID: "3", SourceSeq: 1, OccurredAtNs: 20, Side: "PUB", Topic: "T_TRUNC", TraceID: "11", SpanID: "5", PayloadSHA256: shaB, Truncated: true, EnvelopeStatus: "OK"},
		{SourceLayer: "OBSERVATION", RecordID: "4", SourceSeq: 1, OccurredAtNs: 21, Side: "DELIVER", Topic: "T_TRUNC", TraceID: "11", SpanID: "5", PayloadSHA256: shaB, Truncated: true, EnvelopeStatus: "OK"},
		// Decode failed -> WEAK_CANDIDATE DECODE_FAILED
		{SourceLayer: "OBSERVATION", RecordID: "5", SourceSeq: 1, OccurredAtNs: 30, Side: "PUB", Topic: "T_BAD", TraceID: "12", SpanID: "6", PayloadSHA256: shaC, EnvelopeStatus: "DECODE_FAILED"},
		{SourceLayer: "OBSERVATION", RecordID: "6", SourceSeq: 1, OccurredAtNs: 31, Side: "DELIVER", Topic: "T_BAD", TraceID: "12", SpanID: "6", PayloadSHA256: shaC, EnvelopeStatus: "DECODE_FAILED"},
		// Single sides
		{SourceLayer: "CONTRACT", RecordID: "7", SourceSeq: 1, OccurredAtNs: 40, Side: "PUB", Topic: "T_PUB_ONLY", TraceID: "13", SpanID: "7", PayloadSHA256: shaD, EnvelopeStatus: "OK"},
		{SourceLayer: "OBSERVATION", RecordID: "8", SourceSeq: 1, OccurredAtNs: 50, Side: "DELIVER", Topic: "T_REMOTE_PUB", TraceID: "14", SpanID: "8", PayloadSHA256: shaD, EnvelopeStatus: "OK"},
	}

	rep := BuildCrossSideCorrelations(102, items, "", "")
	if rep.Summary.ExactGroupCount != 0 {
		t.Fatalf("none of weak/truncated/decode-failed/single items may become EXACT_QUAD: %+v", rep.Summary)
	}
	if rep.Summary.WeakGroupCount != 3 || rep.Summary.PubOnlyCount != 1 || rep.Summary.DeliverOnlyCount != 1 {
		t.Fatalf("unexpected summary counts: %+v", rep.Summary)
	}
	reasons := make(map[string]string)
	for _, g := range rep.Groups {
		reasons[g.Topic] = g.WeakReason
	}
	if reasons["T_NO_SPAN"] != "MISSING_TRACE_OR_SPAN" || reasons["T_TRUNC"] != "TRUNCATED_PAYLOAD" || reasons["T_BAD"] != "DECODE_FAILED" {
		t.Fatalf("unexpected weak reasons: %+v", reasons)
	}
	// High 32 bits non-zero in spanId must be normalized to empty (ADR-46 V-5)
	if got := normalizeInnerSpanID("4294967296"); got != "" {
		t.Fatalf("expected non-zero high 32-bit spanId normalized empty, got %q", got)
	}
}

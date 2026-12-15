package diff

import (
	"strings"
	"testing"

	"code-contract/models"
	"code-contract/pkg/agentproto"
)

func TestSanitizeTextForPG(t *testing.T) {
	if got := SanitizeTextForPG(""); got != "" {
		t.Fatalf("expected empty string, got %q", got)
	}
	if got := SanitizeTextForPG("abc\x00def\xffghi"); got != "abcdef\uFFFDghi" {
		t.Fatalf("unexpected sanitized text: %q", got)
	}
}

func TestSanitizeJSONForJSONB(t *testing.T) {
	// 1. 清除对象键、嵌套值与数组中的 \u0000，并精确保留 64 位整数不走 float64
	raw := []byte(`{
		"record_id": 9007199254740993,
		"timestamp_ns": 1797312168123456789,
		"service\u0000_name": "SyncControlService\u0000dirty",
		"items": ["ok", "bad\u0000tail", {"nested": "x\u0000y"}],
		"escaped_literal": "\\u0000",
		"ok": true,
		"empty": null
	}`)
	out := string(SanitizeJSONForJSONB(raw, []byte("{}")))
	if strings.Contains(out, `\u0000`) && !strings.Contains(out, `\\u0000`) {
		t.Fatalf("unexpected unescaped u0000 in output: %s", out)
	}
	// 字面 \\u0000 必须保留，不能被误删
	if !strings.Contains(out, `"escaped_literal":"\\u0000"`) {
		t.Fatalf("expected literal \\\\u0000 preserved, got: %s", out)
	}
	// 64 位整数必须无精度丢失
	if !strings.Contains(out, `"record_id":9007199254740993`) {
		t.Fatalf("64-bit record_id precision lost: %s", out)
	}
	if !strings.Contains(out, `"timestamp_ns":1797312168123456789`) {
		t.Fatalf("64-bit timestamp_ns precision lost: %s", out)
	}
	if !strings.Contains(out, `"service_name":"SyncControlServicedirty"`) {
		t.Fatalf("expected NUL stripped from key and value, got: %s", out)
	}
	if !strings.Contains(out, `"badtail"`) || !strings.Contains(out, `"xy"`) {
		t.Fatalf("expected nested/array NUL stripped, got: %s", out)
	}

	// 2. 空输入与非法 JSON 回退至 fallback
	if got := string(SanitizeJSONBytesOrEmptyArray(nil)); got != "[]" {
		t.Fatalf("expected [] fallback for nil, got %q", got)
	}
	if got := string(SanitizeJSONBytesOrEmptyArray([]byte("{invalid"))); got != "[]" {
		t.Fatalf("expected [] fallback for invalid JSON, got %q", got)
	}
	if got := string(SanitizeJSONBytesOrEmptyArray([]byte(`{"a":1} trailing`))); got != "[]" {
		t.Fatalf("expected [] fallback for trailing garbage, got %q", got)
	}
	if got := SanitizeNullableJSONBytes([]byte("{invalid")); got != nil {
		t.Fatalf("expected nil fallback for invalid nullable JSON, got %q", string(got))
	}
}

func TestApplySandboxReportToTaskUpdates_SanitizesDirtyStrings(t *testing.T) {
	updates := map[string]interface{}{
		"csg_sandbox_report": []byte(`{"stale":true}`),
	}
	task := &models.ReplayTask{}
	rep := &agentproto.CSGSandboxReport{
		Strategy:            agentproto.CSGStrategyPassthrough,
		ResolvedCSGEndpoint: "10.0.0.1:8080\x00dirty",
		ResolveSource:       "CSG_SUB\x00x",
		ResolvedDialAddr:    "10.0.0.2:9000\x00",
		ResolvedTransport:   "TCP\x001",
		RegisteredDialAddr:  "10.0.0.3:9000\x00",
		ErrorMessage:        "msg\x00tail\xff",
		AdaptationNote:      "note\x00tail",
	}

	applySandboxReportToTaskUpdates(updates, task, rep)

	rawReport := string(task.CSGSandboxReport)
	if strings.Contains(rawReport, `\u0000`) || strings.ContainsRune(rawReport, 0) {
		t.Fatalf("csg_sandbox_report still contains NUL: %s", rawReport)
	}
	if task.ResolvedCSGEndpoint != "10.0.0.1:8080dirty" || task.ResolveSource != "CSG_SUBx" ||
		task.ResolvedDialAddr != "10.0.0.2:9000" || task.ResolvedTransport != "TCP1" ||
		task.RegisteredDialAddr != "10.0.0.3:9000" {
		t.Fatalf("promoted columns not sanitized: %+v", task)
	}
}

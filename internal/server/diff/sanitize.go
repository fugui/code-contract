package diff

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"

	"gorm.io/datatypes"
)

// SanitizeTextForPG 清除 PostgreSQL TEXT 列拒绝的 NUL 字符，并将非法 UTF-8 序列替换为 U+FFFD
func SanitizeTextForPG(s string) string {
	if s == "" {
		return ""
	}
	return strings.ToValidUTF8(strings.ReplaceAll(s, "\x00", ""), "\uFFFD")
}

// SanitizeJSONForJSONB 递归清除 JSON 对象键、字符串值与数组中的 NUL (\u0000) 及非法 UTF-8 序列。
// 使用 json.Decoder + UseNumber 避免 64 位整数（如 TimestampNs、RecordID）转为 float64 丢失精度；
// 当输入为空或解析/重编码失败时回退至 fallback（若 fallback 为空则返回 nil）。
func SanitizeJSONForJSONB(raw []byte, fallback []byte) []byte {
	if len(bytes.TrimSpace(raw)) == 0 {
		return cloneFallback(fallback)
	}

	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()

	var v any
	if err := dec.Decode(&v); err != nil {
		return cloneFallback(fallback)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return cloneFallback(fallback)
	}

	cleaned := cleanJSONValue(v)
	out, err := json.Marshal(cleaned)
	if err != nil {
		return cloneFallback(fallback)
	}
	return out
}

// SanitizeJSONBytesOrEmptyArray 清洗 JSON 字节用于非空 JSONB 列，失败或空输入回退为 []
func SanitizeJSONBytesOrEmptyArray(raw []byte) datatypes.JSON {
	return datatypes.JSON(SanitizeJSONForJSONB(raw, []byte("[]")))
}

// SanitizeNullableJSONBytes 清洗 JSON 字节用于可空 JSONB 列，失败或空输入返回 nil
func SanitizeNullableJSONBytes(raw []byte) datatypes.JSON {
	out := SanitizeJSONForJSONB(raw, nil)
	if len(out) == 0 {
		return nil
	}
	return datatypes.JSON(out)
}

func cloneFallback(fallback []byte) []byte {
	if len(fallback) == 0 {
		return nil
	}
	cp := make([]byte, len(fallback))
	copy(cp, fallback)
	return cp
}

func cleanJSONValue(v any) any {
	switch val := v.(type) {
	case string:
		return SanitizeTextForPG(val)
	case map[string]any:
		out := make(map[string]any, len(val))
		for k, item := range val {
			out[SanitizeTextForPG(k)] = cleanJSONValue(item)
		}
		return out
	case []any:
		out := make([]any, len(val))
		for i, item := range val {
			out[i] = cleanJSONValue(item)
		}
		return out
	default:
		// json.Number, bool, nil 等标量保持原样
		return v
	}
}

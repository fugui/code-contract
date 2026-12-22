package models

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"code-contract/config"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	EventPayloadFormatProtobuf = "PROTOBUF"
	EventPayloadFormatCStruct  = "C_STRUCT"
	EventPayloadFormatRawBytes = "RAW_BYTES"

	MaxPubsubTopicLen = 63
)

// StructField 描述 C_STRUCT 事件载荷的声明式字段偏移布局 (ADR-46 附录 B.1)
type StructField struct {
	Name          string `json:"name"`
	Type          string `json:"type"`
	Offset        int    `json:"offset"`
	Size          int    `json:"size,omitempty"`
	IsCorrelation bool   `json:"is_correlation,omitempty"`
}

// ContractEventCatalog 事件目录表 (contract_event_catalogs, ADR-46 D5/D7)
// 包含两条互斥条件唯一索引：
//   - UNIQUE (product_id, version_id, topic) WHERE is_dynamic = false
//   - UNIQUE (product_id, version_id, topic_pattern) WHERE is_dynamic = true
type ContractEventCatalog struct {
	ID                   uint64         `gorm:"primaryKey;autoIncrement" json:"id"`
	ProductID            uint           `gorm:"not null;default:0;index:idx_contract_ec_product" json:"product_id"`
	VersionID            uint           `gorm:"not null;default:0;index:idx_contract_ec_version" json:"version_id"`
	Topic                string         `gorm:"size:64;not null;default:''" json:"topic"`
	IsDynamic            bool           `gorm:"not null;default:false" json:"is_dynamic"`
	TopicPattern         string         `gorm:"size:128;not null;default:''" json:"topic_pattern"`
	PayloadFormat        string         `gorm:"size:24;not null;default:'RAW_BYTES'" json:"payload_format"`
	PayloadType          string         `gorm:"size:256;not null;default:''" json:"payload_type"`
	ProtoFile            string         `gorm:"size:512;not null;default:''" json:"proto_file"`
	StructSize           int            `gorm:"not null;default:0" json:"struct_size"`
	StructLayout         datatypes.JSON `gorm:"type:jsonb;not null;default:'[]'" json:"struct_layout"`
	DecodeEnabled        bool           `gorm:"not null;default:true" json:"decode_enabled"`
	StatefulHint         bool           `gorm:"not null;default:false" json:"stateful_hint"`
	CorrelationFieldHint string         `gorm:"size:128;not null;default:''" json:"correlation_field_hint"`
	PublishersHint       datatypes.JSON `gorm:"type:jsonb;not null;default:'[]'" json:"publishers_hint"`
	SubscribersHint      datatypes.JSON `gorm:"type:jsonb;not null;default:'[]'" json:"subscribers_hint"`
	Description          string         `gorm:"type:text;not null;default:''" json:"description"`
	CatalogSHA256        string         `gorm:"size:64;not null;default:''" json:"catalog_sha256"`
	ManifestSHA256       string         `gorm:"size:64;not null;default:''" json:"manifest_sha256"`
	SourceRefs           datatypes.JSON `gorm:"type:jsonb;not null;default:'[]'" json:"source_refs"`
	CreatedBy            uint           `gorm:"not null;default:0" json:"created_by"`
	UpdatedBy            uint           `gorm:"not null;default:0" json:"updated_by"`
	CreatedAt            time.Time      `json:"created_at"`
	UpdatedAt            time.Time      `json:"updated_at"`
}

func (ContractEventCatalog) TableName() string {
	return config.TablePrefix + "event_catalogs"
}

// CStructFieldByteSize 返回 C_STRUCT 字段类型占用字节数；变长类型 (bytes/string) 须显式传入正整数 size。
func CStructFieldByteSize(fieldType string, explicitSize int) (int, error) {
	switch fieldType {
	case "uint8", "int8":
		if explicitSize > 0 && explicitSize != 1 {
			return 0, fmt.Errorf("字段类型 %s 固定占用 1 字节，不允许指定 size=%d", fieldType, explicitSize)
		}
		return 1, nil
	case "uint16_le", "int16_le", "uint16_be", "int16_be":
		if explicitSize > 0 && explicitSize != 2 {
			return 0, fmt.Errorf("字段类型 %s 固定占用 2 字节，不允许指定 size=%d", fieldType, explicitSize)
		}
		return 2, nil
	case "uint32_le", "int32_le", "uint32_be", "int32_be", "float32_le":
		if explicitSize > 0 && explicitSize != 4 {
			return 0, fmt.Errorf("字段类型 %s 固定占用 4 字节，不允许指定 size=%d", fieldType, explicitSize)
		}
		return 4, nil
	case "uint64_le", "int64_le", "uint64_be", "int64_be", "float64_le":
		if explicitSize > 0 && explicitSize != 8 {
			return 0, fmt.Errorf("字段类型 %s 固定占用 8 字节，不允许指定 size=%d", fieldType, explicitSize)
		}
		return 8, nil
	case "bytes", "string":
		if explicitSize <= 0 {
			return 0, fmt.Errorf("字段类型 %s 必须指定正整数 size", fieldType)
		}
		return explicitSize, nil
	default:
		return 0, fmt.Errorf("不支持的 C_STRUCT 字段类型: %q", fieldType)
	}
}

// ValidateCStructLayout 静态校验 C_STRUCT 结构体总大小与全部字段偏移不越界 (ADR-46 D7 / 附录 B.1)
func ValidateCStructLayout(structSize int, layout []StructField) error {
	if structSize <= 0 {
		return fmt.Errorf("C_STRUCT 必须指定大于 0 的 struct_size")
	}
	if len(layout) == 0 {
		return fmt.Errorf("C_STRUCT 必须提供至少一个 struct_layout 字段")
	}
	seenNames := make(map[string]bool, len(layout))
	for i, f := range layout {
		name := strings.TrimSpace(f.Name)
		if name == "" {
			return fmt.Errorf("struct_layout[%d] 缺少字段名 name", i)
		}
		if seenNames[name] {
			return fmt.Errorf("struct_layout 存在重复字段名 %q", name)
		}
		seenNames[name] = true
		if f.Offset < 0 {
			return fmt.Errorf("struct_layout 字段 %q 的 offset=%d 不能为负数", name, f.Offset)
		}
		sz, err := CStructFieldByteSize(strings.TrimSpace(f.Type), f.Size)
		if err != nil {
			return fmt.Errorf("struct_layout 字段 %q 校验失败: %w", name, err)
		}
		if f.Offset+sz > structSize {
			return fmt.Errorf("struct_layout 字段 %q (offset=%d, size=%d) 超出 struct_size=%d", name, f.Offset, sz, structSize)
		}
	}
	return nil
}

// ValidateEventCatalogEntry 校验事件目录条目的基础约束（topic 长度/互斥/格式/C_STRUCT 边界）
func ValidateEventCatalogEntry(c *ContractEventCatalog) error {
	if c == nil {
		return fmt.Errorf("事件目录条目不能为空")
	}
	c.Topic = strings.TrimSpace(c.Topic)
	c.TopicPattern = strings.TrimSpace(c.TopicPattern)
	c.PayloadFormat = strings.ToUpper(strings.TrimSpace(c.PayloadFormat))
	c.PayloadType = strings.TrimSpace(c.PayloadType)
	c.ProtoFile = strings.TrimSpace(c.ProtoFile)
	c.CorrelationFieldHint = strings.TrimSpace(c.CorrelationFieldHint)

	if c.IsDynamic {
		if c.Topic != "" {
			return fmt.Errorf("动态模板 (is_dynamic=true) 不允许同时填写 topic")
		}
		if c.TopicPattern == "" || len(c.TopicPattern) > 128 || strings.ContainsRune(c.TopicPattern, 0) {
			return fmt.Errorf("动态模板必须提供有效 topic_pattern (1~128 字节且不含 NUL)")
		}
	} else {
		if c.TopicPattern != "" {
			return fmt.Errorf("精确主题 (is_dynamic=false) 不允许同时填写 topic_pattern")
		}
		if c.Topic == "" || len(c.Topic) > MaxPubsubTopicLen || strings.ContainsRune(c.Topic, 0) {
			return fmt.Errorf("topic 不能为空，长度不得超过 %d 字节且不能包含 NUL", MaxPubsubTopicLen)
		}
	}

	switch c.PayloadFormat {
	case EventPayloadFormatProtobuf:
		if c.PayloadType == "" {
			return fmt.Errorf("PROTOBUF 格式必须提供 payload_type")
		}
	case EventPayloadFormatCStruct:
		if c.PayloadType == "" {
			return fmt.Errorf("C_STRUCT 格式必须提供 payload_type")
		}
		var layout []StructField
		if len(c.StructLayout) > 0 {
			if err := json.Unmarshal(c.StructLayout, &layout); err != nil {
				return fmt.Errorf("解析 struct_layout 失败: %w", err)
			}
		}
		if err := ValidateCStructLayout(c.StructSize, layout); err != nil {
			return err
		}
		if c.CorrelationFieldHint != "" {
			foundCorr := false
			for _, f := range layout {
				if strings.TrimSpace(f.Name) == c.CorrelationFieldHint && f.IsCorrelation {
					foundCorr = true
					break
				}
			}
			if !foundCorr {
				return fmt.Errorf("C_STRUCT 的 correlation_field (%s) 必须对应 struct_layout 中 is_correlation=true 的字段", c.CorrelationFieldHint)
			}
		}
	case EventPayloadFormatRawBytes:
		// RAW_BYTES allows empty payload_type
	default:
		return fmt.Errorf("不支持的 payload_format: %q，仅支持 PROTOBUF / C_STRUCT / RAW_BYTES", c.PayloadFormat)
	}
	return nil
}

// ComputeCatalogSHA256 计算单条事件目录核心解码定义的规范 SHA-256 指纹 (ADR-46 D5.2)
func ComputeCatalogSHA256(c ContractEventCatalog) string {
	var layout []StructField
	if len(c.StructLayout) > 0 {
		_ = json.Unmarshal(c.StructLayout, &layout)
	}
	canonical := map[string]any{
		"topic":                  strings.TrimSpace(c.Topic),
		"is_dynamic":             c.IsDynamic,
		"topic_pattern":          strings.TrimSpace(c.TopicPattern),
		"payload_format":         strings.ToUpper(strings.TrimSpace(c.PayloadFormat)),
		"payload_type":           strings.TrimSpace(c.PayloadType),
		"proto_file":             strings.TrimSpace(c.ProtoFile),
		"struct_size":            c.StructSize,
		"struct_layout":          layout,
		"correlation_field_hint": strings.TrimSpace(c.CorrelationFieldHint),
	}
	b, _ := marshalCanonicalJSON(canonical)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// ComputeCanonicalManifestSHA256 按 ADR-46 附录 B.1 规范计算 EventCatalogManifest SHA-256：
// 排除顶层 manifest_sha256 字段、对象键按字典序排序、保留数组顺序、无多余空白的 UTF-8 JSON。
func ComputeCanonicalManifestSHA256(rawManifest []byte) (string, error) {
	var parsed any
	dec := json.NewDecoder(strings.NewReader(string(rawManifest)))
	dec.UseNumber()
	if err := dec.Decode(&parsed); err != nil {
		return "", fmt.Errorf("解析清单 JSON 失败: %w", err)
	}
	obj, ok := parsed.(map[string]any)
	if !ok {
		return "", fmt.Errorf("清单顶层必须为 JSON 对象")
	}
	filtered := make(map[string]any, len(obj))
	for k, v := range obj {
		if k == "manifest_sha256" {
			continue
		}
		filtered[k] = v
	}
	canonical, err := marshalCanonicalJSON(filtered)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(canonical)
	return hex.EncodeToString(sum[:]), nil
}

// marshalCanonicalJSON 按字典序排列对象键、保留数组顺序、无多余空白序列化为紧凑 UTF-8 JSON
func marshalCanonicalJSON(v any) ([]byte, error) {
	var buf strings.Builder
	if err := writeCanonicalJSON(&buf, v); err != nil {
		return nil, err
	}
	return []byte(buf.String()), nil
}

func writeCanonicalJSON(buf *strings.Builder, v any) error {
	switch val := v.(type) {
	case nil:
		buf.WriteString("null")
	case map[string]any:
		keys := make([]string, 0, len(val))
		for k := range val {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		buf.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				buf.WriteByte(',')
			}
			kb, _ := json.Marshal(k)
			buf.Write(kb)
			buf.WriteByte(':')
			if err := writeCanonicalJSON(buf, val[k]); err != nil {
				return err
			}
		}
		buf.WriteByte('}')
	case []any:
		buf.WriteByte('[')
		for i, elem := range val {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := writeCanonicalJSON(buf, elem); err != nil {
				return err
			}
		}
		buf.WriteByte(']')
	case []StructField:
		// Normalize via generic JSON round-trip to sort struct field keys canonically
		raw, err := json.Marshal(val)
		if err != nil {
			return err
		}
		var generic any
		dec := json.NewDecoder(strings.NewReader(string(raw)))
		dec.UseNumber()
		if err := dec.Decode(&generic); err != nil {
			return err
		}
		return writeCanonicalJSON(buf, generic)
	case json.Number:
		buf.WriteString(val.String())
	default:
		b, err := json.Marshal(val)
		if err != nil {
			return err
		}
		buf.Write(b)
	}
	return nil
}

// UpsertEventCatalog 按两条互斥条件唯一索引幂等 Upsert 事件目录项 (ADR-46 D5.2)
func UpsertEventCatalog(db *gorm.DB, item *ContractEventCatalog) error {
	if db == nil {
		return fmt.Errorf("事件目录存储未就绪")
	}
	if err := ValidateEventCatalogEntry(item); err != nil {
		return err
	}
	if len(item.StructLayout) == 0 {
		item.StructLayout = datatypes.JSON(`[]`)
	}
	if len(item.PublishersHint) == 0 {
		item.PublishersHint = datatypes.JSON(`[]`)
	}
	if len(item.SubscribersHint) == 0 {
		item.SubscribersHint = datatypes.JSON(`[]`)
	}
	if len(item.SourceRefs) == 0 {
		item.SourceRefs = datatypes.JSON(`[]`)
	}
	item.CatalogSHA256 = ComputeCatalogSHA256(*item)
	now := time.Now()
	if item.CreatedAt.IsZero() {
		item.CreatedAt = now
	}
	item.UpdatedAt = now

	var conflict clause.OnConflict
	if item.IsDynamic {
		conflict = clause.OnConflict{
			Columns: []clause.Column{
				{Name: "product_id"},
				{Name: "version_id"},
				{Name: "topic_pattern"},
			},
			TargetWhere: clause.Where{
				Exprs: []clause.Expression{clause.Expr{SQL: "is_dynamic = true"}},
			},
		}
	} else {
		conflict = clause.OnConflict{
			Columns: []clause.Column{
				{Name: "product_id"},
				{Name: "version_id"},
				{Name: "topic"},
			},
			TargetWhere: clause.Where{
				Exprs: []clause.Expression{clause.Expr{SQL: "is_dynamic = false"}},
			},
		}
	}
	conflict.DoUpdates = clause.AssignmentColumns([]string{
		"payload_format",
		"payload_type",
		"proto_file",
		"struct_size",
		"struct_layout",
		"decode_enabled",
		"stateful_hint",
		"correlation_field_hint",
		"publishers_hint",
		"subscribers_hint",
		"description",
		"catalog_sha256",
		"manifest_sha256",
		"source_refs",
		"updated_by",
		"updated_at",
	})
	return db.Clauses(conflict).Create(item).Error
}

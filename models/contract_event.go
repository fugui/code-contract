package models

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"code-contract/config"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

const (
	EventSidePub     = "PUB"
	EventSideDeliver = "DELIVER"

	EventBindingStatusDraft    = "DRAFT"
	EventBindingStatusEnabled  = "ENABLED"
	EventBindingStatusDisabled = "DISABLED"

	DefaultTopicMSCParaEvent             = "MSC_PARA_EVENT"
	DefaultTopicESCParaEvent             = "ESC_PARA_EVENT"
	DefaultActionResultSchema            = "SCActionResultAvailableMsg"
	DefaultActionResultPayloadLen        = 16
	DefaultActionResultCorrelationField  = "actionId"
	DefaultActionResultCorrelationOffset = 8
	MaxEntryOperationLen                 = 512
)

// IntPtr 返回 int 指针，用于区分合法偏移 0 与未设置 nil (ADR-46 D7)
func IntPtr(v int) *int { return &v }

// ContractEventRecord 契约事件按日物理分区记录表 (contract_event_records, ADR-42 D3)
// 主键为 (id, occurred_at)，按 occurred_at 执行 PostgreSQL PARTITION BY RANGE (occurred_at)。
type ContractEventRecord struct {
	ID                     uint64         `gorm:"column:id;primaryKey;autoIncrement" json:"id"`
	OccurredAt             time.Time      `gorm:"column:occurred_at;primaryKey;not null" json:"occurred_at"`
	ProductID              uint           `gorm:"column:product_id;not null;default:0" json:"product_id"`
	SessionID              uint64         `gorm:"column:session_id;not null" json:"session_id"`
	Topic                  string         `gorm:"column:topic;size:64;not null" json:"topic"`
	Side                   string         `gorm:"column:side;size:16;not null" json:"side"`
	PayloadBytes           []byte         `gorm:"column:payload_bytes;type:bytea;not null" json:"-"`
	PayloadSHA256          string         `gorm:"column:payload_sha256;size:64;not null" json:"payload_sha256"`
	PayloadJSON            datatypes.JSON `gorm:"column:payload_json;type:jsonb;not null;default:'{}'" json:"payload_json"`
	TraceID                string         `gorm:"column:trace_id;size:32;not null;default:''" json:"trace_id"`
	SpanID                 string         `gorm:"column:span_id;size:32;not null;default:''" json:"span_id"`
	FatherSpanID           string         `gorm:"column:father_span_id;size:32;not null;default:''" json:"father_span_id"`
	Correlation            datatypes.JSON `gorm:"column:correlation;type:jsonb;not null;default:'{}'" json:"correlation"`
	PID                     uint32         `gorm:"column:pid;not null;default:0" json:"pid"`
	UID                     uint32         `gorm:"column:uid;not null;default:0" json:"uid"`
	ProcessName             string         `gorm:"column:process_name;size:128;not null;default:''" json:"process_name"`
	TenantRoot              string         `gorm:"column:tenant_root;size:256;not null;default:''" json:"tenant_root"`
	SourceSeq               uint64         `gorm:"column:source_seq;not null;default:0" json:"source_seq"`
	PublisherArchProcessID  uint64         `gorm:"not null;default:0" json:"publisher_arch_process_id"`
	SubscriberArchProcessID uint64         `gorm:"column:subscriber_arch_process_id;not null;default:0" json:"subscriber_arch_process_id"`
	BindingIDs              datatypes.JSON `gorm:"type:jsonb;not null;default:'[]'" json:"binding_ids,omitempty"`
	ProcessID               uint64         `gorm:"not null;default:0" json:"process_id"`
	BindingID               *uint64        `gorm:"column:binding_id" json:"binding_id,omitempty"`
}

func (r ContractEventRecord) AppliesTo(id uint64) bool {
	if r.BindingID != nil {
		return *r.BindingID == id
	}
	var ids []uint64
	if len(r.BindingIDs) > 0 && json.Unmarshal(r.BindingIDs, &ids) != nil {
		return false
	}
	for _, v := range ids {
		if v == id {
			return true
		}
	}
	return false
}
func (ContractEventRecord) TableName() string { return config.TablePrefix + "event_records" }

// ContractEventBinding 契约事件归因与因果关联绑定表 (contract_event_bindings, ADR-42 D4 / ADR-46 D7)
type ContractEventBinding struct {
	entryInstances        []string
	scopeConflict         bool
	ID                    uint64    `gorm:"primaryKey;autoIncrement" json:"id"`
	ProductID             uint      `gorm:"not null;default:0;index:idx_contract_eb_product" json:"product_id"`
	VersionID             uint      `gorm:"not null;default:0;index:idx_contract_eb_version" json:"version_id"`
	Topic                 string    `gorm:"size:64;not null;index:idx_contract_eb_topic" json:"topic"`
	CorrelationField      string    `gorm:"size:64;not null;default:''" json:"correlation_field"`
	CorrelationOffset     *int      `gorm:"column:correlation_offset" json:"correlation_offset"`
	PayloadSchema         string    `gorm:"size:128;not null;default:''" json:"payload_schema"`
	DependencyGroup       string    `gorm:"size:128;not null;default:''" json:"dependency_group,omitempty"`
	ControllerRole        string    `gorm:"size:128;not null;default:''" json:"controller_role,omitempty"`
	ControllerServiceName string    `gorm:"size:128;not null;default:''" json:"controller_service_name,omitempty"`
	PublisherArg          string    `gorm:"size:160;not null;default:''" json:"publisher_arg,omitempty"`
	PublisherProcessID    *uint64   `gorm:"index:idx_contract_eb_pub_proc" json:"publisher_process_id,omitempty"`
	SubscriberProcessID   *uint64   `gorm:"index:idx_contract_eb_sub_proc" json:"subscriber_process_id,omitempty"`
	EntryServiceName      string    `gorm:"size:128;not null;default:''" json:"entry_service_name"`
	EntryOperation        string    `gorm:"size:512;not null;default:''" json:"entry_operation"`
	Status                string    `gorm:"size:16;not null;default:'ENABLED'" json:"status"`
	Stateful              bool      `gorm:"not null" json:"stateful"`
	Enabled               bool      `gorm:"not null" json:"enabled"`
	InjectEnabled         bool      `gorm:"not null;default:false" json:"inject_enabled"`
	CatalogID             *uint64   `gorm:"column:catalog_id;index:idx_contract_eb_catalog" json:"catalog_id,omitempty"`
	LockedCatalogSHA256   string    `gorm:"column:locked_catalog_sha256;size:64;not null;default:''" json:"locked_catalog_sha256,omitempty"`
	Description           string    `gorm:"type:text" json:"description"`
	CreatedBy             uint      `gorm:"not null;default:0" json:"created_by"`
	UpdatedBy             uint      `gorm:"not null;default:0" json:"updated_by"`
	CreatedAt             time.Time `json:"created_at"`
	UpdatedAt             time.Time `json:"updated_at"`
}

func (ContractEventBinding) TableName() string { return config.TablePrefix + "event_bindings" }

// IsDraft 判断绑定是否处于未审核草稿态（不参与 EffectiveEventBindings 且不得遮蔽全局有效项）。
func (b ContractEventBinding) IsDraft() bool {
	return strings.EqualFold(strings.TrimSpace(b.Status), EventBindingStatusDraft)
}

// EffectiveStatus 返回规范化后的绑定生效态 (DRAFT / ENABLED / DISABLED)。
func (b ContractEventBinding) EffectiveStatus() string {
	switch strings.ToUpper(strings.TrimSpace(b.Status)) {
	case EventBindingStatusDraft:
		return EventBindingStatusDraft
	case EventBindingStatusDisabled:
		return EventBindingStatusDisabled
	case EventBindingStatusEnabled:
		if !b.Enabled {
			return EventBindingStatusDisabled
		}
		return EventBindingStatusEnabled
	default:
		if b.Enabled {
			return EventBindingStatusEnabled
		}
		return EventBindingStatusDisabled
	}
}

// IsEffectiveEnabled 判断绑定是否处于生效启用态。
func (b ContractEventBinding) IsEffectiveEnabled() bool {
	return b.EffectiveStatus() == EventBindingStatusEnabled
}

// CorrelationOffsetValue 返回 (偏移量, 是否已设置)，用于区分合法偏移 0 与未设置 nil。
func (b ContractEventBinding) CorrelationOffsetValue() (int, bool) {
	if b.CorrelationOffset == nil {
		return 0, false
	}
	return *b.CorrelationOffset, true
}

// SameCorrelationOffset 判断两个绑定的关联偏移是否一致（nil 仅等于 nil，0 仅等于 0）。
func (b ContractEventBinding) SameCorrelationOffset(other ContractEventBinding) bool {
	if b.CorrelationOffset == nil || other.CorrelationOffset == nil {
		return b.CorrelationOffset == nil && other.CorrelationOffset == nil
	}
	return *b.CorrelationOffset == *other.CorrelationOffset
}

// ValidateInjectGuard 校验 ADR-46 D7 四态解耦与 inject_enabled × stateful 组合门禁。
func (b ContractEventBinding) ValidateInjectGuard() error {
	if !b.InjectEnabled {
		return nil
	}
	if b.IsDraft() {
		return fmt.Errorf("草稿态 (DRAFT) 绑定不允许开启重放注入 (inject_enabled)")
	}
	if !b.IsEffectiveEnabled() {
		return fmt.Errorf("未启用 (DISABLED) 绑定不允许开启重放注入 (inject_enabled)")
	}
	if !b.Stateful {
		return fmt.Errorf("B 类无前置通知型事件 (stateful=false) 禁止开启重放注入 (inject_enabled)，须待 M46-C2 新机制启用")
	}
	if strings.TrimSpace(b.CorrelationField) == "" {
		return fmt.Errorf("A 类有状态事件开启重放注入必须配置非空 correlation_field")
	}
	if strings.EqualFold(strings.TrimSpace(b.PayloadSchema), DefaultActionResultSchema) {
		off, ok := b.CorrelationOffsetValue()
		if !ok || off < 0 || off+4 > DefaultActionResultPayloadLen {
			return fmt.Errorf("SCActionResultAvailableMsg 开启重放注入必须配置合法 correlation_offset (0..12)")
		}
	}
	return nil
}

// BeforeCreate 保证 Status/Enabled/InjectEnabled 在入库时语义一致。
func (b *ContractEventBinding) BeforeCreate(_ *gorm.DB) error {
	st := strings.ToUpper(strings.TrimSpace(b.Status))
	switch st {
	case EventBindingStatusDraft:
		b.Status = EventBindingStatusDraft
		b.Enabled = false
		b.InjectEnabled = false
	case EventBindingStatusDisabled:
		b.Status = EventBindingStatusDisabled
		b.Enabled = false
		b.InjectEnabled = false
	case EventBindingStatusEnabled:
		b.Status = EventBindingStatusEnabled
		b.Enabled = true
	default:
		if b.Enabled {
			b.Status = EventBindingStatusEnabled
		} else {
			b.Status = EventBindingStatusDisabled
			b.InjectEnabled = false
		}
	}
	return nil
}

// DefaultContractEventBindingTemplates 返回 ADR-42 首批同构兄弟绑定模板（MSC_PARA_EVENT 与 ESC_PARA_EVENT）
func DefaultContractEventBindingTemplates() []ContractEventBinding {
	return []ContractEventBinding{
		{
			Topic:             DefaultTopicMSCParaEvent,
			CorrelationField:  DefaultActionResultCorrelationField,
			CorrelationOffset: IntPtr(DefaultActionResultCorrelationOffset),
			PayloadSchema:     DefaultActionResultSchema,
			EntryOperation:    "",
			Status:            EventBindingStatusEnabled,
			Stateful:          true,
			Enabled:           true,
			InjectEnabled:     true,
			Description:       "测量端 SC 异步动作结果契约事件 (MSC_PARA_EVENT)",
		},
		{
			Topic:             DefaultTopicESCParaEvent,
			CorrelationField:  DefaultActionResultCorrelationField,
			CorrelationOffset: IntPtr(DefaultActionResultCorrelationOffset),
			PayloadSchema:     DefaultActionResultSchema,
			EntryOperation:    "",
			Status:            EventBindingStatusEnabled,
			Stateful:          true,
			Enabled:           true,
			InjectEnabled:     true,
			Description:       "曝光端 SC 异步动作结果契约事件 (ESC_PARA_EVENT)",
		},
	}
}

// ParseSCActionResultAvailableMsg 按 ADR-42 16B 精确布局解析 SCActionResultAvailableMsg：
// errorCode: 8B LE uint64 @0, actionId: 4B LE int32 @8, isCancelled: 4B LE int32 @12
func ParseSCActionResultAvailableMsg(raw []byte) (errorCode uint64, actionID int32, isCancelled int32, err error) {
	if len(raw) != DefaultActionResultPayloadLen {
		return 0, 0, 0, fmt.Errorf("models: invalid SCActionResultAvailableMsg length %d, want %d", len(raw), DefaultActionResultPayloadLen)
	}
	errorCode = binary.LittleEndian.Uint64(raw[0:8])
	actionID = int32(binary.LittleEndian.Uint32(raw[8:12]))
	isCancelled = int32(binary.LittleEndian.Uint32(raw[12:16]))
	return errorCode, actionID, isCancelled, nil
}

// BuildEventCorrelation 按绑定配置提取契约事件关联键与结构化载荷 JSON
func BuildEventCorrelation(raw []byte, field string, offset int, schema string) (map[string]any, map[string]any, error) {
	corr := make(map[string]any)
	payloadJSON := make(map[string]any)
	field = strings.TrimSpace(field)
	if field == "" {
		field = DefaultActionResultCorrelationField
	}

	if strings.EqualFold(strings.TrimSpace(schema), DefaultActionResultSchema) || (len(raw) == DefaultActionResultPayloadLen && offset == DefaultActionResultCorrelationOffset) {
		errCode, actionID, isCancelled, err := ParseSCActionResultAvailableMsg(raw)
		if err != nil {
			return nil, nil, err
		}
		corr[field] = actionID
		payloadJSON["errorCode"] = errCode
		payloadJSON["actionId"] = actionID
		payloadJSON["isCancelled"] = isCancelled
		return corr, payloadJSON, nil
	}

	if offset < 0 || offset+4 > len(raw) {
		return nil, nil, fmt.Errorf("models: payload length %d too short for correlation offset %d", len(raw), offset)
	}
	val := int32(binary.LittleEndian.Uint32(raw[offset : offset+4]))
	corr[field] = val
	payloadJSON[field] = val
	return corr, payloadJSON, nil
}

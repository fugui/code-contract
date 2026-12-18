package models

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"code-contract/config"
	"gorm.io/datatypes"
)

const (
	EventSidePub     = "PUB"
	EventSideDeliver = "DELIVER"

	DefaultTopicMSCParaEvent             = "MSC_PARA_EVENT"
	DefaultTopicESCParaEvent             = "ESC_PARA_EVENT"
	DefaultActionResultSchema            = "SCActionResultAvailableMsg"
	DefaultActionResultPayloadLen        = 16
	DefaultActionResultCorrelationField  = "actionId"
	DefaultActionResultCorrelationOffset = 8
	DefaultActionResultEntryOp           = "WALGetResultPeriodicScanA"
)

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
	PID                    uint32         `gorm:"column:pid;not null;default:0" json:"pid"`
	UID                    uint32         `gorm:"column:uid;not null;default:0" json:"uid"`
	ProcessName            string         `gorm:"column:process_name;size:128;not null;default:''" json:"process_name"`
	TenantRoot             string         `gorm:"column:tenant_root;size:256;not null;default:''" json:"tenant_root"`
	PublisherArchProcessID uint64         `gorm:"not null;default:0" json:"publisher_arch_process_id"`
	BindingIDs             datatypes.JSON `gorm:"type:jsonb;not null;default:'[]'" json:"binding_ids,omitempty"`
	ProcessID              uint64         `gorm:"not null;default:0" json:"process_id"`
	BindingID              *uint64        `gorm:"column:binding_id" json:"binding_id,omitempty"`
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

// ContractEventBinding 契约事件归因与因果关联绑定表 (contract_event_bindings, ADR-42 D4)
type ContractEventBinding struct {
	entryInstances        []string
	scopeConflict         bool
	ID                    uint64    `gorm:"primaryKey;autoIncrement" json:"id"`
	ProductID             uint      `gorm:"not null;default:0;index:idx_contract_eb_product" json:"product_id"`
	VersionID             uint      `gorm:"not null;default:0;index:idx_contract_eb_version" json:"version_id"`
	Topic                 string    `gorm:"size:64;not null;index:idx_contract_eb_topic" json:"topic"`
	CorrelationField      string    `gorm:"size:64;not null;default:'actionId'" json:"correlation_field"`
	CorrelationOffset     int       `gorm:"not null;default:8" json:"correlation_offset"`
	PayloadSchema         string    `gorm:"size:128;not null;default:'SCActionResultAvailableMsg'" json:"payload_schema"`
	DependencyGroup       string    `gorm:"size:128;not null;default:''" json:"dependency_group,omitempty"`
	ControllerRole        string    `gorm:"size:128;not null;default:''" json:"controller_role,omitempty"`
	ControllerServiceName string    `gorm:"size:128;not null;default:''" json:"controller_service_name,omitempty"`
	PublisherArg          string    `gorm:"size:160;not null;default:''" json:"publisher_arg,omitempty"`
	PublisherProcessID    *uint64   `gorm:"index:idx_contract_eb_pub_proc" json:"publisher_process_id,omitempty"`
	SubscriberProcessID   *uint64   `gorm:"index:idx_contract_eb_sub_proc" json:"subscriber_process_id,omitempty"`
	EntryServiceName      string    `gorm:"size:128;not null;default:''" json:"entry_service_name"`
	EntryOperation        string    `gorm:"size:128;not null;default:''" json:"entry_operation"`
	Stateful              bool      `gorm:"not null" json:"stateful"`
	Enabled               bool      `gorm:"not null" json:"enabled"`
	Description           string    `gorm:"type:text" json:"description"`
	CreatedBy             uint      `gorm:"not null;default:0" json:"created_by"`
	UpdatedBy             uint      `gorm:"not null;default:0" json:"updated_by"`
	CreatedAt             time.Time `json:"created_at"`
	UpdatedAt             time.Time `json:"updated_at"`
}

func (ContractEventBinding) TableName() string { return config.TablePrefix + "event_bindings" }

// DefaultContractEventBindingTemplates 返回 ADR-42 首批同构兄弟绑定模板（MSC_PARA_EVENT 与 ESC_PARA_EVENT）
func DefaultContractEventBindingTemplates() []ContractEventBinding {
	return []ContractEventBinding{
		{
			Topic:             DefaultTopicMSCParaEvent,
			CorrelationField:  DefaultActionResultCorrelationField,
			CorrelationOffset: DefaultActionResultCorrelationOffset,
			PayloadSchema:     DefaultActionResultSchema,
			EntryOperation:    DefaultActionResultEntryOp,
			Stateful:          true,
			Enabled:           true,
			Description:       "测量端 SC 异步动作结果契约事件 (MSC_PARA_EVENT -> WALGetResultPeriodicScanA)",
		},
		{
			Topic:             DefaultTopicESCParaEvent,
			CorrelationField:  DefaultActionResultCorrelationField,
			CorrelationOffset: DefaultActionResultCorrelationOffset,
			PayloadSchema:     DefaultActionResultSchema,
			EntryOperation:    DefaultActionResultEntryOp,
			Stateful:          true,
			Enabled:           true,
			Description:       "曝光端 SC 异步动作结果契约事件 (ESC_PARA_EVENT -> WALGetResultPeriodicScanA)",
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

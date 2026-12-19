package agentproto

import (
	"encoding/json"
	"fmt"
	"time"
)

const (
	// ErrCodeEventTargetPIDExited 仅用于指定进程已经不存在的自检响应。
	ErrCodeEventTargetPIDExited = "EVENT_TARGET_PID_EXITED"

	// PubsubMountPointProduceOneWay ADR-42 D1 发布侧唯一主挂载符号
	PubsubMountPointProduceOneWay = "PUBSUB_ProduceDataOneWay"

	// EventTraceStatus* 事件重放注入轨迹状态（不新增 ResultStatus 枚举）
	EventTraceStatusInjected            = "injected"
	EventTraceStatusConsumed            = "consumed"
	EventTraceStatusInjectedNotConsumed = "injected_not_consumed"
	EventTraceStatusInjectDisabled      = "inject_disabled"
	EventTraceStatusInjectFailed        = "inject_failed"
)

// EventTargetError 保留原请求的 PID，防止把其他进程的退出信号用于重选目标。
type EventTargetError struct {
	Code string `json:"code"`
	PID  uint32 `json:"pid"`
}

// ContractEventCapability 握手响应中的契约事件通道就绪声明（不占用 ADR-22 Cap* 位图）
type ContractEventCapability struct {
	TargetFilter bool     `json:"target_filter"`
	Supported    bool     `json:"supported"`
	ProbeReady   bool     `json:"probe_ready"`
	InjectReady  bool     `json:"inject_ready"`
	MountPoints  []string `json:"mount_points"`
	Detail       string   `json:"detail,omitempty"`
}

// ContractEventFrame WebSocket 0x09 契约事件上行采集帧载荷
type ContractEventFrame struct {
	BindingIDs       []uint64 `json:"binding_ids,omitempty"`
	Topic            string   `json:"topic"`
	Side             string   `json:"side"` // "PUB" | "DELIVER"
	RawDataWithTrace []byte   `json:"raw_data_with_trace"`
	PayloadBytes     []byte   `json:"payload_bytes,omitempty"`
	TraceID          uint64   `json:"trace_id,omitempty"`
	SpanID           uint64   `json:"span_id,omitempty"`
	FatherSpanID     uint64   `json:"father_span_id,omitempty"`
	PID              uint32   `json:"pid"`
	TID              uint32   `json:"tid,omitempty"`
	ProcessName      string   `json:"process_name,omitempty"`
	TenantRoot       string   `json:"tenant_root,omitempty"`
	UID              uint32   `json:"uid,omitempty"`
	Truncated        bool     `json:"truncated,omitempty"`
	OrigLen          uint32   `json:"orig_len,omitempty"`
	CapturedAtNs     int64    `json:"captured_at_ns"`
}

// EventInjectionPlan 重放期事件注入自包含计划与载荷快照 (ADR-42 D3/D5)
type EventInjectionPlan struct {
	SourcePublisherArchID uint64          `json:"source_publisher_arch_id,omitempty"`
	SourceBindingIDs      []uint64        `json:"source_binding_ids,omitempty"`
	ReferenceType         string          `json:"reference_type,omitempty"`
	OriginalActionID      *int32          `json:"original_action_id,omitempty"`
	PlanID                string          `json:"plan_id,omitempty"`
	TargetRecordID        uint64          `json:"target_record_id"`
	PreconditionItemID    uint64          `json:"precondition_item_id"`
	EventRecordID         *uint64         `json:"event_record_id,omitempty"`
	Topic                 string          `json:"topic"`
	PayloadSnapshot       []byte          `json:"payload_snapshot"`
	CorrelationField      string          `json:"correlation_field"`
	CorrelationOffset     int             `json:"correlation_offset"`
	ConsumerOperation     string          `json:"consumer_operation,omitempty"`
	ConsumerServiceName   string          `json:"consumer_service_name,omitempty"`
	ConsumerFieldNum      uint32          `json:"consumer_field_num,omitempty"`
	RecordedTraceID       uint64          `json:"recorded_trace_id,omitempty"`
	ActionIDRewriteMap    map[int32]int32 `json:"action_id_rewrite_map,omitempty"`
	IdempotencyKey        string          `json:"idempotency_key"`
}

// EventTraceEntry 重放任务与条目级事件注入/消费轨迹 (ADR-42 D5.3)
type EventTraceEntry struct {
	PlanIdempotencyKey string `json:"plan_idempotency_key,omitempty"`
	FirstSendAtNs      int64  `json:"first_send_at_ns,omitempty"`
	RecordID           uint64 `json:"record_id"`
	PreconditionItemID uint64 `json:"precondition_item_id"`
	EventRecordID      uint64 `json:"event_record_id,omitempty"`
	Topic              string `json:"topic"`
	IdempotencyKey     string `json:"idempotency_key,omitempty"`
	RecordedTraceID    uint64 `json:"recorded_trace_id,omitempty"`
	ReplayTraceID      uint64 `json:"replay_trace_id,omitempty"`
	CorrelationField   string `json:"correlation_field,omitempty"`
	OriginalActionID   *int32 `json:"original_action_id,omitempty"`
	InjectedActionID   *int32 `json:"injected_action_id,omitempty"`
	Status             string `json:"status"`
	Attempts           int    `json:"attempts"`
	InjectedAtNs       int64  `json:"injected_at_ns,omitempty"`
	ConsumedAtNs       int64  `json:"consumed_at_ns,omitempty"`
	ConsumerOperation  string `json:"consumer_operation,omitempty"`
	ConsumerTier       string `json:"consumer_tier,omitempty"`
	PayloadSHA256      string `json:"payload_sha256,omitempty"`
	TargetUID          uint32 `json:"target_uid,omitempty"`
	ErrorMessage       string `json:"error_message,omitempty"`
}

// EncodeContractEventEnvelope 将 ContractEventFrame 封装为 0x09 定长信封二进制帧
func EncodeContractEventEnvelope(sessionID, processID uint64, frame ContractEventFrame) ([]byte, error) {
	if frame.CapturedAtNs == 0 {
		frame.CapturedAtNs = time.Now().UnixNano()
	}
	payload, err := json.Marshal(frame)
	if err != nil {
		return nil, fmt.Errorf("agentproto: marshal contract event frame failed: %w", err)
	}
	var flags uint8
	if frame.Truncated {
		flags |= FlagIsTruncated
	}
	hdr := EnvelopeHeader{
		Magic:           EnvelopeMagic,
		ProtoVer:        EnvelopeProtoVer,
		EventType:       EventContractEvent,
		SessionOrTaskID: sessionID,
		ProcessID:       processID,
		CapturedPID:     frame.PID,
		Flags:           flags,
		CapturedAtNs:    frame.CapturedAtNs,
	}
	return MarshalEnvelope(hdr, payload), nil
}

// DecodeContractEventPayload 反序列化 0x09 信封的 JSON 载荷
func DecodeContractEventPayload(payload []byte) (ContractEventFrame, error) {
	var frame ContractEventFrame
	if err := json.Unmarshal(payload, &frame); err != nil {
		return ContractEventFrame{}, fmt.Errorf("agentproto: unmarshal contract event payload failed: %w", err)
	}
	return frame, nil
}

// EventTarget 独立的发布者采集范围，不参与 RPC 进程选择。
type EventTarget struct {
	ProcessID     uint64              `json:"process_id"`
	ArchProcessID uint64              `json:"arch_process_id"`
	ProcessName   string              `json:"process_name"`
	Endpoint      string              `json:"csg_endpoint"`
	PIDs          []uint32            `json:"pids"`
	ExpectedUID   *uint32             `json:"expected_uid"`
	Topics        []string            `json:"topics"`
	BindingIDs    map[string][]uint64 `json:"binding_ids"`
	Source        string              `json:"source"`
	CmdPattern    string              `json:"cmd_pattern,omitempty"`
	RootPath      string              `json:"root_path,omitempty"`
	PublisherArg  string              `json:"publisher_arg,omitempty"`
}

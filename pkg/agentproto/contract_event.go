package agentproto

import (
	"encoding/json"
	"fmt"
	"time"
)

const (
	// ErrCodeEventTargetPIDExited 仅用于指定进程已经不存在的自检响应。
	ErrCodeEventTargetPIDExited = "EVENT_TARGET_PID_EXITED"

	// PubsubMountPointProduceOneWay ADR-42 D1 发布侧唯一主挂载符号 (P-1)
	PubsubMountPointProduceOneWay = "PUBSUB_ProduceDataOneWay"
	// PubsubMountPointSubscribePassive ADR-46 D1 被动订阅收敛挂载符号 (P-2)
	PubsubMountPointSubscribePassive = "pubsubSubscribePassiveProc"

	// DataWithTrace 信封剥壳状态（贯通 Agent -> 入库 -> 解码，ADR-46 D7.2）
	EnvelopeStatusOK           = "OK"
	EnvelopeStatusEmptyRaw     = "EMPTY_RAW"
	EnvelopeStatusDecodeFailed = "DECODE_FAILED"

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

// ContractEventCapability 握手响应中的契约事件与盲录观测能力声明（不占用 ADR-22 Cap* 位图）
type ContractEventCapability struct {
	TargetFilter     bool     `json:"target_filter"`
	Supported        bool     `json:"supported"`
	ProbeReady       bool     `json:"probe_ready"`
	InjectReady      bool     `json:"inject_ready"`
	BlindObservation bool     `json:"blind_observation"`
	MountPoints      []string `json:"mount_points"`
	Detail           string   `json:"detail,omitempty"`
}

// ContractEventFrame WebSocket 0x09 契约事件上行采集帧载荷
type ContractEventFrame struct {
	BindingIDs       []uint64 `json:"binding_ids,omitempty"`
	SourceSeq        uint64   `json:"source_seq,omitempty"`
	Topic            string   `json:"topic"`
	Side             string   `json:"side"` // "PUB" | "DELIVER"
	EnvelopeStatus   string   `json:"envelope_status,omitempty"`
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

// PubsubObservationFrame WebSocket 0x0A 盲录观测事件上行采集帧载荷 (ADR-46 D5)
type PubsubObservationFrame struct {
	SourceSeq        uint64 `json:"source_seq"`
	ArchProcessID    uint64 `json:"arch_process_id,omitempty"`
	Side             string `json:"side"` // "PUB" | "DELIVER"
	Topic            string `json:"topic"`
	TopicID          uint64 `json:"topic_id,omitempty"`
	PID              uint32 `json:"pid"`
	TID              uint32 `json:"tid,omitempty"`
	UID              uint32 `json:"uid,omitempty"`
	ProcessName      string `json:"process_name,omitempty"`
	EnvelopeStatus   string `json:"envelope_status"` // "OK" | "EMPTY_RAW" | "DECODE_FAILED"
	RawDataWithTrace []byte `json:"raw_data_with_trace,omitempty"`
	PayloadBytes     []byte `json:"payload_bytes,omitempty"`
	PayloadSHA256    string `json:"payload_sha256,omitempty"`
	OrigLen          uint32 `json:"orig_len,omitempty"`
	Truncated        bool   `json:"truncated,omitempty"`
	TraceID          uint64 `json:"trace_id,omitempty"`
	SpanID           uint64 `json:"span_id,omitempty"`
	FatherSpanID     uint64 `json:"father_span_id,omitempty"`
	SampleRate       uint32 `json:"sample_rate,omitempty"`
	SuppressedCount  uint64 `json:"suppressed_count,omitempty"`
	CapturedAtNs     int64  `json:"captured_at_ns"`
}

// ObservationSuppressionEntry 六层抑制与背压对账统计项 (ADR-46 D2)
type ObservationSuppressionEntry struct {
	AgentID             uint64 `json:"agent_id,omitempty"`
	PID                 uint32 `json:"pid"`
	Topic               string `json:"topic"`
	Side                string `json:"side"`
	PreSampleHits       uint64 `json:"pre_sample_hits"`
	ActiveSuppressed    uint64 `json:"active_suppressed"`
	KernelRingbufDrops  uint64 `json:"kernel_ringbuf_drops"`
	AgentBufferDrops    uint64 `json:"agent_buffer_drops"`
	ServerQueueDrops    uint64 `json:"server_queue_drops"`
	PersistedCount      uint64 `json:"persisted_count"`
	DrainTimeoutDrops   uint64 `json:"drain_timeout_drops,omitempty"`
	SampledOnlyEstimate bool   `json:"sampled_only_estimate,omitempty"`
}

// ObservationStatsTotals 会话级六层统计汇总 (ADR-46 D2)
type ObservationStatsTotals struct {
	PreSampleHits      uint64 `json:"pre_sample_hits"`
	ActiveSuppressed   uint64 `json:"active_suppressed"`
	KernelRingbufDrops uint64 `json:"kernel_ringbuf_drops"`
	AgentBufferDrops   uint64 `json:"agent_buffer_drops"`
	ServerQueueDrops   uint64 `json:"server_queue_drops"`
	PersistedCount     uint64 `json:"persisted_count"`
	DrainTimeoutDrops  uint64 `json:"drain_timeout_drops,omitempty"`
}

// ObservationTarget 录制边界内显式授权的盲录观测进程目标 (ADR-46 D1)
type ObservationTarget struct {
	ProcessID     uint64   `json:"process_id"`
	ArchProcessID uint64   `json:"arch_process_id"`
	ProcessName   string   `json:"process_name"`
	Endpoint      string   `json:"csg_endpoint"`
	PIDs          []uint32 `json:"pids"`
	ExpectedUID   *uint32  `json:"expected_uid"`
	AllowPub      bool     `json:"allow_pub"`
	AllowSub      bool     `json:"allow_sub"`
	CmdPattern    string   `json:"cmd_pattern,omitempty"`
	RootPath      string   `json:"root_path,omitempty"`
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

// EncodePubsubObservationEnvelope 将 PubsubObservationFrame 封装为 0x0A 定长信封二进制帧 (ADR-46 D5)
func EncodePubsubObservationEnvelope(sessionID, processID uint64, frame PubsubObservationFrame) ([]byte, error) {
	if frame.CapturedAtNs == 0 {
		frame.CapturedAtNs = time.Now().UnixNano()
	}
	if frame.EnvelopeStatus == "" {
		frame.EnvelopeStatus = EnvelopeStatusOK
	}
	if frame.SampleRate == 0 {
		frame.SampleRate = 1
	}
	payload, err := json.Marshal(frame)
	if err != nil {
		return nil, fmt.Errorf("agentproto: marshal pubsub observation frame failed: %w", err)
	}
	var flags uint8
	if frame.Truncated {
		flags |= FlagIsTruncated
	}
	hdr := EnvelopeHeader{
		Magic:           EnvelopeMagic,
		ProtoVer:        EnvelopeProtoVer,
		EventType:       EventPubsubObservation,
		SessionOrTaskID: sessionID,
		ProcessID:       processID,
		CapturedPID:     frame.PID,
		Flags:           flags,
		CapturedAtNs:    frame.CapturedAtNs,
	}
	return MarshalEnvelope(hdr, payload), nil
}

// DecodePubsubObservationPayload 反序列化 0x0A 信封的 JSON 载荷
func DecodePubsubObservationPayload(payload []byte) (PubsubObservationFrame, error) {
	var frame PubsubObservationFrame
	if err := json.Unmarshal(payload, &frame); err != nil {
		return PubsubObservationFrame{}, fmt.Errorf("agentproto: unmarshal pubsub observation payload failed: %w", err)
	}
	return frame, nil
}

// EventTarget 独立的发布者或分侧契约订阅采集范围，不参与 RPC 进程选择。
type EventTarget struct {
	ProcessID               uint64              `json:"process_id"`
	ArchProcessID           uint64              `json:"arch_process_id"`
	ProcessName             string              `json:"process_name"`
	Endpoint                string              `json:"csg_endpoint"`
	PIDs                    []uint32            `json:"pids"`
	ExpectedUID             *uint32             `json:"expected_uid"`
	Topics                  []string            `json:"topics"`
	BindingIDs              map[string][]uint64 `json:"binding_ids"`
	Source                  string              `json:"source"`
	Side                    string              `json:"side,omitempty"` // "" / "PUB" | "DELIVER" (ADR-46 M46-C1a)
	VerifiedPublisherArchID uint64              `json:"verified_publisher_arch_id,omitempty"`
	CmdPattern              string              `json:"cmd_pattern,omitempty"`
	RootPath                string              `json:"root_path,omitempty"`
	PublisherArg            string              `json:"publisher_arg,omitempty"`
}

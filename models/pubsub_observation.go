package models

import (
	"time"

	"code-contract/config"
)

const (
	EnvelopeStatusOK           = "OK"
	EnvelopeStatusEmptyRaw     = "EMPTY_RAW"
	EnvelopeStatusDecodeFailed = "DECODE_FAILED"

	DefaultObservationRetentionDays = 7
)

// PubsubObservationRecord Pub/Sub 盲录观测按日物理分区记录表 (contract_pubsub_observation_records, ADR-46 D5)
// 主键为 (id, occurred_at)，按 occurred_at 执行 PostgreSQL PARTITION BY RANGE (occurred_at)。
// 严禁直接用于重放注入；PayloadBytes 带 json:"-"，仅在通过 O-1 权限校验的详情路径显式投影返回。
type PubsubObservationRecord struct {
	ID              uint64    `gorm:"column:id;primaryKey;autoIncrement" json:"id"`
	OccurredAt      time.Time `gorm:"column:occurred_at;primaryKey;not null" json:"occurred_at"`
	ProductID       uint      `gorm:"column:product_id;not null;default:0" json:"product_id"`
	VersionID       uint      `gorm:"column:version_id;not null;default:0" json:"version_id"`
	AgentID         uint64    `gorm:"column:agent_id;not null;default:0" json:"agent_id"`
	SessionID       uint64    `gorm:"column:session_id;not null" json:"session_id"`
	SourceSeq       uint64    `gorm:"column:source_seq;not null;default:0" json:"source_seq"`
	ProcessID       uint64    `gorm:"column:process_id;not null;default:0" json:"process_id"`
	ArchProcessID   uint64    `gorm:"column:arch_process_id;not null;default:0" json:"arch_process_id"`
	Side            string    `gorm:"column:side;size:16;not null" json:"side"`
	Topic           string    `gorm:"column:topic;size:64;not null" json:"topic"`
	TopicID         uint64    `gorm:"column:topic_id;not null;default:0" json:"topic_id"`
	PID             uint32    `gorm:"column:pid;not null;default:0" json:"pid"`
	UID             uint32    `gorm:"column:uid;not null;default:0" json:"uid"`
	ProcessName     string    `gorm:"column:process_name;size:128;not null;default:''" json:"process_name"`
	EnvelopeStatus  string    `gorm:"column:envelope_status;size:24;not null;default:'OK'" json:"envelope_status"`
	PayloadBytes    []byte    `gorm:"column:payload_bytes;type:bytea;not null;default:''" json:"-"`
	PayloadSHA256   string    `gorm:"column:payload_sha256;size:64;not null;default:''" json:"payload_sha256"`
	OrigLen         uint32    `gorm:"column:orig_len;not null;default:0" json:"orig_len"`
	Truncated       bool      `gorm:"column:truncated;not null;default:false" json:"truncated"`
	TraceID         string    `gorm:"column:trace_id;size:32;not null;default:''" json:"trace_id"`
	SpanID          string    `gorm:"column:span_id;size:32;not null;default:''" json:"span_id"`
	FatherSpanID    string    `gorm:"column:father_span_id;size:32;not null;default:''" json:"father_span_id"`
	SampleRate      uint32    `gorm:"column:sample_rate;not null;default:1" json:"sample_rate"`
	SuppressedCount uint64    `gorm:"column:suppressed_count;not null;default:0" json:"suppressed_count"`
}

func (PubsubObservationRecord) TableName() string {
	return config.TablePrefix + "pubsub_observation_records"
}

// CanTrustDecode 判断观测记录是否允许进行业务解码与关联键提取（ADR-46 D7.2）：
// DECODE_FAILED 或 truncated=true 严禁提取关联键或产出可信解码结果。
func (r PubsubObservationRecord) CanTrustDecode() bool {
	if r.Truncated {
		return false
	}
	return r.EnvelopeStatus == EnvelopeStatusOK
}

// ObservationSuppressionEntry 按 (agent_id, pid, topic, side) 持久化的六层抑制与背压统计摘要 (ADR-46 D2)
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

// ObservationStatsTotals 会话级六层聚合统计总览 (ADR-46 D2)
type ObservationStatsTotals struct {
	PreSampleHits      uint64 `json:"pre_sample_hits"`
	ActiveSuppressed   uint64 `json:"active_suppressed"`
	KernelRingbufDrops uint64 `json:"kernel_ringbuf_drops"`
	AgentBufferDrops   uint64 `json:"agent_buffer_drops"`
	ServerQueueDrops   uint64 `json:"server_queue_drops"`
	PersistedCount     uint64 `json:"persisted_count"`
	DrainTimeoutDrops  uint64 `json:"drain_timeout_drops,omitempty"`
}

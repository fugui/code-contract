package callgraph

import (
	"strconv"
	"strings"

	"code-contract/models"
	"code-contract/pkg/agentproto"
)

const (
	ConfidenceDOTRExact           = "DOTR_EXACT"
	ConfidenceFingerprintInferred = "FINGERPRINT_INFERRED"
	ConfidenceTemporalInferred    = "TEMPORAL_INFERRED"
	ConfidenceRoot                = "ROOT"

	SiblingRoot         = "ROOT"
	SiblingSequential   = "SEQUENTIAL"
	SiblingParallel     = "PARALLEL"
	SiblingCompensation = "COMPENSATION"

	MaxTreeDepth       = 16
	MaxChildrenPerNode = 200
	MaxLineageRecords  = 200
	MaxLineageDepth    = 6
	MaxScalarLeaves    = 500
)

// RpcRecordSummary 水合增强后的单条往返记录摘要
type RpcRecordSummary struct {
	ID               string  `json:"id"`
	SessionID        string  `json:"session_id"`
	SeqNo            int64   `json:"seq_no"`
	ProcessID        string  `json:"process_id"`
	ArchProcessID    string  `json:"arch_process_id,omitempty"`
	ProcessName      string  `json:"process_name,omitempty"`
	ArchProcessName  string  `json:"arch_process_name,omitempty"`
	PeerProcName     string  `json:"peer_proc_name,omitempty"`
	ConnKey          string  `json:"conn_key"`
	ConnIndex        int     `json:"conn_index"`
	Direction        string  `json:"direction"`
	ExchangeType     string  `json:"exchange_type"`
	SrcAddr          string  `json:"src_addr"`
	DstAddr          string  `json:"dst_addr"`
	ReqCapturedAtNs  string  `json:"req_captured_at_ns"`
	RspCapturedAtNs  string  `json:"rsp_captured_at_ns,omitempty"`
	SNO              string  `json:"sno"`
	ServiceName      string  `json:"service_name"`
	Operation        string  `json:"operation"`
	LatencyUs        *int64  `json:"latency_us,omitempty"`
	StatusCode       string  `json:"status_code"`
	BizError         bool    `json:"biz_error"`
	BizStatusSummary string  `json:"biz_status_summary,omitempty"`
	TraceID          string  `json:"trace_id"`
	SpanID           string  `json:"span_id"`
	FatherSpanID     string  `json:"father_span_id"`
	SrcModuleID      *string `json:"src_module_id,omitempty"`
	SrcModuleName    string  `json:"src_module_name,omitempty"`
	DstModuleID      *string `json:"dst_module_id,omitempty"`
	DstModuleName    string  `json:"dst_module_name,omitempty"`
	DecodeStatus     string  `json:"decode_status"`
	IsTruncated      bool    `json:"is_truncated"`
	IsReplayable     bool    `json:"is_replayable"`
	IsNoise          bool    `json:"is_noise,omitempty"`
	MngTypeName      string  `json:"mng_type_name,omitempty"`
	MngProcName      string  `json:"mng_proc_name,omitempty"`
	MngRspResult     *bool   `json:"mng_rsp_result,omitempty"`
	CreatedAt        string  `json:"created_at"`
}

// FoldedNoiseBreakdownItem 树内折叠噪音服务分组统计项
type FoldedNoiseBreakdownItem struct {
	ServiceName     string `json:"service_name"`
	Operation       string `json:"operation"`
	Count           int    `json:"count"`
	TotalDurationUs int64  `json:"total_duration_us"`
}

// FoldedNoiseSummaryDTO 父节点下折叠的非异常噪音子调用摘要
type FoldedNoiseSummaryDTO struct {
	TotalCount      int                        `json:"total_count"`
	TotalDurationUs int64                      `json:"total_duration_us"`
	Breakdown       []FoldedNoiseBreakdownItem `json:"breakdown"`
}

// CallChainNodeDTO 调用树递归节点
type CallChainNodeDTO struct {
	Record                RpcRecordSummary       `json:"record"`
	StitchedIngressRecord *RpcRecordSummary      `json:"stitched_ingress_record,omitempty"`
	NetHopUs              *int64                 `json:"net_hop_us,omitempty"`
	Depth                 int                    `json:"depth"`
	LinkConfidence        string                 `json:"link_confidence"`
	SiblingRelation       string                 `json:"sibling_relation"`
	WaterfallOffsetPct    float64                `json:"waterfall_offset_pct"`
	WaterfallWidthPct     float64                `json:"waterfall_width_pct"`
	SelfExecUs            *int64                 `json:"self_exec_us,omitempty"`
	IsCriticalPath        bool                   `json:"is_critical_path"`
	MatchedFilter         bool                   `json:"matched_filter"`
	Children              []CallChainNodeDTO     `json:"children"`
	FoldedNoiseChildren   []CallChainNodeDTO     `json:"folded_noise_children,omitempty"`
	FoldedNoiseSummary    *FoldedNoiseSummaryDTO `json:"folded_noise_summary,omitempty"`
}

// EntityLifecycleStepDTO 业务实体生命周期单步
type EntityLifecycleStepDTO struct {
	RootRecordID string `json:"root_record_id"`
	SeqNo        int64  `json:"seq_no"`
	Operation    string `json:"operation"`
	Role         string `json:"role"` // PRODUCER | CONSUMER
}

// EntityLifecycleChainDTO 跨调用链业务实体生命周期摘要项
type EntityLifecycleChainDTO struct {
	EntityKey            string                   `json:"entity_key"`
	FieldName            string                   `json:"field_name"`
	EntityValue          string                   `json:"entity_value"`
	ProducerRootRecordID string                   `json:"producer_root_record_id,omitempty"`
	Steps                []EntityLifecycleStepDTO `json:"steps"`
}

// 事件相对调用链时间窗状态常量
const (
	EventWindowInWindow   = "IN_WINDOW"
	EventWindowBeforeRoot = "BEFORE_ROOT"
	EventWindowAfterChain = "AFTER_CHAIN"
)

// CallChainEventNodeDTO 调用链/时序中的契约事件节点 DTO (ADR-42)
type CallChainEventNodeDTO struct {
	ID                    string                    `json:"id"`
	OccurredAt            string                    `json:"occurred_at"`
	OccurredAtNs          int64                     `json:"occurred_at_ns"`
	Topic                 string                    `json:"topic"`
	Side                  string                    `json:"side"`
	Attributed            bool                      `json:"attributed"`
	PayloadSHA256         string                    `json:"payload_sha256"`
	PayloadJSON           map[string]interface{}    `json:"payload_json,omitempty"`
	TraceID               string                    `json:"trace_id,omitempty"`
	SpanID                string                    `json:"span_id,omitempty"`
	FatherSpanID          string                    `json:"father_span_id,omitempty"`
	Correlation           map[string]interface{}    `json:"correlation,omitempty"`
	PID                   uint32                    `json:"pid,omitempty"`
	ProcessName           string                    `json:"process_name,omitempty"`
	BindingID             *string                   `json:"binding_id,omitempty"`
	EntryOperation        string                    `json:"entry_operation,omitempty"`
	LinkedRecordID        string                    `json:"linked_record_id,omitempty"`
	LinkReason            string                    `json:"link_reason,omitempty"` // TRACE_EXACT | CORRELATION_MATCH | TEMPORAL_BINDING
	RelativeOffsetUs      *int64                    `json:"relative_offset_us,omitempty"`
	WindowStatus          string                    `json:"window_status,omitempty"` // IN_WINDOW | BEFORE_ROOT | AFTER_CHAIN
	WindowDeltaUs         *int64                    `json:"window_delta_us,omitempty"`
	WindowWarning         string                    `json:"window_warning,omitempty"`
	CrossSideDeliverCount int                       `json:"cross_side_deliver_count,omitempty"`
	CrossSideConfidence   string                    `json:"cross_side_confidence,omitempty"`
	CrossSideDelivers     []CrossSideDeliveryRefDTO `json:"cross_side_delivers,omitempty"`
}

// CallChainGroupDTO 单页根调用组
type CallChainGroupDTO struct {
	RootRecordID           string                  `json:"root_record_id"`
	TraceID                string                  `json:"trace_id"`
	TotalNodeCount         int                     `json:"total_node_count"`
	TruncatedChildrenCount int                     `json:"truncated_children_count"`
	TotalDurationUs        int64                   `json:"total_duration_us"`
	HasProtocolError       bool                    `json:"has_protocol_error"`
	HasBizError            bool                    `json:"has_biz_error"`
	HasCompensation        bool                    `json:"has_compensation"`
	EntityTags             []string                `json:"entity_tags"`
	Root                   CallChainNodeDTO        `json:"root"`
	ContractEvents         []CallChainEventNodeDTO `json:"contract_events,omitempty"`
	EventCount             int                     `json:"event_count,omitempty"`
}

// ParameterLineageEdgeDTO 单条调用链内参数数据流传递血缘有向边
type ParameterLineageEdgeDTO struct {
	FromRecordID  string `json:"from_record_id"`
	FromSide      string `json:"from_side"` // REQ | RSP
	FromFieldPath string `json:"from_field_path"`
	ToRecordID    string `json:"to_record_id"`
	ToSide        string `json:"to_side"` // REQ | RSP
	ToFieldPath   string `json:"to_field_path"`
	SampleValue   string `json:"sample_value"`
}

// SequenceParticipantDTO 交互式 UML 时序泳道参与者
type SequenceParticipantDTO struct {
	ParticipantKey string `json:"participant_key"`
	Title          string `json:"title"`
	Subtitle       string `json:"subtitle"`
	Kind           string `json:"kind"` // EXTERNAL_CALLER | MONITORED_PROCESS | EXTERNAL_DOWNSTREAM
}

// SequenceStageTimingDTO 阶段耗时
type SequenceStageTimingDTO struct {
	NetworkAndFramingUs *int64 `json:"network_and_framing_us,omitempty"`
	QueueWaitUs         *int64 `json:"queue_wait_us,omitempty"`
	ServerExecUs        *int64 `json:"server_exec_us,omitempty"`
}

// SequenceReplayOverlayDTO 重放裁决叠加
type SequenceReplayOverlayDTO struct {
	Status    string `json:"status"`
	DiffCount *int   `json:"diff_count,omitempty"`
	Summary   string `json:"summary,omitempty"`
}

// SequenceStepDTO 交互步
type SequenceStepDTO struct {
	StepIndex             int                       `json:"step_index"`
	StepKind              string                    `json:"step_kind,omitempty"` // "" / "RPC" | "CONTRACT_EVENT"
	Record                RpcRecordSummary          `json:"record"`
	StitchedIngressRecord *RpcRecordSummary         `json:"stitched_ingress_record,omitempty"`
	Event                 *CallChainEventNodeDTO    `json:"event,omitempty"`
	FromParticipant       string                    `json:"from_participant"`
	ToParticipant         string                    `json:"to_participant"`
	SiblingRelation       string                    `json:"sibling_relation"`
	OffsetUs              int64                     `json:"offset_us"`
	DurationUs            int64                     `json:"duration_us"`
	StageTiming           *SequenceStageTimingDTO   `json:"stage_timing,omitempty"`
	ReplayOverlay         *SequenceReplayOverlayDTO `json:"replay_overlay,omitempty"`
}

// CallChainSequenceDTO 全链路时序泳道图响应 DTO
type CallChainSequenceDTO struct {
	RootRecordID         string                    `json:"root_record_id"`
	TraceID              string                    `json:"trace_id"`
	TotalDurationUs      int64                     `json:"total_duration_us"`
	HiddenNoiseStepCount int                       `json:"hidden_noise_step_count,omitempty"`
	EventStepCount       int                       `json:"event_step_count,omitempty"`
	Participants         []SequenceParticipantDTO  `json:"participants"`
	Steps                []SequenceStepDTO         `json:"steps"`
	ParameterLineages    []ParameterLineageEdgeDTO `json:"parameter_lineages"`
	EntityChains         []EntityLifecycleChainDTO `json:"entity_chains"`
}

// ReplayClosureMockItemDTO 下游 Mock 项
type ReplayClosureMockItemDTO struct {
	RecordID       string `json:"record_id"`
	SeqNo          int64  `json:"seq_no"`
	ServiceName    string `json:"service_name"`
	Operation      string `json:"operation"`
	ExchangeType   string `json:"exchange_type"`
	StatusCode     string `json:"status_code"`
	LinkConfidence string `json:"link_confidence"`
	UsableAsMock   bool   `json:"usable_as_mock"`
	Warning        string `json:"warning,omitempty"`
}

// ReplayClosurePrerequisiteDTO 前置依赖项
type ReplayClosurePrerequisiteDTO struct {
	RecordID        string `json:"record_id"`
	SeqNo           int64  `json:"seq_no"`
	ServiceName     string `json:"service_name"`
	Operation       string `json:"operation"`
	SharedEntityKey string `json:"shared_entity_key"`
	Role            string `json:"role"`
}

// ReplayClosureEventItemDTO 重放闭包关联契约事件推荐条目
type ReplayClosureEventItemDTO struct {
	EventRecordID        string                 `json:"event_record_id"`
	OccurredAt           string                 `json:"occurred_at"`
	Topic                string                 `json:"topic"`
	Side                 string                 `json:"side"`
	PayloadSHA256        string                 `json:"payload_sha256"`
	CorrelationField     string                 `json:"correlation_field"`
	CorrelationOffset    int                    `json:"correlation_offset"`
	CorrelationValue     *int32                 `json:"correlation_value,omitempty"`
	PayloadJSON          map[string]interface{} `json:"payload_json,omitempty"`
	TraceID              string                 `json:"trace_id,omitempty"`
	PreconditionRecordID string                 `json:"precondition_record_id"`
	TargetRecordID       string                 `json:"target_record_id"`
	Attributed           bool                   `json:"attributed"`
	BindingID            *string                `json:"binding_id,omitempty"`
	ConsumerOperation    string                 `json:"consumer_operation,omitempty"`
}

// ReplayClosurePreviewDTO 闭包预览响应 DTO
type ReplayClosurePreviewDTO struct {
	StatefulTopics        []string                        `json:"stateful_topics,omitempty"`
	IngressRecord         RpcRecordSummary                `json:"ingress_record"`
	ScopedEgressMocks     []ReplayClosureMockItemDTO      `json:"scoped_egress_mocks"`
	PrerequisiteChain     []ReplayClosurePrerequisiteDTO  `json:"prerequisite_chain"`
	RecommendedRecordIDs  []string                        `json:"recommended_record_ids"`
	EventWarnings         []string                        `json:"event_warnings,omitempty"`
	NoiseFilterWarnings   []string                        `json:"noise_filter_warnings,omitempty"`
	EventInjectionPlans   []agentproto.EventInjectionPlan `json:"event_injection_plans,omitempty"`
	RelatedContractEvents []ReplayClosureEventItemDTO     `json:"related_contract_events,omitempty"`
}

// TreeFilterOptions 树过滤条件
type TreeFilterOptions struct {
	ProcessID            uint64
	SubsystemID          uint64
	ModuleID             uint64
	Direction            string
	ExchangeType         string
	ServiceName          string
	ExpandedServiceNames []string
	Operation            string
	SNO                  uint64
	TraceID              string
	EntityKey            string
	HasError             *bool
	IsReplayable         *bool
	Keyword              string
	HideNoise            bool
	NoiseMatcher         *agentproto.NoiseMatcher
}

// CallChainsResult 调用树构建与降噪统计结果
type CallChainsResult struct {
	Groups                []CallChainGroupDTO
	HiddenNoiseRootCount  int
	FoldedNoiseChildCount int
	HiddenNoiseCount      int
	VisibleRecordIDs      map[uint64]bool
}

// HasNonEntityCriteria 判断是否包含除 EntityKey/降噪开关以外的过滤条件
func (f *TreeFilterOptions) HasNonEntityCriteria() bool {
	if f == nil {
		return false
	}
	return f.ProcessID > 0 ||
		f.SubsystemID > 0 ||
		f.ModuleID > 0 ||
		strings.TrimSpace(f.Direction) != "" ||
		strings.TrimSpace(f.ExchangeType) != "" ||
		strings.TrimSpace(f.ServiceName) != "" ||
		len(f.ExpandedServiceNames) > 0 ||
		strings.TrimSpace(f.Operation) != "" ||
		f.SNO > 0 ||
		strings.TrimSpace(f.TraceID) != "" ||
		f.HasError != nil ||
		f.IsReplayable != nil ||
		strings.TrimSpace(f.Keyword) != ""
}

// HasActiveCriteria 判断是否设置了任意有效筛选条件（不含降噪控制字段）
func (f *TreeFilterOptions) HasActiveCriteria() bool {
	if f == nil {
		return false
	}
	return f.HasNonEntityCriteria() || strings.TrimSpace(f.EntityKey) != ""
}

func (f *TreeFilterOptions) matchesSummaryNonEntity(r *RpcRecordSummary, payloadText string) bool {
	if f == nil {
		return true
	}
	if r == nil {
		return false
	}
	if f.ProcessID > 0 && r.ProcessID != strconv.FormatUint(f.ProcessID, 10) {
		return false
	}
	if f.ModuleID > 0 {
		modStr := strconv.FormatUint(f.ModuleID, 10)
		srcMatch := r.SrcModuleID != nil && *r.SrcModuleID == modStr
		dstMatch := r.DstModuleID != nil && *r.DstModuleID == modStr
		if !srcMatch && !dstMatch {
			return false
		}
	}
	if dir := strings.TrimSpace(f.Direction); dir != "" && !strings.EqualFold(r.Direction, dir) {
		return false
	}
	if ex := strings.TrimSpace(f.ExchangeType); ex != "" && !strings.EqualFold(r.ExchangeType, ex) {
		return false
	}
	if svc := strings.TrimSpace(f.ServiceName); svc != "" || len(f.ExpandedServiceNames) > 0 {
		matched := svc != "" && strings.Contains(strings.ToLower(r.ServiceName), strings.ToLower(svc))
		if !matched && len(f.ExpandedServiceNames) > 0 {
			normRec := agentproto.StripRuntimePIDSuffix(strings.TrimSpace(r.ServiceName))
			for _, cand := range f.ExpandedServiceNames {
				if strings.EqualFold(r.ServiceName, cand) || (normRec != "" && strings.EqualFold(normRec, cand)) {
					matched = true
					break
				}
			}
		}
		if !matched {
			return false
		}
	}
	if op := strings.TrimSpace(f.Operation); op != "" && !strings.Contains(strings.ToLower(r.Operation), strings.ToLower(op)) {
		return false
	}
	if f.SNO > 0 && r.SNO != strconv.FormatUint(f.SNO, 10) {
		return false
	}
	if tid := strings.TrimSpace(f.TraceID); tid != "" && !strings.Contains(strings.ToLower(r.TraceID), strings.ToLower(tid)) {
		return false
	}
	if f.IsReplayable != nil && r.IsReplayable != *f.IsReplayable {
		return false
	}
	if f.HasError != nil && *f.HasError != isRecordAbnormal(r) {
		return false
	}
	if kw := strings.TrimSpace(f.Keyword); kw != "" {
		lkw := strings.ToLower(kw)
		hit := strings.Contains(strings.ToLower(r.ServiceName), lkw) ||
			strings.Contains(strings.ToLower(r.Operation), lkw) ||
			strings.Contains(strings.ToLower(r.TraceID), lkw) ||
			strings.Contains(strings.ToLower(r.SNO), lkw) ||
			strings.Contains(strings.ToLower(r.BizStatusSummary), lkw) ||
			(payloadText != "" && strings.Contains(strings.ToLower(payloadText), lkw))
		if !hit {
			return false
		}
	}
	return true
}

func (f *TreeFilterOptions) matchesRecordNonEntity(r *RpcRecordSummary, rawRec *models.RpcRecord) bool {
	if f == nil {
		return true
	}
	if r == nil {
		return false
	}
	if f.SubsystemID > 0 {
		if rawRec == nil || rawRec.SubsystemID == nil || *rawRec.SubsystemID != f.SubsystemID {
			return false
		}
	}
	payloadText := ""
	if rawRec != nil && len(rawRec.PayloadJSON) > 0 {
		payloadText = string(rawRec.PayloadJSON)
	}
	return f.matchesSummaryNonEntity(r, payloadText)
}

// RecordFilterMatches 判断单条记录是否命中过滤条件
func (f *TreeFilterOptions) Matches(r *RpcRecordSummary, entityTags []string) bool {
	if f == nil {
		return true
	}
	if !f.matchesSummaryNonEntity(r, "") {
		return false
	}
	if ek := strings.TrimSpace(f.EntityKey); ek != "" {
		target := NormalizeEntityKey(ek)
		matched := false
		for _, tag := range entityTags {
			if NormalizeEntityKey(tag) == target {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

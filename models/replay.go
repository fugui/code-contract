package models

import (
	"time"

	"code-contract/config"
	"gorm.io/datatypes"
)

const (
	TriggerSourceManual      = "MANUAL"
	TriggerSourceSingleDebug = "SINGLE_DEBUG"
	TriggerSourceGoldenSuite = "GOLDEN_SUITE"
	TriggerSourceCIGate      = "CI_GATE"
)

// 14. ReplayTask 跨 Agent 同构离线自愈重放任务头表 (contract_replay_tasks)
// 支持「基于录制批次 (SessionID)」与「基于黄金契约套件 (GoldenSuiteID)」双源驱动 (ADR-14)
type ReplayTask struct {
	VersionID           uint              `gorm:"not null;default:0;index:idx_contract_replay_version" json:"version_id"`
	DecoderFingerprint  string            `gorm:"size:64;not null;default:''" json:"decoder_fingerprint"`
	RediffOfTaskID      *uint64           `gorm:"index" json:"rediff_of_task_id,omitempty"`
	ID                  uint64            `gorm:"primaryKey;autoIncrement" json:"id"`
	ProductID           uint              `gorm:"not null;default:0;index:idx_contract_replay_product" json:"product_id"`
	TaskNo              string            `gorm:"size:64;not null;uniqueIndex:uk_contract_replay_task_no" json:"task_no"`
	Name                string            `gorm:"size:128;not null" json:"name"`
	TriggerSource       string            `gorm:"size:24;not null;default:'MANUAL';index:idx_contract_replay_trigger;check:chk_contract_replay_trigger,trigger_source IN ('MANUAL','SINGLE_DEBUG','GOLDEN_SUITE','CI_GATE')" json:"trigger_source"`
	OwnerID             uint              `gorm:"not null;index:idx_contract_replay_owner" json:"owner_id"`
	Owner               *User             `gorm:"foreignKey:OwnerID;constraint:OnUpdate:CASCADE,OnDelete:RESTRICT" json:"owner,omitempty"`
	SessionID           *uint64           `gorm:"index:idx_contract_replay_session" json:"session_id,omitempty"` // 录制批次源（套件回归时为 nil；源批次删除后置 NULL）
	Session             *RecordingSession `gorm:"foreignKey:SessionID;constraint:OnUpdate:CASCADE,OnDelete:SET NULL" json:"session,omitempty"`
	GoldenSuiteID       *uint64           `gorm:"index:idx_contract_replay_suite" json:"golden_suite_id,omitempty"` // 黄金契约套件源 (F-25, F-27)
	GoldenSuite         *GoldenSuite      `gorm:"foreignKey:GoldenSuiteID;constraint:OnUpdate:CASCADE,OnDelete:SET NULL" json:"golden_suite,omitempty"`
	ArchProcessID       uint64            `gorm:"not null;index:idx_contract_replay_arch_proc" json:"arch_process_id"` // 重放目标对应的标准架构进程蓝图 ID
	ArchProcess         *ArchProcess      `gorm:"foreignKey:ArchProcessID;constraint:OnUpdate:CASCADE,OnDelete:RESTRICT" json:"arch_process,omitempty"`
	SourceProcessID     *uint64           `gorm:"index:idx_contract_replay_src_proc" json:"source_process_id,omitempty"` // 录制源挂载实例（卸载后置 NULL，由 Session.ProcessSnapshots 保底）
	SourceProcess       *Process          `gorm:"foreignKey:SourceProcessID;constraint:OnUpdate:CASCADE,OnDelete:SET NULL" json:"source_process,omitempty"`
	TargetProcessID     *uint64           `gorm:"index:idx_contract_replay_tgt_proc" json:"target_process_id,omitempty"` // 实际执行同构目标挂载实例（卸载后置 NULL）
	TargetProcess       *Process          `gorm:"foreignKey:TargetProcessID;constraint:OnUpdate:CASCADE,OnDelete:SET NULL" json:"target_process,omitempty"`
	AgentID             uint64            `gorm:"not null;index:idx_contract_replay_agent" json:"agent_id"` // TargetProcess 所属 Agent
	Agent               *Agent            `gorm:"foreignKey:AgentID;constraint:OnUpdate:CASCADE,OnDelete:RESTRICT" json:"agent,omitempty"`
	SelectedRecordIDs   datatypes.JSON    `gorm:"type:jsonb;not null;default:'[]'" json:"selected_record_ids"` // []uint64
	ExtraIgnorePaths    datatypes.JSON    `gorm:"type:jsonb;not null;default:'[]'" json:"extra_ignore_paths"`  // []string
	TimeoutMs           int               `gorm:"not null;default:30000" json:"timeout_ms"`
	LifecycleState      string            `gorm:"size:32;not null;default:'PENDING';index:idx_contract_replay_state" json:"lifecycle_state"`
	ResultStatus        string            `gorm:"size:32;not null;default:'';index:idx_contract_replay_result" json:"result_status"`
	CSGStrategy         string            `gorm:"size:24;not null;default:'PASSTHROUGH';check:chk_contract_replay_csg_strategy,csg_strategy IN ('PASSTHROUGH','CLIENT_INJECT','PUB_STUB','MOCK_SERVER')" json:"csg_strategy"`
	CSGSandboxReport    datatypes.JSON    `gorm:"type:jsonb" json:"csg_sandbox_report,omitempty"`
	ResolvedCSGEndpoint string            `gorm:"column:resolved_csg_endpoint;size:128;not null;default:'';index:idx_contract_replay_csg_ep" json:"resolved_csg_endpoint,omitempty"`
	ResolveSource       string            `gorm:"column:resolve_source;size:32;not null;default:'';index:idx_contract_replay_resolve_src" json:"resolve_source,omitempty"`
	ResolvedDialAddr    string            `gorm:"column:resolved_dial_addr;size:128;not null;default:''" json:"resolved_dial_addr,omitempty"`
	ResolvedTransport   string            `gorm:"column:resolved_transport;size:32;not null;default:''" json:"resolved_transport,omitempty"`
	ResolvedPID         uint32            `gorm:"column:resolved_pid;not null;default:0" json:"resolved_pid,omitempty"`
	RegisteredDialAddr  string            `gorm:"column:registered_dial_addr;size:128;not null;default:''" json:"registered_dial_addr,omitempty"`
	DialTargetAdapted   bool              `gorm:"column:dial_target_adapted;not null;default:false" json:"dial_target_adapted"`
	ViolationCount      int               `gorm:"not null;default:0" json:"violation_count"`
	TotalRequests       int               `gorm:"not null;default:0" json:"total_requests"`
	PassedRequests      int               `gorm:"not null;default:0" json:"passed_requests"`
	FailedRequests      int               `gorm:"-" json:"failed_requests"`
	MockMissRequests    int               `gorm:"-" json:"mock_miss_requests"`
	TimeoutRequests     int               `gorm:"-" json:"timeout_requests"`
	ErrorRequests       int               `gorm:"-" json:"error_requests"`
	MockHitCount        int               `gorm:"not null;default:0" json:"mock_hit_count"`
	MockMissCount       int               `gorm:"not null;default:0" json:"mock_miss_count"`
	ObservedEgressCalls datatypes.JSON    `gorm:"type:jsonb;not null;default:'[]'" json:"observed_egress_calls"` // []ObservedEgressCall
	MockEvents          datatypes.JSON    `gorm:"type:jsonb;not null;default:'[]'" json:"mock_events"`
	EventInjectionPlans datatypes.JSON    `gorm:"type:jsonb;not null;default:'[]'" json:"event_injection_plans"`
	EventInjectionAuth  datatypes.JSON    `gorm:"type:jsonb;not null;default:'{}'" json:"event_injection_auth"`
	ErrorMessage        string            `gorm:"type:text" json:"error_message"`
	StartedAt           *time.Time        `json:"started_at"`
	FinishedAt          *time.Time        `json:"finished_at"`
	CreatedBy           uint              `gorm:"not null;default:0;index:idx_contract_replay_creator" json:"created_by"`
	CreatedAt           time.Time         `gorm:"index:idx_contract_replay_created_at" json:"created_at"`
	UpdatedAt           time.Time         `json:"updated_at"`
}

func (ReplayTask) TableName() string { return config.TablePrefix + "replay_tasks" }

// AssertionEvalResult 单条声明式断言（含 Rule #0）评估明细 (ADR-39)
type AssertionEvalResult struct {
	RuleIndex int    `json:"rule_index"` // 0 为内置不可移除 Schema 解码底线 (Rule #0)
	Target    string `json:"target"`     // "SCHEMA" | "STATUS_CODE" | "RSP_FIELD"
	Path      string `json:"path,omitempty"`
	Operator  string `json:"operator"`
	Expected  any    `json:"expected,omitempty"`
	Actual    any    `json:"actual,omitempty"`
	Passed    bool   `json:"passed"`
	Reason    string `json:"reason,omitempty"`
}

// MockMatchWarning 派生变异用例 Mock 兜底命中告警 (ADR-39)
type MockMatchWarning struct {
	Code        string `json:"code"` // "SCOPED_SEQ_FALLBACK_ON_MUTATED" | "GLOBAL_FALLBACK_ON_MUTATED"
	ServiceName string `json:"service_name"`
	Operation   string `json:"operation"`
	Tier        string `json:"tier"`
	Message     string `json:"message"`
}

// 15. ReplayItem 重放任务单请求独立执行结果与双层 Diff 明细表 (contract_replay_items)
// 规范化拆解原 JSONB 大字段，支持明细项并发流式更新、分页检索与实际响应切片归档
type ReplayItem struct {
	ID                     uint64           `gorm:"primaryKey;autoIncrement" json:"id"`
	TaskID                 uint64           `gorm:"not null;uniqueIndex:uk_contract_replay_task_seq,priority:1;index:idx_contract_replay_item_task" json:"task_id"`
	Task                   *ReplayTask      `gorm:"foreignKey:TaskID;constraint:OnUpdate:CASCADE,OnDelete:CASCADE" json:"-"`
	RecordID               *uint64          `gorm:"index:idx_contract_replay_item_rec" json:"record_id,omitempty"`            // 批次源记录 ID（可空，防分区 DROP 断链）
	SuiteItemID            *uint64          `gorm:"index:idx_contract_replay_item_suite_item" json:"suite_item_id,omitempty"` // 黄金套件源明细 ID (F-25)
	SuiteItem              *GoldenSuiteItem `gorm:"foreignKey:SuiteItemID;constraint:OnUpdate:CASCADE,OnDelete:SET NULL" json:"-"`
	SeqNo                  int64            `gorm:"not null;uniqueIndex:uk_contract_replay_task_seq,priority:2;index:idx_contract_replay_item_seq" json:"seq_no"`
	ServiceName            string           `gorm:"size:128;not null" json:"service_name"`
	Operation              string           `gorm:"size:128;not null" json:"operation"`
	ResultStatus           string           `gorm:"size:32;not null;index:idx_contract_replay_item_status" json:"result_status"` // PASS | FAILED | MOCK_MISS | TIMEOUT | ERROR
	LatencyUs              int64            `gorm:"not null;default:0" json:"latency_us"`
	ActualStatus           U64Numeric       `gorm:"type:numeric(20,0);not null;default:0" json:"actual_status,string"`
	BaselineStatus         U64Numeric       `gorm:"type:numeric(20,0);not null;default:0" json:"baseline_status,string"`
	FailedLayer            int              `gorm:"not null;default:0" json:"failed_layer"`
	ReqFingerprint         string           `gorm:"size:64;not null;default:''" json:"req_fingerprint"`
	VerificationMode       string           `gorm:"size:24;not null;default:'BASELINE_DIFF'" json:"verification_mode"`
	AssertionResults       datatypes.JSON   `gorm:"type:jsonb;not null;default:'[]'" json:"assertion_results"`
	MockMatchWarnings      datatypes.JSON   `gorm:"type:jsonb;not null;default:'[]'" json:"mock_match_warnings"`
	SNO                    string           `gorm:"-" json:"sno,omitempty"`
	HeaderDiffPassed       bool             `gorm:"-" json:"header_diff_passed"`
	ActualStatusCode       uint64           `gorm:"-" json:"actual_status_code"`
	BaselineStatusCode     uint64           `gorm:"-" json:"baseline_status_code"`
	FieldDiffs             datatypes.JSON   `gorm:"type:jsonb;not null;default:'[]'" json:"field_diffs"`
	ActualPayload          datatypes.JSON   `gorm:"type:jsonb" json:"actual_payload,omitempty"`
	RawActualPacket        []byte           `gorm:"type:bytea" json:"-"`
	MockTrace              datatypes.JSON   `gorm:"type:jsonb;not null;default:'[]'" json:"mock_trace"`
	EventInjectionSnapshot datatypes.JSON   `gorm:"type:jsonb" json:"event_injection_snapshot,omitempty"`
	EventTrace             datatypes.JSON   `gorm:"type:jsonb;not null;default:'[]'" json:"event_trace"`
	ErrorMessage           string           `gorm:"type:text" json:"error_message"`
	CreatedAt              time.Time        `json:"created_at"`
}

func (ReplayItem) TableName() string { return config.TablePrefix + "replay_items" }

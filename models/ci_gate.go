package models

import (
	"time"

	"code-contract/config"
	"gorm.io/gorm"
)

const (
	// CIGateRun 九态门禁执行状态枚举 (ADR-32)
	CIGateStatusRunning           = "RUNNING"
	CIGateStatusPassed            = "PASSED"
	CIGateStatusGatedViolation    = "GATED_VIOLATION"
	CIGateStatusGatedBreakingDiff = "GATED_BREAKING_DIFF"
	CIGateStatusGatedEnvNotReady  = "GATED_ENV_NOT_READY"
	CIGateStatusGatedEnvBusy      = "GATED_ENV_BUSY"
	CIGateStatusSuiteNotFound     = "SUITE_NOT_FOUND"
	CIGateStatusRejected          = "REJECTED"
	CIGateStatusError             = "ERROR"

	// 前置与仿真策略拒绝细分码
	CIGateRejectArchProcessNotFound    = "ARCH_PROCESS_NOT_FOUND"
	CIGateRejectAgentNotFound          = "AGENT_NOT_FOUND"
	CIGateRejectScopeNotShared         = "SCOPE_NOT_SHARED"
	CIGateRejectProcessNotMounted      = "PROCESS_NOT_MOUNTED"
	CIGateRejectSuiteEmpty             = "SUITE_EMPTY"
	CIGateRejectCSGServiceAlreadyPub   = "CSG_SERVICE_ALREADY_PUBLISHED"
	CIGateRejectCSGDataplaneMeshUnsupp = "CSG_DATAPLANE_MESH_UNSUPPORTED"
	CIGateRejectInvalidCSGStrategy     = "INVALID_CSG_STRATEGY"
	CIGateRejectSchedulerNotReady      = "SCHEDULER_NOT_READY"
	CIGateRejectDialTargetDrift        = "DIAL_TARGET_DRIFT"
	CIGateRejectAmbiguousTarget        = "AMBIGUOUS_TARGET"
	CIGateRejectServiceNotPublished    = "SERVICE_NOT_PUBLISHED"
	CIGateRejectProcessNotArmed        = "PROCESS_NOT_ARMED"
)

// CIGateRun 记录运行态 CI 自动化契约门禁评估流水与双闸门裁决台账（表 #44，ADR-32）。
type CIGateRun struct {
	DecoderFingerprint string     `gorm:"size:128;not null;default:''" json:"decoder_fingerprint"`
	VersionID          uint       `gorm:"default:0;index" json:"version_id"`
	ID                 uint64     `gorm:"primaryKey;autoIncrement" json:"id"`
	ProductID          uint       `gorm:"column:product_id;not null;default:0;index:idx_contract_cgr_product" json:"product_id"`
	GateRunNo          string     `gorm:"column:gate_run_no;size:64;not null;uniqueIndex:uk_contract_cgr_run_no" json:"gate_run_no"`
	ArchProcessID      uint64     `gorm:"column:arch_process_id;not null;index:idx_contract_cgr_arch_proc" json:"arch_process_id"`
	EnvAgentID         uint64     `gorm:"column:env_agent_id;not null;index:idx_contract_cgr_agent" json:"env_agent_id"`
	ArchProcessName    string     `gorm:"column:arch_process_name;size:160;not null;default:''" json:"arch_process_name"`
	AgentName          string     `gorm:"column:agent_name;size:160;not null;default:''" json:"agent_name"`
	AgentScope         string     `gorm:"column:agent_scope;size:24;not null;default:'SHARED'" json:"agent_scope"`
	AgentOwnerID       uint       `gorm:"column:agent_owner_id;not null;default:0" json:"agent_owner_id"`
	GoldenSuiteID      *uint64    `gorm:"column:golden_suite_id;default:null" json:"golden_suite_id,omitempty"`
	ReplayTaskID       *uint64    `gorm:"column:replay_task_id;default:null;index:idx_contract_cgr_replay_task" json:"replay_task_id,omitempty"`
	CSGStrategy        string     `gorm:"column:csg_strategy;size:24;not null;default:'PASSTHROUGH'" json:"csg_strategy"`
	CSGAddr            string     `gorm:"column:csg_addr;size:255;not null;default:''" json:"csg_addr"`
	GateStatus         string     `gorm:"column:gate_status;size:32;not null;default:'RUNNING'" json:"gate_status"`
	RejectCode         string     `gorm:"column:reject_code;size:64;not null;default:''" json:"reject_code"`
	HTTPStatus         int        `gorm:"column:http_status;not null;default:0" json:"http_status"`
	ErrorMessage       string     `gorm:"column:error_message;type:text;not null;default:''" json:"error_message"`
	ViolationCount     int        `gorm:"column:violation_count;not null;default:0" json:"violation_count"`
	PassedRequests     int        `gorm:"column:passed_requests;not null;default:0" json:"passed_requests"`
	TotalRequests      int        `gorm:"column:total_requests;not null;default:0" json:"total_requests"`
	DurationMs         int64      `gorm:"column:duration_ms;not null;default:0" json:"duration_ms"`
	MarkdownReport     string     `gorm:"column:markdown_report;type:text;not null;default:''" json:"markdown_report"`
	CallerRepo         string     `gorm:"column:caller_repo;size:255;not null;default:''" json:"caller_repo"`
	CallerCommitSHA    string     `gorm:"column:caller_commit_sha;size:64;not null;default:''" json:"caller_commit_sha"`
	CallerMRIID        *int       `gorm:"column:caller_mr_iid;default:null" json:"caller_mr_iid,omitempty"`
	PipelineURL        string     `gorm:"column:pipeline_url;size:512;not null;default:''" json:"pipeline_url"`
	TriggeredBy        string     `gorm:"column:triggered_by;size:100;not null;default:''" json:"triggered_by"`
	IsCIToken          bool       `gorm:"column:is_ci_token;not null;default:false" json:"is_ci_token"`
	StartedAt          time.Time  `gorm:"column:started_at;not null" json:"started_at"`
	FinishedAt         *time.Time `gorm:"column:finished_at;default:null" json:"finished_at,omitempty"`
	CreatedAt          time.Time  `json:"created_at"`
	UpdatedAt          time.Time  `json:"updated_at"`
}

// TableName 指定 CI 门禁评估流水表名（带模块前缀）。
func (CIGateRun) TableName() string {
	return config.TablePrefix + "ci_gate_runs"
}

// ensureCIGateRunConstraints 幂等创建表 #44 索引、CHECK 约束与外键。
func ensureCIGateRunConstraints(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	stmts := []string{
		`CREATE INDEX IF NOT EXISTS idx_contract_cgr_status_created
			ON contract_ci_gate_runs (gate_status, created_at DESC)`,
		`DO $$ BEGIN
			IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'chk_contract_cgr_status') THEN
				ALTER TABLE contract_ci_gate_runs ADD CONSTRAINT chk_contract_cgr_status
					CHECK (gate_status IN (
						'RUNNING',
						'PASSED',
						'GATED_VIOLATION',
						'GATED_BREAKING_DIFF',
						'GATED_ENV_NOT_READY',
						'GATED_ENV_BUSY',
						'SUITE_NOT_FOUND',
						'REJECTED',
						'ERROR'
					));
			END IF;
		END $$;`,
		`DO $$ BEGIN
			IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_contract_cgr_suite') THEN
				ALTER TABLE contract_ci_gate_runs ADD CONSTRAINT fk_contract_cgr_suite
					FOREIGN KEY (golden_suite_id) REFERENCES contract_golden_suites(id) ON DELETE SET NULL;
			END IF;
		END $$;`,
		`DO $$ BEGIN
			IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_contract_cgr_task') THEN
				ALTER TABLE contract_ci_gate_runs ADD CONSTRAINT fk_contract_cgr_task
					FOREIGN KEY (replay_task_id) REFERENCES contract_replay_tasks(id) ON DELETE SET NULL;
			END IF;
		END $$;`,
	}
	for _, stmt := range stmts {
		if err := db.Exec(stmt).Error; err != nil {
			return err
		}
	}
	return nil
}

package models

import (
	"time"

	"code-contract/config"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

const (
	// 波次枚举
	RemediationWave1 = "WAVE_1"
	RemediationWave2 = "WAVE_2"
	RemediationWave3 = "WAVE_3"

	// 计划状态枚举
	RemediationStatusDraft             = "DRAFT"
	RemediationStatusInReview          = "IN_REVIEW"
	RemediationStatusApproved          = "APPROVED"
	RemediationStatusPartiallyApproved = "PARTIALLY_APPROVED"
	RemediationStatusSuperseded        = "SUPERSEDED"
	RemediationStatusExpired           = "EXPIRED"
	RemediationStatusVerified          = "VERIFIED"

	// 风险分级枚举
	RemediationRiskL1Hygiene     = "L1_HYGIENE"
	RemediationRiskL2BuildImpact = "L2_BUILD_IMPACT"
	RemediationRiskL3ManualOnly  = "L3_MANUAL_ONLY"

	// 补丁格式枚举
	RemediationPatchUnifiedDiff = "UNIFIED_DIFF"
	RemediationPatchRuleOp      = "RULE_OP"

	// 条目审批结论枚举
	RemediationDecisionPending  = "PENDING"
	RemediationDecisionApproved = "APPROVED"
	RemediationDecisionRejected = "REJECTED"
	RemediationDecisionDeferred = "DEFERRED"

	// 条目执行与核销状态枚举
	RemediationVerifyUnverified             = "UNVERIFIED"
	RemediationVerifyApplied                = "APPLIED"
	RemediationVerifyAlreadyCompliant       = "ALREADY_COMPLIANT"
	RemediationVerifySkippedDrift           = "SKIPPED_DRIFT"
	RemediationVerifySkippedNotApproved     = "SKIPPED_NOT_APPROVED"
	RemediationVerifyFailedChecksumMismatch = "FAILED_CHECKSUM_MISMATCH"
	RemediationVerifyFailedSyntaxCheck      = "FAILED_SYNTAX_CHECK"
	RemediationVerifyVerified               = "VERIFIED"

	// 外部执行报告整体状态枚举
	RemediationExecMRCreated      = "MR_CREATED"
	RemediationExecNoOpCompliant  = "NO_OP_COMPLIANT"
	RemediationExecAbortedDrift   = "ABORTED_DRIFT"
	RemediationExecAbortedExpired = "ABORTED_EXPIRED"
	RemediationExecFailed         = "FAILED"
)

// RemediationPlan C 类产品域隔离表：业务仓 Proto 源码整改计划与不可变确认单 (contract_remediation_plans, ADR-35)。
type RemediationPlan struct {
	VersionID                 uint           `gorm:"default:0;index;uniqueIndex:uk_contract_rem_plan_ver,priority:2" json:"version_id"`
	ID                        uint64         `gorm:"primaryKey;autoIncrement" json:"id"`
	ProductID                 uint           `gorm:"not null;uniqueIndex:uk_contract_rem_plan_ver,priority:1;index:idx_contract_rem_plan_prod_status,priority:1" json:"product_id"`
	ProductCode               string         `gorm:"size:128;not null;default:''" json:"product_code"`
	SubsystemElementID        *uint          `gorm:"index:idx_contract_rem_plan_sub_elem" json:"subsystem_element_id,omitempty"`
	SubsystemCode             string         `gorm:"size:128;not null;default:''" json:"subsystem_code"`
	PlanID                    string         `gorm:"size:64;not null;uniqueIndex:uk_contract_rem_plan_id" json:"plan_id"`
	GitRepoID                 uint64         `gorm:"not null;uniqueIndex:uk_contract_rem_plan_ver,priority:3;index:idx_contract_rem_plan_repo" json:"git_repo_id"`
	GitRepo                   *GitRepo       `gorm:"foreignKey:GitRepoID;constraint:OnUpdate:CASCADE,OnDelete:CASCADE" json:"-"`
	PlatformRepoID            uint64         `gorm:"not null;default:0" json:"platform_repo_id"`
	RepoName                  string         `gorm:"size:128;not null;default:''" json:"repo_name"`
	RepoGitURL                string         `gorm:"size:512;not null;default:''" json:"repo_git_url"`
	TargetBranch              string         `gorm:"size:128;not null;default:'main'" json:"target_branch"`
	ResponsibilityElementID   uint           `gorm:"not null;default:0;uniqueIndex:uk_contract_rem_plan_ver,priority:5" json:"responsibility_element_id"`
	ResponsibilityFingerprint string         `gorm:"size:64;not null;default:''" json:"-"`
	PlanVersion               int            `gorm:"not null;default:1;uniqueIndex:uk_contract_rem_plan_ver,priority:6" json:"plan_version"`
	Wave                      string         `gorm:"size:16;not null;default:'WAVE_1';uniqueIndex:uk_contract_rem_plan_ver,priority:4" json:"wave"`
	Status                    string         `gorm:"size:24;not null;default:'DRAFT';index:idx_contract_rem_plan_prod_status,priority:2" json:"status"`
	BaseCommitSHA             string         `gorm:"size:64;not null;default:''" json:"base_commit_sha"`
	ChecksumSHA256            string         `gorm:"size:64;not null;default:''" json:"checksum_sha256"`
	TotalItems                int            `gorm:"not null;default:0" json:"total_items"`
	L1Count                   int            `gorm:"not null;default:0" json:"l1_count"`
	L2Count                   int            `gorm:"not null;default:0" json:"l2_count"`
	L3Count                   int            `gorm:"not null;default:0" json:"l3_count"`
	ApprovedAutoFixCount      int            `gorm:"not null;default:0" json:"approved_auto_fix_count"`
	RejectedCount             int            `gorm:"not null;default:0" json:"rejected_count"`
	DeferredCount             int            `gorm:"not null;default:0" json:"deferred_count"`
	ManualOnlyCount           int            `gorm:"not null;default:0" json:"manual_only_count"`
	VerifiedCount             int            `gorm:"not null;default:0" json:"verified_count"`
	LatestExecutionStatus     string         `gorm:"size:32;not null;default:''" json:"latest_execution_status"`
	LatestMRURL               string         `gorm:"size:512;not null;default:''" json:"latest_mr_url"`
	LatestMRID                string         `gorm:"size:64;not null;default:''" json:"latest_mr_id"`
	LatestGitBranch           string         `gorm:"size:255;not null;default:''" json:"latest_git_branch"`
	GeneratedBy               string         `gorm:"size:128;not null;default:''" json:"generated_by"`
	GeneratedAt               time.Time      `gorm:"not null" json:"generated_at"`
	ConfirmedBy               string         `gorm:"size:128;not null;default:''" json:"confirmed_by"`
	ConfirmedByUserID         uint           `gorm:"not null;default:0" json:"confirmed_by_user_id"`
	ConfirmedAt               *time.Time     `json:"confirmed_at,omitempty"`
	ExpiresAt                 time.Time      `gorm:"not null" json:"expires_at"`
	PolicyJSON                datatypes.JSON `gorm:"type:jsonb;not null;default:'{}'" json:"policy_json"`
	FileTargetsJSON           datatypes.JSON `gorm:"type:jsonb;not null;default:'[]'" json:"file_targets_json"`
	ManualFindingsJSON        datatypes.JSON `gorm:"type:jsonb;not null;default:'[]'" json:"manual_findings_json"`
	PlanSnapshotJSON          datatypes.JSON `gorm:"type:jsonb;not null;default:'{}'" json:"plan_snapshot_json"`
	CreatedAt                 time.Time      `gorm:"autoCreateTime" json:"created_at"`
	UpdatedAt                 time.Time      `gorm:"autoUpdateTime" json:"updated_at"`
}

func (RemediationPlan) TableName() string {
	return config.TablePrefix + "remediation_plans"
}

// ProductRemediationToken C 类产品域隔离表：分产品自动化修复机器凭据表 (contract_product_remediation_tokens, ADR-35 §5.5)。
type ProductRemediationToken struct {
	ID          uint64     `gorm:"primaryKey;autoIncrement" json:"id"`
	ProductID   uint       `gorm:"not null;uniqueIndex:uk_contract_prod_rem_tok_prod" json:"product_id"`
	TokenSHA256 string     `gorm:"size:64;not null;uniqueIndex:uk_contract_prod_rem_tok_hash" json:"-"`
	TokenHint   string     `gorm:"size:32;not null;default:''" json:"token_hint"`
	Description string     `gorm:"size:255;not null;default:''" json:"description"`
	RotatedBy   uint       `gorm:"not null;default:0" json:"rotated_by"`
	RotatedAt   *time.Time `json:"rotated_at,omitempty"`
	CreatedAt   time.Time  `gorm:"autoCreateTime" json:"created_at"`
	UpdatedAt   time.Time  `gorm:"autoUpdateTime" json:"updated_at"`
}

func (ProductRemediationToken) TableName() string {
	return config.TablePrefix + "product_remediation_tokens"
}

// RemediationItem D 类表（经 plan_record_id 隐式继承产品域）：单条整改建议与审批/核销状态表 (contract_remediation_items)。
type RemediationItem struct {
	ID                uint64           `gorm:"primaryKey;autoIncrement" json:"id"`
	PlanRecordID      uint64           `gorm:"not null;index:idx_contract_rem_item_plan_rec" json:"plan_record_id"`
	Plan              *RemediationPlan `gorm:"foreignKey:PlanRecordID;constraint:OnUpdate:CASCADE,OnDelete:CASCADE" json:"-"`
	PlanID            string           `gorm:"size:64;not null;uniqueIndex:uk_contract_rem_item_pid,priority:1" json:"plan_id"`
	ItemID            string           `gorm:"size:64;not null;uniqueIndex:uk_contract_rem_item_pid,priority:2" json:"item_id"`
	RuleID            string           `gorm:"size:32;not null;index:idx_contract_rem_item_rule" json:"rule_id"`
	RiskLevel         string           `gorm:"size:24;not null;default:'L1_HYGIENE'" json:"risk_level"`
	AutoFixable       bool             `gorm:"not null;default:true" json:"auto_fixable"`
	FilePath          string           `gorm:"size:512;not null" json:"file_path"`
	FileBlobSHA       string           `gorm:"size:64;not null" json:"file_blob_sha"`
	ApplyOrder        int              `gorm:"not null;default:10" json:"apply_order"`
	LineStart         int              `gorm:"not null;default:1" json:"line_start"`
	LineEnd           int              `gorm:"not null;default:1" json:"line_end"`
	Reason            string           `gorm:"type:text;not null;default:''" json:"reason"`
	PatchFormat       string           `gorm:"size:24;not null;default:'UNIFIED_DIFF'" json:"patch_format"`
	UnifiedDiff       string           `gorm:"type:text;not null;default:''" json:"unified_diff"`
	RuleOpJSON        datatypes.JSON   `gorm:"type:jsonb;not null;default:'{}'" json:"rule_op_json"`
	Decision          string           `gorm:"size:24;not null;default:'PENDING'" json:"decision"`
	DecisionBy        string           `gorm:"size:128;not null;default:''" json:"decision_by"`
	DecisionAt        *time.Time       `json:"decision_at,omitempty"`
	RejectReason      string           `gorm:"type:text;not null;default:''" json:"reject_reason"`
	VerifyStatus      string           `gorm:"size:32;not null;default:'UNVERIFIED'" json:"verify_status"`
	VerifiedCommitSHA string           `gorm:"size:64;not null;default:''" json:"verified_commit_sha"`
	VerifiedAt        *time.Time       `json:"verified_at,omitempty"`
	CreatedAt         time.Time        `gorm:"autoCreateTime" json:"created_at"`
	UpdatedAt         time.Time        `gorm:"autoUpdateTime" json:"updated_at"`
}

func (RemediationItem) TableName() string {
	return config.TablePrefix + "remediation_items"
}

// RemediationExecution D 类表（经 plan_record_id 隐式继承产品域）：外部脚本执行回执幂等记录表 (contract_remediation_executions)。
type RemediationExecution struct {
	ID                    uint64           `gorm:"primaryKey;autoIncrement" json:"id"`
	PlanRecordID          uint64           `gorm:"not null;index:idx_contract_rem_exec_plan_rec" json:"plan_record_id"`
	Plan                  *RemediationPlan `gorm:"foreignKey:PlanRecordID;constraint:OnUpdate:CASCADE,OnDelete:CASCADE" json:"-"`
	PlanID                string           `gorm:"size:64;not null;uniqueIndex:uk_contract_rem_exec_idem,priority:1" json:"plan_id"`
	ExecutionID           string           `gorm:"size:128;not null;uniqueIndex:uk_contract_rem_exec_idem,priority:2" json:"execution_id"`
	PlanVersion           int              `gorm:"not null;default:1" json:"plan_version"`
	ExecutorName          string           `gorm:"size:128;not null;default:''" json:"executor_name"`
	ExecutorVersion       string           `gorm:"size:64;not null;default:''" json:"executor_version"`
	ExecutorRunURL        string           `gorm:"size:512;not null;default:''" json:"executor_run_url"`
	Status                string           `gorm:"size:24;not null" json:"status"`
	HeadCommitSHAAtRun    string           `gorm:"size:64;not null;default:''" json:"head_commit_sha_at_run"`
	GitBranch             string           `gorm:"size:255;not null;default:''" json:"git_branch"`
	CommitSHA             string           `gorm:"size:64;not null;default:''" json:"commit_sha"`
	MRURL                 string           `gorm:"size:512;not null;default:''" json:"mr_url"`
	MRID                  string           `gorm:"size:64;not null;default:''" json:"mr_id"`
	AppliedCount          int              `gorm:"not null;default:0" json:"applied_count"`
	AlreadyCompliantCount int              `gorm:"not null;default:0" json:"already_compliant_count"`
	SkippedDriftCount     int              `gorm:"not null;default:0" json:"skipped_drift_count"`
	FailedCount           int              `gorm:"not null;default:0" json:"failed_count"`
	StartedAt             time.Time        `gorm:"not null" json:"started_at"`
	FinishedAt            time.Time        `gorm:"not null" json:"finished_at"`
	ReportJSON            datatypes.JSON   `gorm:"type:jsonb;not null;default:'{}'" json:"report_json"`
	CreatedAt             time.Time        `gorm:"autoCreateTime" json:"created_at"`
}

func (RemediationExecution) TableName() string {
	return config.TablePrefix + "remediation_executions"
}

// ensureADR35RemediationConstraints 幂等创建 ADR-35 整改控制面表 CHECK 约束与内部外键（严禁跨表外键至 architecture_elements）。
func ensureADR35RemediationConstraints(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	sql := `
DO $$
BEGIN
	IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'chk_contract_rem_plan_wave') THEN
		ALTER TABLE contract_remediation_plans ADD CONSTRAINT chk_contract_rem_plan_wave
			CHECK (wave IN ('WAVE_1','WAVE_2','WAVE_3'));
	END IF;
	IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'chk_contract_rem_plan_status') THEN
		ALTER TABLE contract_remediation_plans ADD CONSTRAINT chk_contract_rem_plan_status
			CHECK (status IN ('DRAFT','IN_REVIEW','APPROVED','PARTIALLY_APPROVED','SUPERSEDED','EXPIRED','VERIFIED'));
	END IF;
	IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'chk_contract_rem_item_risk') THEN
		ALTER TABLE contract_remediation_items ADD CONSTRAINT chk_contract_rem_item_risk
			CHECK (risk_level IN ('L1_HYGIENE','L2_BUILD_IMPACT','L3_MANUAL_ONLY'));
	END IF;
	IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'chk_contract_rem_item_patch') THEN
		ALTER TABLE contract_remediation_items ADD CONSTRAINT chk_contract_rem_item_patch
			CHECK (patch_format IN ('UNIFIED_DIFF','RULE_OP'));
	END IF;
	IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'chk_contract_rem_item_decision') THEN
		ALTER TABLE contract_remediation_items ADD CONSTRAINT chk_contract_rem_item_decision
			CHECK (decision IN ('PENDING','APPROVED','REJECTED','DEFERRED'));
	END IF;
	IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'chk_contract_rem_item_verify') THEN
		ALTER TABLE contract_remediation_items ADD CONSTRAINT chk_contract_rem_item_verify
			CHECK (verify_status IN ('UNVERIFIED','APPLIED','ALREADY_COMPLIANT','SKIPPED_DRIFT','SKIPPED_NOT_APPROVED','FAILED_CHECKSUM_MISMATCH','FAILED_SYNTAX_CHECK','VERIFIED'));
	END IF;
	IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'chk_contract_rem_exec_status') THEN
		ALTER TABLE contract_remediation_executions ADD CONSTRAINT chk_contract_rem_exec_status
			CHECK (status IN ('MR_CREATED','NO_OP_COMPLIANT','ABORTED_DRIFT','ABORTED_EXPIRED','FAILED'));
	END IF;
	IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_contract_rem_plans_repo') THEN
		ALTER TABLE contract_remediation_plans ADD CONSTRAINT fk_contract_rem_plans_repo
			FOREIGN KEY (git_repo_id) REFERENCES contract_git_repos(id) ON UPDATE CASCADE ON DELETE CASCADE;
	END IF;
	IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_contract_rem_items_plan') THEN
		ALTER TABLE contract_remediation_items ADD CONSTRAINT fk_contract_rem_items_plan
			FOREIGN KEY (plan_record_id) REFERENCES contract_remediation_plans(id) ON UPDATE CASCADE ON DELETE CASCADE;
	END IF;
	IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_contract_rem_execs_plan') THEN
		ALTER TABLE contract_remediation_executions ADD CONSTRAINT fk_contract_rem_execs_plan
			FOREIGN KEY (plan_record_id) REFERENCES contract_remediation_plans(id) ON UPDATE CASCADE ON DELETE CASCADE;
	END IF;
END $$;`
	return db.Exec(sql).Error
}

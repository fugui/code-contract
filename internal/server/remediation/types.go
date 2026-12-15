package remediation

import (
	"errors"
	"time"
)

const (
	PlanSchemaVersion      = "proto-remediation-plan/v1"
	ExecutionSchemaVersion = "proto-remediation-execution/v1"

	DefaultPlanExpiryDays      = 14
	DefaultDriftAbortRatio     = 0.30
	DefaultBranchPrefix        = "chore/proto-remediation"
	DefaultCommitMsgTemplate   = "chore(proto): apply wave-1 hygiene remediation ({plan_id})"
	RuleIDStripUTF8BOM         = "REM-L1-001"
	RuleIDNormalizeEOLLF       = "REM-L1-002"
	RuleIDAddSyntaxProto2      = "REM-L1-003"
	RuleIDNormalizeImportStmt  = "REM-L1-004"
	RuleIDNormalizeImportSlash = "REM-L1-005"
	RuleIDDedupImports         = "REM-L1-006"
	RuleIDDedupPackages        = "REM-L1-007"

	RuleOpStripUTF8BOM   = "STRIP_UTF8_BOM"
	RuleOpNormalizeEOLLF = "NORMALIZE_EOL_LF"

	ManualFindingSourcePipeline  = "PIPELINE"
	ManualFindingSourceProtoSpec = "PROTO_SPEC"
	SpecRuleIDPrefix             = "SPEC-"
)

var (
	ErrPlanNotFound         = errors.New("整改计划不存在或不属于当前产品")
	ErrPlanFrozen           = errors.New("确认单已冻结或已结束，禁止篡改，请重新生成新版本计划")
	ErrPlanNoApprovedItems  = errors.New("确认冻结至少需要批准 1 条可自动修复条目")
	ErrRejectReasonEmpty    = errors.New("拒绝整改建议时必须填写拒绝原因")
	ErrInvalidDecision      = errors.New("非法的审批结论，仅支持 APPROVED、REJECTED、DEFERRED")
	ErrCrossProductAccess   = errors.New("禁止跨产品访问或上报整改执行结果")
	ErrInvalidExecReport    = errors.New("非法的 ExecutionReport v1 载荷")
	ErrAdminCannotApproveL2 = errors.New("管理员不得越权代业务负责人批准 L2 构建影响项")
)

// RuleMeta 描述可回写整改规则元信息。
type RuleMeta struct {
	RuleID      string `json:"rule_id"`
	NormRuleID  string `json:"norm_rule_id"`
	Name        string `json:"name"`
	RiskLevel   string `json:"risk_level"`
	Wave        string `json:"wave"`
	ApplyOrder  int    `json:"apply_order"`
	AutoFixable bool   `json:"auto_fixable"`
	Description string `json:"description"`
}

// BuiltinL1Rules 返回 Wave 1 开放的 7 条确定性 L1 规则清单。
func BuiltinL1Rules() []RuleMeta {
	return []RuleMeta{
		{
			RuleID:      RuleIDStripUTF8BOM,
			NormRuleID:  "NORM-001",
			Name:        "剥离 UTF-8 BOM 头",
			RiskLevel:   "L1_HYGIENE",
			Wave:        "WAVE_1",
			ApplyOrder:  10,
			AutoFixable: true,
			Description: "移除文件起始处的 EF BB BF 字节序列，不改变其余编码与注释",
		},
		{
			RuleID:      RuleIDNormalizeEOLLF,
			NormRuleID:  "NORM-001",
			Name:        "统一行尾换行符为 LF",
			RiskLevel:   "L1_HYGIENE",
			Wave:        "WAVE_1",
			ApplyOrder:  20,
			AutoFixable: true,
			Description: "将 CRLF 及孤立 CR 统一替换为 LF，保持逻辑行与空行一致",
		},
		{
			RuleID:      RuleIDAddSyntaxProto2,
			NormRuleID:  "NORM-002",
			Name:        "缺失 syntax 时补齐 proto2",
			RiskLevel:   "L1_HYGIENE",
			Wave:        "WAVE_1",
			ApplyOrder:  30,
			AutoFixable: true,
			Description: "当未声明 syntax 且非 uService DSL 时，在头部注释后插入 syntax = \"proto2\";",
		},
		{
			RuleID:      RuleIDNormalizeImportStmt,
			NormRuleID:  "NORM-005",
			Name:        "import 引号与分号规范化",
			RiskLevel:   "L1_HYGIENE",
			Wave:        "WAVE_1",
			ApplyOrder:  40,
			AutoFixable: true,
			Description: "将单引号 import 改为双引号并补全缺失分号，绝不修改引号内路径",
		},
		{
			RuleID:      RuleIDNormalizeImportSlash,
			NormRuleID:  "NORM-005",
			Name:        "import 路径分隔符归一化",
			RiskLevel:   "L1_HYGIENE",
			Wave:        "WAVE_1",
			ApplyOrder:  45,
			AutoFixable: true,
			Description: "将 import 路径中的 Windows 反斜杠 \\ 统一替换为 POSIX /",
		},
		{
			RuleID:      RuleIDDedupImports,
			NormRuleID:  "NORM-005",
			Name:        "同文件重复 import 去重",
			RiskLevel:   "L1_HYGIENE",
			Wave:        "WAVE_1",
			ApplyOrder:  50,
			AutoFixable: true,
			Description: "保留首次出现的 import，删除修饰符与规范路径完全一致的后续重复行",
		},
		{
			RuleID:      RuleIDDedupPackages,
			NormRuleID:  "NORM-003",
			Name:        "同文件完全一致的重复 package 去重",
			RiskLevel:   "L1_HYGIENE",
			Wave:        "WAVE_1",
			ApplyOrder:  60,
			AutoFixable: true,
			Description: "当同一文件内出现多行完全相等的 package 声明时保留首行并移除后续冗余声明",
		},
	}
}

// RemediationPlanV1 对应 ADR-35 §5.2 冻结后的确认单 JSON 契约（proto-remediation-plan/v1）。
type RemediationPlanV1 struct {
	SchemaVersion  string             `json:"schema_version"`
	ProductID      uint               `json:"product_id"`
	PlanID         string             `json:"plan_id"`
	PlanVersion    int                `json:"plan_version"`
	Wave           string             `json:"wave"`
	Status         string             `json:"status"`
	ChecksumSHA256 string             `json:"checksum_sha256,omitempty"`
	GeneratedAt    time.Time          `json:"generated_at"`
	ConfirmedAt    *time.Time         `json:"confirmed_at,omitempty"`
	ConfirmedBy    string             `json:"confirmed_by,omitempty"`
	ExpiresAt      time.Time          `json:"expires_at"`
	Repo           PlanRepoMeta       `json:"repo"`
	Policy         PlanPolicy         `json:"policy"`
	Summary        PlanSummary        `json:"summary"`
	FileTargets    []FileTarget       `json:"file_targets"`
	Items          []ChangeItemDTO    `json:"items"`
	ManualFindings []ManualFindingDTO `json:"manual_findings,omitempty"`
}

type PlanRepoMeta struct {
	PlatformRepoID          uint64 `json:"platform_repo_id"`
	Name                    string `json:"name"`
	ProductID               uint   `json:"product_id"`
	ProductCode             string `json:"product_code"`
	ResponsibilityElementID uint   `json:"responsibility_element_id"`
	SubsystemElementID      uint   `json:"subsystem_element_id"`
	SubsystemCode           string `json:"subsystem_code"`
	GitURL                  string `json:"git_url"`
	TargetBranch            string `json:"target_branch"`
	BaseCommitSHA           string `json:"base_commit_sha"`
}

type PlanPolicy struct {
	BranchPrefix          string  `json:"branch_prefix"`
	DriftAbortRatio       float64 `json:"drift_abort_ratio"`
	RequireSyntaxCheck    bool    `json:"require_syntax_check"`
	CommitMessageTemplate string  `json:"commit_message_template,omitempty"`
}

type PlanSummary struct {
	TotalItems           int `json:"total_items"`
	ApprovedAutoFixCount int `json:"approved_auto_fix_count"`
	RejectedCount        int `json:"rejected_count"`
	ManualOnlyCount      int `json:"manual_only_count"`
}

type FileTarget struct {
	FilePath             string   `json:"file_path"`
	BaseBlobSHA          string   `json:"base_blob_sha"`
	ExpectedFinalBlobSHA string   `json:"expected_final_blob_sha"`
	ApprovedItemIDs      []string `json:"approved_item_ids"`
}

type LineRange struct {
	Start int `json:"start"`
	End   int `json:"end"`
}

type RuleOp struct {
	Op string `json:"op"`
}

type ChangeItemDTO struct {
	ItemID       string     `json:"item_id"`
	RuleID       string     `json:"rule_id"`
	RiskLevel    string     `json:"risk_level"`
	AutoFixable  bool       `json:"auto_fixable"`
	FilePath     string     `json:"file_path"`
	FileBlobSHA  string     `json:"file_blob_sha"`
	ApplyOrder   int        `json:"apply_order"`
	LineRange    *LineRange `json:"line_range,omitempty"`
	Reason       string     `json:"reason"`
	PatchFormat  string     `json:"patch_format"`
	UnifiedDiff  string     `json:"unified_diff,omitempty"`
	RuleOp       *RuleOp    `json:"rule_op,omitempty"`
	Decision     string     `json:"decision"`
	DecisionBy   string     `json:"decision_by,omitempty"`
	DecisionAt   *time.Time `json:"decision_at,omitempty"`
	RejectReason string     `json:"reject_reason,omitempty"`
	VerifyStatus string     `json:"verify_status,omitempty"`
}

// ManualFindingDetail 同一规则在单文件多处命中时的明细样例（用于精确行号与修改建议展示）。
type ManualFindingDetail struct {
	Line       int    `json:"line,omitempty"`
	SymbolPath string `json:"symbol_path,omitempty"`
	Message    string `json:"message,omitempty"`
	Suggestion string `json:"suggestion,omitempty"`
}

type ManualFindingDTO struct {
	FindingID       string                `json:"finding_id"`
	RuleID          string                `json:"rule_id"`
	RiskLevel       string                `json:"risk_level"`
	FilePath        string                `json:"file_path"`
	Message         string                `json:"message"`
	Line            int                   `json:"line,omitempty"`
	SymbolPath      string                `json:"symbol_path,omitempty"`
	Suggestion      string                `json:"suggestion,omitempty"`
	ImpactNote      string                `json:"impact_note,omitempty"`
	OccurrenceCount int                   `json:"occurrence_count,omitempty"`
	Samples         []ManualFindingDetail `json:"samples,omitempty"`
	Source          string                `json:"source,omitempty"`
	VerifyStatus    string                `json:"verify_status,omitempty"`
}

// ExecutionReportV1 对应 ADR-35 §5.4 自动化修复团队回传的执行报告契约（proto-remediation-execution/v1）。
type ExecutionReportV1 struct {
	SchemaVersion      string                `json:"schema_version"`
	ExecutionID        string                `json:"execution_id"`
	PlanID             string                `json:"plan_id"`
	PlanVersion        int                   `json:"plan_version"`
	Executor           ExecutorMeta          `json:"executor"`
	StartedAt          time.Time             `json:"started_at"`
	FinishedAt         time.Time             `json:"finished_at"`
	Status             string                `json:"status"`
	HeadCommitSHAAtRun string                `json:"head_commit_sha_at_run"`
	GitBranch          string                `json:"git_branch,omitempty"`
	CommitSHA          string                `json:"commit_sha,omitempty"`
	MRURL              string                `json:"mr_url,omitempty"`
	MRID               string                `json:"mr_id,omitempty"`
	Summary            ExecutionSummary      `json:"summary"`
	ItemResults        []ExecutionItemResult `json:"item_results"`
}

type ExecutorMeta struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	RunURL  string `json:"run_url,omitempty"`
}

type ExecutionSummary struct {
	Applied          int `json:"applied"`
	AlreadyCompliant int `json:"already_compliant"`
	SkippedDrift     int `json:"skipped_drift"`
	Failed           int `json:"failed"`
}

type ExecutionItemResult struct {
	ItemID              string `json:"item_id"`
	FilePath            string `json:"file_path"`
	Status              string `json:"status"`
	ActualBlobSHABefore string `json:"actual_blob_sha_before,omitempty"`
	ActualBlobSHAAfter  string `json:"actual_blob_sha_after,omitempty"`
	Message             string `json:"message,omitempty"`
}

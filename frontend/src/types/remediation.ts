export type RemediationWave = 'WAVE_1' | 'WAVE_2' | 'WAVE_3';

export type RemediationPlanStatus =
  | 'DRAFT'
  | 'IN_REVIEW'
  | 'APPROVED'
  | 'PARTIALLY_APPROVED'
  | 'SUPERSEDED'
  | 'EXPIRED'
  | 'VERIFIED';

export type RemediationRiskLevel = 'L1_HYGIENE' | 'L2_BUILD_IMPACT' | 'L3_MANUAL_ONLY';

export type RemediationPatchFormat = 'UNIFIED_DIFF' | 'RULE_OP';

export type RemediationDecision = 'PENDING' | 'APPROVED' | 'REJECTED' | 'DEFERRED';

export type RemediationVerifyStatus =
  | 'UNVERIFIED'
  | 'APPLIED'
  | 'ALREADY_COMPLIANT'
  | 'SKIPPED_DRIFT'
  | 'SKIPPED_NOT_APPROVED'
  | 'FAILED_CHECKSUM_MISMATCH'
  | 'FAILED_SYNTAX_CHECK'
  | 'VERIFIED';

export interface RemediationLineRange {
  start: number;
  end: number;
}

export interface RemediationRuleOp {
  op: string;
}

export interface RemediationPlanRepoMeta {
  platform_repo_id: number;
  name: string;
  product_id: number;
  product_code: string;
  subsystem_element_id: number;
  subsystem_code: string;
  responsibility_element_id?: number;
  git_url: string;
  target_branch: string;
  base_commit_sha: string;
}

export interface RemediationPlanPolicy {
  branch_prefix: string;
  drift_abort_ratio: number;
  require_syntax_check: boolean;
  commit_message_template?: string;
}

export interface RemediationPlanSummary {
  total_items: number;
  approved_auto_fix_count: number;
  rejected_count: number;
  manual_only_count: number;
}

export interface RemediationFileTarget {
  file_path: string;
  base_blob_sha: string;
  expected_final_blob_sha: string;
  approved_item_ids: string[];
}

export interface RemediationChangeItem {
  item_id: string;
  rule_id: string;
  risk_level: RemediationRiskLevel;
  auto_fixable: boolean;
  file_path: string;
  file_blob_sha: string;
  apply_order: number;
  line_range?: RemediationLineRange;
  reason: string;
  patch_format: RemediationPatchFormat;
  unified_diff?: string;
  rule_op?: RemediationRuleOp;
  decision: RemediationDecision;
  decision_by?: string;
  decision_at?: string;
  reject_reason?: string;
  verify_status?: RemediationVerifyStatus;
}

export interface RemediationManualFindingDetail {
  line?: number;
  symbol_path?: string;
  message?: string;
  suggestion?: string;
}

export interface RemediationManualFinding {
  finding_id: string;
  rule_id: string;
  risk_level: RemediationRiskLevel;
  file_path: string;
  message: string;
  line?: number;
  symbol_path?: string;
  suggestion?: string;
  impact_note?: string;
  occurrence_count?: number;
  samples?: RemediationManualFindingDetail[];
  source?: 'PIPELINE' | 'PROTO_SPEC' | string;
  verify_status?: RemediationVerifyStatus;
}

export interface RemediationExecution {
  id: number;
  plan_record_id: number;
  plan_id: string;
  execution_id: string;
  plan_version: number;
  executor_name: string;
  executor_version: string;
  executor_run_url?: string;
  status: 'MR_CREATED' | 'NO_OP_COMPLIANT' | 'ABORTED_DRIFT' | 'ABORTED_EXPIRED' | 'FAILED';
  head_commit_sha_at_run: string;
  git_branch?: string;
  commit_sha?: string;
  mr_url?: string;
  mr_id?: string;
  applied_count: number;
  already_compliant_count: number;
  skipped_drift_count: number;
  failed_count: number;
  started_at: string;
  finished_at: string;
  created_at: string;
}

export interface RemediationPlanRecord {
  id: number;
  product_id: number;
  product_code: string;
  subsystem_element_id?: number;
  subsystem_code: string;
  responsibility_element_id?: number;
  plan_id: string;
  git_repo_id: number;
  platform_repo_id: number;
  repo_name: string;
  repo_git_url: string;
  target_branch: string;
  plan_version: number;
  wave: RemediationWave;
  status: RemediationPlanStatus;
  base_commit_sha: string;
  checksum_sha256?: string;
  total_items: number;
  l1_count: number;
  l2_count: number;
  l3_count: number;
  approved_auto_fix_count: number;
  rejected_count: number;
  deferred_count: number;
  manual_only_count: number;
  verified_count: number;
  latest_execution_status?: string;
  latest_mr_url?: string;
  latest_mr_id?: string;
  latest_git_branch?: string;
  generated_by: string;
  generated_at: string;
  confirmed_by?: string;
  confirmed_by_user_id?: number;
  confirmed_at?: string;
  expires_at: string;
  created_at: string;
  updated_at: string;
}

export interface RemediationPlanListItem extends RemediationPlanRecord {
  current_head_commit_sha: string;
  is_base_commit_stale: boolean;
  can_approve: boolean;
}

export interface RemediationPlanListResponse {
  items: RemediationPlanListItem[];
  total: number;
  page: number;
  page_size: number;
}

export interface RemediationPlanV1Snapshot {
  schema_version: string;
  product_id: number;
  plan_id: string;
  plan_version: number;
  wave: RemediationWave;
  status: RemediationPlanStatus;
  checksum_sha256?: string;
  generated_at: string;
  confirmed_at?: string;
  confirmed_by?: string;
  expires_at: string;
  repo: RemediationPlanRepoMeta;
  policy: RemediationPlanPolicy;
  summary: RemediationPlanSummary;
  file_targets: RemediationFileTarget[];
  items: RemediationChangeItem[];
  manual_findings?: RemediationManualFinding[];
}

export interface RemediationPlanDetail extends RemediationPlanV1Snapshot {
  executions?: RemediationExecution[];
  item_verify_statuses?: Record<string, RemediationVerifyStatus>;
  verified_count: number;
  current_head_commit_sha: string;
  is_base_commit_stale: boolean;
  can_approve: boolean;
}

export interface RemediationDecisionInput {
  item_id: string;
  decision: RemediationDecision;
  reject_reason?: string;
  add_repo_exempt?: boolean;
  exempt_scope?: 'FILE' | 'RULE';
}

export interface GenerateRemediationPlansRequest {
  wave?: RemediationWave;
  subsystem_element_id?: number;
  git_repo_ids?: number[];
  force_refresh?: boolean;
}

export interface GenerateRemediationPlansResponse {
  plans: RemediationPlanRecord[];
  ownership_gaps?: { git_repo_id: number; file_path: string; reason: string }[];
  skipped_unassigned_repo_ids?: number[];
  total_candidate_repos?: number;
  created_count?: number;
  reused_count?: number;
  skipped_no_proto_count?: number;
  skipped_clean_count?: number;
}

export const REMEDIATION_RULE_NAMES: Record<string, string> = {
  'REM-L1-001': '剥离 UTF-8 BOM 头',
  'REM-L1-002': '统一换行符为 LF',
  'REM-L1-003': '缺失 syntax 补齐 proto2',
  'REM-L1-004': 'import 引号与分号规范化',
  'REM-L1-005': 'import 路径分隔符归一化',
  'REM-L1-006': '同文件重复 import 去重',
  'REM-L1-007': '同文件完全一致重复 package 去重',
  'NORM-003_INVALID_PACKAGE': '包名含非法字符',
  'NORM-003_PACKAGE_CONFLICT': '同文件包名声明冲突',
  'R8_QUARANTINE': '流水线编译隔离',
  'L3_SYNTAX_PRECHECK_FAILED': '单文件语法预检失败',
  'SPEC-FIELD_CASE_INSENSITIVE_UNIQUE': '字段忽略大小写重名',
};

export const REMEDIATION_RISK_LEVEL_LABELS: Record<RemediationRiskLevel, string> = {
  L1_HYGIENE: 'L1 · 源码卫生',
  L2_BUILD_IMPACT: 'L2 · 构建影响',
  L3_MANUAL_ONLY: 'L3 · 人工处理',
};

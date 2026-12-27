import type {
  AffectedDependent,
  BreakingRuleViolation,
  ProtoCategory,
  ProtoSchemaLedgerItemDTO,
} from './ledger';
import type {
  PoolStripCollisionDTO,
  ProtoSyncJobDTO,
  SyncCachePolicy,
} from './gitGovernance';

// =====================================================================
// ADR-28: 全池 Stage C+ 协调、R7 自愈、R8 根因隔离与 Workspace 导出
// =====================================================================

export interface PoolConflictCandidateDTO {
  proto_file_id: number;
  git_repo_id: number;
  repo_name: string;
  bundle_id: number;
  subsystem_slug: string;
  repo_file_path: string;
  clean_rel_path: string;
  content_sha256: string;
  unique_symbols?: string[];
  is_winner: boolean;
}

export interface PoolConflictEntryDTO {
  logical_path: string;
  reason: string;
  winner_repo_name: string;
  winner_file_id: number;
  content_identical: boolean;
  symbol_diff?: Record<string, string[]>;
  candidates: PoolConflictCandidateDTO[];
}

export interface PoolHarvestedEntryDTO {
  logical_path: string;
  source_abs_path: string;
  source_priority: number;
  triggered_by: 'CHANNEL_A' | 'IMPORT' | 'SYMBOL' | string;
}

export interface PoolAutoFixEntryDTO {
  file_path: string;
  repo_name: string;
  fix_kind: 'fix(a)' | 'fix(b)' | 'fix(c)' | 'variant_swap' | string;
  old_import?: string;
  new_import: string;
  symbol?: string;
  round: number;
  repo_id?: number;
  bundle_id?: number;
}

export interface PoolQuarantinedEntryDTO {
  proto_file_id?: number;
  logical_path: string;
  repo_name: string;
  repo_file_path: string;
  reason: string;
  reason_zh?: string;
  error_count: number;
  is_root_cause: boolean;
}

export interface PoolRevivedEntryDTO {
  logical_path: string;
  repo_name: string;
  repo_file_path: string;
  previous_reason?: string;
}

export interface PoolReconcileStatsDTO {
  total_files: number;
  service_count: number;
  closure_file_count: number;
  harvested_base_count: number;
  logical_path_count: number;
  conflict_count: number;
  auto_fix_count: number;
  quarantined_count: number;
  r8_quarantined_count?: number;
  stage_b_quarantined_count?: number;
  revived_count?: number;
  bare_import_expanded_count: number;
  post_strip_collision_count: number;
  r7_rounds: number;
  r8_rounds: number;
  compile_error_count: number;
  r8_budget_exhausted?: boolean;
}

export interface PoolReconcileReportDTO {
  logical_map: Record<string, string>;
  conflicts: PoolConflictEntryDTO[];
  auto_fixes: PoolAutoFixEntryDTO[];
  quarantined: PoolQuarantinedEntryDTO[];
  revived?: PoolRevivedEntryDTO[];
  harvested: PoolHarvestedEntryDTO[];
  post_strip_collisions?: PoolStripCollisionDTO[];
  stats: PoolReconcileStatsDTO;
}

export interface PoolReconcileRunDTO {
  id: number;
  status: 'RUNNING' | 'COMPLETED' | 'FAILED' | string;
  triggered_by: string;
  config_revision: number;
  config_sha256: string;
  strip_pg_segment: boolean;
  closure_only: boolean;
  total_files: number;
  service_count: number;
  closure_file_count: number;
  harvested_base_count: number;
  logical_path_count: number;
  conflict_count: number;
  auto_fix_count: number;
  quarantined_count: number;
  bare_import_expanded_count: number;
  post_strip_collision_count: number;
  workspace_version: string;
  error_message?: string;
  duration_ms: number;
  started_at: string;
  finished_at?: string | null;
}

export interface PoolReconcileResponse {
  run: PoolReconcileRunDTO | null;
  report: PoolReconcileReportDTO | null;
}

export interface PoolReconcileProgressEventPayload {
  run_id: number;
  stage: string;
  status: string;
  message: string;
  error_message?: string;
  service_count: number;
  closure_count: number;
  auto_fix_count: number;
  conflict_count: number;
  quarantined_count: number;
}

export interface TriggerPoolReconcilePayload {
  sync_job_id?: number;
  closure_only?: boolean;
  enable_r7_auto_fix?: boolean;
  max_r7_rounds?: number;
  enable_r8_quarantine?: boolean;
  max_r8_rounds?: number;
  enable_unique_basename_rewrite?: boolean;
  codes_dir?: string;
  sync?: boolean;
}

export interface PromoteAutoFixItem {
  file_path: string;
  fix_kind: string;
  old_import?: string;
  new_import: string;
  repo_id?: number;
  bundle_id?: number;
}

export interface PromoteAutoFixesRequest {
  run_id?: number;
  fixes: PromoteAutoFixItem[];
}

export interface PromoteAutoFixesResponse {
  promoted_import_rewrites: number;
  promoted_manual_owners: number;
  governance_revision: number;
}

// =====================================================================
// ADR-29: 四阶段一体化 Proto 契约流水线、单仓拓扑发布与归档迁移 DTO
// =====================================================================

export interface PipelineLockHolderDTO {
  job_type: string;
  job_id?: number;
  holder: string;
  acquired_at: string;
}

export interface ProtoPipelineRunDTO {
  id: number;
  from_stage: 'COLLECT_NORMALIZE' | 'RECONCILE' | 'PUBLISH' | string;
  current_stage: string;
  status: 'RUNNING' | 'COMPLETED' | 'PARTIAL_BLOCKED' | 'FAILED' | string;
  trigger_source: 'MANUAL' | 'MR_MERGE' | 'SCHEDULE' | string;
  sync_job_id?: number | null;
  reconcile_run_id?: number | null;
  publish_run_id?: number | null;
  cache_policy?: string;
  force_recompile?: boolean;
  error_message?: string;
  triggered_by?: string;
  duration_ms: number;
  started_at: string;
  finished_at?: string | null;
}

export interface PublishBreakingItemDTO {
  bundle_id: number;
  bundle_name: string;
  target_schema_name: string;
  schema_id: number;
  version: number;
  breaking_rules: BreakingRuleViolation[];
  affected_dependents?: AffectedDependent[];
}

export interface PublishConflictRiskItemDTO {
  bundle_id: number;
  bundle_name: string;
  target_schema_name: string;
  logical_paths: string[];
  blocked: boolean;
}

export interface PublishBundleResultItemDTO {
  bundle_id: number;
  git_repo_id: number;
  repo_name: string;
  subsystem_slug: string;
  bundle_name: string;
  target_schema_name: string;
  category: ProtoCategory;
  layer: number;
  status:
    | 'PENDING'
    | 'PUBLISHED'
    | 'SKIPPED_UNCHANGED'
    | 'BLOCKED_BREAKING'
    | 'BLOCKED_CONFLICT'
    | 'PENDING_UPSTREAM'
    | 'FAILED'
    | string;
  schema_id?: number | null;
  active_schema_id?: number | null;
  auto_resolved_risk?: boolean;
  blocked_by_bundles?: string[];
  reason?: string;
}

export interface PublishRunDetailsDTO {
  publish_mode: 'AUTO' | 'PREVIEW' | string;
  pool_reconcile_run_id: number;
  input_fingerprint: string;
  block_on_unresolved_conflict: boolean;
  estimated_seconds: number;
  auto_deactivated_archive_ids?: number[];
  breaking_audit_count?: number;
  breaking_items?: PublishBreakingItemDTO[];
  conflict_risks?: PublishConflictRiskItemDTO[];
  pending_upstream_items?: PublishBundleResultItemDTO[];
  bundle_results: PublishBundleResultItemDTO[];
  layer_batches?: number[][];
}

export interface ProtoPublishRunDTO {
  id: number;
  pool_reconcile_run_id: number;
  publish_mode: 'AUTO' | 'PREVIEW' | string;
  status:
    | 'RUNNING'
    | 'COMPLETED'
    | 'PARTIAL_BLOCKED'
    | 'PREVIEW_READY'
    | 'REJECTED_STALE'
    | 'FAILED'
    | string;
  total_bundles: number;
  published_count: number;
  skipped_count: number;
  breaking_blocked_count: number;
  conflict_blocked_count: number;
  pending_upstream_count: number;
  failed_count: number;
  fanout_count: number;
  error_message?: string;
  triggered_by?: string;
  duration_ms: number;
  started_at: string;
  finished_at?: string | null;
}

export interface PipelineStage1SummaryDTO {
  platform_active_total: number;
  has_proto_count: number;
  no_proto_count: number;
  no_local_cache_count: number;
  excluded_count: number;
  sync_failed_count: number;
  shared_write_enabled: boolean;
  latest_sync_at?: string | null;
  latest_sync_job?: ProtoSyncJobDTO | null;
}

export interface PipelineStage2SummaryDTO {
  total_files: number;
  normalized_count: number;
  quarantined_count: number;
  uservice_count: number;
  unassigned_repos: number;
}

export interface PipelineStage3SummaryDTO {
  latest_run?: PoolReconcileRunDTO | null;
  conflict_count: number;
  unresolved_conflict_count: number;
  auto_fix_count: number;
  quarantined_count: number;
  r8_quarantined_count?: number;
  stage_b_quarantined_count?: number;
  live_r8_quarantined_count?: number;
  harvested_base_count: number;
}

export interface PipelineStage4SummaryDTO {
  latest_run?: ProtoPublishRunDTO | null;
  active_schema_count: number;
  active_service_count: number;
  active_operation_count: number;
  breaking_blocked_count: number;
  open_breaking_audit_count?: number;
  pending_upstream_count: number;
  conflict_blocked_count: number;
  archived_active_count: number;
  publish_mode: 'AUTO' | 'PREVIEW' | string;
}

export interface PipelineOverviewDTO {
  product_id?: number;
  version_id?: number;
  private_ref_fetch_enabled?: boolean;
  active_fingerprint?: string;
  published_at?: string | null;
  lock_holder?: PipelineLockHolderDTO | null;
  latest_pipeline_run?: ProtoPipelineRunDTO | null;
  publish_mode: 'AUTO' | 'PREVIEW' | string;
  fanout_warn_threshold: number;
  block_on_unresolved_conflict: boolean;
  governance_revision: number;
  governance_config_sha256: string;
  normalize_stale: boolean;
  normalize_stale_reasons?: string[];
  reconcile_stale: boolean;
  reconcile_stale_reasons?: string[];
  publish_stale: boolean;
  publish_stale_reasons?: string[];
  stage1: PipelineStage1SummaryDTO;
  stage2: PipelineStage2SummaryDTO;
  stage3: PipelineStage3SummaryDTO;
  stage4: PipelineStage4SummaryDTO;
}

export interface PipelineProgressEventPayload {
  pipeline_run_id: number;
  from_stage: string;
  current_stage: string;
  status: string;
  trigger_source: string;
  sync_job_id?: number;
  reconcile_run_id?: number;
  publish_run_id?: number;
  message: string;
  error_message?: string;
  started_at: string;
  finished_at?: string | null;
}

export interface PublishProgressEventPayload {
  run_id: number;
  stage: string;
  status: string;
  message: string;
  error_message?: string;
  total_bundles: number;
  processed_bundles: number;
  published_count: number;
  skipped_count: number;
  breaking_blocked_count: number;
  conflict_blocked_count: number;
  pending_upstream_count: number;
  failed_count: number;
}

export interface ArchivedExternalSchemaDTO {
  schema_id: number;
  name: string;
  version: number;
  source_type: string;
  category: ProtoCategory;
  is_active: boolean;
  created_at: string;
  total_services: number;
  covered_services: number;
  coverage_ratio: number;
  uncovered_names?: string[];
}

export interface RunProtoPipelinePayload {
  sync_job_id?: number;
  pool_reconcile_run_id?: number;
  from_stage?: 'COLLECT_NORMALIZE' | 'RECONCILE' | 'PUBLISH';
  cache_policy?: SyncCachePolicy;
  force_recompile?: boolean;
  sync?: boolean;
}

export interface PublishProtoPipelinePayload {
  pool_reconcile_run_id?: number;
  bundle_ids?: number[];
  subsystem?: string;
  publish_mode?: 'AUTO' | 'PREVIEW';
}

export interface ApproveBreakingResponse {
  approved_schemas: ProtoSchemaLedgerItemDTO[];
  downstream_publish_run?: ProtoPublishRunDTO | null;
  auto_deactivated_archive_ids?: number[];
}

export type BreakingAuditSource =
  | 'PIPELINE_PUBLISH'
  | 'MANUAL_ACTIVATE'
  | 'BATCH_ACTIVATE'
  | 'AUTO_ACTIVATE'
  | string;

export type BreakingAuditStatus = 'OPEN' | 'ACKNOWLEDGED' | string;

export type BreakingAttributionStatus =
  | 'UNATTRIBUTED'
  | 'MR_OVERRIDDEN'
  | 'MR_FAILED_MERGED'
  | 'MR_PASSED_UNDETECTED'
  | 'DIRECT_PUSH_SUSPECTED'
  | 'MANUAL_ROLLBACK'
  | 'PIPELINE_OR_DEP_CHANGE'
  | string;

export interface BreakingChangeEventDTO {
  id: number;
  source: BreakingAuditSource;
  publish_run_id?: number | null;
  git_repo_id?: number | null;
  bundle_id?: number | null;
  bundle_name: string;
  schema_name: string;
  from_schema_id?: number | null;
  from_version: number;
  to_schema_id: number;
  to_version: number;
  from_commit_sha?: string;
  to_commit_sha?: string;
  attribution_status?: BreakingAttributionStatus;
  attribution_summary?: string;
  attributed_at?: string | null;
  primary_mr_run_id?: number | null;
  primary_mr_iid?: number | null;
  related_mr_run_ids?: number[];
  breaking_count: number;
  affected_count: number;
  breaking_rules: BreakingRuleViolation[];
  affected_dependents: AffectedDependent[];
  status: BreakingAuditStatus;
  triggered_by: string;
  acknowledged_by?: number | null;
  acknowledged_by_name: string;
  acknowledge_note: string;
  acknowledged_at?: string | null;
  created_at: string;
  updated_at: string;
}

export interface BreakingChangeEventListResponse {
  items: BreakingChangeEventDTO[];
  total: number;
  open_count: number;
  page: number;
  page_size: number;
}

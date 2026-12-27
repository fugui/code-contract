import type {
  ProtoCategory,
} from './ledger';
import type {
  ProtoFileDTO,
} from './docs';

// =====================================================================
// M25: Git 仓库、Monorepo 多包 (Bundles) 与只读一致性对账契约类型
// =====================================================================

export type GitProviderType = 'GITLAB' | 'GITHUB' | 'GITEA' | 'CUSTOM_GIT';
export type GitAuthType = 'NONE' | 'TOKEN' | 'BASIC' | 'SSH_KEY';
export type GitSyncMode = 'WEBHOOK' | 'POLLING' | 'MANUAL';
export type GitSyncStatus = 'IDLE' | 'RUNNING' | 'SUCCESS' | 'FAILED';
export type MRAutoPublishMode = 'OFF' | 'DRAFT_ONLY' | 'AUTO_ACTIVATE';

export interface GitProtoBundleDTO {
  id: number;
  git_repo_id: number;
  bundle_name: string;
  target_schema_name: string;
  category: ProtoCategory | string;
  subdir_path: string;
  include_dirs: string[];
  entry_files: string[];
  file_globs: string[];
  exclude_globs: string[];
  auto_compile: boolean;
  auto_activate: boolean;
  mr_auto_publish: MRAutoPublishMode | string;
  lint_on_sync: boolean;
  last_sync_commit: string;
  last_sync_at?: string;
  last_schema_id?: number | null;
  description: string;
  created_at: string;
  updated_at: string;
}

export type GitRepoProtoStatus =
  | 'PENDING'
  | 'HAS_PROTO'
  | 'NO_PROTO'
  | 'NO_LOCAL_CACHE'
  | 'EXCLUDED'
  | 'SYNC_FAILED';

export interface RegexRewriteRuleDTO {
  id: string;
  pattern: string;
  replacement: string;
  multiline?: boolean;
}

export interface RepoNormalizeConfigDTO {
  disabled_rules?: string[];
  regex_rewrites?: RegexRewriteRuleDTO[];
  import_rewrites?: Record<string, string>;
  exempt_files?: string[];
  quarantined_files?: string[];
}

export interface GitRepoDTO {
  id: number;
  platform_repo_id: number;
  source_mode?: 'PLATFORM_SHARED' | string;
  sync_strategy?: 'FETCH_AND_READ' | 'LOCAL_CACHE_ONLY' | string;
  proto_status?: GitRepoProtoStatus | string;
  sync_enabled?: boolean;
  subsystem_slug?: string;
  export_target_subsystem?: string;
  export_target_repo_dir?: string;
  effective_export_dir?: string;
  has_export_override?: boolean;
  strip_prefixes?: string[];
  path_rewrites?: Record<string, string>;
  repo_normalize_config?: RepoNormalizeConfigDTO;
  collect_globs?: string[];
  exclude_globs?: string[];
  service_group?: string;
  department_id?: number;
  department_name?: string;
  owner_id?: number;
  owner_name?: string;
  is_platform_active?: boolean;
  resolved_branch?: string;
  last_fetched_at?: string | null;
  ref_commit_time?: string | null;
  last_collected_commit?: string;
  resolved_ref_type?: string;
  is_stale?: boolean;
  whitelist_count?: number;
  normalized_count?: number;
  quarantined_count?: number;
  external_copy_count?: number;
  name: string;
  provider: GitProviderType | string;
  repo_url: string;
  api_base_url: string;
  default_branch: string;
  auth_type: GitAuthType | string;
  has_credentials: boolean;
  credential_hint: string;
  has_webhook_secret: boolean;
  sync_mode: GitSyncMode | string;
  poll_interval_sec: number;
  auto_compile: boolean;
  auto_activate: boolean;
  lint_on_sync: boolean;
  last_sync_at?: string;
  last_sync_commit: string;
  last_sync_status: GitSyncStatus | string;
  last_sync_error: string;
  description: string;
  created_by: number;
  created_at: string;
  updated_at: string;
  bundles: GitProtoBundleDTO[];
}

export interface GitRepoBundleInput {
  bundle_name: string;
  target_schema_name: string;
  category?: ProtoCategory;
  subdir_path?: string;
  include_dirs?: string[];
  entry_files?: string[];
  file_globs?: string[];
  exclude_globs?: string[];
  auto_compile?: boolean;
  auto_activate?: boolean;
  mr_auto_publish?: MRAutoPublishMode;
  lint_on_sync?: boolean;
  description?: string;
}

export interface UpdateGitRepoPayload {
  sync_strategy?: GitSyncStrategy | string;
  sync_enabled?: boolean;
  sync_mode?: GitSyncMode;
  poll_interval_sec?: number;
  auto_compile?: boolean;
  auto_activate?: boolean;
  lint_on_sync?: boolean;
  description?: string;
}

export type GitConsistencyItemStatus = 'in_sync' | 'modified' | 'remote_only' | 'db_only';

export interface GitConsistencyItemDTO {
  bundle_id: number;
  bundle_name: string;
  target_schema_name: string;
  file_path: string;
  status: GitConsistencyItemStatus | string;
  remote_sha256?: string;
  db_sha256?: string;
  db_version?: number;
}

export interface GitConsistencySummaryDTO {
  in_sync: number;
  modified: number;
  remote_only: number;
  db_only: number;
}

export interface GitConsistencyReportDTO {
  repo_id: number;
  repo_name: string;
  bundle_id?: number | null;
  branch: string;
  commit_sha: string;
  head_commit_sha?: string;
  in_sync: boolean;
  remote_only_files: string[];
  db_only_files: string[];
  modified_files: string[];
  summary: GitConsistencySummaryDTO;
  items: GitConsistencyItemDTO[];
  checked_at: string;
}

export interface TriggerGitSyncResponse {
  repo_id: number;
  bundle_id?: number;
  branch: string;
  status: GitSyncStatus | string;
}

export interface GitRepoBranchesResponse {
  default_branch: string;
  branches: string[];
}

export interface GitSyncCompletedEventPayload {
  repo_id: number;
  repo_name?: string;
  branch?: string;
  commit_sha?: string;
  status: GitSyncStatus | string;
  files_updated?: number;
  compiled_schema_id?: number;
  message?: string;
}


// =====================================================================
// ADR-26 r4 & ADR-27: 平台唯一真值源、500+ 同步作业、方案 A 治理与双视图懒加载类型契约
// =====================================================================

export type GitSourceMode = 'PLATFORM_SHARED';
export type GitSyncStrategy = 'FETCH_AND_READ' | 'LOCAL_CACHE_ONLY';
export type SyncJobScope = 'ALL' | 'DEPARTMENT' | 'SERVICE_GROUP' | 'FAILED_ONLY' | 'SELECTED';
export type SyncCachePolicy = 'CACHE_ONLY' | 'FETCH_MISSING';
export type SyncJobStatus = 'RUNNING' | 'COMPLETED' | 'PARTIAL_FAILED' | 'FAILED';

export interface SyncJobErrorItemDTO {
  git_repo_id: number;
  repo_name: string;
  error: string;
}

export interface ProtoSyncJobDTO {
  id: number;
  scope: SyncJobScope | string;
  cache_policy: SyncCachePolicy | string;
  status: SyncJobStatus | string;
  total_repos: number;
  processed_repos: number;
  has_proto_count: number;
  no_proto_count: number;
  no_cache_count: number;
  failed_count: number;
  skipped_unchanged_count: number;
  error_summary?: SyncJobErrorItemDTO[];
  triggered_by: string;
  started_at: string;
  finished_at?: string | null;
}

export interface SyncJobProgressEventPayload {
  job_id: number;
  scope: string;
  cache_policy: string;
  status: string;
  total_repos: number;
  processed_repos: number;
  has_proto_count: number;
  no_proto_count: number;
  no_cache_count: number;
  failed_count: number;
  skipped_unchanged_count: number;
  error_summary?: SyncJobErrorItemDTO[];
  started_at: string;
  finished_at?: string | null;
}

export interface GitReposSyncSummaryDTO {
  platform_active_total: number;
  aligned_total: number;
  pending_count: number;
  has_proto_count: number;
  no_proto_count: number;
  no_local_cache_count: number;
  excluded_count: number;
  sync_failed_count: number;
  shared_write_enabled: boolean;
  service_groups: string[];
  subsystems?: { id: number; identifier: string }[];
  latest_job?: ProtoSyncJobDTO | null;
}

export interface SyncAllGitReposPayload {
  scope?: SyncJobScope | string;
  cache_policy?: SyncCachePolicy | string;
  department_id?: number;
  service_group?: string;
  repo_ids?: number[];
  force_recompile?: boolean;
  skip_compile?: boolean;
  sync?: boolean;
}

export interface BuiltinRuleMetaDTO {
  id: string;
  code: string;
  name: string;
  description: string;
  default_enabled: boolean;
}

export interface SharedBaseSourceSpecDTO {
  path_hint: string;
  priority: number;
  include_globs?: string[];
  description?: string;
}

export interface PoolReconcileConfigDTO {
  closure_only?: boolean;
  enable_r7_auto_fix?: boolean;
  max_r7_rounds?: number;
  enable_r8_quarantine?: boolean;
  max_r8_rounds?: number;
  block_on_unresolved_conflict?: boolean;
}

export interface PoolStripCollisionDTO {
  post_strip_path: string;
  pre_strip_paths: string[];
  repo_ids: number[];
  repo_names: string[];
}

export interface GlobalGovernanceSectionDTO {
  collect_globs?: string[];
  exclude_globs?: string[];
  exclude_subsystems?: string[];
  exclude_repo_patterns?: string[];
  enabled_rules?: string[];
  default_syntax?: 'auto' | 'proto2' | 'proto3' | string;
  strip_pg_segment?: boolean;
  import_rewrites?: Record<string, string>;
  implicit_symbol_imports?: Record<string, string>;
  regex_rewrites?: RegexRewriteRuleDTO[];
  shared_base_sources?: SharedBaseSourceSpecDTO[];
  pool_reconcile?: PoolReconcileConfigDTO;
}

export interface RepoGovernanceSpecDTO {
  platform_repo_id?: number;
  sync_enabled?: boolean;
  sync_strategy?: string;
  export_target_subsystem?: string;
  export_target_repo_dir?: string;
  strip_prefixes?: string[];
  path_rewrites?: Record<string, string>;
  collect_globs?: string[];
  exclude_globs?: string[];
  extra_exclude_globs?: string[];
  disabled_rules?: string[];
  regex_rewrites?: RegexRewriteRuleDTO[];
  import_rewrites?: Record<string, string>;
  exempt_files?: string[];
  quarantined_files?: string[];
}

export interface GovernanceConfigDocDTO {
  schema_version: string;
  revision: number;
  global: GlobalGovernanceSectionDTO;
  repos?: Record<string, RepoGovernanceSpecDTO>;
}

export interface ProtoGovernanceConfigResponse {
  doc: GovernanceConfigDocDTO;
  revision: number;
  config_sha256: string;
  builtin_rules: BuiltinRuleMetaDTO[];
}

export interface ExportTargetCollisionDTO {
  target_subsystem: string;
  target_repo_dir: string;
  repo_ids: number[];
  repo_names: string[];
}

export interface IntraRepoPathCollisionDTO {
  mapped_path: string;
  source_paths: string[];
}

export interface DryRunPathMappingDTO {
  raw_path: string;
  clean_path: string;
  raw_syntax_ok: boolean;
  clean_syntax_ok: boolean;
  status: string;
  status_reason?: string;
  applied_rules?: string[];
  line_preserving: boolean;
  unified_diff?: string;
}

export interface RepoGovernanceDryRunResultDTO {
  git_repo_id: number;
  repo_name: string;
  before_target_dir: string;
  after_target_dir: string;
  global_collisions?: ExportTargetCollisionDTO[];
  path_collisions?: IntraRepoPathCollisionDTO[];
  total_files: number;
  raw_syntax_pass_count: number;
  clean_syntax_pass_count: number;
  quarantined_count: number;
  raw_syntax_pass_rate: number;
  clean_syntax_pass_rate: number;
  files: DryRunPathMappingDTO[];
}

export interface GlobalGovernanceDryRunResultDTO {
  schema_valid: boolean;
  validation_error?: string;
  global_collisions?: ExportTargetCollisionDTO[];
  pool_strip_collisions?: PoolStripCollisionDTO[];
  affected_repos: RepoGovernanceDryRunResultDTO[];
}

export interface UpdateGitRepoGovernancePayload {
  sync_enabled?: boolean;
  sync_strategy?: GitSyncStrategy | string;
  export_target_subsystem?: string;
  export_target_repo_dir?: string;
  strip_prefixes?: string[];
  path_rewrites?: Record<string, string>;
  collect_globs?: string[];
  exclude_globs?: string[];
  disabled_rules?: string[];
  regex_rewrites?: RegexRewriteRuleDTO[];
  import_rewrites?: Record<string, string>;
  exempt_files?: string[];
  quarantined_files?: string[];
}

export interface ApplyGovernanceResponse {
  revision: number;
  config_sha256: string;
  processed_count: number;
  succeeded_count: number;
  failed_count: number;
  errors?: Record<string, string>;
}

export interface BaselineReportRepoItemDTO {
  git_repo_id: number;
  repo_name: string;
  subsystem_slug?: string;
  proto_status?: string;
  source_mode: string;
  sync_strategy?: string;
  last_sync_status: string;
  whitelist_files: number;
  normalized_files: number;
  quarantined_files: number;
  external_copies?: number;
  external_copy_files?: number;
  compiled_bundles: number;
  bundle_count?: number;
  total_bundles?: number;
  compile_errors?: string[];
}

export interface BaselineReportDTO {
  generated_at?: string;
  total_repos: number;
  has_proto_repos?: number;
  no_proto_repos?: number;
  no_cache_repos?: number;
  excluded_repos?: number;
  failed_repos?: number;
  whitelist_files: number;
  collected_files?: number;
  normalized_files: number;
  quarantined_files: number;
  external_copy_files?: number;
  syntax_pass_rate: number;
  total_bundles?: number;
  compiled_bundles?: number;
  compile_pass_rate: number;
  error_distribution: Record<string, number>;
  repos: BaselineReportRepoItemDTO[];
}

export interface ArchAssignmentSuggestionDTO {
  git_repo_id: number;
  repo_name: string;
  platform_repo_id: number;
  service_group: string;
  recommended_subsystem_id?: number | null;
  recommended_subsystem?: string;
  recommended_module_id?: number | null;
  recommended_module?: string;
  confidence: 'HIGH' | 'MEDIUM' | 'LOW' | string;
  reason: string;
}

export interface ProtoTreeRepoGroupDTO {
  subsystem_slug: string;
  raw_subsystem_slug?: string;
  export_target_repo_dir?: string;
  git_repo_id: number;
  git_repo_name: string;
  source_mode: string;
  sync_strategy: string;
  is_stale: boolean;
  last_sync_at?: string | null;
  total_count?: number;
  normalized_count?: number;
  quarantined_count?: number;
  files: ProtoFileDTO[];
}

export interface ProtoTreePackageGroupDTO {
  package_name: string;
  total_count?: number;
  normalized_count?: number;
  quarantined_count?: number;
  files: ProtoFileDTO[];
}

export type ProtoFilesTreeResponse =
  | {
      view: 'subsystem';
      total: number;
      summary_only?: boolean;
      groups: ProtoTreeRepoGroupDTO[];
    }
  | {
      view: 'package';
      total: number;
      summary_only?: boolean;
      groups: ProtoTreePackageGroupDTO[];
    };

export interface ProtoImportOwnerDTO {
  id: number;
  logical_path: string;
  owner_git_repo_id: number;
  owner_bundle_id: number;
  source: 'MANUAL' | 'BASE_LIB' | 'AUTO' | string;
  updated_by: string;
  updated_at: string;
}

export interface ProtoImportOwnerListResponse {
  items: ProtoImportOwnerDTO[];
  total: number;
  page: number;
  page_size: number;
}

export interface ImportCandidateDTO {
  git_repo_id: number;
  repo_name: string;
  bundle_id: number;
  bundle_name: string;
  category: string;
  logical_path: string;
  repo_file_path: string;
}

export interface ImportAmbiguityItemDTO {
  logical_path: string;
  candidates: ImportCandidateDTO[];
}

export interface SymbolConflictCandidateDTO {
  proto_file_id: number;
  git_repo_id: number;
  repo_name: string;
  bundle_id: number;
  bundle_name: string;
  category: string;
  logical_path: string;
  repo_file_path: string;
  content_sha256: string;
  is_external_copy: boolean;
}

export interface SymbolConflictItemDTO {
  symbol_kind: string;
  symbol_full_name: string;
  content_matches: boolean;
  candidates: SymbolConflictCandidateDTO[];
}

export interface ProtoConflictsReportDTO {
  import_ambiguities: ImportAmbiguityItemDTO[];
  symbol_conflicts: SymbolConflictItemDTO[];
}

export interface ResolveProtoConflictInput {
  kind: 'IMPORT' | 'SYMBOL';
  logical_path?: string;
  symbol_full_name?: string;
  owner_git_repo_id: number;
  owner_bundle_id: number;
}


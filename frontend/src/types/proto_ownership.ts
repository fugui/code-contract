export type ProtoOwnerMatchStatus =
  | 'PENDING'
  | 'MATCHED_EXACT'
  | 'MATCHED_REPO_ROOT'
  | 'MATCHED_SUBSYSTEM_FALLBACK'
  | 'AMBIGUOUS'
  | 'EXEMPT_SHARED_BASE'
  | 'EXTERNAL_COPY'
  | 'UNMATCHED_NO_REPO_MODULE'
  | 'UNMATCHED_NO_SUBDIR';

export type ProtoOwnerGapReason = '' | 'NO_REPO_MODULE' | 'NO_SUBDIR' | 'AMBIGUOUS';

export interface ProtoOwnerCandidateDTO {
  element_id: number;
  code: string;
  name: string;
  subdir?: string;
}

export interface ReconcileOwnershipResultDTO {
  product_id: number;
  processed_count: number;
  updated_count: number;
  status_counts: Record<string, number>;
  duration_ms: number;
}

export interface ProtoOwnershipGapFileDTO {
  proto_file_id: number;
  file_path: string;
  repo_file_path: string;
  owner_match_status: ProtoOwnerMatchStatus | string;
  owner_gap_reason: ProtoOwnerGapReason | string;
  candidates?: ProtoOwnerCandidateDTO[];
}

export interface ProtoOwnershipGapRepoDTO {
  git_repo_id: number;
  platform_repo_id: number;
  repo_name: string;
  subsystem_element_id?: number;
  subsystem_code: string;
  subsystem_name: string;
  total_files: number;
  matched_exact_files: number;
  gap_file_count: number;
  primary_gap_reason: string;
  status_counts: Record<string, number>;
  sample_files?: ProtoOwnershipGapFileDTO[];
}

export interface ProtoOwnershipGapSubsystemDTO {
  subsystem_element_id?: number;
  subsystem_code: string;
  subsystem_name: string;
  total_files: number;
  matched_exact_files: number;
  gap_file_count: number;
  coverage_ratio: number;
  repos: ProtoOwnershipGapRepoDTO[];
}

export interface ProtoOwnershipGapsSummaryDTO {
  total_files: number;
  matched_exact_files: number;
  matched_repo_root_files: number;
  subsystem_fallback_files: number;
  ambiguous_files: number;
  exempt_shared_base_files: number;
  external_copy_files: number;
  unmatched_no_repo_module_files: number;
  unmatched_no_subdir_files: number;
  pending_files: number;
  total_gap_files: number;
  module_coverage_ratio: number;
  effective_coverage_ratio: number;
  status_counts: Record<string, number>;
}

export interface ProtoOwnershipGapsResponseDTO {
  product_id: number;
  summary: ProtoOwnershipGapsSummaryDTO;
  subsystems: ProtoOwnershipGapSubsystemDTO[];
  ambiguous_files: ProtoOwnershipGapFileDTO[];
}

export interface DuplicateSupplyCandidateDTO {
  proto_file_id: number;
  git_repo_id: number;
  platform_repo_id: number;
  repo_name: string;
  bundle_id: number;
  subsystem_element_id?: number;
  subsystem_name?: string;
  repo_file_path: string;
  clean_rel_path: string;
  content_sha256: string;
  is_winner: boolean;
  unique_symbols?: string[];
}

export interface DuplicateSupplyItemDTO {
  logical_path: string;
  repo_count: number;
  file_copies: number;
  content_identical: boolean;
  has_manual_owner: boolean;
  recommended_action: 'EXEMPT_OR_REMEDIATE' | 'REMEDIATE' | string;
  symbol_diff?: Record<string, string[]>;
  candidates: DuplicateSupplyCandidateDTO[];
}

export interface DuplicateSuppliesResponseDTO {
  product_id: number;
  total: number;
  items: DuplicateSupplyItemDTO[];
}

export interface ExemptDuplicateSuppliesResponseDTO {
  added_globs: string[];
  exempt_globs: string[];
  reconcile_summary: ReconcileOwnershipResultDTO;
}

export interface RemediateDuplicatePlanItemDTO {
  plan_id: string;
  git_repo_id: number;
  repo_name?: string;
  status: string;
  total_items?: number;
}

export interface RemediateDuplicateSuppliesResponseDTO {
  plans: RemediateDuplicatePlanItemDTO[];
  skipped_repos?: string[];
}

export interface OverrideProtoOwnershipRequestDTO {
  owner_element_id?: number;
  reset_auto?: boolean;
  rationale?: string;
}

export interface ProtoFileOwnershipRecordDTO {
  id: number;
  file_path: string;
  owner_element_id?: number | null;
  owner_subsystem_element_id?: number | null;
  owner_match_status: ProtoOwnerMatchStatus | string;
  owner_gap_reason?: string;
  owner_manual_override: boolean;
}

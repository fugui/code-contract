import type { FiveStateRadarDTO } from './catalog';

export type HealthGrade = 'EXCELLENT' | 'GOOD' | 'SUBHEALTH' | 'CRITICAL';

export interface ViolatedProcessStat {
  arch_process_id: number;
  arch_process_code: string;
  arch_process_name: string;
  violation_count: number;
  subsystem_id?: number;
  subsystem_name?: string;
}

export interface OrphanServiceSummary {
  service_name: string;
  schema_id: number;
  schema_name: string;
  operation_count: number;
}

export interface HealthScoreDTO {
  total: number;
  grade: HealthGrade;
  arch_sub_score: number;
  asset_sub_score: number;
  regression_sub_score: number;
  action_hints: string[];
}

export interface DriftRadarDTO {
  verified_edges: number;
  active_violation_edges: number;
  top_violated_processes: ViolatedProcessStat[];
}

export interface ContractAssetsDTO {
  total_active_services: number;
  claimed_services: number;
  orphan_services: number;
  claimed_ratio: number;
  multi_impl_contract_count?: number;
  multi_impl_service_count?: number;
  design_module_owned_services?: number;
  design_subsystem_covered_services?: number;
  design_coverage_ratio?: number;
  top_orphan_services: OrphanServiceSummary[];
}

export interface RegressionDefenseDTO {
  gate_evaluations_30d: number;
  blocked_count_30d: number;
  pass_rate_30d: number;
  unhealthy_suite_processes_7d: number;
  has_evaluations_30d?: boolean;
  active_golden_suite_count?: number;
  golden_covered_services?: number;
  golden_service_coverage_ratio?: number;
}

export interface RemediationConvergenceDTO {
  total_repos_with_plans: number;
  pending_review_count: number;
  ready_or_in_progress: number;
  verified_plan_count: number;
  total_auto_fix_items: number;
  verified_auto_fix_items: number;
  convergence_rate: number;
}

export interface StaticComplianceDTO {
  compliance_score: number;
  comment_coverage_rate: number;
  naming_pass_rate: number;
  duplicate_group_count: number;
  pending_vocab_terms: number;
  recent_mr_blocked_count: number;
  total_proto_files: number;
  remediation_convergence?: RemediationConvergenceDTO;
}

export interface EventChannelSummaryDTO {
  total_bindings: number;
  enabled_bindings: number;
  stateful_bindings: number;
  captured_events_7d: number;
  attributed_events_7d: number;
  unattributed_events_7d: number;
  inject_ready_agents: number;
  probe_ready_agents: number;
  enabled_policies: number;
}

export interface DashboardOverviewDTO {
  health_score: HealthScoreDTO;
  drift_radar: DriftRadarDTO;
  contract_assets: ContractAssetsDTO;
  regression_defense: RegressionDefenseDTO;
  static_compliance?: StaticComplianceDTO;
  five_state_radar?: FiveStateRadarDTO;
  event_channel?: EventChannelSummaryDTO;
}

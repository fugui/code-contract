export type CIGateStatus =
  | 'RUNNING'
  | 'PASSED'
  | 'GATED_VIOLATION'
  | 'GATED_BREAKING_DIFF'
  | 'GATED_ENV_NOT_READY'
  | 'GATED_ENV_BUSY'
  | 'SUITE_NOT_FOUND'
  | 'REJECTED'
  | 'ERROR'
  | string;

export interface GateUnconsumedEvent {
  record_id: number;
  topic: string;
  plan_idempotency_key?: string;
  status: string;
  attempts: number;
  event_record_id?: number;
  injected_action_id?: number | null;
  error_message?: string;
}

export interface CIGateRunDTO {
  id: number;
  gate_run_no: string;
  version_id?: number;
  decoder_fingerprint?: string;
  arch_process_id: number;
  env_agent_id: number;
  arch_process_name: string;
  agent_name: string;
  agent_scope: 'SHARED' | 'PRIVATE' | string;
  agent_owner_id: number;
  golden_suite_id?: number | null;
  replay_task_id?: number | null;
  csg_strategy: string;
  csg_addr: string;
  gate_status: CIGateStatus;
  reject_code: string;
  http_status: number;
  error_message: string;
  violation_count: number;
  passed_requests: number;
  total_requests: number;
  duration_ms: number;
  markdown_report: string;
  unconsumed_events?: GateUnconsumedEvent[];
  caller_repo: string;
  caller_commit_sha: string;
  caller_mr_iid?: number | null;
  pipeline_url: string;
  triggered_by: string;
  is_ci_token: boolean;
  started_at: string;
  finished_at?: string | null;
  created_at: string;
  updated_at: string;
}

export interface CIGateRunListQuery {
  page?: number;
  page_size?: number;
  gate_status?: string;
  arch_process_id?: number | string;
  env_agent_id?: number | string;
  search?: string;
}

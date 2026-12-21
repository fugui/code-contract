import type { Process } from './agent';
import type { FrameSideAnatomyDTO } from './recording';
import type { EventInjectionPlan, EventTraceEntry } from './contract_event';

export interface FieldDiff {
  field_path: string;
  diff_kind: 'MODIFIED' | 'ADDED' | 'REMOVED';
  expected: unknown;
  actual: unknown;
}

export interface MockTraceEvent {
  record_id?: number | string;
  seq_no?: number;
  sno: string;
  service_name: string;
  operation: string;
  tier?: string; // SCOPED_HIT | SCOPED_SEQ_HIT | GLOBAL_FALLBACK_HIT | INFRA_FALLBACK_HIT | MNG_HIT | ONEWAY_HIT | MOCK_MISS
  hit_kind: 'EXACT_HASH' | 'ORDER_FALLBACK' | 'INFRA_FALLBACK' | 'MISS' | string;
  healed_fields?: string[];
  is_miss: boolean;
  hit?: boolean;
  peer_addr?: string;
  error_message?: string;
  timestamp_ns?: number;
}

export type CSGReplayStrategy =
  | 'PASSTHROUGH'
  | 'CLIENT_INJECT'
  | 'PUB_STUB'
  | 'MOCK_SERVER';

export interface CSGResolution {
  service_name: string;
  strategy: string;
  original_addr?: string;
  effective_addr?: string;
  resolved_by_sub?: boolean;
  pub_stub_active?: boolean;
  mesh_rewritten?: boolean;
  note?: string;
}

export interface DialTargetCandidate {
  service_name: string;
  instance_name?: string;
  pid: number;
  dial_addr?: string;
  raw_addr?: string;
  addr?: string;
  host_ip?: string;
  port?: number;
  proc_name?: string;
  work_dir?: string;
  transport: string;
  source?: string;
}

export interface AmbiguousTargetErrorPayload {
  code: 'AMBIGUOUS_TARGET';
  error: string;
  candidates: DialTargetCandidate[];
}

export function eventPIDRecoveryHint(proc: Process | undefined, hasPlans: boolean): string {
  if (!hasPlans || proc?.probe_status !== 'WAITING_PROC' || !proc.csg_endpoint?.trim() ||
      proc.probe_desired_state === 'DISARMED' || proc.need_reconnect) return '';
  return '新任务将尝试在同一端点找回进程，并核对租户 UID。';
}

export function candidateToDialAddr(c: DialTargetCandidate): string {
  const direct = (c.dial_addr || '').trim();
  if (direct) return direct;
  if (c.host_ip && c.port) {
    return `${c.host_ip}:${c.port}`;
  }
  const raw = (c.raw_addr || c.addr || '').trim();
  return raw.replace(/^(?:tcp|dophi_mesh):\/\/(?:ipv4:)?/i, '');
}

export function extractAmbiguousTargetPayload(err: unknown): AmbiguousTargetErrorPayload | null {
  if (!err || typeof err !== 'object') return null;
  const record = err as { data?: unknown; code?: unknown; error?: unknown; candidates?: unknown };
  const body =
    record.data && typeof record.data === 'object'
      ? (record.data as { code?: unknown; error?: unknown; candidates?: unknown })
      : record;
  if (body.code !== 'AMBIGUOUS_TARGET' || !Array.isArray(body.candidates) || body.candidates.length === 0) {
    return null;
  }
  return {
    code: 'AMBIGUOUS_TARGET',
    error: typeof body.error === 'string' && body.error ? body.error : '存在多个同名候选实例，请选择具体拨号目标',
    candidates: body.candidates as DialTargetCandidate[],
  };
}

export interface CSGSandboxReport {
  strategy: CSGReplayStrategy;
  csg_addr?: string;
  mock_csg_addr?: string;
  resolutions?: CSGResolution[];
  sandbox_subscribed_svcs?: string[];
  unpublished_stubs?: string[];
  mesh_rewrites?: number;
  real_csg_leak_count: number;
  cleanup_completed: boolean;
  error_code?: string;
  error_message?: string;
  resolved_csg_endpoint?: string;
  resolved_tenant_root?: string;
  resolve_source?: string;
  resolved_dial_addr?: string;
  resolved_transport?: string;
  resolved_pid?: number;
  registered_dial_addr?: string;
  dial_target_adapted?: boolean;
  strict_pin?: boolean;
  strict_pin_overridden?: boolean;
  adaptation_note?: string;
  candidates?: DialTargetCandidate[];
}

export interface ReplayTask {
  version_id?: number;
  decoder_fingerprint?: string;
  rediff_of_task_id?: number;
  id: string;
  task_no: string;
  name: string;
  trigger_source?: string;
  session_id?: string | number | null;
  golden_suite_id?: string | number | null;
  arch_process_id?: string | number;
  source_process_id?: string | number | null;
  target_process_id?: string | number | null;
  agent_id: string | number;
  lifecycle_state: 'PENDING' | 'ARMED' | 'INJECTING' | 'COMPLETED' | 'CANCELLED' | 'FAILED';
  result_status: 'PASS' | 'FAILED' | 'MOCK_MISS' | 'TIMEOUT' | 'ERROR';
  total_requests: number;
  passed_requests: number;
  failed_requests: number;
  mock_miss_requests: number;
  timeout_requests: number;
  error_requests: number;
  mock_hit_count?: number;
  mock_miss_count?: number;
  violation_count?: number;
  extra_ignore_paths?: string[];
  mock_events?: MockTraceEvent[];
  event_injection_plans?: EventInjectionPlan[];
  csg_strategy?: CSGReplayStrategy;
  csg_sandbox_report?: CSGSandboxReport;
  resolved_csg_endpoint?: string;
  resolve_source?: string;
  resolved_dial_addr?: string;
  resolved_transport?: string;
  resolved_pid?: number;
  registered_dial_addr?: string;
  dial_target_adapted?: boolean;
  error_message?: string;
  created_at?: string;
  updated_at?: string;
}

export interface AssertionEvalResult {
  rule_index: number;
  target: string;
  path?: string;
  operator: string;
  expected?: unknown;
  actual?: unknown;
  passed: boolean;
  reason?: string;
}

export interface MockMatchWarning {
  service_name: string;
  operation: string;
  tier: string;
  hit_kind: string;
  code: string;
  message: string;
}

export interface ReplayItem {
  id: string;
  task_id: string;
  record_id?: string | number;
  suite_item_id?: string | number;
  /** 任务内执行顺序 (1..M)，与 RpcRecordSummary.seq_no（会话捕获序 1..N）同名不同义；展示时统一标为「任务内 #N」。 */
  seq_no?: number;
  sno: string;
  service_name: string;
  operation: string;
  result_status: 'PASS' | 'FAILED' | 'MOCK_MISS' | 'TIMEOUT' | 'ERROR';
  failed_layer?: number;
  latency_us: number;
  actual_status_code?: number;
  baseline_status_code?: number;
  header_diff_passed: boolean;
  field_diffs?: FieldDiff[];
  actual_payload?: Record<string, unknown> | unknown;
  mock_trace?: MockTraceEvent[] | MockTraceEvent;
  event_injection_snapshot?: EventInjectionPlan[];
  event_trace?: EventTraceEntry[];
  req_fingerprint?: string;
  verification_mode?: 'BASELINE_DIFF' | 'ASSERTION_ONLY' | string;
  assertion_results?: AssertionEvalResult[];
  mock_match_warnings?: MockMatchWarning[];
  error_message?: string;
  created_at?: string;
}

export interface ReplayItemDetailDTO {
  item: ReplayItem;
  baseline_rsp_anatomy: FrameSideAnatomyDTO;
  actual_rsp_anatomy?: FrameSideAnatomyDTO;
}

export interface ReplayPreflightWarning {
  code: 'FILTERED_SYNC_EGRESS' | 'STATIC_DEP_FILTERED_BY_NOISE' | string;
  severity: 'HIGH' | 'MEDIUM' | string;
  service_name: string;
  operation?: string;
  count?: number;
  message: string;
}

export interface ReplayPreflightResp {
  session_id: number | string;
  has_high_risk: boolean;
  warnings: ReplayPreflightWarning[];
  filtered_sync_egress: Array<{
    direction: string;
    service_name: string;
    operation: string;
    req_type?: string;
    count: number;
  }>;
  infra_mock_count: number;
  stateful_replay_note: string;
  event_channel_ready?: boolean;
  stateful_bindings?: string[];
}

export interface InfraMockFixtureDTO {
  id: number | string;
  product_id: number;
  service_name: string;
  operation: string;
  status_code: string | number;
  rsp_payload_json: Record<string, unknown> | unknown;
  source_record_id?: number | string | null;
  enabled: boolean;
  description?: string;
  created_by?: string;
  updated_by?: string;
  created_at?: string;
  updated_at?: string;
}

export interface NoiseDependencyConflictDTO {
  rule: string;
  service_name: string;
  proto_service_name?: string;
  consumer_count: number;
}

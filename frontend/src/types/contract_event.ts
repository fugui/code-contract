export interface ContractEventCapability {
  target_filter?: boolean;
  supported: boolean;
  probe_ready: boolean;
  inject_ready: boolean;
  mount_points?: string[];
  detail?: string;
}

export interface ContractEventBinding {
  dependency_group?: string;
  controller_role?: string;
  controller_service_name?: string;
  publisher_arg?: string;
  id: number | string;
  product_id?: number;
  version_id?: number;
  topic: string;
  correlation_field: string;
  correlation_offset: number;
  payload_schema: string;
  publisher_process_id?: number | null;
  subscriber_process_id?: number | null;
  entry_service_name?: string;
  entry_operation?: string;
  stateful: boolean;
  enabled: boolean;
  description?: string;
  created_by?: number;
  updated_by?: number;
  created_at?: string;
  updated_at?: string;
}

export interface ContractEventRecord {
  id: number | string;
  occurred_at: string;
  product_id?: number;
  session_id: number | string;
  topic: string;
  side: 'PUB' | 'DELIVER' | string;
  payload_sha256: string;
  payload_json?: Record<string, unknown>;
  trace_id?: string;
  span_id?: string;
  father_span_id?: string;
  correlation?: Record<string, unknown>;
  pid?: number;
  process_name?: string;
  tenant_root?: string;
  binding_id?: number | null;
  binding_ids?: number[];
  process_id?: number;
  uid?: number;
}

export interface EventInjectionPlan {
  plan_id?: string;
  target_record_id: number;
  precondition_item_id: number;
  event_record_id?: number | null;
  topic: string;
  payload_snapshot?: string;
  correlation_field?: string;
  correlation_offset: number;
  consumer_operation?: string;
  consumer_service_name?: string;
  consumer_field_num?: number;
  recorded_trace_id?: number;
  action_id_rewrite_map?: Record<string, number>;
  idempotency_key: string;
}

export type EventTraceStatus =
  | 'injected'
  | 'consumed'
  | 'injected_not_consumed'
  | 'inject_disabled'
  | 'inject_failed';

export interface EventTraceEntry {
  plan_idempotency_key?: string;
  first_send_at_ns?: number;
  record_id: number | string;
  precondition_item_id: number | string;
  event_record_id?: number | string;
  topic: string;
  idempotency_key?: string;
  recorded_trace_id?: number | string;
  replay_trace_id?: number | string;
  correlation_field?: string;
  original_action_id?: number | null;
  injected_action_id?: number | null;
  status: EventTraceStatus | string;
  attempts: number;
  injected_at_ns?: number;
  consumed_at_ns?: number;
  consumer_operation?: string;
  consumer_tier?: string;
  payload_sha256?: string;
  target_uid?: number;
  error_message?: string;
}

export type GrantTargetType = 'GOLDEN_SUITE' | 'TASK_TEMPLATE' | 'SERVICE_CONTRACT';

export interface ContractEventInjectionGrant {
  id: number | string;
  product_id?: number;
  agent_id: number | string;
  target_type: GrantTargetType | string;
  target_id: string;
  plan_fingerprint: string;
  authorized_by?: number;
  expires_at: string;
  revoked_at?: string | null;
  note?: string;
  created_at?: string;
  updated_at?: string;
}

export interface AgentEventChannelStatusResp {
  agent_id: number | string;
  status?: string;
  event_channel_capability: ContractEventCapability;
}

export interface EventFieldSegmentDTO {
  offset_start: number;
  byte_length: number;
  field_name: string;
  type_name: string;
  raw_hex: string;
  display_value: string;
  is_correlation?: boolean;
}

export interface EventHexLineDTO {
  offset_hex: string;
  hex_cols: string;
  ascii_cols: string;
  highlight_start: number;
  highlight_end: number;
}

export interface EventDataWithTraceDTO {
  trace_id: string;
  span_id: string;
  father_span_id: string;
  raw_data_len: number;
}

export interface EventCorrelationAnatomyDTO {
  field: string;
  offset: number;
  value?: unknown;
  raw_map?: Record<string, unknown>;
}

export interface RelatedEventRpcDTO {
  record_id: string;
  seq_no: number;
  direction: string;
  service_name: string;
  operation: string;
  relation: string;
}

export interface ContractEventAnatomyDTO {
  id: string;
  session_id: string;
  occurred_at: string;
  topic: string;
  side: 'PUB' | 'DELIVER' | string;
  attributed: boolean;
  attribution_label: string;
  payload_schema: string;
  payload_sha256: string;
  payload_length: number;
  pid: number;
  uid: number;
  process_name: string;
  tenant_root?: string;
  binding_id?: string | null;
  publisher_process_id?: string | null;
  subscriber_process_id?: string | null;
  entry_service_name?: string;
  entry_operation?: string;
  stateful: boolean;
  data_with_trace: EventDataWithTraceDTO;
  correlation: EventCorrelationAnatomyDTO;
  decoded_json: Record<string, unknown>;
  field_segments: EventFieldSegmentDTO[];
  raw_hex_lines: EventHexLineDTO[];
  related_rpcs: RelatedEventRpcDTO[];
}

export interface EventReconcileSummaryDTO {
  session_id: number | string;
  topic: string;
  pub_count: number;
  rpc_action_count: number;
  matched_count: number;
  delta: number;
  matched_action_ids?: number[];
  unmatched_event_action_ids?: number[];
  missing_rpc_action_ids?: number[];
}

export interface ReplayClosureEventItemDTO {
  event_record_id: string;
  occurred_at: string;
  topic: string;
  side: string;
  payload_sha256: string;
  correlation_field: string;
  correlation_offset: number;
  correlation_value?: number | null;
  payload_json?: Record<string, unknown>;
  trace_id?: string;
  precondition_record_id: string;
  target_record_id: string;
  attributed: boolean;
  binding_id?: string | null;
  consumer_operation?: string;
}

export interface SuggestEventInjectionPlansResp {
  plans: EventInjectionPlan[];
  events: ReplayClosureEventItemDTO[];
  warnings: string[];
}

export interface CallChainEventNodeDTO {
  id: string;
  occurred_at: string;
  occurred_at_ns: number;
  topic: string;
  side: string;
  attributed: boolean;
  payload_sha256: string;
  payload_json?: Record<string, unknown>;
  trace_id?: string;
  span_id?: string;
  father_span_id?: string;
  correlation?: Record<string, unknown>;
  pid?: number;
  process_name?: string;
  binding_id?: string | null;
  entry_operation?: string;
  linked_record_id?: string;
  link_reason?: string;
}

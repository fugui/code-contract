export interface ContractEventCapability {
  target_filter?: boolean;
  blind_observation?: boolean;
  supported: boolean;
  probe_ready: boolean;
  inject_ready: boolean;
  mount_points?: string[];
  detail?: string;
}

export type EventBindingStatus = 'DRAFT' | 'ENABLED' | 'DISABLED';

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
  correlation_offset: number | null;
  payload_schema: string;
  publisher_process_id?: number | null;
  subscriber_process_id?: number | null;
  entry_service_name?: string;
  entry_operation?: string;
  status?: EventBindingStatus;
  stateful: boolean;
  enabled: boolean;
  inject_enabled?: boolean;
  catalog_id?: number | null;
  locked_catalog_sha256?: string;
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
  reference_type?: string;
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

export type EventPolicyMode = 'OFF' | 'MANUAL' | 'MANUAL_CI';

export interface AgentEventPolicy {
  csg_endpoint: string;
  bound_tenant_uid: number | null;
  mode: EventPolicyMode;
  topics: string[];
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
  relative_offset_us?: number;
  window_status?: 'IN_WINDOW' | 'BEFORE_ROOT' | 'AFTER_CHAIN';
  window_delta_us?: number;
  window_warning?: string;
  cross_side_deliver_count?: number;
  cross_side_confidence?: string;
  cross_side_delivers?: CrossSideDeliveryRefDTO[];
}

export interface CrossSideEventItem {
  source_layer: 'CONTRACT' | 'OBSERVATION';
  record_id: string;
  source_seq: number;
  occurred_at: string;
  occurred_at_ns: number;
  side: 'PUB' | 'DELIVER' | string;
  topic: string;
  process_id: number;
  arch_process_id?: number;
  process_name?: string;
  pid?: number;
  trace_id?: string;
  span_id?: string;
  payload_sha256?: string;
  truncated?: boolean;
  envelope_status?: string;
  publisher_arch_process_id?: number;
  subscriber_arch_process_id?: number;
}

export interface CrossSideDeliveryRefDTO {
  source_layer: 'CONTRACT' | 'OBSERVATION';
  record_id: string;
  source_seq: number;
  occurred_at: string;
  process_id: number;
  arch_process_id?: number;
  process_name?: string;
  pid?: number;
  confidence: string;
}

export interface CrossSideCorrelationGroup {
  group_key: string;
  topic: string;
  trace_id?: string;
  span_id?: string;
  payload_sha256?: string;
  confidence: 'EXACT_QUAD' | 'WEAK_CANDIDATE' | 'PUB_ONLY' | 'DELIVER_ONLY' | string;
  weak_reason?: string;
  multi_pub_ambiguous?: boolean;
  can_auto_merge: boolean;
  pubs: CrossSideEventItem[];
  delivers: CrossSideEventItem[];
}

export interface CrossSideCorrelationSummary {
  total_pub_count: number;
  total_deliver_count: number;
  exact_group_count: number;
  weak_group_count: number;
  pub_only_count: number;
  deliver_only_count: number;
}

export interface CrossSideCorrelationReport {
  session_id: number;
  summary: CrossSideCorrelationSummary;
  groups: CrossSideCorrelationGroup[];
}

export type EnvelopeStatus = 'OK' | 'EMPTY_RAW' | 'DECODE_FAILED';

export interface ObservationSuppressionEntry {
  agent_id?: number;
  pid: number;
  topic: string;
  side: 'PUB' | 'DELIVER' | string;
  pre_sample_hits: number;
  active_suppressed: number;
  kernel_ringbuf_drops: number;
  agent_buffer_drops: number;
  server_queue_drops: number;
  persisted_count: number;
  drain_timeout_drops?: number;
  sampled_only_estimate?: boolean;
}

export interface ObservationStatsTotals {
  pre_sample_hits: number;
  active_suppressed: number;
  kernel_ringbuf_drops: number;
  agent_buffer_drops: number;
  server_queue_drops: number;
  persisted_count: number;
  drain_timeout_drops?: number;
}

export interface PubsubObservationItem {
  id: number | string;
  occurred_at: string;
  product_id: number;
  version_id: number;
  agent_id: number;
  session_id: number;
  source_seq: number;
  process_id: number;
  arch_process_id: number;
  side: 'PUB' | 'DELIVER' | string;
  topic: string;
  topic_id: number;
  pid: number;
  uid: number;
  process_name: string;
  envelope_status: EnvelopeStatus | string;
  payload_sha256: string;
  orig_len: number;
  truncated: boolean;
  trace_id?: string;
  span_id?: string;
  father_span_id?: string;
  sample_rate: number;
  suppressed_count: number;
}

export interface PubsubObservationDetailDTO extends PubsubObservationItem {
  payload_hex: string;
  payload_len: number;
  can_trust_decode: boolean;
  decode_status:
    | 'OK'
    | 'TRUNCATED'
    | 'DECODE_FAILED'
    | 'EMPTY_RAW'
    | 'RAW_BYTES'
    | 'NO_CATALOG'
    | 'SNAPSHOT_ERROR'
    | 'DECODE_ERROR'
    | string;
  decode_error?: string;
  decoded_json?: Record<string, unknown>;
  catalog_id?: number | null;
  payload_format?: EventPayloadFormat | string;
  payload_type?: string;
}

export interface PubsubCandidateDTO {
  key: string;
  source: 'OBSERVATION' | 'STATIC_CATALOG' | 'BOTH' | string;
  topic: string;
  is_dynamic: boolean;
  topic_pattern?: string;
  side?: 'PUB' | 'DELIVER' | string;
  arch_process_id: number;
  arch_process_name?: string;
  sample_count: number;
  session_count: number;
  first_seen_at?: string;
  last_seen_at?: string;
  max_orig_len: number;
  truncated_count: number;
  truncated_ratio: number;
  total_suppressed: number;
  sampled_only_estimate: boolean;
  length_stat_note: string;
  rate_category: 'BOUND_CONTRACT' | 'NORMAL_BUSINESS' | 'HIGH_FREQ_NOISE' | string;
  promoted_for_next_record: boolean;
  catalog_id?: number | null;
  payload_format?: EventPayloadFormat | string;
  payload_type?: string;
  decode_enabled: boolean;
  stateful_hint: boolean;
  correlation_field_hint?: string;
  description?: string;
  binding_status: EventBindingStatus | 'NONE' | string;
  binding_id?: number | null;
  inject_enabled: boolean;
  publishers_hint?: string[];
  subscribers_hint?: string[];
}

export type EventPayloadFormat = 'PROTOBUF' | 'C_STRUCT' | 'RAW_BYTES';

export interface StructFieldDTO {
  name: string;
  type: string;
  offset: number;
  size?: number;
  is_correlation?: boolean;
}

export interface ContractEventCatalog {
  id: number | string;
  product_id: number;
  version_id: number;
  topic: string;
  is_dynamic: boolean;
  topic_pattern?: string;
  payload_format: EventPayloadFormat | string;
  payload_type?: string;
  proto_file?: string;
  struct_size?: number;
  struct_layout?: StructFieldDTO[];
  decode_enabled: boolean;
  stateful_hint: boolean;
  correlation_field_hint?: string;
  publishers_hint?: string[];
  subscribers_hint?: string[];
  description?: string;
  catalog_sha256: string;
  manifest_sha256?: string;
  source_refs?: string[];
  binding_count?: number;
  binding_status?: EventBindingStatus | '';
  inject_enabled?: boolean;
  has_definition_drift?: boolean;
  created_at?: string;
  updated_at?: string;
}

export interface EventCatalogSummaryDTO {
  total: number;
  protobuf: number;
  c_struct: number;
  raw_bytes: number;
  dynamic: number;
  stateful: number;
  bound: number;
  draft_bound: number;
}

export interface ContractEventCatalogListResp {
  items: ContractEventCatalog[];
  total?: number;
  page?: number;
  page_size?: number;
  summary?: EventCatalogSummaryDTO;
  version_id: number;
  descriptor_fingerprint: string;
}

export interface EventMessageCandidateDTO {
  full_name: string;
  proto_file: string;
  schema_id: number;
  schema_name: string;
  schema_version: number;
}

export interface EventCatalogImportItemReport {
  index: number;
  topic?: string;
  is_dynamic: boolean;
  topic_pattern?: string;
  payload_format: string;
  payload_type?: string;
  proto_file?: string;
  valid: boolean;
  authorized: boolean;
  match_status?: 'MATCHED' | 'AMBIGUOUS' | 'NOT_FOUND' | 'N/A' | string;
  candidates?: EventMessageCandidateDTO[];
  action: 'CREATE' | 'UPDATE' | 'UNCHANGED' | 'SKIPPED' | 'ERROR' | 'FORBIDDEN' | string;
  catalog_id?: number | null;
  catalog_sha256?: string;
  errors?: string[];
  warnings?: string[];
}

export interface EventCatalogImportSummary {
  total: number;
  matched: number;
  ambiguous: number;
  not_found: number;
  valid: number;
  invalid: number;
  forbidden: number;
  created: number;
  updated: number;
  unchanged: number;
  skipped: number;
}

export interface EventCatalogImportResp {
  dry_run: boolean;
  product_id: number;
  version_id: number;
  descriptor_fingerprint: string;
  manifest_sha256: string;
  summary: EventCatalogImportSummary;
  items: EventCatalogImportItemReport[];
  error?: string;
}

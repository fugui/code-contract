import type {
  AssertionRule,
  GoldenItemOriginType,
  GoldenItemStatus,
  GoldenSuite,
  GoldenSuiteItemSummary,
  MaskRule,
  MutationPatch,
  VerificationMode,
} from './golden_suite';
import type { CSGReplayStrategy, ReplayTask } from './replay';
import type { OperationSchemaTreeDTO } from './schema_tree';

export type MutationSeedSourceType = 'RECORD' | 'SUITE_ITEM';

export interface FieldValidationError {
  field_path: string;
  code:
    | 'UNKNOWN_FIELD'
    | 'TYPE_MISMATCH'
    | 'OUT_OF_RANGE'
    | 'INVALID_ENUM'
    | 'INVALID_BYTES'
    | 'ONEOF_CONFLICT'
    | 'REQUIRED_MISSING'
    | 'INVALID_JSON'
    | string;
  message: string;
}

export interface MutationSeedMeta {
  source_type: MutationSeedSourceType;
  source_id: number | string;
  suite_id?: number;
  session_id?: number | string;
  record_id?: number | string;
  process_id?: number | string;
  arch_process_id?: number;
  service_name: string;
  operation: string;
  direction?: string;
  exchange_type?: string;
  is_replayable?: boolean;
  is_truncated?: boolean;
  origin_type?: GoldenItemOriginType;
  item_status?: GoldenItemStatus;
  sno?: string;
}

export interface ReqHeadSummaryDTO {
  sno: number;
  msg_struct_ver: number;
  req_head_len: number;
  req_type: number;
  transport_proto: number;
  service_name: string;
  operation: string;
  extend_head_count: number;
  has_send_timestamp: boolean;
}

export interface ScopedMockRuleDTO {
  dst_tag?: string;
  req_packet: string;
  rsp_packets: string[];
}

export interface DecodedScopedMockDTO {
  index: number;
  dst_tag?: string;
  service_name: string;
  operation: string;
  status_code: number;
  req_payload_json: Record<string, unknown>;
  rsp_payload_json: Record<string, unknown>;
}

export interface StructuredMockMutation {
  action: 'UPDATE' | 'ADD' | 'REMOVE';
  index?: number;
  service_name?: string;
  operation?: string;
  dst_tag?: string;
  status_code?: number;
  req_payload_json?: Record<string, unknown>;
  rsp_payload_json?: Record<string, unknown>;
}

export interface MutationContextResponse {
  seed_meta: MutationSeedMeta;
  item_summary?: GoldenSuiteItemSummary;
  req_payload_json: Record<string, unknown>;
  rsp_payload_json?: Record<string, unknown>;
  baseline_status?: number | string;
  req_head_summary?: ReqHeadSummaryDTO;
  scoped_mocks: ScopedMockRuleDTO[];
  decoded_scoped_mocks?: DecodedScopedMockDTO[];
  schema_tree?: OperationSchemaTreeDTO;
  seed_has_unknown_fields: boolean;
  mutation_patch_json?: MutationPatch[];
  verification_mode?: VerificationMode;
  assertion_rules_json?: AssertionRule[];
  strict_mock_match?: boolean;
  schema_drifted_paths?: string[];
  eligible: boolean;
  ineligible_reason?: string;
}

export interface MutationPreviewResponse {
  req_payload_bytes: number;
  req_payload_sha256: string;
  req_fingerprint: string;
  mutation_patches: MutationPatch[];
  scoped_mocks: ScopedMockRuleDTO[];
  decoded_scoped_mocks?: DecodedScopedMockDTO[];
}

export interface MutateDebugPayload {
  source_type: MutationSeedSourceType;
  source_id: number;
  target_process_id: number;
  name?: string;
  csg_strategy?: CSGReplayStrategy;
  csg_addr?: string;
  explicit_dial_addr?: string;
  strict_dial_target?: boolean;
  req_payload_json: Record<string, unknown>;
  scoped_mock_overrides?: ScopedMockRuleDTO[];
  scoped_mock_mutations?: StructuredMockMutation[];
  strict_mock_match?: boolean;
  extra_ignore_paths?: string[];
  timeout_ms?: number;
}

export interface MutateDebugResponse {
  task: ReplayTask;
  req_fingerprint: string;
  mutation_patches: MutationPatch[];
}

export interface MutateGoldenSuitePayload {
  suite_id?: number;
  new_suite?: {
    code: string;
    name: string;
    arch_process_id: number;
    version?: string;
    extra_ignore_paths?: string[];
    description?: string;
  };
  source_type: MutationSeedSourceType;
  source_id: number;
  name: string;
  item_status?: GoldenItemStatus;
  verification_mode: VerificationMode;
  adopted_replay_item_id?: number;
  assertion_rules_json?: AssertionRule[];
  req_payload_json: Record<string, unknown>;
  scoped_mock_overrides?: ScopedMockRuleDTO[];
  scoped_mock_mutations?: StructuredMockMutation[];
  strict_mock_match?: boolean;
  mask_rules_json?: MaskRule[];
}

export interface MutateGoldenSuiteResponse {
  suite?: GoldenSuite;
  item: GoldenSuiteItemSummary;
}

export interface UpdateMutatedItemPayload {
  name?: string;
  item_status?: GoldenItemStatus;
  verification_mode: VerificationMode;
  adopted_replay_item_id?: number;
  assertion_rules_json?: AssertionRule[];
  req_payload_json: Record<string, unknown>;
  scoped_mock_overrides?: ScopedMockRuleDTO[];
  scoped_mock_mutations?: StructuredMockMutation[];
  strict_mock_match?: boolean;
  mask_rules_json?: MaskRule[];
}

export interface GenerateMutationDraftsPayload {
  field_paths?: string[];
  max_drafts?: number;
}

export interface GenerateMutationDraftsResponse {
  created_count: number;
  items: GoldenSuiteItemSummary[];
}

export interface ExecuteGoldenSuiteDraftsPayload {
  env_agent_id: number;
  item_ids: number[];
  csg_strategy?: CSGReplayStrategy;
  csg_addr?: string;
  explicit_dial_addr?: string;
  strict_dial_target?: boolean;
  timeout_ms?: number;
}

export interface ExecuteGoldenSuiteDraftsResponse {
  task: ReplayTask;
  item_count: number;
}

export interface BatchUpdateGoldenSuiteItemStatusPayload {
  item_ids: number[];
  target_status: GoldenItemStatus;
  adopt_replay_task_id?: number;
}

export interface BatchUpdateGoldenSuiteItemStatusResponse {
  updated_count: number;
  item_count: number;
  draft_item_count: number;
  items: GoldenSuiteItemSummary[];
}

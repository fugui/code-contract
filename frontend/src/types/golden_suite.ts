import type { ArchProcess } from './arch';

export interface MaskRule {
  path: string;
  strategy: 'IGNORE' | 'REGEX' | 'FIXED';
  pattern?: string;
}

export type GoldenItemOriginType = 'RECORDED' | 'MUTATED';
export type GoldenItemStatus = 'ACTIVE' | 'DRAFT' | 'DISABLED';
export type VerificationMode = 'BASELINE_DIFF' | 'ASSERTION_ONLY';

export interface MutationPatch {
  target_scope: 'REQ' | 'MOCK_RSP' | string;
  mock_index?: number;
  field_path: string;
  action: 'SET' | 'ADD_ITEM' | 'REMOVE_ITEM' | 'CLEAR' | 'ADD_MOCK' | 'REMOVE_MOCK' | string;
  old_value?: unknown;
  new_value?: unknown;
}

export type AssertionRuleTarget = 'STATUS_CODE' | 'RSP_FIELD';
export type AssertionRuleOperator =
  | 'EQ'
  | 'NE'
  | 'GT'
  | 'GTE'
  | 'LT'
  | 'LTE'
  | 'IN'
  | 'CONTAINS'
  | 'NOT_CONTAINS'
  | 'PREFIX'
  | 'REGEX'
  | 'LEN_EQ'
  | 'LEN_GT'
  | 'LEN_LT'
  | 'EMPTY'
  | 'NOT_EMPTY'
  | 'EXISTS'
  | 'NOT_EXISTS';

export interface AssertionRule {
  target: AssertionRuleTarget;
  path?: string;
  operator: AssertionRuleOperator;
  expected?: unknown;
}

export interface GoldenSuiteItemSummary {
  id: number;
  suite_id: number;
  order_no: number;
  name: string;
  origin_type?: GoldenItemOriginType;
  item_status?: GoldenItemStatus;
  parent_item_id?: number;
  mutation_patch_json?: MutationPatch[];
  verification_mode?: VerificationMode;
  assertion_rules_json?: AssertionRule[];
  strict_mock_match?: boolean;
  source_session_id?: number;
  source_record_id?: number;
  service_name: string;
  operation: string;
  baseline_status: string;
  rsp_seg_count: number;
  raw_req_len: number;
  raw_rsp_len: number;
  scoped_mock_count: number;
  event_snapshot_count?: number;
  event_injection_plans?: import('./contract_event').EventInjectionPlan[];
  egress_endpoints?: Array<{ ip: string; port: number }>;
  mask_rules_json?: MaskRule[];
  created_by?: number;
  created_at?: string;
  updated_at?: string;
}

export interface GoldenSuite {
  can_manage_active_items?: boolean;
  id: number;
  code: string;
  name: string;
  arch_process_id: number;
  arch_process?: ArchProcess;
  version: string;
  status: 'ACTIVE' | 'ARCHIVED';
  extra_ignore_paths?: string[];
  item_count: number;
  draft_item_count?: number;
  description?: string;
  items?: GoldenSuiteItemSummary[];
  created_by?: number;
  updated_by?: number;
  created_at?: string;
  updated_at?: string;
  last_replay_status?: 'PASS' | 'FAILED' | 'MOCK_MISS' | 'TIMEOUT' | 'ERROR';
  last_replay_at?: string;
}

export interface CurateGoldenSuitePayload {
  item_status?: 'ACTIVE' | 'DRAFT';
  suite_id?: number;
  new_suite?: {
    code: string;
    name: string;
    arch_process_id: number;
    version?: string;
    extra_ignore_paths?: string[];
    description?: string;
  };
  session_id: number;
  record_ids: number[];
  allow_stateful_blind?: boolean;
  stateful_blind_reason?: string;
  stateful_blind_item_ids?: number[];
  mask_rules_json?: MaskRule[];
  event_injection_plans?: import('./contract_event').EventInjectionPlan[];
}

export interface CurateGoldenSuiteResponse {
  draft_count?: number;
  item_status?: 'ACTIVE' | 'DRAFT';
  suite: GoldenSuite;
  added_items: number;
}

export interface GoldenSuiteDetailResponse {
  suite: GoldenSuite;
  items: GoldenSuiteItemSummary[];
}

export interface GoldenSuiteListResponse {
  can_manage_active_items?: boolean;
  items: GoldenSuite[];
  total: number;
  page: number;
  page_size: number;
  total_pages: number;
}

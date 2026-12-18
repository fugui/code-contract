import { apiRequest, apiRequestWithErrorPayload } from './client';
import type {
  CSGReplayStrategy,
  InfraMockFixtureDTO,
  PaginatedResponse,
  ReplayItem,
  ReplayItemDetailDTO,
  ReplayPreflightResp,
  ReplayTask,
} from '../types';

export async function listReplayTasks(params?: {
  session_id?: string;
  golden_suite_id?: string;
  trigger_source?: string;
  arch_process_id?: string;
  target_process_id?: string;
  agent_id?: string;
  resolved_csg_endpoint?: string;
  resolve_source?: string;
  lifecycle_state?: string;
  result_status?: string;
  search?: string;
  page?: number;
  page_size?: number;
}) {
  const query = new URLSearchParams();
  if (params?.session_id) query.set('session_id', params.session_id);
  if (params?.golden_suite_id) query.set('golden_suite_id', params.golden_suite_id);
  if (params?.trigger_source) query.set('trigger_source', params.trigger_source);
  if (params?.arch_process_id) query.set('arch_process_id', params.arch_process_id);
  if (params?.target_process_id) query.set('target_process_id', params.target_process_id);
  if (params?.agent_id) query.set('agent_id', params.agent_id);
  if (params?.resolved_csg_endpoint) query.set('resolved_csg_endpoint', params.resolved_csg_endpoint);
  if (params?.resolve_source) query.set('resolve_source', params.resolve_source);
  if (params?.lifecycle_state) query.set('lifecycle_state', params.lifecycle_state);
  if (params?.result_status) query.set('result_status', params.result_status);
  if (params?.search) query.set('search', params.search);
  if (params?.page) query.set('page', String(params.page));
  if (params?.page_size) query.set('page_size', String(params.page_size));
  const qs = query.toString();
  return apiRequest<PaginatedResponse<ReplayTask>>(`/replay-tasks${qs ? `?${qs}` : ''}`);
}

export async function getReplayTask(id: string) {
  return apiRequest<ReplayTask>(`/replay-tasks/${id}`);
}

export async function createReplayTask(data: {
  version_id?: number;
  name: string;
  session_id: string | number;
  source_process_id: string | number;
  target_process_id: string | number;
  selected_record_ids: (string | number)[];
  extra_ignore_paths?: string[];
  timeout_ms?: number;
  trigger_source?: string;
  csg_strategy?: CSGReplayStrategy;
  csg_addr?: string;
  explicit_dial_addr?: string;
  strict_dial_target?: boolean;
  event_injection_plans?: import('../types').EventInjectionPlan[];
  authorize_shared_event_injection?: boolean;
  allow_stateful_blind?: boolean;
  stateful_blind_reason?: string;
  stateful_blind_item_ids?: number[];
}) {
  const payload = {
    ...data,
    session_id: Number(data.session_id),
    source_process_id: Number(data.source_process_id || data.target_process_id),
    target_process_id: Number(data.target_process_id),
    selected_record_ids: (data.selected_record_ids ?? []).map((id) => Number(id)),
    ...(data.trigger_source ? { trigger_source: data.trigger_source } : {}),
    ...(data.csg_strategy ? { csg_strategy: data.csg_strategy } : {}),
    ...(data.csg_addr ? { csg_addr: data.csg_addr } : {}),
    ...(data.explicit_dial_addr ? { explicit_dial_addr: data.explicit_dial_addr } : {}),
    ...(typeof data.strict_dial_target === 'boolean' ? { strict_dial_target: data.strict_dial_target } : {}),
    ...(data.event_injection_plans && data.event_injection_plans.length > 0 ? { event_injection_plans: data.event_injection_plans } : {}),
    ...(data.authorize_shared_event_injection ? { authorize_shared_event_injection: true } : {}),
  };
  return apiRequestWithErrorPayload<ReplayTask>('/replay-tasks', {
    method: 'POST',
    body: JSON.stringify(payload),
  });
}

export async function cancelReplayTask(id: string) {
  return apiRequest<ReplayTask>(`/replay-tasks/${id}/cancel`, {
    method: 'POST',
  });
}

export async function listReplayItems(taskId: string, params?: {
  record_id?: string | number;
  result_status?: string;
  service_name?: string;
  operation?: string;
  search?: string;
  page?: number;
  page_size?: number;
}) {
  const query = new URLSearchParams();
  if (params?.record_id) query.set('record_id', String(params.record_id));
  if (params?.result_status) query.set('result_status', params.result_status);
  if (params?.service_name) query.set('service_name', params.service_name);
  if (params?.operation) query.set('operation', params.operation);
  if (params?.search) query.set('search', params.search);
  if (params?.page) query.set('page', String(params.page));
  if (params?.page_size) query.set('page_size', String(params.page_size));
  const qs = query.toString();
  return apiRequest<PaginatedResponse<ReplayItem>>(`/replay-tasks/${taskId}/items${qs ? `?${qs}` : ''}`);
}

export async function getReplayItemDetail(taskId: string, itemId: string) {
  return apiRequest<ReplayItemDetailDTO>(`/replay-tasks/${taskId}/items/${itemId}`);
}

export async function rediffReplayTask(taskId: string, extraIgnorePaths: string[], versionId?: number) {
  return apiRequest<ReplayTask>(`/replay-tasks/${taskId}/rediff`, {
    method: 'POST',
    body: JSON.stringify({ extra_ignore_paths: extraIgnorePaths, version_id: versionId }),
  });
}

export async function getReplayPreflight(params: {
  session_id: string | number;
  source_process_id?: string | number;
  target_process_id?: string | number;
}) {
  const query = new URLSearchParams();
  query.set('session_id', String(params.session_id));
  if (params.source_process_id) query.set('source_process_id', String(params.source_process_id));
  if (params.target_process_id) query.set('target_process_id', String(params.target_process_id));
  return apiRequest<ReplayPreflightResp>(`/replay-tasks/preflight?${query.toString()}`);
}

export async function listInfraMocks() {
  return apiRequest<{ items: InfraMockFixtureDTO[]; total: number }>('/infra-mocks');
}

export async function createInfraMock(data: {
  service_name?: string;
  operation?: string;
  status_code?: number;
  rsp_payload_json?: Record<string, unknown>;
  source_record_id?: number | string;
  enabled?: boolean;
  description?: string;
}) {
  return apiRequest<InfraMockFixtureDTO>('/infra-mocks', {
    method: 'POST',
    body: JSON.stringify(data),
  });
}

export async function updateInfraMock(
  id: number | string,
  data: {
    status_code?: number;
    rsp_payload_json?: Record<string, unknown>;
    enabled?: boolean;
    description?: string;
  }
) {
  return apiRequest<InfraMockFixtureDTO>(`/infra-mocks/${id}`, {
    method: 'PUT',
    body: JSON.stringify(data),
  });
}

export async function deleteInfraMock(id: number | string) {
  return apiRequest<{ deleted: boolean }>(`/infra-mocks/${id}`, {
    method: 'DELETE',
  });
}

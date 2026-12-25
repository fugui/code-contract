import { apiRequest, apiRequestWithErrorPayload, ApiRequestError } from './client';
import type {
  RecordingSession,
  ConsistencyReportDTO,
  RpcRecordSummary,
  PacketAnatomyDrawerDTO,
  PaginatedResponse,
  CallChainGroupDTO,
  EntityLifecycleChainDTO,
  CallChainSequenceDTO,
  ReplayClosurePreviewDTO,
  NoiseRulesConfigDTO,
} from '../types';

export async function listRecordingSessions(params?: {
  scope?: 'SHARED' | 'PRIVATE';
  status?: string;
  session_id?: string;
  service_name?: string;
  process_id?: string;
  search?: string;
  page?: number;
  page_size?: number;
}) {
  const query = new URLSearchParams();
  if (params?.scope) query.set('scope', params.scope);
  if (params?.session_id) query.set('session_id', params.session_id);
  if (params?.service_name) query.set('service_name', params.service_name);
  if (params?.status) query.set('status', params.status);
  if (params?.process_id) query.set('process_id', params.process_id);
  if (params?.search) query.set('search', params.search);
  if (params?.page) query.set('page', String(params.page));
  if (params?.page_size) query.set('page_size', String(params.page_size));
  const qs = query.toString();
  return apiRequest<PaginatedResponse<RecordingSession>>(`/recording-sessions${qs ? `?${qs}` : ''}`);
}

export async function getRecordingSession(id: string) {
  return apiRequest<RecordingSession>(`/recording-sessions/${id}`);
}

export async function getNoiseRulesConfig() {
  return apiRequest<NoiseRulesConfigDTO>('/noise-rules');
}

export async function appendGlobalNoiseRule(rule: string) {
  return apiRequest<NoiseRulesConfigDTO>('/admin/noise-rules/append', {
    method: 'POST',
    body: JSON.stringify({ rule }),
  });
}

export interface EventPreview {
  targets: Array<{
    target_key: string;
    expected_uid?: number;
    process_id: number;
    process_name: string;
    source: string;
    csg_endpoint: string;
    publisher_arg?: string;
    topics: string[];
    pids: number[];
    binding_ids: Record<string, number[]>;
  }>;
  diagnostics: Array<{ message: string }>;
  blind_observation_supported?: boolean;
}

export async function previewRecordingEvents(ids: number[]) {
  return apiRequest<EventPreview>('/recording-sessions/event-targets/preview', {
    method: 'POST',
    body: JSON.stringify({ target_process_ids: ids }),
  });
}

export async function startRecordingSession(data: {
  included_event_binding_ids?: number[];
  included_event_target_keys?: string[];
  name: string;
  scope: 'SHARED' | 'PRIVATE';
  target_process_ids: (string | number)[];
  max_duration_sec?: number;
  max_frames?: number;
  max_frame_bytes?: number;
  noise_filter_enabled?: boolean;
  noise_exclude_rules?: string[];
  blind_observation?: boolean;
  observation_promoted_topics?: string[];
  observation_promoted_topics_override?: boolean;
  description?: string;
}) {
  const payload = {
    ...data,
    target_process_ids: (data.target_process_ids ?? []).map((id) => Number(id)),
  };
  return apiRequest<RecordingSession>('/recording-sessions', {
    method: 'POST',
    body: JSON.stringify(payload),
  });
}

interface RecordingImpact {
  owner: string;
  session_id: number;
  name: string;
  duration_seconds: number;
  processes: string[];
  ends_session: boolean;
}

export async function changeRecording(
  sessionId: string, processId: string | undefined,
  review: (impact: RecordingImpact) => Promise<boolean>
) {
  const submit = (approved: boolean) => processId
    ? removeProcessFromSession(sessionId, processId, approved)
    : stopRecordingSession(sessionId, approved);
  try {
    return await submit(false);
  } catch (err) {
    if (!(err instanceof ApiRequestError) || err.status !== 409) throw err;
    const data = err.data as { code?: string; impact?: RecordingImpact };
    if (data?.code !== 'SHARED_RECORDING_CONFIRM_REQUIRED' || !data.impact) throw err;
    if (await review(data.impact)) return submit(true);
  }
}

export async function stopRecordingSession(id: string, approved = false) {
  return apiRequestWithErrorPayload<RecordingSession>(`/recording-sessions/${id}/stop${approved ? "?confirm_shared=true" : ""}`, {
    method: 'POST',
  });
}

export async function removeProcessFromSession(sessionId: string, processId: string, approved = false) {
  return apiRequestWithErrorPayload<{ message: string; session: RecordingSession }>(
    `/recording-sessions/${sessionId}/processes/${processId}${approved ? "?confirm_shared=true" : ""}`,
    {
      method: 'DELETE',
    }
  );
}

export async function publishRecordingSession(id: string) {
  return apiRequest<RecordingSession>(`/recording-sessions/${id}/publish`, {
    method: 'PATCH',
  });
}

export async function deleteRecordingSession(id: string) {
  return apiRequest<{ message: string }>(`/recording-sessions/${id}`, {
    method: 'DELETE',
  });
}

export async function getConsistencyReport(id: string, refresh?: boolean) {
  const query = new URLSearchParams();
  if (refresh) query.set('refresh', 'true');
  const qs = query.toString();
  return apiRequest<ConsistencyReportDTO>(`/recording-sessions/${id}/consistency-report${qs ? `?${qs}` : ''}`);
}

function setTrimmedQueryParam(query: URLSearchParams, key: string, value?: string) {
  const trimmed = value?.trim();
  if (trimmed) {
    query.set(key, trimmed);
  }
}

export async function listRpcRecords(params: {
  session_id?: string;
  scope?: 'SHARED' | 'PRIVATE';
  subsystem_id?: string;
  module_id?: string;
  process_id?: string;
  direction?: 'INGRESS' | 'EGRESS';
  exchange_type?: string;
  service_name?: string;
  operation?: string;
  sno?: string;
  trace_id?: string;
  keyword?: string;
  sort_dir?: 'asc' | 'desc';
  is_replayable?: boolean;
  has_error?: boolean;
  hide_noise?: boolean;
  exclude_services?: string[];
  page?: number;
  page_size?: number;
}) {
  const query = new URLSearchParams();
  if (params.session_id) query.set('session_id', params.session_id);
  if (params.scope) query.set('scope', params.scope);
  if (params.subsystem_id) query.set('subsystem_id', params.subsystem_id);
  if (params.module_id) query.set('module_id', params.module_id);
  if (params.process_id) query.set('process_id', params.process_id);
  if (params.direction) query.set('direction', params.direction);
  if (params.exchange_type) query.set('exchange_type', params.exchange_type);
  setTrimmedQueryParam(query, 'service_name', params.service_name);
  setTrimmedQueryParam(query, 'operation', params.operation);
  setTrimmedQueryParam(query, 'sno', params.sno);
  setTrimmedQueryParam(query, 'trace_id', params.trace_id);
  setTrimmedQueryParam(query, 'keyword', params.keyword);
  if (params.sort_dir) query.set('sort_dir', params.sort_dir);
  if (params.is_replayable !== undefined) query.set('is_replayable', String(params.is_replayable));
  if (params.has_error !== undefined) query.set('has_error', String(params.has_error));
  if (params.hide_noise !== undefined) query.set('hide_noise', String(params.hide_noise));
  if (params.exclude_services && params.exclude_services.length > 0) {
    query.set('exclude_services', params.exclude_services.join(','));
  }
  if (params.page) query.set('page', String(params.page));
  if (params.page_size) query.set('page_size', String(params.page_size));
  const qs = query.toString();
  return apiRequest<PaginatedResponse<RpcRecordSummary> & {
    hidden_noise_count?: number;
    effective_noise_rules?: string[];
  }>(`/rpc-records${qs ? `?${qs}` : ''}`);
}

export async function getRpcRecordAnatomy(recordId: string, sessionId?: string) {
  const query = new URLSearchParams();
  if (sessionId) query.set('session_id', sessionId);
  const qs = query.toString();
  return apiRequest<PacketAnatomyDrawerDTO>(`/rpc-records/${recordId}/anatomy${qs ? `?${qs}` : ''}`);
}

export async function redecodeRpcRecord(recordId: string, versionId?: number) {
  const dto = await apiRequest<PacketAnatomyDrawerDTO>(`/rpc-records/${recordId}/redecode`, {
    method: 'POST',
    bodyData: versionId ? { version_id: versionId } : {},
  });
  return { ...dto, redecoded: true };
}

export interface CallChainListParams {
  process_id?: string;
  subsystem_id?: string;
  module_id?: string;
  direction?: string;
  exchange_type?: string;
  service_name?: string;
  operation?: string;
  sno?: string;
  trace_id?: string;
  entity_key?: string;
  has_error?: boolean;
  is_replayable?: boolean;
  keyword?: string;
  hide_noise?: boolean;
  exclude_services?: string[];
  page?: number;
  page_size?: number;
}

export interface CallChainListResponse {
  items: CallChainGroupDTO[];
  total: number;
  page: number;
  page_size: number;
  entity_chains: EntityLifecycleChainDTO[];
  hidden_noise_root_count?: number;
  folded_noise_child_count?: number;
  hidden_noise_count?: number;
  effective_noise_rules?: string[];
  session_event_count?: number;
}

export async function listCallChains(sessionId: string, params: CallChainListParams = {}) {
  const query = new URLSearchParams();
  if (params.process_id) query.set('process_id', params.process_id);
  if (params.subsystem_id) query.set('subsystem_id', params.subsystem_id);
  if (params.module_id) query.set('module_id', params.module_id);
  if (params.direction) query.set('direction', params.direction);
  if (params.exchange_type) query.set('exchange_type', params.exchange_type);
  setTrimmedQueryParam(query, 'service_name', params.service_name);
  setTrimmedQueryParam(query, 'operation', params.operation);
  setTrimmedQueryParam(query, 'sno', params.sno);
  setTrimmedQueryParam(query, 'trace_id', params.trace_id);
  setTrimmedQueryParam(query, 'entity_key', params.entity_key);
  setTrimmedQueryParam(query, 'keyword', params.keyword);
  if (params.is_replayable !== undefined) query.set('is_replayable', String(params.is_replayable));
  if (params.has_error !== undefined) query.set('has_error', String(params.has_error));
  if (params.hide_noise !== undefined) query.set('hide_noise', String(params.hide_noise));
  if (params.exclude_services && params.exclude_services.length > 0) {
    query.set('exclude_services', params.exclude_services.join(','));
  }
  if (params.page) query.set('page', String(params.page));
  if (params.page_size) query.set('page_size', String(params.page_size));
  const qs = query.toString();
  return apiRequest<CallChainListResponse>(`/recording-sessions/${sessionId}/call-chains${qs ? `?${qs}` : ''}`);
}

export async function getCallChainSequence(
  sessionId: string,
  rootRecordId: string,
  replayTaskId?: string,
  options?: { hide_noise?: boolean; exclude_services?: string[] }
) {
  const query = new URLSearchParams();
  if (replayTaskId) query.set('replay_task_id', replayTaskId);
  if (options?.hide_noise !== undefined) query.set('hide_noise', String(options.hide_noise));
  if (options?.exclude_services && options.exclude_services.length > 0) {
    query.set('exclude_services', options.exclude_services.join(','));
  }
  const qs = query.toString();
  return apiRequest<CallChainSequenceDTO>(`/recording-sessions/${sessionId}/call-chains/${rootRecordId}/sequence${qs ? `?${qs}` : ''}`);
}

export async function getReplayClosure(recordId: string) {
  return apiRequest<ReplayClosurePreviewDTO>(`/rpc-records/${recordId}/replay-closure`);
}

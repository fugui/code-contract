import { apiRequest, apiRequestWithErrorPayload } from './client';
import type {
  AgentEventChannelStatusResp,
  ContractEventAnatomyDTO,
  ContractEventBinding,
  ContractEventCatalog,
  ContractEventCatalogListResp,
  CrossSideCorrelationReport,
  AgentEventPolicy,
  ContractEventRecord,
  EventBindingStatus,
  EventCatalogImportResp,
  EventReconcileSummaryDTO,
  EventPolicyMode,
  ObservationStatsTotals,
  ObservationSuppressionEntry,
  PubsubCandidateDTO,
  PubsubObservationDetailDTO,
  PubsubObservationItem,
  SuggestEventInjectionPlansResp,
} from '../types';

export interface ContractEventBindingsListResp {
  items: ContractEventBinding[];
  default_templates?: ContractEventBinding[];
}

export interface ContractEventBindingUpsertReq {
  dependency_group?: string;
  controller_role?: string;
  controller_service_name?: string;
  publisher_arg?: string;
  version_id?: number;
  topic: string;
  correlation_field?: string;
  correlation_offset: number | null;
  payload_schema: string;
  publisher_process_id?: number | null;
  subscriber_process_id?: number | null;
  entry_service_name?: string;
  entry_operation?: string;
  status?: EventBindingStatus;
  stateful?: boolean;
  enabled?: boolean;
  inject_enabled?: boolean;
  catalog_id?: number | null;
  description?: string;
}

export async function listContractEventBindings(params?: {
  topic?: string;
  arch_process_id?: number | string;
  enabled?: boolean;
  stateful?: boolean;
}) {
  const query = new URLSearchParams();
  if (params?.topic) query.set('topic', params.topic);
  if (params?.arch_process_id) query.set('arch_process_id', String(params.arch_process_id));
  if (typeof params?.enabled === 'boolean') query.set('enabled', String(params.enabled));
  if (typeof params?.stateful === 'boolean') query.set('stateful', String(params.stateful));
  const qs = query.toString();
  return apiRequest<ContractEventBindingsListResp>(
    `/contract-event-bindings${qs ? `?${qs}` : ''}`
  );
}

export async function createContractEventBinding(data: ContractEventBindingUpsertReq) {
  return apiRequest<ContractEventBinding>('/contract-event-bindings', {
    method: 'POST',
    body: JSON.stringify(data),
  });
}

export async function updateContractEventBinding(
  id: string | number,
  data: ContractEventBindingUpsertReq
) {
  return apiRequest<ContractEventBinding>(`/contract-event-bindings/${id}`, {
    method: 'PUT',
    body: JSON.stringify(data),
  });
}

export async function deleteContractEventBinding(id: string | number) {
  return apiRequest<{ deleted: boolean; id: number }>(`/contract-event-bindings/${id}`, {
    method: 'DELETE',
  });
}

export async function listRecordingSessionContractEvents(
  sessionId: string | number,
  params?: { topic?: string; side?: string; page?: number; page_size?: number }
) {
  const query = new URLSearchParams();
  if (params?.topic) query.set('topic', params.topic);
  if (params?.side) query.set('side', params.side);
  if (params?.page) query.set('page', String(params.page));
  if (params?.page_size) query.set('page_size', String(params.page_size));
  const qs = query.toString();
  return apiRequest<{
    items: ContractEventRecord[];
    total: number;
    page: number;
    page_size: number;
  }>(`/recording-sessions/${sessionId}/contract-events${qs ? `?${qs}` : ''}`);
}

export async function getAgentEventChannelStatus(agentId: string | number) {
  return apiRequest<AgentEventChannelStatusResp>(`/agents/${agentId}/event-channel/status`);
}

export function listAgentEventPolicies(agentId: string | number) {
  return apiRequest<{ items: AgentEventPolicy[]; version_id: number }>(`/agents/${agentId}/event-policies`);
}

export function setAgentEventPolicy(agentId: string | number, endpoint: string, mode: EventPolicyMode) {
  return apiRequest<Omit<AgentEventPolicy, 'topics'>>(`/agents/${agentId}/event-policies`, {
    method: 'PUT', body: JSON.stringify({ csg_endpoint: endpoint, mode }),
  });
}

export function bindingImpact(version?: number, subscriber?: number | null) {
  const query = new URLSearchParams();
  if (version) query.set('version_id', String(version));
  if (subscriber) query.set('subscriber_process_id', String(subscriber));
  return apiRequest<{ items: { name: string; csg_endpoint: string; mode: EventPolicyMode }[] }>(
    `/contract-event-bindings/impact?${query}`
  );
}

export async function getContractEventAnatomy(
  eventId: string | number,
  sessionId?: string | number
) {
  const query = new URLSearchParams();
  if (sessionId) query.set('session_id', String(sessionId));
  const qs = query.toString();
  return apiRequest<ContractEventAnatomyDTO>(
    `/contract-events/${eventId}/anatomy${qs ? `?${qs}` : ''}`
  );
}

export async function reconcileRecordingSessionContractEvents(
  sessionId: string | number,
  topic?: string
) {
  const query = new URLSearchParams();
  if (topic) query.set('topic', topic);
  const qs = query.toString();
  return apiRequest<EventReconcileSummaryDTO>(
    `/recording-sessions/${sessionId}/contract-events/reconcile${qs ? `?${qs}` : ''}`
  );
}

export async function suggestSessionEventInjectionPlans(
  sessionId: string | number,
  recordIds?: Array<string | number>
) {
  const query = new URLSearchParams();
  if (recordIds && recordIds.length > 0) {
    query.set('record_ids', recordIds.map((id) => String(id)).join(','));
  }
  const qs = query.toString();
  return apiRequest<SuggestEventInjectionPlansResp>(
    `/recording-sessions/${sessionId}/event-injection-plans/suggest${qs ? `?${qs}` : ''}`
  );
}

export interface BindingCandidates {
  version_id: number;
  needs_manual_confirm: boolean;
  discovered_entry_operations?: string[];
  candidates: Array<{
    module_service_id: number;
    service_name: string;
    proto_service_name: string;
    contract_name: string;
    arch_process_id: number;
    provide_mode: string;
  }>;
}

export function getBindingCandidates(operation: string, versionId?: number) {
  const query = new URLSearchParams({ entry_operation: operation });
  if (versionId) query.set('version_id', String(versionId));
  return apiRequest<BindingCandidates>(`/contract-event-bindings/candidates?${query}`);
}

export interface SessionPubsubObservationsResp {
  items: PubsubObservationItem[];
  total: number;
  page: number;
  page_size: number;
  can_view_payload: boolean;
  blind_observation_enabled: boolean;
  suppression_summary: ObservationSuppressionEntry[];
  stats_summary: ObservationStatsTotals;
}

export async function listSessionPubsubObservations(
  sessionId: string | number,
  params?: {
    topic?: string;
    search?: string;
    side?: string;
    envelope_status?: string;
    truncated?: boolean;
    page?: number;
    page_size?: number;
  }
) {
  const query = new URLSearchParams();
  if (params?.topic) query.set('topic', params.topic);
  if (params?.search) query.set('search', params.search);
  if (params?.side) query.set('side', params.side);
  if (params?.envelope_status) query.set('envelope_status', params.envelope_status);
  if (typeof params?.truncated === 'boolean') query.set('truncated', String(params.truncated));
  if (params?.page) query.set('page', String(params.page));
  if (params?.page_size) query.set('page_size', String(params.page_size));
  const qs = query.toString();
  return apiRequest<SessionPubsubObservationsResp>(
    `/recording-sessions/${sessionId}/pubsub-observations${qs ? `?${qs}` : ''}`
  );
}

export async function getPubsubObservationDetail(
  obsId: string | number,
  sessionId?: string | number
) {
  const query = new URLSearchParams();
  if (sessionId) query.set('session_id', String(sessionId));
  const qs = query.toString();
  return apiRequest<PubsubObservationDetailDTO>(
    `/pubsub-observations/${obsId}${qs ? `?${qs}` : ''}`
  );
}

export async function getObservationPromotedTopics() {
  return apiRequest<{ product_id: number; topics: string[] }>(
    '/pubsub-observations/promoted-topics'
  );
}

export async function updateObservationPromotedTopics(topics: string[]) {
  return apiRequest<{ product_id: number; topics: string[] }>(
    '/pubsub-observations/promoted-topics',
    {
      method: 'PUT',
      body: JSON.stringify({ topics }),
    }
  );
}

export interface PubsubCandidatesListResp {
  items: PubsubCandidateDTO[];
  total: number;
  version_id: number;
  visible_session_count: number;
  length_stat_note: string;
}

export async function listPubsubObservationCandidates(params?: {
  session_id?: string | number;
  version_id?: number;
  arch_process_ids?: Array<string | number>;
  side?: string;
  search?: string;
  include_static?: boolean;
}) {
  const query = new URLSearchParams();
  if (params?.session_id) query.set('session_id', String(params.session_id));
  if (params?.version_id) query.set('version_id', String(params.version_id));
  if (params?.arch_process_ids && params.arch_process_ids.length > 0) {
    query.set('arch_process_ids', params.arch_process_ids.map(String).join(','));
  }
  if (params?.side) query.set('side', params.side);
  if (params?.search) query.set('search', params.search);
  if (typeof params?.include_static === 'boolean') {
    query.set('include_static', String(params.include_static));
  }
  const qs = query.toString();
  return apiRequest<PubsubCandidatesListResp>(
    `/pubsub-observations/candidates${qs ? `?${qs}` : ''}`
  );
}

export async function createDraftBindingsFromCandidates(
  items: Array<{
    topic: string;
    side?: string;
    arch_process_id?: number;
    catalog_id?: number | null;
    description?: string;
  }>,
  versionId?: number
) {
  return apiRequest<{
    created: ContractEventBinding[];
    skipped: Array<{ topic: string; reason: string }>;
  }>('/pubsub-observations/candidates/draft-bindings', {
    method: 'POST',
    body: JSON.stringify({
      version_id: versionId || 0,
      items,
    }),
  });
}

export async function listContractEventCatalogs(params?: {
  version_id?: number;
  search?: string;
  payload_format?: string;
  is_dynamic?: boolean;
  stateful_hint?: boolean;
  binding_status?: string;
  page?: number;
  page_size?: number;
}) {
  const query = new URLSearchParams();
  if (params?.version_id) query.set('version_id', String(params.version_id));
  if (params?.search) query.set('search', params.search);
  if (params?.payload_format) query.set('payload_format', params.payload_format);
  if (typeof params?.is_dynamic === 'boolean') query.set('is_dynamic', String(params.is_dynamic));
  if (typeof params?.stateful_hint === 'boolean') {
    query.set('stateful_hint', String(params.stateful_hint));
  }
  if (params?.binding_status) query.set('binding_status', params.binding_status);
  if (params?.page && params.page > 0) query.set('page', String(params.page));
  if (params?.page_size && params.page_size > 0) query.set('page_size', String(params.page_size));
  const qs = query.toString();
  return apiRequest<ContractEventCatalogListResp>(
    `/contract-event-catalog${qs ? `?${qs}` : ''}`
  );
}

export async function importContractEventCatalog(
  rawManifestJson: string,
  opts: {
    dry_run: boolean;
    version_id?: number;
    descriptor_fingerprint?: string;
    skip_errors?: boolean;
  }
) {
  const query = new URLSearchParams();
  query.set('dry_run', String(opts.dry_run));
  if (opts.version_id) query.set('version_id', String(opts.version_id));
  if (opts.descriptor_fingerprint) query.set('descriptor_fingerprint', opts.descriptor_fingerprint);
  if (opts.skip_errors) query.set('skip_errors', 'true');
  return apiRequestWithErrorPayload<EventCatalogImportResp>(
    `/contract-event-catalog/import?${query.toString()}`,
    {
      method: 'POST',
      body: rawManifestJson,
    }
  );
}

export async function updateContractEventCatalog(
  id: string | number,
  data: { decode_enabled?: boolean; description?: string }
) {
  return apiRequest<ContractEventCatalog>(`/contract-event-catalog/${id}`, {
    method: 'PATCH',
    body: JSON.stringify(data),
  });
}

export async function deleteContractEventCatalog(id: string | number) {
  return apiRequest<{ deleted: boolean; id: number }>(`/contract-event-catalog/${id}`, {
    method: 'DELETE',
  });
}

export async function getSessionEventCrossSideCorrelations(
  sessionId: string | number,
  params?: { topic?: string; confidence?: string }
) {
  const query = new URLSearchParams();
  if (params?.topic) query.set('topic', params.topic);
  if (params?.confidence) query.set('confidence', params.confidence);
  const qs = query.toString();
  return apiRequest<CrossSideCorrelationReport>(
    `/recording-sessions/${encodeURIComponent(String(sessionId))}/event-cross-side-correlations${qs ? `?${qs}` : ''}`
  );
}

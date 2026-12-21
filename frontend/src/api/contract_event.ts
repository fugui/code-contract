import { apiRequest } from './client';
import type {
  AgentEventChannelStatusResp,
  ContractEventAnatomyDTO,
  ContractEventBinding,
  AgentEventPolicy,
  ContractEventRecord,
  EventReconcileSummaryDTO,
  EventPolicyMode,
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
  correlation_offset: number;
  payload_schema: string;
  publisher_process_id?: number | null;
  subscriber_process_id?: number | null;
  entry_service_name?: string;
  entry_operation?: string;
  stateful?: boolean;
  enabled?: boolean;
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

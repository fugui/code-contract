import { apiRequest } from './client';
import type {
  AgentEventChannelStatusResp,
  ContractEventBinding,
  ContractEventInjectionGrant,
  ContractEventRecord,
  EventInjectionPlan,
  GrantTargetType,
} from '../types';

export interface ContractEventBindingsListResp {
  items: ContractEventBinding[];
  default_templates?: ContractEventBinding[];
}

export interface ContractEventBindingUpsertReq {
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

export async function listAgentEventInjectionGrants(agentId: string | number) {
  return apiRequest<{ items: ContractEventInjectionGrant[] }>(
    `/agents/${agentId}/event-injection-grants`
  );
}

export async function createAgentEventInjectionGrant(
  agentId: string | number,
  data: {
    target_type: GrantTargetType | string;
    target_id: string;
    plan_fingerprint?: string;
    plans?: EventInjectionPlan[];
    expires_at?: string;
    ttl_hours?: number;
    note?: string;
  }
) {
  return apiRequest<ContractEventInjectionGrant>(
    `/agents/${agentId}/event-injection-grants`,
    {
      method: 'POST',
      body: JSON.stringify(data),
    }
  );
}

export async function revokeAgentEventInjectionGrant(
  agentId: string | number,
  grantId: string | number
) {
  return apiRequest<ContractEventInjectionGrant>(
    `/agents/${agentId}/event-injection-grants/${grantId}`,
    {
      method: 'DELETE',
    }
  );
}

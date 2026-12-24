import { apiRequest } from './client';
import type {
  Agent,
  Process,
  DiscoveredProcess,
  HandshakeResp,
  PaginatedResponse,
  BatchProcessMountReq,
  CSGTopologyReconcileResp,
  AgentEnvironmentsResp,
  AgentDriftEventsResp,
} from '../types';

export async function listAgents(params?: {
  scope?: 'SHARED' | 'PRIVATE';
  status?: 'ONLINE' | 'OFFLINE';
  lease_state?: 'IDLE' | 'LEASED';
  search?: string;
  all_owners?: boolean;
  page?: number;
  page_size?: number;
}) {
  const query = new URLSearchParams();
  if (params?.scope) query.set('scope', params.scope);
  if (params?.status) query.set('status', params.status);
  if (params?.lease_state) query.set('lease_state', params.lease_state);
  if (params?.search) query.set('search', params.search);
  if (params?.all_owners) query.set('all_owners', 'true');
  if (params?.page) query.set('page', String(params.page));
  if (params?.page_size) query.set('page_size', String(params.page_size));
  const qs = query.toString();
  return apiRequest<PaginatedResponse<Agent>>(`/agents${qs ? `?${qs}` : ''}`);
}

export async function getAgent(id: string) {
  return apiRequest<{ agent: Agent; processes: Process[] }>(`/agents/${id}`);
}

export async function registerAgent(data: {
  name: string;
  endpoint: string;
  scope: 'SHARED' | 'PRIVATE';
  claim_code?: string;
  description?: string;
}) {
  return apiRequest<Agent>('/agents', {
    method: 'POST',
    body: JSON.stringify(data),
  });
}

export async function updateAgent(id: string, data: {
  bound_version_id?: number | null;
  name?: string;
  endpoint?: string;
  claim_code?: string;
  description?: string;
}) {
  return apiRequest<Agent>(`/agents/${id}`, {
    method: 'PUT',
    body: JSON.stringify(data),
  });
}

export async function deleteAgent(id: string) {
  return apiRequest<{ message: string }>(`/agents/${id}`, {
    method: 'DELETE',
  });
}

export async function handshakeAgent(id: string) {
  return apiRequest<{ agent: Agent; handshake: HandshakeResp }>(`/agents/${id}/handshake`, {
    method: 'POST',
  });
}

export async function discoverAgentProcesses(id: string) {
  return apiRequest<{ items: DiscoveredProcess[] }>(`/agents/${id}/discover-processes`);
}

export async function forceUnlockAgentLease(id: string, reason: string) {
  return apiRequest<{ message: string; agent: Agent }>(`/agents/${id}/lease/force-unlock`, {
    method: 'POST',
    body: JSON.stringify({ reason }),
  });
}

export async function listProcesses(params?: {
  agent_id?: string;
  arch_process_id?: string;
  scope?: 'SHARED' | 'PRIVATE';
  module_id?: string;
  search?: string;
  page?: number;
  page_size?: number;
}) {
  const query = new URLSearchParams();
  if (params?.agent_id) query.set('agent_id', params.agent_id);
  if (params?.arch_process_id) query.set('arch_process_id', params.arch_process_id);
  if (params?.scope) query.set('scope', params.scope);
  if (params?.module_id) query.set('module_id', params.module_id);
  if (params?.search) query.set('search', params.search);
  if (params?.page) query.set('page', String(params.page));
  if (params?.page_size) query.set('page_size', String(params.page_size));
  const qs = query.toString();
  return apiRequest<PaginatedResponse<Process>>(`/processes${qs ? `?${qs}` : ''}`);
}

export async function listReplayTargetProcesses(archProcessId: string): Promise<Process[]> {
  const processes: Process[] = [];
  for (let page = 1; ; page++) {
    const { items, total } = await listProcesses({ arch_process_id: archProcessId, page, page_size: 100 });
    processes.push(...items);
    if (!items.length || processes.length >= total) return processes;
  }
}

export async function createProcess(data: {
  agent_id: string;
  arch_process_id?: number | string;
  csg_endpoint?: string;
  group_name?: string;
  name?: string;
  listen_port?: number;
  override_listen_port?: number | null;
  override_cmd_pattern?: string;
  advertise_ip?: string;
  listen_ip?: string;
  cmd_pattern?: string;
  module_ids?: string[];
  extra_downstreams?: string[];
  probe_desired_state?: 'ARMED' | 'DISARMED';
  description?: string;
}) {
  return apiRequest<Process>('/processes', {
    method: 'POST',
    body: JSON.stringify(data),
  });
}

export async function updateProcess(id: string, data: {
  name?: string;
  group_name?: string;
  csg_endpoint?: string;
  listen_port?: number;
  override_listen_port?: number | null;
  override_cmd_pattern?: string;
  advertise_ip?: string;
  listen_ip?: string;
  cmd_pattern?: string;
  module_ids?: string[];
  extra_downstreams?: string[];
  probe_desired_state?: 'ARMED' | 'DISARMED';
  description?: string;
}) {
  return apiRequest<Process>(`/processes/${id}`, {
    method: 'PUT',
    body: JSON.stringify(data),
  });
}

export async function deleteProcess(id: string) {
  return apiRequest<{ message: string }>(`/processes/${id}`, {
    method: 'DELETE',
  });
}

export async function batchUpdateProcessMounts(
  agentId: string | number,
  req: BatchProcessMountReq
) {
  return apiRequest<{ message: string; mounts_count: number; mounts_revision: number }>(
    `/agents/${agentId}/process-mounts`,
    {
      method: 'PUT',
      body: JSON.stringify(req),
    }
  );
}

export async function disarmAllProbes(agentId: string | number) {
  return apiRequest<{ message: string; disarmed_count: number }>(
    `/agents/${agentId}/probes/disarm-all`,
    {
      method: 'POST',
    }
  );
}

export async function armAllProbes(agentId: string | number) {
  return apiRequest<{ message: string; agent?: Agent }>(
    `/agents/${agentId}/probes/arm-all`,
    {
      method: 'POST',
    }
  );
}

export async function disarmProcessProbe(
  processId: string | number,
  force?: boolean
) {
  const qs = force ? '?force=true' : '';
  return apiRequest<{ message: string; process_id: number; probe_status: string }>(
    `/processes/${processId}/disarm${qs}`,
    {
      method: 'POST',
    }
  );
}

export async function armProcessProbe(processId: string | number) {
  return apiRequest<Process>(
    `/processes/${processId}/arm`,
    {
      method: 'POST',
    }
  );
}

export async function rearmAgentProbes(agentId: string | number) {
  return apiRequest<{
    message: string;
    agent?: Agent;
    processes?: Process[];
    diagnostics?: unknown;
    has_error: boolean;
  }>(
    `/agents/${agentId}/probes/rearm`,
    {
      method: 'POST',
    }
  );
}

export async function getAgentCSGTopology(
  agentId: string | number,
  csgAddr?: string
) {
  const qs = csgAddr ? `?csg_addr=${encodeURIComponent(csgAddr)}` : '';
  return apiRequest<CSGTopologyReconcileResp>(`/agents/${agentId}/csg/topology${qs}`);
}

export async function listAgentEnvironments(
  agentId: string | number,
  archProcessId?: string | number
) {
  const qs =
    archProcessId !== undefined && archProcessId !== null && String(archProcessId) !== ''
      ? `?arch_process_id=${encodeURIComponent(String(archProcessId))}`
      : '';
  return apiRequest<AgentEnvironmentsResp>(`/agents/${agentId}/environments${qs}`);
}

export async function listAgentDriftEvents(
  agentId: string | number,
  params?: { csg_endpoint?: string; limit?: number }
) {
  const q = new URLSearchParams();
  if (params?.csg_endpoint) q.set('csg_endpoint', params.csg_endpoint);
  if (params?.limit) q.set('limit', String(params.limit));
  const qs = q.toString();
  return apiRequest<AgentDriftEventsResp>(`/agents/${agentId}/drift-events${qs ? `?${qs}` : ''}`);
}

import { apiRequest } from './client';
import type { CIGateRunDTO, CIGateRunListQuery, PaginatedResponse } from '../types';

export async function listCIGateRuns(
  params?: CIGateRunListQuery
): Promise<PaginatedResponse<CIGateRunDTO>> {
  const query = new URLSearchParams();
  if (params?.page) query.set('page', String(params.page));
  if (params?.page_size) query.set('page_size', String(params.page_size));
  if (params?.gate_status) query.set('gate_status', params.gate_status);
  if (params?.arch_process_id) query.set('arch_process_id', String(params.arch_process_id));
  if (params?.env_agent_id) query.set('env_agent_id', String(params.env_agent_id));
  if (params?.search) query.set('search', params.search);
  const qs = query.toString();
  return apiRequest<PaginatedResponse<CIGateRunDTO>>(`/ci-gate-runs${qs ? `?${qs}` : ''}`);
}

export async function getCIGateRunDetail(id: number | string): Promise<CIGateRunDTO> {
  return apiRequest<CIGateRunDTO>(`/ci-gate-runs/${id}`);
}

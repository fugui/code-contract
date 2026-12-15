import { poolDownload } from '../context/poolStore';
import { AUTH_TOKEN_KEY } from '@code/common';
import { apiRequest, buildProductHeaders, getBaseUrl } from './client';
import type {
  DuplicateSuppliesResponseDTO,
  ExemptDuplicateSuppliesResponseDTO,
  OverrideProtoOwnershipRequestDTO,
  ProtoFileOwnershipRecordDTO,
  ProtoOwnershipGapsResponseDTO,
  ReconcileOwnershipResultDTO,
  RemediateDuplicateSuppliesResponseDTO,
} from '../types/proto_ownership';

export function reconcileProtoOwnership(gitRepoIds?: number[]): Promise<ReconcileOwnershipResultDTO> {
  return apiRequest<ReconcileOwnershipResultDTO>('/proto-ownership/reconcile', {
    method: 'POST',
    body: JSON.stringify(gitRepoIds && gitRepoIds.length > 0 ? { git_repo_ids: gitRepoIds } : {}),
  });
}

function buildGapsQueryString(params?: {
  subsystem_id?: number;
  gap_reason?: string;
  format?: string;
}): string {
  const qs = new URLSearchParams();
  if (params?.subsystem_id && params.subsystem_id > 0) {
    qs.set('subsystem_id', String(params.subsystem_id));
  }
  if (params?.gap_reason?.trim()) {
    qs.set('gap_reason', params.gap_reason.trim());
  }
  if (params?.format?.trim()) {
    qs.set('format', params.format.trim());
  }
  const s = qs.toString();
  return s ? `?${s}` : '';
}

export function getProtoOwnershipGaps(params?: {
  subsystem_id?: number;
  gap_reason?: string;
}): Promise<ProtoOwnershipGapsResponseDTO> {
  return apiRequest<ProtoOwnershipGapsResponseDTO>(
    `/proto-ownership/gaps${buildGapsQueryString(params)}`
  );
}

export async function exportProtoOwnershipGapsCSV(params?: {
  subsystem_id?: number;
  gap_reason?: string;
}): Promise<string> {
  const token = typeof localStorage !== 'undefined' ? localStorage.getItem(AUTH_TOKEN_KEY) : null;
  const headers: Record<string, string> = {
    ...buildProductHeaders(),
    ...(token ? { Authorization: `Bearer ${token}` } : {}),
  };
  const url = `${getBaseUrl()}/proto-ownership/gaps${buildGapsQueryString({
    ...params,
    format: 'csv',
  })}`;
  const res = await poolDownload(url, { method: 'GET', headers });
  if (!res.ok) {
    throw new Error(`导出归属缺口 CSV 失败 (${res.status})`);
  }
  return await res.text();
}

export function overrideProtoFileOwnership(
  protoFileId: number,
  payload: OverrideProtoOwnershipRequestDTO
): Promise<ProtoFileOwnershipRecordDTO> {
  return apiRequest<ProtoFileOwnershipRecordDTO>(`/proto-files/${protoFileId}/ownership`, {
    method: 'PUT',
    body: JSON.stringify(payload),
  });
}

export function listDuplicateSupplies(params?: {
  content_identical?: boolean;
  include_resolved?: boolean;
}): Promise<DuplicateSuppliesResponseDTO> {
  const qs = new URLSearchParams();
  if (params?.content_identical !== undefined) {
    qs.set('content_identical', String(params.content_identical));
  }
  if (params?.include_resolved) {
    qs.set('include_resolved', 'true');
  }
  const suffix = qs.toString() ? `?${qs.toString()}` : '';
  return apiRequest<DuplicateSuppliesResponseDTO>(`/proto-ownership/duplicate-supplies${suffix}`);
}

export function exemptDuplicateSupplies(payload: {
  glob_pattern?: string;
  logical_paths?: string[];
}): Promise<ExemptDuplicateSuppliesResponseDTO> {
  return apiRequest<ExemptDuplicateSuppliesResponseDTO>('/proto-ownership/duplicate-supplies/exempt', {
    method: 'POST',
    body: JSON.stringify(payload),
  });
}

export function remediateDuplicateSupplies(payload: {
  logical_paths: string[];
  target_git_repo_ids?: number[];
}): Promise<RemediateDuplicateSuppliesResponseDTO> {
  return apiRequest<RemediateDuplicateSuppliesResponseDTO>(
    '/proto-ownership/duplicate-supplies/remediate',
    {
      method: 'POST',
      body: JSON.stringify(payload),
    }
  );
}

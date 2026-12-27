import { poolDownload } from '../../context/poolStore';
import { AUTH_TOKEN_KEY } from '@code/common';
import { apiRequest } from '../client';
import { MODULE_BASE_PATH } from '../../constants';
import { getActiveProductId } from '../../context/productStore';
import type {
  CheckReportDTO,
  CheckReportListResponse,
  CheckRuleDTO,
  CheckRuleListResponse,
  CreateCheckRulePayload,
  CreateVocabularyTermPayload,
  PaginatedResponse,
  ProtoDocTreeResponse,
  ProtoFileContentResponse,
  ProtoFileDTO,
  ProtoFileVersionSummaryDTO,
  ProtoSchemaSourcesResponse,
  ProtoServiceDocDetailDTO,
  TriggerCheckScanPayload,
  UpdateCheckRulePayload,
  UpdateVocabularyTermPayload,
  VocabularyTermDTO,
  VocabularyTermListResponse,
} from '../../types';

// ==========================================
// M23: 活体接口参考文档与过渡只读源码 API
// ==========================================

export async function getProtoDocsTree(
  params?: {
    subsystem_id?: number;
    category?: string;
    schema_id?: number;
    include_deprecated?: boolean;
    include_methods?: boolean;
    search?: string;
  },
  options?: { signal?: AbortSignal }
) {
  const qs = new URLSearchParams();
  if (params?.subsystem_id) qs.set('subsystem_id', String(params.subsystem_id));
  if (params?.category) qs.set('category', params.category);
  if (params?.schema_id) qs.set('schema_id', String(params.schema_id));
  if (params?.include_deprecated !== undefined) {
    qs.set('include_deprecated', String(params.include_deprecated));
  }
  if (params?.include_methods !== undefined) {
    qs.set('include_methods', String(params.include_methods));
  }
  if (params?.search) qs.set('search', params.search);
  const query = qs.toString();
  return apiRequest<ProtoDocTreeResponse>(`/proto-docs/tree${query ? `?${query}` : ''}`, {
    signal: options?.signal,
  });
}

export async function getProtoServiceDocDetail(
  serviceName: string,
  schemaId?: number | string,
  options?: { signal?: AbortSignal }
) {
  const qs = new URLSearchParams();
  if (schemaId !== undefined && schemaId !== '') {
    qs.set('schema_id', String(schemaId));
  }
  const query = qs.toString();
  return apiRequest<ProtoServiceDocDetailDTO>(
    `/proto-docs/services/${encodeURIComponent(serviceName)}${query ? `?${query}` : ''}`,
    {
      signal: options?.signal,
    }
  );
}

export async function exportProtoDocsMarkdown(params: {
  service_name?: string;
  schema_id?: number | string;
  subsystem_id?: number | string;
}) {
  const qs = new URLSearchParams();
  if (params.service_name) qs.set('service_name', params.service_name);
  if (params.schema_id !== undefined && params.schema_id !== '') {
    qs.set('schema_id', String(params.schema_id));
  }
  if (params.subsystem_id !== undefined && params.subsystem_id !== '') {
    qs.set('subsystem_id', String(params.subsystem_id));
  }
  qs.set('format', 'markdown');

  const token = localStorage.getItem(AUTH_TOKEN_KEY) ?? '';
  const productId = getActiveProductId();
  const isEmbedded = typeof window !== 'undefined' && Boolean(window.__POWERED_BY_PORTAL__);
  const url = isEmbedded
    ? `${MODULE_BASE_PATH}/api/proto-docs/export?${qs.toString()}`
    : `/api/proto-docs/export?${qs.toString()}`;

  const res = await poolDownload(url, {
    method: 'GET',
    headers: {
      ...(token ? { Authorization: `Bearer ${token}` } : {}),
      ...(productId ? { 'X-Product-Id': String(productId) } : {}),
    },
  });
  if (!res.ok) {
    throw new Error('导出离线 Markdown 接口参考手册失败');
  }

  const blob = await res.blob();
  let fileName = `${params.service_name || 'proto-reference'}.md`;
  const disposition = res.headers.get('Content-Disposition');
  if (disposition && disposition.includes('filename=')) {
    const matched = /filename="?([^";]+)"?/i.exec(disposition);
    if (matched?.[1]) {
      fileName = matched[1];
    }
  }

  const objectUrl = window.URL.createObjectURL(blob);
  const a = document.createElement('a');
  a.href = objectUrl;
  a.download = fileName;
  document.body.appendChild(a);
  a.click();
  a.remove();
  window.URL.revokeObjectURL(objectUrl);
}

export async function getProtoSchemaSources(schemaId: number | string, filePath?: string) {
  const qs = new URLSearchParams();
  if (filePath) qs.set('file_path', filePath);
  const query = qs.toString();
  return apiRequest<ProtoSchemaSourcesResponse>(
    `/proto-schemas/${schemaId}/sources${query ? `?${query}` : ''}`
  );
}

export async function listProtoFiles(params?: {
  git_repo_id?: number;
  bundle_id?: number;
  target_schema_name?: string;
  package_name?: string;
  pipeline_status?: 'COLLECTED' | 'NORMALIZED' | 'QUARANTINED' | string;
  quarantine_stage?: 'COLLECT' | 'NORMALIZE' | 'RECONCILE_R8' | string;
  in_service_closure?: boolean;
  is_uservice_source?: boolean;
  is_harvested_base?: boolean;
  include_deleted?: boolean;
  search?: string;
  page?: number;
  page_size?: number;
}) {
  const qs = new URLSearchParams();
  if (params?.git_repo_id) qs.set('git_repo_id', String(params.git_repo_id));
  if (params?.bundle_id) qs.set('bundle_id', String(params.bundle_id));
  if (params?.target_schema_name) qs.set('target_schema_name', params.target_schema_name);
  if (params?.package_name) qs.set('package_name', params.package_name);
  if (params?.pipeline_status) qs.set('pipeline_status', params.pipeline_status);
  if (params?.quarantine_stage) qs.set('quarantine_stage', params.quarantine_stage);
  if (params?.in_service_closure !== undefined) {
    qs.set('in_service_closure', params.in_service_closure ? 'true' : 'false');
  }
  if (params?.is_uservice_source !== undefined) {
    qs.set('is_uservice_source', params.is_uservice_source ? 'true' : 'false');
  }
  if (params?.is_harvested_base !== undefined) {
    qs.set('is_harvested_base', params.is_harvested_base ? 'true' : 'false');
  }
  if (params?.include_deleted !== undefined) {
    qs.set('include_deleted', params.include_deleted ? 'true' : 'false');
  }
  if (params?.search) qs.set('search', params.search);
  if (params?.page) qs.set('page', String(params.page));
  if (params?.page_size) qs.set('page_size', String(params.page_size));
  const query = qs.toString();
  return apiRequest<PaginatedResponse<ProtoFileDTO> & { storage_mode?: string }>(
    `/proto-files${query ? `?${query}` : ''}`
  );
}

export async function getProtoFileContent(fileId: number | string, version?: number) {
  const qs = new URLSearchParams();
  if (version) qs.set('version', String(version));
  const query = qs.toString();
  return apiRequest<ProtoFileContentResponse>(
    `/proto-files/${fileId}/content${query ? `?${query}` : ''}`
  );
}

export async function listProtoFileVersions(
  fileId: number | string,
  params?: { page?: number; page_size?: number }
) {
  const qs = new URLSearchParams();
  if (params?.page) qs.set('page', String(params.page));
  if (params?.page_size) qs.set('page_size', String(params.page_size));
  const query = qs.toString();
  return apiRequest<PaginatedResponse<ProtoFileVersionSummaryDTO>>(
    `/proto-files/${fileId}/versions${query ? `?${query}` : ''}`
  );
}

export async function listCheckRules(params?: {
  page?: number;
  page_size?: number;
  category?: string;
  severity?: string;
  is_enabled?: string;
  search?: string;
}) {
  const qs = new URLSearchParams();
  if (params?.page) qs.set('page', String(params.page));
  if (params?.page_size) qs.set('page_size', String(params.page_size));
  if (params?.category) qs.set('category', params.category);
  if (params?.severity) qs.set('severity', params.severity);
  if (params?.is_enabled) qs.set('is_enabled', params.is_enabled);
  if (params?.search) qs.set('search', params.search);
  const query = qs.toString();
  return apiRequest<CheckRuleListResponse>(`/check-rules${query ? `?${query}` : ''}`);
}

export async function createCheckRule(payload: CreateCheckRulePayload) {
  return apiRequest<CheckRuleDTO>('/check-rules', {
    method: 'POST',
    body: JSON.stringify(payload),
  });
}

export async function updateCheckRule(id: number, payload: UpdateCheckRulePayload) {
  return apiRequest<CheckRuleDTO>(`/check-rules/${id}`, {
    method: 'PUT',
    body: JSON.stringify(payload),
  });
}

export async function deleteCheckRule(id: number) {
  return apiRequest<{ message: string; id: number }>(`/check-rules/${id}`, {
    method: 'DELETE',
  });
}

export async function listVocabularyTerms(params?: {
  page?: number;
  page_size?: number;
  domain?: string;
  source?: string;
  is_approved?: string;
  search?: string;
}) {
  const qs = new URLSearchParams();
  if (params?.page) qs.set('page', String(params.page));
  if (params?.page_size) qs.set('page_size', String(params.page_size));
  if (params?.domain) qs.set('domain', params.domain);
  if (params?.source) qs.set('source', params.source);
  if (params?.is_approved) qs.set('is_approved', params.is_approved);
  if (params?.search) qs.set('search', params.search);
  const query = qs.toString();
  return apiRequest<VocabularyTermListResponse>(`/vocabulary-terms${query ? `?${query}` : ''}`);
}

export async function createVocabularyTerm(payload: CreateVocabularyTermPayload) {
  return apiRequest<VocabularyTermDTO>('/vocabulary-terms', {
    method: 'POST',
    body: JSON.stringify(payload),
  });
}

export async function updateVocabularyTerm(id: number, payload: UpdateVocabularyTermPayload) {
  return apiRequest<VocabularyTermDTO>(`/vocabulary-terms/${id}`, {
    method: 'PUT',
    body: JSON.stringify(payload),
  });
}

export async function deleteVocabularyTerm(id: number) {
  return apiRequest<{ message: string; id: number }>(`/vocabulary-terms/${id}`, {
    method: 'DELETE',
  });
}

export async function triggerCheckReportScan(payload: TriggerCheckScanPayload) {
  return apiRequest<CheckReportDTO>('/check-reports/scan', {
    method: 'POST',
    body: JSON.stringify(payload),
  });
}

export async function listCheckReports(params?: {
  page?: number;
  page_size?: number;
  schema_id?: number;
  status?: string;
  trigger_source?: string;
}) {
  const qs = new URLSearchParams();
  if (params?.page) qs.set('page', String(params.page));
  if (params?.page_size) qs.set('page_size', String(params.page_size));
  if (params?.schema_id) qs.set('schema_id', String(params.schema_id));
  if (params?.status) qs.set('status', params.status);
  if (params?.trigger_source) qs.set('trigger_source', params.trigger_source);
  const query = qs.toString();
  return apiRequest<CheckReportListResponse>(`/check-reports${query ? `?${query}` : ''}`);
}

export async function getCheckReportDetail(id: number) {
  return apiRequest<CheckReportDTO>(`/check-reports/${id}`);
}


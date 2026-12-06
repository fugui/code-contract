import { AUTH_TOKEN_KEY } from '@code/common';
import { MODULE_BASE_PATH } from '../constants';
import { getActiveProductId } from '../context/productStore';
import { apiRequest } from './client';
import type {
  GenerateRemediationPlansRequest,
  GenerateRemediationPlansResponse,
  RemediationDecisionInput,
  RemediationPlanDetail,
  RemediationPlanListResponse,
  RemediationPlanRecord,
  RemediationPlanV1Snapshot,
} from '../types/remediation';
import type { RemediationTokenRotateResponse } from '../types';

export interface ListRemediationPlansParams {
  status?: string;
  subsystem?: string;
  wave?: string;
  keyword?: string;
  page?: number;
  page_size?: number;
}

export async function listRemediationPlans(
  params: ListRemediationPlansParams = {}
): Promise<RemediationPlanListResponse> {
  const qs = new URLSearchParams();
  if (params.status) qs.set('status', params.status);
  if (params.subsystem) qs.set('subsystem', params.subsystem);
  if (params.wave) qs.set('wave', params.wave);
  if (params.keyword) qs.set('keyword', params.keyword);
  if (params.page) qs.set('page', String(params.page));
  if (params.page_size) qs.set('page_size', String(params.page_size));
  const suffix = qs.toString() ? `?${qs.toString()}` : '';
  return apiRequest<RemediationPlanListResponse>(`/remediation/plans${suffix}`);
}

export async function getRemediationPlan(planId: string): Promise<RemediationPlanDetail> {
  return apiRequest<RemediationPlanDetail>(`/remediation/plans/${encodeURIComponent(planId)}`);
}

export async function generateRemediationPlans(
  req: GenerateRemediationPlansRequest = {}
): Promise<GenerateRemediationPlansResponse> {
  return apiRequest<GenerateRemediationPlansResponse>('/remediation/plans/generate', {
    method: 'POST',
    body: JSON.stringify(req),
  });
}

export async function submitRemediationDecisions(
  planId: string,
  decisions: RemediationDecisionInput[]
): Promise<RemediationPlanRecord> {
  return apiRequest<RemediationPlanRecord>(
    `/remediation/plans/${encodeURIComponent(planId)}/decisions`,
    {
      method: 'POST',
      body: JSON.stringify({ decisions }),
    }
  );
}

export async function confirmRemediationPlan(
  planId: string
): Promise<RemediationPlanV1Snapshot> {
  return apiRequest<RemediationPlanV1Snapshot>(
    `/remediation/plans/${encodeURIComponent(planId)}/confirm`,
    {
      method: 'POST',
      body: JSON.stringify({}),
    }
  );
}

export async function rotateRemediationToken(
  description = ''
): Promise<RemediationTokenRotateResponse> {
  return apiRequest<RemediationTokenRotateResponse>('/admin/remediation-token/rotate', {
    method: 'POST',
    body: JSON.stringify({ description }),
  });
}

export async function revokeRemediationToken(): Promise<{ product_id: number; message: string }> {
  return apiRequest<{ product_id: number; message: string }>('/admin/remediation-token', {
    method: 'DELETE',
  });
}

export async function downloadRemediationPlanMarkdown(planId: string): Promise<void> {
  const isPortal = typeof window !== 'undefined' && Boolean(window.__POWERED_BY_PORTAL__);
  const baseUrl = isPortal ? `${MODULE_BASE_PATH}/api` : '/api';
  const token = typeof localStorage !== 'undefined' ? localStorage.getItem(AUTH_TOKEN_KEY) : null;
  const productId = getActiveProductId();
  const headers: Record<string, string> = {};
  if (token) headers.Authorization = `Bearer ${token}`;
  if (productId && productId > 0) headers['X-Product-Id'] = String(productId);

  const resp = await fetch(
    `${baseUrl}/remediation/plans/${encodeURIComponent(planId)}?format=markdown`,
    { headers }
  );
  if (!resp.ok) {
    throw new Error(`下载 Markdown 整改报告失败 (${resp.status})`);
  }
  const blob = await resp.blob();
  const url = URL.createObjectURL(blob);
  const anchor = document.createElement('a');
  anchor.href = url;
  anchor.download = `${planId}.md`;
  document.body.appendChild(anchor);
  anchor.click();
  document.body.removeChild(anchor);
  URL.revokeObjectURL(url);
}

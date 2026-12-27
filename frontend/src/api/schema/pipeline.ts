import { apiRequest } from '../client';
import type {
  PoolReconcileResponse,
  PromoteAutoFixesRequest,
  PromoteAutoFixesResponse,
  ProtoSyncJobDTO,
  TriggerPoolReconcilePayload,
} from '../../types';

// =====================================================================
// ADR-28: 全池 Stage C+ 协调、R7/R8 运行查询与自动修复规则固化 API
// =====================================================================

export async function triggerPoolReconcile(payload?: TriggerPoolReconcilePayload) {
  return apiRequest<PoolReconcileResponse | { status: string; message: string }>(
    '/proto-governance/reconcile-pool',
    {
      method: 'POST',
      body: JSON.stringify(payload ?? {}),
    }
  );
}

export async function getLatestPoolReconcileRun() {
  return apiRequest<PoolReconcileResponse>('/proto-governance/reconcile-runs/latest');
}

export async function getPoolReconcileRun(id: number | string) {
  return apiRequest<PoolReconcileResponse>(`/proto-governance/reconcile-runs/${id}`);
}

export async function promotePoolAutoFixes(payload: PromoteAutoFixesRequest) {
  return apiRequest<PromoteAutoFixesResponse>('/proto-governance/auto-fixes/promote', {
    method: 'POST',
    body: JSON.stringify(payload),
  });
}

// =====================================================================
// ADR-29: 四阶段一体化 Proto 契约流水线与单仓拓扑发布 API
// =====================================================================

export async function fetchProtoPipelineOverview() {
  return apiRequest<import('../../types').PipelineOverviewDTO>('/proto-pipeline/overview');
}

export async function runProtoPipeline(payload?: import('../../types').RunProtoPipelinePayload) {
  return apiRequest<{
    pipeline_run: import('../../types').ProtoPipelineRunDTO;
    lock_holder?: import('../../types').PipelineLockHolderDTO | null;
  }>('/proto-pipeline/run', {
    method: 'POST',
    body: JSON.stringify(payload ?? {}),
  });
}

export async function fetchProtoPipelineRun(runId: number | string) {
  return apiRequest<{
    pipeline_run: import('../../types').ProtoPipelineRunDTO;
    lock_holder?: import('../../types').PipelineLockHolderDTO | null;
    sync_job?: ProtoSyncJobDTO;
    reconcile_run?: import('../../types').PoolReconcileRunDTO;
    publish_run?: import('../../types').ProtoPublishRunDTO;
    publish_details?: import('../../types').PublishRunDetailsDTO;
  }>(`/proto-pipeline/runs/${runId}`);
}

export async function publishProtoPipeline(payload?: import('../../types').PublishProtoPipelinePayload) {
  return apiRequest<{
    run: import('../../types').ProtoPublishRunDTO;
    details: import('../../types').PublishRunDetailsDTO;
  }>('/proto-pipeline/publish', {
    method: 'POST',
    body: JSON.stringify(payload ?? {}),
  });
}

export async function fetchLatestProtoPublishRun() {
  return apiRequest<{
    run: import('../../types').ProtoPublishRunDTO | null;
    details: import('../../types').PublishRunDetailsDTO | null;
  }>('/proto-pipeline/publish-runs/latest');
}

export async function fetchProtoPublishRun(runId: number | string) {
  return apiRequest<{
    run: import('../../types').ProtoPublishRunDTO;
    details: import('../../types').PublishRunDetailsDTO;
  }>(`/proto-pipeline/publish-runs/${runId}`);
}

export async function approvePublishRunBreaking(
  runId: number | string,
  payload: { schema_ids: number[]; breaking_reason: string }
) {
  return apiRequest<{ run: import('../../types').ProtoPublishRunDTO; details: import('../../types').PublishRunDetailsDTO }>(
    `/proto-pipeline/publish-runs/${runId}/approve-breaking`,
    {
      method: 'POST',
      body: JSON.stringify(payload),
    }
  );
}

export async function cancelPublishCandidate(id: number) {
  return apiRequest(`/proto-pipeline/publish-runs/${id}/cancel`, { method: 'POST' });
}

export async function confirmPreviewPublishRun(runId: number | string) {
  return apiRequest<{
    run: import('../../types').ProtoPublishRunDTO;
    details: import('../../types').PublishRunDetailsDTO;
  }>(`/proto-pipeline/publish-runs/${runId}/confirm`, {
    method: 'POST',
  });
}

export async function fetchArchivedExternalSchemas() {
  return apiRequest<{ items: import('../../types').ArchivedExternalSchemaDTO[] }>(
    '/proto-pipeline/archived-external-schemas'
  );
}

export async function listBreakingChangeEvents(params?: {
  page?: number;
  page_size?: number;
  status?: string;
  attribution_status?: string;
  source?: string;
  publish_run_id?: number;
  q?: string;
}) {
  const query = new URLSearchParams();
  if (params?.page) query.set('page', String(params.page));
  if (params?.page_size) query.set('page_size', String(params.page_size));
  if (params?.status) query.set('status', params.status);
  if (params?.attribution_status) query.set('attribution_status', params.attribution_status);
  if (params?.source) query.set('source', params.source);
  if (params?.publish_run_id) query.set('publish_run_id', String(params.publish_run_id));
  if (params?.q) query.set('q', params.q);
  const qs = query.toString();
  return apiRequest<import('../../types').BreakingChangeEventListResponse>(
    `/breaking-change-events${qs ? `?${qs}` : ''}`
  );
}

export async function getBreakingChangeEvent(id: number | string) {
  return apiRequest<import('../../types').BreakingChangeEventDTO>(`/breaking-change-events/${id}`);
}

export async function acknowledgeBreakingChangeEvent(id: number | string, note?: string) {
  return apiRequest<import('../../types').BreakingChangeEventDTO>(
    `/breaking-change-events/${id}/acknowledge`,
    {
      method: 'POST',
      body: JSON.stringify({ note: note || '' }),
    }
  );
}

export async function batchAcknowledgeBreakingChangeEvents(ids: number[], note?: string) {
  return apiRequest<{ acknowledged_count: number }>(`/breaking-change-events/batch-acknowledge`, {
    method: 'POST',
    body: JSON.stringify({ ids, note: note || '' }),
  });
}

export async function reattributeBreakingChangeEvent(id: number | string) {
  return apiRequest<import('../../types').BreakingChangeEventDTO>(
    `/breaking-change-events/${id}/reattribute`,
    {
      method: 'POST',
    }
  );
}

export async function batchReattributeBreakingChangeEvents(payload?: {
  event_ids?: number[];
  only_unattributed?: boolean;
  limit?: number;
}) {
  return apiRequest<{
    processed_count: number;
    updated_count: number;
    failed_count?: number;
  }>(`/breaking-change-events/reattribute-batch`, {
    method: 'POST',
    body: JSON.stringify(payload ?? { only_unattributed: true }),
  });
}

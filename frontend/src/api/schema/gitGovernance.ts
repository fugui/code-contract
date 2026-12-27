import { apiRequest } from '../client';
import type {
  ApplyGovernanceResponse,
  ArchAssignmentSuggestionDTO,
  BaselineReportDTO,
  GitConsistencyReportDTO,
  GitProtoBundleDTO,
  GitRepoBranchesResponse,
  GitRepoBundleInput,
  GitRepoDTO,
  GitReposSyncSummaryDTO,
  GlobalGovernanceDryRunResultDTO,
  GovernanceConfigDocDTO,
  PaginatedResponse,
  ProtoConflictsReportDTO,
  ProtoFilesTreeResponse,
  ProtoGovernanceConfigResponse,
  ProtoImportOwnerDTO,
  ProtoImportOwnerListResponse,
  ProtoSyncJobDTO,
  RepoGovernanceDryRunResultDTO,
  ResolveProtoConflictInput,
  SyncAllGitReposPayload,
  TriggerGitSyncResponse,
  UpdateGitRepoGovernancePayload,
  UpdateGitRepoPayload,
} from '../../types';

// =====================================================================
// M25: Git 仓库、Monorepo 多包 (Bundles) 与只读一致性对账 API
// =====================================================================

export async function listGitRepos(params?: {
  provider?: string;
  proto_status?: string;
  service_group?: string;
  subsystem_id?: number;
  sync_enabled?: boolean;
  has_quarantined?: boolean;
  last_sync_status?: string;
  search?: string;
  page?: number;
  page_size?: number;
}) {
  const qs = new URLSearchParams();
  if (params?.provider) qs.set('provider', params.provider);
  if (params?.proto_status) qs.set('proto_status', params.proto_status);
  if (params?.subsystem_id) qs.set('subsystem_id', String(params.subsystem_id));
  if (params?.service_group) qs.set('service_group', params.service_group);
  if (params?.sync_enabled !== undefined) qs.set('sync_enabled', String(params.sync_enabled));
  if (params?.has_quarantined !== undefined) qs.set('has_quarantined', String(params.has_quarantined));
  if (params?.last_sync_status) qs.set('last_sync_status', params.last_sync_status);
  if (params?.search) qs.set('search', params.search);
  if (params?.page) qs.set('page', String(params.page));
  if (params?.page_size) qs.set('page_size', String(params.page_size));
  const query = qs.toString();
  return apiRequest<PaginatedResponse<GitRepoDTO>>(`/git-repos${query ? `?${query}` : ''}`);
}

export async function getGitRepoDetail(id: number | string) {
  return apiRequest<GitRepoDTO>(`/git-repos/${id}`);
}

export async function updateGitRepo(id: number | string, payload: UpdateGitRepoPayload) {
  return apiRequest<GitRepoDTO>(`/git-repos/${id}`, {
    method: 'PUT',
    body: JSON.stringify(payload),
  });
}

export async function createGitRepoBundle(repoId: number | string, payload: GitRepoBundleInput) {
  return apiRequest<GitProtoBundleDTO>(`/git-repos/${repoId}/bundles`, {
    method: 'POST',
    body: JSON.stringify(payload),
  });
}

export async function updateGitRepoBundle(
  repoId: number | string,
  bundleId: number | string,
  payload: Partial<GitRepoBundleInput>
) {
  return apiRequest<GitProtoBundleDTO>(`/git-repos/${repoId}/bundles/${bundleId}`, {
    method: 'PUT',
    body: JSON.stringify(payload),
  });
}

export async function deleteGitRepoBundle(repoId: number | string, bundleId: number | string) {
  return apiRequest<{ deleted: boolean; bundle_id: number }>(
    `/git-repos/${repoId}/bundles/${bundleId}`,
    {
      method: 'DELETE',
    }
  );
}

export async function triggerGitRepoSync(
  repoId: number | string,
  payload?: { bundle_id?: number; cache_policy?: import('../../types').SyncCachePolicy; force_recompile?: boolean }
) {
  return apiRequest<TriggerGitSyncResponse>(`/git-repos/${repoId}/sync`, {
    method: 'POST',
    body: JSON.stringify(payload ?? {}),
  });
}

export async function getGitRepoConsistency(
  repoId: number | string,
  params?: { bundle_id?: number; branch?: string }
) {
  const qs = new URLSearchParams();
  if (params?.bundle_id) qs.set('bundle_id', String(params.bundle_id));
  if (params?.branch) qs.set('branch', params.branch);
  const query = qs.toString();
  return apiRequest<GitConsistencyReportDTO>(
    `/git-repos/${repoId}/consistency${query ? `?${query}` : ''}`
  );
}

export async function getGitRepoBranches(repoId: number | string) {
  return apiRequest<GitRepoBranchesResponse>(`/git-repos/${repoId}/branches`);
}


// =====================================================================
// ADR-26 r4 & ADR-27: 平台唯一真值源、500+ 全量双按钮同步与方案 A 治理 API
// =====================================================================

export async function syncAllGitRepos(payload?: SyncAllGitReposPayload) {
  return apiRequest<ProtoSyncJobDTO>('/git-repos/sync-all', {
    method: 'POST',
    body: JSON.stringify(payload ?? {}),
  });
}

export async function getGitReposSyncSummary(align = false) {
  return apiRequest<GitReposSyncSummaryDTO>(
    `/git-repos/sync-summary${align ? '?align=true' : ''}`
  );
}

export async function getProtoSyncJob(jobId: number | string) {
  return apiRequest<ProtoSyncJobDTO>(`/git-repos/sync-jobs/${jobId}`);
}

export async function updateGitRepoGovernance(
  repoId: number | string,
  payload: UpdateGitRepoGovernancePayload
) {
  return apiRequest<GitRepoDTO>(`/git-repos/${repoId}/governance`, {
    method: 'PUT',
    body: JSON.stringify(payload),
  });
}

export async function dryRunGitRepoGovernance(
  repoId: number | string,
  payload?: UpdateGitRepoGovernancePayload
) {
  return apiRequest<RepoGovernanceDryRunResultDTO>(`/git-repos/${repoId}/governance/dry-run`, {
    method: 'POST',
    body: JSON.stringify(payload ?? {}),
  });
}

export async function getProtoGovernanceConfig() {
  return apiRequest<ProtoGovernanceConfigResponse>('/proto-governance/config');
}

export async function updateProtoGovernanceConfig(doc: GovernanceConfigDocDTO) {
  return apiRequest<{ doc: GovernanceConfigDocDTO; revision: number; config_sha256: string; affected_repos: number }>(
    '/proto-governance/config',
    {
      method: 'PUT',
      body: JSON.stringify(doc),
    }
  );
}

export async function dryRunProtoGovernance(payload: {
  config: GovernanceConfigDocDTO;
  repo_ids?: number[];
}) {
  return apiRequest<GlobalGovernanceDryRunResultDTO>('/proto-governance/dry-run', {
    method: 'POST',
    body: JSON.stringify(payload),
  });
}

type SingleNormalization = { repo_id: number; repo_name: string; normalized_count: number; quarantined_count: number };

export function normalizationMessage(result: ProtoSyncJobDTO | ApplyGovernanceResponse | SingleNormalization) {
  if ('id' in result) return `已提交离线重清洗任务 #${result.id}，整池发布后生效。`;
  if ('revision' in result) return `重清洗完成（配置修订 rev=${result.revision}），成功 ${result.succeeded_count}/${result.processed_count} 仓`;
  return `已完成 [${result.repo_name}] 重清洗，通过 ${result.normalized_count} 个，隔离 ${result.quarantined_count} 个。`;
}

export async function applyAndRenormalizeGovernance(payload?: {
  config?: GovernanceConfigDocDTO;
  repo_ids?: number[];
  force_recompile?: boolean;
}) {
  return apiRequest<ApplyGovernanceResponse | ProtoSyncJobDTO>('/proto-governance/apply-and-renormalize', {
    method: 'POST',
    body: JSON.stringify({ ...payload, cache_policy: 'CACHE_ONLY' }),
  });
}

export async function batchSyncGitRepos(payload?: {
  repo_ids?: number[];
  branch?: string;
  force_recompile?: boolean;
}) {
  return apiRequest<{ status: string; repo_ids: number[] }>('/git-repos/batch-sync', {
    method: 'POST',
    body: JSON.stringify(payload ?? {}),
  });
}

export async function reNormalizeGitRepo(repoId: number | string, force = true) {
  return apiRequest<SingleNormalization | ProtoSyncJobDTO>(
    `/git-repos/${repoId}/re-normalize`,
    {
      method: 'POST',
      body: JSON.stringify({ force, cache_policy: 'CACHE_ONLY' }),
    }
  );
}

export async function getGitReposBaselineReport() {
  return apiRequest<BaselineReportDTO>('/git-repos/baseline-report');
}

export async function getGitReposArchSuggestions() {
  return apiRequest<{ items: ArchAssignmentSuggestionDTO[]; total: number }>('/git-repos/arch-suggestions');
}

export async function getProtoFilesTree(params?: {
  view?: 'subsystem' | 'package';
  summary_only?: boolean;
  expand_repo_id?: number;
  expand_package?: string;
  subsystem?: string;
  git_repo_id?: number;
  pipeline_status?: string;
  in_service_closure?: boolean;
  is_uservice_source?: boolean;
  include_external_copy?: boolean;
  include_deleted?: boolean;
  search?: string;
}) {
  const qs = new URLSearchParams();
  if (params?.view) qs.set('view', params.view);
  if (params?.summary_only !== undefined) qs.set('summary_only', String(params.summary_only));
  if (params?.expand_repo_id) qs.set('expand_repo_id', String(params.expand_repo_id));
  if (params?.expand_package) qs.set('expand_package', params.expand_package);
  if (params?.subsystem) qs.set('subsystem', params.subsystem);
  if (params?.git_repo_id) qs.set('git_repo_id', String(params.git_repo_id));
  if (params?.pipeline_status) qs.set('pipeline_status', params.pipeline_status);
  if (params?.in_service_closure !== undefined) {
    qs.set('in_service_closure', String(params.in_service_closure));
  }
  if (params?.is_uservice_source !== undefined) {
    qs.set('is_uservice_source', String(params.is_uservice_source));
  }
  if (params?.include_external_copy !== undefined) {
    qs.set('include_external_copy', String(params.include_external_copy));
  }
  if (params?.include_deleted !== undefined) qs.set('include_deleted', String(params.include_deleted));
  if (params?.search) qs.set('search', params.search);
  const query = qs.toString();
  return apiRequest<ProtoFilesTreeResponse>(`/proto-files/tree${query ? `?${query}` : ''}`);
}

export async function listProtoImportOwners(params?: {
  source?: string;
  search?: string;
  page?: number;
  page_size?: number;
}) {
  const qs = new URLSearchParams();
  if (params?.source) qs.set('source', params.source);
  if (params?.search) qs.set('search', params.search);
  if (params?.page) qs.set('page', String(params.page));
  if (params?.page_size) qs.set('page_size', String(params.page_size));
  const query = qs.toString();
  return apiRequest<ProtoImportOwnerListResponse>(`/proto-import-owners${query ? `?${query}` : ''}`);
}

export async function upsertProtoImportOwner(payload: {
  logical_path: string;
  owner_git_repo_id: number;
  owner_bundle_id: number;
}) {
  return apiRequest<ProtoImportOwnerDTO>('/proto-import-owners', {
    method: 'PUT',
    body: JSON.stringify(payload),
  });
}

export async function deleteProtoImportOwner(id: number | string) {
  return apiRequest<{ deleted: boolean; id: number }>(`/proto-import-owners/${id}`, {
    method: 'DELETE',
  });
}

export async function listProtoConflicts() {
  return apiRequest<ProtoConflictsReportDTO>('/proto-conflicts');
}

export async function resolveProtoConflict(payload: ResolveProtoConflictInput) {
  return apiRequest<{ resolved: boolean; owners: ProtoImportOwnerDTO[] }>('/proto-conflicts/resolve', {
    method: 'POST',
    body: JSON.stringify(payload),
  });
}


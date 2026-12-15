import type { ProductVersion, VersionChange, VersionList } from '../context/versionScope';
import { apiRequest } from './client';

export function listVersions(productId: number, signal?: AbortSignal) {
  return apiRequest<VersionList>('/product-versions', {
    signal, headers: { 'X-Product-Id': String(productId) },
  });
}

export function saveVersion(productId: number, input: VersionChange, id?: number) {
  return apiRequest<ProductVersion>(id ? `/product-versions/${id}` : '/product-versions', {
    method: id ? 'PATCH' : 'POST',
    headers: { 'X-Product-Id': String(productId) },
    bodyData: input,
  });
}

export type OverrideKind = 'INHERIT' | 'EXCLUDE' | 'BRANCH' | 'TAG';
export type RepoOverride = { platform_repo_id: number } & (
  { inherit: true } | { enabled: false } | { enabled: true; ref_type: 'TAG' | 'BRANCH'; branch_or_tag: string }
);
export type CachePolicy = 'CACHE_ONLY' | 'FETCH_MISSING';

export interface InputRepo {
  platform_repo_id: number;
  repo_name: string;
  status: string;
  requested_ref?: string;
  attempts?: string[];
  ref_type?: string;
  resolved_ref?: string;
  resolved_commit?: string;
  branch_resolution_source?: 'TARGET' | 'FALLBACK' | 'OVERRIDE';
  cache_source?: string;
  commit_time?: string;
  reason?: string;
}

export interface VersionPreview {
  version_id: number;
  items: InputRepo[];
  input_fingerprint: string;
  cache_policy: CachePolicy;
  total_repos: number;
  blocking_count: number;
}

export function overrideApi(version: Pick<ProductVersion, 'id' | 'product_id'>, signal: AbortSignal) {
  const base = `/product-versions/${version.id}`;
  const options = { signal, headers: { 'X-Product-Id': String(version.product_id) } };
  return {
    list: () => apiRequest<{ items: RepoOverride[] }>(base + '/overrides', options),
    save: (items: RepoOverride[]) => apiRequest<{ items: RepoOverride[] }>(base + '/overrides', {
      ...options, method: 'PUT', bodyData: { items },
    }),
    preview: (cache_policy: CachePolicy, items: RepoOverride[]) => apiRequest<VersionPreview>(base + '/preview', {
      ...options, method: 'POST', bodyData: { cache_policy, items },
    }),
    collect: ({ input_fingerprint, cache_policy }: VersionPreview) => apiRequest<{ id: number; status: string }>('/git-repos/sync-all', {
      ...options, method: 'POST', bodyData: { version_id: version.id, cache_policy, input_fingerprint, scope: 'ALL' },
    }),
  };
}

export interface ContractChange {
  service_name: string;
  operation?: string;
  change: 'ADDED' | 'REMOVED' | 'MODIFIED';
  request_changed?: boolean;
  response_changed?: boolean;
  streaming_changed?: boolean;
}
type PublishedVersion = { version_id: number; fingerprint: string };
export interface Comparison {
  left: PublishedVersion;
  right: PublishedVersion;
  services: ContractChange[];
  methods: ContractChange[];
}

export function compareVersions(left: ProductVersion, rightId: number, signal: AbortSignal) {
  const query = new URLSearchParams({ left_version_id: String(left.id), right_version_id: String(rightId) });
  return apiRequest<Comparison>('/product-versions/diff?' + query, {
    signal, headers: { 'X-Product-Id': String(left.product_id) },
  });
}

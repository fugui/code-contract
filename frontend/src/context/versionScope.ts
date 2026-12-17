export interface ProductVersion {
  id: number;
  product_id: number;
  version_code: string;
  name: string;
  target_branch: string;
  fallback_branches: string[];
  is_default: boolean;
  status: 'ACTIVE' | 'ARCHIVED';
  config_revision: number;
  active_fingerprint: string;
  published_at: string | null;
}

export interface VersionList {
  items: ProductVersion[];
  unbound_agents: { id: number; name: string }[];
}

export type VersionChange = Partial<Pick<ProductVersion,
  'version_code' | 'name' | 'target_branch' | 'fallback_branches' | 'is_default' | 'status'
>> & { copy_from_version_id?: number };

const resourceKeys = ['schema_id', 'repo_id', 'file_id', 'bundle_id', 'operation_id', 'run_id', 'plan_id'];

export function productParams(params: URLSearchParams, productId: number) {
  const next = new URLSearchParams(params);
  if (params.has('product_id') && params.get('product_id') !== String(productId)) {
    for (const key of ['version_id', 'subsystem_id', 'service_group', 'page', ...resourceKeys]) next.delete(key);
  }
  next.set('product_id', String(productId));
  return next;
}

export function chooseVersion(items: ProductVersion[], pid: number, params: URLSearchParams) {
  const id = params.get('version_id');
  if (params.has('product_id') && params.get('product_id') !== String(pid)) return;
  return items.find((v) => v.product_id === pid && (id === null
    ? v.is_default && v.status === 'ACTIVE'
    : String(v.id) === id));
}

export function versionParams(params: URLSearchParams, version: ProductVersion) {
  const next = productParams(params, version.product_id);
  if (next.get('version_id') !== String(version.id)) {
    next.delete('page');
    if (params.has('version_id')) {
      for (const key of resourceKeys) next.delete(key);
    }
  }
  next.set('version_id', String(version.id));
  return next;
}

export function formatBranchPolicy(targetBranch: string, fallbackBranches: string[]): string {
  const verTarget = targetBranch.trim();
  const raw = verTarget
    ? [verTarget, ...fallbackBranches, '各仓 code-bench 默认分支', 'master', 'main']
    : ['各仓 code-bench 默认分支', ...fallbackBranches, 'master', 'main'];
  const seen = new Set<string>();
  const chain: string[] = [];
  for (const item of raw) {
    const branch = item.trim();
    if (!branch || seen.has(branch)) continue;
    seen.add(branch);
    chain.push(branch);
  }
  return chain.join(' → ');
}

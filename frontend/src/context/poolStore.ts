import type { ApiFetchOptions } from '@code/common';
import { getActiveProductId } from './productStore';

export type PoolKey = { productId: number; versionId: number };
let active: (PoolKey & { controller: AbortController }) | null = null;

export const isContractPage = (path: string) =>
  /\/(?:proto-(?:docs|catalog|sources|pipeline|governance|remediation)|schemas|ci-gates)(?:\/|$)/.test(path);

export function activatePool(next: PoolKey | null) {
  if (active?.productId === next?.productId && active?.versionId === next?.versionId) return;
  active?.controller.abort();
  active = next ? { ...next, controller: new AbortController() } : null;
}

export function currentPool(productId = getActiveProductId()) {
  if (!active || active.productId !== productId) return null;
  return { productId, versionId: active.versionId, signal: active.controller.signal };
}

export function poolUrl(url: string, versionId = currentPool()?.versionId) {
  if (!versionId || /[?&]version_id=/.test(url)) return url;
  return url + (url.includes('?') ? '&' : '?') + 'version_id=' + versionId;
}

const scoped = /^\/(?:proto-[\w-]+|git-repos|remediation|check-reports|breaking-change-events|mr-check-runs|ci-gate-runs|catalog|topology\/schema-imports|arch\/proto-services|arch\/binding-recommendations)(?:[/?]|$)/;
const task = /^\/(?:proto-pipeline\/|proto-governance\/(?:reconcile-pool|apply-and-renormalize)|git-repos\/(?:sync-all|batch-sync|\d+\/(?:sync|re-normalize)))/;

// 切换时只中断查询。已经提交给服务端的任务留在原池，迟到响应不能更新新视图。
export function scopeRequest(endpoint: string, options: ApiFetchOptions) {
  const pool = currentPool();
  if (!pool || !scoped.test(endpoint)) return { endpoint, options, scope: undefined };
  const { versionId, signal } = pool;
  const method = (options.method || 'GET').toUpperCase();
  if (method === 'GET') {
    const combined = options.signal ? AbortSignal.any([options.signal, signal]) : signal;
    return { endpoint: poolUrl(endpoint, versionId), options: { ...options, signal: combined }, scope: signal };
  }
  if (method === 'POST' && task.test(endpoint)) {
    const input = options.bodyData ?? (typeof options.body === 'string' && options.body ? JSON.parse(options.body) : {});
    const body = JSON.stringify({ version_id: versionId, ...input });
    const headers = new Headers(options.headers);
    headers.set('Content-Type', 'application/json');
    return { endpoint, options: { ...options, body, bodyData: undefined, headers }, scope: signal };
  }
  return { endpoint: poolUrl(endpoint, versionId), options, scope: signal };
}

export async function poolDownload(url: string, options: RequestInit) {
  const pool = currentPool();
  const result = await fetch(poolUrl(url), { ...options, signal: pool?.signal });
  pool?.signal.throwIfAborted();
  return result;
}

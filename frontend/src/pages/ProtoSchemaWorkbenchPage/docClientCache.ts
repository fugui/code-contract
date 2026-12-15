import type { ProtoDocTreeResponse, ProtoServiceDocDetailDTO } from '../../types';
import { currentPool } from '../../context/poolStore';
import { getActiveProductId } from '../../context/productStore';

const CLIENT_CACHE_TTL_MS = 60_000;
const MAX_TREE_CACHE_ENTRIES = 8;
const MAX_DETAIL_CACHE_ENTRIES = 30;

interface CacheEntry<T> {
  value: T;
  expiresAt: number;
}

const treeCache = new Map<string, CacheEntry<ProtoDocTreeResponse>>();
const detailCache = new Map<string, CacheEntry<ProtoServiceDocDetailDTO>>();

export function buildDocTreeClientCacheKey(params: {
  category?: string;
  includeDeprecated: boolean;
  schemaId?: number;
  productId?: number | null;
}): string {
  const pid = params.productId !== undefined ? (params.productId ?? 0) : (getActiveProductId() ?? 0);
  return JSON.stringify([
    pid,
    currentPool(pid)?.versionId ?? 0,
    params.category || '',
    params.includeDeprecated,
    params.schemaId ?? 0,
  ]);
}

export function buildServiceDetailClientCacheKey(
  serviceName: string,
  schemaId?: number | string,
  productId?: number | null
): string {
  const pid = productId !== undefined ? (productId ?? 0) : (getActiveProductId() ?? 0);
  const version = currentPool(pid)?.versionId;
  return `${pid}::${version ? version + "::" : ""}${schemaId !== undefined && schemaId !== '' ? String(schemaId) : 'active'}::${serviceName}`;
}

export function getCachedDocTree(key: string): ProtoDocTreeResponse | null {
  const hit = treeCache.get(key);
  if (!hit) return null;
  if (Date.now() >= hit.expiresAt) {
    treeCache.delete(key);
    return null;
  }
  // LRU 刷新访问顺序
  treeCache.delete(key);
  treeCache.set(key, hit);
  return hit.value;
}

export function setCachedDocTree(key: string, data: ProtoDocTreeResponse): void {
  if (treeCache.has(key)) {
    treeCache.delete(key);
  }
  while (treeCache.size >= MAX_TREE_CACHE_ENTRIES) {
    const oldestKey = treeCache.keys().next().value;
    if (oldestKey === undefined) break;
    treeCache.delete(oldestKey);
  }
  treeCache.set(key, {
    value: data,
    expiresAt: Date.now() + CLIENT_CACHE_TTL_MS,
  });
}

export function getCachedServiceDetail(key: string): ProtoServiceDocDetailDTO | null {
  const hit = detailCache.get(key);
  if (!hit) return null;
  if (Date.now() >= hit.expiresAt) {
    detailCache.delete(key);
    return null;
  }
  detailCache.delete(key);
  detailCache.set(key, hit);
  return hit.value;
}

export function setCachedServiceDetail(key: string, data: ProtoServiceDocDetailDTO): void {
  if (detailCache.has(key)) {
    detailCache.delete(key);
  }
  while (detailCache.size >= MAX_DETAIL_CACHE_ENTRIES) {
    const oldestKey = detailCache.keys().next().value;
    if (oldestKey === undefined) break;
    detailCache.delete(oldestKey);
  }
  detailCache.set(key, {
    value: data,
    expiresAt: Date.now() + CLIENT_CACHE_TTL_MS,
  });
}

export function clearProtoDocsClientCache(): void {
  treeCache.clear();
  detailCache.clear();
}

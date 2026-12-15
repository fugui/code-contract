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

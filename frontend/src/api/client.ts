import { AUTH_TOKEN_KEY, createApiClient, type ApiFetchOptions } from '@code/common';
import { MODULE_BASE_PATH } from '../constants';
import { scopeRequest } from '../context/poolStore';
import { getActiveProductId } from '../context/productStore';

/**
 * 动态识别当前运行环境：
 * - 当嵌入在 CodeBench 宿主内运行时（window.__POWERED_BY_PORTAL__ === true），请求走 /<module_key>/api，由宿主网关反代并剥离前缀；
 * - 当本地独立调试运行时，直接请求 /api。
 */
export const getBaseUrl = (): string => {
  if (typeof window !== 'undefined' && Boolean(window.__POWERED_BY_PORTAL__)) {
    return `${MODULE_BASE_PATH}/api`;
  }
  return '/api';
};

const client = createApiClient(getBaseUrl, AUTH_TOKEN_KEY);

export class ApiRequestError extends Error {
  readonly status: number;
  readonly data: unknown;

  constructor(message: string, status: number, data: unknown) {
    super(message);
    this.name = 'ApiRequestError';
    this.status = status;
    this.data = data;
  }
}

export function buildProductHeaders(incoming?: HeadersInit): Record<string, string> {
  const headers: Record<string, string> = {};
  if (incoming) {
    new Headers(incoming).forEach((val, key) => {
      headers[key] = val;
    });
  }
  const hasExplicitProduct = Object.keys(headers).some(
    (k) => k.toLowerCase() === 'x-product-id'
  );
  if (!hasExplicitProduct) {
    const productId = getActiveProductId();
    if (productId && productId > 0) {
      headers['X-Product-Id'] = String(productId);
    }
  }
  return headers;
}

/**
 * 类型安全的模块内部 API 请求封装（自动注入 X-Product-Id 产品域上下文请求头）
 */
export async function apiRequest<T>(endpoint: string, options: ApiFetchOptions = {}): Promise<T> {
  const scoped = scopeRequest(endpoint, options);
  const result = await client.apiFetch(scoped.endpoint, {
    ...scoped.options,
    headers: buildProductHeaders(scoped.options.headers),
  });
  scoped.scope?.throwIfAborted();
  return result as T;
}

/**
 * 保留非 2xx 结构化响应体 (如 422 IDENTITY_AMBIGUOUS / LOW_CONFIDENCE_CONFIRM_REQUIRED) 的请求封装
 */
export async function apiRequestWithErrorPayload<T>(
  endpoint: string,
  options: RequestInit = {}
): Promise<T> {
  const scoped = scopeRequest(endpoint, options);
  options = scoped.options;
  endpoint = scoped.endpoint;
  const token = typeof localStorage !== 'undefined' ? localStorage.getItem(AUTH_TOKEN_KEY) : null;
  const headers: Record<string, string> = {
    'Content-Type': 'application/json',
    ...buildProductHeaders(options.headers),
    ...(token ? { Authorization: `Bearer ${token}` } : {}),
  };
  const url = endpoint.startsWith('http') ? endpoint : `${getBaseUrl()}${endpoint}`;
  const res = await fetch(url, { ...options, headers });
  scoped.scope?.throwIfAborted();
  if (res.status === 204) {
    return undefined as T;
  }
  const data = (await res.json().catch(() => ({}))) as Record<string, unknown>;
  scoped.scope?.throwIfAborted();
  if (!res.ok) {
    const errMsg = typeof data.error === 'string' ? data.error : `请求失败 (${res.status})`;
    throw new ApiRequestError(errMsg, res.status, data);
  }
  return data as T;
}

/**
 * 跨模块调用 CodeBench 宿主公共底座 API（如 /api/departments、/api/repos 等）
 * 通过携带 'X-Portal-Request: true' 请求头，告知 fetchInterceptor 不要添加子应用前缀
 */
export async function portalApiRequest<T>(portalEndpoint: string, options: RequestInit = {}): Promise<T> {
  const token = localStorage.getItem(AUTH_TOKEN_KEY);
  const headers: Record<string, string> = {
    'X-Portal-Request': 'true',
    ...(token ? { Authorization: `Bearer ${token}` } : {}),
  };

  if (options.headers) {
    const incoming = new Headers(options.headers);
    incoming.forEach((val, key) => {
      headers[key] = val;
    });
  }

  const res = await fetch(portalEndpoint, {
    ...options,
    headers,
  });

  if (res.status === 204) {
    return undefined as T;
  }

  const data = (await res.json().catch(() => ({}))) as Record<string, unknown>;
  if (!res.ok) {
    const errMsg = typeof data.error === 'string' ? data.error : '调用门户接口失败';
    throw new Error(errMsg);
  }
  return data as T;
}

import { useCallback } from 'react';
import {
  useLocation,
  useNavigate,
  useSearchParams,
  type NavigateFunction,
  type NavigateOptions,
  type To,
} from 'react-router-dom';
import { parseValidProductId } from '../context/productStore';
import { currentPool, isContractPage, type PoolKey } from '../context/poolStore';
import { MODULE_BASE_PATH } from '../constants';
import { useModuleUser } from '../context/ModuleUserContext';

const EXTERNAL_SCHEME_RE = /^(?:https?:|mailto:|tel:|\/\/)/i;

/**
 * 解析模块内部跳转路径（幂等且双模自洽）：
 * - 外链（http/https/mailto/tel///）与纯页内锚点（#...）原样返回；
 * - 嵌入宿主门户（isEmbedded=true）时，确保拼接 MODULE_BASE_PATH（如 /contract/call-chains），且对已携带前缀的路径幂等去重；
 * - 独立开发调试模式下，若误传 /contract/... 前缀则剥离为模块内相对根路径（如 /call-chains）。
 */
export function resolveModulePath(path: string, isEmbedded: boolean): string {
  const trimmed = (path || '').trim();
  if (!trimmed) {
    return '';
  }
  if (EXTERNAL_SCHEME_RE.test(trimmed) || trimmed.startsWith('#')) {
    return trimmed;
  }

  const normalized = trimmed.startsWith('/') ? trimmed : `/${trimmed}`;
  const hasPrefix =
    normalized === MODULE_BASE_PATH ||
    normalized.startsWith(`${MODULE_BASE_PATH}/`) ||
    normalized.startsWith(`${MODULE_BASE_PATH}?`) ||
    normalized.startsWith(`${MODULE_BASE_PATH}#`);

  if (isEmbedded) {
    return hasPrefix ? normalized : `${MODULE_BASE_PATH}${normalized}`;
  }

  if (normalized === MODULE_BASE_PATH) {
    return '/';
  }
  if (normalized.startsWith(`${MODULE_BASE_PATH}/`)) {
    return normalized.slice(MODULE_BASE_PATH.length) || '/';
  }
  if (
    normalized.startsWith(`${MODULE_BASE_PATH}?`) ||
    normalized.startsWith(`${MODULE_BASE_PATH}#`)
  ) {
    return `/${normalized.slice(MODULE_BASE_PATH.length)}`;
  }
  return normalized;
}

/** 解析 React Router `To`（字符串或 Partial<Path> 对象），自动适配嵌入/独立模式 */
function contractLink(path: string, pool: PoolKey | null = currentPool()) {
  if (!pool || !path.startsWith('/') || EXTERNAL_SCHEME_RE.test(path)) return path;
  const url = new URL(path, 'https://contract.invalid');
  if (!isContractPage(url.pathname)) return path;
  if (url.searchParams.has('product_id') && url.searchParams.get('product_id') !== String(pool.productId)) return path;
  url.searchParams.set('product_id', String(pool.productId));
  if (!url.searchParams.has('version_id')) url.searchParams.set('version_id', String(pool.versionId));
  return url.pathname + url.search + url.hash;
}

// 路由自动补齐产品和版本时保留源码行号。显式切换到其他资源时清除旧锚点。
export function useScopeParams() {
  const [params] = useSearchParams();
  const { hash } = useLocation();
  const navigate = useNavigate();
  const set = useCallback((next: URLSearchParams, options?: NavigateOptions) => {
    const changed = ['product_id', 'version_id'].some((key) => params.has(key) && params.get(key) !== next.get(key));
    void navigate({ search: '?' + next.toString(), hash: changed ? '' : hash }, options);
  }, [hash, navigate, params]);
  return [params, set] as const;
}

// 外层导航渲染早于 PoolBoundary 的布局效果，直接使用本次渲染的 URL。
export function standaloneLink(path: string, search: string) {
  const params = new URLSearchParams(search);
  const productId = parseValidProductId(params.get('product_id'));
  const versionId = parseValidProductId(params.get('version_id'));
  return contractLink(path, productId && versionId ? { productId, versionId } : null);
}

export function resolveModuleTo(to: To, isEmbedded: boolean): To {
  if (typeof to === 'string') {
    return contractLink(resolveModulePath(to, isEmbedded));
  }
  if (to && typeof to === 'object' && to.pathname !== undefined) {
    const pathname = resolveModulePath(to.pathname, isEmbedded);
    const scoped = contractLink(pathname + (to.search || ''));
    if (scoped.includes('?')) return { ...to, pathname, search: scoped.slice(scoped.indexOf('?')) };
    return { ...to, pathname };
  }
  return to;
}

/** 返回绑定当前运行模式的模块内路径解析函数，适用于需显式生成 URL 字符串的场景 */
export function useModulePath(): (path: string) => string {
  const { isEmbedded } = useModuleUser();
  return useCallback((path: string) => contractLink(resolveModulePath(path, isEmbedded)), [isEmbedded]);
}

/** 模块级统一导航 Hook：自动为模块内路由补全或剥离 /<module_key> 前缀 */
export function useModuleNavigate(): NavigateFunction {
  const navigate = useNavigate();
  const { isEmbedded } = useModuleUser();

  const moduleNavigate = useCallback(
    (to: To | number, options?: NavigateOptions) => {
      if (typeof to === 'number') {
        navigate(to);
        return;
      }
      navigate(resolveModuleTo(to, isEmbedded), options);
    },
    [navigate, isEmbedded]
  );

  return moduleNavigate as NavigateFunction;
}

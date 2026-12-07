import { useCallback } from 'react';
import {
  useNavigate,
  type NavigateFunction,
  type NavigateOptions,
  type To,
} from 'react-router-dom';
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
export function resolveModuleTo(to: To, isEmbedded: boolean): To {
  if (typeof to === 'string') {
    return resolveModulePath(to, isEmbedded);
  }
  if (to && typeof to === 'object' && to.pathname !== undefined) {
    return {
      ...to,
      pathname: resolveModulePath(to.pathname, isEmbedded),
    };
  }
  return to;
}

/** 返回绑定当前运行模式的模块内路径解析函数，适用于需显式生成 URL 字符串的场景 */
export function useModulePath(): (path: string) => string {
  const { isEmbedded } = useModuleUser();
  return useCallback((path: string) => resolveModulePath(path, isEmbedded), [isEmbedded]);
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

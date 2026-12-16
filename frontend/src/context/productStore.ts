/**
 * 当前激活产品域 ID 的模块级同步存储，供 api/client.ts、api/sse.ts 等非 React 模块零循环依赖读取。
 * 同时持久化至 localStorage['contract_active_product_id']，支持跨标签/刷新记忆。
 */
export const ACTIVE_PRODUCT_STORAGE_KEY = 'contract_active_product_id';

type ProductChangeListener = (productId: number | null) => void;

const listeners = new Set<ProductChangeListener>();
let memoryActiveProductId: number | null = null;

export function parseValidProductId(raw: unknown): number | null {
  if (raw === null || raw === undefined || raw === '') return null;
  const num = typeof raw === 'number' ? raw : Number(String(raw).trim());
  if (!Number.isInteger(num) || num <= 0) return null;
  return num;
}

export type ProductParamSyncAction =
  | { type: 'noop' }
  | { type: 'sync_state_from_url'; productId: number }
  | { type: 'sync_url_from_state'; productId: number };

export interface ProductParamSyncInput {
  initialized: boolean;
  prevActiveProductId: number | null;
  activeProductId: number | null;
  prevUrlProductId: number | null;
  urlProductId: number | null;
  pendingUrlProductId: number | null;
}

/**
 * 纯同步决策状态机：解决产品状态与 URL `product_id` 查询参数双向同步时的乒乓竞争。
 * - 状态主动变化优先将状态同步至 URL；
 * - 忽略自身 `setSearchParams` 尚未落地的延迟回声；
 * - 外部 URL 变化优先将 URL 同步至状态；URL 缺失时以当前有效状态回填。
 */
export function resolveProductParamSyncAction(
  input: ProductParamSyncInput
): ProductParamSyncAction {
  const {
    initialized,
    prevActiveProductId,
    activeProductId,
    prevUrlProductId,
    urlProductId,
    pendingUrlProductId,
  } = input;

  if (activeProductId === urlProductId) {
    return { type: 'noop' };
  }

  if (!initialized) {
    if (urlProductId !== null) {
      return { type: 'sync_state_from_url', productId: urlProductId };
    }
    if (activeProductId !== null) {
      return { type: 'sync_url_from_state', productId: activeProductId };
    }
    return { type: 'noop' };
  }

  const activeChanged = activeProductId !== prevActiveProductId;
  const urlChanged = urlProductId !== prevUrlProductId;

  if (activeChanged) {
    return activeProductId !== null
      ? { type: 'sync_url_from_state', productId: activeProductId }
      : { type: 'noop' };
  }

  if (urlChanged) {
    if (urlProductId !== null) {
      if (pendingUrlProductId !== null && urlProductId === pendingUrlProductId) {
        return activeProductId !== null
          ? { type: 'sync_url_from_state', productId: activeProductId }
          : { type: 'noop' };
      }
      return { type: 'sync_state_from_url', productId: urlProductId };
    }
    return activeProductId !== null
      ? { type: 'sync_url_from_state', productId: activeProductId }
      : { type: 'noop' };
  }

  if (urlProductId === null && activeProductId !== null) {
    return { type: 'sync_url_from_state', productId: activeProductId };
  }

  return { type: 'noop' };
}

export function getActiveProductId(): number | null {
  if (memoryActiveProductId !== null) {
    return memoryActiveProductId;
  }
  if (typeof localStorage !== 'undefined') {
    try {
      const stored = parseValidProductId(localStorage.getItem(ACTIVE_PRODUCT_STORAGE_KEY));
      if (stored !== null) {
        memoryActiveProductId = stored;
        return stored;
      }
    } catch {
      // ignore storage read errors in restricted contexts
    }
  }
  return null;
}

export function setActiveProductId(productId: number | null): void {
  const normalized = parseValidProductId(productId);
  const changed = memoryActiveProductId !== normalized;
  memoryActiveProductId = normalized;
  if (typeof localStorage !== 'undefined') {
    try {
      if (normalized !== null) {
        localStorage.setItem(ACTIVE_PRODUCT_STORAGE_KEY, String(normalized));
      } else {
        localStorage.removeItem(ACTIVE_PRODUCT_STORAGE_KEY);
      }
    } catch {
      // ignore storage write errors
    }
  }
  if (changed) {
    for (const listener of [...listeners]) {
      try {
        listener(normalized);
      } catch {
        // isolate listener error
      }
    }
  }
}

export function subscribeActiveProductId(listener: ProductChangeListener): () => void {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
}

export function __resetProductStoreForTests(): void {
  memoryActiveProductId = null;
  if (typeof localStorage !== 'undefined') {
    try {
      localStorage.removeItem(ACTIVE_PRODUCT_STORAGE_KEY);
    } catch {
      // ignore
    }
  }
}

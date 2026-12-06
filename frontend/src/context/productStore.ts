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

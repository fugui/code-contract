import React, {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
} from 'react';
import { useInRouterContext, useSearchParams } from 'react-router-dom';
import { AUTH_TOKEN_KEY } from '@code/common';
import * as archApi from '../api/arch';
import { resetProductSSEStreams } from '../api/sse';
import { clearProtoDocsClientCache } from '../pages/ProtoSchemaWorkbenchPage/docClientCache';
import type { ArchProductItem } from '../types';
import { useModuleUser } from './ModuleUserContext';
import {
  getActiveProductId,
  parseValidProductId,
  setActiveProductId,
} from './productStore';

export interface ProductContextValue {
  products: ArchProductItem[];
  activeProductId: number | null;
  activeProduct: ArchProductItem | null;
  productRevision: number;
  loading: boolean;
  error: string | null;
  singleProductMode: boolean;
  autoSelectSingleProduct: boolean;
  selectProduct: (productId: number) => void;
  reloadProducts: () => Promise<void>;
}

const ProductContext = createContext<ProductContextValue>({
  products: [],
  activeProductId: null,
  activeProduct: null,
  productRevision: 0,
  loading: false,
  error: null,
  singleProductMode: false,
  autoSelectSingleProduct: true,
  selectProduct: () => {},
  reloadProducts: async () => {},
});

const RouterProductParamSync: React.FC<{
  activeProductId: number | null;
  onUrlProductDetected: (productId: number) => void;
}> = ({ activeProductId, onUrlProductDetected }) => {
  const [searchParams, setSearchParams] = useSearchParams();
  const urlPid = parseValidProductId(searchParams.get('product_id'));

  useEffect(() => {
    if (urlPid !== null && urlPid !== activeProductId) {
      onUrlProductDetected(urlPid);
    }
  }, [urlPid, activeProductId, onUrlProductDetected]);

  useEffect(() => {
    if (activeProductId === null) return;
    const current = parseValidProductId(searchParams.get('product_id'));
    if (current === activeProductId) return;
    setSearchParams(
      (prev) => {
        const next = new URLSearchParams(prev);
        next.set('product_id', String(activeProductId));
        return next;
      },
      { replace: true }
    );
  }, [activeProductId, searchParams, setSearchParams]);

  return null;
};

export interface ProductProviderProps {
  children: React.ReactNode;
  initialProducts?: ArchProductItem[];
  initialActiveProductId?: number | null;
  initialAutoSelectSingleProduct?: boolean;
}

export const ProductProvider: React.FC<ProductProviderProps> = ({
  children,
  initialProducts,
  initialActiveProductId,
  initialAutoSelectSingleProduct = true,
}) => {
  const inRouter = useInRouterContext();
  const { user, loadingUser } = useModuleUser();

  const [products, setProducts] = useState<ArchProductItem[]>(initialProducts ?? []);
  const [autoSelectSingle, setAutoSelectSingle] = useState<boolean>(initialAutoSelectSingleProduct);
  const [activeProductIdState, setActiveProductIdState] = useState<number | null>(() => {
    if (initialActiveProductId !== undefined) {
      setActiveProductId(initialActiveProductId);
      return initialActiveProductId;
    }
    if (typeof window !== 'undefined') {
      const fromUrl = parseValidProductId(new URLSearchParams(window.location.search).get('product_id'));
      if (fromUrl !== null) {
        setActiveProductId(fromUrl);
        return fromUrl;
      }
    }
    return getActiveProductId();
  });
  const [productRevision, setProductRevision] = useState<number>(0);
  const [loading, setLoading] = useState<boolean>(false);
  const [error, setError] = useState<string | null>(null);

  const activeIdRef = useRef<number | null>(activeProductIdState);
  activeIdRef.current = activeProductIdState;

  const applySelection = useCallback((nextId: number | null, bumpRevision = true) => {
    const normalized = parseValidProductId(nextId);
    const prevId = activeIdRef.current;
    setActiveProductId(normalized);
    setActiveProductIdState(normalized);
    if (bumpRevision && prevId !== null && normalized !== null && prevId !== normalized) {
      archApi.clearTopologyGraphCache();
      clearProtoDocsClientCache();
      resetProductSSEStreams();
      setProductRevision((r) => r + 1);
    }
  }, []);

  const selectProduct = useCallback(
    (productId: number) => {
      const valid = parseValidProductId(productId);
      if (valid === null) return;
      applySelection(valid, true);
    },
    [applySelection]
  );

  const reloadProducts = useCallback(async () => {
    const hasToken =
      typeof localStorage !== 'undefined' ? Boolean(localStorage.getItem(AUTH_TOKEN_KEY)) : false;
    if (!user && !hasToken && initialProducts === undefined) {
      return;
    }
    setLoading(true);
    setError(null);
    try {
      const res = await archApi.listArchProducts();
      const items = res.items ?? [];
      const allowAutoSingle = res.auto_select_single_product !== false;
      setProducts(items);
      setAutoSelectSingle(allowAutoSingle);

      if (items.length === 0) {
        return;
      }

      const urlPid =
        typeof window !== 'undefined'
          ? parseValidProductId(new URLSearchParams(window.location.search).get('product_id'))
          : null;
      const storedPid = getActiveProductId();
      const candidatePid = urlPid ?? activeIdRef.current ?? storedPid;
      const matched = candidatePid !== null && items.some((item) => item.id === candidatePid);

      if (matched && candidatePid !== null) {
        if (activeIdRef.current !== candidatePid) {
          applySelection(candidatePid, true);
        }
        return;
      }

      if (items.length === 1 && allowAutoSingle) {
        applySelection(items[0].id, true);
        return;
      }

      applySelection(items[0].id, true);
    } catch (err) {
      setError(err instanceof Error ? err.message : '加载产品域列表失败');
    } finally {
      setLoading(false);
    }
  }, [user, initialProducts, applySelection]);

  useEffect(() => {
    if (initialProducts !== undefined) {
      if (activeIdRef.current === null && initialProducts.length > 0) {
        applySelection(initialProducts[0].id, false);
      }
      return;
    }
    if (loadingUser) return;
    void reloadProducts();
  }, [initialProducts, loadingUser, user?.id, reloadProducts, applySelection]);

  const handleUrlProductDetected = useCallback(
    (urlPid: number) => {
      if (products.length > 0 && !products.some((p) => p.id === urlPid)) {
        return;
      }
      if (urlPid !== activeIdRef.current) {
        applySelection(urlPid, true);
      }
    },
    [products, applySelection]
  );

  const activeProduct = useMemo(
    () => products.find((p) => p.id === activeProductIdState) ?? null,
    [products, activeProductIdState]
  );

  const singleProductMode = useMemo(
    () => products.length === 1 && autoSelectSingle,
    [products.length, autoSelectSingle]
  );

  const value = useMemo<ProductContextValue>(
    () => ({
      products,
      activeProductId: activeProductIdState,
      activeProduct,
      productRevision,
      loading,
      error,
      singleProductMode,
      autoSelectSingleProduct: autoSelectSingle,
      selectProduct,
      reloadProducts,
    }),
    [
      products,
      activeProductIdState,
      activeProduct,
      productRevision,
      loading,
      error,
      singleProductMode,
      autoSelectSingle,
      selectProduct,
      reloadProducts,
    ]
  );

  return (
    <ProductContext.Provider value={value}>
      {inRouter && (
        <RouterProductParamSync
          activeProductId={activeProductIdState}
          onUrlProductDetected={handleUrlProductDetected}
        />
      )}
      {children}
    </ProductContext.Provider>
  );
};

export function useProductContext(): ProductContextValue {
  return useContext(ProductContext);
}

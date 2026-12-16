import React, {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
} from 'react';
import { useScopeParams } from '../hooks/useModulePath';
import { useInRouterContext, useLocation } from 'react-router-dom';
import { AUTH_TOKEN_KEY } from '@code/common';
import { activatePool } from './poolStore';
import { productParams } from './versionScope';
import * as archApi from '../api/arch';
import { resetProductSSEStreams } from '../api/sse';
import { clearProtoDocsClientCache } from '../pages/ProtoSchemaWorkbenchPage/docClientCache';
import type { ArchProductItem } from '../types';
import { useModuleUser } from './ModuleUserContext';
import {
  getActiveProductId,
  parseValidProductId,
  resolveProductParamSyncAction,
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
  onUrlProductDetected: (productId: number) => boolean;
}> = ({ activeProductId, onUrlProductDetected }) => {
  const [searchParams, setSearchParams] = useScopeParams();
  const { pathname, key: locationKey } = useLocation();
  const urlPid = parseValidProductId(searchParams.get('product_id'));

  const initializedRef = useRef(false);
  const prevActiveIdRef = useRef<number | null>(activeProductId);
  const prevUrlPidRef = useRef<number | null>(urlPid);
  const pendingUrlPidRef = useRef<number | null>(null);

  useEffect(() => {
    const action = resolveProductParamSyncAction({
      initialized: initializedRef.current,
      prevActiveProductId: prevActiveIdRef.current,
      activeProductId,
      prevUrlProductId: prevUrlPidRef.current,
      urlProductId: urlPid,
      pendingUrlProductId: pendingUrlPidRef.current,
    });

    initializedRef.current = true;
    prevActiveIdRef.current = activeProductId;
    prevUrlPidRef.current = urlPid;
    if (urlPid === pendingUrlPidRef.current) {
      pendingUrlPidRef.current = null;
    }

    const writeUrlProductId = (targetId: number) => {
      pendingUrlPidRef.current = targetId;
      setSearchParams(productParams(searchParams, targetId), { replace: true });
    };

    if (action.type === 'sync_state_from_url') {
      const accepted = onUrlProductDetected(action.productId);
      if (!accepted && activeProductId !== null) {
        writeUrlProductId(activeProductId);
      }
      return;
    }

    if (action.type === 'sync_url_from_state') {
      writeUrlProductId(action.productId);
    }
  }, [pathname, locationKey, activeProductId, urlPid, onUrlProductDetected, searchParams, setSearchParams]);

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
    if (prevId === normalized) {
      return;
    }
    activeIdRef.current = normalized;
    setActiveProductIdState(normalized);
    if (bumpRevision && prevId !== null && normalized !== null) {
      archApi.clearTopologyGraphCache();
      clearProtoDocsClientCache();
      activatePool(null);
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
    (urlPid: number): boolean => {
      if (products.length > 0 && !products.some((p) => p.id === urlPid)) {
        return false;
      }
      if (urlPid !== activeIdRef.current) {
        applySelection(urlPid, true);
      }
      return true;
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

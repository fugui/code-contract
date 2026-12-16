import { Fragment, useEffect, useLayoutEffect, useState, type ReactNode } from 'react';
import { useLocation } from 'react-router-dom';
import { useProductContext } from '../context/ProductContext';
import { activatePool, isContractPage } from '../context/poolStore';
import { subscribeServerEvents } from '../api/sse';
import { clearProtoDocsClientCache } from '../pages/ProtoSchemaWorkbenchPage/docClientCache';
import { parseValidProductId } from '../context/productStore';

const usePoolEffect = typeof window === 'undefined' ? useEffect : useLayoutEffect;

// 等待产品选择器和版本选择器补全 URL，再挂载查询页面。切换时销毁旧页面的抽屉和定时器。
export function PoolBoundary({ children }: { children: ReactNode }) {
  const { activeProductId } = useProductContext();
  const { pathname, search } = useLocation();
  const params = new URLSearchParams(search);
  const versionId = parseValidProductId(params.get('version_id'));
  const productId = parseValidProductId(params.get('product_id'));
  const scoped = isContractPage(pathname);
  const key = scoped && productId && activeProductId === productId && versionId ? productId + '/' + versionId : '';
  const [mounted, setMounted] = useState('');

  usePoolEffect(() => {
    activatePool(key && productId && versionId ? { productId, versionId } : null);
    setMounted(key);
    return () => activatePool(null);
  }, [key, productId, versionId]);

  const [revision, setRevision] = useState(0);
  useEffect(() => {
    if (!key || mounted !== key) return;
    return subscribeServerEvents({
      onMessage: ({ event, data }) => {
        if (event === 'proto_publish.progress' && (data as { status: string }).status === 'COMPLETED') {
          clearProtoDocsClientCache();
          if (/\/proto-(?:catalog|docs|sources)$/.test(pathname)) setRevision((value) => value + 1);
        }
      },
    });
  }, [key, mounted, pathname]);

  // 静态渲染不执行查询效果，仍提供页面骨架及深链内容。
  if (!scoped || typeof window === 'undefined') return children;
  if (!key || key !== mounted) return <div role="status" className="code-page-state">正在定位契约版本…</div>;
  return <Fragment key={key + '/' + revision}>{children}</Fragment>;
}

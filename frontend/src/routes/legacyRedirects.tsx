import React from 'react';
import { Navigate, useLocation } from 'react-router-dom';
import { resolveModulePath } from '../hooks/useModulePath';
import { PoolBoundary } from '../components/PoolBoundary';
import ArchitectureWorkbenchPage from '../pages/ArchitectureWorkbenchPage/ArchitectureWorkbenchPage';
import { ProtoDocsWorkbenchPage } from '../pages/ProtoSchemaWorkbenchPage';

// 服务端只输出重定向目标，浏览器接管后再替换历史记录。
export function RouteRedirect({ target }: { target: string }) {
  return (
    <>
      <div hidden data-testid="legacy-redirect" data-target={target} />
      {typeof window !== 'undefined' && <Navigate to={target} replace />}
    </>
  );
}

/**
 * 历史路由无损重定向组件：完整保留所有 Query 参数，平滑跳转至新路由
 */
export const LegacyRouteRedirect: React.FC<{ to: string }> = ({ to }) => {
  const location = useLocation();
  const search = location.search || '';
  const target = `${to}${search}`;
  return <RouteRedirect target={target} />;
};

/**
 * /architecture 路由包装器：
 * 当携带 ?tab=topology|physical|verify 时无损重定向至 /topology，
 * 其中 tab=physical 自动映射为 view=PHYSICAL，tab=topology 映射为 view=LOGICAL；
 * 若未携带上述 tab 参数，则渲染瘦身后的纯逻辑架构元素工作台。
 */
export const ArchitectureRouteWrapper: React.FC<{ isEmbedded?: boolean }> = ({ isEmbedded }) => {
  const location = useLocation();
  const searchParams = new URLSearchParams(location.search);
  const tab = searchParams.get('tab');
  if (searchParams.get('tree') === 'inbox') {
    searchParams.delete('tree');
    searchParams.set('catalog_view', 'inbox');
    return (
      <RouteRedirect
        target={resolveModulePath(`/proto-catalog?${searchParams}${location.hash}`, Boolean(isEmbedded))}
      />
    );
  }
  if (searchParams.get('tree') === 'event_bindings') {
    searchParams.delete('tree');
    const qs = searchParams.toString();
    return (
      <RouteRedirect
        target={`${resolveModulePath(`/event-contracts${qs ? `?${qs}` : ''}`, Boolean(isEmbedded))}${location.hash || ''}`}
      />
    );
  }
  if (tab === 'topology' || tab === 'physical' || tab === 'verify') {
    const nextParams = new URLSearchParams(location.search);
    nextParams.delete('tab');
    if (tab === 'physical') {
      nextParams.set('view', 'PHYSICAL');
    } else if (tab === 'topology') {
      nextParams.set('view', 'LOGICAL');
    }
    const qs = nextParams.toString();
    const target = resolveModulePath(`/topology${qs ? `?${qs}` : ''}`, Boolean(isEmbedded));
    return <RouteRedirect target={target} />;
  }
  return <ArchitectureWorkbenchPage />;
};

const GOV_TAB_REDIRECT_MAP: Record<string, string> = {
  'mr-gates': 'mr-gates',
  lint: 'rules',
  'lint-governance': 'rules',
  'lint-rules': 'rules',
  'lint-vocab': 'vocab',
  'lint-report': 'report',
};

/**
 * /proto-docs 路由包装器：
 * 将历史上指向契约目录/五态雷达的查询参数（docs_view=catalog|catalog-ops|unified-catalog、tab=catalog、
 * 或携带 state / claimed_status=UNCLAIMED）无损重定向至 /proto-catalog；其余渲染「契约中心」三视图。
 */
export const ProtoDocsRouteWrapper: React.FC<{ isEmbedded?: boolean }> = ({ isEmbedded }) => {
  const location = useLocation();
  const searchParams = new URLSearchParams(location.search);
  const docsView = searchParams.get('docs_view');
  const view = searchParams.get('view');
  const tab = searchParams.get('tab');
  const state = searchParams.get('state');
  const claimedStatus = searchParams.get('claimed_status');

  const isLegacyCatalog =
    docsView === 'catalog' ||
    docsView === 'catalog-ops' ||
    docsView === 'unified-catalog' ||
    view === 'catalog' ||
    view === 'catalog-ops' ||
    view === 'unified-catalog' ||
    tab === 'catalog' ||
    (!['reference', 'sources', 'graph'].includes(docsView || '') &&
      !['reference', 'sources', 'graph'].includes(view || '') &&
      (claimedStatus === 'UNCLAIMED' || Boolean(state)));

  if (isLegacyCatalog) {
    const nextParams = new URLSearchParams(location.search);
    nextParams.delete('docs_view');
    nextParams.delete('view');
    nextParams.delete('tab');
    const qs = nextParams.toString();
    const target = `${resolveModulePath(`/proto-catalog${qs ? `?${qs}` : ''}`, Boolean(isEmbedded))}${location.hash || ''}`;
    return <RouteRedirect target={target} />;
  }
  return (
    <PoolBoundary>
      <ProtoDocsWorkbenchPage />
    </PoolBoundary>
  );
};

/**
 * /proto-sources 路由包装器：
 * ?view=governance 无损重定向至 /proto-pipeline；
 * 其余请求全部无损收敛至契约中心「契约源码」视图 (/proto-docs?docs_view=sources)，完整保留 file_id / repo_id / #L<n>。
 */
export const ProtoSourcesRouteWrapper: React.FC<{ isEmbedded?: boolean }> = ({ isEmbedded }) => {
  const location = useLocation();
  const searchParams = new URLSearchParams(location.search);
  const nextParams = new URLSearchParams(location.search);
  const hash = location.hash || '';

  if (searchParams.get('view') === 'governance') {
    nextParams.delete('view');
    const qs = nextParams.toString();
    const target = `${resolveModulePath(`/proto-pipeline${qs ? `?${qs}` : ''}`, Boolean(isEmbedded))}${hash}`;
    return <RouteRedirect target={target} />;
  }

  nextParams.delete('view');
  nextParams.delete('tab');
  nextParams.set('docs_view', 'sources');
  const qs = nextParams.toString();
  const target = `${resolveModulePath(`/proto-docs${qs ? `?${qs}` : ''}`, Boolean(isEmbedded))}${hash}`;
  return <RouteRedirect target={target} />;
};

/**
 * /schemas 路由包装器：
 * 全量无损重定向历史上散落在通知中心、拓扑详情、Markdown 链接及大盘中的 /schemas* 深链至新信息架构，
 * 自动带参并保留 #L<n> hash；默认或 ?tab=assets 统一映射至 /proto-pipeline?stage=publish。
 */
export const SchemasRouteWrapper: React.FC<{ isEmbedded?: boolean }> = ({ isEmbedded }) => {
  const location = useLocation();
  const searchParams = new URLSearchParams(location.search);
  const tab = searchParams.get('tab');
  const nextParams = new URLSearchParams(location.search);
  const hash = location.hash || '';

  let baseRedirectPath = '/proto-pipeline';
  if (tab === 'docs') {
    nextParams.delete('tab');
    if (!nextParams.get('docs_view')) {
      nextParams.set('docs_view', 'reference');
    }
    baseRedirectPath = '/proto-docs';
  } else if (tab === 'sources') {
    nextParams.delete('tab');
    nextParams.set('docs_view', 'sources');
    baseRedirectPath = '/proto-docs';
  } else if (tab === 'graph') {
    nextParams.delete('tab');
    nextParams.set('docs_view', 'graph');
    baseRedirectPath = '/proto-docs';
  } else if (tab === 'catalog' || tab === 'catalog-ops' || tab === 'unified-catalog') {
    nextParams.delete('tab');
    baseRedirectPath = '/proto-catalog';
  } else if (tab && GOV_TAB_REDIRECT_MAP[tab]) {
    nextParams.delete('tab');
    nextParams.set('gov_tab', GOV_TAB_REDIRECT_MAP[tab]);
    baseRedirectPath = '/proto-governance';
  } else {
    if (tab === 'assets') {
      nextParams.delete('tab');
    }
    if (!nextParams.get('stage')) {
      nextParams.set('stage', 'publish');
    }
  }

  const qs = nextParams.toString();
  const target = `${resolveModulePath(`${baseRedirectPath}${qs ? `?${qs}` : ''}`, Boolean(isEmbedded))}${hash}`;
  return <RouteRedirect target={target} />;
};

import React, { useCallback, useEffect, useMemo, useState } from 'react';
import { BrowserRouter, Link, Navigate, Route, Routes, useLocation } from 'react-router-dom';
import {
  LayoutDashboard,
  Radio,
  Bug,
  RotateCcw,
  Network,
  Layers,
  FileCode,
  Server,
  Settings,
  LogOut,
  Moon,
  Sun,
  Sparkles,
  BookOpen,
  Code2,
  ShieldCheck,
  Compass,
  ListChecks,
  Wrench,
  Zap,
} from 'lucide-react';
import {
  AUTH_TOKEN_KEY,
  ConfirmProvider,
  ErrorBoundary,
  ToastProvider,
  UnifiedLogin,
  setupFetchInterceptor,
  useTheme,
} from '@code/common';
import './index.css';
import { apiRequest } from './api/client';
import {
  MODULE_BASE_PATH,
  MODULE_DESC,
  MODULE_KEY,
  MODULE_SUBTITLE,
  MODULE_TITLE,
} from './constants';
import { ModuleUserProvider, useModuleUser } from './context/ModuleUserContext';
import { ProductProvider, useProductContext } from './context/ProductContext';
import { resolveModulePath, standaloneLink } from './hooks/useModulePath';
import { NotificationBell } from './components/NotificationBell';
import { ProductSwitcher } from './components/ProductSwitcher';
import { PoolBoundary } from './components/PoolBoundary';
import { VersionSwitcher } from './components/VersionSwitcher';
import { WorkspaceUtilityHeader } from './components/WorkspaceUtilityHeader';
import { contractMenuConfig } from './menu';
import DashboardWorkbenchPage from './pages/DashboardWorkbenchPage';
import RecordingWorkbenchPage from './pages/RecordingWorkbenchPage';
import CallChainWorkbenchPage from './pages/CallChainWorkbenchPage';
import ReplayWorkbenchPage from './pages/ReplayWorkbenchPage';
import TopologyWorkbenchPage from './pages/TopologyWorkbenchPage';
import ArchitectureWorkbenchPage from './pages/ArchitectureWorkbenchPage/ArchitectureWorkbenchPage';
import {
  ProtoDocsWorkbenchPage,
  ProtoCatalogWorkbenchPage,
  ProtoGovernanceWorkbenchPage,
} from './pages/ProtoSchemaWorkbenchPage';
import ProtoPipelineWorkbenchPage from './pages/ProtoPipelineWorkbenchPage';
import AgentManagementPage from './pages/AgentManagementPage';
import AdminSettingsPage from './pages/AdminSettingsPage';
import { GoldenSuitesWorkbenchPage } from './pages/GoldenSuitesWorkbenchPage';
import CIGatesWorkbenchPage from './pages/CIGatesWorkbenchPage';
import ProtoRemediationWorkbenchPage from './pages/ProtoRemediationWorkbenchPage';
import DiscoveryWorkbenchPage from './pages/DiscoveryWorkbenchPage';
import EventContractsWorkbenchPage from './pages/EventContractsWorkbenchPage';
import type { CurrentUserProfile } from './types';

// 安装全局 fetch 拦截器：在微前端嵌入模式下自动将 /api/* 重写为 /<MODULE_KEY>/api/* 并注入 Bearer Token
if (typeof window !== 'undefined') {
  setupFetchInterceptor({ appPrefix: MODULE_BASE_PATH });
}

export interface AppProps {
  /** CodeBench 宿主动态挂载时会自动注入 isEmbedded={true} */
  isEmbedded?: boolean;
}

// 服务端只输出重定向目标，浏览器接管后再替换历史记录。
function RouteRedirect({ target }: { target: string }) {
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
    return <RouteRedirect target={resolveModulePath(`/proto-catalog?${searchParams}${location.hash}`, Boolean(isEmbedded))} />;
  }
  if (searchParams.get('tree') === 'event_bindings') {
    searchParams.delete('tree');
    const qs = searchParams.toString();
    return <RouteRedirect target={`${resolveModulePath(`/event-contracts${qs ? `?${qs}` : ''}`, Boolean(isEmbedded))}${location.hash || ''}`} />;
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
  return <PoolBoundary><ProtoDocsWorkbenchPage /></PoolBoundary>;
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

const renderNavIcon = (path: string) => {
  switch (path) {
    case '/dashboard':
      return <LayoutDashboard size={16} />;
    case '/record':
      return <Radio size={16} />;
    case '/call-chains':
      return <Bug size={16} />;
    case '/replay':
      return <RotateCcw size={16} />;
    case '/topology':
      return <Network size={16} />;
    case '/discovery':
      return <Compass size={16} />;
    case '/architecture':
      return <Layers size={16} />;
    case '/proto-docs':
      return <BookOpen size={16} />;
    case '/proto-catalog':
      return <ListChecks size={16} />;
    case '/proto-sources':
      return <Code2 size={16} />;
    case '/proto-pipeline':
      return <FileCode size={16} />;
    case '/event-contracts':
      return <Zap size={16} />;
    case '/proto-governance':
      return <ShieldCheck size={16} />;
    case '/proto-remediation':
      return <Wrench size={16} />;
    case '/ci-gates':
      return <ShieldCheck size={16} />;
    case '/golden-suites':
      return <Sparkles size={16} />;
    case '/agents':
      return <Server size={16} />;
    case '/admin/settings':
      return <Settings size={16} />;
    default:
      return <Radio size={16} />;
  }
};

/**
 * 嵌入模式路由视图：无独立侧边栏与顶栏，同时兼容相对子路径与带模块前缀的完整路径
 */
export const EmbeddedRoutes: React.FC = () => {
  const defaultTarget = `${MODULE_BASE_PATH}/dashboard`;
  const { productRevision } = useProductContext();
  return (
    <div className="code-contract-embedded-shell">
      <WorkspaceUtilityHeader />
      <React.Fragment key={`prod-routes-${productRevision}`}>
      <Routes>
      <Route path="/" element={<LegacyRouteRedirect to={defaultTarget} />} />
      <Route path={MODULE_BASE_PATH} element={<LegacyRouteRedirect to={defaultTarget} />} />
      <Route path={`${MODULE_BASE_PATH}/`} element={<LegacyRouteRedirect to={defaultTarget} />} />

      {/* 工作台 */}
      <Route path="/dashboard" element={<DashboardWorkbenchPage />} />
      <Route path={`${MODULE_BASE_PATH}/dashboard`} element={<DashboardWorkbenchPage />} />

      {/* 历史旧路由无损兼容重定向 */}
      <Route path="/sessions" element={<LegacyRouteRedirect to={`${MODULE_BASE_PATH}/record`} />} />
      <Route path={`${MODULE_BASE_PATH}/sessions`} element={<LegacyRouteRedirect to={`${MODULE_BASE_PATH}/record`} />} />

      {/* 业务工作台路由 */}
      <Route path="/record" element={<RecordingWorkbenchPage />} />
      <Route path={`${MODULE_BASE_PATH}/record`} element={<RecordingWorkbenchPage />} />
      <Route path="/call-chains" element={<CallChainWorkbenchPage />} />
      <Route path={`${MODULE_BASE_PATH}/call-chains`} element={<CallChainWorkbenchPage />} />
      <Route path="/replay" element={<ReplayWorkbenchPage />} />
      <Route path={`${MODULE_BASE_PATH}/replay`} element={<ReplayWorkbenchPage />} />
      <Route path="/golden-suites" element={<GoldenSuitesWorkbenchPage />} />
      <Route path={`${MODULE_BASE_PATH}/golden-suites`} element={<GoldenSuitesWorkbenchPage />} />
      <Route path="/discovery" element={<DiscoveryWorkbenchPage />} />
      <Route path={`${MODULE_BASE_PATH}/discovery`} element={<DiscoveryWorkbenchPage />} />
      <Route path="/topology" element={<TopologyWorkbenchPage />} />
      <Route path={`${MODULE_BASE_PATH}/topology`} element={<TopologyWorkbenchPage />} />
      <Route path="/architecture" element={<ArchitectureRouteWrapper isEmbedded />} />
      <Route path={`${MODULE_BASE_PATH}/architecture`} element={<ArchitectureRouteWrapper isEmbedded />} />
      <Route path="/proto-docs" element={<ProtoDocsRouteWrapper isEmbedded />} />
      <Route path={`${MODULE_BASE_PATH}/proto-docs`} element={<ProtoDocsRouteWrapper isEmbedded />} />
      <Route path="/proto-catalog" element={<PoolBoundary><ProtoCatalogWorkbenchPage /></PoolBoundary>} />
      <Route path={`${MODULE_BASE_PATH}/proto-catalog`} element={<PoolBoundary><ProtoCatalogWorkbenchPage /></PoolBoundary>} />
      <Route path="/proto-sources" element={<ProtoSourcesRouteWrapper isEmbedded />} />
      <Route path={`${MODULE_BASE_PATH}/proto-sources`} element={<ProtoSourcesRouteWrapper isEmbedded />} />
      <Route path="/proto-pipeline" element={<PoolBoundary><ProtoPipelineWorkbenchPage /></PoolBoundary>} />
      <Route path={`${MODULE_BASE_PATH}/proto-pipeline`} element={<PoolBoundary><ProtoPipelineWorkbenchPage /></PoolBoundary>} />
      <Route path="/event-contracts" element={<EventContractsWorkbenchPage />} />
      <Route path={`${MODULE_BASE_PATH}/event-contracts`} element={<EventContractsWorkbenchPage />} />
      <Route path="/proto-governance" element={<PoolBoundary><ProtoGovernanceWorkbenchPage /></PoolBoundary>} />
      <Route path={`${MODULE_BASE_PATH}/proto-governance`} element={<PoolBoundary><ProtoGovernanceWorkbenchPage /></PoolBoundary>} />
      <Route path="/proto-remediation" element={<PoolBoundary><ProtoRemediationWorkbenchPage /></PoolBoundary>} />
      <Route path={`${MODULE_BASE_PATH}/proto-remediation`} element={<PoolBoundary><ProtoRemediationWorkbenchPage /></PoolBoundary>} />
      <Route path="/ci-gates" element={<CIGatesWorkbenchPage />} />
      <Route path={`${MODULE_BASE_PATH}/ci-gates`} element={<CIGatesWorkbenchPage />} />
      <Route path="/schemas" element={<SchemasRouteWrapper isEmbedded />} />
      <Route path={`${MODULE_BASE_PATH}/schemas`} element={<SchemasRouteWrapper isEmbedded />} />
      <Route path="/agents" element={<AgentManagementPage />} />
      <Route path={`${MODULE_BASE_PATH}/agents`} element={<AgentManagementPage />} />
      <Route path="/admin/settings" element={<AdminSettingsPage />} />
      <Route path={`${MODULE_BASE_PATH}/admin/settings`} element={<AdminSettingsPage />} />

      <Route path="*" element={<RouteRedirect target={defaultTarget} />} />
      </Routes>
      </React.Fragment>
    </div>
  );
};

/**
 * 独立调试模式布局外壳：自带简易导航、主题明暗切换器与本地登录守卫
 * 直接消费 contractMenuConfig 数据驱动渲染，消除双处硬编码漂移
 */
export const StandaloneShell: React.FC<{ onLogout: () => void }> = ({ onLogout }) => {
  const location = useLocation();
  const { theme, toggleTheme } = useTheme('light');
  const { user, loadingUser, reloadUser } = useModuleUser();
  const { productRevision } = useProductContext();

  if (loadingUser) {
    return <div className="code-tpl-loading-screen">正在校验登录会话状态...</div>;
  }

  if (!user) {
    return (
      <UnifiedLogin
        systemName={`${MODULE_TITLE} (${MODULE_KEY})`}
        systemSubtitle={MODULE_SUBTITLE}
        systemDesc={MODULE_DESC}
        onLoginSuccess={() => {
          void reloadUser();
        }}
      />
    );
  }

  const pathname = location.pathname;
  const isAdmin = Boolean(user.is_module_admin || user.is_super_admin);

  const currentMenuItem = contractMenuConfig.groups
    .flatMap((g) => g.items)
    .find((item) => pathname === item.path || (item.path !== '/' && pathname.startsWith(item.path)));

  return (
    <div className="code-tpl-standalone-shell">
      <aside className="code-tpl-sidebar">
        <div className="code-tpl-sidebar-brand">
          <div className="code-tpl-brand-logo">{MODULE_KEY.slice(0, 1).toUpperCase()}</div>
          <div className="code-tpl-brand-meta">
            <span className="code-tpl-brand-title">{MODULE_TITLE}</span>
            <span className="code-tpl-brand-badge">独立开发调试模式</span>
          </div>
        </div>

        <nav className="code-tpl-nav">
          {contractMenuConfig.groups.map((group) => {
            if (group.adminOnly && !isAdmin) return null;
            const visibleItems = group.items.filter((item) => !item.adminOnly || isAdmin);
            if (visibleItems.length === 0) return null;

            return (
              <div key={group.title} className="code-tpl-nav-group">
                <div className="code-tpl-nav-group-title">{group.title}</div>
                {visibleItems.map((item) => {
                  const isActive =
                    pathname === item.path ||
                    (item.path !== '/' && pathname.startsWith(item.path));
                  return (
                    <Link
                      key={item.path}
                      to={standaloneLink(item.path, location.search)}
                      className={`code-tpl-nav-link ${isActive ? 'code-tpl-nav-link--active' : ''}`}
                    >
                      {renderNavIcon(item.path)}
                      <span>{item.label}</span>
                    </Link>
                  );
                })}
              </div>
            );
          })}
        </nav>

        <div className="code-tpl-sidebar-footer">
          <div className="code-tpl-user-summary">
            <span className="code-tpl-user-name">{user.name || user.username}</span>
            <span className="code-tpl-user-role">
              {isAdmin ? '模块管理员' : '普通研发成员'}
            </span>
          </div>
          <div className="code-tpl-footer-actions">
            <button
              type="button"
              className="code-tpl-btn-icon"
              onClick={toggleTheme}
              title={`切换至${theme === 'dark' ? '明亮' : '暗色'}主题`}
            >
              {theme === 'dark' ? <Sun size={15} /> : <Moon size={15} />}
            </button>
            <button
              type="button"
              className="code-tpl-btn-icon code-tpl-btn-icon--danger"
              onClick={onLogout}
              title="退出登录"
            >
              <LogOut size={15} />
            </button>
          </div>
        </div>
      </aside>

      <main className="code-tpl-standalone-main">
        <header className="code-tpl-topbar">
          <div className="code-tpl-topbar-breadcrumb">
            <span className="code-tpl-breadcrumb-parent">{MODULE_TITLE}</span>
            <span className="code-tpl-breadcrumb-sep">/</span>
            <span className="code-tpl-breadcrumb-current">
              {currentMenuItem?.label || '工作台'}
            </span>
          </div>
          <div className="code-tpl-topbar-actions">
            <ProductSwitcher />
            <VersionSwitcher />
            <NotificationBell />
          </div>
        </header>

        <div className="code-tpl-content-scroll">
          <React.Fragment key={`prod-routes-${productRevision}`}>
          <Routes>
            <Route path="/" element={<LegacyRouteRedirect to="/dashboard" />} />
            <Route path="/dashboard" element={<DashboardWorkbenchPage />} />
            <Route path="/sessions" element={<LegacyRouteRedirect to="/record" />} />
            <Route path="/record" element={<RecordingWorkbenchPage />} />
            <Route path="/call-chains" element={<CallChainWorkbenchPage />} />
            <Route path="/replay" element={<ReplayWorkbenchPage />} />
            <Route path="/golden-suites" element={<GoldenSuitesWorkbenchPage />} />
            <Route path="/discovery" element={<DiscoveryWorkbenchPage />} />
            <Route path="/topology" element={<TopologyWorkbenchPage />} />
            <Route path="/architecture" element={<ArchitectureRouteWrapper />} />
            <Route path="/proto-docs" element={<ProtoDocsRouteWrapper />} />
            <Route path="/proto-catalog" element={<PoolBoundary><ProtoCatalogWorkbenchPage /></PoolBoundary>} />
            <Route path="/proto-sources" element={<ProtoSourcesRouteWrapper />} />
            <Route path="/proto-pipeline" element={<PoolBoundary><ProtoPipelineWorkbenchPage /></PoolBoundary>} />
            <Route path="/event-contracts" element={<EventContractsWorkbenchPage />} />
            <Route path="/proto-governance" element={<PoolBoundary><ProtoGovernanceWorkbenchPage /></PoolBoundary>} />
            <Route path="/proto-remediation" element={<PoolBoundary><ProtoRemediationWorkbenchPage /></PoolBoundary>} />
            <Route path="/ci-gates" element={<CIGatesWorkbenchPage />} />
            <Route path="/schemas" element={<SchemasRouteWrapper />} />
            <Route path="/agents" element={<AgentManagementPage />} />
            <Route path="/admin/settings" element={<AdminSettingsPage />} />
            <Route path="*" element={<RouteRedirect target="/dashboard" />} />
          </Routes>
          </React.Fragment>
        </div>
      </main>
    </div>
  );
};

export const App: React.FC<AppProps> = ({ isEmbedded }) => {
  const effectiveEmbedded =
    isEmbedded ?? (typeof window !== 'undefined' && Boolean(window.__POWERED_BY_PORTAL__));
  const [currentUser, setCurrentUser] = useState<CurrentUserProfile | null>(null);
  const [loadingUser, setLoadingUser] = useState<boolean>(true);

  const fetchCurrentUser = useCallback(async () => {
    const token = localStorage.getItem(AUTH_TOKEN_KEY);
    if (!token) {
      setCurrentUser(null);
      setLoadingUser(false);
      return;
    }

    try {
      setLoadingUser(true);
      const profile = await apiRequest<CurrentUserProfile>('/me');
      setCurrentUser(profile);
    } catch {
      localStorage.removeItem(AUTH_TOKEN_KEY);
      setCurrentUser(null);
    } finally {
      setLoadingUser(false);
    }
  }, []);

  useEffect(() => {
    void fetchCurrentUser();
  }, [fetchCurrentUser]);

  const handleLogout = useCallback(() => {
    localStorage.removeItem(AUTH_TOKEN_KEY);
    setCurrentUser(null);
  }, []);

  const contextValue = useMemo(
    () => ({
      user: currentUser,
      loadingUser,
      isEmbedded: effectiveEmbedded,
      reloadUser: fetchCurrentUser,
    }),
    [currentUser, loadingUser, effectiveEmbedded, fetchCurrentUser]
  );

  const innerContent = effectiveEmbedded ? (
    <EmbeddedRoutes />
  ) : (
    <StandaloneShell onLogout={handleLogout} />
  );

  const appBody = (
    <ErrorBoundary>
      <ModuleUserProvider value={contextValue}>
        <ProductProvider>
          <ToastProvider>
            <ConfirmProvider>{innerContent}</ConfirmProvider>
          </ToastProvider>
        </ProductProvider>
      </ModuleUserProvider>
    </ErrorBoundary>
  );

  if (effectiveEmbedded) {
    return appBody;
  }

  return <BrowserRouter>{appBody}</BrowserRouter>;
};

export default App;

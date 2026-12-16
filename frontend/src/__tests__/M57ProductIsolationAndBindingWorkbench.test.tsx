import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest';
import { renderToString } from 'react-dom/server';
import { StaticRouter } from 'react-router-dom/server';
import { ConfirmProvider, ToastProvider } from '@code/common';
import { ModuleUserProvider } from '../context/ModuleUserContext';
import { ProductProvider } from '../context/ProductContext';
import {
  __resetProductStoreForTests,
  getActiveProductId,
  parseValidProductId,
  resolveProductParamSyncAction,
  setActiveProductId,
} from '../context/productStore';
import { ProductSwitcher } from '../components/ProductSwitcher';
import { apiRequest } from '../api/client';
import { buildSSEUrl } from '../api/sse';
import {
  buildDocTreeClientCacheKey,
  buildServiceDetailClientCacheKey,
  clearProtoDocsClientCache,
  getCachedDocTree,
  setCachedDocTree,
} from '../pages/ProtoSchemaWorkbenchPage/docClientCache';
import {
  clearTopologyDraft,
  getDraftStorageKey,
  loadTopologyDraft,
  saveTopologyDraft,
} from '../components/ArchCanvas/layout/layoutPersistence';
import { SubsystemGroupTreePanel } from '../pages/ArchitectureWorkbenchPage/SubsystemGroupTreePanel';
import { ModuleContractDetailPane } from '../pages/ArchitectureWorkbenchPage/ModuleContractDetailPane';
import { DiscoveryInboxPane } from '../pages/ArchitectureWorkbenchPage/DiscoveryInboxPane';
import { parseOnlyMineQueryParam } from '../pages/ArchitectureWorkbenchPage/inboxLogic';
import {
  resolveEdgeVisualStyle,
  type ContainerNodeType,
} from '../components/ArchCanvas/layout/layoutProcessor';
import { ContainerNode } from '../components/ArchCanvas/nodes/ContainerNode';
import { ArchCanvasToolbar } from '../components/ArchCanvas/panels/ArchCanvasToolbar';
import { NotificationBell } from '../components/NotificationBell';
import type {
  ArchElementTreeNode,
  ArchProductItem,
  CurrentUserProfile,
  DetachedArchProfileDTO,
  Module,
  ModuleProcessBindingDTO,
  NotificationDTO,
  ProtoDocTreeResponse,
} from '../types';
import { ReactFlowProvider, type NodeProps } from '@xyflow/react';

describe('M57 Product Isolation, Read-Only CodeBench SSOT & N:M Binding Workbench', () => {
  const originalFetch = globalThis.fetch;
  const originalLocalStorage = globalThis.localStorage;

  beforeEach(() => {
    const store = new Map<string, string>();
    const mockStorage: Storage = {
      get length() {
        return store.size;
      },
      clear: () => store.clear(),
      getItem: (key: string) => store.get(key) ?? null,
      key: (index: number) => Array.from(store.keys())[index] ?? null,
      removeItem: (key: string) => {
        store.delete(key);
      },
      setItem: (key: string, value: string) => {
        store.set(key, value);
      },
    };
    vi.stubGlobal('localStorage', mockStorage);
    __resetProductStoreForTests();
    clearProtoDocsClientCache();
  });

  afterEach(() => {
    globalThis.fetch = originalFetch;
    if (originalLocalStorage === undefined) {
      vi.unstubAllGlobals();
    } else {
      vi.stubGlobal('localStorage', originalLocalStorage);
    }
    __resetProductStoreForTests();
    clearProtoDocsClientCache();
  });

  const adminUser: CurrentUserProfile = {
    id: 1,
    username: 'admin',
    name: '系统管理员',
    roles: ['contract_admin'],
    is_super_admin: false,
    is_module_admin: true,
    required_ad_role: 'contract_admin',
  };

  const productA: ArchProductItem = {
    id: 101,
    identifier: 'CORE_TRADE',
    name: '核心交易产品',
    name_cn: '核心交易产品',
    name_en: 'Core Trade',
    description: '核心交易与清算业务域',
    subsystem_count: 3,
    module_count: 12,
    agent_count: 2,
    active_schema_count: 5,
  };

  const productB: ArchProductItem = {
    id: 202,
    identifier: 'RISK_CTRL',
    name: '风控合规平台',
    name_cn: '风控合规平台',
    name_en: 'Risk Control',
    description: '实时风控规则引擎域',
    subsystem_count: 2,
    module_count: 8,
    agent_count: 1,
    active_schema_count: 3,
  };

  it('manages productStore, X-Product-Id header, SSE product_id, doc cache and draft storage per product', async () => {
    expect(parseValidProductId('101')).toBe(101);
    expect(parseValidProductId('0')).toBeNull();
    expect(parseValidProductId('-5')).toBeNull();
    expect(parseValidProductId('abc')).toBeNull();

    setActiveProductId(101);
    expect(getActiveProductId()).toBe(101);
    expect(buildSSEUrl()).toContain('product_id=101');
    expect(buildSSEUrl({ productId: 202 })).toContain('product_id=202');

    // Mock fetch to assert X-Product-Id injection
    let capturedProductHeader: string | null = null;
    globalThis.fetch = vi.fn(async (_input: RequestInfo | URL, init?: RequestInit) => {
      const headers = new Headers(init?.headers);
      capturedProductHeader = headers.get('X-Product-Id');
      return new Response(JSON.stringify({ ok: true }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    }) as typeof fetch;

    await apiRequest<{ ok: boolean }>('/health');
    expect(capturedProductHeader).toBe('101');

    // Explicit override takes precedence
    await apiRequest<{ ok: boolean }>('/health', {
      headers: { 'X-Product-Id': '202' },
    });
    expect(capturedProductHeader).toBe('202');

    // Doc cache isolates keys by productId
    const keyP1 = buildDocTreeClientCacheKey({ category: 'BUSINESS', includeDeprecated: false, productId: 101 });
    const keyP2 = buildDocTreeClientCacheKey({ category: 'BUSINESS', includeDeprecated: false, productId: 202 });
    expect(keyP1).not.toBe(keyP2);
    expect(buildServiceDetailClientCacheKey('order.OrderSvc', 1, 101)).toBe('101::1::order.OrderSvc');
    expect(buildServiceDetailClientCacheKey('order.OrderSvc', 1, 202)).toBe('202::1::order.OrderSvc');

    const dummyTree: ProtoDocTreeResponse = {
      items: [],
      total_services: 0,
      total_methods: 0,
      deprecated_count: 0,
    };
    setCachedDocTree(keyP1, dummyTree);
    expect(getCachedDocTree(keyP1)).toEqual(dummyTree);
    expect(getCachedDocTree(keyP2)).toBeNull();

    // Draft storage key keeps 2-arg backward compat & isolates by 3rd productId arg
    expect(getDraftStorageKey(42, 'LOGICAL')).toBe('contract_topo_draft_v2_42_LOGICAL');
    expect(getDraftStorageKey(42, 'PHYSICAL', 101)).toBe('contract_topo_draft_v2_p101_42_PHYSICAL');
    expect(getDraftStorageKey(42, 'PHYSICAL', 202)).toBe('contract_topo_draft_v2_p202_42_PHYSICAL');

    saveTopologyDraft(
      42,
      'PHYSICAL',
      {
        view: 'PHYSICAL',
        structure_version: 'v1',
        focus_scope: 'ROOT',
        node_positions: {},
        expand_state: {},
        filter_state: { hide_isolated: false },
        viewport: { x: 0, y: 0, zoom: 1 },
        updated_at: Date.now(),
      },
      101
    );
    expect(loadTopologyDraft(42, 'PHYSICAL', 202)).toBeNull();
    clearTopologyDraft(42, 'PHYSICAL', 202);
    expect(loadTopologyDraft(42, 'PHYSICAL', 101)?.structure_version).toBe('v1');
    clearTopologyDraft(42, 'PHYSICAL', 101);
    expect(loadTopologyDraft(42, 'PHYSICAL', 101)).toBeNull();
  });

  it('renders ProductSwitcher in single-product badge mode and multi-product selector mode', () => {
    const singleHtml = renderToString(
      <StaticRouter location="/">
        <ModuleUserProvider
          value={{ user: adminUser, loadingUser: false, isEmbedded: false, reloadUser: async () => {} }}
        >
          <ProductProvider
            initialProducts={[productA]}
            initialActiveProductId={101}
            initialAutoSelectSingleProduct={true}
          >
            <ProductSwitcher />
          </ProductProvider>
        </ModuleUserProvider>
      </StaticRouter>
    );
    expect(singleHtml).toContain('data-testid="product-switcher-single"');
    expect(singleHtml).toContain('核心交易产品');
    expect(singleHtml).toContain('CORE_TRADE');
    expect(singleHtml).not.toContain('data-testid="product-switcher-select"');

    const multiHtml = renderToString(
      <StaticRouter location="/">
        <ModuleUserProvider
          value={{ user: adminUser, loadingUser: false, isEmbedded: false, reloadUser: async () => {} }}
        >
          <ProductProvider
            initialProducts={[productA, productB]}
            initialActiveProductId={202}
            initialAutoSelectSingleProduct={true}
          >
            <ProductSwitcher />
          </ProductProvider>
        </ModuleUserProvider>
      </StaticRouter>
    );
    expect(multiHtml).toContain('data-testid="product-switcher-multi"');
    expect(multiHtml).toContain('data-testid="product-switcher-select"');
    expect(multiHtml).toContain('核心交易产品');
    expect(multiHtml).toContain('风控合规平台');
  });

  it('renders read-only CodeBench elementTree with direct subsystem->module, detached profiles and zero CRUD buttons', () => {
    const elementTree: ArchElementTreeNode[] = [
      {
        id: 1001,
        identifier: 'SUB_TRADE',
        code: 'SUB_TRADE',
        name: '交易核心子系统',
        name_cn: '交易核心子系统',
        name_en: 'Trade Core',
        type: 'subsystem',
        layer_level: 20,
        effective_layer: 20,
        status: 'ACTIVE',
        bound_process_count: 2,
        service_count: 3,
        recommendation_count: 1,
        children: [
          {
            id: 2001,
            identifier: 'MOD_ORDER_CORE',
            code: 'MOD_ORDER_CORE',
            name: '订单核心直挂模块',
            name_cn: '订单核心直挂模块',
            name_en: 'Order Core',
            type: 'module',
            parent_id: 1001,
            subsystem_id: 1001,
            layer_level: 20,
            effective_layer: 20,
            module_kind: 'BUSINESS',
            status: 'ACTIVE',
            bound_process_count: 2,
            service_count: 2,
            recommendation_count: 1,
            children: [],
          },
          {
            id: 2002,
            identifier: 'MOD_TRADE_IDL',
            code: 'MOD_TRADE_IDL',
            name: '交易公共接口库',
            name_cn: '交易公共接口库',
            name_en: 'Trade IDL',
            type: 'module',
            parent_id: 1001,
            subsystem_id: 1001,
            layer_level: 10,
            effective_layer: 10,
            module_kind: 'CONTRACT_LIB',
            status: 'ACTIVE',
            bound_process_count: 0,
            service_count: 1,
            recommendation_count: 0,
            children: [],
          },
        ],
      },
    ];

    const detachedProfiles: DetachedArchProfileDTO[] = [
      {
        id: 901,
        arch_element_id: 9999,
        element_type: 'module',
        cached_identifier: 'MOD_ORPHAN_RULE',
        cached_name: '已删除风控规则模块',
        detached_reason: 'DELETED_IN_CODEBENCH',
        layer_level: 30,
        module_kind: 'BUSINESS',
        bound_process_count: 1,
        service_count: 2,
      },
    ];

    const html = renderToString(
      <SubsystemGroupTreePanel
        elementTree={elementTree}
        detachedProfiles={detachedProfiles}
        selectedSubsystemId="1001"
        onSelectSubsystem={() => {}}
        selectedGroupId=""
        onSelectGroup={() => {}}
        selectedModuleId="2001"
        onSelectModuleLeaf={() => {}}
        onEditProfile={() => {}}
        isAdmin={true}
      />
    );

    expect(html).toContain('交易核心子系统');
    expect(html).toContain('SUB_TRADE');
    expect(html).toContain('CodeBench 只读真值');
    expect(html).toContain('href="/admin/teams/architecture"');
    expect(html).toContain('请管理员调整');
    expect(html).toContain('L<!-- -->20');
    expect(html).toContain('edit-profile-btn-1001');
    expect(html).toContain('data-testid="detached-profiles-panel"');
    expect(html).toContain('已断链元素');
    expect(html).toContain('已删除风控规则模块');
    expect(html).not.toContain('+ 子系统');
    expect(html).not.toContain('+ 功能组');
  });

  it('renders ModuleContractDetailPane with CodeBench metadata, N:M binding summary and 4 tabs', () => {
    const selectedModule: Module = {
      id: '2001',
      subsystem_id: '1001',
      group_id: null,
      code: 'MOD_ORDER_CORE',
      name: '订单核心直挂模块',
      module_kind: 'BUSINESS',
      layer_level: 20,
      owner_name: '张三',
      description: 'CodeBench 权威描述信息',
      subdirectory: 'services/order',
      artifacts: 'liborder_core.so',
      fd_code: 'FD_TRADE_ORDER',
      recommendation_count: 2,
    };

    const bindings: ModuleProcessBindingDTO[] = [
      {
        id: 1,
        product_id: 101,
        module_element_id: 2001,
        arch_process_id: 501,
        arch_process_code: 'order_svr_gz',
        arch_process_name: '广州订单进程',
        module_code: 'MOD_ORDER_CORE',
        module_name: '订单核心直挂模块',
        binding_source: 'MANUAL',
        confidence: 'HIGH',
        artifact_hint: 'liborder_core.so',
        arch_process_lifecycle: 'ACTIVE',
        created_by: 1,
        created_at: '2026-12-06T00:00:00Z',
        updated_at: '2026-12-06T00:00:00Z',
      },
      {
        id: 2,
        product_id: 101,
        module_element_id: 2001,
        arch_process_id: 502,
        arch_process_code: 'order_svr_sh',
        arch_process_name: '上海订单进程',
        module_code: 'MOD_ORDER_CORE',
        module_name: '订单核心直挂模块',
        binding_source: 'SO_MAP_MATCH',
        confidence: 'MEDIUM',
        artifact_hint: 'liborder_core.so',
        arch_process_lifecycle: 'ACTIVE',
        created_by: 1,
        created_at: '2026-12-06T00:00:00Z',
        updated_at: '2026-12-06T00:00:00Z',
      },
    ];

    const html = renderToString(
      <StaticRouter location="/">
        <ModuleContractDetailPane
          modules={[selectedModule]}
          selectedModuleId="2001"
          onSelectModule={() => {}}
          selectedModule={selectedModule}
          services={[]}
          dependencies={[]}
          allProcesses={[]}
          bindings={bindings}
          isAdmin={true}
          onEditProfile={() => {}}
          onCreateService={async () => {}}
          onUpdateServiceIgnorePaths={async () => {}}
          onDeleteService={async () => {}}
          onCreateDependency={async () => {}}
          onDeleteDependency={async () => {}}
        />
      </StaticRouter>
    );

    expect(html).toContain('data-testid="codebench-readonly-metadata"');
    expect(html).toContain('liborder_core.so');
    expect(html).toContain('services/order');
    expect(html).toContain('FD_TRADE_ORDER');
    expect(html).toContain('data-testid="edit-module-profile-btn"');
    expect(html).toContain('广州订单进程');
    expect(html).toContain('order_svr_gz');
    expect(html).toContain('上海订单进程');
    expect(html).toContain('order_svr_sh');
    expect(html).toContain('共绑定 2 个标准物理进程');
    expect(html).toContain('data-testid="module-tab-services"');
    expect(html).toContain('data-testid="module-tab-bindings"');
    expect(html).toContain('data-testid="module-tab-recommendations"');
    expect(html).toContain('data-testid="module-tab-docs"');
  });

  it('supports DiscoveryInboxPane only_mine & auto_bind_process controls', () => {
    expect(parseOnlyMineQueryParam(new URLSearchParams('only_mine=true'))).toBe(true);
    expect(parseOnlyMineQueryParam(new URLSearchParams('only_mine=1'))).toBe(true);
    expect(parseOnlyMineQueryParam(new URLSearchParams('only_mine=false'))).toBe(false);

    const html = renderToString(
      <StaticRouter location="/architecture?tree=inbox&only_mine=true">
        <ToastProvider>
          <ConfirmProvider>
            <ProductProvider
              initialProducts={[productA]}
              initialActiveProductId={101}
              initialAutoSelectSingleProduct={true}
            >
              <DiscoveryInboxPane isAdmin={true} modules={[]} />
            </ProductProvider>
          </ConfirmProvider>
        </ToastProvider>
      </StaticRouter>
    );

    expect(html).toContain('data-testid="inbox-only-mine-toggle"');
    expect(html).toContain('只看我负责的');
    expect(html).toContain('data-testid="inbox-auto-bind-checkbox"');
    expect(html).toContain('认领并自动绑定进程');
  });

  it('renders HYBRID_PROCESS edge style, PROCESS multi-subsystem badges, physical group_mode selector & Notification product badges', () => {
    const hybridStyle = resolveEdgeVisualStyle({ kind: 'HYBRID_PROCESS' });
    expect(hybridStyle.statusClass).toBe('code-arch-edge--hybrid');
    expect(hybridStyle.strokeColor).toBe('var(--color-info)');
    expect(hybridStyle.strokeDasharray).toBe('8 3 2 3');

    const containerData: ContainerNodeType['data'] = {
      graphNode: {
        id: 'proc_501',
        type: 'PROCESS',
        code: 'hybrid_svr',
        name: '混合承载进程',
        ancestors: [],
        depth: 1,
        sort_order: 1,
        meta: {
          subsystems: [
            { id: 10, code: 'SUB_A', name: '交易子系统' },
            { id: 20, code: 'SUB_B', name: '账务子系统' },
          ],
        },
      },
      isExpanded: false,
      childCount: 2,
    };
    const nodeProps = {
      id: 'proc_501',
      data: containerData,
      type: 'containerNode',
      selected: false,
      dragging: false,
      draggable: false,
      selectable: true,
      deletable: false,
      isConnectable: false,
      positionAbsoluteX: 0,
      positionAbsoluteY: 0,
      zIndex: 0,
    } as unknown as NodeProps<ContainerNodeType>;

    const containerHtml = renderToString(
      <ReactFlowProvider>
        <ContainerNode {...nodeProps} />
      </ReactFlowProvider>
    );
    expect(containerHtml).toContain('data-testid="process-subsystems-badge-proc_501"');
    expect(containerHtml).toContain('SUB_A · SUB_B');

    const toolbarHtml = renderToString(
      <ArchCanvasToolbar
        view="PHYSICAL"
        onViewChange={() => {}}
        onSelectEnvAgentId={() => {}}
        physicalGroupMode="SUBSYSTEM"
        onPhysicalGroupModeChange={() => {}}
        searchKeyword=""
        onSearchChange={() => {}}
        sessions={[]}
        selectedSessionId={null}
        onSelectSession={() => {}}
      />
    );
    expect(toolbarHtml).toContain('data-testid="physical-group-mode-select"');
    expect(toolbarHtml).toContain('按子系统聚类 (默认)');
    expect(toolbarHtml).toContain('按进程组聚类');

    const notifItem: NotificationDTO = {
      id: 77,
      product_id: 202,
      recipient_user_id: 1,
      category: 'BREAKING_CHANGE',
      severity: 'CRITICAL',
      title: '风控契约破坏性变更告警',
      body_markdown: '字段删除导致兼容性风险',
      link_url: '/proto-docs',
      source_type: 'PROTO_PUBLISH_RUN',
      source_id: 88,
      is_read: false,
      external_channel: 'NONE',
      email_status: 'SKIPPED',
      email_error: '',
      created_at: '2026-12-06T12:00:00Z',
    };

    const bellHtml = renderToString(
      <StaticRouter location="/">
        <ModuleUserProvider
          value={{ user: adminUser, loadingUser: false, isEmbedded: false, reloadUser: async () => {} }}
        >
          <ToastProvider>
            <ProductProvider
              initialProducts={[productA, productB]}
              initialActiveProductId={101}
              initialAutoSelectSingleProduct={true}
            >
              <NotificationBell
                initialUnreadCount={1}
                initialRecentItems={[notifItem]}
                initialPopoverOpen={true}
              />
            </ProductProvider>
          </ToastProvider>
        </ModuleUserProvider>
      </StaticRouter>
    );
    expect(bellHtml).toContain('data-testid="notification-product-badge-77"');
    expect(bellHtml).toContain('风控合规平台');
  });

  it('resolves product state and URL product_id sync without ping-pong oscillation', () => {
    // 1. 首次挂载：URL 携带 product_id=5 优先于本地存储 1；StrictMode 二次执行幂等返回 noop
    expect(
      resolveProductParamSyncAction({
        initialized: false,
        prevActiveProductId: 1,
        activeProductId: 1,
        prevUrlProductId: 5,
        urlProductId: 5,
        pendingUrlProductId: null,
      })
    ).toEqual({ type: 'sync_state_from_url', productId: 5 });

    expect(
      resolveProductParamSyncAction({
        initialized: true,
        prevActiveProductId: 1,
        activeProductId: 1,
        prevUrlProductId: 5,
        urlProductId: 5,
        pendingUrlProductId: null,
      })
    ).toEqual({ type: 'noop' });

    // 首次挂载：URL 缺失 product_id 时回填当前 activeProductId
    expect(
      resolveProductParamSyncAction({
        initialized: false,
        prevActiveProductId: 1,
        activeProductId: 1,
        prevUrlProductId: null,
        urlProductId: null,
        pendingUrlProductId: null,
      })
    ).toEqual({ type: 'sync_url_from_state', productId: 1 });

    // 2. 用户从产品 1 切换到产品 5（active: 1 -> 5, url 仍为 1）：必须将状态同步至 URL，不可回滚状态
    expect(
      resolveProductParamSyncAction({
        initialized: true,
        prevActiveProductId: 1,
        activeProductId: 5,
        prevUrlProductId: 1,
        urlProductId: 1,
        pendingUrlProductId: null,
      })
    ).toEqual({ type: 'sync_url_from_state', productId: 5 });

    // 多帧收敛仿真：URL 最终落地为 5 后返回 noop，active 始终保持为 5
    expect(
      resolveProductParamSyncAction({
        initialized: true,
        prevActiveProductId: 5,
        activeProductId: 5,
        prevUrlProductId: 1,
        urlProductId: 5,
        pendingUrlProductId: 5,
      })
    ).toEqual({ type: 'noop' });

    // 3. 反向切换（5 -> 1）与快速连续切换（1 -> 5 -> 2 伴随 pendingUrlProductId=5 延迟回声）
    expect(
      resolveProductParamSyncAction({
        initialized: true,
        prevActiveProductId: 5,
        activeProductId: 1,
        prevUrlProductId: 5,
        urlProductId: 5,
        pendingUrlProductId: null,
      })
    ).toEqual({ type: 'sync_url_from_state', productId: 1 });

    // 在 1 -> 5 写入 URL 的同时用户又切到 2，随后旧回声 url=5 抵达时必须保持 active=2 并写回 URL 2
    expect(
      resolveProductParamSyncAction({
        initialized: true,
        prevActiveProductId: 5,
        activeProductId: 2,
        prevUrlProductId: 1,
        urlProductId: 1,
        pendingUrlProductId: 5,
      })
    ).toEqual({ type: 'sync_url_from_state', productId: 2 });

    expect(
      resolveProductParamSyncAction({
        initialized: true,
        prevActiveProductId: 2,
        activeProductId: 2,
        prevUrlProductId: 1,
        urlProductId: 5,
        pendingUrlProductId: 5,
      })
    ).toEqual({ type: 'sync_url_from_state', productId: 2 });

    // 若之前 pending=5 未清但实际又快速切到 2，模拟多步状态机：当新写入覆盖 pendingUrlProductId=2 时旧回声 5 也会因 pending 检查或状态锁定不回滚
    expect(
      resolveProductParamSyncAction({
        initialized: true,
        prevActiveProductId: 2,
        activeProductId: 2,
        prevUrlProductId: 5,
        urlProductId: 2,
        pendingUrlProductId: 2,
      })
    ).toEqual({ type: 'noop' });

    // 4. 外部深链/浏览器后退（url: 5 -> 1, active 不变）
    expect(
      resolveProductParamSyncAction({
        initialized: true,
        prevActiveProductId: 5,
        activeProductId: 5,
        prevUrlProductId: 5,
        urlProductId: 1,
        pendingUrlProductId: null,
      })
    ).toEqual({ type: 'sync_state_from_url', productId: 1 });

    expect(
      resolveProductParamSyncAction({
        initialized: true,
        prevActiveProductId: 5,
        activeProductId: 1,
        prevUrlProductId: 1,
        urlProductId: 1,
        pendingUrlProductId: null,
      })
    ).toEqual({ type: 'noop' });

    // 5. 侧边栏跳转至不带 product_id 的路由（url: 5 -> null, active: 5）
    expect(
      resolveProductParamSyncAction({
        initialized: true,
        prevActiveProductId: 5,
        activeProductId: 5,
        prevUrlProductId: 5,
        urlProductId: null,
        pendingUrlProductId: null,
      })
    ).toEqual({ type: 'sync_url_from_state', productId: 5 });

    // 6. 其他查询参数变更导致的重渲染（!activeChanged && !urlChanged）
    expect(
      resolveProductParamSyncAction({
        initialized: true,
        prevActiveProductId: 5,
        activeProductId: 5,
        prevUrlProductId: 1,
        urlProductId: 1,
        pendingUrlProductId: null,
      })
    ).toEqual({ type: 'noop' });

    // 7. 路由重定向或无参数导航后 URL 仍缺失 product_id（prevUrlProductId=null, urlProductId=null）时必须持续回填，避免契约页卡死
    expect(
      resolveProductParamSyncAction({
        initialized: true,
        prevActiveProductId: 5,
        activeProductId: 5,
        prevUrlProductId: null,
        urlProductId: null,
        pendingUrlProductId: 5,
      })
    ).toEqual({ type: 'sync_url_from_state', productId: 5 });

    expect(
      resolveProductParamSyncAction({
        initialized: true,
        prevActiveProductId: 5,
        activeProductId: 5,
        prevUrlProductId: null,
        urlProductId: null,
        pendingUrlProductId: null,
      })
    ).toEqual({ type: 'sync_url_from_state', productId: 5 });
  });
});

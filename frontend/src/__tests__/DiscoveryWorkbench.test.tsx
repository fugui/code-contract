import { describe, expect, it } from 'vitest';
import { renderToString } from 'react-dom/server';
import { StaticRouter } from 'react-router-dom/server';
import fs from 'node:fs';
import path from 'node:path';
import { ConfirmProvider, ToastProvider } from '@code/common';
import { ModuleUserProvider } from '../context/ModuleUserContext';
import { DiscoveryWorkbenchPage, DiscoveryProcessTreeTable } from '../pages/DiscoveryWorkbenchPage';
import type {
  Agent,
  CurrentUserProfile,
  DiscoveryLiveRespDTO,
  DiscoverySnapshotDiffDTO,
  DiscoverySnapshotSummaryDTO,
} from '../types';

export function testDiscoveryWorkbench_ProcessTree_PureClient_LDC_LiveGraph_AndSnapshotDiffDrawer(): void {
  const user: CurrentUserProfile = {
    id: 1,
    username: 'alice',
    name: 'Alice',
    roles: ['developer'],
    is_super_admin: false,
    is_module_admin: false,
    required_ad_role: 'contract_admin',
  };

  const privateAgent: Agent = {
    id: '42',
    name: 'alice-dev-box',
    endpoint: 'http://127.0.0.1:9091',
    scope: 'PRIVATE',
    owner_id: '1',
    status: 'OFFLINE',
    lease_type: '',
  };

  const liveResp: DiscoveryLiveRespDTO = {
    agent_id: 42,
    agent_name: 'alice-dev-box',
    agent_scope: 'PRIVATE',
    csg_addr: '127.0.0.1:31806',
    csg_endpoints: [
      {
        pid: 100,
        exe_name: 'csg_server',
        listen_ip: '127.0.0.1',
        listen_port: 31806,
        source: 'CLI_FLAG',
      },
    ],
    stale: true,
    stale_reason: 'Agent 当前离线',
    captured_at: '2026-11-25T08:15:00Z',
    discovery_mode: 'PROC_ONLY',
    ports: [],
    errors: ['rpcmon unreachable'],
    summary: {
      process_count: 2,
      client_only_count: 1,
      remote_ldc_count: 1,
      total_services: 1,
      total_subscriptions: 2,
      tcp_count: 1,
      mesh_count: 0,
      matched_services: 1,
      undeclared_services: 0,
    },
    processes: [
      {
        process_key: 'fp:order_svr',
        proc_name: 'order_svr',
        exe_name: 'order_svr',
        cmdline: '/opt/bin/order_svr --password=***',
        identity_fingerprint: 'abc123',
        pids: [12345, 12398],
        listen_ports: [21001, 21002],
        observed_role: 'DUAL',
        observed_transports: ['TCP'],
        enroll_status: 'UNENROLLED',
        identity_match: 'NEW',
        is_remote_ldc: false,
        claimed_service_count: 0,
        unclaimed_service_count: 1,
        services: [
          {
            service_name: 'OrderService-0',
            raw_service_name: 'OrderService-0-12345',
            endpoints: ['tcp://ipv4:10.0.0.1:21001'],
            transport: 'TCP',
            server_pids: [12345, 12398],
            instance_count: 2,
            is_multi_host: false,
            subscriber_count: 1,
            proto_match_status: 'EXACT',
            proto_service_name: 'order.v1.OrderService',
            claim_status: 'UNCLAIMED',
          },
        ],
        subscriptions: [
          {
            service_name: 'RemoteAuthSvc-0',
            raw_service_name: 'RemoteAuthSvc-0',
            provider_kind: 'REMOTE_LDC',
            provider_proc_name: 'remote_auth_svr',
            remote_node: 'node-2',
          },
        ],
      },
      {
        process_key: 'fp:pure_cli',
        proc_name: 'pure_cli_worker',
        exe_name: 'pure_cli_worker',
        cmdline: '/opt/bin/pure_cli_worker',
        identity_fingerprint: 'cli999',
        pids: [22001],
        listen_ports: [],
        observed_role: 'CLIENT_ONLY',
        observed_transports: [],
        enroll_status: 'UNENROLLED',
        identity_match: 'NEW',
        is_remote_ldc: false,
        claimed_service_count: 0,
        unclaimed_service_count: 0,
        services: [],
        subscriptions: [
          {
            service_name: 'OrderService-0',
            raw_service_name: 'OrderService-0',
            provider_kind: 'LOCAL_UNENROLLED',
            provider_proc_name: 'order_svr',
          },
        ],
      },
    ],
    remote_ldc_processes: [
      {
        process_key: 'remote:node-2:remote_auth_svr',
        proc_name: 'remote_auth_svr',
        exe_name: 'remote_auth_svr',
        cmdline: '',
        identity_fingerprint: 'rem1',
        pids: [9001],
        listen_ports: [],
        observed_role: 'SERVER',
        observed_transports: ['MESH'],
        enroll_status: 'UNENROLLED',
        identity_match: 'NEW',
        is_remote_ldc: true,
        remote_node: 'node-2',
        claimed_service_count: 0,
        unclaimed_service_count: 1,
        services: [
          {
            service_name: 'RemoteAuthSvc-0',
            raw_service_name: 'RemoteAuthSvc-0',
            endpoints: ['dophi_mesh://ipv4:10.0.9.9:32001'],
            transport: 'MESH',
            server_pids: [9001],
            instance_count: 1,
            is_multi_host: false,
            subscriber_count: 1,
            proto_match_status: 'UNMATCHED',
            claim_status: 'UNCLAIMED',
          },
        ],
        subscriptions: [],
      },
    ],
  };

  const snapshots: DiscoverySnapshotSummaryDTO[] = [
    {
      id: 11,
      agent_id: 42,
      agent_name: 'alice-dev-box',
      trigger_mode: 'MANUAL',
      csg_addr: '127.0.0.1:31806',
      discovery_mode: 'CROSTCP_RPCMON',
      label: 'baseline-v1',
      is_pinned: true,
      content_hash: 'deadbeef123456',
      redaction_version: 1,
      summary: liveResp.summary,
      created_by: 1,
      captured_at: '2026-11-25T08:00:00Z',
      created_at: '2026-11-25T08:00:00Z',
    },
  ];

  const diffResult: DiscoverySnapshotDiffDTO = {
    mode: 'TIMELINE',
    left_label: '快照 #11 · baseline-v1',
    right_label: '实时态 (alice-dev-box)',
    summary: {
      total: 2,
      added_process: 0,
      removed_process: 0,
      added_service: 1,
      removed_service: 0,
      transport_changed: 1,
      added_subscription: 0,
      removed_subscription: 0,
      provider_kind_changed: 0,
    },
    items: [
      {
        kind: 'ADDED_SERVICE',
        process_key: 'fp:order_svr',
        process_name: 'order_svr',
        service_name: 'NewOrderSvc-0',
        detail: '进程 order_svr 新增发布服务 NewOrderSvc-0 (TCP)',
      },
      {
        kind: 'TRANSPORT_CHANGED',
        process_key: 'fp:order_svr',
        process_name: 'order_svr',
        service_name: 'OrderService-0',
        left_transport: 'TCP',
        right_transport: 'MESH',
        detail: '服务 OrderService-0 传输制式变更: TCP ➔ MESH',
      },
    ],
  };

  const wrap = (node: JSX.Element) =>
    renderToString(
      <StaticRouter location="/">
        <ModuleUserProvider
          value={{
            user,
            loadingUser: false,
            isEmbedded: false,
            reloadUser: async () => {},
          }}
        >
          <ToastProvider>
            <ConfirmProvider>{node}</ConfirmProvider>
          </ToastProvider>
        </ModuleUserProvider>
      </StaticRouter>
    );

  // 1. Tree mode + search auto-expand + PRIVATE badge + stale + PROC_ONLY + multi-PID + CLIENT_ONLY
  const first: Agent = { ...privateAgent, status: 'ONLINE' };
  const second: Agent = { ...first, id: '43', name: '另一个目标' };
  const multiple = wrap(<DiscoveryWorkbenchPage initialAgents={[first, second]} />);
  expect(multiple).toContain('请选择发现目标');
  expect(multiple).not.toContain('discovery-agent-scope-badge');
  const unique = wrap(<DiscoveryWorkbenchPage initialAgents={[privateAgent, second]} />);
  expect(unique).toMatch(/<option value="43" selected=""/);
  const treeHtml = wrap(
    <DiscoveryWorkbenchPage
      initialAgents={[privateAgent]}
      initialLiveData={liveResp}
      initialViewMode="tree"
      initialScopeTab="local"
      initialSearch="OrderService-0"
    />
  );
  expect(treeHtml).toContain('discovery-workbench-page');
  expect(treeHtml).toContain('私有 · 仅本人可见');
  expect(treeHtml).toContain('离线 · 采集于');
  expect(treeHtml).toContain('PROC_ONLY');
  expect(treeHtml).toContain('2 PIDs · 12345, 12398');
  expect(treeHtml).toContain('pure_cli_worker');
  expect(treeHtml).toContain('CLIENT_ONLY');
  // Search auto-expands matching parent row to render OrderService-0 child row
  expect(treeHtml).toContain('discovery-child-row-fp:order_svr');
  expect(treeHtml).toContain('order.v1.OrderService');

  // 2. Remote LDC tab
  const ldcHtml = wrap(
    <DiscoveryWorkbenchPage
      initialAgents={[privateAgent]}
      initialLiveData={liveResp}
      initialViewMode="tree"
      initialScopeTab="ldc"
    />
  );
  expect(ldcHtml).toContain('remote_auth_svr');
  expect(ldcHtml).toContain('远端 node-2 (只读)');

  // 3. Live dependency graph mode
  const graphHtml = wrap(
    <DiscoveryWorkbenchPage
      initialAgents={[privateAgent]}
      initialLiveData={liveResp}
      initialViewMode="graph"
    />
  );
  expect(graphHtml).toContain('discovery-live-dep-graph');
  expect(graphHtml).toContain('pure_cli_worker');
  expect(graphHtml).toContain('OrderService-0');
  expect(graphHtml).toContain('order_svr');

  // 4. Snapshot timeline & Diff drawer
  const drawerHtml = wrap(
    <DiscoveryWorkbenchPage
      initialAgents={[privateAgent]}
      initialLiveData={liveResp}
      initialSnapshots={snapshots}
      initialDiffResult={diffResult}
      initialDrawerOpen
    />
  );
  expect(drawerHtml).toContain('discovery-snapshot-diff-drawer');
  expect(drawerHtml).toContain('discovery-diff-results');
  expect(drawerHtml).toContain('新增服务');
  expect(drawerHtml).toContain('制式变更');

  // 5. Enforce 100% --color-* CSS tokens (no hardcoded hex/rgb/hsl colors) & zero `any`
  const pageDir = path.resolve(__dirname, '../pages/DiscoveryWorkbenchPage');
  const cssContent = fs.readFileSync(path.join(pageDir, 'DiscoveryWorkbench.css'), 'utf-8');
  expect(cssContent).not.toMatch(/#[0-9a-fA-F]{3,8}\b/);
  expect(cssContent).not.toMatch(/\brgba?\s*\(/i);
  expect(cssContent).not.toMatch(/\bhsla?\s*\(/i);

  for (const file of fs.readdirSync(pageDir)) {
    if (file.endsWith('.ts') || file.endsWith('.tsx')) {
      const code = fs.readFileSync(path.join(pageDir, file), 'utf-8');
      expect(code).not.toMatch(/:\s*any\b|\bas\s+any\b/);
    }
  }
  // 7. Defensive null-array resilience (legacy snapshots containing null slices)
  const nullSliceResp = {
    ...liveResp,
    csg_endpoints: null,
    ports: null,
    processes: [
      {
        ...liveResp.processes[0],
        pids: null,
        listen_ports: null,
        observed_transports: null,
        services: [
          {
            ...liveResp.processes[0].services[0],
            endpoints: null,
            server_pids: null,
          },
        ],
        subscriptions: null,
      },
      {
        ...liveResp.processes[1],
        pids: null,
        observed_transports: null,
        services: null,
        subscriptions: null,
      },
    ],
    remote_ldc_processes: [
      {
        ...liveResp.remote_ldc_processes[0],
        pids: null,
        observed_transports: null,
        services: null,
        subscriptions: null,
      },
    ],
  } as unknown as DiscoveryLiveRespDTO;

  const nullLocalHtml = wrap(
    <DiscoveryWorkbenchPage
      initialAgents={[privateAgent]}
      initialLiveData={nullSliceResp}
      initialViewMode="tree"
      initialScopeTab="local"
      initialSearch="OrderService-0"
    />
  );
  expect(nullLocalHtml).toContain('order_svr');

  const nullLdcHtml = wrap(
    <DiscoveryWorkbenchPage
      initialAgents={[privateAgent]}
      initialLiveData={nullSliceResp}
      initialViewMode="tree"
      initialScopeTab="ldc"
    />
  );
  expect(nullLdcHtml).toContain('remote_auth_svr');

  const nullGraphHtml = wrap(
    <DiscoveryWorkbenchPage
      initialAgents={[privateAgent]}
      initialLiveData={nullSliceResp}
      initialViewMode="graph"
    />
  );
  expect(nullGraphHtml).toContain('discovery-live-dep-graph');

  // 8. Empty agents onboarding dual cards
  const emptyAgentsHtml = wrap(
    <DiscoveryWorkbenchPage
      initialAgents={[]}
      initialViewMode="tree"
    />
  );
  expect(emptyAgentsHtml).toContain('discovery-empty-onboarding');
  expect(emptyAgentsHtml).toContain('/agents');
  expect(emptyAgentsHtml).toContain('/proto-catalog');
}

describe('DiscoveryWorkbench Test Suite', () => {
  it('renders process-centric tree, pure client, remote LDC, live dep graph, snapshot diff drawer & deep-link', () => {
    testDiscoveryWorkbench_ProcessTree_PureClient_LDC_LiveGraph_AndSnapshotDiffDrawer();
  });

  it('renders clickable claim and arm links for SHARED enrolled processes, and hints for PRIVATE/UNENROLLED', () => {
    const user: CurrentUserProfile = {
      id: 1,
      username: 'alice',
      name: 'Alice',
      roles: ['developer'],
      is_super_admin: false,
      is_module_admin: false,
      required_ad_role: 'contract_admin',
    };
    const sharedAgent: Agent = {
      id: '88',
      name: 'sit-shared-node',
      endpoint: 'http://10.0.0.88:9091',
      scope: 'SHARED',
      status: 'ONLINE',
      lease_type: '',
    };
    const privateAgent: Agent = {
      ...sharedAgent,
      id: '89',
      name: 'alice-private-node',
      scope: 'PRIVATE',
    };

    const enrolledLive: DiscoveryLiveRespDTO = {
      agent_id: 88,
      agent_name: 'sit-shared-node',
      agent_scope: 'SHARED',
      csg_addr: '127.0.0.1:31806',
      csg_endpoints: [],
      stale: false,
      captured_at: '2026-12-05T08:37:00Z',
      discovery_mode: 'CROSTCP_RPCMON',
      ports: [],
      summary: {
        process_count: 1,
        client_only_count: 0,
        remote_ldc_count: 0,
        total_services: 1,
        total_subscriptions: 0,
        tcp_count: 1,
        mesh_count: 0,
        matched_services: 0,
        undeclared_services: 1,
      },
      processes: [
        {
          process_key: 'fp:backend-account',
          proc_name: 'backend-account',
          exe_name: 'backend-account',
          cmdline: './bin/backend-account --addr=127.0.0.1:9002',
          identity_fingerprint: 'fp-acc',
          pids: [185787],
          listen_ports: [9002],
          observed_role: 'SERVER',
          observed_transports: ['TCP'],
          enroll_status: 'ENROLLED_DISARMED',
          identity_match: 'MATCHED',
          arch_process_id: 301,
          arch_process_code: 'backend-account',
          arch_process_name: '账户服务',
          process_id: 401,
          is_remote_ldc: false,
          claimed_service_count: 0,
          unclaimed_service_count: 1,
          services: [
            {
              service_name: 'AccountSvc',
              raw_service_name: 'AccountSvc',
              endpoints: ['tcp://127.0.0.1:9002'],
              transport: 'TCP',
              server_pids: [185787],
              instance_count: 1,
              is_multi_host: false,
              subscriber_count: 0,
              proto_match_status: 'UNMATCHED',
              claim_status: 'UNCLAIMED',
            },
          ],
          subscriptions: [],
        },
      ],
      remote_ldc_processes: [],
    };

    const renderPage = (agent: Agent, resp: DiscoveryLiveRespDTO) =>
      renderToString(
        <StaticRouter location="/">
          <ModuleUserProvider
            value={{
              user,
              loadingUser: false,
              isEmbedded: false,
              reloadUser: async () => {},
            }}
          >
            <ToastProvider>
              <ConfirmProvider>
                <DiscoveryWorkbenchPage
                  initialAgents={[agent]}
                  initialLiveData={resp}
                  initialViewMode="tree"
                  initialScopeTab="local"
                  initialSearch="AccountSvc"
                />
              </ConfirmProvider>
            </ToastProvider>
          </ModuleUserProvider>
        </StaticRouter>
      );

    const sharedHtml = renderPage(sharedAgent, enrolledLive);
    expect(sharedHtml).toContain('data-testid="discovery-claim-link-fp:backend-account"');
    expect(sharedHtml).toContain(
      'href="/proto-catalog?catalog_view=inbox&amp;kind=UNCLAIMED&amp;arch_process_id=301"'
    );
    expect(sharedHtml).toContain('data-testid="discovery-service-claim-link-AccountSvc"');
    expect(sharedHtml).toContain(
      'href="/proto-catalog?catalog_view=inbox&amp;kind=UNCLAIMED&amp;arch_process_id=301&amp;search=AccountSvc"'
    );
    expect(sharedHtml).toContain('data-testid="discovery-arm-link-fp:backend-account"');
    expect(sharedHtml).toContain('href="/agents?scope=SHARED&amp;agent_id=88&amp;process_id=401"');

    const privateHtml = renderPage(privateAgent, {
      ...enrolledLive,
      agent_id: 89,
      agent_name: 'alice-private-node',
      agent_scope: 'PRIVATE',
    });
    expect(privateHtml).not.toContain('data-testid="discovery-claim-link-fp:backend-account"');
    expect(privateHtml).not.toContain('data-testid="discovery-service-claim-link-AccountSvc"');
    expect(privateHtml).toContain('仅权威 SHARED 环境的已纳管进程进入待办与认领认领');
    expect(privateHtml).toContain('href="/agents?scope=PRIVATE&amp;agent_id=89&amp;process_id=401"');
  });

  it('renders layered instance badges and 4-state proto match pills on process tree rows (ADR-34)', () => {
    const user: CurrentUserProfile = {
      id: 1,
      username: 'alice',
      name: 'Alice',
      roles: ['contract_admin'],
      is_super_admin: true,
      is_module_admin: true,
      required_ad_role: 'contract_admin',
    };
    const sharedAgent: Agent = {
      id: '90',
      name: 'shared-adr34-host',
      endpoint: 'http://127.0.0.1:9090',
      scope: 'SHARED',
      owner_id: '1',
      status: 'ONLINE',
      lease_type: '',
    };
    const fourStateLive: DiscoveryLiveRespDTO = {
      agent_id: 90,
      agent_name: 'shared-adr34-host',
      agent_scope: 'SHARED',
      csg_addr: '127.0.0.1:31806',
      csg_endpoints: [],
      stale: false,
      captured_at: '2026-12-05T10:00:00Z',
      discovery_mode: 'FULL',
      ports: [],
      errors: [],
      summary: {
        process_count: 1,
        client_only_count: 0,
        remote_ldc_count: 0,
        total_services: 4,
        total_subscriptions: 0,
        tcp_count: 4,
        mesh_count: 0,
        matched_services: 1,
        undeclared_services: 3,
      },
      processes: [
        {
          process_key: 'fp:adr34-four',
          proc_name: 'account_svr',
          exe_name: '/opt/account_svr',
          cmdline: '/opt/account_svr',
          identity_fingerprint: 'fp:adr34-four',
          pids: [1001],
          listen_ports: [9101],
          observed_role: 'SERVER',
          observed_transports: ['TCP'],
          enroll_status: 'ARMED_READY',
          identity_match: 'MATCHED',
          arch_process_id: 302,
          arch_process_code: 'backend-adr34',
          arch_process_name: 'ADR34进程',
          process_id: 402,
          is_remote_ldc: false,
          claimed_service_count: 0,
          unclaimed_service_count: 4,
          services: [
            {
              service_name: 'demo.AccountService-Local',
              raw_service_name: 'demo.AccountService-Local',
              base_service_name: 'demo.AccountService',
              instance_name: 'Local',
              is_default_instance: false,
              endpoints: [],
              transport: 'TCP',
              server_pids: [1001],
              instance_count: 1,
              is_multi_host: false,
              subscriber_count: 0,
              proto_match_status: 'EXACT',
              proto_service_name: 'demo.AccountService',
              claim_status: 'UNCLAIMED',
            },
            {
              service_name: 'OrderService-OrderService',
              raw_service_name: 'OrderService-OrderService',
              endpoints: [],
              transport: 'TCP',
              server_pids: [1001],
              instance_count: 1,
              is_multi_host: false,
              subscriber_count: 0,
              proto_match_status: 'UNMATCHED',
              proto_conflict_candidates: ['v1.OrderService', 'v2.OrderService'],
              claim_status: 'UNCLAIMED',
            },
            {
              service_name: 'TruncatedVeryLongServicePrefix1-InstA',
              raw_service_name: 'TruncatedVeryLongServicePrefix1-InstA',
              endpoints: [],
              transport: 'TCP',
              server_pids: [1001],
              instance_count: 1,
              is_multi_host: false,
              subscriber_count: 0,
              proto_match_status: 'UNMATCHED',
              proto_match_confidence: 'HEURISTIC',
              proto_suggested_name: 'pkg.TruncatedVeryLongServicePrefixFull',
              claim_status: 'UNCLAIMED',
            },
            {
              service_name: 'BareService-0',
              raw_service_name: 'BareService-0-1234',
              endpoints: [],
              transport: 'TCP',
              server_pids: [1001],
              instance_count: 1,
              is_multi_host: false,
              subscriber_count: 0,
              proto_match_status: 'UNMATCHED',
              claim_status: 'UNCLAIMED',
            },
          ],
          subscriptions: [],
        },
      ],
      remote_ldc_processes: [],
    };

    const html = renderToString(
      <StaticRouter location="/">
        <ModuleUserProvider
          value={{
            user,
            loadingUser: false,
            isEmbedded: false,
            reloadUser: async () => {},
          }}
        >
          <ToastProvider>
            <ConfirmProvider>
              <DiscoveryWorkbenchPage
                initialAgents={[sharedAgent]}
                initialLiveData={fourStateLive}
                initialViewMode="tree"
                initialScopeTab="local"
                initialSearch="Service"
              />
            </ConfirmProvider>
          </ToastProvider>
        </ModuleUserProvider>
      </StaticRouter>
    );
    expect(html).toContain('已匹配 (demo.AccountService)');
    expect(html).toContain('同名冲突 (2 候选)');
    expect(html).toContain('建议: pkg.TruncatedVeryLongServicePrefixFull');
    expect(html).toContain('未匹配 .pb');
    expect(html).toContain('Local');
  });

  it('DiscoveryProcessTreeTable resolves /contract prefix automatically via ModuleUserContext without resolvePath prop', () => {
    const html = renderToString(
      <StaticRouter location="/">
        <ModuleUserProvider
          value={{
            user: null,
            loadingUser: false,
            isEmbedded: true,
            reloadUser: async () => {},
          }}
        >
          <DiscoveryProcessTreeTable
            localProcesses={[
              {
                process_key: 'fp:backend-order',
                proc_name: 'order_svc',
                exe_name: 'order_svc',
                cmdline: './bin/order_svc --addr=127.0.0.1:9005',
                identity_fingerprint: 'fp-order',
                pids: [2001],
                listen_ports: [9005],
                observed_role: 'SERVER',
                observed_transports: ['TCP'],
                enroll_status: 'ENROLLED_DISARMED',
                identity_match: 'MATCHED',
                arch_process_id: 501,
                arch_process_code: 'order-svc',
                arch_process_name: '订单服务',
                process_id: 601,
                is_remote_ldc: false,
                claimed_service_count: 0,
                unclaimed_service_count: 1,
                services: [
                  {
                    service_name: 'OrderSvc',
                    raw_service_name: 'OrderSvc',
                    endpoints: ['tcp://127.0.0.1:9005'],
                    transport: 'TCP',
                    server_pids: [2001],
                    instance_count: 1,
                    is_multi_host: false,
                    subscriber_count: 0,
                    proto_match_status: 'UNMATCHED',
                    claim_status: 'UNCLAIMED',
                  },
                ],
                subscriptions: [],
              },
            ]}
            remoteLdcProcesses={[]}
            scopeTab="local"
            onChangeScopeTab={() => {}}
            searchQuery="OrderSvc"
            onChangeSearchQuery={() => {}}
            agentId={99}
            agentScope="SHARED"
          />
        </ModuleUserProvider>
      </StaticRouter>
    );

    expect(html).toContain(
      'href="/contract/agents?scope=SHARED&amp;agent_id=99&amp;process_id=601"'
    );
    expect(html).toContain(
      'href="/contract/proto-catalog?catalog_view=inbox&amp;kind=UNCLAIMED&amp;arch_process_id=501"'
    );
    expect(html).toContain(
      'href="/contract/proto-catalog?catalog_view=inbox&amp;kind=UNCLAIMED&amp;arch_process_id=501&amp;search=OrderSvc"'
    );
  });
});

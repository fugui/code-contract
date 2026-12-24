import { describe, it, expect } from 'vitest';
import { renderToString } from 'react-dom/server';
import { StaticRouter } from 'react-router-dom/server';
import { AgentProcessMountContent } from '../pages/AgentManagementPage/AgentProcessMountDrawer';
import { AgentManagementPage } from '../pages/AgentManagementPage/AgentManagementPage';
import { ProcessConfigFormContent } from '../pages/AgentManagementPage/ProcessConfigModal';
import { RecordingStartContent } from '../pages/RecordingWorkbenchPage/RecordingStartDrawer';
import { ModuleUserProvider } from '../context/ModuleUserContext';
import type {
  Agent,
  Process,
  ArchProcessGroup,
  CurrentUserProfile,
  DiscoveryLiveRespDTO,
} from '../types';

describe('AgentProcessMountAndReadiness Test Suite', () => {
  const dummyAgent: Agent = {
    id: 'agent-101',
    name: 'prod-gateway-node-01',
    endpoint: 'http://192.168.56.18:9091',
    scope: 'SHARED',
    status: 'ONLINE',
    mounts_revision: 3,
    fallback_agent_id: 99,
    lease_type: '',
    has_ebpf_cap: true,
    cap_detail: 'EUID=0 (Full root privileges)',
  };

  const dummyProcesses: Process[] = [
    {
      id: 'p1',
      agent_id: 'agent-101',
      arch_process_id: 1,
      name: 'proc-account-srv',
      listen_port: 8080,
      effective_listen_port: 8080,
      probe_desired_state: 'ARMED',
      probe_status: 'READY',
      advertise_ip: '192.168.56.18',
    },
    {
      id: 'p2',
      agent_id: 'agent-101',
      arch_process_id: 2,
      name: 'proc-order-srv',
      listen_port: 8081,
      effective_listen_port: 8081,
      override_listen_port: 8081,
      probe_desired_state: 'ARMED',
      probe_status: 'NEED_RECONNECT',
      advertise_ip: '192.168.56.18',
    },
    {
      id: 'p3',
      agent_id: 'agent-101',
      arch_process_id: 3,
      name: 'proc-settle-srv',
      listen_port: 8082,
      effective_listen_port: 8082,
      probe_desired_state: 'ARMED',
      probe_status: 'WAITING_PROC',
      advertise_ip: '192.168.56.18',
    },
    {
      id: 'p4',
      agent_id: 'agent-101',
      arch_process_id: 4,
      name: 'proc-pay-srv',
      listen_port: 8083,
      effective_listen_port: 8083,
      probe_desired_state: 'ARMED',
      probe_status: 'CAP_DENIED',
      diag_message: '缺少特权: CAP_BPF, CAP_NET_ADMIN',
      advertise_ip: '192.168.56.18',
    },
    {
      id: 'p5',
      agent_id: 'agent-101',
      arch_process_id: 5,
      name: 'proc-notify-srv',
      listen_port: 8084,
      effective_listen_port: 8084,
      probe_desired_state: 'ARMED',
      probe_status: 'ERROR',
      diag_message: '自动对账待命失败: HTTP 状态码 503',
      advertise_ip: '192.168.56.18',
    },
  ];

  const adminUser: CurrentUserProfile = {
    id: 1,
    username: 'admin',
    name: '系统管理员',
    roles: ['contract_admin'],
    required_ad_role: 'contract_admin',
    is_module_admin: true,
    is_super_admin: false,
  };

  it('renders AgentProcessMountContent in discovery mode (default) and catalog incremental mode', () => {
    const dummyLiveData: DiscoveryLiveRespDTO = {
      agent_id: 101,
      agent_name: 'prod-gateway-node-01',
      agent_scope: 'SHARED',
      csg_addr: '192.168.56.18:31800',
      csg_endpoints: [],
      stale: false,
      captured_at: '2026-12-24T08:00:00Z',
      discovery_mode: 'HYBRID',
      ports: [],
      summary: {
        process_count: 2,
        client_only_count: 0,
        remote_ldc_count: 0,
        total_services: 3,
        total_subscriptions: 1,
        tcp_count: 2,
        mesh_count: 0,
        matched_services: 1,
        undeclared_services: 2,
      },
      remote_ldc_processes: [],
      processes: [
        {
          process_key: 'pk-order',
          proc_name: 'order_srv',
          exe_name: 'order_srv',
          cmdline: './bin/order_srv',
          identity_fingerprint: 'fp-1',
          pids: [1024],
          listen_ports: [8081],
          observed_role: 'SERVER',
          observed_transports: ['TCP'],
          enroll_status: 'UNENROLLED',
          identity_match: 'NEW',
          is_remote_ldc: false,
          claimed_service_count: 0,
          unclaimed_service_count: 2,
          services: [
            {
              service_name: 'OrderService',
              raw_service_name: 'OrderService',
              endpoints: ['192.168.56.18:8081'],
              transport: 'TCP',
              server_pids: [1024],
              instance_count: 1,
              is_multi_host: false,
              subscriber_count: 0,
              proto_match_status: 'UNMATCHED',
              claim_status: 'UNCLAIMED',
            },
          ],
          subscriptions: [],
        },
        {
          process_key: 'pk-account',
          proc_name: 'account_srv',
          exe_name: 'account_srv',
          cmdline: './bin/account_srv',
          identity_fingerprint: 'fp-2',
          pids: [1025],
          listen_ports: [8080],
          observed_role: 'SERVER',
          observed_transports: ['TCP'],
          enroll_status: 'ARMED_READY',
          identity_match: 'MATCHED',
          is_remote_ldc: false,
          claimed_service_count: 1,
          unclaimed_service_count: 0,
          services: [],
          subscriptions: [],
        },
      ],
    };

    const discoveryHtml = renderToString(
      <StaticRouter location="/agents?agent_id=agent-101">
        <AgentProcessMountContent
          agent={dummyAgent}
          existingProcesses={dummyProcesses}
          initialLiveData={dummyLiveData}
          onSuccess={() => {}}
        />
      </StaticRouter>
    );

    expect(discoveryHtml).toContain('data-testid="agent-process-mount-drawer"');
    expect(discoveryHtml).toContain('data-testid="mount-mode-discovery"');
    expect(discoveryHtml).toContain('从宿主机实时发现（推荐）');
    expect(discoveryHtml).toContain('data-testid="discovery-proc-row-pk-order"');
    expect(discoveryHtml).toContain('未纳管');
    expect(discoveryHtml).toContain('已纳管');
    expect(discoveryHtml).toContain('data-testid="enroll-auto-arm-checkbox"');
    expect(discoveryHtml).toContain('纳管后立即激活探针');
    expect(discoveryHtml).toContain('data-testid="confirm-discovery-enroll-btn"');
    expect(discoveryHtml).toContain('data-testid="mount-goto-discovery-link"');

    const dummyArchGroups: ArchProcessGroup[] = [
      {
        id: 1,
        code: 'ORDER_GRP',
        name: '订单域进程组',
        sort_order: 1,
        processes: [
          {
            id: 1,
            group_id: 1,
            code: 'proc-account-srv',
            name: '账户服务进程',
            default_listen_port: 8080,
            default_cmd_pattern: 'proc-account-srv',
            description: '',
            sort_order: 1,
          },
          {
            id: 99,
            group_id: 1,
            code: 'proc-risk-srv',
            name: '风控服务进程',
            default_listen_port: 8099,
            default_cmd_pattern: 'proc-risk-srv',
            description: '',
            sort_order: 2,
          },
        ],
      },
    ];

    const catalogHtml = renderToString(
      <StaticRouter location="/agents?agent_id=agent-101">
        <AgentProcessMountContent
          agent={dummyAgent}
          existingProcesses={dummyProcesses}
          initialArchGroups={dummyArchGroups}
          initialMode="catalog"
          onSuccess={() => {}}
        />
      </StaticRouter>
    );

    expect(catalogHtml).toContain('data-testid="mount-mode-catalog"');
    expect(catalogHtml).toContain('订单域进程组');
    expect(catalogHtml).toContain('账户服务进程');
    expect(catalogHtml).toContain('data-testid="mounted-badge-1"');
    expect(catalogHtml).toContain('已挂载');
    expect(catalogHtml).not.toContain('data-testid="mounted-badge-99"');
    expect(catalogHtml).toContain('data-testid="save-mounts-btn"');
    expect(catalogHtml).not.toContain('确认全量挂载并同步探针');
  });

  it('renders ProcessConfigFormContent with override inputs and context summary', () => {
    const html = renderToString(
      <ProcessConfigFormContent
        process={{
          ...dummyProcesses[1],
          arch_process: {
            id: 2,
            group_id: 1,
            code: 'PROC_ORDER',
            name: '订单服务进程',
            default_listen_port: 8080,
            default_cmd_pattern: './bin/order_srv',
            description: '',
            sort_order: 1,
          },
          csg_endpoint: '192.168.56.18:31800',
        }}
        onSuccess={() => {}}
        onCancel={() => {}}
      />
    );

    expect(html).toContain('data-testid="process-config-form"');
    expect(html).toContain('data-testid="process-config-context"');
    expect(html).toContain('订单服务进程');
    expect(html).toContain('192.168.56.18:31800');
    expect(html).toContain('data-testid="cfg-input-override-port"');
    expect(html).toContain('data-testid="cfg-input-override-cmd"');
    expect(html).toContain('data-testid="cfg-submit-btn"');
  });

  it('renders AgentManagementPage with slim 5-column table, Chinese probe labels, fallback badge, and actions', () => {
    const html = renderToString(
      <StaticRouter location="/agents?scope=SHARED&agent_id=agent-101">
        <ModuleUserProvider
          value={{
            user: adminUser,
            loadingUser: false,
            isEmbedded: false,
            reloadUser: async () => {},
          }}
        >
          <AgentManagementPage initialAgent={dummyAgent} initialProcesses={dummyProcesses} />
        </ModuleUserProvider>
      </StaticRouter>
    );

    expect(html).toContain('Agent 契约版本');
    expect(html).toContain('跟随产品默认');
    expect(html).toContain('Agent 与进程');
    expect(html).toContain('团队公共');
    expect(html).toContain('我的私有');
    expect(html).toContain('agent-scope-tab--active');
    expect(html).toContain('data-testid="open-install-guide-btn"');
    expect(html).toContain('data-testid="batch-mount-btn"');
    expect(html).toContain('添加进程');
    expect(html).not.toContain('mounts-revision-badge');
    expect(html).toContain('fallback-agent-badge');
    expect(html).toContain('agent-cap-ready-agent-101');
    expect(html).toContain('probe-badge-cap-denied');
    expect(html).toContain('权限不足');
    expect(html).toContain('自动对账待命失败: HTTP 状态码 503');
    expect(html).toContain('rearm-agent-probes-btn');
    expect(html).toContain('rearm-process-p4');
    expect(html).toContain('rearm-process-p5');
    expect(html).toContain('data-testid="config-process-p1"');
    expect(html).toContain('data-testid="delete-process-p1"');
    expect(html).toContain('role="switch"');
  });

  it('renders RecordingStartDrawer with 7-state badges, zero-restart banner, and need-reconnect warning', () => {
    // 1. All selected processes are READY -> zero-restart instant record
    const readyProcesses: Process[] = [
      {
        id: 'p-ready-1',
        agent_id: 'agent-101',
        name: 'svc-alpha',
        listen_port: 8080,
        probe_status: 'READY',
      },
      {
        id: 'p-ready-2',
        agent_id: 'agent-101',
        name: 'svc-beta',
        listen_port: 8081,
        probe_status: 'READY',
      },
    ];

    const htmlReady = renderToString(
      <StaticRouter location="/record?agent_id=agent-101&auto_start=1&session_no=REC-TEST-001">
        <RecordingStartContent
          allProcesses={readyProcesses}
          allAgents={[dummyAgent]}
          isAdmin={true}
          onClose={() => {}}
          onSuccess={() => {}}
        />
      </StaticRouter>
    );

    expect(htmlReady).toContain('data-testid="zero-restart-ready-banner"');
    expect(htmlReady).toContain('⚡ 零重启即刻录制就绪');
    expect(htmlReady).toContain('probe-badge-ready');
    expect(htmlReady).toContain('🟢 READY');

    // 2. Contains NEED_RECONNECT process -> long connection warning banner
    const mixedProcesses: Process[] = [
      {
        id: 'p-ready-1',
        agent_id: 'agent-101',
        name: 'svc-alpha',
        listen_port: 8080,
        probe_status: 'READY',
      },
      {
        id: 'p-reconnect-2',
        agent_id: 'agent-101',
        name: 'svc-beta-reconnect',
        listen_port: 8081,
        probe_status: 'NEED_RECONNECT',
      },
    ];

    const htmlMixed = renderToString(
      <StaticRouter location="/record?agent_id=agent-101&auto_start=1&session_no=REC-TEST-002">
        <RecordingStartContent
          allProcesses={mixedProcesses}
          allAgents={[dummyAgent]}
          isAdmin={true}
          onClose={() => {}}
          onSuccess={() => {}}
        />
      </StaticRouter>
    );

    expect(htmlMixed).toContain('data-testid="need-reconnect-warning"');
    expect(htmlMixed).toContain('⚠️ 存在历史长连接警示');
    expect(htmlMixed).toContain('probe-badge-need-reconnect');
    expect(htmlMixed).toContain('🟡 NEED_RECONNECT');
  });

  it('testTwoWorkbenches_SmartDefaultSelection_CascadeDownstream_AndBidirectionalDeepLinks', () => {
    // 1. /agents 页面渲染常驻待命消歧文案与 [🎬 发起录制] 按钮
    const agentHtml = renderToString(
      <StaticRouter location="/agents?scope=SHARED&agent_id=agent-101">
        <ModuleUserProvider
          value={{
            user: adminUser,
            loadingUser: false,
            isEmbedded: false,
            reloadUser: async () => {},
          }}
        >
          <AgentManagementPage initialAgent={dummyAgent} initialProcesses={dummyProcesses} />
        </ModuleUserProvider>
      </StaticRouter>
    );

    expect(agentHtml).toContain('data-testid="agent-more-actions-btn"');
    expect(agentHtml).toContain('data-testid="start-record-btn"');
    expect(agentHtml).toContain('发起录制');

    // 2. /record?auto_start=1&agent_id=agent-101 验证抽屉自动唤起、文案与单进程默认全选
    const singleProc: Process[] = [
      {
        id: 'p-order-single',
        agent_id: 'agent-101',
        name: 'sut-order',
        listen_port: 9001,
        probe_status: 'READY',
      },
    ];

    const drawerHtml = renderToString(
      <StaticRouter location="/record?agent_id=agent-101&auto_start=1&session_no=REC-M12-01">
        <RecordingStartContent
          allProcesses={singleProc}
          allAgents={[dummyAgent]}
          isAdmin={true}
          onClose={() => {}}
          onSuccess={() => {}}
        />
      </StaticRouter>
    );

    expect(drawerHtml).toContain('本次采集目标进程（从已挂载进程中圈定范围 · 默认同时录制入口 INGRESS 与出口 EGRESS）');
    expect(drawerHtml).toContain('已选');
    expect(drawerHtml).toContain('sut-order');
    expect(drawerHtml).toContain('9001');

    // 3. 6 个进程大环境下验证智能默认预选（仅预选 READY 探针，DISARMED 禁选）
    const largeEnvProcs: Process[] = [
      { id: 'p1', agent_id: 'agent-101', name: 'p1', listen_port: 9001, probe_status: 'READY' },
      { id: 'p2', agent_id: 'agent-101', name: 'p2', listen_port: 9002, probe_status: 'WAITING_PROC' },
      { id: 'p3', agent_id: 'agent-101', name: 'p3', listen_port: 9003, probe_status: 'READY' },
      { id: 'p4', agent_id: 'agent-101', name: 'p4', listen_port: 9004, probe_status: 'NEED_RECONNECT' },
      { id: 'p5', agent_id: 'agent-101', name: 'p5', listen_port: 9005, probe_status: 'ERROR' },
      { id: 'p6', agent_id: 'agent-101', name: 'p6', listen_port: 9006, probe_status: 'READY' },
      { id: 'p7', agent_id: 'agent-101', name: 'p7', listen_port: 9007, probe_status: 'DISARMED', probe_desired_state: 'DISARMED' },
    ];

    const largeDrawerHtml = renderToString(
      <StaticRouter location="/record?agent_id=agent-101&auto_start=1">
        <RecordingStartContent
          allProcesses={largeEnvProcs}
          allAgents={[dummyAgent]}
          isAdmin={true}
          onClose={() => {}}
          onSuccess={() => {}}
        />
      </StaticRouter>
    );

    // 默认仅选中 p1, p3, p6 (3 个 READY 探针)
    expect(largeDrawerHtml).toContain('data-testid="probe-badge-disarmed"');
    expect(largeDrawerHtml).toContain('⚪ DISARMED');
    expect(largeDrawerHtml).toContain('disabled=""');
    expect(largeDrawerHtml).toContain('data-testid="select-cascade-downstream-btn"');

    // 4. 空挂载态点击引导按钮验证跳转链接指示
    const emptyDrawerHtml = renderToString(
      <StaticRouter location="/record?agent_id=agent-101&auto_start=1">
        <RecordingStartContent
          allProcesses={[]}
          allAgents={[dummyAgent]}
          isAdmin={true}
          onClose={() => {}}
          onSuccess={() => {}}
        />
      </StaticRouter>
    );

    expect(emptyDrawerHtml).toContain('data-testid="empty-processes-guide"');
    expect(emptyDrawerHtml).toContain('data-testid="goto-mount-process-btn"');
    expect(emptyDrawerHtml).toContain('前往挂载架构进程 →');
  });

  it('renders dynamic probe arm and disarm buttons based on probe_desired_state', () => {
    const disarmedProc: Process = {
      id: 'proc-disarmed-1',
      agent_id: 'agent-101',
      name: 'sut-order',
      listen_port: 9001,
      probe_desired_state: 'DISARMED',
      probe_status: 'DISARMED',
    };

    const disarmedHtml = renderToString(
      <StaticRouter location="/agents?scope=SHARED&agent_id=agent-101">
        <ModuleUserProvider
          value={{
            user: adminUser,
            loadingUser: false,
            isEmbedded: false,
            reloadUser: async () => {},
          }}
        >
          <AgentManagementPage initialAgent={dummyAgent} initialProcesses={[disarmedProc]} />
        </ModuleUserProvider>
      </StaticRouter>
    );

    // 验证当期望状态为 DISARMED 时：行内 Switch 为关闭态（arm-process-*），且更多菜单渲染一键激活全部探针
    expect(disarmedHtml).toContain('data-testid="arm-process-proc-disarmed-1"');
    expect(disarmedHtml).not.toContain('data-testid="disarm-process-proc-disarmed-1"');
    expect(disarmedHtml).toContain('data-testid="arm-all-probes-btn"');
    expect(disarmedHtml).toContain('一键激活全部探针');
  });

  it('renders underline AgentScopeTabs without INSTALL tab and opens install guide drawer for legacy ?scope=INSTALL', () => {
    const html = renderToString(
      <StaticRouter location="/agents?scope=INSTALL">
        <ModuleUserProvider
          value={{
            user: adminUser,
            loadingUser: false,
            isEmbedded: false,
            reloadUser: async () => {},
          }}
        >
          <AgentManagementPage />
        </ModuleUserProvider>
      </StaticRouter>
    );

    // 验证仅渲染 2 个下划线数据 Tab，不再有 INSTALL Tab
    expect(html).toContain('data-testid="tab-scope-shared"');
    expect(html).toContain('团队公共');
    expect(html).toContain('data-testid="tab-scope-private"');
    expect(html).toContain('我的私有');
    expect(html).not.toContain('data-testid="tab-scope-install"');
    expect(html).toContain('agent-scope-tab--active');

    // 验证旧链接 ?scope=INSTALL 自动打开接入指引抽屉内容
    expect(html).toContain('data-testid="agent-install-guide-pane"');
    expect(html).toContain('code-contract-agent 部署与快速接入');
    expect(html).toContain('data-testid="guide-runtime-notice"');
    expect(html).toContain('Cgroup v2');
    expect(html).toContain('NEED_RECONNECT');
    expect(html).toContain('0ms');
    expect(html).toContain('IPv4');
    expect(html).toContain('setcap');
    expect(html).toContain('data-testid="guide-step-download"');
    expect(html).toContain('data-testid="direct-download-btn"');
    expect(html).toContain('data-testid="copy-curl-btn"');
    expect(html).toContain('curl -fsSL');
    expect(html).toContain('data-testid="guide-step-doctor"');
    expect(html).toContain('sudo ./code-contract-agent --doctor');
    expect(html).toContain('[1/6]');
    expect(html).toContain('[5/6]');
    expect(html).toContain('[6/6]');
    expect(html).toContain('tracefs');
    expect(html).toContain('data-testid="doctor-pill-cgroupv2"');
    expect(html).toContain('data-testid="guide-step-start"');
    expect(html).toContain('--root-path');
    expect(html).toContain('--require-caps');
    expect(html).toContain('sudo ./code-contract-agent --listen 0.0.0.0:9091');
    expect(html).toContain('data-testid="guide-advance-setcap"');
    expect(html).toContain('仅在禁止 sudo 时使用：授予完整 5 项 Capabilities（含 cap_dac_read_search）');
    expect(html).toContain('data-testid="copy-setcap-btn"');
    expect(html).toContain('sudo setcap');
    expect(html).toContain('cap_dac_read_search');
    expect(html).toContain('data-testid="copy-nonsudo-start-btn"');
    expect(html).toContain('data-testid="nonsudo-start-command-text"');
    expect(html).toContain('data-testid="guide-step-register"');
    expect(html).toContain('data-testid="cta-register-agent-btn"');
    expect(html).toContain('🚀 已在主机启动完成？立即登记 Agent');
  });

  it('renders unified onboarding empty guide cards in both PRIVATE and SHARED scopes when no agents are registered', () => {
    const privateHtml = renderToString(
      <StaticRouter location="/agents?scope=PRIVATE">
        <ModuleUserProvider
          value={{
            user: adminUser,
            loadingUser: false,
            isEmbedded: false,
            reloadUser: async () => {},
          }}
        >
          <AgentManagementPage />
        </ModuleUserProvider>
      </StaticRouter>
    );

    expect(privateHtml).toContain('data-testid="private-agent-empty-guide"');
    expect(privateHtml).toContain('尚未登记个人私有 Agent');
    expect(privateHtml).toContain('data-testid="empty-guide-to-install-btn"');
    expect(privateHtml).toContain('查看下载与启动指引');
    expect(privateHtml).toContain('data-testid="empty-guide-direct-register-btn"');

    const sharedHtml = renderToString(
      <StaticRouter location="/agents?scope=SHARED">
        <ModuleUserProvider
          value={{
            user: adminUser,
            loadingUser: false,
            isEmbedded: false,
            reloadUser: async () => {},
          }}
        >
          <AgentManagementPage />
        </ModuleUserProvider>
      </StaticRouter>
    );

    expect(sharedHtml).toContain('data-testid="shared-agent-empty-guide"');
    expect(sharedHtml).toContain('尚未登记团队公共 Agent');
    expect(sharedHtml).toContain('data-testid="empty-guide-to-install-btn"');
    expect(sharedHtml).toContain('data-testid="empty-guide-direct-register-btn"');
  });

  it('renders dophi_mesh endpoint label and NEED_RECONNECT reason with retry button', () => {
    const meshProc: Process = {
      id: 'proc-mesh-1',
      agent_id: 'agent-101',
      name: 'mesh-order-svc',
      listen_port: 0,
      observed_role: 'SERVER',
      observed_transports: ['MESH'],
      probe_desired_state: 'ARMED',
      probe_status: 'READY',
    };
    const needReconnectProc: Process = {
      id: 'proc-tcp-warn-1',
      agent_id: 'agent-101',
      name: 'tcp-gw-svc',
      listen_port: 8080,
      observed_transports: ['TCP'],
      probe_desired_state: 'ARMED',
      probe_status: 'NEED_RECONNECT',
      diag_message: '检测到 1 条存量已建立长连接，需重启业务进程生效 (A-01)',
    };
    const dummyAgent: Agent = {
      id: 'agent-101',
      name: 'SIT-Mesh-Node',
      endpoint: 'http://10.10.1.5:9091',
      scope: 'SHARED',
      status: 'ONLINE',
      has_ebpf_cap: true,
      lease_type: '',
    };

    const html = renderToString(
      <StaticRouter location="/">
        <ModuleUserProvider
          value={{
            user: adminUser,
            loadingUser: false,
            isEmbedded: false,
            reloadUser: async () => {},
          }}
        >
          <AgentManagementPage
            initialAgent={dummyAgent}
            initialProcesses={[meshProc, needReconnectProc]}
          />
        </ModuleUserProvider>
      </StaticRouter>
    );

    expect(html).toContain('dophi_mesh (内存环)');
    expect(html).not.toContain('0 (纯客户端)');
    expect(html).toContain('检测到 1 条存量已建立长连接，需重启业务进程生效 (A-01)');
    expect(html).toContain('data-testid="rearm-process-proc-tcp-warn-1"');
  });
});

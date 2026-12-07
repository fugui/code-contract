import type { ReactNode } from 'react';
import { describe, expect, it, vi } from 'vitest';
import { renderToString } from 'react-dom/server';
import { MemoryRouter } from 'react-router-dom';
import { ToastProvider } from '@code/common';

vi.mock('@code/common', async () => {
  const actual = await vi.importActual<typeof import('@code/common')>('@code/common');
  return {
    ...actual,
    Modal: ({
      open,
      title,
      children,
      footer,
    }: {
      open?: boolean;
      title?: ReactNode;
      children?: ReactNode;
      footer?: ReactNode;
    }) => (open ? <div data-testid="ssr-modal">{title}{children}{footer}</div> : null),
    Drawer: ({
      open,
      children,
      footer,
    }: {
      open?: boolean;
      children?: ReactNode;
      footer?: ReactNode;
    }) => (open ? <div data-testid="ssr-drawer">{children}{footer}</div> : null),
  };
});

import { ModuleUserProvider } from '../context/ModuleUserContext';
import { AgentEnvironmentSelect } from '../components/AgentEnvironmentSelect';
import { GoldenSuiteExecuteModal } from '../pages/GoldenSuitesWorkbenchPage/GoldenSuiteExecuteModal';
import { ReplayTaskCreatorModal } from '../pages/ReplayWorkbenchPage/ReplayTaskCreatorModal';
import { SinglePacketReplayContent } from '../pages/CallChainWorkbenchPage/SinglePacketReplayDrawer';
import { AgentManagementPage } from '../pages/AgentManagementPage/AgentManagementPage';
import { ReplayReportDrawer } from '../pages/ReplayWorkbenchPage/ReplayReportDrawer/ReplayReportDrawer';
import type {
  Agent,
  CurrentUserProfile,
  GoldenSuite,
  Process,
  RecordingSession,
  ReplayTask,
  RpcRecordSummary,
} from '../types';

describe('ADR-37 Phase 1 (M62): 多租户环境模型、下拉选择与 D5 提升字段展示', () => {
  const sharedAgent: Agent = {
    id: '10',
    name: 'host-a-shared',
    endpoint: 'http://198.51.100.10:9091',
    scope: 'SHARED',
    status: 'ONLINE',
    lease_type: '',
  };

  const multiTenantProcesses: Process[] = [
    {
      id: '101',
      agent_id: '10',
      arch_process_id: '501',
      name: 'OrderSrv (root)',
      listen_ip: '198.51.100.10',
      listen_port: 10053,
      effective_listen_port: 10053,
      csg_endpoint: '198.51.100.10:31800',
      probe_desired_state: 'ARMED',
      probe_status: 'READY',
    },
    {
      id: '102',
      agent_id: '10',
      arch_process_id: '501',
      name: 'OrderSrv (tenant-a)',
      listen_ip: '198.51.100.10',
      listen_port: 17278,
      effective_listen_port: 17278,
      csg_endpoint: '198.51.100.10:31806',
      probe_desired_state: 'ARMED',
      probe_status: 'READY',
    },
  ];

  it('AgentEnvironmentSelect 在 SSR/离线降级时渲染目标环境输入与透传值', () => {
    const html = renderToString(
      <AgentEnvironmentSelect
        agentId="10"
        archProcessId="501"
        value="198.51.100.10:31806"
        onChange={() => {}}
      />
    );
    expect(html).toContain('目标运行环境 (CSG 控制面端点)');
    expect(html).toContain('data-testid="input-csg-addr"');
    expect(html).toContain('198.51.100.10:31806');
  });

  it('GoldenSuiteExecuteModal 渲染目标环境选择与多租户 Agent 候选', () => {
    const suite: GoldenSuite = {
      id: 901,
      code: 'GS_ORDER_37',
      name: '多租户订单回归套件',
      arch_process_id: 501,
      version: 'v1.0.0',
      status: 'ACTIVE',
      item_count: 3,
    };

    const html = renderToString(
      <ToastProvider>
        <GoldenSuiteExecuteModal
          open={true}
          onClose={() => {}}
          suite={suite}
          allAgents={[sharedAgent]}
          allProcesses={multiTenantProcesses}
        />
      </ToastProvider>
    );

    expect(html).toContain('发起黄金契约套件脱机回归');
    expect(html).toContain('host-a-shared');
    expect(html).toContain('目标运行环境 (CSG 控制面端点 csg_addr，经主控代理)');
    expect(html).toContain('data-testid="input-suite-csg-addr"');
  });

  it('ReplayTaskCreatorModal 在目标进程下拉中显示环境标识并渲染 CSG 环境控件', () => {
    const session: RecordingSession = {
      id: '77',
      session_no: 'REC_NO_77',
      name: 'REC_ADR37_01',
      scope: 'SHARED',
      status: 'COMPLETED',
      target_process_ids: ['101', '102'],
      leased_agent_ids: ['10'],
      max_duration_sec: 60,
      max_frames: 1000,
      captured_frames: 10,
      process_snapshots: [
        { process_id: 101, arch_process_id: 501, name: 'OrderSrv (root)' },
        { process_id: 102, arch_process_id: 501, name: 'OrderSrv (tenant-a)' },
      ],
    };

    const html = renderToString(
      <ToastProvider>
        <ReplayTaskCreatorModal
          open={true}
          onClose={() => {}}
          sessions={[session]}
          processes={multiTenantProcesses}
          onSuccess={() => {}}
          defaultSessionId="77"
          defaultTargetProcessId="102"
        />
      </ToastProvider>
    );

    expect(html).toContain('data-testid="select-target-process"');
    expect(html).toContain('[环境: 198.51.100.10:31806]');
    expect(html).toContain('data-testid="input-csg-addr"');
  });

  it('SinglePacketReplayContent 渲染目标进程环境标签与 AgentEnvironmentSelect', () => {
    const record: RpcRecordSummary = {
      id: 'rec-3701',
      session_id: '77',
      process_id: '101',
      arch_process_id: '501',
      direction: 'INGRESS',
      exchange_type: 'UNARY',
      sno: '20001',
      service_name: 'order.OrderService',
      operation: 'CreateOrder',
      latency_us: 800,
      status_code: 0,
      decode_status: 'SUCCESS',
      dst_module_name: 'M-Order',
      src_module_name: 'M-Gateway',
      is_replayable: true,
      captured_at: '2026-12-07T08:00:00Z',
    };

    const html = renderToString(
      <SinglePacketReplayContent
        record={record}
        allProcesses={multiTenantProcesses}
        allAgents={[sharedAgent]}
      />
    );

    expect(html).toContain('data-testid="select-target-process"');
    expect(html).toContain('[环境: 198.51.100.10:31806]');
    expect(html).toContain('data-testid="input-single-replay-csg-addr"');
  });

  it('AgentManagementPage 展示 csg_endpoint 徽标、listen_ip:port 与多端点过滤器', () => {
    const adminUser: CurrentUserProfile = {
      id: 1,
      username: 'admin',
      name: 'Admin',
      roles: ['contract_admin'],
      required_ad_role: 'contract_admin',
      is_module_admin: true,
      is_super_admin: true,
    };

    const html = renderToString(
      <MemoryRouter initialEntries={['/agents?agent_id=10']}>
        <ModuleUserProvider
          value={{
            user: adminUser,
            loadingUser: false,
            isEmbedded: false,
            reloadUser: async () => {},
          }}
        >
          <ToastProvider>
            <AgentManagementPage
              initialAgent={sharedAgent}
              initialProcesses={multiTenantProcesses}
            />
          </ToastProvider>
        </ModuleUserProvider>
      </MemoryRouter>
    );

    expect(html).toContain('data-testid="proc-csg-env-101"');
    expect(html).toContain('198.51.100.10:31800');
    expect(html).toContain('data-testid="proc-csg-env-102"');
    expect(html).toContain('198.51.100.10:31806');
    expect(html).toContain('data-testid="agent-processes-csg-filter"');
    expect(html).toContain('198.51.100.10:17278');
  });

  it('ReplayReportDrawer 展示 D5 提升字段（解析环境/来源/实测拨号）与拨号适配提示', () => {
    const task: ReplayTask = {
      id: '888',
      task_no: 'REP_ADR37_D5',
      name: '多租户拨号审计报告',
      target_process_id: '102',
      agent_id: '10',
      lifecycle_state: 'COMPLETED',
      result_status: 'PASS',
      total_requests: 1,
      passed_requests: 1,
      failed_requests: 0,
      mock_miss_requests: 0,
      timeout_requests: 0,
      error_requests: 0,
      csg_strategy: 'PASSTHROUGH',
      resolved_csg_endpoint: '198.51.100.10:31806',
      resolve_source: 'CSG_SUB',
      resolved_dial_addr: '198.51.100.10:17278',
      resolved_transport: 'TCP',
      resolved_pid: 20301,
      registered_dial_addr: '198.51.100.10:10053',
      dial_target_adapted: true,
    };

    const html = renderToString(
      <ToastProvider>
        <ReplayReportDrawer
          open={true}
          onClose={() => {}}
          task={task}
        />
      </ToastProvider>
    );

    expect(html).toContain('data-testid="replay-report-resolved-csg"');
    expect(html).toContain('198.51.100.10:31806');
    expect(html).toContain('data-testid="replay-report-resolve-source"');
    expect(html).toContain('CSG_SUB');
    expect(html).toContain('data-testid="replay-report-resolved-dial"');
    expect(html).toContain('198.51.100.10:17278');
    expect(html).toContain('data-testid="replay-report-adapted-banner"');
    expect(html).toContain('已自动适配拨号目标');
  });
});

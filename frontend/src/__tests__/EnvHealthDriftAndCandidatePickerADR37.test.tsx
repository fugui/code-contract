import type { ReactNode } from 'react';
import { describe, expect, it, vi } from 'vitest';
import { renderToString } from 'react-dom/server';
import { StaticRouter } from 'react-router-dom/server';
import { ConfirmProvider, ToastProvider } from '@code/common';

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
      title,
      children,
      footer,
    }: {
      open?: boolean;
      title?: ReactNode;
      children?: ReactNode;
      footer?: ReactNode;
    }) => (open ? <div data-testid="ssr-drawer">{title}{children}{footer}</div> : null),
  };
});

import { ModuleUserProvider } from '../context/ModuleUserContext';
import { AmbiguousTargetCandidatePicker } from '../components/AmbiguousTargetCandidatePicker';
import { GoldenSuiteExecuteModal } from '../pages/GoldenSuitesWorkbenchPage/GoldenSuiteExecuteModal';
import { ReplayTaskCreatorModal } from '../pages/ReplayWorkbenchPage/ReplayTaskCreatorModal';
import { SinglePacketReplayContent } from '../pages/CallChainWorkbenchPage/SinglePacketReplayDrawer';
import { AgentManagementPage } from '../pages/AgentManagementPage/AgentManagementPage';
import { DiscoverySnapshotDiffDrawer } from '../pages/DiscoveryWorkbenchPage/DiscoverySnapshotDiffDrawer';
import {
  candidateToDialAddr,
  extractAmbiguousTargetPayload,
  type Agent,
  type AgentEnvDriftEvent,
  type AgentEnvironment,
  type AmbiguousTargetErrorPayload,
  type CurrentUserProfile,
  type DiscoverySnapshotSummaryDTO,
  type GoldenSuite,
  type Process,
  type RecordingSession,
  type RpcRecordSummary,
} from '../types';

describe('ADR-37 Phase 2 (M63): 环境健康徽标、漂移事件流、快照环境分组与多实例候选选择器', () => {
  const ambigPayload: AmbiguousTargetErrorPayload = {
    code: 'AMBIGUOUS_TARGET',
    error: '存在 2 个同名服务实例，请指定具体候选地址',
    candidates: [
      {
        service_name: 'BizService-BizService-1',
        dial_addr: '198.51.100.10:17278',
        transport: 'TCP',
        pid: 20301,
        proc_name: 'BizProc-1',
        work_dir: '/home/tenant-a/SW',
      },
      {
        service_name: 'BizService-BizService-2',
        raw_addr: 'tcp://ipv4:198.51.100.10:17279',
        transport: 'TCP',
        pid: 20302,
        proc_name: 'BizProc-2',
        work_dir: '/home/tenant-a/SW',
      },
    ],
  };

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
      probe_status: 'NEED_RECONNECT',
    },
  ];

  it('extractAmbiguousTargetPayload 与 candidateToDialAddr 精确解析 409 候选载荷', () => {
    const wrappedErr = {
      status: 409,
      data: ambigPayload,
    };
    const parsed = extractAmbiguousTargetPayload(wrappedErr);
    expect(parsed?.candidates.length).toBe(2);
    expect(candidateToDialAddr(ambigPayload.candidates[0])).toBe('198.51.100.10:17278');
    expect(candidateToDialAddr(ambigPayload.candidates[1])).toBe('198.51.100.10:17279');
  });

  it('AmbiguousTargetCandidatePicker 与三处重放入口正确渲染多实例候选并支持一键选定重试', () => {
    const pickerHtml = renderToString(
      <AmbiguousTargetCandidatePicker
        payload={ambigPayload}
        onPickCandidate={() => {}}
      />
    );
    expect(pickerHtml).toContain('data-testid="ambiguous-target-picker"');
    expect(pickerHtml).toContain('BizService-BizService-1');
    expect(pickerHtml).toContain('198.51.100.10:17278');
    expect(pickerHtml).toContain('198.51.100.10:17279');
    expect(pickerHtml).toContain('data-testid="btn-pick-candidate-0"');
    expect(pickerHtml).toContain('data-testid="btn-pick-candidate-1"');

    const suite: GoldenSuite = {
      id: 901,
      code: 'GS_ORDER_37',
      name: '多租户订单回归套件',
      arch_process_id: 501,
      version: 'v1.0.0',
      status: 'ACTIVE',
      item_count: 2,
    };
    const suiteModalHtml = renderToString(
      <ToastProvider>
        <GoldenSuiteExecuteModal
          open={true}
          onClose={() => {}}
          suite={suite}
          allAgents={[sharedAgent]}
          allProcesses={multiTenantProcesses}
          initialAmbiguousTarget={ambigPayload}
        />
      </ToastProvider>
    );
    expect(suiteModalHtml).toContain('data-testid="ambiguous-target-picker"');
    expect(suiteModalHtml).toContain('BizService-BizService-2');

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
        { process_id: 102, arch_process_id: 501, name: 'OrderSrv (tenant-a)' },
      ],
    };
    const replayModalHtml = renderToString(
      <StaticRouter location="/">
        <ToastProvider>
          <ReplayTaskCreatorModal
            open={true}
            onClose={() => {}}
            sessions={[session]}
            processes={multiTenantProcesses}
            onSuccess={() => {}}
            defaultSessionId="77"
            defaultTargetProcessId="102"
            initialAmbiguousTarget={ambigPayload}
          />
        </ToastProvider>
      </StaticRouter>
    );
    expect(replayModalHtml).toContain('data-testid="ambiguous-target-picker"');
    expect(replayModalHtml).toContain('198.51.100.10:17278');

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
    const singleHtml = renderToString(
      <SinglePacketReplayContent
        record={record}
        allProcesses={multiTenantProcesses}
        allAgents={[sharedAgent]}
        initialAmbiguousTarget={ambigPayload}
      />
    );
    expect(singleHtml).toContain('data-testid="ambiguous-target-picker"');
    expect(singleHtml).toContain('data-testid="btn-pick-candidate-0"');
  });

  it('AgentManagementPage 展示多租户环境健康徽标、注册漂移事件流与一键重新发现按钮', () => {
    const adminUser: CurrentUserProfile = {
      id: 1,
      username: 'admin',
      name: 'Admin',
      roles: ['contract_admin'],
      required_ad_role: 'contract_admin',
      is_module_admin: true,
      is_super_admin: true,
    };

    const initialEnvs: AgentEnvironment[] = [
      {
        csg_endpoint: '198.51.100.10:31800',
        user_id_label: '0',
        display_label: '198.51.100.10:31800 · userId=0',
        is_live: true,
        mounted_count: 1,
        health_status: 'HEALTHY',
        ready_process_count: 1,
        stale_process_count: 0,
        drift_count: 0,
        mounted_processes: [],
      },
      {
        csg_endpoint: '198.51.100.10:31806',
        user_id_label: '6',
        display_label: '198.51.100.10:31806 · userId=6',
        is_live: true,
        mounted_count: 1,
        health_status: 'DRIFTED',
        ready_process_count: 0,
        stale_process_count: 1,
        drift_count: 1,
        mounted_processes: [],
      },
    ];

    const initialDrifts: AgentEnvDriftEvent[] = [
      {
        event_id: 'task-99',
        event_type: 'DIAL_TARGET_ADAPTED',
        csg_endpoint: '198.51.100.10:31806',
        registered_dial_addr: '198.51.100.10:10053',
        resolved_dial_addr: '198.51.100.10:17278',
        resolve_source: 'CSG_SUB',
        message: '已自动适配拨号目标：198.51.100.10:10053 -> 198.51.100.10:17278',
        occurred_at: '2026-12-07T08:00:00Z',
      },
    ];

    const html = renderToString(
      <StaticRouter location="/agents?agent_id=10">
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
              initialEnvironments={initialEnvs}
              initialDriftEvents={initialDrifts}
            />
          </ToastProvider>
        </ModuleUserProvider>
      </StaticRouter>
    );

    expect(html).toContain('data-testid="agent-env-health-bar"');
    expect(html).toContain('data-testid="env-health-badge-198.51.100.10:31800"');
    expect(html).toContain('健康 HEALTHY');
    expect(html).toContain('data-testid="env-health-badge-198.51.100.10:31806"');
    expect(html).toContain('存在漂移 DRIFTED');
    expect(html).toContain('data-testid="btn-rediscover-env-198.51.100.10:31806"');
    expect(html).toContain('data-testid="agent-drift-events-panel"');
    expect(html).toContain('198.51.100.10:10053');
    expect(html).toContain('198.51.100.10:17278');
  });

  it('DiscoverySnapshotDiffDrawer 按 CSG 环境分组渲染时间线快照', () => {
    const snapshots: DiscoverySnapshotSummaryDTO[] = [
      {
        id: 1,
        agent_id: 10,
        agent_name: 'host-a-shared',
        trigger_mode: 'MANUAL',
        csg_addr: '198.51.100.10:31800',
        discovery_mode: 'CROSTCP_RPCMON',
        label: 'root基线',
        is_pinned: true,
        content_hash: 'aaaa111122223333',
        redaction_version: 1,
        summary: {
          process_count: 1,
          client_only_count: 0,
          remote_ldc_count: 0,
          tcp_count: 1,
          mesh_count: 0,
          matched_services: 1,
          undeclared_services: 0,
          total_services: 1,
          total_subscriptions: 0,
        },
        created_by: 1,
        captured_at: '2026-12-07T08:00:00Z',
        created_at: '2026-12-07T08:00:00Z',
      },
      {
        id: 2,
        agent_id: 10,
        agent_name: 'host-a-shared',
        trigger_mode: 'AUTO',
        csg_addr: '198.51.100.10:31806',
        discovery_mode: 'CROSTCP_RPCMON',
        label: 'tenant-a快照',
        is_pinned: false,
        content_hash: 'bbbb444455556666',
        redaction_version: 1,
        summary: {
          process_count: 2,
          client_only_count: 0,
          remote_ldc_count: 0,
          tcp_count: 2,
          mesh_count: 0,
          matched_services: 2,
          undeclared_services: 0,
          total_services: 2,
          total_subscriptions: 1,
        },
        created_by: 1,
        captured_at: '2026-12-07T08:05:00Z',
        created_at: '2026-12-07T08:05:00Z',
      },
    ];

    const html = renderToString(
      <ConfirmProvider>
        <DiscoverySnapshotDiffDrawer
          open={true}
          onClose={() => {}}
          agent={sharedAgent}
          allAgents={[sharedAgent]}
          snapshots={snapshots}
          snapshotsTotal={2}
          page={1}
          pageSize={15}
          onPageChange={() => {}}
          onPageSizeChange={() => {}}
          loadingSnapshots={false}
          diffResult={null}
          loadingDiff={false}
          diffLeftId=""
          diffRightId=""
          diffLiveAgentId=""
          onChangeDiffTargets={() => {}}
          onRunDiff={() => {}}
          onUpdateSnapshot={async () => {}}
          onDeleteSnapshot={async () => {}}
          selectedCsgAddr="198.51.100.10:31806"
          snapshotEnvScope="all"
          onChangeSnapshotEnvScope={() => {}}
          initialGroupByEnv={true}
        />
      </ConfirmProvider>
    );

    expect(html).toContain('data-testid="snapshot-scope-all"');
    expect(html).toContain('data-testid="snapshot-scope-current"');
    expect(html).toContain('data-testid="snapshot-group-toggle"');
    expect(html).toContain('data-testid="snapshot-env-group-198.51.100.10:31800"');
    expect(html).toContain('data-testid="snapshot-env-group-198.51.100.10:31806"');
    expect(html).toContain('root基线');
    expect(html).toContain('tenant-a快照');
  });
});

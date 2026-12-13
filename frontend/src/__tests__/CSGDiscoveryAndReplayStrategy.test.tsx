import type { ReactNode } from 'react';
import { describe, expect, it, vi } from 'vitest';
import { renderToString } from 'react-dom/server';
import { StaticRouter } from 'react-router-dom/server';

vi.mock('@code/common', async () => {
  const actual = await vi.importActual<typeof import('@code/common')>('@code/common');
  return {
    ...actual,
    Modal: ({
      open,
      children,
      footer,
    }: {
      open?: boolean;
      children?: ReactNode;
      footer?: ReactNode;
    }) => (open ? <div data-testid="ssr-modal">{children}{footer}</div> : null),
  };
});
import { GoldenSuiteExecuteModal } from '../pages/GoldenSuitesWorkbenchPage/GoldenSuiteExecuteModal';
import { ReplayTaskCreatorModal } from '../pages/ReplayWorkbenchPage/ReplayTaskCreatorModal';
import { ReplayReportDrawer } from '../pages/ReplayWorkbenchPage/ReplayReportDrawer/ReplayReportDrawer';
import type {
  Agent,
  GoldenSuite,
  Process,
  RecordingSession,
  ReplayTask,
} from '../types';

describe('M28 3-Mode Simulation Console (CSG Replay Strategy & Sandbox Report)', () => {
  const dummyAgent: Agent = {
    id: '10',
    name: 'Agent-CSG-01',
    endpoint: 'http://127.0.0.1:9091',
    scope: 'SHARED',
    status: 'ONLINE',
    lease_type: '',
  };

  const dummyProcesses: Process[] = [
    {
      id: '101',
      agent_id: '10',
      name: 'order_svr',
      listen_port: 18090,
      arch_process_id: '501',
    },
  ];

  it('renders all 4 csg_strategy options in ReplayTaskCreatorModal and GoldenSuiteExecuteModal', () => {
    const dummySessions: RecordingSession[] = [
      {
        id: '11',
        session_no: 'REC_CSG_01',
        name: 'CSG 基线录制',
        scope: 'SHARED',
        status: 'COMPLETED',
        target_process_ids: ['101'],
        max_duration_sec: 300,
        max_frames: 1000,
        captured_frames: 12,
      },
    ];

    const replayModalHtml = renderToString(
      <StaticRouter location="/">
        <ReplayTaskCreatorModal
          open={true}
          onClose={() => { }}
          sessions={dummySessions}
          processes={dummyProcesses}
          onSuccess={() => { }}
        />
      </StaticRouter>
    );

    expect(replayModalHtml).toContain('select-csg-strategy');
    expect(replayModalHtml).toContain('PASSTHROUGH');
    expect(replayModalHtml).toContain('CLIENT_INJECT');
    expect(replayModalHtml).toContain('PUB_STUB');
    expect(replayModalHtml).toContain('MOCK_SERVER');
    expect(replayModalHtml).toContain('input-csg-addr');

    const dummySuite: GoldenSuite = {
      id: 77,
      code: 'GS_CSG_CORE',
      name: '核心交易回归套件',
      arch_process_id: 501,
      version: 'v1.0.0',
      status: 'ACTIVE',
      item_count: 3,
    };

    const suiteModalHtml = renderToString(
      <GoldenSuiteExecuteModal
        open={true}
        onClose={() => { }}
        suite={dummySuite}
        allAgents={[dummyAgent]}
        allProcesses={dummyProcesses}
      />
    );

    expect(suiteModalHtml).toContain('select-suite-csg-strategy');
    expect(suiteModalHtml).toContain('PASSTHROUGH');
    expect(suiteModalHtml).toContain('CLIENT_INJECT');
    expect(suiteModalHtml).toContain('PUB_STUB');
    expect(suiteModalHtml).toContain('MOCK_SERVER');
  });

  it('renders CSGSandboxReport card inside ReplayReportDrawer', () => {
    const task: ReplayTask = {
      id: '901',
      task_no: 'RPL_MOCK_01',
      name: '孤岛沙箱验收',
      session_id: '11',
      source_process_id: '101',
      target_process_id: '101',
      agent_id: '10',
      lifecycle_state: 'COMPLETED',
      result_status: 'PASS',
      total_requests: 1,
      passed_requests: 1,
      failed_requests: 0,
      mock_miss_requests: 0,
      timeout_requests: 0,
      error_requests: 0,
      csg_strategy: 'MOCK_SERVER',
      csg_sandbox_report: {
        strategy: 'MOCK_SERVER',
        mock_csg_addr: 'in-memory://mock-csg',
        sandbox_subscribed_svcs: ['LedgerServiceImpl-LedgerService'],
        mesh_rewrites: 2,
        real_csg_leak_count: 0,
        cleanup_completed: true,
      },
    };

    const drawerHtml = renderToString(
      <StaticRouter location="/">
        <ReplayReportDrawer open={true} onClose={() => { }} task={task} />
      </StaticRouter>
    );

    expect(drawerHtml).toContain('csg-sandbox-report-card');
    expect(drawerHtml).toContain('MOCK_SERVER');
    expect(drawerHtml).toContain('自洁完成');
    expect(drawerHtml).toContain('LedgerServiceImpl-LedgerService');
  });
});

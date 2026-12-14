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

import { ReplayTaskTable } from '../pages/ReplayWorkbenchPage/ReplayTaskTable';
import { ReplayTaskCreatorModal } from '../pages/ReplayWorkbenchPage/ReplayTaskCreatorModal';
import { GoldenSuiteExecuteModal } from '../pages/GoldenSuitesWorkbenchPage/GoldenSuiteExecuteModal';
import {
  HeaderAssertionCard,
  MockHitMissTimeline,
} from '../pages/ReplayWorkbenchPage/ReplayReportDrawer';
import type {
  Agent,
  GoldenSuite,
  Process,
  RecordingSession,
  ReplayItem,
  ReplayTask,
} from '../types';

describe('ADR-31 Phase 2: Derived Contracts, Report Alignment & Probe Readiness UX', () => {
  it('ReplayTaskTable renders 5-state summary counts (PASS/FAILED/MOCK_MISS/TIMEOUT/ERROR)', () => {
    const task: ReplayTask = {
      id: '1',
      task_no: 'REP_ADR31_01',
      name: '全状态验证任务',
      session_id: '10',
      source_process_id: '20',
      target_process_id: '21',
      agent_id: '30',
      lifecycle_state: 'COMPLETED',
      result_status: 'TIMEOUT',
      total_requests: 6,
      passed_requests: 2,
      failed_requests: 1,
      mock_miss_requests: 1,
      timeout_requests: 1,
      error_requests: 1,
    };

    const html = renderToString(
      <ReplayTaskTable
        tasks={[task]}
        onSelectTask={() => {}}
        onCancelTask={() => {}}
      />
    );

    expect(html).toContain('已完成');
    expect(html).toContain('超时 (TIMEOUT)');
    expect(html).toContain('超时 / 异常');
    expect(html).toContain('1 / 1');
  });

  it('HeaderAssertionCard renders SNO, failed_layer, and error_message; MockHitMissTimeline supports array mock_trace', () => {
    const item: ReplayItem = {
      id: 'item-1',
      task_id: '1',
      record_id: '100',
      sno: '888123',
      service_name: 'dophi.order.OrderService',
      operation: 'CreateOrder',
      result_status: 'FAILED',
      failed_layer: 2,
      latency_us: 450,
      header_diff_passed: true,
      baseline_status_code: 0,
      actual_status_code: 0,
      error_message: 'Proto 字段 trace_ts 不一致',
      mock_trace: [
        {
          sno: '999001',
          service_name: 'dophi.stock.StockService',
          operation: 'Deduct',
          hit_kind: 'EXACT_HASH',
          is_miss: false,
          healed_fields: ['ullSNO'],
        },
        {
          sno: '999002',
          service_name: 'dophi.coupon.CouponService',
          operation: 'Use',
          hit_kind: 'MISS',
          is_miss: true,
        },
      ],
    };

    const html = renderToString(
      <div>
        <HeaderAssertionCard item={item} />
        <MockHitMissTimeline itemMockTrace={item.mock_trace} />
      </div>
    );

    expect(html).toContain('888123');
    expect(html).toContain('Layer 2');
    expect(html).toContain('Proto 字段 trace_ts 不一致');
    expect(html).toContain('dophi.stock.StockService');
    expect(html).toContain('dophi.coupon.CouponService');
    expect(html).toContain('MOCK_MISS (Fail-Closed)');
  });

  it('ReplayTaskCreatorModal decouples source vs target process and alerts unready target probe', () => {
    const sessions: RecordingSession[] = [
      {
        id: '10',
        session_no: 'REC_010',
        name: '订单生产录制',
        scope: 'SHARED',
        status: 'COMPLETED',
        target_process_ids: ['101'],
        process_snapshots: [
          {
            process_id: 101,
            arch_process_id: 501,
            code: 'ORDER_SVC',
            name: '订单中心-源',
            listen_port: 18090,
          },
        ],
        max_duration_sec: 300,
        max_frames: 10000,
        captured_frames: 10,
      },
    ];

    const processes: Process[] = [
      {
        id: '201',
        agent_id: '2',
        arch_process_id: '501',
        name: '订单中心-UAT目标',
        listen_port: 18091,
        probe_status: 'NEED_RECONNECT',
        agent: {
          id: '2',
          name: 'Agent-UAT',
          endpoint: 'http://127.0.0.1:9092',
          scope: 'SHARED',
          status: 'ONLINE',
          lease_type: '',
        },
      },
      {
        id: '202',
        agent_id: '2',
        arch_process_id: '999',
        name: '支付中心-异构干扰进程',
        listen_port: 18092,
        probe_status: 'READY',
      },
    ];

    const html = renderToString(
      <StaticRouter location="/">
        <ReplayTaskCreatorModal
          open={true}
          onClose={() => {}}
          sessions={sessions}
          processes={processes}
          onSuccess={() => {}}
          defaultSessionId="10"
          defaultArchProcessId="501"
          defaultTargetProcessId="201"
          defaultStrategy="MOCK_SERVER"
        />
      </StaticRouter>
    );

    expect(html).toContain('select-source-process');
    expect(html).toContain('select-target-process');
    expect(html).toContain('订单中心-UAT目标');
    expect(html).not.toContain('支付中心-异构干扰进程');
    expect(html).toContain('probe-readiness-alert');
  });

  it('GoldenSuiteExecuteModal renders probe readiness warning banner when target process is WAITING_PROC/DISARMED', () => {
    const suite: GoldenSuite = {
      id: 1,
      code: 'GS_01',
      name: '订单核心套件',
      arch_process_id: 501,
      version: 'v1.0.0',
      status: 'ACTIVE',
      item_count: 3,
      arch_process: {
        id: '501',
        group_id: '1',
        code: 'ORDER_SVC',
        name: '订单中心',
        default_listen_port: 18090,
        default_cmd_pattern: 'order_svr',
        sort_order: 1,
      },
    };
    const agents: Agent[] = [
      {
        id: '2',
        name: 'Agent-UAT',
        endpoint: 'http://127.0.0.1:9092',
        scope: 'SHARED',
        status: 'ONLINE',
        lease_type: '',
      },
    ];
    const procs: Process[] = [
      {
        id: '201',
        agent_id: '2',
        arch_process_id: '501',
        name: '订单中心-UAT',
        listen_port: 18090,
        probe_status: 'DISARMED',
      },
    ];

    const html = renderToString(
      <GoldenSuiteExecuteModal
        open={true}
        onClose={() => {}}
        suite={suite}
        allAgents={agents}
        allProcesses={procs}
      />
    );

    expect(html).toContain('suite-probe-readiness-alert');
    expect(html).toContain('DISARMED');
  });
});

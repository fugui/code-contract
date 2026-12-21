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

import { EventTraceTimeline } from '../ReplayReportDrawer/EventTraceTimeline';
import { ReplayTaskCreatorModal } from '../ReplayTaskCreatorModal';
import type { EventInjectionPlan, EventTraceEntry, Process, RecordingSession } from '../../../types';

describe('ADR-42 M3: EventTraceTimeline & ReplayTaskCreatorModal Event Guards', () => {
  it('EventTraceTimeline 展示 topic、状态、trace 映射、actionId 映射与消费详情', () => {
    const traces: EventTraceEntry[] = [
      {
        record_id: 350,
        precondition_item_id: 343,
        topic: 'MSC_PARA_EVENT',
        recorded_trace_id: 88001,
        replay_trace_id: 99002,
        correlation_field: 'actionId',
        original_action_id: 2000999,
        injected_action_id: 1000113,
        status: 'consumed',
        attempts: 1,
        injected_at_ns: 1000000000,
        consumed_at_ns: 1012000000,
        consumer_operation: 'SCGetActionResultA',
        consumer_tier: 'SCOPED_HIT',
        payload_sha256: 'deadbeef01234567',
      },
      {
        record_id: 351,
        precondition_item_id: 343,
        topic: 'ESC_PARA_EVENT',
        status: 'injected_not_consumed',
        attempts: 2,
        error_message: '未在窗口内收到匹配 SCGetActionResultA 消费确认',
      },
    ];

    const html = renderToString(<EventTraceTimeline traces={traces} />);
    expect(html).toContain('data-testid="event-trace-timeline"');
    expect(html).toContain('MSC_PARA_EVENT');
    expect(html).toContain('consumed');
    expect(html).toContain('88001');
    expect(html).toContain('99002');
    expect(html).toContain('2000999');
    expect(html).toContain('1000113');
    expect(html).toContain('SCGetActionResultA');
    expect(html).toContain('SCOPED_HIT');
    expect(html).toContain('ESC_PARA_EVENT');
    expect(html).toContain('injected_not_consumed');
    expect(html).toContain('前置 ID:343 → 目标 ID:350');
    expect(html).toContain('未在窗口内收到匹配 SCGetActionResultA 消费确认');

    const htmlWithSeq = renderToString(
      <EventTraceTimeline
        traces={traces}
        recordSeqMap={new Map([['343', 6], ['350', 8]])}
      />
    );
    expect(htmlWithSeq).toContain('前置 #6 (ID:343) → 目标 #8 (ID:350)');
  });

  it('按目标租户核实，整机状态不拦截且无需逐次授权', () => {
    const walSession: RecordingSession = {
      id: '10',
      session_no: 'REC_WAL',
      name: 'WAL 录制',
      scope: 'SHARED',
      status: 'COMPLETED',
      target_process_ids: ['178'],
      max_duration_sec: 300,
      max_frames: 1000,
      captured_frames: 2,
      process_snapshots: [{ process_id: 178, arch_process_id: 49, name: 'WAL' }],
    };

    const samplePlans: EventInjectionPlan[] = [
      {
        target_record_id: 350,
        precondition_item_id: 343,
        topic: 'MSC_PARA_EVENT',
        correlation_offset: 8,
        idempotency_key: 'plan-1',
      },
    ];

    const unreadyProcs: Process[] = [
      {
        id: '201',
        agent_id: '11',
        arch_process_id: 49,
        name: 'WAL-Private-Unready',
        listen_port: 9100,
        probe_status: 'READY',
        agent: {
          id: '11',
          name: 'Private-Agent',
          endpoint: 'http://127.0.0.1:9091',
          scope: 'PRIVATE',
          status: 'ONLINE',
          lease_type: '',
          event_channel_capability: {
            supported: true,
            probe_ready: true,
            inject_ready: false,
            detail: 'broker socket unreachable',
          },
        },
      },
    ];

    const unreadyHtml = renderToString(
      <StaticRouter location="/">
        <ReplayTaskCreatorModal
          open
          sessions={[walSession]}
          processes={unreadyProcs}
          defaultTargetProcessId="201"
          initialEventInjectionPlans={samplePlans}
          onClose={() => {}}
          onSuccess={() => {}}
        />
      </StaticRouter>
    );
    expect(unreadyHtml).not.toContain('data-testid="event-channel-not-ready-alert"');
    expect(unreadyHtml).toContain('按目标租户核实');
    expect(unreadyHtml).toContain('前置 ID:343 → 目标 ID:350');
    expect(unreadyHtml).not.toContain('#undefined');


    const waitingHtml = (plans: EventInjectionPlan[]) => renderToString(
      <StaticRouter location="/">
        <ReplayTaskCreatorModal
          open
          sessions={[walSession]}
          processes={[{ ...unreadyProcs[0], probe_status: 'WAITING_PROC', csg_endpoint: 'tenant-a:9100' }]}
          defaultTargetProcessId="201"
          initialEventInjectionPlans={plans}
          onClose={() => {}}
          onSuccess={() => {}}
        />
      </StaticRouter>
    );
    expect(waitingHtml(samplePlans)).toContain('同一端点');
    expect(waitingHtml(samplePlans)).not.toContain('直接发起可能返回');
    expect(waitingHtml([])).toContain('直接发起可能返回');

    const sharedReadyProcs: Process[] = [
      {
        id: '202',
        agent_id: '12',
        arch_process_id: 49,
        name: 'WAL-Shared-Ready',
        listen_port: 9100,
        probe_status: 'READY',
        agent: {
          id: '12',
          name: 'Shared-Agent',
          endpoint: 'http://127.0.0.1:9092',
          scope: 'SHARED',
          status: 'ONLINE',
          lease_type: '',
          event_channel_capability: {
            supported: true,
            probe_ready: true,
            inject_ready: true,
          },
        },
      },
    ];

    const sharedHtml = renderToString(
      <StaticRouter location="/">
        <ReplayTaskCreatorModal
          open
          sessions={[walSession]}
          processes={sharedReadyProcs}
          defaultTargetProcessId="202"
          initialEventInjectionPlans={samplePlans}
          onClose={() => {}}
          onSuccess={() => {}}
        />
      </StaticRouter>
    );
    expect(sharedHtml).not.toContain('data-testid="shared-event-injection-auth-box"');
    expect(sharedHtml).toContain('按目标租户核实');
  });
});

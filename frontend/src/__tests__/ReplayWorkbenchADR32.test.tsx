import type { ReactNode } from 'react';
import { describe, expect, it, vi } from 'vitest';
import { renderToString } from 'react-dom/server';
import { StaticRouter } from 'react-router-dom/server';
import { ReplayTaskTable } from '../pages/ReplayWorkbenchPage/ReplayTaskTable';
import { ReplayWorkbenchPage } from '../pages/ReplayWorkbenchPage/ReplayWorkbenchPage';
import type { ReplayTask } from '../types';

vi.mock('@code/common', async () => {
  const actual = await vi.importActual<typeof import('@code/common')>('@code/common');
  return {
    ...actual,
    Drawer: ({
      open,
      title,
      children,
    }: {
      open?: boolean;
      title?: ReactNode;
      children?: ReactNode;
    }) =>
      open ? (
        <div data-testid="mock-replay-drawer">
          <h2>{title}</h2>
          {children}
        </div>
      ) : null,
  };
});

describe('ADR-32 ReplayWorkbench & ReplayTaskTable CI_GATE Visibility', () => {
  it('ReplayTaskTable renders trigger_source badge and violation_count column', () => {
    const task: ReplayTask = {
      id: '101',
      task_no: 'REP_ADR32_01',
      name: 'CI 门禁验证任务',
      trigger_source: 'CI_GATE',
      violation_count: 3,
      session_id: '10',
      source_process_id: '20',
      target_process_id: '21',
      agent_id: '30',
      lifecycle_state: 'COMPLETED',
      result_status: 'FAILED',
      total_requests: 6,
      passed_requests: 3,
      failed_requests: 3,
      mock_miss_requests: 0,
      timeout_requests: 0,
      error_requests: 0,
    };

    const html = renderToString(
      <ReplayTaskTable
        tasks={[task]}
        onSelectTask={() => {}}
        onCancelTask={() => {}}
      />
    );

    expect(html).toContain('触发来源');
    expect(html).toContain('CI 门禁');
    expect(html).toContain('违规关系');
    expect(html).toContain('>3<');
  });

  it('ReplayWorkbenchPage renders trigger_source filter selector synced with URL params', () => {
    const html = renderToString(
      <StaticRouter location="/replay?trigger_source=CI_GATE">
        <ReplayWorkbenchPage />
      </StaticRouter>
    );
    expect(html).toContain('replay-trigger-source-filter');
    expect(html).toContain('CI_GATE');
  });

  it('ReplayWorkbenchPage auto-opens ReplayReportDrawer when task_id URL param is present', () => {
    const deepTask: ReplayTask = {
      id: '42',
      task_no: 'REP_CIG_42',
      version_id: 17,
      decoder_fingerprint: '1234abcd',
      rediff_of_task_id: 21,
      name: 'CI 门禁深度穿透任务 #42',
      trigger_source: 'CI_GATE',
      violation_count: 1,
      session_id: '10',
      source_process_id: '20',
      target_process_id: '21',
      agent_id: '30',
      lifecycle_state: 'COMPLETED',
      result_status: 'FAILED',
      total_requests: 5,
      passed_requests: 4,
      failed_requests: 1,
      mock_miss_requests: 0,
      timeout_requests: 0,
      error_requests: 0,
    };

    const html = renderToString(
      <StaticRouter location="/replay?trigger_source=CI_GATE&task_id=42">
        <ReplayWorkbenchPage initialTasks={[deepTask]} />
      </StaticRouter>
    );
    expect(html).toContain('mock-replay-drawer');
    expect(html).toContain('REP_CIG_42');
    expect(html).toContain('契约版本 #17');
    expect(html).toContain('1234abcd');
    expect(html).toContain('源任务 #21');
  });
});

import { describe, expect, it } from 'vitest';
import { renderToString } from 'react-dom/server';
import { MemoryRouter } from 'react-router-dom';
import { ReplayTaskTable } from '../pages/ReplayWorkbenchPage/ReplayTaskTable';
import { ReplayWorkbenchPage } from '../pages/ReplayWorkbenchPage/ReplayWorkbenchPage';
import type { ReplayTask } from '../types';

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
    expect(html).toContain('架构违规边');
    expect(html).toContain('>3<');
  });

  it('ReplayWorkbenchPage renders trigger_source filter selector synced with URL params', () => {
    const html = renderToString(
      <MemoryRouter initialEntries={['/replay?trigger_source=CI_GATE']}>
        <ReplayWorkbenchPage />
      </MemoryRouter>
    );
    expect(html).toContain('replay-trigger-source-filter');
    expect(html).toContain('CI_GATE');
  });
});

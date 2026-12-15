import React from 'react';
import { describe, expect, it, vi } from 'vitest';
import { renderToStaticMarkup } from 'react-dom/server';
import { StaticRouter } from 'react-router-dom/server';
import { CIGatesWorkbenchPage } from '../CIGatesWorkbenchPage';
import type { CIGateRunDTO } from '../../../types';

vi.mock('@code/common', async () => {
  const actual = await vi.importActual<typeof import('@code/common')>('@code/common');
  return {
    ...actual,
    Drawer: ({
      open,
      title,
      children,
    }: {
      open: boolean;
      title?: React.ReactNode;
      children?: React.ReactNode;
    }) =>
      open ? (
        <div data-testid="mock-drawer">
          <h2>{title}</h2>
          {children}
        </div>
      ) : null,
  };
});

const blockedRun: CIGateRunDTO = {
  id: 88, version_id: 12, decoder_fingerprint: 'dev-contract-011',
  gate_run_no: 'CGR-20261129-0088',
  arch_process_id: 12,
  env_agent_id: 5,
  arch_process_name: '订单核心进程 (sut-order)',
  agent_name: 'UAT-Shared-Agent',
  agent_scope: 'SHARED',
  agent_owner_id: 1,
  golden_suite_id: 3,
  replay_task_id: 42,
  csg_strategy: 'MOCK_SERVER',
  csg_addr: '10.0.0.8:31806',
  gate_status: 'GATED_BREAKING_DIFF',
  reject_code: '',
  http_status: 422,
  error_message: '',
  violation_count: 0,
  passed_requests: 4,
  total_requests: 5,
  duration_ms: 1850,
  markdown_report: '### 🛡️ Code-Contract 契约门禁报告: ❌ 阻断 (GATED_BREAKING_DIFF)',
  caller_repo: 'arch/order-service',
  caller_commit_sha: 'deadbeef12345678',
  caller_mr_iid: 305,
  pipeline_url: 'https://ci.example.com/pipelines/305',
  triggered_by: 'ci-bot',
  is_ci_token: true,
  started_at: '2026-11-29T06:00:00Z',
  finished_at: '2026-11-29T06:00:02Z',
  created_at: '2026-11-29T06:00:00Z',
  updated_at: '2026-11-29T06:00:02Z',
};

const rejectedRun: CIGateRunDTO = {
  ...blockedRun,
  id: 87,
  gate_run_no: 'CGR-20261129-0087',
  replay_task_id: null,
  gate_status: 'REJECTED',
  reject_code: 'PROCESS_NOT_MOUNTED',
  http_status: 400,
  error_message: '目标环境未挂载对应标准架构进程',
  passed_requests: 0,
  total_requests: 0,
  markdown_report: '',
};

describe('CIGatesWorkbenchPage (/ci-gates) Suite', () => {
  it('renders CI gate runs, reject codes, caller context, detail drawer markdown report and replay deep-link', () => {
    const html = renderToStaticMarkup(
      <StaticRouter location="/ci-gates">
        <CIGatesWorkbenchPage
          initialRuns={[blockedRun, rejectedRun]}
          initialTotal={2}
          initialDetail={blockedRun}
        />
      </StaticRouter>
    );

    expect(html).toContain('CI 回归门禁');
    expect(html).toContain('契约版本 #12');
    expect(html).toContain('dev-contract-011');
    expect(html).toContain('CGR-20261129-0088');
    expect(html).toContain('订单核心进程 (sut-order)');
    expect(html).toContain('arch/order-service');
    expect(html).toContain('!305');
    expect(html).toContain('PROCESS_NOT_MOUNTED');
    expect(html).toContain('契约破坏阻断');
    expect(html).toContain('前置拒绝');
    expect(html).toContain('Code-Contract 契约门禁报告');
    expect(html).toContain('/replay?trigger_source=CI_GATE&amp;task_id=42');
    expect(html).toContain('https://ci.example.com/pipelines/305');
  });
});

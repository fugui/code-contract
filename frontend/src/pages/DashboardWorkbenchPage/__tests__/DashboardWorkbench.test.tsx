import { describe, it, expect } from 'vitest';
import { renderToStaticMarkup, renderToString } from 'react-dom/server';
import { StaticRouter } from 'react-router-dom/server';
import { DashboardWorkbenchPage } from '../DashboardWorkbenchPage';
import type { DashboardOverviewDTO } from '../../../types/dashboard';

const mockOverview: DashboardOverviewDTO = {
  health_score: {
    total: 70,
    grade: 'SUBHEALTH',
    arch_sub_score: 40,
    asset_sub_score: 0,
    regression_sub_score: 30,
    action_hints: [
      '存在 15 个生效 Proto 服务契约未被功能模块认领（孤儿契约），请前往【Proto 契约】进行认领归属',
    ],
  },
  drift_radar: {
    verified_edges: 12,
    active_violation_edges: 0,
    top_violated_processes: [],
  },
  contract_assets: {
    total_active_services: 15,
    claimed_services: 0,
    orphan_services: 15,
    claimed_ratio: 0.0,
    top_orphan_services: [
      {
        service_name: 'dophi.order.v1.OrderService',
        schema_id: 10,
        schema_name: 'order_service.pb',
        operation_count: 5,
      },
    ],
  },
  regression_defense: {
    gate_evaluations_30d: 8,
    blocked_count_30d: 0,
    pass_rate_30d: 1.0,
    unhealthy_suite_processes_7d: 0,
  },
};

export function testDashboard_RendersHealthSubScores_DriftRadar_AndOrphanDeepLinks(): void {
  const subsystems = [
    {
      id: '1',
      code: 'SUB_TRADE',
      name: '交易子系统',
      created_at: '',
      updated_at: '',
    },
  ];

  const html = renderToString(
    <StaticRouter location="/dashboard?view=overview">
      <DashboardWorkbenchPage
        initialData={mockOverview}
        initialSubsystems={subsystems}
      />
    </StaticRouter>
  );

  // 1. 标题与子系统选择器
  expect(html).toContain('治理概览');
  expect(html).toContain('当前产品 · 全部子系统');
  expect(html).toContain('交易子系统 (SUB_TRADE)');

  // 2. 页面包含微前端四大视窗
  // 视窗 1：健康指数
  expect(html).toContain('微服务契约健康指数');
  expect(html).toContain('70');
  expect(html).toContain('亚健康 (SUBHEALTH)');
  expect(html).toContain('架构防漂移子分 (权重 40)');
  expect(html).toContain('40 / 40');
  expect(html).toContain('契约资产认领子分 (权重 30)');
  expect(html).toContain('0 / 30');
  expect(html).toContain('回归子分 (权重 30)');
  expect(html).toContain('30 / 30');
  expect(html).toContain('存在 15 个生效 Proto 服务契约未被功能模块认领');

  // 视窗 2：架构漂移雷达
  expect(html).toContain('架构漂移雷达');
  expect(html).toContain('已核验合规调用边');
  expect(html).toContain('活跃架构漂移违规边');
  expect(html).toContain('前往拓扑全景');

  // 视窗 3：契约资产认领看板与深链跳转
  expect(html).toContain('契约资产认领看板');
  expect(html).toContain('认领孤儿契约');
  expect(html).toContain('生效 Proto 服务总数');
  expect(html).toContain('未认领孤儿契约');
  expect(html).toContain('dophi.order.v1.OrderService');
  expect(html).toContain('核对服务状态');

  // 视窗 4：重放与回归
  expect(html).toContain('重放与回归');
  expect(html).toContain('近 30 天回归评估');
  expect(html).toContain('未通过次数');
  expect(html).toContain('回归通过率');
  expect(html).toContain('近 7 天回归未通过的进程');
  expect(html).toContain('CI 重放记录');
  expect(html).toContain('/replay?trigger_source=CI_GATE');
}

export function testDashboard_F24_RendersStaticComplianceCardWithoutAlteringMainScore(): void {
  const overviewWithStatic: DashboardOverviewDTO = {
    ...mockOverview,
    static_compliance: {
      compliance_score: 88,
      comment_coverage_rate: 76.5,
      naming_pass_rate: 94.0,
      duplicate_group_count: 2,
      pending_vocab_terms: 4,
      recent_mr_blocked_count: 1,
      total_proto_files: 19,
      remediation_convergence: {
        total_repos_with_plans: 4,
        pending_review_count: 1,
        ready_or_in_progress: 1,
        verified_plan_count: 2,
        total_auto_fix_items: 10,
        verified_auto_fix_items: 8,
        convergence_rate: 80.0,
      },
    },
  };

  const html = renderToStaticMarkup(
    <StaticRouter location="/dashboard?view=overview">
      <DashboardWorkbenchPage initialData={overviewWithStatic} initialSubsystems={[]} />
    </StaticRouter>
  );

  // 主健康分公式（40 + 0 + 30 = 70）保持严格不变
  expect(html).toContain('微服务契约健康指数');
  expect(html).toContain('70');

  // F-24 & ADR-35 独立静态合规与存量整改收敛指标正确渲染
  expect(html).toContain('static-compliance-card');
  expect(html).toContain('契约规范检查');
  expect(html).toContain('88');
  expect(html).toContain('76.5%');
  expect(html).toContain('94.0%');
  expect(html).toContain('查看 MR 检查');
  expect(html).toContain('查看源码整改建议');
  expect(html).toContain('80.0%');
  expect(html).toContain('存量源码整改收敛率 (2/4 仓已核销)');
  expect(html).toContain('纳入治理源文件：19 份');
}

describe('DashboardWorkbenchPage Test Suite', () => {
  it('TC-DASH-01: 大盘健康分、漂移雷达与孤儿契约深链渲染测试', () => {
    testDashboard_RendersHealthSubScores_DriftRadar_AndOrphanDeepLinks();
  });

  it('TC-DASH-02 (F-24): 静态治理合规卡片独立渲染且不改动 40+30+30 主健康分总分', () => {
    testDashboard_F24_RendersStaticComplianceCardWithoutAlteringMainScore();
  });

  it('TC-DASH-03 (ADR-32): 零评估时显示暂无评估与未验证满分标记，并展示黄金套件服务覆盖率', () => {
    const zeroEvalOverview: DashboardOverviewDTO = {
      ...mockOverview,
      contract_assets: { ...mockOverview.contract_assets, total_active_services: 5 },
      health_score: {
        ...mockOverview.health_score,
        total: 100,
        grade: 'EXCELLENT',
        arch_sub_score: 40,
        asset_sub_score: 30,
        regression_sub_score: 30,
        action_hints: ['近 30 天无黄金套件/CI 门禁权威回归评估，回归子分为未经验证的满分'],
      },
      regression_defense: {
        gate_evaluations_30d: 0,
        blocked_count_30d: 0,
        pass_rate_30d: 1.0,
        unhealthy_suite_processes_7d: 0,
        has_evaluations_30d: false,
        active_golden_suite_count: 2,
        golden_covered_services: 3,
        golden_service_coverage_ratio: 0.6,
      },
    };
    const html = renderToStaticMarkup(
      <StaticRouter location="/dashboard?view=overview">
        <DashboardWorkbenchPage initialData={zeroEvalOverview} initialSubsystems={[]} />
      </StaticRouter>
    );
    expect(html).toContain('暂无评估');
    expect(html).toContain('未验证');
    expect(html).toContain('黄金套件服务覆盖率');
    expect(html).toContain('60.0%');
    expect(html).toContain('3 / 5 个服务 · 2 个生效套件');
    expect(html).toContain('/ci-gates');
    expect(html).toContain('尚未验证回归');
    expect(html).not.toContain('全部通过');
    expect(html).not.toContain('>100.0%<');
  });
});

it('任务首页直接定位违规关系，未评估时给出验证入口', () => {
  const html = renderToStaticMarkup(
    <StaticRouter location="/dashboard?view=tasks">
      <DashboardWorkbenchPage initialData={{
        ...mockOverview,
        drift_radar: { ...mockOverview.drift_radar, active_violation_edges: 2 },
        regression_defense: { ...mockOverview.regression_defense, gate_evaluations_30d: 0 },
      }} />
    </StaticRouter>
  );
  expect(html).toContain('/topology?topo_status=VIOLATION_ONLY');
  expect(html).toContain('近 30 天尚未验证回归');
  expect(html).not.toContain('当前统计范围内暂无异常记录');
  expect(html).not.toContain('微服务契约健康指数');
});

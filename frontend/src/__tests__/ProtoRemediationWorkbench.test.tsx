import { describe, expect, it } from 'vitest';
import { renderToString } from 'react-dom/server';
import { StaticRouter } from 'react-router-dom/server';
import { formatGenerateRemediationSummary } from '../api/remediation';
import { ModuleUserProvider } from '../context/ModuleUserContext';
import {
  ProtoRemediationWorkbenchPage,
  RemediationPlanDetailDrawer,
} from '../pages/ProtoRemediationWorkbenchPage';
import type { CurrentUserProfile } from '../types';
import type { RemediationPlanDetail, RemediationPlanListItem } from '../types/remediation';

const adminUser: CurrentUserProfile = {
  id: 1,
  username: 'rem_admin',
  name: '契约管理员',
  roles: ['contract_admin'],
  is_super_admin: false,
  is_module_admin: true,
  required_ad_role: 'contract_admin',
};

const ownerUser: CurrentUserProfile = {
  id: 2,
  username: 'repo_owner',
  name: '业务负责人',
  roles: ['developer'],
  is_super_admin: false,
  is_module_admin: false,
  required_ad_role: 'contract_admin',
};

const sampleListItem: RemediationPlanListItem = {
  id: 11,
  product_id: 1,
  product_code: 'TRADE',
  responsibility_element_id: 42,
  subsystem_element_id: 2,
  subsystem_code: 'TRADE_CORE',
  plan_id: 'remp_demo_001',
  git_repo_id: 101,
  platform_repo_id: 3001,
  repo_name: 'order-service',
  repo_git_url: 'https://git.example.internal/trade/order-service.git',
  target_branch: 'main',
  plan_version: 1,
  wave: 'WAVE_1',
  status: 'DRAFT',
  base_commit_sha: 'aaaa111122223333444455556666777788889999',
  total_items: 2,
  l1_count: 2,
  l2_count: 0,
  l3_count: 0,
  approved_auto_fix_count: 1,
  rejected_count: 0,
  deferred_count: 0,
  manual_only_count: 1,
  verified_count: 0,
  generated_by: 'rem_admin',
  generated_at: '2026-12-07T00:00:00Z',
  expires_at: '2026-12-21T00:00:00Z',
  created_at: '2026-12-07T00:00:00Z',
  updated_at: '2026-12-07T00:00:00Z',
  current_head_commit_sha: 'bbbb111122223333444455556666777788889999',
  is_base_commit_stale: true,
  can_approve: true,
};

const sampleDetail: RemediationPlanDetail = {
  schema_version: 'proto-remediation-plan/v1',
  product_id: 1,
  plan_id: 'remp_demo_001',
  plan_version: 1,
  wave: 'WAVE_1',
  status: 'APPROVED',
  checksum_sha256: 'deadbeef1234567890',
  generated_at: '2026-12-07T00:00:00Z',
  confirmed_at: '2026-12-07T00:05:00Z',
  confirmed_by: 'repo_owner',
  expires_at: '2026-12-21T00:00:00Z',
  repo: {
    platform_repo_id: 3001,
    name: 'order-service',
    product_id: 1,
    product_code: 'TRADE',
    subsystem_element_id: 2,
    subsystem_code: 'TRADE_CORE',
    git_url: 'https://git.example.internal/trade/order-service.git',
    target_branch: 'main',
    base_commit_sha: 'aaaa111122223333444455556666777788889999',
  },
  policy: {
    branch_prefix: 'chore/proto-remediation',
    drift_abort_ratio: 0.3,
    require_syntax_check: true,
    commit_message_template: 'chore(proto): apply remediation ({plan_id})',
  },
  summary: {
    total_items: 2,
    approved_auto_fix_count: 2,
    rejected_count: 0,
    manual_only_count: 1,
  },
  file_targets: [
    {
      file_path: 'api/order.proto',
      base_blob_sha: '111111',
      expected_final_blob_sha: '222222',
      approved_item_ids: ['remi_1', 'remi_2'],
    },
  ],
  items: [
    {
      item_id: 'remi_1',
      rule_id: 'REM-L1-001',
      risk_level: 'L1_HYGIENE',
      auto_fixable: true,
      file_path: 'api/order.proto',
      file_blob_sha: '111111',
      apply_order: 10,
      line_range: { start: 1, end: 1 },
      reason: '移除文件头 UTF-8 BOM',
      patch_format: 'RULE_OP',
      rule_op: { op: 'STRIP_UTF8_BOM' },
      decision: 'APPROVED',
      verify_status: 'VERIFIED',
    },
    {
      item_id: 'remi_2',
      rule_id: 'REM-L1-003',
      risk_level: 'L1_HYGIENE',
      auto_fixable: true,
      file_path: 'api/order.proto',
      file_blob_sha: '111111',
      apply_order: 30,
      line_range: { start: 1, end: 2 },
      reason: '缺失 syntax 声明时显式补齐 proto2',
      patch_format: 'UNIFIED_DIFF',
      unified_diff: '--- a/api/order.proto\n+++ b/api/order.proto\n@@ -1,1 +1,3 @@\n+syntax = "proto2";\n+\n package order.v1;',
      decision: 'APPROVED',
      verify_status: 'UNVERIFIED',
    },
  ],
  manual_findings: [
    {
      finding_id: 'manf_1',
      rule_id: 'REM-L3-001',
      risk_level: 'L3_MANUAL_ONLY',
      file_path: 'api/uservice_legacy.proto',
      message: 'uService DSL 源文件保留人工协调重构提示',
    },
  ],
  executions: [
    {
      id: 1,
      plan_record_id: 11,
      plan_id: 'remp_demo_001',
      execution_id: 'exec_001',
      plan_version: 1,
      executor_name: 'autofix-bot',
      executor_version: '1.0.0',
      status: 'MR_CREATED',
      head_commit_sha_at_run: 'aaaa111122223333444455556666777788889999',
      mr_url: 'https://git.example.internal/trade/order-service/-/merge_requests/12',
      applied_count: 2,
      already_compliant_count: 0,
      skipped_drift_count: 0,
      failed_count: 0,
      started_at: '2026-12-07T00:06:00Z',
      finished_at: '2026-12-07T00:06:10Z',
      created_at: '2026-12-07T00:06:11Z',
    },
  ],
  verified_count: 1,
  current_head_commit_sha: 'bbbb111122223333444455556666777788889999',
  is_base_commit_stale: true,
  can_approve: true,
};

describe('ProtoRemediationWorkbenchPage', () => {
  it('renders remediation overview list, stale commit warning, and read-only boundary notice', () => {
    const html = renderToString(
      <StaticRouter location="/proto-remediation">
        <ModuleUserProvider
          value={{
            user: adminUser,
            loadingUser: false,
            isEmbedded: false,
            reloadUser: async () => {},
          }}
        >
          <ProtoRemediationWorkbenchPage initialPlans={[sampleListItem]} initialTotal={1} />
        </ModuleUserProvider>
      </StaticRouter>
    );

    expect(html).toContain('proto-remediation-workbench-page');
    expect(html).toContain('order-service');
    expect(html.replace(/<!-- -->/g, '')).toContain('责任元素 #42');
    expect(html).toContain('remp_demo_001');
    expect(html).toContain('基线已漂移');
    expect(html).toContain('平台不会直接修改业务仓库');
    expect(html).toContain('生成 / 刷新整改计划');
  });

  it('hides admin generate action for non-admin repo owner while rendering detail drawer controls', () => {
    const pageHtml = renderToString(
      <StaticRouter location="/proto-remediation">
        <ModuleUserProvider
          value={{
            user: ownerUser,
            loadingUser: false,
            isEmbedded: false,
            reloadUser: async () => {},
          }}
        >
          <ProtoRemediationWorkbenchPage
            initialPlans={[{ ...sampleListItem, status: 'DRAFT' }]}
            initialTotal={1}
            initialDetail={{ ...sampleDetail, status: 'DRAFT', checksum_sha256: '' }}
          />
        </ModuleUserProvider>
      </StaticRouter>
    );

    expect(pageHtml).not.toContain('生成 / 刷新整改计划');
    expect(pageHtml).toContain('remediation-detail-drawer');
    expect(pageHtml).toContain('确认并冻结执行单');
    expect(pageHtml).toContain('一键全选批准当前 L1');
    expect(pageHtml).toContain('REM-L1-001');
    expect(pageHtml).toContain('REM-L1-003');
    expect(pageHtml).toContain('STRIP_UTF8_BOM');
    expect(pageHtml).toContain('syntax = &quot;proto2&quot;;');
  });

  it('renders JSON/Markdown export actions for frozen confirmed plans', () => {
    const drawerHtml = renderToString(
      <StaticRouter location="/">
        <RemediationPlanDetailDrawer
          open
          plan={sampleDetail}
          loading={false}
          onClose={() => {}}
          onUpdated={() => {}}
        />
      </StaticRouter>
    );

    const normalizedDrawerHtml = drawerHtml.replace(/<!-- -->/g, '');
    expect(normalizedDrawerHtml).toContain('min(90vw, clamp(1152px, 68vw, 1600px))');
    expect(normalizedDrawerHtml).toContain('导出 Markdown 报告');
    expect(normalizedDrawerHtml).toContain('下载 JSON 确认单');
    expect(normalizedDrawerHtml).toContain('deadbeef1234567890');
    expect(normalizedDrawerHtml).toContain('基线漂移提示');
    expect(normalizedDrawerHtml).toContain('自动整改建议 (2)');
    expect(normalizedDrawerHtml).toContain('人工待办 (1)');
    expect(normalizedDrawerHtml).toContain('执行回执 (1)');
  });

  it('逐文件提示归属缺口', () => {
    expect(formatGenerateRemediationSummary({
      plans: [sampleListItem],
      ownership_gaps: [{ git_repo_id: 20, file_path: 'pg/common.proto', reason: '责任不明' }],
    })).toContain('待裁决文件 1 个');
  });

  it('formats generate remediation summary across unassigned, mixed, and legacy payloads', () => {
    expect(
      formatGenerateRemediationSummary({
        plans: [],
        skipped_unassigned_repo_ids: [1, 2, 3],
        created_count: 0,
        reused_count: 0,
        skipped_no_proto_count: 0,
        skipped_clean_count: 0,
      })
    ).toBe('已生成或复用 0 份整改计划（跳过未归属子系统仓 3 个）');

    expect(
      formatGenerateRemediationSummary({
        plans: [sampleListItem],
        skipped_unassigned_repo_ids: [9],
        created_count: 2,
        reused_count: 3,
        skipped_no_proto_count: 10,
        skipped_clean_count: 5,
      })
    ).toBe(
      '已新生成 2 份、复用 3 份整改计划（跳过未归属子系统仓 1 个，无 Proto 文件仓 10 个，已合标无需整改仓 5 个）'
    );

    expect(
      formatGenerateRemediationSummary({
        plans: [sampleListItem],
        skipped_unassigned_repo_ids: [],
      })
    ).toBe('已生成或复用 1 份整改计划');
  });

  it('renders rich PROTO_SPEC manual findings with line numbers, impact notes, samples, and defaults to manual tab when no L1 items exist', () => {
    const specOnlyDetail: RemediationPlanDetail = {
      ...sampleDetail,
      items: [],
      summary: {
        total_items: 0,
        approved_auto_fix_count: 0,
        rejected_count: 0,
        manual_only_count: 1,
      },
      manual_findings: [
        {
          finding_id: 'manf_spec_1',
          rule_id: 'SPEC-FIELD_CASE_INSENSITIVE_UNIQUE',
          risk_level: 'L2_BUILD_IMPACT',
          file_path: 'po/motion/MotionMsg.proto',
          message: '同文件共发现 2 处不符合规范：字段 systemstate 与 systemState 忽略大小写重名',
          line: 12,
          symbol_path: 'po.motion.AxisInfo.systemstate 等 2 处',
          suggestion: '字段 systemstate 与同消息内其他字段在忽略大小写后冲突，请重命名以避免 C++ 访问器重定义',
          impact_note: 'protoc 生成 C++ 访问器统一转为小写，重名字段会导致 C++ 编译期重定义失败',
          occurrence_count: 2,
          source: 'PROTO_SPEC',
          verify_status: 'UNVERIFIED',
          samples: [
            {
              line: 12,
              symbol_path: 'po.motion.AxisInfo.systemstate',
              suggestion: '请重命名 systemstate 以避免与 systemState 冲突',
            },
            {
              line: 13,
              symbol_path: 'po.motion.AxisInfo.lotno',
              suggestion: '请重命名 lotno 以避免与 lotNo 冲突',
            },
          ],
        },
      ],
    };

    const html = renderToString(
      <StaticRouter location="/">
        <RemediationPlanDetailDrawer
          open
          plan={specOnlyDetail}
          loading={false}
          onClose={() => {}}
          onUpdated={() => {}}
        />
      </StaticRouter>
    ).replace(/<!-- -->/g, '');

    expect(html).toContain('SPEC-FIELD_CASE_INSENSITIVE_UNIQUE');
    expect(html).toContain('字段忽略大小写重名');
    expect(html).toContain('L2 · 构建影响');
    expect(html).toContain('内部规范');
    expect(html).toContain('po/motion/MotionMsg.proto:12');
    expect(html).toContain('共 2 处');
    expect(html).toContain('systemState');
    expect(html).toContain('影响提示：');
    expect(html).toContain('L13');
    expect(html).toContain('lotNo');
  });
});

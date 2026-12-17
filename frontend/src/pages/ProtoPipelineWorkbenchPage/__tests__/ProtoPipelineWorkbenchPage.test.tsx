import { describe, expect, it, vi } from 'vitest';
import { renderToString } from 'react-dom/server';
import { StaticRouter } from 'react-router-dom/server';
import { ConfirmProvider } from '@code/common';
import { ModuleUserProvider } from '../../../context/ModuleUserContext';
import {
  PipelineStepperHeader,
  ProtoPipelineWorkbenchPage,
  StageCollectPane,
  StageNormalizePane,
  StageReconcilePane,
  StagePublishPane,
} from '../index';
import { formatCommitDate } from '../StageCollectPane';
import { GlobalGovernanceConfigDrawer } from '../../ProtoSchemaWorkbenchPage/GlobalGovernanceConfigDrawer';
import type {
  CurrentUserProfile,
  GitRepoDTO,
  PipelineOverviewDTO,
  PoolReconcileResponse,
  ProtoPublishRunDTO,
  ProtoSchemaLedgerItemDTO,
  PublishRunDetailsDTO,
} from '../../../types';

const adminUser: CurrentUserProfile = {
  id: 1,
  username: 'pipe_admin',
  name: '契约管理员',
  roles: ['contract_admin'],
  is_super_admin: false,
  is_module_admin: true,
  required_ad_role: 'contract_admin',
};

const viewerUser: CurrentUserProfile = {
  id: 2,
  username: 'pipe_viewer',
  name: '普通研发',
  roles: ['developer'],
  is_super_admin: false,
  is_module_admin: false,
  required_ad_role: 'contract_admin',
};

const sampleOverview: PipelineOverviewDTO = {
  lock_holder: null,
  publish_mode: 'AUTO',
  fanout_warn_threshold: 20,
  block_on_unresolved_conflict: false,
  governance_revision: 5,
  governance_config_sha256: 'abcdef1234567890',
  normalize_stale: true,
  normalize_stale_reasons: ['仓库 #12 新增未清洗变更'],
  reconcile_stale: true,
  reconcile_stale_reasons: ['清洗规范化配置发生变更'],
  publish_stale: true,
  publish_stale_reasons: ['阶段 ③ 尚未最新收敛'],
  stage1: {
    platform_active_total: 10,
    has_proto_count: 8,
    no_proto_count: 1,
    no_local_cache_count: 1,
    excluded_count: 0,
    sync_failed_count: 0,
    shared_write_enabled: true,
  },
  stage2: {
    total_files: 42,
    normalized_count: 40,
    quarantined_count: 2,
    uservice_count: 9,
    unassigned_repos: 1,
  },
  stage3: {
    conflict_count: 2,
    unresolved_conflict_count: 1,
    auto_fix_count: 3,
    quarantined_count: 1,
    harvested_base_count: 4,
  },
  stage4: {
    active_schema_count: 7,
    active_service_count: 18,
    active_operation_count: 55,
    breaking_blocked_count: 0,
    open_breaking_audit_count: 2,
    pending_upstream_count: 0,
    conflict_blocked_count: 0,
    archived_active_count: 1,
    publish_mode: 'AUTO',
  },
};

const sampleBreakingDetails: PublishRunDetailsDTO = {
  publish_mode: 'PREVIEW',
  pool_reconcile_run_id: 11,
  input_fingerprint: 'fp-123',
  block_on_unresolved_conflict: false,
  estimated_seconds: 2,
  breaking_audit_count: 1,
  breaking_items: [
    {
      bundle_id: 1,
      bundle_name: 'base-bundle',
      target_schema_name: 'schema-base',
      schema_id: 99,
      version: 3,
      breaking_rules: [
        {
          rule: 'WIRE_FIELD_TYPE_CHANGED',
          proto_file: 'common/base.proto',
          symbol: 'BaseMeta.req_id',
          message: '字段类型从 string 变更为 int64',
        },
      ],
      affected_dependents: [
        {
          module_id: 22,
          module_code: 'MOD_ORDER',
          module_name: '订单核心模块',
          arch_process_code: 'sut-order',
          owner_name: 'alice',
        },
      ],
    },
  ],
  conflict_risks: [
    {
      bundle_id: 2,
      bundle_name: 'order-bundle',
      target_schema_name: 'schema-order',
      logical_paths: ['shared/Msg.proto'],
      blocked: false,
    },
  ],
  bundle_results: [
    {
      bundle_id: 1,
      git_repo_id: 101,
      repo_name: 'repo-base',
      subsystem_slug: 'common',
      bundle_name: 'base-bundle',
      target_schema_name: 'schema-base',
      category: 'BASE_LIB',
      layer: 0,
      status: 'BLOCKED_BREAKING',
      reason: '检测到 1 项破坏性变更',
    },
    {
      bundle_id: 2,
      git_repo_id: 102,
      repo_name: 'repo-order',
      subsystem_slug: 'order',
      bundle_name: 'order-bundle',
      target_schema_name: 'schema-order',
      category: 'BUSINESS',
      layer: 1,
      status: 'PENDING_UPSTREAM',
      blocked_by_bundles: ['base-bundle'],
      reason: '等待上游契约包就绪',
    },
  ],
};

const samplePublishRun: ProtoPublishRunDTO = {
  id: 88,
  pool_reconcile_run_id: 11,
  publish_mode: 'PREVIEW',
  status: 'PREVIEW_READY',
  total_bundles: 2,
  published_count: 0,
  skipped_count: 0,
  breaking_blocked_count: 1,
  conflict_blocked_count: 0,
  pending_upstream_count: 1,
  failed_count: 0,
  fanout_count: 1,
  duration_ms: 350,
  started_at: '2026-11-27T10:00:00Z',
};

describe('ProtoPipelineWorkbenchPage Suite (ADR-29 M44)', () => {
  it('renders 4-stage stepper with stale badges, lock banner, and one-click pipeline control', () => {
    const lockedOverview: PipelineOverviewDTO = {
      ...sampleOverview,
      lock_holder: {
        job_type: 'PIPELINE_RUN',
        job_id: 77,
        holder: 'alice',
        acquired_at: '2026-11-27T10:00:00Z',
      },
    };
    const html = renderToString(
      <StaticRouter location="/proto-pipeline?stage=publish">
        <ModuleUserProvider
          value={{ user: adminUser, loadingUser: false, isEmbedded: false, reloadUser: async () => {} }}
        >
          <ConfirmProvider>
            <ProtoPipelineWorkbenchPage initialOverview={lockedOverview} />
          </ConfirmProvider>
        </ModuleUserProvider>
      </StaticRouter>
    );

    expect(html).toContain('仓库拉取');
    expect(html).toContain('清洗规范化');
    expect(html).toContain('全池依赖收敛');
    expect(html).toContain('拓扑编译与发布');
    expect(html).toContain('pipeline-lock-banner');
    expect(html).toContain('alice');
    expect(html).toContain('stale-badge-normalize');
    expect(html).toContain('stale-badge-reconcile');
    expect(html).toContain('stale-badge-publish');
    expect(html).toContain('一键执行流水线');
    expect(html).not.toContain('上传描述集 (.pb)');
    expect(html).not.toContain('在线源码直编');
  });

  it('hides write triggers for non-admin viewer users (RBAC read-only)', () => {
    const html = renderToString(
      <StaticRouter location="/">
        <ModuleUserProvider
          value={{ user: viewerUser, loadingUser: false, isEmbedded: false, reloadUser: async () => {} }}
        >
          <PipelineStepperHeader
            activeStage="collect"
            onSelectStage={vi.fn()}
            overview={sampleOverview}
            lockHolder={null}
            pipelineProgress={null}
            isAdmin={false}
            running={false}
            fromStage="COLLECT_NORMALIZE"
            onChangeFromStage={vi.fn()}
            onRunAll={vi.fn()}
            onRefresh={vi.fn()}
          />
          <StageCollectPane
            overview={sampleOverview}
            isAdmin={false}
            locked={false}
            syncProgress={null}
            onRefresh={vi.fn()}
          />
          <StageNormalizePane
            overview={sampleOverview}
            isAdmin={false}
            locked={false}
            onRefresh={vi.fn()}
          />
          <ConfirmProvider>
            <StageReconcilePane
              overview={sampleOverview}
              isAdmin={false}
              locked={false}
              poolProgress={null}
              onRefresh={vi.fn()}
            />
          </ConfirmProvider>
        </ModuleUserProvider>
      </StaticRouter>
    );

    expect(html).toContain('<h2>契约入库</h2>');
    expect(html).toContain('契约流水线四阶段');
    expect(html).not.toContain('一键执行流水线');
    expect(html).not.toContain('立即拉取当前产品仓库');
    expect(html).not.toContain('未归属子系统');
    expect(html).not.toContain('按当前规则免网络重洗');
    expect(html).not.toContain('立即执行全池收敛');
  });

  it('预览仅确认整池，破坏性变更需另行审批', () => {
    const html = renderToString(
      <StaticRouter location="/">
        <ConfirmProvider>
          <StagePublishPane
            overview={sampleOverview}
            isAdmin={true}
            locked={false}
            publishProgress={null}
            onRefresh={vi.fn()}
            initialPublishRun={samplePublishRun}
            initialPublishDetails={sampleBreakingDetails}
          />
        </ConfirmProvider>
      </StaticRouter>
    );

    const cleanHtml = html.replace(/<!-- -->/g, '');
    expect(cleanHtml).toContain('confirm-preview-publish-btn');
    expect(cleanHtml).toContain('确认切入生效池');
    expect(cleanHtml).not.toContain('open-breaking-approve-btn');
    expect(cleanHtml).not.toContain('破坏性变更待审清单');
    expect(cleanHtml).toContain('breaking-audit-notice');
    expect(cleanHtml).toContain('/proto-governance?gov_tab=breaking-audit');
    expect(cleanHtml).toContain('待确认破坏性审计');
    expect(cleanHtml).not.toContain('历史归档外部来源迁移清单');
  });

  it('阻断时列出整池审批和取消入口，不能仅发布部分契约包', () => {
    const html = renderToString(
      <StaticRouter location="/"><ConfirmProvider>
        <StagePublishPane overview={sampleOverview} isAdmin locked={false} publishProgress={null}
          onRefresh={vi.fn()} initialPublishRun={{ ...samplePublishRun, status: 'PARTIAL_BLOCKED', breaking_blocked_count: 1 }}
          initialPublishDetails={sampleBreakingDetails} />
      </ConfirmProvider></StaticRouter>
    );
    expect(html).toContain('批准整池发布');
    expect(html).toContain('取消候选');
    expect(html).not.toContain('确认切入生效池');
  });

  it('renders block_on_unresolved_conflict toggle inside GlobalGovernanceConfigDrawer', () => {
    const html = renderToString(
      <GlobalGovernanceConfigDrawer
        open={true}
        isAdmin={true}
        onClose={vi.fn()}
      />
    );
    expect(html).toContain('toggle-block-on-conflict');
    expect(html).toContain('跨仓冲突发布拦截');
  });

  it('renders embedded repo ledgers in StageCollectPane & StageNormalizePane (quarantined first)', () => {
    const repos: GitRepoDTO[] = [
      {
        id: 1,
        platform_repo_id: 101,
        name: 'clean-repo',
        provider: 'GITLAB',
        repo_url: 'https://git.example.com/clean.git',
        api_base_url: 'https://git.example.com',
        default_branch: 'main',
        auth_type: 'NONE',
        credential_hint: '',
        proto_status: 'HAS_PROTO',
        service_group: 'trade-core',
        sync_enabled: true,
        last_sync_commit: '1122334455',
        ref_commit_time: '2026-11-20T08:30:00Z',
        whitelist_count: 3,
        normalized_count: 3,
        quarantined_count: 0,
        effective_export_dir: 'clean/trade/clean-repo',
        has_credentials: false,
        has_webhook_secret: false,
        sync_mode: 'POLL',
        poll_interval_sec: 300,
        auto_compile: true,
        auto_activate: false,
        lint_on_sync: true,
        last_sync_status: 'SUCCESS',
        last_sync_error: '',
        description: '',
        created_by: 1,
        created_at: '',
        updated_at: '',
        bundles: [],
      },
      {
        id: 2,
        platform_repo_id: 102,
        name: 'broken-repo',
        provider: 'GITLAB',
        repo_url: 'https://git.example.com/broken.git',
        api_base_url: 'https://git.example.com',
        default_branch: 'main',
        auth_type: 'NONE',
        credential_hint: '',
        proto_status: 'HAS_PROTO',
        service_group: 'pay-core',
        sync_enabled: true,
        last_sync_commit: 'abcdef1234',
        whitelist_count: 4,
        normalized_count: 2,
        quarantined_count: 2,
        effective_export_dir: 'clean/pay/broken-repo',
        has_export_override: true,
        has_credentials: false,
        has_webhook_secret: false,
        sync_mode: 'POLL',
        poll_interval_sec: 300,
        auto_compile: true,
        auto_activate: false,
        lint_on_sync: true,
        last_sync_status: 'SUCCESS',
        last_sync_error: '',
        description: '',
        created_by: 1,
        created_at: '',
        updated_at: '',
        bundles: [],
      },
    ];

    const collectHtml = renderToString(
      <StaticRouter location="/">
        <StageCollectPane
          overview={sampleOverview}
          isAdmin={true}
          locked={false}
          syncProgress={null}
          onRefresh={vi.fn()}
          initialRepos={repos}
          initialTotal={2}
        />
      </StaticRouter>
    );
    expect(collectHtml).toContain('stage-collect-repos-table');
    expect(collectHtml).toContain('clean-repo');
    expect(collectHtml).toContain('broken-repo');
    expect(collectHtml).toContain('/proto-docs?docs_view=sources&amp;repo_id=1');
    expect(collectHtml).toContain('单仓拉取');
    expect(collectHtml).toContain('role="tab" aria-selected="true" class="code-pill-btn code-pill-btn--active">含 Proto</button>');
    expect(collectHtml).toContain('role="tab" aria-selected="false" class="code-pill-btn ">全部仓库</button>');
    expect(collectHtml).toContain('1122334');
    expect(collectHtml).toContain('当前生效提交');
    expect(collectHtml).toContain('最近尝试结果');
    expect(collectHtml).toContain('repo-commit-date-1');
    expect(collectHtml).toContain(formatCommitDate('2026-11-20T08:30:00Z'));
    expect(collectHtml).not.toContain('repo-commit-date-2');

    const normalizeHtml = renderToString(
      <StaticRouter location="/">
        <StageNormalizePane
          overview={sampleOverview}
          isAdmin={true}
          locked={false}
          onRefresh={vi.fn()}
          initialRepos={repos}
          initialTotal={2}
        />
      </StaticRouter>
    );
    expect(normalizeHtml).toContain('stage-normalize-repos-table');
    expect(normalizeHtml).toContain('clean/pay/broken-repo');
    expect(normalizeHtml).toContain('已覆写');
    expect(normalizeHtml).toContain('目录与规则');
    // broken-repo (quarantined_count=2) 应优先于 clean-repo 置顶渲染
    expect(normalizeHtml.indexOf('broken-repo')).toBeLessThan(normalizeHtml.indexOf('clean-repo'));
  });

  it('renders 4 subtabs and inline conflict arbitration in StageReconcilePane (RBAC guarded)', () => {
    const reconcileResp: PoolReconcileResponse = {
      run: {
        id: 11,
        status: 'COMPLETED',
        triggered_by: 'admin',
        config_revision: 5,
        config_sha256: 'abc',
        strip_pg_segment: true,
        closure_only: true,
        total_files: 10,
        service_count: 2,
        closure_file_count: 8,
        harvested_base_count: 1,
        logical_path_count: 8,
        conflict_count: 1,
        auto_fix_count: 0,
        quarantined_count: 0,
        bare_import_expanded_count: 0,
        post_strip_collision_count: 0,
        workspace_version: 'v1',
        duration_ms: 120,
        started_at: '2026-11-27T10:00:00Z',
      },
      report: {
        logical_map: {},
        auto_fixes: [],
        quarantined: [],
        harvested: [
          {
            logical_path: 'include/common.proto',
            source_abs_path: '/cache/base/include/common.proto',
            source_priority: 1,
            triggered_by: 'IMPORT',
          },
        ],
        conflicts: [
          {
            logical_path: 'shared/types.proto',
            reason: 'R3 自动投票',
            winner_repo_name: 'repo-alpha',
            winner_file_id: 101,
            content_identical: false,
            candidates: [
              {
                proto_file_id: 101,
                git_repo_id: 11,
                repo_name: 'repo-alpha',
                bundle_id: 101,
                subsystem_slug: 'core',
                repo_file_path: 'pg/shared/types.proto',
                clean_rel_path: 'shared/types.proto',
                content_sha256: 'aaaa111122223333',
                unique_symbols: ['AlphaMsg'],
                is_winner: true,
              },
              {
                proto_file_id: 102,
                git_repo_id: 12,
                repo_name: 'repo-beta',
                bundle_id: 102,
                subsystem_slug: 'trade',
                repo_file_path: 'pg/shared/types.proto',
                clean_rel_path: 'shared/types.proto',
                content_sha256: 'bbbb444455556666',
                unique_symbols: ['BetaMsg'],
                is_winner: false,
              },
            ],
          },
        ],
        stats: {
          total_files: 10,
          service_count: 2,
          closure_file_count: 8,
          harvested_base_count: 1,
          logical_path_count: 8,
          conflict_count: 1,
          auto_fix_count: 0,
          quarantined_count: 0,
          bare_import_expanded_count: 0,
          post_strip_collision_count: 0,
          r7_rounds: 1,
          r8_rounds: 1,
          compile_error_count: 0,
        },
      },
    };

    const adminHtml = renderToString(
      <StaticRouter location="/">
        <ConfirmProvider>
          <StageReconcilePane
            overview={sampleOverview}
            isAdmin={true}
            locked={false}
            poolProgress={null}
            onRefresh={vi.fn()}
            initialReconcileResp={reconcileResp}
          />
        </ConfirmProvider>
      </StaticRouter>
    );
    const cleanAdminHtml = adminHtml.replace(/<!-- -->/g, '');
    expect(cleanAdminHtml).toContain('共享基座收割 (1)');
    expect(cleanAdminHtml).toContain('repo-beta');
    expect(cleanAdminHtml).toContain('BetaMsg');
    expect(cleanAdminHtml).toContain('inline-resolve-conflict-12-102');
    expect(cleanAdminHtml).toContain('设为权威提供方');

    const viewerHtml = renderToString(
      <StaticRouter location="/">
        <ConfirmProvider>
          <StageReconcilePane
            overview={sampleOverview}
            isAdmin={false}
            locked={false}
            poolProgress={null}
            onRefresh={vi.fn()}
            initialReconcileResp={reconcileResp}
          />
        </ConfirmProvider>
      </StaticRouter>
    );
    expect(viewerHtml).not.toContain('设为权威提供方');

    const staleOverview: PipelineOverviewDTO = {
      ...sampleOverview,
      reconcile_stale: true,
      stage3: {
        ...sampleOverview.stage3,
        r8_quarantined_count: 1,
        stage_b_quarantined_count: 4,
        live_r8_quarantined_count: 0,
      },
    };
    const staleQuarantinedResp: PoolReconcileResponse = {
      ...reconcileResp,
      report: {
        ...reconcileResp.report!,
        quarantined: [
          {
            proto_file_id: 99,
            logical_path: 'swp/Bad.proto',
            repo_name: 'repo-swp',
            repo_file_path: 'pg/Bad.proto',
            reason: 'cascade-victim',
            reason_zh: '受上游依赖连带隔离',
            error_count: 1,
            is_root_cause: false,
          },
          {
            proto_file_id: 100,
            logical_path: 'swp/Legacy.proto',
            repo_name: 'repo-swp',
            repo_file_path: 'pg/Legacy.proto',
            reason: 'legacy-raw-fallback-reason',
            error_count: 1,
            is_root_cause: true,
          },
        ],
      },
    };
    const staleQuarantinedHtml = renderToString(
      <StaticRouter location="/">
        <ConfirmProvider>
          <StageReconcilePane
            overview={staleOverview}
            isAdmin={true}
            locked={false}
            poolProgress={null}
            onRefresh={vi.fn()}
            initialReconcileResp={staleQuarantinedResp}
            initialSubTab="quarantined"
          />
        </ConfirmProvider>
      </StaticRouter>
    ).replace(/<!-- -->/g, '');
    expect(staleQuarantinedHtml).toContain('stage-reconcile-quarantine-stale-hint');
    expect(staleQuarantinedHtml).toContain('库内实时 R8 隔离数为 0 条');
    expect(staleQuarantinedHtml).toContain('含清洗期隔离 4');
    expect(staleQuarantinedHtml).toContain('受上游依赖连带隔离');
    expect(staleQuarantinedHtml).toContain('title="cascade-victim"');
    expect(staleQuarantinedHtml).toContain('legacy-raw-fallback-reason');
  });

  it('renders StagePublishPane active contract ledger subtab without external upload', () => {
    const ledgerItems: ProtoSchemaLedgerItemDTO[] = [
      {
        id: 201,
        name: 'order-proto',
        version: 4,
        version_tag: 'git-1234567',
        category: 'BUSINESS',
        source_type: 'GIT_PIPELINE',
        file_name: 'order.pb',
        file_sha256: 'abc',
        file_size: 1024,
        is_active: true,
        proto_file_count: 2,
        service_count: 1,
        operation_count: 3,
        proto_files: ['order/v1/order.proto'],
        external_imports: [],
        description: '',
        created_by: 1,
        created_at: '',
        updated_at: '',
        version_count: 1,
        latest_version: 4,
        claimed_service_count: 1,
        claimed_ratio: 1,
        resolved_dependencies: [],
      },
    ];

    const html = renderToString(
      <StaticRouter location="/">
        <ConfirmProvider>
          <StagePublishPane
            overview={sampleOverview}
            isAdmin={true}
            locked={false}
            publishProgress={null}
            onRefresh={vi.fn()}
            initialSubTab="ledger"
            initialLedgerSchemas={ledgerItems}
          />
        </ConfirmProvider>
      </StaticRouter>
    );

    expect(html).toContain('stage4-schema-ledger-panel');
    expect(html).not.toMatch(/激活选中项|停用契约|删除描述集/);
    expect(html).toContain('生效契约版本');
    expect(html).toContain('前往契约中心');
    expect(html).toContain('href="/proto-docs"');
    expect(html).toContain('order-proto');
    expect(html).not.toContain('上传描述集 (.pb)');
    expect(html).not.toContain('⬆️ 新版');
  });

  it('formats ref_commit_time safely with formatCommitDate', () => {
    const formatted = formatCommitDate('2026-11-20T08:30:00Z');
    expect(formatted).toMatch(/^\d{4}-\d{2}-\d{2} \d{2}:\d{2}$/);
    expect(formatCommitDate(null)).toBe('');
    expect(formatCommitDate(undefined)).toBe('');
    expect(formatCommitDate('')).toBe('');
    expect(formatCommitDate('not-a-valid-date')).toBe('');
  });

  it('只展示当前产品的采集范围和拉取数量', () => {
    const html = renderToString(
      <StaticRouter location="/proto-pipeline?stage=collect">
        <ModuleUserProvider
          value={{ user: adminUser, loadingUser: false, isEmbedded: false, reloadUser: async () => {} }}
        >
          <ConfirmProvider>
            <ProtoPipelineWorkbenchPage initialOverview={sampleOverview} />
          </ConfirmProvider>
        </ModuleUserProvider>
      </StaticRouter>
    ).replace(/<!-- -->/g, '');

    expect(html).toContain('立即拉取当前产品仓库');
    expect(html).toContain('当前产品活跃仓数');
    expect(html).toContain('本次拉取仓数');
    const empty = renderToString(
      <StaticRouter location="/">
        <StageCollectPane overview={sampleOverview} isAdmin={false} locked={false}
          syncProgress={{
            job_id: 23, scope: 'ALL', cache_policy: 'CACHE_ONLY', status: 'RUNNING',
            total_repos: 4, processed_repos: 1, has_proto_count: 1, no_proto_count: 0,
            no_cache_count: 0, failed_count: 0, skipped_unchanged_count: 0, started_at: '',
          }}
          onRefresh={vi.fn()} initialRepos={[]} />
      </StaticRouter>
    );
    expect(empty).toContain('当前产品暂无匹配的代码仓');
    expect(empty).toMatch(/当前产品活跃仓数<\/div><div class="ppipe-kpi-value">10</);
    expect(empty).toMatch(/本次拉取仓数<\/div><div class="ppipe-kpi-value">4</);
    expect(empty).toContain('aria-label="服务组筛选"');
    expect(empty).toContain('aria-label="子系统筛选"');
    expect(html).not.toContain('全平台');
    expect(html).not.toContain('unassigned-repos-warning-banner');
  });

  it('renders pipeline-result-banner for FAILED and best-effort COMPLETED runs, plus stage error/warning details', () => {
    const failedOverview: PipelineOverviewDTO = {
      ...sampleOverview,
      normalize_stale: false,
      reconcile_stale: false,
      publish_stale: false,
      latest_pipeline_run: {
        id: 501,
        from_stage: 'COLLECT_NORMALIZE',
        current_stage: 'PUBLISH',
        status: 'FAILED',
        trigger_source: 'MANUAL',
        error_message: '全部 2 个契约包编译失败，生效池保持不变',
        duration_ms: 420,
        started_at: '2026-12-16T08:00:00Z',
      },
    };
    const failedHtml = renderToString(
      <StaticRouter location="/proto-pipeline?stage=publish">
        <ModuleUserProvider
          value={{ user: adminUser, loadingUser: false, isEmbedded: false, reloadUser: async () => {} }}
        >
          <ConfirmProvider>
            <ProtoPipelineWorkbenchPage initialOverview={failedOverview} />
          </ConfirmProvider>
        </ModuleUserProvider>
      </StaticRouter>
    ).replace(/<!-- -->/g, '');

    expect(failedHtml).toContain('pipeline-result-banner');
    expect(failedHtml).toContain('流水线 #501 执行失败');
    expect(failedHtml).toContain('全部 2 个契约包编译失败，生效池保持不变');
    expect(failedHtml).toContain('failed-badge-publish');

    const bestEffortOverview: PipelineOverviewDTO = {
      ...sampleOverview,
      normalize_stale: false,
      reconcile_stale: false,
      publish_stale: false,
      latest_pipeline_run: {
        id: 502,
        from_stage: 'COLLECT_NORMALIZE',
        current_stage: 'PUBLISH',
        status: 'COMPLETED',
        trigger_source: 'MANUAL',
        error_message: '阶段 ① 跳过 1 个异常仓库；阶段 ④ 跳过 1 个编译失败的契约包',
        duration_ms: 820,
        started_at: '2026-12-16T08:05:00Z',
      },
      stage4: {
        ...sampleOverview.stage4,
        latest_run: {
          ...samplePublishRun,
          status: 'COMPLETED',
          failed_count: 1,
          breaking_blocked_count: 0,
        },
      },
    };
    const warnHtml = renderToString(
      <StaticRouter location="/proto-pipeline?stage=publish">
        <ModuleUserProvider
          value={{ user: adminUser, loadingUser: false, isEmbedded: false, reloadUser: async () => {} }}
        >
          <ConfirmProvider>
            <ProtoPipelineWorkbenchPage initialOverview={bestEffortOverview} />
          </ConfirmProvider>
        </ModuleUserProvider>
      </StaticRouter>
    ).replace(/<!-- -->/g, '');

    expect(warnHtml).toContain('pipeline-result-banner');
    expect(warnHtml).toContain('流水线 #502 已完成（部分异常已跳过）');
    expect(warnHtml).toContain('查看异常仓库 (1)');
    expect(warnHtml).toContain('查看隔离文件 (1)');
    expect(warnHtml).toContain('查看失败契约包 (1)');

    const collectHtml = renderToString(
      <StaticRouter location="/">
        <StageCollectPane
          overview={bestEffortOverview}
          isAdmin={true}
          locked={false}
          syncProgress={null}
          onRefresh={vi.fn()}
          initialRepos={[
            {
              id: 9,
              platform_repo_id: 109,
              name: 'bad-git-repo',
              provider: 'GITLAB',
              repo_url: 'https://git.example.com/missing.git',
              api_base_url: 'https://git.example.com',
              default_branch: 'main',
              auth_type: 'NONE',
              credential_hint: '',
              proto_status: 'SYNC_FAILED',
              sync_enabled: true,
              last_sync_commit: '',
              has_credentials: false,
              has_webhook_secret: false,
              sync_mode: 'POLL',
              poll_interval_sec: 300,
              auto_compile: true,
              auto_activate: false,
              lint_on_sync: true,
              last_sync_status: 'FAILED',
              last_sync_error: '远端仓库访问或鉴权失败',
              description: '',
              created_by: 1,
              created_at: '',
              updated_at: '',
              bundles: [],
            },
          ]}
        />
      </StaticRouter>
    ).replace(/<!-- -->/g, '');

    expect(collectHtml).toContain('stage1-skipped-repos-banner');
    expect(collectHtml).toContain('repo-sync-error-9');
    expect(collectHtml).toContain('远端仓库访问或鉴权失败');

    const reconcileHtml = renderToString(
      <StaticRouter location="/">
        <ConfirmProvider>
          <StageReconcilePane
            overview={bestEffortOverview}
            isAdmin={true}
            locked={false}
            poolProgress={null}
            onRefresh={vi.fn()}
            initialReconcileResp={{
              run: {
                id: 33,
                status: 'COMPLETED',
                triggered_by: 'admin',
                config_revision: 1,
                config_sha256: 'abc',
                strip_pg_segment: true,
                closure_only: false,
                total_files: 10,
                service_count: 2,
                closure_file_count: 8,
                harvested_base_count: 0,
                logical_path_count: 8,
                conflict_count: 0,
                auto_fix_count: 0,
                quarantined_count: 2,
                bare_import_expanded_count: 0,
                post_strip_collision_count: 0,
                workspace_version: 'v1',
                error_message: '阶段 ③ 收敛跳过异常继续（隔离 2 个异常文件）',
                duration_ms: 120,
                started_at: '',
              },
              report: null,
            }}
          />
        </ConfirmProvider>
      </StaticRouter>
    ).replace(/<!-- -->/g, '');
    expect(reconcileHtml).toContain('stage3-reconcile-status-banner');
    expect(reconcileHtml).toContain('阶段 ③ 收敛跳过异常继续（隔离 2 个异常文件）');

    const publishFailHtml = renderToString(
      <StaticRouter location="/">
        <ConfirmProvider>
          <StagePublishPane
            overview={bestEffortOverview}
            isAdmin={true}
            locked={false}
            publishProgress={null}
            onRefresh={vi.fn()}
            initialPublishRun={{
              ...samplePublishRun,
              status: 'COMPLETED',
              failed_count: 1,
              breaking_blocked_count: 0,
              error_message: '阶段 ④ 跳过 1 个编译失败的契约包',
            }}
            initialPublishDetails={{
              ...sampleBreakingDetails,
              breaking_items: [],
              conflict_risks: [],
              bundle_results: [
                {
                  bundle_id: 77,
                  git_repo_id: 107,
                  repo_name: 'bad-repo',
                  subsystem_slug: 'order',
                  bundle_name: 'bad-bundle',
                  target_schema_name: 'schema-bad',
                  category: 'BUSINESS',
                  layer: 1,
                  status: 'FAILED',
                  reason: 'schema-bad 编译失败: missing dep',
                },
              ],
            }}
          />
        </ConfirmProvider>
      </StaticRouter>
    ).replace(/<!-- -->/g, '');
    expect(publishFailHtml).toContain('stage4-publish-warning-banner');
    expect(publishFailHtml).toContain('阶段 ④ 跳过 1 个编译失败的契约包');
    expect(publishFailHtml).toContain('编译失败');

    const publishAllFailHtml = renderToString(
      <StaticRouter location="/">
        <ConfirmProvider>
          <StagePublishPane
            overview={failedOverview}
            isAdmin={true}
            locked={false}
            publishProgress={null}
            onRefresh={vi.fn()}
            initialPublishRun={{
              ...samplePublishRun,
              status: 'FAILED',
              failed_count: 2,
              breaking_blocked_count: 0,
              error_message: '全部 2 个契约包编译失败，生效池保持不变',
            }}
            initialPublishDetails={{
              ...sampleBreakingDetails,
              breaking_items: [],
              conflict_risks: [],
              bundle_results: [],
            }}
          />
        </ConfirmProvider>
      </StaticRouter>
    ).replace(/<!-- -->/g, '');
    expect(publishAllFailHtml).toContain('stage4-publish-error-banner');
    expect(publishAllFailHtml).toContain('全部 2 个契约包编译失败，生效池保持不变');
  });

  it('renders stage 2 quarantined banner, jump action, and quarantined files ledger', () => {
    const stage2WarnOverview: PipelineOverviewDTO = {
      ...sampleOverview,
      normalize_stale: false,
      reconcile_stale: false,
      publish_stale: false,
      latest_pipeline_run: {
        id: 601,
        from_stage: 'COLLECT_NORMALIZE',
        current_stage: 'PUBLISH',
        status: 'COMPLETED',
        trigger_source: 'MANUAL',
        duration_ms: 500,
        started_at: '2026-12-17T08:00:00Z',
      },
      stage2: {
        ...sampleOverview.stage2,
        quarantined_count: 2,
      },
    };

    const headerHtml = renderToString(
      <StaticRouter location="/proto-pipeline?stage=normalize">
        <ModuleUserProvider
          value={{ user: adminUser, loadingUser: false, isEmbedded: false, reloadUser: async () => {} }}
        >
          <ConfirmProvider>
            <PipelineStepperHeader
              activeStage="normalize"
              onSelectStage={vi.fn()}
              onJumpToStage={vi.fn()}
              overview={stage2WarnOverview}
              lockHolder={null}
              pipelineProgress={null}
              isAdmin={true}
              running={false}
              fromStage="COLLECT_NORMALIZE"
              onChangeFromStage={vi.fn()}
              onRunAll={vi.fn()}
              onRefresh={vi.fn()}
            />
          </ConfirmProvider>
        </ModuleUserProvider>
      </StaticRouter>
    ).replace(/<!-- -->/g, '');
    expect(headerHtml).toContain('查看清洗隔离 (2)');

    const normalizeBannerHtml = renderToString(
      <StaticRouter location="/proto-pipeline?stage=normalize">
        <ModuleUserProvider
          value={{ user: adminUser, loadingUser: false, isEmbedded: false, reloadUser: async () => {} }}
        >
          <ConfirmProvider>
            <StageNormalizePane
              overview={stage2WarnOverview}
              isAdmin={true}
              locked={false}
              onRefresh={vi.fn()}
              initialRepos={[]}
              initialTotal={0}
            />
          </ConfirmProvider>
        </ModuleUserProvider>
      </StaticRouter>
    ).replace(/<!-- -->/g, '');
    expect(normalizeBannerHtml).toContain('stage2-quarantined-banner');
    expect(normalizeBannerHtml).toContain('stage2-subtab-quarantined');
    expect(normalizeBannerHtml).toContain('隔离文件清单 (2)');

    const quarantinedTabHtml = renderToString(
      <StaticRouter location="/proto-pipeline?stage=normalize">
        <ModuleUserProvider
          value={{ user: adminUser, loadingUser: false, isEmbedded: false, reloadUser: async () => {} }}
        >
          <ConfirmProvider>
            <StageNormalizePane
              overview={stage2WarnOverview}
              isAdmin={true}
              locked={false}
              onRefresh={vi.fn()}
              initialRepos={[]}
              initialTotal={0}
              initialSubTab="quarantined"
              initialQuarantinedTotal={30}
              initialQuarantinedFiles={[
                {
                  id: 701,
                  schema_id: 0,
                  git_repo_id: 12,
                  git_repo_name: 'repo-order-bad',
                  target_schema_name: 'order-bad-schema',
                  category: 'BUSINESS',
                  file_path: 'order/broken.proto',
                  repo_file_path: 'pg/order/broken.proto',
                  package_name: 'order.v1',
                  latest_version: 1,
                  is_active_schema: false,
                  has_source_info: true,
                  pipeline_status: 'QUARANTINED',
                  quarantine_stage: 'NORMALIZE',
                  status_reason: 'PARSE_FAILED: L3:1 syntax error: unexpected EOF',
                  status_reason_zh: '语法解析失败：第 3 行第 1 列：语法错误：文件意外结束（EOF）',
                  source_origin: 'GIT_SYNC',
                  line_count: 10,
                  updated_at: '2026-12-17T08:00:00Z',
                  arch_element_id: 301,
                  arch_element_type: 'module',
                  arch_element_code: 'MOD_ORDER',
                  arch_element_name: '订单服务模块',
                  arch_subsystem_id: 100,
                  arch_subsystem_name: '交易子系统',
                },
                {
                  id: 702,
                  schema_id: 0,
                  git_repo_id: 13,
                  git_repo_name: 'repo-unassigned',
                  target_schema_name: 'unassigned-schema',
                  category: 'BUSINESS',
                  file_path: 'misc/orphan.proto',
                  repo_file_path: 'misc/orphan.proto',
                  package_name: 'misc.v1',
                  latest_version: 1,
                  is_active_schema: false,
                  has_source_info: true,
                  pipeline_status: 'QUARANTINED',
                  quarantine_stage: 'COLLECT',
                  status_reason: 'LFS_POINTER: git-lfs pointer',
                  status_reason_zh: 'Git LFS 指针文件未拉取真实内容',
                  source_origin: 'GIT_SYNC',
                  line_count: 3,
                  updated_at: '2026-12-17T08:00:00Z',
                },
              ]}
            />
          </ConfirmProvider>
        </ModuleUserProvider>
      </StaticRouter>
    ).replace(/<!-- -->/g, '');

    expect(quarantinedTabHtml).toContain('stage-normalize-quarantined-table');
    expect(quarantinedTabHtml).toContain('<th>架构元素</th>');
    expect(quarantinedTabHtml).toContain('repo-order-bad');
    expect(quarantinedTabHtml).toContain('模块');
    expect(quarantinedTabHtml).toContain('订单服务模块');
    expect(quarantinedTabHtml).toContain('交易子系统');
    expect(quarantinedTabHtml).toContain('MOD_ORDER');
    expect(quarantinedTabHtml).toContain('未归属');
    expect(quarantinedTabHtml).toContain('pg/order/broken.proto');
    expect(quarantinedTabHtml).toContain('清洗期');
    expect(quarantinedTabHtml).toContain('语法解析失败：第 3 行第 1 列：语法错误：文件意外结束（EOF）');
    expect(quarantinedTabHtml).toContain('/proto-docs?docs_view=sources&amp;file_id=701');
    expect(quarantinedTabHtml).toContain('共 30 条记录，当前第 1 / 2 页');
  });
});

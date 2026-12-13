import { describe, expect, it } from 'vitest';
import { renderToString } from 'react-dom/server';
import { StaticRouter } from 'react-router-dom/server';
import fs from 'node:fs';
import path from 'node:path';
import { ConfirmProvider, ToastProvider, filterAndPaginateItems } from '@code/common';
import { ModuleUserProvider } from '../context/ModuleUserContext';
import { StagePublishPane } from '../pages/ProtoPipelineWorkbenchPage/StagePublishPane';
import { StageReconcilePane } from '../pages/ProtoPipelineWorkbenchPage/StageReconcilePane';
import { StageNormalizePane } from '../pages/ProtoPipelineWorkbenchPage/StageNormalizePane';
import { DiscoveryProcessTreeTable } from '../pages/DiscoveryWorkbenchPage/DiscoveryProcessTreeTable';
import { LintRuleAndVocabPanel } from '../pages/ProtoSchemaWorkbenchPage/LintRuleAndVocabDrawer';
import type {
  CheckReportDTO,
  CurrentUserProfile,
  DiscoveryProcessGroupDTO,
  GitRepoDTO,
  PipelineOverviewDTO,
  PoolReconcileResponse,
  ProtoPublishRunDTO,
  PublishRunDetailsDTO,
} from '../types';

const adminUser: CurrentUserProfile = {
  id: 1,
  username: 'table_admin',
  name: '管理员',
  roles: ['contract_admin'],
  is_super_admin: false,
  is_module_admin: true,
  required_ad_role: 'contract_admin',
};

const baseOverview: PipelineOverviewDTO = {
  lock_holder: null,
  publish_mode: 'AUTO',
  fanout_warn_threshold: 20,
  block_on_unresolved_conflict: false,
  governance_revision: 1,
  governance_config_sha256: 'abc12345',
  normalize_stale: false,
  normalize_stale_reasons: [],
  reconcile_stale: false,
  reconcile_stale_reasons: [],
  publish_stale: false,
  publish_stale_reasons: [],
  stage1: {
    platform_active_total: 10,
    has_proto_count: 10,
    no_proto_count: 0,
    no_local_cache_count: 0,
    excluded_count: 0,
    sync_failed_count: 0,
    shared_write_enabled: true,
  },
  stage2: {
    total_files: 30,
    normalized_count: 25,
    quarantined_count: 5,
    uservice_count: 10,
    unassigned_repos: 0,
  },
  stage3: {
    conflict_count: 60,
    unresolved_conflict_count: 10,
    auto_fix_count: 60,
    quarantined_count: 60,
    harvested_base_count: 110,
  },
  stage4: {
    active_schema_count: 30,
    active_service_count: 20,
    active_operation_count: 80,
    breaking_blocked_count: 0,
    open_breaking_audit_count: 0,
    pending_upstream_count: 0,
    conflict_blocked_count: 0,
    archived_active_count: 0,
    publish_mode: 'AUTO',
  },
};

function renderWithProviders(ui: React.ReactNode): string {
  return renderToString(
    <StaticRouter location="/">
      <ModuleUserProvider
        value={{
          user: adminUser,
          loadingUser: false,
          isEmbedded: false,
          reloadUser: async () => undefined,
        }}
      >
        <ToastProvider>
          <ConfirmProvider>{ui}</ConfirmProvider>
        </ToastProvider>
      </ModuleUserProvider>
    </StaticRouter>
  ).replace(/<!-- -->/g, '');
}

describe('TablePaginationAndFilters', () => {
  it('StagePublishPane renders toolbar filters and paginates >25 bundle results', () => {
    const bundleResults = Array.from({ length: 30 }, (_, idx) => {
      const num = String(idx + 1).padStart(3, '0');
      return {
        bundle_id: idx + 1,
        git_repo_id: idx + 1,
        bundle_name: `bundle-${num}`,
        repo_name: `repo-${num}`,
        subsystem_slug: 'trade-core',
        target_schema_name: `schema-${num}`,
        category: (idx < 5 ? 'BASE_LIB' : 'BUSINESS') as 'BASE_LIB' | 'BUSINESS',
        layer: idx < 5 ? 0 : 1,
        status: idx % 4 === 0 ? 'BLOCKED_CONFLICT' : 'SKIPPED_UNCHANGED',
        reason: idx % 4 === 0 ? '存在未裁决冲突' : '无变更跳过',
      };
    });

    const publishRun: ProtoPublishRunDTO = {
      id: 101,
      pool_reconcile_run_id: 10,
      status: 'COMPLETED',
      publish_mode: 'AUTO',
      triggered_by: 'admin',
      total_bundles: 30,
      published_count: 0,
      skipped_count: 22,
      breaking_blocked_count: 0,
      conflict_blocked_count: 8,
      pending_upstream_count: 0,
      failed_count: 0,
      fanout_count: 0,
      duration_ms: 120,
      started_at: '2026-11-30T00:00:00Z',
    };

    const details: PublishRunDetailsDTO = {
      publish_mode: 'AUTO',
      pool_reconcile_run_id: 10,
      input_fingerprint: 'fp',
      block_on_unresolved_conflict: false,
      estimated_seconds: 1,
      breaking_audit_count: 0,
      breaking_items: [],
      conflict_risks: [],
      bundle_results: bundleResults,
    };

    const html = renderWithProviders(
      <StagePublishPane
        overview={baseOverview}
        isAdmin
        locked={false}
        publishProgress={null}
        onRefresh={() => undefined}
        initialPublishRun={publishRun}
        initialPublishDetails={details}
      />
    );

    expect(html).toContain('stage4-results-search');
    expect(html).toContain('stage4-results-layer-filter');
    expect(html).toContain('stage4-results-category-filter');
    expect(html).toContain('stage4-results-status-filter');
    expect(html).toContain('bundle-001');
    expect(html).toContain('bundle-025');
    expect(html).not.toContain('bundle-026');
    expect(html).toContain('code-pagination');
    expect(html).toContain('共 30 条记录，当前第 1 / 2 页');
  });

  it('StageReconcilePane removes .slice truncation and paginates 60 conflicts & 110 harvested items', () => {
    const conflicts = Array.from({ length: 60 }, (_, idx) => ({
      logical_path: `pkg/conflict_${String(idx + 1).padStart(3, '0')}.proto`,
      winner_file_id: idx + 1,
      winner_repo_name: `winner-${idx + 1}`,
      content_identical: idx % 2 === 0,
      reason: 'AUTO',
      candidates: [],
    }));
    const autoFixes = Array.from({ length: 60 }, (_, idx) => ({
      repo_name: `repo-${idx + 1}`,
      file_path: `f_${idx + 1}.proto`,
      fix_kind: 'IMPORT_REWRITE',
      old_import: 'old.proto',
      new_import: 'new.proto',
      round: 1,
    }));
    const quarantined = Array.from({ length: 60 }, (_, idx) => ({
      repo_name: `repo-${idx + 1}`,
      logical_path: `bad_${idx + 1}.proto`,
      repo_file_path: `bad_${idx + 1}.proto`,
      is_root_cause: idx === 0,
      error_count: 1,
      reason: 'syntax err',
    }));
    const harvested = Array.from({ length: 110 }, (_, idx) => ({
      logical_path: `base/b_${String(idx + 1).padStart(3, '0')}.proto`,
      source_abs_path: `/cache/b_${idx + 1}.proto`,
      source_priority: 1,
      triggered_by: 'R4',
    }));

    const resp: PoolReconcileResponse = {
      run: {
        id: 77,
        status: 'COMPLETED',
        triggered_by: 'admin',
        config_revision: 1,
        config_sha256: 'abc',
        strip_pg_segment: true,
        closure_only: true,
        total_files: 200,
        service_count: 10,
        closure_file_count: 150,
        harvested_base_count: 110,
        logical_path_count: 180,
        conflict_count: 60,
        auto_fix_count: 60,
        quarantined_count: 60,
        bare_import_expanded_count: 0,
        post_strip_collision_count: 0,
        workspace_version: 'v1',
        duration_ms: 100,
        started_at: '2026-11-30T00:00:00Z',
      },
      report: {
        logical_map: {},
        conflicts,
        auto_fixes: autoFixes,
        quarantined,
        harvested,
        stats: {
          total_files: 200,
          service_count: 10,
          closure_file_count: 150,
          harvested_base_count: 110,
          logical_path_count: 180,
          conflict_count: 60,
          auto_fix_count: 60,
          quarantined_count: 60,
          bare_import_expanded_count: 0,
          post_strip_collision_count: 0,
          r7_rounds: 1,
          r8_rounds: 1,
          compile_error_count: 0,
        },
      },
    };

    const html = renderWithProviders(
      <StageReconcilePane
        overview={baseOverview}
        isAdmin
        locked={false}
        poolProgress={null}
        onRefresh={() => undefined}
        initialReconcileResp={resp}
      />
    );

    expect(html).toContain('同名冲突裁决 (60)');
    expect(html).toContain('共享基座收割 (110)');
    expect(html).toContain('stage-reconcile-conflicts-search');
    expect(html).toContain('pkg/conflict_001.proto');
    expect(html).toContain('pkg/conflict_025.proto');
    expect(html).not.toContain('pkg/conflict_026.proto');
    expect(html).toContain('共 60 条记录，当前第 1 / 3 页');

    // 验证源码不再存在 .slice(0, 50) 或 .slice(0, 100) 硬截断
    const src = fs.readFileSync(
      path.resolve(__dirname, '../pages/ProtoPipelineWorkbenchPage/StageReconcilePane.tsx'),
      'utf-8'
    );
    expect(src).not.toContain('.slice(0, 50)');
    expect(src).not.toContain('.slice(0, 100)');
  });

  it('DiscoveryProcessTreeTable adds enroll/identity/unclaimed filters and paginates >25 processes', () => {
    const processes: DiscoveryProcessGroupDTO[] = Array.from({ length: 30 }, (_, idx) => {
      const num = String(idx + 1).padStart(3, '0');
      return {
        process_key: `fp:proc_${num}`,
        proc_name: `svc_proc_${num}`,
        exe_name: `svc_proc_${num}`,
        cmdline: `/bin/svc_proc_${num}`,
        identity_fingerprint: `fp_${num}`,
        pids: [10000 + idx],
        listen_ports: [20000 + idx],
        observed_role: 'SERVER',
        observed_transports: ['TCP'],
        enroll_status: idx % 2 === 0 ? 'UNENROLLED' : 'ARMED_READY',
        identity_match: idx % 3 === 0 ? 'NEW' : 'MATCHED',
        is_remote_ldc: false,
        claimed_service_count: 0,
        unclaimed_service_count: idx % 2 === 0 ? 1 : 0,
        services: [],
        subscriptions: [],
      };
    });

    const html = renderWithProviders(
      <DiscoveryProcessTreeTable
        localProcesses={processes}
        remoteLdcProcesses={[]}
        scopeTab="local"
        onChangeScopeTab={() => undefined}
        searchQuery=""
        onChangeSearchQuery={() => undefined}
        selectedKeys={new Set(['fp:proc_028'])}
        onToggleSelectKey={() => undefined}
        onToggleSelectAll={() => undefined}
      />
    );

    expect(html).toContain('discovery-enroll-filter');
    expect(html).toContain('discovery-identity-filter');
    expect(html).toContain('discovery-unclaimed-filter');
    expect(html).toContain('svc_proc_001');
    expect(html).toContain('svc_proc_025');
    expect(html).not.toContain('svc_proc_026');
    expect(html).toContain('勾选全部筛选结果 (30)');
    expect(html).toContain('共 30 条记录，当前第 1 / 2 页');
  });

  it('LintRuleAndVocabPanel report tab renders filters and paginates >25 violations', () => {
    const violations = Array.from({ length: 30 }, (_, idx) => {
      const num = String(idx + 1).padStart(3, '0');
      return {
        id: idx + 1,
        report_id: 9,
        rule_code: idx % 2 === 0 ? 'RULE_NAMING' : 'RULE_COMMENT',
        severity: (idx % 3 === 0 ? 'ERROR' : 'WARNING') as 'ERROR' | 'WARNING',
        proto_file: `svc/file_${num}.proto`,
        symbol_path: `pkg.Msg${num}`,
        file_line: idx + 1,
        file_column: 1,
        message: `违规说明 ${num}`,
        suggestion: '修正规范',
        suggestion_source: 'STATIC',
      };
    });

    const report: CheckReportDTO = {
      id: 9,
      trigger_source: 'MANUAL',
      triggered_by: 1,
      status: 'FAILED',
      error_count: 10,
      warning_count: 20,
      info_count: 0,
      duplicate_group_count: 0,
      llm_status: 'DISABLED',
      duration_ms: 42,
      violations,
      duplicate_groups: [],
      created_at: '2026-11-30T00:00:00Z',
    };

    const html = renderWithProviders(
      <LintRuleAndVocabPanel
        open
        embedded
        isAdmin
        initialSubTab="report"
        initialRules={[]}
        initialVocab={[]}
        initialReport={report}
      />
    );

    expect(html).toContain('lint-violations-search');
    expect(html).toContain('lint-violations-severity-filter');
    expect(html).toContain('lint-violations-rule-filter');
    expect(html).toContain('svc/file_001.proto');
    expect(html).toContain('svc/file_025.proto');
    expect(html).not.toContain('svc/file_026.proto');
    expect(html).toContain('共 30 条记录，当前第 1 / 2 页');
  });

  it('StageNormalizePane uses backend has_quarantined pagination without hardcoded 100 slice', () => {
    const repos: GitRepoDTO[] = Array.from({ length: 2 }, (_, idx) => ({
      id: idx + 1,
      platform_repo_id: 100 + idx,
      source_mode: 'PLATFORM_SHARED',
      sync_strategy: 'LOCAL_CACHE_ONLY',
      proto_status: 'HAS_PROTO',
      sync_enabled: true,
      name: `norm-repo-${idx + 1}`,
      provider: 'GITLAB',
      repo_url: 'https://git.example.com/demo.git',
      api_base_url: 'https://git.example.com',
      default_branch: 'main',
      auth_type: 'NONE',
      has_credentials: false,
      credential_hint: '',
      has_webhook_secret: false,
      sync_mode: 'POLL',
      poll_interval_sec: 1800,
      auto_compile: true,
      auto_activate: false,
      lint_on_sync: true,
      last_sync_commit: 'abc1234',
      last_sync_status: 'SUCCESS',
      last_sync_error: '',
      description: '',
      created_by: 1,
      created_at: '2026-11-30T00:00:00Z',
      updated_at: '2026-11-30T00:00:00Z',
      bundles: [],
      quarantined_count: 2,
    }));

    const html = renderWithProviders(
      <StageNormalizePane
        overview={baseOverview}
        isAdmin
        locked={false}
        onRefresh={() => undefined}
        initialRepos={repos}
        initialTotal={40}
      />
    );
    expect(html).toContain('norm-repo-1');
    expect(html).toContain('共 40 条记录，当前第 1 / 2 页');

    const src = fs.readFileSync(
      path.resolve(__dirname, '../pages/ProtoPipelineWorkbenchPage/StageNormalizePane.tsx'),
      'utf-8'
    );
    expect(src).toContain('has_quarantined');
    expect(src).not.toContain('page_size: filterMode === \'quarantined\' ? 100');
  });

  it('filterAndPaginateItems supports cross-page filtering and safe page clamping', () => {
    const rows = Array.from({ length: 40 }, (_, i) => ({
      id: i + 1,
      name: `item-${i + 1}`,
      status: i % 2 === 0 ? 'ERR' : 'OK',
    }));

    const page2 = filterAndPaginateItems(rows, {
      search: 'item-',
      searchFields: (r) => [r.name],
      filters: { status: 'ERR' },
      filterPredicates: { status: (r, v) => r.status === v },
      page: 2,
      pageSize: 15,
    });
    expect(page2.filteredTotal).toBe(20);
    expect(page2.safePage).toBe(2);
    expect(page2.pageItems).toHaveLength(5);

    const clamped = filterAndPaginateItems(rows, {
      search: 'item-10',
      searchFields: (r) => [r.name],
      page: 5,
      pageSize: 15,
    });
    expect(clamped.filteredTotal).toBe(1);
    expect(clamped.safePage).toBe(1);
    expect(clamped.pageItems[0].name).toBe('item-10');
  });
});

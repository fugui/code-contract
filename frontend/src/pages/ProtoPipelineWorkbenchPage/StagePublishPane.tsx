import React, { useCallback, useEffect, useMemo, useState } from 'react';
import {
  AlertTriangle,
  CheckCircle2,
  Layers,
  Play,
  ShieldCheck,
} from 'lucide-react';
import { Pagination, TableToolbar, useClientTable, useConfirm, usePaginationState } from '@code/common';
import * as schemaApi from '../../api/schema';
import { ModuleLink } from '../../components/ModuleLink';
import { useModuleNavigate } from '../../hooks/useModulePath';
import { useToast } from '../../utils/toast';
import { SchemaAssetLedgerTable } from '../ProtoSchemaWorkbenchPage/SchemaAssetLedgerTable';
import { SchemaAssetInspectDrawer } from '../ProtoSchemaWorkbenchPage/SchemaAssetInspectDrawer';
import type {
  PipelineOverviewDTO,
  ProtoPublishRunDTO,
  ProtoSchemaLedgerItemDTO,
  PublishProgressEventPayload,
  PublishRunDetailsDTO,
} from '../../types';

export interface StagePublishPaneProps {
  overview: PipelineOverviewDTO | null;
  isAdmin: boolean;
  locked: boolean;
  publishProgress: PublishProgressEventPayload | null;
  focusStatusFilter?: { status: string; seq: number } | null;
  onRefresh: () => void;
  initialPublishRun?: ProtoPublishRunDTO | null;
  initialPublishDetails?: PublishRunDetailsDTO | null;
  initialSubTab?: 'results' | 'ledger';
  initialLedgerSchemas?: ProtoSchemaLedgerItemDTO[];
}

function renderBundleStatusBadge(status: string) {
  switch (status) {
    case 'PUBLISHED':
      return <span className="code-badge code-badge-success">已发布生效</span>;
    case 'SKIPPED_UNCHANGED':
      return <span className="code-badge code-badge-neutral">无变更跳过</span>;
    case 'BLOCKED_BREAKING':
      return <span className="code-badge code-badge-danger">待审破坏性变更</span>;
    case 'BLOCKED_CONFLICT':
      return <span className="code-badge code-badge-warning">未裁决冲突阻断</span>;
    case 'PENDING_UPSTREAM':
      return <span className="code-badge code-badge-warning">等待上游放行</span>;
    case 'PENDING':
      return <span className="code-badge code-badge-info">待确认生效</span>;
    case 'FAILED':
      return <span className="code-badge code-badge-danger">编译失败</span>;
    default:
      return <span className="code-badge code-badge-danger">{status}</span>;
  }
}

export const StagePublishPane: React.FC<StagePublishPaneProps> = ({
  overview,
  isAdmin,
  locked,
  publishProgress,
  focusStatusFilter,
  onRefresh,
  initialPublishRun = null,
  initialPublishDetails = null,
  initialSubTab = 'results',
  initialLedgerSchemas,
}) => {
  const navigate = useModuleNavigate();
  const toast = useToast();
  const confirmDialog = useConfirm();

  const [subTab, setSubTab] = useState<'results' | 'ledger'>(initialSubTab);
  const [publishRun, setPublishRun] = useState<ProtoPublishRunDTO | null>(initialPublishRun);
  const [publishDetails, setPublishDetails] = useState<PublishRunDetailsDTO | null>(
    initialPublishDetails
  );
  const [reason, setReason] = useState('');

  const [publishing, setPublishing] = useState(false);
  const [confirming, setConfirming] = useState(false);

  // 生效契约版本状态
  const {
    page: ledgerPage,
    pageSize: ledgerPageSize,
    setPage: setLedgerPage,
    setPageSize: setLedgerPageSize,
  } = usePaginationState({ defaultPageSize: 25 });
  const [ledgerSchemas, setLedgerSchemas] = useState<ProtoSchemaLedgerItemDTO[]>(
    initialLedgerSchemas ?? []
  );
  const [ledgerTotal, setLedgerTotal] = useState<number>(initialLedgerSchemas?.length ?? 0);
  const [ledgerLoading, setLedgerLoading] = useState(false);
  const [selectedCategory, setSelectedCategory] = useState('');
  const [sourceTypeFilter, setSourceTypeFilter] = useState('');
  const [ledgerSearch, setLedgerSearch] = useState('');
  const [inspectDrawerOpen, setInspectDrawerOpen] = useState(false);
  const [inspectSchema, setInspectSchema] = useState<ProtoSchemaLedgerItemDTO | null>(null);

  const loadPublishState = useCallback(async () => {
    try {
      const latestRes = await schemaApi.fetchLatestProtoPublishRun();
      setPublishRun(latestRes.run);
      setPublishDetails(latestRes.details);
    } catch {
      // 忽略初次无发布记录情形
    }
  }, []);

  const loadLedgerSchemas = useCallback(async () => {
    setLedgerLoading(true);
    try {
      const res = await schemaApi.listProtoSchemas({
        category: selectedCategory || undefined,
        active_only: true,
        source_type: sourceTypeFilter || undefined,
        search: ledgerSearch || undefined,
        latest_only: true,
        page: ledgerPage,
        page_size: ledgerPageSize,
      });
      setLedgerSchemas(res.items ?? []);
      setLedgerTotal(res.total ?? 0);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '加载生效契约版本台账失败');
    } finally {
      setLedgerLoading(false);
    }
  }, [selectedCategory, sourceTypeFilter, ledgerSearch, ledgerPage, ledgerPageSize, toast]);

  useEffect(() => {
    if (initialPublishRun !== null || initialPublishDetails !== null) return;
    void loadPublishState();
  }, [
    loadPublishState,
    initialPublishRun,
    initialPublishDetails,
    overview?.stage4.latest_run?.id,
    overview?.stage4.latest_run?.status,
    overview?.latest_pipeline_run?.id,
    overview?.latest_pipeline_run?.status,
  ]);

  useEffect(() => {
    if (subTab !== 'ledger' || initialLedgerSchemas !== undefined) return;
    void loadLedgerSchemas();
  }, [subTab, initialLedgerSchemas, loadLedgerSchemas, overview?.active_fingerprint]);

  const handlePublishNow = async () => {
    if (!isAdmin || locked) return;
    setPublishing(true);
    try {
      const res = await schemaApi.publishProtoPipeline({
        pool_reconcile_run_id: overview?.stage3.latest_run?.id,
      });
      setPublishRun(res.run);
      setPublishDetails(res.details);
      if (res.run.status === 'PREVIEW_READY') {
        toast.info('已完成 PREVIEW 模式预编译，请审核下方报告后点击「确认切入生效池」');
      } else if (res.run.status === 'PARTIAL_BLOCKED') {
        toast.warning('整池发布受阻，当前契约保持不变。请核对变更后再操作。');
      } else {
        toast.success(`发布完成，更新 ${res.run.published_count} 个契约包，${res.run.skipped_count} 个无变化。`);
      }
      await loadPublishState();
      if (subTab === 'ledger') {
        await loadLedgerSchemas();
      }
      onRefresh();
    } catch (err) {
      toast.error((err as Error).message || '拓扑编译发布失败');
    } finally {
      setPublishing(false);
    }
  };

  const handleConfirmPreview = async () => {
    if (!publishRun || !isAdmin || locked) return;
    const ok = await confirmDialog({
      title: '确认正式发布生效',
      content: `确定将预编译批次 #${publishRun.id} 中的契约描述集原子切入生效池吗？`,
      confirmText: '确认生效',
      cancelText: '取消',
    });
    if (!ok) return;
    setConfirming(true);
    try {
      const res = await schemaApi.confirmPreviewPublishRun(publishRun.id);
      setPublishRun(res.run);
      setPublishDetails(res.details);
      toast.success(`预览发布批次 #${res.run.id} 已正式生效`);
      await loadPublishState();
      onRefresh();
    } catch (err) {
      toast.error((err as Error).message || '确认切入生效池失败');
    } finally {
      setConfirming(false);
    }
  };

  const handleCandidate = async (approve: boolean) => {
    if (!publishRun || !isAdmin || locked || confirming) return;
    const ok = await confirmDialog({
      title: approve ? '批准整池发布' : '取消本次候选',
      content: approve ? '全部列出的变更将同时生效。依赖已移除接口的调用可能失败。' : '将清理本次候选，保留当前契约。',
      confirmText: approve ? '批准并发布' : '清理候选',
    });
    if (!ok) return;
    setConfirming(true);
    try {
      if (approve) {
        await schemaApi.approvePublishRunBreaking(publishRun.id, {
          schema_ids: breakingItems.map((item) => item.schema_id),
          breaking_reason: reason.trim(),
        });
      } else {
        await schemaApi.cancelPublishCandidate(publishRun.id);
      }
      setReason('');
      toast.success(approve ? '整池契约已更新' : '已取消候选');
      await loadPublishState();
      onRefresh();
    } catch (error) {
      toast.error((error as Error).message);
    } finally {
      setConfirming(false);
    }
  };
  const stage4 = overview?.stage4;
  const breakingItems = publishDetails?.breaking_items || [];
  const conflictRisks = publishDetails?.conflict_risks || [];
  const bundleResults = useMemo(() => publishDetails?.bundle_results || [], [publishDetails?.bundle_results]);

  const layerOptions = useMemo(() => {
    const layers = Array.from(new Set(bundleResults.map((b) => `L${b.layer}`))).sort();
    return [{ value: 'ALL', label: '全部拓扑层' }, ...layers.map((l) => ({ value: l, label: l }))];
  }, [bundleResults]);

  const categoryOptions = useMemo(() => {
    const cats = Array.from(new Set(bundleResults.map((b) => b.category).filter(Boolean))).sort();
    return [{ value: 'ALL', label: '全部类别' }, ...cats.map((c) => ({ value: c, label: c }))];
  }, [bundleResults]);

  const resultsTable = useClientTable(bundleResults, {
    defaultPageSize: 25,
    resetKey: publishRun?.id ?? 0,
    defaultFilters: { layer: 'ALL', category: 'ALL', status: 'ALL' },
    searchFields: (br) => [
      br.bundle_name,
      br.repo_name,
      br.target_schema_name,
      br.reason,
      ...(br.blocked_by_bundles ?? []),
    ],
    filterPredicates: {
      layer: (br, val) => `L${br.layer}` === val,
      category: (br, val) => br.category === val,
      status: (br, val) =>
        val === 'ABNORMAL'
          ? br.status !== 'PUBLISHED' && br.status !== 'SKIPPED_UNCHANGED'
          : br.status === val,
    },
  });

  const { setFilter: setResultsFilter } = resultsTable;
  useEffect(() => {
    if (!focusStatusFilter) return;
    setSubTab('results');
    setResultsFilter('status', focusStatusFilter.status);
  }, [focusStatusFilter, setResultsFilter]);


  return (
    <div className="ppipe-panel-card" data-testid="stage-publish-pane">
      <div className="ppipe-panel-header">
        <h3>
          <ShieldCheck size={17} /> 阶段 ④ · 整池编译与发布
        </h3>
        <div className="ppipe-actions-row">
          <ModuleLink to="/proto-docs" className="btn btn-secondary btn-sm">
            前往契约中心
          </ModuleLink>
          <span className="pdoc-pill">
            发布模式：<strong>{overview?.publish_mode || 'AUTO'}</strong>
          </span>
          {isAdmin && (
            <>
              <button
                type="button"
                className="btn btn-primary btn-sm"
                data-testid="publish-workspace-btn"
                onClick={() => void handlePublishNow()}
                disabled={publishing || locked}
              >
                <Play size={14} /> {publishing ? '正在编译发布...' : '发布当前已收敛工作区'}
              </button>
            </>
          )}
        </div>
      </div>

      {overview?.reconcile_stale && (
        <div className="ppipe-alert ppipe-alert--danger">
          <div style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
            <AlertTriangle size={15} />
            <span>
              当前阶段 ③ 收敛结果已过期或尚未就绪，直接发布将被安全拦截 (409 RECONCILE_STALE)。请先执行阶段 ③ 或点击顶部「一键执行流水线」。
            </span>
          </div>
        </div>
      )}

      {publishProgress && publishProgress.status === 'RUNNING' && (
        <div className="ppipe-progress-banner">
          <span>
            拓扑发布 #{publishProgress.run_id}：{publishProgress.processed_bundles}/
            {publishProgress.total_bundles} 包 · {publishProgress.message}
          </span>
        </div>
      )}

      <div className="ppipe-kpi-grid">
        <div className="ppipe-kpi-item">
          <div className="ppipe-kpi-label">生效描述集</div>
          <div className="ppipe-kpi-value">{stage4?.active_schema_count ?? 0}</div>
        </div>
        <div className="ppipe-kpi-item">
          <div className="ppipe-kpi-label">生效服务数</div>
          <div className="ppipe-kpi-value">{stage4?.active_service_count ?? 0}</div>
        </div>
        <div className="ppipe-kpi-item">
          <div className="ppipe-kpi-label">生效方法数</div>
          <div className="ppipe-kpi-value">{stage4?.active_operation_count ?? 0}</div>
        </div>
        <div className="ppipe-kpi-item">
          <div className="ppipe-kpi-label">待确认破坏性审计</div>
          <div className="ppipe-kpi-value">
            <ModuleLink
              to="/proto-governance?gov_tab=breaking-audit"
              style={{ color: 'inherit', textDecoration: 'none' }}
              title="前往规范与 MR 门禁查看破坏性变更审计"
            >
              {stage4?.open_breaking_audit_count ?? 0}
            </ModuleLink>
          </div>
        </div>
        <div className="ppipe-kpi-item">
          <div className="ppipe-kpi-label">等待上游传播</div>
          <div className="ppipe-kpi-value">{stage4?.pending_upstream_count ?? 0}</div>
        </div>
      </div>

      {publishRun?.status === 'FAILED' && (
        <div className="ppipe-alert ppipe-alert--danger" role="alert" data-testid="stage4-publish-error-banner">
          <div style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
            <AlertTriangle size={15} />
            <span>
              发布批次 <strong>#{publishRun.id}</strong> 编译发布失败：
              {publishRun.error_message || '拓扑编译或试验池校验失败'}
            </span>
          </div>
          {bundleResults.some((br) => br.status === 'FAILED') && (
            <button
              type="button"
              className="btn btn-secondary btn-xs"
              onClick={() => {
                setSubTab('results');
                resultsTable.setFilter('status', 'FAILED');
              }}
            >
              仅看失败契约包
            </button>
          )}
        </div>
      )}

      {publishRun &&
        publishRun.status !== 'FAILED' &&
        (publishRun.failed_count > 0 || Boolean(publishRun.error_message)) && (
          <div className="ppipe-alert ppipe-alert--warning" data-testid="stage4-publish-warning-banner">
            <div style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
              <AlertTriangle size={15} />
              <span>
                {publishRun.error_message ||
                  `本次发布已跳过 ${publishRun.failed_count} 个编译失败的契约包，其余契约包已继续发布。`}
              </span>
            </div>
            {(publishRun.failed_count > 0 || bundleResults.some((br) => br.status === 'FAILED')) && (
              <button
                type="button"
                className="btn btn-secondary btn-xs"
                onClick={() => {
                  setSubTab('results');
                  resultsTable.setFilter('status', 'FAILED');
                }}
              >
                仅看失败契约包 ({publishRun.failed_count})
              </button>
            )}
          </div>
        )}

      {publishRun?.status === 'PREVIEW_READY' && (
        <div className="ppipe-alert ppipe-alert--success" data-testid="preview-confirm-banner">
          <div style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
            <CheckCircle2 size={16} />
            <span>
              预览发布批次 <strong>#{publishRun.id}</strong> 已全部通过编译与兼容性校验，尚未切入线上生效池。
            </span>
          </div>
          {isAdmin && (
            <button
              type="button"
              className="btn btn-primary btn-sm"
              data-testid="confirm-preview-publish-btn"
              onClick={() => void handleConfirmPreview()}
              disabled={confirming || locked}
            >
              {confirming ? '正在切入...' : '确认切入生效池'}
            </button>
          )}
        </div>
      )}

      {conflictRisks.length > 0 && (
        <div className="ppipe-alert ppipe-alert--warning">
          <div>
            <strong>跨仓内容不等价冲突提示（{conflictRisks.length} 个契约包）：</strong>
            {conflictRisks.map((r) => `${r.bundle_name} (${r.logical_paths.join(', ')})`).join('；')}
          </div>
        </div>
      )}

      {breakingItems.length > 0 && (
        <div className="ppipe-alert ppipe-alert--warning" data-testid="breaking-audit-notice">
          <div>
            <strong>检测到破坏性变更，涉及 {breakingItems.length} 个契约包</strong>
            {breakingItems.map((item) => (
              <details key={item.schema_id}>
                <summary>{item.target_schema_name} · {item.breaking_rules.length} 项</summary>
                <ul>{item.breaking_rules.map((rule, index) => (
                  <li key={index}>{rule.symbol} · {rule.message}</li>
                ))}</ul>
              </details>
            ))}
            {publishRun?.status === 'PARTIAL_BLOCKED' && (
              <>
                <p>整池尚未切换。确认已处理所有受影响的调用后再批准发布。</p>
                {isAdmin && <>
                  <label>放行原因（至少 8 字）
                    <textarea value={reason} onChange={(event) => setReason(event.target.value)} />
                  </label>
                  <button type="button" className="btn btn-primary" disabled={locked || confirming || [...reason.trim()].length < 8}
                    onClick={() => void handleCandidate(true)}>批准整池发布</button>
                </>}
              </>
            )}
          </div>
        </div>
      )}
      {isAdmin && (publishRun?.status === 'PREVIEW_READY' || publishRun?.status === 'PARTIAL_BLOCKED') && (
        <button type="button" className="btn btn-secondary" disabled={locked || confirming}
          onClick={() => void handleCandidate(false)}>取消候选</button>
      )}

      {/* 中部视图切换：本次拓扑发布结果 vs 生效契约版本 */}
      <div className="ppipe-subtabs" role="tablist" aria-label="阶段 ④ 发布与契约版本视图">
        <button
          type="button"
          role="tab"
          data-testid="stage4-subtab-results"
          aria-selected={subTab === 'results'}
          className={`btn btn-sm ${subTab === 'results' ? 'btn-primary' : 'btn-secondary'}`}
          onClick={() => setSubTab('results')}
        >
          本次拓扑发布结果 ({bundleResults.length})
        </button>
        <button
          type="button"
          role="tab"
          data-testid="stage4-subtab-ledger"
          aria-selected={subTab === 'ledger'}
          className={`btn btn-sm ${subTab === 'ledger' ? 'btn-primary' : 'btn-secondary'}`}
          onClick={() => setSubTab('ledger')}
        >
          <Layers size={14} /> 生效契约版本
        </button>
      </div>

      {subTab === 'results' ? (
        <div className="ppipe-ledger-section">
          <TableToolbar
            search={resultsTable.search}
            onSearchChange={resultsTable.setSearch}
            searchPlaceholder="搜索契约包、代码仓、描述集或阻断原因..."
            searchTestId="stage4-results-search"
            filters={[
              {
                key: 'layer',
                ariaLabel: '按拓扑层过滤',
                value: resultsTable.filters.layer,
                onChange: (val) => resultsTable.setFilter('layer', val),
                options: layerOptions,
                testId: 'stage4-results-layer-filter',
              },
              {
                key: 'category',
                ariaLabel: '按契约类别过滤',
                value: resultsTable.filters.category,
                onChange: (val) => resultsTable.setFilter('category', val),
                options: categoryOptions,
                testId: 'stage4-results-category-filter',
              },
              {
                key: 'status',
                ariaLabel: '按发布结论过滤',
                value: resultsTable.filters.status,
                onChange: (val) => resultsTable.setFilter('status', val),
                options: [
                  { value: 'ALL', label: '全部发布结论' },
                  { value: 'ABNORMAL', label: '仅看异常 / 阻断项' },
                  { value: 'PUBLISHED', label: '已发布生效' },
                  { value: 'SKIPPED_UNCHANGED', label: '无变更跳过' },
                  { value: 'BLOCKED_BREAKING', label: '待审破坏性变更' },
                  { value: 'BLOCKED_CONFLICT', label: '未裁决冲突阻断' },
                  { value: 'PENDING_UPSTREAM', label: '等待上游放行' },
                  { value: 'PENDING', label: '待确认生效' },
                  { value: 'FAILED', label: '编译失败' },
                ],
                testId: 'stage4-results-status-filter',
              },
            ]}
            totalCount={resultsTable.totalItems}
            filteredCount={resultsTable.filteredTotal}
            hasActiveFilter={resultsTable.hasActiveFilter}
            onReset={resultsTable.resetFilters}
          />
          <div className="ppipe-table-wrap">
            <table className="ppipe-table" data-testid="stage4-publish-results-table">
              <thead>
                <tr>
                  <th>拓扑层</th>
                  <th>契约包</th>
                  <th>目标描述集</th>
                  <th>类别</th>
                  <th>发布结论</th>
                  <th>说明 / 下游依赖阻断</th>
                </tr>
              </thead>
              <tbody>
                {resultsTable.pageItems.length === 0 ? (
                  <tr>
                    <td colSpan={6} style={{ textAlign: 'center', color: 'var(--color-text-secondary)' }}>
                      {bundleResults.length === 0
                        ? '暂无最近一次拓扑发布记录，可点击右上角「发布当前已收敛工作区」生成契约资产'
                        : '当前筛选条件下无匹配的拓扑发布结果'}
                    </td>
                  </tr>
                ) : (
                  resultsTable.pageItems.map((br) => (
                    <tr key={br.bundle_id}>
                      <td>L{br.layer}</td>
                      <td>
                        <strong>{br.bundle_name}</strong>
                        <div style={{ fontSize: '11px', color: 'var(--color-text-secondary)' }}>
                          {br.repo_name}
                        </div>
                      </td>
                      <td>
                        <code>{br.target_schema_name}</code>
                      </td>
                      <td>{br.category}</td>
                      <td>{renderBundleStatusBadge(br.status)}</td>
                      <td>
                        {br.reason || '-'}
                        {br.blocked_by_bundles && br.blocked_by_bundles.length > 0 && (
                          <div style={{ fontSize: '11px', color: 'var(--color-text-secondary)' }}>
                            阻塞上游：{br.blocked_by_bundles.join(', ')}
                          </div>
                        )}
                      </td>
                    </tr>
                  ))
                )}
              </tbody>
            </table>
          </div>
          {resultsTable.filteredTotal > 0 && (
            <div className="ppipe-pagination-wrap">
              <Pagination {...resultsTable.paginationProps} />
            </div>
          )}
        </div>
      ) : (
        <div data-testid="stage4-schema-ledger-panel">
          <SchemaAssetLedgerTable
            schemas={ledgerSchemas}
            total={ledgerTotal}
            page={ledgerPage}
            pageSize={ledgerPageSize}
            onPageChange={setLedgerPage}
            onPageSizeChange={setLedgerPageSize}
            selectedCategory={selectedCategory}
            onCategoryChange={(cat) => {
              setSelectedCategory(cat);
              setLedgerPage(1);
            }}
            sourceTypeFilter={sourceTypeFilter}
            onSourceTypeFilterChange={(src) => {
              setSourceTypeFilter(src);
              setLedgerPage(1);
            }}
            searchKeyword={ledgerSearch}
            onSearchChange={(kw) => {
              setLedgerSearch(kw);
              setLedgerPage(1);
            }}
            loading={ledgerLoading}
            onInspect={(s) => {
              setInspectSchema(s);
              setInspectDrawerOpen(true);
            }}
            onDownload={(s) => void schemaApi.downloadProtoSchema(s.id, s.file_name)}
          />
        </div>
      )}

      <SchemaAssetInspectDrawer
        open={inspectDrawerOpen}
        onClose={() => {
          setInspectDrawerOpen(false);
          setInspectSchema(null);
        }}
        schema={inspectSchema}
        onNavigateToCatalog={(sid) => {
          setInspectDrawerOpen(false);
          navigate(`/proto-docs?docs_view=reference&schema_id=${sid}`);
        }}
      />

    </div>
  );
};

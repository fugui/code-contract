import React, { useCallback, useEffect, useState } from 'react';
import { AlertTriangle, Eye, RefreshCw, Wrench } from 'lucide-react';
import { useSearchParams } from 'react-router-dom';
import { EmptyState, Modal, Pagination, usePaginationState } from '@code/common';
import {
  formatGenerateRemediationSummary,
  generateRemediationPlans,
  getRemediationPlan,
  listRemediationPlans,
} from '../../api/remediation';
import { useModuleUser } from '../../context/ModuleUserContext';
import { useProductContext } from '../../context/ProductContext';
import { useToast } from '../../utils/toast';
import { RemediationPlanDetailDrawer } from './RemediationPlanDetailDrawer';
import type {
  GenerateRemediationPlansResponse,
  RemediationPlanDetail,
  RemediationPlanListItem,
  RemediationWave,
} from '../../types/remediation';
import './ProtoRemediationWorkbenchPage.css';

export interface ProtoRemediationWorkbenchPageProps {
  initialPlans?: RemediationPlanListItem[];
  initialTotal?: number;
  initialDetail?: RemediationPlanDetail | null;
}

function listStatusBadge(status: string): string {
  switch (status) {
    case 'VERIFIED':
      return 'code-badge code-badge--success';
    case 'APPROVED':
    case 'PARTIALLY_APPROVED':
      return 'code-badge code-badge--primary';
    case 'DRAFT':
    case 'IN_REVIEW':
      return 'code-badge code-badge--warning';
    default:
      return 'code-badge code-badge--secondary';
  }
}

export const ProtoRemediationWorkbenchPage: React.FC<ProtoRemediationWorkbenchPageProps> = ({
  initialPlans,
  initialTotal,
  initialDetail = null,
}) => {
  const { user } = useModuleUser();
  const { activeProduct, activeProductId } = useProductContext();
  const toast = useToast();
  const [searchParams, setSearchParams] = useSearchParams();

  const isAdmin = Boolean(user?.is_super_admin || user?.is_module_admin);
  const { page, pageSize, setPage, setPageSize, resetPage } = usePaginationState({
    defaultPageSize: 25,
  });

  const [statusFilter, setStatusFilter] = useState<string>(() => searchParams.get('status') || '');
  const [waveFilter, setWaveFilter] = useState<string>(() => searchParams.get('wave') || 'WAVE_1');
  const [keyword, setKeyword] = useState<string>(() => searchParams.get('keyword') || '');

  const [plans, setPlans] = useState<RemediationPlanListItem[]>(initialPlans ?? []);
  const [total, setTotal] = useState<number>(initialTotal ?? (initialPlans?.length ?? 0));
  const [loading, setLoading] = useState<boolean>(initialPlans === undefined);

  const [detailOpen, setDetailOpen] = useState<boolean>(Boolean(initialDetail));
  const [detailLoading, setDetailLoading] = useState<boolean>(false);
  const [detailPlan, setDetailPlan] = useState<RemediationPlanDetail | null>(initialDetail);

  // 管理员生成整改计划弹窗
  const [diagnostic, setDiagnostic] = useState<{
    productId: typeof activeProductId;
    gaps: GenerateRemediationPlansResponse['ownership_gaps'];
  }>();
  const gaps = diagnostic?.productId === activeProductId ? diagnostic?.gaps : undefined;
  const [generateModalOpen, setGenerateModalOpen] = useState(false);
  const [generateWave, setGenerateWave] = useState<RemediationWave>('WAVE_1');
  const [forceRefresh, setForceRefresh] = useState(false);
  const [generating, setGenerating] = useState(false);

  const loadPlans = useCallback(async () => {
    setLoading(true);
    try {
      const resp = await listRemediationPlans({
        status: statusFilter || undefined,
        wave: waveFilter || undefined,
        keyword: keyword.trim() || undefined,
        page,
        page_size: pageSize,
      });
      setPlans(resp.items ?? []);
      setTotal(resp.total ?? 0);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '加载源码整改计划列表失败');
    } finally {
      setLoading(false);
    }
  }, [statusFilter, waveFilter, keyword, page, pageSize, toast]);

  const loadDetail = useCallback(
    async (planId: string) => {
      if (!planId) return;
      setDetailOpen(true);
      setDetailLoading(true);
      try {
        const detail = await getRemediationPlan(planId);
        setDetailPlan(detail);
      } catch (err) {
        toast.error(err instanceof Error ? err.message : '加载整改计划详情失败');
      } finally {
        setDetailLoading(false);
      }
    },
    [toast]
  );

  useEffect(() => {
    if (initialPlans === undefined) {
      void loadPlans();
    }
  }, [initialPlans, loadPlans, activeProductId]);

  const deepLinkPlanId = searchParams.get('plan_id') || '';
  useEffect(() => {
    if (deepLinkPlanId && initialDetail === null) {
      void loadDetail(deepLinkPlanId);
    }
  }, [deepLinkPlanId, initialDetail, loadDetail]);

  const openPlanDrawer = (planId: string) => {
    const next = new URLSearchParams(searchParams);
    next.set('plan_id', planId);
    setSearchParams(next, { replace: true });
    void loadDetail(planId);
  };

  const closePlanDrawer = () => {
    setDetailOpen(false);
    if (searchParams.has('plan_id')) {
      const next = new URLSearchParams(searchParams);
      next.delete('plan_id');
      setSearchParams(next, { replace: true });
    }
  };

  const handleGenerate = async () => {
    setGenerating(true);
    try {
      const res = await generateRemediationPlans({
        wave: generateWave,
        force_refresh: forceRefresh,
      });
      setDiagnostic({ productId: activeProductId, gaps: res.ownership_gaps });
      toast.success(formatGenerateRemediationSummary(res));
      setGenerateModalOpen(false);
      await loadPlans();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '生成整改计划失败');
    } finally {
      setGenerating(false);
    }
  };

  return (
    <div className="prem-page" data-testid="proto-remediation-workbench-page">
      <div className="prem-header">
        <div>
          <h1 className="prem-title">
            <Wrench size={20} />
            <span>
              源码整改建议
              {activeProduct ? ` · ${activeProduct.name}` : ''}
            </span>
          </h1>
          <p className="prem-subtitle">
            查看仓库的契约整改建议和审批进度。平台不会直接修改业务仓库。
          </p>
        </div>

        <div style={{ display: 'flex', gap: 8 }}>
          <button
            type="button"
            className="btn btn-secondary"
            onClick={() => void loadPlans()}
            disabled={loading}
          >
            <RefreshCw size={14} /> 刷新列表
          </button>
          {isAdmin && (
            <button
              type="button"
              className="btn btn-primary"
              onClick={() => setGenerateModalOpen(true)}
            >
              <Wrench size={14} /> 生成 / 刷新整改计划
            </button>
          )}
        </div>
      </div>

      {!!gaps?.length && (
        <details className="code-card">
          <summary>待裁决文件 {gaps.length} 个</summary>
          <ul>
            {gaps.map((gap) => (
              <li key={`${gap.git_repo_id}/${gap.file_path}`}>
                仓 #{gap.git_repo_id} · <code>{gap.file_path}</code> · {gap.reason}
              </li>
            ))}
          </ul>
        </details>
      )}

      <div className="code-card prem-toolbar">
        <div className="prem-filters">
          <select
            aria-label="计划状态筛选"
            className="prem-select"
            value={statusFilter}
            onChange={(e) => {
              setStatusFilter(e.target.value);
              resetPage();
            }}
          >
            <option value="">全部状态</option>
            <option value="DRAFT">待审阅 (DRAFT)</option>
            <option value="IN_REVIEW">审阅中 (IN_REVIEW)</option>
            <option value="APPROVED">已冻结 (APPROVED)</option>
            <option value="PARTIALLY_APPROVED">部分冻结 (PARTIALLY_APPROVED)</option>
            <option value="VERIFIED">已核销 (VERIFIED)</option>
            <option value="EXPIRED">已过期 (EXPIRED)</option>
            <option value="SUPERSEDED">已被替代 (SUPERSEDED)</option>
          </select>

          <select
            aria-label="整改波次筛选"
            className="prem-select"
            value={waveFilter}
            onChange={(e) => {
              setWaveFilter(e.target.value);
              resetPage();
            }}
          >
            <option value="WAVE_1">WAVE_1 (L1 源码卫生)</option>
            <option value="">全部波次</option>
          </select>

          <input
            type="text"
            aria-label="搜索仓库或子系统"
            className="prem-input"
            value={keyword}
            onChange={(e) => {
              setKeyword(e.target.value);
              resetPage();
            }}
            placeholder="按仓库名称、子系统或计划 ID 筛选..."
          />
        </div>

        <span className="text-secondary" style={{ fontSize: '0.85rem' }}>
          共 {total} 份整改计划
        </span>
      </div>

      <div className="code-card code-page-main-card">
        {loading ? (
          <div className="code-page-state">
            正在加载整改计划...
          </div>
        ) : plans.length === 0 ? (
          <div className="code-page-state">
            <EmptyState
              title="暂无源码整改计划"
              description="当前产品暂无匹配的整改计划。管理员可生成计划，查看按责任元素分组的建议和待裁决文件。"
            />
          </div>
        ) : (
          <div className="prem-table-wrap">
            <table className="prem-table">
              <thead>
                <tr>
                  <th>业务仓 / 子系统</th>
                  <th>波次 / 版本</th>
                  <th>状态与基线</th>
                  <th>建议统计 (批准/核销/总数)</th>
                  <th>人工待办</th>
                  <th>过期时间</th>
                  <th>操作</th>
                </tr>
              </thead>
              <tbody>
                {plans.map((p) => (
                  <tr key={p.plan_id}>
                    <td>
                      <div style={{ fontWeight: 600 }}>{p.repo_name}</div>
                      <div className="text-secondary" style={{ fontSize: '0.8rem' }}>
                        {p.subsystem_code || '-'} ·{' '}
                        {p.responsibility_element_id ? `责任元素 #${p.responsibility_element_id} · ` : ''}
                        <span className="prem-mono">{p.plan_id}</span>
                      </div>
                    </td>
                    <td>
                      <span className="code-badge code-badge--secondary">
                        {p.wave} · v{p.plan_version}
                      </span>
                    </td>
                    <td>
                      <div style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
                        <span className={listStatusBadge(p.status)}>{p.status}</span>
                        {p.is_base_commit_stale && (
                          <span className="code-badge code-badge--warning" title="仓最新同步提交已变化，建议刷新计划">
                            <AlertTriangle size={11} /> 基线已漂移
                          </span>
                        )}
                      </div>
                    </td>
                    <td>
                      <span className="prem-mono">
                        {p.approved_auto_fix_count} / {p.verified_count} / {p.total_items}
                      </span>
                    </td>
                    <td>{p.manual_only_count}</td>
                    <td>{p.expires_at ? new Date(p.expires_at).toLocaleDateString() : '-'}</td>
                    <td>
                      <button
                        type="button"
                        className="btn btn-secondary btn-sm"
                        onClick={() => openPlanDrawer(p.plan_id)}
                      >
                        <Eye size={13} /> 查看详情
                      </button>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}

        {total > 0 && (
          <div className="prem-pagination-wrap code-page-pagination">
            <Pagination
              page={page}
              pageSize={pageSize}
              totalItems={total}
              onPageChange={setPage}
              onPageSizeChange={(ps) => {
                setPageSize(ps);
                setPage(1);
              }}
              pageSizeOptions={[15, 25, 50, 100]}
            />
          </div>
        )}
      </div>

      <RemediationPlanDetailDrawer
        open={detailOpen}
        plan={detailPlan}
        loading={detailLoading}
        onClose={closePlanDrawer}
        onUpdated={() => {
          void loadPlans();
          if (detailPlan) {
            void loadDetail(detailPlan.plan_id);
          }
        }}
      />

      <Modal
        open={generateModalOpen}
        onClose={() => setGenerateModalOpen(false)}
        title="生成 / 刷新源码整改计划"
        footer={
          <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 8 }}>
            <button
              type="button"
              className="btn btn-secondary"
              onClick={() => setGenerateModalOpen(false)}
            >
              取消
            </button>
            <button
              type="button"
              className="btn btn-primary"
              disabled={generating}
              onClick={() => void handleGenerate()}
            >
              {generating ? '分析中...' : '开始生成'}
            </button>
          </div>
        }
      >
        <div className="prem-form-field">
          <label htmlFor="prem-gen-wave">整改波次</label>
          <select
            id="prem-gen-wave"
            className="prem-select"
            value={generateWave}
            onChange={(e) => setGenerateWave(e.target.value as RemediationWave)}
          >
            <option value="WAVE_1">WAVE_1 — 纯源码卫生与声明补齐 (L1)</option>
          </select>
        </div>
        <label style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
          <input
            type="checkbox"
            checked={forceRefresh}
            onChange={(e) => setForceRefresh(e.target.checked)}
          />
          <span>强制基于最新同步基线生成新版本草稿（旧草稿自动置为 SUPERSEDED）</span>
        </label>
      </Modal>
    </div>
  );
};

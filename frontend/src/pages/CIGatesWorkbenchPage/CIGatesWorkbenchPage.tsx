import React, { useCallback, useEffect, useState } from 'react';
import { useSearchParams } from 'react-router-dom';
import {
  Activity,
  ExternalLink,
  Eye,
  GitBranch,
  RefreshCw,
  Search,
  ShieldCheck,
} from 'lucide-react';
import { Drawer, EmptyState, Pagination } from '@code/common';
import * as ciGateApi from '../../api/ci_gate';
import { ModuleLink } from '../../components/ModuleLink';
import type { CIGateRunDTO, CIGateStatus } from '../../types';
import { useToast } from '../../utils/toast';
import './CIGatesWorkbench.css';

export interface CIGatesWorkbenchPageProps {
  initialRuns?: CIGateRunDTO[];
  initialTotal?: number;
  initialDetail?: CIGateRunDTO | null;
}

const VALID_PAGE_SIZES = new Set([15, 25, 50, 100]);

function getGateStatusMeta(status: CIGateStatus): { label: string; badgeClass: string } {
  switch (status) {
    case 'PASSED':
      return { label: '门禁通过 (PASSED)', badgeClass: 'code-badge-success' };
    case 'GATED_VIOLATION':
      return { label: '架构违规阻断', badgeClass: 'code-badge-danger' };
    case 'GATED_BREAKING_DIFF':
      return { label: '契约破坏阻断', badgeClass: 'code-badge-danger' };
    case 'GATED_ENV_NOT_READY':
      return { label: '环境未就绪', badgeClass: 'code-badge-warning' };
    case 'GATED_ENV_BUSY':
      return { label: '环境租约繁忙', badgeClass: 'code-badge-warning' };
    case 'SUITE_NOT_FOUND':
      return { label: '缺失黄金套件', badgeClass: 'code-badge-warning' };
    case 'REJECTED':
      return { label: '前置拒绝', badgeClass: 'code-badge-danger' };
    case 'RUNNING':
      return { label: '评估运行中', badgeClass: 'code-badge-info' };
    case 'ERROR':
    default:
      return { label: status ? `异常 (${status})` : '异常', badgeClass: 'code-badge-danger' };
  }
}

function formatTime(iso?: string | null): string {
  if (!iso) return '-';
  const dt = new Date(iso);
  if (Number.isNaN(dt.getTime())) return iso;
  return dt.toLocaleString('zh-CN', {
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
  });
}

function shortCommit(sha?: string): string {
  const s = (sha || '').trim();
  if (!s) return '';
  return s.length > 8 ? s.slice(0, 8) : s;
}

export const CIGatesWorkbenchPage: React.FC<CIGatesWorkbenchPageProps> = ({
  initialRuns,
  initialTotal,
  initialDetail = null,
}) => {
  const [searchParams, setSearchParams] = useSearchParams();
  const toast = useToast();

  const rawPage = Number(searchParams.get('page') || '1');
  const page = Number.isFinite(rawPage) && rawPage > 0 ? Math.floor(rawPage) : 1;

  const rawPageSize = Number(searchParams.get('page_size') || '25');
  const pageSize = VALID_PAGE_SIZES.has(rawPageSize) ? rawPageSize : 25;

  const filterStatus = searchParams.get('gate_status') || '';
  const filterSearch = searchParams.get('search') || '';
  const urlRunId = searchParams.get('run_id') || '';

  const [searchDraft, setSearchDraft] = useState(filterSearch);
  useEffect(() => {
    setSearchDraft(filterSearch);
  }, [filterSearch]);

  const [runs, setRuns] = useState<CIGateRunDTO[]>(initialRuns ?? []);
  const [total, setTotal] = useState<number>(initialTotal ?? initialRuns?.length ?? 0);
  const [loading, setLoading] = useState(false);

  const [detailOpen, setDetailOpen] = useState(Boolean(initialDetail));
  const [detailLoading, setDetailLoading] = useState(false);
  const [selectedDetail, setSelectedDetail] = useState<CIGateRunDTO | null>(initialDetail);

  const updateUrlParams = useCallback(
    (patch: Record<string, string | null>, resetPage = false) => {
      setSearchParams((prev) => {
        const next = new URLSearchParams(prev);
        Object.entries(patch).forEach(([k, v]) => {
          if (v === null || v === '') next.delete(k);
          else next.set(k, v);
        });
        if (resetPage) next.set('page', '1');
        return next;
      });
    },
    [setSearchParams]
  );

  const fetchRuns = useCallback(async () => {
    setLoading(true);
    try {
      const res = await ciGateApi.listCIGateRuns({
        page,
        page_size: pageSize,
        gate_status: filterStatus || undefined,
        search: filterSearch || undefined,
      });
      setRuns(res.items ?? []);
      setTotal(res.total ?? 0);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '加载 CI 回归门禁台账失败');
    } finally {
      setLoading(false);
    }
  }, [page, pageSize, filterStatus, filterSearch, toast]);

  useEffect(() => {
    if (initialRuns !== undefined) return;
    void fetchRuns();
  }, [fetchRuns, initialRuns]);

  const handleOpenDetail = useCallback(
    async (run: CIGateRunDTO) => {
      setSelectedDetail(run);
      setDetailOpen(true);
      setDetailLoading(true);
      try {
        const fresh = await ciGateApi.getCIGateRunDetail(run.id);
        setSelectedDetail(fresh);
      } catch {
        // 保留当前行快照
      } finally {
        setDetailLoading(false);
      }
    },
    []
  );

  useEffect(() => {
    if (!urlRunId || initialDetail !== null) return;
    if (!/^\d+$/.test(urlRunId)) return;
    const matched = runs.find((item) => String(item.id) === urlRunId);
    if (matched) {
      void handleOpenDetail(matched);
      return;
    }
    setDetailOpen(true);
    setDetailLoading(true);
    void ciGateApi
      .getCIGateRunDetail(urlRunId)
      .then((res) => setSelectedDetail(res))
      .catch(() => setDetailOpen(false))
      .finally(() => setDetailLoading(false));
  }, [urlRunId, initialDetail, runs, handleOpenDetail]);

  const handleSearchSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    updateUrlParams({ search: searchDraft.trim() || null }, true);
  };

  return (
    <div className="code-workbench-page cgr-page" data-testid="ci-gates-workbench">
      <div className="code-workbench-header">
        <div className="code-workbench-title-group">
          <h2 className="code-workbench-title">
            <ShieldCheck size={18} style={{ verticalAlign: 'middle', marginRight: '6px' }} />
            <span>CI 回归门禁</span>
          </h2>
          <span className="code-workbench-subtitle">查看自动回归的评估结果。环境占用等前置拒绝也会在这里记录。</span>
        </div>

        <div className="code-header-actions">
          <ModuleLink
            to="/proto-governance?gov_tab=mr-gates"
            className="code-btn code-btn--secondary"
          >
            <GitBranch size={14} />
            <span>查看设计态 MR 门禁</span>
          </ModuleLink>
          <button
            type="button"
            className="code-btn code-btn--secondary"
            onClick={() => void fetchRuns()}
            disabled={loading}
          >
            <RefreshCw size={14} />
            <span>刷新台账</span>
          </button>
        </div>
      </div>

      <form className="code-pane-header cgr-filters" onSubmit={handleSearchSubmit}>
        <div className="cgr-filter-group">
          <select
            className="code-select code-select--compact"
            aria-label="按门禁裁决状态筛选"
            data-testid="ci-gates-status-filter"
            value={filterStatus}
            onChange={(e) => updateUrlParams({ gate_status: e.target.value || null }, true)}
          >
            <option value="">全部状态</option>
            <option value="PASSED">通过 (PASSED)</option>
            <option value="GATED_VIOLATION">架构违规阻断 (GATED_VIOLATION)</option>
            <option value="GATED_BREAKING_DIFF">契约破坏阻断 (GATED_BREAKING_DIFF)</option>
            <option value="GATED_ENV_NOT_READY">环境未就绪 (GATED_ENV_NOT_READY)</option>
            <option value="GATED_ENV_BUSY">环境租约繁忙 (GATED_ENV_BUSY)</option>
            <option value="SUITE_NOT_FOUND">缺失黄金套件 (SUITE_NOT_FOUND)</option>
            <option value="REJECTED">前置拒绝 (REJECTED)</option>
            <option value="RUNNING">评估运行中 (RUNNING)</option>
            <option value="ERROR">系统异常 (ERROR)</option>
          </select>
        </div>

        <div className="cgr-search-form">
          <input
            type="text"
            className="code-input"
            aria-label="搜索门禁单号、进程、仓库或拒绝码"
            placeholder="搜索流水单号 / 进程 / 仓库 / SHA / 拒绝码..."
            value={searchDraft}
            onChange={(e) => setSearchDraft(e.target.value)}
          />
          <button type="submit" className="code-btn code-btn--secondary">
            <Search size={14} />
            <span>搜索</span>
          </button>
        </div>
      </form>

      <div className="code-table-wrapper code-page-main-card">
        {loading && runs.length === 0 ? (
          <div className="code-page-state">
            <EmptyState compact title="正在加载 CI 回归门禁台账..." />
          </div>
        ) : runs.length === 0 ? (
          <div className="code-page-state">
            <EmptyState
              compact
              title="暂无 CI 回归门禁评估流水"
              description="当外部流水线或管理员调用 POST /api/gates/evaluate 时，所有评估与前置拦截记录都会在此自动归档。"
            />
          </div>
        ) : (
          <table className="code-table" data-testid="ci-gates-table">
            <thead>
              <tr>
                <th>门禁流水单号</th>
                <th>裁决状态 / 拒绝细分码</th>
                <th>目标进程 / 执行环境</th>
                <th>调用方上下文</th>
                <th>请求通过率 / 违规边</th>
                <th>耗时与触发时间</th>
                <th>操作</th>
              </tr>
            </thead>
            <tbody>
              {runs.map((run) => {
                const statusMeta = getGateStatusMeta(run.gate_status);
                const shaShort = shortCommit(run.caller_commit_sha);
                return (
                  <tr key={run.id} data-testid={`ci-gate-row-${run.id}`}>
                    <td>
                      <button
                        type="button"
                        className="pmrg-title-link cgr-mono"
                        onClick={() => void handleOpenDetail(run)}
                      >
                        {run.gate_run_no}
                      </button>
                      {run.version_id && <div className="cgr-muted">契约版本 #{run.version_id}</div>}
                      <div className="cgr-muted">
                        策略: {run.csg_strategy || 'PASSTHROUGH'} · HTTP {run.http_status || '-'}
                      </div>
                    </td>

                    <td>
                      <div className="cgr-caller-meta">
                        <span className={`code-badge ${statusMeta.badgeClass}`}>
                          {statusMeta.label}
                        </span>
                        {run.reject_code && (
                          <code className="code-tpl-code-inline">{run.reject_code}</code>
                        )}
                      </div>
                    </td>

                    <td>
                      <div>{run.arch_process_name || `进程 #${run.arch_process_id}`}</div>
                      <div className="cgr-muted">
                        {run.agent_name || `Agent #${run.env_agent_id}`} ({run.agent_scope})
                      </div>
                    </td>

                    <td>
                      {run.caller_repo || shaShort || run.caller_mr_iid ? (
                        <div className="cgr-caller-meta">
                          {run.caller_repo && <span>{run.caller_repo}</span>}
                          <div className="cgr-muted">
                            {run.caller_mr_iid ? `!${run.caller_mr_iid} ` : ''}
                            {shaShort && <code className="code-tpl-code-inline">{shaShort}</code>}
                          </div>
                        </div>
                      ) : (
                        <span className="cgr-muted">-</span>
                      )}
                    </td>

                    <td>
                      <div className="cgr-caller-meta">
                        <span>
                          通过 {run.passed_requests} / {run.total_requests}
                        </span>
                        <span className="cgr-muted">违规调用边 {run.violation_count}</span>
                      </div>
                    </td>

                    <td>
                      <div className="cgr-caller-meta">
                        <span>{run.duration_ms} ms</span>
                        <span className="cgr-muted">{formatTime(run.started_at)}</span>
                      </div>
                    </td>

                    <td>
                      <div className="cgr-actions-bar">
                        <button
                          type="button"
                          className="code-btn code-btn--secondary code-btn--xs"
                          data-testid={`inspect-ci-gate-${run.id}`}
                          onClick={() => void handleOpenDetail(run)}
                        >
                          <Eye size={12} />
                          <span>详情</span>
                        </button>
                        {run.replay_task_id ? (
                          <ModuleLink
                            to={`/replay?trigger_source=CI_GATE&task_id=${run.replay_task_id}`}
                            className="code-btn code-btn--primary code-btn--xs"
                          >
                            <Activity size={12} />
                            <span>关联重放</span>
                          </ModuleLink>
                        ) : null}
                      </div>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        )}

        {total > 0 && (
          <div className="code-page-pagination code-page-pagination--framed">
            <Pagination
              page={page}
              pageSize={pageSize}
              totalItems={total}
              onPageChange={(nextPage) => updateUrlParams({ page: String(nextPage) })}
              onPageSizeChange={(nextSize) =>
                updateUrlParams({ page_size: String(nextSize), page: '1' })
              }
              pageSizeOptions={[15, 25, 50, 100]}
            />
          </div>
        )}
      </div>

      <Drawer
        open={detailOpen}
        onClose={() => {
          setDetailOpen(false);
          setSelectedDetail(null);
          if (urlRunId) {
            updateUrlParams({ run_id: null });
          }
        }}
        title={
          selectedDetail
            ? `CI 门禁流水详情 · ${selectedDetail.gate_run_no}`
            : 'CI 门禁流水详情'
        }
        width="xl"
      >
        {detailLoading && !selectedDetail ? (
          <EmptyState compact title="正在加载 CI 门禁流水详情..." />
        ) : !selectedDetail ? (
          <EmptyState compact title="未找到 CI 门禁流水" />
        ) : (
          <div className="cgr-drawer-body" data-testid="ci-gate-detail-drawer">
            <div className="cgr-actions-bar">
              {(() => {
                const meta = getGateStatusMeta(selectedDetail.gate_status);
                return <span className={`code-badge ${meta.badgeClass}`}>{meta.label}</span>;
              })()}
              {selectedDetail.reject_code && (
                <code className="code-tpl-code-inline">{selectedDetail.reject_code}</code>
              )}
              {selectedDetail.replay_task_id && (
                <ModuleLink
                  to={`/replay?trigger_source=CI_GATE&task_id=${selectedDetail.replay_task_id}`}
                  className="code-btn code-btn--primary code-btn--xs"
                  data-testid="ci-gate-goto-replay-btn"
                >
                  <Activity size={12} />
                  <span>查看关联重放任务 (#{selectedDetail.replay_task_id})</span>
                </ModuleLink>
              )}
              {selectedDetail.pipeline_url && (
                <a
                  href={selectedDetail.pipeline_url}
                  target="_blank"
                  rel="noreferrer"
                  className="code-btn code-btn--secondary code-btn--xs"
                >
                  <ExternalLink size={12} />
                  <span>CI 流水线链接</span>
                </a>
              )}
            </div>

            {selectedDetail.error_message && (
              <div className="cgr-error-box">
                <strong>拦截/错误说明：</strong>
                <span>{selectedDetail.error_message}</span>
              </div>
            )}

            <div className="cgr-meta-grid">
              <div className="cgr-meta-item">
                <span className="cgr-meta-item__label">契约版本与解码指纹</span>
                <span>{selectedDetail.version_id ? '#' + selectedDetail.version_id : '历史流水'} · <code>{selectedDetail.decoder_fingerprint || '无指纹'}</code></span>
              </div>
              <div className="cgr-meta-item">
                <span className="cgr-meta-item__label">目标标准进程</span>
                <span>
                  {selectedDetail.arch_process_name || `#${selectedDetail.arch_process_id}`}
                </span>
              </div>
              <div className="cgr-meta-item">
                <span className="cgr-meta-item__label">测试环境 Agent</span>
                <span>
                  {selectedDetail.agent_name || `#${selectedDetail.env_agent_id}`} (
                  {selectedDetail.agent_scope})
                </span>
              </div>
              <div className="cgr-meta-item">
                <span className="cgr-meta-item__label">调用方仓库 / MR / Commit</span>
                <span>
                  {selectedDetail.caller_repo || '-'}{' '}
                  {selectedDetail.caller_mr_iid ? `!${selectedDetail.caller_mr_iid}` : ''}{' '}
                  {shortCommit(selectedDetail.caller_commit_sha)}
                </span>
              </div>
              <div className="cgr-meta-item">
                <span className="cgr-meta-item__label">触发主体与耗时</span>
                <span>
                  {selectedDetail.triggered_by || '-'} · {selectedDetail.duration_ms} ms
                </span>
              </div>
            </div>

            {selectedDetail.markdown_report && (
              <div>
                <h4 className="pmrg-detail-section__title">Markdown 门禁凭证报告</h4>
                <pre className="cgr-report-box">{selectedDetail.markdown_report}</pre>
              </div>
            )}
          </div>
        )}
      </Drawer>
    </div>
  );
};

export default CIGatesWorkbenchPage;

import React, { useCallback, useEffect, useMemo, useState } from 'react';
import {
  AlertTriangle,
  ExternalLink,
  Play,
  Search,
  Settings2,
  Sliders,
  X,
} from 'lucide-react';
import { Pagination, usePaginationState } from '@code/common';
import * as remediationApi from '../../api/remediation';
import * as schemaApi from '../../api/schema';
import { ModuleLink } from '../../components/ModuleLink';
import { useToast } from '../../utils/toast';
import { GitRepoConfigDrawer } from '../ProtoSchemaWorkbenchPage/GitRepoConfigDrawer';
import { GlobalGovernanceConfigDrawer } from '../ProtoSchemaWorkbenchPage/GlobalGovernanceConfigDrawer';
import type { GitRepoDTO, PipelineOverviewDTO, ProtoFileDTO } from '../../types';

export interface StageNormalizePaneProps {
  overview: PipelineOverviewDTO | null;
  isAdmin: boolean;
  locked: boolean;
  focusSubTab?: { subTab: 'repos' | 'quarantined'; seq: number } | null;
  onRefresh: () => void;
  initialRepos?: GitRepoDTO[];
  initialTotal?: number;
  initialSubTab?: 'repos' | 'quarantined';
  initialQuarantinedFiles?: ProtoFileDTO[];
  initialQuarantinedTotal?: number;
}

type NormalizeSubTab = 'repos' | 'quarantined';
type NormalizeFilterMode = 'all_proto' | 'quarantined';
type QuarantineStageFilter = '' | 'NORMALIZE' | 'COLLECT' | 'RECONCILE_R8';

const QUARANTINE_STAGE_TABS: Array<{ key: QuarantineStageFilter; label: string }> = [
  { key: '', label: '全部隔离' },
  { key: 'NORMALIZE', label: '清洗规范化' },
  { key: 'COLLECT', label: '仓库采集' },
  { key: 'RECONCILE_R8', label: '全池编译 R8' },
];

function renderQuarantineStageBadge(stage?: string) {
  switch (stage) {
    case 'COLLECT':
      return <span className="code-badge code-badge-warning">采集期</span>;
    case 'NORMALIZE':
      return <span className="code-badge code-badge-danger">清洗期</span>;
    case 'RECONCILE_R8':
      return <span className="code-badge code-badge-info">编译期 R8</span>;
    default:
      return <span className="code-badge code-badge-neutral">已隔离</span>;
  }
}

function renderArchElementBadge(type?: string) {
  switch (type) {
    case 'module':
      return <span className="code-badge code-badge-info">模块</span>;
    case 'group':
      return <span className="code-badge code-badge-neutral">功能组</span>;
    case 'subsystem':
      return <span className="code-badge code-badge-neutral">子系统</span>;
    default:
      return null;
  }
}

function renderArchElementCell(file: ProtoFileDTO) {
  const name = file.arch_element_name || file.arch_element_code;
  if (!name) {
    return <span style={{ color: 'var(--color-text-secondary)' }}>未归属</span>;
  }
  const metaParts: string[] = [];
  if (file.arch_subsystem_name && file.arch_element_type !== 'subsystem') {
    metaParts.push(file.arch_subsystem_name);
  }
  if (file.arch_element_code && file.arch_element_code !== name) {
    metaParts.push(file.arch_element_code);
  }
  return (
    <div>
      <div style={{ display: 'inline-flex', alignItems: 'center', gap: '6px', flexWrap: 'wrap' }}>
        {renderArchElementBadge(file.arch_element_type)}
        <span>{name}</span>
      </div>
      {metaParts.length > 0 && (
        <div style={{ fontSize: '12px', color: 'var(--color-text-secondary)', marginTop: '2px' }}>
          {metaParts.join(' · ')}
        </div>
      )}
    </div>
  );
}

export const StageNormalizePane: React.FC<StageNormalizePaneProps> = ({
  overview,
  isAdmin,
  locked,
  focusSubTab,
  onRefresh,
  initialRepos,
  initialTotal,
  initialSubTab = 'repos',
  initialQuarantinedFiles,
  initialQuarantinedTotal,
}) => {
  const toast = useToast();
  const [drawerOpen, setDrawerOpen] = useState(false);
  const [running, setRunning] = useState(false);
  const [subTab, setSubTab] = useState<NormalizeSubTab>(initialSubTab);

  const { page, pageSize, setPage, setPageSize, resetPage } = usePaginationState({
    defaultPageSize: 25,
  });
  const [filterMode, setFilterMode] = useState<NormalizeFilterMode>('all_proto');
  const [searchInput, setSearchInput] = useState('');
  const [searchText, setSearchText] = useState('');
  const [repos, setRepos] = useState<GitRepoDTO[]>(initialRepos ?? []);
  const [total, setTotal] = useState<number>(initialTotal ?? (initialRepos?.length ?? 0));
  const [loadingRepos, setLoadingRepos] = useState<boolean>(initialRepos === undefined);
  const [editingRepo, setEditingRepo] = useState<GitRepoDTO | null>(null);
  const [renormalizingRepoId, setRenormalizingRepoId] = useState<number | null>(null);
  const [generatingRemediation, setGeneratingRemediation] = useState(false);

  const {
    page: qPage,
    pageSize: qPageSize,
    setPage: setQPage,
    setPageSize: setQPageSize,
    resetPage: resetQPage,
  } = usePaginationState({
    defaultPageSize: 25,
  });
  const [quarantineStageFilter, setQuarantineStageFilter] = useState<QuarantineStageFilter>('');
  const [quarantinedRepoFilter, setQuarantinedRepoFilter] = useState<{
    id: number;
    name: string;
  } | null>(null);
  const [qSearchInput, setQSearchInput] = useState('');
  const [qSearchText, setQSearchText] = useState('');
  const [quarantinedFiles, setQuarantinedFiles] = useState<ProtoFileDTO[]>(
    initialQuarantinedFiles ?? []
  );
  const [quarantinedTotal, setQuarantinedTotal] = useState<number>(
    initialQuarantinedTotal ?? (initialQuarantinedFiles?.length ?? 0)
  );
  const [loadingQuarantined, setLoadingQuarantined] = useState<boolean>(false);

  const stage2 = overview?.stage2;

  useEffect(() => {
    if (!focusSubTab) return;
    setSubTab(focusSubTab.subTab);
  }, [focusSubTab]);

  const loadRepos = useCallback(async () => {
    setLoadingRepos(true);
    try {
      const resp = await schemaApi.listGitRepos({
        proto_status: 'HAS_PROTO',
        has_quarantined: filterMode === 'quarantined' ? true : undefined,
        search: searchText || undefined,
        page,
        page_size: pageSize,
      });
      setRepos(resp.items ?? []);
      setTotal(resp.total ?? 0);
    } catch (err) {
      toast.error((err as Error).message || '加载清洗与目录映射台账失败');
    } finally {
      setLoadingRepos(false);
    }
  }, [filterMode, searchText, page, pageSize, toast]);

  const loadQuarantinedFiles = useCallback(async () => {
    setLoadingQuarantined(true);
    try {
      const resp = await schemaApi.listProtoFiles({
        pipeline_status: 'QUARANTINED',
        quarantine_stage: quarantineStageFilter || undefined,
        git_repo_id: quarantinedRepoFilter?.id,
        search: qSearchText || undefined,
        page: qPage,
        page_size: qPageSize,
      });
      setQuarantinedFiles(resp.items ?? []);
      setQuarantinedTotal(resp.total ?? 0);
    } catch (err) {
      toast.error((err as Error).message || '加载隔离文件清单失败');
    } finally {
      setLoadingQuarantined(false);
    }
  }, [quarantineStageFilter, quarantinedRepoFilter?.id, qSearchText, qPage, qPageSize, toast]);

  useEffect(() => {
    if (initialRepos === undefined) {
      void loadRepos();
    }
  }, [initialRepos, loadRepos]);

  useEffect(() => {
    if (subTab !== 'quarantined' || initialQuarantinedFiles !== undefined) return;
    void loadQuarantinedFiles();
  }, [
    subTab,
    initialQuarantinedFiles,
    loadQuarantinedFiles,
    overview?.stage2.quarantined_count,
    overview?.latest_pipeline_run?.id,
  ]);

  // 异常优先置顶：含隔离文件的仓库排在前面
  const displayedRepos = useMemo(() => {
    return [...repos].sort((a, b) => {
      const qa = (a.quarantined_count ?? 0) > 0 ? 1 : 0;
      const qb = (b.quarantined_count ?? 0) > 0 ? 1 : 0;
      if (qa !== qb) return qb - qa;
      return (b.quarantined_count ?? 0) - (a.quarantined_count ?? 0);
    });
  }, [repos]);

  const handleRenormalizeAll = async () => {
    if (!isAdmin || locked) return;
    setRunning(true);
    try {
      const res = await schemaApi.applyAndRenormalizeGovernance();
      toast.success(schemaApi.normalizationMessage(res));
      await loadRepos();
      if (subTab === 'quarantined' && initialQuarantinedFiles === undefined) {
        await loadQuarantinedFiles();
      }
      onRefresh();
    } catch (err) {
      toast.error((err as Error).message || '重清洗失败');
    } finally {
      setRunning(false);
    }
  };

  const handleSingleReNormalize = async (repo: GitRepoDTO) => {
    if (!isAdmin || locked) return;
    setRenormalizingRepoId(repo.id);
    try {
      const res = await schemaApi.reNormalizeGitRepo(repo.id, true);
      toast.success(schemaApi.normalizationMessage(res));
      await loadRepos();
      if (subTab === 'quarantined' && initialQuarantinedFiles === undefined) {
        await loadQuarantinedFiles();
      }
      onRefresh();
    } catch (err) {
      toast.error((err as Error).message || '单仓免网络重洗失败');
    } finally {
      setRenormalizingRepoId(null);
    }
  };

  const handleInspectRepoQuarantined = (repo: GitRepoDTO) => {
    setQuarantinedRepoFilter({ id: repo.id, name: repo.name });
    setQuarantineStageFilter('');
    resetQPage();
    setSubTab('quarantined');
  };

  return (
    <div className="ppipe-panel-card" data-testid="stage-normalize-pane">
      <div className="ppipe-panel-header">
        <h3>
          <Sliders size={17} /> 阶段 ②：清洗规范化与目录映射
        </h3>
        <div className="ppipe-actions-row">
          <span className="pdoc-pill">
            配置版本 rev #{overview?.governance_revision ?? 0}
            {overview?.governance_config_sha256
              ? ` · ${overview.governance_config_sha256.slice(0, 8)}`
              : ''}
          </span>
          <button
            type="button"
            className="btn btn-secondary btn-sm"
            onClick={() => setDrawerOpen(true)}
          >
            <Settings2 size={14} /> 清洗与导出规则配置
          </button>
          <ModuleLink to="/proto-remediation" className="btn btn-secondary btn-sm">
            <ExternalLink size={14} /> 查看源码整改建议
          </ModuleLink>
          {isAdmin && (
            <>
              <button
                type="button"
                className="btn btn-secondary btn-sm"
                onClick={async () => {
                  setGeneratingRemediation(true);
                  try {
                    const res = await remediationApi.generateRemediationPlans({ wave: 'WAVE_1' });
                    toast.success(remediationApi.formatGenerateRemediationSummary(res));
                  } catch (err) {
                    toast.error((err as Error).message || '生成源码整改计划失败');
                  } finally {
                    setGeneratingRemediation(false);
                  }
                }}
                disabled={generatingRemediation || locked}
              >
                {generatingRemediation ? '分析中...' : '生成/刷新整改建议'}
              </button>
              <button
                type="button"
                className="btn btn-primary btn-sm"
                onClick={() => void handleRenormalizeAll()}
                disabled={running || locked}
              >
                <Play size={14} /> {running ? '正在重洗...' : '按当前规则免网络重洗'}
              </button>
            </>
          )}
        </div>
      </div>

      {overview?.normalize_stale && (
        <div className="ppipe-alert ppipe-alert--warning">
          <div style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
            <AlertTriangle size={15} />
            <span>
              检测到清洗配置或源码变化，建议重新清洗：
              {(overview.normalize_stale_reasons || []).join('；')}
            </span>
          </div>
        </div>
      )}

      <div className="ppipe-kpi-grid">
        <div className="ppipe-kpi-item">
          <div className="ppipe-kpi-label">入池契约源文件</div>
          <div className="ppipe-kpi-value">{stage2?.total_files ?? 0}</div>
        </div>
        <div className="ppipe-kpi-item">
          <div className="ppipe-kpi-label">已完成清洗规范化</div>
          <div className="ppipe-kpi-value">{stage2?.normalized_count ?? 0}</div>
        </div>
        <div className="ppipe-kpi-item">
          <div className="ppipe-kpi-label">规范化隔离文件</div>
          <div className="ppipe-kpi-value">{stage2?.quarantined_count ?? 0}</div>
        </div>
        <div className="ppipe-kpi-item">
          <div className="ppipe-kpi-label">微服务定义源码</div>
          <div className="ppipe-kpi-value">{stage2?.uservice_count ?? 0}</div>
        </div>
      </div>

      {(stage2?.quarantined_count ?? 0) > 0 && (
        <div className="ppipe-alert ppipe-alert--warning" data-testid="stage2-quarantined-banner">
          <div style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
            <AlertTriangle size={15} style={{ color: 'var(--color-warning)', flexShrink: 0 }} />
            <span>
              当前共有 {stage2?.quarantined_count ?? 0} 个契约文件被隔离（含采集、清洗与编译期隔离），其余可用文件继续参与后续编译。
            </span>
          </div>
          <button
            type="button"
            className="btn btn-secondary btn-xs"
            onClick={() => setSubTab('quarantined')}
          >
            查看隔离文件清单 ({stage2?.quarantined_count ?? 0})
          </button>
        </div>
      )}

      <div className="ppipe-subtabs" role="tablist" aria-label="阶段 ② 清洗与隔离视图">
        <button
          type="button"
          role="tab"
          data-testid="stage2-subtab-repos"
          aria-selected={subTab === 'repos'}
          className={`btn btn-sm ${subTab === 'repos' ? 'btn-primary' : 'btn-secondary'}`}
          onClick={() => setSubTab('repos')}
        >
          仓库清洗台账
        </button>
        <button
          type="button"
          role="tab"
          data-testid="stage2-subtab-quarantined"
          aria-selected={subTab === 'quarantined'}
          className={`btn btn-sm ${subTab === 'quarantined' ? 'btn-primary' : 'btn-secondary'}`}
          onClick={() => setSubTab('quarantined')}
        >
          隔离文件清单 ({stage2?.quarantined_count ?? quarantinedTotal})
        </button>
      </div>

      {/* 内嵌：仓库清洗与目录映射台账（异常优先置顶） */}
      {subTab === 'repos' && (
      <div className="ppipe-ledger-section" data-testid="stage-normalize-ledger">
        <div className="ppipe-ledger-toolbar">
          <div className="ppipe-filter-pills" role="tablist" aria-label="清洗台账筛选">
            <button
              type="button"
              className={`code-pill-btn ${filterMode === 'all_proto' ? 'code-pill-btn--active' : ''}`}
              onClick={() => {
                setFilterMode('all_proto');
                resetPage();
              }}
            >
              全部含 Proto
            </button>
            <button
              type="button"
              className={`code-pill-btn ${filterMode === 'quarantined' ? 'code-pill-btn--active' : ''}`}
              onClick={() => {
                setFilterMode('quarantined');
                resetPage();
              }}
            >
              含隔离文件
            </button>
          </div>

          <form
            className="ppipe-search-form"
            onSubmit={(e) => {
              e.preventDefault();
              setSearchText(searchInput.trim());
              resetPage();
            }}
          >
            <input
              type="text"
              className="pgit-input"
              placeholder="搜索仓库名 / 归属目录..."
              value={searchInput}
              onChange={(e) => setSearchInput(e.target.value)}
            />
            <button type="submit" className="btn btn-secondary btn-sm">
              <Search size={13} /> 筛选
            </button>
          </form>
        </div>

        <div className="ppipe-table-wrap">
          <table className="ppipe-table" data-testid="stage-normalize-repos-table">
            <thead>
              <tr>
                <th>代码仓</th>
                <th>清洗后归属目录</th>
                <th>文件统计（采集 / 通过 / 隔离）</th>
                <th>清洗操作</th>
              </tr>
            </thead>
            <tbody>
              {loadingRepos ? (
                <tr>
                  <td colSpan={4} style={{ textAlign: 'center', color: 'var(--color-text-secondary)' }}>
                    正在加载仓库清洗台账...
                  </td>
                </tr>
              ) : displayedRepos.length === 0 ? (
                <tr>
                  <td colSpan={4} style={{ textAlign: 'center', color: 'var(--color-text-secondary)' }}>
                    当前筛选条件下无匹配仓库
                  </td>
                </tr>
              ) : (
                displayedRepos.map((repo) => {
                  const exportDir =
                    repo.effective_export_dir ||
                    `clean/${repo.export_target_subsystem || repo.subsystem_slug || '_unassigned'}/${
                      repo.export_target_repo_dir || repo.name
                    }`;
                  const quarantined = repo.quarantined_count ?? 0;
                  const busy = renormalizingRepoId === repo.id || locked;
                  return (
                    <tr key={repo.id}>
                      <td>
                        <strong>{repo.name}</strong>
                        <div style={{ fontSize: '12px', color: 'var(--color-text-secondary)', marginTop: '2px' }}>
                          {repo.service_group || repo.subsystem_slug || '未设置服务组'}
                        </div>
                      </td>
                      <td>
                        <code>{exportDir}</code>
                        {repo.has_export_override && (
                          <span className="code-badge code-badge-info" style={{ marginLeft: '6px' }}>
                            已覆写
                          </span>
                        )}
                      </td>
                      <td>
                        <span>
                          {repo.whitelist_count ?? 0} / {repo.normalized_count ?? 0} /{' '}
                          <strong style={{ color: quarantined > 0 ? 'var(--color-danger)' : undefined }}>
                            {quarantined}
                          </strong>
                        </span>
                      </td>
                      <td>
                        <div className="ppipe-actions-row">
                          <button
                            type="button"
                            className="btn btn-secondary btn-xs"
                            data-testid={`normalize-repo-config-btn-${repo.id}`}
                            onClick={() => setEditingRepo(repo)}
                          >
                            <Sliders size={12} /> 目录与规则
                          </button>
                          {isAdmin && (
                            <button
                              type="button"
                              className="btn btn-secondary btn-xs"
                              disabled={busy}
                              onClick={() => void handleSingleReNormalize(repo)}
                            >
                              {renormalizingRepoId === repo.id ? '重洗中...' : '免网络重洗'}
                            </button>
                          )}
                          {quarantined > 0 && (
                            <button
                              type="button"
                              className="btn btn-secondary btn-xs"
                              data-testid={`normalize-repo-quarantined-btn-${repo.id}`}
                              onClick={() => handleInspectRepoQuarantined(repo)}
                            >
                              看隔离文件
                            </button>
                          )}
                          <ModuleLink
                            to={`/proto-docs?docs_view=sources&repo_id=${repo.id}`}
                            className="btn btn-secondary btn-xs"
                          >
                            对比 Raw/Clean <ExternalLink size={12} />
                          </ModuleLink>
                        </div>
                      </td>
                    </tr>
                  );
                })
              )}
            </tbody>
          </table>
        </div>

        {total > 0 && (
          <div className="ppipe-pagination-wrap">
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
      )}

      {subTab === 'quarantined' && (
        <div className="ppipe-ledger-section" data-testid="stage-normalize-quarantined-ledger">
          <div className="ppipe-ledger-toolbar">
            <div className="ppipe-filter-pills" role="tablist" aria-label="隔离阶段筛选">
              {QUARANTINE_STAGE_TABS.map((tab) => (
                <button
                  key={tab.key || 'ALL'}
                  type="button"
                  role="tab"
                  aria-selected={quarantineStageFilter === tab.key}
                  className={`code-pill-btn ${
                    quarantineStageFilter === tab.key ? 'code-pill-btn--active' : ''
                  }`}
                  onClick={() => {
                    setQuarantineStageFilter(tab.key);
                    resetQPage();
                  }}
                >
                  {tab.label}
                </button>
              ))}
              {quarantinedRepoFilter && (
                <button
                  type="button"
                  className="code-pill-btn code-pill-btn--active"
                  title="点击清除仓库筛选"
                  onClick={() => {
                    setQuarantinedRepoFilter(null);
                    resetQPage();
                  }}
                >
                  仓：{quarantinedRepoFilter.name} <X size={12} style={{ marginLeft: 4 }} />
                </button>
              )}
            </div>

            <form
              className="ppipe-search-form"
              onSubmit={(e) => {
                e.preventDefault();
                setQSearchText(qSearchInput.trim());
                resetQPage();
              }}
            >
              <input
                type="text"
                className="pgit-input"
                placeholder="搜索仓库名、架构元素、文件路径或隔离原因..."
                value={qSearchInput}
                onChange={(e) => setQSearchInput(e.target.value)}
              />
              <button type="submit" className="btn btn-secondary btn-sm">
                <Search size={13} /> 筛选
              </button>
            </form>
          </div>

          <div className="ppipe-table-wrap">
            <table className="ppipe-table" data-testid="stage-normalize-quarantined-table">
              <thead>
                <tr>
                  <th>所属仓库</th>
                  <th>架构元素</th>
                  <th>文件路径</th>
                  <th>隔离阶段</th>
                  <th>隔离原因</th>
                  <th>操作</th>
                </tr>
              </thead>
              <tbody>
                {loadingQuarantined ? (
                  <tr>
                    <td colSpan={6} style={{ textAlign: 'center', color: 'var(--color-text-secondary)' }}>
                      正在加载隔离文件清单...
                    </td>
                  </tr>
                ) : quarantinedFiles.length === 0 ? (
                  <tr>
                    <td colSpan={6} style={{ textAlign: 'center', color: 'var(--color-text-secondary)' }}>
                      当前筛选条件下无被隔离文件
                    </td>
                  </tr>
                ) : (
                  quarantinedFiles.map((file) => {
                    const displayPath = file.repo_file_path || file.file_path;
                    const reasonText = file.status_reason_zh || file.status_reason || '未记录原因';
                    return (
                      <tr key={file.id}>
                        <td>
                          <strong>
                            {file.git_repo_name ||
                              (file.git_repo_id ? `仓库 #${file.git_repo_id}` : '未知仓库')}
                          </strong>
                        </td>
                        <td>{renderArchElementCell(file)}</td>
                        <td>
                          <code>{displayPath}</code>
                          {file.repo_file_path &&
                            file.file_path &&
                            file.repo_file_path !== file.file_path && (
                              <div
                                style={{
                                  fontSize: '12px',
                                  color: 'var(--color-text-secondary)',
                                  marginTop: '2px',
                                }}
                              >
                                逻辑路径：<code>{file.file_path}</code>
                              </div>
                            )}
                        </td>
                        <td>{renderQuarantineStageBadge(file.quarantine_stage)}</td>
                        <td title={file.status_reason || undefined}>{reasonText}</td>
                        <td>
                          <ModuleLink
                            to={`/proto-docs?docs_view=sources&file_id=${file.id}`}
                            className="btn btn-secondary btn-xs"
                          >
                            查看源码 <ExternalLink size={12} />
                          </ModuleLink>
                        </td>
                      </tr>
                    );
                  })
                )}
              </tbody>
            </table>
          </div>

          {quarantinedTotal > 0 && (
            <div className="ppipe-pagination-wrap">
              <Pagination
                page={qPage}
                pageSize={qPageSize}
                totalItems={quarantinedTotal}
                onPageChange={setQPage}
                onPageSizeChange={(ps) => {
                  setQPageSize(ps);
                  setQPage(1);
                }}
                pageSizeOptions={[15, 25, 50, 100]}
              />
            </div>
          )}
        </div>
      )}

      <GitRepoConfigDrawer
        open={Boolean(editingRepo)}
        isAdmin={isAdmin}
        repo={editingRepo}
        onClose={() => setEditingRepo(null)}
        onSaved={() => {
          void loadRepos();
          onRefresh();
        }}
      />

      <GlobalGovernanceConfigDrawer
        open={drawerOpen}
        isAdmin={isAdmin}
        onClose={() => setDrawerOpen(false)}
        onApplied={() => {
          void loadRepos();
          onRefresh();
        }}
      />
    </div>
  );
};

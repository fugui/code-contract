import React, { useCallback, useEffect, useMemo, useState } from 'react';
import { Check, Download, RefreshCw } from 'lucide-react';
import * as protoOwnershipApi from '../../api/proto_ownership';
import { useProductContext } from '../../context/ProductContext';
import type {
  DuplicateSuppliesResponseDTO,
  Module,
  ProtoOwnershipGapFileDTO,
  ProtoOwnershipGapsResponseDTO,
} from '../../types';
import { useToast } from '../../utils/toast';

export interface ProtoOwnershipGovernanceSectionProps {
  isAdmin: boolean;
  modules: Module[];
  initialGaps?: ProtoOwnershipGapsResponseDTO | null;
  initialDuplicates?: DuplicateSuppliesResponseDTO | null;
  onGovernanceChanged?: () => void;
}

const GAP_REASON_LABEL: Record<string, string> = {
  NO_REPO_MODULE: '仓库未绑定任何模块 (NO_REPO_MODULE)',
  NO_SUBDIR: '模块未配置源码子目录 (NO_SUBDIR)',
  AMBIGUOUS: '目录前缀多模块重叠 (AMBIGUOUS)',
};

function formatPercent(ratio: number | undefined): string {
  const safe = typeof ratio === 'number' && Number.isFinite(ratio) ? ratio : 0;
  return `${Math.round(safe * 100)}%`;
}

function triggerCsvDownload(filename: string, csvText: string): void {
  if (typeof document === 'undefined' || typeof URL === 'undefined') return;
  const blob = new Blob([csvText], { type: 'text/csv;charset=utf-8;' });
  const href = URL.createObjectURL(blob);
  const link = document.createElement('a');
  link.href = href;
  link.download = filename;
  document.body.appendChild(link);
  link.click();
  document.body.removeChild(link);
  URL.revokeObjectURL(href);
}

export const ProtoOwnershipGovernanceSection: React.FC<ProtoOwnershipGovernanceSectionProps> = ({
  isAdmin,
  modules,
  initialGaps = null,
  initialDuplicates = null,
  onGovernanceChanged,
}) => {
  const toast = useToast();
  const { activeProductId } = useProductContext();

  const [gaps, setGaps] = useState<ProtoOwnershipGapsResponseDTO | null>(initialGaps);
  const [duplicates, setDuplicates] = useState<DuplicateSuppliesResponseDTO | null>(initialDuplicates);
  const [loading, setLoading] = useState(false);
  const [busyKey, setBusyKey] = useState<string | null>(null);
  const [selectedTargets, setSelectedTargets] = useState<Record<number, number>>({});

  useEffect(() => {
    if (initialGaps !== null) setGaps(initialGaps);
  }, [initialGaps]);

  useEffect(() => {
    if (initialDuplicates !== null) setDuplicates(initialDuplicates);
  }, [initialDuplicates]);

  const loadGovernanceData = useCallback(
    async (_productId?: number | null) => {
      void _productId;
      setLoading(true);
      try {
        const [gapsRes, dupRes] = await Promise.all([
          protoOwnershipApi.getProtoOwnershipGaps(),
          protoOwnershipApi.listDuplicateSupplies(),
        ]);
        setGaps(gapsRes);
        setDuplicates(dupRes);
      } catch (err) {
        toast.error(err instanceof Error ? err.message : '加载 Proto 归属治理数据失败');
      } finally {
        setLoading(false);
      }
    },
    [toast]
  );

  useEffect(() => {
    if (initialGaps !== null && initialDuplicates !== null) {
      return;
    }
    void loadGovernanceData(activeProductId);
  }, [initialGaps, initialDuplicates, loadGovernanceData, activeProductId]);

  const defaultCandidateForFile = (file: ProtoOwnershipGapFileDTO): number => {
    const selected = selectedTargets[file.proto_file_id];
    if (selected && selected > 0) return selected;
    if (file.candidates && file.candidates.length > 0) {
      return file.candidates[0].element_id;
    }
    if (modules.length > 0) {
      return Number(modules[0].id) || 0;
    }
    return 0;
  };

  const handleReconcile = async () => {
    setBusyKey('reconcile');
    try {
      const res = await protoOwnershipApi.reconcileProtoOwnership();
      toast.success(`归属重算完成：共处理 ${res.processed_count} 份文件，更新 ${res.updated_count} 份`);
      await loadGovernanceData();
      onGovernanceChanged?.();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '触发归属重算失败');
    } finally {
      setBusyKey(null);
    }
  };

  const handleExportCSV = async () => {
    setBusyKey('export');
    try {
      const csvText = await protoOwnershipApi.exportProtoOwnershipGapsCSV();
      triggerCsvDownload(`proto-ownership-gaps-${activeProductId || 'product'}.csv`, csvText);
      toast.success('已导出归属缺口 CSV 报表');
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '导出归属缺口 CSV 失败');
    } finally {
      setBusyKey(null);
    }
  };

  const handleOverride = async (file: ProtoOwnershipGapFileDTO) => {
    const ownerElementId = defaultCandidateForFile(file);
    if (!ownerElementId) {
      toast.warning('请先选择目标归属模块');
      return;
    }
    setBusyKey(`override:${file.proto_file_id}`);
    try {
      await protoOwnershipApi.overrideProtoFileOwnership(file.proto_file_id, {
        owner_element_id: ownerElementId,
        rationale: '人工仲裁归属模块',
      });
      toast.success(`已确认 ${file.file_path} 归属`);
      await loadGovernanceData();
      onGovernanceChanged?.();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '裁决 Proto 归属失败');
    } finally {
      setBusyKey(null);
    }
  };

  const handleExemptDuplicate = async (logicalPath: string) => {
    setBusyKey(`exempt:${logicalPath}`);
    try {
      await protoOwnershipApi.exemptDuplicateSupplies({ logical_paths: [logicalPath] });
      toast.success(`已将 ${logicalPath} 加入共享基座豁免清单并重算归属`);
      await loadGovernanceData();
      onGovernanceChanged?.();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '加入基座豁免失败');
    } finally {
      setBusyKey(null);
    }
  };

  const handleRemediateDuplicate = async (logicalPath: string) => {
    setBusyKey(`remediate:${logicalPath}`);
    try {
      const res = await protoOwnershipApi.remediateDuplicateSupplies({ logical_paths: [logicalPath] });
      toast.success(`已为 ${logicalPath} 生成 ${res.plans.length} 份源码整改计划`);
      await loadGovernanceData();
      onGovernanceChanged?.();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '转入源码整改失败');
    } finally {
      setBusyKey(null);
    }
  };

  const gapRepoRows = useMemo(() => {
    if (!gaps?.subsystems) return [];
    return gaps.subsystems.flatMap((sub) =>
      sub.repos
        .filter((repo) => repo.gap_file_count > 0)
        .map((repo) => ({ sub, repo }))
    );
  }, [gaps]);

  const ambiguousFiles = gaps?.ambiguous_files ?? [];
  const duplicateItems = duplicates?.items ?? [];
  const summary = gaps?.summary;

  return (
    <section
      className="code-inbox-dep-section code-ownership-panel"
      data-testid="proto-ownership-governance-section"
    >
      <div className="code-ownership-panel__header">
        <div>
          <h4 className="code-inbox-section-title">
            设计期 Proto 归属覆盖与跨仓重复供给治理
          </h4>
          {summary && (
            <div className="code-ownership-metrics" data-testid="proto-ownership-summary-bar">
              <span className="code-ownership-chip">总文件 {summary.total_files}</span>
              <span className="code-ownership-chip code-ownership-chip--primary">
                模块覆盖率 {formatPercent(summary.module_coverage_ratio)}
              </span>
              <span className="code-ownership-chip code-ownership-chip--success">
                有效覆盖率 {formatPercent(summary.effective_coverage_ratio)}
              </span>
              <span className="code-ownership-chip code-ownership-chip--warning">
                待补缺口 {summary.total_gap_files}
              </span>
              <span className="code-ownership-chip">
                子系统托底 {summary.subsystem_fallback_files}
              </span>
              <span className="code-ownership-chip code-ownership-chip--danger">
                目录歧义 {summary.ambiguous_files}
              </span>
              {summary.exempt_shared_base_files > 0 && (
                <span className="code-ownership-chip">
                  基座豁免 {summary.exempt_shared_base_files}
                </span>
              )}
              {summary.external_copy_files > 0 && (
                <span className="code-ownership-chip">
                  外部拷贝 {summary.external_copy_files}
                </span>
              )}
            </div>
          )}
        </div>

        <div className="code-inbox-dep-card__actions">
          <button
            type="button"
            className="btn btn-secondary btn-sm"
            data-testid="proto-ownership-export-csv-btn"
            disabled={loading || busyKey !== null}
            onClick={() => void handleExportCSV()}
          >
            <Download size={13} />
            <span>导出缺口 CSV</span>
          </button>
          {isAdmin && (
            <button
              type="button"
              className="btn btn-primary btn-sm"
              data-testid="proto-ownership-reconcile-btn"
              disabled={loading || busyKey !== null}
              onClick={() => void handleReconcile()}
            >
              <RefreshCw size={13} />
              <span>{busyKey === 'reconcile' ? '重算中...' : '触发归属重算'}</span>
            </button>
          )}
        </div>
      </div>

      {gapRepoRows.length > 0 && (
        <div className="code-ownership-subblock" data-testid="proto-ownership-gaps-list">
          <div className="code-ownership-subblock__title">
            按子系统 → 仓库归属缺口清单 ({gapRepoRows.length} 个仓库待补)
          </div>
          <div className="code-ownership-list">
            {gapRepoRows.map(({ sub, repo }) => (
              <div
                key={`${sub.subsystem_code}-${repo.git_repo_id}`}
                className="code-inbox-dep-card"
                data-testid={`proto-ownership-gap-repo-${repo.git_repo_id}`}
              >
                <div className="code-inbox-dep-card__info">
                  <div className="code-inbox-dep-card__title">
                    <strong>{sub.subsystem_name || '未绑定子系统仓库'}</strong>
                    <span className="code-inbox-muted">→</span>
                    <span className="code-inbox-code">{repo.repo_name}</span>
                    {repo.primary_gap_reason && (
                      <span className="code-inbox-kind-tag code-inbox-kind-tag--multi_host">
                        {GAP_REASON_LABEL[repo.primary_gap_reason] || repo.primary_gap_reason}
                      </span>
                    )}
                  </div>
                  <div className="code-inbox-dep-card__meta">
                    <span>缺口文件 {repo.gap_file_count} / {repo.total_files}</span>
                    <span>精确命中 {repo.matched_exact_files}</span>
                  </div>
                </div>
              </div>
            ))}
          </div>
        </div>
      )}

      {ambiguousFiles.length > 0 && (
        <div className="code-ownership-subblock" data-testid="proto-ownership-ambiguous-list">
          <div className="code-ownership-subblock__title">
            目录前缀歧义待人工裁决 ({ambiguousFiles.length})
          </div>
          <div className="code-ownership-list">
            {ambiguousFiles.map((file) => {
              const targetVal = defaultCandidateForFile(file);
              const candidateOptions =
                file.candidates && file.candidates.length > 0
                  ? file.candidates.map((cand) => ({
                      id: cand.element_id,
                      label: `${cand.name} (${cand.code})${cand.subdir ? ` [${cand.subdir}]` : ''}`,
                    }))
                  : modules.map((m) => ({
                      id: Number(m.id),
                      label: `${m.name} (${m.code})`,
                    }));

              return (
                <div
                  key={file.proto_file_id}
                  className="code-inbox-dep-card"
                  data-testid={`proto-ownership-ambiguous-row-${file.proto_file_id}`}
                >
                  <div className="code-inbox-dep-card__info">
                    <div className="code-inbox-dep-card__title">
                      <span className="code-inbox-code">{file.file_path}</span>
                      <span className="code-inbox-proto-tag code-inbox-proto-tag--suggested">
                        AMBIGUOUS
                      </span>
                    </div>
                    <div className="code-inbox-dep-card__meta">
                      <span>仓库路径: {file.repo_file_path || file.file_path}</span>
                    </div>
                  </div>
                  {isAdmin && (
                    <div className="code-inbox-dep-card__actions">
                      <select
                        className="code-select code-inbox-select"
                        aria-label={`选择 ${file.file_path} 归属模块`}
                        data-testid={`proto-ownership-override-select-${file.proto_file_id}`}
                        value={targetVal > 0 ? String(targetVal) : ''}
                        onChange={(e) => {
                          const nextId = Number(e.target.value);
                          setSelectedTargets((prev) => ({ ...prev, [file.proto_file_id]: nextId }));
                        }}
                      >
                        {candidateOptions.map((opt) => (
                          <option key={opt.id} value={opt.id}>
                            {opt.label}
                          </option>
                        ))}
                      </select>
                      <button
                        type="button"
                        className="btn btn-primary btn-sm"
                        data-testid={`proto-ownership-override-btn-${file.proto_file_id}`}
                        disabled={!targetVal || busyKey !== null}
                        onClick={() => void handleOverride(file)}
                      >
                        <Check size={13} />
                        <span>确认归属</span>
                      </button>
                    </div>
                  )}
                </div>
              );
            })}
          </div>
        </div>
      )}

      {duplicateItems.length > 0 && (
        <div className="code-ownership-subblock" data-testid="proto-ownership-duplicate-supplies">
          <div className="code-ownership-subblock__title">
            未豁免跨仓重复供给双出口处置 ({duplicateItems.length})
          </div>
          <div className="code-ownership-list">
            {duplicateItems.map((item) => (
              <div
                key={item.logical_path}
                className="code-inbox-dep-card"
                data-testid={`dup-supply-row-${item.logical_path}`}
              >
                <div className="code-inbox-dep-card__info">
                  <div className="code-inbox-dep-card__title">
                    <span className="code-inbox-code">{item.logical_path}</span>
                    <span
                      className={`code-inbox-kind-tag ${
                        item.content_identical ? '' : 'code-inbox-kind-tag--placement_drift'
                      }`}
                    >
                      {item.content_identical ? '内容一致' : '内容分叉'}
                    </span>
                    <span className="code-inbox-muted">
                      涉及 {item.repo_count} 仓 / {item.file_copies} 份拷贝
                    </span>
                  </div>
                  <div className="code-inbox-dep-card__meta">
                    {item.candidates.map((cand) => (
                      <span key={cand.proto_file_id} className="code-inbox-placement-chip">
                        {cand.repo_name}
                        {cand.is_winner ? ' (主供给)' : ''}
                      </span>
                    ))}
                  </div>
                </div>
                {isAdmin && (
                  <div className="code-inbox-dep-card__actions">
                    <button
                      type="button"
                      className={`btn btn-sm ${
                        item.content_identical ? 'btn-primary' : 'btn-secondary'
                      }`}
                      data-testid={`dup-supply-exempt-${item.logical_path}`}
                      disabled={busyKey !== null}
                      onClick={() => void handleExemptDuplicate(item.logical_path)}
                    >
                      <span>确认为基座 · 加入豁免</span>
                    </button>
                    <button
                      type="button"
                      className={`btn btn-sm ${
                        item.content_identical ? 'btn-secondary' : 'btn-primary'
                      }`}
                      data-testid={`dup-supply-remediate-${item.logical_path}`}
                      disabled={busyKey !== null}
                      onClick={() => void handleRemediateDuplicate(item.logical_path)}
                    >
                      <span>确认为拷贝 · 转入整改</span>
                    </button>
                  </div>
                )}
              </div>
            ))}
          </div>
        </div>
      )}
    </section>
  );
};

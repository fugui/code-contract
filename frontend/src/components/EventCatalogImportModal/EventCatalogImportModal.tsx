import React, { useMemo, useState } from 'react';
import { Modal } from '@code/common';
import { ContractVersionSelect } from '../ContractVersionSelect';
import * as eventApi from '../../api/contract_event';
import { ApiRequestError } from '../../api/client';
import type { EventCatalogImportItemReport, EventCatalogImportResp } from '../../types';
import { useToast } from '../../utils/toast';
import '../../pages/EventContractsWorkbenchPage/EventContractsWorkbenchPage.css';

export interface EventCatalogImportModalProps {
  open: boolean;
  onClose: () => void;
  onImported: () => void;
  defaultVersionId?: number;
}

type ReportFilterMode = 'issues' | 'changes' | 'all';

const SAMPLE_MANIFEST = JSON.stringify(
  {
    schema_version: '1.0',
    source_repos: ['swp', 'wa', 'sc'],
    events: [
      {
        topic: 'WAC_STATUS_TOPIC_CHANGED',
        payload_format: 'PROTOBUF',
        payload_type: 'wa.wal.WACStatusChangedMsg',
        proto_file: 'wa/wal/proto/wac_status.proto',
        publishers: ['wal'],
        stateful: false,
        description: 'WAC 状态变更通知',
      },
      {
        topic: 'MSC_PARA_EVENT',
        payload_format: 'C_STRUCT',
        payload_type: 'SCActionResultAvailableMsg',
        struct_size: 16,
        struct_layout: [
          { name: 'errorCode', type: 'uint64_le', offset: 0 },
          { name: 'actionId', type: 'int32_le', offset: 8, is_correlation: true },
          { name: 'isCancelled', type: 'int32_le', offset: 12 },
        ],
        publishers: ['sc'],
        subscribers: ['wal'],
        stateful: true,
        correlation_field: 'actionId',
        description: '测量端 SC 异步动作结果就绪事件',
      },
      {
        is_dynamic: true,
        topic_pattern: 'UNIT_STATUS_{unitId}',
        payload_format: 'RAW_BYTES',
        publishers: ['unit_ctrl'],
        description: '运行期动态拼接的 Topic 参考模板',
      },
    ],
  },
  null,
  2
);

function isIssueReportItem(item: EventCatalogImportItemReport): boolean {
  return (
    !item.valid ||
    !item.authorized ||
    item.action === 'ERROR' ||
    item.action === 'FORBIDDEN' ||
    item.match_status === 'AMBIGUOUS' ||
    item.match_status === 'NOT_FOUND'
  );
}

function isChangeReportItem(item: EventCatalogImportItemReport): boolean {
  return item.action === 'CREATE' || item.action === 'UPDATE';
}

function formatActionLabel(action?: string): string {
  switch (action) {
    case 'CREATE':
      return '新增';
    case 'UPDATE':
      return '更新';
    case 'UNCHANGED':
      return '无变更';
    case 'SKIPPED':
      return '已跳过';
    case 'ERROR':
      return '校验失败';
    case 'FORBIDDEN':
      return '无权限';
    default:
      return action || '—';
  }
}

function formatMatchStatusLabel(status?: string): string {
  switch (status) {
    case 'MATCHED':
      return '已匹配';
    case 'AMBIGUOUS':
      return '存在歧义';
    case 'NOT_FOUND':
      return '未找到定义';
    case 'N/A':
    case '':
    case undefined:
      return '无需匹配';
    default:
      return status;
  }
}

function formatPayloadFormatLabel(fmt?: string): string {
  const upper = (fmt || '').toUpperCase();
  if (upper === 'PROTOBUF') return 'Protobuf';
  if (upper === 'C_STRUCT') return 'C 结构体';
  return '原始字节';
}

export const EventCatalogImportModal: React.FC<EventCatalogImportModalProps> = ({
  open,
  onClose,
  onImported,
  defaultVersionId,
}) => {
  const toast = useToast();
  const [versionId, setVersionId] = useState<number | undefined>(defaultVersionId);
  const [manifestText, setManifestText] = useState('');
  const [skipErrors, setSkipErrors] = useState(false);
  const [busy, setBusy] = useState(false);
  const [report, setReport] = useState<EventCatalogImportResp | null>(null);
  const [reportFilter, setReportFilter] = useState<ReportFilterMode>('all');
  const [errorBanner, setErrorBanner] = useState('');

  const pickDefaultFilter = (res: EventCatalogImportResp): ReportFilterMode => {
    const issueCount = res.items.filter(isIssueReportItem).length;
    if (issueCount > 0) return 'issues';
    const changeCount = res.items.filter(isChangeReportItem).length;
    if (changeCount > 0) return 'changes';
    return 'all';
  };

  const handleFileUpload = (file?: File) => {
    if (!file) return;
    const reader = new FileReader();
    reader.onload = () => {
      if (typeof reader.result === 'string') {
        setManifestText(reader.result);
        setReport(null);
        setErrorBanner('');
      }
    };
    reader.readAsText(file, 'utf-8');
  };

  const runImport = async (dryRun: boolean) => {
    const trimmed = manifestText.trim();
    if (!trimmed) {
      toast.error('请先粘贴或选择事件清单 JSON 文件');
      return;
    }
    setBusy(true);
    setErrorBanner('');
    try {
      const res = await eventApi.importContractEventCatalog(trimmed, {
        dry_run: dryRun,
        version_id: versionId,
        descriptor_fingerprint: !dryRun ? report?.descriptor_fingerprint : undefined,
        skip_errors: !dryRun && skipErrors,
      });
      setReport(res);
      setReportFilter(pickDefaultFilter(res));
      if (dryRun) {
        toast.success(`校验预览完成：共 ${res.summary.total} 项，有效 ${res.summary.valid} 项`);
      } else {
        toast.success(
          `导入完成：新增 ${res.summary.created}，更新 ${res.summary.updated}，跳过 ${res.summary.skipped}`
        );
        onImported();
      }
    } catch (err) {
      if (err instanceof ApiRequestError && err.data && typeof err.data === 'object') {
        const payload = err.data as Partial<EventCatalogImportResp>;
        if (payload.items && payload.summary) {
          const full = payload as EventCatalogImportResp;
          setReport(full);
          setReportFilter(pickDefaultFilter(full));
        }
        setErrorBanner(payload.error || err.message);
      } else {
        setErrorBanner(err instanceof Error ? err.message : '导入事件清单失败');
      }
    } finally {
      setBusy(false);
    }
  };

  const issueCount = useMemo(
    () => (report ? report.items.filter(isIssueReportItem).length : 0),
    [report]
  );
  const changeCount = useMemo(
    () => (report ? report.items.filter(isChangeReportItem).length : 0),
    [report]
  );
  const visibleReportItems = useMemo(() => {
    if (!report) return [];
    if (reportFilter === 'issues') return report.items.filter(isIssueReportItem);
    if (reportFilter === 'changes') return report.items.filter(isChangeReportItem);
    return report.items;
  }, [report, reportFilter]);

  const renderMatchBadge = (status?: string) => {
    const label = formatMatchStatusLabel(status);
    if (status === 'MATCHED') return <span className="code-badge code-badge--success">{label}</span>;
    if (status === 'AMBIGUOUS') return <span className="code-badge code-badge--warning">{label}</span>;
    if (status === 'NOT_FOUND') return <span className="code-badge code-badge--danger">{label}</span>;
    return <span className="code-badge code-badge--neutral">{label}</span>;
  };

  return (
    <Modal
      open={open}
      onClose={onClose}
      title="导入事件清单"
      width="min(960px, 92vw)"
      testId="event-catalog-import-modal"
      footer={
        <div style={{ display: 'flex', justifyContent: 'space-between', width: '100%', gap: '8px', flexWrap: 'wrap' }}>
          <label className="ec-inline-check">
            <input
              type="checkbox"
              checked={skipErrors}
              onChange={(e) => setSkipErrors(e.target.checked)}
            />
            <span className="code-text-xs">正式导入时跳过异常或无权限项（默认整批回滚）</span>
          </label>
          <div style={{ display: 'flex', gap: '8px' }}>
            <button type="button" className="code-btn code-btn--secondary" onClick={onClose}>
              关闭
            </button>
            <button
              type="button"
              className="code-btn code-btn--secondary"
              disabled={busy}
              data-testid="btn-catalog-dry-run"
              onClick={() => void runImport(true)}
            >
              {busy ? '处理中...' : '先校验预览'}
            </button>
            <button
              type="button"
              className="code-btn code-btn--primary"
              disabled={busy || !report || !report.dry_run}
              data-testid="btn-catalog-commit-import"
              title={!report?.dry_run ? '请先完成校验预览以锁定目标版本定义' : undefined}
              onClick={() => void runImport(false)}
            >
              确认正式导入
            </button>
          </div>
        </div>
      }
    >
      <div style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
        <div className="ec-import-notice">
          导入仅更新事件结构定义与发布订阅线索，不会自动启用重放注入，也不会修改已生效绑定的锁定版本。
        </div>

        <div style={{ display: 'flex', gap: '10px', alignItems: 'center', flexWrap: 'wrap' }}>
          <div className="ec-version-select">
            <ContractVersionSelect
              label="目标产品版本"
              placeholder="默认版本"
              value={versionId}
              onChange={(vid) => {
                setVersionId(vid);
                setReport(null);
              }}
            />
          </div>
          <label className="code-btn code-btn--secondary code-btn--sm" style={{ cursor: 'pointer' }}>
            选择 JSON 文件
            <input
              type="file"
              accept=".json,application/json"
              style={{ display: 'none' }}
              onChange={(e) => handleFileUpload(e.target.files?.[0])}
            />
          </label>
          <button
            type="button"
            className="code-btn code-btn--secondary code-btn--sm"
            onClick={() => {
              setManifestText(SAMPLE_MANIFEST);
              setReport(null);
              setErrorBanner('');
            }}
          >
            载入参考样例
          </button>
        </div>

        <textarea
          className="code-textarea code-font-mono"
          rows={8}
          data-testid="catalog-manifest-textarea"
          placeholder="在此粘贴事件清单 JSON 内容..."
          value={manifestText}
          onChange={(e) => {
            setManifestText(e.target.value);
            setReport(null);
          }}
        />

        {errorBanner && (
          <div data-testid="catalog-import-error" className="ec-import-error">
            {errorBanner}
          </div>
        )}

        {report && (
          <div style={{ display: 'flex', flexDirection: 'column', gap: '8px' }} data-testid="catalog-import-report">
            <div className="ec-import-filter-bar">
              <div className="ec-filter-pills" role="group" aria-label="导入结果筛选">
                <button
                  type="button"
                  data-testid="import-filter-issues"
                  className={`ec-filter-pill ${reportFilter === 'issues' ? 'ec-filter-pill--active' : ''}`}
                  onClick={() => setReportFilter('issues')}
                >
                  <span>异常项</span>
                  <span className="ec-filter-pill__count">{issueCount}</span>
                </button>
                <button
                  type="button"
                  data-testid="import-filter-changes"
                  className={`ec-filter-pill ${reportFilter === 'changes' ? 'ec-filter-pill--active' : ''}`}
                  onClick={() => setReportFilter('changes')}
                >
                  <span>变更项</span>
                  <span className="ec-filter-pill__count">{changeCount}</span>
                </button>
                <button
                  type="button"
                  data-testid="import-filter-all"
                  className={`ec-filter-pill ${reportFilter === 'all' ? 'ec-filter-pill--active' : ''}`}
                  onClick={() => setReportFilter('all')}
                >
                  <span>全部</span>
                  <span className="ec-filter-pill__count">{report.summary.total}</span>
                </button>
              </div>
              <span className="code-text-xs code-color-muted">
                {`${report.dry_run ? '预览完成' : '已导入'} · 新增 ${report.summary.created} / 更新 ${report.summary.updated} / 异常 ${report.summary.invalid} / 无权限 ${report.summary.forbidden}`}
              </span>
            </div>

            {visibleReportItems.length === 0 ? (
              <div className="code-empty-pane">当前分类下无条目。</div>
            ) : (
              <div className="code-table-wrapper ec-import-table-scroll">
                <table className="code-table code-table--compact">
                  <thead>
                    <tr>
                      <th>Topic / 模板</th>
                      <th>格式与类型</th>
                      <th>定义匹配</th>
                      <th>预计动作</th>
                      <th>诊断与候选</th>
                    </tr>
                  </thead>
                  <tbody>
                    {visibleReportItems.map((item) => (
                      <tr key={item.index}>
                        <td className="code-font-mono">
                          {item.is_dynamic ? (
                            <span>
                              <span className="code-badge code-badge--info">动态</span>{' '}
                              {item.topic_pattern}
                            </span>
                          ) : (
                            item.topic
                          )}
                        </td>
                        <td className="code-font-mono">
                          <div>{formatPayloadFormatLabel(item.payload_format)}</div>
                          {item.payload_type && (
                            <div className="code-text-xs code-color-muted">{item.payload_type}</div>
                          )}
                        </td>
                        <td>{renderMatchBadge(item.match_status)}</td>
                        <td>
                          <span
                            className={`code-badge ${
                              item.action === 'ERROR' || item.action === 'FORBIDDEN'
                                ? 'code-badge--danger'
                                : item.action === 'CREATE' || item.action === 'UPDATE'
                                  ? 'code-badge--success'
                                  : 'code-badge--neutral'
                            }`}
                          >
                            {formatActionLabel(item.action)}
                          </span>
                        </td>
                        <td className="code-text-xs">
                          {item.errors?.map((e, i) => (
                            <div key={i} style={{ color: 'var(--color-danger)' }}>
                              {e}
                            </div>
                          ))}
                          {item.warnings?.map((w, i) => (
                            <div key={i} style={{ color: 'var(--color-warning)' }}>
                              {w}
                            </div>
                          ))}
                          {item.candidates && item.candidates.length > 0 && (
                            <div className="code-color-muted code-font-mono">
                              候选：
                              {item.candidates.map((c) => `${c.full_name} (${c.proto_file})`).join('；')}
                            </div>
                          )}
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}
          </div>
        )}
      </div>
    </Modal>
  );
};

export default EventCatalogImportModal;

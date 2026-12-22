import React, { useState } from 'react';
import { Modal } from '@code/common';
import { ContractVersionSelect } from '../ContractVersionSelect';
import * as eventApi from '../../api/contract_event';
import { ApiRequestError } from '../../api/client';
import type { EventCatalogImportResp } from '../../types';
import { useToast } from '../../utils/toast';

export interface EventCatalogImportModalProps {
  open: boolean;
  onClose: () => void;
  onImported: () => void;
  defaultVersionId?: number;
}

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
        description: 'WAC 状态变更通知（B 类无前置通知）',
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
        description: '测量端 SC 异步动作结果就绪事件（A 类因果闭环）',
      },
      {
        is_dynamic: true,
        topic_pattern: 'UNIT_STATUS_{unitId}',
        payload_format: 'RAW_BYTES',
        publishers: ['unit_ctrl'],
        description: '运行期拼接 topic 参考模板（不进入精确白名单）',
      },
    ],
  },
  null,
  2
);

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
  const [errorBanner, setErrorBanner] = useState('');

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
      toast.error('请先粘贴或上传 EventCatalogManifest v1.0 JSON 清单');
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
      if (dryRun) {
        toast.success(`预演完成：共 ${res.summary.total} 项，有效 ${res.summary.valid} 项`);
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
          setReport(payload as EventCatalogImportResp);
        }
        setErrorBanner(payload.error || err.message);
      } else {
        setErrorBanner(err instanceof Error ? err.message : '执行目录导入失败');
      }
    } finally {
      setBusy(false);
    }
  };

  const renderMatchBadge = (status?: string) => {
    if (status === 'MATCHED') return <span className="code-badge code-badge--success">MATCHED</span>;
    if (status === 'AMBIGUOUS') return <span className="code-badge code-badge--warning">AMBIGUOUS</span>;
    if (status === 'NOT_FOUND') return <span className="code-badge code-badge--danger">NOT_FOUND</span>;
    return <span className="code-badge code-badge--neutral">{status || 'N/A'}</span>;
  };

  return (
    <Modal
      open={open}
      onClose={onClose}
      title="批量导入事件契约目录 (EventCatalogManifest v1.0)"
      width="min(960px, 92vw)"
      testId="event-catalog-import-modal"
      footer={
        <div style={{ display: 'flex', justifyContent: 'space-between', width: '100%', gap: '8px', flexWrap: 'wrap' }}>
          <label style={{ display: 'inline-flex', alignItems: 'center', gap: '6px', fontSize: '12px' }}>
            <input
              type="checkbox"
              checked={skipErrors}
              onChange={(e) => setSkipErrors(e.target.checked)}
            />
            正式导入时跳过校验/权限失败项（默认原子回滚）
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
              {busy ? '处理中...' : '预演校验 (dry_run)'}
            </button>
            <button
              type="button"
              className="code-btn code-btn--primary"
              disabled={busy || !report || !report.dry_run}
              data-testid="btn-catalog-commit-import"
              title={!report?.dry_run ? '请先完成预演校验以锁定描述集指纹' : undefined}
              onClick={() => void runImport(false)}
            >
              确认正式导入
            </button>
          </div>
        </div>
      }
    >
      <div style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
        <div className="code-text-xs code-color-muted">
          遵循 ADR-46 D7 与附录 B：仅写入解码定义与线索（<code>decode_enabled=true</code>），严禁自动开启重放注入（<code>inject_enabled</code>）或篡改存量已批准绑定锁定的 <code>catalog_sha256</code>。
        </div>

        <div style={{ display: 'flex', gap: '10px', alignItems: 'center', flexWrap: 'wrap' }}>
          <div style={{ minWidth: '220px' }}>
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
          rows={9}
          data-testid="catalog-manifest-textarea"
          placeholder="在此粘贴 EventCatalogManifest v1.0 JSON 内容..."
          value={manifestText}
          onChange={(e) => {
            setManifestText(e.target.value);
            setReport(null);
          }}
        />

        {errorBanner && (
          <div
            data-testid="catalog-import-error"
            style={{
              padding: '8px 12px',
              borderRadius: 'var(--radius-sm)',
              border: '1px solid var(--color-danger)',
              background: 'var(--color-bg-muted)',
              color: 'var(--color-danger)',
              fontSize: '12px',
            }}
          >
            {errorBanner}
          </div>
        )}

        {report && (
          <div style={{ display: 'flex', flexDirection: 'column', gap: '8px' }} data-testid="catalog-import-report">
            <div className="code-text-xs code-font-mono code-color-muted">
              {`${report.dry_run ? '预演结果' : '导入结果'} · 版本 ID:${report.version_id} · 描述集指纹: ${report.descriptor_fingerprint || '(空)'} · 清单 SHA-256: ${report.manifest_sha256.slice(0, 12)}`}
            </div>
            <div style={{ display: 'flex', gap: '8px', flexWrap: 'wrap' }}>
              <span className="code-badge code-badge--neutral">{`总计 ${report.summary.total}`}</span>
              <span className="code-badge code-badge--success">{`MATCHED ${report.summary.matched}`}</span>
              <span className="code-badge code-badge--warning">{`AMBIGUOUS ${report.summary.ambiguous}`}</span>
              <span className="code-badge code-badge--danger">{`NOT_FOUND ${report.summary.not_found}`}</span>
              <span className="code-badge code-badge--danger">{`无效 ${report.summary.invalid}`}</span>
              <span className="code-badge code-badge--danger">{`越权 ${report.summary.forbidden}`}</span>
            </div>

            <div className="code-table-wrapper" style={{ maxHeight: '260px', overflow: 'auto' }}>
              <table className="code-table code-table--compact">
                <thead>
                  <tr>
                    <th>条目</th>
                    <th>格式 / 类型</th>
                    <th>Proto 匹配</th>
                    <th>动作</th>
                    <th>诊断与候选</th>
                  </tr>
                </thead>
                <tbody>
                  {report.items.map((item) => (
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
                        <div>{item.payload_format}</div>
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
                          {item.action}
                        </span>
                      </td>
                      <td style={{ fontSize: '12px' }}>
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
                          <div className="code-text-xs code-color-muted code-font-mono">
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
          </div>
        )}
      </div>
    </Modal>
  );
};

export default EventCatalogImportModal;

import React, { useCallback, useEffect, useState } from 'react';
import { Pagination } from '@code/common';
import * as eventApi from '../../api/contract_event';
import type { ContractEventRecord, EventReconcileSummaryDTO } from '../../types';
import { useToast } from '../../utils/toast';

export interface ContractEventTableProps {
  sessionId: string;
  onInspectEvent: (event: ContractEventRecord) => void;
  onFilterTrace?: (traceId: string) => void;
  initialTopic?: string;
}

export const ContractEventTable: React.FC<ContractEventTableProps> = ({
  sessionId,
  onInspectEvent,
  onFilterTrace,
  initialTopic = '',
}) => {
  const toast = useToast();
  const [topicFilter, setTopicFilter] = useState(initialTopic);
  const [sideFilter, setSideFilter] = useState('');
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(25);
  const [items, setItems] = useState<ContractEventRecord[]>([]);
  const [total, setTotal] = useState(0);
  const [loading, setLoading] = useState(false);
  const [reconcile, setReconcile] = useState<EventReconcileSummaryDTO | null>(null);
  const [reconciling, setReconciling] = useState(false);

  const loadEvents = useCallback(async () => {
    if (!sessionId) return;
    setLoading(true);
    try {
      const res = await eventApi.listRecordingSessionContractEvents(sessionId, {
        topic: topicFilter.trim() || undefined,
        side: sideFilter || undefined,
        page,
        page_size: pageSize,
      });
      setItems(res.items || []);
      setTotal(res.total || 0);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '加载契约事件列表失败');
    } finally {
      setLoading(false);
    }
  }, [sessionId, topicFilter, sideFilter, page, pageSize, toast]);

  const loadReconcile = useCallback(async () => {
    if (!sessionId) return;
    setReconciling(true);
    try {
      const summary = await eventApi.reconcileRecordingSessionContractEvents(
        sessionId,
        topicFilter.trim() || undefined
      );
      setReconcile(summary);
    } catch {
      setReconcile(null);
    } finally {
      setReconciling(false);
    }
  }, [sessionId, topicFilter]);

  useEffect(() => {
    void loadEvents();
  }, [loadEvents]);

  useEffect(() => {
    void loadReconcile();
  }, [loadReconcile]);

  return (
    <div data-testid="contract-event-table">
      <div
        style={{
          display: 'flex',
          justifyContent: 'space-between',
          alignItems: 'center',
          gap: '8px',
          flexWrap: 'wrap',
          marginBottom: '10px',
        }}
      >
        <div style={{ display: 'flex', alignItems: 'center', gap: '8px', flexWrap: 'wrap' }}>
          <input
            type="text"
            className="code-input code-input--sm"
            placeholder="按 Topic 过滤 (如 MSC_PARA_EVENT)..."
            value={topicFilter}
            onChange={(e) => {
              setTopicFilter(e.target.value);
              setPage(1);
            }}
            data-testid="event-filter-topic"
          />
          <select
            className="code-select code-select--sm"
            value={sideFilter}
            onChange={(e) => {
              setSideFilter(e.target.value);
              setPage(1);
            }}
            data-testid="event-filter-side"
          >
            <option value="">全部方向 (PUB/DELIVER)</option>
            <option value="PUB">仅发布侧 (PUB)</option>
            <option value="DELIVER">仅投递侧 (DELIVER)</option>
          </select>
        </div>

        <button
          type="button"
          className="code-btn code-btn--secondary code-btn--sm"
          onClick={() => {
            void loadEvents();
            void loadReconcile();
          }}
          disabled={loading || reconciling}
          data-testid="btn-reconcile-events"
        >
          {reconciling ? '对账中...' : '刷新与事件对账'}
        </button>
      </div>

      {reconcile && (
        <div
          className="code-p-sm code-mb-sm"
          data-testid="event-reconcile-banner"
          style={{
            borderRadius: '6px',
            border: '1px solid var(--color-border-primary)',
            background: 'var(--color-bg-secondary)',
            fontSize: '12px',
            display: 'flex',
            alignItems: 'center',
            gap: '12px',
            flexWrap: 'wrap',
            marginBottom: '10px',
            padding: '8px 12px',
          }}
        >
          <strong>契约事件对账摘要:</strong>
          <span>{`PUB 捕获 ${reconcile.pub_count} 条`}</span>
          <span>{`同窗口 RPC actionId ${reconcile.rpc_action_count} 个`}</span>
          <span>{`精确匹配 ${reconcile.matched_count} 条`}</span>
          <span
            className={`code-badge ${
              reconcile.delta === 0 ? 'code-badge--success' : 'code-badge--warning'
            }`}
          >
            {`偏差 Δ=${reconcile.delta}`}
          </span>
        </div>
      )}

      <div className="code-table-wrapper">
        {loading ? (
          <div className="code-page-state">正在加载契约事件记录...</div>
        ) : (
          <table className="code-table">
            <thead>
              <tr>
                <th>发生时间</th>
                <th>Topic</th>
                <th>方向</th>
                <th>归因状态</th>
                <th>关联键</th>
                <th>TraceID</th>
                <th>发布进程</th>
                <th>载荷摘要</th>
                <th>操作</th>
              </tr>
            </thead>
            <tbody>
              {items.length === 0 ? (
                <tr>
                  <td colSpan={9} className="code-text-center code-text-muted code-p-md">
                    该录制批次暂未捕获到 PUB/SUB 契约事件
                  </td>
                </tr>
              ) : (
                items.map((ev) => {
                  const isAttributed = Boolean(ev.binding_id || ev.binding_ids?.length);
                  const corrText = ev.correlation
                    ? Object.entries(ev.correlation)
                        .map(([k, v]) => `${k}=${String(v)}`)
                        .join(', ')
                    : '-';
                  return (
                    <tr key={String(ev.id)} data-testid={`contract-event-row-${ev.id}`}>
                      <td className="code-text-xs code-font-mono">
                        {ev.occurred_at ? new Date(ev.occurred_at).toLocaleString() : '-'}
                      </td>
                      <td className="code-font-mono">
                        <strong>{ev.topic}</strong>
                      </td>
                      <td>
                        <span className="code-badge code-badge--info">{ev.side}</span>
                      </td>
                      <td>
                        <span
                          className={`code-badge ${
                            isAttributed ? 'code-badge--success' : 'code-badge--warning'
                          }`}
                        >
                          {isAttributed ? '契约事件' : '未归因事件'}
                        </span>
                      </td>
                      <td className="code-font-mono code-text-xs">{corrText || '-'}</td>
                      <td className="code-font-mono code-text-xs">
                        {ev.trace_id ? (
                          onFilterTrace ? (
                            <button
                              type="button"
                              className="code-btn code-btn--link code-btn--xs code-font-mono"
                              onClick={() => onFilterTrace(ev.trace_id!)}
                            >
                              {ev.trace_id}
                            </button>
                          ) : (
                            ev.trace_id
                          )
                        ) : (
                          '-'
                        )}
                      </td>
                      <td className="code-text-xs code-font-mono">
                        {ev.process_name || '-'}
                        {ev.pid ? ` (PID ${ev.pid})` : ''}
                        {ev.process_id && <div>实例 ID:{ev.process_id} · UID {ev.uid}</div>}
                        {ev.binding_ids?.length ? <div>绑定 {ev.binding_ids.join(', ')}</div> : null}
                      </td>
                      <td className="code-text-xs code-font-mono" style={{ maxWidth: '240px', overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                        {ev.payload_json ? JSON.stringify(ev.payload_json) : ev.payload_sha256.slice(0, 12)}
                      </td>
                      <td>
                        <button
                          type="button"
                          className="code-btn code-btn--secondary code-btn--xs"
                          onClick={() => onInspectEvent(ev)}
                          data-testid={`btn-inspect-event-${ev.id}`}
                        >
                          事件解剖
                        </button>
                      </td>
                    </tr>
                  );
                })
              )}
            </tbody>
          </table>
        )}
      </div>

      <div className="code-page-pagination">
        <Pagination
          totalItems={total}
          page={page}
          pageSize={pageSize}
          onPageChange={setPage}
          onPageSizeChange={setPageSize}
        />
      </div>
    </div>
  );
};

export default ContractEventTable;

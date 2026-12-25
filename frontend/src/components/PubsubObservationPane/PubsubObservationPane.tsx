import React, { useCallback, useEffect, useState } from 'react';
import { Drawer, Pagination } from '@code/common';
import * as eventApi from '../../api/contract_event';
import type {
  ObservationStatsTotals,
  ObservationSuppressionEntry,
  PubsubObservationDetailDTO,
  PubsubObservationItem,
  RecordingSession,
} from '../../types';
import { useToast } from '../../utils/toast';

export interface PubsubObservationPaneProps {
  session: RecordingSession;
}

export const PubsubObservationPane: React.FC<PubsubObservationPaneProps> = ({ session }) => {
  const toast = useToast();
  const [items, setItems] = useState<PubsubObservationItem[]>([]);
  const [total, setTotal] = useState(0);
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(25);
  const [loading, setLoading] = useState(false);

  const [search, setSearch] = useState('');
  const [sideFilter, setSideFilter] = useState('');
  const [statusFilter, setStatusFilter] = useState('');
  const [truncatedOnly, setTruncatedOnly] = useState(false);

  const [canViewPayload, setCanViewPayload] = useState(false);
  const [statsSummary, setStatsSummary] = useState<ObservationStatsTotals | null>(null);
  const [suppressionSummary, setSuppressionSummary] = useState<ObservationSuppressionEntry[]>([]);
  const [promotedTopics, setPromotedTopics] = useState<string[]>([]);

  const [detailOpen, setDetailOpen] = useState(false);
  const [detailLoading, setDetailLoading] = useState(false);
  const [detailData, setDetailData] = useState<PubsubObservationDetailDTO | null>(null);
  const [detailError, setDetailError] = useState('');

  const loadObservations = useCallback(async () => {
    setLoading(true);
    try {
      const res = await eventApi.listSessionPubsubObservations(session.id, {
        search: search.trim() || undefined,
        side: sideFilter || undefined,
        envelope_status: statusFilter || undefined,
        truncated: truncatedOnly ? true : undefined,
        page,
        page_size: pageSize,
      });
      setItems(res.items || []);
      setTotal(res.total || 0);
      setCanViewPayload(Boolean(res.can_view_payload));
      setStatsSummary(res.stats_summary || null);
      setSuppressionSummary(res.suppression_summary || []);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '加载盲录观测记录失败');
    } finally {
      setLoading(false);
    }
  }, [session.id, search, sideFilter, statusFilter, truncatedOnly, page, pageSize, toast]);

  useEffect(() => {
    void loadObservations();
  }, [loadObservations]);

  useEffect(() => {
    let active = true;
    eventApi
      .getObservationPromotedTopics()
      .then((res) => {
        if (active) setPromotedTopics(res.topics || []);
      })
      .catch(() => {
        // 忽略初始化失败
      });
    return () => {
      active = false;
    };
  }, []);

  const handleInspectDetail = async (item: PubsubObservationItem) => {
    if (!canViewPayload) {
      toast.error('仅会话所有者或管理员可查看原始观测载荷、Hex 与解码详情（ADR-46 O-1）');
      return;
    }
    setDetailOpen(true);
    setDetailLoading(true);
    setDetailData(null);
    setDetailError('');
    try {
      const dto = await eventApi.getPubsubObservationDetail(item.id, session.id);
      setDetailData(dto);
    } catch (err) {
      setDetailError(err instanceof Error ? err.message : '加载观测记录详情失败');
    } finally {
      setDetailLoading(false);
    }
  };

  const handleTogglePromoted = async (topic: string) => {
    const exists = promotedTopics.includes(topic);
    const next = exists
      ? promotedTopics.filter((t) => t !== topic)
      : [...promotedTopics, topic];
    try {
      const res = await eventApi.updateObservationPromotedTopics(next);
      setPromotedTopics(res.topics || next);
      toast.success(
        exists
          ? `已取消 ${topic} 的「下次不降采样」设置`
          : `已将 ${topic} 加入「下次不降采样」清单（仅下次录制生效，不扩大授权或注入资格）`
      );
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '更新「下次不降采样」配置失败');
    }
  };

  const handleCreateDraft = async (item: PubsubObservationItem) => {
    try {
      const res = await eventApi.createDraftBindingsFromCandidates([
        {
          topic: item.topic,
          side: item.side,
          arch_process_id: item.arch_process_id,
        },
      ]);
      if (res.created && res.created.length > 0) {
        toast.success(
          `已为 ${item.topic} 生成待审核草稿 (DRAFT · ID:${res.created[0].id})。DRAFT 默认未启用且不可注入，需审核启用并重新录制后进入契约事件层。`
        );
      } else if (res.skipped && res.skipped.length > 0) {
        toast.info(`${item.topic}：${res.skipped[0].reason}`);
      }
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '生成绑定草稿失败');
    }
  };

  const renderEnvelopeBadge = (status: string) => {
    if (status === 'OK') return <span className="code-badge code-badge--success">OK</span>;
    if (status === 'EMPTY_RAW') return <span className="code-badge code-badge--neutral">EMPTY_RAW</span>;
    return <span className="code-badge code-badge--danger">DECODE_FAILED</span>;
  };

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: '12px' }} data-testid="pubsub-observation-pane">
      {/* O-1 权限提示 Banner */}
      {!canViewPayload && (
        <div
          data-testid="obs-o1-restricted-banner"
          style={{
            padding: '8px 12px',
            borderRadius: 'var(--radius-sm)',
            border: '1px solid var(--color-border-primary)',
            background: 'var(--color-bg-muted)',
            color: 'var(--color-text-secondary)',
            fontSize: '12px',
          }}
        >
          🔒 共享会话仅展示观测元数据、统计与候选列表；原始载荷、Hex 与解码 JSON 仅限会话所有者或管理员查看（ADR-46 O-1）。观测记录严禁直接用于重放注入。
        </div>
      )}

      {/* 六层统计摘要 */}
      {statsSummary && (
        <div
          data-testid="obs-six-layer-stats"
          style={{
            display: 'grid',
            gridTemplateColumns: 'repeat(auto-fit, minmax(130px, 1fr))',
            gap: '8px',
          }}
        >
          {[
            { label: '采样前命中', value: statsSummary.pre_sample_hits },
            { label: '主动降采样抑制', value: statsSummary.active_suppressed },
            { label: '内核 ringbuf 丢弃', value: statsSummary.kernel_ringbuf_drops },
            { label: 'Agent 缓冲丢弃', value: statsSummary.agent_buffer_drops },
            { label: '主控队列丢弃', value: statsSummary.server_queue_drops },
            { label: '实际落库留样', value: statsSummary.persisted_count },
          ].map((m) => (
            <div
              key={m.label}
              style={{
                padding: '8px 10px',
                borderRadius: 'var(--radius-sm)',
                border: '1px solid var(--color-border-primary)',
                background: 'var(--color-bg-surface)',
              }}
            >
              <div className="code-text-xs code-color-muted">{m.label}</div>
              <div className="code-font-mono" style={{ fontWeight: 600, fontSize: '14px' }}>
                {m.value}
              </div>
            </div>
          ))}
        </div>
      )}

      {suppressionSummary.length > 0 && (
        <details>
          <summary className="code-text-xs code-color-muted" style={{ cursor: 'pointer' }}>
            查看按进程与 Topic 拆分的抑制摘要（共 {suppressionSummary.length} 项）
          </summary>
          <div className="code-table-wrapper" style={{ marginTop: '6px' }}>
            <table className="code-table code-table--compact">
              <thead>
                <tr>
                  <th>PID</th>
                  <th>方向</th>
                  <th>Topic</th>
                  <th>采样前命中</th>
                  <th>主动抑制</th>
                  <th>内核/Agent/主控丢弃</th>
                  <th>实际落库</th>
                </tr>
              </thead>
              <tbody>
                {suppressionSummary.map((s, idx) => (
                  <tr key={`${s.pid}-${s.topic}-${s.side}-${idx}`}>
                    <td className="code-font-mono">{s.pid}</td>
                    <td>{s.side}</td>
                    <td className="code-font-mono">{s.topic}</td>
                    <td className="code-font-mono">{s.pre_sample_hits}</td>
                    <td className="code-font-mono">{s.active_suppressed}</td>
                    <td className="code-font-mono">
                      {`${s.kernel_ringbuf_drops} / ${s.agent_buffer_drops} / ${s.server_queue_drops}`}
                    </td>
                    <td className="code-font-mono">{s.persisted_count}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </details>
      )}

      {/* 检索工具条 */}
      <div style={{ display: 'flex', gap: '8px', flexWrap: 'wrap', alignItems: 'center' }}>
        <input
          type="text"
          className="code-input code-input--sm"
          style={{ minWidth: '200px' }}
          placeholder="搜索 Topic 或进程名..."
          value={search}
          onChange={(e) => {
            setPage(1);
            setSearch(e.target.value);
          }}
        />
        <select
          className="code-select code-select--sm"
          value={sideFilter}
          onChange={(e) => {
            setPage(1);
            setSideFilter(e.target.value);
          }}
        >
          <option value="">全部方向</option>
          <option value="PUB">PUB (主动发布)</option>
          <option value="DELIVER">DELIVER (被动投递)</option>
        </select>
        <select
          className="code-select code-select--sm"
          value={statusFilter}
          onChange={(e) => {
            setPage(1);
            setStatusFilter(e.target.value);
          }}
        >
          <option value="">全部剥壳状态</option>
          <option value="OK">OK</option>
          <option value="EMPTY_RAW">EMPTY_RAW</option>
          <option value="DECODE_FAILED">DECODE_FAILED</option>
        </select>
        <label style={{ display: 'inline-flex', alignItems: 'center', gap: '4px', fontSize: '12px' }}>
          <input
            type="checkbox"
            checked={truncatedOnly}
            onChange={(e) => {
              setPage(1);
              setTruncatedOnly(e.target.checked);
            }}
          />
          仅看截断帧
        </label>
        <button
          type="button"
          className="code-btn code-btn--secondary code-btn--sm"
          onClick={() => void loadObservations()}
        >
          刷新
        </button>
      </div>

      {/* 观测列表表格 */}
      <div className="code-table-wrapper">
        {loading ? (
          <div className="code-empty-pane">正在加载观测记录...</div>
        ) : items.length === 0 ? (
          <div className="code-empty-pane">
            本批次暂无盲录观测记录（开启盲录后仅明选进程的 PUB/DELIVER 会落入观测层）。
          </div>
        ) : (
          <table className="code-table code-table--compact">
            <thead>
              <tr>
                <th>记录标识</th>
                <th>方向</th>
                <th>Topic</th>
                <th>进程 (PID)</th>
                <th>剥壳状态</th>
                <th>载荷长度 (留样)</th>
                <th>采样 / 抑制</th>
                <th>操作</th>
              </tr>
            </thead>
            <tbody>
              {items.map((item) => {
                const isPromoted = promotedTopics.includes(item.topic);
                return (
                  <tr key={String(item.id)} data-testid={`obs-row-${item.id}`}>
                    <td className="code-font-mono">
                      <div>{`ID:${item.id}`}</div>
                      <div className="code-text-xs code-color-muted">{`来源序号 ${item.source_seq}`}</div>
                    </td>
                    <td>
                      <span className={`code-badge ${item.side === 'PUB' ? 'code-badge--primary' : 'code-badge--info'}`}>
                        {item.side}
                      </span>
                    </td>
                    <td className="code-font-mono">{item.topic}</td>
                    <td>
                      <div>{item.process_name || '-'}</div>
                      <div className="code-text-xs code-color-muted">{`PID ${item.pid}`}</div>
                    </td>
                    <td>{renderEnvelopeBadge(item.envelope_status)}</td>
                    <td className="code-font-mono">
                      {`${item.orig_len} B`}
                      {item.truncated && (
                        <div>
                          <span className="code-badge code-badge--warning">TRUNCATED</span>
                        </div>
                      )}
                    </td>
                    <td className="code-font-mono">
                      {`1/${item.sample_rate || 1}`}
                      {item.suppressed_count > 0 && (
                        <div className="code-text-xs code-color-muted">{`抑制 ${item.suppressed_count}`}</div>
                      )}
                    </td>
                    <td>
                      <div style={{ display: 'flex', gap: '4px', flexWrap: 'wrap' }}>
                        <button
                          type="button"
                          className="code-btn code-btn--secondary code-btn--xs"
                          disabled={!canViewPayload}
                          title={canViewPayload ? '查看载荷 Hex 与版本化解码结果' : '仅会话所有者或管理员可读（ADR-46 O-1）'}
                          data-testid={`btn-obs-detail-${item.id}`}
                          onClick={() => void handleInspectDetail(item)}
                        >
                          解码/Hex
                        </button>
                        <button
                          type="button"
                          className={`code-btn code-btn--xs ${isPromoted ? 'code-btn--primary' : 'code-btn--secondary'}`}
                          data-testid={`btn-obs-promote-${item.topic}`}
                          onClick={() => void handleTogglePromoted(item.topic)}
                        >
                          {isPromoted ? '已设不降采样' : '下次不降采样'}
                        </button>
                        <button
                          type="button"
                          className="code-btn code-btn--secondary code-btn--xs"
                          onClick={() => void handleCreateDraft(item)}
                        >
                          生成草稿
                        </button>
                      </div>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        )}
      </div>

      {total > 0 && (
        <Pagination
          page={page}
          totalItems={total}
          pageSize={pageSize}
          onPageChange={setPage}
          onPageSizeChange={(sz) => {
            setPage(1);
            setPageSize(sz);
          }}
        />
      )}

      {/* 单条观测载荷与版本化解码抽屉（O-1 Owner/Admin 专属） */}
      <Drawer
        open={detailOpen}
        onClose={() => setDetailOpen(false)}
        title={detailData ? `观测记录详情 · ID:${detailData.id} (${detailData.topic})` : '观测记录详情'}
        width="min(760px, 90vw)"
        destroyOnClose
        testId="pubsub-observation-detail-drawer"
      >
        {detailLoading ? (
          <div className="code-empty-pane">正在恢复录制会话版本快照并解码...</div>
        ) : detailError ? (
          <div style={{ color: 'var(--color-danger)', padding: '12px' }}>{detailError}</div>
        ) : detailData ? (
          <div style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
            <div style={{ display: 'flex', gap: '8px', flexWrap: 'wrap', alignItems: 'center' }}>
              <span className="code-badge code-badge--neutral">{`ID:${detailData.id}`}</span>
              <span className="code-badge code-badge--info">{detailData.side}</span>
              {renderEnvelopeBadge(detailData.envelope_status)}
              <span className="code-badge code-badge--secondary">{`解码状态: ${detailData.decode_status}`}</span>
              {detailData.truncated && <span className="code-badge code-badge--warning">已截断（禁可信解码）</span>}
            </div>

            <div className="code-text-xs code-color-muted code-font-mono">
              {`Topic: ${detailData.topic} · 净长度: ${detailData.orig_len}B · SHA-256: ${detailData.payload_sha256}`}
              {detailData.trace_id ? ` · TraceID: ${detailData.trace_id} · SpanID: ${detailData.span_id}` : ''}
            </div>

            {detailData.decode_error && (
              <div
                data-testid="obs-detail-decode-error"
                style={{
                  padding: '8px 12px',
                  borderRadius: 'var(--radius-sm)',
                  border: '1px solid var(--color-warning)',
                  background: 'var(--color-bg-muted)',
                  color: 'var(--color-text-primary)',
                  fontSize: '12px',
                }}
              >
                {detailData.decode_error}
              </div>
            )}

            {detailData.decoded_json && (
              <div>
                <h4 style={{ margin: '0 0 6px', fontSize: '13px' }}>
                  {`版本化解码 JSON (${detailData.payload_format || 'PROTOBUF'}${detailData.payload_type ? ` · ${detailData.payload_type}` : ''})`}
                </h4>
                <pre
                  data-testid="obs-detail-decoded-json"
                  style={{
                    margin: 0,
                    padding: '10px',
                    borderRadius: 'var(--radius-sm)',
                    border: '1px solid var(--color-border-primary)',
                    background: 'var(--color-bg-muted)',
                    overflow: 'auto',
                    maxHeight: '280px',
                    fontSize: '12px',
                  }}
                >
                  {JSON.stringify(detailData.decoded_json, null, 2)}
                </pre>
              </div>
            )}

            <div>
              <h4 style={{ margin: '0 0 6px', fontSize: '13px' }}>
                {`原始十六进制载荷 (${detailData.payload_len} B)`}
              </h4>
              <pre
                data-testid="obs-detail-payload-hex"
                style={{
                  margin: 0,
                  padding: '10px',
                  borderRadius: 'var(--radius-sm)',
                  border: '1px solid var(--color-border-primary)',
                  background: 'var(--color-bg-muted)',
                  overflow: 'auto',
                  maxHeight: '240px',
                  fontSize: '12px',
                  wordBreak: 'break-all',
                  whiteSpace: 'pre-wrap',
                }}
              >
                {detailData.payload_hex || '(空载荷)'}
              </pre>
            </div>
          </div>
        ) : null}
      </Drawer>
    </div>
  );
};

export default PubsubObservationPane;

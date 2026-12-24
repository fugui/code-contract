import React, { useCallback, useEffect, useState } from 'react';
import * as eventApi from '../../api/contract_event';
import type { CrossSideCorrelationReport, CrossSideEventItem } from '../../types';
import { useToast } from '../../utils/toast';

export interface CrossSideCorrelationPaneProps {
  sessionId: string;
  initialReport?: CrossSideCorrelationReport | null;
}

const CONFIDENCE_LABELS: Record<string, { text: string; badgeClass: string }> = {
  EXACT_QUAD: { text: '四元组精确关联', badgeClass: 'code-badge--success' },
  WEAK_CANDIDATE: { text: '弱候选关联', badgeClass: 'code-badge--warning' },
  PUB_ONLY: { text: '仅发布侧 (PUB)', badgeClass: 'code-badge--info' },
  DELIVER_ONLY: { text: '仅投递侧 (DELIVER)', badgeClass: 'code-badge--neutral' },
};

const WEAK_REASON_LABELS: Record<string, string> = {
  MULTI_PUB_SAME_KEY: '同键多解·弱候选',
  MISSING_TRACE_OR_SPAN: '缺 trace 或 span',
  TRUNCATED_PAYLOAD: '载荷截断',
  DECODE_FAILED: '剥壳失败',
};

function renderEventItemRow(item: CrossSideEventItem) {
  const isContract = item.source_layer === 'CONTRACT';
  return (
    <div
      key={`${item.source_layer}:${item.record_id}`}
      style={{
        display: 'flex',
        flexWrap: 'wrap',
        alignItems: 'center',
        gap: '8px',
        padding: '4px 8px',
        borderRadius: '4px',
        background: 'var(--color-bg-surface)',
        border: '1px solid var(--color-border)',
        fontSize: '12px',
      }}
    >
      <span className={`code-badge ${isContract ? 'code-badge--success' : 'code-badge--neutral'}`}>
        {isContract ? '契约层' : '观测层·只读'}
      </span>
      <span className="code-font-mono">{`ID:${item.record_id}`}</span>
      <span className="code-font-mono">{`序号 ${item.source_seq}`}</span>
      <span>{item.process_name || `PID:${item.pid ?? 0}`}</span>
      {item.truncated && <span className="code-badge code-badge--warning">截断</span>}
    </div>
  );
}

export const CrossSideCorrelationPane: React.FC<CrossSideCorrelationPaneProps> = ({
  sessionId,
  initialReport = null,
}) => {
  const toast = useToast();
  const [report, setReport] = useState<CrossSideCorrelationReport | null>(initialReport);
  const [loading, setLoading] = useState(false);
  const [topicFilter, setTopicFilter] = useState('');
  const [confidenceFilter, setConfidenceFilter] = useState('');

  const loadCorrelations = useCallback(async () => {
    setLoading(true);
    try {
      const res = await eventApi.getSessionEventCrossSideCorrelations(sessionId, {
        topic: topicFilter.trim() || undefined,
        confidence: confidenceFilter || undefined,
      });
      setReport(res);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '加载跨侧候选关联失败');
    } finally {
      setLoading(false);
    }
  }, [sessionId, topicFilter, confidenceFilter, toast]);

  useEffect(() => {
    void loadCorrelations();
  }, [loadCorrelations]);

  const summary = report?.summary;
  const groups = report?.groups ?? [];

  return (
    <div data-testid="cross-side-correlation-pane" style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
      <div
        className="code-alert-banner code-alert-banner--info"
        data-testid="cross-side-no-merge-notice"
        style={{ fontSize: '12px', lineHeight: 1.5 }}
      >
        四元组 (topic, trace_id, span_id, payload_sha256) 仅作跨侧一对多候选关联，保留全部原始 PUB 与 DELIVER 记录，不强制合并；观测记录不可直接用于重放注入。
      </div>

      {summary && (
        <div
          style={{
            display: 'grid',
            gridTemplateColumns: 'repeat(5, minmax(0, 1fr))',
            gap: '8px',
          }}
        >
          <div style={{ padding: '8px 10px', border: '1px solid var(--color-border)', borderRadius: '6px' }}>
            <div style={{ fontSize: '12px', color: 'var(--color-text-secondary)' }}>PUB 总数</div>
            <div className="code-font-mono" style={{ fontSize: '18px', fontWeight: 600 }}>{summary.total_pub_count}</div>
          </div>
          <div style={{ padding: '8px 10px', border: '1px solid var(--color-border)', borderRadius: '6px' }}>
            <div style={{ fontSize: '12px', color: 'var(--color-text-secondary)' }}>DELIVER 总数</div>
            <div className="code-font-mono" style={{ fontSize: '18px', fontWeight: 600 }}>{summary.total_deliver_count}</div>
          </div>
          <div style={{ padding: '8px 10px', border: '1px solid var(--color-border)', borderRadius: '6px' }}>
            <div style={{ fontSize: '12px', color: 'var(--color-text-secondary)' }}>四元组精确关联</div>
            <div className="code-font-mono" style={{ fontSize: '18px', fontWeight: 600 }}>{summary.exact_group_count}</div>
          </div>
          <div style={{ padding: '8px 10px', border: '1px solid var(--color-border)', borderRadius: '6px' }}>
            <div style={{ fontSize: '12px', color: 'var(--color-text-secondary)' }}>弱候选 / 多解</div>
            <div className="code-font-mono" style={{ fontSize: '18px', fontWeight: 600 }}>{summary.weak_group_count}</div>
          </div>
          <div style={{ padding: '8px 10px', border: '1px solid var(--color-border)', borderRadius: '6px' }}>
            <div style={{ fontSize: '12px', color: 'var(--color-text-secondary)' }}>仅单侧</div>
            <div className="code-font-mono" style={{ fontSize: '18px', fontWeight: 600 }}>
              {summary.pub_only_count + summary.deliver_only_count}
            </div>
          </div>
        </div>
      )}

      <div style={{ display: 'flex', gap: '8px', alignItems: 'center', flexWrap: 'wrap' }}>
        <input
          type="text"
          className="code-input"
          placeholder="按 topic 精确筛选"
          value={topicFilter}
          onChange={(e) => setTopicFilter(e.target.value)}
          data-testid="cross-side-topic-filter"
          style={{ width: '240px' }}
        />
        <select
          className="code-select"
          value={confidenceFilter}
          onChange={(e) => setConfidenceFilter(e.target.value)}
          data-testid="cross-side-confidence-filter"
        >
          <option value="">全部关联等级</option>
          <option value="EXACT_QUAD">四元组精确关联</option>
          <option value="WEAK_CANDIDATE">弱候选 / 同键多解</option>
          <option value="PUB_ONLY">仅发布侧 (PUB)</option>
          <option value="DELIVER_ONLY">仅投递侧 (DELIVER)</option>
        </select>
        <button
          type="button"
          className="code-btn code-btn--secondary code-btn--sm"
          onClick={() => void loadCorrelations()}
          disabled={loading}
        >
          {loading ? '刷新中...' : '刷新'}
        </button>
      </div>

      {groups.length === 0 ? (
        <div style={{ padding: '24px', textAlign: 'center', color: 'var(--color-text-secondary)', fontSize: '13px' }}>
          {loading ? '正在构建跨侧候选关联...' : '暂无符合条件的跨侧事件记录'}
        </div>
      ) : (
        <div style={{ display: 'flex', flexDirection: 'column', gap: '10px' }}>
          {groups.map((grp) => {
            const conf = CONFIDENCE_LABELS[grp.confidence] ?? {
              text: grp.confidence,
              badgeClass: 'code-badge--neutral',
            };
            const weakText = grp.weak_reason ? WEAK_REASON_LABELS[grp.weak_reason] ?? grp.weak_reason : '';
            return (
              <div
                key={grp.group_key}
                data-testid="cross-side-group-card"
                style={{
                  border: '1px solid var(--color-border)',
                  borderRadius: '6px',
                  padding: '10px 12px',
                  display: 'flex',
                  flexDirection: 'column',
                  gap: '8px',
                }}
              >
                <div style={{ display: 'flex', flexWrap: 'wrap', gap: '8px', alignItems: 'center' }}>
                  <strong className="code-font-mono">{grp.topic}</strong>
                  <span className={`code-badge ${conf.badgeClass}`}>{conf.text}</span>
                  {weakText && <span className="code-badge code-badge--warning">{weakText}</span>}
                  {grp.trace_id && (
                    <span className="code-font-mono" style={{ fontSize: '11px', color: 'var(--color-text-secondary)' }}>
                      {`trace=${grp.trace_id}`}
                    </span>
                  )}
                  {grp.span_id && (
                    <span className="code-font-mono" style={{ fontSize: '11px', color: 'var(--color-text-secondary)' }}>
                      {`span=${grp.span_id}`}
                    </span>
                  )}
                  {grp.payload_sha256 && (
                    <span className="code-font-mono" style={{ fontSize: '11px', color: 'var(--color-text-secondary)' }}>
                      {`sha=${grp.payload_sha256.slice(0, 12)}…`}
                    </span>
                  )}
                </div>

                <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: '10px' }}>
                  <div style={{ display: 'flex', flexDirection: 'column', gap: '4px' }}>
                    <div style={{ fontSize: '12px', fontWeight: 600 }}>{`PUB 发布侧 (${grp.pubs.length})`}</div>
                    {grp.pubs.length === 0 ? (
                      <div style={{ fontSize: '12px', color: 'var(--color-text-secondary)' }}>无对应 PUB 记录</div>
                    ) : (
                      grp.pubs.map(renderEventItemRow)
                    )}
                  </div>
                  <div style={{ display: 'flex', flexDirection: 'column', gap: '4px' }}>
                    <div style={{ fontSize: '12px', fontWeight: 600 }}>{`DELIVER 投递侧 (${grp.delivers.length})`}</div>
                    {grp.delivers.length === 0 ? (
                      <div style={{ fontSize: '12px', color: 'var(--color-text-secondary)' }}>无对应 DELIVER 记录</div>
                    ) : (
                      grp.delivers.map(renderEventItemRow)
                    )}
                  </div>
                </div>
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
};

export default CrossSideCorrelationPane;

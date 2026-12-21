import React from 'react';
import { formatEventAnchorPair, type RecordSeqLookup } from '../../../utils/displayId';
import type { EventTraceEntry } from '../../../types';

export interface EventTraceTimelineProps {
  traces?: EventTraceEntry[] | null;
  recordSeqMap?: RecordSeqLookup;
}

const STATUS_META: Record<string, { label: string; badgeClass: string }> = {
  consumed: { label: 'consumed (已消费确认)', badgeClass: 'code-badge code-badge--success' },
  injected: { label: 'injected (已注入 broker)', badgeClass: 'code-badge code-badge--info' },
  injected_not_consumed: {
    label: 'injected_not_consumed (注入后未消费)',
    badgeClass: 'code-badge code-badge--warning',
  },
  inject_disabled: { label: 'inject_disabled (未开启注入)', badgeClass: 'code-badge code-badge--neutral' },
  inject_failed: { label: 'inject_failed (注入失败)', badgeClass: 'code-badge code-badge--danger' },
};

export const EventTraceTimeline: React.FC<EventTraceTimelineProps> = ({ traces, recordSeqMap }) => {
  if (!traces || traces.length === 0) {
    return null;
  }

  return (
    <div className="code-anatomy-card" data-testid="event-trace-timeline">
      <div className="code-anatomy-card__header">
        <span className="code-anatomy-card__title">
          契约事件注入与消费确认轨迹 ({traces.length} 条)
        </span>
      </div>
      <div className="code-anatomy-card__body" style={{ display: 'flex', flexDirection: 'column', gap: '8px' }}>
        {traces.map((tr, idx) => {
          const meta = STATUS_META[tr.status] || {
            label: tr.status,
            badgeClass: 'code-badge code-badge--neutral',
          };
          const startedAt = tr.first_send_at_ns ?? tr.injected_at_ns;
          const latencyMs =
            startedAt && tr.consumed_at_ns && tr.consumed_at_ns >= startedAt
              ? ((tr.consumed_at_ns - startedAt) / 1_000_000).toFixed(2)
              : null;
          return (
            <div
              key={`${tr.topic}-${tr.record_id}-${idx}`}
              style={{
                border: '1px solid var(--color-border-primary)',
                borderRadius: '6px',
                padding: '8px 10px',
                fontSize: '12px',
                display: 'flex',
                flexDirection: 'column',
                gap: '4px',
              }}
            >
              <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: '8px' }}>
                <div style={{ display: 'flex', alignItems: 'center', gap: '8px', flexWrap: 'wrap' }}>
                  <strong className="code-font-mono">{tr.topic}</strong>
                  <span className={meta.badgeClass}>{meta.label}</span>
                  <span className="code-text-xs code-color-muted">
                    {formatEventAnchorPair(tr.precondition_item_id, tr.record_id, recordSeqMap)}
                  </span>
                </div>
                <div className="code-text-xs code-color-muted">
                  {`尝试 ${tr.attempts} 次`}
                  {latencyMs !== null ? ` · 消费耗时 ${latencyMs} ms` : ''}
                </div>
              </div>

              <div style={{ display: 'flex', flexWrap: 'wrap', gap: '12px', color: 'var(--color-text-secondary)' }}>
                {(tr.recorded_trace_id !== undefined || tr.replay_trace_id !== undefined) && (
                  <span className="code-font-mono">
                    {`trace_id: ${tr.recorded_trace_id ?? '-'} → ${tr.replay_trace_id ?? '-'}`}
                  </span>
                )}
                {(tr.original_action_id != null || tr.injected_action_id != null) && (
                  <span className="code-font-mono">
                    {`${tr.correlation_field || 'actionId'}: ${tr.original_action_id ?? '-'} → ${tr.injected_action_id ?? '-'}`}
                  </span>
                )}
                {tr.plan_idempotency_key && (
                  <span className="code-font-mono">计划 {tr.plan_idempotency_key} · 尝试 {tr.idempotency_key}</span>
                )}
                {tr.consumer_operation && (
                  <span className="code-font-mono">
                    {`消费确认: ${tr.consumer_operation}${tr.consumer_tier ? ` (${tr.consumer_tier})` : ''}`}
                  </span>
                )}
                {tr.payload_sha256 && (
                  <span className="code-font-mono">{`sha256:${tr.payload_sha256.slice(0, 12)}`}</span>
                )}
              </div>

              {tr.error_message && (
                <div className="code-color-danger" style={{ fontSize: '12px' }}>
                  {tr.error_message}
                </div>
              )}
            </div>
          );
        })}
      </div>
    </div>
  );
};

export default EventTraceTimeline;

import React from 'react';
import {
  candidateToDialAddr,
  type AmbiguousTargetErrorPayload,
  type DialTargetCandidate,
} from '../types';

export interface AmbiguousTargetCandidatePickerProps {
  payload: AmbiguousTargetErrorPayload | null;
  submitting?: boolean;
  onPickCandidate: (candidate: DialTargetCandidate, dialAddr: string) => void;
  onDismiss?: () => void;
  testIdPrefix?: string;
}

export const AmbiguousTargetCandidatePicker: React.FC<AmbiguousTargetCandidatePickerProps> = ({
  payload,
  submitting = false,
  onPickCandidate,
  onDismiss,
  testIdPrefix = 'ambiguous-target-picker',
}) => {
  if (!payload || !Array.isArray(payload.candidates) || payload.candidates.length === 0) {
    return null;
  }

  return (
    <div
      data-testid={testIdPrefix}
      style={{
        padding: '10px 12px',
        backgroundColor: 'var(--color-warning-bg)',
        border: '1px solid var(--color-warning)',
        borderRadius: '6px',
        marginTop: '10px',
      }}
    >
      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: '8px' }}>
        <div style={{ fontSize: '12px', fontWeight: 600, color: 'var(--color-warning)' }}>
          ⚠️ 多实例歧义拦截 (409 AMBIGUOUS_TARGET)：{payload.error}
        </div>
        {onDismiss && (
          <button
            type="button"
            className="code-btn-text code-text-xs"
            onClick={onDismiss}
            data-testid={`${testIdPrefix}-dismiss`}
          >
            关闭
          </button>
        )}
      </div>

      <div style={{ fontSize: '11px', color: 'var(--color-text-secondary)', marginTop: '4px', marginBottom: '8px' }}>
        检测到多个同名候选实例，请选择精确拨号地址一键指定并立即重试：
      </div>

      <div style={{ display: 'flex', flexDirection: 'column', gap: '6px' }}>
        {payload.candidates.map((cand, idx) => {
          const dialAddr = candidateToDialAddr(cand);
          return (
            <div
              key={`${cand.service_name}-${cand.pid}-${dialAddr}-${idx}`}
              data-testid={`${testIdPrefix}-item-${idx}`}
              style={{
                display: 'flex',
                justifyContent: 'space-between',
                alignItems: 'center',
                gap: '8px',
                padding: '6px 8px',
                borderRadius: '4px',
                backgroundColor: 'var(--color-bg-primary)',
                border: '1px solid var(--color-border)',
                fontSize: '12px',
              }}
            >
              <div style={{ display: 'flex', flexDirection: 'column', gap: '2px', minWidth: 0 }}>
                <div style={{ display: 'flex', alignItems: 'center', gap: '6px', flexWrap: 'wrap' }}>
                  <code className="code-font-mono" style={{ fontWeight: 600 }}>
                    {cand.service_name}
                  </code>
                  {cand.transport && (
                    <span className="code-badge code-badge--neutral">{cand.transport}</span>
                  )}
                  {cand.pid > 0 && (
                    <span className="code-badge code-badge--info">PID:{cand.pid}</span>
                  )}
                  {cand.proc_name && (
                    <span style={{ color: 'var(--color-text-secondary)' }}>{cand.proc_name}</span>
                  )}
                </div>
                <div style={{ display: 'flex', alignItems: 'center', gap: '8px', flexWrap: 'wrap', color: 'var(--color-text-secondary)', fontSize: '11px' }}>
                  <span>
                    拨号地址: <code className="code-font-mono">{dialAddr || cand.raw_addr || cand.addr || '-'}</code>
                  </span>
                  {cand.work_dir && (
                    <span>
                      目录: <code className="code-font-mono">{cand.work_dir}</code>
                    </span>
                  )}
                </div>
              </div>

              <button
                type="button"
                className="code-btn code-btn--primary code-btn--xs"
                data-testid={`btn-pick-candidate-${idx}`}
                disabled={submitting || !dialAddr}
                onClick={() => onPickCandidate(cand, dialAddr)}
              >
                {submitting ? '重试中...' : '一键指定并重试'}
              </button>
            </div>
          );
        })}
      </div>
    </div>
  );
};

export default AmbiguousTargetCandidatePicker;

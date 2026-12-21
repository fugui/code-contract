import React from 'react';
import { Drawer } from '@code/common';
import { formatRecordRef } from '../../utils/displayId';
import type { ContractEventAnatomyDTO, RelatedEventRpcDTO } from '../../types';

export interface EventAnatomyContentProps {
  data: ContractEventAnatomyDTO;
  onFilterTrace?: (traceId: string) => void;
  onInspectRpcRecord?: (recordId: string) => void;
}

export const EventAnatomyContent: React.FC<EventAnatomyContentProps> = ({
  data,
  onFilterTrace,
  onInspectRpcRecord,
}) => {
  const corrPairs = Object.entries(data.correlation?.raw_map || {});

  const renderRelationLabel = (rel: RelatedEventRpcDTO['relation']) => {
    switch (rel) {
      case 'TRACE_MATCH':
        return '同 Trace 链路';
      case 'CORRELATION_PRODUCER':
        return '关联键产出方 (Producer)';
      case 'CORRELATION_CONSUMER':
        return '关联键消费方 (Consumer)';
      case 'ENTRY_OPERATION':
        return '绑定的有状态入口';
      default:
        return rel;
    }
  };

  return (
    <div className="code-anatomy-content" data-testid="event-anatomy-content">
      {/* 顶部事件总览 */}
      <div className="code-anatomy-card" data-testid="event-anatomy-summary">
        <div
          className="code-anatomy-card__header"
          style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: '8px', flexWrap: 'wrap' }}
        >
          <div style={{ display: 'flex', alignItems: 'center', gap: '8px', flexWrap: 'wrap' }}>
            <strong className="code-font-mono" style={{ fontSize: '14px' }}>
              {`⚡ ${data.topic}`}
            </strong>
            <span className="code-badge code-badge--info">{data.side}</span>
            <span
              className={`code-badge ${data.attributed ? 'code-badge--success' : 'code-badge--warning'}`}
              data-testid="event-attribution-badge"
            >
              {data.attribution_label || (data.attributed ? '契约事件' : '未归因事件')}
            </span>
            {data.stateful && <span className="code-badge code-badge--neutral">stateful</span>}
          </div>
          <div className="code-text-xs code-color-muted code-font-mono">
            {`${data.payload_length} B · ${data.payload_schema || 'RAW_BYTES'}`}
          </div>
        </div>
        <div
          className="code-anatomy-card__body"
          style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(180px, 1fr))', gap: '8px', fontSize: '12px' }}
        >
          <div>
            <span className="code-color-muted">发布进程: </span>
            <span className="code-font-mono">{data.process_name || '-'}</span>
            {data.pid > 0 && <span className="code-color-muted">{` (PID ${data.pid})`}</span>}
          </div>
          <div>
            <span className="code-color-muted">租户 UID: </span>
            <span className="code-font-mono">{data.uid}</span>
          </div>
          <div>
            <span className="code-color-muted">发生时间: </span>
            <span className="code-font-mono">{new Date(data.occurred_at).toLocaleString()}</span>
          </div>
          <div>
            <span className="code-color-muted">SHA-256: </span>
            <span className="code-font-mono" title={data.payload_sha256}>
              {data.payload_sha256 ? data.payload_sha256.slice(0, 16) : '-'}
            </span>
          </div>
          {data.entry_operation && (
            <div>
              <span className="code-color-muted">关联入口: </span>
              <span className="code-font-mono">{data.entry_operation}</span>
            </div>
          )}
        </div>
      </div>

      {/* DataWithTrace 与关联键 */}
      <div
        style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(260px, 1fr))', gap: '12px', marginTop: '12px' }}
      >
        <div className="code-anatomy-card" data-testid="event-data-with-trace">
          <div className="code-anatomy-card__header">
            <span className="code-anatomy-card__title">SWP DataWithTrace 追踪外壳</span>
          </div>
          <div className="code-anatomy-card__body" style={{ fontSize: '12px', display: 'flex', flexDirection: 'column', gap: '6px' }}>
            <div>
              <span className="code-color-muted">trace_id: </span>
              {data.data_with_trace?.trace_id ? (
                onFilterTrace ? (
                  <button
                    type="button"
                    className="code-btn code-btn--link code-btn--xs code-font-mono"
                    onClick={() => onFilterTrace(data.data_with_trace.trace_id)}
                  >
                    {data.data_with_trace.trace_id}
                  </button>
                ) : (
                  <code className="code-font-mono">{data.data_with_trace.trace_id}</code>
                )
              ) : (
                '-'
              )}
            </div>
            <div>
              <span className="code-color-muted">span_id: </span>
              <code className="code-font-mono">{data.data_with_trace?.span_id || '-'}</code>
            </div>
            <div>
              <span className="code-color-muted">father_span_id: </span>
              <code className="code-font-mono">{data.data_with_trace?.father_span_id || '-'}</code>
            </div>
          </div>
        </div>

        <div className="code-anatomy-card" data-testid="event-correlation-card">
          <div className="code-anatomy-card__header">
            <span className="code-anatomy-card__title">事件关联键 (Correlation)</span>
          </div>
          <div className="code-anatomy-card__body" style={{ fontSize: '12px', display: 'flex', flexDirection: 'column', gap: '6px' }}>
            <div>
              <span className="code-color-muted">关联字段 / 偏移: </span>
              <code className="code-font-mono">
                {`${data.correlation?.field || 'actionId'} @ offset +${data.correlation?.offset ?? 0}`}
              </code>
            </div>
            <div>
              <span className="code-color-muted">提取值: </span>
              <strong className="code-font-mono">
                {data.correlation?.value !== undefined && data.correlation?.value !== null
                  ? String(data.correlation.value)
                  : '-'}
              </strong>
            </div>
            {corrPairs.length > 0 && (
              <div style={{ display: 'flex', gap: '6px', flexWrap: 'wrap' }}>
                {corrPairs.map(([k, v]) => (
                  <span key={k} className="code-badge code-badge--info code-font-mono">
                    {`${k}=${String(v)}`}
                  </span>
                ))}
              </div>
            )}
          </div>
        </div>
      </div>

      {/* 结构化字段切分与 JSON */}
      <div className="code-anatomy-card" style={{ marginTop: '12px' }} data-testid="event-field-segments">
        <div className="code-anatomy-card__header">
          <span className="code-anatomy-card__title">
            载荷结构拆解 ({data.field_segments?.length || 0} 段)
          </span>
        </div>
        <div className="code-anatomy-card__body">
          {data.field_segments && data.field_segments.length > 0 ? (
            <table className="code-table" style={{ fontSize: '12px' }}>
              <thead>
                <tr>
                  <th>偏移区间</th>
                  <th>字段名</th>
                  <th>类型</th>
                  <th>解析值</th>
                  <th>Raw Hex</th>
                </tr>
              </thead>
              <tbody>
                {data.field_segments.map((seg) => (
                  <tr
                    key={`${seg.offset_start}-${seg.field_name}`}
                    style={
                      seg.is_correlation
                        ? { backgroundColor: 'rgba(139, 92, 246, 0.1)' }
                        : undefined
                    }
                  >
                    <td className="code-font-mono">
                      {`+${seg.offset_start}..+${seg.offset_start + seg.byte_length} (${seg.byte_length}B)`}
                    </td>
                    <td className="code-font-mono">
                      <strong>{seg.field_name}</strong>
                      {seg.is_correlation && (
                        <span className="code-badge code-badge--info" style={{ marginLeft: '6px' }}>
                          关联键
                        </span>
                      )}
                    </td>
                    <td className="code-font-mono">{seg.type_name}</td>
                    <td className="code-font-mono">{seg.display_value}</td>
                    <td className="code-font-mono">{seg.raw_hex}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          ) : (
            <div className="code-text-xs code-color-muted">无结构化字段分段</div>
          )}

          {data.decoded_json && Object.keys(data.decoded_json).length > 0 && (
            <pre
              className="code-font-mono"
              style={{
                marginTop: '10px',
                padding: '8px 10px',
                borderRadius: '6px',
                background: 'var(--color-bg-secondary)',
                fontSize: '12px',
                overflowX: 'auto',
              }}
            >
              {JSON.stringify(data.decoded_json, null, 2)}
            </pre>
          )}
        </div>
      </div>

      {/* 16B 对齐 Raw Hex 对照 */}
      <div className="code-anatomy-card" style={{ marginTop: '12px' }} data-testid="event-raw-hex">
        <div className="code-anatomy-card__header">
          <span className="code-anatomy-card__title">原始载荷 16B Hex / ASCII 对照 (紫色高亮关联键字节)</span>
        </div>
        <div className="code-anatomy-card__body">
          {data.raw_hex_lines && data.raw_hex_lines.length > 0 ? (
            <div
              className="code-font-mono"
              style={{
                display: 'flex',
                flexDirection: 'column',
                gap: '4px',
                padding: '8px 10px',
                borderRadius: '6px',
                background: 'var(--color-bg-secondary)',
                fontSize: '12px',
                overflowX: 'auto',
              }}
            >
              {data.raw_hex_lines.map((line) => {
                const bytes = line.hex_cols ? line.hex_cols.split(' ') : [];
                return (
                  <div key={line.offset_hex} style={{ display: 'flex', gap: '12px', whiteSpace: 'pre' }}>
                    <span className="code-color-muted">{line.offset_hex}</span>
                    <span>
                      {bytes.map((b, i) => {
                        const highlighted =
                          line.highlight_start >= 0 &&
                          i >= line.highlight_start &&
                          i < line.highlight_end;
                        return (
                          <span
                            key={i}
                            style={{
                              marginRight: '4px',
                              padding: highlighted ? '0 2px' : undefined,
                              borderRadius: highlighted ? '3px' : undefined,
                              backgroundColor: highlighted ? 'rgba(139, 92, 246, 0.25)' : undefined,
                              fontWeight: highlighted ? 700 : undefined,
                            }}
                          >
                            {b}
                          </span>
                        );
                      })}
                    </span>
                    <span className="code-color-muted">{line.ascii_cols}</span>
                  </div>
                );
              })}
            </div>
          ) : (
            <div className="code-text-xs code-color-muted">无原始字节载荷</div>
          )}
        </div>
      </div>

      {/* 关联因果 RPC */}
      {data.related_rpcs && data.related_rpcs.length > 0 && (
        <div className="code-anatomy-card" style={{ marginTop: '12px' }} data-testid="event-related-rpcs">
          <div className="code-anatomy-card__header">
            <span className="code-anatomy-card__title">
              同批次关联 RPC 调用 ({data.related_rpcs.length} 条)
            </span>
          </div>
          <div className="code-anatomy-card__body" style={{ display: 'flex', flexDirection: 'column', gap: '6px' }}>
            {data.related_rpcs.map((rpc) => (
              <div
                key={`${rpc.record_id}-${rpc.relation}`}
                style={{
                  display: 'flex',
                  justifyContent: 'space-between',
                  alignItems: 'center',
                  gap: '8px',
                  fontSize: '12px',
                  padding: '6px 8px',
                  border: '1px solid var(--color-border-primary)',
                  borderRadius: '6px',
                }}
              >
                <div style={{ display: 'flex', alignItems: 'center', gap: '8px', flexWrap: 'wrap' }}>
                  <span className="code-badge code-badge--neutral">{rpc.direction}</span>
                  <strong className="code-font-mono">{`${rpc.service_name}.${rpc.operation}`}</strong>
                  <span
                    className="code-text-xs code-color-muted code-font-mono"
                    title={`记录 ID: ${rpc.record_id}${rpc.seq_no > 0 ? ` · 捕获序号 #${rpc.seq_no}` : ''}`}
                  >
                    {formatRecordRef(rpc.seq_no, rpc.record_id)}
                  </span>
                  <span className="code-badge code-badge--info">{renderRelationLabel(rpc.relation)}</span>
                </div>
                {onInspectRpcRecord && (
                  <button
                    type="button"
                    className="code-btn code-btn--secondary code-btn--xs"
                    onClick={() => onInspectRpcRecord(rpc.record_id)}
                  >
                    查看 RPC 解剖
                  </button>
                )}
              </div>
            ))}
          </div>
        </div>
      )}
    </div>
  );
};

export interface EventAnatomyDrawerProps {
  open: boolean;
  onClose: () => void;
  data: ContractEventAnatomyDTO | null;
  loading?: boolean;
  onFilterTrace?: (traceId: string) => void;
  onInspectRpcRecord?: (recordId: string) => void;
}

export const EventAnatomyDrawer: React.FC<EventAnatomyDrawerProps> = ({
  open,
  onClose,
  data,
  loading = false,
  onFilterTrace,
  onInspectRpcRecord,
}) => {
  return (
    <Drawer
      open={open}
      onClose={onClose}
      title={data ? `契约事件报文解剖 · ${data.topic}` : '契约事件报文解剖'}
      width="min(920px, 92vw)"
      destroyOnClose
      testId="event-anatomy-drawer"
    >
      {loading && <div className="code-p-lg code-text-center">正在加载契约事件报文解剖...</div>}
      {!loading && !data && (
        <div className="code-p-lg code-text-center code-color-muted">暂无契约事件解剖数据</div>
      )}
      {!loading && data && (
        <EventAnatomyContent
          data={data}
          onFilterTrace={onFilterTrace}
          onInspectRpcRecord={onInspectRpcRecord}
        />
      )}
    </Drawer>
  );
};

export default EventAnatomyDrawer;

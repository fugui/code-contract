import React from 'react';

export interface RpcFilterValues {
  direction?: 'INGRESS' | 'EGRESS';
  exchange_type?: string;
  service_name?: string;
  operation?: string;
  sno?: string;
  trace_id?: string;
  keyword?: string;
  is_replayable?: boolean;
  has_error?: boolean;
}

export interface LiveRpcFilterFormProps {
  filters: RpcFilterValues;
  onChange: (updates: Partial<RpcFilterValues>) => void;
  onReset: () => void;
}

export const LiveRpcFilterForm: React.FC<LiveRpcFilterFormProps> = ({
  filters,
  onChange,
  onReset,
}) => {
  return (
    <div className="code-rpc-filter-bar" data-testid="live-rpc-filter-form">
      <div className="code-filter-inputs">
        <input
          type="text"
          className="code-input code-input--sm"
          placeholder="服务名"
          value={filters.service_name || ''}
          onChange={(e) => onChange({ service_name: e.target.value || undefined })}
        />

        <input
          type="text"
          className="code-input code-input--sm"
          placeholder="方法名"
          value={filters.operation || ''}
          onChange={(e) => onChange({ operation: e.target.value || undefined })}
        />

        <input
          type="text"
          className="code-input code-input--sm"
          placeholder="TraceID 串联..."
          value={filters.trace_id || ''}
          onChange={(e) => onChange({ trace_id: e.target.value || undefined })}
        />

        <label className="code-checkbox-chip code-checkbox-chip--compact" data-testid="filter-has-error">
          <input
            type="checkbox"
            checked={Boolean(filters.has_error)}
            onChange={(e) => onChange({ has_error: e.target.checked ? true : undefined })}
          />
          <span className="code-color-danger">仅看异常报文</span>
        </label>

        <button
          type="button"
          className="code-btn code-btn--secondary code-btn--xs"
          onClick={onReset}
        >
          重置
        </button>
      </div>
      <details className="cc-more">
        <summary>更多筛选{(filters.direction || filters.exchange_type || filters.sno || filters.keyword || filters.is_replayable) && ' · 已生效'}</summary>
        <div className="code-filter-inputs">
          <select
            className="code-select code-select--compact"
            value={filters.direction || ''}
            onChange={(e) =>
              onChange({
                direction: (e.target.value as 'INGRESS' | 'EGRESS') || undefined,
              })
            }
          >
            <option value="">全部方向 (DIR)</option>
            <option value="INGRESS">INGRESS (入站请求)</option>
            <option value="EGRESS">EGRESS (出站调用)</option>
          </select>

          <select
            className="code-select code-select--compact"
            value={filters.exchange_type || ''}
            onChange={(e) => onChange({ exchange_type: e.target.value || undefined })}
          >
            <option value="">全部模式 (Exchange)</option>
            <option value="UNARY">UNARY (标准往返)</option>
            <option value="STREAM_RSP">STREAM_RSP (多分片流式)</option>
            <option value="ONEWAY">ONEWAY (单向请求)</option>
            <option value="REQ_ONLY">REQ_ONLY (孤立请求)</option>
            <option value="RSP_ORPHAN">RSP_ORPHAN (无头应答)</option>
            <option value="MNG">MNG (连接管理/鉴权)</option>
          </select>

          <input
            type="text"
            className="code-input code-input--sm"
            placeholder="流水号 (sno)..."
            value={filters.sno || ''}
            onChange={(e) => onChange({ sno: e.target.value || undefined })}
          />

          <input
            type="text"
            className="code-input code-input--sm"
            placeholder="载荷关键字检索..."
            value={filters.keyword || ''}
            onChange={(e) => onChange({ keyword: e.target.value || undefined })}
          />

          <label className="code-checkbox-chip code-checkbox-chip--compact">
            <input
              type="checkbox"
              checked={Boolean(filters.is_replayable)}
              onChange={(e) => onChange({ is_replayable: e.target.checked ? true : undefined })}
            />
            <span>仅可重放</span>
          </label>
        </div>
      </details>
    </div>
  );
};

export default LiveRpcFilterForm;

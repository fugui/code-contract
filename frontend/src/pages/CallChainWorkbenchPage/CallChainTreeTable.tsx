import React, { useState, useEffect } from 'react';
import type {
  CallChainEventNodeDTO,
  CallChainGroupDTO,
  CallChainNodeDTO,
  RpcRecordSummary,
} from '../../types';
import { InlineWaterfallBar } from './InlineWaterfallBar';
import { resolveTopologyEndpoints } from './topologyUtils';
import { formatMngRecordLabels } from '../../components/PacketAnatomyDrawer/mngFormatters';
import {
  formatEventWindowBadge,
  formatRelativeOffsetUs,
  formatTimeWithMs,
  resolveEventRelativeOffsetUs,
} from './eventTimingUtils';

interface CallChainTreeTableProps {
  groups: CallChainGroupDTO[];
  loading?: boolean;
  onSelectRecordForAnatomy: (record: RpcRecordSummary) => void;
  onOpenSequenceDrawer: (rootRecordId: string) => void;
  onSinglePacketReplay?: (record: RpcRecordSummary) => void;
  onCurateRecord?: (record: RpcRecordSummary, relatedIds: number[]) => void;
  onInspectEvent?: (event: CallChainEventNodeDTO) => void;
  forceExpandAll?: boolean;
  isAdmin?: boolean;
  onMuteServiceInView?: (serviceName: string) => void;
  onAddGlobalNoiseRule?: (serviceName: string) => void;
}

export const CallChainTreeTable: React.FC<CallChainTreeTableProps> = ({
  groups,
  loading,
  onSelectRecordForAnatomy,
  onOpenSequenceDrawer,
  onSinglePacketReplay,
  onCurateRecord,
  onInspectEvent,
  forceExpandAll,
  isAdmin = false,
  onMuteServiceInView,
  onAddGlobalNoiseRule,
}) => {
  const [expandedFoldedNoiseParents, setExpandedFoldedNoiseParents] = useState<Set<string>>(() => new Set());
  const toggleFoldedNoise = (parentId: string) => {
    setExpandedFoldedNoiseParents((prev) => {
      const next = new Set(prev);
      if (next.has(parentId)) {
        next.delete(parentId);
      } else {
        next.add(parentId);
      }
      return next;
    });
  };
  const [expandedNodes, setExpandedNodes] = useState<Set<string>>(() => {
    const allIds = new Set<string>();
    const collect = (n: CallChainNodeDTO) => {
      allIds.add(n.record.id);
      n.children?.forEach(collect);
    };
    if (forceExpandAll !== false) {
      groups.forEach((g) => collect(g.root));
    }
    return allIds;
  });

  // 初始化或响应展开/折叠全部
  useEffect(() => {
    if (forceExpandAll) {
      const allIds = new Set<string>();
      const collect = (n: CallChainNodeDTO) => {
        allIds.add(n.record.id);
        n.children.forEach(collect);
      };
      groups.forEach((g) => collect(g.root));
      setExpandedNodes(allIds);
    } else if (forceExpandAll === false) {
      setExpandedNodes(new Set());
    } else {
      // 默认展开全部节点方便排障
      const allIds = new Set<string>();
      const collect = (n: CallChainNodeDTO) => {
        allIds.add(n.record.id);
        n.children.forEach(collect);
      };
      groups.forEach((g) => collect(g.root));
      setExpandedNodes(allIds);
    }
  }, [groups, forceExpandAll]);

  const toggleExpand = (recordId: string) => {
    setExpandedNodes((prev) => {
      const next = new Set(prev);
      if (next.has(recordId)) {
        next.delete(recordId);
      } else {
        next.add(recordId);
      }
      return next;
    });
  };

  const renderStatus = (record: RpcRecordSummary) => {
    const isProtoSuccess = record.status_code === '0' || record.status_code === 0;
    return (
      <div style={{ display: 'inline-flex', flexDirection: 'column', gap: '2px' }}>
        <span
          className={`code-badge ${isProtoSuccess ? 'code-badge-success' : 'code-badge-danger'}`}
          style={{
            fontSize: '11px',
            padding: '1px 6px',
            borderRadius: '4px',
            backgroundColor: isProtoSuccess ? 'var(--color-success-bg, #ecfdf5)' : 'var(--color-danger-bg, #fef2f2)',
            color: isProtoSuccess ? 'var(--color-success, #10b981)' : 'var(--color-danger, #ef4444)',
            border: `1px solid ${isProtoSuccess ? 'var(--color-success-border, #a7f3d0)' : 'var(--color-danger-border, #fecaca)'}`,
          }}
        >
          {isProtoSuccess ? '0 OK' : `Err: ${record.status_code}`}
        </span>
        {record.biz_error && (
          <span
            title="协议层成功但载荷返回业务软错误"
            style={{
              fontSize: '10px',
              padding: '1px 4px',
              borderRadius: '3px',
              backgroundColor: 'var(--color-danger-bg, #fef2f2)',
              color: 'var(--color-danger, #ef4444)',
              border: '1px dashed var(--color-danger, #ef4444)',
            }}
          >
            {`⚠️ 业务异常 ${record.biz_status_summary ? `(${record.biz_status_summary})` : ''}`}
          </span>
        )}
      </div>
    );
  };

  const renderRelationBadge = (relation: string, isRoot: boolean) => {
    if (isRoot) {
      return (
        <span
          style={{
            fontSize: '11px',
            padding: '1px 6px',
            borderRadius: '10px',
            backgroundColor: 'var(--color-primary-bg, #eff6ff)',
            color: 'var(--color-primary, #3b82f6)',
            fontWeight: 600,
          }}
        >
          根调用
        </span>
      );
    }
    if (relation === 'COMPENSATION') {
      return (
        <span
          style={{
            fontSize: '11px',
            padding: '1px 6px',
            borderRadius: '10px',
            backgroundColor: 'var(--color-warning-bg, #fffbeb)',
            color: 'var(--color-warning, #d97706)',
            fontWeight: 600,
          }}
        >
          🔄 逆向补偿
        </span>
      );
    }
    if (relation === 'PARALLEL') {
      return (
        <span
          style={{
            fontSize: '11px',
            padding: '1px 6px',
            borderRadius: '10px',
            backgroundColor: 'var(--color-info-bg, #ecfeff)',
            color: 'var(--color-info, #0891b2)',
            fontWeight: 600,
          }}
        >
          ⚡ 并发
        </span>
      );
    }
    return (
      <span
        style={{
          fontSize: '11px',
          padding: '1px 6px',
          borderRadius: '10px',
          backgroundColor: 'var(--color-bg-secondary, #f1f5f9)',
          color: 'var(--color-text-secondary, #64748b)',
        }}
      >
        串行
      </span>
    );
  };

  const renderNodeRows = (
    node: CallChainNodeDTO,
    rootRecordId: string,
    groupEvents?: CallChainEventNodeDTO[] | null
  ): React.ReactNode => {
    const isExpanded = expandedNodes.has(node.record.id);
    const hasChildren = (node.children && node.children.length > 0) || (node.depth === 0 && Boolean(groupEvents && groupEvents.length > 0));
    const isRoot = node.depth === 0;
    const isError = node.record.status_code !== '0' && node.record.status_code !== 0 || node.record.biz_error;
    const endpoints = resolveTopologyEndpoints(node.record);

    return (
      <React.Fragment key={node.record.id}>
        <tr
          className={`code-tree-table-row ${node.matched_filter ? 'highlight-matched' : ''}`}
          style={{
            backgroundColor: node.matched_filter
              ? 'var(--color-warning-bg, rgba(254, 243, 199, 0.5))'
              : undefined,
            borderBottom: '1px solid var(--color-border, #f1f5f9)',
          }}
        >
          {/* 1. 层级与折叠 */}
          <td style={{ padding: '8px 12px', paddingLeft: `${node.depth * 20 + 12}px`, whiteSpace: 'nowrap' }}>
            <div style={{ display: 'inline-flex', alignItems: 'center', gap: '6px' }}>
              {hasChildren ? (
                <button
                  type="button"
                  onClick={() => toggleExpand(node.record.id)}
                  style={{
                    background: 'none',
                    border: 'none',
                    cursor: 'pointer',
                    padding: '2px 4px',
                    fontSize: '12px',
                    color: 'var(--color-text-secondary, #64748b)',
                  }}
                  title={isExpanded ? '折叠子调用' : '展开子调用'}
                >
                  {isExpanded ? '▼' : '▶'}
                </button>
              ) : (
                <span style={{ display: 'inline-block', width: '16px', textAlign: 'center', color: '#cbd5e1' }}>•</span>
              )}
              <span
                title={`全局物理捕获发起序: #${node.record.seq_no ?? '-'}`}
                style={{
                  fontSize: '11px',
                  color: 'var(--color-text-secondary, #64748b)',
                  fontFamily: 'monospace',
                  cursor: 'help',
                }}
              >
                {`#${node.record.seq_no ?? '-'}`}
              </span>
              <span
                title={`网络连接序号: ${node.record.conn_index ?? 1} (长连接)，报文流水号: ${node.record.sno}`}
                style={{
                  fontSize: '11px',
                  padding: '1px 5px',
                  borderRadius: '3px',
                  backgroundColor: 'var(--color-bg-secondary, #f1f5f9)',
                  color: 'var(--color-text-secondary, #475569)',
                  fontFamily: 'monospace',
                  cursor: 'help',
                }}
              >
                {`Conn#${node.record.conn_index ?? 1} · ${node.record.sno}`}
              </span>
            </div>
          </td>

          {/* 2. 架构链路与缝合 */}
          <td style={{ padding: '8px 12px', fontSize: '12px' }}>
            {node.stitched_ingress_record ? (
              <span
                title={`跨进程缝合: 网络跳耗时约 ${node.net_hop_us ?? 0}µs`}
                style={{
                  display: 'inline-flex',
                  alignItems: 'center',
                  gap: '4px',
                  backgroundColor: 'var(--color-primary-bg, #eff6ff)',
                  padding: '2px 6px',
                  borderRadius: '4px',
                  color: 'var(--color-primary, #3b82f6)',
                  fontWeight: 500,
                }}
              >
                {`🔗 ${node.record.process_name || `Proc#${node.record.process_id}`} ➔ ${node.stitched_ingress_record.process_name || `Proc#${node.stitched_ingress_record.process_id}`}`}
              </span>
            ) : (
              <span title={endpoints.tooltip}>
                {`${endpoints.srcName} ➔ ${endpoints.dstName}`}
              </span>
            )}
          </td>

          {/* 3. 服务契约与接口方法 */}
          <td style={{ padding: '8px 12px', fontSize: '13px' }}>
            {(() => {
              const isMngRow = node.record.exchange_type === 'MNG' && !node.record.service_name && !node.record.operation;
              const mngLabels = isMngRow ? formatMngRecordLabels(node.record) : null;
              const primaryText = mngLabels ? mngLabels.primaryLabel : node.record.operation;
              const secondaryText = mngLabels ? mngLabels.secondaryLabel : node.record.service_name;
              return (
                <div style={{ display: 'flex', flexDirection: 'column' }}>
                  <span style={{ fontWeight: 600, color: 'var(--color-text-primary, #1e293b)', display: 'inline-flex', alignItems: 'center', gap: '6px' }}>
                    <span>{primaryText}</span>
                    {isRoot && groupEvents && groupEvents.length > 0 && (
                      <span
                        className="code-badge code-badge--info"
                        data-testid={`badge-chain-events-${rootRecordId}`}
                        title="该调用链关联的异步 PUB/SUB 契约事件数"
                      >
                        {`⚡ ${groupEvents.length} 事件`}
                      </span>
                    )}
                    {node.record.is_noise && (
                      <span
                        className="code-noise-inline-badge"
                        data-testid={`badge-noise-node-${node.record.id}`}
                        title={isMngRow ? '连接管理控制帧（默认降噪隐藏）' : '命中低关注/噪音服务规则'}
                      >
                        {isMngRow ? '🛡️ 控制帧' : '🔇 噪音'}
                      </span>
                    )}
                  </span>
                  <span style={{ fontSize: '11px', color: 'var(--color-text-secondary, #64748b)' }}>
                    {secondaryText}
                  </span>
                </div>
              );
            })()}
          </td>

          {/* 4. 方向与兄弟时序关系 */}
          <td style={{ padding: '8px 12px', fontSize: '12px', whiteSpace: 'nowrap' }}>
            <div style={{ display: 'inline-flex', alignItems: 'center', gap: '6px' }}>
              <span
                style={{
                  fontSize: '11px',
                  fontWeight: 600,
                  color: node.record.direction === 'INGRESS' ? 'var(--color-success, #10b981)' : 'var(--color-primary, #3b82f6)',
                }}
              >
                {node.record.direction}
              </span>
              {renderRelationBadge(node.sibling_relation, isRoot)}
            </div>
          </td>

          {/* 5. 双态状态码 */}
          <td style={{ padding: '8px 12px', whiteSpace: 'nowrap' }}>
            {renderStatus(node.record)}
          </td>

          {/* 6. 耗时 & 内联迷你甘特瀑布 */}
          <td style={{ padding: '8px 12px', whiteSpace: 'nowrap' }}>
            <div style={{ display: 'inline-flex', alignItems: 'center', gap: '8px' }}>
              <span style={{ fontSize: '12px', minWidth: '55px', textAlign: 'right', fontFamily: 'monospace' }}>
                {node.record.latency_us ? `${node.record.latency_us}µs` : '-'}
              </span>
              <InlineWaterfallBar
                offsetPct={node.waterfall_offset_pct}
                widthPct={node.waterfall_width_pct}
                durationUs={node.record.latency_us}
                relation={node.sibling_relation}
                hasError={isError}
              />
            </div>
          </td>

          {/* 7. 操作栏 */}
          <td style={{ padding: '8px 12px', whiteSpace: 'nowrap', textAlign: 'right' }}>
            <div style={{ display: 'inline-flex', gap: '6px' }}>
              {isRoot && (
                <button
                  type="button"
                  onClick={() => onOpenSequenceDrawer(rootRecordId)}
                  className="code-btn code-btn-secondary"
                  style={{
                    padding: '3px 8px',
                    fontSize: '12px',
                    borderRadius: '4px',
                    cursor: 'pointer',
                    backgroundColor: 'var(--color-bg-secondary, #f8fafc)',
                    border: '1px solid var(--color-border, #cbd5e1)',
                    color: 'var(--color-primary, #3b82f6)',
                    fontWeight: 500,
                  }}
                  title="查看该调用链的全链路时序泳道图"
                >
                  📊 时序泳道
                </button>
              )}
              <button
                type="button"
                onClick={() => onSelectRecordForAnatomy(node.record)}
                className="code-btn code-btn-secondary"
                style={{
                  padding: '3px 8px',
                  fontSize: '12px',
                  borderRadius: '4px',
                  cursor: 'pointer',
                  backgroundColor: 'var(--color-bg-secondary, #f8fafc)',
                  border: '1px solid var(--color-border, #cbd5e1)',
                  color: 'var(--color-text-primary, #334155)',
                }}
              >
                🔬 报文解剖
              </button>
              {node.record.direction === 'INGRESS' && node.record.is_replayable && onSinglePacketReplay && (
                <button
                  type="button"
                  onClick={() => onSinglePacketReplay(node.record)}
                  className="code-btn code-btn-primary"
                  style={{
                    padding: '3px 8px',
                    fontSize: '12px',
                    borderRadius: '4px',
                    cursor: 'pointer',
                    backgroundColor: 'var(--color-primary, #3b82f6)',
                    border: 'none',
                    color: '#ffffff',
                  }}
                >
                  🔁 调用链重放
                </button>
              )}
              {node.record.direction === 'INGRESS' && node.record.is_replayable && onCurateRecord && (
                <button
                  type="button"
                  onClick={() => {
                    const ids: number[] = [];
                    const collect = (curr: CallChainNodeDTO) => {
                      ids.push(Number(curr.record.id));
                      curr.children?.forEach(collect);
                    };
                    collect(node);
                    onCurateRecord(node.record, ids);
                  }}
                  className="code-btn code-btn-warning"
                  style={{
                    padding: '3px 8px',
                    fontSize: '12px',
                    borderRadius: '4px',
                    cursor: 'pointer',
                    backgroundColor: 'var(--color-warning, #d97706)',
                    border: 'none',
                    color: '#ffffff',
                    fontWeight: 500,
                  }}
                  data-testid={`btn-curate-record-${node.record.id}`}
                >
                  🌟 沉淀为黄金契约
                </button>
              )}
              {onMuteServiceInView && node.record.service_name && (
                <button
                  type="button"
                  onClick={() => onMuteServiceInView(node.record.service_name)}
                  className="code-btn code-btn--secondary code-btn--xs"
                  title={`本次视图屏蔽服务 [${node.record.service_name}]`}
                  data-testid={`btn-mute-service-${node.record.id}`}
                >
                  🔇 屏蔽
                </button>
              )}
              {isAdmin && onAddGlobalNoiseRule && node.record.service_name && !node.record.is_noise && (
                <button
                  type="button"
                  onClick={() => onAddGlobalNoiseRule(node.record.service_name)}
                  className="code-btn code-btn--secondary code-btn--xs"
                  title={`将 [${node.record.service_name}] 加入全局噪音名单`}
                  data-testid={`btn-add-global-noise-${node.record.id}`}
                >
                  + 全局噪音
                </button>
              )}
            </div>
          </td>
        </tr>

        {/* 递归渲染已展开的子节点 */}
        {hasChildren && isExpanded && node.children.map((child) => renderNodeRows(child, rootRecordId))}

        {/* 树内已折叠的噪音子调用聚合胶囊 */}
        {isExpanded && node.folded_noise_summary && node.folded_noise_summary.total_count > 0 && (
          <React.Fragment>
            <tr
              className="code-folded-noise-row"
              data-testid={`folded-noise-row-${node.record.id}`}
            >
              <td
                colSpan={7}
                style={{ paddingLeft: `${(node.depth + 1) * 20 + 12}px` }}
              >
                <div className="code-folded-noise-capsule">
                  <span>
                    🔇 已折叠 <strong>{node.folded_noise_summary.total_count}</strong> 次基础设施/噪音调用：
                  </span>
                  <span className="code-folded-noise-breakdown">
                    {node.folded_noise_summary.breakdown
                      .slice(0, 4)
                      .map((b) => `${b.service_name}.${b.operation} (×${b.count})`)
                      .join(' · ')}
                    {node.folded_noise_summary.breakdown.length > 4
                      ? ` 等 ${node.folded_noise_summary.breakdown.length} 类`
                      : ''}
                  </span>
                  <span className="code-font-mono code-text-xs code-text-secondary">
                    合计 {node.folded_noise_summary.total_duration_us}µs
                  </span>
                  <button
                    type="button"
                    className="code-btn code-btn--secondary code-btn--xs"
                    data-testid={`btn-expand-folded-noise-${node.record.id}`}
                    onClick={() => toggleFoldedNoise(node.record.id)}
                  >
                    {expandedFoldedNoiseParents.has(node.record.id) ? '收起明细' : '展开明细'}
                  </button>
                </div>
              </td>
            </tr>
            {expandedFoldedNoiseParents.has(node.record.id) &&
              node.folded_noise_children?.map((foldedChild) => renderNodeRows(foldedChild, rootRecordId))}
          </React.Fragment>
        )}

        {/* 关联异步契约事件块（结构归属，置于全部子调用之后） */}
        {isRoot && isExpanded && groupEvents && groupEvents.length > 0 && (
          <React.Fragment>
            <tr
              className="code-chain-event-section-row"
              data-testid={`chain-event-section-${rootRecordId}`}
            >
              <td colSpan={7} className="code-chain-event-section-cell">
                <span>
                  {`⚡ 关联异步契约事件（共 ${groupEvents.length} 条 · 按发生时间排列，非同步调用栈顺序）`}
                </span>
              </td>
            </tr>
            {groupEvents.map((ev) => {
              const corrStr = ev.correlation
                ? Object.entries(ev.correlation).map(([k, v]) => `${k}=${String(v)}`).join(', ')
                : '';
              const relOffsetUs = resolveEventRelativeOffsetUs(ev, node.record.req_captured_at_ns);
              const windowBadge = formatEventWindowBadge(ev);
              return (
                <tr
                  key={`event-${rootRecordId}-${ev.id}`}
                  data-testid={`chain-event-row-${ev.id}`}
                  className="code-chain-event-row"
                >
                  <td className="code-chain-event-cell code-chain-event-cell--indent">
                    <span className="code-badge code-badge--info">{`⚡ ${ev.side || 'PUB'}`}</span>
                  </td>
                  <td className="code-chain-event-cell">
                    <span className="code-font-mono">{ev.process_name || 'Pub/Sub 发布端'}</span>
                    {ev.pid ? <span className="code-text-xs code-color-muted">{` (PID ${ev.pid})`}</span> : null}
                  </td>
                  <td className="code-chain-event-cell">
                    <div className="code-chain-event-topic-wrap">
                      <strong className="code-font-mono">{ev.topic}</strong>
                      <span className={`code-badge ${ev.attributed ? 'code-badge--success' : 'code-badge--warning'}`}>
                        {ev.attributed ? '契约事件' : '未归因事件'}
                      </span>
                      {corrStr && <span className="code-text-xs code-font-mono code-color-muted">{corrStr}</span>}
                    </div>
                  </td>
                  <td className="code-chain-event-cell">
                    <span className="code-badge code-badge--neutral">异步事件</span>
                  </td>
                  <td className="code-chain-event-cell">
                    <span className="code-text-xs code-color-muted">{ev.link_reason || 'MATCHED'}</span>
                  </td>
                  <td className="code-chain-event-cell code-font-mono">
                    <div className="code-chain-event-time-wrap">
                      <span>{formatTimeWithMs(ev.occurred_at)}</span>
                      {relOffsetUs !== undefined && (
                        <span
                          className="code-chain-event-offset"
                          title={`相对根调用起点的发生时刻偏移: ${formatRelativeOffsetUs(relOffsetUs)}`}
                        >
                          {formatRelativeOffsetUs(relOffsetUs)}
                        </span>
                      )}
                      {windowBadge && (
                        <span
                          className={`code-chain-event-window-badge${windowBadge.isWarning ? ' code-chain-event-window-badge--warning' : ''}`}
                          title={windowBadge.title}
                          data-testid={`chain-event-window-badge-${ev.id}`}
                        >
                          {windowBadge.text}
                        </span>
                      )}
                    </div>
                  </td>
                  <td className="code-chain-event-cell code-chain-event-cell--actions">
                    {onInspectEvent && (
                      <button
                        type="button"
                        className="code-btn code-btn--secondary code-btn--xs"
                        onClick={() => onInspectEvent(ev)}
                        data-testid={`btn-inspect-chain-event-${ev.id}`}
                      >
                        事件解剖
                      </button>
                    )}
                  </td>
                </tr>
              );
            })}
          </React.Fragment>
        )}
      </React.Fragment>
    );
  };

  if (loading) {
    return (
      <div className="code-tree-table-wrapper code-page-main-card code-page-state">
        正在组装报文因果树...
      </div>
    );
  }

  if (!groups || groups.length === 0) {
    return (
      <div className="code-tree-table-wrapper code-page-main-card code-page-state">
        暂无符合筛选条件的调用树
      </div>
    );
  }

  return (
    <div className="code-tree-table-wrapper" style={{ overflowX: 'auto' }}>
      <table
        className="code-tree-table"
        style={{
          width: '100%',
          borderCollapse: 'collapse',
          textAlign: 'left',
          fontSize: '13px',
        }}
      >
        <thead>
          <tr
            style={{
              backgroundColor: 'var(--color-bg-secondary, #f8fafc)',
              borderBottom: '2px solid var(--color-border, #e2e8f0)',
              color: 'var(--color-text-secondary, #475569)',
              fontSize: '12px',
            }}
          >
            <th style={{ padding: '10px 12px' }}>
              <span style={{ display: 'inline-flex', alignItems: 'center', gap: '4px' }}>
                层级 / 发起序 / 连接
                <span
                  role="img"
                  aria-label="图例指南"
                  title={'• ▼ / ▶ / • : 调用层级展开、折叠与叶子节点\n• #seq_no   : 全局单调递增的物理捕获先后序号 (起因 ➔ 经过 ➔ 结果)\n• Conn#k    : TCP 连接短编号 (同号表示同一长连接多路复用)\n• sno       : CROS 协议请求序列号 (连接内自增流水号)'}
                  style={{ cursor: 'help', fontSize: '12px' }}
                >
                  ℹ️
                </span>
              </span>
            </th>
            <th style={{ padding: '10px 12px' }}>架构链路</th>
            <th style={{ padding: '10px 12px' }}>服务契约 & 接口方法</th>
            <th style={{ padding: '10px 12px' }}>方向 / 关系</th>
            <th style={{ padding: '10px 12px' }}>双态状态码</th>
            <th style={{ padding: '10px 12px' }}>耗时 & 甘特瀑布</th>
            <th style={{ padding: '10px 12px', textAlign: 'right' }}>操作</th>
          </tr>
        </thead>
        <tbody>
          {groups.map((group) => renderNodeRows(group.root, group.root_record_id, group.contract_events))}
        </tbody>
      </table>
    </div>
  );
};

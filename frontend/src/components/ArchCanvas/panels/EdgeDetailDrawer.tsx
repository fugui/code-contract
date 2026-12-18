import React, { useState } from 'react';
import { Drawer } from '@code/common';
import type { GraphNode, RollupEdgeModel } from '../../../types/topology_graph';
import { ArrowDown, AlertTriangle, FileText, Info, Target } from 'lucide-react';

export interface EdgeOverridePayload {
  consumer_module_id: number;
  service_id: number;
  consumer_arch_process_id?: number;
  decision: 'IGNORE' | 'VIOLATION';
}

export interface EdgeDetailDrawerProps {
  open: boolean;
  onClose: () => void;
  edge: RollupEdgeModel | null;
  nodeMap?: ReadonlyMap<string, GraphNode> | Record<string, GraphNode>;
  isAdmin?: boolean;
  onFocusScope?: (scopeId: string) => void;
  onViewRpcRecord?: (recordId: string) => void;
  onOverrideAutoDep?: (payload: EdgeOverridePayload) => Promise<void>;
}

const NODE_TYPE_ZH_LABEL: Record<string, string> = {
  SUBSYSTEM: '子系统',
  FUNCTIONAL_GROUP: '功能组',
  MODULE: '微服务模块',
  PROCESS_GROUP: '进程组',
  PROCESS: '物理进程',
  EXTERNAL_CONTAINER: '外部域',
  EXTERNAL_SYSTEM: '外部依赖',
  EXTERNAL_ENDPOINT: '外部端点',
  EXTERNAL_CONTEXT: '外部上下文',
  UNREGISTERED_INTERFACE: '未登记接口',
  UNDEPLOYED_CONTAINER: '未部署容器',
};

function isContainerScopeType(type?: string): boolean {
  return (
    type === 'SUBSYSTEM' ||
    type === 'FUNCTIONAL_GROUP' ||
    type === 'PROCESS_GROUP' ||
    type === 'PROCESS' ||
    type === 'UNDEPLOYED_CONTAINER' ||
    type === 'EXTERNAL_CONTAINER'
  );
}

function lookupNode(
  nodeMap: ReadonlyMap<string, GraphNode> | Record<string, GraphNode> | undefined,
  nodeId: string
): GraphNode | undefined {
  if (!nodeMap) return undefined;
  if (nodeMap instanceof Map) {
    return nodeMap.get(nodeId);
  }
  return (nodeMap as Record<string, GraphNode>)[nodeId];
}

function resolveEndpointDisplay(
  rawNodeId: string,
  nodeMap?: ReadonlyMap<string, GraphNode> | Record<string, GraphNode>
): {
  typeLabel: string;
  name: string;
  code?: string;
  jumpScopeId?: string;
} {
  const gn = lookupNode(nodeMap, rawNodeId);
  if (gn) {
    const jumpScopeId =
      gn.type === 'EXTERNAL_CONTEXT'
        ? gn.meta?.peer_root_id
          ? String(gn.meta.peer_root_id)
          : undefined
        : isContainerScopeType(gn.type)
        ? gn.id
        : gn.parent_id || 'GLOBAL';
    return {
      typeLabel: NODE_TYPE_ZH_LABEL[gn.type] || '架构元素',
      name: gn.name || gn.code || rawNodeId,
      code: gn.code,
      jumpScopeId,
    };
  }

  if (rawNodeId.startsWith('ext_ctx_')) {
    const stripped = rawNodeId.replace(/^ext_ctx_(UPSTREAM|DOWNSTREAM)_/, '');
    const peer = lookupNode(nodeMap, stripped);
    if (peer) {
      return {
        typeLabel: '外部域',
        name: peer.name || peer.code || '外部关联域',
        code: peer.code,
        jumpScopeId: isContainerScopeType(peer.type) ? peer.id : peer.parent_id || 'GLOBAL',
      };
    }
    return {
      typeLabel: '外部上下文',
      name: '跨作用域外部关联域',
      jumpScopeId: stripped || undefined,
    };
  }

  return {
    typeLabel: '架构元素',
    name: rawNodeId,
  };
}

export const EdgeDetailDrawer: React.FC<EdgeDetailDrawerProps> = ({
  open,
  onClose,
  edge,
  nodeMap,
  isAdmin = false,
  onFocusScope,
  onViewRpcRecord,
  onOverrideAutoDep,
}) => {
  const [overridingKey, setOverridingKey] = useState<string | null>(null);
  if (!edge) return null;

  const totalCalls = edge.totalCalls || 0;
  const sourceEp = resolveEndpointDisplay(edge.source, nodeMap);
  const targetEp = resolveEndpointDisplay(edge.target, nodeMap);
  const isSchemaImport = edge.kind === 'SCHEMA_IMPORT';
  const isPubSubEvent = edge.kind === 'PUBSUB_EVENT';
  const isReadonlyOverlayEdge = isSchemaImport || isPubSubEvent;
  const rawEdges = edge.rawEdges || [];
  const hasManualLock = rawEdges.some(
    (re) => re.decision_locked || re.dep_source === 'MANUAL'
  );
  const hasAutoDep = rawEdges.some(
    (re) => re.dep_source === 'AUTO_CSG_SYNTH' || re.dep_source === 'AUTO_RPC_ATTR'
  );
  const srcModIdNum = rawEdges.find((re) => Boolean(re.src_module_id))?.src_module_id ?? 0;
  const srcProcIdNum = rawEdges.find((re) => Boolean(re.src_process_id))?.src_process_id;

  const handleOverride = async (serviceId: number, decision: 'IGNORE' | 'VIOLATION') => {
    if (!onOverrideAutoDep || !srcModIdNum || !serviceId) return;
    const key = `${serviceId}:${decision}`;
    setOverridingKey(key);
    try {
      await onOverrideAutoDep({
        consumer_module_id: srcModIdNum,
        service_id: serviceId,
        consumer_arch_process_id: srcProcIdNum,
        decision,
      });
    } finally {
      setOverridingKey(null);
    }
  };

  return (
    <Drawer
      open={open}
      onClose={onClose}
      title="架构依赖契约与实测边画像"
      width={520}
      mask={false}
    >
      <div className="code-edge-detail">
        {/* 顶部人类可读两端节点卡片与域下钻入口 */}
        <div className="code-edge-detail__readable-endpoints" data-testid="edge-detail-endpoints">
          <div className="code-edge-detail__endpoint-card" data-testid="edge-detail-source">
            <div className="code-edge-detail__endpoint-meta">
              <span className="code-arch-badge code-arch-badge--provide">
                {sourceEp.typeLabel}
              </span>
              <span className="code-edge-detail__endpoint-name">{sourceEp.name}</span>
              {sourceEp.code && (
                <span className="code-edge-detail__endpoint-code">({sourceEp.code})</span>
              )}
            </div>
            {onFocusScope && sourceEp.jumpScopeId && (
              <button
                type="button"
                className="code-btn code-btn--secondary code-btn--xs"
                onClick={() => onFocusScope(sourceEp.jumpScopeId!)}
                data-testid="edge-jump-source-btn"
              >
                <Target size={12} />
                <span>进入源域</span>
              </button>
            )}
          </div>

          <div className="code-edge-detail__row">
            <ArrowDown size={15} className="code-edge-detail__arrow" />
            <span className="code-edge-detail__label">调用 / 依赖方向 (Source → Target)</span>
          </div>

          <div className="code-edge-detail__endpoint-card" data-testid="edge-detail-target">
            <div className="code-edge-detail__endpoint-meta">
              <span className="code-arch-badge code-arch-badge--consume">
                {targetEp.typeLabel}
              </span>
              <span className="code-edge-detail__endpoint-name">{targetEp.name}</span>
              {targetEp.code && (
                <span className="code-edge-detail__endpoint-code">({targetEp.code})</span>
              )}
            </div>
            {onFocusScope && targetEp.jumpScopeId && (
              <button
                type="button"
                className="code-btn code-btn--secondary code-btn--xs"
                onClick={() => onFocusScope(targetEp.jumpScopeId!)}
                data-testid="edge-jump-target-btn"
              >
                <Target size={12} />
                <span>进入目标域</span>
              </button>
            )}
          </div>
        </div>

        {/* 边属性摘要 */}
        <div className="code-edge-detail__section">
          <h4 className="code-edge-detail__heading">契约关系属性</h4>
          <div className="code-edge-detail__row">
            <span className="code-edge-detail__label">连线分类:</span>
            <span className="code-edge-detail__value">
              {isSchemaImport
                ? 'SCHEMA_IMPORT (Proto 模型只读引用)'
                : isPubSubEvent
                ? 'PUBSUB_EVENT (异步契约事件通道)'
                : edge.kind === 'HYBRID_PROCESS'
                ? 'HYBRID_PROCESS (混合同/跨进程)'
                : edge.kind}
            </span>
            {!isReadonlyOverlayEdge && hasAutoDep && !hasManualLock && (
              <span
                className="code-arch-badge code-arch-badge--consume"
                data-testid="edge-dep-source-auto"
              >
                自动推导
              </span>
            )}
            {!isReadonlyOverlayEdge && hasManualLock && (
              <span
                className="code-arch-badge code-arch-badge--provide"
                data-testid="edge-dep-source-manual"
              >
                人工锁定
              </span>
            )}
          </div>
          {isSchemaImport && (
            <div className="code-edge-detail__info-alert" data-testid="edge-schema-import-readonly-banner">
              <Info size={14} />
              <span>
                只读 Proto 模型引用图层（跨模块 .proto import 关系，不计入运行期 RPC 依赖与分层合规告警）。
              </span>
            </div>
          )}
          {isPubSubEvent && (
            <div className="code-edge-detail__info-alert" data-testid="edge-pubsub-event-readonly-banner">
              <Info size={14} />
              <span>
                只读 PUB/SUB 契约事件图层（依据契约事件绑定展示异步事件发布/订阅流向，不计入运行期 RPC 依赖与循环依赖告警）。
              </span>
            </div>
          )}
          {edge.kind === 'HYBRID_PROCESS' && (() => {
            const sharedIds = Array.from(
              new Set((edge.rawEdges || []).flatMap((re) => re.shared_process_ids || []))
            );
            return sharedIds.length > 0 ? (
              <div className="code-edge-detail__row" data-testid="edge-shared-process-ids">
                <span className="code-edge-detail__label">共享进程 IDs:</span>
                <span className="code-edge-detail__value font-mono">
                  #{sharedIds.join(', #')}
                </span>
              </div>
            ) : null;
          })()}

          {edge.status && (
            <div className="code-edge-detail__row">
              <span className="code-edge-detail__label">一致性状态:</span>
              <span className={`code-arch-badge code-arch-edge-badge--${edge.status.toLowerCase()}`}>
                {edge.status}
              </span>
            </div>
          )}

          {edge.status === 'OUTBOUND_VERIFIED' && (
            <div className="code-edge-detail__info-alert">
              <Info size={14} />
              <span>
                实测已确凿捕获源端出站调用，但目标供给方物理进程未纳入本次监控。建议在录制会话中纳管目标进程以实现双端闭环验证。
              </span>
            </div>
          )}

          {edge.isCycle && (
            <div className="code-edge-detail__cycle-alert">
              <AlertTriangle size={14} />
              <span>检测到架构循环依赖 (Tarjan SCC 强连通分量闭环)，违反架构单向调用分层原则！</span>
            </div>
          )}

          {totalCalls > 0 && (
            <div className="code-edge-detail__row">
              <span className="code-edge-detail__label">实测调用总次数:</span>
              <span className="code-edge-detail__value font-mono">
                {totalCalls.toLocaleString()} 次
              </span>
            </div>
          )}

          {edge.sampleRpcRecordId && onViewRpcRecord && (
            <div className="code-edge-detail__row">
              <button
                type="button"
                className="code-btn code-btn--primary code-btn--sm"
                onClick={() => onViewRpcRecord(String(edge.sampleRpcRecordId))}
              >
                <FileText size={13} />
                <span>穿透查看采样报文解剖 (Record #{edge.sampleRpcRecordId})</span>
              </button>
            </div>
          )}
        </div>

        {/* 聚合服务契约列表 */}
        <div className="code-edge-detail__section">
          <h4 className="code-edge-detail__heading">
            聚合服务契约明细 ({edge.services.length} 个)
          </h4>
          <table className="code-table">
            <thead>
              <tr>
                <th>序号</th>
                <th>服务契约名称</th>
                <th>来源</th>
                <th>描述说明</th>
              </tr>
            </thead>
            <tbody>
              {edge.services.map((svc, idx) => {
                const isAutoSvc =
                  !isSchemaImport &&
                  Boolean(svc.dep_source) &&
                  svc.dep_source !== 'MANUAL';
                const canOverride =
                  isAdmin &&
                  Boolean(onOverrideAutoDep) &&
                  isAutoSvc &&
                  Boolean(svc.service_id) &&
                  srcModIdNum > 0;
                return (
                  <tr key={`${svc.service_name}-${idx}`}>
                    <td>{idx + 1}</td>
                    <td>
                      <code className="font-mono text-xs">{svc.service_name}</code>
                    </td>
                    <td>
                      {isSchemaImport ? (
                        <span className="code-arch-badge">模型引用</span>
                      ) : isAutoSvc ? (
                        <span className="code-arch-badge code-arch-badge--consume">
                          自动推导
                        </span>
                      ) : (
                        <span className="code-arch-badge code-arch-badge--provide">
                          人工锁定
                        </span>
                      )}
                    </td>
                    <td>
                      <div>{svc.description || '-'}</div>
                      {canOverride && svc.service_id && (
                        <div style={{ display: 'flex', gap: '6px', marginTop: '4px', flexWrap: 'wrap' }}>
                          <button
                            type="button"
                            className="code-btn code-btn--secondary code-btn--xs"
                            data-testid={`edge-override-ignore-${svc.service_id}`}
                            disabled={overridingKey !== null}
                            onClick={() => void handleOverride(svc.service_id!, 'IGNORE')}
                          >
                            忽略 (IGNORED)
                          </button>
                          <button
                            type="button"
                            className="code-btn code-btn--secondary code-btn--xs"
                            data-testid={`edge-override-violation-${svc.service_id}`}
                            disabled={overridingKey !== null}
                            onClick={() => void handleOverride(svc.service_id!, 'VIOLATION')}
                          >
                            标记违规 (VIOLATION)
                          </button>
                        </div>
                      )}
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      </div>
    </Drawer>
  );
};

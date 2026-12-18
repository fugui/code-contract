import React, { useEffect, useMemo, useState } from 'react';
import { Drawer } from '@code/common';
import { useToast } from '../../utils/toast';
import * as replayApi from '../../api/replay';
import { getReplayClosure } from '../../api/recording';
import { listContractEventBindings } from '../../api/contract_event';
import { AgentEnvironmentSelect } from '../../components/AgentEnvironmentSelect';
import { AmbiguousTargetCandidatePicker } from '../../components/AmbiguousTargetCandidatePicker';
import {
  extractAmbiguousTargetPayload,
  type AmbiguousTargetErrorPayload,
  type ContractEventBinding,
  type EventInjectionPlan,
  type RpcRecordSummary,
  type Process,
  type Agent,
  type ReplayTask,
  type ReplayItem,
  type ReplayClosurePreviewDTO,
  type CSGReplayStrategy,
} from '../../types';
import {
  HeaderAssertionCard,
  ProtoFieldDiffTable,
  MockHitMissTimeline,
  EventTraceTimeline,
} from '../ReplayWorkbenchPage/ReplayReportDrawer';

export interface SinglePacketReplayContentProps {
  record: RpcRecordSummary;
  allProcesses: Process[];
  allAgents: Agent[];
  currentUserId?: number;
  onExecute?: (
    targetProcessId: string,
    recordIds: string[],
    csgStrategy: CSGReplayStrategy,
    csgAddr?: string,
    explicitDialAddr?: string,
    eventInjectionPlans?: EventInjectionPlan[],
    authorizeSharedEventInjection?: boolean
  ) => Promise<void>;
  task?: ReplayTask | null;
  replayItem?: ReplayItem | null;
  loadingItem?: boolean;
  executing?: boolean;
  ambiguousTarget?: AmbiguousTargetErrorPayload | null;
  initialAmbiguousTarget?: AmbiguousTargetErrorPayload | null;
  onDismissAmbiguousTarget?: () => void;
  onOpenSequenceWithTask?: (rootRecordId: string, replayTaskId: string) => void;
  onOpenMutationWorkbench?: (record: RpcRecordSummary) => void;
  contractEventBindings?: ContractEventBinding[];
}

export const SinglePacketReplayContent: React.FC<SinglePacketReplayContentProps> = ({
  record,
  allProcesses,
  allAgents,
  currentUserId,
  onExecute,
  task,
  replayItem,
  loadingItem = false,
  executing = false,
  ambiguousTarget = null,
  initialAmbiguousTarget = null,
  onDismissAmbiguousTarget,
  onOpenSequenceWithTask,
  onOpenMutationWorkbench,
  contractEventBindings: suppliedEventBindings,
}) => {
  const effectiveAmbiguousTarget = ambiguousTarget ?? initialAmbiguousTarget;
  const [selectedProcessId, setSelectedProcessId] = useState<string>('');
  const [csgStrategy, setCsgStrategy] = useState<CSGReplayStrategy>('PASSTHROUGH');
  const [csgAddr, setCsgAddr] = useState<string>('');
  const [closure, setClosure] = useState<ReplayClosurePreviewDTO | null>(null);
  const [loadingClosure, setLoadingClosure] = useState(false);
  const [includePrerequisites, setIncludePrerequisites] = useState(true);
  const [includeEventPlans, setIncludeEventPlans] = useState(true);
  const [authorizeSharedEventInjection, setAuthorizeSharedEventInjection] = useState(false);
  const [loadedEventBindings, setLoadedEventBindings] = useState<ContractEventBinding[]>([]);

  useEffect(() => {
    if (suppliedEventBindings !== undefined) {
      return;
    }
    let mounted = true;
    listContractEventBindings({ enabled: true, stateful: true })
      .then((res) => {
        if (mounted) setLoadedEventBindings(res.items || []);
      })
      .catch(() => {
        if (mounted) setLoadedEventBindings([]);
      });
    return () => {
      mounted = false;
    };
  }, [suppliedEventBindings]);

  // 加载下游 Mock 闭包与前置依赖链
  useEffect(() => {
    if (!record || record.direction !== 'INGRESS') {
      setClosure(null);
      return;
    }
    let isMounted = true;
    setLoadingClosure(true);
    getReplayClosure(record.id)
      .then((res) => {
        if (!isMounted) return;
        setClosure(res);
      })
      .catch(() => {
        if (!isMounted) return;
        setClosure(null);
      })
      .finally(() => {
        if (isMounted) setLoadingClosure(false);
      });

    return () => {
      isMounted = false;
    };
  }, [record]);

  // 同构服务端业务进程过滤与智能推荐排序（优先 ArchProcessID 精确匹配，兼容历史 module_ids / process_modules）
  const candidateProcesses = useMemo(() => {
    if (!record) return [];

    const recordArchProcId = record.arch_process_id ? String(record.arch_process_id).trim() : '';
    const targetModuleName = (record.dst_module_name || record.src_module_name || '').toLowerCase();

    const isomorphicProcs = allProcesses.filter((p) => {
      const agent = allAgents.find((ag) => String(ag.id) === String(p.agent_id));
      if (agent && agent.status === 'OFFLINE') {
        return false;
      }

      const listenPort = Number(p.effective_listen_port ?? p.listen_port ?? 0);
      if (csgStrategy !== 'CLIENT_INJECT' && listenPort <= 0) {
        return false;
      }

      if (recordArchProcId) {
        if (p.arch_process_id !== undefined && p.arch_process_id !== null && String(p.arch_process_id) !== '') {
          return String(p.arch_process_id) === recordArchProcId;
        }
        return false;
      }

      const pModules = p.process_modules ?? [];
      const pModIds = p.module_ids ?? [];
      if (pModules.length === 0 && pModIds.length === 0) {
        return false;
      }
      if (!targetModuleName) return true;
      if (pModIds.some((mid) => String(mid).toLowerCase() === targetModuleName)) {
        return true;
      }
      return pModules.some((pm) => {
        const mod = pm.module;
        if (!mod) {
          return String(pm.module_id).toLowerCase() === targetModuleName;
        }
        return (
          mod.name.toLowerCase() === targetModuleName ||
          mod.code.toLowerCase() === targetModuleName ||
          String(mod.id).toLowerCase() === targetModuleName
        );
      });
    });

    return isomorphicProcs.sort((a, b) => {
      const agentA = allAgents.find((ag) => String(ag.id) === String(a.agent_id));
      const agentB = allAgents.find((ag) => String(ag.id) === String(b.agent_id));

      const scoreA =
        (agentA?.scope === 'PRIVATE' && String(agentA.owner_id) === String(currentUserId) ? 100 : 0) +
        (agentA?.status === 'ONLINE' ? 20 : 0) +
        (a.probe_status === 'READY' ? 15 : 0) +
        (!agentA?.lease_type ? 10 : 0);

      const scoreB =
        (agentB?.scope === 'PRIVATE' && String(agentB.owner_id) === String(currentUserId) ? 100 : 0) +
        (agentB?.status === 'ONLINE' ? 20 : 0) +
        (b.probe_status === 'READY' ? 15 : 0) +
        (!agentB?.lease_type ? 10 : 0);

      return scoreB - scoreA;
    });
  }, [record, allProcesses, allAgents, currentUserId, csgStrategy]);

  useEffect(() => {
    if (candidateProcesses.length > 0) {
      setSelectedProcessId(candidateProcesses[0].id);
    } else {
      setSelectedProcessId('');
    }
  }, [candidateProcesses]);

  const selectedProcessObj = useMemo(
    () => candidateProcesses.find((p) => String(p.id) === String(selectedProcessId)),
    [candidateProcesses, selectedProcessId]
  );
  const effectiveCsgAddr = csgAddr || selectedProcessObj?.csg_endpoint || '';

  const hasPrereqs = closure && closure.prerequisite_chain && closure.prerequisite_chain.length > 0;
  const effectiveRecordIds =
    hasPrereqs && includePrerequisites
      ? (closure.recommended_record_ids || [record.id])
      : [record.id];

  const hasClosureEventPlans = Boolean(
    closure?.event_injection_plans && closure.event_injection_plans.length > 0
  );
  const selectedEventPlans =
    hasClosureEventPlans && includeEventPlans ? (closure?.event_injection_plans || []) : [];

  const effectiveEventBindings = suppliedEventBindings ?? loadedEventBindings;
  const matchedStatefulBinding = useMemo(() => {
    if (!record) return null;
    const op = String(record.operation || '').trim();
    const svc = String(record.service_name || '').trim();
    return (
      effectiveEventBindings.find((b) => {
        if (!b.enabled || !b.stateful) return false;
        const entryOp = String(b.entry_operation || '').trim();
        if (!entryOp || entryOp !== op) return false;
        const entrySvc = String(b.entry_service_name || '').trim();
        if (entrySvc && svc && entrySvc !== svc) return false;
        return true;
      }) || null
    );
  }, [record, effectiveEventBindings]);
  const statefulBlindReplayBlocked = Boolean(
    matchedStatefulBinding && effectiveRecordIds.length <= 1 && selectedEventPlans.length === 0
  );
  const selectedTargetAgent = useMemo(
    () => allAgents.find((a) => String(a.id) === String(selectedProcessObj?.agent_id)),
    [allAgents, selectedProcessObj]
  );
  const sharedEventAuthMissing = Boolean(
    selectedEventPlans.length > 0 &&
      selectedTargetAgent?.scope === 'SHARED' &&
      !authorizeSharedEventInjection
  );

  return (
    <div className="code-single-replay-drawer code-p-md" data-testid="single-packet-replay-drawer">
      {/* 来源报文元信息卡片 */}
      <div className="code-anatomy-card">
        <div className="code-anatomy-card__header">
          <span className="code-anatomy-card__title">待验证入站报文基线 (INGRESS)</span>
          <div style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
            {onOpenMutationWorkbench && record.direction === 'INGRESS' && record.is_replayable && (
              <button
                type="button"
                className="code-btn code-btn--secondary code-btn--sm"
                data-testid="btn-open-mutation-from-replay"
                onClick={() => onOpenMutationWorkbench(record)}
              >
                改参派生用例
              </button>
            )}
            <span className="code-badge code-badge--primary">{record.direction}</span>
          </div>
        </div>
        <div className="code-anatomy-card__body">
          <div className="code-meta-grid">
            <div className="code-meta-item">
              <span className="code-meta-label">流水号 (ullSNO):</span>
              <span className="code-meta-val code-font-mono code-color-primary">{record.sno}</span>
            </div>
            <div className="code-meta-item">
              <span className="code-meta-label">服务契约:</span>
              <span className="code-meta-val code-font-mono">{record.service_name}</span>
            </div>
            <div className="code-meta-item">
              <span className="code-meta-label">接口方法:</span>
              <span className="code-meta-val code-font-mono">{record.operation}</span>
            </div>
            <div className="code-meta-item">
              <span className="code-meta-label">基线往返耗时:</span>
              <span className="code-meta-val code-font-mono">{record.latency_us} μs</span>
            </div>
          </div>
          <div
            className="code-text-xs"
            data-testid="single-replay-stateful-advisory"
            style={{
              marginTop: '8px',
              padding: '6px 10px',
              borderRadius: '6px',
              background: 'var(--color-bg-subtle, #f8fafc)',
              color: 'var(--color-text-secondary, #475569)',
            }}
          >
            单进程 Mock 隔离提示：重放仅隔离下游 CROS RPC，会真实触发被测进程内部状态机变更，严禁指向生产或共享活体进程；若接口依赖共享内存等非 RPC 异步推送，网络层 Mock 无法触发回调（即使串行整链重放也会超时）；状态机/幂等键冲突时请结合前置调用链或改参派生用例调试。
          </div>
        </div>
      </div>

      {closure && (closure.noise_filter_warnings ?? []).length > 0 && (
        <div
          className="code-alert-banner code-alert-banner--warning code-mt-md"
          data-testid="single-replay-noise-warning"
          style={{ flexDirection: 'column', alignItems: 'flex-start', gap: '4px' }}
        >
          <strong>噪音过滤重放风险提示</strong>
          <ul style={{ margin: 0, paddingLeft: '18px', fontSize: '12px' }}>
            {(closure.noise_filter_warnings ?? []).map((w, idx) => (
              <li key={idx}>{w}</li>
            ))}
          </ul>
        </div>
      )}

      {/* 调用链下游专属 ScopedMock 闭包预览 */}
      <div className="code-anatomy-card code-mt-md" data-testid="scoped-mocks-card">
        <div className="code-anatomy-card__header">
          <span className="code-anatomy-card__title">专属下游 ScopedMock 闭包预览 (RecordID 隔离)</span>
          <span className="code-badge code-badge--info">
            {closure ? `${(closure.scoped_egress_mocks || []).length} 条下游 Mock` : '加载中...'}
          </span>
        </div>
        <div className="code-anatomy-card__body">
          {loadingClosure ? (
            <div style={{ padding: '12px', textAlign: 'center', color: 'var(--color-text-secondary)' }}>
              正在检索当前根调用因果闭包...
            </div>
          ) : closure && (closure.scoped_egress_mocks || []).length > 0 ? (
            <div className="code-table-wrapper">
              <table className="code-table code-table--compact">
                <thead>
                  <tr>
                    <th>#Seq</th>
                    <th>下游服务 & 方法</th>
                    <th>模式</th>
                    <th>Mock 状态</th>
                  </tr>
                </thead>
                <tbody>
                  {(closure.scoped_egress_mocks || []).map((mock) => (
                    <tr key={mock.record_id}>
                      <td className="code-font-mono">#{mock.seq_no}</td>
                      <td>
                        <div style={{ display: 'flex', flexDirection: 'column' }}>
                          <span style={{ fontWeight: 600 }}>{mock.operation}</span>
                          <span className="code-text-xs code-color-muted">{mock.service_name}</span>
                        </div>
                      </td>
                      <td>
                        <span className="code-badge code-badge--secondary">{mock.exchange_type}</span>
                      </td>
                      <td>
                        {mock.usable_as_mock ? (
                          <span style={{ color: 'var(--color-success, #10b981)', fontSize: '11px', fontWeight: 600 }}>
                            ✓ 具备成对应答
                          </span>
                        ) : (
                          <span
                            title={mock.warning}
                            style={{ color: 'var(--color-warning, #d97706)', fontSize: '11px', fontWeight: 600 }}
                          >
                            ⚠️ 无应答帧 (可能超时)
                          </span>
                        )}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          ) : (
            <div style={{ color: 'var(--color-text-secondary, #64748b)', fontSize: '12px' }}>
              本调用链无直接下游出站调用，重放将作为纯独立计算执行。
            </div>
          )}
        </div>
      </div>

      {/* 前置业务状态依赖诊断与连带回放勾选项 */}
      {hasPrereqs && (
        <div
          className="code-alert-banner code-alert-banner--warning code-mt-md"
          data-testid="prerequisite-chain-card"
          style={{
            backgroundColor: 'var(--color-warning-bg, #fffbeb)',
            border: '1px solid var(--color-warning-border, #fde68a)',
            padding: '12px 16px',
            borderRadius: '6px',
          }}
        >
          <div style={{ fontWeight: 600, color: 'var(--color-warning, #d97706)', marginBottom: '6px' }}>
            💡 检测到有状态业务实体依赖前置调用链:
          </div>
          <div style={{ fontSize: '12px', color: 'var(--color-text-primary, #334155)', marginBottom: '8px' }}>
            本请求消费了同批次前序调用链产出的实体主键。直接单独重放可能因目标库不存在对应数据引发业务失败。
          </div>
          <ul style={{ margin: '0 0 10px 20px', padding: 0, fontSize: '12px' }}>
            {(closure.prerequisite_chain || []).map((prereq) => (
              <li key={prereq.record_id}>
                前序 #{prereq.seq_no} <code>{prereq.operation}</code> (产出 <b>{prereq.shared_entity_key}</b>)
              </li>
            ))}
          </ul>
          <label style={{ display: 'inline-flex', alignItems: 'center', gap: '8px', cursor: 'pointer', fontWeight: 600, fontSize: '13px' }}>
            <input
              type="checkbox"
              checked={includePrerequisites}
              onChange={(e) => setIncludePrerequisites(e.target.checked)}
              data-testid="checkbox-include-prerequisites"
            />
            <span>按序连带回放前置依赖调用链 (共 {(closure.recommended_record_ids || []).length} 笔)</span>
          </label>
        </div>
      )}

      {hasClosureEventPlans && (
        <div
          className="code-anatomy-card code-mt-md"
          data-testid="single-replay-event-plans-card"
        >
          <div className="code-anatomy-card__header">
            <span className="code-anatomy-card__title">
              {`⚡ 关联契约事件注入计划 (${closure?.event_injection_plans?.length || 0} 条)`}
            </span>
            <label style={{ display: 'inline-flex', alignItems: 'center', gap: '6px', fontSize: '12px', cursor: 'pointer' }}>
              <input
                type="checkbox"
                checked={includeEventPlans}
                onChange={(e) => setIncludeEventPlans(e.target.checked)}
                data-testid="checkbox-include-event-plans"
              />
              <span>随闭包容纳事件注入</span>
            </label>
          </div>
          <div className="code-anatomy-card__body" style={{ display: 'flex', flexDirection: 'column', gap: '6px', fontSize: '12px' }}>
            {(closure?.event_injection_plans || []).map((plan, idx) => (
              <div key={`${plan.topic}-${idx}`} style={{ display: 'flex', alignItems: 'center', gap: '8px', flexWrap: 'wrap' }}>
                <strong className="code-font-mono">{plan.topic}</strong>
                <span className="code-color-muted">
                  {`前置 #${plan.precondition_item_id} → 目标 #${plan.target_record_id}`}
                </span>
                {plan.correlation_field && (
                  <span className="code-badge code-badge--info code-font-mono">
                    {`${plan.correlation_field} @ +${plan.correlation_offset}`}
                  </span>
                )}
              </div>
            ))}
            {includeEventPlans && selectedTargetAgent?.scope === 'SHARED' && (
              <label style={{ display: 'flex', alignItems: 'center', gap: '6px', marginTop: '4px', cursor: 'pointer' }}>
                <input
                  type="checkbox"
                  checked={authorizeSharedEventInjection}
                  onChange={(e) => setAuthorizeSharedEventInjection(e.target.checked)}
                  data-testid="checkbox-single-replay-shared-event-auth"
                />
                <span>
                  已取得环境所有者或管理员授权向 <strong>SHARED</strong> 环境注入上述契约事件
                </span>
              </label>
            )}
          </div>
        </div>
      )}

      {/* 目标进程选择与注入触发器 */}
      <div className="code-anatomy-card code-mt-md">
        <div className="code-anatomy-card__header">
          <span className="code-anatomy-card__title">同构目标进程智能路由</span>
        </div>
        <div className="code-anatomy-card__body">
          <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: '12px', marginBottom: '12px' }}>
            <div>
              <label className="code-field-label">CSG 仿真与端口路由策略:</label>
              <select
                className="code-select"
                value={csgStrategy}
                onChange={(e) => setCsgStrategy(e.target.value as CSGReplayStrategy)}
                data-testid="select-csg-strategy"
              >
                <option value="PASSTHROUGH">PASSTHROUGH (默认直通 · 含运行时 CSG 寻址)</option>
                <option value="CLIENT_INJECT">CLIENT_INJECT (经 CSG 订阅动态注入)</option>
                <option value="PUB_STUB">PUB_STUB (本地模拟下游桩发布到 CSG)</option>
                <option value="MOCK_SERVER">MOCK_SERVER (本地沙箱接管 CSG 控制面)</option>
              </select>
            </div>
            <div>
              <AgentEnvironmentSelect
                agentId={selectedProcessObj?.agent_id}
                archProcessId={selectedProcessObj?.arch_process_id ?? undefined}
                value={effectiveCsgAddr}
                onChange={setCsgAddr}
                selectTestId="select-single-replay-csg-env"
                manualInputTestId="input-single-replay-csg-addr"
                label="目标运行环境 (CSG 控制面端点):"
              />
            </div>
          </div>
          {candidateProcesses.length === 0 ? (
            <div className="code-alert-banner code-alert-banner--warning">
              未检测到在线且满足架构蓝图匹配条件（{csgStrategy === 'CLIENT_INJECT' ? '支持动态寻址' : <><code>listen_port &gt; 0</code></>}）的同构目标业务进程。
            </div>
          ) : (
            <div className="code-flex code-flex-gap-md code-items-center">
              <div className="code-flex-1">
                <label className="code-field-label">选择注入验证的目标进程:</label>
                <select
                  className="code-select"
                  value={selectedProcessId}
                  onChange={(e) => {
                    const nextId = e.target.value;
                    setSelectedProcessId(nextId);
                    const nextProc = candidateProcesses.find((p) => String(p.id) === String(nextId));
                    setCsgAddr(nextProc?.csg_endpoint || '');
                  }}
                  data-testid="select-target-process"
                >
                  {candidateProcesses.map((p) => {
                    const agent = allAgents.find((a) => String(a.id) === String(p.agent_id));
                    const isPrivateUser =
                      agent?.scope === 'PRIVATE' && String(agent.owner_id) === String(currentUserId);
                    const portVal = Number(p.effective_listen_port ?? p.listen_port ?? 0);
                    return (
                      <option key={p.id} value={p.id}>
                        {p.name} (端口: {portVal})
                        {p.csg_endpoint ? ` [环境: ${p.csg_endpoint}]` : ''}
                        {p.group_name ? ` [组: ${p.group_name}]` : ''}
                        {p.probe_status ? ` [${p.probe_status}]` : ''}
                        {isPrivateUser ? ' ★ 推荐个人调试' : ''}
                        {agent ? ` [Agent: ${agent.name}]` : ''}
                      </option>
                    );
                  })}
                </select>
              </div>
              <div style={{ paddingTop: '1.25rem' }}>
                <button
                  type="button"
                  className="code-btn code-btn--primary"
                  disabled={executing || !selectedProcessId || statefulBlindReplayBlocked || sharedEventAuthMissing}
                  onClick={() => {
                    if (onExecute && selectedProcessId && !statefulBlindReplayBlocked && !sharedEventAuthMissing) {
                      void onExecute(
                        selectedProcessId,
                        effectiveRecordIds,
                        csgStrategy,
                        effectiveCsgAddr.trim() || undefined,
                        undefined,
                        selectedEventPlans.length > 0 ? selectedEventPlans : undefined,
                        selectedEventPlans.length > 0 ? authorizeSharedEventInjection : undefined
                      );
                    }
                  }}
                  data-testid="btn-execute-single-replay"
                >
                  {executing ? '注入重放中...' : `发起闭包验证 (${effectiveRecordIds.length} 笔)`}
                </button>
              </div>
            </div>
          )}

          {statefulBlindReplayBlocked && matchedStatefulBinding && (
            <div
              className="code-alert-banner code-alert-banner--danger code-mt-sm"
              data-testid="stateful-single-packet-guard"
            >
              <span>
                <strong>有状态契约事件拦截 (422 STATEFUL_OPERATION_REQUIRES_EVENT_CHAIN)：</strong>
                接口 <code>{record.operation}</code> 绑定了有状态契约事件{' '}
                <code>{matchedStatefulBinding.topic}</code>，禁止单条盲放。请使用包含前置动作与事件注入计划的完整调用链重放。
              </span>
            </div>
          )}

          <AmbiguousTargetCandidatePicker
            payload={effectiveAmbiguousTarget}
            submitting={executing}
            onPickCandidate={(_cand, dialAddr) => {
              if (onExecute && selectedProcessId) {
                void onExecute(
                  selectedProcessId,
                  effectiveRecordIds,
                  csgStrategy,
                  effectiveCsgAddr.trim() || undefined,
                  dialAddr
                );
              }
            }}
            onDismiss={onDismissAmbiguousTarget}
            testIdPrefix="ambiguous-target-picker"
          />
        </div>
      </div>

      {/* 原地渲染双层 Diff 与断言结果 */}
      {loadingItem ? (
        <div className="code-tpl-loading-screen code-mt-md">
          正在拉取重放全序裁决与字段级 Diff 结果...
        </div>
      ) : replayItem ? (
        <div className="code-mt-md" data-testid="single-replay-result-section">
          <div className="code-section-header code-mb-sm" style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between' }}>
            <div>
              <span className="code-section-title">重放回归断言结果</span>
              <span
                className={`code-status-tag code-status-tag--${replayItem.result_status.toLowerCase()}`}
                data-testid="replay-result-status-tag"
                style={{ marginLeft: '8px' }}
              >
                {replayItem.result_status}
              </span>
            </div>
            {task && onOpenSequenceWithTask && (
              <button
                type="button"
                className="code-btn code-btn--secondary code-btn--sm"
                onClick={() => onOpenSequenceWithTask(record.id, String(task.id))}
                data-testid="btn-view-fault-in-swimlane"
                style={{ color: 'var(--color-primary, #3b82f6)', fontWeight: 600 }}
              >
                📊 在时序泳道图中查看故障定位
              </button>
            )}
          </div>

          <HeaderAssertionCard item={replayItem} />

          <div className="code-mt-sm">
            <ProtoFieldDiffTable fieldDiffs={replayItem.field_diffs} />
          </div>

          <div className="code-mt-sm">
            <MockHitMissTimeline itemMockTrace={replayItem.mock_trace} mockEvents={task?.mock_events} />
          </div>

          <div className="code-mt-sm">
            <EventTraceTimeline traces={replayItem.event_trace} />
          </div>
        </div>
      ) : task ? (
        <div className="code-alert-banner code-alert-banner--info code-mt-md" style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
          <span>重放任务 #{task.id} 已完成，状态: {task.lifecycle_state} (裁决: {task.result_status})</span>
          {onOpenSequenceWithTask && (
            <button
              type="button"
              className="code-btn code-btn--secondary code-btn--xs"
              onClick={() => onOpenSequenceWithTask(record.id, String(task.id))}
            >
              📊 时序泳道定位
            </button>
          )}
        </div>
      ) : null}
    </div>
  );
};

export interface SinglePacketReplayDrawerProps {
  open: boolean;
  onClose: () => void;
  record: RpcRecordSummary | null;
  allProcesses: Process[];
  allAgents: Agent[];
  currentUserId?: number;
  onOpenSequenceWithTask?: (rootRecordId: string, replayTaskId: string) => void;
  onOpenMutationWorkbench?: (record: RpcRecordSummary) => void;
}

export const SinglePacketReplayDrawer: React.FC<SinglePacketReplayDrawerProps> = ({
  open,
  onClose,
  record,
  allProcesses,
  allAgents,
  currentUserId,
  onOpenSequenceWithTask,
  onOpenMutationWorkbench,
}) => {
  const toast = useToast();
  const [executing, setExecuting] = useState(false);
  const [task, setTask] = useState<ReplayTask | null>(null);
  const [replayItem, setReplayItem] = useState<ReplayItem | null>(null);
  const [loadingItem, setLoadingItem] = useState(false);
  const [ambiguousTarget, setAmbiguousTarget] = useState<AmbiguousTargetErrorPayload | null>(null);

  const handleExecuteReplay = async (
    targetProcessId: string,
    recordIds: string[],
    selectedStrategy: CSGReplayStrategy,
    csgAddrVal?: string,
    explicitDialAddrVal?: string,
    eventInjectionPlans?: EventInjectionPlan[],
    authorizeSharedEventInjection?: boolean,
  ) => {
    if (!record) return;

    setExecuting(true);
    setTask(null);
    setReplayItem(null);
    setAmbiguousTarget(null);
    try {
      const created = await replayApi.createReplayTask({
        name: `闭包验证-SNO-${record.sno}`,
        session_id: record.session_id,
        source_process_id: record.process_id,
        target_process_id: targetProcessId,
        selected_record_ids: recordIds.map((id) => Number(id)),
        trigger_source: 'SINGLE_DEBUG',
        csg_strategy: selectedStrategy,
        csg_addr: csgAddrVal,
        ...(explicitDialAddrVal ? { explicit_dial_addr: explicitDialAddrVal } : {}),
        ...(eventInjectionPlans && eventInjectionPlans.length > 0
          ? {
              event_injection_plans: eventInjectionPlans,
              authorize_shared_event_injection: Boolean(authorizeSharedEventInjection),
            }
          : {}),
      });
      setTask(created);

      // 轮询等待任务到达终态 (COMPLETED | FAILED | CANCELLED)
      let settledTask = created;
      for (let attempt = 0; attempt < 60; attempt++) {
        if (
          settledTask.lifecycle_state === 'COMPLETED' ||
          settledTask.lifecycle_state === 'FAILED' ||
          settledTask.lifecycle_state === 'CANCELLED'
        ) {
          break;
        }
        await new Promise<void>((resolve) => {
          setTimeout(resolve, 300);
        });
        settledTask = await replayApi.getReplayTask(created.id);
        setTask(settledTask);
      }

      if (settledTask.lifecycle_state === 'FAILED') {
        toast.error(settledTask.error_message || '调用链闭包重放执行失败');
      } else if (settledTask.lifecycle_state === 'CANCELLED') {
        toast.info('调用链闭包重放任务已取消');
      } else if (settledTask.lifecycle_state === 'COMPLETED') {
        toast.success('调用链闭包重放完成，已回收双层断言结果');
      } else {
        toast.info('重放仍在后台执行中，可前往「防劣化回归」查看全量明细');
      }

      setLoadingItem(true);
      try {
        const itemsRes = await replayApi.listReplayItems(created.id, {
          record_id: record.id,
          page_size: 10,
        });
        if (itemsRes.items && itemsRes.items.length > 0) {
          setReplayItem(itemsRes.items[0]);
        } else {
          const fallbackRes = await replayApi.listReplayItems(created.id, { page_size: 1 });
          if (fallbackRes.items && fallbackRes.items.length > 0) {
            setReplayItem(fallbackRes.items[0]);
          }
        }
      } catch (err) {
        toast.error(err instanceof Error ? err.message : '获取重放比对明细失败');
      } finally {
        setLoadingItem(false);
      }
    } catch (err) {
      const ambig = extractAmbiguousTargetPayload(err);
      if (ambig) {
        setAmbiguousTarget(ambig);
        toast.warning('检测到多实例目标歧义 (409 AMBIGUOUS_TARGET)，请在下方选择候选实例一键重试');
        return;
      }
      toast.error(err instanceof Error ? err.message : '执行调用链重放失败');
    } finally {
      setExecuting(false);
    }
  };

  if (!record) return null;

  return (
    <Drawer
      open={open}
      onClose={onClose}
      width="xl"
      title="调用链闭包重放与有状态前置链回放"
      subtitle={`来源批次: ${record.session_id} | 报文流水号: ${record.sno} | 方法: ${record.service_name}/${record.operation}`}
    >
      <SinglePacketReplayContent
        record={record}
        allProcesses={allProcesses}
        allAgents={allAgents}
        currentUserId={currentUserId}
        onExecute={handleExecuteReplay}
        task={task}
        replayItem={replayItem}
        loadingItem={loadingItem}
        executing={executing}
        ambiguousTarget={ambiguousTarget}
        onDismissAmbiguousTarget={() => setAmbiguousTarget(null)}
        onOpenSequenceWithTask={onOpenSequenceWithTask}
        onOpenMutationWorkbench={onOpenMutationWorkbench}
      />
    </Drawer>
  );
};

export default SinglePacketReplayDrawer;

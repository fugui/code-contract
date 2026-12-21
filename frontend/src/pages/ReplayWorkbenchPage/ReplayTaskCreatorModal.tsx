import { useStatefulException } from '../StatefulException';
import React, { useEffect, useMemo, useState } from 'react';
import { Modal, Pagination, TableToolbar, useClientTable } from '@code/common';
import { ModuleLink } from '../../components/ModuleLink';
import { AgentEnvironmentSelect } from '../../components/AgentEnvironmentSelect';
import { AmbiguousTargetCandidatePicker } from '../../components/AmbiguousTargetCandidatePicker';
import { useToast } from '../../utils/toast';
import {
  formatEventAnchorPair,
  formatRecordPrimarySeq,
  formatRecordRef,
} from '../../utils/displayId';
import { resolveReplaySource } from './replaySource';
import { listReplayTargetProcesses } from '../../api/agent';
import * as replayApi from '../../api/replay';
import * as recordingApi from '../../api/recording';
import * as eventApi from '../../api/contract_event';
import { EventAnatomyDrawer } from '../../components/PacketAnatomyDrawer';
import {
  eventPIDRecoveryHint,
  extractAmbiguousTargetPayload,
  type AmbiguousTargetErrorPayload,
  type ContractEventAnatomyDTO,
  type CSGReplayStrategy,
  type EventInjectionPlan,
  type FilteredNoiseEntry,
  type RecordingSession,
  type ReplayPreflightResp,
  type RpcRecordSummary,
  type Process,
} from '../../types';

function parseSessionNoiseSummary(raw: unknown): FilteredNoiseEntry[] {
  if (!raw) return [];
  if (Array.isArray(raw)) return raw as FilteredNoiseEntry[];
  if (typeof raw === 'string') {
    const trimmed = raw.trim();
    if (!trimmed || trimmed === '[]') return [];
    try {
      const parsed = JSON.parse(trimmed);
      return Array.isArray(parsed) ? (parsed as FilteredNoiseEntry[]) : [];
    } catch {
      return [];
    }
  }
  return [];
}

export interface ReplayTaskCreatorModalProps {
  open: boolean;
  onClose: () => void;
  sessions: RecordingSession[];
  processes?: Process[];
  onSuccess: () => void;
  defaultSessionId?: string;
  defaultAgentId?: string;
  defaultArchProcessId?: string;
  defaultTargetProcessId?: string;
  defaultStrategy?: CSGReplayStrategy;
  initialAmbiguousTarget?: AmbiguousTargetErrorPayload | null;
  initialEventInjectionPlans?: EventInjectionPlan[];
}

export const ReplayTaskCreatorModal: React.FC<ReplayTaskCreatorModalProps> = ({
  open,
  onClose,
  sessions,
  processes: suppliedProcesses,
  onSuccess,
  defaultSessionId,
  defaultAgentId,
  defaultArchProcessId,
  defaultTargetProcessId,
  defaultStrategy,
  initialAmbiguousTarget = null,
  initialEventInjectionPlans = [],
}) => {
  const toast = useToast();
  const [name, setName] = useState('');
  const [selectedSessionId, setSelectedSessionId] = useState(defaultSessionId || '');
  const [selectedSourceProcessId, setSelectedSourceProcessId] = useState('');
  const [selectedTargetProcessId, setSelectedTargetProcessId] = useState(defaultTargetProcessId || '');
  const [extraIgnorePaths, setExtraIgnorePaths] = useState('');
  const [timeoutMs, setTimeoutMs] = useState(30000);
  const [csgStrategy, setCsgStrategy] = useState<CSGReplayStrategy>(defaultStrategy || 'PASSTHROUGH');
  const [csgAddr, setCsgAddr] = useState('');

  const [ingressRecords, setIngressRecords] = useState<RpcRecordSummary[]>([]);
  const [selectedRecordIds, setSelectedRecordIds] = useState<string[]>([]);
  const [loadedSessionId, setLoadedSessionId] = useState('');
  const [preflight, setPreflight] = useState<ReplayPreflightResp | null>(null);
  const [targetResult, setTargetResult] = useState<{
    archProcessId: string;
    items: Process[];
    error?: string;
  }>();
  const [submitting, setSubmitting] = useState(false);
  const [ambiguousTarget, setAmbiguousTarget] = useState<AmbiguousTargetErrorPayload | null>(
    initialAmbiguousTarget
  );
  const [suggestedEventPlans, setSuggestedEventPlans] = useState<EventInjectionPlan[]>([]);
  const [suggestedEventWarnings, setSuggestedEventWarnings] = useState<string[]>([]);
  const [disabledEventPlanKeys, setDisabledEventPlanKeys] = useState<string[]>([]);
  const [eventAnatomyOpen, setEventAnatomyOpen] = useState(false);
  const [eventAnatomyLoading, setEventAnatomyLoading] = useState(false);
  const [eventAnatomyData, setEventAnatomyData] = useState<ContractEventAnatomyDTO | null>(null);

  const effectiveSessionId = String(selectedSessionId || defaultSessionId || sessions[0]?.id || '');
  const loadingRecords = Boolean(effectiveSessionId && loadedSessionId !== effectiveSessionId);
  const selectedSession = useMemo(
    () => (sessions ?? []).find((s) => String(s.id) === String(effectiveSessionId)),
    [sessions, effectiveSessionId]
  );

  const { options: sourceProcessOptions, source } = useMemo(
    () => resolveReplaySource(selectedSession, loadingRecords ? [] : ingressRecords, selectedSourceProcessId, defaultArchProcessId),
    [selectedSession, loadingRecords, ingressRecords, selectedSourceProcessId, defaultArchProcessId]
  );
  const effectiveSourceProcessId = source?.processId || '';
  const queryArchId = source?.archProcessId || defaultArchProcessId || '';
  // 多源批次需用入站记录选定默认源，旧批次也可能依赖记录补齐蓝图。
  const waitForSource = loadingRecords && (!queryArchId || sourceProcessOptions.length > 1);
  useEffect(() => {
    if (!open || suppliedProcesses || !effectiveSessionId || waitForSource) return;
    let active = true;
    setTargetResult(undefined);
    void listReplayTargetProcesses(queryArchId)
      .then((items) => {
        if (active) setTargetResult({ archProcessId: queryArchId, items });
      })
      .catch((err) => {
        if (active) setTargetResult({
          archProcessId: queryArchId, items: [],
          error: err instanceof Error ? err.message : '请稍后重试',
        });
      });
    return () => { active = false; };
  }, [open, suppliedProcesses, effectiveSessionId, waitForSource, queryArchId]);

  const targets = !waitForSource && targetResult?.archProcessId === queryArchId ? targetResult : undefined;
  const processes = suppliedProcesses ?? targets?.items;
  const activeSourceArchProcessId = queryArchId ||
    String(processes?.find((p) => String(p.id) === effectiveSourceProcessId)?.arch_process_id ?? '');
  const blueprintLabel = activeSourceArchProcessId ? `蓝图 #${activeSourceArchProcessId} ` : '';
  let targetPlaceholder = `${blueprintLabel}暂无可见的在线目标进程`;
  if (!effectiveSessionId) targetPlaceholder = '请先选择录制批次';
  else if (!processes) targetPlaceholder = '正在加载目标进程…';
  else if (targets?.error) targetPlaceholder = '加载目标进程失败，请重新打开弹窗重试';

  // 按源进程所属标准架构蓝图 (arch_process_id) 过滤目标环境可执行重放进程
  const targetProcessOptions = useMemo(() => {
    return (processes ?? []).filter((p) => {
      if (p.agent?.status === 'OFFLINE') return false;
      return !activeSourceArchProcessId || String(p.arch_process_id) === activeSourceArchProcessId;
    }).sort((a, b) => {
      const matchAgentA = defaultAgentId && String(a.agent_id) === String(defaultAgentId) ? 100 : 0;
      const matchAgentB = defaultAgentId && String(b.agent_id) === String(defaultAgentId) ? 100 : 0;
      const readyA = a.probe_status === 'READY' ? 20 : 0;
      const readyB = b.probe_status === 'READY' ? 20 : 0;
      return matchAgentB + readyB - (matchAgentA + readyA);
    });
  }, [processes, activeSourceArchProcessId, defaultAgentId]);

  const effectiveTargetProcessId = useMemo(() => {
    if (selectedTargetProcessId && targetProcessOptions.some((p) => String(p.id) === String(selectedTargetProcessId))) {
      return selectedTargetProcessId;
    }
    if (defaultTargetProcessId && targetProcessOptions.some((p) => String(p.id) === String(defaultTargetProcessId))) {
      return defaultTargetProcessId;
    }
    return targetProcessOptions.length === 1 ? targetProcessOptions[0].id : '';
  }, [selectedTargetProcessId, targetProcessOptions, defaultTargetProcessId]);

  const recordSeqMap = useMemo(() => {
    const map = new Map<string, number>();
    for (const r of ingressRecords) {
      if (typeof r.seq_no === 'number' && r.seq_no > 0) {
        map.set(String(r.id), r.seq_no);
      }
    }
    return map;
  }, [ingressRecords]);

  const exception = useStatefulException(
    [open, effectiveSessionId, effectiveSourceProcessId, effectiveTargetProcessId, csgAddr].join(','),
    selectedRecordIds.map(Number),
    false,
    (id) => formatRecordRef(recordSeqMap.get(String(id)), id)
  );
  const activeTargetProc = useMemo(
    () => targetProcessOptions.find((p) => String(p.id) === String(effectiveTargetProcessId)),
    [targetProcessOptions, effectiveTargetProcessId]
  );

  const visibleIngressRecords = useMemo(() => {
    if (!effectiveSourceProcessId) return ingressRecords;
    return ingressRecords.filter((r) => String(r.process_id) === effectiveSourceProcessId);
  }, [ingressRecords, effectiveSourceProcessId]);

  useEffect(() => {
    setSelectedRecordIds(visibleIngressRecords.slice(0, 5).map((r) => r.id));
  }, [visibleIngressRecords]);

  const recordsTable = useClientTable(visibleIngressRecords, {
    defaultPageSize: 15,
    resetKey: `${effectiveSessionId}-${effectiveSourceProcessId}`,
    defaultFilters: { statusFilter: 'ALL' },
    searchFields: (r) => [
      r.seq_no != null ? String(r.seq_no) : '',
      r.seq_no != null ? `#${r.seq_no}` : '',
      String(r.id),
      r.sno,
      r.service_name,
      r.operation,
    ],
    filterPredicates: {
      statusFilter: (r, val) => (val === 'OK' ? r.status_code === 0 : r.status_code !== 0),
    },
  });

  useEffect(() => {
    if (defaultSessionId) {
      setSelectedSessionId(defaultSessionId);
    } else if (sessions.length > 0) {
      setSelectedSessionId((prev) => prev || sessions[0].id);
    }
  }, [sessions, defaultSessionId]);

  useEffect(() => {
    if (defaultStrategy) {
      setCsgStrategy(defaultStrategy);
    }
  }, [defaultStrategy]);

  useEffect(() => {
    if (defaultTargetProcessId) {
      setSelectedTargetProcessId(defaultTargetProcessId);
    }
  }, [defaultTargetProcessId]);

  // 仅按录制批次加载可重放 INGRESS 记录（避免错误拿 target_process_id 去过滤 source 批次）
  useEffect(() => {
    if (!effectiveSessionId || !open) return;
    let active = true;
    setLoadedSessionId('');
    setIngressRecords([]);
    void (async () => {
      try {
        const res = await recordingApi.listRpcRecords({
          session_id: effectiveSessionId,
          direction: 'INGRESS',
          is_replayable: true,
          page_size: 100,
        });
        if (!active) return;
        setIngressRecords(res.items ?? []);
      } catch (err) {
        if (active) toast.error(err instanceof Error ? err.message : '加载批次可重放记录失败');
      } finally {
        if (active) setLoadedSessionId(effectiveSessionId);
      }
    })();
    return () => { active = false; };
  }, [effectiveSessionId, open, toast]);

  useEffect(() => {
    if (!effectiveSessionId || !open || typeof replayApi.getReplayPreflight !== 'function') {
      setPreflight(null);
      return;
    }
    let active = true;
    void replayApi
      .getReplayPreflight({
        session_id: effectiveSessionId,
        source_process_id: effectiveSourceProcessId || undefined,
        target_process_id: selectedTargetProcessId || undefined,
      })
      .then((res) => {
        if (active) setPreflight(res);
      })
      .catch(() => {
        if (active) setPreflight(null);
      });
    return () => {
      active = false;
    };
  }, [effectiveSessionId, effectiveSourceProcessId, selectedTargetProcessId, open]);

  useEffect(() => {
    if (
      !open ||
      !effectiveSessionId ||
      selectedRecordIds.length === 0 ||
      typeof eventApi.suggestSessionEventInjectionPlans !== 'function'
    ) {
      setSuggestedEventPlans([]);
      setSuggestedEventWarnings([]);
      return;
    }
    setSuggestedEventPlans([]);
    setSuggestedEventWarnings([]);
    setDisabledEventPlanKeys([]);
    let active = true;
    void eventApi
      .suggestSessionEventInjectionPlans(effectiveSessionId, selectedRecordIds)
      .then((res) => {
        if (!active) return;
        setSuggestedEventPlans(res?.plans || []);
        setSuggestedEventWarnings(res?.warnings || []);
      })
      .catch(() => {
        if (!active) return;
        setSuggestedEventPlans([]);
        setSuggestedEventWarnings(["事件推荐查询失败，请重试并核对录制回执。"]);
      });
    return () => {
      active = false;
    };
  }, [open, effectiveSessionId, selectedRecordIds]);

  const planIdentityKey = (p: EventInjectionPlan) =>
    p.idempotency_key ||
    `${p.precondition_item_id}:${p.target_record_id}:${p.topic}:${p.event_record_id ?? ''}`;

  const mergedEventPlans = useMemo(() => {
    const out: EventInjectionPlan[] = [];
    const seen = new Set<string>();
    for (const p of [...initialEventInjectionPlans, ...suggestedEventPlans]) {
      if (selectedRecordIds.length > 0 && (!selectedRecordIds.includes(String(p.target_record_id)) || !selectedRecordIds.includes(String(p.precondition_item_id)))) continue;
      const k = planIdentityKey(p);
      if (!seen.has(k)) {
        seen.add(k);
        out.push(p);
      }
    }
    return out;
  }, [initialEventInjectionPlans, selectedRecordIds, suggestedEventPlans]);

  const activeEventPlans = useMemo(
    () => mergedEventPlans.filter((p) => !disabledEventPlanKeys.includes(planIdentityKey(p))),
    [mergedEventPlans, disabledEventPlanKeys]
  );

  const targetProbeStatus = activeTargetProc?.probe_status;
  const targetUnready =
    targetProbeStatus === 'WAITING_PROC' ||
    targetProbeStatus === 'NEED_RECONNECT' ||
    targetProbeStatus === 'DISARMED';

  const hasEventPlans = activeEventPlans.length > 0;
  const recoveryHint = eventPIDRecoveryHint(activeTargetProc, hasEventPlans);

  const handleInspectEventPlan = async (plan: EventInjectionPlan) => {
    if (!plan.event_record_id || typeof eventApi.getContractEventAnatomy !== 'function') {
      return;
    }
    setEventAnatomyOpen(true);
    setEventAnatomyLoading(true);
    try {
      const dto = await eventApi.getContractEventAnatomy(plan.event_record_id, effectiveSessionId);
      setEventAnatomyData(dto);
    } catch {
      setEventAnatomyData(null);
    } finally {
      setEventAnatomyLoading(false);
    }
  };

  const localSyncEgressWarnings = useMemo(() => {
    const entries = parseSessionNoiseSummary(selectedSession?.filtered_noise_summary);
    return entries
      .filter((e) => e.direction === 'EGRESS' && e.req_type !== 'ONEWAY')
      .map(
        (e) =>
          `同步下游 ${e.service_name}${e.operation ? '.' + e.operation : ''} 在录制期被源头过滤 ${e.count} 帧，重放期间如发起该同步调用且未命中兜底 Mock 将触发 MOCK_MISS。`
      );
  }, [selectedSession]);

  const preflightWarnings = useMemo(() => {
    if (preflight?.warnings && preflight.warnings.length > 0) {
      return preflight.warnings.map((w) => w.message);
    }
    return localSyncEgressWarnings;
  }, [preflight, localSyncEgressWarnings]);

  const toggleRecord = (recId: string) => {
    setSelectedRecordIds((prev) => {
      const set = new Set(prev);
      if (set.has(recId)) set.delete(recId);
      else set.add(recId);
      return Array.from(set);
    });
  };

  const allFilteredSelected =
    recordsTable.filteredItems.length > 0 &&
    recordsTable.filteredItems.every((r) => selectedRecordIds.includes(r.id));

  const handleSelectAll = () => {
    if (allFilteredSelected) {
      const filteredSet = new Set(recordsTable.filteredItems.map((r) => r.id));
      setSelectedRecordIds((prev) => prev.filter((id) => !filteredSet.has(id)));
    } else {
      const merged = new Set(selectedRecordIds);
      for (const r of recordsTable.filteredItems) {
        merged.add(r.id);
      }
      setSelectedRecordIds(Array.from(merged));
    }
  };

  const submitCreateTask = async (explicitDialAddrOverride?: string) => {
    if (!name.trim()) {
      toast.error('请输入重放任务名称');
      return;
    }
    if (!effectiveSessionId) {
      toast.error('请选择来源录制素材');
      return;
    }
    if (!effectiveTargetProcessId) {
      toast.error('请选择同构目标业务进程');
      return;
    }
    if (selectedRecordIds.length === 0) {
      toast.error('请至少勾选一条待重放的 INGRESS 请求');
      return;
    }

    const firstRec = visibleIngressRecords.find((r) => r.id === selectedRecordIds[0]);
    const sourceProcId = effectiveSourceProcessId || firstRec?.process_id || effectiveTargetProcessId;

    const paths = extraIgnorePaths
      .split(',')
      .map((s) => s.trim())
      .filter(Boolean);

    if (!recoveryHint && targetProbeStatus && targetProbeStatus !== 'READY' && targetProbeStatus !== 'MONITORING') {
      toast.warning(`目标进程探针处于未就绪状态 (${targetProbeStatus})，请先确保宿主机进程启动并就绪`);
    }

    setSubmitting(true);
    setAmbiguousTarget(null);
    try {
      await replayApi.createReplayTask({
        name,
        session_id: effectiveSessionId,
        source_process_id: sourceProcId,
        target_process_id: effectiveTargetProcessId,
        selected_record_ids: selectedRecordIds,
        ...exception.payload(),
        extra_ignore_paths: paths,
        timeout_ms: timeoutMs,
        csg_strategy: csgStrategy,
        csg_addr: csgAddr.trim() || activeTargetProc?.csg_endpoint || undefined,
        ...(explicitDialAddrOverride ? { explicit_dial_addr: explicitDialAddrOverride } : {}),
        ...(activeEventPlans.length > 0
          ? {
              event_injection_plans: activeEventPlans,
            }
          : {}),
      });
      toast.success('同构重放任务已创建并进入调度队列');
      onSuccess();
      onClose();
    } catch (err: unknown) {
      const ambig = extractAmbiguousTargetPayload(err);
      if (ambig) {
        setAmbiguousTarget(ambig);
        toast.warning('检测到多实例目标歧义 (409 AMBIGUOUS_TARGET)，请在下方选择候选实例一键重试');
        return;
      }
      const errMsg = err instanceof Error ? err.message : String(err);
      if (errMsg.includes('CSG_SERVICE_ALREADY_PUBLISHED')) {
        toast.error(`CSG PUB_STUB 预检冲突 (409): 现网 CSG 已存在目标服务实例 (${errMsg})`);
      } else if (errMsg.includes('PROCESS_NOT_ARMED')) {
        toast.error(`探针尚未布防待命 (409 PROCESS_NOT_ARMED): 请先在「Agent 与进程」为目标进程启用 ARMED 待命 (${errMsg})`);
      } else if (errMsg.includes('CSG_DATAPLANE_MESH_UNSUPPORTED')) {
        toast.error(`目标服务仅发布 dophi_mesh://，请确认目标进程已启用 TCP 监听 (${errMsg})`);
      } else if (errMsg.includes('409') || errMsg.includes('WAITING_PROC') || errMsg.includes('NEED_RECONNECT')) {
        toast.error(`启动被拒绝 (409): 目标业务进程探针未就绪 (${errMsg})，请检查宿主机进程与网络连接`);
      } else {
        toast.error(errMsg || '创建重放任务失败');
      }
    } finally {
      setSubmitting(false);
    }
  };

  const handleSubmit = async () => {
    await submitCreateTask();
  };

  return (
    <>
    <Modal
      open={open}
      onClose={onClose}
      title="创建跨 Agent 同构离线重放任务"
      width="lg"
      footer={
        <div className="code-modal-footer">
          <button type="button" className="code-btn code-btn--secondary" onClick={onClose} disabled={submitting}>
            取消
          </button>
          <button
            type="button"
            className="code-btn code-btn--primary"
            onClick={() => void handleSubmit()}
            disabled={
              submitting ||
              loadingRecords ||
              !activeTargetProc
            }
          >
            {submitting ? '排他加锁下发中...' : '启动同构重放与双层断言'}
          </button>
        </div>
      }
    >
      <div className="code-form">
        <div className="code-form-item">
          <label className="code-form-label">任务名称:</label>
          <input
            type="text"
            className="code-input"
            value={name}
            onChange={(e) => setName(e.target.value)}
            placeholder="如 订单中枢回归测试_01"
          />
        </div>

        <div className="code-form-item">
          <label className="code-form-label">来源录制素材 (session_id):</label>
          <select
            className="code-select"
            value={effectiveSessionId}
            onChange={(e) => {
              setSelectedSessionId(e.target.value);
              setSelectedSourceProcessId('');
            }}
          >
            {(sessions ?? []).map((s) => (
              <option key={s.id} value={s.id}>
                {s.name} ({s.session_no}) [{s.scope}]
              </option>
            ))}
          </select>
        </div>

        <div className="code-form-grid-2">
          <div className="code-form-item">
            <label className="code-form-label">源录制进程 (source_process_id):</label>
            <select
              className="code-select"
              data-testid="select-source-process"
              value={effectiveSourceProcessId}
              onChange={(e) => {
                setSelectedSourceProcessId(e.target.value);
                setSelectedTargetProcessId('');
              }}
            >
              {sourceProcessOptions.length === 0 ? (
                <option value="">全部入站录制进程 (按记录自动识别)</option>
              ) : (
                sourceProcessOptions.map((opt) => (
                  <option key={opt.processId} value={opt.processId}>
                    {opt.name} (#{opt.processId}{opt.archProcessId ? ` · 蓝图:${opt.archProcessId}` : ''})
                  </option>
                ))
              )}
            </select>
          </div>

          <div className="code-form-item">
            <label className="code-form-label">重放同构目标运行进程 (target_process_id):</label>
            <select
              className="code-select"
              data-testid="select-target-process"
              value={effectiveTargetProcessId}
              disabled={!targetProcessOptions.length}
              onChange={(e) => {
                const nextId = e.target.value;
                setSelectedTargetProcessId(nextId);
                const nextProc = targetProcessOptions.find((item) => String(item.id) === String(nextId));
                setCsgAddr(nextProc?.csg_endpoint || '');
              }}
            >
              {targetProcessOptions.length > 1 && <option value="">请选择目标进程</option>}
              {!targetProcessOptions.length && <option value="">{targetPlaceholder}</option>}
              {targetProcessOptions.map((p) => {
                const portVal = Number(p.effective_listen_port ?? p.listen_port ?? 0);
                return (
                  <option key={p.id} value={p.id}>
                    {p.name} (Port: {portVal})
                    {p.csg_endpoint ? ` [环境: ${p.csg_endpoint}]` : ''}
                    {p.agent?.name ? ` [${p.agent.name}]` : ''}
                    {p.probe_status ? ` · ${p.probe_status}` : ''}
                  </option>
                );
              })}
            </select>
            {targets?.error && <div role="alert" className="code-text-xs">{targets.error}</div>}
          </div>
        </div>

        {preflightWarnings.length > 0 && (
          <div
            className="code-alert-banner code-alert-banner--warning"
            data-testid="replay-noise-preflight-alert"
            style={{ flexDirection: 'column', alignItems: 'flex-start', gap: '6px' }}
          >
            <strong>重放预检提示</strong>
            <ul style={{ margin: 0, paddingLeft: '18px', fontSize: '12px' }}>
              {preflightWarnings.slice(0, 5).map((w, idx) => (
                <li key={idx}>{w}</li>
              ))}
            </ul>
          </div>
        )}

        <div
          className="code-alert-banner code-alert-banner--info"
          data-testid="replay-stateful-advisory"
          style={{ fontSize: '12px' }}
        >
          <span>
            {preflight && preflight.infra_mock_count > 0
              ? `当前产品已配置 ${preflight.infra_mock_count} 条产品级公共兜底 Mock（INFRA_FALLBACK_HIT 可复用）。`
              : ''}
            {preflight?.stateful_replay_note ||
              '提示：单进程 Mock 仅隔离下游 CROS RPC，不隔离被测进程自身的内存状态机与内部副作用，严禁指向生产或共享活体进程；若接口依赖共享内存（如 PSSAF）等非 RPC 进程间异步推送，单进程网络层 Mock 无法触发回调，即使串行整链重放也会超时。'}
          </span>
        </div>

        {targetUnready && activeTargetProc && (
          <div
            className="code-alert-banner code-alert-banner--warning"
            data-testid="probe-readiness-alert"
            style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: '12px' }}
          >
            <span>
              目标进程 <strong>{activeTargetProc.name}</strong> 当前探针状态为{' '}
              <strong>{targetProbeStatus}</strong>
              {recoveryHint ? <>。{recoveryHint}</> : <>，直接发起可能返回 <code>409</code>。</>}
            </span>
            <ModuleLink to="/agents" className="code-btn code-btn--secondary code-btn--xs" onClick={onClose}>
              前往 Agent 与进程就绪检查
            </ModuleLink>
          </div>
        )}

        {exception.control}
        {(mergedEventPlans.length > 0 || suggestedEventWarnings.length > 0) && (
          <div className="code-form-item" style={{ gap: '8px' }} data-testid="replay-event-injection-section">
            <div
              className="code-p-sm"
              style={{
                borderRadius: '6px',
                border: '1px solid var(--color-border-primary)',
                background: 'var(--color-bg-secondary)',
                padding: '10px 12px',
              }}
            >
              <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: '6px' }}>
                <strong style={{ fontSize: '13px' }}>
                  {`⚡ 契约事件注入计划 (已选 ${activeEventPlans.length} / ${mergedEventPlans.length} 条)`}
                </strong>
                <span className="code-text-xs code-color-muted">前置 RPC 完成并激活目标作用域后自动触发注入</span>
              </div>

              {suggestedEventWarnings.length > 0 && (
                <div className="code-alert-banner code-alert-banner--warning code-mb-xs" style={{ fontSize: '12px' }}>
                  <ul style={{ margin: 0, paddingLeft: '16px' }}>
                    {suggestedEventWarnings.map((w, i) => (
                      <li key={i}>{w}</li>
                    ))}
                  </ul>
                </div>
              )}

              {mergedEventPlans.map((plan) => {
                const key = planIdentityKey(plan);
                const checked = !disabledEventPlanKeys.includes(key);
                return (
                  <div
                    key={key}
                    style={{
                      display: 'flex',
                      justifyContent: 'space-between',
                      alignItems: 'center',
                      gap: '8px',
                      padding: '4px 0',
                      fontSize: '12px',
                    }}
                  >
                    <label style={{ display: 'flex', alignItems: 'center', gap: '8px', cursor: 'pointer' }}>
                      <input
                        type="checkbox"
                        checked={checked}
                        onChange={() => {
                          setDisabledEventPlanKeys((prev) =>
                            prev.includes(key) ? prev.filter((k) => k !== key) : [...prev, key]
                          );
                        }}
                      />
                      <strong className="code-font-mono">{plan.topic}</strong>
                      <span className="code-color-muted">
                        {formatEventAnchorPair(plan.precondition_item_id, plan.target_record_id, recordSeqMap)}
                      </span>
                      {plan.correlation_field && (
                        <span className="code-badge code-badge--info code-font-mono">
                          {`${plan.correlation_field} @ +${plan.correlation_offset}`}
                        </span>
                      )}
                    </label>
                    {plan.event_record_id && (
                      <button
                        type="button"
                        className="code-btn code-btn--secondary code-btn--xs"
                        onClick={() => void handleInspectEventPlan(plan)}
                      >
                        事件解剖
                      </button>
                    )}
                  </div>
                );
              })}
            </div>
            {hasEventPlans && <p>执行前按目标租户核实注入策略与通道，共 {activeEventPlans.length} 条事件。</p>}
          </div>
        )}

        {/* 勾选待重放的入站请求列表 */}
        <div className="code-form-item">
          <div className="code-form-label-row">
            <label className="code-form-label">
              勾选待重放的 INGRESS 请求 (已选 {selectedRecordIds.length} 条，已过滤截断帧与非重放帧):
            </label>
            <button type="button" className="code-btn-text code-text-xs" onClick={handleSelectAll}>
              {allFilteredSelected ? '取消全选当前筛选' : `全选当前筛选 (${recordsTable.filteredTotal})`}
            </button>
          </div>

          {loadingRecords ? (
            <div className="code-tpl-loading-screen">正在加载入站请求...</div>
          ) : visibleIngressRecords.length === 0 ? (
            <div className="code-empty-pane code-p-sm">当前批次/源进程无可用 INGRESS 请求</div>
          ) : (
            <>
              <TableToolbar
                compact
                search={recordsTable.search}
                onSearchChange={recordsTable.setSearch}
                searchPlaceholder="搜索捕获序号 (#seq)、记录 ID、流水号 SNO、服务契约或调用方法..."
                filters={[
                  {
                    key: 'statusFilter',
                    ariaLabel: '按状态码过滤',
                    value: recordsTable.filters.statusFilter,
                    onChange: (val) => recordsTable.setFilter('statusFilter', val),
                    options: [
                      { value: 'ALL', label: '全部状态码' },
                      { value: 'OK', label: '仅正常 (0)' },
                      { value: 'ERR', label: '仅异常 (非0)' },
                    ],
                  },
                ]}
                totalCount={recordsTable.totalItems}
                filteredCount={recordsTable.filteredTotal}
                hasActiveFilter={recordsTable.hasActiveFilter}
                onReset={recordsTable.resetFilters}
              />
              <div className="code-table-wrapper code-scroll-area-sm">
                <table className="code-table code-table--compact">
                  <thead>
                    <tr>
                      <th style={{ width: 40 }}>勾选</th>
                      <th>捕获序号 / 调用方法</th>
                      <th>服务契约</th>
                      <th>流水号 (SNO)</th>
                      <th>原始耗时</th>
                      <th>状态码</th>
                    </tr>
                  </thead>
                  <tbody>
                    {recordsTable.pageItems.length === 0 ? (
                      <tr>
                        <td colSpan={6} className="code-table-empty">
                          当前筛选条件下无匹配的 INGRESS 请求
                        </td>
                      </tr>
                    ) : (
                      recordsTable.pageItems.map((r) => {
                        const checked = selectedRecordIds.includes(r.id);
                        const seqTitle = `记录 ID: ${r.id}${r.seq_no ? ` · 捕获序号 #${r.seq_no}` : ''}`;
                        return (
                          <tr key={r.id}>
                            <td>
                              <input
                                type="checkbox"
                                checked={checked}
                                onChange={() => toggleRecord(r.id)}
                              />
                            </td>
                            <td className="code-font-mono" title={seqTitle}>
                              <div>{`${formatRecordPrimarySeq(r.seq_no, r.id)} · ${r.operation}`}</div>
                              <div className="code-text-xs code-color-muted">{`ID:${r.id}`}</div>
                            </td>
                            <td className="code-font-mono code-color-primary">{r.service_name}</td>
                            <td className="code-font-mono code-color-muted">{r.sno}</td>
                            <td className="code-font-mono">{r.latency_us} μs</td>
                            <td>
                              <span className={`code-font-mono ${r.status_code === 0 ? 'code-color-success' : 'code-color-danger'}`}>
                                {r.status_code}
                              </span>
                            </td>
                          </tr>
                        );
                      })
                    )}
                  </tbody>
                </table>
              </div>
              <Pagination {...recordsTable.paginationProps} />
            </>
          )}
        </div>

        <div className="code-form-grid-2">
          <div className="code-form-item">
            <label className="code-form-label">临时额外忽略字段路径 (diff_ignore_paths):</label>
            <input
              type="text"
              className="code-input"
              value={extraIgnorePaths}
              onChange={(e) => setExtraIgnorePaths(e.target.value)}
              placeholder="如 header.client_time, items[*].id"
            />
          </div>
          <div className="code-form-item">
            <label className="code-form-label">单请求超时时间 (ms):</label>
            <input
              type="number"
              className="code-input"
              value={timeoutMs}
              onChange={(e) => setTimeoutMs(Number(e.target.value))}
            />
          </div>
          <div className="code-form-item">
            <label className="code-form-label">CSG 控制面仿真策略:</label>
            <select
              className="code-select"
              data-testid="select-csg-strategy"
              value={csgStrategy}
              onChange={(e) => setCsgStrategy(e.target.value as CSGReplayStrategy)}
            >
              <option value="PASSTHROUGH">PASSTHROUGH（默认直通 · 含运行时 CSG SUB 寻址）</option>
              <option value="CLIENT_INJECT">CLIENT_INJECT（CSG SUB 实时解析实测端口）</option>
              <option value="PUB_STUB">PUB_STUB（无在线依赖时注册桩 · Sub==0 门禁）</option>
              <option value="MOCK_SERVER">MOCK_SERVER（进程内孤岛沙箱 · 真实 CSG 零接触）</option>
            </select>
          </div>
          <div className="code-form-item">
            <AgentEnvironmentSelect
              agentId={activeTargetProc?.agent_id}
              archProcessId={activeTargetProc?.arch_process_id ?? undefined}
              value={csgAddr || activeTargetProc?.csg_endpoint || ''}
              onChange={setCsgAddr}
              selectTestId="select-replay-csg-env"
              manualInputTestId="input-csg-addr"
              label="目标运行环境 (CSG 控制面端点 csg_addr):"
            />
          </div>
        </div>

        <AmbiguousTargetCandidatePicker
          payload={ambiguousTarget}
          submitting={submitting}
          onPickCandidate={(_cand, dialAddr) => void submitCreateTask(dialAddr)}
          onDismiss={() => setAmbiguousTarget(null)}
          testIdPrefix="ambiguous-target-picker"
        />
      </div>
    </Modal>
    <EventAnatomyDrawer
      open={eventAnatomyOpen}
      onClose={() => setEventAnatomyOpen(false)}
      data={eventAnatomyData}
      loading={eventAnatomyLoading}
    />
    </>
  );
};

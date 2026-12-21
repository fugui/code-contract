import { useStatefulException } from '../StatefulException';
import React, { useEffect, useState } from 'react';
import { Play, AlertCircle } from 'lucide-react';
import { Modal } from '@code/common';
import type {
  Agent,
  AmbiguousTargetErrorPayload,
  CSGReplayStrategy,
  GoldenSuite,
  Process,
  ReplayTask,
} from '../../types';
import { eventPIDRecoveryHint, extractAmbiguousTargetPayload } from '../../types';
import { executeGoldenSuite, fetchGoldenSuite } from '../../api/golden_suite';
import { AgentEnvironmentSelect } from '../../components/AgentEnvironmentSelect';
import { AmbiguousTargetCandidatePicker } from '../../components/AmbiguousTargetCandidatePicker';
import { useToast } from '../../utils/toast';

interface GoldenSuiteExecuteModalProps {
  open: boolean;
  onClose: () => void;
  suite: GoldenSuite | null;
  allAgents: Agent[];
  allProcesses: Process[];
  onExecuted?: (task: ReplayTask) => void;
  initialAmbiguousTarget?: AmbiguousTargetErrorPayload | null;
}

export const GoldenSuiteExecuteModal: React.FC<GoldenSuiteExecuteModalProps> = ({
  open,
  onClose,
  suite,
  allAgents,
  allProcesses,
  onExecuted,
  initialAmbiguousTarget = null,
}) => {
  const toast = useToast();
  const [selectedAgentId, setSelectedAgentId] = useState<string | number | undefined>();
  const [timeoutMs, setTimeoutMs] = useState<number>(30000);
  const [csgStrategy, setCsgStrategy] = useState<CSGReplayStrategy>('PASSTHROUGH');
  const [csgAddr, setCsgAddr] = useState<string>('');
  const [submitting, setSubmitting] = useState<boolean>(false);
  const [ambiguousTarget, setAmbiguousTarget] = useState<AmbiguousTargetErrorPayload | null>(
    initialAmbiguousTarget
  );

  // 筛选出挂载了该套件标准架构进程的候选 Agent (安全兼容 number/string)
  const matchingProcesses = allProcesses.filter(
    (p) => p.arch_process_id != null && String(p.arch_process_id) === String(suite?.arch_process_id)
  );
  const candidateAgentIds = new Set(matchingProcesses.map((p) => String(p.agent_id)));
  const candidateAgents = allAgents.filter((a) => candidateAgentIds.has(String(a.id)));
  const idle = candidateAgents.filter(a => a.status === 'ONLINE' && !a.lease_type);
  const defaultAgentId = idle.length === 1 ? idle[0].id : candidateAgents.length === 1 ? candidateAgents[0].id : undefined;
  const activeAgentId = selectedAgentId ?? defaultAgentId;
  const [loadedItems, setLoadedItems] = useState<{ suiteId: number; items: NonNullable<GoldenSuite['items']> }>();
  const suiteId = suite?.id;
  useEffect(() => {
    setLoadedItems(undefined);
    if (!open || !suiteId || suite?.items) return;
    let active = true;
    fetchGoldenSuite(suiteId).then(({ items }) => {
      if (active) setLoadedItems({ suiteId, items });
    }).catch(() => {
      if (active) toast.warning('无法加载套件条目，本次无法选择单次例外');
    });
    return () => { active = false; };
  }, [open, suiteId, suite?.items, toast]);
  const activeItems = (suite?.items ?? (loadedItems?.suiteId === suiteId ? loadedItems?.items : undefined) ?? []).filter((it) => it.item_status === 'ACTIVE');
  const activeIds = activeItems.map(it => it.id);
  const topics = activeItems.flatMap(it => it.event_injection_plans?.map(plan => plan.topic) ?? []);
  const exception = useStatefulException(
    [open, suiteId, activeAgentId, csgAddr].join(','),
    activeIds,
    false,
    (id) => {
      const it = activeItems.find((x) => x.id === id);
      return it ? `用例 #${it.order_no} (ID:${id})` : `条目 ID:${id}`;
    }
  );
  const activeTargetProc =
    matchingProcesses.find(
      (p) =>
        String(p.agent_id) === String(activeAgentId) &&
        csgAddr.trim() !== '' &&
        (p.csg_endpoint || '') === csgAddr.trim()
    ) ||
    matchingProcesses.find((p) => String(p.agent_id) === String(activeAgentId) && !(p.csg_endpoint || '')) ||
    matchingProcesses.find((p) => String(p.agent_id) === String(activeAgentId));
  const activeProbeStatus = activeTargetProc?.probe_status;
  const isProbeUnready =
    activeProbeStatus === 'WAITING_PROC' ||
    activeProbeStatus === 'NEED_RECONNECT' ||
    activeProbeStatus === 'DISARMED' ||
    activeProbeStatus === 'OFFLINE';

  useEffect(() => {
    if (open) {
      setCsgAddr('');
      setSelectedAgentId(defaultAgentId);
    }
  }, [open, defaultAgentId, suiteId]);

  if (!open || !suite) return null;

  const submitExecution = async (explicitDialAddrOverride?: string) => {
    if (!activeAgentId) {
      toast.error('请选择执行回归的目标环境 Agent');
      return;
    }

    if (!csgAddr.trim() && matchingProcesses.filter(p => String(p.agent_id) === String(activeAgentId)).length > 1) {
      toast.error('此宿主机有多个目标，请选择运行环境');
      return;
    }
    setSubmitting(true);
    setAmbiguousTarget(null);
    try {
      const task = await executeGoldenSuite(suite.id, {
        env_agent_id: Number(activeAgentId),
        ...exception.payload(),
        timeout_ms: timeoutMs,
        csg_strategy: csgStrategy,
        csg_addr: csgAddr.trim() || undefined,
        ...(explicitDialAddrOverride ? { explicit_dial_addr: explicitDialAddrOverride } : {}),
      });

      toast.success(
        `⚡ 成功下发黄金套件脱机回归任务 [${task.task_no}]！可在「重放与回归」查看进度。`
      );
      if (onExecuted) {
        onExecuted(task);
      }
      onClose();
    } catch (err) {
      const ambig = extractAmbiguousTargetPayload(err);
      if (ambig) {
        setAmbiguousTarget(ambig);
        toast.warning('检测到多实例目标歧义 (409 AMBIGUOUS_TARGET)，请在下方选择候选实例一键重试');
        return;
      }
      toast.error(err instanceof Error ? err.message : '下发脱机回归失败');
    } finally {
      setSubmitting(false);
    }
  };

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    await submitExecution();
  };

  return (
    <Modal
      open={open}
      onClose={onClose}
      width={520}
      destroyOnClose
      testId="golden-suite-execute-modal"
      bodyStyle={{ padding: '20px' }}
      title={
        <div style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
          <Play size={18} color="var(--color-primary)" />
          <span>发起黄金契约套件脱机回归</span>
        </div>
      }
    >
      <form onSubmit={handleSubmit}>
          <div
            style={{
              padding: '10px 14px',
              backgroundColor: 'var(--color-bg-secondary)',
              borderRadius: '6px',
              border: '1px solid var(--color-border)',
              marginBottom: '16px',
            }}
          >
            <div style={{ fontSize: '13px', fontWeight: 600, marginBottom: '4px' }}>
              [{suite.code}] {suite.name}
            </div>
            <div style={{ fontSize: '12px', color: 'var(--color-text-secondary)' }}>
              守护标准进程: <strong>{suite.arch_process?.name || `ID:${suite.arch_process_id}`}</strong> | 基线用例数: <strong>{suite.item_count}</strong>
            </div>
          </div>

          {candidateAgents.length === 0 ? (
            <div
              style={{
                padding: '14px',
                backgroundColor: 'var(--color-warning-bg)',
                border: '1px solid var(--color-warning-border)',
                borderRadius: '6px',
                color: 'var(--color-warning-text, var(--color-warning))',
                fontSize: '12px',
                display: 'flex',
                gap: '8px',
                alignItems: 'flex-start',
                marginBottom: '16px',
              }}
            >
              <AlertCircle size={16} style={{ marginTop: '2px', flexShrink: 0 }} />
              <div>
                暂无可执行该套件的环境 Agent！当前没有 Agent 挂载该套件对应的标准架构进程 [
                {suite.arch_process?.name}]。请先在 <strong>Agent 与进程</strong> 模块完成同构挂载。
              </div>
            </div>
          ) : (
            <div style={{ display: 'flex', flexDirection: 'column', gap: '14px' }}>
              {topics.length > 0 && <p>本次注入 {topics.length} 条事件，主题为 {[...new Set(topics)].join('、')}。执行前核实租户及通道。</p>}
              {exception.control}
              <div>
                <label style={{ display: 'block', fontSize: '12px', fontWeight: 500, marginBottom: '4px' }}>
                  目标执行环境 Agent <span style={{ color: 'var(--color-danger)' }}>*</span>
                </label>
                <select
                  value={activeAgentId ?? ''}
                  onChange={(e) => {
                    setSelectedAgentId(Number(e.target.value));
                    setCsgAddr('');
                  }}
                  style={{
                    width: '100%',
                    padding: '8px 10px',
                    fontSize: '13px',
                    borderRadius: '4px',
                    border: '1px solid var(--color-border)',
                    backgroundColor: 'var(--color-bg-primary)',
                    color: 'var(--color-text-primary)',
                  }}
                  data-testid="select-execute-agent"
                >
                  {!defaultAgentId && <option value="">请选择目标环境</option>}
                  {candidateAgents.map((a) => (
                    <option key={a.id} value={a.id}>
                      [{a.scope}] {a.name} ({a.endpoint}) - {a.status}
                    </option>
                  ))}
                </select>
              </div>

              {isProbeUnready && (
                <div
                  data-testid="suite-probe-readiness-alert"
                  className="code-alert-banner code-alert-banner--warning"
                  style={{ fontSize: '12px' }}
                >
                  目标进程 [{activeTargetProc?.name || suite.arch_process?.name}] 探针处于{' '}
                  <strong>{activeProbeStatus}</strong> 状态。
                  {eventPIDRecoveryHint(activeTargetProc, topics.length > 0) || '请在执行前确认宿主机进程已就绪或重启恢复待命。'}
                </div>
              )}

              <div>
                <label style={{ display: 'block', fontSize: '12px', fontWeight: 500, marginBottom: '4px' }}>
                  单请求注入等待超时 (毫秒)
                </label>
                <input
                  type="number"
                  value={timeoutMs}
                  onChange={(e) => setTimeoutMs(Number(e.target.value))}
                  min={1000}
                  max={120000}
                  step={1000}
                  style={{
                    width: '100%',
                    padding: '7px 10px',
                    fontSize: '13px',
                    borderRadius: '4px',
                    border: '1px solid var(--color-border)',
                    backgroundColor: 'var(--color-bg-primary)',
                    color: 'var(--color-text-primary)',
                  }}
                />
              </div>

              <div>
                <label style={{ display: 'block', fontSize: '12px', fontWeight: 500, marginBottom: '4px' }}>
                  CSG 控制面仿真策略 (可选)
                </label>
                <select
                  data-testid="select-suite-csg-strategy"
                  value={csgStrategy}
                  onChange={(e) => setCsgStrategy(e.target.value as CSGReplayStrategy)}
                  style={{
                    width: '100%',
                    padding: '7px 10px',
                    fontSize: '13px',
                    borderRadius: '4px',
                    border: '1px solid var(--color-border)',
                    backgroundColor: 'var(--color-bg-primary)',
                    color: 'var(--color-text-primary)',
                  }}
                >
                  <option value="PASSTHROUGH">PASSTHROUGH（默认直通 · 含运行时 CSG SUB 寻址）</option>
                  <option value="CLIENT_INJECT">CLIENT_INJECT（CSG SUB 实时寻址注入）</option>
                  <option value="PUB_STUB">PUB_STUB（下游空缺注册桩 · Sub==0 门禁）</option>
                  <option value="MOCK_SERVER">MOCK_SERVER（进程内全隔离沙箱）</option>
                </select>
              </div>

              <AgentEnvironmentSelect
                key={activeAgentId}
                agentId={activeAgentId}
                archProcessId={suite.arch_process_id}
                value={csgAddr}
                onChange={setCsgAddr}
                selectTestId="select-suite-csg-env"
                manualInputTestId="input-suite-csg-addr"
                label="目标运行环境 (CSG 控制面端点 csg_addr，经主控代理)"
              />

              <AmbiguousTargetCandidatePicker
                payload={ambiguousTarget}
                submitting={submitting}
                onPickCandidate={(_cand, dialAddr) => void submitExecution(dialAddr)}
                onDismiss={() => setAmbiguousTarget(null)}
                testIdPrefix="ambiguous-target-picker"
              />

              <div
                style={{
                  padding: '8px 12px',
                  backgroundColor: 'var(--color-info-bg)',
                  border: '1px solid var(--color-info-border)',
                  borderRadius: '4px',
                  fontSize: '12px',
                  color: 'var(--color-primary)',
                }}
              >
                💡 <strong>排他租约保护预检</strong>：下发回归时主控将向该 Agent 申请 REPLAY 排他租约，若目标 Agent 当前被其他录制或重放会话占用，系统将自动拦截并返回冲突提示。
              </div>
            </div>
          )}

          <div
            style={{
              marginTop: '20px',
              display: 'flex',
              justifyContent: 'flex-end',
              gap: '10px',
            }}
          >
            <button
              type="button"
              onClick={onClose}
              className="code-btn code-btn-secondary"
              style={{ padding: '6px 14px', fontSize: '13px' }}
            >
              取消
            </button>
            <button
              type="submit"
              disabled={submitting || candidateAgents.length === 0}
              className="code-btn code-btn--primary"
              style={{
                display: 'inline-flex',
                alignItems: 'center',
                gap: '6px',
              }}
              data-testid="btn-confirm-execute-suite"
            >
              <Play size={14} />
              {submitting ? '正在下发...' : '立即脱机回归'}
            </button>
          </div>
        </form>
    </Modal>
  );
};

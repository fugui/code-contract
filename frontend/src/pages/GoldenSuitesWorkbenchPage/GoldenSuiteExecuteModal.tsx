import React, { useEffect, useState } from 'react';
import { Play, AlertCircle } from 'lucide-react';
import { Modal } from '@code/common';
import type { Agent, CSGReplayStrategy, GoldenSuite, Process, ReplayTask } from '../../types';
import { executeGoldenSuite } from '../../api/golden_suite';
import { useToast } from '../../utils/toast';

interface GoldenSuiteExecuteModalProps {
  open: boolean;
  onClose: () => void;
  suite: GoldenSuite | null;
  allAgents: Agent[];
  allProcesses: Process[];
  onExecuted?: (task: ReplayTask) => void;
}

export const GoldenSuiteExecuteModal: React.FC<GoldenSuiteExecuteModalProps> = ({
  open,
  onClose,
  suite,
  allAgents,
  allProcesses,
  onExecuted,
}) => {
  const toast = useToast();
  const [selectedAgentId, setSelectedAgentId] = useState<string | number | undefined>();
  const [timeoutMs, setTimeoutMs] = useState<number>(30000);
  const [csgStrategy, setCsgStrategy] = useState<CSGReplayStrategy>('PASSTHROUGH');
  const [csgAddr, setCsgAddr] = useState<string>('');
  const [submitting, setSubmitting] = useState<boolean>(false);

  // 筛选出挂载了该套件标准架构进程的候选 Agent (安全兼容 number/string)
  const matchingProcesses = allProcesses.filter(
    (p) => p.arch_process_id != null && String(p.arch_process_id) === String(suite?.arch_process_id)
  );
  const candidateAgentIds = new Set(matchingProcesses.map((p) => String(p.agent_id)));
  const candidateAgents = allAgents.filter((a) => candidateAgentIds.has(String(a.id)));
  const defaultAgentId = candidateAgents[0]?.id;
  const activeAgentId = selectedAgentId ?? defaultAgentId;
  const activeTargetProc = matchingProcesses.find((p) => String(p.agent_id) === String(activeAgentId));
  const activeProbeStatus = activeTargetProc?.probe_status;
  const isProbeUnready =
    activeProbeStatus === 'WAITING_PROC' ||
    activeProbeStatus === 'NEED_RECONNECT' ||
    activeProbeStatus === 'DISARMED' ||
    activeProbeStatus === 'OFFLINE';

  useEffect(() => {
    if (open && defaultAgentId) {
      setSelectedAgentId(defaultAgentId);
    }
  }, [open, defaultAgentId]);

  if (!open || !suite) return null;

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!activeAgentId) {
      toast.error('请选择执行回归的目标环境 Agent');
      return;
    }

    setSubmitting(true);
    try {
      const task = await executeGoldenSuite(suite.id, {
        env_agent_id: Number(activeAgentId),
        timeout_ms: timeoutMs,
        csg_strategy: csgStrategy,
        csg_addr: csgAddr.trim() || undefined,
      });

      toast.success(
        `⚡ 成功下发黄金套件脱机回归任务 [${task.task_no}]！可在防劣化回归台透视进度。`
      );
      if (onExecuted) {
        onExecuted(task);
      }
      onClose();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '下发脱机回归失败');
    } finally {
      setSubmitting(false);
    }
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
              <div>
                <label style={{ display: 'block', fontSize: '12px', fontWeight: 500, marginBottom: '4px' }}>
                  目标执行环境 Agent <span style={{ color: 'var(--color-danger)' }}>*</span>
                </label>
                <select
                  value={activeAgentId}
                  onChange={(e) => setSelectedAgentId(Number(e.target.value))}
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
                  <strong>{activeProbeStatus}</strong> 状态，请在执行前确认宿主机进程已就绪或重启恢复待命。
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
                  <option value="PASSTHROUGH">PASSTHROUGH（默认直通）</option>
                  <option value="CLIENT_INJECT">CLIENT_INJECT（Sub 动态寻址）</option>
                  <option value="PUB_STUB">PUB_STUB（下游空缺注册桩 · Sub==0 门禁）</option>
                  <option value="MOCK_SERVER">MOCK_SERVER（进程内全隔离沙箱）</option>
                </select>
              </div>

              <div>
                <label style={{ display: 'block', fontSize: '12px', fontWeight: 500, marginBottom: '4px' }}>
                  可选 CSG dlink 地址 (csg_addr)
                </label>
                <input
                  type="text"
                  data-testid="input-suite-csg-addr"
                  value={csgAddr}
                  onChange={(e) => setCsgAddr(e.target.value)}
                  placeholder="留空自动探测 (如 127.0.0.1:31806)"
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

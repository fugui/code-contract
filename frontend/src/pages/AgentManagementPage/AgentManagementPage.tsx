import React, { useCallback, useEffect, useMemo, useState } from 'react';
import { useSearchParams } from 'react-router-dom';
import { Modal, Pagination, TableToolbar, useClientTable } from '@code/common';
import { useUrlPagination } from '../../hooks/useUrlPagination';
import { useToast } from '../../utils/toast';
import { useModuleUser } from '../../context/ModuleUserContext';
import { ContractVersionSelect } from '../../components/ContractVersionSelect';
import { useProductContext } from '../../context/ProductContext';
import * as agentApi from '../../api/agent';
import type {
  Agent,
  AgentEnvDriftEvent,
  AgentEnvHealthStatus,
  AgentEnvironment,
  Process,
} from '../../types';
import { isMeshTransportProcess } from '../../types';
import { useModuleNavigate } from '../../hooks/useModulePath';
import { AgentScopeTabs, AgentScopeType } from './AgentScopeTabs';
import { AgentInstallGuidePane } from './AgentInstallGuidePane';
import { AgentLeaseStatusBadge } from './AgentLeaseStatusBadge';
import { AgentProcessMountDrawer } from './AgentProcessMountDrawer';
import { EventInjectionGrantsModal } from './EventInjectionGrantsModal';

export interface AgentManagementPageProps {
  initialAgent?: Agent | null;
  initialProcesses?: Process[];
  initialEnvironments?: AgentEnvironment[];
  initialDriftEvents?: AgentEnvDriftEvent[];
}

const ENV_HEALTH_META: Record<
  AgentEnvHealthStatus,
  { label: string; colorVar: string; bgVar: string }
> = {
  HEALTHY: {
    label: '健康 HEALTHY',
    colorVar: 'var(--color-success)',
    bgVar: 'var(--color-success-bg)',
  },
  DRIFTED: {
    label: '存在漂移 DRIFTED',
    colorVar: 'var(--color-warning)',
    bgVar: 'var(--color-warning-bg)',
  },
  DEGRADED: {
    label: '状态退化 DEGRADED',
    colorVar: 'var(--color-danger)',
    bgVar: 'var(--color-danger-bg)',
  },
  OFFLINE: {
    label: '离线 OFFLINE',
    colorVar: 'var(--color-text-secondary)',
    bgVar: 'var(--color-bg-secondary)',
  },
};

const DRIFT_EVENT_META: Record<string, { label: string; badgeClass: string }> = {
  DIAL_TARGET_ADAPTED: { label: '自动适配', badgeClass: 'code-badge code-badge--warning' },
  DIAL_TARGET_DRIFT: { label: '门禁漂移拦截', badgeClass: 'code-badge code-badge--danger' },
  PORT_DRIFT: { label: '端口漂移', badgeClass: 'code-badge code-badge--warning' },
  PROCESS_STALE: { label: '进程失联', badgeClass: 'code-badge code-badge--secondary' },
};

export const AgentManagementPage: React.FC<AgentManagementPageProps> = ({
  initialAgent = null,
  initialProcesses = [],
  initialEnvironments = [],
  initialDriftEvents = [],
}) => {
  const navigate = useModuleNavigate();
  const [searchParams, setSearchParams] = useSearchParams();
  const { user } = useModuleUser();
  const { activeProduct, activeProductId } = useProductContext();
  const toast = useToast();
  const isAdmin = Boolean(user?.is_module_admin || user?.is_super_admin);

  const rawScope = searchParams.get('scope');
  const scopeParam: AgentScopeType =
    rawScope === 'PRIVATE' ? 'PRIVATE' : rawScope === 'INSTALL' ? 'INSTALL' : 'SHARED';
  const urlAgentId = searchParams.get('agent_id') || '';
  const urlProcessId = searchParams.get('process_id') || '';
  const allOwnersParam = searchParams.get('all_owners') === 'true';
  const isAllOwners = Boolean(isAdmin && scopeParam === 'PRIVATE' && allOwnersParam);

  const { page, pageSize, setPage, setPageSize } = useUrlPagination({
    defaultPageSize: 25,
  });

  const [agents, setAgents] = useState<Agent[]>([]);
  const [totalAgents, setTotalAgents] = useState(0);
  const [loading, setLoading] = useState(false);

  // 选中的 Agent 及其进程列表与多租户环境健康/漂移事件
  const [selectedAgent, setSelectedAgent] = useState<Agent | null>(initialAgent);
  const [processes, setProcesses] = useState<Process[]>(initialProcesses);
  const [agentEnvironments, setAgentEnvironments] = useState<AgentEnvironment[]>(initialEnvironments);
  const [driftEvents, setDriftEvents] = useState<AgentEnvDriftEvent[]>(initialDriftEvents);
  const [grantModalAgent, setGrantModalAgent] = useState<Agent | null>(null);

  const probeStatusOptions = useMemo(() => {
    const statuses = Array.from(
      new Set((processes ?? []).map((p) => p.probe_status || '').filter(Boolean))
    ).sort();
    return [{ value: 'ALL', label: '全部探针状态' }, ...statuses.map((s) => ({ value: s, label: s }))];
  }, [processes]);

  const csgEndpointOptions = useMemo(() => {
    const eps = Array.from(
      new Set((processes ?? []).map((p) => p.csg_endpoint || '').filter(Boolean))
    ).sort();
    return [{ value: 'ALL', label: '全部 CSG 环境' }, ...eps.map((ep) => ({ value: ep, label: ep }))];
  }, [processes]);

  const procTable = useClientTable(processes ?? [], {
    defaultPageSize: 25,
    resetKey: selectedAgent?.id ?? '',
    defaultFilters: { probeStatus: 'ALL', desiredState: 'ALL', csgEndpoint: 'ALL' },
    searchFields: (proc) => [
      proc.arch_process?.name,
      proc.name,
      proc.arch_process?.code,
      proc.group_name,
      proc.csg_endpoint,
      proc.listen_ip,
      proc.advertise_ip,
      proc.effective_listen_port ?? proc.listen_port,
      proc.override_cmd_pattern,
      proc.cmd_pattern,
      proc.arch_process?.default_cmd_pattern,
    ],
    filterPredicates: {
      probeStatus: (proc, val) => (proc.probe_status || '') === val,
      desiredState: (proc, val) => (proc.probe_desired_state || 'ARMED') === val,
      csgEndpoint: (proc, val) => (proc.csg_endpoint || '') === val,
    },
  });

  const { setPage: setProcPage, pageSize: procPageSize, filteredItems: filteredProcs } = procTable;

  useEffect(() => {
    if (!urlProcessId || filteredProcs.length === 0) return;
    const idx = filteredProcs.findIndex((p) => String(p.id) === String(urlProcessId));
    if (idx >= 0) {
      const targetPage = Math.floor(idx / procPageSize) + 1;
      setProcPage(targetPage);
    }
  }, [urlProcessId, filteredProcs, procPageSize, setProcPage]);

  // 弹窗状态
  const [registerModalOpen, setRegisterModalOpen] = useState(false);
  const [registerForm, setRegisterForm] = useState<{
    name: string;
    endpoint: string;
    scope: 'SHARED' | 'PRIVATE';
    claim_code: string;
    description: string;
  }>({
    name: '',
    endpoint: 'http://127.0.0.1:9091',
    scope: scopeParam === 'SHARED' ? 'SHARED' : 'PRIVATE',
    claim_code: '',
    description: '',
  });

  const [mountDrawerOpen, setMountDrawerOpen] = useState(false);

  const [unlockModalOpen, setUnlockModalOpen] = useState(false);
  const [unlockAgentId, setUnlockAgentId] = useState<string>('');
  const [unlockReason, setUnlockReason] = useState<string>('');

  // 判断当前用户对当前选中的 Agent 是否具备写权限 (RBAC)
  const canWriteSelectedAgent = useMemo(() => {
    if (isAdmin) return true;
    if (!selectedAgent) return false;
    if (selectedAgent.scope === 'SHARED') return false;
    if (!selectedAgent.owner_id) return true;
    return String(selectedAgent.owner_id) === String(user?.id);
  }, [isAdmin, selectedAgent, user]);

  // 解析 URL ?agent_id=<id>&open_mount=1 (Anti-IDOR 守卫：写权限自动滑出挂载抽屉，只读权限提示并清理参数)
  const openMountParam = searchParams.get('open_mount');
  useEffect(() => {
    if (!selectedAgent || openMountParam !== '1') return;
    if (canWriteSelectedAgent) {
      setMountDrawerOpen(true);
    } else {
      toast.warning('您无权编辑该 Agent 的进程挂载');
      setSearchParams((prev) => {
        const next = new URLSearchParams(prev);
        next.delete('open_mount');
        return next;
      }, { replace: true });
    }
  }, [selectedAgent, canWriteSelectedAgent, openMountParam, setSearchParams, toast]);

  const loadAgents = useCallback(async () => {
    if (scopeParam === 'INSTALL') {
      setLoading(false);
      setAgents([]);
      setTotalAgents(0);
      setSelectedAgent(null);
      return;
    }
    setLoading(true);
    try {
      const res = await agentApi.listAgents({
        scope: scopeParam as 'SHARED' | 'PRIVATE',
        all_owners: isAllOwners,
        page,
        page_size: pageSize,
      });
      const items = res.items ?? [];
      setAgents(items);
      setTotalAgents(res.total ?? 0);
      if (items.length > 0) {
        setSelectedAgent((prev) => {
          if (urlAgentId) {
            const matched = items.find((a) => String(a.id) === String(urlAgentId));
            if (matched) return matched;
          }
          if (prev && items.some((a) => String(a.id) === String(prev.id))) {
            return prev;
          }
          return items[0];
        });
      }
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '加载 Agent 列表失败');
    } finally {
      setLoading(false);
    }
  }, [scopeParam, isAllOwners, page, pageSize, urlAgentId, toast]);

  useEffect(() => {
    void loadAgents();
  }, [loadAgents, activeProductId]);

  // 当选中的 Agent 变更时，加载该 Agent 详情、进程及多租户环境健康/漂移事件
  const [binding, setBinding] = useState(false);
  const bindVersion = async (version?: number) => {
    if (!selectedAgent || !canWriteSelectedAgent || selectedAgent.lease_type || binding) return;
    setBinding(true);
    try {
      const updated = await agentApi.updateAgent(selectedAgent.id, { bound_version_id: version ?? null });
      setSelectedAgent((current) => current?.id === selectedAgent.id ? { ...current, bound_version_id: updated.bound_version_id } : current);
      toast.success('已更新该 Agent 全部租户后续任务的契约版本');
      await loadAgents();
    } catch (error) {
      toast.error((error as Error).message);
    } finally {
      setBinding(false);
    }
  };

  const selectedAgentId = selectedAgent?.id;
  useEffect(() => {
    if (!selectedAgentId) return;
    let cancelled = false;
    void (async () => {
      try {
        const res = await agentApi.getAgent(selectedAgentId);
        if (cancelled) return;
        setSelectedAgent(res.agent);
        setProcesses(res.processes ?? []);
      } catch (err) {
        if (!cancelled) {
          toast.error(err instanceof Error ? err.message : '加载 Agent 进程失败');
        }
      }
      if (typeof agentApi.listAgentEnvironments === 'function') {
        try {
          const envRes = await agentApi.listAgentEnvironments(selectedAgentId);
          if (cancelled) return;
          setAgentEnvironments(envRes.environments ?? []);
          setDriftEvents(envRes.recent_drift_events ?? []);
        } catch {
          // 环境下拉/健康接口加载失败不阻塞主表格展示
        }
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [selectedAgentId, toast]);

  const handleScopeChange = (newScope: AgentScopeType) => {
    setSearchParams((prev) => {
      const next = new URLSearchParams(prev);
      next.set('scope', newScope);
      next.set('page', '1');
      next.delete('all_owners');
      next.delete('agent_id');
      next.delete('process_id');
      next.delete('open_mount');
      return next;
    });
    setSelectedAgent(null);
    setRegisterForm((prev) => ({
      ...prev,
      scope: newScope === 'SHARED' ? 'SHARED' : 'PRIVATE',
    }));
  };

  const handleHandshake = async (agentId: string) => {
    try {
      const res = await agentApi.handshakeAgent(agentId);
      const version = res.handshake.agent_version || res.agent.agent_version || '未知';
      const status = res.agent.status || 'ONLINE';
      toast.success(`探活成功: 版本 ${version}, 状态 ${status}`);
      void loadAgents();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '探活通信失败');
    }
  };

  const handleRegister = async () => {
    if (!registerForm.name || !registerForm.endpoint) {
      toast.error('请填写完整名称与端点地址');
      return;
    }
    try {
      await agentApi.registerAgent(registerForm);
      toast.success('Agent 登记成功并已完成握手校验');
      setRegisterModalOpen(false);
      void loadAgents();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '登记 Agent 失败');
    }
  };

  const handleDeleteAgent = async (id: string) => {
    try {
      await agentApi.deleteAgent(id);
      toast.success('Agent 已注销');
      setSelectedAgent(null);
      void loadAgents();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '注销 Agent 失败');
    }
  };

  const handleConfirmUnlock = async () => {
    if (!unlockReason.trim()) {
      toast.error('请输入解锁原因');
      return;
    }
    try {
      await agentApi.forceUnlockAgentLease(unlockAgentId, unlockReason);
      toast.success('排他租约已强制释放并下发自洁');
      setUnlockModalOpen(false);
      void loadAgents();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '强制解锁失败');
    }
  };

  const handleDeleteProcess = async (procId: string) => {
    try {
      await agentApi.deleteProcess(procId);
      toast.success('进程映射已删除');
      if (selectedAgent) {
        const res = await agentApi.getAgent(selectedAgent.id);
        setProcesses(res.processes ?? []);
      }
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '删除进程失败');
    }
  };

  const handleDisarmAllProbes = async () => {
    if (!selectedAgent) return;
    try {
      const res = await agentApi.disarmAllProbes(selectedAgent.id);
      toast.success(`已下发卸载指令，成功卸载 ${res.disarmed_count} 个进程探针`);
      const refreshed = await agentApi.getAgent(selectedAgent.id);
      setProcesses(refreshed.processes ?? []);
      setSelectedAgent(refreshed.agent);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '一键卸载探针失败');
    }
  };

  const handleArmAllProbes = async () => {
    if (!selectedAgent) return;
    try {
      const res = await agentApi.armAllProbes(selectedAgent.id);
      toast.success(res.message || '已一键激活全部探针');
      const refreshed = await agentApi.getAgent(selectedAgent.id);
      setProcesses(refreshed.processes ?? []);
      setSelectedAgent(refreshed.agent);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '一键激活探针失败');
    }
  };

  const handleRearmAgent = async (agentId: string) => {
    try {
      const res = await agentApi.rearmAgentProbes(agentId);
      if (res.has_error) {
        toast.warning(res.message);
      } else {
        toast.success(res.message || '探针预挂载对账成功');
      }
      if (res.processes) {
        setProcesses(res.processes);
      }
      if (res.agent) {
        setSelectedAgent(res.agent);
      }
      await loadAgents();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '探针重试对账失败');
    }
  };

  const handleDisarmProcess = async (procId: string) => {
    try {
      await agentApi.disarmProcessProbe(procId);
      toast.success('进程探针已卸载');
      if (selectedAgent) {
        const refreshed = await agentApi.getAgent(selectedAgent.id);
        setProcesses(refreshed.processes ?? []);
        setSelectedAgent(refreshed.agent);
      }
    } catch (err: unknown) {
      const errMsg = err instanceof Error ? err.message : String(err);
      if (errMsg.includes('409') || errMsg.includes('录制') || errMsg.includes('force')) {
        try {
          await agentApi.disarmProcessProbe(procId, true);
          toast.success('已强制卸载进程探针');
          if (selectedAgent) {
            const refreshed = await agentApi.getAgent(selectedAgent.id);
            setProcesses(refreshed.processes ?? []);
            setSelectedAgent(refreshed.agent);
          }
        } catch (forceErr) {
          toast.error(forceErr instanceof Error ? forceErr.message : '强制卸载探针失败');
        }
        return;
      }
      toast.error(errMsg || '卸载探针失败');
    }
  };

  const handleArmProcess = async (procId: string) => {
    try {
      await agentApi.armProcessProbe(procId);
      toast.success('进程探针已激活待命');
      if (selectedAgent) {
        const refreshed = await agentApi.getAgent(selectedAgent.id);
        setProcesses(refreshed.processes ?? []);
        setSelectedAgent(refreshed.agent);
      }
    } catch (err: unknown) {
      toast.error(err instanceof Error ? err.message : '激活探针失败');
    }
  };

  const renderProbeStatusBadge = (status?: string, reason?: string) => {
    switch (status) {
      case 'READY':
        return (
          <span
            className="code-badge"
            style={{
              background: 'rgba(34, 197, 94, 0.15)',
              color: 'var(--color-success)',
              border: '1px solid var(--color-success)',
            }}
            title={reason || '探针就绪且心跳健康 (READY)'}
            data-testid="probe-badge-ready"
          >
            🟢 READY
          </span>
        );
      case 'NEED_RECONNECT':
        return (
          <div style={{ display: 'flex', flexDirection: 'column', alignItems: 'flex-start', gap: '2px' }}>
            <span
              className="code-badge"
              style={{
                background: 'rgba(234, 179, 8, 0.15)',
                color: 'var(--color-warning)',
                border: '1px solid var(--color-warning)',
              }}
              title={reason || '需重连以截获长连接 (NEED_RECONNECT)'}
              data-testid="probe-badge-need-reconnect"
            >
              🟡 NEED_RECONNECT
            </span>
            {reason && (
              <span className="code-text-xs code-color-muted" style={{ maxWidth: 260 }}>
                {reason}
              </span>
            )}
          </div>
        );
      case 'WAITING_PROC':
        return (
          <span
            className="code-badge"
            style={{
              background: 'rgba(59, 130, 246, 0.15)',
              color: 'var(--color-primary)',
              border: '1px solid var(--color-primary)',
            }}
            title={reason || '等待宿主机目标进程启动 (WAITING_PROC)'}
            data-testid="probe-badge-waiting-proc"
          >
            🔵 WAITING_PROC
          </span>
        );
      case 'MONITORING':
        return (
          <span
            className="code-badge"
            style={{
              background: 'rgba(168, 85, 247, 0.15)',
              color: '#a855f7',
              border: '1px solid #a855f7',
            }}
            title="录制监控中 (MONITORING)"
            data-testid="probe-badge-monitoring"
          >
            🟣 MONITORING
          </span>
        );
      case 'DISARMED':
        return (
          <span
            className="code-badge"
            style={{
              background: 'var(--color-bg-muted)',
              color: 'var(--color-text-muted)',
              border: '1px solid var(--color-border-primary)',
            }}
            title="探针未激活 (DISARMED)"
            data-testid="probe-badge-disarmed"
          >
            ⚪ DISARMED
          </span>
        );
      case 'OFFLINE':
        return (
          <span
            className="code-badge"
            style={{
              background: 'var(--color-bg-muted)',
              color: 'var(--color-text-muted)',
              border: '1px solid var(--color-border-secondary)',
            }}
            title="Agent 宿主机离线 (OFFLINE)"
            data-testid="probe-badge-offline"
          >
            ⚫ OFFLINE
          </span>
        );
      case 'CAP_DENIED':
        return (
          <span
            className="code-badge"
            style={{
              background: 'rgba(239, 68, 68, 0.15)',
              color: 'var(--color-danger)',
              border: '1px solid var(--color-danger)',
            }}
            title={reason || '权限不足：缺少 CAP_BPF / root 特权 (CAP_DENIED)'}
            data-testid="probe-badge-cap-denied"
          >
            🔴 CAP_DENIED
          </span>
        );
      case 'ERROR':
      default:
        return (
          <span
            className="code-badge"
            style={{
              background: 'rgba(239, 68, 68, 0.15)',
              color: 'var(--color-danger)',
              border: '1px solid var(--color-danger)',
            }}
            title={reason || (status ? `${status} 异常` : '探针异常 (ERROR)')}
            data-testid="probe-badge-error"
          >
            🔴 {status || 'ERROR'}
          </span>
        );
    }
  };

  return (
    <div className="code-workbench-page code-agent-workbench" data-testid="agent-management-page">
      <div className="code-workbench-header">
        <div className="code-workbench-title-group">
          <h2 className="code-workbench-title">Agent 与进程</h2>
          <span className="code-workbench-subtitle">管理用于现网发现、调用录制和重放的节点与运行进程。</span>
        </div>

        <div className="code-header-actions">
          {(isAdmin || scopeParam === 'PRIVATE' || scopeParam === 'INSTALL') && (
            <button
              type="button"
              className="code-btn code-btn--primary"
              data-testid="register-agent-btn"
              onClick={() => {
                setRegisterForm({
                  name: '',
                  endpoint: 'http://127.0.0.1:9091',
                  scope: scopeParam === 'SHARED' ? 'SHARED' : 'PRIVATE',
                  claim_code: '',
                  description: '',
                });
                setRegisterModalOpen(true);
              }}
            >
              {`+ 登记 ${scopeParam === 'SHARED' ? '公共 Agent' : '我的私有 Agent'}`}
            </button>
          )}
        </div>
      </div>

      {/* 作用域切换 */}
      <AgentScopeTabs currentScope={scopeParam} onChangeScope={handleScopeChange} />

      {scopeParam === 'INSTALL' ? (
        <div className="code-mt-md">
          <AgentInstallGuidePane
            onOpenRegisterModal={() => {
              setRegisterForm({
                name: '',
                endpoint: 'http://127.0.0.1:9091',
                scope: 'PRIVATE',
                claim_code: '',
                description: '',
              });
              setRegisterModalOpen(true);
            }}
          />
        </div>
      ) : (
        /* Agent 列表与进程映射双栏 */
        <div className="code-agent-layout">
          {/* 左栏：Agent 列表 */}
          <div className="code-agent-list-pane">
            <div className="code-pane-header" style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
              <span className="code-pane-title">
                {scopeParam === 'SHARED'
                  ? '团队公共 Agent'
                  : isAllOwners
                  ? '全量私有 Agent (管理员视角)'
                  : '我的私有 Agent'} ({totalAgents})
              </span>
              {isAdmin && scopeParam === 'PRIVATE' && (
                <label
                  className="code-checkbox-label"
                  style={{
                    display: 'inline-flex',
                    alignItems: 'center',
                    gap: '0.35rem',
                    fontSize: '0.8rem',
                    cursor: 'pointer',
                    userSelect: 'none',
                  }}
                >
                  <input
                    type="checkbox"
                    data-testid="toggle-all-owners-checkbox"
                    checked={isAllOwners}
                    onChange={(e) => {
                      setSearchParams((prev) => {
                        const next = new URLSearchParams(prev);
                        if (e.target.checked) {
                          next.set('all_owners', 'true');
                        } else {
                          next.delete('all_owners');
                        }
                        next.set('page', '1');
                        return next;
                      });
                    }}
                  />
                  <span>全量同事视角</span>
                </label>
              )}
            </div>

            {loading ? (
              <div className="code-page-state">正在加载 Agent 列表...</div>
            ) : agents.length === 0 ? (
              scopeParam === 'PRIVATE' ? (
                <div className="code-agent-empty-guide-card code-p-lg" data-testid="private-agent-empty-guide">
                  <div className="code-agent-empty-guide-icon">🖥️</div>
                  <h4 className="code-agent-empty-guide-title">暂无已登记的私有 Agent</h4>
                  <p className="code-agent-empty-guide-desc">
                    私有 Agent 运行在您的个人主机或本地开发机上，支持独占的单机 eBPF 调用录制、免重启套接字待命与排他联调。
                  </p>
                  <div className="code-agent-empty-guide-actions code-mt-md">
                    <button
                      type="button"
                      className="code-btn code-btn--primary code-btn--sm"
                      data-testid="empty-guide-to-install-btn"
                      onClick={() => handleScopeChange('INSTALL')}
                    >
                      📥 查看下载与启动指引
                    </button>
                    <button
                      type="button"
                      className="code-btn code-btn--secondary code-btn--sm"
                      data-testid="empty-guide-direct-register-btn"
                      onClick={() => {
                        setRegisterForm({
                          name: '',
                          endpoint: 'http://127.0.0.1:9091',
                          scope: 'PRIVATE',
                          claim_code: '',
                          description: '',
                        });
                        setRegisterModalOpen(true);
                      }}
                    >
                      + 已有运行中的 Agent？直接登记
                    </button>
                  </div>
                </div>
              ) : (
                <div className="code-page-state">当前作用域下暂无已登记的 Agent</div>
              )
            ) : (
            <div className="code-agent-cards-grid">
              {(agents ?? []).map((ag) => {
                const isSelected = selectedAgent?.id === ag.id;
                const canDeleteAgent = isAdmin || (ag.scope === 'PRIVATE' && (!ag.owner_id || String(ag.owner_id) === String(user?.id)));
                return (
                  <div
                    key={ag.id}
                    className={`code-agent-card ${isSelected ? 'code-agent-card--selected' : ''}`}
                    data-testid={`agent-card-${ag.id}`}
                    onClick={() => {
                      setSelectedAgent(ag);
                      setSearchParams((prev) => {
                        const next = new URLSearchParams(prev);
                        next.set('agent_id', ag.id);
                        next.delete('open_mount');
                        return next;
                      });
                    }}
                  >
                    <div className="code-agent-card__header">
                      <div>
                        <div className="code-agent-card__title">{ag.name}</div>
                        <div className="code-agent-card__endpoint code-font-mono">{ag.endpoint}</div>
                      </div>
                      <span className={`code-status-dot ${ag.status === 'ONLINE' ? 'code-status-dot--online' : 'code-status-dot--offline'}`}>
                        {ag.status}
                      </span>
                    </div>

                    <div className="code-agent-card__meta">
                      <div className="code-meta-item">
                        <span className="code-meta-label">排他租约:</span>
                        <AgentLeaseStatusBadge
                          agent={ag}
                          isAdmin={isAdmin}
                          onForceUnlock={(id) => {
                            setUnlockAgentId(id);
                            setUnlockReason('');
                            setUnlockModalOpen(true);
                          }}
                        />
                      </div>
                      <div className="code-meta-item">
                        <span className="code-meta-label">纳管进程:</span>
                        <span className="code-meta-val">{ag.processes_count ?? 0} 个</span>
                      </div>
                      <div className="code-meta-item">
                        <span className="code-meta-label">归属作用域:</span>
                        <span className="code-badge code-badge--secondary">{ag.scope}</span>
                      </div>
                      <div className="code-meta-item">
                        <span className="code-meta-label">eBPF 特权:</span>
                        {ag.has_ebpf_cap ? (
                          <span
                            className="code-badge"
                            style={{
                              background: 'rgba(34, 197, 94, 0.15)',
                              color: 'var(--color-success)',
                              border: '1px solid var(--color-success)',
                              fontSize: '0.75rem',
                              padding: '1px 6px',
                            }}
                            title={ag.cap_detail || '具备完整 root/eBPF 权限'}
                            data-testid={`agent-cap-ready-${ag.id}`}
                          >
                            🟢 具备
                          </span>
                        ) : (
                          <span
                            className="code-badge"
                            style={{
                              background: 'rgba(239, 68, 68, 0.15)',
                              color: 'var(--color-danger)',
                              border: '1px solid var(--color-danger)',
                              fontSize: '0.75rem',
                              padding: '1px 6px',
                            }}
                            title={ag.cap_detail || '缺少 CAP_BPF / root 特权，无法挂载探针'}
                            data-testid={`agent-cap-missing-${ag.id}`}
                          >
                            🔴 缺失
                          </span>
                        )}
                      </div>
                      {ag.scope === 'PRIVATE' && (
                        <div className="code-meta-item">
                          <span className="code-meta-label">所有者:</span>
                          <span className="code-meta-val">
                            {ag.owner?.name || ag.owner?.username || ag.owner_name || (ag.owner_id ? `用户 #${ag.owner_id}` : '未登记')}
                          </span>
                        </div>
                      )}
                    </div>

                    <div className="code-agent-card__actions" onClick={(e) => e.stopPropagation()}>
                      <button
                        type="button"
                        className="code-btn code-btn--secondary code-btn--xs"
                        onClick={() => void handleHandshake(ag.id)}
                      >
                        探活
                      </button>
                      <button
                        type="button"
                        className="code-btn code-btn--secondary code-btn--xs"
                        data-testid={`agent-event-grants-btn-${ag.id}`}
                        onClick={() => setGrantModalAgent(ag)}
                      >
                        事件通道授权
                      </button>
                      {canDeleteAgent && (
                        <button
                          type="button"
                          className="code-btn code-btn--danger code-btn--xs"
                          data-testid={`delete-agent-${ag.id}`}
                          onClick={() => void handleDeleteAgent(ag.id)}
                        >
                          注销
                        </button>
                      )}
                    </div>
                  </div>
                );
              })}
            </div>
          )}

          <div className="code-page-pagination">
            <Pagination
              totalItems={totalAgents}
              page={page}
              pageSize={pageSize}
              onPageChange={setPage}
              onPageSizeChange={setPageSize}
            />
          </div>
        </div>

        {/* 右栏：所选 Agent 的进程映射 */}
        <div className="code-agent-detail-pane">
          {selectedAgent ? (
            <div>
              <div className="code-pane-header">
                <div>
                  <div style={{ display: 'flex', alignItems: 'center', gap: '0.5rem', marginBottom: '0.25rem' }}>
                    <h3 className="code-pane-title">
                      业务进程映射 - [{selectedAgent.name}]
                    </h3>
                    <span
                      className="code-badge code-badge--secondary"
                      style={{ fontSize: '0.75rem', fontWeight: 600 }}
                      data-testid="mounts-revision-badge"
                    >
                      v{selectedAgent.mounts_revision ?? 0}
                    </span>
                    <span
                      className="code-badge"
                      style={{
                        fontSize: '0.75rem',
                        background: selectedAgent.has_ebpf_cap ? 'rgba(34, 197, 94, 0.12)' : 'rgba(239, 68, 68, 0.12)',
                        color: selectedAgent.has_ebpf_cap ? 'var(--color-success)' : 'var(--color-danger)',
                        border: selectedAgent.has_ebpf_cap ? '1px solid var(--color-success)' : '1px solid var(--color-danger)',
                      }}
                      title={selectedAgent.cap_detail || (selectedAgent.has_ebpf_cap ? '具备完整 root/eBPF 权限' : '缺少特权')}
                      data-testid={`agent-cap-${selectedAgent.has_ebpf_cap ? 'ready' : 'missing'}-${selectedAgent.id}`}
                    >
                      {selectedAgent.has_ebpf_cap ? '🟢 eBPF 特权就绪' : '🔴 缺少 eBPF 特权'}
                    </span>
                    {selectedAgent.transport_drivers && selectedAgent.transport_drivers.length > 0 && selectedAgent.transport_drivers.map((td) => (
                      <span
                        key={td.name}
                        className="code-badge"
                        style={{
                          fontSize: '0.75rem',
                          background: td.is_available ? 'rgba(34, 197, 94, 0.12)' : 'rgba(239, 68, 68, 0.12)',
                          color: td.is_available ? 'var(--color-success)' : 'var(--color-danger)',
                          border: td.is_available ? '1px solid var(--color-success)' : '1px solid var(--color-danger)',
                        }}
                        title={td.is_available ? `${td.name} 可用: ${td.transports.join(', ')}` : (td.unavailable_reason || '不可用')}
                        data-testid={`driver-cap-${td.name}`}
                      >
                        {td.name === 'builtin-tcp'
                          ? (td.is_available ? 'TCP ✓' : 'TCP ✗')
                          : td.name === 'builtin-drt-uprobe'
                          ? (td.is_available ? 'dophi_mesh (uprobe) ✓' : 'dophi_mesh ✗')
                          : `${td.name} ${td.is_available ? '✓' : '✗'}`}
                      </span>
                    ))}
                    {selectedAgent.fallback_agent_id && (
                      <span
                        className="code-badge"
                        style={{
                          fontSize: '0.75rem',
                          background: 'rgba(59, 130, 246, 0.12)',
                          color: 'var(--color-primary)',
                        }}
                        data-testid="fallback-agent-badge"
                      >
                        回退端点: Agent #{selectedAgent.fallback_agent_id}
                      </span>
                    )}
                  </div>
                  <span className="code-color-muted code-text-sm">
                    端点 {selectedAgent.endpoint} · {selectedAgent.lease_type ? '占用中 ' + selectedAgent.lease_type : '空闲'} · {processes.length} 个进程
                  </span>
                  <ContractVersionSelect key={selectedAgent.id} label="Agent 契约版本" placeholder="跟随产品默认" activeOnly
                    value={selectedAgent.bound_version_id} onChange={bindVersion}
                    disabled={binding || !canWriteSelectedAgent || Boolean(selectedAgent.lease_type)} />
                  <small>所有租户共用此版本，录制或重放占用期间不可修改。</small>
                </div>
                <div className="cc-inline-tools">
                  <button
                    type="button"
                    className="code-btn code-btn--primary code-btn--xs"
                    data-testid="start-record-btn"
                    disabled={selectedAgent.status !== 'ONLINE' || Boolean(selectedAgent.lease_type) || processes.length === 0}
                    title={
                      selectedAgent.status !== 'ONLINE'
                        ? 'Agent 处于离线状态，无法发起录制'
                        : selectedAgent.lease_type
                        ? `Agent 已被占用 (${selectedAgent.lease_type})`
                        : processes.length === 0
                        ? '未挂载任何业务进程，请先挂载进程'
                        : '前往调用录制工作台快速发起录制'
                    }
                    onClick={() => {
                      if (selectedAgent.status === 'ONLINE' && !selectedAgent.lease_type && processes.length > 0) {
                        navigate(`/record?auto_start=1&agent_id=${selectedAgent.id}`);
                      }
                    }}
                  >
                    🎬 发起录制
                  </button>
                  {canWriteSelectedAgent && (
                    <>
                      <button
                        type="button"
                        className="code-btn code-btn--secondary code-btn--xs"
                        data-testid="open-discovery-workbench-link"
                        onClick={() =>
                          navigate(`/discovery?agent_id=${selectedAgent.id}`)
                        }
                        title="在全新一级「现网发现」工作台中查看进程主轴视图与快照 Diff"
                      >
                        现网发现
                      </button>
                      <button
                        type="button"
                        className="code-btn code-btn--primary code-btn--xs"
                        data-testid="batch-mount-btn"
                        onClick={() => setMountDrawerOpen(true)}
                      >
                        挂载进程
                      </button>
                      <details className="cc-more">
                        <summary>探针管理</summary>
                        <div className="cc-inline-tools">
                      {processes.length > 0 && processes.every((p) => p.probe_desired_state === 'DISARMED') ? (
                        <button
                          type="button"
                          className="code-btn code-btn--primary code-btn--xs"
                          data-testid="arm-all-probes-btn"
                          onClick={() => void handleArmAllProbes()}
                          title="一键激活此 Agent 上的所有进程探针"
                        >
                          ⚡ 一键激活全部探针
                        </button>
                      ) : (
                        <button
                          type="button"
                          className="code-btn code-btn--secondary code-btn--xs"
                          data-testid="disarm-all-probes-btn"
                          onClick={() => void handleDisarmAllProbes()}
                          title="一键卸载此 Agent 上的所有已激活探针"
                        >
                          一键卸载全部探针
                        </button>
                      )}
                      <button
                        type="button"
                        className="code-btn code-btn--secondary code-btn--xs"
                        data-testid="rearm-agent-probes-btn"
                        disabled={selectedAgent.status !== 'ONLINE' || Boolean(selectedAgent.lease_type) || processes.length === 0}
                        onClick={() => void handleRearmAgent(selectedAgent.id)}
                        title="立即向 Agent 下发待命预挂载对账，清除退避并自愈探针状态"
                      >
                        🔄 探针立即对账
                      </button>
                        </div>
                      </details>
                    </>
                  )}
                </div>
              </div>

              {agentEnvironments.length > 0 && (
                <div
                  data-testid="agent-env-health-bar"
                  className="code-mt-sm"
                  style={{
                    display: 'grid',
                    gridTemplateColumns: 'repeat(auto-fill, minmax(260px, 1fr))',
                    gap: '8px',
                  }}
                >
                  {agentEnvironments.map((env) => {
                    const statusKey: AgentEnvHealthStatus = env.health_status ?? 'HEALTHY';
                    const meta = ENV_HEALTH_META[statusKey] ?? ENV_HEALTH_META.HEALTHY;
                    const envKey = env.csg_endpoint || 'default';
                    const isActiveFilter = Boolean(
                      env.csg_endpoint && procTable.filters.csgEndpoint === env.csg_endpoint
                    );
                    const discoverUrl = `/discovery?agent_id=${selectedAgent.id}${
                      env.csg_endpoint ? `&csg_addr=${encodeURIComponent(env.csg_endpoint)}` : ''
                    }&refresh=1`;
                    return (
                      <div
                        key={envKey}
                        data-testid={`env-health-badge-${envKey}`}
                        onClick={() => {
                          if (!env.csg_endpoint) return;
                          procTable.setFilter('csgEndpoint', isActiveFilter ? 'ALL' : env.csg_endpoint);
                        }}
                        style={{
                          padding: '8px 10px',
                          borderRadius: '6px',
                          border: isActiveFilter
                            ? '1px solid var(--color-primary)'
                            : '1px solid var(--color-border)',
                          backgroundColor: 'var(--color-bg-secondary)',
                          cursor: env.csg_endpoint ? 'pointer' : 'default',
                          display: 'flex',
                          flexDirection: 'column',
                          gap: '6px',
                        }}
                      >
                        <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: '6px' }}>
                          <code className="code-font-mono" style={{ fontSize: '12px', fontWeight: 600 }}>
                            {env.csg_endpoint || '传统未归属端点'}
                          </code>
                          <span
                            className="code-badge"
                            style={{
                              fontSize: '11px',
                              color: meta.colorVar,
                              backgroundColor: meta.bgVar,
                              border: `1px solid ${meta.colorVar}`,
                            }}
                          >
                            {meta.label}
                          </span>
                        </div>
                        <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', fontSize: '11px', color: 'var(--color-text-secondary)', gap: '6px', flexWrap: 'wrap' }}>
                          <span>
                            {env.user_id_label ? `userId=${env.user_id_label} · ` : ''}
                            就绪 {env.ready_process_count ?? 0}/{env.mounted_count}
                            {(env.drift_count ?? 0) > 0 ? ` · 漂移 ${env.drift_count}` : ''}
                            {(env.stale_process_count ?? 0) > 0 ? ` · 异常 ${env.stale_process_count}` : ''}
                          </span>
                          <button
                            type="button"
                            className="code-btn code-btn--secondary code-btn--xs"
                            data-testid={`btn-rediscover-env-${envKey}`}
                            onClick={(e) => {
                              e.stopPropagation();
                              navigate(discoverUrl);
                            }}
                          >
                            🔄 一键重新发现
                          </button>
                        </div>
                      </div>
                    );
                  })}
                </div>
              )}

              {driftEvents.length > 0 && (
                <div
                  data-testid="agent-drift-events-panel"
                  className="code-mt-sm"
                  style={{
                    padding: '10px 12px',
                    borderRadius: '6px',
                    border: '1px solid var(--color-warning-border, var(--color-border))',
                    backgroundColor: 'var(--color-bg-secondary)',
                  }}
                >
                  <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: '6px' }}>
                    <span style={{ fontSize: '12px', fontWeight: 600 }}>
                      📡 近期注册漂移与环境健康事件流 ({driftEvents.length})
                    </span>
                    <button
                      type="button"
                      className="code-btn-text code-text-xs"
                      onClick={() => navigate(`/discovery?agent_id=${selectedAgent.id}&refresh=1`)}
                    >
                      前往现网发现工作台刷新 →
                    </button>
                  </div>
                  <div style={{ display: 'flex', flexDirection: 'column', gap: '6px' }}>
                    {driftEvents.slice(0, 6).map((ev) => {
                      const evMeta = DRIFT_EVENT_META[ev.event_type] ?? {
                        label: ev.event_type,
                        badgeClass: 'code-badge code-badge--neutral',
                      };
                      const rediscoverUrl = `/discovery?agent_id=${selectedAgent.id}${
                        ev.csg_endpoint ? `&csg_addr=${encodeURIComponent(ev.csg_endpoint)}` : ''
                      }&refresh=1`;
                      return (
                        <div
                          key={ev.event_id}
                          data-testid={`drift-event-item-${ev.event_id}`}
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
                            flexWrap: 'wrap',
                          }}
                        >
                          <div style={{ display: 'flex', alignItems: 'center', gap: '8px', flexWrap: 'wrap', minWidth: 0 }}>
                            <span className={evMeta.badgeClass}>{evMeta.label}</span>
                            {ev.csg_endpoint && (
                              <code className="code-font-mono" style={{ fontSize: '11px' }}>
                                {ev.csg_endpoint}
                              </code>
                            )}
                            {ev.registered_dial_addr && ev.resolved_dial_addr && (
                              <span className="code-font-mono" style={{ fontSize: '11px', color: 'var(--color-warning)' }}>
                                {ev.registered_dial_addr} ➔ {ev.resolved_dial_addr}
                                {ev.resolve_source ? ` (${ev.resolve_source})` : ''}
                              </span>
                            )}
                            <span style={{ color: 'var(--color-text-secondary)' }}>{ev.message}</span>
                          </div>
                          <div style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
                            <span className="code-font-mono code-text-xs code-color-muted">
                              {ev.occurred_at}
                            </span>
                            <button
                              type="button"
                              className="code-btn code-btn--secondary code-btn--xs"
                              data-testid={`btn-rediscover-event-${ev.event_id}`}
                              onClick={() => navigate(rediscoverUrl)}
                            >
                              🔄 重新发现
                            </button>
                          </div>
                        </div>
                      );
                    })}
                  </div>
                </div>
              )}

              <div className="code-mt-sm">
                <TableToolbar
                  compact
                  search={procTable.search}
                  onSearchChange={procTable.setSearch}
                  searchPlaceholder="搜索进程名、编码、端口或命令行特征..."
                  searchTestId="agent-processes-search"
                  filters={[
                    ...(csgEndpointOptions.length > 1
                      ? [
                          {
                            key: 'csgEndpoint',
                            ariaLabel: '按 CSG 环境过滤',
                            value: procTable.filters.csgEndpoint,
                            onChange: (val: string) => procTable.setFilter('csgEndpoint', val),
                            options: csgEndpointOptions,
                            testId: 'agent-processes-csg-filter',
                          },
                        ]
                      : []),
                    {
                      key: 'probeStatus',
                      ariaLabel: '按探针状态过滤',
                      value: procTable.filters.probeStatus,
                      onChange: (val) => procTable.setFilter('probeStatus', val),
                      options: probeStatusOptions,
                      testId: 'agent-processes-probe-filter',
                    },
                    {
                      key: 'desiredState',
                      ariaLabel: '按期望状态过滤',
                      value: procTable.filters.desiredState,
                      onChange: (val) => procTable.setFilter('desiredState', val),
                      options: [
                        { value: 'ALL', label: '全部期望状态' },
                        { value: 'ARMED', label: 'ARMED' },
                        { value: 'DISARMED', label: 'DISARMED' },
                      ],
                      testId: 'agent-processes-desired-filter',
                    },
                  ]}
                  totalCount={procTable.totalItems}
                  filteredCount={procTable.filteredTotal}
                  hasActiveFilter={procTable.hasActiveFilter}
                  onReset={procTable.resetFilters}
                />
              </div>

              <div className="code-table-wrapper code-mt-sm">
                <table className="code-table" data-testid="agent-processes-table">
                  <thead>
                    <tr>
                      <th>架构物理进程</th>
                      <th>所属环境 (CSG)</th>
                      <th>生效端点 (Effective IP:Port)</th>
                      <th>端口策略</th>
                      <th>命令行特征</th>
                      <th>探针就绪状态</th>
                      <th>期望状态</th>
                      <th>操作</th>
                    </tr>
                  </thead>
                  <tbody>
                    {procTable.pageItems.map((proc) => {
                      const isHighlighted = urlProcessId === proc.id;
                      const effPort = proc.effective_listen_port ?? proc.listen_port;
                      const hasOverride =
                        proc.override_listen_port !== undefined && proc.override_listen_port !== null;

                      return (
                        <tr
                          key={proc.id}
                          className={isHighlighted ? 'code-table-row--highlighted' : ''}
                          data-testid={`process-row-${proc.id}`}
                          style={
                            isHighlighted
                              ? { backgroundColor: 'var(--color-bg-hover)', outline: '1px solid var(--color-primary)' }
                              : undefined
                          }
                        >
                          <td>
                            <div style={{ display: 'flex', flexDirection: 'column' }}>
                              <strong className="code-color-primary" data-testid={`proc-name-${proc.id}`}>
                                {proc.arch_process?.name || proc.name}
                              </strong>
                              <span className="code-font-mono code-text-xs code-color-muted">
                                {proc.arch_process?.code || proc.group_name || '默认进程组'}
                              </span>
                            </div>
                          </td>
                          <td>
                            {proc.csg_endpoint ? (
                              <span
                                className="code-badge code-badge--info code-font-mono"
                                data-testid={`proc-csg-env-${proc.id}`}
                              >
                                {proc.csg_endpoint}
                              </span>
                            ) : (
                              <span className="code-color-muted code-text-xs">未区分环境</span>
                            )}
                          </td>
                          <td className="code-font-mono" style={{ fontWeight: 600 }}>
                            {effPort === 0 ? (
                              isMeshTransportProcess(proc) ? (
                                proc.observed_role === 'CLIENT_ONLY' ? (
                                  'dophi_mesh (客户端)'
                                ) : (
                                  'dophi_mesh (内存环)'
                                )
                              ) : (
                                '0 (纯客户端)'
                              )
                            ) : (
                              <>
                                {`${proc.listen_ip || proc.advertise_ip || '127.0.0.1'}:${effPort}`}
                                {isMeshTransportProcess(proc) && (
                                  <span
                                    className="code-badge"
                                    style={{
                                      marginLeft: '6px',
                                      fontSize: '0.675rem',
                                      padding: '0 4px',
                                      background: 'rgba(59, 130, 246, 0.12)',
                                      color: 'var(--color-primary)',
                                    }}
                                  >
                                    dophi_mesh
                                  </span>
                                )}
                              </>
                            )}
                          </td>
                          <td>
                            {hasOverride ? (
                              <span
                                className="code-font-mono"
                                style={{
                                  fontSize: '0.75rem',
                                  color: 'var(--color-warning)',
                                  background: 'rgba(234, 179, 8, 0.1)',
                                  padding: '1px 6px',
                                  borderRadius: 'var(--radius-sm)',
                                }}
                              >
                                覆盖为 :{proc.override_listen_port}
                              </span>
                            ) : (
                              <span className="code-color-muted code-text-xs">
                                继承默认 ({proc.arch_process?.default_listen_port ?? proc.listen_port})
                              </span>
                            )}
                          </td>
                          <td className="code-font-mono code-text-xs code-color-muted">
                            {proc.override_cmd_pattern || proc.cmd_pattern || proc.arch_process?.default_cmd_pattern || '-'}
                          </td>
                          <td>{renderProbeStatusBadge(proc.probe_status, proc.diag_message || proc.probe_status_reason)}</td>
                          <td>
                            <span
                              className="code-badge"
                              style={{
                                background:
                                  proc.probe_desired_state === 'ARMED'
                                    ? 'rgba(34, 197, 94, 0.12)'
                                    : 'var(--color-bg-muted)',
                                color:
                                  proc.probe_desired_state === 'ARMED'
                                    ? 'var(--color-success)'
                                    : 'var(--color-text-muted)',
                              }}
                            >
                              {proc.probe_desired_state || 'ARMED'}
                            </span>
                          </td>
                          <td>
                            <div className="code-table-actions">
                              {canWriteSelectedAgent ? (
                                <>
                                  {(proc.probe_status === 'ERROR' ||
                                    proc.probe_status === 'CAP_DENIED' ||
                                    proc.probe_status === 'NEED_RECONNECT' ||
                                    proc.probe_status === 'WAITING_PROC') && (
                                    <button
                                      type="button"
                                      className="code-btn code-btn--primary code-btn--xs"
                                      data-testid={`rearm-process-${proc.id}`}
                                      onClick={() => void handleRearmAgent(selectedAgent.id)}
                                      title={proc.diag_message || '重试预挂载待命对账并自愈'}
                                    >
                                      重试对账
                                    </button>
                                  )}
                                  {proc.probe_desired_state === 'DISARMED' ? (
                                    <button
                                      type="button"
                                      className="code-btn code-btn--primary code-btn--xs"
                                      data-testid={`arm-process-${proc.id}`}
                                      onClick={() => void handleArmProcess(proc.id)}
                                      title="激活该进程的 eBPF 探针并设为待命"
                                    >
                                      激活探针
                                    </button>
                                  ) : (
                                    <button
                                      type="button"
                                      className="code-btn code-btn--secondary code-btn--xs"
                                      data-testid={`disarm-process-${proc.id}`}
                                      onClick={() => void handleDisarmProcess(proc.id)}
                                      title="卸载该进程的 eBPF 探针"
                                    >
                                      卸载探针
                                    </button>
                                  )}
                                  <button
                                    type="button"
                                    className="code-btn code-btn--danger code-btn--xs"
                                    data-testid={`delete-process-${proc.id}`}
                                    onClick={() => void handleDeleteProcess(proc.id)}
                                  >
                                    删除
                                  </button>
                                </>
                              ) : (
                                <span className="code-color-muted code-text-xs" data-testid={`read-only-${proc.id}`}>
                                  只读
                                </span>
                              )}
                            </div>
                          </td>
                        </tr>
                      );
                    })}
                    {procTable.pageItems.length === 0 && (
                      <tr>
                        <td colSpan={7} className="code-table-empty">
                          {(processes ?? []).length === 0
                            ? '当前 Agent 尚未挂载任何业务进程，请点击上方「挂载进程」'
                            : '当前筛选条件下无匹配的托管进程'}
                        </td>
                      </tr>
                    )}
                  </tbody>
                </table>
              </div>
              {procTable.filteredTotal > 0 && (
                <div className="code-mt-sm">
                  <Pagination {...procTable.paginationProps} />
                </div>
              )}
            </div>
          ) : (
            <div className="code-page-state">请在左侧选择一个 Agent 查看进程映射</div>
          )}
        </div>
      </div>
      )}

      {/* 登记 Agent 弹窗 */}
      <Modal
        open={registerModalOpen}
        onClose={() => setRegisterModalOpen(false)}
        title={registerForm.scope === 'SHARED' ? '登记团队公共 Agent (SHARED)' : '登记我的私有 Agent (PRIVATE)'}
        footer={
          <div className="code-modal-footer">
            <button type="button" className="code-btn code-btn--secondary" onClick={() => setRegisterModalOpen(false)}>
              取消
            </button>
            <button type="button" className="code-btn code-btn--primary" onClick={() => void handleRegister()}>
              登记并探活
            </button>
          </div>
        }
      >
        <div className="code-form">
          {activeProduct && (
            <div
              className="code-alert-banner code-alert-banner--info"
              data-testid="agent-register-product-hint"
              style={{ marginBottom: '0.75rem', padding: '0.5rem 0.75rem', fontSize: '0.8rem' }}
            >
              该 Agent 将自动绑定到当前产品域：<strong>{activeProduct.name} ({activeProduct.identifier})</strong>
            </div>
          )}
          <div className="code-form-item">
            <label className="code-form-label">Agent 唯一名称:</label>
            <input
              type="text"
              className="code-input"
              value={registerForm.name}
              onChange={(e) => setRegisterForm({ ...registerForm, name: e.target.value })}
              placeholder="如 my-dev-agent-01"
            />
          </div>
          <div className="code-form-item">
            <label className="code-form-label">HTTP 管控端点 (遵守 SSRF 安全防腐策略):</label>
            <input
              type="text"
              className="code-input"
              value={registerForm.endpoint}
              onChange={(e) => setRegisterForm({ ...registerForm, endpoint: e.target.value })}
              placeholder="如 http://192.168.56.19:9091"
            />
          </div>
          {registerForm.scope === 'PRIVATE' && (
            <div className="code-form-item">
              <label className="code-form-label">私有 Agent 认领凭证 (ClaimCode - 选填):</label>
              <input
                type="text"
                className="code-input"
                value={registerForm.claim_code}
                onChange={(e) => setRegisterForm({ ...registerForm, claim_code: e.target.value })}
                placeholder="与 Agent 启动时的 --claim-code 一致"
              />
            </div>
          )}
          <div className="code-form-item">
            <label className="code-form-label">说明描述:</label>
            <input
              type="text"
              className="code-input"
              value={registerForm.description}
              onChange={(e) => setRegisterForm({ ...registerForm, description: e.target.value })}
            />
          </div>
        </div>
      </Modal>

      {/* 批量挂载架构进程抽屉 (680px) */}
      {selectedAgent && (
        <AgentProcessMountDrawer
          open={mountDrawerOpen}
          onClose={() => {
            setMountDrawerOpen(false);
            if (searchParams.get('open_mount')) {
              setSearchParams((prev) => {
                const next = new URLSearchParams(prev);
                next.delete('open_mount');
                return next;
              }, { replace: true });
            }
          }}
          agent={selectedAgent}
          existingProcesses={processes}
          onSuccess={() => {
            void (async () => {
              const res = await agentApi.getAgent(selectedAgent.id);
              setProcesses(res.processes ?? []);
              setSelectedAgent(res.agent);
            })();
          }}
        />
      )}

      {/* 强制解锁排他租约弹窗 */}
      <Modal
        open={unlockModalOpen}
        onClose={() => setUnlockModalOpen(false)}
        title="管理员强制释放 Agent 排他租约"
        footer={
          <div className="code-modal-footer">
            <button type="button" className="code-btn code-btn--secondary" onClick={() => setUnlockModalOpen(false)}>
              取消
            </button>
            <button type="button" className="code-btn code-btn--danger" onClick={() => void handleConfirmUnlock()}>
              确认强制解锁
            </button>
          </div>
        }
      >
        <div className="code-form">
          {activeProduct && (
            <div
              className="code-alert-banner code-alert-banner--info"
              data-testid="agent-register-product-hint"
              style={{ marginBottom: '0.75rem', padding: '0.5rem 0.75rem', fontSize: '0.8rem' }}
            >
              该 Agent 将自动绑定到当前产品域：<strong>{activeProduct.name} ({activeProduct.identifier})</strong>
            </div>
          )}
          <div className="code-form-item">
            <label className="code-form-label">强制解锁原因 (将记入系统操作审计日志):</label>
            <textarea
              className="code-textarea"
              value={unlockReason}
              onChange={(e) => setUnlockReason(e.target.value)}
              placeholder="如 前序录制任务异常挂起，持锁人已离线"
            />
          </div>
        </div>
      </Modal>

      <EventInjectionGrantsModal
        open={Boolean(grantModalAgent)}
        onClose={() => setGrantModalAgent(null)}
        agent={grantModalAgent}
        canManage={Boolean(
          grantModalAgent &&
            (isAdmin ||
              (grantModalAgent.scope === 'PRIVATE' &&
                String(grantModalAgent.owner_id) === String(user?.id)))
        )}
      />
    </div>
  );
};

export default AgentManagementPage;

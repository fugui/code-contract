import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useSearchParams } from 'react-router-dom';
import {
  Drawer,
  Modal,
  Pagination,
  Switch,
  TableToolbar,
  useClientTable,
  useConfirm,
  useOutsideClick,
} from '@code/common';
import {
  AlertTriangle,
  BookOpen,
  ChevronDown,
  ChevronRight,
  Compass,
  MoreHorizontal,
  Play,
  Plus,
  RefreshCw,
} from 'lucide-react';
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
import { ProcessConfigModal } from './ProcessConfigModal';
import { EventPoliciesModal } from './EventPoliciesModal';
import './AgentManagementPage.css';

export interface AgentManagementPageProps {
  initialAgent?: Agent | null;
  initialAgents?: Agent[];
  initialProcesses?: Process[];
  initialEnvironments?: AgentEnvironment[];
  initialDriftEvents?: AgentEnvDriftEvent[];
}

const ENV_HEALTH_META: Record<
  AgentEnvHealthStatus,
  { label: string; modClass: string }
> = {
  HEALTHY: { label: '健康 HEALTHY', modClass: 'agent-env-pill__status--healthy' },
  DRIFTED: { label: '存在漂移 DRIFTED', modClass: 'agent-env-pill__status--drifted' },
  DEGRADED: { label: '状态退化 DEGRADED', modClass: 'agent-env-pill__status--degraded' },
  OFFLINE: { label: '离线 OFFLINE', modClass: 'agent-env-pill__status--offline' },
};

const DRIFT_EVENT_META: Record<string, { label: string; badgeClass: string }> = {
  DIAL_TARGET_ADAPTED: { label: '自动适配', badgeClass: 'code-badge code-badge--warning' },
  DIAL_TARGET_DRIFT: { label: '门禁漂移拦截', badgeClass: 'code-badge code-badge--danger' },
  PORT_DRIFT: { label: '端口漂移', badgeClass: 'code-badge code-badge--warning' },
  PROCESS_STALE: { label: '进程失联', badgeClass: 'code-badge code-badge--secondary' },
};

const PROBE_STATUS_META: Record<
  string,
  { label: string; pillClass: string; testId: string; defaultTitle: string }
> = {
  READY: {
    label: '就绪',
    pillClass: 'agent-probe-pill agent-probe-pill--ready',
    testId: 'probe-badge-ready',
    defaultTitle: '探针就绪且心跳健康',
  },
  NEED_RECONNECT: {
    label: '需重启重连',
    pillClass: 'agent-probe-pill agent-probe-pill--warning',
    testId: 'probe-badge-need-reconnect',
    defaultTitle: '检测到存量长连接，需重启业务进程生效',
  },
  WAITING_PROC: {
    label: '等待进程',
    pillClass: 'agent-probe-pill agent-probe-pill--info',
    testId: 'probe-badge-waiting-proc',
    defaultTitle: '等待宿主机目标进程启动',
  },
  MONITORING: {
    label: '录制中',
    pillClass: 'agent-probe-pill agent-probe-pill--purple',
    testId: 'probe-badge-monitoring',
    defaultTitle: '录制监控中',
  },
  DISARMED: {
    label: '已停用',
    pillClass: 'agent-probe-pill agent-probe-pill--muted',
    testId: 'probe-badge-disarmed',
    defaultTitle: '探针未启用',
  },
  OFFLINE: {
    label: 'Agent 离线',
    pillClass: 'agent-probe-pill agent-probe-pill--muted',
    testId: 'probe-badge-offline',
    defaultTitle: 'Agent 宿主机离线',
  },
  CAP_DENIED: {
    label: '权限不足',
    pillClass: 'agent-probe-pill agent-probe-pill--danger',
    testId: 'probe-badge-cap-denied',
    defaultTitle: '缺少 CAP_BPF / root 特权',
  },
  ERROR: {
    label: '探针异常',
    pillClass: 'agent-probe-pill agent-probe-pill--danger',
    testId: 'probe-badge-error',
    defaultTitle: '探针异常',
  },
};

function getProbeStatusFilterLabel(status: string): string {
  return PROBE_STATUS_META[status]?.label || status;
}

export const AgentManagementPage: React.FC<AgentManagementPageProps> = ({
  initialAgent = null,
  initialAgents,
  initialProcesses = [],
  initialEnvironments = [],
  initialDriftEvents = [],
}) => {
  const navigate = useModuleNavigate();
  const [searchParams, setSearchParams] = useSearchParams();
  const { user } = useModuleUser();
  const { activeProduct, activeProductId } = useProductContext();
  const toast = useToast();
  const confirmDialog = useConfirm();
  const isAdmin = Boolean(user?.is_module_admin || user?.is_super_admin);

  const rawScope = searchParams.get('scope');
  const isLegacyInstallUrl = rawScope === 'INSTALL';
  const scopeParam: AgentScopeType =
    rawScope === 'PRIVATE'
      ? 'PRIVATE'
      : rawScope === 'SHARED'
      ? 'SHARED'
      : isLegacyInstallUrl
      ? isAdmin
        ? 'SHARED'
        : 'PRIVATE'
      : 'SHARED';

  const urlAgentId = searchParams.get('agent_id') || '';
  const urlProcessId = searchParams.get('process_id') || '';
  const allOwnersParam = searchParams.get('all_owners') === 'true';
  const isAllOwners = Boolean(isAdmin && scopeParam === 'PRIVATE' && allOwnersParam);

  const { page, pageSize, setPage, setPageSize } = useUrlPagination({
    defaultPageSize: 25,
  });

  const [agents, setAgents] = useState<Agent[]>(
    () => initialAgents ?? (initialAgent ? [initialAgent] : [])
  );
  const [totalAgents, setTotalAgents] = useState<number>(
    () => (initialAgents ? initialAgents.length : initialAgent ? 1 : 0)
  );
  const [sharedCount, setSharedCount] = useState<number | undefined>(() =>
    initialAgents
      ? initialAgents.filter((a) => a.scope === 'SHARED').length
      : initialAgent?.scope === 'SHARED'
      ? 1
      : undefined
  );
  const [privateCount, setPrivateCount] = useState<number | undefined>(() =>
    initialAgents
      ? initialAgents.filter((a) => a.scope === 'PRIVATE').length
      : initialAgent?.scope === 'PRIVATE'
      ? 1
      : undefined
  );
  const [agentSearch, setAgentSearch] = useState('');
  const [loading, setLoading] = useState(false);

  const [selectedAgent, setSelectedAgent] = useState<Agent | null>(initialAgent);
  const [processes, setProcesses] = useState<Process[]>(initialProcesses);
  const [agentEnvironments, setAgentEnvironments] = useState<AgentEnvironment[]>(initialEnvironments);
  const [driftEvents, setDriftEvents] = useState<AgentEnvDriftEvent[]>(initialDriftEvents);
  const [driftExpanded, setDriftExpanded] = useState(false);

  const [installGuideOpen, setInstallGuideOpen] = useState(isLegacyInstallUrl);
  const [mountDrawerOpen, setMountDrawerOpen] = useState(false);
  const [configProcess, setConfigProcess] = useState<Process | null>(null);
  const [policyModalAgent, setPolicyModalAgent] = useState<Agent | null>(null);
  const [togglingProcId, setTogglingProcId] = useState<string | null>(null);

  const [moreMenuOpen, setMoreMenuOpen] = useState(false);
  const moreMenuRef = useRef<HTMLDivElement>(null);
  useOutsideClick(moreMenuRef, () => setMoreMenuOpen(false));

  const [registerModalOpen, setRegisterModalOpen] = useState(false);
  const [registerForm, setRegisterForm] = useState<{
    name: string;
    endpoint: string;
    scope: AgentScopeType;
    claim_code: string;
    description: string;
  }>({
    name: '',
    endpoint: 'http://127.0.0.1:9091',
    scope: isAdmin && scopeParam === 'SHARED' ? 'SHARED' : 'PRIVATE',
    claim_code: '',
    description: '',
  });

  const [unlockModalOpen, setUnlockModalOpen] = useState(false);
  const [unlockAgentId, setUnlockAgentId] = useState<string>('');
  const [unlockReason, setUnlockReason] = useState<string>('');

  const canRegisterInCurrentScope = isAdmin || scopeParam === 'PRIVATE';

  const openRegisterModal = useCallback(
    (preferredScope?: AgentScopeType) => {
      const targetScope: AgentScopeType = isAdmin
        ? preferredScope ?? scopeParam
        : 'PRIVATE';
      setRegisterForm({
        name: '',
        endpoint: 'http://127.0.0.1:9091',
        scope: targetScope,
        claim_code: '',
        description: '',
      });
      setRegisterModalOpen(true);
    },
    [isAdmin, scopeParam]
  );

  // 兼容旧链接 ?scope=INSTALL：打开抽屉并归位 URL
  useEffect(() => {
    if (isLegacyInstallUrl) {
      setInstallGuideOpen(true);
      setSearchParams(
        (prev) => {
          const next = new URLSearchParams(prev);
          next.set('scope', isAdmin ? 'SHARED' : 'PRIVATE');
          return next;
        },
        { replace: true }
      );
    }
  }, [isLegacyInstallUrl, isAdmin, setSearchParams]);

  // ESC 关闭更多下拉菜单
  useEffect(() => {
    if (!moreMenuOpen) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setMoreMenuOpen(false);
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [moreMenuOpen]);

  const probeStatusOptions = useMemo(() => {
    const statuses = Array.from(
      new Set((processes ?? []).map((p) => p.probe_status || '').filter(Boolean))
    ).sort();
    return [
      { value: 'ALL', label: '全部探针状态' },
      ...statuses.map((s) => ({ value: s, label: getProbeStatusFilterLabel(s) })),
    ];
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
    defaultFilters: { probeStatus: 'ALL', csgEndpoint: 'ALL' },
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
      csgEndpoint: (proc, val) => (proc.csg_endpoint || '') === val,
    },
  });

  const { setPage: setProcPage, pageSize: procPageSize, filteredItems: filteredProcs } = procTable;

  useEffect(() => {
    if (!urlProcessId || filteredProcs.length === 0) return;
    const idx = filteredProcs.findIndex((p) => String(p.id) === String(urlProcessId));
    if (idx >= 0) {
      setProcPage(Math.floor(idx / procPageSize) + 1);
    }
  }, [urlProcessId, filteredProcs, procPageSize, setProcPage]);

  const canWriteSelectedAgent = useMemo(() => {
    if (isAdmin) return true;
    if (!selectedAgent) return false;
    if (selectedAgent.scope === 'SHARED') return false;
    if (!selectedAgent.owner_id) return true;
    return String(selectedAgent.owner_id) === String(user?.id);
  }, [isAdmin, selectedAgent, user]);

  // 解析 URL ?agent_id=<id>&open_mount=1（Anti-IDOR 守卫）
  const openMountParam = searchParams.get('open_mount');
  useEffect(() => {
    if (!selectedAgent || openMountParam !== '1') return;
    if (canWriteSelectedAgent) {
      setMountDrawerOpen(true);
    } else {
      toast.warning('您无权编辑该 Agent 的进程挂载');
      setSearchParams(
        (prev) => {
          const next = new URLSearchParams(prev);
          next.delete('open_mount');
          return next;
        },
        { replace: true }
      );
    }
  }, [selectedAgent, canWriteSelectedAgent, openMountParam, setSearchParams, toast]);

  const loadScopeCounts = useCallback(async () => {
    try {
      const [sharedRes, privateRes] = await Promise.all([
        agentApi.listAgents({ scope: 'SHARED', page: 1, page_size: 1 }),
        agentApi.listAgents({ scope: 'PRIVATE', page: 1, page_size: 1 }),
      ]);
      setSharedCount(sharedRes.total ?? 0);
      setPrivateCount(privateRes.total ?? 0);
    } catch {
      // 计数查询失败不阻塞主列表
    }
  }, []);

  const loadAgents = useCallback(async () => {
    setLoading(true);
    try {
      const res = await agentApi.listAgents({
        scope: scopeParam,
        all_owners: isAllOwners,
        search: agentSearch.trim() || undefined,
        page,
        page_size: pageSize,
      });
      const items = res.items ?? [];
      setAgents(items);
      setTotalAgents(res.total ?? 0);
      if (!agentSearch.trim() && !isAllOwners) {
        if (scopeParam === 'SHARED') setSharedCount(res.total ?? 0);
        else setPrivateCount(res.total ?? 0);
      }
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
      } else {
        setSelectedAgent(null);
        setProcesses([]);
        setAgentEnvironments([]);
        setDriftEvents([]);
      }
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '加载 Agent 列表失败');
    } finally {
      setLoading(false);
    }
  }, [scopeParam, isAllOwners, agentSearch, page, pageSize, urlAgentId, toast]);

  useEffect(() => {
    void loadAgents();
    void loadScopeCounts();
  }, [loadAgents, loadScopeCounts, activeProductId]);

  const refreshSelectedAgent = useCallback(
    async (agentId: string) => {
      const res = await agentApi.getAgent(agentId);
      setSelectedAgent(res.agent);
      setProcesses(res.processes ?? []);
      setAgents((prev) => prev.map((a) => (a.id === res.agent.id ? { ...a, ...res.agent } : a)));
    },
    []
  );

  const [binding, setBinding] = useState(false);
  const bindVersion = async (version?: number) => {
    if (!selectedAgent || !canWriteSelectedAgent || selectedAgent.lease_type || binding) return;
    setBinding(true);
    try {
      const updated = await agentApi.updateAgent(selectedAgent.id, {
        bound_version_id: version ?? null,
      });
      setSelectedAgent((current) =>
        current?.id === selectedAgent.id
          ? { ...current, bound_version_id: updated.bound_version_id }
          : current
      );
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
          // 环境健康接口失败不阻塞主表格展示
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
    setAgentSearch('');
    setSelectedAgent(null);
    setProcesses([]);
    setAgentEnvironments([]);
    setDriftEvents([]);
    setDriftExpanded(false);
    setMoreMenuOpen(false);
  };

  const handleHandshake = async (agentId: string) => {
    setMoreMenuOpen(false);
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
    if (!registerForm.name.trim() || !registerForm.endpoint.trim()) {
      toast.error('请填写完整名称与端点地址');
      return;
    }
    try {
      const created = await agentApi.registerAgent({
        ...registerForm,
        name: registerForm.name.trim(),
        endpoint: registerForm.endpoint.trim(),
      });
      toast.success('Agent 登记成功并已完成握手校验');
      setRegisterModalOpen(false);
      if (registerForm.scope !== scopeParam) {
        setSearchParams((prev) => {
          const next = new URLSearchParams(prev);
          next.set('scope', registerForm.scope);
          next.set('page', '1');
          next.set('agent_id', String(created.id));
          return next;
        });
      } else {
        setSelectedAgent(created);
        void loadAgents();
      }
      void loadScopeCounts();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '登记 Agent 失败');
    }
  };

  const handleDeleteAgent = async (agent: Agent) => {
    setMoreMenuOpen(false);
    const ok = await confirmDialog({
      title: `注销 Agent「${agent.name}」`,
      content: `确定要注销该 Agent（${agent.endpoint}）吗？其下挂载的进程记录将被一并移除，该操作不可恢复。`,
      confirmText: '确认注销',
      cancelText: '取消',
      type: 'danger',
    });
    if (!ok) return;
    try {
      await agentApi.deleteAgent(agent.id);
      toast.success('Agent 已注销');
      setSelectedAgent(null);
      setProcesses([]);
      void loadAgents();
      void loadScopeCounts();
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
      await agentApi.forceUnlockAgentLease(unlockAgentId, unlockReason.trim());
      toast.success('排他租约已强制释放并下发自洁');
      setUnlockModalOpen(false);
      void loadAgents();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '强制解锁失败');
    }
  };

  const handleDeleteProcess = async (proc: Process) => {
    const label = proc.arch_process?.name || proc.name;
    const ok = await confirmDialog({
      title: `移除进程「${label}」`,
      content: '移除后该进程将不再参与本 Agent 的探针待命与录制重放，可在「添加进程」中随时重新挂载。',
      confirmText: '确认移除',
      cancelText: '取消',
      type: 'danger',
    });
    if (!ok) return;
    try {
      await agentApi.deleteProcess(proc.id);
      toast.success('进程挂载已移除');
      if (selectedAgent) {
        await refreshSelectedAgent(selectedAgent.id);
      }
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '移除进程失败');
    }
  };

  const handleDisarmAllProbes = async () => {
    if (!selectedAgent) return;
    setMoreMenuOpen(false);
    try {
      const res = await agentApi.disarmAllProbes(selectedAgent.id);
      toast.success(`已停用 ${res.disarmed_count} 个进程探针`);
      await refreshSelectedAgent(selectedAgent.id);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '一键停用探针失败');
    }
  };

  const handleArmAllProbes = async () => {
    if (!selectedAgent) return;
    setMoreMenuOpen(false);
    try {
      const res = await agentApi.armAllProbes(selectedAgent.id);
      toast.success(res.message || '已一键激活全部探针');
      await refreshSelectedAgent(selectedAgent.id);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '一键激活探针失败');
    }
  };

  const handleRearmAgent = async (agentId: string) => {
    setMoreMenuOpen(false);
    try {
      const res = await agentApi.rearmAgentProbes(agentId);
      if (res.has_error) {
        toast.warning(res.message);
      } else {
        toast.success(res.message || '探针预挂载对账成功');
      }
      if (res.processes) setProcesses(res.processes);
      if (res.agent) setSelectedAgent(res.agent);
      await loadAgents();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '探针重试对账失败');
    }
  };

  const handleToggleProcessProbe = async (proc: Process, nextArmed: boolean) => {
    if (!selectedAgent || togglingProcId === proc.id) return;
    setTogglingProcId(proc.id);
    try {
      if (nextArmed) {
        await agentApi.armProcessProbe(proc.id);
        toast.success(`已启用「${proc.arch_process?.name || proc.name}」探针`);
      } else {
        try {
          await agentApi.disarmProcessProbe(proc.id);
          toast.success(`已停用「${proc.arch_process?.name || proc.name}」探针`);
        } catch (err: unknown) {
          const errMsg = err instanceof Error ? err.message : String(err);
          if (errMsg.includes('409') || errMsg.includes('录制') || errMsg.includes('force')) {
            const forceOk = await confirmDialog({
              title: '该进程正在任务中',
              content: '该进程当前关联正在进行的录制或重放任务，强行停用可能导致数据缺失。确认强制停用探针吗？',
              confirmText: '强制停用',
              cancelText: '取消',
              type: 'warning',
            });
            if (!forceOk) return;
            await agentApi.disarmProcessProbe(proc.id, true);
            toast.success('已强制停用进程探针');
          } else {
            throw err;
          }
        }
      }
      await refreshSelectedAgent(selectedAgent.id);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : nextArmed ? '启用探针失败' : '停用探针失败');
    } finally {
      setTogglingProcId(null);
    }
  };

  const renderProbeStatusCell = (proc: Process) => {
    const status = proc.probe_status || (proc.probe_desired_state === 'DISARMED' ? 'DISARMED' : 'ERROR');
    const meta = PROBE_STATUS_META[status] ?? {
      label: status || '未知状态',
      pillClass: 'agent-probe-pill agent-probe-pill--danger',
      testId: 'probe-badge-error',
      defaultTitle: status || '探针异常',
    };
    const diag = proc.diag_message || proc.probe_status_reason;
    const canRetry =
      canWriteSelectedAgent &&
      selectedAgent &&
      (status === 'ERROR' ||
        status === 'CAP_DENIED' ||
        status === 'NEED_RECONNECT' ||
        status === 'WAITING_PROC');

    return (
      <div className="agent-probe-status">
        <span
          className={meta.pillClass}
          title={diag || meta.defaultTitle}
          data-testid={meta.testId}
        >
          {meta.label}
        </span>
        {diag && (
          <span className="agent-probe-status__diag" title={diag}>
            {diag}
          </span>
        )}
        {canRetry && (
          <button
            type="button"
            className="agent-probe-status__retry"
            data-testid={`rearm-process-${proc.id}`}
            onClick={() => void handleRearmAgent(selectedAgent.id)}
            title={diag || '重试预挂载待命对账并自愈'}
          >
            重试对账
          </button>
        )}
      </div>
    );
  };

  const allProcessesDisarmed =
    processes.length > 0 && processes.every((p) => p.probe_desired_state === 'DISARMED');
  const showEmptyOnboarding = !loading && agents.length === 0 && !agentSearch.trim() && !selectedAgent;
  const canDeleteSelectedAgent = Boolean(
    selectedAgent &&
      (isAdmin ||
        (selectedAgent.scope === 'PRIVATE' &&
          (!selectedAgent.owner_id || String(selectedAgent.owner_id) === String(user?.id))))
  );
  const latestDrift = driftEvents[0] ?? null;

  return (
    <div className="code-workbench-page code-agent-workbench" data-testid="agent-management-page">
      {/* 顶栏 */}
      <div className="code-workbench-header">
        <div className="code-workbench-title-group">
          <h2 className="code-workbench-title">Agent 与进程</h2>
          <span className="code-workbench-subtitle">
            管理宿主机节点、纳管运行进程与探针状态，一站式准备录制与重放环境。
          </span>
        </div>

        <div className="code-header-actions">
          <button
            type="button"
            className="code-btn code-btn--secondary"
            data-testid="open-install-guide-btn"
            onClick={() => setInstallGuideOpen(true)}
          >
            <BookOpen size={14} />
            <span>接入指引</span>
          </button>
          {canRegisterInCurrentScope && (
            <button
              type="button"
              className="code-btn code-btn--primary"
              data-testid="register-agent-btn"
              onClick={() => openRegisterModal(scopeParam)}
            >
              <Plus size={14} />
              <span>登记 Agent</span>
            </button>
          )}
        </div>
      </div>

      {/* 下划线纯数据作用域 Tab */}
      <AgentScopeTabs
        currentScope={scopeParam}
        onChangeScope={handleScopeChange}
        sharedCount={sharedCount}
        privateCount={privateCount}
      />

      {showEmptyOnboarding ? (
        <div
          className="agent-onboarding-empty"
          data-testid={
            scopeParam === 'PRIVATE' ? 'private-agent-empty-guide' : 'shared-agent-empty-guide'
          }
        >
          <div className="agent-onboarding-empty__header">
            <h3 className="agent-onboarding-empty__title">
              {scopeParam === 'PRIVATE'
                ? '尚未登记个人私有 Agent'
                : '尚未登记团队公共 Agent'}
            </h3>
            <p className="agent-onboarding-empty__desc">
              {scopeParam === 'PRIVATE'
                ? '私有 Agent 运行在您的开发机或测试虚机上，支持独占的 eBPF 调用录制与单机调试。只需两步即可接入。'
                : '团队公共 Agent 供全员共享查看环境实况、契约服务与发起协同录制重放。只需两步即可接入。'}
            </p>
          </div>

          <div className="agent-onboarding-empty__steps">
            <div className="agent-onboarding-step">
              <span className="agent-onboarding-step__num">1</span>
              <h4 className="agent-onboarding-step__title">在目标主机下载并启动 Agent</h4>
              <p className="agent-onboarding-step__desc">
                获取单二进制可执行文件，执行环境体检并常驻启动（零外部依赖，推荐 sudo）。
              </p>
              <div className="agent-onboarding-step__action">
                <button
                  type="button"
                  className="code-btn code-btn--secondary code-btn--sm"
                  data-testid="empty-guide-to-install-btn"
                  onClick={() => setInstallGuideOpen(true)}
                >
                  查看下载与启动指引
                </button>
              </div>
            </div>

            <div className="agent-onboarding-step">
              <span className="agent-onboarding-step__num">2</span>
              <h4 className="agent-onboarding-step__title">填写端点地址完成纳管</h4>
              <p className="agent-onboarding-step__desc">
                {canRegisterInCurrentScope
                  ? 'Agent 启动后，在此登记节点名称与 HTTP 管控端点，平台将自动探活并校验内核能力。'
                  : '登记团队公共 Agent 需要模块管理员权限；您也可以切换到「我的私有」登记个人调试节点。'}
              </p>
              <div className="agent-onboarding-step__action">
                {canRegisterInCurrentScope ? (
                  <button
                    type="button"
                    className="code-btn code-btn--primary code-btn--sm"
                    data-testid="empty-guide-direct-register-btn"
                    onClick={() => openRegisterModal(scopeParam)}
                  >
                    + 登记 Agent
                  </button>
                ) : (
                  <button
                    type="button"
                    className="code-btn code-btn--primary code-btn--sm"
                    onClick={() => handleScopeChange('PRIVATE')}
                  >
                    切换到「我的私有」登记
                  </button>
                )}
              </div>
            </div>
          </div>
        </div>
      ) : (
        <div className="agent-split-layout">
          {/* 左栏：精简 Agent 列表 */}
          <div className="agent-list-pane">
            <div className="agent-list-pane__header">
              <span className="agent-list-pane__title">
                {scopeParam === 'SHARED'
                  ? '团队公共'
                  : isAllOwners
                  ? '全量私有（管理员）'
                  : '我的私有'}{' '}
                ({totalAgents})
              </span>
              {isAdmin && scopeParam === 'PRIVATE' && (
                <label className="agent-all-owners-toggle">
                  <input
                    type="checkbox"
                    data-testid="toggle-all-owners-checkbox"
                    checked={isAllOwners}
                    onChange={(e) => {
                      setSearchParams((prev) => {
                        const next = new URLSearchParams(prev);
                        if (e.target.checked) next.set('all_owners', 'true');
                        else next.delete('all_owners');
                        next.set('page', '1');
                        return next;
                      });
                    }}
                  />
                  <span>全量同事</span>
                </label>
              )}
            </div>

            <input
              type="text"
              className="code-input agent-list-search"
              placeholder="搜索 Agent 名称或地址..."
              value={agentSearch}
              onChange={(e) => {
                setAgentSearch(e.target.value);
                setPage(1);
              }}
              data-testid="agent-list-search"
            />

            {loading ? (
              <div className="code-page-state">正在加载 Agent 列表...</div>
            ) : agents.length === 0 ? (
              <div className="code-page-state">未找到匹配的 Agent</div>
            ) : (
              <div className="agent-cards-stack">
                {agents.map((ag) => {
                  const isSelected = selectedAgent?.id === ag.id;
                  const isOnline = ag.status === 'ONLINE';
                  return (
                    <button
                      type="button"
                      key={ag.id}
                      className={`agent-slim-card ${isSelected ? 'agent-slim-card--selected' : ''}`}
                      data-testid={`agent-card-${ag.id}`}
                      onClick={() => {
                        setSelectedAgent(ag);
                        setMoreMenuOpen(false);
                        setDriftExpanded(false);
                        setSearchParams((prev) => {
                          const next = new URLSearchParams(prev);
                          next.set('agent_id', ag.id);
                          next.delete('open_mount');
                          return next;
                        });
                      }}
                    >
                      <div className="agent-slim-card__top">
                        <span className="agent-slim-card__name">{ag.name}</span>
                        <span
                          className={`agent-slim-card__status ${
                            isOnline
                              ? 'agent-slim-card__status--online'
                              : 'agent-slim-card__status--offline'
                          }`}
                        >
                          <span className="agent-slim-card__dot" />
                          <span>{isOnline ? '在线' : '离线'}</span>
                        </span>
                      </div>

                      <div className="agent-slim-card__endpoint code-font-mono">{ag.endpoint}</div>

                      <div className="agent-slim-card__meta">
                        <span>
                          {ag.lease_type ? (
                            <span className="agent-slim-card__lease">
                              {ag.lease_type === 'RECORDING' ? '录制中' : '重放中'}
                            </span>
                          ) : (
                            '空闲'
                          )}
                          {' · '}
                          {ag.processes_count ?? 0} 个进程
                        </span>
                        {isAllOwners && ag.scope === 'PRIVATE' && (
                          <span className="agent-slim-card__owner">
                            {ag.owner?.name ||
                              ag.owner?.username ||
                              ag.owner_name ||
                              (ag.owner_id ? `用户 #${ag.owner_id}` : '')}
                          </span>
                        )}
                      </div>
                    </button>
                  );
                })}
              </div>
            )}

            {totalAgents > pageSize && (
              <div className="code-page-pagination">
                <Pagination
                  totalItems={totalAgents}
                  page={page}
                  pageSize={pageSize}
                  onPageChange={setPage}
                  onPageSizeChange={setPageSize}
                />
              </div>
            )}
          </div>

          {/* 右栏：Agent 详情与 5 列进程表 */}
          <div className="agent-detail-pane">
            {selectedAgent ? (
              <>
                {/* 精简双行详情头 */}
                <div className="agent-detail-header">
                  <div className="agent-detail-header__top">
                    <div className="agent-detail-header__title-wrap">
                      <h3 className="agent-detail-header__title">{selectedAgent.name}</h3>
                      <span
                        className={`agent-slim-card__status ${
                          selectedAgent.status === 'ONLINE'
                            ? 'agent-slim-card__status--online'
                            : 'agent-slim-card__status--offline'
                        }`}
                      >
                        <span className="agent-slim-card__dot" />
                        <span>{selectedAgent.status === 'ONLINE' ? '在线' : '离线'}</span>
                      </span>
                      <AgentLeaseStatusBadge
                        agent={selectedAgent}
                        isAdmin={isAdmin}
                        onForceUnlock={(id) => {
                          setUnlockAgentId(id);
                          setUnlockReason('');
                          setUnlockModalOpen(true);
                        }}
                      />
                    </div>

                    <div className="agent-detail-header__actions">
                      {canWriteSelectedAgent && (
                        <button
                          type="button"
                          className="code-btn code-btn--primary code-btn--sm"
                          data-testid="batch-mount-btn"
                          onClick={() => setMountDrawerOpen(true)}
                        >
                          <Plus size={14} />
                          <span>添加进程</span>
                        </button>
                      )}

                      <button
                        type="button"
                        className="code-btn code-btn--secondary code-btn--sm"
                        data-testid="start-record-btn"
                        disabled={
                          selectedAgent.status !== 'ONLINE' ||
                          Boolean(selectedAgent.lease_type) ||
                          processes.length === 0
                        }
                        title={
                          selectedAgent.status !== 'ONLINE'
                            ? 'Agent 处于离线状态，无法发起录制'
                            : selectedAgent.lease_type
                            ? `Agent 已被占用 (${selectedAgent.lease_type})`
                            : processes.length === 0
                            ? '尚未添加任何业务进程'
                            : '前往调用录制工作台发起录制'
                        }
                        onClick={() => {
                          if (
                            selectedAgent.status === 'ONLINE' &&
                            !selectedAgent.lease_type &&
                            processes.length > 0
                          ) {
                            navigate(`/record?auto_start=1&agent_id=${selectedAgent.id}`);
                          }
                        }}
                      >
                        <Play size={13} />
                        <span>发起录制</span>
                      </button>

                      <div className="agent-more-wrap" ref={moreMenuRef}>
                        <button
                          type="button"
                          className="code-btn code-btn--secondary code-btn--sm"
                          data-testid="agent-more-actions-btn"
                          aria-haspopup="menu"
                          aria-expanded={moreMenuOpen}
                          onClick={() => setMoreMenuOpen((v) => !v)}
                        >
                          <MoreHorizontal size={14} />
                          <span>更多</span>
                        </button>

                        <div
                          role="menu"
                          className={`agent-more-menu ${moreMenuOpen ? 'agent-more-menu--open' : ''}`}
                        >
                          <button
                            type="button"
                            role="menuitem"
                            className="agent-more-menu__item"
                            onClick={() => void handleHandshake(selectedAgent.id)}
                          >
                            <span>探活检查</span>
                          </button>

                          <button
                            type="button"
                            role="menuitem"
                            className="agent-more-menu__item"
                            data-testid="open-discovery-workbench-link"
                            onClick={() => {
                              setMoreMenuOpen(false);
                              navigate(`/discovery?agent_id=${selectedAgent.id}`);
                            }}
                          >
                            <span>前往现网发现工作台</span>
                            <Compass size={13} />
                          </button>

                          {canWriteSelectedAgent && (
                            <>
                              <div className="agent-more-menu__divider" />
                              {allProcessesDisarmed ? (
                                <button
                                  type="button"
                                  role="menuitem"
                                  className="agent-more-menu__item"
                                  data-testid="arm-all-probes-btn"
                                  onClick={() => void handleArmAllProbes()}
                                >
                                  <span>一键激活全部探针</span>
                                </button>
                              ) : (
                                <button
                                  type="button"
                                  role="menuitem"
                                  className="agent-more-menu__item"
                                  data-testid="disarm-all-probes-btn"
                                  disabled={processes.length === 0}
                                  onClick={() => void handleDisarmAllProbes()}
                                >
                                  <span>一键停用全部探针</span>
                                </button>
                              )}
                              <button
                                type="button"
                                role="menuitem"
                                className="agent-more-menu__item"
                                data-testid="rearm-agent-probes-btn"
                                disabled={
                                  selectedAgent.status !== 'ONLINE' ||
                                  Boolean(selectedAgent.lease_type) ||
                                  processes.length === 0
                                }
                                onClick={() => void handleRearmAgent(selectedAgent.id)}
                              >
                                <span>探针立即对账</span>
                                <RefreshCw size={13} />
                              </button>
                            </>
                          )}

                          {selectedAgent.scope === 'SHARED' && (
                            <>
                              <div className="agent-more-menu__divider" />
                              <button
                                type="button"
                                role="menuitem"
                                className="agent-more-menu__item"
                                data-testid={`agent-event-policy-btn-${selectedAgent.id}`}
                                onClick={() => {
                                  setMoreMenuOpen(false);
                                  setPolicyModalAgent(selectedAgent);
                                }}
                              >
                                <span>事件注入策略</span>
                              </button>
                            </>
                          )}

                          {canDeleteSelectedAgent && (
                            <>
                              <div className="agent-more-menu__divider" />
                              <button
                                type="button"
                                role="menuitem"
                                className="agent-more-menu__item agent-more-menu__item--danger"
                                data-testid={`delete-agent-${selectedAgent.id}`}
                                onClick={() => void handleDeleteAgent(selectedAgent)}
                              >
                                <span>注销 Agent</span>
                              </button>
                            </>
                          )}
                        </div>
                      </div>
                    </div>
                  </div>

                  <div className="agent-detail-header__meta">
                    <div className="agent-detail-header__caps">
                      <code className="code-font-mono">{selectedAgent.endpoint}</code>
                      <span>·</span>
                      <span
                        className={`agent-cap-pill ${
                          selectedAgent.has_ebpf_cap ? 'agent-cap-pill--ok' : 'agent-cap-pill--err'
                        }`}
                        title={
                          selectedAgent.cap_detail ||
                          (selectedAgent.has_ebpf_cap ? '具备完整 root/eBPF 权限' : '缺少特权')
                        }
                        data-testid={`agent-cap-${selectedAgent.has_ebpf_cap ? 'ready' : 'missing'}-${selectedAgent.id}`}
                      >
                        {selectedAgent.has_ebpf_cap ? 'eBPF ✓' : 'eBPF 缺失'}
                      </span>
                      {selectedAgent.transport_drivers &&
                        selectedAgent.transport_drivers.map((td) => (
                          <span
                            key={td.name}
                            className={`agent-cap-pill ${
                              td.is_available ? 'agent-cap-pill--ok' : 'agent-cap-pill--err'
                            }`}
                            title={
                              td.is_available
                                ? `${td.name} 可用: ${td.transports.join(', ')}`
                                : td.unavailable_reason || '不可用'
                            }
                            data-testid={`driver-cap-${td.name}`}
                          >
                            {td.name === 'builtin-tcp'
                              ? td.is_available
                                ? 'TCP ✓'
                                : 'TCP ✗'
                              : td.name === 'builtin-drt-uprobe'
                              ? td.is_available
                                ? 'dophi_mesh ✓'
                                : 'dophi_mesh ✗'
                              : `${td.name} ${td.is_available ? '✓' : '✗'}`}
                          </span>
                        ))}
                      {selectedAgent.fallback_agent_id && (
                        <span
                          className="agent-cap-pill agent-cap-pill--info"
                          data-testid="fallback-agent-badge"
                        >
                          回退节点 #{selectedAgent.fallback_agent_id}
                        </span>
                      )}
                    </div>

                    <div
                      className="agent-version-inline"
                      title="所有租户共用此契约版本，录制或重放占用期间不可修改。"
                    >
                      <ContractVersionSelect
                        key={selectedAgent.id}
                        label="Agent 契约版本"
                        placeholder="跟随产品默认"
                        activeOnly
                        value={selectedAgent.bound_version_id}
                        onChange={bindVersion}
                        disabled={
                          binding || !canWriteSelectedAgent || Boolean(selectedAgent.lease_type)
                        }
                      />
                    </div>
                  </div>
                </div>

                {/* 紧凑环境健康筛选胶囊条 */}
                {agentEnvironments.length > 0 && (
                  <div className="agent-env-pills" data-testid="agent-env-health-bar">
                    <button
                      type="button"
                      className={`agent-env-pill ${
                        procTable.filters.csgEndpoint === 'ALL' ? 'agent-env-pill--active' : ''
                      }`}
                      onClick={() => procTable.setFilter('csgEndpoint', 'ALL')}
                    >
                      <span>全部环境</span>
                      <span className="code-color-muted">{processes.length}</span>
                    </button>

                    {agentEnvironments.map((env) => {
                      const statusKey: AgentEnvHealthStatus = env.health_status ?? 'HEALTHY';
                      const meta = ENV_HEALTH_META[statusKey] ?? ENV_HEALTH_META.HEALTHY;
                      const envKey = env.csg_endpoint || 'default';
                      const isActive = Boolean(
                        env.csg_endpoint && procTable.filters.csgEndpoint === env.csg_endpoint
                      );
                      const discoverUrl = `/discovery?agent_id=${selectedAgent.id}${
                        env.csg_endpoint ? `&csg_addr=${encodeURIComponent(env.csg_endpoint)}` : ''
                      }&refresh=1`;

                      return (
                        <div
                          key={envKey}
                          role="button"
                          tabIndex={0}
                          data-testid={`env-health-badge-${envKey}`}
                          className={`agent-env-pill ${isActive ? 'agent-env-pill--active' : ''}`}
                          onClick={() => {
                            if (!env.csg_endpoint) return;
                            procTable.setFilter(
                              'csgEndpoint',
                              isActive ? 'ALL' : env.csg_endpoint
                            );
                          }}
                          onKeyDown={(e) => {
                            if ((e.key === 'Enter' || e.key === ' ') && env.csg_endpoint) {
                              e.preventDefault();
                              procTable.setFilter(
                                'csgEndpoint',
                                isActive ? 'ALL' : env.csg_endpoint
                              );
                            }
                          }}
                        >
                          <code className="code-font-mono">
                            {env.csg_endpoint || '默认环境'}
                          </code>
                          <span className={`agent-env-pill__status ${meta.modClass}`}>
                            {meta.label}
                          </span>
                          <span className="code-color-muted">
                            {env.ready_process_count ?? 0}/{env.mounted_count}
                          </span>
                          <button
                            type="button"
                            className="agent-env-pill__refresh"
                            data-testid={`btn-rediscover-env-${envKey}`}
                            title="前往现网发现重新扫描该环境"
                            onClick={(e) => {
                              e.stopPropagation();
                              navigate(discoverUrl);
                            }}
                          >
                            刷新
                          </button>
                        </div>
                      );
                    })}
                  </div>
                )}

                {/* 默认折叠的漂移告警横幅 */}
                {driftEvents.length > 0 && (
                  <div className="agent-drift-banner" data-testid="agent-drift-events-panel">
                    <div className="agent-drift-banner__summary">
                      <div className="agent-drift-banner__summary-main">
                        <AlertTriangle size={14} style={{ color: 'var(--color-warning)' }} />
                        <span>
                          近期检测到 <strong>{driftEvents.length}</strong> 条地址漂移与环境健康事件
                        </span>
                        {latestDrift?.registered_dial_addr && latestDrift?.resolved_dial_addr && (
                          <span className="agent-drift-item__addr code-font-mono">
                            {latestDrift.registered_dial_addr} ➔ {latestDrift.resolved_dial_addr}
                          </span>
                        )}
                      </div>
                      <div className="agent-drift-banner__summary-actions">
                        <button
                          type="button"
                          className="code-btn-text code-text-xs"
                          data-testid="toggle-drift-events-btn"
                          onClick={() => setDriftExpanded((v) => !v)}
                        >
                          {driftExpanded ? (
                            <>
                              <ChevronDown size={13} /> 收起详情
                            </>
                          ) : (
                            <>
                              <ChevronRight size={13} /> 展开详情
                            </>
                          )}
                        </button>
                        <button
                          type="button"
                          className="code-btn-text code-text-xs"
                          onClick={() =>
                            navigate(`/discovery?agent_id=${selectedAgent.id}&refresh=1`)
                          }
                        >
                          重新发现 →
                        </button>
                      </div>
                    </div>

                    {driftExpanded && (
                      <div className="agent-drift-banner__list">
                        {driftEvents.slice(0, 6).map((ev) => {
                          const evMeta = DRIFT_EVENT_META[ev.event_type] ?? {
                            label: ev.event_type,
                            badgeClass: 'code-badge code-badge--secondary',
                          };
                          const rediscoverUrl = `/discovery?agent_id=${selectedAgent.id}${
                            ev.csg_endpoint
                              ? `&csg_addr=${encodeURIComponent(ev.csg_endpoint)}`
                              : ''
                          }&refresh=1`;
                          return (
                            <div
                              key={ev.event_id}
                              className="agent-drift-item"
                              data-testid={`drift-event-item-${ev.event_id}`}
                            >
                              <div className="agent-drift-item__main">
                                <span className={evMeta.badgeClass}>{evMeta.label}</span>
                                {ev.csg_endpoint && (
                                  <code className="code-font-mono">{ev.csg_endpoint}</code>
                                )}
                                {ev.registered_dial_addr && ev.resolved_dial_addr && (
                                  <span className="agent-drift-item__addr code-font-mono">
                                    {ev.registered_dial_addr} ➔ {ev.resolved_dial_addr}
                                    {ev.resolve_source ? ` (${ev.resolve_source})` : ''}
                                  </span>
                                )}
                                <span className="code-color-muted">{ev.message}</span>
                              </div>
                              <div style={{ display: 'flex', alignItems: 'center', gap: '0.5rem' }}>
                                <span className="code-font-mono code-text-xs code-color-muted">
                                  {ev.occurred_at}
                                </span>
                                <button
                                  type="button"
                                  className="code-btn code-btn--secondary code-btn--xs"
                                  data-testid={`btn-rediscover-event-${ev.event_id}`}
                                  onClick={() => navigate(rediscoverUrl)}
                                >
                                  重新发现
                                </button>
                              </div>
                            </div>
                          );
                        })}
                      </div>
                    )}
                  </div>
                )}

                {/* 筛选工具栏 */}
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
                  ]}
                  totalCount={procTable.totalItems}
                  filteredCount={procTable.filteredTotal}
                  hasActiveFilter={procTable.hasActiveFilter}
                  onReset={procTable.resetFilters}
                />

                {/* 精简 5 列进程表 */}
                <div className="code-table-wrapper agent-proc-table">
                  <table className="code-table" data-testid="agent-processes-table">
                    <thead>
                      <tr>
                        <th>进程名称</th>
                        <th>监听端点 / 特征</th>
                        <th>探针状态</th>
                        <th style={{ width: 92 }}>探针启用</th>
                        <th style={{ width: 120 }}>操作</th>
                      </tr>
                    </thead>
                    <tbody>
                      {procTable.pageItems.map((proc) => {
                        const isHighlighted = urlProcessId === proc.id;
                        const effPort = proc.effective_listen_port ?? proc.listen_port;
                        const hasOverride =
                          proc.override_listen_port !== undefined &&
                          proc.override_listen_port !== null;
                        const cmdPattern =
                          proc.override_cmd_pattern ||
                          proc.cmd_pattern ||
                          proc.arch_process?.default_cmd_pattern ||
                          '';
                        const isMesh = isMeshTransportProcess(proc);
                        const isArmed = proc.probe_desired_state !== 'DISARMED';

                        return (
                          <tr
                            key={proc.id}
                            className={isHighlighted ? 'code-table-row--highlighted' : ''}
                            data-testid={`process-row-${proc.id}`}
                          >
                            <td>
                              <div className="agent-proc-name">
                                <div className="agent-proc-name__title-row">
                                  <strong
                                    className="code-color-primary"
                                    data-testid={`proc-name-${proc.id}`}
                                  >
                                    {proc.arch_process?.name || proc.name}
                                  </strong>
                                  {proc.csg_endpoint && (
                                    <span
                                      className="code-badge code-badge--info code-font-mono"
                                      data-testid={`proc-csg-env-${proc.id}`}
                                    >
                                      {proc.csg_endpoint}
                                    </span>
                                  )}
                                </div>
                                <span className="agent-proc-name__sub code-font-mono">
                                  {proc.arch_process?.code || proc.group_name || '默认进程组'}
                                </span>
                              </div>
                            </td>

                            <td>
                              <div className="agent-proc-endpoint">
                                <div className="agent-proc-endpoint__main code-font-mono">
                                  {effPort === 0 ? (
                                    isMesh ? (
                                      proc.observed_role === 'CLIENT_ONLY' ? (
                                        'dophi_mesh (客户端)'
                                      ) : (
                                        'dophi_mesh (内存环)'
                                      )
                                    ) : (
                                      '纯客户端'
                                    )
                                  ) : (
                                    <>
                                      <span>{`${proc.listen_ip || proc.advertise_ip || '127.0.0.1'}:${effPort}`}</span>
                                      {isMesh && <span className="agent-mesh-tag">dophi_mesh</span>}
                                    </>
                                  )}
                                  {hasOverride && (
                                    <span
                                      className="agent-override-tag"
                                      title={`覆盖默认端口 ${proc.arch_process?.default_listen_port ?? proc.listen_port} 为 ${proc.override_listen_port}`}
                                    >
                                      已覆盖
                                    </span>
                                  )}
                                </div>
                                {cmdPattern && (
                                  <span className="agent-proc-cmd code-font-mono" title={cmdPattern}>
                                    {cmdPattern}
                                  </span>
                                )}
                              </div>
                            </td>

                            <td>{renderProbeStatusCell(proc)}</td>

                            <td>
                              <Switch
                                checked={isArmed}
                                disabled={
                                  !canWriteSelectedAgent ||
                                  togglingProcId === proc.id ||
                                  proc.probe_status === 'MONITORING'
                                }
                                ariaLabel={`切换进程 ${proc.arch_process?.name || proc.name} 探针`}
                                testId={
                                  isArmed ? `disarm-process-${proc.id}` : `arm-process-${proc.id}`
                                }
                                onChange={(checked) => void handleToggleProcessProbe(proc, checked)}
                              />
                            </td>

                            <td>
                              {canWriteSelectedAgent ? (
                                <div className="code-table-actions">
                                  <button
                                    type="button"
                                    className="code-btn code-btn--secondary code-btn--xs"
                                    data-testid={`config-process-${proc.id}`}
                                    onClick={() => setConfigProcess(proc)}
                                  >
                                    配置
                                  </button>
                                  <button
                                    type="button"
                                    className="code-btn code-btn--danger code-btn--xs"
                                    data-testid={`delete-process-${proc.id}`}
                                    onClick={() => void handleDeleteProcess(proc)}
                                  >
                                    移除
                                  </button>
                                </div>
                              ) : (
                                <span
                                  className="code-color-muted code-text-xs"
                                  data-testid={`read-only-${proc.id}`}
                                >
                                  只读
                                </span>
                              )}
                            </td>
                          </tr>
                        );
                      })}

                      {procTable.pageItems.length === 0 && (
                        <tr>
                          <td colSpan={5}>
                            <div className="agent-proc-table__empty">
                              <span>
                                {(processes ?? []).length === 0
                                  ? '当前 Agent 尚未挂载任何业务进程'
                                  : '当前筛选条件下无匹配的进程'}
                              </span>
                              {(processes ?? []).length === 0 && canWriteSelectedAgent && (
                                <button
                                  type="button"
                                  className="code-btn code-btn--primary code-btn--xs"
                                  onClick={() => setMountDrawerOpen(true)}
                                >
                                  + 添加进程
                                </button>
                              )}
                            </div>
                          </td>
                        </tr>
                      )}
                    </tbody>
                  </table>
                </div>

                {procTable.filteredTotal > 0 && <Pagination {...procTable.paginationProps} />}
              </>
            ) : (
              <div className="code-page-state">请在左侧选择一个 Agent 查看纳管进程</div>
            )}
          </div>
        </div>
      )}

      {/* 接入指引抽屉 */}
      <Drawer
        open={installGuideOpen}
        onClose={() => setInstallGuideOpen(false)}
        title="Agent 下载与接入指引"
        subtitle="单二进制 · 零依赖部署至 Linux 宿主机或测试虚机"
        width="lg"
      >
        <AgentInstallGuidePane
          isAdmin={isAdmin}
          onOpenRegisterModal={() => {
            setInstallGuideOpen(false);
            openRegisterModal(isAdmin ? scopeParam : 'PRIVATE');
          }}
        />
      </Drawer>

      {/* 登记 Agent 弹窗 */}
      <Modal
        open={registerModalOpen}
        onClose={() => setRegisterModalOpen(false)}
        title="登记 Agent 节点"
        footer={
          <div className="code-modal-footer">
            <button
              type="button"
              className="code-btn code-btn--secondary"
              onClick={() => setRegisterModalOpen(false)}
            >
              取消
            </button>
            <button
              type="button"
              className="code-btn code-btn--primary"
              onClick={() => void handleRegister()}
            >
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
              该 Agent 将自动绑定到当前产品域：
              <strong>
                {activeProduct.name} ({activeProduct.identifier})
              </strong>
            </div>
          )}

          {isAdmin && (
            <div className="code-form-item">
              <label className="code-form-label" htmlFor="reg-agent-scope">
                归属作用域
              </label>
              <select
                id="reg-agent-scope"
                className="code-select"
                value={registerForm.scope}
                data-testid="register-scope-select"
                onChange={(e) =>
                  setRegisterForm({
                    ...registerForm,
                    scope: e.target.value as AgentScopeType,
                  })
                }
              >
                <option value="SHARED">团队公共 Agent（全员共享）</option>
                <option value="PRIVATE">我的私有 Agent（仅本人与管理员可见）</option>
              </select>
            </div>
          )}

          <div className="code-form-item">
            <label className="code-form-label">Agent 唯一名称</label>
            <input
              type="text"
              className="code-input"
              value={registerForm.name}
              onChange={(e) => setRegisterForm({ ...registerForm, name: e.target.value })}
              placeholder="如 my-dev-agent-01"
            />
          </div>
          <div className="code-form-item">
            <label className="code-form-label">HTTP 管控端点（遵守 SSRF 安全防腐策略）</label>
            <input
              type="text"
              className="code-input code-font-mono"
              value={registerForm.endpoint}
              onChange={(e) => setRegisterForm({ ...registerForm, endpoint: e.target.value })}
              placeholder="如 http://192.168.56.19:9091"
            />
          </div>
          {registerForm.scope === 'PRIVATE' && (
            <div className="code-form-item">
              <label className="code-form-label">私有 Agent 认领凭证（选填）</label>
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
            <label className="code-form-label">说明描述</label>
            <input
              type="text"
              className="code-input"
              value={registerForm.description}
              onChange={(e) => setRegisterForm({ ...registerForm, description: e.target.value })}
            />
          </div>
        </div>
      </Modal>

      {/* 统一添加进程抽屉（实时发现 + 架构模型增量添加） */}
      {selectedAgent && (
        <AgentProcessMountDrawer
          open={mountDrawerOpen}
          onClose={() => {
            setMountDrawerOpen(false);
            if (searchParams.get('open_mount')) {
              setSearchParams(
                (prev) => {
                  const next = new URLSearchParams(prev);
                  next.delete('open_mount');
                  return next;
                },
                { replace: true }
              );
            }
          }}
          agent={selectedAgent}
          existingProcesses={processes}
          onSuccess={() => {
            void refreshSelectedAgent(selectedAgent.id);
          }}
        />
      )}

      {/* 单进程配置弹窗 */}
      <ProcessConfigModal
        open={Boolean(configProcess)}
        process={configProcess}
        onClose={() => setConfigProcess(null)}
        onSuccess={() => {
          if (selectedAgent) {
            void refreshSelectedAgent(selectedAgent.id);
          }
        }}
      />

      {/* 强制解锁排他租约弹窗 */}
      <Modal
        open={unlockModalOpen}
        onClose={() => setUnlockModalOpen(false)}
        title="管理员强制释放 Agent 排他租约"
        footer={
          <div className="code-modal-footer">
            <button
              type="button"
              className="code-btn code-btn--secondary"
              onClick={() => setUnlockModalOpen(false)}
            >
              取消
            </button>
            <button
              type="button"
              className="code-btn code-btn--danger"
              onClick={() => void handleConfirmUnlock()}
            >
              确认强制解锁
            </button>
          </div>
        }
      >
        <div className="code-form">
          <div className="code-form-item">
            <label className="code-form-label">强制解锁原因（将记入系统操作审计日志）</label>
            <textarea
              className="code-textarea"
              value={unlockReason}
              onChange={(e) => setUnlockReason(e.target.value)}
              placeholder="如 前序录制任务异常挂起，持锁人已离线"
            />
          </div>
        </div>
      </Modal>

      <EventPoliciesModal
        open={Boolean(policyModalAgent)}
        onClose={() => setPolicyModalAgent(null)}
        agent={policyModalAgent}
        canManage={isAdmin}
      />
    </div>
  );
};

export default AgentManagementPage;

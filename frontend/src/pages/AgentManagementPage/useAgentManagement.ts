import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useSearchParams } from 'react-router-dom';
import { useClientTable, useConfirm, useOutsideClick } from '@code/common';
import { useUrlPagination } from '../../hooks/useUrlPagination';
import { useToast } from '../../utils/toast';
import { useModuleUser } from '../../context/ModuleUserContext';
import { useProductContext } from '../../context/ProductContext';
import * as agentApi from '../../api/agent';
import type {
  Agent,
  AgentEnvDriftEvent,
  AgentEnvironment,
  Process,
} from '../../types';
import type { AgentScopeType } from './AgentScopeTabs';
import type { AgentManagementPageProps } from './AgentManagementPage';

export const PROBE_STATUS_META: Record<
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

export interface RegisterAgentFormState {
  name: string;
  endpoint: string;
  scope: AgentScopeType;
  claim_code: string;
  description: string;
}

export function useAgentManagement(props: AgentManagementPageProps) {
  const {
    initialAgent = null,
    initialAgents,
    initialProcesses = [],
    initialEnvironments = [],
    initialDriftEvents = [],
  } = props;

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

  const { page, pageSize, setPage, setPageSize } = useUrlPagination({ defaultPageSize: 25 });

  const [agents, setAgents] = useState<Agent[]>(() => initialAgents ?? (initialAgent ? [initialAgent] : []));
  const [totalAgents, setTotalAgents] = useState<number>(() =>
    initialAgents ? initialAgents.length : initialAgent ? 1 : 0
  );
  const [scopeCounts, setScopeCounts] = useState<{ shared?: number; private?: number }>(() => ({
    shared: initialAgents
      ? initialAgents.filter((a) => a.scope === 'SHARED').length
      : initialAgent?.scope === 'SHARED'
      ? 1
      : undefined,
    private: initialAgents
      ? initialAgents.filter((a) => a.scope === 'PRIVATE').length
      : initialAgent?.scope === 'PRIVATE'
      ? 1
      : undefined,
  }));
  const [agentSearch, setAgentSearch] = useState('');
  const [loading, setLoading] = useState(false);

  const [selectedAgent, setSelectedAgent] = useState<Agent | null>(initialAgent);
  const [processes, setProcesses] = useState<Process[]>(initialProcesses);
  const [agentEnvironments, setAgentEnvironments] = useState<AgentEnvironment[]>(initialEnvironments);
  const [driftEvents, setDriftEvents] = useState<AgentEnvDriftEvent[]>(initialDriftEvents);
  const [driftExpanded, setDriftExpanded] = useState(false);

  const [overlays, setOverlays] = useState({
    installGuideOpen: isLegacyInstallUrl,
    mountDrawerOpen: false,
    registerModalOpen: false,
    unlockModalOpen: false,
    moreMenuOpen: false,
  });
  const [configProcess, setConfigProcess] = useState<Process | null>(null);
  const [policyModalAgent, setPolicyModalAgent] = useState<Agent | null>(null);
  const [togglingProcId, setTogglingProcId] = useState<string | null>(null);
  const [binding, setBinding] = useState(false);

  const moreMenuRef = useRef<HTMLDivElement>(null);
  useOutsideClick(moreMenuRef, () => setOverlays((o) => ({ ...o, moreMenuOpen: false })));

  const [registerForm, setRegisterForm] = useState<RegisterAgentFormState>({
    name: '',
    endpoint: 'http://127.0.0.1:9091',
    scope: isAdmin && scopeParam === 'SHARED' ? 'SHARED' : 'PRIVATE',
    claim_code: '',
    description: '',
  });
  const [unlockState, setUnlockState] = useState({ agentId: '', reason: '' });

  const canRegisterInCurrentScope = isAdmin || scopeParam === 'PRIVATE';

  const openRegisterModal = useCallback(
    (preferredScope?: AgentScopeType) => {
      const targetScope: AgentScopeType = isAdmin ? preferredScope ?? scopeParam : 'PRIVATE';
      setRegisterForm({
        name: '',
        endpoint: 'http://127.0.0.1:9091',
        scope: targetScope,
        claim_code: '',
        description: '',
      });
      setOverlays((o) => ({ ...o, registerModalOpen: true }));
    },
    [isAdmin, scopeParam]
  );

  useEffect(() => {
    if (isLegacyInstallUrl) {
      setOverlays((o) => ({ ...o, installGuideOpen: true }));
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

  useEffect(() => {
    if (!overlays.moreMenuOpen) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setOverlays((o) => ({ ...o, moreMenuOpen: false }));
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [overlays.moreMenuOpen]);

  const probeStatusOptions = useMemo(() => {
    const statuses = Array.from(new Set((processes ?? []).map((p) => p.probe_status || '').filter(Boolean))).sort();
    return [
      { value: 'ALL', label: '全部探针状态' },
      ...statuses.map((s) => ({ value: s, label: PROBE_STATUS_META[s]?.label || s })),
    ];
  }, [processes]);

  const csgEndpointOptions = useMemo(() => {
    const eps = Array.from(new Set((processes ?? []).map((p) => p.csg_endpoint || '').filter(Boolean))).sort();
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
    if (idx >= 0) setProcPage(Math.floor(idx / procPageSize) + 1);
  }, [urlProcessId, filteredProcs, procPageSize, setProcPage]);

  const canWriteSelectedAgent = useMemo(() => {
    if (isAdmin) return true;
    if (!selectedAgent) return false;
    if (selectedAgent.scope === 'SHARED') return false;
    if (!selectedAgent.owner_id) return true;
    return String(selectedAgent.owner_id) === String(user?.id);
  }, [isAdmin, selectedAgent, user]);

  const openMountParam = searchParams.get('open_mount');
  useEffect(() => {
    if (!selectedAgent || openMountParam !== '1') return;
    if (canWriteSelectedAgent) {
      setOverlays((o) => ({ ...o, mountDrawerOpen: true }));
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
      setScopeCounts({ shared: sharedRes.total ?? 0, private: privateRes.total ?? 0 });
    } catch {
      // ignore count error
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
        setScopeCounts((prev) =>
          scopeParam === 'SHARED' ? { ...prev, shared: res.total ?? 0 } : { ...prev, private: res.total ?? 0 }
        );
      }
      if (items.length > 0) {
        setSelectedAgent((prev) => {
          if (urlAgentId) {
            const matched = items.find((a) => String(a.id) === String(urlAgentId));
            if (matched) return matched;
          }
          if (prev && items.some((a) => String(a.id) === String(prev.id))) return prev;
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

  const refreshSelectedAgent = useCallback(async (agentId: string) => {
    const res = await agentApi.getAgent(agentId);
    setSelectedAgent(res.agent);
    setProcesses(res.processes ?? []);
    setAgents((prev) => prev.map((a) => (a.id === res.agent.id ? { ...a, ...res.agent } : a)));
  }, []);

  const bindVersion = async (version?: number) => {
    if (!selectedAgent || !canWriteSelectedAgent || selectedAgent.lease_type || binding) return;
    setBinding(true);
    try {
      const updated = await agentApi.updateAgent(selectedAgent.id, { bound_version_id: version ?? null });
      setSelectedAgent((cur) => (cur?.id === selectedAgent.id ? { ...cur, bound_version_id: updated.bound_version_id } : cur));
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
        if (!cancelled) toast.error(err instanceof Error ? err.message : '加载 Agent 进程失败');
      }
      if (typeof agentApi.listAgentEnvironments === 'function') {
        try {
          const envRes = await agentApi.listAgentEnvironments(selectedAgentId);
          if (cancelled) return;
          setAgentEnvironments(envRes.environments ?? []);
          setDriftEvents(envRes.recent_drift_events ?? []);
        } catch {
          // ignore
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
    setOverlays((o) => ({ ...o, moreMenuOpen: false }));
  };

  const handleHandshake = async (agentId: string) => {
    setOverlays((o) => ({ ...o, moreMenuOpen: false }));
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
      setOverlays((o) => ({ ...o, registerModalOpen: false }));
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
    setOverlays((o) => ({ ...o, moreMenuOpen: false }));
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
    if (!unlockState.reason.trim()) {
      toast.error('请输入解锁原因');
      return;
    }
    try {
      await agentApi.forceUnlockAgentLease(unlockState.agentId, unlockState.reason.trim());
      toast.success('排他租约已强制释放并下发自洁');
      setOverlays((o) => ({ ...o, unlockModalOpen: false }));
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
      if (selectedAgent) await refreshSelectedAgent(selectedAgent.id);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '移除进程失败');
    }
  };

  const handleDisarmAllProbes = async () => {
    if (!selectedAgent) return;
    setOverlays((o) => ({ ...o, moreMenuOpen: false }));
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
    setOverlays((o) => ({ ...o, moreMenuOpen: false }));
    try {
      const res = await agentApi.armAllProbes(selectedAgent.id);
      toast.success(res.message || '已一键激活全部探针');
      await refreshSelectedAgent(selectedAgent.id);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '一键激活探针失败');
    }
  };

  const handleRearmAgent = async (agentId: string) => {
    setOverlays((o) => ({ ...o, moreMenuOpen: false }));
    try {
      const res = await agentApi.rearmAgentProbes(agentId);
      if (res.has_error) toast.warning(res.message);
      else toast.success(res.message || '探针预挂载对账成功');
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

  const allProcessesDisarmed =
    processes.length > 0 && processes.every((p) => p.probe_desired_state === 'DISARMED');
  const showEmptyOnboarding = !loading && agents.length === 0 && !agentSearch.trim() && !selectedAgent;
  const canDeleteSelectedAgent = Boolean(
    selectedAgent &&
      (isAdmin ||
        (selectedAgent.scope === 'PRIVATE' &&
          (!selectedAgent.owner_id || String(selectedAgent.owner_id) === String(user?.id))))
  );

  return {
    isAdmin,
    activeProduct,
    scopeParam,
    isAllOwners,
    urlProcessId,
    searchParams,
    setSearchParams,
    page,
    pageSize,
    setPage,
    setPageSize,
    agents,
    totalAgents,
    sharedCount: scopeCounts.shared,
    privateCount: scopeCounts.private,
    agentSearch,
    setAgentSearch,
    loading,
    selectedAgent,
    setSelectedAgent,
    processes,
    agentEnvironments,
    driftEvents,
    driftExpanded,
    setDriftExpanded,
    overlays,
    setOverlays,
    configProcess,
    setConfigProcess,
    policyModalAgent,
    setPolicyModalAgent,
    togglingProcId,
    binding,
    moreMenuRef,
    registerForm,
    setRegisterForm,
    unlockState,
    setUnlockState,
    canRegisterInCurrentScope,
    canWriteSelectedAgent,
    canDeleteSelectedAgent,
    allProcessesDisarmed,
    showEmptyOnboarding,
    probeStatusOptions,
    csgEndpointOptions,
    procTable,
    openRegisterModal,
    refreshSelectedAgent,
    bindVersion,
    handleScopeChange,
    handleHandshake,
    handleRegister,
    handleDeleteAgent,
    handleConfirmUnlock,
    handleDeleteProcess,
    handleDisarmAllProbes,
    handleArmAllProbes,
    handleRearmAgent,
    handleToggleProcessProbe,
  };
}

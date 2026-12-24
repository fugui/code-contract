import React, { useCallback, useEffect, useMemo, useState } from 'react';
import { Drawer } from '@code/common';
import {
  ChevronDown,
  ChevronRight,
  Layers,
  RefreshCw,
  Search,
  Sliders,
} from 'lucide-react';
import { ModuleLink } from '../../components/ModuleLink';
import { ApiRequestError } from '../../api/client';
import * as agentApi from '../../api/agent';
import * as archApi from '../../api/arch';
import * as discoveryApi from '../../api/discovery';
import { useToast } from '../../utils/toast';
import { IdentityDisambiguationModal } from '../DiscoveryWorkbenchPage/IdentityDisambiguationModal';
import type {
  Agent,
  ArchProcess,
  ArchProcessGroup,
  DiscoveryLiveRespDTO,
  EnrollItemInput,
  EnrollValidationErrorPayload,
  Process,
} from '../../types';

export type AgentAddProcessMode = 'discovery' | 'catalog';

export interface AgentProcessMountDrawerProps {
  open: boolean;
  onClose: () => void;
  agent: Agent;
  existingProcesses?: Process[];
  onSuccess: () => void;
}

export interface AgentProcessMountContentProps {
  agent: Agent;
  existingProcesses?: Process[];
  initialArchGroups?: ArchProcessGroup[];
  initialMode?: AgentAddProcessMode;
  initialLiveData?: DiscoveryLiveRespDTO | null;
  onSuccess: () => void;
  onClose?: () => void;
}

interface ProcessOverrideForm {
  override_listen_port: string;
  override_cmd_pattern: string;
  advertise_ip: string;
  extra_downstreams: string;
  probe_desired_state: 'ARMED' | 'DISARMED';
  description: string;
}

function formatDiscoveryEndpoint(proc: DiscoveryLiveRespDTO['processes'][number]): string {
  const transports = (proc.observed_transports || []).map((t) => String(t).toUpperCase());
  const isMesh = transports.some((t) => t === 'MESH' || t === 'DOPHI_MESH' || t === 'MIXED');
  if (proc.listen_ports && proc.listen_ports.length > 0) {
    const ports = proc.listen_ports.map((p) => `:${p}`).join(', ');
    return isMesh ? `${ports} · dophi_mesh` : ports;
  }
  if (isMesh) {
    return proc.observed_role === 'CLIENT_ONLY' ? 'dophi_mesh (客户端)' : 'dophi_mesh (内存环)';
  }
  return '纯客户端';
}

export const AgentProcessMountContent: React.FC<AgentProcessMountContentProps> = ({
  agent,
  existingProcesses = [],
  initialArchGroups = [],
  initialMode = 'discovery',
  initialLiveData = null,
  onSuccess,
  onClose,
}) => {
  const toast = useToast();
  const isOnline = agent.status === 'ONLINE';

  const [mode, setMode] = useState<AgentAddProcessMode>(initialMode);

  // ==================== 模式 A：从宿主机实时发现 ====================
  const [liveData, setLiveData] = useState<DiscoveryLiveRespDTO | null>(initialLiveData);
  const [loadingLive, setLoadingLive] = useState(false);
  const [liveError, setLiveError] = useState('');
  const [selectedCsgAddr, setSelectedCsgAddr] = useState<string>(
    () => initialLiveData?.csg_addr || ''
  );
  const [discoverySearch, setDiscoverySearch] = useState('');
  const [selectedDiscoveryKeys, setSelectedDiscoveryKeys] = useState<Set<string>>(() => new Set());
  const [processGroups, setProcessGroups] = useState<ArchProcessGroup[]>(initialArchGroups);
  const [targetGroupId, setTargetGroupId] = useState('');
  const [autoArmAfterEnroll, setAutoArmAfterEnroll] = useState<boolean>(isOnline);
  const [enrolling, setEnrolling] = useState(false);
  const [enrollOverrides, setEnrollOverrides] = useState<Record<string, Partial<EnrollItemInput>>>({});
  const [disambiguationPayload, setDisambiguationPayload] =
    useState<EnrollValidationErrorPayload | null>(null);

  // ==================== 模式 B：从架构模型手动添加（增量安全） ====================
  const [loadingTree, setLoadingTree] = useState(false);
  const [archGroups, setArchGroups] = useState<ArchProcessGroup[]>(initialArchGroups);
  const [catalogSearch, setCatalogSearch] = useState('');
  const [catalogCsgEndpoint, setCatalogCsgEndpoint] = useState<string>('');
  const [selectedArchProcIds, setSelectedArchProcIds] = useState<Set<string>>(() => new Set());
  const [overrideConfigs, setOverrideConfigs] = useState<Record<string, ProcessOverrideForm>>({});
  const [activeConfigProcId, setActiveConfigProcId] = useState<string>('');
  const [collapsedGroups, setCollapsedGroups] = useState<Record<string, boolean>>({});
  const [submittingCatalog, setSubmittingCatalog] = useState(false);

  // 收集当前 Agent 上已有 CSG 环境选项
  const existingCsgEndpoints = useMemo(() => {
    const set = new Set<string>();
    existingProcesses.forEach((p) => {
      if (p.csg_endpoint && p.csg_endpoint.trim()) {
        set.add(p.csg_endpoint.trim());
      }
    });
    (liveData?.csg_endpoints || []).forEach((ep) => {
      const addr = `${ep.listen_ip}:${ep.listen_port}`;
      if (addr) set.add(addr);
    });
    return Array.from(set).sort();
  }, [existingProcesses, liveData]);

  // 仅统计当前目标 CSG 环境下已经挂载的架构进程 ID（禁止在增量模式里重复添加或误删）
  const alreadyMountedArchIds = useMemo(() => {
    const set = new Set<string>();
    const targetEnv = catalogCsgEndpoint.trim();
    existingProcesses.forEach((p) => {
      const env = (p.csg_endpoint || '').trim();
      if (env === targetEnv && p.arch_process_id) {
        set.add(String(p.arch_process_id));
      }
    });
    return set;
  }, [existingProcesses, catalogCsgEndpoint]);

  // 当切换 CSG 环境时，移除新环境下已挂载的勾选项
  useEffect(() => {
    setSelectedArchProcIds((prev) => {
      let changed = false;
      const next = new Set<string>();
      prev.forEach((id) => {
        if (alreadyMountedArchIds.has(id)) {
          changed = true;
        } else {
          next.add(id);
        }
      });
      return changed ? next : prev;
    });
  }, [alreadyMountedArchIds]);

  const loadLiveDiscovery = useCallback(
    async (csgAddr: string, refresh: boolean) => {
      if (!isOnline) {
        setLiveData(null);
        setLiveError('');
        return;
      }
      setLoadingLive(true);
      setLiveError('');
      try {
        const resp = await discoveryApi.getLiveDiscovery({
          agent_id: agent.id,
          csg_addr: csgAddr || undefined,
          refresh,
        });
        setLiveData(resp);
        if (!csgAddr && resp.csg_addr) {
          setSelectedCsgAddr(resp.csg_addr);
        } else if (!csgAddr && resp.csg_endpoints && resp.csg_endpoints.length > 0) {
          const first = resp.csg_endpoints[0];
          const firstAddr = `${first.listen_ip}:${first.listen_port}`;
          setSelectedCsgAddr(firstAddr);
        }
      } catch (err) {
        setLiveError(err instanceof Error ? err.message : '探测宿主机进程失败');
      } finally {
        setLoadingLive(false);
      }
    },
    [agent.id, isOnline]
  );

  const loadProcessGroups = useCallback(async () => {
    if (typeof archApi.listArchProcessGroups !== 'function') return;
    try {
      const res = await archApi.listArchProcessGroups();
      setProcessGroups(res.items ?? []);
    } catch {
      // 加载失败静默降级为默认暂存组
    }
  }, []);

  const loadArchTree = useCallback(async () => {
    setLoadingTree(true);
    try {
      const res = await archApi.getArchProcessTree();
      setArchGroups(res.tree ?? res.items ?? []);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '加载架构进程树失败');
    } finally {
      setLoadingTree(false);
    }
  }, [toast]);

  useEffect(() => {
    if (mode === 'discovery' && initialLiveData === null && isOnline) {
      void loadLiveDiscovery(selectedCsgAddr, false);
    }
    if (mode === 'discovery' && initialArchGroups.length === 0) {
      void loadProcessGroups();
    }
    // 仅在切换模式或首次打开时触发默认加载
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [mode, agent.id, isOnline]);

  useEffect(() => {
    if (mode === 'catalog' && initialArchGroups.length === 0 && archGroups.length === 0) {
      void loadArchTree();
    }
  }, [mode, initialArchGroups.length, archGroups.length, loadArchTree]);

  // 过滤实时发现列表
  const discoveryProcesses = useMemo(() => {
    const list = liveData?.processes ?? [];
    const q = discoverySearch.trim().toLowerCase();
    if (!q) return list;
    return list.filter((p) => {
      const haystack = [
        p.proc_name,
        p.exe_name,
        p.cmdline,
        ...(p.pids || []).map(String),
        ...(p.listen_ports || []).map(String),
      ]
        .join(' ')
        .toLowerCase();
      return haystack.includes(q);
    });
  }, [liveData, discoverySearch]);

  const unenrolledDiscoveryKeys = useMemo(
    () =>
      discoveryProcesses
        .filter((p) => p.enroll_status === 'UNENROLLED')
        .map((p) => p.process_key),
    [discoveryProcesses]
  );

  const allUnenrolledSelected =
    unenrolledDiscoveryKeys.length > 0 &&
    unenrolledDiscoveryKeys.every((k) => selectedDiscoveryKeys.has(k));

  const submitDiscoveryEnroll = useCallback(
    async (nextOverrides?: Record<string, Partial<EnrollItemInput>>) => {
      if (selectedDiscoveryKeys.size === 0) return;
      const overridesMap = nextOverrides ?? enrollOverrides;
      const keys = Array.from(selectedDiscoveryKeys);
      setEnrolling(true);
      try {
        const items: EnrollItemInput[] = keys.map((pk) => ({
          process_key: pk,
          ...(overridesMap[pk] ?? {}),
        }));
        const res = await discoveryApi.enrollDiscoveryProcesses({
          agent_id: agent.id,
          csg_addr: selectedCsgAddr || liveData?.csg_addr || undefined,
          target_group_id: targetGroupId || undefined,
          items,
        });

        let armedCount = 0;
        let armFailed = 0;
        if (autoArmAfterEnroll && isOnline && res.enrolled.length > 0) {
          for (const item of res.enrolled) {
            if (!item.process_id) continue;
            try {
              await agentApi.armProcessProbe(String(item.process_id));
              armedCount++;
            } catch {
              armFailed++;
            }
          }
        }

        if (autoArmAfterEnroll && isOnline) {
          if (armFailed > 0) {
            toast.warning(
              `已纳管 ${res.enrolled.length} 个进程，激活探针成功 ${armedCount} 个、失败 ${armFailed} 个`
            );
          } else {
            toast.success(
              `已纳管 ${res.enrolled.length} 个进程，并立即激活 ${armedCount} 个探针待命`
            );
          }
        } else {
          toast.success(`已纳管 ${res.enrolled.length} 个进程（默认停用探针，随时可启用）`);
        }

        setSelectedDiscoveryKeys(new Set());
        setEnrollOverrides({});
        setDisambiguationPayload(null);
        onSuccess();
        onClose?.();
      } catch (err) {
        if (
          err instanceof ApiRequestError &&
          err.status === 422 &&
          err.data &&
          typeof err.data === 'object'
        ) {
          const payload = err.data as EnrollValidationErrorPayload;
          if (
            payload.code === 'IDENTITY_AMBIGUOUS' ||
            payload.code === 'LOW_CONFIDENCE_CONFIRM_REQUIRED'
          ) {
            setDisambiguationPayload(payload);
            return;
          }
        }
        toast.error(err instanceof Error ? err.message : '纳管进程失败');
      } finally {
        setEnrolling(false);
      }
    },
    [
      agent.id,
      autoArmAfterEnroll,
      enrollOverrides,
      isOnline,
      liveData?.csg_addr,
      onClose,
      onSuccess,
      selectedCsgAddr,
      selectedDiscoveryKeys,
      targetGroupId,
      toast,
    ]
  );

  // ==================== 模式 B 辅助 ====================
  const allArchProcesses = useMemo(() => {
    const map = new Map<string, ArchProcess>();
    for (const g of archGroups) {
      for (const p of g.processes || []) {
        map.set(String(p.id), p);
      }
    }
    return map;
  }, [archGroups]);

  const filteredGroups = useMemo(() => {
    const s = catalogSearch.trim().toLowerCase();
    if (!s) return archGroups;
    return archGroups
      .map((g) => {
        const groupMatch = g.name.toLowerCase().includes(s) || g.code.toLowerCase().includes(s);
        const matchingProcs = (g.processes || []).filter(
          (p) =>
            p.name.toLowerCase().includes(s) ||
            p.code.toLowerCase().includes(s) ||
            String(p.default_listen_port).includes(s)
        );
        if (groupMatch) return g;
        if (matchingProcs.length > 0) return { ...g, processes: matchingProcs };
        return null;
      })
      .filter((g): g is ArchProcessGroup => g !== null);
  }, [archGroups, catalogSearch]);

  const toggleArchProcessSelect = (procId: string) => {
    const key = String(procId);
    if (alreadyMountedArchIds.has(key)) return;
    setSelectedArchProcIds((prev) => {
      const next = new Set(prev);
      if (next.has(key)) {
        next.delete(key);
        if (activeConfigProcId === key) {
          const rem = Array.from(next);
          setActiveConfigProcId(rem.length > 0 ? rem[0] : '');
        }
      } else {
        next.add(key);
        setActiveConfigProcId(key);
        if (!overrideConfigs[key]) {
          const archProc = allArchProcesses.get(key);
          setOverrideConfigs((cur) => ({
            ...cur,
            [key]: {
              override_listen_port: '',
              override_cmd_pattern: '',
              advertise_ip: '',
              extra_downstreams: '',
              probe_desired_state: 'ARMED',
              description: archProc?.description || '',
            },
          }));
        }
      }
      return next;
    });
  };

  const handleSubmitCatalogAdd = async () => {
    const selectedList = Array.from(selectedArchProcIds);
    if (selectedList.length === 0) return;

    setSubmittingCatalog(true);
    let createdCount = 0;
    let shouldRearm = false;
    const errors: string[] = [];

    try {
      for (const procId of selectedList) {
        const archProc = allArchProcesses.get(procId);
        const cfg = overrideConfigs[procId] || {
          override_listen_port: '',
          override_cmd_pattern: '',
          advertise_ip: '',
          extra_downstreams: '',
          probe_desired_state: 'ARMED',
          description: '',
        };
        const trimmedPort = cfg.override_listen_port.trim();
        let overridePort: number | null = null;
        if (trimmedPort !== '') {
          const n = parseInt(trimmedPort, 10);
          if (Number.isNaN(n) || n < 0 || n > 65535) {
            errors.push(`${archProc?.name || procId}: 端口非法`);
            continue;
          }
          overridePort = n;
        }
        const downstreams = cfg.extra_downstreams
          .split(',')
          .map((s) => s.trim())
          .filter(Boolean);

        try {
          await agentApi.createProcess({
            agent_id: agent.id,
            arch_process_id: Number(procId),
            csg_endpoint: catalogCsgEndpoint.trim() || undefined,
            override_listen_port: overridePort,
            override_cmd_pattern: cfg.override_cmd_pattern.trim(),
            advertise_ip: cfg.advertise_ip.trim(),
            extra_downstreams: downstreams,
            probe_desired_state: cfg.probe_desired_state,
            description: cfg.description.trim(),
          });
          createdCount++;
          if (cfg.probe_desired_state === 'ARMED') {
            shouldRearm = true;
          }
        } catch (err) {
          errors.push(
            `${archProc?.name || procId}: ${err instanceof Error ? err.message : '添加失败'}`
          );
        }
      }

      if (shouldRearm && isOnline && typeof agentApi.rearmAgentProbes === 'function') {
        try {
          await agentApi.rearmAgentProbes(agent.id);
        } catch {
          // 对账触发失败不影响已创建挂载
        }
      }

      if (errors.length > 0) {
        toast.warning(
          `新增成功 ${createdCount} 个，失败 ${errors.length} 个：${errors.slice(0, 2).join('；')}`
        );
      } else {
        toast.success(`已增量添加 ${createdCount} 个架构进程`);
      }

      if (createdCount > 0) {
        onSuccess();
        if (errors.length === 0) {
          setSelectedArchProcIds(new Set());
          setActiveConfigProcId('');
          onClose?.();
        }
      }
    } finally {
      setSubmittingCatalog(false);
    }
  };

  const customProcessGroups = processGroups.filter((g) => g.code !== 'PGRP_CSG_AUTO');
  const activeProcess = activeConfigProcId ? allArchProcesses.get(activeConfigProcId) : null;
  const activeConfig = activeConfigProcId ? overrideConfigs[activeConfigProcId] : null;
  const disambigGroup = disambiguationPayload?.process_key
    ? (liveData?.processes ?? []).find((p) => p.process_key === disambiguationPayload.process_key) ??
      null
    : null;

  return (
    <div className="agent-add-drawer" data-testid="agent-process-mount-drawer">
      {/* 双模式切换 Tab */}
      <div className="agent-add-drawer-tabs" role="tablist" aria-label="添加进程模式">
        <button
          type="button"
          role="tab"
          aria-selected={mode === 'discovery'}
          className={`agent-add-drawer-tab ${mode === 'discovery' ? 'agent-add-drawer-tab--active' : ''}`}
          data-testid="mount-mode-discovery"
          onClick={() => setMode('discovery')}
        >
          从宿主机实时发现（推荐）
        </button>
        <button
          type="button"
          role="tab"
          aria-selected={mode === 'catalog'}
          className={`agent-add-drawer-tab ${mode === 'catalog' ? 'agent-add-drawer-tab--active' : ''}`}
          data-testid="mount-mode-catalog"
          onClick={() => setMode('catalog')}
        >
          从架构模型手动添加
        </button>
      </div>

      {mode === 'discovery' ? (
        <>
          <div className="agent-discovery-toolbar">
            <div className="agent-discovery-toolbar__left">
              {(liveData?.csg_endpoints?.length ?? 0) > 1 && (
                <select
                  aria-label="选择目标 CSG 环境"
                  className="code-select agent-discovery-csg-select"
                  value={selectedCsgAddr}
                  data-testid="mount-discovery-csg-select"
                  onChange={(e) => {
                    const nextAddr = e.target.value;
                    setSelectedCsgAddr(nextAddr);
                    setSelectedDiscoveryKeys(new Set());
                    void loadLiveDiscovery(nextAddr, false);
                  }}
                >
                  {(liveData?.csg_endpoints ?? []).map((ep) => {
                    const addr = `${ep.listen_ip}:${ep.listen_port}`;
                    return (
                      <option key={addr} value={addr}>
                        CSG {addr}
                      </option>
                    );
                  })}
                </select>
              )}

              <input
                type="text"
                className="code-input agent-discovery-search"
                placeholder="筛选进程名、PID 或端口..."
                value={discoverySearch}
                onChange={(e) => setDiscoverySearch(e.target.value)}
                data-testid="mount-discovery-search"
              />

              <button
                type="button"
                className="code-btn code-btn--secondary code-btn--xs"
                disabled={loadingLive || !isOnline}
                onClick={() => void loadLiveDiscovery(selectedCsgAddr, true)}
                data-testid="mount-discovery-refresh-btn"
              >
                <RefreshCw size={12} />
                <span>{loadingLive ? '探测中...' : '刷新探测'}</span>
              </button>
            </div>

            <ModuleLink
              to={`/discovery?agent_id=${agent.id}`}
              className="agent-discovery-ext-link"
              data-testid="mount-goto-discovery-link"
            >
              前往「现网发现」查看拓扑与快照 ↗
            </ModuleLink>
          </div>

          <div className="agent-discovery-list" data-testid="mount-discovery-list">
            {!isOnline ? (
              <div className="agent-discovery-notice">
                <span>当前 Agent 处于离线状态，无法实时探测宿主机进程。</span>
                <button
                  type="button"
                  className="code-btn code-btn--secondary code-btn--sm"
                  onClick={() => setMode('catalog')}
                >
                  切换至「从架构模型手动添加」预配置
                </button>
              </div>
            ) : loadingLive && !liveData ? (
              <div className="agent-discovery-notice">正在探测宿主机运行态进程与 CSG 服务...</div>
            ) : liveError ? (
              <div className="agent-discovery-notice">
                <span>{liveError}</span>
                <button
                  type="button"
                  className="code-btn code-btn--secondary code-btn--sm"
                  onClick={() => void loadLiveDiscovery(selectedCsgAddr, true)}
                >
                  重试探测
                </button>
              </div>
            ) : discoveryProcesses.length === 0 ? (
              <div className="agent-discovery-notice">
                <span>
                  {discoverySearch
                    ? '当前筛选条件下未找到匹配进程'
                    : '未在宿主机上探测到运行中的业务进程'}
                </span>
                {!discoverySearch && (
                  <button
                    type="button"
                    className="code-btn code-btn--secondary code-btn--sm"
                    onClick={() => setMode('catalog')}
                  >
                    从架构模型手动添加
                  </button>
                )}
              </div>
            ) : (
              <table className="code-table code-table--compact">
                <thead>
                  <tr>
                    <th style={{ width: 38 }}>
                      <input
                        type="checkbox"
                        aria-label="全选未纳管进程"
                        checked={allUnenrolledSelected}
                        disabled={unenrolledDiscoveryKeys.length === 0}
                        onChange={(e) => {
                          if (e.target.checked) {
                            setSelectedDiscoveryKeys(new Set(unenrolledDiscoveryKeys));
                          } else {
                            setSelectedDiscoveryKeys(new Set());
                          }
                        }}
                      />
                    </th>
                    <th>进程 / PID</th>
                    <th>端点 / 传输方式</th>
                    <th>服务 / 订阅</th>
                    <th>状态</th>
                  </tr>
                </thead>
                <tbody>
                  {discoveryProcesses.map((proc) => {
                    const isEnrolled = proc.enroll_status !== 'UNENROLLED';
                    const isChecked = selectedDiscoveryKeys.has(proc.process_key);
                    return (
                      <tr
                        key={proc.process_key}
                        className={isEnrolled ? 'agent-discovery-row--enrolled' : ''}
                        data-testid={`discovery-proc-row-${proc.process_key}`}
                      >
                        <td>
                          <input
                            type="checkbox"
                            checked={isChecked}
                            disabled={isEnrolled}
                            data-testid={`checkbox-discovery-${proc.process_key}`}
                            onChange={() => {
                              setSelectedDiscoveryKeys((prev) => {
                                const next = new Set(prev);
                                if (next.has(proc.process_key)) next.delete(proc.process_key);
                                else next.add(proc.process_key);
                                return next;
                              });
                            }}
                          />
                        </td>
                        <td>
                          <div className="agent-proc-name">
                            <strong>{proc.proc_name}</strong>
                            <span className="agent-proc-name__sub code-font-mono">
                              {(proc.pids || []).length > 0
                                ? `PID ${(proc.pids || []).join(', ')}`
                                : proc.exe_name}
                            </span>
                          </div>
                        </td>
                        <td className="code-font-mono code-text-xs">
                          {formatDiscoveryEndpoint(proc)}
                        </td>
                        <td className="code-text-xs code-color-muted">
                          提供 {(proc.services || []).length} · 订阅{' '}
                          {(proc.subscriptions || []).length}
                        </td>
                        <td>
                          {isEnrolled ? (
                            <span className="code-badge code-badge--success">已纳管</span>
                          ) : (
                            <span className="code-badge code-badge--secondary">未纳管</span>
                          )}
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            )}
          </div>

          <div className="agent-discovery-footer-controls">
            <div className="agent-discovery-footer-options">
              <label className="agent-discovery-group-select">
                <span>归属进程组</span>
                <select
                  className="code-select"
                  value={targetGroupId}
                  onChange={(e) => setTargetGroupId(e.target.value)}
                  data-testid="mount-enroll-target-group"
                >
                  <option value="">自动纳管暂存组（默认）</option>
                  {customProcessGroups.map((g) => (
                    <option key={g.id} value={String(g.id)}>
                      {g.name} ({g.code})
                    </option>
                  ))}
                </select>
              </label>

              <label
                className={`agent-discovery-auto-arm ${!isOnline ? 'agent-discovery-auto-arm--disabled' : ''}`}
                title="取消勾选则仅写入纳管记录（停用状态），暂不挂载探针"
              >
                <input
                  type="checkbox"
                  checked={isOnline && autoArmAfterEnroll}
                  disabled={!isOnline}
                  data-testid="enroll-auto-arm-checkbox"
                  onChange={(e) => setAutoArmAfterEnroll(e.target.checked)}
                />
                <span>纳管后立即激活探针</span>
              </label>
            </div>

            <div className="agent-discovery-footer-actions">
              <span className="code-text-xs code-color-muted">
                已选 <strong>{selectedDiscoveryKeys.size}</strong> 个未纳管进程
              </span>
              <div style={{ display: 'flex', gap: '0.5rem' }}>
                {onClose && (
                  <button
                    type="button"
                    className="code-btn code-btn--secondary"
                    onClick={onClose}
                    disabled={enrolling}
                  >
                    取消
                  </button>
                )}
                <button
                  type="button"
                  className="code-btn code-btn--primary"
                  disabled={enrolling || selectedDiscoveryKeys.size === 0}
                  onClick={() => void submitDiscoveryEnroll()}
                  data-testid="confirm-discovery-enroll-btn"
                >
                  {enrolling ? '正在纳管...' : `确认纳管 (${selectedDiscoveryKeys.size})`}
                </button>
              </div>
            </div>
          </div>
        </>
      ) : (
        <>
          <div className="agent-catalog-split">
            <div className="agent-catalog-tree">
              {existingCsgEndpoints.length > 0 && (
                <div className="code-form-item" style={{ marginBottom: 0 }}>
                  <label className="code-form-label" style={{ fontSize: '0.75rem' }}>
                    目标 CSG 环境（可选，默认不区分环境）
                  </label>
                  <select
                    className="code-select"
                    value={catalogCsgEndpoint}
                    onChange={(e) => setCatalogCsgEndpoint(e.target.value)}
                    data-testid="catalog-csg-select"
                    style={{ height: '30px', fontSize: '0.78rem' }}
                  >
                    <option value="">不限定 CSG 环境</option>
                    {existingCsgEndpoints.map((ep) => (
                      <option key={ep} value={ep}>
                        {ep}
                      </option>
                    ))}
                  </select>
                </div>
              )}

              <div style={{ position: 'relative' }}>
                <Search
                  size={13}
                  style={{
                    position: 'absolute',
                    left: '0.6rem',
                    top: '50%',
                    transform: 'translateY(-50%)',
                    color: 'var(--color-text-muted)',
                  }}
                />
                <input
                  type="text"
                  className="code-input"
                  placeholder="搜索标准架构进程..."
                  value={catalogSearch}
                  onChange={(e) => setCatalogSearch(e.target.value)}
                  style={{ paddingLeft: '1.8rem', fontSize: '0.8rem', height: '30px' }}
                />
              </div>

              <div style={{ flex: 1, overflowY: 'auto' }}>
                {loadingTree ? (
                  <div className="agent-catalog-empty">加载架构进程树...</div>
                ) : filteredGroups.length === 0 ? (
                  <div className="agent-catalog-empty" data-testid="catalog-empty-guide">
                    <span>暂无预定义的架构物理进程</span>
                    <button
                      type="button"
                      className="code-btn code-btn--primary code-btn--xs"
                      onClick={() => setMode('discovery')}
                    >
                      切回「从宿主机实时发现」自动识别
                    </button>
                  </div>
                ) : (
                  filteredGroups.map((g) => {
                    const isCollapsed = Boolean(collapsedGroups[String(g.id)]) && !catalogSearch;
                    const procs = g.processes || [];
                    return (
                      <div key={g.id} className="agent-catalog-group">
                        <div
                          className="agent-catalog-group__header"
                          onClick={() =>
                            setCollapsedGroups((prev) => ({
                              ...prev,
                              [String(g.id)]: !prev[String(g.id)],
                            }))
                          }
                        >
                          <div style={{ display: 'flex', alignItems: 'center', gap: '0.3rem' }}>
                            {isCollapsed ? <ChevronRight size={12} /> : <ChevronDown size={12} />}
                            <Layers size={13} style={{ color: 'var(--color-primary)' }} />
                            <span>{g.name}</span>
                          </div>
                          <span className="code-badge code-badge--secondary">{procs.length}</span>
                        </div>

                        {!isCollapsed && (
                          <div style={{ padding: '0.25rem' }}>
                            {procs.map((p) => {
                              const key = String(p.id);
                              const isMounted = alreadyMountedArchIds.has(key);
                              const isChecked = selectedArchProcIds.has(key);
                              const isActive = activeConfigProcId === key;
                              return (
                                <div
                                  key={p.id}
                                  className={`agent-catalog-proc ${
                                    isMounted
                                      ? 'agent-catalog-proc--mounted'
                                      : isActive
                                      ? 'agent-catalog-proc--active'
                                      : ''
                                  }`}
                                  data-testid={`mount-item-${p.id}`}
                                  onClick={() => {
                                    if (isMounted) return;
                                    if (isChecked) {
                                      setActiveConfigProcId(key);
                                    } else {
                                      toggleArchProcessSelect(key);
                                    }
                                  }}
                                >
                                  <div
                                    style={{
                                      display: 'flex',
                                      alignItems: 'center',
                                      gap: '0.4rem',
                                      minWidth: 0,
                                    }}
                                  >
                                    <input
                                      type="checkbox"
                                      checked={isMounted || isChecked}
                                      disabled={isMounted}
                                      onChange={() => toggleArchProcessSelect(key)}
                                      onClick={(e) => e.stopPropagation()}
                                      data-testid={`checkbox-proc-${p.id}`}
                                    />
                                    <div style={{ display: 'flex', flexDirection: 'column', minWidth: 0 }}>
                                      <span style={{ fontSize: '0.8rem', fontWeight: isChecked ? 600 : 400 }}>
                                        {p.name}
                                      </span>
                                      <span className="code-font-mono code-text-xs code-color-muted">
                                        {p.code}
                                      </span>
                                    </div>
                                  </div>

                                  {isMounted ? (
                                    <span
                                      className="code-badge code-badge--success"
                                      data-testid={`mounted-badge-${p.id}`}
                                    >
                                      已挂载
                                    </span>
                                  ) : (
                                    <span className="code-font-mono code-text-xs code-color-muted">
                                      {p.default_listen_port === 0
                                        ? '客户端'
                                        : `:${p.default_listen_port}`}
                                    </span>
                                  )}
                                </div>
                              );
                            })}
                          </div>
                        )}
                      </div>
                    );
                  })
                )}
              </div>
            </div>

            <div className="agent-catalog-config">
              {activeProcess && activeConfig ? (
                <div className="code-form">
                  <div
                    style={{
                      paddingBottom: '0.6rem',
                      marginBottom: '0.5rem',
                      borderBottom: '1px solid var(--color-border-primary)',
                    }}
                  >
                    <h4 style={{ margin: 0, fontSize: '0.95rem', fontWeight: 600 }}>
                      待添加实例配置 · {activeProcess.name}
                    </h4>
                    <span className="code-font-mono code-color-muted code-text-xs">
                      编码 {activeProcess.code} · 默认端口{' '}
                      {activeProcess.default_listen_port === 0
                        ? '0 (纯客户端)'
                        : activeProcess.default_listen_port}
                    </span>
                  </div>

                  <div className="code-form-item">
                    <label className="code-form-label">
                      覆盖监听端口（留空继承默认 {activeProcess.default_listen_port}）
                    </label>
                    <input
                      type="number"
                      className="code-input"
                      value={activeConfig.override_listen_port}
                      onChange={(e) =>
                        setOverrideConfigs((cur) => ({
                          ...cur,
                          [activeConfigProcId]: {
                            ...cur[activeConfigProcId],
                            override_listen_port: e.target.value,
                          },
                        }))
                      }
                      placeholder={`默认: ${activeProcess.default_listen_port}`}
                      min={0}
                      max={65535}
                      data-testid="input-override-port"
                    />
                  </div>

                  <div className="code-form-item">
                    <label className="code-form-label">
                      覆盖命令行特征（留空继承默认：{activeProcess.default_cmd_pattern || '无'}）
                    </label>
                    <input
                      type="text"
                      className="code-input code-font-mono"
                      value={activeConfig.override_cmd_pattern}
                      onChange={(e) =>
                        setOverrideConfigs((cur) => ({
                          ...cur,
                          [activeConfigProcId]: {
                            ...cur[activeConfigProcId],
                            override_cmd_pattern: e.target.value,
                          },
                        }))
                      }
                      placeholder={`默认: ${activeProcess.default_cmd_pattern || '无'}`}
                      data-testid="input-override-cmd"
                    />
                  </div>

                  <div className="code-form-item">
                    <label className="code-form-label">对外广播 IP（Advertise IP）</label>
                    <input
                      type="text"
                      className="code-input code-font-mono"
                      value={activeConfig.advertise_ip}
                      onChange={(e) =>
                        setOverrideConfigs((cur) => ({
                          ...cur,
                          [activeConfigProcId]: {
                            ...cur[activeConfigProcId],
                            advertise_ip: e.target.value,
                          },
                        }))
                      }
                      placeholder="留空默认本机"
                    />
                  </div>

                  <div className="code-form-item">
                    <label className="code-form-label">初始探针状态</label>
                    <select
                      className="code-select"
                      value={activeConfig.probe_desired_state}
                      onChange={(e) =>
                        setOverrideConfigs((cur) => ({
                          ...cur,
                          [activeConfigProcId]: {
                            ...cur[activeConfigProcId],
                            probe_desired_state: e.target.value as 'ARMED' | 'DISARMED',
                          },
                        }))
                      }
                      data-testid="select-desired-state"
                    >
                      <option value="ARMED">立即启用并待命</option>
                      <option value="DISARMED">暂不启用（稍后手动开启）</option>
                    </select>
                  </div>

                  <div className="code-form-item">
                    <label className="code-form-label">附加下游依赖端点（逗号分隔）</label>
                    <input
                      type="text"
                      className="code-input code-font-mono"
                      value={activeConfig.extra_downstreams}
                      onChange={(e) =>
                        setOverrideConfigs((cur) => ({
                          ...cur,
                          [activeConfigProcId]: {
                            ...cur[activeConfigProcId],
                            extra_downstreams: e.target.value,
                          },
                        }))
                      }
                      placeholder="如 127.0.0.1:9092, 10.0.0.1:8080"
                    />
                  </div>

                  <div className="code-form-item">
                    <label className="code-form-label">实例备注</label>
                    <textarea
                      className="code-textarea"
                      rows={2}
                      value={activeConfig.description}
                      onChange={(e) =>
                        setOverrideConfigs((cur) => ({
                          ...cur,
                          [activeConfigProcId]: {
                            ...cur[activeConfigProcId],
                            description: e.target.value,
                          },
                        }))
                      }
                      placeholder="说明该环境实例的特殊配置..."
                    />
                  </div>
                </div>
              ) : (
                <div className="agent-catalog-empty">
                  <Sliders size={32} style={{ opacity: 0.45 }} />
                  <p style={{ margin: 0 }}>
                    勾选左侧尚未挂载的架构进程以配置覆盖参数。本模式仅做安全增量添加，不会覆盖或删除已有进程。
                  </p>
                </div>
              )}
            </div>
          </div>

          <div className="agent-discovery-footer-controls">
            <div className="agent-discovery-footer-actions">
              <span className="code-text-xs code-color-muted">
                待增量添加 <strong>{selectedArchProcIds.size}</strong> 个架构进程（已挂载项不会被覆盖）
              </span>
              <div style={{ display: 'flex', gap: '0.5rem' }}>
                {onClose && (
                  <button
                    type="button"
                    className="code-btn code-btn--secondary"
                    onClick={onClose}
                    disabled={submittingCatalog}
                  >
                    取消
                  </button>
                )}
                <button
                  type="button"
                  className="code-btn code-btn--primary"
                  onClick={() => void handleSubmitCatalogAdd()}
                  disabled={submittingCatalog || selectedArchProcIds.size === 0}
                  data-testid="save-mounts-btn"
                >
                  {submittingCatalog ? '添加中...' : `确认添加 (${selectedArchProcIds.size}) 个进程`}
                </button>
              </div>
            </div>
          </div>
        </>
      )}

      <IdentityDisambiguationModal
        payload={disambiguationPayload}
        processGroup={disambigGroup}
        submitting={enrolling}
        onClose={() => setDisambiguationPayload(null)}
        onResolveAmbiguous={(processKey, archProcessId) => {
          const next = {
            ...enrollOverrides,
            [processKey]: { ...enrollOverrides[processKey], force_arch_process_id: archProcessId },
          };
          setEnrollOverrides(next);
          void submitDiscoveryEnroll(next);
        }}
        onConfirmLowConfidence={(processKey) => {
          const next = {
            ...enrollOverrides,
            [processKey]: { ...enrollOverrides[processKey], confirm_low_confidence: true },
          };
          setEnrollOverrides(next);
          void submitDiscoveryEnroll(next);
        }}
      />
    </div>
  );
};

export const AgentProcessMountDrawer: React.FC<AgentProcessMountDrawerProps> = ({
  open,
  onClose,
  agent,
  existingProcesses,
  onSuccess,
}) => {
  return (
    <Drawer
      open={open}
      onClose={onClose}
      title={`为 [${agent.name}] 添加进程`}
      subtitle={`端点: ${agent.endpoint} · ${agent.status === 'ONLINE' ? '在线' : '离线'}`}
      width="lg"
      destroyOnClose
    >
      <AgentProcessMountContent
        agent={agent}
        existingProcesses={existingProcesses}
        onSuccess={onSuccess}
        onClose={onClose}
      />
    </Drawer>
  );
};

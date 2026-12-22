import React, { useState, useEffect, useMemo, useCallback, useRef } from 'react';
import { useSearchParams, useInRouterContext } from 'react-router-dom';
import { Drawer } from '@code/common';
import { Search, ChevronDown, ChevronRight, AlertCircle, Sparkles } from 'lucide-react';
import { useToast } from '../../utils/toast';
import { useModuleNavigate, useModulePath } from '../../hooks/useModulePath';
import * as recordingApi from '../../api/recording';
import * as eventApi from '../../api/contract_event';
import type {
  RecordingSession,
  Process,
  Agent,
  NoiseRulesConfigDTO,
  PubsubCandidateDTO,
} from '../../types';
import { isMeshTransportProcess } from '../../types';
import './recording_drawer.css';

export interface RecordingStartDrawerProps {
  open: boolean;
  onClose: () => void;
  onSuccess: (session: RecordingSession) => void;
  allProcesses: Process[];
  allAgents: Agent[];
  isAdmin: boolean;
}

export interface RecordingStartContentProps {
  allProcesses: Process[];
  allAgents: Agent[];
  isAdmin: boolean;
  onClose: () => void;
  onSuccess: (session: RecordingSession) => void;
  onStateChange?: (state: {
    targetProcessIds: string[];
    currentAgent?: Agent;
    submitting: boolean;
    canSubmit: boolean;
    handleStart: () => Promise<void>;
  }) => void;
}

export interface GroupedProcesses {
  groupName: string;
  processes: Process[];
}

/**
 * 统一规范化后端 uint64 (number) 或前端 string 形态的实体 ID 为字符串，
 * 避免 `<select>` 原生 string value 与 JSON 数值 ID 使用 `===` 比较失配。
 */
export function normalizeId(id: string | number | null | undefined): string {
  if (id === null || id === undefined) return '';
  return String(id);
}

/**
 * 解析当前应选中的 Agent ID（统一返回 string）：
 * 1. 若 currentSelectedId 在 agents 中存在，保持当前选择；
 * 2. 否则若 preferredUrlAgentId 在 agents 中存在，优先使用 URL 指定 Agent；
 * 3. 唯一空闲目标自动选中。单台不可用时显示原因。
 */
export function resolveSelectedAgentId(
  agents: Agent[],
  currentSelectedId?: string | number | null,
  preferredUrlAgentId?: string | number | null
): string {
  if (!agents || agents.length === 0) return '';

  const currentNorm = normalizeId(currentSelectedId);
  if (currentNorm) {
    const existing = agents.find((a) => normalizeId(a.id) === currentNorm);
    if (existing) return normalizeId(existing.id);
  }

  const preferredNorm = normalizeId(preferredUrlAgentId);
  if (preferredNorm) {
    const preferred = agents.find((a) => normalizeId(a.id) === preferredNorm);
    if (preferred) return normalizeId(preferred.id);
  }

  const idle = agents.filter(a => a.status === 'ONLINE' && !a.lease_type);
  if (idle.length === 1) return normalizeId(idle[0].id);
  return agents.length === 1 ? normalizeId(agents[0].id) : '';
}

/**
 * 智能默认预选规则 (ADR-11 / F-15.4):
 * - 排除已卸载探针进程 (probe_desired_state === 'DISARMED')
 * - 可用数 1 <= N <= 5: 默认自动全选（单进程开箱 0 次额外点击）
 * - 可用数 N > 5: 默认自动勾选 probe_status === 'READY' 进程
 */
export function computeSmartDefaultSelection(procs: Process[]): string[] {
  const available = procs.filter((p) => p.probe_desired_state !== 'DISARMED');
  if (available.length === 0) return [];
  if (available.length <= 5) {
    return available.map((p) => normalizeId(p.id));
  }
  return available.filter((p) => p.probe_status === 'READY').map((p) => normalizeId(p.id));
}

interface RecordingStartInnerProps extends RecordingStartContentProps {
  urlAgentId?: string | null;
  urlSessionNo?: string | null;
  navigate?: (to: string) => void;
}

const RecordingStartInner: React.FC<RecordingStartInnerProps> = ({
  allProcesses,
  allAgents,
  isAdmin,
  onClose,
  onSuccess,
  onStateChange,
  urlAgentId,
  urlSessionNo,
  navigate,
}) => {
  const toast = useToast();
  const modulePath = useModulePath();

  // 1. 基础信息状态
  const [name, setName] = useState(() => urlSessionNo || '');
  const [scope, setScope] = useState<'SHARED' | 'PRIVATE'>('PRIVATE');

  const [selectedAgentId, setSelectedAgentId] = useState<string>(() =>
    resolveSelectedAgentId(allAgents, '', urlAgentId)
  );

  // 3. 业务进程树状态（智能默认规则：1..5 可用进程全选，>5 仅选 READY）
  const [targetProcessIds, setTargetProcessIds] = useState<string[]>(() => {
    const agtId = resolveSelectedAgentId(allAgents, '', urlAgentId);
    if (!agtId) return [];
    const procs = allProcesses.filter((p) => normalizeId(p.agent_id) === agtId);
    return computeSmartDefaultSelection(procs);
  });
  const [searchQuery, setSearchQuery] = useState('');
  const [collapsedGroups, setCollapsedGroups] = useState<Record<string, boolean>>({});

  // 4. 阈值与高级配置
  const [maxDurationSec, setMaxDurationSec] = useState(1800);
  const [maxFrames, setMaxFrames] = useState(100000);
  const [description, setDescription] = useState('');
  const [submitting, setSubmitting] = useState(false);

  // 4.5 噪音服务源头过滤 (DROP_AT_AGENT, ADR-25)
  const [noiseFilterEnabled, setNoiseFilterEnabled] = useState(true);
  const [noiseConfig, setNoiseConfig] = useState<NoiseRulesConfigDTO | null>(null);
  const [disabledDefaultRules, setDisabledDefaultRules] = useState<string[]>([]);
  const [extraExcludeText, setExtraExcludeText] = useState('');
  const [noisePanelExpanded, setNoisePanelExpanded] = useState(false);
  const [preview, setPreview] = useState<recordingApi.EventPreview>();
  const [included, setIncluded] = useState<string[]>([]);
  const [previewFailed, setPreviewFailed] = useState(false);

  // 4.6 Pub/Sub 边界盲录观测与候选发现 (ADR-46 D1 / D2 / D3)
  const [blindObservation, setBlindObservation] = useState(false);
  const [promotedTopicsText, setPromotedTopicsText] = useState('');
  const [candidatesOpen, setCandidatesOpen] = useState(false);
  const [candidatesLoading, setCandidatesLoading] = useState(false);
  const [obsCandidates, setObsCandidates] = useState<PubsubCandidateDTO[]>([]);
  const [selectedCandidateKeys, setSelectedCandidateKeys] = useState<string[]>([]);
  const [creatingDrafts, setCreatingDrafts] = useState(false);
  const previewKey = targetProcessIds.join(',');
  useEffect(() => {
    setPreview(undefined);
    setIncluded([]);
    setPreviewFailed(false);
    if (!previewKey) return;
    let active = true;
    recordingApi.previewRecordingEvents(previewKey.split(',').map(Number))
      .then((result) => {
        if (!active) return;
        setPreview(result);
        setIncluded(result.targets.map((t) => t.target_key));
      })
      .catch(() => { if (active) setPreviewFailed(true); });
    return () => { active = false; };
  }, [previewKey]);

  useEffect(() => {
    let active = true;
    recordingApi
      .getNoiseRulesConfig()
      .then((cfg) => {
        if (active) setNoiseConfig(cfg);
      })
      .catch(() => {
        // 测试或离线环境静默回退为空规则
      });
    return () => {
      active = false;
    };
  }, []);

  const loadCandidates = useCallback(async () => {
    setCandidatesLoading(true);
    try {
      const [candRes, promotedRes] = await Promise.all([
        eventApi.listPubsubObservationCandidates(),
        eventApi.getObservationPromotedTopics().catch(() => ({ product_id: 0, topics: [] })),
      ]);
      setObsCandidates(candRes.items || []);
      if (promotedRes.topics && promotedRes.topics.length > 0) {
        setPromotedTopicsText((prev) => prev || promotedRes.topics.join(', '));
      }
    } catch {
      // 候选视图加载失败不阻塞开录
    } finally {
      setCandidatesLoading(false);
    }
  }, []);

  const handleGenerateDraftsFromCandidates = async () => {
    const picked = obsCandidates.filter(
      (c) => selectedCandidateKeys.includes(c.key) && !c.is_dynamic && c.topic
    );
    if (picked.length === 0) {
      toast.error('请先勾选至少一条精确 Topic 候选（动态模板不直接进入精确绑定）');
      return;
    }
    setCreatingDrafts(true);
    try {
      const res = await eventApi.createDraftBindingsFromCandidates(
        picked.map((c) => ({
          topic: c.topic,
          side: c.side,
          arch_process_id: c.arch_process_id,
          catalog_id: c.catalog_id ?? null,
        }))
      );
      const createdCnt = res.created?.length ?? 0;
      const skippedCnt = res.skipped?.length ?? 0;
      toast.success(`已生成 ${createdCnt} 条待审核绑定草稿 (DRAFT)${skippedCnt > 0 ? `，跳过 ${skippedCnt} 条` : ''}`);
      setSelectedCandidateKeys([]);
      await loadCandidates();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '生成绑定草稿失败');
    } finally {
      setCreatingDrafts(false);
    }
  };

  const effectiveSelectedNoiseRules = useMemo(() => {
    const disabledSet = new Set(disabledDefaultRules.map((r) => r.toLowerCase()));
    const inherited = (noiseConfig?.effective_rules ?? []).filter(
      (r) => !disabledSet.has(r.toLowerCase())
    );
    const extra = extraExcludeText
      .split(/[\n\r,]+/)
      .map((s) => s.trim())
      .filter((s) => s.length > 0 && !s.startsWith('#'));
    const seen = new Set<string>();
    const merged: string[] = [];
    [...inherited, ...extra].forEach((r) => {
      const key = r.toLowerCase();
      if (!seen.has(key)) {
        seen.add(key);
        merged.push(r);
      }
    });
    return merged;
  }, [noiseConfig, disabledDefaultRules, extraExcludeText]);

  const initializedAgentRef = useRef<string | null>(null);
  // 记录已生效过的 urlAgentId，避免异步刷新 allAgents/allProcesses 时覆盖用户的手动切换
  const appliedUrlAgentRef = useRef<string | null>(
    (() => {
      const normUrl = normalizeId(urlAgentId);
      if (normUrl && allAgents.some((a) => normalizeId(a.id) === normUrl)) {
        return normUrl;
      }
      return null;
    })()
  );

  // 处理深层链接参数初始化（仅在 urlAgentId 首次命中可用 Agent 时单次生效）
  useEffect(() => {
    if (urlSessionNo) {
      setName((prev) => prev || urlSessionNo);
    }
    const normUrlAgentId = normalizeId(urlAgentId);
    if (!normUrlAgentId) {
      appliedUrlAgentRef.current = null;
      return;
    }
    if (appliedUrlAgentRef.current === normUrlAgentId) {
      return;
    }
    if (allAgents.some((a) => normalizeId(a.id) === normUrlAgentId)) {
      appliedUrlAgentRef.current = normUrlAgentId;
      setSelectedAgentId(normUrlAgentId);
      const agentProcs = allProcesses.filter((p) => normalizeId(p.agent_id) === normUrlAgentId);
      if (agentProcs.length > 0) {
        initializedAgentRef.current = normUrlAgentId;
        setTargetProcessIds(computeSmartDefaultSelection(agentProcs));
      } else {
        initializedAgentRef.current = null;
      }
    }
  }, [urlAgentId, urlSessionNo, allAgents, allProcesses]);

  // 选中唯一在线且空闲的 Agent（仅在未选中或当前选中已不存在时触发）
  useEffect(() => {
    if (allAgents.length === 0) {
      if (selectedAgentId !== '') {
        setSelectedAgentId('');
      }
      return;
    }

    const normSelected = normalizeId(selectedAgentId);
    if (normSelected && allAgents.some((a) => normalizeId(a.id) === normSelected)) {
      return;
    }

    const fallbackId = resolveSelectedAgentId(
      allAgents,
      '',
      appliedUrlAgentRef.current ? '' : urlAgentId
    );
    setSelectedAgentId(fallbackId);
  }, [allAgents, selectedAgentId, urlAgentId]);

  // 当切换选中的 Agent 时，对新 Agent 下的进程执行智能默认预选
  const handleAgentChange = (newAgentId: string) => {
    const normId = normalizeId(newAgentId);
    if (urlAgentId) {
      appliedUrlAgentRef.current = normalizeId(urlAgentId);
    }
    setSelectedAgentId(normId);
    const procs = allProcesses.filter((p) => normalizeId(p.agent_id) === normId);
    initializedAgentRef.current = procs.length > 0 ? normId : null;
    setTargetProcessIds(computeSmartDefaultSelection(procs));
  };

  const currentAgent = useMemo(() => {
    const normSelected = normalizeId(selectedAgentId);
    return allAgents.find((a) => normalizeId(a.id) === normSelected);
  }, [allAgents, selectedAgentId]);

  const isAgentOffline = currentAgent?.status === 'OFFLINE';
  const isAgentLeased = Boolean(currentAgent?.lease_type);

  const currentAgentProcesses = useMemo(() => {
    const normSelected = normalizeId(selectedAgentId);
    if (!normSelected) return [];
    return allProcesses.filter((p) => normalizeId(p.agent_id) === normSelected);
  }, [allProcesses, selectedAgentId]);

  useEffect(() => {
    const normSelected = normalizeId(selectedAgentId);
    if (!normSelected) return;
    if (initializedAgentRef.current !== normSelected && currentAgentProcesses.length > 0) {
      initializedAgentRef.current = normSelected;
      setTargetProcessIds(computeSmartDefaultSelection(currentAgentProcesses));
    }
  }, [selectedAgentId, currentAgentProcesses]);

  const groupedProcesses = useMemo(() => {
    const map = new Map<string, Process[]>();
    const query = searchQuery.trim().toLowerCase();

    currentAgentProcesses.forEach((proc) => {
      if (query) {
        const matchName = proc.name.toLowerCase().includes(query);
        const matchPort = String(proc.listen_port).includes(query);
        const matchGroup = (proc.group_name || '').toLowerCase().includes(query);
        if (!matchName && !matchPort && !matchGroup) {
          return;
        }
      }

      const grp = proc.group_name && proc.group_name.trim() ? proc.group_name.trim() : '默认进程组';
      if (!map.has(grp)) {
        map.set(grp, []);
      }
      map.get(grp)!.push(proc);
    });

    const result: GroupedProcesses[] = [];
    map.forEach((processes, groupName) => {
      result.push({ groupName, processes });
    });
    return result;
  }, [currentAgentProcesses, searchQuery]);

  // 选中的进程实体集合
  const selectedProcesses = useMemo(() => {
    const idSet = new Set(targetProcessIds.map(normalizeId));
    return currentAgentProcesses.filter((p) => idSet.has(normalizeId(p.id)));
  }, [currentAgentProcesses, targetProcessIds]);

  // 是否所有选中的进程探针均处于 READY 状态 (零重启录制)
  const isAllSelectedReady = useMemo(() => {
    if (selectedProcesses.length === 0) return false;
    return selectedProcesses.every((p) => p.probe_status === 'READY');
  }, [selectedProcesses]);

  // 是否存在需重连状态的进程 (NEED_RECONNECT)
  const hasNeedReconnect = useMemo(() => {
    return selectedProcesses.some((p) => p.probe_status === 'NEED_RECONNECT');
  }, [selectedProcesses]);

  const renderProbeBadge = (status?: string) => {
    switch (status) {
      case 'READY':
        return (
          <span
            className="code-badge"
            style={{
              fontSize: '0.675rem',
              padding: '1px 5px',
              background: 'rgba(34, 197, 94, 0.15)',
              color: 'var(--color-success)',
              border: '1px solid var(--color-success)',
            }}
            data-testid="probe-badge-ready"
          >
            🟢 READY
          </span>
        );
      case 'NEED_RECONNECT':
        return (
          <span
            className="code-badge"
            style={{
              fontSize: '0.675rem',
              padding: '1px 5px',
              background: 'rgba(234, 179, 8, 0.15)',
              color: 'var(--color-warning)',
              border: '1px solid var(--color-warning)',
            }}
            data-testid="probe-badge-need-reconnect"
          >
            🟡 NEED_RECONNECT
          </span>
        );
      case 'WAITING_PROC':
        return (
          <span
            className="code-badge"
            style={{
              fontSize: '0.675rem',
              padding: '1px 5px',
              background: 'rgba(59, 130, 246, 0.15)',
              color: 'var(--color-primary)',
              border: '1px solid var(--color-primary)',
            }}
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
              fontSize: '0.675rem',
              padding: '1px 5px',
              background: 'rgba(168, 85, 247, 0.15)',
              color: '#a855f7',
              border: '1px solid #a855f7',
            }}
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
              fontSize: '0.675rem',
              padding: '1px 5px',
              background: 'var(--color-bg-muted)',
              color: 'var(--color-text-muted)',
              border: '1px solid var(--color-border-primary)',
            }}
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
              fontSize: '0.675rem',
              padding: '1px 5px',
              background: 'var(--color-bg-muted)',
              color: 'var(--color-text-muted)',
            }}
            data-testid="probe-badge-offline"
          >
            ⚫ OFFLINE
          </span>
        );
      case 'ERROR':
      default:
        return (
          <span
            className="code-badge"
            style={{
              fontSize: '0.675rem',
              padding: '1px 5px',
              background: 'rgba(239, 68, 68, 0.15)',
              color: 'var(--color-danger)',
              border: '1px solid var(--color-danger)',
            }}
            data-testid="probe-badge-error"
          >
            🔴 {status || 'ERROR'}
          </span>
        );
    }
  };

  const handleAutoGenerateName = () => {
    const now = new Date();
    const pad = (n: number) => String(n).padStart(2, '0');
    const timeStr = `${now.getFullYear()}${pad(now.getMonth() + 1)}${pad(now.getDate())}-${pad(now.getHours())}${pad(now.getMinutes())}${pad(now.getSeconds())}`;
    const agentName = currentAgent ? currentAgent.name.replace(/[^a-zA-Z0-9_-]/g, '') : 'rpc';
    setName(`rec-${agentName}-${timeStr}`);
  };

  const toggleProcess = (procId: string | number) => {
    const normProcId = normalizeId(procId);
    const proc = currentAgentProcesses.find((p) => normalizeId(p.id) === normProcId);
    if (proc?.probe_desired_state === 'DISARMED') return;
    setTargetProcessIds((prev) => {
      const set = new Set(prev.map(normalizeId));
      if (set.has(normProcId)) {
        set.delete(normProcId);
      } else {
        set.add(normProcId);
      }
      return Array.from(set);
    });
  };

  const toggleGroup = (group: GroupedProcesses) => {
    const availableGroupProcs = group.processes.filter(
      (p) => p.probe_desired_state !== 'DISARMED'
    );
    const groupProcIds = availableGroupProcs.map((p) => normalizeId(p.id));
    if (groupProcIds.length === 0) return;
    const selectedSet = new Set(targetProcessIds.map(normalizeId));
    const allSelected = groupProcIds.every((id) => selectedSet.has(id));

    setTargetProcessIds((prev) => {
      const set = new Set(prev.map(normalizeId));
      if (allSelected) {
        groupProcIds.forEach((id) => set.delete(id));
      } else {
        groupProcIds.forEach((id) => set.add(id));
      }
      return Array.from(set);
    });
  };

  const toggleGroupCollapse = (groupName: string) => {
    setCollapsedGroups((prev) => ({
      ...prev,
      [groupName]: !prev[groupName],
    }));
  };

  const handleSelectAll = () => {
    const avail = currentAgentProcesses.filter((p) => p.probe_desired_state !== 'DISARMED');
    setTargetProcessIds(avail.map((p) => normalizeId(p.id)));
  };

  const handleSelectOnlyReady = () => {
    const ready = currentAgentProcesses.filter(
      (p) => p.probe_desired_state !== 'DISARMED' && p.probe_status === 'READY'
    );
    setTargetProcessIds(ready.map((p) => normalizeId(p.id)));
  };

  const handleCascadeDownstreams = () => {
    const selectedSet = new Set(targetProcessIds.map(normalizeId));
    const selectedProcs = currentAgentProcesses.filter((p) => selectedSet.has(normalizeId(p.id)));
    const toAdd = new Set<string>();

    selectedProcs.forEach((proc) => {
      // 1. 从 arch_process?.modules.dependencies 拓扑元数据中匹配同机下游
      const modules = proc.arch_process?.modules ?? [];
      modules.forEach((mod) => {
        const deps = mod.dependencies ?? [];
        deps.forEach((dep) => {
          const providerArchProcId =
            dep.provider_module?.arch_process_id ?? dep.provider_module?.arch_process?.id;
          const providerModuleId = dep.provider_module_id ?? dep.provider_module?.id;
          const providerProcId = dep.provider_module?.process_id;

          currentAgentProcesses.forEach((candidate) => {
            if (candidate.probe_desired_state === 'DISARMED') return;
            const candId = normalizeId(candidate.id);
            if (selectedSet.has(candId)) return;

            if (
              providerArchProcId != null &&
              candidate.arch_process_id != null &&
              String(candidate.arch_process_id) === String(providerArchProcId)
            ) {
              toAdd.add(candId);
            } else if (providerProcId != null && candId === normalizeId(providerProcId)) {
              toAdd.add(candId);
            } else if (providerModuleId != null) {
              if (candidate.process_modules?.some((pm) => String(pm.module_id) === String(providerModuleId))) {
                toAdd.add(candId);
              } else if (candidate.arch_process?.modules?.some((m) => String(m.id) === String(providerModuleId))) {
                toAdd.add(candId);
              }
            }
          });
        });
      });

      // 2. 从 extra_downstreams 或 default_extra_downstreams 端点中匹配同机端口
      const extraDownstreams = [
        ...(proc.extra_downstreams ?? []),
        ...(proc.arch_process?.default_extra_downstreams ?? []),
      ];
      extraDownstreams.forEach((endpoint) => {
        currentAgentProcesses.forEach((candidate) => {
          if (candidate.probe_desired_state === 'DISARMED') return;
          const candId = normalizeId(candidate.id);
          if (selectedSet.has(candId)) return;
          const candPort = String(candidate.effective_listen_port ?? candidate.listen_port);
          if (candPort !== '0' && (endpoint.endsWith(`:${candPort}`) || endpoint === candPort)) {
            toAdd.add(candId);
          }
        });
      });
    });

    if (toAdd.size > 0) {
      setTargetProcessIds((prev) => Array.from(new Set([...prev.map(normalizeId), ...toAdd])));
      toast.success(`已自动级联勾选 ${toAdd.size} 个同机下游依赖进程`);
    } else {
      toast.info('未发现更多未勾选的同机依赖下游进程');
    }
  };

  const handleClearAll = () => {
    setTargetProcessIds([]);
  };

  const handleStart = useCallback(async () => {
    if (!name.trim()) {
      toast.error('请输入录制批次名称');
      return;
    }
    if (!selectedAgentId) {
      toast.error('请选择有效的目标宿主机 Agent');
      return;
    }
    if (isAgentOffline) {
      toast.error('目标 Agent 处于离线状态，无法下发 eBPF 探针租约');
      return;
    }
    if (isAgentLeased) {
      toast.error('目标 Agent 当前已有排他租约占用中，无法发起新录制');
      return;
    }
    if (targetProcessIds.length === 0) {
      toast.error('请至少在业务进程树中勾选一个监控目标进程');
      return;
    }

    setSubmitting(true);
    try {
      const promotedTopics = promotedTopicsText
        .split(/[\n\r,]+/)
        .map((s) => s.trim())
        .filter((s) => s.length > 0);
      const sess = await recordingApi.startRecordingSession({
        name: name.trim(),
        scope,
        target_process_ids: targetProcessIds,
        included_event_target_keys: included,
        max_duration_sec: maxDurationSec,
        max_frames: maxFrames,
        noise_filter_enabled: noiseFilterEnabled,
        noise_exclude_rules: noiseFilterEnabled ? effectiveSelectedNoiseRules : [],
        blind_observation: blindObservation,
        observation_promoted_topics: blindObservation ? promotedTopics : [],
        description: description.trim(),
      });
      toast.success(`协同录制批次 [${sess.session_no}] 启动成功`);
      onSuccess(sess);
      onClose();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '启动协同录制失败');
    } finally {
      setSubmitting(false);
    }
  }, [
    name,
    selectedAgentId,
    isAgentOffline,
    isAgentLeased,
    targetProcessIds,
    included,
    scope,
    maxDurationSec,
    maxFrames,
    noiseFilterEnabled,
    effectiveSelectedNoiseRules,
    blindObservation,
    promotedTopicsText,
    description,
    toast,
    onSuccess,
    onClose,
  ]);

  const canSubmit =
    (Boolean(preview) || previewFailed) &&
    !submitting &&
    Boolean(currentAgent) &&
    !isAgentOffline &&
    !isAgentLeased &&
    targetProcessIds.length > 0 &&
    Boolean(name.trim());

  useEffect(() => {
    onStateChange?.({
      targetProcessIds,
      currentAgent,
      submitting,
      canSubmit,
      handleStart,
    });
  }, [targetProcessIds, currentAgent, submitting, canSubmit, handleStart, onStateChange]);

  return (
    <div className="code-recording-start-drawer" data-testid="recording-start-drawer">
      {/* 1. 选择录制环境与可见范围区 */}
      <section className="code-recording-drawer-section">
        <div className="code-recording-drawer-section-title">1. 选择录制环境与可见范围</div>

        <div className="code-form-item">
          <label className="code-form-label code-required">素材归属作用域</label>
          <div className="code-scope-cards-grid">
            <div
              className={`code-scope-card ${scope === 'PRIVATE' ? 'code-scope-card--active' : ''}`}
              onClick={() => setScope('PRIVATE')}
              data-testid="scope-card-private"
            >
              <div className="code-scope-card-header">
                <input
                  type="radio"
                  name="rec_drawer_scope"
                  value="PRIVATE"
                  checked={scope === 'PRIVATE'}
                  onChange={() => setScope('PRIVATE')}
                />
                <span className="code-scope-card-title">个人私有素材</span>
                <span className="code-badge code-badge--info">PRIVATE</span>
              </div>
              <div className="code-scope-card-desc">
                仅本人可见与调试，用后可随时清理，不影响团队回归基线
              </div>
            </div>

            {isAdmin && (
              <div
                className={`code-scope-card ${scope === 'SHARED' ? 'code-scope-card--active' : ''}`}
                onClick={() => setScope('SHARED')}
                data-testid="scope-card-shared"
              >
                <div className="code-scope-card-header">
                  <input
                    type="radio"
                    name="rec_drawer_scope"
                    value="SHARED"
                    checked={scope === 'SHARED'}
                    onChange={() => setScope('SHARED')}
                  />
                  <span className="code-scope-card-title">团队公共基线</span>
                  <span className="code-badge code-badge--success">SHARED</span>
                </div>
                <div className="code-scope-card-desc">
                  全员可见，可作为架构一致性比对与自动化回归基线
                </div>
              </div>
            )}
          </div>
        </div>
        <div className="code-form-item">
          <label className="code-form-label code-required">目标宿主机 Agent</label>
          <div className="code-agent-selector-wrapper">
            <select
              className="code-select code-agent-select-field"
              value={normalizeId(selectedAgentId)}
              onChange={(e) => handleAgentChange(e.target.value)}
              data-testid="select-target-agent"
            >
              {!selectedAgentId && allAgents.length > 0 && <option value="">请选择目标宿主机</option>}
              {allAgents.length === 0 ? (
                <option value="">暂无可用 Agent</option>
              ) : (
                allAgents.map((agt) => {
                  const agtId = normalizeId(agt.id);
                  const isOnline = agt.status === 'ONLINE';
                  const isBusy = Boolean(agt.lease_type);
                  let statusLabel = isOnline ? '🟢 在线 / 空闲' : '🔴 离线';
                  if (isOnline && isBusy) {
                    statusLabel = `🔒 占用中 (${agt.lease_type})`;
                  }
                  return (
                    <option key={agtId} value={agtId}>
                      {agt.name} ({agt.endpoint || '无端点'}) [{statusLabel}] [{agt.scope}]
                    </option>
                  );
                })
              )}
            </select>

            {!allAgents.length && navigate && <button type="button" className="btn btn-secondary btn-sm"
              onClick={() => { onClose(); navigate('/agents'); }}>前往 Agent 与进程接入环境</button>}
            {/* 异常状态告警门禁 */}
            {isAgentOffline && (
              <div className="code-agent-alert">
                <AlertCircle size={16} />
                <span>当前选中的 Agent 处于离线状态，无法下发 eBPF 探针租约，请先确保宿主机 Agent 已启动。</span>
              </div>
            )}
            {isAgentLeased && (
              <div className="code-agent-alert code-agent-alert--warning">
                <AlertCircle size={16} />
                <span>
                  当前 Agent 处于 <strong>{currentAgent?.lease_type}</strong> 排他租约中
                  {currentAgent?.lease_holder_name ? ` (租用人: ${currentAgent.lease_holder_name})` : ''}，暂不可发起并发录制。
                </span>
              </div>
            )}
          </div>
        </div>

      </section>
      <section className="code-recording-drawer-section">
        <div className="code-recording-drawer-section-title">2. 选择业务进程</div>
        <div className="code-form-item">
          <div className="code-form-label-row code-flex-between">
            <label className="code-form-label code-required">
              本次采集目标进程（从已挂载进程中圈定范围 · 默认同时录制入口 INGRESS 与出口 EGRESS）
            </label>
            <span className="code-text-sm code-text-muted">
              当前主机共 {currentAgentProcesses.length} 个进程
            </span>
          </div>

          <div
            className={`code-process-tree-box ${isAgentOffline || isAgentLeased ? 'code-process-tree-box--disabled' : ''}`}
          >
            {/* 树工具栏 */}
            <div className="code-process-tree-toolbar">
              <div className="code-process-tree-search">
                <Search size={14} className="code-process-tree-search-icon" />
                <input
                  type="text"
                  className="code-process-tree-search-input"
                  placeholder="过滤进程名、端口或组名..."
                  value={searchQuery}
                  onChange={(e) => setSearchQuery(e.target.value)}
                />
              </div>
              <div className="code-process-tree-actions" style={{ display: 'flex', gap: '0.25rem', flexWrap: 'wrap' }}>
                <button
                  type="button"
                  className="code-process-tree-btn"
                  data-testid="select-all-available-btn"
                  onClick={handleSelectAll}
                  disabled={
                    currentAgentProcesses.filter(
                      (p) => p.probe_desired_state !== 'DISARMED'
                    ).length === 0
                  }
                  title="全选当前 Agent 下所有探针未卸载的可用业务进程"
                >
                  全选可用
                </button>
                <button
                  type="button"
                  className="code-process-tree-btn"
                  data-testid="select-only-ready-btn"
                  onClick={handleSelectOnlyReady}
                  disabled={
                    currentAgentProcesses.filter(
                      (p) =>
                        p.probe_desired_state !== 'DISARMED' &&
                        p.probe_status === 'READY'
                    ).length === 0
                  }
                  title="仅勾选探针处于 READY 状态的进程"
                >
                  仅选就绪
                </button>
                <button
                  type="button"
                  className="code-process-tree-btn"
                  data-testid="select-cascade-downstream-btn"
                  onClick={handleCascadeDownstreams}
                  disabled={targetProcessIds.length === 0}
                  title="根据架构契约与本地拓扑元数据，自动级联补选已勾选进程的同机下游依赖"
                >
                  🔗 勾选关联下游
                </button>
                <button
                  type="button"
                  className="code-process-tree-btn"
                  data-testid="clear-all-selection-btn"
                  onClick={handleClearAll}
                  disabled={targetProcessIds.length === 0}
                >
                  清空
                </button>
              </div>
            </div>

            {/* 树主体 */}
            <div className="code-process-tree-body">
              {currentAgentProcesses.length === 0 ? (
                <div
                  className="code-process-tree-empty code-process-tree-empty--guide"
                  data-testid="empty-processes-guide"
                  style={{ textAlign: 'center', padding: '2rem 1rem' }}
                >
                  <p
                    style={{
                      margin: '0 0 1rem 0',
                      color: 'var(--color-text-secondary)',
                      fontSize: '0.875rem',
                    }}
                  >
                    该 Agent 暂未挂载任何架构物理进程，无法圈定出入站采集范围。
                  </p>
                  <button
                    type="button"
                    className="code-btn code-btn--primary code-btn--sm"
                    data-testid="goto-mount-process-btn"
                    onClick={() => {
                      onClose();
                      const targetUrl = modulePath(`/agents?scope=${currentAgent?.scope || 'SHARED'}&agent_id=${selectedAgentId}&open_mount=1`);
                      if (navigate) {
                        navigate(targetUrl);
                      } else if (typeof window !== 'undefined') {
                        window.location.href = targetUrl;
                      }
                    }}
                  >
                    前往挂载架构进程 →
                  </button>
                </div>
              ) : groupedProcesses.length === 0 ? (
                <div className="code-process-tree-empty">未匹配到符合过滤条件的进程</div>
              ) : (
                groupedProcesses.map((group) => {
                  const isCollapsed = Boolean(collapsedGroups[group.groupName]) && !searchQuery;
                  const groupProcIds = group.processes.map((p) => normalizeId(p.id));
                  const selectedSet = new Set(targetProcessIds.map(normalizeId));
                  const selectedCount = groupProcIds.filter((id) =>
                    selectedSet.has(id)
                  ).length;
                  const isAllSelected =
                    selectedCount === groupProcIds.length && groupProcIds.length > 0;
                  const isIndeterminate =
                    selectedCount > 0 && selectedCount < groupProcIds.length;

                  return (
                    <div key={group.groupName} className="code-process-group-item">
                      {/* 组头 */}
                      <div
                        className="code-process-group-header"
                        onClick={() => toggleGroupCollapse(group.groupName)}
                      >
                        <div className="code-process-group-left">
                          <span className="code-process-group-toggle">
                            {isCollapsed ? <ChevronRight size={14} /> : <ChevronDown size={14} />}
                          </span>
                          <input
                            type="checkbox"
                            checked={isAllSelected}
                            ref={(el) => {
                              if (el) el.indeterminate = isIndeterminate;
                            }}
                            onChange={(e) => {
                              e.stopPropagation();
                              toggleGroup(group);
                            }}
                            onClick={(e) => e.stopPropagation()}
                          />
                          <span className="code-process-group-name">{group.groupName}</span>
                        </div>
                        <span className="code-process-group-count">
                          ({selectedCount}/{group.processes.length})
                        </span>
                      </div>

                      {/* 进程子项 */}
                      {!isCollapsed && (
                        <div className="code-process-leaf-list">
                          {group.processes.map((proc) => {
                            const procId = normalizeId(proc.id);
                            const isDisarmed = proc.probe_desired_state === 'DISARMED';
                            const checked = selectedSet.has(procId);
                            const moduleBinding = proc.process_modules?.[0];
                            const isClientOnly = proc.listen_port === 0;

                            return (
                              <div
                                key={procId}
                                className={`code-process-leaf-item ${isDisarmed ? 'code-process-leaf-item--disabled' : ''}`}
                                style={isDisarmed ? { opacity: 0.6, cursor: 'not-allowed' } : undefined}
                                onClick={() => {
                                  if (!isDisarmed) toggleProcess(procId);
                                }}
                                title={isDisarmed ? '探针已被卸载，需在 Agent 管理中重新挂载' : undefined}
                              >
                                <div className="code-process-leaf-left">
                                  <input
                                    type="checkbox"
                                    checked={checked && !isDisarmed}
                                    disabled={isDisarmed}
                                    onChange={() => {
                                      if (!isDisarmed) toggleProcess(procId);
                                    }}
                                    onClick={(e) => e.stopPropagation()}
                                  />
                                  <span className="code-process-leaf-name">{proc.name}</span>
                                  {isClientOnly ? (
                                    isMeshTransportProcess(proc) ? (
                                      <span className="code-process-port-badge code-process-port-badge--client">
                                        dophi_mesh
                                      </span>
                                    ) : (
                                      <span className="code-process-port-badge code-process-port-badge--client">
                                        纯客户端
                                      </span>
                                    )
                                  ) : (
                                    <span className="code-process-port-badge">
                                      端口: {proc.listen_port}
                                    </span>
                                  )}
                                  {isDisarmed ? (
                                    <span
                                      className="code-badge"
                                      style={{
                                        fontSize: '0.675rem',
                                        padding: '1px 5px',
                                        background: 'var(--color-bg-muted)',
                                        color: 'var(--color-text-muted)',
                                        border: '1px solid var(--color-border-primary)',
                                      }}
                                      data-testid="probe-badge-disarmed"
                                      title="探针已被卸载，需在 Agent 管理中重新挂载"
                                    >
                                      ⚪ DISARMED
                                    </span>
                                  ) : (
                                    renderProbeBadge(proc.probe_status)
                                  )}
                                </div>
                                <div className="code-process-leaf-right">
                                  {moduleBinding?.module && (
                                    <span
                                      className="code-process-module-tag"
                                      title={`承载模块: ${moduleBinding.module.name} (${moduleBinding.module.code})`}
                                    >
                                      模块: {moduleBinding.module.name}
                                    </span>
                                  )}
                                </div>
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

          {/* 零重启即刻录制就绪 Banner (AC-M10-05) */}
          {isAllSelectedReady && (
            <div
              className="code-agent-alert code-agent-alert--success"
              data-testid="zero-restart-ready-banner"
              style={{
                display: 'flex',
                alignItems: 'center',
                gap: '0.5rem',
                padding: '0.6rem 0.8rem',
                borderRadius: 'var(--radius-sm)',
                background: 'rgba(34, 197, 94, 0.12)',
                border: '1px solid var(--color-success)',
                color: 'var(--color-text-primary)',
                marginTop: '0.5rem',
                fontSize: '0.825rem',
              }}
            >
              <Sparkles size={15} style={{ color: 'var(--color-success)', flexShrink: 0 }} />
              <span>⚡ 零重启即刻录制就绪：所有勾选目标进程探针均处于 READY 状态，可直接录制（免重启宿主进程）！</span>
            </div>
          )}

          {/* 需重连释放历史长连接警示 Banner (AC-M10-05) */}
          {hasNeedReconnect && (
            <div
              className="code-agent-alert code-agent-alert--warning"
              data-testid="need-reconnect-warning"
              style={{
                display: 'flex',
                alignItems: 'center',
                gap: '0.5rem',
                padding: '0.6rem 0.8rem',
                borderRadius: 'var(--radius-sm)',
                background: 'rgba(234, 179, 8, 0.12)',
                border: '1px solid var(--color-warning)',
                color: 'var(--color-text-primary)',
                marginTop: '0.5rem',
                fontSize: '0.825rem',
              }}
            >
              <AlertCircle size={15} style={{ color: 'var(--color-warning)', flexShrink: 0 }} />
              <span>⚠️ 存在历史长连接警示：检测到勾选的进程中存在需重连状态 (NEED_RECONNECT)，可能存在未截获的历史长连接，建议重连客户端以实现完整RPC 报文捕获。</span>
            </div>
          )}
        </div>
      </section>

      <section className="code-recording-drawer-section">
        <div className="code-recording-drawer-section-title">3. 确认录制范围</div>
        <div className="code-form-item">
          <label className="code-form-label code-required">批次名称</label>
          <div className="code-input-with-action">
            <input
              type="text"
              className="code-input"
              placeholder="例如：20261101-订单中心核心结算调用录制"
              value={name}
              onChange={(e) => setName(e.target.value)}
            />
            <button
              type="button"
              className="code-btn code-btn--secondary"
              onClick={handleAutoGenerateName}
              title="根据当前时间与 Agent 自动填充批次名称"
            >
              <Sparkles size={14} className="code-mr-xs" />
              自动生成名称
            </button>
          </div>
        </div>

        <div className="cc-context">
          <strong>{currentAgent?.name || '尚未选择环境'}</strong>
          {scope === 'PRIVATE' ? '个人私有' : '团队共享'} · {targetProcessIds.length} 个进程 · 最多 {maxDurationSec} 秒 / {maxFrames} 帧
          <span>{noiseFilterEnabled ? '已开启源头过滤，命中规则的调用将被丢弃' : '全量录制'}</span>
        </div>

        {previewKey && (
          <div className="code-p-sm code-mt-sm" data-testid="recording-event-topics-preview">
            <strong>契约事件采集</strong>
            {previewFailed ? <p role="alert">预览失败，本次只录制 RPC。请重新选择进程再试。</p>
              : !preview && <p>正在核对发布者、端点与租户…</p>}
            {preview?.targets.map((t) => t.topics.map((topic) =>
              t.binding_ids[topic].map((id) => (
                <div key={t.target_key}>
                  <label>
                    <input type="checkbox" checked={included.includes(t.target_key)}
                      onChange={(e) => {
                        const checked = e.target.checked;
                        setIncluded((prev) => checked ? [...prev, t.target_key] : prev.filter((key) => key !== t.target_key));
                      }} />
                    {topic} · {t.process_name} · {t.source === 'auto_publisher_heal' ? '只补挂事件' : '已选发布者'}
                    {' '}· 实例 #{t.process_id} · {t.csg_endpoint} · UID {t.expected_uid} · 候选 PID {t.pids.join(', ')} · 绑定 #{id}
                    {t.publisher_arg && ' · 按控制器参数核验'}
                  </label>
                </div>
              ))
            ))}
            {preview?.diagnostics.map((d, i) => <p key={i} role="status">{d.message}</p>)}
            {preview && included.length < preview.targets.length ? <p role="alert">已排除部分或全部事件，有状态入口可能无法重放。</p> : null}
            {preview && <small>开始录制时会重新核验实际 PID 和 UID。取消勾选不影响 RPC 录制。</small>}

            {/* ADR-46 边界盲录观测开关与候选发现抽屉区 */}
            <div
              style={{
                marginTop: '10px',
                paddingTop: '10px',
                borderTop: '1px solid var(--color-border-primary)',
                display: 'flex',
                flexDirection: 'column',
                gap: '8px',
              }}
              data-testid="recording-blind-observation-section"
            >
              <label style={{ display: 'flex', alignItems: 'center', gap: '8px', fontSize: '13px' }}>
                <input
                  type="checkbox"
                  checked={blindObservation}
                  data-testid="toggle-blind-observation"
                  onChange={(e) => {
                    const checked = e.target.checked;
                    setBlindObservation(checked);
                    if (checked && !candidatesOpen) {
                      setCandidatesOpen(true);
                      void loadCandidates();
                    }
                  }}
                />
                <span>
                  <strong>开启 Pub/Sub 边界盲录观测 (PUB + DELIVER)</strong>
                </span>
              </label>
              <div className="code-text-xs code-color-muted">
                仅对已勾选的被录制进程挂载 P-1/P-2 盲录观测，落入独立观测表（自动降采样高频心跳，7 天过期，严禁直接用于重放注入）；自动补挂发布者绝不越权采集其他 topic。
                {preview && preview.blind_observation_supported === false && (
                  <span style={{ color: 'var(--color-warning)', marginLeft: '6px' }}>
                    （当前 Agent 尚未协商 blind_observation 能力，开启后将自动降级为仅契约模式）
                  </span>
                )}
              </div>

              {blindObservation && (
                <div className="code-form-item" style={{ marginBottom: 0 }}>
                  <label className="code-form-label" style={{ fontSize: '12px' }}>
                    本次全量采集 Topic（豁免自适应降采样，逗号或换行分隔，不扩大授权与注入资格）:
                  </label>
                  <input
                    type="text"
                    className="code-input code-input--sm"
                    data-testid="input-observation-promoted-topics"
                    placeholder="例如：SWP_EH_EVENT, AllProcessInfo"
                    value={promotedTopicsText}
                    onChange={(e) => setPromotedTopicsText(e.target.value)}
                  />
                </div>
              )}

              <div>
                <button
                  type="button"
                  className="code-btn code-btn--secondary code-btn--xs"
                  data-testid="btn-toggle-obs-candidates"
                  onClick={() => {
                    const next = !candidatesOpen;
                    setCandidatesOpen(next);
                    if (next) void loadCandidates();
                  }}
                >
                  {candidatesOpen ? '收起观测候选榜' : '查看观测聚合候选榜 ∪ 静态目录'}
                </button>
              </div>

              {candidatesOpen && (
                <div
                  data-testid="recording-obs-candidates-panel"
                  style={{
                    border: '1px solid var(--color-border-primary)',
                    borderRadius: 'var(--radius-sm)',
                    padding: '8px',
                    background: 'var(--color-bg-surface)',
                    display: 'flex',
                    flexDirection: 'column',
                    gap: '6px',
                  }}
                >
                  <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: '8px', flexWrap: 'wrap' }}>
                    <span className="code-text-xs code-color-muted">
                      最大载荷长度与截断比例均<strong>基于留样统计</strong>；仅统计当前用户可见会话。
                    </span>
                    <button
                      type="button"
                      className="code-btn code-btn--primary code-btn--xs"
                      disabled={creatingDrafts || selectedCandidateKeys.length === 0}
                      data-testid="btn-create-drafts-from-candidates"
                      onClick={() => void handleGenerateDraftsFromCandidates()}
                    >
                      {creatingDrafts ? '生成中...' : `勾选生成 DRAFT 草稿 (${selectedCandidateKeys.length})`}
                    </button>
                  </div>

                  {candidatesLoading ? (
                    <div className="code-text-xs code-color-muted">正在加载观测候选...</div>
                  ) : obsCandidates.length === 0 ? (
                    <div className="code-text-xs code-color-muted">暂无历史观测候选或静态事件目录。</div>
                  ) : (
                    <div style={{ maxHeight: '200px', overflow: 'auto' }}>
                      <table className="code-table code-table--compact">
                        <thead>
                          <tr>
                            <th style={{ width: '28px' }} />
                            <th>Topic / 模板</th>
                            <th>方向 / 分类</th>
                            <th>留样数 / 最大长度 (基于留样统计)</th>
                            <th>绑定态</th>
                          </tr>
                        </thead>
                        <tbody>
                          {obsCandidates.map((cand) => {
                            const checked = selectedCandidateKeys.includes(cand.key);
                            return (
                              <tr key={cand.key}>
                                <td>
                                  <input
                                    type="checkbox"
                                    disabled={cand.is_dynamic}
                                    checked={checked}
                                    onChange={(e) => {
                                      const on = e.target.checked;
                                      setSelectedCandidateKeys((prev) =>
                                        on ? [...prev, cand.key] : prev.filter((k) => k !== cand.key)
                                      );
                                    }}
                                  />
                                </td>
                                <td className="code-font-mono">
                                  {cand.is_dynamic ? (
                                    <span>
                                      <span className="code-badge code-badge--info">动态</span>{' '}
                                      {cand.topic_pattern}
                                    </span>
                                  ) : (
                                    cand.topic
                                  )}
                                </td>
                                <td>
                                  {cand.side && <span className="code-badge code-badge--neutral">{cand.side}</span>}{' '}
                                  <span
                                    className={`code-badge ${
                                      cand.rate_category === 'BOUND_CONTRACT'
                                        ? 'code-badge--success'
                                        : cand.rate_category === 'HIGH_FREQ_NOISE'
                                        ? 'code-badge--warning'
                                        : 'code-badge--info'
                                    }`}
                                  >
                                    {cand.rate_category === 'BOUND_CONTRACT'
                                      ? '已绑定契约'
                                      : cand.rate_category === 'HIGH_FREQ_NOISE'
                                      ? '高频疑似心跳'
                                      : '正常业务'}
                                  </span>
                                </td>
                                <td className="code-font-mono code-text-xs">
                                  {cand.sample_count > 0
                                    ? `${cand.sample_count} 次 · 最大 ${cand.max_orig_len}B${cand.truncated_count > 0 ? ` · 截断 ${Math.round(cand.truncated_ratio * 100)}%` : ''} (基于留样统计)`
                                    : '静态目录'}
                                </td>
                                <td>
                                  <span className="code-badge code-badge--secondary">{cand.binding_status}</span>
                                </td>
                              </tr>
                            );
                          })}
                        </tbody>
                      </table>
                    </div>
                  )}
                </div>
              )}
            </div>
          </div>
        )}
      </section>
      <details className="cc-more">
        <summary>高级设置 · 噪音过滤、录制上限与备注</summary>
      <section className="code-recording-drawer-section" data-testid="recording-noise-filter-section">
        <div className="code-recording-drawer-section-title">噪音服务源头过滤</div>
        <div className="code-noise-filter-card">
          <div className="code-noise-filter-card__head">
            <label className="code-noise-filter-toggle">
              <input
                type="checkbox"
                checked={noiseFilterEnabled}
                onChange={(e) => setNoiseFilterEnabled(e.target.checked)}
                data-testid="toggle-recording-noise-filter"
              />
              <span>
                在 Agent 源头丢弃低关注/噪音服务调用（如 Log / Monitor，不占最大帧数配额）
              </span>
            </label>
            <button
              type="button"
              className="code-process-tree-btn"
              onClick={() => setNoisePanelExpanded((prev) => !prev)}
              data-testid="btn-expand-noise-rules"
            >
              {noisePanelExpanded
                ? '收起规则明细'
                : `规则明细 (${effectiveSelectedNoiseRules.length} 条)`}
            </button>
          </div>
          <div className="code-noise-filter-card__hint">
            {noiseFilterEnabled
              ? '提示：命中规则的调用将在采集侧直接丢弃；若后续需要对同步回包的噪音服务做完整离线重放，可取消勾选切换为全量录制。'
              : '当前已切换为「全量录制」模式，不会在 Agent 源头丢弃任何服务调用。'}
          </div>

          {noisePanelExpanded && (
            <div className="code-noise-filter-card__body">
              <div className="code-noise-filter-subhead">
                继承的全局规则与台账噪音服务（取消勾选可本次录制临时放行）：
              </div>
              {(noiseConfig?.effective_rules ?? []).length > 0 ? (
                <div className="code-noise-rules-chips">
                  {(noiseConfig?.effective_rules ?? []).map((rule) => {
                    const isDisabled = disabledDefaultRules.some(
                      (r) => r.toLowerCase() === rule.toLowerCase()
                    );
                    return (
                      <label
                        key={rule}
                        className={`code-noise-rule-chip ${isDisabled ? 'code-noise-rule-chip--disabled' : ''}`}
                      >
                        <input
                          type="checkbox"
                          checked={!isDisabled}
                          disabled={!noiseFilterEnabled}
                          onChange={() => {
                            setDisabledDefaultRules((prev) => {
                              const exists = prev.some(
                                (r) => r.toLowerCase() === rule.toLowerCase()
                              );
                              if (exists) {
                                return prev.filter((r) => r.toLowerCase() !== rule.toLowerCase());
                              }
                              return [...prev, rule];
                            });
                          }}
                        />
                        <code className="code-font-mono">{rule}</code>
                      </label>
                    );
                  })}
                </div>
              ) : (
                <div className="code-noise-filter-empty">
                  当前尚未配置全局噪音规则或台账标记（可在「模块参数配置 → noise_service_rules」或「架构模型 → 设为噪音」统一维护，或直接在下方临时填写）。
                </div>
              )}

              <div className="code-form-item code-mt-xs">
                <label className="code-form-label">本次录制临时追加排除规则（逗号或换行分隔）</label>
                <textarea
                  className="code-textarea"
                  rows={2}
                  disabled={!noiseFilterEnabled}
                  placeholder="例如：*LogService*, MonitorSvc:Ping"
                  value={extraExcludeText}
                  onChange={(e) => setExtraExcludeText(e.target.value)}
                  data-testid="input-extra-noise-rules"
                />
              </div>
            </div>
          )}
        </div>
      </section>

      {/* 录制阈值与备注区 */}
      <section className="code-recording-drawer-section">
        <div className="code-recording-drawer-section-title">录制阈值与备注</div>

        <div className="code-grid code-grid-2 code-gap-md">
          <div className="code-form-item">
            <label className="code-form-label">最大持续时间 (秒)</label>
            <input
              type="number"
              className="code-input"
              value={maxDurationSec}
              onChange={(e) => setMaxDurationSec(Number(e.target.value) || 1800)}
            />
          </div>
          <div className="code-form-item">
            <label className="code-form-label">最大捕获帧数</label>
            <input
              type="number"
              className="code-input"
              value={maxFrames}
              onChange={(e) => setMaxFrames(Number(e.target.value) || 100000)}
            />
          </div>
        </div>

        <div className="code-form-item">
          <label className="code-form-label">批次描述与备注</label>
          <textarea
            className="code-textarea"
            rows={2}
            placeholder="说明本次录制的测试场景、涉及模块与用例编号..."
            value={description}
            onChange={(e) => setDescription(e.target.value)}
          />
        </div>
      </section>

      </details>

      {/* 底部操作区 (供直接渲染或吸底容器使用) */}
      <div className="code-recording-drawer-footer">
        <div className="code-drawer-footer-summary">
          <span className="code-text-muted">已选 </span>
          <strong className="code-text-primary code-font-mono">{targetProcessIds.length}</strong>
          <span className="code-text-muted"> 个业务进程</span>
          {currentAgent && (
            <span className="code-text-secondary code-text-sm code-ml-xs">
              · 宿主: <strong>{currentAgent.name}</strong>
            </span>
          )}
        </div>
        <div className="code-drawer-footer-actions">
          <button
            type="button"
            className="code-btn code-btn--secondary"
            onClick={onClose}
            disabled={submitting}
          >
            取消
          </button>
          <button
            type="button"
            className="code-btn code-btn--primary"
            onClick={() => void handleStart()}
            disabled={!canSubmit}
            data-testid="btn-confirm-start-recording"
          >
            {submitting ? '启动中...' : '立即启动录制'}
          </button>
        </div>
      </div>
    </div>
  );
};

const RecordingStartWithRouter: React.FC<RecordingStartContentProps> = (props) => {
  const [searchParams] = useSearchParams();
  const navigate = useModuleNavigate();
  return (
    <RecordingStartInner
      {...props}
      navigate={navigate}
      urlAgentId={searchParams.get('agent_id')}
      urlSessionNo={searchParams.get('session_no')}
    />
  );
};

export const RecordingStartContent: React.FC<RecordingStartContentProps> = (props) => {
  const inRouter = useInRouterContext();
  if (inRouter) {
    return <RecordingStartWithRouter {...props} />;
  }
  return <RecordingStartInner {...props} />;
};

export const RecordingStartDrawer: React.FC<RecordingStartDrawerProps> = ({
  open,
  onClose,
  onSuccess,
  allProcesses,
  allAgents,
  isAdmin,
}) => {
  return (
    <Drawer
      open={open}
      onClose={onClose}
      width={680}
      title="发起多进程协同录制"
      subtitle="录制期间将独占所选节点。结束后可分析调用链或发起重放。"
    >
      <RecordingStartContent
        allProcesses={allProcesses}
        allAgents={allAgents}
        isAdmin={isAdmin}
        onClose={onClose}
        onSuccess={onSuccess}
      />
    </Drawer>
  );
};

export default RecordingStartDrawer;

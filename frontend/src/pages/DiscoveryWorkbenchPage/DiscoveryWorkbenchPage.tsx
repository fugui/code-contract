import React, { useCallback, useEffect, useRef, useState } from 'react';
import { useSearchParams } from 'react-router-dom';
import { Modal } from '@code/common';
import { ModuleLink } from '../../components/ModuleLink';
import * as agentApi from '../../api/agent';
import * as archApi from '../../api/arch';
import * as discoveryApi from '../../api/discovery';
import { ApiRequestError } from '../../api/client';
import { useProductContext } from '../../context/ProductContext';
import { useToast } from '../../utils/toast';
import type {
  Agent,
  ArchProcessGroup,
  DiscoveryLiveRespDTO,
  DiscoveryProcessGroupDTO,
  DiscoverySnapshotDiffDTO,
  DiscoverySnapshotSummaryDTO,
  EnrollItemInput,
  EnrollValidationErrorPayload,
  ProcessModuleRecommendationDTO,
  QuickRecordResultDTO,
  SimulationPlanResultDTO,
} from '../../types';
import { DiscoveryTopBar } from './DiscoveryTopBar';
import { DiscoveryProcessTreeTable } from './DiscoveryProcessTreeTable';
import { DiscoveryLiveDepGraph } from './DiscoveryLiveDepGraph';
import { DiscoverySnapshotDiffDrawer } from './DiscoverySnapshotDiffDrawer';
import { DiscoveryBatchActionBar } from './DiscoveryBatchActionBar';
import { EnrollProcessModal } from './EnrollProcessModal';
import { IdentityDisambiguationModal } from './IdentityDisambiguationModal';
import './DiscoveryWorkbench.css';

export interface DiscoveryWorkbenchPageProps {
  initialAgents?: Agent[];
  initialLiveData?: DiscoveryLiveRespDTO | null;
  initialSnapshots?: DiscoverySnapshotSummaryDTO[];
  initialDiffResult?: DiscoverySnapshotDiffDTO | null;
  initialDrawerOpen?: boolean;
  initialViewMode?: 'tree' | 'graph';
  initialScopeTab?: 'local' | 'ldc';
  initialSearch?: string;
  initialSelectedKeys?: string[];
  initialEnrollModalOpen?: boolean;
  initialDisambiguation?: EnrollValidationErrorPayload | null;
}

function defaultDiscoveryAgent(agents: Agent[]) {
  const online = agents.filter(agent => agent.status === 'ONLINE');
  if (online.length === 1) return String(online[0].id);
  return agents.length === 1 ? String(agents[0].id) : '';
}

export const DiscoveryWorkbenchPage: React.FC<DiscoveryWorkbenchPageProps> = ({
  initialAgents,
  initialLiveData = null,
  initialSnapshots,
  initialDiffResult = null,
  initialDrawerOpen = false,
  initialViewMode,
  initialScopeTab,
  initialSearch,
  initialSelectedKeys,
  initialEnrollModalOpen = false,
  initialDisambiguation = null,
}) => {
  const toast = useToast();
  const { activeProductId } = useProductContext();
  const [searchParams, setSearchParams] = useSearchParams();

  const [agents, setAgents] = useState<Agent[]>(initialAgents ?? []);
  const [loadingAgents, setLoadingAgents] = useState<boolean>(initialAgents === undefined);
  const [selectedAgentId, setSelectedAgentId] = useState<string>(() => {
    const qAgent = searchParams.get('agent_id');
    if (qAgent) return qAgent;
    if (initialLiveData?.agent_id) return String(initialLiveData.agent_id);
    return defaultDiscoveryAgent(initialAgents ?? []);
  });
  const [selectedCsgAddr, setSelectedCsgAddr] = useState<string>(
    () => searchParams.get('csg_addr') ?? initialLiveData?.csg_addr ?? ''
  );
  const [viewMode, setViewMode] = useState<'tree' | 'graph'>(() => {
    if (initialViewMode) return initialViewMode;
    return searchParams.get('mode') === 'graph' ? 'graph' : 'tree';
  });
  const [scopeTab, setScopeTab] = useState<'local' | 'ldc'>(() => {
    if (initialScopeTab) return initialScopeTab;
    return searchParams.get('scope_tab') === 'ldc' ? 'ldc' : 'local';
  });
  const [searchQuery, setSearchQuery] = useState<string>(
    () => initialSearch ?? searchParams.get('search') ?? ''
  );

  const [discovery, setLiveData] = useState<DiscoveryLiveRespDTO | null>(initialLiveData);
  const needsEndpoint = !selectedCsgAddr && (discovery?.csg_endpoints?.length ?? 0) > 1;
  const liveData = needsEndpoint || (selectedCsgAddr && discovery?.csg_addr && selectedCsgAddr !== discovery.csg_addr) ? null : discovery;
  const requestNo = useRef(0);
  const lastRequest = useRef('');
  const [loadingLive, setLoadingLive] = useState(false);
  const [errorMsg, setErrorMsg] = useState('');
  const [quickRecording, setQuickRecording] = useState(false);
  const [quickRecordResult, setQuickRecordResult] = useState<QuickRecordResultDTO | null>(null);
  const [simPlanModalOpen, setSimPlanModalOpen] = useState(false);
  const [loadingSimPlan, setLoadingSimPlan] = useState(false);
  const [simPlanResult, setSimPlanResult] = useState<SimulationPlanResultDTO | null>(null);
  const [simPlanError, setSimPlanError] = useState('');

  const [drawerOpen, setDrawerOpen] = useState(initialDrawerOpen);
  const [snapshots, setSnapshots] = useState<DiscoverySnapshotSummaryDTO[]>(
    initialSnapshots ?? []
  );
  const [snapshotsTotal, setSnapshotsTotal] = useState<number>(
    initialSnapshots ? initialSnapshots.length : 0
  );
  const [snapPage, setSnapPage] = useState(1);
  const [snapPageSize, setSnapPageSize] = useState(15);
  const [snapshotEnvScope, setSnapshotEnvScope] = useState<'all' | 'current'>('all');
  const [loadingSnapshots, setLoadingSnapshots] = useState(false);

  const [diffLeftId, setDiffLeftId] = useState<string>(
    () => searchParams.get('diff_left') ?? ''
  );
  const [diffRightId, setDiffRightId] = useState<string>(
    () => searchParams.get('diff_right') ?? ''
  );
  const [diffLiveAgentId, setDiffLiveAgentId] = useState<string>('');
  const [diffResult, setDiffResult] = useState<DiscoverySnapshotDiffDTO | null>(
    initialDiffResult
  );
  const [loadingDiff, setLoadingDiff] = useState(false);

  const [saveModalOpen, setSaveModalOpen] = useState(false);
  const [snapshotLabel, setSnapshotLabel] = useState('');
  const [snapshotPinned, setSnapshotPinned] = useState(false);
  const [savingSnapshot, setSavingSnapshot] = useState(false);

  const [selectedKeys, setSelectedKeys] = useState<Set<string>>(
    () => new Set(initialSelectedKeys ?? [])
  );
  const [enrollModalOpen, setEnrollModalOpen] = useState(initialEnrollModalOpen);
  const [enrolling, setEnrolling] = useState(false);
  const [enrollTargetGroupId, setEnrollTargetGroupId] = useState('');
  const [processGroups, setProcessGroups] = useState<ArchProcessGroup[]>([]);
  const [enrollOverrides, setEnrollOverrides] = useState<Record<string, Partial<EnrollItemInput>>>(
    {}
  );
  const [disambiguationPayload, setDisambiguationPayload] =
    useState<EnrollValidationErrorPayload | null>(initialDisambiguation);
  const [processRecsById, setProcessRecsById] = useState<
    Record<number, ProcessModuleRecommendationDTO[]>
  >({});
  const [confirmingRecKey, setConfirmingRecKey] = useState<string | null>(null);
  const [quickRecordNoiseFilter, setQuickRecordNoiseFilter] = useState<boolean>(true);

  const loadProcessRecommendations = useCallback(async () => {
    if (typeof archApi.getBindingRecommendations !== 'function') return;
    try {
      const res = await archApi.getBindingRecommendations();
      const map: Record<number, ProcessModuleRecommendationDTO[]> = {};
      for (const rec of res.process_module_recs || []) {
        if (!map[rec.arch_process_id]) map[rec.arch_process_id] = [];
        map[rec.arch_process_id].push(rec);
      }
      setProcessRecsById(map);
    } catch {
      setProcessRecsById({});
    }
  }, []);

  const handleConfirmProcessRec = useCallback(
    async (rec: ProcessModuleRecommendationDTO) => {
      setConfirmingRecKey(rec.rec_key);
      try {
        await archApi.confirmBindingRecommendations([
          {
            kind: 'PROCESS_MODULE',
            module_element_id: rec.module_element_id,
            arch_process_id: rec.arch_process_id,
            binding_source: rec.binding_source,
            confidence: rec.confidence,
            artifact_hint: rec.artifact_hint,
          },
        ]);
        toast.success(`已确认绑定 [${rec.arch_process_name}] ⇄ [${rec.module_name}]`);
        await loadProcessRecommendations();
      } catch (err) {
        toast.error(err instanceof Error ? err.message : '确认绑定失败');
      } finally {
        setConfirmingRecKey(null);
      }
    },
    [loadProcessRecommendations, toast]
  );

  useEffect(() => {
    void loadProcessRecommendations();
  }, [loadProcessRecommendations, activeProductId, liveData]);

  useEffect(() => {
    if (!enrollModalOpen) return;
    let active = true;
    void (async () => {
      try {
        const res = await archApi.listArchProcessGroups();
        if (active) {
          setProcessGroups(res.items ?? []);
        }
      } catch {
        // 加载失败时静默降级为默认暂存组，不阻塞纳管流程
      }
    })();
    return () => {
      active = false;
    };
  }, [enrollModalOpen]);

  const syncQuery = useCallback(
    (patch: Record<string, string | null>) => {
      setSearchParams(
        (prev) => {
          const next = new URLSearchParams(prev);
          Object.entries(patch).forEach(([k, v]) => {
            if (v === null || v === '') {
              next.delete(k);
            } else {
              next.set(k, v);
            }
          });
          return next;
        },
        { replace: true }
      );
    },
    [setSearchParams]
  );

  useEffect(() => {
    if (initialAgents !== undefined) return;
    let active = true;
    setLoadingAgents(true);
    void (async () => {
      try {
        const res = await agentApi.listAgents({ page: 1, page_size: 100 });
        if (!active) return;
        const list = res.items ?? [];
        setAgents(list);
        if (!list.some(a => String(a.id) === selectedAgentId)) {
          setSelectedAgentId(defaultDiscoveryAgent(list));
          if (selectedAgentId) {
            setSelectedCsgAddr('');
            setLiveData(null);
          }
        }
      } catch (err) {
        if (active) {
          setErrorMsg(err instanceof Error ? err.message : '加载 Agent 列表失败');
        }
      } finally {
        if (active) {
          setLoadingAgents(false);
        }
      }
    })();
    return () => {
      active = false;
    };
  }, [initialAgents, selectedAgentId, activeProductId]);

  const loadLive = useCallback(
    async (agentId: string, csgAddr: string, refresh: boolean) => {
      if (!agentId) return;
      const seq = ++requestNo.current;
      lastRequest.current = JSON.stringify([agentId, csgAddr]);
      setLoadingLive(true);
      setErrorMsg('');
      try {
        const resp = await discoveryApi.getLiveDiscovery({
          agent_id: agentId,
          csg_addr: csgAddr || undefined,
          refresh,
        });
        if (seq !== requestNo.current) return;
        setLiveData(resp);
        if (resp.csg_addr && !csgAddr && (resp.csg_endpoints?.length ?? 0) <= 1) {
          lastRequest.current = JSON.stringify([agentId, resp.csg_addr]);
          setSelectedCsgAddr(resp.csg_addr);
        }
      } catch (err) {
        if (seq !== requestNo.current) return;
        setErrorMsg(err instanceof Error ? err.message : '加载现网发现实况失败');
      } finally {
        if (seq === requestNo.current) setLoadingLive(false);
      }
    },
    []
  );

  const forceRefreshParam = searchParams.get('refresh') === '1';
  useEffect(() => {
    if (initialLiveData !== null || !selectedAgentId || !agents.some(a => String(a.id) === selectedAgentId)) return;
    if (!forceRefreshParam && lastRequest.current === JSON.stringify([selectedAgentId, selectedCsgAddr])) return;
    void loadLive(selectedAgentId, selectedCsgAddr, forceRefreshParam);
    if (forceRefreshParam) {
      syncQuery({ refresh: null });
    }
  }, [initialLiveData, agents, selectedAgentId, selectedCsgAddr, forceRefreshParam, loadLive, syncQuery]);

  const loadSnapshots = useCallback(
    async (agentId: string, page: number, pageSize: number) => {
      if (!agentId) return;
      setLoadingSnapshots(true);
      try {
        const res = await discoveryApi.listDiscoverySnapshots({
          agent_id: agentId,
          csg_addr: snapshotEnvScope === 'current' ? selectedCsgAddr || undefined : undefined,
          page,
          page_size: pageSize,
        });
        setSnapshots(res.items ?? []);
        setSnapshotsTotal(res.total ?? 0);
      } catch (err) {
        toast.error(err instanceof Error ? err.message : '加载快照列表失败');
      } finally {
        setLoadingSnapshots(false);
      }
    },
    [snapshotEnvScope, selectedCsgAddr, toast]
  );

  useEffect(() => {
    if (!drawerOpen || !selectedAgentId || initialSnapshots !== undefined) return;
    void loadSnapshots(selectedAgentId, snapPage, snapPageSize);
  }, [drawerOpen, selectedAgentId, snapPage, snapPageSize, initialSnapshots, loadSnapshots]);

  const handleSaveSnapshot = async () => {
    if (!selectedAgentId) return;
    setSavingSnapshot(true);
    try {
      await discoveryApi.createDiscoverySnapshot({
        agent_id: selectedAgentId,
        csg_addr: selectedCsgAddr || liveData?.csg_addr || undefined,
        label: snapshotLabel.trim() || undefined,
        is_pinned: snapshotPinned,
      });
      toast.success('现网快照已保存');
      setSaveModalOpen(false);
      setSnapshotLabel('');
      setSnapshotPinned(false);
      if (drawerOpen) {
        void loadSnapshots(selectedAgentId, 1, snapPageSize);
      }
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '保存快照失败');
    } finally {
      setSavingSnapshot(false);
    }
  };

  const handleRunDiff = async () => {
    if (!diffLeftId || (!diffRightId && !diffLiveAgentId)) return;
    setLoadingDiff(true);
    try {
      const res = await discoveryApi.diffDiscoverySnapshots({
        left_snapshot_id: diffLeftId,
        right_snapshot_id: diffRightId || undefined,
        live_agent_id: diffLiveAgentId || undefined,
        csg_addr: selectedCsgAddr || undefined,
      });
      setDiffResult(res);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '快照对比失败');
    } finally {
      setLoadingDiff(false);
    }
  };

  const selectedAgent = agents.find((a) => String(a.id) === String(selectedAgentId)) ?? null;
  const summary = liveData?.summary;
  const selectedProcesses = (liveData?.processes ?? []).filter((p) =>
    selectedKeys.has(p.process_key)
  );

  const submitEnroll = useCallback(
    async (nextOverrides?: Record<string, Partial<EnrollItemInput>>) => {
      if (!selectedAgentId || selectedKeys.size === 0) return;
      const overridesMap = nextOverrides ?? enrollOverrides;
      setEnrolling(true);
      try {
        const items: EnrollItemInput[] = Array.from(selectedKeys).map((pk) => ({
          process_key: pk,
          ...(overridesMap[pk] ?? {}),
        }));
        const res = await discoveryApi.enrollDiscoveryProcesses({
          agent_id: selectedAgentId,
          csg_addr: selectedCsgAddr || undefined,
          target_group_id: enrollTargetGroupId || undefined,
          items,
        });
        toast.success(
          `成功零侵扰纳管 ${res.enrolled.length} 个进程（放置 ${res.placements_count}，订阅 ${res.dependencies_count}）`
        );
        setEnrollModalOpen(false);
        setEnrollTargetGroupId('');
        setDisambiguationPayload(null);
        setSelectedKeys(new Set());
        setEnrollOverrides({});
        const refreshed = await discoveryApi.getLiveDiscovery({
          agent_id: selectedAgentId,
          csg_addr: selectedCsgAddr || undefined,
        });
        setLiveData(refreshed);
      } catch (err) {
        if (err instanceof ApiRequestError && err.status === 422 && err.data && typeof err.data === 'object') {
          const payload = err.data as EnrollValidationErrorPayload;
          if (
            payload.code === 'IDENTITY_AMBIGUOUS' ||
            payload.code === 'LOW_CONFIDENCE_CONFIRM_REQUIRED'
          ) {
            setEnrollModalOpen(false);
            setDisambiguationPayload(payload);
            return;
          }
        }
        toast.error(err instanceof Error ? err.message : '物理纳管提交失败');
      } finally {
        setEnrolling(false);
      }
    },
    [selectedAgentId, selectedCsgAddr, enrollTargetGroupId, selectedKeys, enrollOverrides, toast]
  );

  const handleQuickRecord = useCallback(async () => {
    if (!selectedAgentId || selectedKeys.size === 0 || quickRecording) return;
    setQuickRecording(true);
    setQuickRecordResult(null);
    const reqId = `qr-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`;
    try {
      const res = await discoveryApi.quickRecordDiscovery({
        agent_id: selectedAgentId,
        csg_addr: selectedCsgAddr || undefined,
        process_keys: Array.from(selectedKeys),
        request_id: reqId,
        noise_filter_enabled: quickRecordNoiseFilter,
      });
      setQuickRecordResult(res);
      toast.success(`已启动一键直录会话 #${res.session.id}`);
      try {
        const refreshed = await discoveryApi.getLiveDiscovery({
          agent_id: selectedAgentId,
          csg_addr: selectedCsgAddr || undefined,
        });
        setLiveData(refreshed);
      } catch {
        // 保持当前实况视图，避免刷新波动覆盖直录结果横幅
      }
    } catch (err) {
      if (err instanceof ApiRequestError && err.status === 422 && err.data && typeof err.data === 'object') {
        const payload = err.data as EnrollValidationErrorPayload;
        if (
          payload.code === 'IDENTITY_AMBIGUOUS' ||
          payload.code === 'LOW_CONFIDENCE_CONFIRM_REQUIRED'
        ) {
          setDisambiguationPayload(payload);
          return;
        }
      }
      toast.error(err instanceof Error ? err.message : '一键直录启动失败');
    } finally {
      setQuickRecording(false);
    }
  }, [selectedAgentId, selectedCsgAddr, selectedKeys, quickRecording, quickRecordNoiseFilter, toast]);

  const handleOpenSimulationPlan = useCallback(
    async (group: DiscoveryProcessGroupDTO) => {
      if (!selectedAgentId) return;
      setSimPlanModalOpen(true);
      setLoadingSimPlan(true);
      setSimPlanResult(null);
      setSimPlanError('');
      try {
        const plan = await discoveryApi.buildDiscoverySimulationPlan({
          agent_id: selectedAgentId,
          arch_process_id: group.arch_process_id || undefined,
          process_key: group.process_key,
          csg_addr: selectedCsgAddr || undefined,
        });
        setSimPlanResult(plan);
      } catch (err) {
        setSimPlanError(err instanceof Error ? err.message : '仿真策略推导失败');
      } finally {
        setLoadingSimPlan(false);
      }
    },
    [selectedAgentId, selectedCsgAddr]
  );

  return (
    <div className="discovery-workbench-page" data-testid="discovery-workbench-page">
      <DiscoveryTopBar
        agents={agents}
        selectedAgentId={selectedAgentId}
        onSelectAgent={(nextId) => {
          requestNo.current++;
          setSelectedAgentId(nextId);
          setSelectedCsgAddr('');
          setLiveData(null);
          setSelectedKeys(new Set());
          setEnrollOverrides({});
          syncQuery({ agent_id: nextId, csg_addr: null });
        }}
        selectedCsgAddr={selectedCsgAddr}
        onSelectCsgAddr={(addr) => {
          requestNo.current++;
          setSelectedCsgAddr(addr);
          setSelectedKeys(new Set());
          setEnrollOverrides({});
          syncQuery({ csg_addr: addr });
        }}
        liveData={discovery}
        loading={loadingLive}
        errorMsg={errorMsg}
        viewMode={viewMode}
        onChangeViewMode={(mode) => {
          setViewMode(mode);
          syncQuery({ mode });
        }}
        onRefresh={() => void loadLive(selectedAgentId, selectedCsgAddr, true)}
        onOpenSaveSnapshot={() => setSaveModalOpen(true)}
        onOpenSnapshotDrawer={() => setDrawerOpen(true)}
      />

      {summary && (
        <div className="discovery-summary-strip" data-testid="discovery-summary-strip">
          <div className="discovery-stat-card">
            <span className="discovery-stat-label">本机进程</span>
            <span className="discovery-stat-value">{summary.process_count}</span>
          </div>
          <div className="discovery-stat-card">
            <span className="discovery-stat-label">纯客户端进程</span>
            <span className="discovery-stat-value">{summary.client_only_count}</span>
          </div>
          <div className="discovery-stat-card">
            <span className="discovery-stat-label">现网服务数</span>
            <span className="discovery-stat-value">{summary.total_services}</span>
          </div>
          <div className="discovery-stat-card">
            <span className="discovery-stat-label">订阅下游数</span>
            <span className="discovery-stat-value">{summary.total_subscriptions}</span>
          </div>
          <div className="discovery-stat-card">
            <span className="discovery-stat-label">跨板 LDC 节点</span>
            <span className="discovery-stat-value">{summary.remote_ldc_count}</span>
          </div>
        </div>
      )}

      {!loadingAgents && agents.length === 0 ? (
        <div className="discovery-empty-onboarding" data-testid="discovery-empty-onboarding">
          <div className="discovery-onboarding-header">
            <h3>尚未接入现网环境 Agent</h3>
            <p>
              推荐先部署或注册一台测试环境 Agent 以自动发现运行态进程与 CSG 服务；若团队先推进静态契约梳理，也可先查看已入库的服务。
            </p>
          </div>
          <div className="discovery-onboarding-grid">
            <div className="discovery-onboarding-card">
              <h4>① 接入现网节点（Discovery-First 推荐）</h4>
              <p>注册测试环境 Agent 并探测运行中进程、CSG 端点与实际上下游依赖边，一键观测纳管。</p>
              <ModuleLink to="/agents" className="code-btn code-btn--primary code-btn--sm">
                去「Agent 与进程」接入现网节点
              </ModuleLink>
            </div>
            <div className="discovery-onboarding-card">
              <h4>② 静态契约先行（无 Agent 兜底路径）</h4>
              <p>先核对已入库的接口定义与模块归属。共享环境接入并纳管后，再处理在线服务认领。</p>
              <ModuleLink to="/proto-catalog" className="code-btn code-btn--secondary code-btn--sm">
                前往「服务对齐与认领」
              </ModuleLink>
            </div>
          </div>
        </div>
      ) : needsEndpoint ? (
        <p>检测到多个 CSG 端点，请先选择要观测的运行环境。</p>
      ) : viewMode === 'tree' ? (
        <>
          {scopeTab === 'local' && (
            <DiscoveryBatchActionBar
              selectedCount={selectedKeys.size}
              enrolling={enrolling}
              quickRecording={quickRecording}
              noiseFilterEnabled={quickRecordNoiseFilter}
              onToggleNoiseFilter={setQuickRecordNoiseFilter}
              onClearSelection={() => setSelectedKeys(new Set())}
              onOpenEnrollModal={() => setEnrollModalOpen(true)}
              onQuickRecord={() => void handleQuickRecord()}
            />
          )}
          {quickRecordResult && (
            <div
              className="discovery-quick-record-banner"
              data-testid="discovery-quick-record-banner"
            >
              <div className="discovery-quick-record-banner__main">
                <strong>
                  直录会话 #{quickRecordResult.session.id} ({quickRecordResult.session.name}) 已就绪
                </strong>
                <span className="discovery-mono">
                  驱动: {(quickRecordResult.target_drivers || []).join(', ') || 'builtin-tcp'} ·
                  自动纳管 {quickRecordResult.enrolled_count} 个进程
                </span>
                <ModuleLink
                  to={`/record?session_id=${quickRecordResult.session.id}`}
                  className="code-btn code-btn--primary code-btn--xs"
                  data-testid="discovery-quick-record-goto-session"
                >
                  查看本次录制
                </ModuleLink>
              </div>
              {quickRecordResult.coverage_warnings &&
                quickRecordResult.coverage_warnings.length > 0 && (
                  <ul className="discovery-quick-record-warnings">
                    {quickRecordResult.coverage_warnings.map((w, idx) => (
                      <li
                        key={`${w.code}-${w.process_id}-${idx}`}
                        data-testid={
                          w.code === 'NEED_RECONNECT'
                            ? 'discovery-need-reconnect-warning'
                            : `discovery-coverage-warning-${w.code}`
                        }
                        className={
                          w.code === 'NEED_RECONNECT'
                            ? 'discovery-warning-item discovery-warning-item--danger'
                            : 'discovery-warning-item'
                        }
                      >
                        <strong>[{w.code}]</strong> {w.process_name}: {w.message}
                      </li>
                    ))}
                  </ul>
                )}
            </div>
          )}
          <DiscoveryProcessTreeTable
            localProcesses={liveData?.processes ?? []}
            remoteLdcProcesses={liveData?.remote_ldc_processes ?? []}
            scopeTab={scopeTab}
            onChangeScopeTab={(tab) => {
              setScopeTab(tab);
              syncQuery({ scope_tab: tab });
            }}
            searchQuery={searchQuery}
            onChangeSearchQuery={(q) => {
              setSearchQuery(q);
              syncQuery({ search: q || null });
            }}
            selectedKeys={selectedKeys}
            onToggleSelectKey={(pk) => {
              setSelectedKeys((prev) => {
                const next = new Set(prev);
                if (next.has(pk)) next.delete(pk);
                else next.add(pk);
                return next;
              });
            }}
            onToggleSelectAll={(keys, checked) => {
              setSelectedKeys((prev) => {
                const next = new Set(prev);
                for (const k of keys) {
                  if (checked) next.add(k);
                  else next.delete(k);
                }
                return next;
              });
            }}
            onOpenSimulationPlan={(grp) => void handleOpenSimulationPlan(grp)}
            recommendationsByProcessId={processRecsById}
            onConfirmRecommendation={handleConfirmProcessRec}
            confirmingRecKey={confirmingRecKey}
            agentId={liveData?.agent_id ?? selectedAgentId}
            agentScope={liveData?.agent_scope ?? selectedAgent?.scope}
          />
        </>
      ) : (
        <DiscoveryLiveDepGraph
          localProcesses={liveData?.processes ?? []}
          remoteLdcProcesses={liveData?.remote_ldc_processes ?? []}
        />
      )}

      <DiscoverySnapshotDiffDrawer
        open={drawerOpen}
        onClose={() => setDrawerOpen(false)}
        agent={selectedAgent}
        allAgents={agents}
        snapshots={snapshots}
        snapshotsTotal={snapshotsTotal}
        page={snapPage}
        pageSize={snapPageSize}
        selectedCsgAddr={selectedCsgAddr}
        snapshotEnvScope={snapshotEnvScope}
        onChangeSnapshotEnvScope={(nextScope) => {
          setSnapshotEnvScope(nextScope);
          setSnapPage(1);
        }}
        onPageChange={(p) => setSnapPage(p)}
        onPageSizeChange={(ps) => {
          setSnapPageSize(ps);
          setSnapPage(1);
        }}
        loadingSnapshots={loadingSnapshots}
        diffResult={diffResult}
        loadingDiff={loadingDiff}
        diffLeftId={diffLeftId}
        diffRightId={diffRightId}
        diffLiveAgentId={diffLiveAgentId}
        onChangeDiffTargets={(next) => {
          if (next.leftId !== undefined) {
            setDiffLeftId(next.leftId);
            syncQuery({ diff_left: next.leftId || null });
          }
          if (next.rightId !== undefined) {
            setDiffRightId(next.rightId);
            syncQuery({ diff_right: next.rightId || null });
          }
          if (next.liveAgentId !== undefined) {
            setDiffLiveAgentId(next.liveAgentId);
          }
        }}
        onRunDiff={() => void handleRunDiff()}
        onUpdateSnapshot={async (id, data) => {
          await discoveryApi.updateDiscoverySnapshot(id, data);
          toast.success('快照已更新');
          await loadSnapshots(selectedAgentId, snapPage, snapPageSize);
        }}
        onDeleteSnapshot={async (id) => {
          await discoveryApi.deleteDiscoverySnapshot(id);
          toast.success('快照已删除');
          await loadSnapshots(selectedAgentId, snapPage, snapPageSize);
        }}
      />

      <Modal
        open={saveModalOpen}
        onClose={() => setSaveModalOpen(false)}
        title="保存现网发现快照"
        width="sm"
        footer={
          <div className="code-modal-footer">
            <button
              type="button"
              className="code-btn code-btn--secondary"
              onClick={() => setSaveModalOpen(false)}
            >
              取消
            </button>
            <button
              type="button"
              className="code-btn code-btn--primary"
              disabled={savingSnapshot}
              onClick={() => void handleSaveSnapshot()}
            >
              {savingSnapshot ? '保存中...' : '确认保存'}
            </button>
          </div>
        }
      >
        <div className="code-form">
          <div className="code-form-item">
            <label className="code-form-label">快照标签 (可选):</label>
            <input
              type="text"
              className="code-input"
              value={snapshotLabel}
              onChange={(e) => setSnapshotLabel(e.target.value)}
              placeholder="例如 v2.3.0-联调基线"
            />
          </div>
          <label style={{ display: 'inline-flex', alignItems: 'center', gap: 8, fontSize: 13 }}>
            <input
              type="checkbox"
              checked={snapshotPinned}
              onChange={(e) => setSnapshotPinned(e.target.checked)}
            />
            <span>置顶为基线（免疫 50 条 FIFO 滚动清理，上限 20 条）</span>
          </label>
        </div>
      </Modal>

      <EnrollProcessModal
        open={enrollModalOpen}
        agent={selectedAgent}
        selectedProcesses={selectedProcesses}
        processGroups={processGroups}
        targetGroupId={enrollTargetGroupId}
        onTargetGroupChange={setEnrollTargetGroupId}
        submitting={enrolling}
        onClose={() => setEnrollModalOpen(false)}
        onConfirm={() => void submitEnroll()}
      />

      <IdentityDisambiguationModal
        payload={disambiguationPayload}
        processGroup={
          (liveData?.processes ?? []).find(
            (p) => p.process_key === disambiguationPayload?.process_key
          ) ?? null
        }
        submitting={enrolling}
        onClose={() => setDisambiguationPayload(null)}
        onResolveAmbiguous={(processKey, archProcessId) => {
          const nextOverrides = {
            ...enrollOverrides,
            [processKey]: {
              ...(enrollOverrides[processKey] ?? {}),
              force_arch_process_id: archProcessId,
            },
          };
          setEnrollOverrides(nextOverrides);
          void submitEnroll(nextOverrides);
        }}
        onConfirmLowConfidence={(processKey) => {
          const nextOverrides = {
            ...enrollOverrides,
            [processKey]: {
              ...(enrollOverrides[processKey] ?? {}),
              confirm_low_confidence: true,
            },
          };
          setEnrollOverrides(nextOverrides);
          void submitEnroll(nextOverrides);
        }}
      />

      <Modal
        open={simPlanModalOpen}
        onClose={() => setSimPlanModalOpen(false)}
        title="CSG 三模仿真策略预研"
        width="lg"
        footer={
          <div className="code-modal-footer">
            <button
              type="button"
              className="code-btn code-btn--secondary"
              onClick={() => setSimPlanModalOpen(false)}
            >
              关闭
            </button>
            {simPlanResult && (
              <ModuleLink
                to={`/replay?agent_id=${simPlanResult.agent_id}&arch_process_id=${simPlanResult.arch_process_id}&strategy=${encodeURIComponent(simPlanResult.recommended_strategy)}`}
                className="code-btn code-btn--primary"
                data-testid="sim-plan-goto-replay-btn"
                onClick={() => setSimPlanModalOpen(false)}
              >
                前往「重放与回归」 ({simPlanResult.recommended_strategy})
              </ModuleLink>
            )}
          </div>
        }
      >
        {loadingSimPlan ? (
          <div className="discovery-modal-notice">正在结合同环境 CSG 在线订阅推导最佳仿真策略...</div>
        ) : simPlanError ? (
          <div className="discovery-modal-notice" style={{ color: 'var(--color-danger)' }}>
            {simPlanError}
          </div>
        ) : simPlanResult ? (
          <div className="discovery-modal-body" data-testid="discovery-sim-plan-modal-body">
            <div className="discovery-modal-notice">
              <div>
                <strong>目标进程：</strong>
                <span>{simPlanResult.process_name}</span>
                {' · '}
                <strong>推荐策略：</strong>
                <span className="discovery-pill discovery-pill--primary">
                  {simPlanResult.recommended_strategy}
                </span>
              </div>
              <div className="discovery-modal-subnotice">{simPlanResult.rationale}</div>
            </div>
            {simPlanResult.downstream_statuses && simPlanResult.downstream_statuses.length > 0 && (
              <table className="discovery-subtable">
                <thead>
                  <tr>
                    <th>下游服务名</th>
                    <th>制式</th>
                    <th>在线状态</th>
                    <th>端点 / 说明</th>
                  </tr>
                </thead>
                <tbody>
                  {simPlanResult.downstream_statuses.map((ds) => (
                    <tr key={ds.service_name}>
                      <td className="discovery-mono">{ds.service_name}</td>
                      <td>{ds.transport}</td>
                      <td>{ds.is_online ? '在线' : '离线'}</td>
                      <td className="discovery-mono">{ds.resolved_endpoint || ds.note || '-'}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            )}
          </div>
        ) : null}
      </Modal>
    </div>
  );
};

export default DiscoveryWorkbenchPage;

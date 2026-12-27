import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useSearchParams } from 'react-router-dom';
import { useToast } from '../../../utils/toast';
import { useModuleUser } from '../../../context/ModuleUserContext';
import { useProductContext } from '../../../context/ProductContext';
import * as archApi from '../../../api/arch';
import * as recordingApi from '../../../api/recording';
import * as topologyApi from '../../../api/topology';
import * as agentApi from '../../../api/agent';
import type { Agent } from '../../../types';
import {
  normalizeScopeKey,
  type ExpandStateMap,
  type GraphEdge,
  type GraphNode,
  type NeighborhoodDirection,
  type PubSubTopologyEdgeDTO,
  type RollupEdgeModel,
  type SchemaImportEdgeDTO,
  type TopologyStatusFilter,
} from '../../../types/topology_graph';
import type {
  ConsistencyEdge,
  ConsistencyReportDTO,
  PacketAnatomyDrawerDTO,
  RecordingSession,
} from '../../../types/recording';
import { computeNodeRelations } from '../../../components/ArchCanvas/model/noiseReduction';
import type {
  FocusBreadcrumbItem,
  OwnerFilterOption,
  SubsystemFilterOption,
} from '../../../components/ArchCanvas/panels/ArchCanvasToolbar';
import type { NodeInspectTab } from '../../../components/ArchCanvas/panels/NodeInspectDrawer';
import type { EdgeOverridePayload } from '../../../components/ArchCanvas/panels/EdgeDetailDrawer';
import {
  buildTopoUrlParams,
  computeSearchExpandDecision,
  evaluateVisibilityGuard,
  parseTopoUrlParams,
} from './topoUrlHelpers';
import { useTopologyLayouts } from './useTopologyLayouts';
import type { ArchTopologyTabPaneProps } from '../ArchTopologyTabPane';

export function useTopologyWorkbenchState(props: ArchTopologyTabPaneProps) {
  const {
    initialView = 'LOGICAL',
    initialSessionId = null,
    initialGraphData = null,
    onViewChange,
  } = props;

  const [searchParams, setSearchParams] = useSearchParams();
  const toast = useToast();
  const { user } = useModuleUser();
  const { activeProductId } = useProductContext();
  const currentUserId = user?.id ?? 'default';
  const isAdmin = Boolean(
    user?.is_super_admin ||
      user?.is_module_admin ||
      user?.roles?.includes('admin') ||
      user?.roles?.includes('contract_admin')
  );

  const paramView = (searchParams.get('view')?.toUpperCase() as 'LOGICAL' | 'PHYSICAL') || initialView;
  const [view, setView] = useState<'LOGICAL' | 'PHYSICAL'>(paramView === 'PHYSICAL' ? 'PHYSICAL' : 'LOGICAL');
  const initialUrlState = parseTopoUrlParams(searchParams);
  const landingView = useRef<'LOGICAL' | 'PHYSICAL' | null>(
    initialUrlState.focusScope !== 'GLOBAL' || searchParams.has('topo_status') ? view : null
  );

  const [loadedGraph, setLoadedGraph] = useState({ productId: activeProductId, view, data: initialGraphData });
  const graphData = loadedGraph.productId === activeProductId && loadedGraph.view === view ? loadedGraph.data : null;
  const graphRequestId = useRef(0);
  const [loadingGraph, setLoadingGraph] = useState(false);

  const [expandState, setExpandState] = useState<ExpandStateMap>({});
  const [depthLevel, setDepthLevel] = useState<number>(0);
  const [searchKeyword, setSearchKeyword] = useState<string>('');
  const [resetKey, setResetKey] = useState<number>(0);

  const [filters, setFilters] = useState({
    focusScope: initialUrlState.focusScope,
    neighborhoodHop: initialUrlState.neighborhoodHop,
    neighborhoodDirection: initialUrlState.neighborhoodDirection as NeighborhoodDirection,
    ownerId: initialUrlState.ownerId as number | null,
    statusFilter: initialUrlState.statusFilter as TopologyStatusFilter,
    subsystemIds: initialUrlState.subsystemIds,
    onlyMyScope: initialUrlState.onlyMyScope,
    hideIsolated: initialUrlState.hideIsolated,
    foldHubEdges: initialUrlState.foldHubEdges,
    showRealization: initialUrlState.showRealization,
    contractMode: initialUrlState.contractMode as 'AGG' | 'EXPAND',
  });
  const consistencyOnly = filters.statusFilter !== 'ALL';

  const [layers, setLayers] = useState({
    showSchemaImports: false,
    schemaImportEdges: [] as SchemaImportEdgeDTO[],
    showPubSubEvents: false,
    pubSubEdges: [] as PubSubTopologyEdgeDTO[],
  });
  const [expandedHubNodeIds, setExpandedHubNodeIds] = useState<Set<string>>(new Set());

  const [softGuardCount, setSoftGuardCount] = useState<number | null>(null);
  const [pendingGuardTransition, setPendingGuardTransition] = useState<{
    estimatedCount: number;
    nextExpandState: ExpandStateMap;
    nextFocusScope: string;
    nextDepthLevel?: number;
  } | null>(null);

  const [envAgentId, setEnvAgentId] = useState<string | null>(searchParams.get('env_agent_id') || null);
  const [physicalGroupMode, setPhysicalGroupMode] = useState<'SUBSYSTEM' | 'PROCESS_GROUP'>(() =>
    (searchParams.get('topo_group_mode') || '').toUpperCase() === 'PROCESS_GROUP' ? 'PROCESS_GROUP' : 'SUBSYSTEM'
  );
  const [agents, setAgents] = useState<Agent[]>([]);
  const [sessions, setSessions] = useState<RecordingSession[]>([]);
  const [selectedSessionId, setSelectedSessionId] = useState<string | null>(
    searchParams.get('session_id') || initialSessionId || null
  );
  const [consistencyReport, setConsistencyReport] = useState<ConsistencyReportDTO | null>(null);
  const [loadingReport, setLoadingReport] = useState(false);

  const [inspect, setInspect] = useState({
    selectedNode: null as GraphNode | null,
    nodeDrawerOpen: false,
    nodeDrawerTab: 'RELATIONS' as NodeInspectTab,
    selectedEdge: null as RollupEdgeModel | null,
    edgeDrawerOpen: false,
    bookmarkDrawerOpen: false,
    pendingDrawerOpen: false,
    anatomyData: null as PacketAnatomyDrawerDTO | null,
    anatomyOpen: false,
    loadingAnatomy: false,
  });
  const [visibleRollupEdges, setVisibleRollupEdges] = useState<RollupEdgeModel[]>([]);
  const [panToNodeRequest, setPanToNodeRequest] = useState<{ nodeId: string; seq: number } | null>(null);

  const updateUrlParams = useCallback(
    (params: Record<string, string | null>, replace = false) => {
      setSearchParams(
        (prev) => {
          const next = new URLSearchParams(prev);
          if ('topo_focus' in params) next.delete('focus');
          Object.entries(params).forEach(([key, val]) => {
            if (val === null || val === undefined || val === '') next.delete(key);
            else next.set(key, val);
          });
          return next;
        },
        { replace }
      );
    },
    [setSearchParams]
  );

  const applyVisibilityChange = useCallback(
    (
      nextExpandState: ExpandStateMap,
      nextFocusScope: string = filters.focusScope,
      options?: { nextDepthLevel?: number; force?: boolean; nextHideIsolated?: boolean; replace?: boolean }
    ) => {
      const targetHideIsolated = options?.nextHideIsolated ?? filters.hideIsolated;
      if (!graphData || !graphData.nodes) {
        setExpandState(nextExpandState);
        setFilters((f) => ({ ...f, focusScope: nextFocusScope }));
        if (options?.nextDepthLevel !== undefined) setDepthLevel(options.nextDepthLevel);
        return;
      }

      const guard = evaluateVisibilityGuard(graphData.nodes, graphData.edges || [], nextExpandState, {
        focusScope: nextFocusScope,
        seedNodeId: inspect.selectedNode?.id ?? null,
        neighborhoodHop: filters.neighborhoodHop,
        neighborhoodDirection: filters.neighborhoodDirection,
        subsystemIds: filters.subsystemIds,
        onlyMyScope: filters.onlyMyScope,
        ownerId: filters.ownerId,
        statusFilter: filters.statusFilter,
        consistencyOnly,
        hideIsolated: targetHideIsolated,
        searchKeyword,
      });

      if (guard.blocked && !options?.force) {
        setPendingGuardTransition({
          estimatedCount: guard.estimatedCount,
          nextExpandState,
          nextFocusScope,
          nextDepthLevel: options?.nextDepthLevel,
        });
        return;
      }

      setPendingGuardTransition(null);
      setSoftGuardCount(guard.level === 'SOFT_WARNING' ? guard.estimatedCount : null);
      setExpandState(nextExpandState);
      setFilters((f) => ({
        ...f,
        focusScope: nextFocusScope,
        ...(options?.nextHideIsolated !== undefined ? { hideIsolated: options.nextHideIsolated } : {}),
      }));
      if (options?.nextDepthLevel !== undefined) setDepthLevel(options.nextDepthLevel);
      updateUrlParams(
        buildTopoUrlParams({ focusScope: nextFocusScope, hideIsolated: targetHideIsolated }),
        options?.replace
      );
    },
    [filters, graphData, inspect.selectedNode, consistencyOnly, searchKeyword, updateUrlParams]
  );

  const onRestoreFilterState = useCallback(
    (next: {
      neighborhoodHop: number;
      neighborhoodDirection: NeighborhoodDirection;
      ownerId: number | null;
      statusFilter: TopologyStatusFilter;
      subsystemIds: string[];
      onlyMyScope: boolean;
      hideIsolated: boolean;
      foldHubEdges: boolean;
    }) => {
      setFilters((prev) => ({ ...prev, ...next }));
    },
    []
  );

  const onClearExpandedHubs = useCallback(() => setExpandedHubNodeIds(new Set()), []);
  const onBumpResetKey = useCallback(() => setResetKey((k) => k + 1), []);

  const layouts = useTopologyLayouts({
    view,
    currentUserId,
    activeProductId,
    graphData,
    focusScope: filters.focusScope,
    expandState,
    depthLevel,
    selectedNodeId: inspect.selectedNode?.id ?? null,
    subsystemIds: filters.subsystemIds,
    onlyMyScope: filters.onlyMyScope,
    statusFilter: filters.statusFilter,
    neighborhoodHop: filters.neighborhoodHop,
    neighborhoodDirection: filters.neighborhoodDirection,
    ownerId: filters.ownerId,
    hideIsolated: filters.hideIsolated,
    foldHubEdges: filters.foldHubEdges,
    initialLayoutId: initialUrlState.layoutId,
    landingViewRef: landingView,
    onRestoreFilterState,
    applyVisibilityChange,
    updateUrlParams,
    onClearExpandedHubs,
    onBumpResetKey,
  });
  const { setActiveLayoutId, setSavedPositions } = layouts;

  useEffect(() => {
    const pv = (searchParams.get('view')?.toUpperCase() as 'LOGICAL' | 'PHYSICAL') || initialView;
    const nextView = pv === 'PHYSICAL' ? 'PHYSICAL' : 'LOGICAL';
    setView((curr) => (curr !== nextView ? nextView : curr));

    const ps = searchParams.get('session_id') || initialSessionId || null;
    setSelectedSessionId((curr) => (curr !== ps ? ps : curr));

    const pe = searchParams.get('env_agent_id') || null;
    setEnvAgentId((curr) => (curr !== pe ? pe : curr));

    const parsed = parseTopoUrlParams(searchParams);
    setFilters((curr) => {
      if (
        curr.focusScope === parsed.focusScope &&
        curr.neighborhoodHop === parsed.neighborhoodHop &&
        curr.neighborhoodDirection === parsed.neighborhoodDirection &&
        curr.ownerId === parsed.ownerId &&
        curr.statusFilter === parsed.statusFilter &&
        curr.subsystemIds.join(',') === parsed.subsystemIds.join(',') &&
        curr.onlyMyScope === parsed.onlyMyScope &&
        curr.hideIsolated === parsed.hideIsolated &&
        curr.foldHubEdges === parsed.foldHubEdges &&
        curr.showRealization === parsed.showRealization &&
        curr.contractMode === parsed.contractMode
      ) {
        return curr;
      }
      return {
        focusScope: parsed.focusScope,
        neighborhoodHop: parsed.neighborhoodHop,
        neighborhoodDirection: parsed.neighborhoodDirection,
        ownerId: parsed.ownerId,
        statusFilter: parsed.statusFilter,
        subsystemIds: parsed.subsystemIds,
        onlyMyScope: parsed.onlyMyScope,
        hideIsolated: parsed.hideIsolated,
        foldHubEdges: parsed.foldHubEdges,
        showRealization: parsed.showRealization,
        contractMode: parsed.contractMode,
      };
    });
    setActiveLayoutId((curr) => (curr !== parsed.layoutId ? parsed.layoutId : curr));
  }, [searchParams, initialView, initialSessionId, setActiveLayoutId]);

  const searchDecision = useMemo(
    () => computeSearchExpandDecision(graphData?.nodes ?? [], searchKeyword),
    [graphData, searchKeyword]
  );

  const searchCandidates = useMemo(() => {
    if (!graphData?.nodes || !searchKeyword.trim()) return [];
    const matched = searchDecision.matchedNodeIds;
    return graphData.nodes.filter((n) => matched.has(n.id)).slice(0, 20);
  }, [graphData, searchKeyword, searchDecision.matchedNodeIds]);

  const loadGraph = useCallback(
    async (
      targetView: 'LOGICAL' | 'PHYSICAL',
      targetEnvAgentId?: string | null,
      targetGroupMode?: 'SUBSYSTEM' | 'PROCESS_GROUP'
    ) => {
      const requestId = ++graphRequestId.current;
      setLoadingGraph(true);
      try {
        const res = await archApi.getTopologyGraph(
          targetView,
          targetEnvAgentId,
          targetView === 'PHYSICAL' ? targetGroupMode : undefined
        );
        if (requestId !== graphRequestId.current) return;
        setLoadedGraph({ productId: activeProductId, view: targetView, data: res });
        if (targetView === 'PHYSICAL' && res?.default_collapsed) {
          setExpandState({});
          setDepthLevel(0);
        }
      } catch (err) {
        if (requestId !== graphRequestId.current) return;
        toast.error(err instanceof Error ? err.message : '加载全系统架构拓扑图失败');
      } finally {
        if (requestId === graphRequestId.current) setLoadingGraph(false);
      }
    },
    [activeProductId, toast]
  );

  useEffect(() => {
    void loadGraph(
      view,
      view === 'PHYSICAL' ? envAgentId : null,
      view === 'PHYSICAL' ? physicalGroupMode : undefined
    );
  }, [view, envAgentId, physicalGroupMode, loadGraph]);

  useEffect(() => {
    let mounted = true;
    void agentApi
      .listAgents({ page: 1, page_size: 100 })
      .then((res) => {
        if (mounted) setAgents(res.items ?? []);
      })
      .catch(() => {});
    void recordingApi
      .listRecordingSessions({ page: 1, page_size: 100 })
      .then((res) => {
        if (mounted) setSessions(res.items ?? []);
      })
      .catch(() => {});
    return () => {
      mounted = false;
    };
  }, [activeProductId]);

  useEffect(() => {
    if (!selectedSessionId) {
      setConsistencyReport(null);
      return;
    }
    let mounted = true;
    setLoadingReport(true);
    void recordingApi
      .getConsistencyReport(selectedSessionId)
      .then((res) => {
        if (mounted) setConsistencyReport(res);
      })
      .catch((err) => {
        if (mounted) toast.error(err instanceof Error ? err.message : '加载一致性比对报告失败');
      })
      .finally(() => {
        if (mounted) setLoadingReport(false);
      });
    return () => {
      mounted = false;
    };
  }, [selectedSessionId, toast]);

  useEffect(() => {
    if (view === 'LOGICAL' && layers.showSchemaImports) {
      void topologyApi
        .getTopologySchemaImports()
        .then((res) => setLayers((l) => ({ ...l, schemaImportEdges: res.edges || [] })))
        .catch((err) => toast.error(err instanceof Error ? err.message : '加载跨模块 Proto 引用图层失败'));
    } else if (!layers.showSchemaImports) {
      setLayers((l) => (l.schemaImportEdges.length > 0 ? { ...l, schemaImportEdges: [] } : l));
    }
  }, [view, layers.showSchemaImports, activeProductId, toast]);

  useEffect(() => {
    if (!layers.showPubSubEvents || typeof topologyApi.getTopologyPubSubEvents !== 'function') {
      setLayers((l) => (l.pubSubEdges.length > 0 ? { ...l, pubSubEdges: [] } : l));
      return;
    }
    let active = true;
    void topologyApi
      .getTopologyPubSubEvents()
      .then((res) => {
        if (active) setLayers((l) => ({ ...l, pubSubEdges: res?.edges || [] }));
      })
      .catch(() => {
        if (active) setLayers((l) => ({ ...l, pubSubEdges: [] }));
      });
    return () => {
      active = false;
    };
  }, [layers.showPubSubEvents, activeProductId]);

  const combinedEdges = useMemo<GraphEdge[]>(() => {
    const base = graphData?.edges ?? [];
    const nodeIds = new Set((graphData?.nodes ?? []).map((n) => n.id));
    const extra: GraphEdge[] = [];

    if (view === 'LOGICAL' && layers.showSchemaImports && layers.schemaImportEdges.length > 0) {
      for (const se of layers.schemaImportEdges) {
        const sourceNodeId = `mod_${se.source_module_id}`;
        const targetNodeId = `mod_${se.target_module_id}`;
        if (!nodeIds.has(sourceNodeId) || !nodeIds.has(targetNodeId)) continue;
        extra.push({
          id: `schema_import_${se.source_module_id}_${se.target_module_id}`,
          kind: 'SCHEMA_IMPORT',
          source_node_id: sourceNodeId,
          target_node_id: targetNodeId,
          src_module_id: se.source_module_id,
          dst_module_id: se.target_module_id,
          services: se.import_paths.map((p) => ({
            service_name: p,
            description: `Proto 模型引用 (${se.file_count} 文件)`,
          })),
        });
      }
    }

    if (layers.showPubSubEvents && layers.pubSubEdges.length > 0) {
      for (const pe of layers.pubSubEdges) {
        const desc = `${pe.payload_schema || 'Event'} (${pe.correlation_field}) · 已捕获 ${pe.observed_event_count} 条`;
        if (view === 'PHYSICAL') {
          if (!pe.publisher_process_id || !pe.subscriber_process_id) continue;
          const sourceNodeId = `proc_${pe.publisher_process_id}`;
          const targetNodeId = `proc_${pe.subscriber_process_id}`;
          if (!nodeIds.has(sourceNodeId) || !nodeIds.has(targetNodeId)) continue;
          extra.push({
            id: `pubsub_event_proc_${pe.binding_id}_${pe.publisher_process_id}_${pe.subscriber_process_id}`,
            kind: 'PUBSUB_EVENT',
            source_node_id: sourceNodeId,
            target_node_id: targetNodeId,
            src_process_id: pe.publisher_process_id,
            dst_process_id: pe.subscriber_process_id,
            services: [{ service_name: pe.topic, description: desc }],
          });
        } else {
          for (const pm of pe.publisher_module_ids || []) {
            for (const sm of pe.subscriber_module_ids || []) {
              if (pm === sm) continue;
              const sourceNodeId = `mod_${pm}`;
              const targetNodeId = `mod_${sm}`;
              if (!nodeIds.has(sourceNodeId) || !nodeIds.has(targetNodeId)) continue;
              extra.push({
                id: `pubsub_event_mod_${pe.binding_id}_${pm}_${sm}`,
                kind: 'PUBSUB_EVENT',
                source_node_id: sourceNodeId,
                target_node_id: targetNodeId,
                src_module_id: pm,
                dst_module_id: sm,
                services: [{ service_name: pe.topic, description: desc }],
              });
            }
          }
        }
      }
    }

    return extra.length > 0 ? [...base, ...extra] : base;
  }, [graphData?.edges, graphData?.nodes, view, layers]);

  const handleViewChange = useCallback(
    (nextView: 'LOGICAL' | 'PHYSICAL') => {
      setView(nextView);
      setFilters((f) => ({ ...f, focusScope: 'GLOBAL' }));
      setExpandState({});
      setDepthLevel(0);
      setSavedPositions(null);
      updateUrlParams({ view: nextView, topo_focus: null, topo_layout_id: null });
      if (onViewChange) onViewChange(nextView);
    },
    [onViewChange, updateUrlParams, setSavedPositions]
  );

  const handleSelectEnvAgentId = useCallback(
    (agentId: string | null) => {
      setEnvAgentId(agentId);
      updateUrlParams({ env_agent_id: agentId });
    },
    [updateUrlParams]
  );

  const handlePhysicalGroupModeChange = useCallback(
    (mode: 'SUBSYSTEM' | 'PROCESS_GROUP') => {
      setPhysicalGroupMode(mode);
      setFilters((f) => ({ ...f, focusScope: 'GLOBAL' }));
      setExpandState({});
      updateUrlParams({ topo_group_mode: mode === 'PROCESS_GROUP' ? 'PROCESS_GROUP' : null, topo_focus: null });
    },
    [updateUrlParams]
  );

  const handleSelectSession = useCallback(
    (sessionId: string | null) => {
      setSelectedSessionId(sessionId);
      updateUrlParams({ session_id: sessionId });
    },
    [updateUrlParams]
  );

  const handleToggleExpand = useCallback(
    (nodeId: string) => {
      applyVisibilityChange({ ...expandState, [nodeId]: !expandState[nodeId] }, filters.focusScope);
    },
    [expandState, filters.focusScope, applyVisibilityChange]
  );

  const handleFocusScopeChange = useCallback(
    (targetScope: string) => {
      if (!graphData) {
        setFilters((f) => ({ ...f, focusScope: targetScope }));
        return;
      }
      const nextExpand: ExpandStateMap = { ...expandState };
      if (targetScope && targetScope !== 'GLOBAL') {
        const targetNode = graphData.nodes.find((n) => n.id === targetScope);
        if (targetNode) {
          nextExpand[targetNode.id] = true;
          for (const ancId of targetNode.ancestors) nextExpand[ancId] = true;
        }
      }
      applyVisibilityChange(nextExpand, targetScope || 'GLOBAL');
    },
    [graphData, expandState, applyVisibilityChange]
  );

  const handleExpandHub = useCallback((hubNodeId: string) => {
    setExpandedHubNodeIds((prev) => {
      const next = new Set(prev);
      next.add(hubNodeId);
      return next;
    });
  }, []);

  const handleSelectNode = useCallback((node: GraphNode | null) => {
    setInspect((s) => ({
      ...s,
      selectedNode: node,
      ...(node ? {} : { nodeDrawerOpen: false, edgeDrawerOpen: false }),
    }));
  }, []);

  const handleInspectNode = useCallback((node: GraphNode, tab: NodeInspectTab = 'RELATIONS') => {
    // 互斥关闭右侧其他侧边抽屉
    setInspect((s) => ({
      ...s,
      selectedNode: node,
      nodeDrawerTab: tab,
      nodeDrawerOpen: true,
      edgeDrawerOpen: false,
      bookmarkDrawerOpen: false,
      pendingDrawerOpen: false,
    }));
  }, []);

  const handleJumpToNode = useCallback(
    (peerNode: GraphNode, replace = false) => {
      const targetScope = peerNode.parent_id || 'GLOBAL';
      if (normalizeScopeKey(filters.focusScope) !== normalizeScopeKey(targetScope)) {
        applyVisibilityChange(expandState, targetScope, { replace });
      }
      setInspect((s) => ({ ...s, selectedNode: peerNode }));
      setPanToNodeRequest((prev) => ({ nodeId: peerNode.id, seq: (prev?.seq ?? 0) + 1 }));
    },
    [filters.focusScope, expandState, applyVisibilityChange]
  );

  const handleSelectEdge = useCallback((edge: RollupEdgeModel) => {
    // 互斥关闭右侧其他侧边抽屉
    setInspect((s) => ({
      ...s,
      selectedEdge: edge,
      edgeDrawerOpen: true,
      nodeDrawerOpen: false,
      bookmarkDrawerOpen: false,
      pendingDrawerOpen: false,
    }));
  }, []);

  const handleOverrideAutoDep = useCallback(
    async (payload: EdgeOverridePayload) => {
      try {
        await archApi.decideDependencySuggestion({
          consumer_arch_process_id: payload.consumer_arch_process_id ?? 0,
          service_id: payload.service_id,
          consumer_module_id: payload.consumer_module_id,
          decision: payload.decision,
          rationale:
            payload.decision === 'IGNORE' ? '拓扑画布原地标记为忽略并锁定' : '拓扑画布原地标记为架构违规并锁定',
        });
        toast.success(
          payload.decision === 'IGNORE'
            ? '已将该自动推导依赖标记为忽略并永久锁定'
            : '已将该自动推导依赖标记为架构违规并永久锁定'
        );
        setInspect((s) => ({ ...s, edgeDrawerOpen: false }));
        await loadGraph(view, envAgentId, physicalGroupMode);
      } catch (err) {
        toast.error(err instanceof Error ? err.message : '原地改判自动推导依赖失败');
      }
    },
    [toast, loadGraph, view, envAgentId, physicalGroupMode]
  );

  const handleViewRpcRecord = useCallback(
    async (recordId: string) => {
      setInspect((s) => ({ ...s, loadingAnatomy: true }));
      try {
        const anatomy = await recordingApi.getRpcRecordAnatomy(recordId);
        setInspect((s) => ({ ...s, anatomyData: anatomy, anatomyOpen: true, loadingAnatomy: false }));
      } catch (err) {
        toast.error(err instanceof Error ? err.message : '获取报文解剖失败');
        setInspect((s) => ({ ...s, loadingAnatomy: false }));
      }
    },
    [toast]
  );

  const graphNodeMap = useMemo(() => {
    const map = new Map<string, GraphNode>();
    for (const n of graphData?.nodes ?? []) map.set(n.id, n);
    return map;
  }, [graphData?.nodes]);

  const lastTarget = useRef('');
  useEffect(() => {
    if (!/^(mod|proc)_\d+$/.test(filters.focusScope)) {
      lastTarget.current = '';
      return;
    }
    if (!graphData || lastTarget.current === filters.focusScope) return;
    lastTarget.current = filters.focusScope;
    const node = graphNodeMap.get(filters.focusScope);
    if (node) handleJumpToNode(node, true);
    else {
      toast.warning('当前视图找不到指定节点，请检查产品和环境。');
      updateUrlParams({ topo_focus: null }, true);
    }
  }, [filters.focusScope, graphNodeMap, graphData, handleJumpToNode, toast, updateUrlParams]);

  const subsystemOptions: SubsystemFilterOption[] = useMemo(() => {
    if (!graphData?.nodes) return [];
    return graphData.nodes
      .filter((n) => n.type === 'SUBSYSTEM' || n.type === 'PROCESS_GROUP')
      .map((n) => ({ id: n.id, name: n.name }));
  }, [graphData?.nodes]);

  const selectedNodeRelations = useMemo(
    () => computeNodeRelations(inspect.selectedNode?.id, graphData?.nodes ?? [], visibleRollupEdges),
    [inspect.selectedNode?.id, graphData?.nodes, visibleRollupEdges]
  );

  const focusBreadcrumbs: FocusBreadcrumbItem[] = useMemo(() => {
    if (!filters.focusScope || filters.focusScope === 'GLOBAL' || !graphData?.nodes) return [];
    const target = graphNodeMap.get(filters.focusScope);
    if (!target) return [{ id: 'GLOBAL', name: '全局全景' }];
    const crumbs: FocusBreadcrumbItem[] = [{ id: 'GLOBAL', name: '全局全景' }];
    for (const ancId of target.ancestors) {
      const anc = graphNodeMap.get(ancId);
      if (anc) crumbs.push({ id: anc.id, name: anc.name });
    }
    crumbs.push({ id: target.id, name: target.name });
    return crumbs;
  }, [filters.focusScope, graphData, graphNodeMap]);

  const ownerOptions: OwnerFilterOption[] = useMemo(() => {
    if (!graphData?.nodes) return [];
    const map = new Map<number, string>();
    for (const n of graphData.nodes) {
      if (n.meta?.owner_id != null) {
        const oid = Number(n.meta.owner_id);
        if (Number.isFinite(oid) && oid > 0) {
          map.set(oid, n.meta.owner_name ? String(n.meta.owner_name) : `负责人 #${oid}`);
        }
      }
    }
    return Array.from(map.entries()).map(([id, name]) => ({ id, name }));
  }, [graphData]);

  const recommendedFocusNode = useMemo(() => {
    if (!graphData?.nodes) return null;
    const roots = graphData.nodes.filter((n) => n.depth === 0 && n.type !== 'EXTERNAL_CONTAINER');
    return roots.length > 0 ? { id: roots[0].id, name: roots[0].name } : null;
  }, [graphData]);

  const unattributedPendingList: ConsistencyEdge[] = useMemo(() => {
    if (!consistencyReport?.edges) return [];
    return consistencyReport.edges.filter((e) => e.status === 'UNATTRIBUTED' || e.category === 'UNATTRIBUTED');
  }, [consistencyReport]);

  const graphStats = useMemo(() => {
    if (!graphData?.nodes) return null;
    let subsystems = 0, functionalGroups = 0, modules = 0, processGroups = 0, processes = 0, externals = 0, unreg = 0;
    graphData.nodes.forEach((n) => {
      if (n.type === 'SUBSYSTEM') subsystems++;
      else if (n.type === 'FUNCTIONAL_GROUP') functionalGroups++;
      else if (n.type === 'MODULE') modules++;
      else if (n.type === 'PROCESS_GROUP') processGroups++;
      else if (n.type === 'PROCESS') processes++;
      else if (n.type === 'EXTERNAL_CONTAINER' || n.type === 'EXTERNAL_SYSTEM' || n.type === 'EXTERNAL_ENDPOINT') externals++;
      else if (n.type === 'UNREGISTERED_INTERFACE') unreg++;
    });
    return { subsystems, functionalGroups, modules, processGroups, processes, externals, unreg, edgeCount: graphData.edges?.length ?? 0 };
  }, [graphData]);

  return {
    toast,
    isAdmin,
    view,
    graphData,
    loadingGraph,
    expandState,
    searchKeyword,
    setSearchKeyword,
    resetKey,
    filters,
    setFilters,
    consistencyOnly,
    layers,
    setLayers,
    expandedHubNodeIds,
    softGuardCount,
    pendingGuardTransition,
    setPendingGuardTransition,
    envAgentId,
    physicalGroupMode,
    agents,
    sessions,
    selectedSessionId,
    consistencyReport,
    loadingReport,
    inspect,
    setInspect,
    setVisibleRollupEdges,
    panToNodeRequest,
    layouts,
    searchDecision,
    searchCandidates,
    combinedEdges,
    graphNodeMap,
    subsystemOptions,
    selectedNodeRelations,
    focusBreadcrumbs,
    ownerOptions,
    recommendedFocusNode,
    unattributedPendingList,
    graphStats,
    updateUrlParams,
    applyVisibilityChange,
    handleViewChange,
    handleSelectEnvAgentId,
    handlePhysicalGroupModeChange,
    handleSelectSession,
    handleToggleExpand,
    handleFocusScopeChange,
    handleExpandHub,
    handleSelectNode,
    handleInspectNode,
    handleJumpToNode,
    handleSelectEdge,
    handleOverrideAutoDep,
    handleViewRpcRecord,
  };
}

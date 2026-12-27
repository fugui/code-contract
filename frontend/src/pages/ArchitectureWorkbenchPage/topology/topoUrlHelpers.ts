import type {
  ExpandStateMap,
  GraphEdge,
  GraphNode,
  NeighborhoodDirection,
  TopologyStatusFilter,
} from '../../../types/topology_graph';
import {
  estimateVisibleNodeCount,
  SEARCH_AUTO_EXPAND_CAP,
  VISIBILITY_HARD_CAP,
  VISIBILITY_SOFT_THRESHOLD,
  type ScopeAndFilterOptions,
} from '../../../components/ArchCanvas/model/subgraph';

export interface VisibilityGuardEvaluation {
  level: 'OK' | 'SOFT_WARNING' | 'HARD_CAP';
  estimatedCount: number;
  blocked: boolean;
}

/**
 * 统一可见规模守卫评估函数：
 * - <= 45: OK
 * - 46 .. 120: SOFT_WARNING (允许应用但弹出顶部黄色降噪横幅)
 * - > 120: HARD_CAP (拦截状态应用并弹出引导对话框)
 */
export function evaluateVisibilityGuard(
  nodes: GraphNode[],
  edges: GraphEdge[],
  candidateExpandState: ExpandStateMap,
  options: ScopeAndFilterOptions = {}
): VisibilityGuardEvaluation {
  const estimatedCount = estimateVisibleNodeCount(nodes, edges, candidateExpandState, options);
  if (estimatedCount > VISIBILITY_HARD_CAP) {
    return { level: 'HARD_CAP', estimatedCount, blocked: true };
  }
  if (estimatedCount > VISIBILITY_SOFT_THRESHOLD) {
    return { level: 'SOFT_WARNING', estimatedCount, blocked: false };
  }
  return { level: 'OK', estimatedCount, blocked: false };
}

export interface SearchExpandDecision {
  matchedNodeIds: Set<string>;
  shouldAutoExpand: boolean;
  ancestorsToExpand: ExpandStateMap;
  containerMatchCounts: Record<string, number>;
}

/**
 * 搜索命中数守卫评估函数 (SEARCH_AUTO_EXPAND_CAP = 30)：
 * - 命中数 <= 30: 自动沿父链生成待展开容器集合 ancestorsToExpand
 * - 命中数 > 30: 禁止全量展开容器，仅统计各祖先容器内部的命中数供容器角标展示
 */
export function computeSearchExpandDecision(
  nodes: GraphNode[],
  searchKeyword: string
): SearchExpandDecision {
  const kw = searchKeyword.trim().toLowerCase();
  const matchedNodeIds = new Set<string>();
  const ancestorsToExpand: ExpandStateMap = {};
  const containerMatchCounts: Record<string, number> = {};

  if (!kw || nodes.length === 0) {
    return {
      matchedNodeIds,
      shouldAutoExpand: false,
      ancestorsToExpand,
      containerMatchCounts,
    };
  }

  for (const n of nodes) {
    const match =
      n.name.toLowerCase().includes(kw) ||
      Boolean(n.code && n.code.toLowerCase().includes(kw)) ||
      n.id.toLowerCase().includes(kw);
    if (match) {
      matchedNodeIds.add(n.id);
      for (const ancId of n.ancestors) {
        containerMatchCounts[ancId] = (containerMatchCounts[ancId] || 0) + 1;
        ancestorsToExpand[ancId] = true;
      }
    }
  }

  const shouldAutoExpand =
    matchedNodeIds.size > 0 && matchedNodeIds.size <= SEARCH_AUTO_EXPAND_CAP;

  return {
    matchedNodeIds,
    shouldAutoExpand,
    ancestorsToExpand: shouldAutoExpand ? ancestorsToExpand : {},
    containerMatchCounts,
  };
}

export interface ParsedTopoUrlState {
  focusScope: string;
  neighborhoodHop: number;
  neighborhoodDirection: NeighborhoodDirection;
  ownerId: number | null;
  consistencyOnly: boolean;
  hideIsolated: boolean;
  layoutId: number | null;
  showRealization: boolean;
  contractMode: 'AGG' | 'EXPAND';
  statusFilter: TopologyStatusFilter;
  subsystemIds: string[];
  onlyMyScope: boolean;
  foldHubEdges: boolean;
}

export function parseTopoUrlParams(searchParams: URLSearchParams): ParsedTopoUrlState {
  const focusScope = searchParams.get('topo_focus') || searchParams.get('focus') || 'GLOBAL';
  const rawHop = Number(searchParams.get('topo_hop') || 0);
  const neighborhoodHop = rawHop === 1 || rawHop === 2 ? rawHop : 0;
  const rawDir = (searchParams.get('topo_dir') || 'BOTH').toUpperCase();
  const neighborhoodDirection: NeighborhoodDirection =
    rawDir === 'UPSTREAM' || rawDir === 'DOWNSTREAM' ? rawDir : 'BOTH';
  const rawOwner = searchParams.get('topo_owner_id');
  const ownerId = rawOwner && !Number.isNaN(Number(rawOwner)) ? Number(rawOwner) : null;
  const rawStatus = (searchParams.get('topo_status') || '').toUpperCase();
  const consistencyOnlyParam = searchParams.get('topo_consistency_only') === 'true';
  const statusFilter: TopologyStatusFilter =
    rawStatus === 'VIOLATION_ONLY'
      ? 'VIOLATION_ONLY'
      : rawStatus === 'ABNORMAL' || consistencyOnlyParam
      ? 'ABNORMAL'
      : 'ALL';
  const consistencyOnly = statusFilter !== 'ALL';
  const hideIsolated = searchParams.get('topo_hide_isolated') === 'true';
  const rawLayout = searchParams.get('topo_layout_id');
  const layoutId = rawLayout && !Number.isNaN(Number(rawLayout)) ? Number(rawLayout) : null;
  const rawRealization = searchParams.get('topo_realization');
  const showRealization = rawRealization !== '0';
  const rawContractMode = searchParams.get('topo_contract_mode');
  const contractMode: 'AGG' | 'EXPAND' = rawContractMode === 'EXPAND' ? 'EXPAND' : 'AGG';
  const rawSubsystems = searchParams.get('topo_subsystems');
  const subsystemIds = rawSubsystems
    ? rawSubsystems
        .split(',')
        .map((s) => s.trim())
        .filter(Boolean)
    : [];
  const onlyMyScope = searchParams.get('topo_my') === 'true';
  const foldHubEdges = searchParams.get('topo_hub_fold') !== '0';

  return {
    focusScope,
    neighborhoodHop,
    neighborhoodDirection,
    ownerId,
    consistencyOnly,
    hideIsolated,
    layoutId,
    showRealization,
    contractMode,
    statusFilter,
    subsystemIds,
    onlyMyScope,
    foldHubEdges,
  };
}

export function buildTopoUrlParams(
  state: Partial<ParsedTopoUrlState>
): Record<string, string | null> {
  const out: Record<string, string | null> = {};
  if (state.focusScope !== undefined) {
    out.topo_focus = state.focusScope && state.focusScope !== 'GLOBAL' ? state.focusScope : null;
  }
  if (state.neighborhoodHop !== undefined) {
    out.topo_hop = state.neighborhoodHop > 0 ? String(state.neighborhoodHop) : null;
  }
  if (state.neighborhoodDirection !== undefined) {
    out.topo_dir = state.neighborhoodDirection !== 'BOTH' ? state.neighborhoodDirection : null;
  }
  if (state.ownerId !== undefined) {
    out.topo_owner_id = state.ownerId != null ? String(state.ownerId) : null;
  }
  if (state.statusFilter !== undefined) {
    out.topo_status = state.statusFilter !== 'ALL' ? state.statusFilter : null;
    out.topo_consistency_only = state.statusFilter !== 'ALL' ? 'true' : null;
  } else if (state.consistencyOnly !== undefined) {
    out.topo_consistency_only = state.consistencyOnly ? 'true' : null;
    out.topo_status = state.consistencyOnly ? 'ABNORMAL' : null;
  }
  if (state.hideIsolated !== undefined) {
    out.topo_hide_isolated = state.hideIsolated ? 'true' : null;
  }
  if (state.layoutId !== undefined) {
    out.topo_layout_id = state.layoutId != null ? String(state.layoutId) : null;
  }
  if (state.showRealization !== undefined) {
    out.topo_realization = state.showRealization ? null : '0';
  }
  if (state.contractMode !== undefined) {
    out.topo_contract_mode = state.contractMode === 'EXPAND' ? 'EXPAND' : null;
  }
  if (state.subsystemIds !== undefined) {
    out.topo_subsystems =
      state.subsystemIds.length > 0 ? state.subsystemIds.join(',') : null;
  }
  if (state.onlyMyScope !== undefined) {
    out.topo_my = state.onlyMyScope ? 'true' : null;
  }
  if (state.foldHubEdges !== undefined) {
    out.topo_hub_fold = state.foldHubEdges ? null : '0';
  }
  return out;
}

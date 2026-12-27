import { useCallback, useEffect, useRef, useState } from 'react';
import { useToast } from '../../../utils/toast';
import * as archApi from '../../../api/arch';
import {
  normalizeScopeKey,
  toScopedPositionKey,
  type ExpandStateMap,
  type GraphEdge,
  type GraphNode,
  type NeighborhoodDirection,
  type SavedExpandState,
  type SavedFilterState,
  type SavedNodePosition,
  type SavedViewport,
  type TopologyGraphDTO,
  type TopologyLayoutDetailDTO,
  type TopologyLayoutListResponse,
  type TopologyStatusFilter,
} from '../../../types/topology_graph';
import {
  clearUnpinnedInScope,
  diffLayoutAgainstGraph,
} from '../../../components/ArchCanvas/layout/layoutMerger';
import {
  clearTopologyDraft,
  DRAFT_DEBOUNCE_MS,
  extractPersistablePositions,
  loadTopologyDraft,
  normalizeSavedFilterState,
  resolveInitialLayout,
  restoreExpandStateFromSaved,
  saveTopologyDraft,
  serializeBackendFilterState,
  serializeExpandState,
} from '../../../components/ArchCanvas/layout/layoutPersistence';

export interface UseTopologyLayoutsParams {
  view: 'LOGICAL' | 'PHYSICAL';
  currentUserId: string | number;
  activeProductId: number | null;
  graphData: TopologyGraphDTO | null;
  focusScope: string;
  expandState: ExpandStateMap;
  depthLevel: number;
  selectedNodeId: string | null;
  subsystemIds: string[];
  onlyMyScope: boolean;
  statusFilter: TopologyStatusFilter;
  neighborhoodHop: number;
  neighborhoodDirection: NeighborhoodDirection;
  ownerId: number | null;
  hideIsolated: boolean;
  foldHubEdges: boolean;
  initialLayoutId: number | null;
  landingViewRef: React.MutableRefObject<'LOGICAL' | 'PHYSICAL' | null>;
  onRestoreFilterState: (next: {
    neighborhoodHop: number;
    neighborhoodDirection: NeighborhoodDirection;
    ownerId: number | null;
    statusFilter: TopologyStatusFilter;
    subsystemIds: string[];
    onlyMyScope: boolean;
    hideIsolated: boolean;
    foldHubEdges: boolean;
  }) => void;
  applyVisibilityChange: (
    nextExpandState: ExpandStateMap,
    nextFocusScope?: string,
    options?: { nextDepthLevel?: number; force?: boolean; nextHideIsolated?: boolean; replace?: boolean }
  ) => void;
  updateUrlParams: (params: Record<string, string | null>, replace?: boolean) => void;
  onClearExpandedHubs: () => void;
  onBumpResetKey: () => void;
}

export function useTopologyLayouts(params: UseTopologyLayoutsParams) {
  const {
    view,
    currentUserId,
    activeProductId,
    graphData,
    focusScope,
    expandState,
    depthLevel,
    selectedNodeId,
    subsystemIds,
    onlyMyScope,
    statusFilter,
    neighborhoodHop,
    neighborhoodDirection,
    ownerId,
    hideIsolated,
    foldHubEdges,
    initialLayoutId,
    landingViewRef,
    onRestoreFilterState,
    applyVisibilityChange,
    updateUrlParams,
    onClearExpandedHubs,
    onBumpResetKey,
  } = params;

  const toast = useToast();
  const [savedPositions, setSavedPositions] = useState<Record<string, SavedNodePosition> | null>(null);
  const [pinnedNodeIds, setPinnedNodeIds] = useState<Set<string>>(new Set());
  const [currentViewport, setCurrentViewport] = useState<SavedViewport>({ x: 0, y: 0, zoom: 1 });
  const [restoredViewport, setRestoredViewport] = useState<SavedViewport | null>(null);
  const [layoutList, setLayoutList] = useState<TopologyLayoutListResponse | null>(null);
  const [activeLayoutId, setActiveLayoutId] = useState<number | null>(initialLayoutId);
  const [hasUnsavedDraft, setHasUnsavedDraft] = useState<boolean>(false);
  const [conflictBannerMessage, setConflictBannerMessage] = useState<string | null>(null);
  const [driftSummaryMessage, setDriftSummaryMessage] = useState<string | null>(null);

  const draftTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  const cancelPendingDraftTimer = useCallback(() => {
    if (draftTimerRef.current) {
      clearTimeout(draftTimerRef.current);
      draftTimerRef.current = null;
    }
  }, []);

  useEffect(() => cancelPendingDraftTimer, [cancelPendingDraftTimer, view, activeProductId]);

  const applyLoadedSnapshot = useCallback(
    (
      snapshot: {
        focus_scope: string;
        node_positions: Record<string, SavedNodePosition>;
        expand_state: SavedExpandState;
        filter_state: SavedFilterState;
        viewport: SavedViewport;
      },
      nodes: GraphNode[],
      edges: GraphEdge[],
      positionsOnly = false
    ) => {
      const diff = diffLayoutAgainstGraph(snapshot.node_positions || {}, nodes, edges);
      if (diff.driftCount > 0) {
        setDriftSummaryMessage(
          `拓扑结构演进提示：自上次保存后新增 ${diff.newIds.length} 个节点、迁移 ${diff.reparentedIds.length} 个、清理 ${diff.staleIds.length} 个失效节点`
        );
      } else {
        setDriftSummaryMessage(null);
      }
      setSavedPositions(diff.reconciledPositions);

      const pinned = new Set<string>();
      for (const [nid, pos] of Object.entries(diff.reconciledPositions)) {
        if (pos.pinned) pinned.add(nid);
      }
      setPinnedNodeIds(pinned);
      if (positionsOnly) return;

      const restoredExpand = restoreExpandStateFromSaved(snapshot.expand_state, nodes);
      const normalizedFilter = normalizeSavedFilterState(snapshot.filter_state);
      onRestoreFilterState({
        neighborhoodHop: normalizedFilter.neighborhoodHop,
        neighborhoodDirection: normalizedFilter.neighborhoodDirection,
        ownerId: snapshot.filter_state?.owner_id ?? null,
        statusFilter: normalizedFilter.statusFilter,
        subsystemIds: normalizedFilter.subsystemIds,
        onlyMyScope: normalizedFilter.onlyMyScope,
        hideIsolated: normalizedFilter.hideIsolated,
        foldHubEdges: normalizedFilter.foldHubEdges,
      });

      if (snapshot.viewport && Number.isFinite(snapshot.viewport.zoom)) {
        setRestoredViewport(snapshot.viewport);
        setCurrentViewport(snapshot.viewport);
      }

      applyVisibilityChange(restoredExpand, snapshot.focus_scope || 'GLOBAL', {
        nextDepthLevel: snapshot.expand_state?.level ?? snapshot.expand_state?.depth_level ?? 0,
      });
    },
    [applyVisibilityChange, onRestoreFilterState]
  );

  const layoutContext = useRef({ activeLayoutId, applyLoadedSnapshot });
  useEffect(() => {
    layoutContext.current = { activeLayoutId, applyLoadedSnapshot };
  }, [activeLayoutId, applyLoadedSnapshot]);

  useEffect(() => {
    if (!graphData?.nodes) return;
    let cancelled = false;
    const bookmarkId = layoutContext.current.activeLayoutId;
    void (async () => {
      try {
        const res = await archApi.listTopologyLayouts(view);
        if (cancelled) return;
        setLayoutList(res);

        let urlBookmark: TopologyLayoutDetailDTO | null = null;
        if (bookmarkId != null) {
          try {
            urlBookmark = await archApi.getPersonalTopologyLayout(bookmarkId);
          } catch {
            urlBookmark = null;
          }
        }

        let defaultBookmark: TopologyLayoutDetailDTO | null = null;
        const defSummary = res.personal_items?.find((it) => it.is_default);
        if (!urlBookmark && defSummary) {
          try {
            defaultBookmark = await archApi.getPersonalTopologyLayout(defSummary.id);
          } catch {
            defaultBookmark = null;
          }
        }

        if (cancelled || bookmarkId !== layoutContext.current.activeLayoutId) return;
        const draft = loadTopologyDraft(currentUserId, view, activeProductId);
        const resolved = resolveInitialLayout({
          urlBookmark,
          draft,
          defaultBookmark,
          canonical: res.canonical,
        });

        setHasUnsavedDraft(resolved.source === 'LOCAL_DRAFT');
        if (resolved.layout) {
          const positionsOnly = bookmarkId == null && landingViewRef.current === view;
          layoutContext.current.applyLoadedSnapshot(
            resolved.layout,
            graphData.nodes,
            graphData.edges || [],
            positionsOnly
          );
        }
      } catch {
        // fallback to cold-start ELK L0
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [graphData, view, currentUserId, activeProductId, landingViewRef]);

  const scheduleSaveDraft = useCallback(
    (nextPositions: Record<string, SavedNodePosition> | null) => {
      if (!graphData || !nextPositions) return;
      const validIds = new Set((graphData.nodes || []).map((n) => n.id));
      if (draftTimerRef.current) clearTimeout(draftTimerRef.current);
      draftTimerRef.current = setTimeout(() => {
        saveTopologyDraft(
          currentUserId,
          view,
          {
            view,
            structure_version: graphData.structure_version || '',
            focus_scope: focusScope,
            node_positions: extractPersistablePositions(nextPositions, { validNodeIds: validIds }),
            expand_state: serializeExpandState(expandState, depthLevel),
            filter_state: serializeBackendFilterState({
              subsystemIds,
              onlyMyScope,
              statusFilter,
              egoNodeId: selectedNodeId,
              neighborhoodHop,
              neighborhoodDirection,
              ownerId,
              hideIsolated,
              foldHubEdges,
            }),
            viewport: currentViewport,
            updated_at: Date.now(),
          },
          activeProductId
        );
        setHasUnsavedDraft(true);
      }, DRAFT_DEBOUNCE_MS);
    },
    [
      graphData,
      currentUserId,
      activeProductId,
      view,
      focusScope,
      expandState,
      depthLevel,
      subsystemIds,
      onlyMyScope,
      statusFilter,
      selectedNodeId,
      neighborhoodHop,
      neighborhoodDirection,
      ownerId,
      hideIsolated,
      foldHubEdges,
      currentViewport,
    ]
  );

  const handleTogglePin = useCallback(
    (nodeId: string) => {
      const scopeKey = normalizeScopeKey(focusScope);
      const scopedKey = toScopedPositionKey(scopeKey, nodeId);
      const willPin = !(pinnedNodeIds.has(scopedKey) || pinnedNodeIds.has(nodeId));

      setPinnedNodeIds((prev) => {
        const next = new Set(prev);
        if (willPin) next.add(scopedKey);
        else {
          next.delete(scopedKey);
          next.delete(nodeId);
        }
        return next;
      });

      const gn = graphData?.nodes?.find((n) => n.id === nodeId);
      const displayName = gn?.name || gn?.code || nodeId;

      setSavedPositions((prev) => {
        const base = prev || {};
        const existing = base[scopedKey] ?? base[nodeId];
        const nextNodePos: SavedNodePosition = existing
          ? { ...existing, pinned: willPin }
          : { x: 0, y: 0, parent_id: gn?.parent_id ?? null, is_expanded: false, pinned: willPin };
        const next = { ...base, [scopedKey]: nextNodePos };
        scheduleSaveDraft(next);
        return next;
      });

      if (willPin) toast.info(`已固定「${displayName}」位置，重新排版时将保留原位`);
      else toast.info(`已取消「${displayName}」位置固定`);
    },
    [focusScope, pinnedNodeIds, graphData, scheduleSaveDraft, toast]
  );

  const handleNodePositionChange = useCallback(
    (nodeId: string, pos: { x: number; y: number }) => {
      const scopeKey = normalizeScopeKey(focusScope);
      const scopedKey = toScopedPositionKey(scopeKey, nodeId);

      setPinnedNodeIds((prev) => {
        if (prev.has(scopedKey)) return prev;
        const next = new Set(prev);
        next.add(scopedKey);
        return next;
      });

      setSavedPositions((prev) => {
        const base = prev || {};
        const existing = base[scopedKey] ?? base[nodeId];
        const gn = graphData?.nodes?.find((n) => n.id === nodeId);
        const next: Record<string, SavedNodePosition> = {
          ...base,
          [scopedKey]: {
            x: pos.x,
            y: pos.y,
            parent_id: existing?.parent_id ?? gn?.parent_id ?? null,
            is_expanded: false,
            pinned: true,
            width: existing?.width,
            height: existing?.height,
          },
        };
        scheduleSaveDraft(next);
        return next;
      });
    },
    [focusScope, graphData, scheduleSaveDraft]
  );

  const clearCurrentDraft = useCallback(() => {
    cancelPendingDraftTimer();
    clearTopologyDraft(currentUserId, view, activeProductId);
    setHasUnsavedDraft(false);
  }, [cancelPendingDraftTimer, currentUserId, view, activeProductId]);

  const handleAutoRelayout = useCallback(() => {
    setSavedPositions((prev) => {
      const cleaned = clearUnpinnedInScope(prev || {}, focusScope, pinnedNodeIds);
      if (Object.keys(cleaned).length === 0) {
        clearCurrentDraft();
        return null;
      }
      scheduleSaveDraft(cleaned);
      return cleaned;
    });
    onClearExpandedHubs();
    onBumpResetKey();
    toast.success('已保留固定节点并重排当前作用域正交布局');
  }, [focusScope, pinnedNodeIds, clearCurrentDraft, scheduleSaveDraft, onClearExpandedHubs, onBumpResetKey, toast]);

  const handleResetLayout = useCallback(() => {
    clearCurrentDraft();
    setSavedPositions(null);
    setPinnedNodeIds(new Set());
    onClearExpandedHubs();
    onBumpResetKey();
    toast.success('已重置手动拖拽位移并恢复最优正交排版');
  }, [clearCurrentDraft, onClearExpandedHubs, onBumpResetKey, toast]);

  const refreshLayoutList = useCallback(async () => {
    try {
      setLayoutList(await archApi.listTopologyLayouts(view));
    } catch {
      // ignore
    }
  }, [view]);

  const buildCurrentSnapshotPayload = useCallback(() => {
    const validIds = new Set((graphData?.nodes || []).map((n) => n.id));
    return {
      structure_version: graphData?.structure_version || '',
      node_positions: extractPersistablePositions(savedPositions || {}, { validNodeIds: validIds }),
      expand_state: serializeExpandState(expandState, depthLevel),
      filter_state: serializeBackendFilterState({
        subsystemIds,
        onlyMyScope,
        statusFilter,
        egoNodeId: selectedNodeId,
        neighborhoodHop,
        neighborhoodDirection,
        ownerId,
        hideIsolated,
        foldHubEdges,
      }),
      viewport: currentViewport,
    };
  }, [
    graphData,
    savedPositions,
    expandState,
    depthLevel,
    subsystemIds,
    onlyMyScope,
    statusFilter,
    selectedNodeId,
    neighborhoodHop,
    neighborhoodDirection,
    ownerId,
    hideIsolated,
    foldHubEdges,
    currentViewport,
  ]);

  const handlePublishCanonical = useCallback(async () => {
    setConflictBannerMessage(null);
    try {
      const snap = buildCurrentSnapshotPayload();
      const updated = await archApi.upsertCanonicalTopologyLayout({
        view,
        name: `${view === 'LOGICAL' ? '逻辑架构' : '物理架构'}团队基准视图`,
        expected_revision: layoutList?.canonical?.revision ?? null,
        ...snap,
      });
      clearCurrentDraft();
      await refreshLayoutList();
      toast.success(`已发布团队基准布局 (v${updated.revision})`);
    } catch (err) {
      const msg = err instanceof Error ? err.message : '发布团队基准失败';
      if (msg.includes('409') || msg.includes('版本冲突')) {
        setConflictBannerMessage(`检测到版本冲突 (409)：${msg}`);
      }
      toast.error(msg);
    }
  }, [buildCurrentSnapshotPayload, view, layoutList, clearCurrentDraft, refreshLayoutList, toast]);

  const handleResetCanonical = useCallback(async () => {
    try {
      await archApi.resetCanonicalTopologyLayout(view);
      await refreshLayoutList();
      toast.success('已重置团队共享基准视图');
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '重置团队基准失败');
    }
  }, [view, refreshLayoutList, toast]);

  const handleApplyCanonical = useCallback(() => {
    if (!layoutList?.canonical || !graphData) return;
    clearCurrentDraft();
    setActiveLayoutId(null);
    updateUrlParams({ topo_layout_id: null });
    applyLoadedSnapshot(layoutList.canonical, graphData.nodes || [], graphData.edges || []);
    toast.success('已恢复团队共享基准视图');
  }, [layoutList, graphData, clearCurrentDraft, updateUrlParams, applyLoadedSnapshot, toast]);

  const handleCreatePersonal = useCallback(
    async (data: { name: string; description: string; is_default: boolean }) => {
      try {
        const snap = buildCurrentSnapshotPayload();
        const created = await archApi.createPersonalTopologyLayout({
          view,
          name: data.name,
          description: data.description,
          focus_scope: focusScope,
          is_default: data.is_default,
          ...snap,
        });
        clearCurrentDraft();
        setActiveLayoutId(created.id);
        updateUrlParams({ topo_layout_id: String(created.id) });
        await refreshLayoutList();
        toast.success(`已保存个人视图书签「${created.name}」`);
      } catch (err) {
        toast.error(err instanceof Error ? err.message : '保存个人书签失败');
      }
    },
    [buildCurrentSnapshotPayload, view, focusScope, clearCurrentDraft, updateUrlParams, refreshLayoutList, toast]
  );

  const handleApplyPersonal = useCallback(
    async (id: number) => {
      if (!graphData) return;
      try {
        const detail = await archApi.getPersonalTopologyLayout(id);
        clearCurrentDraft();
        setActiveLayoutId(detail.id);
        updateUrlParams({ topo_layout_id: String(detail.id) });
        applyLoadedSnapshot(detail, graphData.nodes || [], graphData.edges || []);
        toast.success(`已加载书签「${detail.name}」`);
      } catch (err) {
        toast.error(err instanceof Error ? err.message : '加载个人书签失败');
      }
    },
    [graphData, clearCurrentDraft, updateUrlParams, applyLoadedSnapshot, toast]
  );

  const handleUpdatePersonal = useCallback(
    async (
      id: number,
      data: { name?: string; description?: string; is_default?: boolean; updateSnapshot?: boolean }
    ) => {
      setConflictBannerMessage(null);
      try {
        const existingItem = layoutList?.personal_items?.find((it) => it.id === id);
        const snap = data.updateSnapshot ? buildCurrentSnapshotPayload() : undefined;
        await archApi.updatePersonalTopologyLayout(id, {
          name: data.name,
          description: data.description,
          is_default: data.is_default,
          focus_scope: data.updateSnapshot ? focusScope : undefined,
          expected_revision: existingItem?.revision ?? null,
          ...(snap || {}),
        });
        if (data.updateSnapshot) clearCurrentDraft();
        await refreshLayoutList();
        toast.success('已更新个人书签');
      } catch (err) {
        const msg = err instanceof Error ? err.message : '更新个人书签失败';
        if (msg.includes('409') || msg.includes('版本冲突')) {
          setConflictBannerMessage(`检测到版本冲突 (409)：${msg}`);
        }
        toast.error(msg);
      }
    },
    [layoutList, buildCurrentSnapshotPayload, focusScope, clearCurrentDraft, refreshLayoutList, toast]
  );

  const handleDeletePersonal = useCallback(
    async (id: number) => {
      try {
        await archApi.deletePersonalTopologyLayout(id);
        if (activeLayoutId === id) {
          setActiveLayoutId(null);
          updateUrlParams({ topo_layout_id: null });
        }
        await refreshLayoutList();
        toast.success('已删除个人书签');
      } catch (err) {
        toast.error(err instanceof Error ? err.message : '删除个人书签失败');
      }
    },
    [activeLayoutId, updateUrlParams, refreshLayoutList, toast]
  );

  return {
    savedPositions,
    setSavedPositions,
    pinnedNodeIds,
    currentViewport,
    setCurrentViewport,
    restoredViewport,
    layoutList,
    activeLayoutId,
    setActiveLayoutId,
    hasUnsavedDraft,
    conflictBannerMessage,
    driftSummaryMessage,
    handleTogglePin,
    handleNodePositionChange,
    handleAutoRelayout,
    handleResetLayout,
    handlePublishCanonical,
    handleResetCanonical,
    handleApplyCanonical,
    handleCreatePersonal,
    handleApplyPersonal,
    handleUpdatePersonal,
    handleDeletePersonal,
  };
}

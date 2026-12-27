import React, { useRef } from 'react';
import './ArchitectureWorkbench.css';
import type { TopologyGraphDTO, TopologyStatusFilter } from '../../types/topology_graph';
import { VISIBILITY_HARD_CAP } from '../../components/ArchCanvas/model/subgraph';
import { ArchCanvas, type ArchCanvasExportHandle } from '../../components/ArchCanvas/ArchCanvas';
import { exportTopologyAsPng, exportTopologyAsSvg } from '../../components/ArchCanvas/export/exportTopology';
import { ArchCanvasToolbar } from '../../components/ArchCanvas/panels/ArchCanvasToolbar';
import { NodeInspectDrawer } from '../../components/ArchCanvas/panels/NodeInspectDrawer';
import { EdgeDetailDrawer } from '../../components/ArchCanvas/panels/EdgeDetailDrawer';
import { VisibilityGuardDialog } from '../../components/ArchCanvas/panels/VisibilityGuardDialog';
import { TopologyBookmarkDrawer } from '../../components/ArchCanvas/panels/TopologyBookmarkDrawer';
import { PacketAnatomyDrawer } from '../../components/PacketAnatomyDrawer/PacketAnatomyDrawer';
import {
  buildTopoUrlParams,
  computeSearchExpandDecision,
  evaluateVisibilityGuard,
  parseTopoUrlParams,
  type ParsedTopoUrlState,
  type SearchExpandDecision,
  type VisibilityGuardEvaluation,
} from './topology/topoUrlHelpers';
import { useTopologyWorkbenchState } from './topology/useTopologyState';
import { TopologyPendingDrawer, TopologyStatusBanners } from './topology/TopologyPendingDrawer';

export {
  evaluateVisibilityGuard,
  computeSearchExpandDecision,
  parseTopoUrlParams,
  buildTopoUrlParams,
};
export type { VisibilityGuardEvaluation, SearchExpandDecision, ParsedTopoUrlState };

export interface ArchTopologyTabPaneProps {
  initialView?: 'LOGICAL' | 'PHYSICAL';
  initialSessionId?: string | null;
  initialGraphData?: TopologyGraphDTO | null;
  onViewChange?: (view: 'LOGICAL' | 'PHYSICAL') => void;
}

export const ArchTopologyTabPane: React.FC<ArchTopologyTabPaneProps> = (props) => {
  const exportHandleRef = useRef<ArchCanvasExportHandle | null>(null);
  const st = useTopologyWorkbenchState(props);

  return (
    <div className="code-arch-topology-tab-pane">
      <ArchCanvasToolbar
        view={st.view}
        onViewChange={st.handleViewChange}
        onResetLayout={st.layouts.handleResetLayout}
        onAutoRelayout={st.layouts.handleAutoRelayout}
        searchKeyword={st.searchKeyword}
        onSearchChange={st.setSearchKeyword}
        searchCandidates={st.searchCandidates}
        onSelectSearchCandidate={st.handleJumpToNode}
        sessions={st.sessions}
        selectedSessionId={st.selectedSessionId}
        onSelectSession={st.handleSelectSession}
        agents={st.agents}
        selectedEnvAgentId={st.envAgentId}
        onSelectEnvAgentId={st.handleSelectEnvAgentId}
        physicalGroupMode={st.physicalGroupMode}
        onPhysicalGroupModeChange={st.handlePhysicalGroupModeChange}
        stats={st.graphStats}
        focusScope={st.filters.focusScope}
        focusBreadcrumbs={st.focusBreadcrumbs}
        onFocusScopeChange={st.handleFocusScopeChange}
        renderBreadcrumbBar={false}
        statusFilter={st.filters.statusFilter}
        onStatusFilterChange={(nextStatus) => {
          st.setFilters((f) => ({ ...f, statusFilter: nextStatus }));
          st.updateUrlParams(buildTopoUrlParams({ statusFilter: nextStatus }));
        }}
        subsystemOptions={st.subsystemOptions}
        subsystemIds={st.filters.subsystemIds}
        onSubsystemIdsChange={(nextIds) => {
          st.setFilters((f) => ({ ...f, subsystemIds: nextIds }));
          st.updateUrlParams(buildTopoUrlParams({ subsystemIds: nextIds }));
        }}
        onlyMyScope={st.filters.onlyMyScope}
        onToggleOnlyMyScope={(enabled) => {
          st.setFilters((f) => ({ ...f, onlyMyScope: enabled }));
          st.updateUrlParams(buildTopoUrlParams({ onlyMyScope: enabled }));
        }}
        neighborhoodHop={st.filters.neighborhoodHop}
        onNeighborhoodHopChange={(hop) => {
          st.setFilters((f) => ({ ...f, neighborhoodHop: hop }));
          st.updateUrlParams(buildTopoUrlParams({ neighborhoodHop: hop }));
        }}
        neighborhoodDirection={st.filters.neighborhoodDirection}
        onNeighborhoodDirectionChange={(dir) => {
          st.setFilters((f) => ({ ...f, neighborhoodDirection: dir }));
          st.updateUrlParams(buildTopoUrlParams({ neighborhoodDirection: dir }));
        }}
        ownerOptions={st.ownerOptions}
        ownerId={st.filters.ownerId}
        onOwnerIdChange={(oid) => {
          st.setFilters((f) => ({ ...f, ownerId: oid }));
          st.updateUrlParams(buildTopoUrlParams({ ownerId: oid }));
        }}
        consistencyOnly={st.consistencyOnly}
        onToggleConsistencyOnly={(enabled) => {
          const nextStatus: TopologyStatusFilter = enabled ? 'ABNORMAL' : 'ALL';
          st.setFilters((f) => ({ ...f, statusFilter: nextStatus }));
          st.updateUrlParams(buildTopoUrlParams({ statusFilter: nextStatus }));
        }}
        hideIsolated={st.filters.hideIsolated}
        onToggleHideIsolated={(enabled) => {
          st.setFilters((f) => ({ ...f, hideIsolated: enabled }));
          st.updateUrlParams(buildTopoUrlParams({ hideIsolated: enabled }));
        }}
        foldHubEdges={st.filters.foldHubEdges}
        onToggleFoldHubEdges={(enabled) => {
          st.setFilters((f) => ({ ...f, foldHubEdges: enabled }));
          st.updateUrlParams(buildTopoUrlParams({ foldHubEdges: enabled }));
        }}
        showRealization={st.filters.showRealization}
        onToggleShowRealization={(show) => {
          st.setFilters((f) => ({ ...f, showRealization: show }));
          st.updateUrlParams(buildTopoUrlParams({ showRealization: show }));
        }}
        showSchemaImports={st.layers.showSchemaImports}
        onToggleShowSchemaImports={(show) => st.setLayers((l) => ({ ...l, showSchemaImports: show }))}
        showPubSubEvents={st.layers.showPubSubEvents}
        onToggleShowPubSubEvents={(show) => st.setLayers((l) => ({ ...l, showPubSubEvents: show }))}
        contractMode={st.filters.contractMode}
        onContractModeChange={(mode) => {
          st.setFilters((f) => ({ ...f, contractMode: mode }));
          st.updateUrlParams(buildTopoUrlParams({ contractMode: mode }));
        }}
        hasUnsavedDraft={st.layouts.hasUnsavedDraft}
        bookmarkQuotaText={
          st.layouts.layoutList?.quota
            ? `${st.layouts.layoutList.quota.used}/${st.layouts.layoutList.quota.limit}`
            : undefined
        }
        onOpenBookmarkDrawer={() =>
          st.setInspect((s) => ({
            ...s,
            bookmarkDrawerOpen: true,
            nodeDrawerOpen: false,
            edgeDrawerOpen: false,
            pendingDrawerOpen: false,
          }))
        }
        onExportSvg={() => {
          const snapshot = exportHandleRef.current?.getSnapshot();
          if (!snapshot || snapshot.nodes.length === 0) {
            st.toast.warning('当前画布暂无可导出的拓扑节点');
            return;
          }
          try {
            exportTopologyAsSvg(snapshot.nodes, snapshot.edges, { fileNamePrefix: `arch-${st.view.toLowerCase()}` });
            st.toast.success('已导出纯矢量 SVG 拓扑图');
          } catch (err) {
            st.toast.error(err instanceof Error ? err.message : '导出 SVG 拓扑图失败');
          }
        }}
        onExportPng={() => {
          const snapshot = exportHandleRef.current?.getSnapshot();
          if (!snapshot || snapshot.nodes.length === 0) {
            st.toast.warning('当前画布暂无可导出的拓扑节点');
            return;
          }
          void exportTopologyAsPng(snapshot.nodes, snapshot.edges, {
            fileNamePrefix: `arch-${st.view.toLowerCase()}`,
            scale: 2,
          })
            .then(() => st.toast.success('已导出高清 2x PNG 拓扑图'))
            .catch((err) => st.toast.error(err instanceof Error ? err.message : '导出 PNG 拓扑图失败'));
        }}
      />

      <TopologyStatusBanners
        view={st.view}
        graphData={st.graphData}
        softGuardCount={st.softGuardCount}
        hideIsolated={st.filters.hideIsolated}
        onEnableHideIsolated={() => {
          st.setFilters((f) => ({ ...f, hideIsolated: true }));
          st.updateUrlParams(buildTopoUrlParams({ hideIsolated: true }));
        }}
        searchKeyword={st.searchKeyword}
        matchedCount={st.searchDecision.matchedNodeIds.size}
        loadingReport={st.loadingReport}
        consistencyReport={st.consistencyReport}
        unattributedPendingList={st.unattributedPendingList}
        onOpenPendingList={() =>
          st.setInspect((s) => ({
            ...s,
            pendingDrawerOpen: true,
            nodeDrawerOpen: false,
            edgeDrawerOpen: false,
            bookmarkDrawerOpen: false,
          }))
        }
      />

      <div className="code-arch-canvas-stage">
        {st.loadingGraph && (
          <div className="code-arch-loading-overlay">
            <div className="code-arch-loading-overlay__text">正在推导架构拓扑与层级关系...</div>
          </div>
        )}

        <ArchCanvas
          nodes={st.graphData?.nodes ?? []}
          edges={st.combinedEdges}
          expandState={st.expandState}
          onToggleExpand={st.handleToggleExpand}
          onSelectNode={st.handleSelectNode}
          onInspectNode={st.handleInspectNode}
          onSelectEdge={st.handleSelectEdge}
          selectedNodeId={st.inspect.selectedNode?.id ?? null}
          consistencyReport={st.consistencyReport}
          view={st.view}
          resetKey={st.resetKey}
          searchKeyword={st.searchKeyword}
          focusScope={st.filters.focusScope}
          breadcrumbs={st.focusBreadcrumbs}
          seedNodeId={st.inspect.selectedNode?.id ?? null}
          neighborhoodHop={st.filters.neighborhoodHop}
          neighborhoodDirection={st.filters.neighborhoodDirection}
          onNeighborhoodHopChange={(hop) => {
            st.setFilters((f) => ({ ...f, neighborhoodHop: hop }));
            st.updateUrlParams(buildTopoUrlParams({ neighborhoodHop: hop }));
          }}
          onNeighborhoodDirectionChange={(dir) => {
            st.setFilters((f) => ({ ...f, neighborhoodDirection: dir }));
            st.updateUrlParams(buildTopoUrlParams({ neighborhoodDirection: dir }));
          }}
          subsystemIds={st.filters.subsystemIds}
          onlyMyScope={st.filters.onlyMyScope}
          ownerId={st.filters.ownerId}
          statusFilter={st.filters.statusFilter}
          consistencyOnly={st.consistencyOnly}
          hideIsolated={st.filters.hideIsolated}
          showRealization={st.filters.showRealization}
          contractMode={st.filters.contractMode}
          foldHubEdgesEnabled={st.filters.foldHubEdges}
          expandedHubNodeIds={st.expandedHubNodeIds}
          onExpandHub={st.handleExpandHub}
          savedPositions={st.layouts.savedPositions}
          pinnedNodeIds={st.layouts.pinnedNodeIds}
          onFocusScope={st.handleFocusScopeChange}
          onTogglePin={st.layouts.handleTogglePin}
          onNodePositionChange={st.layouts.handleNodePositionChange}
          initialViewport={st.layouts.restoredViewport}
          onViewportChange={st.layouts.setCurrentViewport}
          containerSearchMatchCounts={st.searchDecision.containerMatchCounts}
          onVisibleRollupEdgesChange={st.setVisibleRollupEdges}
          panToNodeRequest={st.panToNodeRequest}
          onExportHandleReady={(handle) => {
            exportHandleRef.current = handle;
          }}
          className="code-arch-canvas--full"
        />
      </div>

      <VisibilityGuardDialog
        open={Boolean(st.pendingGuardTransition)}
        estimatedCount={st.pendingGuardTransition?.estimatedCount ?? 0}
        hardCap={VISIBILITY_HARD_CAP}
        recommendedFocusNode={st.recommendedFocusNode}
        onFocusRecommended={(nodeId) => {
          st.setPendingGuardTransition(null);
          st.handleFocusScopeChange(nodeId);
        }}
        onEnableHideIsolated={() => {
          if (!st.pendingGuardTransition) return;
          st.applyVisibilityChange(
            st.pendingGuardTransition.nextExpandState,
            st.pendingGuardTransition.nextFocusScope,
            { nextDepthLevel: st.pendingGuardTransition.nextDepthLevel, nextHideIsolated: true, force: true }
          );
        }}
        onForceApply={() => {
          if (!st.pendingGuardTransition) return;
          st.applyVisibilityChange(
            st.pendingGuardTransition.nextExpandState,
            st.pendingGuardTransition.nextFocusScope,
            { nextDepthLevel: st.pendingGuardTransition.nextDepthLevel, force: true }
          );
        }}
        onCancel={() => st.setPendingGuardTransition(null)}
      />

      <TopologyBookmarkDrawer
        open={st.inspect.bookmarkDrawerOpen}
        onClose={() => st.setInspect((s) => ({ ...s, bookmarkDrawerOpen: false }))}
        view={st.view}
        isAdmin={st.isAdmin}
        layoutList={st.layouts.layoutList}
        activeLayoutId={st.layouts.activeLayoutId}
        conflictBannerMessage={st.layouts.conflictBannerMessage}
        driftSummaryMessage={st.layouts.driftSummaryMessage}
        onPublishCanonical={st.layouts.handlePublishCanonical}
        onResetCanonical={st.layouts.handleResetCanonical}
        onApplyCanonical={st.layouts.handleApplyCanonical}
        onCreatePersonal={st.layouts.handleCreatePersonal}
        onApplyPersonal={st.layouts.handleApplyPersonal}
        onUpdatePersonal={st.layouts.handleUpdatePersonal}
        onDeletePersonal={st.layouts.handleDeletePersonal}
      />

      <NodeInspectDrawer
        open={st.inspect.nodeDrawerOpen}
        onClose={() => st.setInspect((s) => ({ ...s, nodeDrawerOpen: false }))}
        node={st.inspect.selectedNode}
        activeTab={st.inspect.nodeDrawerTab}
        onTabChange={(tab) => st.setInspect((s) => ({ ...s, nodeDrawerTab: tab }))}
        relations={st.selectedNodeRelations}
        onJumpToNode={st.handleJumpToNode}
        onInspectEdge={st.handleSelectEdge}
        onFocusScope={st.handleFocusScopeChange}
      />

      <EdgeDetailDrawer
        open={st.inspect.edgeDrawerOpen}
        onClose={() => st.setInspect((s) => ({ ...s, edgeDrawerOpen: false }))}
        edge={st.inspect.selectedEdge}
        nodeMap={st.graphNodeMap}
        isAdmin={st.isAdmin}
        onFocusScope={(targetScope) => {
          st.setInspect((s) => ({ ...s, edgeDrawerOpen: false }));
          st.handleFocusScopeChange(targetScope);
        }}
        onViewRpcRecord={st.handleViewRpcRecord}
        onOverrideAutoDep={st.handleOverrideAutoDep}
      />

      <PacketAnatomyDrawer
        open={st.inspect.anatomyOpen}
        onClose={() => st.setInspect((s) => ({ ...s, anatomyOpen: false }))}
        data={st.inspect.anatomyData}
        loading={st.inspect.loadingAnatomy}
      />

      <TopologyPendingDrawer
        open={st.inspect.pendingDrawerOpen}
        onClose={() => st.setInspect((s) => ({ ...s, pendingDrawerOpen: false }))}
        unattributedPendingList={st.unattributedPendingList}
        onViewRpcRecord={(recId) => void st.handleViewRpcRecord(recId)}
      />
    </div>
  );
};

export default ArchTopologyTabPane;

import React from 'react';
import type {
  GitConsistencyReportDTO,
  GitRepoDTO,
  ProtoFileContentResponse,
  ProtoFileDTO,
  ProtoFilesTreeResponse,
} from '../../types';
import { ProtoReadOnlyCodeViewer } from './ProtoReadOnlyCodeViewer';
import { GitConsistencyDrawer } from './GitConsistencyDrawer';
import { GitRepoConfigDrawer } from './GitRepoConfigDrawer';
import { ProtoConflictArbitrationDrawer } from './ProtoConflictArbitrationDrawer';
import {
  resolveAutoRevealTarget,
  useGitSourcesWorkbench,
  type AutoRevealTarget,
} from './gitSources/useGitSourcesWorkbench';
import { GitRepoGovernanceBar } from './gitSources/GitRepoGovernanceBar';
import { GitSourcesTreeSidebar } from './gitSources/GitSourcesTreeSidebar';
import { GitSourceFileHeader } from './gitSources/GitSourceFileHeader';
import './ProtoDocsAndCodeViewer.css';

export type TreeViewMode = 'clean' | 'package';
export { resolveAutoRevealTarget };
export type { AutoRevealTarget };

export interface GitSourcesWorkbenchPaneProps {
  isAdmin?: boolean;
  readOnlyConsumer?: boolean;
  initialSchemaName?: string;
  initialFileId?: number;
  initialHighlightLine?: number;
  initialGitRepos?: GitRepoDTO[];
  initialSelectedRepoId?: number | null;
  initialSelectedBundleId?: number | null;
  initialFiles?: ProtoFileDTO[];
  initialTotal?: number;
  initialSelectedFileId?: number | null;
  initialContent?: ProtoFileContentResponse | null;
  initialManageOpen?: boolean;
  initialConsistencyOpen?: boolean;
  initialConsistencyReport?: GitConsistencyReportDTO | null;
  initialTree?: ProtoFilesTreeResponse | null;
  initialTreeViewMode?: TreeViewMode;
}

export const GitSourcesWorkbenchPane: React.FC<GitSourcesWorkbenchPaneProps> = (props) => {
  const { isAdmin = false, readOnlyConsumer = false, initialConsistencyReport = null } = props;
  const wb = useGitSourcesWorkbench(props);
  const hasRawVariant = Boolean(wb.contentData?.raw_content && wb.contentData.raw_content.length > 0);

  return (
    <div className="pgit-workbench" data-testid="git-sources-workbench">
      {!readOnlyConsumer && (
        <GitRepoGovernanceBar
          isAdmin={isAdmin}
          gitRepos={wb.gitRepos}
          reposLoading={wb.reposLoading}
          distinctSubsystems={wb.distinctSubsystems}
          subsystemFilter={wb.filters.subsystemFilter}
          onSubsystemFilterChange={wb.setSubsystemFilter}
          selectedRepoId={wb.selectedRepoId}
          selectedRepo={wb.selectedRepo}
          selectedBundleId={wb.selectedBundleId}
          selectedBundle={wb.selectedBundle}
          syncDispatching={wb.syncDispatching}
          onSelectRepo={wb.handleSelectRepo}
          onSelectBundle={wb.handleSelectBundle}
          onOpenConflictDrawer={() => wb.setDrawers((d) => ({ ...d, conflictOpen: true }))}
          onOpenConsistencyDrawer={() => wb.setDrawers((d) => ({ ...d, consistencyOpen: true }))}
          onOpenManageDrawer={() => wb.setDrawers((d) => ({ ...d, manageOpen: true }))}
          onReNormalize={() => void wb.handleReNormalize()}
          onTriggerSync={() => void wb.handleTriggerSync()}
        />
      )}

      <div className="pgit-split-shell">
        <GitSourcesTreeSidebar
          readOnlyConsumer={readOnlyConsumer}
          searchText={wb.filters.searchText}
          onSearchTextChange={wb.setSearchText}
          treeViewMode={wb.treeViewMode}
          onTreeViewModeChange={wb.setTreeViewMode}
          closureOnly={wb.filters.closureOnly}
          onClosureOnlyChange={wb.setClosureOnly}
          treeLoading={wb.treeLoading}
          treeData={wb.treeData}
          cleanSubsystems={wb.cleanSubsystems}
          expandedSubsystems={wb.treeExpansion.subsystems}
          expandedRepoIds={wb.treeExpansion.repoIds}
          collapsedFolders={wb.treeExpansion.collapsedFolders}
          expandedPackages={wb.treeExpansion.packages}
          loadingRepoId={wb.loadingRepoId}
          loadingPackage={wb.loadingPackage}
          selectedFileId={wb.selectedFileId}
          pipelineGovernPath={wb.pipelineGovernPath}
          onToggleSubsystem={wb.toggleSubsystem}
          onToggleRepoGroup={(repoId, loaded) => void wb.toggleExpandRepoGroup(repoId, loaded)}
          onToggleFolder={wb.toggleFolder}
          onTogglePackageGroup={(pkg, loaded) => void wb.toggleExpandPackageGroup(pkg, loaded)}
          onSelectFile={wb.handleSelectFile}
        />

        <section className="pdoc-main-panel">
          {wb.contentLoading ? (
            <div className="pdoc-card pdoc-card--full-state">
              <p className="pdoc-card__subtitle">正在读取只读契约版本快照...</p>
            </div>
          ) : !wb.contentData && !wb.activeFileMeta ? (
            <div className="pdoc-card pdoc-card--full-state">
              <p className="pdoc-card__subtitle">
                选择左侧 .proto 文件查看当前契约源码、行号和规则告警。
              </p>
            </div>
          ) : (
            <div className="pgit-code-card">
              <GitSourceFileHeader
                activeFileMeta={wb.activeFileMeta}
                activeRepo={wb.activeRepo}
                contentData={wb.contentData}
                breadcrumbInfo={wb.breadcrumbInfo}
                cleanRelDisplay={wb.cleanRelDisplay}
                hasRawVariant={hasRawVariant}
                sourceStageMode={wb.sourceStageMode}
                onSourceStageModeChange={wb.setSourceStageMode}
                infoExpanded={wb.infoExpanded}
                onToggleInfo={() => wb.setInfoExpanded((v) => !v)}
                readOnlyConsumer={readOnlyConsumer}
                pipelineGovernPath={wb.pipelineGovernPath}
                onOpenConsistencyDrawer={() => wb.setDrawers((d) => ({ ...d, consistencyOpen: true }))}
              />

              {wb.contentData && (
                <ProtoReadOnlyCodeViewer
                  filePath={wb.contentData.file.file_path}
                  cleanRelPath={wb.contentData.file.clean_rel_path}
                  repoFilePath={wb.contentData.file.repo_file_path}
                  content={wb.contentData.content}
                  rawContent={wb.contentData.raw_content}
                  lineMap={wb.contentData.line_map}
                  pipelineStatus={wb.contentData.file.pipeline_status}
                  statusReason={wb.contentData.file.status_reason}
                  normalizerVersion={wb.contentData.file.normalizer_version}
                  isExternalCopy={wb.contentData.file.is_external_copy}
                  isUServiceSource={wb.contentData.file.is_uservice_source}
                  isHarvestedBase={wb.contentData.file.is_harvested_base}
                  autoFixCount={wb.contentData.file.auto_fix_count}
                  highlightLine={wb.highlightLine}
                  violations={wb.normalizedViolations}
                  symbolAnchors={wb.contentData.symbol_anchors}
                  versionLabel={`v${wb.contentData.version.version} (${wb.contentData.version.version_tag || wb.contentData.version.source_type})`}
                  hasSourceInfo={wb.contentData.file.has_source_info}
                  sourceOrigin={wb.contentData.file.source_origin}
                  hideToolbar
                  hidePathBanner
                  stageMode={wb.sourceStageMode}
                  onStageModeChange={wb.setSourceStageMode}
                  className="pdoc-code-viewer--embedded"
                  onSelectLine={wb.handleSelectLine}
                />
              )}
            </div>
          )}
        </section>
      </div>

      <GitRepoConfigDrawer
        open={wb.drawers.manageOpen}
        isAdmin={isAdmin}
        repo={wb.activeRepo ?? wb.selectedRepo}
        onClose={() => wb.setDrawers((d) => ({ ...d, manageOpen: false }))}
        onSaved={(savedRepo) => {
          wb.setGitRepos((prev) => prev.map((r) => (r.id === savedRepo.id ? savedRepo : r)));
          wb.setSelectedRepoId(savedRepo.id);
        }}
      />

      <GitConsistencyDrawer
        open={wb.drawers.consistencyOpen}
        isAdmin={isAdmin}
        repo={wb.activeRepo ?? wb.selectedRepo}
        selectedBundleId={wb.selectedBundleId}
        initialReport={initialConsistencyReport}
        onClose={() => wb.setDrawers((d) => ({ ...d, consistencyOpen: false }))}
        onTriggerSync={wb.handleTriggerSync}
      />

      <ProtoConflictArbitrationDrawer
        open={wb.drawers.conflictOpen}
        isAdmin={isAdmin}
        onClose={() => wb.setDrawers((d) => ({ ...d, conflictOpen: false }))}
        onResolved={() => {
          void wb.loadTreeSummary(wb.treeViewMode);
        }}
      />
    </div>
  );
};

export default GitSourcesWorkbenchPane;

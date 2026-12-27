import React from 'react';
import {
  ChevronDown,
  ChevronRight,
  ExternalLink,
  FileCode2,
  Folder,
  FolderGit2,
  FolderOpen,
  Package,
  Search,
  SlidersHorizontal,
} from 'lucide-react';
import { ModuleLink } from '../../../components/ModuleLink';
import type { ProtoFileDTO, ProtoFilesTreeResponse } from '../../../types';
import {
  resolveCleanRelativePath,
  type CleanFileNode,
  type CleanFolderNode,
  type CleanSubsystemNode,
} from '../cleanTreeBuilder';
import type { TreeViewMode } from '../GitSourcesWorkbenchPane';

interface GitSourcesTreeSidebarProps {
  readOnlyConsumer: boolean;
  searchText: string;
  onSearchTextChange: (val: string) => void;
  treeViewMode: TreeViewMode;
  onTreeViewModeChange: (mode: TreeViewMode) => void;
  closureOnly: boolean;
  onClosureOnlyChange: (checked: boolean) => void;
  treeLoading: boolean;
  treeData: ProtoFilesTreeResponse | null;
  cleanSubsystems: CleanSubsystemNode[];
  expandedSubsystems: Set<string>;
  expandedRepoIds: Set<number>;
  collapsedFolders: Set<string>;
  expandedPackages: Set<string>;
  loadingRepoId: number | null;
  loadingPackage: string | null;
  selectedFileId: number | null;
  pipelineGovernPath: string;
  onToggleSubsystem: (slug: string) => void;
  onToggleRepoGroup: (repoId: number, hasFilesLoaded: boolean) => void;
  onToggleFolder: (folderKey: string) => void;
  onTogglePackageGroup: (pkgName: string, hasFilesLoaded: boolean) => void;
  onSelectFile: (file: ProtoFileDTO) => void;
}

function renderFileStatusTags(file: ProtoFileDTO) {
  return (
    <span className="pgit-file-meta">
      {file.pipeline_status === 'QUARANTINED' && (
        <span className="code-badge code-badge-danger" title="QUARANTINED">
          隔离
        </span>
      )}
      {file.is_external_copy && <span className="code-badge code-badge-warning">外部副本</span>}
      {file.is_deleted && <span className="code-badge code-badge-danger">已删除</span>}
    </span>
  );
}

export const GitSourcesTreeSidebar: React.FC<GitSourcesTreeSidebarProps> = ({
  readOnlyConsumer,
  searchText,
  onSearchTextChange,
  treeViewMode,
  onTreeViewModeChange,
  closureOnly,
  onClosureOnlyChange,
  treeLoading,
  treeData,
  cleanSubsystems,
  expandedSubsystems,
  expandedRepoIds,
  collapsedFolders,
  expandedPackages,
  loadingRepoId,
  loadingPackage,
  selectedFileId,
  pipelineGovernPath,
  onToggleSubsystem,
  onToggleRepoGroup,
  onToggleFolder,
  onTogglePackageGroup,
  onSelectFile,
}) => {
  const activeFilterCount = closureOnly ? 1 : 0;

  const renderCleanNodes = (
    nodes: Array<CleanFolderNode | CleanFileNode>,
    depth: number
  ): React.ReactNode => {
    const paddingLeft = 10 + depth * 14;
    return nodes.map((node) => {
      if (node.kind === 'folder') {
        const isOpen = !collapsedFolders.has(node.key);
        return (
          <div key={node.key} className="pgit-tree-branch">
            <button
              type="button"
              className="pgit-tree-row pgit-tree-row--folder"
              style={{ paddingLeft }}
              onClick={() => onToggleFolder(node.key)}
              title={node.label}
            >
              <span className="pgit-tree-row__main">
                {isOpen ? <ChevronDown size={13} /> : <ChevronRight size={13} />}
                {isOpen ? <FolderOpen size={13} /> : <Folder size={13} />}
                <span className="pgit-tree-row__label">{node.label}</span>
              </span>
              <span className="pgit-tree-count">{node.fileCount}</span>
            </button>
            {isOpen && renderCleanNodes(node.children, depth + 1)}
          </div>
        );
      }

      const active = node.file.id === selectedFileId;
      return (
        <button
          key={node.key}
          type="button"
          className={`pgit-tree-row pgit-tree-row--file ${active ? 'pgit-tree-row--active' : ''}`}
          style={{ paddingLeft }}
          onClick={() => onSelectFile(node.file)}
          title={node.file.repo_file_path || node.cleanPath}
        >
          <span className="pgit-tree-row__main">
            <FileCode2 size={13} />
            <span className="pgit-tree-row__label">{node.name}</span>
          </span>
          {renderFileStatusTags(node.file)}
        </button>
      );
    });
  };

  return (
    <aside className="pgit-tree-panel" aria-label="Git 契约源码文件树">
      <div className="pgit-tree-header">
        <div className="pgit-search-box">
          <Search size={14} />
          <input
            type="text"
            className="pdoc-tree-search"
            placeholder="检索文件路径 / 包名..."
            value={searchText}
            onChange={(e) => onSearchTextChange(e.target.value)}
          />
        </div>

        <div className="pgit-tree-mode-row">
          <div className="code-tab-pills" role="group" aria-label="目录树视图模式">
            <button
              type="button"
              data-testid="tree-mode-clean"
              className={`code-pill-btn ${treeViewMode === 'clean' ? 'code-pill-btn--active' : ''}`}
              onClick={() => onTreeViewModeChange('clean')}
            >
              目录树 (clean/)
            </button>
            <button
              type="button"
              data-testid="tree-mode-package"
              className={`code-pill-btn ${treeViewMode === 'package' ? 'code-pill-btn--active' : ''}`}
              onClick={() => onTreeViewModeChange('package')}
            >
              按包名
            </button>
          </div>

          <details className="pgit-filter-details">
            <summary className="pgit-filter-summary">
              <SlidersHorizontal size={12} />
              <span>筛选</span>
              {activeFilterCount > 0 && <span className="pgit-tree-count">{activeFilterCount}</span>}
            </summary>
            <div className="pgit-filter-body">
              <label className="pgit-check">
                <input
                  type="checkbox"
                  checked={closureOnly}
                  data-testid="filter-closure-only-checkbox"
                  onChange={(e) => onClosureOnlyChange(e.target.checked)}
                />
                仅看服务闭包
              </label>
            </div>
          </details>
        </div>
      </div>

      <div className="pgit-tree-scroll">
        {treeLoading && !treeData ? (
          <div className="pdoc-empty">正在加载契约目录树...</div>
        ) : treeViewMode === 'clean' ? (
          cleanSubsystems.length === 0 ? (
            <div className="pdoc-empty">当前条件下暂无匹配的 .proto 契约文件。</div>
          ) : (
            cleanSubsystems.map((sub) => {
              const subOpen = expandedSubsystems.has(sub.slug);
              return (
                <div key={sub.key} className="pgit-tree-branch">
                  <button
                    type="button"
                    className="pgit-tree-row pgit-tree-row--subsystem"
                    onClick={() => onToggleSubsystem(sub.slug)}
                  >
                    <span className="pgit-tree-row__main">
                      {subOpen ? <ChevronDown size={13} /> : <ChevronRight size={13} />}
                      {subOpen ? <FolderOpen size={14} /> : <Folder size={14} />}
                      <span className="pgit-tree-row__label">{sub.slug}</span>
                    </span>
                    <span className="pgit-tree-count">{sub.totalCount}</span>
                  </button>

                  {subOpen &&
                    sub.repos.map((repoNode) => {
                      const repoOpen = expandedRepoIds.has(repoNode.repoId);
                      const isRepoLoading = loadingRepoId === repoNode.repoId;
                      return (
                        <div key={repoNode.key} className="pgit-tree-branch">
                          <button
                            type="button"
                            className="pgit-tree-row pgit-tree-row--repo"
                            data-testid={`tree-repo-group-${repoNode.repoId}`}
                            onClick={() => onToggleRepoGroup(repoNode.repoId, repoNode.filesLoaded)}
                            title={`${sub.slug}/${repoNode.label}`}
                          >
                            <span className="pgit-tree-row__main">
                              {repoOpen ? <ChevronDown size={13} /> : <ChevronRight size={13} />}
                              <FolderGit2 size={13} />
                              <span className="pgit-tree-row__label">{repoNode.label}</span>
                            </span>
                            <span className="pgit-tree-count">{repoNode.totalCount}</span>
                          </button>

                          {repoOpen &&
                            (isRepoLoading && !repoNode.filesLoaded ? (
                              <div className="pgit-tree-loading">正在加载文件...</div>
                            ) : (
                              renderCleanNodes(repoNode.children, 2)
                            ))}
                        </div>
                      );
                    })}
                </div>
              );
            })
          )
        ) : !treeData || treeData.view !== 'package' || treeData.groups.length === 0 ? (
          <div className="pdoc-empty">当前条件下暂无匹配的 Proto 包分组。</div>
        ) : (
          treeData.groups.map((grp) => {
            const pkgOpen = expandedPackages.has(grp.package_name);
            const countBadge = grp.total_count ?? grp.files.length;
            const isPkgLoading = loadingPackage === grp.package_name;
            return (
              <div key={grp.package_name} className="pgit-tree-branch">
                <button
                  type="button"
                  className="pgit-tree-row pgit-tree-row--repo"
                  data-testid={`tree-pkg-group-${grp.package_name}`}
                  onClick={() => onTogglePackageGroup(grp.package_name, grp.files.length > 0)}
                  title={grp.package_name}
                >
                  <span className="pgit-tree-row__main">
                    {pkgOpen ? <ChevronDown size={13} /> : <ChevronRight size={13} />}
                    <Package size={13} />
                    <span className="pgit-tree-row__label">{grp.package_name}</span>
                  </span>
                  <span className="pgit-tree-count">{countBadge}</span>
                </button>

                {pkgOpen &&
                  (isPkgLoading && grp.files.length === 0 ? (
                    <div className="pgit-tree-loading">正在加载文件...</div>
                  ) : (
                    grp.files.map((file) => {
                      const active = file.id === selectedFileId;
                      const displayPath = resolveCleanRelativePath(file) || file.file_path;
                      return (
                        <button
                          key={file.id}
                          type="button"
                          className={`pgit-tree-row pgit-tree-row--file ${active ? 'pgit-tree-row--active' : ''}`}
                          style={{ paddingLeft: 24 }}
                          onClick={() => onSelectFile(file)}
                          title={file.repo_file_path || displayPath}
                        >
                          <span className="pgit-tree-row__main">
                            <FileCode2 size={13} />
                            <span className="pgit-tree-row__label">{displayPath}</span>
                          </span>
                          {renderFileStatusTags(file)}
                        </button>
                      );
                    })
                  ))}
              </div>
            );
          })
        )}
      </div>

      {readOnlyConsumer && (
        <div className="pgit-tree-footer">
          <ModuleLink
            to={pipelineGovernPath}
            className="pdoc-deep-link"
            data-testid="git-sources-pipeline-govern-link"
          >
            前往契约入库 <ExternalLink size={12} />
          </ModuleLink>
        </div>
      )}
    </aside>
  );
};

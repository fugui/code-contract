import React from 'react';
import {
  FolderGit2,
  GitBranch,
  GitCommitHorizontal,
  Layers,
  RefreshCw,
  Scale,
  Settings2,
  ShieldCheck,
  Sparkles,
} from 'lucide-react';
import type { GitProtoBundleDTO, GitRepoDTO } from '../../../types';

interface GitRepoGovernanceBarProps {
  isAdmin: boolean;
  gitRepos: GitRepoDTO[];
  reposLoading: boolean;
  distinctSubsystems: string[];
  subsystemFilter: string;
  onSubsystemFilterChange: (val: string) => void;
  selectedRepoId: number | null;
  selectedRepo: GitRepoDTO | null;
  selectedBundleId: number | null;
  selectedBundle: GitProtoBundleDTO | null;
  syncDispatching: boolean;
  onSelectRepo: (repoId: number | null) => void;
  onSelectBundle: (bundleId: number | null) => void;
  onOpenConflictDrawer: () => void;
  onOpenConsistencyDrawer: () => void;
  onOpenManageDrawer: () => void;
  onReNormalize: () => void;
  onTriggerSync: () => void;
}

function renderRepoSyncBadge(status?: string) {
  switch (status) {
    case 'SUCCESS':
      return <span className="code-badge code-badge-success">同步成功</span>;
    case 'RUNNING':
      return <span className="code-badge code-badge-info">同步中...</span>;
    case 'FAILED':
      return <span className="code-badge code-badge-danger">同步失败</span>;
    default:
      return <span className="pdoc-pill">{status || 'IDLE'}</span>;
  }
}

export const GitRepoGovernanceBar: React.FC<GitRepoGovernanceBarProps> = ({
  isAdmin,
  gitRepos,
  reposLoading,
  distinctSubsystems,
  subsystemFilter,
  onSubsystemFilterChange,
  selectedRepoId,
  selectedRepo,
  selectedBundleId,
  selectedBundle,
  syncDispatching,
  onSelectRepo,
  onSelectBundle,
  onOpenConflictDrawer,
  onOpenConsistencyDrawer,
  onOpenManageDrawer,
  onReNormalize,
  onTriggerSync,
}) => (
  <div className="pdoc-card pgit-repo-bar">
    <div className="pgit-toolbar-row">
      <div className="pgit-toolbar-group">
        {distinctSubsystems.length > 0 && (
          <select
            className="pgit-input"
            aria-label="筛选子系统"
            value={subsystemFilter}
            onChange={(e) => onSubsystemFilterChange(e.target.value)}
          >
            <option value="">全部含 Proto 子系统</option>
            {distinctSubsystems.map((sg) => (
              <option key={sg} value={sg}>
                {sg}
              </option>
            ))}
          </select>
        )}

        <label className="pgit-inline-field">
          <span>
            <FolderGit2 size={14} /> Git 仓库
          </span>
          <select
            className="pgit-input"
            aria-label="选择 Git 仓库"
            value={selectedRepoId ?? ''}
            disabled={reposLoading}
            onChange={(e) => onSelectRepo(e.target.value ? Number(e.target.value) : null)}
          >
            <option value="">全部 HAS_PROTO 启用仓 ({gitRepos.length})</option>
            {gitRepos.map((repo) => (
              <option key={repo.id} value={repo.id}>
                {repo.name} ({repo.service_group || repo.subsystem_slug || 'default'} · {repo.default_branch})
              </option>
            ))}
          </select>
        </label>

        {selectedRepo && (
          <div className="pdoc-meta-row">
            <span className="pdoc-pill">
              <GitBranch size={12} /> {selectedRepo.resolved_branch || selectedRepo.default_branch}
            </span>
            {selectedRepo.source_mode === 'PLATFORM_SHARED' && (
              <span className="code-badge code-badge-info">PLATFORM_SHARED</span>
            )}
            {selectedRepo.sync_strategy === 'LOCAL_CACHE_ONLY' && (
              <span className="code-badge code-badge-warning">LOCAL_CACHE_ONLY</span>
            )}
            {selectedRepo.is_stale && <span className="code-badge code-badge-danger">陈旧待同步</span>}
            {renderRepoSyncBadge(selectedRepo.last_sync_status)}
            {selectedRepo.last_sync_commit && (
              <code className="pgit-commit-pill" title={selectedRepo.last_sync_commit}>
                <GitCommitHorizontal size={12} /> {selectedRepo.last_sync_commit.slice(0, 7)}
              </code>
            )}
            {selectedRepo.has_credentials && selectedRepo.credential_hint && (
              <span className="pdoc-pill" title="AES-256-GCM 脱敏凭据指纹">
                凭据: <code>{selectedRepo.credential_hint}</code>
              </span>
            )}
          </div>
        )}
      </div>

      <div className="pdoc-meta-row">
        <button type="button" className="btn btn-secondary" onClick={onOpenConflictDrawer}>
          <Scale size={14} /> 冲突仲裁
        </button>

        {selectedRepo && (
          <button type="button" className="btn btn-secondary" onClick={onOpenConsistencyDrawer}>
            <ShieldCheck size={14} /> 远端 SHA256 对账
          </button>
        )}

        {isAdmin && selectedRepo && (
          <button type="button" className="btn btn-secondary" disabled={syncDispatching} onClick={onReNormalize}>
            <Sparkles size={14} /> 重跑清洗
          </button>
        )}

        {isAdmin && selectedRepo && (
          <button type="button" className="btn btn-secondary" disabled={syncDispatching} onClick={onTriggerSync}>
            <RefreshCw size={14} className={syncDispatching ? 'pgit-spin' : undefined} />
            {syncDispatching ? '派发中...' : '立即同步'}
          </button>
        )}

        {isAdmin && selectedRepo && (
          <button type="button" className="btn btn-secondary" onClick={onOpenManageDrawer}>
            <Settings2 size={14} /> 导出与治理配置
          </button>
        )}
      </div>
    </div>

    {selectedRepo && selectedRepo.bundles && selectedRepo.bundles.length > 0 && (
      <div className="pgit-bundle-strip">
        <span className="pgit-bundle-strip__label">
          <Layers size={13} /> Monorepo Bundles：
        </span>
        <button
          type="button"
          className={`code-pill-btn ${selectedBundleId === null ? 'code-pill-btn--active' : ''}`}
          onClick={() => onSelectBundle(null)}
        >
          全部 ({selectedRepo.bundles.length})
        </button>
        {selectedRepo.bundles.map((b) => (
          <button
            key={b.id}
            type="button"
            className={`code-pill-btn ${selectedBundleId === b.id ? 'code-pill-btn--active' : ''}`}
            onClick={() => onSelectBundle(b.id)}
            title={`${b.target_schema_name} (${b.subdir_path || '/'})`}
          >
            {b.bundle_name}
            <span className="pgit-bundle-chip-sub"> → {b.target_schema_name}</span>
          </button>
        ))}
        {selectedBundle && (
          <span className="pgit-muted">
            目录: <code>{selectedBundle.subdir_path || '/'}</code>
          </span>
        )}
      </div>
    )}
  </div>
);

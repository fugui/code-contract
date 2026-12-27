import React from 'react';
import { ExternalLink, Info, ShieldCheck } from 'lucide-react';
import { ModuleLink } from '../../../components/ModuleLink';
import type { GitRepoDTO, ProtoFileContentResponse, ProtoFileDTO } from '../../../types';

interface GitSourceFileHeaderProps {
  activeFileMeta: ProtoFileDTO | null;
  activeRepo: GitRepoDTO | null;
  contentData: ProtoFileContentResponse | null;
  breadcrumbInfo: { dirSegments: string[]; fileName: string };
  cleanRelDisplay: string;
  hasRawVariant: boolean;
  sourceStageMode: 'clean' | 'raw' | 'split';
  onSourceStageModeChange: (mode: 'clean' | 'raw' | 'split') => void;
  infoExpanded: boolean;
  onToggleInfo: () => void;
  readOnlyConsumer: boolean;
  pipelineGovernPath: string;
  onOpenConsistencyDrawer: () => void;
}

export const GitSourceFileHeader: React.FC<GitSourceFileHeaderProps> = ({
  activeFileMeta,
  activeRepo,
  contentData,
  breadcrumbInfo,
  cleanRelDisplay,
  hasRawVariant,
  sourceStageMode,
  onSourceStageModeChange,
  infoExpanded,
  onToggleInfo,
  readOnlyConsumer,
  pipelineGovernPath,
  onOpenConsistencyDrawer,
}) => (
  <>
    <div className="pgit-file-header">
      <div className="pgit-file-header__left">
        <div className="pgit-breadcrumb" title={activeFileMeta?.file_path || cleanRelDisplay}>
          {breadcrumbInfo.dirSegments.map((seg, idx) => (
            <React.Fragment key={`${seg}-${idx}`}>
              <span className="pgit-breadcrumb__seg">{seg}</span>
              <span className="pgit-breadcrumb__sep">/</span>
            </React.Fragment>
          ))}
          <strong className="pgit-breadcrumb__file">{breadcrumbInfo.fileName}</strong>
        </div>

        <div className="pgit-file-submeta">
          {activeFileMeta?.package_name && (
            <span className="pgit-file-pkg">package {activeFileMeta.package_name}</span>
          )}
          {activeFileMeta?.pipeline_status === 'QUARANTINED' && (
            <span className="code-badge code-badge-danger">QUARANTINED</span>
          )}
          {activeFileMeta?.is_deleted && <span className="code-badge code-badge-danger">已删除</span>}
          {activeFileMeta?.is_uservice_source && (
            <span className="code-badge code-badge-info" data-testid="badge-uservice-converted">
              uService 已转换
            </span>
          )}
          {(activeFileMeta?.auto_fix_count ?? 0) > 0 && (
            <span className="code-badge code-badge-success" data-testid="badge-r7-autofix">
              R7 自动修复 ({activeFileMeta?.auto_fix_count})
            </span>
          )}
          {activeFileMeta?.is_harvested_base && (
            <span className="code-badge code-badge-neutral" data-testid="badge-r4-harvested">
              R4 收割基座
            </span>
          )}
          {activeFileMeta?.is_external_copy && (
            <span className="code-badge code-badge-warning">外部副本</span>
          )}
        </div>
      </div>

      <div className="pgit-file-header__actions">
        <div className="code-tab-pills" role="group" aria-label="源码视图切换">
          <button
            type="button"
            className={`code-pill-btn ${sourceStageMode === 'clean' ? 'code-pill-btn--active' : ''}`}
            onClick={() => onSourceStageModeChange('clean')}
          >
            Clean
          </button>
          {hasRawVariant && (
            <>
              <button
                type="button"
                className={`code-pill-btn ${sourceStageMode === 'raw' ? 'code-pill-btn--active' : ''}`}
                onClick={() => onSourceStageModeChange('raw')}
              >
                Raw
              </button>
              <button
                type="button"
                className={`code-pill-btn ${sourceStageMode === 'split' ? 'code-pill-btn--active' : ''}`}
                onClick={() => onSourceStageModeChange('split')}
              >
                并排对比
              </button>
            </>
          )}
        </div>

        <button
          type="button"
          data-testid="pgit-file-info-toggle"
          aria-expanded={infoExpanded}
          className={`code-pill-btn ${infoExpanded ? 'code-pill-btn--active' : ''}`}
          onClick={onToggleInfo}
          title="展开或收起仓库溯源、路径映射与治理操作"
        >
          <Info size={13} /> 详情
        </button>
      </div>
    </div>

    {infoExpanded && (
      <div className="pgit-file-info-panel" data-testid="pgit-file-info-panel">
        <div className="pgit-file-info-grid">
          <div className="pgit-file-info-item">
            <span className="pgit-file-info-label">来源仓库</span>
            <span className="pgit-file-info-val">
              {activeRepo?.name || activeFileMeta?.git_repo_name || '—'}
              {activeRepo && (
                <>
                  {' · '}
                  {activeRepo.resolved_branch || activeRepo.default_branch}
                </>
              )}
            </span>
          </div>
          <div className="pgit-file-info-item">
            <span className="pgit-file-info-label">提交快照</span>
            <span className="pgit-file-info-val">
              {contentData?.version?.commit_sha ? (
                <code>{contentData.version.commit_sha.slice(0, 7)}</code>
              ) : (
                '—'
              )}
              {' · '}
              {contentData?.version?.author_name || '—'}
            </span>
          </div>
          <div className="pgit-file-info-item">
            <span className="pgit-file-info-label">变更摘要</span>
            <span className="pgit-file-info-val">
              {contentData?.version?.commit_message || contentData?.version?.summary || '—'}
            </span>
          </div>
          <div className="pgit-file-info-item">
            <span className="pgit-file-info-label">路径映射</span>
            <span className="pgit-file-info-val">
              <code>{activeFileMeta?.repo_file_path || activeFileMeta?.file_path || '—'}</code>
              {cleanRelDisplay &&
                activeFileMeta?.repo_file_path &&
                cleanRelDisplay !== activeFileMeta.repo_file_path && (
                  <>
                    {' → '}
                    <code>{cleanRelDisplay}</code>
                  </>
                )}
            </span>
          </div>
          <div className="pgit-file-info-item">
            <span className="pgit-file-info-label">规范化状态</span>
            <span className="pgit-file-info-val">
              {activeFileMeta?.pipeline_status || 'NORMALIZED'}
              {activeFileMeta?.normalizer_version ? ` (${activeFileMeta.normalizer_version})` : ''}
            </span>
          </div>
          {activeRepo && (activeRepo.bundles?.length ?? 0) > 1 && (
            <div className="pgit-file-info-item">
              <span className="pgit-file-info-label">所属 Bundle</span>
              <span className="pgit-file-info-val">
                {activeFileMeta?.bundle_name || 'default'} → {activeFileMeta?.target_schema_name}
              </span>
            </div>
          )}
        </div>

        <div className="pgit-file-info-actions">
          <span className="pgit-muted">只读权威快照 · Git-Only SSOT</span>
          <div className="pdoc-meta-row">
            {activeRepo && (
              <button
                type="button"
                className="btn btn-secondary btn-xs"
                onClick={onOpenConsistencyDrawer}
              >
                <ShieldCheck size={13} /> 远端 SHA256 对账
              </button>
            )}
            {readOnlyConsumer && (
              <ModuleLink to={pipelineGovernPath} className="btn btn-secondary btn-xs">
                前往契约入库 <ExternalLink size={12} />
              </ModuleLink>
            )}
          </div>
        </div>
      </div>
    )}
  </>
);

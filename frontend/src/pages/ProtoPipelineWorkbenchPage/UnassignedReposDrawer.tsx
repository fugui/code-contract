import React, { useCallback, useEffect, useRef, useState } from 'react';
import { ExternalLink, FolderGit2, RefreshCw, Search } from 'lucide-react';
import { Drawer, EmptyState, Pagination } from '@code/common';
import * as schemaApi from '../../api/schema';
import { useToast } from '../../utils/toast';
import type { GitRepoDTO } from '../../types';

export interface UnassignedReposDrawerContentProps {
  onAlignedRefresh?: () => Promise<void> | void;
  initialRepos?: GitRepoDTO[];
  initialTotal?: number;
}

function renderRepoProtoStatusBadge(status?: string) {
  switch (status) {
    case 'HAS_PROTO':
      return <span className="code-badge code-badge-success">含 Proto</span>;
    case 'NO_PROTO':
      return <span className="code-badge code-badge-neutral">无 Proto</span>;
    case 'NO_LOCAL_CACHE':
      return <span className="code-badge code-badge-warning">本地未缓存</span>;
    case 'SYNC_FAILED':
      return <span className="code-badge code-badge-danger">同步失败</span>;
    case 'EXCLUDED':
      return <span className="code-badge code-badge-neutral">已停用</span>;
    default:
      return <span className="code-badge code-badge-info">待扫描</span>;
  }
}

export const UnassignedReposDrawerContent: React.FC<UnassignedReposDrawerContentProps> = ({
  onAlignedRefresh,
  initialRepos,
  initialTotal,
}) => {
  const toast = useToast();
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(25);
  const [repos, setRepos] = useState<GitRepoDTO[]>(initialRepos ?? []);
  const [total, setTotal] = useState<number>(initialTotal ?? (initialRepos?.length ?? 0));
  const [loading, setLoading] = useState<boolean>(initialRepos === undefined);
  const [realigning, setRealigning] = useState(false);
  const [searchInput, setSearchInput] = useState('');
  const [searchText, setSearchText] = useState('');
  const skipInitialFetchRef = useRef(initialRepos !== undefined);

  const loadUnassignedRepos = useCallback(async () => {
    setLoading(true);
    try {
      const resp = await schemaApi.listGitRepos({
        unassigned: true,
        search: searchText || undefined,
        page,
        page_size: pageSize,
      });
      setRepos(resp.items ?? []);
      setTotal(resp.total ?? 0);
    } catch (err) {
      toast.error((err as Error).message || '加载未归属子系统的 Git 仓库失败');
    } finally {
      setLoading(false);
    }
  }, [page, pageSize, searchText, toast]);

  useEffect(() => {
    if (skipInitialFetchRef.current) {
      skipInitialFetchRef.current = false;
      return;
    }
    void loadUnassignedRepos();
  }, [loadUnassignedRepos]);

  const handleRealignAndRefresh = async () => {
    setRealigning(true);
    try {
      await schemaApi.getGitReposSyncSummary(true);
      if (page !== 1) {
        setPage(1);
      } else {
        await loadUnassignedRepos();
      }
      await onAlignedRefresh?.();
      toast.success('已完成平台仓库归属对齐并刷新');
    } catch (err) {
      toast.error((err as Error).message || '重新对齐平台仓库归属失败');
    } finally {
      setRealigning(false);
    }
  };

  return (
    <div className="ppipe-unassigned-drawer-stack" data-testid="unassigned-repos-drawer-content">
      <div className="ppipe-alert">
        <span>
          在 CodeBench 中为仓库绑定「所属子系统」后，点击右侧「重新对齐并刷新」即可重新同步归属状态并从本清单移除。
        </span>
      </div>

      <div className="ppipe-ledger-toolbar">
        <form
          className="ppipe-search-form"
          onSubmit={(e) => {
            e.preventDefault();
            setSearchText(searchInput.trim());
            setPage(1);
          }}
        >
          <input
            type="text"
            className="pgit-input"
            placeholder="搜索仓库名 / 地址..."
            aria-label="搜索未归属仓库"
            value={searchInput}
            onChange={(e) => setSearchInput(e.target.value)}
          />
          <button type="submit" className="btn btn-secondary btn-sm">
            <Search size={13} /> 筛选
          </button>
        </form>

        <div className="ppipe-actions-row">
          <button
            type="button"
            className="btn btn-secondary btn-sm"
            data-testid="unassigned-repos-realign-btn"
            disabled={realigning || loading}
            onClick={() => void handleRealignAndRefresh()}
          >
            <RefreshCw size={13} /> {realigning ? '对齐中...' : '重新对齐并刷新'}
          </button>
          <a
            href="/admin/teams/repositories"
            target="_blank"
            rel="noreferrer"
            className="btn btn-secondary btn-sm"
            data-testid="drawer-goto-codebench-repos-link"
          >
            前往 CodeBench 仓库管理 <ExternalLink size={13} />
          </a>
        </div>
      </div>

      {!loading && repos.length === 0 ? (
        <EmptyState
          compact
          title="暂无未归属子系统/产品的 Git 仓库"
          description="平台活跃代码仓均已绑定至对应子系统与产品。"
        />
      ) : (
        <div className="ppipe-table-wrap">
          <table className="ppipe-table" data-testid="unassigned-repos-table">
            <thead>
              <tr>
                <th>仓库信息</th>
                <th>部门 / 负责人 / 原分组</th>
                <th>Proto 状态</th>
                <th>操作</th>
              </tr>
            </thead>
            <tbody>
              {loading ? (
                <tr>
                  <td colSpan={4} style={{ textAlign: 'center', color: 'var(--color-text-secondary)' }}>
                    正在加载未归属仓库清单...
                  </td>
                </tr>
              ) : (
                repos.map((repo) => (
                  <tr key={repo.id}>
                    <td>
                      <div className="ppipe-unassigned-repo-name">
                        <FolderGit2 size={14} />
                        <strong>{repo.name}</strong>
                        <span className="code-badge code-badge-neutral">
                          Platform #{repo.platform_repo_id}
                        </span>
                      </div>
                      <div className="ppipe-unassigned-repo-meta">
                        <code className="ppipe-unassigned-repo-url" title={repo.repo_url}>
                          {repo.repo_url}
                        </code>
                        <span>
                          分支: <code>{repo.resolved_branch || repo.default_branch || '-'}</code>
                        </span>
                      </div>
                    </td>
                    <td>
                      <div className="ppipe-unassigned-owner-col">
                        <span>部门: {repo.department_name || '-'}</span>
                        <span>负责人: {repo.owner_name || '-'}</span>
                        {repo.service_group && (
                          <span className="code-badge code-badge-info">
                            原分组: {repo.service_group}
                          </span>
                        )}
                      </div>
                    </td>
                    <td>{renderRepoProtoStatusBadge(repo.proto_status)}</td>
                    <td>
                      <a
                        href={
                          repo.platform_repo_id > 0
                            ? `/admin/teams/repositories?repo_id=${repo.platform_repo_id}`
                            : '/admin/teams/repositories'
                        }
                        target="_blank"
                        rel="noreferrer"
                        className="btn btn-primary btn-xs"
                        data-testid={`unassigned-repo-codebench-link-${repo.platform_repo_id}`}
                      >
                        去 CodeBench 维护 <ExternalLink size={12} />
                      </a>
                    </td>
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </div>
      )}

      {total > 0 && (
        <div className="ppipe-pagination-wrap">
          <Pagination
            page={page}
            pageSize={pageSize}
            totalItems={total}
            onPageChange={setPage}
            onPageSizeChange={(ps) => {
              setPageSize(ps);
              setPage(1);
            }}
            pageSizeOptions={[15, 25, 50, 100]}
          />
        </div>
      )}
    </div>
  );
};

export interface UnassignedReposDrawerProps {
  open: boolean;
  onClose: () => void;
  onAlignedRefresh?: () => Promise<void> | void;
}

export const UnassignedReposDrawer: React.FC<UnassignedReposDrawerProps> = ({
  open,
  onClose,
  onAlignedRefresh,
}) => {
  return (
    <Drawer
      open={open}
      onClose={onClose}
      title="未归属子系统/产品的 Git 仓库"
      subtitle="以下平台仓库尚未绑定所属子系统（subsystem_id IS NULL），因此不会进入当前产品的 Proto 同步流水线。"
      width={880}
    >
      {open && <UnassignedReposDrawerContent onAlignedRefresh={onAlignedRefresh} />}
    </Drawer>
  );
};

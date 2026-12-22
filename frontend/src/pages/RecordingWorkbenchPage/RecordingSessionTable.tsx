import React, { useState } from 'react';
import { Bug, Network, RotateCcw, Share2, Trash2, Zap, type LucideIcon } from 'lucide-react';
import { Modal, Pagination } from '@code/common';
import { ModuleLink } from '../../components/ModuleLink';
import type { FilteredNoiseEntry, RecordingSession } from '../../types';

function parseFilteredNoiseSummary(raw: unknown): FilteredNoiseEntry[] {
  if (!raw) return [];
  if (Array.isArray(raw)) return raw as FilteredNoiseEntry[];
  if (typeof raw === 'string') {
    const trimmed = raw.trim();
    if (!trimmed || trimmed === '[]') return [];
    try {
      const parsed = JSON.parse(trimmed);
      return Array.isArray(parsed) ? (parsed as FilteredNoiseEntry[]) : [];
    } catch {
      return [];
    }
  }
  return [];
}

const callChainPath = (sessionId: string) => `/call-chains?session_id=${encodeURIComponent(sessionId)}`;

interface SessionNavAction {
  key: string;
  label: string;
  Icon: LucideIcon;
  buildPath: (sessionId: string) => string;
}

/** 快捷工作流跳转动作（图标 + Tips），路径为模块内相对路径，渲染时经 ModuleLink 统一解析 */
const navActions: SessionNavAction[] = [
  { key: 'call-chains', label: '进入调用链分析', Icon: Bug, buildPath: callChainPath },
  {
    key: 'replay',
    label: '发起调用重放',
    Icon: RotateCcw,
    buildPath: (id) => `/replay?session_id=${encodeURIComponent(id)}&auto_create=1`,
  },
  {
    key: 'topology',
    label: '架构拓扑验证',
    Icon: Network,
    buildPath: (id) => `/topology?session_id=${encodeURIComponent(id)}`,
  },
];

export interface RecordingSessionTableProps {
  sessions: RecordingSession[];
  total: number;
  page: number;
  pageSize: number;
  onPageChange: (page: number) => void;
  onPageSizeChange: (pageSize: number) => void;
  scopeFilter: string;
  onScopeFilterChange: (scope: string) => void;
  search: string;
  onSearchChange: (search: string) => void;
  currentUserId?: number;
  isAdmin: boolean;
  onPublish: (sessionId: string) => Promise<void>;
  onDelete: (sessionId: string) => Promise<void>;
  onInspectEvents?: (session: RecordingSession, tab?: 'contract' | 'observation') => void;
  loading?: boolean;
}

export const RecordingSessionTable: React.FC<RecordingSessionTableProps> = ({
  sessions,
  total,
  page,
  pageSize,
  onPageChange,
  onPageSizeChange,
  scopeFilter,
  onScopeFilterChange,
  search,
  onSearchChange,
  currentUserId,
  isAdmin,
  onPublish,
  onDelete,
  onInspectEvents,
  loading = false,
}) => {
  const [deleteModalSession, setDeleteModalSession] = useState<RecordingSession | null>(null);
  const [deleting, setDeleting] = useState(false);

  const confirmDelete = async () => {
    if (!deleteModalSession) return;
    setDeleting(true);
    try {
      await onDelete(deleteModalSession.id);
      setDeleteModalSession(null);
    } finally {
      setDeleting(false);
    }
  };

  return (
    <div className="code-recording-ledger code-page-main-card" data-testid="recording-session-table">
      {/* 顶部过滤工具条 */}
      <div className="code-pane-header code-page-toolbar">
        <div className="code-scope-tabs">
          <button
            type="button"
            className={`code-scope-tab ${scopeFilter === '' ? 'code-scope-tab--active' : ''}`}
            onClick={() => onScopeFilterChange('')}
          >
            全部素材
          </button>
          <button
            type="button"
            className={`code-scope-tab ${scopeFilter === 'SHARED' ? 'code-scope-tab--active' : ''}`}
            onClick={() => onScopeFilterChange('SHARED')}
          >
            团队共享 (SHARED)
          </button>
          <button
            type="button"
            className={`code-scope-tab ${scopeFilter === 'PRIVATE' ? 'code-scope-tab--active' : ''}`}
            onClick={() => onScopeFilterChange('PRIVATE')}
          >
            个人调试 (PRIVATE)
          </button>
        </div>

        <div className="code-filter-search">
          <input
            type="text"
            className="code-input code-input--sm"
            placeholder="搜索批次名称或流水号..."
            value={search}
            onChange={(e) => onSearchChange(e.target.value)}
          />
        </div>
      </div>

      {/* 台账数据表格 */}
      <div className="code-table-wrapper code-page-main-card code-mt-sm">
        {loading ? (
          <div className="code-page-state">正在加载录制素材台账...</div>
        ) : (
          <table className="code-table">
            <thead>
              <tr>
                <th>批次流水号</th>
                <th>批次名称</th>
                <th>作用域</th>
                <th>状态</th>
                <th>捕获帧数</th>
                <th>归属人</th>
                <th>创建时间</th>
                <th>快捷工作流操作</th>
              </tr>
            </thead>
            <tbody>
              {sessions.length === 0 ? (
                <tr>
                  <td colSpan={8} className="code-text-center code-text-muted code-p-md">
                    暂无符合条件的录制素材
                  </td>
                </tr>
              ) : (
                sessions.map((sess) => {
                  const isOwner = Boolean(
                    currentUserId && sess.owner_id && String(currentUserId) === String(sess.owner_id)
                  );
                  const canPublish =
                    sess.scope === 'PRIVATE' &&
                    (isOwner || isAdmin) &&
                    (sess.status === 'COMPLETED' || sess.status === 'COMPLETED_BY_LIMIT');
                  const canDelete = isAdmin || (sess.scope === 'PRIVATE' && isOwner);

                  return (
                    <tr key={sess.id} data-testid={`session-row-${sess.id}`}>
                      <td>
                        <ModuleLink
                          to={callChainPath(sess.id)}
                          className="code-session-no-link"
                          title="进入该批次录制数据流"
                          data-testid={`session-no-link-${sess.id}`}
                        >
                          {sess.session_no}
                        </ModuleLink>
                      </td>
                      <td>
                        <ModuleLink to={`/record?session_id=${sess.id}`}><strong>{sess.name}</strong></ModuleLink>
                        {sess.description && (
                          <div className="code-text-xs code-text-muted">{sess.description}</div>
                        )}
                      </td>
                      <td>
                        <span
                          className={`code-badge ${
                            sess.scope === 'SHARED' ? 'code-badge--primary' : 'code-badge--secondary'
                          }`}
                        >
                          {sess.scope}
                        </span>
                      </td>
                      <td>
                        <span
                          className={`code-status-tag code-status-tag--${sess.status.toLowerCase()}`}
                        >
                          {sess.status}
                        </span>
                      </td>
                      <td className="code-font-mono">
                        <div>{sess.captured_frames} 帧</div>
                        {sess.captured_event_count !== undefined && sess.captured_event_count > 0 && (
                          <div style={{ marginTop: '2px' }}>
                            {onInspectEvents ? (
                              <button
                                type="button"
                                className="code-badge code-badge--info"
                                style={{ cursor: 'pointer', border: 'none' }}
                                onClick={() => onInspectEvents(sess, 'contract')}
                                data-testid={`session-event-count-${sess.id}`}
                              >
                                {`⚡ ${sess.captured_event_count} 条契约事件`}
                              </button>
                            ) : (
                              <span className="code-badge code-badge--info" data-testid={`session-event-count-${sess.id}`}>
                                {`⚡ ${sess.captured_event_count} 条契约事件`}
                              </span>
                            )}
                          </div>
                        )}
                        {sess.observed_event_count !== undefined && sess.observed_event_count > 0 && (
                          <div style={{ marginTop: '2px' }}>
                            {onInspectEvents ? (
                              <button
                                type="button"
                                className="code-badge code-badge--secondary"
                                style={{ cursor: 'pointer', border: 'none' }}
                                onClick={() => onInspectEvents(sess, 'observation')}
                                data-testid={`session-obs-count-${sess.id}`}
                              >
                                {`👁️ ${sess.observed_event_count} 条观测记录`}
                              </button>
                            ) : (
                              <span className="code-badge code-badge--secondary" data-testid={`session-obs-count-${sess.id}`}>
                                {`👁️ ${sess.observed_event_count} 条观测记录`}
                              </span>
                            )}
                          </div>
                        )}
                        {sess.filtered_noise_frames !== undefined && sess.filtered_noise_frames > 0 && (
                          <div className="code-text-xs code-text-muted" data-testid={`session-filtered-noise-${sess.id}`}>
                            {`🔇 已源头过滤 ${sess.filtered_noise_frames} 帧`}
                          </div>
                        )}
                        {(() => {
                          const syncEgress = parseFilteredNoiseSummary(sess.filtered_noise_summary).filter(
                            (entry) => entry.direction === 'EGRESS' && entry.req_type !== 'ONEWAY'
                          );
                          if (syncEgress.length === 0) return null;
                          const totalFiltered = syncEgress.reduce((sum, e) => sum + (e.count || 0), 0);
                          const svcNames = Array.from(new Set(syncEgress.map((e) => e.service_name))).slice(0, 3).join(', ');
                          return (
                            <div
                              className="code-text-xs"
                              style={{ color: 'var(--color-warning, #b45309)', marginTop: '2px' }}
                              data-testid={`session-filtered-sync-egress-${sess.id}`}
                              title="以下同步出站调用在录制时被噪音规则过滤，未保留桩数据，重放时若被测进程发起对应请求可能触发 MOCK_MISS"
                            >
                              {`含 ${totalFiltered} 条已过滤同步 EGRESS (${svcNames}${syncEgress.length > 3 ? ' 等' : ''})，重放可能 MOCK_MISS`}
                            </div>
                          );
                        })()}
                      </td>
                      <td>{sess.owner_name || `用户#${sess.owner_id ?? '-'}`}</td>
                      <td className="code-text-xs code-font-mono">
                        {sess.created_at ? new Date(sess.created_at).toLocaleString() : '-'}
                      </td>
                      <td>
                        <div className="code-icon-actions">
                          {navActions.map(({ key, label, Icon, buildPath }) => (
                            <ModuleLink
                              key={key}
                              to={buildPath(sess.id)}
                              className="code-icon-action"
                              data-tip={label}
                              aria-label={label}
                              data-testid={`action-${key}-${sess.id}`}
                            >
                              <Icon size={15} />
                            </ModuleLink>
                          ))}
                          {onInspectEvents && (
                            <button
                              type="button"
                              className="code-icon-action"
                              onClick={() => onInspectEvents(sess)}
                              data-tip="查看契约事件与对账"
                              aria-label="查看契约事件与对账"
                              data-testid={`action-events-${sess.id}`}
                            >
                              <Zap size={15} />
                            </button>
                          )}
                          {canPublish && (
                            <button
                              type="button"
                              className="code-icon-action code-icon-action--warning"
                              onClick={() => void onPublish(sess.id)}
                              data-tip="发布为团队共享素材"
                              aria-label="发布为团队共享素材"
                              data-testid={`action-publish-${sess.id}`}
                            >
                              <Share2 size={15} />
                            </button>
                          )}
                          {canDelete && (
                            <button
                              type="button"
                              className="code-icon-action code-icon-action--danger"
                              onClick={() => setDeleteModalSession(sess)}
                              data-tip="删除此录制批次"
                              aria-label="删除此录制批次"
                              data-testid={`action-delete-${sess.id}`}
                            >
                              <Trash2 size={15} />
                            </button>
                          )}
                        </div>
                      </td>
                    </tr>
                  );
                })
              )}
            </tbody>
          </table>
        )}
      </div>

      {/* 分页栏 */}
      <div className="code-page-pagination">
        <Pagination
          totalItems={total}
          page={page}
          pageSize={pageSize}
          onPageChange={onPageChange}
          onPageSizeChange={onPageSizeChange}
        />
      </div>

      {/* 自定义删除确认模态框（防误触，零原生 alert/confirm） */}
      {deleteModalSession && (
        <Modal
          open={Boolean(deleteModalSession)}
          onClose={() => setDeleteModalSession(null)}
          title="删除录制素材批次确认"
          width="sm"
          footer={
            <div className="code-modal-footer">
              <button
                type="button"
                className="code-btn code-btn--secondary"
                onClick={() => setDeleteModalSession(null)}
                disabled={deleting}
              >
                取消
              </button>
              <button
                type="button"
                className="code-btn code-btn--danger"
                disabled={deleting}
                onClick={() => void confirmDelete()}
                data-testid="btn-confirm-delete-session"
              >
                {deleting ? '删除中...' : '确认彻底删除'}
              </button>
            </div>
          }
        >
          <div className="code-p-md" data-testid="delete-confirm-dialog">
            <p>
              确定要删除录制批次 <strong>{deleteModalSession.name}</strong> (
              <code>{deleteModalSession.session_no}</code>) 吗？
            </p>
            <p className="code-color-danger code-text-sm code-mt-xs">
              ⚠ 警告：此操作将级联清理该批次下的所有往返物理RPC 记录，且不可撤销！
            </p>
          </div>
        </Modal>
      )}
    </div>
  );
};

export default RecordingSessionTable;


import React, { useState } from 'react';
import { Drawer, Pagination, useConfirm } from '@code/common';
import { GitCompare, Pin, PinOff, Trash2 } from 'lucide-react';
import type {
  Agent,
  DiscoveryDiffKind,
  DiscoverySnapshotDiffDTO,
  DiscoverySnapshotSummaryDTO,
} from '../../types';

export interface DiscoverySnapshotDiffDrawerProps {
  open: boolean;
  onClose: () => void;
  agent: Agent | null;
  allAgents: Agent[];
  snapshots: DiscoverySnapshotSummaryDTO[];
  snapshotsTotal: number;
  page: number;
  pageSize: number;
  onPageChange: (page: number) => void;
  onPageSizeChange: (pageSize: number) => void;
  loadingSnapshots: boolean;
  diffResult: DiscoverySnapshotDiffDTO | null;
  loadingDiff: boolean;
  diffLeftId: string;
  diffRightId: string;
  diffLiveAgentId: string;
  onChangeDiffTargets: (next: {
    leftId?: string;
    rightId?: string;
    liveAgentId?: string;
  }) => void;
  onRunDiff: () => void;
  onUpdateSnapshot: (id: number, data: { label?: string; is_pinned?: boolean }) => Promise<void>;
  onDeleteSnapshot: (id: number) => Promise<void>;
  selectedCsgAddr?: string;
  snapshotEnvScope?: 'all' | 'current';
  onChangeSnapshotEnvScope?: (scope: 'all' | 'current') => void;
  initialGroupByEnv?: boolean;
}

const DIFF_KIND_META: Record<DiscoveryDiffKind, { label: string; cls: string }> = {
  ADDED_PROCESS: { label: '新增进程', cls: 'discovery-pill--success' },
  REMOVED_PROCESS: { label: '移除进程', cls: 'discovery-pill--danger' },
  ADDED_SERVICE: { label: '新增服务', cls: 'discovery-pill--success' },
  REMOVED_SERVICE: { label: '下线服务', cls: 'discovery-pill--danger' },
  TRANSPORT_CHANGED: { label: '制式变更', cls: 'discovery-pill--warning' },
  ADDED_SUBSCRIPTION: { label: '新增订阅', cls: 'discovery-pill--info' },
  REMOVED_SUBSCRIPTION: { label: '移除订阅', cls: 'discovery-pill--warning' },
  PROVIDER_KIND_CHANGED: { label: '提供方变更', cls: 'discovery-pill--primary' },
};

export const DiscoverySnapshotDiffDrawer: React.FC<DiscoverySnapshotDiffDrawerProps> = ({
  open,
  onClose,
  agent,
  allAgents,
  snapshots,
  snapshotsTotal,
  page,
  pageSize,
  onPageChange,
  onPageSizeChange,
  loadingSnapshots,
  diffResult,
  loadingDiff,
  diffLeftId,
  diffRightId,
  diffLiveAgentId,
  onChangeDiffTargets,
  onRunDiff,
  onUpdateSnapshot,
  onDeleteSnapshot,
  selectedCsgAddr,
  snapshotEnvScope = 'all',
  onChangeSnapshotEnvScope,
  initialGroupByEnv = true,
}) => {
  const confirmDialog = useConfirm();
  const [activeTab, setActiveTab] = useState<'timeline' | 'diff'>(
    diffResult || diffLeftId ? 'diff' : 'timeline'
  );
  const [groupByEnv, setGroupByEnv] = useState<boolean>(initialGroupByEnv);
  const [editingId, setEditingId] = useState<number | null>(null);
  const [editingLabel, setEditingLabel] = useState('');

  const safeSnapshots = snapshots ?? [];
  const diffItems = diffResult?.items ?? [];

  const envGroups: Array<{ key: string; label: string; items: DiscoverySnapshotSummaryDTO[] }> = [];
  if (groupByEnv) {
    const groupMap = new Map<string, DiscoverySnapshotSummaryDTO[]>();
    for (const snap of safeSnapshots) {
      const k = (snap.csg_addr || '').trim() || '未指定环境';
      const arr = groupMap.get(k);
      if (arr) {
        arr.push(snap);
      } else {
        groupMap.set(k, [snap]);
      }
    }
    groupMap.forEach((items, key) => {
      envGroups.push({
        key,
        label: key === '未指定环境' ? '未指定环境 (传统快照)' : key,
        items,
      });
    });
  }

  const renderSnapshotCard = (snap: DiscoverySnapshotSummaryDTO) => (
    <div
      key={snap.id}
      data-testid={`discovery-snapshot-card-${snap.id}`}
      className={`discovery-snapshot-card ${
        snap.is_pinned ? 'discovery-snapshot-card--pinned' : ''
      }`}
    >
      <div className="discovery-snapshot-header">
        <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
          <strong className="discovery-mono">#{snap.id}</strong>
          <span className="discovery-pill discovery-pill--neutral">
            {snap.trigger_mode}
          </span>
          <span className="discovery-pill discovery-pill--info">
            {snap.csg_addr || '默认环境'}
          </span>
          {snap.is_pinned && (
            <span className="discovery-pill discovery-pill--primary">置顶基线</span>
          )}
          {editingId === snap.id ? (
            <div style={{ display: 'inline-flex', gap: 6 }}>
              <input
                type="text"
                className="code-input"
                style={{ height: 28, fontSize: 12 }}
                value={editingLabel}
                onChange={(e) => setEditingLabel(e.target.value)}
              />
              <button
                type="button"
                className="code-btn code-btn--primary code-btn--xs"
                onClick={() => {
                  void onUpdateSnapshot(snap.id, { label: editingLabel }).then(
                    () => setEditingId(null)
                  );
                }}
              >
                保存
              </button>
            </div>
          ) : (
            <span>{snap.label || '未命名快照'}</span>
          )}
        </div>

        <div className="discovery-snapshot-actions">
          <button
            type="button"
            className="code-btn code-btn--secondary code-btn--xs"
            onClick={() => {
              onChangeDiffTargets({
                leftId: String(snap.id),
                liveAgentId: agent ? String(agent.id) : '',
                rightId: '',
              });
              setActiveTab('diff');
            }}
          >
            对比实时态
          </button>
          <button
            type="button"
            className="code-btn code-btn--secondary code-btn--xs"
            onClick={() => {
              setEditingId(snap.id);
              setEditingLabel(snap.label);
            }}
          >
            标签
          </button>
          <button
            type="button"
            className="code-btn code-btn--secondary code-btn--xs"
            onClick={() =>
              void onUpdateSnapshot(snap.id, { is_pinned: !snap.is_pinned })
            }
          >
            {snap.is_pinned ? <PinOff size={12} /> : <Pin size={12} />}
            <span>{snap.is_pinned ? '取消置顶' : '置顶'}</span>
          </button>
          <button
            type="button"
            className="code-btn code-btn--danger code-btn--xs"
            disabled={snap.is_pinned}
            title={snap.is_pinned ? '置顶快照需先取消置顶才可删除' : '删除快照'}
            onClick={() => void handleDelete(snap)}
          >
            <Trash2 size={12} />
          </button>
        </div>
      </div>

      <div
        style={{
          display: 'flex',
          flexWrap: 'wrap',
          gap: 12,
          fontSize: 12,
          color: 'var(--color-text-secondary)',
        }}
      >
        <span>进程 {snap.summary?.process_count ?? 0}</span>
        <span>服务 {snap.summary?.total_services ?? 0}</span>
        <span>订阅 {snap.summary?.total_subscriptions ?? 0}</span>
        <span className="discovery-mono">
          hash: {snap.content_hash.slice(0, 12)}
        </span>
        <span>采集: {snap.captured_at}</span>
      </div>
    </div>
  );

  const handleDelete = async (snap: DiscoverySnapshotSummaryDTO) => {
    const ok = await confirmDialog({
      title: '删除现网发现快照',
      content: `确定删除快照 #${snap.id}${snap.label ? `（${snap.label}）` : ''}？此操作不可撤销。`,
      confirmText: '确认删除',
      type: 'danger',
    });
    if (ok) {
      await onDeleteSnapshot(snap.id);
    }
  };

  return (
    <Drawer
      open={open}
      onClose={onClose}
      title="现网发现快照时间线与双模 Diff"
      subtitle={agent ? `当前环境: ${agent.name}` : undefined}
      width="lg"
      testId="discovery-snapshot-diff-drawer"
    >
      <div className="discovery-drawer-body">
        <div className="discovery-tabs" role="tablist">
          <button
            type="button"
            role="tab"
            aria-selected={activeTab === 'timeline'}
            data-testid="discovery-drawer-tab-timeline"
            className={`discovery-tab ${
              activeTab === 'timeline' ? 'discovery-tab--active' : ''
            }`}
            onClick={() => setActiveTab('timeline')}
          >
            快照时间线 ({snapshotsTotal})
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={activeTab === 'diff'}
            data-testid="discovery-drawer-tab-diff"
            className={`discovery-tab ${activeTab === 'diff' ? 'discovery-tab--active' : ''}`}
            onClick={() => setActiveTab('diff')}
          >
            <GitCompare size={13} />
            <span>双模 Diff 对比</span>
          </button>
        </div>

        {activeTab === 'timeline' ? (
          <>
            <div
              style={{
                display: 'flex',
                justifyContent: 'space-between',
                alignItems: 'center',
                gap: 8,
                flexWrap: 'wrap',
                marginBottom: 8,
              }}
            >
              <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap' }}>
                {onChangeSnapshotEnvScope && (
                  <>
                    <button
                      type="button"
                      data-testid="snapshot-scope-all"
                      className={`code-btn code-btn--xs ${
                        snapshotEnvScope === 'all' ? 'code-btn--primary' : 'code-btn--secondary'
                      }`}
                      onClick={() => onChangeSnapshotEnvScope('all')}
                    >
                      全部环境
                    </button>
                    <button
                      type="button"
                      data-testid="snapshot-scope-current"
                      disabled={!selectedCsgAddr}
                      className={`code-btn code-btn--xs ${
                        snapshotEnvScope === 'current' ? 'code-btn--primary' : 'code-btn--secondary'
                      }`}
                      onClick={() => onChangeSnapshotEnvScope('current')}
                    >
                      仅当前环境{selectedCsgAddr ? ` (${selectedCsgAddr})` : ''}
                    </button>
                  </>
                )}
              </div>
              <button
                type="button"
                data-testid="snapshot-group-toggle"
                className="code-btn code-btn--secondary code-btn--xs"
                onClick={() => setGroupByEnv((prev) => !prev)}
              >
                {groupByEnv ? '切换平铺列表' : '按环境分组展示'}
              </button>
            </div>

            {loadingSnapshots ? (
              <div className="discovery-empty">正在加载快照时间线...</div>
            ) : safeSnapshots.length === 0 ? (
              <div className="discovery-empty">当前环境暂无持久化快照</div>
            ) : (
              <div style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
                {groupByEnv ? (
                  envGroups.map((grp) => {
                    const pinnedInGroup = grp.items.filter((i) => i.is_pinned).length;
                    return (
                      <div
                        key={grp.key}
                        data-testid={`snapshot-env-group-${grp.key}`}
                        style={{
                          display: 'flex',
                          flexDirection: 'column',
                          gap: 8,
                          padding: 10,
                          borderRadius: 6,
                          border: '1px solid var(--color-border)',
                          backgroundColor: 'var(--color-bg-secondary)',
                        }}
                      >
                        <div
                          style={{
                            display: 'flex',
                            justifyContent: 'space-between',
                            alignItems: 'center',
                            gap: 8,
                            flexWrap: 'wrap',
                            fontSize: 12,
                          }}
                        >
                          <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
                            <span className="discovery-pill discovery-pill--primary">
                              环境: {grp.label}
                            </span>
                            <span style={{ color: 'var(--color-text-secondary)' }}>
                              {grp.items.length} 条快照
                              {pinnedInGroup > 0 ? ` · ${pinnedInGroup} 条置顶` : ''}
                            </span>
                          </div>
                        </div>
                        {grp.items.map(renderSnapshotCard)}
                      </div>
                    );
                  })
                ) : (
                  safeSnapshots.map(renderSnapshotCard)
                )}

                <Pagination
                  totalItems={snapshotsTotal}
                  page={page}
                  pageSize={pageSize}
                  onPageChange={onPageChange}
                  onPageSizeChange={onPageSizeChange}
                />
              </div>
            )}
          </>
        ) : (
          <div style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
            <div className="discovery-diff-controls">
              <div style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
                <label style={{ fontSize: 12, fontWeight: 600 }}>左侧基线快照:</label>
                <select
                  aria-label="左侧基线快照"
                  className="discovery-select"
                  value={diffLeftId}
                  onChange={(e) => onChangeDiffTargets({ leftId: e.target.value })}
                >
                  <option value="">请选择快照...</option>
                  {safeSnapshots.map((s) => (
                    <option key={s.id} value={String(s.id)}>
                      #{s.id} · {s.label || s.trigger_mode} ({s.captured_at})
                    </option>
                  ))}
                </select>
              </div>

              <div style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
                <label style={{ fontSize: 12, fontWeight: 600 }}>右侧对比快照 (时间轴):</label>
                <select
                  aria-label="右侧对比快照"
                  className="discovery-select"
                  value={diffRightId}
                  onChange={(e) =>
                    onChangeDiffTargets({ rightId: e.target.value, liveAgentId: '' })
                  }
                >
                  <option value="">不使用快照（改用右侧实时环境）</option>
                  {safeSnapshots.map((s) => (
                    <option key={s.id} value={String(s.id)}>
                      #{s.id} · {s.label || s.trigger_mode} ({s.captured_at})
                    </option>
                  ))}
                </select>
              </div>

              <div style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
                <label style={{ fontSize: 12, fontWeight: 600 }}>或右侧实时环境 (跨环境):</label>
                <select
                  aria-label="右侧实时环境"
                  className="discovery-select"
                  value={diffLiveAgentId}
                  onChange={(e) =>
                    onChangeDiffTargets({ liveAgentId: e.target.value, rightId: '' })
                  }
                >
                  <option value="">请选择实时 Agent...</option>
                  {allAgents.map((ag) => (
                    <option key={ag.id} value={String(ag.id)}>
                      {ag.name} ({ag.scope})
                    </option>
                  ))}
                </select>
              </div>

              <div style={{ display: 'flex', alignItems: 'flex-end' }}>
                <button
                  type="button"
                  className="code-btn code-btn--primary code-btn--sm"
                  data-testid="discovery-run-diff-btn"
                  disabled={loadingDiff || !diffLeftId || (!diffRightId && !diffLiveAgentId)}
                  onClick={onRunDiff}
                >
                  {loadingDiff ? '对比计算中...' : '执行双模 Diff'}
                </button>
              </div>
            </div>

            {diffResult && (
              <div data-testid="discovery-diff-results" style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
                <div className="discovery-banner discovery-banner--info">
                  <span>
                    对比模式: <strong>{diffResult.mode}</strong> · {diffResult.left_label} vs{' '}
                    {diffResult.right_label}
                  </span>
                  <span>共 {diffResult.summary.total} 项结构变更</span>
                </div>

                {diffItems.length === 0 ? (
                  <div className="discovery-empty">两侧现网拓扑结构完全一致（已忽略 PID 与动态端口）</div>
                ) : (
                  diffItems.map((item, idx) => {
                    const meta = DIFF_KIND_META[item.kind] ?? {
                      label: item.kind,
                      cls: 'discovery-pill--neutral',
                    };
                    return (
                      <div key={`${item.kind}-${item.process_key}-${idx}`} className="discovery-diff-item">
                        <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
                          <span className={`discovery-pill ${meta.cls}`}>{meta.label}</span>
                          <strong>{item.process_name}</strong>
                          {item.service_name && (
                            <span className="discovery-mono">{item.service_name}</span>
                          )}
                        </div>
                        <div style={{ color: 'var(--color-text-secondary)' }}>{item.detail}</div>
                      </div>
                    );
                  })
                )}
              </div>
            )}
          </div>
        )}
      </div>
    </Drawer>
  );
};

import React from 'react';
import { Drawer, Pagination, TableToolbar, useClientTable } from '@code/common';
import { AlertTriangle, HelpCircle } from 'lucide-react';
import type { ConsistencyEdge, ConsistencyReportDTO } from '../../../types/recording';
import type { TopologyGraphDTO } from '../../../types/topology_graph';
import { SEARCH_AUTO_EXPAND_CAP, VISIBILITY_SOFT_THRESHOLD } from '../../../components/ArchCanvas/model/subgraph';
import { ArchSummaryBar } from '../../../components/ArchCanvas/panels/ArchSummaryBar';

interface TopologyStatusBannersProps {
  view: 'LOGICAL' | 'PHYSICAL';
  graphData: TopologyGraphDTO | null;
  softGuardCount: number | null;
  hideIsolated: boolean;
  onEnableHideIsolated: () => void;
  searchKeyword: string;
  matchedCount: number;
  loadingReport: boolean;
  consistencyReport: ConsistencyReportDTO | null;
  unattributedPendingList: ConsistencyEdge[];
  onOpenPendingList: () => void;
}

export const TopologyStatusBanners: React.FC<TopologyStatusBannersProps> = ({
  view,
  graphData,
  softGuardCount,
  hideIsolated,
  onEnableHideIsolated,
  searchKeyword,
  matchedCount,
  loadingReport,
  consistencyReport,
  unattributedPendingList,
  onOpenPendingList,
}) => (
  <>
    {softGuardCount != null && (
      <div className="code-arch-guard-banner" data-testid="soft-visibility-guard-banner">
        <AlertTriangle size={14} />
        <span>
          当前同屏可见节点已达 <strong>{softGuardCount}</strong> 个（建议阈值 ≤{' '}
          {VISIBILITY_SOFT_THRESHOLD}），可点击容器标题栏聚焦子系统或开启「隐藏孤立」提升可读性。
        </span>
        {!hideIsolated && (
          <button type="button" className="code-btn code-btn--secondary code-btn--xs" onClick={onEnableHideIsolated}>
            一键隐藏孤立
          </button>
        )}
      </div>
    )}

    {searchKeyword.trim() && matchedCount > SEARCH_AUTO_EXPAND_CAP && (
      <div className="code-arch-guard-banner" data-testid="search-cap-guard-banner">
        <AlertTriangle size={14} />
        <span>
          搜索「{searchKeyword}」共命中 <strong>{matchedCount}</strong> 个节点（超过自动展开上限{' '}
          {SEARCH_AUTO_EXPAND_CAP}
          ），已为您在各顶层容器标题栏高亮命中角标，请按需双击或聚焦目标容器下钻查看。
        </span>
      </div>
    )}

    {loadingReport && <div className="code-arch-loading-strip">比对一致性计算中...</div>}
    {consistencyReport && !loadingReport && (
      <ArchSummaryBar
        report={consistencyReport}
        unattributedPendingList={unattributedPendingList}
        onOpenPendingList={onOpenPendingList}
      />
    )}

    {view === 'PHYSICAL' && graphData?.default_collapsed && (
      <div className="code-arch-guard-banner" data-testid="physical-collapse-banner">
        <AlertTriangle size={14} />
        <span>
          物理视图标准进程已达 <strong>{graphData.process_node_count ?? '>150'}</strong>{' '}
          个，已默认按进程组折叠展示以保障浏览性能，请点击或聚焦目标进程组下钻。
        </span>
      </div>
    )}

    {view === 'PHYSICAL' && graphData?.truncated && (
      <div className="code-arch-guard-banner" data-testid="physical-truncated-banner">
        <AlertTriangle size={14} />
        <span>
          物理视图触发单图渲染规模保护（上限 500 进程节点 / 2000 边，当前已截断至{' '}
          <strong>{graphData.process_node_count ?? 500}</strong>{' '}
          个进程），建议筛选具体 Agent 环境或聚焦子域查看完整拓扑。
        </span>
      </div>
    )}
  </>
);

interface TopologyPendingDrawerProps {
  open: boolean;
  onClose: () => void;
  unattributedPendingList: ConsistencyEdge[];
  onViewRpcRecord: (recordId: string) => void;
}

export const TopologyPendingDrawer: React.FC<TopologyPendingDrawerProps> = ({
  open,
  onClose,
  unattributedPendingList,
  onViewRpcRecord,
}) => {
  const pendingTable = useClientTable(unattributedPendingList, {
    defaultPageSize: 15,
    searchFields: (edge) => [
      edge.src_module_name,
      edge.source_module_name,
      edge.dst_module_name,
      edge.target_module_name,
      edge.service_name,
      edge.src_process_id,
    ],
  });

  return (
    <Drawer
      open={open}
      onClose={onClose}
      title={`待定归属调用待办清单 (${unattributedPendingList.length} 条)`}
      width={560}
    >
      <div className="code-arch-pending-drawer">
        <div className="code-arch-pending-drawer__notice">
          <HelpCircle size={16} className="code-arch-pending-drawer__notice-icon" />
          <span>
            因目标物理进程承载多个逻辑模块且缺失 TraceID 扩展头，导致无法唯一判定业务调用发起方或接收方。
          </span>
        </div>

        <TableToolbar
          compact
          search={pendingTable.search}
          onSearchChange={pendingTable.setSearch}
          searchPlaceholder="搜索发起方、接收方或服务契约名..."
          totalCount={pendingTable.totalItems}
          filteredCount={pendingTable.filteredTotal}
          hasActiveFilter={pendingTable.hasActiveFilter}
          onReset={pendingTable.resetFilters}
        />

        <table className="code-table">
          <thead>
            <tr>
              <th>序号</th>
              <th>调用链路 (源 → 宿)</th>
              <th>接口/服务</th>
              <th>实测次数</th>
              <th>操作</th>
            </tr>
          </thead>
          <tbody>
            {pendingTable.pageItems.length === 0 ? (
              <tr>
                <td colSpan={5} className="code-arch-pending-drawer__empty">
                  {unattributedPendingList.length === 0 ? '无待定归属项' : '当前搜索条件下无匹配待办项'}
                </td>
              </tr>
            ) : (
              pendingTable.pageItems.map((edge, idx) => {
                const srcLabel =
                  edge.src_module_name ||
                  edge.source_module_name ||
                  (edge.src_process_id ? `进程 proc_${edge.src_process_id}` : '未归属发起方');
                const dstLabel =
                  edge.dst_module_name ||
                  edge.target_module_name ||
                  edge.service_name ||
                  '未登记目标';
                const recId = edge.sample_rpc_record_id;
                const globalIdx = (pendingTable.page - 1) * pendingTable.pageSize + idx + 1;

                return (
                  <tr
                    key={`${edge.src_module_id ?? edge.src_process_id ?? 'u'}-${
                      edge.dst_module_id ?? edge.service_name
                    }-${idx}`}
                  >
                    <td>{globalIdx}</td>
                    <td>
                      <div className="code-arch-pending-drawer__chain">
                        <div>{srcLabel}</div>
                        <div className="code-arch-pending-drawer__chain-sub">→ {dstLabel}</div>
                      </div>
                    </td>
                    <td>
                      <code>{edge.service_name || '-'}</code>
                    </td>
                    <td>{edge.call_count ?? edge.observed_call_count ?? 0}</td>
                    <td>
                      {recId && (
                        <button
                          type="button"
                          className="code-btn code-btn--secondary code-btn--xs"
                          onClick={() => onViewRpcRecord(String(recId))}
                        >
                          查看解剖
                        </button>
                      )}
                    </td>
                  </tr>
                );
              })
            )}
          </tbody>
        </table>
        <Pagination {...pendingTable.paginationProps} />
      </div>
    </Drawer>
  );
};

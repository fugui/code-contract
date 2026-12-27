import React from 'react';
import { Pagination, Switch, TableToolbar } from '@code/common';
import type { Agent, Process } from '../../types';
import { isMeshTransportProcess } from '../../types';
import { PROBE_STATUS_META } from './useAgentManagement';

interface AgentProcessTableProps {
  agent: Agent;
  processes: Process[];
  urlProcessId: string;
  canWrite: boolean;
  togglingProcId: string | null;
  csgEndpointOptions: Array<{ value: string; label: string }>;
  probeStatusOptions: Array<{ value: string; label: string }>;
  procTable: {
    search: string;
    setSearch: (v: string) => void;
    filters: { probeStatus: string; csgEndpoint: string };
    setFilter: (key: 'probeStatus' | 'csgEndpoint', val: string) => void;
    totalItems: number;
    filteredTotal: number;
    hasActiveFilter: boolean;
    resetFilters: () => void;
    pageItems: Process[];
    paginationProps: React.ComponentProps<typeof Pagination>;
  };
  onRearmAgent: (agentId: string) => void;
  onToggleProcessProbe: (proc: Process, nextArmed: boolean) => void;
  onConfigProcess: (proc: Process) => void;
  onDeleteProcess: (proc: Process) => void;
  onOpenMountDrawer: () => void;
}

export const AgentProcessTable: React.FC<AgentProcessTableProps> = ({
  agent,
  processes,
  urlProcessId,
  canWrite,
  togglingProcId,
  csgEndpointOptions,
  probeStatusOptions,
  procTable,
  onRearmAgent,
  onToggleProcessProbe,
  onConfigProcess,
  onDeleteProcess,
  onOpenMountDrawer,
}) => {
  const renderProbeStatusCell = (proc: Process) => {
    const status = proc.probe_status || (proc.probe_desired_state === 'DISARMED' ? 'DISARMED' : 'ERROR');
    const meta = PROBE_STATUS_META[status] ?? {
      label: status || '未知状态',
      pillClass: 'agent-probe-pill agent-probe-pill--danger',
      testId: 'probe-badge-error',
      defaultTitle: status || '探针异常',
    };
    const diag = proc.diag_message || proc.probe_status_reason;
    const canRetry =
      canWrite &&
      (status === 'ERROR' ||
        status === 'CAP_DENIED' ||
        status === 'NEED_RECONNECT' ||
        status === 'WAITING_PROC');

    return (
      <div className="agent-probe-status">
        <span className={meta.pillClass} title={diag || meta.defaultTitle} data-testid={meta.testId}>
          {meta.label}
        </span>
        {diag && (
          <span className="agent-probe-status__diag" title={diag}>
            {diag}
          </span>
        )}
        {canRetry && (
          <button
            type="button"
            className="agent-probe-status__retry"
            data-testid={`rearm-process-${proc.id}`}
            onClick={() => onRearmAgent(agent.id)}
            title={diag || '重试预挂载待命对账并自愈'}
          >
            重试对账
          </button>
        )}
      </div>
    );
  };

  return (
    <>
      <TableToolbar
        compact
        search={procTable.search}
        onSearchChange={procTable.setSearch}
        searchPlaceholder="搜索进程名、编码、端口或命令行特征..."
        searchTestId="agent-processes-search"
        filters={[
          ...(csgEndpointOptions.length > 1
            ? [
                {
                  key: 'csgEndpoint',
                  ariaLabel: '按 CSG 环境过滤',
                  value: procTable.filters.csgEndpoint,
                  onChange: (val: string) => procTable.setFilter('csgEndpoint', val),
                  options: csgEndpointOptions,
                  testId: 'agent-processes-csg-filter',
                },
              ]
            : []),
          {
            key: 'probeStatus',
            ariaLabel: '按探针状态过滤',
            value: procTable.filters.probeStatus,
            onChange: (val: string) => procTable.setFilter('probeStatus', val),
            options: probeStatusOptions,
            testId: 'agent-processes-probe-filter',
          },
        ]}
        totalCount={procTable.totalItems}
        filteredCount={procTable.filteredTotal}
        hasActiveFilter={procTable.hasActiveFilter}
        onReset={procTable.resetFilters}
      />

      <div className="code-table-wrapper agent-proc-table">
        <table className="code-table" data-testid="agent-processes-table">
          <thead>
            <tr>
              <th>进程名称</th>
              <th>监听端点 / 特征</th>
              <th>探针状态</th>
              <th style={{ width: 92 }}>探针启用</th>
              <th style={{ width: 120 }}>操作</th>
            </tr>
          </thead>
          <tbody>
            {procTable.pageItems.map((proc) => {
              const isHighlighted = urlProcessId === proc.id;
              const effPort = proc.effective_listen_port ?? proc.listen_port;
              const hasOverride = proc.override_listen_port !== undefined && proc.override_listen_port !== null;
              const cmdPattern =
                proc.override_cmd_pattern || proc.cmd_pattern || proc.arch_process?.default_cmd_pattern || '';
              const isMesh = isMeshTransportProcess(proc);
              const isArmed = proc.probe_desired_state !== 'DISARMED';

              return (
                <tr
                  key={proc.id}
                  className={isHighlighted ? 'code-table-row--highlighted' : ''}
                  data-testid={`process-row-${proc.id}`}
                >
                  <td>
                    <div className="agent-proc-name">
                      <div className="agent-proc-name__title-row">
                        <strong className="code-color-primary" data-testid={`proc-name-${proc.id}`}>
                          {proc.arch_process?.name || proc.name}
                        </strong>
                        {proc.csg_endpoint && (
                          <span className="code-badge code-badge--info code-font-mono" data-testid={`proc-csg-env-${proc.id}`}>
                            {proc.csg_endpoint}
                          </span>
                        )}
                      </div>
                      <span className="agent-proc-name__sub code-font-mono">
                        {proc.arch_process?.code || proc.group_name || '默认进程组'}
                      </span>
                    </div>
                  </td>

                  <td>
                    <div className="agent-proc-endpoint">
                      <div className="agent-proc-endpoint__main code-font-mono">
                        {effPort === 0 ? (
                          isMesh ? (
                            proc.observed_role === 'CLIENT_ONLY' ? 'dophi_mesh (客户端)' : 'dophi_mesh (内存环)'
                          ) : (
                            '纯客户端'
                          )
                        ) : (
                          <>
                            <span>{`${proc.listen_ip || proc.advertise_ip || '127.0.0.1'}:${effPort}`}</span>
                            {isMesh && <span className="agent-mesh-tag">dophi_mesh</span>}
                          </>
                        )}
                        {hasOverride && (
                          <span
                            className="agent-override-tag"
                            title={`覆盖默认端口 ${proc.arch_process?.default_listen_port ?? proc.listen_port} 为 ${proc.override_listen_port}`}
                          >
                            已覆盖
                          </span>
                        )}
                      </div>
                      {cmdPattern && (
                        <span className="agent-proc-cmd code-font-mono" title={cmdPattern}>
                          {cmdPattern}
                        </span>
                      )}
                    </div>
                  </td>

                  <td>{renderProbeStatusCell(proc)}</td>

                  <td>
                    <Switch
                      checked={isArmed}
                      disabled={!canWrite || togglingProcId === proc.id || proc.probe_status === 'MONITORING'}
                      ariaLabel={`切换进程 ${proc.arch_process?.name || proc.name} 探针`}
                      testId={isArmed ? `disarm-process-${proc.id}` : `arm-process-${proc.id}`}
                      onChange={(checked) => onToggleProcessProbe(proc, checked)}
                    />
                  </td>

                  <td>
                    {canWrite ? (
                      <div className="code-table-actions">
                        <button
                          type="button"
                          className="code-btn code-btn--secondary code-btn--xs"
                          data-testid={`config-process-${proc.id}`}
                          onClick={() => onConfigProcess(proc)}
                        >
                          配置
                        </button>
                        <button
                          type="button"
                          className="code-btn code-btn--danger code-btn--xs"
                          data-testid={`delete-process-${proc.id}`}
                          onClick={() => onDeleteProcess(proc)}
                        >
                          移除
                        </button>
                      </div>
                    ) : (
                      <span className="code-color-muted code-text-xs" data-testid={`read-only-${proc.id}`}>
                        只读
                      </span>
                    )}
                  </td>
                </tr>
              );
            })}

            {procTable.pageItems.length === 0 && (
              <tr>
                <td colSpan={5}>
                  <div className="agent-proc-table__empty">
                    <span>
                      {(processes ?? []).length === 0 ? '当前 Agent 尚未挂载任何业务进程' : '当前筛选条件下无匹配的进程'}
                    </span>
                    {(processes ?? []).length === 0 && canWrite && (
                      <button type="button" className="code-btn code-btn--primary code-btn--xs" onClick={onOpenMountDrawer}>
                        + 添加进程
                      </button>
                    )}
                  </div>
                </td>
              </tr>
            )}
          </tbody>
        </table>
      </div>

      {procTable.filteredTotal > 0 && <Pagination {...procTable.paginationProps} />}
    </>
  );
};

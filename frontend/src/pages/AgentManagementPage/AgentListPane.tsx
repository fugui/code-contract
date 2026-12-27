import React from 'react';
import { Pagination } from '@code/common';
import type { Agent } from '../../types';
import type { AgentScopeType } from './AgentScopeTabs';

interface AgentListPaneProps {
  scopeParam: AgentScopeType;
  isAdmin: boolean;
  isAllOwners: boolean;
  totalAgents: number;
  agents: Agent[];
  loading: boolean;
  agentSearch: string;
  selectedAgent: Agent | null;
  page: number;
  pageSize: number;
  onSearchChange: (val: string) => void;
  onToggleAllOwners: (checked: boolean) => void;
  onSelectAgent: (ag: Agent) => void;
  onPageChange: (page: number) => void;
  onPageSizeChange: (size: number) => void;
}

export const AgentListPane: React.FC<AgentListPaneProps> = ({
  scopeParam,
  isAdmin,
  isAllOwners,
  totalAgents,
  agents,
  loading,
  agentSearch,
  selectedAgent,
  page,
  pageSize,
  onSearchChange,
  onToggleAllOwners,
  onSelectAgent,
  onPageChange,
  onPageSizeChange,
}) => (
  <div className="agent-list-pane">
    <div className="agent-list-pane__header">
      <span className="agent-list-pane__title">
        {scopeParam === 'SHARED'
          ? '团队公共'
          : isAllOwners
          ? '全量私有（管理员）'
          : '我的私有'}{' '}
        ({totalAgents})
      </span>
      {isAdmin && scopeParam === 'PRIVATE' && (
        <label className="agent-all-owners-toggle">
          <input
            type="checkbox"
            data-testid="toggle-all-owners-checkbox"
            checked={isAllOwners}
            onChange={(e) => onToggleAllOwners(e.target.checked)}
          />
          <span>全量同事</span>
        </label>
      )}
    </div>

    <input
      type="text"
      className="code-input agent-list-search"
      placeholder="搜索 Agent 名称或地址..."
      value={agentSearch}
      onChange={(e) => onSearchChange(e.target.value)}
      data-testid="agent-list-search"
    />

    {loading ? (
      <div className="code-page-state">正在加载 Agent 列表...</div>
    ) : agents.length === 0 ? (
      <div className="code-page-state">未找到匹配的 Agent</div>
    ) : (
      <div className="agent-cards-stack">
        {agents.map((ag) => {
          const isSelected = selectedAgent?.id === ag.id;
          const isOnline = ag.status === 'ONLINE';
          return (
            <button
              type="button"
              key={ag.id}
              className={`agent-slim-card ${isSelected ? 'agent-slim-card--selected' : ''}`}
              data-testid={`agent-card-${ag.id}`}
              onClick={() => onSelectAgent(ag)}
            >
              <div className="agent-slim-card__top">
                <span className="agent-slim-card__name">{ag.name}</span>
                <span
                  className={`agent-slim-card__status ${
                    isOnline ? 'agent-slim-card__status--online' : 'agent-slim-card__status--offline'
                  }`}
                >
                  <span className="agent-slim-card__dot" />
                  <span>{isOnline ? '在线' : '离线'}</span>
                </span>
              </div>

              <div className="agent-slim-card__endpoint code-font-mono">{ag.endpoint}</div>

              <div className="agent-slim-card__meta">
                <span>
                  {ag.lease_type ? (
                    <span className="agent-slim-card__lease">
                      {ag.lease_type === 'RECORDING' ? '录制中' : '重放中'}
                    </span>
                  ) : (
                    '空闲'
                  )}
                  {' · '}
                  {ag.processes_count ?? 0} 个进程
                </span>
                {isAllOwners && ag.scope === 'PRIVATE' && (
                  <span className="agent-slim-card__owner">
                    {ag.owner?.name ||
                      ag.owner?.username ||
                      ag.owner_name ||
                      (ag.owner_id ? `用户 #${ag.owner_id}` : '')}
                  </span>
                )}
              </div>
            </button>
          );
        })}
      </div>
    )}

    {totalAgents > pageSize && (
      <div className="code-page-pagination">
        <Pagination
          totalItems={totalAgents}
          page={page}
          pageSize={pageSize}
          onPageChange={onPageChange}
          onPageSizeChange={onPageSizeChange}
        />
      </div>
    )}
  </div>
);

import React from 'react';

export type AgentScopeType = 'SHARED' | 'PRIVATE';

export interface AgentScopeTabsProps {
  currentScope: AgentScopeType;
  onChangeScope: (scope: AgentScopeType) => void;
  sharedCount?: number;
  privateCount?: number;
}

export const AgentScopeTabs: React.FC<AgentScopeTabsProps> = ({
  currentScope,
  onChangeScope,
  sharedCount,
  privateCount,
}) => {
  return (
    <div
      className="agent-scope-tabs"
      role="tablist"
      aria-label="Agent 作用域"
      data-testid="agent-scope-tabs"
    >
      <button
        type="button"
        role="tab"
        aria-selected={currentScope === 'SHARED'}
        className={`agent-scope-tab ${currentScope === 'SHARED' ? 'agent-scope-tab--active' : ''}`}
        onClick={() => onChangeScope('SHARED')}
        data-testid="tab-scope-shared"
      >
        <span>团队公共</span>
        {sharedCount !== undefined && (
          <span className="agent-scope-tab__count" data-testid="tab-count-shared">
            {sharedCount}
          </span>
        )}
      </button>

      <button
        type="button"
        role="tab"
        aria-selected={currentScope === 'PRIVATE'}
        className={`agent-scope-tab ${currentScope === 'PRIVATE' ? 'agent-scope-tab--active' : ''}`}
        onClick={() => onChangeScope('PRIVATE')}
        data-testid="tab-scope-private"
      >
        <span>我的私有</span>
        {privateCount !== undefined && (
          <span className="agent-scope-tab__count" data-testid="tab-count-private">
            {privateCount}
          </span>
        )}
      </button>
    </div>
  );
};

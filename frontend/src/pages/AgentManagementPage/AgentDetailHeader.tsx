import React from 'react';
import {
  AlertTriangle,
  ChevronDown,
  ChevronRight,
  Compass,
  MoreHorizontal,
  Play,
  Plus,
  RefreshCw,
} from 'lucide-react';
import { ContractVersionSelect } from '../../components/ContractVersionSelect';
import type {
  Agent,
  AgentEnvDriftEvent,
  AgentEnvHealthStatus,
  AgentEnvironment,
} from '../../types';
import { AgentLeaseStatusBadge } from './AgentLeaseStatusBadge';

const ENV_HEALTH_META: Record<AgentEnvHealthStatus, { label: string; modClass: string }> = {
  HEALTHY: { label: '健康 HEALTHY', modClass: 'agent-env-pill__status--healthy' },
  DRIFTED: { label: '存在漂移 DRIFTED', modClass: 'agent-env-pill__status--drifted' },
  DEGRADED: { label: '状态退化 DEGRADED', modClass: 'agent-env-pill__status--degraded' },
  OFFLINE: { label: '离线 OFFLINE', modClass: 'agent-env-pill__status--offline' },
};

const DRIFT_EVENT_META: Record<string, { label: string; badgeClass: string }> = {
  DIAL_TARGET_ADAPTED: { label: '自动适配', badgeClass: 'code-badge code-badge--warning' },
  DIAL_TARGET_DRIFT: { label: '门禁漂移拦截', badgeClass: 'code-badge code-badge--danger' },
  PORT_DRIFT: { label: '端口漂移', badgeClass: 'code-badge code-badge--warning' },
  PROCESS_STALE: { label: '进程失联', badgeClass: 'code-badge code-badge--secondary' },
};

interface AgentDetailHeaderProps {
  agent: Agent;
  processCount: number;
  isAdmin: boolean;
  canWrite: boolean;
  canDelete: boolean;
  allProcessesDisarmed: boolean;
  binding: boolean;
  moreMenuOpen: boolean;
  moreMenuRef: React.RefObject<HTMLDivElement>;
  agentEnvironments: AgentEnvironment[];
  driftEvents: AgentEnvDriftEvent[];
  driftExpanded: boolean;
  activeCsgFilter: string;
  onToggleMoreMenu: () => void;
  onOpenMountDrawer: () => void;
  onNavigate: (path: string) => void;
  onOpenUnlockModal: (agentId: string) => void;
  onHandshake: (agentId: string) => void;
  onArmAllProbes: () => void;
  onDisarmAllProbes: () => void;
  onRearmAgent: (agentId: string) => void;
  onOpenPolicyModal: (agent: Agent) => void;
  onDeleteAgent: (agent: Agent) => void;
  onBindVersion: (version?: number) => void;
  onSelectCsgFilter: (val: string) => void;
  onToggleDriftExpanded: () => void;
}

export const AgentDetailHeader: React.FC<AgentDetailHeaderProps> = ({
  agent,
  processCount,
  isAdmin,
  canWrite,
  canDelete,
  allProcessesDisarmed,
  binding,
  moreMenuOpen,
  moreMenuRef,
  agentEnvironments,
  driftEvents,
  driftExpanded,
  activeCsgFilter,
  onToggleMoreMenu,
  onOpenMountDrawer,
  onNavigate,
  onOpenUnlockModal,
  onHandshake,
  onArmAllProbes,
  onDisarmAllProbes,
  onRearmAgent,
  onOpenPolicyModal,
  onDeleteAgent,
  onBindVersion,
  onSelectCsgFilter,
  onToggleDriftExpanded,
}) => {
  const latestDrift = driftEvents[0] ?? null;

  return (
    <>
      <div className="agent-detail-header">
        <div className="agent-detail-header__top">
          <div className="agent-detail-header__title-wrap">
            <h3 className="agent-detail-header__title">{agent.name}</h3>
            <span
              className={`agent-slim-card__status ${
                agent.status === 'ONLINE'
                  ? 'agent-slim-card__status--online'
                  : 'agent-slim-card__status--offline'
              }`}
            >
              <span className="agent-slim-card__dot" />
              <span>{agent.status === 'ONLINE' ? '在线' : '离线'}</span>
            </span>
            <AgentLeaseStatusBadge agent={agent} isAdmin={isAdmin} onForceUnlock={onOpenUnlockModal} />
          </div>

          <div className="agent-detail-header__actions">
            {canWrite && (
              <button
                type="button"
                className="code-btn code-btn--primary code-btn--sm"
                data-testid="batch-mount-btn"
                onClick={onOpenMountDrawer}
              >
                <Plus size={14} />
                <span>添加进程</span>
              </button>
            )}

            <button
              type="button"
              className="code-btn code-btn--secondary code-btn--sm"
              data-testid="start-record-btn"
              disabled={agent.status !== 'ONLINE' || Boolean(agent.lease_type) || processCount === 0}
              title={
                agent.status !== 'ONLINE'
                  ? 'Agent 处于离线状态，无法发起录制'
                  : agent.lease_type
                  ? `Agent 已被占用 (${agent.lease_type})`
                  : processCount === 0
                  ? '尚未添加任何业务进程'
                  : '前往调用录制工作台发起录制'
              }
              onClick={() => {
                if (agent.status === 'ONLINE' && !agent.lease_type && processCount > 0) {
                  onNavigate(`/record?auto_start=1&agent_id=${agent.id}`);
                }
              }}
            >
              <Play size={13} />
              <span>发起录制</span>
            </button>

            <div className="agent-more-wrap" ref={moreMenuRef}>
              <button
                type="button"
                className="code-btn code-btn--secondary code-btn--sm"
                data-testid="agent-more-actions-btn"
                aria-haspopup="menu"
                aria-expanded={moreMenuOpen}
                onClick={onToggleMoreMenu}
              >
                <MoreHorizontal size={14} />
                <span>更多</span>
              </button>

              <div role="menu" className={`agent-more-menu ${moreMenuOpen ? 'agent-more-menu--open' : ''}`}>
                <button type="button" role="menuitem" className="agent-more-menu__item" onClick={() => onHandshake(agent.id)}>
                  <span>探活检查</span>
                </button>

                <button
                  type="button"
                  role="menuitem"
                  className="agent-more-menu__item"
                  data-testid="open-discovery-workbench-link"
                  onClick={() => onNavigate(`/discovery?agent_id=${agent.id}`)}
                >
                  <span>前往现网发现工作台</span>
                  <Compass size={13} />
                </button>

                {canWrite && (
                  <>
                    <div className="agent-more-menu__divider" />
                    {allProcessesDisarmed ? (
                      <button type="button" role="menuitem" className="agent-more-menu__item" data-testid="arm-all-probes-btn" onClick={onArmAllProbes}>
                        <span>一键激活全部探针</span>
                      </button>
                    ) : (
                      <button
                        type="button"
                        role="menuitem"
                        className="agent-more-menu__item"
                        data-testid="disarm-all-probes-btn"
                        disabled={processCount === 0}
                        onClick={onDisarmAllProbes}
                      >
                        <span>一键停用全部探针</span>
                      </button>
                    )}
                    <button
                      type="button"
                      role="menuitem"
                      className="agent-more-menu__item"
                      data-testid="rearm-agent-probes-btn"
                      disabled={agent.status !== 'ONLINE' || Boolean(agent.lease_type) || processCount === 0}
                      onClick={() => onRearmAgent(agent.id)}
                    >
                      <span>探针立即对账</span>
                      <RefreshCw size={13} />
                    </button>
                  </>
                )}

                {agent.scope === 'SHARED' && (
                  <>
                    <div className="agent-more-menu__divider" />
                    <button
                      type="button"
                      role="menuitem"
                      className="agent-more-menu__item"
                      data-testid={`agent-event-policy-btn-${agent.id}`}
                      onClick={() => onOpenPolicyModal(agent)}
                    >
                      <span>事件注入策略</span>
                    </button>
                  </>
                )}

                {canDelete && (
                  <>
                    <div className="agent-more-menu__divider" />
                    <button
                      type="button"
                      role="menuitem"
                      className="agent-more-menu__item agent-more-menu__item--danger"
                      data-testid={`delete-agent-${agent.id}`}
                      onClick={() => onDeleteAgent(agent)}
                    >
                      <span>注销 Agent</span>
                    </button>
                  </>
                )}
              </div>
            </div>
          </div>
        </div>

        <div className="agent-detail-header__meta">
          <div className="agent-detail-header__caps">
            <code className="code-font-mono">{agent.endpoint}</code>
            <span>·</span>
            <span
              className={`agent-cap-pill ${agent.has_ebpf_cap ? 'agent-cap-pill--ok' : 'agent-cap-pill--err'}`}
              title={agent.cap_detail || (agent.has_ebpf_cap ? '具备完整 root/eBPF 权限' : '缺少特权')}
              data-testid={`agent-cap-${agent.has_ebpf_cap ? 'ready' : 'missing'}-${agent.id}`}
            >
              {agent.has_ebpf_cap ? 'eBPF ✓' : 'eBPF 缺失'}
            </span>
            {agent.transport_drivers &&
              agent.transport_drivers.map((td) => (
                <span
                  key={td.name}
                  className={`agent-cap-pill ${td.is_available ? 'agent-cap-pill--ok' : 'agent-cap-pill--err'}`}
                  title={td.is_available ? `${td.name} 可用: ${td.transports.join(', ')}` : td.unavailable_reason || '不可用'}
                  data-testid={`driver-cap-${td.name}`}
                >
                  {td.name === 'builtin-tcp'
                    ? td.is_available
                      ? 'TCP ✓'
                      : 'TCP ✗'
                    : td.name === 'builtin-drt-uprobe'
                    ? td.is_available
                      ? 'dophi_mesh ✓'
                      : 'dophi_mesh ✗'
                    : `${td.name} ${td.is_available ? '✓' : '✗'}`}
                </span>
              ))}
            {agent.fallback_agent_id && (
              <span className="agent-cap-pill agent-cap-pill--info" data-testid="fallback-agent-badge">
                回退节点 #{agent.fallback_agent_id}
              </span>
            )}
          </div>

          <div className="agent-version-inline" title="所有租户共用此契约版本，录制或重放占用期间不可修改。">
            <ContractVersionSelect
              key={agent.id}
              label="Agent 契约版本"
              placeholder="跟随产品默认"
              activeOnly
              value={agent.bound_version_id}
              onChange={onBindVersion}
              disabled={binding || !canWrite || Boolean(agent.lease_type)}
            />
          </div>
        </div>
      </div>

      {agentEnvironments.length > 0 && (
        <div className="agent-env-pills" data-testid="agent-env-health-bar">
          <button
            type="button"
            className={`agent-env-pill ${activeCsgFilter === 'ALL' ? 'agent-env-pill--active' : ''}`}
            onClick={() => onSelectCsgFilter('ALL')}
          >
            <span>全部环境</span>
            <span className="code-color-muted">{processCount}</span>
          </button>

          {agentEnvironments.map((env) => {
            const statusKey: AgentEnvHealthStatus = env.health_status ?? 'HEALTHY';
            const meta = ENV_HEALTH_META[statusKey] ?? ENV_HEALTH_META.HEALTHY;
            const envKey = env.csg_endpoint || 'default';
            const isActive = Boolean(env.csg_endpoint && activeCsgFilter === env.csg_endpoint);
            const discoverUrl = `/discovery?agent_id=${agent.id}${
              env.csg_endpoint ? `&csg_addr=${encodeURIComponent(env.csg_endpoint)}` : ''
            }&refresh=1`;

            return (
              <div
                key={envKey}
                role="button"
                tabIndex={0}
                data-testid={`env-health-badge-${envKey}`}
                className={`agent-env-pill ${isActive ? 'agent-env-pill--active' : ''}`}
                onClick={() => {
                  if (!env.csg_endpoint) return;
                  onSelectCsgFilter(isActive ? 'ALL' : env.csg_endpoint);
                }}
                onKeyDown={(e) => {
                  if ((e.key === 'Enter' || e.key === ' ') && env.csg_endpoint) {
                    e.preventDefault();
                    onSelectCsgFilter(isActive ? 'ALL' : env.csg_endpoint);
                  }
                }}
              >
                <code className="code-font-mono">{env.csg_endpoint || '默认环境'}</code>
                <span className={`agent-env-pill__status ${meta.modClass}`}>{meta.label}</span>
                <span className="code-color-muted">
                  {env.ready_process_count ?? 0}/{env.mounted_count}
                </span>
                <button
                  type="button"
                  className="agent-env-pill__refresh"
                  data-testid={`btn-rediscover-env-${envKey}`}
                  title="前往现网发现重新扫描该环境"
                  onClick={(e) => {
                    e.stopPropagation();
                    onNavigate(discoverUrl);
                  }}
                >
                  刷新
                </button>
              </div>
            );
          })}
        </div>
      )}

      {driftEvents.length > 0 && (
        <div className="agent-drift-banner" data-testid="agent-drift-events-panel">
          <div className="agent-drift-banner__summary">
            <div className="agent-drift-banner__summary-main">
              <AlertTriangle size={14} style={{ color: 'var(--color-warning)' }} />
              <span>
                近期检测到 <strong>{driftEvents.length}</strong> 条地址漂移与环境健康事件
              </span>
              {latestDrift?.registered_dial_addr && latestDrift?.resolved_dial_addr && (
                <span className="agent-drift-item__addr code-font-mono">
                  {latestDrift.registered_dial_addr} ➔ {latestDrift.resolved_dial_addr}
                </span>
              )}
            </div>
            <div className="agent-drift-banner__summary-actions">
              <button
                type="button"
                className="code-btn-text code-text-xs"
                data-testid="toggle-drift-events-btn"
                onClick={onToggleDriftExpanded}
              >
                {driftExpanded ? (
                  <>
                    <ChevronDown size={13} /> 收起详情
                  </>
                ) : (
                  <>
                    <ChevronRight size={13} /> 展开详情
                  </>
                )}
              </button>
              <button
                type="button"
                className="code-btn-text code-text-xs"
                onClick={() => onNavigate(`/discovery?agent_id=${agent.id}&refresh=1`)}
              >
                重新发现 →
              </button>
            </div>
          </div>

          {driftExpanded && (
            <div className="agent-drift-banner__list">
              {driftEvents.slice(0, 6).map((ev) => {
                const evMeta = DRIFT_EVENT_META[ev.event_type] ?? {
                  label: ev.event_type,
                  badgeClass: 'code-badge code-badge--secondary',
                };
                const rediscoverUrl = `/discovery?agent_id=${agent.id}${
                  ev.csg_endpoint ? `&csg_addr=${encodeURIComponent(ev.csg_endpoint)}` : ''
                }&refresh=1`;
                return (
                  <div key={ev.event_id} className="agent-drift-item" data-testid={`drift-event-item-${ev.event_id}`}>
                    <div className="agent-drift-item__main">
                      <span className={evMeta.badgeClass}>{evMeta.label}</span>
                      {ev.csg_endpoint && <code className="code-font-mono">{ev.csg_endpoint}</code>}
                      {ev.registered_dial_addr && ev.resolved_dial_addr && (
                        <span className="agent-drift-item__addr code-font-mono">
                          {ev.registered_dial_addr} ➔ {ev.resolved_dial_addr}
                          {ev.resolve_source ? ` (${ev.resolve_source})` : ''}
                        </span>
                      )}
                      <span className="code-color-muted">{ev.message}</span>
                    </div>
                    <div style={{ display: 'flex', alignItems: 'center', gap: '0.5rem' }}>
                      <span className="code-font-mono code-text-xs code-color-muted">{ev.occurred_at}</span>
                      <button
                        type="button"
                        className="code-btn code-btn--secondary code-btn--xs"
                        data-testid={`btn-rediscover-event-${ev.event_id}`}
                        onClick={() => onNavigate(rediscoverUrl)}
                      >
                        重新发现
                      </button>
                    </div>
                  </div>
                );
              })}
            </div>
          )}
        </div>
      )}
    </>
  );
};

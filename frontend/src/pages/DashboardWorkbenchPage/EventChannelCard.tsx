import React from 'react';
import { Zap, ArrowUpRight } from 'lucide-react';
import type { EventChannelSummaryDTO } from '../../types/dashboard';
import { ModuleLink } from '../../components/ModuleLink';

export interface EventChannelCardProps {
  eventChannel: EventChannelSummaryDTO;
}

export const EventChannelCard: React.FC<EventChannelCardProps> = ({ eventChannel }) => {
  return (
    <section className="dashboard-card" data-testid="dashboard-event-channel-card">
      <div className="dashboard-card__header">
        <h2 className="dashboard-card__title">
          <Zap size={18} />
          <span>PUB/SUB 契约事件通道</span>
        </h2>
        <span className="dashboard-badge dashboard-badge--good">
          {`启用绑定 ${eventChannel.enabled_bindings} / ${eventChannel.total_bindings}`}
        </span>
      </div>

      <div className="dashboard-card__body">
        <div className="dashboard-metrics-row">
          <div className="dashboard-metric-tile">
            <span className="dashboard-metric-tile__label">近 7 天捕获事件</span>
            <span className="dashboard-metric-tile__value">{eventChannel.captured_events_7d}</span>
            <span className="code-text-xs code-text-muted">
              {`已归因 ${eventChannel.attributed_events_7d} · 未归因 ${eventChannel.unattributed_events_7d}`}
            </span>
          </div>
          <div className="dashboard-metric-tile">
            <span className="dashboard-metric-tile__label">有状态入口绑定</span>
            <span className="dashboard-metric-tile__value">{eventChannel.stateful_bindings}</span>
            <span className="code-text-xs code-text-muted">
              {`启用注入的环境 ${eventChannel.enabled_policies}`}
            </span>
          </div>
          <div className="dashboard-metric-tile">
            <span className="dashboard-metric-tile__label">Agent 就绪环境</span>
            <span className="dashboard-metric-tile__value">{eventChannel.inject_ready_agents}</span>
            <span className="code-text-xs code-text-muted">
              {`探针就绪 ${eventChannel.probe_ready_agents} 台`}
            </span>
          </div>
        </div>

        <div style={{ display: 'flex', justifyContent: 'flex-end', gap: '12px', marginTop: '12px', fontSize: '12px' }}>
          <ModuleLink to="/arch" className="dashboard-action-link">
            <span>管理事件绑定</span>
            <ArrowUpRight size={13} />
          </ModuleLink>
          <ModuleLink to="/agents" className="dashboard-action-link">
            <span>检查事件通道与端点策略</span>
            <ArrowUpRight size={13} />
          </ModuleLink>
        </div>
      </div>
    </section>
  );
};

export default EventChannelCard;

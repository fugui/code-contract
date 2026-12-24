import React, { useMemo, useState } from 'react';
import type {
  ArchProcess,
  ContractEventBinding,
  ContractEventCatalog,
  EventBindingStatus,
} from '../../types';
import {
  formatBindingStatusLabel,
  formatProcessLabel,
  getBindingStatusBadgeClass,
  hasBindingDefinitionDrift,
  resolveBindingStatus,
} from './eventContractHelpers';

export interface EventBindingsTabProps {
  bindings: ContractEventBinding[];
  templates: ContractEventBinding[];
  catalogs: ContractEventCatalog[];
  archProcesses: ArchProcess[];
  loading: boolean;
  isAdmin: boolean;
  search: string;
  onSearchChange: (val: string) => void;
  onCreateNew: (preset?: Partial<ContractEventBinding>) => void;
  onEdit: (binding: ContractEventBinding, statusOverride?: EventBindingStatus) => void;
  onDelete: (binding: ContractEventBinding) => void;
}

type BindingStatusFilter = 'ALL' | EventBindingStatus;

export const EventBindingsTab: React.FC<EventBindingsTabProps> = ({
  bindings,
  templates,
  catalogs,
  archProcesses,
  loading,
  isAdmin,
  search,
  onSearchChange,
  onCreateNew,
  onEdit,
  onDelete,
}) => {
  const [statusFilter, setStatusFilter] = useState<BindingStatusFilter>('ALL');

  const counts = useMemo(() => {
    let enabled = 0;
    let draft = 0;
    let disabled = 0;
    for (const b of bindings) {
      const st = resolveBindingStatus(b);
      if (st === 'ENABLED') enabled++;
      else if (st === 'DRAFT') draft++;
      else disabled++;
    }
    return { all: bindings.length, enabled, draft, disabled };
  }, [bindings]);

  const filteredBindings = useMemo(() => {
    const q = search.trim().toLowerCase();
    return bindings.filter((b) => {
      const st = resolveBindingStatus(b);
      if (statusFilter !== 'ALL' && st !== statusFilter) return false;
      if (!q) return true;
      return (
        b.topic.toLowerCase().includes(q) ||
        (b.payload_schema || '').toLowerCase().includes(q) ||
        (b.entry_service_name || '').toLowerCase().includes(q) ||
        (b.entry_operation || '').toLowerCase().includes(q) ||
        (b.controller_role || '').toLowerCase().includes(q) ||
        (b.description || '').toLowerCase().includes(q)
      );
    });
  }, [bindings, search, statusFilter]);

  const effectiveTemplates: Partial<ContractEventBinding>[] =
    templates.length > 0
      ? templates
      : [
          {
            topic: 'MSC_PARA_EVENT',
            correlation_field: 'actionId',
            correlation_offset: 8,
            payload_schema: 'SCActionResultAvailableMsg',
            entry_operation: '',
            status: 'ENABLED',
            stateful: true,
            enabled: true,
            inject_enabled: false,
          },
          {
            topic: 'ESC_PARA_EVENT',
            correlation_field: 'actionId',
            correlation_offset: 8,
            payload_schema: 'SCActionResultAvailableMsg',
            entry_operation: '',
            status: 'ENABLED',
            stateful: true,
            enabled: true,
            inject_enabled: false,
          },
        ];

  const filterOptions: Array<{ key: BindingStatusFilter; label: string; count: number }> = [
    { key: 'ALL', label: '全部', count: counts.all },
    { key: 'DRAFT', label: '待审核', count: counts.draft },
    { key: 'ENABLED', label: '已生效', count: counts.enabled },
    { key: 'DISABLED', label: '已停用', count: counts.disabled },
  ];

  return (
    <div className="ec-pane" data-testid="contract-event-bindings-pane">
      <div className="ec-filter-pills" role="group" aria-label="绑定规则状态筛选">
        {filterOptions.map((opt) => {
          const active = statusFilter === opt.key;
          return (
            <button
              key={opt.key}
              type="button"
              aria-pressed={active}
              className={`ec-filter-pill ${active ? 'ec-filter-pill--active' : ''}`}
              onClick={() => setStatusFilter(opt.key)}
            >
              <span>{opt.label}</span>
              <span className="ec-filter-pill__count">{opt.count}</span>
            </button>
          );
        })}
      </div>

      <div className="ec-toolbar">
        <div className="ec-toolbar__left">
          <input
            type="text"
            className="code-input code-input--sm ec-search-input"
            placeholder="搜索 Topic、载荷类型、入口服务或方法..."
            value={search}
            onChange={(e) => onSearchChange(e.target.value)}
          />
        </div>
        <div className="ec-toolbar__right">
          {effectiveTemplates.map((tpl) => (
            <button
              key={tpl.topic}
              type="button"
              className="code-btn code-btn--secondary code-btn--sm"
              onClick={() => onCreateNew(tpl)}
            >
              {`套用 ${tpl.topic}`}
            </button>
          ))}
          <button
            type="button"
            className="code-btn code-btn--primary code-btn--sm"
            data-testid="btn-new-contract-event-binding"
            onClick={() => onCreateNew()}
          >
            + 新建绑定规则
          </button>
        </div>
      </div>

      {loading ? (
        <div className="code-empty-pane">正在加载绑定规则...</div>
      ) : filteredBindings.length === 0 ? (
        <div className="code-empty-pane">
          {bindings.length === 0
            ? '尚未配置事件绑定规则。可从「事件目录」选中事件一键配置，或点击右上角「+ 新建绑定规则」。'
            : '当前筛选条件下没有匹配的绑定规则。'}
        </div>
      ) : (
        <div className="code-table-wrapper">
          <table className="code-table code-table--compact">
            <thead>
              <tr>
                <th>Topic 与范围</th>
                <th>载荷与关联键</th>
                <th>发布进程 → 订阅进程</th>
                <th>入口范围</th>
                <th>规则状态与控制</th>
                <th>操作</th>
              </tr>
            </thead>
            <tbody>
              {filteredBindings.map((b) => {
                const st = resolveBindingStatus(b);
                const drifted = hasBindingDefinitionDrift(b, catalogs);
                const offsetText =
                  b.correlation_offset === null || b.correlation_offset === undefined
                    ? '未设置偏移'
                    : `偏移 ${b.correlation_offset}B`;
                return (
                  <tr key={String(b.id)}>
                    <td className="code-font-mono">
                      <div>{b.topic}</div>
                      <div className="code-text-xs code-color-muted">
                        {`#${b.id} · ${b.version_id ? `版本 #${b.version_id}` : '全局'}`}
                        {b.controller_role ? ` · ${b.controller_role}` : ''}
                        {b.dependency_group ? ` · 组 ${b.dependency_group}` : ''}
                      </div>
                    </td>
                    <td>
                      <div className="code-font-mono">
                        {b.payload_schema}
                        {b.correlation_field ? ` · ${b.correlation_field}（${offsetText}）` : ''}
                      </div>
                      {drifted && (
                        <div style={{ marginTop: 4 }}>
                          <span className="code-badge code-badge--warning">
                            定义已更新，待复核
                          </span>
                        </div>
                      )}
                    </td>
                    <td>
                      {`${formatProcessLabel(archProcesses, b.publisher_process_id)} → ${formatProcessLabel(archProcesses, b.subscriber_process_id)}`}
                    </td>
                    <td className="code-font-mono">
                      {b.entry_service_name || b.entry_operation ? (
                        `${b.entry_service_name ? `${b.entry_service_name}.` : ''}${b.entry_operation || '*'}`
                      ) : (
                        <span className="ec-empty-hint">自动匹配</span>
                      )}
                    </td>
                    <td>
                      <div className="ec-binding-status-cell">
                        <span className={getBindingStatusBadgeClass(st)}>
                          {formatBindingStatusLabel(st)}
                        </span>
                        <span className={`code-badge ${b.stateful ? 'code-badge--warning' : 'code-badge--neutral'}`}>
                          {b.stateful ? '有状态关联' : '普通通知'}
                        </span>
                        {b.inject_enabled && (
                          <span className="code-badge code-badge--info">允许重放注入</span>
                        )}
                      </div>
                    </td>
                    <td>
                      <div className="ec-actions-cell">
                        {st === 'DRAFT' && (
                          <button
                            type="button"
                            className="code-btn code-btn--primary code-btn--xs"
                            onClick={() => onEdit(b, 'ENABLED')}
                          >
                            审核启用
                          </button>
                        )}
                        <button
                          type="button"
                          className="code-btn code-btn--secondary code-btn--xs"
                          onClick={() => onEdit(b)}
                        >
                          编辑
                        </button>
                        {(isAdmin || b.publisher_process_id || b.subscriber_process_id) && (
                          <button
                            type="button"
                            className="code-btn code-btn--danger code-btn--xs"
                            onClick={() => onDelete(b)}
                          >
                            删除
                          </button>
                        )}
                      </div>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}
    </div>
  );
};

export default EventBindingsTab;

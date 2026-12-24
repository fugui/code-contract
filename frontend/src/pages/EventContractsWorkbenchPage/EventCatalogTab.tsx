import React from 'react';
import { Pagination } from '@code/common';
import { ContractVersionSelect } from '../../components/ContractVersionSelect';
import type { ContractEventCatalog, EventCatalogSummaryDTO } from '../../types';
import {
  formatBindingStatusLabel,
  formatPayloadFormatLabel,
  getBindingStatusBadgeClass,
  getPayloadFormatBadgeClass,
  type CatalogQuickFilter,
} from './eventContractHelpers';

export interface EventCatalogTabProps {
  catalogs: ContractEventCatalog[];
  summary: EventCatalogSummaryDTO;
  total: number;
  page: number;
  pageSize: number;
  loading: boolean;
  versionId?: number;
  search: string;
  quickFilter: CatalogQuickFilter;
  onVersionChange: (vid?: number) => void;
  onSearchChange: (val: string) => void;
  onQuickFilterChange: (filter: CatalogQuickFilter) => void;
  onPageChange: (nextPage: number) => void;
  onPageSizeChange: (nextSize: number) => void;
  onOpenImport: () => void;
  onInspect: (cat: ContractEventCatalog) => void;
  onConfigureBinding: (cat: ContractEventCatalog) => void;
  onViewBindingsForTopic: (topic: string) => void;
  onDelete: (cat: ContractEventCatalog) => void;
}

function renderActorGroup(actors?: string[]) {
  if (!actors || actors.length === 0) {
    return <span className="ec-empty-hint">—</span>;
  }
  const visible = actors.slice(0, 2);
  const rest = actors.length - visible.length;
  return (
    <span className="ec-actor-group" title={actors.join('、')}>
      {visible.map((name) => (
        <span key={name} className="ec-actor-tag">
          {name}
        </span>
      ))}
      {rest > 0 && <span className="ec-actor-tag">{`+${rest}`}</span>}
    </span>
  );
}

export const EventCatalogTab: React.FC<EventCatalogTabProps> = ({
  catalogs,
  summary,
  total,
  page,
  pageSize,
  loading,
  versionId,
  search,
  quickFilter,
  onVersionChange,
  onSearchChange,
  onQuickFilterChange,
  onPageChange,
  onPageSizeChange,
  onOpenImport,
  onInspect,
  onConfigureBinding,
  onViewBindingsForTopic,
  onDelete,
}) => {
  const filterItems: Array<{ key: CatalogQuickFilter; label: string; count: number }> = [
    { key: 'all', label: '全部', count: summary.total },
    { key: 'protobuf', label: 'Protobuf', count: summary.protobuf },
    { key: 'c_struct', label: 'C 结构体', count: summary.c_struct },
    { key: 'raw_bytes', label: '原始字节', count: summary.raw_bytes },
    { key: 'stateful', label: '有状态', count: summary.stateful },
    { key: 'bound', label: '已绑定', count: summary.bound },
    { key: 'dynamic', label: '动态模板', count: summary.dynamic },
  ];

  const renderBindingStatusCell = (cat: ContractEventCatalog) => {
    if (cat.is_dynamic) {
      return <span className="ec-empty-hint">模板不参与绑定</span>;
    }
    const count = cat.binding_count ?? 0;
    if (count === 0) {
      return <span className="code-badge code-badge--neutral">未绑定</span>;
    }
    const statusLabel = formatBindingStatusLabel(cat.binding_status);
    const badgeText =
      cat.binding_status === 'ENABLED'
        ? cat.inject_enabled
          ? '已生效 · 允许注入'
          : '已生效 · 仅归因'
        : statusLabel;
    return (
      <div className="ec-binding-status-cell">
        <button
          type="button"
          className="ec-link-badge-btn"
          title="查看该事件的绑定规则"
          onClick={() => onViewBindingsForTopic(cat.topic)}
        >
          <span className={getBindingStatusBadgeClass(cat.binding_status)}>
            {count > 1 ? `${badgeText} (${count})` : badgeText}
          </span>
        </button>
        {cat.has_definition_drift && (
          <span className="code-badge code-badge--warning" title="当前目录定义已更新，与已生效绑定锁定的版本不一致">
            定义已更新
          </span>
        )}
      </div>
    );
  };

  return (
    <div className="ec-pane" data-testid="contract-event-catalog-pane">
      <div className="ec-filter-pills" role="group" aria-label="事件目录分类筛选">
        {filterItems.map((item) => {
          const active = quickFilter === item.key;
          return (
            <button
              key={item.key}
              type="button"
              data-testid={`catalog-filter-${item.key}`}
              aria-pressed={active}
              className={`ec-filter-pill ${active ? 'ec-filter-pill--active' : ''}`}
              onClick={() => onQuickFilterChange(item.key)}
            >
              <span>{item.label}</span>
              <span className="ec-filter-pill__count">{item.count}</span>
            </button>
          );
        })}
      </div>

      <div className="ec-toolbar">
        <div className="ec-toolbar__left">
          <div className="ec-version-select">
            <ContractVersionSelect
              label="产品版本"
              placeholder="默认版本"
              value={versionId}
              onChange={onVersionChange}
            />
          </div>
          <input
            type="text"
            className="code-input code-input--sm ec-search-input"
            placeholder="搜索 Topic、载荷类型、发布/订阅方或说明..."
            value={search}
            onChange={(e) => onSearchChange(e.target.value)}
          />
        </div>
        <div className="ec-toolbar__right">
          <button
            type="button"
            className="code-btn code-btn--primary code-btn--sm"
            data-testid="btn-open-catalog-import"
            onClick={onOpenImport}
          >
            + 导入事件清单
          </button>
        </div>
      </div>

      {loading ? (
        <div className="code-empty-pane">正在加载事件目录...</div>
      ) : catalogs.length === 0 ? (
        <div className="code-empty-pane">
          {summary.total === 0
            ? '当前产品版本尚无事件目录项，请点击右上角「+ 导入事件清单」导入。'
            : '当前筛选条件下没有匹配的事件目录项。'}
        </div>
      ) : (
        <>
          <div className="code-table-wrapper">
            <table className="code-table code-table--compact">
              <thead>
                <tr>
                  <th>Topic / 模板</th>
                  <th>载荷定义</th>
                  <th>发布方 → 订阅方</th>
                  <th>关联特征</th>
                  <th>绑定状态</th>
                  <th>操作</th>
                </tr>
              </thead>
              <tbody>
                {catalogs.map((cat) => {
                  const hasBindings = !cat.is_dynamic && (cat.binding_count ?? 0) > 0;
                  const formatText = formatPayloadFormatLabel(cat.payload_format);
                  return (
                    <tr key={String(cat.id)}>
                      <td>
                        <button
                          type="button"
                          className="ec-topic-btn"
                          data-testid={`catalog-topic-${cat.topic || cat.topic_pattern}`}
                          onClick={() => onInspect(cat)}
                        >
                          {cat.is_dynamic ? (
                            <span>
                              <span className="code-badge code-badge--info">动态</span>{' '}
                              {cat.topic_pattern}
                            </span>
                          ) : (
                            cat.topic
                          )}
                        </button>
                        {cat.description && (
                          <div className="ec-desc-preview" title={cat.description}>
                            {cat.description}
                          </div>
                        )}
                      </td>
                      <td>
                        <div className="ec-payload-cell">
                          <div className="ec-payload-head">
                            <span className={getPayloadFormatBadgeClass(cat.payload_format)}>
                              {formatText}
                            </span>
                            {cat.payload_type ? (
                              <span className="code-font-mono">
                                {cat.payload_type}
                                {cat.struct_size ? ` · ${cat.struct_size}B` : ''}
                              </span>
                            ) : (
                              <span className="ec-empty-hint">未定义结构</span>
                            )}
                          </div>
                          {cat.proto_file && (
                            <div className="ec-payload-meta code-font-mono">{cat.proto_file}</div>
                          )}
                        </div>
                      </td>
                      <td>
                        {(cat.publishers_hint?.length || cat.subscribers_hint?.length) ? (
                          <span className="ec-actor-flow">
                            {renderActorGroup(cat.publishers_hint)}
                            <span className="ec-actor-arrow">→</span>
                            {renderActorGroup(cat.subscribers_hint)}
                          </span>
                        ) : (
                          <span className="ec-empty-hint">—</span>
                        )}
                      </td>
                      <td>
                        {cat.stateful_hint ? (
                          <span className="code-badge code-badge--warning">
                            {cat.correlation_field_hint
                              ? `有状态 · ${cat.correlation_field_hint}`
                              : '有状态'}
                          </span>
                        ) : (
                          <span className="ec-empty-hint">普通通知</span>
                        )}
                      </td>
                      <td>{renderBindingStatusCell(cat)}</td>
                      <td>
                        <div className="ec-actions-cell">
                          <button
                            type="button"
                            className="code-btn code-btn--secondary code-btn--xs"
                            onClick={() => onInspect(cat)}
                          >
                            详情
                          </button>
                          {!cat.is_dynamic && (
                            hasBindings ? (
                              <button
                                type="button"
                                className="code-btn code-btn--secondary code-btn--xs"
                                onClick={() => onViewBindingsForTopic(cat.topic)}
                              >
                                查看绑定
                              </button>
                            ) : (
                              <button
                                type="button"
                                className="code-btn code-btn--secondary code-btn--xs"
                                onClick={() => onConfigureBinding(cat)}
                              >
                                配置绑定
                              </button>
                            )
                          )}
                          <button
                            type="button"
                            className="code-btn code-btn--danger code-btn--xs"
                            onClick={() => onDelete(cat)}
                          >
                            删除
                          </button>
                        </div>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>

          <div className="ec-pagination-wrap">
            <Pagination
              totalItems={total}
              page={page}
              pageSize={pageSize}
              onPageChange={onPageChange}
              onPageSizeChange={onPageSizeChange}
            />
          </div>
        </>
      )}
    </div>
  );
};

export default EventCatalogTab;

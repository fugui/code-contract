import React, { useEffect, useMemo, useRef, useState } from 'react';
import type { EntityLifecycleChainDTO } from '../../types';

export interface EntityFieldGroup {
  fieldName: string;
  items: EntityLifecycleChainDTO[];
  totalSteps: number;
}

export const DEFAULT_VISIBLE_CAPSULES = 10;
export const MAX_INLINE_FIELD_TABS = 6;

/**
 * 按 field_name 聚合并排序有状态业务实体链：
 * - 组内按命中笔数降序，其次按 entity_value 升序
 * - 组间按总命中笔数降序，其次按实体数量降序，最后按字段名升序
 */
export function groupEntityChainsByField(
  chains: EntityLifecycleChainDTO[]
): EntityFieldGroup[] {
  const groupMap = new Map<string, EntityFieldGroup>();

  for (const chain of chains) {
    const fieldName = chain.field_name || 'unknown';
    const stepCount = chain.steps ? chain.steps.length : 0;
    const existing = groupMap.get(fieldName);
    if (existing) {
      existing.items.push(chain);
      existing.totalSteps += stepCount;
    } else {
      groupMap.set(fieldName, {
        fieldName,
        items: [chain],
        totalSteps: stepCount,
      });
    }
  }

  const groups = Array.from(groupMap.values());
  for (const group of groups) {
    group.items.sort((a, b) => {
      const stepDiff = (b.steps ? b.steps.length : 0) - (a.steps ? a.steps.length : 0);
      if (stepDiff !== 0) return stepDiff;
      return a.entity_value.localeCompare(b.entity_value);
    });
  }

  groups.sort((a, b) => {
    if (b.totalSteps !== a.totalSteps) return b.totalSteps - a.totalSteps;
    if (b.items.length !== a.items.length) return b.items.length - a.items.length;
    return a.fieldName.localeCompare(b.fieldName);
  });

  return groups;
}

/**
 * 跨字段关键字检索实体链（匹配 field_name、entity_value 或 field_name=entity_value）。
 */
export function filterEntityChains(
  chains: EntityLifecycleChainDTO[],
  query: string
): EntityLifecycleChainDTO[] {
  const normalized = query.trim().toLowerCase();
  if (!normalized) return [];

  return chains
    .filter((chain) => {
      const fullText = `${chain.field_name}=${chain.entity_value}`.toLowerCase();
      return (
        chain.field_name.toLowerCase().includes(normalized) ||
        chain.entity_value.toLowerCase().includes(normalized) ||
        fullText.includes(normalized)
      );
    })
    .sort((a, b) => {
      const stepDiff = (b.steps ? b.steps.length : 0) - (a.steps ? a.steps.length : 0);
      if (stepDiff !== 0) return stepDiff;
      return a.entity_key.localeCompare(b.entity_key);
    });
}

/**
 * 生成包含完整键值、笔数及生命线预览的 Tooltip 文本。
 */
export function formatEntityLifecycleTooltip(chain: EntityLifecycleChainDTO): string {
  const steps = chain.steps ?? [];
  const stepCount = steps.length;
  const base = `${chain.field_name}=${chain.entity_value} · ${stepCount} 笔`;

  if (stepCount === 0) {
    return base;
  }

  const maxPreviewSteps = 4;
  const preview = steps
    .slice(0, maxPreviewSteps)
    .map((step) => `${step.operation}(${step.role === 'PRODUCER' ? 'P' : 'C'})`)
    .join(' → ');
  const suffix = stepCount > maxPreviewSteps ? '…' : '';
  return `${base} · ${preview}${suffix}`;
}

interface EntityLifecycleFilterStripProps {
  chains: EntityLifecycleChainDTO[];
  selectedEntityKey?: string;
  onSelectEntityKey: (key: string | undefined) => void;
}

export const EntityLifecycleFilterStrip: React.FC<EntityLifecycleFilterStripProps> = ({
  chains,
  selectedEntityKey,
  onSelectEntityKey,
}) => {
  const [activeField, setActiveField] = useState<string>('');
  const [searchQuery, setSearchQuery] = useState<string>('');
  const [collapsed, setCollapsed] = useState<boolean>(false);
  const [showAllValues, setShowAllValues] = useState<boolean>(false);
  const [moreFieldsOpen, setMoreFieldsOpen] = useState<boolean>(false);
  const moreMenuRef = useRef<HTMLDivElement | null>(null);

  const groups = useMemo(() => groupEntityChainsByField(chains || []), [chains]);

  const selectedChain = useMemo(
    () => (selectedEntityKey ? chains.find((c) => c.entity_key === selectedEntityKey) : undefined),
    [chains, selectedEntityKey]
  );

  // 确保 activeField 在 chains 或选中实体变化时始终落在有效分组上
  const effectiveActiveField = useMemo(() => {
    if (groups.length === 0) return '';
    if (activeField && groups.some((g) => g.fieldName === activeField)) {
      return activeField;
    }
    if (selectedChain && groups.some((g) => g.fieldName === selectedChain.field_name)) {
      return selectedChain.field_name;
    }
    return groups[0].fieldName;
  }, [activeField, groups, selectedChain]);

  // 当选中项变化（例如外部点击清除或切换）时，将聚焦维度同步到选中实体所属字段
  useEffect(() => {
    if (selectedChain?.field_name) {
      setActiveField(selectedChain.field_name);
    }
  }, [selectedChain?.field_name]);

  // 点击外部或按 Esc 关闭更多维度下拉面板
  useEffect(() => {
    if (!moreFieldsOpen) return;

    const handleMouseDown = (event: MouseEvent) => {
      if (moreMenuRef.current && !moreMenuRef.current.contains(event.target as Node)) {
        setMoreFieldsOpen(false);
      }
    };
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        setMoreFieldsOpen(false);
      }
    };

    document.addEventListener('mousedown', handleMouseDown);
    document.addEventListener('keydown', handleKeyDown);
    return () => {
      document.removeEventListener('mousedown', handleMouseDown);
      document.removeEventListener('keydown', handleKeyDown);
    };
  }, [moreFieldsOpen]);

  if (!chains || chains.length === 0) {
    return null;
  }

  const trimmedQuery = searchQuery.trim();
  const hasSearch = trimmedQuery.length > 0;
  const searchResults = hasSearch ? filterEntityChains(chains, trimmedQuery) : [];

  // 计算内联展示的字段 Tab 与溢出字段下拉列表；若当前激活维度在溢出区，替换最后一个内联位保证可见
  let inlineGroups = groups.slice(0, MAX_INLINE_FIELD_TABS);
  let overflowGroups = groups.slice(MAX_INLINE_FIELD_TABS);

  if (overflowGroups.length > 0) {
    const overflowActiveIdx = overflowGroups.findIndex(
      (g) => g.fieldName === effectiveActiveField
    );
    if (overflowActiveIdx >= 0) {
      const displaced = inlineGroups[inlineGroups.length - 1];
      const activeGroup = overflowGroups[overflowActiveIdx];
      inlineGroups = [...inlineGroups.slice(0, -1), activeGroup];
      overflowGroups = [
        ...overflowGroups.slice(0, overflowActiveIdx),
        displaced,
        ...overflowGroups.slice(overflowActiveIdx + 1),
      ];
    }
  }

  const activeGroup =
    groups.find((g) => g.fieldName === effectiveActiveField) || groups[0];
  const displayItems = hasSearch ? searchResults : activeGroup ? activeGroup.items : [];
  const hasOverflowValues = displayItems.length > DEFAULT_VISIBLE_CAPSULES;
  const visibleItems =
    !showAllValues && hasOverflowValues
      ? displayItems.slice(0, DEFAULT_VISIBLE_CAPSULES)
      : displayItems;

  const handleSelectFieldTab = (fieldName: string) => {
    setActiveField(fieldName);
    setSearchQuery('');
    setShowAllValues(false);
    setCollapsed(false);
    setMoreFieldsOpen(false);
  };

  const renderSelectedChip = (compact: boolean) => {
    if (!selectedChain) return null;
    const labelText = `${selectedChain.field_name}=${selectedChain.entity_value}`;
    return (
      <div
        className={`code-entity-selected-chip ${compact ? 'code-entity-selected-chip--compact' : ''}`}
        data-testid={compact ? 'entity-selected-chip-compact' : 'entity-selected-chip'}
        title={`当前已选实体: ${labelText}`}
      >
        <span className="code-entity-selected-chip__prefix">已选:</span>
        <code className="code-entity-selected-chip__value">{labelText}</code>
        <button
          type="button"
          className="code-debug-entity-clear-btn"
          aria-label="清除实体筛选"
          title="清除实体筛选"
          onClick={() => onSelectEntityKey(undefined)}
        >
          ✕
        </button>
      </div>
    );
  };

  return (
    <div
      className="code-debug-entity-strip"
      data-testid="entity-lifecycle-filter-strip"
    >
      {/* 顶部固定单行栏：标题 + 字段维度 Tabs + 搜索 + 折叠开关 */}
      <div className="code-entity-strip__header">
        <div className="code-entity-strip__left">
          <span className="code-entity-strip__title">
            🏷️ 业务实体
            <span className="code-entity-strip__total" title={`共识别 ${groups.length} 类 ${chains.length} 个有状态业务实体`}>
              {chains.length}
            </span>
          </span>

          <div className="code-entity-field-tabs" role="tablist" aria-label="业务实体字段维度">
            {inlineGroups.map((group) => {
              const isActive = !hasSearch && group.fieldName === effectiveActiveField;
              const hasSelectedInGroup = selectedChain?.field_name === group.fieldName;
              return (
                <button
                  key={group.fieldName}
                  type="button"
                  role="tab"
                  aria-selected={isActive}
                  className={`code-entity-field-tab ${isActive ? 'is-active' : ''}`}
                  title={`${group.fieldName}: ${group.items.length} 个实体，共 ${group.totalSteps} 笔调用`}
                  onClick={() => handleSelectFieldTab(group.fieldName)}
                >
                  {hasSelectedInGroup && <span className="code-entity-field-tab__dot" aria-hidden="true" />}
                  <span className="code-entity-field-tab__name">{group.fieldName}</span>
                  <span className="code-entity-field-tab__count">{group.items.length}</span>
                </button>
              );
            })}

            {overflowGroups.length > 0 && (
              <div className="code-entity-more-wrap" ref={moreMenuRef}>
                <button
                  type="button"
                  className={`code-entity-field-tab code-entity-field-tab--more ${moreFieldsOpen ? 'is-open' : ''}`}
                  data-testid="btn-more-entity-fields"
                  aria-expanded={moreFieldsOpen}
                  onClick={() => setMoreFieldsOpen((prev) => !prev)}
                >
                  {`+${overflowGroups.length} 更多 ▾`}
                </button>
                {moreFieldsOpen && (
                  <div className="code-entity-more-menu" role="menu">
                    {overflowGroups.map((group) => {
                      const hasSelectedInGroup = selectedChain?.field_name === group.fieldName;
                      return (
                        <button
                          key={group.fieldName}
                          type="button"
                          role="menuitem"
                          className="code-entity-more-menu__item"
                          onClick={() => handleSelectFieldTab(group.fieldName)}
                        >
                          <span className="code-entity-more-menu__name">
                            {hasSelectedInGroup && (
                              <span className="code-entity-field-tab__dot" aria-hidden="true" />
                            )}
                            {group.fieldName}
                          </span>
                          <span className="code-entity-more-menu__meta">
                            {group.items.length} 个 · {group.totalSteps} 笔
                          </span>
                        </button>
                      );
                    })}
                  </div>
                )}
              </div>
            )}
          </div>
        </div>

        <div className="code-entity-strip__controls">
          {collapsed && !hasSearch && renderSelectedChip(true)}

          <div className="code-entity-search-box">
            <input
              type="text"
              className="code-input code-entity-search-input"
              placeholder="搜实体值..."
              aria-label="搜索有状态业务实体"
              data-testid="entity-search-input"
              value={searchQuery}
              onChange={(e) => {
                setSearchQuery(e.target.value);
                setShowAllValues(false);
              }}
            />
            {hasSearch && (
              <button
                type="button"
                className="code-entity-search-clear"
                aria-label="清空实体搜索"
                onClick={() => setSearchQuery('')}
              >
                ✕
              </button>
            )}
          </div>

          <button
            type="button"
            className="code-entity-collapse-btn"
            data-testid="btn-toggle-entity-strip"
            aria-expanded={!collapsed}
            onClick={() => setCollapsed((prev) => !prev)}
          >
            {collapsed ? '展开 ▾' : '收起 ▴'}
          </button>
        </div>
      </div>

      {/* 下方值胶囊区：收起态仅在存在搜索词时展开命中结果 */}
      {(!collapsed || hasSearch) && (
        <div className="code-entity-strip__body">
          {renderSelectedChip(false)}

          {displayItems.length === 0 ? (
            <div className="code-entity-empty-hint">
              <span>未找到匹配“{trimmedQuery}”的业务实体</span>
              <button
                type="button"
                className="code-entity-inline-action"
                onClick={() => setSearchQuery('')}
              >
                清空搜索
              </button>
            </div>
          ) : (
            <div
              className={`code-entity-capsule-list ${showAllValues ? 'code-entity-capsule-list--expanded' : ''}`}
            >
              {visibleItems.map((chain) => {
                const isSelected = selectedEntityKey === chain.entity_key;
                const stepCount = chain.steps ? chain.steps.length : 0;

                return (
                  <button
                    key={chain.entity_key}
                    type="button"
                    onClick={() => onSelectEntityKey(isSelected ? undefined : chain.entity_key)}
                    className={`code-debug-entity-capsule ${isSelected ? 'active' : ''}`}
                    title={formatEntityLifecycleTooltip(chain)}
                  >
                    {hasSearch && (
                      <span className="code-debug-entity-capsule__field">
                        {chain.field_name}=
                      </span>
                    )}
                    <span className="code-debug-entity-capsule__value">
                      {chain.entity_value}
                    </span>
                    <span className="code-debug-entity-capsule__count">
                      {`${stepCount} 笔`}
                    </span>
                  </button>
                );
              })}

              {hasOverflowValues && (
                <button
                  type="button"
                  className="code-entity-expand-btn"
                  data-testid="btn-toggle-entity-expand"
                  onClick={() => setShowAllValues((prev) => !prev)}
                >
                  {showAllValues ? '收起 ▴' : `展开全部 ${displayItems.length} 个 ▾`}
                </button>
              )}
            </div>
          )}
        </div>
      )}
    </div>
  );
};

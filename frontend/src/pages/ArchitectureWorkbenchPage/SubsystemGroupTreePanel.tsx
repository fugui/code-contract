import React, { useCallback, useEffect, useMemo, useState } from 'react';
import {
  ChevronRight,
  ChevronDown,
  Folder,
  FolderOpen,
  Search,
  Layers,
  FileCode,
  SlidersHorizontal,
  AlertTriangle,
  ExternalLink,
} from 'lucide-react';
import type {
  ArchElementTreeNode,
  DetachedArchProfileDTO,
  Subsystem,
  FunctionalGroupTreeNode,
  Module,
} from '../../types';

export interface SubsystemGroupTreePanelProps {
  panelWidth?: number;

  // ADR-36 只读四级元素树与 DETACHED 孤儿列表（首选数据源）
  elementTree?: ArchElementTreeNode[];
  detachedProfiles?: DetachedArchProfileDTO[];
  onEditProfile?: (node: ArchElementTreeNode) => void;

  // 逻辑架构树兼容数据源与选择回调
  subsystems?: Subsystem[];
  selectedSubsystemId: string;
  onSelectSubsystem: (id: string) => void;
  groupTree?: FunctionalGroupTreeNode[];
  groupTreeMap?: Record<string, FunctionalGroupTreeNode[]>;
  onLoadSubsystemTree?: (subsystemId: string) => Promise<FunctionalGroupTreeNode[]>;
  selectedGroupId: string;
  onSelectGroup: (groupId: string, subsystemId?: string) => void;

  modules?: Module[];
  selectedModuleId?: string;
  onSelectModule?: (moduleId: string) => void;
  onSelectModuleLeaf?: (
    subsystemId: string | number,
    groupId: string | number,
    moduleId: string | number
  ) => void;

  // 兼容旧测试的可选签名（UI 已彻底收敛为只读平台真值源，不渲染写操作按钮）
  isAdmin: boolean;
  onCreateSubsystem?: () => void;
  onEditSubsystem?: (sub: Subsystem) => void;
  onDeleteSubsystem?: (id: string) => void;
  onCreateGroup?: (parentId?: string | null, targetSubsystemId?: string) => void;
  onEditGroup?: (group: FunctionalGroupTreeNode) => void;
  onMoveGroup?: (group: FunctionalGroupTreeNode) => void;
  onDeleteGroup?: (id: string) => void;
  onCreateModule?: (groupId: string) => void;
  onEditModule?: (mod: Module) => void;
  onDeleteModule?: (moduleId: string) => void;
}

function isTextMatch(text?: string, query?: string): boolean {
  if (!text || !query) return false;
  return text.toLowerCase().includes(query.toLowerCase());
}

function collectMatchingElementAncestors(
  node: ArchElementTreeNode,
  query: string,
  expandSubIds: Set<string>,
  expandGrpIds: Set<string>
): boolean {
  const selfMatch =
    isTextMatch(node.name, query) ||
    isTextMatch(node.code, query) ||
    isTextMatch(node.identifier, query);
  let childMatched = false;
  for (const ch of node.children || []) {
    if (collectMatchingElementAncestors(ch, query, expandSubIds, expandGrpIds)) {
      childMatched = true;
    }
  }
  const hit = selfMatch || childMatched;
  if (hit && childMatched) {
    if (node.type === 'subsystem') {
      expandSubIds.add(String(node.id));
    } else if (node.type === 'group') {
      expandGrpIds.add(String(node.id));
    }
  }
  return hit;
}

function checkGroupTreeMatch(
  nodes: FunctionalGroupTreeNode[],
  modulesByGroupId: Map<string, Module[]>,
  query: string,
  toExpand: Set<string>
): boolean {
  let matched = false;
  for (const node of nodes) {
    const nameMatch = isTextMatch(node.name, query) || isTextMatch(node.code, query);
    const nodeMods = modulesByGroupId.get(String(node.id)) || [];
    const modMatch = nodeMods.some((m) => isTextMatch(m.name, query) || isTextMatch(m.code, query));

    let childMatched = false;
    if (node.children && node.children.length > 0) {
      if (checkGroupTreeMatch(node.children, modulesByGroupId, query, toExpand)) {
        childMatched = true;
      }
    }

    if (nameMatch || modMatch || childMatched) {
      toExpand.add(String(node.id));
      matched = true;
    }
  }
  return matched;
}

export const SubsystemGroupTreePanel: React.FC<SubsystemGroupTreePanelProps> = ({
  panelWidth,
  elementTree,
  detachedProfiles = [],
  onEditProfile,
  subsystems = [],
  selectedSubsystemId,
  onSelectSubsystem,
  groupTree = [],
  groupTreeMap = {},
  onLoadSubsystemTree,
  selectedGroupId,
  onSelectGroup,
  modules = [],
  selectedModuleId = '',
  onSelectModule,
  onSelectModuleLeaf,
  isAdmin,
}) => {
  const [expandedSubsystemIds, setExpandedSubsystemIds] = useState<Set<string>>(() => new Set());
  const [expandedGroupIds, setExpandedGroupIds] = useState<Set<string>>(() => new Set());
  const [searchQuery, setSearchQuery] = useState('');

  // 将传入的只读元素树或旧版扁平数据统一为可读树
  const normalizedTree = useMemo<ArchElementTreeNode[]>(() => {
    if (elementTree !== undefined) {
      return elementTree;
    }
    const buildGroupNode = (
      g: FunctionalGroupTreeNode,
      modsByGroup: Map<string, Module[]>
    ): ArchElementTreeNode => {
      const grpMods = modsByGroup.get(String(g.id)) || [];
      const childGroups = (g.children || []).map((c) => buildGroupNode(c, modsByGroup));
      const modChildren: ArchElementTreeNode[] = grpMods.map((m) => ({
        id: Number(m.id) || 0,
        identifier: m.code,
        code: m.code,
        name: m.name,
        name_cn: m.name,
        name_en: '',
        type: 'module',
        parent_id: Number(g.id) || null,
        subsystem_id: Number(g.subsystem_id) || undefined,
        layer_level: m.layer_level ?? 0,
        effective_layer: m.effective_layer ?? m.layer_level ?? 0,
        module_kind: m.module_kind || 'BUSINESS',
        status: m.status || 'ACTIVE',
        bound_process_count:
          m.bound_process_count ??
          (m.arch_process_ids ? m.arch_process_ids.length : m.arch_process_id ? 1 : 0),
        service_count: m.service_count ?? m.services_count ?? 0,
        recommendation_count: m.recommendation_count ?? 0,
        children: [],
      }));
      return {
        id: Number(g.id) || 0,
        identifier: g.code,
        code: g.code,
        name: g.name,
        name_cn: g.name,
        name_en: '',
        type: 'group',
        parent_id: g.parent_id ? Number(g.parent_id) : null,
        subsystem_id: Number(g.subsystem_id) || undefined,
        layer_level: 0,
        effective_layer: 0,
        status: 'ACTIVE',
        bound_process_count: 0,
        service_count: 0,
        recommendation_count: 0,
        children: [...childGroups, ...modChildren],
      };
    };

    const modsByGroup = new Map<string, Module[]>();
    const directModsBySub = new Map<string, Module[]>();
    for (const m of modules) {
      if (m.group_id) {
        const gid = String(m.group_id);
        if (!modsByGroup.has(gid)) modsByGroup.set(gid, []);
        modsByGroup.get(gid)!.push(m);
      } else if (m.subsystem_id) {
        const sid = String(m.subsystem_id);
        if (!directModsBySub.has(sid)) directModsBySub.set(sid, []);
        directModsBySub.get(sid)!.push(m);
      }
    }

    return subsystems.map((sub) => {
      const subIdStr = String(sub.id);
      const rawGroups =
        groupTreeMap[subIdStr] ??
        (String(selectedSubsystemId) === subIdStr ? groupTree : []);
      const directMods = directModsBySub.get(subIdStr) || [];
      return {
        id: Number(sub.id) || 0,
        identifier: sub.code,
        code: sub.code,
        name: sub.name,
        name_cn: sub.name,
        name_en: '',
        type: 'subsystem',
        layer_level: sub.layer_level ?? 0,
        effective_layer: sub.layer_level ?? 0,
        status: 'ACTIVE',
        bound_process_count: 0,
        service_count: 0,
        recommendation_count: 0,
        children: [
          ...rawGroups.map((g) => buildGroupNode(g, modsByGroup)),
          ...directMods.map(
            (m): ArchElementTreeNode => ({
              id: Number(m.id) || 0,
              identifier: m.code,
              code: m.code,
              name: m.name,
              name_cn: m.name,
              name_en: '',
              type: 'module',
              parent_id: Number(sub.id) || null,
              subsystem_id: Number(sub.id) || undefined,
              layer_level: m.layer_level ?? 0,
              effective_layer: m.effective_layer ?? m.layer_level ?? 0,
              module_kind: m.module_kind || 'BUSINESS',
              status: m.status || 'ACTIVE',
              bound_process_count: m.bound_process_count ?? (m.arch_process_id ? 1 : 0),
              service_count: m.service_count ?? m.services_count ?? 0,
              recommendation_count: m.recommendation_count ?? 0,
              children: [],
            })
          ),
        ],
      };
    });
  }, [elementTree, subsystems, groupTreeMap, groupTree, selectedSubsystemId, modules]);

  // 旧版仅传 subsystems/groupTree 时的搜索兼容索引
  const modulesByGroupId = useMemo(() => {
    const map = new Map<string, Module[]>();
    for (const m of modules) {
      if (!m.group_id) continue;
      const gid = String(m.group_id);
      if (!map.has(gid)) map.set(gid, []);
      map.get(gid)!.push(m);
    }
    return map;
  }, [modules]);

  const getSubsystemGroupTree = useCallback(
    (subsystemId: string | number): FunctionalGroupTreeNode[] => {
      const subIdStr = String(subsystemId);
      if (groupTreeMap[subIdStr]) return groupTreeMap[subIdStr];
      if (String(selectedSubsystemId) === subIdStr) return groupTree;
      return [];
    },
    [groupTreeMap, selectedSubsystemId, groupTree]
  );

  // 自动展开当前选中链路
  useEffect(() => {
    if (selectedSubsystemId) {
      setExpandedSubsystemIds((prev) => {
        if (prev.has(String(selectedSubsystemId))) return prev;
        const next = new Set(prev);
        next.add(String(selectedSubsystemId));
        return next;
      });
      if (elementTree === undefined && !groupTreeMap[String(selectedSubsystemId)] && onLoadSubsystemTree) {
        void onLoadSubsystemTree(String(selectedSubsystemId));
      }
    }
    if (selectedGroupId) {
      setExpandedGroupIds((prev) => {
        if (prev.has(String(selectedGroupId))) return prev;
        const next = new Set(prev);
        next.add(String(selectedGroupId));
        return next;
      });
    }
  }, [selectedSubsystemId, selectedGroupId, elementTree, groupTreeMap, onLoadSubsystemTree]);

  // 响应搜索并展开命中节点祖先
  useEffect(() => {
    const q = searchQuery.trim();
    if (!q) return;

    const toExpandSubs = new Set<string>();
    const toExpandGrps = new Set<string>();

    if (elementTree !== undefined) {
      for (const sub of elementTree) {
        collectMatchingElementAncestors(sub, q, toExpandSubs, toExpandGrps);
      }
    } else {
      for (const sub of subsystems) {
        const subIdStr = String(sub.id);
        const subTree = getSubsystemGroupTree(sub.id);
        const subMatched = isTextMatch(sub.name, q) || isTextMatch(sub.code, q);
        const groupMatched = checkGroupTreeMatch(subTree, modulesByGroupId, q, toExpandGrps);
        if (subMatched || groupMatched) {
          toExpandSubs.add(subIdStr);
        }
      }
    }

    setExpandedSubsystemIds(toExpandSubs);
    setExpandedGroupIds(toExpandGrps);
  }, [searchQuery, elementTree, subsystems, getSubsystemGroupTree, modulesByGroupId]);

  const toggleSubsystemExpand = (id: string | number, e?: React.MouseEvent) => {
    e?.stopPropagation();
    const idStr = String(id);
    setExpandedSubsystemIds((prev) => {
      const next = new Set(prev);
      if (next.has(idStr)) {
        next.delete(idStr);
      } else {
        next.add(idStr);
        if (elementTree === undefined && !groupTreeMap[idStr] && onLoadSubsystemTree) {
          void onLoadSubsystemTree(idStr);
        }
      }
      return next;
    });
  };

  const toggleGroupExpand = (id: string | number, e?: React.MouseEvent) => {
    e?.stopPropagation();
    const idStr = String(id);
    setExpandedGroupIds((prev) => {
      const next = new Set(prev);
      if (next.has(idStr)) next.delete(idStr);
      else next.add(idStr);
      return next;
    });
  };

  const filteredSubsystems = useMemo(() => {
    const q = searchQuery.trim();
    if (!q) return normalizedTree;
    return normalizedTree.filter((sub) =>
      collectMatchingElementAncestors(sub, q, new Set<string>(), new Set<string>())
    );
  }, [normalizedTree, searchQuery]);

  const countModulesInNode = useCallback((node: ArchElementTreeNode): number => {
    if (node.type === 'module') return 1;
    let total = 0;
    for (const ch of node.children || []) {
      total += countModulesInNode(ch);
    }
    return total;
  }, []);

  const renderModuleLeaf = (
    mod: ArchElementTreeNode,
    subsystemId: number | string,
    groupId: number | string
  ) => {
    const isSelected = String(selectedModuleId) === String(mod.id);
    const isContractLib = mod.module_kind === 'CONTRACT_LIB';
    const isDetached = mod.status === 'DETACHED';
    return (
      <div
        key={`mod-${mod.id}`}
        className={`code-tree-node code-tree-node--module ${isSelected ? 'code-tree-node--selected' : ''}`}
        data-testid={`tree-module-node-${mod.id}`}
        title={`${mod.name} (${mod.code || mod.identifier})`}
        onClick={(e) => {
          e.stopPropagation();
          if (onSelectModuleLeaf) {
            onSelectModuleLeaf(subsystemId, groupId, mod.id);
          } else if (onSelectModule) {
            onSelectModule(String(mod.id));
          }
        }}
      >
        <div className="code-tree-node__left">
          <span className="code-tree-expand-placeholder" aria-hidden="true" />
          <FileCode size={14} className="code-tree-icon code-tree-icon--module" />
          <span className="code-tree-node__name" title={`${mod.name} (${mod.code || mod.identifier})`}>
            {mod.name}
          </span>
          <span className="code-tree-node__code-chip" title={mod.code || mod.identifier}>
            {mod.code || mod.identifier}
          </span>
          {mod.effective_layer > 0 && (
            <span className="code-tree-node__badge" title={`逻辑层级 L${mod.effective_layer}`}>
              L{mod.effective_layer}
            </span>
          )}
          {isContractLib ? (
            <span className="code-tree-node__badge" title="共享接口契约库">
              «interface»
            </span>
          ) : (
            <span
              className="code-tree-node__badge"
              title={`已绑定 ${mod.bound_process_count} 个标准物理进程`}
            >
              {mod.bound_process_count} 进程
            </span>
          )}
          {mod.recommendation_count > 0 && (
            <span
              className="code-tree-node__badge"
              style={{ color: 'var(--color-primary)', fontWeight: 600 }}
              title={`${mod.recommendation_count} 条智能绑定推荐待确认`}
            >
              +{mod.recommendation_count} 推荐
            </span>
          )}
          {isDetached && (
            <span className="code-tree-node__badge" style={{ color: 'var(--color-warning)' }}>
              DETACHED
            </span>
          )}
        </div>

        {isAdmin && onEditProfile && (
          <div className="code-tree-node__actions" onClick={(e) => e.stopPropagation()}>
            <button
              type="button"
              className="code-tree-action-btn"
              onClick={() => onEditProfile(mod)}
              title="配置模块契约属性 (层级 / 类型)"
              data-testid={`edit-profile-btn-${mod.id}`}
            >
              <SlidersHorizontal size={13} />
            </button>
          </div>
        )}
      </div>
    );
  };

  const renderGroupNode = (
    node: ArchElementTreeNode,
    currentSubsystemId: number | string
  ): React.ReactNode => {
    const nodeIdStr = String(node.id);
    const childGroups = (node.children || []).filter((c) => c.type === 'group');
    const groupMods = (node.children || []).filter((c) => c.type === 'module');
    const hasChildren = childGroups.length > 0;
    const hasModules = groupMods.length > 0;
    const hasExpandableContent = hasChildren || hasModules;

    const isExpanded = expandedGroupIds.has(nodeIdStr) || Boolean(searchQuery.trim());
    const isSelected = String(selectedGroupId) === nodeIdStr;

    return (
      <div key={`grp-${node.id}`} className="code-tree-node-wrapper code-tree-node-wrapper--group">
        <div
          className={`code-tree-node code-tree-node--group ${isSelected ? 'code-tree-node--selected' : ''}`}
          title={`${node.name} (${node.code || node.identifier})`}
          onClick={() => onSelectGroup(nodeIdStr, String(currentSubsystemId))}
        >
          <div className="code-tree-node__left">
            {hasExpandableContent ? (
              <button
                type="button"
                className="code-tree-expand-btn"
                onClick={(e) => toggleGroupExpand(node.id, e)}
                title={isExpanded ? '折叠' : '展开'}
              >
                {isExpanded ? <ChevronDown size={14} /> : <ChevronRight size={14} />}
              </button>
            ) : (
              <span className="code-tree-expand-placeholder" aria-hidden="true" />
            )}
            {isExpanded ? (
              <FolderOpen size={16} className="code-tree-icon code-tree-icon--group code-tree-icon--open" />
            ) : (
              <Folder size={16} className="code-tree-icon code-tree-icon--group" />
            )}
            <span className="code-tree-node__name" title={`${node.name} (${node.code || node.identifier})`}>
              {node.name}
            </span>
            <span className="code-tree-node__code-chip" title={node.code || node.identifier}>
              {node.code || node.identifier}
            </span>
            {hasModules && <span className="code-tree-node__badge">{groupMods.length} 模块</span>}
          </div>
        </div>

        {isExpanded && (
          <div className="code-tree-children code-tree-children--group">
            {childGroups.map((child) => renderGroupNode(child, currentSubsystemId))}
            {hasModules && (
              <div className="code-tree-modules-container">
                {groupMods.map((mod) => renderModuleLeaf(mod, currentSubsystemId, node.id))}
              </div>
            )}
          </div>
        )}
      </div>
    );
  };

  const renderSubsystemNode = (sub: ArchElementTreeNode) => {
    const subIdStr = String(sub.id);
    const childGroups = (sub.children || []).filter((c) => c.type === 'group');
    const directModules = (sub.children || []).filter((c) => c.type === 'module');
    const hasContent = childGroups.length > 0 || directModules.length > 0;
    const isExpanded = expandedSubsystemIds.has(subIdStr) || Boolean(searchQuery.trim());
    const isSelected = String(selectedSubsystemId) === subIdStr;
    const totalMods = countModulesInNode(sub);

    return (
      <div key={`sub-${sub.id}`} className="code-tree-node-wrapper code-tree-node-wrapper--subsystem">
        <div
          className={`code-tree-node code-tree-node--subsystem ${isSelected ? 'code-tree-node--selected' : ''}`}
          title={`${sub.name} (${sub.code || sub.identifier})`}
          onClick={() => {
            onSelectSubsystem(subIdStr);
            if (!expandedSubsystemIds.has(subIdStr)) {
              toggleSubsystemExpand(sub.id);
            }
          }}
        >
          <div className="code-tree-node__left">
            <button
              type="button"
              className="code-tree-expand-btn"
              onClick={(e) => toggleSubsystemExpand(sub.id, e)}
              title={isExpanded ? '折叠' : '展开'}
            >
              {isExpanded ? <ChevronDown size={14} /> : <ChevronRight size={14} />}
            </button>
            <Layers size={16} className="code-tree-icon code-tree-icon--subsystem" />
            <span className="code-tree-node__name" title={`${sub.name} (${sub.code || sub.identifier})`}>
              {sub.name}
            </span>
            <span className="code-tree-node__code-chip" title={sub.code || sub.identifier}>
              {sub.code || sub.identifier}
            </span>
            {sub.effective_layer > 0 && (
              <span className="code-tree-node__badge">L{sub.effective_layer}</span>
            )}
            {totalMods > 0 && (
              <span className="code-tree-node__badge">{totalMods}</span>
            )}
          </div>

          {isAdmin && onEditProfile && (
            <div className="code-tree-node__actions" onClick={(e) => e.stopPropagation()}>
              <button
                type="button"
                className="code-tree-action-btn"
                onClick={() => onEditProfile(sub)}
                title="配置子系统层级 (layer_level)"
                data-testid={`edit-profile-btn-${sub.id}`}
              >
                <SlidersHorizontal size={13} />
              </button>
            </div>
          )}
        </div>

        {isExpanded && (
          <div className="code-tree-children code-tree-children--subsystem">
            {hasContent ? (
              <>
                {childGroups.map((grp) => renderGroupNode(grp, sub.id))}
                {directModules.length > 0 && (
                  <div className="code-tree-modules-container" data-testid={`direct-modules-${sub.id}`}>
                    {directModules.map((mod) => renderModuleLeaf(mod, sub.id, ''))}
                  </div>
                )}
              </>
            ) : (
              <div className="code-tree-empty-sub">暂无功能模块或功能组</div>
            )}
          </div>
        )}
      </div>
    );
  };

  return (
    <div
      className="code-tree-panel"
      style={panelWidth ? { width: `${panelWidth}px` } : undefined}
      data-testid="arch-elements-tree-panel"
    >
      <div className="code-tree-panel__header">
        <h3 className="code-tree-panel__title">逻辑架构元素树</h3>
        <span className="code-badge code-badge--secondary" title="逻辑架构由 CodeBench 平台统一维护">
          CodeBench 只读真值
        </span>
      </div>

      <div
        className="code-alert-banner code-alert-banner--info"
        data-testid="codebench-ssot-banner"
        style={{
          margin: '0 0.75rem 0.5rem',
          padding: '0.45rem 0.65rem',
          fontSize: '0.75rem',
          display: 'flex',
          alignItems: 'center',
          justifyContent: 'space-between',
          gap: '0.4rem',
        }}
      >
        <span>逻辑架构（产品/子系统/模块）由 CodeBench 统一维护（请管理员调整），此处聚焦层级、N:M 物理绑定与契约治理。</span>
        <a
          href="/admin/teams/architecture"
          target="_blank"
          rel="noreferrer"
          className="code-btn-text"
          style={{ display: 'inline-flex', alignItems: 'center', gap: 2, whiteSpace: 'nowrap' }}
          title="前往 CodeBench 平台架构管理（请管理员调整）"
        >
          <span>去平台</span>
          <ExternalLink size={11} />
        </a>
      </div>

      <div className="code-tree-search-wrapper">
        <Search size={14} className="code-tree-search-icon" />
        <input
          type="text"
          className="code-tree-search-input"
          placeholder="搜索子系统、功能组、功能模块..."
          value={searchQuery}
          onChange={(e) => setSearchQuery(e.target.value)}
        />
      </div>

      <div className="code-tree-list-container">
        {filteredSubsystems.length > 0 ? (
          filteredSubsystems.map((sub) => renderSubsystemNode(sub))
        ) : normalizedTree.length === 0 ? (
          <div className="code-tree-empty">当前产品下暂无逻辑架构元素</div>
        ) : (
          <div className="code-tree-empty">无匹配的架构元素</div>
        )}

        {detachedProfiles.length > 0 && (
          <div
            data-testid="detached-profiles-panel"
            style={{
              marginTop: '0.75rem',
              padding: '0.6rem',
              borderRadius: 'var(--radius-sm, 6px)',
              border: '1px solid var(--color-warning)',
              background: 'rgba(245, 158, 11, 0.08)',
              fontSize: '0.75rem',
            }}
          >
            <div style={{ display: 'flex', alignItems: 'center', gap: 4, fontWeight: 600, color: 'var(--color-warning)', marginBottom: 4 }}>
              <AlertTriangle size={13} />
              <span>已断链元素 ({detachedProfiles.length})</span>
            </div>
            {detachedProfiles.map((dp) => (
              <div
                key={dp.id}
                style={{
                  padding: '0.25rem 0',
                  borderTop: '1px solid var(--color-border-primary)',
                  display: 'flex',
                  justifyContent: 'space-between',
                  gap: 6,
                }}
              >
                <span title={dp.cached_identifier}>
                  {dp.cached_name || dp.cached_identifier} ({dp.element_type})
                </span>
                <span className="code-color-muted">{dp.bound_process_count} 绑 / {dp.service_count} 契</span>
              </div>
            ))}
          </div>
        )}
      </div>
    </div>
  );
};

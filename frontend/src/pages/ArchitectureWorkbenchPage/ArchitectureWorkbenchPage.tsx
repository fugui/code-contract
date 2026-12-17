import React, { useCallback, useEffect, useMemo, useState } from 'react';
import { useSearchParams } from 'react-router-dom';
import { Inbox, Layers, Server } from 'lucide-react';
import { Drawer, Modal } from '@code/common';
import { ApiRequestError } from '../../api/client';
import { useToast } from '../../utils/toast';
import { useModuleUser } from '../../context/ModuleUserContext';
import { useProductContext } from '../../context/ProductContext';
import * as archApi from '../../api/arch';
import * as agentApi from '../../api/agent';
import type {
  ArchElementTreeNode,
  DetachedArchProfileDTO,
  ModuleProcessBindingDTO,
  Subsystem,
  FunctionalGroupTreeNode,
  Module,
  ModuleKind,
  ModuleService,
  ModuleDependency,
  Process,
  ArchProcessGroup,
  ArchProcess,
  ArchProcessDetailDTO,
  AutoPinnedOverride,
  NoiseDependencyConflictDTO,
} from '../../types';
import { SubsystemGroupTreePanel } from './SubsystemGroupTreePanel';
import { ModuleContractDetailPane } from './ModuleContractDetailPane';
import { ArchProcessTreePanel } from './ArchProcessTreePanel';
import { ArchProcessDetailPane } from './ArchProcessDetailPane';
import { ContractEventBindingsPane } from './ContractEventBindingsPane';
import { flattenElementsTree } from './elements';
import { ModuleLink } from '../../components/ModuleLink';
import { InboxCountBadge } from './DiscoveryInboxParts';

function parseArchTreeViewParam(raw: string | null): 'logical' | 'physical' | 'event_bindings' {
  if (raw === 'physical') return 'physical';
  if (raw === 'event_bindings') return 'event_bindings';
  return 'logical';
}

function findGroupInTree(
  nodes: FunctionalGroupTreeNode[],
  targetId: string | number
): FunctionalGroupTreeNode | null {
  const targetStr = String(targetId);
  for (const node of nodes) {
    if (String(node.id) === targetStr) return node;
    if (node.children && node.children.length > 0) {
      const found = findGroupInTree(node.children, targetId);
      if (found) return found;
    }
  }
  return null;
}

const DEFAULT_TREE_WIDTH = 380;
const MIN_TREE_WIDTH = 280;
const MAX_TREE_WIDTH = 640;

export const ArchitectureWorkbenchPage: React.FC = () => {
  const [searchParams, setSearchParams] = useSearchParams();
  const { user } = useModuleUser();
  const { activeProductId } = useProductContext();
  const toast = useToast();
  const isAdmin = Boolean(user?.is_module_admin || user?.is_super_admin);

  // URL 状态读取
  const urlSubsystemId = searchParams.get('subsystem_id') || '';
  const urlGroupId = searchParams.get('group_id') || '';
  const urlModuleId = searchParams.get('module_id') || '';

  // 基础数据状态（ADR-36 平台只读逻辑树 + Profile 扩展 + N:M 物理绑定）
  const [elementTree, setElementTree] = useState<ArchElementTreeNode[]>([]);
  const [detachedProfiles, setDetachedProfiles] = useState<DetachedArchProfileDTO[]>([]);
  const [subsystems, setSubsystems] = useState<Subsystem[]>([]);
  const [selectedSubsystemId, setSelectedSubsystemId] = useState<string>(urlSubsystemId);
  const [groupTree, setGroupTree] = useState<FunctionalGroupTreeNode[]>([]);
  const [groupTreeMap, setGroupTreeMap] = useState<Record<string, FunctionalGroupTreeNode[]>>({});
  const [selectedGroupId, setSelectedGroupId] = useState<string>(urlGroupId);
  const [subsystemModules, setSubsystemModules] = useState<Module[]>([]);
  const [selectedModuleId, setSelectedModuleId] = useState<string>(urlModuleId);
  const [selectedModule, setSelectedModule] = useState<Module | null>(null);
  const [services, setServices] = useState<ModuleService[]>([]);
  const [dependencies, setDependencies] = useState<ModuleDependency[]>([]);
  const [allBindings, setAllBindings] = useState<ModuleProcessBindingDTO[]>([]);

  // 物理进程只读列表（供模块装配/绑定使用）
  const [processes, setProcesses] = useState<Process[]>([]);
  const [allArchProcesses, setAllArchProcesses] = useState<ArchProcess[]>([]);

  // ADR-36 契约扩展属性编辑抽屉 (layer_level / module_kind)
  const [profileDrawerOpen, setProfileDrawerOpen] = useState(false);
  const [editingProfileTarget, setEditingProfileTarget] = useState<{
    id: string | number;
    name: string;
    code: string;
    type: 'subsystem' | 'module';
    layer_level?: number;
    module_kind?: ModuleKind;
  } | null>(null);
  const [profileForm, setProfileForm] = useState<{
    layer_level: string;
    module_kind: ModuleKind;
  }>({
    layer_level: '0',
    module_kind: 'BUSINESS',
  });
  const [savingProfile, setSavingProfile] = useState(false);
  // 视图模式: 逻辑模块、标准进程与契约事件绑定
  const initialTree = parseArchTreeViewParam(searchParams.get('tree'));
  const [treeView, setTreeView] = useState<'logical' | 'physical' | 'event_bindings'>(initialTree);
  const [inboxPendingCount, setInboxPendingCount] = useState<number>(0);

  // 物理进程蓝图数据状态
  const urlProcessId = searchParams.get('process_id') || '';
  const [archProcessGroups, setArchProcessGroups] = useState<ArchProcessGroup[]>([]);
  const [selectedArchProcessId, setSelectedArchProcessId] = useState<string>(urlProcessId);
  const [selectedArchProcessDetail, setSelectedArchProcessDetail] = useState<ArchProcessDetailDTO | null>(null);
  const [autoPinnedOverrides, setAutoPinnedOverrides] = useState<AutoPinnedOverride[]>([]);
  const [expandGroupSignal, setExpandGroupSignal] = useState<{ groupId: string; seq: number } | null>(null);
  const [quickMoveUndo, setQuickMoveUndo] = useState<{
    processId: string;
    originGroupId: string;
    originGroupName: string;
    targetGroupName: string;
    processName: string;
  } | null>(null);
  const [archNoiseConflict, setArchNoiseConflict] = useState<{
    mode: 'create' | 'update';
    service?: ModuleService;
    payload: {
      service_name?: string;
      contract_id?: string | number | null;
      impl_key?: string | null;
      diff_ignore_paths?: string[];
      is_noise_service?: boolean;
      description?: string;
    };
    conflicts: NoiseDependencyConflictDTO[];
  } | null>(null);
  const [confirmingArchConflict, setConfirmingArchConflict] = useState(false);

  useEffect(() => {
    if (!quickMoveUndo) return;
    const timer = window.setTimeout(() => {
      setQuickMoveUndo(null);
    }, 8000);
    return () => window.clearTimeout(timer);
  }, [quickMoveUndo]);

  // 物理进程组抽屉
  const [archGroupDrawerOpen, setArchGroupDrawerOpen] = useState(false);
  const [editingArchGroup, setEditingArchGroup] = useState<ArchProcessGroup | null>(null);
  const [archGroupForm, setArchGroupForm] = useState({ code: '', name: '', sort_order: 1, description: '' });

  // 物理进程抽屉
  const [archProcessDrawerOpen, setArchProcessDrawerOpen] = useState(false);
  const [editingArchProcess, setEditingArchProcess] = useState<ArchProcess | null>(null);
  const [archProcessForm, setArchProcessForm] = useState({
    group_id: '',
    code: '',
    name: '',
    default_listen_port: 8080,
    default_cmd_pattern: '',
    sort_order: 1,
    description: '',
  });

  // 左侧架构树面板宽度与拖拽调整 (支持持久化与双击复位)
  const [treePanelWidth, setTreePanelWidth] = useState<number>(() => {
    try {
      const saved = localStorage.getItem('code_arch_tree_panel_width');
      if (saved) {
        const parsed = parseInt(saved, 10);
        if (!isNaN(parsed) && parsed >= MIN_TREE_WIDTH && parsed <= MAX_TREE_WIDTH) {
          return parsed;
        }
      }
    } catch {
      // 容错
    }
    return DEFAULT_TREE_WIDTH;
  });
  const [isDraggingTreeWidth, setIsDraggingTreeWidth] = useState(false);

  const handleStartResizeTree = useCallback((e: React.MouseEvent) => {
    e.preventDefault();
    setIsDraggingTreeWidth(true);
    const startX = e.clientX;
    const startWidth = treePanelWidth;

    document.body.style.cursor = 'col-resize';
    document.body.style.userSelect = 'none';

    const handleMouseMove = (moveEvent: MouseEvent) => {
      const deltaX = moveEvent.clientX - startX;
      const newWidth = Math.min(MAX_TREE_WIDTH, Math.max(MIN_TREE_WIDTH, startWidth + deltaX));
      setTreePanelWidth(newWidth);
    };

    const handleMouseUp = (upEvent: MouseEvent) => {
      window.removeEventListener('mousemove', handleMouseMove);
      window.removeEventListener('mouseup', handleMouseUp);
      document.body.style.cursor = '';
      document.body.style.userSelect = '';
      setIsDraggingTreeWidth(false);

      const deltaX = upEvent.clientX - startX;
      const finalWidth = Math.min(MAX_TREE_WIDTH, Math.max(MIN_TREE_WIDTH, startWidth + deltaX));
      try {
        localStorage.setItem('code_arch_tree_panel_width', String(finalWidth));
      } catch {
        // 容错
      }
    };

    window.addEventListener('mousemove', handleMouseMove);
    window.addEventListener('mouseup', handleMouseUp);
  }, [treePanelWidth]);

  const handleResetTreeWidth = useCallback(() => {
    setTreePanelWidth(DEFAULT_TREE_WIDTH);
    try {
      localStorage.setItem('code_arch_tree_panel_width', String(DEFAULT_TREE_WIDTH));
    } catch {
      // 容错
    }
  }, []);

  // 更新 URL Search Params 辅助函数
  const updateParams = useCallback(
    (updates: Record<string, string | null | undefined>) => {
      setSearchParams((prev) => {
        const next = new URLSearchParams(prev);
        let changed = false;
        Object.entries(updates).forEach(([k, v]) => {
          const oldV = next.get(k);
          if (v !== undefined && v !== null && v !== '') {
            if (oldV !== String(v)) {
              next.set(k, String(v));
              changed = true;
            }
          } else if (oldV !== null) {
            next.delete(k);
            changed = true;
          }
        });
        return changed ? next : prev;
      });
    },
    [setSearchParams]
  );

  // 监听浏览器 URL 变化
  useEffect(() => {
    const subId = searchParams.get('subsystem_id') || '';
    const grpId = searchParams.get('group_id') || '';
    const modId = searchParams.get('module_id') || '';
    const tree = parseArchTreeViewParam(searchParams.get('tree'));
    const procId = searchParams.get('process_id') || '';

    setTreeView((prev) => (prev !== tree ? tree : prev));
    if (subId) setSelectedSubsystemId((prev) => (String(prev) === String(subId) ? prev : String(subId)));
    if (grpId) setSelectedGroupId((prev) => (String(prev) === String(grpId) ? prev : String(grpId)));
    if (modId) setSelectedModuleId((prev) => (String(prev) === String(modId) ? prev : String(modId)));
    if (procId) setSelectedArchProcessId((prev) => (String(prev) === String(procId) ? prev : String(procId)));
  }, [searchParams]);

  // 加载当前产品平台四级只读逻辑架构树
  const loadElementsTree = useCallback(async () => {
    try {
      if (typeof archApi.getArchElementsTree === 'function') {
        const res = await archApi.getArchElementsTree();
        const items = res.items ?? [];
        setElementTree(items);
        setDetachedProfiles(res.detached_profiles ?? []);
        const flat = flattenElementsTree(items);
        setSubsystems(flat.subsystems);
        setSubsystemModules(flat.modules);
        setSelectedSubsystemId((prev) => {
          if (prev && flat.subsystems.some((s) => String(s.id) === String(prev))) {
            return prev;
          }
          return flat.subsystems[0]?.id ?? '';
        });
        setSelectedModuleId((prev) => {
          if (prev && flat.modules.some((m) => String(m.id) === String(prev))) {
            return prev;
          }
          return flat.modules[0]?.id ?? '';
        });
        return;
      }
      // 极简单测回退兼容
      const [subRes, modRes] = await Promise.all([
        archApi.listSubsystems({ page_size: 100 }),
        archApi.listModules({ page_size: 1000 }),
      ]);
      const subs = subRes.items ?? [];
      const mods = modRes.items ?? [];
      setSubsystems(subs);
      setSubsystemModules(mods);
      if (subs.length > 0) {
        setSelectedSubsystemId((prev) => prev || subs[0].id);
      }
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '加载逻辑架构树失败');
    }
  }, [toast]);

  const loadAllBindings = useCallback(async () => {
    if (typeof archApi.listArchBindings !== 'function') return;
    try {
      const res = await archApi.listArchBindings();
      setAllBindings(res.items ?? []);
    } catch {
      setAllBindings([]);
    }
  }, []);

  useEffect(() => {
    void loadElementsTree();
    void loadAllBindings();
  }, [loadElementsTree, loadAllBindings, activeProductId]);

  // 加载物理进程列表（仅供模块装配绑定下拉框选用）
  const loadProcesses = useCallback(async () => {
    try {
      const res = await agentApi.listProcesses({ page_size: 1000 });
      setProcesses(res.items ?? []);
    } catch {
      // 容错处理
    }
  }, []);

  useEffect(() => {
    void loadProcesses();
  }, [loadProcesses, activeProductId]);

  useEffect(() => {
    let cancelled = false;
    void archApi
      .getArchInbox({ page: 1, page_size: 15 })
      .then((res) => {
        if (!cancelled) {
          setInboxPendingCount(res.summary.total_pending);
        }
      })
      .catch(() => {
        // 静默容错，避免影响主架构工作台初始化
      });
    return () => {
      cancelled = true;
    };
  }, [activeProductId]);

  const loadSubsystemTree = useCallback(
    async (subsystemId: string) => {
      try {
        const res = await archApi.getFunctionalGroupTree(subsystemId);
        const safeTree = res.tree ?? [];
        setGroupTreeMap((prev) => ({ ...prev, [subsystemId]: safeTree }));
        return safeTree;
      } catch {
        return [];
      }
    },
    []
  );

  // 加载与刷新模块详情、对外供给服务与所需依赖服务
  const refreshCurrentModule = useCallback(
    async (modId: string) => {
      if (!modId) return null;
      try {
        const res = await archApi.getModule(modId);
        setSelectedModule(res.module);
        setServices(res.services ?? []);
        setDependencies(res.dependencies ?? []);
        return res;
      } catch (err) {
        toast.error(err instanceof Error ? err.message : '加载模块契约失败');
        return null;
      }
    },
    [toast]
  );

  // 原子化选择功能模块叶子节点（支持 groupId 为空直挂子系统）
  const handleSelectModuleLeaf = useCallback(
    (subsystemId: string | number, groupId: string | number, moduleId: string | number) => {
      const subId = String(subsystemId);
      const grpId = groupId ? String(groupId) : '';
      const modId = String(moduleId);
      setSelectedSubsystemId(subId);
      setSelectedGroupId(grpId);
      setSelectedModuleId(modId);
      updateParams({
        subsystem_id: subId || null,
        group_id: grpId || null,
        module_id: modId,
      });
    },
    [updateParams]
  );

  // 当模块切换时，加载模块详情与服务契约
  useEffect(() => {
    if (!selectedModuleId) {
      setSelectedModule(null);
      setServices([]);
      setDependencies([]);
      return;
    }
    let cancelled = false;
    void (async () => {
      try {
        const res = await archApi.getModule(selectedModuleId);
        if (cancelled) return;
        setSelectedModule(res.module);
        setServices(res.services ?? []);
        setDependencies(res.dependencies ?? []);
      } catch (err) {
        if (!cancelled) {
          toast.error(err instanceof Error ? err.message : '加载模块契约失败');
        }
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [selectedModuleId, toast]);

  // 加载物理进程树（兼容无进程组直挂进程 group_id = null）
  const loadArchProcessTree = useCallback(async () => {
    try {
      const [treeRes, flatRes] = await Promise.all([
        archApi.getArchProcessTree(),
        typeof archApi.listArchProcesses === 'function'
          ? archApi.listArchProcesses({ page_size: 500 })
          : Promise.resolve({ items: [], total: 0, page: 1, page_size: 500 }),
      ]);
      const items = treeRes.tree ?? treeRes.items ?? [];
      const flatProcs = flatRes.items ?? [];
      setAllArchProcesses(flatProcs);

      const seenInGroups = new Set<string>();
      for (const g of items) {
        for (const p of g.processes || []) {
          seenInGroups.add(String(p.id));
        }
      }
      const ungrouped = flatProcs.filter((p) => !p.group_id && !seenInGroups.has(String(p.id)));
      const mergedGroups: ArchProcessGroup[] = ungrouped.length > 0
        ? [
            ...items,
            {
              id: '__UNGROUPED__',
              code: '__UNGROUPED__',
              name: '未分组标准进程',
              sort_order: 9999,
              processes: ungrouped,
            },
          ]
        : items;

      setArchProcessGroups(mergedGroups);
      if (mergedGroups.length > 0) {
        setSelectedArchProcessId((prev) => {
          if (prev) {
            for (const g of mergedGroups) {
              if (g.processes?.some((p) => String(p.id) === String(prev))) {
                return prev;
              }
            }
          }
          for (const g of mergedGroups) {
            if (g.processes && g.processes.length > 0) {
              return String(g.processes[0].id);
            }
          }
          return '';
        });
      }
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '加载物理进程树失败');
    }
  }, [toast]);

  useEffect(() => {
    void loadArchProcessTree();
  }, [loadArchProcessTree, activeProductId]);

  // 当选中的架构进程变更时，加载其详细契约与挂载血缘
  const loadArchProcessDetail = useCallback(async (id: string) => {
    if (!id) {
      setSelectedArchProcessDetail(null);
      return;
    }
    try {
      const res = await archApi.getArchProcess(id);
      setSelectedArchProcessDetail(res);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '加载架构进程详情失败');
    }
  }, [toast]);

  useEffect(() => {
    if (selectedArchProcessId) {
      void loadArchProcessDetail(selectedArchProcessId);
    } else {
      setSelectedArchProcessDetail(null);
    }
  }, [selectedArchProcessId, loadArchProcessDetail]);

  // 物理进程组 CRUD
  const handleSaveArchGroup = async () => {
    try {
      if (editingArchGroup) {
        await archApi.updateArchProcessGroup(editingArchGroup.id, archGroupForm);
        toast.success('物理进程组更新成功');
      } else {
        await archApi.createArchProcessGroup(archGroupForm);
        toast.success('物理进程组创建成功');
      }
      setArchGroupDrawerOpen(false);
      void loadArchProcessTree();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '保存物理进程组失败');
    }
  };

  const handleDeleteArchGroup = async (groupId: string | number) => {
    try {
      await archApi.deleteArchProcessGroup(groupId);
      toast.success('物理进程组已删除');
      void loadArchProcessTree();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '删除物理进程组失败');
    }
  };

  // 标准架构进程 CRUD（支持 group_id 可空，无所属进程组）
  const handleSaveArchProcess = async () => {
    try {
      if (!archProcessForm.code.trim()) {
        toast.error('请填写进程全局唯一编码 (code)');
        return;
      }
      if (!archProcessForm.name.trim()) {
        toast.error('请填写进程名称');
        return;
      }
      if (archProcessForm.default_listen_port === 0 && !archProcessForm.default_cmd_pattern.trim()) {
        toast.error('纯客户端进程 (端口 0) 必须提供默认命令行匹配特征以定位 PID');
        return;
      }

      const groupPayload =
        archProcessForm.group_id && archProcessForm.group_id !== '__UNGROUPED__'
          ? archProcessForm.group_id
          : null;

      if (editingArchProcess) {
        const res = await archApi.updateArchProcess(editingArchProcess.id, {
          group_id: groupPayload,
          code: archProcessForm.code,
          name: archProcessForm.name,
          default_listen_port: archProcessForm.default_listen_port,
          default_cmd_pattern: archProcessForm.default_cmd_pattern,
          sort_order: archProcessForm.sort_order,
          description: archProcessForm.description,
        });
        toast.success('架构物理进程更新成功');
        if (res.auto_pinned_overrides && res.auto_pinned_overrides.length > 0) {
          setAutoPinnedOverrides(res.auto_pinned_overrides);
          toast.warning(`检测到端口冲突，已自动为 ${res.auto_pinned_overrides.length} 个实例固化覆盖端口`);
        } else {
          setAutoPinnedOverrides([]);
        }
      } else {
        const res = await archApi.createArchProcess({
          group_id: groupPayload,
          code: archProcessForm.code,
          name: archProcessForm.name,
          default_listen_port: archProcessForm.default_listen_port,
          default_cmd_pattern: archProcessForm.default_cmd_pattern,
          sort_order: archProcessForm.sort_order,
          description: archProcessForm.description,
        });
        toast.success('架构物理进程创建成功');
        setSelectedArchProcessId(String(res.id));
        updateParams({ process_id: String(res.id) });
      }
      setArchProcessDrawerOpen(false);
      void loadArchProcessTree();
      if (selectedArchProcessId) {
        void loadArchProcessDetail(selectedArchProcessId);
      }
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '保存架构物理进程失败');
    }
  };

  const handleDeleteArchProcess = async (procId: string | number) => {
    try {
      await archApi.deleteArchProcess(procId);
      toast.success('架构物理进程已删除');
      setSelectedArchProcessId('');
      setSelectedArchProcessDetail(null);
      void loadArchProcessTree();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '删除架构物理进程失败');
    }
  };

  // N:M 模块与架构进程关联/解除 (ADR-36 M55)
  const handleBindModuleToProcess = async (moduleId: string) => {
    if (!selectedArchProcessId) return;
    try {
      await archApi.createArchBinding({
        module_element_id: moduleId,
        arch_process_id: selectedArchProcessId,
        binding_source: 'MANUAL',
        confidence: 'HIGH',
      });
      toast.success('功能模块已通过 N:M 绑定关联至当前物理进程');
      void loadArchProcessDetail(selectedArchProcessId);
      void loadArchProcessTree();
      void loadElementsTree();
      void loadAllBindings();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '关联模块失败');
      throw err;
    }
  };

  const handleUnbindModuleFromProcess = async (moduleId: string) => {
    if (!selectedArchProcessId) return;
    try {
      const binding = allBindings.find(
        (b) =>
          String(b.module_element_id) === String(moduleId) &&
          String(b.arch_process_id) === String(selectedArchProcessId)
      );
      if (binding) {
        await archApi.deleteArchBinding(binding.id);
      } else {
        const listRes = await archApi.listArchBindings({
          module_element_id: moduleId,
          arch_process_id: selectedArchProcessId,
        });
        const hit = (listRes.items ?? [])[0];
        if (!hit) {
          toast.error('未找到匹配的 N:M 物理绑定记录');
          return;
        }
        await archApi.deleteArchBinding(hit.id);
      }
      toast.success('已解除该模块与当前物理进程的 N:M 绑定');
      void loadArchProcessDetail(selectedArchProcessId);
      void loadArchProcessTree();
      void loadElementsTree();
      void loadAllBindings();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '解除模块关联失败');
    }
  };

  // 快捷移组 / 拖拽移组 / 批量移组与就地建组
  const triggerExpandGroup = useCallback((groupId: string | number) => {
    setExpandGroupSignal((prev) => ({
      groupId: String(groupId),
      seq: (prev?.seq ?? 0) + 1,
    }));
  }, []);

  const findGroupAndProcessMeta = useCallback(
    (processId: string | number) => {
      const pid = String(processId);
      for (const g of archProcessGroups) {
        const proc = (g.processes || []).find((p) => String(p.id) === pid);
        if (proc) {
          return { group: g, process: proc };
        }
      }
      return null;
    },
    [archProcessGroups]
  );

  const handleQuickMoveProcessGroup = useCallback(
    async (
      processId: string | number,
      targetGroupId: string,
      options?: { skipUndo?: boolean }
    ) => {
      const pid = String(processId);
      const targetGroup = archProcessGroups.find((g) => String(g.id) === targetGroupId);
      const meta = findGroupAndProcessMeta(pid);
      const originGroupId = meta
        ? String(meta.group.id)
        : selectedArchProcessDetail && String(selectedArchProcessDetail.arch_process.id) === pid
        ? String(selectedArchProcessDetail.arch_process.group_id)
        : '';
      const originGroupName = meta?.group.name || selectedArchProcessDetail?.arch_process.group?.name || '原进程组';
      const procName = meta?.process.name || selectedArchProcessDetail?.arch_process.name || `#${pid}`;
      const targetGroupName = targetGroup?.name || `进程组 #${targetGroupId}`;

      if (originGroupId && originGroupId === targetGroupId) return;

      try {
        const res = await archApi.updateArchProcess(pid, { group_id: targetGroupId });
        if (
          res?.arch_process?.group_id !== undefined &&
          String(res.arch_process.group_id) !== targetGroupId
        ) {
          throw new Error('移动进程所属组未生效，请刷新页面后重试');
        }
        toast.success(`已将 [${procName}] 移至「${targetGroupName}」`);
        triggerExpandGroup(targetGroupId);
        await Promise.all([
          loadArchProcessTree(),
          String(selectedArchProcessId) === pid
            ? loadArchProcessDetail(pid)
            : Promise.resolve(),
        ]);
        if (!options?.skipUndo && originGroupId) {
          setQuickMoveUndo({
            processId: pid,
            originGroupId,
            originGroupName,
            targetGroupName,
            processName: procName,
          });
        } else if (options?.skipUndo) {
          setQuickMoveUndo(null);
        }
      } catch (err) {
        toast.error(err instanceof Error ? err.message : '移动进程所属组失败');
        throw err;
      }
    },
    [
      archProcessGroups,
      findGroupAndProcessMeta,
      loadArchProcessDetail,
      loadArchProcessTree,
      selectedArchProcessDetail,
      selectedArchProcessId,
      toast,
      triggerExpandGroup,
    ]
  );

  const handleQuickCreateGroup = useCallback(
    async (payload: { code: string; name: string; description?: string }): Promise<ArchProcessGroup> => {
      try {
        const created = await archApi.createArchProcessGroup({
          code: payload.code,
          name: payload.name,
          sort_order: 10,
          description: payload.description || '',
        });
        toast.success(`物理进程组「${created.name}」创建成功`);
        void loadArchProcessTree();
        return created;
      } catch (err) {
        toast.error(err instanceof Error ? err.message : '创建物理进程组失败');
        throw err;
      }
    },
    [loadArchProcessTree, toast]
  );

  const handleQuickCreateGroupAndMove = useCallback(
    async (processId: string | number, payload: { code: string; name: string; description?: string }) => {
      const created = await handleQuickCreateGroup(payload);
      await handleQuickMoveProcessGroup(processId, String(created.id), { skipUndo: true });
    },
    [handleQuickCreateGroup, handleQuickMoveProcessGroup]
  );

  const handleBatchMoveProcesses = useCallback(
    async (processIds: string[], targetGroupId: string) => {
      try {
        const res = await archApi.batchMoveArchProcesses({
          process_ids: processIds,
          target_group_id: targetGroupId,
        });
        toast.success(
          `已将 ${res.moved_count} 个进程移至「${res.target_group_name}」${
            res.skipped_count > 0 ? `（${res.skipped_count} 个已在目标组跳过）` : ''
          }`
        );
        setQuickMoveUndo(null);
        triggerExpandGroup(targetGroupId);
        void loadArchProcessTree();
        if (selectedArchProcessId && processIds.includes(String(selectedArchProcessId))) {
          void loadArchProcessDetail(selectedArchProcessId);
        }
      } catch (err) {
        toast.error(err instanceof Error ? err.message : '批量移动进程所属组失败');
        throw err;
      }
    },
    [loadArchProcessDetail, loadArchProcessTree, selectedArchProcessId, toast, triggerExpandGroup]
  );

  const parseOptionalLayerLevel = (raw: string): number | undefined | 'INVALID' => {
    const trimmed = raw.trim();
    if (!trimmed) return undefined;
    const parsed = Number(trimmed);
    if (!Number.isInteger(parsed) || parsed < 0 || parsed > 99) {
      return 'INVALID';
    }
    return parsed;
  };

  const handleSaveArchProfile = async () => {
    if (!editingProfileTarget) return;
    const parsedLayer = parseOptionalLayerLevel(profileForm.layer_level);
    if (parsedLayer === 'INVALID') {
      toast.error('架构层级 (layer_level) 须为 0~99 的整数');
      return;
    }
    setSavingProfile(true);
    try {
      await archApi.upsertArchProfile(editingProfileTarget.id, {
        layer_level: parsedLayer ?? 0,
        ...(editingProfileTarget.type === 'module'
          ? { module_kind: profileForm.module_kind }
          : {}),
      });
      toast.success(`已更新 [${editingProfileTarget.name}] 的契约扩展属性`);
      setProfileDrawerOpen(false);
      await loadElementsTree();
      if (selectedModuleId && String(selectedModuleId) === String(editingProfileTarget.id)) {
        await refreshCurrentModule(selectedModuleId);
      }
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '保存契约扩展属性失败');
    } finally {
      setSavingProfile(false);
    }
  };

  // Service 供给与依赖处理函数
  const handleCreateService = async (data: {
    service_name: string;
    contract_id?: string | number | null;
    impl_key?: string | null;
    diff_ignore_paths?: string[];
    is_noise_service?: boolean;
    description?: string;
  }) => {
    if (!selectedModuleId) return;
    try {
      await archApi.createModuleService(selectedModuleId, data);
      toast.success(`对外服务 [${data.service_name}] 声明成功`);
      await refreshCurrentModule(selectedModuleId);
    } catch (err) {
      if (err instanceof ApiRequestError && err.status === 409 && err.data && typeof err.data === 'object') {
        const payload = err.data as { code?: string; conflicts?: NoiseDependencyConflictDTO[] };
        if (payload.code === 'NOISE_RULE_DEPENDENCY_CONFLICT' && Array.isArray(payload.conflicts)) {
          setArchNoiseConflict({ mode: 'create', payload: data, conflicts: payload.conflicts });
          return;
        }
      }
      toast.error(err instanceof Error ? err.message : '声明服务失败');
      throw err;
    }
  };

  const handleToggleServiceNoise = async (svc: ModuleService) => {
    if (!selectedModuleId) return;
    const nextNoise = !svc.is_noise_service;
    const reqBody = {
      diff_ignore_paths: svc.diff_ignore_paths ?? [],
      description: svc.description ?? '',
      is_noise_service: nextNoise,
    };
    try {
      await archApi.updateModuleService(svc.id, reqBody);
      toast.success(
        nextNoise
          ? `已将 [${svc.service_name}] 标记为低关注/噪音服务`
          : `已取消 [${svc.service_name}] 的噪音服务标记`
      );
      await refreshCurrentModule(selectedModuleId);
    } catch (err) {
      if (err instanceof ApiRequestError && err.status === 409 && err.data && typeof err.data === 'object') {
        const payload = err.data as { code?: string; conflicts?: NoiseDependencyConflictDTO[] };
        if (payload.code === 'NOISE_RULE_DEPENDENCY_CONFLICT' && Array.isArray(payload.conflicts)) {
          setArchNoiseConflict({ mode: 'update', service: svc, payload: reqBody, conflicts: payload.conflicts });
          return;
        }
      }
      toast.error(err instanceof Error ? err.message : '更新服务噪音标记失败');
      throw err;
    }
  };

  const handleConfirmArchNoiseConflict = async () => {
    if (!selectedModuleId || !archNoiseConflict) return;
    setConfirmingArchConflict(true);
    try {
      if (archNoiseConflict.mode === 'create') {
        await archApi.createModuleService(selectedModuleId, {
          service_name: archNoiseConflict.payload.service_name ?? '',
          contract_id: archNoiseConflict.payload.contract_id,
          impl_key: archNoiseConflict.payload.impl_key,
          diff_ignore_paths: archNoiseConflict.payload.diff_ignore_paths,
          is_noise_service: archNoiseConflict.payload.is_noise_service,
          description: archNoiseConflict.payload.description,
          confirm_dependency_conflict: true,
        });
        toast.success(`对外服务 [${archNoiseConflict.payload.service_name}] 已强制声明并写入噪音标记`);
      } else if (archNoiseConflict.service) {
        await archApi.updateModuleService(archNoiseConflict.service.id, {
          diff_ignore_paths: archNoiseConflict.payload.diff_ignore_paths ?? [],
          description: archNoiseConflict.payload.description ?? '',
          is_noise_service: Boolean(archNoiseConflict.payload.is_noise_service),
          confirm_dependency_conflict: true,
        });
        toast.success(`已将 [${archNoiseConflict.service.service_name}] 强制标记为低关注/噪音服务`);
      }
      setArchNoiseConflict(null);
      await refreshCurrentModule(selectedModuleId);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '确认标记噪音服务失败');
    } finally {
      setConfirmingArchConflict(false);
    }
  };

  const handleUpdateServiceIgnorePaths = async (serviceId: string, paths: string[]) => {
    if (!selectedModuleId) return;
    try {
      await archApi.updateModuleService(serviceId, { diff_ignore_paths: paths });
      toast.success('忽略路径已更新');
      await refreshCurrentModule(selectedModuleId);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '更新忽略路径失败');
      throw err;
    }
  };

  const handleDeleteService = async (serviceId: string) => {
    if (!selectedModuleId) return;
    try {
      await archApi.deleteModuleService(serviceId);
      toast.success('对外服务已删除');
      await refreshCurrentModule(selectedModuleId);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '删除服务失败');
      throw err;
    }
  };

  const handleCreateDependency = async (data: {
    is_external: boolean;
    external_system?: string;
    external_service?: string;
    service_id?: string;
    contract_id?: string | number;
    description?: string;
  }) => {
    if (!selectedModuleId) return;
    try {
      await archApi.createModuleDependency(selectedModuleId, data);
      toast.success('服务依赖添加成功');
      await refreshCurrentModule(selectedModuleId);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '添加依赖失败');
      throw err;
    }
  };

  const handleDeleteDependency = async (depId: string) => {
    if (!selectedModuleId) return;
    try {
      await archApi.deleteModuleDependency(depId);
      toast.success('服务依赖已解除');
      await refreshCurrentModule(selectedModuleId);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '解除依赖失败');
      throw err;
    }
  };

  // 移除旧版单值绑定（已全面升级为 N:M ModuleProcessBinding）
  const moduleBindingsForSelected = useMemo(
    () =>
      selectedModule
        ? allBindings.filter((b) => String(b.module_element_id) === String(selectedModule.id))
        : [],
    [allBindings, selectedModule]
  );

  // 清除 unused function lint 保留 findGroupInTree 引用备用
  void findGroupInTree;
  void setGroupTree;
  void processes;

  return (
    <div className="code-workbench-page code-arch-workbench" data-testid="architecture-workbench">
      {/* 头部：视图切换与说明（居左布局，与架构拓扑保持一致） */}
      <div
        className="code-workbench-header code-arch-workbench-header"
        style={{
          display: 'flex',
          alignItems: 'center',
          justifyContent: 'flex-start',
          gap: '16px',
          marginBottom: '1rem',
          flexWrap: 'wrap',
        }}
      >
        <h2 className="code-workbench-title">架构模型</h2>
        <div className="code-arch-segmented" role="tablist" data-testid="arch-tree-view-segmented">
          <button
            type="button"
            className={`code-arch-segmented__item ${treeView === 'logical' ? 'code-arch-segmented__item--active' : ''}`}
            onClick={() => {
              setTreeView('logical');
              updateParams({ tree: 'logical' });
            }}
            data-testid="toggle-tree-logical"
          >
            <Layers size={14} style={{ marginRight: 6, verticalAlign: 'text-bottom' }} />
            逻辑模块
          </button>
          <button
            type="button"
            className={`code-arch-segmented__item ${treeView === 'physical' ? 'code-arch-segmented__item--active' : ''}`}
            onClick={() => {
              setTreeView('physical');
              updateParams({ tree: 'physical' });
            }}
            data-testid="toggle-tree-physical"
          >
            <Server size={14} style={{ marginRight: 6, verticalAlign: 'text-bottom' }} />
            标准进程
          </button>
          <button
            type="button"
            className={`code-arch-segmented__item ${treeView === 'event_bindings' ? 'code-arch-segmented__item--active' : ''}`}
            onClick={() => {
              setTreeView('event_bindings');
              updateParams({ tree: 'event_bindings' });
            }}
            data-testid="toggle-tree-event-bindings"
          >
            契约事件绑定
          </button>
        </div>
        <span className="code-workbench-subtitle">
          {treeView === 'physical'
            ? '查看标准进程承载的模块和各环境的运行实例。'
            : treeView === 'event_bindings'
              ? '管理 Pub/Sub 契约事件与 RPC 入口调用链的因果绑定规则。'
              : '查看模块的负责人、服务、依赖和承载进程。'}
        </span>
        {treeView === 'physical' && selectedArchProcessId &&
          <ModuleLink className="btn btn-secondary btn-sm" to={`/topology?view=PHYSICAL&topo_focus=proc_${selectedArchProcessId}`}>在拓扑中查看</ModuleLink>}
        <ModuleLink to="/proto-catalog?catalog_view=inbox" className="btn btn-secondary btn-sm" data-testid="toggle-tree-inbox">
          <Inbox size={14} />待办与认领
          {inboxPendingCount > 0 && <InboxCountBadge count={inboxPendingCount} />}
        </ModuleLink>
      </div>

      <div className="code-workbench-body">
        {treeView === 'event_bindings' ? (
          <ContractEventBindingsPane archProcesses={allArchProcesses} isAdmin={isAdmin} />
        ) : treeView === 'physical' ? (
          <div className="code-arch-split-layout">
            <ArchProcessTreePanel
              panelWidth={treePanelWidth}
              groups={archProcessGroups}
              selectedProcessId={selectedArchProcessId}
              onSelectProcess={(id) => {
                setSelectedArchProcessId(id);
                updateParams({ process_id: id });
              }}
              isAdmin={isAdmin}
              onCreateGroup={() => {
                setEditingArchGroup(null);
                setArchGroupForm({ code: '', name: '', sort_order: 1, description: '' });
                setArchGroupDrawerOpen(true);
              }}
              onEditGroup={(g) => {
                setEditingArchGroup(g);
                setArchGroupForm({
                  code: g.code,
                  name: g.name,
                  sort_order: g.sort_order || 1,
                  description: g.description || '',
                });
                setArchGroupDrawerOpen(true);
              }}
              onDeleteGroup={(id) => void handleDeleteArchGroup(id)}
              onCreateProcess={(groupId) => {
                setEditingArchProcess(null);
                const firstRealGroup = archProcessGroups.find((g) => String(g.id) !== '__UNGROUPED__');
                setArchProcessForm({
                  group_id:
                    groupId !== undefined
                      ? String(groupId)
                      : firstRealGroup
                      ? String(firstRealGroup.id)
                      : '',
                  code: '',
                  name: '',
                  default_listen_port: 8080,
                  default_cmd_pattern: '',
                  sort_order: 1,
                  description: '',
                });
                setArchProcessDrawerOpen(true);
              }}
              onBatchMoveProcesses={handleBatchMoveProcesses}
              onQuickCreateGroup={handleQuickCreateGroup}
              onDropMoveProcess={(procId, targetGroupId) =>
                handleQuickMoveProcessGroup(procId, targetGroupId)
              }
              expandGroupSignal={expandGroupSignal}
            />

            <div
              className={`code-arch-split-resizer ${isDraggingTreeWidth ? 'code-arch-split-resizer--dragging' : ''}`}
              onMouseDown={handleStartResizeTree}
              onDoubleClick={handleResetTreeWidth}
              title="拖拽调整左侧树面板宽度 (双击重置为 380px)"
            />

            {selectedArchProcessDetail ? (
              <ArchProcessDetailPane
                archProcess={selectedArchProcessDetail.arch_process}
                processGroups={archProcessGroups}
                modules={selectedArchProcessDetail.modules || []}
                providedServices={selectedArchProcessDetail.provided_services || []}
                dependencies={selectedArchProcessDetail.dependencies || []}
                agentMounts={selectedArchProcessDetail.agent_mounts || []}
                autoPinnedOverrides={autoPinnedOverrides}
                allModules={subsystemModules}
                isAdmin={isAdmin}
                undoHint={
                  quickMoveUndo &&
                  String(quickMoveUndo.processId) ===
                    String(selectedArchProcessDetail.arch_process.id)
                    ? {
                        message: `已将 [${quickMoveUndo.processName}] 从「${quickMoveUndo.originGroupName}」移至「${quickMoveUndo.targetGroupName}」`,
                        onUndo: () =>
                          handleQuickMoveProcessGroup(
                            quickMoveUndo.processId,
                            quickMoveUndo.originGroupId,
                            { skipUndo: true }
                          ),
                        onDismiss: () => setQuickMoveUndo(null),
                      }
                    : null
                }
                onEditProcess={() => {
                  const p = selectedArchProcessDetail.arch_process;
                  setEditingArchProcess(p);
                  setArchProcessForm({
                    group_id: p.group_id ? String(p.group_id) : '',
                    code: p.code,
                    name: p.name,
                    default_listen_port: p.default_listen_port,
                    default_cmd_pattern: p.default_cmd_pattern || '',
                    sort_order: p.sort_order || 1,
                    description: p.description || '',
                  });
                  setArchProcessDrawerOpen(true);
                }}
                onDeleteProcess={() =>
                  void handleDeleteArchProcess(selectedArchProcessDetail.arch_process.id)
                }
                onQuickChangeGroup={(targetGroupId) =>
                  handleQuickMoveProcessGroup(
                    selectedArchProcessDetail.arch_process.id,
                    targetGroupId
                  )
                }
                onQuickCreateGroupAndMove={(payload) =>
                  handleQuickCreateGroupAndMove(
                    selectedArchProcessDetail.arch_process.id,
                    payload
                  )
                }
                onUnbindModule={handleUnbindModuleFromProcess}
                onBindModule={handleBindModuleToProcess}
              />
            ) : (
              <div
                className="code-module-pane code-empty-pane"
                style={{
                  flex: 1,
                  display: 'flex',
                  flexDirection: 'column',
                  alignItems: 'center',
                  justifyContent: 'center',
                  padding: '4rem 2rem',
                  textAlign: 'center',
                  background: 'var(--color-bg-surface)',
                  borderRadius: 'var(--radius-lg)',
                  border: '1px solid var(--color-border-primary)',
                }}
                data-testid="arch-physical-empty-state"
              >
                <Server size={48} style={{ color: 'var(--color-text-muted)', marginBottom: '1rem' }} />
                <h4 style={{ color: 'var(--color-text-primary)', marginBottom: '0.5rem', fontSize: '1.125rem' }}>
                  请选择左侧标准架构进程
                </h4>
                <p style={{ color: 'var(--color-text-secondary)', fontSize: '0.875rem', maxWidth: '420px', lineHeight: 1.6 }}>
                  在左侧物理进程蓝图树中展开分组，选择一个进程以查阅其承载的功能模块、全系统对外契约全貌与多环境 Agent 挂载溯源
                </p>
              </div>
            )}
          </div>
        ) : (
          <div className="code-arch-split-layout">
            <SubsystemGroupTreePanel
              panelWidth={treePanelWidth}
              elementTree={elementTree}
              detachedProfiles={detachedProfiles}
              onEditProfile={(node) => {
                if (node.type === 'group') return;
                setEditingProfileTarget({
                  id: node.id,
                  name: node.name,
                  code: node.code || node.identifier,
                  type: node.type,
                  layer_level: node.layer_level,
                  module_kind: node.module_kind || 'BUSINESS',
                });
                setProfileForm({
                  layer_level: String(node.layer_level ?? 0),
                  module_kind: node.module_kind || 'BUSINESS',
                });
                setProfileDrawerOpen(true);
              }}
              subsystems={subsystems}
              selectedSubsystemId={selectedSubsystemId}
              onSelectSubsystem={(id) => {
                const subId = String(id);
                setSelectedSubsystemId(subId);
                setSelectedGroupId('');
                setSelectedModuleId('');
                setSelectedModule(null);
                updateParams({ subsystem_id: subId, group_id: null, module_id: null });
              }}
              groupTree={groupTree}
              groupTreeMap={groupTreeMap}
              onLoadSubsystemTree={loadSubsystemTree}
              selectedGroupId={selectedGroupId}
              onSelectGroup={(groupId, targetSubsystemId) => {
                const subId = targetSubsystemId ? String(targetSubsystemId) : selectedSubsystemId;
                const grpId = String(groupId);
                setSelectedSubsystemId(subId);
                setSelectedGroupId(grpId);
                setSelectedModuleId('');
                setSelectedModule(null);
                updateParams({ subsystem_id: subId, group_id: grpId, module_id: null });
              }}
              modules={subsystemModules}
              selectedModuleId={selectedModuleId}
              onSelectModule={(modId) => {
                const targetMod = subsystemModules.find((m) => String(m.id) === String(modId));
                if (targetMod) {
                  handleSelectModuleLeaf(targetMod.subsystem_id || '', targetMod.group_id || '', modId);
                } else {
                  setSelectedModuleId(modId);
                  updateParams({ module_id: modId });
                }
              }}
              onSelectModuleLeaf={handleSelectModuleLeaf}
              isAdmin={isAdmin}
            />

            <div
              className={`code-arch-split-resizer ${isDraggingTreeWidth ? 'code-arch-split-resizer--dragging' : ''}`}
              onMouseDown={handleStartResizeTree}
              onDoubleClick={handleResetTreeWidth}
              title="拖拽调整左侧树面板宽度 (双击重置为 380px)"
            />

            {selectedModule ? (
              <ModuleContractDetailPane
                key={selectedModule.id}
                modules={subsystemModules}
                selectedModuleId={selectedModuleId}
                onSelectModule={(id) => {
                  const targetMod = subsystemModules.find((m) => String(m.id) === String(id));
                  if (targetMod) {
                    handleSelectModuleLeaf(targetMod.subsystem_id || '', targetMod.group_id || '', id);
                  } else {
                    void (async () => {
                      try {
                        const res = await archApi.getModule(id);
                        if (res.module) {
                          handleSelectModuleLeaf(res.module.subsystem_id || '', res.module.group_id || '', id);
                          return;
                        }
                      } catch {
                        // ignore
                      }
                      setSelectedModuleId(id);
                      updateParams({ module_id: id });
                    })();
                  }
                }}
                selectedModule={selectedModule}
                services={services}
                dependencies={dependencies}
                allProcesses={processes}
                archProcesses={allArchProcesses}
                bindings={moduleBindingsForSelected}
                isAdmin={isAdmin}
                currentSubsystem={
                  subsystems.find((s) => String(s.id) === String(selectedModule.subsystem_id || selectedSubsystemId)) ||
                  null
                }
                currentGroup={null}
                onEditProfile={(mod) => {
                  setEditingProfileTarget({
                    id: mod.id,
                    name: mod.name,
                    code: mod.code,
                    type: 'module',
                    layer_level: mod.layer_level,
                    module_kind: mod.module_kind || 'BUSINESS',
                  });
                  setProfileForm({
                    layer_level: String(mod.layer_level ?? 0),
                    module_kind: mod.module_kind || 'BUSINESS',
                  });
                  setProfileDrawerOpen(true);
                }}
                onViewArchProcess={(procId) => {
                  setTreeView('physical');
                  setSelectedArchProcessId(String(procId));
                  updateParams({ tree: 'physical', process_id: String(procId) });
                }}
                onCreateService={handleCreateService}
                onUpdateServiceIgnorePaths={handleUpdateServiceIgnorePaths}
                onToggleServiceNoise={handleToggleServiceNoise}
                onDeleteService={handleDeleteService}
                onCreateDependency={handleCreateDependency}
                onDeleteDependency={handleDeleteDependency}
                onBindingChanged={async () => {
                  await Promise.all([loadAllBindings(), loadElementsTree()]);
                }}
                onRefreshModuleData={async () => {
                  if (selectedModuleId) {
                    await refreshCurrentModule(selectedModuleId);
                  }
                }}
              />
            ) : (
              <div
                className="code-module-pane code-empty-pane"
                style={{
                  flex: 1,
                  display: 'flex',
                  flexDirection: 'column',
                  alignItems: 'center',
                  justifyContent: 'center',
                  padding: '4rem 2rem',
                  textAlign: 'center',
                  background: 'var(--color-bg-surface)',
                  borderRadius: 'var(--radius-lg)',
                  border: '1px solid var(--color-border-primary)',
                }}
                data-testid="arch-empty-state"
              >
                <Layers size={48} style={{ color: 'var(--color-text-muted)', marginBottom: '1rem' }} />
                <h4 style={{ color: 'var(--color-text-primary)', marginBottom: '0.5rem', fontSize: '1.125rem' }}>
                  请选择左侧功能模块
                </h4>
                <p style={{ color: 'var(--color-text-secondary)', fontSize: '0.875rem', maxWidth: '420px', lineHeight: 1.6 }}>
                  在左侧架构树中展开子系统与功能组，选择一个模块以查阅其服务提供 (PROVIDE)、依赖消费 (DEPEND) 与装载进程
                </p>
              </div>
            )}
          </div>
        )}
      </div>

      {/* 1. ADR-36 架构元素契约扩展属性抽屉 (PUT /api/arch/profiles/:elementId) */}
      <Drawer
        open={profileDrawerOpen}
        onClose={() => setProfileDrawerOpen(false)}
        title={`配置契约扩展属性 [${editingProfileTarget?.name || ''}]`}
        subtitle="逻辑名称、编码与负责人由 CodeBench 托管；此处仅维护契约分层 (layer_level) 与模块类型 (module_kind)"
        width="md"
        footer={
          <div className="code-drawer-footer">
            <button
              type="button"
              className="code-btn code-btn--secondary"
              onClick={() => setProfileDrawerOpen(false)}
              disabled={savingProfile}
            >
              取消
            </button>
            <button
              type="button"
              className="code-btn code-btn--primary"
              onClick={() => void handleSaveArchProfile()}
              disabled={savingProfile}
              data-testid="save-arch-profile-btn"
            >
              {savingProfile ? '保存中...' : '保存契约属性'}
            </button>
          </div>
        }
      >
        <div className="code-form">
          <div className="code-form-item">
            <label className="code-form-label">平台标识 (只读):</label>
            <input
              type="text"
              className="code-input"
              value={`${editingProfileTarget?.name || ''} (${editingProfileTarget?.code || ''})`}
              disabled
            />
          </div>

          {editingProfileTarget?.type === 'module' && (
            <div className="code-form-item">
              <label className="code-form-label">模块类型 (module_kind):</label>
              <div className="code-segmented" data-testid="profile-module-kind-segmented">
                <button
                  type="button"
                  className={`code-segmented-item ${profileForm.module_kind !== 'CONTRACT_LIB' ? 'code-segmented-item--active' : ''}`}
                  onClick={() => setProfileForm({ ...profileForm, module_kind: 'BUSINESS' })}
                >
                  业务功能模块 (BUSINESS)
                </button>
                <button
                  type="button"
                  className={`code-segmented-item ${profileForm.module_kind === 'CONTRACT_LIB' ? 'code-segmented-item--active' : ''}`}
                  onClick={() => setProfileForm({ ...profileForm, module_kind: 'CONTRACT_LIB' })}
                >
                  接口契约库 (CONTRACT_LIB)
                </button>
              </div>
            </div>
          )}

          <div className="code-form-item">
            <label className="code-form-label">架构层级 (layer_level, 0~99, 0 表示继承/不限制):</label>
            <input
              type="number"
              min={0}
              max={99}
              className="code-input"
              value={profileForm.layer_level}
              onChange={(e) => setProfileForm({ ...profileForm, layer_level: e.target.value })}
              data-testid="profile-layer-level-input"
            />
          </div>
        </div>
      </Drawer>

      {/* 5. 物理进程组侧边栏 (Drawer) */}
      <Drawer
        open={archGroupDrawerOpen}
        onClose={() => setArchGroupDrawerOpen(false)}
        title={editingArchGroup ? '编辑物理进程组' : '新建物理进程组'}
        subtitle="维护逻辑划分的物理进程分组 (如 CORE_SRV, GATEWAY)"
        width="md"
        footer={
          <div className="code-drawer-footer">
            <button
              type="button"
              className="code-btn code-btn--secondary"
              onClick={() => setArchGroupDrawerOpen(false)}
            >
              取消
            </button>
            <button
              type="button"
              className="code-btn code-btn--primary"
              onClick={() => void handleSaveArchGroup()}
            >
              保存
            </button>
          </div>
        }
      >
        <div className="code-form">
          <div className="code-form-item">
            <label className="code-form-label">物理进程组编码 (2..64 大写字母/数字/下划线/中划线):</label>
            <input
              type="text"
              className="code-input"
              value={archGroupForm.code}
              onChange={(e) => setArchGroupForm({ ...archGroupForm, code: e.target.value.toUpperCase() })}
              placeholder="如 CORE_SERVICES"
            />
          </div>
          <div className="code-form-item">
            <label className="code-form-label">物理进程组名称:</label>
            <input
              type="text"
              className="code-input"
              value={archGroupForm.name}
              onChange={(e) => setArchGroupForm({ ...archGroupForm, name: e.target.value })}
              placeholder="如 核心业务服务组"
            />
          </div>
          <div className="code-form-item">
            <label className="code-form-label">排序权重 (数字越小越靠前):</label>
            <input
              type="number"
              className="code-input"
              value={archGroupForm.sort_order}
              onChange={(e) =>
                setArchGroupForm({ ...archGroupForm, sort_order: parseInt(e.target.value, 10) || 1 })
              }
            />
          </div>
          <div className="code-form-item">
            <label className="code-form-label">描述说明:</label>
            <textarea
              className="code-textarea"
              value={archGroupForm.description}
              onChange={(e) => setArchGroupForm({ ...archGroupForm, description: e.target.value })}
              placeholder="说明物理进程组的分类定位"
            />
          </div>
        </div>
      </Drawer>

      {/* 6. 标准架构物理进程侧边栏 (Drawer) */}
      <Drawer
        open={archProcessDrawerOpen}
        onClose={() => setArchProcessDrawerOpen(false)}
        title={editingArchProcess ? '编辑标准架构物理进程' : '新建标准架构物理进程'}
        subtitle="定义跨多套环境 1:1 挂载映射的蓝图进程底座"
        width="md"
        footer={
          <div className="code-drawer-footer">
            <button
              type="button"
              className="code-btn code-btn--secondary"
              onClick={() => setArchProcessDrawerOpen(false)}
            >
              取消
            </button>
            <button
              type="button"
              className="code-btn code-btn--primary"
              onClick={() => void handleSaveArchProcess()}
            >
              保存
            </button>
          </div>
        }
      >
        <div className="code-form">
          <div className="code-form-item">
            <label className="code-form-label">
              所属物理进程组 (可选，支持直挂):
            </label>
            <select
              className="code-select"
              value={archProcessForm.group_id}
              onChange={(e) => setArchProcessForm({ ...archProcessForm, group_id: e.target.value })}
            >
              <option value="">-- 暂不归属进程组 (未分组直挂) --</option>
              {archProcessGroups
                .filter((g) => String(g.id) !== '__UNGROUPED__')
                .map((g) => (
                <option key={g.id} value={g.id}>
                  {g.name} ({g.code})
                </option>
              ))}
            </select>
            <span className="code-form-help">
              按业务职能聚合分组（如核心服务组、交互终端与发压组、接入网关组）。
            </span>
          </div>
          <div className="code-form-item">
            <label className="code-form-label">
              进程全局唯一编码 (code) <span className="code-color-danger">*</span>:
            </label>
            <input
              type="text"
              className="code-input"
              value={archProcessForm.code}
              onChange={(e) => setArchProcessForm({ ...archProcessForm, code: e.target.value })}
              placeholder="如 proc-account-service"
            />
            <span className="code-form-help">
              跨多套环境映射挂载的标准架构基线标识，全局唯一且不可重复。
            </span>
          </div>
          <div className="code-form-item">
            <label className="code-form-label">
              进程名称 <span className="code-color-danger">*</span>:
            </label>
            <input
              type="text"
              className="code-input"
              value={archProcessForm.name}
              onChange={(e) => setArchProcessForm({ ...archProcessForm, name: e.target.value })}
              placeholder="如 账户账务中心进程"
            />
            <span className="code-form-help">
              控制台界面、拓扑大盘与模块挂载列表中展示的业务友好名称。
            </span>
          </div>
          <div className="code-form-item">
            <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between' }}>
              <label className="code-form-label" style={{ marginBottom: 0 }}>
                默认监听端口 (0 表示纯客户端) <span className="code-color-danger">*</span>:
              </label>
              {archProcessForm.default_listen_port === 0 ? (
                <span className="code-badge code-badge--info">纯客户端模式 (端口 0)</span>
              ) : (
                <span className="code-badge code-badge--success">
                  服务端模式 (:{archProcessForm.default_listen_port})
                </span>
              )}
            </div>
            <input
              type="number"
              className="code-input"
              value={archProcessForm.default_listen_port}
              onChange={(e) =>
                setArchProcessForm({
                  ...archProcessForm,
                  default_listen_port: parseInt(e.target.value, 10) || 0,
                })
              }
              min={0}
              max={65535}
            />
            <span className="code-form-help">
              {archProcessForm.default_listen_port === 0
                ? '设置为 0 表示纯客户端（发压工具/调用方程序），自身不监听网络端口，必须配置下方命令行特征定位 PID。'
                : '服务端标准监听的 TCP 端口 (1~65535)，Agent 探针可通过物理端口直接反查并精准定位系统 PID。'}
            </span>
          </div>
          <div className="code-form-item">
            <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between' }}>
              <label className="code-form-label" style={{ marginBottom: 0 }}>
                默认命令行匹配特征:
              </label>
              {archProcessForm.default_listen_port === 0 ? (
                <span className="code-badge code-badge--danger">纯客户端必填</span>
              ) : (
                <span className="code-badge code-badge--muted">选填</span>
              )}
            </div>
            <input
              type="text"
              className="code-input"
              value={archProcessForm.default_cmd_pattern}
              onChange={(e) =>
                setArchProcessForm({ ...archProcessForm, default_cmd_pattern: e.target.value })
              }
              placeholder="如 client-runner 或 re:.*load-gen.*"
            />
            {archProcessForm.default_listen_port === 0 ? (
              <div
                className="code-alert-banner code-alert-banner--warning"
                style={{ padding: '0.5rem 0.75rem', marginTop: '0.25rem' }}
              >
                <div className="code-alert-banner__icon" style={{ fontSize: '1rem' }}>
                  ⚠
                </div>
                <div>
                  <div>
                    <strong>纯客户端定位说明：</strong>纯客户端自身不开放网络端口，探针必须扫描 Linux <code>/proc/&lt;pid&gt;/cmdline</code> 命令行特征以精准定位 PID。
                  </div>
                  <div
                    style={{
                      marginTop: '0.2rem',
                      color: 'var(--color-text-secondary)',
                      fontSize: '0.75rem',
                    }}
                  >
                    支持可执行文件名（如 <code>CLIENT</code>、<code>runner</code>）、参数特征或以 <code>re:</code> 开头的正则表达式（如 <code>re:.*test-client.*</code>）。
                  </div>
                </div>
              </div>
            ) : (
              <span className="code-form-help">
                服务端已有监听端口时探针默认按端口精确定位；可填入可执行文件名或参数作为同机多实例辅助校验或过滤特征（支持 <code>re:</code> 正则）。
              </span>
            )}
          </div>
          <div className="code-form-item">
            <label className="code-form-label">排序权重 (数字越小越靠前):</label>
            <input
              type="number"
              className="code-input"
              value={archProcessForm.sort_order}
              onChange={(e) =>
                setArchProcessForm({
                  ...archProcessForm,
                  sort_order: parseInt(e.target.value, 10) || 1,
                })
              }
            />
            <span className="code-form-help">
              左侧架构树与筛选下拉框中的显示排序，数值越小越靠前。
            </span>
          </div>
          <div className="code-form-item">
            <label className="code-form-label">描述说明:</label>
            <textarea
              className="code-textarea"
              value={archProcessForm.description}
              onChange={(e) => setArchProcessForm({ ...archProcessForm, description: e.target.value })}
              placeholder="说明物理进程的职能与部署特征"
            />
            <span className="code-form-help">
              可记录该物理进程的架构职责、部署形态或特别注意事项。
            </span>
          </div>
        </div>
      </Drawer>

      <Modal
        open={Boolean(archNoiseConflict)}
        onClose={() => setArchNoiseConflict(null)}
        title="静态依赖冲突二次确认"
        width="md"
        footer={null}
      >
        <div data-testid="arch-noise-conflict-modal" style={{ padding: '8px 0' }}>
          <p style={{ fontSize: '0.875rem', marginBottom: 12 }}>
            将该服务标记为低关注/噪音服务会使其同步 EGRESS 调用在录制期间被源头过滤，可能影响以下现有静态依赖链的重放 Mock 完整性：
          </p>
          <ul style={{ fontSize: '0.8125rem', paddingLeft: 18, marginBottom: 16 }}>
            {(archNoiseConflict?.conflicts ?? []).map((c, idx) => (
              <li key={idx}>
                <code>{c.service_name}</code>（{c.consumer_count} 个上游消费模块依赖）
              </li>
            ))}
          </ul>
          <div style={{ display: 'flex', justifyContent: 'flex-end', gap: '8px' }}>
            <button
              type="button"
              className="btn btn-secondary"
              onClick={() => setArchNoiseConflict(null)}
              disabled={confirmingArchConflict}
            >
              取消
            </button>
            <button
              type="button"
              className="btn btn-danger"
              onClick={() => void handleConfirmArchNoiseConflict()}
              disabled={confirmingArchConflict}
            >
              {confirmingArchConflict ? '确认保存中...' : '确认仍标记为噪音服务'}
            </button>
          </div>
        </div>
      </Modal>
    </div>
  );
};

export default ArchitectureWorkbenchPage;

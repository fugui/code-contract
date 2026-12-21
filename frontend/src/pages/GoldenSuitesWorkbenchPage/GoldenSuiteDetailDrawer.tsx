import { useRecent } from '../../hooks/useRecent';
import React, { useCallback, useEffect, useMemo, useState } from 'react';
import {
  X,
  Sparkles,
  Play,
  Trash2,
  Edit2,
  Check,
  Plus,
  Shield,
  Layers,
  GitBranch,
  Copy,
  Zap,
} from 'lucide-react';
import { useModuleUser } from '../../context/ModuleUserContext';
import { formatSuiteAnchorPair } from '../../utils/displayId';
import { AgentEnvironmentSelect } from '../../components/AgentEnvironmentSelect';
import { ModuleLink } from '../../components/ModuleLink';
import { Drawer, Modal, useConfirm } from '@code/common';
import type {
  Agent,
  CSGReplayStrategy,
  GoldenItemStatus,
  GoldenSuite,
  GoldenSuiteItemSummary,
  MaskRule,
} from '../../types';
import { CaseMutationWorkbenchDrawer } from '../../components/CaseMutationWorkbench';
import {
  fetchGoldenSuite,
  updateGoldenSuite,
  updateGoldenSuiteItem,
  deleteGoldenSuiteItem,
} from '../../api/golden_suite';
import * as agentApi from '../../api/agent';
import * as mutationApi from '../../api/mutation';
import * as replayApi from '../../api/replay';
import { useToast } from '../../utils/toast';

export function filterSuiteItemsByStatus(
  items: GoldenSuiteItemSummary[],
  statusTab: GoldenItemStatus
): GoldenSuiteItemSummary[] {
  return items.filter((it) => (it.item_status ?? 'ACTIVE') === statusTab);
}

export interface SuiteDraftsBatchToolbarProps {
  canManage: boolean;
  canRun?: boolean;
  selectedCount: number;
  totalDraftCount: number;
  lastDraftTaskId: number | null;
  running: boolean;
  updating: boolean;
  onSelectAll: () => void;
  onClearSelection: () => void;
  onExecuteSelected: () => void;
  onPromoteSelected: () => void;
  onDisableSelected: () => void;
}

export const SuiteDraftsBatchToolbar: React.FC<SuiteDraftsBatchToolbarProps> = ({
  canManage, canRun = true,
  selectedCount,
  totalDraftCount,
  lastDraftTaskId,
  running,
  updating,
  onSelectAll,
  onClearSelection,
  onExecuteSelected,
  onPromoteSelected,
  onDisableSelected,
}) => (
  <div
    data-testid="suite-drafts-batch-toolbar"
    style={{
      display: 'flex',
      alignItems: 'center',
      justifyContent: 'space-between',
      flexWrap: 'wrap',
      gap: '8px',
      padding: '10px 12px',
      borderRadius: '8px',
      border: '1px solid var(--color-border)',
      backgroundColor: 'var(--color-bg-secondary)',
      marginBottom: '10px',
    }}
  >
    <div style={{ display: 'flex', alignItems: 'center', gap: '8px', fontSize: '12px' }}>
      <strong>{`已选 ${selectedCount} / ${totalDraftCount} 条草稿`}</strong>
      <button type="button" className="code-btn code-btn--secondary code-btn--sm" onClick={onSelectAll}>
        全选
      </button>
      <button type="button" className="code-btn code-btn--secondary code-btn--sm" onClick={onClearSelection}>
        清空
      </button>
      {lastDraftTaskId && (
        <span className="code-badge code-badge--info">
          {`可采纳试跑任务 #${lastDraftTaskId}`}
        </span>
      )}
    </div>

    <div style={{ display: 'flex', alignItems: 'center', gap: '6px', flexWrap: 'wrap' }}>
      <button
        type="button"
        className="code-btn code-btn--secondary code-btn--sm"
        data-testid="btn-batch-execute-drafts"
        disabled={!canRun || running || updating || selectedCount === 0}
        title={!canRun ? '只能试跑本人草稿' : undefined}
        onClick={onExecuteSelected}
      >
        <Play size={12} />
        {running ? '试跑中...' : '批量试跑草稿'}
      </button>
      {canManage && <><button
        type="button"
        className="code-btn code-btn--primary code-btn--sm"
        data-testid="btn-batch-promote-drafts"
        disabled={running || updating || selectedCount === 0}
        onClick={onPromoteSelected}
      >
        <Check size={12} />
        {updating ? '处理中...' : '批量转正为生效'}
      </button>
      <button
        type="button"
        className="code-btn code-btn--secondary code-btn--sm"
        data-testid="btn-batch-disable-drafts"
        disabled={running || updating || selectedCount === 0}
        onClick={onDisableSelected}
      >
        批量停用
      </button></>}
    </div>
  </div>
);

export interface SuiteItemTreeNode {
  item: GoldenSuiteItemSummary;
  suiteItemOrderMap?: ReadonlyMap<string, number>;
  depth: number;
}

export function organizeSuiteItemTree(items: GoldenSuiteItemSummary[]): SuiteItemTreeNode[] {
  const sorted = [...items].sort((a, b) => a.order_no - b.order_no);
  const byId = new Map<number, GoldenSuiteItemSummary>();
  const childrenByParent = new Map<number, GoldenSuiteItemSummary[]>();
  for (const it of sorted) {
    byId.set(it.id, it);
  }
  const roots: GoldenSuiteItemSummary[] = [];
  for (const it of sorted) {
    if (it.parent_item_id && byId.has(it.parent_item_id)) {
      const list = childrenByParent.get(it.parent_item_id) ?? [];
      list.push(it);
      childrenByParent.set(it.parent_item_id, list);
    } else {
      roots.push(it);
    }
  }
  const result: SuiteItemTreeNode[] = [];
  const visited = new Set<number>();
  const walk = (node: GoldenSuiteItemSummary, depth: number) => {
    if (visited.has(node.id)) return;
    visited.add(node.id);
    result.push({ item: node, depth });
    const kids = childrenByParent.get(node.id) ?? [];
    for (const child of kids) {
      walk(child, depth + 1);
    }
  };
  for (const root of roots) {
    walk(root, 0);
  }
  return result;
}

export interface SuiteItemTreeCardProps {
  canEdit?: boolean;
  onStatus?: (status: GoldenItemStatus) => void;
  item: GoldenSuiteItemSummary;
  suiteItemOrderMap?: ReadonlyMap<string, number>;
  depth: number;
  isEditingMask: boolean;
  selectable?: boolean;
  selected?: boolean;
  onToggleSelect?: () => void;
  onToggleMask: () => void;
  onDelete: () => void;
  onCloneMutate: () => void;
  onEditMutation: () => void;
  onGenerateDrafts?: () => void;
  children?: React.ReactNode;
}

export const SuiteItemTreeCard: React.FC<SuiteItemTreeCardProps> = ({
  item,
  suiteItemOrderMap,
  depth,
  isEditingMask,
  canEdit = true, onStatus,
  selectable = false,
  selected = false,
  onToggleSelect,
  onToggleMask,
  onDelete,
  onCloneMutate,
  onEditMutation,
  onGenerateDrafts,
  children,
}) => {
  const isMutated = item.origin_type === 'MUTATED';
  const isDraft = item.item_status === 'DRAFT';
  const isDisabled = item.item_status === 'DISABLED';
  const indentPx = Math.min(depth, 3) * 24;

  return (
    <div
      data-testid={depth > 0 ? `suite-item-child-${item.id}` : `suite-item-root-${item.id}`}
      style={{
        marginLeft: `${indentPx}px`,
        border: '1px solid var(--color-border)',
        borderLeft: depth > 0 ? '3px solid var(--color-primary)' : '1px solid var(--color-border)',
        borderRadius: '8px',
        backgroundColor: 'var(--color-bg-primary)',
        padding: '14px',
      }}
    >
      <div
        style={{
          display: 'flex',
          alignItems: 'flex-start',
          justifyContent: 'space-between',
          gap: '8px',
          marginBottom: '8px',
        }}
      >
        <div style={{ display: 'flex', alignItems: 'center', gap: '6px', flexWrap: 'wrap' }}>
          {selectable && (
            <input
              type="checkbox"
              checked={selected}
              onChange={onToggleSelect}
              aria-label={`选择用例 ${item.id}`}
            />
          )}
          {depth > 0 && <GitBranch size={13} color="var(--color-primary)" />}
          <span
            className="code-badge code-badge--primary"
            title={`用例 ID: ${item.id}${item.source_record_id ? ` · 源记录 ID: ${item.source_record_id}` : ''}`}
          >
            #{item.order_no}
          </span>
          <span
            style={{
              fontSize: '14px',
              fontWeight: 600,
              color: 'var(--color-text-primary)',
            }}
          >
            {item.name || item.operation}
          </span>
          <span
            className={`code-badge ${isMutated ? 'code-badge--info' : 'code-badge--neutral'}`}
            data-testid={`origin-badge-${item.id}`}
          >
            {isMutated ? '变异派生' : '原生录制'}
          </span>
          {isDraft && <span className="code-badge code-badge--warning">草稿</span>}
          {isDisabled && <span className="code-badge code-badge--neutral">已停用</span>}
          {item.verification_mode === 'ASSERTION_ONLY' && (
            <span className="code-badge code-badge--info">ASSERTION_ONLY</span>
          )}
          <span
            className={`code-badge ${
              item.baseline_status === '0' || item.baseline_status === 'SUCCESS'
                ? 'code-badge--success'
                : 'code-badge--warning'
            }`}
          >
            基准: {item.baseline_status}
          </span>
        </div>

        <div style={{ display: 'flex', alignItems: 'center', gap: '6px', flexWrap: 'wrap' }}>
          {!isDraft && onGenerateDrafts && (
            <button
              type="button"
              className="code-btn code-btn--secondary code-btn--sm"
              data-testid={`btn-generate-drafts-${item.id}`}
              onClick={onGenerateDrafts}
              style={{ display: 'inline-flex', alignItems: 'center', gap: '4px' }}
            >
              <Zap size={12} />
              批量生成边界草稿
            </button>
          )}
          <button
            type="button"
            className="code-btn code-btn--secondary code-btn--sm"
            data-testid={`btn-clone-mutate-${item.id}`}
            onClick={onCloneMutate}
            style={{ display: 'inline-flex', alignItems: 'center', gap: '4px' }}
          >
            <Copy size={12} />
            克隆并改参
          </button>
          {onStatus && !isDraft && <>
            {isDisabled
              ? <button type="button" className="code-btn code-btn--secondary code-btn--sm" onClick={() => onStatus('ACTIVE')}>恢复生效</button>
              : <button type="button" className="code-btn code-btn--secondary code-btn--sm" onClick={() => onStatus('DISABLED')}>停用</button>}
            <button type="button" className="code-btn code-btn--secondary code-btn--sm" onClick={() => onStatus('DRAFT')}>退回草稿</button>
          </>}
          {canEdit && <>
          {isMutated && (
            <button
              type="button"
              className="code-btn code-btn--secondary code-btn--sm"
              data-testid={`btn-edit-mutation-${item.id}`}
              onClick={onEditMutation}
              style={{ display: 'inline-flex', alignItems: 'center', gap: '4px' }}
            >
              <Edit2 size={12} />
              编辑变异
            </button>
          )}
          <button
            type="button"
            className="code-btn code-btn--secondary code-btn--sm"
            onClick={onToggleMask}
            style={{ display: 'inline-flex', alignItems: 'center', gap: '4px' }}
          >
            <Shield size={12} />
            {isEditingMask ? '关闭掩码' : '字段掩码'}
          </button>
          <button
            type="button"
            className="code-btn code-btn--danger code-btn--sm"
            onClick={onDelete}
            title="从套件中移除该用例"
            style={{
              display: 'inline-flex',
              alignItems: 'center',
              gap: '4px',
              color: 'var(--color-danger)',
            }}
          >
            <Trash2 size={13} />
          </button></>}
        </div>
      </div>

      <div
        style={{
          display: 'flex',
          alignItems: 'center',
          gap: '16px',
          fontSize: '12px',
          color: 'var(--color-text-secondary)',
          marginBottom: '8px',
          flexWrap: 'wrap',
        }}
      >
        <div>
          服务接口:{' '}
          <span style={{ fontFamily: 'monospace', color: 'var(--color-text-primary)' }}>
            {item.service_name}::{item.operation}
          </span>
        </div>
        <div>
          报文大小: {item.raw_req_len}B / {item.raw_rsp_len}B ({item.rsp_seg_count} 段)
        </div>
        <div>
          专属 Mock:{' '}
          <span
            style={{
              color: item.scoped_mock_count > 0 ? 'var(--color-primary)' : 'var(--color-text-secondary)',
              fontWeight: item.scoped_mock_count > 0 ? 600 : 400,
            }}
          >
            {item.scoped_mock_count} 组规约
          </span>
        </div>
        {(item.event_snapshot_count || (item.event_injection_plans?.length ?? 0) > 0) && (
          <div data-testid={`suite-item-events-${item.id}`}>
            <span className="code-badge code-badge--info">
              {`⚡ ${item.event_injection_plans?.length || item.event_snapshot_count} 条契约事件快照`}
            </span>
          </div>
        )}
      </div>

      {item.event_injection_plans && item.event_injection_plans.length > 0 && (
        <div
          style={{
            display: 'flex',
            alignItems: 'center',
            gap: '6px',
            flexWrap: 'wrap',
            marginBottom: '6px',
            fontSize: '11px',
          }}
        >
          <span style={{ color: 'var(--color-text-secondary)' }}>固化事件:</span>
          {item.event_injection_plans.map((ep, idx) => (
            <span
              key={`${ep.topic}-${idx}`}
              className="code-badge code-badge--neutral code-font-mono"
            >
              {`${ep.topic} (${formatSuiteAnchorPair(ep.precondition_item_id, ep.target_record_id, ep.reference_type, suiteItemOrderMap)})`}
            </span>
          ))}
        </div>
      )}

      {item.mutation_patch_json && item.mutation_patch_json.length > 0 && (
        <div
          style={{
            display: 'flex',
            alignItems: 'center',
            gap: '6px',
            flexWrap: 'wrap',
            marginBottom: '6px',
          }}
        >
          <span style={{ fontSize: '11px', color: 'var(--color-text-secondary)' }}>变更摘要:</span>
          {item.mutation_patch_json.map((p, idx) => (
            <span
              key={`${p.field_path}-${idx}`}
              style={{
                fontSize: '11px',
                fontFamily: 'monospace',
                padding: '1px 6px',
                borderRadius: '4px',
                backgroundColor: 'var(--color-primary-bg)',
                color: 'var(--color-primary)',
                border: '1px solid var(--color-border)',
              }}
            >
              {p.field_path}: {String(p.old_value ?? '∅')} &rarr; {String(p.new_value ?? '∅')}
            </span>
          ))}
        </div>
      )}

      {children}
    </div>
  );
};

interface GoldenSuiteDetailDrawerProps {
  open: boolean;
  onClose: () => void;
  suiteId: number | null;
  onSuiteUpdated?: () => void;
  onExecuteSuite?: (suite: GoldenSuite) => void;
}

export const GoldenSuiteDetailDrawer: React.FC<GoldenSuiteDetailDrawerProps> = ({
  open,
  onClose,
  suiteId,
  onSuiteUpdated,
  onExecuteSuite,
}) => {
  const toast = useToast();
  const { user } = useModuleUser();
  const reviewBaseline = useConfirm();
  const isAdmin = user?.is_module_admin || user?.is_super_admin;
  const [draftEndpoint, setDraftEndpoint] = useState('');
  const [suite, setSuite] = useState<GoldenSuite | null>(null);
  useRecent('suite', open && suite?.id === suiteId ? suite.id : null);
  const [items, setItems] = useState<GoldenSuiteItemSummary[]>([]);
  const [loading, setLoading] = useState<boolean>(false);

  // 编辑套件元信息状态
  const [isEditingSuite, setIsEditingSuite] = useState<boolean>(false);
  const [editName, setEditName] = useState<string>('');
  const [editVersion, setEditVersion] = useState<string>('');
  const [editStatus, setEditStatus] = useState<'ACTIVE' | 'ARCHIVED'>('ACTIVE');
  const [editIgnorePaths, setEditIgnorePaths] = useState<string>('');
  const [editDescription, setEditDescription] = useState<string>('');
  const [savingSuite, setSavingSuite] = useState<boolean>(false);

  // 编辑单项掩码状态
  const [editingItemId, setEditingItemId] = useState<number | null>(null);
  const [itemMaskRules, setItemMaskRules] = useState<MaskRule[]>([]);
  const [newRulePath, setNewRulePath] = useState<string>('');
  const [newRuleStrategy, setNewRuleStrategy] = useState<'IGNORE' | 'REGEX' | 'FIXED'>('IGNORE');
  const [newRulePattern, setNewRulePattern] = useState<string>('');
  const [savingItem, setSavingItem] = useState<boolean>(false);

  // 删除确认模态窗状态（防误触，零原生 alert/confirm）
  const [deleteConfirmItem, setDeleteConfirmItem] = useState<GoldenSuiteItemSummary | null>(null);
  const [deletingItem, setDeletingItem] = useState<boolean>(false);

  // ADR-39 用例变异工坊抽屉状态 (入口 B)
  const [mutationTarget, setMutationTarget] = useState<{
    mode: 'clone_suite_item' | 'edit_mutated_item';
    item: GoldenSuiteItemSummary;
  } | null>(null);

  // ADR-39 Phase 3 (M69): 状态分签、草稿批量裂变、试跑与转正状态
  const canManage = Boolean(suite?.can_manage_active_items);
  const [statusTab, setStatusTab] = useState<GoldenItemStatus>('ACTIVE');
  const [selectedDraftIds, setSelectedDraftIds] = useState<number[]>([]);
  const [generateTargetItem, setGenerateTargetItem] = useState<GoldenSuiteItemSummary | null>(null);
  const [generateFieldPaths, setGenerateFieldPaths] = useState<string>('');
  const [generateMaxDrafts, setGenerateMaxDrafts] = useState<number>(20);
  const [generatingDrafts, setGeneratingDrafts] = useState<boolean>(false);

  const [executeDraftsModalOpen, setExecuteDraftsModalOpen] = useState<boolean>(false);
  const [draftAgents, setDraftAgents] = useState<Agent[]>([]);
  const [multiTargetAgents, setMultiTargetAgents] = useState<string[]>([]);
  const [draftAgentId, setDraftAgentId] = useState<string>('');
  const [draftCSGStrategy, setDraftCSGStrategy] = useState<CSGReplayStrategy>('PASSTHROUGH');
  const [runningDrafts, setRunningDrafts] = useState<boolean>(false);
  const [updatingDraftStatus, setUpdatingDraftStatus] = useState<boolean>(false);
  const [lastDraftTaskId, setLastDraftTaskId] = useState<number | null>(null);

  const activeItems = useMemo(() => filterSuiteItemsByStatus(items, 'ACTIVE'), [items]);
  const draftItems = useMemo(() => filterSuiteItemsByStatus(items, 'DRAFT').filter(it => canManage || it.created_by === user?.id), [items, canManage, user?.id]);
  const disabledItems = useMemo(() => filterSuiteItemsByStatus(items, 'DISABLED'), [items]);

  const tabItems = useMemo(
    () => statusTab === 'DRAFT' ? draftItems : filterSuiteItemsByStatus(items, statusTab),
    [items, statusTab, draftItems]
  );
  const organizedItems = useMemo(() => organizeSuiteItemTree(tabItems), [tabItems]);
  const suiteItemOrderMap = useMemo(() => {
    const map = new Map<string, number>();
    for (const it of items) {
      if (it.order_no > 0) {
        map.set(String(it.id), it.order_no);
      }
    }
    return map;
  }, [items]);

  const loadDetail = useCallback(async () => {
    if (!suiteId) return;
    setLoading(true);
    try {
      const res = await fetchGoldenSuite(suiteId);
      setSuite(res.suite);
      setItems(res.items || []);
      if (!res.suite.item_count && res.items.some(item => item.item_status === 'DRAFT')) setStatusTab('DRAFT');
      setEditName(res.suite.name);
      setEditVersion(res.suite.version);
      setEditStatus(res.suite.status);
      setEditIgnorePaths((res.suite.extra_ignore_paths || []).join(', '));
      setEditDescription(res.suite.description || '');
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '获取黄金套件详情失败');
    } finally {
      setLoading(false);
    }
  }, [suiteId, toast]);

  useEffect(() => {
    if (open && suiteId) {
      setIsEditingSuite(false);
      setEditingItemId(null);
      setStatusTab('ACTIVE');
      setSelectedDraftIds([]);
      setLastDraftTaskId(null);
      void loadDetail();
    } else {
      setSuite(null);
      setItems([]);
    }
  }, [open, suiteId, loadDetail]);

  if (!open) return null;

  const reviewTeamChange = (label: string) => reviewBaseline({
    title: label,
    content: `套件「${suite?.name}」的生效用例或配置将立即改变，影响团队回归和对应 CI 门禁。退出最后一条生效用例后，默认 CI 将跳过此套件。`,
    confirmText: '确认变更',
  });
  const updateStatus = async (ids: number[], target: GoldenItemStatus) => {
    if (!suite || !canManage || !ids.length) return;
    const label = { ACTIVE: '转为生效', DISABLED: '停用', DRAFT: '退回草稿' }[target];
    if (!await reviewTeamChange(`${label} · ${ids.length} 条用例`)) return;
    setUpdatingDraftStatus(true);
    try {
      const result = await mutationApi.batchUpdateGoldenSuiteItemStatus(suite.id, {
        item_ids: ids, target_status: target,
        ...(target === 'ACTIVE' && lastDraftTaskId ? { adopt_replay_task_id: lastDraftTaskId } : {}),
      });
      toast.success(`已更新 ${result.updated_count} 条用例`);
      setSelectedDraftIds([]);
      await loadDetail();
      onSuiteUpdated?.();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '更新用例状态失败');
    } finally {
      setUpdatingDraftStatus(false);
    }
  };

  const handleSaveSuite = async () => {
    if (!await reviewTeamChange('更新套件配置')) return;
    if (!suite) return;
    if (!editName.trim()) {
      toast.error('套件名称不能为空');
      return;
    }

    setSavingSuite(true);
    try {
      const paths = editIgnorePaths
        .split(',')
        .map((p) => p.trim())
        .filter(Boolean);

      const updated = await updateGoldenSuite(suite.id, {
        name: editName.trim(),
        version: editVersion.trim(),
        status: editStatus,
        extra_ignore_paths: paths,
        description: editDescription.trim(),
      });

      setSuite(updated);
      setIsEditingSuite(false);
      toast.success('黄金套件元信息已更新');
      if (onSuiteUpdated) onSuiteUpdated();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '更新套件信息失败');
    } finally {
      setSavingSuite(false);
    }
  };

  const handleConfirmDeleteItem = async () => {
    if (!suite || !deleteConfirmItem) return;
    setDeletingItem(true);
    try {
      await deleteGoldenSuiteItem(suite.id, deleteConfirmItem.id);
      toast.success(`用例 #${deleteConfirmItem.order_no} 已从套件中移除`);
      setDeleteConfirmItem(null);
      void loadDetail();
      if (onSuiteUpdated) onSuiteUpdated();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '移除用例失败');
    } finally {
      setDeletingItem(false);
    }
  };

  const startEditItemMask = (item: GoldenSuiteItemSummary) => {
    setEditingItemId(item.id);
    setItemMaskRules(item.mask_rules_json ? [...item.mask_rules_json] : []);
    setNewRulePath('');
    setNewRulePattern('');
  };

  const handleAddMaskRule = () => {
    if (!newRulePath.trim()) return;
    setItemMaskRules((prev) => [
      ...prev,
      {
        path: newRulePath.trim(),
        strategy: newRuleStrategy,
        pattern: newRulePattern.trim() || undefined,
      },
    ]);
    setNewRulePath('');
    setNewRulePattern('');
  };

  const handleRemoveMaskRule = (idx: number) => {
    setItemMaskRules((prev) => prev.filter((_, i) => i !== idx));
  };

  const handleSaveItemMask = async (itemId: number) => {
    if (!suite) return;
    if (items.find(item => item.id === itemId)?.item_status !== 'DRAFT' && !await reviewTeamChange('更新基线掩码')) return;
    setSavingItem(true);
    try {
      await updateGoldenSuiteItem(suite.id, itemId, {
        mask_rules_json: itemMaskRules,
      });
      toast.success('用例字段级掩码已保存');
      setEditingItemId(null);
      void loadDetail();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '保存掩码规则失败');
    } finally {
      setSavingItem(false);
    }
  };

  return (
    <Drawer
      open={open}
      onClose={onClose}
      width="min(720px, 94vw)"
      destroyOnClose
      testId="golden-suite-detail-drawer"
      bodyStyle={{ padding: '20px', gap: 0 }}
      title={
        <div style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
          <Sparkles size={20} color="var(--color-warning, #d97706)" />
          <span>黄金契约用例套件详情</span>
          {suite && (
            <span
              style={{
                fontSize: '12px',
                padding: '2px 8px',
                borderRadius: '12px',
                backgroundColor:
                  suite.status === 'ACTIVE'
                    ? 'var(--color-success-bg, #ecfdf5)'
                    : 'var(--color-neutral-bg, #f1f5f9)',
                color:
                  suite.status === 'ACTIVE'
                    ? 'var(--color-success-text, #059669)'
                    : 'var(--color-text-secondary, #64748b)',
                fontWeight: 600,
              }}
            >
              {suite.status === 'ACTIVE' ? '生效中' : '已归档'}
            </span>
          )}
        </div>
      }
      extra={
        suite && onExecuteSuite ? (
          <button
            type="button"
            className="code-btn code-btn--primary code-btn--sm"
            disabled={!suite.item_count} onClick={() => onExecuteSuite(suite)}
            style={{ display: 'inline-flex', alignItems: 'center', gap: '4px' }}
          >
            <Play size={14} />
            脱机回归
          </button>
        ) : undefined
      }
    >
      <div>
          {loading ? (
            <div
              style={{
                padding: '40px',
                textAlign: 'center',
                color: 'var(--color-text-secondary, #64748b)',
              }}
            >
              正在读取套件自包含快照与用例账本...
            </div>
          ) : !suite ? (
            <div style={{ padding: '40px', textAlign: 'center' }}>未找到套件数据</div>
          ) : (
            <>
              {/* 套件元信息卡片 */}
              <div
                style={{
                  padding: '16px',
                  border: '1px solid var(--color-border, #e2e8f0)',
                  borderRadius: '8px',
                  backgroundColor: 'var(--color-bg-secondary, #f8fafc)',
                  marginBottom: '20px',
                }}
              >
                <div
                  style={{
                    display: 'flex',
                    alignItems: 'center',
                    justifyContent: 'space-between',
                    marginBottom: '12px',
                  }}
                >
                  <div style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
                    <span
                      style={{
                        fontSize: '11px',
                        fontFamily: 'monospace',
                        padding: '2px 6px',
                        borderRadius: '4px',
                        backgroundColor: 'var(--color-bg-tertiary, #e2e8f0)',
                        color: 'var(--color-text-secondary, #475569)',
                      }}
                    >
                      {suite.code}
                    </span>
                    <span
                      style={{
                        fontSize: '16px',
                        fontWeight: 600,
                        color: 'var(--color-text-primary, #0f172a)',
                      }}
                    >
                      {suite.name}
                    </span>
                    <span
                      style={{
                        fontSize: '11px',
                        padding: '2px 6px',
                        borderRadius: '4px',
                        backgroundColor: 'var(--color-primary-bg, #eff6ff)',
                        color: 'var(--color-primary, #2563eb)',
                        fontWeight: 500,
                      }}
                    >
                      {suite.version}
                    </span>
                  </div>

                  {!isAdmin ? null : !isEditingSuite ? (
                    <button
                      type="button"
                      className="code-btn code-btn--secondary code-btn--sm"
                      onClick={() => setIsEditingSuite(true)}
                      style={{ display: 'inline-flex', alignItems: 'center', gap: '4px' }}
                    >
                      <Edit2 size={13} />
                      编辑配置
                    </button>
                  ) : (
                    <div style={{ display: 'flex', gap: '6px' }}>
                      <button
                        type="button"
                        className="code-btn code-btn--primary code-btn--sm"
                        disabled={savingSuite}
                        onClick={handleSaveSuite}
                        style={{ display: 'inline-flex', alignItems: 'center', gap: '4px' }}
                      >
                        <Check size={13} />
                        保存
                      </button>
                      <button
                        type="button"
                        className="code-btn code-btn--secondary code-btn--sm"
                        onClick={() => setIsEditingSuite(false)}
                      >
                        取消
                      </button>
                    </div>
                  )}
                </div>

                {isEditingSuite ? (
                  <div style={{ display: 'flex', flexDirection: 'column', gap: '10px' }}>
                    <div>
                      <label style={{ fontSize: '12px', color: 'var(--color-text-secondary)' }}>
                        套件名称:
                      </label>
                      <input
                        type="text"
                        className="code-input"
                        value={editName}
                        onChange={(e) => setEditName(e.target.value)}
                        style={{ width: '100%', marginTop: '4px' }}
                      />
                    </div>
                    <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: '12px' }}>
                      <div>
                        <label style={{ fontSize: '12px', color: 'var(--color-text-secondary)' }}>
                          版本标识:
                        </label>
                        <input
                          type="text"
                          className="code-input"
                          value={editVersion}
                          onChange={(e) => setEditVersion(e.target.value)}
                          style={{ width: '100%', marginTop: '4px' }}
                        />
                      </div>
                      <div>
                        <label style={{ fontSize: '12px', color: 'var(--color-text-secondary)' }}>
                          生命周期状态:
                        </label>
                        <select
                          className="code-select"
                          value={editStatus}
                          onChange={(e) =>
                            setEditStatus(e.target.value as 'ACTIVE' | 'ARCHIVED')
                          }
                          style={{ width: '100%', marginTop: '4px' }}
                        >
                          <option value="ACTIVE">ACTIVE (生效中)</option>
                          <option value="ARCHIVED">ARCHIVED (已归档)</option>
                        </select>
                      </div>
                    </div>
                    <div>
                      <label style={{ fontSize: '12px', color: 'var(--color-text-secondary)' }}>
                        全局 Diff 忽略路径 (英文逗号分隔):
                      </label>
                      <input
                        type="text"
                        className="code-input"
                        value={editIgnorePaths}
                        onChange={(e) => setEditIgnorePaths(e.target.value)}
                        placeholder="例如: rsp.timestamp, rsp.trace_id"
                        style={{ width: '100%', marginTop: '4px' }}
                      />
                    </div>
                    <div>
                      <label style={{ fontSize: '12px', color: 'var(--color-text-secondary)' }}>
                        套件描述:
                      </label>
                      <textarea
                        className="code-textarea"
                        value={editDescription}
                        onChange={(e) => setEditDescription(e.target.value)}
                        rows={2}
                        style={{ width: '100%', marginTop: '4px', resize: 'vertical' }}
                      />
                    </div>
                  </div>
                ) : (
                  <>
                    <div
                      style={{
                        display: 'grid',
                        gridTemplateColumns: 'repeat(2, 1fr)',
                        gap: '10px',
                        fontSize: '12px',
                        color: 'var(--color-text-secondary, #64748b)',
                      }}
                    >
                      <div>
                        <strong>绑定标准架构进程: </strong>
                        <span style={{ color: 'var(--color-text-primary, #0f172a)' }}>
                          {suite.arch_process?.name || `进程 ID: ${suite.arch_process_id}`}
                          {suite.arch_process?.code && ` (${suite.arch_process.code})`}
                        </span>
                      </div>
                      <div>
                        <strong>固化用例总数: </strong>
                        <span style={{ color: 'var(--color-primary, #2563eb)', fontWeight: 600 }}>
                          {suite.item_count || items.length} 条
                        </span>
                      </div>
                    </div>

                    {suite.description && (
                      <div
                        style={{
                          marginTop: '8px',
                          fontSize: '12px',
                          color: 'var(--color-text-secondary, #475569)',
                        }}
                      >
                        <strong>套件说明: </strong>
                        {suite.description}
                      </div>
                    )}

                    {/* 全局忽略路径标签 */}
                    {suite.extra_ignore_paths && suite.extra_ignore_paths.length > 0 && (
                      <div style={{ marginTop: '10px', display: 'flex', alignItems: 'center', gap: '6px', flexWrap: 'wrap' }}>
                        <span style={{ fontSize: '11px', color: 'var(--color-text-secondary, #64748b)' }}>
                          全局忽略字段:
                        </span>
                        {suite.extra_ignore_paths.map((p) => (
                          <span
                            key={p}
                            style={{
                              fontSize: '11px',
                              fontFamily: 'monospace',
                              padding: '1px 6px',
                              borderRadius: '4px',
                              backgroundColor: 'var(--color-neutral-bg, #f1f5f9)',
                              border: '1px solid var(--color-border, #e2e8f0)',
                              color: 'var(--color-text-primary, #0f172a)',
                            }}
                          >
                            {p}
                          </span>
                        ))}
                      </div>
                    )}
                  </>
                )}
              </div>

              {/* 用例项账本 */}
              <div style={{ marginBottom: '16px' }}>
                <div
                  style={{
                    display: 'flex',
                    alignItems: 'center',
                    justifyContent: 'space-between',
                    marginBottom: '10px',
                  }}
                >
                  <div style={{ display: 'flex', alignItems: 'center', gap: '6px' }}>
                    <Layers size={16} color="var(--color-primary, #2563eb)" />
                    <span
                      style={{
                        fontSize: '14px',
                        fontWeight: 600,
                        color: 'var(--color-text-primary, #0f172a)',
                      }}
                    >
                      固化自包含契约用例清单 ({items.length})
                    </span>
                  </div>
                  <span style={{ fontSize: '12px', color: 'var(--color-text-secondary, #64748b)' }}>
                    脱机回归将严格按序号顺序回放
                  </span>
                </div>

                {/* 状态分签切换 (ACTIVE / DRAFT / DISABLED) */}
                <div style={{ display: 'flex', gap: '6px', marginBottom: '10px', flexWrap: 'wrap' }}>
                  <button
                    type="button"
                    className={`code-btn code-btn--sm ${statusTab === 'ACTIVE' ? 'code-btn--primary' : 'code-btn--secondary'}`}
                    data-testid="tab-suite-items-active"
                    onClick={() => setStatusTab('ACTIVE')}
                  >
                    {`生效用例 (${activeItems.length})`}
                  </button>
                  <button
                    type="button"
                    className={`code-btn code-btn--sm ${statusTab === 'DRAFT' ? 'code-btn--primary' : 'code-btn--secondary'}`}
                    data-testid="tab-suite-items-draft"
                    onClick={() => setStatusTab('DRAFT')}
                  >
                    {`草稿箱 (${draftItems.length})`}
                  </button>
                  <button
                    type="button"
                    className={`code-btn code-btn--sm ${statusTab === 'DISABLED' ? 'code-btn--primary' : 'code-btn--secondary'}`}
                    data-testid="tab-suite-items-disabled"
                    onClick={() => setStatusTab('DISABLED')}
                  >
                    {`已停用 (${disabledItems.length})`}
                  </button>
                </div>

                {lastDraftTaskId && <ModuleLink to={`/replay?task_id=${lastDraftTaskId}`}>查看试跑差异与事件证据</ModuleLink>}
                {statusTab === 'DRAFT' && draftItems.length > 0 && (
                  <SuiteDraftsBatchToolbar
                    canManage={canManage}
                    canRun={draftItems.every(it => !selectedDraftIds.includes(it.id) || it.created_by === user?.id)}
                    selectedCount={selectedDraftIds.length}
                    totalDraftCount={draftItems.length}
                    lastDraftTaskId={lastDraftTaskId}
                    running={runningDrafts}
                    updating={updatingDraftStatus}
                    onSelectAll={() => setSelectedDraftIds(draftItems.map(it => it.id))}
                    onClearSelection={() => setSelectedDraftIds([])}
                    onExecuteSelected={() => {
                      void (async () => {
                        try {
                          const [raw, targets] = await Promise.all([
                            agentApi.listAgents(), agentApi.listReplayTargetProcesses(String(suite.arch_process_id)),
                          ]);
                          const list = Array.isArray(raw) ? raw : raw.items ?? [];
                          const counts = new Map<string, number>();
                          for (const target of targets) {
                            const key = String(target.agent_id);
                            counts.set(key, (counts.get(key) ?? 0) + 1);
                          }
                          const online = list.filter(a => a.status === 'ONLINE' && counts.has(String(a.id)));
                          const idle = online.filter(a => !a.lease_type);
                          setMultiTargetAgents([...counts].filter(([, n]) => n > 1).map(([id]) => id));
                          setDraftAgents(online);
                          setDraftAgentId(idle.length === 1 ? String(idle[0].id) : '');
                          setDraftEndpoint('');
                        } catch {
                          toast.error('读取试跑目标失败，请重试');
                          return;
                        }
                        setExecuteDraftsModalOpen(true);
                      })();
                    }}
                    onPromoteSelected={() => void updateStatus(selectedDraftIds, 'ACTIVE')}
                    onDisableSelected={() => void updateStatus(selectedDraftIds, 'DISABLED')}
                  />
                )}

                {tabItems.length === 0 ? (
                  <div
                    style={{
                      padding: '30px',
                      textAlign: 'center',
                      border: '1px dashed var(--color-border)',
                      borderRadius: '8px',
                      color: 'var(--color-text-secondary)',
                      fontSize: '13px',
                    }}
                  >
                    {statusTab === 'DRAFT'
                      ? '草稿箱为空。可点击生效种子用例上的「批量生成边界草稿」自动裂变。'
                      : '暂无当前状态的用例。'}
                  </div>
                ) : (
                  <div style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
                    {organizedItems.map(({ item, depth }) => {
                      const isEditingThis = editingItemId === item.id;
                      const isDraftItem = item.item_status === 'DRAFT';
                      return (
                        <SuiteItemTreeCard
                          key={item.id}
                          item={item}
                          suiteItemOrderMap={suiteItemOrderMap}
                          depth={depth}
                          isEditingMask={isEditingThis}
                          canEdit={canManage || (isDraftItem && item.created_by === user?.id)}
                          onStatus={canManage ? status => void updateStatus([item.id], status) : undefined}
                          selectable={isDraftItem && (canManage || item.created_by === user?.id)}
                          selected={selectedDraftIds.includes(item.id)}
                          onToggleSelect={() =>
                            setSelectedDraftIds((prev) =>
                              prev.includes(item.id)
                                ? prev.filter((id) => id !== item.id)
                                : [...prev, item.id]
                            )
                          }
                          onToggleMask={() =>
                            isEditingThis ? setEditingItemId(null) : startEditItemMask(item)
                          }
                          onDelete={() => setDeleteConfirmItem(item)}
                          onCloneMutate={() =>
                            setMutationTarget({ mode: 'clone_suite_item', item })
                          }
                          onEditMutation={() =>
                            setMutationTarget({ mode: 'edit_mutated_item', item })
                          }
                          onGenerateDrafts={() => {
                            setGenerateTargetItem(item);
                            setGenerateFieldPaths('');
                            setGenerateMaxDrafts(20);
                          }}
                        >

                          {/* 字段掩码规则预览 */}
                          {item.mask_rules_json && item.mask_rules_json.length > 0 && (
                            <div
                              style={{
                                display: 'flex',
                                alignItems: 'center',
                                gap: '6px',
                                flexWrap: 'wrap',
                                marginBottom: isEditingThis ? '12px' : '0',
                              }}
                            >
                              <span style={{ fontSize: '11px', color: 'var(--color-text-secondary)' }}>
                                动态掩码:
                              </span>
                              {item.mask_rules_json.map((r, rIdx) => (
                                <span
                                  key={rIdx}
                                  style={{
                                    fontSize: '11px',
                                    padding: '1px 6px',
                                    borderRadius: '4px',
                                    backgroundColor: 'var(--color-info-bg, #eff6ff)',
                                    border: '1px solid var(--color-info-border, #bfdbfe)',
                                    color: 'var(--color-primary, #1d4ed8)',
                                  }}
                                >
                                  {r.path} [{r.strategy}]
                                </span>
                              ))}
                            </div>
                          )}

                          {/* 掩码编辑面板 */}
                          {isEditingThis && (
                            <div
                              style={{
                                marginTop: '10px',
                                padding: '12px',
                                backgroundColor: 'var(--color-bg-secondary, #f8fafc)',
                                borderRadius: '6px',
                                border: '1px solid var(--color-border, #e2e8f0)',
                              }}
                            >
                              <div
                                style={{
                                  fontSize: '12px',
                                  fontWeight: 600,
                                  marginBottom: '8px',
                                  color: 'var(--color-text-primary, #0f172a)',
                                }}
                              >
                                编辑字段级对比掩码规则 (MaskRules)
                              </div>

                              {itemMaskRules.length > 0 ? (
                                <div
                                  style={{
                                    display: 'flex',
                                    flexDirection: 'column',
                                    gap: '6px',
                                    marginBottom: '10px',
                                  }}
                                >
                                  {itemMaskRules.map((mr, mIdx) => (
                                    <div
                                      key={mIdx}
                                      style={{
                                        display: 'flex',
                                        alignItems: 'center',
                                        justifyContent: 'space-between',
                                        padding: '4px 8px',
                                        backgroundColor: 'var(--color-bg-primary, #ffffff)',
                                        border: '1px solid var(--color-border, #e2e8f0)',
                                        borderRadius: '4px',
                                        fontSize: '12px',
                                      }}
                                    >
                                      <span>
                                        <code style={{ color: 'var(--color-primary, #2563eb)' }}>
                                          {mr.path}
                                        </code>{' '}
                                        <span style={{ color: 'var(--color-text-secondary)' }}>
                                          策略: {mr.strategy}
                                          {mr.pattern ? ` (${mr.pattern})` : ''}
                                        </span>
                                      </span>
                                      <button
                                        type="button"
                                        onClick={() => handleRemoveMaskRule(mIdx)}
                                        style={{
                                          background: 'none',
                                          border: 'none',
                                          cursor: 'pointer',
                                          color: 'var(--color-danger, #ef4444)',
                                        }}
                                      >
                                        <X size={14} />
                                      </button>
                                    </div>
                                  ))}
                                </div>
                              ) : (
                                <div
                                  style={{
                                    fontSize: '11px',
                                    color: 'var(--color-text-secondary, #64748b)',
                                    marginBottom: '8px',
                                  }}
                                >
                                  暂无特定掩码规则（将应用全局忽略配置）
                                </div>
                              )}

                              {/* 添加掩码输入条 */}
                              <div
                                style={{
                                  display: 'flex',
                                  alignItems: 'center',
                                  gap: '8px',
                                  marginBottom: '10px',
                                }}
                              >
                                <input
                                  type="text"
                                  className="code-input"
                                  placeholder="字段路径如 rsp.seq_id"
                                  value={newRulePath}
                                  onChange={(e) => setNewRulePath(e.target.value)}
                                  style={{ flex: 1, fontSize: '12px' }}
                                />
                                <select
                                  className="code-select"
                                  value={newRuleStrategy}
                                  onChange={(e) =>
                                    setNewRuleStrategy(
                                      e.target.value as 'IGNORE' | 'REGEX' | 'FIXED'
                                    )
                                  }
                                  style={{ width: '100px', fontSize: '12px' }}
                                >
                                  <option value="IGNORE">IGNORE</option>
                                  <option value="REGEX">REGEX</option>
                                  <option value="FIXED">FIXED</option>
                                </select>
                                <button
                                  type="button"
                                  className="code-btn code-btn--secondary code-btn--sm"
                                  onClick={handleAddMaskRule}
                                  style={{ display: 'inline-flex', alignItems: 'center', gap: '4px' }}
                                >
                                  <Plus size={12} />
                                  添加
                                </button>
                              </div>

                              <div style={{ display: 'flex', justifyContent: 'flex-end', gap: '8px' }}>
                                <button
                                  type="button"
                                  className="code-btn code-btn--primary code-btn--sm"
                                  disabled={savingItem}
                                  onClick={() => handleSaveItemMask(item.id)}
                                >
                                  {savingItem ? '保存中...' : '保存掩码'}
                                </button>
                              </div>
                            </div>
                          )}
                        </SuiteItemTreeCard>
                      );
                    })}
                  </div>
                )}
              </div>
            </>
          )}
        </div>

        {/* 自定义删除确认模态框（防误触，零原生 alert/confirm） */}
        {deleteConfirmItem && (
          <Modal
            open={Boolean(deleteConfirmItem)}
            onClose={() => setDeleteConfirmItem(null)}
            title="移除黄金契约用例确认"
            width="sm"
            footer={
              <div className="code-modal-footer">
                <button
                  type="button"
                  className="code-btn code-btn--secondary"
                  onClick={() => setDeleteConfirmItem(null)}
                  disabled={deletingItem}
                >
                  取消
                </button>
                <button
                  type="button"
                  className="code-btn code-btn--danger"
                  disabled={deletingItem}
                  onClick={() => void handleConfirmDeleteItem()}
                  data-testid="btn-confirm-delete-suite-item"
                >
                  {deletingItem ? '移除中...' : '确认移除'}
                </button>
              </div>
            }
          >
            <div className="code-p-md">
              <p>
                确定要从套件「{suite?.name}」中移除用例{' '}
                <strong>
                  #{deleteConfirmItem.order_no} [{deleteConfirmItem.name || deleteConfirmItem.operation}]
                </strong>{' '}
                吗？{deleteConfirmItem.item_status === 'ACTIVE' && '移除后立即影响团队回归和 CI 门禁。'}
              </p>
            </div>
          </Modal>
        )}

        {/* 批量生成边界草稿弹窗 (@code/common Modal) */}
        {generateTargetItem && suite && (
          <Modal
            open={Boolean(generateTargetItem)}
            onClose={() => setGenerateTargetItem(null)}
            title="批量生成边界草稿"
            width="sm"
            footer={
              <div className="code-modal-footer">
                <button
                  type="button"
                  className="code-btn code-btn--secondary"
                  onClick={() => setGenerateTargetItem(null)}
                  disabled={generatingDrafts}
                >
                  取消
                </button>
                <button
                  type="button"
                  className="code-btn code-btn--primary"
                  data-testid="btn-confirm-generate-drafts"
                  disabled={generatingDrafts}
                  onClick={() => {
                    void (async () => {
                      setGeneratingDrafts(true);
                      try {
                        const fieldList = generateFieldPaths
                          .split(',')
                          .map((s) => s.trim())
                          .filter(Boolean);
                        const resp = await mutationApi.generateMutationDrafts(
                          suite.id,
                          generateTargetItem.id,
                          {
                            ...(fieldList.length > 0 ? { field_paths: fieldList } : {}),
                            max_drafts: generateMaxDrafts,
                          }
                        );
                        toast.success(`已生成 ${resp.created_count} 条边界草稿用例`);
                        setGenerateTargetItem(null);
                        setStatusTab('DRAFT');
                        await loadDetail();
                        if (onSuiteUpdated) onSuiteUpdated();
                      } catch (err) {
                        toast.error(err instanceof Error ? err.message : '生成边界草稿失败');
                      } finally {
                        setGeneratingDrafts(false);
                      }
                    })();
                  }}
                >
                  {generatingDrafts ? '生成中...' : '确认生成草稿'}
                </button>
              </div>
            }
          >
            <div className="code-p-md" style={{ display: 'flex', flexDirection: 'column', gap: '10px' }}>
              <div style={{ fontSize: '12px', color: 'var(--color-text-secondary)' }}>
                {`基于种子 #${generateTargetItem.order_no} [${generateTargetItem.name || generateTargetItem.operation}] 自动裂变数值极值、空串、空列表及未覆盖枚举草稿。`}
              </div>
              <div>
                <label className="code-field-label">指定裂变字段路径 (可选，英文逗号分隔):</label>
                <input
                  type="text"
                  className="code-input"
                  placeholder="留空则扫描全部标量/枚举/列表字段"
                  value={generateFieldPaths}
                  onChange={(e) => setGenerateFieldPaths(e.target.value)}
                />
              </div>
              <div>
                <label className="code-field-label">最大生成条数 (1~50):</label>
                <input
                  type="number"
                  className="code-input"
                  min={1}
                  max={50}
                  value={generateMaxDrafts}
                  onChange={(e) => setGenerateMaxDrafts(Math.max(1, Math.min(50, Number(e.target.value) || 20)))}
                />
              </div>
            </div>
          </Modal>
        )}

        {/* 批量试跑草稿弹窗 (@code/common Modal) */}
        {executeDraftsModalOpen && suite && (
          <Modal
            open={executeDraftsModalOpen}
            onClose={() => setExecuteDraftsModalOpen(false)}
            title="批量试跑选中草稿 (SINGLE_DEBUG)"
            width="sm"
            footer={
              <div className="code-modal-footer">
                <button
                  type="button"
                  className="code-btn code-btn--secondary"
                  onClick={() => setExecuteDraftsModalOpen(false)}
                  disabled={runningDrafts}
                >
                  取消
                </button>
                <button
                  type="button"
                  className="code-btn code-btn--primary"
                  data-testid="btn-confirm-execute-drafts"
                  disabled={runningDrafts || !draftAgentId || (multiTargetAgents.includes(draftAgentId) && !draftEndpoint.trim())}
                  onClick={() => {
                    void (async () => {
                      setRunningDrafts(true);
                      try {
                        const res = await mutationApi.executeGoldenSuiteDrafts(suite.id, {
                          env_agent_id: Number(draftAgentId), csg_addr: draftEndpoint || undefined,
                          item_ids: selectedDraftIds,
                          csg_strategy: draftCSGStrategy,
                        });
                        let settled = res.task;
                        for (let i = 0; i < 60; i++) {
                          if (
                            settled.lifecycle_state === 'COMPLETED' ||
                            settled.lifecycle_state === 'FAILED' ||
                            settled.lifecycle_state === 'CANCELLED'
                          ) {
                            break;
                          }
                          await new Promise<void>((resolve) => {
                            setTimeout(resolve, 300);
                          });
                          settled = await replayApi.getReplayTask(res.task.id);
                        }
                        setLastDraftTaskId(Number(settled.id));
                        setExecuteDraftsModalOpen(false);
                        toast.success(`草稿批量试跑完成 (${settled.passed_requests}/${settled.total_requests} PASS)，可查看本次差异`);
                      } catch (err) {
                        toast.error(err instanceof Error ? err.message : '发起草稿批量试跑失败');
                      } finally {
                        setRunningDrafts(false);
                      }
                    })();
                  }}
                >
                  {runningDrafts ? '试跑执行中...' : '开始试跑'}
                </button>
              </div>
            }
          >
            <div className="code-p-md" style={{ display: 'flex', flexDirection: 'column', gap: '10px' }}>
              <div>
                <label className="code-field-label">目标在线环境 Agent:</label>
                <select
                  className="code-select"
                  value={draftAgentId}
                  onChange={(e) => { setDraftAgentId(e.target.value); setDraftEndpoint(''); }}
                >
                  <option value="">-- 请选择 Agent --</option>
                  {draftAgents.map((a) => (
                    <option key={a.id} value={String(a.id)}>
                      {a.name}
                    </option>
                  ))}
                </select>
              </div>
              <AgentEnvironmentSelect key={draftAgentId} agentId={draftAgentId} archProcessId={suite.arch_process_id}
                value={draftEndpoint} onChange={setDraftEndpoint} />
              <p>本次试跑仅供个人调试，不计入团队回归。{Array.from(new Set(draftItems.filter(it => selectedDraftIds.includes(it.id)).flatMap(it => it.event_injection_plans?.map(plan => plan.topic) ?? []))).join('、')}</p>
              <div>
                <label className="code-field-label">CSG 仿真策略:</label>
                <select
                  className="code-select"
                  value={draftCSGStrategy}
                  onChange={(e) => setDraftCSGStrategy(e.target.value as CSGReplayStrategy)}
                >
                  <option value="PASSTHROUGH">PASSTHROUGH</option>
                  <option value="CLIENT_INJECT">CLIENT_INJECT</option>
                  <option value="PUB_STUB">PUB_STUB</option>
                  <option value="MOCK_SERVER">MOCK_SERVER</option>
                </select>
              </div>
            </div>
          </Modal>
        )}

        {/* 用例变异工坊抽屉 (ADR-39 入口 B: 克隆并改参 / 编辑变异) */}
        <CaseMutationWorkbenchDrawer
          open={Boolean(mutationTarget)}
          onClose={() => setMutationTarget(null)}
          mode={mutationTarget?.mode ?? 'clone_suite_item'}
          sourceType="SUITE_ITEM"
          sourceId={mutationTarget ? mutationTarget.item.id : null}
          suiteId={suite?.id ?? null}
          onSaved={() => {
            void loadDetail();
            if (onSuiteUpdated) onSuiteUpdated();
          }}
        />
    </Drawer>
  );
};

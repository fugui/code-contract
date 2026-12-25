import React, { useCallback, useEffect, useMemo, useState } from 'react';
import { useSearchParams } from 'react-router-dom';
import { Link2, List, Radar, Zap } from 'lucide-react';
import { useConfirm } from '@code/common';
import * as archApi from '../../api/arch';
import * as eventApi from '../../api/contract_event';
import { EventCatalogImportModal } from '../../components/EventCatalogImportModal/EventCatalogImportModal';
import { useModuleUser } from '../../context/ModuleUserContext';
import { useUrlPagination } from '../../hooks/useUrlPagination';
import type {
  ArchProcess,
  ContractEventBinding,
  ContractEventCatalog,
  EventBindingStatus,
  EventCatalogSummaryDTO,
} from '../../types';
import { useToast } from '../../utils/toast';
import { EventBindingFormModal } from './EventBindingFormModal';
import { EventBindingsTab } from './EventBindingsTab';
import { EventCandidatesTab } from './EventCandidatesTab';
import { EventCatalogDetailDrawer } from './EventCatalogDetailDrawer';
import { EventCatalogTab } from './EventCatalogTab';
import {
  deriveBindingPresetFromCatalog,
  resolveBindingStatus,
  type CatalogQuickFilter,
} from './eventContractHelpers';
import './EventContractsWorkbenchPage.css';

const EMPTY_SUMMARY: EventCatalogSummaryDTO = {
  total: 0,
  protobuf: 0,
  c_struct: 0,
  raw_bytes: 0,
  dynamic: 0,
  stateful: 0,
  bound: 0,
  draft_bound: 0,
};

function parseQuickFilter(raw: string | null): CatalogQuickFilter {
  switch (raw) {
    case 'protobuf':
    case 'c_struct':
    case 'raw_bytes':
    case 'stateful':
    case 'bound':
    case 'dynamic':
      return raw;
    default:
      return 'all';
  }
}

export interface EventContractsWorkbenchPageProps {
  initialView?: 'catalog' | 'bindings' | 'candidates';
  initialCatalogs?: ContractEventCatalog[];
  initialSummary?: EventCatalogSummaryDTO;
  initialBindings?: ContractEventBinding[];
  initialArchProcesses?: ArchProcess[];
}

export const EventContractsWorkbenchPage: React.FC<EventContractsWorkbenchPageProps> = ({
  initialView,
  initialCatalogs,
  initialSummary,
  initialBindings,
  initialArchProcesses,
}) => {
  const [searchParams, setSearchParams] = useSearchParams();
  const { user } = useModuleUser();
  const toast = useToast();
  const confirmDialog = useConfirm();
  const isAdmin = Boolean(user?.is_module_admin || user?.is_super_admin);

  const rawView = searchParams.get('view');
  const activeView: 'catalog' | 'bindings' | 'candidates' =
    rawView === 'bindings'
      ? 'bindings'
      : rawView === 'candidates'
      ? 'candidates'
      : rawView === 'catalog'
      ? 'catalog'
      : initialView || 'catalog';

  const rawVersionId = searchParams.get('version_id');
  const versionId = rawVersionId && Number(rawVersionId) > 0 ? Number(rawVersionId) : undefined;
  const search = searchParams.get('search') || '';
  const quickFilter = parseQuickFilter(searchParams.get('filter'));
  const topicParam = searchParams.get('topic') || '';

  const { page, pageSize, setPage, setPageSize } = useUrlPagination({ defaultPageSize: 25 });

  const [catalogs, setCatalogs] = useState<ContractEventCatalog[]>(initialCatalogs ?? []);
  const [allCatalogOptions, setAllCatalogOptions] = useState<ContractEventCatalog[]>(initialCatalogs ?? []);
  const [catalogTotal, setCatalogTotal] = useState<number>(initialCatalogs?.length ?? 0);
  const [catalogSummary, setCatalogSummary] = useState<EventCatalogSummaryDTO>(initialSummary ?? EMPTY_SUMMARY);
  const [catalogLoading, setCatalogLoading] = useState(false);

  const [bindings, setBindings] = useState<ContractEventBinding[]>(initialBindings ?? []);
  const [templates, setTemplates] = useState<ContractEventBinding[]>([]);
  const [bindingsLoading, setBindingsLoading] = useState(false);

  const [archProcesses, setArchProcesses] = useState<ArchProcess[]>(initialArchProcesses ?? []);

  const [importModalOpen, setImportModalOpen] = useState(false);
  const [detailCatalog, setDetailCatalog] = useState<ContractEventCatalog | null>(null);

  const [bindingModalOpen, setBindingModalOpen] = useState(false);
  const [editingBinding, setEditingBinding] = useState<ContractEventBinding | null>(null);
  const [bindingPreset, setBindingPreset] = useState<Partial<ContractEventBinding> | null>(null);
  const [bindingStatusOverride, setBindingStatusOverride] = useState<EventBindingStatus | undefined>(undefined);

  const updateParams = useCallback(
    (patch: Record<string, string | null | undefined>) => {
      setSearchParams((prev) => {
        const next = new URLSearchParams(prev);
        Object.entries(patch).forEach(([k, v]) => {
          if (v === undefined || v === null || v === '') next.delete(k);
          else next.set(k, v);
        });
        return next;
      });
    },
    [setSearchParams]
  );

  const loadArchProcesses = useCallback(async () => {
    if (typeof archApi.listArchProcessGroups !== 'function') return;
    try {
      const res = await archApi.listArchProcessGroups();
      const flat: ArchProcess[] = [];
      for (const g of res?.items || []) {
        for (const p of g.processes || []) {
          flat.push(p);
        }
      }
      setArchProcesses(flat);
    } catch {
      // 容错降级：仅影响进程名称展示
    }
  }, []);

  const loadBindings = useCallback(async () => {
    setBindingsLoading(true);
    try {
      const res = await eventApi.listContractEventBindings();
      setBindings(res?.items || []);
      setTemplates(res?.default_templates || []);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '加载绑定规则失败');
    } finally {
      setBindingsLoading(false);
    }
  }, [toast]);

  const loadCatalogs = useCallback(async () => {
    setCatalogLoading(true);
    try {
      const params: Parameters<typeof eventApi.listContractEventCatalogs>[0] = {
        version_id: versionId,
        search: search.trim() || undefined,
        page,
        page_size: pageSize,
      };
      if (quickFilter === 'protobuf') params.payload_format = 'PROTOBUF';
      else if (quickFilter === 'c_struct') params.payload_format = 'C_STRUCT';
      else if (quickFilter === 'raw_bytes') params.payload_format = 'RAW_BYTES';
      else if (quickFilter === 'stateful') params.stateful_hint = true;
      else if (quickFilter === 'bound') params.binding_status = 'BOUND';
      else if (quickFilter === 'dynamic') params.is_dynamic = true;

      const res = await eventApi.listContractEventCatalogs(params);
      const list = res?.items || [];
      setCatalogs(list);
      setCatalogTotal(res?.total ?? list.length);
      if (res?.summary) {
        setCatalogSummary(res.summary);
      } else {
        setCatalogSummary({
          total: list.length,
          protobuf: list.filter((c) => c.payload_format === 'PROTOBUF').length,
          c_struct: list.filter((c) => c.payload_format === 'C_STRUCT').length,
          raw_bytes: list.filter((c) => c.payload_format === 'RAW_BYTES').length,
          dynamic: list.filter((c) => c.is_dynamic).length,
          stateful: list.filter((c) => c.stateful_hint).length,
          bound: list.filter((c) => (c.binding_count ?? 0) > 0).length,
          draft_bound: list.filter((c) => c.binding_status === 'DRAFT').length,
        });
      }
      setDetailCatalog((prev) =>
        prev ? list.find((item) => String(item.id) === String(prev.id)) || prev : null
      );
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '加载事件目录失败');
    } finally {
      setCatalogLoading(false);
    }
  }, [versionId, search, page, pageSize, quickFilter, toast]);

  const loadAllCatalogOptions = useCallback(async () => {
    try {
      const res = await eventApi.listContractEventCatalogs({ version_id: versionId });
      setAllCatalogOptions(res?.items || []);
    } catch {
      // 容错处理
    }
  }, [versionId]);

  useEffect(() => {
    if (initialArchProcesses === undefined) {
      void loadArchProcesses();
    }
  }, [initialArchProcesses, loadArchProcesses]);

  useEffect(() => {
    if (initialBindings === undefined) {
      void loadBindings();
    }
  }, [initialBindings, loadBindings]);

  useEffect(() => {
    if (initialCatalogs === undefined) {
      void loadCatalogs();
    }
  }, [initialCatalogs, loadCatalogs]);

  useEffect(() => {
    if (initialCatalogs === undefined) {
      void loadAllCatalogOptions();
    }
  }, [initialCatalogs, loadAllCatalogOptions]);

  // 深链携带 ?topic=xxx 时自动定位并打开详情抽屉
  useEffect(() => {
    if (!topicParam || activeView !== 'catalog') return;
    const pool = allCatalogOptions.length > 0 ? allCatalogOptions : catalogs;
    const matched = pool.find((c) => !c.is_dynamic && c.topic === topicParam);
    if (matched) {
      setDetailCatalog(matched);
    }
  }, [topicParam, activeView, allCatalogOptions, catalogs]);

  const draftBindingCount = useMemo(
    () => bindings.filter((b) => resolveBindingStatus(b) === 'DRAFT').length,
    [bindings]
  );

  const refreshAll = async () => {
    await Promise.all([loadCatalogs(), loadBindings(), loadAllCatalogOptions()]);
  };

  const handleDeleteCatalog = async (cat: ContractEventCatalog) => {
    const label = cat.is_dynamic ? cat.topic_pattern : cat.topic;
    const ok = await confirmDialog({
      title: `删除事件目录 · ${label}`,
      content: '删除后该事件将不再提供结构化解码定义，但不会自动删除已有的绑定规则。是否继续？',
      confirmText: '确认删除',
    });
    if (!ok) return;
    try {
      await eventApi.deleteContractEventCatalog(cat.id);
      toast.success('事件目录项已删除');
      if (detailCatalog && String(detailCatalog.id) === String(cat.id)) {
        setDetailCatalog(null);
      }
      await refreshAll();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '删除事件目录项失败');
    }
  };

  const handleSaveCatalogDescription = async (cat: ContractEventCatalog, description: string) => {
    try {
      const updated = await eventApi.updateContractEventCatalog(cat.id, { description });
      toast.success('事件说明已更新');
      setDetailCatalog((prev) =>
        prev && String(prev.id) === String(cat.id) ? { ...prev, ...updated, description } : prev
      );
      await loadCatalogs();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '更新事件说明失败');
      throw err;
    }
  };

  const handleToggleCatalogDecode = async (cat: ContractEventCatalog) => {
    try {
      const nextDecode = !cat.decode_enabled;
      await eventApi.updateContractEventCatalog(cat.id, { decode_enabled: nextDecode });
      toast.success(nextDecode ? '已恢复结构化解码' : '已暂停结构化解码，将回退为原始字节');
      setDetailCatalog((prev) =>
        prev && String(prev.id) === String(cat.id) ? { ...prev, decode_enabled: nextDecode } : prev
      );
      await loadCatalogs();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '更新解码状态失败');
    }
  };

  const handleDeleteBinding = async (binding: ContractEventBinding) => {
    const ok = await confirmDialog({
      title: `删除绑定规则 · ${binding.topic}`,
      content: `确定要删除绑定规则 ID:${binding.id} 吗？删除后相关事件将不再按该规则归因或注入。`,
      confirmText: '确认删除',
    });
    if (!ok) return;
    try {
      await eventApi.deleteContractEventBinding(binding.id);
      toast.success('绑定规则已删除');
      await refreshAll();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '删除绑定规则失败');
    }
  };

  const openCreateBinding = (preset?: Partial<ContractEventBinding>) => {
    setEditingBinding(null);
    setBindingStatusOverride(undefined);
    setBindingPreset(preset || null);
    setBindingModalOpen(true);
  };

  const openEditBinding = (binding: ContractEventBinding, statusOverride?: EventBindingStatus) => {
    setEditingBinding(binding);
    setBindingStatusOverride(statusOverride);
    setBindingPreset(null);
    setBindingModalOpen(true);
  };

  return (
    <div className="ec-page-shell" data-testid="event-contracts-workbench-page">
      <header className="ec-page-header">
        <div className="ec-page-header__meta">
          <h2 className="ec-page-header__title">
            <Zap size={17} />
            <span>事件契约</span>
          </h2>
          <p className="ec-page-header__desc">
            管理各版本 Pub/Sub 事件的结构定义、发布订阅关系与因果绑定规则。
          </p>
        </div>

        <div className="code-tab-pills" role="tablist" aria-label="事件契约视图切换">
          <button
            type="button"
            role="tab"
            data-testid="tab-event-catalog"
            aria-selected={activeView === 'catalog'}
            className={`code-pill-btn ${activeView === 'catalog' ? 'code-pill-btn--active' : ''}`}
            onClick={() => updateParams({ view: 'catalog', topic: null })}
          >
            <List size={14} />
            <span>事件目录</span>
            <span className="ec-tab-count">{catalogSummary.total}</span>
          </button>
          <button
            type="button"
            role="tab"
            data-testid="tab-event-bindings"
            aria-selected={activeView === 'bindings'}
            className={`code-pill-btn ${activeView === 'bindings' ? 'code-pill-btn--active' : ''}`}
            onClick={() => updateParams({ view: 'bindings', topic: null })}
          >
            <Link2 size={14} />
            <span>绑定规则</span>
            <span className="ec-tab-count">{bindings.length}</span>
            {draftBindingCount > 0 && (
              <span className="ec-tab-draft-badge">{`待审核 ${draftBindingCount}`}</span>
            )}
          </button>
          <button
            type="button"
            role="tab"
            data-testid="tab-event-candidates"
            aria-selected={activeView === 'candidates'}
            className={`code-pill-btn ${activeView === 'candidates' ? 'code-pill-btn--active' : ''}`}
            onClick={() => updateParams({ view: 'candidates', topic: null })}
          >
            <Radar size={14} />
            <span>观测候选</span>
          </button>
        </div>
      </header>

      {activeView === 'catalog' ? (
        <EventCatalogTab
          catalogs={catalogs}
          summary={catalogSummary}
          total={catalogTotal}
          page={page}
          pageSize={pageSize}
          loading={catalogLoading}
          versionId={versionId}
          search={search}
          quickFilter={quickFilter}
          onVersionChange={(vid) =>
            updateParams({ version_id: vid ? String(vid) : null, page: '1' })
          }
          onSearchChange={(val) => updateParams({ search: val || null, page: '1' })}
          onQuickFilterChange={(filter) =>
            updateParams({ filter: filter === 'all' ? null : filter, page: '1' })
          }
          onPageChange={setPage}
          onPageSizeChange={setPageSize}
          onOpenImport={() => setImportModalOpen(true)}
          onInspect={(cat) => setDetailCatalog(cat)}
          onConfigureBinding={(cat) => openCreateBinding(deriveBindingPresetFromCatalog(cat))}
          onViewBindingsForTopic={(topic) => updateParams({ view: 'bindings', search: topic, topic: null })}
          onDelete={(cat) => void handleDeleteCatalog(cat)}
        />
      ) : activeView === 'bindings' ? (
        <EventBindingsTab
          bindings={bindings}
          templates={templates}
          catalogs={allCatalogOptions.length > 0 ? allCatalogOptions : catalogs}
          archProcesses={archProcesses}
          loading={bindingsLoading}
          isAdmin={isAdmin}
          search={search}
          onSearchChange={(val) => updateParams({ search: val || null })}
          onCreateNew={openCreateBinding}
          onEdit={openEditBinding}
          onDelete={(b) => void handleDeleteBinding(b)}
        />
      ) : (
        <EventCandidatesTab
          versionId={versionId}
          onDraftsCreated={() => loadBindings()}
          onViewBindingsForTopic={(topic) =>
            updateParams({ view: 'bindings', search: topic, topic: null })
          }
          onGoToBindingsReview={() => updateParams({ view: 'bindings', topic: null })}
        />
      )}

      <EventCatalogDetailDrawer
        open={Boolean(detailCatalog)}
        catalog={detailCatalog}
        allCatalogs={allCatalogOptions.length > 0 ? allCatalogOptions : catalogs}
        bindings={bindings}
        archProcesses={archProcesses}
        onClose={() => {
          setDetailCatalog(null);
          if (topicParam) updateParams({ topic: null });
        }}
        onSaveDescription={handleSaveCatalogDescription}
        onToggleDecode={handleToggleCatalogDecode}
        onDelete={(cat) => void handleDeleteCatalog(cat)}
        onCreateBinding={(cat) => openCreateBinding(deriveBindingPresetFromCatalog(cat))}
        onEditBinding={(b) => openEditBinding(b)}
      />

      <EventBindingFormModal
        open={bindingModalOpen}
        editing={editingBinding}
        preset={bindingPreset}
        statusOverride={bindingStatusOverride}
        defaultVersionId={versionId}
        catalogOptions={allCatalogOptions.length > 0 ? allCatalogOptions : catalogs}
        archProcesses={archProcesses}
        onClose={() => setBindingModalOpen(false)}
        onSaved={refreshAll}
      />

      <EventCatalogImportModal
        open={importModalOpen}
        onClose={() => setImportModalOpen(false)}
        onImported={() => void refreshAll()}
        defaultVersionId={versionId}
      />
    </div>
  );
};

export default EventContractsWorkbenchPage;

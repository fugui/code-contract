import React, { useCallback, useEffect, useRef, useState } from 'react';
import { Modal, useConfirm } from '@code/common';
import { ContractVersionSelect } from '../../components/ContractVersionSelect';
import { EventCatalogImportModal } from '../../components/EventCatalogImportModal/EventCatalogImportModal';
import * as eventApi from '../../api/contract_event';
import type {
  ArchProcess,
  ContractEventBinding,
  ContractEventCatalog,
  EventBindingStatus,
} from '../../types';
import { useToast } from '../../utils/toast';

export interface ContractEventBindingsPaneProps {
  archProcesses: ArchProcess[];
  isAdmin: boolean;
}

const DEFAULT_FORM = {
  version_id: undefined as number | undefined,
  topic: 'MSC_PARA_EVENT',
  correlation_field: 'actionId',
  correlation_offset: '8' as string,
  payload_schema: 'SCActionResultAvailableMsg',
  dependency_group: '',
  controller_role: '',
  controller_service_name: '',
  publisher_arg: '',
  publisher_process_id: '' as string,
  subscriber_process_id: '' as string,
  entry_service_name: '',
  entry_operation: '',
  status: 'ENABLED' as EventBindingStatus,
  stateful: true,
  inject_enabled: false,
  catalog_id: null as number | null,
  description: '',
};

export const ContractEventBindingsPane: React.FC<ContractEventBindingsPaneProps> = ({
  archProcesses,
  isAdmin,
}) => {
  const toast = useToast();
  const confirmBinding = useConfirm();
  const [activeTab, setActiveTab] = useState<'bindings' | 'catalog'>('bindings');

  const [bindings, setBindings] = useState<ContractEventBinding[]>([]);
  const [templates, setTemplates] = useState<ContractEventBinding[]>([]);
  const [loading, setLoading] = useState(false);
  const [modalOpen, setModalOpen] = useState(false);
  const [editing, setEditing] = useState<ContractEventBinding | null>(null);
  const [saving, setSaving] = useState(false);
  const [form, setForm] = useState(DEFAULT_FORM);

  // Event Catalog state (ADR-46 M46-B)
  const [catalogVersionId, setCatalogVersionId] = useState<number | undefined>(undefined);
  const [catalogs, setCatalogs] = useState<ContractEventCatalog[]>([]);
  const [catalogLoading, setCatalogLoading] = useState(false);
  const [catalogSearch, setCatalogSearch] = useState('');
  const [importModalOpen, setImportModalOpen] = useState(false);

  const [candidates, setCandidates] = useState<eventApi.BindingCandidates>();
  const [resolving, setResolving] = useState(false);
  const requestId = useRef(0);
  useEffect(() => {
    requestId.current++;
    setCandidates(undefined);
    setResolving(false);
  }, [modalOpen, editing?.id, form.entry_operation, form.version_id]);

  const resolveCandidates = async () => {
    const id = ++requestId.current;
    setResolving(true);
    try {
      const result = await eventApi.getBindingCandidates(form.entry_operation.trim(), form.version_id);
      if (id === requestId.current) setCandidates(result);
    } catch (err) {
      if (id === requestId.current) toast.error(err instanceof Error ? err.message : '查询候选失败');
    } finally {
      if (id === requestId.current) setResolving(false);
    }
  };

  const loadBindings = useCallback(async () => {
    setLoading(true);
    try {
      const res = await eventApi.listContractEventBindings();
      setBindings(res.items || []);
      setTemplates(res.default_templates || []);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '加载契约事件绑定失败');
    } finally {
      setLoading(false);
    }
  }, [toast]);

  const loadCatalogs = useCallback(async () => {
    setCatalogLoading(true);
    try {
      const res = await eventApi.listContractEventCatalogs({
        version_id: catalogVersionId,
        search: catalogSearch.trim() || undefined,
      });
      setCatalogs(res.items || []);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '加载事件目录失败');
    } finally {
      setCatalogLoading(false);
    }
  }, [catalogVersionId, catalogSearch, toast]);

  useEffect(() => {
    void loadBindings();
  }, [loadBindings]);

  useEffect(() => {
    if (activeTab === 'catalog') {
      void loadCatalogs();
    }
  }, [activeTab, loadCatalogs]);

  const procNameById = (id?: number | null) => {
    if (!id) return '-';
    const found = archProcesses.find((p) => String(p.id) === String(id));
    return found ? `${found.name} (ID:${id})` : `ID:${id}`;
  };

  const resolveBindingStatus = (b: ContractEventBinding): EventBindingStatus => {
    if (b.status === 'DRAFT' || b.status === 'ENABLED' || b.status === 'DISABLED') {
      return b.status;
    }
    return b.enabled ? 'ENABLED' : 'DISABLED';
  };

  const openCreateModal = (preset?: Partial<ContractEventBinding>) => {
    setEditing(null);
    const presetStatus: EventBindingStatus =
      preset?.status || (preset?.enabled === false ? 'DISABLED' : 'ENABLED');
    setForm({
      version_id: preset?.version_id || undefined,
      topic: preset?.topic || 'MSC_PARA_EVENT',
      correlation_field: preset?.correlation_field ?? 'actionId',
      correlation_offset:
        preset?.correlation_offset === null || preset?.correlation_offset === undefined
          ? preset?.payload_schema === 'SCActionResultAvailableMsg' || !preset
            ? '8'
            : ''
          : String(preset.correlation_offset),
      payload_schema: preset?.payload_schema || 'SCActionResultAvailableMsg',
      dependency_group: preset?.dependency_group || '',
      controller_role: preset?.controller_role || '',
      controller_service_name: preset?.controller_service_name || '',
      publisher_arg: preset?.publisher_arg || '',
      publisher_process_id: preset?.publisher_process_id ? String(preset.publisher_process_id) : '',
      subscriber_process_id: preset?.subscriber_process_id ? String(preset.subscriber_process_id) : '',
      entry_service_name: preset?.entry_service_name || '',
      entry_operation: preset?.entry_operation || '',
      status: presetStatus,
      stateful: preset?.stateful ?? true,
      inject_enabled: Boolean(preset?.inject_enabled),
      catalog_id: preset?.catalog_id ?? null,
      description: preset?.description || '',
    });
    setModalOpen(true);
  };

  const openEditModal = (b: ContractEventBinding) => {
    setEditing(b);
    setForm({
      version_id: b.version_id || undefined,
      topic: b.topic,
      correlation_field: b.correlation_field || '',
      correlation_offset:
        b.correlation_offset === null || b.correlation_offset === undefined
          ? ''
          : String(b.correlation_offset),
      payload_schema: b.payload_schema || 'RAW_BYTES',
      dependency_group: b.dependency_group || '',
      controller_role: b.controller_role || '',
      controller_service_name: b.controller_service_name || '',
      publisher_arg: b.publisher_arg || '',
      publisher_process_id: b.publisher_process_id ? String(b.publisher_process_id) : '',
      subscriber_process_id: b.subscriber_process_id ? String(b.subscriber_process_id) : '',
      entry_service_name: b.entry_service_name || '',
      entry_operation: b.entry_operation || '',
      status: resolveBindingStatus(b),
      stateful: Boolean(b.stateful),
      inject_enabled: Boolean(b.inject_enabled),
      catalog_id: b.catalog_id ?? null,
      description: b.description || '',
    });
    setModalOpen(true);
  };

  const handleSave = async () => {
    setSaving(true);
    try {
      const offsetStr = form.correlation_offset.trim();
      const parsedOffset = offsetStr === '' ? null : Number(offsetStr);
      if (parsedOffset !== null && (!Number.isInteger(parsedOffset) || parsedOffset < 0)) {
        toast.error('字节偏移必须为非负整数或留空（区分偏移 0 与未设置）');
        setSaving(false);
        return;
      }
      const effectiveEnabled = form.status === 'ENABLED';
      const effectiveInject = effectiveEnabled && form.stateful ? form.inject_enabled : false;
      const payload: eventApi.ContractEventBindingUpsertReq = {
        version_id: form.version_id,
        topic: form.topic.trim(),
        correlation_field: form.correlation_field.trim(),
        correlation_offset: parsedOffset,
        payload_schema: form.payload_schema.trim(),
        dependency_group: form.dependency_group.trim(),
        controller_role: form.controller_role.trim(),
        controller_service_name: form.controller_service_name.trim(),
        publisher_arg: form.publisher_arg.trim(),
        publisher_process_id: form.publisher_process_id ? Number(form.publisher_process_id) : null,
        subscriber_process_id: form.subscriber_process_id ? Number(form.subscriber_process_id) : null,
        entry_service_name: form.entry_service_name.trim(),
        entry_operation: form.entry_operation.trim(),
        status: form.status,
        stateful: form.stateful,
        enabled: effectiveEnabled,
        inject_enabled: effectiveInject,
        catalog_id: form.catalog_id,
        description: form.description.trim(),
      };
      if (payload.enabled) {
        const { items } = await eventApi.bindingImpact(payload.version_id, payload.subscriber_process_id);
        const affected = items.map(
          (env) => `${env.name} · ${env.csg_endpoint}（${env.mode === 'MANUAL_CI' ? '手工和 CI' : '仅手工'}）`
        );
        if (
          !(await confirmBinding({
            title: `保存事件绑定 · ${payload.topic}`,
            content: affected.length
              ? `匹配此绑定的用例可能在以下独立重放环境注入事件。\n${affected.join('\n')}`
              : '当前没有启用注入的相关重放环境。',
            confirmText: '保存绑定',
          }))
        ) {
          return;
        }
      }
      if (editing) {
        await eventApi.updateContractEventBinding(editing.id, payload);
        toast.success('契约事件绑定已更新');
      } else {
        await eventApi.createContractEventBinding(payload);
        toast.success('契约事件绑定已创建');
      }
      setModalOpen(false);
      await loadBindings();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '保存契约事件绑定失败');
    } finally {
      setSaving(false);
    }
  };

  const handleDelete = async (id: string | number) => {
    try {
      await eventApi.deleteContractEventBinding(id);
      toast.success('契约事件绑定已删除');
      await loadBindings();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '删除契约事件绑定失败');
    }
  };

  const handleToggleCatalogDecode = async (cat: ContractEventCatalog) => {
    try {
      await eventApi.updateContractEventCatalog(cat.id, { decode_enabled: !cat.decode_enabled });
      toast.success(`${cat.topic || cat.topic_pattern} 解码开关已更新`);
      await loadCatalogs();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '更新事件目录解码开关失败');
    }
  };

  const handleDeleteCatalog = async (cat: ContractEventCatalog) => {
    try {
      await eventApi.deleteContractEventCatalog(cat.id);
      toast.success('事件目录条目已删除');
      await loadCatalogs();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '删除事件目录条目失败');
    }
  };

  const renderStatusBadge = (st: EventBindingStatus) => {
    if (st === 'ENABLED') return <span className="code-badge code-badge--success">ENABLED</span>;
    if (st === 'DRAFT') return <span className="code-badge code-badge--warning">DRAFT 草稿</span>;
    return <span className="code-badge code-badge--secondary">DISABLED</span>;
  };

  return (
    <div
      style={{ padding: '16px', display: 'flex', flexDirection: 'column', gap: '12px' }}
      data-testid="contract-event-bindings-pane"
    >
      <div className="code-scope-tabs" role="tablist">
        <button
          type="button"
          role="tab"
          aria-selected={activeTab === 'bindings'}
          className={`code-scope-tab ${activeTab === 'bindings' ? 'code-scope-tab--active' : ''}`}
          data-testid="tab-event-bindings"
          onClick={() => setActiveTab('bindings')}
        >
          契约事件绑定（四态解耦）
        </button>
        <button
          type="button"
          role="tab"
          aria-selected={activeTab === 'catalog'}
          className={`code-scope-tab ${activeTab === 'catalog' ? 'code-scope-tab--active' : ''}`}
          data-testid="tab-event-catalog"
          onClick={() => setActiveTab('catalog')}
        >
          事件目录与 JSON 批量导入 (ADR-46)
        </button>
      </div>

      {activeTab === 'bindings' ? (
        <>
          <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', flexWrap: 'wrap', gap: '8px' }}>
            <div>
              <h3 style={{ margin: 0, fontSize: '15px' }}>Pub/Sub 契约事件归因与因果绑定 (ADR-42 / ADR-46)</h3>
              <p className="code-text-xs code-color-muted" style={{ margin: '4px 0 0' }}>
                四态解耦：目录解码 / 绑定态 (DRAFT 不参与生效计算且不遮蔽全局) / 重放注入白名单 (仅独立重放环境，B 类 stateful=false 禁开启) / 有状态关联偏移。
              </p>
            </div>
            <div style={{ display: 'flex', gap: '8px', flexWrap: 'wrap' }}>
              {(templates.length > 0
                ? templates
                : [
                    {
                      id: 'tpl-msc',
                      topic: 'MSC_PARA_EVENT',
                      correlation_field: 'actionId',
                      correlation_offset: 8,
                      payload_schema: 'SCActionResultAvailableMsg',
                      entry_operation: '',
                      status: 'ENABLED' as EventBindingStatus,
                      stateful: true,
                      enabled: true,
                      inject_enabled: true,
                    },
                    {
                      id: 'tpl-esc',
                      topic: 'ESC_PARA_EVENT',
                      correlation_field: 'actionId',
                      correlation_offset: 8,
                      payload_schema: 'SCActionResultAvailableMsg',
                      entry_operation: '',
                      status: 'ENABLED' as EventBindingStatus,
                      stateful: true,
                      enabled: true,
                      inject_enabled: true,
                    },
                  ]
              ).map((tpl) => (
                <button
                  key={tpl.topic}
                  type="button"
                  className="code-btn code-btn--secondary code-btn--sm"
                  onClick={() => openCreateModal(tpl)}
                >
                  {`+ 一键套用 ${tpl.topic}`}
                </button>
              ))}
              <button
                type="button"
                className="code-btn code-btn--primary code-btn--sm"
                data-testid="btn-new-contract-event-binding"
                onClick={() => openCreateModal()}
              >
                + 新建契约事件绑定
              </button>
            </div>
          </div>

          {loading ? (
            <div className="code-empty-pane">正在加载契约事件绑定...</div>
          ) : bindings.length === 0 ? (
            <div className="code-empty-pane">
              尚未配置契约事件绑定。可使用上方 <code>MSC_PARA_EVENT</code> / <code>ESC_PARA_EVENT</code> 预设模板快速创建，或在录制抽屉从观测候选生成 <code>DRAFT</code> 草稿。
            </div>
          ) : (
            <div className="code-table-wrapper">
              <table className="code-table code-table--compact">
                <thead>
                  <tr>
                    <th>Topic</th>
                    <th>Schema / 关联键 (偏移)</th>
                    <th>发布进程 → 订阅进程</th>
                    <th>入口服务 / 接口</th>
                    <th>四态门禁</th>
                    <th>操作</th>
                  </tr>
                </thead>
                <tbody>
                  {bindings.map((b) => {
                    const st = resolveBindingStatus(b);
                    const offsetText =
                      b.correlation_offset === null || b.correlation_offset === undefined
                        ? '未设置'
                        : `${b.correlation_offset}B`;
                    return (
                      <tr key={String(b.id)}>
                        <td className="code-font-mono">
                          {b.topic}
                          <div className="code-text-xs code-color-muted">
                            {`ID:${b.id} · ${b.version_id ? `版本 ID:${b.version_id}` : '全局'}`}
                            {b.controller_role && ` · ${b.controller_role}`}
                            {b.dependency_group && ` · 组 ${b.dependency_group}`}
                          </div>
                        </td>
                        <td className="code-font-mono">
                          {`${b.payload_schema}${b.correlation_field ? ` · ${b.correlation_field}@${offsetText}` : ''}`}
                          {b.locked_catalog_sha256 && (
                            <div className="code-text-xs code-color-muted" title={b.locked_catalog_sha256}>
                              {`🔒 锁定目录 ${b.locked_catalog_sha256.slice(0, 8)}`}
                            </div>
                          )}
                        </td>
                        <td>
                          {`${procNameById(b.publisher_process_id)} → ${procNameById(b.subscriber_process_id)}`}
                        </td>
                        <td className="code-font-mono">
                          {`${b.entry_service_name ? `${b.entry_service_name}.` : ''}${b.entry_operation || '-'}`}
                        </td>
                        <td>
                          <div style={{ display: 'flex', gap: '4px', flexWrap: 'wrap' }}>
                            {renderStatusBadge(st)}
                            <span className={`code-badge ${b.stateful ? 'code-badge--warning' : 'code-badge--neutral'}`}>
                              {b.stateful ? 'Stateful (A 类)' : 'Stateless (B 类)'}
                            </span>
                            {b.inject_enabled && (
                              <span className="code-badge code-badge--info">允许重放注入</span>
                            )}
                          </div>
                        </td>
                        <td>
                          <div style={{ display: 'flex', gap: '6px' }}>
                            <button
                              type="button"
                              className="code-btn code-btn--secondary code-btn--xs"
                              onClick={() => openEditModal(b)}
                            >
                              编辑
                            </button>
                            {(isAdmin || b.publisher_process_id || b.subscriber_process_id) && (
                              <button
                                type="button"
                                className="code-btn code-btn--danger code-btn--xs"
                                onClick={() => void handleDelete(b.id)}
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
        </>
      ) : (
        <div style={{ display: 'flex', flexDirection: 'column', gap: '12px' }} data-testid="contract-event-catalog-pane">
          <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', flexWrap: 'wrap', gap: '8px' }}>
            <div>
              <h3 style={{ margin: 0, fontSize: '15px' }}>事件契约目录 (contract_event_catalogs)</h3>
              <p className="code-text-xs code-color-muted" style={{ margin: '4px 0 0' }}>
                管理 PROTOBUF / C_STRUCT / RAW_BYTES 载荷解码定义与动态 topic 模板；批量导入仅控制解码与提示位，严禁自动开启重放注入。
              </p>
            </div>
            <div style={{ display: 'flex', gap: '8px', alignItems: 'center', flexWrap: 'wrap' }}>
              <div style={{ minWidth: '180px' }}>
                <ContractVersionSelect
                  label="产品版本"
                  placeholder="默认版本"
                  value={catalogVersionId}
                  onChange={setCatalogVersionId}
                />
              </div>
              <input
                type="text"
                className="code-input code-input--sm"
                placeholder="搜索 Topic / 模板 / 类型..."
                value={catalogSearch}
                onChange={(e) => setCatalogSearch(e.target.value)}
              />
              <button
                type="button"
                className="code-btn code-btn--primary code-btn--sm"
                data-testid="btn-open-catalog-import"
                onClick={() => setImportModalOpen(true)}
              >
                + 批量导入 JSON 清单
              </button>
            </div>
          </div>

          {catalogLoading ? (
            <div className="code-empty-pane">正在加载事件目录...</div>
          ) : catalogs.length === 0 ? (
            <div className="code-empty-pane">
              当前产品版本尚无事件目录项。点击右上角「批量导入 JSON 清单」导入 <code>EventCatalogManifest v1.0</code>。
            </div>
          ) : (
            <div className="code-table-wrapper">
              <table className="code-table code-table--compact">
                <thead>
                  <tr>
                    <th>Topic / 动态模板</th>
                    <th>载荷格式与类型</th>
                    <th>提示位</th>
                    <th>目录指纹</th>
                    <th>解码开关</th>
                    <th>操作</th>
                  </tr>
                </thead>
                <tbody>
                  {catalogs.map((cat) => (
                    <tr key={String(cat.id)}>
                      <td className="code-font-mono">
                        {cat.is_dynamic ? (
                          <span>
                            <span className="code-badge code-badge--info">动态模板</span>{' '}
                            {cat.topic_pattern}
                          </span>
                        ) : (
                          cat.topic
                        )}
                        <div className="code-text-xs code-color-muted">{`ID:${cat.id}`}</div>
                      </td>
                      <td className="code-font-mono">
                        <div>{cat.payload_format}</div>
                        {cat.payload_type && (
                          <div className="code-text-xs code-color-muted">
                            {cat.payload_type}
                            {cat.proto_file ? ` · ${cat.proto_file}` : ''}
                            {cat.struct_size ? ` (${cat.struct_size}B)` : ''}
                          </div>
                        )}
                      </td>
                      <td className="code-text-xs">
                        {cat.stateful_hint ? (
                          <span className="code-badge code-badge--warning">
                            {`A 类提示${cat.correlation_field_hint ? ` · ${cat.correlation_field_hint}` : ''}`}
                          </span>
                        ) : (
                          <span className="code-badge code-badge--neutral">普通/B 类提示</span>
                        )}
                      </td>
                      <td className="code-font-mono code-text-xs" title={cat.catalog_sha256}>
                        {cat.catalog_sha256?.slice(0, 12)}
                      </td>
                      <td>
                        <button
                          type="button"
                          className={`code-btn code-btn--xs ${cat.decode_enabled ? 'code-btn--primary' : 'code-btn--secondary'}`}
                          onClick={() => void handleToggleCatalogDecode(cat)}
                        >
                          {cat.decode_enabled ? '解码已启用' : '解码已停用'}
                        </button>
                      </td>
                      <td>
                        <button
                          type="button"
                          className="code-btn code-btn--danger code-btn--xs"
                          onClick={() => void handleDeleteCatalog(cat)}
                        >
                          删除
                        </button>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </div>
      )}

      <Modal
        open={modalOpen}
        onClose={() => setModalOpen(false)}
        title={editing ? `编辑契约事件绑定 · ID:${editing.id}` : '新建契约事件绑定'}
        width="md"
        footer={
          <div className="code-modal-footer">
            <button type="button" className="code-btn code-btn--secondary" onClick={() => setModalOpen(false)} disabled={saving}>
              取消
            </button>
            <button type="button" className="code-btn code-btn--primary" onClick={() => void handleSave()} disabled={saving}>
              {saving ? '保存中...' : '保存绑定'}
            </button>
          </div>
        }
      >
        <div className="code-form">
          <ContractVersionSelect
            label="生效范围"
            placeholder="全局"
            value={form.version_id}
            disabled={Boolean(editing)}
            activeOnly
            onChange={(value) => setForm((prev) => ({ ...prev, version_id: value }))}
          />
          <div className="code-form-item">
            <label className="code-form-label">Topic 名称:</label>
            <input
              type="text"
              className="code-input"
              value={form.topic}
              onChange={(e) => setForm((f) => ({ ...f, topic: e.target.value }))}
              placeholder="MSC_PARA_EVENT 或 ESC_PARA_EVENT"
            />
          </div>
          <div style={{ display: 'grid', gridTemplateColumns: '2fr 1fr 1fr', gap: '8px' }}>
            <div className="code-form-item">
              <label className="code-form-label">载荷 Schema:</label>
              <input
                type="text"
                className="code-input"
                value={form.payload_schema}
                onChange={(e) => setForm((f) => ({ ...f, payload_schema: e.target.value }))}
              />
            </div>
            <div className="code-form-item">
              <label className="code-form-label">关联字段:</label>
              <input
                type="text"
                className="code-input"
                value={form.correlation_field}
                onChange={(e) => setForm((f) => ({ ...f, correlation_field: e.target.value }))}
              />
            </div>
            <div className="code-form-item">
              <label className="code-form-label">字节偏移 (B，留空=未设置):</label>
              <input
                type="number"
                className="code-input"
                placeholder="留空未设置"
                value={form.correlation_offset}
                onChange={(e) => setForm((f) => ({ ...f, correlation_offset: e.target.value }))}
              />
            </div>
          </div>
          <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: '8px' }}>
            <div className="code-form-item">
              <label className="code-form-label">发布方标准进程:</label>
              <select
                className="code-select"
                value={form.publisher_process_id}
                onChange={(e) => setForm((f) => ({ ...f, publisher_process_id: e.target.value }))}
              >
                <option value="">（可选 / 全局）</option>
                {archProcesses.map((p) => (
                  <option key={String(p.id)} value={String(p.id)}>
                    {`${p.name} (ID:${p.id})`}
                  </option>
                ))}
              </select>
            </div>
            <div className="code-form-item">
              <label className="code-form-label">发布者角色参数（同进程多 PID 时必填）</label>
              <input
                className="code-input"
                value={form.publisher_arg}
                placeholder="完整匹配一项非敏感启动参数，如 --role=measure"
                maxLength={160}
                onChange={(e) => setForm((f) => ({ ...f, publisher_arg: e.target.value }))}
              />
            </div>
            <div className="code-form-item">
              <label className="code-form-label">订阅方标准进程:</label>
              <select
                className="code-select"
                value={form.subscriber_process_id}
                onChange={(e) => setForm((f) => ({ ...f, subscriber_process_id: e.target.value }))}
              >
                <option value="">（可选 / 全局）</option>
                {archProcesses.map((p) => (
                  <option key={String(p.id)} value={String(p.id)}>
                    {`${p.name} (ID:${p.id})`}
                  </option>
                ))}
              </select>
            </div>
          </div>
          <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: '8px' }}>
            <div className="code-form-item">
              <label className="code-form-label">入口服务 (可选):</label>
              <input
                type="text"
                className="code-input"
                value={form.entry_service_name}
                onChange={(e) => setForm((f) => ({ ...f, entry_service_name: e.target.value }))}
              />
            </div>
            <div className="code-form-item">
              <label className="code-form-label">入口方法 (Stateful 守卫匹配):</label>
              <input
                type="text"
                className="code-input"
                maxLength={512}
                placeholder="支持逗号分隔多个入口方法，如 WALGetResultPeriodicScanA,WALGetResultZigzagScanA"
                value={form.entry_operation}
                onChange={(e) => setForm((f) => ({ ...f, entry_operation: e.target.value }))}
              />
            </div>
          </div>
          <div className="code-form-item">
            <button
              type="button"
              className="btn btn-secondary"
              onClick={() => void resolveCandidates()}
              disabled={resolving || !form.entry_operation.trim()}
            >
              {resolving ? '查询中…' : '按入口查找订阅方'}
            </button>
            {candidates && (
              <div role="status">
                {!editing && !form.version_id && <p>选用候选时将限定为对应版本。需要全局生效时可再切换范围。</p>}
                <p>
                  {`版本 ID:${candidates.version_id} · `}
                  {!candidates.candidates.length
                    ? '未找到已认领的实现，请核实版本、入口和模块归属。'
                    : candidates.needs_manual_confirm
                    ? '请人工核实具体实现。'
                    : '请确认入口服务和订阅进程。'}
                </p>
                {candidates.candidates.map((c) => (
                  <button
                    type="button"
                    className="btn btn-secondary"
                    key={c.module_service_id + '-' + c.arch_process_id}
                    onClick={() =>
                      setForm((prev) => ({
                        ...prev,
                        entry_service_name: c.service_name,
                        subscriber_process_id: String(c.arch_process_id),
                        version_id: editing ? prev.version_id : candidates.version_id,
                      }))
                    }
                  >
                    {c.contract_name || c.proto_service_name} · {c.service_name} → {procNameById(c.arch_process_id)}
                    {c.provide_mode === 'MULTI_IMPL' && '（多实现）'}
                  </button>
                ))}
              </div>
            )}
          </div>
          <div className="code-form-item">
            <label className="code-form-label">
              依赖组
              <input
                className="code-input"
                value={form.dependency_group}
                placeholder="留空时独立核验，只有可互替的来源才填同组"
                onChange={(e) => setForm((f) => ({ ...f, dependency_group: e.target.value }))}
              />
            </label>
            <label className="code-form-label">
              控制器角色
              <input
                className="code-input"
                value={form.controller_role}
                placeholder="按部署配置确认，如 MSC"
                onChange={(e) => setForm((f) => ({ ...f, controller_role: e.target.value }))}
              />
            </label>
            <label className="code-form-label">
              控制器服务名
              <input
                className="code-input"
                value={form.controller_service_name}
                placeholder="排队和查询请求中的完整 RPC 服务名"
                onChange={(e) => setForm((f) => ({ ...f, controller_service_name: e.target.value }))}
              />
            </label>
          </div>
          <div style={{ display: 'flex', gap: '16px', alignItems: 'center', flexWrap: 'wrap' }}>
            <label style={{ display: 'flex', alignItems: 'center', gap: '6px' }}>
              <span>绑定态:</span>
              <select
                className="code-select code-select--sm"
                value={form.status}
                onChange={(e) => {
                  const next = e.target.value as EventBindingStatus;
                  setForm((f) => ({
                    ...f,
                    status: next,
                    inject_enabled: next === 'ENABLED' ? f.inject_enabled : false,
                  }));
                }}
              >
                <option value="DRAFT">DRAFT（未审核草稿）</option>
                <option value="ENABLED">ENABLED（已审核启用）</option>
                <option value="DISABLED">DISABLED（显式停用）</option>
              </select>
            </label>
            <label style={{ display: 'flex', alignItems: 'center', gap: '6px' }}>
              <input
                type="checkbox"
                checked={form.stateful}
                onChange={(e) => {
                  const checked = e.target.checked;
                  setForm((f) => ({
                    ...f,
                    stateful: checked,
                    inject_enabled: checked ? f.inject_enabled : false,
                  }));
                }}
              />
              <span>Stateful（A 类有状态因果闭环）</span>
            </label>
            <label
              style={{ display: 'flex', alignItems: 'center', gap: '6px' }}
              title={!form.stateful ? 'B 类无前置通知型事件 (stateful=false) 禁止开启重放注入，须待 M46-C2' : undefined}
            >
              <input
                type="checkbox"
                checked={form.inject_enabled}
                disabled={form.status !== 'ENABLED' || !form.stateful}
                onChange={(e) => setForm((f) => ({ ...f, inject_enabled: e.target.checked }))}
              />
              <span>允许重放注入（仅独立重放环境）</span>
            </label>
          </div>
          <div className="code-form-item">
            <label className="code-form-label">说明:</label>
            <input
              type="text"
              className="code-input"
              value={form.description}
              onChange={(e) => setForm((f) => ({ ...f, description: e.target.value }))}
            />
          </div>
        </div>
      </Modal>

      <EventCatalogImportModal
        open={importModalOpen}
        onClose={() => setImportModalOpen(false)}
        onImported={() => void loadCatalogs()}
        defaultVersionId={catalogVersionId}
      />
    </div>
  );
};

export default ContractEventBindingsPane;

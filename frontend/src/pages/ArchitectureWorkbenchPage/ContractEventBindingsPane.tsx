import React, { useCallback, useEffect, useRef, useState } from 'react';
import { Modal, useConfirm } from '@code/common';
import { ContractVersionSelect } from '../../components/ContractVersionSelect';
import * as eventApi from '../../api/contract_event';
import type { ArchProcess, ContractEventBinding } from '../../types';
import { useToast } from '../../utils/toast';

export interface ContractEventBindingsPaneProps {
  archProcesses: ArchProcess[];
  isAdmin: boolean;
}

const DEFAULT_FORM = {
  version_id: undefined as number | undefined,
  topic: 'MSC_PARA_EVENT',
  correlation_field: 'actionId',
  correlation_offset: 8,
  payload_schema: 'SCActionResultAvailableMsg',
  dependency_group: '',
  controller_role: '',
  controller_service_name: '',
  publisher_arg: '',
  publisher_process_id: '' as string,
  subscriber_process_id: '' as string,
  entry_service_name: '',
  entry_operation: '',
  stateful: true,
  enabled: true,
  description: '',
};

export const ContractEventBindingsPane: React.FC<ContractEventBindingsPaneProps> = ({
  archProcesses,
  isAdmin,
}) => {
  const toast = useToast();
  const confirmBinding = useConfirm();
  const [bindings, setBindings] = useState<ContractEventBinding[]>([]);
  const [templates, setTemplates] = useState<ContractEventBinding[]>([]);
  const [loading, setLoading] = useState(false);
  const [modalOpen, setModalOpen] = useState(false);
  const [editing, setEditing] = useState<ContractEventBinding | null>(null);
  const [saving, setSaving] = useState(false);
  const [form, setForm] = useState(DEFAULT_FORM);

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

  useEffect(() => {
    void loadBindings();
  }, [loadBindings]);

  const procNameById = (id?: number | null) => {
    if (!id) return '-';
    const found = archProcesses.find((p) => String(p.id) === String(id));
    return found ? `${found.name} (#${id})` : `#${id}`;
  };

  const openCreateModal = (preset?: Partial<ContractEventBinding>) => {
    setEditing(null);
    setForm({
      version_id: preset?.version_id || undefined,
      topic: preset?.topic || 'MSC_PARA_EVENT',
      correlation_field: preset?.correlation_field || 'actionId',
      correlation_offset: preset?.correlation_offset ?? 8,
      payload_schema: preset?.payload_schema || 'SCActionResultAvailableMsg',
      dependency_group: preset?.dependency_group || '',
      controller_role: preset?.controller_role || '',
      controller_service_name: preset?.controller_service_name || '',
      publisher_arg: preset?.publisher_arg || '',
      publisher_process_id: preset?.publisher_process_id ? String(preset.publisher_process_id) : '',
      subscriber_process_id: preset?.subscriber_process_id ? String(preset.subscriber_process_id) : '',
      entry_service_name: preset?.entry_service_name || '',
      entry_operation: preset?.entry_operation || '',
      stateful: preset?.stateful ?? true,
      enabled: preset?.enabled ?? true,
      description: preset?.description || '',
    });
    setModalOpen(true);
  };

  const openEditModal = (b: ContractEventBinding) => {
    setEditing(b);
    setForm({
      version_id: b.version_id || undefined,
      topic: b.topic,
      correlation_field: b.correlation_field || 'actionId',
      correlation_offset: b.correlation_offset ?? 8,
      payload_schema: b.payload_schema || 'SCActionResultAvailableMsg',
      dependency_group: b.dependency_group || '',
      controller_role: b.controller_role || '',
      controller_service_name: b.controller_service_name || '',
      publisher_arg: b.publisher_arg || '',
      publisher_process_id: b.publisher_process_id ? String(b.publisher_process_id) : '',
      subscriber_process_id: b.subscriber_process_id ? String(b.subscriber_process_id) : '',
      entry_service_name: b.entry_service_name || '',
      entry_operation: b.entry_operation || '',
      stateful: Boolean(b.stateful),
      enabled: Boolean(b.enabled),
      description: b.description || '',
    });
    setModalOpen(true);
  };

  const handleSave = async () => {
    setSaving(true);
    try {
      const payload = {
        version_id: form.version_id,
        topic: form.topic.trim(),
        correlation_field: form.correlation_field.trim() || 'actionId',
        correlation_offset: Number(form.correlation_offset),
        payload_schema: form.payload_schema.trim(),
        dependency_group: form.dependency_group.trim(),
        controller_role: form.controller_role.trim(),
        controller_service_name: form.controller_service_name.trim(),
        publisher_arg: form.publisher_arg.trim(),
        publisher_process_id: form.publisher_process_id ? Number(form.publisher_process_id) : null,
        subscriber_process_id: form.subscriber_process_id ? Number(form.subscriber_process_id) : null,
        entry_service_name: form.entry_service_name.trim(),
        entry_operation: form.entry_operation.trim(),
        stateful: form.stateful,
        enabled: form.enabled,
        description: form.description.trim(),
      };
      if (payload.enabled) {
        const { items } = await eventApi.bindingImpact(payload.version_id, payload.subscriber_process_id);
        const affected = items.map(env => `${env.name} · ${env.csg_endpoint}（${env.mode === 'MANUAL_CI' ? '手工和 CI' : '仅手工'}）`);
        if (!await confirmBinding({
          title: `保存事件绑定 · ${payload.topic}`,
          content: affected.length ? `匹配此绑定的用例可能在以下环境注入事件。
${affected.join('\n')}` : '当前没有启用注入的相关共享环境。',
          confirmText: '保存绑定',
        })) return;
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

  return (
    <div style={{ padding: '16px', display: 'flex', flexDirection: 'column', gap: '12px' }} data-testid="contract-event-bindings-pane">
      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', flexWrap: 'wrap', gap: '8px' }}>
        <div>
          <h3 style={{ margin: 0, fontSize: '15px' }}>Pub/Sub 契约事件归因与因果绑定 (ADR-42)</h3>
          <p className="code-text-xs code-color-muted" style={{ margin: '4px 0 0' }}>
            定义契约事件 Topic、SCActionResultAvailableMsg 16B 关联字段偏移（默认 actionId @ 8B）、发布/订阅进程与入口有状态调用链规则。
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
                  stateful: true,
                  enabled: true,
                },
                {
                  id: 'tpl-esc',
                  topic: 'ESC_PARA_EVENT',
                  correlation_field: 'actionId',
                  correlation_offset: 8,
                  payload_schema: 'SCActionResultAvailableMsg',
                  entry_operation: '',
                  stateful: true,
                  enabled: true,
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
          尚未配置契约事件绑定。可使用上方 <code>MSC_PARA_EVENT</code> / <code>ESC_PARA_EVENT</code> 预设模板快速创建。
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
                <th>属性</th>
                <th>操作</th>
              </tr>
            </thead>
            <tbody>
              {bindings.map((b) => (
                <tr key={String(b.id)}>
                  <td className="code-font-mono">
                    {b.topic}
                    <div className="code-text-xs code-color-muted">
                      {b.version_id ? '版本 #' + b.version_id : '全局'}
                      {b.controller_role && ' · ' + b.controller_role}
                      {b.dependency_group && ' · 组 ' + b.dependency_group}
                    </div>
                  </td>
                  <td className="code-font-mono">
                    {`${b.payload_schema} · ${b.correlation_field}@${b.correlation_offset}B`}
                  </td>
                  <td>
                    {`${procNameById(b.publisher_process_id)} → ${procNameById(b.subscriber_process_id)}`}
                  </td>
                  <td className="code-font-mono">
                    {`${b.entry_service_name ? `${b.entry_service_name}.` : ''}${b.entry_operation || '-'}`}
                  </td>
                  <td>
                    <span className={`code-badge ${b.stateful ? 'code-badge--warning' : 'code-badge--neutral'}`}>
                      {b.stateful ? 'Stateful (禁单条盲放)' : 'Stateless'}
                    </span>{' '}
                    <span className={`code-badge ${b.enabled ? 'code-badge--success' : 'code-badge--secondary'}`}>
                      {b.enabled ? '启用' : '停用'}
                    </span>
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
              ))}
            </tbody>
          </table>
        </div>
      )}

      <Modal
        open={modalOpen}
        onClose={() => setModalOpen(false)}
        title={editing ? '编辑契约事件绑定' : '新建契约事件绑定'}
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
          <ContractVersionSelect label="生效范围" placeholder="全局" value={form.version_id}
            disabled={Boolean(editing)} activeOnly
            onChange={(value) => setForm((prev) => ({ ...prev, version_id: value }))} />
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
              <label className="code-form-label">字节偏移 (B):</label>
              <input
                type="number"
                className="code-input"
                value={form.correlation_offset}
                onChange={(e) => setForm((f) => ({ ...f, correlation_offset: Number(e.target.value) || 0 }))}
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
                    {`${p.name} (#${p.id})`}
                  </option>
                ))}
              </select>
            </div>
            <div className="code-form-item">
              <label className="code-form-label">发布者角色参数（同进程多 PID 时必填）</label>
              <input className="code-input" value={form.publisher_arg} placeholder="完整匹配一项非敏感启动参数，如 --role=measure" maxLength={160}
                onChange={(e) => setForm((f) => ({ ...f, publisher_arg: e.target.value }))} />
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
                    {`${p.name} (#${p.id})`}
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
            <button type="button" className="btn btn-secondary" onClick={() => void resolveCandidates()}
              disabled={resolving || !form.entry_operation.trim()}>
              {resolving ? '查询中…' : '按入口查找订阅方'}
            </button>
            {candidates && (
              <div role="status">
                {!editing && !form.version_id && <p>选用候选时将限定为对应版本。需要全局生效时可再切换范围。</p>}
                <p>版本 #{candidates.version_id} · {!candidates.candidates.length
                  ? '未找到已认领的实现，请核实版本、入口和模块归属。'
                  : candidates.needs_manual_confirm ? '请人工核实具体实现。' : '请确认入口服务和订阅进程。'}</p>
                {candidates.candidates.map((c) => (
                  <button type="button" className="btn btn-secondary" key={c.module_service_id + '-' + c.arch_process_id}
                    onClick={() => setForm((prev) => ({
                      ...prev, entry_service_name: c.service_name, subscriber_process_id: String(c.arch_process_id),
                      version_id: editing ? prev.version_id : candidates.version_id,
                    }))}>
                    {c.contract_name || c.proto_service_name} · {c.service_name} → {procNameById(c.arch_process_id)}
                    {c.provide_mode === 'MULTI_IMPL' && '（多实现）'}
                  </button>
                ))}
              </div>
            )}
          </div>
          <div className="code-form-item">
            <label className="code-form-label">依赖组
              <input className="code-input" value={form.dependency_group} placeholder="留空时独立核验，只有可互替的来源才填同组"
                onChange={(e) => setForm((f) => ({ ...f, dependency_group: e.target.value }))} />
            </label>
            <label className="code-form-label">控制器角色
              <input className="code-input" value={form.controller_role} placeholder="按部署配置确认，如 MSC"
                onChange={(e) => setForm((f) => ({ ...f, controller_role: e.target.value }))} />
            </label>
            <label className="code-form-label">控制器服务名
              <input className="code-input" value={form.controller_service_name} placeholder="排队和查询请求中的完整 RPC 服务名"
                onChange={(e) => setForm((f) => ({ ...f, controller_service_name: e.target.value }))} />
            </label>
          </div>
          <div style={{ display: 'flex', gap: '16px', alignItems: 'center' }}>
            <label style={{ display: 'flex', alignItems: 'center', gap: '6px' }}>
              <input
                type="checkbox"
                checked={form.stateful}
                onChange={(e) => setForm((f) => ({ ...f, stateful: e.target.checked }))}
              />
              <span>Stateful（禁止单条盲放）</span>
            </label>
            <label style={{ display: 'flex', alignItems: 'center', gap: '6px' }}>
              <input
                type="checkbox"
                checked={form.enabled}
                onChange={(e) => setForm((f) => ({ ...f, enabled: e.target.checked }))}
              />
              <span>启用</span>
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
    </div>
  );
};

export default ContractEventBindingsPane;

import React, { useCallback, useEffect, useState } from 'react';
import { Modal } from '@code/common';
import * as eventApi from '../../api/contract_event';
import type { ArchProcess, ContractEventBinding } from '../../types';
import { useToast } from '../../utils/toast';

export interface ContractEventBindingsPaneProps {
  archProcesses: ArchProcess[];
  isAdmin: boolean;
}

const DEFAULT_FORM = {
  topic: 'MSC_PARA_EVENT',
  correlation_field: 'actionId',
  correlation_offset: 8,
  payload_schema: 'SCActionResultAvailableMsg',
  publisher_arg: '',
  publisher_process_id: '' as string,
  subscriber_process_id: '' as string,
  entry_service_name: '',
  entry_operation: 'WALGetResultPeriodicScanA',
  stateful: true,
  enabled: true,
  description: '',
};

export const ContractEventBindingsPane: React.FC<ContractEventBindingsPaneProps> = ({
  archProcesses,
  isAdmin,
}) => {
  const toast = useToast();
  const [bindings, setBindings] = useState<ContractEventBinding[]>([]);
  const [templates, setTemplates] = useState<ContractEventBinding[]>([]);
  const [loading, setLoading] = useState(false);
  const [modalOpen, setModalOpen] = useState(false);
  const [editing, setEditing] = useState<ContractEventBinding | null>(null);
  const [saving, setSaving] = useState(false);
  const [form, setForm] = useState(DEFAULT_FORM);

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
      topic: preset?.topic || 'MSC_PARA_EVENT',
      correlation_field: preset?.correlation_field || 'actionId',
      correlation_offset: preset?.correlation_offset ?? 8,
      payload_schema: preset?.payload_schema || 'SCActionResultAvailableMsg',
      publisher_arg: preset?.publisher_arg || '',
      publisher_process_id: preset?.publisher_process_id ? String(preset.publisher_process_id) : '',
      subscriber_process_id: preset?.subscriber_process_id ? String(preset.subscriber_process_id) : '',
      entry_service_name: preset?.entry_service_name || '',
      entry_operation: preset?.entry_operation || 'WALGetResultPeriodicScanA',
      stateful: preset?.stateful ?? true,
      enabled: preset?.enabled ?? true,
      description: preset?.description || '',
    });
    setModalOpen(true);
  };

  const openEditModal = (b: ContractEventBinding) => {
    setEditing(b);
    setForm({
      topic: b.topic,
      correlation_field: b.correlation_field || 'actionId',
      correlation_offset: b.correlation_offset ?? 8,
      payload_schema: b.payload_schema || 'SCActionResultAvailableMsg',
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
        topic: form.topic.trim(),
        correlation_field: form.correlation_field.trim() || 'actionId',
        correlation_offset: Number(form.correlation_offset),
        payload_schema: form.payload_schema.trim(),
        publisher_arg: form.publisher_arg.trim(),
        publisher_process_id: form.publisher_process_id ? Number(form.publisher_process_id) : null,
        subscriber_process_id: form.subscriber_process_id ? Number(form.subscriber_process_id) : null,
        entry_service_name: form.entry_service_name.trim(),
        entry_operation: form.entry_operation.trim(),
        stateful: form.stateful,
        enabled: form.enabled,
        description: form.description.trim(),
      };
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
                  entry_operation: 'WALGetResultPeriodicScanA',
                  stateful: true,
                  enabled: true,
                },
                {
                  id: 'tpl-esc',
                  topic: 'ESC_PARA_EVENT',
                  correlation_field: 'actionId',
                  correlation_offset: 8,
                  payload_schema: 'SCActionResultAvailableMsg',
                  entry_operation: 'WALGetResultPeriodicScanA',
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
                  <td className="code-font-mono">{b.topic}</td>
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
                value={form.entry_operation}
                onChange={(e) => setForm((f) => ({ ...f, entry_operation: e.target.value }))}
              />
            </div>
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

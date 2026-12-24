import React, { useEffect, useMemo, useRef, useState } from 'react';
import { Modal, useConfirm } from '@code/common';
import { ContractVersionSelect } from '../../components/ContractVersionSelect';
import * as eventApi from '../../api/contract_event';
import type {
  ArchProcess,
  ContractEventBinding,
  ContractEventCatalog,
  EventBindingStatus,
} from '../../types';
import { useToast } from '../../utils/toast';
import {
  deriveBindingPresetFromCatalog,
  formatProcessLabel,
  resolveBindingStatus,
} from './eventContractHelpers';

export interface EventBindingFormModalProps {
  open: boolean;
  editing: ContractEventBinding | null;
  preset?: Partial<ContractEventBinding> | null;
  statusOverride?: EventBindingStatus;
  defaultVersionId?: number;
  catalogOptions: ContractEventCatalog[];
  archProcesses: ArchProcess[];
  onClose: () => void;
  onSaved: () => Promise<void>;
}

const DEFAULT_FORM = {
  version_id: undefined as number | undefined,
  topic: '',
  correlation_field: '',
  correlation_offset: '' as string,
  payload_schema: '',
  dependency_group: '',
  controller_role: '',
  controller_service_name: '',
  publisher_arg: '',
  publisher_process_id: '' as string,
  subscriber_process_id: '' as string,
  entry_service_name: '',
  entry_operation: '',
  status: 'ENABLED' as EventBindingStatus,
  stateful: false,
  inject_enabled: false,
  catalog_id: null as number | null,
  description: '',
};

export const EventBindingFormModal: React.FC<EventBindingFormModalProps> = ({
  open,
  editing,
  preset,
  statusOverride,
  defaultVersionId,
  catalogOptions,
  archProcesses,
  onClose,
  onSaved,
}) => {
  const toast = useToast();
  const confirmBinding = useConfirm();
  const [form, setForm] = useState(DEFAULT_FORM);
  const [saving, setSaving] = useState(false);
  const [selectedCatalog, setSelectedCatalog] = useState<ContractEventCatalog | null>(null);
  const [candidates, setCandidates] = useState<eventApi.BindingCandidates>();
  const [resolving, setResolving] = useState(false);
  const requestId = useRef(0);

  const exactCatalogs = useMemo(
    () => catalogOptions.filter((c) => !c.is_dynamic),
    [catalogOptions]
  );

  useEffect(() => {
    if (!open) return;
    if (editing) {
      setForm({
        version_id: editing.version_id || undefined,
        topic: editing.topic,
        correlation_field: editing.correlation_field || '',
        correlation_offset:
          editing.correlation_offset === null || editing.correlation_offset === undefined
            ? ''
            : String(editing.correlation_offset),
        payload_schema: editing.payload_schema || 'RAW_BYTES',
        dependency_group: editing.dependency_group || '',
        controller_role: editing.controller_role || '',
        controller_service_name: editing.controller_service_name || '',
        publisher_arg: editing.publisher_arg || '',
        publisher_process_id: editing.publisher_process_id ? String(editing.publisher_process_id) : '',
        subscriber_process_id: editing.subscriber_process_id ? String(editing.subscriber_process_id) : '',
        entry_service_name: editing.entry_service_name || '',
        entry_operation: editing.entry_operation || '',
        status: statusOverride || resolveBindingStatus(editing),
        stateful: Boolean(editing.stateful),
        inject_enabled:
          (statusOverride || resolveBindingStatus(editing)) === 'ENABLED'
            ? Boolean(editing.inject_enabled)
            : false,
        catalog_id: editing.catalog_id ?? null,
        description: editing.description || '',
      });
      const matched = exactCatalogs.find(
        (c) => (editing.catalog_id && Number(c.id) === Number(editing.catalog_id)) || c.topic === editing.topic
      );
      setSelectedCatalog(matched || null);
      return;
    }

    const p = preset || {};
    const nextStatus: EventBindingStatus =
      p.status || (p.enabled === false ? 'DISABLED' : 'ENABLED');
    setForm({
      version_id: p.version_id || defaultVersionId || undefined,
      topic: p.topic || '',
      correlation_field: p.correlation_field || '',
      correlation_offset:
        p.correlation_offset === null || p.correlation_offset === undefined
          ? p.payload_schema === 'SCActionResultAvailableMsg'
            ? '8'
            : ''
          : String(p.correlation_offset),
      payload_schema: p.payload_schema || 'RAW_BYTES',
      dependency_group: p.dependency_group || '',
      controller_role: p.controller_role || '',
      controller_service_name: p.controller_service_name || '',
      publisher_arg: p.publisher_arg || '',
      publisher_process_id: p.publisher_process_id ? String(p.publisher_process_id) : '',
      subscriber_process_id: p.subscriber_process_id ? String(p.subscriber_process_id) : '',
      entry_service_name: p.entry_service_name || '',
      entry_operation: p.entry_operation || '',
      status: nextStatus,
      stateful: Boolean(p.stateful),
      inject_enabled: nextStatus === 'ENABLED' && p.stateful ? Boolean(p.inject_enabled) : false,
      catalog_id: p.catalog_id ?? null,
      description: p.description || '',
    });
    const matched = p.topic ? exactCatalogs.find((c) => c.topic === p.topic) : undefined;
    setSelectedCatalog(matched || null);
  }, [open, editing, preset, statusOverride, defaultVersionId, exactCatalogs]);

  useEffect(() => {
    requestId.current++;
    setCandidates(undefined);
    setResolving(false);
  }, [open, editing?.id, form.entry_operation, form.version_id]);

  const handleSelectCatalog = (catIdStr: string) => {
    if (!catIdStr) {
      setSelectedCatalog(null);
      setForm((prev) => ({ ...prev, catalog_id: null }));
      return;
    }
    const found = exactCatalogs.find((c) => String(c.id) === catIdStr);
    if (!found) return;
    setSelectedCatalog(found);
    const derived = deriveBindingPresetFromCatalog(found);
    setForm((prev) => ({
      ...prev,
      version_id: editing ? prev.version_id : derived.version_id ?? prev.version_id,
      catalog_id: derived.catalog_id ?? null,
      topic: derived.topic || prev.topic,
      payload_schema: derived.payload_schema || prev.payload_schema,
      stateful: derived.stateful ?? prev.stateful,
      correlation_field: derived.correlation_field ?? '',
      correlation_offset:
        derived.correlation_offset === null || derived.correlation_offset === undefined
          ? ''
          : String(derived.correlation_offset),
      inject_enabled: derived.stateful ? prev.inject_enabled : false,
      description: prev.description || derived.description || '',
    }));
  };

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

  const handleSave = async () => {
    setSaving(true);
    try {
      const offsetStr = form.correlation_offset.trim();
      const parsedOffset = offsetStr === '' ? null : Number(offsetStr);
      if (parsedOffset !== null && (!Number.isInteger(parsedOffset) || parsedOffset < 0)) {
        toast.error('字节偏移必须为非负整数或留空');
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
            title: `保存绑定规则 · ${payload.topic}`,
            content: affected.length
              ? `匹配此规则的用例可能在以下独立重放环境注入事件：\n${affected.join('\n')}`
              : '当前没有启用注入的相关重放环境。',
            confirmText: '确认保存',
          }))
        ) {
          return;
        }
      }
      if (editing) {
        await eventApi.updateContractEventBinding(editing.id, payload);
        toast.success('绑定规则已更新');
      } else {
        await eventApi.createContractEventBinding(payload);
        toast.success('绑定规则已创建');
      }
      onClose();
      await onSaved();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '保存绑定规则失败');
    } finally {
      setSaving(false);
    }
  };

  const hasAdvancedValues = Boolean(
    form.dependency_group ||
      form.controller_role ||
      form.controller_service_name ||
      form.publisher_arg ||
      form.description
  );

  return (
    <Modal
      open={open}
      onClose={onClose}
      title={editing ? `编辑绑定规则 · #${editing.id}` : '新建绑定规则'}
      width="min(680px, 92vw)"
      testId="event-binding-form-modal"
      footer={
        <div className="code-modal-footer">
          <button type="button" className="code-btn code-btn--secondary" onClick={onClose} disabled={saving}>
            取消
          </button>
          <button type="button" className="code-btn code-btn--primary" onClick={() => void handleSave()} disabled={saving}>
            {saving ? '保存中...' : '保存规则'}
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

        {exactCatalogs.length > 0 && (
          <div className="code-form-item">
            <label className="code-form-label" htmlFor="ec-binding-catalog-select">
              从事件目录选用（可选，自动填充载荷与关联键）
            </label>
            <select
              id="ec-binding-catalog-select"
              data-testid="binding-catalog-select"
              className="code-select"
              value={form.catalog_id ? String(form.catalog_id) : ''}
              onChange={(e) => handleSelectCatalog(e.target.value)}
            >
              <option value="">手工填写或未关联目录</option>
              {exactCatalogs.map((cat) => (
                <option key={String(cat.id)} value={String(cat.id)}>
                  {`${cat.topic}${cat.payload_type ? ` (${cat.payload_type})` : ''}`}
                </option>
              ))}
            </select>
          </div>
        )}

        {selectedCatalog && (selectedCatalog.publishers_hint?.length || selectedCatalog.subscribers_hint?.length) ? (
          <div className="ec-hint-box" data-testid="binding-catalog-hints">
            目录参考线索：发布方{' '}
            {selectedCatalog.publishers_hint?.join('、') || '未知'} → 订阅方{' '}
            {selectedCatalog.subscribers_hint?.join('、') || '未知'}
          </div>
        ) : null}

        <div className="code-form-item">
          <label className="code-form-label">Topic 名称</label>
          <input
            type="text"
            className="code-input code-font-mono"
            value={form.topic}
            onChange={(e) => setForm((f) => ({ ...f, topic: e.target.value }))}
            placeholder="例如 MSC_PARA_EVENT"
          />
        </div>

        <div className="ec-form-grid-3">
          <div className="code-form-item">
            <label className="code-form-label">载荷类型</label>
            <input
              type="text"
              className="code-input code-font-mono"
              value={form.payload_schema}
              onChange={(e) => setForm((f) => ({ ...f, payload_schema: e.target.value }))}
              placeholder="例如 SCActionResultAvailableMsg"
            />
          </div>
          <div className="code-form-item">
            <label className="code-form-label">关联字段</label>
            <input
              type="text"
              className="code-input code-font-mono"
              value={form.correlation_field}
              onChange={(e) => setForm((f) => ({ ...f, correlation_field: e.target.value }))}
              placeholder="如 actionId"
            />
          </div>
          <div className="code-form-item">
            <label className="code-form-label">字节偏移 (B)</label>
            <input
              type="number"
              className="code-input code-font-mono"
              placeholder="留空=未设置"
              value={form.correlation_offset}
              onChange={(e) => setForm((f) => ({ ...f, correlation_offset: e.target.value }))}
            />
          </div>
        </div>

        <div className="ec-form-grid-2">
          <div className="code-form-item">
            <label className="code-form-label">发布方标准进程</label>
            <select
              className="code-select"
              value={form.publisher_process_id}
              onChange={(e) => setForm((f) => ({ ...f, publisher_process_id: e.target.value }))}
            >
              <option value="">不限 / 全局</option>
              {archProcesses.map((p) => (
                <option key={String(p.id)} value={String(p.id)}>
                  {`${p.name} (#${p.id})`}
                </option>
              ))}
            </select>
          </div>
          <div className="code-form-item">
            <label className="code-form-label">订阅方标准进程</label>
            <select
              className="code-select"
              value={form.subscriber_process_id}
              onChange={(e) => setForm((f) => ({ ...f, subscriber_process_id: e.target.value }))}
            >
              <option value="">不限 / 全局</option>
              {archProcesses.map((p) => (
                <option key={String(p.id)} value={String(p.id)}>
                  {`${p.name} (#${p.id})`}
                </option>
              ))}
            </select>
          </div>
        </div>

        <div className="ec-form-grid-2">
          <div className="code-form-item">
            <label className="code-form-label">入口服务（可选）</label>
            <input
              type="text"
              className="code-input code-font-mono"
              value={form.entry_service_name}
              onChange={(e) => setForm((f) => ({ ...f, entry_service_name: e.target.value }))}
            />
          </div>
          <div className="code-form-item">
            <label className="code-form-label">入口方法（可选，无消费证据时兜底）</label>
            <input
              type="text"
              className="code-input code-font-mono"
              maxLength={512}
              placeholder="支持逗号分隔多个方法"
              value={form.entry_operation}
              onChange={(e) => setForm((f) => ({ ...f, entry_operation: e.target.value }))}
            />
          </div>
        </div>

        <div className="code-form-item">
          <div>
            <button
              type="button"
              className="code-btn code-btn--secondary code-btn--sm"
              onClick={() => void resolveCandidates()}
              disabled={resolving || !form.entry_operation.trim()}
            >
              {resolving ? '查询中…' : '按入口查找订阅方'}
            </button>
          </div>
          {candidates && (
            <div role="status" className="ec-hint-box">
              <div>
                {!candidates.candidates.length
                  ? '未找到已认领的实现，请核实版本、入口和模块归属。'
                  : candidates.needs_manual_confirm
                    ? '存在多个实现，请人工确认具体服务与订阅进程。'
                    : '请确认入口服务和订阅进程。'}
              </div>
              {candidates.candidates.length > 0 && (
                <div className="ec-candidate-list">
                  {candidates.candidates.map((c) => (
                    <button
                      type="button"
                      className="code-btn code-btn--secondary code-btn--xs"
                      key={`${c.module_service_id}-${c.arch_process_id}`}
                      onClick={() =>
                        setForm((prev) => ({
                          ...prev,
                          entry_service_name: c.service_name,
                          subscriber_process_id: String(c.arch_process_id),
                          version_id: editing ? prev.version_id : candidates.version_id,
                        }))
                      }
                    >
                      {c.contract_name || c.proto_service_name} · {c.service_name} →{' '}
                      {formatProcessLabel(archProcesses, c.arch_process_id)}
                      {c.provide_mode === 'MULTI_IMPL' ? '（多实现）' : ''}
                    </button>
                  ))}
                </div>
              )}
            </div>
          )}
        </div>

        <div className="ec-form-toggles">
          <label className="ec-inline-check">
            <span>规则状态:</span>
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
              <option value="DRAFT">待审核</option>
              <option value="ENABLED">已生效</option>
              <option value="DISABLED">已停用</option>
            </select>
          </label>
          <label className="ec-inline-check">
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
            <span>有状态关联（需关联键闭环）</span>
          </label>
          <label
            className="ec-inline-check"
            title={!form.stateful ? '普通通知型事件暂不支持开启重放注入' : undefined}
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

        <details className="ec-advanced-details" open={hasAdvancedValues} data-testid="binding-advanced-details">
          <summary className="ec-advanced-details__summary">高级配置（依赖组、控制器与备注）</summary>
          <div className="ec-advanced-details__body">
            <div className="ec-form-grid-2">
              <div className="code-form-item">
                <label className="code-form-label">依赖组</label>
                <input
                  className="code-input"
                  value={form.dependency_group}
                  placeholder="仅可互替的来源填同组"
                  onChange={(e) => setForm((f) => ({ ...f, dependency_group: e.target.value }))}
                />
              </div>
              <div className="code-form-item">
                <label className="code-form-label">控制器角色</label>
                <input
                  className="code-input"
                  value={form.controller_role}
                  placeholder="例如 MSC"
                  onChange={(e) => setForm((f) => ({ ...f, controller_role: e.target.value }))}
                />
              </div>
            </div>
            <div className="ec-form-grid-2">
              <div className="code-form-item">
                <label className="code-form-label">控制器服务名</label>
                <input
                  className="code-input code-font-mono"
                  value={form.controller_service_name}
                  placeholder="排队与查询请求中的完整 RPC 服务名"
                  onChange={(e) => setForm((f) => ({ ...f, controller_service_name: e.target.value }))}
                />
              </div>
              <div className="code-form-item">
                <label className="code-form-label">发布者启动参数（同进程多实例时必填）</label>
                <input
                  className="code-input code-font-mono"
                  value={form.publisher_arg}
                  placeholder="如 --role=measure"
                  maxLength={160}
                  onChange={(e) => setForm((f) => ({ ...f, publisher_arg: e.target.value }))}
                />
              </div>
            </div>
            <div className="code-form-item">
              <label className="code-form-label">备注说明</label>
              <input
                type="text"
                className="code-input"
                value={form.description}
                onChange={(e) => setForm((f) => ({ ...f, description: e.target.value }))}
              />
            </div>
          </div>
        </details>
      </div>
    </Modal>
  );
};

export default EventBindingFormModal;

import React, { useEffect, useState } from 'react';
import { Drawer } from '@code/common';
import { ModuleLink } from '../../components/ModuleLink';
import type {
  ArchProcess,
  ContractEventBinding,
  ContractEventCatalog,
} from '../../types';
import {
  buildCStructByteSegments,
  formatBindingStatusLabel,
  formatPayloadFormatLabel,
  formatProcessLabel,
  getBindingStatusBadgeClass,
  getCStructFieldSize,
  getPayloadFormatBadgeClass,
  hasBindingDefinitionDrift,
  resolveBindingStatus,
} from './eventContractHelpers';

export interface EventCatalogDetailDrawerProps {
  open: boolean;
  catalog: ContractEventCatalog | null;
  allCatalogs: ContractEventCatalog[];
  bindings: ContractEventBinding[];
  archProcesses: ArchProcess[];
  onClose: () => void;
  onSaveDescription: (cat: ContractEventCatalog, description: string) => Promise<void>;
  onToggleDecode: (cat: ContractEventCatalog) => Promise<void>;
  onDelete: (cat: ContractEventCatalog) => void;
  onCreateBinding: (cat: ContractEventCatalog) => void;
  onEditBinding: (binding: ContractEventBinding) => void;
}

export const EventCatalogDetailDrawer: React.FC<EventCatalogDetailDrawerProps> = ({
  open,
  catalog,
  allCatalogs,
  bindings,
  archProcesses,
  onClose,
  onSaveDescription,
  onToggleDecode,
  onDelete,
  onCreateBinding,
  onEditBinding,
}) => {
  const [editingDesc, setEditingDesc] = useState(false);
  const [descDraft, setDescDraft] = useState('');
  const [savingDesc, setSavingDesc] = useState(false);

  useEffect(() => {
    setEditingDesc(false);
    setDescDraft(catalog?.description || '');
  }, [catalog?.id, catalog?.description, open]);

  const title = catalog
    ? catalog.is_dynamic
      ? `事件模板详情 · ${catalog.topic_pattern}`
      : `事件详情 · ${catalog.topic}`
    : '事件详情';

  const relatedBindings = catalog && !catalog.is_dynamic
    ? bindings.filter((b) => b.topic === catalog.topic)
    : [];

  const canToggleDecode = Boolean(
    catalog && (catalog.payload_format === 'PROTOBUF' || catalog.payload_format === 'C_STRUCT')
  );

  const byteSegments = catalog?.payload_format === 'C_STRUCT'
    ? buildCStructByteSegments(catalog.struct_size, catalog.struct_layout)
    : [];

  const handleConfirmDesc = async () => {
    if (!catalog) return;
    setSavingDesc(true);
    try {
      await onSaveDescription(catalog, descDraft.trim());
      setEditingDesc(false);
    } finally {
      setSavingDesc(false);
    }
  };

  return (
    <Drawer
      open={open}
      onClose={onClose}
      title={title}
      width="min(760px, 92vw)"
      testId="event-catalog-detail-drawer"
    >
      {catalog && (
        <div className="ec-detail-stack">
          {/* 1. 基础概览 */}
          <section className="ec-detail-section">
            <div className="ec-detail-section__header">
              <h4 className="ec-detail-section__title">基础概览</h4>
              <div className="ec-actions-cell">
                {catalog.is_dynamic && <span className="code-badge code-badge--info">动态模板</span>}
                <span className={getPayloadFormatBadgeClass(catalog.payload_format)}>
                  {formatPayloadFormatLabel(catalog.payload_format)}
                </span>
                {catalog.stateful_hint ? (
                  <span className="code-badge code-badge--warning">
                    {catalog.correlation_field_hint
                      ? `有状态 · ${catalog.correlation_field_hint}`
                      : '有状态'}
                  </span>
                ) : (
                  <span className="code-badge code-badge--neutral">普通通知</span>
                )}
              </div>
            </div>

            <div className="ec-detail-grid">
              <div className="ec-detail-field">
                <span className="ec-detail-label">{catalog.is_dynamic ? 'Topic 模板' : 'Topic 名称'}</span>
                <span className="ec-detail-value code-font-mono">
                  {catalog.is_dynamic ? catalog.topic_pattern : catalog.topic}
                </span>
              </div>
              <div className="ec-detail-field">
                <span className="ec-detail-label">发布方参考</span>
                <span className="ec-detail-value">
                  {catalog.publishers_hint && catalog.publishers_hint.length > 0 ? (
                    <span className="ec-actor-group">
                      {catalog.publishers_hint.map((p) => (
                        <span key={p} className="ec-actor-tag">{p}</span>
                      ))}
                    </span>
                  ) : (
                    <span className="ec-empty-hint">暂无线索</span>
                  )}
                </span>
              </div>
              <div className="ec-detail-field">
                <span className="ec-detail-label">订阅方参考</span>
                <span className="ec-detail-value">
                  {catalog.subscribers_hint && catalog.subscribers_hint.length > 0 ? (
                    <span className="ec-actor-group">
                      {catalog.subscribers_hint.map((s) => (
                        <span key={s} className="ec-actor-tag">{s}</span>
                      ))}
                    </span>
                  ) : (
                    <span className="ec-empty-hint">暂无线索</span>
                  )}
                </span>
              </div>
            </div>

            <div className="ec-detail-field">
              <div className="ec-detail-section__header">
                <span className="ec-detail-label">事件说明</span>
                {!editingDesc && (
                  <button
                    type="button"
                    className="code-btn code-btn--secondary code-btn--xs"
                    onClick={() => {
                      setDescDraft(catalog.description || '');
                      setEditingDesc(true);
                    }}
                  >
                    编辑说明
                  </button>
                )}
              </div>
              {editingDesc ? (
                <div className="ec-desc-editor">
                  <textarea
                    className="code-textarea"
                    rows={3}
                    value={descDraft}
                    placeholder="填写该事件的业务含义、触发时机或注意事项..."
                    onChange={(e) => setDescDraft(e.target.value)}
                  />
                  <div className="ec-desc-editor__actions">
                    <button
                      type="button"
                      className="code-btn code-btn--secondary code-btn--xs"
                      disabled={savingDesc}
                      onClick={() => setEditingDesc(false)}
                    >
                      取消
                    </button>
                    <button
                      type="button"
                      className="code-btn code-btn--primary code-btn--xs"
                      disabled={savingDesc}
                      onClick={() => void handleConfirmDesc()}
                    >
                      {savingDesc ? '保存中...' : '保存说明'}
                    </button>
                  </div>
                </div>
              ) : (
                <div className="ec-detail-value">
                  {catalog.description || <span className="ec-empty-hint">暂无说明</span>}
                </div>
              )}
            </div>
          </section>

          {/* 2. 载荷结构定义 */}
          <section className="ec-detail-section">
            <div className="ec-detail-section__header">
              <h4 className="ec-detail-section__title">载荷结构定义</h4>
              {catalog.payload_format === 'PROTOBUF' && catalog.payload_type && (
                <ModuleLink
                  to={`/proto-docs?docs_view=reference&search=${encodeURIComponent(catalog.payload_type)}`}
                  className="code-btn code-btn--secondary code-btn--xs"
                >
                  前往契约中心查看
                </ModuleLink>
              )}
            </div>

            {catalog.payload_format === 'C_STRUCT' ? (
              <>
                <div className="ec-detail-grid">
                  <div className="ec-detail-field">
                    <span className="ec-detail-label">结构体类型</span>
                    <span className="ec-detail-value code-font-mono">{catalog.payload_type || '—'}</span>
                  </div>
                  <div className="ec-detail-field">
                    <span className="ec-detail-label">总字节长度</span>
                    <span className="ec-detail-value code-font-mono">
                      {catalog.struct_size ? `${catalog.struct_size} 字节` : '未指定'}
                    </span>
                  </div>
                </div>

                {byteSegments.length > 0 && (
                  <div className="ec-byte-bar" aria-label="结构体字节区间示意">
                    {byteSegments.map((seg) => (
                      <div
                        key={seg.key}
                        className={`ec-byte-seg ${
                          seg.isCorrelation ? 'ec-byte-seg--corr' : seg.isGap ? 'ec-byte-seg--gap' : ''
                        }`}
                        style={{ flexGrow: Math.max(seg.size, 1) }}
                        title={`${seg.name}（偏移 ${seg.start}..${seg.end}，共 ${seg.size}B）`}
                      >
                        <span className="ec-byte-seg__name">
                          {seg.isCorrelation ? `${seg.name} ★` : seg.name}
                        </span>
                        <span className="ec-byte-seg__range code-font-mono">
                          {seg.start === seg.end ? `${seg.start}B` : `${seg.start}..${seg.end}B`}
                        </span>
                      </div>
                    ))}
                  </div>
                )}

                {catalog.struct_layout && catalog.struct_layout.length > 0 && (
                  <div className="code-table-wrapper">
                    <table className="code-table code-table--compact">
                      <thead>
                        <tr>
                          <th>字段名</th>
                          <th>类型</th>
                          <th>起始偏移</th>
                          <th>长度</th>
                          <th>标记</th>
                        </tr>
                      </thead>
                      <tbody>
                        {catalog.struct_layout.map((field) => (
                          <tr key={`${field.name}-${field.offset}`}>
                            <td className="code-font-mono">{field.name}</td>
                            <td className="code-font-mono">{field.type}</td>
                            <td className="code-font-mono">{field.offset}B</td>
                            <td className="code-font-mono">{getCStructFieldSize(field)}B</td>
                            <td>
                              {field.is_correlation ? (
                                <span className="code-badge code-badge--warning">关联键</span>
                              ) : (
                                <span className="ec-empty-hint">—</span>
                              )}
                            </td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                )}
              </>
            ) : catalog.payload_format === 'PROTOBUF' ? (
              <div className="ec-detail-grid">
                <div className="ec-detail-field">
                  <span className="ec-detail-label">消息类型</span>
                  <span className="ec-detail-value code-font-mono">{catalog.payload_type || '—'}</span>
                </div>
                <div className="ec-detail-field">
                  <span className="ec-detail-label">所属 Proto 文件</span>
                  <span className="ec-detail-value code-font-mono">{catalog.proto_file || '未指定'}</span>
                </div>
              </div>
            ) : (
              <div className="ec-hint-box">
                当前事件按原始字节留样，尚未声明结构化载荷定义。后续可通过「导入事件清单」补充 Protobuf 或 C 结构体定义。
              </div>
            )}
          </section>

          {/* 3. 源码出处 */}
          <section className="ec-detail-section">
            <h4 className="ec-detail-section__title">源码出处</h4>
            {catalog.source_refs && catalog.source_refs.length > 0 ? (
              <ul className="ec-source-list code-font-mono">
                {catalog.source_refs.map((ref) => (
                  <li key={ref}>{ref}</li>
                ))}
              </ul>
            ) : (
              <div className="ec-empty-hint">暂无源码引用记录</div>
            )}
          </section>

          {/* 4. 关联的绑定规则 */}
          {!catalog.is_dynamic && (
            <section className="ec-detail-section">
              <div className="ec-detail-section__header">
                <h4 className="ec-detail-section__title">
                  {`关联绑定规则 (${relatedBindings.length})`}
                </h4>
                <button
                  type="button"
                  className="code-btn code-btn--primary code-btn--xs"
                  onClick={() => onCreateBinding(catalog)}
                >
                  + 为此事件新建绑定
                </button>
              </div>
              {relatedBindings.length === 0 ? (
                <div className="ec-empty-hint">该事件尚未配置绑定规则。</div>
              ) : (
                <div className="ec-binding-cards">
                  {relatedBindings.map((b) => {
                    const st = resolveBindingStatus(b);
                    const drifted = hasBindingDefinitionDrift(b, allCatalogs);
                    return (
                      <div key={String(b.id)} className="ec-binding-card">
                        <div className="ec-binding-card__main">
                          <div className="ec-binding-card__meta">
                            <span className={getBindingStatusBadgeClass(st)}>
                              {formatBindingStatusLabel(st)}
                            </span>
                            <span className={`code-badge ${b.stateful ? 'code-badge--warning' : 'code-badge--neutral'}`}>
                              {b.stateful ? '有状态关联' : '普通通知'}
                            </span>
                            {b.inject_enabled && (
                              <span className="code-badge code-badge--info">允许重放注入</span>
                            )}
                            {drifted && (
                              <span className="code-badge code-badge--warning">定义已更新，待复核</span>
                            )}
                          </div>
                          <div className="ec-detail-label">
                            {`${formatProcessLabel(archProcesses, b.publisher_process_id)} → ${formatProcessLabel(archProcesses, b.subscriber_process_id)}`}
                            {b.entry_operation ? ` · 入口: ${b.entry_operation}` : ''}
                          </div>
                        </div>
                        <button
                          type="button"
                          className="code-btn code-btn--secondary code-btn--xs"
                          onClick={() => onEditBinding(b)}
                        >
                          编辑
                        </button>
                      </div>
                    );
                  })}
                </div>
              )}
            </section>
          )}

          {/* 5. 版本与维护信息（默认折叠） */}
          <details className="ec-advanced-details">
            <summary className="ec-advanced-details__summary">版本与维护信息</summary>
            <div className="ec-advanced-details__body">
              <div className="ec-detail-grid">
                <div className="ec-detail-field">
                  <span className="ec-detail-label">条目 ID</span>
                  <span className="ec-detail-value code-font-mono">{catalog.id}</span>
                </div>
                <div className="ec-detail-field">
                  <span className="ec-detail-label">最近更新</span>
                  <span className="ec-detail-value">
                    {catalog.updated_at ? new Date(catalog.updated_at).toLocaleString() : '—'}
                  </span>
                </div>
                <div className="ec-detail-field">
                  <span className="ec-detail-label">定义指纹</span>
                  <span className="ec-detail-value code-font-mono">{catalog.catalog_sha256 || '—'}</span>
                </div>
                {catalog.manifest_sha256 && (
                  <div className="ec-detail-field">
                    <span className="ec-detail-label">来源清单指纹</span>
                    <span className="ec-detail-value code-font-mono">{catalog.manifest_sha256}</span>
                  </div>
                )}
              </div>

              <div className="ec-maint-row">
                {canToggleDecode ? (
                  <button
                    type="button"
                    className="code-btn code-btn--secondary code-btn--xs"
                    onClick={() => void onToggleDecode(catalog)}
                  >
                    {catalog.decode_enabled
                      ? '暂停结构化解码（回退原始字节）'
                      : '恢复结构化解码'}
                  </button>
                ) : (
                  <span className="ec-empty-hint">原始字节条目无需解码开关</span>
                )}
                <button
                  type="button"
                  className="code-btn code-btn--danger code-btn--xs"
                  onClick={() => onDelete(catalog)}
                >
                  删除该目录项
                </button>
              </div>
            </div>
          </details>
        </div>
      )}
    </Drawer>
  );
};

export default EventCatalogDetailDrawer;

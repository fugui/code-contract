import React from 'react';
import { AlertTriangle, Cpu } from 'lucide-react';
import { Modal } from '@code/common';
import type { Module, ModuleService } from '../../../types';
import type { useModuleContractDetail } from './useModuleContractDetail';

type DetailState = ReturnType<typeof useModuleContractDetail>;

interface ModuleContractModalsProps {
  selectedModule: Module | null;
  services: ModuleService[];
  st: DetailState;
  onSelectModule: (id: string) => void;
}

export const ModuleContractModals: React.FC<ModuleContractModalsProps> = ({
  selectedModule,
  services,
  st,
  onSelectModule,
}) => {
  const { blockedService, attachModal } = st;

  return (
    <>
      <Modal open={!!blockedService} onClose={() => st.setBlockedService(null)} title="无法直接删除服务契约">
        <div className="code-blocked-service-modal" style={{ padding: '0.5rem 0' }}>
          <div style={{ display: 'flex', alignItems: 'flex-start', gap: '12px', marginBottom: '1.25rem' }}>
            <div
              style={{
                width: '40px',
                height: '40px',
                borderRadius: '50%',
                backgroundColor: 'rgba(234, 179, 8, 0.12)',
                display: 'flex',
                alignItems: 'center',
                justifyContent: 'center',
                flexShrink: 0,
              }}
            >
              <AlertTriangle size={22} style={{ color: 'var(--color-warning)' }} />
            </div>
            <div>
              <h4 style={{ margin: '0 0 6px 0', fontSize: '15px', color: 'var(--color-text-primary)' }}>
                契约正在被其他模块引用消费
              </h4>
              <p style={{ margin: 0, fontSize: '13px', color: 'var(--color-text-secondary)', lineHeight: 1.6 }}>
                对外服务契约{' '}
                <code className="code-font-mono" style={{ color: 'var(--color-primary)', fontWeight: 600 }}>
                  {blockedService?.service_name}
                </code>{' '}
                当前正被以下 <strong style={{ color: 'var(--color-warning)' }}>{blockedService?.downstream_count}</strong>{' '}
                个功能模块作为服务依赖消费。为保证系统拓扑完整性与调用链稳定，必须先解除依赖。
              </p>
            </div>
          </div>

          <div style={{ marginBottom: '1.25rem' }}>
            <div style={{ fontSize: '12px', fontWeight: 600, color: 'var(--color-text-secondary)', marginBottom: '8px' }}>
              消费此服务的功能模块清单：
            </div>
            <div style={{ display: 'flex', flexDirection: 'column', gap: '8px', maxHeight: '200px', overflowY: 'auto' }}>
              {blockedService?.downstream_consumers && blockedService.downstream_consumers.length > 0 ? (
                blockedService.downstream_consumers.map((c) => (
                  <div
                    key={c.module_id}
                    style={{
                      display: 'flex',
                      alignItems: 'center',
                      justifyContent: 'space-between',
                      padding: '8px 12px',
                      borderRadius: 'var(--radius-md)',
                      backgroundColor: 'var(--color-bg-muted)',
                      border: '1px solid var(--color-border-primary)',
                    }}
                  >
                    <div style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
                      <Cpu size={14} style={{ color: 'var(--color-primary)' }} />
                      <span style={{ fontWeight: 600, fontSize: '13px', color: 'var(--color-text-primary)' }}>
                        {c.module_name}
                      </span>
                      <span className="code-tag code-font-mono code-text-xs">{c.module_code}</span>
                      {c.subsystem_name && <span className="code-text-xs code-color-muted">[{c.subsystem_name}]</span>}
                    </div>
                    <button
                      type="button"
                      className="code-btn code-btn--primary code-btn--xs"
                      onClick={() => {
                        st.setBlockedService(null);
                        onSelectModule(String(c.module_id));
                      }}
                      title="点击直接切换并聚焦至该消费模块"
                    >
                      前往解除依赖 →
                    </button>
                  </div>
                ))
              ) : (
                (blockedService?.downstream_modules ?? []).map((modName, idx) => (
                  <div
                    key={idx}
                    style={{
                      padding: '8px 12px',
                      borderRadius: 'var(--radius-md)',
                      backgroundColor: 'var(--color-bg-muted)',
                      border: '1px solid var(--color-border-primary)',
                      fontSize: '13px',
                      color: 'var(--color-text-primary)',
                    }}
                  >
                    {modName}
                  </div>
                ))
              )}
            </div>
          </div>

          <div
            style={{
              padding: '10px 14px',
              backgroundColor: 'var(--color-bg-muted)',
              borderRadius: 'var(--radius-md)',
              fontSize: '12px',
              color: 'var(--color-text-secondary)',
              lineHeight: 1.6,
              marginBottom: '1rem',
            }}
          >
            <strong>💡 解除与删除操作指引：</strong>
            <ol style={{ margin: '4px 0 0 0', paddingLeft: '20px' }}>
              <li>点击上方【前往解除依赖 →】按钮，跳转至对应消费模块；</li>
              <li>在消费模块的【所需依赖服务列表 (DEPEND)】中，点击【解除】移除该依赖；</li>
              <li>返回当前模块，此时该服务契约即可正常点击【删除】。</li>
            </ol>
          </div>

          <div style={{ display: 'flex', justifyContent: 'flex-end', gap: '8px' }}>
            <button type="button" className="code-btn code-btn--secondary" onClick={() => st.setBlockedService(null)}>
              我知道了
            </button>
          </div>
        </div>
      </Modal>

      <Modal
        open={attachModal.open}
        onClose={() => st.setAttachModal((m) => ({ ...m, open: false }))}
        title="将存量独占服务归入多实现契约 (ADR-16 v2.0)"
      >
        <div className="code-form" data-testid="attach-exclusive-modal">
          <p className="code-color-muted" style={{ fontSize: '13px', marginBottom: '12px', lineHeight: 1.5 }}>
            将已登记的存量独占服务（如 <code>DH_SyncService</code>）归属到多实现接口契约库 (<code>CONTRACT_LIB</code>) 下管理：
            若服务名与契约名一致则作为共享实现（受 A-09 进程互斥约束），若不一致则保留为自定义发布名实现（复用契约 .pb 解码并豁免 A-09）。
          </p>

          <div className="code-form-item">
            <label className="code-form-label">目标多实现契约 *:</label>
            <select
              className="code-select"
              data-testid="attach-contract-select"
              value={attachModal.targetContractId}
              onChange={(e) => st.setAttachModal((m) => ({ ...m, targetContractId: e.target.value }))}
            >
              <option value="">-- 请选择目标多实现契约 --</option>
              {st.allContracts.map((c) => (
                <option key={c.id} value={String(c.id)}>
                  {c.service_name} {c.definer_module ? `(${c.definer_module.name})` : ''}
                </option>
              ))}
            </select>
          </div>

          <div className="code-form-item">
            <label className="code-form-label">待归入的存量独占服务 *:</label>
            <select
              className="code-select"
              data-testid="attach-service-select"
              value={attachModal.form.service_id}
              onChange={(e) => st.setAttachModal((m) => ({ ...m, form: { ...m.form, service_id: e.target.value } }))}
            >
              <option value="">-- 请选择待归入的存量独占服务 --</option>
              {services
                .filter((s) => !s.contract_id && !attachModal.exclusiveOptions.some((opt) => String(opt.service_id) === String(s.id)))
                .map((s) => (
                  <option key={s.id} value={String(s.id)}>
                    {s.service_name} ({selectedModule?.name || '当前模块'})
                  </option>
                ))}
              {attachModal.exclusiveOptions.map((item) => (
                <option key={item.service_id} value={String(item.service_id)}>
                  {item.service_name} ({item.module_name || '未知模块'})
                </option>
              ))}
            </select>
          </div>

          <div className="code-form-item">
            <label className="code-form-label">实现分支标识 (impl_key) *:</label>
            <input
              type="text"
              className="code-input"
              data-testid="attach-impl-key-input"
              value={attachModal.form.impl_key}
              onChange={(e) => st.setAttachModal((m) => ({ ...m, form: { ...m.form, impl_key: e.target.value } }))}
              placeholder="如 DH, HK, international 等"
            />
          </div>

          <div className="code-form-item">
            <label style={{ display: 'flex', alignItems: 'center', gap: '8px', cursor: 'pointer', fontSize: '13px' }}>
              <input
                type="checkbox"
                checked={attachModal.form.convert_dependents_to_dispatch}
                onChange={(e) =>
                  st.setAttachModal((m) => ({
                    ...m,
                    form: { ...m.form, convert_dependents_to_dispatch: e.target.checked },
                  }))
                }
              />
              <span>仅当服务名与契约名一致时，自动将现有指向该服务的依赖升级为 DISPATCH 泛化契约依赖</span>
            </label>
          </div>

          <div style={{ display: 'flex', justifyContent: 'flex-end', gap: '8px', marginTop: '12px' }}>
            <button
              type="button"
              className="code-btn code-btn--secondary"
              onClick={() => st.setAttachModal((m) => ({ ...m, open: false }))}
              disabled={attachModal.submitting}
            >
              取消
            </button>
            <button
              type="button"
              className="code-btn code-btn--primary"
              data-testid="attach-submit-btn"
              disabled={
                attachModal.submitting ||
                !attachModal.targetContractId ||
                !attachModal.form.service_id ||
                !attachModal.form.impl_key.trim()
              }
              onClick={() => void st.handleSubmitAttach()}
            >
              {attachModal.submitting ? '归入中...' : '确认归入契约'}
            </button>
          </div>
        </div>
      </Modal>
    </>
  );
};

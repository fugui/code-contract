import React from 'react';
import { Cpu, FileCode, Globe } from 'lucide-react';
import { Drawer } from '@code/common';
import {
  buildSuggestedPublishedName,
  MAX_RUNTIME_SERVICE_NAME_BYTES,
  parseRuntimeServiceName,
} from '../../../utils/serviceName';
import { ProtoServiceSelectorField } from '../ProtoServiceSelectorField';
import type { Module } from '../../../types';
import type { useModuleContractDetail } from './useModuleContractDetail';

type DetailState = ReturnType<typeof useModuleContractDetail>;

interface ModuleContractDrawersProps {
  selectedModule: Module | null;
  st: DetailState;
}

export const ModuleContractDrawers: React.FC<ModuleContractDrawersProps> = ({ selectedModule, st }) => {
  const { provideState, dependDrawer, processDrawer, contractDrawer } = st;
  const selectedAvailableService = dependDrawer.availableServices.find(
    (s) => String(s.service_id) === String(dependDrawer.form.service_id)
  );
  const unboundArchProcesses = st.effectiveArchProcesses.filter(
    (ap) => !st.effectiveBindings.some((b) => String(b.arch_process_id) === String(ap.id))
  );

  return (
    <>
      <Drawer
        open={provideState.open}
        onClose={() => st.setProvideState((s) => ({ ...s, open: false }))}
        title={`声明对外供给服务 [${selectedModule?.name || ''}]`}
        subtitle="当前模块作为服务端对外暴露 Service 契约（遵循 A-05 全局唯一供给原则）"
        width="md"
        footer={
          <div className="code-drawer-footer">
            <button
              type="button"
              className="code-btn code-btn--secondary"
              onClick={() => st.setProvideState((s) => ({ ...s, open: false }))}
              disabled={provideState.submitting}
            >
              取消
            </button>
            <button
              type="button"
              className="code-btn code-btn--primary"
              onClick={() => void st.handleSubmitProvide()}
              disabled={
                provideState.submitting ||
                !provideState.form.service_name.trim() ||
                st.provideServiceNameTooLong ||
                (Boolean(st.matchedContract) && !provideState.form.impl_key.trim()) ||
                (provideState.mode === 'CLAIM' && st.selectedClaimableItem?.is_claimed && !st.matchedContract)
              }
            >
              {provideState.submitting ? '保存中...' : '确认声明'}
            </button>
          </div>
        }
      >
        <div className="code-form">
          <ProtoServiceSelectorField
            intent="PROVIDE"
            mode={provideState.mode}
            onModeChange={(mode) => st.setProvideState((s) => ({ ...s, mode }))}
            serviceName={provideState.form.service_name}
            onServiceNameChange={(name) =>
              st.setProvideState((s) => ({
                ...s,
                form: { ...s.form, service_name: name, published_service_name: '' },
              }))
            }
            claimableServices={st.claimableServices}
            loadingClaimable={st.loadingClaimable}
            allContracts={st.allContracts}
            testIdPrefix="provide"
          />

          {!st.matchedContract && (
            <div className="code-form-item" data-testid="exclusive-service-name-helper">
              <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: '8px', flexWrap: 'wrap' }}>
                <span
                  className={`code-text-xs code-font-mono ${st.provideServiceNameTooLong ? 'code-color-danger' : 'code-color-muted'}`}
                  data-testid="provide-service-name-bytes"
                >
                  运行期服务名长度: {st.provideServiceNameBytes} / {MAX_RUNTIME_SERVICE_NAME_BYTES} B
                </span>
                {provideState.form.service_name.trim() && (
                  <button
                    type="button"
                    className="code-btn code-btn--secondary code-btn--xs"
                    data-testid="btn-default-exclusive-instance-name"
                    onClick={() => {
                      const parsed = parseRuntimeServiceName(provideState.form.service_name);
                      const shortName = parsed.shortServiceName || provideState.form.service_name.trim();
                      st.setProvideState((s) => ({ ...s, form: { ...s.form, service_name: `${shortName}-${shortName}` } }));
                    }}
                  >
                    生成默认实例名 ({(() => {
                      const parsed = parseRuntimeServiceName(provideState.form.service_name);
                      const shortName = parsed.shortServiceName || provideState.form.service_name.trim();
                      return `${shortName}-${shortName}`;
                    })()})
                  </button>
                )}
              </div>
              {st.provideServiceNameTooLong && (
                <span className="code-form-help code-color-danger" data-testid="provide-service-name-byte-error">
                  运行期服务名超出 CROS/CSG 63 字节上限，请缩短实例名或省略包前缀。
                </span>
              )}
            </div>
          )}

          {st.matchedContract && (
            <>
              <div
                className="code-alert code-alert--info"
                data-testid="contract-impl-banner"
                style={{
                  padding: '0.75rem',
                  borderRadius: 'var(--radius-md)',
                  backgroundColor: 'rgba(59, 130, 246, 0.08)',
                  border: '1px solid var(--color-primary)',
                  color: 'var(--color-primary)',
                  marginBottom: '1rem',
                  fontSize: '0.85rem',
                  display: 'flex',
                  alignItems: 'center',
                  gap: '0.5rem',
                }}
              >
                <FileCode size={16} />
                <div>
                  该服务属于接口契约库 <strong>[{st.matchedContract.definer_module?.name || '契约库'}]</strong> 定义的多实现契约，请录入本模块的分支标识 (impl_key)，并按需指定运行期发布服务名。
                </div>
              </div>

              <div className="code-form-item" data-testid="impl-key-form-item">
                <label className="code-form-label">
                  实现分支标识 (impl_key) *:
                  {st.matchedContract.impl_key_label && (
                    <span className="code-color-muted code-text-xs" style={{ marginLeft: '0.5rem' }}>
                      ({st.matchedContract.impl_key_label})
                    </span>
                  )}
                </label>
                <input
                  type="text"
                  className="code-input"
                  data-testid="provide-impl-key-input"
                  value={provideState.form.impl_key}
                  onChange={(e) => st.setProvideState((s) => ({ ...s, form: { ...s.form, impl_key: e.target.value } }))}
                  placeholder="如 DH, HK, subaccount, standard 等"
                />
                <span className="code-form-help">多实现契约的分支唯一标识符，同一契约下唯一。</span>
              </div>

              <div className="code-form-item" data-testid="published-service-name-form-item">
                <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: '8px', flexWrap: 'wrap' }}>
                  <label className="code-form-label" style={{ marginBottom: 0 }}>
                    运行期发布服务名 (service_name，可选):
                  </label>
                  <div style={{ display: 'flex', gap: '6px', alignItems: 'center', flexWrap: 'wrap' }}>
                    <label style={{ display: 'inline-flex', alignItems: 'center', gap: '4px', fontSize: '0.75rem', cursor: 'pointer' }}>
                      <input
                        type="checkbox"
                        checked={provideState.includeProtoPackage}
                        data-testid="provide-include-package-checkbox"
                        onChange={(e) => st.setProvideState((s) => ({ ...s, includeProtoPackage: e.target.checked }))}
                      />
                      <span>包含 package 前缀</span>
                    </label>
                    <button
                      type="button"
                      className="code-btn code-btn--secondary code-btn--xs"
                      data-testid="btn-use-contract-service-name"
                      onClick={() =>
                        st.setProvideState((s) => ({
                          ...s,
                          form: { ...s.form, published_service_name: st.matchedContract!.service_name },
                        }))
                      }
                    >
                      沿用契约名 ({st.matchedContract.service_name})
                    </button>
                    {provideState.form.impl_key.trim() && (
                      <button
                        type="button"
                        className="code-btn code-btn--secondary code-btn--xs"
                        data-testid="btn-suggest-published-name"
                        onClick={() =>
                          st.setProvideState((s) => ({
                            ...s,
                            form: {
                              ...s.form,
                              published_service_name: buildSuggestedPublishedName(
                                st.matchedContract!.service_name,
                                s.form.impl_key,
                                s.includeProtoPackage
                              ),
                            },
                          }))
                        }
                      >
                        生成建议名 ({buildSuggestedPublishedName(st.matchedContract.service_name, provideState.form.impl_key, provideState.includeProtoPackage)})
                      </button>
                    )}
                  </div>
                </div>
                <input
                  type="text"
                  className="code-input code-font-mono"
                  data-testid="provide-published-service-name-input"
                  value={provideState.form.published_service_name}
                  onChange={(e) =>
                    st.setProvideState((s) => ({ ...s, form: { ...s.form, published_service_name: e.target.value } }))
                  }
                  placeholder={`留空则共享契约名 (${st.matchedContract.service_name})；或填如 ${buildSuggestedPublishedName(
                    st.matchedContract.service_name,
                    provideState.form.impl_key.trim() || 'DH',
                    provideState.includeProtoPackage
                  )}`}
                />
                <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: '8px', flexWrap: 'wrap' }}>
                  <span className="code-form-help">
                    默认推荐短名 <code>&lt;ServiceName&gt;-&lt;ImplKey&gt;</code> 以满足 CSG 63B 限制（ADR-34）。若填写独立发布名，平台将复用 LIB 契约{' '}
                    <code>{st.matchedContract.service_name}</code> 的解码模型，并豁免同进程 A-09 互斥校验；若留空则沿用契约名（受 A-09 约束）。
                  </span>
                  <span
                    className={`code-text-xs code-font-mono ${st.provideServiceNameTooLong ? 'code-color-danger' : 'code-color-muted'}`}
                    data-testid="provide-service-name-bytes"
                  >
                    {st.provideServiceNameBytes} / {MAX_RUNTIME_SERVICE_NAME_BYTES} B
                  </span>
                </div>
                {st.provideServiceNameTooLong && (
                  <span className="code-form-help code-color-danger" data-testid="provide-service-name-byte-error">
                    运行期发布服务名超出 63 字节上限，请取消 package 前缀或缩短实现标识。
                  </span>
                )}
              </div>
            </>
          )}

          <div className="code-form-item">
            <label className="code-form-label">默认 Diff 忽略字段路径:</label>
            <input
              type="text"
              className="code-input"
              value={provideState.form.diff_ignore_paths}
              onChange={(e) => st.setProvideState((s) => ({ ...s, form: { ...s.form, diff_ignore_paths: e.target.value } }))}
              placeholder="逗号分隔，如 header.timestamp, trace_id, meta[*].token"
            />
            <span className="code-form-help">在调用双跑一致性比对时，该服务将默认忽略比对上述字段路径</span>
          </div>

          <div className="code-form-item">
            <label style={{ display: 'inline-flex', alignItems: 'center', gap: '8px', cursor: 'pointer', fontSize: '0.85rem' }}>
              <input
                type="checkbox"
                checked={provideState.form.is_noise_service}
                onChange={(e) => st.setProvideState((s) => ({ ...s, form: { ...s.form, is_noise_service: e.target.checked } }))}
                data-testid="provide-is-noise-checkbox"
              />
              <span>标记为低关注/噪音服务（录制默认源头丢弃，调用链分析默认隐藏）</span>
            </label>
          </div>

          <div className="code-form-item">
            <label className="code-form-label">服务说明 / 接口职能:</label>
            <textarea
              className="code-input"
              rows={3}
              value={provideState.form.description}
              onChange={(e) => st.setProvideState((s) => ({ ...s, form: { ...s.form, description: e.target.value } }))}
              placeholder="说明此服务的核心职责与业务范畴..."
            />
          </div>
        </div>
      </Drawer>

      <Drawer
        open={dependDrawer.open}
        onClose={() => st.setDependDrawer((s) => ({ ...s, open: false }))}
        title={`添加服务依赖 [${selectedModule?.name || ''}]`}
        subtitle="声明当前功能模块在业务链路中需要调用或依赖的 Service 服务契约"
        width="md"
        footer={
          <div className="code-drawer-footer">
            <button
              type="button"
              className="code-btn code-btn--secondary"
              onClick={() => st.setDependDrawer((s) => ({ ...s, open: false }))}
              disabled={dependDrawer.submitting}
            >
              取消
            </button>
            <button
              type="button"
              className="code-btn code-btn--primary"
              onClick={() => void st.handleSubmitDepend()}
              disabled={
                dependDrawer.submitting ||
                (dependDrawer.type === 'INTERNAL' && !dependDrawer.form.service_id) ||
                (dependDrawer.type === 'EXTERNAL' &&
                  (!dependDrawer.form.external_system.trim() || !dependDrawer.form.external_service.trim()))
              }
            >
              {dependDrawer.submitting ? '保存中...' : '确认添加依赖'}
            </button>
          </div>
        }
      >
        <div className="code-form">
          <div className="code-form-item">
            <label className="code-form-label">依赖服务来源类型 *:</label>
            <div className="code-type-selector-tabs">
              <button
                type="button"
                className={`code-type-selector-tab ${dependDrawer.type === 'INTERNAL' ? 'code-type-selector-tab--active' : ''}`}
                onClick={() => st.setDependDrawer((s) => ({ ...s, type: 'INTERNAL' }))}
              >
                <Cpu size={14} style={{ marginRight: '0.35rem' }} />
                平台内部已有 FM 服务
              </button>
              <button
                type="button"
                className={`code-type-selector-tab ${dependDrawer.type === 'EXTERNAL' ? 'code-type-selector-tab--active' : ''}`}
                onClick={() => st.setDependDrawer((s) => ({ ...s, type: 'EXTERNAL' }))}
              >
                <Globe size={14} style={{ marginRight: '0.35rem' }} />
                外部第三方系统服务
              </button>
            </div>
          </div>

          {dependDrawer.type === 'INTERNAL' ? (
            <div className="code-form-item">
              <label className="code-form-label">选择目标服务 (从平台可用服务中选择) *:</label>
              {dependDrawer.loadingAvailable ? (
                <div className="code-color-muted code-text-sm">正在加载全平台可用服务...</div>
              ) : (
                <select
                  className="code-select"
                  value={dependDrawer.form.service_id}
                  onChange={(e) => st.setDependDrawer((s) => ({ ...s, form: { ...s.form, service_id: e.target.value } }))}
                >
                  <option value="">-- 请选择被依赖的目标 Service --</option>
                  {dependDrawer.availableServices.map((item) => (
                    <option key={item.service_id} value={item.service_id}>
                      {item.service_name}
                      {item.impl_key ? ` [分支: ${item.impl_key}]` : ''}
                      {item.is_multi_impl ? ' [多实现契约]' : ''}
                      {' '}(供给方: {item.module_name} [{item.module_code}] / 子系统: {item.subsystem_name})
                    </option>
                  ))}
                </select>
              )}
              {selectedAvailableService?.contract_id && (
                <div className="code-form-item" data-testid="depend-mode-selector" style={{ marginTop: '0.75rem' }}>
                  <label className="code-form-label">多实现契约依赖模式 *:</label>
                  <div className="code-type-selector-tabs">
                    <button
                      type="button"
                      className={`code-type-selector-tab ${dependDrawer.form.depend_mode === 'DISPATCH' ? 'code-type-selector-tab--active' : ''}`}
                      onClick={() => st.setDependDrawer((s) => ({ ...s, form: { ...s.form, depend_mode: 'DISPATCH' } }))}
                    >
                      DISPATCH 动态分发 (推荐)
                    </button>
                    <button
                      type="button"
                      className={`code-type-selector-tab ${dependDrawer.form.depend_mode === 'SPECIFIC' ? 'code-type-selector-tab--active' : ''}`}
                      onClick={() => st.setDependDrawer((s) => ({ ...s, form: { ...s.form, depend_mode: 'SPECIFIC' } }))}
                    >
                      SPECIFIC 固定具体 FM
                    </button>
                  </div>
                  <span className="code-form-help">
                    DISPATCH 模式下，依赖基于公共 IDL 契约，由主控或 Agent 在运行时依据请求报文 DstTag 或调用端点自动路由至具体下游。
                  </span>
                </div>
              )}
              {dependDrawer.availableServices.length === 0 && !dependDrawer.loadingAvailable && (
                <span className="code-form-help code-color-warning">
                  当前平台暂无其他模块声明的对外服务，请先在供给方 FM 中声明 Service 契约。
                </span>
              )}
            </div>
          ) : (
            <>
              <div className="code-form-item">
                <label className="code-form-label">外部系统标识 / 名称 *:</label>
                <input
                  type="text"
                  className="code-input"
                  value={dependDrawer.form.external_system}
                  onChange={(e) => st.setDependDrawer((s) => ({ ...s, form: { ...s.form, external_system: e.target.value } }))}
                  placeholder="如 AlipayPaymentGateway, LegacyCRM, SMSPlatform"
                />
                <span className="code-form-help">表示未在架构中心纳管但业务依赖的外部第三方子系统</span>
              </div>
              <div className="code-form-item">
                <label className="code-form-label">外部服务名称 (external_service) *:</label>
                <input
                  type="text"
                  className="code-input"
                  value={dependDrawer.form.external_service}
                  onChange={(e) => st.setDependDrawer((s) => ({ ...s, form: { ...s.form, external_service: e.target.value } }))}
                  placeholder="如 alipay.trade.v1.TradeService"
                />
              </div>
            </>
          )}

          <div className="code-form-item">
            <label className="code-form-label">调用说明 / 业务依赖目的:</label>
            <input
              type="text"
              className="code-input"
              value={dependDrawer.form.description}
              onChange={(e) => st.setDependDrawer((s) => ({ ...s, form: { ...s.form, description: e.target.value } }))}
              placeholder="如 订单下单扣库存前调用此服务进行余额校验..."
            />
          </div>
        </div>
      </Drawer>

      <Drawer
        open={processDrawer.open}
        onClose={() => st.setProcessDrawer((s) => ({ ...s, open: false }))}
        title={`N:M 物理进程绑定 [${selectedModule?.name || ''}]`}
        subtitle="勾选一个或多个标准架构进程与该功能模块建立 N:M 运行时承载关联"
        width="md"
        footer={
          <div className="code-drawer-footer">
            <button
              type="button"
              className="code-btn code-btn--secondary"
              onClick={() => st.setProcessDrawer((s) => ({ ...s, open: false }))}
              disabled={processDrawer.submitting}
            >
              取消
            </button>
            <button
              type="button"
              className="code-btn code-btn--primary"
              onClick={() => void st.handleSubmitBindProcess()}
              disabled={processDrawer.submitting || processDrawer.selectedIds.length === 0}
              data-testid="submit-nm-binding-btn"
            >
              {processDrawer.submitting ? '绑定中...' : `确认绑定 (${processDrawer.selectedIds.length})`}
            </button>
          </div>
        }
      >
        <div className="code-form">
          <div className="code-form-item">
            <label className="code-form-label">选择待关联的标准架构物理进程（可多选）:</label>
            <div style={{ display: 'flex', flexDirection: 'column', gap: '0.45rem', maxHeight: '360px', overflowY: 'auto' }}>
              {unboundArchProcesses.map((ap) => {
                const apIdStr = String(ap.id);
                const checked = processDrawer.selectedIds.includes(apIdStr);
                return (
                  <label
                    key={ap.id}
                    style={{
                      display: 'flex',
                      alignItems: 'center',
                      justifyContent: 'space-between',
                      padding: '0.5rem 0.7rem',
                      borderRadius: 'var(--radius-sm, 6px)',
                      border: `1px solid ${checked ? 'var(--color-primary)' : 'var(--color-border-primary)'}`,
                      cursor: 'pointer',
                    }}
                  >
                    <span style={{ display: 'flex', alignItems: 'center', gap: '0.5rem' }}>
                      <input
                        type="checkbox"
                        checked={checked}
                        onChange={() =>
                          st.setProcessDrawer((s) => ({
                            ...s,
                            selectedIds: s.selectedIds.includes(apIdStr)
                              ? s.selectedIds.filter((id) => id !== apIdStr)
                              : [...s.selectedIds, apIdStr],
                          }))
                        }
                      />
                      <strong>{ap.name}</strong>
                      <span className="code-font-mono code-text-xs code-color-muted">{ap.code}</span>
                    </span>
                    <span className="code-badge code-badge--secondary">
                      {ap.default_listen_port > 0 ? `:${ap.default_listen_port}` : '纯客户端'}
                    </span>
                  </label>
                );
              })}
              {unboundArchProcesses.length === 0 && (
                <div className="code-empty-pane code-p-sm">
                  暂无可新增绑定的标准物理进程（请先在「物理架构」中创建或纳管）。
                </div>
              )}
            </div>
            <span className="code-form-help">
              模块与标准物理进程支持 N:M 绑定；若两个模块共享同一标准进程，拓扑调用边将识别为进程内/混合调用。
            </span>
          </div>
        </div>
      </Drawer>

      <Drawer
        open={contractDrawer.open}
        onClose={() => st.setContractDrawer((s) => ({ ...s, open: false }))}
        title={`登记多实现服务契约 [${selectedModule?.name || ''}]`}
        subtitle="在接口契约库中定义多实现 Service 契约，供多个具体功能模块以不同 impl_key 分别实现"
        width="md"
        footer={
          <div className="code-drawer-footer">
            <button
              type="button"
              className="code-btn code-btn--secondary"
              onClick={() => st.setContractDrawer((s) => ({ ...s, open: false }))}
              disabled={contractDrawer.submitting}
            >
              取消
            </button>
            <button
              type="button"
              className="code-btn code-btn--primary"
              data-testid="submit-contract-btn"
              onClick={() => void st.handleSubmitContract()}
              disabled={contractDrawer.submitting || !contractDrawer.form.service_name.trim() || st.isContractClaimConflict}
            >
              {contractDrawer.submitting ? '保存中...' : '确认登记'}
            </button>
          </div>
        }
      >
        <div className="code-form">
          <ProtoServiceSelectorField
            intent="CONTRACT"
            mode={contractDrawer.mode}
            onModeChange={(mode) => st.setContractDrawer((s) => ({ ...s, mode }))}
            serviceName={contractDrawer.form.service_name}
            onServiceNameChange={(name) => st.setContractDrawer((s) => ({ ...s, form: { ...s.form, service_name: name } }))}
            claimableServices={st.claimableServices}
            loadingClaimable={st.loadingClaimable}
            allContracts={st.allContracts}
            testIdPrefix="contract"
          />
          <div className="code-form-item">
            <label className="code-form-label">分支标识说明 (impl_key_label):</label>
            <input
              type="text"
              className="code-input"
              data-testid="contract-impl-key-label-input"
              value={contractDrawer.form.impl_key_label}
              onChange={(e) => st.setContractDrawer((s) => ({ ...s, form: { ...s.form, impl_key_label: e.target.value } }))}
              placeholder="如 渠道标识 (alipay/wechat/unionpay)、账户类型 (personal/enterprise)"
            />
            <span className="code-form-help">说明该契约由各业务模块实现时的分支语义</span>
          </div>
          <div className="code-form-item">
            <label className="code-form-label">契约职责说明:</label>
            <textarea
              className="code-input"
              rows={3}
              value={contractDrawer.form.description}
              onChange={(e) => st.setContractDrawer((s) => ({ ...s, form: { ...s.form, description: e.target.value } }))}
              placeholder="描述该通用服务契约的标准输入输出及业务目标..."
            />
          </div>
        </div>
      </Drawer>
    </>
  );
};

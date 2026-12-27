import React from 'react';
import { Plus, Server, Unlink } from 'lucide-react';
import { ModuleLink } from '../../../components/ModuleLink';
import type {
  BindingRecommendationsResponseDTO,
  Module,
  ModuleProcessBindingDTO,
} from '../../../types';
import type { ModuleDetailTabKey } from '../ModuleContractDetailPane';

interface ModuleGovernanceTabsProps {
  activeTab: ModuleDetailTabKey;
  selectedModule: Module;
  isAdmin: boolean;
  isContractLib: boolean;
  effectiveBindings: ModuleProcessBindingDTO[];
  loadingBindings: boolean;
  recommendations: BindingRecommendationsResponseDTO | null;
  loadingRecs: boolean;
  selectedRecKeys: Set<string>;
  recBusy: boolean;
  onViewArchProcess?: (archProcessId: string | number) => void;
  onOpenBindProcessDrawer: () => void;
  onDeleteBinding: (bindingId: number) => void;
  onToggleRecKey: (recKey: string) => void;
  onConfirmSelectedRecs: () => void;
  onIgnoreSelectedRecs: (keys?: string[]) => void;
}

export const ModuleGovernanceTabs: React.FC<ModuleGovernanceTabsProps> = ({
  activeTab,
  selectedModule,
  isAdmin,
  isContractLib,
  effectiveBindings,
  loadingBindings,
  recommendations,
  loadingRecs,
  selectedRecKeys,
  recBusy,
  onViewArchProcess,
  onOpenBindProcessDrawer,
  onDeleteBinding,
  onToggleRecKey,
  onConfirmSelectedRecs,
  onIgnoreSelectedRecs,
}) => {
  if (activeTab === 'bindings') {
    return (
      <div className="code-service-section" data-testid="module-nm-bindings-tab">
        <div className="code-service-section-header">
          <div className="code-service-section-title-wrap">
            <div className="code-service-section-title-row">
              <h4 className="code-service-section-title">N:M 物理进程绑定列表</h4>
              <span className="code-badge code-badge--info">{effectiveBindings.length} 条绑定</span>
            </div>
            <p className="code-service-section-desc">
              支持同进程承载多模块（合并进程部署）与单模块部署至多标准进程（多实例/多区域部署）。CONTRACT_LIB 不可绑定物理进程。
            </p>
          </div>
          {isAdmin && !isContractLib && (
            <button type="button" className="code-btn code-btn--primary code-btn--xs" onClick={onOpenBindProcessDrawer}>
              <Plus size={13} /> 新增进程绑定
            </button>
          )}
        </div>

        {isContractLib ? (
          <div className="code-empty-pane code-p-md">
            接口契约库 (CONTRACT_LIB) 仅定义抽象契约，不允许绑定物理进程。
          </div>
        ) : (
          <div className="code-table-wrapper">
            <table className="code-table">
              <thead>
                <tr>
                  <th>标准物理进程</th>
                  <th>绑定来源</th>
                  <th>置信度</th>
                  <th>证据提示</th>
                  <th>生命周期</th>
                  {isAdmin && <th>操作</th>}
                </tr>
              </thead>
              <tbody>
                {loadingBindings ? (
                  <tr>
                    <td colSpan={isAdmin ? 6 : 5} className="code-table-empty">正在加载 N:M 物理绑定...</td>
                  </tr>
                ) : effectiveBindings.length === 0 ? (
                  <tr>
                    <td colSpan={isAdmin ? 6 : 5} className="code-table-empty">暂无标准物理进程绑定</td>
                  </tr>
                ) : (
                  effectiveBindings.map((b) => (
                    <tr key={b.id}>
                      <td>
                        <button type="button" className="code-process-link" onClick={() => onViewArchProcess?.(b.arch_process_id)}>
                          <Server size={13} /> {b.arch_process_name} ({b.arch_process_code})
                        </button>
                      </td>
                      <td>
                        <span className="code-badge code-badge--secondary">{b.binding_source}</span>
                      </td>
                      <td>
                        <span className={`code-badge ${b.confidence === 'HIGH' ? 'code-badge--success' : 'code-badge--warning'}`}>
                          {b.confidence || '-'}
                        </span>
                      </td>
                      <td className="code-font-mono code-text-xs">{b.artifact_hint || '-'}</td>
                      <td>{b.arch_process_lifecycle || '-'}</td>
                      {isAdmin && (
                        <td>
                          <button type="button" className="code-btn code-btn--danger code-btn--xs" onClick={() => onDeleteBinding(b.id)}>
                            <Unlink size={11} /> 解绑
                          </button>
                        </td>
                      )}
                    </tr>
                  ))
                )}
              </tbody>
            </table>
          </div>
        )}
      </div>
    );
  }

  if (activeTab === 'recommendations') {
    return (
      <div className="code-service-section" data-testid="module-recommendations-tab">
        <div className="code-service-section-header">
          <div className="code-service-section-title-wrap">
            <div className="code-service-section-title-row">
              <h4 className="code-service-section-title">三通道智能绑定与服务认领推荐</h4>
              <span className="code-badge code-badge--info">
                高置信 {recommendations?.high_confidence_count ?? 0} / 总计 {recommendations?.total_count ?? 0}
              </span>
            </div>
            <p className="code-service-section-desc">
              综合构建产物匹配、Agent `.so` 内存映射采样与 Proto 接口闭环推导生成的候选关联（纯只读建议，须人工点击确认后落库）。
            </p>
          </div>
          {isAdmin && selectedRecKeys.size > 0 && (
            <div style={{ display: 'flex', gap: '0.4rem' }}>
              <button
                type="button"
                className="code-btn code-btn--primary code-btn--xs"
                disabled={recBusy}
                onClick={onConfirmSelectedRecs}
                data-testid="module-confirm-recs-btn"
              >
                确认所选 ({selectedRecKeys.size})
              </button>
              <button
                type="button"
                className="code-btn code-btn--secondary code-btn--xs"
                disabled={recBusy}
                onClick={() => onIgnoreSelectedRecs()}
                data-testid="module-ignore-recs-btn"
              >
                忽略所选
              </button>
            </div>
          )}
        </div>

        {loadingRecs ? (
          <div className="code-empty-pane code-p-md">正在计算推荐关联...</div>
        ) : !recommendations || recommendations.total_count === 0 ? (
          <div className="code-empty-pane code-p-md">当前模块暂无待确认的绑定或认领推荐</div>
        ) : (
          <div style={{ display: 'flex', flexDirection: 'column', gap: '0.6rem' }}>
            {(recommendations.process_module_recs || []).map((rec) => (
              <div
                key={rec.rec_key}
                style={{
                  display: 'flex',
                  alignItems: 'center',
                  justifyContent: 'space-between',
                  padding: '0.6rem 0.75rem',
                  border: '1px solid var(--color-border-primary)',
                  borderRadius: 'var(--radius-sm, 6px)',
                  gap: '0.75rem',
                }}
              >
                <div style={{ display: 'flex', alignItems: 'center', gap: '0.6rem', minWidth: 0 }}>
                  <input type="checkbox" checked={selectedRecKeys.has(rec.rec_key)} onChange={() => onToggleRecKey(rec.rec_key)} />
                  <div>
                    <div style={{ display: 'flex', alignItems: 'center', gap: '0.4rem', flexWrap: 'wrap' }}>
                      <strong>绑定进程: {rec.arch_process_name} ({rec.arch_process_code})</strong>
                      <span className="code-badge code-badge--secondary">{rec.binding_source}</span>
                      <span className={`code-badge ${rec.confidence === 'HIGH' ? 'code-badge--success' : 'code-badge--warning'}`}>
                        {rec.confidence}
                      </span>
                    </div>
                    <div className="code-text-xs code-color-muted">{rec.evidence || rec.artifact_hint}</div>
                  </div>
                </div>
                {isAdmin && (
                  <button
                    type="button"
                    className="code-btn code-btn--secondary code-btn--xs"
                    disabled={recBusy}
                    onClick={() => onIgnoreSelectedRecs([rec.rec_key])}
                  >
                    忽略
                  </button>
                )}
              </div>
            ))}
            {(recommendations.service_claim_recs || []).map((rec) => (
              <div
                key={rec.rec_key}
                style={{
                  display: 'flex',
                  alignItems: 'center',
                  justifyContent: 'space-between',
                  padding: '0.6rem 0.75rem',
                  border: '1px solid var(--color-border-primary)',
                  borderRadius: 'var(--radius-sm, 6px)',
                  gap: '0.75rem',
                }}
              >
                <div style={{ display: 'flex', alignItems: 'center', gap: '0.6rem', minWidth: 0 }}>
                  <input type="checkbox" checked={selectedRecKeys.has(rec.rec_key)} onChange={() => onToggleRecKey(rec.rec_key)} />
                  <div>
                    <div style={{ display: 'flex', alignItems: 'center', gap: '0.4rem', flexWrap: 'wrap' }}>
                      <strong>认领服务: {rec.service_name}</strong>
                      <span className="code-badge code-badge--secondary">{rec.binding_source}</span>
                      <span className={`code-badge ${rec.confidence === 'HIGH' ? 'code-badge--success' : 'code-badge--warning'}`}>
                        {rec.confidence}
                      </span>
                    </div>
                    <div className="code-text-xs code-color-muted">{rec.evidence || rec.artifact_hint}</div>
                  </div>
                </div>
                {isAdmin && (
                  <button
                    type="button"
                    className="code-btn code-btn--secondary code-btn--xs"
                    disabled={recBusy}
                    onClick={() => onIgnoreSelectedRecs([rec.rec_key])}
                  >
                    忽略
                  </button>
                )}
              </div>
            ))}
          </div>
        )}
      </div>
    );
  }

  if (activeTab === 'docs') {
    return (
      <div className="code-service-section" data-testid="module-docs-tab">
        <div className="code-service-section-header">
          <div className="code-service-section-title-wrap">
            <div className="code-service-section-title-row">
              <h4 className="code-service-section-title">关联代码仓与契约文档跳转</h4>
            </div>
            <p className="code-service-section-desc">
              基于 CodeBench 逻辑模块仓库目录与功能编码，快速穿透至契约参考文档、契约认领目录与架构拓扑视图。
            </p>
          </div>
        </div>
        <div className="code-module-form-field-list" style={{ marginBottom: '1rem' }}>
          <div className="code-module-form-field">
            <span className="code-module-form-field__label">关联代码仓 ID:</span>
            <span className="code-module-form-field__val">{selectedModule.repo_id ?? '-'}</span>
          </div>
          <div className="code-module-form-field">
            <span className="code-module-form-field__label">代码子目录:</span>
            <span className="code-module-form-field__val code-font-mono">{selectedModule.subdirectory || '-'}</span>
          </div>
          <div className="code-module-form-field">
            <span className="code-module-form-field__label">构建产物特征:</span>
            <span className="code-module-form-field__val code-font-mono">{selectedModule.artifacts || '-'}</span>
          </div>
          <div className="code-module-form-field">
            <span className="code-module-form-field__label">FD 需求/设计编码:</span>
            <span className="code-module-form-field__val code-font-mono">{selectedModule.fd_code || '-'}</span>
          </div>
        </div>
        <div style={{ display: 'flex', flexWrap: 'wrap', gap: '0.6rem' }}>
          <ModuleLink to={`/proto-docs?search=${encodeURIComponent(selectedModule.code)}`} className="code-btn code-btn--secondary code-btn--sm">
            查看 Proto 参考文档
          </ModuleLink>
          <ModuleLink to={`/proto-catalog?search=${encodeURIComponent(selectedModule.code)}`} className="code-btn code-btn--secondary code-btn--sm">
            查看契约目录
          </ModuleLink>
          <ModuleLink to={`/topology?topo_focus=mod_${selectedModule.id}`} className="code-btn code-btn--primary code-btn--sm">
            在全景拓扑中聚焦此模块
          </ModuleLink>
        </div>
      </div>
    );
  }

  return null;
};

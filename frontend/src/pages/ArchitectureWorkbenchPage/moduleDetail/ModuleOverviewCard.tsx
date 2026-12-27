import React from 'react';
import {
  AlertTriangle,
  CheckCircle2,
  FileCode,
  Layers,
  Link2,
  Server,
  SlidersHorizontal,
  X,
} from 'lucide-react';
import { ModuleLink } from '../../../components/ModuleLink';
import type {
  FunctionalGroupTreeNode,
  Module,
  ModuleProcessBindingDTO,
  Subsystem,
} from '../../../types';

interface ModuleOverviewCardProps {
  selectedModule: Module;
  isContractLib: boolean;
  isAdmin: boolean;
  effectiveBindings: ModuleProcessBindingDTO[];
  currentSubsystem?: Subsystem | null;
  currentGroup?: FunctionalGroupTreeNode | null;
  onEditProfile?: (mod: Module) => void;
  onViewArchProcess?: (archProcessId: string | number) => void;
  onOpenBindProcessDrawer: () => void;
  onDeleteBinding: (bindingId: number) => void;
}

export const ModuleOverviewCard: React.FC<ModuleOverviewCardProps> = ({
  selectedModule,
  isContractLib,
  isAdmin,
  effectiveBindings,
  currentSubsystem,
  currentGroup,
  onEditProfile,
  onViewArchProcess,
  onOpenBindProcessDrawer,
  onDeleteBinding,
}) => (
  <div className="code-module-form-card">
    <div className="code-module-form-header">
      <div className="code-module-form-title-group">
        <div className="code-module-form-title-row">
          <h3 className="code-module-form-title">{selectedModule.name}</h3>
          <span className="code-badge code-badge--info code-font-mono">{selectedModule.code}</span>
          {isContractLib ? (
            <span
              className="code-badge code-badge--primary"
              data-testid="module-kind-badge"
              title="接口契约库：仅定义 .pb 契约，供跨进程业务模块多实现"
            >
              «interface» 接口契约库
            </span>
          ) : effectiveBindings.length > 0 || selectedModule.process ? (
            <span className="code-badge code-badge--success" title="该功能模块已关联标准物理进程">
              <CheckCircle2 size={12} style={{ marginRight: '0.25rem' }} />
              已装载物理进程 ({effectiveBindings.length || 1})
            </span>
          ) : (
            <span className="code-badge code-badge--secondary" title="未关联物理进程，处于逻辑定义阶段">
              <AlertTriangle size={12} style={{ marginRight: '0.25rem' }} />
              未装载进程 (逻辑定义)
            </span>
          )}
        </div>
        <p className="code-module-form-desc">{selectedModule.description || '暂无模块描述信息'}</p>
      </div>

      {isAdmin && onEditProfile && (
        <div className="code-module-form-actions">
          <button
            type="button"
            className="code-btn code-btn--secondary code-btn--xs"
            onClick={() => onEditProfile(selectedModule)}
            data-testid="edit-module-profile-btn"
          >
            <SlidersHorizontal size={12} /> 配置契约属性
          </button>
        </div>
      )}
    </div>

    <div className="code-module-form-sections">
      <div className="code-module-form-section" data-testid="codebench-readonly-metadata">
        <div className="code-module-form-section-header">
          <div className="code-module-form-section-title">
            <Layers size={15} style={{ color: 'var(--color-primary)' }} />
            逻辑架构元数据 (CodeBench 只读)
          </div>
          <span className="code-text-xs code-color-muted">
            {selectedModule.layer_level ? `L${selectedModule.layer_level}` : '继承子系统层级'}
          </span>
        </div>

        <div className="code-module-form-field-list">
          <div className="code-module-form-field">
            <span className="code-module-form-field__label">模块名称:</span>
            <span className="code-module-form-field__val" style={{ fontWeight: 600 }}>
              {selectedModule.name}
            </span>
          </div>
          <div className="code-module-form-field">
            <span className="code-module-form-field__label">模块编码:</span>
            <span className="code-module-form-field__val code-font-mono code-color-primary">
              {selectedModule.code}
            </span>
          </div>
          <div className="code-module-form-field">
            <span className="code-module-form-field__label">所属子系统:</span>
            <span className="code-module-form-field__val">
              {currentSubsystem?.name || selectedModule.subsystem?.name || '-'}
            </span>
          </div>
          <div className="code-module-form-field">
            <span className="code-module-form-field__label">功能组路径:</span>
            <span className="code-module-form-field__val">
              {currentGroup?.path || currentGroup?.name || selectedModule.group?.name || '直挂子系统'}
            </span>
          </div>
          <div className="code-module-form-field">
            <span className="code-module-form-field__label">模块负责人:</span>
            <span className="code-module-form-field__val">
              {selectedModule.owner_name || '平台管理员'}
              {selectedModule.related_developers && selectedModule.related_developers.length > 0
                ? ` · 协同研发 ${selectedModule.related_developers.length} 人`
                : ''}
            </span>
          </div>
          {(selectedModule.subdirectory || selectedModule.artifacts || selectedModule.fd_code) && (
            <div className="code-module-form-field">
              <span className="code-module-form-field__label">构建/目录线索:</span>
              <span className="code-module-form-field__val code-font-mono code-text-xs">
                {[
                  selectedModule.subdirectory ? `dir:${selectedModule.subdirectory}` : '',
                  selectedModule.artifacts ? `bin:${selectedModule.artifacts}` : '',
                  selectedModule.fd_code ? `FD:${selectedModule.fd_code}` : '',
                ]
                  .filter(Boolean)
                  .join(' | ')}
              </span>
            </div>
          )}
        </div>
      </div>

      {isContractLib ? (
        <div className="code-module-form-section" data-testid="contract-lib-info-section">
          <div className="code-module-form-section-header">
            <div className="code-module-form-section-title">
              <FileCode size={15} style={{ color: 'var(--color-primary)' }} />
              接口契约库特性 (CONTRACT_LIB)
            </div>
          </div>
          <div className="code-module-form-field-list">
            <div className="code-module-form-field">
              <span className="code-module-form-field__label">契约模式:</span>
              <span className="code-module-form-field__val">
                <span className="code-badge code-badge--info">«interface» 共享 IDL 契约库</span>
              </span>
            </div>
            <div className="code-module-form-field">
              <span className="code-module-form-field__label">装载特性:</span>
              <span className="code-module-form-field__val code-color-muted">
                不绑定特定宿主进程。契约由具体业务模块在各自互斥进程中实现落地。
              </span>
            </div>
          </div>
        </div>
      ) : (
        <div className="code-module-form-section" data-testid="nm-process-binding-summary">
          <div className="code-module-form-section-header">
            <div className="code-module-form-section-title">
              <Server size={15} style={{ color: 'var(--color-primary)' }} />
              物理进程装配全貌 (N:M)
            </div>
            {isAdmin && (
              <div style={{ display: 'flex', alignItems: 'center', gap: '0.4rem' }}>
                <button
                  type="button"
                  className="code-btn code-btn--primary code-btn--xs"
                  onClick={onOpenBindProcessDrawer}
                  data-testid="open-bind-process-drawer-btn"
                  title="将此功能模块绑定到一个或多个标准架构进程"
                >
                  <Link2 size={11} /> 绑定标准进程
                </button>
              </div>
            )}
          </div>

          <div className="code-module-form-field-list">
            <div className="code-module-form-field">
              <span className="code-module-form-field__label">标准架构进程:</span>
              <span className="code-module-form-field__val">
                {effectiveBindings.length > 0 ? (
                  <div style={{ display: 'flex', flexWrap: 'wrap', gap: '0.4rem' }}>
                    {effectiveBindings.map((b) => (
                      <span
                        key={b.id}
                        className="code-badge code-badge--info"
                        style={{ display: 'inline-flex', alignItems: 'center', gap: '4px' }}
                        data-testid={`bound-process-chip-${b.arch_process_id}`}
                      >
                        <button
                          type="button"
                          className="code-btn-text"
                          onClick={() => onViewArchProcess?.(b.arch_process_id)}
                          title="定位至物理进程蓝图"
                          style={{ fontWeight: 600 }}
                        >
                          {b.arch_process_name} ({b.arch_process_code})
                        </button>
                        <span className="code-text-xs code-color-muted">[{b.binding_source}]</span>
                        {isAdmin && (
                          <button
                            type="button"
                            className="code-btn-text"
                            onClick={() => onDeleteBinding(b.id)}
                            title="解除该物理进程绑定"
                            data-testid={`unbind-binding-chip-${b.id}`}
                          >
                            <X size={11} />
                          </button>
                        )}
                      </span>
                    ))}
                  </div>
                ) : selectedModule.arch_process ? (
                  <div style={{ display: 'flex', alignItems: 'center', gap: '0.5rem' }}>
                    <span className="code-font-mono" style={{ fontWeight: 600, color: 'var(--color-primary)' }}>
                      {selectedModule.arch_process.name} ({selectedModule.arch_process.code}
                      {selectedModule.arch_process.default_listen_port
                        ? `:${selectedModule.arch_process.default_listen_port}`
                        : ''}
                      )
                    </span>
                    <button
                      type="button"
                      className="code-btn code-btn--secondary code-btn--xs"
                      onClick={() =>
                        onViewArchProcess?.(selectedModule.arch_process?.id || selectedModule.arch_process_id!)
                      }
                      data-testid="goto-arch-process-btn"
                    >
                      查看物理进程树
                    </button>
                  </div>
                ) : (
                  <span className="code-color-muted">未绑定标准架构进程</span>
                )}
              </span>
            </div>

            {selectedModule.process && (
              <div className="code-module-form-field">
                <span className="code-module-form-field__label">承载进程实例:</span>
                <span className="code-module-form-field__val">
                  <ModuleLink
                    to={`/agents?scope=${selectedModule.process.agent?.scope || 'PRIVATE'}&agent_id=${selectedModule.process.agent_id || selectedModule.process.agent?.id || ''}&process_id=${selectedModule.process.id}`}
                    className="code-process-link code-badge-link"
                    data-testid="link-process-bloodline"
                  >
                    <Server size={14} />
                    {selectedModule.process.name}
                  </ModuleLink>
                  <span className="code-badge code-badge--info" style={{ marginLeft: 6 }}>
                    {selectedModule.process.listen_port > 0 ? `Port: ${selectedModule.process.listen_port}` : '纯客户端'}
                  </span>
                </span>
              </div>
            )}

            <div className="code-module-form-field">
              <span className="code-module-form-field__label">绑定总数:</span>
              <span className="code-module-form-field__val">
                {effectiveBindings.length > 0
                  ? `共绑定 ${effectiveBindings.length} 个标准物理进程 (支持 1:N 多宿主部署)`
                  : selectedModule.process
                  ? '兼容挂载 1 个运行期进程'
                  : '尚未绑定（可点击右上角绑定或从「智能推荐」确认）'}
              </span>
            </div>
          </div>
        </div>
      )}
    </div>
  </div>
);

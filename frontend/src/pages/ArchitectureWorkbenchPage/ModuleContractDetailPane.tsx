import React from 'react';
import './ModuleContractDetailPane.css';
import { AlertTriangle, BookOpen, ChevronRight, Cpu, Layers, Sparkles } from 'lucide-react';
import type {
  ArchProcess,
  FunctionalGroupTreeNode,
  Module,
  ModuleDependency,
  ModuleProcessBindingDTO,
  ModuleService,
  Process,
  Subsystem,
} from '../../types';
import { useModuleContractDetail } from './moduleDetail/useModuleContractDetail';
import { ModuleOverviewCard } from './moduleDetail/ModuleOverviewCard';
import { ModuleGovernanceTabs } from './moduleDetail/ModuleGovernanceTabs';
import { ContractLibServicesTab } from './moduleDetail/ContractLibServicesTab';
import { ModuleServicesDualTables } from './moduleDetail/ModuleServicesDualTables';
import { ModuleContractDrawers } from './moduleDetail/ModuleContractDrawers';
import { ModuleContractModals } from './moduleDetail/ModuleContractModals';

export type ModuleDetailTabKey = 'services' | 'bindings' | 'recommendations' | 'docs';

export interface ModuleContractDetailPaneProps {
  modules?: Module[];
  selectedModuleId?: string;
  onSelectModule: (id: string) => void;
  selectedModule: Module | null;
  services: ModuleService[];
  dependencies: ModuleDependency[];
  allProcesses: Process[];
  archProcesses?: ArchProcess[];
  bindings?: ModuleProcessBindingDTO[];
  isAdmin: boolean;
  currentSubsystem?: Subsystem | null;
  currentGroup?: FunctionalGroupTreeNode | null;
  onCreateModule?: () => void;
  onEditModule?: (mod: Module) => void;
  onDeleteModule?: (id: string) => void;
  onEditProfile?: (mod: Module) => void;
  onViewProcess?: (processId: string) => void;
  onViewArchProcess?: (archProcessId: string | number) => void;
  onCreateService: (data: {
    service_name: string;
    contract_id?: string | number | null;
    impl_key?: string | null;
    diff_ignore_paths?: string[];
    is_noise_service?: boolean;
    description?: string;
  }) => Promise<void>;
  onUpdateServiceIgnorePaths: (serviceId: string, paths: string[]) => Promise<void>;
  onToggleServiceNoise?: (svc: ModuleService) => Promise<void>;
  onDeleteService: (serviceId: string) => Promise<void>;
  onCreateDependency: (data: {
    is_external: boolean;
    external_system?: string;
    external_service?: string;
    service_id?: string;
    contract_id?: string | number;
    description?: string;
  }) => Promise<void>;
  onDeleteDependency: (depId: string) => Promise<void>;
  onBindProcess?: (moduleId: string, processId: string | null) => Promise<void>;
  onBindingChanged?: () => Promise<void> | void;
  onRefreshModuleData?: () => Promise<void> | void;
}

export const ModuleContractDetailPane: React.FC<ModuleContractDetailPaneProps> = (props) => {
  const {
    modules,
    onSelectModule,
    selectedModule,
    services,
    dependencies,
    isAdmin,
    currentSubsystem,
    currentGroup,
    onEditProfile,
    onViewProcess,
    onViewArchProcess,
    onToggleServiceNoise,
    onDeleteDependency,
  } = props;

  const st = useModuleContractDetail(props);

  return (
    <div className="code-module-pane" data-testid="module-contract-detail-pane">
      <div className="code-module-breadcrumb-bar">
        <div className="code-module-breadcrumb">
          <span className="code-module-breadcrumb__item">架构根节点</span>
          {(currentSubsystem || selectedModule?.subsystem) && (
            <>
              <ChevronRight size={13} className="code-module-breadcrumb__sep" />
              <span className="code-module-breadcrumb__item">
                {currentSubsystem?.name || selectedModule?.subsystem?.name}
              </span>
            </>
          )}
          {(currentGroup || selectedModule?.group) && (
            <>
              <ChevronRight size={13} className="code-module-breadcrumb__sep" />
              <span className={`code-module-breadcrumb__item ${!selectedModule ? 'code-module-breadcrumb__item--current' : ''}`}>
                {currentGroup?.name || selectedModule?.group?.name}
              </span>
            </>
          )}
          {selectedModule && (
            <>
              <ChevronRight size={13} className="code-module-breadcrumb__sep" />
              <span className="code-module-breadcrumb__item code-module-breadcrumb__item--current">
                {selectedModule.name}
              </span>
            </>
          )}
        </div>

        <span className="code-badge code-badge--secondary" title="逻辑模块元数据由 CodeBench 平台统一维护">
          CodeBench 只读真值
        </span>
      </div>

      {selectedModule ? (
        <div className="code-module-pane__body" style={{ display: 'flex', flexDirection: 'column', gap: '1.25rem' }}>
          {selectedModule.status === 'DETACHED' && (
            <div
              className="code-alert-banner code-alert-banner--warning"
              data-testid="module-detached-banner"
              style={{ padding: '0.65rem 0.9rem', fontSize: '0.82rem' }}
            >
              <AlertTriangle size={15} />
              <span>该模块在 CodeBench 平台中已标记为 DETACHED（已删除或移出当前产品），历史绑定与契约仍保留供审计与手动清理。</span>
            </div>
          )}

          <ModuleOverviewCard
            selectedModule={selectedModule}
            isContractLib={st.isContractLib}
            isAdmin={isAdmin}
            effectiveBindings={st.effectiveBindings}
            currentSubsystem={currentSubsystem}
            currentGroup={currentGroup}
            onEditProfile={onEditProfile}
            onViewArchProcess={onViewArchProcess}
            onOpenBindProcessDrawer={() => st.setProcessDrawer({ open: true, submitting: false, selectedIds: [] })}
            onDeleteBinding={(bindingId) => void st.handleDeleteBinding(bindingId)}
          />

          <div className="code-arch-segmented" role="tablist" data-testid="module-detail-tabs">
            <button
              type="button"
              role="tab"
              aria-selected={st.activeTab === 'services'}
              className={`code-arch-segmented__item ${st.activeTab === 'services' ? 'code-arch-segmented__item--active' : ''}`}
              onClick={() => st.setActiveTab('services')}
              data-testid="module-tab-services"
            >
              服务供给与依赖 ({services.length} / {dependencies.length})
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={st.activeTab === 'bindings'}
              className={`code-arch-segmented__item ${st.activeTab === 'bindings' ? 'code-arch-segmented__item--active' : ''}`}
              onClick={() => st.setActiveTab('bindings')}
              data-testid="module-tab-bindings"
            >
              N:M 物理绑定 ({st.effectiveBindings.length})
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={st.activeTab === 'recommendations'}
              className={`code-arch-segmented__item ${st.activeTab === 'recommendations' ? 'code-arch-segmented__item--active' : ''}`}
              onClick={() => st.setActiveTab('recommendations')}
              data-testid="module-tab-recommendations"
            >
              <Sparkles size={13} style={{ marginRight: 4, verticalAlign: 'text-bottom' }} />
              智能推荐 ({st.recommendations?.total_count ?? selectedModule.recommendation_count ?? 0})
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={st.activeTab === 'docs'}
              className={`code-arch-segmented__item ${st.activeTab === 'docs' ? 'code-arch-segmented__item--active' : ''}`}
              onClick={() => st.setActiveTab('docs')}
              data-testid="module-tab-docs"
            >
              <BookOpen size={13} style={{ marginRight: 4, verticalAlign: 'text-bottom' }} />
              关联代码与契约文档
            </button>
          </div>

          <ModuleGovernanceTabs
            activeTab={st.activeTab}
            selectedModule={selectedModule}
            isAdmin={isAdmin}
            isContractLib={st.isContractLib}
            effectiveBindings={st.effectiveBindings}
            loadingBindings={st.loadingBindings}
            recommendations={st.recommendations}
            loadingRecs={st.loadingRecs}
            selectedRecKeys={st.selectedRecKeys}
            recBusy={st.recBusy}
            onViewArchProcess={onViewArchProcess}
            onOpenBindProcessDrawer={() => st.setProcessDrawer({ open: true, submitting: false, selectedIds: [] })}
            onDeleteBinding={(bindingId) => void st.handleDeleteBinding(bindingId)}
            onToggleRecKey={(recKey) =>
              st.setSelectedRecKeys((prev) => {
                const next = new Set(prev);
                if (next.has(recKey)) next.delete(recKey);
                else next.add(recKey);
                return next;
              })
            }
            onConfirmSelectedRecs={() => void st.handleConfirmSelectedRecs()}
            onIgnoreSelectedRecs={(keys) => void st.handleIgnoreSelectedRecs(keys)}
          />

          {st.activeTab === 'services' &&
            (st.isContractLib ? (
              <ContractLibServicesTab
                isAdmin={isAdmin}
                contracts={st.contracts}
                loadingContracts={st.loadingContracts}
                selectedContract={st.selectedContract}
                effectiveContractDetail={st.effectiveContractDetail}
                contractsTable={st.contractsTable}
                onOpenContractDrawer={() =>
                  st.setContractDrawer({
                    open: true,
                    submitting: false,
                    mode: 'CLAIM',
                    form: { service_name: '', impl_key_label: '', description: '' },
                  })
                }
                onSelectContract={st.setSelectedContractId}
                onDeleteContract={(id) => void st.handleDeleteContract(id)}
                onOpenAttachModal={(contractId) => st.handleOpenAttachModal(contractId)}
                onSelectModule={onSelectModule}
              />
            ) : (
              <ModuleServicesDualTables
                isAdmin={isAdmin}
                services={services}
                dependencies={dependencies}
                allContracts={st.allContracts}
                provideTable={st.provideTable}
                dependTable={st.dependTable}
                editingServiceId={st.inlineEdit.serviceId}
                ignorePathInput={st.inlineEdit.input}
                onIgnorePathInputChange={(val) => st.setInlineEdit((e) => ({ ...e, input: val }))}
                onStartEditPaths={st.handleStartEditPaths}
                onSavePaths={(svcId) => void st.handleSavePaths(svcId)}
                onCancelEditPaths={() => st.setInlineEdit({ serviceId: null, input: '' })}
                onOpenProvideDrawer={() =>
                  st.setProvideState((s) => ({
                    ...s,
                    open: true,
                    form: {
                      service_name: '',
                      impl_key: '',
                      published_service_name: '',
                      diff_ignore_paths: '',
                      is_noise_service: false,
                      description: '',
                    },
                  }))
                }
                onOpenDependDrawer={() =>
                  st.setDependDrawer((s) => ({
                    ...s,
                    open: true,
                    type: 'INTERNAL',
                    form: {
                      service_id: '',
                      contract_id: '',
                      depend_mode: 'DISPATCH',
                      external_system: '',
                      external_service: '',
                      description: '',
                    },
                  }))
                }
                onOpenAttachModal={(serviceId) => st.handleOpenAttachModal(undefined, serviceId)}
                onToggleServiceNoise={onToggleServiceNoise}
                onDeleteServiceClick={st.handleDeleteServiceClick}
                onDeleteDependency={onDeleteDependency}
                onSelectModule={onSelectModule}
                onViewArchProcess={onViewArchProcess}
                onViewProcess={onViewProcess}
              />
            ))}
        </div>
      ) : (
        <div
          className="code-empty-pane code-p-lg"
          style={{
            display: 'flex',
            flexDirection: 'column',
            alignItems: 'center',
            justifyContent: 'center',
            minHeight: '320px',
            gap: '0.75rem',
            textAlign: 'center',
          }}
        >
          {currentGroup ? (
            <>
              <Layers size={36} style={{ color: 'var(--color-primary)', opacity: 0.8 }} />
              <h3 style={{ fontSize: '1.125rem', fontWeight: 600, color: 'var(--color-text-primary)', margin: 0 }}>
                {currentGroup.name}
              </h3>
              <p style={{ color: 'var(--color-text-secondary)', fontSize: '0.875rem', maxWidth: '420px', margin: 0, lineHeight: 1.5 }}>
                {modules && modules.length > 0
                  ? '请在左侧架构元素树中选择具体功能模块以查看或编辑其服务契约与进程绑定。'
                  : '当前功能组下暂无功能模块，请前往平台工作台 (code-bench) 维护逻辑架构。'}
              </p>
            </>
          ) : (
            <>
              <Cpu size={36} style={{ color: 'var(--color-text-muted)', opacity: 0.6 }} />
              <h4 style={{ fontSize: '1rem', fontWeight: 600, color: 'var(--color-text-primary)', margin: 0 }}>
                未选择功能模块
              </h4>
              <p style={{ color: 'var(--color-text-secondary)', fontSize: '0.875rem', margin: 0 }}>
                请在左侧架构元素树中选择子系统、功能组或功能模块
              </p>
            </>
          )}
        </div>
      )}

      <ModuleContractDrawers selectedModule={selectedModule} st={st} />
      <ModuleContractModals selectedModule={selectedModule} services={services} st={st} onSelectModule={onSelectModule} />
    </div>
  );
};

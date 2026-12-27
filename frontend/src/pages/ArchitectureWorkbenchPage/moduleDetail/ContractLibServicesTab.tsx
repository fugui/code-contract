import React from 'react';
import { Cpu, FileCode, Plus, Server } from 'lucide-react';
import { Pagination, TableToolbar } from '@code/common';
import type { ModuleService, ServiceContract } from '../../../types';

interface ContractLibServicesTabProps {
  isAdmin: boolean;
  contracts: ServiceContract[];
  loadingContracts: boolean;
  selectedContract: ServiceContract | null;
  effectiveContractDetail: ServiceContract | null;
  contractsTable: {
    search: string;
    setSearch: (v: string) => void;
    totalItems: number;
    filteredTotal: number;
    hasActiveFilter: boolean;
    resetFilters: () => void;
    pageItems: ServiceContract[];
    paginationProps: React.ComponentProps<typeof Pagination>;
  };
  onOpenContractDrawer: () => void;
  onSelectContract: (id: string | number) => void;
  onDeleteContract: (id: string | number) => void;
  onOpenAttachModal: (contractId: string | number) => void;
  onSelectModule: (moduleId: string) => void;
}

export const ContractLibServicesTab: React.FC<ContractLibServicesTabProps> = ({
  isAdmin,
  contracts,
  loadingContracts,
  selectedContract,
  effectiveContractDetail,
  contractsTable,
  onOpenContractDrawer,
  onSelectContract,
  onDeleteContract,
  onOpenAttachModal,
  onSelectModule,
}) => (
  <div className="code-service-section" data-testid="service-contracts-section">
    <div className="code-service-section-header">
      <div className="code-service-section-title-wrap">
        <div className="code-service-section-title-row">
          <h4 className="code-service-section-title">多实现契约定义与实现矩阵 (CONTRACTS)</h4>
          <span className="code-badge code-badge--info" data-testid="contracts-count-badge">
            {contracts.length} 个契约
          </span>
        </div>
        <p className="code-service-section-desc">
          当前模块作为接口契约库 (CONTRACT_LIB) 定义多实现 Service 契约。具体业务模块基于 impl_key 实现此契约，消费方通过 DISPATCH 动态分发调用。
        </p>
      </div>

      {isAdmin && (
        <button
          type="button"
          className="code-btn code-btn--primary code-btn--xs"
          data-testid="add-contract-btn"
          onClick={onOpenContractDrawer}
        >
          <Plus size={13} /> 登记多实现服务契约
        </button>
      )}
    </div>

    <TableToolbar
      compact
      search={contractsTable.search}
      onSearchChange={contractsTable.setSearch}
      searchPlaceholder="搜索契约服务名、分支标识或说明..."
      totalCount={contractsTable.totalItems}
      filteredCount={contractsTable.filteredTotal}
      hasActiveFilter={contractsTable.hasActiveFilter}
      onReset={contractsTable.resetFilters}
    />

    <div className="code-table-wrapper" style={{ marginBottom: '1.5rem' }}>
      <table className="code-table" data-testid="service-contracts-table">
        <thead>
          <tr>
            <th style={{ width: '28%' }}>服务名称 (service_name)</th>
            <th style={{ width: '22%' }}>分支标识说明 (impl_key_label)</th>
            <th style={{ width: '15%' }}>实现分支数</th>
            <th style={{ width: '15%' }}>DISPATCH 消费方</th>
            <th style={{ width: '12%' }}>说明</th>
            {isAdmin && <th style={{ width: '8%' }}>操作</th>}
          </tr>
        </thead>
        <tbody>
          {loadingContracts ? (
            <tr>
              <td colSpan={isAdmin ? 6 : 5} className="code-table-empty">正在加载服务契约...</td>
            </tr>
          ) : (
            <>
              {contractsTable.pageItems.map((ct) => {
                const isSelected = String(ct.id) === String(selectedContract?.id);
                const implCount = ct.impl_count ?? ct.implementations?.length ?? 0;
                const consumerCount = ct.dispatch_consumer_count ?? ct.consumer_dependencies?.length ?? 0;
                return (
                  <tr
                    key={ct.id}
                    onClick={() => onSelectContract(ct.id)}
                    style={{
                      cursor: 'pointer',
                      backgroundColor: isSelected ? 'var(--color-bg-active, rgba(59, 130, 246, 0.08))' : undefined,
                    }}
                  >
                    <td>
                      <div style={{ display: 'flex', alignItems: 'center', gap: '6px' }}>
                        <FileCode size={14} style={{ color: 'var(--color-primary)' }} />
                        <span className="code-font-mono" style={{ fontWeight: 600, color: 'var(--color-primary)' }}>
                          {ct.service_name}
                        </span>
                      </div>
                    </td>
                    <td>
                      <span className="code-tag code-tag--muted">{ct.impl_key_label || 'impl_key'}</span>
                    </td>
                    <td>
                      <span className={`code-badge ${implCount > 0 ? 'code-badge--success' : 'code-badge--warning'}`}>
                        {implCount} 个实现分支
                      </span>
                    </td>
                    <td>
                      <span className={`code-badge ${consumerCount > 0 ? 'code-badge--info' : 'code-badge--muted'}`}>
                        {consumerCount} 个消费方
                      </span>
                    </td>
                    <td>{ct.description || '-'}</td>
                    {isAdmin && (
                      <td>
                        <button
                          type="button"
                          className="code-btn code-btn--danger code-btn--xs"
                          data-testid={`btn-delete-contract-${ct.id}`}
                          onClick={(e) => {
                            e.stopPropagation();
                            onDeleteContract(ct.id);
                          }}
                        >
                          删除
                        </button>
                      </td>
                    )}
                  </tr>
                );
              })}
              {contractsTable.pageItems.length === 0 && (
                <tr>
                  <td colSpan={isAdmin ? 6 : 5} className="code-table-empty">
                    {contracts.length === 0
                      ? '暂无登记的多实现服务契约，点击右上角【+ 登记多实现服务契约】添加'
                      : '当前筛选条件下无匹配的服务契约'}
                  </td>
                </tr>
              )}
            </>
          )}
        </tbody>
      </table>
      <Pagination {...contractsTable.paginationProps} />
    </div>

    {selectedContract && (
      <div
        className="code-module-form-section"
        data-testid="selected-contract-details"
        style={{ marginTop: '1rem', border: '1px solid var(--color-border-primary)', borderRadius: 'var(--radius-md)' }}
      >
        <div
          className="code-module-form-section-header"
          style={{ padding: '0.75rem 1rem', display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: '0.75rem' }}
        >
          <div className="code-module-form-section-title" style={{ fontSize: '0.9rem', fontWeight: 600 }}>
            契约 [{selectedContract.service_name}] 实现与消费全景
          </div>
          {isAdmin && (
            <button
              type="button"
              className="code-btn code-btn--secondary code-btn--xs"
              data-testid="btn-attach-exclusive-to-contract"
              onClick={() => onOpenAttachModal(selectedContract.id)}
            >
              <Plus size={12} /> 归入存量独占服务
            </button>
          )}
        </div>

        <div style={{ padding: '0 1rem 1rem 1rem' }}>
          <h5 style={{ fontSize: '0.825rem', fontWeight: 600, marginBottom: '0.5rem', color: 'var(--color-text-secondary)' }}>
            实现分支列表 (IMPLEMENTATIONS)
          </h5>
          <div className="code-table-wrapper">
            <table className="code-table" data-testid="impl-matrix-table">
              <thead>
                <tr>
                  <th style={{ width: '16%' }}>实现标识 (impl_key)</th>
                  <th style={{ width: '24%' }}>运行期发布服务名 (Published)</th>
                  <th style={{ width: '22%' }}>实现模块 (Module)</th>
                  <th style={{ width: '20%' }}>所属标准架构进程</th>
                  <th style={{ width: '10%' }}>负责人</th>
                  <th style={{ width: '8%' }}>状态</th>
                </tr>
              </thead>
              <tbody>
                {(effectiveContractDetail?.implementations ?? []).map((impl) => {
                  const isDetailRow = 'module_id' in impl && 'module_name' in impl && !('module' in impl && impl.module);
                  const rowKey = String('service_id' in impl ? impl.service_id : impl.id);
                  const publishedName = impl.service_name || selectedContract.service_name;
                  const isCustomName = Boolean(impl.is_custom_service_name || publishedName !== selectedContract.service_name);
                  const implModId = isDetailRow ? String(impl.module_id) : (impl as ModuleService).module?.id;
                  const implModName = isDetailRow ? impl.module_name : (impl as ModuleService).module?.name;
                  const implModCode = isDetailRow ? impl.module_code : (impl as ModuleService).module?.code;
                  const archProcName = isDetailRow
                    ? impl.arch_process_name
                    : (impl as ModuleService).module?.arch_process?.name || (impl as ModuleService).module?.process?.name;
                  const ownerName = isDetailRow ? impl.owner : (impl as ModuleService).module?.owner_name;
                  return (
                    <tr key={rowKey}>
                      <td>
                        <span className="code-tag code-tag--primary code-font-mono">{impl.impl_key || '-'}</span>
                      </td>
                      <td>
                        <div style={{ display: 'flex', alignItems: 'center', gap: '6px', flexWrap: 'wrap' }}>
                          <span className="code-font-mono code-text-xs" style={{ fontWeight: 600 }}>{publishedName}</span>
                          <span className={`code-badge ${isCustomName ? 'code-badge--info' : 'code-badge--muted'}`}>
                            {isCustomName ? '自定义' : '共享契约名'}
                          </span>
                        </div>
                      </td>
                      <td>
                        {implModId && implModName ? (
                          <button
                            type="button"
                            className="code-module-link-chip"
                            onClick={() => onSelectModule(implModId)}
                            title={`点击聚焦模块 ${implModName}`}
                          >
                            <Cpu size={12} />
                            <span>{implModName}</span>
                            <span className="code-font-mono code-text-xs">({implModCode})</span>
                          </button>
                        ) : (
                          '-'
                        )}
                      </td>
                      <td>
                        {archProcName ? (
                          <span className="code-process-link">
                            <Server size={12} />
                            {archProcName}
                          </span>
                        ) : (
                          <span className="code-color-muted code-text-xs">未绑定架构进程</span>
                        )}
                      </td>
                      <td>{ownerName || '平台管理员'}</td>
                      <td>
                        <span className="code-badge code-badge--success">ACTIVE</span>
                      </td>
                    </tr>
                  );
                })}
                {(!effectiveContractDetail?.implementations || effectiveContractDetail.implementations.length === 0) && (
                  <tr>
                    <td colSpan={6} className="code-table-empty">
                      暂无业务模块实现该契约分支。业务模块可在其对外供给服务中声明此契约实现。
                    </td>
                  </tr>
                )}
              </tbody>
            </table>
          </div>

          <h5 style={{ fontSize: '0.825rem', fontWeight: 600, marginTop: '1.25rem', marginBottom: '0.5rem', color: 'var(--color-text-secondary)' }}>
            消费此契约的 FM 列表 (DISPATCH CONSUMERS)
          </h5>
          <div className="code-table-wrapper">
            <table className="code-table" data-testid="dispatch-consumers-table">
              <thead>
                <tr>
                  <th style={{ width: '35%' }}>消费模块 (Consumer FM)</th>
                  <th style={{ width: '25%' }}>依赖模式</th>
                  <th style={{ width: '40%' }}>进程 / 说明</th>
                </tr>
              </thead>
              <tbody>
                {(effectiveContractDetail?.dispatch_consumers ?? []).map((dc) => (
                  <tr key={String(dc.dependency_id)}>
                    <td>
                      <button
                        type="button"
                        className="code-module-link-chip"
                        onClick={() => onSelectModule(String(dc.module_id))}
                        title={`点击聚焦消费模块 ${dc.module_name}`}
                      >
                        <Cpu size={12} />
                        <span>{dc.module_name}</span>
                        <span className="code-font-mono code-text-xs">({dc.module_code})</span>
                      </button>
                    </td>
                    <td>
                      <span className="code-badge code-badge--info">DISPATCH 动态分发</span>
                    </td>
                    <td>{dc.arch_process_name || dc.subsystem_name || '-'}</td>
                  </tr>
                ))}
                {(!effectiveContractDetail?.dispatch_consumers || effectiveContractDetail.dispatch_consumers.length === 0) &&
                  (effectiveContractDetail?.consumer_dependencies ?? []).map((dep) => {
                    const cMod = dep.module;
                    return (
                      <tr key={dep.id}>
                        <td>
                          {cMod ? (
                            <button
                              type="button"
                              className="code-module-link-chip"
                              onClick={() => onSelectModule(cMod.id)}
                              title={`点击聚焦消费模块 ${cMod.name}`}
                            >
                              <Cpu size={12} />
                              <span>{cMod.name}</span>
                              <span className="code-font-mono code-text-xs">({cMod.code})</span>
                            </button>
                          ) : (
                            '-'
                          )}
                        </td>
                        <td>
                          <span className="code-badge code-badge--info">DISPATCH 动态分发</span>
                        </td>
                        <td>{dep.description || '-'}</td>
                      </tr>
                    );
                  })}
                {(!effectiveContractDetail?.dispatch_consumers || effectiveContractDetail.dispatch_consumers.length === 0) &&
                  (!effectiveContractDetail?.consumer_dependencies || effectiveContractDetail.consumer_dependencies.length === 0) && (
                    <tr>
                      <td colSpan={3} className="code-table-empty">
                        暂无业务模块声明对此契约的 DISPATCH 依赖
                      </td>
                    </tr>
                  )}
              </tbody>
            </table>
          </div>
        </div>
      </div>
    )}
  </div>
);

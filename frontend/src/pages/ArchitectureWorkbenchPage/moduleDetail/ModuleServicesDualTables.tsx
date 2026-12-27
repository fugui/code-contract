import React from 'react';
import { AlertTriangle, Cpu, Globe, Plus, Server } from 'lucide-react';
import { Pagination, TableToolbar } from '@code/common';
import { ModuleLink } from '../../../components/ModuleLink';
import type { ModuleDependency, ModuleService, ServiceContract } from '../../../types';

interface ClientTableSlice<T> {
  search: string;
  setSearch: (v: string) => void;
  filters: { kind: string };
  setFilter: (key: 'kind', val: string) => void;
  totalItems: number;
  filteredTotal: number;
  hasActiveFilter: boolean;
  resetFilters: () => void;
  pageItems: T[];
  paginationProps: React.ComponentProps<typeof Pagination>;
}

interface ModuleServicesDualTablesProps {
  isAdmin: boolean;
  services: ModuleService[];
  dependencies: ModuleDependency[];
  allContracts: ServiceContract[];
  provideTable: ClientTableSlice<ModuleService>;
  dependTable: ClientTableSlice<ModuleDependency>;
  editingServiceId: string | null;
  ignorePathInput: string;
  onIgnorePathInputChange: (val: string) => void;
  onStartEditPaths: (svc: ModuleService) => void;
  onSavePaths: (svcId: string) => void;
  onCancelEditPaths: () => void;
  onOpenProvideDrawer: () => void;
  onOpenDependDrawer: () => void;
  onOpenAttachModal: (serviceId: string) => void;
  onToggleServiceNoise?: (svc: ModuleService) => Promise<void>;
  onDeleteServiceClick: (svc: ModuleService) => void;
  onDeleteDependency: (depId: string) => Promise<void>;
  onSelectModule: (moduleId: string) => void;
  onViewArchProcess?: (archProcessId: string | number) => void;
  onViewProcess?: (processId: string) => void;
}

export const ModuleServicesDualTables: React.FC<ModuleServicesDualTablesProps> = ({
  isAdmin,
  services,
  dependencies,
  allContracts,
  provideTable,
  dependTable,
  editingServiceId,
  ignorePathInput,
  onIgnorePathInputChange,
  onStartEditPaths,
  onSavePaths,
  onCancelEditPaths,
  onOpenProvideDrawer,
  onOpenDependDrawer,
  onOpenAttachModal,
  onToggleServiceNoise,
  onDeleteServiceClick,
  onDeleteDependency,
  onSelectModule,
  onViewArchProcess,
  onViewProcess,
}) => (
  <>
    <div className="code-service-section">
      <div className="code-service-section-header">
        <div className="code-service-section-title-wrap">
          <div className="code-service-section-title-row">
            <h4 className="code-service-section-title">对外供给服务列表 (PROVIDE)</h4>
            <span className="code-badge code-badge--success">{services.length} 个服务</span>
          </div>
          <p className="code-service-section-desc">
            当前模块作为服务端向外界暴露提供的 Service 服务契约，全平台 service_name 保持全局唯一
          </p>
        </div>

        {isAdmin && (
          <button type="button" className="code-btn code-btn--primary code-btn--xs" onClick={onOpenProvideDrawer}>
            <Plus size={13} /> 声明供给服务
          </button>
        )}
      </div>

      <TableToolbar
        compact
        search={provideTable.search}
        onSearchChange={provideTable.setSearch}
        searchPlaceholder="搜索供给服务名、契约分支或消费方..."
        filters={[
          {
            key: 'kind',
            ariaLabel: '按服务类型筛选',
            value: provideTable.filters.kind,
            onChange: (val) => provideTable.setFilter('kind', val),
            options: [
              { value: 'ALL', label: '全部供给服务' },
              { value: 'MULTI_IMPL', label: '仅多实现契约' },
              { value: 'NOISE', label: '仅噪音忽略服务' },
            ],
          },
        ]}
        totalCount={provideTable.totalItems}
        filteredCount={provideTable.filteredTotal}
        hasActiveFilter={provideTable.hasActiveFilter}
        onReset={provideTable.resetFilters}
      />

      <div className="code-table-wrapper">
        <table className="code-table">
          <thead>
            <tr>
              <th style={{ width: '28%' }}>服务名称 (service_name)</th>
              <th style={{ width: '32%' }}>默认 Diff 忽略字段路径 (diff_ignore_paths)</th>
              <th style={{ width: '15%' }}>服务消费方 (Consumers)</th>
              <th style={{ width: '15%' }}>说明</th>
              {isAdmin && <th style={{ width: '10%' }}>操作</th>}
            </tr>
          </thead>
          <tbody>
            {provideTable.pageItems.map((svc) => {
              const schemaSearchName = svc.proto_service_name || svc.contract_service_name || svc.service_name;
              const isContractImpl = Boolean(svc.contract_id);
              const hasCustomAlias =
                Boolean(svc.is_custom_service_name) ||
                (Boolean(svc.contract_service_name) && svc.contract_service_name !== svc.service_name);
              return (
                <tr key={svc.id}>
                  <td>
                    <div style={{ display: 'flex', flexDirection: 'column', gap: '4px', alignItems: 'flex-start' }}>
                      <ModuleLink
                        to={`/schemas?active_only=true&search=${encodeURIComponent(schemaSearchName)}`}
                        className="code-font-mono code-color-primary code-service-contract-link"
                        style={{ fontWeight: 600 }}
                        data-testid={`link-service-${svc.id}`}
                        title="前往 Proto 契约工作台查阅并配置字段树"
                      >
                        {svc.service_name}
                      </ModuleLink>
                      {svc.is_noise_service && (
                        <span
                          className="code-badge code-badge--warning"
                          data-testid={`badge-service-noise-${svc.id}`}
                          title="已标记为低关注/噪音服务：录制默认源头丢弃，调用链分析默认隐藏"
                        >
                          🔇 噪音/忽略
                        </span>
                      )}
                      {(svc.auto_claimed || svc.claim_locked) && (
                        <div style={{ display: 'flex', flexWrap: 'wrap', gap: '4px', alignItems: 'center' }}>
                          {svc.auto_claimed && (
                            <span
                              className="code-badge code-badge--success"
                              data-testid={`badge-service-auto-claimed-${svc.id}`}
                              title="Enroll 期间由高置信归属线索自动认领 (ADR-38)"
                            >
                              自动认领
                            </span>
                          )}
                          {svc.claim_locked && (
                            <span
                              className="code-badge code-badge--secondary"
                              data-testid={`badge-service-claim-locked-${svc.id}`}
                              title="已人工锁定归属决策，不会再被自动认领覆盖"
                            >
                              人工锁定
                            </span>
                          )}
                        </div>
                      )}
                      {isContractImpl && (
                        <div style={{ display: 'flex', flexWrap: 'wrap', gap: '4px', alignItems: 'center' }}>
                          <span className="code-badge code-badge--info" data-testid={`badge-service-impl-${svc.id}`}>
                            契约实现: {svc.impl_key || '-'}
                          </span>
                          <span
                            className={`code-badge ${hasCustomAlias ? 'code-badge--primary' : 'code-badge--secondary'}`}
                            data-testid={`badge-service-name-mode-${svc.id}`}
                          >
                            {hasCustomAlias ? '自定义发布名' : '共享契约名'}
                          </span>
                          {svc.contract_service_name && (
                            <span
                              className="code-tag code-tag--muted code-font-mono"
                              data-testid={`tag-lib-contract-${svc.id}`}
                              title={`归属多实现契约 [${svc.contract_service_name}]`}
                            >
                              LIB: {svc.contract_service_name}
                            </span>
                          )}
                        </div>
                      )}
                    </div>
                  </td>
                  <td>
                    {editingServiceId === svc.id ? (
                      <div className="code-ignore-path-edit-inline">
                        <input
                          type="text"
                          className="code-input code-input--sm"
                          value={ignorePathInput}
                          onChange={(e) => onIgnorePathInputChange(e.target.value)}
                          placeholder="逗号分隔，如 header.timestamp, items[*].id"
                        />
                        <button type="button" className="code-btn code-btn--primary code-btn--xs" onClick={() => onSavePaths(svc.id)}>
                          保存
                        </button>
                        <button type="button" className="code-btn code-btn--secondary code-btn--xs" onClick={onCancelEditPaths}>
                          取消
                        </button>
                      </div>
                    ) : (
                      <div className="code-ignore-path-chips">
                        {(svc.diff_ignore_paths ?? []).map((path, idx) => (
                          <span key={idx} className="code-tag code-tag--muted code-font-mono">
                            {path}
                          </span>
                        ))}
                        {(!svc.diff_ignore_paths || svc.diff_ignore_paths.length === 0) && (
                          <span className="code-color-muted code-text-xs">无</span>
                        )}
                        {isAdmin && (
                          <button
                            type="button"
                            className="code-btn-text code-text-xs"
                            onClick={() => onStartEditPaths(svc)}
                            title="编辑 Diff 忽略路径"
                          >
                            ✎
                          </button>
                        )}
                      </div>
                    )}
                  </td>
                  <td>
                    <div style={{ display: 'flex', flexDirection: 'column', gap: '4px', alignItems: 'flex-start' }}>
                      <span
                        className={`code-badge ${(svc.downstream_count || 0) > 0 ? 'code-badge--warning' : 'code-badge--info'}`}
                        data-testid={`badge-downstream-${svc.id}`}
                      >
                        {svc.downstream_count || 0} 个消费方
                      </span>
                      {svc.downstream_consumers && svc.downstream_consumers.length > 0 ? (
                        <div style={{ display: 'flex', flexWrap: 'wrap', gap: '4px', maxWidth: '260px' }}>
                          {svc.downstream_consumers.map((c) => (
                            <button
                              key={c.module_id}
                              type="button"
                              className="code-module-link-chip"
                              style={{ fontSize: '11px', padding: '2px 6px' }}
                              onClick={() => onSelectModule(String(c.module_id))}
                              title={`点击在架构树中聚焦此消费模块：${c.module_name}${c.subsystem_name ? ` (${c.subsystem_name})` : ''}`}
                            >
                              <Cpu size={11} />
                              <span>{c.module_name}</span>
                              {c.subsystem_name && <span className="code-color-muted code-text-xs">[{c.subsystem_name}]</span>}
                            </button>
                          ))}
                        </div>
                      ) : svc.downstream_modules && svc.downstream_modules.length > 0 ? (
                        <div style={{ display: 'flex', flexWrap: 'wrap', gap: '4px', maxWidth: '260px' }}>
                          {svc.downstream_modules.map((modName, idx) => (
                            <span
                              key={idx}
                              className="code-tag code-tag--muted code-font-mono"
                              style={{ fontSize: '11px' }}
                              title={`服务消费方: ${modName}`}
                            >
                              {modName}
                            </span>
                          ))}
                        </div>
                      ) : null}
                    </div>
                  </td>
                  <td>{svc.description || '-'}</td>
                  {isAdmin && (
                    <td>
                      <div style={{ display: 'flex', gap: '4px', flexWrap: 'wrap' }}>
                        {!svc.contract_id && allContracts.length > 0 && (
                          <button
                            type="button"
                            className="code-btn code-btn--secondary code-btn--xs"
                            data-testid={`btn-attach-service-${svc.id}`}
                            title="将该存量独占服务归入多实现接口契约库"
                            onClick={() => onOpenAttachModal(String(svc.id))}
                          >
                            归入契约
                          </button>
                        )}
                        {onToggleServiceNoise && (
                          <button
                            type="button"
                            className="code-btn code-btn--secondary code-btn--xs"
                            data-testid={`btn-toggle-noise-${svc.id}`}
                            title={
                              svc.is_noise_service
                                ? '取消低关注/噪音服务标记'
                                : '标记为低关注/噪音服务（录制默认源头丢弃，调用链分析默认隐藏）'
                            }
                            onClick={() => void onToggleServiceNoise(svc)}
                          >
                            {svc.is_noise_service ? '取消噪音' : '设为噪音'}
                          </button>
                        )}
                        <button
                          type="button"
                          className={`code-btn code-btn--xs ${(svc.downstream_count || 0) > 0 ? 'code-btn--secondary' : 'code-btn--danger'}`}
                          title={
                            (svc.downstream_count || 0) > 0
                              ? `正被 ${svc.downstream_count} 个模块依赖消费，点击查看消费详情与解除指引`
                              : `删除对外服务契约 [${svc.service_name}]`
                          }
                          data-testid={`btn-delete-service-${svc.id}`}
                          onClick={() => onDeleteServiceClick(svc)}
                        >
                          {(svc.downstream_count || 0) > 0 ? (
                            <span style={{ display: 'inline-flex', alignItems: 'center', gap: '4px' }}>
                              <AlertTriangle size={12} style={{ color: 'var(--color-warning)' }} />
                              删除
                            </span>
                          ) : (
                            '删除'
                          )}
                        </button>
                      </div>
                    </td>
                  )}
                </tr>
              );
            })}
            {provideTable.pageItems.length === 0 && (
              <tr>
                <td colSpan={isAdmin ? 5 : 4} className="code-table-empty">
                  {services.length === 0
                    ? '暂无对外供给服务契约，点击右上角【+ 声明供给服务】添加'
                    : '当前筛选条件下无匹配的供给服务'}
                </td>
              </tr>
            )}
          </tbody>
        </table>
        <Pagination {...provideTable.paginationProps} />
      </div>
    </div>

    <div className="code-service-section">
      <div className="code-service-section-header">
        <div className="code-service-section-title-wrap">
          <div className="code-service-section-title-row">
            <h4 className="code-service-section-title">所需依赖服务列表 (DEPEND)</h4>
            <span className="code-badge code-badge--info">{dependencies.length} 个依赖</span>
          </div>
          <p className="code-service-section-desc">
            当前模块运行所依赖的 Service 服务契约（支持平台内已有模块供给服务或外部第三方系统）
          </p>
        </div>

        {isAdmin && (
          <button type="button" className="code-btn code-btn--secondary code-btn--xs" onClick={onOpenDependDrawer}>
            <Plus size={13} /> 添加服务依赖
          </button>
        )}
      </div>

      <TableToolbar
        compact
        search={dependTable.search}
        onSearchChange={dependTable.setSearch}
        searchPlaceholder="搜索依赖服务、供给模块或子系统..."
        filters={[
          {
            key: 'kind',
            ariaLabel: '按依赖来源筛选',
            value: dependTable.filters.kind,
            onChange: (val) => dependTable.setFilter('kind', val),
            options: [
              { value: 'ALL', label: '全部依赖' },
              { value: 'INTERNAL', label: '内部模块供给' },
              { value: 'DISPATCH', label: 'DISPATCH 契约分发' },
              { value: 'EXTERNAL', label: '外部第三方系统' },
            ],
          },
        ]}
        totalCount={dependTable.totalItems}
        filteredCount={dependTable.filteredTotal}
        hasActiveFilter={dependTable.hasActiveFilter}
        onReset={dependTable.resetFilters}
      />

      <div className="code-table-wrapper">
        <table className="code-table">
          <thead>
            <tr>
              <th style={{ width: '26%' }}>依赖服务名称</th>
              <th style={{ width: '22%' }}>供给方来源 (Provider FM / 外部系统)</th>
              <th style={{ width: '18%' }}>所属子系统</th>
              <th style={{ width: '16%' }}>供给方承载进程</th>
              <th style={{ width: '10%' }}>说明</th>
              {isAdmin && <th style={{ width: '8%' }}>操作</th>}
            </tr>
          </thead>
          <tbody>
            {dependTable.pageItems.map((dep) => {
              const isContractDispatch = Boolean(dep.contract_id && (dep.contract || !dep.service_id));
              const svcName = dep.is_external
                ? dep.external_service
                : isContractDispatch
                ? dep.contract?.service_name || dep.contract_id
                : dep.service?.service_name || dep.service_id;
              const providerMod = isContractDispatch ? dep.contract?.definer_module : dep.provider_module;
              const providerSubsystemName = dep.is_external
                ? `外部第三方 (${dep.external_system})`
                : isContractDispatch
                ? providerMod?.subsystem?.name || '多实现契约分发'
                : providerMod?.subsystem?.name || '-';
              const archProc = providerMod?.arch_process;
              const proc = archProc || providerMod?.process;
              const procPort = archProc ? archProc.default_listen_port : proc && 'listen_port' in proc ? proc.listen_port : 0;

              return (
                <tr key={dep.id}>
                  <td>
                    <div style={{ display: 'flex', flexWrap: 'wrap', gap: '4px', alignItems: 'center' }}>
                      <span className="code-font-mono code-color-primary" style={{ fontWeight: 600 }}>
                        {svcName}
                      </span>
                      {isContractDispatch && (
                        <span
                          className="code-badge code-badge--primary"
                          data-testid={`badge-dispatch-dep-${dep.id}`}
                          title="泛化契约 DISPATCH 依赖：按运行期调用头动态路由至具体实现模块"
                        >
                          DISPATCH
                        </span>
                      )}
                    </div>
                  </td>
                  <td>
                    {dep.is_external ? (
                      <span className="code-badge code-badge--warning">
                        <Globe size={11} style={{ marginRight: '0.25rem' }} />
                        外部系统: {dep.external_system}
                      </span>
                    ) : providerMod ? (
                      <button
                        type="button"
                        className="code-module-link-chip"
                        onClick={() => onSelectModule(providerMod.id)}
                        title={
                          isContractDispatch
                            ? '点击在架构树中聚焦定义此契约的 CONTRACT_LIB 模块'
                            : '点击在架构树中聚焦此供给模块'
                        }
                      >
                        <Cpu size={12} />
                        <span>{providerMod.name}</span>
                        <span className="code-font-mono code-text-xs">({providerMod.code})</span>
                        {isContractDispatch && (
                          <span className="code-badge code-badge--info" style={{ fontSize: '10px', marginLeft: '2px' }}>
                            契约库
                          </span>
                        )}
                      </button>
                    ) : isContractDispatch ? (
                      <span className="code-badge code-badge--info">多实现契约分发</span>
                    ) : (
                      <span className="code-color-muted">未知模块</span>
                    )}
                  </td>
                  <td>{providerSubsystemName}</td>
                  <td>
                    {dep.is_external ? (
                      <span className="code-color-muted code-text-xs">外部环境自理</span>
                    ) : isContractDispatch ? (
                      <span className="code-color-muted code-text-xs">按实现动态路由</span>
                    ) : proc ? (
                      <span
                        className="code-process-link"
                        onClick={() => {
                          if (archProc && onViewArchProcess) onViewArchProcess(archProc.id);
                          else if (onViewProcess && 'id' in proc && proc.id) onViewProcess(String(proc.id));
                        }}
                        title={
                          archProc && onViewArchProcess
                            ? '在物理进程树中定位此架构进程'
                            : onViewProcess
                            ? '在物理架构树中定位此承载进程'
                            : undefined
                        }
                      >
                        <Server size={13} />
                        {proc.name} {procPort > 0 ? `(Port: ${procPort})` : '(纯客户端)'}
                      </span>
                    ) : (
                      <span className="code-color-muted code-text-xs">未装配进程</span>
                    )}
                  </td>
                  <td>{dep.description || '-'}</td>
                  {isAdmin && (
                    <td>
                      <button
                        type="button"
                        className="code-btn code-btn--danger code-btn--xs"
                        onClick={() => void onDeleteDependency(dep.id)}
                      >
                        解除
                      </button>
                    </td>
                  )}
                </tr>
              );
            })}
            {dependTable.pageItems.length === 0 && (
              <tr>
                <td colSpan={isAdmin ? 6 : 5} className="code-table-empty">
                  {dependencies.length === 0
                    ? '当前模块暂未声明任何服务依赖，点击右上角【+ 添加服务依赖】声明链路'
                    : '当前筛选条件下无匹配的服务依赖'}
                </td>
              </tr>
            )}
          </tbody>
        </table>
        <Pagination {...dependTable.paginationProps} />
      </div>
    </div>
  </>
);

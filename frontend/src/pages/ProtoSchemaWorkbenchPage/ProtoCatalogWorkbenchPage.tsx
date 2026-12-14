import { useProductContext } from '../../context/ProductContext';
import { getArchElementsTree } from '../../api/arch';
import { flattenElementsTree } from '../ArchitectureWorkbenchPage/elements';
import { DiscoveryInboxPane } from '../ArchitectureWorkbenchPage/DiscoveryInboxPane';
import { ModuleLink } from '../../components/ModuleLink';
import type { Module } from '../../types';
import React, { useCallback, useEffect, useState } from 'react';
import { useSearchParams } from 'react-router-dom';
import { Inbox, ListTree, Radar } from 'lucide-react';
import { useUrlPagination } from '../../hooks/useUrlPagination';
import { useModuleUser } from '../../context/ModuleUserContext';
import { useModuleNavigate } from '../../hooks/useModulePath';
import { useToast } from '../../utils/toast';
import * as schemaApi from '../../api/schema';
import type {
  CatalogGoldenFilter,
  CatalogServicesResponseDTO,
  ProtoCategory,
  ProtoOperation,
  ProtoSchemaLedgerItemDTO,
  ServiceContractGroupDTO,
} from '../../types';
import { UnifiedCatalogPane } from './UnifiedCatalogPane';
import { OperationMappingTable } from './OperationMappingTable';
import { OperationDocDrawer } from './OperationDocDrawer';
import { SchemaAssetInspectDrawer } from './SchemaAssetInspectDrawer';
import './ProtoDocsAndCodeViewer.css';

export type ProtoCatalogViewMode = 'radar' | 'methods' | 'inbox';

export interface ProtoCatalogWorkbenchPageProps {
  initialCatalogGroups?: ServiceContractGroupDTO[];
  initialCatalogTotal?: number;
  initialAvailableSchemas?: ProtoSchemaLedgerItemDTO[];
  initialRadarData?: CatalogServicesResponseDTO | null;
}

/**
 * 服务对齐与认领工作台 (/proto-catalog)
 * 承接「架构与契约对齐」主线，统一核查契约库、架构元素与现网服务的对齐及认领状态。
 */
export const ProtoCatalogWorkbenchPage: React.FC<ProtoCatalogWorkbenchPageProps> = ({
  initialCatalogGroups,
  initialCatalogTotal,
  initialAvailableSchemas,
  initialRadarData = null,
}) => {
  const [searchParams, setSearchParams] = useSearchParams();
  const navigate = useModuleNavigate();
  const { user } = useModuleUser();
  const toast = useToast();
  const isAdmin = Boolean(user?.is_module_admin || user?.is_super_admin);

  const rawCatalogView = searchParams.get('catalog_view');
  const radarStateQuery = searchParams.get('state') || '';
  const rawGoldenFilter = searchParams.get('golden_filter') || '';
  const goldenFilterQuery: CatalogGoldenFilter =
    rawGoldenFilter === 'UNPROTECTED_CLAIMED' ||
    rawGoldenFilter === 'PROTECTED' ||
    rawGoldenFilter === 'UNPROTECTED'
      ? rawGoldenFilter
      : '';
  const serviceNameQuery = searchParams.get('service_name') || '';
  const schemaIdQuery = searchParams.get('schema_id') || '';
  const claimedStatusQuery = searchParams.get('claimed_status');
  const searchQueryParam = searchParams.get('search') || '';

  const catalogView: ProtoCatalogViewMode =
    rawCatalogView === 'methods' || rawCatalogView === 'inbox' || rawCatalogView === 'radar'
      ? rawCatalogView : claimedStatusQuery === 'UNCLAIMED' ? 'methods' : 'radar';

  const setCatalogView = (mode: ProtoCatalogViewMode) => {
    setSearchParams((prev) => {
      const next = new URLSearchParams(prev);
      next.set('catalog_view', mode);
      next.delete('page');
      for (const k of ['kind', 'arch_process_id', 'only_mine', 'state', 'claimed_status', 'golden_filter', 'schema_id']) next.delete(k);
      if (mode === 'inbox' && serviceNameQuery) {
        next.set('search', serviceNameQuery);
        next.delete('service_name');
      }
      return next;
    });
  };

  const {
    page: catalogPage,
    pageSize: catalogPageSize,
    setPage: setCatalogPage,
    setPageSize: setCatalogPageSize,
  } = useUrlPagination({ defaultPageSize: 25 });

  const [catalogGroups, setCatalogGroups] = useState<ServiceContractGroupDTO[]>(
    initialCatalogGroups ?? []
  );
  const [totalCatalogServices, setTotalCatalogServices] = useState<number>(
    initialCatalogTotal ?? initialCatalogGroups?.length ?? 0
  );
  const [catalogLoading, setCatalogLoading] = useState(false);
  const orphanOnly = claimedStatusQuery === 'UNCLAIMED';
  const [availableSchemas, setAvailableSchemas] = useState<ProtoSchemaLedgerItemDTO[]>(
    initialAvailableSchemas ?? []
  );

  const [docDrawerOpen, setDocDrawerOpen] = useState(false);
  const [selectedOp, setSelectedOp] = useState<ProtoOperation | null>(null);

  const [inspectDrawerOpen, setInspectDrawerOpen] = useState(false);
  const [inspectSchema, setInspectSchema] = useState<ProtoSchemaLedgerItemDTO | null>(null);

  const changeSearch = (search: string) => {
    setSearchParams(prev => {
      const next = new URLSearchParams(prev);
      next.delete('service_name');
      next.delete('page');
      if (search) next.set('search', search);
      else next.delete('search');
      return next;
    }, { replace: true });
  };

  const methodsRequest = React.useRef(0);
  const loadCatalogServices = useCallback(async () => {
    const serial = ++methodsRequest.current;
    setCatalogLoading(true);
    try {
      const res = await schemaApi.listProtoServices({
        schema_id: schemaIdQuery || undefined,
        claimed_status: orphanOnly ? 'UNCLAIMED' : undefined,
        service_name: serviceNameQuery || undefined,
        search: searchQueryParam || undefined,
        page: catalogPage,
        page_size: catalogPageSize,
      });
      if (serial !== methodsRequest.current) return;
      setCatalogGroups(res.items ?? []);
      setTotalCatalogServices(res.total ?? 0);
    } catch (err) {
      if (serial === methodsRequest.current) toast.error(err instanceof Error ? err.message : '加载服务方法失败');
    } finally {
      if (serial === methodsRequest.current) setCatalogLoading(false);
    }
  }, [schemaIdQuery, orphanOnly, serviceNameQuery, searchQueryParam, catalogPage, catalogPageSize, toast]);

  useEffect(() => {
    if (catalogView !== 'methods') {
      return;
    }
    if (initialCatalogGroups === undefined) {
      void loadCatalogServices();
    }
    if (initialAvailableSchemas === undefined && availableSchemas.length === 0) {
      void schemaApi
        .listProtoSchemas({ page_size: 100, latest_only: true })
        .then((res) => setAvailableSchemas(res.items ?? []))
        .catch(() => {});
    }
  }, [
    catalogView,
    initialCatalogGroups,
    initialAvailableSchemas,
    availableSchemas.length,
    loadCatalogServices,
  ]);

  const handleInspectSchemaById = async (schemaId: string | number) => {
    const found = availableSchemas.find((item) => String(item.id) === String(schemaId));
    if (found) {
      setInspectSchema(found);
      setInspectDrawerOpen(true);
      return;
    }
    try {
      const summary = await schemaApi.getProtoSchemaSummary(schemaId);
      if (summary?.schema) {
        const item: ProtoSchemaLedgerItemDTO = {
          ...summary.schema,
          id: summary.schema.id,
          name: summary.schema.name,
          version: summary.schema.version,
          category: (summary.schema.category as ProtoCategory) || 'BUSINESS',
          file_name: summary.schema.file_name || `${summary.schema.name}.pb`,
          file_size: summary.schema.file_size || 0,
          is_active: summary.schema.is_active,
          proto_file_count: summary.proto_files.length,
          service_count: summary.services_summary.length,
          operation_count: summary.schema.operation_count || 0,
          proto_files: summary.proto_files,
          version_count: 1,
          latest_version: summary.schema.version,
          claimed_service_count: summary.services_summary.filter((s) => s.is_claimed).length,
          claimed_ratio: summary.claimed_ratio,
          resolved_dependencies: [],
        };
        setInspectSchema(item);
        setInspectDrawerOpen(true);
      }
    } catch {
      toast.error('未找到对应描述集元数据');
    }
  };

  const navigateToAssetManager = (schemaId: string | number) => {
    setInspectDrawerOpen(false);
    navigate(`/proto-pipeline?stage=publish&schema_id=${schemaId}`);
  };

  return (
    <div className="pdoc-page-shell" data-testid="proto-catalog-workbench-page">
      <div className="pdoc-page-header">
        <div className="pdoc-page-header__meta">
          <h2 className="pdoc-page-header__title">
            <Radar size={17} />
            <span>服务对齐与认领</span>
          </h2>
          <p className="pdoc-page-header__desc">
            核对共享环境的服务、接口定义和所属模块，处理认领与部署偏差。
          </p>
        </div>

        <div className="code-tab-pills" role="tablist" aria-label="服务对齐与认领视图切换">
          <button
            type="button"
            role="tab"
            data-testid="pcatalog-tab-radar"
            aria-selected={catalogView === 'radar'}
            className={`code-pill-btn ${catalogView === 'radar' ? 'code-pill-btn--active' : ''}`}
            onClick={() => setCatalogView('radar')}
          >
            <Radar size={14} /> 服务状态
          </button>
          <button type="button" role="tab" data-testid="pcatalog-tab-inbox"
            aria-selected={catalogView === 'inbox'}
            className={`code-pill-btn ${catalogView === 'inbox' ? 'code-pill-btn--active' : ''}`}
            onClick={() => setCatalogView('inbox')}>
            <Inbox size={14} />待办与认领
          </button>
          <button
            type="button"
            role="tab"
            data-testid="pcatalog-tab-methods"
            aria-selected={catalogView === 'methods'}
            className={`code-pill-btn ${catalogView === 'methods' ? 'code-pill-btn--active' : ''}`}
            onClick={() => setCatalogView('methods')}
          >
            <ListTree size={14} /> 服务方法
          </button>
        </div>
      </div>

      {catalogView === 'inbox' ? (
        <ClaimInbox isAdmin={isAdmin} />
      ) : catalogView === 'radar' ? (
        <UnifiedCatalogPane
          initialState={radarStateQuery}
          initialGoldenFilter={goldenFilterQuery}
          initialSearch={serviceNameQuery || searchQueryParam}
          onSearchChange={changeSearch}
          initialData={initialRadarData}
          isAdmin={isAdmin}
          onStateChange={(nextState) => {
            setSearchParams((prev) => {
              const next = new URLSearchParams(prev);
              next.set('catalog_view', 'radar');
              next.delete('page');
              if (nextState) next.set('state', nextState);
              else next.delete('state');
              return next;
            });
          }}
          onGoldenFilterChange={(nextFilter) => {
            setSearchParams((prev) => {
              const next = new URLSearchParams(prev);
              next.set('catalog_view', 'radar');
              next.delete('page');
              if (nextFilter) next.set('golden_filter', nextFilter);
              else next.delete('golden_filter');
              return next;
            });
          }}
        />
      ) : (
        <OperationMappingTable
          serviceGroups={catalogGroups}
          totalServices={totalCatalogServices}
          page={catalogPage}
          pageSize={catalogPageSize}
          onPageChange={setCatalogPage}
          onPageSizeChange={setCatalogPageSize}
          searchKeyword={serviceNameQuery || searchQueryParam}
          onSearchChange={changeSearch}
          loading={catalogLoading}
          onSelectOperation={(op) => {
            setSelectedOp(op);
            setDocDrawerOpen(true);
          }}
          onInspectSchema={(sid) => void handleInspectSchemaById(sid)}
          orphanOnly={orphanOnly}
          onOrphanOnlyChange={(val) => {
            setSearchParams((prev) => {
              const next = new URLSearchParams(prev);
              next.set('catalog_view', 'methods');
              if (val) next.set('claimed_status', 'UNCLAIMED');
              else next.delete('claimed_status');
              next.set('page', '1');
              return next;
            });
          }}
          selectedSchemaId={schemaIdQuery}
          onSelectSchemaId={(sid) => {
            setSearchParams((prev) => {
              const next = new URLSearchParams(prev);
              next.set('catalog_view', 'methods');
              if (sid) next.set('schema_id', sid);
              else next.delete('schema_id');
              next.set('page', '1');
              return next;
            });
          }}
          availableSchemas={availableSchemas}
        />
      )}

      <OperationDocDrawer
        open={docDrawerOpen}
        onClose={() => {
          setDocDrawerOpen(false);
          setSelectedOp(null);
        }}
        operation={selectedOp}
        isAdmin={isAdmin}
        onOperationUpdated={(updated) => {
          setCatalogGroups((prev) =>
            prev.map((grp) => ({
              ...grp,
              operations: (grp.operations || []).map((op) =>
                op.id === updated.id ? { ...op, ...updated } : op
              ),
            }))
          );
        }}
      />

      <SchemaAssetInspectDrawer
        open={inspectDrawerOpen}
        onClose={() => {
          setInspectDrawerOpen(false);
          setInspectSchema(null);
        }}
        schema={inspectSchema}
        isAdmin={isAdmin}
        onActivate={async (s) => navigateToAssetManager(s.id)}
        onDeactivate={async (s) => navigateToAssetManager(s.id)}
        onDelete={async (s) => navigateToAssetManager(s.id)}
        onNavigateToCatalog={(sid) => {
          setInspectDrawerOpen(false);
          navigate(`/proto-docs?docs_view=reference&schema_id=${sid}`);
        }}
      />
    </div>
  );
};

function ClaimInbox({ isAdmin }: { isAdmin: boolean }) {
  const { activeProductId } = useProductContext();
  const [modules, setModules] = useState<Module[]>([]);
  const [error, setError] = useState(false);
  const [revision, setRevision] = useState(0);
  useEffect(() => {
    let active = true;
    setError(false);
    setModules([]);
    void getArchElementsTree().then(res => {
      if (active) setModules(flattenElementsTree(res.items ?? []).modules);
    }).catch(() => { if (active) setError(true); });
    return () => { active = false; };
  }, [revision, activeProductId]);
  return <>
    <div className="code-workbench-subtitle">
      仅共享环境中已纳管的服务可以认领。请选择自己负责的模块或子系统，管理员可跨模块处理。
      <ModuleLink to="/architecture">查看模块负责人</ModuleLink>
      {' · '}<ModuleLink to="/discovery">核查运行环境</ModuleLink>
    </div>
    {error && <div role="alert">无法加载认领目标。
      <button type="button" className="btn btn-secondary btn-sm" onClick={() => setRevision(r => r + 1)}>重新加载</button>
    </div>}
    <DiscoveryInboxPane key={activeProductId} isAdmin={isAdmin} modules={modules} onGovernanceChanged={() => setRevision(r => r + 1)} />
  </>;
}

export default ProtoCatalogWorkbenchPage;

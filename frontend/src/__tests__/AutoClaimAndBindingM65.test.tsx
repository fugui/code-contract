import { describe, expect, it } from 'vitest';
import { renderToString } from 'react-dom/server';
import { StaticRouter } from 'react-router-dom/server';
import { ModuleUserProvider } from '../context/ModuleUserContext';
import { UnifiedCatalogPane } from '../pages/ProtoSchemaWorkbenchPage/UnifiedCatalogPane';
import { ModuleContractDetailPane } from '../pages/ArchitectureWorkbenchPage/ModuleContractDetailPane';
import { InboxSummaryBar } from '../pages/ArchitectureWorkbenchPage/DiscoveryInboxParts';
import { buildUnclaimConfirmContent } from '../pages/ArchitectureWorkbenchPage/DiscoveryInboxPane';
import type {
  CatalogServicesResponseDTO,
  CurrentUserProfile,
  FiveStateRadarDTO,
  Module,
  ModuleService,
  Process,
} from '../types';

const adminUser: CurrentUserProfile = {
  id: 1,
  username: 'admin',
  name: '平台管理员',
  roles: ['contract_admin'],
  is_super_admin: true,
  is_module_admin: true,
  required_ad_role: 'contract_admin',
};

const radar: FiveStateRadarDTO = {
  shadow_live_count: 0,
  unclaimed_orphan_count: 1,
  phantom_proto_count: 0,
  vanished_claimed_count: 0,
  placement_drift_count: 0,
  total_catalog_services: 2,
  authority_scope_only: true,
};

describe('AutoClaimAndBindingM65 (ADR-38)', () => {
  it('UnifiedCatalogPane 渲染 auto_claimed 自动认领与 claim_locked 人工锁定徽标', () => {
    const catalogData: CatalogServicesResponseDTO = {
      radar,
      total: 2,
      page: 1,
      page_size: 25,
      items: [
        {
          id: 501,
          service_name: 'OrderService-Alpha',
          source: 'CSG_DISCOVERED',
          claim_status: 'CLAIMED',
          module_id: 21,
          module_code: 'mod_alpha',
          module_name: 'Alpha业务模块',
          auto_claimed: true,
          claim_locked: false,
          proto_service_name: 'alpha.v1.OrderService',
          proto_match_confidence: 'EXACT',
          proto_status: 'CONFIRMED',
          operation_count: 2,
          shared_placement_count: 1,
          transports: ['TCP'],
          recent_rpc_count: 0,
          radar_state: 'HEALTHY',
        },
        {
          id: 502,
          service_name: 'LegacyService-Locked',
          source: 'MIGRATED',
          claim_status: 'UNCLAIMED',
          auto_claimed: false,
          claim_locked: true,
          proto_service_name: 'legacy.v1.LegacyService',
          proto_match_confidence: 'EXACT',
          proto_status: 'CONFIRMED',
          operation_count: 1,
          shared_placement_count: 1,
          transports: ['TCP'],
          recent_rpc_count: 0,
          radar_state: 'UNCLAIMED_ORPHAN',
        },
      ],
    };

    const html = renderToString(
      <StaticRouter location="/">
        <ModuleUserProvider
          value={{
            user: adminUser,
            loadingUser: false,
            isEmbedded: false,
            reloadUser: async () => {},
          }}
        >
          <UnifiedCatalogPane initialData={catalogData} isAdmin={true} />
        </ModuleUserProvider>
      </StaticRouter>
    ).replace(/<!-- -->/g, '');

    expect(html).toContain('data-testid="catalog-auto-claimed-501"');
    expect(html).toContain('自动认领');
    expect(html).toContain('data-testid="catalog-claim-locked-502"');
    expect(html).toContain('人工锁定');
  });

  it('ModuleContractDetailPane 服务列表展示自动认领与人工锁定徽标', () => {
    const mod: Module = {
      id: '21',
      subsystem_id: '10',
      code: 'mod_alpha',
      name: 'Alpha业务模块',
      module_kind: 'BUSINESS',
    };
    const services: ModuleService[] = [
      {
        id: '601',
        module_id: '21',
        service_name: 'alpha.v1.AutoSvc',
        auto_claimed: true,
        claim_locked: false,
      },
      {
        id: '602',
        module_id: '21',
        service_name: 'alpha.v1.ManualLockedSvc',
        auto_claimed: false,
        claim_locked: true,
      },
    ];
    const procs: Process[] = [];
    const noop = () => {};
    const noopAsync = async () => {};

    const html = renderToString(
      <StaticRouter location="/">
        <ModuleContractDetailPane
          modules={[mod]}
          onSelectModule={noop}
          selectedModule={mod}
          services={services}
          dependencies={[]}
          allProcesses={procs}
          isAdmin={true}
          onCreateService={noopAsync}
          onUpdateServiceIgnorePaths={noopAsync}
          onDeleteService={noopAsync}
          onCreateDependency={noopAsync}
          onDeleteDependency={noopAsync}
        />
      </StaticRouter>
    ).replace(/<!-- -->/g, '');

    expect(html).toContain('data-testid="badge-service-auto-claimed-601"');
    expect(html).toContain('data-testid="badge-service-claim-locked-602"');
    expect(html).toContain('自动认领');
    expect(html).toContain('人工锁定');
  });

  it('InboxSummaryBar 展示自动收敛汇总条且取消认领确认文案包含锁定说明', () => {
    const html = renderToString(
      <InboxSummaryBar
        summary={{
          unclaimed_count: 1,
          multi_host_count: 1,
          placement_drift_count: 0,
          dep_suggestion_count: 0,
          multi_instance_count: 0,
          auto_claimed_count: 12,
          auto_bound_process_count: 4,
          total_pending: 2,
        }}
        activeKind="ALL"
        onChange={() => {}}
      />
    ).replace(/<!-- -->/g, '');

    expect(html).toContain('data-testid="inbox-auto-converged-chip"');
    expect(html).toContain('已自动收敛: 12 服务 / 4 进程绑定');

    const msg = buildUnclaimConfirmContent('OrderService-Alpha');
    expect(msg).toContain('OrderService-Alpha');
    expect(msg).toContain('取消认领后将锁定不再自动认领');
  });
});

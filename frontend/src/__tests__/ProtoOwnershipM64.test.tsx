import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { renderToString } from 'react-dom/server';
import { StaticRouter } from 'react-router-dom/server';
import { ModuleUserProvider } from '../context/ModuleUserContext';
import { UnifiedCatalogPane } from '../pages/ProtoSchemaWorkbenchPage/UnifiedCatalogPane';
import { LivingProtoDocsPane } from '../pages/ProtoSchemaWorkbenchPage/LivingProtoDocsPane';
import { buildDocSubsystemTree } from '../pages/ProtoSchemaWorkbenchPage/docTreeBuilder';
import { ProtoOwnershipGovernanceSection } from '../pages/ArchitectureWorkbenchPage/ProtoOwnershipGovernanceSection';
import * as protoOwnershipApi from '../api/proto_ownership';
import type {
  CatalogServicesResponseDTO,
  CurrentUserProfile,
  DuplicateSuppliesResponseDTO,
  FiveStateRadarDTO,
  Module,
  ProtoDocTreeResponse,
  ProtoOwnershipGapsResponseDTO,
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

const sampleRadar: FiveStateRadarDTO = {
  shadow_live_count: 1,
  unclaimed_orphan_count: 2,
  phantom_proto_count: 0,
  vanished_claimed_count: 0,
  placement_drift_count: 0,
  total_catalog_services: 2,
  authority_scope_only: true,
};

describe('ProtoOwnershipM64 (ADR-38)', () => {
  beforeEach(() => {
    vi.restoreAllMocks();
    vi.stubGlobal('localStorage', {
      getItem: vi.fn(() => null),
      setItem: vi.fn(),
      removeItem: vi.fn(),
      clear: vi.fn(),
      key: vi.fn(() => null),
      length: 0,
    });
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it('UnifiedCatalogPane 展示设计期模块归属与子系统托底待补模块提示', () => {
    const catalogData: CatalogServicesResponseDTO = {
      radar: sampleRadar,
      total: 2,
      page: 1,
      page_size: 25,
      items: [
        {
          id: 101,
          service_name: 'order.v1.OrderQueryService',
          source: 'CSG_DISCOVERED',
          claim_status: 'UNCLAIMED',
          proto_service_name: 'order.v1.OrderQueryService',
          proto_match_confidence: 'EXACT',
          proto_status: 'CONFIRMED',
          operation_count: 3,
          shared_placement_count: 1,
          transports: ['TCP'],
          recent_rpc_count: 5,
          radar_state: 'UNCLAIMED_ORPHAN',
          design_owner_element_id: 21,
          design_owner_module_code: 'order_core',
          design_owner_module_name: '订单核心模块',
          design_owner_subsystem_id: 10,
          design_owner_subsystem_name: '交易子系统',
          owner_match_status: 'MATCHED_EXACT',
        },
        {
          id: 102,
          service_name: 'legacy.v1.FallbackService',
          source: 'CSG_DISCOVERED',
          claim_status: 'UNCLAIMED',
          proto_service_name: 'legacy.v1.FallbackService',
          proto_match_confidence: 'EXACT',
          proto_status: 'CONFIRMED',
          operation_count: 1,
          shared_placement_count: 1,
          transports: ['TCP'],
          recent_rpc_count: 0,
          radar_state: 'UNCLAIMED_ORPHAN',
          design_owner_subsystem_id: 10,
          design_owner_subsystem_name: '交易子系统',
          owner_match_status: 'MATCHED_SUBSYSTEM_FALLBACK',
          owner_gap_reason: 'NO_SUBDIR',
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

    expect(html).toContain('data-testid="catalog-design-owner-101"');
    expect(html).toContain('设计期归属: 订单核心模块');
    expect(html).toContain('data-testid="catalog-subsystem-fallback-102"');
    expect(html).toContain('子系统托底 · 待补模块');
    expect(html).toContain('子系统: 交易子系统');
  });

  it('docTreeBuilder 与 LivingProtoDocsPane 透传并渲染 SUBSYSTEM_FALLBACK 标记', () => {
    const treeResp: ProtoDocTreeResponse = {
      total_services: 1,
      total_methods: 2,
      deprecated_count: 0,
      items: [
        {
          node_key: 'sub:10',
          node_type: 'SUBSYSTEM',
          label: '交易子系统',
          subsystem_id: 10,
          has_source_info: true,
          children: [
            {
              node_key: 'schema:50',
              node_type: 'SCHEMA',
              label: 'trade-api',
              schema_id: 50,
              schema_name: 'trade-api',
              category: 'BUSINESS',
              has_source_info: true,
              children: [
                {
                  node_key: 'svc:50:trade.v1.FallbackSvc',
                  node_type: 'SERVICE',
                  label: 'FallbackSvc',
                  schema_id: 50,
                  schema_name: 'trade-api',
                  service_name: 'trade.v1.FallbackSvc',
                  method_count: 2,
                  has_source_info: true,
                  owner_source: 'SUBSYSTEM_FALLBACK',
                  owner_gap_reason: 'NO_SUBDIR',
                },
              ],
            },
          ],
        },
      ],
    };

    const branches = buildDocSubsystemTree(treeResp.items);
    const leaf = branches[0]?.schemas[0]?.directServices?.[0];
    expect(leaf?.ownerSource).toBe('SUBSYSTEM_FALLBACK');
    expect(leaf?.ownerGapReason).toBe('NO_SUBDIR');

    const html = renderToString(
      <LivingProtoDocsPane
        initialTree={treeResp}
        initialDetail={null}
        onJumpToSource={() => {}}
      />
    ).replace(/<!-- -->/g, '');

    expect(html).toContain('data-testid="doc-subsystem-fallback-trade.v1.FallbackSvc"');
    expect(html).toContain('子系统托底 · 待补模块');
  });

  it('ProtoOwnershipGovernanceSection 渲染缺口报表、歧义裁决、重复供给双出口及管理员权限控制', () => {
    const gaps: ProtoOwnershipGapsResponseDTO = {
      product_id: 1,
      summary: {
        total_files: 20,
        matched_exact_files: 12,
        matched_repo_root_files: 1,
        subsystem_fallback_files: 3,
        ambiguous_files: 1,
        exempt_shared_base_files: 2,
        external_copy_files: 1,
        unmatched_no_repo_module_files: 0,
        unmatched_no_subdir_files: 3,
        pending_files: 0,
        total_gap_files: 4,
        module_coverage_ratio: 0.65,
        effective_coverage_ratio: 0.85,
        status_counts: {
          MATCHED_EXACT: 12,
          MATCHED_REPO_ROOT: 1,
          MATCHED_SUBSYSTEM_FALLBACK: 3,
          AMBIGUOUS: 1,
          EXEMPT_SHARED_BASE: 2,
          EXTERNAL_COPY: 1,
        },
      },
      subsystems: [
        {
          subsystem_element_id: 10,
          subsystem_code: 'SUB_TRADE',
          subsystem_name: '交易子系统',
          total_files: 10,
          matched_exact_files: 7,
          gap_file_count: 3,
          coverage_ratio: 0.7,
          repos: [
            {
              git_repo_id: 301,
              platform_repo_id: 8001,
              repo_name: 'trade-service-repo',
              subsystem_element_id: 10,
              subsystem_code: 'SUB_TRADE',
              subsystem_name: '交易子系统',
              total_files: 10,
              matched_exact_files: 7,
              gap_file_count: 3,
              primary_gap_reason: 'NO_SUBDIR',
              status_counts: { MATCHED_SUBSYSTEM_FALLBACK: 3 },
            },
          ],
        },
      ],
      ambiguous_files: [
        {
          proto_file_id: 7001,
          file_path: 'services/shared/order.proto',
          repo_file_path: 'services/shared/order.proto',
          owner_match_status: 'AMBIGUOUS',
          owner_gap_reason: 'AMBIGUOUS',
          candidates: [
            { element_id: 31, code: 'mod_a', name: '订单模块A', subdir: 'services' },
            { element_id: 32, code: 'mod_b', name: '订单模块B', subdir: 'services/shared' },
          ],
        },
      ],
    };

    const duplicates: DuplicateSuppliesResponseDTO = {
      product_id: 1,
      total: 1,
      items: [
        {
          logical_path: 'google/protobuf/timestamp.proto',
          repo_count: 2,
          file_copies: 2,
          content_identical: true,
          has_manual_owner: false,
          recommended_action: 'EXEMPT_OR_REMEDIATE',
          candidates: [
            {
              proto_file_id: 8001,
              git_repo_id: 301,
              platform_repo_id: 8001,
              repo_name: 'repo-alpha',
              bundle_id: 11,
              repo_file_path: 'third_party/google/protobuf/timestamp.proto',
              clean_rel_path: 'google/protobuf/timestamp.proto',
              content_sha256: 'abc',
              is_winner: true,
            },
            {
              proto_file_id: 8002,
              git_repo_id: 302,
              platform_repo_id: 8002,
              repo_name: 'repo-beta',
              bundle_id: 12,
              repo_file_path: 'third_party/google/protobuf/timestamp.proto',
              clean_rel_path: 'google/protobuf/timestamp.proto',
              content_sha256: 'abc',
              is_winner: false,
            },
          ],
        },
      ],
    };

    const modules: Module[] = [
      { id: '31', subsystem_id: '10', code: 'mod_a', name: '订单模块A' },
      { id: '32', subsystem_id: '10', code: 'mod_b', name: '订单模块B' },
    ];

    const adminHtml = renderToString(
      <ProtoOwnershipGovernanceSection
        isAdmin={true}
        modules={modules}
        initialGaps={gaps}
        initialDuplicates={duplicates}
      />
    ).replace(/<!-- -->/g, '');

    expect(adminHtml).toContain('data-testid="proto-ownership-governance-section"');
    expect(adminHtml).toContain('模块覆盖率 65%');
    expect(adminHtml).toContain('有效覆盖率 85%');
    expect(adminHtml).toContain('待补缺口 4');
    expect(adminHtml).toContain('data-testid="proto-ownership-export-csv-btn"');
    expect(adminHtml).toContain('data-testid="proto-ownership-reconcile-btn"');
    expect(adminHtml).toContain('trade-service-repo');
    expect(adminHtml).toContain('data-testid="proto-ownership-ambiguous-row-7001"');
    expect(adminHtml).toContain('data-testid="proto-ownership-override-btn-7001"');
    expect(adminHtml).toContain('data-testid="dup-supply-exempt-google/protobuf/timestamp.proto"');
    expect(adminHtml).toContain('data-testid="dup-supply-remediate-google/protobuf/timestamp.proto"');

    // 非管理员仅可见只读缺口与导出 CSV，写操作按钮隐藏
    const viewerHtml = renderToString(
      <ProtoOwnershipGovernanceSection
        isAdmin={false}
        modules={modules}
        initialGaps={gaps}
        initialDuplicates={duplicates}
      />
    ).replace(/<!-- -->/g, '');

    expect(viewerHtml).toContain('data-testid="proto-ownership-export-csv-btn"');
    expect(viewerHtml).not.toContain('data-testid="proto-ownership-reconcile-btn"');
    expect(viewerHtml).not.toContain('data-testid="proto-ownership-override-btn-7001"');
    expect(viewerHtml).not.toContain('data-testid="dup-supply-exempt-google/protobuf/timestamp.proto"');
    expect(viewerHtml).not.toContain('data-testid="dup-supply-remediate-google/protobuf/timestamp.proto"');
  });

  it('proto_ownership API 客户端正确构造请求路径、方法与查询参数', async () => {
    const fetchMock = vi.spyOn(globalThis, 'fetch').mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input.toString();
      if (url.includes('format=csv')) {
        return new Response('subsystem_code,repo_name\nSUB_A,repo-1\n', {
          status: 200,
          headers: { 'Content-Type': 'text/csv' },
        });
      }
      return new Response(JSON.stringify({ ok: true, processed_count: 5 }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    });

    await protoOwnershipApi.reconcileProtoOwnership([11, 22]);
    expect(fetchMock).toHaveBeenCalledWith(
      '/api/proto-ownership/reconcile',
      expect.objectContaining({
        method: 'POST',
        body: JSON.stringify({ git_repo_ids: [11, 22] }),
      })
    );

    await protoOwnershipApi.getProtoOwnershipGaps({ subsystem_id: 10, gap_reason: 'NO_SUBDIR' });
    expect(fetchMock).toHaveBeenCalledWith(
      '/api/proto-ownership/gaps?subsystem_id=10&gap_reason=NO_SUBDIR',
      expect.anything()
    );

    const csv = await protoOwnershipApi.exportProtoOwnershipGapsCSV({ subsystem_id: 10 });
    expect(csv).toContain('subsystem_code,repo_name');
    expect(fetchMock).toHaveBeenCalledWith(
      '/api/proto-ownership/gaps?subsystem_id=10&format=csv',
      expect.objectContaining({ method: 'GET' })
    );

    await protoOwnershipApi.overrideProtoFileOwnership(99, {
      owner_element_id: 31,
      rationale: 'manual',
    });
    expect(fetchMock).toHaveBeenCalledWith(
      '/api/proto-files/99/ownership',
      expect.objectContaining({
        method: 'PUT',
        body: JSON.stringify({ owner_element_id: 31, rationale: 'manual' }),
      })
    );

    await protoOwnershipApi.exemptDuplicateSupplies({ logical_paths: ['common/base.proto'] });
    expect(fetchMock).toHaveBeenCalledWith(
      '/api/proto-ownership/duplicate-supplies/exempt',
      expect.objectContaining({
        method: 'POST',
        body: JSON.stringify({ logical_paths: ['common/base.proto'] }),
      })
    );

    await protoOwnershipApi.remediateDuplicateSupplies({
      logical_paths: ['biz/dup.proto'],
      target_git_repo_ids: [302],
    });
    expect(fetchMock).toHaveBeenCalledWith(
      '/api/proto-ownership/duplicate-supplies/remediate',
      expect.objectContaining({
        method: 'POST',
        body: JSON.stringify({ logical_paths: ['biz/dup.proto'], target_git_repo_ids: [302] }),
      })
    );
  });
});

import { describe, it, expect } from 'vitest';
import { renderToString } from 'react-dom/server';
import { MemoryRouter } from 'react-router-dom';
import { contractMenuConfig, DEFAULT_ENTRY_PATH, DEFAULT_STANDALONE_PATH } from '../menu';
import { EmbeddedRoutes, ProtoDocsRouteWrapper, ProtoSourcesRouteWrapper, SchemasRouteWrapper } from '../App';

function getRedirectTarget(html: string): string | null {
  const match = html.match(/data-testid="legacy-redirect"[^>]*data-target="([^"]+)"/);
  return match ? match[1].replace(/&amp;/g, '&') : null;
}

export function testMenuStructure_SixGroupsFourteenItems_ThreeLinesIA(): void {
  // 1. 严格包含 全局概览、契约库与构建、架构与契约对齐、调用核验与回归、开发合规、系统与环境 6 个分组
  expect(contractMenuConfig.groups.length).toBe(6);
  expect(contractMenuConfig.groups[0].title).toBe('全局概览');
  expect(contractMenuConfig.groups[1].title).toBe('契约库与构建');
  expect(contractMenuConfig.groups[2].title).toBe('架构与契约对齐');
  expect(contractMenuConfig.groups[3].title).toBe('调用核验与回归');
  expect(contractMenuConfig.groups[4].title).toBe('开发合规');
  expect(contractMenuConfig.groups[5].title).toBe('系统与环境');

  const allItems = contractMenuConfig.groups.flatMap((g) => g.items);
  // 严格共 16 个子项 (ADR-32 M49 新增 /ci-gates，ADR-35 M59 新增 /proto-remediation)
  expect(allItems.length).toBe(16);

  const group0Paths = contractMenuConfig.groups[0].items.map((i) => i.path);
  expect(group0Paths).toEqual(['/dashboard']);
  expect(contractMenuConfig.groups[0].items[0].label).toBe('治理大盘');

  const group1Paths = contractMenuConfig.groups[1].items.map((i) => i.path);
  expect(group1Paths).toEqual(['/proto-pipeline', '/proto-docs']);
  expect(contractMenuConfig.groups[1].items[0].label).toBe('契约入库流水线');
  expect(contractMenuConfig.groups[1].items[1].label).toBe('契约库');

  const group2Paths = contractMenuConfig.groups[2].items.map((i) => i.path);
  expect(group2Paths).toEqual(['/discovery', '/proto-catalog', '/architecture', '/topology']);
  expect(contractMenuConfig.groups[2].items[0].label).toBe('现网发现');
  expect(contractMenuConfig.groups[2].items[1].label).toBe('契约认领与雷达');
  expect(contractMenuConfig.groups[2].items[2].label).toBe('架构元素');
  expect(contractMenuConfig.groups[2].items[3].label).toBe('架构拓扑');

  const group3Paths = contractMenuConfig.groups[3].items.map((i) => i.path);
  expect(group3Paths).toEqual(['/record', '/call-chains', '/golden-suites', '/replay']);
  expect(contractMenuConfig.groups[3].items[0].label).toBe('调用采集');
  expect(contractMenuConfig.groups[3].items[1].label).toBe('调用链分析');
  expect(contractMenuConfig.groups[3].items[2].label).toBe('黄金用例库');
  expect(contractMenuConfig.groups[3].items[3].label).toBe('防劣化回归');

  const group4Paths = contractMenuConfig.groups[4].items.map((i) => i.path);
  expect(group4Paths).toEqual(['/proto-governance', '/proto-remediation', '/ci-gates']);
  expect(contractMenuConfig.groups[4].items[0].label).toBe('规范与 MR 门禁');
  expect(contractMenuConfig.groups[4].items[1].label).toBe('源码整改建议');
  expect(contractMenuConfig.groups[4].items[2].label).toBe('CI 回归门禁');

  const group5Paths = contractMenuConfig.groups[5].items.map((i) => i.path);
  expect(group5Paths).toEqual(['/agents', '/admin/settings']);
  expect(contractMenuConfig.groups[5].items[0].label).toBe('Agent 与进程');
  expect(contractMenuConfig.groups[5].items[1].label).toBe('模块参数配置');

  // 2. 模块根默认路径 path === '/contract/dashboard'
  expect(DEFAULT_ENTRY_PATH).toBe('/contract/dashboard');
  expect(contractMenuConfig.defaultPath).toBe('/contract/dashboard');
  expect(DEFAULT_STANDALONE_PATH).toBe('/dashboard');

  // 仅 /admin/settings (或 /contract/admin/settings) 标记 adminOnly: true
  allItems.forEach((item) => {
    if (item.path === '/admin/settings' || item.path === '/contract/admin/settings') {
      expect(item.adminOnly).toBe(true);
    } else {
      expect(Boolean(item.adminOnly)).toBe(false);
    }
  });
}

export function testLegacyDeepLinks_LosslessRedirect(): void {
  // 1. /call-chains?session_id=s1 直接渲染调用链分析工作台（无重定向垫片）
  {
    const html = renderToString(
      <MemoryRouter initialEntries={['/call-chains?session_id=s1']}>
        <EmbeddedRoutes />
      </MemoryRouter>
    );
    expect(getRedirectTarget(html)).toBeNull();
  }

  // 2. /architecture?tab=physical&session_id=s1 重定向至 /topology?view=PHYSICAL&session_id=s1
  {
    const html = renderToString(
      <MemoryRouter initialEntries={['/architecture?tab=physical&session_id=s1']}>
        <EmbeddedRoutes />
      </MemoryRouter>
    );
    expect(getRedirectTarget(html)).toBe('/contract/topology?session_id=s1&view=PHYSICAL');
  }

  // 3. / 自动落地至 /dashboard (嵌入模式下为 /contract/dashboard)
  {
    const html = renderToString(
      <MemoryRouter initialEntries={['/']}>
        <EmbeddedRoutes />
      </MemoryRouter>
    );
    expect(getRedirectTarget(html)).toBe('/contract/dashboard');
  }

  // 4. /sessions?page=1 自动落地至 /record (保留 query 参数)
  {
    const html = renderToString(
      <MemoryRouter initialEntries={['/sessions?page=1']}>
        <EmbeddedRoutes />
      </MemoryRouter>
    );
    expect(getRedirectTarget(html)).toBe('/contract/record?page=1');
  }

  // 5. ADR-29 / ADR-30: /schemas*、/proto-sources*、/proto-docs?docs_view=catalog 全量无损重映射（含 Hash）
  const schemaRedirectCases: Array<{ from: string; expectedEmbeddedTarget: string }> = [
    {
      from: '/schemas?tab=docs&service_name=demo.billing.v1.BillingService',
      expectedEmbeddedTarget: '/contract/proto-docs?service_name=demo.billing.v1.BillingService&docs_view=reference',
    },
    {
      from: '/schemas?tab=catalog&claimed_status=UNCLAIMED',
      expectedEmbeddedTarget: '/contract/proto-catalog?claimed_status=UNCLAIMED',
    },
    {
      from: '/schemas?tab=graph',
      expectedEmbeddedTarget: '/contract/proto-docs?docs_view=graph',
    },
    {
      from: '/schemas?tab=sources&file_id=501#L42',
      expectedEmbeddedTarget: '/contract/proto-docs?file_id=501&docs_view=sources#L42',
    },
    {
      from: '/schemas?tab=mr-gates&runId=102',
      expectedEmbeddedTarget: '/contract/proto-governance?runId=102&gov_tab=mr-gates',
    },
    {
      from: '/schemas?tab=lint-rules',
      expectedEmbeddedTarget: '/contract/proto-governance?gov_tab=rules',
    },
    {
      from: '/schemas?tab=lint-vocab',
      expectedEmbeddedTarget: '/contract/proto-governance?gov_tab=vocab',
    },
    {
      from: '/schemas?tab=lint-report',
      expectedEmbeddedTarget: '/contract/proto-governance?gov_tab=report',
    },
    {
      from: '/schemas',
      expectedEmbeddedTarget: '/contract/proto-pipeline?stage=publish',
    },
    {
      from: '/schemas?tab=assets&schema_id=9',
      expectedEmbeddedTarget: '/contract/proto-pipeline?schema_id=9&stage=publish',
    },
    {
      from: '/schemas?active_only=true&search=Sync',
      expectedEmbeddedTarget: '/contract/proto-pipeline?active_only=true&search=Sync&stage=publish',
    },
    {
      from: '/proto-sources?view=governance&repo_id=3',
      expectedEmbeddedTarget: '/contract/proto-pipeline?repo_id=3',
    },
    {
      from: '/proto-sources?file_id=501#L42',
      expectedEmbeddedTarget: '/contract/proto-docs?file_id=501&docs_view=sources#L42',
    },
    {
      from: '/proto-docs?docs_view=catalog&claimed_status=UNCLAIMED',
      expectedEmbeddedTarget: '/contract/proto-catalog?claimed_status=UNCLAIMED',
    },
    {
      from: '/proto-docs?state=SHADOW_LIVE',
      expectedEmbeddedTarget: '/contract/proto-catalog?state=SHADOW_LIVE',
    },
  ];

  for (const testCase of schemaRedirectCases) {
    const html = renderToString(
      <MemoryRouter initialEntries={[testCase.from]}>
        <EmbeddedRoutes />
      </MemoryRouter>
    );
    expect(getRedirectTarget(html)).toBe(testCase.expectedEmbeddedTarget);
  }

  // 6. Standalone 模式下的包装器同样保持无损跳转
  {
    const html = renderToString(
      <MemoryRouter initialEntries={['/schemas?tab=sources&file_id=88#L19']}>
        <SchemasRouteWrapper />
      </MemoryRouter>
    );
    expect(getRedirectTarget(html)).toBe('/proto-docs?file_id=88&docs_view=sources#L19');

    const srcHtml = renderToString(
      <MemoryRouter initialEntries={['/proto-sources?repo_id=7']}>
        <ProtoSourcesRouteWrapper />
      </MemoryRouter>
    );
    expect(getRedirectTarget(srcHtml)).toBe('/proto-docs?repo_id=7&docs_view=sources');

    const docsCatHtml = renderToString(
      <MemoryRouter initialEntries={['/proto-docs?docs_view=catalog-ops&claimed_status=UNCLAIMED']}>
        <ProtoDocsRouteWrapper />
      </MemoryRouter>
    );
    expect(getRedirectTarget(docsCatHtml)).toBe('/proto-catalog?claimed_status=UNCLAIMED');

    const assetsHtml = renderToString(
      <MemoryRouter initialEntries={['/schemas?tab=assets&schema_id=12']}>
        <SchemasRouteWrapper />
      </MemoryRouter>
    );
    expect(getRedirectTarget(assetsHtml)).toBe('/proto-pipeline?schema_id=12&stage=publish');
  }

  // 7. /proto-pipeline 与 /proto-catalog 直达工作台挂载校验
  {
    const pipelineHtml = renderToString(
      <MemoryRouter initialEntries={['/proto-pipeline']}>
        <EmbeddedRoutes />
      </MemoryRouter>
    );
    expect(getRedirectTarget(pipelineHtml)).toBeNull();
    expect(pipelineHtml).toContain('proto-pipeline-workbench-page');
    expect(pipelineHtml).not.toContain('上传描述集 (.pb)');

    const catalogHtml = renderToString(
      <MemoryRouter initialEntries={['/proto-catalog']}>
        <EmbeddedRoutes />
      </MemoryRouter>
    );
    expect(getRedirectTarget(catalogHtml)).toBeNull();
    expect(catalogHtml).toContain('proto-catalog-workbench-page');
  }

  // 8. 独立路由 /proto-docs、/proto-governance 正常直达，且不再渲染全局 .pb 上传按钮
  {
    const docsHtml = renderToString(
      <MemoryRouter initialEntries={['/proto-docs']}>
        <EmbeddedRoutes />
      </MemoryRouter>
    );
    expect(getRedirectTarget(docsHtml)).toBeNull();
    expect(docsHtml).toContain('proto-docs-workbench-page');
    expect(docsHtml).not.toContain('上传描述集 (.pb)');

    const govHtml = renderToString(
      <MemoryRouter initialEntries={['/proto-governance']}>
        <EmbeddedRoutes />
      </MemoryRouter>
    );
    expect(getRedirectTarget(govHtml)).toBeNull();
    expect(govHtml).toContain('proto-governance-workbench-page');
    expect(govHtml).not.toContain('上传描述集 (.pb)');

    const remHtml = renderToString(
      <MemoryRouter initialEntries={['/proto-remediation']}>
        <EmbeddedRoutes />
      </MemoryRouter>
    );
    expect(getRedirectTarget(remHtml)).toBeNull();
    expect(remHtml).toContain('proto-remediation-workbench-page');

    const discHtml = renderToString(
      <MemoryRouter initialEntries={['/discovery']}>
        <EmbeddedRoutes />
      </MemoryRouter>
    );
    expect(getRedirectTarget(discHtml)).toBeNull();
    expect(discHtml).toContain('discovery-workbench-page');
  }
}

describe('MenuAndLegacyRoutes Test Suite', () => {
  it('TC-MENU-01: 六组十四项菜单结构（两条主线 + 开发合规线）与 /dashboard 默认落地路径校验', () => {
    testMenuStructure_SixGroupsFourteenItems_ThreeLinesIA();
  });

  it('TC-MENU-02: 历史旧路由、/proto-sources 与 /schemas?tab=* 带参及 Hash 无损平滑重定向校验', () => {
    testLegacyDeepLinks_LosslessRedirect();
  });
});

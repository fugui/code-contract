import { describe, expect, it } from 'vitest';
import { renderToString } from 'react-dom/server';
import { resolveEdgeVisualStyle } from '../components/ArchCanvas/layout/layoutProcessor';
import { detectCycles } from '../components/ArchCanvas/model/metrics';
import { ArchCanvasToolbar } from '../components/ArchCanvas/panels/ArchCanvasToolbar';
import { EdgeDetailDrawer } from '../components/ArchCanvas/panels/EdgeDetailDrawer';
import type { GraphNode, RollupEdgeModel } from '../types/topology_graph';

function makeRollupEdge(
  id: string,
  source: string,
  target: string,
  kind: RollupEdgeModel['kind'] = 'CROSS_PROCESS',
  services: RollupEdgeModel['services'] = []
): RollupEdgeModel {
  return {
    id,
    source,
    target,
    kind,
    services,
    rawEdges: [],
  };
}

describe('M66 Frontend Topology Automation & SCHEMA_IMPORT', () => {
  it('resolves SCHEMA_IMPORT edge visual style with dashed cyan info stroke', () => {
    const style = resolveEdgeVisualStyle({ kind: 'SCHEMA_IMPORT' });
    expect(style.statusClass).toBe('code-arch-edge--schema-import');
    expect(style.strokeColor).toBe('var(--color-info)');
    expect(style.strokeDasharray).toBe('2 4');
  });

  it('isolates SCHEMA_IMPORT edges from cycle detection', () => {
    const visibleIds = ['mod:1', 'mod:2', 'mod:3'];

    // Pure SCHEMA_IMPORT cycle must not be flagged as cycle
    const schemaOnly = detectCycles(visibleIds, [
      makeRollupEdge('s1', 'mod:1', 'mod:2', 'SCHEMA_IMPORT'),
      makeRollupEdge('s2', 'mod:2', 'mod:1', 'SCHEMA_IMPORT'),
    ]);
    expect(schemaOnly.cycleNodeIds.size).toBe(0);
    expect(schemaOnly.edges.every((e) => e.isCycle === false)).toBe(true);

    // Mixed CROSS_PROCESS cycle + SCHEMA_IMPORT edge: only CROSS_PROCESS cycle is flagged
    const mixed = detectCycles(visibleIds, [
      makeRollupEdge('r1', 'mod:1', 'mod:2', 'CROSS_PROCESS'),
      makeRollupEdge('r2', 'mod:2', 'mod:1', 'CROSS_PROCESS'),
      makeRollupEdge('s3', 'mod:2', 'mod:3', 'SCHEMA_IMPORT'),
    ]);
    expect(mixed.cycleNodeIds.has('mod:1')).toBe(true);
    expect(mixed.cycleNodeIds.has('mod:2')).toBe(true);
    expect(mixed.cycleNodeIds.has('mod:3')).toBe(false);
    expect(mixed.edges.find((e) => e.id === 'r1')?.isCycle).toBe(true);
    expect(mixed.edges.find((e) => e.id === 'r2')?.isCycle).toBe(true);
    expect(mixed.edges.find((e) => e.id === 's3')?.isCycle).toBe(false);
  });

  it('renders toggle-schema-imports checkbox in LOGICAL ArchCanvasToolbar', () => {
    const noop = () => {};
    const html = renderToString(
      <ArchCanvasToolbar
        view="LOGICAL"
        onViewChange={noop}
        depthLevel={2}
        maxDepth={3}
        onDepthLevelChange={noop}
        wheelAutoExpand={false}
        onToggleWheelAutoExpand={noop}
        onResetLayout={noop}
        searchKeyword=""
        onSearchChange={noop}
        sessions={[]}
        selectedSessionId={null}
        onSelectSession={noop}
        stats={{
          subsystems: 1,
          functionalGroups: 1,
          modules: 2,
          processGroups: 0,
          processes: 0,
          externals: 0,
          unreg: 0,
          edgeCount: 1,
        }}
        showRealization={false}
        onToggleShowRealization={noop}
        showSchemaImports={true}
        onToggleShowSchemaImports={noop}
        contractMode="AGG"
        onContractModeChange={noop}
      />
    );

    expect(html).toContain('data-testid="toggle-schema-imports"');
    expect(html).toContain('SCHEMA_IMPORT');
  });

  it('renders AUTO_CSG_SYNTH badge and admin-only override controls in EdgeDetailDrawer', () => {
    const nodeMap = new Map<string, GraphNode>([
      [
        'mod:10',
        {
          id: 'mod:10',
          type: 'MODULE',
          entity_id: 10,
          name: 'OrderModule',
          code: 'order-mod',
          parent_id: 'sub:1',
          ancestors: ['sub:1'],
          depth: 2,
          sort_order: 1,
        },
      ],
      [
        'mod:20',
        {
          id: 'mod:20',
          type: 'MODULE',
          entity_id: 20,
          name: 'PayModule',
          code: 'pay-mod',
          parent_id: 'sub:1',
          ancestors: ['sub:1'],
          depth: 2,
          sort_order: 2,
        },
      ],
    ]);

    const autoEdge = makeRollupEdge('edge:10->20', 'mod:10', 'mod:20', 'CROSS_PROCESS', [
      {
        service_id: 101,
        service_name: 'PayService-prod',
        contract_id: 1,
        dep_source: 'AUTO_CSG_SYNTH',
      },
    ]);
    autoEdge.rawEdges = [
      {
        id: 'raw:10->20',
        source_node_id: 'mod:10',
        target_node_id: 'mod:20',
        kind: 'CROSS_PROCESS',
        src_module_id: 10,
        dst_module_id: 20,
        dep_source: 'AUTO_CSG_SYNTH',
        services: autoEdge.services,
      },
    ];

    const noopAsync = async () => {};
    const noop = () => {};

    const adminHtml = renderToString(
      <EdgeDetailDrawer
        open={true}
        onClose={noop}
        edge={autoEdge}
        nodeMap={nodeMap}
        isAdmin={true}
        onOverrideAutoDep={noopAsync}
      />
    );
    expect(adminHtml).toContain('data-testid="edge-dep-source-auto"');
    expect(adminHtml).toContain('自动推导');
    expect(adminHtml).toContain('data-testid="edge-override-ignore-101"');
    expect(adminHtml).toContain('data-testid="edge-override-violation-101"');

    const userHtml = renderToString(
      <EdgeDetailDrawer
        open={true}
        onClose={noop}
        edge={autoEdge}
        nodeMap={nodeMap}
        isAdmin={false}
        onOverrideAutoDep={noopAsync}
      />
    );
    expect(userHtml).toContain('data-testid="edge-dep-source-auto"');
    expect(userHtml).not.toContain('data-testid="edge-override-ignore-101"');
    expect(userHtml).not.toContain('data-testid="edge-override-violation-101"');

    const manualEdge = makeRollupEdge('edge:10->20:manual', 'mod:10', 'mod:20', 'CROSS_PROCESS', [
      {
        service_id: 102,
        service_name: 'OrderService-prod',
        dep_source: 'MANUAL',
      },
    ]);
    manualEdge.rawEdges = [
      {
        id: 'raw:10->20:manual',
        source_node_id: 'mod:10',
        target_node_id: 'mod:20',
        kind: 'CROSS_PROCESS',
        dep_source: 'MANUAL',
        decision_locked: true,
        services: manualEdge.services,
      },
    ];
    const manualHtml = renderToString(
      <EdgeDetailDrawer
        open={true}
        onClose={noop}
        edge={manualEdge}
        nodeMap={nodeMap}
        isAdmin={true}
        onOverrideAutoDep={noopAsync}
      />
    );
    expect(manualHtml).toContain('data-testid="edge-dep-source-manual"');
    expect(manualHtml).toContain('人工锁定');
    expect(manualHtml).not.toContain('data-testid="edge-override-ignore-102"');

    const schemaEdge = makeRollupEdge('schema:10->20', 'mod:10', 'mod:20', 'SCHEMA_IMPORT', [
      {
        service_id: 0,
        service_name: 'pay/common.proto',
        dep_source: 'SCHEMA_IMPORT',
      },
    ]);
    const schemaHtml = renderToString(
      <EdgeDetailDrawer
        open={true}
        onClose={noop}
        edge={schemaEdge}
        nodeMap={nodeMap}
        isAdmin={true}
        onOverrideAutoDep={noopAsync}
      />
    );
    expect(schemaHtml).toContain('data-testid="edge-schema-import-readonly-banner"');
    expect(schemaHtml).toContain('只读 Proto 模型引用图层');
  });
});

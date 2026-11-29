import { describe, it, expect } from 'vitest';
import type { GraphNode, GraphEdge, ExpandStateMap } from '../types/topology_graph';
import type { ConsistencyReportDTO } from '../types/recording';
import { buildTreeIndex, findLCA, getFullAncestry } from '../components/ArchCanvas/model/hierarchy';
import { rep, rollupEdges, aggregateRollup, mergeStatus, STATUS_PRIORITY } from '../components/ArchCanvas/model/rollup';
import { synthesizeOverlay } from '../components/ArchCanvas/model/overlay';
import { detectCycles } from '../components/ArchCanvas/model/metrics';
import {
  processLayoutCoordinates,
  resolveEdgeVisualStyle,
  getNodeDimensions,
  selectOptimalHandles,
  computeEdgeSiblingOffsets,
  type NodeRect,
} from '../components/ArchCanvas/layout/layoutProcessor';
import { buildElkGraph } from '../components/ArchCanvas/layout/useElkLayout';
import type { ElkNode } from 'elkjs';

describe('ArchCanvasRollup Model Suite', () => {
  // 模拟基础逻辑树节点: 2 个子系统 (sub_1, sub_2), 2 个功能组 (grp_11, grp_21), 4 个模块 (mod_101, mod_102, mod_201, mod_202)
  const mockNodes: GraphNode[] = [
    {
      id: 'sub_1',
      type: 'SUBSYSTEM',
      depth: 0,
      ancestors: [],
      name: '交易子系统',
      sort_order: 1,
    },
    {
      id: 'grp_11',
      type: 'FUNCTIONAL_GROUP',
      parent_id: 'sub_1',
      depth: 1,
      ancestors: ['sub_1'],
      name: '订单组',
      sort_order: 1,
    },
    {
      id: 'mod_101',
      type: 'MODULE',
      parent_id: 'grp_11',
      depth: 2,
      ancestors: ['sub_1', 'grp_11'],
      entity_id: 101,
      code: 'MOD_ORDER_CREATOR',
      name: '下单模块',
      sort_order: 1,
    },
    {
      id: 'mod_102',
      type: 'MODULE',
      parent_id: 'grp_11',
      depth: 2,
      ancestors: ['sub_1', 'grp_11'],
      entity_id: 102,
      code: 'MOD_ORDER_PAYER',
      name: '支付模块',
      sort_order: 2,
    },
    {
      id: 'sub_2',
      type: 'SUBSYSTEM',
      depth: 0,
      ancestors: [],
      name: '风控子系统',
      sort_order: 2,
    },
    {
      id: 'grp_21',
      type: 'FUNCTIONAL_GROUP',
      parent_id: 'sub_2',
      depth: 1,
      ancestors: ['sub_2'],
      name: '风控组',
      sort_order: 1,
    },
    {
      id: 'mod_201',
      type: 'MODULE',
      parent_id: 'grp_21',
      depth: 2,
      ancestors: ['sub_2', 'grp_21'],
      entity_id: 201,
      code: 'MOD_RISK_CHECKER',
      name: '风控检测模块',
      sort_order: 1,
    },
    {
      id: 'mod_202',
      type: 'MODULE',
      parent_id: 'grp_21',
      depth: 2,
      ancestors: ['sub_2', 'grp_21'],
      entity_id: 202,
      code: 'MOD_RISK_AUDITOR',
      name: '风控审计模块',
      sort_order: 2,
    },
  ];

  const nodeMap = new Map(mockNodes.map((n) => [n.id, n]));

  // 1. 测试代表节点查找与 LCA
  it('hierarchy: tests buildTreeIndex, getFullAncestry, and findLCA', () => {
    const tree = buildTreeIndex(mockNodes);
    expect(tree.rootNodes.length).toBe(2);
    expect(tree.childrenMap.get('sub_1')?.length).toBe(1);
    expect(tree.childrenMap.get('grp_11')?.length).toBe(2);

    expect(getFullAncestry('mod_101', nodeMap)).toEqual(['sub_1', 'grp_11', 'mod_101']);
    expect(getFullAncestry('unknown_node', nodeMap)).toEqual(['unknown_node']);

    // 同组内模块 LCA 应为 grp_11
    expect(findLCA(['mod_101', 'mod_102'], nodeMap)).toBe('grp_11');
    // 跨子系统模块无共同祖先，返回 null
    expect(findLCA(['mod_101', 'mod_201'], nodeMap)).toBeNull();
    // 单节点 LCA 为其自身
    expect(findLCA(['mod_101'], nodeMap)).toBe('mod_101');
    expect(findLCA([], nodeMap)).toBeNull();
  });

  // 2. 测试代表节点 rep() 逻辑
  it('rep: correctly resolves representative visible ancestor', () => {
    const expandState: ExpandStateMap = {};
    // L0 全部折叠态: 模块代表节点为顶层 sub_1
    expect(rep('mod_101', expandState, nodeMap)).toBe('sub_1');
    expect(rep('sub_1', expandState, nodeMap)).toBe('sub_1');

    // 展开 sub_1 后，其代表节点下钻到 grp_11
    expandState['sub_1'] = true;
    expect(rep('mod_101', expandState, nodeMap)).toBe('grp_11');

    // 再展开 grp_11 后，代表节点为模块自身
    expandState['grp_11'] = true;
    expect(rep('mod_101', expandState, nodeMap)).toBe('mod_101');
  });

  // 3. AC-M6-01.1: 顶层全部折叠与容器内部调用角标累计
  it('testRollup_AllCollapsedAndInternalBadge', () => {
    const expandState: ExpandStateMap = {}; // L0 折叠态

    const testEdges: GraphEdge[] = [
      // 跨子系统调用: mod_101 -> mod_201
      {
        id: 'edge_1',
        kind: 'CROSS_PROCESS',
        source_node_id: 'mod_101',
        target_node_id: 'mod_201',
        src_module_id: 101,
        dst_module_id: 201,
        services: [{ service_name: 'risk.v1.Check' }],
      },
      // 同子系统内部调用: mod_101 -> mod_102
      {
        id: 'edge_2',
        kind: 'INTRA_PROCESS',
        source_node_id: 'mod_101',
        target_node_id: 'mod_102',
        src_module_id: 101,
        dst_module_id: 102,
        services: [{ service_name: 'order.v1.Pay' }],
      },
    ];

    const result = rollupEdges(mockNodes, testEdges, expandState);

    // 1. 跨子系统边精确上卷至顶层 sub_1 -> sub_2
    expect(result.rollupEdges.length).toBe(1);
    const rollup = result.rollupEdges[0];
    expect(rollup.source).toBe('sub_1');
    expect(rollup.target).toBe('sub_2');
    expect(rollup.services.length).toBe(1);
    expect(rollup.services[0].service_name).toBe('risk.v1.Check');

    // 2. 同容器内部边不产生自环，精确累加至 sub_1 内部徽章计数
    expect(result.badgeCounts['sub_1'].internalEdgeCount).toBe(1);
    expect(result.badgeCounts['sub_1'].intraProcessCallCount).toBe(1);
    expect(result.badgeCounts['sub_2'].internalEdgeCount).toBe(0);
  });

  // 4. AC-M6-01.2: 非对称深度展开 (一侧到叶子，对端保持折叠)
  it('testRollup_AsymmetricDeepExpanded', () => {
    const expandState: ExpandStateMap = {
      sub_1: true,
      grp_11: true,
      // sub_2 与 grp_21 保持折叠
    };

    const testEdges: GraphEdge[] = [
      {
        id: 'edge_cross',
        kind: 'CROSS_PROCESS',
        source_node_id: 'mod_101',
        target_node_id: 'mod_201',
        src_module_id: 101,
        dst_module_id: 201,
        services: [{ service_name: 'risk.v1.Check' }],
      },
    ];

    const result = rollupEdges(mockNodes, testEdges, expandState);

    // 展开侧模块 mod_101 直接连向对端折叠的子系统容器 sub_2 (rep 命中最近可见祖先)
    expect(result.rollupEdges.length).toBe(1);
    expect(result.rollupEdges[0].source).toBe('mod_101');
    expect(result.rollupEdges[0].target).toBe('sub_2');
  });

  // 5. AC-M6-01.3: 六分类最差状态收敛、动态 VIOLATION 合成与 UNATTRIBUTED 挂载
  it('testOverlay_WorstStatusAndDynamicViolationUnattributed', () => {
    const expandState: ExpandStateMap = {
      sub_1: true,
      grp_11: true,
      sub_2: true,
      grp_21: true,
    };

    const testEdges: GraphEdge[] = [
      {
        id: 'edge_static',
        kind: 'CROSS_PROCESS',
        source_node_id: 'mod_101',
        target_node_id: 'mod_201',
        src_module_id: 101,
        dst_module_id: 201,
        services: [{ service_name: 'risk.v1.Check' }],
      },
    ];

    const mockReport: ConsistencyReportDTO = {
      session_id: '88',
      edges: [
        // 1. 静态边命中合规 VERIFIED
        {
          src_module_id: '101',
          dst_module_id: '201',
          service_name: 'risk.v1.Check',
          operation: 'CheckUser',
          category: 'VERIFIED',
          status: 'VERIFIED',
          call_count: 50,
        },
        // 2. 静态未声明的越权调用 VIOLATION (同一个汇总边 mod_101 -> mod_201)
        {
          src_module_id: '101',
          dst_module_id: '201',
          service_name: 'risk.v1.SecretOp',
          operation: 'DoSecret',
          category: 'VIOLATION',
          status: 'VIOLATION',
          call_count: 10,
        },
        // 3. 调用了未登记接口的 VIOLATION (dst_module_id = null)
        {
          src_module_id: '101',
          service_name: 'unknown.v1.ForeignSvc',
          operation: 'Query',
          category: 'VIOLATION',
          status: 'VIOLATION',
          call_count: 5,
        },
        // 4. 多模块共进程待定归属 UNATTRIBUTED
        {
          candidate_module_ids: ['101', '102'], // LCA 为 grp_11
          dst_module_id: '202',
          service_name: 'risk.v1.Audit',
          operation: 'Log',
          category: 'UNATTRIBUTED',
          status: 'UNATTRIBUTED',
          call_count: 3,
        },
        // 5. 跨子系统候选无 LCA 的 UNATTRIBUTED
        {
          candidate_module_ids: ['101', '201'], // 跨子系统无单一 LCA
          dst_module_id: '202',
          service_name: 'global.v1.Notify',
          operation: 'Send',
          category: 'UNATTRIBUTED',
          status: 'UNATTRIBUTED',
          call_count: 2,
        },
      ],
    };

    const result = rollupEdges(mockNodes, testEdges, expandState, mockReport, 'LOGICAL');

    // 1. 验证同汇总边 mod_101 -> mod_201 下，VERIFIED + VIOLATION 严格收敛为最差的 VIOLATION
    const crossEdge = result.rollupEdges.find(
      (e) => e.source === 'mod_101' && e.target === 'mod_201'
    );
    expect(crossEdge).toBeDefined();
    expect(crossEdge?.status).toBe('VIOLATION');
    expect(crossEdge?.totalCalls).toBe(60); // 50 + 10

    // 2. 验证动态未登记接口虚拟节点与连线
    const virtNode = result.dynamicNodes.find(
      (n) => n.id === 'VIRTUAL_UNREGISTERED_INTERFACE'
    );
    expect(virtNode).toBeDefined();
    expect(virtNode?.name).toBe('未登记接口');

    const unregEdge = result.rollupEdges.find(
      (e) => e.target === 'VIRTUAL_UNREGISTERED_INTERFACE'
    );
    expect(unregEdge).toBeDefined();
    expect(unregEdge?.status).toBe('VIOLATION');

    // 3. 验证 UNATTRIBUTED 在逻辑视图挂载至 LCA 节点 grp_11
    const unattrEdge = result.rollupEdges.find(
      (e) => e.source === 'grp_11' && e.target === 'mod_202'
    );
    expect(unattrEdge).toBeDefined();
    expect(unattrEdge?.status).toBe('UNATTRIBUTED');

    // 4. 验证跨子系统无 LCA 的待定边归入待定列表，未抛异常
    expect(result.unattributedPendingList.length).toBe(1);
    expect(result.unattributedPendingList[0].service_name).toBe('global.v1.Notify');
  });

  // 6. AC-M6-01.4: 状态优先级收敛函数独立单测
  it('mergeStatus: correctly computes priority ordering', () => {
    expect(STATUS_PRIORITY.VIOLATION).toBeGreaterThan(STATUS_PRIORITY.UNATTRIBUTED);
    expect(STATUS_PRIORITY.UNATTRIBUTED).toBeGreaterThan(STATUS_PRIORITY.UNCOVERED);
    expect(STATUS_PRIORITY.UNCOVERED).toBeGreaterThan(STATUS_PRIORITY.NOT_MONITORED);
    expect(STATUS_PRIORITY.NOT_MONITORED).toBeGreaterThan(STATUS_PRIORITY.OUTBOUND_VERIFIED);
    expect(STATUS_PRIORITY.OUTBOUND_VERIFIED).toBeGreaterThan(STATUS_PRIORITY.NOT_OBSERVABLE);
    expect(STATUS_PRIORITY.NOT_OBSERVABLE).toBeGreaterThan(STATUS_PRIORITY.VERIFIED);

    expect(mergeStatus('VERIFIED', 'VIOLATION')).toBe('VIOLATION');
    expect(mergeStatus('UNCOVERED', 'UNATTRIBUTED')).toBe('UNATTRIBUTED');
    expect(mergeStatus('NOT_MONITORED', 'NOT_OBSERVABLE')).toBe('NOT_MONITORED');
    expect(mergeStatus('OUTBOUND_VERIFIED', 'VERIFIED')).toBe('OUTBOUND_VERIFIED');
    expect(mergeStatus('NOT_MONITORED', 'OUTBOUND_VERIFIED')).toBe('NOT_MONITORED');
    expect(mergeStatus('VERIFIED', undefined)).toBe('VERIFIED');
    expect(mergeStatus(undefined, undefined)).toBeUndefined();
  });

  // 6b. OUTBOUND_VERIFIED: 单端已出站边状态映射与调用聚合测试
  it('testRollup_OutboundVerifiedMatchingAndMetrics: correctly assigns OUTBOUND_VERIFIED and aggregates calls', () => {
    const expandState: ExpandStateMap = {
      sub_1: true,
      grp_11: true,
      sub_2: true,
      grp_21: true,
    };

    const testEdges: GraphEdge[] = [
      {
        id: 'e_outbound_test',
        kind: 'CROSS_PROCESS',
        source_node_id: 'mod_101',
        target_node_id: 'mod_201',
        src_module_id: 101,
        dst_module_id: 201,
        services: [
          {
            service_name: 'stock.v1.OutboundStock',
            description: '出站库存调用',
          },
        ],
      },
    ];

    const mockReport: ConsistencyReportDTO = {
      session_id: '10',
      edges: [
        {
          src_module_id: 101,
          dst_module_id: 201,
          service_name: 'stock.v1.OutboundStock',
          operation: 'GetStock',
          category: 'OUTBOUND_VERIFIED',
          status: 'OUTBOUND_VERIFIED',
          call_count: 8,
          sample_rpc_record_id: 999,
        },
      ],
    };

    const result = rollupEdges(mockNodes, testEdges, expandState, mockReport, 'LOGICAL');
    const targetEdge = result.rollupEdges.find(
      (e) => e.source === 'mod_101' && e.target === 'mod_201'
    );
    expect(targetEdge).toBeDefined();
    expect(targetEdge?.status).toBe('OUTBOUND_VERIFIED');
    expect(targetEdge?.totalCalls).toBe(8);
    expect(targetEdge?.sampleRpcRecordId).toBe(999);
  });

  // 7. AC-M6-01.5: Tarjan SCC 拓扑环路检测
  it('testTarjanCycleDetection: detects A -> B -> C -> A cycle while A -> D is uncycled', () => {
    const visibleNodes = ['A', 'B', 'C', 'D'];
    const rollupEdgesList = [
      {
        id: 'e_ab',
        source: 'A',
        target: 'B',
        kind: 'CROSS_PROCESS',
        services: [],
        rawEdges: [],
      },
      {
        id: 'e_bc',
        source: 'B',
        target: 'C',
        kind: 'CROSS_PROCESS',
        services: [],
        rawEdges: [],
      },
      {
        id: 'e_ca',
        source: 'C',
        target: 'A',
        kind: 'CROSS_PROCESS',
        services: [],
        rawEdges: [],
      },
      {
        id: 'e_ad',
        source: 'A',
        target: 'D',
        kind: 'CROSS_PROCESS',
        services: [],
        rawEdges: [],
      },
    ];

    const result = detectCycles(visibleNodes, rollupEdgesList);

    // 环内节点包含 A, B, C，不含 D
    expect(result.cycleNodeIds.has('A')).toBe(true);
    expect(result.cycleNodeIds.has('B')).toBe(true);
    expect(result.cycleNodeIds.has('C')).toBe(true);
    expect(result.cycleNodeIds.has('D')).toBe(false);

    // 环内 3 条有向边标记 isCycle = true
    const edgeMap = new Map(result.edges.map((e) => [e.id, e]));
    expect(edgeMap.get('e_ab')?.isCycle).toBe(true);
    expect(edgeMap.get('e_bc')?.isCycle).toBe(true);
    expect(edgeMap.get('e_ca')?.isCycle).toBe(true);

    // 分支 A -> D 必须为 false
    expect(edgeMap.get('e_ad')?.isCycle).toBe(false);
  });

  // 8. AC-M6-03 (P3): 父节点优先拓扑序、跨层折线拐点绝对坐标换算与手动拖拽退化
  it('testLayout_ParentFirstOrderAndCompoundBendPoints', () => {
    // 构造包含 offset 坐标的两级展开容器与跨组边
    const visibleNodes: GraphNode[] = [
      {
        id: 'child_mod_1',
        type: 'MODULE',
        parent_id: 'grp_1',
        depth: 2,
        ancestors: ['sub_1', 'grp_1'],
        name: '模块1',
        sort_order: 1,
      },
      {
        id: 'grp_1',
        type: 'FUNCTIONAL_GROUP',
        parent_id: 'sub_1',
        depth: 1,
        ancestors: ['sub_1'],
        name: '组1',
        sort_order: 1,
      },
      {
        id: 'sub_1',
        type: 'SUBSYSTEM',
        depth: 0,
        ancestors: [],
        name: '子系统1',
        sort_order: 1,
      },
      {
        id: 'child_mod_2',
        type: 'MODULE',
        parent_id: 'grp_1',
        depth: 2,
        ancestors: ['sub_1', 'grp_1'],
        name: '模块2',
        sort_order: 2,
      },
    ];

    // 模拟 ELK 输出树: sub_1 位于 (100, 50)，grp_1 位于 sub_1 内部 (20, 30)
    // 则 grp_1 的全局 absX = 120, absY = 80
    const mockElkTree: ElkNode = {
      id: 'root',
      children: [
        {
          id: 'sub_1',
          x: 100,
          y: 50,
          width: 500,
          height: 400,
          children: [
            {
              id: 'grp_1',
              x: 20,
              y: 30,
              width: 300,
              height: 200,
              children: [
                { id: 'child_mod_1', x: 10, y: 10, width: 100, height: 50 },
                { id: 'child_mod_2', x: 150, y: 10, width: 100, height: 50 },
              ],
            },
          ],
        },
      ],
      edges: [
        {
          id: 'rollup_child_mod_1_child_mod_2',
          sources: ['child_mod_1'],
          targets: ['child_mod_2'],
          sections: [
            {
              id: 'sec_1',
              startPoint: { x: 110, y: 35 },
              endPoint: { x: 150, y: 35 },
              // 局部拐点相对 grp_1 (LCA)
              bendPoints: [
                { x: 125, y: 35 },
                { x: 125, y: 60 },
              ],
            },
          ],
        },
      ],
    };

    const rollupEdgesList = [
      {
        id: 'rollup_child_mod_1_child_mod_2',
        source: 'child_mod_1',
        target: 'child_mod_2',
        kind: 'CROSS_PROCESS',
        services: [],
        rawEdges: [],
      },
    ];

    // 1. 未拖拽状态
    const resultNormal = processLayoutCoordinates(
      mockElkTree,
      visibleNodes,
      rollupEdgesList,
      new Set()
    );

    // 断言 1: 输出 nodes 数组严格满足每个 parentId 节点索引小于其所有子节点索引
    const nodeIndexMap = new Map<string, number>();
    resultNormal.nodes.forEach((n, idx) => {
      nodeIndexMap.set(n.id, idx);
    });

    for (const n of resultNormal.nodes) {
      if (n.parentId) {
        const parentIdx = nodeIndexMap.get(n.parentId);
        const childIdx = nodeIndexMap.get(n.id);
        expect(parentIdx).toBeDefined();
        expect(childIdx).toBeDefined();
        expect(parentIdx!).toBeLessThan(childIdx!);
      }
    }

    // 断言 2: 拐点坐标精确累加上所属 LCA (grp_1, absX=120, absY=80) 全局坐标
    const edgeNormal = resultNormal.edges[0];
    expect(edgeNormal.data?.isDraggedDegraded).toBe(false);
    expect(edgeNormal.data?.bendPoints).toBeDefined();
    expect(edgeNormal.data?.bendPoints?.length).toBe(2);
    // 125 + 120 = 245; 35 + 80 = 115
    expect(edgeNormal.data?.bendPoints?.[0]).toEqual({ x: 245, y: 115 });
    // 125 + 120 = 245; 60 + 80 = 140
    expect(edgeNormal.data?.bendPoints?.[1]).toEqual({ x: 245, y: 140 });

    // 2. 模拟关联节点 child_mod_1 被手动拖拽
    const draggedNodes = new Set(['child_mod_1']);
    const resultDragged = processLayoutCoordinates(
      mockElkTree,
      visibleNodes,
      rollupEdgesList,
      draggedNodes
    );

    // 断言 3: 边渲染模式自动切换为 isDraggedDegraded = true
    const edgeDragged = resultDragged.edges[0];
    expect(edgeDragged.data?.isDraggedDegraded).toBe(true);

    // 断言 4: 生成的边包含指向被调目标节点的同色实心箭头配置 (markerEnd)
    expect(edgeNormal.markerEnd).toBeDefined();
    expect(typeof edgeNormal.markerEnd === 'object' && edgeNormal.markerEnd.type).toBe('arrowclosed');
    expect(typeof edgeNormal.markerEnd === 'object' && edgeNormal.markerEnd.color).toBe('var(--color-primary)');

    // 断言 5: 不同状态与分类边的颜色及虚线样式解析与箭头同色对齐
    expect(resolveEdgeVisualStyle({ kind: 'EXTERNAL_UNREGISTERED' })).toEqual({
      statusClass: 'code-arch-edge--external',
      strokeColor: 'var(--color-warning)',
      strokeDasharray: '6 3',
    });
    expect(resolveEdgeVisualStyle({ status: 'VIOLATION' })).toEqual({
      statusClass: 'code-arch-edge--violation',
      strokeColor: 'var(--color-danger)',
      strokeDasharray: undefined,
    });
    expect(resolveEdgeVisualStyle({ status: 'VERIFIED' })).toEqual({
      statusClass: 'code-arch-edge--verified',
      strokeColor: 'var(--color-success)',
      strokeDasharray: undefined,
    });
  });

  it('TC-ROLLUP-09: ELK 复合容器展开排版兼容性测试（防 width/height=undefined 引发 .oe() 异常）', async () => {
    // 动态导入 ELK 验证复合容器展开排版无异常
    const { default: ELK } = await import('elkjs/lib/elk.bundled.js');
    const elk = new ELK();

    // 复合容器展开场景：父容器包含子节点，自身不应带有 width: undefined 或 height: undefined 键
    const elkGraph = {
      id: 'root',
      layoutOptions: {
        'elk.algorithm': 'layered',
        'elk.direction': 'RIGHT',
        'elk.hierarchyHandling': 'INCLUDE_CHILDREN',
      },
      children: [
        {
          id: 'sub_1',
          layoutOptions: { 'elk.padding': '[top=48,left=16,bottom=16,right=16]' },
          children: [
            {
              id: 'grp_1',
              layoutOptions: { 'elk.padding': '[top=48,left=16,bottom=16,right=16]' },
              children: [
                { id: 'mod_1', width: 220, height: 74 },
                { id: 'mod_2', width: 220, height: 74 },
              ],
            },
          ],
        },
        {
          id: 'ext_container',
          width: 260,
          height: 80,
        },
      ],
      edges: [
        {
          id: 'edge_1',
          sources: ['mod_1'],
          targets: ['mod_2'],
        },
      ],
    };

    const layouted = await elk.layout(elkGraph);
    expect(layouted).toBeDefined();
    expect(layouted.children).toHaveLength(2);
    // 验证父容器坐标与自动推导宽高均正常计算
    const sub1 = layouted.children?.find((c: ElkNode) => c.id === 'sub_1');
    expect(sub1).toBeDefined();
    expect(sub1?.width).toBeGreaterThan(0);
    expect(sub1?.height).toBeGreaterThan(0);
  });

  it('testRollupFacade_BackwardCompatible', () => {
    const expandState: ExpandStateMap = { sub_1: true };
    const testEdges: GraphEdge[] = [
      {
        id: 'edge_1',
        kind: 'CROSS_PROCESS',
        source_node_id: 'mod_101',
        target_node_id: 'mod_201',
        src_module_id: 101,
        dst_module_id: 201,
        services: [{ service_name: 'risk.v1.Check' }],
      },
    ];
    const mockReport: ConsistencyReportDTO = {
      session_id: '99',
      edges: [
        {
          src_module_id: 101,
          dst_module_id: 201,
          service_name: 'risk.v1.Check',
          operation: 'DoCheck',
          category: 'VERIFIED',
          status: 'VERIFIED',
          call_count: 15,
        },
      ],
    };

    const viaFacade = rollupEdges(mockNodes, testEdges, expandState, mockReport, 'LOGICAL');
    const overlay = synthesizeOverlay(mockNodes, testEdges, mockReport, 'LOGICAL');
    const viaSplit = aggregateRollup(overlay.workingNodes, overlay.workingEdges, expandState, overlay);

    expect(viaFacade.rollupEdges).toEqual(viaSplit.rollupEdges);
    expect(viaFacade.badgeCounts).toEqual(viaSplit.badgeCounts);
    expect(viaFacade.dynamicNodes).toEqual(overlay.dynamicNodes);
    expect(viaFacade.unattributedPendingList).toEqual(overlay.unattributedPendingList);
  });

  // 9. M21-P2: 单层 ELK 扁平构图 + 110px 层间净空 + 外部传送门 FIRST/LAST 贴边约束 + 无重叠验证
  it('testSingleLayerElkLayout_NoOverlap_LayerSpacing110_ExternalPortalFirstLast', async () => {
    const flatNodes: GraphNode[] = [
      { id: 'ext_ctx_UPSTREAM_sub_a', type: 'EXTERNAL_CONTEXT', depth: 0, ancestors: [], name: '上游网关域', sort_order: 1, meta: { direction: 'UPSTREAM', peer_root_id: 'sub_a' } },
      { id: 'mod_core_1', type: 'MODULE', depth: 1, ancestors: ['sub_focus'], name: '订单处理模块', sort_order: 2 },
      { id: 'mod_core_2', type: 'MODULE', depth: 1, ancestors: ['sub_focus'], name: '支付核心模块', sort_order: 3 },
      { id: 'ext_ctx_DOWNSTREAM_sub_b', type: 'EXTERNAL_CONTEXT', depth: 0, ancestors: [], name: '下游账务域', sort_order: 4, meta: { direction: 'DOWNSTREAM', peer_root_id: 'sub_b' } },
    ];
    const flatEdges = [
      { id: 'e1', source: 'ext_ctx_UPSTREAM_sub_a', target: 'mod_core_1' },
      { id: 'e2', source: 'mod_core_1', target: 'mod_core_2' },
      { id: 'e3', source: 'mod_core_2', target: 'ext_ctx_DOWNSTREAM_sub_b' },
    ];

    const elkGraph = buildElkGraph(flatNodes, flatEdges);
    expect(elkGraph.layoutOptions?.['elk.layered.spacing.nodeNodeBetweenLayers']).toBe('110');
    expect(elkGraph.layoutOptions?.['elk.edgeRouting']).toBe('ORTHOGONAL');
    expect(elkGraph.children).toHaveLength(4);

    const upNode = elkGraph.children?.find((c) => c.id === 'ext_ctx_UPSTREAM_sub_a');
    const downNode = elkGraph.children?.find((c) => c.id === 'ext_ctx_DOWNSTREAM_sub_b');
    expect(upNode?.layoutOptions?.['elk.layered.layering.layerConstraint']).toBe('FIRST');
    expect(downNode?.layoutOptions?.['elk.layered.layering.layerConstraint']).toBe('LAST');

    const { default: ELK } = await import('elkjs/lib/elk.bundled.js');
    const elk = new ELK();
    const layouted = await elk.layout(elkGraph);

    const children = layouted.children ?? [];
    expect(children).toHaveLength(4);
    const upOut = children.find((c) => c.id === 'ext_ctx_UPSTREAM_sub_a')!;
    const mod1Out = children.find((c) => c.id === 'mod_core_1')!;
    const mod2Out = children.find((c) => c.id === 'mod_core_2')!;
    const downOut = children.find((c) => c.id === 'ext_ctx_DOWNSTREAM_sub_b')!;

    // 水平净空 >= 100px 且从左至右单调递增
    expect((mod1Out.x ?? 0) - ((upOut.x ?? 0) + (upOut.width ?? 0))).toBeGreaterThanOrEqual(100);
    expect((mod2Out.x ?? 0) - ((mod1Out.x ?? 0) + (mod1Out.width ?? 0))).toBeGreaterThanOrEqual(100);
    expect((downOut.x ?? 0) - ((mod2Out.x ?? 0) + (mod2Out.width ?? 0))).toBeGreaterThanOrEqual(100);

    // 任意两节点均无矩形重叠
    for (let i = 0; i < children.length; i++) {
      for (let j = i + 1; j < children.length; j++) {
        const a = children[i];
        const b = children[j];
        const overlapX =
          Math.min((a.x ?? 0) + (a.width ?? 0), (b.x ?? 0) + (b.width ?? 0)) >
          Math.max(a.x ?? 0, b.x ?? 0);
        const overlapY =
          Math.min((a.y ?? 0) + (a.height ?? 0), (b.y ?? 0) + (b.height ?? 0)) >
          Math.max(a.y ?? 0, b.y ?? 0);
        expect(overlapX && overlapY).toBe(false);
      }
    }
  });

  // 10. M21-P2: 五类节点 1:1 border-box 固定尺寸与 ELK 严格齐平
  it('testNodeDimensions_ExactMatchBetweenElkAndCss_FiveNodeTypes', () => {
    expect(getNodeDimensions({ type: 'SUBSYSTEM' })).toEqual({ width: 260, height: 96 });
    expect(getNodeDimensions({ type: 'FUNCTIONAL_GROUP' })).toEqual({ width: 260, height: 96 });
    expect(getNodeDimensions({ type: 'PROCESS_GROUP' })).toEqual({ width: 260, height: 96 });
    expect(getNodeDimensions({ type: 'PROCESS' })).toEqual({ width: 260, height: 96 });
    expect(getNodeDimensions({ type: 'MODULE' })).toEqual({ width: 240, height: 88 });
    expect(getNodeDimensions({ type: 'EXTERNAL_CONTEXT' })).toEqual({ width: 240, height: 104 });
    expect(getNodeDimensions({ type: 'EXTERNAL_SYSTEM' })).toEqual({ width: 216, height: 72 });
    expect(getNodeDimensions({ type: 'EXTERNAL_ENDPOINT' })).toEqual({ width: 216, height: 72 });
    expect(getNodeDimensions({ type: 'UNREGISTERED_INTERFACE' })).toEqual({ width: 216, height: 72 });
  });

  // 11. M21-P2: 四向智能锚点选择 & 非水平正向边主动清空陈旧 bendPoints 退化 SmoothStep
  it('testSelectOptimalHandles_VerticalRealizationUsesBottomTop_ReverseUsesLeftRight', () => {
    // 上下排布的接口契约实现关系 (mod_impl 在 contract_lib 下方)
    const libRect: NodeRect = { x: 100, y: 40, width: 240, height: 88 };
    const implBelowRect: NodeRect = { x: 100, y: 220, width: 240, height: 88 };
    expect(selectOptimalHandles(libRect, implBelowRect)).toEqual({
      sourceHandle: 'src-bottom',
      targetHandle: 'tgt-top',
      isStandardHorizontal: false,
    });
    expect(selectOptimalHandles(implBelowRect, libRect)).toEqual({
      sourceHandle: 'src-top',
      targetHandle: 'tgt-bottom',
      isStandardHorizontal: false,
    });

    // 反向水平（目标在源左侧）
    const rightRect: NodeRect = { x: 500, y: 100, width: 240, height: 88 };
    const leftRect: NodeRect = { x: 100, y: 100, width: 240, height: 88 };
    expect(selectOptimalHandles(rightRect, leftRect)).toEqual({
      sourceHandle: 'src-left',
      targetHandle: 'tgt-right',
      isStandardHorizontal: false,
    });

    // 通过 processLayoutCoordinates 验证非正向边清空 bendPoints 并采用 SmoothStep
    const mockNodesVertical: GraphNode[] = [
      { id: 'lib_1', type: 'MODULE', depth: 0, ancestors: [], name: '契约库', sort_order: 1 },
      { id: 'impl_1', type: 'MODULE', depth: 0, ancestors: [], name: '实现模块', sort_order: 2 },
    ];
    const mockElkTree: ElkNode = {
      id: 'root',
      children: [
        { id: 'impl_1', x: 100, y: 240, width: 240, height: 88 },
        { id: 'lib_1', x: 100, y: 40, width: 240, height: 88 },
      ],
      edges: [
        {
          id: 'e_realize',
          sources: ['impl_1'],
          targets: ['lib_1'],
          sections: [
            {
              id: 's1',
              startPoint: { x: 340, y: 284 },
              endPoint: { x: 100, y: 84 },
              bendPoints: [{ x: 380, y: 284 }, { x: 380, y: 84 }],
            },
          ],
        },
      ],
    };
    const res = processLayoutCoordinates(
      mockElkTree,
      mockNodesVertical,
      [{ id: 'e_realize', source: 'impl_1', target: 'lib_1', kind: 'REALIZATION', services: [], rawEdges: [] }],
      new Set()
    );
    expect(res.edges[0].sourceHandle).toBe('src-top');
    expect(res.edges[0].targetHandle).toBe('tgt-bottom');
    expect(res.edges[0].data?.isDraggedDegraded).toBe(true);
    expect(res.edges[0].data?.bendPoints).toBeUndefined();
  });

  // 12. M21-P2: 汇聚同一节点的平行边自动错开 26px 步进防止标签重叠
  it('testParallelEdgeSiblingOffset_PreventsLabelCollision', () => {
    const rects = new Map<string, NodeRect>([
      ['src_1', { x: 0, y: 0, width: 240, height: 88 }],
      ['src_2', { x: 0, y: 160, width: 240, height: 88 }],
      ['dst', { x: 400, y: 80, width: 240, height: 88 }],
    ]);

    const edges = [
      {
        id: 'e_1',
        source: 'src_1',
        target: 'dst',
        sourceHandle: 'src-right',
        targetHandle: 'tgt-left',
        type: 'rollupEdge' as const,
        data: { id: 'e_1', source: 'src_1', target: 'dst', kind: 'CROSS_PROCESS', services: [], rawEdges: [], isDraggedDegraded: true },
      },
      {
        id: 'e_2',
        source: 'src_2',
        target: 'dst',
        sourceHandle: 'src-right',
        targetHandle: 'tgt-left',
        type: 'rollupEdge' as const,
        data: { id: 'e_2', source: 'src_2', target: 'dst', kind: 'CROSS_PROCESS', services: [], rawEdges: [], isDraggedDegraded: true },
      },
    ];

    const withOffsets = computeEdgeSiblingOffsets(edges, rects);
    expect(withOffsets[0].data?.siblingOffset).toBe(-13);
    expect(withOffsets[1].data?.siblingOffset).toBe(13);
    expect(Math.abs((withOffsets[1].data?.siblingOffset ?? 0) - (withOffsets[0].data?.siblingOffset ?? 0))).toBe(26);
  });
});

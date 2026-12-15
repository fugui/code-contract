import { describe, it, expect } from 'vitest';
import { renderToString } from 'react-dom/server';
import type {
  CallChainGroupDTO,
  CallChainSequenceDTO,
  EntityLifecycleChainDTO,
  ParameterLineageEdgeDTO,
  RpcRecordSummary,
  Process,
  Agent,
} from '../../../types';
import { CallChainTreeTable } from '../CallChainTreeTable';
import { InlineWaterfallBar } from '../InlineWaterfallBar';
import { DebugSessionContextBar } from '../DebugSessionContextBar';
import { RpcRecordTable } from '../RpcRecordTable';
import {
  EntityLifecycleFilterStrip,
  groupEntityChainsByField,
  filterEntityChains,
  formatEntityLifecycleTooltip,
} from '../EntityLifecycleFilterStrip';
import {
  SequenceSwimlaneCanvas,
  buildLineageArcGroups,
  layoutLineageGeometry,
} from '../SequenceSwimlaneCanvas';
import { CallChainSequenceDrawer } from '../CallChainSequenceDrawer';
import { SinglePacketReplayContent } from '../SinglePacketReplayDrawer';
import { resolveTopologyEndpoints, extractPureIP } from '../topologyUtils';

describe('M13 Frontend Test Suite: Transaction Call Tree and Sequence Workbench', () => {
  const mockRootSummary: RpcRecordSummary = {
    id: '101',
    session_id: '1',
    seq_no: 1,
    process_id: '10',
    process_name: 'Proc_Order',
    peer_proc_name: 'api-gw',
    conn_key: '127.0.0.1:40001->127.0.0.1:8091',
    conn_index: 1,
    direction: 'INGRESS',
    exchange_type: 'UNARY',
    sno: '1001',
    service_name: 'dophi.trade.v1.TradeService',
    operation: 'CreateOrder',
    latency_us: 45000,
    status_code: 0,
    biz_error: false,
    trace_id: 'trace-m13-001',
    span_id: 'span-root',
    father_span_id: '',
    decode_status: 'SUCCESS',
    is_replayable: true,
  };

  const mockChildLock: RpcRecordSummary = {
    id: '102',
    session_id: '1',
    seq_no: 2,
    process_id: '10',
    process_name: 'Proc_Order',
    conn_key: '127.0.0.1:50001->127.0.0.1:8092',
    conn_index: 2,
    direction: 'EGRESS',
    exchange_type: 'UNARY',
    sno: '2001',
    service_name: 'dophi.inventory.v1.InventoryService',
    operation: 'LockStock',
    latency_us: 15000,
    status_code: '500',
    biz_error: true,
    biz_status_summary: 'code=5001',
    trace_id: 'trace-m13-001',
    span_id: 'span-lock',
    father_span_id: 'span-root',
    decode_status: 'SUCCESS',
    is_replayable: false,
  };

  const mockChildComp: RpcRecordSummary = {
    id: '103',
    session_id: '1',
    seq_no: 3,
    process_id: '10',
    process_name: 'Proc_Order',
    conn_key: '127.0.0.1:50001->127.0.0.1:8092',
    conn_index: 2,
    direction: 'EGRESS',
    exchange_type: 'UNARY',
    sno: '2002',
    service_name: 'dophi.inventory.v1.InventoryService',
    operation: 'ReleaseStock',
    latency_us: 10000,
    status_code: 0,
    biz_error: false,
    trace_id: 'trace-m13-001',
    span_id: 'span-release',
    father_span_id: 'span-root',
    decode_status: 'SUCCESS',
    is_replayable: false,
  };

  const mockStitchedIngress: RpcRecordSummary = {
    id: '104',
    session_id: '1',
    seq_no: 2,
    process_id: '12',
    process_name: 'Proc_Inventory',
    conn_key: '127.0.0.1:50001->127.0.0.1:8092',
    conn_index: 1,
    direction: 'INGRESS',
    exchange_type: 'UNARY',
    sno: '2001',
    service_name: 'dophi.inventory.v1.InventoryService',
    operation: 'LockStock',
    latency_us: 12000,
    status_code: '500',
    biz_error: true,
    trace_id: 'trace-m13-001',
    span_id: 'span-lock',
    father_span_id: 'span-root',
    decode_status: 'SUCCESS',
    is_replayable: false,
  };

  const mockTreeGroup: CallChainGroupDTO = {
    root_record_id: '101',
    trace_id: 'trace-m13-001',
    total_node_count: 3,
    truncated_children_count: 0,
    total_duration_us: 45000,
    has_protocol_error: true,
    has_biz_error: true,
    has_compensation: true,
    entity_tags: ['order_id=ORD_9981'],
    root: {
      record: mockRootSummary,
      depth: 0,
      link_confidence: 'ROOT',
      sibling_relation: 'ROOT',
      waterfall_offset_pct: 0,
      waterfall_width_pct: 100,
      is_critical_path: true,
      matched_filter: false,
      children: [
        {
          record: mockChildLock,
          stitched_ingress_record: mockStitchedIngress,
          net_hop_us: 3000,
          depth: 1,
          link_confidence: 'DOTR_EXACT',
          sibling_relation: 'SEQUENTIAL',
          waterfall_offset_pct: 20,
          waterfall_width_pct: 33.3,
          is_critical_path: false,
          matched_filter: true,
          children: [],
        },
        {
          record: mockChildComp,
          depth: 1,
          link_confidence: 'DOTR_EXACT',
          sibling_relation: 'COMPENSATION',
          waterfall_offset_pct: 60,
          waterfall_width_pct: 22.2,
          is_critical_path: false,
          matched_filter: false,
          children: [],
        },
      ],
    },
  };

  // T-M13-11: 默认树表渲染、甘特瀑布、平铺切换与 SVG 时序泳道
  it('T-M13-11: 渲染调用树表、甘特瀑布条、视图切换开关与原生 SVG 泳道图', () => {
    // 1. 验证 InlineWaterfallBar 纯动态样式与语义变量
    const waterfallHtml = renderToString(
      <InlineWaterfallBar
        offsetPct={25.5}
        widthPct={40.2}
        durationUs={15000}
        relation="PARALLEL"
        hasError={false}
      />
    );
    expect(waterfallHtml).toContain('left:25.5%');
    expect(waterfallHtml).toContain('width:40.2%');
    expect(waterfallHtml).toContain('var(--color-info');

    // 2. 渲染调用树表格
    const treeHtml = renderToString(
      <CallChainTreeTable
        groups={[mockTreeGroup]}
        onSelectRecordForAnatomy={() => {}}
        onOpenSequenceDrawer={() => {}}
        onSinglePacketReplay={() => {}}
        forceExpandAll={true}
      />
    );
    // 断言根调用与子调用发起序号
    expect(treeHtml).toContain('#1');
    expect(treeHtml).toContain('#2');
    expect(treeHtml).toContain('#3');
    expect(treeHtml).toContain('Conn#1 · 1001');
    // 断言跨跳缝合徽章
    expect(treeHtml).toContain('🔗 Proc_Order ➔ Proc_Inventory');
    // 断言兄弟补偿标签
    expect(treeHtml).toContain('🔄 逆向补偿');
    // 断言双态状态码
    expect(treeHtml).toContain('0 OK');
    expect(treeHtml).toContain('Err: 500');
    expect(treeHtml).toContain('⚠️ 业务异常 (code=5001)');
    // 断言搜索命中高亮行
    expect(treeHtml).toContain('highlight-matched');

    // 3. 渲染顶部批次上下文导航条分段开关
    const barHtml = renderToString(
      <DebugSessionContextBar
        currentSessionId="1"
        sessions={[{ id: '1', session_no: 'S1', name: '批次1', scope: 'SHARED', status: 'COMPLETED', target_process_ids: [], max_duration_sec: 300, max_frames: 1000, captured_frames: 10 }]}
        onSelectSession={() => {}}
        liveStreamActive={false}
        onToggleLiveStream={() => {}}
        isPaused={false}
        onTogglePause={() => {}}
        viewMode="tree"
        onChangeViewMode={() => {}}
      />
    );
    expect(barHtml).toContain('🌳 调用树');
    expect(barHtml).toContain('📋 原始时序平铺');
    expect(barHtml).toContain('switch-view-tree');
    expect(barHtml).toContain('switch-view-flat');

    // 4. 渲染平铺时序表
    const flatHtml = renderToString(
      <RpcRecordTable
        records={[mockRootSummary, mockChildLock]}
        onSelectRecord={() => {}}
      />
    );
    expect(flatHtml).toContain('#Seq 发起序');
    expect(flatHtml).toContain('Conn#1 · 1001');
    expect(flatHtml).toContain('Conn#2 · 2001');

    // 5. 渲染纯原生 React SVG 时序泳道
    const mockSequence: CallChainSequenceDTO = {
      root_record_id: '101',
      trace_id: 'trace-m13-001',
      total_duration_us: 45000,
      participants: [
        {
          participant_key: 'caller:client',
          title: 'api-gw',
          subtitle: '127.0.0.1:40001',
          kind: 'EXTERNAL_CALLER',
        },
        {
          participant_key: 'proc:10',
          title: 'Proc_Order',
          subtitle: '127.0.0.1:8091',
          kind: 'MONITORED_PROCESS',
        },
        {
          participant_key: 'proc:12',
          title: 'Proc_Inventory',
          subtitle: '127.0.0.1:8092',
          kind: 'MONITORED_PROCESS',
        },
      ],
      steps: [
        {
          step_index: 1,
          record: mockRootSummary,
          from_participant: 'caller:client',
          to_participant: 'proc:10',
          sibling_relation: 'ROOT',
          offset_us: 0,
          duration_us: 45000,
          stage_timing: {
            server_exec_us: 40000,
          },
        },
        {
          step_index: 2,
          record: mockChildLock,
          stitched_ingress_record: mockStitchedIngress,
          from_participant: 'proc:10',
          to_participant: 'proc:12',
          sibling_relation: 'SEQUENTIAL',
          offset_us: 2000,
          duration_us: 15000,
          replay_overlay: {
            status: 'SCOPED_HIT',
          },
        },
      ],
      parameter_lineages: [
        {
          from_record_id: '101',
          from_side: 'REQ',
          from_field_path: 'req.sku_id',
          to_record_id: '102',
          to_side: 'REQ',
          to_field_path: 'req.sku_id',
          sample_value: 'SKU_888',
        },
      ],
      entity_chains: [
        {
          entity_key: 'order_id:ORD_9981',
          field_name: 'order_id',
          entity_value: 'ORD_9981',
          steps: [{ root_record_id: '101', seq_no: 1, operation: 'CreateOrder', role: 'PRODUCER' }],
        },
      ],
    };

    const svgHtml = renderToString(
      <SequenceSwimlaneCanvas
        sequence={mockSequence}
        selectedStepIndex={1}
        onSelectStep={() => {}}
      />
    );
    expect(svgHtml).toContain('data-testid="sequence-svg-canvas"');
    expect(svgHtml).toContain('<svg');
    expect(svgHtml).toContain('api-gw');
    expect(svgHtml).toContain('Proc_Order');
    expect(svgHtml).toContain('Proc_Inventory');
    expect(svgHtml).toContain('CreateOrder');
    expect(svgHtml).toContain('[✅ SCOPED_HIT 精确匹配]');
    expect(svgHtml).toContain('data-testid="toggle-show-lineage"');
    expect(svgHtml).toContain('SKU_888');

    // 验证 parameter_lineages 为 null/undefined 时的稳健防御，防 TypeError: Cannot read properties of null (reading 'length')
    const nullLineagesSequence: CallChainSequenceDTO = {
      ...mockSequence,
      parameter_lineages: null,
      entity_chains: null,
    };
    const nullLineageHtml = renderToString(
      <SequenceSwimlaneCanvas
        sequence={nullLineagesSequence}
        selectedStepIndex={1}
        onSelectStep={() => {}}
      />
    );
    expect(nullLineageHtml).toContain('显示参数传递血缘 (0 处)');
    expect(nullLineageHtml).toContain('data-testid="sequence-svg-canvas"');
  });

  // T-M13-12: 调用链闭包重放抽屉、前置依赖链勾选回放与 XSS 安全防御
  it('T-M13-12: 闭包专属下游 Mock 展示、前置有状态依赖提示卡与 XSS 安全转义防护', () => {
    const mockProcs: Process[] = [
      {
        id: 'p-order-1',
        name: 'Proc_Order_SUT',
        listen_port: 8091,
        agent_id: 'agent-1',
        process_modules: [{ process_id: 'p-order-1', module_id: '1', module: { id: '1', name: 'OrderModule', code: 'order' } }],
      },
    ];
    const mockAgents: Agent[] = [
      {
        id: 'agent-1',
        name: 'Agent-Dev',
        endpoint: 'http://127.0.0.1:9091',
        scope: 'PRIVATE',
        owner_id: '1',
        status: 'ONLINE',
        lease_type: '',
      },
    ];

    // 1. 注入包含恶意 XSS 脚本的方法名与实体键值
    const maliciousRecord: RpcRecordSummary = {
      id: '105',
      session_id: '1',
      seq_no: 5,
      process_id: '10',
      direction: 'INGRESS',
      exchange_type: 'UNARY',
      sno: '1005',
      service_name: '<script>evil(1)</script>',
      operation: 'CancelOrder<svg onload=evil(2)>',
      latency_us: 2000,
      status_code: 0,
      decode_status: 'SUCCESS',
      is_replayable: true,
    };

    const html = renderToString(
      <SinglePacketReplayContent
        record={maliciousRecord}
        allProcesses={mockProcs}
        allAgents={mockAgents}
        currentUserId={1}
      />
    );

    // 断言纯文本安全转义，绝不可执行
    expect(html).toContain('&lt;script&gt;evil(1)&lt;/script&gt;');
    expect(html).toContain('CancelOrder&lt;svg onload=evil(2)&gt;');
    expect(html).not.toContain('<script>evil(1)</script>');
    expect(html).not.toContain('<svg onload=evil(2)>');

    // 断言闭包预览卡片渲染
    expect(html).toContain('data-testid="scoped-mocks-card"');
    expect(html).toContain('专属下游 ScopedMock 闭包预览 (RecordID 隔离)');

    // 2. 渲染实体链胶囊过滤条
    const stripHtml = renderToString(
      <EntityLifecycleFilterStrip
        chains={[
          {
            entity_key: 'order_id:ORD_9981',
            field_name: 'order_id',
            entity_value: 'ORD_9981',
            steps: [
              { root_record_id: '101', seq_no: 1, operation: 'CreateOrder', role: 'PRODUCER' },
              { root_record_id: '105', seq_no: 5, operation: 'CancelOrder', role: 'CONSUMER' },
            ],
          },
        ]}
        selectedEntityKey={undefined}
        onSelectEntityKey={() => {}}
      />
    );
    expect(stripHtml).toContain('order_id=ORD_9981');
    expect(stripHtml).toContain('2 笔');
  });

  // T-M13-13: 验证因果树与平铺表拓扑端点自适应双向降级与零 - ➔ - 保证 (AC-03)
  it('T-M13-13: 验证自适应双向降级兜底逻辑与零 - ➔ - 呈现 (AC-03)', () => {
    // 1. 测试纯 IP 提取
    expect(extractPureIP('127.0.0.1:45184')).toBe('127.0.0.1');
    expect(extractPureIP('[::1]:8080')).toBe('::1');
    expect(extractPureIP('192.168.1.100')).toBe('192.168.1.100');
    expect(extractPureIP('')).toBe('');

    // 2. 测试 INGRESS 报文缺少源模块时的降级 (外部客户端)
    const ingressEp1 = resolveTopologyEndpoints({
      direction: 'INGRESS',
      src_addr: '127.0.0.1:45184',
      process_name: 'demo.order.OrderService',
    });
    expect(ingressEp1.srcName).toBe('外部客户端 (127.0.0.1)');
    expect(ingressEp1.dstName).toBe('demo.order.OrderService');

    const ingressEp2 = resolveTopologyEndpoints({
      direction: 'INGRESS',
      dst_module_name: '订单交易核心模块',
    });
    expect(ingressEp2.srcName).toBe('外部客户端');
    expect(ingressEp2.dstName).toBe('订单交易核心模块');

    // 3. 测试 EGRESS 报文缺少下游模块时的降级 (主调方为本地进程，被调方为目标接口)
    const egressEp = resolveTopologyEndpoints({
      direction: 'EGRESS',
      process_name: 'demo.order.OrderService',
      service_name: 'demo.inventory.InventoryService',
      dst_addr: '127.0.0.1:9002',
    });
    expect(egressEp.srcName).toBe('demo.order.OrderService');
    expect(egressEp.dstName).toBe('demo.inventory.InventoryService');

    // 4. 模拟无元数据的降级报文在树表和流水表中的真实渲染
    const degradedRoot: RpcRecordSummary = {
      id: '201',
      session_id: '1',
      seq_no: 1,
      process_id: '10',
      process_name: 'demo.order.OrderService',
      src_addr: '127.0.0.1:52134',
      dst_addr: '127.0.0.1:9001',
      direction: 'INGRESS',
      exchange_type: 'UNARY',
      sno: '1001',
      service_name: 'demo.order.OrderService',
      operation: 'CreateOrder',
      status_code: 0,
      decode_status: 'SUCCESS',
      is_replayable: true,
    };

    const degradedChild: RpcRecordSummary = {
      id: '202',
      session_id: '1',
      seq_no: 2,
      process_id: '10',
      process_name: 'demo.order.OrderService',
      src_addr: '127.0.0.1:52136',
      dst_addr: '127.0.0.1:9002',
      direction: 'EGRESS',
      exchange_type: 'UNARY',
      sno: '1002',
      service_name: 'demo.inventory.InventoryService',
      operation: 'GetItemStock',
      status_code: 0,
      decode_status: 'SUCCESS',
      is_replayable: false,
    };

    const treeHtml = renderToString(
      <CallChainTreeTable
        groups={[
          {
            root_record_id: '201',
            trace_id: 'trace-m13-002',
            total_node_count: 2,
            truncated_children_count: 0,
            total_duration_us: 10000,
            has_protocol_error: false,
            has_biz_error: false,
            has_compensation: false,
            entity_tags: [],
            root: {
              record: degradedRoot,
              depth: 0,
              link_confidence: 'ROOT',
              sibling_relation: 'ROOT',
              waterfall_offset_pct: 0,
              waterfall_width_pct: 100,
              is_critical_path: true,
              matched_filter: false,
              children: [
                {
                  record: degradedChild,
                  depth: 1,
                  link_confidence: 'DOTR_EXACT',
                  sibling_relation: 'SEQUENTIAL',
                  waterfall_offset_pct: 10,
                  waterfall_width_pct: 30,
                  is_critical_path: false,
                  matched_filter: false,
                  children: [],
                },
              ],
            },
          },
        ]}
        onSelectRecordForAnatomy={() => {}}
        onOpenSequenceDrawer={() => {}}
        forceExpandAll={true}
      />
    );

    // 绝对严禁出现生硬的 - ➔ -
    expect(treeHtml).not.toContain('- ➔ -');
    expect(treeHtml).toContain('外部客户端 (127.0.0.1) ➔ demo.order.OrderService');
    expect(treeHtml).toContain('demo.order.OrderService ➔ demo.inventory.InventoryService');
    // 断言表头指南图例
    expect(treeHtml).toContain('图例指南');
    expect(treeHtml).toContain('ℹ️');

    // 验证平铺表
    const flatHtml = renderToString(
      <RpcRecordTable
        records={[degradedRoot, degradedChild]}
        onSelectRecord={() => {}}
      />
    );
    expect(flatHtml).not.toContain('- ➔ -');
    expect(flatHtml).toContain('外部客户端 (127.0.0.1) ➔ demo.order.OrderService');
  });

  it('T-M13-14: 泳道画布支持工具栏扩展、超长参与者截断提示与同进程自调用自环绘制', () => {
    const longTitle = 'very-long-service-participant-name-exceeds-20';
    const selfCallSeq: CallChainSequenceDTO = {
      root_record_id: '301',
      trace_id: 'trace-self-001',
      total_duration_us: 1200,
      participants: [
        {
          participant_key: 'proc:99',
          title: longTitle,
          subtitle: '127.0.0.1:9001-very-long-address',
          kind: 'MONITORED_PROCESS',
        },
      ],
      steps: [
        {
          step_index: 1,
          record: {
            ...mockRootSummary,
            id: '301',
            operation: 'InternalSelfLoopOp',
          },
          from_participant: 'proc:99',
          to_participant: 'proc:99',
          sibling_relation: 'ROOT',
          offset_us: 0,
          duration_us: 1200,
        },
      ],
      parameter_lineages: [],
      entity_chains: [],
    };

    const html = renderToString(
      <SequenceSwimlaneCanvas
        sequence={selfCallSeq}
        selectedStepIndex={1}
        onSelectStep={() => {}}
        toolbarExtra={<button type="button" data-testid="toggle-anatomy-panel">展开报文解剖</button>}
      />
    );

    expect(html).toContain('data-testid="toggle-anatomy-panel"');
    expect(html).toContain('展开报文解剖');
    expect(html).toContain(`<title>${longTitle}</title>`);
    expect(html).toContain('…');
    expect(html).toContain('<path');
    expect(html).toContain('InternalSelfLoopOp');

    const closedDrawerHtml = renderToString(
      <CallChainSequenceDrawer
        open={false}
        onClose={() => {}}
        sessionId="1"
        rootRecordId="301"
      />
    );
    expect(closedDrawerHtml).toBe('');
  });

  it('TC-NOISE-UI-01: 渲染折叠噪音聚合胶囊、破格噪音徽章与 DebugSessionContextBar 隐藏开关', () => {
    const treeWithFoldedNoise: CallChainGroupDTO[] = [
      {
        root_record_id: '101',
        trace_id: 'trace-noise-01',
        total_node_count: 2,
        truncated_children_count: 0,
        total_duration_us: 12000,
        has_protocol_error: true,
        has_biz_error: false,
        has_compensation: false,
        entity_tags: [],
        root: {
          record: mockRootSummary,
          depth: 0,
          link_confidence: 'ROOT',
          sibling_relation: 'ROOT',
          waterfall_offset_pct: 0,
          waterfall_width_pct: 100,
          is_critical_path: true,
          matched_filter: true,
          children: [
            {
              record: {
                ...mockChildLock,
                id: '199',
                service_name: 'infra.LogService',
                operation: 'FlushErr',
                is_noise: true,
              },
              depth: 1,
              link_confidence: 'DOTR_EXACT',
              sibling_relation: 'SEQUENTIAL',
              waterfall_offset_pct: 10,
              waterfall_width_pct: 20,
              is_critical_path: false,
              matched_filter: true,
              children: [],
            },
          ],
          folded_noise_summary: {
            total_count: 5,
            total_duration_us: 1500,
            breakdown: [
              { service_name: 'infra.LogService', operation: 'Write', count: 3, total_duration_us: 900 },
              { service_name: 'infra.MonitorService', operation: 'Beat', count: 2, total_duration_us: 600 },
            ],
          },
          folded_noise_children: [],
        },
      },
    ];

    const treeHtml = renderToString(
      <CallChainTreeTable
        groups={treeWithFoldedNoise}
        onSelectRecordForAnatomy={() => {}}
        onOpenSequenceDrawer={() => {}}
        isAdmin={true}
        onMuteServiceInView={() => {}}
        onAddGlobalNoiseRule={() => {}}
      />
    );

    expect(treeHtml).toContain('folded-noise-row-101');
    expect(treeHtml).toContain('已折叠');
    expect(treeHtml).toContain('infra.LogService.Write (×3)');
    expect(treeHtml).toContain('badge-noise-node-199');
    expect(treeHtml).toContain('btn-mute-service-101');
    expect(treeHtml).toContain('btn-add-global-noise-101');

    const ctxHtml = renderToString(
      <DebugSessionContextBar
        currentSessionId="1"
        sessions={[
          {
            id: '1',
            session_no: 'REC_01',
            name: 'test-sess',
            scope: 'PRIVATE',
            status: 'COMPLETED',
            target_process_ids: ['10'],
            max_duration_sec: 1800,
            max_frames: 100000,
            captured_frames: 20,
            filtered_noise_frames: 180,
          },
        ]}
        onSelectSession={() => {}}
        liveStreamActive={false}
        onToggleLiveStream={() => {}}
        isPaused={false}
        onTogglePause={() => {}}
        hideNoise={true}
        hiddenNoiseCount={5}
        onToggleHideNoise={() => {}}
      />
    );

    expect(ctxHtml).toContain('session-filtered-noise-badge');
    expect(ctxHtml).toContain('源头已过滤 180 帧');
    expect(ctxHtml).toContain('btn-toggle-hide-noise');
    expect(ctxHtml).toContain('已隐 5');
  });

  it('TC-ENTITY-STRIP-01: 有状态业务实体按字段分组、生命线提示、跨字段搜索与大批量截断', () => {
    const mkSteps = (count: number) =>
      Array.from({ length: count }, (_, idx) => ({
        root_record_id: String(100 + idx),
        seq_no: idx + 1,
        operation: idx === 0 ? 'CreateOrder' : `StepOp${idx}`,
        role: (idx === 0 ? 'PRODUCER' : 'CONSUMER') as 'PRODUCER' | 'CONSUMER',
      }));

    // 1. 构造 8 个字段维度，其中首维度 order_id 含 15 个实体值
    const chains: EntityLifecycleChainDTO[] = [];
    for (let i = 1; i <= 15; i += 1) {
      chains.push({
        entity_key: `order_id:ORD-${String(i).padStart(2, '0')}`,
        field_name: 'order_id',
        entity_value: `ORD-${String(i).padStart(2, '0')}`,
        steps: mkSteps(i),
      });
    }
    const extraFields = [
      'sku_id',
      'lock_id',
      'biz_order_id',
      'payment_tx_no',
      'tx_serial_no',
      'refund_serial_no',
      'trace_token',
    ];
    extraFields.forEach((field, idx) => {
      chains.push({
        entity_key: `${field}:VAL-${idx + 1}`,
        field_name: field,
        entity_value: `VAL-${idx + 1}`,
        steps: mkSteps(8 - idx),
      });
    });

    // 断言分组聚合：组间按总笔数降序，组内按笔数降序
    const groups = groupEntityChainsByField(chains);
    expect(groups).toHaveLength(8);
    expect(groups[0].fieldName).toBe('order_id');
    expect(groups[0].items).toHaveLength(15);
    expect(groups[0].items[0].entity_value).toBe('ORD-15');
    expect(groups[0].items[14].entity_value).toBe('ORD-01');

    // 断言跨字段大小写不敏感匹配与空查询处理
    expect(filterEntityChains(chains, '')).toEqual([]);
    expect(filterEntityChains(chains, '   ')).toEqual([]);
    expect(filterEntityChains(chains, 'not-exist-xyz')).toEqual([]);
    const matched = filterEntityChains(chains, 'ord-15');
    expect(matched).toHaveLength(1);
    expect(matched[0].entity_key).toBe('order_id:ORD-15');
    const matchedByPair = filterEntityChains(chains, 'sku_id=val-1');
    expect(matchedByPair).toHaveLength(1);
    expect(matchedByPair[0].field_name).toBe('sku_id');

    // 断言生命线 Tooltip 格式（含超过 4 步时的省略号）
    const tooltipShort = formatEntityLifecycleTooltip({
      entity_key: 'sku_id:SKU-1',
      field_name: 'sku_id',
      entity_value: 'SKU-1',
      steps: mkSteps(2),
    });
    expect(tooltipShort).toBe('sku_id=SKU-1 · 2 笔 · CreateOrder(P) → StepOp1(C)');

    const tooltipLong = formatEntityLifecycleTooltip({
      entity_key: 'order_id:ORD-15',
      field_name: 'order_id',
      entity_value: 'ORD-15',
      steps: mkSteps(6),
    });
    expect(tooltipLong).toContain('order_id=ORD-15 · 6 笔');
    expect(tooltipLong).toContain('CreateOrder(P) → StepOp1(C) → StepOp2(C) → StepOp3(C)…');

    // 2. 渲染完整组件：校验内联最多 6 个维度、+2 更多按钮、单维度默认截断 10 个与已选固定 Chip
    const html = renderToString(
      <EntityLifecycleFilterStrip
        chains={chains}
        selectedEntityKey="order_id:ORD-15"
        onSelectEntityKey={() => {}}
      />
    );
    expect(html).toContain('data-testid="entity-lifecycle-filter-strip"');
    expect(html).toContain('data-testid="entity-selected-chip"');
    expect(html).toContain('已选:');
    expect(html).toContain('order_id=ORD-15');
    expect(html).toContain('code-debug-entity-clear-btn');
    expect(html).toContain('data-testid="btn-more-entity-fields"');
    expect(html).toContain('+2 更多');
    expect(html).toContain('data-testid="btn-toggle-entity-expand"');
    expect(html).toContain('展开全部 15 个');
    expect(html).toContain('data-testid="entity-search-input"');
    expect(html).toContain('data-testid="btn-toggle-entity-strip"');
    // 前 10 个高频值在默认展开列表内，第 15 个（笔数最少 ORD-01）被折叠
    expect(html).toContain('ORD-15');
    expect(html).toContain('ORD-06');
    expect(html).not.toContain('ORD-01');

    // 3. 空数组兜底不渲染
    const emptyHtml = renderToString(
      <EntityLifecycleFilterStrip
        chains={[]}
        selectedEntityKey={undefined}
        onSelectEntityKey={() => {}}
      />
    );
    expect(emptyHtml).toBe('');
  });

  it('TC-SEQ-LINEAGE-01: 泳道参数血缘自环过滤、同步骤对聚合、双向轨道分流与零重叠防裁切几何布局', () => {
    const step1: CallChainSequenceDTO['steps'][number] = {
      step_index: 1,
      record: { ...mockRootSummary, id: '501', operation: 'GetCompositeQuote' },
      from_participant: 'caller:client',
      to_participant: 'proc:10',
      sibling_relation: 'ROOT',
      offset_us: 0,
      duration_us: 76725,
    };
    const step2: CallChainSequenceDTO['steps'][number] = {
      step_index: 2,
      record: { ...mockChildLock, id: '502', operation: 'GetItemStock' },
      stitched_ingress_record: { ...mockStitchedIngress, id: '512', operation: 'GetItemStock' },
      from_participant: 'proc:10',
      to_participant: 'proc:12',
      sibling_relation: 'SEQUENTIAL',
      offset_us: 1000,
      duration_us: 11752,
    };
    const step3: CallChainSequenceDTO['steps'][number] = {
      step_index: 3,
      record: { ...mockChildComp, id: '503', operation: 'GetBalance' },
      from_participant: 'proc:10',
      to_participant: 'proc:13',
      sibling_relation: 'SEQUENTIAL',
      offset_us: 15000,
      duration_us: 10240,
    };
    const steps = [step1, step2, step3];

    // 构造包含:
    // - 自环噪音 (501->501, 502->512 跨跳同步骤伪自环)
    // - 多条同步骤对重复/不同字段 (1->2 重复 2 次 + 另一字段)
    // - 跨步向下 (1->3) 与结果回流向上 (3->1, 2->1)
    const rawLineages: ParameterLineageEdgeDTO[] = [
      {
        from_record_id: '501',
        from_side: 'RSP',
        from_field_path: 'rsp.sku_id',
        to_record_id: '501',
        to_side: 'REQ',
        to_field_path: 'req.sku_id',
        sample_value: 'SELF_LOOP_DROP',
      },
      {
        from_record_id: '502',
        from_side: 'REQ',
        from_field_path: 'req.sku_id',
        to_record_id: '512',
        to_side: 'REQ',
        to_field_path: 'req.sku_id',
        sample_value: 'STITCHED_SELF_DROP',
      },
      {
        from_record_id: '501',
        from_side: 'REQ',
        from_field_path: 'req.sku_id',
        to_record_id: '502',
        to_side: 'REQ',
        to_field_path: 'req.sku_id',
        sample_value: 'SKU-101',
      },
      // 完全重复边应去重
      {
        from_record_id: '501',
        from_side: 'REQ',
        from_field_path: 'req.sku_id',
        to_record_id: '502',
        to_side: 'REQ',
        to_field_path: 'req.sku_id',
        sample_value: 'SKU-101',
      },
      {
        from_record_id: '501',
        from_side: 'REQ',
        from_field_path: 'req.warehouse_id',
        to_record_id: '502',
        to_side: 'REQ',
        to_field_path: 'req.warehouse_id',
        sample_value: 'WH-01',
      },
      {
        from_record_id: '501',
        from_side: 'REQ',
        from_field_path: 'req.user_id',
        to_record_id: '503',
        to_side: 'REQ',
        to_field_path: 'req.user_id',
        sample_value: 'Alice_VIP_001',
      },
      {
        from_record_id: '503',
        from_side: 'RSP',
        from_field_path: 'rsp.balance',
        to_record_id: '501',
        to_side: 'RSP',
        to_field_path: 'rsp.balance',
        sample_value: '9500',
      },
      {
        from_record_id: '502',
        from_side: 'RSP',
        from_field_path: 'rsp.stock_code',
        to_record_id: '501',
        to_side: 'RSP',
        to_field_path: 'rsp.stock_code',
        sample_value: 'STK_OK',
      },
    ];

    const groups = buildLineageArcGroups(steps, rawLineages);
    // 自环与同步骤缝合边必须被剔除，剩余 4 个步骤对: 1->2, 2->1, 1->3, 3->1
    expect(groups).toHaveLength(4);
    expect(groups.some((g) => g.pillText.includes('SELF_LOOP_DROP'))).toBe(false);
    expect(groups.some((g) => g.pillText.includes('STITCHED_SELF_DROP'))).toBe(false);

    const g12 = groups.find((g) => g.groupKey === '1->2');
    expect(g12).toBeDefined();
    expect(g12?.items).toHaveLength(2);
    expect(g12?.direction).toBe('down');
    expect(g12?.pillText).toBe('SKU-101 +1');

    const g31 = groups.find((g) => g.groupKey === '3->1');
    expect(g31).toBeDefined();
    expect(g31?.direction).toBe('up');
    expect(g31?.pillText).toBe('9500');

    // 验证重叠区间的弧线轨道不会重合
    const g21 = groups.find((g) => g.groupKey === '2->1');
    const g13 = groups.find((g) => g.groupKey === '1->3');
    expect(g12?.lane).not.toBe(g21?.lane);
    expect(g13?.lane).not.toBe(g31?.lane);

    // 验证几何布局：零左边界裁切 (pillX >= 16) 且任意两胶囊包围盒零重叠
    const rowYList = [112.5, 197.5, 282.5];
    const layout = layoutLineageGeometry(groups, rowYList, 385);
    expect(layout.arcs).toHaveLength(4);
    expect(layout.participantStartX).toBeGreaterThan(layout.anchorX);

    layout.arcs.forEach((a) => {
      expect(a.pillX).toBeGreaterThanOrEqual(16);
      expect(a.apexX).toBeGreaterThanOrEqual(16);
    });

    for (let i = 0; i < layout.arcs.length; i += 1) {
      for (let j = i + 1; j < layout.arcs.length; j += 1) {
        const a = layout.arcs[i];
        const b = layout.arcs[j];
        const overlapX = a.pillX < b.pillX + b.pillWidth && a.pillX + a.pillWidth > b.pillX;
        const overlapY = a.pillY < b.pillY + b.pillHeight && a.pillY + a.pillHeight > b.pillY;
        expect(overlapX && overlapY).toBe(false);
      }
    }

    // 验证组件渲染包含胶囊标签、图例、明细按钮与完整路径 tooltip
    const html = renderToString(
      <SequenceSwimlaneCanvas
        sequence={{
          root_record_id: '501',
          trace_id: 'tr-seq-lineage-01',
          total_duration_us: 76725,
          participants: [
            { participant_key: 'caller:client', title: 'client', subtitle: '127.0.0.1:50332', kind: 'EXTERNAL_CALLER' },
            { participant_key: 'proc:10', title: 'sut-order', subtitle: '127.0.0.1:9001', kind: 'MONITORED_PROCESS' },
            { participant_key: 'proc:12', title: 'backend-inventory', subtitle: '127.0.0.1:9003', kind: 'MONITORED_PROCESS' },
            { participant_key: 'proc:13', title: 'backend-account', subtitle: '127.0.0.1:9002', kind: 'MONITORED_PROCESS' },
          ],
          steps,
          parameter_lineages: rawLineages,
        }}
        onSelectStep={() => {}}
      />
    );
    expect(html).toContain('显示参数传递血缘 (5 处)');
    expect(html).toContain('SKU-101 +1');
    expect(html).toContain('9500');
    expect(html).toContain('data-testid="toggle-lineage-detail"');
    expect(html).toContain('#1 req.sku_id ➔ #2 req.sku_id = SKU-101');
    expect(html).toContain('↓ 向下传递');
    expect(html).toContain('↑ 结果回流');
    expect(html).not.toContain('SELF_LOOP_DROP');
    expect(html).not.toContain('STITCHED_SELF_DROP');
  });

  it('TC-MNG-LIST-01: 当显式显示 MNG 控制帧时，树视图与平铺表均展示可读管理帧摘要而非空白行', () => {
    const mngRec: RpcRecordSummary = {
      id: '278',
      session_id: '26',
      seq_no: 1,
      process_id: '10',
      process_name: 'wal-proc',
      conn_key: 'c-wal',
      conn_index: 1,
      direction: 'INGRESS',
      exchange_type: 'MNG',
      src_addr: '10.0.0.1:41000',
      dst_addr: '10.0.0.2:8090',
      sno: '0',
      service_name: '',
      operation: '',
      status_code: '0',
      decode_status: 'MNG_RAW',
      is_replayable: false,
      is_noise: true,
      mng_type_name: 'CROS_AUTHORIZE_CONN',
      mng_proc_name: 'WALST',
      mng_rsp_result: false,
    };

    const mngGroup: CallChainGroupDTO = {
      root_record_id: '278',
      trace_id: '',
      total_node_count: 1,
      truncated_children_count: 0,
      total_duration_us: 1,
      has_protocol_error: false,
      has_biz_error: false,
      has_compensation: false,
      entity_tags: [],
      root: {
        record: mngRec,
        depth: 0,
        link_confidence: 'ROOT',
        sibling_relation: 'ROOT',
        waterfall_offset_pct: 0,
        waterfall_width_pct: 100,
        is_critical_path: false,
        matched_filter: false,
        children: [],
      },
    };

    const treeHtml = renderToString(
      <CallChainTreeTable
        groups={[mngGroup]}
        onSelectRecordForAnatomy={() => {}}
        onOpenSequenceDrawer={() => {}}
        onMuteServiceInView={() => {}}
      />
    );
    expect(treeHtml).toContain('连接鉴权 (请求)');
    expect(treeHtml).toContain('CROS_AUTHORIZE_CONN · 进程: WALST');
    expect(treeHtml).toContain('🛡️ 控制帧');

    const flatHtml = renderToString(
      <RpcRecordTable
        records={[mngRec]}
        onSelectRecord={() => {}}
        onMuteServiceInView={() => {}}
      />
    );
    expect(flatHtml).toContain('连接鉴权 (请求)');
    expect(flatHtml).toContain('CROS_AUTHORIZE_CONN · 进程: WALST');
    expect(flatHtml).toContain('🛡️ 控制帧');
  });
});

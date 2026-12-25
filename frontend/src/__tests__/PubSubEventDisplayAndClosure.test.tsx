import { describe, it, expect } from 'vitest';
import { renderToStaticMarkup, renderToString } from 'react-dom/server';
import { EventReceipts } from '../pages/RecordingWorkbenchPage/EventReceipts';
import { StaticRouter } from 'react-router-dom/server';
import { EventAnatomyContent } from '../components/PacketAnatomyDrawer';
import { SequenceSwimlaneCanvas } from '../pages/CallChainWorkbenchPage/SequenceSwimlaneCanvas';
import { CallChainTreeTable } from '../pages/CallChainWorkbenchPage/CallChainTreeTable';
import { SinglePacketReplayContent } from '../pages/CallChainWorkbenchPage/SinglePacketReplayDrawer';
import { EventChannelCard } from '../pages/DashboardWorkbenchPage/EventChannelCard';
import { PolicyRow } from '../pages/AgentManagementPage/EventPoliciesModal';
import { rollupEdges } from '../components/ArchCanvas/model/rollup';
import { detectCycles } from '../components/ArchCanvas/model/metrics';
import { resolveEdgeVisualStyle } from '../components/ArchCanvas/layout/layoutProcessor';
import type {
  CallChainGroupDTO,
  CallChainSequenceDTO,
  ContractEventAnatomyDTO,
  Process,
  ReplayItem,
  RecordingSession,
  RpcRecordSummary,
} from '../types';
import type { GraphEdge, GraphNode } from '../types/topology_graph';

describe('PUB/SUB Contract Event Display & Closure Suite', () => {
  it('renders EventAnatomyContent with 16B correlation highlight and related RPCs', () => {
    const anatomy: ContractEventAnatomyDTO = {
      id: '901',
      session_id: '55',
      occurred_at: '2026-12-18T09:00:00Z',
      topic: 'MSC_PARA_EVENT',
      side: 'PUB',
      attributed: true,
      attribution_label: '契约事件',
      payload_schema: 'SCActionResultAvailableMsg',
      payload_sha256: 'deadbeef12345678',
      payload_length: 16,
      pid: 11697,
      uid: 1006,
      process_name: 'sc_proc',
      stateful: true,
      data_with_trace: {
        trace_id: '500',
        span_id: '2',
        father_span_id: '1',
        raw_data_len: 16,
      },
      correlation: {
        field: 'actionId',
        offset: 8,
        value: 1000113,
        raw_map: { actionId: 1000113 },
      },
      decoded_json: { errorCode: 0, actionId: 1000113, isCancelled: 0 },
      field_segments: [
        { offset_start: 0, byte_length: 8, field_name: 'errorCode', type_name: 'uint64 (LE)', raw_hex: '00 00 00 00 00 00 00 00', display_value: '0 (0x0)' },
        { offset_start: 8, byte_length: 4, field_name: 'actionId', type_name: 'int32 (LE)', raw_hex: '31 42 0F 00', display_value: '1000113', is_correlation: true },
        { offset_start: 12, byte_length: 4, field_name: 'isCancelled', type_name: 'int32 (LE)', raw_hex: '00 00 00 00', display_value: '0' },
      ],
      raw_hex_lines: [
        {
          offset_hex: '0000',
          hex_cols: '00 00 00 00 00 00 00 00 31 42 0F 00 00 00 00 00',
          ascii_cols: '........1B......',
          highlight_start: 8,
          highlight_end: 12,
        },
      ],
      related_rpcs: [
        {
          record_id: '350',
          seq_no: 12,
          direction: 'INGRESS',
          service_name: 'WALService',
          operation: 'WALGetResultPeriodicScanA',
          relation: 'CORRELATION_CONSUMER',
        },
      ],
    };

    const html = renderToString(<EventAnatomyContent data={anatomy} />);
    expect(html).toContain('MSC_PARA_EVENT');
    expect(html).toContain('契约事件');
    expect(html).toContain('1000113');
    expect(html).toContain('WALGetResultPeriodicScanA');
    expect(html).toContain('#12 (ID:350)');
    expect(html).not.toContain('#350 · seq 12');
    expect(html).toContain('event-raw-hex');
  });

  it('renders SequenceSwimlaneCanvas with CONTRACT_EVENT step and RPC<->Event lineage arc', () => {
    const seq: CallChainSequenceDTO = {
      root_record_id: '350',
      trace_id: '501',
      total_duration_us: 6000,
      event_step_count: 1,
      participants: [
        { participant_key: 'caller:client', title: 'Caller', subtitle: '127.0.0.1', kind: 'EXTERNAL_CALLER' },
        { participant_key: 'proc:1', title: 'WALProcess', subtitle: '127.0.0.1:9001', kind: 'MONITORED_PROCESS' },
        { participant_key: 'event_pub:sc_proc', title: 'sc_proc', subtitle: 'PID 11697', kind: 'EVENT_BROKER' },
      ],
      steps: [
        {
          step_index: 1,
          step_kind: 'CONTRACT_EVENT',
          record: {
            id: 'event:901',
            session_id: '55',
            process_id: '0',
            direction: 'EGRESS',
            exchange_type: 'ONEWAY',
            sno: '0',
            service_name: 'MSC_PARA_EVENT',
            operation: 'MSC_PARA_EVENT',
            status_code: '0',
            decode_status: 'SUCCESS',
            is_replayable: false,
          },
          event: {
            id: '901',
            occurred_at: '2026-12-18T09:00:00Z',
            occurred_at_ns: 1000,
            topic: 'MSC_PARA_EVENT',
            side: 'PUB',
            attributed: true,
            payload_sha256: 'deadbeef',
            correlation: { actionId: 1000113 },
          },
          from_participant: 'event_pub:sc_proc',
          to_participant: 'proc:1',
          sibling_relation: 'PARALLEL',
          offset_us: 0,
          duration_us: 0,
        },
        {
          step_index: 2,
          step_kind: 'RPC',
          record: {
            id: '350',
            session_id: '55',
            process_id: '1',
            direction: 'INGRESS',
            exchange_type: 'UNARY',
            sno: '101',
            service_name: 'WALService',
            operation: 'WALGetResultPeriodicScanA',
            status_code: '0',
            decode_status: 'SUCCESS',
            is_replayable: true,
          },
          from_participant: 'caller:client',
          to_participant: 'proc:1',
          sibling_relation: 'ROOT',
          offset_us: 100,
          duration_us: 5000,
        },
      ],
      parameter_lineages: [
        {
          from_record_id: 'event:901',
          from_side: 'EVENT',
          from_field_path: 'actionId',
          to_record_id: '350',
          to_side: 'REQ',
          to_field_path: 'actionId',
          sample_value: '1000113',
        },
      ],
    };

    const html = renderToString(<SequenceSwimlaneCanvas sequence={seq} onSelectStep={() => undefined} />);
    expect(html).toContain('⚡ PUB MSC_PARA_EVENT');
    expect(html).toContain('actionId=1000113');
    expect(html).toContain('toggle-show-contract-events');
    expect(html).toContain('lineage-arc-1-&gt;2');
  });

  it('renders EventTraceTimeline inside SinglePacketReplayContent when replayItem has event_trace', () => {
    const rec: RpcRecordSummary = {
      id: '350',
      session_id: '55',
      process_id: '1',
      direction: 'INGRESS',
      exchange_type: 'UNARY',
      sno: '101',
      service_name: 'WALService',
      operation: 'WALGetResultPeriodicScanA',
      status_code: '0',
      decode_status: 'SUCCESS',
      is_replayable: true,
    };
    const proc: Process = {
      id: '1',
      agent_id: '1',
      name: 'wal_proc',
      listen_port: 9001,
      probe_status: 'READY',
    };
    const item: ReplayItem = {
      id: '10',
      task_id: '2',
      seq_no: 1,
      sno: '101',
      service_name: 'WALService',
      operation: 'WALGetResultPeriodicScanA',
      result_status: 'PASS',
      latency_us: 100,
      header_diff_passed: true,
      event_trace: [
        {
          record_id: 350,
          precondition_item_id: 343,
          topic: 'MSC_PARA_EVENT',
          status: 'consumed',
          attempts: 1,
          original_action_id: 1000113,
          injected_action_id: 1000113,
          consumer_operation: 'SCGetActionResultA',
        },
      ],
    };

    const html = renderToString(
      <SinglePacketReplayContent
        record={rec}
        allProcesses={[proc]}
        allAgents={[]}
        replayItem={item}
        contractEventBindings={[]}
      />
    );
    expect(html).toContain('event-trace-timeline');
    expect(html).toContain('MSC_PARA_EVENT');
    expect(html).toContain('consumed (已消费确认)');
  });

  it('handles PUBSUB_EVENT edges cleanly in Rollup, Metrics, and LayoutProcessor', () => {
    const nodes: GraphNode[] = [
      { id: 'mod_1', type: 'MODULE', depth: 0, ancestors: [], name: 'SC模块', sort_order: 1 },
      { id: 'mod_2', type: 'MODULE', depth: 0, ancestors: [], name: 'WAL模块', sort_order: 2 },
    ];
    const edges: GraphEdge[] = [
      {
        id: 'rpc_edge_1',
        kind: 'CROSS_PROCESS',
        source_node_id: 'mod_2',
        target_node_id: 'mod_1',
        services: [{ service_name: 'SCService' }],
      },
      {
        id: 'pubsub_edge_1',
        kind: 'PUBSUB_EVENT',
        source_node_id: 'mod_1',
        target_node_id: 'mod_2',
        services: [{ service_name: 'MSC_PARA_EVENT' }],
      },
    ];

    const expanded = { mod_1: true, mod_2: true };
    const rolled = rollupEdges(nodes, edges, expanded);
    expect(rolled.rollupEdges).toHaveLength(2);
    const pubsubRollup = rolled.rollupEdges.find((e) => e.kind === 'PUBSUB_EVENT');
    expect(pubsubRollup?.id).toContain('rollup_pubsub_event_');

    // PUBSUB_EVENT 不得触发与反向 RPC 边的循环依赖告警
    const cycleRes = detectCycles(['mod_1', 'mod_2'], rolled.rollupEdges);
    expect(cycleRes.cycleNodeIds.size).toBe(0);
    expect(cycleRes.edges.every((e) => !e.isCycle)).toBe(true);

    const style = resolveEdgeVisualStyle({ kind: 'PUBSUB_EVENT' });
    expect(style.statusClass).toBe('code-arch-edge--pubsub-event');
    expect(style.strokeDasharray).toBe('6 3');
  });

  it('renders Dashboard EventChannelCard cleanly inside router', () => {
    const html = renderToString(
      <StaticRouter location="/">
        <EventChannelCard
          eventChannel={{
            total_bindings: 2,
            enabled_bindings: 2,
            stateful_bindings: 2,
            captured_events_7d: 14,
            attributed_events_7d: 12,
            unattributed_events_7d: 2,
            inject_ready_agents: 1,
            probe_ready_agents: 1,
            enabled_policies: 3,
          }}
        />
      </StaticRouter>
    );
    expect(html).toContain('PUB/SUB 契约事件通道');
    expect(html).toContain('dashboard-event-channel-card');
    expect(html).toContain('14');
  });
});

describe('契约事件挂载回执', () => {
  it('区分未挂载、已挂零事件，并保留同 PID 的全部绑定', () => {
    const session = {
      status: 'COMPLETED',
      captured_event_count: 0,
      process_diagnostics: [
        { status: 'MONITORING', message: '普通 RPC' },
        { status: 'EVENT_SKIPPED', message: '控制器角色不唯一' },
        {
          status: 'EVENT_MOUNTED', resolved_pid: 123, resolved_uid: 0,
          event_target: { process_name: 'SC', topics: ['X'], binding_ids: { X: [11, 12] } },
        },
      ],
    } as unknown as RecordingSession;
    const html = renderToString(<EventReceipts session={session} />);
    expect(html).toContain('控制器角色不唯一');
    expect(html).toContain('已挂载但没有事件入库');
    expect(html).toContain('11, 12');
    expect(html).toContain('123');
    expect(html).not.toContain('普通 RPC');
  });
});

describe('共享环境策略', () => {
  it('展示端点、已核实的零 UID 和版本主题，只有管理员可以选择三档策略', () => {
    const view = (canManage: boolean) => renderToStaticMarkup(
      <PolicyRow row={{ csg_endpoint: 'test-a', bound_tenant_uid: 0, mode: 'MANUAL', topics: ['notify'] }}
        canManage={canManage} saving={false} save={async () => undefined} />
    );
    const member = view(false);
    expect(member).toContain('test-a');
    expect(member).toContain('绑定 UID 0');
    expect(member).toContain('notify');
    expect(member).not.toContain('<select');
    const admin = view(true);
    expect(admin.match(/<option /g)).toHaveLength(3);
    expect(admin).toContain('手工重放和 CI');
    expect(admin).not.toContain('指纹');
  });
});

describe('双视图契约事件顺序消歧与时间窗徽标', () => {
  it('CallChainTreeTable 将事件分组置于子调用之后，并展示毫秒时间、相对偏移与窗外告警', () => {
    const group: CallChainGroupDTO = {
      root_record_id: '5',
      trace_id: 't-5',
      total_node_count: 2,
      truncated_children_count: 0,
      total_duration_us: 10000,
      has_protocol_error: false,
      has_biz_error: false,
      has_compensation: false,
      entity_tags: [],
      root: {
        record: {
          id: '5',
          session_id: '1',
          seq_no: 5,
          process_id: '1',
          process_name: 'WAL',
          direction: 'INGRESS',
          exchange_type: 'UNARY',
          sno: '10',
          service_name: 'WALService',
          operation: 'WALRequestPeriodicScanA',
          status_code: '0',
          decode_status: 'SUCCESS',
          is_replayable: true,
          req_captured_at_ns: '1700000000000000000',
        },
        depth: 0,
        link_confidence: 'ROOT',
        sibling_relation: 'ROOT',
        waterfall_offset_pct: 0,
        waterfall_width_pct: 100,
        is_critical_path: true,
        matched_filter: false,
        children: [
          {
            record: {
              id: '6',
              session_id: '1',
              seq_no: 6,
              process_id: '1',
              process_name: 'WAL',
              direction: 'EGRESS',
              exchange_type: 'UNARY',
              sno: '180',
              service_name: 'SCService',
              operation: 'SCQueueActionA',
              status_code: '0',
              decode_status: 'SUCCESS',
              is_replayable: false,
            },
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
      event_count: 1,
      contract_events: [
        {
          id: '901',
          occurred_at: '2026-12-25T12:19:21.345Z',
          occurred_at_ns: 1700000720000000000,
          topic: 'MSC_PARA_EVENT',
          side: 'PUB',
          attributed: true,
          payload_sha256: 'abc',
          correlation: { actionId: 1000158 },
          link_reason: 'CORRELATION_MATCH',
          relative_offset_us: 720_000_000,
          window_status: 'AFTER_CHAIN',
          window_delta_us: 719_990_000,
          window_warning: '事件晚于链路结束 12.0 分钟（超出宽松窗口 10.0 分钟），可能存在关联键复用',
        },
      ],
    };

    const html = renderToString(
      <CallChainTreeTable
        groups={[group]}
        onSelectRecordForAnatomy={() => undefined}
        onOpenSequenceDrawer={() => undefined}
        forceExpandAll={true}
      />
    );

    const childPos = html.indexOf('SCQueueActionA');
    const eventSectionPos = html.indexOf('chain-event-section-5');
    expect(childPos).toBeGreaterThan(-1);
    expect(eventSectionPos).toBeGreaterThan(childPos);
    expect(html).toContain('关联异步契约事件（共 1 条 · 按发生时间排列，非同步调用栈顺序）');
    expect(html).toContain('.345');
    expect(html).toContain('+12.0m');
    expect(html).toContain('chain-event-window-badge-901');
    expect(html).toContain('链路窗外');
    expect(html).toContain('code-chain-event-window-badge--warning');
  });

  it('SequenceSwimlaneCanvas 显示 DOTR 因果时序标题与早于根调用/窗外角标', () => {
    const seq: CallChainSequenceDTO = {
      root_record_id: '5',
      trace_id: 't-5',
      total_duration_us: 1000,
      event_step_count: 2,
      participants: [
        { participant_key: 'caller:client', title: 'Caller', subtitle: '', kind: 'EXTERNAL_CALLER' },
        { participant_key: 'proc:1', title: 'WAL', subtitle: '', kind: 'MONITORED_PROCESS' },
        { participant_key: 'event_pub:sc', title: 'SC', subtitle: '', kind: 'EVENT_BROKER' },
      ],
      steps: [
        {
          step_index: 1,
          step_kind: 'CONTRACT_EVENT',
          record: {
            id: 'event:1', session_id: '1', process_id: '0', direction: 'EGRESS', exchange_type: 'ONEWAY',
            sno: '0', service_name: 'MSC_PARA_EVENT', operation: 'MSC_PARA_EVENT', status_code: '0',
            decode_status: 'SUCCESS', is_replayable: false,
          },
          event: {
            id: '1', occurred_at: '2026-12-25T12:19:20.000Z', occurred_at_ns: 100, topic: 'MSC_PARA_EVENT',
            side: 'PUB', attributed: true, payload_sha256: 'a',
            window_status: 'BEFORE_ROOT', window_delta_us: 2_300_000,
          },
          from_participant: 'event_pub:sc', to_participant: 'proc:1',
          sibling_relation: 'PARALLEL', offset_us: 0, duration_us: 0,
        },
        {
          step_index: 2,
          step_kind: 'CONTRACT_EVENT',
          record: {
            id: 'event:2', session_id: '1', process_id: '0', direction: 'EGRESS', exchange_type: 'ONEWAY',
            sno: '0', service_name: 'MSC_PARA_EVENT', operation: 'MSC_PARA_EVENT', status_code: '0',
            decode_status: 'SUCCESS', is_replayable: false,
          },
          event: {
            id: '2', occurred_at: '2026-12-25T12:19:25.000Z', occurred_at_ns: 500, topic: 'MSC_PARA_EVENT',
            side: 'PUB', attributed: true, payload_sha256: 'b',
            window_status: 'AFTER_CHAIN', window_delta_us: 4_000_000,
          },
          from_participant: 'event_pub:sc', to_participant: 'proc:1',
          sibling_relation: 'PARALLEL', offset_us: 5000, duration_us: 0,
        },
      ],
      parameter_lineages: [],
    };

    const html = renderToString(<SequenceSwimlaneCanvas sequence={seq} onSelectStep={() => undefined} />);
    expect(html).toContain('全链路时序泳道图 (DOTR 因果时序)');
    expect(html).toContain('sequence-step-window-badge-1');
    expect(html).toContain('早于根调用 -2.30s');
    expect(html).toContain('sequence-step-window-badge-2');
    expect(html).toContain('链路窗外 +4.00s');
  });
});

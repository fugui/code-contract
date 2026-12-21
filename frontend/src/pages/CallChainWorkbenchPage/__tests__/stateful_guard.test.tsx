import { describe, expect, it } from 'vitest';
import { renderToString } from 'react-dom/server';
import type { Agent, ContractEventBinding, Process, RpcRecordSummary } from '../../../types';
import { SinglePacketReplayContent } from '../SinglePacketReplayDrawer';

describe('ADR-42 M3: Stateful SinglePacketReplayDrawer Guard', () => {
  const agents: Agent[] = [
    {
      id: 'a1',
      name: 'Agent-Private',
      endpoint: 'http://127.0.0.1:9091',
      scope: 'PRIVATE',
      owner_id: '100',
      status: 'ONLINE',
      lease_type: '',
    },
  ];
  const processes: Process[] = [
    {
      id: 'p1',
      agent_id: 'a1',
      arch_process_id: '49',
      name: 'WAL-Proc',
      listen_port: 9100,
      probe_status: 'READY',
    },
  ];
  const bindings: ContractEventBinding[] = [
    {
      id: 1,
      topic: 'MSC_PARA_EVENT',
      correlation_field: 'actionId',
      correlation_offset: 8,
      payload_schema: 'SCActionResultAvailableMsg',
      entry_operation: 'WALGetResultPeriodicScanA,WALGetResultZigzagScanA',
      stateful: true,
      enabled: true,
    },
  ];

  it('有状态绑定命中的接口在单条盲放时渲染拦截提示并禁用提交按钮', () => {
    const statefulRecord: RpcRecordSummary = {
      id: '350',
      session_id: '10',
      process_id: 'p-src',
      arch_process_id: '49',
      direction: 'INGRESS',
      exchange_type: 'UNARY',
      sno: '10002',
      service_name: 'WALService',
      operation: 'WALGetResultPeriodicScanA',
      latency_us: 1200,
      status_code: 0,
      decode_status: 'SUCCESS',
      dst_module_name: 'M-WAL',
      is_replayable: true,
      captured_at: '2026-12-17T08:00:00Z',
    };

    const html = renderToString(
      <SinglePacketReplayContent
        record={statefulRecord}
        allProcesses={processes}
        allAgents={agents}
        currentUserId={100}
        contractEventBindings={bindings}
      />
    );
    expect(html).toContain('data-testid="stateful-single-packet-guard"');
    expect(html).toContain('MSC_PARA_EVENT');
    expect(html).toContain('WALGetResultPeriodicScanA');
    expect(html).toContain('disabled=""');
  });

  it('多值绑定对 Zigzag 入口同样触发单条盲放拦截', () => {
    const zigzagRecord: RpcRecordSummary = {
      id: '1371',
      session_id: '12',
      process_id: 'p-src',
      arch_process_id: '49',
      direction: 'INGRESS',
      exchange_type: 'UNARY',
      sno: '10009',
      service_name: 'WALService',
      operation: 'WALGetResultZigzagScanA',
      latency_us: 1200,
      status_code: 0,
      decode_status: 'SUCCESS',
      dst_module_name: 'M-WAL',
      is_replayable: true,
      captured_at: '2026-12-21T08:00:00Z',
    };

    const html = renderToString(
      <SinglePacketReplayContent
        record={zigzagRecord}
        allProcesses={processes}
        allAgents={agents}
        currentUserId={100}
        contractEventBindings={bindings}
      />
    );
    expect(html).toContain('data-testid="stateful-single-packet-guard"');
    expect(html).toContain('MSC_PARA_EVENT');
    expect(html).toContain('WALGetResultZigzagScanA');
    expect(html).toContain('disabled=""');
  });

  it('非有状态绑定接口不触发单条盲放拦截', () => {
    const normalRecord: RpcRecordSummary = {
      id: '351',
      session_id: '10',
      process_id: 'p-src',
      arch_process_id: '49',
      direction: 'INGRESS',
      exchange_type: 'UNARY',
      sno: '10003',
      service_name: 'WALService',
      operation: 'WALPingA',
      latency_us: 500,
      status_code: 0,
      decode_status: 'SUCCESS',
      dst_module_name: 'M-WAL',
      is_replayable: true,
      captured_at: '2026-12-17T08:00:01Z',
    };

    const html = renderToString(
      <SinglePacketReplayContent
        record={normalRecord}
        allProcesses={processes}
        allAgents={agents}
        currentUserId={100}
        contractEventBindings={bindings}
      />
    );
    expect(html).not.toContain('data-testid="stateful-single-packet-guard"');
  });
});

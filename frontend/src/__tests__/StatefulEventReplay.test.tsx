import { describe, expect, it } from 'vitest';
import { renderToString } from 'react-dom/server';
import { statefulExceptionPayload } from '../pages/StatefulException';
import { EventTraceTimeline } from '../pages/ReplayWorkbenchPage/ReplayReportDrawer/EventTraceTimeline';

describe('有状态入口重放', () => {
  it('只提交逐项确认的例外，关闭后不继承旧值', () => {
    const items = [848, 863];
    expect(statefulExceptionPayload(true, ' 验证超时 ', [863], items)).toEqual({
      allow_stateful_blind: true, stateful_blind_reason: '验证超时', stateful_blind_item_ids: [863],
    });
    expect(statefulExceptionPayload(false, '旧原因', [863], items)).toEqual({});
    expect(() => statefulExceptionPayload(true, '验证超时', [], items)).toThrow();
    expect(() => statefulExceptionPayload(true, '验证超时', [863], [848])).toThrow();
    expect(() => statefulExceptionPayload(true, '   ', [863], items)).toThrow();
  });

  it('消费耗时以首次发送为起点，区分计划键和本次尝试', () => {
    const html = renderToString(
      <EventTraceTimeline traces={[{
        record_id: 20, precondition_item_id: 10, topic: 'MSC_PARA_EVENT', status: 'consumed',
        plan_idempotency_key: '88:20:501', idempotency_key: '88:20:501:2', attempts: 2,
        first_send_at_ns: 1000000000, injected_at_ns: 1010000000, consumed_at_ns: 1012000000,
      }]} />
    );
    expect(html).toContain('88:20:501:2');
    expect(html).toContain('计划');
    expect(html).toContain('12.00 ms');
  });
});

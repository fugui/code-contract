import { describe, expect, it, vi, beforeEach } from 'vitest';
import { renderToString } from 'react-dom/server';
import { CrossSideCorrelationPane } from '../components/CrossSideCorrelationPane/CrossSideCorrelationPane';
import { SessionContractEventsDrawer } from '../pages/RecordingWorkbenchPage/SessionContractEventsDrawer';
import * as eventApi from '../api/contract_event';
import type { CrossSideCorrelationReport, RecordingSession } from '../types';

vi.mock('../api/client', async () => {
  const actual = await vi.importActual<typeof import('../api/client')>('../api/client');
  return {
    ...actual,
    apiRequest: vi.fn().mockResolvedValue({}),
  };
});

import { apiRequest } from '../api/client';

describe('ADR-46 M46-C1a CrossSideCorrelationPane & SessionContractEventsDrawer', () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  const mockSession: RecordingSession = {
    id: '99',
    session_no: 'REC_99',
    name: 'M46-C1a 跨侧对账会话',
    scope: 'SHARED',
    status: 'COMPLETED',
    target_process_ids: ['10'],
    max_duration_sec: 60,
    max_frames: 1000,
    captured_frames: 10,
    captured_event_count: 2,
    observed_event_count: 4,
    blind_observation_enabled: true,
  };

  const mockReport: CrossSideCorrelationReport = {
    session_id: 99,
    summary: {
      total_pub_count: 2,
      total_deliver_count: 4,
      exact_group_count: 1,
      weak_group_count: 1,
      pub_only_count: 0,
      deliver_only_count: 0,
    },
    groups: [
      {
        group_key: 'quad:MSC_PARA_EVENT|500|123|abc',
        topic: 'MSC_PARA_EVENT',
        trace_id: '500',
        span_id: '123',
        payload_sha256: 'abcdef0123456789abcdef',
        confidence: 'WEAK_CANDIDATE',
        weak_reason: 'MULTI_PUB_SAME_KEY',
        multi_pub_ambiguous: true,
        can_auto_merge: false,
        pubs: [
          { source_layer: 'CONTRACT', record_id: '1', source_seq: 1, occurred_at: '2026-12-24T01:00:00Z', occurred_at_ns: 1, side: 'PUB', topic: 'MSC_PARA_EVENT', process_id: 8, process_name: 'sc' },
          { source_layer: 'CONTRACT', record_id: '2', source_seq: 2, occurred_at: '2026-12-24T01:00:00Z', occurred_at_ns: 2, side: 'PUB', topic: 'MSC_PARA_EVENT', process_id: 8, process_name: 'sc' },
        ],
        delivers: [
          { source_layer: 'OBSERVATION', record_id: '10', source_seq: 1, occurred_at: '2026-12-24T01:00:00Z', occurred_at_ns: 3, side: 'DELIVER', topic: 'MSC_PARA_EVENT', process_id: 10, process_name: 'wal' },
          { source_layer: 'OBSERVATION', record_id: '11', source_seq: 2, occurred_at: '2026-12-24T01:00:00Z', occurred_at_ns: 4, side: 'DELIVER', topic: 'MSC_PARA_EVENT', process_id: 10, process_name: 'wal' },
          { source_layer: 'OBSERVATION', record_id: '12', source_seq: 1, occurred_at: '2026-12-24T01:00:00Z', occurred_at_ns: 5, side: 'DELIVER', topic: 'MSC_PARA_EVENT', process_id: 11, process_name: 'csdrl' },
          { source_layer: 'OBSERVATION', record_id: '13', source_seq: 2, occurred_at: '2026-12-24T01:00:00Z', occurred_at_ns: 6, side: 'DELIVER', topic: 'MSC_PARA_EVENT', process_id: 11, process_name: 'csdrl' },
        ],
      },
      {
        group_key: 'quad:ESC_PARA_EVENT|700|42|def',
        topic: 'ESC_PARA_EVENT',
        trace_id: '700',
        span_id: '42',
        payload_sha256: 'def0123456789abcdef',
        confidence: 'EXACT_QUAD',
        can_auto_merge: false,
        pubs: [
          { source_layer: 'CONTRACT', record_id: '20', source_seq: 5, occurred_at: '2026-12-24T01:00:01Z', occurred_at_ns: 10, side: 'PUB', topic: 'ESC_PARA_EVENT', process_id: 9, process_name: 'esnc' },
        ],
        delivers: [
          { source_layer: 'OBSERVATION', record_id: '30', source_seq: 1, occurred_at: '2026-12-24T01:00:01Z', occurred_at_ns: 11, side: 'DELIVER', topic: 'ESC_PARA_EVENT', process_id: 12, process_name: 'rpl' },
        ],
      },
    ],
  };

  it('renders 2 PUB + 4 DELIVER ambiguity and 1:N exact quad without merging', () => {
    const html = renderToString(
      <CrossSideCorrelationPane sessionId="99" initialReport={mockReport} />
    );
    expect(html).toContain('cross-side-correlation-pane');
    expect(html).toContain('不强制合并');
    expect(html).toContain('同键多解·弱候选');
    expect(html).toContain('四元组精确关联');
    expect(html).toContain('PUB 发布侧 (2)');
    expect(html).toContain('DELIVER 投递侧 (4)');
    expect(html).toContain('ID:1');
    expect(html).toContain('ID:13');
    expect(html).toContain('观测层·只读');
  });

  it('renders the cross-side correlation tab inside SessionContractEventsDrawer', () => {
    const html = renderToString(
      <SessionContractEventsDrawer
        open
        onClose={() => {}}
        session={mockSession}
        initialTab="cross_side"
      />
    );
    expect(html).toContain('tab-session-cross-side-correlations');
    expect(html).toContain('跨侧候选关联');
    expect(html).toContain('cross-side-correlation-pane');
  });

  it('calls the expected cross-side correlation API endpoint with filters', async () => {
    await eventApi.getSessionEventCrossSideCorrelations('99', {
      topic: 'MSC_PARA_EVENT',
      confidence: 'WEAK_CANDIDATE',
    });
    expect(apiRequest).toHaveBeenCalledWith(
      '/recording-sessions/99/event-cross-side-correlations?topic=MSC_PARA_EVENT&confidence=WEAK_CANDIDATE'
    );
  });
});

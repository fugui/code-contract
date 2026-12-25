import { describe, it, expect, vi, beforeEach } from 'vitest';
import { renderToString } from 'react-dom/server';
import { StaticRouter } from 'react-router-dom/server';
import { ConfirmProvider } from '@code/common';
import { RecordingStartContent } from '../pages/RecordingWorkbenchPage/RecordingStartDrawer';
import { RecordingSessionTable } from '../pages/RecordingWorkbenchPage/RecordingSessionTable';
import { EventContractsWorkbenchPage } from '../pages/EventContractsWorkbenchPage';
import { PubsubObservationPane } from '../components/PubsubObservationPane/PubsubObservationPane';
import { EventCatalogImportModal } from '../components/EventCatalogImportModal/EventCatalogImportModal';
import * as eventApi from '../api/contract_event';
import type { Agent, Process, RecordingSession } from '../types';

vi.mock('../api/client', async () => {
  const actual = await vi.importActual<typeof import('../api/client')>('../api/client');
  return {
    ...actual,
    apiRequest: vi.fn().mockResolvedValue({}),
    apiRequestWithErrorPayload: vi.fn().mockResolvedValue({}),
  };
});

import { apiRequest, apiRequestWithErrorPayload } from '../api/client';

describe('ADR-46 M46-A/B Frontend UI & API Contract Suite', () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  const sampleSession: RecordingSession = {
    id: '42',
    session_no: 'REC_20261222_001',
    name: 'ADR-46 盲录测试会话',
    scope: 'SHARED',
    owner_id: '10',
    status: 'COMPLETED',
    target_process_ids: ['101'],
    max_duration_sec: 1800,
    max_frames: 100000,
    captured_frames: 25,
    captured_event_count: 3,
    observed_event_count: 18,
    blind_observation_enabled: true,
  };

  it('renders blind observation toggle and candidate discovery controls in RecordingStartContent', () => {
    const agents: Agent[] = [
      {
        id: '1',
        name: 'agent-01',
        endpoint: '10.0.0.1:9090',
        scope: 'SHARED',
        status: 'ONLINE',
        lease_type: '',
      },
    ];
    const procs: Process[] = [
      {
        id: '101',
        agent_id: '1',
        name: 'wal',
        listen_port: 8001,
        probe_status: 'READY',
      },
    ];
    const html = renderToString(
      <StaticRouter location="/record">
        <RecordingStartContent
          allAgents={agents}
          allProcesses={procs}
          isAdmin={false}
          onClose={() => undefined}
          onSuccess={() => undefined}
        />
      </StaticRouter>
    );
    expect(html).toContain('recording-contract-events-section');
    expect(html).toContain('recording-blind-observation-section');
    expect(html).toContain('边界盲录观测');
    expect(html).toContain('发布边界 PUB');
    expect(html).toContain('投递边界 DELIVER');
    expect(html).toContain('btn-toggle-obs-candidates');
    expect(html).not.toContain('checked="" data-testid="toggle-blind-observation"');
    expect(html).not.toContain('btn-create-drafts-from-candidates');
  });

  it('renders observed_event_count badge alongside captured_event_count in RecordingSessionTable', () => {
    const html = renderToString(
      <StaticRouter location="/record">
        <RecordingSessionTable
          sessions={[sampleSession]}
          total={1}
          page={1}
          pageSize={25}
          onPageChange={() => undefined}
          onPageSizeChange={() => undefined}
          scopeFilter=""
          onScopeFilterChange={() => undefined}
          search=""
          onSearchChange={() => undefined}
          isAdmin={false}
          onPublish={async () => undefined}
          onDelete={async () => undefined}
          onInspectEvents={() => undefined}
        />
      </StaticRouter>
    );
    expect(html).toContain('3 条契约事件');
    expect(html).toContain('18 条观测记录');
  });

  it('renders PubsubObservationPane with O-1 notice and filter controls', () => {
    const html = renderToString(<PubsubObservationPane session={sampleSession} />);
    expect(html).toContain('pubsub-observation-pane');
    expect(html).toContain('obs-o1-restricted-banner');
    expect(html).toContain('ADR-46 O-1');
    expect(html).toContain('DECODE_FAILED');
    expect(html).toContain('EMPTY_RAW');
  });

  it('renders EventContractsWorkbenchPage with clean productized labels and without ADR noise', () => {
    const html = renderToString(
      <StaticRouter location="/event-contracts">
        <ConfirmProvider>
          <EventContractsWorkbenchPage
            initialArchProcesses={[{ id: '10', code: 'wal', name: 'wal' } as never]}
          />
        </ConfirmProvider>
      </StaticRouter>
    );
    expect(html).toContain('tab-event-bindings');
    expect(html).toContain('tab-event-catalog');
    expect(html).toContain('tab-event-candidates');
    expect(html).toContain('事件目录');
    expect(html).toContain('绑定规则');
    expect(html).toContain('观测候选');
    expect(html).not.toContain('ADR-46');
    expect(html).not.toContain('contract_event_catalogs');
    expect(html).not.toContain('四态解耦');
    expect(html).not.toContain('解码已启用');
  });

  it('renders EventCatalogImportModal with localized labels and safety guards', () => {
    const html = renderToString(
      <EventCatalogImportModal
        open={true}
        onClose={() => undefined}
        onImported={() => undefined}
      />
    );
    expect(html).toContain('导入事件清单');
    expect(html).toContain('btn-catalog-dry-run');
    expect(html).toContain('先校验预览');
    expect(html).toContain('btn-catalog-commit-import');
    expect(html).toContain('不会自动启用重放注入');
    expect(html).not.toContain('ADR-46');
  });

  it('constructs exact ADR-46 API paths and query parameters', async () => {
    await eventApi.listSessionPubsubObservations(42, {
      side: 'DELIVER',
      envelope_status: 'DECODE_FAILED',
      truncated: true,
      page: 2,
      page_size: 25,
    });
    expect(apiRequest).toHaveBeenCalledWith(
      '/recording-sessions/42/pubsub-observations?side=DELIVER&envelope_status=DECODE_FAILED&truncated=true&page=2&page_size=25'
    );

    await eventApi.getPubsubObservationDetail(99, 42);
    expect(apiRequest).toHaveBeenCalledWith('/pubsub-observations/99?session_id=42');

    await eventApi.listPubsubObservationCandidates({ version_id: 3, side: 'PUB' });
    expect(apiRequest).toHaveBeenCalledWith(
      '/pubsub-observations/candidates?version_id=3&side=PUB'
    );

    await eventApi.createDraftBindingsFromCandidates(
      [{ topic: 'WAC_STATUS_TOPIC_CHANGED', side: 'DELIVER', arch_process_id: 101 }],
      3
    );
    expect(apiRequest).toHaveBeenCalledWith(
      '/pubsub-observations/candidates/draft-bindings',
      expect.objectContaining({ method: 'POST' })
    );

    await eventApi.updateObservationPromotedTopics(['AllProcessInfo', 'SWP_EH_EVENT']);
    expect(apiRequest).toHaveBeenCalledWith(
      '/pubsub-observations/promoted-topics',
      expect.objectContaining({ method: 'PUT' })
    );

    await eventApi.importContractEventCatalog('{"schema_version":"1.0","events":[]}', {
      dry_run: true,
      version_id: 3,
      descriptor_fingerprint: 'fp-abc',
    });
    expect(apiRequestWithErrorPayload).toHaveBeenCalledWith(
      '/contract-event-catalog/import?dry_run=true&version_id=3&descriptor_fingerprint=fp-abc',
      expect.objectContaining({ method: 'POST' })
    );
  });
});

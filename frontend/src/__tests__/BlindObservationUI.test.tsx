import { describe, expect, it, vi } from 'vitest';
import { renderToString } from 'react-dom/server';
import { StaticRouter } from 'react-router-dom/server';
import {
  formatCandidateSourceLabel,
  formatRateCategoryLabel,
  isDefaultHighFreqTopic,
  isHighFreqCandidateTopic,
  parsePromotedTopicEntries,
  resolveCandidateSamplingStatus,
  validatePromotedTopic,
} from '../pages/RecordingWorkbenchPage/blindObservationHelpers';
import { BlindObservationCard } from '../pages/RecordingWorkbenchPage/BlindObservationCard';
import { RecordingStartContent } from '../pages/RecordingWorkbenchPage/RecordingStartDrawer';
import { EventCandidatesTab } from '../pages/EventContractsWorkbenchPage/EventCandidatesTab';
import type { Agent, Process, PubsubCandidateDTO } from '../types';

const sampleCandidates: PubsubCandidateDTO[] = [
  {
    key: 'obs:10:AllProcessInfo:DELIVER',
    source: 'OBSERVATION',
    topic: 'AllProcessInfo',
    is_dynamic: false,
    side: 'DELIVER',
    arch_process_id: 10,
    arch_process_name: 'wal',
    sample_count: 120,
    session_count: 2,
    max_orig_len: 3166,
    truncated_count: 0,
    truncated_ratio: 0,
    total_suppressed: 800,
    sampled_only_estimate: true,
    length_stat_note: '基于留样统计',
    rate_category: 'HIGH_FREQ_NOISE',
    promoted_for_next_record: false,
    decode_enabled: false,
    stateful_hint: false,
    binding_status: 'NONE',
    inject_enabled: false,
  },
  {
    key: 'obs:10:MSC_PARA_EVENT:PUB',
    source: 'BOTH',
    topic: 'MSC_PARA_EVENT',
    is_dynamic: false,
    side: 'PUB',
    arch_process_id: 10,
    arch_process_name: 'sc',
    sample_count: 6,
    session_count: 1,
    max_orig_len: 16,
    truncated_count: 0,
    truncated_ratio: 0,
    total_suppressed: 0,
    sampled_only_estimate: false,
    length_stat_note: '基于留样统计',
    rate_category: 'BOUND_CONTRACT',
    promoted_for_next_record: false,
    decode_enabled: true,
    stateful_hint: true,
    binding_status: 'ENABLED',
    inject_enabled: true,
  },
  {
    key: 'cat:99',
    source: 'STATIC_CATALOG',
    topic: '',
    is_dynamic: true,
    topic_pattern: 'DEV_%d_STATUS',
    arch_process_id: 0,
    sample_count: 0,
    session_count: 0,
    max_orig_len: 0,
    truncated_count: 0,
    truncated_ratio: 0,
    total_suppressed: 0,
    sampled_only_estimate: false,
    length_stat_note: '基于留样统计',
    rate_category: 'NORMAL_BUSINESS',
    promoted_for_next_record: false,
    decode_enabled: false,
    stateful_hint: false,
    binding_status: 'NONE',
    inject_enabled: false,
  },
];

describe('Blind Observation Helpers Suite', () => {
  it('validates promoted topics: trim, case-preserving, reject wildcards and >63B', () => {
    expect(validatePromotedTopic('  MyTopic_A  ')).toEqual({
      valid: true,
      value: 'MyTopic_A',
    });
    expect(validatePromotedTopic('   ').valid).toBe(false);
    expect(validatePromotedTopic('SWP_*').valid).toBe(false);
    expect(validatePromotedTopic('AllProcess?').valid).toBe(false);
    expect(validatePromotedTopic('A'.repeat(64)).valid).toBe(false);
    expect(validatePromotedTopic('A'.repeat(63)).valid).toBe(true);
    expect(validatePromotedTopic('BAD\0TOPIC').valid).toBe(false);
  });

  it('parses batch entries with dedup and preserves original casing', () => {
    const res = parsePromotedTopicEntries(
      ' AllProcessInfo, swp_eh_event\nALLPROCESSINFO;SWP_*;bad?;AllProcessInfo ',
      ['ExistingTopic']
    );
    expect(res.added).toEqual(['AllProcessInfo', 'swp_eh_event', 'ALLPROCESSINFO']);
    expect(res.duplicates).toEqual(['AllProcessInfo']);
    expect(res.errors).toHaveLength(2);
  });

  it('detects high-frequency topics and resolves 4 sampling statuses and 3 source labels', () => {
    expect(isDefaultHighFreqTopic('AllProcessInfo')).toBe(true);
    expect(isDefaultHighFreqTopic('GVVACGP_DEVICES_DATAS')).toBe(true);
    expect(isDefaultHighFreqTopic('WAC_STATUS_TOPIC_CHANGED')).toBe(false);
    expect(isHighFreqCandidateTopic('AllProcessInfo', sampleCandidates)).toBe(true);

    expect(
      resolveCandidateSamplingStatus(sampleCandidates[1], {
        promotedTopics: [],
        includedContractTopics: ['MSC_PARA_EVENT'],
      })
    ).toEqual({ status: 'CONTRACT_CHANNEL', label: '契约通道（不降采样）' });

    expect(
      resolveCandidateSamplingStatus(sampleCandidates[0], {
        promotedTopics: ['AllProcessInfo'],
        includedContractTopics: [],
      })
    ).toEqual({ status: 'PROMOTED', label: '本次不降采样' });

    expect(
      resolveCandidateSamplingStatus(sampleCandidates[0], {
        promotedTopics: [],
        includedContractTopics: [],
      })
    ).toEqual({ status: 'DEFAULT_DOWNSAMPLED', label: '默认降采样' });

    expect(
      resolveCandidateSamplingStatus(
        { ...sampleCandidates[0], topic: 'WAC_STATUS', rate_category: 'NORMAL_BUSINESS' },
        { promotedTopics: [], includedContractTopics: [] }
      )
    ).toEqual({ status: 'ADAPTIVE', label: '自适应采样' });

    expect(formatCandidateSourceLabel('OBSERVATION')).toBe('历史观测');
    expect(formatCandidateSourceLabel('STATIC_CATALOG')).toBe('静态目录');
    expect(formatCandidateSourceLabel('BOTH')).toBe('观测 + 目录');
    expect(formatRateCategoryLabel('HIGH_FREQ_NOISE')).toBe('高频疑似心跳');
  });
});

describe('BlindObservationCard & EventCandidatesTab UI Suite', () => {
  it('renders off-state summary without P-1/P-2 in main text', () => {
    const html = renderToString(
      <StaticRouter location="/record">
        <BlindObservationCard
          selectedProcessCount={2}
          selectedArchProcessIds={[10]}
          preview={{ targets: [], diagnostics: [], blind_observation_supported: true }}
          previewFailed={false}
          includedContractTopics={[]}
          blindObservation={false}
          onToggleBlindObservation={vi.fn()}
          promotedTopics={[]}
          productDefaultPromotedTopics={[]}
          onPromotedTopicsChange={vi.fn()}
          candidatesOpen={false}
          candidatesLoading={false}
          onlySelectedProcessCandidates={true}
          onToggleOnlySelectedProcess={vi.fn()}
          onToggleCandidatesOpen={vi.fn()}
          candidates={sampleCandidates}
        />
      </StaticRouter>
    );
    expect(html).toContain('观测层 · 不可直接注入');
    expect(html).toContain('blind-obs-status-off');
    expect(html).toContain('未开启边界盲录观测');
    expect(html).not.toContain('仅对已勾选的被录制进程挂载 P-1/P-2');
    expect(html).not.toContain('promoted-topic-chip-input');
  });

  it('renders active constraints, high-freq warning, chip input, and decoupled reference table', () => {
    const html = renderToString(
      <StaticRouter location="/record">
        <BlindObservationCard
          selectedProcessCount={3}
          selectedArchProcessIds={[10]}
          preview={{ targets: [], diagnostics: [], blind_observation_supported: true }}
          previewFailed={false}
          includedContractTopics={['MSC_PARA_EVENT']}
          blindObservation={true}
          onToggleBlindObservation={vi.fn()}
          promotedTopics={['AllProcessInfo']}
          productDefaultPromotedTopics={['AllProcessInfo']}
          onPromotedTopicsChange={vi.fn()}
          candidatesOpen={true}
          candidatesLoading={false}
          onlySelectedProcessCandidates={true}
          onToggleOnlySelectedProcess={vi.fn()}
          onToggleCandidatesOpen={vi.fn()}
          candidates={sampleCandidates}
        />
      </StaticRouter>
    );
    expect(html).toContain('blind-obs-status-on');
    expect(html).toContain('将对 3 个已勾选进程挂载发布边界 (PUB) / 投递边界 (DELIVER) 观测');
    expect(html).toContain('blind-obs-constraints');
    expect(html).toContain('独立观测表');
    expect(html).toContain('本次不降采样 Topic');
    expect(html).toContain('promoted-chip-AllProcessInfo');
    expect(html).toContain('promoted-high-freq-warning');
    expect(html).toContain('默认');
    expect(html).toContain('高频');
    expect(html).toContain('recording-obs-candidates-panel');
    expect(html).toContain('前往「事件契约 → 观测候选」');
    expect(html).toContain('仅参考（动态模板）');
    expect(html).toContain('历史观测');
    expect(html).toContain('观测 + 目录');
    expect(html).toContain('静态目录');
    expect(html).not.toContain('btn-create-drafts-from-candidates');
  });

  it('renders unsupported Agent warning banner and previewFailed warning', () => {
    const html = renderToString(
      <StaticRouter location="/record">
        <BlindObservationCard
          selectedProcessCount={1}
          selectedArchProcessIds={[10]}
          preview={{ targets: [], diagnostics: [], blind_observation_supported: false }}
          previewFailed={true}
          includedContractTopics={[]}
          blindObservation={true}
          onToggleBlindObservation={vi.fn()}
          promotedTopics={[]}
          productDefaultPromotedTopics={[]}
          onPromotedTopicsChange={vi.fn()}
          candidatesOpen={false}
          candidatesLoading={false}
          onlySelectedProcessCandidates={true}
          onToggleOnlySelectedProcess={vi.fn()}
          onToggleCandidatesOpen={vi.fn()}
          candidates={[]}
        />
      </StaticRouter>
    );
    expect(html).toContain('blind-obs-unsupported-warning');
    expect(html).toContain('自动降级为仅契约模式');
    expect(html).toContain('blind-obs-preview-failed-warning');
  });

  it('renders EventCandidatesTab with filters, 3 source labels, disabled dynamic row, and draft skipped feedback', () => {
    const html = renderToString(
      <StaticRouter location="/event-contracts?view=candidates">
        <EventCandidatesTab
          versionId={1}
          initialCandidates={sampleCandidates}
          initialPromotedTopics={['AllProcessInfo']}
          initialDraftFeedback={{
            createdCount: 1,
            skipped: [{ topic: 'MSC_PARA_EVENT', reason: '相同生效范围与 Topic 已存在绑定或草稿' }],
          }}
          onDraftsCreated={vi.fn()}
          onViewBindingsForTopic={vi.fn()}
          onGoToBindingsReview={vi.fn()}
        />
      </StaticRouter>
    );
    expect(html).toContain('event-candidates-tab');
    expect(html).toContain('btn-create-drafts-from-candidates');
    expect(html).toContain('select-cand-side');
    expect(html).toContain('select-cand-category');
    expect(html).toContain('select-cand-source');
    expect(html).toContain('select-cand-shape');
    expect(html).toContain('历史观测');
    expect(html).toContain('观测 + 目录');
    expect(html).toContain('静态目录');
    expect(html).toContain('已设不降采样');
    expect(html).toContain('cand-draft-feedback-banner');
    expect(html).toContain('cand-draft-skipped-list');
    expect(html).toContain('相同生效范围与 Topic 已存在绑定或草稿');
    expect(html).toContain('动态模板无法直接生成精确绑定草稿');
    expect(html).not.toContain('ADR-46');
    expect(html).not.toContain('contract_event_catalogs');
  });

  it('renders RecordingStartContent with separate contract and observation layers and no draft creation button', () => {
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
        arch_process_id: '10',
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
          onClose={vi.fn()}
          onSuccess={vi.fn()}
        />
      </StaticRouter>
    );
    expect(html).toContain('recording-contract-events-section');
    expect(html).toContain('契约层 · 满足门禁后可重放');
    expect(html).toContain('recording-blind-observation-section');
    expect(html).toContain('观测层 · 不可直接注入');
    expect(html).not.toContain('btn-create-drafts-from-candidates');
    expect(html).not.toContain('仅对已勾选的被录制进程挂载 P-1/P-2');
    expect(html).not.toContain('本次全量采集 Topic');
  });
});

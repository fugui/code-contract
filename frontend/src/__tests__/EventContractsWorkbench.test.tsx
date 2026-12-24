import { describe, expect, it } from 'vitest';
import { renderToString } from 'react-dom/server';
import { StaticRouter } from 'react-router-dom/server';
import { ConfirmProvider } from '@code/common';
import { EventContractsWorkbenchPage } from '../pages/EventContractsWorkbenchPage';
import { EventCatalogDetailDrawer } from '../pages/EventContractsWorkbenchPage/EventCatalogDetailDrawer';
import { EventBindingFormModal } from '../pages/EventContractsWorkbenchPage/EventBindingFormModal';
import {
  buildCStructByteSegments,
  deriveBindingPresetFromCatalog,
  hasBindingDefinitionDrift,
} from '../pages/EventContractsWorkbenchPage/eventContractHelpers';
import type { ContractEventBinding, ContractEventCatalog, EventCatalogSummaryDTO } from '../types';

const sampleCatalogs: ContractEventCatalog[] = [
  {
    id: 1,
    product_id: 100,
    version_id: 1,
    topic: 'MSC_PARA_EVENT',
    is_dynamic: false,
    payload_format: 'C_STRUCT',
    payload_type: 'SCActionResultAvailableMsg',
    struct_size: 16,
    struct_layout: [
      { name: 'errorCode', type: 'uint64_le', offset: 0 },
      { name: 'actionId', type: 'int32_le', offset: 8, is_correlation: true },
      { name: 'isCancelled', type: 'int32_le', offset: 12 },
    ],
    decode_enabled: true,
    stateful_hint: true,
    correlation_field_hint: 'actionId',
    publishers_hint: ['sc'],
    subscribers_hint: ['wal'],
    description: '测量端异步动作结果就绪事件',
    source_refs: ['sc/SyncControlA.h:42'],
    catalog_sha256: 'new-sha-1234567890',
    binding_count: 1,
    binding_status: 'ENABLED',
    inject_enabled: true,
    has_definition_drift: true,
  },
  {
    id: 2,
    product_id: 100,
    version_id: 1,
    topic: 'WAC_STATUS_CHANGED',
    is_dynamic: false,
    payload_format: 'PROTOBUF',
    payload_type: 'wa.wal.WACStatusChangedMsg',
    proto_file: 'wa/wal/WALServiceMsg.proto',
    decode_enabled: true,
    stateful_hint: false,
    publishers_hint: ['wal'],
    subscribers_hint: ['ui', 'monitor', 'logger'],
    description: 'WAC 状态变更通知',
    catalog_sha256: 'wac-sha-0001',
    binding_count: 0,
    binding_status: '',
  },
];

const sampleSummary: EventCatalogSummaryDTO = {
  total: 2,
  protobuf: 1,
  c_struct: 1,
  raw_bytes: 0,
  dynamic: 0,
  stateful: 1,
  bound: 1,
  draft_bound: 0,
};

const sampleBindings: ContractEventBinding[] = [
  {
    id: 11,
    version_id: 1,
    topic: 'MSC_PARA_EVENT',
    payload_schema: 'SCActionResultAvailableMsg',
    correlation_field: 'actionId',
    correlation_offset: 8,
    publisher_process_id: 10,
    subscriber_process_id: 20,
    entry_operation: 'WALGetResultPeriodicScanA',
    status: 'ENABLED',
    stateful: true,
    enabled: true,
    inject_enabled: true,
    locked_catalog_sha256: 'old-sha-9999999999',
  },
  {
    id: 12,
    version_id: 1,
    topic: 'WAC_STATUS_CHANGED',
    payload_schema: 'wa.wal.WACStatusChangedMsg',
    correlation_field: '',
    correlation_offset: null,
    status: 'DRAFT',
    stateful: false,
    enabled: false,
    inject_enabled: false,
  },
];

describe('EventContractsWorkbench UI & Helpers Suite', () => {
  it('renders rich catalog columns without decode switch column or ADR noise', () => {
    const html = renderToString(
      <StaticRouter location="/event-contracts?view=catalog">
        <ConfirmProvider>
          <EventContractsWorkbenchPage
            initialView="catalog"
            initialCatalogs={sampleCatalogs}
            initialSummary={sampleSummary}
            initialBindings={sampleBindings}
            initialArchProcesses={[
              { id: '10', code: 'sc', name: '测量控制' } as never,
              { id: '20', code: 'wal', name: '波形分析' } as never,
            ]}
          />
        </ConfirmProvider>
      </StaticRouter>
    );
    expect(html).toContain('发布方 → 订阅方');
    expect(html).toContain('绑定状态');
    expect(html).toContain('已生效 · 允许注入');
    expect(html).toContain('定义已更新');
    expect(html).toContain('有状态 · actionId');
    expect(html).toContain('+1');
    expect(html).toContain('待审核 1');
    expect(html).not.toContain('解码开关');
    expect(html).not.toContain('目录指纹');
    expect(html).not.toContain('ADR-46');
  });

  it('renders C_STRUCT layout, source_refs and related bindings in EventCatalogDetailDrawer', () => {
    const html = renderToString(
      <StaticRouter location="/event-contracts">
        <EventCatalogDetailDrawer
          open={true}
          catalog={sampleCatalogs[0]}
          allCatalogs={sampleCatalogs}
          bindings={sampleBindings}
          archProcesses={[
            { id: '10', code: 'sc', name: '测量控制' } as never,
            { id: '20', code: 'wal', name: '波形分析' } as never,
          ]}
          onClose={() => undefined}
          onSaveDescription={async () => undefined}
          onToggleDecode={async () => undefined}
          onDelete={() => undefined}
          onCreateBinding={() => undefined}
          onEditBinding={() => undefined}
        />
      </StaticRouter>
    );
    expect(html).toContain('event-catalog-detail-drawer');
    expect(html).toContain('16 字节');
    expect(html).toContain('errorCode');
    expect(html).toContain('actionId');
    expect(html).toContain('关联键');
    expect(html).toContain('sc/SyncControlA.h:42');
    expect(html).toContain('测量控制 → 波形分析');
    expect(html).toContain('定义已更新，待复核');
    expect(html).toContain('暂停结构化解码（回退原始字节）');
  });

  it('renders catalog selector and collapsed advanced section in EventBindingFormModal', () => {
    const html = renderToString(
      <StaticRouter location="/event-contracts?view=bindings">
        <ConfirmProvider>
          <EventBindingFormModal
            open={true}
            editing={null}
            catalogOptions={sampleCatalogs}
            archProcesses={[{ id: '10', code: 'sc', name: '测量控制' } as never]}
            onClose={() => undefined}
            onSaved={async () => undefined}
          />
        </ConfirmProvider>
      </StaticRouter>
    );
    expect(html).toContain('binding-catalog-select');
    expect(html).toContain('MSC_PARA_EVENT (SCActionResultAvailableMsg)');
    expect(html).toContain('binding-advanced-details');
    expect(html).not.toContain('open="" data-testid="binding-advanced-details"');
    expect(html).toContain('入口方法（可选，无消费证据时兜底）');
  });

  it('derives binding presets, C_STRUCT byte segments, and drift status accurately', () => {
    const preset = deriveBindingPresetFromCatalog(sampleCatalogs[0]);
    expect(preset.catalog_id).toBe(1);
    expect(preset.topic).toBe('MSC_PARA_EVENT');
    expect(preset.payload_schema).toBe('SCActionResultAvailableMsg');
    expect(preset.stateful).toBe(true);
    expect(preset.correlation_field).toBe('actionId');
    expect(preset.correlation_offset).toBe(8);
    expect(preset.inject_enabled).toBe(false);

    const segments = buildCStructByteSegments(sampleCatalogs[0].struct_size, sampleCatalogs[0].struct_layout);
    expect(segments.map((s) => `${s.name}:${s.start}-${s.end}`)).toEqual([
      'errorCode:0-7',
      'actionId:8-11',
      'isCancelled:12-15',
    ]);
    expect(segments[1].isCorrelation).toBe(true);

    expect(hasBindingDefinitionDrift(sampleBindings[0], sampleCatalogs)).toBe(true);
    expect(hasBindingDefinitionDrift(sampleBindings[1], sampleCatalogs)).toBe(false);
  });
});

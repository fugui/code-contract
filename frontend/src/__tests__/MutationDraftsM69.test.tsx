import { describe, it, expect } from 'vitest';
import { renderToString } from 'react-dom/server';
import {
  SuiteDraftsBatchToolbar,
  SuiteItemTreeCard,
  filterSuiteItemsByStatus,
} from '../pages/GoldenSuitesWorkbenchPage/GoldenSuiteDetailDrawer';
import type { GoldenSuiteItemSummary } from '../types';

const sampleItems: GoldenSuiteItemSummary[] = [
  {
    id: 1,
    suite_id: 10,
    order_no: 1,
    name: 'seed-recorded',
    origin_type: 'RECORDED',
    item_status: 'ACTIVE',
    verification_mode: 'BASELINE_DIFF',
    service_name: 'dophi.trade.TradeService',
    operation: 'PlaceOrder',
    baseline_status: '0',
    rsp_seg_count: 1,
    raw_req_len: 120,
    raw_rsp_len: 88,
    scoped_mock_count: 0,
  },
  {
    id: 2,
    suite_id: 10,
    order_no: 2,
    name: 'draft-zero-qty',
    origin_type: 'MUTATED',
    item_status: 'DRAFT',
    parent_item_id: 1,
    verification_mode: 'BASELINE_DIFF',
    service_name: 'dophi.trade.TradeService',
    operation: 'PlaceOrder',
    baseline_status: '0',
    rsp_seg_count: 1,
    raw_req_len: 118,
    raw_rsp_len: 0,
    scoped_mock_count: 0,
  },
  {
    id: 3,
    suite_id: 10,
    order_no: 3,
    name: 'disabled-legacy',
    origin_type: 'MUTATED',
    item_status: 'DISABLED',
    parent_item_id: 1,
    verification_mode: 'BASELINE_DIFF',
    service_name: 'dophi.trade.TradeService',
    operation: 'PlaceOrder',
    baseline_status: '0',
    rsp_seg_count: 1,
    raw_req_len: 118,
    raw_rsp_len: 80,
    scoped_mock_count: 0,
  },
];

describe('Mutation Drafts M69: Isolation, Draft Box & Batch Actions', () => {
  it('filters suite items accurately by ACTIVE / DRAFT / DISABLED status', () => {
    const active = filterSuiteItemsByStatus(sampleItems, 'ACTIVE');
    const drafts = filterSuiteItemsByStatus(sampleItems, 'DRAFT');
    const disabled = filterSuiteItemsByStatus(sampleItems, 'DISABLED');

    expect(active.map((i) => i.id)).toEqual([1]);
    expect(drafts.map((i) => i.id)).toEqual([2]);
    expect(disabled.map((i) => i.id)).toEqual([3]);
  });

  it('renders SuiteItemTreeCard with 批量生成边界草稿 button and selectable checkbox for drafts', () => {
    const seedHtml = renderToString(
      <SuiteItemTreeCard
        item={sampleItems[0]}
        depth={0}
        isEditingMask={false}
        onToggleMask={() => {}}
        onDelete={() => {}}
        onCloneMutate={() => {}}
        onEditMutation={() => {}}
        onGenerateDrafts={() => {}}
      />
    );
    expect(seedHtml).toContain('批量生成边界草稿');

    const draftHtml = renderToString(
      <SuiteItemTreeCard
        item={sampleItems[1]}
        depth={1}
        isEditingMask={false}
        selectable={true}
        selected={true}
        onToggleSelect={() => {}}
        onToggleMask={() => {}}
        onDelete={() => {}}
        onCloneMutate={() => {}}
        onEditMutation={() => {}}
      />
    );
    expect(draftHtml).toContain('草稿');
    expect(draftHtml).toContain('type="checkbox"');
    expect(draftHtml).toContain('checked=""');
  });

  it('renders SuiteDraftsBatchToolbar with batch execute, promote, and disable actions', () => {
    const html = renderToString(
      <SuiteDraftsBatchToolbar
        canManage={true}
        selectedCount={2}
        totalDraftCount={4}
        lastDraftTaskId={909}
        running={false}
        updating={false}
        onSelectAll={() => {}}
        onClearSelection={() => {}}
        onExecuteSelected={() => {}}
        onPromoteSelected={() => {}}
        onDisableSelected={() => {}}
      />
    );

    expect(html).toContain('已选 2 / 4 条草稿');
    expect(html).toContain('批量试跑草稿');
    expect(html).toContain('批量转正为生效');
    expect(html).toContain('批量停用');
    expect(html).toContain('#909');
    const noop = () => undefined;
    const member = renderToString(<SuiteDraftsBatchToolbar selectedCount={1} totalDraftCount={1}
      canManage={false} lastDraftTaskId={null} running={false} updating={false}
      onSelectAll={noop} onClearSelection={noop} onExecuteSelected={noop} onPromoteSelected={noop} onDisableSelected={noop} />);
    expect(member).toContain('试跑草稿');
    expect(member).not.toContain('批量转正');
    expect(member).not.toContain('批量停用');
  });
});

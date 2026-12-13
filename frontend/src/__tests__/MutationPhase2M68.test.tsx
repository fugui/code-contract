import { describe, it, expect } from 'vitest';
import { renderToString } from 'react-dom/server';
import { StaticRouter } from 'react-router-dom/server';
import { ToastProvider } from '@code/common';
import {
  AssertionRuleBuilder,
  CaseMutationWorkbenchContent,
  ScopedMockEditorTab,
  canSaveMutationCase,
} from '../components/CaseMutationWorkbench';
import { ReplayAssertionAndWarningsSection } from '../pages/ReplayWorkbenchPage/ReplayReportDrawer/ReplayReportDrawer';
import type {
  DecodedScopedMockDTO,
  MutationContextResponse,
  OperationSchemaTreeDTO,
  ReplayItem,
} from '../types';

const rspTree: OperationSchemaTreeDTO = {
  operationId: '20',
  serviceName: 'dophi.trade.TradeService',
  operation: 'PlaceOrder',
  protoFile: 'trade.proto',
  diffIgnorePaths: [],
  inheritedIgnorePaths: [],
  reqMessage: {
    fullName: 'dophi.trade.TradeReq',
    fields: [
      {
        name: 'trade_id',
        tagNumber: 1,
        kind: 'STRING',
        cardinality: 'OPTIONAL',
        isMap: false,
        fieldPath: 'trade_id',
        isIgnoredInDiff: false,
      },
    ],
  },
  rspMessage: {
    fullName: 'dophi.trade.TradeRsp',
    fields: [
      {
        name: 'err_msg',
        tagNumber: 1,
        kind: 'STRING',
        cardinality: 'OPTIONAL',
        isMap: false,
        fieldPath: 'err_msg',
        isIgnoredInDiff: false,
      },
    ],
  },
};

describe('Mutation Phase 2 M68: ASSERTION_ONLY, ScopedMockEditorTab & ReplayReportDrawer', () => {
  it('allows saving ASSERTION_ONLY without prior trial when rules >= 1 and forbids empty rules', () => {
    expect(
      canSaveMutationCase({
        eligible: true,
        verificationMode: 'ASSERTION_ONLY',
        itemStatus: 'ACTIVE',
        currentFingerprint: 'dirty',
        trialFingerprint: '',
        caseName: 'err-case',
        assertionRuleCount: 0,
      })
    ).toBe(false);

    expect(
      canSaveMutationCase({
        eligible: true,
        verificationMode: 'ASSERTION_ONLY',
        itemStatus: 'ACTIVE',
        currentFingerprint: 'dirty',
        trialFingerprint: '',
        caseName: 'err-case',
        assertionRuleCount: 1,
      })
    ).toBe(true);
  });

  it('renders AssertionRuleBuilder with Rule #0 immutable guard and custom rules', () => {
    const html = renderToString(
      <AssertionRuleBuilder
        rspFields={rspTree.rspMessage!.fields}
        rules={[
          { target: 'STATUS_CODE', operator: 'EQ', expected: 4001 },
          { target: 'RSP_FIELD', path: 'err_msg', operator: 'CONTAINS', expected: 'insufficient' },
        ]}
        onChange={() => {}}
      />
    );

    expect(html).toContain('Rule #0');
    expect(html).toContain('STATUS_CODE');
    expect(html).toContain('RSP_FIELD');
    expect(html).toContain('insufficient');
  });

  it('renders ScopedMockEditorTab with decoded mocks, strict_mock_match toggle, and synthesize action', () => {
    const mocks: DecodedScopedMockDTO[] = [
      {
        index: 0,
        dst_tag: 'stock_srv',
        service_name: 'dophi.stock.StockService',
        operation: 'Deduct',
        status_code: 503,
        req_payload_json: { sku: 'SKU-1' },
        rsp_payload_json: { ok: false },
      },
    ];
    const html = renderToString(
      <ScopedMockEditorTab
        decodedMocks={mocks}
        strictMockMatch={true}
        mockSchemas={{}}
        onToggleStrictMockMatch={() => {}}
        onLoadMockSchema={() => {}}
        onUpdateMock={() => {}}
        onRemoveMock={() => {}}
        onAddSynthesizedMock={() => {}}
      />
    );

    expect(html).toContain('strict_mock_match');
    expect(html).toContain('dophi.stock.StockService::Deduct');
    expect(html).toContain('503');
    expect(html).toContain('合成新离线 Mock');
  });

  it('renders 3-color Mock alerts and 1-click MISS offline Mock synthesis CTA in CaseMutationWorkbenchContent', () => {
    const context: MutationContextResponse = {
      seed_meta: {
        source_type: 'RECORD',
        source_id: 901,
        arch_process_id: 7,
        service_name: 'dophi.trade.TradeService',
        operation: 'PlaceOrder',
      },
      req_payload_json: { trade_id: 'TR-1' },
      scoped_mocks: [],
      decoded_scoped_mocks: [],
      schema_tree: rspTree,
      seed_has_unknown_fields: false,
      eligible: true,
    };

    const trialItemWithMixedMockTrace: ReplayItem = {
      id: '889',
      task_id: '78',
      sno: '200',
      service_name: 'dophi.trade.TradeService',
      operation: 'PlaceOrder',
      result_status: 'MOCK_MISS',
      latency_us: 300,
      header_diff_passed: true,
      mock_trace: [
        {
          sno: '1',
          service_name: 'dophi.stock.StockService',
          operation: 'Deduct',
          tier: 'SCOPED_HIT',
          hit_kind: 'EXACT_HASH',
          is_miss: false,
        },
        {
          sno: '2',
          service_name: 'dophi.coupon.CouponService',
          operation: 'Lock',
          tier: 'SCOPED_SEQ_HIT',
          hit_kind: 'ORDER_FALLBACK',
          is_miss: false,
        },
        {
          sno: '3',
          service_name: 'dophi.risk.RiskService',
          operation: 'Check',
          tier: 'MOCK_MISS',
          hit_kind: 'MISS',
          is_miss: true,
        },
      ],
    };

    const html = renderToString(
      <StaticRouter location="/">
        <ToastProvider>
          <CaseMutationWorkbenchContent
            mode="create_from_record"
            context={context}
            reqPayload={context.req_payload_json}
            rawJsonText="{}"
            editMode="form"
            activeLeftTab="req"
            fieldErrors={{}}
            preview={null}
            previewLoading={false}
            candidateProcesses={[]}
            allAgents={[]}
            selectedProcessId=""
            csgStrategy="PASSTHROUGH"
            csgAddr=""
            trialLoading={false}
            trialTask={{
              id: '78',
              task_no: 'RPL-78',
              name: 'dbg-78',
              agent_id: '1',
              lifecycle_state: 'COMPLETED',
              result_status: 'MOCK_MISS',
              total_requests: 1,
              passed_requests: 0,
              failed_requests: 1,
              mock_miss_requests: 1,
              timeout_requests: 0,
              error_requests: 0,
            }}
            trialItem={trialItemWithMixedMockTrace}
            trialFingerprint=""
            currentFingerprint="fp-1"
            suites={[]}
            targetSuiteId=""
            createNewSuite={false}
            newSuiteCode=""
            newSuiteName=""
            caseName="case-miss"
            itemStatus="ACTIVE"
            verificationMode="ASSERTION_ONLY"
            assertionRules={[{ target: 'STATUS_CODE', operator: 'EQ', expected: 0 }]}
            decodedMocks={[]}
            strictMockMatch={false}
            mockSchemas={{}}
            saving={false}
            onSwitchEditMode={() => {}}
            onSwitchLeftTab={() => {}}
            onChangeReqPayload={() => {}}
            onChangeRawJsonText={() => {}}
            onRunPreview={() => {}}
            onChangeProcessId={() => {}}
            onChangeCsgStrategy={() => {}}
            onChangeCsgAddr={() => {}}
            onRunTrial={() => {}}
            onChangeTargetSuiteId={() => {}}
            onToggleCreateNewSuite={() => {}}
            onChangeNewSuiteCode={() => {}}
            onChangeNewSuiteName={() => {}}
            onChangeCaseName={() => {}}
            onChangeItemStatus={() => {}}
            onChangeVerificationMode={() => {}}
            onChangeAssertionRules={() => {}}
            onToggleStrictMockMatch={() => {}}
            onLoadMockSchema={() => {}}
            onUpdateMock={() => {}}
            onRemoveMock={() => {}}
            onAddSynthesizedMock={() => {}}
            onQuickSynthesizeMiss={() => {}}
            onSaveCase={() => {}}
          />
        </ToastProvider>
      </StaticRouter>
    );

    expect(html).toContain('为该 MISS 接口合成离线 Mock');
    expect(html).toContain('前往录制工作台补充真实下游录包');
    expect(html).toContain('SCOPED_SEQ_HIT');
    expect(html).toContain('Rule #0');
  });

  it('renders ReplayAssertionAndWarningsSection inside ReplayReportDrawer', () => {
    const item: ReplayItem = {
      id: '900',
      task_id: '90',
      sno: '300',
      service_name: 'dophi.trade.TradeService',
      operation: 'PlaceOrder',
      result_status: 'FAILED',
      latency_us: 120,
      header_diff_passed: true,
      verification_mode: 'ASSERTION_ONLY',
      assertion_results: [
        {
          rule_index: 0,
          target: 'SCHEMA',
          operator: 'SCHEMA_VALID',
          passed: true,
          reason: 'Rule #0 通过',
        },
        {
          rule_index: 1,
          target: 'STATUS_CODE',
          operator: 'EQ',
          expected: 0,
          actual: '500',
          passed: false,
          reason: '实际值 500 未满足 EQ 0',
        },
      ],
      mock_match_warnings: [
        {
          code: 'SCOPED_SEQ_FALLBACK_ON_MUTATED',
          service_name: 'dophi.stock.StockService',
          operation: 'Deduct',
          tier: 'SCOPED_SEQ_HIT',
          hit_kind: 'ORDER_FALLBACK',
          message: '触发局部顺序兜底命中',
        },
      ],
    };

    const html = renderToString(<ReplayAssertionAndWarningsSection item={item} />);
    expect(html).toContain('ASSERTION_ONLY');
    expect(html).toContain('Rule #0');
    expect(html).toContain('实际值 500 未满足 EQ 0');
    expect(html).toContain('SCOPED_SEQ_FALLBACK_ON_MUTATED');
  });
});

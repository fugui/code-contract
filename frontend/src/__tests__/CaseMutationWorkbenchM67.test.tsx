import { describe, it, expect } from 'vitest';
import { renderToString } from 'react-dom/server';
import { StaticRouter } from 'react-router-dom/server';
import { ToastProvider } from '@code/common';
import {
  CaseMutationWorkbenchContent,
  ProtoFormFieldEditor,
  canSaveMutationCase,
  validateInt64DecimalString,
  utf8ToBase64,
  base64ToUtf8,
} from '../components/CaseMutationWorkbench';
import { organizeSuiteItemTree, SuiteItemTreeCard } from '../pages/GoldenSuitesWorkbenchPage/GoldenSuiteDetailDrawer';
import type { GoldenSuiteItemSummary, MutationContextResponse, OperationSchemaTreeDTO } from '../types';

const sampleSchemaTree: OperationSchemaTreeDTO = {
  operationId: '10',
  serviceName: 'dophi.trade.TradeService',
  operation: 'PlaceOrder',
  protoFile: 'trade.proto',
  diffIgnorePaths: [],
  inheritedIgnorePaths: [],
  reqMessage: {
    fullName: 'dophi.trade.TradeReq',
    fields: [
      {
        name: 'user_id',
        tagNumber: 1,
        kind: 'UINT64',
        cardinality: 'OPTIONAL',
        isMap: false,
        fieldPath: 'user_id',
        isIgnoredInDiff: false,
      },
      {
        name: 'quantity',
        tagNumber: 2,
        kind: 'UINT32',
        cardinality: 'OPTIONAL',
        isMap: false,
        fieldPath: 'quantity',
        isIgnoredInDiff: false,
      },
      {
        name: 'currency',
        tagNumber: 3,
        kind: 'ENUM',
        cardinality: 'OPTIONAL',
        isMap: false,
        fieldPath: 'currency',
        isIgnoredInDiff: false,
        enumValues: [
          { name: 'CURRENCY_UNSPECIFIED', number: 0 },
          { name: 'CURRENCY_CNY', number: 1 },
          { name: 'CURRENCY_USD', number: 2 },
        ],
      },
      {
        name: 'payload_raw',
        tagNumber: 4,
        kind: 'BYTES',
        cardinality: 'OPTIONAL',
        isMap: false,
        fieldPath: 'payload_raw',
        isIgnoredInDiff: false,
      },
    ],
  },
};

describe('CaseMutationWorkbench M67 MVP', () => {
  it('validates 64-bit integer precision via BigInt and Base64/UTF-8 bytes roundtrip', () => {
    expect(validateInt64DecimalString('9007199254740993', false)).toBeNull();
    expect(validateInt64DecimalString('18446744073709551615', false)).toBeNull();
    expect(validateInt64DecimalString('18446744073709551616', false)).not.toBeNull();
    expect(validateInt64DecimalString('-1', false)).not.toBeNull();
    expect(validateInt64DecimalString('-9223372036854775808', true)).toBeNull();

    const encoded = utf8ToBase64('hello-合同');
    expect(base64ToUtf8(encoded)).toBe('hello-合同');
  });

  it('enforces D3 fingerprint consistency gate on save', () => {
    // BASELINE_DIFF + ACTIVE cannot save without PASS trial
    expect(
      canSaveMutationCase({
        eligible: true,
        verificationMode: 'BASELINE_DIFF',
        itemStatus: 'ACTIVE',
        currentFingerprint: 'fp-a',
        trialFingerprint: 'fp-a',
        trialStatus: undefined,
        adoptedReplayItemId: undefined,
        caseName: 'case-1',
      })
    ).toBe(false);

    // Fingerprint mismatch after parameter edit blocks save
    expect(
      canSaveMutationCase({
        eligible: true,
        verificationMode: 'BASELINE_DIFF',
        itemStatus: 'ACTIVE',
        currentFingerprint: 'fp-b',
        trialFingerprint: 'fp-a',
        trialStatus: 'PASS',
        adoptedReplayItemId: 888,
        caseName: 'case-1',
      })
    ).toBe(false);

    // Matching PASS trial allows save
    expect(
      canSaveMutationCase({
        eligible: true,
        verificationMode: 'BASELINE_DIFF',
        itemStatus: 'ACTIVE',
        currentFingerprint: 'fp-a',
        trialFingerprint: 'fp-a',
        trialStatus: 'PASS',
        adoptedReplayItemId: 888,
        caseName: 'case-1',
      })
    ).toBe(true);
  });

  it('renders ProtoFormFieldEditor with 64-bit string integer, enum labels, bytes toggle, and inline field error', () => {
    const html = renderToString(
      <ProtoFormFieldEditor
        fields={sampleSchemaTree.reqMessage!.fields}
        value={{
          user_id: '9007199254740993',
          quantity: 1,
          currency: 'CURRENCY_CNY',
          payload_raw: 'aGVsbG8=',
        }}
        fieldErrors={{ quantity: 'OUT_OF_RANGE: 无符号整数不能为负' }}
        onChange={() => {}}
      />
    );

    expect(html).toContain('9007199254740993');
    expect(html).toContain('CURRENCY_CNY (1)');
    expect(html).toContain('CURRENCY_USD (2)');
    expect(html).toContain('proto-bytes-mode-payload_raw');
    expect(html).toContain('OUT_OF_RANGE');
  });

  it('renders CaseMutationWorkbenchContent two-column split, unknown field banner, and disabled save before trial', () => {
    const context: MutationContextResponse = {
      seed_meta: {
        source_type: 'RECORD',
        source_id: 901,
        arch_process_id: 7,
        service_name: 'dophi.trade.TradeService',
        operation: 'PlaceOrder',
      },
      req_payload_json: {
        user_id: '9007199254740993',
        quantity: 1,
        currency: 'CURRENCY_CNY',
      },
      baseline_status: 0,
      scoped_mocks: [],
      schema_tree: sampleSchemaTree,
      seed_has_unknown_fields: true,
      schema_drifted_paths: ['legacy_field'],
      eligible: true,
    };

    const html = renderToString(
      <StaticRouter location="/">
        <ToastProvider>
          <CaseMutationWorkbenchContent
              mode="create_from_record"
              context={context}
              reqPayload={{ ...context.req_payload_json, quantity: 99 }}
              rawJsonText={JSON.stringify(context.req_payload_json, null, 2)}
              editMode="form"
              fieldErrors={{}}
              preview={null}
              previewLoading={false}
              candidateProcesses={[]}
              allAgents={[]}
              selectedProcessId=""
              csgStrategy="PASSTHROUGH"
              csgAddr=""
              trialLoading={false}
              trialTask={null}
              trialItem={null}
              trialFingerprint=""
              currentFingerprint="fp-mut-99"
              suites={[]}
              targetSuiteId=""
              createNewSuite={false}
              newSuiteCode=""
              newSuiteName=""
              caseName="PlaceOrder#quantity-99"
              itemStatus="ACTIVE"
              saving={false}
              onSwitchEditMode={() => {}}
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
              onSaveCase={() => {}}
            />
        </ToastProvider>
      </StaticRouter>
    );

    expect(html).toContain('种子报文包含当前 .pb 未定义字段，重新编码将丢弃未知字段');
    expect(html).toContain('契约字段已变更，建议重新编辑验证');
    expect(html).toContain('btn-run-mutate-debug');
    expect(html).toContain('btn-save-mutated-case');
  });

  it('organizes parent-child golden suite tree and protects RECORDED from edit mutation', () => {
    const parentRecorded: GoldenSuiteItemSummary = {
      id: 10,
      suite_id: 55,
      order_no: 1,
      name: 'PlaceOrder#1',
      origin_type: 'RECORDED',
      item_status: 'ACTIVE',
      verification_mode: 'BASELINE_DIFF',
      service_name: 'dophi.trade.TradeService',
      operation: 'PlaceOrder',
      baseline_status: '0',
      rsp_seg_count: 1,
      raw_req_len: 190,
      raw_rsp_len: 170,
      scoped_mock_count: 0,
    };
    const childMutated: GoldenSuiteItemSummary = {
      id: 11,
      suite_id: 55,
      order_no: 2,
      name: 'PlaceOrder#1-mutated',
      origin_type: 'MUTATED',
      item_status: 'DRAFT',
      parent_item_id: 10,
      verification_mode: 'BASELINE_DIFF',
      mutation_patch_json: [
        { target_scope: 'REQ', field_path: 'quantity', action: 'SET', old_value: 1, new_value: 99 },
      ],
      service_name: 'dophi.trade.TradeService',
      operation: 'PlaceOrder',
      baseline_status: '0',
      rsp_seg_count: 1,
      raw_req_len: 194,
      raw_rsp_len: 170,
      scoped_mock_count: 0,
    };

    const organized = organizeSuiteItemTree([childMutated, parentRecorded]);
    expect(organized.map((n) => [n.item.id, n.depth])).toEqual([
      [10, 0],
      [11, 1],
    ]);

    const parentHtml = renderToString(
      <SuiteItemTreeCard
        item={parentRecorded}
        depth={0}
        isEditingMask={false}
        onToggleMask={() => {}}
        onDelete={() => {}}
        onCloneMutate={() => {}}
        onEditMutation={() => {}}
      />
    );
    expect(parentHtml).toContain('btn-clone-mutate-10');
    expect(parentHtml).not.toContain('btn-edit-mutation-10');
    expect(parentHtml).toContain('原生录制');

    const childHtml = renderToString(
      <SuiteItemTreeCard
        item={{
          ...childMutated,
          event_injection_plans: [
            {
              topic: 'MSC_PARA_EVENT',
              precondition_item_id: 10,
              target_record_id: 11,
              reference_type: 'SUITE_ITEM',
              correlation_offset: 8,
              idempotency_key: 'plan-10-11',
            },
          ],
        }}
        suiteItemOrderMap={new Map([['10', 1], ['11', 2]])}
        depth={1}
        isEditingMask={false}
        onToggleMask={() => {}}
        onDelete={() => {}}
        onCloneMutate={() => {}}
        onEditMutation={() => {}}
      />
    );
    expect(childHtml).toContain('btn-clone-mutate-11');
    expect(childHtml).toContain('btn-edit-mutation-11');
    expect(childHtml).toContain('变异派生');
    expect(childHtml).toContain('草稿');
    expect(childHtml).toContain('quantity');
    expect(childHtml).toContain('用例 #1 (ID:10) → 用例 #2 (ID:11)');
  });
});

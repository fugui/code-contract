import React, { useCallback, useEffect, useMemo, useState } from 'react';
import {
  AlertTriangle,
  CheckCircle2,
  Code2,
  FlaskConical,
  Layers,
  Play,
  Save,
  Sparkles,
} from 'lucide-react';
import { Drawer, useConfirm } from '@code/common';
import * as agentApi from '../../api/agent';
import * as goldenSuiteApi from '../../api/golden_suite';
import * as mutationApi from '../../api/mutation';
import * as replayApi from '../../api/replay';
import { ApiRequestError } from '../../api/client';
import { useToast } from '../../utils/toast';
import { ModuleLink } from '../ModuleLink';
import type {
  Agent,
  AssertionRule,
  CSGReplayStrategy,
  DecodedScopedMockDTO,
  FieldValidationError,
  GoldenItemStatus,
  GoldenSuite,
  MutateGoldenSuiteResponse,
  MutationContextResponse,
  MutationPreviewResponse,
  MutationSeedSourceType,
  OperationSchemaTreeDTO,
  Process,
  ReplayItem,
  ReplayTask,
  StructuredMockMutation,
  VerificationMode,
} from '../../types';
import { AssertionRuleBuilder } from './AssertionRuleBuilder';
import { ProtoFormFieldEditor } from './ProtoFormFieldEditor';
import { ScopedMockEditorTab } from './ScopedMockEditorTab';
import './CaseMutationWorkbench.css';

export interface CanSaveMutationCaseInput {
  eligible: boolean;
  verificationMode: VerificationMode;
  itemStatus: GoldenItemStatus;
  currentFingerprint: string;
  trialFingerprint: string;
  trialStatus?: string;
  adoptedReplayItemId?: string | number;
  caseName: string;
  assertionRuleCount?: number;
}

export function canSaveMutationCase(input: CanSaveMutationCaseInput): boolean {
  if (!input.eligible || !input.caseName.trim()) {
    return false;
  }
  if (input.verificationMode === 'ASSERTION_ONLY') {
    return (input.assertionRuleCount ?? 0) >= 1;
  }
  if (input.verificationMode === 'BASELINE_DIFF' && input.itemStatus === 'ACTIVE') {
    if (input.trialStatus !== 'PASS' || !input.adoptedReplayItemId) {
      return false;
    }
    if (!input.currentFingerprint || input.currentFingerprint !== input.trialFingerprint) {
      return false;
    }
  }
  return true;
}

function extractFieldErrorsFromApiError(err: unknown): Record<string, string> {
  if (!(err instanceof ApiRequestError) || !err.data || typeof err.data !== 'object') {
    return {};
  }
  const payload = err.data as { field_errors?: FieldValidationError[] };
  if (!Array.isArray(payload.field_errors)) {
    return {};
  }
  const map: Record<string, string> = {};
  for (const fe of payload.field_errors) {
    if (fe.field_path) {
      map[fe.field_path] = `${fe.code}: ${fe.message}`;
    }
  }
  return map;
}

export interface CaseMutationWorkbenchContentProps {
  canManage?: boolean;
  mode: 'create_from_record' | 'clone_suite_item' | 'edit_mutated_item';
  context: MutationContextResponse;
  reqPayload: Record<string, unknown>;
  rawJsonText: string;
  editMode: 'form' | 'json';
  activeLeftTab?: 'req' | 'mock';
  fieldErrors: Record<string, string>;
  preview: MutationPreviewResponse | null;
  previewLoading: boolean;
  candidateProcesses: Process[];
  allAgents: Agent[];
  selectedProcessId: string;
  csgStrategy: CSGReplayStrategy;
  csgAddr: string;
  trialLoading: boolean;
  trialTask: ReplayTask | null;
  trialItem: ReplayItem | null;
  trialFingerprint: string;
  currentFingerprint: string;
  suites: GoldenSuite[];
  targetSuiteId: string;
  createNewSuite: boolean;
  newSuiteCode: string;
  newSuiteName: string;
  caseName: string;
  itemStatus: GoldenItemStatus;
  verificationMode?: VerificationMode;
  assertionRules?: AssertionRule[];
  decodedMocks?: DecodedScopedMockDTO[];
  strictMockMatch?: boolean;
  mockSchemas?: Record<string, OperationSchemaTreeDTO>;
  prefillMissTarget?: { service_name: string; operation: string; dst_tag?: string } | null;
  saving: boolean;
  onSwitchEditMode: (next: 'form' | 'json') => void;
  onSwitchLeftTab?: (next: 'req' | 'mock') => void;
  onChangeReqPayload: (next: Record<string, unknown>) => void;
  onChangeRawJsonText: (next: string) => void;
  onRunPreview: () => void;
  onChangeProcessId: (id: string) => void;
  onChangeCsgStrategy: (s: CSGReplayStrategy) => void;
  onChangeCsgAddr: (addr: string) => void;
  onRunTrial: () => void;
  onChangeTargetSuiteId: (id: string) => void;
  onToggleCreateNewSuite: (create: boolean) => void;
  onChangeNewSuiteCode: (v: string) => void;
  onChangeNewSuiteName: (v: string) => void;
  onChangeCaseName: (v: string) => void;
  onChangeItemStatus: (s: GoldenItemStatus) => void;
  onChangeVerificationMode?: (mode: VerificationMode) => void;
  onChangeAssertionRules?: (rules: AssertionRule[]) => void;
  onToggleStrictMockMatch?: () => void;
  onLoadMockSchema?: (serviceName: string, operation: string) => void;
  onUpdateMock?: (
    index: number,
    patch: { status_code?: number; rsp_payload_json?: Record<string, unknown>; dst_tag?: string }
  ) => void;
  onRemoveMock?: (index: number) => void;
  onAddSynthesizedMock?: (input: {
    service_name: string;
    operation: string;
    dst_tag?: string;
    status_code: number;
    req_payload_json: Record<string, unknown>;
    rsp_payload_json: Record<string, unknown>;
  }) => void;
  onQuickSynthesizeMiss?: (serviceName: string, operation: string, dstTag?: string) => void;
  onSaveCase: () => void;
}

export const CaseMutationWorkbenchContent: React.FC<CaseMutationWorkbenchContentProps> = ({
  mode,
  context,
  reqPayload,
  rawJsonText,
  editMode,
  activeLeftTab = 'req',
  fieldErrors,
  preview,
  previewLoading,
  candidateProcesses,
  allAgents,
  selectedProcessId,
  csgStrategy,
  csgAddr,
  trialLoading,
  trialTask,
  trialItem,
  trialFingerprint,
  currentFingerprint,
  suites,
  targetSuiteId,
  createNewSuite,
  newSuiteCode,
  newSuiteName,
  caseName,
  itemStatus, canManage = true,
  verificationMode = 'BASELINE_DIFF',
  assertionRules = [],
  decodedMocks,
  strictMockMatch = false,
  mockSchemas = {},
  prefillMissTarget = null,
  saving,
  onSwitchEditMode,
  onSwitchLeftTab,
  onChangeReqPayload,
  onChangeRawJsonText,
  onRunPreview,
  onChangeProcessId,
  onChangeCsgStrategy,
  onChangeCsgAddr,
  onRunTrial,
  onChangeTargetSuiteId,
  onToggleCreateNewSuite,
  onChangeNewSuiteCode,
  onChangeNewSuiteName,
  onChangeCaseName,
  onChangeItemStatus,
  onChangeVerificationMode,
  onChangeAssertionRules,
  onToggleStrictMockMatch,
  onLoadMockSchema,
  onUpdateMock,
  onRemoveMock,
  onAddSynthesizedMock,
  onQuickSynthesizeMiss,
  onSaveCase,
}) => {
  const reqFields =
    context.schema_tree?.reqMessage?.fields ?? context.schema_tree?.req_message?.fields ?? [];
  const rspFields =
    context.schema_tree?.rspMessage?.fields ?? context.schema_tree?.rsp_message?.fields ?? [];
  const effectiveDecodedMocks = decodedMocks ?? context.decoded_scoped_mocks ?? [];
  const driftedPaths = context.schema_drifted_paths ?? [];
  const mockTraceList = trialItem?.mock_trace
    ? Array.isArray(trialItem.mock_trace)
      ? trialItem.mock_trace
      : [trialItem.mock_trace]
    : [];
  const saveAllowed = canSaveMutationCase({
    eligible: context.eligible,
    verificationMode,
    itemStatus,
    currentFingerprint,
    trialFingerprint,
    trialStatus: trialItem?.result_status,
    adoptedReplayItemId: trialItem?.id,
    caseName,
    assertionRuleCount: assertionRules.length,
  });

  return (
    <div className="code-mutation-workbench" data-testid="case-mutation-workbench-content">
      {/* 顶部种子元信息与警告条 */}
      <div className="code-mutation-workbench__banners">
        {!context.eligible && (
          <div className="code-alert-banner code-alert-banner--danger" data-testid="ineligible-banner">
            <AlertTriangle size={15} />
            <span>{context.ineligible_reason || '当前记录暂不支持变异派生'}</span>
          </div>
        )}
        {context.seed_has_unknown_fields && (
          <div className="code-alert-banner code-alert-banner--warning" data-testid="unknown-fields-banner">
            <AlertTriangle size={15} />
            <span>种子报文包含当前 .pb 未定义字段，重新编码将丢弃未知字段</span>
          </div>
        )}
        {driftedPaths.length > 0 && (
          <div className="code-alert-banner code-alert-banner--warning" data-testid="schema-drift-banner">
            <AlertTriangle size={15} />
            <span>
              契约字段已变更，建议重新编辑验证: {driftedPaths.join(', ')}
            </span>
          </div>
        )}
      </div>

      <div className="code-mutation-workbench__split">
        {/* 左栏：Tab1 Schema 入参编辑 / Tab2 下游 Mock 与 strict_mock_match */}
        <div className="code-mutation-workbench__pane">
          <div className="code-mutation-workbench__card">
            <div style={{ display: 'flex', gap: '6px', marginBottom: '10px', borderBottom: '1px solid var(--color-border)', paddingBottom: '8px' }}>
              <button
                type="button"
                className={`code-btn code-btn--sm ${activeLeftTab === 'req' ? 'code-btn--primary' : 'code-btn--secondary'}`}
                data-testid="tab-mutation-req"
                onClick={() => onSwitchLeftTab?.('req')}
              >
                {`入参 Schema (${context.seed_meta.operation})`}
              </button>
              <button
                type="button"
                className={`code-btn code-btn--sm ${activeLeftTab === 'mock' ? 'code-btn--primary' : 'code-btn--secondary'}`}
                data-testid="tab-mutation-mock"
                onClick={() => onSwitchLeftTab?.('mock')}
              >
                {`下游 Mock (${effectiveDecodedMocks.length})`}
              </button>
            </div>

            {activeLeftTab === 'mock' ? (
              <ScopedMockEditorTab
                decodedMocks={effectiveDecodedMocks}
                strictMockMatch={strictMockMatch}
                mockSchemas={mockSchemas}
                prefillMissTarget={prefillMissTarget}
                disabled={!context.eligible}
                onToggleStrictMockMatch={onToggleStrictMockMatch ?? (() => {})}
                onLoadMockSchema={onLoadMockSchema ?? (() => {})}
                onUpdateMock={onUpdateMock ?? (() => {})}
                onRemoveMock={onRemoveMock ?? (() => {})}
                onAddSynthesizedMock={onAddSynthesizedMock ?? (() => {})}
              />
            ) : (
              <>
                <div className="code-mutation-workbench__card-header">
                  <span className="code-mutation-workbench__card-title">
                    <Layers size={15} />
                    入参 Schema 编辑器 ({context.seed_meta.service_name}::{context.seed_meta.operation})
                  </span>
                  <div style={{ display: 'flex', gap: '6px' }}>
                    <button
                      type="button"
                      className={`code-btn code-btn--sm ${editMode === 'form' ? 'code-btn--primary' : 'code-btn--secondary'}`}
                      onClick={() => onSwitchEditMode('form')}
                    >
                      结构化表单
                    </button>
                    <button
                      type="button"
                      className={`code-btn code-btn--sm ${editMode === 'json' ? 'code-btn--primary' : 'code-btn--secondary'}`}
                      onClick={() => onSwitchEditMode('json')}
                    >
                      <Code2 size={12} /> 规范 JSON
                    </button>
                  </div>
                </div>

                {editMode === 'form' ? (
                  reqFields.length > 0 ? (
                    <ProtoFormFieldEditor
                      fields={reqFields}
                      value={reqPayload}
                      onChange={onChangeReqPayload}
                      fieldErrors={fieldErrors}
                    />
                  ) : (
                    <div className="code-alert-banner code-alert-banner--info">
                      当前入参为空消息或无字段定义，可切换「规范 JSON」查看。
                    </div>
                  )
                ) : (
                  <textarea
                    className="code-mutation-workbench__json-editor"
                    data-testid="mutation-raw-json-editor"
                    value={rawJsonText}
                    onChange={(e) => onChangeRawJsonText(e.target.value)}
                  />
                )}

                <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginTop: '10px' }}>
                  <span style={{ fontSize: '11px', color: 'var(--color-text-secondary)' }}>
                    {preview
                      ? `编码摘要: ${preview.req_payload_bytes}B · 指纹 ${preview.req_fingerprint.slice(0, 12)}`
                      : '字段键名遵循 UseProtoNames: true 规范'}
                  </span>
                  <button
                    type="button"
                    className="code-btn code-btn--secondary code-btn--sm"
                    data-testid="btn-preview-mutation"
                    disabled={previewLoading || !context.eligible}
                    onClick={onRunPreview}
                  >
                    {previewLoading ? '校验编码中...' : '校验与编码预览'}
                  </button>
                </div>

                {preview && preview.mutation_patches && preview.mutation_patches.length > 0 && (
                  <div style={{ display: 'flex', flexWrap: 'wrap', gap: '6px', marginTop: '10px' }}>
                    {preview.mutation_patches.map((p, idx) => (
                      <span key={`${p.field_path}-${idx}`} className="code-mutation-patch-pill">
                        {`${p.target_scope ?? 'REQ'}:${p.field_path}: ${String(p.old_value ?? '∅')} → ${String(p.new_value ?? '∅')}`}
                      </span>
                    ))}
                  </div>
                )}
              </>
            )}
          </div>
        </div>

        {/* 右栏：单包试跑 (SINGLE_DEBUG) 与采纳定基线保存 */}
        <div className="code-mutation-workbench__pane">
          <div className="code-mutation-workbench__card">
            <div className="code-mutation-workbench__card-header">
              <span className="code-mutation-workbench__card-title">
                <FlaskConical size={15} />
                单包试跑沙箱 (SINGLE_DEBUG)
              </span>
              <button
                type="button"
                className="code-btn code-btn--primary code-btn--sm"
                data-testid="btn-run-mutate-debug"
                disabled={trialLoading || !context.eligible || !selectedProcessId}
                onClick={onRunTrial}
              >
                <Play size={13} />
                {trialLoading ? '试跑执行中...' : '发起单包试跑'}
              </button>
            </div>

            <div style={{ display: 'flex', flexDirection: 'column', gap: '8px' }}>
              <div>
                <label className="code-field-label">同构目标进程:</label>
                <select
                  className="code-select"
                  data-testid="select-mutation-target-process"
                  value={selectedProcessId}
                  onChange={(e) => onChangeProcessId(e.target.value)}
                >
                  <option value="">-- 请选择目标业务进程 --</option>
                  {candidateProcesses.map((p) => {
                    const agt = allAgents.find((a) => String(a.id) === String(p.agent_id));
                    return (
                      <option key={p.id} value={String(p.id)}>
                        {p.name} (端口 {p.effective_listen_port ?? p.listen_port ?? 0}
                        {agt ? ` · ${agt.name}` : ''})
                      </option>
                    );
                  })}
                </select>
              </div>
              <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: '8px' }}>
                <div>
                  <label className="code-field-label">CSG 仿真策略:</label>
                  <select
                    className="code-select"
                    value={csgStrategy}
                    onChange={(e) => onChangeCsgStrategy(e.target.value as CSGReplayStrategy)}
                  >
                    <option value="PASSTHROUGH">PASSTHROUGH (默认直通)</option>
                    <option value="CLIENT_INJECT">CLIENT_INJECT</option>
                    <option value="PUB_STUB">PUB_STUB</option>
                    <option value="MOCK_SERVER">MOCK_SERVER</option>
                  </select>
                </div>
                <div>
                  <label className="code-field-label">CSG 端点 (可选):</label>
                  <input
                    type="text"
                    className="code-input"
                    placeholder="默认继承目标进程"
                    value={csgAddr}
                    onChange={(e) => onChangeCsgAddr(e.target.value)}
                  />
                </div>
              </div>
            </div>

            {trialTask && (
              <div style={{ marginTop: '12px', display: 'flex', flexDirection: 'column', gap: '8px' }}>
                <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', fontSize: '12px' }}>
                  <span>
                    任务状态: <strong>{trialTask.lifecycle_state}</strong>
                  </span>
                  {trialItem && (
                    <span
                      className={`code-badge ${trialItem.result_status === 'PASS' ? 'code-badge--success' : 'code-badge--danger'}`}
                    >
                      {trialItem.result_status} · {trialItem.latency_us} μs
                    </span>
                  )}
                </div>
                {trialItem?.error_message && (
                  <div className="code-alert-banner code-alert-banner--danger">
                    {trialItem.error_message}
                  </div>
                )}
                {trialItem?.actual_payload !== undefined && (
                  <pre className="code-mutation-workbench__json-preview">
                    {JSON.stringify(trialItem.actual_payload, null, 2)}
                  </pre>
                )}
                {trialItem?.field_diffs && trialItem.field_diffs.length > 0 && (
                  <div style={{ fontSize: '11px', color: 'var(--color-text-secondary)' }}>
                    相对种子参考差异 ({trialItem.field_diffs.length} 处，非阻断):{' '}
                    {trialItem.field_diffs.map((d) => d.field_path).join(', ')}
                  </div>
                )}

                {/* M68: 三色下游 Mock 命中/兜底/MISS 告警与一键合成 CTA */}
                {mockTraceList.length > 0 && (
                  <div
                    style={{ display: 'flex', flexDirection: 'column', gap: '6px' }}
                    data-testid="trial-mock-trace-alerts"
                  >
                    <div style={{ fontSize: '11px', fontWeight: 600, color: 'var(--color-text-secondary)' }}>
                      下游 Mock 命中明细:
                    </div>
                    {mockTraceList.map((ev, evIdx) => {
                      const isMiss = ev.is_miss || ev.tier === 'MOCK_MISS';
                      const isFallback =
                        !isMiss &&
                        (ev.tier === 'SCOPED_SEQ_HIT' || ev.tier === 'GLOBAL_FALLBACK_HIT');
                      const bannerCls = isMiss
                        ? 'code-alert-banner code-alert-banner--danger'
                        : isFallback
                          ? 'code-alert-banner code-alert-banner--warning'
                          : 'code-alert-banner code-alert-banner--success';

                      return (
                        <div
                          key={`${ev.sno}-${ev.service_name}-${evIdx}`}
                          className={bannerCls}
                          style={{
                            fontSize: '11px',
                            flexDirection: 'column',
                            alignItems: 'stretch',
                            gap: '4px',
                          }}
                        >
                          <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: '6px' }}>
                            <strong>{`SNO ${ev.sno} · ${ev.service_name}::${ev.operation}`}</strong>
                            <span>{`${ev.tier} (${ev.hit_kind})`}</span>
                          </div>
                          {isFallback && (
                            <div>
                              触发非精确兜底命中，建议开启 strict_mock_match 或收紧该下游 Mock 参数规则。
                            </div>
                          )}
                          {isMiss && (
                            <div style={{ display: 'flex', alignItems: 'center', gap: '8px', flexWrap: 'wrap' }}>
                              <button
                                type="button"
                                className="code-btn code-btn--secondary code-btn--sm"
                                data-testid={`btn-quick-synthesize-miss-${evIdx}`}
                                onClick={() =>
                                  onQuickSynthesizeMiss?.(ev.service_name, ev.operation, ev.peer_addr)
                                }
                              >
                                为该 MISS 接口合成离线 Mock
                              </button>
                              <ModuleLink
                                to="/recording"
                                style={{ fontSize: '11px', textDecoration: 'underline', color: 'inherit' }}
                              >
                                前往调用录制补充下游调用
                              </ModuleLink>
                            </div>
                          )}
                        </div>
                      );
                    })}
                  </div>
                )}

                {trialItem?.mock_match_warnings && trialItem.mock_match_warnings.length > 0 && (
                  <div className="code-alert-banner code-alert-banner--warning" style={{ fontSize: '11px', flexDirection: 'column', alignItems: 'flex-start' }}>
                    {trialItem.mock_match_warnings.map((w, wi) => (
                      <div key={`${w.code}-${wi}`}>
                        {`[${w.code}] ${w.service_name}::${w.operation} — ${w.message}`}
                      </div>
                    ))}
                  </div>
                )}

                {trialItem?.assertion_results && trialItem.assertion_results.length > 0 && (
                  <div style={{ display: 'flex', flexDirection: 'column', gap: '4px' }}>
                    {trialItem.assertion_results.map((ar) => (
                      <div
                        key={ar.rule_index}
                        className={`code-alert-banner ${ar.passed ? 'code-alert-banner--success' : 'code-alert-banner--danger'}`}
                        style={{ fontSize: '11px', justifyContent: 'space-between' }}
                      >
                        <span>{`Rule #${ar.rule_index} (${ar.target}${ar.path ? `.${ar.path}` : ''} ${ar.operator})`}</span>
                        <span>{ar.reason || (ar.passed ? 'PASS' : 'FAILED')}</span>
                      </div>
                    ))}
                  </div>
                )}
              </div>
            )}
          </div>

          {/* 采纳与持久化卡片 */}
          <div className="code-mutation-workbench__card">
            <div className="code-mutation-workbench__card-header">
              <span className="code-mutation-workbench__card-title">
                <Sparkles size={15} />
                {`固化为派生黄金用例 (${verificationMode})`}
              </span>
              {trialItem?.result_status === 'PASS' && trialFingerprint === currentFingerprint && (
                <span className="code-badge code-badge--success" style={{ display: 'inline-flex', alignItems: 'center', gap: '4px' }}>
                  <CheckCircle2 size={12} /> 指纹已锁定
                </span>
              )}
            </div>

            <div style={{ display: 'flex', flexDirection: 'column', gap: '8px' }}>
              <div>
                <label className="code-field-label">验证预言机模式 (Verification Mode):</label>
                <select
                  className="code-select"
                  data-testid="select-verification-mode"
                  value={verificationMode}
                  onChange={(e) => onChangeVerificationMode?.(e.target.value as VerificationMode)}
                >
                  <option value="BASELINE_DIFF">BASELINE_DIFF (采纳真实响应为新基线 Diff)</option>
                  <option value="ASSERTION_ONLY">ASSERTION_ONLY (声明式断言规则，无需真实下游基线)</option>
                </select>
              </div>

              {verificationMode === 'ASSERTION_ONLY' && (
                <AssertionRuleBuilder
                  rspFields={rspFields}
                  rules={assertionRules}
                  onChange={onChangeAssertionRules ?? (() => {})}
                  disabled={!context.eligible}
                />
              )}

              <div>
                <label className="code-field-label">用例名称:</label>
                <input
                  type="text"
                  className="code-input"
                  data-testid="input-mutated-case-name"
                  value={caseName}
                  onChange={(e) => onChangeCaseName(e.target.value)}
                />
              </div>

              {mode !== 'edit_mutated_item' && (
                <div>
                  <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
                    <label className="code-field-label">目标黄金套件:</label>
                    <label style={{ fontSize: '11px', display: 'inline-flex', alignItems: 'center', gap: '4px' }}>
                      <input
                        type="checkbox"
                        checked={createNewSuite}
                        onChange={(e) => onToggleCreateNewSuite(e.target.checked)}
                      />
                      新建套件
                    </label>
                  </div>
                  {!createNewSuite ? (
                    <select
                      className="code-select"
                      data-testid="select-mutation-target-suite"
                      value={targetSuiteId}
                      onChange={(e) => onChangeTargetSuiteId(e.target.value)}
                    >
                      <option value="">-- 选择所属套件 --</option>
                      {suites.map((s) => (
                        <option key={s.id} value={String(s.id)}>
                          [{s.code}] {s.name} ({s.item_count} 条生效)
                        </option>
                      ))}
                    </select>
                  ) : (
                    <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: '6px' }}>
                      <input
                        type="text"
                        className="code-input"
                        placeholder="新套件编码"
                        value={newSuiteCode}
                        onChange={(e) => onChangeNewSuiteCode(e.target.value)}
                      />
                      <input
                        type="text"
                        className="code-input"
                        placeholder="新套件名称"
                        value={newSuiteName}
                        onChange={(e) => onChangeNewSuiteName(e.target.value)}
                      />
                    </div>
                  )}
                </div>
              )}

              <div>
                <label className="code-field-label">保存状态:</label>
                <select
                  className="code-select"
                  value={itemStatus}
                  onChange={(e) => onChangeItemStatus(e.target.value as GoldenItemStatus)}
                >
                  {canManage && <option value="ACTIVE">ACTIVE (生效纳入回归和 CI)</option>}
                  <option value="DRAFT">DRAFT (暂存草稿)</option>
                </select>
              </div>

              {!saveAllowed && context.eligible && verificationMode === 'BASELINE_DIFF' && itemStatus === 'ACTIVE' && (
                <div className="code-alert-banner code-alert-banner--info" style={{ fontSize: '11px' }}>
                  需先对当前入参完成一次 PASS 试跑，方可采纳响应并固化为 ACTIVE 基线用例。
                </div>
              )}

              {!saveAllowed && context.eligible && verificationMode === 'ASSERTION_ONLY' && (
                <div className="code-alert-banner code-alert-banner--warning" style={{ fontSize: '11px' }}>
                  ASSERTION_ONLY 模式至少需要配置 1 条有效断言规则并填写用例名称。
                </div>
              )}

              <button
                type="button"
                className="code-btn code-btn--primary"
                data-testid="btn-save-mutated-case"
                disabled={saving || !saveAllowed}
                onClick={onSaveCase}
              >
                <Save size={14} />
                {saving
                  ? '保存中...'
                  : verificationMode === 'ASSERTION_ONLY'
                    ? '保存声明式断言用例'
                    : mode === 'edit_mutated_item'
                      ? '更新派生黄金用例'
                      : '采纳真实响应为新基线并保存'}
              </button>
            </div>
          </div>
        </div>
      </div>
    </div>
  );
};

export interface CaseMutationWorkbenchDrawerProps {
  open: boolean;
  onClose: () => void;
  mode: 'create_from_record' | 'clone_suite_item' | 'edit_mutated_item';
  sourceType: MutationSeedSourceType;
  sourceId: number | null;
  suiteId?: number | null;
  allProcesses?: Process[];
  allAgents?: Agent[];
  onSaved?: (saved: MutateGoldenSuiteResponse) => void;
}

export const CaseMutationWorkbenchDrawer: React.FC<CaseMutationWorkbenchDrawerProps> = ({
  open,
  onClose,
  mode,
  sourceType,
  sourceId,
  suiteId,
  allProcesses: propProcesses,
  allAgents: propAgents,
  onSaved,
}) => {
  const toast = useToast();
  const reviewBaseline = useConfirm();
  const [canManage, setCanManage] = useState(false);
  const [loading, setLoading] = useState(false);
  const [context, setContext] = useState<MutationContextResponse | null>(null);
  const [reqPayload, setReqPayload] = useState<Record<string, unknown>>({});
  const [rawJsonText, setRawJsonText] = useState<string>('{}');
  const [editMode, setEditMode] = useState<'form' | 'json'>('form');
  const [fieldErrors, setFieldErrors] = useState<Record<string, string>>({});
  const [preview, setPreview] = useState<MutationPreviewResponse | null>(null);
  const [previewLoading, setPreviewLoading] = useState(false);

  const [processes, setProcesses] = useState<Process[]>(propProcesses ?? []);
  const [agents, setAgents] = useState<Agent[]>(propAgents ?? []);
  const [suites, setSuites] = useState<GoldenSuite[]>([]);

  const [selectedProcessId, setSelectedProcessId] = useState<string>('');
  const [csgStrategy, setCsgStrategy] = useState<CSGReplayStrategy>('PASSTHROUGH');
  const [csgAddr, setCsgAddr] = useState<string>('');

  const [trialLoading, setTrialLoading] = useState(false);
  const [trialTask, setTrialTask] = useState<ReplayTask | null>(null);
  const [trialItem, setTrialItem] = useState<ReplayItem | null>(null);
  const [trialFingerprint, setTrialFingerprint] = useState<string>('');
  const [initialFingerprint, setInitialFingerprint] = useState<string>('');
  const [currentFingerprint, setCurrentFingerprint] = useState<string>('');

  const [targetSuiteId, setTargetSuiteId] = useState<string>(suiteId ? String(suiteId) : '');
  const [createNewSuite, setCreateNewSuite] = useState(false);
  const [newSuiteCode, setNewSuiteCode] = useState('');
  const [newSuiteName, setNewSuiteName] = useState('');
  const [caseName, setCaseName] = useState('');
  const [itemStatus, setItemStatus] = useState<GoldenItemStatus>('DRAFT');
  const [activeLeftTab, setActiveLeftTab] = useState<'req' | 'mock'>('req');
  const [verificationMode, setVerificationMode] = useState<VerificationMode>('BASELINE_DIFF');
  const [assertionRules, setAssertionRules] = useState<AssertionRule[]>([]);
  const [decodedMocks, setDecodedMocks] = useState<DecodedScopedMockDTO[]>([]);
  const [mockMutations, setMockMutations] = useState<StructuredMockMutation[]>([]);
  const [strictMockMatch, setStrictMockMatch] = useState<boolean>(false);
  const [mockSchemas, setMockSchemas] = useState<Record<string, OperationSchemaTreeDTO>>({});
  const [prefillMissTarget, setPrefillMissTarget] = useState<{
    service_name: string;
    operation: string;
    dst_tag?: string;
  } | null>(null);
  const [saving, setSaving] = useState(false);

  const loadBootstrap = useCallback(async () => {
    if (!open || !sourceId) return;
    setLoading(true);
    setFieldErrors({});
    setTrialTask(null);
    setTrialItem(null);
    setTrialFingerprint('');
    setActiveLeftTab('req');
    setMockMutations([]);
    setPrefillMissTarget(null);
    try {
      const ctxPromise =
        sourceType === 'SUITE_ITEM' && suiteId
          ? mutationApi.getSuiteItemMutationContext(suiteId, sourceId)
          : mutationApi.getRpcRecordMutationContext(sourceId);

      const [ctx, procRaw, agtRaw, suiteList] = await Promise.all([
        ctxPromise,
        propProcesses ? Promise.resolve(propProcesses) : agentApi.listProcesses(),
        propAgents ? Promise.resolve(propAgents) : agentApi.listAgents(),
        ctxPromise.then(seed => goldenSuiteApi.fetchGoldenSuites({ arch_process_id: seed.seed_meta.arch_process_id, page_size: 100 })),
      ]);

      const procList: Process[] = Array.isArray(procRaw) ? procRaw : procRaw.items ?? [];
      const agtList: Agent[] = Array.isArray(agtRaw) ? agtRaw : agtRaw.items ?? [];

      setContext(ctx);
      const basePayload = ctx.req_payload_json ?? {};
      setReqPayload(basePayload);
      setRawJsonText(JSON.stringify(basePayload, null, 2));
      setDecodedMocks(ctx.decoded_scoped_mocks ?? []);
      setStrictMockMatch(Boolean(ctx.item_summary?.strict_mock_match));
      setVerificationMode(ctx.item_summary?.verification_mode ?? 'BASELINE_DIFF');
      setAssertionRules(ctx.item_summary?.assertion_rules_json ?? []);
      setProcesses(procList);
      setAgents(agtList);

      const archPid = ctx.seed_meta.arch_process_id;
      const filteredSuites = (suiteList.items ?? []).filter(
        (s) => !archPid || s.arch_process_id === archPid
      );
      setSuites(filteredSuites);
      const allowed = Boolean(suiteList.can_manage_active_items);
      setCanManage(allowed);
      setTargetSuiteId(suiteId ? String(suiteId) : filteredSuites.length === 1 ? String(filteredSuites[0].id) : '');
      setCreateNewSuite(!suiteId && !filteredSuites.length);
      setNewSuiteCode(`GS_${Date.now()}`);
      setNewSuiteName(`${ctx.seed_meta.service_name} 回归`);

      const defaultName =
        mode === 'edit_mutated_item' && ctx.item_summary?.name
          ? ctx.item_summary.name
          : `${ctx.seed_meta.service_name}.${ctx.seed_meta.operation}-变异`;
      setCaseName(defaultName);
      if (mode === 'edit_mutated_item' && ctx.item_summary?.item_status) {
        setItemStatus(ctx.item_summary.item_status);
      } else {
        setItemStatus(allowed ? 'ACTIVE' : 'DRAFT');
      }

      const cand = procList.filter((p) => !archPid || Number(p.arch_process_id) === Number(archPid));
      setSelectedProcessId(cand.length === 1 ? String(cand[0].id) : '');
      setCsgAddr(cand.length === 1 ? cand[0].csg_endpoint ?? '' : '');

      if (ctx.eligible) {
        try {
          const prevRes = await mutationApi.previewMutationWorkbench({
            source_type: sourceType,
            source_id: sourceId,
            req_payload_json: basePayload,
          });
          setPreview(prevRes);
          setCurrentFingerprint(prevRes.req_fingerprint);
          setInitialFingerprint(prevRes.req_fingerprint);
          if (mode === 'edit_mutated_item' && ctx.item_summary?.baseline_status !== undefined) {
            setTrialFingerprint(prevRes.req_fingerprint);
          }
        } catch {
          // 忽略非阻断初始化预览失败
        }
      }
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '加载变异工坊上下文失败');
    } finally {
      setLoading(false);
    }
  }, [open, sourceId, sourceType, suiteId, mode, propProcesses, propAgents, toast]);

  useEffect(() => {
    void loadBootstrap();
  }, [loadBootstrap]);

  const candidateProcesses = useMemo(() => {
    const archPid = context?.seed_meta.arch_process_id;
    return processes.filter((p) => !archPid || Number(p.arch_process_id) === Number(archPid));
  }, [processes, context]);

  const parseActivePayload = (): Record<string, unknown> | null => {
    if (editMode === 'form') {
      return reqPayload;
    }
    try {
      const parsed = JSON.parse(rawJsonText) as unknown;
      if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
        toast.error('规范 JSON 根节点必须为对象');
        return null;
      }
      return parsed as Record<string, unknown>;
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'JSON 语法格式错误');
      return null;
    }
  };

  const handlePayloadMutated = (next: Record<string, unknown>) => {
    setReqPayload(next);
    setRawJsonText(JSON.stringify(next, null, 2));
    setFieldErrors({});
    // 任意修改立即失效旧指纹锁定（D3 防强绑旧基线）
    setCurrentFingerprint(`dirty-${Date.now()}`);
  };

  const handleRawJsonChange = (text: string) => {
    setRawJsonText(text);
    setFieldErrors({});
    setCurrentFingerprint(`dirty-${Date.now()}`);
    try {
      const parsed = JSON.parse(text) as unknown;
      if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
        setReqPayload(parsed as Record<string, unknown>);
      }
    } catch {
      // 等待输入完成
    }
  };

  const handleLoadMockSchema = async (serviceName: string, operation: string) => {
    const key = `${serviceName}::${operation}`;
    if (mockSchemas[key]) return;
    try {
      const tree = await mutationApi.getOperationSchemaTreeByMethod(serviceName, operation);
      setMockSchemas((prev) => ({ ...prev, [key]: tree }));
    } catch (err) {
      toast.error(err instanceof Error ? err.message : `未找到 ${key} 下游契约 Schema`);
    }
  };

  const handleUpdateMock = (
    index: number,
    patch: { status_code?: number; rsp_payload_json?: Record<string, unknown>; dst_tag?: string }
  ) => {
    setDecodedMocks((prev) =>
      prev.map((m) =>
        m.index === index
          ? {
              ...m,
              ...(patch.status_code !== undefined ? { status_code: patch.status_code } : {}),
              ...(patch.rsp_payload_json !== undefined ? { rsp_payload_json: patch.rsp_payload_json } : {}),
              ...(patch.dst_tag !== undefined ? { dst_tag: patch.dst_tag } : {}),
            }
          : m
      )
    );
    setMockMutations((prev) => {
      const filtered = prev.filter((m) => !(m.action === 'UPDATE' && m.index === index));
      return [...filtered, { action: 'UPDATE', index, ...patch }];
    });
    setCurrentFingerprint(`dirty-${Date.now()}`);
  };

  const handleRemoveMock = (index: number) => {
    setDecodedMocks((prev) => prev.filter((m) => m.index !== index));
    setMockMutations((prev) => [...prev, { action: 'REMOVE', index }]);
    setCurrentFingerprint(`dirty-${Date.now()}`);
  };

  const handleAddSynthesizedMock = (input: {
    service_name: string;
    operation: string;
    dst_tag?: string;
    status_code: number;
    req_payload_json: Record<string, unknown>;
    rsp_payload_json: Record<string, unknown>;
  }) => {
    const nextIdx = decodedMocks.length;
    setDecodedMocks((prev) => [
      ...prev,
      {
        index: nextIdx,
        dst_tag: input.dst_tag,
        service_name: input.service_name,
        operation: input.operation,
        status_code: input.status_code,
        req_payload_json: input.req_payload_json,
        rsp_payload_json: input.rsp_payload_json,
      },
    ]);
    setMockMutations((prev) => [...prev, { action: 'ADD', ...input }]);
    setPrefillMissTarget(null);
    setCurrentFingerprint(`dirty-${Date.now()}`);
    toast.success(`已追加离线 Mock: ${input.service_name}::${input.operation}`);
  };

  const handleQuickSynthesizeMiss = (serviceName: string, operation: string, dstTag?: string) => {
    setPrefillMissTarget({ service_name: serviceName, operation, dst_tag: dstTag });
    setActiveLeftTab('mock');
    void handleLoadMockSchema(serviceName, operation);
  };

  const handleRunPreview = async () => {
    if (!sourceId) return;
    const payloadObj = parseActivePayload();
    if (!payloadObj) return;
    setPreviewLoading(true);
    setFieldErrors({});
    try {
      const res = await mutationApi.previewMutationWorkbench({
        source_type: sourceType,
        source_id: sourceId,
        req_payload_json: payloadObj,
        ...(mockMutations.length > 0 ? { scoped_mock_mutations: mockMutations } : {}),
      });
      setPreview(res);
      if (res.decoded_scoped_mocks) {
        setDecodedMocks(res.decoded_scoped_mocks);
      }
      setCurrentFingerprint(res.req_fingerprint);
      toast.success(`编码校验通过 (${res.req_payload_bytes}B)`);
    } catch (err) {
      const fe = extractFieldErrorsFromApiError(err);
      setFieldErrors(fe);
      toast.error(err instanceof Error ? err.message : 'Schema 校验失败');
    } finally {
      setPreviewLoading(false);
    }
  };

  const handleRunTrial = async () => {
    if (!sourceId || !selectedProcessId) return;
    const payloadObj = parseActivePayload();
    if (!payloadObj) return;
    setTrialLoading(true);
    setFieldErrors({});
    setTrialItem(null);
    try {
      const started = await mutationApi.triggerMutateDebugReplay({
        source_type: sourceType,
        source_id: sourceId,
        target_process_id: Number(selectedProcessId),
        csg_strategy: csgStrategy,
        csg_addr: csgAddr.trim() || undefined,
        strict_mock_match: strictMockMatch,
        req_payload_json: payloadObj,
        ...(mockMutations.length > 0 ? { scoped_mock_mutations: mockMutations } : {}),
      });
      setTrialTask(started.task);
      setCurrentFingerprint(started.req_fingerprint);

      let settled = started.task;
      for (let i = 0; i < 60; i++) {
        if (
          settled.lifecycle_state === 'COMPLETED' ||
          settled.lifecycle_state === 'FAILED' ||
          settled.lifecycle_state === 'CANCELLED'
        ) {
          break;
        }
        await new Promise<void>((resolve) => {
          setTimeout(resolve, 300);
        });
        settled = await replayApi.getReplayTask(started.task.id);
        setTrialTask(settled);
      }

      const itemsRes = await replayApi.listReplayItems(started.task.id, { page_size: 5 });
      const item = itemsRes.items?.[0] ?? null;
      setTrialItem(item);
      if (item && item.result_status === 'PASS') {
        setTrialFingerprint(item.req_fingerprint || started.req_fingerprint);
        toast.success('单包试跑 PASS，可采纳真实响应为新基线');
      } else {
        toast.warning(settled.error_message || item?.error_message || '试跑未通过');
      }
    } catch (err) {
      setFieldErrors(extractFieldErrorsFromApiError(err));
      toast.error(err instanceof Error ? err.message : '发起单包试跑失败');
    } finally {
      setTrialLoading(false);
    }
  };

  const handleSaveCase = async () => {
    if (!sourceId || !context) return;
    const payloadObj = parseActivePayload();
    if (!payloadObj) return;
    if (!createNewSuite && !targetSuiteId) { toast.error('请选择目标套件'); return; }
    if (itemStatus !== 'DRAFT' || (mode === 'edit_mutated_item' && context.item_summary?.item_status !== 'DRAFT')) {
      const name = createNewSuite ? newSuiteName : suites.find(s => String(s.id) === targetSuiteId)?.name;
      if (!await reviewBaseline({title: '更新团队基线', content: `将修改套件「${name ?? caseName}」的生效集合，立即影响团队回归和 CI 门禁。`, confirmText: '确认保存'})) return;
    }
    setSaving(true);
    setFieldErrors({});
    try {
      let resp: MutateGoldenSuiteResponse;
      const assertionPayload =
        verificationMode === 'ASSERTION_ONLY' ? { assertion_rules_json: assertionRules } : {};
      const mockPayload =
        mockMutations.length > 0 ? { scoped_mock_mutations: mockMutations } : {};

      if (mode === 'edit_mutated_item' && suiteId) {
        resp = await mutationApi.updateMutatedGoldenSuiteItem(suiteId, sourceId, {
          name: caseName.trim(),
          item_status: itemStatus,
          verification_mode: verificationMode,
          strict_mock_match: strictMockMatch,
          ...(verificationMode === 'BASELINE_DIFF' && trialItem?.id
            ? { adopted_replay_item_id: Number(trialItem.id) }
            : {}),
          req_payload_json: payloadObj,
          ...assertionPayload,
          ...mockPayload,
        });
      } else {
        resp = await mutationApi.saveMutatedGoldenSuiteItem({
          ...(createNewSuite
            ? {
                new_suite: {
                  code: newSuiteCode.trim(),
                  name: newSuiteName.trim(),
                  arch_process_id: context.seed_meta.arch_process_id || 0,
                },
              }
            : { suite_id: Number(targetSuiteId) }),
          source_type: sourceType,
          source_id: sourceId,
          name: caseName.trim(),
          item_status: itemStatus,
          verification_mode: verificationMode,
          strict_mock_match: strictMockMatch,
          ...(verificationMode === 'BASELINE_DIFF' && trialItem?.id
            ? { adopted_replay_item_id: Number(trialItem.id) }
            : {}),
          req_payload_json: payloadObj,
          ...assertionPayload,
          ...mockPayload,
        });
      }
      toast.success(itemStatus === 'DRAFT' ? '已保存个人草稿，不影响 CI' : '已保存团队用例');
      if (onSaved) onSaved(resp);
      onClose();
    } catch (err) {
      setFieldErrors(extractFieldErrorsFromApiError(err));
      toast.error(err instanceof Error ? err.message : '保存派生黄金用例失败');
    } finally {
      setSaving(false);
    }
  };

  // edit_mutated_item 模式下，若未修改入参且原本有合法基线，保持保存按钮可用
  const effectiveTrialStatus =
    mode === 'edit_mutated_item' &&
    initialFingerprint &&
    currentFingerprint === initialFingerprint &&
    !trialItem
      ? 'PASS'
      : trialItem?.result_status;
  const effectiveAdoptedId =
    mode === 'edit_mutated_item' &&
    initialFingerprint &&
    currentFingerprint === initialFingerprint &&
    !trialItem
      ? 'existing'
      : trialItem?.id;

  return (
    <Drawer
      open={open}
      onClose={onClose}
      width="min(1180px, 96vw)"
      destroyOnClose
      testId="case-mutation-workbench-drawer"
      title={
        mode === 'edit_mutated_item'
          ? '用例变异工坊 · 二次编辑派生用例'
          : mode === 'clone_suite_item'
            ? '用例变异工坊 · 克隆并改参派生'
            : '用例变异工坊 · 基于实测记录改参派生'
      }
    >
      {loading || !context ? (
        <div style={{ padding: '40px', textAlign: 'center', color: 'var(--color-text-secondary)' }}>
          正在加载 Protobuf Schema 字典树与种子快照...
        </div>
      ) : (
        <CaseMutationWorkbenchContent
          mode={mode}
          context={context}
          reqPayload={reqPayload}
          rawJsonText={rawJsonText}
          editMode={editMode}
          activeLeftTab={activeLeftTab}
          fieldErrors={fieldErrors}
          preview={preview}
          previewLoading={previewLoading}
          candidateProcesses={candidateProcesses}
          allAgents={agents}
          selectedProcessId={selectedProcessId}
          csgStrategy={csgStrategy}
          csgAddr={csgAddr}
          trialLoading={trialLoading}
          trialTask={trialTask}
          trialItem={
            effectiveTrialStatus === 'PASS' && !trialItem
              ? ({ id: String(effectiveAdoptedId), result_status: 'PASS' } as ReplayItem)
              : trialItem
          }
          trialFingerprint={trialFingerprint}
          currentFingerprint={currentFingerprint}
          suites={suites}
          targetSuiteId={targetSuiteId}
          createNewSuite={createNewSuite}
          newSuiteCode={newSuiteCode}
          newSuiteName={newSuiteName}
          caseName={caseName}
          itemStatus={itemStatus} canManage={canManage}
          verificationMode={verificationMode}
          assertionRules={assertionRules}
          decodedMocks={decodedMocks}
          strictMockMatch={strictMockMatch}
          mockSchemas={mockSchemas}
          prefillMissTarget={prefillMissTarget}
          saving={saving}
          onSwitchEditMode={(next) => {
            if (next === 'form') {
              const parsed = parseActivePayload();
              if (parsed) setReqPayload(parsed);
            } else {
              setRawJsonText(JSON.stringify(reqPayload, null, 2));
            }
            setEditMode(next);
          }}
          onSwitchLeftTab={setActiveLeftTab}
          onChangeReqPayload={handlePayloadMutated}
          onChangeRawJsonText={handleRawJsonChange}
          onRunPreview={() => void handleRunPreview()}
          onChangeProcessId={id => {
            setSelectedProcessId(id);
            setCsgAddr(processes.find(p => String(p.id) === id)?.csg_endpoint ?? '');
          }}
          onChangeCsgStrategy={setCsgStrategy}
          onChangeCsgAddr={setCsgAddr}
          onRunTrial={() => void handleRunTrial()}
          onChangeTargetSuiteId={setTargetSuiteId}
          onToggleCreateNewSuite={setCreateNewSuite}
          onChangeNewSuiteCode={setNewSuiteCode}
          onChangeNewSuiteName={setNewSuiteName}
          onChangeCaseName={setCaseName}
          onChangeItemStatus={setItemStatus}
          onChangeVerificationMode={setVerificationMode}
          onChangeAssertionRules={setAssertionRules}
          onToggleStrictMockMatch={() => {
            setStrictMockMatch((prev) => !prev);
            setCurrentFingerprint(`dirty-${Date.now()}`);
          }}
          onLoadMockSchema={(svc, op) => void handleLoadMockSchema(svc, op)}
          onUpdateMock={handleUpdateMock}
          onRemoveMock={handleRemoveMock}
          onAddSynthesizedMock={handleAddSynthesizedMock}
          onQuickSynthesizeMiss={handleQuickSynthesizeMiss}
          onSaveCase={() => void handleSaveCase()}
        />
      )}
    </Drawer>
  );
};

import React, { useEffect, useState } from 'react';
import { Lock, Plus, RefreshCw, Trash2 } from 'lucide-react';
import type { DecodedScopedMockDTO, OperationSchemaTreeDTO } from '../../types';
import { ProtoFormFieldEditor } from './ProtoFormFieldEditor';

export interface ScopedMockEditorTabProps {
  decodedMocks: DecodedScopedMockDTO[];
  strictMockMatch: boolean;
  mockSchemas: Record<string, OperationSchemaTreeDTO>;
  prefillMissTarget?: { service_name: string; operation: string; dst_tag?: string } | null;
  disabled?: boolean;
  onToggleStrictMockMatch: () => void;
  onLoadMockSchema: (serviceName: string, operation: string) => void;
  onUpdateMock: (
    index: number,
    patch: { status_code?: number; rsp_payload_json?: Record<string, unknown>; dst_tag?: string }
  ) => void;
  onRemoveMock: (index: number) => void;
  onAddSynthesizedMock: (input: {
    service_name: string;
    operation: string;
    dst_tag?: string;
    status_code: number;
    req_payload_json: Record<string, unknown>;
    rsp_payload_json: Record<string, unknown>;
  }) => void;
}

/** 局部作用域下游 Mock 编辑器与一键合成离线 Mock 面板。 */
export const ScopedMockEditorTab: React.FC<ScopedMockEditorTabProps> = ({
  decodedMocks,
  strictMockMatch,
  mockSchemas,
  prefillMissTarget = null,
  disabled = false,
  onToggleStrictMockMatch,
  onLoadMockSchema,
  onUpdateMock,
  onRemoveMock,
  onAddSynthesizedMock,
}) => {
  const [synthService, setSynthService] = useState(prefillMissTarget?.service_name ?? '');
  const [synthOperation, setSynthOperation] = useState(prefillMissTarget?.operation ?? '');
  const [synthDstTag, setSynthDstTag] = useState(prefillMissTarget?.dst_tag ?? '');
  const [synthStatusCode, setSynthStatusCode] = useState('0');
  const [synthReqText, setSynthReqText] = useState('{}');
  const [synthRspText, setSynthRspText] = useState('{}');
  const [synthError, setSynthError] = useState('');

  useEffect(() => {
    if (prefillMissTarget) {
      setSynthService(prefillMissTarget.service_name);
      setSynthOperation(prefillMissTarget.operation);
      setSynthDstTag(prefillMissTarget.dst_tag ?? '');
      setSynthError('');
    }
  }, [prefillMissTarget]);

  const handleConfirmSynthesize = () => {
    if (!synthService.trim() || !synthOperation.trim()) {
      setSynthError('请填写下游 Service 与 Operation 名称');
      return;
    }
    const statusNum = Number(synthStatusCode);
    if (!Number.isInteger(statusNum) || statusNum < -32768 || statusNum > 32767) {
      setSynthError('status_code 必须为 int16 合法整数 (-32768 ~ 32767)');
      return;
    }
    let reqObj: Record<string, unknown>;
    let rspObj: Record<string, unknown>;
    try {
      const pr = JSON.parse(synthReqText || '{}') as unknown;
      const ps = JSON.parse(synthRspText || '{}') as unknown;
      if (!pr || typeof pr !== 'object' || Array.isArray(pr) || !ps || typeof ps !== 'object' || Array.isArray(ps)) {
        setSynthError('请求与响应 JSON 根节点必须为对象');
        return;
      }
      reqObj = pr as Record<string, unknown>;
      rspObj = ps as Record<string, unknown>;
    } catch (err) {
      setSynthError(err instanceof Error ? err.message : 'JSON 语法格式错误');
      return;
    }
    setSynthError('');
    onAddSynthesizedMock({
      service_name: synthService.trim(),
      operation: synthOperation.trim(),
      dst_tag: synthDstTag.trim() || undefined,
      status_code: statusNum,
      req_payload_json: reqObj,
      rsp_payload_json: rspObj,
    });
  };

  const synthSchemaKey = `${synthService.trim()}::${synthOperation.trim()}`;
  const synthSchema = mockSchemas[synthSchemaKey];
  const synthRspFields =
    synthSchema?.rspMessage?.fields ?? synthSchema?.rsp_message?.fields ?? [];

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: '10px' }} data-testid="scoped-mock-editor-tab">
      {/* 双端 strict_mock_match 开关 */}
      <div
        className={`code-alert-banner ${strictMockMatch ? 'code-alert-banner--success' : 'code-alert-banner--info'}`}
        style={{ fontSize: '12px', justifyContent: 'space-between', alignItems: 'center' }}
      >
        <div style={{ display: 'flex', alignItems: 'flex-start', gap: '8px' }}>
          <Lock size={14} style={{ flexShrink: 0, marginTop: '2px' }} />
          <div>
            <strong>{`strict_mock_match 严格哈希匹配`}</strong>
            <div style={{ fontSize: '11px', opacity: 0.9 }}>
              开启后仅允许精确请求哈希命中（EXACT_HASH），禁用局部顺序兜底与全局兜底，防止入参变异后误命中旧 Mock。
            </div>
          </div>
        </div>
        <label style={{ display: 'inline-flex', alignItems: 'center', gap: '6px', cursor: 'pointer', flexShrink: 0 }}>
          <input
            type="checkbox"
            data-testid="toggle-strict-mock-match"
            checked={strictMockMatch}
            disabled={disabled}
            onChange={onToggleStrictMockMatch}
          />
          <span>{strictMockMatch ? '已开启' : '未开启'}</span>
        </label>
      </div>

      {/* 已有局部下游 Mock 条目 */}
      {decodedMocks.length === 0 ? (
        <div className="code-alert-banner code-alert-banner--info" style={{ fontSize: '12px' }}>
          当前种子未绑定下游 Scoped Mock；若试跑命中真实分支或触发 MOCK_MISS，可在下方合成离线 Mock。
        </div>
      ) : (
        decodedMocks.map((mock) => {
          const schemaKey = `${mock.service_name}::${mock.operation}`;
          const schema = mockSchemas[schemaKey];
          const rspFields = schema?.rspMessage?.fields ?? schema?.rsp_message?.fields ?? [];

          return (
            <div
              key={`${mock.index}-${schemaKey}`}
              className="code-proto-form__row"
              data-testid={`scoped-mock-card-${mock.index}`}
            >
              <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: '8px' }}>
                <div>
                  <strong style={{ fontSize: '12px' }}>{`Mock #${mock.index + 1} · ${mock.service_name}::${mock.operation}`}</strong>
                  {mock.dst_tag && (
                    <span className="code-badge code-badge--neutral" style={{ marginLeft: '6px' }}>
                      {mock.dst_tag}
                    </span>
                  )}
                </div>

                <div style={{ display: 'flex', alignItems: 'center', gap: '6px' }}>
                  <button
                    type="button"
                    className="code-btn code-btn--secondary code-btn--sm"
                    disabled={disabled}
                    onClick={() => onLoadMockSchema(mock.service_name, mock.operation)}
                  >
                    <RefreshCw size={12} />
                    加载下游 Schema
                  </button>
                  <button
                    type="button"
                    className="code-btn code-btn--secondary code-btn--sm"
                    disabled={disabled}
                    title="移除该下游 Mock"
                    onClick={() => onRemoveMock(mock.index)}
                  >
                    <Trash2 size={12} />
                  </button>
                </div>
              </div>

              <div style={{ display: 'grid', gridTemplateColumns: '140px 1fr', gap: '8px', alignItems: 'center' }}>
                <div>
                  <label className="code-field-label">Mock 状态码:</label>
                  <input
                    type="number"
                    className="code-input"
                    value={String(mock.status_code)}
                    disabled={disabled}
                    onChange={(e) => {
                      const val = Number(e.target.value);
                      if (Number.isInteger(val)) {
                        onUpdateMock(mock.index, { status_code: val });
                      }
                    }}
                  />
                </div>
                <div>
                  <label className="code-field-label">下游入参指纹键参考:</label>
                  <pre className="code-mutation-workbench__json-preview" style={{ maxHeight: '72px' }}>
                    {JSON.stringify(mock.req_payload_json ?? {}, null, 2)}
                  </pre>
                </div>
              </div>

              <div>
                <label className="code-field-label">下游响应 Payload 覆写 (MOCK_RSP):</label>
                {rspFields.length > 0 ? (
                  <ProtoFormFieldEditor
                    fields={rspFields}
                    value={mock.rsp_payload_json ?? {}}
                    onChange={(nextRsp) => onUpdateMock(mock.index, { rsp_payload_json: nextRsp })}
                  />
                ) : (
                  <textarea
                    className="code-mutation-workbench__json-editor"
                    style={{ minHeight: '90px' }}
                    value={JSON.stringify(mock.rsp_payload_json ?? {}, null, 2)}
                    disabled={disabled}
                    onChange={(e) => {
                      try {
                        const parsed = JSON.parse(e.target.value) as unknown;
                        if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
                          onUpdateMock(mock.index, {
                            rsp_payload_json: parsed as Record<string, unknown>,
                          });
                        }
                      } catch {
                        // 等待完整 JSON 输入
                      }
                    }}
                  />
                )}
              </div>
            </div>
          );
        })
      )}

      {/* 合成新离线 Mock */}
      <div className="code-proto-form__row" data-testid="synthesize-offline-mock-card">
        <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
          <strong style={{ fontSize: '12px' }}>合成新离线 Mock (SynthesizeMockPair)</strong>
          {synthService.trim() && synthOperation.trim() && (
            <button
              type="button"
              className="code-btn code-btn--secondary code-btn--sm"
              disabled={disabled}
              onClick={() => onLoadMockSchema(synthService.trim(), synthOperation.trim())}
            >
              加载目标下游 Schema
            </button>
          )}
        </div>

        <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: '6px' }}>
          <input
            type="text"
            className="code-input"
            placeholder="下游 Service 全名 (如 dophi.risk.RiskService)"
            value={synthService}
            disabled={disabled}
            onChange={(e) => setSynthService(e.target.value)}
          />
          <input
            type="text"
            className="code-input"
            placeholder="下游 Operation 名称 (如 Check)"
            value={synthOperation}
            disabled={disabled}
            onChange={(e) => setSynthOperation(e.target.value)}
          />
        </div>

        <div style={{ display: 'grid', gridTemplateColumns: '1fr 140px', gap: '6px' }}>
          <input
            type="text"
            className="code-input"
            placeholder="dst_tag / 对端标识 (可选)"
            value={synthDstTag}
            disabled={disabled}
            onChange={(e) => setSynthDstTag(e.target.value)}
          />
          <input
            type="number"
            className="code-input"
            placeholder="状态码 (int16)"
            value={synthStatusCode}
            disabled={disabled}
            onChange={(e) => setSynthStatusCode(e.target.value)}
          />
        </div>

        <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: '6px' }}>
          <div>
            <label className="code-field-label">期望下游请求 JSON:</label>
            <textarea
              className="code-mutation-workbench__json-editor"
              style={{ minHeight: '80px' }}
              value={synthReqText}
              disabled={disabled}
              onChange={(e) => setSynthReqText(e.target.value)}
            />
          </div>
          <div>
            <label className="code-field-label">期望下游响应 JSON:</label>
            {synthRspFields.length > 0 ? (
              <ProtoFormFieldEditor
                fields={synthRspFields}
                value={(() => {
                  try {
                    return JSON.parse(synthRspText || '{}') as Record<string, unknown>;
                  } catch {
                    return {};
                  }
                })()}
                onChange={(nextRsp) => setSynthRspText(JSON.stringify(nextRsp, null, 2))}
              />
            ) : (
              <textarea
                className="code-mutation-workbench__json-editor"
                style={{ minHeight: '80px' }}
                value={synthRspText}
                disabled={disabled}
                onChange={(e) => setSynthRspText(e.target.value)}
              />
            )}
          </div>
        </div>

        {synthError && (
          <div className="code-alert-banner code-alert-banner--danger" style={{ fontSize: '11px' }}>
            {synthError}
          </div>
        )}

        <div>
          <button
            type="button"
            className="code-btn code-btn--primary code-btn--sm"
            data-testid="btn-confirm-synthesize-mock"
            disabled={disabled}
            onClick={handleConfirmSynthesize}
          >
            <Plus size={12} />
            合成新离线 Mock
          </button>
        </div>
      </div>
    </div>
  );
};

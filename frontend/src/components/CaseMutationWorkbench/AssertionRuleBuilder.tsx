import React from 'react';
import { Plus, ShieldCheck, Trash2 } from 'lucide-react';
import type {
  AssertionRule,
  AssertionRuleOperator,
  AssertionRuleTarget,
  ProtoFieldNodeDTO,
} from '../../types';

export interface AssertionRuleBuilderProps {
  rspFields: ProtoFieldNodeDTO[];
  rules: AssertionRule[];
  onChange: (next: AssertionRule[]) => void;
  disabled?: boolean;
}

const NUMERIC_KINDS = new Set([
  'INT32',
  'SINT32',
  'SFIXED32',
  'UINT32',
  'FIXED32',
  'INT64',
  'SINT64',
  'SFIXED64',
  'UINT64',
  'FIXED64',
  'FLOAT',
  'DOUBLE',
]);

const STATUS_CODE_OPS: AssertionRuleOperator[] = ['EQ', 'NE', 'GT', 'GTE', 'LT', 'LTE', 'IN'];
const UNARY_OPS = new Set<AssertionRuleOperator>(['EMPTY', 'NOT_EMPTY', 'EXISTS', 'NOT_EXISTS']);
const ALL_RSP_OPS: AssertionRuleOperator[] = [
  'EQ',
  'NE',
  'GT',
  'GTE',
  'LT',
  'LTE',
  'IN',
  'CONTAINS',
  'NOT_CONTAINS',
  'PREFIX',
  'REGEX',
  'LEN_EQ',
  'LEN_GT',
  'LEN_LT',
  'EMPTY',
  'NOT_EMPTY',
  'EXISTS',
  'NOT_EXISTS',
];

function flattenFieldOptions(fields: ProtoFieldNodeDTO[]): ProtoFieldNodeDTO[] {
  const out: ProtoFieldNodeDTO[] = [];
  const walk = (nodes: ProtoFieldNodeDTO[]) => {
    for (const f of nodes) {
      out.push(f);
      if (f.children && f.children.length > 0 && f.kind === 'MESSAGE' && f.cardinality !== 'REPEATED') {
        walk(f.children);
      }
    }
  };
  walk(fields);
  return out;
}

function getAllowedOperators(target: AssertionRuleTarget, field?: ProtoFieldNodeDTO): AssertionRuleOperator[] {
  if (target === 'STATUS_CODE') {
    return STATUS_CODE_OPS;
  }
  if (!field) {
    return ALL_RSP_OPS;
  }
  if (field.isMap || field.cardinality === 'REPEATED') {
    return ['LEN_EQ', 'LEN_GT', 'LEN_LT', 'EMPTY', 'NOT_EMPTY', 'EXISTS', 'NOT_EXISTS'];
  }
  if (NUMERIC_KINDS.has(field.kind)) {
    return ['EQ', 'NE', 'GT', 'GTE', 'LT', 'LTE', 'IN', 'EXISTS', 'NOT_EXISTS'];
  }
  if (field.kind === 'BOOL') {
    return ['EQ', 'NE', 'EXISTS', 'NOT_EXISTS'];
  }
  if (field.kind === 'ENUM') {
    return ['EQ', 'NE', 'IN', 'EXISTS', 'NOT_EXISTS'];
  }
  if (field.kind === 'STRING' || field.kind === 'BYTES') {
    return ['EQ', 'NE', 'CONTAINS', 'NOT_CONTAINS', 'PREFIX', 'REGEX', 'EMPTY', 'NOT_EMPTY', 'EXISTS', 'NOT_EXISTS', 'IN'];
  }
  return ['EMPTY', 'NOT_EMPTY', 'EXISTS', 'NOT_EXISTS'];
}

function formatExpectedForInput(expected: unknown): string {
  if (expected === undefined || expected === null) return '';
  if (typeof expected === 'string') return expected;
  return JSON.stringify(expected);
}

function parseExpectedInput(raw: string, target: AssertionRuleTarget, op: AssertionRuleOperator): unknown {
  if (UNARY_OPS.has(op)) return undefined;
  const trimmed = raw.trim();
  if (target === 'STATUS_CODE' && op !== 'IN') {
    const num = Number(trimmed);
    return Number.isFinite(num) && trimmed !== '' ? num : raw;
  }
  if (op === 'IN' || op === 'LEN_EQ' || op === 'LEN_GT' || op === 'LEN_LT') {
    try {
      return JSON.parse(trimmed);
    } catch {
      if (op === 'IN') {
        return trimmed
          .split(',')
          .map((s) => s.trim())
          .filter(Boolean);
      }
      return raw;
    }
  }
  if (trimmed === 'true') return true;
  if (trimmed === 'false') return false;
  if (trimmed !== '' && !Number.isNaN(Number(trimmed)) && (op === 'GT' || op === 'GTE' || op === 'LT' || op === 'LTE')) {
    return Number(trimmed);
  }
  return raw;
}

/** 声明式断言预言机编辑器：内置 Rule #0 契约结构兜底 + STATUS_CODE / RSP_FIELD 规则矩阵。 */
export const AssertionRuleBuilder: React.FC<AssertionRuleBuilderProps> = ({
  rspFields,
  rules,
  onChange,
  disabled = false,
}) => {
  const flatFields = flattenFieldOptions(rspFields);

  const handleAddRule = () => {
    const defaultField = flatFields[0];
    const nextRule: AssertionRule = defaultField
      ? {
          target: 'RSP_FIELD',
          path: defaultField.fieldPath || defaultField.name,
          operator: getAllowedOperators('RSP_FIELD', defaultField)[0] ?? 'EXISTS',
          expected: '',
        }
      : {
          target: 'STATUS_CODE',
          operator: 'EQ',
          expected: 0,
        };
    onChange([...rules, nextRule]);
  };

  const handleUpdateRule = (idx: number, patch: Partial<AssertionRule>) => {
    const next = rules.map((r, i) => {
      if (i !== idx) return r;
      const merged: AssertionRule = { ...r, ...patch };
      if (patch.target === 'STATUS_CODE') {
        delete merged.path;
        if (!STATUS_CODE_OPS.includes(merged.operator)) {
          merged.operator = 'EQ';
        }
      }
      return merged;
    });
    onChange(next);
  };

  const handleRemoveRule = (idx: number) => {
    onChange(rules.filter((_, i) => i !== idx));
  };

  return (
    <div
      style={{ display: 'flex', flexDirection: 'column', gap: '8px' }}
      data-testid="assertion-rule-builder"
    >
      {/* Rule #0 不可关闭契约解码兜底提示 */}
      <div
        className="code-alert-banner code-alert-banner--success"
        style={{ fontSize: '12px', alignItems: 'flex-start' }}
        data-testid="assertion-rule-0-guard"
      >
        <ShieldCheck size={15} style={{ flexShrink: 0, marginTop: '2px' }} />
        <div>
          <strong>{`Rule #0 · SCHEMA_VALID (内置不可关闭)`}</strong>
          <div style={{ fontSize: '11px', marginTop: '2px', opacity: 0.9 }}>
            响应包必须合法解码为目标 Protobuf Schema 且不含未知枚举值，否则直接判 FAILED。
          </div>
        </div>
      </div>

      {rules.length === 0 && (
        <div className="code-alert-banner code-alert-banner--warning" style={{ fontSize: '11px' }}>
          请至少添加 1 条自定义断言规则（如 STATUS_CODE EQ 0 或 RSP_FIELD 校验）。
        </div>
      )}

      {rules.map((rule, idx) => {
        const matchedField =
          rule.target === 'RSP_FIELD'
            ? flatFields.find((f) => (f.fieldPath || f.name) === rule.path)
            : undefined;
        const allowedOps = getAllowedOperators(rule.target, matchedField);
        const isUnary = UNARY_OPS.has(rule.operator);

        return (
          <div
            key={`${idx}-${rule.target}`}
            className="code-proto-form__row"
            data-testid={`assertion-rule-row-${idx}`}
          >
            <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: '6px' }}>
              <span className="code-badge code-badge--neutral">{`Rule #${idx + 1}`}</span>
              <div style={{ display: 'flex', gap: '6px', flex: 1 }}>
                <select
                  className="code-select"
                  aria-label={`rule-${idx}-target`}
                  value={rule.target}
                  disabled={disabled}
                  onChange={(e) => {
                    const nextTarget = e.target.value as AssertionRuleTarget;
                    const firstPath = flatFields[0]?.fieldPath || flatFields[0]?.name || '';
                    handleUpdateRule(idx, {
                      target: nextTarget,
                      path: nextTarget === 'RSP_FIELD' ? firstPath : undefined,
                      operator: nextTarget === 'STATUS_CODE' ? 'EQ' : 'EXISTS',
                      expected: nextTarget === 'STATUS_CODE' ? 0 : '',
                    });
                  }}
                >
                  <option value="STATUS_CODE">STATUS_CODE</option>
                  <option value="RSP_FIELD">RSP_FIELD</option>
                </select>

                {rule.target === 'RSP_FIELD' && (
                  flatFields.length > 0 ? (
                    <select
                      className="code-select"
                      aria-label={`rule-${idx}-path`}
                      value={rule.path ?? ''}
                      disabled={disabled}
                      onChange={(e) => {
                        const nextPath = e.target.value;
                        const nf = flatFields.find((f) => (f.fieldPath || f.name) === nextPath);
                        const ops = getAllowedOperators('RSP_FIELD', nf);
                        handleUpdateRule(idx, {
                          path: nextPath,
                          operator: ops.includes(rule.operator) ? rule.operator : ops[0],
                        });
                      }}
                    >
                      {!flatFields.some((f) => (f.fieldPath || f.name) === rule.path) && rule.path && (
                        <option value={rule.path}>{rule.path}</option>
                      )}
                      {flatFields.map((f) => {
                        const fp = f.fieldPath || f.name;
                        return (
                          <option key={fp} value={fp}>
                            {`${fp} (${f.kind}${f.cardinality === 'REPEATED' ? '[]' : ''})`}
                          </option>
                        );
                      })}
                    </select>
                  ) : (
                    <input
                      type="text"
                      className="code-input"
                      placeholder="字段路径 (如 err_msg)"
                      value={rule.path ?? ''}
                      disabled={disabled}
                      onChange={(e) => handleUpdateRule(idx, { path: e.target.value })}
                    />
                  )
                )}
              </div>

              <button
                type="button"
                className="code-btn code-btn--secondary code-btn--sm"
                title="删除断言规则"
                disabled={disabled}
                onClick={() => handleRemoveRule(idx)}
              >
                <Trash2 size={12} />
              </button>
            </div>

            <div style={{ display: 'grid', gridTemplateColumns: isUnary ? '1fr' : '140px 1fr', gap: '6px' }}>
              <select
                className="code-select"
                aria-label={`rule-${idx}-operator`}
                value={rule.operator}
                disabled={disabled}
                onChange={(e) => handleUpdateRule(idx, { operator: e.target.value as AssertionRuleOperator })}
              >
                {allowedOps.map((op) => (
                  <option key={op} value={op}>
                    {op}
                  </option>
                ))}
              </select>

              {!isUnary && (
                <input
                  type="text"
                  className="code-input"
                  aria-label={`rule-${idx}-expected`}
                  placeholder={rule.operator === 'IN' ? '期望数组 JSON，如 [0, 4001]' : '期望值'}
                  value={formatExpectedForInput(rule.expected)}
                  disabled={disabled}
                  onChange={(e) =>
                    handleUpdateRule(idx, {
                      expected: parseExpectedInput(e.target.value, rule.target, rule.operator),
                    })
                  }
                />
              )}
            </div>
          </div>
        );
      })}

      <div>
        <button
          type="button"
          className="code-btn code-btn--secondary code-btn--sm"
          data-testid="btn-add-assertion-rule"
          disabled={disabled}
          onClick={handleAddRule}
        >
          <Plus size={12} />
          添加断言规则
        </button>
      </div>
    </div>
  );
};

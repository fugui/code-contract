import React, { useState } from 'react';
import { Plus, Trash2, ChevronDown, ChevronRight } from 'lucide-react';
import type { ProtoEnumValueDTO, ProtoFieldNodeDTO } from '../../types';

const INT64_SIGNED_MIN = -(1n << 63n);
const INT64_SIGNED_MAX = (1n << 63n) - 1n;
const UINT64_MAX = (1n << 64n) - 1n;

export function validateInt64DecimalString(raw: string, signed: boolean): string | null {
  const trimmed = raw.trim();
  if (!trimmed) return null;
  if (!/^-?\d+$/.test(trimmed)) {
    return '必须为十进制整数字符串';
  }
  try {
    const val = BigInt(trimmed);
    if (signed) {
      if (val < INT64_SIGNED_MIN || val > INT64_SIGNED_MAX) {
        return `有符号 64 位整数超出范围 [-2^63, 2^63-1]`;
      }
    } else if (val < 0n || val > UINT64_MAX) {
      return `无符号 64 位整数超出范围 [0, 2^64-1]`;
    }
    return null;
  } catch {
    return '无法解析 64 位整数';
  }
}

export function utf8ToBase64(text: string): string {
  const bytes = new TextEncoder().encode(text);
  let bin = '';
  for (let i = 0; i < bytes.length; i++) {
    bin += String.fromCharCode(bytes[i]);
  }
  if (typeof btoa === 'function') {
    return btoa(bin);
  }
  return Buffer.from(bytes).toString('base64');
}

export function base64ToUtf8(b64: string): string {
  try {
    let bytes: Uint8Array;
    if (typeof atob === 'function') {
      const bin = atob(b64);
      bytes = new Uint8Array(bin.length);
      for (let i = 0; i < bin.length; i++) {
        bytes[i] = bin.charCodeAt(i);
      }
    } else {
      bytes = new Uint8Array(Buffer.from(b64, 'base64'));
    }
    return new TextDecoder().decode(bytes);
  } catch {
    return b64;
  }
}

function is64BitKind(kind: string): { is64: boolean; signed: boolean } {
  switch (kind.toUpperCase()) {
    case 'INT64':
    case 'SINT64':
    case 'SFIXED64':
      return { is64: true, signed: true };
    case 'UINT64':
    case 'FIXED64':
      return { is64: true, signed: false };
    default:
      return { is64: false, signed: true };
  }
}

function isNumericKind(kind: string): boolean {
  const k = kind.toUpperCase();
  return (
    k === 'INT32' ||
    k === 'SINT32' ||
    k === 'SFIXED32' ||
    k === 'UINT32' ||
    k === 'FIXED32' ||
    k === 'FLOAT' ||
    k === 'DOUBLE'
  );
}

function getFieldEnums(field: ProtoFieldNodeDTO): ProtoEnumValueDTO[] {
  return field.enumValues ?? field.enum_values ?? [];
}

function getMapValueEnums(field: ProtoFieldNodeDTO): ProtoEnumValueDTO[] {
  return field.mapValueEnumValues ?? field.map_value_enum_values ?? [];
}

function getOneofGroup(field: ProtoFieldNodeDTO): string {
  return field.oneofGroup ?? field.oneof_group ?? '';
}

function defaultScalarValue(kind: string, enumValues?: ProtoEnumValueDTO[]): unknown {
  const k = kind.toUpperCase();
  if (is64BitKind(k).is64) return '0';
  if (k === 'BOOL') return false;
  if (k === 'ENUM') return enumValues && enumValues.length > 0 ? enumValues[0].name : '';
  if (k === 'FLOAT' || k === 'DOUBLE' || k.includes('32')) return 0;
  if (k === 'MESSAGE') return {};
  return '';
}

interface ScalarControlProps {
  field: ProtoFieldNodeDTO;
  pathKey: string;
  val: unknown;
  onChange: (nextVal: unknown) => void;
}

const ScalarFieldControl: React.FC<ScalarControlProps> = ({ field, pathKey, val, onChange }) => {
  const kind = field.kind.toUpperCase();
  const [bytesMode, setBytesMode] = useState<'base64' | 'utf8'>('base64');
  const [localInt64Err, setLocalInt64Err] = useState<string | null>(null);
  const info64 = is64BitKind(kind);

  if (kind === 'BOOL') {
    return (
      <label style={{ display: 'inline-flex', alignItems: 'center', gap: '6px', fontSize: '12px' }}>
        <input
          type="checkbox"
          data-testid={`proto-field-${pathKey}`}
          checked={Boolean(val)}
          onChange={(e) => onChange(e.target.checked)}
        />
        <span>{val ? 'true' : 'false'}</span>
      </label>
    );
  }

  if (kind === 'ENUM') {
    const enums = getFieldEnums(field);
    return (
      <select
        className="code-select"
        data-testid={`proto-field-${pathKey}`}
        value={val === undefined || val === null ? '' : String(val)}
        onChange={(e) => onChange(e.target.value)}
      >
        <option value="">-- 未设置 / 默认 --</option>
        {enums.map((ev) => (
          <option key={ev.name} value={ev.name}>
            {`${ev.name} (${ev.number})${ev.comments ? ` · ${ev.comments}` : ''}`}
          </option>
        ))}
      </select>
    );
  }

  if (info64.is64) {
    const strVal = val === undefined || val === null ? '' : String(val);
    return (
      <div style={{ display: 'flex', flexDirection: 'column', gap: '4px' }}>
        <input
          type="text"
          className="code-input"
          data-testid={`proto-field-${pathKey}`}
          placeholder="64 位十进制整数串（如 9007199254740993）"
          value={strVal}
          onChange={(e) => {
            const raw = e.target.value;
            setLocalInt64Err(validateInt64DecimalString(raw, info64.signed));
            onChange(raw === '' ? undefined : raw);
          }}
        />
        {localInt64Err && <span className="code-proto-form__error">{localInt64Err}</span>}
      </div>
    );
  }

  if (kind === 'BYTES') {
    const base64Str = typeof val === 'string' ? val : '';
    const shownVal = bytesMode === 'utf8' ? base64ToUtf8(base64Str) : base64Str;
    return (
      <div style={{ display: 'flex', gap: '6px', alignItems: 'center' }}>
        <input
          type="text"
          className="code-input"
          style={{ flex: 1 }}
          data-testid={`proto-field-${pathKey}`}
          placeholder={bytesMode === 'base64' ? 'Base64 编码字符串' : 'UTF-8 文本（自动转 Base64）'}
          value={shownVal}
          onChange={(e) => {
            const nextRaw = e.target.value;
            onChange(bytesMode === 'utf8' ? utf8ToBase64(nextRaw) : nextRaw);
          }}
        />
        <button
          type="button"
          className="code-btn code-btn--secondary code-btn--sm"
          data-testid={`proto-bytes-mode-${pathKey}`}
          onClick={() => setBytesMode((prev) => (prev === 'base64' ? 'utf8' : 'base64'))}
        >
          {bytesMode === 'base64' ? '切换 UTF-8' : '切换 Base64'}
        </button>
      </div>
    );
  }

  if (isNumericKind(kind)) {
    const numStr = val === undefined || val === null ? '' : String(val);
    return (
      <input
        type="number"
        step={kind === 'FLOAT' || kind === 'DOUBLE' ? 'any' : '1'}
        className="code-input"
        data-testid={`proto-field-${pathKey}`}
        value={numStr}
        onChange={(e) => {
          const raw = e.target.value;
          if (raw === '') {
            onChange(undefined);
            return;
          }
          const parsed = Number(raw);
          onChange(Number.isNaN(parsed) ? raw : parsed);
        }}
      />
    );
  }

  return (
    <input
      type="text"
      className="code-input"
      data-testid={`proto-field-${pathKey}`}
      value={val === undefined || val === null ? '' : String(val)}
      onChange={(e) => onChange(e.target.value)}
    />
  );
};

export interface ProtoFormFieldEditorProps {
  fields: ProtoFieldNodeDTO[];
  value: Record<string, unknown>;
  onChange: (next: Record<string, unknown>) => void;
  fieldErrors?: Record<string, string>;
  pathPrefix?: string;
}

export const ProtoFormFieldEditor: React.FC<ProtoFormFieldEditorProps> = ({
  fields,
  value,
  onChange,
  fieldErrors = {},
  pathPrefix = '',
}) => {
  const [collapsed, setCollapsed] = useState<Record<string, boolean>>({});
  const [jsonFallbackText, setJsonFallbackText] = useState<Record<string, string>>({});

  const updateField = (fieldName: string, nextVal: unknown, oneofSiblings?: string[]) => {
    const nextObj: Record<string, unknown> = { ...value };
    if (oneofSiblings && nextVal !== undefined && nextVal !== '') {
      for (const sib of oneofSiblings) {
        if (sib !== fieldName) {
          delete nextObj[sib];
        }
      }
    }
    if (nextVal === undefined) {
      delete nextObj[fieldName];
    } else {
      nextObj[fieldName] = nextVal;
    }
    onChange(nextObj);
  };

  // 建立 oneof 互斥组索引
  const oneofGroups = new Map<string, string[]>();
  for (const f of fields) {
    const og = getOneofGroup(f);
    if (og) {
      const list = oneofGroups.get(og) ?? [];
      list.push(f.name);
      oneofGroups.set(og, list);
    }
  }

  return (
    <div className="code-proto-form">
      {fields.map((field) => {
        const pathKey = pathPrefix ? `${pathPrefix}.${field.name}` : field.name;
        const fieldVal = value[field.name];
        const errMsg = fieldErrors[pathKey] || fieldErrors[field.fieldPath || ''];
        const og = getOneofGroup(field);
        const oneofSiblings = og ? oneofGroups.get(og) : undefined;
        const isMap = Boolean(field.isMap ?? field.is_map);
        const isTruncated = Boolean(field.isTruncated ?? field.is_truncated);
        const typeName = field.typeName ?? field.type_name ?? '';
        const isWKT = typeName.startsWith('google.protobuf.');
        const kind = field.kind.toUpperCase();

        // 处理 map<K, V> 字段
        if (isMap) {
          const mapObj =
            fieldVal && typeof fieldVal === 'object' && !Array.isArray(fieldVal)
              ? (fieldVal as Record<string, unknown>)
              : {};
          const mapValKind = (field.mapValueKind ?? field.map_value_kind ?? 'STRING').toUpperCase();
          const mapValEnums = getMapValueEnums(field);
          const entries = Object.entries(mapObj);

          return (
            <div
              key={pathKey}
              className={`code-proto-form__row ${errMsg ? 'code-proto-form__row--error' : ''}`}
            >
              <div className="code-proto-form__label">
                <span>
                  {field.name}
                  <span className="code-proto-form__meta" style={{ marginLeft: '6px' }}>
                    map&lt;{field.mapKeyKind ?? field.map_key_kind ?? 'STRING'}, {mapValKind}&gt;
                  </span>
                </span>
                <button
                  type="button"
                  className="code-btn code-btn--secondary code-btn--sm"
                  onClick={() => {
                    const nextKey = `key_${entries.length + 1}`;
                    updateField(field.name, {
                      ...mapObj,
                      [nextKey]: defaultScalarValue(mapValKind, mapValEnums),
                    });
                  }}
                >
                  <Plus size={12} /> 添加键值
                </button>
              </div>
              <div className="code-proto-form__list">
                {entries.map(([k, v], idx) => (
                  <div key={`${pathKey}-map-${idx}`} className="code-proto-form__list-item">
                    <input
                      type="text"
                      className="code-input"
                      style={{ width: '35%' }}
                      value={k}
                      onChange={(e) => {
                        const nextKey = e.target.value;
                        const rebuilt: Record<string, unknown> = {};
                        for (const [ek, ev] of Object.entries(mapObj)) {
                          rebuilt[ek === k ? nextKey : ek] = ev;
                        }
                        updateField(field.name, rebuilt);
                      }}
                    />
                    {mapValKind === 'ENUM' && mapValEnums.length > 0 ? (
                      <select
                        className="code-select"
                        style={{ flex: 1 }}
                        value={String(v ?? '')}
                        onChange={(e) =>
                          updateField(field.name, { ...mapObj, [k]: e.target.value })
                        }
                      >
                        {mapValEnums.map((ev) => (
                          <option key={ev.name} value={ev.name}>
                            {ev.name} ({ev.number})
                          </option>
                        ))}
                      </select>
                    ) : (
                      <input
                        type="text"
                        className="code-input"
                        style={{ flex: 1 }}
                        value={v === undefined || v === null ? '' : String(v)}
                        onChange={(e) =>
                          updateField(field.name, { ...mapObj, [k]: e.target.value })
                        }
                      />
                    )}
                    <button
                      type="button"
                      className="code-btn code-btn--danger code-btn--sm"
                      onClick={() => {
                        const copy = { ...mapObj };
                        delete copy[k];
                        updateField(field.name, copy);
                      }}
                    >
                      <Trash2 size={12} />
                    </button>
                  </div>
                ))}
              </div>
              {errMsg && <div className="code-proto-form__error">{errMsg}</div>}
            </div>
          );
        }

        // 处理 REPEATED 数组字段
        if (field.cardinality === 'REPEATED') {
          const arr = Array.isArray(fieldVal) ? fieldVal : [];
          return (
            <div
              key={pathKey}
              className={`code-proto-form__row ${errMsg ? 'code-proto-form__row--error' : ''}`}
            >
              <div className="code-proto-form__label">
                <span>
                  {field.name}
                  <span className="code-proto-form__meta" style={{ marginLeft: '6px' }}>
                    repeated {kind} ({arr.length})
                  </span>
                </span>
                <button
                  type="button"
                  className="code-btn code-btn--secondary code-btn--sm"
                  onClick={() =>
                    updateField(field.name, [
                      ...arr,
                      defaultScalarValue(kind, getFieldEnums(field)),
                    ])
                  }
                >
                  <Plus size={12} /> 添加元素
                </button>
              </div>
              <div className="code-proto-form__list">
                {arr.map((elem, idx) => (
                  <div key={`${pathKey}-arr-${idx}`} style={{ width: '100%' }}>
                    <div className="code-proto-form__list-item">
                      <span className="code-proto-form__meta">[{idx}]</span>
                      {kind === 'MESSAGE' && field.children && field.children.length > 0 && !isTruncated ? (
                        <div style={{ flex: 1 }} className="code-proto-form__nested">
                          <ProtoFormFieldEditor
                            fields={field.children}
                            value={
                              elem && typeof elem === 'object'
                                ? (elem as Record<string, unknown>)
                                : {}
                            }
                            onChange={(nextChild) => {
                              const nextArr = [...arr];
                              nextArr[idx] = nextChild;
                              updateField(field.name, nextArr);
                            }}
                            fieldErrors={fieldErrors}
                            pathPrefix={`${pathKey}[${idx}]`}
                          />
                        </div>
                      ) : (
                        <div style={{ flex: 1 }}>
                          <ScalarFieldControl
                            field={field}
                            pathKey={`${pathKey}[${idx}]`}
                            val={elem}
                            onChange={(nextElem) => {
                              const nextArr = [...arr];
                              nextArr[idx] = nextElem;
                              updateField(field.name, nextArr);
                            }}
                          />
                        </div>
                      )}
                      <button
                        type="button"
                        className="code-btn code-btn--danger code-btn--sm"
                        onClick={() =>
                          updateField(
                            field.name,
                            arr.filter((_, i) => i !== idx)
                          )
                        }
                      >
                        <Trash2 size={12} />
                      </button>
                    </div>
                  </div>
                ))}
              </div>
              {errMsg && <div className="code-proto-form__error">{errMsg}</div>}
            </div>
          );
        }

        // 处理嵌套 MESSAGE（含 WKT 与递归达上限 JSON 回退）
        if (kind === 'MESSAGE') {
          if (isTruncated || isWKT || !field.children || field.children.length === 0) {
            const text =
              jsonFallbackText[pathKey] ??
              (fieldVal !== undefined ? JSON.stringify(fieldVal, null, 2) : '');
            return (
              <div
                key={pathKey}
                className={`code-proto-form__row ${errMsg ? 'code-proto-form__row--error' : ''}`}
              >
                <div className="code-proto-form__label">
                  <span>{field.name}</span>
                  <span className="code-proto-form__meta">
                    {typeName || 'MESSAGE'} (JSON 行内编辑器)
                  </span>
                </div>
                <textarea
                  className="code-mutation-workbench__json-editor"
                  style={{ minHeight: '72px' }}
                  data-testid={`proto-field-${pathKey}`}
                  value={text}
                  onChange={(e) => {
                    const nextStr = e.target.value;
                    setJsonFallbackText((prev) => ({ ...prev, [pathKey]: nextStr }));
                    if (!nextStr.trim()) {
                      updateField(field.name, undefined, oneofSiblings);
                      return;
                    }
                    try {
                      const parsed = JSON.parse(nextStr) as unknown;
                      updateField(field.name, parsed, oneofSiblings);
                    } catch {
                      // 等待用户补全合法 JSON，最终由后端 protojson 权威报错
                    }
                  }}
                />
                {errMsg && <div className="code-proto-form__error">{errMsg}</div>}
              </div>
            );
          }

          const isCollapsed = Boolean(collapsed[pathKey]);
          return (
            <div
              key={pathKey}
              className={`code-proto-form__row ${errMsg ? 'code-proto-form__row--error' : ''}`}
            >
              <div className="code-proto-form__label">
                <button
                  type="button"
                  style={{
                    background: 'none',
                    border: 'none',
                    padding: 0,
                    cursor: 'pointer',
                    display: 'inline-flex',
                    alignItems: 'center',
                    gap: '4px',
                    color: 'var(--color-text-primary)',
                    fontWeight: 600,
                  }}
                  onClick={() => setCollapsed((prev) => ({ ...prev, [pathKey]: !prev[pathKey] }))}
                >
                  {isCollapsed ? <ChevronRight size={14} /> : <ChevronDown size={14} />}
                  {field.name}
                </button>
                <span className="code-proto-form__meta">{typeName || 'MESSAGE'}</span>
              </div>
              {!isCollapsed && (
                <div className="code-proto-form__nested">
                  <ProtoFormFieldEditor
                    fields={field.children}
                    value={
                      fieldVal && typeof fieldVal === 'object'
                        ? (fieldVal as Record<string, unknown>)
                        : {}
                    }
                    onChange={(nextChild) => updateField(field.name, nextChild, oneofSiblings)}
                    fieldErrors={fieldErrors}
                    pathPrefix={pathKey}
                  />
                </div>
              )}
              {errMsg && <div className="code-proto-form__error">{errMsg}</div>}
            </div>
          );
        }

        // 标准标量字段
        return (
          <div
            key={pathKey}
            className={`code-proto-form__row ${errMsg ? 'code-proto-form__row--error' : ''}`}
          >
            <div className="code-proto-form__label">
              <span>
                {field.name}
                {og && (
                  <span className="code-badge code-badge--info" style={{ marginLeft: '6px' }}>
                    oneof:{og}
                  </span>
                )}
              </span>
              <span className="code-proto-form__meta">
                {kind} #{field.tagNumber ?? field.tag_number}
                {field.comments ? ` · ${field.comments}` : ''}
              </span>
            </div>
            <ScalarFieldControl
              field={field}
              pathKey={pathKey}
              val={fieldVal}
              onChange={(nextVal) => updateField(field.name, nextVal, oneofSiblings)}
            />
            {errMsg && <div className="code-proto-form__error">{errMsg}</div>}
          </div>
        );
      })}
    </div>
  );
};

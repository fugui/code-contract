import { useEffect, useState } from 'react';

export function statefulExceptionPayload(enabled: boolean, reason: string, selected: number[], available: number[]) {
  if (!enabled) return {};
  if (!selected.length || selected.some((id) => !available.includes(id))) {
    throw new Error('请逐项勾选本次允许缺计划的条目');
  }
  if (!reason.trim()) throw new Error('请填写本次例外原因');
  return {
    allow_stateful_blind: true,
    stateful_blind_reason: reason.trim(),
    stateful_blind_item_ids: selected,
  };
}

// 切换环境、选择集合或重新打开弹窗时不沿用例外。
export function useStatefulException(
  scope: string,
  available: number[],
  draft = false,
  formatItemLabel?: (id: number) => string
) {
  const [enabled, setEnabled] = useState(false);
  const [reason, setReason] = useState('');
  const [selected, setSelected] = useState<number[]>([]);
  const membership = available.join(',');
  useEffect(() => {
    setEnabled(false);
    setReason('');
    setSelected([]);
  }, [scope, membership]);

  return {
    payload: () => statefulExceptionPayload(enabled, reason, selected, available),
    control: (
      <details className="code-form-item">
        <summary>有状态入口的单次例外</summary>
        <label>
          <input type="checkbox" checked={enabled} onChange={(e) => setEnabled(e.target.checked)} />
          {draft ? '缺计划的条目只存为草稿' : '仅本次允许缺少计划（验证超时分支）'}
        </label>
        {enabled && (
          <fieldset>
            <legend>仅勾选完全缺少计划的条目，部分计划仍须补齐</legend>
            {available.map((id) => (
              <label key={id} className="code-mr-sm">
                <input type="checkbox" checked={selected.includes(id)}
                  onChange={(e) => {
                    const checked = e.target.checked;
                    setSelected((prev) => checked ? [...prev, id] : prev.filter((item) => item !== id));
                  }} />
                {formatItemLabel ? formatItemLabel(id) : `ID:${id}`}
              </label>
            ))}
            {!available.length && <p role="status">暂无可选条目，请核实当前选择。</p>}
            <input className="code-input" required maxLength={128} value={reason}
              aria-label="本次例外原因" placeholder="填写原因，操作将记录审计，CI 不继承"
              onChange={(e) => setReason(e.target.value)} />
          </fieldset>
        )}
      </details>
    ),
  };
}

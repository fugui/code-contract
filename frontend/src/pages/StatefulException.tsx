import { useEffect, useState } from 'react';

// 切换目标、选择集合或重新打开弹窗时不沿用例外。
export function useStatefulException(scope: string, draft = false) {
  const [enabled, setEnabled] = useState(false);
  const [reason, setReason] = useState('');
  useEffect(() => {
    setEnabled(false);
    setReason('');
  }, [scope]);
  return {
    payload: enabled ? { allow_stateful_blind: true, stateful_blind_reason: reason.trim() } : {},
    control: (
      <details className="code-form-item">
        <summary>有状态入口的单次例外</summary>
        <label>
          <input type="checkbox" checked={enabled} onChange={(e) => setEnabled(e.target.checked)} />
          {draft ? '缺计划的条目只存为草稿' : '仅本次允许缺少计划（验证超时分支）'}
        </label>
        {enabled && <input className="code-input" required maxLength={160} value={reason}
          aria-label="本次例外原因" placeholder="填写原因，操作将记录审计，CI 不继承"
          onChange={(e) => setReason(e.target.value)} />}
      </details>
    ),
  };
}

import { useEffect, useState } from 'react';
import { useProductContext } from '../context/ProductContext';
import type { VersionList } from '../context/versionScope';
import { listVersions } from '../api/versions';

type Props = {
  label: string;
  placeholder: string;
  value?: number | null;
  activeOnly?: boolean;
  disabled?: boolean;
  onChange: (value?: number) => void;
};

// 任务目标与契约工作台的浏览版本相互独立。空值交由服务端按任务规则解析。
export function ContractVersionSelect({ label, placeholder, value, onChange, activeOnly, disabled }: Props) {
  const { activeProductId } = useProductContext();
  const [data, setData] = useState<VersionList>();
  const [error, setError] = useState('');
  useEffect(() => {
    setData(undefined);
    setError('');
    if (!activeProductId) return;
    const req = new AbortController();
    listVersions(activeProductId, req.signal).then((versions) => {
      if (!req.signal.aborted) setData(versions);
    }).catch(() => {
      if (!req.signal.aborted) setError('版本加载失败');
    });
    return () => req.abort();
  }, [activeProductId]);

  const items = (data?.items ?? []).filter((v) => v.product_id === activeProductId && (!activeOnly || v.status === 'ACTIVE'));
  const fallback = activeOnly && items.find((v) => v.is_default);
  return (
    <label className="cc-inline-tools">{label}
      <select aria-label={label} className="prod-switcher__select"
        value={value ?? ''} disabled={disabled || !data?.writable}
        onChange={(event) => onChange(Number(event.target.value) || undefined)}>
        <option value="">{placeholder}{fallback ? ' · ' + fallback.version_code : ''}</option>
        {value && !items.some((v) => v.id === value) && <option value={value}>版本 #{value}</option>}
        {items.map((v) => <option key={v.id} value={v.id}>
          {v.version_code} · {v.name}{v.status === 'ARCHIVED' ? '（归档）' : !v.published_at ? '（尚未发布）' : ''}
        </option>)}
      </select>
      {error && <span role="alert">{error}</span>}
    </label>
  );
}

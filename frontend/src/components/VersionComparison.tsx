import { useEffect, useState } from 'react';
import { compareVersions, type Comparison, type ContractChange } from '../api/versions';
import type { ProductVersion } from '../context/versionScope';

const changes = { ADDED: '新增', REMOVED: '删除', MODIFIED: '变更' };

function changeText(item: ContractChange) {
  return [
    changes[item.change], item.request_changed && '请求', item.response_changed && '响应',
    item.streaming_changed && '流式调用',
  ].filter(Boolean).join(' · ');
}

export function ComparisonResult({ data }: { data: Comparison }) {
  const byService = new Map<string, ContractChange[]>();
  for (const method of data.methods) {
    const rows = byService.get(method.service_name) ?? [];
    rows.push(method);
    byService.set(method.service_name, rows);
  }
  return (
    <section className="contract-version-diff">
      <p>基线 #{data.left.version_id} · <code>{data.left.fingerprint}</code></p>
      <p>目标 #{data.right.version_id} · <code>{data.right.fingerprint}</code></p>
      <h3>{data.services.length ? `涉及 ${data.services.length} 个服务、${data.methods.length} 个方法` : '服务和方法没有差异'}</h3>
      {data.services.map((service) => (
        <details key={service.service_name} open={data.services.length < 6}>
          <summary>{changes[service.change]} · {service.service_name}</summary>
          <ul>
            {byService.get(service.service_name)?.map((method) => (
              <li key={method.operation}><code>{method.operation}</code> · {changeText(method)}</li>
            ))}
          </ul>
        </details>
      ))}
    </section>
  );
}

export function VersionComparison({ current, items }: { current: ProductVersion; items: ProductVersion[] }) {
  const choices = items.filter((v) => v.product_id === current.product_id && v.id !== current.id);
  const [id, setId] = useState(0);
  const [result, setResult] = useState<Comparison>();
  const [error, setError] = useState('');
  const [refresh, setRefresh] = useState(0);
  const right = choices.find((v) => v.id === id);
  const available = Boolean(current.published_at && right?.published_at);

  useEffect(() => {
    if (!available) return;
    const req = new AbortController();
    compareVersions(current, id, req.signal).then((data) => {
      if (!req.signal.aborted && data.left.version_id === current.id && data.right.version_id === id) setResult(data);
    }).catch((err) => {
      if (!req.signal.aborted) setError((err as Error).message || '比较失败');
    });
    return () => req.abort();
  }, [current, available, id, refresh]);

  return (
    <div className="contract-version-form">
      <strong>基线 · {current.version_code} · {current.name}</strong>
      {!current.published_at ? <p>基线版本尚未发布。</p> : !choices.length ? <p>当前产品没有其他版本可供比较。</p> :
        <label>比较目标
          <select value={id} onChange={(event) => {
            setResult(undefined);
            setError('');
            setId(Number(event.target.value));
          }}>
            <option value={0}>选择另一个版本</option>
            {choices.map((version) => (
              <option key={version.id} value={version.id} disabled={!version.published_at}>
                {version.version_code} · {version.name}{!version.published_at && '（尚未发布）'}
              </option>
            ))}
          </select>
        </label>
      }
      {available && (error ? <div role="alert">{error}
        <button className="btn btn-secondary" onClick={() => { setError(''); setRefresh((n) => n + 1); }}>重试</button>
      </div> : result ? <ComparisonResult data={result} /> : <p role="status">正在比较…</p>)}
    </div>
  );
}

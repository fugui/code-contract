import { useEffect, useRef, useState } from 'react';
import { overrideApi, type CachePolicy, type InputRepo, type OverrideKind, type RepoOverride, type VersionPreview } from '../api/versions';
import { formatBranchPolicy, type ProductVersion } from '../context/versionScope';

export function overrideChange(id: number, kind: OverrideKind, name: string): RepoOverride {
  const platform_repo_id = id;
  if (kind === 'INHERIT') return { platform_repo_id, inherit: true };
  if (kind === 'EXCLUDE') return { platform_repo_id, enabled: false };
  return { platform_repo_id, enabled: true, ref_type: kind, branch_or_tag: name };
}

export function canCollect(preview: Pick<VersionPreview, 'blocking_count' | 'input_fingerprint'> | undefined, dirty: boolean) {
  return !dirty && !!preview?.input_fingerprint && preview.blocking_count === 0;
}

export function Resolution({ item }: { item: InputRepo }) {
  const source = item.branch_resolution_source;
  return (
    <div className="contract-version-resolution">
      {item.status === 'EXCLUDED' ? '排除' : source && { TARGET: '目标', FALLBACK: '回退', OVERRIDE: '覆写' }[source]}
      {item.attempts?.length ? <div>{item.attempts.join(' → ')}</div> : null}
      {item.resolved_commit && <div>{item.ref_type} {item.resolved_ref} · <code>{item.resolved_commit}</code></div>}
      {item.cache_source && <div>{item.cache_source} {item.commit_time}</div>}
      {item.reason && <div>{item.status === 'NO_LOCAL_CACHE' && '缺少本地缓存 · '}{item.reason}</div>}
    </div>
  );
}

type Props = { version: ProductVersion; editable: boolean; onSave: () => void };
export function VersionOverrides({ version, editable, onSave }: Props) {
  const [saved, setSaved] = useState<RepoOverride[]>([]);
  const [changes, setChanges] = useState<Record<number, RepoOverride>>({});
  const [policy, setPolicy] = useState<CachePolicy>('CACHE_ONLY');
  const [rows, setRows] = useState<InputRepo[]>([]);
  const [preview, setPreview] = useState<VersionPreview>();
  const [message, setMessage] = useState('');
  const [busy, setBusy] = useState(true);
  const [retry, setRetry] = useState(0);
  const controller = useRef<AbortController>();
  const { id, product_id } = version;
  useEffect(() => {
    const req = new AbortController();
    controller.current = req;
    const api = overrideApi({ id, product_id }, req.signal);
    setBusy(true);
    Promise.all([api.list(), api.preview('CACHE_ONLY', [])]).then(([list, p]) => {
      if (req.signal.aborted) return;
      setSaved(list.items);
      setRows(p.items);
      setPreview(p);
      setMessage('');
    }).catch((err: Error) => {
      if (!req.signal.aborted) setMessage(err.message);
    }).finally(() => {
      if (!req.signal.aborted) setBusy(false);
    });
    return () => req.abort();
  }, [id, product_id, retry]);

  const items = Object.values(changes);
  const dirty = items.length > 0;
  const branchChain = formatBranchPolicy(version.target_branch, version.fallback_branches);
  const run = async (action: 'save' | 'preview' | 'collect') => {
    const req = controller.current;
    if (!req || busy) return;
    const api = overrideApi(version, req.signal);
    setBusy(true);
    setMessage('');
    try {
      if (action === 'collect' && preview && canCollect(preview, dirty)) {
        const job = await api.collect(preview);
        if (!req.signal.aborted) {
          setMessage(`采集任务 #${job.id} · ${job.status}`);
          setPreview(undefined);
        }
        return;
      }
      if (action === 'save') {
        const result = await api.save(items);
        if (req.signal.aborted) return;
        setSaved(result.items);
        setChanges({});
        setPreview(undefined);
        onSave();
      }
      const result = await api.preview(policy, action === 'save' ? [] : items);
      if (!req.signal.aborted) {
        setRows(result.items);
        setPreview(result);
      }
    } catch (err) {
      if (!req.signal.aborted) {
        setMessage((err as Error).message);
        setPreview(undefined);
      }
    } finally {
      if (!req.signal.aborted) setBusy(false);
    }
  };

  return (
    <div className="contract-version-form">
      <p>目标与回退顺序为 {branchChain}。离线仅查本地引用，缺缓存时不能自动回退。固定 Tag 仅供诊断，不派发整改。</p>
      <div className="contract-version-actions">
        {editable && <label><input type="checkbox" disabled={busy} checked={policy === 'FETCH_MISSING'} onChange={(e) => {
          setPolicy(e.target.checked ? 'FETCH_MISSING' : 'CACHE_ONLY');
          setPreview(undefined);
        }} /> 联网核对远端</label>}
        <button type="button" className="btn btn-secondary" disabled={busy} onClick={() => rows.length ? run('preview') : setRetry(retry + 1)}>重新预览</button>
        {editable && <>
          <button type="button" className="btn btn-primary" disabled={busy || !dirty} onClick={() => run('save')}>保存覆写并预览（{items.length}）</button>
          <button type="button" className="btn btn-primary" disabled={busy || !canCollect(preview, dirty)} onClick={() => run('collect')}>按预览采集</button>
        </>}
      </div>
      <p role="status">{busy ? '正在处理…' : message} {dirty && '含未保存的覆写。'} {preview && `预计采集 ${preview.total_repos} 仓，阻断 ${preview.blocking_count} 仓。`}</p>
      {rows.map((row) => {
        const key = row.platform_repo_id;
        const item = changes[key] ?? saved.find((p) => p.platform_repo_id === key);
        const kind = !item || 'inherit' in item ? 'INHERIT' : item.enabled ? item.ref_type : 'EXCLUDE';
        const name = item && 'branch_or_tag' in item ? item.branch_or_tag : '';
        const update = (next: OverrideKind, value: string) => {
          setChanges({ ...changes, [key]: overrideChange(key, next, value) });
          setPreview(undefined);
        };
        return (
          <section key={key} className="contract-version-repo">
            <strong>{row.repo_name} · #{key}</strong>
            <div>
              <select aria-label={row.repo_name + ' 策略'} value={kind} disabled={busy || !editable}
                onChange={(e) => update(e.target.value as OverrideKind, name)}>
                <option value="INHERIT">继承版本</option><option value="EXCLUDE">排除</option>
                <option value="BRANCH">固定分支</option><option value="TAG">固定 Tag</option>
              </select>
              {(kind === 'BRANCH' || kind === 'TAG') && <input value={name} aria-label={row.repo_name + ' 引用'} disabled={busy || !editable} maxLength={255} placeholder="输入引用名称" onChange={(e) => update(kind, e.target.value)} />}
            </div>
            {preview && <Resolution item={row} />}
          </section>
        );
      })}
    </div>
  );
}

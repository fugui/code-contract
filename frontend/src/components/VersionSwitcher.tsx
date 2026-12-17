import React, { useEffect, useRef, useState } from 'react';
import { useScopeParams } from '../hooks/useModulePath';
import { useLocation } from 'react-router-dom';
import { Drawer, useConfirm } from '@code/common';
import { listVersions, saveVersion } from '../api/versions';
import { useProductContext } from '../context/ProductContext';
import { useModuleUser } from '../context/ModuleUserContext';
import { chooseVersion, formatBranchPolicy, versionParams, type ProductVersion, type VersionChange, type VersionList } from '../context/versionScope';
import { isContractPage } from '../context/poolStore';
import { useToast } from '../utils/toast';
import { VersionComparison } from './VersionComparison';
import { VersionOverrides } from './VersionOverrides';
import './VersionSwitcher.css';

interface FormProps {
  items: ProductVersion[];
  agents: VersionList['unbound_agents'];
  current?: ProductVersion;
  onSave: (input: VersionChange) => Promise<void>;
}

export function VersionForm({ items, agents, current, onSave }: FormProps) {
  const [copy, setCopy] = useState('');
  const [saving, setSaving] = useState(false);
  const source = items.find((item) => item.id === Number(copy));
  const archived = current?.status === 'ARCHIVED';
  const submit = async (event: React.FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    const values = new FormData(event.currentTarget);
    const input: VersionChange = {
      name: String(values.get('name')).trim(),
      ...(!current && { version_code: String(values.get('code')).trim() }),
      ...(source ? { copy_from_version_id: source.id } : {
        target_branch: String(values.get('target')).trim(),
        fallback_branches: String(values.get('fallback')).split(/[,，\n]/).map((s) => s.trim()).filter(Boolean),
      }),
      ...(values.has('default') && { is_default: true }),
      ...(current && { status: values.has('archived') ? 'ARCHIVED' : 'ACTIVE' }),
    };
    setSaving(true);
    try {
      await onSave(input);
    } finally {
      setSaving(false);
    }
  };

  return (
    <form className="contract-version-form" onSubmit={submit}>
      {!current && (
        <>
          <label>版本编码<input name="code" required maxLength={64} placeholder="DEV" /></label>
          <label>复制来源
            <select value={copy} onChange={(e) => setCopy(e.target.value)}>
              <option value="">手动配置</option>
              {items.map((item) => <option key={item.id} value={item.id}>{item.version_code} · {item.name}</option>)}
            </select>
          </label>
          <p>仅复制分支策略、单仓覆写和治理配置。新版本从空契约池开始，Agent 绑定保持不变。</p>
        </>
      )}
      <label>版本名称<input name="name" defaultValue={current?.name} required maxLength={128} /></label>
      {source ? (
        <p>分支策略为 <code>{formatBranchPolicy(source.target_branch, source.fallback_branches)}</code>。</p>
      ) : (
        <>
          <label>目标分支（留空则以 code-bench 各代码仓默认分支为准）<input name="target" defaultValue={current?.target_branch} placeholder="留空：跟随各仓默认分支；或填固定分支如 feature/x" /></label>
          <label>回退分支（按优先级用逗号分隔）
            <input name="fallback" defaultValue={current?.fallback_branches.join(', ')} placeholder="可选；末尾自动回退至各仓默认分支 → master → main" />
          </label>
          <p>解析顺序：目标分支 → 回退分支 → 各仓在 code-bench 的默认分支 → master → main（单仓覆写优先）。</p>
        </>
      )}
      {!current?.is_default && (
        <>
          <label><input type="checkbox" name="default" /> 设为默认版本</label>
          <p>切换后，未绑定版本的 Agent 将在后续任务中使用新的默认版本。当前可见的受影响 Agent 共 {agents.length} 台。</p>
          {agents.length > 0 && <ul>{agents.map((agent) => <li key={agent.id}>{agent.name}</li>)}</ul>}
          {current && <label><input name="archived" type="checkbox" defaultChecked={archived} /> 归档版本（仅可查看）</label>}
        </>
      )}
      <button className="btn btn-primary" type="submit" disabled={saving}>{saving ? '保存中…' : '保存版本'}</button>
    </form>
  );
}

function ProductVersions({ pid }: { pid: number }) {
  const { user } = useModuleUser();
  const toast = useToast();
  const confirmDialog = useConfirm();
  const [params, setParams] = useScopeParams();
  const { pathname, key: locationKey } = useLocation();
  const [data, setData] = useState<VersionList>();
  const [failed, setFailed] = useState(false);
  const [refresh, setRefresh] = useState(0);
  const [comparing, setComparing] = useState(false);
  const [showOverrides, setShowOverrides] = useState(false);
  const [mode, setMode] = useState<'new' | 'edit'>();
  const requestEpoch = useRef(0);
  useEffect(() => () => { requestEpoch.current++; }, [params]);
  const selected = chooseVersion(data?.items ?? [], pid, params);
  const current = mode === 'edit' ? selected : undefined;

  useEffect(() => {
    const request = new AbortController();
    listVersions(pid, request.signal).then((result) => {
      if (!request.signal.aborted) {
        setData(result);
        setFailed(false);
      }
    }).catch(() => {
      if (!request.signal.aborted) setFailed(true);
    });
    return () => request.abort();
  }, [pid, refresh]);

  useEffect(() => {
    if (selected && params.has('product_id') && !params.has('version_id')) {
      setParams(versionParams(params, selected), { replace: true });
    }
  }, [pathname, locationKey, params, setParams, selected]);

  if (failed) return <button type="button" className="btn btn-secondary" onClick={() => setRefresh(refresh + 1)}>重试加载版本</button>;
  if (!data) return null;
  const canEdit = Boolean(user?.is_super_admin || user?.is_module_admin);
  const save = async (input: VersionChange) => {
    const epoch = requestEpoch.current;
    if (input.is_default && !(await confirmDialog({
      title: '切换默认版本',
      content: `当前可见的 ${data.unbound_agents.length} 台未绑定 Agent 将在后续任务中使用该版本。运行中的任务继续使用原版本。`,
      confirmText: '确认切换',
    }))) return;
    try {
      if (epoch !== requestEpoch.current) return;
      const version = await saveVersion(pid, input, current?.id);
      if (epoch !== requestEpoch.current) return;
      setMode(undefined);
      setRefresh((n) => n + 1);
      setParams(versionParams(params, version));
      toast.success('版本配置已保存');
    } catch (error) {
      if (epoch === requestEpoch.current) toast.error((error as Error).message);
    }
  };

  return (
    <div className="prod-switcher">
      <select aria-label="契约版本" className="prod-switcher__select" value={selected?.id ?? ''} onChange={(e) => {
        const version = data.items.find((item) => item.id === Number(e.target.value));
        if (version) setParams(versionParams(params, version));
      }}>
        {!selected && <option value="" disabled>版本不可用，请选择</option>}
        {data.items.map((version) => (
          <option value={version.id} key={version.id}>
            {version.version_code} · {version.name}{version.is_default ? '（默认）' : version.status === 'ARCHIVED' ? '（归档）' : ''}
          </option>
        ))}
      </select>
      {selected && <>
        <button type="button" className="btn btn-secondary" onClick={() => setShowOverrides(true)}>分支预览</button>
        <Drawer open={showOverrides} title={`单仓覆写与预览 · ${selected.version_code}`} width="min(94vw, 940px)" onClose={() => setShowOverrides(false)}>
          {showOverrides && <VersionOverrides key={selected.id} version={selected} editable={!!canEdit && selected.status === 'ACTIVE'} onSave={() => setRefresh((n) => n + 1)} />}
        </Drawer>
      </>}
      {selected && <>
        <button type="button" className="btn btn-secondary" onClick={() => { setRefresh((n) => n + 1); setComparing(true); }}>比较版本</button>
        <Drawer open={comparing} title="比较当前发布的契约" width="min(92vw, 760px)" onClose={() => setComparing(false)}>
          {comparing && <VersionComparison current={selected} key={selected.id} items={data.items} />}
        </Drawer>
      </>}
      {canEdit && <>
        <button type="button" className="btn btn-secondary" disabled={!selected} onClick={() => setMode('edit')}>版本设置</button>
        <button type="button" className="btn btn-secondary" onClick={() => setMode('new')}>新建版本</button>
        <Drawer open={!!mode} onClose={() => setMode(undefined)} title={current ? `版本设置 · ${current.version_code}` : '新建契约版本'} width="min(92vw, 520px)">
          {mode && <VersionForm key={current?.id ?? 'new'} items={data.items} agents={data.unbound_agents} current={current} onSave={save} />}
        </Drawer>
      </>}
    </div>
  );
}

export function VersionSwitcher() {
  const { activeProductId } = useProductContext();
  const { pathname } = useLocation();
  if (!activeProductId || !isContractPage(pathname)) return null;
  return <ProductVersions key={activeProductId} pid={activeProductId} />;
}

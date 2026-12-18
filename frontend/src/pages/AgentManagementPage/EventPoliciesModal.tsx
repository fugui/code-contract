import { useEffect, useState } from 'react';
import { Modal } from '@code/common';
import { listAgentEventPolicies, setAgentEventPolicy } from '../../api/contract_event';
import type { Agent, AgentEventPolicy, EventPolicyMode } from '../../types';
import { useToast } from '../../utils/toast';

interface Props {
  open: boolean;
  onClose: () => void;
  agent: Agent | null;
  canManage: boolean;
}

const labels: Record<EventPolicyMode, string> = {
  OFF: '关闭',
  MANUAL: '仅手工重放',
  MANUAL_CI: '手工重放和 CI',
};

export function EventPoliciesModal({ open, onClose, agent, canManage }: Props) {
  const toast = useToast();
  const [rows, setRows] = useState<AgentEventPolicy[]>();
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState('');
  const id = agent?.id;
  useEffect(() => {
    if (!open || !id) return;
    let active = true;
    setRows(undefined);
    setError('');
    listAgentEventPolicies(id).then(({ items }) => {
      if (active) setRows(items);
    }).catch(err => {
      if (active) setError(err instanceof Error ? err.message : '无法加载端点策略');
    });
    return () => { active = false; };
  }, [open, id]);

  async function save(endpoint: string, mode: EventPolicyMode) {
    if (!id || !canManage) return;
    setSaving(true);
    try {
      const updated = await setAgentEventPolicy(id, endpoint, mode);
      setRows(prev => prev?.map(row => row.csg_endpoint === endpoint ? { ...row, ...updated } : row));
      toast.success(`${endpoint} 已设置为${labels[mode]}`);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '保存失败，请重新探活');
    } finally {
      setSaving(false);
    }
  }

  return (
    <Modal open={open} onClose={onClose} title={`事件注入策略 · ${agent?.name ?? ''}`} width="lg">
      <p>仅在隔离的测试租户开启。保存后对团队持续生效，关闭不会中断已下发任务。</p>
      {error || (!rows ? '正在加载…' : !rows.length && '请先挂载带 CSG 端点的目标进程并探活。')}
      {rows?.map(row => (
        <PolicyRow key={row.csg_endpoint} row={row} canManage={canManage} saving={saving} save={save} />
      ))}
    </Modal>
  );
}

export function PolicyRow({ row, canManage, saving, save }: {
  row: AgentEventPolicy;
  canManage: boolean;
  saving: boolean;
  save: (endpoint: string, mode: EventPolicyMode) => Promise<void>;
}) {
  const [mode, setMode] = useState(row.mode);
  return (
    <section className="code-anatomy-card code-mt-md">
      <div className="code-anatomy-card__header">
        <strong>{row.csg_endpoint}</strong>
        <span>绑定 UID {row.bound_tenant_uid ?? '未绑定'} · {labels[row.mode]}</span>
      </div>
      <div className="code-anatomy-card__body">
        <p>当前版本有效主题 · {row.topics.join('、') || '暂无'}</p>
        {canManage && <>
          <select aria-label={`${row.csg_endpoint} 事件注入`} value={mode} disabled={saving}
            onChange={e => setMode(e.target.value as EventPolicyMode)}>
            {Object.entries(labels).map(([key, label]) => <option key={key} value={key}>{label}</option>)}
          </select>
          <button type="button" className="code-btn code-btn--primary code-btn--xs"
            disabled={saving || (mode === 'OFF' && mode === row.mode)} onClick={() => void save(row.csg_endpoint, mode)}>
            {mode === row.mode && mode !== 'OFF' ? '重新核实并绑定租户' : '保存策略'}
          </button>
        </>}
      </div>
    </section>
  );
}

import React, { useCallback, useEffect, useState } from 'react';
import { Modal } from '@code/common';
import * as eventApi from '../../api/contract_event';
import type { Agent, ContractEventCapability, ContractEventInjectionGrant } from '../../types';
import { useToast } from '../../utils/toast';

export interface EventInjectionGrantsModalProps {
  open: boolean;
  onClose: () => void;
  agent: Agent | null;
  canManage: boolean;
}

export const EventInjectionGrantsModal: React.FC<EventInjectionGrantsModalProps> = ({
  open,
  onClose,
  agent,
  canManage,
}) => {
  const toast = useToast();
  const [cap, setCap] = useState<ContractEventCapability | null>(null);
  const [grants, setGrants] = useState<ContractEventInjectionGrant[]>([]);
  const [loading, setLoading] = useState(false);
  const [targetType, setTargetType] = useState<'GOLDEN_SUITE' | 'TASK_TEMPLATE' | 'SERVICE_CONTRACT'>('GOLDEN_SUITE');
  const [targetId, setTargetId] = useState('');
  const [planFingerprint, setPlanFingerprint] = useState('');
  const [ttlHours, setTtlHours] = useState(168);
  const [note, setNote] = useState('');
  const [submitting, setSubmitting] = useState(false);

  const loadData = useCallback(async () => {
    if (!agent?.id) return;
    setLoading(true);
    try {
      const [statusResp, grantsResp] = await Promise.all([
        eventApi.getAgentEventChannelStatus(agent.id).catch(() => null),
        eventApi.listAgentEventInjectionGrants(agent.id),
      ]);
      setCap(statusResp?.event_channel_capability ?? agent.event_channel_capability ?? null);
      setGrants(grantsResp.items || []);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '加载事件通道授权失败');
    } finally {
      setLoading(false);
    }
  }, [agent, toast]);

  useEffect(() => {
    if (open && agent?.id) {
      void loadData();
    }
  }, [open, agent, loadData]);

  const handleCreate = async () => {
    if (!agent?.id) return;
    setSubmitting(true);
    try {
      await eventApi.createAgentEventInjectionGrant(agent.id, {
        target_type: targetType,
        target_id: targetId.trim(),
        plan_fingerprint: planFingerprint.trim(),
        ttl_hours: ttlHours,
        note: note.trim(),
      });
      toast.success('已创建事件注入常设授权');
      setTargetId('');
      setPlanFingerprint('');
      setNote('');
      await loadData();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '创建常设授权失败');
    } finally {
      setSubmitting(false);
    }
  };

  const handleRevoke = async (grantId: string | number) => {
    if (!agent?.id) return;
    try {
      await eventApi.revokeAgentEventInjectionGrant(agent.id, grantId);
      toast.success('已撤销常设授权');
      await loadData();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '撤销常设授权失败');
    }
  };

  return (
    <Modal
      open={open}
      onClose={onClose}
      title={agent ? `事件通道就绪状态与常设授权 · ${agent.name} (${agent.scope})` : '事件通道授权管理'}
      width="lg"
      footer={
        <div className="code-modal-footer">
          <button type="button" className="code-btn code-btn--secondary" onClick={onClose}>
            关闭
          </button>
        </div>
      }
    >
      <div className="code-form" style={{ gap: '12px' }} data-testid="event-injection-grants-modal">
        <div className="code-anatomy-card">
          <div className="code-anatomy-card__header">
            <span className="code-anatomy-card__title">Agent 契约事件通道就绪状态</span>
          </div>
          <div className="code-anatomy-card__body" style={{ display: 'flex', gap: '12px', alignItems: 'center', flexWrap: 'wrap' }}>
            <span className={`code-badge ${cap?.probe_ready ? 'code-badge--success' : 'code-badge--warning'}`}>
              {`probe_ready: ${Boolean(cap?.probe_ready)}`}
            </span>
            <span className={`code-badge ${cap?.inject_ready ? 'code-badge--success' : 'code-badge--danger'}`}>
              {`inject_ready: ${Boolean(cap?.inject_ready)}`}
            </span>
            {cap?.mount_points && cap.mount_points.length > 0 && (
              <span className="code-font-mono code-text-xs">
                {`挂载点: ${cap.mount_points.join(', ')}`}
              </span>
            )}
            {cap?.detail && <span className="code-text-xs code-color-muted">{cap.detail}</span>}
          </div>
        </div>

        {canManage && (
          <div className="code-anatomy-card">
            <div className="code-anatomy-card__header">
              <span className="code-anatomy-card__title">授予带有效期常设授权 (供 F-27 CI 门禁与共享套件自动注入)</span>
            </div>
            <div className="code-anatomy-card__body" style={{ display: 'grid', gridTemplateColumns: '1fr 1fr 2fr 90px auto', gap: '8px', alignItems: 'end' }}>
              <div>
                <label className="code-form-label">目标类型</label>
                <select
                  className="code-select"
                  value={targetType}
                  onChange={(e) => setTargetType(e.target.value as 'GOLDEN_SUITE' | 'TASK_TEMPLATE' | 'SERVICE_CONTRACT')}
                >
                  <option value="GOLDEN_SUITE">GOLDEN_SUITE</option>
                  <option value="TASK_TEMPLATE">TASK_TEMPLATE</option>
                  <option value="SERVICE_CONTRACT">SERVICE_CONTRACT</option>
                </select>
              </div>
              <div>
                <label className="code-form-label">目标 ID</label>
                <input
                  type="text"
                  className="code-input"
                  value={targetId}
                  onChange={(e) => setTargetId(e.target.value)}
                  placeholder="例如套件 ID"
                />
              </div>
              <div>
                <label className="code-form-label">计划指纹 SHA-256</label>
                <input
                  type="text"
                  className="code-input"
                  value={planFingerprint}
                  onChange={(e) => setPlanFingerprint(e.target.value)}
                  placeholder="ComputeEventPlanFingerprint 摘要"
                />
              </div>
              <div>
                <label className="code-form-label">有效期(h)</label>
                <input
                  type="number"
                  className="code-input"
                  min={1}
                  value={ttlHours}
                  onChange={(e) => setTtlHours(Number(e.target.value) || 24)}
                />
              </div>
              <button
                type="button"
                className="code-btn code-btn--primary code-btn--sm"
                disabled={submitting || !targetId.trim() || !planFingerprint.trim()}
                onClick={() => void handleCreate()}
              >
                {submitting ? '授予中...' : '授予'}
              </button>
            </div>
          </div>
        )}

        <div>
          <div className="code-form-label">已授予的常设授权台账 ({grants.length})</div>
          {loading ? (
            <div className="code-empty-pane">加载中...</div>
          ) : grants.length === 0 ? (
            <div className="code-empty-pane">暂无常设授权记录（SHARED 环境默认禁用事件注入）。</div>
          ) : (
            <div className="code-table-wrapper">
              <table className="code-table code-table--compact">
                <thead>
                  <tr>
                    <th>目标</th>
                    <th>计划指纹</th>
                    <th>有效期至</th>
                    <th>状态</th>
                    <th>操作</th>
                  </tr>
                </thead>
                <tbody>
                  {grants.map((g) => {
                    const revoked = Boolean(g.revoked_at);
                    const expired = !revoked && new Date(g.expires_at).getTime() <= Date.now();
                    return (
                      <tr key={String(g.id)}>
                        <td className="code-font-mono">{`${g.target_type}:${g.target_id}`}</td>
                        <td className="code-font-mono">{g.plan_fingerprint.slice(0, 16)}...</td>
                        <td>{new Date(g.expires_at).toLocaleString()}</td>
                        <td>
                          <span
                            className={`code-badge ${
                              revoked || expired ? 'code-badge--secondary' : 'code-badge--success'
                            }`}
                          >
                            {revoked ? '已撤销' : expired ? '已过期' : '有效'}
                          </span>
                        </td>
                        <td>
                          {canManage && !revoked && (
                            <button
                              type="button"
                              className="code-btn code-btn--danger code-btn--xs"
                              onClick={() => void handleRevoke(g.id)}
                            >
                              撤销
                            </button>
                          )}
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          )}
        </div>
      </div>
    </Modal>
  );
};

export default EventInjectionGrantsModal;

import React, { useCallback, useEffect, useState } from 'react';
import { EmptyState, Modal } from '@code/common';
import { createInfraMock, deleteInfraMock, listInfraMocks, updateInfraMock } from '../../api/replay';
import { useToast } from '../../utils/toast';
import type { InfraMockFixtureDTO } from '../../types';

interface InfraMocksCardProps {
  isAdmin: boolean;
  loadingUser: boolean;
  activeProductId: number | null;
}

const EMPTY_FORM = {
  service_name: '',
  operation: '',
  status_code: '0',
  rsp_payload_json: '{}',
  description: '',
};

export const InfraMocksCard: React.FC<InfraMocksCardProps> = ({ isAdmin, loadingUser, activeProductId }) => {
  const { showToast } = useToast();
  const [infraMocks, setInfraMocks] = useState<InfraMockFixtureDTO[]>([]);
  const [loading, setLoading] = useState<boolean>(false);
  const [showCreateModal, setShowCreateModal] = useState<boolean>(false);
  const [creating, setCreating] = useState<boolean>(false);
  const [deleting, setDeleting] = useState<InfraMockFixtureDTO | null>(null);
  const [form, setForm] = useState(EMPTY_FORM);

  const refresh = useCallback(async () => {
    if (!isAdmin || typeof listInfraMocks !== 'function') return;
    setLoading(true);
    try {
      const res = await listInfraMocks();
      setInfraMocks(res.items ?? []);
    } catch {
      setInfraMocks([]);
    } finally {
      setLoading(false);
    }
  }, [isAdmin]);

  useEffect(() => {
    if (!loadingUser && isAdmin) {
      void refresh();
    }
  }, [loadingUser, isAdmin, activeProductId, refresh]);

  const handleCreate = async (e: React.FormEvent) => {
    e.preventDefault();
    let parsedPayload: Record<string, unknown> = {};
    try {
      const obj = JSON.parse(form.rsp_payload_json || '{}');
      if (obj && typeof obj === 'object' && !Array.isArray(obj)) {
        parsedPayload = obj as Record<string, unknown>;
      } else {
        showToast('响应体基准 JSON 必须为对象', 'error');
        return;
      }
    } catch {
      showToast('响应体基准 JSON 格式不合法', 'error');
      return;
    }

    setCreating(true);
    try {
      await createInfraMock({
        service_name: form.service_name.trim(),
        operation: form.operation.trim(),
        status_code: Number(form.status_code) || 0,
        rsp_payload_json: parsedPayload,
        enabled: true,
        description: form.description.trim(),
      });
      showToast('产品级公共兜底 Mock 已创建', 'success');
      setShowCreateModal(false);
      setForm(EMPTY_FORM);
      await refresh();
    } catch (err) {
      showToast(err instanceof Error ? err.message : '创建公共兜底 Mock 失败', 'error');
    } finally {
      setCreating(false);
    }
  };

  const handleToggle = async (item: InfraMockFixtureDTO) => {
    try {
      await updateInfraMock(item.id, { enabled: !item.enabled });
      showToast(!item.enabled ? `已启用 [${item.service_name}.${item.operation}]` : `已停用 [${item.service_name}.${item.operation}]`, 'success');
      await refresh();
    } catch (err) {
      showToast(err instanceof Error ? err.message : '切换兜底 Mock 状态失败', 'error');
    }
  };

  const handleConfirmDelete = async () => {
    if (!deleting) return;
    try {
      await deleteInfraMock(deleting.id);
      showToast(`已删除公共兜底 Mock [${deleting.service_name}.${deleting.operation}]`, 'success');
      setDeleting(null);
      await refresh();
    } catch (err) {
      showToast(err instanceof Error ? err.message : '删除公共兜底 Mock 失败', 'error');
    }
  };

  return (
    <>
      <div className="code-card code-mt-md" data-testid="admin-infra-mocks-section">
        <div
          className="code-card__header"
          style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: '12px' }}
        >
          <div>
            <h3 className="code-tpl-panel-title" style={{ margin: 0 }}>
              产品级基础设施公共兜底 Mock 库 (INFRA_FALLBACK_HIT)
            </h3>
            <p className="text-secondary" style={{ fontSize: '0.8125rem', margin: '4px 0 0' }}>
              当录制批次未命中专属 ScopedMock 或历史遗漏了通用同步基础设施依赖（如配置中心、鉴权、ID 生成器）时，可在重放时按产品级可复用应答兜底，避免 MOCK_MISS 且严禁透传真实下游。
            </p>
          </div>
          <button
            type="button"
            className="btn btn-primary btn-sm"
            data-testid="btn-open-create-infra-mock"
            onClick={() => setShowCreateModal(true)}
          >
            新增公共兜底 Mock
          </button>
        </div>
        <div className="code-card__body">
          {loading ? (
            <EmptyState compact title="正在加载产品公共兜底 Mock..." />
          ) : infraMocks.length === 0 ? (
            <EmptyState compact title="暂无公共兜底 Mock" description="可点击右上角新增或从已知录制帧补充产品级通用应答" />
          ) : (
            <div className="code-table-wrapper">
              <table className="code-table code-table--compact">
                <thead>
                  <tr>
                    <th>服务契约 (Service)</th>
                    <th>接口方法 (Operation)</th>
                    <th>返回码</th>
                    <th>说明</th>
                    <th>状态</th>
                    <th>操作</th>
                  </tr>
                </thead>
                <tbody>
                  {infraMocks.map((item) => (
                    <tr key={item.id}>
                      <td className="code-font-mono">{item.service_name}</td>
                      <td className="code-font-mono">{item.operation}</td>
                      <td className="code-font-mono">{item.status_code}</td>
                      <td>{item.description || '-'}</td>
                      <td>
                        <span className={`code-badge ${item.enabled ? 'code-badge--success' : 'code-badge--muted'}`}>
                          {item.enabled ? '已启用' : '已停用'}
                        </span>
                      </td>
                      <td style={{ display: 'flex', gap: '6px' }}>
                        <button type="button" className="btn btn-secondary btn-xs" onClick={() => void handleToggle(item)}>
                          {item.enabled ? '停用' : '启用'}
                        </button>
                        <button type="button" className="btn btn-danger btn-xs" onClick={() => setDeleting(item)}>
                          删除
                        </button>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </div>
      </div>

      <Modal open={showCreateModal} onClose={() => setShowCreateModal(false)} title="新增产品级公共兜底 Mock" width="md" footer={null}>
        <form data-testid="infra-mock-create-modal" onSubmit={(e) => void handleCreate(e)} style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
          <div className="code-form-item">
            <label className="code-form-label">服务契约名 (service_name):</label>
            <input type="text" className="code-input" required value={form.service_name} onChange={(e) => setForm({ ...form, service_name: e.target.value })} placeholder="如 GlobalConfigService-global" />
          </div>
          <div className="code-form-item">
            <label className="code-form-label">接口方法 (operation):</label>
            <input type="text" className="code-input" required value={form.operation} onChange={(e) => setForm({ ...form, operation: e.target.value })} placeholder="如 GetFeatureFlags" />
          </div>
          <div className="code-form-item">
            <label className="code-form-label">返回状态码 (status_code):</label>
            <input type="number" className="code-input" value={form.status_code} onChange={(e) => setForm({ ...form, status_code: e.target.value })} />
          </div>
          <div className="code-form-item">
            <label className="code-form-label">响应体基准 JSON (rsp_payload_json):</label>
            <textarea className="code-textarea code-font-mono" rows={4} value={form.rsp_payload_json} onChange={(e) => setForm({ ...form, rsp_payload_json: e.target.value })} />
          </div>
          <div className="code-form-item">
            <label className="code-form-label">说明:</label>
            <input type="text" className="code-input" value={form.description} onChange={(e) => setForm({ ...form, description: e.target.value })} />
          </div>
          <div style={{ display: 'flex', justifyContent: 'flex-end', gap: '8px' }}>
            <button type="button" className="btn btn-secondary" onClick={() => setShowCreateModal(false)} disabled={creating}>取消</button>
            <button type="submit" className="btn btn-primary" disabled={creating}>{creating ? '提交中...' : '保存兜底规则'}</button>
          </div>
        </form>
      </Modal>

      <Modal open={Boolean(deleting)} onClose={() => setDeleting(null)} title="确认删除公共兜底 Mock" width="sm" footer={null}>
        <div data-testid="infra-mock-delete-modal" style={{ padding: '8px 0' }}>
          <p style={{ fontSize: '0.875rem', marginBottom: 16 }}>
            确认删除 <code>{deleting?.service_name}.{deleting?.operation}</code> 吗？删除后重放将不再从该公共兜底规则命中应答。
          </p>
          <div style={{ display: 'flex', justifyContent: 'flex-end', gap: '8px' }}>
            <button type="button" className="btn btn-secondary" onClick={() => setDeleting(null)}>取消</button>
            <button type="button" className="btn btn-danger" onClick={() => void handleConfirmDelete()}>确认删除</button>
          </div>
        </div>
      </Modal>
    </>
  );
};

import React, { useState } from 'react';
import { AlertTriangle, Check, CheckCircle2, Copy, KeyRound, RefreshCw, Trash2 } from 'lucide-react';
import { Modal } from '@code/common';
import { apiRequest } from '../../api/client';
import { revokeRemediationToken, rotateRemediationToken } from '../../api/remediation';
import { useToast } from '../../utils/toast';
import type { CITokenRotateResponse } from '../../types';
import type { SecretStatusFlags } from './useAdminSettings';

interface MachineTokenCardsProps {
  loading: boolean;
  activeProductName?: string;
  secretFlags: SecretStatusFlags;
  setSecretFlags: React.Dispatch<React.SetStateAction<SecretStatusFlags>>;
}

export const MachineTokenCards: React.FC<MachineTokenCardsProps> = ({
  loading,
  activeProductName,
  secretFlags,
  setSecretFlags,
}) => {
  const { showToast } = useToast();

  const [ciState, setCiState] = useState({
    showRotate: false,
    showRevoke: false,
    rotating: false,
    revoking: false,
    token: null as string | null,
    copied: false,
  });

  const [remState, setRemState] = useState({
    showRotate: false,
    showRevoke: false,
    rotating: false,
    revoking: false,
    token: null as string | null,
    copied: false,
  });

  const handleRotateToken = async () => {
    setCiState((s) => ({ ...s, rotating: true }));
    try {
      const resp = await apiRequest<CITokenRotateResponse>('/admin/ci-token/rotate', {
        method: 'POST',
        bodyData: { description: 'GitLab/Jenkins CI Gate Token' },
      });
      setSecretFlags((prev) => ({ ...prev, ciTokenConfigured: true }));
      setCiState((s) => ({ ...s, token: resp.ci_token, showRotate: true }));
      showToast('CI 机器凭据已生成，请立即妥善保存', 'success');
    } catch (err) {
      showToast(err instanceof Error ? err.message : '生成 CI 凭据失败', 'error');
    } finally {
      setCiState((s) => ({ ...s, rotating: false }));
    }
  };

  const handleRevokeToken = async () => {
    setCiState((s) => ({ ...s, revoking: true }));
    try {
      await apiRequest<{ message: string }>('/admin/ci-token', { method: 'DELETE' });
      setSecretFlags((prev) => ({ ...prev, ciTokenConfigured: false }));
      setCiState((s) => ({ ...s, showRevoke: false }));
      showToast('CI 机器凭据已成功吊销', 'success');
    } catch (err) {
      showToast(err instanceof Error ? err.message : '吊销 CI 凭据失败', 'error');
    } finally {
      setCiState((s) => ({ ...s, revoking: false }));
    }
  };

  const handleCopyToken = async () => {
    if (!ciState.token) return;
    try {
      await navigator.clipboard.writeText(ciState.token);
      setCiState((s) => ({ ...s, copied: true }));
      showToast('Token 已复制到剪贴板', 'success');
      setTimeout(() => setCiState((s) => ({ ...s, copied: false })), 2000);
    } catch {
      showToast('复制失败，请手动选取复制', 'error');
    }
  };

  const handleRotateRemToken = async () => {
    setRemState((s) => ({ ...s, rotating: true }));
    try {
      const resp = await rotateRemediationToken('Proto Source Remediation Executor Token');
      setSecretFlags((prev) => ({
        ...prev,
        remTokenConfigured: true,
        remTokenHint: resp.token_hint || '',
      }));
      setRemState((s) => ({ ...s, token: resp.remediation_token, showRotate: true }));
      showToast('源码整改执行器凭据已生成，请立即妥善保存', 'success');
    } catch (err) {
      showToast(err instanceof Error ? err.message : '生成源码整改执行器凭据失败', 'error');
    } finally {
      setRemState((s) => ({ ...s, rotating: false }));
    }
  };

  const handleRevokeRemToken = async () => {
    setRemState((s) => ({ ...s, revoking: true }));
    try {
      await revokeRemediationToken();
      setSecretFlags((prev) => ({ ...prev, remTokenConfigured: false, remTokenHint: '' }));
      setRemState((s) => ({ ...s, showRevoke: false }));
      showToast('源码整改执行器凭据已成功吊销', 'success');
    } catch (err) {
      showToast(err instanceof Error ? err.message : '吊销源码整改执行器凭据失败', 'error');
    } finally {
      setRemState((s) => ({ ...s, revoking: false }));
    }
  };

  const handleCopyRemToken = async () => {
    if (!remState.token) return;
    try {
      await navigator.clipboard.writeText(remState.token);
      setRemState((s) => ({ ...s, copied: true }));
      showToast('源码整改执行器 Token 已复制到剪贴板', 'success');
      setTimeout(() => setRemState((s) => ({ ...s, copied: false })), 2000);
    } catch {
      showToast('复制失败，请手动选取复制', 'error');
    }
  };

  return (
    <>
      <div className="code-card code-tpl-panel" style={{ marginBottom: 20 }}>
        <div className="flex-between">
          <h2 className="code-tpl-panel-title">
            <KeyRound size={18} />
            <span>
              CI/CD 自动化门禁凭据
              {activeProductName ? `（作用于产品: ${activeProductName}）` : ''}
            </span>
          </h2>
          <div>
            {secretFlags.ciTokenConfigured ? (
              <span className="code-badge code-badge--success" style={{ display: 'inline-flex', alignItems: 'center', gap: 4 }}>
                <CheckCircle2 size={12} />
                <span>已配置 (ACTIVE)</span>
              </span>
            ) : (
              <span className="code-badge code-badge--secondary" style={{ display: 'inline-flex', alignItems: 'center', gap: 4 }}>
                <AlertTriangle size={12} />
                <span>未配置</span>
              </span>
            )}
          </div>
        </div>
        <p className="text-secondary" style={{ marginTop: 8, fontSize: '0.875rem', lineHeight: 1.6 }}>
          用于 GitLab CI、GitHub Actions 或 Jenkins 等自动化流水线调用质量门禁阻断接口（
          <code className="code-tpl-code-inline">POST /api/gates/evaluate</code>
          ）的专用高熵机器凭据。数据库仅持久化安全加盐 SHA-256 哈希，主控采用常量时间比较防范侧信道时序攻击。
        </p>
        <div style={{ display: 'flex', gap: 12, marginTop: 16 }}>
          <button
            type="button"
            className="btn btn-primary"
            onClick={() => void handleRotateToken()}
            disabled={loading || ciState.rotating}
            style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}
          >
            <RefreshCw size={14} className={ciState.rotating ? 'spin' : ''} />
            <span>{ciState.rotating ? '生成中...' : secretFlags.ciTokenConfigured ? '轮换 CI Token' : '生成 CI Token'}</span>
          </button>
          {secretFlags.ciTokenConfigured && (
            <button
              type="button"
              className="btn btn-danger"
              onClick={() => setCiState((s) => ({ ...s, showRevoke: true }))}
              disabled={loading || ciState.revoking}
              style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}
            >
              <Trash2 size={14} />
              <span>吊销凭据</span>
            </button>
          )}
        </div>
      </div>

      <div className="code-card code-tpl-panel" style={{ marginBottom: 20 }}>
        <div className="flex-between">
          <h2 className="code-tpl-panel-title">
            <KeyRound size={18} />
            <span>
              源码整改执行器凭据 (X-Remediation-Token)
              {activeProductName ? `（作用于产品: ${activeProductName}）` : ''}
            </span>
          </h2>
          <div>
            {secretFlags.remTokenConfigured ? (
              <span className="code-badge code-badge--success" style={{ display: 'inline-flex', alignItems: 'center', gap: 4 }}>
                <CheckCircle2 size={12} />
                <span>已配置 {secretFlags.remTokenHint ? `(${secretFlags.remTokenHint})` : '(ACTIVE)'}</span>
              </span>
            ) : (
              <span className="code-badge code-badge--secondary" style={{ display: 'inline-flex', alignItems: 'center', gap: 4 }}>
                <AlertTriangle size={12} />
                <span>未配置</span>
              </span>
            )}
          </div>
        </div>
        <p className="text-secondary" style={{ marginTop: 8, fontSize: '0.875rem', lineHeight: 1.6 }}>
          用于自动化修复执行器通过请求头 <code className="code-tpl-code-inline">X-Remediation-Token</code> 拉取已冻结确认单与回传执行报告的按产品隔离机器凭据，严禁在 URL Query 中传递。
        </p>
        <div style={{ display: 'flex', gap: 12, marginTop: 16 }}>
          <button
            type="button"
            className="btn btn-primary"
            onClick={() => void handleRotateRemToken()}
            disabled={loading || remState.rotating}
            style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}
          >
            <RefreshCw size={14} className={remState.rotating ? 'spin' : ''} />
            <span>{remState.rotating ? '生成中...' : secretFlags.remTokenConfigured ? '轮换执行器 Token' : '生成执行器 Token'}</span>
          </button>
          {secretFlags.remTokenConfigured && (
            <button
              type="button"
              className="btn btn-danger"
              onClick={() => setRemState((s) => ({ ...s, showRevoke: true }))}
              disabled={loading || remState.revoking}
              style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}
            >
              <Trash2 size={14} />
              <span>吊销执行器凭据</span>
            </button>
          )}
        </div>
      </div>

      <Modal
        open={ciState.showRotate}
        onClose={() => setCiState((s) => ({ ...s, showRotate: false, token: null }))}
        title="CI/CD 自动化门禁机器凭据"
        width="lg"
        footer={null}
      >
        <div style={{ padding: '8px 0' }}>
          <div
            style={{
              padding: '12px 16px',
              borderRadius: '6px',
              backgroundColor: 'var(--color-warning-subtle, rgba(234, 179, 8, 0.1))',
              border: '1px solid var(--color-warning, #eab308)',
              color: 'var(--color-warning-text, #ca8a04)',
              marginBottom: '16px',
              display: 'flex',
              alignItems: 'flex-start',
              gap: '8px',
              fontSize: '0.875rem',
            }}
          >
            <AlertTriangle size={18} style={{ flexShrink: 0, marginTop: 2 }} />
            <div>
              <strong>凭据仅展示一次，离开本页后将无法再次查看！</strong>
              <p style={{ margin: '4px 0 0 0', lineHeight: 1.5 }}>
                请立即复制并妥善保存至您的 CI/CD 流水线 Secret 变量（如 GitLab CI/CD Variables 中的{' '}
                <code className="code-tpl-code-inline">CONTRACT_CI_TOKEN</code>
                ）。流水线请求门禁时将其填入请求头{' '}
                <code className="code-tpl-code-inline">X-Contract-CI-Token</code>。
              </p>
            </div>
          </div>
          <div style={{ display: 'flex', gap: '8px', alignItems: 'center' }}>
            <input
              type="text"
              readOnly
              value={ciState.token || ''}
              className="code-input"
              style={{ fontFamily: 'monospace', fontSize: '0.875rem', flex: 1 }}
              aria-label="生成的 CI Token"
            />
            <button
              type="button"
              className="btn btn-secondary"
              onClick={() => void handleCopyToken()}
              style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}
            >
              {ciState.copied ? <Check size={14} /> : <Copy size={14} />}
              <span>{ciState.copied ? '已复制' : '复制'}</span>
            </button>
          </div>
          <div style={{ display: 'flex', justifyContent: 'flex-end', marginTop: 24 }}>
            <button
              type="button"
              className="btn btn-primary"
              onClick={() => setCiState((s) => ({ ...s, showRotate: false, token: null }))}
            >
              我已保存，关闭窗口
            </button>
          </div>
        </div>
      </Modal>

      <Modal
        open={ciState.showRevoke}
        onClose={() => setCiState((s) => ({ ...s, showRevoke: false }))}
        title="确认吊销 CI 门禁机器凭据"
        width="md"
        footer={null}
      >
        <div style={{ padding: '8px 0' }}>
          <div
            style={{
              padding: '12px 16px',
              borderRadius: '6px',
              backgroundColor: 'var(--color-danger-subtle, rgba(239, 68, 68, 0.1))',
              border: '1px solid var(--color-danger, #ef4444)',
              color: 'var(--color-danger-text, #b91c1c)',
              marginBottom: '16px',
              display: 'flex',
              alignItems: 'flex-start',
              gap: '8px',
              fontSize: '0.875rem',
            }}
          >
            <AlertTriangle size={18} style={{ flexShrink: 0, marginTop: 2 }} />
            <div>
              <strong>吊销凭据将导致所有依赖该 Token 的 CI/CD 流水线门禁中断！</strong>
              <p style={{ margin: '4px 0 0 0', lineHeight: 1.5 }}>
                吊销后，后续所有携带此凭据的门禁评估请求（
                <code className="code-tpl-code-inline">POST /api/gates/evaluate</code>
                ）将直接被 401 Unauthorized 阻断，直到重新生成并配置新的 CI Token。
              </p>
            </div>
          </div>
          <p style={{ fontSize: '0.875rem', color: 'var(--color-text-secondary)', marginBottom: 20 }}>
            您确定要立即吊销当前生效的 CI/CD 自动化门禁凭据吗？
          </p>
          <div style={{ display: 'flex', justifyContent: 'flex-end', gap: '8px' }}>
            <button type="button" className="btn btn-secondary" onClick={() => setCiState((s) => ({ ...s, showRevoke: false }))} disabled={ciState.revoking}>
              取消
            </button>
            <button type="button" className="btn btn-danger" onClick={() => void handleRevokeToken()} disabled={ciState.revoking}>
              {ciState.revoking ? '吊销中...' : '确认吊销'}
            </button>
          </div>
        </div>
      </Modal>

      <Modal
        open={remState.showRotate}
        onClose={() => setRemState((s) => ({ ...s, showRotate: false, token: null }))}
        title="源码整改执行器 Token 已生成（仅展示一次）"
        width="md"
        footer={null}
      >
        <div style={{ padding: '8px 0' }}>
          <p style={{ marginBottom: 12, lineHeight: 1.6 }}>
            请立即复制以下高熵凭据并通过 <code className="code-tpl-code-inline">X-Remediation-Token</code>{' '}
            请求头传入自动化修复脚本，关闭弹窗后服务端不再展示明文：
          </p>
          <div style={{ display: 'flex', gap: 8, alignItems: 'center', marginBottom: 16 }}>
            <code className="code-tpl-code-inline" style={{ flex: 1, padding: '8px 10px', wordBreak: 'break-all' }}>
              {remState.token}
            </code>
            <button type="button" className="btn btn-secondary" onClick={() => void handleCopyRemToken()}>
              {remState.copied ? <Check size={14} /> : <Copy size={14} />}
              <span>{remState.copied ? '已复制' : '复制'}</span>
            </button>
          </div>
          <div style={{ display: 'flex', justifyContent: 'flex-end' }}>
            <button type="button" className="btn btn-primary" onClick={() => setRemState((s) => ({ ...s, showRotate: false, token: null }))}>
              我已保存
            </button>
          </div>
        </div>
      </Modal>

      <Modal
        open={remState.showRevoke}
        onClose={() => setRemState((s) => ({ ...s, showRevoke: false }))}
        title="确认吊销源码整改执行器凭据"
        width="md"
        footer={null}
      >
        <div style={{ padding: '8px 0' }}>
          <p style={{ fontSize: '0.875rem', color: 'var(--color-text-secondary)', marginBottom: 20 }}>
            吊销后，当前产品依赖 <code className="code-tpl-code-inline">X-Remediation-Token</code>{' '}
            的自动化修复执行脚本将立即被 401 阻断，直到重新轮换新 Token。是否确认吊销？
          </p>
          <div style={{ display: 'flex', justifyContent: 'flex-end', gap: '8px' }}>
            <button type="button" className="btn btn-secondary" onClick={() => setRemState((s) => ({ ...s, showRevoke: false }))} disabled={remState.revoking}>
              取消
            </button>
            <button type="button" className="btn btn-danger" onClick={() => void handleRevokeRemToken()} disabled={remState.revoking}>
              {remState.revoking ? '吊销中...' : '确认吊销'}
            </button>
          </div>
        </div>
      </Modal>
    </>
  );
};

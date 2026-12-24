import React, { useCallback, useEffect, useState } from 'react';
import {
  AlertTriangle,
  Check,
  CheckCircle2,
  Copy,
  KeyRound,
  RefreshCw,
  Save,
  ShieldAlert,
  Trash2,
} from 'lucide-react';
import { EmptyState, Modal } from '@code/common';
import { useToast } from '../utils/toast';
import { ApiRequestError, apiRequest, apiRequestWithErrorPayload } from '../api/client';
import { getNoiseRulesConfig } from '../api/recording';
import { createInfraMock, deleteInfraMock, listInfraMocks, updateInfraMock } from '../api/replay';
import { revokeRemediationToken, rotateRemediationToken } from '../api/remediation';
import { ADMIN_ROLE } from '../constants';
import { useModuleUser } from '../context/ModuleUserContext';
import { useProductContext } from '../context/ProductContext';
import type {
  CITokenRotateResponse,
  InfraMockFixtureDTO,
  ModuleSettingItem,
  ModuleSettingsResponse,
  NoiseDependencyConflictDTO,
  NoiseRulesConfigDTO,
} from '../types';

interface DiscoverySettingSpec {
  key: string;
  label: string;
  defaultVal: string;
  kind: 'bool' | 'number';
  description: string;
}

const DISCOVERY_V2_SETTING_SPECS: DiscoverySettingSpec[] = [
  { key: 'discovery.enroll_batch_limit_shared', label: 'SHARED 单次纳管进程上限', defaultVal: '50', kind: 'number', description: '范围 1..200，防止全量误勾选超大批量纳管' },
  { key: 'discovery.reconcile_interval_sec', label: 'PhysicalReconciler 对账间隔 (秒)', defaultVal: '600', kind: 'number', description: '范围 60..86400，含 ±10% 随机抖动' },
  { key: 'discovery.stale_miss_threshold', label: '连续失联转 STALE 阈值', defaultVal: '3', kind: 'number', description: '范围 1..20，连续未观测次数阈值' },
  { key: 'discovery.stale_hours', label: '失联转 STALE 时长阈值 (小时)', defaultVal: '24', kind: 'number', description: '范围 1..720' },
  { key: 'discovery.retire_days', label: 'STALE 转 RETIRED 天数', defaultVal: '7', kind: 'number', description: '范围 1..90' },
  { key: 'discovery.gc_days', label: '全退役未认领资产 GC 天数', defaultVal: '30', kind: 'number', description: '范围 7..365（已认领服务与带 ignore_paths 服务永不 GC）' },
  { key: 'discovery.auto_downstreams', label: '自动并入常驻布防 connect4 下游', defaultVal: 'false', kind: 'bool', description: '缺省关闭，避免观测数据隐式修改探测范围' },
  { key: 'discovery.snapshot_retention_count', label: '非置顶快照 FIFO 保留数', defaultVal: '50', kind: 'number', description: '范围 10..200，按 (agent_id, csg_addr) 分组保留' },
  { key: 'discovery.snapshot_pin_limit', label: '单组置顶快照数量上限', defaultVal: '20', kind: 'number', description: '范围 5..50' },
];

export const AdminSettingsPage: React.FC = () => {
  const { user, loadingUser } = useModuleUser();
  const { activeProduct, activeProductId } = useProductContext();
  const { showToast } = useToast();

  const [settings, setSettings] = useState<ModuleSettingItem[]>([]);
  const [ciTokenConfigured, setCiTokenConfigured] = useState<boolean>(false);
  const [remTokenConfigured, setRemTokenConfigured] = useState<boolean>(false);
  const [remTokenHint, setRemTokenHint] = useState<string>('');
  const [llmKeyConfigured, setLlmKeyConfigured] = useState<boolean>(false);
  const [codeNotifierTokenConfigured, setCodeNotifierTokenConfigured] = useState<boolean>(false);
  const [smtpPasswordConfigured, setSmtpPasswordConfigured] = useState<boolean>(false);
  const [draftLlmApiKey, setDraftLlmApiKey] = useState<string>('');
  const [draftNotifierToken, setDraftNotifierToken] = useState<string>('');
  const [draftSmtpPassword, setDraftSmtpPassword] = useState<string>('');
  const [loading, setLoading] = useState<boolean>(true);
  const [saving, setSaving] = useState<boolean>(false);

  // CI Token 对话框与动作状态
  const [showRotateModal, setShowRotateModal] = useState<boolean>(false);
  const [showRevokeModal, setShowRevokeModal] = useState<boolean>(false);
  const [rotating, setRotating] = useState<boolean>(false);
  const [revoking, setRevoking] = useState<boolean>(false);
  const [newlyGeneratedToken, setNewlyGeneratedToken] = useState<string | null>(null);
  const [copied, setCopied] = useState<boolean>(false);

  // ADR-35 源码整改执行器 Token 对话框与动作状态
  const [showRemRotateModal, setShowRemRotateModal] = useState<boolean>(false);
  const [showRemRevokeModal, setShowRemRevokeModal] = useState<boolean>(false);
  const [remRotating, setRemRotating] = useState<boolean>(false);
  const [remRevoking, setRemRevoking] = useState<boolean>(false);
  const [newlyGeneratedRemToken, setNewlyGeneratedRemToken] = useState<string | null>(null);
  const [remCopied, setRemCopied] = useState<boolean>(false);

  const [noiseConfig, setNoiseConfig] = useState<NoiseRulesConfigDTO | null>(null);
  const [noiseConflicts, setNoiseConflicts] = useState<NoiseDependencyConflictDTO[]>([]);
  const [showNoiseConflictModal, setShowNoiseConflictModal] = useState<boolean>(false);

  // P2: 产品级基础设施公共兜底 Mock 库
  const [infraMocks, setInfraMocks] = useState<InfraMockFixtureDTO[]>([]);
  const [loadingInfraMocks, setLoadingInfraMocks] = useState<boolean>(false);
  const [showInfraMockModal, setShowInfraMockModal] = useState<boolean>(false);
  const [creatingInfraMock, setCreatingInfraMock] = useState<boolean>(false);
  const [deletingInfraMock, setDeletingInfraMock] = useState<InfraMockFixtureDTO | null>(null);
  const [infraMockForm, setInfraMockForm] = useState({
    service_name: '',
    operation: '',
    status_code: '0',
    rsp_payload_json: '{}',
    description: '',
  });

  const isAdmin = Boolean(user?.is_super_admin || user?.is_module_admin);

  const isInternalSecretKey = (key: string) => {
    const lower = key.trim().toLowerCase();
    return (
      lower === 'ci_gate_token_sha256' ||
      lower === 'discovery.v2_enabled' ||
      lower.endsWith('_enc') ||
      lower.endsWith('_sha256') ||
      lower.endsWith('_secret')
    );
  };

  const productNoiseRuleKey = activeProductId ? `product.${activeProductId}.noise_service_rules` : null;

  const securityManagedKeys = new Set([
    'outbound_trusted_cidrs',
    'noise_service_rules',
    ...(productNoiseRuleKey ? [productNoiseRuleKey] : []),
    'llm_enabled',
    'llm_base_url',
    'llm_model',
    'llm_timeout_ms',
    'code_notifier_enabled',
    'code_notifier_url',
    'smtp_host',
    'smtp_port',
    'smtp_username',
    'smtp_from',
    ...DISCOVERY_V2_SETTING_SPECS.map((s) => s.key),
  ]);

  const applySettingsResponse = useCallback((data: ModuleSettingsResponse) => {
    const raw = Array.isArray(data.settings) ? data.settings : [];
    setSettings(raw.filter((item) => !isInternalSecretKey(item.setting_key)));
    setCiTokenConfigured(Boolean(data.ci_token_configured));
    setRemTokenConfigured(Boolean(data.remediation_token_configured));
    setRemTokenHint(data.remediation_token_hint || '');
    setLlmKeyConfigured(Boolean(data.llm_key_configured));
    setCodeNotifierTokenConfigured(Boolean(data.code_notifier_token_configured));
    setSmtpPasswordConfigured(Boolean(data.smtp_password_configured));
  }, []);

  const loadSettings = useCallback(async () => {
    if (!isAdmin) {
      setLoading(false);
      return;
    }
    setLoading(true);
    try {
      const data = await apiRequest<ModuleSettingsResponse>('/admin/settings');
      applySettingsResponse(data);
      getNoiseRulesConfig()
        .then((cfg) => setNoiseConfig(cfg))
        .catch(() => {});
      if (typeof listInfraMocks === 'function') {
        setLoadingInfraMocks(true);
        listInfraMocks()
          .then((res) => setInfraMocks(res.items ?? []))
          .catch(() => setInfraMocks([]))
          .finally(() => setLoadingInfraMocks(false));
      }
    } catch (err) {
      const msg = err instanceof Error ? err.message : '读取模块参数失败';
      showToast(msg, 'error');
    } finally {
      setLoading(false);
    }
  }, [isAdmin, applySettingsResponse, showToast]);

  useEffect(() => {
    if (!loadingUser) {
      void loadSettings();
    }
  }, [loadingUser, loadSettings, activeProductId]);

  const getSettingVal = (key: string, fallback = '') =>
    settings.find((item) => item.setting_key === key)?.setting_val ?? fallback;

  const handleValueChange = (key: string, nextVal: string, defaultDesc = '') => {
    setSettings((prev) => {
      const exists = prev.some((item) => item.setting_key === key);
      if (!exists) {
        return [...prev, { setting_key: key, setting_val: nextVal, description: defaultDesc }];
      }
      return prev.map((item) => (item.setting_key === key ? { ...item, setting_val: nextVal } : item));
    });
  };

  const handleAppendNoisePreset = (rules: string[]) => {
    const existingLines = getSettingVal('noise_service_rules')
      .split(/[\n\r,]+/)
      .map((s) => s.trim())
      .filter((s) => s.length > 0 && !s.startsWith('#'));
    const seen = new Set(existingLines.map((s) => s.toLowerCase()));
    const merged = [...existingLines];
    rules.forEach((rule) => {
      const clean = rule.trim();
      if (clean && !seen.has(clean.toLowerCase())) {
        seen.add(clean.toLowerCase());
        merged.push(clean);
      }
    });
    handleValueChange(
      'noise_service_rules',
      merged.join('\n'),
      '全局低关注/噪音服务匹配规则（支持 * 通配与 Service:Operation）'
    );
  };

  const saveAllSettings = async (confirmDependencyConflict: boolean) => {
    setSaving(true);
    try {
      const itemsToSave: ModuleSettingItem[] = settings.filter((item) => !isInternalSecretKey(item.setting_key));
      if (draftLlmApiKey.trim() !== '') {
        itemsToSave.push({
          setting_key: 'llm_api_key',
          setting_val: draftLlmApiKey.trim(),
          description: 'LLM 接口鉴权密钥（服务端 AES-256-GCM 加密托管）',
        });
      }
      if (draftNotifierToken.trim() !== '') {
        itemsToSave.push({
          setting_key: 'code_notifier_token',
          setting_val: draftNotifierToken.trim(),
          description: '跨机 code-notifier API Token（服务端 AES-256-GCM 加密托管）',
        });
      }
      if (draftSmtpPassword.trim() !== '') {
        itemsToSave.push({
          setting_key: 'smtp_password',
          setting_val: draftSmtpPassword.trim(),
          description: 'SMTP 通知凭据（服务端 AES-256-GCM 加密托管）',
        });
      }

      const resp = await apiRequestWithErrorPayload<ModuleSettingsResponse>('/admin/settings', {
        method: 'PUT',
        body: JSON.stringify({
          items: itemsToSave,
          ...(confirmDependencyConflict ? { confirm_dependency_conflict: true } : {}),
        }),
      });
      applySettingsResponse(resp);
      setDraftLlmApiKey('');
      setDraftNotifierToken('');
      setDraftSmtpPassword('');
      setShowNoiseConflictModal(false);
      setNoiseConflicts([]);
      showToast('模块运行参数已保存并记入审计日志（敏感字段已 AES-GCM 加密与审计脱敏）', 'success');
    } catch (err) {
      if (err instanceof ApiRequestError && err.status === 409 && err.data && typeof err.data === 'object') {
        const payload = err.data as { code?: string; conflicts?: NoiseDependencyConflictDTO[] };
        if (payload.code === 'NOISE_RULE_DEPENDENCY_CONFLICT' && Array.isArray(payload.conflicts)) {
          setNoiseConflicts(payload.conflicts);
          setShowNoiseConflictModal(true);
          return;
        }
      }
      const msg = err instanceof Error ? err.message : '保存模块参数失败';
      showToast(msg, 'error');
    } finally {
      setSaving(false);
    }
  };

  const handleSaveAll = async (e: React.FormEvent) => {
    e.preventDefault();
    await saveAllSettings(false);
  };

  const refreshInfraMocks = async () => {
    if (typeof listInfraMocks !== 'function') return;
    setLoadingInfraMocks(true);
    try {
      const res = await listInfraMocks();
      setInfraMocks(res.items ?? []);
    } catch {
      // ignore refresh error
    } finally {
      setLoadingInfraMocks(false);
    }
  };

  const handleCreateInfraMock = async (e: React.FormEvent) => {
    e.preventDefault();
    let parsedPayload: Record<string, unknown> = {};
    try {
      const obj = JSON.parse(infraMockForm.rsp_payload_json || '{}');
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

    setCreatingInfraMock(true);
    try {
      await createInfraMock({
        service_name: infraMockForm.service_name.trim(),
        operation: infraMockForm.operation.trim(),
        status_code: Number(infraMockForm.status_code) || 0,
        rsp_payload_json: parsedPayload,
        enabled: true,
        description: infraMockForm.description.trim(),
      });
      showToast('产品级公共兜底 Mock 已创建', 'success');
      setShowInfraMockModal(false);
      setInfraMockForm({ service_name: '', operation: '', status_code: '0', rsp_payload_json: '{}', description: '' });
      await refreshInfraMocks();
    } catch (err) {
      showToast(err instanceof Error ? err.message : '创建公共兜底 Mock 失败', 'error');
    } finally {
      setCreatingInfraMock(false);
    }
  };

  const handleToggleInfraMock = async (item: InfraMockFixtureDTO) => {
    try {
      await updateInfraMock(item.id, { enabled: !item.enabled });
      showToast(!item.enabled ? `已启用 [${item.service_name}.${item.operation}]` : `已停用 [${item.service_name}.${item.operation}]`, 'success');
      await refreshInfraMocks();
    } catch (err) {
      showToast(err instanceof Error ? err.message : '切换兜底 Mock 状态失败', 'error');
    }
  };

  const handleConfirmDeleteInfraMock = async () => {
    if (!deletingInfraMock) return;
    try {
      await deleteInfraMock(deletingInfraMock.id);
      showToast(`已删除公共兜底 Mock [${deletingInfraMock.service_name}.${deletingInfraMock.operation}]`, 'success');
      setDeletingInfraMock(null);
      await refreshInfraMocks();
    } catch (err) {
      showToast(err instanceof Error ? err.message : '删除公共兜底 Mock 失败', 'error');
    }
  };

  const handleRotateToken = async () => {
    setRotating(true);
    try {
      const resp = await apiRequest<CITokenRotateResponse>('/admin/ci-token/rotate', {
        method: 'POST',
        bodyData: { description: 'GitLab/Jenkins CI Gate Token' },
      });
      setNewlyGeneratedToken(resp.ci_token);
      setCiTokenConfigured(true);
      setShowRotateModal(true);
      showToast('CI 机器凭据已生成，请立即妥善保存', 'success');
    } catch (err) {
      const msg = err instanceof Error ? err.message : '生成 CI 凭据失败';
      showToast(msg, 'error');
    } finally {
      setRotating(false);
    }
  };

  const handleRevokeToken = async () => {
    setRevoking(true);
    try {
      await apiRequest<{ message: string }>('/admin/ci-token', {
        method: 'DELETE',
      });
      setCiTokenConfigured(false);
      setShowRevokeModal(false);
      showToast('CI 机器凭据已成功吊销', 'success');
    } catch (err) {
      const msg = err instanceof Error ? err.message : '吊销 CI 凭据失败';
      showToast(msg, 'error');
    } finally {
      setRevoking(false);
    }
  };

  const handleCopyToken = async () => {
    if (!newlyGeneratedToken) return;
    try {
      await navigator.clipboard.writeText(newlyGeneratedToken);
      setCopied(true);
      showToast('Token 已复制到剪贴板', 'success');
      setTimeout(() => setCopied(false), 2000);
    } catch {
      showToast('复制失败，请手动选取复制', 'error');
    }
  };

  const handleRotateRemToken = async () => {
    setRemRotating(true);
    try {
      const resp = await rotateRemediationToken('Proto Source Remediation Executor Token');
      setNewlyGeneratedRemToken(resp.remediation_token);
      setRemTokenConfigured(true);
      setRemTokenHint(resp.token_hint || '');
      setShowRemRotateModal(true);
      showToast('源码整改执行器凭据已生成，请立即妥善保存', 'success');
    } catch (err) {
      const msg = err instanceof Error ? err.message : '生成源码整改执行器凭据失败';
      showToast(msg, 'error');
    } finally {
      setRemRotating(false);
    }
  };

  const handleRevokeRemToken = async () => {
    setRemRevoking(true);
    try {
      await revokeRemediationToken();
      setRemTokenConfigured(false);
      setRemTokenHint('');
      setShowRemRevokeModal(false);
      showToast('源码整改执行器凭据已成功吊销', 'success');
    } catch (err) {
      const msg = err instanceof Error ? err.message : '吊销源码整改执行器凭据失败';
      showToast(msg, 'error');
    } finally {
      setRemRevoking(false);
    }
  };

  const handleCopyRemToken = async () => {
    if (!newlyGeneratedRemToken) return;
    try {
      await navigator.clipboard.writeText(newlyGeneratedRemToken);
      setRemCopied(true);
      showToast('源码整改执行器 Token 已复制到剪贴板', 'success');
      setTimeout(() => setRemCopied(false), 2000);
    } catch {
      showToast('复制失败，请手动选取复制', 'error');
    }
  };

  if (!loadingUser && !isAdmin) {
    return (
      <div className="code-tpl-workspace">
        <div className="code-card code-tpl-panel code-page-main-card code-page-state">
          <EmptyState
            type="permission"
            title="需要模块管理员权限"
            description={`当前页面受 RBAC 角色守卫保护，仅具备 super_admin 或 ${ADMIN_ROLE} 角色的成员可访问（后端路由同步挂载 RequireAdmin 拦截）。`}
          />
        </div>
      </div>
    );
  }

  return (
    <div className="code-tpl-workspace">
      <div className="code-tpl-page-header">
        <div>
          <h1 className="code-tpl-page-title">模块参数配置</h1>
          <p className="code-tpl-page-subtitle">
            模块治理与质量门禁配置：管理系统运行时动态参数以及 CI/CD 自动化流水线阻断门禁机器凭据。
          </p>
        </div>
      </div>

      {/* 卡片 1: CI/CD 自动化门禁凭据治理 */}
      <div className="code-card code-tpl-panel" style={{ marginBottom: 20 }}>
        <div className="flex-between">
          <h2 className="code-tpl-panel-title">
            <KeyRound size={18} />
            <span>
              CI/CD 自动化门禁凭据
              {activeProduct ? `（作用于产品: ${activeProduct.name}）` : ''}
            </span>
          </h2>
          <div>
            {ciTokenConfigured ? (
              <span
                className="code-badge code-badge--success"
                style={{ display: 'inline-flex', alignItems: 'center', gap: 4 }}
              >
                <CheckCircle2 size={12} />
                <span>已配置 (ACTIVE)</span>
              </span>
            ) : (
              <span
                className="code-badge code-badge--secondary"
                style={{ display: 'inline-flex', alignItems: 'center', gap: 4 }}
              >
                <AlertTriangle size={12} />
                <span>未配置</span>
              </span>
            )}
          </div>
        </div>

        <p className="text-secondary" style={{ marginTop: 8, fontSize: '0.875rem', lineHeight: 1.6 }}>
          用于 GitLab CI、GitHub Actions 或 Jenkins 等自动化流水线调用质量门禁阻断接口（
          <code className="code-tpl-code-inline">POST /api/gates/evaluate</code>
          ）的专用高熵机器凭据。数据库仅持久化安全加盐 SHA-256
          哈希，主控采用常量时间比较防范侧信道时序攻击。
        </p>

        <div style={{ display: 'flex', gap: 12, marginTop: 16 }}>
          <button
            type="button"
            className="btn btn-primary"
            onClick={() => void handleRotateToken()}
            disabled={loading || rotating}
            style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}
          >
            <RefreshCw size={14} className={rotating ? 'spin' : ''} />
            <span>{rotating ? '生成中...' : ciTokenConfigured ? '轮换 CI Token' : '生成 CI Token'}</span>
          </button>
          {ciTokenConfigured && (
            <button
              type="button"
              className="btn btn-danger"
              onClick={() => setShowRevokeModal(true)}
              disabled={loading || revoking}
              style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}
            >
              <Trash2 size={14} />
              <span>吊销凭据</span>
            </button>
          )}
        </div>
      </div>

      {/* 卡片 1.5: ADR-35 源码整改自动化执行器凭据 (X-Remediation-Token) */}
      <div className="code-card code-tpl-panel" style={{ marginBottom: 20 }}>
        <div className="flex-between">
          <h2 className="code-tpl-panel-title">
            <KeyRound size={18} />
            <span>
              源码整改执行器凭据 (X-Remediation-Token)
              {activeProduct ? `（作用于产品: ${activeProduct.name}）` : ''}
            </span>
          </h2>
          <div>
            {remTokenConfigured ? (
              <span
                className="code-badge code-badge--success"
                style={{ display: 'inline-flex', alignItems: 'center', gap: 4 }}
              >
                <CheckCircle2 size={12} />
                <span>已配置 {remTokenHint ? `(${remTokenHint})` : '(ACTIVE)'}</span>
              </span>
            ) : (
              <span
                className="code-badge code-badge--secondary"
                style={{ display: 'inline-flex', alignItems: 'center', gap: 4 }}
              >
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
            disabled={loading || remRotating}
            style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}
          >
            <RefreshCw size={14} className={remRotating ? 'spin' : ''} />
            <span>
              {remRotating ? '生成中...' : remTokenConfigured ? '轮换执行器 Token' : '生成执行器 Token'}
            </span>
          </button>
          {remTokenConfigured && (
            <button
              type="button"
              className="btn btn-danger"
              onClick={() => setShowRemRevokeModal(true)}
              disabled={loading || remRevoking}
              style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}
            >
              <Trash2 size={14} />
              <span>吊销执行器凭据</span>
            </button>
          )}
        </div>
      </div>

      {/* 卡片 2: 安全出向白名单、3s 熔断 LLM 与加密凭据托管 (CONTRACT_CRYPTO_KEY AES-256-GCM) */}
      <form className="code-card code-tpl-panel" onSubmit={(e) => void handleSaveAll(e)}>
        <div className="flex-between">
          <div>
            <h2 className="code-tpl-panel-title">
              <ShieldAlert size={18} />
              <span>出向 SSRF 白名单、LLM 与运行时参数治理</span>
            </h2>
            <p className="text-secondary">
              云元数据（169.254.0.0/16、100.100.100.200/32）及链路本地地址永久硬阻断；跨机 GitLab / LLM / code-notifier 私网地址需加入白名单方可拨号。敏感凭据仅加密落库与脱敏审计，界面永不回显明文或密文。
            </p>
          </div>
          <button type="submit" className="btn btn-primary" disabled={loading || saving}>
            <Save size={15} />
            <span>{saving ? '保存中...' : '保存全部修改'}</span>
          </button>
        </div>

        <div className="admin-sec-grid">
          <div className="admin-sec-field admin-sec-field--full">
            <div className="admin-sec-field__head">
              <code className="code-tpl-code-inline">outbound_trusted_cidrs</code>
              <span className="text-secondary">支持逗号分隔 CIDR 网段、单 IP 或 host:port（最高 4096 字符）</span>
            </div>
            <textarea
              className="code-input admin-trusted-cidrs-textarea"
              aria-label="outbound_trusted_cidrs"
              placeholder="例如：192.168.56.0/24, 10.20.0.0/16, gitlab.corp.local:8443"
              value={getSettingVal('outbound_trusted_cidrs')}
              onChange={(e) =>
                handleValueChange('outbound_trusted_cidrs', e.target.value, '出向 SSRF 受信网段白名单')
              }
            />
          </div>

          <div className="admin-sec-field">
            <div className="admin-sec-field__head">
              <code className="code-tpl-code-inline">llm_enabled</code>
              <span className="text-secondary">启用 3s 超时熔断 LLM 辅助识别</span>
            </div>
            <select
              className="code-select"
              aria-label="llm_enabled"
              value={getSettingVal('llm_enabled', 'false')}
              onChange={(e) => handleValueChange('llm_enabled', e.target.value, '是否启用 LLM 辅助词根识别')}
            >
              <option value="false">false（仅本地规则与词库）</option>
              <option value="true">true（开启并受 SafeDialer 保护）</option>
            </select>
          </div>

          <div className="admin-sec-field">
            <div className="admin-sec-field__head">
              <code className="code-tpl-code-inline">llm_base_url</code>
              <span className="text-secondary">OpenAI 兼容接口地址</span>
            </div>
            <input
              type="text"
              className="code-input"
              aria-label="llm_base_url"
              placeholder="https://llm.example.com/v1"
              value={getSettingVal('llm_base_url')}
              onChange={(e) => handleValueChange('llm_base_url', e.target.value, 'OpenAI 兼容 LLM Base URL')}
            />
          </div>

          <div className="admin-sec-field">
            <div className="admin-sec-field__head">
              <code className="code-tpl-code-inline">llm_model</code>
              <span className="text-secondary">推理模型标识</span>
            </div>
            <input
              type="text"
              className="code-input"
              aria-label="llm_model"
              placeholder="gpt-4o-mini"
              value={getSettingVal('llm_model', 'gpt-4o-mini')}
              onChange={(e) => handleValueChange('llm_model', e.target.value, 'LLM 模型名称')}
            />
          </div>

          <div className="admin-sec-field">
            <div className="admin-sec-field__head">
              <code className="code-tpl-code-inline">llm_timeout_ms</code>
              <span className="text-secondary">单次调用硬超时 (100~3000ms)</span>
            </div>
            <input
              type="text"
              className="code-input"
              aria-label="llm_timeout_ms"
              value={getSettingVal('llm_timeout_ms', '3000')}
              onChange={(e) => handleValueChange('llm_timeout_ms', e.target.value, 'LLM 超时毫秒数')}
            />
          </div>

          <div className="admin-sec-field">
            <div className="admin-sec-field__head">
              <code className="code-tpl-code-inline">llm_api_key</code>
              <span className={`code-badge ${llmKeyConfigured ? 'code-badge-success' : 'code-badge-neutral'}`}>
                {llmKeyConfigured ? '已加密托管' : '未配置'}
              </span>
            </div>
            <input
              type="password"
              autoComplete="new-password"
              className="code-input"
              aria-label="llm_api_key"
              placeholder={llmKeyConfigured ? '已加密托管（留空保留当前密钥）' : '输入明文密钥，服务端 AES-GCM 加密落库'}
              value={draftLlmApiKey}
              onChange={(e) => setDraftLlmApiKey(e.target.value)}
            />
          </div>

          <div className="admin-sec-field">
            <div className="admin-sec-field__head">
              <code className="code-tpl-code-inline">code_notifier_enabled</code>
              <span className="text-secondary">启用跨机 LAN code-notifier 异步外发</span>
            </div>
            <select
              className="code-select"
              aria-label="code_notifier_enabled"
              value={getSettingVal('code_notifier_enabled', 'false')}
              onChange={(e) =>
                handleValueChange('code_notifier_enabled', e.target.value, '是否启用跨机 code-notifier HTTP 外发')
              }
            >
              <option value="false">false（仅站内通知或走 SMTP）</option>
              <option value="true">true（优先走 code-notifier）</option>
            </select>
          </div>

          <div className="admin-sec-field">
            <div className="admin-sec-field__head">
              <code className="code-tpl-code-inline">code_notifier_url</code>
              <span className="text-secondary">LAN 通知网关服务基址</span>
            </div>
            <input
              type="text"
              className="code-input"
              aria-label="code_notifier_url"
              placeholder="http://192.168.56.10:8088"
              value={getSettingVal('code_notifier_url')}
              onChange={(e) =>
                handleValueChange('code_notifier_url', e.target.value, '跨机 code-notifier 基础 URL')
              }
            />
          </div>

          <div className="admin-sec-field">
            <div className="admin-sec-field__head">
              <code className="code-tpl-code-inline">code_notifier_token</code>
              <span
                className={`code-badge ${codeNotifierTokenConfigured ? 'code-badge-success' : 'code-badge-neutral'}`}
              >
                {codeNotifierTokenConfigured ? '已加密托管' : '未配置'}
              </span>
            </div>
            <input
              type="password"
              autoComplete="new-password"
              className="code-input"
              aria-label="code_notifier_token"
              placeholder={
                codeNotifierTokenConfigured ? '已加密托管（留空保留当前凭据）' : '输入 code-notifier 认证 Token'
              }
              value={draftNotifierToken}
              onChange={(e) => setDraftNotifierToken(e.target.value)}
            />
          </div>

          <div className="admin-sec-field">
            <div className="admin-sec-field__head">
              <code className="code-tpl-code-inline">smtp_host</code>
              <span className="text-secondary">SMTP 服务器域名或内网 IP</span>
            </div>
            <input
              type="text"
              className="code-input"
              aria-label="smtp_host"
              placeholder="smtp.corp.local"
              value={getSettingVal('smtp_host')}
              onChange={(e) => handleValueChange('smtp_host', e.target.value, 'SMTP 邮件服务器主机地址')}
            />
          </div>

          <div className="admin-sec-field">
            <div className="admin-sec-field__head">
              <code className="code-tpl-code-inline">smtp_port</code>
              <span className="text-secondary">SMTP 服务端口（常见 25 / 465 / 587）</span>
            </div>
            <input
              type="text"
              className="code-input"
              aria-label="smtp_port"
              placeholder="587"
              value={getSettingVal('smtp_port', '587')}
              onChange={(e) => handleValueChange('smtp_port', e.target.value, 'SMTP 服务端口')}
            />
          </div>

          <div className="admin-sec-field">
            <div className="admin-sec-field__head">
              <code className="code-tpl-code-inline">smtp_username</code>
              <span className="text-secondary">SMTP 认证账号</span>
            </div>
            <input
              type="text"
              className="code-input"
              aria-label="smtp_username"
              placeholder="noreply@corp.local"
              value={getSettingVal('smtp_username')}
              onChange={(e) => handleValueChange('smtp_username', e.target.value, 'SMTP 认证用户名')}
            />
          </div>

          <div className="admin-sec-field">
            <div className="admin-sec-field__head">
              <code className="code-tpl-code-inline">smtp_from</code>
              <span className="text-secondary">默认发件人显示邮箱</span>
            </div>
            <input
              type="text"
              className="code-input"
              aria-label="smtp_from"
              placeholder="code-contract@corp.local"
              value={getSettingVal('smtp_from')}
              onChange={(e) => handleValueChange('smtp_from', e.target.value, 'SMTP 发件人地址')}
            />
          </div>

          <div className="admin-sec-field">
            <div className="admin-sec-field__head">
              <code className="code-tpl-code-inline">smtp_password</code>
              <span className={`code-badge ${smtpPasswordConfigured ? 'code-badge-success' : 'code-badge-neutral'}`}>
                {smtpPasswordConfigured ? '已加密托管' : '未配置'}
              </span>
            </div>
            <input
              type="password"
              autoComplete="new-password"
              className="code-input"
              aria-label="smtp_password"
              placeholder={smtpPasswordConfigured ? '已加密托管（留空保留当前密码）' : '输入 SMTP 发件密码'}
              value={draftSmtpPassword}
              onChange={(e) => setDraftSmtpPassword(e.target.value)}
            />
          </div>
        </div>

        <h3 className="code-tpl-panel-title code-mt-md">
          <span>现网发现与物理资产 (Discovery V2)</span>
        </h3>
        <div className="admin-sec-grid" data-testid="admin-discovery-v2-settings">
          {DISCOVERY_V2_SETTING_SPECS.map((spec) => (
            <div key={spec.key} className="admin-sec-field">
              <div className="admin-sec-field__head">
                <code className="code-tpl-code-inline">{spec.key}</code>
                <span className="text-secondary">{spec.label}</span>
              </div>
              {spec.kind === 'bool' ? (
                <select
                  className="code-select"
                  aria-label={spec.key}
                  value={getSettingVal(spec.key, spec.defaultVal)}
                  onChange={(e) => handleValueChange(spec.key, e.target.value, spec.description)}
                >
                  <option value="false">false（关闭）</option>
                  <option value="true">true（开启）</option>
                </select>
              ) : (
                <input
                  type="text"
                  className="code-input"
                  aria-label={spec.key}
                  value={getSettingVal(spec.key, spec.defaultVal)}
                  onChange={(e) => handleValueChange(spec.key, e.target.value, spec.description)}
                />
              )}
            </div>
          ))}
        </div>

        <h3 className="code-tpl-panel-title code-mt-md">
          <span>低关注 / 噪音服务全局过滤规则 (ADR-25)</span>
        </h3>
        <div className="admin-sec-grid" data-testid="admin-noise-rules-section">
          <div className="admin-sec-field admin-sec-field--full">
            <div className="admin-sec-field__head">
              <code className="code-tpl-code-inline">noise_service_rules</code>
              <span className="text-secondary">
                平台基线全局规则：每行一条规则，支持 <code>*</code> 通配与 <code>Service:Operation</code> 粒度（默认留空以防误伤业务；与服务台账标记取并集，当前台账已标记 {noiseConfig?.marked_services?.length ?? 0} 个服务）
              </span>
            </div>
            <div style={{ display: 'flex', flexWrap: 'wrap', gap: '8px', marginBottom: '8px' }}>
              {(noiseConfig?.preset_templates ?? [
                { id: 'logging', name: '日志类服务', description: '', rules: ['*LogService*', '*Logger*'] },
                { id: 'monitoring', name: '监控与指标上报', description: '', rules: ['*MonitorService*', '*Metrics*', '*Telemetry*'] },
                { id: 'heartbeat', name: '心跳与探活', description: '', rules: ['*Heartbeat*', '*:Ping', '*:HealthCheck'] },
              ]).map((tpl) => (
                <button
                  key={tpl.id}
                  type="button"
                  className="btn btn-secondary btn-xs"
                  data-testid={`btn-noise-preset-${tpl.id}`}
                  onClick={() => handleAppendNoisePreset(tpl.rules)}
                  title={tpl.description || tpl.rules.join(', ')}
                >
                  + 一键填入{tpl.name} ({tpl.rules.join(', ')})
                </button>
              ))}
            </div>
            <textarea
              className="code-input admin-trusted-cidrs-textarea"
              aria-label="noise_service_rules"
              placeholder={'例如：\n*LogService*\n*MonitorService*\ndophi.infra.Heartbeat:Ping'}
              value={getSettingVal('noise_service_rules')}
              onChange={(e) =>
                handleValueChange(
                  'noise_service_rules',
                  e.target.value,
                  '全局低关注/噪音服务匹配规则（支持 * 通配与 Service:Operation）'
                )
              }
            />
          </div>
          {productNoiseRuleKey && (
            <div className="admin-sec-field admin-sec-field--full" data-testid="admin-product-noise-rules">
              <div className="admin-sec-field__head">
                <code className="code-tpl-code-inline">{productNoiseRuleKey}</code>
                <span className="text-secondary">
                  当前产品专属噪音过滤规则（与上方平台基线规则取并集生效：{activeProduct?.name || `Product #${activeProductId}`}）
                </span>
              </div>
              <textarea
                className="code-input admin-trusted-cidrs-textarea"
                aria-label={productNoiseRuleKey}
                placeholder={'仅作用于当前产品的噪音服务过滤规则（每行一条）...'}
                value={getSettingVal(productNoiseRuleKey)}
                onChange={(e) =>
                  handleValueChange(
                    productNoiseRuleKey,
                    e.target.value,
                    `产品 #${activeProductId} 专属噪音服务过滤规则`
                  )
                }
              />
            </div>
          )}
        </div>

        <h3 className="code-tpl-panel-title code-mt-md">
          <span>运行时动态配置项</span>
        </h3>

        {loading ? (
          <EmptyState compact title="正在读取模块配置..." />
        ) : (
          <div className="code-tpl-setting-list">
            {(settings ?? [])
              .filter((item) => !isInternalSecretKey(item.setting_key) && !securityManagedKeys.has(item.setting_key))
              .map((item) => (
                <div key={item.setting_key} className="code-tpl-setting-row">
                  <div className="code-tpl-setting-meta">
                    <div>
                      <code className="code-tpl-code-inline">{item.setting_key}</code>
                    </div>
                    <span className="text-secondary">{item.description || '模块运行参数'}</span>
                  </div>
                  <input
                    type="text"
                    className="code-input code-tpl-setting-input"
                    value={item.setting_val}
                    onChange={(e) => handleValueChange(item.setting_key, e.target.value)}
                    aria-label={item.setting_key}
                  />
                </div>
              ))}
          </div>
        )}
      </form>

      {/* P2: 产品级基础设施公共兜底 Mock 库 */}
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
            onClick={() => setShowInfraMockModal(true)}
          >
            新增公共兜底 Mock
          </button>
        </div>
        <div className="code-card__body">
          {loadingInfraMocks ? (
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
                        <button
                          type="button"
                          className="btn btn-secondary btn-xs"
                          onClick={() => void handleToggleInfraMock(item)}
                        >
                          {item.enabled ? '停用' : '启用'}
                        </button>
                        <button
                          type="button"
                          className="btn btn-danger btn-xs"
                          onClick={() => setDeletingInfraMock(item)}
                        >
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

      {/* 对话框 0: 噪音规则静态依赖冲突二次确认 */}
      <Modal
        open={showNoiseConflictModal}
        onClose={() => setShowNoiseConflictModal(false)}
        title="检测到静态依赖冲突"
        width="md"
        footer={null}
      >
        <div data-testid="noise-conflict-confirm-modal" style={{ padding: '8px 0' }}>
          <p style={{ fontSize: '0.875rem', marginBottom: 12 }}>
            以下噪音过滤规则命中了当前产品架构拓扑中的活跃静态服务依赖；若录制期被过滤，重放时对应同步调用将缺少桩数据而触发 MOCK_MISS：
          </p>
          <ul style={{ fontSize: '0.8125rem', paddingLeft: 18, marginBottom: 16 }}>
            {noiseConflicts.map((c, idx) => (
              <li key={idx}>
                规则 <code>{c.rule}</code> 命中服务 <code>{c.service_name}</code>（{c.consumer_count} 个上游静态依赖）
              </li>
            ))}
          </ul>
          <div style={{ display: 'flex', justifyContent: 'flex-end', gap: '8px' }}>
            <button
              type="button"
              className="btn btn-secondary"
              onClick={() => setShowNoiseConflictModal(false)}
              disabled={saving}
            >
              返回修改
            </button>
            <button
              type="button"
              className="btn btn-danger"
              data-testid="btn-confirm-noise-conflict"
              onClick={() => void saveAllSettings(true)}
              disabled={saving}
            >
              {saving ? '强制保存中...' : '确认仍写入规则'}
            </button>
          </div>
        </div>
      </Modal>

      {/* 新增产品级公共兜底 Mock 对话框 */}
      <Modal
        open={showInfraMockModal}
        onClose={() => setShowInfraMockModal(false)}
        title="新增产品级公共兜底 Mock"
        width="md"
        footer={null}
      >
        <form data-testid="infra-mock-create-modal" onSubmit={(e) => void handleCreateInfraMock(e)} style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
          <div className="code-form-item">
            <label className="code-form-label">服务契约名 (service_name):</label>
            <input
              type="text"
              className="code-input"
              required
              value={infraMockForm.service_name}
              onChange={(e) => setInfraMockForm({ ...infraMockForm, service_name: e.target.value })}
              placeholder="如 GlobalConfigService-global"
            />
          </div>
          <div className="code-form-item">
            <label className="code-form-label">接口方法 (operation):</label>
            <input
              type="text"
              className="code-input"
              required
              value={infraMockForm.operation}
              onChange={(e) => setInfraMockForm({ ...infraMockForm, operation: e.target.value })}
              placeholder="如 GetFeatureFlags"
            />
          </div>
          <div className="code-form-item">
            <label className="code-form-label">返回状态码 (status_code):</label>
            <input
              type="number"
              className="code-input"
              value={infraMockForm.status_code}
              onChange={(e) => setInfraMockForm({ ...infraMockForm, status_code: e.target.value })}
            />
          </div>
          <div className="code-form-item">
            <label className="code-form-label">响应体基准 JSON (rsp_payload_json):</label>
            <textarea
              className="code-textarea code-font-mono"
              rows={4}
              value={infraMockForm.rsp_payload_json}
              onChange={(e) => setInfraMockForm({ ...infraMockForm, rsp_payload_json: e.target.value })}
            />
          </div>
          <div className="code-form-item">
            <label className="code-form-label">说明:</label>
            <input
              type="text"
              className="code-input"
              value={infraMockForm.description}
              onChange={(e) => setInfraMockForm({ ...infraMockForm, description: e.target.value })}
            />
          </div>
          <div style={{ display: 'flex', justifyContent: 'flex-end', gap: '8px' }}>
            <button type="button" className="btn btn-secondary" onClick={() => setShowInfraMockModal(false)} disabled={creatingInfraMock}>
              取消
            </button>
            <button type="submit" className="btn btn-primary" disabled={creatingInfraMock}>
              {creatingInfraMock ? '提交中...' : '保存兜底规则'}
            </button>
          </div>
        </form>
      </Modal>

      {/* 删除公共兜底 Mock 确认对话框 */}
      <Modal
        open={Boolean(deletingInfraMock)}
        onClose={() => setDeletingInfraMock(null)}
        title="确认删除公共兜底 Mock"
        width="sm"
        footer={null}
      >
        <div data-testid="infra-mock-delete-modal" style={{ padding: '8px 0' }}>
          <p style={{ fontSize: '0.875rem', marginBottom: 16 }}>
            确认删除 <code>{deletingInfraMock?.service_name}.{deletingInfraMock?.operation}</code> 吗？删除后重放将不再从该公共兜底规则命中应答。
          </p>
          <div style={{ display: 'flex', justifyContent: 'flex-end', gap: '8px' }}>
            <button type="button" className="btn btn-secondary" onClick={() => setDeletingInfraMock(null)}>
              取消
            </button>
            <button type="button" className="btn btn-danger" onClick={() => void handleConfirmDeleteInfraMock()}>
              确认删除
            </button>
          </div>
        </div>
      </Modal>

      {/* 对话框 1: 生成/轮换 CI Token 成功后展示 */}
      <Modal
        open={showRotateModal}
        onClose={() => {
          setShowRotateModal(false);
          setNewlyGeneratedToken(null);
        }}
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
              value={newlyGeneratedToken || ''}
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
              {copied ? <Check size={14} /> : <Copy size={14} />}
              <span>{copied ? '已复制' : '复制'}</span>
            </button>
          </div>

          <div style={{ display: 'flex', justifyContent: 'flex-end', marginTop: 24 }}>
            <button
              type="button"
              className="btn btn-primary"
              onClick={() => {
                setShowRotateModal(false);
                setNewlyGeneratedToken(null);
              }}
            >
              我已保存，关闭窗口
            </button>
          </div>
        </div>
      </Modal>

      {/* 对话框 2: 吊销 CI Token 确认 */}
      <Modal
        open={showRevokeModal}
        onClose={() => setShowRevokeModal(false)}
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
            <button
              type="button"
              className="btn btn-secondary"
              onClick={() => setShowRevokeModal(false)}
              disabled={revoking}
            >
              取消
            </button>
            <button
              type="button"
              className="btn btn-danger"
              onClick={() => void handleRevokeToken()}
              disabled={revoking}
            >
              {revoking ? '吊销中...' : '确认吊销'}
            </button>
          </div>
        </div>
      </Modal>

      {/* 对话框 3: 一次性展示新生成的源码整改执行器 Token */}
      <Modal
        open={showRemRotateModal}
        onClose={() => {
          setShowRemRotateModal(false);
          setNewlyGeneratedRemToken(null);
        }}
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
            <code
              className="code-tpl-code-inline"
              style={{ flex: 1, padding: '8px 10px', wordBreak: 'break-all' }}
            >
              {newlyGeneratedRemToken}
            </code>
            <button type="button" className="btn btn-secondary" onClick={() => void handleCopyRemToken()}>
              {remCopied ? <Check size={14} /> : <Copy size={14} />}
              <span>{remCopied ? '已复制' : '复制'}</span>
            </button>
          </div>
          <div style={{ display: 'flex', justifyContent: 'flex-end' }}>
            <button
              type="button"
              className="btn btn-primary"
              onClick={() => {
                setShowRemRotateModal(false);
                setNewlyGeneratedRemToken(null);
              }}
            >
              我已保存
            </button>
          </div>
        </div>
      </Modal>

      {/* 对话框 4: 吊销源码整改执行器 Token 确认 */}
      <Modal
        open={showRemRevokeModal}
        onClose={() => setShowRemRevokeModal(false)}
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
            <button
              type="button"
              className="btn btn-secondary"
              onClick={() => setShowRemRevokeModal(false)}
              disabled={remRevoking}
            >
              取消
            </button>
            <button
              type="button"
              className="btn btn-danger"
              onClick={() => void handleRevokeRemToken()}
              disabled={remRevoking}
            >
              {remRevoking ? '吊销中...' : '确认吊销'}
            </button>
          </div>
        </div>
      </Modal>
    </div>
  );
};

export default AdminSettingsPage;
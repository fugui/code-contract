import { useCallback, useEffect, useMemo, useState } from 'react';
import { ApiRequestError, apiRequest, apiRequestWithErrorPayload } from '../../api/client';
import { getNoiseRulesConfig } from '../../api/recording';
import { useToast } from '../../utils/toast';
import type {
  ModuleSettingItem,
  ModuleSettingsResponse,
  NoiseDependencyConflictDTO,
  NoiseRulesConfigDTO,
} from '../../types';

export interface DiscoverySettingSpec {
  key: string;
  label: string;
  defaultVal: string;
  kind: 'bool' | 'number';
  description: string;
}

export const DISCOVERY_V2_SETTING_SPECS: DiscoverySettingSpec[] = [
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

export function isInternalSecretKey(key: string): boolean {
  const lower = key.trim().toLowerCase();
  return (
    lower === 'ci_gate_token_sha256' ||
    lower === 'discovery.v2_enabled' ||
    lower.endsWith('_enc') ||
    lower.endsWith('_sha256') ||
    lower.endsWith('_secret')
  );
}

export interface SecretStatusFlags {
  ciTokenConfigured: boolean;
  remTokenConfigured: boolean;
  remTokenHint: string;
  llmKeyConfigured: boolean;
  codeNotifierTokenConfigured: boolean;
  smtpPasswordConfigured: boolean;
}

export interface SecretDrafts {
  llmApiKey: string;
  notifierToken: string;
  smtpPassword: string;
}

export function useAdminSettings(isAdmin: boolean, loadingUser: boolean, activeProductId: number | null) {
  const { showToast } = useToast();
  const [settings, setSettings] = useState<ModuleSettingItem[]>([]);
  const [secretFlags, setSecretFlags] = useState<SecretStatusFlags>({
    ciTokenConfigured: false,
    remTokenConfigured: false,
    remTokenHint: '',
    llmKeyConfigured: false,
    codeNotifierTokenConfigured: false,
    smtpPasswordConfigured: false,
  });
  const [secretDrafts, setSecretDrafts] = useState<SecretDrafts>({
    llmApiKey: '',
    notifierToken: '',
    smtpPassword: '',
  });
  const [loading, setLoading] = useState<boolean>(true);
  const [saving, setSaving] = useState<boolean>(false);
  const [noiseConfig, setNoiseConfig] = useState<NoiseRulesConfigDTO | null>(null);
  const [noiseConflicts, setNoiseConflicts] = useState<NoiseDependencyConflictDTO[]>([]);
  const [showNoiseConflictModal, setShowNoiseConflictModal] = useState<boolean>(false);

  const productNoiseRuleKey = activeProductId ? `product.${activeProductId}.noise_service_rules` : null;

  const securityManagedKeys = useMemo(
    () =>
      new Set([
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
      ]),
    [productNoiseRuleKey]
  );

  const applySettingsResponse = useCallback((data: ModuleSettingsResponse) => {
    const raw = Array.isArray(data.settings) ? data.settings : [];
    setSettings(raw.filter((item) => !isInternalSecretKey(item.setting_key)));
    setSecretFlags({
      ciTokenConfigured: Boolean(data.ci_token_configured),
      remTokenConfigured: Boolean(data.remediation_token_configured),
      remTokenHint: data.remediation_token_hint || '',
      llmKeyConfigured: Boolean(data.llm_key_configured),
      codeNotifierTokenConfigured: Boolean(data.code_notifier_token_configured),
      smtpPasswordConfigured: Boolean(data.smtp_password_configured),
    });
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

  const getSettingVal = useCallback(
    (key: string, fallback = '') => settings.find((item) => item.setting_key === key)?.setting_val ?? fallback,
    [settings]
  );

  const handleValueChange = useCallback((key: string, nextVal: string, defaultDesc = '') => {
    setSettings((prev) => {
      const exists = prev.some((item) => item.setting_key === key);
      if (!exists) {
        return [...prev, { setting_key: key, setting_val: nextVal, description: defaultDesc }];
      }
      return prev.map((item) => (item.setting_key === key ? { ...item, setting_val: nextVal } : item));
    });
  }, []);

  const handleAppendNoisePreset = useCallback(
    (rules: string[]) => {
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
    },
    [getSettingVal, handleValueChange]
  );

  const saveAllSettings = useCallback(
    async (confirmDependencyConflict: boolean) => {
      setSaving(true);
      try {
        const itemsToSave: ModuleSettingItem[] = settings.filter((item) => !isInternalSecretKey(item.setting_key));
        if (secretDrafts.llmApiKey.trim() !== '') {
          itemsToSave.push({
            setting_key: 'llm_api_key',
            setting_val: secretDrafts.llmApiKey.trim(),
            description: 'LLM 接口鉴权密钥（服务端 AES-256-GCM 加密托管）',
          });
        }
        if (secretDrafts.notifierToken.trim() !== '') {
          itemsToSave.push({
            setting_key: 'code_notifier_token',
            setting_val: secretDrafts.notifierToken.trim(),
            description: '跨机 code-notifier API Token（服务端 AES-256-GCM 加密托管）',
          });
        }
        if (secretDrafts.smtpPassword.trim() !== '') {
          itemsToSave.push({
            setting_key: 'smtp_password',
            setting_val: secretDrafts.smtpPassword.trim(),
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
        setSecretDrafts({ llmApiKey: '', notifierToken: '', smtpPassword: '' });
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
    },
    [settings, secretDrafts, applySettingsResponse, showToast]
  );

  return {
    settings,
    secretFlags,
    setSecretFlags,
    secretDrafts,
    setSecretDrafts,
    loading,
    saving,
    noiseConfig,
    noiseConflicts,
    showNoiseConflictModal,
    setShowNoiseConflictModal,
    productNoiseRuleKey,
    securityManagedKeys,
    getSettingVal,
    handleValueChange,
    handleAppendNoisePreset,
    saveAllSettings,
  };
}

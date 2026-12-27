import React from 'react';
import { Save, ShieldAlert } from 'lucide-react';
import { EmptyState, Modal } from '@code/common';
import type { ModuleSettingItem, NoiseDependencyConflictDTO, NoiseRulesConfigDTO } from '../../types';
import {
  DISCOVERY_V2_SETTING_SPECS,
  isInternalSecretKey,
  type SecretDrafts,
  type SecretStatusFlags,
} from './useAdminSettings';

interface RuntimeSettingsFormProps {
  settings: ModuleSettingItem[];
  secretFlags: SecretStatusFlags;
  secretDrafts: SecretDrafts;
  setSecretDrafts: React.Dispatch<React.SetStateAction<SecretDrafts>>;
  loading: boolean;
  saving: boolean;
  noiseConfig: NoiseRulesConfigDTO | null;
  noiseConflicts: NoiseDependencyConflictDTO[];
  showNoiseConflictModal: boolean;
  setShowNoiseConflictModal: (v: boolean) => void;
  productNoiseRuleKey: string | null;
  activeProductName?: string;
  activeProductId: number | null;
  securityManagedKeys: Set<string>;
  getSettingVal: (key: string, fallback?: string) => string;
  handleValueChange: (key: string, nextVal: string, defaultDesc?: string) => void;
  handleAppendNoisePreset: (rules: string[]) => void;
  saveAllSettings: (confirmDependencyConflict: boolean) => Promise<void>;
}

export const RuntimeSettingsForm: React.FC<RuntimeSettingsFormProps> = ({
  settings,
  secretFlags,
  secretDrafts,
  setSecretDrafts,
  loading,
  saving,
  noiseConfig,
  noiseConflicts,
  showNoiseConflictModal,
  setShowNoiseConflictModal,
  productNoiseRuleKey,
  activeProductName,
  activeProductId,
  securityManagedKeys,
  getSettingVal,
  handleValueChange,
  handleAppendNoisePreset,
  saveAllSettings,
}) => {
  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    await saveAllSettings(false);
  };

  return (
    <>
      <form className="code-card code-tpl-panel" onSubmit={(e) => void handleSubmit(e)}>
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
              onChange={(e) => handleValueChange('outbound_trusted_cidrs', e.target.value, '出向 SSRF 受信网段白名单')}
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
              <span className={`code-badge ${secretFlags.llmKeyConfigured ? 'code-badge-success' : 'code-badge-neutral'}`}>
                {secretFlags.llmKeyConfigured ? '已加密托管' : '未配置'}
              </span>
            </div>
            <input
              type="password"
              autoComplete="new-password"
              className="code-input"
              aria-label="llm_api_key"
              placeholder={secretFlags.llmKeyConfigured ? '已加密托管（留空保留当前密钥）' : '输入明文密钥，服务端 AES-GCM 加密落库'}
              value={secretDrafts.llmApiKey}
              onChange={(e) => setSecretDrafts((prev) => ({ ...prev, llmApiKey: e.target.value }))}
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
              onChange={(e) => handleValueChange('code_notifier_enabled', e.target.value, '是否启用跨机 code-notifier HTTP 外发')}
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
              onChange={(e) => handleValueChange('code_notifier_url', e.target.value, '跨机 code-notifier 基础 URL')}
            />
          </div>

          <div className="admin-sec-field">
            <div className="admin-sec-field__head">
              <code className="code-tpl-code-inline">code_notifier_token</code>
              <span className={`code-badge ${secretFlags.codeNotifierTokenConfigured ? 'code-badge-success' : 'code-badge-neutral'}`}>
                {secretFlags.codeNotifierTokenConfigured ? '已加密托管' : '未配置'}
              </span>
            </div>
            <input
              type="password"
              autoComplete="new-password"
              className="code-input"
              aria-label="code_notifier_token"
              placeholder={secretFlags.codeNotifierTokenConfigured ? '已加密托管（留空保留当前凭据）' : '输入 code-notifier 认证 Token'}
              value={secretDrafts.notifierToken}
              onChange={(e) => setSecretDrafts((prev) => ({ ...prev, notifierToken: e.target.value }))}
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
              <span className={`code-badge ${secretFlags.smtpPasswordConfigured ? 'code-badge-success' : 'code-badge-neutral'}`}>
                {secretFlags.smtpPasswordConfigured ? '已加密托管' : '未配置'}
              </span>
            </div>
            <input
              type="password"
              autoComplete="new-password"
              className="code-input"
              aria-label="smtp_password"
              placeholder={secretFlags.smtpPasswordConfigured ? '已加密托管（留空保留当前密码）' : '输入 SMTP 发件密码'}
              value={secretDrafts.smtpPassword}
              onChange={(e) => setSecretDrafts((prev) => ({ ...prev, smtpPassword: e.target.value }))}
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
                  当前产品专属噪音过滤规则（与上方平台基线规则取并集生效：{activeProductName || `Product #${activeProductId}`}）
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
            <button type="button" className="btn btn-secondary" onClick={() => setShowNoiseConflictModal(false)} disabled={saving}>
              返回修改
            </button>
            <button type="button" className="btn btn-danger" data-testid="btn-confirm-noise-conflict" onClick={() => void saveAllSettings(true)} disabled={saving}>
              {saving ? '强制保存中...' : '确认仍写入规则'}
            </button>
          </div>
        </div>
      </Modal>
    </>
  );
};

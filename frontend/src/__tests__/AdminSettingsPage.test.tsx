import { describe, it, expect } from 'vitest';
import { renderToString } from 'react-dom/server';
import { StaticRouter } from 'react-router-dom/server';
import { AdminSettingsPage } from '../pages/AdminSettingsPage';
import { ModuleUserProvider } from '../context/ModuleUserContext';
import type { CurrentUserProfile } from '../types';

describe('AdminSettingsPage CI Gate Token Governance', () => {
  const normalUser: CurrentUserProfile = {
    id: 1,
    username: 'dev_user',
    name: '研发成员',
    roles: ['developer'],
    is_super_admin: false,
    is_module_admin: false,
    required_ad_role: 'contract_admin',
  };

  const adminUser: CurrentUserProfile = {
    id: 2,
    username: 'admin_user',
    name: '管理员',
    roles: ['contract_admin'],
    is_super_admin: false,
    is_module_admin: true,
    required_ad_role: 'contract_admin',
  };

  it('renders permission empty state when accessed by non-admin user', () => {
    const html = renderToString(
      <StaticRouter location="/">
        <ModuleUserProvider
          value={{
            user: normalUser,
            loadingUser: false,
            isEmbedded: false,
            reloadUser: async () => {},
          }}
        >
          <AdminSettingsPage />
        </ModuleUserProvider>
      </StaticRouter>
    );

    expect(html).toContain('需要模块管理员权限');
    expect(html).not.toContain('CI/CD 自动化门禁凭据');
    expect(html).not.toContain('admin-infra-mocks-section');
  });

  it('renders CI/CD gate token card and settings form for admin user', () => {
    const html = renderToString(
      <StaticRouter location="/">
        <ModuleUserProvider
          value={{
            user: adminUser,
            loadingUser: false,
            isEmbedded: false,
            reloadUser: async () => {},
          }}
        >
          <AdminSettingsPage />
        </ModuleUserProvider>
      </StaticRouter>
    );

    // 必须包含 CI/CD 自动化门禁凭据 + ADR-35 源码整改执行器凭据卡片与安全出向/LLM 治理表单
    expect(html).toContain('CI/CD 自动化门禁凭据');
    expect(html).toContain('POST /api/gates/evaluate');
    expect(html).toContain('生成 CI Token');
    expect(html).toContain('源码整改执行器凭据 (X-Remediation-Token)');
    expect(html).toContain('生成执行器 Token');
    expect(html).toContain('运行时动态配置项');
    expect(html).toContain('outbound_trusted_cidrs');
    expect(html).toContain('llm_enabled');
    expect(html).toContain('llm_base_url');
    expect(html).toContain('llm_api_key');
    expect(html).toContain('code_notifier_token');
    expect(html).toContain('smtp_password');

    // 安全红线：绝不能泄露或渲染明文 Token 键或内部加密/哈希键名
    expect(html).not.toContain('ci_gate_token_sha256');
    expect(html).not.toContain('llm_api_key_enc');
    expect(html).not.toContain('code_notifier_token_enc');
    expect(html).not.toContain('smtp_password_enc');
  });

  it('renders Discovery V2 governance settings without legacy v2_enabled or CSG migration controls for admin', () => {
    const html = renderToString(
      <StaticRouter location="/">
        <ModuleUserProvider
          value={{
            user: adminUser,
            loadingUser: false,
            isEmbedded: false,
            reloadUser: async () => {},
          }}
        >
          <AdminSettingsPage />
        </ModuleUserProvider>
      </StaticRouter>
    );

    expect(html).toContain('现网发现与物理资产 (Discovery V2)');
    expect(html).toContain('discovery.enroll_batch_limit_shared');
    expect(html).toContain('discovery.reconcile_interval_sec');
    expect(html).toContain('discovery.stale_miss_threshold');
    expect(html).toContain('discovery.stale_hours');
    expect(html).toContain('discovery.retire_days');
    expect(html).toContain('discovery.gc_days');
    expect(html).toContain('discovery.auto_downstreams');
    expect(html).toContain('discovery.snapshot_retention_count');
    expect(html).toContain('discovery.snapshot_pin_limit');

    expect(html).toContain('noise_service_rules');
    expect(html).toContain('admin-noise-rules-section');
    expect(html).toContain('btn-noise-preset-logging');
    expect(html).toContain('admin-infra-mocks-section');
    expect(html).toContain('btn-open-create-infra-mock');

    // ADR-36 已彻底下线 discovery.v2_enabled 与 CSG 占位模块迁移面板
    expect(html).not.toContain('discovery.v2_enabled');
    expect(html).not.toContain('CSG 占位模块迁移治理');
    expect(html).not.toContain('admin-csg-migration-panel');
    expect(html).not.toContain('admin-migration-dryrun-btn');
    expect(html).not.toContain('admin-migration-execute-btn');
    expect(html).not.toContain('admin-migration-rollback-btn');
  });
});

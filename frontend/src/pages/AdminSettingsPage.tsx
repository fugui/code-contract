import React from 'react';
import { EmptyState } from '@code/common';
import { ADMIN_ROLE } from '../constants';
import { useModuleUser } from '../context/ModuleUserContext';
import { useProductContext } from '../context/ProductContext';
import { useAdminSettings } from './AdminSettingsPage/useAdminSettings';
import { MachineTokenCards } from './AdminSettingsPage/MachineTokenCards';
import { RuntimeSettingsForm } from './AdminSettingsPage/RuntimeSettingsForm';
import { InfraMocksCard } from './AdminSettingsPage/InfraMocksCard';

export const AdminSettingsPage: React.FC = () => {
  const { user, loadingUser } = useModuleUser();
  const { activeProduct, activeProductId } = useProductContext();
  const isAdmin = Boolean(user?.is_super_admin || user?.is_module_admin);

  const state = useAdminSettings(isAdmin, loadingUser, activeProductId);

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

      <MachineTokenCards
        loading={state.loading}
        activeProductName={activeProduct?.name}
        secretFlags={state.secretFlags}
        setSecretFlags={state.setSecretFlags}
      />

      <RuntimeSettingsForm
        settings={state.settings}
        secretFlags={state.secretFlags}
        secretDrafts={state.secretDrafts}
        setSecretDrafts={state.setSecretDrafts}
        loading={state.loading}
        saving={state.saving}
        noiseConfig={state.noiseConfig}
        noiseConflicts={state.noiseConflicts}
        showNoiseConflictModal={state.showNoiseConflictModal}
        setShowNoiseConflictModal={state.setShowNoiseConflictModal}
        productNoiseRuleKey={state.productNoiseRuleKey}
        activeProductName={activeProduct?.name}
        activeProductId={activeProductId}
        securityManagedKeys={state.securityManagedKeys}
        getSettingVal={state.getSettingVal}
        handleValueChange={state.handleValueChange}
        handleAppendNoisePreset={state.handleAppendNoisePreset}
        saveAllSettings={state.saveAllSettings}
      />

      <InfraMocksCard isAdmin={isAdmin} loadingUser={loadingUser} activeProductId={activeProductId} />
    </div>
  );
};

export default AdminSettingsPage;

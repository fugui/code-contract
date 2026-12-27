import React from 'react';
import { Drawer, Modal } from '@code/common';
import type { Agent, Process } from '../../types';
import type { AgentScopeType } from './AgentScopeTabs';
import { AgentInstallGuidePane } from './AgentInstallGuidePane';
import { AgentProcessMountDrawer } from './AgentProcessMountDrawer';
import { ProcessConfigModal } from './ProcessConfigModal';
import { EventPoliciesModal } from './EventPoliciesModal';
import type { RegisterAgentFormState } from './useAgentManagement';

interface AgentManagementModalsProps {
  isAdmin: boolean;
  scopeParam: AgentScopeType;
  activeProduct: { name: string; identifier: string } | null;
  selectedAgent: Agent | null;
  processes: Process[];
  installGuideOpen: boolean;
  mountDrawerOpen: boolean;
  registerModalOpen: boolean;
  unlockModalOpen: boolean;
  registerForm: RegisterAgentFormState;
  unlockReason: string;
  configProcess: Process | null;
  policyModalAgent: Agent | null;
  onCloseInstallGuide: () => void;
  onOpenRegisterFromGuide: () => void;
  onCloseRegisterModal: () => void;
  onRegisterFormChange: (next: RegisterAgentFormState) => void;
  onSubmitRegister: () => void;
  onCloseMountDrawer: () => void;
  onRefreshSelectedAgent: (agentId: string) => void;
  onCloseConfigProcess: () => void;
  onCloseUnlockModal: () => void;
  onUnlockReasonChange: (val: string) => void;
  onConfirmUnlock: () => void;
  onClosePolicyModal: () => void;
}

export const AgentManagementModals: React.FC<AgentManagementModalsProps> = ({
  isAdmin,
  activeProduct,
  selectedAgent,
  processes,
  installGuideOpen,
  mountDrawerOpen,
  registerModalOpen,
  unlockModalOpen,
  registerForm,
  unlockReason,
  configProcess,
  policyModalAgent,
  onCloseInstallGuide,
  onOpenRegisterFromGuide,
  onCloseRegisterModal,
  onRegisterFormChange,
  onSubmitRegister,
  onCloseMountDrawer,
  onRefreshSelectedAgent,
  onCloseConfigProcess,
  onCloseUnlockModal,
  onUnlockReasonChange,
  onConfirmUnlock,
  onClosePolicyModal,
}) => (
  <>
    <Drawer
      open={installGuideOpen}
      onClose={onCloseInstallGuide}
      title="Agent 下载与接入指引"
      subtitle="单二进制 · 零依赖部署至 Linux 宿主机或测试虚机"
      width="lg"
    >
      <AgentInstallGuidePane isAdmin={isAdmin} onOpenRegisterModal={onOpenRegisterFromGuide} />
    </Drawer>

    <Modal
      open={registerModalOpen}
      onClose={onCloseRegisterModal}
      title="登记 Agent 节点"
      footer={
        <div className="code-modal-footer">
          <button type="button" className="code-btn code-btn--secondary" onClick={onCloseRegisterModal}>
            取消
          </button>
          <button type="button" className="code-btn code-btn--primary" onClick={onSubmitRegister}>
            登记并探活
          </button>
        </div>
      }
    >
      <div className="code-form">
        {activeProduct && (
          <div
            className="code-alert-banner code-alert-banner--info"
            data-testid="agent-register-product-hint"
            style={{ marginBottom: '0.75rem', padding: '0.5rem 0.75rem', fontSize: '0.8rem' }}
          >
            该 Agent 将自动绑定到当前产品域：
            <strong>
              {activeProduct.name} ({activeProduct.identifier})
            </strong>
          </div>
        )}

        {isAdmin && (
          <div className="code-form-item">
            <label className="code-form-label" htmlFor="reg-agent-scope">
              归属作用域
            </label>
            <select
              id="reg-agent-scope"
              className="code-select"
              value={registerForm.scope}
              data-testid="register-scope-select"
              onChange={(e) => onRegisterFormChange({ ...registerForm, scope: e.target.value as AgentScopeType })}
            >
              <option value="SHARED">团队公共 Agent（全员共享）</option>
              <option value="PRIVATE">我的私有 Agent（仅本人与管理员可见）</option>
            </select>
          </div>
        )}

        <div className="code-form-item">
          <label className="code-form-label">Agent 唯一名称</label>
          <input
            type="text"
            className="code-input"
            value={registerForm.name}
            onChange={(e) => onRegisterFormChange({ ...registerForm, name: e.target.value })}
            placeholder="如 my-dev-agent-01"
          />
        </div>
        <div className="code-form-item">
          <label className="code-form-label">HTTP 管控端点（遵守 SSRF 安全防腐策略）</label>
          <input
            type="text"
            className="code-input code-font-mono"
            value={registerForm.endpoint}
            onChange={(e) => onRegisterFormChange({ ...registerForm, endpoint: e.target.value })}
            placeholder="如 http://192.168.56.19:9091"
          />
        </div>
        {registerForm.scope === 'PRIVATE' && (
          <div className="code-form-item">
            <label className="code-form-label">私有 Agent 认领凭证（选填）</label>
            <input
              type="text"
              className="code-input"
              value={registerForm.claim_code}
              onChange={(e) => onRegisterFormChange({ ...registerForm, claim_code: e.target.value })}
              placeholder="与 Agent 启动时的 --claim-code 一致"
            />
          </div>
        )}
        <div className="code-form-item">
          <label className="code-form-label">说明描述</label>
          <input
            type="text"
            className="code-input"
            value={registerForm.description}
            onChange={(e) => onRegisterFormChange({ ...registerForm, description: e.target.value })}
          />
        </div>
      </div>
    </Modal>

    {selectedAgent && (
      <AgentProcessMountDrawer
        open={mountDrawerOpen}
        onClose={onCloseMountDrawer}
        agent={selectedAgent}
        existingProcesses={processes}
        onSuccess={() => onRefreshSelectedAgent(selectedAgent.id)}
      />
    )}

    <ProcessConfigModal
      open={Boolean(configProcess)}
      process={configProcess}
      onClose={onCloseConfigProcess}
      onSuccess={() => {
        if (selectedAgent) onRefreshSelectedAgent(selectedAgent.id);
      }}
    />

    <Modal
      open={unlockModalOpen}
      onClose={onCloseUnlockModal}
      title="管理员强制释放 Agent 排他租约"
      footer={
        <div className="code-modal-footer">
          <button type="button" className="code-btn code-btn--secondary" onClick={onCloseUnlockModal}>
            取消
          </button>
          <button type="button" className="code-btn code-btn--danger" onClick={onConfirmUnlock}>
            确认强制解锁
          </button>
        </div>
      }
    >
      <div className="code-form">
        <div className="code-form-item">
          <label className="code-form-label">强制解锁原因（将记入系统操作审计日志）</label>
          <textarea
            className="code-textarea"
            value={unlockReason}
            onChange={(e) => onUnlockReasonChange(e.target.value)}
            placeholder="如 前序录制任务异常挂起，持锁人已离线"
          />
        </div>
      </div>
    </Modal>

    <EventPoliciesModal
      open={Boolean(policyModalAgent)}
      onClose={onClosePolicyModal}
      agent={policyModalAgent}
      canManage={isAdmin}
    />
  </>
);

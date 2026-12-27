import React from 'react';
import './AgentManagementPage.css';
import './AgentInstallGuidePane.css';
import { BookOpen, Plus } from 'lucide-react';
import type { Agent, AgentEnvDriftEvent, AgentEnvironment, Process } from '../../types';
import { useModuleNavigate } from '../../hooks/useModulePath';
import { AgentScopeTabs } from './AgentScopeTabs';
import { useAgentManagement } from './useAgentManagement';
import { AgentListPane } from './AgentListPane';
import { AgentDetailHeader } from './AgentDetailHeader';
import { AgentProcessTable } from './AgentProcessTable';
import { AgentManagementModals } from './AgentManagementModals';

export interface AgentManagementPageProps {
  initialAgent?: Agent | null;
  initialAgents?: Agent[];
  initialProcesses?: Process[];
  initialEnvironments?: AgentEnvironment[];
  initialDriftEvents?: AgentEnvDriftEvent[];
}

export const AgentManagementPage: React.FC<AgentManagementPageProps> = (props) => {
  const navigate = useModuleNavigate();
  const st = useAgentManagement(props);

  return (
    <div className="code-workbench-page code-agent-workbench" data-testid="agent-management-page">
      <div className="code-workbench-header">
        <div className="code-workbench-title-group">
          <h2 className="code-workbench-title">Agent 与进程</h2>
          <span className="code-workbench-subtitle">
            管理宿主机节点、纳管运行进程与探针状态，一站式准备录制与重放环境。
          </span>
        </div>

        <div className="code-header-actions">
          <button
            type="button"
            className="code-btn code-btn--secondary"
            data-testid="open-install-guide-btn"
            onClick={() => st.setOverlays((o) => ({ ...o, installGuideOpen: true }))}
          >
            <BookOpen size={14} />
            <span>接入指引</span>
          </button>
          {st.canRegisterInCurrentScope && (
            <button
              type="button"
              className="code-btn code-btn--primary"
              data-testid="register-agent-btn"
              onClick={() => st.openRegisterModal(st.scopeParam)}
            >
              <Plus size={14} />
              <span>登记 Agent</span>
            </button>
          )}
        </div>
      </div>

      <AgentScopeTabs
        currentScope={st.scopeParam}
        onChangeScope={st.handleScopeChange}
        sharedCount={st.sharedCount}
        privateCount={st.privateCount}
      />

      {st.showEmptyOnboarding ? (
        <div
          className="agent-onboarding-empty"
          data-testid={st.scopeParam === 'PRIVATE' ? 'private-agent-empty-guide' : 'shared-agent-empty-guide'}
        >
          <div className="agent-onboarding-empty__header">
            <h3 className="agent-onboarding-empty__title">
              {st.scopeParam === 'PRIVATE' ? '尚未登记个人私有 Agent' : '尚未登记团队公共 Agent'}
            </h3>
            <p className="agent-onboarding-empty__desc">
              {st.scopeParam === 'PRIVATE'
                ? '私有 Agent 运行在您的开发机或测试虚机上，支持独占的 eBPF 调用录制与单机调试。只需两步即可接入。'
                : '团队公共 Agent 供全员共享查看环境实况、契约服务与发起协同录制重放。只需两步即可接入。'}
            </p>
          </div>

          <div className="agent-onboarding-empty__steps">
            <div className="agent-onboarding-step">
              <span className="agent-onboarding-step__num">1</span>
              <h4 className="agent-onboarding-step__title">在目标主机下载并启动 Agent</h4>
              <p className="agent-onboarding-step__desc">
                获取单二进制可执行文件，执行环境体检并常驻启动（零外部依赖，推荐 sudo）。
              </p>
              <div className="agent-onboarding-step__action">
                <button
                  type="button"
                  className="code-btn code-btn--secondary code-btn--sm"
                  data-testid="empty-guide-to-install-btn"
                  onClick={() => st.setOverlays((o) => ({ ...o, installGuideOpen: true }))}
                >
                  查看下载与启动指引
                </button>
              </div>
            </div>

            <div className="agent-onboarding-step">
              <span className="agent-onboarding-step__num">2</span>
              <h4 className="agent-onboarding-step__title">填写端点地址完成纳管</h4>
              <p className="agent-onboarding-step__desc">
                {st.canRegisterInCurrentScope
                  ? 'Agent 启动后，在此登记节点名称与 HTTP 管控端点，平台将自动探活并校验内核能力。'
                  : '登记团队公共 Agent 需要模块管理员权限；您也可以切换到「我的私有」登记个人调试节点。'}
              </p>
              <div className="agent-onboarding-step__action">
                {st.canRegisterInCurrentScope ? (
                  <button
                    type="button"
                    className="code-btn code-btn--primary code-btn--sm"
                    data-testid="empty-guide-direct-register-btn"
                    onClick={() => st.openRegisterModal(st.scopeParam)}
                  >
                    + 登记 Agent
                  </button>
                ) : (
                  <button
                    type="button"
                    className="code-btn code-btn--primary code-btn--sm"
                    onClick={() => st.handleScopeChange('PRIVATE')}
                  >
                    切换到「我的私有」登记
                  </button>
                )}
              </div>
            </div>
          </div>
        </div>
      ) : (
        <div className="agent-split-layout">
          <AgentListPane
            scopeParam={st.scopeParam}
            isAdmin={st.isAdmin}
            isAllOwners={st.isAllOwners}
            totalAgents={st.totalAgents}
            agents={st.agents}
            loading={st.loading}
            agentSearch={st.agentSearch}
            selectedAgent={st.selectedAgent}
            page={st.page}
            pageSize={st.pageSize}
            onSearchChange={(val) => {
              st.setAgentSearch(val);
              st.setPage(1);
            }}
            onToggleAllOwners={(checked) => {
              st.setSearchParams((prev) => {
                const next = new URLSearchParams(prev);
                if (checked) next.set('all_owners', 'true');
                else next.delete('all_owners');
                next.set('page', '1');
                return next;
              });
            }}
            onSelectAgent={(ag) => {
              st.setSelectedAgent(ag);
              st.setOverlays((o) => ({ ...o, moreMenuOpen: false }));
              st.setDriftExpanded(false);
              st.setSearchParams((prev) => {
                const next = new URLSearchParams(prev);
                next.set('agent_id', ag.id);
                next.delete('open_mount');
                return next;
              });
            }}
            onPageChange={st.setPage}
            onPageSizeChange={st.setPageSize}
          />

          <div className="agent-detail-pane">
            {st.selectedAgent ? (
              <>
                <AgentDetailHeader
                  agent={st.selectedAgent}
                  processCount={st.processes.length}
                  isAdmin={st.isAdmin}
                  canWrite={st.canWriteSelectedAgent}
                  canDelete={st.canDeleteSelectedAgent}
                  allProcessesDisarmed={st.allProcessesDisarmed}
                  binding={st.binding}
                  moreMenuOpen={st.overlays.moreMenuOpen}
                  moreMenuRef={st.moreMenuRef}
                  agentEnvironments={st.agentEnvironments}
                  driftEvents={st.driftEvents}
                  driftExpanded={st.driftExpanded}
                  activeCsgFilter={st.procTable.filters.csgEndpoint}
                  onToggleMoreMenu={() => st.setOverlays((o) => ({ ...o, moreMenuOpen: !o.moreMenuOpen }))}
                  onOpenMountDrawer={() => st.setOverlays((o) => ({ ...o, mountDrawerOpen: true }))}
                  onNavigate={(path) => {
                    st.setOverlays((o) => ({ ...o, moreMenuOpen: false }));
                    navigate(path);
                  }}
                  onOpenUnlockModal={(id) => {
                    st.setUnlockState({ agentId: id, reason: '' });
                    st.setOverlays((o) => ({ ...o, unlockModalOpen: true }));
                  }}
                  onHandshake={(id) => void st.handleHandshake(id)}
                  onArmAllProbes={() => void st.handleArmAllProbes()}
                  onDisarmAllProbes={() => void st.handleDisarmAllProbes()}
                  onRearmAgent={(id) => void st.handleRearmAgent(id)}
                  onOpenPolicyModal={(ag) => {
                    st.setOverlays((o) => ({ ...o, moreMenuOpen: false }));
                    st.setPolicyModalAgent(ag);
                  }}
                  onDeleteAgent={(ag) => void st.handleDeleteAgent(ag)}
                  onBindVersion={(v) => void st.bindVersion(v)}
                  onSelectCsgFilter={(val) => st.procTable.setFilter('csgEndpoint', val)}
                  onToggleDriftExpanded={() => st.setDriftExpanded((v) => !v)}
                />

                <AgentProcessTable
                  agent={st.selectedAgent}
                  processes={st.processes}
                  urlProcessId={st.urlProcessId}
                  canWrite={st.canWriteSelectedAgent}
                  togglingProcId={st.togglingProcId}
                  csgEndpointOptions={st.csgEndpointOptions}
                  probeStatusOptions={st.probeStatusOptions}
                  procTable={st.procTable}
                  onRearmAgent={(id) => void st.handleRearmAgent(id)}
                  onToggleProcessProbe={(proc, next) => void st.handleToggleProcessProbe(proc, next)}
                  onConfigProcess={st.setConfigProcess}
                  onDeleteProcess={(proc) => void st.handleDeleteProcess(proc)}
                  onOpenMountDrawer={() => st.setOverlays((o) => ({ ...o, mountDrawerOpen: true }))}
                />
              </>
            ) : (
              <div className="code-page-state">请在左侧选择一个 Agent 查看纳管进程</div>
            )}
          </div>
        </div>
      )}

      <AgentManagementModals
        isAdmin={st.isAdmin}
        scopeParam={st.scopeParam}
        activeProduct={st.activeProduct}
        selectedAgent={st.selectedAgent}
        processes={st.processes}
        installGuideOpen={st.overlays.installGuideOpen}
        mountDrawerOpen={st.overlays.mountDrawerOpen}
        registerModalOpen={st.overlays.registerModalOpen}
        unlockModalOpen={st.overlays.unlockModalOpen}
        registerForm={st.registerForm}
        unlockReason={st.unlockState.reason}
        configProcess={st.configProcess}
        policyModalAgent={st.policyModalAgent}
        onCloseInstallGuide={() => st.setOverlays((o) => ({ ...o, installGuideOpen: false }))}
        onOpenRegisterFromGuide={() => {
          st.setOverlays((o) => ({ ...o, installGuideOpen: false }));
          st.openRegisterModal(st.isAdmin ? st.scopeParam : 'PRIVATE');
        }}
        onCloseRegisterModal={() => st.setOverlays((o) => ({ ...o, registerModalOpen: false }))}
        onRegisterFormChange={st.setRegisterForm}
        onSubmitRegister={() => void st.handleRegister()}
        onCloseMountDrawer={() => {
          st.setOverlays((o) => ({ ...o, mountDrawerOpen: false }));
          if (st.searchParams.get('open_mount')) {
            st.setSearchParams(
              (prev) => {
                const next = new URLSearchParams(prev);
                next.delete('open_mount');
                return next;
              },
              { replace: true }
            );
          }
        }}
        onRefreshSelectedAgent={(id) => void st.refreshSelectedAgent(id)}
        onCloseConfigProcess={() => st.setConfigProcess(null)}
        onCloseUnlockModal={() => st.setOverlays((o) => ({ ...o, unlockModalOpen: false }))}
        onUnlockReasonChange={(val) => st.setUnlockState((prev) => ({ ...prev, reason: val }))}
        onConfirmUnlock={() => void st.handleConfirmUnlock()}
        onClosePolicyModal={() => st.setPolicyModalAgent(null)}
      />
    </div>
  );
};

export default AgentManagementPage;

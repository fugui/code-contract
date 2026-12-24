import { useModuleUser } from '../../context/ModuleUserContext';
import React from 'react';
import { AlertTriangle, Check, GitBranch, Layers, Server, Split, Undo2, XCircle } from 'lucide-react';
import type {
  AttributionJobDTO,
  ContractInstanceGroupDTO,
  DependencyDecision,
  DependencyDecisionScope,
  DepSuggestionDTO,
  InboxCountsDTO,
  InboxItemKind,
  InboxProcessGroupDTO,
  InboxServiceItemDTO,
  Module,
} from '../../types';
import { parseRuntimeServiceName } from '../../utils/serviceName';
import { attributionPercent, type InboxFilterKind } from './inboxLogic';

export type { InboxFilterKind };

export const InboxCountBadge: React.FC<{ count: number }> = ({ count }) => (
  <span className="code-inbox-badge" data-testid="inbox-unread-badge">
    {count}
  </span>
);

export interface InboxSummaryBarProps {
  summary: InboxCountsDTO;
  activeKind: InboxFilterKind;
  onChange: (kind: InboxFilterKind) => void;
}

export const InboxSummaryBar: React.FC<InboxSummaryBarProps> = ({
  summary,
  activeKind,
  onChange,
}) => {
  const tabs: Array<{ key: InboxFilterKind; label: string; count: number }> = [
    { key: 'ALL', label: '全部待治理', count: summary.total_pending },
    { key: 'UNCLAIMED', label: '待认领单宿主', count: summary.unclaimed_count },
    { key: 'MULTI_HOST', label: '多宿主待裁决', count: summary.multi_host_count },
    { key: 'PLACEMENT_DRIFT', label: '放置漂移', count: summary.placement_drift_count },
    { key: 'MULTI_INSTANCE_CONTRACT', label: '多实例契约归并', count: summary.multi_instance_count },
    { key: 'DEP_SUGGESTION', label: '反向依赖建议', count: summary.dep_suggestion_count },
  ];

  return (
    <div className="code-inbox-summary" role="tablist" data-testid="inbox-summary-bar">
      {tabs.map((tab) => (
        <button
          key={tab.key}
          type="button"
          className={`code-inbox-filter-pill ${
            activeKind === tab.key ? 'code-inbox-filter-pill--active' : ''
          }`}
          data-testid={`inbox-kind-${tab.key}`}
          onClick={() => onChange(tab.key)}
        >
          <span>{tab.label}</span>
          <span className="code-inbox-filter-pill__count">{tab.count}</span>
        </button>
      ))}
      {(summary.recommendation_count ?? 0) > 0 && (
        <span className="code-inbox-filter-pill" data-testid="inbox-recommendation-count-chip">
          <span>智能推荐</span>
          <span className="code-inbox-filter-pill__count">{summary.recommendation_count}</span>
        </span>
      )}
      {(summary.detached_count ?? 0) > 0 && (
        <span className="code-inbox-filter-pill" data-testid="inbox-detached-count-chip">
          <span>已断链元素</span>
          <span className="code-inbox-filter-pill__count">{summary.detached_count}</span>
        </span>
      )}
      {((summary.auto_claimed_count ?? 0) > 0 || (summary.auto_bound_process_count ?? 0) > 0) && (
        <span className="code-inbox-filter-pill" data-testid="inbox-auto-converged-chip">
          <span>
            已自动收敛: {summary.auto_claimed_count ?? 0} 服务 / {summary.auto_bound_process_count ?? 0} 进程绑定
          </span>
        </span>
      )}
    </div>
  );
};

export interface InboxProcessGroupListProps {
  groups: InboxProcessGroupDTO[];
  modules: Module[];
  selected: Set<number>;
  targets: Record<number, string>;
  isAdmin: boolean;
  busy: boolean;
  onToggle: (serviceId: number) => void;
  onTarget: (serviceId: number, moduleId: string) => void;
  onSplit: (item: InboxServiceItemDTO) => void;
  onClaimMultiHostShared?: (item: InboxServiceItemDTO, moduleId: number) => void;
  onRepairPlacementDrift?: (item: InboxServiceItemDTO) => void;
  onUnclaim: (item: InboxServiceItemDTO) => void;
}

const KIND_LABELS: Record<InboxItemKind, string> = {
  UNCLAIMED: '待认领',
  MULTI_HOST: '多宿主',
  PLACEMENT_DRIFT: '放置漂移',
};

export const InboxProcessGroupList: React.FC<InboxProcessGroupListProps> = ({
  groups,
  modules,
  selected,
  targets,
  isAdmin,
  busy,
  onToggle,
  onTarget,
  onSplit,
  onClaimMultiHostShared,
  onRepairPlacementDrift,
  onUnclaim,
}) => {
  const { user } = useModuleUser();
  const canClaim = (mod: Module) => isAdmin || Boolean(user && (
    String(user.id) === String(mod.owner_id) || String(user.id) === String(mod.subsystem?.owner_id)
  ));
  const bizModules = modules.filter((m) => (m.module_kind || 'BUSINESS') === 'BUSINESS');

  if (groups.length === 0) {
    return (
      <div className="code-inbox-empty" data-testid="inbox-groups-empty">
        没有匹配的进程待办。请检查筛选条件，或到现网发现确认服务已在共享环境纳管。
      </div>
    );
  }

  return (
    <div className="code-inbox-groups" data-testid="inbox-process-groups">
      {groups.map((grp) => (
        <section
          key={grp.arch_process_id}
          className="code-inbox-group-card"
          data-testid={`inbox-group-${grp.arch_process_id}`}
        >
          <header className="code-inbox-group-card__header">
            <div className="code-inbox-group-card__title">
              <Server size={15} />
              <strong>{grp.arch_process_name}</strong>
              <code className="code-inbox-code">{grp.arch_process_code}</code>
              {grp.group_name && (
                <span className="code-inbox-muted">{grp.group_name}</span>
              )}
            </div>
            <span className="code-inbox-muted">{grp.items.length} 项服务</span>
          </header>

          <div className="code-inbox-group-card__body">
            {grp.items.map((item) => {
              const targetVal = targets[item.service_id] ?? '';
              const isChecked = selected.has(item.service_id);
              const candidateMods = bizModules.filter((m) =>
                Array.isArray(m.arch_process_ids) && m.arch_process_ids.length > 0
                  ? m.arch_process_ids.includes(grp.arch_process_id)
                  : !m.arch_process_id || Number(m.arch_process_id) === grp.arch_process_id
              );
              const selectList = candidateMods.length > 0 ? candidateMods : bizModules;
              const readOnly = !selectList.some(canClaim);

              return (
                <div
                  key={`${grp.arch_process_id}-${item.service_id}`}
                  className="code-inbox-item-row"
                  data-testid={`inbox-item-${item.service_id}`}
                >
                  <div className="code-inbox-item-row__main">
                    {item.kind === 'UNCLAIMED' ? (
                      <input
                        type="checkbox"
                        checked={isChecked}
                        disabled={busy || readOnly}
                        onChange={() => onToggle(item.service_id)}
                        data-testid={`inbox-check-${item.service_id}`}
                        aria-label={`选择服务 ${item.service_name}`}
                      />
                    ) : (
                      <span className="code-inbox-item-row__spacer" />
                    )}

                    <div className="code-inbox-item-row__info">
                      <div className="code-inbox-item-row__top">
                        {(() => {
                          const parsed = parseRuntimeServiceName(item.service_name);
                          const base = item.base_service_name || parsed.baseServiceName || item.service_name;
                          const inst = item.instance_name ?? parsed.instanceName;
                          const isDefaultInst = item.is_default_instance ?? parsed.isDefaultInstance;
                          return (
                            <>
                              <span className="code-inbox-svc-name" title={item.service_name}>
                                {base}
                              </span>
                              {inst && (
                                <span
                                  className="code-inbox-proto-tag"
                                  title={isDefaultInst ? '默认同构实例' : `运行期实例: ${inst}`}
                                >
                                  {inst}
                                </span>
                              )}
                            </>
                          );
                        })()}
                        <span
                          className={`code-inbox-kind-tag code-inbox-kind-tag--${item.kind.toLowerCase()}`}
                        >
                          {KIND_LABELS[item.kind]}
                        </span>
                        {item.proto_service_name ? (
                          <span className="code-inbox-proto-tag">
                            .pb: {item.proto_service_name}
                          </span>
                        ) : item.proto_suggested_name ? (
                          <span className="code-inbox-proto-tag code-inbox-proto-tag--suggested">
                            建议: {item.proto_suggested_name}
                          </span>
                        ) : null}
                      </div>

                      <div className="code-inbox-item-row__meta">
                        {item.module_name && (
                          <span>
                            当前归属模块: <strong>{item.module_name}</strong>
                          </span>
                        )}
                        {item.placements.map((pl) => (
                          <span key={pl.placement_id} className="code-inbox-placement-chip">
                            {pl.agent_name} · {pl.observed_transport} · {pl.instance_count} 实例
                            {pl.endpoints.length > 0 ? ` (${pl.endpoints[0]})` : ''}
                          </span>
                        ))}
                      </div>
                    </div>
                  </div>

                  <div className="code-inbox-item-row__actions">
                    {item.kind === 'UNCLAIMED' && (
                      <select
                        className="code-select code-inbox-select"
                        value={targetVal}
                        disabled={busy}
                        onChange={(e) => onTarget(item.service_id, e.target.value)}
                        data-testid={`inbox-target-${item.service_id}`}
                        aria-label={`选择 ${item.service_name} 认领目标模块`}
                      >
                        <option value="">{readOnly ? '仅查看 · 展开查找负责人' : '选择认领目标模块…'}</option>
                        {selectList.map((m) => (
                          <option key={String(m.id)} value={String(m.id)} disabled={!canClaim(m)}>
                            {m.name} ({m.code}) · {m.owner_name || m.subsystem?.owner_name || '未指定负责人'}
                          </option>
                        ))}
                      </select>
                    )}

                    {item.kind === 'MULTI_HOST' && (
                      <>
                        {onClaimMultiHostShared && (
                          <div style={{ display: 'inline-flex', alignItems: 'center', gap: 4 }}>
                            <select
                              className="code-select code-inbox-select"
                              value={targetVal}
                              disabled={busy}
                              onChange={(e) => onTarget(item.service_id, e.target.value)}
                              data-testid={`inbox-multihost-target-${item.service_id}`}
                              aria-label={`选择公共模块承载多宿主服务 ${item.service_name}`}
                            >
                              <option value="">归属多进程公共模块...</option>
                              {bizModules.map((m) => (
                                <option key={String(m.id)} value={String(m.id)} disabled={!canClaim(m)}>
                                  {m.name} ({m.code}) · {m.owner_name || m.subsystem?.owner_name || '未指定负责人'}
                                </option>
                              ))}
                            </select>
                            <button
                              type="button"
                              className="btn btn-primary btn-sm"
                              disabled={busy || !targetVal}
                              onClick={() => onClaimMultiHostShared(item, Number(targetVal))}
                              data-testid={`inbox-multihost-claim-shared-${item.service_id}`}
                            >
                              归属公共模块
                            </button>
                          </div>
                        )}
                        <button
                          type="button"
                          className="btn btn-secondary btn-sm"
                          disabled={busy || !isAdmin}
                          title={isAdmin ? '拆分为多实现契约' : '仅管理员可拆分多宿主服务'}
                          onClick={() => onSplit(item)}
                          data-testid={`inbox-split-${item.service_id}`}
                        >
                          <Split size={13} />
                          <span>拆分为多实现</span>
                        </button>
                      </>
                    )}

                    {item.kind === 'PLACEMENT_DRIFT' && (
                      <>
                        <span className="code-inbox-drift-warn">
                          <AlertTriangle size={13} />
                          {item.missing_arch_process_ids && item.missing_arch_process_ids.length > 0
                            ? `缺失进程绑定 (#${item.missing_arch_process_ids.join(', #')})`
                            : '放置跨进程漂移'}
                        </span>
                        {onRepairPlacementDrift &&
                          item.module_id &&
                          item.missing_arch_process_ids &&
                          item.missing_arch_process_ids.length > 0 && (
                            <button
                              type="button"
                              className="btn btn-primary btn-sm"
                              disabled={busy || !isAdmin}
                              onClick={() => onRepairPlacementDrift(item)}
                              data-testid={`inbox-repair-drift-${item.service_id}`}
                            >
                              补绑缺失进程
                            </button>
                          )}
                        <button
                          type="button"
                          className="btn btn-secondary btn-sm"
                          disabled={busy}
                          onClick={() => onUnclaim(item)}
                          data-testid={`inbox-unclaim-${item.service_id}`}
                        >
                          <Undo2 size={13} />
                          <span>取消认领</span>
                        </button>
                      </>
                    )}
                  </div>
                </div>
              );
            })}
          </div>
        </section>
      ))}
    </div>
  );
};

export interface InboxContractInstanceGroupListProps {
  groups: ContractInstanceGroupDTO[];
  isAdmin: boolean;
  busy: boolean;
  onOpenClaimMulti: (group: ContractInstanceGroupDTO) => void;
}

export const InboxContractInstanceGroupList: React.FC<InboxContractInstanceGroupListProps> = ({
  groups,
  isAdmin,
  busy,
  onOpenClaimMulti,
}) => {
  if (groups.length === 0) {
    return (
      <div className="code-inbox-empty" data-testid="inbox-contract-groups-empty">
        暂无待归并的多实例 .pb 契约卡片
      </div>
    );
  }

  return (
    <section className="code-inbox-groups" data-testid="inbox-contract-groups">
      <h4 className="code-inbox-section-title">
        同 .pb 契约多实例聚合治理 ({groups.length})
      </h4>
      {groups.map((grp) => (
        <div
          key={grp.proto_service_name}
          className="code-inbox-group-card"
          data-testid={`inbox-contract-group-${grp.proto_service_name}`}
        >
          <header className="code-inbox-group-card__header">
            <div className="code-inbox-group-card__title">
              <Layers size={15} />
              <strong>{grp.proto_service_name}</strong>
              {grp.existing_contract_id ? (
                <span className="code-inbox-proto-tag">
                  已有契约 #{grp.existing_contract_id}
                  {grp.existing_definer_module_name ? ` (${grp.existing_definer_module_name})` : ''}
                </span>
              ) : (
                <span className="code-inbox-proto-tag code-inbox-proto-tag--suggested">
                  待新建 MULTI_IMPL 契约
                </span>
              )}
              <span className="code-inbox-muted">
                待归并 {grp.unbound_count} 项 · 已绑 {grp.bound_count} 项
              </span>
            </div>
            <button
              type="button"
              className="btn btn-primary btn-sm"
              disabled={busy || !isAdmin}
              title={isAdmin ? '将未绑定实例批量原位认领并归并到同一 ServiceContract' : '仅管理员可执行多实例契约归并'}
              onClick={() => onOpenClaimMulti(grp)}
              data-testid={`inbox-claim-multi-${grp.proto_service_name}`}
            >
              <Split size={13} />
              <span>归并认领到多实现契约</span>
            </button>
          </header>

          <div className="code-inbox-group-card__body">
            {grp.instances.map((inst) => (
              <div
                key={inst.service_id}
                className="code-inbox-item-row"
                data-testid={`inbox-contract-inst-${inst.service_id}`}
              >
                <div className="code-inbox-item-row__info">
                  <div className="code-inbox-item-row__top">
                    <span className="code-inbox-svc-name" title={inst.service_name}>
                      {inst.base_service_name || inst.service_name}
                    </span>
                    {inst.instance_name && (
                      <span className="code-inbox-proto-tag">{inst.instance_name}</span>
                    )}
                    {inst.contract_id ? (
                      <span className="code-inbox-proto-tag">
                        已归入 impl_key: {inst.impl_key || '-'}
                      </span>
                    ) : (
                      <span className="code-inbox-proto-tag code-inbox-proto-tag--suggested">
                        建议 impl_key: {inst.suggested_impl_key || '-'}
                      </span>
                    )}
                  </div>
                  <div className="code-inbox-item-row__meta">
                    {inst.module_name && (
                      <span>
                        当前模块: <strong>{inst.module_name}</strong>
                      </span>
                    )}
                    {inst.placements.map((pl) => (
                      <span key={pl.placement_id} className="code-inbox-placement-chip">
                        {pl.arch_process_name} ({pl.arch_process_code}) · {pl.observed_transport}
                      </span>
                    ))}
                  </div>
                </div>
              </div>
            ))}
          </div>
        </div>
      ))}
    </section>
  );
};

export interface InboxDepSuggestionCardProps {
  suggestion: DepSuggestionDTO;
  selectedModuleId?: number;
  decisionScope?: DependencyDecisionScope;
  isAdmin: boolean;
  busy: boolean;
  onSelectModule: (moduleId: number | undefined) => void;
  onChangeScope?: (scope: DependencyDecisionScope) => void;
  onDecide: (decision: DependencyDecision) => void;
}

export const InboxDepSuggestionCard: React.FC<InboxDepSuggestionCardProps> = ({
  suggestion,
  selectedModuleId,
  decisionScope = 'INSTANCE',
  isAdmin,
  busy,
  onSelectModule,
  onChangeScope,
  onDecide,
}) => {
  const selectVal = selectedModuleId !== undefined ? String(selectedModuleId) : '';
  const suffix = `${suggestion.service_id}-${suggestion.consumer_arch_process_id}`;

  return (
    <div className="code-inbox-dep-card" data-testid={`inbox-dep-card-${suffix}`}>
      <div className="code-inbox-dep-card__info">
        <div className="code-inbox-dep-card__title">
          <GitBranch size={14} />
          <strong>{suggestion.consumer_arch_process_name}</strong>
          <code className="code-inbox-code">{suggestion.consumer_arch_process_code}</code>
          <span className="code-inbox-muted">→ 订阅服务</span>
          <span className="code-inbox-svc-name">{suggestion.service_name}</span>
          <span className="code-inbox-muted">(提供方: {suggestion.provider_module_name})</span>
        </div>

        <div className="code-inbox-dep-card__meta">
          <Layers size={13} />
          <span>消费方业务模块：</span>
          <select
            className="code-select code-inbox-select"
            value={selectVal}
            disabled={busy}
            onChange={(e) => {
              const parsed = Number(e.target.value);
              onSelectModule(Number.isFinite(parsed) && parsed > 0 ? parsed : undefined);
            }}
            data-testid={`inbox-dep-module-${suffix}`}
            aria-label="选择消费方业务模块"
          >
            <option value="">请选择消费方模块...</option>
            {suggestion.candidate_consumer_modules.map((c) => (
              <option key={c.module_id} value={String(c.module_id)}>
                {c.module_name} ({c.module_code})
              </option>
            ))}
          </select>
          {suggestion.recommendation_source === 'STAGE2_RPC' && (
            <span className="code-inbox-proto-tag">Stage 2 调用推荐</span>
          )}
          {suggestion.recommendation_source === 'SINGLE_MODULE' && (
            <span className="code-inbox-proto-tag">进程单模块</span>
          )}
          {suggestion.contract_id && (
            <>
              <span className="code-inbox-proto-tag">
                关联契约: {suggestion.contract_service_name || `#${suggestion.contract_id}`}
              </span>
              {onChangeScope && (
                <select
                  className="code-select code-inbox-select"
                  value={decisionScope}
                  disabled={busy}
                  onChange={(e) => onChangeScope(e.target.value as DependencyDecisionScope)}
                  data-testid={`inbox-dep-scope-${suffix}`}
                  aria-label="选择批准依赖层级"
                >
                  <option value="DISPATCH">升级为契约分发依赖 (DISPATCH)</option>
                  <option value="INSTANCE">仅依赖当前运行期实例 (INSTANCE)</option>
                </select>
              )}
            </>
          )}
        </div>
      </div>

      <div className="code-inbox-dep-card__actions">
        <button
          type="button"
          className="btn btn-primary btn-sm"
          disabled={busy || !isAdmin}
          onClick={() => onDecide('APPROVE')}
          data-testid={`inbox-dep-approve-${suffix}`}
        >
          <Check size={13} />
          <span>批准</span>
        </button>
        <button
          type="button"
          className="btn btn-secondary btn-sm"
          disabled={busy || !isAdmin}
          onClick={() => onDecide('IGNORE')}
          data-testid={`inbox-dep-ignore-${suffix}`}
        >
          <span>忽略</span>
        </button>
        <button
          type="button"
          className="btn btn-danger btn-sm"
          disabled={busy || !isAdmin}
          onClick={() => onDecide('VIOLATION')}
          data-testid={`inbox-dep-violation-${suffix}`}
        >
          <XCircle size={13} />
          <span>标记违规</span>
        </button>
      </div>
    </div>
  );
};

export interface AttributionProgressBarProps {
  job: AttributionJobDTO;
  onCancel: (jobId: number) => void;
}

export const AttributionProgressBar: React.FC<AttributionProgressBarProps> = ({
  job,
  onCancel,
}) => {
  const pct = attributionPercent(job);
  const active = job.status === 'PENDING' || job.status === 'RUNNING';

  return (
    <div className="code-inbox-job-banner" data-testid={`inbox-job-banner-${job.id}`}>
      <div className="code-inbox-job-banner__header">
        <div>
          <strong>后台历史归因回补 #{job.id}</strong>
          <span className="code-inbox-muted" style={{ marginLeft: 8 }}>
            状态: {job.status} · 进度 {job.processed}/{job.total} 会话 ({pct}%) · 命中 {job.matched_count} 条
          </span>
        </div>
        {active && (
          <button
            type="button"
            className="btn btn-secondary btn-sm"
            onClick={() => onCancel(job.id)}
            data-testid={`inbox-job-cancel-${job.id}`}
          >
            取消任务
          </button>
        )}
      </div>
      <div
        className="code-inbox-progress-track"
        role="progressbar"
        aria-valuemin={0}
        aria-valuemax={100}
        aria-valuenow={pct}
      >
        <div
          className={`code-inbox-progress-fill code-inbox-progress-fill--${job.status.toLowerCase()}`}
          style={{ width: `${pct}%` }}
        />
      </div>
      {job.error && <div className="code-inbox-job-error">{job.error}</div>}
    </div>
  );
};

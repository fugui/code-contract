import React, { useMemo, useState } from 'react';
import { useInRouterContext } from 'react-router-dom';
import { ArrowUpRight, ChevronDown, ChevronRight, Search, Server, Globe } from 'lucide-react';
import { Pagination, useClientTable } from '@code/common';
import { ModuleLink } from '../../components/ModuleLink';
import { useModulePath } from '../../hooks/useModulePath';
import { parseRuntimeServiceName } from '../../utils/serviceName';
import type {
  DiscoveryProcessGroupDTO,
  EnrollStatus,
  IdentityMatchStatus,
  ObservedProcessRole,
  ProcessModuleRecommendationDTO,
  ProviderKind,
} from '../../types';

export interface DiscoveryProcessTreeTableProps {
  localProcesses: DiscoveryProcessGroupDTO[];
  remoteLdcProcesses: DiscoveryProcessGroupDTO[];
  scopeTab: 'local' | 'ldc';
  onChangeScopeTab: (tab: 'local' | 'ldc') => void;
  searchQuery: string;
  onChangeSearchQuery: (q: string) => void;
  selectedKeys?: Set<string>;
  onToggleSelectKey?: (processKey: string) => void;
  onToggleSelectAll?: (keys: string[], checked: boolean) => void;
  onOpenSimulationPlan?: (group: DiscoveryProcessGroupDTO) => void;
  recommendationsByProcessId?: Record<number, ProcessModuleRecommendationDTO[]>;
  onConfirmRecommendation?: (rec: ProcessModuleRecommendationDTO) => void | Promise<void>;
  confirmingRecKey?: string | null;
  agentId?: number | string;
  agentScope?: 'SHARED' | 'PRIVATE' | string;
  resolvePath?: (path: string) => string;
}

/** 构造跳往「待办与认领」认领待认领服务的路由地址 */
export function buildClaimInboxPath(archProcessId: number, serviceName?: string): string {
  const params = new URLSearchParams({
    catalog_view: 'inbox',
    kind: 'UNCLAIMED',
    arch_process_id: String(archProcessId),
  });
  const trimmed = serviceName?.trim();
  if (trimmed) {
    params.set('search', trimmed);
  }
  return `/proto-catalog?${params.toString()}`;
}

/** 构造跳往「Agent 与进程」为进程开启 ARMED 布防的路由地址 */
export function buildAgentArmPath(
  agentId: number | string,
  agentScope?: string,
  processId?: number
): string {
  const scope = agentScope === 'PRIVATE' ? 'PRIVATE' : 'SHARED';
  const params = new URLSearchParams({
    scope,
    agent_id: String(agentId),
  });
  if (processId && processId > 0) {
    params.set('process_id', String(processId));
  }
  return `/agents?${params.toString()}`;
}

function getUnclaimDisabledHint(group: DiscoveryProcessGroupDTO, agentScope?: string): string {
  if (group.is_remote_ldc) {
    return '跨板 LDC 远端节点仅供只读参考，请在所属环境纳管后认领';
  }
  if (group.enroll_status === 'UNENROLLED' || !group.arch_process_id) {
    return '请先将该进程「纳管到物理蓝图」后，再前往待办与认领认领';
  }
  if (agentScope !== 'SHARED') {
    return '仅权威 SHARED 环境的已纳管进程进入待办与认领认领';
  }
  return '暂不可直接跳转认领';
}

const ROLE_META: Record<ObservedProcessRole, { label: string; cls: string }> = {
  SERVER: { label: 'SERVER', cls: 'discovery-pill--primary' },
  CLIENT_ONLY: { label: 'CLIENT_ONLY', cls: 'discovery-pill--info' },
  DUAL: { label: 'DUAL', cls: 'discovery-pill--success' },
};

const ENROLL_META: Record<EnrollStatus, { label: string; cls: string }> = {
  UNENROLLED: { label: '未纳管', cls: 'discovery-pill--neutral' },
  ENROLLED_DISARMED: { label: '已纳管·未布防', cls: 'discovery-pill--warning' },
  ARMED_READY: { label: '已布防·就绪', cls: 'discovery-pill--success' },
  ARMED_NEED_RECONNECT: { label: '已布防·待重连', cls: 'discovery-pill--warning' },
};

const IDENTITY_META: Record<IdentityMatchStatus, { label: string; cls: string }> = {
  MATCHED: { label: '已匹配', cls: 'discovery-pill--success' },
  AMBIGUOUS: { label: '歧义待选', cls: 'discovery-pill--warning' },
  LOW_CONFIDENCE: { label: '低置信', cls: 'discovery-pill--danger' },
  NEW: { label: '新发现', cls: 'discovery-pill--info' },
};

const PROVIDER_KIND_LABELS: Record<ProviderKind, string> = {
  LOCAL_ENROLLED: '本机已纳管',
  LOCAL_UNENROLLED: '本机未纳管',
  REMOTE_LDC: '跨板 LDC 远端',
  OFFLINE: '离线 / 未在线',
};

function matchesProcessGroup(group: DiscoveryProcessGroupDTO, kw: string): {
  matched: boolean;
  childMatched: boolean;
} {
  if (!kw) return { matched: true, childMatched: false };
  const lower = kw.toLowerCase();
  const parentFields = [
    group.proc_name,
    group.exe_name,
    group.exe_path,
    group.work_dir,
    group.cmdline,
    group.arch_process_code,
    group.arch_process_name,
    group.remote_node,
    ...(group.pids ?? []).map(String),
  ];
  const parentHit = parentFields.some((f) => f && f.toLowerCase().includes(lower));

  const childHit =
    (group.services ?? []).some(
      (s) =>
        s.service_name.toLowerCase().includes(lower) ||
        s.raw_service_name.toLowerCase().includes(lower) ||
        (s.proto_service_name && s.proto_service_name.toLowerCase().includes(lower)) ||
        (s.ssot_module_name && s.ssot_module_name.toLowerCase().includes(lower))
    ) ||
    (group.subscriptions ?? []).some(
      (sub) =>
        sub.service_name.toLowerCase().includes(lower) ||
        (sub.provider_proc_name && sub.provider_proc_name.toLowerCase().includes(lower))
    );

  return { matched: parentHit || childHit, childMatched: childHit };
}

export const DiscoveryProcessTreeTable: React.FC<DiscoveryProcessTreeTableProps> = ({
  localProcesses,
  remoteLdcProcesses,
  scopeTab,
  onChangeScopeTab,
  searchQuery,
  onChangeSearchQuery,
  selectedKeys,
  onToggleSelectKey,
  onToggleSelectAll,
  onOpenSimulationPlan,
  recommendationsByProcessId,
  onConfirmRecommendation,
  confirmingRecKey,
  agentId,
  agentScope,
  resolvePath,
}) => {
  const [manualExpanded, setManualExpanded] = useState<Record<string, boolean>>({});
  const inRouter = useInRouterContext();
  const defaultResolvePath = useModulePath();
  const resolve = resolvePath ?? defaultResolvePath;

  const renderNavLink = (
    to: string,
    className: string,
    title: string,
    testId: string,
    content: React.ReactNode
  ) =>
    inRouter ? (
      <ModuleLink to={to} className={className} title={title} data-testid={testId}>
        {content}
      </ModuleLink>
    ) : (
      <a href={to} className={className} title={title} data-testid={testId}>
        {content}
      </a>
    );

  const safeLocalProcesses = useMemo(() => localProcesses ?? [], [localProcesses]);
  const safeRemoteLdcProcesses = useMemo(() => remoteLdcProcesses ?? [], [remoteLdcProcesses]);
  const activeList = scopeTab === 'ldc' ? safeRemoteLdcProcesses : safeLocalProcesses;

  const matchedRows = useMemo(() => {
    const kw = searchQuery.trim();
    return activeList.map((g) => ({
      group: g,
      childMatched: kw ? matchesProcessGroup(g, kw).childMatched : false,
    }));
  }, [activeList, searchQuery]);

  const table = useClientTable(matchedRows, {
    defaultPageSize: 25,
    externalSearch: searchQuery,
    resetKey: scopeTab,
    defaultFilters: {
      role: 'ALL',
      transport: 'ALL',
      enroll: 'ALL',
      identity: 'ALL',
      unclaimed: 'ALL',
    },
    searchFields: ({ group }) => [
      group.proc_name,
      group.exe_name,
      group.exe_path,
      group.work_dir,
      group.cmdline,
      group.arch_process_code,
      group.arch_process_name,
      group.remote_node,
      ...(group.pids ?? []),
      ...(group.services ?? []).flatMap((s) => [
        s.service_name,
        s.raw_service_name,
        s.proto_service_name,
        s.ssot_module_name,
      ]),
      ...(group.subscriptions ?? []).flatMap((sub) => [sub.service_name, sub.provider_proc_name]),
    ],
    filterPredicates: {
      role: ({ group }, val) => group.observed_role === val,
      transport: ({ group }, val) => (group.observed_transports ?? []).includes(val),
      enroll: ({ group }, val) => group.enroll_status === val,
      identity: ({ group }, val) => group.identity_match === val,
      unclaimed: ({ group }, val) => (val === 'UNCLAIMED' ? group.unclaimed_service_count > 0 : true),
    },
  });

  const filtered = table.filteredItems;
  const pageItems = table.pageItems;

  const toggleExpand = (key: string) => {
    setManualExpanded((prev) => ({ ...prev, [key]: !prev[key] }));
  };

  return (
    <div className="discovery-panel" data-testid="discovery-process-tree-panel">
      <div className="discovery-toolbar">
        <div className="discovery-tabs" role="tablist" aria-label="进程作用域">
          <button
            type="button"
            role="tab"
            aria-selected={scopeTab === 'local'}
            data-testid="discovery-tab-local"
            className={`discovery-tab ${scopeTab === 'local' ? 'discovery-tab--active' : ''}`}
            onClick={() => onChangeScopeTab('local')}
          >
            <Server size={13} />
            <span>本机进程</span>
            <span className="discovery-tab-count">{safeLocalProcesses.length}</span>
          </button>

          <button
            type="button"
            role="tab"
            aria-selected={scopeTab === 'ldc'}
            data-testid="discovery-tab-ldc"
            className={`discovery-tab ${scopeTab === 'ldc' ? 'discovery-tab--active' : ''}`}
            onClick={() => onChangeScopeTab('ldc')}
          >
            <Globe size={13} />
            <span>跨板 LDC 远端节点（只读）</span>
            <span className="discovery-tab-count">{safeRemoteLdcProcesses.length}</span>
          </button>
        </div>

        <div className="discovery-filters">
          <div className="discovery-search-wrap">
            <Search size={13} className="discovery-search-icon" />
            <input
              type="text"
              className="discovery-search-input"
              data-testid="discovery-search-input"
              value={searchQuery}
              onChange={(e) => onChangeSearchQuery(e.target.value)}
              placeholder="搜索进程名、服务名、Proto 或 PID..."
            />
          </div>

          <select
            aria-label="按观测角色过滤"
            className="discovery-select"
            style={{ minWidth: 120 }}
            value={table.filters.role}
            onChange={(e) => table.setFilter('role', e.target.value)}
          >
            <option value="ALL">全部角色</option>
            <option value="SERVER">SERVER</option>
            <option value="CLIENT_ONLY">CLIENT_ONLY (纯客户端)</option>
            <option value="DUAL">DUAL</option>
          </select>

          <select
            aria-label="按传输制式过滤"
            className="discovery-select"
            style={{ minWidth: 110 }}
            value={table.filters.transport}
            onChange={(e) => table.setFilter('transport', e.target.value)}
          >
            <option value="ALL">全部制式</option>
            <option value="TCP">TCP</option>
            <option value="MESH">MESH</option>
          </select>

          {scopeTab !== 'ldc' && (
            <select
              aria-label="按纳管状态过滤"
              data-testid="discovery-enroll-filter"
              className="discovery-select"
              style={{ minWidth: 125 }}
              value={table.filters.enroll}
              onChange={(e) => table.setFilter('enroll', e.target.value)}
            >
              <option value="ALL">全部纳管态</option>
              <option value="UNENROLLED">未纳管</option>
              <option value="ENROLLED_DISARMED">已纳管·未布防</option>
              <option value="ARMED_READY">已布防·就绪</option>
              <option value="ARMED_NEED_RECONNECT">已布防·待重连</option>
            </select>
          )}

          <select
            aria-label="按身份匹配过滤"
            data-testid="discovery-identity-filter"
            className="discovery-select"
            style={{ minWidth: 115 }}
            value={table.filters.identity}
            onChange={(e) => table.setFilter('identity', e.target.value)}
          >
            <option value="ALL">全部匹配度</option>
            <option value="MATCHED">已匹配</option>
            <option value="AMBIGUOUS">歧义待选</option>
            <option value="LOW_CONFIDENCE">低置信</option>
            <option value="NEW">新发现</option>
          </select>

          <select
            aria-label="按待认领状态过滤"
            data-testid="discovery-unclaimed-filter"
            className="discovery-select"
            style={{ minWidth: 115 }}
            value={table.filters.unclaimed}
            onChange={(e) => table.setFilter('unclaimed', e.target.value)}
          >
            <option value="ALL">全部服务态</option>
            <option value="UNCLAIMED">含待认领服务</option>
          </select>

          {table.hasActiveFilter && (
            <button
              type="button"
              className="code-btn code-btn--secondary code-btn--xs"
              onClick={() => {
                onChangeSearchQuery('');
                table.resetFilters();
              }}
            >
              重置筛选
            </button>
          )}
        </div>
      </div>

      {scopeTab !== 'ldc' && filtered.length > pageItems.length && onToggleSelectAll && (
        <div
          style={{
            display: 'flex',
            alignItems: 'center',
            justifyContent: 'space-between',
            padding: '6px 12px',
            marginBottom: 8,
            borderRadius: 'var(--radius-sm, 6px)',
            background: 'var(--color-bg-surface)',
            border: '1px solid var(--color-border-subtle)',
            fontSize: 12,
            color: 'var(--color-text-secondary)',
          }}
        >
          <span>
            当前展示第 {table.page}/{table.totalPages} 页（共匹配 {filtered.length} 个进程，已勾选{' '}
            {selectedKeys?.size ?? 0} 个）
          </span>
          <div style={{ display: 'flex', gap: 8 }}>
            <button
              type="button"
              className="code-btn code-btn--secondary code-btn--xs"
              onClick={() =>
                onToggleSelectAll(
                  filtered.map(({ group }) => group.process_key),
                  true
                )
              }
            >
              勾选全部筛选结果 ({filtered.length})
            </button>
            {(selectedKeys?.size ?? 0) > 0 && (
              <button
                type="button"
                className="code-btn code-btn--secondary code-btn--xs"
                onClick={() =>
                  onToggleSelectAll(
                    filtered.map(({ group }) => group.process_key),
                    false
                  )
                }
              >
                清空勾选
              </button>
            )}
          </div>
        </div>
      )}

      {filtered.length === 0 ? (
        <div className="discovery-empty" data-testid="discovery-tree-empty">
          当前过滤条件下暂无匹配进程
        </div>
      ) : (
        <div className="discovery-table-wrap">
          <table className="discovery-table" data-testid="discovery-process-table">
            <thead>
              <tr>
                {scopeTab !== 'ldc' && (
                  <th style={{ width: 34 }}>
                    <input
                      type="checkbox"
                      aria-label="全选当前页本机进程"
                      checked={
                        pageItems.length > 0 &&
                        pageItems.every(({ group }) => Boolean(selectedKeys?.has(group.process_key)))
                      }
                      onChange={(e) => {
                        if (onToggleSelectAll) {
                          onToggleSelectAll(
                            pageItems.map(({ group }) => group.process_key),
                            e.target.checked
                          );
                        }
                      }}
                    />
                  </th>
                )}
                <th>进程主轴 / 多实例 PID</th>
                <th>观测角色</th>
                <th>纳管状态</th>
                <th>身份匹配</th>
                <th>传输制式</th>
                <th>提供服务数</th>
                <th>订阅下游数</th>
                {scopeTab !== 'ldc' && onOpenSimulationPlan && <th>操作</th>}
              </tr>
            </thead>
            <tbody>
              {pageItems.map(({ group, childMatched }) => {
                const pids = group.pids ?? [];
                const transports = group.observed_transports ?? [];
                const services = group.services ?? [];
                const subscriptions = group.subscriptions ?? [];
                const isExpanded =
                  manualExpanded[group.process_key] ??
                  (Boolean(searchQuery.trim()) && childMatched);
                const roleInfo = ROLE_META[group.observed_role] ?? ROLE_META.SERVER;
                const enrollInfo = ENROLL_META[group.enroll_status] ?? ENROLL_META.UNENROLLED;
                const idInfo = IDENTITY_META[group.identity_match] ?? IDENTITY_META.NEW;
                const pidBadgeText =
                  pids.length > 1
                    ? `${pids.length} PIDs · ${pids.join(', ')}`
                    : pids.length === 1
                    ? `PID ${pids[0]}`
                    : 'PID -';
                const canLinkClaim =
                  !group.is_remote_ldc &&
                  agentScope === 'SHARED' &&
                  group.enroll_status !== 'UNENROLLED' &&
                  Boolean(group.arch_process_id);
                const claimDisabledHint = canLinkClaim
                  ? ''
                  : getUnclaimDisabledHint(group, agentScope);
                const canLinkArm =
                  !group.is_remote_ldc &&
                  group.enroll_status === 'ENROLLED_DISARMED' &&
                  agentId !== undefined &&
                  agentId !== '';

                return (
                  <React.Fragment key={group.process_key}>
                    <tr
                      className="discovery-proc-row"
                      data-testid={`discovery-proc-row-${group.process_key}`}
                    >
                      {scopeTab !== 'ldc' && (
                        <td>
                          <input
                            type="checkbox"
                            aria-label={`选择进程 ${group.proc_name}`}
                            data-testid={`discovery-checkbox-${group.process_key}`}
                            checked={Boolean(selectedKeys?.has(group.process_key))}
                            onChange={() => {
                              if (onToggleSelectKey) {
                                onToggleSelectKey(group.process_key);
                              }
                            }}
                          />
                        </td>
                      )}
                      <td>
                        <div className="discovery-proc-name-cell">
                          <div className="discovery-proc-title-line">
                            <button
                              type="button"
                              className="discovery-expand-btn"
                              aria-label={isExpanded ? '收起进程明细' : '展开进程明细'}
                              data-testid={`discovery-expand-${group.process_key}`}
                              onClick={() => toggleExpand(group.process_key)}
                            >
                              {isExpanded ? <ChevronDown size={13} /> : <ChevronRight size={13} />}
                            </button>
                            <span className="discovery-proc-name">{group.proc_name}</span>
                            <span
                              className="discovery-pill discovery-pill--neutral discovery-mono"
                              data-testid={`discovery-pid-badge-${group.process_key}`}
                            >
                              {pidBadgeText}
                            </span>
                            {group.is_remote_ldc && group.remote_node && (
                              <span className="discovery-pill discovery-pill--info">
                                {`远端 ${group.remote_node} (只读)`}
                              </span>
                            )}
                          </div>
                          {group.cmdline && (
                            <div className="discovery-cmdline" title={group.cmdline}>
                              {group.cmdline}
                            </div>
                          )}
                          {group.exe_path && !group.cmdline?.includes(group.exe_path) && (
                            <div className="discovery-cmdline" title={group.exe_path}>
                              {`路径: ${group.exe_path}`}
                            </div>
                          )}
                        </div>
                      </td>
                      <td>
                        <span className={`discovery-pill ${roleInfo.cls}`}>{roleInfo.label}</span>
                      </td>
                      <td>
                        {group.is_remote_ldc ? (
                          <span className="discovery-pill discovery-pill--neutral">远端只读</span>
                        ) : canLinkArm ? (
                          renderNavLink(
                            resolve(buildAgentArmPath(agentId, agentScope, group.process_id)),
                            `discovery-pill ${enrollInfo.cls} discovery-pill--link`,
                            '前往「Agent 与进程」为该进程启用 ARMED 布防待命',
                            `discovery-arm-link-${group.process_key}`,
                            <>
                              <span>{enrollInfo.label}</span>
                              <ArrowUpRight size={11} />
                            </>
                          )
                        ) : (
                          <span className={`discovery-pill ${enrollInfo.cls}`}>
                            {enrollInfo.label}
                          </span>
                        )}
                      </td>
                      <td>
                        <div style={{ display: 'flex', flexDirection: 'column', gap: 4, alignItems: 'flex-start' }}>
                          <span className={`discovery-pill ${idInfo.cls}`}>
                            {idInfo.label}
                            {group.arch_process_code ? ` (${group.arch_process_code})` : ''}
                          </span>
                          {group.arch_process_id &&
                            recommendationsByProcessId?.[group.arch_process_id]?.map((rec) => (
                              <span
                                key={rec.rec_key}
                                className="discovery-pill discovery-pill--info"
                                data-testid={`discovery-rec-bubble-${rec.rec_key}`}
                                title={`${rec.binding_source} (${rec.confidence}): ${rec.evidence || rec.artifact_hint}`}
                                style={{ display: 'inline-flex', alignItems: 'center', gap: 4 }}
                              >
                                <span>
                                  推荐: {rec.module_name} ({rec.confidence})
                                </span>
                                {onConfirmRecommendation && (
                                  <button
                                    type="button"
                                    className="code-btn code-btn--primary code-btn--xs"
                                    disabled={confirmingRecKey === rec.rec_key}
                                    onClick={(e) => {
                                      e.stopPropagation();
                                      void onConfirmRecommendation(rec);
                                    }}
                                    data-testid={`discovery-confirm-rec-${rec.rec_key}`}
                                  >
                                    {confirmingRecKey === rec.rec_key ? '确认中...' : '一键绑定'}
                                  </button>
                                )}
                              </span>
                            ))}
                        </div>
                      </td>
                      <td>
                        <div style={{ display: 'flex', gap: 4, flexWrap: 'wrap' }}>
                          {transports.length === 0 ? (
                            <span className="discovery-pill discovery-pill--neutral">-</span>
                          ) : (
                            transports.map((tr) => (
                              <span
                                key={tr}
                                className={`discovery-pill ${
                                  tr === 'MESH'
                                    ? 'discovery-pill--primary'
                                    : 'discovery-pill--info'
                                }`}
                              >
                                {tr}
                              </span>
                            ))
                          )}
                        </div>
                      </td>
                      <td>
                        <span className="discovery-mono">
                          {services.length}
                          {group.unclaimed_service_count > 0 && (
                            <>
                              {' · '}
                              {canLinkClaim && group.arch_process_id ? (
                                renderNavLink(
                                  resolve(buildClaimInboxPath(group.arch_process_id)),
                                  'discovery-inline-link',
                                  '前往「待办与认领」认领该进程的待认领服务',
                                  `discovery-claim-link-${group.process_key}`,
                                  <>
                                    <span>{`${group.unclaimed_service_count} 待认领`}</span>
                                    <ArrowUpRight size={12} />
                                  </>
                                )
                              ) : (
                                <span title={claimDisabledHint}>
                                  {`${group.unclaimed_service_count} 待认领`}
                                </span>
                              )}
                            </>
                          )}
                        </span>
                      </td>
                      <td>
                        <span className="discovery-mono">{subscriptions.length}</span>
                      </td>
                      {scopeTab !== 'ldc' && onOpenSimulationPlan && (
                        <td>
                          {!group.is_remote_ldc && (
                            <button
                              type="button"
                              className="code-btn code-btn--secondary code-btn--xs"
                              data-testid={`discovery-sim-plan-btn-${group.process_key}`}
                              onClick={() => onOpenSimulationPlan(group)}
                            >
                              编排仿真任务
                            </button>
                          )}
                        </td>
                      )}
                    </tr>

                    {isExpanded && (
                      <tr
                        className="discovery-child-row"
                        data-testid={`discovery-child-row-${group.process_key}`}
                      >
                        <td colSpan={scopeTab !== 'ldc' ? (onOpenSimulationPlan ? 9 : 8) : 7}>
                          <div className="discovery-child-section">
                            {services.length > 0 && (
                              <div className="discovery-child-block">
                                <div className="discovery-child-heading">
                                  发布服务 ({services.length})
                                </div>
                                <table className="discovery-subtable">
                                  <thead>
                                    <tr>
                                      <th>CSG 64B 服务名</th>
                                      <th>制式 / 监听端点</th>
                                      <th>Proto 撮合</th>
                                      <th>逻辑认领</th>
                                      <th>多宿主</th>
                                      <th>订阅方数</th>
                                    </tr>
                                  </thead>
                                  <tbody>
                                    {services.map((svc) => {
                                      const endpoints = svc.endpoints ?? [];
                                      const parsedSvc = parseRuntimeServiceName(svc.service_name);
                                      const baseName =
                                        svc.base_service_name ||
                                        parsedSvc.baseServiceName ||
                                        svc.service_name;
                                      const instanceName =
                                        svc.instance_name ?? parsedSvc.instanceName;
                                      const isDefaultInst =
                                        svc.is_default_instance ?? parsedSvc.isDefaultInstance;
                                      const conflictCandidates = svc.proto_conflict_candidates ?? [];
                                      return (
                                        <tr key={svc.service_name}>
                                          <td className="discovery-mono">
                                            <div
                                              style={{ display: 'flex', alignItems: 'center', gap: '6px', flexWrap: 'wrap' }}
                                              title={svc.raw_service_name || svc.service_name}
                                            >
                                              <span>{baseName}</span>
                                              {instanceName && (
                                                <span
                                                  className={`discovery-pill ${
                                                    isDefaultInst
                                                      ? 'discovery-pill--neutral'
                                                      : 'discovery-pill--info'
                                                  }`}
                                                  title={
                                                    isDefaultInst
                                                      ? '默认同构实例'
                                                      : `运行期实例: ${instanceName}`
                                                  }
                                                >
                                                  {instanceName}
                                                </span>
                                              )}
                                            </div>
                                          </td>
                                          <td className="discovery-mono">
                                            {svc.transport}{' '}
                                            {endpoints.length > 0
                                              ? `· ${endpoints.join(', ')}`
                                              : ''}
                                          </td>
                                        <td>
                                          {svc.proto_match_status === 'EXACT' || svc.proto_service_name ? (
                                            <span className="discovery-pill discovery-pill--success">
                                              {`已匹配 (${svc.proto_service_name})`}
                                            </span>
                                          ) : conflictCandidates.length > 1 ? (
                                            <span
                                              className="discovery-pill discovery-pill--warning"
                                              title={`同名冲突候选: ${conflictCandidates.join(', ')}`}
                                            >
                                              {`同名冲突 (${conflictCandidates.length} 候选)`}
                                            </span>
                                          ) : svc.proto_suggested_name ? (
                                            <span
                                              className="discovery-pill discovery-pill--info"
                                              title={`置信度: ${svc.proto_match_confidence || 'HEURISTIC'}`}
                                            >
                                              {`建议: ${svc.proto_suggested_name}`}
                                            </span>
                                          ) : (
                                            <span className="discovery-pill discovery-pill--neutral">
                                              未匹配 .pb
                                            </span>
                                          )}
                                        </td>
                                        <td>
                                          {svc.claim_status === 'CLAIMED' ? (
                                            <span className="discovery-pill discovery-pill--success">
                                              {`已认领 (${svc.ssot_module_name || svc.ssot_module_code || '模块'})`}
                                            </span>
                                          ) : canLinkClaim && group.arch_process_id ? (
                                            renderNavLink(
                                              resolve(
                                                buildClaimInboxPath(
                                                  group.arch_process_id,
                                                  svc.service_name
                                                )
                                              ),
                                              'discovery-pill discovery-pill--neutral discovery-pill--link',
                                              '前往「待办与认领」认领此服务',
                                              `discovery-service-claim-link-${svc.service_name}`,
                                              <>
                                                <span>待认领</span>
                                                <ArrowUpRight size={11} />
                                              </>
                                            )
                                          ) : (
                                            <span
                                              className="discovery-pill discovery-pill--neutral"
                                              title={claimDisabledHint}
                                            >
                                              待认领
                                            </span>
                                          )}
                                        </td>
                                        <td>
                                          {svc.is_multi_host ? (
                                            <span className="discovery-pill discovery-pill--warning">
                                              多宿主
                                            </span>
                                          ) : (
                                            '单宿主'
                                          )}
                                        </td>
                                          <td className="discovery-mono">{svc.subscriber_count}</td>
                                        </tr>
                                      );
                                    })}
                                  </tbody>
                                </table>
                              </div>
                            )}

                            {subscriptions.length > 0 && (
                              <div className="discovery-child-block">
                                <div className="discovery-child-heading">
                                  下游订阅 ({subscriptions.length})
                                </div>
                                <table className="discovery-subtable">
                                  <thead>
                                    <tr>
                                      <th>订阅目标服务</th>
                                      <th>提供方解析</th>
                                      <th>提供方进程 / 远端节点</th>
                                      <th>端点</th>
                                    </tr>
                                  </thead>
                                  <tbody>
                                    {subscriptions.map((sub) => (
                                      <tr key={sub.service_name}>
                                        <td className="discovery-mono">{sub.service_name}</td>
                                        <td>
                                          <span
                                            className={`discovery-pill ${
                                              sub.provider_kind === 'LOCAL_ENROLLED'
                                                ? 'discovery-pill--success'
                                                : sub.provider_kind === 'REMOTE_LDC'
                                                ? 'discovery-pill--info'
                                                : sub.provider_kind === 'OFFLINE'
                                                ? 'discovery-pill--danger'
                                                : 'discovery-pill--warning'
                                            }`}
                                          >
                                            {PROVIDER_KIND_LABELS[sub.provider_kind] ||
                                              sub.provider_kind}
                                          </span>
                                        </td>
                                        <td>
                                          {sub.provider_proc_name || sub.remote_node || '-'}
                                        </td>
                                        <td className="discovery-mono">
                                          {sub.provider_endpoint || '-'}
                                        </td>
                                      </tr>
                                    ))}
                                  </tbody>
                                </table>
                              </div>
                            )}

                            {services.length === 0 && subscriptions.length === 0 && (
                              <div className="discovery-empty" style={{ padding: 12 }}>
                                该进程暂未发布或订阅任何 CSG 服务
                              </div>
                            )}
                          </div>
                        </td>
                      </tr>
                    )}
                  </React.Fragment>
                );
              })}
            </tbody>
          </table>
          <Pagination {...table.paginationProps} />
        </div>
      )}
    </div>
  );
};

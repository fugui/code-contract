import { ModuleLink } from '../../components/ModuleLink';
import React, { useCallback, useEffect, useMemo, useState } from 'react';
import {
  Check,
  ChevronDown,
  ChevronRight,
  Copy,
  HelpCircle,
  Info,
  Layers,
  RefreshCw,
  ShieldAlert,
  Sparkles,
  X,
} from 'lucide-react';
import { useUrlPagination } from '../../hooks/useUrlPagination';
import { Pagination } from '@code/common';
import * as catalogApi from '../../api/catalog';
import { parseRuntimeServiceName } from '../../utils/serviceName';
import { useToast } from '../../utils/toast';
import {
  RADAR_ALL_ORDER,
  RADAR_STATE_META,
  formatMatchConfidence,
  formatTransport,
  getClaimStatusMeta,
  getProtoStatusMeta,
  getRadarStateMeta,
} from '../../utils/catalogTerms';
import type {
  CatalogGoldenFilter,
  CatalogServicesResponseDTO,
  FiveStateRadarDTO,
  RadarState,
  UnifiedServiceCatalogDTO,
} from '../../types/catalog';

function ServiceAction({ item }: { item: UnifiedServiceCatalogDTO }) {
  const name = encodeURIComponent(item.service_name);
  const process = item.active_arch_process_ids?.length === 1 ? '&arch_process_id=' + item.active_arch_process_ids[0] : '';
  const inbox = (kind: string) => `/proto-catalog?catalog_view=inbox&kind=${kind}&search=${name}${process}`;
  const doc = '/proto-docs?service_name=' + encodeURIComponent(item.proto_service_name || item.service_name);
  const model = item.module_id ? '/architecture?module_id=' + item.module_id : '/architecture';
  const actions: Record<string, [string, string]> = {
    UNCLAIMED_ORPHAN: [inbox((item.active_arch_process_ids?.length ?? 0) > 1 ? 'MULTI_HOST' : 'UNCLAIMED'), '查看认领待办'],
    PLACEMENT_DRIFT: [inbox('PLACEMENT_DRIFT'), '核查部署'],
    SHADOW_LIVE: ['/proto-pipeline?stage=publish', '检查契约发布'],
    PHANTOM_PROTO: [doc, '核对接口定义'],
    VANISHED_CLAIMED: ['/discovery?search=' + name, '检查运行环境'],
    HEALTHY: [model, '查看架构模型'],
  };
  const [path, label] = actions[item.radar_state] || [model, '查看架构模型'];
  return <ModuleLink className="pdoc-deep-link" to={path}>{label}</ModuleLink>;
}

export interface UnifiedCatalogPaneProps {
  initialState?: string;
  initialGoldenFilter?: CatalogGoldenFilter;
  initialSearch?: string;
  initialData?: CatalogServicesResponseDTO | null;
  isAdmin?: boolean;
  onSearchChange?: (value: string) => void;
  onStateChange?: (nextState: string) => void;
  onGoldenFilterChange?: (nextFilter: CatalogGoldenFilter) => void;
}

const STATE_FILTER_TABS: Array<{ key: '' | RadarState; label: string; title: string }> = [
  { key: '', label: '全部目录契约', title: '展示全部契约与现网服务' },
  ...RADAR_ALL_ORDER.map((key) => ({
    key,
    label: RADAR_STATE_META[key].label,
    title: RADAR_STATE_META[key].summary,
  })),
];

function radarCountForKey(radar: FiveStateRadarDTO | undefined, key: '' | RadarState): number | null {
  if (!radar) return null;
  switch (key) {
    case '':
      return radar.total_catalog_services;
    case 'SHADOW_LIVE':
      return radar.shadow_live_count;
    case 'UNCLAIMED_ORPHAN':
      return radar.unclaimed_orphan_count;
    case 'PHANTOM_PROTO':
      return radar.phantom_proto_count;
    case 'VANISHED_CLAIMED':
      return radar.vanished_claimed_count;
    case 'PLACEMENT_DRIFT':
      return radar.placement_drift_count;
    default:
      return null;
  }
}

export const UnifiedCatalogPane: React.FC<UnifiedCatalogPaneProps> = ({
  initialState = '',
  initialGoldenFilter = '',
  initialSearch = '',
  initialData = null,
  isAdmin = false,
  onStateChange,
  onSearchChange,
  onGoldenFilterChange,
}) => {
  const toast = useToast();
  const { page, pageSize, setPage, setPageSize } = useUrlPagination({ defaultPageSize: 25 });

  const [stateFilter, setStateFilter] = useState<string>(initialState);
  const [goldenFilter, setGoldenFilter] = useState<CatalogGoldenFilter>(initialGoldenFilter);
  const [searchKeyword, setSearchKeyword] = useState<string>(initialSearch);
  const [loading, setLoading] = useState<boolean>(false);
  const [failed, setFailed] = useState(false);
  const [correlating, setCorrelating] = useState<boolean>(false);
  const [confirmingId, setConfirmingId] = useState<number | null>(null);
  const [showGlossary, setShowGlossary] = useState<boolean>(false);
  const [viewMode, setViewMode] = useState<'FLAT' | 'BY_CONTRACT'>('FLAT');
  const [collapsedContracts, setCollapsedContracts] = useState<Set<string>>(() => new Set());
  const [conflictSelections, setConflictSelections] = useState<Record<number, string>>({});
  const [data, setData] = useState<CatalogServicesResponseDTO | null>(initialData);

  useEffect(() => {
    setStateFilter(initialState);
  }, [initialState]);

  useEffect(() => {
    setGoldenFilter(initialGoldenFilter);
  }, [initialGoldenFilter]);

  useEffect(() => {
    setSearchKeyword(initialSearch);
  }, [initialSearch]);

  const catalogRequest = React.useRef(0);
  const loadCatalog = useCallback(async () => {
    const serial = ++catalogRequest.current;
    setFailed(false);
    setLoading(true);
    try {
      const resp = await catalogApi.listCatalogServices({
        state: stateFilter || undefined,
        golden_filter: goldenFilter || undefined,
        search: searchKeyword.trim() || undefined,
        page,
        page_size: pageSize,
      });
      if (serial === catalogRequest.current) setData(resp);
    } catch (err) {
      if (serial !== catalogRequest.current) return;
      setFailed(true);
      toast.error(err instanceof Error ? err.message : '加载服务状态失败');
    } finally {
      if (serial === catalogRequest.current) setLoading(false);
    }
  }, [stateFilter, goldenFilter, searchKeyword, page, pageSize, toast]);

  useEffect(() => {
    if (
      initialData !== null &&
      stateFilter === initialState &&
      goldenFilter === initialGoldenFilter &&
      searchKeyword === initialSearch &&
      page === 1
    ) {
      return;
    }
    void loadCatalog();
  }, [
    initialData,
    stateFilter,
    initialState,
    goldenFilter,
    initialGoldenFilter,
    searchKeyword,
    initialSearch,
    page,
    loadCatalog,
  ]);

  const handleCorrelate = async () => {
    setCorrelating(true);
    try {
      const res = await catalogApi.correlateCatalogServices();
      toast.success(`匹配完成：精确自动绑定 ${res.exact_matched} 条，待确认建议 ${res.suggested_count} 条`);
      await loadCatalog();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '执行 .pb 匹配失败');
    } finally {
      setCorrelating(false);
    }
  };

  const handleConfirmProto = async (item: UnifiedServiceCatalogDTO, explicitProtoName?: string) => {
    const targetProto = (explicitProtoName ?? item.proto_suggested_name)?.trim();
    if (!targetProto) return;
    setConfirmingId(item.id);
    try {
      await catalogApi.confirmCatalogServiceProto(item.id, targetProto);
      toast.success(`已确认绑定 .pb 契约 ${targetProto}（索引将自动生效）`);
      await loadCatalog();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '绑定 .pb 契约失败');
    } finally {
      setConfirmingId(null);
    }
  };

  const handleCopyServiceName = async (rawName: string) => {
    try {
      if (typeof navigator !== 'undefined' && navigator.clipboard?.writeText) {
        await navigator.clipboard.writeText(rawName);
      }
      toast.success(`已复制运行期服务名: ${rawName}`);
    } catch {
      toast.info(rawName);
    }
  };

  const renderOwnershipCell = (item: UnifiedServiceCatalogDTO) => {
    const claimMeta = getClaimStatusMeta(item.claim_status);
    const isSubsystemFallback = item.owner_match_status === 'MATCHED_SUBSYSTEM_FALLBACK';
    const fallbackTitle = [
      item.design_owner_subsystem_name ? `所属子系统: ${item.design_owner_subsystem_name}` : '',
      item.owner_gap_reason ? `缺口原因: ${item.owner_gap_reason}` : '',
    ]
      .filter(Boolean)
      .join(' · ');

    return (
      <td>
        <div className="ucat-badge-group">
          <span
            className={`ucat-badge ucat-badge--${claimMeta.tone}`}
            title={claimMeta.desc}
          >
            {claimMeta.label}
          </span>
          {item.auto_claimed && (
            <span
              className="ucat-badge ucat-badge--success"
              data-testid={`catalog-auto-claimed-${item.id}`}
              title="基于设计期 Proto 归属与宿主供给线索高置信自动认领 (ADR-38)"
            >
              自动认领
            </span>
          )}
          {item.claim_locked && (
            <span
              className="ucat-badge ucat-badge--neutral"
              data-testid={`catalog-claim-locked-${item.id}`}
              title="已人工裁决/取消认领锁定，免疫后续自动认领覆盖 (ADR-38)"
            >
              人工锁定
            </span>
          )}
          {item.claim_status !== 'CLAIMED' && item.design_owner_module_name && (
            <span
              className="ucat-badge ucat-badge--info"
              data-testid={`catalog-design-owner-${item.id}`}
              title={`设计期 Proto 归属模块: ${item.design_owner_module_name}${
                item.design_owner_module_code ? ` (${item.design_owner_module_code})` : ''
              }`}
            >
              设计期归属: {item.design_owner_module_name}
            </span>
          )}
          {isSubsystemFallback && (
            <span
              className="ucat-badge ucat-badge--warning"
              data-testid={`catalog-subsystem-fallback-${item.id}`}
              title={fallbackTitle || '已命中所属子系统仓库，待补充模块 subdir 归属规则'}
            >
              子系统托底 · 待补模块
            </span>
          )}
        </div>
        {item.module_name && (
          <div className="ucat-subtext">
            {item.module_name}
            {item.module_code ? ` (${item.module_code})` : ''}
          </div>
        )}
        {!item.module_name && item.design_owner_subsystem_name && (
          <div className="ucat-subtext">子系统: {item.design_owner_subsystem_name}</div>
        )}
      </td>
    );
  };

  const items = useMemo(() => data?.items ?? [], [data]);
  const groupedContracts = useMemo(() => {
    const map = new Map<string, UnifiedServiceCatalogDTO[]>();
    for (const item of items) {
      const key =
        item.proto_service_name?.trim() ||
        item.proto_suggested_name?.trim() ||
        '(未匹配 .pb 契约)';
      const list = map.get(key) ?? [];
      list.push(item);
      map.set(key, list);
    }
    return Array.from(map.entries()).map(([contractName, list]) => ({
      contractName,
      items: list,
    }));
  }, [items]);
  const total = data?.total ?? 0;
  const radar = data?.radar;
  const activeStateMeta = stateFilter ? getRadarStateMeta(stateFilter) : null;

  return (
    <div className="ucat-pane" data-testid="unified-catalog-pane">
      <div className="ucat-toolbar">
        <div className="ucat-state-pills" role="group" aria-label="契约健康状态筛选">
          {STATE_FILTER_TABS.map((tab) => {
            const active = stateFilter === tab.key;
            const cnt = radarCountForKey(radar, tab.key);
            return (
              <button
                key={tab.key || 'ALL'}
                type="button"
                title={tab.title}
                data-testid={`catalog-state-filter-${tab.key || 'ALL'}`}
                className={`code-pill-btn ${active ? 'code-pill-btn--active' : ''}`}
                onClick={() => {
                  setStateFilter(tab.key);
                  if (onStateChange) onStateChange(tab.key);
                  else setPage(1);
                }}
              >
                <span>{tab.label}</span>
                {cnt !== null && <span className="ucat-pill-count">{cnt}</span>}
              </button>
            );
          })}
        </div>

        <div className="ucat-toolbar-right">
          <button
            type="button"
            className={`code-btn code-btn--sm ${
              goldenFilter === 'UNPROTECTED_CLAIMED' ? 'code-btn--primary' : 'code-btn--secondary'
            }`}
            data-testid="catalog-unprotected-claimed-toggle"
            aria-pressed={goldenFilter === 'UNPROTECTED_CLAIMED'}
            onClick={() => {
              const next: CatalogGoldenFilter =
                goldenFilter === 'UNPROTECTED_CLAIMED' ? '' : 'UNPROTECTED_CLAIMED';
              setGoldenFilter(next);
              if (onGoldenFilterChange) onGoldenFilterChange(next);
              else setPage(1);
            }}
          >
            <ShieldAlert size={13} />
            <span>仅看无黄金保护的已认领服务</span>
          </button>
          <input
            type="search"
            className="code-input ucat-search-input"
            value={searchKeyword}
            onChange={(e) => {
              setSearchKeyword(e.target.value);
              if (onSearchChange) onSearchChange(e.target.value);
              else setPage(1);
            }}
            placeholder="搜索现网服务名 / Proto / 模块..."
          />
          <button
            type="button"
            className={`code-btn code-btn--sm ${viewMode === 'BY_CONTRACT' ? 'code-btn--primary' : 'code-btn--secondary'}`}
            data-testid="catalog-view-grouped"
            aria-pressed={viewMode === 'BY_CONTRACT'}
            onClick={() => setViewMode((prev) => (prev === 'FLAT' ? 'BY_CONTRACT' : 'FLAT'))}
            title="切换平铺视图与按 .pb 契约分组视图"
          >
            <Layers size={13} />
            <span>{viewMode === 'BY_CONTRACT' ? '按 .pb 契约分组' : '平铺列表'}</span>
          </button>
          <button
            type="button"
            className={`code-btn code-btn--sm ${showGlossary ? 'code-btn--primary' : 'code-btn--secondary'}`}
            data-testid="catalog-glossary-toggle"
            aria-expanded={showGlossary}
            onClick={() => setShowGlossary((prev) => !prev)}
            title="查看各健康状态含义与排查建议"
          >
            <HelpCircle size={13} />
            <span>状态说明</span>
          </button>
          <button
            type="button"
            className="code-btn code-btn--secondary code-btn--sm"
            onClick={() => void loadCatalog()}
            disabled={loading}
          >
            <RefreshCw size={13} />
            <span>刷新</span>
          </button>
          <button
            type="button"
            className="code-btn code-btn--primary code-btn--sm"
            data-testid="catalog-correlate-btn"
            title="按精确名称、命名规则、RPC 方法指纹三级自动匹配 .pb 契约"
            onClick={() => void handleCorrelate()}
            disabled={correlating}
          >
            <Sparkles size={13} />
            <span>{correlating ? '匹配计算中...' : '一键匹配 .pb 契约'}</span>
          </button>
        </div>
      </div>

      {activeStateMeta && (
        <div
          className={`ucat-state-callout ucat-state-callout--${activeStateMeta.badgeTone}`}
          data-testid="catalog-active-state-callout"
        >
          <Info size={15} className="ucat-state-callout__icon" />
          <div className="ucat-state-callout__body">
            <strong>{activeStateMeta.label}：</strong>
            <span>{activeStateMeta.detail || activeStateMeta.summary}</span>
          </div>
        </div>
      )}

      {showGlossary && (
        <div className="ucat-glossary-panel" data-testid="catalog-glossary-panel">
          <div className="ucat-glossary-header">
            <div className="ucat-glossary-title">
              <HelpCircle size={14} />
              <span>契约健康状态说明（基于共享权威环境实时判定）</span>
            </div>
            <button
              type="button"
              className="code-btn code-btn--secondary code-btn--xs"
              onClick={() => setShowGlossary(false)}
            >
              <X size={12} />
              <span>收起</span>
            </button>
          </div>
          <div className="ucat-glossary-grid">
            {RADAR_ALL_ORDER.map((stateKey) => {
              const meta = RADAR_STATE_META[stateKey];
              return (
                <div key={stateKey} className="ucat-glossary-item">
                  <div className="ucat-glossary-item__head">
                    <span className={`ucat-badge ucat-badge--${meta.badgeTone}`}>
                      {meta.label}
                    </span>
                    <span className="ucat-glossary-item__summary">{meta.summary}</span>
                  </div>
                  <div className="ucat-glossary-item__detail">{meta.detail}</div>
                </div>
              );
            })}
          </div>
        </div>
      )}

      <div className="ucat-table-card">
        <table className="code-table ucat-table" data-testid="unified-catalog-table">
          <thead>
            <tr>
              <th>
                <span title="现网 CSG 注册的 64 字节服务名">现网服务名</span>
              </th>
              <th>逻辑认领</th>
              <th>.pb 契约匹配状态</th>
              <th>
                <span title="团队共享（SHARED）权威环境中的活跃运行实例数及传输协议">
                  共享环境运行实例
                </span>
              </th>
              <th>健康状态</th>
              <th>黄金用例覆盖</th>
              <th>最近权威回归</th>
              <th style={{ textAlign: 'right' }}>操作</th>
            </tr>
          </thead>
          <tbody>
            {loading ? (
              <tr>
                <td colSpan={8} className="ucat-empty-cell">
                  正在加载统一契约服务目录...
                </td>
              </tr>
            ) : failed ? (
              <tr><td colSpan={8} className="ucat-empty-cell" role="alert">
                无法加载服务状态。
                <button className="btn btn-secondary btn-sm" type="button" onClick={() => void loadCatalog()}>重试</button>
              </td></tr>
            ) : items.length === 0 ? (
              <tr>
                <td colSpan={8} className="ucat-empty-cell">
                  {stateFilter || goldenFilter || searchKeyword || page > 1
                    ? <>没有匹配的服务。<ModuleLink to="/proto-catalog">清除筛选</ModuleLink></>
                    : <>还没有服务。<ModuleLink to="/proto-pipeline">导入契约</ModuleLink> 或 <ModuleLink to="/discovery">发现现网服务</ModuleLink></>}
                </td>
              </tr>
            ) : viewMode === 'BY_CONTRACT' ? (
              groupedContracts.map((grp) => {
                const isCollapsed = collapsedContracts.has(grp.contractName);
                return (
                  <React.Fragment key={grp.contractName}>
                    <tr
                      className="ucat-contract-group-row"
                      data-testid={`catalog-contract-group-${grp.contractName}`}
                    >
                      <td colSpan={8}>
                        <button
                          type="button"
                          className="code-btn code-btn--ghost code-btn--xs"
                          onClick={() =>
                            setCollapsedContracts((prev) => {
                              const next = new Set(prev);
                              if (next.has(grp.contractName)) {
                                next.delete(grp.contractName);
                              } else {
                                next.add(grp.contractName);
                              }
                              return next;
                            })
                          }
                        >
                          {isCollapsed ? <ChevronRight size={14} /> : <ChevronDown size={14} />}
                          <span className="ucat-mono" style={{ fontWeight: 600 }}>
                            {grp.contractName}
                          </span>
                          <span className="ucat-badge ucat-badge--neutral">
                            {grp.items.length} 个实例
                          </span>
                        </button>
                      </td>
                    </tr>
                    {!isCollapsed &&
                      grp.items.map((item) => {
                        const parsed = parseRuntimeServiceName(item.service_name);
                        const baseName = item.base_service_name || parsed.baseServiceName || item.service_name;
                        const instanceName = item.instance_name ?? parsed.instanceName;
                        const isDefaultInst = item.is_default_instance ?? parsed.isDefaultInstance;
                        const conflicts = item.proto_conflict_candidates ?? [];
                        const hasConflict = conflicts.length > 1;
                        const selectedConflict = conflictSelections[item.id] ?? conflicts[0] ?? '';
                        const canConfirm =
                          item.proto_status === 'SUGGESTED' &&
                          Boolean(item.proto_suggested_name) &&
                          (item.claim_status !== 'CLAIMED' || isAdmin);
                        const protoMeta = getProtoStatusMeta(item.proto_status);
                        const radarMeta = getRadarStateMeta(item.radar_state);
                        const extraStates = (item.radar_states ?? []).filter(
                          (st, idx, arr) => Boolean(st) && st !== item.radar_state && arr.indexOf(st) === idx
                        );
                        return (
                          <tr
                            key={`${grp.contractName}-${item.id}-${item.service_name}`}
                            data-testid={`catalog-row-${item.id}`}
                          >
                            <td className="ucat-mono">
                              <div style={{ display: 'flex', alignItems: 'center', gap: '6px', flexWrap: 'wrap' }}>
                                <span title={item.service_name}>{baseName}</span>
                                {instanceName && (
                                  <span
                                    className={`ucat-badge ${
                                      isDefaultInst ? 'ucat-badge--neutral' : 'ucat-badge--info'
                                    }`}
                                    title={isDefaultInst ? '默认同构实例' : `运行期实例: ${instanceName}`}
                                  >
                                    {instanceName}
                                  </span>
                                )}
                                <button
                                  type="button"
                                  className="code-btn code-btn--ghost code-btn--xs"
                                  title={`复制完整服务名: ${item.service_name}`}
                                  aria-label={`复制服务名 ${item.service_name}`}
                                  onClick={() => void handleCopyServiceName(item.service_name)}
                                >
                                  <Copy size={11} />
                                </button>
                              </div>
                              {item.recent_rpc_count > 0 && (
                                <div className="ucat-subtext">近期调用 {item.recent_rpc_count} 条</div>
                              )}
                            </td>
                            {renderOwnershipCell(item)}
                            <td>
                              {hasConflict ? (
                                <div style={{ display: 'flex', flexDirection: 'column', gap: '4px' }}>
                                  <span className="ucat-badge ucat-badge--warning">
                                    同名冲突 ({conflicts.length} 候选)
                                  </span>
                                  <div style={{ display: 'flex', gap: '4px', alignItems: 'center' }}>
                                    <select
                                      className="code-input"
                                      style={{ maxWidth: '200px', fontSize: '0.75rem', padding: '2px 6px' }}
                                      value={selectedConflict}
                                      data-testid={`catalog-conflict-select-${item.id}`}
                                      onChange={(e) =>
                                        setConflictSelections((prev) => ({
                                          ...prev,
                                          [item.id]: e.target.value,
                                        }))
                                      }
                                    >
                                      {conflicts.map((cand) => (
                                        <option key={cand} value={cand}>
                                          {cand}
                                        </option>
                                      ))}
                                    </select>
                                    <button
                                      type="button"
                                      className="code-btn code-btn--primary code-btn--xs"
                                      data-testid={`catalog-conflict-confirm-${item.id}`}
                                      disabled={!selectedConflict || confirmingId === item.id}
                                      onClick={() => void handleConfirmProto(item, selectedConflict)}
                                    >
                                      绑定
                                    </button>
                                  </div>
                                </div>
                              ) : (
                                <>
                                  <span className={`ucat-badge ucat-badge--${protoMeta.tone}`}>
                                    {protoMeta.label}
                                  </span>
                                  {item.proto_service_name && (
                                    <div className="ucat-mono ucat-subtext">{item.proto_service_name}</div>
                                  )}
                                  {item.proto_suggested_name && (
                                    <div className="ucat-mono ucat-subtext">
                                      建议（{formatMatchConfidence(item.proto_match_confidence)}）：
                                      {item.proto_suggested_name}
                                    </div>
                                  )}
                                </>
                              )}
                            </td>
                            <td>
                              <span className="ucat-mono">{`${item.shared_placement_count} 个实例`}</span>
                              {item.transports && item.transports.length > 0 && (
                                <div className="ucat-subtext">
                                  {item.transports.map(formatTransport).join(' / ')}
                                </div>
                              )}
                            </td>
                            <td>
                              <div className="ucat-badge-group">
                                <span
                                  className={`ucat-badge ucat-badge--${radarMeta.badgeTone}`}
                                  title={radarMeta.summary}
                                >
                                  {radarMeta.label}
                                </span>
                                {extraStates.map((st) => {
                                  const extraMeta = getRadarStateMeta(st);
                                  return (
                                    <span
                                      key={st}
                                      className={`ucat-badge ucat-badge--${extraMeta.badgeTone}`}
                                      title={extraMeta.summary}
                                    >
                                      {extraMeta.label}
                                    </span>
                                  );
                                })}
                              </div>
                            </td>
                            <td>
                              <span className="ucat-mono">
                                {`${item.golden_suite_count ?? 0} 套件 / ${Math.round((item.golden_method_coverage ?? 0) * 100)}%`}
                              </span>
                              {(item.golden_item_count ?? 0) > 0 && (
                                <div className="ucat-subtext">{item.golden_item_count} 条基准用例</div>
                              )}
                            </td>
                            <td>
                              {item.latest_regression_status ? (
                                <span
                                  className={`ucat-badge ${
                                    item.latest_regression_status === 'PASS'
                                      ? 'ucat-badge--success'
                                      : 'ucat-badge--danger'
                                  }`}
                                >
                                  {item.latest_regression_status}
                                </span>
                              ) : (
                                <span className="ucat-subtext">暂无</span>
                              )}
                            </td>
                            <td style={{ textAlign: 'right' }}>
                              {canConfirm ? (
                                <button
                                  type="button"
                                  className="code-btn code-btn--primary code-btn--xs"
                                  data-testid={`confirm-proto-btn-${item.id}`}
                                  disabled={confirmingId === item.id}
                                  onClick={() => void handleConfirmProto(item)}
                                >
                                  <Check size={12} />
                                  <span>
                                    {confirmingId === item.id ? '确认中...' : '确认采用建议'}
                                  </span>
                                </button>
                              ) : item.proto_status === 'SUGGESTED' ? (
                                <span className="ucat-subtext">需模块主管/管理员确认</span>
                              ) : (
                                <ServiceAction item={item} />
                              )}
                            </td>
                          </tr>
                        );
                      })}
                  </React.Fragment>
                );
              })
            ) : (
              items.map((item) => {
                const parsed = parseRuntimeServiceName(item.service_name);
                const baseName = item.base_service_name || parsed.baseServiceName || item.service_name;
                const instanceName = item.instance_name ?? parsed.instanceName;
                const isDefaultInst = item.is_default_instance ?? parsed.isDefaultInstance;
                const conflicts = item.proto_conflict_candidates ?? [];
                const hasConflict = conflicts.length > 1;
                const selectedConflict = conflictSelections[item.id] ?? conflicts[0] ?? '';
                const canConfirm =
                  item.proto_status === 'SUGGESTED' &&
                  Boolean(item.proto_suggested_name) &&
                  (item.claim_status !== 'CLAIMED' || isAdmin);
                const protoMeta = getProtoStatusMeta(item.proto_status);
                const radarMeta = getRadarStateMeta(item.radar_state);
                const extraStates = (item.radar_states ?? []).filter(
                  (st, idx, arr) => Boolean(st) && st !== item.radar_state && arr.indexOf(st) === idx
                );
                return (
                  <tr
                    key={`${item.id}-${item.service_name}`}
                    data-testid={`catalog-row-${item.id}`}
                  >
                    <td className="ucat-mono">
                      <div style={{ display: 'flex', alignItems: 'center', gap: '6px', flexWrap: 'wrap' }}>
                        <span title={item.service_name}>{baseName}</span>
                        {instanceName && (
                          <span
                            className={`ucat-badge ${
                              isDefaultInst ? 'ucat-badge--neutral' : 'ucat-badge--info'
                            }`}
                            title={isDefaultInst ? '默认同构实例' : `运行期实例: ${instanceName}`}
                          >
                            {instanceName}
                          </span>
                        )}
                        <button
                          type="button"
                          className="code-btn code-btn--ghost code-btn--xs"
                          title={`复制完整服务名: ${item.service_name}`}
                          aria-label={`复制服务名 ${item.service_name}`}
                          onClick={() => void handleCopyServiceName(item.service_name)}
                        >
                          <Copy size={11} />
                        </button>
                      </div>
                      {item.recent_rpc_count > 0 && (
                        <div className="ucat-subtext">近期调用 {item.recent_rpc_count} 条</div>
                      )}
                    </td>
                    {renderOwnershipCell(item)}
                    <td>
                      {hasConflict ? (
                        <div style={{ display: 'flex', flexDirection: 'column', gap: '4px' }}>
                          <span className="ucat-badge ucat-badge--warning">
                            同名冲突 ({conflicts.length} 候选)
                          </span>
                          <div style={{ display: 'flex', gap: '4px', alignItems: 'center' }}>
                            <select
                              className="code-input"
                              style={{ maxWidth: '200px', fontSize: '0.75rem', padding: '2px 6px' }}
                              value={selectedConflict}
                              data-testid={`catalog-conflict-select-${item.id}`}
                              onChange={(e) =>
                                setConflictSelections((prev) => ({
                                  ...prev,
                                  [item.id]: e.target.value,
                                }))
                              }
                            >
                              {conflicts.map((cand) => (
                                <option key={cand} value={cand}>
                                  {cand}
                                </option>
                              ))}
                            </select>
                            <button
                              type="button"
                              className="code-btn code-btn--primary code-btn--xs"
                              data-testid={`catalog-conflict-confirm-${item.id}`}
                              disabled={!selectedConflict || confirmingId === item.id}
                              onClick={() => void handleConfirmProto(item, selectedConflict)}
                            >
                              绑定
                            </button>
                          </div>
                        </div>
                      ) : (
                        <>
                          <span className={`ucat-badge ucat-badge--${protoMeta.tone}`}>
                            {protoMeta.label}
                          </span>
                          {item.proto_service_name && (
                            <div className="ucat-mono ucat-subtext">{item.proto_service_name}</div>
                          )}
                          {item.proto_suggested_name && (
                            <div className="ucat-mono ucat-subtext">
                              建议（{formatMatchConfidence(item.proto_match_confidence)}）：
                              {item.proto_suggested_name}
                            </div>
                          )}
                        </>
                      )}
                    </td>
                    <td>
                      <span className="ucat-mono">{`${item.shared_placement_count} 个实例`}</span>
                      {item.transports && item.transports.length > 0 && (
                        <div className="ucat-subtext">
                          {item.transports.map(formatTransport).join(' / ')}
                        </div>
                      )}
                    </td>
                    <td>
                      <div className="ucat-badge-group">
                        <span
                          className={`ucat-badge ucat-badge--${radarMeta.badgeTone}`}
                          title={radarMeta.summary}
                        >
                          {radarMeta.label}
                        </span>
                        {extraStates.map((st) => {
                          const extraMeta = getRadarStateMeta(st);
                          return (
                            <span
                              key={st}
                              className={`ucat-badge ucat-badge--${extraMeta.badgeTone}`}
                              title={extraMeta.summary}
                            >
                              {extraMeta.label}
                            </span>
                          );
                        })}
                      </div>
                    </td>
                    <td>
                      <span className="ucat-mono">
                        {`${item.golden_suite_count ?? 0} 套件 / ${Math.round((item.golden_method_coverage ?? 0) * 100)}%`}
                      </span>
                      {(item.golden_item_count ?? 0) > 0 && (
                        <div className="ucat-subtext">{item.golden_item_count} 条基准用例</div>
                      )}
                    </td>
                    <td>
                      {item.latest_regression_status ? (
                        <span
                          className={`ucat-badge ${
                            item.latest_regression_status === 'PASS'
                              ? 'ucat-badge--success'
                              : 'ucat-badge--danger'
                          }`}
                        >
                          {item.latest_regression_status}
                        </span>
                      ) : (
                        <span className="ucat-subtext">暂无</span>
                      )}
                    </td>
                    <td style={{ textAlign: 'right' }}>
                      {canConfirm ? (
                        <button
                          type="button"
                          className="code-btn code-btn--primary code-btn--xs"
                          data-testid={`confirm-proto-btn-${item.id}`}
                          disabled={confirmingId === item.id}
                          onClick={() => void handleConfirmProto(item)}
                        >
                          <Check size={12} />
                          <span>
                            {confirmingId === item.id ? '确认中...' : '确认采用建议'}
                          </span>
                        </button>
                      ) : item.proto_status === 'SUGGESTED' ? (
                        <span className="ucat-subtext">需模块主管/管理员确认</span>
                      ) : (
                        <ServiceAction item={item} />
                      )}
                    </td>
                  </tr>
                );
              })
            )}
          </tbody>
        </table>

        {total > 0 && (
          <div className="ucat-pagination-wrap">
            <Pagination
              page={page}
              pageSize={pageSize}
              totalItems={total}
              onPageChange={setPage}
              onPageSizeChange={setPageSize}
              pageSizeOptions={[15, 25, 50, 100]}
            />
          </div>
        )}
      </div>
    </div>
  );
};

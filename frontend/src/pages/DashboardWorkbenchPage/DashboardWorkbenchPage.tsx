import { useSearchParams } from 'react-router-dom';
import { preference, useWorkspaceKey } from '../../hooks/useRecent';
import { TaskHome } from './TaskHome';
import React, { useCallback, useEffect, useState } from 'react';
import {
  ShieldCheck,
  AlertTriangle,
  Radar,
  FileQuestion,
  History,
  ArrowUpRight,
  RefreshCw,
  CheckCircle2,
} from 'lucide-react';
import { listSubsystems } from '../../api/arch';
import { fetchDashboardOverview } from '../../api/dashboard';
import { ModuleLink } from '../../components/ModuleLink';
import { useProductContext } from '../../context/ProductContext';
import { useModuleNavigate } from '../../hooks/useModulePath';
import type { Subsystem } from '../../types/arch';
import type {
  DashboardOverviewDTO,
  HealthGrade,
  HealthScoreDTO,
  DriftRadarDTO,
  ContractAssetsDTO,
  RegressionDefenseDTO,
} from '../../types/dashboard';
import { StaticComplianceCard } from './StaticComplianceCard';
import { FiveStateRadarCard } from './FiveStateRadarCard';
import { EventChannelCard } from './EventChannelCard';
import './dashboard.css';

const GRADE_MAP: Record<HealthGrade, { label: string; className: string }> = {
  EXCELLENT: { label: '优秀 (EXCELLENT)', className: 'dashboard-badge--excellent' },
  GOOD: { label: '良好 (GOOD)', className: 'dashboard-badge--good' },
  SUBHEALTH: { label: '亚健康 (SUBHEALTH)', className: 'dashboard-badge--subhealth' },
  CRITICAL: { label: '高危 (CRITICAL)', className: 'dashboard-badge--critical' },
};

const GAUGE_CLASS_MAP: Record<HealthGrade, string> = {
  EXCELLENT: 'dashboard-score-gauge--excellent',
  GOOD: 'dashboard-score-gauge--good',
  SUBHEALTH: 'dashboard-score-gauge--subhealth',
  CRITICAL: 'dashboard-score-gauge--critical',
};

export interface HealthScoreCardProps {
  healthScore: HealthScoreDTO;
  hasEvaluations?: boolean;
}

export const HealthScoreCard: React.FC<HealthScoreCardProps> = ({
  healthScore,
  hasEvaluations = true,
}) => {
  const gradeInfo = GRADE_MAP[healthScore.grade] || GRADE_MAP.EXCELLENT;
  const gaugeClass = GAUGE_CLASS_MAP[healthScore.grade] || GAUGE_CLASS_MAP.EXCELLENT;

  return (
    <section className="dashboard-card" data-testid="dashboard-health-card">
      <div className="dashboard-card__header">
        <h2 className="dashboard-card__title">
          <ShieldCheck size={18} />
          <span>微服务契约健康指数</span>
        </h2>
        <span className={`dashboard-badge ${gradeInfo.className}`}>
          {gradeInfo.label}
        </span>
      </div>

      <div className="dashboard-card__body">
        <div className="dashboard-score-overview">
          <div className={`dashboard-score-gauge ${gaugeClass}`}>
            <span className="dashboard-score-value">{healthScore.total}</span>
            <span className="dashboard-score-label">总健康分{!hasEvaluations && ' · 回归未验证'}</span>
          </div>

          <div className="dashboard-score-meta">
            <div className="dashboard-subscore-bar-group">
              {/* 架构防漂移子分 */}
              <div className="dashboard-subscore-item">
                <div className="dashboard-subscore-header">
                  <span>架构防漂移子分 (权重 40)</span>
                  <strong>{`${healthScore.arch_sub_score} / 40`}</strong>
                </div>
                <div className="dashboard-progress-track">
                  <div
                    className="dashboard-progress-fill dashboard-progress-fill--arch"
                    style={{ width: `${(healthScore.arch_sub_score / 40) * 100}%` }}
                  />
                </div>
              </div>

              {/* 契约资产认领子分 */}
              <div className="dashboard-subscore-item">
                <div className="dashboard-subscore-header">
                  <span>契约资产认领子分 (权重 30)</span>
                  <strong>{`${healthScore.asset_sub_score} / 30`}</strong>
                </div>
                <div className="dashboard-progress-track">
                  <div
                    className="dashboard-progress-fill dashboard-progress-fill--asset"
                    style={{ width: `${(healthScore.asset_sub_score / 30) * 100}%` }}
                  />
                </div>
              </div>

              {/* 回归子分 */}
              <div className="dashboard-subscore-item">
                <div className="dashboard-subscore-header">
                  <span>
                    回归子分 (权重 30)
                    {!hasEvaluations && (
                      <span
                        className="dashboard-badge dashboard-badge--subhealth"
                        style={{ marginLeft: '0.5rem' }}
                        title="近 30 天暂无黄金套件或 CI 门禁终态评估，暂按兼容基线 30 分计入"
                      >
                        未验证
                      </span>
                    )}
                  </span>
                  <strong>{`${healthScore.regression_sub_score} / 30`}</strong>
                </div>
                <div className="dashboard-progress-track">
                  <div
                    className="dashboard-progress-fill dashboard-progress-fill--reg"
                    style={{ width: `${(healthScore.regression_sub_score / 30) * 100}%` }}
                  />
                </div>
              </div>
            </div>
          </div>
        </div>

        {/* 结构化整改治理行动指南 */}
        <div className="dashboard-hints-container">
          {healthScore.action_hints.length === 0 ? (
            <div className="dashboard-hint-box dashboard-hint-box--healthy">
              <CheckCircle2 size={16} />
              <span>{hasEvaluations ? '当前范围暂无整改建议' : '回归尚未验证'}</span>
            </div>
          ) : (
            healthScore.action_hints.map((hint, idx) => (
              <div key={idx} className="dashboard-hint-box">
                <AlertTriangle size={16} style={{ flexShrink: 0, marginTop: '2px' }} />
                <span>{hint}</span>
              </div>
            ))
          )}
        </div>
      </div>
    </section>
  );
};

export interface DriftRadarCardProps {
  driftRadar: DriftRadarDTO;
  onNavigateTopology: (id?: number) => void;
}

export const DriftRadarCard: React.FC<DriftRadarCardProps> = ({ driftRadar, onNavigateTopology }) => {
  return (
    <section className="dashboard-card" data-testid="dashboard-drift-radar">
      <div className="dashboard-card__header">
        <h2 className="dashboard-card__title">
          <Radar size={18} />
          <span>架构漂移雷达</span>
        </h2>
        <button
          type="button"
          className="dashboard-link-btn"
          onClick={() => onNavigateTopology()}
          title="穿透前往架构拓扑全景"
        >
          <span>前往拓扑全景</span>
          <ArrowUpRight size={14} style={{ display: 'inline', verticalAlign: 'middle' }} />
        </button>
      </div>

      <div className="dashboard-card__body">
        <div className="dashboard-stat-row">
          <div className="dashboard-stat-tile">
            <span className="dashboard-stat-tile__value dashboard-stat-tile__value--success">
              {driftRadar.verified_edges}
            </span>
            <span className="dashboard-stat-tile__label">已核验合规调用边</span>
          </div>
          <div className="dashboard-stat-tile">
            <span
              className={`dashboard-stat-tile__value ${driftRadar.active_violation_edges > 0 ? 'dashboard-stat-tile__value--danger' : ''}`}
            >
              {driftRadar.active_violation_edges}
            </span>
            <span className="dashboard-stat-tile__label">活跃架构漂移违规边</span>
          </div>
        </div>

        <div className="dashboard-table-container">
          <table className="dashboard-table">
            <thead>
              <tr>
                <th>违规标准架构进程 (TOP 5)</th>
                <th>所属子系统</th>
                <th>违规调用边数</th>
                <th>排查指引</th>
              </tr>
            </thead>
            <tbody>
              {driftRadar.top_violated_processes.length === 0 ? (
                <tr>
                  <td colSpan={4} className="dashboard-table__empty">
                    {driftRadar.verified_edges ? '已核验的调用未发现漂移' : '暂无核验数据，请先录制调用'}
                  </td>
                </tr>
              ) : (
                driftRadar.top_violated_processes.map((proc) => (
                  <tr key={proc.arch_process_id}>
                    <td>
                      <strong>{proc.arch_process_name}</strong>
                      <div style={{ fontSize: '0.75rem', color: 'var(--color-text-muted)' }}>
                        {proc.arch_process_code}
                      </div>
                    </td>
                    <td>{proc.subsystem_name || '全局共享'}</td>
                    <td>
                      <span style={{ color: 'var(--color-danger)', fontWeight: 600 }}>
                        {proc.violation_count} 条
                      </span>
                    </td>
                    <td>
                      <button
                        type="button"
                        className="dashboard-link-btn"
                        onClick={() => onNavigateTopology(proc.arch_process_id)}
                      >
                        排查调用拓扑
                      </button>
                    </td>
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </div>
      </div>
    </section>
  );
};

export interface ContractAssetsCardProps {
  contractAssets: ContractAssetsDTO;
  onNavigateSchemas: (name?: string) => void;
}

export const ContractAssetsCard: React.FC<ContractAssetsCardProps> = ({ contractAssets, onNavigateSchemas }) => {
  return (
    <section className="dashboard-card" data-testid="dashboard-contract-assets">
      <div className="dashboard-card__header">
        <h2 className="dashboard-card__title">
          <FileQuestion size={18} />
          <span>契约资产认领看板</span>
        </h2>
        <button
          type="button"
          className="dashboard-link-btn"
          onClick={() => onNavigateSchemas()}
          title="直达未认领孤儿契约清单"
        >
          <span>认领孤儿契约</span>
          <ArrowUpRight size={14} style={{ display: 'inline', verticalAlign: 'middle' }} />
        </button>
      </div>

      <div className="dashboard-card__body">
        <div className="dashboard-stat-row">
          <div className="dashboard-stat-tile">
            <span className="dashboard-stat-tile__value">
              {contractAssets.total_active_services}
            </span>
            <span className="dashboard-stat-tile__label">生效 Proto 服务总数</span>
          </div>
          <div className="dashboard-stat-tile">
            <span className="dashboard-stat-tile__value dashboard-stat-tile__value--success">
              {contractAssets.claimed_services}
            </span>
            <span className="dashboard-stat-tile__label">已认领服务契约</span>
          </div>
          <div className="dashboard-stat-tile">
            <span
              className={`dashboard-stat-tile__value ${contractAssets.orphan_services > 0 ? 'dashboard-stat-tile__value--danger' : ''}`}
            >
              {contractAssets.orphan_services}
            </span>
            <span className="dashboard-stat-tile__label">未认领孤儿契约</span>
          </div>
          <div className="dashboard-stat-tile">
            <span className="dashboard-stat-tile__value">
              {(contractAssets.claimed_ratio * 100).toFixed(1)}%
            </span>
            <span className="dashboard-stat-tile__label">契约认领覆盖率</span>
          </div>
          <div className="dashboard-stat-tile">
            <span className="dashboard-stat-tile__value" data-testid="multi-impl-contract-count">
              {contractAssets.multi_impl_contract_count ?? 0}
            </span>
            <span className="dashboard-stat-tile__label">多实现契约数</span>
          </div>
          <div className="dashboard-stat-tile">
            <span className="dashboard-stat-tile__value" data-testid="multi-impl-service-count">
              {contractAssets.multi_impl_service_count ?? 0}
            </span>
            <span className="dashboard-stat-tile__label">实现分支服务数</span>
          </div>
        </div>

        <div className="dashboard-table-container">
          <table className="dashboard-table">
            <thead>
              <tr>
                <th>未认领服务契约名</th>
                <th>所属描述集</th>
                <th>RPC 方法数</th>
                <th>治理动作</th>
              </tr>
            </thead>
            <tbody>
              {contractAssets.top_orphan_services.length === 0 ? (
                <tr>
                  <td colSpan={4} className="dashboard-table__empty">
                    {contractAssets.total_active_services ? '暂无未认领服务' : '暂无生效契约'}
                  </td>
                </tr>
              ) : (
                contractAssets.top_orphan_services.map((orphan) => (
                  <tr key={orphan.service_name}>
                    <td>
                      <strong>{orphan.service_name}</strong>
                    </td>
                    <td>{orphan.schema_name || `Schema #${orphan.schema_id}`}</td>
                    <td>{orphan.operation_count} 个接口</td>
                    <td>
                      <button
                        type="button"
                        className="dashboard-link-btn"
                        onClick={() => onNavigateSchemas(orphan.service_name)}
                      >
                        核对服务状态
                      </button>
                    </td>
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </div>
      </div>
    </section>
  );
};

export interface RegressionDefenseCardProps {
  regressionDefense: RegressionDefenseDTO;
  serviceTotal: number;
}

export const RegressionDefenseCard: React.FC<RegressionDefenseCardProps> = ({ regressionDefense, serviceTotal }) => {
  const hasEvaluations =
    regressionDefense.has_evaluations_30d ?? regressionDefense.gate_evaluations_30d > 0;
  const activeSuiteCount = regressionDefense.active_golden_suite_count ?? 0;
  const coveredServices = regressionDefense.golden_covered_services ?? 0;
  const coverageRatio = regressionDefense.golden_service_coverage_ratio ?? 0;
  return (
    <section className="dashboard-card" data-testid="dashboard-regression-defense">
      <div className="dashboard-card__header">
        <h2 className="dashboard-card__title">
          <History size={18} />
          <span>重放与回归</span>
        </h2>
        <div className="dashboard-workbench__controls">
          <span className="dashboard-card__meta">
            统计黄金套件和 CI 已完成的回归，排除个人调试
          </span>
          <ModuleLink
            to="/ci-gates" className="dashboard-link-btn">CI 门禁流水（含前置拒绝）</ModuleLink>
          <ModuleLink to="/replay?trigger_source=GOLDEN_SUITE" className="dashboard-link-btn">黄金套件回归</ModuleLink>
          <ModuleLink
            to="/replay?trigger_source=CI_GATE"
            className="code-btn code-btn--secondary code-btn--xs"
            data-testid="dashboard-goto-ci-replays"
          >
            CI 重放记录 <ArrowUpRight size={12} />
          </ModuleLink>
        </div>
      </div>

      <div className="dashboard-card__body">
        <div className="dashboard-stat-row">
          <div className="dashboard-stat-tile">
            <span className="dashboard-stat-tile__value">
              {regressionDefense.gate_evaluations_30d}
            </span>
            <span className="dashboard-stat-tile__label">近 30 天回归评估</span>
          </div>
          <div className="dashboard-stat-tile">
            <span
              className={`dashboard-stat-tile__value ${regressionDefense.blocked_count_30d > 0 ? 'dashboard-stat-tile__value--danger' : ''}`}
            >
              {regressionDefense.blocked_count_30d}
            </span>
            <span className="dashboard-stat-tile__label">未通过次数</span>
          </div>
          <div className="dashboard-stat-tile">
            <span
              className={`dashboard-stat-tile__value ${
                hasEvaluations ? 'dashboard-stat-tile__value--success' : ''
              }`}
            >
              {hasEvaluations ? `${(regressionDefense.pass_rate_30d * 100).toFixed(1)}%` : '暂无评估'}
            </span>
            <span className="dashboard-stat-tile__label">回归通过率</span>
          </div>
          <div className="dashboard-stat-tile">
            <span
              className={`dashboard-stat-tile__value ${regressionDefense.unhealthy_suite_processes_7d > 0 ? 'dashboard-stat-tile__value--danger' : ''}`}
            >
              {regressionDefense.unhealthy_suite_processes_7d}
            </span>
            <span className="dashboard-stat-tile__label">近 7 天回归未通过的进程</span>
          </div>
          <div className="dashboard-stat-tile" data-testid="dashboard-golden-coverage-tile">
            <span className="dashboard-stat-tile__value">
              {serviceTotal ? `${(coverageRatio * 100).toFixed(1)}%` : '暂无服务'}
            </span>
            <span className="dashboard-stat-tile__label">黄金套件服务覆盖率</span>
            <span className="dashboard-card__meta">
              {`${coveredServices} / ${serviceTotal} 个服务 · ${activeSuiteCount} 个生效套件`}
            </span>
          </div>
        </div>

        <div className="dashboard-hints-container" style={{ marginTop: '0.25rem' }}>
          {!hasEvaluations ? (
            <div className="dashboard-hint-box">近 30 天尚未验证回归。
              <ModuleLink to="/golden-suites">选择黄金套件</ModuleLink>
            </div>
          ) : regressionDefense.blocked_count_30d === 0 && regressionDefense.unhealthy_suite_processes_7d === 0 ? (
            <div className="dashboard-hint-box dashboard-hint-box--healthy">
              <CheckCircle2 size={16} />
              <span>近 30 天已完成的回归全部通过</span>
            </div>
          ) : (
            <div className="dashboard-hint-box">
              <AlertTriangle size={16} style={{ flexShrink: 0, marginTop: '2px' }} />
              <span>
                近 30 天有 {regressionDefense.blocked_count_30d} 次回归未通过，请查看对应重放报告
              </span>
            </div>
          )}
        </div>
      </div>
    </section>
  );
};

export interface DashboardWorkbenchPageProps {
  initialData?: DashboardOverviewDTO;
  initialSubsystems?: Subsystem[];
}

export const DashboardWorkbenchPage: React.FC<DashboardWorkbenchPageProps> = ({
  initialData,
  initialSubsystems,
}) => {
  const navigate = useModuleNavigate();
  const [params, setParams] = useSearchParams();
  const storageKey = useWorkspaceKey();
  const view = params.get('view') || (storageKey && preference(storageKey + '.tab'));
  const overview = view === 'overview';
  const changeView = (nextView: string) => {
    if (storageKey) preference(storageKey + '.tab', nextView);
    setParams(prev => {
      const next = new URLSearchParams(prev);
      next.set('view', nextView);
      return next;
    });
  };
  const { activeProductId } = useProductContext();

  const [subsystems, setSubsystems] = useState<Subsystem[]>(initialSubsystems || []);
  const [selectedSubsystemId, setSelectedSubsystemId] = useState<number | undefined>(undefined);
  const [data, setData] = useState<DashboardOverviewDTO | null>(initialData || null);
  const [loading, setLoading] = useState<boolean>(!initialData);
  const [error, setError] = useState<string | null>(null);

  // 加载子系统下拉列表
  useEffect(() => {
    if (initialSubsystems && initialSubsystems.length > 0) return;
    let active = true;
    void (async () => {
      try {
        const res = await listSubsystems({ page_size: 100 });
        if (active && res.items) {
          setSubsystems(res.items);
        }
      } catch {
        // 子系统加载失败不阻塞大盘渲染
      }
    })();
    return () => {
      active = false;
    };
  }, [initialSubsystems, activeProductId]);

  useEffect(() => {
    setSelectedSubsystemId(undefined);
  }, [activeProductId]);

  // 加载大盘聚合指标
  const request = React.useRef(0);
  const loadOverview = useCallback(async (subsystemId?: number) => {
    const serial = ++request.current;
    setLoading(true);
    setData(null);
    setError(null);
    try {
      const resp = await fetchDashboardOverview(subsystemId);
      if (serial === request.current) setData(resp);
    } catch (err) {
      if (serial === request.current) setError(err instanceof Error ? err.message : '加载治理概览失败');
    } finally {
      if (serial === request.current) setLoading(false);
    }
  }, []);

  useEffect(() => {
    if (initialData && selectedSubsystemId === undefined) return;
    void loadOverview(overview ? selectedSubsystemId : undefined);
  }, [loadOverview, overview, selectedSubsystemId, initialData, activeProductId]);

  const handleSubsystemChange = (e: React.ChangeEvent<HTMLSelectElement>) => {
    const val = e.target.value;
    setSelectedSubsystemId(val ? Number(val) : undefined);
  };

  const handleNavigateTopology = (id?: number) => {
    navigate(id ? `/topology?view=PHYSICAL&topo_focus=proc_${id}` : '/topology');
  };

  const handleNavigateSchemas = (name?: string) => {
    navigate(name ? '/proto-catalog?service_name=' + encodeURIComponent(name) : '/proto-catalog?claimed_status=UNCLAIMED');
  };

  const handleNavigateMrGates = () => {
    navigate('/proto-governance?gov_tab=mr-gates');
  };

  const handleNavigateProtoSources = () => {
    navigate('/proto-docs?docs_view=sources');
  };

  return (
    <div className="dashboard-workbench">
      <header className="dashboard-workbench__header">
        <div className="dashboard-workbench__title-group">
          <h1 className="dashboard-workbench__title">工作台</h1>
          <div className="code-tab-pills" role="group" aria-label="工作台视图">
            {([['tasks', '常用任务'], ['overview', '治理概览']] as const).map(([value, label]) => {
              const active = overview === (value === 'overview');
              return <button type="button" key={value} aria-pressed={active}
                className={active ? 'code-pill-btn code-pill-btn--active' : 'code-pill-btn'}
                onClick={() => changeView(value)}>{label}</button>;
            })}
          </div>
        </div>

        <div className="dashboard-workbench__controls">
          {overview && <select
            className="dashboard-workbench__subsystem-select"
            value={selectedSubsystemId !== undefined ? String(selectedSubsystemId) : ''}
            onChange={handleSubsystemChange}
            aria-label="选择子系统过滤"
          >
            <option value="">当前产品 · 全部子系统</option>
            {subsystems.map((sub) => (
              <option key={sub.id} value={sub.id}>
                {`${sub.name} (${sub.code})`}
              </option>
            ))}
          </select>}

          <button
            type="button"
            className="code-tpl-btn code-tpl-btn--default"
            onClick={() => void loadOverview(overview ? selectedSubsystemId : undefined)}
            title="刷新大盘数据"
          >
            <RefreshCw size={14} />
            <span>刷新</span>
          </button>
        </div>
      </header>

      {error && (
        <div
          className="dashboard-hint-box"
          style={{
            borderColor: 'var(--color-danger-border)',
            background: 'var(--color-danger-subtle)',
            color: 'var(--color-danger)',
          }}
        >
          <AlertTriangle size={16} />
          <span>{error}</span>
        </div>
      )}

      {overview && loading && !data && (
        <div className="dashboard-card code-page-main-card code-page-state">
          <div className="code-tpl-loading-spinner" />
          <p style={{ marginTop: '1rem', color: 'var(--color-text-muted)' }}>正在加载当前范围的数据…</p>
        </div>
      )}

      {!overview && <TaskHome key={storageKey} storageKey={storageKey} data={data} loading={loading} />}
      {overview && data && (
        <div className="dashboard-workbench__grid">
          {/* 视窗一：健康指数与整改建议卡 */}
          <HealthScoreCard
            healthScore={data.health_score}
            hasEvaluations={
              data.regression_defense.has_evaluations_30d ??
              data.regression_defense.gate_evaluations_30d > 0
            }
          />

          {/* 视窗二：架构漂移雷达 */}
          <DriftRadarCard
            driftRadar={data.drift_radar}
            onNavigateTopology={handleNavigateTopology}
          />

          {/* 视窗三：契约资产认领看板 */}
          <ContractAssetsCard
            contractAssets={data.contract_assets}
            onNavigateSchemas={handleNavigateSchemas}
          />

          {/* 视窗四：重放与回归 */}
          <RegressionDefenseCard regressionDefense={data.regression_defense} serviceTotal={data.contract_assets.total_active_services} />

          {/* 视窗五 (F-24): .proto 静态治理合规大盘（独立展示，不改动 40+30+30 健康总分公式） */}
          {data.static_compliance && (
            <StaticComplianceCard
              staticCompliance={data.static_compliance}
              onNavigateMrGates={handleNavigateMrGates}
              onNavigateProtoSources={handleNavigateProtoSources}
              onNavigateRemediation={() => navigate('/proto-remediation')}
            />
          )}

          {/* 视窗六 (M31): 统一契约五态健康雷达（严格仅统计 SHARED + CONFIRMED 权威环境） */}
          {data.five_state_radar && (
            <FiveStateRadarCard
              radar={data.five_state_radar}
              onNavigateCatalog={(state) =>
                navigate(
                  state ? `/proto-catalog?state=${encodeURIComponent(state)}` : '/proto-catalog'
                )
              }
            />
          )}

          {/* 视窗七 (ADR-42): PUB/SUB 契约事件通道独立摘要 */}
          {data.event_channel && <EventChannelCard eventChannel={data.event_channel} />}
        </div>
      )}
    </div>
  );
};

export default DashboardWorkbenchPage;

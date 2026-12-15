import { useState } from 'react';
import { Activity, BookOpen, ChevronRight, Compass, History, ListChecks, Play, Radio, RotateCcw, Search, ShieldCheck } from 'lucide-react';
import { ModuleLink } from '../../components/ModuleLink';
import { useModuleNavigate } from '../../hooks/useModulePath';
import { parseRecent, preference, recentLabels, recentLink } from '../../hooks/useRecent';
import type { DashboardOverviewDTO } from '../../types/dashboard';

const shortcuts = [
  ['/discovery', '发现现网服务', Compass], ['/record', '录制调用', Radio],
  ['/call-chains', '分析调用链', Activity], ['/golden-suites', '查看黄金用例', Play],
  ['/replay', '重放与回归', RotateCcw], ['/ci-gates', '查 CI 门禁', ShieldCheck],
] as const;

export function TaskHome({ data, storageKey, loading }: { data: DashboardOverviewDTO | null; storageKey: string; loading: boolean }) {
  const navigate = useModuleNavigate();
  const [recent, setRecent] = useState(() => storageKey ? parseRecent(preference(storageKey)) : []);
  const radar = data?.five_state_radar;
  const defense = data?.regression_defense;
  const noEvaluations = defense && !(defense.has_evaluations_30d ?? defense.gate_evaluations_30d > 0);
  const pending = [
    [radar?.unclaimed_orphan_count, '共享环境已上线未认领', '/proto-catalog?catalog_view=inbox&kind=UNCLAIMED'],
    [radar?.placement_drift_count, '实际部署与声明不符', '/proto-catalog?catalog_view=inbox&kind=PLACEMENT_DRIFT'],
    [radar?.shadow_live_count, '在线服务缺少契约', '/proto-catalog?state=SHADOW_LIVE'],
    [data?.drift_radar.active_violation_edges, '未声明的调用关系', '/topology?topo_status=VIOLATION_ONLY'],
    [data?.static_compliance?.recent_mr_blocked_count, '近 7 天 MR 阻断', '/proto-governance?gov_tab=mr-gates&mr_status=FAILED'],
    [defense?.unhealthy_suite_processes_7d, '近 7 天回归未通过的进程', '/replay'],
  ] as const;
  const issues = pending.filter(([count]) => count && count > 0);
  return (
    <>
      <section className="dashboard-card cc-home-start">
        <h2 className="dashboard-card__title"><BookOpen size={18} />查找接口</h2>
        <form role="search" onSubmit={e => {
          e.preventDefault();
          const query = String(new FormData(e.currentTarget).get('search') || '').trim();
          navigate(query ? '/proto-docs?search=' + encodeURIComponent(query) : '/proto-docs');
        }}>
          <input name="search" className="code-input" type="search" aria-label="搜索契约中心" placeholder="服务名、方法名、字段或注释" />
          <button type="submit" className="btn btn-primary"><Search size={15} />查接口</button>
        </form>
        <div className="cc-home-shortcuts">
          {shortcuts.map(([to, label, Icon]) => (
            <ModuleLink className="cc-home-action" key={to} to={to}><Icon size={17} />{label}</ModuleLink>
          ))}
        </div>
      </section>
      <div className="dashboard-workbench__grid">
        <section className="dashboard-card">
          <div className="dashboard-card__header">
            <h2 className="dashboard-card__title"><ListChecks size={18} />当前产品待关注</h2>
            <ModuleLink className="dashboard-link-btn" to="/proto-catalog?catalog_view=inbox">待办与认领</ModuleLink>
          </div>
          {loading && <p role="status">正在查询待关注项…</p>}
          {data && issues.length === 0 && !noEvaluations && <p>当前统计范围内暂无异常记录。</p>}
          {issues.map(([count, label, path]) => (
            <ModuleLink key={path} className="cc-home-action" to={path}>
              <span>{label}</span><strong>{count}</strong><ChevronRight size={15} />
            </ModuleLink>
          ))}
          {noEvaluations &&
            <ModuleLink className="cc-home-action" to="/golden-suites">近 30 天尚未验证回归，查看黄金用例<ChevronRight size={15} /></ModuleLink>}
          <ModuleLink className="dashboard-link-btn" to="/proto-governance">查看 MR 检查与规范</ModuleLink>
        </section>
        <section className="dashboard-card">
          <div className="dashboard-card__header">
            <h2 className="dashboard-card__title"><History size={18} />最近查看</h2>
            {recent.length > 0 && <button type="button" className="dashboard-link-btn" onClick={() => {
              preference(storageKey, '[]');
              setRecent([]);
            }}>清除记录</button>}
          </div>
          {recent.length === 0 && <p>在这台设备上查看接口、录制批次、调用链、黄金套件或重放报告后，可从这里继续。</p>}
          {recent.map(item => (
            <ModuleLink key={recentLink(item)} className="cc-home-action" to={recentLink(item)}>
              <span>{recentLabels[item.type]} {item.type === 'doc' ? item.id : '#' + item.id}
                {item.version && ' · 版本 #' + item.version}{item.schema && ' · 契约集 #' + item.schema}</span><ChevronRight size={15} />
            </ModuleLink>
          ))}
        </section>
      </div>
    </>
  );
}

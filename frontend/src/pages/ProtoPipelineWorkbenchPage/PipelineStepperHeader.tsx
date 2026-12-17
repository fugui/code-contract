import React from 'react';
import { AlertTriangle, CheckCircle2, Lock, Play, RefreshCw, XCircle } from 'lucide-react';
import type {
  GitRepoProtoStatus,
  PipelineLockHolderDTO,
  PipelineOverviewDTO,
  PipelineProgressEventPayload,
} from '../../types';

export type PipelineStageKey = 'collect' | 'normalize' | 'reconcile' | 'publish';

export interface PipelineJumpOptions {
  collectStatus?: '' | GitRepoProtoStatus;
  normalizeSubTab?: 'repos' | 'quarantined';
  reconcileSubTab?: 'conflicts' | 'auto_fixes' | 'quarantined' | 'harvested';
  publishStatusFilter?: string;
}

export interface PipelineStepperHeaderProps {
  activeStage: PipelineStageKey;
  onSelectStage: (stage: PipelineStageKey) => void;
  onJumpToStage?: (stage: PipelineStageKey, opts?: PipelineJumpOptions) => void;
  overview: PipelineOverviewDTO | null;
  lockHolder: PipelineLockHolderDTO | null;
  pipelineProgress: PipelineProgressEventPayload | null;
  isAdmin: boolean;
  running: boolean;
  fromStage: 'COLLECT_NORMALIZE' | 'RECONCILE' | 'PUBLISH';
  onChangeFromStage: (val: 'COLLECT_NORMALIZE' | 'RECONCILE' | 'PUBLISH') => void;
  onRunAll: () => void;
  onRefresh: () => void;
}

const STAGE_ITEMS: Array<{
  key: PipelineStageKey;
  num: string;
  title: string;
  desc: string;
}> = [
  {
    key: 'collect',
    num: '阶段 ①',
    title: '仓库拉取',
    desc: '当前产品 Git 仓同步与增量采集',
  },
  {
    key: 'normalize',
    num: '阶段 ②',
    title: '清洗规范化',
    desc: '语法预处理、去 /pg 扁平与目录映射',
  },
  {
    key: 'reconcile',
    num: '阶段 ③',
    title: '全池依赖收敛',
    desc: '冲突仲裁、共享基座收割与自愈隔离',
  },
  {
    key: 'publish',
    num: '阶段 ④',
    title: '拓扑编译与发布',
    desc: '单仓编译、兼容性门禁与生效池切换',
  },
];

function mapCurrentStageToStep(currentStage?: string): PipelineStageKey {
  switch (currentStage) {
    case 'COLLECT_NORMALIZE':
      return 'collect';
    case 'RECONCILE':
      return 'reconcile';
    case 'PUBLISH':
    default:
      return 'publish';
  }
}

function formatCurrentStageLabel(currentStage?: string): string {
  switch (currentStage) {
    case 'COLLECT_NORMALIZE':
      return '阶段 ①/② 仓库拉取与清洗';
    case 'RECONCILE':
      return '阶段 ③ 全池依赖收敛';
    case 'PUBLISH':
      return '阶段 ④ 拓扑编译与发布';
    default:
      return currentStage || '流水线执行';
  }
}

export const PipelineStepperHeader: React.FC<PipelineStepperHeaderProps> = ({
  activeStage,
  onSelectStage,
  onJumpToStage,
  overview,
  lockHolder,
  pipelineProgress,
  isAdmin,
  running,
  fromStage,
  onChangeFromStage,
  onRunAll,
  onRefresh,
}) => {
  const getStaleInfo = (key: PipelineStageKey): { stale: boolean; reasons: string[] } => {
    if (!overview) return { stale: false, reasons: [] };
    if (key === 'normalize') {
      return { stale: overview.normalize_stale, reasons: overview.normalize_stale_reasons || [] };
    }
    if (key === 'reconcile') {
      return { stale: overview.reconcile_stale, reasons: overview.reconcile_stale_reasons || [] };
    }
    if (key === 'publish') {
      return { stale: overview.publish_stale, reasons: overview.publish_stale_reasons || [] };
    }
    return { stale: false, reasons: [] };
  };

  const locked = Boolean(lockHolder);

  const latestRun = React.useMemo(() => {
    const ovRun = overview?.latest_pipeline_run;
    if (pipelineProgress && pipelineProgress.pipeline_run_id >= (ovRun?.id ?? 0)) {
      return {
        id: pipelineProgress.pipeline_run_id,
        status: pipelineProgress.status,
        current_stage: pipelineProgress.current_stage,
        error_message: pipelineProgress.error_message,
        message: pipelineProgress.message,
      };
    }
    if (ovRun) {
      return {
        id: ovRun.id,
        status: ovRun.status,
        current_stage: ovRun.current_stage,
        error_message: ovRun.error_message,
        message: undefined,
      };
    }
    return null;
  }, [overview?.latest_pipeline_run, pipelineProgress]);

  const noCacheCount = overview?.stage1.no_local_cache_count ?? 0;
  const syncFailedCount = overview?.stage1.sync_failed_count ?? 0;
  const skippedRepoCount = noCacheCount + syncFailedCount;
  const stage2QuarantinedCount = overview?.stage2.quarantined_count ?? 0;
  const stage3QuarantinedCount = overview?.stage3.quarantined_count ?? 0;
  const stage4FailedCount = overview?.stage4.latest_run?.failed_count ?? 0;

  const isFailedRun = latestRun?.status === 'FAILED';
  const hasPartialWarnings = Boolean(
    latestRun &&
      (latestRun.status === 'COMPLETED' || latestRun.status === 'PARTIAL_BLOCKED') &&
      (latestRun.error_message ||
        skippedRepoCount > 0 ||
        stage2QuarantinedCount > 0 ||
        stage3QuarantinedCount > 0 ||
        stage4FailedCount > 0)
  );

  const handleLocateFailure = (stageKey: PipelineStageKey) => {
    if (onJumpToStage) {
      if (stageKey === 'collect') {
        onJumpToStage('collect', {
          collectStatus: syncFailedCount > 0 ? 'SYNC_FAILED' : 'NO_LOCAL_CACHE',
        });
      } else if (stageKey === 'normalize') {
        onJumpToStage('normalize', { normalizeSubTab: 'quarantined' });
      } else if (stageKey === 'reconcile') {
        onJumpToStage('reconcile', { reconcileSubTab: 'quarantined' });
      } else {
        onJumpToStage('publish', { publishStatusFilter: 'FAILED' });
      }
      return;
    }
    onSelectStage(stageKey);
  };

  return (
    <div className="ppipe-header-card">
      <div className="ppipe-header-top">
        <div className="ppipe-title-wrap">
          <h2>契约入库</h2>
          <p className="ppipe-subtitle">
            从代码仓同步、编译和发布契约，查看流水线进度与失败原因。
          </p>
        </div>

        <div className="ppipe-actions-row">
          <button
            type="button"
            className="btn btn-secondary btn-sm"
            onClick={onRefresh}
            disabled={running}
          >
            <RefreshCw size={14} /> 刷新状态
          </button>

          {isAdmin && (
            <>
              <select
                className="pgit-input"
                aria-label="流水线起始阶段"
                value={fromStage}
                onChange={(e) =>
                  onChangeFromStage(e.target.value as 'COLLECT_NORMALIZE' | 'RECONCILE' | 'PUBLISH')
                }
                disabled={running || locked}
              >
                <option value="COLLECT_NORMALIZE">从阶段 ① 开始（全流程）</option>
                <option value="RECONCILE">从阶段 ③ 开始（仅收敛与发布）</option>
                <option value="PUBLISH">仅阶段 ④（工作区拓扑发布）</option>
              </select>

              <button
                type="button"
                className="btn btn-primary"
                data-testid="run-full-pipeline-btn"
                onClick={onRunAll}
                disabled={running || locked}
              >
                <Play size={14} /> {running ? '流水线执行中...' : '一键执行流水线'}
              </button>
            </>
          )}
        </div>
      </div>

      {lockHolder && (
        <div className="ppipe-lock-banner" role="status" data-testid="pipeline-lock-banner">
          <div style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
            <Lock size={15} />
            <span>
              全局流水线互斥锁占用中：<strong>{lockHolder.job_type}</strong>
              {lockHolder.job_id ? ` #${lockHolder.job_id}` : ''} · 触发人：
              <strong>{lockHolder.holder || 'system'}</strong>
            </span>
          </div>
          <span style={{ fontSize: '12px', color: 'var(--color-text-secondary)' }}>
            写操作已暂锁以防状态竞态
          </span>
        </div>
      )}

      {pipelineProgress && pipelineProgress.status === 'RUNNING' && (
        <div className="ppipe-progress-banner" role="status" data-testid="pipeline-progress-banner">
          <span>
            <strong>{pipelineProgress.current_stage}</strong> · {pipelineProgress.message}
          </span>
          <span style={{ fontSize: '12px', color: 'var(--color-text-secondary)' }}>
            运行批次 #{pipelineProgress.pipeline_run_id}
          </span>
        </div>
      )}

      {isFailedRun && latestRun && (
        <div
          className="ppipe-alert ppipe-alert--danger"
          role="alert"
          data-testid="pipeline-result-banner"
        >
          <div style={{ display: 'flex', alignItems: 'flex-start', gap: '8px', flex: 1 }}>
            <XCircle size={16} style={{ color: 'var(--color-danger)', flexShrink: 0, marginTop: 2 }} />
            <div>
              <div>
                <strong>流水线 #{latestRun.id} 执行失败</strong>（
                {formatCurrentStageLabel(latestRun.current_stage)}）
              </div>
              <div style={{ marginTop: 2, color: 'var(--color-text-secondary)' }}>
                {latestRun.error_message || latestRun.message || '执行中断，请前往对应阶段排查。'}
              </div>
            </div>
          </div>
          <div className="ppipe-actions-row">
            <button
              type="button"
              className="btn btn-secondary btn-xs"
              onClick={() => handleLocateFailure(mapCurrentStageToStep(latestRun.current_stage))}
            >
              前往排查
            </button>
          </div>
        </div>
      )}

      {!isFailedRun && hasPartialWarnings && latestRun && (
        <div
          className="ppipe-alert ppipe-alert--warning"
          role="status"
          data-testid="pipeline-result-banner"
        >
          <div style={{ display: 'flex', alignItems: 'flex-start', gap: '8px', flex: 1 }}>
            <AlertTriangle size={16} style={{ color: 'var(--color-warning)', flexShrink: 0, marginTop: 2 }} />
            <div>
              <div>
                <strong>流水线 #{latestRun.id} 已完成（部分异常已跳过）</strong>
              </div>
              <div style={{ marginTop: 2, color: 'var(--color-text-secondary)' }}>
                {latestRun.error_message ||
                  [
                    skippedRepoCount > 0 ? `跳过异常仓库 ${skippedRepoCount} 个` : '',
                    stage2QuarantinedCount > 0 ? `清洗/全库隔离文件 ${stage2QuarantinedCount} 个` : '',
                    stage3QuarantinedCount > 0 ? `隔离异常文件 ${stage3QuarantinedCount} 个` : '',
                    stage4FailedCount > 0 ? `跳过失败契约包 ${stage4FailedCount} 个` : '',
                  ]
                    .filter(Boolean)
                    .join('；')}
              </div>
            </div>
          </div>
          <div className="ppipe-actions-row">
            {skippedRepoCount > 0 && (
              <button
                type="button"
                className="btn btn-secondary btn-xs"
                onClick={() =>
                  onJumpToStage
                    ? onJumpToStage('collect', {
                        collectStatus: syncFailedCount > 0 ? 'SYNC_FAILED' : 'NO_LOCAL_CACHE',
                      })
                    : onSelectStage('collect')
                }
              >
                查看异常仓库 ({skippedRepoCount})
              </button>
            )}
            {stage2QuarantinedCount > 0 && (
              <button
                type="button"
                className="btn btn-secondary btn-xs"
                onClick={() =>
                  onJumpToStage
                    ? onJumpToStage('normalize', { normalizeSubTab: 'quarantined' })
                    : onSelectStage('normalize')
                }
              >
                查看清洗隔离 ({stage2QuarantinedCount})
              </button>
            )}
            {stage3QuarantinedCount > 0 && (
              <button
                type="button"
                className="btn btn-secondary btn-xs"
                onClick={() =>
                  onJumpToStage
                    ? onJumpToStage('reconcile', { reconcileSubTab: 'quarantined' })
                    : onSelectStage('reconcile')
                }
              >
                查看隔离文件 ({stage3QuarantinedCount})
              </button>
            )}
            {stage4FailedCount > 0 && (
              <button
                type="button"
                className="btn btn-secondary btn-xs"
                onClick={() =>
                  onJumpToStage
                    ? onJumpToStage('publish', { publishStatusFilter: 'FAILED' })
                    : onSelectStage('publish')
                }
              >
                查看失败契约包 ({stage4FailedCount})
              </button>
            )}
          </div>
        </div>
      )}

      <div className="ppipe-stepper" role="tablist" aria-label="契约流水线四阶段">
        {STAGE_ITEMS.map((item) => {
          const isActive = activeStage === item.key;
          const { stale, reasons } = getStaleInfo(item.key);
          const isStageFailed =
            isFailedRun && latestRun && mapCurrentStageToStep(latestRun.current_stage) === item.key;

          let warningPillText = '';
          if (item.key === 'collect' && skippedRepoCount > 0) {
            warningPillText = `跳过 ${skippedRepoCount} 仓`;
          } else if (item.key === 'normalize' && stage2QuarantinedCount > 0) {
            warningPillText = `隔离 ${stage2QuarantinedCount} 文件`;
          } else if (
            item.key === 'reconcile' &&
            (stage3QuarantinedCount > 0 || (overview?.stage3.unresolved_conflict_count ?? 0) > 0)
          ) {
            warningPillText = '含异常项';
          } else if (item.key === 'publish') {
            if (stage4FailedCount > 0) {
              warningPillText = `失败 ${stage4FailedCount} 包`;
            } else if ((overview?.stage4.breaking_blocked_count ?? 0) > 0) {
              warningPillText = '待审阻断';
            }
          }

          return (
            <button
              key={item.key}
              type="button"
              role="tab"
              aria-selected={isActive}
              data-testid={`pipeline-step-${item.key}`}
              className={`ppipe-step-btn ${isActive ? 'ppipe-step-btn--active' : ''}`}
              onClick={() => onSelectStage(item.key)}
              title={reasons.join('；')}
            >
              <div className="ppipe-step-btn__top">
                <span className="ppipe-step-num">{item.num}</span>
                {isStageFailed ? (
                  <span className="ppipe-danger-pill" data-testid={`failed-badge-${item.key}`}>
                    <XCircle size={11} /> 执行失败
                  </span>
                ) : stale ? (
                  <span className="ppipe-stale-pill" data-testid={`stale-badge-${item.key}`}>
                    <AlertTriangle size={11} /> 需重跑
                  </span>
                ) : warningPillText ? (
                  <span className="ppipe-stale-pill">
                    <AlertTriangle size={11} /> {warningPillText}
                  </span>
                ) : (
                  <span className="ppipe-ok-pill">
                    <CheckCircle2 size={11} /> 已就绪
                  </span>
                )}
              </div>
              <div className="ppipe-step-title">{item.title}</div>
              <div className="ppipe-step-desc">{item.desc}</div>
            </button>
          );
        })}
      </div>
    </div>
  );
};

import React, { useCallback, useEffect, useState } from 'react';
import { useSearchParams } from 'react-router-dom';
import { AlertTriangle, ExternalLink } from 'lucide-react';
import * as schemaApi from '../../api/schema';
import { subscribeServerEvents } from '../../api/sse';
import { useModuleUser } from '../../context/ModuleUserContext';
import { useProductContext } from '../../context/ProductContext';
import { useToast } from '../../utils/toast';
import type {
  PipelineOverviewDTO,
  PipelineProgressEventPayload,
  PoolReconcileProgressEventPayload,
  PublishProgressEventPayload,
  SyncJobProgressEventPayload,
} from '../../types';
import { PipelineStepperHeader, type PipelineStageKey } from './PipelineStepperHeader';
import { StageCollectPane } from './StageCollectPane';
import { StageNormalizePane } from './StageNormalizePane';
import { StageReconcilePane } from './StageReconcilePane';
import { StagePublishPane } from './StagePublishPane';
import { UnassignedReposDrawer } from './UnassignedReposDrawer';
import './ProtoPipelineWorkbenchPage.css';

function normalizeStageParam(raw: string | null): PipelineStageKey {
  switch (raw) {
    case 'collect':
    case 'normalize':
    case 'reconcile':
    case 'publish':
      return raw;
    default:
      return 'publish';
  }
}

export interface ProtoPipelineWorkbenchPageProps {
  initialOverview?: PipelineOverviewDTO | null;
  initialUnassignedRepoCount?: number;
}

export const ProtoPipelineWorkbenchPage: React.FC<ProtoPipelineWorkbenchPageProps> = ({
  initialOverview = null,
  initialUnassignedRepoCount = 0,
}) => {
  const [searchParams, setSearchParams] = useSearchParams();
  const { user } = useModuleUser();
  const { activeProductId } = useProductContext();
  const toast = useToast();
  const isAdmin = Boolean(user?.is_module_admin || user?.is_super_admin);

  const activeStage = normalizeStageParam(searchParams.get('stage'));
  const setActiveStage = (stage: PipelineStageKey) => {
    setSearchParams((prev) => {
      const next = new URLSearchParams(prev);
      next.set('stage', stage);
      return next;
    });
  };

  const [overview, setOverview] = useState<PipelineOverviewDTO | null>(initialOverview);
  const [unassignedRepoCount, setUnassignedRepoCount] = useState<number>(initialUnassignedRepoCount);
  const [unassignedDrawerOpen, setUnassignedDrawerOpen] = useState(false);
  const [running, setRunning] = useState(false);
  const [fromStage, setFromStage] = useState<'COLLECT_NORMALIZE' | 'RECONCILE' | 'PUBLISH'>(
    'COLLECT_NORMALIZE'
  );

  const [pipelineProgress, setPipelineProgress] = useState<PipelineProgressEventPayload | null>(
    null
  );
  const [publishProgress, setPublishProgress] = useState<PublishProgressEventPayload | null>(null);
  const [poolProgress, setPoolProgress] = useState<PoolReconcileProgressEventPayload | null>(null);
  const [syncProgress, setSyncProgress] = useState<SyncJobProgressEventPayload | null>(null);

  const loadOverview = useCallback(async () => {
    try {
      const ov = await schemaApi.fetchProtoPipelineOverview();
      setOverview(ov);
    } catch (err) {
      toast.error((err as Error).message || '加载契约流水线状态失败');
    }
    if (typeof schemaApi.listGitRepos === 'function') {
      try {
        const unassignedRes = await schemaApi.listGitRepos({
          unassigned: true,
          page: 1,
          page_size: 1,
        });
        setUnassignedRepoCount(unassignedRes.total ?? 0);
      } catch {
        setUnassignedRepoCount(0);
      }
    }
  }, [toast]);

  useEffect(() => {
    void loadOverview();
  }, [loadOverview, activeProductId]);

  useEffect(() => {
    if (typeof window === 'undefined' || typeof fetch === 'undefined') {
      return;
    }
    const unsubscribe = subscribeServerEvents({
      onMessage: (evt) => {
        if (evt.event === 'proto_pipeline.progress') {
          const pp = evt.data as PipelineProgressEventPayload | undefined;
          if (!pp) return;
          setPipelineProgress(pp);
          if (pp.status === 'COMPLETED' || pp.status === 'PARTIAL_BLOCKED' || pp.status === 'FAILED') {
            setRunning(false);
            void loadOverview();
          }
        } else if (evt.event === 'proto_publish.progress') {
          const pub = evt.data as PublishProgressEventPayload | undefined;
          if (!pub) return;
          setPublishProgress(pub);
          if (
            pub.stage === 'COMPLETED' ||
            pub.stage === 'FAILED' ||
            pub.status === 'COMPLETED' ||
            pub.status === 'PARTIAL_BLOCKED'
          ) {
            void loadOverview();
          }
        } else if (evt.event === 'proto_pool_reconcile.progress') {
          const rec = evt.data as PoolReconcileProgressEventPayload | undefined;
          if (!rec) return;
          setPoolProgress(rec);
          if (rec.stage === 'COMPLETED' || rec.status === 'COMPLETED' || rec.status === 'FAILED') {
            void loadOverview();
          }
        } else if (evt.event === 'proto_sync_job.progress') {
          const sj = evt.data as SyncJobProgressEventPayload | undefined;
          if (!sj) return;
          setSyncProgress(sj);
          if (sj.status === 'COMPLETED' || sj.status === 'FAILED') {
            void loadOverview();
          }
        }
      },
    });
    return () => {
      unsubscribe();
    };
  }, [loadOverview]);

  const handleRunAll = async () => {
    if (!isAdmin || running || overview?.lock_holder) return;
    setRunning(true);
    try {
      const res = await schemaApi.runProtoPipeline({
        from_stage: fromStage,
      });
      toast.success(`已启动契约流水线 #${res.pipeline_run.id}（起始阶段: ${fromStage}）`);
      if (fromStage === 'RECONCILE') {
        setActiveStage('reconcile');
      } else if (fromStage === 'PUBLISH') {
        setActiveStage('publish');
      }
      await loadOverview();
    } catch (err) {
      setRunning(false);
      toast.error((err as Error).message || '触发四阶段流水线失败');
    }
  };

  const lockHolder = overview?.lock_holder || null;
  const locked = Boolean(lockHolder);

  return (
    <div className="ppipe-page" data-testid="proto-pipeline-workbench-page">
      {unassignedRepoCount > 0 && (
        <div
          className="code-alert-banner code-alert-banner--warning ppipe-unassigned-banner"
          data-testid="unassigned-repos-warning-banner"
        >
          <div className="ppipe-unassigned-banner__msg">
            <AlertTriangle size={16} />
            <span>
              检测到平台中有 <strong>{unassignedRepoCount}</strong> 个 Git 仓库尚未归属任何子系统/产品（subsystem_id IS NULL），它们不会进入当前产品的 Proto 同步流水线，请先在 CodeBench 平台补齐仓库归属。
            </span>
          </div>
          <div className="ppipe-actions-row">
            <button
              type="button"
              className="btn btn-secondary btn-xs"
              data-testid="view-unassigned-repos-btn"
              onClick={() => setUnassignedDrawerOpen(true)}
            >
              查看这 {unassignedRepoCount} 个仓库
            </button>
            <a
              href="/admin/teams/repositories"
              target="_blank"
              rel="noreferrer"
              className="btn btn-secondary btn-xs"
              data-testid="goto-codebench-repos-link"
            >
              前往 CodeBench 仓库管理 <ExternalLink size={12} />
            </a>
          </div>
        </div>
      )}
      <PipelineStepperHeader
        activeStage={activeStage}
        onSelectStage={setActiveStage}
        overview={overview}
        lockHolder={lockHolder}
        pipelineProgress={pipelineProgress}
        isAdmin={isAdmin}
        running={running}
        fromStage={fromStage}
        onChangeFromStage={setFromStage}
        onRunAll={() => void handleRunAll()}
        onRefresh={() => void loadOverview()}
      />

      {activeStage === 'collect' && (
        <StageCollectPane
          overview={overview}
          isAdmin={isAdmin}
          locked={locked}
          syncProgress={syncProgress}
          onRefresh={() => void loadOverview()}
        />
      )}

      {activeStage === 'normalize' && (
        <StageNormalizePane
          overview={overview}
          isAdmin={isAdmin}
          locked={locked}
          onRefresh={() => void loadOverview()}
        />
      )}

      {activeStage === 'reconcile' && (
        <StageReconcilePane
          overview={overview}
          isAdmin={isAdmin}
          locked={locked}
          poolProgress={poolProgress}
          onRefresh={() => void loadOverview()}
        />
      )}

      {activeStage === 'publish' && (
        <StagePublishPane
          overview={overview}
          isAdmin={isAdmin}
          locked={locked}
          publishProgress={publishProgress}
          onRefresh={() => void loadOverview()}
        />
      )}

      <UnassignedReposDrawer
        open={unassignedDrawerOpen}
        onClose={() => setUnassignedDrawerOpen(false)}
        onAlignedRefresh={loadOverview}
      />
    </div>
  );
};

export default ProtoPipelineWorkbenchPage;

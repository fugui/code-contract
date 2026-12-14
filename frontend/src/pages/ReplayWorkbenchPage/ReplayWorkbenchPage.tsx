import { useRecent } from '../../hooks/useRecent';
import { ModuleLink } from '../../components/ModuleLink';
import React, { useCallback, useEffect, useState } from 'react';
import { useSearchParams } from 'react-router-dom';
import { Pagination } from '@code/common';
import { useUrlPagination } from '../../hooks/useUrlPagination';
import { useToast } from '../../utils/toast';
import { useModuleUser } from '../../context/ModuleUserContext';
import * as replayApi from '../../api/replay';
import * as recordingApi from '../../api/recording';
import * as agentApi from '../../api/agent';
import type { CSGReplayStrategy, ReplayTask, RecordingSession, Process } from '../../types';
import { ReplayTaskTable } from './ReplayTaskTable';
import { ReplayTaskCreatorModal } from './ReplayTaskCreatorModal';
import { ReplayReportDrawer } from './ReplayReportDrawer';

const VALID_CSG_STRATEGIES: ReadonlySet<CSGReplayStrategy> = new Set([
  'PASSTHROUGH',
  'CLIENT_INJECT',
  'PUB_STUB',
  'MOCK_SERVER',
]);

export interface ReplayWorkbenchPageProps {
  initialTasks?: ReplayTask[];
  initialSelectedTask?: ReplayTask | null;
}

export const ReplayWorkbenchPage: React.FC<ReplayWorkbenchPageProps> = ({
  initialTasks,
  initialSelectedTask = null,
}) => {
  const [searchParams, setSearchParams] = useSearchParams();
  const { user } = useModuleUser();
  const toast = useToast();
  const isAdmin = Boolean(user?.is_module_admin || user?.is_super_admin);

  const { page, pageSize, setPage, setPageSize } = useUrlPagination({
    defaultPageSize: 25,
  });

  const urlStatus = searchParams.get('status') || '';
  const urlTriggerSource = (searchParams.get('trigger_source') || '').toUpperCase();
  const urlSearch = searchParams.get('search') || '';
  const [searchInput, setSearchInput] = useState(urlSearch);
  const urlSessionId = searchParams.get('session_id') || '';
  const urlAgentId = searchParams.get('agent_id') || '';
  const urlArchProcessId = searchParams.get('arch_process_id') || '';
  const urlTargetProcessId = searchParams.get('target_process_id') || '';
  const urlTaskId = (searchParams.get('task_id') || '').trim();
  const urlStrategyRaw = (searchParams.get('strategy') || '') as CSGReplayStrategy;
  const urlStrategy = VALID_CSG_STRATEGIES.has(urlStrategyRaw) ? urlStrategyRaw : undefined;
  const isAutoCreateMode =
    searchParams.get('auto_create') === '1' || Boolean(urlAgentId && urlArchProcessId && urlStrategy);

  const resolvedInitialTask =
    initialSelectedTask ??
    (urlTaskId ? (initialTasks?.find((t) => String(t.id) === urlTaskId) ?? null) : null);

  const [tasks, setTasks] = useState<ReplayTask[]>(initialTasks ?? []);
  const [totalTasks, setTotalTasks] = useState(initialTasks?.length ?? 0);
  const [loading, setLoading] = useState(false);

  const [sessions, setSessions] = useState<RecordingSession[]>([]);
  const [processes, setProcesses] = useState<Process[]>([]);

  // 抽屉与弹窗状态
  const [creatorModalOpen, setCreatorModalOpen] = useState(false);
  const [reportDrawerOpen, setReportDrawerOpen] = useState(Boolean(resolvedInitialTask));
  const [selectedTask, setSelectedTask] = useState<ReplayTask | null>(resolvedInitialTask);

  useRecent('replay', reportDrawerOpen ? selectedTask?.id : null);

  useEffect(() => {
    if (searchParams.get('auto_create') === '1' || (urlAgentId && urlArchProcessId && urlStrategy)) {
      setCreatorModalOpen(true);
    }
  }, [searchParams, urlAgentId, urlArchProcessId, urlStrategy]);

  const loadTasks = useCallback(async () => {
    setLoading(true);
    try {
      const res = await replayApi.listReplayTasks({
        session_id: urlSessionId || undefined,
        trigger_source: urlTriggerSource || undefined,
        arch_process_id: !isAutoCreateMode && urlArchProcessId ? urlArchProcessId : undefined,
        agent_id: urlAgentId || undefined,
        target_process_id: urlTargetProcessId || undefined,
        result_status: urlStatus || undefined,
        search: urlSearch || undefined,
        page,
        page_size: pageSize,
      });
      setTasks(res.items ?? []);
      setTotalTasks(res.total ?? 0);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '加载重放任务列表失败');
    } finally {
      setLoading(false);
    }
  }, [urlSessionId, urlTriggerSource, urlArchProcessId, isAutoCreateMode, urlAgentId, urlTargetProcessId, urlStatus, urlSearch, page, pageSize, toast]);

  useEffect(() => {
    if (initialTasks !== undefined) return;
    void loadTasks();
  }, [loadTasks, initialTasks]);

  useEffect(() => {
    if (!urlTaskId || !/^\d+$/.test(urlTaskId)) return;
    if (selectedTask && String(selectedTask.id) === urlTaskId && reportDrawerOpen) return;
    const matched = tasks.find((t) => String(t.id) === urlTaskId);
    if (matched) {
      setSelectedTask(matched);
      setReportDrawerOpen(true);
      return;
    }
    if (initialTasks !== undefined) return;
    let active = true;
    void replayApi
      .getReplayTask(urlTaskId)
      .then((fetched) => {
        if (!active || !fetched) return;
        setSelectedTask(fetched);
        setReportDrawerOpen(true);
      })
      .catch((err) => {
        if (!active) return;
        toast.error(err instanceof Error ? err.message : `加载重放任务 #${urlTaskId} 失败`);
      });
    return () => {
      active = false;
    };
  }, [urlTaskId, tasks, selectedTask, reportDrawerOpen, initialTasks, toast]);

  // 当列表中存在进行中任务时按 3s 周期自动刷新
  useEffect(() => {
    const hasRunning = tasks.some(
      (t) => t.lifecycle_state === 'PENDING' || t.lifecycle_state === 'ARMED' || t.lifecycle_state === 'INJECTING'
    );
    if (!hasRunning) return;
    const timer = window.setInterval(() => {
      void loadTasks();
    }, 3000);
    return () => window.clearInterval(timer);
  }, [tasks, loadTasks]);

  // 加载可重放素材批次与目标进程
  useEffect(() => {
    void (async () => {
      try {
        const [sessRes, procRes] = await Promise.all([
          recordingApi.listRecordingSessions({ page_size: 100 }),
          agentApi.listProcesses({ page_size: 100 }),
        ]);
        setSessions(sessRes.items);
        setProcesses(procRes.items);
      } catch {
        // 静默
      }
    })();
  }, []);

  const handleCancelTask = async (taskId: string) => {
    try {
      await replayApi.cancelReplayTask(taskId);
      toast.success('重放任务已终止并释放排他租约');
      void loadTasks();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '终止重放任务失败');
    }
  };

  const handleStatusFilterChange = (status: string) => {
    setSearchParams((prev) => {
      const next = new URLSearchParams(prev);
      if (status) next.set('status', status);
      else next.delete('status');
      next.set('page', '1');
      return next;
    });
  };

  const handleTriggerSourceFilterChange = (triggerSource: string) => {
    setSearchParams((prev) => {
      const next = new URLSearchParams(prev);
      if (triggerSource) next.set('trigger_source', triggerSource);
      else next.delete('trigger_source');
      next.set('page', '1');
      return next;
    });
  };

  const handleSearchSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    const trimmed = searchInput.trim();
    setSearchParams((prev) => {
      const next = new URLSearchParams(prev);
      if (trimmed) next.set('search', trimmed);
      else next.delete('search');
      next.set('page', '1');
      return next;
    });
  };

  const handleResetSearch = () => {
    setSearchInput('');
    setSearchParams((prev) => {
      const next = new URLSearchParams(prev);
      next.delete('search');
      next.set('page', '1');
      return next;
    });
  };

  return (
    <div className="code-workbench-page code-replay-workbench" data-testid="replay-workbench">
      <div className="code-workbench-header">
        <div className="code-workbench-title-group">
          <h2 className="code-workbench-title">重放与回归</h2>
          <span className="code-workbench-subtitle">选择录制批次重放调用，查看手动调试、黄金套件和 CI 回归的结果差异。</span>
        </div>

        <div className="code-header-actions">
          <button
            type="button"
            className="code-btn code-btn--primary"
            onClick={() => setCreatorModalOpen(true)}
          >
            + 创建重放任务
          </button>
        </div>
      </div>

      {/* 筛选过滤条 */}
      <div className="code-pane-header code-mt-sm">
        <div className="code-filter-row" style={{ flexWrap: 'wrap', gap: '0.5rem' }}>
          <form onSubmit={handleSearchSubmit} style={{ display: 'inline-flex', gap: '0.35rem', alignItems: 'center' }}>
            <input
              type="text"
              className="code-input code-input--compact"
              data-testid="replay-search-input"
              placeholder="搜索任务编号 / 任务名称..."
              value={searchInput}
              onChange={(e) => setSearchInput(e.target.value)}
            />
            <button type="submit" className="code-btn code-btn--secondary code-btn--sm">
              查询
            </button>
            {(urlSearch || searchInput) && (
              <button type="button" className="code-btn code-btn--secondary code-btn--sm" onClick={handleResetSearch}>
                清空
              </button>
            )}
          </form>

          <label className="code-field-label">触发来源:</label>
          <select
            className="code-select code-select--compact"
            data-testid="replay-trigger-source-filter"
            value={urlTriggerSource}
            onChange={(e) => handleTriggerSourceFilterChange(e.target.value)}
          >
            <option value="">全部来源 (ALL)</option>
            <option value="CI_GATE">CI_GATE (CI 门禁)</option>
            <option value="GOLDEN_SUITE">GOLDEN_SUITE (黄金套件)</option>
            <option value="MANUAL">MANUAL (手动重放)</option>
            <option value="SINGLE_DEBUG">SINGLE_DEBUG (单包调试)</option>
          </select>

          <label className="code-field-label">全序裁决状态:</label>
          <select
            className="code-select code-select--compact"
            value={urlStatus}
            onChange={(e) => handleStatusFilterChange(e.target.value)}
          >
            <option value="">全部状态 (ALL)</option>
            <option value="PASS">PASS (完全通过)</option>
            <option value="FAILED">FAILED (业务字段/状态码突变)</option>
            <option value="MOCK_MISS">MOCK_MISS (下游 Mock 漏网)</option>
            <option value="TIMEOUT">TIMEOUT (执行超时)</option>
            <option value="ERROR">ERROR (异常报错)</option>
          </select>
        </div>
      </div>

      {!loading && !tasks.length && <div className="cc-context">
        {urlSearch || urlStatus || urlTriggerSource || urlSessionId || urlAgentId || urlArchProcessId || urlTargetProcessId || page > 1
          ? <ModuleLink to="/replay">清除筛选，查看全部任务</ModuleLink>
          : <><ModuleLink to="/record">从录制批次重放</ModuleLink><ModuleLink to="/golden-suites">执行黄金套件</ModuleLink></>}
        <ModuleLink to="/ci-gates">查看 CI 评估与前置拒绝</ModuleLink>
      </div>}
      {/* 任务主表 */}
      <div className="code-mt-sm">
        {loading ? (
          <div className="code-tpl-loading-screen">正在加载重放任务...</div>
        ) : (
          <ReplayTaskTable
            tasks={tasks}
            onSelectTask={(t) => {
              setSelectedTask(t);
              setReportDrawerOpen(true);
            }}
            onCancelTask={(id) => void handleCancelTask(id)}
            isAdmin={isAdmin}
          />
        )}

        <div className="code-mt-md">
          <Pagination
            totalItems={totalTasks}
            page={page}
            pageSize={pageSize}
            onPageChange={setPage}
            onPageSizeChange={setPageSize}
          />
        </div>
      </div>

      {/* 创建重放任务弹窗 */}
      <ReplayTaskCreatorModal
        open={creatorModalOpen}
        onClose={() => setCreatorModalOpen(false)}
        sessions={sessions}
        processes={processes}
        onSuccess={() => void loadTasks()}
        defaultSessionId={urlSessionId}
        defaultAgentId={urlAgentId}
        defaultArchProcessId={urlArchProcessId}
        defaultTargetProcessId={urlTargetProcessId}
        defaultStrategy={urlStrategy}
      />

      {/* 双层 Diff 回归报告抽屉 */}
      <ReplayReportDrawer
        open={reportDrawerOpen}
        onClose={() => {
          setReportDrawerOpen(false);
          setSelectedTask(null);
          if (urlTaskId) {
            setSearchParams((prev) => {
              const next = new URLSearchParams(prev);
              next.delete('task_id');
              return next;
            });
          }
        }}
        task={selectedTask}
        onRefreshTask={() => {
          void loadTasks();
          if (selectedTask?.id) {
            void replayApi
              .getReplayTask(String(selectedTask.id))
              .then((fresh) => {
                if (fresh) setSelectedTask(fresh);
              })
              .catch(() => {});
          }
        }}
      />
    </div>
  );
};

export default ReplayWorkbenchPage;

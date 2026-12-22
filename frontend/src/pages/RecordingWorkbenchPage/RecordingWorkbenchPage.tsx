import { useConfirm } from '@code/common';
import { useRecent } from '../../hooks/useRecent';
import { ModuleLink } from '../../components/ModuleLink';
import React, { useCallback, useEffect, useRef, useState } from 'react';
import { useSearchParams } from 'react-router-dom';
import { useUrlPagination } from '../../hooks/useUrlPagination';
import { useToast } from '../../utils/toast';
import { useModuleUser } from '../../context/ModuleUserContext';
import * as recordingApi from '../../api/recording';
import * as agentApi from '../../api/agent';
import type { RecordingSession, Process, Agent } from '../../types';
import { ActiveRecordingBanner } from './ActiveRecordingBanner';
import { RecordingStartDrawer } from './RecordingStartDrawer';
import { RecordingSessionTable } from './RecordingSessionTable';
import { SessionContractEventsDrawer } from './SessionContractEventsDrawer';

export const RecordingWorkbenchPage: React.FC = () => {
  const [searchParams, setSearchParams] = useSearchParams();
  const { user } = useModuleUser();
  const toast = useToast();
  const isAdmin = Boolean(user?.is_module_admin || user?.is_super_admin);

  const { page, pageSize, setPage, setPageSize } = useUrlPagination({
    defaultPageSize: 25,
  });

  const sessionId = searchParams.get('session_id') || '';
  const urlScope = searchParams.get('scope') || '';
  const urlSearch = searchParams.get('search') || '';

  const [sessions, setSessions] = useState<RecordingSession[]>([]);
  const [sessionError, setSessionError] = useState('');
  const currentRequest = useRef(0);
  useRecent('record', sessions.find(s => String(s.id) === sessionId)?.id);
  const [totalSessions, setTotalSessions] = useState(0);
  const [loading, setLoading] = useState(false);
  const [activeSession, setActiveSession] = useState<RecordingSession | null>(null);
  const [stopping, setStopping] = useState(false);

  const [allProcesses, setAllProcesses] = useState<Process[]>([]);
  const [allAgents, setAllAgents] = useState<Agent[]>([]);
  const [startModalOpen, setStartModalOpen] = useState(false);
  const [eventsDrawerSession, setEventsDrawerSession] = useState<RecordingSession | null>(null);
  const [eventsDrawerTab, setEventsDrawerTab] = useState<'contract' | 'observation'>('contract');

  // 解析 URL ?auto_start=1&agent_id=<id> 自动唤起协同录制抽屉
  const urlAutoStart = searchParams.get('auto_start') === '1';

  const handleCloseStartModal = useCallback(() => {
    setStartModalOpen(false);
    if (searchParams.get('auto_start') || searchParams.get('agent_id')) {
      setSearchParams((prev) => {
        const next = new URLSearchParams(prev);
        next.delete('auto_start');
        next.delete('agent_id');
        return next;
      }, { replace: true });
    }
  }, [searchParams, setSearchParams]);

  const loadSessions = useCallback(async (options?: { silent?: boolean }) => {
    const serial = ++currentRequest.current;
    const silent = options?.silent ?? false;
    if (!silent) {
      setLoading(true);
    }
    try {
      const res = await recordingApi.listRecordingSessions({
        session_id: sessionId || undefined,
        scope: urlScope ? (urlScope as 'SHARED' | 'PRIVATE') : undefined,
        search: urlSearch || undefined,
        page,
        page_size: pageSize,
      });
      if (serial !== currentRequest.current) return;
      setSessionError('');
      const items = res.items ?? [];
      setSessions(items);
      setTotalSessions(res.total ?? 0);

      // 检索当前是否有处于 RECORDING 态的活跃批次
      const rec = items.find((s) => s.status === 'RECORDING');
      if (rec || sessionId) {
        setActiveSession(rec ?? null);
      } else {
        // 如果当前页或当前筛选条件下未命中，查一次全量 RECORDING 批次同步横幅状态与帧数
        const activeRes = await recordingApi.listRecordingSessions({
          status: 'RECORDING',
          page_size: 1,
        });
        if (serial !== currentRequest.current) return;
        if (activeRes.items && activeRes.items.length > 0) {
          setActiveSession(activeRes.items[0]);
        } else {
          setActiveSession(null);
        }
      }
    } catch (err) {
      if (serial === currentRequest.current && !silent) {
        setSessionError('加载录制批次失败');
        setActiveSession(null);
        toast.error(err instanceof Error ? err.message : '加载录制素材列表失败');
      }
    } finally {
      if (serial === currentRequest.current) {
        setLoading(false);
      }
    }
  }, [sessionId, urlScope, urlSearch, page, pageSize, toast]);

  useEffect(() => {
    setActiveSession(null);
    void loadSessions();
  }, [loadSessions]);

  const hasActiveRecording =
    activeSession?.status === 'RECORDING' ||
    sessions.some((s) => s.status === 'RECORDING');
  const pollingInFlightRef = useRef(false);

  useEffect(() => {
    if (!hasActiveRecording) {
      return;
    }
    const timer = setInterval(() => {
      if (pollingInFlightRef.current) return;
      pollingInFlightRef.current = true;
      void loadSessions({ silent: true }).finally(() => {
        pollingInFlightRef.current = false;
      });
    }, 2000);
    return () => clearInterval(timer);
  }, [hasActiveRecording, loadSessions]);

  // 加载进程与 Agent 基础元数据
  const loadMeta = useCallback(async () => {
    try {
      const [procRes, agentRes] = await Promise.all([
        agentApi.listProcesses({ page_size: 100 }),
        agentApi.listAgents({ page_size: 100 }),
      ]);
      setAllProcesses(procRes.items ?? []);
      setAllAgents(agentRes.items ?? []);
    } catch {
      // 静默
    }
  }, []);

  useEffect(() => {
    void loadMeta();
  }, [loadMeta]);

  useEffect(() => {
    if (urlAutoStart) {
      void loadMeta();
      setStartModalOpen(true);
    }
  }, [urlAutoStart, loadMeta]);

  const reviewChange = useConfirm();
  const handleStopSession = async (sessionId: string, processId?: string) => {
    setStopping(true);
    try {
      const changed = await recordingApi.changeRecording(sessionId, processId, async impact => reviewChange({
        title: impact.ends_session ? '停止他人的共享录制' : '移除共享录制中的进程',
        content: `${impact.owner} 发起的「${impact.name}」任务 #${impact.session_id} 已运行 ${Math.floor(impact.duration_seconds / 60)} 分 ${impact.duration_seconds % 60} 秒。受影响进程为 ${impact.processes.join('、') || '全部目标'}。${impact.ends_session ? '本次操作会结束整个批次。' : '其余进程继续录制。'}发起人将收到站内通知。`,
        confirmText: impact.ends_session ? '停止录制' : '移除进程',
      }));
      if (!changed) return;
      toast.success(processId ? '已移除进程监控' : '录制已停止');
      void loadSessions();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '停止录制失败');
    } finally {
      setStopping(false);
    }
  };

  const handlePublishSession = async (sessionId: string) => {
    try {
      await recordingApi.publishRecordingSession(sessionId);
      toast.success('私有素材已成功晋升为团队公共素材');
      void loadSessions();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '发布素材失败');
    }
  };

  const handleDeleteSession = async (sessionId: string) => {
    try {
      await recordingApi.deleteRecordingSession(sessionId);
      toast.success('录制批次已彻底删除');
      void loadSessions();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '删除录制批次失败');
    }
  };

  const handleScopeChange = (nextScope: string) => {
    setSearchParams((prev) => {
      const next = new URLSearchParams(prev);
      if (nextScope) next.set('scope', nextScope);
      else next.delete('scope');
      next.set('page', '1');
      return next;
    });
  };

  const handleSearchChange = (nextSearch: string) => {
    setSearchParams((prev) => {
      const next = new URLSearchParams(prev);
      if (nextSearch) next.set('search', nextSearch);
      else next.delete('search');
      next.set('page', '1');
      return next;
    });
  };

  return (
    <div className="code-workbench-page code-recording-workbench" data-testid="recording-workbench-page">
      <div className="code-workbench-header">
        <div className="code-workbench-title-group">
          <h2 className="code-workbench-title">调用录制</h2>
          <span className="code-workbench-subtitle">选择环境和进程录制业务操作，也可以直接分析已有批次。</span>
        </div>

        <div className="code-header-actions">
          <button
            type="button"
            className="code-btn code-btn--primary"
            onClick={() => {
              void loadMeta();
              setStartModalOpen(true);
            }}
            data-testid="btn-open-start-recording"
          >
            + 开始录制
          </button>
        </div>
      </div>

      {sessionId && <div className="cc-context">
        <strong>录制批次 #{sessionId}</strong><ModuleLink to="/record">全部批次</ModuleLink>
        {sessions.some(s => String(s.id) === sessionId) &&
          <ModuleLink to={`/call-chains?session_id=${encodeURIComponent(sessionId)}`}>分析本次调用</ModuleLink>}
      </div>}
      {sessionError && <div role="alert" className="cc-context">{sessionError}
        <button type="button" className="btn btn-secondary" onClick={() => void loadSessions()}>重试</button>
      </div>}
      {!loading && !sessionError && !totalSessions && <div className="cc-context">
        {sessionId || urlScope || urlSearch || page > 1
          ? <>当前条件下没有可见批次。<ModuleLink to="/record">清除筛选</ModuleLink></>
          : <>录制一次业务操作后，就可以分析调用链。<ModuleLink to="/agents">检查环境</ModuleLink></>}
      </div>}
      {/* 活跃录制实时监控横幅 */}
      {!loading && <ActiveRecordingBanner
        session={activeSession}
        onStop={handleStopSession}
        onRemove={handleStopSession}
        stopping={stopping}
      />}

      {/* 录制素材台账表格 */}
      <div className="code-mt-md code-page-main-card">
        {!sessionError && <RecordingSessionTable
          sessions={sessions}
          total={totalSessions}
          page={page}
          pageSize={pageSize}
          onPageChange={setPage}
          onPageSizeChange={setPageSize}
          scopeFilter={urlScope}
          onScopeFilterChange={handleScopeChange}
          search={urlSearch}
          onSearchChange={handleSearchChange}
          currentUserId={user?.id}
          isAdmin={isAdmin}
          onPublish={handlePublishSession}
          onDelete={handleDeleteSession}
          onInspectEvents={(sess, tab) => {
            setEventsDrawerTab(tab ?? 'contract');
            setEventsDrawerSession(sess);
          }}
          loading={loading}
        />}
      </div>

      {/* 契约事件明细与对账抽屉 */}
      <SessionContractEventsDrawer
        open={Boolean(eventsDrawerSession)}
        onClose={() => setEventsDrawerSession(null)}
        session={eventsDrawerSession}
        initialTab={eventsDrawerTab}
      />

      {/* 发起多进程协同录制抽屉 */}
      <RecordingStartDrawer
        open={startModalOpen}
        onClose={handleCloseStartModal}
        onSuccess={() => {
          handleCloseStartModal();
          void loadSessions();
        }}
        allProcesses={allProcesses}
        allAgents={allAgents}
        isAdmin={isAdmin}
      />
    </div>
  );
};

export default RecordingWorkbenchPage;

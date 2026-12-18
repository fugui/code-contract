import { useRecent } from '../../hooks/useRecent';
import { ModuleLink } from '../../components/ModuleLink';
import React, { useCallback, useEffect, useRef, useState } from 'react';
import { useSearchParams } from 'react-router-dom';
import { Pagination } from '@code/common';
import { useUrlPagination } from '../../hooks/useUrlPagination';
import { useToast } from '../../utils/toast';
import { useModuleUser } from '../../context/ModuleUserContext';
import * as recordingApi from '../../api/recording';
import * as agentApi from '../../api/agent';
import * as eventApi from '../../api/contract_event';
import type {
  CallChainEventNodeDTO,
  ContractEventAnatomyDTO,
  ContractEventRecord,
  RpcRecordSummary,
  RecordingSession,
  Process,
  Agent,
  PacketAnatomyDrawerDTO,
  CallChainGroupDTO,
  EntityLifecycleChainDTO,
} from '../../types';
import { ContractEventTable } from '../../components/ContractEventTable/ContractEventTable';
import { DebugSessionContextBar } from './DebugSessionContextBar';
import { LiveRpcFilterForm, type RpcFilterValues } from './LiveRpcFilterForm';
import { RpcRecordTable } from './RpcRecordTable';
import { CallChainTreeTable } from './CallChainTreeTable';
import { EntityLifecycleFilterStrip } from './EntityLifecycleFilterStrip';
import { CallChainSequenceDrawer } from './CallChainSequenceDrawer';
import { SinglePacketReplayDrawer } from './SinglePacketReplayDrawer';
import { GoldenCurateDrawer } from './GoldenCurateDrawer';
import { PacketAnatomyDrawer, EventAnatomyDrawer } from '../../components/PacketAnatomyDrawer';
import { CaseMutationWorkbenchDrawer } from '../../components/CaseMutationWorkbench';
import './CallChainWorkbenchPage.css';

export const CallChainWorkbenchPage: React.FC = () => {
  const [searchParams, setSearchParams] = useSearchParams();
  const { user } = useModuleUser();
  const toast = useToast();

  const { page, pageSize, setPage, setPageSize } = useUrlPagination({
    defaultPageSize: 25,
  });

  const urlSessionId = searchParams.get('session_id') || '';
  const urlLive = searchParams.get('live') === '1';
  const urlTraceId = searchParams.get('trace_id') || '';
  const urlServiceName = searchParams.get('service_name') || '';
  const urlSearch = searchParams.get('search') || '';
  const urlView = (searchParams.get('view') as 'tree' | 'flat' | 'events') || 'tree';
  const urlEntityKey = searchParams.get('entity_key') || undefined;
  const urlSeqRootId = searchParams.get('seq_root_id') || undefined;
  const urlHideNoise = searchParams.get('hide_noise') !== '0';

  const [viewMode, setViewMode] = useState<'tree' | 'flat' | 'events'>(urlView);
  const [selectedEntityKey, setSelectedEntityKey] = useState<string | undefined>(urlEntityKey);
  const [forceExpandAll, setForceExpandAll] = useState<boolean | undefined>(undefined);
  const [hideNoise, setHideNoise] = useState<boolean>(urlHideNoise);
  const [hiddenNoiseCount, setHiddenNoiseCount] = useState<number>(0);
  const [tempMutedServices, setTempMutedServices] = useState<string[]>([]);
  const isAdmin = Boolean(user?.is_super_admin || user?.is_module_admin);

  const [sessions, setSessions] = useState<RecordingSession[]>([]);
  const [sessionsState, setSessionsState] = useState<'loading' | 'ready' | 'error'>('loading');
  const [attempt, setAttempt] = useState(0);
  const selectedSessionId = urlSessionId
    ? sessions.some(s => String(s.id) === urlSessionId) ? urlSessionId : ''
    : String(sessions[0]?.id ?? '');
  useRecent('chain', selectedSessionId);
  const dataRequest = useRef(0);
  const [liveMode, setLiveMode] = useState<boolean>(urlLive);
  const [isPaused, setIsPaused] = useState<boolean>(false);

  // 树表与平铺表数据
  const [treeGroups, setTreeGroups] = useState<CallChainGroupDTO[]>([]);
  const [entityChains, setEntityChains] = useState<EntityLifecycleChainDTO[]>([]);
  const [records, setRecords] = useState<RpcRecordSummary[]>([]);
  const [totalRecords, setTotalRecords] = useState<number>(0);
  const [sessionEventCount, setSessionEventCount] = useState<number>(0);
  const [loading, setLoading] = useState<boolean>(false);

  const [allProcesses, setAllProcesses] = useState<Process[]>([]);
  const [allAgents, setAllAgents] = useState<Agent[]>([]);

  // 筛选器状态
  const [filters, setFilters] = useState<RpcFilterValues>({
    trace_id: urlTraceId || undefined,
    service_name: urlServiceName || undefined,
    keyword: urlSearch || undefined,
  });

  // 时序泳道抽屉
  const [sequenceDrawerOpen, setSequenceDrawerOpen] = useState(false);
  const [sequenceRootRecordId, setSequenceRootRecordId] = useState<string | undefined>(urlSeqRootId);
  const [sequenceReplayTaskId, setSequenceReplayTaskId] = useState<string | undefined>(undefined);

  // 解剖与单包重放抽屉
  const [anatomyDrawerOpen, setAnatomyDrawerOpen] = useState(false);
  const [anatomyData, setAnatomyData] = useState<PacketAnatomyDrawerDTO | null>(null);
  const [loadingAnatomy, setLoadingAnatomy] = useState(false);
  const [selectedRecordForAnatomy, setSelectedRecordForAnatomy] = useState<RpcRecordSummary | null>(null);
  const [eventAnatomyOpen, setEventAnatomyOpen] = useState(false);
  const [eventAnatomyLoading, setEventAnatomyLoading] = useState(false);
  const [eventAnatomyData, setEventAnatomyData] = useState<ContractEventAnatomyDTO | null>(null);

  const [singleReplayDrawerOpen, setSingleReplayDrawerOpen] = useState(false);
  const [recordForReplay, setRecordForReplay] = useState<RpcRecordSummary | null>(null);

  // 黄金契约沉淀抽屉
  const [curateDrawerOpen, setCurateDrawerOpen] = useState(false);
  const [recordForCurate, setRecordForCurate] = useState<RpcRecordSummary | null>(null);
  const [curateRelatedIds, setCurateRelatedIds] = useState<number[]>([]);

  // 用例变异工坊抽屉 (ADR-39 入口 A)
  const [mutationDrawerOpen, setMutationDrawerOpen] = useState(false);
  const [recordForMutation, setRecordForMutation] = useState<RpcRecordSummary | null>(null);

  // 从接口进入时仅列出匹配该服务的批次，显式指定的历史批次可跨页定位。
  useEffect(() => {
    let active = true;
    setSessionsState('loading');
    setSessions([]);
    setLoading(false);
    setHiddenNoiseCount(0);
    setTreeGroups([]);
    setRecords([]);
    setEntityChains([]);
    setTotalRecords(0);
    dataRequest.current++;
    void (async () => {
      try {
        const res = await recordingApi.listRecordingSessions({
          page_size: 100, service_name: urlServiceName || undefined,
        });
        const items = [...(res.items ?? [])];
        if (/^[1-9]\d*$/.test(urlSessionId) && !items.some(s => String(s.id) === urlSessionId)) {
          const target = await recordingApi.listRecordingSessions({ session_id: urlSessionId, service_name: urlServiceName || undefined, page_size: 1 });
          if (target.items?.length) items.unshift(target.items[0]);
        }
        if (active) {
          setSessions(items);
          setSessionsState('ready');
        }
      } catch {
        if (active) setSessionsState('error');
      }
    })();
    return () => { active = false; };
  }, [urlSessionId, urlServiceName, attempt]);

  useEffect(() => {
    setFilters(prev => ({ ...prev, service_name: urlServiceName || undefined, keyword: urlSearch || undefined, trace_id: urlTraceId || undefined }));
  }, [urlServiceName, urlSearch, urlTraceId]);

  // 2. 初始化拉取进程与 Agent
  useEffect(() => {
    void (async () => {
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
    })();
  }, []);

  // 3. 核心数据加载 (按 viewMode 切换树表或平铺表)
  const loadData = useCallback(async () => {
    if (!selectedSessionId || viewMode === 'events') return;
    const serial = ++dataRequest.current;
    setLoading(true);

    try {
      if (viewMode === 'tree') {
        const res = await recordingApi.listCallChains(selectedSessionId, {
          direction: filters.direction,
          exchange_type: filters.exchange_type,
          service_name: filters.service_name,
          operation: filters.operation,
          sno: filters.sno,
          trace_id: filters.trace_id,
          entity_key: selectedEntityKey,
          keyword: filters.keyword,
          is_replayable: filters.is_replayable,
          has_error: filters.has_error,
          hide_noise: hideNoise,
          exclude_services: tempMutedServices,
          page,
          page_size: pageSize,
        });
        if (dataRequest.current !== serial) return;
        setTreeGroups(res.items ?? []);
        setTotalRecords(res.total ?? 0);
        setEntityChains(res.entity_chains ?? []);
        setHiddenNoiseCount(res.hidden_noise_count ?? 0);
        if (typeof res.session_event_count === 'number') {
          setSessionEventCount(res.session_event_count);
        }
      } else {
        const res = await recordingApi.listRpcRecords({
          session_id: selectedSessionId,
          direction: filters.direction,
          exchange_type: filters.exchange_type,
          service_name: filters.service_name,
          operation: filters.operation,
          sno: filters.sno,
          trace_id: filters.trace_id,
          keyword: filters.keyword,
          sort_dir: 'asc',
          is_replayable: filters.is_replayable,
          has_error: filters.has_error,
          hide_noise: hideNoise,
          exclude_services: tempMutedServices,
          page,
          page_size: pageSize,
        });
        if (dataRequest.current !== serial) return;
        setRecords(res.items ?? []);
        setTotalRecords(res.total ?? 0);
        setHiddenNoiseCount(res.hidden_noise_count ?? 0);
      }
    } catch (err) {
      if (dataRequest.current === serial) toast.error(err instanceof Error ? err.message : '检索 RPC 记录数据失败');
    } finally {
      if (dataRequest.current === serial) setLoading(false);
    }
  }, [selectedSessionId, viewMode, filters, selectedEntityKey, hideNoise, tempMutedServices, page, pageSize, toast]);

  useEffect(() => {
    void loadData();
  }, [loadData]);

  const currentSessionIsRecording = sessions.some(
    (s) => String(s.id) === String(selectedSessionId) && s.status === 'RECORDING'
  );
  const sessionRefreshInFlightRef = useRef(false);

  const refreshSelectedSession = useCallback(async () => {
    if (!selectedSessionId || sessionRefreshInFlightRef.current) return;
    sessionRefreshInFlightRef.current = true;
    try {
      const fresh = await recordingApi.getRecordingSession(selectedSessionId);
      setSessions((prev) => {
        if (!prev.some(s => String(s.id) === String(selectedSessionId))) return prev;
        const idx = prev.findIndex((s) => String(s.id) === String(fresh.id));
        if (idx < 0) return prev;
        const next = [...prev];
        next[idx] = fresh;
        return next;
      });
    } catch {
      // 静默
    } finally {
      sessionRefreshInFlightRef.current = false;
    }
  }, [selectedSessionId]);

  useEffect(() => {
    if (!currentSessionIsRecording || isPaused) return;
    const timer = setInterval(() => {
      void refreshSelectedSession();
    }, 2000);
    return () => clearInterval(timer);
  }, [currentSessionIsRecording, isPaused, refreshSelectedSession]);

  // 4. 定时跟流
  useEffect(() => {
    if (!liveMode || isPaused) return;
    const timer = setInterval(() => {
      void loadData();
    }, 2000);
    return () => clearInterval(timer);
  }, [liveMode, isPaused, loadData]);

  // URL 参数同步
  const handleSelectSession = (id: string) => {
    setTempMutedServices([]);
    setSelectedEntityKey(undefined);
    setSearchParams((prev) => {
      const next = new URLSearchParams(prev);
      next.set('session_id', id);
      next.delete('entity_key');
      next.set('page', '1');
      return next;
    });
  };

  const handleViewModeChange = (mode: 'tree' | 'flat' | 'events') => {
    setViewMode(mode);
    setPage(1);
    setSearchParams((prev) => {
      const next = new URLSearchParams(prev);
      next.set('view', mode);
      next.set('page', '1');
      return next;
    });
  };

  const handleSelectEntityKey = (key: string | undefined) => {
    setSelectedEntityKey(key);
    setPage(1);
    setSearchParams((prev) => {
      const next = new URLSearchParams(prev);
      if (key) {
        next.set('entity_key', key);
      } else {
        next.delete('entity_key');
      }
      next.set('page', '1');
      return next;
    });
  };

  const handleFilterChange = (updates: Partial<RpcFilterValues>) => {
    setFilters((prev) => ({ ...prev, ...updates }));
    setPage(1);
  };

  const handleFilterReset = () => {
    setFilters({});
    setSelectedEntityKey(undefined);
    setTempMutedServices([]);
    setPage(1);
    setSearchParams((prev) => {
      const next = new URLSearchParams(prev);
      next.delete('entity_key');
      next.delete('trace_id');
      next.delete('service_name');
      next.delete('search');
      if (selectedSessionId) next.set('session_id', String(selectedSessionId));
      next.set('page', '1');
      return next;
    });
  };

  const handleToggleHideNoise = () => {
    const next = !hideNoise;
    setHideNoise(next);
    setPage(1);
    setSearchParams((prev) => {
      const sp = new URLSearchParams(prev);
      if (next) {
        sp.delete('hide_noise');
      } else {
        sp.set('hide_noise', '0');
      }
      sp.set('page', '1');
      return sp;
    });
  };

  const handleMuteServiceInView = (serviceName: string) => {
    const trimmed = serviceName.trim();
    if (!trimmed) return;
    setTempMutedServices((prev) => {
      if (prev.some((s) => s.toLowerCase() === trimmed.toLowerCase())) {
        return prev;
      }
      return [...prev, trimmed];
    });
    setHideNoise(true);
    setPage(1);
    toast.info(`已在本视图临时屏蔽服务: ${trimmed}`);
  };

  const handleAddGlobalNoiseRule = async (serviceName: string) => {
    const trimmed = serviceName.trim();
    if (!trimmed) return;
    try {
      await recordingApi.appendGlobalNoiseRule(trimmed);
      setHideNoise(true);
      setPage(1);
      toast.success(`已将 [${trimmed}] 加入全局噪音名单`);
      await loadData();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '加入全局噪音名单失败');
    }
  };

  const handleOpenAnatomy = async (record: RpcRecordSummary) => {
    setSelectedRecordForAnatomy(record);
    setAnatomyDrawerOpen(true);
    setLoadingAnatomy(true);
    try {
      const data = await recordingApi.getRpcRecordAnatomy(record.id, record.session_id);
      setAnatomyData(data);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '获取报文四段解剖失败');
    } finally {
      setLoadingAnatomy(false);
    }
  };

  const handleOpenEventAnatomy = async (ev: Pick<ContractEventRecord | CallChainEventNodeDTO, 'id'>) => {
    setEventAnatomyOpen(true);
    setEventAnatomyLoading(true);
    try {
      const dto = await eventApi.getContractEventAnatomy(ev.id, selectedSessionId);
      setEventAnatomyData(dto);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '获取契约事件解剖失败');
      setEventAnatomyData(null);
    } finally {
      setEventAnatomyLoading(false);
    }
  };

  const handleOpenSingleReplay = (record: RpcRecordSummary) => {
    setRecordForReplay(record);
    setSingleReplayDrawerOpen(true);
  };

  const handleOpenCurate = (record: RpcRecordSummary, relatedIds: number[]) => {
    setRecordForCurate(record);
    setCurateRelatedIds(relatedIds);
    setCurateDrawerOpen(true);
  };

  const handleOpenSequenceDrawer = (rootRecordId: string) => {
    setSequenceRootRecordId(rootRecordId);
    setSequenceReplayTaskId(undefined);
    setSequenceDrawerOpen(true);
  };

  const handleOpenSequenceWithTask = (rootRecordId: string, replayTaskId: string) => {
    setSequenceRootRecordId(rootRecordId);
    setSequenceReplayTaskId(replayTaskId);
    setSequenceDrawerOpen(true);
  };

  const handleOpenMutationFromRecord = (record: RpcRecordSummary) => {
    setRecordForMutation(record);
    setMutationDrawerOpen(true);
  };

  return (
    <div className="code-workbench-page code-call-chain-workbench" data-testid="call-chain-workbench-page">
      <div className="code-workbench-header">
        <div className="code-workbench-title-group">
          <h2 className="code-workbench-title">调用链分析</h2>
          <span className="code-workbench-subtitle">查看一次请求经过的服务、调用参数、耗时和异常位置。</span>
        </div>
      </div>

      {sessionsState === 'error' && <div role="alert" className="cc-context">
        无法加载录制批次。<button type="button" className="btn btn-secondary" onClick={() => setAttempt(n => n + 1)}>重试</button>
      </div>}
      {sessionsState === 'ready' && !selectedSessionId && <div className="cc-context">
        {urlSessionId ? '指定的批次不可用。' : urlServiceName ? `没有包含 ${urlServiceName} 的可见录制批次。` : '尚无可分析的录制批次。'}
        <ModuleLink to="/record">前往调用录制</ModuleLink>
        <ModuleLink to="/record?scope=SHARED">查看共享批次</ModuleLink>
        {(urlSessionId || urlServiceName) && <ModuleLink to="/call-chains">清除筛选</ModuleLink>}
      </div>}
      {urlServiceName && selectedSessionId && <div className="cc-context">
        服务范围 · {urlServiceName} <button type="button" className="btn btn-secondary btn-sm" onClick={handleFilterReset}>清除筛选</button>
      </div>}
      {/* 批次上下文导航条与视图切换 */}
      <DebugSessionContextBar
        currentSessionId={selectedSessionId}
        sessions={sessions}
        onSelectSession={handleSelectSession}
        liveStreamActive={liveMode}
        onToggleLiveStream={() => setLiveMode((prev) => !prev)}
        isPaused={isPaused}
        onTogglePause={() => setIsPaused((prev) => !prev)}
        viewMode={viewMode}
        onChangeViewMode={handleViewModeChange}
        sessionEventCount={sessionEventCount || sessions.find((s) => String(s.id) === String(selectedSessionId))?.captured_event_count || 0}
        onToggleExpandAll={(expand) => setForceExpandAll(expand)}
        hideNoise={hideNoise}
        hiddenNoiseCount={hiddenNoiseCount}
        onToggleHideNoise={handleToggleHideNoise}
      />

      {/* 识别出的有状态业务实体胶囊筛选条 */}
      {viewMode === 'tree' && entityChains.length > 0 && (
        <EntityLifecycleFilterStrip
          chains={entityChains}
          selectedEntityKey={selectedEntityKey}
          onSelectEntityKey={handleSelectEntityKey}
        />
      )}

      {/* 报文检索多维过滤栏 (含 has_error) */}
      <div className="code-mt-sm">
        <LiveRpcFilterForm
          filters={filters}
          onChange={handleFilterChange}
          onReset={handleFilterReset}
        />
      </div>

      {/* 本次视图临时屏蔽胶囊栏 */}
      {tempMutedServices.length > 0 && (
        <div className="code-temp-muted-strip code-mt-xs" data-testid="temp-muted-services-strip">
          <span className="code-text-xs code-text-secondary">本次视图临时屏蔽:</span>
          {tempMutedServices.map((svc) => (
            <span key={svc} className="code-temp-muted-chip">
              <code className="code-font-mono">{svc}</code>
              <button
                type="button"
                className="code-temp-muted-chip__close"
                aria-label={`取消屏蔽 ${svc}`}
                onClick={() => {
                  setTempMutedServices((prev) => prev.filter((item) => item !== svc));
                  setPage(1);
                }}
              >
                ×
              </button>
            </span>
          ))}
          <button
            type="button"
            className="code-btn code-btn--secondary code-btn--xs"
            onClick={() => {
              setTempMutedServices([]);
              setPage(1);
            }}
          >
            清空屏蔽
          </button>
        </div>
      )}

      {/* 主表格：根据 viewMode 展示调用树、原始时序平铺或契约事件 */}
      <div className="code-mt-sm code-page-main-card">
        {viewMode === 'events' ? (
          selectedSessionId ? (
            <div style={{ padding: '12px' }}>
              <ContractEventTable
                sessionId={selectedSessionId}
                onInspectEvent={(ev) => void handleOpenEventAnatomy(ev)}
                onFilterTrace={(tid) => {
                  setFilters((prev) => ({ ...prev, trace_id: tid }));
                  handleViewModeChange('tree');
                  toast.info(`已切换至调用树并过滤 TraceID: ${tid}`);
                }}
              />
            </div>
          ) : (
            <div className="code-page-state">请先选择录制批次</div>
          )
        ) : (
          <>
            {viewMode === 'tree' ? (
              <CallChainTreeTable
                groups={treeGroups}
                loading={loading}
                onSelectRecordForAnatomy={(r) => void handleOpenAnatomy(r)}
                onOpenSequenceDrawer={handleOpenSequenceDrawer}
                onSinglePacketReplay={handleOpenSingleReplay}
                onCurateRecord={handleOpenCurate}
                onInspectEvent={(ev) => void handleOpenEventAnatomy(ev)}
                forceExpandAll={forceExpandAll}
                isAdmin={isAdmin}
                onMuteServiceInView={handleMuteServiceInView}
                onAddGlobalNoiseRule={(svc) => void handleAddGlobalNoiseRule(svc)}
              />
            ) : (
              <RpcRecordTable
                records={records}
                onSelectRecord={(r) => void handleOpenAnatomy(r)}
                selectedRecordId={selectedRecordForAnatomy?.id}
                onSinglePacketReplay={handleOpenSingleReplay}
                loading={loading}
                isAdmin={isAdmin}
                onMuteServiceInView={handleMuteServiceInView}
                onAddGlobalNoiseRule={(svc) => void handleAddGlobalNoiseRule(svc)}
              />
            )}

            <div className="code-page-pagination">
              <Pagination
                totalItems={totalRecords}
                page={page}
                pageSize={pageSize}
                onPageChange={setPage}
                onPageSizeChange={setPageSize}
              />
            </div>
          </>
        )}
      </div>

      {/* 全链路交互式时序泳道抽屉 (双栏联动) */}
      <CallChainSequenceDrawer
        open={sequenceDrawerOpen}
        onClose={() => setSequenceDrawerOpen(false)}
        sessionId={selectedSessionId}
        rootRecordId={sequenceRootRecordId}
        replayTaskId={sequenceReplayTaskId}
        hideNoise={hideNoise}
        excludeServices={tempMutedServices}
      />

      {/* 四段深度报文解剖抽屉 */}
      <PacketAnatomyDrawer
        open={anatomyDrawerOpen}
        onClose={() => setAnatomyDrawerOpen(false)}
        data={anatomyData}
        loading={loadingAnatomy}
        onRedecode={async (recId, versionId) => {
          try {
            const redecoded = await recordingApi.redecodeRpcRecord(recId, versionId);
            setAnatomyData((prev) => prev?.recordId === recId ? redecoded : prev);
          } catch (err) {
            toast.error(err instanceof Error ? err.message : '重新解码失败');
          }
        }}
        onFilterTrace={(tid) => {
          setFilters((prev) => ({ ...prev, trace_id: tid }));
          setAnatomyDrawerOpen(false);
          toast.info(`已应用 TraceID 过滤: ${tid}`);
        }}
        extraActions={
          selectedRecordForAnatomy?.direction === 'INGRESS' &&
          selectedRecordForAnatomy?.is_replayable ? (
            <div style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
              <button
                type="button"
                className="code-btn code-btn--secondary code-btn--sm"
                onClick={() => {
                  setAnatomyDrawerOpen(false);
                  handleOpenMutationFromRecord(selectedRecordForAnatomy);
                }}
                data-testid="btn-drawer-mutate-record"
              >
                改参派生用例
              </button>
              <button
                type="button"
                className="code-btn code-btn--primary code-btn--sm"
                onClick={() => {
                  setAnatomyDrawerOpen(false);
                  handleOpenSingleReplay(selectedRecordForAnatomy);
                }}
                data-testid="btn-drawer-single-replay"
              >
                调用链闭包重放 &rarr;
              </button>
            </div>
          ) : null
        }
      />

      {/* 调用链闭包重放调试抽屉 */}
      <SinglePacketReplayDrawer
        open={singleReplayDrawerOpen}
        onClose={() => setSingleReplayDrawerOpen(false)}
        record={recordForReplay}
        allProcesses={allProcesses}
        allAgents={allAgents}
        currentUserId={user?.id}
        onOpenSequenceWithTask={handleOpenSequenceWithTask}
        onOpenMutationWorkbench={(rec) => {
          setSingleReplayDrawerOpen(false);
          handleOpenMutationFromRecord(rec);
        }}
      />

      {/* 黄金契约自包含快照沉淀抽屉 */}
      <GoldenCurateDrawer
        open={curateDrawerOpen}
        onClose={() => setCurateDrawerOpen(false)}
        record={recordForCurate}
        sessionId={Number(selectedSessionId)}
        allProcesses={allProcesses}
        relatedRecordIds={curateRelatedIds}
      />

      {/* 用例变异工坊抽屉 (ADR-39 入口 A) */}
      <CaseMutationWorkbenchDrawer
        open={mutationDrawerOpen}
        onClose={() => setMutationDrawerOpen(false)}
        mode="create_from_record"
        sourceType="RECORD"
        sourceId={recordForMutation ? Number(recordForMutation.id) : null}
        allProcesses={allProcesses}
        allAgents={allAgents}
      />

      {/* 契约事件报文解剖抽屉 */}
      <EventAnatomyDrawer
        open={eventAnatomyOpen}
        onClose={() => setEventAnatomyOpen(false)}
        data={eventAnatomyData}
        loading={eventAnatomyLoading}
        onFilterTrace={(tid) => {
          setFilters((prev) => ({ ...prev, trace_id: tid }));
          setEventAnatomyOpen(false);
          handleViewModeChange('tree');
          toast.info(`已应用 TraceID 过滤: ${tid}`);
        }}
      />
    </div>
  );
};

export default CallChainWorkbenchPage;

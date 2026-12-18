import { describe, it, expect } from 'vitest';
import { renderToString } from 'react-dom/server';
import { StaticRouter } from 'react-router-dom/server';
import type { RecordingSession } from '../types';
import { ActiveRecordingBanner } from '../pages/RecordingWorkbenchPage/ActiveRecordingBanner';
import { RecordingSessionTable } from '../pages/RecordingWorkbenchPage/RecordingSessionTable';
import { DebugSessionContextBar } from '../pages/CallChainWorkbenchPage/DebugSessionContextBar';
import { ModuleUserProvider } from '../context/ModuleUserContext';
import { resolveModulePath } from '../hooks/useModulePath';

export function testSessionLedger_ActionsAndCrossWorkbenchLinks(): void {
  const activeSession: RecordingSession = {
    id: 'active-1',
    session_no: 'REC-2026-ACTIVE',
    name: '在线全链路协同录制',
    scope: 'SHARED',
    status: 'RECORDING',
    target_process_ids: ['p1', 'p2'],
    process_snapshots: [{process_id:'p1',name:'OrderServer'}],
    max_duration_sec: 1800,
    max_frames: 100000,
    captured_frames: 8888,
    process_diagnostics: [
      {
        process_id: 'p1',
        process_name: 'OrderServer',
        pid: 1234,
        listen_port: 9091,
        established_conns_count: 3,
        need_reconnect: true,
      },
    ],
  };

  const stoppedSessions: RecordingSession[] = [
    {
      id: 'sess-shared',
      session_no: 'REC-SHARED-01',
      name: '公共基线素材',
      scope: 'SHARED',
      status: 'COMPLETED',
      owner_id: '999',
      owner_name: '王五',
      target_process_ids: ['p1'],
      max_duration_sec: 1800,
      max_frames: 100000,
      captured_frames: 1200,
      created_at: '2026-11-01T08:00:00Z',
    },
    {
      id: 'sess-private-me',
      session_no: 'REC-PRIVATE-02',
      name: '本人私有调试素材',
      scope: 'PRIVATE',
      owner_id: '100',
      owner_name: '张三',
      status: 'COMPLETED',
      target_process_ids: ['p2'],
      max_duration_sec: 1800,
      max_frames: 100000,
      captured_frames: 350,
      created_at: '2026-11-01T08:10:00Z',
    },
    {
      id: 'sess-private-other',
      session_no: 'REC-PRIVATE-03',
      name: '他人私有素材',
      scope: 'PRIVATE',
      owner_id: '999',
      owner_name: '李四',
      status: 'COMPLETED',
      target_process_ids: ['p3'],
      max_duration_sec: 1800,
      max_frames: 100000,
      captured_frames: 420,
      created_at: '2026-11-01T08:20:00Z',
    },
  ];

  const noop = () => {};
  const asyncNoop = async () => {};

  // 1. 顶部 ActiveRecordingBanner 展示活跃批次帧数与【实时跟流调试】链接（指向 /call-chains?session_id=active&live=1）
  const bannerHtml = renderToString(
    <StaticRouter location="/">
      <ActiveRecordingBanner session={activeSession} onStop={asyncNoop} onRemove={asyncNoop} />
    </StaticRouter>
  );
  expect(bannerHtml).toContain('8888 帧');
  expect(bannerHtml).toContain('/call-chains?session_id=active-1&amp;live=1');
  expect(bannerHtml).toContain('实时跟流调试');
  expect(bannerHtml).toContain('停止录制');
  expect(bannerHtml).toContain('移除 OrderServer');
  // A-01 存量长连接提示
  expect(bannerHtml).toContain('A-01');
  expect(bannerHtml).toContain('OrderServer');

  // 2. 台账行 [去调试]、[发起重放]、[架构验证] 链接格式断言
  const tableHtml = renderToString(
    <StaticRouter location="/">
      <RecordingSessionTable
        sessions={stoppedSessions}
        total={3}
        page={1}
        pageSize={25}
        onPageChange={noop}
        onPageSizeChange={noop}
        scopeFilter=""
        onScopeFilterChange={noop}
        search=""
        onSearchChange={noop}
        currentUserId={100}
        isAdmin={false}
        onPublish={asyncNoop}
        onDelete={asyncNoop}
      />
    </StaticRouter>
  );

  // 校验跨工作台跳转链接
  expect(tableHtml).toContain('/call-chains?session_id=sess-shared');
  expect(tableHtml).toContain('/replay?session_id=sess-shared&amp;auto_create=1');
  expect(tableHtml).toContain('/topology?session_id=sess-shared');

  // 3. 普通用户仅对本人 PRIVATE 批次可见 [发布共享] 与 [删除]
  // 对于 sess-private-me (owner_id=100, currentUserId=100):
  expect(tableHtml).toContain('data-testid="action-publish-sess-private-me"');
  expect(tableHtml).toContain('data-testid="action-delete-sess-private-me"');

  // 对于 sess-shared: 普通用户不可发布、不可删除
  expect(tableHtml).not.toContain('data-testid="action-publish-sess-shared"');
  expect(tableHtml).not.toContain('data-testid="action-delete-sess-shared"');

  // 对于 sess-private-other (他人私有素材): 普通用户不可发布、不可删除
  expect(tableHtml).not.toContain('data-testid="action-publish-sess-private-other"');
  expect(tableHtml).not.toContain('data-testid="action-delete-sess-private-other"');
}

export function testSessionLedger_EmbeddedModulePrefixLinks(): void {
  const session: RecordingSession = {
    id: 'sess-embed',
    session_no: 'REC-EMBED-001',
    name: '嵌入模式批次',
    scope: 'PRIVATE',
    owner_id: '100',
    status: 'COMPLETED',
    target_process_ids: ['p1'],
    max_duration_sec: 600,
    max_frames: 1000,
    captured_frames: 1,
  };
  const noop = () => {};
  const asyncNoop = async () => {};

  const html = renderToString(
    <ModuleUserProvider
      value={{ user: null, loadingUser: false, isEmbedded: true, reloadUser: asyncNoop }}
    >
      <StaticRouter location="/">
        <RecordingSessionTable
          sessions={[session]}
          total={1}
          page={1}
          pageSize={25}
          onPageChange={noop}
          onPageSizeChange={noop}
          scopeFilter=""
          onScopeFilterChange={noop}
          search=""
          onSearchChange={noop}
          currentUserId={100}
          isAdmin={false}
          onPublish={asyncNoop}
          onDelete={asyncNoop}
        />
      </StaticRouter>
    </ModuleUserProvider>
  );

  // 嵌入宿主门户时，所有模块内跳转必须携带 /contract 前缀
  expect(html).toContain('href="/contract/call-chains?session_id=sess-embed"');
  expect(html).toContain('href="/contract/replay?session_id=sess-embed&amp;auto_create=1"');
  expect(html).toContain('href="/contract/topology?session_id=sess-embed"');
  expect(html).not.toContain('href="/call-chains');

  // 批次流水号可点击，直达该批次录制数据流
  expect(html).toContain('data-testid="session-no-link-sess-embed"');

  // 操作列统一为图标 + Tips 模式
  expect(html).toContain('data-tip="进入调用链分析"');
  expect(html).toContain('data-tip="发布为团队共享素材"');
  expect(html).toContain('data-tip="删除此录制批次"');
}

describe('RecordingWorkbench Test Suite', () => {
  it('TC-RECORD-01: 活跃录制横幅、素材台账操作列与跨页深链校验', () => {
    testSessionLedger_ActionsAndCrossWorkbenchLinks();
  });

  it('TC-RECORD-02: 嵌入模式下批次流水号与快捷操作跳转携带模块前缀', () => {
    testSessionLedger_EmbeddedModulePrefixLinks();
  });

  it('TC-RECORD-03: resolveModulePath 按运行模式解析模块内路径', () => {
    expect(resolveModulePath('/call-chains?session_id=s1', true)).toBe('/contract/call-chains?session_id=s1');
    expect(resolveModulePath('/call-chains?session_id=s1', false)).toBe('/call-chains?session_id=s1');
  });

  it('TC-RECORD-04: 进行中批次表格帧数与调试栏数值/字符串 ID 匹配渲染总帧数', () => {
    const recordingSession: RecordingSession = {
      id: '42',
      session_no: 'QREC_20261126025119_5720',
      name: '直录-local-025119',
      scope: 'SHARED',
      status: 'RECORDING',
      target_process_ids: ['1'],
      max_duration_sec: 300,
      max_frames: 10000,
      captured_frames: 128,
    };
    const noop = () => {};
    const asyncNoop = async () => {};

    const tableHtml = renderToString(
      <StaticRouter location="/">
        <RecordingSessionTable
          sessions={[recordingSession]}
          total={1}
          page={1}
          pageSize={25}
          onPageChange={noop}
          onPageSizeChange={noop}
          scopeFilter=""
          onScopeFilterChange={noop}
          search=""
          onSearchChange={noop}
          currentUserId={1}
          isAdmin={true}
          onPublish={asyncNoop}
          onDelete={asyncNoop}
        />
      </StaticRouter>
    );
    expect(tableHtml.replace(/<!-- -->/g, '')).toContain('128 帧');

    // 模拟后端 JSON 数值 id 与 URL 字符串 currentSessionId 混用
    const numericIdSession = {
      ...recordingSession,
      id: 42 as unknown as string,
    };
    const debugBarHtml = renderToString(
      <DebugSessionContextBar
        currentSessionId="42"
        sessions={[numericIdSession]}
        onSelectSession={noop}
        liveStreamActive={true}
        onToggleLiveStream={noop}
        isPaused={false}
        onTogglePause={noop}
      />
    );
    expect(debugBarHtml.replace(/<!-- -->/g, '')).toContain('总帧数: 128');
    expect(debugBarHtml).toContain('录制中实时流');
  });

  it('TC-RECORD-05: 过滤同步 EGRESS 时渲染 MOCK_MISS 风险提示，仅 ONEWAY 时不显示', () => {
    const syncFilteredSession: RecordingSession = {
      id: 'sess-sync-filtered',
      session_no: 'REC_SYNC_NOISE',
      name: '含同步噪音过滤批次',
      scope: 'SHARED',
      status: 'COMPLETED',
      target_process_ids: ['1'],
      max_duration_sec: 300,
      max_frames: 1000,
      captured_frames: 10,
      filtered_noise_frames: 5,
      filtered_noise_summary: [
        { direction: 'EGRESS', service_name: 'AuthService-global', operation: 'VerifyToken', req_type: 'SYNC', count: 3 },
        { direction: 'EGRESS', service_name: 'LogService-global', operation: 'WriteLog', req_type: 'ONEWAY', count: 2 },
      ],
    };
    const onewayOnlySession: RecordingSession = {
      ...syncFilteredSession,
      id: 'sess-oneway-only',
      session_no: 'REC_ONEWAY_ONLY',
      filtered_noise_frames: 2,
      filtered_noise_summary: [
        { direction: 'EGRESS', service_name: 'LogService-global', operation: 'WriteLog', req_type: 'ONEWAY', count: 2 },
      ],
    };
    const noop = () => {};
    const asyncNoop = async () => {};

    const html = renderToString(
      <StaticRouter location="/">
        <RecordingSessionTable
          sessions={[syncFilteredSession, onewayOnlySession]}
          total={2}
          page={1}
          pageSize={25}
          onPageChange={noop}
          onPageSizeChange={noop}
          scopeFilter=""
          onScopeFilterChange={noop}
          search=""
          onSearchChange={noop}
          currentUserId={1}
          isAdmin={true}
          onPublish={asyncNoop}
          onDelete={asyncNoop}
        />
      </StaticRouter>
    );
    const clean = html.replace(/<!-- -->/g, '');
    expect(clean).toContain('🔇 已源头过滤 5 帧');
    expect(clean).toContain('data-testid="session-filtered-sync-egress-sess-sync-filtered"');
    expect(clean).toContain('AuthService-global');
    expect(clean).toContain('含 3 条已过滤同步 EGRESS');
    expect(clean).not.toContain('data-testid="session-filtered-sync-egress-sess-oneway-only"');
  });
});

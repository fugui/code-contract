import React, { useCallback, useEffect, useState } from 'react';
import { Drawer, Pagination, TableToolbar } from '@code/common';
import { ContractVersionSelect } from '../../../components/ContractVersionSelect';
import { useToast } from '../../../utils/toast';
import * as replayApi from '../../../api/replay';
import type { ReplayTask, ReplayItem, ReplayItemDetailDTO } from '../../../types';
import { HeaderAssertionCard } from './HeaderAssertionCard';
import { ProtoFieldDiffTable } from './ProtoFieldDiffTable';
import { MockHitMissTimeline } from './MockHitMissTimeline';
import { EventTraceTimeline } from './EventTraceTimeline';

export const ReplayAssertionAndWarningsSection: React.FC<{ item: ReplayItem }> = ({ item }) => {
  const hasAssertions = Boolean(item.assertion_results && item.assertion_results.length > 0);
  const hasWarnings = Boolean(item.mock_match_warnings && item.mock_match_warnings.length > 0);
  if (!hasAssertions && !hasWarnings && item.verification_mode !== 'ASSERTION_ONLY') {
    return null;
  }

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: '8px' }} data-testid="replay-assertion-warnings-section">
      {item.verification_mode && (
        <div style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
          <span className="code-text-xs code-color-muted">验证模式:</span>
          <span className="code-badge code-badge--neutral">{item.verification_mode}</span>
        </div>
      )}

      {hasWarnings && (
        <div
          className="code-alert-banner code-alert-banner--warning"
          style={{ flexDirection: 'column', alignItems: 'flex-start', gap: '4px', fontSize: '12px' }}
          data-testid="replay-mock-match-warnings"
        >
          <strong>Mock 匹配漂移告警:</strong>
          {item.mock_match_warnings!.map((w, idx) => (
            <div key={`${w.code}-${idx}`}>
              {`[${w.code}] ${w.service_name}::${w.operation} (${w.tier}) — ${w.message}`}
            </div>
          ))}
        </div>
      )}

      {hasAssertions && (
        <div className="code-anatomy-card" data-testid="replay-assertion-results-card">
          <div className="code-anatomy-card__header">
            <span className="code-anatomy-card__title">声明式断言预言机判定明细 (Rule #0 + 自定义规则)</span>
          </div>
          <div className="code-anatomy-card__body" style={{ display: 'flex', flexDirection: 'column', gap: '6px' }}>
            {item.assertion_results!.map((ar) => (
              <div
                key={ar.rule_index}
                className={`code-alert-banner ${ar.passed ? 'code-alert-banner--success' : 'code-alert-banner--danger'}`}
                style={{ justifyContent: 'space-between', alignItems: 'center', fontSize: '12px' }}
              >
                <div>
                  <strong>{`Rule #${ar.rule_index} · ${ar.target}${ar.path ? `.${ar.path}` : ''} ${ar.operator}`}</strong>
                  {ar.expected !== undefined && (
                    <span style={{ marginLeft: '8px' }}>{`期望: ${String(ar.expected)}`}</span>
                  )}
                  {ar.actual !== undefined && (
                    <span style={{ marginLeft: '8px' }}>{`实测: ${ar.actual}`}</span>
                  )}
                </div>
                <span>{ar.reason || (ar.passed ? '通过' : '未通过')}</span>
              </div>
            ))}
          </div>
        </div>
      )}
    </div>
  );
};

export interface ReplayReportDrawerProps {
  open: boolean;
  onClose: () => void;
  task: ReplayTask | null;
  onRefreshTask?: (result: ReplayTask) => void;
}

export const ReplayReportDrawer: React.FC<ReplayReportDrawerProps> = ({
  open,
  onClose,
  task,
  onRefreshTask,
}) => {
  const toast = useToast();
  const [items, setItems] = useState<ReplayItem[]>([]);
  const [itemsTotal, setItemsTotal] = useState<number>(0);
  const [itemsPage, setItemsPage] = useState<number>(1);
  const [itemsPageSize, setItemsPageSize] = useState<number>(15);
  const [itemStatusFilter, setItemStatusFilter] = useState<string>('ALL');
  const [itemSearch, setItemSearch] = useState<string>('');
  const [selectedItemId, setSelectedItemId] = useState<string>('');
  const [itemDetail, setItemDetail] = useState<ReplayItemDetailDTO | null>(null);
  const [loading, setLoading] = useState(false);

  // 离线重算 Diff
  const [rediffModalOpen, setRediffModalOpen] = useState(false);
  const [extraIgnorePaths, setExtraIgnorePaths] = useState('');
  const [rediffVersion, setRediffVersion] = useState<number>();
  const [rediffing, setRediffing] = useState(false);

  const taskId = task?.id;

  useEffect(() => {
    setItemsPage(1);
    setRediffVersion(undefined);
    setRediffModalOpen(false);
    setItemStatusFilter('ALL');
    setItemSearch('');
    setSelectedItemId('');
    setItemDetail(null);
  }, [taskId]);

  const loadReplayItems = useCallback(async () => {
    if (!open || !taskId) return;
    setLoading(true);
    try {
      const res = await replayApi.listReplayItems(taskId, {
        result_status: itemStatusFilter !== 'ALL' ? itemStatusFilter : undefined,
        search: itemSearch.trim() || undefined,
        page: itemsPage,
        page_size: itemsPageSize,
      });
      const fetched = res.items ?? [];
      setItems(fetched);
      setItemsTotal(res.total ?? fetched.length);
      setSelectedItemId((prev) => {
        if (prev && fetched.some((it) => it.id === prev)) return prev;
        return fetched[0]?.id ?? '';
      });
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '加载重放明细条目失败');
    } finally {
      setLoading(false);
    }
  }, [open, taskId, itemStatusFilter, itemSearch, itemsPage, itemsPageSize, toast]);

  useEffect(() => {
    void loadReplayItems();
  }, [loadReplayItems]);

  // 加载单条重放明细详情
  useEffect(() => {
    if (!taskId || !selectedItemId) return;
    void (async () => {
      try {
        const detail = await replayApi.getReplayItemDetail(taskId, selectedItemId);
        setItemDetail(detail);
      } catch (err) {
        toast.error(err instanceof Error ? err.message : '加载重放断言详情失败');
      }
    })();
  }, [taskId, selectedItemId, toast]);

  const handleRediff = async () => {
    if (!task) return;
    const paths = extraIgnorePaths
      .split(',')
      .map((s) => s.trim())
      .filter(Boolean);
    setRediffing(true);
    try {
      const result = await replayApi.rediffReplayTask(task.id, paths, rediffVersion);
      toast.success(`已生成重比任务 #${result.id}，原结论已保留`);
      setRediffModalOpen(false);
      onRefreshTask?.(result);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : '离线重算 Diff 失败');
    } finally {
      setRediffing(false);
    }
  };

  const selectedItem = items.find((i) => i.id === selectedItemId);

  return (
    <Drawer
      open={open}
      onClose={onClose}
      width="xl"
      title={task ? `重放回归断言报告 - [${task.task_no}]` : '重放报告'}
      subtitle={task ? `任务名称: ${task.name} | 综合裁决: ${task.result_status}` : undefined}
      extra={
        <button
          type="button"
          className="code-btn code-btn--secondary code-btn--sm"
          disabled={task?.lifecycle_state !== 'COMPLETED'}
          onClick={() => {
            setExtraIgnorePaths((task?.extra_ignore_paths ?? []).join(', '));
            setRediffModalOpen(true);
          }}
        >
          离线重算双层 Diff
        </button>
      }
    >
      {loading ? (
        <div className="code-tpl-loading-screen">正在加载重放断言数据...</div>
      ) : !task ? (
        <div className="code-empty-pane">未选择重放任务</div>
      ) : (
        <div className="code-replay-report-body">
          <div className="cc-inline-tools">
            {task.version_id ? '契约版本 #' + task.version_id : '历史任务未记录版本'}
            {task.decoder_fingerprint && <code title={task.decoder_fingerprint}>{task.decoder_fingerprint.slice(0, 12)}</code>}
            {task.rediff_of_task_id && <span>{'离线重比 · 源任务 #' + task.rediff_of_task_id}</span>}
          </div>
          {/* 任务指标汇总 */}
          <div className="code-replay-summary-bar">
            <div className="code-meta-item">
              <span className="code-meta-label">生命周期状态:</span>
              <span className="code-badge code-badge--info">{task.lifecycle_state}</span>
            </div>
            <div className="code-meta-item">
              <span className="code-meta-label">最终全序裁决:</span>
              <span className={`code-badge ${task.result_status === 'PASS' ? 'code-badge--success' : 'code-badge--danger'}`}>
                {task.result_status}
              </span>
            </div>
            <div className="code-meta-item">
              <span className="code-meta-label">总请求数:</span>
              <span className="code-meta-val code-font-mono">{task.total_requests}</span>
            </div>
            <div className="code-meta-item">
              <span className="code-meta-label">PASS 通过:</span>
              <span className="code-meta-val code-color-success code-font-mono">{task.passed_requests}</span>
            </div>
            <div className="code-meta-item">
              <span className="code-meta-label">FAILED 突变:</span>
              <span className="code-meta-val code-color-danger code-font-mono">{task.failed_requests ?? 0}</span>
            </div>
            <div className="code-meta-item">
              <span className="code-meta-label">MOCK_MISS 漏网:</span>
              <span className="code-meta-val code-color-danger code-font-mono">{task.mock_miss_requests ?? 0}</span>
            </div>
            <div className="code-meta-item">
              <span className="code-meta-label">TIMEOUT 超时:</span>
              <span className="code-meta-val code-color-warning code-font-mono">{task.timeout_requests ?? 0}</span>
            </div>
            <div className="code-meta-item">
              <span className="code-meta-label">ERROR 异常:</span>
              <span className="code-meta-val code-color-danger code-font-mono">{task.error_requests ?? 0}</span>
            </div>
            {task.csg_strategy && (
              <div className="code-meta-item">
                <span className="code-meta-label">CSG 仿真策略:</span>
                <span className="code-badge code-badge--info" data-testid="replay-report-csg-strategy">
                  {task.csg_strategy}
                </span>
              </div>
            )}
          </div>

          {(task.csg_sandbox_report ||
            task.resolved_csg_endpoint ||
            task.resolved_dial_addr ||
            task.resolve_source) && (
            <div
              data-testid="csg-sandbox-report-card"
              style={{
                marginTop: '12px',
                padding: '12px',
                borderRadius: '8px',
                border: '1px solid var(--color-border-subtle)',
                backgroundColor: 'var(--color-bg-secondary)',
                fontSize: '13px',
              }}
            >
              <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: '8px' }}>
                <strong style={{ color: 'var(--color-text-primary)' }}>
                  CSG 控制面仿真与运行时拨号解析快照 ({task.csg_sandbox_report?.strategy || task.csg_strategy || 'PASSTHROUGH'})
                </strong>
                {task.csg_sandbox_report && (
                  <span
                    className={`code-badge ${
                      task.csg_sandbox_report.cleanup_completed && task.csg_sandbox_report.real_csg_leak_count === 0
                        ? 'code-badge--success'
                        : 'code-badge--danger'
                    }`}
                  >
                    {task.csg_sandbox_report.cleanup_completed ? '自洁完成' : '自洁未完成'} · 泄漏 {task.csg_sandbox_report.real_csg_leak_count}
                  </span>
                )}
              </div>
              <div style={{ display: 'flex', flexWrap: 'wrap', gap: '16px', color: 'var(--color-text-secondary)' }}>
                {(task.resolved_csg_endpoint || task.csg_sandbox_report?.resolved_csg_endpoint || task.csg_sandbox_report?.csg_addr) && (
                  <span>
                    解析环境 (CSG):{' '}
                    <code className="code-font-mono" data-testid="replay-report-resolved-csg">
                      {task.resolved_csg_endpoint || task.csg_sandbox_report?.resolved_csg_endpoint || task.csg_sandbox_report?.csg_addr}
                    </code>
                  </span>
                )}
                {(task.resolve_source || task.csg_sandbox_report?.resolve_source) && (
                  <span>
                    解析来源:{' '}
                    <code className="code-font-mono" data-testid="replay-report-resolve-source">
                      {task.resolve_source || task.csg_sandbox_report?.resolve_source}
                    </code>
                  </span>
                )}
                {(task.resolved_dial_addr || task.csg_sandbox_report?.resolved_dial_addr) && (
                  <span>
                    实测拨号地址:{' '}
                    <code className="code-font-mono" data-testid="replay-report-resolved-dial">
                      {task.resolved_dial_addr || task.csg_sandbox_report?.resolved_dial_addr}
                    </code>
                  </span>
                )}
                {(task.resolved_transport || task.csg_sandbox_report?.resolved_transport) && (
                  <span>
                    传输制式:{' '}
                    <code className="code-font-mono">
                      {task.resolved_transport || task.csg_sandbox_report?.resolved_transport}
                    </code>
                  </span>
                )}
                {((task.resolved_pid ?? 0) > 0 || (task.csg_sandbox_report?.resolved_pid ?? 0) > 0) && (
                  <span>
                    目标 PID:{' '}
                    <code className="code-font-mono">
                      {task.resolved_pid || task.csg_sandbox_report?.resolved_pid}
                    </code>
                  </span>
                )}
                {task.csg_sandbox_report?.mock_csg_addr && (
                  <span>沙箱实例: <code className="code-font-mono">{task.csg_sandbox_report.mock_csg_addr}</code></span>
                )}
                {typeof task.csg_sandbox_report?.mesh_rewrites === 'number' && (
                  <span>Mesh-&gt;TCP 改写: {task.csg_sandbox_report.mesh_rewrites}</span>
                )}
                {task.csg_sandbox_report?.unpublished_stubs && task.csg_sandbox_report.unpublished_stubs.length > 0 && (
                  <span>已注销桩: {task.csg_sandbox_report.unpublished_stubs.join(', ')}</span>
                )}
                {task.csg_sandbox_report?.sandbox_subscribed_svcs && task.csg_sandbox_report.sandbox_subscribed_svcs.length > 0 && (
                  <span>沙箱订阅服务: {task.csg_sandbox_report.sandbox_subscribed_svcs.join(', ')}</span>
                )}
              </div>
              {(task.dial_target_adapted || task.csg_sandbox_report?.dial_target_adapted) && (
                <div
                  data-testid="replay-report-adapted-banner"
                  style={{ marginTop: '6px', color: 'var(--color-warning)', fontSize: '12px' }}
                >
                  已自动适配拨号目标：登记{' '}
                  <code className="code-font-mono">
                    {task.registered_dial_addr || task.csg_sandbox_report?.registered_dial_addr || '-'}
                  </code>{' '}
                  ➔ 实测{' '}
                  <code className="code-font-mono">
                    {task.resolved_dial_addr || task.csg_sandbox_report?.resolved_dial_addr || '-'}
                  </code>
                </div>
              )}
              {task.csg_sandbox_report?.error_message && (
                <div style={{ marginTop: '6px', color: 'var(--color-danger)' }}>
                  {task.csg_sandbox_report.error_code ? `[${task.csg_sandbox_report.error_code}] ` : ''}
                  {task.csg_sandbox_report.error_message}
                </div>
              )}
            </div>
          )}

          {/* 请求条目过滤栏与列表 */}
          <div className="code-mt-sm">
            <TableToolbar
              compact
              search={itemSearch}
              onSearchChange={(val) => {
                setItemSearch(val);
                setItemsPage(1);
              }}
              searchPlaceholder="搜索服务契约或调用方法..."
              searchTestId="replay-report-items-search"
              filters={[
                {
                  key: 'status',
                  ariaLabel: '按明细判定状态筛选',
                  value: itemStatusFilter,
                  onChange: (val) => {
                    setItemStatusFilter(val);
                    setItemsPage(1);
                  },
                  options: [
                    { value: 'ALL', label: '全部条目' },
                    { value: 'FAILED', label: 'FAILED (突变)' },
                    { value: 'MOCK_MISS', label: 'MOCK_MISS (漏网)' },
                    { value: 'TIMEOUT', label: 'TIMEOUT (超时)' },
                    { value: 'ERROR', label: 'ERROR (异常)' },
                    { value: 'PASS', label: 'PASS (通过)' },
                  ],
                  testId: 'replay-report-items-status-filter',
                },
              ]}
              totalCount={itemsTotal}
              filteredCount={itemsTotal}
              hasActiveFilter={Boolean(itemSearch.trim()) || itemStatusFilter !== 'ALL'}
              onReset={() => {
                setItemSearch('');
                setItemStatusFilter('ALL');
                setItemsPage(1);
              }}
            />

            <div className="code-replay-item-tabs">
              {(items ?? []).map((it) => (
                <button
                  key={it.id}
                  type="button"
                  className={`code-replay-tab-chip ${selectedItemId === it.id ? 'code-replay-tab-chip--active' : ''}`}
                  title={[
                    it.seq_no != null ? `任务内序号: #${it.seq_no}` : '',
                    it.record_id != null ? `源记录 ID: ${it.record_id}` : '',
                  ]
                    .filter(Boolean)
                    .join(' · ') || undefined}
                  onClick={() => setSelectedItemId(it.id)}
                >
                  <span className={`code-badge ${it.result_status === 'PASS' ? 'code-badge--success' : 'code-badge--danger'}`}>
                    {it.result_status}
                  </span>
                  {it.seq_no != null && (
                    <span className="code-text-xs code-color-muted code-ml-xs code-font-mono">
                      {`任务内 #${it.seq_no}`}
                    </span>
                  )}
                  <span className="code-font-mono code-ml-xs">
                    {it.service_name}.{it.operation}
                  </span>
                </button>
              ))}
              {items.length === 0 && (
                <div className="code-empty-pane code-p-xs">
                  {itemStatusFilter !== 'ALL' || itemSearch.trim()
                    ? '当前筛选条件下无匹配重放条目'
                    : '该任务暂无执行条目'}
                </div>
              )}
            </div>

            {itemsTotal > 0 && (
              <Pagination
                totalItems={itemsTotal}
                page={itemsPage}
                pageSize={itemsPageSize}
                pageSizeOptions={[15, 25, 50, 100]}
                onPageChange={setItemsPage}
                onPageSizeChange={(ps) => {
                  setItemsPageSize(ps);
                  setItemsPage(1);
                }}
              />
            )}
          </div>

          {/* 选定条目的双层 Diff 与 Mock 命中详情 */}
          {(itemDetail?.item || selectedItem) && (() => {
            const activeItem = itemDetail?.item ?? selectedItem!;
            const baselineJson = itemDetail?.baseline_rsp_anatomy?.payload?.decodedJson;
            const actualJson = itemDetail?.actual_rsp_anatomy?.payload?.decodedJson ?? activeItem.actual_payload;
            return (
              <div className="code-replay-item-detail code-mt-md">
                <HeaderAssertionCard item={activeItem} />
                <div className="code-mt-sm">
                  <ReplayAssertionAndWarningsSection item={activeItem} />
                </div>
                <div className="code-mt-sm">
                  <ProtoFieldDiffTable fieldDiffs={activeItem.field_diffs} />
                </div>
                {(baselineJson !== undefined || actualJson !== undefined) && (
                  <div className="code-anatomy-card code-mt-sm" data-testid="replay-payload-comparison-card">
                    <div className="code-anatomy-card__header">
                      <span className="code-anatomy-card__title">基线 vs 实际响应 Payload JSON 对照</span>
                    </div>
                    <div className="code-anatomy-card__body" style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: '12px' }}>
                      <div>
                        <div className="code-text-xs code-color-muted code-mb-xs">录制基线应答 (Baseline)</div>
                        <pre className="code-font-mono code-text-xs" style={{ margin: 0, padding: '8px', borderRadius: '4px', backgroundColor: 'var(--color-bg-secondary)', overflowX: 'auto' }}>
                          {baselineJson !== undefined ? JSON.stringify(baselineJson, null, 2) : '暂无解码数据'}
                        </pre>
                      </div>
                      <div>
                        <div className="code-text-xs code-color-muted code-mb-xs">本次重放实测应答 (Actual)</div>
                        <pre className="code-font-mono code-text-xs" style={{ margin: 0, padding: '8px', borderRadius: '4px', backgroundColor: 'var(--color-bg-secondary)', overflowX: 'auto' }}>
                          {actualJson !== undefined ? JSON.stringify(actualJson, null, 2) : '暂无解码数据'}
                        </pre>
                      </div>
                    </div>
                  </div>
                )}
                <div className="code-mt-sm">
                  <MockHitMissTimeline
                    mockEvents={task.mock_events}
                    itemMockTrace={activeItem.mock_trace}
                  />
                </div>
                <div className="code-mt-sm">
                  <EventTraceTimeline traces={activeItem.event_trace} />
                </div>
              </div>
            );
          })()}

          {/* 离线重算 Diff 浮层 */}
          {rediffModalOpen && (
            <div className="code-inline-modal code-mt-md">
              <div className="code-inline-modal__header">
                <strong>使用当前契约离线重比</strong>
                <button
                  type="button"
                  className="code-btn-text"
                  onClick={() => setRediffModalOpen(false)}
                >
                  ✕
                </button>
              </div>
              <div className="code-form">
                <ContractVersionSelect label="重比目标版本" placeholder="产品默认版本" value={rediffVersion} onChange={setRediffVersion} disabled={rediffing} />
                <p>生成独立报告，保留源任务结论和黄金期望。重比不会向 Agent 发送报文。</p>
                <div className="code-form-item">
                  <label className="code-form-label">
                    额外忽略字段路径 (支持点分与数组通配符，如 payload.server_time, items[*].token):
                  </label>
                  <input
                    type="text"
                    className="code-input"
                    value={extraIgnorePaths}
                    onChange={(e) => setExtraIgnorePaths(e.target.value)}
                  />
                </div>
                <div className="code-inline-modal__actions">
                  <button
                    type="button"
                    className="code-btn code-btn--secondary code-btn--xs"
                    onClick={() => setRediffModalOpen(false)}
                  >
                    取消
                  </button>
                  <button
                    type="button"
                    className="code-btn code-btn--primary code-btn--xs"
                    disabled={rediffing}
                    onClick={() => void handleRediff()}
                  >
                    {rediffing ? '计算中...' : '生成重比报告'}
                  </button>
                </div>
              </div>
            </div>
          )}
        </div>
      )}
    </Drawer>
  );
};

export default ReplayReportDrawer;

import type { CallChainEventNodeDTO } from '../../types';

export interface EventWindowBadgeInfo {
  text: string;
  isWarning: boolean;
  title: string;
}

/**
 * 格式化时间为带毫秒的 HH:mm:ss.SSS
 */
export function formatTimeWithMs(iso?: string): string {
  if (!iso) return '-';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return '-';
  const hh = String(d.getHours()).padStart(2, '0');
  const mm = String(d.getMinutes()).padStart(2, '0');
  const ss = String(d.getSeconds()).padStart(2, '0');
  const ms = String(d.getMilliseconds()).padStart(3, '0');
  return `${hh}:${mm}:${ss}.${ms}`;
}

/**
 * 格式化绝对时长（微秒输入）
 */
export function formatAbsDurationUs(us: number): string {
  const abs = Math.abs(us);
  if (abs < 1000) return `${Math.round(abs)}µs`;
  if (abs < 1_000_000) return `${(abs / 1000).toFixed(1)}ms`;
  if (abs < 60_000_000) return `${(abs / 1_000_000).toFixed(2)}s`;
  return `${(abs / 60_000_000).toFixed(1)}m`;
}

/**
 * 格式化相对根调用起点的有符号偏移量（微秒输入）
 */
export function formatRelativeOffsetUs(offsetUs?: number): string {
  if (offsetUs === undefined || offsetUs === null || !Number.isFinite(offsetUs)) {
    return '-';
  }
  const sign = offsetUs < 0 ? '-' : '+';
  return `${sign}${formatAbsDurationUs(offsetUs)}`;
}

/**
 * 获取事件相对根调用起点的有符号微秒偏移（优先后端下发，缺失时基于纳秒时间戳兜底）
 */
export function resolveEventRelativeOffsetUs(
  ev: CallChainEventNodeDTO,
  rootReqCapturedAtNs?: string
): number | undefined {
  if (typeof ev.relative_offset_us === 'number' && Number.isFinite(ev.relative_offset_us)) {
    return ev.relative_offset_us;
  }
  if (!ev.occurred_at_ns || !rootReqCapturedAtNs) {
    return undefined;
  }
  const rootNs = Number(rootReqCapturedAtNs);
  if (!Number.isFinite(rootNs) || rootNs <= 0) {
    return undefined;
  }
  return Math.round((ev.occurred_at_ns - rootNs) / 1000);
}

/**
 * 生成事件时间窗状态角标（供调用树表格与时序泳道复用）
 */
export function formatEventWindowBadge(ev?: CallChainEventNodeDTO): EventWindowBadgeInfo | null {
  if (!ev) return null;
  const hasWarning = Boolean(ev.window_warning);
  if (ev.window_status === 'BEFORE_ROOT') {
    const delta =
      typeof ev.window_delta_us === 'number' && Number.isFinite(ev.window_delta_us)
        ? ` -${formatAbsDurationUs(ev.window_delta_us)}`
        : '';
    return {
      text: `⏱ 早于根调用${delta}`,
      isWarning: hasWarning,
      title: ev.window_warning || `事件发生时刻早于根调用起点${delta}`,
    };
  }
  if (ev.window_status === 'AFTER_CHAIN') {
    const delta =
      typeof ev.window_delta_us === 'number' && Number.isFinite(ev.window_delta_us)
        ? ` +${formatAbsDurationUs(ev.window_delta_us)}`
        : '';
    return {
      text: `⏱ 链路窗外${delta}`,
      isWarning: hasWarning,
      title: ev.window_warning || `事件发生时刻晚于链路结束${delta}`,
    };
  }
  if (hasWarning) {
    return {
      text: '⚠ 关联键跨窗提示',
      isWarning: true,
      title: ev.window_warning || '',
    };
  }
  return null;
}

import { AUTH_TOKEN_KEY } from '@code/common';
import { currentPool } from '../context/poolStore';
import { MODULE_BASE_PATH } from '../constants';
import { getActiveProductId, parseValidProductId } from '../context/productStore';

export interface SSEMessageEvent<T = unknown> {
  event: string;
  data: T;
}

export type SSEEventListener<T = unknown> = (event: SSEMessageEvent<T>) => void;

export interface SSESubscribeOptions {
  productOnly?: boolean;
  sessionId?: string;
  taskId?: string;
  productId?: number | string | null;
  onMessage?: SSEEventListener;
  onError?: (err: Error) => void;
  onOpen?: () => void;
  reconnect?: boolean;
  reconnectBaseDelayMs?: number;
}

interface ListenerEntry {
  options: SSESubscribeOptions;
  active: boolean;
}

interface SharedSSEStream {
  key: string;
  fullUrl: string;
  pool: ReturnType<typeof currentPool>;
  detachPool?: () => void;
  token: string;
  listeners: Set<ListenerEntry>;
  controller: AbortController | null;
  reconnectTimer: ReturnType<typeof setTimeout> | null;
  attempt: number;
  isOpen: boolean;
  closed: boolean;
}

const DEFAULT_RECONNECT_BASE_DELAY_MS = 1000;
const MAX_RECONNECT_DELAY_MS = 30_000;
const NON_RETRYABLE_STATUSES = new Set([400, 401, 403, 404]);

const sharedStreams = new Map<string, SharedSSEStream>();

function getStoredToken(): string {
  if (typeof localStorage === 'undefined') {
    return '';
  }
  try {
    return localStorage.getItem(AUTH_TOKEN_KEY) ?? '';
  } catch {
    return '';
  }
}

export function buildSSEUrl(options: SSESubscribeOptions = {}): string {
  const isEmbedded = typeof window !== 'undefined' && Boolean(window.__POWERED_BY_PORTAL__);
  const baseUrl = isEmbedded ? `${MODULE_BASE_PATH}/api/events` : '/api/events';

  const params = new URLSearchParams();
  if (options.sessionId) params.set('session_id', options.sessionId);
  if (options.taskId) params.set('task_id', options.taskId);
  const resolvedProductId =
    options.productId !== undefined
      ? parseValidProductId(options.productId)
      : getActiveProductId();
  if (resolvedProductId !== null) {
    params.set('product_id', String(resolvedProductId));
    const pool = currentPool(resolvedProductId);
    if (!options.productOnly && !options.taskId && !options.sessionId && pool) params.set('version_id', String(pool.versionId));
  }

  const queryStr = params.toString();
  return queryStr ? `${baseUrl}?${queryStr}` : baseUrl;
}

function cleanupStream(stream: SharedSSEStream): void {
  if (stream.closed) return;
  stream.closed = true;
  stream.detachPool?.();
  stream.isOpen = false;
  if (stream.reconnectTimer !== null) {
    clearTimeout(stream.reconnectTimer);
    stream.reconnectTimer = null;
  }
  if (stream.controller) {
    stream.controller.abort();
    stream.controller = null;
  }
  if (sharedStreams.get(stream.key) === stream) {
    sharedStreams.delete(stream.key);
  }
}

function shouldReconnect(stream: SharedSSEStream): boolean {
  for (const entry of stream.listeners) {
    if (entry.active && entry.options.reconnect !== false) {
      return true;
    }
  }
  return false;
}

function getReconnectBaseDelayMs(stream: SharedSSEStream): number {
  let minDelay: number | null = null;
  for (const entry of stream.listeners) {
    if (!entry.active || entry.options.reconnect === false) continue;
    const candidate = entry.options.reconnectBaseDelayMs;
    if (typeof candidate === 'number' && candidate >= 0) {
      minDelay = minDelay === null ? candidate : Math.min(minDelay, candidate);
    }
  }
  return minDelay ?? DEFAULT_RECONNECT_BASE_DELAY_MS;
}

function notifyOpen(stream: SharedSSEStream): void {
  for (const entry of [...stream.listeners]) {
    if (!entry.active) continue;
    try {
      entry.options.onOpen?.();
    } catch {
      // isolate listener errors
    }
  }
}

function notifyError(stream: SharedSSEStream, err: Error): void {
  for (const entry of [...stream.listeners]) {
    if (!entry.active) continue;
    try {
      entry.options.onError?.(err);
    } catch {
      // isolate listener errors
    }
  }
}

function dispatchSSEBlock(stream: SharedSSEStream, block: string): void {
  if (!block.trim()) return;
  let eventType = 'message';
  const dataLines: string[] = [];

  const lines = block.split(/\r?\n/);
  for (const line of lines) {
    if (!line || line.startsWith(':')) {
      continue;
    }
    if (line.startsWith('event:')) {
      eventType = line.slice(6).trim();
    } else if (line.startsWith('data:')) {
      dataLines.push(line.slice(5).trim());
    }
  }

  if (dataLines.length === 0) return;
  const dataStr = dataLines.join('\n');
  let parsed: unknown = dataStr;
  try {
    parsed = JSON.parse(dataStr);
  } catch {
    // fallback raw string
  }

  if (stream.closed || stream.pool?.signal.aborted) return;
  if (stream.pool && /^(?:git_sync|proto_sync_job|proto_pool_reconcile|proto_publish|proto_pipeline|mr_gate)\./.test(eventType)) {
    const scope = parsed as { product_id?: number; version_id?: number } | null;
    if (scope?.product_id !== stream.pool.productId || scope?.version_id !== stream.pool.versionId) return;
  }

  const evt: SSEMessageEvent = { event: eventType, data: parsed };
  for (const entry of [...stream.listeners]) {
    if (!entry.active) continue;
    try {
      entry.options.onMessage?.(evt);
    } catch {
      // isolate listener errors
    }
  }
}

function scheduleReconnect(stream: SharedSSEStream): void {
  if (stream.closed || stream.listeners.size === 0 || !shouldReconnect(stream)) {
    cleanupStream(stream);
    return;
  }
  if (stream.reconnectTimer !== null) {
    return;
  }

  const baseDelay = getReconnectBaseDelayMs(stream);
  const delay = Math.min(MAX_RECONNECT_DELAY_MS, baseDelay * Math.pow(2, stream.attempt));
  stream.attempt += 1;

  stream.reconnectTimer = setTimeout(() => {
    stream.reconnectTimer = null;
    if (stream.closed || stream.listeners.size === 0) {
      cleanupStream(stream);
      return;
    }
    void startStreamLoop(stream);
  }, delay);
}

async function startStreamLoop(stream: SharedSSEStream): Promise<void> {
  if (stream.closed || stream.listeners.size === 0) {
    cleanupStream(stream);
    return;
  }

  const controller = new AbortController();
  stream.controller = controller;
  let nonRetryable = false;

  try {
    const response = await fetch(stream.fullUrl, {
      method: 'GET',
      headers: {
        Accept: 'text/event-stream',
        ...(stream.token ? { Authorization: `Bearer ${stream.token}` } : {}),
      },
      signal: controller.signal,
    });

    if (!response.ok) {
      if (NON_RETRYABLE_STATUSES.has(response.status)) {
        nonRetryable = true;
      }
      throw new Error(`SSE 连接失败: HTTP ${response.status}`);
    }

    if (stream.closed || controller.signal.aborted) {
      return;
    }

    stream.attempt = 0;
    stream.isOpen = true;
    notifyOpen(stream);

    const reader = response.body?.getReader();
    if (!reader) {
      throw new Error('无法读取响应流');
    }

    const decoder = new TextDecoder('utf-8');
    let buffer = '';

    while (!stream.closed && !controller.signal.aborted) {
      const { value, done } = await reader.read();
      if (done) {
        if (buffer.trim()) {
          dispatchSSEBlock(stream, buffer);
          buffer = '';
        }
        break;
      }
      buffer += decoder.decode(value, { stream: true });

      const parts = buffer.split(/\r?\n\r?\n/);
      buffer = parts.pop() ?? '';

      for (const part of parts) {
        dispatchSSEBlock(stream, part);
      }
    }
  } catch (err: unknown) {
    stream.isOpen = false;
    if (!stream.closed && !controller.signal.aborted) {
      notifyError(stream, err instanceof Error ? err : new Error(String(err)));
    }
  } finally {
    stream.isOpen = false;
    if (stream.controller === controller) {
      stream.controller = null;
    }
  }

  if (nonRetryable || stream.closed || controller.signal.aborted) {
    cleanupStream(stream);
    return;
  }

  scheduleReconnect(stream);
}

/**
 * 基于 fetch + ReadableStream 的 /api/events SSE 客户端
 * 支持同 URL + Token 连接多路复用与指数退避自动重连；
 * 严格使用 Authorization: Bearer Header 传递凭证，严禁在 URL Query 中传递 Token。
 */
export function subscribeServerEvents(options: SSESubscribeOptions): () => void {
  const token = getStoredToken();
  const fullUrl = buildSSEUrl(options);
  const resolvedProductId =
    options.productId !== undefined
      ? parseValidProductId(options.productId)
      : getActiveProductId();
  const key = `${resolvedProductId ?? 0}\0${fullUrl}\0${token}`;

  let stream = sharedStreams.get(key);
  const entry: ListenerEntry = {
    options,
    active: true,
  };

  if (!stream || stream.closed) {
    stream = {
      key,
      fullUrl,
      pool: options.productOnly || options.sessionId || options.taskId ? null : currentPool(resolvedProductId),
      token,
      listeners: new Set([entry]),
      controller: null,
      reconnectTimer: null,
      attempt: 0,
      isOpen: false,
      closed: false,
    };
    if (stream.pool) {
      const current = stream;
      const { signal } = stream.pool;
      const release = () => cleanupStream(current);
      signal.addEventListener('abort', release, { once: true });
      stream.detachPool = () => signal.removeEventListener('abort', release);
    }
    sharedStreams.set(key, stream);
    void startStreamLoop(stream);
  } else {
    stream.listeners.add(entry);
    if (stream.isOpen) {
      const currentStream = stream;
      queueMicrotask(() => {
        if (entry.active && currentStream.isOpen && !currentStream.closed) {
          try {
            entry.options.onOpen?.();
          } catch {
            // isolate listener errors
          }
        }
      });
    }
  }

  return () => {
    if (!entry.active) return;
    entry.active = false;
    if (!stream) return;
    stream.listeners.delete(entry);
    if (stream.listeners.size === 0) {
      cleanupStream(stream);
    }
  };
}

/**
 * 切换产品域时主动关闭旧产品的共享 SSE 连接，防止旧产品事件串台。
 */
export function resetProductSSEStreams(): void {
  for (const stream of [...sharedStreams.values()]) {
    stream.listeners.clear();
    cleanupStream(stream);
  }
  sharedStreams.clear();
}

/**
 * 测试辅助：中止并清理所有共享 SSE 连接池状态。
 */
export function __resetSSEPoolForTests(): void {
  resetProductSSEStreams();
}

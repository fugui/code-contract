import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  __resetSSEPoolForTests,
  subscribeServerEvents,
  type SSEMessageEvent,
} from '../sse';

interface ControlledSSEBody {
  stream: ReadableStream<Uint8Array>;
  pushText: (text: string) => void;
  close: () => void;
}

function createControlledSSEBody(): ControlledSSEBody {
  const encoder = new TextEncoder();
  let controllerRef: ReadableStreamDefaultController<Uint8Array> | null = null;
  const stream = new ReadableStream<Uint8Array>({
    start(controller) {
      controllerRef = controller;
    },
  });
  return {
    stream,
    pushText(text: string) {
      controllerRef?.enqueue(encoder.encode(text));
    },
    close() {
      try {
        controllerRef?.close();
      } catch {
        // already closed
      }
    },
  };
}

describe('subscribeServerEvents (SSE 连接复用与自动重连)', () => {
  const originalFetch = globalThis.fetch;

  beforeEach(() => {
    __resetSSEPoolForTests();
  });

  afterEach(() => {
    __resetSSEPoolForTests();
    globalThis.fetch = originalFetch;
    vi.restoreAllMocks();
  });

  it('同参数多处订阅复用同一条 SSE 连接，全部退订后才中止底层请求', async () => {
    const body = createControlledSSEBody();
    const signals: AbortSignal[] = [];

    const fetchMock = vi.fn(async (_input: RequestInfo | URL, init?: RequestInit) => {
      if (init?.signal) {
        signals.push(init.signal);
      }
      return new Response(body.stream, {
        status: 200,
        headers: { 'Content-Type': 'text/event-stream' },
      });
    });
    globalThis.fetch = fetchMock as unknown as typeof fetch;

    const eventsA: SSEMessageEvent[] = [];
    const eventsB: SSEMessageEvent[] = [];
    const onOpenA = vi.fn();
    const onOpenB = vi.fn();

    const unsubA = subscribeServerEvents({
      onOpen: onOpenA,
      onMessage: (evt) => eventsA.push(evt),
      reconnect: false,
    });
    const unsubB = subscribeServerEvents({
      onOpen: onOpenB,
      onMessage: (evt) => eventsB.push(evt),
      reconnect: false,
    });

    await vi.waitFor(() => {
      expect(fetchMock).toHaveBeenCalledTimes(1);
      expect(onOpenA).toHaveBeenCalledTimes(1);
      expect(onOpenB).toHaveBeenCalledTimes(1);
    });

    body.pushText(': keep-alive\n\nevent: notification.created\ndata: {"id":1}\n\n');

    await vi.waitFor(() => {
      expect(eventsA).toEqual([{ event: 'notification.created', data: { id: 1 } }]);
      expect(eventsB).toEqual([{ event: 'notification.created', data: { id: 1 } }]);
    });

    // 退订第一个订阅方，连接保持存活
    unsubA();
    expect(signals[0]?.aborted).toBe(false);

    body.pushText('event: mr_gate.updated\ndata: {"id":2}\n\n');
    await vi.waitFor(() => {
      expect(eventsB).toHaveLength(2);
    });
    expect(eventsA).toHaveLength(1);

    // 最后一个订阅方退订后才中止底层 fetch
    unsubB();
    expect(signals[0]?.aborted).toBe(true);
  });

  it('不同订阅参数 (如 sessionId) 各自隔离建立独立 SSE 连接', async () => {
    const bodyDefault = createControlledSSEBody();
    const bodySession = createControlledSSEBody();
    const urls: string[] = [];

    const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input);
      urls.push(url);
      const stream = url.includes('session_id=42') ? bodySession.stream : bodyDefault.stream;
      return new Response(stream, {
        status: 200,
        headers: { 'Content-Type': 'text/event-stream' },
      });
    });
    globalThis.fetch = fetchMock as unknown as typeof fetch;

    const defaultEvents: SSEMessageEvent[] = [];
    const sessionEvents: SSEMessageEvent[] = [];

    const unsub1 = subscribeServerEvents({
      onMessage: (evt) => defaultEvents.push(evt),
      reconnect: false,
    });
    const unsub2 = subscribeServerEvents({
      sessionId: '42',
      onMessage: (evt) => sessionEvents.push(evt),
      reconnect: false,
    });

    await vi.waitFor(() => {
      expect(fetchMock).toHaveBeenCalledTimes(2);
    });
    expect(urls).toEqual(['/api/events', '/api/events?session_id=42']);

    bodyDefault.pushText('event: notification.created\ndata: {"id":10}\n\n');
    bodySession.pushText('event: rpc_record.preview\ndata: {"session_id":42}\n\n');

    await vi.waitFor(() => {
      expect(defaultEvents).toEqual([{ event: 'notification.created', data: { id: 10 } }]);
      expect(sessionEvents).toEqual([{ event: 'rpc_record.preview', data: { session_id: 42 } }]);
    });

    unsub1();
    unsub2();
  });

  it('连接在服务端超时断流 (EOF) 后自动指数退避重连并继续接收事件，退订后取消重连', async () => {
    const body1 = createControlledSSEBody();
    const body2 = createControlledSSEBody();
    let callCount = 0;

    const fetchMock = vi.fn(async () => {
      callCount += 1;
      const stream = callCount === 1 ? body1.stream : body2.stream;
      return new Response(stream, {
        status: 200,
        headers: { 'Content-Type': 'text/event-stream' },
      });
    });
    globalThis.fetch = fetchMock as unknown as typeof fetch;

    const received: SSEMessageEvent[] = [];
    const onError = vi.fn();

    const unsub = subscribeServerEvents({
      reconnect: true,
      reconnectBaseDelayMs: 15,
      onMessage: (evt) => received.push(evt),
      onError,
    });

    await vi.waitFor(() => {
      expect(fetchMock).toHaveBeenCalledTimes(1);
    });

    body1.pushText('event: step.one\ndata: {"seq":1}\n\n');
    await vi.waitFor(() => {
      expect(received).toHaveLength(1);
    });

    // 模拟服务端 WriteTimeout 断流 EOF
    body1.close();

    // 应自动重连并接收第 2 条连接上的事件
    await vi.waitFor(() => {
      expect(fetchMock).toHaveBeenCalledTimes(2);
    });

    body2.pushText('event: step.two\ndata: {"seq":2}\n\n');
    await vi.waitFor(() => {
      expect(received).toEqual([
        { event: 'step.one', data: { seq: 1 } },
        { event: 'step.two', data: { seq: 2 } },
      ]);
    });
    expect(onError).not.toHaveBeenCalled();

    // 第 2 条流结束后立即退订，不应再发起第 3 次重连
    body2.close();
    unsub();
    await new Promise((resolve) => setTimeout(resolve, 40));
    expect(fetchMock).toHaveBeenCalledTimes(2);
  });

  it('遇到 401/403 等不可重试状态码时回调 onError 且不再自动重连', async () => {
    const fetchMock = vi.fn(async () => {
      return new Response(JSON.stringify({ error: 'unauthorized' }), { status: 401 });
    });
    globalThis.fetch = fetchMock as unknown as typeof fetch;

    const onError = vi.fn();
    const unsub = subscribeServerEvents({
      reconnect: true,
      reconnectBaseDelayMs: 10,
      onError,
    });

    await vi.waitFor(() => {
      expect(onError).toHaveBeenCalledTimes(1);
    });
    expect(onError.mock.calls[0]?.[0]).toBeInstanceOf(Error);
    expect(onError.mock.calls[0]?.[0].message).toContain('401');

    await new Promise((resolve) => setTimeout(resolve, 40));
    expect(fetchMock).toHaveBeenCalledTimes(1);
    unsub();
  });
});

import { afterEach, describe, expect, it, vi } from 'vitest';
import { buildDocTreeClientCacheKey, buildServiceDetailClientCacheKey } from '../pages/ProtoSchemaWorkbenchPage/docClientCache';
import { productParams } from '../context/versionScope';
import { resolveModuleTo, standaloneLink } from '../hooks/useModulePath';
import { setActiveProductId } from '../context/productStore';
import { activatePool } from '../context/poolStore';
import { apiRequest, apiRequestWithErrorPayload } from '../api/client';
import { reNormalizeGitRepo, applyAndRenormalizeGovernance, normalizationMessage } from '../api/schema';
import { buildSSEUrl, subscribeServerEvents, __resetSSEPoolForTests } from '../api/sse';

afterEach(() => {
  activatePool(null);
  __resetSSEPoolForTests();
  setActiveProductId(null);
  vi.unstubAllGlobals();
});

function setup() {
  vi.stubGlobal('localStorage', { getItem: () => null, setItem: vi.fn(), removeItem: vi.fn() });
  setActiveProductId(4);
  activatePool({ productId: 4, versionId: 12 });
}

describe('多版本契约页面', () => {
  it('侧栏跟随刚切换到的路由，产品切换不沿用旧资源', () => {
    setup();
    const search = '?product_id=4&version_id=13&repo_id=42&plan_id=x1&stage=collect';
    expect(productParams(new URLSearchParams(search), 8).toString()).toBe('product_id=8&stage=collect');
    expect(standaloneLink('/proto-docs', search)).toBe('/proto-docs?product_id=4&version_id=13');
    expect(standaloneLink('/proto-docs', '?product_id=8')).toBe('/proto-docs');
  });

  it('契约页内跳转保留范围，树和详情缓存按版本区分', () => {
    setup();
    const key = () => buildDocTreeClientCacheKey({ includeDeprecated: false });
    const tree = key();
    const detail = buildServiceDetailClientCacheKey('Echo');
    activatePool({ productId: 4, versionId: 13 });
    expect(key()).not.toEqual(tree);
    expect(buildServiceDetailClientCacheKey('Echo')).not.toEqual(detail);
    expect(resolveModuleTo('/proto-docs?stage=source#L7', true)).toBe('/contract/proto-docs?stage=source&product_id=4&version_id=13#L7');
    expect(resolveModuleTo('/proto-remediation', false)).toBe('/proto-remediation?product_id=4&version_id=13');
    expect(resolveModuleTo('/proto-docs?product_id=8', true)).toBe('/contract/proto-docs?product_id=8');
    expect(resolveModuleTo('/agents', true)).toBe('/contract/agents');
  });

  it('读请求、写任务和结构化错误接口使用同一个范围，切换会取消旧查询', async () => {
    setup();
    let finish!: (r: Response) => void;
    const mock = vi.fn<typeof fetch>()
      .mockImplementationOnce(() => new Promise((resolve) => { finish = resolve; }))
      .mockImplementation(async () => Response.json({}));
    vi.stubGlobal('fetch', mock);
    const reading = apiRequest('/proto-docs/tree?q=echo');
    const [url, opts] = mock.mock.calls[0];
    expect(url).toBe('/api/proto-docs/tree?q=echo&version_id=12');
    await apiRequest('/proto-pipeline/run', { method: 'POST', body: JSON.stringify({ sync: true }) });
    expect(JSON.parse(String(mock.mock.calls[1][1]?.body))).toEqual({ sync: true, version_id: 12 });
    await apiRequestWithErrorPayload('/remediation/plans');
    expect(mock.mock.calls[2][0]).toBe('/api/remediation/plans?version_id=12');
    await apiRequest('/agents');
    expect(mock.mock.calls[3][0]).toBe('/api/agents');
    activatePool({ productId: 4, versionId: 13 });
    expect(opts?.signal?.aborted).toBe(true);
    finish(Response.json({ old: true }));
    await expect(reading).rejects.toMatchObject({ name: 'AbortError' });
    await apiRequest('/proto-schemas');
    expect(mock.mock.calls[4][0]).toBe('/api/proto-schemas?version_id=13');
  });

  it('免网络重清洗提示异步任务号，不能将尚未完成的候选当作生效结果', async () => {
    setup();
    const mock = vi.fn<typeof fetch>(async () => Response.json({ id: 101, version_id: 12, status: 'RUNNING' }));
    vi.stubGlobal('fetch', mock);
    for (const result of [await reNormalizeGitRepo(3), await applyAndRenormalizeGovernance()]) {
      expect(normalizationMessage(result)).toMatch(/任务 #101.*整池发布/);
    }
    for (const [, options] of mock.mock.calls) {
      expect(JSON.parse(String(options?.body))).toMatchObject({ version_id: 12, cache_policy: 'CACHE_ONLY' });
    }
  });

  it('区分同产品的两个事件流，拒绝迟到、跨池或未标注版本的流水线事件', async () => {
    setup();
    const receive = vi.fn();
    const data = [{product_id:4,version_id:13},{product_id:5,version_id:12},{product_id:4},{product_id:4,version_id:12}];
    const chunks = data.map((d) => 'event: proto_pipeline.progress\ndata: '+JSON.stringify(d)+'\n\n');
    const stream = new ReadableStream({ start(controller) { controller.enqueue(new TextEncoder().encode(chunks.join(''))); } });
    const mock = vi.fn<typeof fetch>(async () => new Response(stream));
    vi.stubGlobal('fetch', mock);
    const close = subscribeServerEvents({ onMessage: receive, reconnect: false });
    expect(buildSSEUrl()).toBe('/api/events?product_id=4&version_id=12');
    await vi.waitFor(() => expect(receive).toHaveBeenCalledTimes(1));
    expect(receive.mock.calls[0][0].data).toEqual(data[3]);
    activatePool({ productId: 4, versionId: 13 });
    expect(mock.mock.calls[0][1]?.signal?.aborted).toBe(true);
    expect(buildSSEUrl()).toBe('/api/events?product_id=4&version_id=13');
    close();
  });
});

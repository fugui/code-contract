import { recentLink, mergeRecent, parseRecent, workspaceKey } from '../hooks/useRecent';
import { describe, expect, it } from 'vitest';
import { renderToStaticMarkup } from 'react-dom/server';
import { StaticRouter } from 'react-router-dom/server';
import { ConfirmProvider } from '@code/common';
import { EmbeddedRoutes } from '../App';
import { contractMenuConfig } from '../menu';

function visit(path: string) {
  return renderToStaticMarkup(<StaticRouter location={path}><ConfirmProvider><EmbeddedRoutes /></ConfirmProvider></StaticRouter>);
}
describe('工作台导航', () => {
  it('默认进入任务页，普通成员可以查接口、看录制和门禁', () => {
    const html = visit('/dashboard');
    expect(html).toContain('常用任务');
    expect(html).toContain('查接口');
    expect(html).toContain('aria-label="搜索契约中心"');
    expect(html).toContain('/record');
    expect(html).toContain('/ci-gates');
    expect(html).not.toContain('契约变更通知与 MR 门禁雷达');
    expect(contractMenuConfig.groups[1].items[0].label).toBe('契约中心');
  });
  it('旧架构收件箱链接保留产品、进程、筛选与锚点', () => {
    expect(visit('/architecture?tree=inbox&arch_process_id=7&product_id=2&search=A#item').replace(/&amp;/g, '&'))
      .toContain('/contract/proto-catalog?arch_process_id=7&product_id=2&search=A&catalog_view=inbox#item');
  });
  it('可直接进入认领处理页', () => {
    const html = visit('/proto-catalog?catalog_view=inbox&kind=UNCLAIMED&search=OrderService');
    expect(html).toContain('待办与认领');
    expect(html).toContain('批量认领');
    expect(html).toContain('OrderService');
  });
  it('直录后定位指定批次，保留清除入口', () => {
    const html = visit('/record?session_id=123');
    expect(html).toContain('录制批次 #123');
    expect(html).toContain('全部批次');
  });
});

describe('最近查看', () => {
  it('同名接口保留原产品版本，拒绝非法版本链接', () => {
    const doc = {type: 'doc' as const, id: 'demo.Order', version: '7'};
    expect(recentLink(doc)).toBe('/proto-docs?service_name=demo.Order&version_id=7');
    expect(mergeRecent([doc], { ...doc, version: '9' })).toHaveLength(2);
    expect(parseRecent('[{"type":"doc","id":"demo.Order","version":"2&foo=x"}]')).toEqual([]);
  });

  it('按用户和产品区分，只还原已知路由，忽略非法数据', () => {
    expect(workspaceKey(1, 1)).not.toBe(workspaceKey(2, 1));
    expect(workspaceKey(1, 1)).not.toBe(workspaceKey(1, 2));
    expect(workspaceKey(1, null)).toBe('');
    expect(parseRecent('invalid')).toEqual([]);
    expect(parseRecent('[{"type":"doc","id":"demo.Order","schema":[1]},{"type":"record","id":"2","schema":"3"}]')).toEqual([]);
    expect(parseRecent('[null,{"type":"javascript","id":"1"},{"type":"suite","id":"-2"}]')).toEqual([]);
    expect(recentLink({type:'doc', id:'demo.Order', schema:'8'})).toBe('/proto-docs?service_name=demo.Order&schema_id=8');
  });
  it('去重并限制历史长度', () => {
    const items = ['1','2','3','4','5','6','4'].reduce((list, id) =>
      mergeRecent(list, {type:'chain', id}), parseRecent('[]'));
    expect(items.map(i => i.id)).toEqual(['4','6','5','3','2']);
  });
});

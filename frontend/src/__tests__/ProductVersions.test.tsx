import { describe, expect, it } from 'vitest';
import { renderToStaticMarkup } from 'react-dom/server';
import { VersionForm } from '../components/VersionSwitcher';
import { productParams, versionParams, chooseVersion, type ProductVersion } from '../context/versionScope';

const base: ProductVersion = {
  id: 10, product_id: 1, version_code: 'DEFAULT', name: '主干',
  target_branch: 'main', fallback_branches: [], is_default: true, status: 'ACTIVE',
  config_revision: 1, active_fingerprint: 'live', published_at: '2026-12-15T00:00:00Z',
};
const dev: ProductVersion = { ...base, id: 11, name: '开发', version_code: 'DEV', is_default: false };

describe('契约版本选择', () => {
  it('同产品深链定位，跨产品清理版本和子系统，保留页面阶段', () => {
    const url = new URLSearchParams('product_id=1&version_id=11&subsystem_id=5&stage=collect&page=3');
    expect(chooseVersion([base, dev], 1, url)?.id).toBe(11);
    expect(chooseVersion([base, dev], 2, url)).toBeUndefined();
    const next = productParams(url, 2);
    expect(next.toString()).toBe('product_id=2&stage=collect');
    expect(url.get('version_id')).toBe('11');
    expect(chooseVersion([{ ...base, id: 22, product_id: 2 }], 2, next)?.id).toBe(22);
    expect(versionParams(url, base).toString()).toBe('product_id=1&version_id=10&subsystem_id=5&stage=collect');
  });
  it('无效版本不能悄悄读默认池，归档版本允许查看', () => {
    expect(chooseVersion([base], 1, new URLSearchParams('version_id=999'))).toBeUndefined();
    expect(chooseVersion([base], 1, new URLSearchParams('version_id=0'))).toBeUndefined();
    expect(chooseVersion([base, { ...dev, status: 'ARCHIVED' }], 1, new URLSearchParams('version_id=11'))?.id).toBe(11);
  });
  it('编辑时列出受影响的未绑定 Agent，复制时说明仅复制配置', () => {
    const props = { items: [base, dev], agents: [{id: 8, name:'team-a'}], onSave: async () => {} };
    const edit = renderToStaticMarkup(<VersionForm {...props} current={dev} />);
    expect(edit).toContain('team-a');
    expect(edit).toContain('设为默认版本');
    expect(edit).not.toContain('复制来源');
    const create = renderToStaticMarkup(<VersionForm {...props} />);
    expect(create).toContain('复制来源');
    expect(create).toContain('分支策略、单仓覆写和治理配置');
    expect(create).not.toContain('live');
  });
});

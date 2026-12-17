import { describe, expect, it } from 'vitest';
import { renderToStaticMarkup } from 'react-dom/server';
import { VersionComparison, ComparisonResult } from '../components/VersionComparison';
import { setActiveProductId } from '../context/productStore';
import { isContractPage, activatePool, scopeRequest } from '../context/poolStore';
import { VersionForm } from '../components/VersionSwitcher';
import { productParams, versionParams, chooseVersion, formatBranchPolicy, type ProductVersion } from '../context/versionScope';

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
    const defBase: ProductVersion = { ...base, target_branch: '', fallback_branches: [] };
    const editDefault = renderToStaticMarkup(<VersionForm items={[defBase, dev]} agents={[]} current={defBase} onSave={async () => {}} />);
    expect(editDefault).toContain('留空则以 code-bench 各代码仓默认分支为准');
    expect(editDefault).toContain('可选；末尾自动回退至各仓默认分支 → master → main');
    expect(editDefault).toContain('解析顺序：目标分支 → 回退分支 → 各仓在 code-bench 的默认分支 → master → main');
    expect(editDefault).not.toContain('name="target" required');
  });
  it('分支策略格式化按统一回退顺序去重保序', () => {
    expect(formatBranchPolicy('', [])).toBe('各仓 code-bench 默认分支 → master → main');
    expect(formatBranchPolicy('feature/x', [])).toBe('feature/x → 各仓 code-bench 默认分支 → master → main');
    expect(formatBranchPolicy('feature/x', ['release/2'])).toBe('feature/x → release/2 → 各仓 code-bench 默认分支 → master → main');
    expect(formatBranchPolicy('feature/x', ['main', 'master', 'main'])).toBe('feature/x → main → master → 各仓 code-bench 默认分支');
  });
});

it('比较只列同产品的其他版本，区分尚未发布和已发布空池', () => {
  const html = renderToStaticMarkup(<VersionComparison current={base} items={[
    base, dev, { ...dev, id: 12, product_id: 2, name: '跨产品' },
    { ...dev, id: 13, version_code: 'NEXT', published_at: null },
  ]} />);
  expect(html).toContain('DEV');
  expect(html).toContain('尚未发布');
  expect(html).not.toContain('跨产品');
  expect(html).not.toContain('value="10"');
  const result = renderToStaticMarkup(<ComparisonResult data={{
    left: { version_id: 10, fingerprint: 'aaa' }, right: { version_id: 11, fingerprint: 'bbb' },
    services: [{ service_name: 'order.Svc', change: 'MODIFIED' }],
    methods: [{ service_name: 'order.Svc', operation: 'Create', change: 'MODIFIED', request_changed: true }],
  }} />);
  for (const label of ['aaa', 'bbb', 'order.Svc', 'Create', '请求', '变更']) expect(result).toContain(label);
});
it('CI 台账按当前池读取', () => {
  expect(isContractPage('/contract/ci-gates')).toBe(true);
  setActiveProductId(1);
  activatePool({ productId: 1, versionId: 11 });
  try {
    expect(scopeRequest('/ci-gate-runs?page=1', {}).endpoint).toContain('version_id=11');
  } finally {
    activatePool(null);
    setActiveProductId(null);
  }
});

import { describe, expect, it } from 'vitest';
import { renderToStaticMarkup } from 'react-dom/server';
import { overrideChange, canCollect, Resolution, VersionOverrides } from '../components/VersionOverrides';

describe('批量覆写', () => {
  it('只提交变更项并清除互斥字段', () => {
    expect(overrideChange(8, 'INHERIT', 'old')).toEqual({ platform_repo_id: 8, inherit: true });
    expect(overrideChange(8, 'EXCLUDE', 'old')).toEqual({ platform_repo_id: 8, enabled: false });
    expect(overrideChange(8, 'TAG', 'v1')).toEqual({ platform_repo_id: 8, enabled: true, ref_type: 'TAG', branch_or_tag: 'v1' });
  });
  it('预览仅在无阻断、已保存且指纹可用时允许发起', () => {
    const p = { blocking_count: 0, input_fingerprint: 'pool' };
    expect(canCollect(p, false)).toBe(true);
    expect(canCollect(p, true)).toBe(false);
    expect(canCollect({ ...p, blocking_count: 1 }, false)).toBe(false);
    expect(canCollect(undefined, false)).toBe(false);
  });
  it('明确回退顺序、提交和缓存来源', () => {
    const html = renderToStaticMarkup(<Resolution item={{ platform_repo_id: 4, repo_name: 'api', status: 'PENDING',
      branch_resolution_source: 'FALLBACK', ref_type: 'BRANCH', attempts: ['dev', 'main'],
      resolved_ref: 'main', resolved_commit: '123456789abc', cache_source: 'REMOTE', reason: '目标分支不存在' }} />);
    for (const text of ['dev → main', '回退', '123456789abc', 'REMOTE', '目标分支不存在']) expect(html).toContain(text);
  });
  it('默认版本与自定义版本均显示完整回退策略链', () => {
    const defHtml = renderToStaticMarkup(<VersionOverrides
      version={{
        id: 1, product_id: 1, version_code: 'DEFAULT', name: '默认版本',
        target_branch: '', fallback_branches: [],
        is_default: true, status: 'ACTIVE', config_revision: 1, active_fingerprint: '', published_at: null,
      }}
      editable={false}
      onSave={() => {}}
    />);
    expect(defHtml).toContain('各仓 code-bench 默认分支 → master → main');
    const customHtml = renderToStaticMarkup(<VersionOverrides
      version={{
        id: 2, product_id: 1, version_code: 'DEV', name: '开发版',
        target_branch: 'feature/x', fallback_branches: [],
        is_default: false, status: 'ACTIVE', config_revision: 1, active_fingerprint: '', published_at: null,
      }}
      editable={false}
      onSave={() => {}}
    />);
    expect(customHtml).toContain('feature/x → 各仓 code-bench 默认分支 → master → main');
  });
});

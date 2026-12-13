import React from 'react';
import { describe, expect, it, vi } from 'vitest';
import { renderToString } from 'react-dom/server';
import type { NavigateFunction } from 'react-router-dom';
import { StaticRouter } from 'react-router-dom/server';
import { ModuleUserProvider } from '../context/ModuleUserContext';
import { ModuleLink } from '../components/ModuleLink';
import { normalizeNotificationLink } from '../components/NotificationBell';
import {
  resolveModulePath,
  resolveModuleTo,
  useModuleNavigate,
} from '../hooks/useModulePath';

const navigateSpy = vi.fn();

vi.mock('react-router-dom', async (importOriginal) => {
  const actual = await importOriginal<typeof import('react-router-dom')>();
  return {
    ...actual,
    useNavigate: () => navigateSpy,
  };
});

describe('ModuleRouting & Prefix Isolation', () => {
  it('resolveModulePath 幂等解析嵌入/独立路径，保留外链与纯锚点', () => {
    expect(resolveModulePath('', true)).toBe('');
    expect(resolveModulePath('   ', false)).toBe('');

    // 嵌入模式
    expect(resolveModulePath('/replay?task_id=42', true)).toBe('/contract/replay?task_id=42');
    expect(resolveModulePath('replay?task_id=42', true)).toBe('/contract/replay?task_id=42');
    expect(resolveModulePath('/contract/replay?task_id=42', true)).toBe('/contract/replay?task_id=42');
    expect(resolveModulePath('/contract', true)).toBe('/contract');
    expect(resolveModulePath('/contract?tab=1', true)).toBe('/contract?tab=1');
    expect(resolveModulePath('/contract-docs', true)).toBe('/contract/contract-docs');

    // 独立模式
    expect(resolveModulePath('/replay?task_id=42', false)).toBe('/replay?task_id=42');
    expect(resolveModulePath('replay?task_id=42', false)).toBe('/replay?task_id=42');
    expect(resolveModulePath('/contract/replay?task_id=42', false)).toBe('/replay?task_id=42');
    expect(resolveModulePath('/contract', false)).toBe('/');
    expect(resolveModulePath('/contract?tab=1', false)).toBe('/?tab=1');
    expect(resolveModulePath('/contract#top', false)).toBe('/#top');
    expect(resolveModulePath('/contract-docs', false)).toBe('/contract-docs');

    // 外链与纯页内锚点原样透传
    expect(resolveModulePath('https://gitlab.example.com/mr/1', true)).toBe(
      'https://gitlab.example.com/mr/1'
    );
    expect(resolveModulePath('http://192.168.56.8:8080/health', true)).toBe(
      'http://192.168.56.8:8080/health'
    );
    expect(resolveModulePath('#L42', true)).toBe('#L42');
    expect(resolveModulePath('#L42', false)).toBe('#L42');
  });

  it('resolveModuleTo 支持字符串与 Partial<Path> 对象形态', () => {
    expect(resolveModuleTo('/golden-suites?search=GS-1', true)).toBe(
      '/contract/golden-suites?search=GS-1'
    );
    expect(
      resolveModuleTo({ pathname: '/replay', search: '?task_id=10', hash: '#summary' }, true)
    ).toEqual({
      pathname: '/contract/replay',
      search: '?task_id=10',
      hash: '#summary',
    });
    expect(
      resolveModuleTo({ pathname: '/contract/replay', search: '?task_id=10' }, false)
    ).toEqual({
      pathname: '/replay',
      search: '?task_id=10',
    });
  });

  it('ModuleLink 根据 ModuleUserContext.isEmbedded 渲染双模 href', () => {
    const renderLink = (isEmbedded: boolean, to: string) =>
      renderToString(
        <StaticRouter location="/">
          <ModuleUserProvider
            value={{
              user: null,
              loadingUser: false,
              isEmbedded,
              reloadUser: async () => {},
            }}
          >
            <ModuleLink to={to}>跳转</ModuleLink>
          </ModuleUserProvider>
        </StaticRouter>
      );

    expect(renderLink(true, '/replay?task_id=42')).toContain('href="/contract/replay?task_id=42"');
    expect(renderLink(true, '/contract/replay?task_id=42')).toContain(
      'href="/contract/replay?task_id=42"'
    );
    expect(renderLink(false, '/replay?task_id=42')).toContain('href="/replay?task_id=42"');
    expect(renderLink(false, '/contract/replay?task_id=42')).toContain('href="/replay?task_id=42"');
  });

  it('useModuleNavigate 自动补全/剥离 /contract 前缀并透传数字历史步数', () => {
    let capturedNav: NavigateFunction | undefined;
    const Probe: React.FC = () => {
      capturedNav = useModuleNavigate();
      return null;
    };

    navigateSpy.mockClear();
    renderToString(
      <StaticRouter location="/">
        <ModuleUserProvider
          value={{
            user: null,
            loadingUser: false,
            isEmbedded: true,
            reloadUser: async () => {},
          }}
        >
          <Probe />
        </ModuleUserProvider>
      </StaticRouter>
    );
    expect(capturedNav).toBeDefined();
    capturedNav!('/replay?task_id=99');
    expect(navigateSpy).toHaveBeenLastCalledWith('/contract/replay?task_id=99', undefined);
    capturedNav!({ pathname: '/proto-docs', search: '?docs_view=sources' }, { replace: true });
    expect(navigateSpy).toHaveBeenLastCalledWith(
      { pathname: '/contract/proto-docs', search: '?docs_view=sources' },
      { replace: true }
    );
    capturedNav!(-1);
    expect(navigateSpy).toHaveBeenLastCalledWith(-1);

    navigateSpy.mockClear();
    renderToString(
      <StaticRouter location="/">
        <ModuleUserProvider
          value={{
            user: null,
            loadingUser: false,
            isEmbedded: false,
            reloadUser: async () => {},
          }}
        >
          <Probe />
        </ModuleUserProvider>
      </StaticRouter>
    );
    capturedNav!('/replay?task_id=99');
    expect(navigateSpy).toHaveBeenLastCalledWith('/replay?task_id=99', undefined);
    capturedNav!('/contract/replay?task_id=99');
    expect(navigateSpy).toHaveBeenLastCalledWith('/replay?task_id=99', undefined);
  });

  it('normalizeNotificationLink 复用模块路由归一化且独立模式 /contract 回退到 /dashboard', () => {
    expect(normalizeNotificationLink('/proto-governance?gov_tab=mr-gates&runId=5', true)).toBe(
      '/contract/proto-governance?gov_tab=mr-gates&runId=5'
    );
    expect(normalizeNotificationLink('/contract/proto-governance?gov_tab=mr-gates&runId=5', true)).toBe(
      '/contract/proto-governance?gov_tab=mr-gates&runId=5'
    );
    expect(normalizeNotificationLink('/contract/proto-governance?gov_tab=mr-gates&runId=5', false)).toBe(
      '/proto-governance?gov_tab=mr-gates&runId=5'
    );
    expect(normalizeNotificationLink('/contract', false)).toBe('/dashboard');
    expect(normalizeNotificationLink('https://example.com/mr/1', true)).toBe(
      'https://example.com/mr/1'
    );
  });
});

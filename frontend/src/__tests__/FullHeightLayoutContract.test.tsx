import fs from 'node:fs';
import path from 'node:path';
import { describe, expect, it } from 'vitest';
import { renderToString } from 'react-dom/server';
import { StaticRouter } from 'react-router-dom/server';
import { ConfirmProvider, ToastProvider } from '@code/common';
import { ProductProvider } from '../context/ProductContext';
import { LivingProtoDocsPane } from '../pages/ProtoSchemaWorkbenchPage/LivingProtoDocsPane';
import { GitSourcesWorkbenchPane } from '../pages/ProtoSchemaWorkbenchPage/GitSourcesWorkbenchPane';

const FRONTEND_SRC = path.resolve(__dirname, '..');

describe('FullHeightLayoutContract', () => {
  it('defines embedded and standalone full-height shell chains without max-width 1440px in index.css', () => {
    const css = fs.readFileSync(path.join(FRONTEND_SRC, 'index.css'), 'utf-8');

    expect(css).toContain('.code-contract-embedded-shell');
    expect(css).toContain('min-height: 100%;');
    expect(css).toContain('.code-tpl-standalone-main');
    expect(css).toContain('.code-tpl-content-scroll');
    expect(css).not.toContain('max-width: 1440px');

    const archLayoutPos = css.indexOf('.code-arch-split-layout {');
    const media1024Pos = css.lastIndexOf('@media (max-width: 1024px)');
    expect(archLayoutPos).toBeGreaterThan(-1);
    expect(media1024Pos).toBeGreaterThan(archLayoutPos);
  });

  it('uses stretched equal-height grid rows and post-base media queries in ProtoDocsAndCodeViewer.css', () => {
    const css = fs.readFileSync(
      path.join(FRONTEND_SRC, 'pages/ProtoSchemaWorkbenchPage/ProtoDocsAndCodeViewer.css'),
      'utf-8'
    );

    expect(css).toContain('grid-template-rows: minmax(0, 1fr);');
    expect(css).toContain('align-items: stretch;');
    expect(css).toContain('.pdoc-detail .pdoc-detail');
    expect(css).toContain('.pdoc-card--full-state');

    const mainPanelPos = css.indexOf('.pdoc-main-panel {');
    const media1024Pos = css.lastIndexOf('@media (max-width: 1024px)');
    expect(mainPanelPos).toBeGreaterThan(-1);
    expect(media1024Pos).toBeGreaterThan(mainPanelPos);
  });

  it('uses flex-1 full-height layout instead of hardcoded 100vh in ArchCanvas.css', () => {
    const css = fs.readFileSync(
      path.join(FRONTEND_SRC, 'components/ArchCanvas/ArchCanvas.css'),
      'utf-8'
    );

    expect(css).toContain('.code-topology-workbench');
    expect(css).toContain('flex: 1 1 0%;');
    expect(css).not.toContain('calc(100vh - var(--portal-header-height, 64px))');
  });

  it('renders full-state empty card in LivingProtoDocsPane and GitSourcesWorkbenchPane', () => {
    const docsHtml = renderToString(
      <StaticRouter location="/proto-docs">
        <ProductProvider>
          <ToastProvider>
            <ConfirmProvider>
              <LivingProtoDocsPane
                initialTree={{
                  total_services: 0,
                  total_methods: 0,
                  deprecated_count: 0,
                  items: [],
                }}
                initialDetail={null}
                onJumpToSource={() => undefined}
              />
            </ConfirmProvider>
          </ToastProvider>
        </ProductProvider>
      </StaticRouter>
    );

    expect(docsHtml).toContain('pdoc-workbench');
    expect(docsHtml).toContain('pdoc-card pdoc-card--full-state');

    const sourcesHtml = renderToString(
      <StaticRouter location="/proto-docs?docs_view=sources">
        <ProductProvider>
          <ToastProvider>
            <ConfirmProvider>
              <GitSourcesWorkbenchPane
                readOnlyConsumer
                isAdmin={false}
                initialGitRepos={[]}
                initialTree={{ view: 'subsystem', total: 0, groups: [] }}
              />
            </ConfirmProvider>
          </ToastProvider>
        </ProductProvider>
      </StaticRouter>
    );

    expect(sourcesHtml).toContain('pgit-split-shell');
    expect(sourcesHtml).toContain('pdoc-card pdoc-card--full-state');
  });
});

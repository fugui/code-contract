import path from 'path';
import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';
import federation from '@originjs/vite-plugin-federation';
import { versionTrackerPlugin } from '../../code-common/build-utils/versionTrackerPlugin';

// 微前端子应用 Vite 配置标准模板
// 注意：base 必须设置为 /<module_key>/（末尾带正斜杠），以便 CodeBench 网关在 /<module_key>/assets/remoteEntry.js 正确拉取产物
export default defineConfig({
  plugins: [
    react(),
    versionTrackerPlugin({ appName: 'code-contract' }),
    {
      name: 'contract-workbench-size',
      apply: 'build',
      generateBundle(_, bundle) {
        // 首页和两份按需加载的排版代码分别计量，其余分包保留 500 kB 提醒。
        for (const chunk of Object.values(bundle)) {
          if (chunk.type !== 'chunk') continue;
          const limit = chunk.name === '__federation_expose_App' ? 1300
            : chunk.isDynamicEntry && chunk.name === 'ArchTopologyTabPane' ? 2200
            : chunk.isDynamicEntry && chunk.name === 'elk.bundled' ? 1500
            : 500;
          const bytes = Buffer.byteLength(chunk.code);
          if (bytes > limit * 1000) this.warn(`${chunk.fileName} 为 ${bytes} 字节，超过 ${limit} kB 限制`);
        }
      },
    },
    federation({
      name: 'contract',
      filename: 'remoteEntry.js',
      exposes: {
        './App': './src/App.tsx',
        './menu': './src/menu.ts',
      },
      shared: ['react', 'react-dom', 'react-router-dom'],
    }),
  ],
  resolve: {
    alias: {
      'use-sync-external-store/shim/with-selector.js': path.resolve(__dirname, 'src/shims/useSyncExternalStoreShim.ts'),
      'use-sync-external-store/shim/with-selector': path.resolve(__dirname, 'src/shims/useSyncExternalStoreShim.ts'),
      'use-sync-external-store/shim/index.js': path.resolve(__dirname, 'src/shims/useSyncExternalStoreShim.ts'),
      'use-sync-external-store/shim': path.resolve(__dirname, 'src/shims/useSyncExternalStoreShim.ts'),
      'use-sync-external-store/with-selector.js': path.resolve(__dirname, 'src/shims/useSyncExternalStoreShim.ts'),
      'use-sync-external-store/with-selector': path.resolve(__dirname, 'src/shims/useSyncExternalStoreShim.ts'),
      'use-sync-external-store': path.resolve(__dirname, 'src/shims/useSyncExternalStoreShim.ts'),
    },
  },
  base: process.env.VITE_BASE_PATH || '/contract/',
  build: {
    target: 'esnext',
    minify: 'esbuild',
    cssCodeSplit: false,
    // 由 contract-workbench-size 细分提醒阈值，按 UTF-8 字节数计量。
    chunkSizeWarningLimit: 2200,
  },
  server: {
    port: 5181,
    proxy: {
      '/contract/api': {
        target: 'http://127.0.0.1:8091',
        changeOrigin: true,
      },
      '/api': {
        target: 'http://127.0.0.1:8091',
        changeOrigin: true,
      },
    },
  },
});

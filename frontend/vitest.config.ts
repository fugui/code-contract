import { defineConfig } from 'vitest/config';
import react from '@vitejs/plugin-react';

export default defineConfig({
  plugins: [react()],
  test: {
    globals: true,
    environment: 'node',
    pool: 'threads',
    deps: {
      optimizer: {
        ssr: {
          enabled: true,
          include: ['lucide-react', '@xyflow/react', 'react-router-dom', 'react-router-dom/server'],
        },
      },
    },
    coverage: {
      provider: 'v8',
      reporter: ['text', 'json', 'html'],
      include: ['src/components/ArchCanvas/model/**'],
    },
  },
});

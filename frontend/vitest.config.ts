import { defineConfig } from 'vitest/config'
import react from '@vitejs/plugin-react'
import path from 'path'

export default defineConfig({
  plugins: [react()],
  test: {
    globals: true,
    environment: 'happy-dom', // 使用 happy-dom 替代 jsdom
    setupFiles: ['./vitest.setup.ts'],
    // CI 并行负载下重 DOM 用例（多段顺序 waitFor）总耗时常超默认 5s
    // 上限，与 vitest.setup.ts 的 asyncUtilTimeout=5000 配套放宽。
    testTimeout: 20000,
    hookTimeout: 15000,
    css: true,
    include: ['src/**/__tests__/*'],
    coverage: {
      provider: 'v8',
      reporter: ['text', 'json', 'html'],
      exclude: [
        'node_modules/',
        'vitest.setup.ts',
        '**/*.d.ts',
        '**/*.config.*',
        '**/mockData/*',
        '**/__tests__/*',
      ],
    },
  },
  resolve: {
    alias: {
      '@': path.resolve(__dirname, './src'),
    },
  },
})

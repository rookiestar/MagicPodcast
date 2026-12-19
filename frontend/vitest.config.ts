import { defineConfig } from 'vitest/config'
import { BaseSequencer, type TestSpecification } from 'vitest/node'
import react from '@vitejs/plugin-react'
import path from 'path'

// Start the longest UI suites on separate workers. Vitest still partitions
// every other file, including new tests and renamed suites.
const slowSuites = [
  'InboxPageClient.test.tsx',
  'TranscriptPeople.test.tsx',
  'ConsumptionDetailPanel.test.tsx',
]

class ReleaseSequencer extends BaseSequencer {
  async shard(files: TestSpecification[]) {
    const shard = this.ctx.config.shard
    if (!shard) return files
    const rank = (file: TestSpecification) => slowSuites.indexOf(path.basename(file.moduleId))
    const rest = await super.shard(files.filter(file => rank(file) < 0))
    return [...files.filter(file => rank(file) >= 0 && rank(file) % shard.count === shard.index - 1), ...rest]
  }

  async sort(files: TestSpecification[]) {
    const sorted = await super.sort(files)
    if (!this.ctx.config.shard) return sorted
    const priority = (file: TestSpecification) => Number(slowSuites.includes(path.basename(file.moduleId)))
    return sorted.sort((a, b) => priority(b) - priority(a))
  }
}

export default defineConfig({
  plugins: [react()],
  test: {
    globals: true,
    sequence: { sequencer: ReleaseSequencer },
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

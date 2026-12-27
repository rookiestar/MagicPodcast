import { defineConfig } from 'vitest/config'
import { BaseSequencer, type TestSpecification } from 'vitest/node'
import react from '@vitejs/plugin-react'
import path from 'path'

// Vite 在启动测试进程前就会根据 NODE_ENV 决定模块加载方式。
Object.assign(process.env, { NODE_ENV: 'test' })

// Spread the slow inbox and transcript suites across the three CI runners.
const heavyGroups = [
  ['InboxPageTranscription.test.tsx', 'TranscriptPeopleRange.test.tsx', 'EpisodeCopilotPanel.test.tsx'],
  ['TranscriptPeople.test.tsx', 'InboxPageClient.test.tsx', 'SearchEpisodeReturn.test.tsx'],
  ['ConsumptionDetailPanel.test.tsx', 'InboxPageDrag.test.tsx', 'EpisodeCopilotChat.userflow.test.tsx',
    'EpisodeProcessingPanel.test.tsx', 'ConsumptionDetailTranscript.test.tsx'],
]

function heavyGroup(file: TestSpecification) {
  return heavyGroups.findIndex(group => group.includes(path.basename(file.moduleId)))
}

class ReleaseSequencer extends BaseSequencer {
  async shard(files: TestSpecification[]) {
    const shard = this.ctx.config.shard
    if (!shard || shard.count !== heavyGroups.length) return super.shard(files)
    const rest = await super.shard(files.filter(file => heavyGroup(file) < 0))
    return [...files.filter(file => heavyGroup(file) === shard.index - 1), ...rest]
  }

  async sort(files: TestSpecification[]) {
    const sorted = await super.sort(files)
    const shard = this.ctx.config.shard
    if (!shard || shard.count !== heavyGroups.length) return sorted
    const group = heavyGroups[shard.index - 1]
    const priority = (file: TestSpecification) => {
      const index = group.indexOf(path.basename(file.moduleId))
      return index < 0 ? group.length : index
    }
    return sorted.sort((a, b) => priority(a) - priority(b))
  }
}

export default defineConfig({
  plugins: [react()],
  test: {
    // 测试默认走本地后端和 Next 默认图片路径。配置专项用例可单独覆盖。
    env: {
      BACKEND_URL: '',
      NEXT_PUBLIC_IMAGE_OPTIMIZER_PATH: '',
    },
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

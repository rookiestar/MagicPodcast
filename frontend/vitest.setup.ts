import React from 'react'
import { afterEach, beforeEach, vi } from 'vitest'
import type { Request as HappyRequest, Window as HappyWindow } from 'happy-dom'
import '@testing-library/jest-dom'
import { configure } from '@testing-library/react'

// CI 并行负载下重 DOM 用例的异步渲染常超过默认 1000ms（2026-12-19 管理
// 页专项期间 SearchEpisodeReturn/InboxPageClient 反复抖动）。放宽全局
// findBy*/waitFor 余量：仍等待真实 DOM 状态，只是给慢环境更多时间。
configure({ asyncUtilTimeout: 5000 })

// Node 的 localStorage 可能指向磁盘或缺少 getItem。每个用例独享浏览器存储。
beforeEach(() => {
  for (const key of ['localStorage', 'sessionStorage']) {
    Object.defineProperty(window, key, {
      configurable: true,
      writable: true,
      value: new window.Storage(),
    })
  }
})

// 在发送之前拦截 happy-dom 的 fetch 和 XHR；页面即使捕获了异常也要报告漏掉的模拟。
const unexpectedRequests = new Set<string>()
function blockRequest({ request }: { request: HappyRequest }) {
  const target = new URL(request.url)
  const message = `Unmocked request: ${request.method} ${target.origin}${target.pathname}`
  unexpectedRequests.add(message)
  throw new Error(message)
}

const { happyDOM } = window as unknown as HappyWindow
happyDOM.settings.fetch.interceptor = {
  beforeAsyncRequest: async (context) => blockRequest(context),
  beforeSyncRequest: blockRequest,
}

afterEach(() => {
  if (unexpectedRequests.size === 0) return
  const errors = [...unexpectedRequests]
  unexpectedRequests.clear()
  throw new Error(errors.join('\n'))
})

// Mock Next.js router
vi.mock('next/navigation', () => ({
  useRouter() {
    return {
      push: vi.fn(),
      replace: vi.fn(),
      prefetch: vi.fn(),
      back: vi.fn(),
      pathname: '/',
      query: {},
      asPath: '/',
    }
  },
  useSearchParams() {
    return new URLSearchParams()
  },
  usePathname() {
    return '/'
  },
}))

// The production build replaces next/font calls with generated CSS classes.
vi.mock('next/font/local', () => ({
  default: () => ({ variable: 'mock-local-font' }),
}))

// Mock Next.js Image component
vi.mock('next/image', () => ({
  __esModule: true,
  default: vi.fn().mockImplementation(({
    src,
    alt,
    fill,
    priority,
    fetchPriority,
    unoptimized,
    ...props
  }: any) =>
    React.createElement('img', {
      src: typeof src === 'string' ? src : src?.src,
      alt,
      'data-optimized': unoptimized ? 'false' : 'true',
      fetchpriority: fetchPriority,
      ...props,
    }),
  ),
}))

// Mock window.matchMedia
Object.defineProperty(window, 'matchMedia', {
  writable: true,
  value: vi.fn().mockImplementation(query => ({
    matches: false,
    media: query,
    onchange: null,
    addListener: vi.fn(),
    removeListener: vi.fn(),
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
    dispatchEvent: vi.fn(),
  })),
})

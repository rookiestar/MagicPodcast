/** @type {import('next').NextConfig} */
const imageOptimizerPath = '/_next/image.webp'
const nextDistDir = process.env.MAGICPODCAST_NEXT_DIST_DIR || '.next'
const releaseID = process.env.MAGICPODCAST_RELEASE_ID || ''
const configuredAssetPrefix = process.env.MAGICPODCAST_ASSET_PREFIX
const deploymentAssetPrefix =
  configuredAssetPrefix ??
  (process.env.MAGICPODCAST_SERVER_MODE === 'release' && releaseID
    ? `/__magicpodcast/releases/${releaseID}`
    : '')

const nextConfig = {
  reactStrictMode: true,
  env: {
    NEXT_PUBLIC_IMAGE_OPTIMIZER_PATH: imageOptimizerPath,
  },
  // 发布流程把新构建放在独立目录，验证通过后才切换为 .next。
  distDir: nextDistDir,
  // Each release gets a unique static URL namespace so long-lived proxy and
  // browser caches cannot reuse a chunk from a previous release.
  assetPrefix: deploymentAssetPrefix,
  // 生产构建时移除 console 语句（保留 console.error 和 console.warn）
  compiler: {
    removeConsole: {
      exclude: ['error', 'warn'],
    },
  },
  images: {
    // 启用现代图片格式优化
    formats: ['image/avif', 'image/webp'],

    // 响应式图片设备尺寸
    deviceSizes: [640, 750, 828, 1080, 1200, 1920],

    // 图片尺寸断点
    imageSizes: [96, 128, 256, 384, 512, 640],

    // Next 16 只接受显式列出的质量参数，保持单一缓存维度。
    qualities: [75],

    // 远程图片统一经后端白名单代理，不允许 Next 优化器直接访问任意域名。
    remotePatterns: [],
    // 普通同源静态图不允许附加任意查询；只有安全图片代理可携带规范源 URL。
    localPatterns: [
      { pathname: '/**', search: '' },
      { pathname: '/images/proxy' },
    ],

    // 最小缓存TTL（30天，配合后端缓存策略）
    minimumCacheTTL: 60 * 60 * 24 * 30,

    // 图片优化配置
    path: imageOptimizerPath,
    loader: 'default',
    dangerouslyAllowSVG: false,
    contentDispositionType: 'attachment',
    contentSecurityPolicy: "default-src 'self'; script-src 'none'; sandbox;",
  },
  // 增加超时时间以支持长时间运行的SSE连接
  experimental: {
    serverActions: {
      allowedOrigins: ['localhost:3000'],
    },
  },
}

// 导出配置
module.exports = {
  ...nextConfig,
  // API 代理配置 - 兼顾本地开发和域名访问
  async rewrites() {
    const backendUrl = process.env.BACKEND_URL || 'http://127.0.0.1:8080'
    return { beforeFiles: [
      {
        // Font URLs follow the font package version and outlive frontend releases.
        source: '/_next/static/report-wenkai/:version/:asset',
        destination: '/fonts/report-wenkai/:version/:asset',
      },
    ], afterFiles: [
      {
        // Next 16 的内置处理器仍固定在 /_next/image；本地直连时显式补齐
        // 与生产 Nginx 相同的友好路径转发。
        source: '/_next/image.webp',
        destination: '/_next/image',
      },
      {
        source: '/images/:path*',
        destination: `${backendUrl}/images/:path*`,
      },
      {
        source: '/health',
        destination: `${backendUrl}/health`,
      },
      {
        source: '/ready',
        destination: `${backendUrl}/ready`,
      },
    ], fallback: [
      // Run specific App Router API handlers before the generic backend proxy.
      { source: '/api/v1/:path*', destination: `${backendUrl}/api/v1/:path*` },
    ] }
  },
}

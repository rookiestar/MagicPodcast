# MagicPodcast 性能测试指南

最后更新：2026-12-11

本文只保留当前可复跑的性能检查方式。基线入口见 [BASELINE.md](BASELINE.md)。本轮优化前的生产基线见 [2026-12-11 页面性能基线](performance/BASELINE_2026-12-11.md)。

性能专项开始前先阅读 [性能专项工作手册](optimization/PERFORMANCE_PLAYBOOK.md)，并使用 [性能专项验收模板](optimization/PERFORMANCE_ACCEPTANCE_TEMPLATE.md) 记录用户体验不变量、冷暖态、失败路径和生产证据。

## 准备服务

推荐先用生产模式启动本地服务：

```bash
./scripts/restart.sh --prod
```

确认服务可访问：

```bash
curl http://localhost:8080/health
curl -I http://localhost:3000
```

## 页面和 API 巡检

```bash
node scripts/performance-audit.mjs \
  --base-url http://localhost:3000 \
  --api-url http://localhost:8080 \
  --runs 3
```

检查范围：

- 页面：首页、播客列表、播客详情、标签、导入、工作流列表、工作流详情。
- API：健康检查、播客列表、标签列表、工作流列表、搜索、播客详情、单集列表、播客标签、播客备注、工作流详情、工作流任务。
- 页面资源同时报告 HTML 中确定引用的静态包编码传输量和源文件体积。严格门禁只按编码传输量判断；源文件体积保留为提示，不再把未压缩 `HEAD Content-Length` 当作用户下载量。

常用参数：

```bash
node scripts/performance-audit.mjs --runs 5
node scripts/performance-audit.mjs --warmup-runs 0
node scripts/performance-audit.mjs --strict
node scripts/performance-audit.mjs --json
```

默认阈值：

- 页面平均耗时超过 2.5 秒标记为 `SLOW`。
- API 平均耗时超过 800ms 标记为 `SLOW`。
- 页面静态资源编码传输量超过约 1.5MB 标记为 `HEAVY`。
- 页面、静态资源或接口请求失败标记为 `FAIL`。未发现静态资源时列出告警，严格模式返回非零。
- 默认每个目标先预热 1 次再采样。页面和接口两路并行，`--warmup-runs 0` 会跳过 HTTP 预热。冷开与回访通过下文的浏览器基线命令采样。

该巡检只测量页面 HTTP 响应、接口和静态资源总量，不能单独证明：

- 有效内容何时出现在页面；
- 慢请求时已有内容是否保留；
- 首次访问是否暴露空白或过早错误态；
- 缓存回访、分页失败或滚动返回是否重复请求；
- 认证公网入口在持续时间窗内是否稳定。

资源口径说明：

- `assets ... transfer` 是服务端按 `br, gzip` 返回的编码字节，供 `--strict` 门禁使用。
- `source` 是可获得的源资源体积，仅用于定位压缩机会；它不阻塞严格门禁。
- HTTP 静态包覆盖 HTML 明确引用的 Next.js 静态文件、图标和 manifest，支持发布版本前缀。浏览器实际选择的图片、动态加载的包和字体在浏览器结果中查看。
- 浏览器缓存命中、动态加载资源、响应式图片和字体仍须用真实浏览器资源检查确认；HTTP 巡检不能代替冷载/热回访验收。

`/podcasts` 当前浏览器预算：

- 冷载编码传输量 `< 900KB`。
- 热回访编码传输量 `< 50KB`。
- 延后纸张纹理 `< 30KB`；Newsreader 拉丁字重文件 `< 65KB`。
- 列表页不得加载 LXGW 文楷分片；请求出现 4xx / 5xx 或图片解码失败时门禁失败。
- 预算回归：

```bash
node --test scripts/__tests__/performance-audit.test.mjs \
  scripts/__tests__/podcasts-resource-budget.test.mjs

node scripts/podcasts-resource-audit.mjs \
  --base-url http://localhost:3000 \
  --runs 3 \
  --strict
```

浏览器资源巡检会为每轮创建独立冷态 Chrome 配置，并在同一配置内刷新一次测热回访；
最终用冷、热传输量 P95 对照预算。可通过 `CHROME_BIN` 或 `--browser-bin` 指定
Chrome/Chromium。

## 真实页面基线

选择已有数据的同一生产构建和入口。浏览器基线命令使用独立 Chromium 会话和真实业务接口。Playwright 工具可以安装到仓库外的临时目录：

```bash
mp_baseline_tools=$(mktemp -d)
npm install --prefix "$mp_baseline_tools" --no-save playwright@1.65.1
"$mp_baseline_tools/node_modules/.bin/playwright" install chromium

NODE_PATH="$mp_baseline_tools/node_modules" \
  node scripts/performance-baseline.mjs --base-url http://127.0.0.1:8088 \
  --runs 20 > performance-baseline.json
```

- `comparisons` 用原 7 个入口逐页核对 HTTP 和浏览器。匹配项对照的是 HTTP 编码正文与浏览器 `encodedBodySize`。浏览器另外记录文档、HTML 已声明资源、同源运行时资源和跨域资源。浏览器 `transferSize` 包含部分响应头开销，缓存命中通常为 0。跨域资源缺少相应许可时会显示 0 字节，外部下载总量需要另核。
- `routes` 默认每条路径各测 20 次冷开和回访。每对先建新浏览器会话，再用同一会话开新页面。前台从导航起计时，搜索从输入事件起计时。文字进入可见视口后记为可读。每次至少观察 1.5 秒，并等待业务终点出现或超时。资源统计取观察窗口内已完成的请求。
- `requiredEndpoints` 列出决定该路径首屏是否成功的业务终点。首页以实际可读的精选报告正文为准。最近更新仍记录其可见耗时和未进入视口的样本数；日报篇幅使首条位于视口下方时，另外滚动核对首条内容和分页。
- `load` 先测空闲时首页最近更新接口，再在慢搜索开始约 120 毫秒后测同一接口。搜索未与首页读取重叠、任一业务接口失败的轮次都保留并标为失败。此组请求在页面采样结束后单独运行。
- `identity` 和 `business` 核对采样前后的发布、构建、数据环境和代表业务结果。计量只输出路径模板、耗时、计数和状态，不输出原始请求、内容或业务记录编号。
- 每组列出总数、失败数及成功样本的中位数、P95 和最大值。有失败时检查输出的具体样本。命令会在页面样本失败或基线不完整时返回非零，并在完成取样时保留报告。页面健康检查与生产服务的状态核对按原流程执行。

## 性能专项固定验收

用户可见性能改动至少覆盖：

| 场景 | 必须观察 |
| --- | --- |
| 正常请求 | 内容、排序和交互不退化 |
| 慢请求 | 有历史内容时继续可用；无历史内容时骨架稳定 |
| 请求失败 | 保留已有内容，多次失败后才提示并允许重试 |
| 首次访问 | 无缓存时不暴露空白或提前错误态 |
| 缓存回访 | 先显示上次成功内容，后台刷新状态诚实 |
| 分页 / 滚动返回 | 已加载内容保留，不重复下载大资源 |

除 TTFB、API 平均/P95/P99 和静态资源体积外，按专项补充：

- 有效内容出现时间；
- 空态暴露率；
- 请求数、下载字节和重复请求数；
- 缓存命中和热回访传输量；
- 超时、重试和失败率；
- 持续生产门禁成功率。

冷态和热态必须分别报告。`--warmup-runs 0` 可观察 HTTP 冷态，但真实浏览器的首次内容、资源调度和缓存行为仍需单独验收。

## 加载性能回归验收（#13）

这组失败优先验收只使用受控前端假数据，不写真实数据库、不触发同步、工作流或付费能力：

```bash
(cd frontend && npm run test:run -- \
  src/hooks/__tests__/usePodcastListInfinite.acceptance.test.tsx \
  src/components/podcasts/__tests__/podcastLoadingAcceptance.test.tsx)
```

验收覆盖首屏与连续分页、分页挂起超时、服务错误、失败页重试、快速触发去重、封面超时/有限失败重试，以及分页失败时保留已加载节目。生产或集成环境验收必须先确认运行版本标识，并单独取得重启/部署授权；本地受控测试不能替代生产证明。

## 后端并发基准

```bash
(cd backend && BENCHMARK_DURATION=5s BENCHMARK_WORKERS=10 go run ./cmd/benchmark)
```

可调整参数：

| 环境变量 | 默认值 | 说明 |
| --- | --- | --- |
| `BENCHMARK_BASE_URL` | `http://localhost:8080` | 后端地址 |
| `BENCHMARK_WORKERS` | `10` | 并发 worker 数 |
| `BENCHMARK_DURATION` | `30s` | 每个接口测试时长 |

该工具会覆盖健康检查、播客列表、全文搜索、标签列表和工作流列表，并输出成功率、吞吐量、平均耗时、P95 和 P99。

## 搜索微基准

搜索服务微基准使用内存数据库和固定样本，不依赖本机真实数据库：

```bash
(cd backend && go test ./internal/services -run '^$' \
  -bench 'Benchmark(SearchService|TextProcessing|RelevanceCalculation)$' \
  -benchtime=10x -count=1)
```

搜索相关改动还应额外跑：

```bash
(cd backend && go test ./internal/services)
(cd backend && go test -race ./internal/services)
```

## 发布前建议

性能相关改动完成后，至少执行：

```bash
(cd backend && go test ./...)
(cd backend && go vet ./...)
(cd frontend && npm run type-check)
(cd frontend && npm run lint)
(cd frontend && npm run test:run)
(cd frontend && npm run build)
```

然后重新跑页面/API 巡检和后端并发基准，并把结果更新到最新基线文档。

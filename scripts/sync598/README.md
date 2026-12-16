# sync598 — #598/#599 隔离验证基线设施

为 #598「导入新节目自动补齐历史单集」各实施票提供**可重复**的验证输入：
固定版本（git SHA）、数据快照（冻结 SQLite）、时钟（场景 baseTime）、负载（受控 RSS epoch）。
本目录只含验证设施，**不修改任何业务行为**（T1 边界）。

## 组成

| 文件 | 作用 |
| --- | --- |
| `rss-server.mjs` | 受控 RSS 源：确定性生成 feed，支持乱序/换音频地址/修订/故障注入（403、500、空源、慢响应、中途断流）；`/admin/advance` 推进代次制造增量负载 |
| `make-scenarios.mjs` | 生成导入重放（33 档/6,670 集）与计数对账（116 档/8,541 = 7,941 + 600）场景 |
| `make-opml.mjs` | 从场景生成 OPML（支持选子集做 32+1 分批） |
| `prepare-fixture.sh` | 生产库只读 `VACUUM INTO` 冻结快照；派生负载库（674 档 feed 改写为受控源） |
| `stack.sh` | 隔离栈：RSS + 后端 + 前端，全部回环 + 独立端口 + 独立 DB；配置镜像生产形态、外部集成惰性化 |
| `import-driver.mjs` | AC1 演练：32+1 导入、受限源重试、中断续跑、集中补录、日常增量、逐档核对 |
| `counting-driver.mjs` | AC2 对账：导入 116 档 → 三轮同步 → 接口口径 vs 库内唯一单集对账 |
| `identity-driver.mjs` | T2 身份复用：无期数 + reguid/换音频场景的修复前后对照（核对以库内只读查询为准；接口列表有 5 分钟进程内缓存） |
| `rss-server.mjs` 附加 | `advance` 支持 `reguid`（标识变更代次）；场景可设 `titleStyle: "plain"`（无期数标题）与生成模式条目自带稳定单集链接 |
| `browse-baseline.mjs` | AC4 浏览基线：5 个可见终点 × 冷开/回访 ≥20 次，中位/P95/最大/失败分母 + 同期接口耗时 |
| `throughput-watch.mjs` | 同期观察：episodes 行数增速、RSS 抓取进度、业务接口耗时采样 |
| `advance-load.mjs` | 负载推进：674 档「数千新增/上万更新」的 daily/history 两档 |
| `run-t1.sh` | 编排入口（见下） |

## 环境前提

- 本机 Mac mini M2 / 16GB；生产栈可同时运行，但本设施全部使用独立端口
  （RSS 18730 / 后端 18190 / 前端 13190）与独立 DB，只绑 127.0.0.1。
- Node ≥ 20（原生 fetch/FormData）；Go（后端构建）；sqlite3 CLI。
- 浏览器探针用 playwright-core：`NODE_PATH=/tmp/persona-580-harness/node_modules`，
  chromium headless shell 见 `PERSONA_CHROMIUM`（如
  `~/Library/Caches/ms-playwright/chromium_headless_shell-1255/chrome-headless-shell-mac64/chrome-headless-shell`）。
- 私有产物目录（不入库）：`~/.local/share/magicpodcast/sync-598/`，内含
  `dbs/`（冻结快照与派生库，**含真实个人数据，只在受控目录**）、`scenarios/`、`results/`、`stack/`。

## 一次性初始化

```bash
S=scripts/sync598
D=~/.local/share/magicpodcast/sync-598
mkdir -p "$D/dbs" "$D/scenarios"

# 1) 场景（合成数据；规模对照 #598 调查数字）
node $S/make-scenarios.mjs --out-dir "$D/scenarios"

# 2) 空库 schema 模板（复用 data-profile 的迁移管线）
scripts/data-profile.sh --home /tmp/sync598-profile use fixture empty
kill $(python3 -c "import json;print(json.load(open('/tmp/sync598-profile/state.json'))['pid'])")
cp /tmp/sync598-profile/fixtures/*/magicpodcast.db "$D/dbs/schema-template.sqlite"
chmod 644 "$D/dbs/schema-template.sqlite"
rm -rf /tmp/sync598-profile

# 3) 生产冻结快照 + 负载库（生产库只读）
$S/prepare-fixture.sh snapshot --out "$D/dbs/base.sqlite"
$S/prepare-fixture.sh derive-load --base "$D/dbs/base.sqlite" --out "$D/dbs/load.sqlite" \
  --scenario "$D/scenarios/load-lib.json" --rss-base http://127.0.0.1:18730
```

## 演练（T1 验收步骤）

```bash
$S/run-t1.sh counting    # AC2：8,541 = 7,941 + 600 对账；三轮同步不虚增
$S/run-t1.sh import      # AC1：33 档 32+1 导入；第 33 档源受限→失败→重试补齐
$S/run-t1.sh interrupt   # AC1：首批导入中断（杀后端）
$S/run-t1.sh resume      # AC1：重启后续跑（retry 未处理项）
$S/run-t1.sh backfill    # AC1：集中补录 6,670 集 + 同期浏览采样（history 档）
$S/run-t1.sh daily       # 日常增量轮（换址/修订/新增）
$S/run-t1.sh verify      # 逐档核对：库内唯一单集 vs 声明集数 vs 接口计数
$S/run-t1.sh load-idle   # AC3/AC4：空闲档浏览基线
$S/run-t1.sh load-daily  # 日常更新负载下的浏览基线
$S/run-t1.sh load-history# 持续历史写入负载下的浏览基线
$S/run-t1.sh load-after  # 结束后浏览基线
```

结果全部落在 `$D/results/`（JSON/JSONL）。演练之间独立可重跑；
`run-t1.sh` 负责隔离栈的启停与端口清理。

## 清理

```bash
$S/stack.sh down --home ~/.local/share/magicpodcast/sync-598/stack
rm -rf ~/.local/share/magicpodcast/sync-598/stack        # 栈与日志
rm -f  ~/.local/share/magicpodcast/sync-598/dbs/{counting,import33,empty}.sqlite*
# base.sqlite / load.sqlite 是跨票共用的冻结快照，保留；彻底清理则一并删除。
```

## 与生产环境的既定偏差（不影响旧/新版对照）

- 隔离配置关闭 email/LLM/Processing/定时调度器；`xyz_api` 指向回环 discard；
  `podcast_index.path` 置空（5GB 本地库不复制，导入不含 PodcastIndex 补全）。
- 同步只由驱动器显式触发（`MAGICPODCAST_DISABLE_SCHEDULER=1`）。
- 前端直连 `next start`（生产为 nginx 回环入口）：旧/新版基线用同一入口，对照有效；
  绝对值与生产入口存在静态资源层差异。
- 生产栈自身仍在运行并占用部分 CPU/IO；各轮报告记录采样窗口内机器负载说明。

## 安全边界

- 源库一律 `file:...?mode=ro`；隔离后端从不指向生产 DB 路径。
- 全部网络流量只到 127.0.0.1；不触发生产同步、合并或部署。
- 工单只贴脱敏汇总（时序、计数、状态）；含个人数据的库与清单留在受控目录。

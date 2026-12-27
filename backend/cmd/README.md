# 后端命令入口

最后更新：2026-09-05

本目录保存后端服务和维护命令。除 `api` 外，多数命令会直接读取或改写 SQLite 数据库，执行前需要先确认数据库路径和备份状态。

## 当前常用入口

| 目录 | 用途 | 备注 |
| --- | --- | --- |
| `api` | 启动后端 API 服务 | 推荐通过根目录 `scripts/start.sh`、`scripts/restart.sh` 启动 |
| `benchmark` | 对本地 API 做性能压测 | 用于建立和复查性能基线 |
| `add_indexes` | 为主数据库应用性能索引和搜索 FTS 表 | 默认数据库为 `data/magicpodcast.db`，也可传入数据库路径 |
| `podcastindex_dataset` | PodcastIndex 外部 SQLite 数据集的 staging、验收、原子切换和回滚 | 只操作外部候选库；下载、校验和切换均需显式路径 |
| `data-profile` | 本地 Fixture/Snapshot 状态、校验和受控后端切换 | 推荐使用根目录 `scripts/data-profile.sh` |

## 需要人工确认后再运行

| 目录 | 风险 | 建议 |
| --- | --- | --- |
| `migrate` | 在已验证备份副本执行影子迁移，或消费通过的 Migration Report 应用版本化迁移 | `--preflight` 生成 Migration Report；`--apply` 由根脚本在共享维护窗口内调用，必须提供确认字符串、原备份和未漂移报告 |
| `maint/init_db` | 只初始化完全空白的 SQLite | 发现任何既有业务 schema 即拒绝；已有库只能走生产迁移 Runner |
| `maint/backfill_original_links` | 历史单集原节目缺链回填：默认 dry-run 零写入；`--apply --confirm` 才写入指定库，且只写当前为空、严格解析命中的记录，绝不覆盖已有非空链接 | 复用 `internal/originallink` 统一解析入口。本地验证先对 Fixture/Snapshot 或临时库执行 dry-run；生产回填需单独授权、验证过的备份和停写窗口 |
| `maint/rebuild_episode_people` | 默认只读预览已有的人物候选和人工确认；指定单集清单调用同一人物准备流程重建 | `--db` 必填；写入须显式 `--apply --episodes --confirm`、备份和 Runtime/产物路径。先在隔离副本验证，生产需另行授权及停写；不自动迁移 |
| `maint/*` | 多数是历史数据修复、导入、检查或外部数据处理脚本，部分带本机文件路径，部分会删除或覆盖数据 | 已单独列入人审清单；保留源码，后续按真实维护需求决定保留、合并、归档或删除 |
| `snapshot-export` | 从生产 SQLite 创建一致、脱敏的只读传输包 | 生产读取和 Mac mini 操作需单独明确授权 |

## 执行原则

1. 先备份并验证真实数据库，再运行任何写入型命令。
2. 优先使用支持 dry-run 的命令查看影响范围。
3. 对生产或长期使用的数据执行维护命令前，先停止正在写入同一数据库的服务。
4. 普通 API 启动不得承担结构迁移；迁移失败时禁止启动服务。
5. 不确定用途的命令不直接删除，也不自动执行，统一放入 `docs/HUMAN_REVIEW_QUEUE.md`。

## 原节目链接的历史预览与撤销（#858）

在 `backend/` 下对隔离快照运行 `go run ./cmd/maint/backfill_original_links --db "$SNAPSHOT" --plan "$PLAN"`。首次使用新的清单路径。预览只读数据库，会查询公开目录并将进度写入清单。中断后沿用同一快照和清单继续。已完成清单不会重新联网，刷新候选要另选文件。未指定 `--plan` 时仍走原有的订阅源解析流程。

核对清单中的原值、归属、候选、证据与缺口，保存输出的 SHA256。分批操作沿用 `--db`、`--plan` 和 `--reviewed-sha256`，以 `--show` 限定单档播客。写入用 `--operation write`，撤销用 `--operation undo`，两者均须 `--apply`、命令帮助列出的确认串和独立备份。用 `--operation audit` 只读对账。清单旁的 `.changes.db` 记录实际变更，绑定数据库路径及清单摘要。演练和正式执行分开存放，不能共用变更记录。保留每批输出和备份，异常时暂停后续批次。生产发布与真实数据回补分别按 #867 核实授权。

## PodcastIndex 数据集安全流程

从仓库根目录执行 `go run ./backend/cmd/podcastindex_dataset ...`，或从 `backend/` 目录执行 `go run ./cmd/podcastindex_dataset ...`。完整顺序是：

1. `download` 将官方固定地址写入独立 staging，记录 HEAD 指纹和压缩包 SHA-256；默认直连，若经批准可通过 `--proxy` 显式指定验证器代理；
2. `validate` 在 staging 候选库上检查 gzip/tar、真实 SQLite Schema、`v_unique_podcasts`、URL/title/iTunes ID 查询和失败样本；
3. 只有 manifest 为 GO 且已确认服务停止时，才允许 `cutover`；
4. 服务重启、health/ready 和代表性查询由维护窗口执行；异常时用 `rollback` 恢复时间戳回滚副本。

该命令不会改写 MagicPodcast 主业务库，不会自动挑选替代 Feed，也不会让生产服务继承代理配置；代理只在命令显式传入 `--proxy` 时用于本次 staging/验证。


## 人物资料定向重建（#335）

从 `backend/` 执行只读预览：

```sh
go run ./cmd/maint/rebuild_episode_people --db /absolute/path/copy.db
```

可加 `--episodes 66314` 限定预览。默认仅盘点已有候选或人工确认的单集，不准备全库。
JSON 报告包含候选姓名、当前产物、各类人工确认数量及是否需重新准备；不输出转写正文。

仅在已授权写入、验证备份及停止并发写入后，对**明确目标库**执行：

```sh
go run ./cmd/maint/rebuild_episode_people \
  --db /absolute/path/copy.db --episodes 66314 \
  --apply --confirm REBUILD_SELECTED_EPISODE_PEOPLE \
  --backup /absolute/path/verified-backup.db \
  --artifacts /absolute/path/artifacts \
  --runtime-work-root /absolute/path/isolated-runtime \
  --python /absolute/path/sdk-python \
  --runtime-host /absolute/path/runtime_host.py
```

命令会校验备份文件的 SQLite 完整性，并比对备份与预览目标库的逻辑指纹；无关但健康的数据库也会被拒绝。备份对应本次目标数据及恢复演练仍按现有发布/备份流程验证，完整性和指纹检查都不等于恢复验证。
写入前要求当前 schema，不执行迁移。每集使用现有 PrepareCurrent、原始成功转写、公开资料与 Runtime，按既有 150 秒预算顺序执行；逐集输出前后名单、成功/失败，任何失败使命令非零退出，已成功单集不会被标为失败。
失败后可只选失败 ID 重试；取消后停止后续单集。人工决定按人物合同保留。本命令不重转写，不部署，不操作共享本地 Profile。

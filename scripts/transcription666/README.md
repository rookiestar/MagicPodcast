# transcription666 — 转写健壮性专项（#666–#677）隔离验证设施

为「转写健壮性优化」12 张实施票提供**可重复**的验证输入：冻结样本、隔离栈、
受控音频源与受控飞书替身。本目录只含验证设施；各票的产品修复在 `backend/`。

## 六类风险与样本映射

| 风险 | 场景（scenarios/baseline.json） | 旧版行为（基线已实证） |
|---|---|---|
| R1 类型标记缺失/误标 | `r1-ct-none` `r1-ct-generic` `r1-ct-cross` | 有效 MP3 因缺 Content-Type/通用类型/类型冲突被 `audio_content_type_invalid` 拒绝 |
| R2 无后缀链接被拒 | `r2-noext-final` `r2-noext-after-redirects` `r2-aac-not-bare` | 无后缀地址在入队即 `audio_format_unsupported`，一次 HTTP 都不发起 |
| R3 截短仍解码 | `r3-truncated-9.6s`（评审原始样本）`r3-truncated-m4a` `r3-long-half` | 30.024s 母带字节截到 32% 仍解码成功（实测 9.6s），旧版照常发布 |
| R4 坏缓存无限复用 | `r4-badcache-decodefail` `r4-retry-after-500` `r4-cancel-*` `r4-restart-*` | 校验一致但不可解码的坏文件被反复复用，重试不解 |
| R5 换址/换版复用 | `r5-url-change-same-content` `r5-url-change-diff-content` | 换址后同内容重复下载+重复上传，旧成果仍引用原文件 |
| R6 逐字稿排版 | `r6-standard` `r6-crlf` `r6-hours-fractional` `r6-missing-blank` `r6-single-digit-times` `r6-empty-segment` 等 | 缺空行把说话人行并进上一段正文；歧义/倒序以 `transcript_timeline_invalid` 拒绝并保留旧成果 |
| 入口 | `entry-done-manual` `entry-scheduled-focus` | Done 手动与 Focus 定时（cron + 预置就绪音频）均走同一套结果断言 |

负向样本（伪装网页/空文件/播放列表/无音轨/随机字节/未支持格式）与
正常对照（完整 MP3/M4A、VBR、短集、广告差、恰好一半边界、无时长标注）成对管理；
`kind: "control"` 与 `kind: "negative"` 标记用途，禁止用保留集调参。

## 组成

| 文件 | 作用 |
|---|---|
| `make-audio-fixtures.sh` | 生成正向音频母带与截短/边界变体（ffmpeg；运行时生成，不入库） |
| `testdata/audio/` | 提交的小型负向夹具（网页/空文件/播放列表/无音轨/随机字节/opus） |
| `testdata/transcripts/` | R6 逐字稿排版夹具（时间格式为真实飞书的两段式补零格式） |
| `audio-server.mjs` | 受控音频源：Content-Type 覆写、重定向链、字节截断、长度不符、慢速、限流/错误码；全请求留痕 JSONL |
| `lark-stub.mjs` | 受控 lark-cli 替身：drive/minutes/note/docs/whiteboard 全命令面，状态持久化 + 故障注入（含「已写入再失败」）；全调用留痕 JSONL。输出字段已逐一对齐 Go 侧解析器 |
| `seed-episodes.mjs` | 向隔离库播种受控播客/单集/triage 队列（id 990001/990100+，便于断言） |
| `stack666.sh` | 隔离栈：cast-db（data-profile 铸空库，迁移版本与代码一致）/ up / down / restart-backend / reset-db |
| `run-baseline.mjs` | 基线驱动器：逐场景播种 → 发起 → 等终态 → 汇集证据 → 与 expectOld 对照 |
| `inventory-artifacts.mjs` | 只读登记历史成果（快照库 + 成果目录核对哈希与缺失项） |

## 端口与环境

- 后端 18200 / 前端 13200 / 音频源 18740，全部仅绑 127.0.0.1；
  生产栈（18082/18089）、生产库、`.magicpodcast-releases/` 一律不碰。
- 私有产物：`~/.local/share/magicpodcast/transcription-666/`
  （`dbs/` 快照与夹具库、`home/` 隔离栈运行目录、`results/` 验收证据）。
- 音频地址使用 `http://audio666.local/...`（不带端口）：后端以
  `MAGICPODCAST_AUDIO_ISOLATION="resolve=audio666.local=93.184.216.34;dial=127.0.0.1:18740"`
  启动——解析仍按公网 IP 走全部安全检查（协议/凭据/端口/受限主机/解析目标），
  仅 TCP 实连改拨本机受控源。该开关只由隔离栈设置，生产部署不得配置。

## 一次完整基线

```bash
S=scripts/transcription666
D=~/.local/share/magicpodcast/transcription-666
# 1) 夹具（运行时生成到隔离目录）
./$S/make-audio-fixtures.sh "$D/home/fixtures"
cp $S/testdata/audio/* "$D/home/fixtures/"
# 2) 铸空库 + 起栈（首次）
./$S/stack666.sh cast-db --home "$D/home" --worktree . 
./$S/stack666.sh up --home "$D/home" --worktree . --db "$D/home/dbs/baseline.sqlite"
# 3) 基线（全部场景）
# reset-db 会同时清空 DB（含 -wal/-shm）与 artifacts/audio/lark 目录：
# 残留的 run-N 成果目录会让新库发布撞上 immutable 已存在。
./$S/stack666.sh reset-db "$D/home" "$D/home/dbs/baseline.sqlite"
node $S/run-baseline.mjs --worktree . --home "$D/home" \
  --db "$D/home/dbs/baseline.sqlite" --scenarios $S/scenarios/baseline.json
# 4) 历史成果只读登记（快照库另行 VACUUM INTO 冻结）
node $S/inventory-artifacts.mjs --snapshot "$D/dbs/production-snapshot-20261219.sqlite" \
  --artifact-root ~/.local/share/magicpodcast/processing/artifacts \
  --audio-root ~/.local/share/magicpodcast/processing/audio \
  --out "$D/results/inventory-20261219.json"
# 5) 收栈
./$S/stack666.sh down --home "$D/home"
```

## 证据口径

- 每次下载：`audio-server.jsonl`（路径/UA/字节数/结果）。
- 每次飞书操作：`lark-stub.jsonl`（argv/退出码/模式）+ `state.json`
  （已上传文件与已建妙记）。隔离栈的替身为本地回环进程，**真实远端写入为零**。
- 每次成果切换：`episode_artifact_sets` 行数与 `is_current` 迁移。
- 每场景终态：`episode_processing_runs`（状态/错误码/触发源/尝试数）+ 事件序列。
- 对照判定：`baseline-summary.json` 中 `outcome ∈ {match, mismatch, driver-error}`；
  `mismatch` 表示实测旧版行为与预期不符（实现认知偏差，需先查证再冻结）。

## 已知边界（诚实声明）

- 30 分钟智能纪要等待窗口按 ADR 0009 固定，不在基线驱动中等待跑完；
  `r6-resync-after-failure` 以「进入 waiting_external 且零新增上传」为准，随后主动取消。
  第 29 分钟重启/第 30 分钟超时由 #675 以真实时间（或明确标注的检查点模拟）单独覆盖。
- 音频夹具在运行时以 ffmpeg 生成：不同 ffmpeg 版本字节不同，
  冻结的是「生成参数 + 实测属性（时长/编码/流布局）+ 单次运行内的一致性断言」，
  不冻结跨环境字节哈希（提交的小型负向夹具除外，其 sha256 冻结）。
- `r4-cancel-midrun` 等依赖时序窗口的场景以慢速下载/挂起写放大的窗口保证确定性。
- 本机 shell 若导出了 `MAGICPODCAST_*` 变量（生产栈启动脚本常见），隔离栈启动前
  会被 `clear_inherited_magicpodcast_env` 清除，只保留 backend.env 显式声明——
  否则音频/成果会写进生产存储目录。

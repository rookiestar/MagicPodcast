# 远程生产发布

最后更新：2026-08-22

本方案解决“不在 Mac mini 局域网内也能安全发布”的问题。仓库负责发布逻辑；Mac mini 上的 Runner、GitHub Environment 审批人和生产目录仍需一次人工配置。本方案不会自动切换数据 Profile、执行数据库迁移或保存生产凭据。

同数据库结构的正式发布采用双版本切换。切换期间的访问监测、后台任务交接、旧静态资源和数据库维护见[生产发布不中断手册](runbooks/ROLLING_PRODUCTION_RELEASE.md)。

## 发布链路

```text
main 上的固定 SHA
    ↓
GitHub CI 全部通过
    ↓
production Environment 人工批准
    ↓
Mac mini self-hosted Runner
    ↓
固定生产目录校验干净 → fetch main → checkout 固定 SHA
    ↓
共享生产维护窗口（发布锁 + supervisor maintenance 状态）
    ↓
release.sh --dry-run → restart.sh --prod
    ↓
/health 校验 release_id / frontend_build_id / build_mode / data_profile
```

Actions 的临时工作目录只用于拿到工作流脚本，不能承载生产数据库或运行服务。真正的发布由 `scripts/production-deploy.sh` 在固定生产目录中执行。

## 已落地的仓库能力

- `.github/workflows/ci.yml`：PR 和 `main` 合并后的 Go/前端检查。带 `production-release` 标签的 PR 合并后自动送审。
- `.github/workflows/production-deploy.yml`：默认固化触发时选中的 `main` 提交，也可填写历史 `main` 的完整 40 位 SHA。确认该 SHA 的主分支 CI 成功后进入生产审批，部署和自动观察显示在同一条记录里。
- `.github/workflows/production-rollback.yml`：单独的人工审批回退入口。
- `scripts/production-deploy.sh`：校验生产目录、拒绝脏工作树、持有共享维护锁、固定 SHA、强制 `production` Profile，并在失败时恢复代码目录。
- `scripts/release.sh`：直接生产发布/回退也进入同一维护协议；发布和回退健康门禁同时要求 `build_mode=release`。
- `scripts/production-maintenance.sh`：以 `/tmp/magicpodcast-production-deploy.lock`（可由环境变量覆盖）作为原子维护标记，记录 owner PID、进程启动时间、开始时间、操作和 heartbeat，并在 owner 失效且超时后安全回收 stale 锁。
- `scripts/service-supervisor.sh`：维护窗口内只记录 `state=maintenance`，不探测、不停启服务；健康校验完成后发布器才释放锁。

## Mac mini 一次性配置

### 1. 注册 Runner

在 GitHub 仓库 `Settings → Actions → Runners → New self-hosted runner` 中，按页面针对 macOS 给出的命令注册 Runner。建议使用专用、低权限的本机用户，不要让生产 Runner 接收 `pull_request` 工作流。

为 Runner 增加自定义标签：

```text
magicpodcast-production
```

工作流还会匹配 GitHub 默认的 `self-hosted` 和 `macos` 标签。

### 2. 准备固定生产目录

当前生产目录约定为：

```text
/Users/rookiestar/VSCode/Projects/MagicPodcast
```

如果实际路径不同，只修改 GitHub Environment 变量，不要把路径写进工作流。Runner 服务用户需要：

- 能读取该目录并执行 `scripts/*.sh`；
- 能通过 `origin` 只读拉取 `main` 的 Git 对象；
- 对数据库、`.env`、备份、日志和发布目录保持现有权限；
- 生产目录没有未提交的代码修改或非忽略的临时文件。

启用飞书转写时，在 Mac mini 安装 FFmpeg（Homebrew 的 `ffmpeg` 包），用服务账户确认 `ffmpeg -version` 和 `ffprobe -version` 均正常。服务运行环境包含 `/opt/homebrew/bin` 和 `/usr/local/bin`。每集上传前会解码测量真实音频时长。原始文件最多 6 GiB，超过 6 小时或 6 GB 的音频按段串行上传，在原文件之外还需留出一段临时音频的空间。相邻段共享约 15 秒，飞书可能对重叠部分重复计量。保留整集原文件用于回听，飞书中的分段文件无法单独还原原文件。

首次接入前在 Mac mini 只做检查：

```bash
cd /Users/rookiestar/VSCode/Projects/MagicPodcast
git status --short --untracked-files=all
git remote -v
git fetch --no-tags origin main
test -x scripts/release.sh
test -x scripts/restart.sh
```

若 `git status` 有输出，先人工确认，不要用 `reset --hard` 或清理命令覆盖生产文件。

### 3. 配置 GitHub Environment

创建 Environment：`production`。

Required reviewers 至少配置一名负责人，并开启部署分支限制，仅允许 `main`。添加非敏感变量：

```text
MAGICPODCAST_PRODUCTION_DIR=/Users/rookiestar/VSCode/Projects/MagicPodcast
```

不要把 SSH 私钥、`.env`、数据库路径中的凭据、Cloudflare 凭据或恢复材料写入仓库、Issue、Workflow 或日志。GitHub Actions 只申请 `contents: read` / `actions: read`；生产目录的 Git 读取权限由 Runner 用户自己的 SSH/凭据配置提供。

### 4. 加固 main

必须在分支保护中要求 `CI / Backend tests` 和 `CI / Frontend checks`、要求分支与最新 `main` 保持同步（`required_status_checks.strict=true`），禁止直接推送，并要求生产发布必须走 `production` Environment 审批。合并前应重新读取该服务端配置；无法读取、关闭严格同步或缺少必需检查时不得合并。Self-hosted Runner 不应被 PR 工作流复用。

## 日常发布

1. 需要独立发布的 PR 在合并前加上 `production-release` 标签。首次使用时在 GitHub 仓库创建该标签。合并到 `main` 后，两项必需检查通过即自动请求生产审批，固定到该 PR 的合并提交。通常可以把纯文档、测试或无需立即生效的脚本改动留到下一次应用发布。
2. 已合并未送审、CI 重跑、需要一次发布多个已合并改动或发布历史版本时，用 `Actions → Production deploy → Run workflow`。选择 `main`，留空即固定到触发时的 `main` 提交，也可以填写目标的完整 40 位 SHA。通过同一审批可发布该提交包含的所有改动。
3. 在预检摘要核对完整 SHA 和对应 CI，再批准 `production` 任务。GitHub 会依次处理已进入队列的发布及回退。
4. Runner 自动执行固定 SHA 校验、构建、切换和首轮健康校验，之后运行独立的观察任务。部署和观察结果都在同一条发布记录里。
5. 发布期间不要手动 `bootout` supervisor；检查 `logs/supervisor.status` 可看到 `state=maintenance` 及 owner 信息。
6. 以 `/health` 为发布证据，必须同时看到：

```text
status=ok
release_id=目标发布
frontend_build_id=当前前端构建
build_mode=release
data_profile=production
```

同一次发布里的 **Post-deploy observation** 在部署任务退出并完成 Runner 清理后才开始。部署退出前记录后端监听进程的 PID、启动时间和版本，在 Mac mini 本地按发布和尝试次数交接记录。观察重跑会读取原部署的记录，部署和观察必须由同一个 Runner 执行。诊断文件仍可从发布页面下载。

生产发布完成后自动观察 30 秒。从第 0 秒到第 30 秒每 3 秒检查一次后端就绪、Nginx 就绪、实际查询和 Discovery 页面，共 11 轮、44 次请求。

发布切换后记录观察基线时，后端就绪请求每次最多等待 5 秒，遇到超时、短暂连接错误或暂未就绪的响应时最多请求 3 次，间隔 1 秒。期间始终核对最初记录的后端进程。版本不匹配、后端进程更换或持续无法就绪都视为基线记录失败，并在发布日志注明原因。

进程更换、版本与发布记录不符，或任意一次请求失败，都会让观察任务标记失败并记录发生时间。如果观察开始前两个就绪接口都已确认服务切到了更新的版本，本次观察会记录「已被后续发布取代，未完成验收」，观察任务返回失败状态，部署任务保留原结果。值班时等观察任务也通过，再确认本次发布完成。

生产前端构建会将静态资源放在 `/__magicpodcast/releases/<release-id>/_next/static/` 命名空间下，并由 Nginx 对该版本化路径做长期缓存。这样即使 Turbopack 复用 chunk 文件名，浏览器和代理也不会复用旧发布的 bundle；发布验证会检查 HTML 中的静态资源引用都带有当前 release ID。Mac mini 的实际 Nginx 配置位于 `/opt/homebrew/etc/nginx/servers/magicpodcast.conf`，修改后必须先执行 `nginx -t` 再 reload。

发布脚本不会执行数据库迁移，也不会把 fixture/snapshot 自动切成 production 以外的 Profile。迁移仍按 [迁移指南](migration/MIGRATION_GUIDE.md) 单独审批和执行。

拿到发布 run ID 后立即执行 `scripts/production-wait-approval.sh <run-id>`，每 10 秒只读检查一次，最长约 15 分钟。已结束或超时先核对原任务，不重复派发。脚本不会批准发布。按第 3 步核对完整 SHA、主分支 CI、审批权限和本次授权后及时处理。

生产机从 `~/Library/Caches/MagicPodcast/actions` 读取固定版本的官方诊断上传工具。每次校验压缩包，缺失或损坏时重新下载，校验失败会在部署前停止。升级时同步核对 `scripts/production-upload-tool.sh` 的上游提交和压缩包摘要。仍上传原诊断文件，保留 7 天；上传失败单独报告。

若目标 SHA 的 CI 仍在排队或执行，预检会在 180 秒内每 5 秒重查一次；CI 已失败时立即终止，超过时限仍未成功也不会进入生产 Runner。发布日志会输出后端构建、前端构建、产物校验、切换与健康检查的分段耗时。默认开启 `parallel_build`，可在手动派发时取消，恢复串行。两端都成功、版本化静态资源与产物校验通过后才切换。滚动发布仅复制当前运行版本的 TypeScript 增量信息，缺失时完整构建。新版独立生成页面、脚本与资源路径，禁止复用旧包。隔离的同平台预构建需另外验证准备产物、发布版本和运行环境一致性。

## 回退

发现发布异常时，先停止重复发布，进入 `Actions → Production rollback`，审批后由 Runner 执行：

```text
检查两个生产入口
release.sh --dry-run
切回上一组前后端版本
确认回退版本已就绪
恢复生产目录到上一发布 SHA
继续探测 60 秒并保存结果
```

回退和发布共用切换探针。探针对两个生产入口取样，覆盖回退前、切换期间和回退成功后 60 秒，并检查切换前页面引用的资源。任一次探测请求失败都会让回退工作流失败。探测结果保存在发布诊断附件的 `cutover.json`。

`source-state.env` 从第一次受控发布开始记录代码 SHA。此前已有的生产版本没有这份代码状态，首次接入前如需回退，仍使用 Mac mini 上既有的 `./scripts/release.sh --rollback`，并按 [发布清单](RELEASE_CHECKLIST.md) 人工核对代码和 schema。

发布失败时，现有 `release.sh` 会在维护窗口内优先自动恢复上一对前后端产物并完成健康校验；包装脚本随后恢复生产代码目录，最后才释放维护锁。若代码目录恢复失败，下一次发布前必须先人工检查 `git status` 和当前服务健康状态。

## 安全边界

- 首次请求审批可由人工发起，或由已合并的带标签 PR 在主分支检查通过后发起。两种方式都必须经过同一个生产审批。
- 固定到触发时选中的 `main` SHA 或用户明确输入的历史 `main` SHA；预检后不再跟随“最新 main”漂移。
- Environment 审批和并发锁防止未经确认的重叠发布。
- CI、发布和回退都不写真实数据库；启动时强制 `data_profile=production`，避免误用本地 Profile。
- 所有发布动作最终以本机 `/health` 和前端 HTTP 响应为准，不把“Runner 命令成功”当作生产已发布。

## 尚需人工完成

本仓库无法替代以下一次性外部配置：Runner 注册与开机自启、生产 Environment 审批人、main 分支保护、Runner 用户的 Git 只读凭据，以及 Mac mini 上现有服务与备份配置的复核。

## 发布脚本回归与失败诊断

`bash scripts/check-release-scripts.sh` 在临时资源中运行发布维护与可靠性测试，要求 Node、SQLite CLI、Git、lsof 和 Python 3。CI 在托管 Linux Runner 执行该入口；脚本失败同时阻断现有 Frontend checks 汇总，前后端原有检查不变。平台与测试结果均显式输出，本地或容器通过不替代真实 GitHub CI。

发布失败时，在回退可能覆盖日志前，采集阶段、目标版本、健康字段匹配与已知错误类别。只输出白名单事实，不上传原始日志、环境、数据库、配置或业务正文。无法归类的日志明确标记 `unclassified`，不能据此断言根因已知。采集缺失、超时和截断单独记录；采集或上传失败不会阻止恢复，也不会把失败发布改为成功。

Actions 的部署／回退任务先将诊断 JSON 写入生产目录的 `.magicpodcast-releases/diagnostics/actions-<run>-<attempt>`，再上传保留 7 天的远端产物；本地副本不位于 Runner 临时目录，上传失败或任务结束后仍可核查。本地证据沿用运维文件的人工保留管理，不由上传步骤删除。手动入口默认保存在 release root 的 `diagnostics` 子目录；可通过 `MAGICPODCAST_DIAGNOSTICS_DIR` 指定本次诊断目录。单次目录最多 16 份固定字段摘要，总量低于 2 MiB；每次采集的子进程总预算低于 10 秒。强制结束进程后不保证上传成功，须检查已有本地证据。普通发布回退与迁移后的恢复不同：已提交 schema 的激活失败只停服并保留恢复窗口，不启动旧 schema 的应用。

## Runner 心跳证据

排查发布工具下载慢时，手动运行 `Production runner heartbeat` 并勾选 `probe_downloads`。它会从生产 Runner 直接对 GitHub 下载地址做两轮计时，在日志中列出连接、首字节和总耗时。探测只读取公开工具包，定时心跳继续只报告 Runner 是否能接单。

健康工作流通过 `scripts/production-runner-health.mjs` 读取现有 Actions 只读数据。75 分钟是待核查阈值，不是离线证明：

- `recent_execution`：同一生产 Runner 的心跳任务近期成功，仅证明当时执行过工作。
- `queued`／`executing`：任务已创建、等待或执行中；持续超过阈值仍报告异常。
- `scheduling_delay`：Runner API 直接显示在线，但没有近期心跳完成；单列调度证据，不报告离线。
- `offline`：Runner API 直接显示离线。
- `heartbeat_failed`：最新心跳明确失败。
- `unknown`：API 不可用、权限不足且缺少新鲜执行证据、身份冲突或时间数据无效。

默认身份仅使用 `actions: read` / `contents: read`，读不到 Runner API 时保留未知。摘要的 `latest_age_minutes` 展示最新任务创建至检查的分钟数；`api_errors` 分别保留心跳列表、任务和 Runner 查询的安全错误类别及 HTTP 状态码，区分权限不足、认证失败、限流、服务端错误、超时及无效响应，不输出原始响应、请求头或凭据。

Runner 列表接口要求仓库 `Administration: read`，workflow 自带的 `GITHUB_TOKEN` 无法提供该权限。若维护者明确批准独立的只读凭据，可在仓库 Actions secret `PRODUCTION_RUNNER_READ_TOKEN` 中配置仅限本仓库、仅含 `Administration: read`（及 GitHub 自动授予的 Metadata 读取）的 fine-grained PAT。此凭据只供 Runner 状态查询；心跳列表、任务查询及 checkout 继续使用默认身份。不配置时沿用默认身份，权限不足且没有新鲜证据仍报告未知并失败；增加 secret 是独立授权操作，本地代码或测试通过不代表已配置。接口权限要求见 [GitHub 官方文档](https://docs.github.com/en/rest/actions/self-hosted-runners#list-self-hosted-runners-for-a-repository)。

心跳每小时第 17、47 分钟触发，检查在第 27、57 分钟触发，避开整点并留出 10 分钟间隔；这是降低碰撞和延迟的安排，不保证 GitHub 定时任务准时创建。75 分钟阈值保持不变。所有分类都将应用健康标记为 `not_checked`，不得替代 `/health`、`/ready` 或生产验收。离线、失败、过期排队或未知返回非零退出码；可解释的短期排队、执行及调度证据在摘要中展示。原有 Actions 通知渠道不变，不自动重启服务或重发工作流。

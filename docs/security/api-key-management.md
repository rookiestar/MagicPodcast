# API Key 管理与密钥注入规范 · 2026-12-19

适用范围：OpenAI 赠额密钥（grant）、LLM 摘要密钥（DeepSeek）。飞书/lark 凭证、SSH、GitHub token 等走各自渠道，不在本文范围。

## 原则

1. **密钥永不进 git**：不进任何被提交的文件（含 `.env`、config、脚本、测试夹具、工单、文档）。
2. **密钥只经运行时环境变量进入后端进程**；不进前端、不进 GitHub Actions（工作流一律不引用密钥 secret）、不进日志、不进发布产物。
3. **生产与开发用不同密钥**；不同密钥互不混用文件。
4. 泄露应急：先在服务商控制台吊销，再排查路径，最后恢复服务。

## 密钥清单与存放位置（Mac mini）

| 密钥 | 后端读取方式 | 存放位置 | 权限 |
|---|---|---|---|
| LLM 摘要（DeepSeek，生产） | 环境变量 `MAGICPODCAST_LLM_API_KEY`（viper 覆盖 `llm.api_key`） | `~/.config/magicpodcast/llm-api-key` | 0600 |
| LLM 摘要（开发/隔离栈） | 同上，但栈启动时设 `MAGICPODCAST_API_KEY_FILE=<开发密钥文件>` | `~/.config/magicpodcast/llm-api-key.dev`（自建） | 0600 |
| OpenAI 赠额（试点，当前休眠） | 环境变量 `MAGICPODCAST_GRANT_API_KEY` 优先；未设置时后端直接读 `~/.config/magicpodcast/grant-api-key`（`backend/internal/airouting/live.go`） | `~/.config/magicpodcast/grant-api-key` | 0600 |

配套变量（仅启用 OpenAI 试点时需要，通过受保护的服务环境提供，见 `scripts/ai-admin/README.md`）：`MAGICPODCAST_GRANT_ORG`、`MAGICPODCAST_GRANT_PROJECT`、`MAGICPODCAST_GRANT_ADMIN_TOKEN`。

## 注入链

- 普通启动：`scripts/start.sh` → source `scripts/load-api-keys.sh` → 导出 `MAGICPODCAST_LLM_API_KEY` → screen/nohup 拉起 `backend/api`。
- 滚动发布与 supervisor 恢复：`rolling-production.mjs` 的 `startPair()` 在 spawn `backend.api` 前经 `backendEnvWithApiKey()` 直接读取密钥文件注入（bash 加载器的导出无法从子进程传回 Node 父进程，故在 Node 侧统一加载；前端进程不注入）。
- 生产构建清除继承的摘要凭据。非滚动生产启动由 `scripts/start.sh` 在启动后端时读取文件。
- launchd 启动（`production-startup.sh`）收敛到 supervisor/上述链路。
- `MAGICPODCAST_SKIP_DOTENV=1` 的隔离栈：自行 `export MAGICPODCAST_LLM_API_KEY=$(cat "$MAGICPODCAST_API_KEY_FILE")` 或 source 加载器后指定 dev 文件。

生产启动、切换、回滚和自动恢复只使用固定的生产文件，忽略继承的密钥及路径覆盖。开发和隔离环境保留显式导出优先。生产文件须归当前用户所有，为普通文件、0400/0600、≤4096 字节、无内部空白；不满足则拒绝加载并继续启动（密钥视为未配置）。

## 提交前与 CI 密钥扫描

- 特征库：`scripts/security/patterns.txt`；豁免表：`scripts/security/allowlist.txt`（只许测试假密钥，须注明原因与日期）。
- 提交前：仓库已设 `core.hooksPath=.githooks`，`.githooks/pre-commit` 调 `scan-secrets.sh --staged`（只扫新增行）。其他 worktree 需各自执行一次 `git config core.hooksPath .githooks`。
- CI：`.github/workflows/secret-scan.yml` 在 push/PR 上跑 `scan-secrets.sh --tree`（扫当前树全部跟踪+未忽略文件）。**注意 CI 只扫提交树，不扫历史**；历史清理另行决定。
- 手动核查：`bash scripts/security/scan-secrets.sh --tree`。
- 输出全部脱敏：仅格式前缀 + 长度 + sha256 指纹前 8 位，可安全粘贴到工单。
- 紧急绕过：`MAGICPODCAST_SKIP_SECRET_SCAN=1`（须在提交说明写明原因）。

## 已知历史暴露（已处置）

- `backend/configs/config.yaml` 曾于 2026-01-28 至 01-29 携带真实 SiliconFlow 密钥进入提交（指纹 `5a5d064c`，提交 `69975adb`→`033f4a44`），虽已从最新版本移除，仍永久存在于公开仓库历史（可达 origin/main）。**2026-12-19 仓库所有者批准：该密钥直接弃用不再使用，不重写历史**；控制台吊销由所有者执行。吊销后历史残留无风险。
- 该仓库 Secret scanning、Push Protection、Validity checks 当前均为 disabled（2026-12-19 核对）。建议在 GitHub → Settings → Code security 开启 Secret scanning 与 Push protection（历史中的密钥可在开启后转为告警处置）。

## 轮换流程（换 Key）

1. 服务商控制台签发新密钥（生产、开发分别一把）。
2. `save-key.command` 同款流程写入对应文件（生产 `llm-api-key`，开发 `llm-api-key.dev`），或 `install -m 600 /dev/stdin ~/.config/magicpodcast/llm-api-key`。
3. 重启后端（滚动发布或 `scripts/restart.sh --prod`）；核对应用正常出报告。
4. 吊销旧密钥；更新本表指纹记录。

## 指纹台账（sha256 前 8 位，非密钥本体）

| 指纹 | 密钥 | 状态 |
|---|---|---|
| `5a5d064c` | SiliconFlow（历史泄露） | 已于 2026-01-29 移出文件，待吊销/历史清理 |
| `f70fa7bf` | DeepSeek（历史密钥，已失效） | 2026-12-19 迁出 config.yaml → `llm-api-key` |
| OpenAI 赠额 | 仅存于 `grant-api-key` 文件 | 用户已吊销旧 Key；换新后按轮换流程登记指纹 |

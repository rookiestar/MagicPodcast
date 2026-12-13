# 生产发布不中断手册

## 为什么调整

2026 年 12 月 13 日生产发布先停止旧前端，再启动新前端。Mac mini 的 Nginx 在 08:59:16、08:59:19、08:59:22 连接前端失败，正式入口的 `/ready` 返回 502，08:59:25 恢复。单独请求上一个版本独有的 JS 时，缓存未命中返回了 404。两个问题需要分别验收。

## 已实现的准备工作

- 远程发布取样 `/ready`、Discovery 和查询接口，结束后检查切换前打开的页面所引用的 JS。GitHub 摘要展示失败次数，`cutover.json` 保留失败时间和路径。
- 配置静态资源归档目录后，发布在停服务或移动构建产物前保存新旧两个版本的静态文件，按版本号提供。归档失败时停止本次切换。重复归档同一版本保留原文件内容。
- 隔离环境可以对已经启动的两套前后端执行切换。切换控制器核对前后端版本、数据库版本、查询接口和实际静态文件，再原子更新本机代理的目标。Nginx 无需在每次切换时重载。切换后验证失败时恢复旧路由，旧进程继续处理已有连接。该命令只接受 `fixture` 或 `snapshot`，使用独立入口和配置。

## 启用静态资源归档

1. 选择独立的绝对目录，设置 GitHub `production` 环境变量 `MAGICPODCAST_RELEASE_ASSETS_DIR` 为该目录。目录必须允许 Nginx 读取，发布账户负责写入。
2. 在调整 Nginx 前，用仓库里的 `node scripts/retain-release-assets.mjs <归档目录> <发布版本号> <前端构建目录>` 保存当前版本及上一版本。当前构建目录为 `frontend/.next`。上一版本目录查 `.magicpodcast-releases/previous.env` 的 `artifact_dir`，构建位于其中的 `frontend.next`。
3. 将生产站点的版本化静态资源路由改为从归档目录直接读取。先用 Nginx 的配置检查，再平滑重载。以下示例中的 `/srv/magicpodcast-assets` 需替换成所选归档目录。

   ```nginx
   location ~ ^/__magicpodcast/releases/(?<mp_release>[A-Za-z0-9_-]+)/_next/static/(?<mp_asset>.+)$ {
       alias /srv/magicpodcast-assets/$mp_release/_next/static/$mp_asset;
       add_header Cache-Control "public, max-age=31536000, immutable";
   }
   ```

4. 从正式入口请求新旧页面引用的 JS 和 CSS。为旧资源使用此前未请求过的查询参数，确认文件能从源站读取。归档回收单独处理，保留仍可能被打开的页面引用的版本。

## 在隔离环境演练双版本切换

准备两个使用相同数据库结构的隔离数据实例。每套实例包含各自的前端和后端，前端的 `BACKEND_URL` 指向同套后端。为两套构建分别设置发布版本和静态资源前缀。

隔离 Nginx 的前端和后端 upstream 分别指向本机发布代理的两个固定端口。首次配置代理时可平滑重载 Nginx。后续切换只改代理目标文件，不会关闭 Nginx 已复用的连接。隔离测试发现每次重载 Nginx 会偶发断开被复用的连接。

先写入初始目标并启动代理。端口示例需与隔离环境区分开。

```bash
printf '%s\n' '{"frontendPort":13001,"backendPort":18081}' > /tmp/magicpodcast-rehearsal/targets.json
go -C backend build -o /tmp/magicpodcast-rehearsal/release-proxy ./cmd/release-proxy
/tmp/magicpodcast-rehearsal/release-proxy \
  -targets /tmp/magicpodcast-rehearsal/targets.json -frontend-port 13000 -backend-port 18080
```

隔离 Nginx 指向这些稳定端口。版本化静态资源仍按上节从归档直接读取。

```nginx
upstream frontend { server 127.0.0.1:13000; keepalive 32; }
upstream backend { server 127.0.0.1:18080; keepalive 16; }
```

创建隔离配置后运行 `node scripts/switch-release-pair.mjs <配置文件>`。例如：

```json
{
  "profile": "fixture",
  "ingressPort": 18888,
  "targetFile": "/tmp/magicpodcast-rehearsal/targets.json",
  "previous": {
    "releaseId": "old-demo",
    "frontendBuildId": "build-old",
    "schemaVersion": 41,
    "frontendPort": 13001,
    "backendPort": 18081
  },
  "candidate": {
    "releaseId": "new-demo",
    "frontendBuildId": "build-new",
    "schemaVersion": 41,
    "frontendPort": 13002,
    "backendPort": 18082
  }
}
```

用 `node --test scripts/__tests__/rolling-release.test.mjs` 运行自动演练。有 Nginx 时会启动隔离的 Nginx、本机发布代理和四个模拟服务，覆盖候选未就绪、入口验证失败自动恢复、正常切换、旧资源和已有事件流。手工切回旧版时交换 `previous` 和 `candidate`，再次运行同一命令。

## 正式发布

通过 `Production deploy` 发布同数据库结构的版本。首次发布会在 Mac mini 上启动固定端口的本机代理，备份 Nginx 配置，并平滑重载 Nginx。此时两个入口仍指向旧版。旧 Nginx 进程处理完直接连接后，后续发布只更新代理目标，不再重载 Nginx。

两套前后端各自从对应的发布目录启动。新版通过就绪检查、查询、Discovery 和版本化资源校验后才接流。已有连接留给旧版，旧版的在途请求和工作流结束后才停止进程。新版只有在旧后端退出、取得独占锁后才启动定时任务、历史同步、Feed 检查和转写恢复。交接期间可读取页面和提交持久化转写任务，手动启动或修改工作流会收到可重试的提示。

发布、回退、supervisor 和状态检查共用 `rolling-targets.json`。旧版退出前如果切流验证失败或排空超时，会将新请求恢复到旧版。开始退出旧版后，supervisor 根据记录完成交接，避免把流量指向已经退出的进程。积累两个双版本发布后，可通过 `Production rollback` 启动上一版再切回。首次接入前的旧构建无法预热待命，可通过发布包含该业务版本的兼容提交恢复。

常规发布在候选版本构建和预热完成后开始取样，覆盖切换前、切换期间和切换成功后约 3 秒，检查生产本机入口和用户本机入口。回退和使用旧版发布脚本的历史发布从命令启动前取样到成功后 60 秒。任一次探测请求失败都令相应工作流失败，即使服务随后恢复。发布另有观察任务核对实际后端进程和版本，符合条件时每 3 秒检查一次，共 30 秒。验收同时检查旧页面资源和事件流。

数据库迁移与恢复仍使用独立维护窗口。预备构建写入备用后端端口，进入维护窗口后停止活动版本，确认所有服务端口空闲，再执行原有备份和版本校验流程。迁移后从经过验证的预备构建重新启用生产入口。

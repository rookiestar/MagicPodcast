# 生产发布不中断手册

## 为什么调整

2026 年 12 月 13 日生产发布先停止旧前端，再启动新前端。Mac mini 的 Nginx 在 08:59:16、08:59:19、08:59:22 连接前端失败，正式入口的 `/ready` 返回 502，08:59:25 恢复。单独请求上一个版本独有的 JS 时，缓存未命中返回了 404。两个问题需要分别验收。

## 已实现的准备工作

- 远程发布在启动部署脚本前、运行期间、完成后取样 `/ready`、Discovery 和查询接口，结束后检查切换前打开的页面所引用的 JS。GitHub 摘要展示失败次数，`cutover.json` 保留失败时间和路径。旧的停启流程仍允许完成并报告中断。现行的发布后观察仍独立运行。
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

## 接入生产前须完成的工作

1. 分离接收请求的后端与后台任务执行权。现有 API 启动会恢复转写和定时任务，路由初始化还会启动历史同步、Feed 检查及工作流调度。新进程预热时这些操作必须由单一所有者执行。验证切流后仍能取消正在运行的转写，恢复操作只接手已经失去原执行者的任务。
2. 让进程监督、发布和回退共用同一份当前版本和监听地址。切流验证失败时恢复入口和版本记录。旧进程等已有请求结束再退出。生产审批、维护锁和版本校验照常执行。
3. 从正式访问路径启动独立探针，从切换前一直覆盖到 60 秒观察结束，包括发布任务与观察任务的交接。要求页面、就绪接口及查询无 5xx、超时或连接中断；旧静态资源可读取；已有事件流完整；任务只执行一次。先演练同版本切换，再发布一个没有迁移或跨版本写入兼容问题的小改动。
4. 数据库变更继续在维护窗口执行。若要无中断迁移，先实现前后两版对 SQLite 结构和写入结果的兼容，再采用分阶段迁移。

生产入口当前仍使用原有发布机制。隔离演练通过是接入生产的前置证据，后台任务交接和正式访问路径的验收仍须完成。

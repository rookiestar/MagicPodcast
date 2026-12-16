# 管理页与手动校准

在「管理 → OpenAI 赠额」输入 MagicPodcast 管理口令，点「查看账本」，再点「手动校准」。可在另一个标签页打开[官方赠额明细](https://platform.openai.com/settings/organization/billing/credit-grants)，选对组织。只填写本期 Pro 赠额剩余美元和到期时间，勿合并购买余额。按表单标出的设备时区换算时间，若不确定就取消。首次录入前请复核金额与时区。

- 仅「保存校准」写入项目账本，无需登录 Mac mini、安装扩展、提供 OpenAI 密钥或交出浏览器登录状态。账单链接只供用户主动打开。管理页没有外部读取、自动续期或计费请求。
- 初始估算上限为余额扣除 $2 后与 $27 的较小值，最低为零。重复保存不能恢复已用金额。同一期只能维持或下调余额，不能改到期时间。到期后方可填新一期。错误下调不能通过重填调高，需另行核账。保存前先确认数值。
- 页面区分手填金额、估算预算与实际支出。手填记录不要求每 12 小时刷新。到期前 24 小时停止使用 API，并提前预留单次请求的 150 秒。续期后重新校准与确认，累计 $3 限额不重置。
- 展开「各入口累计用量与限制」查看新通道的统计，与旧订阅调用分开。「限制为仅订阅」只限制选中入口。「紧急停用 API」对整个专用账本生效，保留在途结算。刷新、重启、校准、换期均不解除停用。当前版本不提供强制解除或强制扣费入口。

## 单独启用试点

在 Mac mini 运行 scripts/ai-admin/save-key.command，隐藏输入项目密钥。后端优先使用 MAGICPODCAST_GRANT_API_KEY，未设置时读取当前服务用户的 ~/.config/magicpodcast/grant-api-key，仅接受私有普通文件。使用与订阅服务相同的 HTTPS 代理设置。密钥只用于 API。更换密钥后重启后端并重新确认。

校准后，在「通道控制」核对专属组织与项目、无其他消费及付费途径、关闭充值、项目和密钥各 $3 强制限额、Codex 限计划内。阅读并接受[平台限额存在生效延迟](https://developers.openai.com/api/docs/guides/spend-limits)的残余风险，再点「启用 $3 试点」。有任一项无法核实就保持关闭。确认属于管理员声明，不能证明平台实时余额。可先把暂不试用的入口限制为仅订阅。启用后四个入口按步骤预留，预算不足走同档订阅。发送结果未知时保留占用，避免重复调用。

## 服务配置

每个账本限一个专用项目。通过受保护的服务环境指定 MAGICPODCAST_GRANT_ORG、MAGICPODCAST_GRANT_PROJECT、MAGICPODCAST_GRANT_ADMIN_TOKEN。前两者是核对过的组织与项目，第三项是独立生成的随机管理口令，至少 24 位。不要复用 OpenAI 密钥。只使用 HTTPS 或本机回环访问。代理不得记录 X-MagicPodcast-Admin 请求头。数据库使用项目迁移流程，开发中的版本 42 未在生产应用。手动录入不需要 Node 读账程序，先前登录使用的本机独立资料不由应用清理。

## 隔离测试

使用项目对应的 Node 和测试依赖 Playwright。构建和启动前端时均设置 BACKEND_URL=http://127.0.0.1:18149。前端仅在回环监听。测试不会启动生产任务。可用 MP_ADMIN_TEST_PORT 指定测试前端端口，默认 3000。

```sh
export MP_GRANT_HARNESS="$(mktemp -d)/grant-harness"
(cd backend && go test -c -o "$MP_GRANT_HARNESS" ./internal/handlers)
(cd scripts/ai-admin && node --test browser.test.mjs)
```

浏览器检查保存与回读、拒绝上调、紧急停用、单入口限制及多种视口。单集助手使用临时 Go 服务、临时 SQLite 与模拟订阅结果。模型和速度从后台实际收到的参数生成。测试未连接真实账号，不能证明模型权限或真实费用。

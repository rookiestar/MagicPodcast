# 版本化封面浏览器缓存

[配置补丁](NGINX_VERSIONED_COVER_CACHE.patch)用于 Mac mini 上的 `magicpodcast.conf`。在 Nginx 的本地代理缓存命中时，以最终 HTTP 状态判定版本化封面的缓存指令。使用版本化 URL 的正常响应允许浏览器私有缓存，缺图和其他异常响应禁止缓存。Cloudflare 端仍在既有入口上执行认证。

先备份在用配置到 include 目录以外。用 `patch --dry-run` 核对版本，再安装补丁并执行 `nginx -t`、平滑重载。然后通过原入口核对 `/ready` 及页面上的图片。用相同浏览器会话确认首次传输、入口的 `X-Local-Cache: HIT`、回访时的图片显示与响应正文字节。认证后的备用路径另在已登录设备复核。

回退时恢复备份，执行 `nginx -t` 和平滑重载，并用同一组检查确认入口与图片正常。

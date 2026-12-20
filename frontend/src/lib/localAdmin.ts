// 本机回环管理入口（#732）：页面源为回环时，管理请求直连仅绑定
// 127.0.0.1 的本地监听，免除管理口令；远程来源保持口令流程。
// 安全锚点是「浏览器连接的目标是本机」这一物理事实——远程浏览器的
// 127.0.0.1 是它自己的机器，无法伪装成本服务的监听。

export const LOCAL_ADMIN_PORT = 18093;

export const localAdminBase = () => `http://127.0.0.1:${LOCAL_ADMIN_PORT}`;

export function isLoopbackOrigin(): boolean {
  if (typeof window === "undefined") return false;
  const host = window.location.hostname;
  return host === "localhost" || host === "127.0.0.1" || host === "[::1]";
}

// 非回环访问的口令保留窗口：切离页面后账本与口令在内存中保留
// 这么久，回来时无缝恢复；超窗全量清除。
export const RETENTION_GRACE_MS = 15 * 60 * 1000;

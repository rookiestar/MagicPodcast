import { vi } from "vitest";
import { fireEvent } from "@testing-library/react";
import type { Speed, EntryRow, Snapshot, UsageRow } from "./model";

// 管理页赠额区测试夹具：隔离数据，无真实请求。

export const TOKEN = "test-admin-token-0123456789abcdef";

// 同一轮读取和提交共用核对时间，默认账本始终在有效期内。
const observedAt = Date.now() - 60_000;
export const snapshot: Snapshot = {
  Observed: observedAt,
  Expires: observedAt + 12 * 86_400_000,
  Remaining: 24500000,
  Initial: 25000000,
  BudgetPercent: 90,
  Ceiling: 22500000,
  Available: 19849950,
  // 默认无待核账：对应「使用中」健康态；待核账场景在各自用例里显式设置。
  Pending: 0,
  Held: 0,
  Settled: 2250050,
  PilotUsed: 2228920,
  Manual: true,
  Derived: false,
  Warning: false,
  Frozen: false,
  Expired: false,
  Stale: false,
};

export const entries: EntryRow[] = [
  {
    Entry: "identity",
    Restricted: false,
    API: 3,
    Subscription: 0,
    Switched: 0,
    Cost: 332190,
    Pending: 190000,
  },
  {
    Entry: "episode",
    Restricted: false,
    API: 4,
    Subscription: 1,
    Switched: 1,
    Cost: 843660,
    Pending: 210000,
  },
  {
    Entry: "persona",
    Restricted: false,
    API: 2,
    Subscription: 1,
    Switched: 1,
    Cost: 421130,
    Pending: 0,
  },
  {
    Entry: "synthesis",
    Restricted: false,
    API: 3,
    Subscription: 1,
    Switched: 1,
    Cost: 653070,
    Pending: 0,
  },
];

export const speeds: Speed[] = [
  {
    Entry: "identity",
    Profile: "identity",
    Channel: "API",
    Fast: false,
    Actual: "Standard",
    Attempts: 3,
  },
  {
    Entry: "episode",
    Profile: "quick",
    Channel: "API",
    Fast: true,
    Actual: "Fast",
    Attempts: 1,
  },
  {
    Entry: "episode",
    Profile: "quick",
    Channel: "subscription",
    Fast: false,
    Actual: "unknown",
    Attempts: 2,
  },
  {
    Entry: "persona",
    Profile: "deep",
    Channel: "API",
    Fast: false,
    Actual: "unknown",
    Attempts: 1,
  },
];

// token 统计与方案 A 原型同量级：episode 126,840 / synthesis 84,320 /
// identity 41,280 / persona 无 API 调用（订阅通道）。
export const usage: UsageRow[] = [
  { Entry: "episode", Tokens: 126840, State: "full" },
  { Entry: "synthesis", Tokens: 84320, State: "partial" },
  { Entry: "identity", Tokens: 41280, State: "full" },
  { Entry: "persona", Tokens: 0, State: "none" },
];

export function grantPayload(overrides: Record<string, unknown> = {}) {
  return {
    configured: true,
    pilot: true,
    profiles: ["quick", "quick-fast", "identity", "synthesis"],
    speeds,
    stops: { Operator: false, Calibration: false },
    snapshot: snapshot,
    entries,
    usage,
    ...overrides,
  };
}

type Route = {
  match: (url: string, init: RequestInit | undefined) => boolean;
  respond: () => { status: number; body: unknown } | Promise<{ status: number; body: unknown }>;
};

export function fetchMock(routes: Route[]) {
  const calls: { url: string; init: RequestInit | undefined }[] = [];
  const impl = vi.fn(async (url: string, init?: RequestInit) => {
    calls.push({ url, init });
    const route = routes.find((r) => r.match(url, init));
    if (!route) throw new Error("no route matched: " + url);
    const result = await route.respond();
    return {
      ok: result.status >= 200 && result.status < 300,
      status: result.status,
      json: async () => result.body,
    };
  });
  return { impl, calls };
}

export const getRoute = (body: Record<string, unknown>, status = 200): Route => ({
  match: (url, init) =>
    url.endsWith("/admin/grant") && (init?.method ?? "GET") === "GET",
  respond: () => ({ status, body }),
});

export const calibrateRoute = (
  respond: () => { status: number; body: unknown },
): Route => ({
  match: (url, init) =>
    url.endsWith("/admin/grant/calibrate") && init?.method === "POST",
  respond,
});

export const approveRoute = (
  respond: () => { status: number; body: unknown },
): Route => ({
  match: (url, init) =>
    url.endsWith("/admin/grant/approve") && init?.method === "POST",
  respond,
});

export const stopRoute = (path = "/admin/grant/stop"): Route => ({
  match: (url, init) => url.endsWith(path) && init?.method === "POST",
  respond: () => ({ status: 200, body: { stopped: true } }),
});

// happy-dom 环境补齐：安全上下文与滚动 API。
export function installSecureContext() {
  Object.defineProperty(window, "isSecureContext", {
    value: true,
    configurable: true,
  });
}

// 页面用 isTrusted 阻断合成点击；测试里显式派发受信事件穿过该守卫。
// 经 fireEvent 派发以获得 act 包裹。
export function clickTrusted(el: Element) {
  const event = new MouseEvent("click", {
    bubbles: true,
    cancelable: true,
    composed: true,
  });
  Object.defineProperty(event, "isTrusted", { get: () => true });
  fireEvent(el, event);
}

export function hidePage() {
  Object.defineProperty(document, "visibilityState", {
    value: "hidden",
    configurable: true,
  });
  fireEvent(document, new Event("visibilitychange"));
}

export function showPage() {
  Object.defineProperty(document, "visibilityState", {
    value: "visible",
    configurable: true,
  });
  // #732：回到页面需要触发恢复判定（保留窗口内恢复/超窗清除）。
  fireEvent(document, new Event("visibilitychange"));
}

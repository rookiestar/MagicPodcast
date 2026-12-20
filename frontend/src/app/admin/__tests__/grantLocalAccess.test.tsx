import React from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import AdminPage from "../page";
import {
  TOKEN,
  clickTrusted,
  fetchMock,
  getRoute,
  grantPayload,
  hidePage,
  installSecureContext,
  showPage,
} from "../testing";

vi.mock("@/components/layout/PageLayout", () => ({
  default: ({ rootClassName, toolbar, children }: any) => (
    <div className={rootClassName}>
      {toolbar && (
        <div className={toolbar.className} data-testid="toolbar">
          {toolbar.title}
        </div>
      )}
      {children}
    </div>
  ),
}));
vi.mock("@/components/layout/ManagementNav", () => ({
  default: ({ current }: { current: string }) => (
    <nav data-testid="mgmt-nav" data-current={current} />
  ),
}));

beforeEach(() => {
  installSecureContext();
  showPage();
  Element.prototype.scrollIntoView = vi.fn();
});

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  cleanup();
});

vi.mock("@/lib/localAdmin", () => ({
  isLoopbackOrigin: () => true,
  RETENTION_GRACE_MS: 900000,
}));

const localPortRoute = {
  match: (url: string) => url.includes("/admin/grant/local-port"),
  respond: () => ({ status: 200, body: { port: 18093 } }),
};

async function unlockLocal(mock: ReturnType<typeof fetchMock>) {
  vi.stubGlobal("fetch", mock.impl);
  render(<AdminPage />);
  // 等待端口公示完成：按钮从「正在连接本机管理服务…」变为可用
  await waitFor(() => {
    expect(screen.getByRole("button", { name: /查看用量/ })).not.toBeDisabled();
  });
  // 本机模式：无口令输入框，直接查看
  expect(screen.queryByLabelText(/管理口令/)).toBeNull();
  expect(screen.getByText(/本机访问：由仅绑定 127\.0\.0\.1 的本机管理服务响应/)).toBeTruthy();
  clickTrusted(screen.getByRole("button", { name: /查看用量/ }));
  await waitFor(() => {
    expect(screen.getByText("$24.50")).toBeTruthy();
  });
}

describe("本机回环豁免（#732）", () => {
  it("端口公示为 0（未启用）时直接回退口令模式", async () => {
    const mock = fetchMock([
      { match: (url: string) => url.includes("/admin/grant/local-port"), respond: () => ({ status: 200, body: { port: 0 } }) },
      getRoute(grantPayload()),
    ]);
    vi.stubGlobal("fetch", mock.impl);
    render(<AdminPage />);
    await waitFor(() => {
      expect(screen.getByLabelText(/管理口令/)).toBeTruthy();
    });
    expect(screen.queryByText(/本机访问：由仅绑定/)).toBeNull();
  });

  it("本机无需口令解锁；经同源端点取得端口后直连本地监听并携带本地标记头", async () => {
    const mock = fetchMock([localPortRoute, getRoute(grantPayload())]);
    await unlockLocal(mock);
    const call = mock.calls.find((c) =>
      String(c.url).startsWith("http://127.0.0.1:18093/"),
    );
    expect(call?.url).toBe("http://127.0.0.1:18093/api/v1/admin/grant");
    const headers = call.init!.headers as Record<string, string>;
    expect(headers["X-MagicPodcast-Local"]).toBe("1");
    expect(headers["X-MagicPodcast-Admin"]).toBeUndefined();
  });

  it("本机会话切离页面不清空账本与内存口令（会话级保留）", async () => {
    const mock = fetchMock([localPortRoute, getRoute(grantPayload())]);
    await unlockLocal(mock);
    const callsAfterUnlock = mock.calls.length;
    hidePage();
    showPage();
    // 恢复：账本仍在，且没有重新请求
    expect(screen.getByText("$24.50")).toBeTruthy();
    expect(mock.calls.length).toBe(callsAfterUnlock);
  });

  it("本机主动锁定仍然全量清除", async () => {
    const mock = fetchMock([localPortRoute, getRoute(grantPayload())]);
    await unlockLocal(mock);
    clickTrusted(screen.getByRole("button", { name: /锁定/ }));
    expect(screen.getByText(/本机访问：由仅绑定 127\.0\.0\.1 的本机管理服务响应/)).toBeTruthy();
    expect(screen.queryByText("$24.50")).toBeNull();
  });

  it("本机管理服务不可达时回退为口令访问并明确提示", async () => {
    const impl = vi.fn(async (url: string, init?: RequestInit) => {
      if (url.includes("127.0.0.1:18093")) {
        throw new TypeError("Failed to fetch");
      }
      const mock = fetchMock([localPortRoute, getRoute(grantPayload())]);
      const r = await mock.impl(url, init);
      return r;
    });
    vi.stubGlobal("fetch", impl);
    render(<AdminPage />);
    await waitFor(() => {
      expect(screen.getByRole("button", { name: /查看用量/ })).not.toBeDisabled();
    });
    clickTrusted(screen.getByRole("button", { name: /查看用量/ }));
    await waitFor(() => {
      expect(screen.getByText(/本机管理服务未响应，请改用管理口令查看/)).toBeTruthy();
    });
    // 回退后出现口令输入框；重新解锁走同源 + 口令头
    const input = screen.getByLabelText(/管理口令/) as HTMLInputElement;
    fireEvent.change(input, { target: { value: TOKEN } });
    clickTrusted(screen.getByRole("button", { name: /查看用量/ }));
    await waitFor(() => {
      expect(screen.getByText("$24.50")).toBeTruthy();
    });
    const call = impl.mock.calls.find(
      (c) =>
        typeof c[0] === "string" &&
        c[0].endsWith("/api/v1/admin/grant") &&
        !c[0].includes("127.0.0.1:18093"),
    );
    expect(String(call![0]).startsWith("/api/v1/admin/grant")).toBe(true);
    expect(
      (call![1]!.headers as Record<string, string>)["X-MagicPodcast-Admin"],
    ).toBe(TOKEN);
    expect(
      (call![1]!.headers as Record<string, string>)["X-MagicPodcast-Local"],
    ).toBeUndefined();
  });
});


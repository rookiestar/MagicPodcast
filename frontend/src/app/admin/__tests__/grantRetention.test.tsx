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
  isLoopbackOrigin: () => false,
  localAdminBase: () => "http://127.0.0.1:18093",
  LOCAL_ADMIN_PORT: 18093,
  RETENTION_GRACE_MS: 900000,
}));

describe("口令保留窗口（#732，非本机）", () => {
  vi.mock("@/lib/localAdmin", () => ({
    isLoopbackOrigin: () => false,
    localAdminBase: () => "http://127.0.0.1:18093",
    LOCAL_ADMIN_PORT: 18093,
    RETENTION_GRACE_MS: 900000,
  }));

  async function unlockRemote(mock: ReturnType<typeof fetchMock>) {
    vi.stubGlobal("fetch", mock.impl);
    render(<AdminPage />);
    fireEvent.change(screen.getByLabelText(/管理口令/), {
      target: { value: TOKEN },
    });
    clickTrusted(screen.getByRole("button", { name: /查看用量/ }));
    await waitFor(() => {
      expect(screen.getByText("$24.50")).toBeTruthy();
    });
    return mock;
  }

  it("切离立即呈现锁定视图且不泄露金额；窗口内恢复账本且不重新请求", async () => {
    const mock = await unlockRemote(fetchMock([getRoute(grantPayload())]));
    const callsAfterUnlock = mock.calls.length;
    hidePage();
    // 挂起视图：锁定呈现、无金额、可见输入框已清空（快照不泄露）
    expect(screen.getByText("查看 AI 用量与额度")).toBeTruthy();
    expect(screen.queryByText("$24.50")).toBeNull();
    expect((screen.getByLabelText(/管理口令/) as HTMLInputElement).value).toBe("");
    // 窗口内回来：账本恢复且不重新请求
    showPage();
    expect(screen.getByText("$24.50")).toBeTruthy();
    expect(mock.calls.length).toBe(callsAfterUnlock);
  });

  it("超过保留窗口恢复为全量清除（口令与账本一并清空）", async () => {
    await unlockRemote(fetchMock([getRoute(grantPayload())]));
    hidePage();
    const realNow = Date.now;
    vi.spyOn(Date, "now").mockReturnValue(realNow() + 16 * 60 * 1000);
    try {
      showPage();
    } finally {
      vi.restoreAllMocks();
    }
    expect(screen.getByText("查看 AI 用量与额度")).toBeTruthy();
    expect(screen.queryByText("$24.50")).toBeNull();
    // 口令已清空：不输入直接点查看 → 提示需要口令
    clickTrusted(screen.getByRole("button", { name: /查看用量/ }));
    await waitFor(() => {
      expect(screen.getByText(/请输入 MagicPodcast 管理口令/)).toBeTruthy();
    });
  });

  it("保留窗口内恢复后仍可正常发起后续操作（口令驻内存）", async () => {
    const mock = fetchMock([
      getRoute(grantPayload()),
      getRoute(grantPayload()),
    ]);
    await unlockRemote(mock);
    hidePage();
    showPage();
    // 恢复后再次读取：口令头来自内存副本
    const callsBefore = mock.calls.length;
    clickTrusted(screen.getByRole("button", { name: /^更新余额$/ }));
    fireEvent.keyDown(document, { key: "Escape" });
    expect(mock.calls.length).toBe(callsBefore);
    // 打开更新余额弹窗并合法下调 → 请求携带内存中的口令头
    clickTrusted(screen.getByRole("button", { name: /^更新余额$/ }));
    fireEvent.change(screen.getByLabelText(/剩余额度/), {
      target: { value: "20" },
    });
    const dialog = screen.getByRole("dialog", { name: /更新 API 余额/ });
    fireEvent.submit(dialog.querySelector("form")!);
    await waitFor(() => {
      const save = mock.calls.find((c) =>
        String(c.url).includes("/admin/grant/calibrate"),
      );
      expect(save).toBeTruthy();
    });
  });
});

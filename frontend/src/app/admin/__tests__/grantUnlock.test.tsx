import React from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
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

// 外壳按既有约定 mock，只透传契约参数（与 import 页测试一致）。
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
vi.mock("@/lib/localAdmin", () => ({
  isLoopbackOrigin: () => false,
  localAdminBase: () => "http://127.0.0.1:18093",
  LOCAL_ADMIN_PORT: 18093,
  RETENTION_GRACE_MS: 900000,
}));


beforeEach(() => {
  installSecureContext();
  showPage();
  Element.prototype.scrollIntoView = vi.fn();
});

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

async function unlock(payload = grantPayload()) {
  const mock = fetchMock([getRoute(payload)]);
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

describe("用量页锁定态（#710 T1）", () => {
  it("未解锁时只呈现用途说明、管理口令与查看入口，不泄露金额或状态", () => {
    render(<AdminPage />);
    expect(screen.getByText("查看 AI 用量与额度")).toBeTruthy();
    expect(screen.getByLabelText(/管理口令/)).toBeTruthy();
    expect(screen.getByRole("button", { name: /查看用量/ })).toBeTruthy();
    // 锁定时只有用途说明与管理口令入口：无金额、无到期、无控制区
    expect(screen.queryByText("$24.50")).toBeNull();
    expect(screen.queryByText("到期时间")).toBeNull();
    expect(screen.queryByText("数据来源")).toBeNull();
    expect(screen.queryByText("通道控制")).toBeNull();
    expect(screen.queryByRole("button", { name: /紧急停用 API/ })).toBeNull();
    expect(screen.queryByRole("button", { name: /更新余额/ })).toBeNull();
    // 提示不接收 OpenAI 密钥
    const input = screen.getByLabelText(/管理口令/) as HTMLInputElement;
    expect(input.placeholder).toContain("请勿输入 OpenAI 密钥");
    expect(input.type).toBe("password");
  });

  it("无记录时引导首次登记，而非展示虚构零余额", async () => {
    const payload = grantPayload({ snapshot: null });
    const mock = fetchMock([getRoute(payload)]);
    vi.stubGlobal("fetch", mock.impl);
    render(<AdminPage />);
    fireEvent.change(screen.getByLabelText(/管理口令/), {
      target: { value: TOKEN },
    });
    clickTrusted(screen.getByRole("button", { name: /查看用量/ }));
    await waitFor(() => {
      expect(screen.getByText("首次登记 OpenAI API 额度")).toBeTruthy();
    });
    expect(screen.queryByText("$0.00")).toBeNull();
    // 登记入口在卡片内，标题行不出现更新余额
    const register = screen.getByRole("button", { name: /登记余额/ });
    clickTrusted(register);
    fireEvent.keyDown(document, { key: "Escape" });
    await waitFor(() => expect(document.activeElement).toBe(register));
    expect(screen.queryByRole("button", { name: /^更新余额$/ })).toBeNull();
  });

  it("锁定后迟到的账本响应不得重新展示账本（#703 评审回归）", async () => {
    // 让账本读取挂起，跨越锁定动作后返回 200。
    let release: (value: { status: number; body: unknown }) => void = () => {};
    const hang = new Promise<{ status: number; body: unknown }>((resolve) => {
      release = resolve;
    });
    const impl = vi.fn(async () => {
      const result = await hang;
      return {
        ok: result.status >= 200 && result.status < 300,
        status: result.status,
        json: async () => result.body,
      };
    });
    vi.stubGlobal("fetch", impl);
    render(<AdminPage />);
    fireEvent.change(screen.getByLabelText(/管理口令/), {
      target: { value: TOKEN },
    });
    clickTrusted(screen.getByRole("button", { name: /查看用量/ }));
    // 请求在途时变更口令（等价锁定：清空口令与账本，并中止在途请求）。
    fireEvent.change(screen.getByLabelText(/管理口令/), {
      target: { value: TOKEN + "-changed" },
    });
    expect(screen.queryByText("$24.50")).toBeNull();
    // 迟到的 200 响应不得回填账本。
    release({ status: 200, body: grantPayload() });
    await waitFor(() => {
      expect(impl.mock.calls.length).toBeGreaterThan(0);
    });
    expect(screen.queryByText("$24.50")).toBeNull();
    expect(screen.getByText(/查看 AI 用量与额度/)).toBeTruthy();
  });

  it("切离页面后迟到的账本响应不得回填账本（#703 评审回归）", async () => {
    let release: (value: { status: number; body: unknown }) => void = () => {};
    const hang = new Promise<{ status: number; body: unknown }>((resolve) => {
      release = resolve;
    });
    const impl = vi.fn(async () => {
      const result = await hang;
      return {
        ok: result.status >= 200 && result.status < 300,
        status: result.status,
        json: async () => result.body,
      };
    });
    vi.stubGlobal("fetch", impl);
    render(<AdminPage />);
    fireEvent.change(screen.getByLabelText(/管理口令/), {
      target: { value: TOKEN },
    });
    clickTrusted(screen.getByRole("button", { name: /查看用量/ }));
    // 请求在途时切离页面（隐藏）。
    hidePage();
    release({ status: 200, body: grantPayload() });
    await waitFor(() => {
      expect(impl.mock.calls.length).toBeGreaterThan(0);
    });
    showPage();
    expect(screen.queryByText("$24.50")).toBeNull();
  });

  it("保留外壳契约：ManagementShell 分区标题行与五区当前分区 (#696 M1)", () => {
    const { container } = render(<AdminPage />);
    expect(
      container.querySelector(".editorial-page-shell.rhythm-page-shell"),
    ).toBeTruthy();
    // 全宽重复「管理」标题条取消；分区标题与五区导航由 ManagementShell 承担。
    expect(screen.queryByTestId("toolbar")).toBeNull();
    expect(screen.getByRole("heading", { name: "AI 用量与额度" })).toBeTruthy();
    const zoneNav = container.querySelector("nav[aria-label='管理分区']");
    expect(
      zoneNav.querySelector("[aria-current='page']").getAttribute("href"),
    ).toBe("/admin");
    expect(
      zoneNav.querySelectorAll("[aria-current='page']"),
    ).toHaveLength(1);
    // 管理目录统一为「AI 用量与额度」
    expect(screen.getByRole("link", { name: /AI 用量与额度/ })).toBeTruthy();
    expect(screen.queryByRole("link", { name: "OpenAI 赠额" })).toBeNull();
  });
});

describe("解锁核对（#710 T1）", () => {
  it("查看用量以口令头真实请求，成功后展示额度总览（不含剩余/上限/进度）", async () => {
    const mock = await unlock();
    const call = mock.calls[0];
    expect(call.url).toBe("/api/v1/admin/grant");
    expect(
      (call.init!.headers as Record<string, string>)["X-MagicPodcast-Admin"],
    ).toBe(TOKEN);
    // 总览：余额 + 来源标注 + 到期时间
    expect(screen.getByText("$24.50")).toBeTruthy();
    expect(screen.getByText("手动记录")).toBeTruthy();
    // 总览区域内不出现预算剩余、上限或试用占用（只在折叠的费用明细里）
    const hero = screen.getByRole("region", {
      name: "OpenAI API 额度与到期时间",
    });
    expect(within(hero).getByText("到期时间")).toBeTruthy();
    expect(within(hero).queryByText("$19.84995")).toBeNull();
    expect(within(hero).queryByText("$22.50")).toBeNull();
    expect(within(hero).queryByText(/试点累计占用/)).toBeNull();
    // 功能用量与过渡通道区都列出功能名
    expect(screen.getAllByText("人物识别").length).toBeGreaterThanOrEqual(1);
    expect(
      (document.querySelector("details") as HTMLDetailsElement).open,
    ).toBe(false);
    // 解锁后口令输入仅视觉隐藏（口令仍驻内存），出现锁定按钮
    expect(screen.getByLabelText(/管理口令/).closest("section")).toHaveAttribute(
      "hidden",
    );
    expect(screen.getByRole("button", { name: /锁定/ })).toBeTruthy();
  });

  it("额度充足且已启用时展示自动切换说明，但不出现警示条", async () => {
    await unlock();
    const hero = screen.getByRole("region", {
      name: "OpenAI API 额度与到期时间",
    });
    expect(within(hero).getByText(/自动改用 Codex 订阅/)).toBeTruthy();
    expect(screen.queryByText(/已改用 Codex 订阅/)).toBeNull();
  });

  it("错误口令 403：拒绝、清空账本展示并保留输入供修正", async () => {
    const mock = fetchMock([getRoute({ error: "forbidden" }, 403)]);
    vi.stubGlobal("fetch", mock.impl);
    render(<AdminPage />);
    fireEvent.change(screen.getByLabelText(/管理口令/), {
      target: { value: "wrong-token" },
    });
    clickTrusted(screen.getByRole("button", { name: /查看用量/ }));
    await waitFor(() => {
      expect(
        screen.getByText(/管理口令无效，请使用 MagicPodcast 的专用管理口令/),
      ).toBeTruthy();
    });
    // 回到锁定态
    expect(screen.getByText("查看 AI 用量与额度")).toBeTruthy();
    expect(screen.queryByText("$24.50")).toBeNull();
    // 输入保留，便于修正重试
    expect((screen.getByLabelText(/管理口令/) as HTMLInputElement).value).toBe(
      "wrong-token",
    );
  });

  it("断线：明确提示且不自动重发", async () => {
    const impl = vi.fn(() => Promise.reject(new Error("network down")));
    vi.stubGlobal("fetch", impl);
    render(<AdminPage />);
    fireEvent.change(screen.getByLabelText(/管理口令/), {
      target: { value: TOKEN },
    });
    clickTrusted(screen.getByRole("button", { name: /查看用量/ }));
    await waitFor(() => {
      expect(screen.getByText(/无法确认结果/)).toBeTruthy();
    });
    expect(impl).toHaveBeenCalledTimes(1);
  });

  it("变更口令（含隐藏状态下改写）即清除账本展示与未提交授权", async () => {
    await unlock();
    expect(screen.getByText("$24.50")).toBeTruthy();
    fireEvent.change(screen.getByLabelText(/管理口令/), {
      target: { value: TOKEN + "-changed" },
    });
    // 回到锁定态，账本内容消失
    expect(screen.getByText("查看 AI 用量与额度")).toBeTruthy();
    expect(screen.queryByText("$24.50")).toBeNull();
    expect(screen.queryByText("通道控制")).toBeNull();
  });

  it("切离页面（hidden）即清空口令与账本，后退恢复后不泄露", async () => {
    await unlock();
    hidePage();
    expect(screen.getByText("查看 AI 用量与额度")).toBeTruthy();
    expect(screen.queryByText("$24.50")).toBeNull();
    // 口令本体一并清空
    const input = screen.getByLabelText(/管理口令/) as HTMLInputElement;
    expect(input.value).toBe("");
  });

  it("锁定按钮清空口令与账本", async () => {
    await unlock();
    clickTrusted(screen.getByRole("button", { name: /锁定/ }));
    expect(screen.getByText("查看 AI 用量与额度")).toBeTruthy();
    expect(screen.queryByText("$24.50")).toBeNull();
    expect(
      (screen.getByLabelText(/管理口令/) as HTMLInputElement).value,
    ).toBe("");
  });
});

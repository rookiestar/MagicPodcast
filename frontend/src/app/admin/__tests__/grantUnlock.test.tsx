import React from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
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
  clickTrusted(screen.getByRole("button", { name: /查看账本/ }));
  await waitFor(() => {
    expect(screen.getByText("已读取项目账本。")).toBeTruthy();
  });
  return mock;
}

describe("赠额页锁定态（#701）", () => {
  it("未解锁时只呈现口令输入与查看账本，不展示账本数值或成排未知值", () => {
    render(<AdminPage />);
    expect(screen.getByText("查看项目账本")).toBeTruthy();
    expect(screen.getByLabelText(/管理口令/)).toBeTruthy();
    expect(screen.getByRole("button", { name: /查看账本/ })).toBeTruthy();
    expect(screen.getByRole("button", { name: /紧急停用 API/ })).toBeTruthy();
    // 不出现大号「待查看」或未知明细行
    expect(screen.queryByText("待查看")).toBeNull();
    expect(screen.queryByText("上次核对的 Pro 赠额余额")).toBeNull();
    expect(screen.queryByText("到期时间")).toBeNull();
    expect(screen.queryByText("数据来源")).toBeNull();
    expect(screen.queryByText("通道控制")).toBeNull();
    // 提示不接收 OpenAI 密钥
    const input = screen.getByLabelText(/管理口令/) as HTMLInputElement;
    expect(input.placeholder).toContain("请勿输入 OpenAI 密钥");
    expect(input.type).toBe("password");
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
    clickTrusted(screen.getByRole("button", { name: /查看账本/ }));
    // 请求在途时变更口令（等价锁定：清空口令与账本，并中止在途请求）。
    fireEvent.change(screen.getByLabelText(/管理口令/), {
      target: { value: TOKEN + "-changed" },
    });
    expect(screen.queryByText("上次核对的 Pro 赠额余额")).toBeNull();
    // 迟到的 200 响应不得回填账本。
    release({ status: 200, body: grantPayload() });
    await waitFor(() => {
      expect(impl.mock.calls.length).toBeGreaterThan(0);
    });
    expect(screen.queryByText("上次核对的 Pro 赠额余额")).toBeNull();
    expect(screen.queryByText(/已读取项目账本/)).toBeNull();
    expect(screen.getByText(/查看项目账本/)).toBeTruthy();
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
    clickTrusted(screen.getByRole("button", { name: /查看账本/ }));
    // 请求在途时切离页面（隐藏）。
    hidePage();
    release({ status: 200, body: grantPayload() });
    await waitFor(() => {
      expect(impl.mock.calls.length).toBeGreaterThan(0);
    });
    showPage();
    expect(screen.queryByText("上次核对的 Pro 赠额余额")).toBeNull();
    expect(screen.queryByText(/已读取项目账本/)).toBeNull();
  });

  it("保留外壳契约：ManagementShell 分区标题行与五区当前分区 (#696 M1)", () => {
    const { container } = render(<AdminPage />);
    expect(
      container.querySelector(".editorial-page-shell.rhythm-page-shell"),
    ).toBeTruthy();
    // 全宽重复「管理」标题条取消；分区标题与五区导航由 ManagementShell 承担。
    expect(screen.queryByTestId("toolbar")).toBeNull();
    expect(screen.getByRole("heading", { name: "OpenAI 赠额" })).toBeTruthy();
    const zoneNav = container.querySelector("nav[aria-label='管理分区']");
    expect(
      zoneNav.querySelector("[aria-current='page']").getAttribute("href"),
    ).toBe("/admin");
    expect(
      zoneNav.querySelectorAll("[aria-current='page']"),
    ).toHaveLength(1);
  });

  it("锁定态无需解锁即可发起紧急停用（受口令权限保护），取消不写入", async () => {
    const mock = fetchMock([getRoute(grantPayload())]);
    vi.stubGlobal("fetch", mock.impl);
    render(<AdminPage />);
    fireEvent.change(screen.getByLabelText(/管理口令/), {
      target: { value: TOKEN },
    });
    // 取消：不写入
    clickTrusted(screen.getByRole("button", { name: /紧急停用 API/ }));
    expect(screen.getByRole("dialog", { name: /确认紧急停用/ })).toBeTruthy();
    clickTrusted(screen.getByRole("button", { name: /^取消$/ }));
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(mock.calls.filter((c) => c.url.endsWith("/grant/stop"))).toHaveLength(
      0,
    );
    // 确认：写入 stop
    clickTrusted(screen.getByRole("button", { name: /紧急停用 API/ }));
    clickTrusted(screen.getByRole("button", { name: /确认停用/ }));
    await waitFor(() => {
      const stop = mock.calls.find((c) => c.url.endsWith("/grant/stop"));
      expect(stop).toBeTruthy();
      expect(
        (stop!.init!.headers as Record<string, string>)[
          "X-MagicPodcast-Admin"
        ],
      ).toBe(TOKEN);
    });
    // 仍停留在锁定态，不展示账本
    expect(screen.getByText("查看项目账本")).toBeTruthy();
  });
});

describe("解锁核对（#701）", () => {
  it("查看账本以口令头真实请求，成功后展示两块大数字与入口明细", async () => {
    const mock = await unlock();
    const call = mock.calls[0];
    expect(call.url).toBe("/api/v1/admin/grant");
    expect(
      (call.init!.headers as Record<string, string>)["X-MagicPodcast-Admin"],
    ).toBe(TOKEN);
    // 两块大数字
    expect(screen.getByText("$24.50")).toBeTruthy();
    expect(screen.getByText("$19.84995")).toBeTruthy();
    // 明细与来源标注
    expect(screen.getByText("手动填写 · 未经官方核验")).toBeTruthy();
    // 入口折叠存在（四个入口）
    expect(screen.getByText("人物识别")).toBeTruthy();
    expect(screen.getByText("单集助手")).toBeTruthy();
    // 解锁后口令输入仅视觉隐藏（口令仍驻内存），出现锁定按钮
    expect(screen.getByLabelText(/管理口令/).closest("section")).toHaveAttribute(
      "hidden",
    );
    expect(screen.getByRole("button", { name: /锁定/ })).toBeTruthy();
  });

  it("错误口令 403：拒绝、清空账本展示并保留输入供修正", async () => {
    const mock = fetchMock([getRoute({ error: "forbidden" }, 403)]);
    vi.stubGlobal("fetch", mock.impl);
    render(<AdminPage />);
    fireEvent.change(screen.getByLabelText(/管理口令/), {
      target: { value: "wrong-token" },
    });
    clickTrusted(screen.getByRole("button", { name: /查看账本/ }));
    await waitFor(() => {
      expect(
        screen.getByText(/管理口令无效，请使用 MagicPodcast 的专用管理口令/),
      ).toBeTruthy();
    });
    // 回到锁定态
    expect(screen.getByText("查看项目账本")).toBeTruthy();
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
    clickTrusted(screen.getByRole("button", { name: /查看账本/ }));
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
    expect(screen.getByText("查看项目账本")).toBeTruthy();
    expect(screen.queryByText("$24.50")).toBeNull();
    expect(screen.queryByText("通道控制")).toBeNull();
  });

  it("切离页面（hidden）即清空口令与账本，后退恢复后不泄露", async () => {
    await unlock();
    hidePage();
    expect(screen.getByText("查看项目账本")).toBeTruthy();
    expect(screen.queryByText("$24.50")).toBeNull();
    // 口令本体一并清空
    const input = screen.getByLabelText(/管理口令/) as HTMLInputElement;
    expect(input.value).toBe("");
  });

  it("锁定按钮清空口令与账本", async () => {
    await unlock();
    clickTrusted(screen.getByRole("button", { name: /锁定/ }));
    expect(screen.getByText("查看项目账本")).toBeTruthy();
    expect(screen.queryByText("$24.50")).toBeNull();
    expect(
      (screen.getByLabelText(/管理口令/) as HTMLInputElement).value,
    ).toBe("");
  });
});

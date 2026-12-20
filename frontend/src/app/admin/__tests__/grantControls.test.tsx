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
  installSecureContext,
  stopRoute,
} from "../testing";

// 安全控制与触达（#713 T3）：功能详情内的仅订阅限制与全局紧急停用
// 分别确认；高级设置默认折叠；弹层焦点恢复与 Escape 行为。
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
  Element.prototype.scrollIntoView = vi.fn();
});

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

async function openWith(payload: Record<string, unknown> = grantPayload()) {
  const mock = fetchMock([
    getRoute(payload),
    stopRoute("/admin/grant/stop"),
    stopRoute("/admin/grant/subscription/episode"),
  ]);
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

function usageSection() {
  return screen.getByRole("region", { name: "功能用量" });
}

function openDetail(entry = "单集助手") {
  const rows = within(usageSection()).getAllByRole("button");
  const row = rows.find((r) => r.textContent?.includes(entry))!;
  clickTrusted(row);
  return screen.getByRole("dialog", { name: `${entry}调用详情` });
}

describe("功能详情与仅订阅限制（#713 T3）", () => {
  it("整行详情保留速度与边界说明；未知如实显示", async () => {
    await openWith();
    const dialog = openDetail("单集助手");
    expect(within(dialog).getByText(/请求 Fast · 实际 Fast/)).toBeTruthy();
    expect(within(dialog).getByText(/订阅 · 请求 标准 · 实际 未知/)).toBeTruthy();
    expect(
      within(dialog).getByText(/联网研究仍使用订阅/),
    ).toBeTruthy();
  });

  it("限制为仅订阅：同一弹层内确认，确认后写入且列表转为订阅方式", async () => {
    const mock = await openWith();
    const dialog = openDetail("单集助手");
    // 详情信息层没有确认文案
    expect(within(dialog).queryByText(/只影响「单集助手」/)).toBeNull();
    clickTrusted(within(dialog).getByRole("button", { name: /限制为仅订阅/ }));
    // 同一弹层切换为确认步骤：写明范围与后果
    expect(
      within(dialog).getByText(/只影响「单集助手」/),
    ).toBeTruthy();
    expect(within(dialog).getByText(/订阅不可用时，此功能将暂停处理/)).toBeTruthy();
    expect(within(dialog).getByText(/此页无法解除限制/)).toBeTruthy();
    // 取消：回到信息层，不发请求
    clickTrusted(within(dialog).getByRole("button", { name: /^取消$/ }));
    expect(within(dialog).getByText(/限制为仅订阅/)).toBeTruthy();
    expect(
      mock.calls.filter((c) => c.url.includes("subscription/episode")),
    ).toHaveLength(0);
    // 确认：写入 stop
    clickTrusted(within(dialog).getByRole("button", { name: /限制为仅订阅/ }));
    clickTrusted(within(dialog).getByRole("button", { name: /确认限制/ }));
    await waitFor(() => {
      const call = mock.calls.find((c) =>
        c.url.endsWith("/grant/subscription/episode"),
      );
      expect(call).toBeTruthy();
      expect(
        (call!.init!.headers as Record<string, string>)["X-MagicPodcast-Admin"],
      ).toBe(TOKEN);
    });
    // 弹窗关闭；已限制状态在警示信息中说明
    await waitFor(() => {
      expect(screen.queryByRole("dialog")).toBeNull();
    });
    expect(screen.getAllByText(/已限制为仅订阅/).length).toBeGreaterThanOrEqual(1);
  });

  it("已限制的功能在详情中说明后果且不再提供限制按钮", async () => {
    const payload = grantPayload();
    payload.entries = payload.entries!.map((row) =>
      row.Entry === "episode" ? { ...row, Restricted: true } : row,
    );
    await openWith(payload);
    const dialog = openDetail("单集助手");
    expect(
      within(dialog).getByText(/已限制为仅使用订阅/),
    ).toBeTruthy();
    expect(
      within(dialog).queryByRole("button", { name: /限制为仅订阅/ }),
    ).toBeNull();
  });

  it("详情弹层 Escape 关闭并恢复焦点到触发行", async () => {
    await openWith();
    const rows = within(usageSection()).getAllByRole("button");
    const row = rows[0];
    row.focus();
    clickTrusted(row);
    expect(screen.getByRole("dialog")).toBeTruthy();
    fireEvent.keyDown(document, { key: "Escape" });
    expect(screen.queryByRole("dialog")).toBeNull();
    await waitFor(() => {
      expect(document.activeElement).toBe(row);
    });
  });
});

describe("高级设置与紧急停用（#713 T3）", () => {
  it("高级设置默认折叠；展开后含费用明细、已启用档位与紧急停用", async () => {
    await openWith();
    const details = document.querySelector("details")!;
    expect(details.open).toBe(false);
    fireEvent.click(screen.getByText("高级设置"));
    expect(details.open).toBe(true);
    expect(screen.getByText(/累计试用占用 \$2.22892 \/ \$3.00/)).toBeTruthy();
    expect(screen.getByText(/已结算 \$2.25005/)).toBeTruthy();
    expect(screen.getByText(/待核账 \$0.00/)).toBeTruthy();
    expect(screen.getByText(/处理中 \$0.00/)).toBeTruthy();
    expect(screen.getByText(/换期不重置/)).toBeTruthy();
    expect(screen.getByText(/本期已启用的档位/)).toBeTruthy();
    // 隐藏的启用弹窗也含档位文案：在高级设置区域内断言
    expect(within(details).getByText(/人物识别 标准/)).toBeTruthy();
    expect(screen.getByText(/紧急停用 API/)).toBeTruthy();
    // 预算估算说明
    expect(screen.getByText(/项目预算估算剩余/)).toBeTruthy();
  });

  it("紧急停用单独确认：取消不写入；确认后写入 stop 且警示条说明影响", async () => {
    const mock = await openWith();
    fireEvent.click(screen.getByText("高级设置"));
    const trigger = screen.getByRole("button", { name: /紧急停用/ });
    trigger.focus();
    clickTrusted(trigger);
    const dialog = screen.getByRole("dialog", { name: /确认紧急停用/ });
    expect(
      within(dialog).getByText(/已发出的请求仍会结算/),
    ).toBeTruthy();
    // 取消：不写入，焦点恢复
    clickTrusted(within(dialog).getByRole("button", { name: /^取消$/ }));
    expect(screen.queryByRole("dialog")).toBeNull();
    await waitFor(() => {
      expect(document.activeElement).toBe(trigger);
    });
    expect(mock.calls.filter((c) => c.url.endsWith("/grant/stop"))).toHaveLength(0);
    // 确认：写入
    clickTrusted(screen.getByRole("button", { name: /紧急停用/ }));
    clickTrusted(
      within(screen.getByRole("dialog", { name: /确认紧急停用/ })).getByRole(
        "button",
        { name: /确认停用/ },
      ),
    );
    await waitFor(() => {
      const call = mock.calls.find((c) => c.url.endsWith("/grant/stop"));
      expect(call).toBeTruthy();
    });
    await waitFor(() => {
      expect(
        screen.getByText(/API 已紧急停用：全部入口的新 API 请求被阻止/),
      ).toBeTruthy();
    });
    expect(document.activeElement).toBe(document.querySelector("details summary"));
    // 高级设置中的停用状态
    expect(screen.getByText(/API 已紧急停用，新请求全部拒绝/)).toBeTruthy();
  });

  it("停用后高级设置按钮转为已停用并禁用", async () => {
    await openWith(
      grantPayload({ stops: { Operator: true, Calibration: false } }),
    );
    fireEvent.click(screen.getByText("高级设置"));
    const trigger = screen.getByRole("button", { name: /已停用/ });
    expect(trigger).toBeTruthy();
    expect((trigger as HTMLButtonElement).disabled).toBe(true);
  });
});

describe("图标与触达（#713 T3）", () => {
  it("所有图标均有 aria-label 名称（解锁态）", async () => {
    await openWith();
    for (const label of ["锁定图标", "警示图标", "展开图标", "密钥图标"]) {
      expect(
        document.querySelector(`svg[aria-label="${label}"]`),
      ).toBeTruthy();
    }
  });

  it("主要操作按钮均有 44px 级触达类（CSS 契约）", () => {
    const { readFileSync } = require("node:fs") as typeof import("node:fs");
    const { resolve } = require("node:path") as typeof import("node:path");
    const text = readFileSync(resolve(__dirname, "../page.module.css"), "utf8");
    expect(text).toMatch(/\.checkRow[\s\S]{0,200}min-height:\s*44px/);
    expect(text).toMatch(/\.lockboxRow button[\s\S]{0,80}min-height:\s*48px/);
    expect(text).toMatch(/\.advancedRow button[\s\S]{0,80}min-height:\s*44px/);
    expect(text).toMatch(/\.dialogActions button[\s\S]{0,80}min-height:\s*44px/);
    expect(text).toMatch(/\.warnBar button[\s\S]{0,80}min-height:\s*44px/);
    expect(text).toMatch(/\.advanced summary[\s\S]{0,80}min-height:\s*60px/);
    // 功能行整行可点且高度充足
    expect(text).toMatch(/\.usageRow\s*\{[^}]*min-height:\s*63px/);
  });
});

it("限制确认按 Escape 后不串到其他功能，确认和取消均有焦点", async () => {
  await openWith();
  const first = openDetail();
  clickTrusted(within(first).getByText("限制为仅订阅"));
  expect(document.activeElement).toBe(within(first).getByText("取消"));
  fireEvent.keyDown(document, { key: "Escape" });
  const next = openDetail("长节目提炼");
  expect(within(next).queryByText("确认限制")).toBeNull();
  expect(document.activeElement).toBe(within(next).getByText("关闭"));
});

it("停用、历史上限与待核账并存，首屏不显示试用金额", async () => {
  const data = grantPayload();
  await openWith({
    ...data, pilot: false, stops: { Operator: true },
    snapshot: { ...data.snapshot, Pending: 600150, PilotUsed: 4528608 },
  });
  const alert = screen.getByRole("alert");
  expect(alert.textContent).toContain("已紧急停用");
  expect(alert.textContent).toContain("已达到项目支出上限");
  expect(alert.textContent).not.toMatch(/试用|\$3/);
  expect(screen.getByText(/费用待核账，已计入占用/)).toBeTruthy();
  expect(screen.queryByRole("button", { name: "启用 API" })).toBeNull();
});

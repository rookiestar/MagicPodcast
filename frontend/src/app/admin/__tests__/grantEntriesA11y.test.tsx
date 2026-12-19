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
  Element.prototype.scrollIntoView = vi.fn();
});

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

async function openWith(payload: Record<string, unknown> = grantPayload()) {
  const mock = fetchMock([getRoute(payload), stopRoute("/admin/grant/stop"), stopRoute("/admin/grant/subscription/episode")]);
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

describe("四入口明细与限制（#701，过渡区）", () => {
  function channels() {
    return within(screen.getByRole("region", { name: "通道控制" }));
  }
  it("四入口分别呈现；摘要含通道次数，展开后含费用、切换、请求与实际速度", async () => {
    await openWith();
    for (const name of ["人物识别", "长节目提炼", "单集助手", "跨集人物问答"]) {
      expect(channels().getAllByText(name).length).toBeGreaterThanOrEqual(1);
    }
    // 展开单集助手
    const summary = channels().getByText("单集助手").closest("summary")!;
    fireEvent.click(summary);
    expect(channels().getByText(/切换 1 次 · 已结算 \$0.84366/)).toBeTruthy();
    // 请求 Fast、实际 Fast、订阅实际未知——未知如实显示
    expect(channels().getByText(/请求 Fast · 实际 Fast/)).toBeTruthy();
    expect(channels().getByText(/订阅 · 请求 标准 · 实际 未知/)).toBeTruthy();
    // 人物识别：API 标准速度
    const summaryIdentity = channels().getByText("人物识别").closest("summary")!;
    fireEvent.click(summaryIdentity);
    expect(channels().getByText(/API · 请求 标准 · 实际 标准 · 3 次/)).toBeTruthy();
  });

  it("跨集问答的速度无实测记录时如实显示未知", async () => {
    const payload = grantPayload();
    payload.speeds = payload.speeds!.filter((s) => s.Entry !== "persona");
    await openWith(payload);
    fireEvent.click(channels().getByText("跨集人物问答").closest("summary")!);
    // 夹具中长节目提炼与跨集问答均无实测速度记录 → 如实显示未知
    expect(channels().getAllByText(/暂无实测记录 · 速度未知/).length).toBe(2);
  });

  it("限制按钮带入口名 aria-label；限制后按钮禁用并出现仅订阅徽标", async () => {
    const mock = await openWith();
    const restrict = screen.getByRole("button", {
      name: "单集助手限制为仅订阅",
    });
    clickTrusted(restrict);
    await waitFor(() => {
      const call = mock.calls.find((c) =>
        c.url.endsWith("/grant/subscription/episode"),
      );
      expect(call).toBeTruthy();
    });
    // 按钮文字变化为已限制
    await waitFor(() => {
      expect(
        screen.getByRole("button", { name: "单集助手已限制为仅订阅" }),
      ).toBeTruthy();
    });
  });

  it("限制单入口与紧急停用文案明确区分作用对象", async () => {
    await openWith();
    // 紧急停用说明影响全部入口
    expect(screen.getByText(/紧急停用影响全部入口/)).toBeTruthy();
    // 单入口限制说明只影响该入口且此页无法解除
    fireEvent.click(channels().getByText("单集助手").closest("summary")!);
    expect(channels().getAllByText(/只影响单集助手/)[0]).toBeTruthy();
    expect(
      screen.getAllByText(/此页无法解除限制/).length,
    ).toBeGreaterThanOrEqual(4);
  });
});

describe("图标与触达（#710 T1）", () => {
  it("所有图标均有 aria-label 名称（锁定态）", () => {
    render(<AdminPage />);
    for (const label of ["密钥图标"]) {
      expect(
        document.querySelector(`svg[aria-label="${label}"]`),
      ).toBeTruthy();
    }
  });

  it("所有图标均有 aria-label 名称（解锁态补齐）", async () => {
    await openWith();
    for (const label of ["锁定图标", "警示图标", "展开图标"]) {
      expect(
        document.querySelector(`svg[aria-label="${label}"]`),
      ).toBeTruthy();
    }
  });

  it("弹层取消后焦点回到触发按钮；Escape 仅关闭该弹层", async () => {
    await openWith();
    const trigger = screen.getAllByRole("button", {
      name: /紧急停用 API/,
    }) as HTMLButtonElement[];
    const emergency = trigger[trigger.length - 1];
    emergency.focus();
    clickTrusted(emergency);
    const dialog = screen.getByRole("dialog", { name: /确认紧急停用/ });
    expect(dialog).toBeTruthy();
    // 取消按钮获得焦点
    expect(document.activeElement?.textContent).toContain("取消");
    fireEvent.keyDown(document, { key: "Escape" });
    expect(screen.queryByRole("dialog")).toBeNull();
    // 焦点恢复
    await waitFor(() => {
      expect(document.activeElement?.textContent).toContain("紧急停用 API");
    });
  });

  it("主要操作按钮均有 44px 级触达类（CSS 契约）", () => {
    const { readFileSync } = require("node:fs") as typeof import("node:fs");
    const { resolve } = require("node:path") as typeof import("node:path");
    const text = readFileSync(resolve(__dirname, "../page.module.css"), "utf8");
    expect(text).toMatch(/\.checkRow[\s\S]{0,200}min-height:\s*44px/);
    expect(text).toMatch(/\.lockboxRow button[\s\S]{0,80}min-height:\s*48px/);
    expect(text).toMatch(/\.entryAction button[\s\S]{0,80}min-height:\s*44px/);
    expect(text).toMatch(/\.emergency button[\s\S]{0,80}min-height:\s*44px/);
    expect(text).toMatch(/\.dialogActions button[\s\S]{0,80}min-height:\s*44px/);
    expect(text).toMatch(/\.warnBar button[\s\S]{0,80}min-height:\s*44px/);
    expect(text).toMatch(/\.lockboxAction button[\s\S]{0,80}min-height:\s*44px/);
  });
});

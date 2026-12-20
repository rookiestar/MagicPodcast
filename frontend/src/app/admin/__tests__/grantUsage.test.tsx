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
} from "../testing";

// 功能用量（#712 T2）：固定四功能、四列桌面布局、手机重排、
// 真实 token 与已结算成本、缺失与零值的如实展示。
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

function usageSection() {
  return screen.getByRole("region", { name: "功能用量" });
}

describe("功能用量列表（#712 T2）", () => {
  it("固定展示四个功能，顺序与方案 A 一致", async () => {
    await openWith();
    const section = usageSection();
    const rows = within(section).getAllByRole("button");
    expect(rows.map((row) => row.textContent)).toEqual([
      expect.stringContaining("单集助手"),
      expect.stringContaining("长节目提炼"),
      expect.stringContaining("人物识别"),
      expect.stringContaining("跨集人物问答"),
    ]);
  });

  it("桌面表头四列，token 与成本右对齐（CSS 契约）", async () => {
    const { readFileSync } = require("node:fs") as typeof import("node:fs");
    const { resolve } = require("node:path") as typeof import("node:path");
    await openWith();
    const section = usageSection();
    expect(within(section).getByText("功能")).toBeTruthy();
    expect(within(section).getByText("当前方式")).toBeTruthy();
    expect(within(section).getByText("API token 消耗")).toBeTruthy();
    expect(within(section).getByText("API 成本")).toBeTruthy();
    const text = readFileSync(resolve(__dirname, "../page.module.css"), "utf8");
    // 数值列右对齐 + 等宽数字
    expect(text).toMatch(/\.right\s*\{\s*text-align:\s*right/);
    expect(text).toMatch(/\.mono\s*\{[\s\S]{0,200}font-variant-numeric:\s*tabular-nums/);
    // 手机重排：隐藏表头与桌面列，行内三栏，无横向滚动
    expect(text).toMatch(/\.usageHead\s*\{[^}]*display:\s*none/);
    expect(text).toMatch(/\.usageTokens\s*\{\s*display:\s*none/);
  });

  it("按功能展示真实 token（千分位）与已结算成本；无调用显示 0", async () => {
    await openWith();
    const section = usageSection();
    expect(within(section).getByText("126,840")).toBeTruthy();
    expect(within(section).getByText("41,280")).toBeTruthy();
    // 列表金额保留两位，详情保留完整精度
    expect(within(section).getByText("$0.84")).toBeTruthy(); // episode 843660
    // persona：确无 API 调用 → 0
    const rows = within(section).getAllByRole("button");
    const persona = rows[3];
    expect(within(persona).getByText("0")).toBeTruthy();
  });

  it("部分统计与暂无数据如实标注", async () => {
    await openWith();
    const section = usageSection();
    // synthesis 夹具为 partial
    expect(within(section).getByText("84,320")).toBeTruthy();
    expect(within(section).getAllByText("部分统计")).toHaveLength(2);
  });

  it("暂无数据状态展示占位而非虚构数值", async () => {
    const payload = grantPayload({
      usage: [
        { Entry: "episode", Tokens: 0, State: "missing" },
        { Entry: "synthesis", Tokens: 0, State: "none" },
        { Entry: "identity", Tokens: 41280, State: "full" },
        { Entry: "persona", Tokens: 0, State: "none" },
      ],
    });
    await openWith(payload);
    const section = usageSection();
    // 桌面读数与手机读数都如实标注缺失（同一状态处理）
    expect(within(section).getAllByText("暂无数据").length).toBeGreaterThanOrEqual(1);
  });

  it("手机读数同样携带完整性标记：部分统计不显示为精确总数", async () => {
    await openWith();
    const section = usageSection();
    // synthesis 夹具为 partial：手机读数（cost 单元格内的 mini 文本）带部分统计
    expect(within(section).getByText("84,320 tokens")).toHaveTextContent("部分统计");
  });

  it("当前方式体现授权：已启用档位的功能显示 API 优先", async () => {
    await openWith();
    const section = usageSection();
    // profiles: quick/quick-fast/identity/synthesis → 四个功能都有已启用档位
    const rows = within(section).getAllByRole("button");
    for (const [index, row] of rows.entries()) {
      expect(within(row).getAllByText([0, 3].includes(index) ? "部分档位 API 优先" : "API 优先").length).toBeGreaterThanOrEqual(1);
    }
  });

  it("被限制或未获档位的功能显示订阅方式", async () => {
    const payload = grantPayload({ profiles: ["identity", "synthesis"] });
    await openWith(payload);
    const section = usageSection();
    const rows = within(section).getAllByRole("button");
    // episode/persona 无已启用档位 → Codex 订阅
    expect(within(rows[0]).getAllByText("Codex 订阅").length).toBeGreaterThanOrEqual(1);
    expect(within(rows[3]).getAllByText("Codex 订阅").length).toBeGreaterThanOrEqual(1);
    // identity/synthesis 已启用 → API 优先
    expect(within(rows[2]).getAllByText("API 优先").length).toBeGreaterThanOrEqual(1);
  });

  it("列表与详情均不出现订阅调用次数", async () => {
    await openWith();
    const section = usageSection();
    expect(within(section).queryByText(/订阅 \d+ 次/)).toBeNull();
    expect(within(section).queryByText(/订阅调用次数。/)).toBeNull();
    // 打开详情
    clickTrusted(within(section).getAllByRole("button")[0]);
    const dialog = screen.getByRole("dialog", { name: /单集助手调用详情/ });
    expect(within(dialog).queryByText(/订阅 \d+ 次/)).toBeNull();
    fireEvent.click(within(dialog).getByText("档位与速度明细"));
    expect(within(dialog).queryByText(/订阅 · 请求.*次/)).toBeNull();
    expect(within(dialog).getByText("切换次数 · 1 次")).toBeTruthy();
  });
});

describe("功能详情（#712 T2）", () => {
  it("整行打开详情：方式、成本、token、待核账、速度与边界", async () => {
    await openWith();
    const section = usageSection();
    // 单集助手：有待核账 + Fast 实测 + 订阅未知速度
    clickTrusted(within(section).getAllByRole("button")[0]);
    const dialog = screen.getByRole("dialog", { name: /单集助手调用详情/ });
    expect(within(dialog).getByText(/API 成本 \$0.84366/)).toBeTruthy();
    expect(within(dialog).getByText("126,840")).toBeTruthy();
    expect(within(dialog).getByText(/\$0\.21 待核账费用/)).toBeTruthy();
    expect(within(dialog).getByText(/请求 Fast · 实际 Fast/)).toBeTruthy();
    expect(within(dialog).getByText(/订阅 · 请求 标准 · 实际 未知/)).toBeTruthy();
    expect(within(dialog).getByText(/仅已启用的档位可使用 API，联网研究仍使用订阅/)).toBeTruthy();
    // Escape 关闭并恢复焦点
    fireEvent.keyDown(document, { key: "Escape" });
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(document.activeElement?.textContent).toContain("单集助手");
  });

  it("缺失统计在详情中说明统计起点", async () => {
    const payload = grantPayload({
      usage: [
        { Entry: "episode", Tokens: 0, State: "missing" },
        { Entry: "synthesis", Tokens: 0, State: "none" },
        { Entry: "identity", Tokens: 41280, State: "full" },
        { Entry: "persona", Tokens: 0, State: "none" },
      ],
    });
    await openWith(payload);
    const section = usageSection();
    clickTrusted(within(section).getAllByRole("button")[0]);
    const dialog = screen.getByRole("dialog", { name: /单集助手调用详情/ });
    expect(
      within(dialog).getByText(/缺少完整的 token 回执/),
    ).toBeTruthy();
    expect(within(dialog).getByText(/新增请求会保存必要计数/)).toBeTruthy();
  });

  it("限制为仅订阅的功能在详情中说明后果且列表保持订阅方式", async () => {
    const payload = grantPayload();
    payload.entries = payload.entries!.map((row) =>
      row.Entry === "episode" ? { ...row, Restricted: true } : row,
    );
    await openWith(payload);
    const section = usageSection();
    clickTrusted(within(section).getAllByRole("button")[0]);
    const dialog = screen.getByRole("dialog", { name: /单集助手调用详情/ });
    expect(
      within(dialog).getByText(/已限制为仅使用订阅/),
    ).toBeTruthy();
    expect(within(dialog).getByText(/此页无法解除限制/)).toBeTruthy();
  });
});

it("接口缺失用量时保留真实成本，不虚构零消耗", async () => {
  await openWith(grantPayload({ usage: [] }));
  const row = within(usageSection()).getAllByRole("button")[0];
  expect(within(row).getByText("$0.84")).toBeTruthy();
  expect(within(row).getAllByText("暂无数据")).toHaveLength(2);
  clickTrusted(row);
  expect(within(screen.getByRole("dialog")).getByText("暂无数据")).toBeTruthy();
});

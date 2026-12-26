import React from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import AdminPage from "../page";
import {
  TOKEN,
  approveRoute,
  clickTrusted,
  fetchMock,
  getRoute,
  grantPayload,
  installSecureContext,
} from "../testing";

// 启用 API（#713 T3）：与登记分开的独立弹窗。五项风险确认、已验证档位
// 先标准后 Fast、待核账仅预留对应金额、启用后不可追加。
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

async function openWith(payload: Record<string, unknown>) {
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

const pilotOff = () =>
  grantPayload({
    pilot: false,
    profiles: null,
    snapshot: {
      ...grantPayload().snapshot,
      PilotUsed: 0,
      Pending: 0,
      Held: 0,
    },
  });

const RISK_LABELS = [
  /赠额没有其他使用方/,
  /无购买余额/,
  /强制限额/,
  /仅使用订阅额度/,
  /接受限额生效延迟/,
];

function confirmAllAndPick(profile = "人物识别 标准") {
  for (const label of RISK_LABELS) {
    fireEvent.click(screen.getByLabelText(label));
  }
  fireEvent.click(screen.getByLabelText(profile));
}

async function openEnable() {
  clickTrusted(screen.getByRole("button", { name: /^启用 API$/ }));
  await waitFor(() => {
    expect(screen.getByRole("dialog", { name: /启用本期 API 试点/ })).toBeTruthy();
  });
}

describe("启用 API（#713 T3）", () => {
  it("符合条件且未启用时，警示条提供独立启用入口；启用与保存余额分开", async () => {
    await openWith(pilotOff());
    expect(screen.getByRole("button", { name: /^启用 API$/ })).toBeTruthy();
    // 启用入口不在更新余额弹窗里
    clickTrusted(screen.getByRole("button", { name: /^更新余额$/ }));
    const balance = screen.getByRole("dialog", { name: /更新 API 余额/ });
    expect(within(balance).queryByRole("button", { name: /启用/ })).toBeNull();
    fireEvent.keyDown(document, { key: "Escape" });
  });

  it("本期已启用后不再提供启用入口（不可追加）", async () => {
    await openWith(grantPayload());
    expect(screen.queryByRole("button", { name: /^启用 API$/ })).toBeNull();
  });

  it("五项确认 + 至少一个档位才能启用；未满足时按钮禁用", async () => {
    await openWith(pilotOff());
    await openEnable();
    const enable = screen.getByRole("button", {
      name: /确认启用 API/,
    }) as HTMLButtonElement;
    expect(enable.disabled).toBe(true);
    for (const label of RISK_LABELS) {
      fireEvent.click(screen.getByLabelText(label));
    }
    expect(enable.disabled).toBe(true);
    fireEvent.click(screen.getByLabelText("快速 标准"));
    expect(enable.disabled).toBe(false);
  });

  it("先标准后 Fast：未选标准时 Fast 禁用；撤销标准连带清除 Fast", async () => {
    await openWith(pilotOff());
    await openEnable();
    const fast = screen.getByLabelText("快速 Fast") as HTMLInputElement;
    expect(fast.disabled).toBe(true);
    fireEvent.click(screen.getByLabelText("快速 标准"));
    expect(
      (screen.getByLabelText("快速 Fast") as HTMLInputElement).disabled,
    ).toBe(false);
    fireEvent.click(screen.getByLabelText("快速 Fast"));
    expect((screen.getByLabelText("快速 Fast") as HTMLInputElement).checked).toBe(
      true,
    );
    fireEvent.click(screen.getByLabelText("快速 标准"));
    expect((screen.getByLabelText("快速 Fast") as HTMLInputElement).checked).toBe(
      false,
    );
    expect(
      (screen.getByLabelText("快速 Fast") as HTMLInputElement).disabled,
    ).toBe(true);
  });

  it("待核账和在途仅占用预留，预算充足时可启用", async () => {
    const pending = pilotOff();
    pending.snapshot = { ...pending.snapshot!, Pending: 400000 };
    await openWith(pending);
    // 保留提醒，同时提供启用入口
    expect(screen.getByText(/待核账预留 .*已计入预算占用/)).toBeTruthy();
    expect(screen.getByRole("button", { name: /^启用 API$/ })).toBeTruthy();
    await openEnable();
    confirmAllAndPick();
    expect((screen.getByRole("button",{name:"确认启用 API"}) as HTMLButtonElement).disabled).toBe(false);
    cleanup();
    const empty = pilotOff();
    empty.snapshot = { ...empty.snapshot!, Pending: 22500000, Available: 0 };
    await openWith(empty);
    expect(screen.queryByRole("button", {name: /^启用 API$/})).toBeNull();
    cleanup();
    // 在途预留也只占用对应金额
    const held = pilotOff();
    held.snapshot = { ...held.snapshot!, Held: 120000 };
    await openWith(held);
    expect(screen.getByText(/在途预留 \$0.12 尚未结算/)).toBeTruthy();
    expect(screen.getByRole("button", { name: /^启用 API$/ })).toBeTruthy();
  });

  it("启用请求携带五项确认、所选档位与核对时点；拒绝时弹窗保留并内联说明", async () => {
    const payload = pilotOff();
    const mock = fetchMock([
      getRoute(payload),
      approveRoute(() => ({ status: 400, body: { error: "confirmation" } })),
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
    await openEnable();
    confirmAllAndPick();
    clickTrusted(screen.getByRole("button", { name: /确认启用 API/ }));
    await waitFor(() => {
      const call = mock.calls.find((c) => c.url.includes("/approve"));
      expect(call).toBeTruthy();
      const body = JSON.parse(call!.init!.body as string);
      expect(body.Exclusive).toBe(true);
      expect(body.NoPaid).toBe(true);
      expect(body.Limits).toBe(true);
      expect(body.PlanOnly).toBe(true);
      expect(body.AcceptRisk).toBe(true);
      expect(body.Profiles).toEqual(["identity"]);
      expect(body.Observed).toBe(payload.snapshot!.Observed);
      expect(body.ConfirmedCeiling).toBe(payload.snapshot!.Ceiling);
    });
    // 弹窗保留，错误内联呈现
    expect(screen.getByRole("dialog", { name: /启用本期 API 试点/ })).toBeTruthy();
    expect(within(screen.getByRole("dialog")).getByRole("alert")).toBeTruthy();
    // 勾选保留，可直接修正后重试
    expect(
      (screen.getByLabelText("人物识别 标准") as HTMLInputElement).checked,
    ).toBe(true);
    expect(mock.calls.filter((c) => c.url.includes("/approve"))).toHaveLength(1);
  });

  it("启用成功后弹窗关闭、显示成功反馈，档位呈现在高级设置中", async () => {
    const payload = pilotOff();
    const mock = fetchMock([
      getRoute(payload),
      approveRoute(() => ({
        status: 200,
        body: grantPayload({
          profiles: ["identity", "synthesis"],
          pilot: true,
        }),
      })),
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
    await openEnable();
    confirmAllAndPick("人物识别 标准");
    clickTrusted(screen.getByRole("button", { name: /确认启用 API/ }));
    await waitFor(() => {
      expect(screen.getByText("已启用本期试点。")).toBeTruthy();
      expect(document.activeElement).toBe(screen.getByRole("button", { name: "更新余额" }));
    });
    expect(screen.queryByRole("dialog")).toBeNull();
    // 高级设置内可见已启用档位（默认折叠，展开核对）
    fireEvent.click(screen.getByText("高级设置"));
    expect(screen.getByText(/人物识别 标准、长节目提炼 标准/)).toBeTruthy();
    // 启用入口消失
    expect(screen.queryByRole("button", { name: /^启用 API$/ })).toBeNull();
  });

  it("已紧急停用或服务端未就绪时阻断启用", async () => {
    await openWith(
      grantPayload({ stops: { Operator: true, Calibration: false } }),
    );
    expect(
      screen.getByText(/API 已紧急停用：全部入口的新 API 请求被阻止/),
    ).toBeTruthy();
    expect(screen.queryByRole("button", { name: /^启用 API$/ })).toBeNull();
  });

  it("取消与 Escape 关闭弹窗且不发出请求，焦点回到触发按钮", async () => {
    await openWith(pilotOff());
    const trigger = screen.getByRole("button", { name: /^启用 API$/ });
    trigger.focus();
    await openEnable();
    clickTrusted(screen.getByRole("button", { name: /^取消$/ }));
    expect(screen.queryByRole("dialog")).toBeNull();
    await waitFor(() => {
      expect(document.activeElement).toBe(trigger);
    });
    await openEnable();
    fireEvent.keyDown(document, { key: "Escape" });
    expect(screen.queryByRole("dialog")).toBeNull();
  });
});

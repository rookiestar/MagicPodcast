import React from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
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

async function openWith(payload: Record<string, unknown>) {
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
  /\$3 强制限额/,
  /仅使用订阅额度/,
  /接受限额生效延迟/,
];

function confirmAllAndPickProfile(profile = "人物识别 标准") {
  for (const label of RISK_LABELS) {
    fireEvent.click(screen.getByLabelText(label));
  }
  fireEvent.click(screen.getByLabelText(profile));
}

describe("试点授权与校准分离（#701）", () => {
  it("校准与试点授权分区呈现：授权面板独立于校准折叠区", async () => {
    await openWith(pilotOff());
    // 校准默认折叠
    expect((document.querySelector("details") as HTMLDetailsElement).open).toBe(
      false,
    );
    // 授权面板直接可见（未折叠）
    expect(screen.getByText("启用本期试点")).toBeTruthy();
    expect(screen.getByText("已通过双通道验证的档位")).toBeTruthy();
  });

  it("五项条件逐项确认；未全勾或未选档位时启用按钮禁用", async () => {
    await openWith(pilotOff());
    const enable = screen.getByRole("button", {
      name: /启用 \$3 试点/,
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
    const fast = screen.getByLabelText("快速 Fast") as HTMLInputElement;
    expect(fast.disabled).toBe(true);
    fireEvent.click(screen.getByLabelText("快速 标准"));
    expect(
      (screen.getByLabelText("快速 Fast") as HTMLInputElement).disabled,
    ).toBe(false);
    fireEvent.click(screen.getByLabelText("快速 Fast"));
    expect(
      (screen.getByLabelText("快速 Fast") as HTMLInputElement).checked,
    ).toBe(true);
    // 撤销标准 → Fast 一并清除并回到禁用
    fireEvent.click(screen.getByLabelText("快速 标准"));
    expect(
      (screen.getByLabelText("快速 Fast") as HTMLInputElement).checked,
    ).toBe(false);
    expect(
      (screen.getByLabelText("快速 Fast") as HTMLInputElement).disabled,
    ).toBe(true);
  });

  it("待核账或在途费用未决时禁用启用并给出核账提示", async () => {
    const pending = pilotOff();
    pending.snapshot = { ...pending.snapshot!, Pending: 400000 };
    await openWith(pending);
    expect(screen.getByText(/费用未决期间无法启用试点，请先核账/)).toBeTruthy();
    const btn = screen.getByRole("button", { name: /启用 \$3 试点/ });
    expect((btn as HTMLButtonElement).disabled).toBe(true);
  });

  it("在途预留（Held）未决同样禁用启用", async () => {
    const held = pilotOff();
    held.snapshot = { ...held.snapshot!, Held: 120000 };
    await openWith(held);
    expect(screen.getByText(/费用未决期间无法启用试点，请先核账/)).toBeTruthy();
  });

  it("启用请求携带五项确认、所选档位与核对时点；服务端拒绝时提示修正", async () => {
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
    clickTrusted(screen.getByRole("button", { name: /查看账本/ }));
    await waitFor(() => {
      expect(screen.getByText("已读取项目账本。")).toBeTruthy();
    });
    confirmAllAndPickProfile();
    clickTrusted(screen.getByRole("button", { name: /启用 \$3 试点/ }));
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
    });
    await waitFor(() => {
      expect(screen.getByText(/请逐项核对试点条件/)).toBeTruthy();
    });
  });

  it("试点启用成功后显示已选组合并移除授权面板", async () => {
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
    clickTrusted(screen.getByRole("button", { name: /查看账本/ }));
    await waitFor(() => {
      expect(screen.getByText("已读取项目账本。")).toBeTruthy();
    });
    confirmAllAndPickProfile("人物识别 标准");
    clickTrusted(screen.getByRole("button", { name: /启用 \$3 试点/ }));
    await waitFor(() => {
      expect(screen.getByText("已启用本期试点。")).toBeTruthy();
    });
    expect(screen.queryByText("启用本期试点")).toBeNull();
    expect(screen.getByText(/本期已选组合 · 人物识别 标准、长节目提炼 标准/)).toBeTruthy();
  });

  it("已紧急停用时不再呈现授权面板", async () => {
    const stoppedPayload = grantPayload({
      stops: { Operator: true, Calibration: false },
    });
    await openWith(stoppedPayload);
    expect(screen.queryByText("启用本期试点")).toBeNull();
    expect(screen.getByText("API 已紧急停用")).toBeTruthy();
  });

  it("赠额已到期时不再呈现授权面板", async () => {
    const expired = pilotOff();
    expired.snapshot = { ...expired.snapshot!, Expired: true, Available: 0 };
    await openWith(expired);
    expect(screen.queryByText("启用本期试点")).toBeNull();
    expect(screen.getAllByText(/赠额已到期/).length).toBeGreaterThan(0);
  });
});

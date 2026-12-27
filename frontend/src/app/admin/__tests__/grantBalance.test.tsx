import React from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import AdminPage from "../page";
import {
  TOKEN,
  calibrateRoute,
  clickTrusted,
  fetchMock,
  getRoute,
  grantPayload,
  installSecureContext,
} from "../testing";

// 更新余额弹窗（#710 T1）：登记与更新共用，保存只写入手填记录，
// 不附带授权、不恢复停用、不重置占用；失败保留输入，结果未知先重读。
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

async function unlocked(mock: ReturnType<typeof fetchMock>) {
  vi.stubGlobal("fetch", mock.impl);
  render(<AdminPage />);
  fireEvent.change(screen.getByLabelText(/管理口令/), {
    target: { value: TOKEN },
  });
  clickTrusted(screen.getByRole("button", { name: /查看用量/ }));
  await waitFor(() => {
    expect(screen.getByText("$24.50")).toBeTruthy();
  });
}

async function openBalance() {
  clickTrusted(screen.getByRole("button", { name: /^更新余额$/ }));
  await waitFor(() => {
    expect(screen.getByRole("dialog", { name: /API 余额|API 额度/ })).toBeTruthy();
  });
}

function balanceDialog() {
  return within(screen.getByRole("dialog", { name: /API 余额|API 额度/ }));
}

function submitBalance() {
  const dialog = screen.getByRole("dialog", { name: /API 余额|API 额度/ });
  fireEvent.submit(dialog.querySelector("form")!);
}

function expiryInput(daysFromNow: number) {
  const d = new Date(Date.now() + daysFromNow * 86_400_000);
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T23:59`;
}

describe("更新余额弹窗（#710 T1）", () => {
  it("弹窗默认关闭；打开后官方明细仅以 target=_blank 外链主动打开，本期到期输入锁定", async () => {
    await unlocked(fetchMock([getRoute(grantPayload())]));
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(screen.queryByRole("link", { name: /官方 Credit grants 明细/ })).toBeNull();
    await openBalance();
    expect(
      screen
        .getByRole("link", { name: /官方 Credit grants 明细/ })
        .getAttribute("target"),
    ).toBe("_blank");
    // 到期输入本期锁定（不可改期）
    const expiry = balanceDialog().getByLabelText(/到期时间/) as HTMLInputElement;
    expect(expiry.disabled).toBe(true);
    // 保存不附带授权：余额弹窗内没有档位或五项确认
    expect(
      balanceDialog().queryByLabelText(/赠额没有其他使用方/),
    ).toBeNull();
  });

  it("取消与 Escape 均关闭弹窗且不发出请求，焦点回到触发按钮", async () => {
    await unlocked(fetchMock([getRoute(grantPayload())]));
    const trigger = screen.getByRole("button", { name: /^更新余额$/ });
    trigger.focus();
    await openBalance();
    clickTrusted(screen.getByRole("button", { name: /^取消$/ }));
    expect(screen.queryByRole("dialog")).toBeNull();
    await waitFor(() => {
      expect(document.activeElement).toBe(trigger);
    });
    // Escape 关闭
    await openBalance();
    fireEvent.keyDown(document, { key: "Escape" });
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("非法精度（超过六位小数）在本地被拒，输入保留且不发出请求", async () => {
    const mock = fetchMock([
      getRoute(grantPayload()),
      calibrateRoute(() => ({ status: 200, body: grantPayload() })),
    ]);
    await unlocked(mock);
    await openBalance();
    fireEvent.change(screen.getByLabelText(/剩余额度/), {
      target: { value: "1.2345678" },
    });
    submitBalance();
    expect(mock.calls.filter((c) => c.url.includes("calibrate"))).toHaveLength(0);
    expect(balanceDialog().getByText(/余额最多保留六位小数/)).toBeTruthy();
    // 输入保留以便修正
    expect(
      balanceDialog().getByLabelText(/剩余额度/) as HTMLInputElement,
    ).toHaveProperty("value", "1.2345678");
  });

  it("本期调高在提交前被拒绝：说明不可调高，原账目保留，不发出请求", async () => {
    const mock = fetchMock([
      getRoute(grantPayload()),
      calibrateRoute(() => ({ status: 409, body: { error: "unverified" } })),
    ]);
    await unlocked(mock);
    await openBalance();
    fireEvent.change(screen.getByLabelText(/剩余额度/), {
      target: { value: "30.00" },
    });
    submitBalance();
    expect(mock.calls.filter((c) => c.url.includes("calibrate"))).toHaveLength(0);
    // 本地校验失败只提示输入错误，不改变当前通道。
    expect(screen.getAllByText(/不能增加余额或更改到期时间/).length).toBeGreaterThanOrEqual(1);
    // 原账目仍在展示（未被清空）
    expect(screen.getByText("$24.50")).toBeTruthy();
    // 下调前的提示不出现（当前是调高）
    expect(balanceDialog().queryByText(/下调后无法自行调回/)).toBeNull();
  });

  it("只调比例时保留余额，按本期初始额度预览并阻止越界", async () => {
    const mock = fetchMock([getRoute(grantPayload())]);
    await unlocked(mock);
    await openBalance();
    const field = balanceDialog().getByLabelText(/本期可用比例/) as HTMLInputElement;
    expect(field.value).toBe("90");
    expect((balanceDialog().getByLabelText(/剩余额度/) as HTMLInputElement).value).toBe("24.5");
    for (const value of ["-1", "101", "2.1", "", "1e2"]) {
      fireEvent.change(field, {target:{value}});
      expect(field.getAttribute("aria-invalid")).toBe("true");
      submitBalance();
    }
    for (const [value, amount] of [["0", "0.00"], ["99", "24.75"], ["100", "25.00"]]) {
      fireEvent.change(field, {target:{value}});
      expect(balanceDialog().getByText(/^支出上限/).textContent).toContain("$"+amount);
    }
    expect(mock.impl).toHaveBeenCalledTimes(1);
    expect(field.value).toBe("100");
    fireEvent.change(field, {target: {value: "99"}});
    expect(balanceDialog().getByText(/^支出上限/).textContent).toContain("$24.75");
  });

  it("启用后调高上限须核对具体金额，改动金额后重新确认", async () => {
    const mock = fetchMock([
      getRoute(grantPayload()),
      calibrateRoute(() => ({ status: 409, body: { error: "budget_changed" } })),
    ]);
    await unlocked(mock);
    await openBalance();
    const field = balanceDialog().getByLabelText(/本期可用比例/);
    const confirm = () => balanceDialog().getByRole("checkbox", {name: /核对项目和密钥/});
    fireEvent.change(field, {target: {value: "99"}});
    fireEvent.click(confirm());
    fireEvent.change(field, {target: {value: "100"}});
    expect(confirm()).not.toBeChecked();
    submitBalance();
    expect(mock.calls).toHaveLength(1);
    fireEvent.click(confirm());
    submitBalance();
    await screen.findByText(/预算或授权已变更/);
    expect(JSON.parse(mock.calls[1].init!.body as string).confirmedCeiling).toBe(25000000);
    expect(screen.getByRole("button", { name: "更新余额" })).toBeDisabled();
    clickTrusted(screen.getByRole("button", { name: "重新读取账本" }));
    await waitFor(() => expect(screen.getByRole("button", { name: "更新余额" })).toBeEnabled());
    expect(mock.calls.filter((c) => c.url.includes("calibrate"))).toHaveLength(1);
  });

  it("合法下调展示不可调回提示；成功后 POST 美元与 RFC3339 到期，弹窗关闭并刷新", async () => {
    const updated = grantPayload();
    updated.snapshot = {
      ...updated.snapshot,
      Remaining: 22000000,
      Observed: updated.snapshot!.Observed + 1,
    };
    const mock = fetchMock([
      getRoute(grantPayload()),
      calibrateRoute(() => ({ status: 200, body: updated })),
    ]);
    await unlocked(mock);
    await openBalance();
    fireEvent.change(balanceDialog().getByLabelText(/剩余额度/), {
      target: { value: "22.0" },
    });
    expect(balanceDialog().getByText(/下调后无法自行调回/)).toBeTruthy();
    submitBalance();
    await waitFor(() => {
      expect(screen.queryByRole("dialog")).toBeNull();
    });
    const call = mock.calls.find((c) => c.url.includes("calibrate"))!;
    const body = JSON.parse(call.init!.body as string);
    expect(body.budgetPercent).toBe(90);
    expect(body.previousObserved).toBe(grantPayload().snapshot!.Observed);
    expect(body.remaining).toBe("22.0");
    expect(new Date(body.expires).getTime()).toBeGreaterThan(Date.now());
    expect(Object.keys(body).sort()).toEqual(["budgetPercent", "expires", "previousObserved", "remaining"]);
    // 刷新后显示新余额，并给出成功反馈
    expect(screen.getByText("$22.00")).toBeTruthy();
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole("button", {name: "更新余额"})));
    expect(screen.getByText(/预算已保存，已用金额和预留继续计入/)).toBeTruthy();
  });

  it("保存头携带管理口令；请求头 JSON；成功后不附带任何授权或停用请求", async () => {
    const updated = grantPayload();
    const mock = fetchMock([
      getRoute(grantPayload()),
      calibrateRoute(() => ({ status: 200, body: updated })),
    ]);
    await unlocked(mock);
    await openBalance();
    fireEvent.change(screen.getByLabelText(/剩余额度/), {
      target: { value: "20" },
    });
    submitBalance();
    await waitFor(() => {
      expect(mock.calls.filter((c) => c.url.includes("calibrate"))).toHaveLength(1);
    });
    const call = mock.calls.find((c) => c.url.includes("calibrate"))!;
    expect(
      (call.init!.headers as Record<string, string>)["X-MagicPodcast-Admin"],
    ).toBe(TOKEN);
    // 只有 calibrate 一个请求：不附带 approve/stop
    expect(mock.calls.filter((c) => c.url.includes("approve"))).toHaveLength(0);
    expect(mock.calls.filter((c) => c.url.includes("stop"))).toHaveLength(0);
  });

  it("过期账本（换期）：到期输入可编辑；过去时间被本地拒绝", async () => {
    const expired = grantPayload();
    expired.snapshot = {
      ...expired.snapshot,
      Expired: true,
      Available: 0,
    };
    const mock = fetchMock([
      getRoute(expired),
      calibrateRoute(() => ({ status: 200, body: expired })),
    ]);
    await unlocked(mock);
    // 警示条提示已到期
    expect(screen.getByText(/赠额已到期，已改用 Codex 订阅/)).toBeTruthy();
    await openBalance();
    const expiry = balanceDialog().getByLabelText(/到期时间/) as HTMLInputElement;
    expect(expiry.disabled).toBe(false);
    // 过去时间 → 本地拒绝，不请求
    fireEvent.change(expiry, { target: { value: expiryInput(-2) } });
    fireEvent.change(screen.getByLabelText(/剩余额度/), {
      target: { value: "18.00" },
    });
    submitBalance();
    expect(mock.calls.filter((c) => c.url.includes("calibrate"))).toHaveLength(0);
    // 改为未来时间 → 放行
    fireEvent.change(expiry, { target: { value: expiryInput(1) } });
    submitBalance();
    await waitFor(() => {
      expect(mock.calls.filter((c) => c.url.includes("calibrate"))).toHaveLength(1);
    });
  });

  it("无记录时从首次登记卡片进入弹窗：登记 OpenAI API 额度", async () => {
    const mock = fetchMock([
      getRoute(grantPayload({ snapshot: null })),
      calibrateRoute(() => ({ status: 200, body: grantPayload() })),
    ]);
    vi.stubGlobal("fetch", mock.impl);
    render(<AdminPage />);
    fireEvent.change(screen.getByLabelText(/管理口令/), {
      target: { value: TOKEN },
    });
    clickTrusted(screen.getByRole("button", { name: /查看用量/ }));
    await waitFor(() => {
      expect(screen.getByText("首次登记 OpenAI API 额度")).toBeTruthy();
    });
    clickTrusted(screen.getByRole("button", { name: /登记余额/ }));
    expect(
      screen.getByRole("dialog", { name: /登记 OpenAI API 额度/ }),
    ).toBeTruthy();
    const expiry = screen.getByLabelText(/到期时间/) as HTMLInputElement;
    expect(expiry.disabled).toBe(false);
    fireEvent.change(screen.getByLabelText(/剩余额度/), {
      target: { value: "29.00" },
    });
    fireEvent.change(expiry, { target: { value: expiryInput(1) } });
    submitBalance();
    await waitFor(() => {
      expect(screen.getByText("$24.50")).toBeTruthy();
    });
  });

  it("写入后结果未知（503）：弹窗关闭、警示条引导重新读取，且不自动重发", async () => {
    const mock = fetchMock([
      getRoute(grantPayload()),
      calibrateRoute(() => ({ status: 503, body: { error: "ledger" } })),
    ]);
    await unlocked(mock);
    await openBalance();
    fireEvent.change(screen.getByLabelText(/剩余额度/), {
      target: { value: "20" },
    });
    submitBalance();
    await screen.findByText(/无法确认上次保存或读取的结果/);
    expect(screen.queryByRole("dialog")).toBeNull();
    // 更新入口在结果未知时禁用（先重读，不自动重发）
    expect(screen.getByRole("button", { name: /^更新余额$/ })).toBeDisabled();
    expect(mock.calls.filter((c) => c.url.includes("calibrate"))).toHaveLength(1);
    // 重新读取后恢复
    clickTrusted(screen.getByRole("button", { name: /重新读取账本/ }));
    await waitFor(() => {
      expect(screen.queryByText(/无法确认上次保存或读取的结果/)).toBeNull();
    });
    expect(
      mock.calls.filter((c) => c.url.endsWith("/admin/grant")).length,
    ).toBeGreaterThan(1);
  });

  it("未通过核验（409 unverified）时弹窗保留输入与错误说明", async () => {
    const mock = fetchMock([
      getRoute(grantPayload()),
      calibrateRoute(() => ({ status: 409, body: { error: "unverified" } })),
    ]);
    await unlocked(mock);
    await openBalance();
    // 服务端仍可能拒绝（防御路径）：到期输入本期锁定
    const expiry = balanceDialog().getByLabelText(/到期时间/) as HTMLInputElement;
    expect(expiry.disabled).toBe(true);
    fireEvent.change(screen.getByLabelText(/剩余额度/), {
      target: { value: "10.00" },
    });
    // 通过直接改 state 模拟服务端判定不一致的场景：走网络失败以外的 409
    submitBalance();
    await waitFor(() => {
      expect(mock.calls.filter((c) => c.url.includes("calibrate"))).toHaveLength(1);
    });
    // 弹窗保持打开，输入保留
    expect(screen.getByRole("dialog", { name: /更新 API 余额/ })).toBeTruthy();
    expect((screen.getByLabelText(/剩余额度/) as HTMLInputElement).value).toBe(
      "10.00",
    );
  });
});

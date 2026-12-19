import React from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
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

async function unlocked(mock: ReturnType<typeof fetchMock>) {
  vi.stubGlobal("fetch", mock.impl);
  render(<AdminPage />);
  fireEvent.change(screen.getByLabelText(/管理口令/), {
    target: { value: TOKEN },
  });
  clickTrusted(screen.getByRole("button", { name: /查看账本/ }));
  await waitFor(() => {
    expect(screen.getByText("已读取项目账本。")).toBeTruthy();
  });
}

function submitCalibration() {
  fireEvent.submit(document.querySelector("form")!);
}

function futureExpiry() {
  const d = new Date(Date.now() + 86400000);
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T23:59`;
}

describe("手动校准（#701）", () => {
  it("默认折叠；展开后官方明细仅以 target=_blank 外链主动打开", async () => {
    await unlocked(fetchMock([getRoute(grantPayload())]));
    expect(screen.queryByRole("link", {name: /官方赠额明细/})).toBeNull();
    clickTrusted(screen.getByRole("button", { name: /手动校准/ }));
    expect(screen.getByRole("button", {name: /收起校准/})).toHaveAttribute("aria-expanded", "true");
    const link = screen
      .getByRole("link", { name: /官方赠额明细/ })
      .getAttribute("target");
    expect(link).toBe("_blank");
    // 到期输入本期锁定（不可改期）
    const expiry = screen.getByLabelText(/到期时间/) as HTMLInputElement;
    expect(expiry.disabled).toBe(true);
  });

  it("读账未完成时仍可进入紧急停用确认", () => {
    vi.stubGlobal("fetch", vi.fn(() => new Promise(() => {})));
    render(<AdminPage />);
    fireEvent.change(screen.getByLabelText(/管理口令/), {target: {value: TOKEN}});
    clickTrusted(screen.getByRole("button", {name: /查看账本/}));
    expect(screen.getByRole("button", {name: /正在读取/})).toBeDisabled();
    clickTrusted(screen.getByRole("button", {name: /紧急停用 API/}));
    expect(screen.getByRole("button", {name: "确认停用"})).toBeEnabled();
  });

  it("写入后回读失败时先核对，不声称保留原账目，也不重复提交", async () => {
    const mock = fetchMock([
      getRoute(grantPayload()),
      calibrateRoute(() => ({status: 503, body: {error: "ledger"}})),
    ]);
    await unlocked(mock);
    clickTrusted(screen.getByRole("button", { name: /手动校准/ }));
    fireEvent.change(screen.getByLabelText(/剩余额度/), {target: {value: "20"}});
    submitCalibration();
    await screen.findByRole("button", {name: "重新读取账本"});
    expect(screen.queryByText(/原账目已保留/)).toBeNull();
    submitCalibration();
    expect(mock.calls.filter(c => c.url.includes("calibrate"))).toHaveLength(1);
  });

  it("非法精度（超过六位小数）在本地被拒，不发出请求", async () => {
    const mock = fetchMock([
      getRoute(grantPayload()),
      calibrateRoute(() => ({ status: 200, body: grantPayload() })),
    ]);
    await unlocked(mock);
    clickTrusted(screen.getByRole("button", { name: /手动校准/ }));
    fireEvent.change(screen.getByLabelText(/剩余额度/), {
      target: { value: "1.2345678" },
    });
    submitCalibration();
    expect(mock.calls.filter((c) => c.url.includes("calibrate"))).toHaveLength(
      0,
    );
    expect(screen.getByText(/余额最多保留六位小数/)).toBeTruthy();
  });

  it("合法下调成功保存：POST 体为美元与 RFC3339 到期，成功后刷新账本", async () => {
    const updated = grantPayload();
    updated.snapshot = {
      ...updated.snapshot,
      Remaining: 22000000,
      Observed: 1797671000000,
    };
    const mock = fetchMock([
      getRoute(grantPayload()),
      calibrateRoute(() => ({ status: 200, body: updated })),
    ]);
    await unlocked(mock);
    clickTrusted(screen.getByRole("button", { name: /手动校准/ }));
    fireEvent.change(screen.getByLabelText(/剩余额度/), {
      target: { value: "22.0" },
    });
    submitCalibration();
    await waitFor(() => {
      expect(screen.getByText("手填记录已保存到项目账本。")).toBeTruthy();
    });
    const call = mock.calls.find((c) => c.url.includes("calibrate"))!;
    const body = JSON.parse(call.init!.body as string);
    expect(body.remaining).toBe("22.0");
    expect(new Date(body.expires).getTime()).toBeGreaterThan(Date.now());
    // 刷新后显示新余额
    expect(screen.getByText("$22.00")).toBeTruthy();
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
    clickTrusted(screen.getByRole("button", { name: /手动校准/ }));
    const expiry = screen.getByLabelText(/到期时间/) as HTMLInputElement;
    expect(expiry.disabled).toBe(false);
    // 过去时间 → 本地拒绝，不请求
    fireEvent.change(expiry, {
      target: { value: "2020-01-01T00:00" },
    });
    fireEvent.change(screen.getByLabelText(/剩余额度/), {
      target: { value: "18.00" },
    });
    submitCalibration();
    expect(mock.calls.filter((c) => c.url.includes("calibrate"))).toHaveLength(
      0,
    );
    // 改为未来时间 → 放行
    fireEvent.change(expiry, { target: { value: futureExpiry() } });
    submitCalibration();
    await waitFor(() => {
      expect(mock.calls.filter((c) => c.url.includes("calibrate"))).toHaveLength(
        1,
      );
    });
  });

  it("本期调高被服务端拒绝（unverified）：原账目保留并提示可修正输入", async () => {
    const mock = fetchMock([
      getRoute(grantPayload()),
      calibrateRoute(() => ({ status: 409, body: { error: "unverified" } })),
    ]);
    await unlocked(mock);
    clickTrusted(screen.getByRole("button", { name: /手动校准/ }));
    fireEvent.change(screen.getByLabelText(/剩余额度/), {
      target: { value: "30.00" },
    });
    submitCalibration();
    await waitFor(() => {
      expect(
        screen.getByText(/原账目已保留，请修正输入后重试/),
      ).toBeTruthy();
    });
    // 原账目仍在展示（未被清空）
    expect(screen.getByText("$24.50")).toBeTruthy();
    // 校准未通过的持续警示也在
    expect(screen.getByText(/上次校准未通过/)).toBeTruthy();
  });
});

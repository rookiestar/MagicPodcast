import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, expect, it, vi } from "vitest";
import { PatrolCycles } from "../PatrolCycles";

const { get } = vi.hoisted(() => ({ get: vi.fn() }));
vi.mock("@/lib/api", () => ({ api: { get } }));

beforeEach(() => {
  get.mockReset();
});

const page = {
  start: "2026-12-21T00:00:00Z",
  end: "2026-12-24T00:00:00Z",
  checked: "2026-12-24T00:00:00Z",
  workflow_id: 6,
  workflows: [
    { id: 6, name: "日报" },
    { id: 8, name: "周报" },
  ],
  items: [
    {
      at: "2026-12-21T06:00:00Z",
      status: "caught_up",
      missed: true,
      job_id: 81,
      report_id: 32,
      from: "2026-12-21T00:00:00Z",
      until: "2026-12-23T10:00:00Z",
    },
    {
      at: "2026-12-22T06:00:00Z",
      status: "missing",
      missed: true,
      job_id: 0,
      report_id: 0,
    },
    { at: "2026-12-23T06:00:00Z", status: "missing", missed: true },
  ],
};
it("逐期查询并切换历史预览，不调用补跑", async () => {
  const plan = get
    .mockResolvedValueOnce({ data: { data: page } })
    .mockResolvedValueOnce({
      data: {
        data: {
          ...page,
          warning: "仅预览",
          items: [{ at: page.start, status: "unknown", reason: "旧排期缺失" }],
        },
      },
    })
    .mockResolvedValueOnce({
      data: { data: { ...page, workflow_id: 8, items: [] } },
    });
  render(<PatrolCycles />);
  expect(get).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole("button", { name: "逐期核对" }));
  await screen.findByText(/错过 3 期.*已补跑 1 期.*待处理 2 期/);
  expect(screen.queryByText("00")).toBeNull();
  expect(screen.getByText("报告 32").getAttribute("href")).toBe(
    "/workflows/6/reports/81",
  );
  fireEvent.change(screen.getByLabelText("执行状态"), {
    target: { value: "missing" },
  });
  expect(screen.queryByText("任务 81")).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: /30 天预览/ }));
  await screen.findByText("旧排期缺失");
  expect(screen.queryByText("任务 81")).toBeNull();
  expect(plan.mock.calls[1][0]).toContain("history=1");
  fireEvent.change(screen.getByRole("combobox", { name: /工作流/ }), {
    target: { value: "8" },
  });
  await waitFor(() => expect(get).toHaveBeenCalledTimes(3));
  expect(get.mock.calls[2][0]).toContain("workflow=8");
  expect(get.mock.calls[2][0]).toContain("history=1");
  await screen.findByText(/没有匹配期/);
});

it("翻页保持原日期和筛选条件，晚到的旧查询不会覆盖切换后的工作流", async () => {
  let finish!: (value: unknown) => void;
  get
    .mockResolvedValueOnce({
      data: { data: { ...page, next: page.items[2].at } },
    })
    .mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          finish = resolve;
        }),
    )
    .mockResolvedValueOnce({
      data: {
        data: { ...page, workflow_id: 8, items: [], warning: "本周已停用" },
      },
    });
  render(<PatrolCycles />);
  fireEvent.click(screen.getByRole("button", { name: "逐期核对" }));
  fireEvent.click(await screen.findByText(/继续查看/));
  await waitFor(() => expect(get).toHaveBeenCalledTimes(2));
  expect(decodeURIComponent(get.mock.calls[1][0])).toContain(
    "from=" + page.items[2].at,
  );
  fireEvent.change(screen.getByRole("combobox", { name: /工作流/ }), {
    target: { value: "8" },
  });
  await screen.findByText("本周已停用");
  finish({ data: { data: page } });
  await waitFor(() => expect(screen.queryByText("任务 81")).toBeNull());
});

it("单页失败原地重试，保留工作流、筛选条件和已经读到的期次", async () => {
  get
    .mockRejectedValueOnce(Error("offline"))
    .mockResolvedValueOnce({
      data: { data: { ...page, next: page.items[2].at } },
    })
    .mockRejectedValueOnce(Error("page timeout"))
    .mockResolvedValueOnce({
      data: {
        data: {
          ...page,
          items: [{ at: page.end, status: "missing", missed: true }],
        },
      },
    });
  render(<PatrolCycles />);
  fireEvent.click(screen.getByText("逐期核对"));
  fireEvent.click(await screen.findByText("重新读取"));
  await screen.findByText("任务 81");
  fireEvent.change(screen.getByLabelText("执行状态"), {
    target: { value: "missing" },
  });
  fireEvent.click(screen.getByText(/继续查看/));
  await screen.findByText("重试本页");
  expect(screen.getAllByText("漏跑", { selector: "strong" })).toHaveLength(2);
  fireEvent.click(screen.getByText("重试本页"));
  await screen.findByText(/错过 4 期.*待处理 3 期/);
  expect(screen.queryByText("任务 81")).toBeNull();
  expect(get.mock.calls[2][0]).toEqual(get.mock.calls[3][0]);
  expect(screen.getAllByText("漏跑", { selector: "strong" })).toHaveLength(3);
});

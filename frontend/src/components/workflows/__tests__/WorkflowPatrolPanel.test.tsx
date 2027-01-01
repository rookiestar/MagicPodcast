import { fireEvent, render, screen, cleanup } from "@testing-library/react";
import { expect, it, vi, beforeEach, afterEach } from "vitest";
import WorkflowPatrolPanel from "../WorkflowPatrolPanel";

afterEach(() => {
  cleanup();
  get.mockReset();
  post.mockReset();
});
beforeEach(() => {
  HTMLDialogElement.prototype.showModal = function () {
    this.open = true;
  };
});

const { get, post } = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn() }));
vi.mock("@/lib/api", () => ({ api: { get, post }, handleVoidResponse: vi.fn() }));

it("区分加载、读取失败和空态，刷新失败保留原有异常", async () => {
  const data = {
    items: [
      {
        id: 1,
        workflow_id: 5,
        job_id: 6,
        report_id: 7,
        impact: "摘要未生成",
        kind_label: "摘要失败",
        last_seen_at: "2026-12-20T00:00:00Z",
      },
    ],
    patrol_failures: 0,
  };
  get
    .mockRejectedValueOnce(new Error())
    .mockResolvedValueOnce({ data: { data } })
    .mockRejectedValueOnce(new Error())
    .mockResolvedValueOnce({ data: { data: { ...data, items: [] } } });
  post.mockRejectedValueOnce(new Error()).mockResolvedValueOnce({});
  render(<WorkflowPatrolPanel />);
  expect(screen.getByRole("status")).toBeTruthy();
  await screen.findByRole("alert");
  fireEvent.click(screen.getAllByText("重新读取")[0]);
  fireEvent.click(await screen.findByText("全部巡检"));
  fireEvent.click(await screen.findByText(/工作流 #5/, { selector: ".ps-row span" }));
  await screen.findByText("摘要未生成", { selector: "summary span" });
  expect(screen.getByText("打开报告").getAttribute("href")).toBe("/workflows/5/reports/6");
  fireEvent.click(screen.getByText("全部巡检", { selector: "dialog button" }));
  fireEvent.click(screen.getByText("立即巡检"));
  await screen.findByRole("alert");
  fireEvent.click(screen.getByText("立即巡检"));
  await screen.findByText(/巡检结果读取失败/);
  expect(screen.getByText(/工作流 #5/, { selector: "strong" })).toBeTruthy();
  fireEvent.click(screen.getAllByText("重新读取")[0]);
  await vi.waitFor(() => expect(screen.queryByRole("alert")).toBeNull());
  expect(screen.queryByText("摘要未生成")).toBeNull();
});

it("按期展开，区分抓取和巡检次数，打开原报告与后续收录报告", async () => {
  const period = {
    workflow_id: 6,
    id: 21,
    kind: "feed_failed",
    reason: "可见列表超时",
    impact: "本期节目缺失",
    kind_label: "节目抓取失败",
    category: "recovering",
    job_id: 1250,
    report_id: 5,
    included_job_id: 1255,
    included_report_id: 8,
    occurrences: 4,
    reviews: 1,
    last_seen_at: "2026-12-20T00:00:00Z",
  };
  const data = {
    items: [{ ...period, periods: [period, { ...period, id: 25, job_id: 1260 }] }],
    patrol_failures: 0,
    counts: {
      open: 52,
      new: 5,
      ongoing: 47,
      manual: 7,
      recovering: 35,
      checking: 10,
      resolved: 4,
      performance: 1,
    },
    groups: 51,
    next: "fixture",
  };
  get.mockResolvedValueOnce({ data: { data } }).mockResolvedValueOnce({
    data: {
      data: {
        ...data,
        next: "",
        items: [
          {
            ...period,
            id: 90,
            job_id: 1310,
            impact: "第 51 组",
            periods: [{ ...period, id: 90, job_id: 1310 }],
          },
        ],
      },
    },
  });
  const { container } = render(<WorkflowPatrolPanel />);
  fireEvent.click(await screen.findByText("全部巡检"));
  expect(screen.getByText(/未解决 52/, { selector: ".ps-meta" })).toBeTruthy();
  const rows = container.querySelectorAll(".ps-row");
  expect(rows).toHaveLength(2);
  fireEvent.click(rows[0]);
  expect(screen.getByText(/巡检检出 4/)).toBeTruthy();
  expect(screen.getByText(/已复查 1/)).toBeTruthy();
  expect(screen.getByText("核对收录报告").getAttribute("href")).toBe("/workflows/6/reports/1255");
  fireEvent.click(screen.getByText("全部巡检", { selector: "dialog button" }));
  fireEvent.click(screen.getByRole("button", { name: "加载下一页", hidden: true }));
  await vi.waitFor(() => expect(container.querySelectorAll(".ps-row")).toHaveLength(3));
});

it("同一期按处置状态分组，人工核对直接打开，历史独立展示", async () => {
  const base = {
    workflow_id: 11,
    job_id: 21,
    report_id: 20,
    kind: "feed_failed",
    category: "manual",
    impact: '节目 "健康节目" 抓取失败',
    last_seen_at: "2026-12-20T00:00:00Z",
  };
  const items = [
    { ...base, id: 1, entries: [{ episode_id: 10 }] },
    { ...base, id: 2, entries: [{ episode_id: 11 }] },
    {
      ...base,
      id: 3,
      included_report_id: 20,
      category: "checking",
      pending: 0,
      entries: [{ episode_id: 12, verified: true, job_id: 21 }],
    },
    { ...base, id: 4, category: "checking", pending: 0, entries: [{ episode_id: 13 }] },
    { ...base, id: 5, category: "resolved" },
  ];
  get.mockResolvedValueOnce({ data: { data: { items, patrol_failures: 0 } } });
  const { container } = render(<WorkflowPatrolPanel workflows={[{ id: 11, name: "健康周报" }]} />);
  await screen.findByText(/健康周报 · 2 集待核对/);
  fireEvent.click(screen.getByText("核对单集"));
  expect(container.querySelectorAll("details")).toHaveLength(2);
  fireEvent.click(screen.getByText("全部巡检", { selector: "dialog button" }));
  expect(container.querySelectorAll(".ps-row")).toHaveLength(3);
  expect(screen.getByText("1 集已收录")).toBeTruthy();
  fireEvent.click(screen.getByText("历史"));
  fireEvent.click(container.querySelector(".ps-row")!);
  expect(container.querySelector("details")).toBeTruthy();
  expect(container.querySelectorAll(".ps-row")).toHaveLength(0);
});

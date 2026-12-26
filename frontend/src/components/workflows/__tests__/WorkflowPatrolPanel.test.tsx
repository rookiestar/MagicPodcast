import { fireEvent, render, screen } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import WorkflowPatrolPanel from "../WorkflowPatrolPanel";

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
  fireEvent.click(screen.getByText("重新读取"));
  await screen.findByText("摘要未生成");
  expect(screen.getByText("打开报告").getAttribute("href")).toBe("/workflows/5/reports/6");
  fireEvent.click(screen.getByText("立即巡检"));
  await screen.findByText(/本次巡检未完成/);
  fireEvent.click(screen.getByText("立即巡检"));
  await screen.findByText(/巡检结果读取失败/);
  expect(screen.getByText("摘要未生成")).toBeTruthy();
  fireEvent.click(screen.getByText("重新读取"));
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
    counts: { open: 52, new: 5, ongoing: 47, manual: 7, recovering: 35, checking: 10, resolved: 4, performance: 1 },
    groups: 51,
    next: "fixture",
  };
  get
    .mockResolvedValueOnce({ data: { data } })
    .mockResolvedValueOnce({
      data: {
        data: {
          ...data,
          next: "",
          items: [{ ...period, id: 90, impact: "第 51 组", periods: [{ ...period, id: 90 }] }],
        },
      },
    });
  const { container } = render(<WorkflowPatrolPanel />);
  await screen.findByText(/未解决 52/);
  fireEvent.click(container.querySelector("summary")!);
  expect(screen.getByText(/抓取失败 2/)).toBeTruthy();
  expect(screen.getAllByText(/巡检检出 4/)).toHaveLength(2);
  expect(screen.getAllByText(/已复查 1/)).toHaveLength(2);
  expect(screen.getAllByText("核对收录报告")[0].getAttribute("href")).toBe("/workflows/6/reports/1255");
  fireEvent.click(screen.getByText(/显示其余/));
  fireEvent.click(screen.getByRole("button", { name: "加载下一页" }));
  await screen.findByText(/第 51 组/);
  expect(container.querySelectorAll("summary")).toHaveLength(2);
});

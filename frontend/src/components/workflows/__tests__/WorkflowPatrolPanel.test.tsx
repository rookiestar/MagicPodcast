import { fireEvent, render, screen } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import WorkflowPatrolPanel from "../WorkflowPatrolPanel";

const { get, post } = vi.hoisted(() => ({ get: vi.fn(), post: vi.fn() }));
vi.mock("@/lib/api", () => ({ api: { get, post }, handleVoidResponse: vi.fn() }));

it("区分加载、读取失败和空态，刷新失败保留原有异常", async () => {
  const data = { items: [{ id: 1, workflow_id: 5, job_id: 6, report_id: 7,
    impact: "摘要未生成", kind_label: "摘要失败", last_seen_at: "2026-12-20T00:00:00Z" }], patrol_failures: 0 };
  get.mockRejectedValueOnce(new Error()).mockResolvedValueOnce({ data: { data } })
    .mockRejectedValueOnce(new Error()).mockResolvedValueOnce({ data: { data: { ...data, items: [] } } });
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

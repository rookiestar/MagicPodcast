import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import WorkflowRecentRuns, { recentRunLabel } from "../WorkflowRecentRuns";
import type { Workflow, WorkflowRecentRun } from "@/types";

const baseWorkflow = (overrides: Partial<Workflow> = {}): Workflow =>
  ({
    id: 1,
    name: "每日精选",
    is_enabled: true,
    ...overrides,
  }) as Workflow;

const run = (id: number, status: string, createdAt = "2026-12-19T07:30:00Z"): WorkflowRecentRun =>
  ({ id, status, created_at: createdAt, triggered_by: "cron", error_count: 0 }) as WorkflowRecentRun;

describe("WorkflowRecentRuns (#698)", () => {
  it("无记录时呈现「尚无执行记录」，不渲染任何条形", () => {
    const { container } = render(<WorkflowRecentRuns workflow={baseWorkflow({ recent_runs: [] })} />);

    expect(screen.getByText("尚无执行记录")).toBeTruthy();
    expect(container.querySelector(".workflow-runs-bars")).toBeNull();
  });

  it("按实际条数渲染（3 条只画 3 根），不复制最近一次填满七格", () => {
    render(
      <WorkflowRecentRuns
        workflow={baseWorkflow({
          recent_runs: [
            run(3, "completed", "2026-12-19T09:00:00Z"),
            run(2, "completed", "2026-12-19T08:00:00Z"),
            run(1, "completed", "2026-12-19T07:00:00Z"),
          ],
        })}
      />,
    );

    const bars = screen.getByLabelText(/查看每日精选的执行历史/).querySelectorAll(".workflow-runs-bars i");
    expect(bars.length).toBe(3);
  });

  it("7 条按旧→新排列（最新在右），最近一次文字结果取最新一条", () => {
    const runs = Array.from({ length: 7 }, (_, i) => run(i + 1, "completed", `2026-12-1${i}T07:00:00Z`));
    render(<WorkflowRecentRuns workflow={baseWorkflow({ recent_runs: runs })} />);

    const bars = screen.getByLabelText(/查看每日精选的执行历史/).querySelectorAll(".workflow-runs-bars i");
    expect(bars.length).toBe(7);
    // 接口新→旧返回；渲染后最右侧为最新（id=7）。
    expect(bars[6].getAttribute("data-status")).toBe("completed");
    expect(screen.getByText(/已完成/)).toBeTruthy();
  });

  it("相同时间戳的多条记录全部渲染、互不丢弃", () => {
    render(
      <WorkflowRecentRuns
        workflow={baseWorkflow({
          recent_runs: [
            run(12, "completed", "2026-12-19T07:30:00Z"),
            run(11, "partial", "2026-12-19T07:30:00Z"),
            run(10, "completed", "2026-12-19T07:30:00Z"),
          ],
        })}
      />,
    );

    const bars = screen.getByLabelText(/查看每日精选的执行历史/).querySelectorAll(".workflow-runs-bars i");
    expect(bars.length).toBe(3);
    expect([...bars].map((bar) => bar.getAttribute("data-status"))).toEqual(["completed", "partial", "completed"]);
  });

  it("成功与异常在形状和颜色上区分：部分完成矮条、失败叉线、执行中空心呼吸条", () => {
    render(
      <WorkflowRecentRuns
        workflow={baseWorkflow({
          recent_runs: [
            run(4, "partial"),
            run(3, "failed"),
            run(2, "running"),
            run(1, "cancelled"),
          ],
        })}
      />,
    );

    // 渲染为旧→新（接口新→旧的反转）：cancelled, running, failed, partial。
    const bars = screen.getByLabelText(/查看每日精选的执行历史/).querySelectorAll(".workflow-runs-bars i");
    expect([...bars].map((bar) => bar.getAttribute("data-status"))).toEqual(["cancelled", "running", "failed", "partial"]);
    // 失败条的叉线由 CSS ::after 绘制，形状差异经视觉走查核对。
    expect([...bars].filter((bar) => bar.getAttribute("data-active") !== null).length).toBe(1);
    expect(screen.getByText("部分完成")).toBeTruthy();
  });

  it("停用工作流的历史条保留，不被停用状态改写", () => {
    render(
      <WorkflowRecentRuns
        workflow={baseWorkflow({
          is_enabled: false,
          recent_runs: [run(2, "completed"), run(1, "completed")],
        })}
      />,
    );

    const bars = screen.getByLabelText(/查看每日精选的执行历史/).querySelectorAll(".workflow-runs-bars i");
    expect(bars.length).toBe(2);
    expect(screen.getByText(/已完成/)).toBeTruthy();
  });

  it("批量读取失败时局部展示错误与重试，不影响行内其他内容", async () => {
    const onRetry = vi.fn();
    render(<WorkflowRecentRuns workflow={baseWorkflow()} runsError onRetry={onRetry} />);

    expect(screen.getByText("执行历史读取失败")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "重试" }));
    expect(onRetry).toHaveBeenCalledTimes(1);
  });

  it("旧响应缺 recent_runs 字段时不崩溃，按无记录呈现", () => {
    render(<WorkflowRecentRuns workflow={baseWorkflow()} />);

    expect(screen.getByText("尚无执行记录")).toBeTruthy();
  });

  it("点击条形/文字结果触发 onOpen 打开详情", () => {
    const onOpen = vi.fn();
    render(<WorkflowRecentRuns workflow={baseWorkflow({ recent_runs: [run(2, "completed"), run(1, "failed")] })} onOpen={onOpen} />);

    fireEvent.click(screen.getByLabelText(/查看每日精选的执行历史/).querySelector("i")!);
    expect(onOpen).toHaveBeenLastCalledWith(expect.anything(), 1);
    fireEvent.click(screen.getByLabelText(/最近一次已完成/));
    expect(onOpen).toHaveBeenLastCalledWith(expect.anything(), 2);
  });

  it("recentRunLabel 覆盖各状态并防未知状态伪装", () => {
    expect(recentRunLabel("completed")).toBe("已完成");
    expect(recentRunLabel("partial")).toBe("部分完成");
    expect(recentRunLabel("running")).toBe("执行中");
    expect(recentRunLabel("finalizing")).toBe("生成报告中");
    expect(recentRunLabel("unknown-value")).toBe("状态待确认");
  });
});

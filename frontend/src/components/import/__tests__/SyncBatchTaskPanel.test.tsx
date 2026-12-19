import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import SyncBatchTaskPanel from "../SyncBatchTaskPanel";
import { syncBatchApi, type SyncBatchTask } from "@/lib/api/syncBatch";

// #700：同步分区批次面板——404 静默视为无任务、读取失败给重试、
// 已检查 100% 但有失败不得显示全成功、逐档进度异常先行。

vi.mock("@/lib/api/syncBatch", () => ({
  syncBatchApi: {
    latest: vi.fn(),
    cancel: vi.fn(),
    retry: vi.fn(),
  },
}));

const latestMock = vi.mocked(syncBatchApi.latest);
const retryMock = vi.mocked(syncBatchApi.retry);

function task(overrides: Partial<SyncBatchTask> & { id: number }): SyncBatchTask {
  return {
    kind: "subscriptions",
    status: "completed",
    trigger: "manual",
    total_podcasts: 0,
    success_podcasts: 0,
    failed_podcasts: 0,
    skipped_podcasts: 0,
    no_update_podcasts: 0,
    pending_podcasts: 0,
    created_episodes: 0,
    updated_episodes: 0,
    podcast_progress: [],
    ...overrides,
  };
}

beforeEach(() => {
  vi.clearAllMocks();
  Object.defineProperty(window, "confirm", { configurable: true, writable: true, value: vi.fn(() => true) });
});

describe("SyncBatchTaskPanel（最近同步任务）", () => {
  it("treats 404 as no-task silently instead of a network error", async () => {
    latestMock.mockResolvedValue(null);
    render(<SyncBatchTaskPanel />);

    // 无任务有专属说明，不用红色报错，也不提供重试按钮。
    await screen.findByTestId("sync-batch-empty");
    expect(screen.getByTestId("sync-batch-empty")).toHaveTextContent("尚无同步批量任务");
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "重试" })).not.toBeInTheDocument();
  });

  it("enters error state on a later failed refresh after 404 no-task (#705 review)", async () => {
    // 首次 404 = 无任务（ready）；同步开始后 refreshKey 触发的再次查询
    // 真实失败时，必须显示错误与重试，不得停留在「尚无同步批量任务」。
    latestMock.mockResolvedValue(null);
    const view = render(<SyncBatchTaskPanel refreshKey={0} />);
    await screen.findByTestId("sync-batch-empty");

    latestMock.mockRejectedValue(new Error("查询同步任务失败"));
    view.rerender(<SyncBatchTaskPanel refreshKey={1} />);

    await screen.findByRole("alert");
    expect(screen.getByRole("button", { name: "重试" })).toBeInTheDocument();
    expect(screen.queryByTestId("sync-batch-empty")).not.toBeInTheDocument();
  });

  it("shows a load error with retry when the latest query fails", async () => {
    latestMock.mockRejectedValue(new Error("查询同步任务失败"));
    render(<SyncBatchTaskPanel />);

    await screen.findByRole("alert");
    expect(screen.getByRole("button", { name: "重试" })).toBeInTheDocument();

    // 重试成功后呈现无任务态。
    latestMock.mockResolvedValue(null);
    await userEvent.setup().click(screen.getByRole("button", { name: "重试" }));
    await screen.findByTestId("sync-batch-empty");
  });

  it("never reports full success when all checked but failures exist", async () => {
    latestMock.mockResolvedValue(
      task({
        id: 7,
        status: "partial",
        total_podcasts: 30,
        success_podcasts: 24,
        failed_podcasts: 2,
        skipped_podcasts: 1,
        no_update_podcasts: 3,
        pending_podcasts: 0,
        created_episodes: 34,
        updated_episodes: 14,
        error_message: "2 档失败、1 档来源受限；已提交内容保留",
        podcast_progress: [
          { id: 1, title: "甲", status: "done", created: 3 },
          { id: 2, title: "乙", status: "failed", errors: 2 },
          { id: 3, title: "丙", status: "restricted" },
        ],
      }),
    );
    render(<SyncBatchTaskPanel />);

    const panel = await screen.findByTestId("sync-batch-panel");
    expect(panel).toHaveAttribute("data-task-status", "partial");
    // 已检查 100% 但未完成数与原因仍明确呈现，绝不显示「所有节目均已处理」。
    expect(panel).toHaveTextContent("已检查 30 / 30 档");
    expect(panel).toHaveTextContent("未完成 3 档");
    expect(panel).toHaveTextContent("已检查全部 30 档节目");
    expect(panel).toHaveTextContent("2 档失败、1 档来源受限；已提交内容保留");
    expect(within(panel).queryByText("所有节目均已处理。")).not.toBeInTheDocument();
    expect(within(panel).getByRole("progressbar")).toHaveAttribute("aria-valuenow", "100");
    // 重试入口只针对未完成档（failed + restricted = 2）。
    expect(within(panel).getByRole("button", { name: /重试未完成项（2）/ })).toBeInTheDocument();
  });

  it("orders abnormal podcasts first in the expanded per-podcast progress", async () => {
    const user = userEvent.setup();
    latestMock.mockResolvedValue(
      task({
        id: 8,
        status: "partial",
        total_podcasts: 5,
        success_podcasts: 2,
        failed_podcasts: 1,
        skipped_podcasts: 1,
        pending_podcasts: 1,
        created_episodes: 2,
        updated_episodes: 0,
        podcast_progress: [
          { id: 1, title: "先完成的", status: "done", created: 2 },
          { id: 2, title: "随后的无更新", status: "no_update" },
          { id: 3, title: "靠后的失败", status: "failed", errors: 1 },
          { id: 4, title: "更晚的受限", status: "restricted" },
          { id: 5, title: "未处理的", status: "pending" },
        ],
      }),
    );
    render(<SyncBatchTaskPanel />);

    const panel = await screen.findByTestId("sync-batch-panel");
    await user.click(within(panel).getByRole("button", { name: /逐档进度（3 档未完成\/异常）/ }));

    const rows = Array.from(panel.querySelectorAll("[data-progress-status]"));
    // 异常（失败/受限/未处理）在前，无更新与已完成的收尾。
    expect(rows.map((row) => row.getAttribute("data-progress-status"))).toEqual([
      "failed",
      "restricted",
      "pending",
      "no_update",
      "done",
    ]);
    expect(rows[0]).toHaveTextContent("靠后的失败");
  });

  it("retries only unfinished podcasts after explicit confirmation", async () => {
    const user = userEvent.setup();
    latestMock.mockResolvedValue(
      task({
        id: 9,
        status: "cancelled",
        total_podcasts: 4,
        success_podcasts: 1,
        failed_podcasts: 1,
        skipped_podcasts: 1,
        pending_podcasts: 1,
        created_episodes: 1,
        updated_episodes: 0,
        error_message: "已取消；已提交内容保留",
        podcast_progress: [
          { id: 1, title: "甲", status: "done" },
          { id: 2, title: "乙", status: "failed" },
          { id: 3, title: "丙", status: "skipped" },
          { id: 4, title: "丁", status: "pending" },
        ],
      }),
    );
    retryMock.mockResolvedValue(
      task({ id: 9, status: "queued", total_podcasts: 4, pending_podcasts: 3, podcast_progress: [] }),
    );
    render(<SyncBatchTaskPanel />);

    const panel = await screen.findByTestId("sync-batch-panel");
    // 取消态明确说明已提交内容保留。
    expect(panel).toHaveTextContent("已取消；已提交的内容已保留。");

    await user.click(within(panel).getByRole("button", { name: /重试未完成项（3）/ }));
    expect(window.confirm).toHaveBeenCalledWith("确定重试同步任务 #9？只补未完成节目，已完成节目保留。");
    await waitFor(() => {
      expect(retryMock).toHaveBeenCalledTimes(1);
    });
  });
});

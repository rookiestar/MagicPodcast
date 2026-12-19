import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import type { ReactNode } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import ImportPageClient from "../ImportPageClient";
import { syncApi } from "@/lib/api";
import { importTasksApi, type ImportPreview } from "@/lib/api/importTasks";
import { toast } from "@/lib/toast";

// #696 M1：导入订阅独立分区。同步行为见 src/app/sync/__tests__/page.test.tsx，
// 旧地址 /import?tab=sync 的重定向见 redirect.test.tsx。
vi.mock("@/components/layout/PageLayout", () => ({
  default: ({ children, className }: { children: ReactNode; className?: string }) => (
    <div className={className}>{children}</div>
  ),
}));

vi.mock("@/lib/api", () => ({
  syncApi: {
    importOPMLSSE: vi.fn(),
  },
}));

vi.mock("@/lib/api/importTasks", () => ({
  CONFIRMABLE_KINDS: new Set(["collection", "deleted"]),
  RETRY_CONFIRMATION_TEXT: "RETRY IMPORT",
  importTasksApi: {
    previewImportOPML: vi.fn(),
    fetchLatestImportTask: vi.fn(),
    fetchImportTask: vi.fn(),
    fetchTaskNewPodcasts: vi.fn(),
    retryImportTask: vi.fn(),
  },
}));

vi.mock("@/lib/toast", () => ({
  toast: {
    warning: vi.fn(),
  },
}));

const memoryStorage = new Map<string, string>();
const importOPMLSSE = vi.mocked(syncApi.importOPMLSSE);
const toastWarning = vi.mocked(toast.warning);
const previewImportOPML = vi.mocked(importTasksApi.previewImportOPML);
const fetchLatestImportTask = vi.mocked(importTasksApi.fetchLatestImportTask);
const fetchTaskNewPodcasts = vi.mocked(importTasksApi.fetchTaskNewPodcasts);
const retryImportTask = vi.mocked(importTasksApi.retryImportTask);

function successfulPreview(): ImportPreview {
  return {
    total: 1,
    entries: [
      { xml_url: "https://example.com/a.xml", title: "A", kind: "new" },
    ],
    new_count: 1,
    existing_count: 0,
    collection_count: 0,
    deleted_count: 0,
    invalid_count: 0,
    duplicate_merged_count: 0,
  };
}

function installLocalStorageMock() {
  memoryStorage.clear();

  const localStorageMock = {
    getItem: vi.fn((key: string) => memoryStorage.get(key) ?? null),
    setItem: vi.fn((key: string, value: string) => {
      memoryStorage.set(key, value);
    }),
    removeItem: vi.fn((key: string) => {
      memoryStorage.delete(key);
    }),
    clear: vi.fn(() => {
      memoryStorage.clear();
    }),
  };

  Object.defineProperty(globalThis, "localStorage", {
    value: localStorageMock,
    configurable: true,
  });
  Object.defineProperty(window, "localStorage", {
    value: localStorageMock,
    configurable: true,
  });
}

describe("ImportPage（导入订阅分区）", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    window.history.replaceState({}, "", "/import");
    Object.defineProperty(window, "confirm", {
      configurable: true,
      writable: true,
      value: vi.fn(() => true),
    });
    Object.defineProperty(window, "prompt", {
      configurable: true,
      writable: true,
      value: vi.fn((message: string) =>
        message.includes("IMPORT OPML") ? "IMPORT OPML" : "SYNC ALL",
      ),
    });
    installLocalStorageMock();
    localStorage.clear();
    fetchLatestImportTask.mockResolvedValue({
      success: true,
      task: null,
      entries: [],
    });
    fetchTaskNewPodcasts.mockResolvedValue({
      success: true,
      task_id: 0,
      total: 0,
      podcasts: [],
    });
    previewImportOPML.mockResolvedValue(successfulPreview());
  });

  it("does not start any import or sync merely by mounting the zone", () => {
    render(<ImportPageClient />);
    expect(importOPMLSSE).not.toHaveBeenCalled();
    expect(previewImportOPML).not.toHaveBeenCalled();
  });

  it("confirms interrupted-task retry in the page instead of using window.prompt", async () => {
    fetchLatestImportTask.mockResolvedValue({
      success: true,
      task: {
        id: 1,
        status: "interrupted",
        file_name: "cosmos.opml",
        total: 2,
        processed: 1,
        success_count: 1,
        pending_count: 0,
        conflict_count: 0,
        merged_count: 0,
        unchanged_count: 0,
        skipped_count: 0,
        failed_count: 0,
        error_message: "",
        started_at: "2026-09-16T00:00:00Z",
      },
      entries: [{ title: "未完成节目", feed_url: "https://example.com/unprocessed.xml", outcome: "unprocessed" }],
    });
    retryImportTask.mockResolvedValue({
      success: true,
      task_id: 2,
      parent_task_id: 1,
      message: "重试完成",
      total_podcasts: 1,
      success_count: 1,
      failed_count: 0,
      stub_podcasts: 0,
      entries: [],
    });

    render(<ImportPageClient />);
    const retry = await screen.findByRole("button", { name: "继续未完成条目（1 条）" });
    fireEvent.click(retry);

    expect(screen.getByRole("dialog")).toBeInTheDocument();
    const confirmationInput = screen.getByLabelText(/输入确认文字/);
    fireEvent.change(confirmationInput, { target: { value: "RETRY IMPORT" } });
    fireEvent.click(screen.getByRole("button", { name: "确认重试" }));

    await waitFor(() => expect(retryImportTask).toHaveBeenCalledWith(1, undefined));
    expect(window.prompt).not.toHaveBeenCalled();
  });

  it("uses preview consumption rather than server time before enabling the import", async () => {
    fetchLatestImportTask.mockResolvedValue({ success: true, entries: [], task: {
      id: 9, status: "completed", file_name: "old.opml", total: 1, processed: 1,
      success_count: 1, pending_count: 0, conflict_count: 0, merged_count: 0,
      unchanged_count: 0, skipped_count: 0, failed_count: 0, error_message: "",
      started_at: "2099-01-01T00:00:00Z", finished_at: "2099-01-01T00:01:00Z",
    } });
    const { container } = render(<ImportPageClient />);
    await screen.findByText(/上次导入任务 #9/);
    fireEvent.change(screen.getByLabelText("选择 OPML 文件"), {
      target: { files: [new File(["<opml/>"], "new.opml")] },
    });
    await waitFor(() => expect(screen.getByRole("button", { name: "开始导入" })).toBeEnabled());
    expect(container.querySelector(".import-workspace")).toHaveAttribute("data-stage", "preview");
    importOPMLSSE.mockResolvedValue(undefined);
    fireEvent.click(screen.getByRole("button", { name: "开始导入" }));
    await waitFor(() => expect(container.querySelector(".import-workspace")).toHaveAttribute("data-stage", "done"));
  });

  it("restores saved logs and derives stats from them", async () => {
    localStorage.setItem(
      "syncLogs",
      JSON.stringify([
        { id: "1", type: "success", message: "ok", timestamp: "12:00:00" },
        { id: "2", type: "error", message: "bad", timestamp: "12:00:01" },
        { id: "3", type: "skip_paid", message: "paid", timestamp: "12:00:02" },
        {
          id: "4",
          type: "skip_no_update",
          message: "no update",
          timestamp: "12:00:03",
        },
      ]),
    );

    render(<ImportPageClient />);

    await waitFor(() => {
      expect(screen.getByText("全部 (4)")).toBeInTheDocument();
    });
    expect(screen.getByText("成功 (1)")).toBeInTheDocument();
    expect(screen.getByText("失败 (1)")).toBeInTheDocument();
    expect(screen.getByText("跳过 (1)")).toBeInTheDocument();
    expect(screen.getByText("无更新 (1)")).toBeInTheDocument();
  });

  it("rejects invalid OPML files without changing the selected file", () => {
    render(<ImportPageClient />);

    const fileInput = document.querySelector(
      'input[type="file"]',
    ) as HTMLInputElement;

    fireEvent.change(fileInput, {
      target: {
        files: [new File(["plain"], "notes.txt", { type: "text/plain" })],
      },
    });

    expect(toastWarning).toHaveBeenCalledWith("请选择OPML或XML文件");
    expect(screen.queryByText(/已选择:/)).not.toBeInTheDocument();
  });

  it("does not add fallback import completion when the stream already completed", async () => {
    importOPMLSSE.mockImplementation(async (_file, onProgress) => {
      onProgress("summary", "导入完成", undefined, undefined, {
        operation: "import",
        total_podcasts: 1,
        success_podcasts: 1,
        failed_podcasts: 0,
        skipped_podcasts: 0,
        stub_podcasts: 0,
      });
    });

    render(<ImportPageClient />);

    const fileInput = document.querySelector(
      'input[type="file"]',
    ) as HTMLInputElement;
    const file = new File(["<opml></opml>"], "feeds.opml", {
      type: "text/opml",
    });

    fireEvent.change(fileInput, { target: { files: [file] } });
    await waitFor(() => {
      expect(screen.getByLabelText("导入预览")).toBeInTheDocument();
    });
    fireEvent.click(screen.getByRole("button", { name: "开始导入" }));

    await waitFor(() => {
      expect(screen.getAllByText("导入完成")).toHaveLength(1);
    });
  });

  it("cannot start the import while the preview request is still pending (AC2)", async () => {
    let resolvePreview: (value: ImportPreview) => void = () => {};
    previewImportOPML.mockReturnValue(
      new Promise<ImportPreview>((resolve) => {
        resolvePreview = resolve;
      }),
    );

    render(<ImportPageClient />);

    const fileInput = document.querySelector(
      'input[type="file"]',
    ) as HTMLInputElement;
    fireEvent.change(fileInput, {
      target: {
        files: [new File(["<opml/>"], "slow.opml", { type: "text/opml" })],
      },
    });

    // 预览未完成：按钮不可用，直接调用处理函数也不能绕过（toast 拦截）。
    await waitFor(() => {
      expect(screen.getByText("正在核对本地库差异...")).toBeInTheDocument();
    });
    const startButton = screen.getByRole("button", { name: "开始导入" });
    expect(startButton).toBeDisabled();
    fireEvent.click(startButton);
    await act(async () => {
      await Promise.resolve();
    });
    expect(importOPMLSSE).not.toHaveBeenCalled();

    resolvePreview(successfulPreview());
    await waitFor(() => {
      expect(startButton).toBeEnabled();
    });
  });

  it("cannot start the import after a preview failure until retry succeeds (AC2/AC3)", async () => {
    previewImportOPML
      .mockRejectedValueOnce(new Error("预览服务暂时不可用"))
      .mockResolvedValueOnce(successfulPreview());

    render(<ImportPageClient />);

    const fileInput = document.querySelector(
      'input[type="file"]',
    ) as HTMLInputElement;
    fireEvent.change(fileInput, {
      target: {
        files: [new File(["<opml/>"], "fail.opml", { type: "text/opml" })],
      },
    });

    await waitFor(() => {
      expect(screen.getByText("预览服务暂时不可用")).toBeInTheDocument();
    });
    expect(screen.getByRole("button", { name: "开始导入" })).toBeDisabled();
    expect(importOPMLSSE).not.toHaveBeenCalled();

    // 同一文件的直接重试入口恢复可导入状态。
    fireEvent.click(screen.getByRole("button", { name: /重试预览「fail\.opml」/ }));
    await waitFor(() => {
      expect(screen.getByLabelText("导入预览")).toBeInTheDocument();
    });
    expect(screen.getByRole("button", { name: "开始导入" })).toBeEnabled();
  });

  it("does not restore sync logs as import logs (#702 review)", async () => {
    localStorage.setItem(
      "syncLogs",
      JSON.stringify([
        { id: "1", type: "success", message: "同步已完成", timestamp: "12:00:00" },
      ]),
    );
    localStorage.setItem("syncLogMode", "sync");

    render(<ImportPageClient />);

    await waitFor(() => {
      expect(screen.queryByText("同步已完成")).not.toBeInTheDocument();
    });
    const logAside = screen.getByLabelText("操作日志");
    expect(within(logAside).getAllByText("暂无本次日志").length).toBeGreaterThan(0);
  });

  it("clears restored logs and removes the saved copy", async () => {
    localStorage.setItem(
      "syncLogs",
      JSON.stringify([
        { id: "1", type: "success", message: "ok", timestamp: "12:00:00" },
      ]),
    );

    render(<ImportPageClient />);

    await waitFor(() => {
      expect(screen.getByText("全部 (1)")).toBeInTheDocument();
    });

    fireEvent.click(screen.getByRole("button", { name: "清空日志" }));

    await waitFor(() => {
      expect(screen.queryByText("全部 (1)")).not.toBeInTheDocument();
    });
    expect(localStorage.getItem("syncLogs")).toBeNull();
    expect(localStorage.getItem("syncLogMode")).toBeNull();
  });
});

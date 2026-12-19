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
import SyncPageClient from "../SyncPageClient";
import { syncApi } from "@/lib/api";

// #696 M1：同步节目独立分区。从旧导入页签迁移来的同步行为回归：
// 连点防重、运行标记、错误文案、日志滚动与刷新提示。
vi.mock("@/components/layout/PageLayout", () => ({
  default: ({ children, className }: { children: ReactNode; className?: string }) => (
    <div className={className}>{children}</div>
  ),
}));

vi.mock("@/lib/api", () => ({
  syncApi: {
    syncPodcastsMetadataSSE: vi.fn(),
  },
}));

const memoryStorage = new Map<string, string>();
const syncPodcastsMetadataSSE = vi.mocked(syncApi.syncPodcastsMetadataSSE);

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

function deferred<T = void>() {
  let resolve: (value: T | PromiseLike<T>) => void = () => {};
  const promise = new Promise<T>((promiseResolve) => {
    resolve = promiseResolve;
  });

  return { promise, resolve };
}

describe("SyncPage（同步节目分区）", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    window.history.replaceState({}, "", "/sync");
    Object.defineProperty(window, "confirm", {
      configurable: true,
      writable: true,
      value: vi.fn(() => true),
    });
    Object.defineProperty(window, "prompt", {
      configurable: true,
      writable: true,
      value: vi.fn(() => "SYNC ALL"),
    });
    installLocalStorageMock();
    localStorage.clear();
  });

  it("does not start any import or sync merely by mounting the zone", () => {
    render(<SyncPageClient />);
    expect(syncPodcastsMetadataSSE).not.toHaveBeenCalled();
  });

  it("does not start duplicate sync jobs while one is already running", async () => {
    const syncRun = deferred();
    syncPodcastsMetadataSSE.mockReturnValue(syncRun.promise);

    render(<SyncPageClient />);

    const startButton = screen.getByRole("button", { name: "开始同步" });

    fireEvent.click(startButton);
    fireEvent.click(startButton);

    expect(syncPodcastsMetadataSSE).toHaveBeenCalledTimes(1);

    syncRun.resolve();
    await waitFor(() => {
      expect(screen.getByRole("button", { name: "开始同步" })).toBeEnabled();
    });
  });

  it("persists the active sync marker only while sync is running", async () => {
    const syncRun = deferred();
    syncPodcastsMetadataSSE.mockReturnValue(syncRun.promise);

    render(<SyncPageClient />);

    fireEvent.click(screen.getByRole("button", { name: "开始同步" }));

    await waitFor(() => {
      expect(localStorage.getItem("syncing")).toBe("true");
    });

    await act(async () => {
      syncRun.resolve();
      await syncRun.promise;
    });

    await waitFor(() => {
      expect(localStorage.getItem("syncing")).toBeNull();
    });
  });

  it("does not restore import logs as sync logs (#702 review)", async () => {
    localStorage.setItem(
      "syncLogs",
      JSON.stringify([
        { id: "1", type: "success", message: "导入完成", timestamp: "12:00:00" },
      ]),
    );
    localStorage.setItem("syncLogMode", "import");

    render(<SyncPageClient />);

    // 属于导入分区的日志不得标成「同步日志」出现。
    await waitFor(() => {
      expect(screen.queryByText("导入完成")).not.toBeInTheDocument();
    });
    const logAside = screen.getByLabelText("同步日志");
    expect(within(logAside).getAllByText("暂无本次日志").length).toBeGreaterThan(0);
  });

  it("restores saved sync logs only on the sync zone", async () => {
    localStorage.setItem(
      "syncLogs",
      JSON.stringify([
        { id: "1", type: "success", message: "同步已完成", timestamp: "12:00:00" },
      ]),
    );
    localStorage.setItem("syncLogMode", "sync");

    render(<SyncPageClient />);

    await waitFor(() => {
      expect(screen.getByText("同步已完成")).toBeInTheDocument();
    });
    expect(
      screen.getByRole("heading", { name: "同步日志" }),
    ).toBeInTheDocument();
  });

  it("shows a clear refresh message for interrupted sync state", async () => {
    localStorage.setItem("syncing", "true");

    render(<SyncPageClient />);

    await waitFor(() => {
      expect(
        screen.getByText("页面已刷新，上次同步状态已丢失"),
      ).toBeInTheDocument();
    });
  });

  it("shows sync errors even when the thrown value is not an Error", async () => {
    const consoleError = vi
      .spyOn(console, "error")
      .mockImplementation(() => {});
    syncPodcastsMetadataSSE.mockRejectedValue("离线");

    try {
      render(<SyncPageClient />);

      fireEvent.click(screen.getByRole("button", { name: "开始同步" }));

      await waitFor(() => {
        expect(screen.getByText("同步失败：离线")).toBeInTheDocument();
      });
    } finally {
      consoleError.mockRestore();
    }
  });

  it("shows an error instead of completion when sync stream ends early", async () => {
    const consoleError = vi
      .spyOn(console, "error")
      .mockImplementation(() => {});
    syncPodcastsMetadataSSE.mockImplementation(async (onProgress) => {
      onProgress("progress", "已开始同步", 1, 10);
      throw new Error("同步连接提前结束，未收到完成确认");
    });

    try {
      render(<SyncPageClient />);

      fireEvent.click(screen.getByRole("button", { name: "开始同步" }));

      await waitFor(() => {
        expect(screen.getByText("已开始同步")).toBeInTheDocument();
      });
      await waitFor(() => {
        expect(
          screen.getByText("同步失败：同步连接提前结束，未收到完成确认"),
        ).toBeInTheDocument();
      });
      expect(screen.queryByText("同步已完成")).not.toBeInTheDocument();
    } finally {
      consoleError.mockRestore();
    }
  });

  it("keeps completed sync logs labeled as sync logs", async () => {
    const syncRun = deferred();
    syncPodcastsMetadataSSE.mockReturnValue(syncRun.promise);

    render(<SyncPageClient />);

    fireEvent.click(screen.getByRole("button", { name: "开始同步" }));

    await act(async () => {
      syncRun.resolve();
      await syncRun.promise;
    });

    await waitFor(() => {
      expect(screen.getByText("同步已完成")).toBeInTheDocument();
    });

    expect(
      screen.getByRole("heading", { name: "同步日志" }),
    ).toBeInTheDocument();
  });

  it("keeps a manually paused log position while new logs arrive", async () => {
    let pushLog:
      | ((
          type: string,
          message: string,
          current?: number,
          total?: number,
        ) => void)
      | undefined;
    const syncRun = deferred();

    syncPodcastsMetadataSSE.mockImplementation((onProgress) => {
      pushLog = onProgress;
      onProgress("progress", "第一条日志", 1, 3);
      onProgress("progress", "第二条日志", 2, 3);
      return syncRun.promise;
    });

    render(<SyncPageClient />);

    fireEvent.click(screen.getByRole("button", { name: "开始同步" }));

    await waitFor(() => {
      expect(screen.getByText("第一条日志")).toBeInTheDocument();
    });

    const logContainer = screen.getByLabelText("同步日志内容");
    Object.defineProperty(logContainer, "clientHeight", {
      value: 200,
      configurable: true,
    });
    Object.defineProperty(logContainer, "scrollHeight", {
      value: 800,
      configurable: true,
    });
    Object.defineProperty(logContainer, "scrollTop", {
      value: 160,
      writable: true,
      configurable: true,
    });

    fireEvent.scroll(logContainer);

    await waitFor(() => {
      expect(
        screen.getByRole("button", { name: "恢复自动滚动" }),
      ).toBeInTheDocument();
    });

    await act(async () => {
      pushLog?.("progress", "第三条日志", 3, 3);
    });

    await waitFor(() => {
      expect(screen.getByText("第三条日志")).toBeInTheDocument();
    });
    expect(logContainer.scrollTop).toBe(160);

    await act(async () => {
      syncRun.resolve();
      await syncRun.promise;
    });
  });
});

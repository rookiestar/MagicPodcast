import { act, renderHook, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { syncApi } from "@/lib/api";
import { importTasksApi } from "@/lib/api/importTasks";
import { MAX_OPML_FILE_SIZE_BYTES } from "@/lib/importFileValidation";
import { toast } from "@/lib/toast";
import { useImportSyncOperations } from "../useImportSyncOperations";

vi.mock("@/lib/toast", () => ({
  toast: {
    warning: vi.fn(),
    info: vi.fn(),
    success: vi.fn(),
    error: vi.fn(),
  },
}));

vi.mock("@/lib/confirmation", () => ({
  requestTypedConfirmation: vi.fn(() => "IMPORT OPML"),
}));

afterEach(() => {
  vi.restoreAllMocks();
});

const noopPreview = {
  total: 1,
  entries: [{ xml_url: "https://example.com/a.xml", title: "A", kind: "new" as const }],
  new_count: 1,
  existing_count: 0,
  collection_count: 0,
  deleted_count: 0,
  invalid_count: 0,
  duplicate_merged_count: 0,
};

function setup() {
  const addLog = vi.fn();
  const resetLogScroll = vi.fn();
  const startLogSession = vi.fn();
  const hook = renderHook(() =>
    useImportSyncOperations({ addLog, resetLogScroll, startLogSession }),
  );
  return { hook, addLog, resetLogScroll, startLogSession };
}

describe("#699 AC1 文件选择与拖入共用校验（selectFile）", () => {
  it("rejects an invalid extension without replacing the selected valid file", async () => {
    vi.spyOn(importTasksApi, "fetchLatestImportTask").mockResolvedValue({ success: true, task: null, entries: [] });
    const previewSpy = vi.spyOn(importTasksApi, "previewImportOPML").mockResolvedValue(noopPreview);
    const { hook } = setup();

    act(() => { hook.result.current.selectFile(new File(["<opml/>"], "good.opml")); });
    await waitFor(() => expect(hook.result.current.canSubmitImport).toBe(true));

    act(() => { hook.result.current.selectFile(new File([" junk"], "bad.txt", { type: "text/xml" })); });
    expect(toast.warning).toHaveBeenCalledWith("请选择OPML或XML文件");
    // 无效文件不得替换已选有效文件，也不触发新的预览。
    expect(hook.result.current.file?.name).toBe("good.opml");
    expect(hook.result.current.canSubmitImport).toBe(true);
    expect(previewSpy).toHaveBeenCalledTimes(1);

    act(() => { hook.result.current.selectFile(null); });
    expect(hook.result.current.file?.name).toBe("good.opml");
  });

  it("rejects oversize files but accepts exactly 8MB", async () => {
    vi.spyOn(importTasksApi, "fetchLatestImportTask").mockResolvedValue({ success: true, task: null, entries: [] });
    const previewSpy = vi.spyOn(importTasksApi, "previewImportOPML").mockResolvedValue(noopPreview);
    const { hook } = setup();

    const oversize = new File(["x"], "huge.opml");
    Object.defineProperty(oversize, "size", { value: MAX_OPML_FILE_SIZE_BYTES + 1 });
    act(() => { hook.result.current.selectFile(oversize); });
    expect(toast.warning).toHaveBeenCalledWith("OPML文件不能超过 8 MB");
    expect(previewSpy).not.toHaveBeenCalled();

    const exact = new File(["x"], "exact.opml");
    Object.defineProperty(exact, "size", { value: MAX_OPML_FILE_SIZE_BYTES });
    act(() => { hook.result.current.selectFile(exact); });
    await waitFor(() => expect(hook.result.current.canSubmitImport).toBe(true));
    expect(previewSpy).toHaveBeenCalledTimes(1);
  });
});

describe("#699 AC2/AC4 预览消费后的一次性提交", () => {
  it("marks the preview consumed by the SSE task event and blocks a second submit", async () => {
    vi.spyOn(importTasksApi, "fetchLatestImportTask").mockResolvedValue({ success: true, task: null, entries: [] });
    vi.spyOn(importTasksApi, "previewImportOPML").mockResolvedValue(noopPreview);
    const importSSE = vi.spyOn(syncApi, "importOPMLSSE").mockImplementation(async (_file, onProgress) => {
      onProgress("task", "任务已建立", 0, 1, { task_id: 5 });
      onProgress("summary", "导入完成", 1, 1, undefined);
    });
    const { hook } = setup();

    act(() => { hook.result.current.selectFile(new File(["<opml/>"], "once.opml")); });
    await waitFor(() => expect(hook.result.current.canSubmitImport).toBe(true));

    await act(async () => { await hook.result.current.handleImport(); });
    expect(importSSE).toHaveBeenCalledTimes(1);
    expect(hook.result.current.previewConsumed).toBe(true);
    // 已消费：按钮约束与处理函数同时阻止再次提交（防连点/防重复导入）。
    expect(hook.result.current.canSubmitImport).toBe(false);

    await act(async () => { await hook.result.current.handleImport(); });
    expect(importSSE).toHaveBeenCalledTimes(1);
    expect(toast.warning).toHaveBeenCalledWith("请先完成当前文件的预览核对，再开始导入");
  });

  it("unblocks submitting only after the same file's preview retry succeeds", async () => {
    vi.spyOn(importTasksApi, "fetchLatestImportTask").mockResolvedValue({ success: true, task: null, entries: [] });
    vi.spyOn(importTasksApi, "previewImportOPML").mockResolvedValue(noopPreview);
    const importSSE = vi.spyOn(syncApi, "importOPMLSSE").mockImplementation(async (_file, onProgress) => {
      onProgress("task", "任务已建立", 0, 1, { task_id: 6 });
    });
    const { hook } = setup();

    act(() => { hook.result.current.selectFile(new File(["<opml/>"], "retry.opml")); });
    await waitFor(() => expect(hook.result.current.canSubmitImport).toBe(true));
    await act(async () => { await hook.result.current.handleImport(); });
    expect(hook.result.current.canSubmitImport).toBe(false);

    // 同文件重新预览成功后才能继续；此时不再重复发起导入请求。
    await act(async () => { hook.result.current.retryPreview(); });
    await waitFor(() => expect(hook.result.current.canSubmitImport).toBe(true));
    expect(importSSE).toHaveBeenCalledTimes(1);
    expect(hook.result.current.previewConsumed).toBe(false);
  });
});

describe("#699 AC5 无记录与读取完成的区分", () => {
  it("reports latestTaskLoaded only after the first read settles", async () => {
    let resolveLatest!: (value: { success: boolean; task: null; entries: never[] }) => void;
    vi.spyOn(importTasksApi, "fetchLatestImportTask")
      .mockImplementationOnce(() => new Promise((resolve) => { resolveLatest = resolve; }));
    const { hook } = setup();
    // 读取未结束：既无记录也不得宣称“无记录”。
    expect(hook.result.current.latestTaskLoaded).toBe(false);

    await act(async () => {
      resolveLatest({ success: true, task: null, entries: [] });
    });
    expect(hook.result.current.latestTaskLoaded).toBe(true);
    expect(hook.result.current.lastTask).toBeNull();
    expect(hook.result.current.latestTaskError).toBe(false);
  });
});

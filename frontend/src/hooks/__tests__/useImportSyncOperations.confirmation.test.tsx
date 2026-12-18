import { act, renderHook, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { syncApi } from "@/lib/api";
import { importTasksApi } from "@/lib/api/importTasks";
import { requestTypedConfirmation } from "@/lib/confirmation";
import { useImportSyncOperations } from "../useImportSyncOperations";

vi.mock("@/lib/toast", () => ({
  toast: { warning: vi.fn(), info: vi.fn(), success: vi.fn(), error: vi.fn() },
}));

vi.mock("@/lib/confirmation", () => ({
  requestTypedConfirmation: vi.fn(() => null),
}));

afterEach(() => { vi.restoreAllMocks(); vi.mocked(requestTypedConfirmation).mockClear(); });

function setup() {
  return renderHook(() =>
    useImportSyncOperations({ addLog: vi.fn(), resetLogScroll: vi.fn(), startLogSession: vi.fn() }),
  );
}

// #598 复核 P1：导入保存后新关注节目会自动补录历史单集，确认前必须说明。
it("tells the user that newly followed podcasts are backfilled after import", async () => {
  vi.spyOn(importTasksApi, "fetchLatestImportTask").mockResolvedValue({ success: true, task: null, entries: [] });
  vi.spyOn(importTasksApi, "previewImportOPML").mockResolvedValue({
    total: 3,
    entries: [
      { xml_url: "https://example.com/a.xml", title: "A", kind: "new" },
      { xml_url: "https://example.com/b.xml", title: "B", kind: "new" },
      { xml_url: "https://example.com/c.xml", title: "C", kind: "existing", subscribed: true },
    ],
    new_count: 2, existing_count: 1, collection_count: 0,
    deleted_count: 0, invalid_count: 0, duplicate_merged_count: 0,
  });
  const importSSE = vi.spyOn(syncApi, "importOPMLSSE").mockResolvedValue(undefined);

  const hook = setup();
  act(() => {
    hook.result.current.handleFileChange({
      target: { files: [new File(["<opml/>"], "feeds.opml", { type: "text/opml" })] },
    } as never);
  });
  await waitFor(() => expect(hook.result.current.preview).not.toBeNull());
  await act(async () => { await hook.result.current.handleImport(); });

  const { impact } = vi.mocked(requestTypedConfirmation).mock.calls[0][0];
  expect(impact).toContain("最多 2 档新关注的节目会在后台自动补录历史单集");
  expect(impact).toContain("不下载音频");
  // 取消确认后不发起导入。
  expect(importSSE).not.toHaveBeenCalled();
});

// 同步已关注节目只覆盖最近 7 天，更早的历史需走补录入口。
it("states the 7-day scope when syncing followed podcasts", async () => {
  vi.spyOn(importTasksApi, "fetchLatestImportTask").mockResolvedValue({ success: true, task: null, entries: [] });
  const syncSSE = vi.spyOn(syncApi, "syncPodcastsMetadataSSE").mockResolvedValue(undefined);

  const hook = setup();
  await act(async () => { await hook.result.current.handleSync(); });

  const { impact, phrase } = vi.mocked(requestTypedConfirmation).mock.calls[0][0];
  expect(phrase).toBe("SYNC ALL");
  expect(impact).toContain("最近 7 天");
  expect(impact).toContain("补录历史单集");
  expect(syncSSE).not.toHaveBeenCalled();
});

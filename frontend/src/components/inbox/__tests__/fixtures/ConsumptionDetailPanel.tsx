import type { ConsumptionItem } from "@/types/consumption";
import { render as renderView } from "@testing-library/react";
import { expect, vi } from "vitest";
import ConsumptionDetailPanel from "../../ConsumptionDetailPanel";
import { CompletionUndoProvider } from "../../CompletionUndoProvider";

export const render = (view: Parameters<typeof renderView>[0]) =>
  renderView(view, { wrapper: CompletionUndoProvider });

const apiMocks = vi.hoisted(() => ({
  getItem: vi.fn(),
  markInProgress: vi.fn(),
  getConsumptionErrorDetails: vi.fn(() => ({ message: "保存失败" })),
  getNotes: vi.fn(),
  getTags: vi.fn(),
  updateNotes: vi.fn(),
  addTag: vi.fn(),
  removeTag: vi.fn(),
  getShowNotes: vi.fn(),
  listTags: vi.fn(),
  createTag: vi.fn(),
  listEpisodeRuns: vi.fn(),
  getLatestAudio: vi.fn(),
  getScheduleStatus: vi.fn(),
  getRun: vi.fn(),
  startProcessing: vi.fn(),
  cancelProcessing: vi.fn(),
  retryProcessing: vi.fn(),
  getArtifactContent: vi.fn(),
  getCopilotContext: vi.fn(),
  askCopilot: vi.fn(),
}));

vi.mock("@/lib/api/consumption", () => ({
  consumptionApi: {
    getItem: apiMocks.getItem,
    markInProgress: apiMocks.markInProgress,
  },
  getConsumptionErrorDetails: apiMocks.getConsumptionErrorDetails,
}));

vi.mock("@/lib/api", () => ({
  episodeApi: {
    getShowNotes: apiMocks.getShowNotes,
    getNotes: apiMocks.getNotes,
    getTags: apiMocks.getTags,
    updateNotes: apiMocks.updateNotes,
    addTag: apiMocks.addTag,
    removeTag: apiMocks.removeTag,
  },
  tagApi: {
    list: apiMocks.listTags,
    create: apiMocks.createTag,
  },
}));

vi.mock("@/lib/api/processing", () => ({
  processingApi: {
    listEpisodeRuns: apiMocks.listEpisodeRuns,
    getLatestAudio: apiMocks.getLatestAudio,
    getScheduleStatus: apiMocks.getScheduleStatus,
    getRun: apiMocks.getRun,
    start: apiMocks.startProcessing,
    cancel: apiMocks.cancelProcessing,
    retry: apiMocks.retryProcessing,
    getArtifactContent: apiMocks.getArtifactContent,
  },
  getProcessingErrorDetails: vi.fn((error: unknown) => ({
    message: error instanceof Error ? error.message : "加工状态读取失败",
    status: (error as { response?: { status?: number } })?.response?.status,
  })),
}));

vi.mock("@/lib/api/episodeCopilot", () => ({
  episodeCopilotApi: {
 getPeople: vi.fn().mockResolvedValue({episode_id:201,source_version:"",people:[],attributions:[],index_ready:false}),
    getContext: apiMocks.getCopilotContext,
    ask: apiMocks.askCopilot,
  },
  isEpisodeCopilotCancellation: vi.fn(() => false),
}));

export const showNotesContent = [
  '<p><a href="https://example.com/transcript">安全链接</a></p>',
  '<p><a href="mailto:owner@example.com">邮件链接</a></p>',
  '<p><a href="tel:+8613800000000">电话链接</a></p>',
  '<p><a href="javascript:alert(1)">危险链接</a></p>',
  '<img src="https://i.typlog.com/cover.png" alt="允许图片">',
  '<img src="https://evil.example/track.png" alt="拒绝图片">',
].join("");

export const item: ConsumptionItem = {
  episode_id: 201,
  podcast_id: 20,
  podcast_title: "测试节目",
  podcast_author: "测试作者",
  podcast_cover_url: "",
  episode_title: "站外消费测试",
  episode_no: "201",
  duration: 2400,
  published_date: "2026-08-10T08:00:00Z",
  show_notes: showNotesContent,
  original_url: "https://example.com/episode/201",
  image_url: "",
  notes: "旧备注",
  tags: [],
  queue_state: "focus",
  queue_updated_at: "2026-08-10T08:00:00Z",
};

export type OnItemChange = (item: ConsumptionItem) => void;
export type OnMove = (
  item: ConsumptionItem,
  target: ConsumptionItem["queue_state"],
) => Promise<ConsumptionItem | undefined>;

export function expectBefore(first: Element, second: Element) {
  expect(
    first.compareDocumentPosition(second) & Node.DOCUMENT_POSITION_FOLLOWING,
  ).not.toBe(0);
}

export function renderDetail(
  overrides: Partial<{
    item: ConsumptionItem;
    onItemChange: OnItemChange;
    onMove: OnMove;
  }> = {},
) {
  const currentItem = overrides.item ?? item;
  const onItemChange = overrides.onItemChange ?? vi.fn<OnItemChange>();
  const onMove =
    overrides.onMove ??
    vi.fn<OnMove>().mockResolvedValue({ ...currentItem, queue_state: "done" });
  render(
    <ConsumptionDetailPanel
      item={currentItem}
      isQueueBusy={false}
      onClose={vi.fn()}
      onItemChange={onItemChange}
      onMove={onMove}
    />,
  );
  return { onItemChange, onMove };
}

export const xyzItem: ConsumptionItem = {
  ...item,
  original_url:
    "https://www.xiaoyuzhoufm.com/episode/6a8cf80a1352af56ff3b7e2d?utm_source=rss",
};

export function resetMocks() {
  vi.clearAllMocks();
  apiMocks.getItem.mockResolvedValue(item);
  apiMocks.markInProgress.mockResolvedValue({
    ...item,
    in_progress_at: "2026-08-11T08:00:00Z",
  });
  apiMocks.getShowNotes.mockResolvedValue({
    episode_id: item.episode_id,
    show_notes_document: { content: showNotesContent, format: "html" },
  });
  apiMocks.getNotes.mockResolvedValue("旧备注");
  apiMocks.getTags.mockResolvedValue([]);
  apiMocks.updateNotes.mockResolvedValue(undefined);
  apiMocks.addTag.mockResolvedValue(undefined);
  apiMocks.removeTag.mockResolvedValue(undefined);
  apiMocks.listTags.mockResolvedValue([
    { id: 9, name: "AI", color: "#d7681d" },
  ]);
  apiMocks.listEpisodeRuns.mockResolvedValue([]);
  apiMocks.getLatestAudio.mockRejectedValue({
    response: { status: 404 },
  });
  apiMocks.getScheduleStatus.mockResolvedValue({
    enabled: false,
    cron: "",
    timezone: "",
    batch_size: 0,
  });
  apiMocks.getCopilotContext.mockResolvedValue({
    episode_id: item.episode_id,
    show_notes_available: true,
    transcript_available: false,
    private_note_available: true,
  });
  vi.spyOn(window, "open").mockImplementation(() => null);
}

export { apiMocks };

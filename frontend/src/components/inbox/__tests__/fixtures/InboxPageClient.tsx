import type { EpisodeArtifactSet, ProcessingRun, ProcessingRunDetail } from "@/types/processing";
import type { ShowNotesDocument } from "@/types/showNotes";
import { act, fireEvent, render as renderView, screen, within } from "@testing-library/react";
import { vi } from "vitest";
import InboxPageClient from "../../InboxPageClient";
import { CompletionUndoProvider } from "../../CompletionUndoProvider";
import {
  type ConsumptionErrorDetails,
  type ConsumptionItem,
  type ConsumptionQueue,
  type ConsumptionQueuePayload,
  type ConsumptionSummary,
} from "@/types/consumption";

export const render = (view: React.ReactNode) =>
  renderView(<CompletionUndoProvider>{view}</CompletionUndoProvider>);

const apiMocks = vi.hoisted(() => ({
  getSummary: vi.fn(),
  listQueue: vi.fn(),
  getItem: vi.fn(),
  setQueue: vi.fn(),
  placeQueue: vi.fn(),
  undoCompletion: vi.fn(),
  markInProgress: vi.fn(),
  getConsumptionErrorDetails: vi.fn((error: unknown): ConsumptionErrorDetails => ({
    message: error instanceof Error ? error.message : "请求失败",
  })),
  requiresFocusConfirmation: vi.fn(() => false),
  isQueueOrderConflict: vi.fn(() => false),
  isCompletionUndoConflict: vi.fn(() => false),
  isCompletionUndoExpired: vi.fn(() => false),
  listEpisodeRuns: vi.fn(),
  getLatestAudio: vi.fn(),
  getScheduleStatus: vi.fn(),
  getProcessingRun: vi.fn(),
  getArtifactContent: vi.fn(),
  startProcessing: vi.fn(),
  cancelProcessing: vi.fn(),
  retryProcessing: vi.fn(),
  downloadAudio: vi.fn(),
  recoverAudio: vi.fn(),
  getShowNotes: vi.fn(),
  getCopilotContext: vi.fn(),
  askCopilot: vi.fn(),
}));

const dndMocks = vi.hoisted(() => ({
  onDragStart: undefined as ((event: unknown) => void) | undefined,
  onDragMove: undefined as ((event: unknown) => void) | undefined,
  onDragOver: undefined as ((event: unknown) => void) | undefined,
  onDragEnd: undefined as ((event: unknown) => void) | undefined,
  onDragCancel: undefined as ((event: unknown) => void) | undefined,
}));

vi.mock("@/components/layout/PageLayout", () => ({
  default: ({ children }: { children: React.ReactNode }) => (
    <div>{children}</div>
  ),
}));

vi.mock("@/lib/api/consumption", () => ({
  consumptionApi: {
    getSummary: apiMocks.getSummary,
    listQueue: apiMocks.listQueue,
    getItem: apiMocks.getItem,
    setQueue: apiMocks.setQueue,
    placeQueue: apiMocks.placeQueue,
    undoCompletion: apiMocks.undoCompletion,
    markInProgress: apiMocks.markInProgress,
  },
  getConsumptionErrorDetails: apiMocks.getConsumptionErrorDetails,
  requiresFocusConfirmation: apiMocks.requiresFocusConfirmation,
  isQueueOrderConflict: apiMocks.isQueueOrderConflict,
  isCompletionUndoConflict: apiMocks.isCompletionUndoConflict,
  isCompletionUndoExpired: apiMocks.isCompletionUndoExpired,
}));

vi.mock("@dnd-kit/core", async () => {
  const React = await import("react");
  return {
    DndContext: ({
      children,
      onDragStart,
      onDragMove,
      onDragOver,
      onDragEnd,
      onDragCancel,
    }: {
      children: React.ReactNode;
      onDragStart?: (event: unknown) => void;
      onDragMove?: (event: unknown) => void;
      onDragOver?: (event: unknown) => void;
      onDragEnd?: (event: unknown) => void;
      onDragCancel?: (event: unknown) => void;
    }) => {
      dndMocks.onDragStart = onDragStart;
      dndMocks.onDragMove = onDragMove;
      dndMocks.onDragOver = onDragOver;
      dndMocks.onDragEnd = onDragEnd;
      dndMocks.onDragCancel = onDragCancel;
      return React.createElement(
        "div",
        { "data-testid": "dnd-context" },
        children,
      );
    },
    DragOverlay: ({ children }: { children: React.ReactNode }) =>
      React.createElement(React.Fragment, null, children),
    MouseSensor: class MouseSensor {},
    TouchSensor: class TouchSensor {},
    closestCorners: vi.fn(() => []),
    pointerWithin: vi.fn(() => []),
    useSensor: vi.fn(() => ({})),
    useSensors: vi.fn((...sensors: unknown[]) => sensors),
    useDraggable: vi.fn(() => ({
      attributes: {},
      listeners: {},
      setActivatorNodeRef: () => undefined,
      setNodeRef: () => undefined,
      transform: null,
      isDragging: false,
    })),
    useDroppable: vi.fn(() => ({ isOver: false, setNodeRef: () => undefined })),
  };
});

vi.mock("@dnd-kit/sortable", async () => {
  const React = await import("react");
  return {
    SortableContext: ({ children }: { children: React.ReactNode }) =>
      React.createElement(React.Fragment, null, children),
    useSortable: vi.fn(() => ({
      attributes: {},
      listeners: {},
      setActivatorNodeRef: () => undefined,
      setNodeRef: () => undefined,
      transform: null,
      transition: undefined,
      isDragging: false,
    })),
    verticalListSortingStrategy: vi.fn(),
  };
});

vi.mock("@/lib/api", () => ({
  episodeApi: {
    getShowNotes: apiMocks.getShowNotes,
    getNotes: vi.fn().mockResolvedValue(""),
    getTags: vi.fn().mockResolvedValue([]),
    updateNotes: vi.fn().mockResolvedValue(undefined),
    addTag: vi.fn().mockResolvedValue(undefined),
    removeTag: vi.fn().mockResolvedValue(undefined),
  },
  tagApi: {
    list: vi.fn().mockResolvedValue([]),
  },
}));

vi.mock("@/lib/api/processing", () => ({
  processingApi: {
    listEpisodeRuns: apiMocks.listEpisodeRuns,
    getLatestAudio: apiMocks.getLatestAudio,
    getScheduleStatus: apiMocks.getScheduleStatus,
    getRun: apiMocks.getProcessingRun,
    getArtifactContent: apiMocks.getArtifactContent,
    start: apiMocks.startProcessing,
    cancel: apiMocks.cancelProcessing,
    retry: apiMocks.retryProcessing,
    downloadAudio: apiMocks.downloadAudio,
    recoverAudio: apiMocks.recoverAudio,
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

export const inboxItem: ConsumptionItem = {
  episode_id: 101,
  podcast_id: 10,
  podcast_title: "声东击西",
  podcast_author: "声动活泼",
  podcast_cover_url: "",
  episode_title: "可处理单集",
  episode_no: "101",
  duration: 1800,
  published_date: "2026-08-11T08:00:00Z",
  show_notes: "<p>正文</p>",
  original_url: "https://example.com/101",
  image_url: "",
  notes: "",
  tags: [],
  queue_state: "inbox",
  queue_updated_at: "2026-08-11T08:00:00Z",
};

export const mixedShowNotesDocument: ShowNotesDocument = {
  content: [
    "# 转型开场",
    "**对齐事实**",
    "---",
    "- 建立共同语言",
    "[延伸阅读](https://example.com/notes)",
    "![转型示意图](https://i.typlog.com/cover.png)",
  ].join("\n\n"),
  format: "markdown",
};

export const mixedShowNotesItem: ConsumptionItem = {
  ...inboxItem,
  episode_id: 224,
  episode_title: "AI 原生组织转型",
  queue_state: "focus",
  show_notes: [
    "<p># 转型开场",
    "<br><br><br>**对齐事实**",
    "<br><br><br>---",
    "<br><br><br>- 建立共同语言",
    "<br><br><br>[延伸阅读](https://example.com/notes)",
    "<br><br><br>![转型示意图](https://i.typlog.com/cover.png)</p>",
  ].join(""),
};

export const emptySummary: ConsumptionSummary = {
  counts: { inbox: 1, focus: 0, someday: 0, done: 0 },
  focus_limit: 7,
  focus_over_limit: false,
};

export function queuePayload(queue: ConsumptionQueue): ConsumptionQueuePayload {
  return {
    queue_state: queue,
    revision: 1,
    items: queue === "inbox" ? [inboxItem] : [],
    has_more: false,
  };
}

export function queueSection(name: ConsumptionQueue) {
  return screen
    .getByRole("heading", {
      level: 2,
      name:
        name === "inbox"
          ? "Inbox"
          : name === "focus"
            ? "Focus"
            : name === "someday"
              ? "Someday"
              : "Done",
    })
    .closest("section") as HTMLElement;
}

export const dragMedia = { matches: false };
const dragMediaListeners = new Set<(event: MediaQueryListEvent) => void>();

function installDragMediaQuery() {
  Object.defineProperty(window, "matchMedia", {
    configurable: true,
    value: vi.fn(() => ({
      get matches() {
        return dragMedia.matches;
      },
      media: "(min-width: 900px) and (orientation: landscape)",
      onchange: null,
      addEventListener: (
        _type: string,
        listener: (event: MediaQueryListEvent) => void,
      ) => {
        dragMediaListeners.add(listener);
      },
      removeEventListener: (
        _type: string,
        listener: (event: MediaQueryListEvent) => void,
      ) => {
        dragMediaListeners.delete(listener);
      },
      addListener: (listener: (event: MediaQueryListEvent) => void) => {
        dragMediaListeners.add(listener);
      },
      removeListener: (listener: (event: MediaQueryListEvent) => void) => {
        dragMediaListeners.delete(listener);
      },
      dispatchEvent: () => true,
    })),
  });
}

export function setDragMediaMatches(matches: boolean) {
  dragMedia.matches = matches;
  const event = { matches } as MediaQueryListEvent;
  for (const listener of dragMediaListeners) listener(event);
}

export function mockSingleFocusItem(
  focusItem: ConsumptionItem,
  document: ShowNotesDocument = {
    content: focusItem.show_notes,
    format: "html",
  },
) {
  apiMocks.getSummary.mockResolvedValue({
    ...emptySummary,
    counts: { ...emptySummary.counts, inbox: 0, focus: 1 },
  });
  apiMocks.listQueue.mockImplementation(async (queue: ConsumptionQueue) => ({
    queue_state: queue,
    revision: 1,
    items: queue === "focus" ? [focusItem] : [],
    has_more: false,
  }));
  apiMocks.getItem.mockResolvedValue(focusItem);
  apiMocks.getShowNotes.mockResolvedValue({
    episode_id: focusItem.episode_id,
    show_notes_document: document,
  });
}

export function dragEvent({
  source,
  activeEpisodeId,
  target,
  overEpisodeId,
  activeTop = 0,
  overTop = 0,
}: {
  source: ConsumptionQueue;
  activeEpisodeId: number;
  target: ConsumptionQueue;
  overEpisodeId?: number;
  activeTop?: number;
  overTop?: number;
}) {
  return {
    active: {
      data: {
        current: { kind: "item", queue: source, episodeId: activeEpisodeId },
      },
      rect: {
        current: {
          initial: { top: activeTop, height: 40 },
          translated: { top: activeTop, height: 40 },
        },
      },
    },
    over: {
      data: {
        current: overEpisodeId
          ? { kind: "item", queue: target, episodeId: overEpisodeId }
          : { kind: "queue", queue: target },
      },
      rect: { top: overTop, height: 40 },
    },
    delta: { x: 0, y: 0 },
  };
}

export function mockNativeMinutesProcessing() {
  const completedRun: ProcessingRun = {
    id: 81,
    episode_id: inboxItem.episode_id,
    pipeline_version: "focus-processing-v2",
    trigger_source: "manual",
    status: "completed",
    current_step: "",
    attempt_count: 1,
    max_attempts: 3,
    error_retryable: false,
    created_at: "2026-08-29T08:00:00Z",
    updated_at: "2026-08-29T08:05:00Z",
  };
  const nativeArtifact: EpisodeArtifactSet = {
    id: 82,
    run_id: completedRun.id,
    episode_id: inboxItem.episode_id,
    pipeline_version: completedRun.pipeline_version,
    manifest_path: "manifest.json",
    manifest_sha256: "1".repeat(64),
    minutes_summary_sha256: "2".repeat(64),
    transcript_sha256: "3".repeat(64),
    transcript_timeline_sha256: "4".repeat(64),
    notes_sha256: "",
    capabilities: {
      minutes_summary: true,
      transcript: true,
      structured_timeline: true,
      matching_audio: true,
      legacy_episode_notes: false,
    },
    is_current: true,
    created_at: "2026-08-29T08:05:00Z",
  };
  apiMocks.listEpisodeRuns.mockResolvedValue([completedRun]);
  apiMocks.getProcessingRun.mockResolvedValue({
    run: completedRun,
    current_artifact: nativeArtifact,
    deliveries: [],
  } satisfies ProcessingRunDetail);
  apiMocks.getArtifactContent.mockImplementation(
    (_artifactSetId: number, kind: string) =>
      Promise.resolve(
        kind === "minutes_summary"
          ? {
              kind,
              content: "# 妙记原生纪要",
              sha256: nativeArtifact.minutes_summary_sha256,
              media_available: false,
            }
          : {
              kind,
              content: "# 妙记结构化逐字稿",
              sha256: nativeArtifact.transcript_sha256,
              timeline_sha256: nativeArtifact.transcript_timeline_sha256,
              segments: [
                {
                  order: 1,
                  speaker: "主持人",
                  start_ms: 0,
                  text: "开场",
                },
                {
                  order: 2,
                  speaker: "嘉宾",
                  start_ms: 30_000,
                  text: "中段",
                },
                {
                  order: 3,
                  speaker: "主持人",
                  start_ms: 60_000,
                  text: "尾段",
                },
              ],
              media_available: true,
              audio_duration_seconds: 90,
            },
      ),
  );
  return nativeArtifact;
}

export async function openNativeMinutesDetail() {
  render(<InboxPageClient />);
  fireEvent.click(
    await screen.findByRole("button", {
      name: "打开 可处理单集 明细",
    }),
  );
  const dialog = await screen.findByRole("main", {
    name: "可处理单集",
  });
  fireEvent.click(await within(dialog).findByRole("tab", { name: "转写" }));
  return dialog;
}

export async function openNativeTranscript() {
  const dialog = await openNativeMinutesDetail();
  await within(dialog).findByRole("heading", { name: "妙记原生纪要" });
  await openTranscriptTab(dialog);
  await within(dialog).findByText("开场");
  return dialog;
}

// 文字可能在播放器初始化之前出现。先完成逐字稿读取及其 React 更新，再点击播放。
export async function openTranscriptTab(dialog: HTMLElement) {
  const reads = apiMocks.getArtifactContent.mock;
  const start = reads.calls.length;
  await act(async () => {
    fireEvent.click(within(dialog).getByRole("tab", { name: "逐字稿" }));
    const index = reads.calls.findIndex(([, kind], i) => i >= start && kind === "transcript");
    if (index >= 0) await reads.results[index].value;
  });
}

export function resetMocks() {
  vi.clearAllMocks();
  window.history.replaceState({}, "", "/inbox");
  HTMLElement.prototype.scrollIntoView = vi.fn();
  dragMedia.matches = false;
  dragMediaListeners.clear();
  installDragMediaQuery();
  dndMocks.onDragStart = undefined;
  dndMocks.onDragMove = undefined;
  dndMocks.onDragOver = undefined;
  dndMocks.onDragEnd = undefined;
  dndMocks.onDragCancel = undefined;
  apiMocks.getSummary.mockResolvedValue(emptySummary);
  apiMocks.listQueue.mockImplementation(async (queue: ConsumptionQueue) =>
    queuePayload(queue),
  );
  apiMocks.getItem.mockResolvedValue(inboxItem);
  apiMocks.getShowNotes.mockImplementation((episodeId: number) =>
    Promise.resolve({
      episode_id: episodeId,
      show_notes_document: {
        content: inboxItem.show_notes,
        format: "html" as const,
      },
    }),
  );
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
  apiMocks.getArtifactContent.mockImplementation(
    (_artifactSetId: number, kind: string) =>
      Promise.resolve({
        kind,
        content: "",
        sha256: "a".repeat(64),
        media_available: false,
      }),
  );
  apiMocks.getCopilotContext.mockResolvedValue({
    episode_id: inboxItem.episode_id,
    show_notes_available: true,
    transcript_available: false,
    private_note_available: false,
  });
  apiMocks.askCopilot.mockResolvedValue(undefined);
  apiMocks.setQueue.mockImplementation(
    async (_episodeId: number, queue: ConsumptionQueue) => ({
      ...inboxItem,
      queue_state: queue,
      in_progress_at: queue === "done" ? undefined : inboxItem.in_progress_at,
    }),
  );
  apiMocks.placeQueue.mockResolvedValue({ queues: {} });
  apiMocks.undoCompletion.mockResolvedValue({ queues: {} });
}

export { apiMocks, dndMocks };

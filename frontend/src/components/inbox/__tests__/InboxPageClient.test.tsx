import {
  act,
  fireEvent,
  render as renderView,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import InboxPageClient from "../InboxPageClient";
import { CompletionUndoProvider } from "../CompletionUndoProvider";
import {
  CONSUMPTION_QUEUES,
  type ConsumptionErrorDetails,
  type ConsumptionItem,
  type ConsumptionQueue,
  type ConsumptionQueuePayload,
  type ConsumptionSummary,
} from "@/types/consumption";
import type {
  ArtifactContent,
  EpisodeArtifactSet,
  AudioRecoverySummary,
  ProcessingRun,
  ProcessingRunDetail,
} from "@/types/processing";
import type { ShowNotesDocument } from "@/types/showNotes";

const render = (view: React.ReactNode) =>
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

const inboxItem: ConsumptionItem = {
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

const mixedShowNotesDocument: ShowNotesDocument = {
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

const mixedShowNotesItem: ConsumptionItem = {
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

const emptySummary: ConsumptionSummary = {
  counts: { inbox: 1, focus: 0, someday: 0, done: 0 },
  focus_limit: 7,
  focus_over_limit: false,
};

function queuePayload(queue: ConsumptionQueue): ConsumptionQueuePayload {
  return {
    queue_state: queue,
    revision: 1,
    items: queue === "inbox" ? [inboxItem] : [],
    has_more: false,
  };
}

function queueSection(name: ConsumptionQueue) {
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

let dragMediaMatches = false;
const dragMediaListeners = new Set<(event: MediaQueryListEvent) => void>();

function installDragMediaQuery() {
  Object.defineProperty(window, "matchMedia", {
    configurable: true,
    value: vi.fn(() => ({
      get matches() {
        return dragMediaMatches;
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

function setDragMediaMatches(matches: boolean) {
  dragMediaMatches = matches;
  const event = { matches } as MediaQueryListEvent;
  for (const listener of dragMediaListeners) listener(event);
}

function mockSingleFocusItem(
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

function dragEvent({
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

function mockNativeMinutesProcessing() {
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

async function openNativeMinutesDetail() {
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

async function openNativeTranscript() {
  const dialog = await openNativeMinutesDetail();
  await within(dialog).findByRole("heading", { name: "妙记原生纪要" });
  fireEvent.click(within(dialog).getByRole("tab", { name: "逐字稿" }));
  await within(dialog).findByText("开场");
  return dialog;
}

describe("InboxPageClient", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    window.history.replaceState({}, "", "/inbox");
    HTMLElement.prototype.scrollIntoView = vi.fn();
    dragMediaMatches = false;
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
  });

  it("filters all four queues by transcript availability and keeps matches visible after a move", async () => {
    dragMediaMatches = true;
    const items: ConsumptionItem[] = CONSUMPTION_QUEUES.flatMap((queue, index) => [false, true].map((hasTranscript, offset) => ({
      ...inboxItem,
      episode_id: 101 + index * 2 + offset,
      episode_title: `${queue} ${hasTranscript ? "已保存" : "无逐字稿"}`,
      queue_state: queue,
      has_transcript: hasTranscript,
    })));
    apiMocks.listQueue.mockImplementation(async (queue: ConsumptionQueue) => ({
      ...queuePayload(queue),
      items: items.filter((item) => item.queue_state === queue),
    }));
    apiMocks.setQueue.mockImplementation(async (episodeID: number, queue: ConsumptionQueue) => {
      const item = items.find((candidate) => candidate.episode_id === episodeID)!;
      item.queue_state = queue;
      return item;
    });

    render(<InboxPageClient />);
    const filters = within(screen.getByRole("group", { name: "转写状态筛选" }));
    const all = filters.getByRole("button", { name: "全部" });
    const completed = await filters.findByRole("button", { name: "已转写 4" });
    expect(all).toHaveAttribute("aria-pressed", "true");
    expect(screen.getByRole("button", { name: "打开 inbox 已保存 明细" })).toHaveAccessibleDescription("已转写");
    expect(screen.getByRole("button", { name: "打开 inbox 无逐字稿 明细" })).not.toHaveAccessibleDescription();
    expect(screen.getByRole("button", { name: "拖动《inbox 已保存》调整队列" })).toBeVisible();

    fireEvent.click(completed);
    expect(completed).toHaveAttribute("aria-pressed", "true");
    for (const queue of CONSUMPTION_QUEUES) {
      const column = within(queueSection(queue));
      expect(column.getByRole("button", { name: `打开 ${queue} 已保存 明细` })).toBeVisible();
      expect(column.queryByRole("button", { name: `打开 ${queue} 无逐字稿 明细` })).toBeNull();
      expect(column.getByLabelText("1 项已转写")).toBeVisible();
    }
    expect(screen.queryByRole("button", { name: /拖动/ })).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "将 focus 已保存 移动到其他队列" }));
    fireEvent.click(screen.getByRole("menuitem", { name: "移至 Someday" }));
    await waitFor(() => {
      expect(apiMocks.setQueue).toHaveBeenCalledWith(104, "someday", {
        acknowledgeFocusLimit: false,
        errorPresentation: "inline",
      });
      expect(within(queueSection("someday")).getByRole("button", { name: "打开 focus 已保存 明细" })).toBeVisible();
      expect(within(queueSection("focus")).getByText("此队列暂无已转写的单集。")).toBeVisible();
    });
    expect(completed).toHaveAccessibleName("已转写 4");
    expect(within(queueSection("someday")).getByLabelText("2 项已转写")).toBeVisible();

    fireEvent.click(all);
    const inbox = within(queueSection("inbox"));
    expect(inbox.getAllByRole("button", { name: /^打开 .* 明细$/ })).toEqual([
      inbox.getByRole("button", { name: "打开 inbox 无逐字稿 明细" }),
      inbox.getByRole("button", { name: "打开 inbox 已保存 明细" }),
    ]);
  });

  it("shows the empty filter and refreshes transcript availability after reading an episode", async () => {
    let hasTranscript = false;
    apiMocks.listQueue.mockImplementation(async (queue: ConsumptionQueue) => ({
      ...queuePayload(queue),
      items: queue === "inbox" ? [{ ...inboxItem, has_transcript: hasTranscript }] : [],
    }));

    render(<InboxPageClient />);
    const inbox = within(queueSection("inbox"));
    const filters = within(screen.getByRole("group", { name: "转写状态筛选" }));
    fireEvent.click(await filters.findByRole("button", { name: "已转写 0" }));
    expect(inbox.getByText("此队列暂无已转写的单集。")).toBeVisible();

    fireEvent.click(filters.getByRole("button", { name: "全部" }));
    fireEvent.click(inbox.getByRole("button", { name: "打开 可处理单集 明细" }));
    await screen.findByRole("main", { name: "可处理单集" });
    hasTranscript = true;
    fireEvent.click(screen.getByRole("button", { name: "返回列表" }));

    expect(await filters.findByRole("button", { name: "已转写 1" })).toBeVisible();
    expect(inbox.getByRole("button", { name: "打开 可处理单集 明细" })).toHaveAccessibleDescription("已转写");
  });

  it("renders mixed Show Notes from the public display document with semantic structure", async () => {
    mockSingleFocusItem(mixedShowNotesItem, mixedShowNotesDocument);

    render(<InboxPageClient />);
    fireEvent.click(
      await screen.findByRole("button", {
        name: "打开 AI 原生组织转型 明细",
      }),
    );

    const dialog = await screen.findByRole("main", {
      name: "AI 原生组织转型",
    });
    const showNotes = within(dialog).getByRole("tabpanel", {
      name: "Show Notes",
    });

    expect(
      await within(showNotes).findByRole("heading", {
        level: 1,
        name: "转型开场",
      }),
    ).toBeVisible();
    expect(
      within(showNotes).getByText("对齐事实").closest("strong"),
    ).not.toBeNull();
    expect(within(showNotes).getByRole("separator")).toBeVisible();
    const list = within(showNotes).getByRole("list");
    expect(list).toBeVisible();
    expect(within(list).getByText("建立共同语言").closest("li")).not.toBeNull();
    expect(
      within(showNotes).getByRole("link", { name: "延伸阅读" }),
    ).toHaveAttribute("href", "https://example.com/notes");
    expect(
      within(showNotes).getByRole("img", { name: "转型示意图" }),
    ).toBeVisible();
    expect(showNotes).not.toHaveTextContent("**");
    expect(showNotes.querySelector("br + br + br")).toBeNull();
  });

  it("keeps pure HTML semantic and safe in the Inbox detail", async () => {
    const content = [
      "<h2>HTML 标题</h2>",
      "<p><strong>HTML 重点</strong></p>",
      "<hr>",
      "<ul><li>HTML 列表项</li></ul>",
      '<p><a href="https://example.com/html" target="_blank" rel="noopener noreferrer">HTML 链接</a></p>',
      '<img src="https://i.typlog.com/cover.png" alt="HTML 图片">',
      '<script>alert("危险脚本")</script>',
      '<a href="javascript:alert(1)">危险 HTML 链接</a>',
      '<img src="javascript:alert(1)" onerror="alert(1)" alt="危险 HTML 图片">',
    ].join("");
    const htmlItem: ConsumptionItem = {
      ...inboxItem,
      episode_id: 225,
      episode_title: "纯 HTML 单集",
      queue_state: "focus",
      show_notes: content,
    };
    mockSingleFocusItem(htmlItem, { content, format: "html" });

    render(<InboxPageClient />);
    fireEvent.click(
      await screen.findByRole("button", { name: "打开 纯 HTML 单集 明细" }),
    );
    const dialog = await screen.findByRole("main", { name: "纯 HTML 单集" });
    const showNotes = within(dialog).getByRole("tabpanel", {
      name: "Show Notes",
    });

    expect(
      await within(showNotes).findByRole("heading", {
        level: 2,
        name: "HTML 标题",
      }),
    ).toBeVisible();
    expect(
      within(showNotes).getByText("HTML 重点").closest("strong"),
    ).not.toBeNull();
    expect(within(showNotes).getByRole("separator")).toBeVisible();
    expect(within(showNotes).getByRole("list")).toBeVisible();
    expect(
      within(showNotes).getByRole("link", { name: "HTML 链接" }),
    ).toHaveAttribute("target", "_blank");
    expect(
      within(showNotes).getByRole("img", { name: "HTML 图片" }),
    ).toBeVisible();
    expect(showNotes).not.toHaveTextContent("危险脚本");
    expect(
      within(showNotes).queryByRole("link", { name: "危险 HTML 链接" }),
    ).not.toBeInTheDocument();
    expect(
      within(showNotes).getByRole("img", { name: "危险 HTML 图片" }),
    ).not.toHaveAttribute("src");
  });

  it("renders pure Markdown semantics while blocking unsafe raw content", async () => {
    const content = [
      "# Markdown 标题",
      "**Markdown 重点**",
      "---",
      "1. Markdown 列表项",
      "[Markdown 链接](https://example.com/markdown)",
      "![Markdown 图片](https://i.typlog.com/cover.png)",
      "[危险 Markdown 链接](javascript:alert(1))",
      '<script>alert("Markdown 危险脚本")</script>',
    ].join("\n\n");
    const markdownItem: ConsumptionItem = {
      ...inboxItem,
      episode_id: 226,
      episode_title: "纯 Markdown 单集",
      queue_state: "focus",
      show_notes: content,
    };
    mockSingleFocusItem(markdownItem, { content, format: "markdown" });

    render(<InboxPageClient />);
    fireEvent.click(
      await screen.findByRole("button", {
        name: "打开 纯 Markdown 单集 明细",
      }),
    );
    const dialog = await screen.findByRole("main", {
      name: "纯 Markdown 单集",
    });
    const showNotes = within(dialog).getByRole("tabpanel", {
      name: "Show Notes",
    });

    expect(
      await within(showNotes).findByRole("heading", {
        level: 1,
        name: "Markdown 标题",
      }),
    ).toBeVisible();
    expect(
      within(showNotes).getByText("Markdown 重点").closest("strong"),
    ).not.toBeNull();
    expect(within(showNotes).getByRole("separator")).toBeVisible();
    expect(within(showNotes).getByRole("list")).toBeVisible();
    expect(
      within(showNotes).getByRole("link", { name: "Markdown 链接" }),
    ).toHaveAttribute("target", "_blank");
    expect(
      within(showNotes).getByRole("img", { name: "Markdown 图片" }),
    ).toBeVisible();
    expect(
      within(showNotes).queryByRole("link", {
        name: "危险 Markdown 链接",
      }),
    ).not.toBeInTheDocument();
    expect(showNotes).not.toHaveTextContent("Markdown 危险脚本");
  });

  it("keeps ordinary text readable through the Markdown display contract", async () => {
    const plainTextItem: ConsumptionItem = {
      ...inboxItem,
      episode_id: 227,
      episode_title: "普通文本单集",
      queue_state: "focus",
      show_notes: "第一段普通文本。\n第二行仍然可读。",
    };
    mockSingleFocusItem(plainTextItem, {
      content: "第一段普通文本。\n第二行仍然可读。",
      format: "markdown",
    });

    render(<InboxPageClient />);
    fireEvent.click(
      await screen.findByRole("button", { name: "打开 普通文本单集 明细" }),
    );
    const dialog = await screen.findByRole("main", { name: "普通文本单集" });
    expect(
      await within(dialog).findByText(/第一段普通文本。/),
    ).toHaveTextContent("第一段普通文本。 第二行仍然可读。");
  });

  it("uses the display document for the empty state without rewriting stored Show Notes", async () => {
    const emptyItem: ConsumptionItem = {
      ...inboxItem,
      episode_id: 228,
      episode_title: "空 Show Notes 单集",
      queue_state: "focus",
      show_notes: "<p>库存原文仍被保留</p>",
    };
    mockSingleFocusItem(emptyItem, { content: "", format: "markdown" });

    render(<InboxPageClient />);
    fireEvent.click(
      await screen.findByRole("button", {
        name: "打开 空 Show Notes 单集 明细",
      }),
    );
    const dialog = await screen.findByRole("main", {
      name: "空 Show Notes 单集",
    });
    expect(
      await within(dialog).findByText("该单集暂无 Show Notes。"),
    ).toBeVisible();
    expect(
      within(dialog).queryByText("库存原文仍被保留"),
    ).not.toBeInTheDocument();
  });

  it("links recent completions to the independent history view", async () => {
    render(<InboxPageClient />);

    const recent = queueSection("done");
    expect(
      await within(recent).findByRole("link", { name: "完成历史" }),
    ).toHaveAttribute("href", "/inbox/history");
  });

  it("opens a matching queue and its transcript from the filtered empty state", async () => {
    const item = { ...inboxItem, queue_state: "focus" as const, has_transcript: true };
    mockSingleFocusItem(item);
    window.history.replaceState({}, "", "/inbox?transcript=1");
    render(<InboxPageClient />);
    fireEvent.click(await within(queueSection("inbox")).findByRole("button", { name: "查看 Focus 的 1 集" }));
    expect(new URLSearchParams(window.location.search).get("queue")).toBe("focus");
    fireEvent.click(within(queueSection("focus")).getByRole("button", { name: `打开 ${item.episode_title} 明细` }));
    expect(new URLSearchParams(window.location.search).get("tab")).toBe("transcript");
    fireEvent.click(await screen.findByRole("button", { name: "返回列表" }));
    await waitFor(() => expect(window.location.pathname).toBe("/inbox"));
    expect(screen.getByRole("button", { name: "已转写 1" })).toHaveAttribute("aria-pressed", "true");
  });

  it("closes a routed people layer before the episode on Escape", async () => {
    window.history.replaceState({}, "", "/episodes/101?tab=transcript&artifact=transcript&panel=people");
    render(<InboxPageClient />);
    const dialog=await screen.findByRole("main", { name: "可处理单集" });
    fireEvent.keyDown(dialog,{key:"Escape"});
    expect(dialog).toBeVisible();
    expect(window.location.pathname).toBe("/episodes/101");
    expect(new URLSearchParams(window.location.search).has("panel")).toBe(false);
  });

  it("keeps the address in sync with detail, tabs and close", async () => {
    render(<InboxPageClient />);
    fireEvent.click(await screen.findByRole("button", { name: "打开 可处理单集 明细" }));
    const dialog = await screen.findByRole("main");
    expect(window.location.pathname).toBe("/episodes/101");
    fireEvent.click(within(dialog).getByRole("tab", { name: "笔记" }));
    expect(new URLSearchParams(window.location.search).get("tab")).toBe("notes");
    fireEvent.click(within(dialog).getByRole("tab", { name: "Show Notes" }));
    expect(new URLSearchParams(window.location.search).has("tab")).toBe(false);
  });

  it("opens detail directly when requested by a queue link", async () => {
    window.history.replaceState({}, "", "/inbox?queue=inbox&episode=101&detail=1");
    render(<InboxPageClient />);
    expect(await screen.findByRole("main", { name: "可处理单集" })).toBeVisible();
  });

  it("locates and focuses an action-queue item linked from history", async () => {
    window.history.replaceState({}, "", "/inbox?queue=inbox&episode=101");
    render(<InboxPageClient />);

    const trigger = await screen.findByRole("button", {
      name: "打开 可处理单集 明细",
    });
    await waitFor(() => expect(trigger).toHaveFocus());
    expect(HTMLElement.prototype.scrollIntoView).toHaveBeenCalledWith({
      behavior: "auto",
      block: "center",
      inline: "center",
    });
  });

  it("loads four queues independently and keeps healthy queues visible when one fails", async () => {
    apiMocks.listQueue.mockImplementation(async (queue: ConsumptionQueue) => {
      if (queue === "someday") throw new Error("Someday 暂不可用");
      return queuePayload(queue);
    });

    render(<InboxPageClient />);

    expect(await screen.findByText("可处理单集")).toHaveAttribute(
      "data-editorial-display-text",
      "true",
    );
    expect(screen.getByRole("heading", { name: "Focus" })).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Done" })).toBeInTheDocument();
    expect(
      await screen.findByText("Someday 加载失败，不影响其他队列。"),
    ).toBeInTheDocument();
    expect(
      within(queueSection("inbox")).getByText("可处理单集"),
    ).toBeInTheDocument();
  });

  it("keeps action queues usable while recent completions load or fail", async () => {
    let rejectDone!: (error: Error) => void;
    const pendingDone = new Promise<ConsumptionQueuePayload>(
      (_resolve, reject) => {
        rejectDone = reject;
      },
    );
    apiMocks.listQueue.mockImplementation((queue: ConsumptionQueue) =>
      queue === "done" ? pendingDone : Promise.resolve(queuePayload(queue)),
    );

    render(<InboxPageClient />);

    expect(
      await within(queueSection("inbox")).findByText("可处理单集"),
    ).toBeInTheDocument();
    expect(
      within(queueSection("done")).getByText("正在加载 Done…"),
    ).toBeInTheDocument();
    expect(
      within(queueSection("done")).queryByText("最近 7 天还没有完成的单集。"),
    ).toBeNull();

    rejectDone(new Error("最近完成暂不可用"));
    expect(
      await within(queueSection("done")).findByText(
        "Done 加载失败，不影响其他队列。",
      ),
    ).toBeInTheDocument();
    expect(
      within(queueSection("inbox")).getByText("可处理单集"),
    ).toBeInTheDocument();
  });

  it("shows the actual bounded recent-completion count, overflow, and completion time", async () => {
    const completedItem: ConsumptionItem = {
      ...inboxItem,
      queue_state: "done",
      completed_at: "2026-08-23T08:30:00Z",
    };
    apiMocks.getSummary.mockResolvedValue({
      ...emptySummary,
      counts: { ...emptySummary.counts, done: 37 },
    });
    apiMocks.listQueue.mockImplementation(async (queue: ConsumptionQueue) => ({
      ...queuePayload(queue),
      items: queue === "done" ? [completedItem] : queuePayload(queue).items,
      has_more: queue === "done",
    }));

    render(<InboxPageClient />);

    const recentSection = queueSection("done");
    expect(
      await within(recentSection).findByText("可处理单集"),
    ).toBeInTheDocument();
    expect(within(recentSection).getByLabelText("1 项")).toHaveTextContent("1");
    expect(
      within(recentSection).getByText("最近 7 天还有未展示的完成记录。"),
    ).toBeInTheDocument();
    expect(within(recentSection).getByText(/完成于 8\/23/)).toBeInTheDocument();
  });

  it("offers a page-session undo and restores the canonical queue position", async () => {
    let currentQueue: ConsumptionQueue = "inbox";
    const completedItem: ConsumptionItem = {
      ...inboxItem,
      queue_state: "done",
      completed_at: new Date().toISOString(),
      completion_undo: {
        token: "signed-page-session-token",
        expires_at: new Date(Date.now() + 5_000).toISOString(),
      },
    };
    apiMocks.listQueue.mockImplementation(async (queue: ConsumptionQueue) => ({
      queue_state: queue,
      revision: currentQueue === queue ? 2 : 1,
      items:
        currentQueue === queue
          ? [{ ...inboxItem, queue_state: currentQueue }]
          : [],
      has_more: false,
    }));
    apiMocks.setQueue.mockImplementation(async () => {
      currentQueue = "done";
      return completedItem;
    });
    apiMocks.undoCompletion.mockImplementation(async () => {
      currentQueue = "inbox";
      return {
        queues: {
          inbox: {
            queue_state: "inbox",
            revision: 3,
            items: [inboxItem],
            has_more: false,
          },
          done: {
            queue_state: "done",
            revision: 3,
            items: [],
            has_more: false,
          },
        },
      };
    });

    render(<InboxPageClient />);
    fireEvent.click(
      await screen.findByRole("button", {
        name: "将 可处理单集 标记完成",
      }),
    );

    const notice = await screen.findByRole("complementary", { name: "完成提示" });
    expect(notice).toHaveTextContent("已移至 Done");
    expect(notice).toHaveTextContent("可处理单集");
    expect(notice).not.toHaveTextContent(/\d+ 秒/);
    fireEvent.click(
      screen.getByRole("button", { name: "撤销完成 可处理单集" }),
    );

    await waitFor(() =>
      expect(apiMocks.undoCompletion).toHaveBeenCalledWith(
        101,
        "signed-page-session-token",
      ),
    );
    expect(
      await within(queueSection("inbox")).findByText("可处理单集"),
    ).toBeInTheDocument();
    expect(within(queueSection("done")).queryByText("可处理单集")).toBeNull();
    expect(
      screen.queryByRole("button", { name: "撤销完成 可处理单集" }),
    ).toBeNull();
  });

  it("refreshes canonical state when completion undo conflicts", async () => {
    const completedItem: ConsumptionItem = {
      ...inboxItem,
      queue_state: "done",
      completion_undo: {
        token: "conflicting-token",
        expires_at: new Date(Date.now() + 5_000).toISOString(),
      },
    };
    apiMocks.setQueue.mockResolvedValue(completedItem);
    apiMocks.undoCompletion.mockRejectedValue(new Error("state changed"));
    apiMocks.isCompletionUndoConflict.mockReturnValue(true);

    render(<InboxPageClient />);
    const completeButton = await screen.findByRole("button", {
      name: "将 可处理单集 标记完成",
    });
    const initialLoads = apiMocks.listQueue.mock.calls.length;
    fireEvent.click(completeButton);
    await screen.findByRole("button", {
      name: "撤销完成 可处理单集",
    });
    await waitFor(() =>
      expect(apiMocks.listQueue).toHaveBeenCalledTimes(initialLoads + 2),
    );
    const loadsBeforeUndo = apiMocks.listQueue.mock.calls.length;
    fireEvent.click(
      screen.getByRole("button", {
        name: "撤销完成 可处理单集",
      }),
    );

    expect(
      await screen.findByText(
        "《可处理单集》状态已变更，无法撤销。",
      ),
    ).toBeInTheDocument();
    await waitFor(() =>
      expect(apiMocks.listQueue).toHaveBeenCalledTimes(loadsBeforeUndo + 4),
    );
  });

  it("expires each Done action independently and leaves the later episode undoable", async () => {
    const second = { ...inboxItem, episode_id: 102, episode_title: "第二集" };
    apiMocks.listQueue.mockImplementation(async (queue: ConsumptionQueue) => ({
      ...queuePayload(queue),
      items: queue === "inbox" ? [inboxItem, second] : [],
    }));
    apiMocks.setQueue.mockImplementation(async (episodeId: number) => ({
      ...(episodeId === 101 ? inboxItem : second),
      queue_state: "done",
      completion_undo: {
        token: `undo-${episodeId}`,
        expires_at: new Date(Date.now() + 5000).toISOString(),
      },
    }));
    render(<InboxPageClient />);
    const firstButton = await screen.findByRole("button", { name: "将 可处理单集 标记完成" });
    vi.useFakeTimers();
    try {
      await act(async () => { fireEvent.click(firstButton); });
      await act(async () => { vi.advanceTimersByTime(2000); });
      await act(async () => {
        fireEvent.click(screen.getByRole("button", { name: "将 第二集 标记完成" }));
      });
      expect(screen.getByRole("button", { name: "撤销完成 可处理单集" })).toBeEnabled();
      expect(screen.getByRole("button", { name: "撤销完成 第二集" })).toBeEnabled();

      await act(async () => { vi.advanceTimersByTime(3000); });
      expect(screen.queryByRole("button", { name: "撤销完成 可处理单集" })).toBeNull();
      await act(async () => {
        fireEvent.click(screen.getByRole("button", { name: "撤销完成 第二集" }));
      });
      expect(apiMocks.undoCompletion).toHaveBeenCalledExactlyOnceWith(102, "undo-102");
      expect(screen.queryByRole("complementary", { name: "完成提示" })).toBeNull();
    } finally {
      vi.useRealTimers();
    }
  });

  it("keeps both actions and the latest queue state when their responses arrive out of order", async () => {
    const second = { ...inboxItem, episode_id: 102, episode_title: "第二集" };
    const episodes = [inboxItem, second];
    const completed = episodes.map((item): ConsumptionItem => ({
      ...item,
      queue_state: "done",
      completion_undo: {
        token: `undo-${item.episode_id}`,
        expires_at: new Date(Date.now() + 5000).toISOString(),
      },
    }));
    const snapshot = (queue: ConsumptionQueue, revision: number, items: ConsumptionItem[]) => ({
      ...queuePayload(queue), revision, items,
    });
    apiMocks.listQueue.mockImplementation(async (queue: ConsumptionQueue) =>
      snapshot(queue, 1, queue === "inbox" ? episodes : []),
    );
    let resolveFirstCompletion!: (value: ConsumptionItem) => void;
    apiMocks.setQueue.mockImplementation((id: number) => id === 101
      ? new Promise<ConsumptionItem>((resolve) => { resolveFirstCompletion = resolve; })
      : Promise.resolve(completed[1]),
    );
    render(<InboxPageClient />);
    fireEvent.click(await screen.findByRole("button", { name: "将 可处理单集 标记完成" }));
    fireEvent.click(screen.getByRole("button", { name: "将 第二集 标记完成" }));
    const undoSecond = await screen.findByRole("button", { name: "撤销完成 第二集" });
    await act(async () => { resolveFirstCompletion(completed[0]); });
    const undoFirst = screen.getByRole("button", { name: "撤销完成 可处理单集" });

    let resolveOlderUndo!: (value: { queues: Partial<Record<ConsumptionQueue, ConsumptionQueuePayload>> }) => void;
    apiMocks.undoCompletion.mockImplementation((id: number) => id === 102
      ? new Promise((resolve) => { resolveOlderUndo = resolve; })
      : Promise.resolve({ queues: {
        inbox: snapshot("inbox", 5, episodes),
        done: snapshot("done", 5, []),
      } }),
    );
    fireEvent.click(undoSecond);
    fireEvent.click(undoFirst);
    await waitFor(() => expect(screen.queryByRole("button", { name: "撤销完成 可处理单集" })).toBeNull());
    await act(async () => {
      resolveOlderUndo({ queues: {
        inbox: snapshot("inbox", 4, [second]),
        done: snapshot("done", 4, [completed[0]]),
      } });
    });
    expect(apiMocks.undoCompletion.mock.calls).toEqual([[102, "undo-102"], [101, "undo-101"]]);
    expect(within(queueSection("inbox")).getByText("可处理单集")).toBeInTheDocument();
    expect(within(queueSection("inbox")).getByText("第二集")).toBeInTheDocument();
    expect(within(queueSection("done")).queryByText("可处理单集")).toBeNull();
  });

  it("uses the canonical server order instead of queue activity timestamps", async () => {
    const serverFirst: ConsumptionItem = {
      ...inboxItem,
      episode_id: 102,
      episode_title: "服务端首项",
      queue_updated_at: "2026-08-01T08:00:00Z",
    };
    apiMocks.listQueue.mockImplementation(async (queue: ConsumptionQueue) => ({
      queue_state: queue,
      revision: 6,
      items: queue === "inbox" ? [serverFirst, inboxItem] : [],
      has_more: false,
    }));

    render(<InboxPageClient />);

    const cards = await within(queueSection("inbox")).findAllByRole("button", {
      name: /打开 .* 明细/,
    });
    expect(cards.map((card) => card.getAttribute("aria-label"))).toEqual([
      "打开 服务端首项 明细",
      "打开 可处理单集 明细",
    ]);
  });

  it("rolls a failed move back to the server-known queue and offers retry", async () => {
    apiMocks.setQueue.mockRejectedValueOnce(new Error("保存失败"));
    render(<InboxPageClient />);

    fireEvent.click(
      await screen.findByRole("button", {
        name: "将 可处理单集 标记完成",
      }),
    );

    expect(
      await screen.findByText("这次移动没有保存，单集仍在原队列。请刷新页面后再试。"),
    ).toBeInTheDocument();
    expect(
      within(queueSection("inbox")).getByText("可处理单集"),
    ).toBeInTheDocument();
    expect(within(queueSection("done")).queryByText("可处理单集")).toBeNull();
    expect(
      screen.getByRole("button", { name: "重试移动 可处理单集" }),
    ).toBeInTheDocument();
  });

  it("keeps a detail queue failure and retry reachable inside the dialog", async () => {
    let resolveRetry!: (item: ConsumptionItem) => void;
    apiMocks.setQueue
      .mockRejectedValueOnce(new Error("保存失败"))
      .mockReturnValueOnce(
        new Promise<ConsumptionItem>((resolve) => {
          resolveRetry = resolve;
        }),
      );
    render(<InboxPageClient />);

    fireEvent.click(
      await screen.findByRole("button", { name: "打开 可处理单集 明细" }),
    );
    const dialog = await screen.findByRole("main", {
      name: "可处理单集",
    });
    fireEvent.click(
      within(dialog).getByRole("button", {
        name: "当前队列 Inbox，打开切换菜单",
      }),
    );
    fireEvent.click(
      within(dialog).getByRole("menuitem", { name: "Someday" }),
    );

    const failure = await within(dialog).findByRole("alert");
    expect(within(failure).getByText(
      "这次移动没有保存，单集仍在原队列。请刷新页面后再试。",
    )).toBeVisible();
    expect(within(failure).getByText("保存失败")).not.toBeVisible();
    expect(screen.getAllByText("排障详情")).toHaveLength(1);

    fireEvent.click(
      within(failure).getByRole("button", {
        name: "重试移动 可处理单集",
      }),
    );
    await waitFor(() => expect(apiMocks.setQueue).toHaveBeenCalledTimes(2));
    expect(apiMocks.setQueue).toHaveBeenLastCalledWith(101, "someday", {
      acknowledgeFocusLimit: false,
      errorPresentation: "inline",
    });
    const savingTrigger = within(dialog).getByRole("button", {
      name: "当前队列 Inbox，正在保存队列",
    });
    expect(savingTrigger).toHaveTextContent("Inbox · 保存中…");
    expect(savingTrigger).toHaveFocus();
    expect(
      within(dialog).getByRole("status", { name: "队列保存状态" }),
    ).toHaveTextContent("正在保存队列");
    expect(
      within(dialog).queryByRole("button", {
        name: "当前队列 Someday，打开切换菜单",
      }),
    ).not.toBeInTheDocument();

    await act(async () => {
      resolveRetry({ ...inboxItem, queue_state: "someday" });
    });
    await waitFor(() =>
      expect(within(dialog).queryByRole("alert")).not.toBeInTheDocument(),
    );
    expect(
      within(dialog).getByRole("button", {
        name: "当前队列 Someday，打开切换菜单",
      }),
    ).toBeVisible();
  });

  it("requires explicit confirmation before adding an eighth Focus item", async () => {
    apiMocks.getSummary.mockResolvedValue({
      ...emptySummary,
      counts: { ...emptySummary.counts, focus: 7 },
    });
    render(<InboxPageClient />);

    fireEvent.click(
      await screen.findByRole("button", {
        name: "将 可处理单集 移动到其他队列",
      }),
    );
    fireEvent.click(screen.getByRole("menuitem", { name: "移至 Focus" }));

    expect(
      screen.getByRole("alertdialog", { name: "Focus 已有 7 项" }),
    ).toBeInTheDocument();
    expect(apiMocks.setQueue).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole("button", { name: "仍加入 Focus" }));
    await waitFor(() => {
      expect(apiMocks.setQueue).toHaveBeenCalledWith(101, "focus", {
        acknowledgeFocusLimit: true,
        errorPresentation: "inline",
      });
    });
  });

  it("mounts the move menu outside its card stacking context", async () => {
    render(<InboxPageClient />);
    const trigger = await screen.findByRole("button", {
      name: "将 可处理单集 移动到其他队列",
    });
    const card = trigger.closest("article");

    fireEvent.click(trigger);

    const menu = screen.getByRole("menu", { name: "移动 可处理单集" });
    expect(menu.parentElement).toBe(document.body);
    expect(card).not.toContainElement(menu);
    await waitFor(() =>
      expect(
        screen.getByRole("menuitem", { name: "移至 Focus" }),
      ).toHaveFocus(),
    );

    fireEvent.pointerDown(menu);
    expect(menu).toBeInTheDocument();

    fireEvent.pointerDown(document.body);
    await waitFor(() =>
      expect(
        screen.queryByRole("menu", { name: "移动 可处理单集" }),
      ).toBeNull(),
    );
  });

  it("places the move menu above its trigger when it would overflow", async () => {
    render(<InboxPageClient />);
    const trigger = await screen.findByRole("button", {
      name: "将 可处理单集 移动到其他队列",
    });
    vi.spyOn(trigger, "getBoundingClientRect").mockReturnValue({
      top: 700,
      right: 300,
      bottom: 744,
      left: 256,
      width: 44,
      height: 44,
      x: 256,
      y: 700,
      toJSON: () => ({}),
    });

    fireEvent.click(trigger);
    const menu = screen.getByRole("menu", { name: "移动 可处理单集" });
    vi.spyOn(menu, "getBoundingClientRect").mockReturnValue({
      top: 0,
      right: 300,
      bottom: 144,
      left: 144,
      width: 156,
      height: 144,
      x: 144,
      y: 0,
      toJSON: () => ({}),
    });
    fireEvent(window, new Event("resize"));

    await waitFor(() => {
      const menuTop = Number.parseFloat(menu.style.top);
      expect(menuTop).toBeLessThan(700);
      expect(menuTop + 144).toBeLessThanOrEqual(window.innerHeight);
    });
  });

  it("closes the move menu with Escape and restores trigger focus", async () => {
    render(<InboxPageClient />);
    const trigger = await screen.findByRole("button", {
      name: "将 可处理单集 移动到其他队列",
    });

    fireEvent.click(trigger);
    await waitFor(() =>
      expect(
        screen.getByRole("menuitem", { name: "移至 Focus" }),
      ).toHaveFocus(),
    );
    fireEvent.keyDown(document, { key: "Escape" });

    await waitFor(() =>
      expect(
        screen.queryByRole("menu", { name: "移动 可处理单集" }),
      ).toBeNull(),
    );
    expect(trigger).toHaveFocus();
  });

  it("traverses move menu items with menu navigation keys", async () => {
    render(<InboxPageClient />);
    fireEvent.click(
      await screen.findByRole("button", {
        name: "将 可处理单集 移动到其他队列",
      }),
    );
    const menu = screen.getByRole("menu", { name: "移动 可处理单集" });
    const focusItem = screen.getByRole("menuitem", { name: "移至 Focus" });
    const somedayItem = screen.getByRole("menuitem", {
      name: "移至 Someday",
    });
    const doneItem = screen.getByRole("menuitem", { name: "标记完成" });

    await waitFor(() => expect(focusItem).toHaveFocus());
    fireEvent.keyDown(menu, { key: "ArrowDown" });
    expect(somedayItem).toHaveFocus();
    fireEvent.keyDown(menu, { key: "End" });
    expect(doneItem).toHaveFocus();
    fireEvent.keyDown(menu, { key: "ArrowDown" });
    expect(focusItem).toHaveFocus();
    fireEvent.keyDown(menu, { key: "ArrowUp" });
    expect(doneItem).toHaveFocus();
    fireEvent.keyDown(menu, { key: "Home" });
    expect(focusItem).toHaveFocus();
  });

  it("returns focus to the originating card after closing detail", async () => {
    render(<InboxPageClient />);
    const trigger = await screen.findByRole("button", {
      name: "打开 可处理单集 明细",
    });

    fireEvent.click(trigger);
    expect(
      await screen.findByRole("main", { name: "可处理单集" }),
    ).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "返回列表" }));

    await waitFor(() => expect(trigger).toHaveFocus());
  });

  it("keeps the full action-workbench flow usable through the fixed detail tabs", async () => {
    render(<InboxPageClient />);
    const trigger = await screen.findByRole("button", {
      name: "打开 可处理单集 明细",
    });

    fireEvent.click(trigger);
    const dialog = await screen.findByRole("main", {
      name: "可处理单集",
    });
    const tabs = within(dialog).getAllByRole("tab");
    expect(tabs.map((tab) => tab.textContent)).toEqual([
      "Show Notes",
      "转写",
      "笔记",
    ]);
    expect(within(dialog).getByText("正文")).toBeVisible();

    fireEvent.click(within(dialog).getByRole("tab", { name: "笔记" }));
    expect(within(dialog).queryByText("备注与标签")).not.toBeInTheDocument();
    expect(
      within(dialog).getByRole("region", { name: "单集笔记与标签" }),
    ).toBeVisible();
    expect(within(dialog).queryByText("YOUR CONTEXT")).not.toBeInTheDocument();

    fireEvent.click(
      within(dialog).getByRole("button", { name: "返回列表" }),
    );
    await waitFor(() => expect(trigger).toHaveFocus());
  });

  it("keeps the desktop detail in place with Copilot open and restores list context on return", async () => {
    render(<InboxPageClient />);
    const trigger = await screen.findByRole("button", {
      name: "打开 可处理单集 明细",
    });
    const boardViewport = screen.getByRole("region", {
      name: "行动工作台",
    });
    boardViewport.scrollLeft = 137;

    fireEvent.click(trigger);
    const dialog = await screen.findByRole("main", {
      name: "可处理单集",
    });
    const showNotes = within(dialog).getByRole("tabpanel", {
      name: "Show Notes",
    });
    const source = within(showNotes).getByText("正文");
    const range = document.createRange();
    range.selectNodeContents(source);
    const selectionSpy = vi.spyOn(window, "getSelection").mockReturnValue({
      isCollapsed: false,
      rangeCount: 1,
      getRangeAt: () => range,
      toString: () => "正文",
    } as unknown as Selection);
    fireEvent(document, new Event("selectionchange"));

    const detailScroll = dialog.querySelector<HTMLElement>("[data-detail-scroll]")!;
    detailScroll.scrollTop = 164;
    fireEvent.click(within(dialog).getByRole("tab", { name: "笔记" }));

    const openCopilot = within(dialog).getByRole("button", {
      name: "单集助手",
    });
    fireEvent.click(openCopilot);

    const workspace = await within(dialog).findByRole("complementary", {
      name: "单集助手",
    });
    expect(within(dialog).getByRole("tab", { name: "笔记" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    expect(within(workspace).getByText("已选 Show Notes")).toBeVisible();
    const closeCopilot = within(workspace).getByRole("button", {
      name: "关闭助手",
    });
    await waitFor(() => expect(closeCopilot).toHaveFocus());
    expect(detailScroll.scrollTop).toBe(164);

    boardViewport.scrollLeft = 0;
    detailScroll.scrollTop = 232;
    fireEvent.click(closeCopilot);

    await waitFor(() => expect(openCopilot).toHaveFocus());
    expect(
      within(dialog).queryByRole("complementary", {
        name: "单集助手",
      }),
    ).not.toBeInTheDocument();
    expect(within(dialog).getByRole("tab", { name: "笔记" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    expect(detailScroll.scrollTop).toBe(232);
    fireEvent.click(within(dialog).getByRole("button", { name: "返回列表" }));
    await waitFor(() => expect(boardViewport.scrollLeft).toBe(137));
    selectionSpy.mockRestore();
  });

  it.each([390, 800])(
    "uses a dedicated narrow-screen Copilot at %ipx and returns to the same detail state",
    async (viewportWidth) => {
      const previousWidth = window.innerWidth;
      Object.defineProperty(window, "innerWidth", {
        configurable: true,
        value: viewportWidth,
      });
      try {
        render(<InboxPageClient />);
        fireEvent.click(
          await screen.findByRole("button", {
            name: "打开 可处理单集 明细",
          }),
        );
        const detailDialog = await screen.findByRole("main", {
          name: "可处理单集",
        });
        fireEvent.click(
          within(detailDialog).getByRole("tab", { name: "笔记" }),
        );
        const openCopilot = within(detailDialog).getByRole("button", {
          name: "单集助手",
        });
        fireEvent.click(openCopilot);

        const mobileDialog = await screen.findByRole("main", {
          name: "单集助手",
        });
        const workspace = within(mobileDialog).getByRole("complementary", {
          name: "单集助手",
        });
        const returnButton = within(workspace).getByRole("button", {
          name: "返回单集",
        });
        await waitFor(() => expect(returnButton).toHaveFocus());
        expect(
          within(mobileDialog).queryByRole("tablist", {
            name: "单集详情内容",
          }),
        ).not.toBeInTheDocument();

        fireEvent.click(returnButton);

        const restoredDialog = await screen.findByRole("main", {
          name: "可处理单集",
        });
        expect(
          within(restoredDialog).getByRole("tab", { name: "笔记" }),
        ).toHaveAttribute("aria-selected", "true");
        await waitFor(() => expect(openCopilot).toHaveFocus());
      } finally {
        Object.defineProperty(window, "innerWidth", {
          configurable: true,
          value: previousWidth,
        });
        fireEvent(window, new Event("resize"));
      }
    },
  );

  it("keeps the Copilot question, quote, and partial answer through failure, close, and retry", async () => {
    apiMocks.askCopilot
      .mockImplementationOnce(async (_episodeId, _request, onEvent) => {
        onEvent({
          type: "answer_delta",
          message: "已生成的部分回答。",
          transcript_used: false,
          private_note_included: false,
        });
        throw new Error("连接中断");
      })
      .mockImplementationOnce(async (_episodeId, _request, onEvent) => {
        onEvent({
          type: "answer_delta",
          message: "重试后的完整回答。",
          transcript_used: false,
          private_note_included: false,
        });
        onEvent({
          type: "complete",
          message: "回答完成",
          transcript_used: false,
          private_note_included: false,
          first_content_ms: 180,
          total_ms: 640,
        });
      });

    render(<InboxPageClient />);
    fireEvent.click(
      await screen.findByRole("button", {
        name: "打开 可处理单集 明细",
      }),
    );
    const dialog = await screen.findByRole("main", {
      name: "可处理单集",
    });
    const source = within(dialog).getByText("正文");
    const range = document.createRange();
    range.selectNodeContents(source);
    const selectionSpy = vi.spyOn(window, "getSelection").mockReturnValue({
      isCollapsed: false,
      rangeCount: 1,
      getRangeAt: () => range,
      toString: () => "正文",
    } as unknown as Selection);
    fireEvent(document, new Event("selectionchange"));
    fireEvent.click(within(dialog).getByRole("button", { name: "单集助手" }));

    const question = await within(dialog).findByRole("textbox", {
      name: "向单集助手提问",
    });
    fireEvent.change(question, { target: { value: "这段内容说明什么？" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "提问" }));

    expect(await within(dialog).findByText("已生成的部分回答。")).toBeVisible();
    expect(await within(dialog).findByRole("alert")).toHaveTextContent(
      "问题、选区和已有答案已保留",
    );
    expect(
      within(
        within(dialog).getByRole("tabpanel", { name: "Show Notes" }),
      ).getByText("正文"),
    ).toBeInTheDocument();

    fireEvent.click(within(dialog).getByRole("button", { name: "关闭助手" }));
    await waitFor(() =>
      expect(
        within(dialog).getByRole("button", { name: "单集助手" }),
      ).toHaveFocus(),
    );
    fireEvent.click(within(dialog).getByRole("button", { name: "单集助手" }));

    expect(await within(dialog).findByText("已生成的部分回答。")).toBeVisible();
    expect(
      within(dialog).getByRole("textbox", { name: "向单集助手提问" }),
    ).toHaveValue("这段内容说明什么？");
    expect(within(dialog).getByText("已选 Show Notes")).toBeVisible();
    fireEvent.click(within(dialog).getByRole("button", { name: "重试" }));

    expect(await within(dialog).findByText("重试后的完整回答。")).toBeVisible();
    expect(within(dialog).queryByText("已选 Show Notes")).toBeNull();
    selectionSpy.mockRestore();
  }, 12000);

  it("reads native Minutes from the current processing artifact", async () => {
    const nativeArtifact = mockNativeMinutesProcessing();
    const dialog = await openNativeMinutesDetail();

    expect(
      await within(dialog).findByRole("heading", {
        name: "妙记原生纪要",
      }),
    ).toBeVisible();
    expect(
      within(dialog).getByRole("tab", { name: "纪要" }),
    ).toHaveAttribute("aria-selected", "true");
    expect(apiMocks.getArtifactContent).toHaveBeenCalledWith(
      nativeArtifact.id,
      "minutes_summary",
    );
  });

  it("synchronizes managed audio with the structured transcript", async () => {
    mockNativeMinutesProcessing();
    const dialog = await openNativeTranscript();

    expect(within(dialog).getByText("开场")).toBeVisible();
    expect(within(dialog).getByText("中段")).toBeVisible();
    expect(within(dialog).getByText("尾段")).toBeVisible();
    // Normal completion stays quiet: no segment census or availability
    // caption; the readable body and the idle player carry the meaning.
    expect(
      within(dialog).queryByText(/逐字稿 · \d+ 段/),
    ).not.toBeInTheDocument();
    expect(within(dialog).queryByText("音频可用")).not.toBeInTheDocument();
    expect(
      within(dialog).queryByRole("button", { name: "恢复音频" }),
    ).not.toBeInTheDocument();
    // The transcript opens with an idle player: no audio source is mounted
    // and the progress range comes from the server-provided duration.
    expect(within(dialog).queryByText("正在加载音频…")).not.toBeInTheDocument();
    expect(within(dialog).getByText("00:00 / 01:30")).toBeVisible();

    const audio = dialog.querySelector("audio")!;
    expect(audio).not.toHaveAttribute("src");
    let paused = true;
    Object.defineProperties(audio, {
      duration: { configurable: true, value: 90 },
      currentTime: { configurable: true, writable: true, value: 0 },
      paused: { configurable: true, get: () => paused },
    });
    const play = vi.fn(async () => {
      paused = false;
      fireEvent.play(audio);
      fireEvent.playing(audio);
    });
    const pause = vi.fn(() => {
      paused = true;
      fireEvent.pause(audio);
    });
    const load = vi.fn();
    // Drive media readiness with the explicit events below, as in the player tests.
    Object.defineProperty(audio, "src", {
      configurable: true,
      get: () => audio.getAttribute("src") ?? "",
      set: (value: string) => {
        if (value === "") {
          audio.removeAttribute("src");
        } else {
          audio.setAttribute("src", value);
        }
      },
    });
    Object.defineProperties(audio, {
      play: { configurable: true, value: play },
      pause: { configurable: true, value: pause },
      load: { configurable: true, value: load },
    });
    expect(load).not.toHaveBeenCalled();
    fireEvent.click(within(dialog).getByRole("button", { name: "播放音频" }));
    expect(load).toHaveBeenCalledTimes(1);
    await waitFor(() => expect(play).toHaveBeenCalledTimes(1));
    fireEvent.loadedMetadata(audio);
    fireEvent.canPlay(audio);

    audio.currentTime = 31;
    fireEvent.timeUpdate(audio);
    const middleSegment = within(dialog).getByRole("button", {
      name: "00:30 嘉宾：中段",
    });
    expect(middleSegment).toHaveAttribute("aria-current", "true");
    expect(within(dialog).getByText("正在播放")).toBeVisible();

    const slider = within(dialog).getByRole("slider", { name: "音频进度" });
    slider.focus();
    fireEvent.keyDown(slider, { key: "End" });
    expect(slider).toHaveFocus();
    expect(audio.currentTime).toBe(90);
    expect(
      within(dialog).getByRole("button", {
        name: "01:00 主持人：尾段",
      }),
    ).toHaveAttribute("aria-current", "true");

    middleSegment.focus();
    fireEvent.click(middleSegment);
    expect(middleSegment).toHaveFocus();
    expect(audio.currentTime).toBe(30);

    // The Focus Detail content area is the transcript's scroll owner; manual
    // scrolling there is what pauses auto-follow.
    const detailScrollOwner = dialog.querySelector(
      "[data-detail-scroll]",
    ) as HTMLElement;
    detailScrollOwner.style.overflowY = "auto";
    const tailSegment = within(dialog).getByRole("button", {
      name: "01:00 主持人：尾段",
    });
    Object.defineProperty(detailScrollOwner, "getBoundingClientRect", {
      configurable: true,
      value: () => ({ top: 0, bottom: 100 }),
    });
    Object.defineProperty(tailSegment.closest("article")!, "getBoundingClientRect", {
      configurable: true,
      value: () => ({ top: 130, bottom: 170 }),
    });
    detailScrollOwner.scrollTop = 0;
    fireEvent.scroll(detailScrollOwner);
    audio.currentTime = 61;
    fireEvent.timeUpdate(audio);
    expect(detailScrollOwner.scrollTop).toBe(0);
    fireEvent.waiting(audio);
    fireEvent.playing(audio);
    expect(within(dialog).queryByText("自动跟随已暂停")).not.toBeInTheDocument();
    expect(detailScrollOwner.scrollTop).toBe(0);

    fireEvent.click(within(dialog).getByRole("button", { name: "暂停音频" }));
    fireEvent.click(within(dialog).getByRole("button", { name: "播放音频" }));
    expect(detailScrollOwner.scrollTop).toBeGreaterThan(0);
    expect(play).toHaveBeenCalledTimes(2);

    const mediaSource = audio.getAttribute("src");
    fireEvent.error(audio);
    expect(
      within(dialog).getByText("音频加载失败，逐字稿仍可阅读。"),
    ).toBeVisible();
    expect(within(dialog).getByText("中段")).toBeVisible();
    fireEvent.click(within(dialog).getByRole("button", { name: "重试" }));
    expect(load).toHaveBeenCalledTimes(2);
    expect(audio).toHaveAttribute("src", mediaSource);
  }, 12000);

  it("preserves each detail tab's scroll position when switching tabs", async () => {
    mockNativeMinutesProcessing();
    const dialog = await openNativeTranscript();
    const detailScroll = dialog.querySelector(
      "[data-detail-scroll]",
    ) as HTMLElement;
    const transcriptTab = within(dialog).getByRole("tab", { name: "转写" });
    const showNotesTab = within(dialog).getByRole("tab", {
      name: "Show Notes",
    });

    detailScroll.scrollTop = 512;
    fireEvent.click(showNotesTab);
    // A long transcript can be clamped when its panel is hidden. Simulate
    // that browser behavior before returning to the transcript.
    detailScroll.scrollTop = 0;
    fireEvent.click(transcriptTab);

    await waitFor(() => expect(detailScroll.scrollTop).toBe(512));
  });

  it("preserves transcript selection and the active transcript tab", async () => {
    mockNativeMinutesProcessing();
    const dialog = await openNativeTranscript();

    const transcriptSource = within(dialog).getByText("开场");
    const range = document.createRange();
    range.selectNodeContents(transcriptSource);
    const selectionSpy = vi.spyOn(window, "getSelection").mockReturnValue({
      isCollapsed: false,
      rangeCount: 1,
      getRangeAt: () => range,
      toString: () => "开场",
    } as unknown as Selection);
    fireEvent(document, new Event("selectionchange"));
    fireEvent.click(within(dialog).getByRole("button", { name: "单集助手" }));
    expect(await within(dialog).findByText("已选 逐字稿")).toBeVisible();
    fireEvent.click(within(dialog).getByRole("button", { name: "关闭助手" }));
    await waitFor(() =>
      expect(
        within(dialog).getByRole("button", { name: "单集助手" }),
      ).toHaveFocus(),
    );

    fireEvent.click(within(dialog).getByRole("tab", { name: "Show Notes" }));
    fireEvent.click(await within(dialog).findByRole("tab", { name: "转写" }));
    expect(within(dialog).getByRole("tab", { name: "逐字稿" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    expect(
      within(dialog).getByRole("button", {
        name: "00:00 主持人：开场",
      }),
    ).toBeVisible();
    expect(
      within(dialog).queryByText("来自同一条飞书妙记"),
    ).not.toBeInTheDocument();
    selectionSpy.mockRestore();
  }, 12000);

  async function openRichFeishuMinutes() {
    const completedRun: ProcessingRun = {
      id: 247,
      episode_id: inboxItem.episode_id,
      pipeline_version: "focus-processing-v2",
      trigger_source: "manual",
      status: "completed",
      current_step: "",
      attempt_count: 1,
      max_attempts: 3,
      error_retryable: false,
      created_at: "2026-09-03T08:00:00Z",
      updated_at: "2026-09-03T08:05:00Z",
    };
    const nativeArtifact: EpisodeArtifactSet = {
      id: 248,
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
      created_at: "2026-09-03T08:05:00Z",
    };
    const chapters = Array.from({ length: 8 }, (_, index) => ({
      order: index + 1,
      start_ms: index * 30_000,
      title: `章节 ${index + 1}`,
      summary: `摘要 ${index + 1}`,
    }));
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
                content: "# 妙记原生纪要\n\n本集核心结论",
                sha256: nativeArtifact.minutes_summary_sha256,
                media_available: false,
                chapters,
                keywords: ["AI", "产品"],
                decisions: ["采用方案 A"],
                quotes: [
                  {
                    quote: "真正重要的是长期主义",
                    explanation: "这句话强调节奏。",
                  },
                ],
                links: [
                  { title: "外部指南", url: "https://example.com/guide" },
                  {
                    title: "DOCX 格式指南",
                    url: "https://example.com/guides/docx-format",
                  },
                  {
                    title: "百分号链接",
                    url: "https://example.com/report?completion=50%25",
                  },
                  {
                    title: "minute_token=obcn_secret_title",
                    url: "https://example.com/safe-reference",
                  },
                  {
                    title: "飞书内部",
                    url: "https://example.feishu.cn/minutes/obcn_secret",
                  },
                  { title: "本机地址", url: "https://127.0.0.1/admin" },
                  {
                    title: "嵌套本机地址",
                    url: "https://example.com/redirect?next=https%3A%2F%2Flocalhost%2Fadmin",
                  },
                  {
                    title: "嵌套飞书地址",
                    url: "https://example.com/redirect?next=https%3A%2F%2Fexample.feishu.com%2Fpublic",
                  },
                ],
                whiteboard: {
                  media_id: "whiteboard",
                  media_type: "image/png",
                  width: 320,
                  height: 180,
                  sha256: "5".repeat(64),
                  alt: "飞书智能纪要画板",
                },
              }
            : {
                kind,
                content: "# 妙记结构化逐字稿",
                sha256: nativeArtifact.transcript_sha256,
                timeline_sha256: nativeArtifact.transcript_timeline_sha256,
                chapters,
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
                    start_ms: 90_000,
                    text: "尾段",
                  },
                ],
                media_available: true,
              },
        ),
    );

    render(<InboxPageClient />);
    fireEvent.click(
      await screen.findByRole("button", { name: "打开 可处理单集 明细" }),
    );
    const dialog = await screen.findByRole("main", { name: "可处理单集" });
    fireEvent.click(await within(dialog).findByRole("tab", { name: "转写" }));

    expect(await within(dialog).findByText("飞书智能纪要")).toBeVisible();
    // The metadata label appears as soon as the artifact is known; wait for
    // the default-tab effect before asserting its selected state.
    const summaryTab = within(dialog).getByRole("tab", { name: "总结" });
    await waitFor(
      () => expect(summaryTab).toHaveAttribute("aria-selected", "true"),
      { timeout: 5000 },
    );
    return { dialog, summaryTab, nativeArtifact };
  }

  it("renders rich Feishu summary and restores focus after previewing the board", async () => {
    const { dialog, summaryTab, nativeArtifact } = await openRichFeishuMinutes();
    const detailScroll = dialog.querySelector<HTMLElement>("[data-detail-scroll]")!;
    detailScroll.scrollTop = 164;
    expect(summaryTab).toHaveAttribute("aria-selected", "true");
    expect(within(dialog).getByRole("heading", { name: "总结" })).toBeVisible();
    expect(
      within(dialog).getByRole("img", { name: "飞书智能纪要画板" }),
    ).toBeVisible();
    expect(within(dialog).queryByText("本集核心结论")).not.toBeInTheDocument();
    expect(
      within(dialog).queryByText("飞书妙记 AI 生成，可能有误"),
    ).not.toBeInTheDocument();
    expect(
      within(dialog).queryByRole("heading", { name: "纪要" }),
    ).not.toBeInTheDocument();
    expect(
      within(dialog).queryByRole("heading", { name: "妙记原生纪要" }),
    ).not.toBeInTheDocument();
    expect(within(dialog).queryByText("单集纪要")).not.toBeInTheDocument();
    expect(
      within(dialog).queryByRole("heading", { name: "智能章节" }),
    ).not.toBeInTheDocument();
    expect(within(dialog).queryByText("章节 1")).not.toBeInTheDocument();
    const preview = within(dialog).getByRole("img", {
      name: "飞书智能纪要画板",
    });
    expect(preview.getAttribute("src")).toContain("/_next/image.webp?");
    expect(preview.getAttribute("src")).toContain(
      encodeURIComponent(
        `/api/v1/artifact-sets/${nativeArtifact.id}/media/whiteboard`,
      ),
    );
    fireEvent.click(
      within(dialog).getByRole("button", { name: /放大查看画板/ }),
    );
    const lightbox = await screen.findByRole("dialog", {
      name: "画板预览",
    });
    expect(
      within(lightbox).getByRole("img", { name: "飞书智能纪要画板" }),
    ).toHaveAttribute(
      "src",
      `/api/v1/artifact-sets/${nativeArtifact.id}/media/whiteboard`,
    );
    expect(
      within(lightbox).getByRole("button", { name: "关闭" }),
    ).toHaveFocus();
    expect(detailScroll.scrollTop).toBe(164);
    fireEvent.keyDown(lightbox, { key: "Tab" });
    expect(
      within(lightbox).getByRole("button", { name: "放大" }),
    ).toHaveFocus();
    fireEvent.keyDown(lightbox, { key: "Escape" });
    await waitFor(() =>
      expect(
        screen.queryByRole("dialog", { name: "画板预览" }),
      ).not.toBeInTheDocument(),
    );
    expect(
      within(dialog).getByRole("heading", { name: "可处理单集" }),
    ).toBeVisible();
    fireEvent.click(
      within(dialog).getByRole("button", { name: /放大查看画板/ }),
    );
    const lightboxAgain = await screen.findByRole("dialog", {
      name: "画板预览",
    });
    expect(document.documentElement.style.overflow).toBe("hidden");
    expect(
      within(lightboxAgain).getByRole("status", {
        name: "当前缩放 100%",
      }),
    ).toBeVisible();
    fireEvent.click(
      within(lightboxAgain).getByRole("button", { name: "放大" }),
    );
    expect(
      within(lightboxAgain).getByRole("status", {
        name: "当前缩放 125%",
      }),
    ).toBeVisible();
    const lightboxViewport = lightboxAgain.querySelector("[data-zoomed]")!;
    const lightboxImage = within(lightboxAgain).getByRole("img", {
      name: "飞书智能纪要画板",
    });
    Object.defineProperties(lightboxViewport, {
      clientWidth: { configurable: true, value: 800 },
      clientHeight: { configurable: true, value: 600 },
    });
    Object.defineProperties(lightboxImage, {
      offsetWidth: { configurable: true, value: 800 },
      offsetHeight: { configurable: true, value: 600 },
    });
    fireEvent.pointerDown(lightboxViewport, {
      pointerId: 1,
      pointerType: "touch",
      clientX: 100,
      clientY: 100,
    });
    fireEvent.pointerMove(lightboxViewport, {
      pointerId: 1,
      pointerType: "touch",
      clientX: 1400,
      clientY: 1000,
    });
    fireEvent.pointerUp(lightboxViewport, {
      pointerId: 1,
      pointerType: "touch",
    });
    expect(
      lightboxAgain.querySelector<HTMLElement>('[style*="translate3d"]')?.style
        .transform,
    ).toBe("translate3d(100px, 75px, 0)");
    fireEvent.click(
      within(lightboxAgain).getByRole("button", { name: "适配全屏" }),
    );
    expect(
      within(lightboxAgain).getByRole("status", {
        name: "当前缩放 100%",
      }),
    ).toBeVisible();
    expect(
      lightboxAgain.querySelector<HTMLElement>('[style*="translate3d"]')?.style
        .transform,
    ).toBe("translate3d(0px, 0px, 0)");
    fireEvent.click(
      within(lightboxAgain).getByRole("button", { name: "关闭" }),
    );
    await waitFor(() =>
      expect(
        screen.queryByRole("dialog", { name: "画板预览" }),
      ).not.toBeInTheDocument(),
    );
    expect(document.documentElement.style.overflow).toBe("");
    expect(detailScroll.scrollTop).toBe(164);
    expect(
      within(dialog).getByRole("button", { name: /放大查看画板/ }),
    ).toHaveFocus();
    const minutesTab = within(dialog).getByRole("tab", { name: "纪要" });
    fireEvent.click(minutesTab);
    expect(minutesTab).toHaveAttribute("aria-selected", "true");
  }, 12000);

  it("renders rich Feishu minutes and jumps chapters in the transcript", async () => {
    const { dialog, summaryTab } = await openRichFeishuMinutes();
    const minutesTab = within(dialog).getByRole("tab", { name: "纪要" });
    fireEvent.click(minutesTab);
    expect(minutesTab).toHaveAttribute("aria-selected", "true");
    expect(
      within(dialog).getByText("飞书妙记 AI 生成，可能有误"),
    ).toBeVisible();
    expect(within(dialog).getByText("本集核心结论")).toBeVisible();
    expect(within(dialog).getByText("采用方案 A")).toBeVisible();
    expect(within(dialog).getByText("真正重要的是长期主义")).toBeVisible();
    expect(within(dialog).getByText("这句话强调节奏。")).toBeVisible();
    const keywordList = within(dialog).getByRole("list", { name: "关键词" });
    expect(within(keywordList).getByText("AI")).toBeVisible();
    expect(within(keywordList).getByText("产品")).toBeVisible();
    expect(
      within(dialog).getByRole("link", { name: "外部指南" }),
    ).toHaveAttribute("href", "https://example.com/guide");
    expect(
      within(dialog).getByRole("link", { name: "DOCX 格式指南" }),
    ).toHaveAttribute("href", "https://example.com/guides/docx-format");
    expect(
      within(dialog).getByRole("link", { name: "百分号链接" }),
    ).toHaveAttribute("href", "https://example.com/report?completion=50%25");
    expect(
      within(dialog).getByRole("link", {
        name: "https://example.com/safe-reference",
      }),
    ).toHaveAttribute("href", "https://example.com/safe-reference");
    expect(within(dialog).queryByText("飞书内部")).not.toBeInTheDocument();
    expect(within(dialog).queryByText("本机地址")).not.toBeInTheDocument();
    expect(within(dialog).queryByText("嵌套本机地址")).not.toBeInTheDocument();
    expect(within(dialog).queryByText("嵌套飞书地址")).not.toBeInTheDocument();
    expect(within(dialog).queryByText("obcn_secret")).not.toBeInTheDocument();
    expect(within(dialog).queryByText("minute_token")).not.toBeInTheDocument();
    expect(
      within(dialog).queryByRole("heading", { name: "关键词" }),
    ).not.toBeInTheDocument();

    fireEvent.click(within(dialog).getByRole("tab", { name: "逐字稿" }));
    const chapterNav = await within(dialog).findByText("章节 8", {
      selector: "summary",
    });
    expect(chapterNav).toBeVisible();
    const chapterDetails = chapterNav.closest("details");
    expect(chapterDetails).not.toBeNull();
    expect(chapterDetails).not.toHaveAttribute("open");
    fireEvent.click(chapterNav);
    expect(chapterDetails).toHaveAttribute("open");
    const chapterList = within(chapterDetails!).getByRole("list");
    expect(within(chapterList).getByText("章节 1")).toBeVisible();
    expect(within(chapterList).getByText("章节 8")).toBeVisible();
    const audio = dialog.querySelector("audio")!;
    const play = vi.fn().mockResolvedValue(undefined);
    const load = vi.fn();
    // Happy DOM dispatches canplay when src is assigned. The test drives
    // metadata and readiness explicitly, in browser order.
    Object.defineProperty(audio, "src", {
      configurable: true,
      get: () => audio.getAttribute("src") ?? "",
      set: (value: string) => {
        if (value === "") {
          audio.removeAttribute("src");
        } else {
          audio.setAttribute("src", value);
        }
      },
    });
    Object.defineProperties(audio, {
      load: { configurable: true, value: load },
      duration: { configurable: true, value: 180 },
      currentTime: { configurable: true, writable: true, value: 0 },
      paused: { configurable: true, value: true },
      play: { configurable: true, value: play },
    });
    fireEvent.click(
      within(dialog).getByRole("button", { name: /00:30\s+章节 2/ }),
    );
    // The chapter click arms the lazy audio source; metadata arrival applies
    // the chapter position before playback starts.
    expect(load).toHaveBeenCalledTimes(1);
    fireEvent.loadedMetadata(audio);
    fireEvent.canPlay(audio);
    expect(audio.currentTime).toBe(30);
    expect(play).toHaveBeenCalled();
    expect(
      within(dialog).getByRole("button", { name: "00:30 嘉宾：中段" }),
    ).toHaveAttribute("aria-current", "true");

    fireEvent.click(summaryTab);
    expect(summaryTab).toHaveAttribute("aria-selected", "true");
    expect(
      within(dialog).getByRole("img", { name: "飞书智能纪要画板" }),
    ).toBeVisible();
  }, 12000);

  it("keeps previous rich minutes during a slow replacement and locates text without audio", async () => {
    const waitingRun: ProcessingRun = {
      id: 249,
      episode_id: inboxItem.episode_id,
      pipeline_version: "focus-processing-v2",
      trigger_source: "manual",
      status: "waiting_external",
      current_step: "minutes_enrichment",
      attempt_count: 1,
      max_attempts: 3,
      error_retryable: false,
      created_at: "2026-09-03T08:00:00Z",
      updated_at: "2026-09-03T08:01:00Z",
    };
    const completedRun: ProcessingRun = {
      ...waitingRun,
      status: "completed",
      current_step: "",
      updated_at: "2026-09-03T08:05:00Z",
    };
    const previousArtifact: EpisodeArtifactSet = {
      id: 250,
      run_id: 248,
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
        matching_audio: false,
        legacy_episode_notes: false,
      },
      is_current: true,
      created_at: "2026-09-03T07:00:00Z",
    };
    const replacementArtifact: EpisodeArtifactSet = {
      ...previousArtifact,
      id: 251,
      run_id: completedRun.id,
      created_at: "2026-09-03T08:05:00Z",
    };
    let rejectReplacement: (reason?: unknown) => void = () => undefined;
    apiMocks.listEpisodeRuns.mockResolvedValue([waitingRun]);
    apiMocks.getProcessingRun
      .mockResolvedValueOnce({
        run: waitingRun,
        current_artifact: previousArtifact,
        deliveries: [],
      })
      .mockResolvedValue({
        run: completedRun,
        current_artifact: replacementArtifact,
        deliveries: [],
      });
    apiMocks.getArtifactContent.mockImplementation(
      (artifactSetId: number, kind: string) => {
        if (kind === "transcript") {
          return Promise.resolve({
            kind,
            content: "# 逐字稿",
            sha256: previousArtifact.transcript_sha256,
            timeline_sha256: previousArtifact.transcript_timeline_sha256,
            chapters: [
              {
                order: 1,
                start_ms: 45_000,
                title: "中段章节",
                summary: "可定位",
              },
            ],
            segments: [
              { order: 1, speaker: "主持人", start_ms: 0, text: "开场" },
              { order: 2, speaker: "嘉宾", start_ms: 45_000, text: "中段" },
            ],
            media_available: false,
          });
        }
        if (artifactSetId === previousArtifact.id) {
          return Promise.resolve({
            kind,
            content: "# 上一成功纪要",
            sha256: previousArtifact.minutes_summary_sha256,
            media_available: false,
            chapters: [
              {
                order: 1,
                start_ms: 45_000,
                title: "中段章节",
                summary: "可定位",
              },
            ],
            decisions: ["继续观察"],
          });
        }
        return new Promise<ArtifactContent>((_, reject) => {
          rejectReplacement = reject;
        });
      },
    );

    render(<InboxPageClient />);
    fireEvent.click(
      await screen.findByRole("button", { name: "打开 可处理单集 明细" }),
    );
    const dialog = await screen.findByRole("main", { name: "可处理单集" });
    fireEvent.click(
      await within(dialog).findByRole("tab", { name: "转写，等待智能纪要" }),
    );
    expect(await within(dialog).findByText("上一成功纪要")).toBeVisible();
    expect(
      within(dialog).getByText(
        "等待飞书智能纪要",
      ),
    ).toBeVisible();
    expect(within(dialog).getByText("继续观察")).toBeVisible();
    expect(
      within(dialog).queryByRole("heading", { name: "金句时刻" }),
    ).not.toBeInTheDocument();
    expect(
      within(dialog).queryByRole("heading", { name: "关键词" }),
    ).not.toBeInTheDocument();
    expect(
      within(dialog).queryByRole("heading", { name: "智能章节" }),
    ).not.toBeInTheDocument();

    expect(
      await within(dialog).findByText(
        "正在读取纪要…",
        {},
        { timeout: 8000 },
      ),
    ).toBeVisible();
    expect(within(dialog).getByText("上一成功纪要")).toBeVisible();
    fireEvent.click(within(dialog).getByRole("tab", { name: "Show Notes" }));
    expect(within(dialog).getByText("正文")).toBeVisible();
    fireEvent.click(within(dialog).getByRole("tab", { name: "转写" }));
    expect(within(dialog).getByText("上一成功纪要")).toBeVisible();
    await act(async () => {
      rejectReplacement(new Error("纪要读取失败"));
    });
    expect(
      await within(dialog).findByRole("button", { name: "重试读取纪要" }),
    ).toBeVisible();
    expect(within(dialog).queryByText("正文")).toBeInTheDocument();
    fireEvent.click(within(dialog).getByRole("tab", { name: "逐字稿" }));
    fireEvent.click(await within(dialog).findByText("章节 1"));
    fireEvent.click(
      within(dialog).getByRole("button", { name: /00:45\s+中段章节/ }),
    );
    expect(
      await within(dialog).findByRole("tab", { name: "逐字稿" }),
    ).toHaveAttribute("aria-selected", "true");
    expect(
      within(dialog).getByText("音频不可用，逐字稿仍可阅读。"),
    ).toBeVisible();
    await waitFor(() =>
      expect(
        within(dialog).getByText("中段").closest("[aria-current='true']"),
      ).toBeTruthy(),
    );
  }, 12000);

  it("hides empty optional minutes sections and keeps first-run progress without a draft", async () => {
    const completedRun: ProcessingRun = {
      id: 260,
      episode_id: inboxItem.episode_id,
      pipeline_version: "focus-processing-v2",
      trigger_source: "manual",
      status: "completed",
      current_step: "",
      attempt_count: 1,
      max_attempts: 3,
      error_retryable: false,
      created_at: "2026-09-03T08:00:00Z",
      updated_at: "2026-09-03T08:05:00Z",
    };
    const artifact: EpisodeArtifactSet = {
      id: 261,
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
        matching_audio: false,
        legacy_episode_notes: false,
      },
      is_current: true,
      created_at: "2026-09-03T08:05:00Z",
    };
    apiMocks.listEpisodeRuns.mockResolvedValue([completedRun]);
    apiMocks.getProcessingRun.mockResolvedValue({
      run: completedRun,
      current_artifact: artifact,
      deliveries: [],
    });
    apiMocks.getArtifactContent.mockImplementation(
      (_id: number, kind: string) =>
        Promise.resolve(
          kind === "minutes_summary"
            ? {
                kind,
                content: "# 纪要\n\n只有总结",
                sha256: artifact.minutes_summary_sha256,
                media_available: false,
              }
            : {
                kind,
                content: "# 逐字稿",
                sha256: artifact.transcript_sha256,
                timeline_sha256: artifact.transcript_timeline_sha256,
                segments: [
                  { order: 1, speaker: "主持人", start_ms: 0, text: "开场" },
                ],
                media_available: false,
              },
        ),
    );
    render(<InboxPageClient />);
    fireEvent.click(
      await screen.findByRole("button", { name: "打开 可处理单集 明细" }),
    );
    const dialog = await screen.findByRole("main", { name: "可处理单集" });
    fireEvent.click(await within(dialog).findByRole("tab", { name: "转写" }));
    expect(
      within(dialog).queryByRole("tab", { name: "总结" }),
    ).not.toBeInTheDocument();
    expect(within(dialog).getByRole("tab", { name: "纪要" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    expect(
      await within(dialog).findByRole("heading", { name: "单集纪要" }),
    ).toBeVisible();
    expect(within(dialog).getByText("只有总结")).toBeVisible();
    expect(
      within(dialog).queryByRole("heading", { name: "关键决策" }),
    ).not.toBeInTheDocument();
    expect(
      within(dialog).queryByRole("heading", { name: "金句时刻" }),
    ).not.toBeInTheDocument();
    expect(
      within(dialog).queryByRole("heading", { name: "相关链接" }),
    ).not.toBeInTheDocument();
    expect(within(dialog).queryByLabelText("关键词")).not.toBeInTheDocument();
  });

  it("shows first-run progress without a draft and failed resync with the previous version", async () => {
    const waitingRun: ProcessingRun = {
      id: 270,
      episode_id: inboxItem.episode_id,
      pipeline_version: "focus-processing-v2",
      trigger_source: "manual",
      status: "waiting_external",
      current_step: "minutes_enrichment",
      attempt_count: 1,
      max_attempts: 3,
      error_retryable: false,
      created_at: "2026-09-03T08:00:00Z",
      updated_at: "2026-09-03T08:01:00Z",
    };
    apiMocks.listEpisodeRuns.mockResolvedValue([waitingRun]);
    apiMocks.getProcessingRun.mockResolvedValue({
      run: waitingRun,
      deliveries: [],
    });
    render(<InboxPageClient />);
    fireEvent.click(
      await screen.findByRole("button", { name: "打开 可处理单集 明细" }),
    );
    const dialog = await screen.findByRole("main", { name: "可处理单集" });
    fireEvent.click(
      await within(dialog).findByRole("tab", { name: "转写，等待智能纪要" }),
    );
    expect(
      (await within(dialog).findAllByText("等待飞书智能纪要")).length,
    ).toBeGreaterThan(0);
    expect(within(dialog).getByRole("button", { name: "运行日志" })).toHaveAttribute("aria-expanded", "false");
    expect(within(dialog).queryByText("完整纪要")).not.toBeInTheDocument();
  });

  it("keeps the previous minutes readable after enrichment failure and offers resync", async () => {
    const focusItem: ConsumptionItem = { ...inboxItem, queue_state: "focus" };
    mockSingleFocusItem(focusItem);
    const failedRun: ProcessingRun = {
      id: 280,
      episode_id: inboxItem.episode_id,
      pipeline_version: "focus-processing-v2",
      trigger_source: "manual",
      status: "failed",
      current_step: "",
      attempt_count: 1,
      max_attempts: 3,
      error_code: "minutes_enrichment_timeout",
      error_message:
        "Feishu intelligent minutes did not become complete before the wait ended",
      error_retryable: false,
      created_at: "2026-09-03T08:00:00Z",
      updated_at: "2026-09-03T08:40:00Z",
    };
    const previousArtifact: EpisodeArtifactSet = {
      id: 281,
      run_id: 279,
      episode_id: inboxItem.episode_id,
      pipeline_version: failedRun.pipeline_version,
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
        matching_audio: false,
        legacy_episode_notes: false,
      },
      is_current: true,
      created_at: "2026-09-03T07:00:00Z",
    };
    apiMocks.listEpisodeRuns.mockResolvedValue([failedRun]);
    apiMocks.getProcessingRun.mockResolvedValue({
      run: failedRun,
      current_artifact: previousArtifact,
      deliveries: [],
      action_suggestion: "可重新同步同一条妙记，不会重复上传音频或新建妙记。",
    });
    const retryResult = {
      run: { ...failedRun, id: 282, status: "queued" },
      reused_active: false,
      reused_successful: false,
      preparing_audio: false,
    };
    let resolveRetry: (result: typeof retryResult) => void = () => undefined;
    apiMocks.retryProcessing.mockReturnValue(
      new Promise((resolve) => {
        resolveRetry = resolve;
      }),
    );
    apiMocks.getArtifactContent.mockResolvedValue({
      kind: "minutes_summary",
      content: "# 纪要\n\n上一成功纪要",
      sha256: previousArtifact.minutes_summary_sha256,
      media_available: false,
    });
    render(<InboxPageClient />);
    fireEvent.click(
      await screen.findByRole("button", { name: "打开 可处理单集 明细" }),
    );
    const dialog = await screen.findByRole("main", { name: "可处理单集" });
    fireEvent.click(
      await within(dialog).findByRole("tab", {
        name: "转写，智能纪要同步失败",
      }),
    );
    expect(await within(dialog).findByText("上一成功纪要")).toBeVisible();
    expect(
      within(dialog).getAllByText("智能纪要同步失败").length,
    ).toBeGreaterThan(0);
    fireEvent.click(
      within(dialog).getAllByRole("button", { name: "重新同步" })[0],
    );
    expect(within(dialog).getByText("正在重新同步智能纪要")).toBeVisible();
    expect(
      within(dialog).getByText(
        "正在续取同一条妙记，不会重新上传音频或创建妙记。",
      ),
    ).toBeVisible();
    await waitFor(() =>
      expect(apiMocks.retryProcessing).toHaveBeenCalledWith(failedRun.id),
    );
    await act(async () => {
      resolveRetry(retryResult);
    });
  });

  it("queues missing audio from the transcript and confirms success after re-entry", async () => {
    const completedRun: ProcessingRun = {
      id: 101,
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
      id: 102,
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
        matching_audio: false,
        legacy_episode_notes: false,
      },
      is_current: true,
      created_at: "2026-08-29T08:05:00Z",
    };
    const initialRecovery: AudioRecoverySummary = {
      recoverable: true,
      can_retry: false,
    };
    const queuedResponse: AudioRecoverySummary = {
      recoverable: true,
      status: "queued",
      can_retry: false,
    };
    let mediaAvailable = false;
    let backendRecovery = initialRecovery;
    apiMocks.listEpisodeRuns.mockResolvedValue([completedRun]);
    apiMocks.getProcessingRun.mockResolvedValue({
      run: completedRun,
      current_artifact: nativeArtifact,
      deliveries: [],
    } satisfies ProcessingRunDetail);
    apiMocks.getArtifactContent.mockImplementation(
      (_artifactSetId: number, kind: string): Promise<ArtifactContent> =>
        Promise.resolve(
          kind === "minutes_summary"
            ? {
                kind: "minutes_summary",
                content: "# 妙记原生纪要",
                sha256: nativeArtifact.minutes_summary_sha256!,
                media_available: false,
              }
            : {
                kind: "transcript",
                content: "# 可持续阅读的逐字稿",
                sha256: nativeArtifact.transcript_sha256,
                timeline_sha256: nativeArtifact.transcript_timeline_sha256,
                segments: [
                  {
                    order: 1,
                    speaker: "主持人",
                    start_ms: 0,
                    text: "恢复期间正文仍在这里。",
                  },
                ],
                media_available: mediaAvailable,
                audio_recovery: backendRecovery,
              },
        ),
    );
    apiMocks.recoverAudio.mockImplementation(async () => {
      // The write acknowledges a queued task. The following transcript read
      // observes the fake worker's durable completion.
      backendRecovery = {
        recoverable: true,
        status: "completed",
        can_retry: false,
      };
      mediaAvailable = true;
      return {
        artifact_set_id: nativeArtifact.id,
        audio_recovery: queuedResponse,
        queued: true,
        reused: false,
        already_available: false,
      };
    });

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
    fireEvent.click(await within(dialog).findByRole("tab", { name: "逐字稿" }));

    expect(
      await within(dialog).findByRole("button", { name: "恢复音频" }),
    ).toBeEnabled();
    expect(within(dialog).getByText("恢复期间正文仍在这里。")).toBeVisible();
    fireEvent.click(within(dialog).getByRole("button", { name: "恢复音频" }));

    await waitFor(() =>
      expect(apiMocks.recoverAudio).toHaveBeenCalledWith(nativeArtifact.id),
    );
    // The verified read flips media availability; the armed player replaces
    // the old availability caption.
    await waitFor(() =>
      expect(dialog.querySelector("audio")).not.toBeNull(),
    );
    expect(
      within(dialog).queryByRole("button", { name: "恢复音频" }),
    ).not.toBeInTheDocument();
    expect(within(dialog).getByText("恢复期间正文仍在这里。")).toBeVisible();

    fireEvent.click(
      within(dialog).getByRole("button", { name: "返回列表" }),
    );
    await waitFor(() =>
      expect(screen.queryByRole("main", { name: "可处理单集" })).toBeNull(),
    );
    fireEvent.click(
      await screen.findByRole("button", {
        name: "打开 可处理单集 明细",
      }),
    );
    const reopened = await screen.findByRole("main", {
      name: "可处理单集",
    });
    fireEvent.click(await within(reopened).findByRole("tab", { name: "转写" }));
    fireEvent.click(
      await within(reopened).findByRole("tab", { name: "逐字稿" }),
    );
    await waitFor(() =>
      expect(reopened.querySelector("audio")).not.toBeNull(),
    );
    expect(
      within(reopened).queryByRole("button", { name: "恢复音频" }),
    ).not.toBeInTheDocument();
  });

  it("lets a Focus user re-transcribe a completed legacy artifact", async () => {
    const focusItem: ConsumptionItem = {
      ...inboxItem,
      queue_state: "focus",
    };
    const legacyRun: ProcessingRun = {
      id: 89,
      episode_id: focusItem.episode_id,
      pipeline_version: "focus-processing-v1",
      trigger_source: "manual",
      status: "completed",
      current_step: "",
      attempt_count: 1,
      max_attempts: 3,
      error_retryable: false,
      created_at: "2026-08-28T08:00:00Z",
      updated_at: "2026-08-28T08:05:00Z",
    };
    const legacyArtifact: EpisodeArtifactSet = {
      id: 90,
      run_id: legacyRun.id,
      episode_id: focusItem.episode_id,
      pipeline_version: legacyRun.pipeline_version,
      manifest_path: "manifest.json",
      manifest_sha256: "5".repeat(64),
      transcript_sha256: "6".repeat(64),
      notes_sha256: "7".repeat(64),
      capabilities: {
        minutes_summary: false,
        transcript: true,
        structured_timeline: false,
        matching_audio: false,
        legacy_episode_notes: true,
      },
      is_current: true,
      created_at: "2026-08-28T08:05:00Z",
    };
    const pendingRun: ProcessingRun = {
      ...legacyRun,
      id: 91,
      pipeline_version: "focus-processing-v2",
      status: "queued",
      current_step: "transcription",
      created_at: "2026-08-29T10:00:00Z",
      updated_at: "2026-08-29T10:00:00Z",
    };
    apiMocks.listQueue.mockImplementation(
      async (queue: ConsumptionQueue): Promise<ConsumptionQueuePayload> => ({
        queue_state: queue,
        revision: 1,
        items: queue === "focus" ? [focusItem] : [],
        has_more: false,
      }),
    );
    apiMocks.getItem.mockResolvedValue(focusItem);
    apiMocks.listEpisodeRuns.mockResolvedValue([legacyRun]);
    apiMocks.getProcessingRun
      .mockResolvedValueOnce({
        run: legacyRun,
        current_artifact: legacyArtifact,
        deliveries: [],
      } satisfies ProcessingRunDetail)
      .mockResolvedValue({
        run: pendingRun,
        current_artifact: legacyArtifact,
        deliveries: [],
      } satisfies ProcessingRunDetail);
    apiMocks.startProcessing.mockResolvedValue({
      run: pendingRun,
      reused_active: false,
      reused_successful: false,
      preparing_audio: false,
    });
    apiMocks.getArtifactContent.mockImplementation(
      (_artifactSetId: number, kind: string) =>
        Promise.resolve({
          kind,
          content: kind === "episode_notes" ? "# 旧版纪要" : "# 旧版逐字稿",
          sha256:
            kind === "episode_notes"
              ? legacyArtifact.notes_sha256
              : legacyArtifact.transcript_sha256,
          media_available: false,
        }),
    );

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

    fireEvent.click(await within(dialog).findByRole("button", { name: "运行日志" }));
    expect(
      await within(dialog).findByRole("button", { name: "重新转写" }),
    ).toBeEnabled();
    fireEvent.click(within(dialog).getByRole("button", { name: "重新转写" }));

    await waitFor(() =>
      expect(apiMocks.startProcessing).toHaveBeenCalledWith(
        focusItem.episode_id,
      ),
    );
    await waitFor(() =>
      expect(apiMocks.getProcessingRun).toHaveBeenCalledWith(pendingRun.id),
    );
    expect(
      within(dialog).queryByRole("button", { name: "重新转写" }),
    ).not.toBeInTheDocument();
  });

  it("starts v2 from the top-level action when a terminal legacy run has no artifact", async () => {
    const focusItem: ConsumptionItem = {
      ...inboxItem,
      queue_state: "focus",
    };
    const legacyRun: ProcessingRun = {
      id: 93,
      episode_id: focusItem.episode_id,
      pipeline_version: "focus-processing-v1",
      trigger_source: "manual",
      status: "failed",
      current_step: "episode_notes",
      attempt_count: 1,
      max_attempts: 3,
      error_code: "RUNTIME_UNAVAILABLE",
      error_message: "旧版加工失败",
      error_retryable: true,
      created_at: "2026-08-29T08:00:00Z",
      updated_at: "2026-08-29T08:05:00Z",
    };
    const pendingRun: ProcessingRun = {
      ...legacyRun,
      id: 95,
      pipeline_version: "focus-processing-v2",
      status: "queued",
      current_step: "transcription",
      error_code: undefined,
      error_message: undefined,
      error_retryable: false,
      created_at: "2026-08-29T10:00:00Z",
      updated_at: "2026-08-29T10:00:00Z",
    };
    const startResult = {
      run: pendingRun,
      reused_active: false,
      reused_successful: false,
      preparing_audio: false,
    };
    let resolveStart: (result: typeof startResult) => void = () => undefined;
    apiMocks.listQueue.mockImplementation(
      async (queue: ConsumptionQueue): Promise<ConsumptionQueuePayload> => ({
        queue_state: queue,
        revision: 1,
        items: queue === "focus" ? [focusItem] : [],
        has_more: false,
      }),
    );
    apiMocks.getItem.mockResolvedValue(focusItem);
    apiMocks.listEpisodeRuns.mockResolvedValue([legacyRun]);
    apiMocks.getProcessingRun
      .mockResolvedValueOnce({
        run: legacyRun,
        deliveries: [],
      } satisfies ProcessingRunDetail)
      .mockResolvedValue({
        run: pendingRun,
        deliveries: [],
      } satisfies ProcessingRunDetail);
    apiMocks.startProcessing.mockReturnValue(
      new Promise<typeof startResult>((resolve) => {
        resolveStart = resolve;
      }),
    );
    render(<InboxPageClient />);
    fireEvent.click(
      await screen.findByRole("button", {
        name: "打开 可处理单集 明细",
      }),
    );
    const dialog = await screen.findByRole("main", {
      name: "可处理单集",
    });
    fireEvent.click(
      await within(dialog).findByRole("tab", { name: "转写，转写失败" }),
    );

    const actions = await within(dialog).findAllByRole("button", {
      name: "重新转写",
    });
    expect(actions).toHaveLength(1);
    expect(
      within(dialog).queryByRole("button", { name: "重试" }),
    ).not.toBeInTheDocument();
    fireEvent.click(actions[0]);

    await waitFor(() =>
      expect(apiMocks.startProcessing).toHaveBeenCalledWith(
        focusItem.episode_id,
      ),
    );
    expect(actions[0]).toBeDisabled();
    expect(within(dialog).getByText("正在重试转写")).toBeVisible();
    expect(apiMocks.retryProcessing).not.toHaveBeenCalled();
    await act(async () => {
      resolveStart(startResult);
    });
    await waitFor(() =>
      expect(apiMocks.getProcessingRun).toHaveBeenCalledWith(pendingRun.id),
    );
  });

  it("blocks legacy restart while an external result remains unknown", async () => {
    const focusItem: ConsumptionItem = {
      ...inboxItem,
      queue_state: "focus",
    };
    const unknownRun: ProcessingRun = {
      id: 96,
      episode_id: focusItem.episode_id,
      pipeline_version: "focus-processing-v1",
      trigger_source: "manual",
      status: "cancelled",
      current_step: "",
      attempt_count: 1,
      max_attempts: 3,
      error_code: "cancelled_external_result_unknown",
      error_message:
        "已取消本机加工；飞书端任务可能继续，已创建的远端资源会保留。",
      error_retryable: false,
      created_at: "2026-08-29T08:00:00Z",
      updated_at: "2026-08-29T08:05:00Z",
    };
    const legacyArtifact: EpisodeArtifactSet = {
      id: 97,
      run_id: 95,
      episode_id: focusItem.episode_id,
      pipeline_version: unknownRun.pipeline_version,
      manifest_path: "manifest.json",
      manifest_sha256: "c".repeat(64),
      transcript_sha256: "d".repeat(64),
      notes_sha256: "e".repeat(64),
      capabilities: {
        minutes_summary: false,
        transcript: true,
        structured_timeline: false,
        matching_audio: false,
        legacy_episode_notes: true,
      },
      is_current: true,
      created_at: "2026-08-28T08:05:00Z",
    };
    apiMocks.listQueue.mockImplementation(
      async (queue: ConsumptionQueue): Promise<ConsumptionQueuePayload> => ({
        queue_state: queue,
        revision: 1,
        items: queue === "focus" ? [focusItem] : [],
        has_more: false,
      }),
    );
    apiMocks.getItem.mockResolvedValue(focusItem);
    apiMocks.listEpisodeRuns.mockResolvedValue([unknownRun]);
    apiMocks.getProcessingRun.mockResolvedValue({
      run: unknownRun,
      current_artifact: legacyArtifact,
      deliveries: [],
      action_suggestion:
        "请先在飞书确认转写是否仍在继续或远端资源是否已创建；确认前不可重新加工。",
    } satisfies ProcessingRunDetail);

    render(<InboxPageClient />);
    fireEvent.click(
      await screen.findByRole("button", {
        name: "打开 可处理单集 明细",
      }),
    );
    const dialog = await screen.findByRole("main", {
      name: "可处理单集",
    });
    fireEvent.click(
      await within(dialog).findByRole("tab", { name: "转写，已取消" }),
    );

    expect(
      await within(dialog).findAllByText(
        "请先在飞书确认转写是否仍在继续或远端资源是否已创建；确认前不可重新加工。",
      ),
    ).not.toHaveLength(0);
    expect(
      within(dialog).queryByRole("button", { name: "重新转写" }),
    ).not.toBeInTheDocument();
    expect(
      within(dialog).queryByRole("button", { name: "重试" }),
    ).not.toBeInTheDocument();
    expect(apiMocks.startProcessing).not.toHaveBeenCalled();
    expect(apiMocks.retryProcessing).not.toHaveBeenCalled();
  });

  it("keeps a legacy previous success readable when the new run fails", async () => {
    const failedRun: ProcessingRun = {
      id: 91,
      episode_id: inboxItem.episode_id,
      pipeline_version: "focus-processing-v2",
      trigger_source: "manual",
      status: "failed",
      current_step: "transcription",
      attempt_count: 1,
      max_attempts: 3,
      error_code: "TRANSCRIPT_TIMELINE_INVALID",
      error_message: "妙记逐字稿时间轴格式无法解析",
      error_retryable: false,
      created_at: "2026-08-29T09:00:00Z",
      updated_at: "2026-08-29T09:05:00Z",
    };
    const legacyArtifact: EpisodeArtifactSet = {
      id: 92,
      run_id: 90,
      episode_id: inboxItem.episode_id,
      pipeline_version: "focus-processing-v1",
      manifest_path: "manifest.json",
      manifest_sha256: "5".repeat(64),
      transcript_sha256: "6".repeat(64),
      notes_sha256: "7".repeat(64),
      capabilities: {
        minutes_summary: false,
        transcript: true,
        structured_timeline: false,
        matching_audio: false,
        legacy_episode_notes: true,
      },
      is_current: true,
      created_at: "2026-08-28T08:00:00Z",
    };
    apiMocks.listEpisodeRuns.mockResolvedValue([failedRun]);
    apiMocks.getProcessingRun.mockResolvedValue({
      run: failedRun,
      current_artifact: legacyArtifact,
      deliveries: [],
      action_suggestion: "检查妙记格式后重试。",
    } satisfies ProcessingRunDetail);
    apiMocks.getArtifactContent.mockImplementation(
      (_artifactSetId: number, kind: string) =>
        Promise.resolve({
          kind,
          content:
            kind === "episode_notes"
              ? "# 仍可阅读的旧版纪要"
              : "# 仍可阅读的旧版逐字稿",
          sha256:
            kind === "episode_notes"
              ? legacyArtifact.notes_sha256
              : legacyArtifact.transcript_sha256,
          media_available: false,
        }),
    );

    render(<InboxPageClient />);
    fireEvent.click(
      await screen.findByRole("button", {
        name: "打开 可处理单集 明细",
      }),
    );
    const dialog = await screen.findByRole("main", {
      name: "可处理单集",
    });
    fireEvent.click(
      await within(dialog).findByRole("tab", { name: "转写，转写失败" }),
    );

    expect(
      within(dialog).queryByText("智能纪要同步失败"),
    ).not.toBeInTheDocument();
    expect(within(dialog).queryByText("上一成功版本")).not.toBeInTheDocument();
    expect(
      within(dialog).getByText(
        "这是旧版纪要；重新转写后可获得妙记纪要和同步逐字稿。",
      ),
    ).toBeVisible();
    expect(
      await within(dialog).findByRole("heading", {
        name: "仍可阅读的旧版纪要",
      }),
    ).toBeVisible();
  });

  it("keeps the transcription shell stable while processing detail is slow", async () => {
    const completedRun: ProcessingRun = {
      id: 101,
      episode_id: inboxItem.episode_id,
      pipeline_version: "focus-processing-v2",
      trigger_source: "manual",
      status: "completed",
      current_step: "",
      attempt_count: 1,
      max_attempts: 3,
      error_retryable: false,
      created_at: "2026-08-29T10:00:00Z",
      updated_at: "2026-08-29T10:05:00Z",
    };
    const nativeArtifact: EpisodeArtifactSet = {
      id: 102,
      run_id: completedRun.id,
      episode_id: inboxItem.episode_id,
      pipeline_version: completedRun.pipeline_version,
      manifest_path: "manifest.json",
      manifest_sha256: "8".repeat(64),
      minutes_summary_sha256: "9".repeat(64),
      transcript_sha256: "a".repeat(64),
      transcript_timeline_sha256: "b".repeat(64),
      notes_sha256: "",
      capabilities: {
        minutes_summary: true,
        transcript: true,
        structured_timeline: true,
        matching_audio: false,
        legacy_episode_notes: false,
      },
      is_current: true,
      created_at: "2026-08-29T10:05:00Z",
    };
    let resolveDetail: (detail: ProcessingRunDetail) => void = () => undefined;
    apiMocks.listEpisodeRuns.mockResolvedValue([completedRun]);
    apiMocks.getProcessingRun.mockReturnValue(
      new Promise<ProcessingRunDetail>((resolve) => {
        resolveDetail = resolve;
      }),
    );
    apiMocks.getArtifactContent.mockResolvedValue({
      kind: "minutes_summary",
      content: "# 慢请求完成后的纪要",
      sha256: nativeArtifact.minutes_summary_sha256,
      media_available: false,
    });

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
    expect(within(dialog).queryByText("自动加工")).not.toBeInTheDocument();
    expect(within(dialog).getByText("正在读取转写内容")).toBeVisible();
    expect(
      within(dialog).queryByRole("tab", { name: "纪要" }),
    ).not.toBeInTheDocument();

    await act(async () => {
      resolveDetail({
        run: completedRun,
        current_artifact: nativeArtifact,
        deliveries: [],
      });
    });
    expect(
      await within(dialog).findByRole("heading", {
        name: "慢请求完成后的纪要",
      }),
    ).toBeVisible();
  });

  it("仅在宽屏横屏显示独立拖拽把手", async () => {
    render(<InboxPageClient />);
    await screen.findByText("可处理单集");

    expect(
      screen.queryByRole("button", { name: "拖动《可处理单集》调整队列" }),
    ).toBeNull();

    act(() => setDragMediaMatches(true));
    expect(
      await screen.findByRole("button", {
        name: "拖动《可处理单集》调整队列",
      }),
    ).toBeInTheDocument();
    expect(screen.getByTestId("dnd-context")).toBeInTheDocument();

    act(() => setDragMediaMatches(false));
    await waitFor(() => {
      expect(
        screen.queryByRole("button", {
          name: "拖动《可处理单集》调整队列",
        }),
      ).toBeNull();
    });
  });

  it("同泳道拖放按目标卡后方保存规范顺序", async () => {
    const first: ConsumptionItem = {
      ...inboxItem,
      episode_id: 201,
      episode_title: "第一项",
    };
    const second: ConsumptionItem = {
      ...inboxItem,
      episode_id: 202,
      episode_title: "第二项",
    };
    apiMocks.getSummary.mockResolvedValue({
      ...emptySummary,
      counts: { ...emptySummary.counts, inbox: 2 },
    });
    apiMocks.listQueue.mockImplementation(async (queue: ConsumptionQueue) => ({
      queue_state: queue,
      revision: queue === "inbox" ? 6 : 1,
      items: queue === "inbox" ? [first, second] : [],
      has_more: false,
    }));
    apiMocks.placeQueue.mockResolvedValue({
      queues: {
        inbox: {
          queue_state: "inbox",
          revision: 7,
          items: [second, first],
          has_more: false,
        },
      },
    });
    dragMediaMatches = true;

    render(<InboxPageClient />);
    await screen.findByRole("button", { name: "拖动《第一项》调整队列" });
    await waitFor(() => expect(dndMocks.onDragStart).toBeDefined());

    act(() =>
      dndMocks.onDragStart?.(
        dragEvent({
          source: "inbox",
          activeEpisodeId: first.episode_id,
          target: "inbox",
        }),
      ),
    );
    act(() =>
      dndMocks.onDragOver?.(
        dragEvent({
          source: "inbox",
          activeEpisodeId: first.episode_id,
          target: "inbox",
          overEpisodeId: second.episode_id,
          activeTop: 100,
          overTop: 0,
        }),
      ),
    );
    act(() =>
      dndMocks.onDragEnd?.(
        dragEvent({
          source: "inbox",
          activeEpisodeId: first.episode_id,
          target: "inbox",
          overEpisodeId: second.episode_id,
          activeTop: 100,
          overTop: 0,
        }),
      ),
    );

    await waitFor(() => {
      expect(apiMocks.placeQueue).toHaveBeenCalledWith(first.episode_id, {
        queue_state: "inbox",
        before_episode_id: null,
        expected_revisions: { inbox: 6 },
        acknowledge_focus_limit: false,
      });
    });
    const cards = within(queueSection("inbox")).getAllByRole("button", {
      name: /打开 .* 明细/,
    });
    expect(cards.map((card) => card.getAttribute("aria-label"))).toEqual([
      "打开 第二项 明细",
      "打开 第一项 明细",
    ]);
    expect(apiMocks.setQueue).not.toHaveBeenCalled();
  });

  it("拖放保存失败时恢复顺序，默认只显示中文提示", async () => {
    const second = { ...inboxItem, episode_id: 102, episode_title: "第二集" };
    const rawMessage = "Request failed with status code 405";
    apiMocks.listQueue.mockImplementation(async (queue: ConsumptionQueue) => ({
      ...queuePayload(queue),
      items: queue === "inbox" ? [inboxItem, second] : [],
    }));
    apiMocks.placeQueue.mockRejectedValueOnce(new Error(rawMessage));
    apiMocks.getConsumptionErrorDetails.mockReturnValueOnce({
      message: rawMessage,
      status: 405,
    });
    dragMediaMatches = true;

    render(<InboxPageClient />);
    await screen.findByRole("button", { name: "拖动《第二集》调整队列" });

    act(() => {
      dndMocks.onDragStart?.(
        dragEvent({ source: "inbox", activeEpisodeId: 101, target: "inbox" }),
      );
      dndMocks.onDragEnd?.(
        dragEvent({
          source: "inbox",
          activeEpisodeId: 101,
          target: "inbox",
          overEpisodeId: second.episode_id,
          activeTop: 100,
        }),
      );
    });

    const alert = await screen.findByRole("alert");
    expect(within(alert).getByText(
      "这次调整没有保存，卡片已回到原位。请刷新页面后再试。",
    )).toBeVisible();
    const details = within(alert).getByText("排障详情").closest("details");
    expect(details).not.toHaveAttribute("open");
    expect(within(alert).getByText("HTTP 405")).not.toBeVisible();
    expect(within(alert).getByText(rawMessage)).not.toBeVisible();
    expect(
      within(queueSection("inbox")).getAllByRole("button", { name: /打开 .* 明细/ })
        .map((card) => card.getAttribute("aria-label")),
    ).toEqual(["打开 可处理单集 明细", "打开 第二集 明细"]);
  });

  it("支持跨泳道落入空队列", async () => {
    apiMocks.placeQueue.mockResolvedValue({
      queues: {
        inbox: {
          queue_state: "inbox",
          revision: 2,
          items: [],
          has_more: false,
        },
        done: {
          queue_state: "done",
          revision: 2,
          items: [
            { ...inboxItem, queue_state: "done", in_progress_at: undefined },
          ],
          has_more: false,
        },
      },
      completion_undo: {
        token: "drag-undo",
        expires_at: new Date(Date.now() + 5_000).toISOString(),
      },
    });
    dragMediaMatches = true;

    render(<InboxPageClient />);
    await screen.findByRole("button", { name: "拖动《可处理单集》调整队列" });
    await waitFor(() => expect(dndMocks.onDragEnd).toBeDefined());
    act(() =>
      dndMocks.onDragStart?.(
        dragEvent({ source: "inbox", activeEpisodeId: 101, target: "inbox" }),
      ),
    );
    act(() =>
      dndMocks.onDragEnd?.(
        dragEvent({ source: "inbox", activeEpisodeId: 101, target: "done" }),
      ),
    );

    await waitFor(() => {
      expect(apiMocks.placeQueue).toHaveBeenCalledWith(101, {
        queue_state: "done",
        before_episode_id: null,
        expected_revisions: { inbox: 1, done: 1 },
        acknowledge_focus_limit: false,
      });
    });
    expect(
      within(queueSection("done")).getByText("可处理单集"),
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "撤销完成 可处理单集" })).toBeEnabled();
  });

  it("recent completions cannot be reordered but can be dragged out precisely", async () => {
    const completedItem: ConsumptionItem = {
      ...inboxItem,
      episode_id: 202,
      episode_title: "最近完成项",
      queue_state: "done",
      completed_at: "2026-08-23T08:30:00Z",
    };
    apiMocks.listQueue.mockImplementation(async (queue: ConsumptionQueue) => ({
      queue_state: queue,
      revision: queue === "done" ? 3 : 1,
      items:
        queue === "done"
          ? [completedItem]
          : queue === "inbox"
            ? [inboxItem]
            : [],
      has_more: false,
    }));
    apiMocks.placeQueue.mockResolvedValue({
      queues: {
        done: {
          queue_state: "done",
          revision: 4,
          items: [],
          has_more: false,
        },
        inbox: {
          queue_state: "inbox",
          revision: 2,
          items: [{ ...completedItem, queue_state: "inbox" }, inboxItem],
          has_more: false,
        },
      },
    });
    dragMediaMatches = true;

    render(<InboxPageClient />);
    await screen.findByRole("button", {
      name: "拖动《最近完成项》重新处理",
    });
    await waitFor(() => expect(dndMocks.onDragEnd).toBeDefined());
    act(() =>
      dndMocks.onDragStart?.(
        dragEvent({
          source: "done",
          activeEpisodeId: completedItem.episode_id,
          target: "done",
        }),
      ),
    );
    act(() =>
      dndMocks.onDragEnd?.(
        dragEvent({
          source: "done",
          activeEpisodeId: completedItem.episode_id,
          target: "inbox",
          overEpisodeId: inboxItem.episode_id,
        }),
      ),
    );

    await waitFor(() =>
      expect(apiMocks.placeQueue).toHaveBeenCalledWith(
        completedItem.episode_id,
        {
          queue_state: "inbox",
          before_episode_id: inboxItem.episode_id,
          expected_revisions: { inbox: 1, done: 3 },
          acknowledge_focus_limit: false,
        },
      ),
    );
    expect(
      within(queueSection("inbox")).getAllByRole("button", {
        name: /打开 .* 明细/,
      })[0],
    ).toHaveAttribute("aria-label", "打开 最近完成项 明细");
  });

  it("拖放成功后不让旧的队列加载结果覆盖规范顺序", async () => {
    const doneItem: ConsumptionItem = {
      ...inboxItem,
      episode_id: 202,
      episode_title: "已有完成项",
      queue_state: "done",
    };
    let resolveStaleDone!: (payload: ConsumptionQueuePayload) => void;
    const staleDone = new Promise<ConsumptionQueuePayload>((resolve) => {
      resolveStaleDone = resolve;
    });
    let doneLoadCount = 0;
    apiMocks.getSummary.mockResolvedValue({
      ...emptySummary,
      counts: { ...emptySummary.counts, done: 1 },
    });
    apiMocks.listQueue.mockImplementation((queue: ConsumptionQueue) => {
      if (queue === "done") {
        doneLoadCount += 1;
        if (doneLoadCount === 2) return staleDone;
        return Promise.resolve({
          queue_state: "done",
          revision: 1,
          items: [doneItem],
          has_more: false,
        });
      }
      return Promise.resolve({
        queue_state: queue,
        revision: 1,
        items: queue === "inbox" ? [inboxItem] : [],
        has_more: false,
      });
    });
    apiMocks.setQueue.mockResolvedValue({ ...doneItem, queue_state: "inbox" });
    apiMocks.placeQueue.mockResolvedValue({
      queues: {
        inbox: {
          queue_state: "inbox",
          revision: 2,
          items: [],
          has_more: false,
        },
        done: {
          queue_state: "done",
          revision: 2,
          items: [{ ...inboxItem, queue_state: "done" }],
          has_more: false,
        },
      },
    });
    dragMediaMatches = true;

    render(<InboxPageClient />);
    await screen.findByRole("button", { name: "拖动《可处理单集》调整队列" });
    await within(queueSection("done")).findByText("已有完成项");

    fireEvent.click(
      screen.getByRole("button", { name: "将 已有完成项 移动到其他队列" }),
    );
    fireEvent.click(screen.getByRole("menuitem", { name: "移至 Inbox" }));
    await waitFor(() => expect(doneLoadCount).toBe(2));
    await waitFor(() => expect(dndMocks.onDragEnd).toBeDefined());

    act(() =>
      dndMocks.onDragStart?.(
        dragEvent({ source: "inbox", activeEpisodeId: 101, target: "inbox" }),
      ),
    );
    act(() =>
      dndMocks.onDragEnd?.(
        dragEvent({ source: "inbox", activeEpisodeId: 101, target: "done" }),
      ),
    );

    await waitFor(() => {
      expect(apiMocks.placeQueue).toHaveBeenCalledWith(101, {
        queue_state: "done",
        before_episode_id: null,
        expected_revisions: { inbox: 1, done: 1 },
        acknowledge_focus_limit: false,
      });
    });
    expect(
      within(queueSection("done")).getByText("可处理单集"),
    ).toBeInTheDocument();

    await act(async () => {
      resolveStaleDone({
        queue_state: "done",
        revision: 1,
        items: [],
        has_more: false,
      });
      await Promise.resolve();
    });

    expect(
      within(queueSection("done")).getByText("可处理单集"),
    ).toBeInTheDocument();
  });

  it("队列版本冲突时恢复并提示重新拖放", async () => {
    apiMocks.placeQueue.mockRejectedValueOnce(new Error("过期布局"));
    apiMocks.isQueueOrderConflict.mockReturnValueOnce(true);
    dragMediaMatches = true;

    render(<InboxPageClient />);
    await screen.findByRole("button", { name: "拖动《可处理单集》调整队列" });
    await waitFor(() => expect(dndMocks.onDragEnd).toBeDefined());
    const initialQueueLoads = apiMocks.listQueue.mock.calls.length;
    act(() =>
      dndMocks.onDragStart?.(
        dragEvent({ source: "inbox", activeEpisodeId: 101, target: "inbox" }),
      ),
    );
    act(() =>
      dndMocks.onDragEnd?.(
        dragEvent({ source: "inbox", activeEpisodeId: 101, target: "done" }),
      ),
    );

    expect(
      await screen.findByText("队列顺序已在另一设备修改，请重新拖放。"),
    ).toBeInTheDocument();
    expect(
      within(queueSection("inbox")).getByText("可处理单集"),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "重试移动 可处理单集" }),
    ).toBeNull();
    await waitFor(() => {
      expect(apiMocks.listQueue).toHaveBeenCalledTimes(initialQueueLoads + 4);
    });
  });

  it("Focus 满额时确认前不移动，确认后以最新队列版本保存", async () => {
    const focusItems = Array.from({ length: 7 }, (_, index) => ({
      ...inboxItem,
      episode_id: 301 + index,
      episode_title: `Focus ${index + 1}`,
      queue_state: "focus" as const,
    }));
    apiMocks.getSummary.mockResolvedValue({
      ...emptySummary,
      counts: { ...emptySummary.counts, focus: 7 },
    });
    apiMocks.listQueue.mockImplementation(async (queue: ConsumptionQueue) => ({
      queue_state: queue,
      revision: queue === "focus" ? 9 : 4,
      items:
        queue === "inbox" ? [inboxItem] : queue === "focus" ? focusItems : [],
      has_more: false,
    }));
    apiMocks.getItem.mockResolvedValue(inboxItem);
    apiMocks.placeQueue.mockResolvedValue({
      queues: {
        inbox: {
          queue_state: "inbox",
          revision: 5,
          items: [],
          has_more: false,
        },
        focus: {
          queue_state: "focus",
          revision: 10,
          items: [...focusItems, { ...inboxItem, queue_state: "focus" }],
          has_more: false,
        },
      },
    });
    dragMediaMatches = true;

    render(<InboxPageClient />);
    await screen.findByRole("button", { name: "拖动《可处理单集》调整队列" });
    await within(queueSection("focus")).findByText("Focus 7");
    await waitFor(() => expect(dndMocks.onDragEnd).toBeDefined());
    act(() =>
      dndMocks.onDragStart?.(
        dragEvent({ source: "inbox", activeEpisodeId: 101, target: "inbox" }),
      ),
    );
    act(() =>
      dndMocks.onDragEnd?.(
        dragEvent({ source: "inbox", activeEpisodeId: 101, target: "focus" }),
      ),
    );

    expect(
      await screen.findByRole("alertdialog", { name: "Focus 已有 7 项" }),
    ).toBeInTheDocument();
    expect(apiMocks.placeQueue).not.toHaveBeenCalled();
    expect(
      within(queueSection("inbox")).getByText("可处理单集"),
    ).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "仍加入 Focus" }));
    await waitFor(() => {
      expect(apiMocks.placeQueue).toHaveBeenCalledWith(101, {
        queue_state: "focus",
        before_episode_id: null,
        expected_revisions: { inbox: 4, focus: 9 },
        acknowledge_focus_limit: true,
      });
    });
    expect(apiMocks.getItem).toHaveBeenCalledWith(101);
  });

  it("Focus 确认不覆盖另一设备已改变的归属", async () => {
    const focusItems = Array.from({ length: 7 }, (_, index) => ({
      ...inboxItem,
      episode_id: 301 + index,
      episode_title: `Focus ${index + 1}`,
      queue_state: "focus" as const,
    }));
    const remotelyMoved = { ...inboxItem, queue_state: "someday" as const };
    let remoteMoveObserved = false;
    apiMocks.getSummary.mockResolvedValue({
      ...emptySummary,
      counts: { ...emptySummary.counts, focus: 7 },
    });
    apiMocks.listQueue.mockImplementation(async (queue: ConsumptionQueue) => ({
      queue_state: queue,
      revision: queue === "focus" ? 9 : 4,
      items:
        queue === "inbox"
          ? remoteMoveObserved
            ? []
            : [inboxItem]
          : queue === "focus"
            ? focusItems
            : queue === "someday" && remoteMoveObserved
              ? [remotelyMoved]
              : [],
      has_more: false,
    }));
    apiMocks.getItem.mockImplementation(async () => {
      remoteMoveObserved = true;
      return remotelyMoved;
    });
    dragMediaMatches = true;

    render(<InboxPageClient />);
    await screen.findByRole("button", { name: "拖动《可处理单集》调整队列" });
    await waitFor(() => expect(dndMocks.onDragEnd).toBeDefined());
    act(() =>
      dndMocks.onDragStart?.(
        dragEvent({ source: "inbox", activeEpisodeId: 101, target: "inbox" }),
      ),
    );
    act(() =>
      dndMocks.onDragEnd?.(
        dragEvent({ source: "inbox", activeEpisodeId: 101, target: "focus" }),
      ),
    );
    await screen.findByRole(
      "alertdialog",
      { name: "Focus 已有 7 项" },
      { timeout: 3000 },
    );

    fireEvent.click(screen.getByRole("button", { name: "仍加入 Focus" }));

    expect(
      await screen.findByText("队列顺序已在另一设备修改，请重新拖放。"),
    ).toBeInTheDocument();
    expect(apiMocks.placeQueue).not.toHaveBeenCalled();
    expect(
      within(queueSection("someday")).getByText("可处理单集"),
    ).toBeInTheDocument();
  });
  it("selects a linked mobile queue and preserves each mounted queue's scroll position", async () => {
    window.history.replaceState({}, "", "/inbox?queue=focus");
    render(<InboxPageClient />);
    await screen.findByText("可处理单集");
    // happy-dom does not apply viewport media queries; real phone visibility is browser-verified.
    const navigation = document.querySelector('nav[aria-label="行动队列切换"]') as HTMLElement;
    const focus = within(navigation).getByText("Focus").closest("button")!;
    await waitFor(() => expect(focus).toHaveAttribute("aria-pressed", "true"));
    const column = queueSection("focus");
    column.scrollTop = 180;
    const callCount = apiMocks.listQueue.mock.calls.length;
    fireEvent.click(within(navigation).getByText("Someday").closest("button")!);
    expect(window.location.search).toBe("?queue=someday");
    fireEvent.click(focus);
    expect(column).toBe(queueSection("focus"));
    expect(column.scrollTop).toBe(180);
    expect(window.location.search).toBe("?queue=focus");
    expect(apiMocks.listQueue).toHaveBeenCalledTimes(callCount);
  });

  it("keeps the selected queue and originating item when returning from detail", async () => {
    window.history.replaceState({}, "", "/inbox?queue=inbox");
    render(<InboxPageClient />);
    const trigger = await screen.findByRole("button", { name: "打开 可处理单集 明细" });
    fireEvent.click(trigger);
    fireEvent.click(await screen.findByRole("button", { name: "返回列表" }));
    await waitFor(() => expect(window.location.pathname).toBe("/inbox"));
    expect(window.location.search).toBe("?queue=inbox");
    await waitFor(() => expect(trigger).toHaveFocus());
  });

});

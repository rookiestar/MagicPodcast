import {
  act,
  fireEvent,
  render as renderView,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import ConsumptionDetailPanel from "../ConsumptionDetailPanel";
import { parseEpisodeRoute } from "@/lib/navigation";
import { CompletionUndoProvider } from "../CompletionUndoProvider";
import type { ConsumptionItem } from "@/types/consumption";
import type {
  ArtifactContent,
  EpisodeArtifactSet,
  ProcessingRun,
} from "@/types/processing";

const render = (view: Parameters<typeof renderView>[0]) =>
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

const showNotesContent = [
  '<p><a href="https://example.com/transcript">安全链接</a></p>',
  '<p><a href="mailto:owner@example.com">邮件链接</a></p>',
  '<p><a href="tel:+8613800000000">电话链接</a></p>',
  '<p><a href="javascript:alert(1)">危险链接</a></p>',
  '<img src="https://i.typlog.com/cover.png" alt="允许图片">',
  '<img src="https://evil.example/track.png" alt="拒绝图片">',
].join("");

const item: ConsumptionItem = {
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

type OnItemChange = (item: ConsumptionItem) => void;
type OnMove = (
  item: ConsumptionItem,
  target: ConsumptionItem["queue_state"],
) => Promise<ConsumptionItem | undefined>;

function expectBefore(first: Element, second: Element) {
  expect(
    first.compareDocumentPosition(second) & Node.DOCUMENT_POSITION_FOLLOWING,
  ).not.toBe(0);
}

function renderDetail(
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

const xyzItem: ConsumptionItem = {
  ...item,
  original_url:
    "https://www.xiaoyuzhoufm.com/episode/6a8cf80a1352af56ff3b7e2d?utm_source=rss",
};

describe("ConsumptionDetailPanel", () => {
  beforeEach(() => {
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
  });

  it("renders safe Show Notes links and approved images while blocking dangerous content", async () => {
    const { container } = render(
      <ConsumptionDetailPanel
        item={item}
        isQueueBusy={false}
        onClose={vi.fn()}
        onItemChange={vi.fn()}
        onMove={vi.fn()}
      />,
    );

    expect(screen.getByRole("heading", { name: item.episode_title })).toBeVisible();
    expect(screen.queryByText("FOCUS DETAIL")).not.toBeInTheDocument();
    expect(await screen.findByRole("link", { name: "安全链接" })).toHaveAttribute(
      "href",
      "https://example.com/transcript",
    );
    expect(screen.getByRole("link", { name: "邮件链接" })).toHaveAttribute(
      "href",
      "mailto:owner@example.com",
    );
    expect(screen.getByRole("link", { name: "电话链接" })).toHaveAttribute(
      "href",
      "tel:+8613800000000",
    );
    expect(
      screen.queryByRole("link", { name: "危险链接" }),
    ).not.toBeInTheDocument();
    expect(container.querySelector('img[alt="允许图片"]')).toBeInTheDocument();
    expect(container.querySelector('img[alt="拒绝图片"]')).not.toHaveAttribute(
      "src",
    );
    expect(
      screen.queryByRole("heading", { name: "单集助手" }),
    ).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "单集助手" })).toHaveAttribute(
      "aria-expanded",
      "false",
    );
    expect(screen.getByRole("button", { name: "单集助手" })).toHaveTextContent(/^$/);
    const queueTrigger = screen.getByRole("button", {
      name: "当前队列 Focus，打开切换菜单",
    });
    expect(queueTrigger).toHaveAttribute("aria-haspopup", "menu");
    expect(queueTrigger).toHaveAttribute("aria-expanded", "false");
    expect(screen.queryByText("更多操作")).not.toBeInTheDocument();
    expect(
      container.querySelector('[data-copilot-source="show_notes"]'),
    ).toHaveAttribute("data-copilot-episode-id", "201");
    await waitFor(() => {
      expect(screen.queryByText("正在读取…")).not.toBeInTheDocument();
      expect(screen.queryByText("正在同步最新状态…")).not.toBeInTheDocument();
    });
  });

  it("keeps the episode identity visible while Show Notes load", async () => {
    let resolveShowNotes!: (value: {
      episode_id: number;
      show_notes_document: { content: string; format: "html" };
    }) => void;
    apiMocks.getShowNotes.mockImplementationOnce(
      () => new Promise((resolve) => (resolveShowNotes = resolve)),
    );

    renderDetail();

    expect(screen.getByRole("heading", { name: item.episode_title })).toBeVisible();
    expect(screen.getByRole("tab", { name: "转写" })).toBeVisible();
    expect(screen.getByText("正在读取 Show Notes…")).toBeVisible();

    await act(async () => {
      resolveShowNotes({
        episode_id: item.episode_id,
        show_notes_document: { content: showNotesContent, format: "html" },
      });
    });
    expect(await screen.findByRole("link", { name: "安全链接" })).toBeVisible();
  });

  it("keeps the detail usable when Show Notes fail and retries locally", async () => {
    apiMocks.getShowNotes
      .mockRejectedValueOnce(new Error("offline"))
      .mockResolvedValueOnce({
        episode_id: item.episode_id,
        show_notes_document: { content: showNotesContent, format: "html" },
      });

    renderDetail();

    expect(await screen.findByText(/Show Notes 读取失败：offline/)).toBeVisible();
    expect(screen.getByRole("heading", { name: item.episode_title })).toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: "重试读取 Show Notes" }));
    expect(await screen.findByRole("link", { name: "安全链接" })).toBeVisible();
    expect(apiMocks.getShowNotes).toHaveBeenCalledTimes(2);
  });

  it("keeps the fixed transcript entry and navigates all three tabs", async () => {
    renderDetail();

    const tabs = screen.getAllByRole("tab");
    expect(tabs.map((tab) => tab.textContent)).toEqual([
      "Show Notes",
      "转写",
      "笔记",
    ]);
    expect(tabs[0]).toHaveAttribute("aria-selected", "true");
    expect(screen.getByRole("tabpanel", { name: "Show Notes" })).toBeVisible();
    expect(screen.queryByText("YOUR CONTEXT")).not.toBeInTheDocument();

    tabs[0].focus();
    fireEvent.keyDown(tabs[0], { key: "ArrowRight" });
    await waitFor(() => expect(tabs[1]).toHaveFocus());
    expect(tabs[1]).toHaveAttribute("aria-selected", "true");
    // The unstarted state keeps its body command without auto-starting.
    expect(
      screen.getByText("尚未转写"),
    ).toBeVisible();
    expect(screen.getByRole("button", { name: "转写" })).toBeVisible();

    fireEvent.keyDown(tabs[1], { key: "ArrowRight" });
    await waitFor(() => expect(tabs[2]).toHaveFocus());
    expect(tabs[2]).toHaveAttribute("aria-selected", "true");
    expect(screen.queryByText("备注与标签")).not.toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "我的备注" })).toBeVisible();
    expect(screen.getByRole("heading", { name: "标签" })).toBeVisible();
  });

  it("starts transcription from the transcript body and marks the fixed tab", async () => {
    apiMocks.startProcessing.mockResolvedValue({
      reused_active: false,
      reused_successful: false,
      preparing_audio: true,
      audio_asset: {
        id: 51,
        episode_id: item.episode_id,
        status: "queued",
        size_bytes: 0,
        duration_seconds: 0,
        queued_at: "2026-08-29T08:00:00Z",
        created_at: "2026-08-29T08:00:00Z",
        updated_at: "2026-08-29T08:00:00Z",
      },
    });
    renderDetail();

    fireEvent.click(await screen.findByRole("tab", { name: "转写" }));
    fireEvent.click(await screen.findByRole("button", { name: "转写" }));

    await waitFor(() =>
      expect(apiMocks.startProcessing).toHaveBeenCalledWith(item.episode_id),
    );
    expect(await screen.findByRole("tab", { name: "转写，准备音频" })).toBeVisible();
    expect(screen.queryByText("你可以继续阅读 Show Notes。")).toBeNull();
    expect(screen.getByRole("link", { name: "原节目网页" })).toBeVisible();
    expect(
      screen.queryByRole("link", { name: "在小宇宙 App 中打开" }),
    ).not.toBeInTheDocument();
  });

  it.each(["focus", "done"] as const)("offers manual transcription from %s", async (queue) => {
    renderDetail({ item: { ...item, queue_state: queue } });

    fireEvent.click(await screen.findByRole("tab", { name: "转写" }));
    expect(
      await screen.findByText("尚未转写"),
    ).toBeVisible();
    expect(screen.queryByText("转写完成后可查看纪要和逐字稿。")).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "转写" })).toBeEnabled();
    expect(screen.queryByText("可开始飞书妙记转写")).not.toBeInTheDocument();
  });

  it.each(["inbox", "someday", null] as const)("explains manual eligibility for an episode in %s", async (queue) => {
    renderDetail({ item: { ...item, queue_state: queue } });

    fireEvent.click(await screen.findByRole("tab", { name: "转写" }));
    expect(
      await screen.findByText("Focus 和 Done 中的单集可以手动转写。"),
    ).toBeVisible();
    expect(
      screen.queryByRole("button", { name: "转写" }),
    ).not.toBeInTheDocument();
    expect(screen.getByRole("link", { name: "原节目网页" })).toBeVisible();
  });

  it("keeps identity, tabs, and Show Notes visible while regional requests are slow", async () => {
    apiMocks.getItem.mockReturnValue(new Promise(() => undefined));
    apiMocks.listEpisodeRuns.mockReturnValue(new Promise(() => undefined));
    apiMocks.getNotes.mockReturnValue(new Promise(() => undefined));
    apiMocks.getTags.mockReturnValue(new Promise(() => undefined));
    apiMocks.listTags.mockReturnValue(new Promise(() => undefined));

    renderDetail();

    expect(screen.getByRole("heading", { name: "站外消费测试" })).toBeVisible();
    expect(screen.getByRole("tablist", { name: "单集详情内容" })).toBeVisible();
    expect(screen.getByRole("tab", { name: "转写" })).toBeEnabled();
    expect(screen.getByText("正在读取 Show Notes…")).toBeVisible();
    expect(await screen.findByRole("link", { name: "安全链接" })).toBeVisible();
  });

  it("keeps other content usable when detail, processing, and metadata regions fail", async () => {
    apiMocks.getItem.mockRejectedValue(new Error("详情离线"));
    apiMocks.listEpisodeRuns.mockRejectedValue(new Error("转写离线"));
    apiMocks.getNotes.mockRejectedValue(new Error("笔记离线"));

    renderDetail();

    expect(
      await screen.findByText("最新状态读取失败，当前内容仍可查看：保存失败"),
    ).toBeVisible();
    expect(await screen.findByRole("link", { name: "安全链接" })).toBeVisible();
    expect(screen.getByRole("tab", { name: "转写" })).toBeEnabled();

    fireEvent.click(screen.getByRole("tab", { name: "笔记" }));
    expect(
      await screen.findByText("备注与标签加载失败：笔记离线"),
    ).toBeVisible();
    fireEvent.click(screen.getByRole("tab", { name: "Show Notes" }));
    expect(screen.getByRole("link", { name: "安全链接" })).toBeVisible();
  });

  it.each([1280, 390])(
    "renders exactly one set of episode actions at %ipx",
    (viewportWidth) => {
      const previousWidth = window.innerWidth;
      Object.defineProperty(window, "innerWidth", {
        configurable: true,
        value: viewportWidth,
      });
      window.dispatchEvent(new Event("resize"));

      try {
        renderDetail({ item: xyzItem });

        if (viewportWidth === 390) {
          const back = screen.getByRole("button", { name: "返回列表" });
          const tools = screen.getByRole("group", { name: "单集操作" });
          expect(back.parentElement).toContainElement(tools);
          expect(within(tools).getByRole("link", { name: "原节目网页" })).toBeVisible();
          expect(within(tools).getByRole("link", { name: "在小宇宙 App 中打开" })).toBeVisible();
          expect(within(tools).getByRole("button", { name: /当前队列/ })).toBeVisible();
          expect(within(tools).getByRole("button", { name: "单集助手" })).toBeVisible();
        }
        expect(
          screen.getAllByRole("link", { name: "原节目网页" }),
        ).toHaveLength(1);
        expect(
          screen.getAllByRole("link", { name: "在小宇宙 App 中打开" }),
        ).toHaveLength(1);
        expect(
          screen.getAllByRole("button", {
            name: "当前队列 Focus，打开切换菜单",
          }),
        ).toHaveLength(1);
        expect(screen.getAllByRole("tab", { name: "转写" })).toHaveLength(1);
        expect(screen.getAllByRole("tab")).toHaveLength(3);
      } finally {
        Object.defineProperty(window, "innerWidth", {
          configurable: true,
          value: previousWidth,
        });
        window.dispatchEvent(new Event("resize"));
      }
    },
  );

  it("opens the original URL even when saving in-progress fails and never auto-completes", async () => {
    apiMocks.markInProgress.mockRejectedValue(new Error("离线"));
    const onMove = vi.fn();
    renderDetail({ onMove });

    const web = screen.getByRole("link", { name: "原节目网页" });
    web.addEventListener("click", (event) => event.preventDefault(), { once: true });
    fireEvent.click(web);

    expect(web).toHaveAttribute("href", item.original_url);
    expect(apiMocks.markInProgress).toHaveBeenCalledWith(201);
    expect(
      await screen.findByText(
        "进行中记录未保存。队列保持原位。",
      ),
    ).toBeInTheDocument();
    expect(onMove).not.toHaveBeenCalled();
  });

  it("offers the web link only for ordinary hosts", () => {
    renderDetail();

    const web = screen.getByRole("link", { name: "原节目网页" });
    expect(web).toHaveAttribute("href", item.original_url);
    expect(web).toHaveAttribute("target", "_blank");
    expect(web).toHaveAttribute("rel", "noopener noreferrer");
    expect(
      screen.queryByRole("link", { name: "在小宇宙 App 中打开" }),
    ).not.toBeInTheDocument();
  });

  it("shows the shared missing copy when the original link is empty", () => {
    renderDetail({ item: { ...item, original_url: "" } });

    expect(screen.getByText("原节目链接暂缺")).toHaveAttribute(
      "data-original-access",
      "missing",
    );
    expect(
      screen.queryByRole("link", { name: "原节目网页" }),
    ).not.toBeInTheDocument();
  });

  it("shows the shared rejected copy for dangerous original links", () => {
    renderDetail({ item: { ...item, original_url: "javascript:alert(1)" } });

    expect(screen.getByText("原节目链接不可安全打开")).toHaveAttribute(
      "data-original-access",
      "rejected",
    );
    expect(
      screen.queryByRole("link", { name: "原节目网页" }),
    ).not.toBeInTheDocument();
  });

  it.each(["原节目网页", "在小宇宙 App 中打开"])(
    "offers both Xiaoyuzhou destinations and records use of %s without opening a notice",
    async (label) => {
      const onMove = vi.fn();
      const onItemChange = vi.fn();
      renderDetail({ item: xyzItem, onMove, onItemChange });

      const web = screen.getByRole("link", { name: "原节目网页" });
      const app = screen.getByRole("link", { name: "在小宇宙 App 中打开" });
      expect(web).toHaveAttribute("href", xyzItem.original_url);
      expect(app).toHaveAttribute(
        "href",
        "cosmos://page.cos/episode/6a8cf80a1352af56ff3b7e2d",
      );
      expect(app).not.toHaveAttribute("target");

      const link = screen.getByRole("link", { name: label });
      link.addEventListener("click", (event) => event.preventDefault(), { once: true });
      fireEvent.click(link);

      await waitFor(() => expect(onItemChange).toHaveBeenCalled());
      expect(apiMocks.markInProgress).toHaveBeenCalledExactlyOnceWith(201);
      expect(onMove).not.toHaveBeenCalled();
      expect(
        screen.queryByRole("region", { name: "原节目页恢复" }),
      ).not.toBeInTheDocument();
      expect(screen.queryByText("复制页面链接")).not.toBeInTheDocument();
    },
  );

  it("only enters Done after the explicit Done command in the queue menu", async () => {
    const onMove = vi
      .fn<OnMove>()
      .mockResolvedValue({ ...item, queue_state: "done" });
    renderDetail({ onMove });

    fireEvent.click(
      screen.getByRole("button", {
        name: "当前队列 Focus，打开切换菜单",
      }),
    );
    const done = screen.getByRole("menuitem", { name: "标记完成" });
    expect(fireEvent.mouseDown(done)).toBe(false);
    fireEvent.click(done);

    await waitFor(() => expect(onMove).toHaveBeenCalledWith(item, "done"));
    expect(apiMocks.markInProgress).not.toHaveBeenCalled();
  });

  it("keeps Done when an earlier in-progress response arrives after completion", async () => {
    const staleProgress: ConsumptionItem = {
      ...item,
      in_progress_at: "2026-08-11T08:00:00Z",
    };
    let resolveProgress!: (value: ConsumptionItem) => void;
    apiMocks.markInProgress.mockReturnValue(new Promise<ConsumptionItem>((resolve) => {
      resolveProgress = resolve;
    }));
    const onItemChange = vi.fn<OnItemChange>();
    renderDetail({ onItemChange });

    const web = screen.getByRole("link", { name: "原节目网页" });
    web.addEventListener("click", (event) => event.preventDefault(), { once: true });
    fireEvent.click(web);
    expect(apiMocks.markInProgress).toHaveBeenCalledWith(item.episode_id);
    fireEvent.click(screen.getByRole("button", { name: /当前队列 Focus/ }));
    fireEvent.click(screen.getByRole("menuitem", { name: "标记完成" }));
    await waitFor(() => expect(onItemChange).toHaveBeenCalledWith(
      expect.objectContaining({ queue_state: "done" }),
    ));

    await act(async () => resolveProgress(staleProgress));
    expect(onItemChange).not.toHaveBeenCalledWith(staleProgress);
  });

  it("reuses the existing notes and tags APIs instead of creating parallel metadata", async () => {
    renderDetail();

    fireEvent.click(screen.getByRole("tab", { name: "笔记" }));
    const edit = await screen.findByRole("button", { name: "编辑单集备注" });
    expect(screen.getByText("旧备注")).toBeVisible();
    fireEvent.click(edit);
    fireEvent.change(screen.getByRole("textbox", { name: "单集备注" }), {
      target: { value: "新备注" },
    });
    fireEvent.click(screen.getByRole("button", { name: "保存单集备注" }));
    await screen.findByRole("button", { name: "编辑单集备注" });
    expect(screen.getByText("新备注")).toBeVisible();
    expect(apiMocks.updateNotes).toHaveBeenCalledWith(201, "新备注");

    const trigger = screen.getByRole("button", { name: "选择标签" });
    fireEvent.click(trigger);
    const search = screen.getByRole("searchbox", { name: "搜索标签" });
    expect(search).toHaveFocus();
    fireEvent.change(search, { target: { value: "ai" } });
    expect(screen.queryByRole("button", { name: /新建并添加/ })).not.toBeInTheDocument();
    const option = screen.getByRole("button", { name: "AI", pressed: false });
    // Safari moves focus outside the picker on mousedown unless it is canceled.
    expect(fireEvent.mouseDown(option)).toBe(false);
    fireEvent.click(option);
    await waitFor(() => expect(apiMocks.addTag).toHaveBeenCalledWith(201, 9));
    expect(option).toHaveAttribute("aria-pressed", "true");
    await waitFor(() => expect(option).toHaveAttribute("aria-disabled", "false"));

    fireEvent.click(option);
    await waitFor(() => expect(apiMocks.removeTag).toHaveBeenCalledWith(201, 9));
    expect(option).toHaveAttribute("aria-pressed", "false");
    expect(trigger).toHaveAttribute("aria-expanded", "true");
    fireEvent.keyDown(search, { key: "Escape" });
    expect(trigger).toHaveFocus();
    expect(trigger).toHaveAttribute("aria-expanded", "false");
  });

  async function openTagSearch() {
    fireEvent.click(screen.getByRole("tab", { name: "笔记" }));
    await screen.findByRole("button", { name: "编辑单集备注" });
    fireEvent.click(screen.getByRole("button", { name: "选择标签" }));
    return screen.getByRole("searchbox", { name: "搜索标签" });
  }

  it("creates and attaches an unmatched tag once, as a single picker action", async () => {
    const tag = { id: 10, name: "产品思考", color: "#d7681d" };
    apiMocks.createTag.mockResolvedValueOnce(tag);
    let finishBinding!: () => void;
    apiMocks.addTag.mockReturnValueOnce(new Promise<void>((resolve) => { finishBinding = resolve; }));
    const { onItemChange } = renderDetail();
    const search = await openTagSearch();

    fireEvent.change(search, { target: { value: "  " } });
    expect(screen.queryByRole("button", { name: /新建并添加/ })).not.toBeInTheDocument();
    fireEvent.change(search, { target: { value: `  ${tag.name}  ` } });
    const create = screen.getByRole("button", { name: "新建并添加" });
    expect(screen.queryByText("没有匹配的标签")).not.toBeInTheDocument();
    expect(fireEvent.mouseDown(create)).toBe(false);
    fireEvent.click(create);
    fireEvent.keyDown(search, { key: "Enter" });
    expect(screen.getByRole("button", { name: "添加中…" })).toHaveAttribute("aria-disabled", "true");
    expect(apiMocks.createTag).toHaveBeenCalledExactlyOnceWith(
      { name: tag.name, color: expect.stringMatching(/^#[\da-f]{6}$/i) },
      expect.anything(),
    );
    await waitFor(() => expect(apiMocks.addTag).toHaveBeenCalledExactlyOnceWith(201, tag.id, expect.anything()));
    expect(screen.queryByRole("list", { name: "现有单集标签" })).not.toBeInTheDocument();

    await act(async () => finishBinding());
    expect(within(screen.getByRole("list", { name: "现有单集标签" })).getByText(tag.name)).toBeVisible();
    expect(onItemChange).toHaveBeenLastCalledWith(expect.objectContaining({ tags: [tag], notes: "旧备注" }));
    expect(search).toHaveValue("");
    expect(search).toHaveFocus();
    expect(screen.getByRole("button", { name: tag.name, pressed: true })).toBeVisible();
  });

  it("retries attachment from the same picker action without creating a duplicate", async () => {
    const tag = { id: 10, name: "访谈方法", color: "#d7681d" };
    apiMocks.createTag.mockResolvedValueOnce(tag);
    apiMocks.addTag.mockRejectedValueOnce(new Error("离线"));
    renderDetail();
    const search = await openTagSearch();
    fireEvent.change(search, { target: { value: tag.name } });
    fireEvent.keyDown(search, { key: "Enter", isComposing: true });
    expect(apiMocks.createTag).not.toHaveBeenCalled();
    fireEvent.keyDown(search, { key: "Enter" });

    expect(await screen.findByText("添加失败")).toBeVisible();
    expect(search).toHaveValue(tag.name);
    expect(screen.queryByRole("list", { name: "现有单集标签" })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "重试" }));
    expect(await screen.findByRole("button", { name: tag.name, pressed: true })).toBeVisible();
    expect(apiMocks.addTag).toHaveBeenCalledTimes(2);
    expect(apiMocks.addTag).toHaveBeenLastCalledWith(201, tag.id, expect.anything());
    expect(apiMocks.createTag).toHaveBeenCalledTimes(1);
    expect(search).toHaveValue("");
  });

  it("reuses a tag that another page created after the picker loaded", async () => {
    const tag = { id: 10, name: "长期观察", color: "#d7681d" };
    apiMocks.createTag.mockRejectedValueOnce({ isAxiosError: true, response: { status: 409 } });
    renderDetail();
    const search = await openTagSearch();
    apiMocks.listTags.mockResolvedValueOnce([tag]);
    fireEvent.change(search, { target: { value: tag.name } });
    fireEvent.keyDown(search, { key: "Enter" });

    expect(await screen.findByRole("button", { name: tag.name, pressed: true })).toBeVisible();
    expect(apiMocks.listTags).toHaveBeenLastCalledWith(expect.objectContaining({ headers: { "Cache-Control": "no-cache" } }));
    expect(apiMocks.addTag).toHaveBeenCalledExactlyOnceWith(201, tag.id, expect.anything());
  });

  it("keeps the draft available when saving fails", async () => {
    apiMocks.updateNotes.mockRejectedValueOnce(new Error("暂时离线"));
    renderDetail();

    fireEvent.click(screen.getByRole("tab", { name: "笔记" }));
    const edit = await screen.findByRole("button", { name: "编辑单集备注" });
    fireEvent.click(edit);
    const draft = screen.getByRole("textbox", { name: "单集备注" });
    expect(draft).toHaveFocus();
    fireEvent.change(draft, { target: { value: "未保存的新备注" } });
    fireEvent.click(screen.getByRole("button", { name: "保存单集备注" }));
    expect(await screen.findByText("备注保存失败：暂时离线")).toBeVisible();
    expect(draft).toHaveValue("未保存的新备注");
    fireEvent.click(screen.getByRole("button", { name: "取消编辑单集备注" }));
    expect(screen.getByText("旧备注")).toBeVisible();
    expect(screen.getByRole("button", { name: "编辑单集备注" })).toHaveFocus();
  });

  it("shows empty notes and tags with direct access to available tags", async () => {
    apiMocks.getNotes.mockResolvedValue("");
    apiMocks.getTags.mockResolvedValue([]);
    renderDetail();

    fireEvent.click(screen.getByRole("tab", { name: "笔记" }));

    expect(
      await screen.findByRole("region", { name: "单集笔记与标签" }),
    ).toBeVisible();
    expect(screen.queryByText("备注与标签")).not.toBeInTheDocument();
    expect(
      screen.getByText("记下这一集值得留下的想法…"),
    ).toBeVisible();
    expect(screen.getByText("尚未添加标签")).toBeVisible();
    expect(
      screen.getByRole("button", { name: "选择标签" }),
    ).toBeVisible();
  });

  describe("Focus Detail queue switcher", () => {
    const doneItem: ConsumptionItem = { ...item, queue_state: "done" };

    function queueTrigger(queueLabel: string) {
      const context =
        queueLabel === "Done" || queueLabel === "未收集"
          ? "当前状态"
          : "当前队列";
      return screen.getByRole("button", {
        name: `${context} ${queueLabel}，打开切换菜单`,
      });
    }

    function openQueueMenu(queueLabel: string) {
      fireEvent.click(queueTrigger(queueLabel));
      return screen.getByRole("menu", { name: "切换至" });
    }

    function menuTargets(menu: HTMLElement) {
      return Array.from(
        menu.querySelectorAll<HTMLElement>('[role="menuitem"]'),
      ).map((entry) => entry.textContent);
    }

    it("shows Done inline and reprocesses into an action queue with a single click", async () => {
      const onMove = vi
        .fn<OnMove>()
        .mockResolvedValue({ ...doneItem, queue_state: "focus" });
      const onItemChange = vi.fn<OnItemChange>();
      renderDetail({ item: doneItem, onMove, onItemChange });

      expect(queueTrigger("Done")).toHaveAttribute("aria-haspopup", "menu");
      const menu = openQueueMenu("Done");
      expect(queueTrigger("Done")).toHaveAttribute("aria-expanded", "true");
      expect(menuTargets(menu)).toEqual(["Inbox", "Focus", "Someday"]);
      expect(
        within(menu).queryByRole("menuitem", { name: "标记完成" }),
      ).not.toBeInTheDocument();

      fireEvent.click(within(menu).getByRole("menuitem", { name: "Focus" }));
      expect(onMove).toHaveBeenCalledTimes(1);
      expect(onMove).toHaveBeenCalledWith(doneItem, "focus");
      await waitFor(() =>
        expect(onItemChange).toHaveBeenCalledWith(
          expect.objectContaining({ queue_state: "focus" }),
        ),
      );
      expect(
        screen.queryByRole("menu", { name: "切换至" }),
      ).not.toBeInTheDocument();
    });

    it("keeps an unassigned item safe without changing its available commands", async () => {
      const unassignedItem: ConsumptionItem = { ...item, queue_state: null };
      const onMove = vi
        .fn<OnMove>()
        .mockResolvedValue({ ...unassignedItem, queue_state: "focus" });
      renderDetail({ item: unassignedItem, onMove });

      expect(queueTrigger("未收集")).toHaveTextContent("未收集");
      const menu = openQueueMenu("未收集");
      expect(menuTargets(menu)).toEqual([
        "Inbox",
        "Focus",
        "Someday",
        "标记完成",
      ]);
      expect(menu.querySelector('[role="separator"]')).not.toBeNull();

      fireEvent.click(within(menu).getByRole("menuitem", { name: "Focus" }));
      await waitFor(() =>
        expect(onMove).toHaveBeenCalledWith(unassignedItem, "focus"),
      );
    });

    it("lists the other action queues and keeps 标记完成 as a separated command", async () => {
      const onMove = vi.fn<OnMove>().mockResolvedValue(item);
      renderDetail({ item: { ...item, queue_state: "inbox" }, onMove });

      const menu = openQueueMenu("Inbox");
      expect(menuTargets(menu)).toEqual(["Focus", "Someday", "标记完成"]);
      expect(menu.querySelector('[role="separator"]')).not.toBeNull();
      expect(
        within(menu).queryByRole("menuitem", { name: "Inbox" }),
      ).not.toBeInTheDocument();

      fireEvent.click(within(menu).getByRole("menuitem", { name: "Someday" }));
      await waitFor(() =>
        expect(onMove).toHaveBeenCalledWith(
          expect.objectContaining({ queue_state: "inbox" }),
          "someday",
        ),
      );
      expect(
        screen.queryByRole("menu", { name: "切换至" }),
      ).not.toBeInTheDocument();
      expect(onMove).toHaveBeenCalledTimes(1);
    });

    it("keeps the confirmed queue visible after a failed move so it can be retried", async () => {
      const onMove = vi.fn<OnMove>().mockResolvedValue(undefined);
      renderDetail({ onMove });

      const menu = openQueueMenu("Focus");
      fireEvent.click(within(menu).getByRole("menuitem", { name: "Someday" }));
      await waitFor(() => expect(onMove).toHaveBeenCalledTimes(1));

      expect(queueTrigger("Focus")).toBeVisible();
      await waitFor(() =>
        expect(
          screen.queryByRole("menu", { name: "切换至" }),
        ).not.toBeInTheDocument(),
      );
      const retryMenu = openQueueMenu("Focus");
      expect(
        within(retryMenu).getByRole("menuitem", { name: "Someday" }),
      ).toBeEnabled();
    });

    it("keeps pending feedback visible and closes only after success", async () => {
      let resolveMove!: (item: ConsumptionItem) => void;
      const onMove = vi.fn<OnMove>().mockReturnValue(
        new Promise<ConsumptionItem>((resolve) => {
          resolveMove = resolve;
        }),
      );
      renderDetail({ onMove });

      const menu = openQueueMenu("Focus");
      fireEvent.click(within(menu).getByRole("menuitem", { name: "Someday" }));

      expect(screen.getByRole("menu", { name: "切换至" })).toBeVisible();
      expect(within(menu).getByRole("status")).toHaveTextContent(
        "正在保存队列…",
      );
      for (const target of menuTargets(menu)) {
        expect(
          within(menu).getByRole("menuitem", { name: target ?? "" }),
        ).toBeDisabled();
      }
      expect(queueTrigger("Focus")).toHaveAttribute("aria-disabled", "true");

      await act(async () => {
        resolveMove({ ...item, queue_state: "someday" });
      });
      await waitFor(() =>
        expect(
          screen.queryByRole("menu", { name: "切换至" }),
        ).not.toBeInTheDocument(),
      );
    });

    it("blocks duplicate submissions while a queue save is in flight", () => {
      render(
        <ConsumptionDetailPanel
          item={item}
          isQueueBusy
          onClose={vi.fn()}
          onItemChange={vi.fn()}
          onMove={vi.fn<OnMove>().mockResolvedValue(item)}
        />,
      );

      const trigger = screen.getByRole("button", {
        name: "当前队列 Focus，正在保存队列",
      });
      expect(trigger).toHaveAttribute("aria-disabled", "true");
      expect(trigger).toHaveTextContent("Focus · 保存中…");
      fireEvent.click(trigger);
      expect(
        screen.queryByRole("menu", { name: "切换至" }),
      ).not.toBeInTheDocument();
    });

    it("opens, traverses, and activates with Enter and Space", async () => {
      const user = userEvent.setup();
      const onMove = vi.fn<OnMove>().mockResolvedValue(item);
      renderDetail({ onMove });

      const trigger = queueTrigger("Focus");
      trigger.focus();
      await user.keyboard("{Enter}");
      const menu = screen.getByRole("menu", { name: "切换至" });
      const targets = within(menu).getAllByRole("menuitem");
      expect(targets[0]).toHaveFocus();

      fireEvent.keyDown(menu, { key: "ArrowDown" });
      expect(targets[1]).toHaveFocus();
      fireEvent.keyDown(menu, { key: "End" });
      expect(targets[2]).toHaveFocus();
      fireEvent.keyDown(menu, { key: "Home" });
      expect(targets[0]).toHaveFocus();
      fireEvent.keyDown(menu, { key: "ArrowUp" });
      expect(targets[2]).toHaveFocus();

      await user.keyboard("{Enter}");
      await waitFor(() => expect(onMove).toHaveBeenCalledTimes(1));
      await waitFor(() =>
        expect(
          screen.queryByRole("menu", { name: "切换至" }),
        ).not.toBeInTheDocument(),
      );

      trigger.focus();
      await user.keyboard(" ");
      const spaceMenu = screen.getByRole("menu", { name: "切换至" });
      expect(within(spaceMenu).getAllByRole("menuitem")[0]).toHaveFocus();
      await user.keyboard(" ");
      await waitFor(() => expect(onMove).toHaveBeenCalledTimes(2));
      await waitFor(() =>
        expect(
          screen.queryByRole("menu", { name: "切换至" }),
        ).not.toBeInTheDocument(),
      );
    });

    it("dismisses the queue menu and preserves keyboard focus order", async () => {
      const user = userEvent.setup();
      renderDetail();
      const trigger = queueTrigger("Focus");

      // Escape closes and restores focus to the trigger.
      const reopened = openQueueMenu("Focus");
      fireEvent.keyDown(reopened, { key: "Escape" });
      expect(
        screen.queryByRole("menu", { name: "切换至" }),
      ).not.toBeInTheDocument();
      expect(trigger).toHaveFocus();

      // A press outside the menu also closes it.
      openQueueMenu("Focus");
      fireEvent.pointerDown(document.body);
      expect(
        screen.queryByRole("menu", { name: "切换至" }),
      ).not.toBeInTheDocument();

      // Tab dismisses the popup once focus leaves its trigger/menu pair.
      trigger.focus();
      await user.keyboard("{Enter}");
      const tabMenu = screen.getByRole("menu", { name: "切换至" });
      const tabTargets = within(tabMenu).getAllByRole("menuitem");
      expect(tabTargets[0]).toHaveFocus();
      for (const target of tabTargets.slice(1)) {
        await user.tab();
        expect(target).toHaveFocus();
        expect(tabMenu).toBeInTheDocument();
      }
      await user.tab();
      expect(
        screen.queryByRole("menu", { name: "切换至" }),
      ).not.toBeInTheDocument();
      expect(screen.getByRole("button", { name: "单集助手" })).toHaveFocus();
      await user.tab();
      expect(screen.getByRole("link", { name: "安全链接" })).toHaveFocus();

      // Shift+Tab can return to the trigger, then closes on leaving the pair.
      trigger.focus();
      await user.keyboard("{Enter}");
      await user.tab({ shift: true });
      expect(trigger).toHaveFocus();
      expect(screen.getByRole("menu", { name: "切换至" })).toBeInTheDocument();
      await user.tab({ shift: true });
      expect(
        screen.queryByRole("menu", { name: "切换至" }),
      ).not.toBeInTheDocument();
      expect(screen.getByRole("link", { name: "原节目网页" })).toHaveFocus();
    });
  });

  describe("transcript artifact switcher flow", () => {
    const focusRun: ProcessingRun = {
      id: 301,
      episode_id: item.episode_id,
      pipeline_version: "focus-processing-v2",
      trigger_source: "manual",
      status: "completed",
      current_step: "",
      attempt_count: 1,
      max_attempts: 3,
      error_retryable: false,
      created_at: "2026-09-05T10:00:00Z",
      updated_at: "2026-09-05T10:05:00Z",
    };

    const nativeArtifact: EpisodeArtifactSet = {
      id: 301,
      run_id: focusRun.id,
      episode_id: item.episode_id,
      pipeline_version: focusRun.pipeline_version,
      manifest_path: "manifest.json",
      manifest_sha256: "a".repeat(64),
      minutes_summary_sha256: "b".repeat(64),
      transcript_sha256: "c".repeat(64),
      notes_sha256: "",
      capabilities: {
        minutes_summary: true,
        transcript: true,
        structured_timeline: true,
        matching_audio: true,
        legacy_episode_notes: false,
      },
      is_current: true,
      created_at: "2026-09-05T10:05:00Z",
    };

    const visualMinutesContent: ArtifactContent = {
      kind: "minutes_summary",
      content: "# 纪要\n\n正文锚点",
      sha256: nativeArtifact.minutes_summary_sha256 ?? "",
      media_available: false,
      whiteboard: {
        media_id: "whiteboard",
        media_type: "image/png",
        width: 320,
        height: 180,
        sha256: "d".repeat(64),
        alt: "总结画板",
      },
      visual_items: [
        {
          type: "whiteboard",
          media_id: "whiteboard",
          media_type: "image/png",
          width: 320,
          height: 180,
          sha256: "d".repeat(64),
          alt: "总结画板",
        },
        {
          type: "image",
          media_id: "image-1",
          media_type: "image/png",
          width: 240,
          height: 135,
          sha256: "e".repeat(64),
          alt: "正文插图",
        },
      ],
      inline_images: [
        {
          media_id: "image-1",
          section: "body",
          anchor_text: "正文锚点",
          anchor_occurrence: 1,
        },
      ],
    };

    const plainMinutesContent: ArtifactContent = {
      kind: "minutes_summary",
      content: "# 纪要\n\n正文锚点",
      sha256: nativeArtifact.minutes_summary_sha256 ?? "",
      media_available: false,
      visual_items: [
        {
          type: "image",
          media_id: "image-1",
          media_type: "image/png",
          width: 240,
          height: 135,
          sha256: "e".repeat(64),
          alt: "正文插图",
        },
      ],
      inline_images: [
        { media_id: "image-1", anchor_text: "正文锚点", anchor_occurrence: 1 },
      ],
    };

    const transcriptContent: ArtifactContent = {
      kind: "transcript",
      content: "# 妙记逐字稿",
      sha256: nativeArtifact.transcript_sha256,
      media_available: true,
      segments: [
        { order: 1, speaker: "主持人", start_ms: 0, text: "逐字稿正文" },
      ],
    };

    function mockTranscriptFlow(
      currentArtifact: EpisodeArtifactSet = nativeArtifact,
      run: ProcessingRun = focusRun,
      minutes: ArtifactContent = visualMinutesContent,
    ) {
      apiMocks.listEpisodeRuns.mockResolvedValue([run]);
      apiMocks.getRun.mockResolvedValue({
        run,
        current_artifact: currentArtifact,
        deliveries: [],
      });
      apiMocks.getArtifactContent.mockImplementation(
        (_artifactSetId: number, kind: string) =>
          Promise.resolve(kind === "transcript" ? transcriptContent : minutes),
      );
    }

    it("keeps the list address intact when transcript data finishes after leaving", async () => {
      window.history.replaceState({}, "", "/episodes/201?tab=transcript");
      mockTranscriptFlow();
      let resolveRuns!: (runs: ProcessingRun[]) => void;
      apiMocks.listEpisodeRuns.mockImplementation(() => new Promise((resolve) => { resolveRuns = resolve; }));
      const props = {
        item,
        isQueueBusy: false,
        onClose: vi.fn(),
        onItemChange: vi.fn(),
        onMove: vi.fn(),
        routeState: parseEpisodeRoute("/episodes/201?tab=transcript"),
      };
      const view = render(<ConsumptionDetailPanel {...props} />);
      await waitFor(() => expect(apiMocks.listEpisodeRuns).toHaveBeenCalled());
      window.history.replaceState({}, "", "/discovery?filter=unread");
      view.rerender(<ConsumptionDetailPanel {...props} leaving />);
      await act(async () => { resolveRuns([focusRun]); });
      await waitFor(() => expect(apiMocks.getRun).toHaveBeenCalled());
      await waitFor(() => expect(apiMocks.getArtifactContent).toHaveBeenCalled());
      await act(async () => { await new Promise((resolve) => setTimeout(resolve, 20)); });
      expect(window.location.pathname + window.location.search).toBe("/discovery?filter=unread");
    });

    async function openTranscriptArea() {
      const dialog = screen.getByRole("main", { name: item.episode_title });
      fireEvent.click(await within(dialog).findByRole("tab", { name: "转写" }));
      return dialog;
    }

    it.each([1280, 390])(
      "keeps the switcher subordinate to the main tabs with stable content ownership at %ipx",
      async (viewportWidth) => {
        const previousWidth = window.innerWidth;
        Object.defineProperty(window, "innerWidth", {
          configurable: true,
          value: viewportWidth,
        });
        window.dispatchEvent(new Event("resize"));
        mockTranscriptFlow();
        const view = render(
          <ConsumptionDetailPanel
            item={item}
            isQueueBusy={false}
            onClose={vi.fn()}
            onItemChange={vi.fn()}
            onMove={vi.fn()}
          />,
        );

        try {
          const dialog = await openTranscriptArea();

          const mainTablist = within(dialog).getByRole("tablist", {
            name: "单集详情内容",
          });
          const subTablist = within(dialog).getByRole("tablist", {
            name: "转写产物",
          });
          expect(within(mainTablist).getByRole("tab", { name: "转写" })).toBeVisible();
          expect(await within(dialog).findByText("飞书智能纪要")).toBeVisible();
          expect(within(dialog).queryByText("上一成功版本")).not.toBeInTheDocument();

          const subTabs = within(subTablist).getAllByRole("tab");
          expect(subTabs.map((tab) => tab.textContent)).toEqual([
            "总结",
            "纪要",
            "逐字稿",
          ]);
          const summaryTab = subTabs[0];
          await waitFor(() =>
            expect(summaryTab).toHaveAttribute("aria-selected", "true"),
          );
          expect(
            await within(dialog).findByRole("img", { name: "总结画板" }),
          ).toBeVisible();
          expect(
            within(dialog).queryByRole("img", { name: "正文插图" }),
          ).not.toBeInTheDocument();

          fireEvent.click(within(dialog).getByRole("tab", { name: "纪要" }));
          expect(
            await within(dialog).findByRole("img", { name: "正文插图" }),
          ).toBeVisible();
          expect(within(dialog).getByText("正文锚点")).toBeVisible();
          expect(
            within(dialog).queryByRole("img", { name: "总结画板" }),
          ).not.toBeInTheDocument();

          fireEvent.click(within(dialog).getByRole("tab", { name: "逐字稿" }));
          // Normal completion is quiet: the tab names the product, the armed
          // player expresses audio availability, and the body leads.
          expect(
            await within(dialog).findByText("逐字稿正文"),
          ).toBeVisible();
          expect(
            within(dialog).queryByText(/逐字稿 · \d+ 段/),
          ).not.toBeInTheDocument();
          expect(
            within(dialog).queryByText("音频可用"),
          ).not.toBeInTheDocument();
          expect(
            within(dialog).getByRole("button", { name: "播放音频" }),
          ).toBeEnabled();
          expect(
            within(dialog).queryByText(/暂时显示上一成功内容/),
          ).not.toBeInTheDocument();

          // The toolbar keeps logs collapsed until requested.
          const toggle = within(dialog).getByRole("button", {name: "运行日志"});
          expect(toggle).toHaveAttribute("aria-expanded", "false");
          expectBefore(toggle, within(dialog).getByText("逐字稿正文"));
          fireEvent.click(toggle);
          const diagnostics = within(dialog).getByRole("region", {name: "运行日志"});
          expect(within(diagnostics).getByRole("list")).toBeVisible();
        } finally {
          view.unmount();
          Object.defineProperty(window, "innerWidth", {
            configurable: true,
            value: previousWidth,
          });
          window.dispatchEvent(new Event("resize"));
        }
      },
    );

    it("marks updating products, keeps the previous version readable, and never auto-switches after user selection", async () => {
      const updatingRun: ProcessingRun = {
        ...focusRun,
        id: 311,
        status: "waiting_external",
        current_step: "transcription",
      };
      const nextRun: ProcessingRun = { ...focusRun, id: 312 };
      const nextArtifact: EpisodeArtifactSet = {
        ...nativeArtifact,
        id: 312,
        run_id: nextRun.id,
        created_at: "2026-09-05T11:05:00Z",
      };
      const nextMinutes: ArtifactContent = {
        ...visualMinutesContent,
        content: "# 新版纪要\n\n新版正文锚点",
      };
      const nextTranscript: ArtifactContent = {
        ...transcriptContent,
        segments: [
          { order: 1, speaker: "主持人", start_ms: 0, text: "新版逐字稿正文" },
        ],
      };
      apiMocks.listEpisodeRuns.mockResolvedValue([updatingRun]);
      apiMocks.getRun
        .mockResolvedValueOnce({
          run: updatingRun,
          current_artifact: nativeArtifact,
          deliveries: [],
        })
        .mockResolvedValue({
          run: nextRun,
          current_artifact: nextArtifact,
          deliveries: [],
        });
      apiMocks.getArtifactContent.mockImplementation(
        (_artifactSetId: number, kind: string) => {
          const isNew = _artifactSetId === nextArtifact.id;
          return Promise.resolve(
            kind === "transcript"
              ? isNew
                ? nextTranscript
                : transcriptContent
              : isNew
                ? nextMinutes
                : visualMinutesContent,
          );
        },
      );
      vi.useFakeTimers({ toFake: ["setInterval", "clearInterval"] });
      try {
        renderDetail();
        const dialog = await openTranscriptArea();

        fireEvent.click(await within(dialog).findByRole("tab", { name: "纪要" }));
        const minutesTab = within(dialog).getByRole("tab", { name: "纪要" });
        expect(await within(dialog).findByText("正文锚点")).toBeVisible();
        expect(
          within(dialog).getByText("正在更新"),
        ).toBeVisible();
        expect(minutesTab.querySelector('[data-state="working"]')).toBeNull();
        expect(
          within(dialog).getByText("纪要，正在更新"),
        ).toBeVisible();

        fireEvent.click(within(dialog).getByRole("tab", { name: "逐字稿" }));
        expect(await within(dialog).findByText("逐字稿正文")).toBeVisible();

        await act(async () => {
          await vi.advanceTimersByTimeAsync(4000);
        });
        expect(within(dialog).getByText("新版逐字稿正文")).toBeVisible();
        expect(
          within(dialog).getByRole("tab", { name: "逐字稿" }),
        ).toHaveAttribute("aria-selected", "true");
        expect(
          within(dialog).queryByText("正在更新"),
        ).not.toBeInTheDocument();
        expect(within(dialog).getByText("纪要，已可用")).toBeVisible();
        await waitFor(() =>
          expect(
            within(dialog).getByRole("status", { name: "转写产物状态" }),
          ).toHaveTextContent("逐字稿，已可用"),
        );
      } finally {
        vi.useRealTimers();
      }
    });

    it("keeps expected products visible with stable processing states on a first run", async () => {
      const queuedRun: ProcessingRun = {
        ...focusRun,
        id: 321,
        status: "queued",
        current_step: "transcription",
      };
      apiMocks.getRun.mockResolvedValue({ run: queuedRun, deliveries: [] });
      apiMocks.startProcessing.mockResolvedValue({
        run: queuedRun,
        reused_active: false,
        reused_successful: false,
        preparing_audio: false,
      });
      renderDetail();

      // Opening the transcript tab never starts processing by itself.
      const dialog = await openTranscriptArea();
      expect(
        await within(dialog).findByText("尚未转写"),
      ).toBeVisible();
      fireEvent.click(
        within(dialog).getByRole("button", { name: "转写" }),
      );
      await waitFor(() =>
        expect(apiMocks.startProcessing).toHaveBeenCalledWith(item.episode_id),
      );
      const subTablist = await within(dialog).findByRole("tablist", {
        name: "转写产物",
      });
      const subTabs = within(subTablist).getAllByRole("tab");
      expect(subTabs.map((tab) => tab.textContent)).toEqual([
        "总结",
        "纪要",
        "逐字稿",
      ]);
      for (const tab of subTabs) {
        expect(tab.querySelector('[data-state="working"]')).toBeNull();
      }
      expect(
        within(dialog).getByText("总结，生成中"),
      ).toBeVisible();
      expect(
        within(dialog).queryByText("正在读取纪要…"),
      ).not.toBeInTheDocument();

      for (const tab of subTabs) {
        fireEvent.click(tab);
        expect(within(dialog).getByText("转写已排队")).toBeVisible();
      }
    });

    it("isolates a read failure to its own view and keeps the existing retry", async () => {
      let transcriptReads = 0;
      mockTranscriptFlow();
      apiMocks.getArtifactContent.mockImplementation(
        (_artifactSetId: number, kind: string) => {
          if (kind === "transcript") {
            transcriptReads += 1;
            return transcriptReads === 1
              ? Promise.reject(new Error("逐字稿暂时打不开"))
              : Promise.resolve(transcriptContent);
          }
          return Promise.resolve(visualMinutesContent);
        },
      );
      renderDetail();
      const dialog = await openTranscriptArea();

      fireEvent.click(await within(dialog).findByRole("tab", { name: "纪要" }));
      expect(await within(dialog).findByText("正文锚点")).toBeVisible();
      fireEvent.click(within(dialog).getByRole("tab", { name: "逐字稿" }));
      expect(
        await within(dialog).findByText("暂时无法读取逐字稿，请重试。"),
      ).toBeVisible();
      expect(
        within(dialog).getByRole("button", { name: "重试读取逐字稿" }),
      ).toBeEnabled();
      expect(
        within(dialog).getByText("逐字稿，读取失败", {
          selector: '[id^="processing-artifact-tab-state-"]',
        }),
      ).toBeVisible();
      expect(
        within(dialog).getByRole("status", { name: "转写产物状态" }),
      ).toHaveTextContent("逐字稿，读取失败");

      fireEvent.click(
        within(dialog).getByRole("button", { name: "重试读取逐字稿" }),
      );
      expect(await within(dialog).findByText("逐字稿正文")).toBeVisible();
      expect(
        within(dialog).queryByText("暂时无法读取逐字稿，请重试。"),
      ).not.toBeInTheDocument();

      fireEvent.click(within(dialog).getByRole("tab", { name: "纪要" }));
      expect(await within(dialog).findByText("正文锚点")).toBeVisible();
    });

    it("keeps the summary entry during slow reads and hides it only after confirming no managed visuals", async () => {
      mockTranscriptFlow();
      let resolveMinutes!: (content: ArtifactContent) => void;
      apiMocks.getArtifactContent.mockImplementation(
        (_artifactSetId: number, kind: string) =>
          kind === "transcript"
            ? Promise.resolve(transcriptContent)
            : new Promise<ArtifactContent>((resolve) => {
                resolveMinutes = resolve;
              }),
      );
      renderDetail();
      const dialog = await openTranscriptArea();

      const summaryTab = await within(dialog).findByRole("tab", {
        name: "总结",
      });
      expect(within(dialog).getByText("正在读取纪要…")).toBeVisible();
      fireEvent.click(summaryTab);
      expect(
        within(dialog).getByRole("tabpanel", { name: "总结" }),
      ).toBeVisible();

      await act(async () => {
        resolveMinutes(plainMinutesContent);
      });
      expect(
        await within(dialog).findByText(
          "本版本没有受管画板或图片，视觉总结不存在，已切换到纪要。",
        ),
      ).toBeVisible();
      expect(
        within(dialog).queryByRole("tab", { name: "总结" }),
      ).not.toBeInTheDocument();
      expect(
        within(dialog).getByRole("tab", { name: "纪要" }),
      ).toHaveAttribute("aria-selected", "true");
      expect(
        await within(dialog).findByRole("img", { name: "正文插图" }),
      ).toBeVisible();
    });

    it("keeps every visible state reachable by keyboard", async () => {
      mockTranscriptFlow();
      renderDetail();
      const dialog = await openTranscriptArea();

      const summaryTab = await within(dialog).findByRole("tab", {
        name: "总结",
      });
      await within(dialog).findByRole("img", { name: "总结画板" });
      const minutesTab = within(dialog).getByRole("tab", { name: "纪要" });
      const transcriptTab = within(dialog).getByRole("tab", {
        name: "逐字稿",
      });

      summaryTab.focus();
      fireEvent.keyDown(summaryTab, { key: "ArrowRight" });
      expect(minutesTab).toHaveFocus();
      expect(minutesTab).toHaveAttribute("aria-selected", "true");
      fireEvent.keyDown(minutesTab, { key: "ArrowLeft" });
      expect(summaryTab).toHaveFocus();
      fireEvent.keyDown(summaryTab, { key: "End" });
      expect(transcriptTab).toHaveFocus();
      expect(transcriptTab).toHaveAttribute("aria-selected", "true");
      fireEvent.keyDown(transcriptTab, { key: "Home" });
      expect(summaryTab).toHaveFocus();
      expect(summaryTab).toHaveAttribute("tabindex", "0");
      expect(minutesTab).toHaveAttribute("tabindex", "-1");
      expect(transcriptTab).toHaveAttribute("tabindex", "-1");
    });

    it("keeps completed products quiet: plain tab, no 查看转写, direct reading", async () => {
      mockTranscriptFlow();
      renderDetail();
      const dialog = await openTranscriptArea();

      // Completed work keeps the tab plain — no success badge, no duplicated
      // “查看转写” entry — and the products read directly.
      expect(within(dialog).getByRole("tab", { name: "转写" })).toBeVisible();
      expect(
        screen.queryByRole("button", { name: "查看转写" }),
      ).not.toBeInTheDocument();
      expect(
        await within(dialog).findByText("飞书智能纪要"),
      ).toBeVisible();
      // Opening an already-completed episode never announces completion.
      expect(screen.queryByText("转写已完成")).not.toBeInTheDocument();

      const subTablist = await within(dialog).findByRole("tablist", {
        name: "转写产物",
      });
      fireEvent.click(within(subTablist).getByRole("tab", { name: "逐字稿" }));
      expect(await within(dialog).findByText("逐字稿正文")).toBeVisible();
      expect(
        screen.queryByRole("button", { name: "查看转写" }),
      ).not.toBeInTheDocument();
    });

    it("keeps the compact chapter entry keyboard-expandable and positions text without audio", async () => {
      mockTranscriptFlow();
      const chapterTranscript: ArtifactContent = {
        ...transcriptContent,
        media_available: false,
        chapters: [
          { order: 1, start_ms: 0, title: "开场章节", summary: "引入话题" },
          {
            order: 2,
            start_ms: 30_000,
            title: "中段章节",
            summary: "深入讨论",
          },
        ],
        segments: [
          { order: 1, speaker: "主持人", start_ms: 0, text: "开场正文" },
          { order: 2, speaker: "嘉宾", start_ms: 30_000, text: "中段正文" },
          { order: 3, speaker: "主持人", start_ms: 60_000, text: "尾段正文" },
        ],
      };
      apiMocks.getArtifactContent.mockImplementation(
        (_artifactSetId: number, kind: string) =>
          Promise.resolve(
            kind === "transcript" ? chapterTranscript : visualMinutesContent,
          ),
      );
      renderDetail();
      const dialog = await openTranscriptArea();
      fireEvent.click(within(dialog).getByRole("tab", { name: "逐字稿" }));

      // The entry reads as “章节 N”, stays collapsed by default, and speaker
      // names stay visible as the authoritative identity.
      const chapterNav = await within(dialog).findByText("章节 2", {
        selector: "summary",
      });
      const chapterDetails = chapterNav.closest("details");
      expect(chapterDetails).not.toBeNull();
      expect(chapterDetails).not.toHaveAttribute("open");
      expect(within(dialog).getByText("嘉宾")).toBeVisible();
      expect(within(dialog).getAllByText("主持人").length).toBeGreaterThan(1);

      chapterNav.focus();
      expect(chapterNav).toHaveFocus();
      fireEvent.click(chapterNav);
      expect(chapterDetails).toHaveAttribute("open");

      // Selecting a chapter still positions the text when audio is missing,
      // and the unavailable-audio state explains why the player is idle.
      fireEvent.click(
        within(chapterDetails!).getByRole("button", {
          name: /00:30\s+中段章节/,
        }),
      );
      expect(
        within(dialog).getByText("中段正文").closest("[aria-current='true']"),
      ).toBeTruthy();
      expect(
        within(dialog).getByText("音频不可用，逐字稿仍可阅读。"),
      ).toBeVisible();
      expect(within(dialog).getByText("尾段正文")).toBeVisible();
    });

    it("keeps failure guidance next to the artifact while run details stay in the tail footer", async () => {
      const failedRun: ProcessingRun = {
        ...focusRun,
        id: 331,
        status: "failed",
        current_step: "transcription",
        error_code: "TRANSCRIPTION_FAILED",
        error_message: "飞书妙记转写失败",
      };
      apiMocks.listEpisodeRuns.mockResolvedValue([failedRun]);
      apiMocks.getRun.mockResolvedValue({
        run: failedRun,
        current_artifact: nativeArtifact,
        deliveries: [],
        action_suggestion: "可从页面顶部重试。",
      });
      apiMocks.getArtifactContent.mockImplementation(
        (_artifactSetId: number, kind: string) =>
          Promise.resolve(
            kind === "transcript" ? transcriptContent : visualMinutesContent,
          ),
      );
      renderDetail();
      const dialog = await openTranscriptArea();

      // The fixed tab carries a restrained failure marker with an accessible
      // status name — never a success badge.
      expect(
        within(dialog).getByRole("tab", { name: "转写，转写失败" }),
      ).toBeVisible();

      // The failure reason sits with the still-readable previous version and
      // is never displaced into the collapsed diagnostics footer.
      const failureNotice = within(dialog)
        .getAllByText("可从页面顶部重试。")
        .find((node) => !node.closest('[aria-label="运行日志"]'))!;
      fireEvent.click(within(dialog).getByRole("tab", { name: "纪要" }));
      const bodyAnchor = await within(dialog).findByText("正文锚点");
      expectBefore(failureNotice, bodyAnchor);
      const diagnostics = within(dialog).getByRole("region", {name: "运行日志"});
      expectBefore(diagnostics, bodyAnchor);
      expect(within(dialog).getByRole("button", {name: "运行日志"})).toHaveAttribute("aria-expanded", "true");
    });

    it.each(["自动关闭", "手动关闭"])("announces an observed completion once with %s", async (dismissal) => {
      vi.useFakeTimers();
      try {
        const activeRun: ProcessingRun = {
          ...focusRun,
          id: 351,
          status: "waiting_external",
          current_step: "transcription",
        };
        apiMocks.listEpisodeRuns.mockResolvedValue([activeRun]);
        apiMocks.getRun
          .mockResolvedValueOnce({
            run: activeRun,
            current_artifact: nativeArtifact,
            deliveries: [],
          })
          .mockResolvedValue({
            run: focusRun,
            current_artifact: nativeArtifact,
            deliveries: [],
          });
        renderDetail();

        await act(async () => {
          await Promise.resolve();
          await Promise.resolve();
          await Promise.resolve();
          await Promise.resolve();
        });

        const dialog = screen.getByRole("main", { name: item.episode_title });
        expect(
          within(dialog).getByRole("tab", { name: "转写，等待妙记" }),
        ).toBeVisible();
        expect(screen.queryByText("转写已完成")).not.toBeInTheDocument();

        // The background handoff completes; the reading tab never moves.
        await act(async () => {
          await vi.advanceTimersByTimeAsync(4000);
        });
        const notice = screen.getByRole("complementary", { name: "完成提示" });
        expect(notice).toHaveTextContent("转写已完成");
        expect(within(notice).getByRole("status", { name: `${item.episode_title} 转写已完成` })).toBeVisible();
        expect(dialog).not.toContainElement(notice);
        expect(
          within(dialog).getByRole("tab", { name: "Show Notes" }),
        ).toHaveAttribute("aria-selected", "true");
        expect(
          within(dialog).getByRole("tab", { name: "转写" }),
        ).toBeVisible();

        if (dismissal === "手动关闭") {
          fireEvent.click(
            within(notice).getByRole("button", { name: `关闭转写完成提示 ${item.episode_title}` }),
          );
        } else {
          await act(async () => {
            await vi.advanceTimersByTimeAsync(4999);
          });
          expect(notice).toBeVisible();
          await act(async () => {
            await vi.advanceTimersByTimeAsync(1);
          });
        }
        expect(notice).not.toBeInTheDocument();

        // Later polls and tab switches never repeat the announcement.
        await act(async () => {
          await vi.advanceTimersByTimeAsync(12000);
        });
        fireEvent.click(within(dialog).getByRole("tab", { name: "笔记" }));
        fireEvent.click(within(dialog).getByRole("tab", { name: "转写" }));
        expect(screen.queryByText("转写已完成")).not.toBeInTheDocument();
      } finally {
        vi.useRealTimers();
      }
    });
  });
});

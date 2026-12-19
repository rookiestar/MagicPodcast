import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import {
  CONSUMPTION_QUEUES,
  type ConsumptionItem,
  type ConsumptionQueue,
  type ConsumptionQueuePayload,
} from "@/types/consumption";
import {
  render,
  apiMocks,
  dndMocks,
  dragMedia,
  inboxItem,
  mixedShowNotesDocument,
  mixedShowNotesItem,
  emptySummary,
  queuePayload,
  queueSection,
  setDragMediaMatches,
  mockSingleFocusItem,
  dragEvent,
  resetMocks,
} from "./fixtures/InboxPageClient";
import InboxPageClient from "../InboxPageClient";

describe("InboxPageClient", () => {
  beforeEach(resetMocks);

  it("filters all four queues by transcript availability and keeps matches visible after a move", async () => {
    dragMedia.matches = true;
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
    dragMedia.matches = true;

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
    dragMedia.matches = true;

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
    dragMedia.matches = true;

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
    dragMedia.matches = true;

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
    dragMedia.matches = true;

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
    dragMedia.matches = true;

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
    dragMedia.matches = true;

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
    dragMedia.matches = true;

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

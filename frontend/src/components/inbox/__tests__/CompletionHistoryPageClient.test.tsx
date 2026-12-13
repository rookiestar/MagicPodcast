import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { navigate } from "@/lib/navigation";
import CompletionHistoryPageClient from "../CompletionHistoryPageClient";
import type {
  ConsumptionErrorDetails,
  CompletionHistoryItem,
  CompletionHistoryPayload,
  ConsumptionQueue,
} from "@/types/consumption";

const apiMocks = vi.hoisted(() => ({
  listCompletionHistory: vi.fn(),
  setQueue: vi.fn(),
  getConsumptionErrorDetails: vi.fn((error: unknown): ConsumptionErrorDetails => ({
    message: error instanceof Error ? error.message : "请求失败",
    code: undefined as string | undefined,
    currentCount: undefined as number | undefined,
    focusLimit: undefined as number | undefined,
  })),
  requiresFocusConfirmation: vi.fn(() => false),
}));

vi.mock("@/components/layout/PageLayout", () => ({
  default: ({ children }: { children: React.ReactNode }) => (
    <div>{children}</div>
  ),
}));

vi.mock("@/lib/imageOptimization", () => ({
  getOptimizedImageUrl: vi.fn(() => ""),
}));

vi.mock("@/lib/api/consumption", () => ({
  consumptionApi: {
    listCompletionHistory: apiMocks.listCompletionHistory,
    setQueue: apiMocks.setQueue,
  },
  getConsumptionErrorDetails: apiMocks.getConsumptionErrorDetails,
  requiresFocusConfirmation: apiMocks.requiresFocusConfirmation,
}));

const completedAt = "2026-08-23T08:30:00Z";

function historyItem(
  episodeId: number,
  status: CompletionHistoryItem["current_status"],
  title = `历史单集 ${episodeId}`,
): CompletionHistoryItem {
  return {
    episode_id: episodeId,
    podcast_id: 10,
    podcast_title: "历史节目",
    podcast_cover_url: "",
    episode_title: title,
    episode_no: String(episodeId),
    image_url: "",
    completed_at: completedAt,
    current_status: status,
  };
}

function payload(
  items: CompletionHistoryItem[],
  overrides: Partial<CompletionHistoryPayload> = {},
): CompletionHistoryPayload {
  return {
    items,
    total_count: items.length,
    match_count: items.length,
    has_more: false,
    search_query: "",
    ...overrides,
  };
}

function historyRow(title: string) {
  return screen.getByRole("heading", { name: title }).closest("article") as HTMLElement;
}

function openReprocessMenu(rowTitle: string) {
  fireEvent.click(
    within(historyRow(rowTitle)).getByRole("button", {
      name: `《${rowTitle}》的更多操作`,
    }),
  );
  return screen.getByRole("menu", { name: `重新处理《${rowTitle}》` });
}

describe("CompletionHistoryPageClient", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    window.history.replaceState({}, "", "/inbox/history");
    apiMocks.setQueue.mockImplementation(
      async (_episodeId: number, queue: ConsumptionQueue) => ({
        queue_state: queue,
      }),
    );
  });

  it("keeps same-name podcasts separate and merges a group across pages", async () => {
    const a = historyItem(1, "done", "A 最新");
    const aOld = historyItem(2, "done", "A 较早");
    const b = { ...historyItem(3, "done", "B 单集"), podcast_id: 20 };
    apiMocks.listCompletionHistory
      .mockResolvedValueOnce(payload([a], { has_more: true, next_cursor: "page2", total_count: 3 }))
      .mockResolvedValueOnce(payload([aOld, b], { total_count: 3 }));
    render(<CompletionHistoryPageClient />);
    await screen.findByRole("heading", { name: "A 最新" });
    expect(screen.getAllByRole("heading", { level: 2, name: "历史节目" })).toHaveLength(1);
    fireEvent.click(screen.getByRole("button", { name: "继续加载" }));
    await screen.findByRole("heading", { name: "B 单集" });
    const groups = screen.getAllByRole("region", { name: "历史节目" });
    expect(groups).toHaveLength(2);
    expect(within(groups[0]).getAllByRole("heading", { level: 3 }).map((h) => h.textContent)).toEqual(["A 最新", "A 较早"]);
    expect(within(groups[1]).getByRole("heading", { level: 3 })).toHaveTextContent("B 单集");
    expect(screen.getAllByText("历史节目")).toHaveLength(2);
  });

  it("reloads the first page after an invalid cursor while retaining visible records", async () => {
    apiMocks.listCompletionHistory
      .mockResolvedValueOnce(payload([historyItem(1, "done")], { has_more: true, next_cursor: "old" }))
      .mockRejectedValueOnce(new Error("游标已失效"))
      .mockResolvedValueOnce(payload([historyItem(2, "done")]));
    apiMocks.getConsumptionErrorDetails.mockReturnValueOnce({
      message: "游标已失效", code: "INVALID_CURSOR", currentCount: undefined, focusLimit: undefined,
    });
    render(<CompletionHistoryPageClient />);
    await screen.findByRole("heading", { name: "历史单集 1" });
    fireEvent.click(screen.getByRole("button", { name: "继续加载" }));
    const reload = await screen.findByRole("button", { name: "重新加载历史" });
    expect(screen.getByRole("heading", { name: "历史单集 1" })).toBeInTheDocument();
    fireEvent.click(reload);
    await screen.findByRole("heading", { name: "历史单集 2" });
    expect(apiMocks.listCompletionHistory).toHaveBeenLastCalledWith({ query: "" });
    expect(screen.queryByRole("heading", { name: "历史单集 1" })).toBeNull();
  });

  it("restores committed URL searches and never queries unsubmitted text", async () => {
    window.history.replaceState({}, "", "/inbox/history?q=Codex");
    apiMocks.listCompletionHistory.mockImplementation(async ({ query }: { query: string }) =>
      payload([historyItem(12, "done", query || "全部历史")], { search_query: query }));
    render(<CompletionHistoryPageClient />);
    await screen.findByRole("heading", { name: "Codex" });
    const input = screen.getByPlaceholderText("搜索单集或节目…");
    expect(input).toHaveValue("Codex");
    fireEvent.change(input, { target: { value: "尚未提交" } });
    expect(window.location.search).toBe("?q=Codex");
    expect(apiMocks.listCompletionHistory).toHaveBeenCalledTimes(1);
    fireEvent.click(screen.getByRole("button", { name: "搜索" }));
    await screen.findByRole("heading", { name: "尚未提交" });
    expect(new URLSearchParams(window.location.search).get("q")).toBe("尚未提交");
    act(() => { navigate("/inbox/history?q=Codex"); });
    await screen.findByRole("heading", { name: "Codex" });
    expect(input).toHaveValue("Codex");
    expect(apiMocks.setQueue).not.toHaveBeenCalled();
  });

  it("uses the transcript filter with search and pagination, and clearing search keeps the filter", async () => {
    const first = { ...historyItem(1, "done", "专题 新单集"), has_transcript: true };
    const second = { ...historyItem(2, "focus", "专题 较早单集"), has_transcript: true };
    const summaryOnly = historyItem(3, "done", "专题 只有纪要");
    window.history.replaceState({}, "", "/inbox/history?q=专题&fromQueue=done&fromTranscript=1");
    apiMocks.listCompletionHistory
      .mockResolvedValueOnce(payload([first, summaryOnly], { transcribed_count: 2 }))
      .mockResolvedValueOnce(payload([first], {
        has_more: true, next_cursor: "transcribed-page-2", match_count: 2, transcribed_count: 2,
      }))
      .mockResolvedValueOnce(payload([second], { match_count: 2, transcribed_count: 2 }))
      .mockResolvedValueOnce(payload([first, second], { transcribed_count: 2 }));

    render(<CompletionHistoryPageClient />);
    const filter = await screen.findByRole("button", { name: "已转写 2" });
    expect(screen.getByRole("link", { name: "返回 Inbox" })).toHaveAttribute("href", "/inbox?queue=done&transcript=1");
    expect(screen.getByRole("link", { name: first.episode_title })).toHaveAccessibleDescription("已转写");
    fireEvent.click(filter);
    await waitFor(() => expect(screen.queryByText(summaryOnly.episode_title)).toBeNull());
    expect(new URLSearchParams(window.location.search).get("q")).toBe("专题");
    expect(new URLSearchParams(window.location.search).get("transcript")).toBe("1");
    expect(filter).toHaveAttribute("aria-pressed", "true");
    expect(apiMocks.listCompletionHistory).toHaveBeenLastCalledWith({ query: "专题", transcript: "1" });

    fireEvent.click(screen.getByRole("button", { name: "继续加载" }));
    expect(await screen.findByRole("link", { name: second.episode_title })).toBeInTheDocument();
    expect(apiMocks.listCompletionHistory).toHaveBeenLastCalledWith({
      query: "专题", transcript: "1", cursor: "transcribed-page-2",
    });

    fireEvent.click(screen.getByRole("button", { name: "清除完成历史搜索" }));
    await waitFor(() => expect(apiMocks.listCompletionHistory).toHaveBeenLastCalledWith({
      query: "", transcript: "1",
    }));
    expect(Object.fromEntries(new URLSearchParams(window.location.search))).toEqual({
      fromQueue: "done", fromTranscript: "1", transcript: "1",
    });
    expect(screen.getByRole("searchbox")).toHaveFocus();
  });

  it("keeps the untranscribed filter active while searching and can reset an empty result", async () => {
    const summaryOnly = historyItem(1, "done", "只有纪要");
    const transcribed = { ...historyItem(2, "done", "已有逐字稿"), has_transcript: true };
    const counts = { untranscribed_count: 1, transcribed_count: 1, total_count: 2 };
    apiMocks.listCompletionHistory
      .mockResolvedValueOnce(payload([summaryOnly, transcribed], counts))
      .mockResolvedValueOnce(payload([summaryOnly], counts))
      .mockResolvedValueOnce(payload([], { ...counts, untranscribed_count: 0, transcribed_count: 0 }))
      .mockResolvedValueOnce(payload([summaryOnly, transcribed], counts));

    render(<CompletionHistoryPageClient />);
    await screen.findByRole("link", { name: transcribed.episode_title });
    const filters = within(screen.getByRole("group", { name: "转写状态筛选" })).getAllByRole("button");
    expect(filters.map((button) => button.textContent)).toEqual(["全部", "已转写1", "未转写1"]);
    fireEvent.click(filters[2]);
    await waitFor(() => expect(screen.queryByRole("link", { name: transcribed.episode_title })).toBeNull());
    expect(filters[2]).toHaveAttribute("aria-pressed", "true");
    expect(window.location.search).toBe("?transcript=0");
    expect(apiMocks.listCompletionHistory).toHaveBeenLastCalledWith({ query: "", transcript: "0" });

    fireEvent.change(screen.getByRole("searchbox"), { target: { value: "其他专题" } });
    fireEvent.click(screen.getByRole("button", { name: "搜索" }));
    await screen.findByRole("heading", { name: "没有匹配的完成记录" });
    expect(apiMocks.listCompletionHistory).toHaveBeenLastCalledWith({ query: "其他专题", transcript: "0" });
    fireEvent.click(screen.getByRole("button", { name: "查看全部历史" }));
    await screen.findByRole("link", { name: transcribed.episode_title });
    expect(window.location.search).toBe("");
    expect(filters[0]).toHaveAttribute("aria-pressed", "true");
  });

  it("does not expose a false empty state before the first request completes", async () => {
    let resolveHistory!: (value: CompletionHistoryPayload) => void;
    apiMocks.listCompletionHistory.mockReturnValueOnce(
      new Promise<CompletionHistoryPayload>((resolve) => {
        resolveHistory = resolve;
      }),
    );

    render(<CompletionHistoryPageClient />);

    expect(screen.getByText("正在加载完成历史…")).toBeInTheDocument();
    expect(screen.queryByText("还没有完成记录")).toBeNull();

    resolveHistory(payload([]));
    expect(await screen.findByText("还没有完成记录")).toBeInTheDocument();
  });

  it("shows the compact total and separates status expressions per state", async () => {
    apiMocks.listCompletionHistory.mockResolvedValue(
      payload([
        historyItem(1, "inbox", "行动中的历史"),
        historyItem(2, "done", "已完成的历史"),
        historyItem(3, "dismissed", "不感兴趣的历史"),
        historyItem(4, "unassigned", "未安排的历史"),
      ], {
        total_count: 57,
        match_count: 57,
      }),
    );

    render(<CompletionHistoryPageClient />);

    expect(await screen.findByText("57 个单集")).toBeInTheDocument();
    // 默认视图不重复展示总数。
    expect(screen.queryByText(/按最近完成时间排列 ·/)).toBeNull();

    const inboxLocate = within(historyRow("行动中的历史")).getByRole("link", {
      name: "已在 Inbox",
    });
    expect(inboxLocate).toHaveAttribute("href", "/inbox?queue=inbox&episode=1");

    const doneRow = historyRow("已完成的历史");
    expect(within(doneRow).queryByText(/当前 Done/)).toBeNull();
    expect(
      within(doneRow).getByRole("button", { name: "《已完成的历史》的更多操作" }),
    ).toHaveAttribute("aria-haspopup", "menu");

    expect(
      within(historyRow("不感兴趣的历史")).getByText("当前不感兴趣"),
    ).toBeInTheDocument();
    expect(
      within(historyRow("未安排的历史")).getByText("当前未安排"),
    ).toBeInTheDocument();
  });

  it("reprocesses from the menu into Inbox and keeps the completion record", async () => {
    const dismissed = historyItem(2, "dismissed", "不感兴趣的历史");
    apiMocks.listCompletionHistory.mockResolvedValue(payload([dismissed]));

    render(<CompletionHistoryPageClient />);
    await screen.findByText("不感兴趣的历史");

    openReprocessMenu("不感兴趣的历史");
    fireEvent.click(screen.getByRole("menuitem", { name: "加入 Inbox" }));

    await waitFor(() =>
      expect(apiMocks.setQueue).toHaveBeenCalledWith(2, "inbox", {
        acknowledgeFocusLimit: false,
      }),
    );
    const row = historyRow("不感兴趣的历史");
    expect(
      await within(row).findByRole("link", { name: "已在 Inbox" }),
    ).toHaveAttribute("href", "/inbox?queue=inbox&episode=2");
    expect(within(row).getByText(/最近完成于/)).toBeInTheDocument();
    expect(within(row).getByRole("link", { name: "已在 Inbox" })).toHaveFocus();

    // 队列记录不再提供重新处理菜单，只保留定位。
    expect(
      within(row).queryByRole("button", { name: /的更多操作/ }),
    ).toBeNull();
  });

  it("blocks duplicate submissions while a reprocess is saving", async () => {
    let resolveQueue!: (value: { queue_state: ConsumptionQueue }) => void;
    apiMocks.setQueue.mockImplementation(
      () =>
        new Promise<{ queue_state: ConsumptionQueue }>((resolve) => {
          resolveQueue = resolve;
        }),
    );
    apiMocks.listCompletionHistory.mockResolvedValue(
      payload([historyItem(9, "done", "保存中的历史")]),
    );

    render(<CompletionHistoryPageClient />);
    await screen.findByText("保存中的历史");

    openReprocessMenu("保存中的历史");
    fireEvent.click(screen.getByRole("menuitem", { name: "加入 Someday" }));
    await waitFor(() => expect(apiMocks.setQueue).toHaveBeenCalledTimes(1));

    const trigger = within(historyRow("保存中的历史")).getByRole("button", {
      name: "正在保存《保存中的历史》的队列调整",
    });
    expect(trigger).toHaveAttribute("aria-disabled", "true");
    // 保存中触发按钮不打开菜单，也不会重复提交。
    fireEvent.click(trigger);
    expect(screen.queryByRole("menu")).toBeNull();
    expect(apiMocks.setQueue).toHaveBeenCalledTimes(1);

    resolveQueue({ queue_state: "someday" });
    expect(
      await within(historyRow("保存中的历史")).findByRole("link", {
        name: "已在 Someday",
      }),
    ).toBeInTheDocument();
  });

  it("keeps current records when a new server-side search fails", async () => {
    const current = historyItem(3, "done", "保留的历史");
    apiMocks.listCompletionHistory
      .mockResolvedValueOnce(payload([current]))
      .mockRejectedValueOnce(new Error("搜索服务暂不可用"));

    render(<CompletionHistoryPageClient />);
    expect(await screen.findByText("保留的历史")).toBeInTheDocument();

    fireEvent.change(screen.getByLabelText("搜索单集或节目"), {
      target: { value: "目标节目" },
    });
    fireEvent.click(screen.getByRole("button", { name: "搜索" }));

    expect(
      await screen.findByText(/更新失败，当前记录仍可用/),
    ).toBeInTheDocument();
    expect(screen.getByText("保留的历史")).toBeInTheDocument();
    expect(apiMocks.listCompletionHistory).toHaveBeenLastCalledWith({
      query: "目标节目",
    });
  });

  it("keeps loaded records on page failure and retries without duplicates", async () => {
    const first = historyItem(4, "done", "第一页记录");
    const second = historyItem(5, "unassigned", "第二页记录");
    apiMocks.listCompletionHistory
      .mockResolvedValueOnce(
        payload([first], {
          total_count: 2,
          match_count: 2,
          has_more: true,
          next_cursor: "page-2",
        }),
      )
      .mockRejectedValueOnce(new Error("下一页超时"))
      .mockResolvedValueOnce(
        payload([first, second], {
          total_count: 2,
          match_count: 2,
        }),
      );

    render(<CompletionHistoryPageClient />);
    expect(await screen.findByText("第一页记录")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: /继续加载/ }));

    expect(
      await screen.findByText(/下一页加载失败，已加载的 1 条记录保持可用/),
    ).toBeInTheDocument();
    expect(screen.getByText("第一页记录")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: /重试加载下一页/ }));

    expect(await screen.findByText("第二页记录")).toBeInTheDocument();
    expect(screen.getAllByRole("article")).toHaveLength(2);
    expect(screen.queryByRole("button", { name: /继续加载/ })).toBeNull();
  });

  it("preserves the Focus soft-limit confirmation while reprocessing", async () => {
    const dismissed = historyItem(6, "dismissed", "需要确认 Focus");
    apiMocks.listCompletionHistory.mockResolvedValue(payload([dismissed]));
    apiMocks.setQueue
      .mockRejectedValueOnce(new Error("focus confirmation"))
      .mockResolvedValueOnce({ queue_state: "focus" });
    apiMocks.requiresFocusConfirmation.mockReturnValueOnce(true);
    apiMocks.getConsumptionErrorDetails.mockReturnValueOnce({
      message: "Focus soft limit confirmation required",
      currentCount: 7,
      focusLimit: 7,
    });

    render(<CompletionHistoryPageClient />);
    await screen.findByText("需要确认 Focus");
    openReprocessMenu("需要确认 Focus");
    fireEvent.click(screen.getByRole("menuitem", { name: "加入 Focus" }));

    expect(
      await screen.findByRole("dialog", { name: "Focus 已有明确承诺" }),
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "取消" })).toHaveFocus();
    fireEvent.click(screen.getByRole("button", { name: "仍然加入 Focus" }));

    await waitFor(() =>
      expect(apiMocks.setQueue).toHaveBeenLastCalledWith(6, "focus", {
        acknowledgeFocusLimit: true,
      }),
    );
    expect(
      await within(historyRow("需要确认 Focus")).findByRole("link", {
        name: "已在 Focus",
      }),
    ).toBeInTheDocument();
  });

  it("closes the Focus confirmation with Escape", async () => {
    const dismissed = historyItem(7, "dismissed", "键盘取消 Focus");
    apiMocks.listCompletionHistory.mockResolvedValue(payload([dismissed]));
    apiMocks.setQueue.mockRejectedValueOnce(new Error("focus confirmation"));
    apiMocks.requiresFocusConfirmation.mockReturnValueOnce(true);

    render(<CompletionHistoryPageClient />);
    await screen.findByText("键盘取消 Focus");
    openReprocessMenu("键盘取消 Focus");
    fireEvent.click(screen.getByRole("menuitem", { name: "加入 Focus" }));

    const dialog = await screen.findByRole("dialog", {
      name: "Focus 已有明确承诺",
    });
    fireEvent.keyDown(dialog.parentElement as HTMLElement, { key: "Escape" });

    await waitFor(() => expect(dialog).not.toBeInTheDocument());
    expect(within(historyRow("键盘取消 Focus")).getByRole("button", { name: /更多操作/ })).toHaveFocus();
  });
  it("restores menu focus on Escape and leaves focus outside on dismissal", async () => {
    apiMocks.listCompletionHistory.mockResolvedValue(payload([historyItem(10, "done", "键盘菜单")]));
    render(<CompletionHistoryPageClient />);
    await screen.findByText("键盘菜单");
    const menu = openReprocessMenu("键盘菜单");
    expect(screen.getByRole("menuitem", { name: "加入 Inbox" })).toHaveFocus();
    fireEvent.keyDown(menu, { key: "End" });
    expect(screen.getByRole("menuitem", { name: "加入 Someday" })).toHaveFocus();
    fireEvent.keyDown(menu, { key: "ArrowDown" });
    expect(screen.getByRole("menuitem", { name: "加入 Inbox" })).toHaveFocus();
    fireEvent.keyDown(menu, { key: "Escape" });
    expect(screen.queryByRole("menu")).toBeNull();
    expect(screen.getByRole("button", { name: /键盘菜单.*更多操作/ })).toHaveFocus();
    openReprocessMenu("键盘菜单");
    fireEvent.pointerDown(screen.getByRole("searchbox"));
    expect(screen.queryByRole("menu")).toBeNull();
  });

  it("keeps the record and allows retry after a queue failure", async () => {
    apiMocks.listCompletionHistory.mockResolvedValue(payload([historyItem(11, "done", "重试记录")]));
    apiMocks.setQueue.mockRejectedValueOnce(new Error("保存失败"))
      .mockResolvedValueOnce({ queue_state: "someday" });
    render(<CompletionHistoryPageClient />);
    await screen.findByText("重试记录");
    openReprocessMenu("重试记录");
    fireEvent.click(screen.getByRole("menuitem", { name: "加入 Someday" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("保存失败");
    expect(within(historyRow("重试记录")).queryByRole("link", { name: "已在 Someday" })).toBeNull();
    expect(screen.getByRole("button", { name: /重试记录.*更多操作/ })).toHaveFocus();
    openReprocessMenu("重试记录");
    fireEvent.click(screen.getByRole("menuitem", { name: "加入 Someday" }));
    expect(await screen.findByRole("link", { name: "已在 Someday" })).toHaveFocus();
  });

});

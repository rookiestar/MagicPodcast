import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { forwardRef, type AnchorHTMLAttributes } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import SearchSidebar from "@/components/SearchSidebar";
import EpisodeDetailPage from "@/components/inbox/EpisodeDetailPage";
import { CompletionUndoProvider } from "@/components/inbox/CompletionUndoProvider";
import { navigate, updateQuery, useEpisodeReturnRestoration, useLocationHref } from "@/lib/navigation";
import { getSearchHistory } from "@/lib/searchHistoryState";
import type { SearchData } from "@/types";

const api = vi.hoisted(() => ({ search: vi.fn(), getItem: vi.fn() }));
vi.mock("@/lib/api", () => ({ searchApi: { search: api.search } }));
vi.mock("@/lib/api/consumption", () => ({ consumptionApi: { getItem: api.getItem } }));
vi.mock("@/components/layout/PageLayout", () => ({
  default: ({ children }: { children: React.ReactNode }) => children,
}));
vi.mock("@/components/inbox/ConsumptionDetailPanel", () => ({
  default: ({ onClose }: { onClose: () => void }) => <button onClick={onClose}>返回列表</button>,
}));
vi.mock("next/link", () => ({
  default: forwardRef<HTMLAnchorElement, AnchorHTMLAttributes<HTMLAnchorElement>>(
    function Link({ onClick, ...props }, ref) {
      return <a {...props} ref={ref} onClick={(event) => {
        onClick?.(event);
        if (event.defaultPrevented || event.metaKey || event.ctrlKey) return;
        event.preventDefault();
        window.history.pushState({}, "", props.href);
        window.dispatchEvent(new Event("magicpodcast-navigation"));
      }} />;
    },
  ),
}));

function makeResults(label: string): Partial<SearchData> {
  return {
    podcasts: [],
    episodes: Array.from({ length: 12 }, (_, index) => ({
      id: index + 1,
      podcast_id: 1,
      podcast_title: "测试节目",
      podcast_cover_url: "",
      title: `${label}单集 ${index + 1}`,
      show_notes: "",
      published_date: null,
      duration: 0,
      relevance_score: 20 - index,
    })),
  };
}

function SearchAndDetail() {
  const href = useLocationHref();
  useEpisodeReturnRestoration();
  return href.startsWith("/episodes/")
    ? <CompletionUndoProvider><EpisodeDetailPage /></CompletionUndoProvider>
    : <SearchSidebar isOpen standalone />;
}

describe("return to standalone search results", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    window.history.replaceState({}, "", "/search?type=episodes");
    api.getItem.mockImplementation(async (id) => ({ episode_id: id }));
    api.search.mockReset().mockResolvedValueOnce({ data: makeResults("旧") });
    // A repeat request cannot supply results while we check restoration.
    api.search.mockImplementation(() => new Promise(() => {}));
  });

  afterEach(() => {
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  async function openEpisodeFromSearch() {
    const view = render(<SearchAndDetail />);
    const field = screen.getByRole("textbox", { name: "搜索节目和单集" });
    fireEvent.change(field, { target: { value: "测试关键词" } });
    fireEvent.submit(field.closest("form")!);
    fireEvent.click(await screen.findByRole("button", { name: "展开全部 12 个单集" }));
    const link = screen.getByRole("link", { name: /旧单集 12/ });
    link.closest<HTMLElement>(".search-workbench-content")!.scrollTop = 240;
    fireEvent.click(link);
    await screen.findByRole("button", { name: "返回列表" });
    return view;
  }

  it.each(["详情返回列表", "浏览器后退", "切换笔记", "转写和人物", "跳转关联单集"])("%s还原展开结果、位置和焦点，不再搜索", async (method) => {
    await openEpisodeFromSearch();
    if (method === "切换笔记") act(() => { updateQuery({ tab: "notes" }); });
    if (method === "转写和人物" || method === "跳转关联单集") {
      act(() => {
        updateQuery({ tab: "transcript", artifact: "minutes" });
        updateQuery({ artifact: "transcript" }, true);
        updateQuery({ panel: "people", person: "23" });
        updateQuery({ panel: null, person: null, assistant: "1" });
      });
    }
    if (method === "跳转关联单集") {
      act(() => { navigate("/episodes/99?tab=transcript"); });
      await waitFor(() => expect(api.getItem).toHaveBeenCalledWith(99));
    }
    if (method === "浏览器后退") {
      act(() => window.history.back());
    } else {
      fireEvent.click(screen.getByRole("button", { name: "返回列表" }));
    }

    const originalLink = await screen.findByRole("link", { name: /旧单集 12/ });
    await waitFor(() => expect(originalLink).toHaveFocus());
    expect(originalLink.closest(".search-workbench-content")?.scrollTop).toBe(240);
    expect(screen.getByRole("textbox", { name: "搜索节目和单集" })).toHaveValue("测试关键词");
    expect(screen.getByRole("button", { name: "单集 (12)" })).toHaveAttribute("aria-pressed", "true");
    expect(screen.getAllByRole("link", { name: /旧单集/ }).map((link) => link.getAttribute("href"))).toEqual(
      Array.from({ length: 12 }, (_, index) => `/episodes/${index + 1}?from=search`),
    );
    await act(() => new Promise((resolve) => setTimeout(resolve, 250)));
    expect(api.search).toHaveBeenCalledTimes(1);

    const field = screen.getByRole("textbox", { name: "搜索节目和单集" });
    fireEvent.change(field, { target: { value: "另一条关键词" } });
    expect(screen.queryByRole("link", { name: /旧单集 12/ })).not.toBeInTheDocument();
    await waitFor(() => expect(api.search).toHaveBeenLastCalledWith(
      expect.objectContaining({ q: "另一条关键词" }), expect.anything(),
    ));
  });

  it("前进记录仍在但原搜索记录已被淘汰时，恢复展开的列表", async () => {
    await openEpisodeFromSearch();
    act(() => {
      updateQuery({ tab: "notes" });
      updateQuery({ tab: "transcript" });
      window.history.back();
    });
    await waitFor(() => expect(window.location.search).toContain("tab=notes"));
    vi.stubGlobal("navigation", {
      currentEntry: { index: 1 },
      entries: () => [
        { index: 0, url: new URL("/episodes/12?from=search", window.location.origin).href },
        { index: 1, url: window.location.href },
        { index: 2, url: new URL("/episodes/12?from=search&tab=transcript", window.location.origin).href },
      ],
    });
    const traverse = vi.spyOn(window.history, "go");
    fireEvent.click(screen.getByRole("button", { name: "返回列表" }));
    const link = await screen.findByRole("link", { name: /旧单集 12/ });
    await waitFor(() => expect(link).toHaveFocus());
    await act(() => new Promise((resolve) => setTimeout(resolve, 250)));
    expect(api.search).toHaveBeenCalledTimes(1);
    expect(traverse).not.toHaveBeenCalled();
  });

  it("取消离开时保留详情，再次确认后一次回到原列表", async () => {
    await openEpisodeFromSearch();
    act(() => { updateQuery({ tab: "notes" }); });
    const block = vi.fn((event: Event) => event.preventDefault());
    window.addEventListener("magicpodcast-before-navigation", block, { once: true });
    const back = screen.getByRole("button", { name: "返回列表" });
    fireEvent.click(back);
    expect(block).toHaveBeenCalledOnce();
    expect(window.location.pathname).toBe("/episodes/12");
    fireEvent.click(back);
    const link = await screen.findByRole("link", { name: /旧单集 12/ });
    // 焦点恢复后，导航才会清除本次待恢复的列表状态。
    await waitFor(() => expect(link).toHaveFocus());
    expect(api.search).toHaveBeenCalledTimes(1);
  });

  it("离开超过 30 分钟时重新搜索", async () => {
    const now = Date.now();
    const clock = vi.spyOn(Date, "now").mockReturnValue(now);
    await openEpisodeFromSearch();
    act(() => { updateQuery({ tab: "transcript" }); });
    clock.mockReturnValue(now + 30 * 60 * 1000 + 1);
    api.search.mockResolvedValue({ data: makeResults("新") });
    fireEvent.click(screen.getByRole("button", { name: "返回列表" }));
    const link = await screen.findByRole("link", { name: /新单集 12/ });
    await waitFor(() => expect(link).toHaveFocus());
    expect(api.search).toHaveBeenCalledTimes(2);
  });

  it("切换范围时沿用返回后重新输入的词，不能重新显示上一次的结果", async () => {
    await openEpisodeFromSearch();
    fireEvent.click(screen.getByRole("button", { name: "返回列表" }));
    const previous = await screen.findByRole("link", { name: /旧单集 12/ });
    await waitFor(() => expect(previous).toHaveFocus());

    const field = screen.getByRole("textbox", { name: "搜索节目和单集" });
    api.search.mockResolvedValue({ data: makeResults("新") });
    fireEvent.change(field, { target: { value: "新的关键词" } });
    await screen.findByRole("link", { name: /新单集 1\b/ });
    fireEvent.click(screen.getByRole("button", { name: /^节目/ }));
    await waitFor(() => expect(window.location.search).toContain("type=podcasts"));
    expect(field).toHaveValue("新的关键词");
    expect(new URLSearchParams(window.location.search).get("q")).toBe("新的关键词");
    fireEvent.click(screen.getByRole("button", { name: /^单集/ }));
    expect(await screen.findByRole("link", { name: /新单集 1\b/ })).toBeVisible();
    expect(screen.queryByRole("link", { name: /旧单集 / })).not.toBeInTheDocument();
    expect(api.search).toHaveBeenCalledTimes(2);
  });
});

describe("SearchSidebar input method composition", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    window.history.replaceState({}, "", "/search");
    api.search.mockReset().mockResolvedValue({ data: { podcasts: [], episodes: [] } });
  });

  afterEach(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it.each([true, false])("only records confirmed text (standalone=%s)", async (standalone) => {
    render(<SearchSidebar isOpen standalone={standalone} onClose={vi.fn()} />);
    const input = screen.getByRole("textbox", { name: "搜索节目和单集" });

    fireEvent.compositionStart(input);
    fireEvent.change(input, { target: { value: "ai'sen'zhe" } });
    await act(async () => vi.runOnlyPendingTimersAsync());

    fireEvent.compositionEnd(input, { data: "埃森哲", target: { value: "埃森哲" } });
    fireEvent.change(input, { target: { value: "埃森哲" } });
    await act(async () => vi.runOnlyPendingTimersAsync());

    fireEvent.change(input, { target: { value: "" } });

    expect(getSearchHistory()).toEqual(["埃森哲"]);
    expect(screen.getByRole("button", { name: "埃森哲" })).toBeInTheDocument();
    expect(api.search.mock.calls.map(([params]) => params.q)).toEqual(["埃森哲"]);
  });
});

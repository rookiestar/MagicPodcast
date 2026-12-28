import { fireEvent, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import SearchSidebar from "../SearchSidebar";
import { useSearchSidebar } from "@/hooks/useSearchSidebar";

vi.mock("@/components/podcasts/PodcastCover", () => ({
  default: ({ title }: { title: string }) => (
    <div data-testid="podcast-cover">{title}</div>
  ),
}));

vi.mock("@/hooks/useSearchSidebar", () => ({
  useSearchSidebar: vi.fn(),
}));

const useSearchSidebarMock = vi.mocked(useSearchSidebar);

function makePodcast(id: number) {
  return {
    id,
    title: `Podcast ${id}`,
    author: "Author",
    description: "Description",
    cover_url: "",
    episode_count: 10,
    newest_episode_date: "2026-01-01T00:00:00Z",
    relevance_score: 10,
    matched_fields: [],
  };
}

function makeEpisode(id: number) {
  return {
    id,
    podcast_id: 1,
    podcast_title: "Podcast 1",
    podcast_cover_url: "",
    title: `Episode ${id}`,
    show_notes: "Notes",
    published_date: null,
    duration: 0,
    relevance_score: 8,
    matched_fields: [],
  };
}

function resultsFor<T>(make: (id: number) => T, count: number) {
  return Array.from({ length: count }, (_, i) => make(i + 1));
}

function mockSearchSidebarState(overrides = {}) {
  const podcasts = resultsFor(makePodcast, 11);
  const episodes = resultsFor(makeEpisode, 11);

  useSearchSidebarMock.mockReturnValue({
    query: "cast",
    setQuery: vi.fn(),
    searchType: "all",
    setSearchType: vi.fn(),
    allResults: { podcasts, episodes, pagination: null },
    results: { podcasts, episodes },
    loading: false,
    searchError: null,
    searchHistory: [],
    hasResults: true,
    isQueryTooShort: false,
    showHistory: false,
    selectHistory: vi.fn(),
    clearHistory: vi.fn(),
    retrySearch: vi.fn(),
    more: () => false,
    paging: null,
    loadMore: vi.fn(),
    ...overrides,
  });
}

describe("SearchSidebar", () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  beforeEach(() => {
    vi.clearAllMocks();
    window.history.replaceState({}, "", "/search");
  });

  it("offers the next episode page after expanding the loaded rows", () => {
    const loadMore = vi.fn();
    mockSearchSidebarState({
      more: (group: string) => group === "episodes",
      loadMore,
    });
    render(<SearchSidebar isOpen onClose={vi.fn()} />);
    fireEvent.click(screen.getByRole("button", { name: "展开已加载的单集" }));
    expect(screen.queryByText(/展开全部 .*个单集/)).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "加载更多单集" }));
    expect(loadMore).toHaveBeenCalledWith("episodes");
  });

  it.each([
    ["episodes", "单集", makeEpisode, "{Enter}"],
    ["podcasts", "节目", makePodcast, " "],
  ] as const)("continues keyboard navigation at the first new %s result even on the last page", async (group, unit, make, key) => {
    const user = userEvent.setup();
    const loadMore = vi.fn();
    const page = {
      results: { episodes: [], podcasts: [], [group]: resultsFor((id) => make(id), 20) },
      more: (key: string) => key === group,
      loadMore,
    };
    mockSearchSidebarState(page);
    const drawer = <SearchSidebar isOpen onClose={vi.fn()} />;
    const { rerender } = render(drawer);
    fireEvent.click(screen.getByRole("button", { name: `展开已加载的${unit}` }));
    const next = screen.getByRole("button", { name: `加载更多${unit}` });
    expect(screen.queryByText(/已显示全部/)).not.toBeInTheDocument();
    next.focus();
    await user.keyboard(key);
    mockSearchSidebarState({ ...page, paging: { group } });
    rerender(<SearchSidebar isOpen onClose={vi.fn()} />);
    expect(next).toHaveFocus();
    expect(next).toHaveAttribute("aria-disabled", "true");
    fireEvent.click(next);
    expect(loadMore).toHaveBeenCalledTimes(1);

    const results = { episodes: [], podcasts: [], [group]: resultsFor((id) => make(id), 21) };
    mockSearchSidebarState({ results });
    rerender(<SearchSidebar isOpen onClose={vi.fn()} />);
    expect(screen.getByText(`已显示全部 21 个${unit}`)).toBeVisible();
    expect(screen.getAllByRole("link").filter((link) => link.classList.contains(
      group === "episodes" ? "search-episode-result" : "search-podcast-result",
    ))[20]).toHaveFocus();
  });

  it("leaves focus with a reader who moves away before the next page arrives", () => {
    const more = () => true;
    mockSearchSidebarState({ more });
    const { rerender } = render(<SearchSidebar isOpen standalone />);
    fireEvent.click(screen.getByRole("button", { name: "展开已加载的单集" }));
    const next = screen.getByRole("button", { name: "加载更多单集" });
    next.focus();
    fireEvent.click(next);
    const input = screen.getByRole("textbox");
    input.focus();
    mockSearchSidebarState({
      more,
      results: { episodes: resultsFor(makeEpisode, 22), podcasts: [] },
    });
    rerender(<SearchSidebar isOpen standalone />);
    expect(input).toHaveFocus();
  });

  it("leaves focus on the page when a reader clicks away before the final response", async () => {
    const user = userEvent.setup();
    const more = () => true;
    mockSearchSidebarState({ more });
    const { rerender } = render(<SearchSidebar isOpen standalone />);
    await user.click(screen.getByRole("button", { name: "展开已加载的单集" }));
    const next = screen.getByRole("button", { name: "加载更多单集" });
    next.focus();
    await user.keyboard("{Enter}");
    mockSearchSidebarState({ more, paging: { group: "episodes" } });
    rerender(<SearchSidebar isOpen standalone />);
    await user.click(document.body);
    expect(document.body).toHaveFocus();
    mockSearchSidebarState({
      results: { episodes: resultsFor(makeEpisode, 12), podcasts: [] },
    });
    rerender(<SearchSidebar isOpen standalone />);
    expect(document.body).toHaveFocus();
  });

  it("restores a direct query and commits only on submit", () => {
    window.history.replaceState({}, "", "/search?q=cast&type=episodes");
    const setQuery = vi.fn();
    mockSearchSidebarState({ setQuery });
    render(<SearchSidebar isOpen standalone onClose={vi.fn()} />);
    expect(screen.getByRole("main", { name: "全站搜索" })).toBeInTheDocument();
    expect(setQuery).toHaveBeenCalledWith("cast");
    fireEvent.change(screen.getByRole("textbox", { name: "搜索节目和单集" }), { target: { value: "draft" } });
    expect(new URLSearchParams(window.location.search).get("q")).toBe("cast");
    expect(setQuery).toHaveBeenCalledWith("draft");
    expect(screen.getByRole("button", { name: "单集 (11)" })).toHaveAttribute("aria-pressed", "true");
  });

  it("keeps podcast and episode expansion independent", () => {
    mockSearchSidebarState();

    render(<SearchSidebar isOpen onClose={vi.fn()} />);

    const status = screen.getByRole("status");
    expect(status).toHaveTextContent("已获取 22 项结果，当前显示 13 项");
    expect(screen.getByRole("heading", { level: 3, name: "Podcast 3" })).toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Podcast 4" })).not.toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Episode 11" })).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "展开全部 11 个节目" }));

    expect(status).toHaveTextContent("已获取 22 项结果，当前显示 21 项");
    expect(screen.getByRole("heading", { level: 3, name: "Podcast 11" })).toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Episode 11" })).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "展开全部 11 个单集" }));

    expect(status).toHaveTextContent("已获取 22 项结果，当前显示 22 项");
    expect(screen.getByRole("heading", { level: 3, name: "Episode 11" })).toBeInTheDocument();

    fireEvent.click(within(screen.getByRole("region", { name: "节目结果" })).getByRole("button", { name: "收起" }));

    expect(status).toHaveTextContent("已获取 22 项结果，当前显示 14 项");
  });

  it("shows a search error instead of an empty result state", () => {
    const retrySearch = vi.fn();
    mockSearchSidebarState({
      allResults: { podcasts: [], episodes: [], pagination: null },
      results: { podcasts: [], episodes: [] },
      searchError: "请稍后重试。",
      hasResults: false,
      retrySearch,
    });

    render(<SearchSidebar isOpen onClose={vi.fn()} />);

    expect(within(screen.getByRole("alert")).getByText("搜索失败")).toHaveClass("type-body");
    expect(screen.getByText("请稍后重试。")).toBeInTheDocument();
    expect(screen.queryByText("未找到相关结果")).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "重试" }));
    expect(retrySearch).toHaveBeenCalledOnce();
    expect(screen.getByRole("textbox", { name: "搜索节目和单集" })).toHaveFocus();
  });

  it("presents the initial search prompt as status text", () => {
    mockSearchSidebarState({ query: "", isQueryTooShort: true, hasResults: false });

    render(<SearchSidebar isOpen onClose={vi.fn()} />);

    const hint = screen.getByText("输入关键词开始搜索");
    expect(hint).toHaveClass("type-body");
    expect(hint.closest("[role=status]")).not.toBeNull();
    expect(screen.queryByRole("heading", { name: "输入关键词开始搜索" })).not.toBeInTheDocument();
  });

  it("switches search result type from the header filters", () => {
    const setSearchType = vi.fn();
    mockSearchSidebarState({ setSearchType });

    render(<SearchSidebar isOpen onClose={vi.fn()} />);

    expect(
      screen.getByRole("dialog", { name: "全站搜索" }),
    ).toHaveAttribute("aria-modal", "true");
    expect(
      screen.getByRole("dialog", { name: "全站搜索" }),
    ).toHaveAttribute("aria-labelledby", "search-workbench-title");
    expect(screen.getByRole("button", { name: "全部 (22)" })).toHaveAttribute(
      "aria-pressed",
      "true",
    );
    expect(screen.getByRole("button", { name: "节目 (11)" })).toHaveAttribute(
      "aria-pressed",
      "false",
    );

    fireEvent.click(screen.getByRole("button", { name: "节目 (11)" }));

    expect(window.location.search).toBe("?type=podcasts");
    expect(screen.getByRole("button", { name: "节目 (11)" })).toHaveAttribute("aria-pressed", "true");
    expect(screen.getByRole("heading", { level: 2, name: "Podcast 1" })).toBeInTheDocument();
    expect(screen.getByRole("status")).toHaveTextContent("已获取 11 项结果，当前显示 10 项");
  });

  it("replaces query refinements while the search overlay is open", () => {
    const pushState = vi.spyOn(window.history, "pushState");
    mockSearchSidebarState();
    window.history.replaceState({}, "", "/discovery");
    window.history.pushState({}, "", "/search");
    pushState.mockClear();

    render(<SearchSidebar isOpen onClose={vi.fn()} />);
    fireEvent.click(screen.getByRole("button", { name: "节目 (11)" }));

    expect(window.location.search).toBe("?type=podcasts");
    expect(pushState).not.toHaveBeenCalled();
  });

  it("renders podcast results as one readable list", () => {
    mockSearchSidebarState();

    const { container } = render(
      <SearchSidebar isOpen onClose={vi.fn()} />,
    );

    expect(
      container.querySelectorAll(".search-podcast-result"),
    ).toHaveLength(3);
    expect(
      container.querySelector(".search-podcast-result > .search-result-cover"),
    ).toBeTruthy();
    expect(
      container.querySelector(".search-podcast-result > .search-result-copy"),
    ).toBeTruthy();
    for (const title of container.querySelectorAll(".search-result-title")) {
      expect(title.tagName).toBe("H3");
      expect(title).not.toHaveAttribute("data-editorial-title-pending");
    }
  });

  it("closes when pressing Escape", () => {
    mockSearchSidebarState();
    const onClose = vi.fn();

    render(<SearchSidebar isOpen onClose={onClose} />);

    fireEvent.keyDown(window, { key: "Escape" });

    expect(onClose).toHaveBeenCalledTimes(1);
  });
  it("contains keyboard focus in the overlay and restores the opener and scroll on unmount", () => {
    mockSearchSidebarState();
    const onClose = vi.fn();
    const opener = document.createElement("button");
    document.body.append(opener);
    opener.focus();
    const oldOverflow = document.body.style.overflow;
    const { unmount } = render(<SearchSidebar isOpen onClose={onClose} />);
    const first = screen.getByRole("link", { name: "打开搜索页" });
    const last = screen.getByRole("button", { name: "展开全部 11 个单集" });
    first.focus();
    fireEvent.keyDown(first, { key: "Tab", shiftKey: true });
    expect(last).toHaveFocus();
    fireEvent.keyDown(last, { key: "Tab" });
    expect(first).toHaveFocus();
    expect(onClose).not.toHaveBeenCalled();
    expect(document.body.style.overflow).toBe("hidden");
    unmount();
    expect(opener).toHaveFocus();
    expect(document.body.style.overflow).toBe(oldOverflow);
    opener.remove();
  });

  it("does not trap focus or lock body scrolling on the standalone search page", () => {
    mockSearchSidebarState();
    const oldOverflow = document.body.style.overflow;
    const onClose = vi.fn();
    render(<SearchSidebar isOpen standalone onClose={onClose} />);
    const first = screen.getByRole("textbox", { name: "搜索节目和单集" });
    expect(first).not.toHaveFocus();
    first.focus();
    expect(fireEvent.keyDown(first, { key: "Tab", shiftKey: true })).toBe(true);
    fireEvent.keyDown(first, { key: "Escape" });
    expect(onClose).not.toHaveBeenCalled();
    expect(document.body.style.overflow).toBe(oldOverflow);
  });

  it("opens the full page with the current draft and filter", () => {
    window.history.replaceState({}, "", "/search?q=old&type=episodes");
    mockSearchSidebarState({ query: "新关键词" });
    render(<SearchSidebar isOpen onClose={vi.fn()} />);
    const target = screen.getByRole("link", { name: "打开搜索页" }).getAttribute("href");
    const url = new URL(target!, window.location.origin);
    expect(url.pathname).toBe("/search");
    expect(url.searchParams.get("q")).toBe("新关键词");
    expect(url.searchParams.get("type")).toBe("episodes");
  });

});

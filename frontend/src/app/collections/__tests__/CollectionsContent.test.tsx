import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ReactElement } from "react";
import { SWRConfig } from "swr";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { ConsumptionSummary } from "@/types/consumption";

const { fetchSummariesMock, fetchCoverStatusMock, consumptionSummaryMock, pushMock } = vi.hoisted(() => ({
  fetchSummariesMock: vi.fn(),
  fetchCoverStatusMock: vi.fn(),
  consumptionSummaryMock: vi.fn<() => Promise<ConsumptionSummary>>(),
  pushMock: vi.fn(),
}));

const { prepareTitleFonts, loadTitleFonts } = vi.hoisted(() => ({
  prepareTitleFonts: vi.fn(() => false),
  loadTitleFonts: vi.fn(),
}));

vi.mock("@/lib/editorialFonts", async (importOriginal) => ({
  ...await importOriginal<typeof import("@/lib/editorialFonts")>(),
  canPrepareEditorialFonts: prepareTitleFonts,
  loadEditorialFonts: loadTitleFonts,
}));

vi.mock("next/navigation", () => ({
  useRouter: () => ({ push: pushMock, replace: vi.fn() }),
  usePathname: () => "/collections",
  useSearchParams: () => new URLSearchParams(),
  useParams: () => ({}),
  redirect: vi.fn(),
}));

vi.mock("@/contexts/SearchContext", () => ({
  useSearch: () => ({ openSearch: vi.fn(), closeSearch: vi.fn(), isSearchOpen: false }),
}));

vi.mock("@/lib/api/consumption", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api/consumption")>();
  return {
    ...actual,
    consumptionApi: { ...actual.consumptionApi, getSummary: consumptionSummaryMock },
  };
});

vi.mock("@/lib/collections", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/collections")>();
  return {
    ...actual,
    fetchCollectionSummaries: fetchSummariesMock,
    fetchCollectionCoverStatus: fetchCoverStatusMock,
    COLLECTIONS_PATH: "/api/v1/collections",
  };
});

import CollectionsContent from "../CollectionsContent";
import type { CollectionSummary } from "@/types/collection";

function makeSummary(overrides: Partial<CollectionSummary> = {}): CollectionSummary {
  return {
    id: 1,
    title: "穿透半导体迷雾",
    description: "半导体产业盘点。",
    author: "小宇宙领航员",
    platform: "xiaoyuzhoufm",
    external_id: "6a20323b78a52c96d821a769",
    source_url: "https://www.xiaoyuzhoufm.com/collection/episode/6a20323b78a52c96d821a769",
    total_known: false,
    item_count: 8,
    adopted_count: 0,
    created_at: "2026-09-12T16:00:00Z",
    last_refreshed_at: null,
    ...overrides,
  };
}

// 每个用例使用独立 SWR 缓存，避免用例间串扰。
function renderCollections(ui: ReactElement) {
  return render(<SWRConfig value={{ provider: () => new Map() }}>{ui}</SWRConfig>);
}

describe("CollectionsContent", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    prepareTitleFonts.mockReturnValue(false);
    fetchCoverStatusMock.mockReset().mockResolvedValue({});
    fetchSummariesMock.mockResolvedValue([makeSummary()]);
    consumptionSummaryMock.mockResolvedValue({
      counts: { inbox: 3, focus: 0, someday: 0, done: 0 },
      focus_limit: 7,
      focus_over_limit: false,
    });
  });

  it("renders saved collections without author metadata", async () => {
    renderCollections(<CollectionsContent />);

    expect(await screen.findAllByRole("link", { name: "穿透半导体迷雾" })).not.toHaveLength(0);
    expect(await screen.findByTitle("3 项待处理")).toHaveTextContent("3");
    expect(screen.queryByText(/作者：小宇宙领航员/)).not.toBeInTheDocument();
    expect(screen.getByText(/已读取 8 集/)).toBeInTheDocument();
    expect(screen.getByText(/已收录 0 集/)).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "穿透半导体迷雾" })).toHaveAttribute("href", "/collections/1");
    expect(screen.queryByRole("link", { name: "打开清单" })).not.toBeInTheDocument();
    expect(screen.getByRole("link", { name: /小宇宙/ })).toHaveAttribute("href", makeSummary().source_url);
    expect(screen.getByText(/2026年9月.*导入/)).toBeInTheDocument();
    // 列表不提供采纳入口，收录动作属于第 2 票。
    expect(screen.queryByRole("button", { name: "加入 Inbox" })).not.toBeInTheDocument();
  });

  function mockFirstCoverInViewport() {
    const original = HTMLElement.prototype.getBoundingClientRect;
    return vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(function (this: HTMLElement) {
      return this.dataset.collectionCover === "1" ? new DOMRect(0, 100, 68, 68) : original.call(this);
    });
  }

  it("reveals a visible title with a stable fallback even when its cover is below the viewport", async () => {
    const originalBounds = HTMLElement.prototype.getBoundingClientRect;
    const bounds = vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(function (this: HTMLElement) {
      if (this.classList.contains("collection-card-title")) return new DOMRect(48, window.innerHeight - 10, 240, 46);
      if (this.dataset.collectionCover === "1") return new DOMRect(16, window.innerHeight + 8, 54, 54);
      return originalBounds.call(this);
    });
    prepareTitleFonts.mockReturnValue(true);
    let resolveFont!: (value: [FontFace[], boolean]) => void;
    loadTitleFonts.mockReturnValue(new Promise((resolve) => { resolveFont = resolve; }));
    vi.useFakeTimers();
    try {
      fetchSummariesMock.mockResolvedValue([makeSummary({
        title: "延迟字体的清单",
        cover_collage: { expected_version: "ready", state: "ready", url: "/api/v1/collections/cover-image/1/ready.jpg" },
      })]);
      await act(async () => renderCollections(<CollectionsContent />));
      const title = screen.getByRole("link", { name: "延迟字体的清单" }).querySelector("span")!;
      expect(title).toHaveAttribute("data-editorial-title-pending");
      const signal = loadTitleFonts.mock.calls.find(([glyphs]) => glyphs.length > 0)?.[3] as AbortSignal | undefined;
      expect(signal).toBeDefined();
      expect(signal?.aborted).toBe(false);
      await act(async () => { await vi.advanceTimersByTimeAsync(350); });
      expect(signal?.aborted).toBe(true);
      expect(title).not.toHaveAttribute("data-editorial-title-pending");
      expect(title.style.fontFamily).toContain("Songti SC");
      await act(async () => resolveFont([[{ family: "LateFont" } as FontFace], false]));
      expect(title.style.fontFamily).not.toContain("LateFont");
    } finally {
      vi.useRealTimers();
      bounds.mockRestore();
    }
  });

  it("uses one prepared collage for a collection with four source covers", async () => {
    const bounds = mockFirstCoverInViewport();
    fetchSummariesMock.mockResolvedValue([makeSummary({
      covers: ["first", "second", "third", "fourth"],
      cover_collage: {
        expected_version: "example",
        state: "ready",
        url: "/api/v1/collections/cover-image/1/example.jpg",
      },
    })]);
    const { container } = renderCollections(<CollectionsContent />);

    await screen.findByRole("link", { name: "穿透半导体迷雾" });
    const covers = container.querySelectorAll(".collection-card-covers img");
    bounds.mockRestore();
    expect(covers).toHaveLength(1);
    expect(covers[0]).toHaveAttribute("src", "/api/v1/collections/cover-image/1/example.jpg");
  });

  it("shows the saved palette while its collage is still loading", async () => {
    const bounds = mockFirstCoverInViewport();
    fetchSummariesMock.mockResolvedValue([makeSummary({
      cover_collage: {
        expected_version: "new",
        state: "ready",
        url: "/api/v1/collections/cover-image/1/current.jpg",
        colors: ["#994444", "#448866", "#444488"],
      },
    })]);
    const { container } = renderCollections(<CollectionsContent />);

    await screen.findByRole("link", { name: "穿透半导体迷雾" });
    const preview = container.querySelectorAll("[data-cover-preview] span");
    bounds.mockRestore();
    expect(preview).toHaveLength(3);
    expect(preview[0]).toHaveStyle({ "--cover-color": "#994444" });
    expect(container.querySelector(".collection-collage-image")).not.toHaveClass("is-visible");
  });

  it("finds the replacement collage when a loaded summary points to an expired image", async () => {
    const bounds = mockFirstCoverInViewport();
    vi.useFakeTimers();
    try {
      const oldURL = "/api/v1/collections/cover-image/1/old.jpg";
      const newURL = "/api/v1/collections/cover-image/1/new.jpg";
      fetchSummariesMock.mockResolvedValue([makeSummary({
        cover_collage: { expected_version: "old", state: "ready", url: oldURL },
      })]);
      fetchCoverStatusMock.mockResolvedValue({
        1: { expected_version: "new", state: "ready", url: newURL },
      });
      const { container } = await act(async () => renderCollections(<CollectionsContent />));
      const image = () => container.querySelector(".collection-collage-image")!;
      expect(image()).toHaveAttribute("src", oldURL);
      fireEvent.error(image());
      await act(async () => { await vi.advanceTimersByTimeAsync(500); });
      fireEvent.error(image());
      await act(async () => { await vi.advanceTimersByTimeAsync(1000); });
      await act(async () => { fireEvent.error(image()); });
      expect(fetchCoverStatusMock).toHaveBeenCalledWith([1], expect.any(AbortSignal));
      expect(image()).toHaveAttribute("src", newURL);
    } finally {
      vi.useRealTimers();
      bounds.mockRestore();
    }
  });

  it("offers a retry after bounded status checks and displays the newly prepared collage", async () => {
    const bounds = mockFirstCoverInViewport();
    vi.useFakeTimers();
    try {
      const pending = { expected_version: "slow", state: "pending" as const, cell_count: 4 };
      fetchSummariesMock.mockResolvedValue([makeSummary({ cover_collage: pending })]);
      fetchCoverStatusMock.mockResolvedValue({ 1: pending });
      const { container } = await act(async () => renderCollections(<CollectionsContent />));
      await act(async () => { await vi.advanceTimersByTimeAsync(65000); });
      const retry = screen.getByRole("button", { name: "重试加载封面" });
      expect(screen.getByRole("link", { name: "穿透半导体迷雾" })).toBeInTheDocument();
      expect(container.querySelector(".collection-collage-image")).not.toBeInTheDocument();
      const url = "/api/v1/collections/cover-image/1/prepared.jpg";
      fetchCoverStatusMock.mockResolvedValue({ 1: { expected_version: "slow", state: "ready", url } });
      await act(async () => { fireEvent.click(retry); });
      expect(container.querySelector(".collection-collage-image")).toHaveAttribute("src", url);
      expect(screen.queryByRole("button", { name: "重试加载封面" })).not.toBeInTheDocument();
    } finally {
      vi.useRealTimers();
      bounds.mockRestore();
    }
  });

  it("searches by title and restores the full list after clearing", async () => {
    const user = userEvent.setup();
    renderCollections(<CollectionsContent />);
    await screen.findAllByRole("link", { name: "穿透半导体迷雾" });

    const input = screen.getByRole("searchbox", { name: "按清单标题搜索" });
    await user.type(input, "芯片");
    await waitFor(() => {
      expect(fetchSummariesMock).toHaveBeenLastCalledWith("芯片");
    });

    await user.click(screen.getByRole("button", { name: "清空搜索并恢复列表" }));
    await waitFor(() => {
      expect(input).toHaveValue("");
    });
    // 清空后恢复完整列表（命中缓存或重新读取都应可见）。
    await screen.findAllByRole("link", { name: "穿透半导体迷雾" });
  });

  it("shows the import entry when no collections exist", async () => {
    fetchSummariesMock.mockResolvedValue([]);
    renderCollections(<CollectionsContent />);

    expect(
      await screen.findByText("还没有导入任何清单"),
    ).toBeInTheDocument();
    const emptyImport = screen.getAllByRole("button", { name: "导入清单" });
    expect(emptyImport.length).toBeGreaterThan(0);
  });

  it("offers one inline import without opening a dialog", async () => {
    renderCollections(<CollectionsContent />);
    await screen.findByRole("link", { name: "穿透半导体迷雾" });
    const header = screen.getByRole("banner");
    expect(within(header).getByRole("heading", { name: "播客清单" })).toBeInTheDocument();
    expect(within(header).getByLabelText("小宇宙清单链接")).toBeInTheDocument();
    expect(within(header).getByRole("button", { name: "导入清单" })).toBeDisabled();
    expect(screen.getAllByLabelText("小宇宙清单链接")).toHaveLength(1);
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });
});

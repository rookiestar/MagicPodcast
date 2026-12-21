import { act, fireEvent, render as renderView, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import EpisodeDetailPage from "../EpisodeDetailPage";
import { CompletionUndoProvider } from "../CompletionUndoProvider";
import { SearchProvider, useSearch } from "@/contexts/SearchContext";
import { navigate, useLocationHref } from "@/lib/navigation";
import type { ConsumptionItem } from "@/types/consumption";

const mocks = vi.hoisted(() => ({
  getItem: vi.fn(), markRead: vi.fn(), replace: vi.fn(),
  setQueue: vi.fn(), undoCompletion: vi.fn(),
}));
vi.mock("next/navigation", () => ({ usePathname: () => window.location.pathname, useRouter: () => ({ replace: mocks.replace }) }));
vi.mock("@/components/layout/PageLayout", () => ({ default: ({ children }: { children: React.ReactNode }) => children }));
vi.mock("@/lib/api/consumption", () => ({
  consumptionApi: {
    getItem: mocks.getItem, markRead: mocks.markRead,
    setQueue: mocks.setQueue, undoCompletion: mocks.undoCompletion,
  },
  getConsumptionErrorDetails: (error: { status?: number }) => error,
  requiresFocusConfirmation: () => false,
  isCompletionUndoConflict: () => false,
  isCompletionUndoExpired: () => false,
}));
vi.mock("../ConsumptionDetailPanel", () => ({
  default: ({ item, routeState, onClose, onMove }: {
    item: ConsumptionItem;
    routeState: { tab: string };
    onClose: () => void;
    onMove: (item: ConsumptionItem, target: "done") => void;
  }) => (
    <section aria-label="单集内容">
      {item.episode_title} · {routeState.tab}
      <button onClick={onClose}>返回列表</button>
      {item.queue_state === "done" ? <span>Done</span> : (
        <button onClick={() => onMove(item, "done")}>标记完成</button>
      )}
    </section>
  ),
}));
vi.mock("../FocusLimitDialog", () => ({ default: () => null }));

function item(id: number) { return { episode_id: id, episode_title: `单集 ${id}`, queue_state: null }; }
const render = (view: React.ReactNode) =>
  renderView(<CompletionUndoProvider>{view}</CompletionUndoProvider>);
beforeEach(() => { mocks.getItem.mockReset(); mocks.markRead.mockReset(); window.history.replaceState({}, "", "/episodes/42?tab=notes"); });

describe("independent episode page", () => {
  it("offers the same undo from a direct detail and refreshes the restored episode", async () => {
    mocks.getItem.mockResolvedValue(item(42));
    mocks.setQueue.mockResolvedValue({
      ...item(42),
      queue_state: "done",
      completion_undo: {
        token: "episode-undo",
        expires_at: new Date(Date.now() + 5_000).toISOString(),
      },
    });
    mocks.undoCompletion.mockResolvedValue({ queues: {} });
    render(<EpisodeDetailPage />);

    fireEvent.click(await screen.findByRole("button", { name: "标记完成" }));
    const undo = await screen.findByRole("button", { name: "撤销完成 单集 42" });
    expect(screen.getByRole("region", { name: "单集内容" })).toHaveTextContent("Done");
    fireEvent.click(undo);

    expect(await screen.findByRole("button", { name: "标记完成" })).toBeInTheDocument();
    expect(mocks.undoCompletion).toHaveBeenCalledWith(42, "episode-undo");
  });

  it("reads an unassigned episode directly by ID and restores the requested tab", async () => {
    mocks.getItem.mockResolvedValue(item(42));
    render(<EpisodeDetailPage />);
    expect(await screen.findByRole("region", { name: "单集内容" })).toHaveTextContent("单集 42 · notes");
    expect(mocks.getItem).toHaveBeenCalledWith(42);
    expect(mocks.markRead).not.toHaveBeenCalled();
  });

  it("marks a workbench link as read and removes the one-shot flag", async () => {
    window.history.replaceState(
      {},
      "",
      "/episodes/42?from=discovery&mark_read=1&return_page=2",
    );
    mocks.getItem.mockResolvedValue(item(42));
    mocks.markRead.mockResolvedValue({ ...item(42), read_at: "2026-09-13T11:00:00Z" });

    render(<EpisodeDetailPage />);
    await screen.findByRole("region", { name: "单集内容" });
    await waitFor(() => expect(mocks.markRead).toHaveBeenCalledWith(42));
    expect(window.location.search).toBe("?from=discovery&return_page=2");
  });
  it("closes a direct workbench URL back to its discovery page and filter", async () => {
    window.history.replaceState({}, "", "/episodes/42?from=discovery&return_page=2&return_filter=unread");
    mocks.getItem.mockResolvedValue(item(42));
    render(<EpisodeDetailPage />);
    fireEvent.click(await screen.findByRole("button", { name: "返回列表" }));
    expect(window.location.pathname + window.location.search).toBe("/discovery?filter=unread&page=2");
    expect(mocks.replace).toHaveBeenCalledWith("/discovery?filter=unread&page=2");
  });

  it.each(["/inbox", "/discovery?page=2", "/podcasts/7", "/search?q=abc"])(
    "keeps the current tab visible until %s replaces the episode page",
    async (target) => {
      mocks.getItem.mockResolvedValue(item(42));
      render(<EpisodeDetailPage />);
      const panel = await screen.findByRole("region", { name: "单集内容" });
      act(() => {
        window.history.replaceState({}, "", target);
        window.dispatchEvent(new PopStateEvent("popstate"));
      });
      expect(screen.queryByText("单集地址无效。")).not.toBeInTheDocument();
      expect(panel).toBeInTheDocument();
      expect(panel).toHaveTextContent("单集 42 · notes");
    },
  );

  it("restores the episode behind the drawer after a different episode replaced it", async () => {
    function Screen({ page }: { page: number }) {
      const { openSearch, isSearchOpen, closeSearch } = useSearch();
      return (
        <>
          <button onClick={openSearch}>搜索</button>
          {isSearchOpen && <button onClick={closeSearch}>关闭搜索</button>}
          <EpisodeDetailPage key={page} />
        </>
      );
    }
    function App() {
      const href = useLocationHref();
      // Simulate Next replacing the page tree on a link and restoring it on back.
      return <SearchProvider><Screen page={href.startsWith("/episodes/43") ? 43 : 42} /></SearchProvider>;
    }
    mocks.getItem.mockResolvedValueOnce(item(42)).mockResolvedValueOnce(item(43));
    render(<App />);
    expect(await screen.findByRole("region", { name: "单集内容" })).toHaveTextContent("单集 42 · notes");
    fireEvent.click(screen.getByRole("button", { name: "搜索" }));
    await screen.findByRole("button", { name: "关闭搜索" });

    act(() => {
      window.history.pushState({}, "", "/episodes/43?from=search");
      window.dispatchEvent(new Event("magicpodcast-navigation"));
    });
    expect(await screen.findByRole("region", { name: "单集内容" })).toHaveTextContent("单集 43");
    act(() => { window.history.back(); });
    await screen.findByRole("button", { name: "关闭搜索" });
    expect(await screen.findByRole("region", { name: "单集内容" })).toHaveTextContent("单集 42 · notes");
    fireEvent.click(screen.getByRole("button", { name: "关闭搜索" }));
    await waitFor(() => expect(window.location.pathname + window.location.search).toBe("/episodes/42?tab=notes"));
    expect(mocks.getItem.mock.calls.map(([id]) => id)).toEqual([42, 43]);
  });

  it("never fetches a guessed ID for an invalid resource address", async () => {
    window.history.replaceState({}, "", "/episodes/42bad");
    render(<EpisodeDetailPage />);
    expect(await screen.findByRole("alert")).toHaveTextContent("单集地址无效");
    expect(mocks.getItem).not.toHaveBeenCalled();
  });
  it("ignores an earlier episode response that arrives after navigation", async () => {
    let resolveOld: (value: ReturnType<typeof item>) => void = () => {};
    mocks.getItem.mockImplementation((id: number) => id === 42 ? new Promise((resolve) => { resolveOld = resolve; }) : Promise.resolve(item(id)));
    render(<EpisodeDetailPage />);
    act(() => { navigate("/episodes/43?tab=transcript"); });
    expect(await screen.findByRole("region", { name: "单集内容" })).toHaveTextContent("单集 43 · transcript");
    await act(async () => { resolveOld(item(42)); });
    expect(screen.getByRole("region", { name: "单集内容" })).toHaveTextContent("单集 43 · transcript");
  });
  it("keeps the target on failure and retries only its read", async () => {
    mocks.getItem.mockRejectedValueOnce({ status: 503 }).mockResolvedValue(item(42));
    render(<EpisodeDetailPage />);
    expect(await screen.findByRole("alert")).toHaveTextContent("单集读取失败");
    expect(window.location.search).toBe("?tab=notes");
    fireEvent.click(screen.getByRole("button", { name: "重试" }));
    expect(await screen.findByRole("region", { name: "单集内容" })).toHaveTextContent("单集 42 · notes");
  });
});

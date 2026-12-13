import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { searchApi } from "@/lib/api";
import { getSearchHistory } from "@/lib/searchHistoryState";
import SearchSidebar from "../SearchSidebar";

vi.mock("@/lib/api", () => ({
  searchApi: { search: vi.fn() },
}));

const search = vi.mocked(searchApi.search);
const emptyPage = { page: 1, page_size: 20, total: 0, total_pages: 0 };

describe("SearchSidebar input method composition", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    const storage = new Map<string, string>();
    vi.stubGlobal("localStorage", {
      getItem: (key: string) => storage.get(key) ?? null,
      setItem: (key: string, value: string) => storage.set(key, value),
    });
    window.history.replaceState({}, "", "/search");
    search.mockReset().mockResolvedValue({
      data: {
        podcasts: [],
        episodes: [],
        pagination: { podcasts: emptyPage, episodes: emptyPage },
      },
    });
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
    expect(search.mock.calls.map(([params]) => params.q)).toEqual(["埃森哲"]);
  });
});

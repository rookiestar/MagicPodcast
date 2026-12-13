import { expect, it, vi } from "vitest";
import { readSearchReturn, saveSearchReturn } from "@/lib/searchReturnState";
import { createEmptySearchData } from "@/lib/searchSidebarState";

it("keeps the ten latest saved lists on their own history entries", () => {
  const sameUrl = "/search?q=repeated";
  const entries = Array.from({ length: 11 }, () => {
    window.history.pushState({}, "", sameUrl);
    const results = createEmptySearchData();
    expect(readSearchReturn(sameUrl)).toBeUndefined();
    saveSearchReturn(results);
    return { state: window.history.state, results };
  });

  entries.forEach(({ state, results }, index) => {
    window.history.replaceState(state, "", sameUrl);
    expect(readSearchReturn(sameUrl)).toBe(index === 0 ? undefined : results);
    expect(readSearchReturn("/search?q=different")).toBeUndefined();
  });

  const replace = vi.spyOn(window.history, "replaceState");
  try {
    const updatedResults = createEmptySearchData();
    saveSearchReturn(updatedResults);
    expect(readSearchReturn(sameUrl)).toBe(updatedResults);
    expect(replace).not.toHaveBeenCalled();
  } finally {
    replace.mockRestore();
  }
});

import { describe, expect, it } from "vitest";
import {
  addToSearchHistory,
  clearSearchHistory,
  getSearchHistory,
} from "../searchHistoryState";

describe("searchHistoryState", () => {
  it("deduplicates and caps search history", () => {
    ["a", "b", "c", "d", "e", "f"].forEach(addToSearchHistory);

    expect(addToSearchHistory("c")).toEqual(["c", "f", "e", "d", "b", "a"]);
    expect(addToSearchHistory("g")).toEqual(["g", "c", "f", "e", "d", "b"]);
    expect(getSearchHistory()).toEqual(["g", "c", "f", "e", "d", "b"]);
  });

  it("ignores invalid local storage content", () => {
    localStorage.setItem("podcast_search_history", '{"bad":true}');

    expect(getSearchHistory()).toEqual([]);
  });

  it("clears saved search history", () => {
    addToSearchHistory("科技");
    clearSearchHistory();

    expect(getSearchHistory()).toEqual([]);
  });
});

import { render } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { SearchProvider } from "@/contexts/SearchContext";
import PodcastsLoading from "../PodcastsLoading";

describe("podcasts route loading shell", () => {
  it("uses the editorial background from the first rendered frame", () => {
    const { container } = render(
      <SearchProvider>
        <PodcastsLoading />
      </SearchProvider>,
    );

    expect(container.querySelector(".editorial-page-shell.podcast-library-shell")).toBeTruthy();
    expect(container.querySelector(".bg-slate-50")).toBeNull();
    expect(container.querySelector('[data-editorial-page-fallback]')).toBeTruthy();
  });

  it("keeps the real page title, filter reservation and card skeleton in one layout", () => {
    const { container } = render(
      <SearchProvider>
        <PodcastsLoading />
      </SearchProvider>,
    );

    const titles = container.querySelectorAll("h1");
    expect(titles.length).toBeGreaterThan(0);
    expect(titles[0].textContent).toBe("我的播客");
    expect(container.querySelector(".podcast-library-filters.is-pending")).toBeTruthy();
    expect(container.querySelector(".podcast-library-card.is-skeleton")).toBeTruthy();
    // 骨架不冒充可交互控件：没有真的筛选/排序按钮。
    expect(container.querySelector('.podcast-library-filters button')).toBeNull();
    expect(container.querySelector('.podcast-library-filters.is-pending [role="button"]')).toBeNull();
  });
});

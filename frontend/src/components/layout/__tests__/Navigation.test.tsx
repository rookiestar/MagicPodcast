import { fireEvent, render, screen } from "@testing-library/react";
import { renderToString } from "react-dom/server";
import { describe, expect, it, vi } from "vitest";
import AppNavbar from "../AppNavbar";
import MobileBottomNav from "../MobileBottomNav";
import ManagementShell, { isManagementPath } from "../ManagementShell";
import PageToolbar from "../PageToolbar";

vi.mock("next/navigation", () => ({
  usePathname: () => "/",
}));

vi.mock("@/contexts/SearchContext", () => ({
  useSearch: () => ({
    isSearchOpen: false,
    openSearch: vi.fn(),
    closeSearch: vi.fn(),
  }),
}));

vi.mock("@/lib/api/consumption", () => ({
  consumptionApi: {
    getSummary: vi.fn().mockResolvedValue({
      counts: { inbox: 0, focus: 1, someday: 0, done: 4 },
      focus_limit: 7,
      focus_over_limit: false,
    }),
  },
}));

const forbiddenEmoji = ["🏠", "🎙️", "🏷️", "⚡", "📥", "🔍", "🔄"];

describe("global navigation", () => {
  it("enables both search buttons only once clicks can open the drawer", () => {
    const open = vi.fn();
    const nav = (
      <>
        <AppNavbar onSearchClick={open} />
        <MobileBottomNav onSearchClick={open} />
      </>
    );
    const root = document.createElement("div");
    root.innerHTML = renderToString(nav);
    const buttons = root.querySelectorAll('button[aria-label="搜索"]');
    expect(buttons).toHaveLength(2);
    for (const button of buttons) expect(button).toBeDisabled();
    render(nav, { container: root, hydrate: true });
    for (const button of buttons) {
      expect(button).toBeEnabled();
      fireEvent.click(button);
    }
    expect(open).toHaveBeenCalledTimes(2);
  });

  it("keeps core features reachable with one desktop Inbox and six mobile destinations", async () => {
    const { container } = render(
      <>
        <AppNavbar syncStatus={{ isSyncing: false }} />
        <MobileBottomNav />
      </>,
    );

    for (const label of ["首页", "播客", "专家库", "管理"]) {
      expect(screen.getAllByRole("link", { name: label })).toHaveLength(2);
    }
    for (const label of ["导入", "工作流"]) {
      expect(screen.queryByRole("link", { name: label })).not.toBeInTheDocument();
    }
    expect(screen.getAllByRole("link", { name: "Inbox" })).toHaveLength(2);
    expect(screen.getAllByRole("button", { name: "搜索" })).toHaveLength(2);
    expect(await screen.findByTitle("0 项待处理")).toHaveTextContent("0");
    const desktopSearch = container.querySelector(".app-navbar-search");
    expect(desktopSearch).not.toBeNull();
    expect(desktopSearch).toHaveTextContent("");
    expect(desktopSearch?.querySelector("svg")).toHaveAttribute(
      "aria-hidden",
      "true",
    );
    const desktopActions = Array.from(
      container.querySelectorAll(".app-navbar-actions > *"),
    ).map((item) => item.getAttribute("aria-label") ?? item.textContent);
    expect(desktopActions).toEqual(["未同步", "搜索", "Inbox"]);
    expect(
      container.querySelector(
        ".mobile-bottom-nav > div > .mobile-global-search",
      ),
    ).not.toBeNull();
    const mobileItems = Array.from(
      container.querySelectorAll(".mobile-bottom-nav > div > *"),
    ).map((item) => item.getAttribute("aria-label") ?? item.textContent);
    expect(mobileItems).toEqual([
      "首页",
      "播客",
      "专家库",
      "管理",
      "搜索",
      "Inbox",
    ]);
    expect(screen.getAllByRole("link", { name: "首页" })[0]).toHaveAttribute(
      "aria-current",
      "page",
    );
    for (const emoji of forbiddenEmoji) {
      expect(container).not.toHaveTextContent(emoji);
    }
  });

  it("groups workflow, subscription care zones and grant under one management shell", () => {
    const { container } = render(<ManagementShell current="/import" title="导入订阅">管理分区</ManagementShell>);
    expect(screen.getByRole("link", { name: "导入订阅" })).toHaveAttribute("aria-current", "page");
    for (const [label, href] of [
      ["工作流", "/workflows"],
      ["同步节目", "/sync"],
      ["历史补录", "/backfill"],
      ["标签管理", "/tags"],
      ["转写音频", "/audio"],
      ["AI 用量与额度", "/admin"],
    ] as const) {
      expect(screen.getByRole("link", { name: label })).toHaveAttribute("href", href);
    }
    expect(
      container.querySelectorAll("nav[aria-label='管理分区'] [aria-current='page']"),
    ).toHaveLength(1);
    expect(screen.getByRole("heading", { name: "管理" })).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "导入订阅" })).toBeInTheDocument();
  });

  it("marks every management zone path as current under the 管理 entry", () => {
    expect(isManagementPath("/workflows")).toBe(true);
    expect(isManagementPath("/workflows/42/reports/123")).toBe(true);
    expect(isManagementPath("/import")).toBe(true);
    expect(isManagementPath("/sync")).toBe(true);
    expect(isManagementPath("/backfill")).toBe(true);
    expect(isManagementPath("/audio")).toBe(true);
    expect(isManagementPath("/tags")).toBe(true);
    expect(isManagementPath("/admin")).toBe(true);
    expect(isManagementPath("/imported")).toBe(false);
    expect(isManagementPath("/synthesis")).toBe(false);
  });

  it("gives editorial page headers a shared alignment contract", () => {
    const { container } = render(
      <PageToolbar
        breadcrumbs={[{ label: "返回列表", href: "/podcasts" }]}
        title="我的订阅"
        description="共 4 个节目"
        className="editorial-page-toolbar"
      />,
    );

    expect(container.querySelector(".page-toolbar-desktop")).toHaveClass(
      "editorial-inset-rule",
    );
    expect(screen.getAllByRole("heading", { name: "我的订阅" })[1]).toHaveClass(
      "editorial-section-title",
    );
    expect(container.querySelector(".page-toolbar-title-group")).not.toBeNull();
    expect(screen.getByRole("link", { name: "返回列表" })).toHaveAttribute(
      "href",
      "/podcasts",
    );
  });
});

import { render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import AppNavbar from "../AppNavbar";
import MobileBottomNav from "../MobileBottomNav";
import ManagementNav, { isManagementPath } from "../ManagementNav";
import PageToolbar from "../PageToolbar";

vi.mock("next/navigation", () => ({
  usePathname: () => "/",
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
  it("keeps core features reachable with one desktop Inbox and five mobile destinations", async () => {
    const { container } = render(
      <>
        <AppNavbar syncStatus={{ isSyncing: false }} />
        <MobileBottomNav />
      </>,
    );

    for (const label of ["首页", "播客", "标签", "管理"]) {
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
      "标签",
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

  it("groups imports, workflow details and grant calibration under management", () => {
    const { container } = render(<ManagementNav current="/import" />);
    expect(screen.getByRole("link", { name: "导入" })).toHaveAttribute("aria-current", "page");
    expect(screen.getByRole("link", { name: "工作流" })).toHaveAttribute("href", "/workflows");
    expect(screen.getByRole("link", { name: "OpenAI 赠额" })).toHaveAttribute("href", "/admin");
    expect(container.querySelectorAll('[aria-current="page"]')).toHaveLength(1);
    expect(isManagementPath("/workflows/42/reports/123")).toBe(true);
    expect(isManagementPath("/imported")).toBe(false);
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

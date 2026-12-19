import { render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

// PageLayout passthrough: surfaces rootClassName / className so the editorial
// chrome contract is observable. #696 方案 A：工具栏标题条取消，分区标题行由
// ManagementShell 承担。
vi.mock("@/components/layout/PageLayout", () => ({
  default: ({ rootClassName, className, children }: any) => (
    <div className={rootClassName}>
      <div className={className}>{children}</div>
    </div>
  ),
}));

// Drive the page chrome without engaging SSE / localStorage (those flows are
// covered by page.test.tsx). We only need the shell + panel to mount.
vi.mock("@/hooks/useSyncLogSession", () => ({
  useSyncLogSession: () => ({
    logs: [],
    logMode: "import",
    filter: "all",
    setFilter: vi.fn(),
    restoredMode: null,
    stats: {
      total: 0,
      success: 0,
      errors: 0,
      skips: 0,
      skipNoUpdate: 0,
      pending: 0,
    },
    filteredLogs: [],
    addLog: vi.fn(),
    startLogSession: vi.fn(),
    clearLogSession: vi.fn(),
  }),
}));

vi.mock("@/hooks/useStableLogScroll", () => ({
  useStableLogScroll: () => ({
    autoScroll: true,
    logContainerRef: { current: null },
    logEndRef: { current: null },
    handleLogScroll: vi.fn(),
    resetLogScroll: vi.fn(),
    resumeAutoScroll: vi.fn(),
  }),
}));

vi.mock("@/hooks/useImportSyncOperations", () => ({
  useImportSyncOperations: () => ({
    file: null,
    importing: false,
    handleFileChange: vi.fn(),
    handleImport: vi.fn(),
  }),
}));

import ImportPage from "../ImportPageClient";

describe("import page editorial chrome (#53, #696)", () => {
  it("does not repeat the global home navigation in the page", () => {
    render(<ImportPage />);

    expect(screen.queryByRole("link", { name: "返回首页" })).not.toBeInTheDocument();
  });

  it("adopts the editorial shell and import-page scope classes without a duplicate toolbar", () => {
    const { container } = render(<ImportPage />);
    expect(container.querySelector(".editorial-page-shell")).toBeTruthy();
    expect(container.querySelector(".import-page")).toBeTruthy();
    // 全宽重复「管理」标题条取消；分区标题行由 ManagementShell 提供。
    expect(container.querySelector(".editorial-page-toolbar")).toBeNull();
    expect(screen.getByRole("heading", { name: "导入订阅" })).toBeTruthy();
    // 五区导航恰有一个当前分区。
    const zoneNav = container.querySelector("nav[aria-label='管理分区']");
    expect(zoneNav).toBeTruthy();
    expect(
      zoneNav!.querySelectorAll("[aria-current='page']"),
    ).toHaveLength(1);
    expect(screen.getByRole("link", { name: "导入订阅" })).toHaveAttribute(
      "aria-current",
      "page",
    );
  });

  it("renders the import panel and log column without the second-level tabs", () => {
    const { container } = render(<ImportPage />);
    expect(screen.queryByRole("tab", { name: "导入 OPML" })).not.toBeInTheDocument();
    expect(screen.queryByRole("tab", { name: "同步已关注节目" })).not.toBeInTheDocument();
    expect(screen.getByLabelText("选择 OPML 文件")).toBeEnabled();
    expect(screen.queryByRole("button", { name: "开始导入" })).not.toBeInTheDocument();
    expect(container.querySelector(".import-workspace")).toBeTruthy();
    expect(container.querySelector(".import-operation-panel")).toBeTruthy();
    expect(container.querySelector(".import-log-column")).toBeTruthy();
  });
});

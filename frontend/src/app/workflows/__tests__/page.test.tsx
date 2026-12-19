import { act, fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import type { Workflow } from "@/types";

// PageLayout passthrough: surfaces rootClassName / className / toolbar.className
// + toolbar.rightContent so the editorial chrome contract is observable.
vi.mock("@/components/layout/PageLayout", () => ({
  default: ({ rootClassName, className, toolbar, children }: any) => (
    <div className={rootClassName}>
      {toolbar && (
        <div className={toolbar.className} data-testid="toolbar">
          {toolbar.breadcrumbs?.map((item: any) => (
            <a key={item.label} href={item.href}>
              {item.label}
            </a>
          ))}
          {toolbar.rightContent}
        </div>
      )}
      <div className={className}>{children}</div>
    </div>
  ),
}));

// Kill the dynamically-imported wizard modal in unit tests.
vi.mock("next/dynamic", () => ({ default: () => () => null }));

let workflowsValue: Workflow[] = [];
let paginationValue: { page: number; page_size: number; total: number; total_pages: number } | undefined = undefined;
let recentRunsErrorValue = false;
const mutate = vi.fn();
vi.mock("@/hooks/useWorkflowSWR", () => ({
  useWorkflows: () => ({
    workflows: workflowsValue,
    pagination: paginationValue,
    recentRunsError: recentRunsErrorValue,
    isLoading: false,
    isError: false,
    mutate,
  }),
}));

vi.mock("@/lib/api", () => ({ workflowApi: {} }));
vi.mock("@/lib/api/errorHandler", () => ({ showSuccess: vi.fn() }));
vi.mock("@/lib/confirmation", () => ({
  requestTypedConfirmation: vi.fn(() => null),
}));
vi.mock("@/components/common/PrefetchLink", () => ({
  default: ({ children, prefetchType, prefetchId, prefetch, ...rest }: any) => (
    <a {...rest}>{children}</a>
  ),
}));
vi.mock("@/components/ui/StatusBadge", () => ({
  JobStatusBadge: () => <span data-testid="job-status-badge" />,
  WorkflowStatusBadge: () => <span data-testid="status-badge" />,
}));
vi.mock("@/components/workflows/WorkflowActionMenu", () => ({
  default: () => <div data-testid="action-menu" />,
}));
vi.mock("@/components/workflows/WorkflowRecentRuns", () => ({
  default: ({ workflow, runsError, onRetry, onOpen }: any) => (
    <div data-testid="recent-runs" data-workflow={workflow.id} data-error={runsError ? "true" : "false"}>
      {runsError && <button onClick={onRetry}>重试读取执行历史</button>}
      <button onClick={(e) => onOpen?.(e)}>open-runs-{workflow.id}</button>
    </div>
  ),
}));
vi.mock("@/components/workflows/WorkflowDetailDrawer", () => ({
  default: ({ workflowId, onClose }: any) =>
    workflowId === null ? null : (
      <div data-testid="detail-drawer" data-workflow={workflowId}>
        <button onClick={onClose}>关闭执行详情</button>
      </div>
    ),
}));
vi.mock("@/lib/timeUtils", () => ({ formatDateTime: () => "时间" }));

import WorkflowsPage from "../page";

describe("workflows list editorial chrome (#53)", () => {
  it("does not repeat the global home navigation in the page toolbar", () => {
    render(<WorkflowsPage />);

    expect(screen.queryByRole("link", { name: "返回首页" })).not.toBeInTheDocument();
  });

  it("adopts the editorial shell, toolbar, section classes and a primary create button", () => {
    workflowsValue = [];
    const { container } = render(<WorkflowsPage />);

    expect(container.querySelector(".editorial-page-shell")).toBeTruthy();
    expect(container.querySelector(".workflow-page")).toBeTruthy();
    // #696 方案 A：全宽重复「管理」标题条取消，创建与排序移入分区标题行。
    expect(container.querySelector(".editorial-page-toolbar")).toBeNull();

    const createBtn = screen.getByRole("button", { name: "+ 创建工作流" });
    expect(createBtn.className).toContain("editorial-btn--primary");

    // Editorial empty state with a create CTA.
    const state = screen.getByText("暂无工作流").closest(".editorial-state");
    expect(state).toBeTruthy();
    expect(screen.getByRole("button", { name: "创建工作流" })).toBeTruthy();

    // Workflow sorting follows the established podcast sorting interaction.
    expect(container.querySelector(".podcast-sort-desktop")).toBeTruthy();
    expect(container.querySelector(".podcast-sort-desktop-icon")).toBeTruthy();
    expect(screen.getByRole("combobox", { name: "排序方式" })).toBeInTheDocument();

    const mobileSortButton = screen.getByRole("button", { name: "排序" });
    fireEvent.click(mobileSortButton);
    expect(
      screen.getByRole("dialog", { name: "排序方式" }),
    ).toBeInTheDocument();
    const nextExecutionOption = screen.getByRole("button", {
      name: "下次执行",
    });
    expect(nextExecutionOption).toBeInTheDocument();
    fireEvent.click(nextExecutionOption);
    expect(screen.getByRole("combobox", { name: "排序方式" })).toHaveValue(
      "execution",
    );
    expect(window.location.search).toBe("?sort_by=execution");
    window.history.replaceState({}, "", "/");
  });

  it("groups workflows by schedule and retains detail and execution actions", () => {
    workflowsValue = [
      {
        id: 1,
        name: "每日精选",
        description: "",
        schedule: "0 8 * * *",
        scope_type: "all_subscribed",
        scope_config: {},
        rules_config: {},
        is_enabled: true,
        stats: { total_jobs: 1, total_episodes: 2 },
      } as unknown as Workflow,
    ];
    render(<WorkflowsPage />);
    expect(screen.getByRole("region", { name: "每日工作流" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: /每日精选/ })).toHaveAttribute("href", "/workflows/1");
    expect(screen.getByRole("button", { name: "执行工作流：每日精选" })).toBeInTheDocument();
    expect(screen.getByTestId("action-menu")).toBeInTheDocument();
  });

  // ===== #698 详情抽屉：列表内打开、URL 同步、关闭回原行恢复焦点 =====
  const singleWorkflow = () => [
    {
      id: 7,
      name: "每周精选",
      description: "",
      schedule: "0 8 * * 4",
      scope_type: "all_subscribed",
      scope_config: {},
      rules_config: {},
      is_enabled: true,
      stats: { total_jobs: 3, total_episodes: 2 },
    } as unknown as Workflow,
  ];

  it("点击名称在列表内打开抽屉并同步 URL（可直达语义）", () => {
    workflowsValue = singleWorkflow();
    render(<WorkflowsPage />);

    fireEvent.click(screen.getByRole("link", { name: /每周精选/ }));

    expect(window.location.search).toBe("?dialog=detail&workflow=7");
    expect(screen.getByTestId("detail-drawer")).toHaveAttribute("data-workflow", "7");
    expect(screen.getByTestId("recent-runs")).toHaveAttribute("data-workflow", "7");
    window.history.replaceState({}, "", "/");
  });

  it("点击最近执行条同样打开抽屉；行内执行按钮与更多菜单不触发抽屉", async () => {
    workflowsValue = singleWorkflow();
    render(<WorkflowsPage />);

    // 行内「立即执行」与「更多」菜单独立，不连带打开详情。
    fireEvent.click(screen.getByRole("button", { name: "执行工作流：每周精选" }));
    fireEvent.click(screen.getByTestId("action-menu"));
    expect(screen.queryByTestId("detail-drawer")).toBeNull();
    expect(window.location.search).toBe("");

    fireEvent.click(screen.getByText("open-runs-7"));
    expect(screen.getByTestId("detail-drawer")).toHaveAttribute("data-workflow", "7");

    // 关闭抽屉：回原行（参数清除），焦点回到触发元素（本次是最近执行条按钮）。
    fireEvent.click(screen.getByText("关闭执行详情"));
    await act(async () => {});
    expect(window.location.search).toBe("");
    expect(document.activeElement).toBe(screen.getByRole("button", { name: "open-runs-7" }));
    expect(screen.queryByTestId("detail-drawer")).toBeNull();
    window.history.replaceState({}, "", "/");
  });

  it("批量读取失败时 bars 区局部降级并可重试（列表仍可操作）", () => {
    workflowsValue = singleWorkflow();
    recentRunsErrorValue = true;
    render(<WorkflowsPage />);

    expect(screen.getByTestId("recent-runs")).toHaveAttribute("data-error", "true");
    fireEvent.click(screen.getByText("重试读取执行历史"));
    expect(mutate).toHaveBeenCalled();
    // 列表本身仍可操作：名称、执行按钮仍在。
    expect(screen.getByRole("button", { name: "执行工作流：每周精选" })).toBeInTheDocument();
    recentRunsErrorValue = false;
    window.history.replaceState({}, "", "/");
  });

  it("总数与分页可核对：总数取自 pagination，翻页写入 page 参数", () => {
    workflowsValue = singleWorkflow();
    paginationValue = { page: 1, page_size: 20, total: 23, total_pages: 2 };
    render(<WorkflowsPage />);

    expect(screen.getByText(/第 1 \/ 2 页/)).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "下一页" }));
    expect(window.location.search).toBe("?page=2");
    window.history.replaceState({}, "", "/");
    paginationValue = undefined;
  });

  it("直达地址 ?dialog=detail&workflow=7 直接呈现抽屉", () => {
    workflowsValue = singleWorkflow();
    window.history.replaceState({}, "", "/workflows?dialog=detail&workflow=7");
    render(<WorkflowsPage />);

    expect(screen.getByTestId("detail-drawer")).toHaveAttribute("data-workflow", "7");
    window.history.replaceState({}, "", "/");
  });

  it("非法的抽屉地址参数被清理，不渲染抽屉", () => {
    workflowsValue = singleWorkflow();
    window.history.replaceState({}, "", "/workflows?dialog=detail&workflow=abc");
    render(<WorkflowsPage />);

    expect(screen.queryByTestId("detail-drawer")).toBeNull();
    window.history.replaceState({}, "", "/");
  });
});

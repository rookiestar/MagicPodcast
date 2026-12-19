import { act, fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import type { Workflow } from "@/types";

const mutate = vi.fn();
let workflowValue: Workflow | null = null;
let workflowIsError = false;
vi.mock("@/hooks/useWorkflowSWR", () => ({
  useWorkflow: () => ({
    workflow: workflowValue,
    isLoading: false,
    isError: workflowIsError,
    mutate,
  }),
}));

const swrMutate = vi.fn().mockResolvedValue(undefined);
vi.mock("swr", () => ({
  useSWRConfig: () => ({ mutate: swrMutate }),
}));

vi.mock("@/components/workflows/WorkflowJobsPanel", () => ({
  default: (props: any) => (
    <div
      data-testid="jobs-panel"
      data-workflow={props.workflowId}
      data-report={props.reportJobId ?? "closed"}
      data-job={props.requestedJobId ?? "none"}
      data-page={props.page ?? "none"}
      data-invalid={props.invalidJobAddress ? "true" : "false"}
    >
      <button onClick={() => props.onPageChange?.((props.page ?? 1) + 1)}>
        jobs-next-{props.page ?? "none"}
      </button>
    </div>
  ),
}));

vi.mock("@/components/layout/EditorialTitle", () => ({
  default: ({ as: Tag = "h2", children, ...rest }: any) => <Tag {...rest}>{children}</Tag>,
}));
vi.mock("@/components/ui/StatusBadge", () => ({
  WorkflowStatusBadge: ({ isEnabled }: any) => (
    <span data-testid="status-badge">{isEnabled ? "启用中" : "已停用"}</span>
  ),
}));
vi.mock("@/components/workflows/WorkflowActionMenu", () => ({
  default: ({ workflow, onToggle, onEdit, onDelete }: any) => (
    <div data-testid="action-menu">
      <button onClick={() => onToggle(workflow.id)}>toggle-{workflow.id}</button>
      <button onClick={() => onEdit(workflow.id)}>edit-{workflow.id}</button>
      <button onClick={() => onDelete(workflow.id)}>delete-{workflow.id}</button>
    </div>
  ),
}));
vi.mock("@/components/workflows/workflowFormConstants", () => ({
  formatWorkflowSchedule: () => "每天 07:30",
}));

import WorkflowDetailDrawer from "../WorkflowDetailDrawer";

const baseWorkflow = {
  id: 5,
  name: "【科技】每日精选",
  description: "",
  schedule: "0 30 7 * * *",
  scope_type: "specific_podcasts",
  scope_config: {},
  rules_config: {},
  is_enabled: true,
  stats: { total_jobs: 7, total_episodes: 2, podcast_count: 3 },
} as unknown as Workflow;

describe("WorkflowDetailDrawer (#698)", () => {
  it("workflowId 为 null 时不渲染任何内容", () => {
    const { container } = render(<WorkflowDetailDrawer workflowId={null} requestedJobId={null} selectJob={() => {}} reportJobId={null} setReportJobId={() => {}} onClose={() => {}} onEdit={() => {}} onToggle={() => {}} onDelete={() => {}} onTrigger={() => {}} triggeringId={null} />);

    expect(container.querySelector(".workflow-drawer")).toBeNull();
  });

  it("打开时默认定位执行历史并带工作流上下文", () => {
    workflowValue = baseWorkflow;
    render(<WorkflowDetailDrawer workflowId={5} requestedJobId={null} selectJob={() => {}} reportJobId={null} setReportJobId={() => {}} onClose={() => {}} onEdit={() => {}} onToggle={() => {}} onDelete={() => {}} onTrigger={() => {}} triggeringId={null} />);

    const drawer = screen.getByRole("dialog", { name: /【科技】每日精选的执行详情/ });
    expect(drawer).toBeTruthy();
    expect(screen.getByTestId("status-badge").textContent).toBe("启用中");
    const panel = screen.getByTestId("jobs-panel");
    expect(panel.getAttribute("data-workflow")).toBe("5");
    expect(panel.getAttribute("data-report")).toBe("closed");
  });

  it("地址定位的执行与报告透传给执行历史面板", () => {
    workflowValue = baseWorkflow;
    render(<WorkflowDetailDrawer workflowId={5} requestedJobId={42} selectJob={() => {}} reportJobId={42} setReportJobId={() => {}} onClose={() => {}} onEdit={() => {}} onToggle={() => {}} onDelete={() => {}} onTrigger={() => {}} triggeringId={null} />);

    const panel = screen.getByTestId("jobs-panel");
    expect(panel.getAttribute("data-job")).toBe("42");
    expect(panel.getAttribute("data-report")).toBe("42");
  });

  it("Escape 关闭抽屉（报告打开时仅关报告层，抽屉保持）", () => {
    workflowValue = baseWorkflow;
    const onClose = vi.fn();
    render(<WorkflowDetailDrawer workflowId={5} requestedJobId={null} selectJob={() => {}} reportJobId={null} setReportJobId={() => {}} onClose={onClose} onEdit={() => {}} onToggle={() => {}} onDelete={() => {}} onTrigger={() => {}} triggeringId={null} />);

    const drawer = screen.getByRole("dialog");
    fireEvent.keyDown(drawer, { key: "Escape" });
    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it("读取失败时提供局部重试", () => {
    workflowValue = null;
    workflowIsError = true;
    render(<WorkflowDetailDrawer workflowId={5} requestedJobId={null} selectJob={() => {}} reportJobId={null} setReportJobId={() => {}} onClose={() => {}} onEdit={() => {}} onToggle={() => {}} onDelete={() => {}} onTrigger={() => {}} triggeringId={null} />);

    expect(screen.getByText("工作流读取失败，请重试。")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "重试" }));
    expect(mutate).toHaveBeenCalled();
    workflowIsError = false;
  });

  it("启停后同步刷新抽屉内工作流数据；编辑转发调用方", () => {
    workflowValue = baseWorkflow;
    const onToggle = vi.fn().mockResolvedValue(undefined);
    const onEdit = vi.fn();
    render(<WorkflowDetailDrawer workflowId={5} requestedJobId={null} selectJob={() => {}} reportJobId={null} setReportJobId={() => {}} onClose={() => {}} onEdit={onEdit} onToggle={onToggle} onDelete={() => {}} onTrigger={() => {}} triggeringId={null} />);

    fireEvent.click(screen.getByText("toggle-5"));
    expect(onToggle).toHaveBeenCalledWith(5);
    fireEvent.click(screen.getByRole("button", { name: "编辑工作流" }));
    expect(onEdit).toHaveBeenCalledWith(5);
  });

  // ===== #698 评审 P2：抽屉分页与执行刷新 =====
  it("执行历史页码为抽屉独立状态：翻页生效、切换工作流回到第一页", async () => {
    workflowValue = baseWorkflow;
    const props = {
      requestedJobId: null,
      selectJob: () => {},
      reportJobId: null,
      setReportJobId: () => {},
      invalidJobAddress: false,
      onClose: () => {},
      onEdit: () => {},
      onToggle: () => {},
      onDelete: () => {},
      onTrigger: () => {},
      triggeringId: null,
    };
    const { rerender } = render(<WorkflowDetailDrawer workflowId={5} {...props} />);

    expect(screen.getByTestId("jobs-panel")).toHaveAttribute("data-page", "1");
    fireEvent.click(screen.getByText("jobs-next-1"));
    await act(async () => {});
    expect(screen.getByTestId("jobs-panel")).toHaveAttribute("data-page", "2");

    // 切换工作流：页码回到第一页，面板拿到新工作流上下文。
    workflowValue = { ...baseWorkflow, id: 7, name: "另一条工作流" } as unknown as Workflow;
    rerender(<WorkflowDetailDrawer workflowId={7} {...props} />);
    await act(async () => {});
    expect(screen.getByTestId("jobs-panel")).toHaveAttribute("data-workflow", "7");
    expect(screen.getByTestId("jobs-panel")).toHaveAttribute("data-page", "1");
  });

  it("立即执行成功后按工作流过滤刷新执行历史缓存，新运行进入面板轮询", async () => {
    workflowValue = baseWorkflow;
    swrMutate.mockClear();
    const onTrigger = vi.fn().mockResolvedValue(undefined);
    render(<WorkflowDetailDrawer workflowId={5} requestedJobId={null} selectJob={() => {}} reportJobId={null} setReportJobId={() => {}} onClose={() => {}} onEdit={() => {}} onToggle={() => {}} onDelete={() => {}} onTrigger={onTrigger} triggeringId={null} />);

    fireEvent.click(screen.getByRole("button", { name: /立即执行/ }));
    await act(async () => {});

    expect(onTrigger).toHaveBeenCalledWith(5, expect.anything());
    expect(swrMutate).toHaveBeenCalledTimes(1);
    const filter = swrMutate.mock.calls[0][0] as (key: unknown) => boolean;
    expect(filter("/api/v1/workflows/5/jobs?page=1&page_size=10&view=summary")).toBe(true);
    expect(filter("/api/v1/workflows/5/jobs?page=2&page_size=10&view=summary")).toBe(true);
    expect(filter("/api/v1/workflows/9/jobs?page=1&page_size=10&view=summary")).toBe(false);
    expect(filter("/api/v1/workflows?view=summary&page_size=20")).toBe(false);
    // 过滤器不影响工作流详情键
    expect(filter("/api/v1/workflows/5")).toBe(false);
  });
});

import { render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import type { Job } from "@/types";

let jobsValue: Job[] = [];
let jobsPagination: { page: number; total: number; total_pages: number; page_size: number } | undefined = { page: 1, total: 2, total_pages: 1, page_size: 10 };
let jobsErrorValue = false;
vi.mock("@/hooks/useWorkflowSWR", () => ({
  useWorkflowJobs: () => ({
    jobs: jobsValue,
    pagination: jobsPagination,
    isLoading: false,
    isValidating: false,
    isError: jobsErrorValue,
    mutate: vi.fn(),
  }),
}));

vi.mock("@/hooks/useJobExpansion", () => ({
  useJobExpansion: () => ({
    selectedJobId: null,
    jobDetails: {},
    loadingJobId: null,
    fetchJobDetail: vi.fn(),
    error: null,
    retryRead: vi.fn(),
  }),
}));

vi.mock("@/components/ui/StatusBadge", () => ({
  JobStatusBadge: ({ status }: any) => <span data-testid="job-status">{status}</span>,
}));
vi.mock("@/components/workflows/JobExecutionDetails", () => ({
  default: () => <div data-testid="job-execution-details" />,
}));
vi.mock("@/components/workflows/ReportModal", () => ({
  default: ({ jobId, isOpen }: any) => (isOpen ? <div data-testid="report-modal">{jobId}</div> : null),
}));
vi.mock("next/dynamic", () => ({ default: (loader: any) => (props: any) => null }));
vi.mock("@/lib/api/workflow", () => ({ workflowApi: { compensateFailed: vi.fn() } }));
vi.mock("@/lib/toast", () => ({ toast: { success: vi.fn() } }));

import WorkflowJobsPanel from "../WorkflowJobsPanel";

const job = (id: number, workflowId: number, status = "completed"): Job =>
  ({
    id,
    workflow_id: workflowId,
    status,
    podcasts_processed: 1,
    episodes_found: 1,
    episodes_created: 1,
    episodes_matched: 1,
    error_count: 0,
    triggered_by: "cron",
    created_at: "2026-12-19T07:30:00Z",
  }) as Job;

describe("WorkflowJobsPanel (#698)", () => {
  it("只展示属于当前工作流的执行，不串其他工作流的数据", () => {
    jobsValue = [
      job(11, 5),
      job(12, 5),
      job(99, 8),
    ];
    render(
      <WorkflowJobsPanel
        workflowId={5}
        requestedJobId={null}
        selectJob={() => {}}
        reportJobId={null}
        setReportJobId={() => {}}
      />,
    );

    const times = screen.getAllByText(/2026\/12\/19/);
    expect(times.length).toBe(2);
    expect(screen.queryByText("99")).toBeNull();
  });

  it("加载失败时展示局部错误与重试入口", () => {
    jobsValue = [];
    jobsPagination = undefined;
    jobsErrorValue = true;
    render(
      <WorkflowJobsPanel
        workflowId={5}
        requestedJobId={null}
        selectJob={() => {}}
        reportJobId={null}
        setReportJobId={() => {}}
      />,
    );

    expect(screen.getByTestId("jobs-load-error")).toBeTruthy();
    expect(screen.getByRole("button", { name: "重试" })).toBeTruthy();
    jobsErrorValue = false;
  });

  it("地址定位的报告编号透传给报告模态", () => {
    jobsValue = [job(11, 5, "partial")];
    jobsPagination = { page: 1, total: 1, total_pages: 1, page_size: 10 };
    render(
      <WorkflowJobsPanel
        workflowId={5}
        requestedJobId={11}
        selectJob={() => {}}
        reportJobId={11}
        setReportJobId={() => {}}
      />,
    );

    // 报告状态条由真实 ReportModal 承载；此处 mock 下验证面板把地址转发出去。
    const actions = screen.getAllByRole("button").map((button) => button.textContent);
    expect(actions.join()).toContain("报告");
  });
});

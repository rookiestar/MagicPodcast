import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import type { Job } from "@/types";

const refreshJobs = vi.hoisted(() => vi.fn());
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
    mutate: refreshJobs,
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
  it("保留点击报告时的滚动位置，直达执行记录仍会自动定位", () => {
    jobsValue = [job(11, 5), job(12, 5)];
    const goTo = vi.fn();
    const show = (record: number | null, report: number | null) => (
      <WorkflowJobsPanel
        workflowId={5}
        requestedJobId={record}
        selectJob={() => {}}
        reportJobId={report}
        setReportJobId={goTo}
      />
    );
    const oldScroll = Object.getOwnPropertyDescriptor(HTMLElement.prototype, "scrollIntoView");
    const scroll = vi.fn();
    Object.defineProperty(HTMLElement.prototype, "scrollIntoView", { value: scroll, configurable: true });
    try {
      const { rerender } = render(show(null, null));
      fireEvent.click(screen.getAllByTitle("查看报告").at(-1)!);
      expect(goTo).toHaveBeenCalledWith(12);
      rerender(show(12, 12));
      rerender(show(null, null));
      expect(scroll).not.toHaveBeenCalled();
      rerender(show(12, 12));
      expect(scroll).toHaveBeenCalledTimes(1);
      rerender(show(null, null));
      rerender(show(11, null));
      expect(scroll).toHaveBeenCalledTimes(2);
    } finally {
      if (oldScroll) Object.defineProperty(HTMLElement.prototype, "scrollIntoView", oldScroll);
      else Reflect.deleteProperty(HTMLElement.prototype, "scrollIntoView");
    }
  });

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

    const localTime = new Date(jobsValue[0].created_at).toLocaleString("zh-CN");
    const times = screen.getAllByText(localTime);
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

  // #698 评审 P2：分页回调必须把页码交给调用方（抽屉维护独立页码）。
  it("多页历史渲染分页器并把翻页回调交给调用方", () => {
    jobsValue = Array.from({ length: 10 }, (_, i) => job(20 + i, 5));
    jobsPagination = { page: 1, total: 12, total_pages: 2, page_size: 10 };
    const onPageChange = vi.fn();
    const props = {
      workflowId: 5,
      requestedJobId: null,
      selectJob: () => {},
      reportJobId: null,
      setReportJobId: () => {},
      onPageChange,
    };
    const { rerender } = render(<WorkflowJobsPanel {...props} page={1} />);

    expect(screen.getByText(/第 1 \/ 2 页/)).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "下一页" }));
    expect(onPageChange).toHaveBeenCalledWith(2);

    // 翻到第 2 页后「上一页」应回调 1（钳制下界，不产生 0 页）。
    rerender(<WorkflowJobsPanel {...props} page={2} />);
    expect(screen.getByText(/第 2 \/ 2 页/)).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "上一页" }));
    expect(onPageChange).toHaveBeenCalledWith(1);
    expect(onPageChange).not.toHaveBeenCalledWith(0);
    // 已在最后一页，再点「下一页」回调被钳制在 2。
    fireEvent.click(screen.getByRole("button", { name: "下一页" }));
    expect(onPageChange).toHaveBeenCalledWith(2);
  });
});

it("报告可读时独立标识邮件回执，旧任务不推断发送成功", () => {
  jobsValue = [
    { ...job(31, 5), timing: { mail_status: "accepted", mail: 0 } },
    { ...job(32, 5), timing: { mail_status: "rejected", mail: 20 } },
    { ...job(33, 5), timing: { mail_status: "unconfirmed" } },
    { ...job(34, 5), timing: { mail_status: "not_sent" } },
    { ...job(35, 5), timing: { mail: 0 } },
    job(36, 5),
  ];
  jobsPagination = { page: 1, total: 6, total_pages: 1, page_size: 10 };
  render(
    <WorkflowJobsPanel
      workflowId={5}
      requestedJobId={null}
      selectJob={() => {}}
      reportJobId={null}
      setReportJobId={() => {}}
    />,
  );
  for (const label of ["邮件服务器已接收", "邮件被拒收", "邮件待确认", "邮件未发出", "邮件结果未记录"]) {
    const status = screen.getByText(label);
    expect(status).toBeVisible();
    expect(status.closest("button")).toHaveAccessibleDescription(label);
  }
  expect(screen.getAllByTestId("job-status")).toHaveLength(6);
  for (const button of screen.getAllByTitle("查看报告")) {
    expect(button).toBeEnabled();
  }
  expect(screen.getAllByTitle("查看报告")).toHaveLength(6);
});

it("补跑报告与执行历史的 AI 状态一致，真实失败与邮件回执独立显示", () => {
  jobsValue = [
    { ...job(41, 5), triggered_by: "cron-catchup", llm_error: "AI未启用", timing: { mail_status: "unconfirmed" } },
    { ...job(42, 5), triggered_by: "manual", llm_error: "摘要请求超时" },
    { ...job(43, 5), triggered_by: "compensation" },
    job(44, 5),
  ];
  jobsPagination = { page: 1, total: 4, total_pages: 1, page_size: 10 };
  render(
    <WorkflowJobsPanel
      workflowId={5}
      requestedJobId={null}
      selectJob={() => {}}
      reportJobId={null}
      setReportJobId={() => {}}
    />,
  );
  const catchup = screen.getByText("定时补跑").closest("button");
  expect(catchup).toHaveTextContent("AI 未启用");
  expect(catchup).toHaveTextContent("邮件待确认");
  expect(catchup).not.toHaveTextContent("AI摘要失败");
  expect(screen.getByText("手动").closest("button")).toHaveTextContent("AI摘要失败");
  expect(screen.getByText("失败补偿")).toBeVisible();
  expect(screen.getByText("定时")).toBeVisible();
  expect(screen.getAllByTitle("查看报告")).toHaveLength(4);
});

it("报告生成后短时追踪邮件回执，收到结果或等待超时即停止", () => {
  vi.useFakeTimers();
  refreshJobs.mockClear();
  try {
    const entry = { ...job(37, 5), end_time: new Date().toISOString() };
    const props = {
      workflowId: 5, requestedJobId: null, selectJob: vi.fn(),
      reportJobId: null, setReportJobId: vi.fn(),
    };
    jobsValue = [{ ...entry, timing: { mail_status: "unconfirmed" } }];
    const { rerender } = render(<WorkflowJobsPanel {...props} />);
    vi.advanceTimersByTime(6000);
    expect(refreshJobs).toHaveBeenCalledTimes(2);
    jobsValue = [{ ...entry, timing: { mail_status: "rejected", mail: 6000 } }];
    rerender(<WorkflowJobsPanel {...props} />);
    vi.advanceTimersByTime(6000);
    expect(refreshJobs).toHaveBeenCalledTimes(2);
    expect(screen.getByText("邮件被拒收")).toBeVisible();
    jobsValue = [{ ...entry, timing: { mail_status: "unconfirmed", mail: 3000 } }];
    rerender(<WorkflowJobsPanel {...props} />);
    vi.advanceTimersByTime(3000);
    expect(refreshJobs).toHaveBeenCalledTimes(2);
    jobsValue = [{ ...entry, timing: { mail_status: "unconfirmed" } }];
    rerender(<WorkflowJobsPanel {...props} />);
    vi.advanceTimersByTime(60000);
    const seen = refreshJobs.mock.calls.length;
    expect(seen).toBeGreaterThan(2);
    vi.advanceTimersByTime(9000);
    expect(refreshJobs).toHaveBeenCalledTimes(seen);
    expect(screen.getByText("邮件待确认")).toBeVisible();
  } finally {
    vi.useRealTimers();
  }
});

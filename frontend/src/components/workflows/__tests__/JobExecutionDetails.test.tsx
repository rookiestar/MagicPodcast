import { render, screen } from "@testing-library/react";
import { expect, it } from "vitest";
import type { Job } from "@/types";
import JobExecutionDetails from "../JobExecutionDetails";

it("区分本地限速等待、实际请求和计划重试，保留旧记录的未知阶段", () => {
  const job = {
    id: 1270,
    executions: [
      {
        id: 1,
        podcast_id: 3,
        podcast_title: "示例节目",
        status: "failed",
        episodes_created: 0,
        episodes_matched: 0,
      },
    ],
    feed_attempts: [
      { id: 1, attempt_no: 1, podcast_id: 3, source_type: "primary", error_category: "timeout" },
      {
        id: 2,
        attempt_no: 2,
        podcast_id: 3,
        source_type: "alternative",
        error_category: "timeout",
        queue_ms: 14752,
        spacing_ms: 2017,
        request_ms: 3102,
        retry_wait_ms: 4031,
        retry_decision: "transient_backoff",
      },
      {
        id: 3,
        attempt_no: 3,
        podcast_id: 3,
        source_type: "alternative",
        error_category: "queue_timeout",
        failure_phase: "rate_wait",
        retry_decision: "queue_budget_exhausted",
        is_final_result: true,
      },
    ],
  } as unknown as Job;
  render(<JobExecutionDetails job={job} />);
  expect(screen.getByText(/排队 14752 毫秒.*限速等待 2017 毫秒.*请求 3102 毫秒.*4031 毫秒/)).toBeTruthy();
  expect(screen.getByText(/等待限速放行.*排队时间已用完/)).toBeTruthy();
  expect(screen.queryByText(/请求 0 毫秒/)).toBeNull();
});

it("按最终抓取记录区分历史未尝试、抓取中断和抓取后同步失败", () => {
  const job = {
    id: 12,
    executions: ["甲节目", "乙节目", "未开始样本", "旧版无明细", "等待超时样本", "缺少观测样本"].map((podcast_title, index) => ({
      id: index + 1,
      podcast_id: index + 1,
      podcast_title,
      status: "failed",
      feed_error_category: "unattempted",
      episodes_created: 0,
      episodes_matched: 0,
    })),
    feed_attempts: [
      { id: 1, podcast_id: 1, attempt_no: 1, source_type: "primary", error_category: "cancelled", is_final_result: true },
      { id: 2, podcast_id: 2, attempt_no: 1, source_type: "primary", error_category: "access_denied", http_status: 302 },
      { id: 3, podcast_id: 2, attempt_no: 2, source_type: "alternative", error_category: "none", http_status: 200, is_final_result: true },
      { id: 4, podcast_id: 3, attempt_no: 1, source_type: "unknown", error_category: "unattempted", is_final_result: true },
      { id: 5, podcast_id: 5, attempt_no: 1, source_type: "primary", error_category: "queue_timeout", is_final_result: true },
      { id: 6, podcast_id: 6, attempt_no: 1, source_type: "unknown", error_category: "not_observed", is_final_result: true },
    ],
  } as unknown as Job;

  const { container } = render(<JobExecutionDetails job={job} />);
  const result = (title: string) => screen.getByText(title).closest("summary")?.textContent;
  expect(result("甲节目")).toContain("抓取中断");
  expect(result("乙节目")).toContain("同步失败");
  expect(result("未开始样本")).toContain("未尝试");
  expect(result("旧版无明细")).toContain("未尝试");
  expect(container.textContent).toContain("抓取后同步失败 1 个");
  expect(result("等待超时样本")).toContain("本次等待来源超时");
  expect(result("缺少观测样本")).toContain("未尝试");
  expect(container.textContent).toContain("4 个未尝试");
});

it("按访问证据显示取消阶段，缺少分段时间的旧记录保留未知", () => {
  const attempts = [
    { source_type: "primary", error_category: "cancelled" },
    { source_type: "unknown", error_category: "unattempted", failure_phase: "not_observed", retry_decision: "non_retryable" },
    { source_type: "primary", error_category: "cancelled", failure_phase: "access_gate", queue_ms: 271, retry_decision: "caller_cancelled" },
    { source_type: "primary", error_category: "unattempted", failure_phase: "access_gate", queue_ms: 920, retry_decision: "batch_deadline" },
    { source_type: "primary", error_category: "cancelled", failure_phase: "request_sent" },
  ];
  const job = {
    id: 1276,
    executions: attempts.map((a, i) => ({
      id: i + 1, podcast_id: i + 1, podcast_title: "等待样本" + i,
      status: "failed", feed_error_category: a.error_category,
    })),
    feed_attempts: attempts.map((attempt, i) => ({
      ...attempt, id: i + 1, podcast_id: i + 1, attempt_no: 1, is_final_result: true,
    })),
  } as unknown as Job;
  render(<JobExecutionDetails job={job} />);
  const line = (i: number) => screen.getByText("等待样本" + i).closest("details")?.textContent;
  expect(line(0)).toContain("发出情况未知");
  expect(line(1)).toContain("发出情况未知");
  expect(line(1)).not.toContain("任务截止前未开始");
  expect(line(2)).toContain("未尝试");
  expect(line(2)).toMatch(/未发出请求.*排队 271 毫秒.*等待同源访问许可.*已主动取消任务/);
  expect(line(3)).toMatch(/已到任务截止时间.*未发出请求.*等待同源访问许可/);
  expect(line(4)).toContain("已发出请求");
});

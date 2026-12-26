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

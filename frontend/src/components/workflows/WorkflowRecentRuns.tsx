"use client";
// 列表页「最近 7 次执行」条（#698）：桌面渲染真实条数的执行竖条（旧→新），
// 成功/异常/执行中以形状+颜色双重区分；旁边显示最近一次文字结果。
// 数据来自列表接口批量附带的 recent_runs，不足七条按实际条数，绝不复制填满。
import type { Workflow, WorkflowRecentRun } from "@/types";
import { formatDateTime } from "@/lib/timeUtils";

const RUN_LABELS: Record<string, string> = {
  completed: "已完成",
  partial: "部分完成",
  failed: "执行失败",
  cancelled: "已终止",
  pending: "等待执行",
  running: "执行中",
  finalizing: "生成报告中",
};

export function recentRunLabel(status: string): string {
  return RUN_LABELS[status] ?? "状态待确认";
}

/** running/finalizing/pending 视为进行中，条形呈现等待形态。 */
export function isActiveRun(status: string): boolean {
  return status === "running" || status === "finalizing" || status === "pending";
}

/** 异常家族：部分完成/失败/终止。 */
export function isFailedRun(status: string): boolean {
  return status === "partial" || status === "failed" || status === "cancelled";
}

interface WorkflowRecentRunsProps {
  workflow: Pick<Workflow, "id" | "name" | "is_enabled" | "recent_runs" | "stats">;
  /** 列表级批量读取失败标记：bars 区局部降级并重试，不阻塞列表（#698）。 */
  runsError?: boolean;
  onRetry?: () => void;
  /** 点击条形/文字结果时打开执行详情（抽屉），事件向外层透传。 */
  onOpen?: (event: React.MouseEvent<HTMLButtonElement>, jobId: number) => void;
  /** 外部控制禁用（例如详情抽屉已在本行打开）。 */
  disabled?: boolean;
}

export default function WorkflowRecentRuns({
  workflow,
  runsError = false,
  onRetry,
  onOpen,
  disabled = false,
}: WorkflowRecentRunsProps) {
  const runs = workflow.recent_runs ?? [];

  const barTitle = (run: WorkflowRecentRun) =>
    `${formatDateTime(run.created_at)} · ${recentRunLabel(run.status)}${
      run.triggered_by === "manual" ? " · 手动" : ""
    }`;

  const handleClick = (event: React.MouseEvent<HTMLButtonElement>, jobId: number) => {
    event.preventDefault();
    event.stopPropagation();
    onOpen?.(event, jobId);
  };

  if (runsError) {
    return (
      <div className="workflow-rhythm-runs is-error">
        <span className="workflow-runs-text">执行历史读取失败</span>
        {onRetry && (
          <button
            type="button"
            className="editorial-quiet-action workflow-runs-retry"
            onClick={(event) => {
              event.preventDefault();
              event.stopPropagation();
              onRetry();
            }}
          >
            重试
          </button>
        )}
      </div>
    );
  }

  if (runs.length === 0) {
    return (
      <div className="workflow-rhythm-runs is-empty">
        <span className="workflow-runs-text">尚无执行记录</span>
      </div>
    );
  }

  const latest = runs[0];
  const latestLabel = recentRunLabel(latest.status);
  // 接口按新→旧返回；条形从左到右为旧→新（最新在右）。
  const chronological = [...runs].reverse();

  return (
    <div className="workflow-rhythm-runs" role="group" aria-label={`查看${workflow.name}的执行历史`}>
      <span className="workflow-runs-bars">
        {chronological.map(run => (
          <button key={run.id} type="button" disabled={disabled} title={barTitle(run)}
            aria-label={barTitle(run)} onClick={e => handleClick(e, run.id)}>
            <i data-status={run.status} data-active={isActiveRun(run.status) || undefined} />
          </button>
        ))}
      </span>
      <button type="button" disabled={disabled} title={barTitle(latest)}
        aria-label={`最近一次${latestLabel}，${formatDateTime(latest.created_at)}`} onClick={e => handleClick(e, latest.id)}>
      <span className="workflow-runs-text" data-tone={isFailedRun(latest.status) ? "warn" : isActiveRun(latest.status) ? "active" : "ok"}>
        {latestLabel}
        <small>最近一次 · {formatDateTime(latest.created_at)}</small>
      </span>
      </button>
    </div>
  );
}

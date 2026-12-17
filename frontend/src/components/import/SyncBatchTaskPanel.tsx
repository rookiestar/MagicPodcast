"use client";

// #603 T5：最近同步批量任务面板。轮询 /api/v1/sync/batch/latest 展示
// 状态、互斥计数、逐档进度；运行中可取消、结束后可重试（只补未完成档）。
// 视觉沿用导入页的 paper/ink 体系（editorial-* 与 slate 色阶）。

import { useCallback, useEffect, useRef, useState } from "react";
import { IconX, IconRefresh } from "@tabler/icons-react";
import EditorialTitle from "@/components/layout/EditorialTitle";
import { syncBatchApi, type SyncBatchTask, type SyncBatchTaskStatus } from "@/lib/api/syncBatch";

const STATUS_LABEL: Record<SyncBatchTaskStatus, string> = {
  queued: "排队中",
  running: "执行中",
  cancelling: "取消中",
  cancelled: "已取消",
  partial: "部分完成",
  failed: "失败",
  completed: "已完成",
};

const ACTIVE_STATUSES: ReadonlySet<SyncBatchTaskStatus> = new Set(["queued", "running", "cancelling"]);

const PODCAST_STATUS_LABEL: Record<string, string> = {
  pending: "待处理",
  running: "执行中",
  done: "已完成",
  no_update: "无更新",
  failed: "失败",
  skipped: "已跳过",
  restricted: "来源受限",
};

// 可重试档：未处理、失败或被跳过/受限（来源可能已恢复），与后端
// retryableBatchStatus 口径一致。
function countRetryable(task: SyncBatchTask): number {
  return task.podcast_progress.filter((row) => row.status !== "done" && row.status !== "no_update").length;
}

// refreshKey 变化（如「同步已关注节目」开始或结束）时立即重新查询，
// 让新建或复用的任务出现在面板里，运行中的取消入口可见。
export default function SyncBatchTaskPanel({ refreshKey = 0 }: { refreshKey?: number }) {
  const [task, setTask] = useState<SyncBatchTask | null>(null);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [expanded, setExpanded] = useState(false);
  const [actionPending, setActionPending] = useState(false);
  const timerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  const refresh = useCallback(async () => {
    try {
      const latest = await syncBatchApi.latest();
      setTask(latest);
      setLoadError(null);
    } catch (error) {
      setLoadError(error instanceof Error ? error.message : "查询同步任务失败");
    }
  }, []);

  useEffect(() => {
    void refresh();
  }, [refresh, refreshKey]);

  // 运行中每 3 秒轮询；结束后停止。
  useEffect(() => {
    if (!task || !ACTIVE_STATUSES.has(task.status)) return;
    timerRef.current = setTimeout(() => void refresh(), 3000);
    return () => {
      if (timerRef.current) clearTimeout(timerRef.current);
    };
  }, [task, refresh]);

  const onCancel = useCallback(async () => {
    if (!task) return;
    if (!window.confirm(`确定取消同步任务 #${task.id}？已提交的内容会保留，未完成节目不再处理。`)) return;
    setActionPending(true);
    try {
      setTask(await syncBatchApi.cancel(task.id));
    } catch (error) {
      setLoadError(error instanceof Error ? error.message : "取消失败");
    } finally {
      setActionPending(false);
      void refresh();
    }
  }, [task, refresh]);

  const onRetry = useCallback(async () => {
    if (!task) return;
    if (!window.confirm(`确定重试同步任务 #${task.id}？只补未完成节目，已完成节目保留。`)) return;
    setActionPending(true);
    try {
      setTask(await syncBatchApi.retry(task.id));
    } catch (error) {
      setLoadError(error instanceof Error ? error.message : "重试失败");
    } finally {
      setActionPending(false);
      void refresh();
    }
  }, [task, refresh]);

  if (!task && !loadError) return null;
  if (!task) {
    return (
      <p className="import-guidance-copy text-sm text-slate-500 dark:text-slate-400">{loadError}</p>
    );
  }

  const active = ACTIVE_STATUSES.has(task.status);
  const doneCount = task.total_podcasts - task.pending_podcasts;
  const percent = task.total_podcasts > 0 ? Math.round((doneCount / task.total_podcasts) * 100) : 0;
  const notable = task.podcast_progress.filter((row) => row.status !== "done" && row.status !== "no_update");

  return (
    <section
      className="import-guidance mt-4 border-t border-slate-200 pt-4 dark:border-slate-700"
      aria-label="最近同步批量任务"
    >
      <div className="flex items-baseline justify-between gap-2">
        <EditorialTitle as="h4" className="text-sm font-medium text-slate-900 dark:text-slate-100">
          最近同步任务 #{task.id}
        </EditorialTitle>
        <span
          className={`text-xs ${active ? "text-orange-600 dark:text-orange-400" : "text-slate-500 dark:text-slate-400"}`}
        >
          {STATUS_LABEL[task.status]}
        </span>
      </div>

      <div className="mt-2 grid grid-cols-2 gap-x-4 gap-y-1 text-xs text-slate-600 dark:text-slate-300 sm:grid-cols-3">
        <span>已处理 {doneCount}/{task.total_podcasts}（{percent}%）</span>
        <span>新增 {task.created_episodes} 集</span>
        <span>更新 {task.updated_episodes} 集</span>
        {task.failed_podcasts > 0 && <span className="text-red-600 dark:text-red-400">失败 {task.failed_podcasts} 档</span>}
        {task.skipped_podcasts > 0 && <span>跳过 {task.skipped_podcasts} 档</span>}
        {task.no_update_podcasts > 0 && <span>无更新 {task.no_update_podcasts} 档</span>}
        {task.pending_podcasts > 0 && <span>待处理 {task.pending_podcasts} 档</span>}
        {task.episode_errors > 0 && <span className="text-red-600 dark:text-red-400">单集错误 {task.episode_errors}</span>}
      </div>

      {active && (
        <div
          className="mt-2 h-1.5 w-full overflow-hidden rounded bg-slate-200 dark:bg-slate-700"
          role="progressbar"
          aria-valuenow={percent}
          aria-valuemin={0}
          aria-valuemax={100}
        >
          <div className="h-full bg-orange-500 transition-all" style={{ width: `${percent}%` }} />
        </div>
      )}

      {task.error_message && (
        <p className="mt-2 text-xs text-slate-500 dark:text-slate-400">{task.error_message}</p>
      )}

      <div className="mt-3 flex flex-wrap items-center gap-2">
        {(task.status === "running" || task.status === "queued") && (
          <button
            type="button"
            onClick={() => void onCancel()}
            disabled={actionPending}
            className="editorial-btn editorial-btn--secondary min-h-[44px] text-sm"
          >
            <IconX aria-hidden="true" />
            取消同步
          </button>
        )}
        {!active && countRetryable(task) > 0 && (
          <button
            type="button"
            onClick={() => void onRetry()}
            disabled={actionPending}
            className="editorial-btn editorial-btn--secondary min-h-[44px] text-sm"
          >
            <IconRefresh aria-hidden="true" />
            重试未完成项
          </button>
        )}
        {task.podcast_progress.length > 0 && (
          <button
            type="button"
            onClick={() => setExpanded((value) => !value)}
            aria-expanded={expanded}
            className="min-h-[44px] text-sm text-slate-600 underline decoration-dotted dark:text-slate-300"
          >
            {expanded ? "收起逐档进度" : `逐档进度（${notable.length} 档未完成/异常）`}
          </button>
        )}
      </div>

      {expanded && (
        <ul className="mt-2 max-h-64 space-y-1 overflow-y-auto text-xs text-slate-600 dark:text-slate-300">
          {task.podcast_progress.map((row) => (
            <li key={row.id} className="flex items-baseline justify-between gap-2">
              <span className="line-clamp-1">{row.title}</span>
              <span className={row.status === "failed" ? "text-red-600 dark:text-red-400" : ""}>
                {PODCAST_STATUS_LABEL[row.status] ?? row.status}
                {row.created ? ` +${row.created}` : ""}
                {row.updated ? ` ~${row.updated}` : ""}
                {row.errors ? ` ✕${row.errors}` : ""}
              </span>
            </li>
          ))}
        </ul>
      )}

      {loadError && <p className="mt-2 text-xs text-red-600 dark:text-red-400">{loadError}</p>}
    </section>
  );
}

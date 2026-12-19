"use client";

// #603 T5 / #700：最近同步批量任务面板。轮询 /api/v1/sync/batch/latest 展示
// 任务状态、已检查/总数、新增与更新集数、未完成数及原因；先列异常再展开
// 逐档进度（倒序日志由 SyncLogPanel 负责）。「尚无同步批量任务」（404）是
// 首次进入分区的常态：视为无任务静默呈现，只有读取失败才报错并提供重试。
// 运行中可取消（已提交内容保留）、结束后可重试（只补未完成档）。

import { useCallback, useEffect, useRef, useState } from "react";
import Link from "next/link";
import { IconX, IconRefresh, IconHistory } from "@tabler/icons-react";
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

// 状态主色：完成是绿、部分完成/失败是橙/红警示、活动态是进行色。
const STATUS_CHIP_CLASS: Record<SyncBatchTaskStatus, string> = {
  queued: "bg-slate-100 text-slate-600 dark:bg-slate-800 dark:text-slate-300",
  running: "bg-blue-100 text-blue-700 dark:bg-blue-900/30 dark:text-blue-300",
  cancelling: "bg-orange-100 text-orange-700 dark:bg-orange-900/30 dark:text-orange-300",
  cancelled: "bg-slate-100 text-slate-600 dark:bg-slate-800 dark:text-slate-300",
  partial: "bg-orange-100 text-orange-700 dark:bg-orange-900/30 dark:text-orange-300",
  failed: "bg-red-100 text-red-700 dark:bg-red-900/30 dark:text-red-300",
  completed: "bg-emerald-100 text-emerald-700 dark:bg-emerald-900/30 dark:text-emerald-300",
};

const METER_CLASS: Record<SyncBatchTaskStatus, string> = {
  queued: "bg-slate-400",
  running: "bg-[#c4552a]",
  cancelling: "bg-orange-500",
  cancelled: "bg-slate-400",
  partial: "bg-orange-500",
  failed: "bg-red-500",
  completed: "bg-emerald-500",
};

const ACTIVE_STATUSES: ReadonlySet<SyncBatchTaskStatus> = new Set(["queued", "running", "cancelling"]);

const PODCAST_STATUS_LABEL: Record<string, string> = {
  pending: "待处理",
  running: "执行中",
  done: "已完成",
  no_update: "无更新",
  failed: "抓取失败",
  skipped: "已跳过",
  restricted: "来源受限",
};

// 异常先行：失败/受限/跳过/未处理的档排在已完成与无更新之前（#700 AC3）。
const PROGRESS_SORT_ORDER: Record<string, number> = {
  failed: 0,
  restricted: 1,
  skipped: 2,
  pending: 3,
  running: 4,
  no_update: 5,
  done: 6,
};

// 可重试档：未处理、失败或被跳过/受限（来源可能已恢复），与后端
// retryableBatchStatus 口径一致。
function countRetryable(task: SyncBatchTask): number {
  return task.podcast_progress.filter((row) => row.status !== "done" && row.status !== "no_update").length;
}

// 从逐档进度统计「来源受限」等细分类别（后端汇总把受限并入 skipped，
// 原型要求两者分开陈述）。
function countByStatus(task: SyncBatchTask, status: string): number {
  return task.podcast_progress.filter((row) => row.status === status).length;
}

// refreshKey 变化（如「同步已关注节目」开始或结束）时立即重新查询，
// 让新建或复用的任务出现在面板里，运行中的取消入口可见。
export default function SyncBatchTaskPanel({ refreshKey = 0 }: { refreshKey?: number }) {
  const [task, setTask] = useState<SyncBatchTask | null>(null);
  const [phase, setPhase] = useState<"loading" | "ready" | "error">("loading");
  const [loadError, setLoadError] = useState<string | null>(null);
  const [expanded, setExpanded] = useState(false);
  const [actionPending, setActionPending] = useState(false);
  const timerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  const [readVersion, setReadVersion] = useState(0);
  const requestId = useRef(0);
  const refresh = useCallback(async () => {
    const id = ++requestId.current;
    try {
      const latest = await syncBatchApi.latest();
      if (id !== requestId.current) return;
      setTask(latest);
      setPhase("ready");
      setLoadError(null);
    } catch (error) {
      if (id !== requestId.current) return;
      // 保留已有任务数据（慢请求/瞬时失败不闪空面板），但失败一律进入
      // 错误态：无任务时不得继续伪装成「尚无同步批量任务」而隐藏重试
      // 入口（#705 评审）。404=尚无任务由 latest() 以成功路径返回，不经此处。
      setLoadError(error instanceof Error ? error.message : "查询同步任务失败");
      setPhase("error");
    } finally {
      if (id === requestId.current) setReadVersion(v => v + 1);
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
  }, [task, refresh, readVersion]);

  const onCancel = useCallback(async () => {
    if (!task) return;
    if (!window.confirm(`确定取消同步任务 #${task.id}？已提交的内容会保留，未完成节目不再处理。`)) return;
    setActionPending(true);
    try {
      setTask(await syncBatchApi.cancel(task.id));
      setPhase("ready");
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
      setPhase("ready");
    } catch (error) {
      setLoadError(error instanceof Error ? error.message : "重试失败");
    } finally {
      setActionPending(false);
      void refresh();
    }
  }, [task, refresh]);

  if (!task && phase === "loading") {
    return (
      <section className="import-guidance mt-4 border-t border-slate-200 pt-4 dark:border-slate-700" aria-label="最近同步批量任务">
        <p className="text-xs text-slate-500 dark:text-slate-400" role="status">
          正在读取最近同步任务...
        </p>
      </section>
    );
  }

  // 无任务 ≠ 读取失败：首次进入分区（404）呈现常态化说明，不用红色报错。
  if (!task && phase !== "error") {
    return (
      <section className="import-guidance mt-4 border-t border-slate-200 pt-4 dark:border-slate-700" aria-label="最近同步批量任务">
        <p className="text-xs text-slate-500 dark:text-slate-400" data-testid="sync-batch-empty">
          尚无同步批量任务。开始同步后，这里会显示最近一次批次的进度与结果。
        </p>
      </section>
    );
  }

  if (!task) {
    return (
      <section className="import-guidance mt-4 border-t border-slate-200 pt-4 dark:border-slate-700" aria-label="最近同步批量任务">
        <p className="text-xs text-red-600 dark:text-red-400" role="alert">
          {loadError ?? "查询同步任务失败"}
        </p>
        <button
          type="button"
          onClick={() => {
            setPhase("loading");
            void refresh();
          }}
          className="mt-2 min-h-[44px] cursor-pointer rounded px-3 py-1.5 text-sm text-blue-600 hover:text-blue-800 focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-blue-500 dark:text-blue-400"
        >
          重试
        </button>
      </section>
    );
  }

  const active = ACTIVE_STATUSES.has(task.status);
  const checkedCount = task.total_podcasts - task.pending_podcasts;
  const percent = task.total_podcasts > 0 ? Math.round((checkedCount / task.total_podcasts) * 100) : 0;
  const restrictedCount = countByStatus(task, "restricted");
  const skippedOnlyCount = Math.max(0, task.skipped_podcasts - restrictedCount);
  const incompleteCount = task.failed_podcasts + task.skipped_podcasts + task.pending_podcasts;
  const allChecked = task.pending_podcasts === 0;
  const retryableCount = countRetryable(task);

  const progressRows = [...task.podcast_progress].sort(
    (a, b) =>
      (PROGRESS_SORT_ORDER[a.status] ?? 5) - (PROGRESS_SORT_ORDER[b.status] ?? 5) ||
      a.id - b.id,
  );
  const notableRows = progressRows.filter((row) => row.status !== "done" && row.status !== "no_update");

  // 未完成原因：任务级 error_message 优先；否则按类别拼一句。
  const syncFailed = (row: SyncBatchTask["podcast_progress"][number]) =>
    row.status === "failed" && /^(transaction failed|failed to update|同步单集|单集写入|更新播客)/.test(row.detail ?? "");
  const writes = progressRows.filter(syncFailed).length;
  const reads = task.failed_podcasts - writes;
  const fallbackReason = [
    reads > 0 ? `抓取失败 ${reads} 档` : "",
    writes > 0 ? `同步失败 ${writes} 档` : "",
    restrictedCount > 0 ? `来源受限 ${restrictedCount} 档` : "",
    skippedOnlyCount > 0 ? `跳过 ${skippedOnlyCount} 档` : "",
    task.pending_podcasts > 0 ? `待处理 ${task.pending_podcasts} 档` : "",
  ]
    .filter(Boolean)
    .join("，");
  const reasonLine = [task.error_message, fallbackReason].filter(Boolean).join(" · ") || "所有节目均已处理。";

  return (
    <section
      className="import-guidance mt-4 border-t border-slate-200 pt-4 dark:border-slate-700"
      aria-label="最近同步批量任务"
      data-testid="sync-batch-panel"
      data-task-status={task.status}
    >
      <div className="flex items-baseline justify-between gap-2">
        <EditorialTitle as="h4" className="text-sm font-medium text-slate-900 dark:text-slate-100">
          最近同步任务 <span className="font-mono text-xs text-slate-400">#{task.id}</span>
        </EditorialTitle>
        <span
          className={`rounded-full px-2.5 py-0.5 text-xs font-medium ${STATUS_CHIP_CLASS[task.status]}`}
        >
          {STATUS_LABEL[task.status]}
        </span>
      </div>

      {/* 进度条：有未完成（部分完成/失败）用橙色警示，不与成功混同。 */}
      {task.total_podcasts > 0 && (
        <div
          className="mt-2 h-1.5 w-full overflow-hidden rounded bg-slate-200 dark:bg-slate-700"
          role="progressbar"
          aria-valuenow={percent}
          aria-valuemin={0}
          aria-valuemax={100}
          aria-label={`已检查 ${checkedCount} / ${task.total_podcasts} 档`}
        >
          <div className={`h-full transition-all ${METER_CLASS[task.status]}`} style={{ width: `${percent}%` }} />
        </div>
      )}

      <div className="mt-2 flex items-baseline justify-between gap-2 text-xs text-slate-600 dark:text-slate-300">
        <span>已检查 {checkedCount} / {task.total_podcasts} 档</span>
        <span className="font-mono">{percent}%</span>
      </div>

      <div className="sync-metrics">
        <span>新增 {task.created_episodes} 集</span>
        <span>更新 {task.updated_episodes} 集</span>
        <span className={incompleteCount > 0 ? "text-orange-600 dark:text-orange-400" : ""}>
          未完成 {incompleteCount} 档
        </span>
      </div>

      {/* 原因先行：已检查 100% 但存在失败/受限时，这里明确陈述，绝不显示「全部成功」。 */}
      <p
        className={`mt-2 text-xs ${
          incompleteCount > 0
            ? "text-orange-600 dark:text-orange-400"
            : "text-slate-500 dark:text-slate-400"
        }`}
        data-testid="sync-batch-reason"
      >
        {allChecked && incompleteCount > 0
          ? `已检查全部 ${task.total_podcasts} 档节目，其中未完成：${reasonLine}`
          : reasonLine}
      </p>
      {task.status === "completed" && incompleteCount === 0 && (
        <p className="mt-1 text-xs text-slate-500 dark:text-slate-400">所有节目均已处理。</p>
      )}
      {task.status === "cancelled" && (
        <p className="mt-1 text-xs text-slate-500 dark:text-slate-400">已取消；已提交的内容已保留。</p>
      )}
      {active && (
        <p className="mt-1 text-xs text-slate-500 dark:text-slate-400">可切换到其他分区，任务在后台继续。</p>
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
        {!active && retryableCount > 0 && (
          <button
            type="button"
            onClick={() => void onRetry()}
            disabled={actionPending}
            className="editorial-btn editorial-btn--secondary min-h-[44px] text-sm"
          >
            <IconRefresh aria-hidden="true" />
            重试未完成项（{retryableCount}）
          </button>
        )}
        {task.podcast_progress.length > 0 && (
          <button
            type="button"
            onClick={() => setExpanded((value) => !value)}
            aria-expanded={expanded}
            className="editorial-quiet-action"
          >
            {expanded ? "收起逐档进度" : `逐档进度（${notableRows.length} 档未完成/异常）`}
          </button>
        )}
      </div>

      {expanded && (
        <ul className="sync-progress-list mt-2 max-h-64 overflow-y-auto text-sm">
          {progressRows.map((row) => {
            const abnormal = row.status !== "done" && row.status !== "no_update";
            return (
              <li
                key={`${row.id}-${row.title}`}
                className={`flex items-baseline justify-between gap-2 ${abnormal ? "text-slate-800 dark:text-slate-100" : ""}`}
                data-progress-status={row.status}
              >
                <span className="min-w-0 break-words">{row.title}{abnormal && row.detail && <small className="block text-xs text-slate-500">
                  {syncFailed(row) ? row.detail.startsWith("transaction") ? "节目资料写入失败" : "单集资料写入失败"
                    : /timeout/i.test(row.detail) ? "来源响应超时"
                    : row.status === "restricted" ? "来源限制访问" : row.status === "failed" ? "无法读取节目来源" : ""}
                </small>}</span>
                <span
                  className={`shrink-0 ${
                    row.status === "failed"
                      ? "text-red-600 dark:text-red-400"
                      : row.status === "restricted"
                        ? "text-orange-600 dark:text-orange-400"
                        : ""
                  }`}
                >
                  {syncFailed(row) ? "抓取后同步失败" : PODCAST_STATUS_LABEL[row.status] ?? row.status}
                  {row.created ? ` +${row.created}` : ""}
                  {row.updated ? ` ~${row.updated}` : ""}
                  {row.errors ? ` ✕${row.errors}` : ""}
                </span>
              </li>
            );
          })}
        </ul>
      )}

      {loadError && task && (
        <p className="mt-2 text-xs text-red-600 dark:text-red-400" role="alert">
          进度更新失败，显示上次读取的结果。
          <button type="button" className="editorial-quiet-action" onClick={() => void refresh()}>重新读取进度</button>
        </p>
      )}

      <p className="mt-3 text-xs text-slate-500 dark:text-slate-400">
        需要更早的单集？
        <Link
          href="/backfill"
          className="ml-1 inline-flex min-h-[44px] items-center gap-1 align-middle text-slate-700 hover:text-slate-900 focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-blue-500 dark:text-slate-200 dark:hover:text-slate-50"
        >
          <IconHistory aria-hidden="true" className="h-4 w-4 shrink-0" />
          <span className="underline decoration-dotted underline-offset-2">去历史补录</span>
        </Link>
      </p>
    </section>
  );
}

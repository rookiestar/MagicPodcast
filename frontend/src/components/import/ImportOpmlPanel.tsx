"use client";

import EditorialTitle from "@/components/layout/EditorialTitle";
import {
  useMemo,
  useRef,
  useState,
  type ChangeEvent,
  type ChangeEventHandler,
  type DragEvent,
} from "react";
import { IconChevronDown, IconFileUpload } from "@tabler/icons-react";
import "./importPanel.css";
import {
  CONFIRMABLE_KINDS,
  type ImportPreview,
  type ImportPreviewEntry,
  type ImportTask,
  type ImportEntryResult,
} from "@/lib/api/importTasks";
import NewPodcastsSection from "./NewPodcastsSection";

interface ImportOpmlPanelProps {
  file: File | null;
  disabled: boolean;
  importing: boolean;
  preview: ImportPreview | null;
  previewLoading: boolean;
  previewError: string | null;
  canSubmitImport: boolean;
  confirmedUrls: Record<string, boolean>;
  lastTask: ImportTask | null;
  taskEntries?: ImportEntryResult[];
  latestTaskError: boolean;
  hasNewPreview?: boolean;
  liveProgress?: { current: number; total: number };
  /** 首次“最近任务”读取已结束；用于区分“尚无记录”与“读取中”。 */
  latestTaskLoaded?: boolean;
  /** 当前文件的预览是否已被一次导入消费；消费后禁止再次提交。 */
  previewConsumed?: boolean;
  onFileChange: ChangeEventHandler<HTMLInputElement>;
  /** 拖放/程序化选择文件的入口；缺省时降级为包装 onFileChange。 */
  onFileSelect?: (file: File) => void;
  onImport: () => void;
  onToggleConfirmed: (entry: ImportPreviewEntry) => void;
  onConfirmAllPending: () => void;
  onRetry: (entry?: ImportEntryResult) => void;
  onRetryPreview: () => void;
  onRetryLatestTask: () => void;
  countRetryableEntries: (task: ImportTask, entries: ImportEntryResult[]) => number;
}

const KIND_LABELS: Record<ImportPreviewEntry["kind"], string> = {
  new: "新增",
  existing: "已在库中",
  collection: "清单已收录",
  deleted: "已删除记录",
  invalid: "无效地址",
  duplicate: "文件内重复",
};

const KIND_BADGES: Record<ImportPreviewEntry["kind"], string> = {
  new: "bg-green-100 text-green-700 dark:bg-green-900/30 dark:text-green-300",
  existing:
    "bg-slate-100 text-slate-600 dark:bg-slate-800 dark:text-slate-300",
  collection:
    "bg-blue-100 text-blue-700 dark:bg-blue-900/30 dark:text-blue-300",
  deleted:
    "bg-amber-100 text-amber-700 dark:bg-amber-900/30 dark:text-amber-300",
  invalid: "bg-red-100 text-red-700 dark:bg-red-900/30 dark:text-red-300",
  duplicate:
    "bg-slate-100 text-slate-500 dark:bg-slate-800 dark:text-slate-400",
};

// 预览明细的固定展示顺序；新增默认展开，其余类别按需查看。
const DETAIL_KIND_ORDER: ReadonlyArray<ImportPreviewEntry["kind"]> = [
  "new",
  "existing",
  "collection",
  "deleted",
  "invalid",
  "duplicate",
];

const OUTCOME_LABELS: Record<string, string> = {
  new: "新增",
  updated: "更新",
  unchanged: "未变化",
  pending: "待同步",
  conflict: "待核对",
  merged: "已关联",
  failed: "失败",
  deleted: "已删除，未恢复",
  unprocessed: "尚无完成记录",
  skipped: "跳过",
};

// 结果定位的固定展示顺序：待处理类在前，已完成类在后。
const OUTCOME_ORDER = [
  "unprocessed",
  "failed",
  "pending",
  "conflict",
  "merged",
  "new",
  "updated",
  "unchanged",
  "deleted",
  "skipped",
] as const;

const ACTION_BUTTON_CLASS =
  "min-h-[44px] cursor-pointer rounded-md border px-3 text-sm font-medium transition-colors focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-blue-500 disabled:cursor-not-allowed disabled:opacity-50";

function formatTaskTime(value: string | null | undefined) {
  if (!value) return "";
  const parsed = new Date(value);
  if (Number.isNaN(parsed.getTime())) return "";
  return parsed.toLocaleString("zh-CN", { year: "numeric", month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit", hour12: false });
}

// formatImportTaskAge 把任务开始时间换算成相对时效（“3 天前”），用于给
// 恢复出来的旧记录标明“这份结果离现在有多远”。时钟偏差（未来时间）不显示。
export function formatImportTaskAge(
  value: string | null | undefined,
  now: number = Date.now(),
): string {
  if (!value) return "";
  const started = new Date(value).getTime();
  if (Number.isNaN(started)) return "";
  const elapsed = now - started;
  if (elapsed <= 0) return "";
  const minutes = Math.floor(elapsed / 60000);
  if (minutes < 1) return "1 分钟内";
  if (minutes < 60) return `${minutes} 分钟前`;
  const hours = Math.floor(minutes / 60);
  if (hours < 24) return `${hours} 小时前`;
  const days = Math.floor(hours / 24);
  if (days < 30) return `${days} 天前`;
  const months = Math.floor(days / 30);
  if (months < 12) return `${months} 个月前`;
  return `${Math.floor(months / 12)} 年前`;
}

const IMPORT_TASK_STATUS_LABELS: Record<ImportTask["status"], string> = {
  running: "正在后台执行",
  completed: "已完成",
  interrupted: "因服务重启中断（待继续）",
  failed: "失败",
};

// TaskFacts 把一次任务的四个关键口径分开呈现（#699 AC5）：来源声明数、
// 订阅保存进度、本地实际收录与待处理分布，避免挤成一行计数文本。
function TaskFacts({ task }: { task: ImportTask }) {
  // 口径与后端 opml_import.go 一致：merged 是 success 的子集（success 同时
  // 计入 new/updated/merged），不得与 merged 相加；pending 表示订阅已保存、
  // 仅 RSS 暂不可达；processed 是全部已核对条目（含失败/跳过），不能当作
  // 「已保存订阅」展示（#704 评审）。
  const locallyPresent = task.success_count + task.unchanged_count;
  const savedCount =
    task.success_count + task.unchanged_count + task.pending_count;
  const outstanding =
    task.pending_count + task.conflict_count + task.failed_count;
  const facts = [
    {
      term: "来源声明",
      value: `${task.total} 条`,
      note: "订阅文件声明的条目数",
    },
    {
      term: "订阅保存",
      value: `${savedCount} 条`,
      note: `已核对并保存订阅关系；其中待同步（RSS 暂不可达）${task.pending_count} 条、未变化 ${task.unchanged_count} 条`,
    },
    {
      term: "本地实际收录",
      value: `${locallyPresent} 档`,
      note: `新增/更新（含已关联 ${task.merged_count}）${task.success_count} · 未变化 ${task.unchanged_count}`,
    },
    {
      term: "待处理",
      value: `${outstanding} 条`,
      note: `待同步 ${task.pending_count} · 冲突/已删除 ${task.conflict_count} · 失败 ${task.failed_count}`,
    },
  ];
  return (
    <dl className="import-task-facts" data-testid="import-task-facts">
      {facts.map(({ term, value, note }) => (
        <div key={term}>
          <dt>{term}</dt>
          <dd>
            {value}
            <small>{note}</small>
          </dd>
        </div>
      ))}
    </dl>
  );
}

function TaskBanner({
  task,
  taskEntries,
  onRetry,
  disabled,
  countRetryableEntries,
}: {
  task: ImportTask;
  taskEntries: ImportEntryResult[];
  onRetry: () => void;
  disabled: boolean;
  countRetryableEntries: (task: ImportTask, entries: ImportEntryResult[]) => number;
}) {
  const statusLabel = IMPORT_TASK_STATUS_LABELS[task.status];
  // 与 handleRetry/后端能力同口径的可重试集合；running 不提供重试入口。
  const retryable =
    task.status === "running" ? 0 : countRetryableEntries(task, taskEntries);
  const isInterrupted = task.status === "interrupted";
  const startedAt = formatTaskTime(task.started_at);
  const taskAge = formatImportTaskAge(task.started_at);
  const finishedAt = formatTaskTime(task.finished_at);

  return (
    <div
      role="status"
      className="import-task-banner"
    >
      <p className="import-task-title">
        {task.status === "running" ? "正在导入" : `上次导入任务 #${task.id} · ${statusLabel}`}
      </p>
      <p className="mt-0.5 text-xs text-blue-700 dark:text-blue-300">
        {task.status === "running" && `任务 #${task.id} · `}来源文件「{task.file_name}」
        {startedAt && ` · 开始于 ${startedAt}`}
        {taskAge && `（${taskAge}）`}
        {finishedAt && ` · 结束于 ${finishedAt}`}
      </p>
      {task.status === "running" && (
        <div className="import-task-progress">
          <progress aria-label="导入进度" max={Math.max(1, task.total)} value={Math.max(0, Math.min(task.processed, task.total))} />
          <span>{task.processed} / {task.total} 条已处理</span>
        </div>
      )}
      {task.status !== "running" && <TaskFacts task={task} />}
      {task.status === "failed" && task.error_message && (
        <p className="mt-1 break-words text-xs text-red-700 dark:text-red-300">
          失败原因：{task.error_message}
        </p>
      )}
      {task.status !== "running" && retryable > 0 && (
        <button
          type="button"
          onClick={onRetry}
          disabled={disabled}
          className={`mt-2 border-blue-300 bg-transparent text-blue-700 hover:bg-blue-100 focus-visible:outline-blue-500 dark:border-blue-700 dark:text-blue-200 dark:hover:bg-blue-900/40 ${ACTION_BUTTON_CLASS}`}
        >
          {isInterrupted
            ? `继续未完成条目（${retryable} 条）`
            : `仅重试失败/待同步条目（${retryable} 条）`}
        </button>
      )}
    </div>
  );
}

// TaskResults 按 outcome 提供结果定位与筛选；key=任务ID 保证切换任务时
// 筛选复位，不会把上一次任务的筛选套到新任务上。
function TaskResults({
  task,
  taskEntries,
  disabled,
  onRetry,
}: {
  task: ImportTask;
  taskEntries: ImportEntryResult[];
  disabled: boolean;
  onRetry: (entry?: ImportEntryResult) => void;
}) {
  const [outcomeFilter, setOutcomeFilter] = useState<string>("all");

  const outcomeChips = useMemo(() => {
    const counts = new Map<string, number>();
    for (const entry of taskEntries) {
      counts.set(entry.outcome, (counts.get(entry.outcome) ?? 0) + 1);
    }
    return OUTCOME_ORDER.filter((outcome) => counts.has(outcome)).map(
      (outcome) => ({ outcome, count: counts.get(outcome) ?? 0 }),
    );
  }, [taskEntries]);

  const visibleEntries = useMemo(() => {
    if (outcomeFilter === "all") return taskEntries;
    return taskEntries.filter((entry) => entry.outcome === outcomeFilter);
  }, [taskEntries, outcomeFilter]);

  return (
    <details className="import-task-results mt-3" data-testid="task-results" open>
      <summary className="cursor-pointer text-sm font-medium">
        逐项结果（{taskEntries.length} 条）
      </summary>
      {outcomeChips.length > 1 && (
        <div
          role="group"
          aria-label="按结果状态筛选"
          className="mt-2 flex flex-wrap gap-2"
        >
          <button
            type="button"
            aria-pressed={outcomeFilter === "all"}
            onClick={() => setOutcomeFilter("all")}
            className={`cursor-pointer rounded-full border px-3 py-1.5 text-xs font-medium transition-colors focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-blue-500 ${
              outcomeFilter === "all"
                ? "border-blue-500 bg-blue-50 text-blue-700 dark:border-blue-600 dark:bg-blue-900/30 dark:text-blue-300"
                : "border-slate-300 bg-white text-slate-600 hover:bg-slate-50 dark:border-slate-600 dark:bg-slate-800 dark:text-slate-300"
            }`}
          >
            全部（{taskEntries.length}）
          </button>
          {outcomeChips.map(({ outcome, count }) => (
            <button
              key={outcome}
              type="button"
              aria-pressed={outcomeFilter === outcome}
              onClick={() => setOutcomeFilter(outcome)}
              className={`cursor-pointer rounded-full border px-3 py-1.5 text-xs font-medium transition-colors focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-blue-500 ${
                outcomeFilter === outcome
                  ? "border-blue-500 bg-blue-50 text-blue-700 dark:border-blue-600 dark:bg-blue-900/30 dark:text-blue-300"
                  : "border-slate-300 bg-white text-slate-600 hover:bg-slate-50 dark:border-slate-600 dark:bg-slate-800 dark:text-slate-300"
              }`}
            >
              {OUTCOME_LABELS[outcome] ?? outcome}（{count}）
            </button>
          ))}
        </div>
      )}
      <ul
        className="max-h-80 space-y-2 overflow-y-auto pr-1 text-sm"
        aria-live="off"
      >
        {visibleEntries.map((entry) => (
          <li key={entry.feed_url} className="my-2 break-words">
            <p className="import-result-heading">
              <span>{entry.title}</span>
              <span className="import-result-status" data-outcome={entry.outcome}>{OUTCOME_LABELS[entry.outcome] ?? entry.outcome}</span>
            </p>
            <p className="break-all text-xs text-slate-500 dark:text-slate-400">
              {entry.feed_url}
            </p>
            {entry.detail && (
              <p className="text-xs text-slate-500 dark:text-slate-400">
                {entry.detail}
              </p>
            )}
            {entry.outcome === "conflict" &&
              !!entry.podcast_id &&
              task.status !== "running" && (
                <button
                  type="button"
                  disabled={disabled}
                  onClick={() => onRetry(entry)}
                  className={`mt-1 border-blue-300 bg-transparent text-blue-700 hover:bg-blue-100 focus-visible:outline-blue-500 dark:border-blue-700 dark:text-blue-200 dark:hover:bg-blue-900/40 ${ACTION_BUTTON_CLASS}`}
                >
                  核对并确认关联
                </button>
              )}
          </li>
        ))}
        {visibleEntries.length === 0 && (
          <li className="rounded-md border border-dashed border-slate-200 px-3 py-3 text-center text-xs text-slate-500 dark:border-slate-700 dark:text-slate-400">
            当前筛选下没有条目
          </li>
        )}
      </ul>
    </details>
  );
}

// emitSelectedFile 是拖放与文件选择框的公共出口：优先走 onFileSelect
// （hook 的 selectFile，同一校验路径），缺省时把文件包装成与输入框一致的
// change 事件，保证现有调用方不改动也能获得同一校验与“不替换有效选择”。
function emitSelectedFile(
  file: File,
  onFileChange: ChangeEventHandler<HTMLInputElement>,
  onFileSelect?: (file: File) => void,
) {
  if (onFileSelect) {
    onFileSelect(file);
    return;
  }
  onFileChange({
    target: { files: [file], value: "" },
  } as unknown as ChangeEvent<HTMLInputElement>);
}

export default function ImportOpmlPanel({
  file,
  disabled,
  importing,
  preview,
  previewLoading,
  previewError,
  canSubmitImport,
  confirmedUrls,
  lastTask,
  taskEntries = [],
  latestTaskError,
  hasNewPreview = false,
  liveProgress,
  latestTaskLoaded = false,
  previewConsumed = false,
  onFileChange,
  onFileSelect,
  onImport,
  onToggleConfirmed,
  onConfirmAllPending,
  onRetry,
  onRetryPreview,
  onRetryLatestTask,
  countRetryableEntries,
}: ImportOpmlPanelProps) {
  const [revealedTaskID, setRevealedTaskID] = useState<number | null>(null);
  // 拖放计数：拖拽会先后进出子元素，用深度计数避免中途闪烁。
  const dragDepthRef = useRef(0);
  const [isDragOver, setIsDragOver] = useState(false);
  const confirmableEntries =
    preview?.entries.filter((entry) => CONFIRMABLE_KINDS.has(entry.kind)) ?? [];
  const pendingConfirmCount = confirmableEntries.length;

  const handleDragEnter = (event: DragEvent<HTMLDivElement>) => {
    if (disabled || !event.dataTransfer.types.includes("Files")) return;
    event.preventDefault();
    dragDepthRef.current += 1;
    setIsDragOver(true);
  };
  const handleDragOver = (event: DragEvent<HTMLDivElement>) => {
    if (disabled || !event.dataTransfer.types.includes("Files")) return;
    event.preventDefault();
  };
  const handleDragLeave = () => {
    dragDepthRef.current = Math.max(0, dragDepthRef.current - 1);
    if (dragDepthRef.current === 0) setIsDragOver(false);
  };
  const handleDrop = (event: DragEvent<HTMLDivElement>) => {
    event.preventDefault();
    dragDepthRef.current = 0;
    setIsDragOver(false);
    if (disabled) return;
    const dropped = event.dataTransfer.files?.[0];
    if (dropped) emitSelectedFile(dropped, onFileChange, onFileSelect);
  };

  const detailKinds = useMemo(() => {
    if (!preview) return [];
    return DETAIL_KIND_ORDER.map((kind) => ({
      kind,
      entries: preview.entries.filter((entry) => entry.kind === kind),
    })).filter(({ entries }) => entries.length > 0);
  }, [preview]);

  const submitHint = !file || canSubmitImport || importing || disabled
    ? null
    : previewLoading
      ? "正在核对当前文件差异，预览完成后可开始导入"
      : previewError
        ? "预览失败，重试成功后才能开始导入"
        : previewConsumed
          ? "这份文件已完成一次导入；如需再次导入，请重新选择文件完成预览"
          : "等待当前文件的预览完成后可开始导入";
  const showHistoryByDefault = Boolean(lastTask && (
    lastTask.status === "running" || (!importing &&
      (lastTask.status !== "completed" || (Boolean(file) && !hasNewPreview)))
  ));

  const previewMetrics = useMemo(() => {
    if (!preview) return [];
    const metrics: Array<{ label: string; value: number; tone?: string }> = [
      { label: "共计", value: preview.total },
      { label: "新增", value: preview.new_count, tone: "good" },
      { label: "已在库中", value: preview.existing_count },
    ];
    if (preview.collection_count > 0) {
      metrics.push({ label: "清单已收录", value: preview.collection_count });
    }
    if (preview.deleted_count > 0) {
      metrics.push({ label: "已删除记录", value: preview.deleted_count, tone: "warn" });
    }
    if (preview.invalid_count > 0) {
      metrics.push({ label: "无效", value: preview.invalid_count, tone: "bad" });
    }
    if (pendingConfirmCount > 0) {
      metrics.push({ label: "需确认", value: pendingConfirmCount, tone: "warn" });
    }
    return metrics;
  }, [preview, pendingConfirmCount]);

  return (
    <>
      {latestTaskError && (
        <div
          role="alert"
          className="mb-4 rounded-lg border border-amber-300 bg-amber-50 p-3 text-sm dark:border-amber-700 dark:bg-amber-900/20"
        >
          <p className="font-medium text-amber-800 dark:text-amber-200">
            最近导入任务{lastTask ? "状态" : "记录"}读取失败
          </p>
          <p className="mt-1 text-xs text-amber-700 dark:text-amber-300">
            {lastTask
              ? "以下显示的是最后一次成功读取的任务结果，不代表最新状态。"
              : "无法确认是否存在历史导入任务，请重试读取。"}
          </p>
          <button
            type="button"
            onClick={onRetryLatestTask}
            className={`mt-2 border-amber-400 bg-transparent text-amber-800 hover:bg-amber-100 focus-visible:outline-amber-500 dark:border-amber-600 dark:text-amber-200 dark:hover:bg-amber-900/40 ${ACTION_BUTTON_CLASS}`}
          >
            重试读取
          </button>
        </div>
      )}

      {importing && lastTask?.status !== "running" && (
        <div className="import-task-banner" role="status">
          <p className="import-task-title">正在导入{file ? `「${file.name}」` : ""}</p>
          <div className="import-task-progress">
            <progress aria-label="导入进度" max={liveProgress?.total ?? 1} value={liveProgress ? Math.max(0, Math.min(liveProgress.current, liveProgress.total)) : undefined} />
            <span>{liveProgress ? `${liveProgress.current} / ${liveProgress.total} 条已处理` : "正在等待任务进度"}</span>
          </div>
        </div>
      )}
      {!importing && <div className="import-new-operation">
      <div className="import-guidance">

        <EditorialTitle as="h3" className="text-base font-medium text-slate-900 dark:text-slate-100">
          {lastTask ? "导入另一份订阅" : "导入你的播客订阅"}
        </EditorialTitle>
        <p className="import-guidance-copy">
          选择或拖入订阅文件，预览差异后导入。保留已有关注和标签，文件夹不转为标签；
          确认后新关注的节目会在后台自动补齐来源可提供的历史单集资料（只写资料，
          不下载音频）。RSS 暂不可用的有效链接仍会收录并标记待同步。
        </p>
      </div>

      <div
        className={`import-dropzone${isDragOver ? " is-over" : ""}${disabled ? " is-disabled" : ""}`}
        data-testid="import-dropzone"
        onDragEnter={handleDragEnter}
        onDragOver={handleDragOver}
        onDragLeave={handleDragLeave}
        onDrop={handleDrop}
      >
        <IconFileUpload aria-hidden="true" />
        <p className="import-dropzone-title">
          {file ? "已选择订阅文件，可拖入新文件替换" : "将订阅文件拖到这里"}
        </p>
        <p className="import-dropzone-hint">支持 .opml 与 .xml 文件，最大 8MB</p>
        <label
          htmlFor="opml-file-input"
          aria-disabled={disabled}
          className={`import-file-picker${disabled ? " is-disabled" : ""}`}
        >
          <IconFileUpload aria-hidden="true" />
          <span>{file ? "更换 OPML 文件" : "选择 OPML 文件"}</span>
          <input
            id="opml-file-input"
            type="file"
            accept=".opml,.xml"
            onChange={onFileChange}
            disabled={disabled}
            className="sr-only"
          />
        </label>
        <p className="import-file-name break-all">
          {file
            ? `${file.name} · ${(file.size / 1024).toFixed(2)} KB`
            : "也可以点击上方按钮选择文件"}
        </p>
      </div>

      {previewLoading && (
        <p className="text-sm text-slate-500 dark:text-slate-400" role="status">
          正在核对本地库差异...
        </p>
      )}
      {previewError && (
        <div
          role="alert"
          className="mt-3 rounded-lg border border-red-200 bg-red-50 p-3 text-sm dark:border-red-800 dark:bg-red-900/20"
        >
          <p className="text-red-700 dark:text-red-300">{previewError}</p>
          {file && (
            <button
              type="button"
              onClick={onRetryPreview}
              className={`mt-2 border-red-300 bg-transparent text-red-700 hover:bg-red-100 focus-visible:outline-red-500 dark:border-red-700 dark:text-red-300 dark:hover:bg-red-900/40 ${ACTION_BUTTON_CLASS}`}
            >
              重试预览「{file.name}」
            </button>
          )}
        </div>
      )}

      {preview && !previewLoading && (
        <div
          className="import-preview rounded-lg border border-slate-200 p-3 text-sm dark:border-slate-700"
          aria-label="导入预览"
        >
          <p className="import-preview-total">
            共 {preview.total} 条
            {preview.duplicate_merged_count > 0 &&
              `（文件内重复已归并 ${preview.duplicate_merged_count} 条）`}
          </p>
          <div className="import-metrics" role="list" aria-label="导入分类统计">
            {previewMetrics.map(({ label, value, tone }) => (
              <div
                key={label}
                className="import-metric"
                role="listitem"
                data-tone={tone}
                data-testid={`import-metric-${label}`}
              >
                <span className="import-metric-value">{value}</span>
                <span className="import-metric-label">{label}</span>
              </div>
            ))}
          </div>
          {file && (
            <p className="mt-1 text-xs text-slate-400 dark:text-slate-500">
              以上为「{file.name}」的预览；开始导入提交的是同一文件。
            </p>
          )}

          {preview.total === 0 && (
            <p className="mt-2 text-xs text-slate-500 dark:text-slate-400">
              文件中没有订阅条目（0 条），导入不会新增节目。
            </p>
          )}

          {pendingConfirmCount > 0 && (
            <div className="mt-3">
              <div className="flex items-center justify-between gap-2">
                <p className="text-xs font-medium text-slate-700 dark:text-slate-200">
                  以下 {pendingConfirmCount} 条需要确认后才会写入（默认跳过）
                </p>
                <button
                  type="button"
                  onClick={onConfirmAllPending}
                  className="min-h-[44px] cursor-pointer rounded px-3 text-sm font-medium text-blue-600 hover:text-blue-800 focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-blue-500 dark:text-blue-400 dark:hover:text-blue-300"
                >
                  全部确认（{pendingConfirmCount} 条）
                </button>
              </div>
              <ul className="mt-2 space-y-2">
                {confirmableEntries.map((entry) => (
                  <li
                    key={entry.xml_url}
                    className="flex items-start gap-2 rounded-md bg-slate-50 p-2 dark:bg-slate-800/60"
                  >
                    <input
                      id={`confirm-${entry.xml_url}`}
                      type="checkbox"
                      checked={confirmedUrls[entry.xml_url] === true}
                      onChange={() => onToggleConfirmed(entry)}
                      className="mt-0.5 h-4 w-4 cursor-pointer"
                    />
                    <label
                      htmlFor={`confirm-${entry.xml_url}`}
                      className="cursor-pointer text-xs text-slate-600 dark:text-slate-300"
                    >
                      <span
                        className={`mr-1 rounded-full px-1.5 py-0.5 ${KIND_BADGES[entry.kind]}`}
                      >
                        {KIND_LABELS[entry.kind]}
                      </span>
                      <span className="font-medium">{entry.title}</span>
                      {entry.podcast_title && (
                        <span> → 关联本地「{entry.podcast_title}」</span>
                      )}
                      <span className="block break-all text-slate-400">
                        {entry.xml_url}
                      </span>
                      {entry.reason && <span>{entry.reason}</span>}
                    </label>
                  </li>
                ))}
              </ul>
            </div>
          )}

          {detailKinds.length > 0 && (
            <div
              className="mt-3 border-t border-slate-100 pt-2 dark:border-slate-800"
              data-testid="preview-details"
            >
              {detailKinds.map(({ kind, entries }) => (
                <details
                  key={kind}
                  className="mt-1"
                  open={kind === "new"}
                >
                  <summary className="cursor-pointer text-xs font-medium text-slate-600 dark:text-slate-300">
                    <span
                      className={`mr-1 inline-block rounded-full px-1.5 py-0.5 ${KIND_BADGES[kind]}`}
                    >
                      {KIND_LABELS[kind]}
                    </span>
                    明细（{entries.length} 条）
                  </summary>
                  <ul className="max-h-60 space-y-2 overflow-y-auto p-2">
                    {entries.map((entry) => (
                      <li key={`${kind}-${entry.xml_url}`} className="break-words text-xs">
                        <p className="font-medium text-slate-700 dark:text-slate-200">
                          {entry.title}
                          {entry.podcast_title && (
                            <span className="font-normal">
                              {" "}
                              → 关联本地「{entry.podcast_title}」
                            </span>
                          )}
                        </p>
                        <p className="break-all text-slate-400 dark:text-slate-500">
                          {entry.xml_url}
                        </p>
                        {(entry.reason || entry.evidence) && (
                          <p className="text-slate-500 dark:text-slate-400">
                            {entry.reason || entry.evidence}
                          </p>
                        )}
                        {entry.duplicate_in_file &&
                          entry.duplicate_in_file > 1 && (
                            <p className="text-slate-400 dark:text-slate-500">
                              文件内出现 {entry.duplicate_in_file} 次，已归并处理
                            </p>
                          )}
                      </li>
                    ))}
                  </ul>
                </details>
              ))}
            </div>
          )}
        </div>
      )}

      {file && <div className="import-primary-action">
        <button
          type="button"
          onClick={onImport}
          disabled={!canSubmitImport || disabled}
          aria-describedby={submitHint ? "import-submit-hint" : undefined}
          className="editorial-btn editorial-btn--primary"
        >
          {importing ? "导入中..." : "开始导入"}
        </button>
        {submitHint && (
          <p
            id="import-submit-hint"
            className="mt-2 text-xs text-slate-500 dark:text-slate-400"
          >
            {submitHint}
          </p>
        )}
      </div>}
      </div>}
      {!lastTask && latestTaskLoaded && !latestTaskError && (
        <p className="import-no-task" data-testid="import-no-task">
          本地还没有导入记录；完成一次导入后，最近一次的结果会保留在这里，刷新页面也能找回。
        </p>
      )}
      {lastTask && (
        <details
          key={lastTask.id}
          className="import-history"
          open={showHistoryByDefault}
          onToggle={(event) => {
            if (event.currentTarget.open) setRevealedTaskID(lastTask.id);
          }}
        >
          <summary hidden={lastTask.status === "running"}>
            <span>
              <strong>上次导入记录 · {IMPORT_TASK_STATUS_LABELS[lastTask.status]}</strong>
              <small>
                {[formatTaskTime(lastTask.started_at) +
                  (formatImportTaskAge(lastTask.started_at)
                    ? `（${formatImportTaskAge(lastTask.started_at)}）`
                    : ""),
                  lastTask.pending_count > 0 ? `待同步 ${lastTask.pending_count} 条` : "",
                  lastTask.failed_count > 0 ? `失败 ${lastTask.failed_count} 条` : ""]
                  .filter(Boolean).join(" · ")}
              </small>
            </span>
            <IconChevronDown size={16} aria-hidden="true" />
          </summary>
          <TaskBanner
            task={lastTask}
            taskEntries={taskEntries}
            onRetry={() => onRetry()}
            disabled={disabled}
            countRetryableEntries={countRetryableEntries}
          />
          {taskEntries.length > 0 && (
            <TaskResults
              key={lastTask.id}
              task={lastTask}
              taskEntries={taskEntries}
              disabled={disabled}
              onRetry={onRetry}
            />
          )}
          {lastTask.status !== "running" && (showHistoryByDefault || revealedTaskID === lastTask.id) && (
            <NewPodcastsSection taskId={lastTask.id} />
          )}
        </details>
      )}
    </>
  );
}

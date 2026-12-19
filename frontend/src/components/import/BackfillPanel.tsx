"use client";

// #605 T7 / #700：历史补录分区。初始零选择、预览禁用；六类筛选（墨底浅字
// 选中态）+ 节目名搜索；切换筛选保留已选，「清空」一次影响全部选择。
// 底部选择栏常驻（手机上位于全站底栏上方），显示已选档数、预计新增与
// 数量未知档数；「预览补录」弹层列出全部已选节目与已收录量（源站总数
// 未知时明确标注，不把未知当零）。筛选、预览、取消均不写库；确认后一次
// 请求启动全部所选（逐档新建/复用/未启动原因如实反馈）。预览与取消不写入。

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { IconHistory, IconPlayerPlay } from "@tabler/icons-react";
import EditorialTitle from "@/components/layout/EditorialTitle";
import {
  backfillApi,
  type BackfillPreviewEntry,
  type BackfillStartResult,
} from "@/lib/api/syncBatch";

type FilterKey = "all" | "missing" | "partial" | "complete" | "unknown" | "feed_error";

const FILTER_LABEL: Record<FilterKey, string> = {
  all: "全部",
  missing: "未同步",
  partial: "部分完成",
  complete: "已完整",
  unknown: "数量未知",
  feed_error: "源报错",
};

// 行内状态徽章：与筛选 chips 同一口径（feed_error 优先于来源分桶）。
const BUCKET_BADGE_CLASS: Record<FilterKey, string> = {
  all: "",
  missing: "bg-slate-100 text-slate-600 dark:bg-slate-800 dark:text-slate-300",
  partial: "bg-orange-100 text-orange-700 dark:bg-orange-900/30 dark:text-orange-300",
  complete: "bg-emerald-100 text-emerald-700 dark:bg-emerald-900/30 dark:text-emerald-300",
  unknown: "bg-violet-100 text-violet-700 dark:bg-violet-900/30 dark:text-violet-300",
  feed_error: "bg-red-100 text-red-700 dark:bg-red-900/30 dark:text-red-300",
};

function bucketOf(entry: BackfillPreviewEntry): FilterKey {
  if (entry.fetch_error_count > 0 || !entry.feed_url_valid) return "feed_error";
  return entry.bucket;
}

interface SelectedSummary {
  count: number;
  estimatedNew: number;
  actual: number;
  unknown: number;
}

// BackfillPreviewDialog 预览弹层：列出全部已选节目与已收录量（含「源站
// 总数未知」），确认才写库；取消/关闭只是返回，不改动选择。焦点进入弹层、
// 关闭后恢复；Esc 仅关最上层。
function BackfillPreviewDialog({
  entries,
  summary,
  starting,
  startError,
  onConfirm,
  onCancel,
}: {
  entries: BackfillPreviewEntry[];
  summary: SelectedSummary;
  starting: boolean;
  startError: string | null;
  onConfirm: () => void;
  onCancel: () => void;
}) {
  const dialogRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    const previous = document.activeElement;
    dialogRef.current?.focus();
    return () => {
      if (previous instanceof HTMLElement) previous.focus();
    };
  }, []);

  return (
    <div
      className="workflow-form-modal wf-editorial fixed inset-0 z-[60] flex items-start justify-center overflow-y-auto bg-black/50 p-0 sm:items-center sm:p-4"
      onMouseDown={(event) => {
        if (event.currentTarget === event.target && !starting) onCancel();
      }}
    >
      <div
        ref={dialogRef}
        role="dialog"
        aria-modal="true"
        aria-labelledby="backfill-preview-title"
        tabIndex={-1}
        onKeyDown={(event) => {
          if (event.key === "Escape" && !starting) {
            event.stopPropagation();
            onCancel();
          }
          if (event.key === "Tab") {
            const controls = Array.from(
              event.currentTarget.querySelectorAll<HTMLElement>(
                "button:not(:disabled), input:not(:disabled), [tabindex='0']",
              ),
            );
            const first = controls[0];
            const last = controls.at(-1);
            if (event.shiftKey && (document.activeElement === first || document.activeElement === event.currentTarget)) {
              event.preventDefault();
              last?.focus();
            } else if (!event.shiftKey && document.activeElement === last) {
              event.preventDefault();
              first?.focus();
            }
          }
        }}
        className="flex w-full max-w-lg flex-col overflow-hidden rounded-none bg-white shadow-2xl outline-none sm:rounded-lg dark:bg-slate-800"
      >
        <div className="workflow-modal-header border-b border-slate-200 p-4 dark:border-slate-700">
          <EditorialTitle as="h2" id="backfill-preview-title" className="type-section-title text-slate-900 dark:text-slate-100">
            补录预览
          </EditorialTitle>
          <p className="mt-0.5 text-xs text-slate-500 dark:text-slate-400">
            共 {summary.count} 档 · 预计新增约 {summary.estimatedNew} 集
            {summary.unknown > 0 ? ` · ${summary.unknown} 档数量未知` : ""}。
            只处理下方列出的节目，已有单集保留；预览与取消不写入任何数据。
          </p>
        </div>

        <div className="workflow-modal-content min-h-0 flex-1 overflow-y-auto overscroll-contain p-4">
          <ul className="space-y-2 text-xs">
            {entries.map((row) => (
              <li
                key={row.id}
                className="flex items-start justify-between gap-3 border-b border-slate-100 pb-2 last:border-b-0 dark:border-slate-700"
              >
                <span className="min-w-0 flex-1 break-words font-medium text-slate-800 dark:text-slate-100">
                  {row.title}
                </span>
                <span className="shrink-0 text-right text-slate-500 dark:text-slate-400">
                  已收录 {row.actual}
                  {row.claimed > 0 ? ` / 源站报告 ${row.claimed}` : " / 源站总数未知"}
                  <span className="block">
                    {bucketOf(row) === "unknown" || row.claimed === 0
                      ? "新增数量待核对"
                      : `预计新增 ${row.estimated_new} 集`}
                  </span>
                </span>
              </li>
            ))}
          </ul>
        </div>

        <div className="workflow-modal-footer shrink-0 border-t border-slate-200 dark:border-slate-700">
          <div className="flex items-center justify-between gap-3 p-4">
            <p className="min-w-0 flex-1 text-xs text-slate-500 dark:text-slate-400" aria-live="polite">
              {startError ? (
                <span className="text-red-600 dark:text-red-400" role="alert">
                  {startError}
                </span>
              ) : (
                `确认后逐档启动持久历史同步（可恢复、复用进行中任务）。`
              )}
            </p>
            <div className="flex shrink-0 items-center gap-2">
              <button
                type="button"
                onClick={onCancel}
                disabled={starting}
                className="min-h-[44px] cursor-pointer whitespace-nowrap rounded-md border border-slate-300 px-3 py-1.5 text-sm text-slate-700 transition-colors hover:bg-slate-100 focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-blue-500 disabled:cursor-not-allowed disabled:opacity-50 dark:border-slate-600 dark:text-slate-200 dark:hover:bg-slate-700"
              >
                返回
              </button>
              <button
                type="button"
                onClick={onConfirm}
                disabled={starting}
                className="editorial-btn editorial-btn--primary min-h-[44px] cursor-pointer whitespace-nowrap px-4 py-1.5 text-sm font-medium focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-blue-500 disabled:cursor-not-allowed disabled:opacity-50"
              >
                <IconPlayerPlay aria-hidden="true" />
                {starting ? "启动中..." : `确认补录 ${summary.count} 档`}
              </button>
            </div>
          </div>
        </div>
      </div>
    </div>
  );
}

export default function BackfillPanel() {
  const [entries, setEntries] = useState<BackfillPreviewEntry[] | null>(null);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [filter, setFilter] = useState<FilterKey>("all");
  const [search, setSearch] = useState("");
  const [selected, setSelected] = useState<Set<number>>(new Set());
  const [previewOpen, setPreviewOpen] = useState(false);
  const [starting, setStarting] = useState(false);
  const [startedTitles, setStartedTitles] = useState(new Map<number, string>());
  const [startedInfo, setStartedInfo] = useState<BackfillStartResult | null>(null);
  const [startError, setStartError] = useState<string | null>(null);
  // 防连点守卫：state 更新异步，双击窗口期内 disabled 属性尚未重渲染，
  // 用同步 ref 保证一次确认只发一次启动请求。
  const startingRef = useRef(false);

  const refresh = useCallback(async () => {
    try {
      setEntries(await backfillApi.preview());
      setLoadError(null);
    } catch (error) {
      setLoadError(error instanceof Error ? error.message : "查询补录候选失败");
    }
  }, []);

  useEffect(() => {
    void refresh();
  }, [refresh]);

  const filtered = useMemo(() => {
    const keyword = search.trim().toLowerCase();
    const rows = entries ?? [];
    return rows.filter((row) => {
      if (filter !== "all" && bucketOf(row) !== filter) return false;
      if (keyword && !row.title.toLowerCase().includes(keyword)) return false;
      return true;
    });
  }, [entries, filter, search]);

  const selectedEntries = useMemo(
    () => (entries ?? []).filter((row) => selected.has(row.id)),
    [entries, selected],
  );

  const summary = useMemo<SelectedSummary>(() => {
    let estimatedNew = 0;
    let actual = 0;
    const seen = new Set<number>();
    let unknown = 0;
    for (const row of selectedEntries) {
      if (seen.has(row.id)) continue;
      seen.add(row.id);
      actual += row.actual;
      if (bucketOf(row) === "unknown" || row.claimed === 0) unknown += 1;
      else estimatedNew += row.estimated_new;
    }
    return { count: seen.size, estimatedNew, actual, unknown };
  }, [selectedEntries]);

  const toggle = useCallback((id: number) => {
    setSelected((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  }, []);

  const clearSelection = useCallback(() => {
    setSelected(new Set());
  }, []);

  const onConfirm = useCallback(async () => {
    if (startingRef.current || selectedEntries.length === 0) return;
    startingRef.current = true;
    setStarting(true);
    setStartError(null);
    try {
      const result = await backfillApi.start(selectedEntries.map((row) => row.id));
      setStartedTitles(new Map(selectedEntries.map(row => [row.id, row.title])));
      setStartedInfo(result);
      setPreviewOpen(false);
      setSelected(new Set());
    } catch (error) {
      setStartedInfo(null);
      setStartError(error instanceof Error ? error.message : "启动补录失败，请稍后重试");
    } finally {
      startingRef.current = false;
      setStarting(false);
      void refresh();
    }
  }, [selectedEntries, refresh]);

  // 未启动明细：已取消关注 / 启动失败分开陈述（后端 results 可选，旧响应退回汇总口径）。
  const rejectedNotFound = startedInfo?.results?.filter((row) => row.outcome === "not_found").length ?? null;
  const rejectedError = startedInfo?.results?.filter((row) => row.outcome === "error").length ?? null;

  return (
    <>
      <section aria-label="历史补录" className="relative">
        <div className="import-guidance">
          <p className="import-guidance-copy">
            仅补齐勾选节目的历史单集，已有单集会保留。确认后复用进行中的任务。
          </p>
        </div>

        {!entries && !loadError && <p role="status" className="type-secondary">正在读取补录候选节目…</p>}
        {loadError && (
          <div className="mt-2">
            <p className="text-xs text-red-600 dark:text-red-400" role="alert">
              {loadError}
            </p>
            <button
              type="button"
              onClick={() => void refresh()}
              className="mt-2 min-h-[44px] cursor-pointer rounded px-3 py-1.5 text-sm text-blue-600 hover:text-blue-800 focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-blue-500 dark:text-blue-400"
            >
              重试
            </button>
          </div>
        )}

        {entries !== null && (
          <>
            <div className="mt-2 flex flex-wrap items-center justify-between gap-2">
              <div className="flex flex-wrap gap-1" role="tablist" aria-label="补录候选筛选">
                {(Object.keys(FILTER_LABEL) as FilterKey[]).map((key) => {
                  const count = key === "all"
                    ? entries.length
                    : entries.filter((row) => bucketOf(row) === key).length;
                  return (
                    <button
                      key={key}
                      type="button"
                      role="tab"
                      aria-selected={filter === key}
                      onClick={() => setFilter(key)}
                      // 选中态墨底浅字（#700 AC6）：import-page 会按字面覆写
                      // slate 类色（.import-page .bg-slate-900 → 纸色），
                      // 这里用显式色值保证墨底浅字不被覆写。
                      className={`min-h-[44px] rounded px-2 py-1 text-xs ${
                        filter === key
                          ? "bg-[#171717] text-[#fff9ed] dark:bg-[#e7e0d2] dark:text-[#171717]"
                          : "bg-transparent text-slate-600"
                      }`}
                    >
                      {FILTER_LABEL[key]} {count}
                    </button>
                  );
                })}
              </div>
              <input
                type="search"
                value={search}
                onChange={(event) => setSearch(event.target.value)}
                placeholder="搜索节目"
                aria-label="按节目名搜索"
                className="editorial-field-focus min-h-[44px] w-full rounded border border-[#c7bbab] bg-white px-2 py-1 text-xs text-slate-800 sm:w-52 dark:border-slate-600 dark:bg-slate-800 dark:text-slate-100"
              />
            </div>

            {filtered.length === 0 ? (
              <p className="mt-3 text-xs text-slate-500 dark:text-slate-400" data-testid="backfill-empty">
                {entries.length === 0 ? "暂无补录候选节目。" : "没有符合条件的节目。"}
              </p>
            ) : (
              <ul className="mt-2 max-h-[26rem] space-y-1 overflow-y-auto pr-1 text-xs" data-testid="backfill-list">
                {filtered.map((row) => {
                  const rowBucket = bucketOf(row);
                  const isSelected = selected.has(row.id);
                  return (
                    <li
                      key={row.id}
                      className={`rounded border px-2 py-1.5 transition-colors ${
                        isSelected
                          ? "border-[#c7bbab] bg-[#f3ede1] dark:border-slate-600 dark:bg-slate-800"
                          : "border-transparent hover:bg-slate-50 dark:hover:bg-slate-800/60"
                      }`}
                      data-selected={isSelected || undefined}
                    >
                      <label className="flex min-h-[44px] cursor-pointer flex-wrap items-center gap-x-2 gap-y-0.5 sm:flex-nowrap">
                        <input
                          type="checkbox"
                          checked={isSelected}
                          onChange={() => toggle(row.id)}
                          aria-label={`选择 ${row.title}`}
                          className="h-4 w-4 shrink-0"
                        />
                        <span className="min-w-0 flex-1 break-words text-slate-700 dark:text-slate-200">
                          {row.title}
                          <span
                            className={`block w-fit py-0.5 text-xs ${BUCKET_BADGE_CLASS[rowBucket]}`}
                          >
                            {FILTER_LABEL[rowBucket]}
                          </span>
                        </span>
                        {/* 手机上收录量独占第二行（整行可换行），桌面回到行尾右对齐。 */}
                        <span className="w-full break-words text-slate-500 sm:w-auto sm:whitespace-nowrap sm:text-right dark:text-slate-400">
                          已收录 {row.actual}
                          {row.claimed > 0 ? ` / 源站报告 ${row.claimed}` : " / 源站总数未知"}
                          {rowBucket === "unknown" || row.claimed === 0
                            ? " · 待核对"
                            : row.estimated_new > 0
                              ? ` · 预计新增 ${row.estimated_new} 集`
                              : ""}
                        </span>
                      </label>
                    </li>
                  );
                })}
              </ul>
            )}

            {/* 选择栏：桌面吸底、手机位于全站底栏上方；末行可完整滚入视野。 */}
            <div
              className="sticky bottom-[var(--app-mobile-nav-height)] z-30 mt-2 border-t border-[#d8cfc0] bg-[#f8f5ed]/95 py-3 backdrop-blur lg:bottom-0 dark:border-slate-700 dark:bg-slate-900/95"
              data-testid="backfill-selection-bar"
            >
              <div className="flex flex-wrap items-center justify-between gap-2">
                <p className="min-h-[20px] text-xs text-slate-600 dark:text-slate-300" aria-live="polite">
                  {summary.count > 0
                    ? `已选 ${summary.count} 档 · 已收录 ${summary.actual} 集 · 预计新增 ${summary.estimatedNew} 集`
                    : "尚未选择节目。勾选后可预览补录范围。"}
                  {summary.unknown > 0 && ` · ${summary.unknown} 档源站总数未知`}
                </p>
                <div className="flex items-center gap-2">
                  {selected.size > 0 && (
                    <button
                      type="button"
                      onClick={clearSelection}
                      className="min-h-[44px] cursor-pointer whitespace-nowrap rounded px-3 py-1.5 text-sm text-slate-600 underline decoration-dotted hover:text-slate-900 focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-blue-500 dark:text-slate-300 dark:hover:text-slate-100"
                    >
                      清空已选
                    </button>
                  )}
                  <button
                    type="button"
                    onClick={() => {
                      setStartError(null);
                      setPreviewOpen(true);
                    }}
                    disabled={selectedEntries.length === 0}
                    className="editorial-btn editorial-btn--primary min-h-[44px] text-sm disabled:opacity-50"
                  >
                    <IconPlayerPlay aria-hidden="true" />
                    预览补录{summary.count > 0 ? `（${summary.count} 档）` : ""}
                  </button>
                </div>
              </div>
            </div>

            {startedInfo?.results?.length ? (
              <details className="import-log-disclosure" open>
                <summary>逐档补录结果</summary>
                <ul>{startedInfo.results.map(row => (
                  <li key={row.podcast_id} className="flex justify-between gap-3 py-2 text-sm">
                    <span>{startedTitles.get(row.podcast_id) ?? `节目 #${row.podcast_id}`}</span>
                    <span className="shrink-0">{{created:"新建", reused:"复用进行中任务", not_found:"未启动 · 已取消关注", error:"未启动 · 启动失败"}[row.outcome]}{row.task_id ? ` #${row.task_id}` : ""}</span>
                  </li>
                ))}</ul>
              </details>
            ) : null}
            {startedInfo && (
              <p className="mt-3 text-xs text-orange-600 dark:text-orange-400" role="status" data-testid="backfill-start-result">
                已启动 {startedInfo.created} 个补录任务
                {startedInfo.reused > 0 ? `，复用 ${startedInfo.reused} 个已有任务` : ""}
                {startedInfo.rejected > 0
                  ? rejectedNotFound !== null || rejectedError !== null
                    ? `，${startedInfo.rejected} 档未启动` +
                      (rejectedNotFound ? `（${rejectedNotFound} 档已取消关注）` : "") +
                      (rejectedError ? `${rejectedNotFound ? "、" : "（"}${rejectedError} 档启动失败${rejectedNotFound ? "" : "）"}` : "")
                    : `，${startedInfo.rejected} 档未启动（已取消关注或启动失败）`
                  : ""}
                。可返回同步分区或稍后核对入库结果。
              </p>
            )}
            {startError && !previewOpen && (
              <p className="mt-2 text-xs text-red-600 dark:text-red-400" role="alert">
                {startError}
              </p>
            )}

            <p className="mt-3 flex items-center gap-1 text-xs text-slate-500 dark:text-slate-400">
              <IconHistory aria-hidden="true" className="h-4 w-4" />
              只补录来源当前提供的历史单集资料（只写资料，不下载音频或加工）。
            </p>
          </>
        )}

        {previewOpen && selectedEntries.length > 0 && (
          <BackfillPreviewDialog
            entries={selectedEntries}
            summary={summary}
            starting={starting}
            startError={startError}
            onConfirm={() => void onConfirm()}
            onCancel={() => setPreviewOpen(false)}
          />
        )}
      </section>
    </>
  );
}

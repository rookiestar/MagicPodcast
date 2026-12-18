"use client";

// #605 T7：补录历史单集面板。默认不选全库；筛选未同步/部分完成/失败源/
// 未知；勾选后预览选中范围、已收录、预计新增与未知数；确认后逐档调用
// 持久历史同步任务（T5 语义：可恢复、复用活动任务）。预览与取消不写库。

import { useCallback, useEffect, useMemo, useState } from "react";
import { IconPlayerPlay } from "@tabler/icons-react";
import EditorialTitle from "@/components/layout/EditorialTitle";
import { backfillApi, type BackfillPreviewEntry, type BackfillStartResult } from "@/lib/api/syncBatch";

type FilterKey = "all" | "missing" | "partial" | "complete" | "unknown" | "feed_error";

const FILTER_LABEL: Record<FilterKey, string> = {
  all: "全部",
  missing: "未同步",
  partial: "部分完成",
  complete: "已完整",
  unknown: "数量未知",
  feed_error: "源报错",
};

function bucketOf(entry: BackfillPreviewEntry): FilterKey {
  if (entry.fetch_error_count > 0 || !entry.feed_url_valid) return "feed_error";
  return entry.bucket;
}

export default function BackfillPanel() {
  const [entries, setEntries] = useState<BackfillPreviewEntry[] | null>(null);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [filter, setFilter] = useState<FilterKey>("all");
  const [selected, setSelected] = useState<Set<number>>(new Set());
  const [starting, setStarting] = useState(false);
  const [startedInfo, setStartedInfo] = useState<BackfillStartResult | null>(null);
  const [startError, setStartError] = useState<string | null>(null);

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
    const rows = entries ?? [];
    if (filter === "all") return rows;
    return rows.filter((row) => bucketOf(row) === filter);
  }, [entries, filter]);

  const selectedEntries = useMemo(
    () => (entries ?? []).filter((row) => selected.has(row.id)),
    [entries, selected],
  );

  const summary = useMemo(() => {
    let estimatedNew = 0;
    let actual = 0;
    const seen = new Set<number>();
    let unknown = 0;
    for (const row of selectedEntries) {
      if (seen.has(row.id)) continue;
      seen.add(row.id);
      actual += row.actual;
      if (row.bucket === "unknown") unknown += 1;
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

  const onConfirm = useCallback(async () => {
    if (selectedEntries.length === 0) return;
    if (!window.confirm(
      `确认为选中的 ${summary.count} 档节目补录历史单集？` +
      `预计新增约 ${summary.estimatedNew} 集${summary.unknown > 0 ? `（${summary.unknown} 档数量未知，导入后核对）` : ""}。` +
      `已有 ${summary.actual} 集保留。`,
    )) return;
    setStarting(true);
    setStartError(null);
    try {
      setStartedInfo(await backfillApi.start(selectedEntries.map((row) => row.id)));
      setSelected(new Set());
    } catch (error) {
      setStartedInfo(null);
      setStartError(error instanceof Error ? error.message : "启动补录失败，请稍后重试");
    } finally {
      setStarting(false);
      void refresh();
    }
  }, [selectedEntries, summary, refresh]);

  return (
    <section
      className="import-guidance mt-4 border-t border-slate-200 pt-4 dark:border-slate-700"
      aria-label="补录历史单集"
    >
      <EditorialTitle as="h4" className="text-sm font-medium text-slate-900 dark:text-slate-100">
        补录历史单集
      </EditorialTitle>
      <p className="import-guidance-copy mt-1 text-xs text-slate-500 dark:text-slate-400">
        默认不选择任何节目。勾选需要补录的节目，确认后逐档启动持久历史同步
        （可恢复、复用进行中任务）；预览与取消不写入任何数据。
      </p>

      {loadError && <p className="mt-2 text-xs text-red-600 dark:text-red-400">{loadError}</p>}

      {entries !== null && (
        <>
          <div className="mt-2 flex flex-wrap gap-1" role="tablist" aria-label="补录候选筛选">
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
                  className={`min-h-[36px] rounded px-2 py-1 text-xs ${
                    filter === key
                      ? "bg-slate-900 text-white dark:bg-slate-100 dark:text-slate-900"
                      : "bg-slate-100 text-slate-600 dark:bg-slate-800 dark:text-slate-300"
                  }`}
                >
                  {FILTER_LABEL[key]} {count}
                </button>
              );
            })}
          </div>

          {filtered.length === 0 ? (
            <p className="mt-2 text-xs text-slate-500 dark:text-slate-400">该筛选下暂无节目。</p>
          ) : (
            <ul className="mt-2 max-h-72 space-y-1 overflow-y-auto text-xs">
              {filtered.map((row) => (
                <li key={row.id}>
                  <label className="flex min-h-[36px] cursor-pointer items-center gap-2">
                    <input
                      type="checkbox"
                      checked={selected.has(row.id)}
                      onChange={() => toggle(row.id)}
                      aria-label={`选择 ${row.title}`}
                      className="h-4 w-4"
                    />
                    <span className="line-clamp-1 flex-1 text-slate-700 dark:text-slate-200">{row.title}</span>
                    <span className="text-slate-500 dark:text-slate-400">
                      已收录 {row.actual}
                      {row.claimed > 0 ? ` / 源站报告 ${row.claimed}` : " / 源站总数未知"}
                      {row.estimated_new > 0 && ` · 预计新增 ${row.estimated_new}`}
                    </span>
                  </label>
                </li>
              ))}
            </ul>
          )}

          <div className="mt-3 flex flex-wrap items-center gap-2">
            <button
              type="button"
              onClick={() => void onConfirm()}
              disabled={starting || selectedEntries.length === 0}
              className="editorial-btn editorial-btn--primary min-h-[44px] text-sm disabled:opacity-50"
            >
              <IconPlayerPlay aria-hidden="true" />
              补录选中 {summary.count} 档
            </button>
            {summary.count > 0 && (
              <span className="text-xs text-slate-500 dark:text-slate-400">
                已收录 {summary.actual} 集 · 预计新增 {summary.estimatedNew} 集
                {summary.unknown > 0 && ` · ${summary.unknown} 档数量未知`}
              </span>
            )}
            {startedInfo && (
              <span className="text-xs text-orange-600 dark:text-orange-400" role="status">
                已启动 {startedInfo.created} 个补录任务
                {startedInfo.reused > 0 ? `，复用 ${startedInfo.reused} 个已有任务` : ""}
                {startedInfo.rejected > 0 ? `，${startedInfo.rejected} 档未启动（已取消关注或启动失败）` : ""}
              </span>
            )}
            {startError && (
              <span className="text-xs text-red-600 dark:text-red-400" role="alert">
                {startError}
              </span>
            )}
          </div>
        </>
      )}
    </section>
  );
}

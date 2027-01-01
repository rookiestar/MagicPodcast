"use client";

import Link from "next/link";
import { useEffect, useState } from "react";
import { api } from "@/lib/api";
import type { ApiResponse } from "@/types";
import { formatDateTime } from "@/lib/timeUtils";

const labels: Record<string, string> = {
  scheduled: "定时执行",
  missing: "漏跑",
  waiting: "等待启动",
  unknown: "待核实",
  failed: "执行失败",
  caught_up: "已补跑",
  duplicate: "重复执行",
  running: "执行中",
};

type Cycle = {
  at: string;
  status: string;
  missed: boolean;
  reason?: string;
  job_id?: number;
  related_jobs?: number[];
  queued?: boolean;
  started?: string;
  report_id?: number;
  from?: string;
  until?: string;
  action?: string;
  archived?: boolean;
  provisional?: boolean;
};

interface HistoryPage {
  workflows: { id: number; name: string }[];
  workflow_id: number;
  start: string;
  end: string;
  checked: string;
  cursor: string;
  cursor_workflow?: number;
  in_progress: boolean;
  warning?: string;
  items: Cycle[];
  next?: string;
}

const stamp = (date?: string) =>
  date && !date.startsWith("0001-") ? formatDateTime(date) : "暂无记录";

export function PatrolCycles({initialCurrent=false}:{initialCurrent?:boolean}) {
  const [mode, setMode] = useState<"current" | "preview" | null>(initialCurrent ? "current" : null);
  const [id, setId] = useState(0);
  const [date, setDate] = useState("");
  const [status, setStatus] = useState("");
  const [page, setPage] = useState<HistoryPage>();
  const [after, setAfter] = useState("");
  const [retry, setRetry] = useState(0);
  const [loading, setLoading] = useState(false);
  const [failed, setFailed] = useState(false);

  useEffect(() => {
    if (!mode) return;
    const controller = new AbortController();
    const params = new URLSearchParams({
      view: "cycles",
      workflow: String(id),
      history: mode === "preview" ? "1" : "0",
    });
    if (date) {
      const start = new Date(date + "T00:00:00");
      const end = new Date(start);
      end.setDate(end.getDate() + 1);
      params.set("from", new Date(start.getTime() - 1000).toISOString());
      params.set("until", new Date(end.getTime() - 1000).toISOString());
    }
    if (after) params.set("from", after);
    setLoading(true);
    setFailed(false);
    api
      .get<ApiResponse<HistoryPage>>(
        "/api/v1/workflows/patrol/findings?" + params.toString(),
        { signal: controller.signal, timeout: 15000 },
      )
      .then(({ data }) => {
        if (controller.signal.aborted) return;
        const result = data.data;
        if (!result) throw Error();
        setPage((old) =>
          after && old
            ? {
                ...result,
                start: old.start,
                items: [...old.items, ...result.items],
              }
            : result,
        );
      })
      .catch(() => {
        if (!controller.signal.aborted) setFailed(true);
      })
      .finally(() => {
        if (!controller.signal.aborted) setLoading(false);
      });
    return () => controller.abort();
  }, [mode, id, date, after, retry]);

  function reset() {
    setPage(undefined);
    setAfter("");
    setFailed(false);
  }
  const rows = page?.items ?? [];
  const visible = rows.filter((row) => !status || row.status === status);
  const waiting = rows.filter((row) => row.status === "waiting").length;
  const running = rows.filter((row) => row.status === "running").length;
  const failedRuns = rows.filter((row) => row.status === "failed").length;
  const missed = rows.filter((r) => r.missed).length;
  const recovered = rows.filter((r) => r.status === "caught_up").length;
  const unknown = rows.filter((r) => r.status === "unknown").length;
  const pending = rows.filter(
    (r) => r.missed && !r.archived && ["missing", "failed"].includes(r.status),
  ).length;
  return (
    <div className="patrol-cycles">
      <div className="patrol-cycles__actions">
        {(["current", "preview"] as const).map((v) => (
          <button
            type="button"
            key={v}
            className="editorial-quiet-action"
            aria-expanded={mode === v}
            onClick={() => {
              reset();
              setMode(mode === v ? null : v);
              setDate("");
              setStatus("");
            }}
          >
            {v === "current" ? "逐期核对" : "升级前 30 天预览"}
          </button>
        ))}
      </div>
      {mode && (
        <>
          <div className="patrol-cycles__actions">
            <select
              aria-label="核对工作流"
              value={id || page?.workflow_id || 0}
              onChange={(e) => {
                reset();
                setId(Number(e.target.value));
              }}
            >
              {(page?.workflows ?? []).map((w) => (
                <option key={w.id} value={w.id}>
                  {w.name}
                </option>
              ))}
            </select>
            <input
              aria-label="计划日期"
              type="date"
              value={date}
              onChange={(e) => {
                reset();
                setDate(e.target.value);
              }}
            />
            <select
              aria-label="执行状态"
              value={status}
              onChange={(e) => setStatus(e.target.value)}
            >
              <option value="">全部状态</option>
              {Object.entries(labels).map(([value, label]) => (
                <option key={value} value={value}>
                  {label}
                </option>
              ))}
            </select>
          </div>
          {failed && (
            <p role="alert">
              {page
                ? "后续期次读取失败，已保留当前结果。"
                : "无法读取，请核实排期、核对日期和巡检进度。"}
              <button
                type="button"
                className="editorial-quiet-action"
                disabled={loading}
                onClick={() => setRetry((n) => n + 1)}
              >
                {page ? "重试本页" : "重新读取"}
              </button>
            </p>
          )}
          {loading && <p role="status">正在核对期次…</p>}
          {page && (
            <>
              {mode === "preview" && (
                <p className="patrol-panel__hint">
                  以下是历史预览，不会补跑或写入巡检记录。
                </p>
              )}
              {page.warning && (
                <p className="patrol-panel__hint">{page.warning}</p>
              )}
              {mode === "current" && (
                <p className="patrol-panel__time">
                  上次完整核对至 {stamp(page.checked)}
                  {page.in_progress && (
                    <>
                      {" · 本轮尚未完成"}
                      {page.cursor_workflow === page.workflow_id &&
                        "，当前工作流已查至 " + stamp(page.cursor)}
                      {page.workflow_id > (page.cursor_workflow ?? 0) &&
                        "，当前工作流待核对"}
                      {page.workflow_id < (page.cursor_workflow ?? 0) &&
                        "，当前工作流已核对"}
                    </>
                  )}
                </p>
              )}
              <p className="patrol-panel__time">
                {stamp(page.start)} 至 {stamp(page.next || page.end)}
                {page.next && " · 仅统计已加载部分"}
              </p>
              <p className="patrol-cycles__summary">
                应执行 {rows.length - unknown} 期 · 定时执行{" "}
                {rows.filter((r) => r.status === "scheduled").length} 期 · 错过{" "}
                {missed} 期（已补跑 {recovered} 期，待处理 {pending} 期）
                {waiting > 0 && " · 待启动 " + waiting + " 期"}
                {running > 0 && " · 执行中 " + running + " 期"}
                {failedRuns > 0 && " · 失败 " + failedRuns + " 期"}
                {unknown > 0 && " · " + unknown + " 段排期待核实"}
              </p>
              <ul>
                {visible.map((row) => (
                  <li key={row.at + row.status}>
                    <time>{stamp(row.at)}</time>{" "}
                    <strong>
                      {row.missed && row.job_id && row.status !== "caught_up"
                        ? "补跑 · "
                        : ""}
                      {labels[row.status]}
                    </strong>{" "}
                    {row.provisional && "尚待巡检确认 · "}
                    {row.archived && "已归档"}
                    {row.started && (
                      <span>
                        {" "}
                        · 开始于 <time>{stamp(row.started)}</time>
                      </span>
                    )}
                    {row.status === "unknown" && row.from && (
                      <p>
                        缺少证据的区间从 <time>{stamp(row.from)}</time> 起
                      </p>
                    )}
                    {row.reason && <p>{row.reason}</p>}
                    {row.related_jobs?.map((n) => (
                      <Link
                        key={n}
                        prefetch={false}
                        href={`/workflows/${page.workflow_id}?tab=jobs&job=${n}`}
                      >
                        任务 {n}{" "}
                      </Link>
                    ))}
                    {row.action && <p>{row.action}</p>}
                    {!!row.job_id && (
                      <Link
                        prefetch={false}
                        href={`/workflows/${page.workflow_id}?tab=jobs&job=${row.job_id}`}
                      >
                        任务 {row.job_id}
                      </Link>
                    )}
                    {!!row.report_id && (
                      <>
                        {" "}
                        ·{" "}
                        <Link
                          prefetch={false}
                          href={`/workflows/${page.workflow_id}/reports/${row.job_id}`}
                        >
                          报告 {row.report_id}
                        </Link>{" "}
                        {row.from && row.until ? (
                          <>
                            · 覆盖 <time>{stamp(row.from)}</time> 至{" "}
                            <time>{stamp(row.until)}</time>
                          </>
                        ) : (
                          "· 报告覆盖范围待核实"
                        )}
                      </>
                    )}
                  </li>
                ))}
              </ul>
              {!visible.length && (
                <p>
                  {page.next
                    ? "已加载部分没有匹配期次，可继续查看"
                    : "当前范围没有匹配期次"}
                </p>
              )}
              {page.next && !failed && (
                <button
                  type="button"
                  disabled={loading}
                  className="editorial-quiet-action"
                  onClick={() => {
                    setId(page.workflow_id);
                    setAfter(page.next ?? "");
                  }}
                >
                  继续查看 · 核对终点 {stamp(page.end)}
                </button>
              )}
            </>
          )}
        </>
      )}
    </div>
  );
}

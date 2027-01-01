"use client";

// 工作流巡检面板（#756 §04）：在工作流管理页集中展示每日巡检的未处理
// 异常——影响、原因、最近动作与时间，并提供任务/报告的可追溯入口。
// 正常切源与无新内容不产生记录；巡检自身失败也在面板顶部提示。
import { groupFindings, labels, describe, episodes, type Batch } from "./patrolGroups";
import "./patrol.css";
import { PatrolCycles } from "./PatrolCycles";
import Link from "next/link";
import { useCallback, useEffect, useState, useRef } from "react";
import { api, handleVoidResponse } from "@/lib/api";
import type { ApiResponse } from "@/types";
import { formatDateTime } from "@/lib/timeUtils";
import {
  IconActivityHeartbeat,
  IconRefresh,
  IconArrowRight,
  IconChevronRight,
  IconChevronDown,
  IconChevronLeft,
  IconX,
} from "@tabler/icons-react";

export interface PatrolFinding {
  pending?: number;
  id: number;
  workflow_id: number;
  cycle_key: string;
  kind: string;
  kind_label: string;
  object_key: string;
  status: string;
  impact: string;
  reason: string;
  last_action: string;
  manual_hint?: string;
  occurrences: number;
  first_seen_at: string;
  last_seen_at: string;
  resolved_at?: string;
  job_id?: number;
  from?: string;
  until?: string;
  report_id?: number;
  included_report_id?: number;
  included_job_id?: number;
  entries?: { episode_id: number; job_id?: number; verified?: boolean; reason: string }[];
  evidence?: string;
  preview?: { action: string; evidence: string };
  category?: string;
  reviews?: number;
  due_at?: string;
  checked_at?: string;
  periods?: PatrolFinding[];
  open_periods?: number;
}

interface PatrolFindingsResponse {
  items: PatrolFinding[];
  patrol_failures: number;
  counts?: Record<string, number>;
  finished_at?: string;
  pending_at?: string;
  next?: string;
  groups?: number;
}

export default function WorkflowPatrolPanel({
  workflows = [],
}: {
  workflows?: { id: number; name: string }[];
}) {
  const [data, setData] = useState<PatrolFindingsResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [running, setRunning] = useState(false);
  const [error, setError] = useState<"load" | "run" | null>(null);
  const [opened, setOpened] = useState(false);
  const dialog = useRef<HTMLDialogElement>(null);
  const [selected, setSelected] = useState("");
  const [tab, setTab] = useState<"当前" | "历史" | "逐期核对">("当前");

  const [preview, setPreview] = useState(false);
  const load = useCallback(async (after = "", review = false) => {
    setLoading(true);
    try {
      const response = await api.get<ApiResponse<PatrolFindingsResponse>>(
        `/api/v1/workflows/patrol/findings?status=open&limit=50&view=review&preview=${review ? "1" : "0"}&after=${encodeURIComponent(after)}`,
      );
      if (!response.data?.data) throw new Error("巡检结果不可用");
      const page = response.data.data;
      setData((old) =>
        after && old
          ? {
              ...page,
              items: [
                ...old.items,
                ...page.items.filter((it) => !old.items.some((prev) => prev.id === it.id)),
              ],
            }
          : page,
      );
      setPreview(review);
      setError(null);
    } catch {
      setError("load");
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    load();
  }, [load]);

  const runNow = async () => {
    setRunning(true);
    try {
      const response = await api.post<ApiResponse<void>>("/api/v1/workflows/patrol/run", {});
      handleVoidResponse(response);
      await load();
    } catch {
      setError("run");
    } finally {
      setRunning(false);
    }
  };

  useEffect(() => {
    if (opened && !dialog.current?.open) dialog.current?.showModal();
  }, [opened]);
  useEffect(() => {
    if (opened && dialog.current) dialog.current.scrollTop = 0;
  }, [selected, tab, opened]);
  const items = data?.items ?? [];
  const patrolFailures = data?.patrol_failures ?? 0;
  if (loading && !data) {
    return <p role="status">正在读取巡检结果…</p>;
  }
  const counts = data?.counts;
  const batches = groupFindings(items);
  const current = batches.filter((b) => b.section !== "resolved" && b.section !== "performance");
  const openCount = counts?.open ?? current.reduce((sum, b) => sum + b.rows.length, 0);
  const first = current[0];
  const active = batches.find((b) => b.key === selected);
  const name = (row: PatrolFinding) =>
    workflows.find((w) => w.id === row.workflow_id)?.name || "工作流 #" + row.workflow_id;
  const title = (b: Batch) => name(b.rows[0]) + " · " + describe(b);
  const complete = current.reduce((sum, b) => sum + b.rows.length, 0) === openCount;
  const subtitle =
    patrolFailures || data?.pending_at
      ? first
        ? title(first)
        : ""
      : complete
        ? secondarySummary(current)
        : counts
          ? `需人工处理 ${counts.manual} 条 · 自动恢复中 ${counts.recovering} 条 · 待核对 ${counts.checking} 条`
          : "";
  function openDrawer(key = "") {
    setSelected(key);
    setTab("当前");
    setOpened(true);
  }
  const headline = patrolFailures
    ? "巡检自身有 " + patrolFailures + " 条失败记录"
    : data?.pending_at
      ? "巡检尚未完成，结果可能有变化"
      : !complete
        ? "未解决 " + openCount + " 条"
        : first
          ? title(first)
          : openCount
            ? "未解决 " + openCount + " 条"
            : "暂无巡检异常";
  const visible = batches.filter((b) =>
    tab === "历史" ? ["resolved", "performance"].includes(b.section) : tab === "当前" && current.includes(b),
  );

  return (
    <section className="patrol-summary" aria-label="工作流巡检">
      <div className="ps-line">
        <div className="ps-brand">
          <IconActivityHeartbeat size={22} aria-hidden />
          <div>
            每日巡检
            {data?.finished_at && (
              <time aria-label={"最近成功巡检 " + formatDateTime(data.finished_at)} title="最近成功巡检">
                {formatDateTime(data.finished_at)}
              </time>
            )}
          </div>
        </div>
        <div className="ps-story">
          {error && (
            <p role="alert" className="patrol-panel__failure">
              {error === "load" ? "巡检结果读取失败，请重新读取。" : "本次巡检未完成，请稍后再试。"}
              {data && "下方保留上次读取的结果。"}
            </p>
          )}
          {data && (
            <>
              <strong>{headline}</strong>
              {subtitle && <p>{subtitle}</p>}
            </>
          )}
        </div>
        {error === "load" ? (
          <button className="editorial-btn editorial-btn--primary" disabled={loading} onClick={() => load()}>
            重新读取
          </button>
        ) : (
          first &&
          !patrolFailures &&
          !data?.pending_at &&
          first.section === "manual" &&
          complete &&
          current.filter((b) => b.section === "manual").length === 1 && (
            <button className="editorial-btn editorial-btn--primary" onClick={() => openDrawer(first.key)}>
              核对{episodes(first.rows) ? "单集" : "详情"} <IconArrowRight size={16} />
            </button>
          )
        )}
        {data && (
          <button className="editorial-quiet-action ps-all" onClick={() => openDrawer()}>
            全部巡检 <IconChevronRight size={15} />
          </button>
        )}
      </div>
      {opened && (
        <dialog
          onClose={() => setOpened(false)}
          ref={dialog}
          className="ps-sheet"
          aria-label="每日巡检"
          onClick={(event) => {
            if (
              event.target === dialog.current &&
              event.clientX < event.currentTarget.getBoundingClientRect().left
            )
              dialog.current.close();
          }}
        >
          <div className="ps-top">
            <div className="ps-between">
              {active ? (
                <button className="editorial-quiet-action" onClick={() => setSelected("")}>
                  <IconChevronLeft size={16} />
                  全部巡检
                </button>
              ) : (
                <h2>每日巡检</h2>
              )}
              <button
                className="editorial-quiet-action"
                aria-label="关闭巡检"
                onClick={() => dialog.current?.close()}
              >
                <IconX size={20} />
              </button>
            </div>
            {!active && (
              <div className="ps-between">
                <div className="ps-tabs">
                  {(["当前", "历史", "逐期核对"] as const).map((t) => (
                    <button key={t} aria-pressed={tab === t} onClick={() => setTab(t)}>
                      {t}
                    </button>
                  ))}
                </div>
                <button
                  className="editorial-quiet-action"
                  disabled={loading || running}
                  onClick={error === "load" ? () => load() : runNow}
                >
                  <IconRefresh size={14} />
                  {loading ? "读取中…" : running ? "巡检中…" : error === "load" ? "重新读取" : "立即巡检"}
                </button>
              </div>
            )}
            {error && (
              <p className="patrol-panel__failure">
                {error === "load" ? "读取失败，保留上次结果" : "本次巡检未完成，请稍后再试。"}
              </p>
            )}
            {data?.pending_at && <p>本轮巡检尚未完成</p>}
            {!!patrolFailures && (
              <p className="patrol-panel__failure">
                每日巡检自身有 {patrolFailures} 条失败记录，下一轮仍会按计划执行。
              </p>
            )}
          </div>
          <div className="ps-body" key={active?.key || tab}>
            {active ? (
              <BatchDetail batch={active} name={name(active.rows[0])} />
            ) : tab === "逐期核对" ? (
              <PatrolCycles key={data?.finished_at} initialCurrent />
            ) : (
              <>
                {Object.entries(labels).map(([section, label]) => {
                  const rows = visible.filter((b) => b.section === section);
                  return (
                    rows.length > 0 && (
                      <section key={section}>
                        <h3 data-section={section}>{label}</h3>
                        {rows.map((b) => {
                          const r = b.rows[0];
                          return (
                            <button key={b.key} className="ps-row" onClick={() => setSelected(b.key)}>
                              <span>
                                {name(r)}
                                <small>
                                  {r.until
                                    ? formatDateTime(r.until)
                                    : r.cycle_key && Number.isFinite(Date.parse(r.cycle_key))
                                      ? formatDateTime(r.cycle_key)
                                      : r.job_id
                                        ? "任务 #" + r.job_id
                                        : formatDateTime(r.last_seen_at)}
                                </small>
                              </span>
                              <span>
                                {describe(b)} <IconChevronRight size={15} />
                              </span>
                            </button>
                          );
                        })}
                      </section>
                    )
                  );
                })}
                {!visible.length && (
                  <p>
                    {data?.next && (tab === "历史" || !complete)
                      ? "加载下一页查看更多记录"
                      : tab === "当前"
                        ? "暂无巡检异常"
                        : "暂无历史记录"}
                  </p>
                )}
                {counts && (
                  <p className="ps-meta">
                    {tab === "当前"
                      ? `未解决 ${openCount} 条 · 本轮新增 ${counts.new} 条 · 持续 ${counts.ongoing} 条`
                      : `已恢复 ${counts.resolved} 条 · 性能历史 ${counts.performance} 条`}
                  </p>
                )}
                {tab === "当前" && openCount > 0 && (
                  <button
                    className="editorial-quiet-action"
                    disabled={loading || running}
                    onClick={() => load("", !preview)}
                  >
                    {preview ? "退出预览" : "只读预览处置建议"}
                  </button>
                )}
                {preview && tab === "当前" && <p>仅核对已有记录，进入各期查看建议。</p>}
                {data?.next && (tab === "历史" || !complete) && (
                  <button
                    className="editorial-quiet-action ps-more"
                    disabled={loading || running}
                    onClick={() => load(data.next, preview)}
                  >
                    加载下一页
                  </button>
                )}
              </>
            )}
          </div>
        </dialog>
      )}
    </section>
  );
}

function secondarySummary(current: Batch[]) {
  const others = current.slice(1);
  const sections = new Set(others.map((batch) => batch.section));
  return Array.from(sections, (section) => {
    const matching = others.filter((batch) => batch.section === section);
    if (section === "included")
      return matching.reduce((sum, b) => sum + episodes(b.rows), 0) + " 集已收录待归档";
    if (section === "slow") return matching.length + " 次运行偏慢";
    return matching.length + " 期" + labels[section];
  }).join(" · ");
}

function BatchDetail({ batch, name }: { batch: Batch; name: string }) {
  const first = batch.rows[0];
  const shared = batch.rows.every((row) => row.evidence === first.evidence);
  const explanation =
    batch.section === "included"
      ? "已核对正式报告，等待巡检归档，无需重复补入。"
      : shared && first.evidence?.startsWith("缺少原筛选条件，")
        ? "缺少当期筛选条件，请对照原报告判断哪些单集需要补入。"
        : shared
          ? first.evidence
          : "";
  return (
    <>
      <h3 data-section={batch.section}>{describe(batch)}</h3>
      <h2>{name}</h2>
      {explanation && <p className="ps-meta">{explanation}</p>}
      {batch.rows.map((row) => (
        <details key={row.id} open={batch.rows.length === 1 && !row.entries?.length}>
          <summary>
            <span>
              {row.entries?.length ? (
                <>
                  <small>{row.impact?.match(/^节目 "(.+)" 当期/)?.[1] || row.impact || row.kind_label}</small>
                  {row.entries.map((entry) => (
                    <span key={entry.episode_id}>{"单集 #" + entry.episode_id}</span>
                  ))}
                </>
              ) : (
                row.impact
              )}
            </span>
            <IconChevronDown size={16} />
          </summary>
          <Period
            item={row}
            hideEvidence={
              shared &&
              (explanation === first.evidence || first.evidence?.startsWith("缺少原筛选条件，") === true)
            }
          />
        </details>
      ))}
    </>
  );
}
function Period({ item, hideEvidence }: { item: PatrolFinding; hideEvidence: boolean }) {
  return (
    <div className="patrol-panel__item">
      <div className="patrol-panel__row">
        <span className="patrol-panel__kind">{item.kind_label}</span>
        {item.occurrences > 1 && <span className="patrol-panel__times">巡检检出 {item.occurrences} 次</span>}
        <time className="patrol-panel__time">{formatDateTime(item.last_seen_at)}</time>
      </div>
      {item.entries?.length ? null : <p className="patrol-panel__impact">{item.impact}</p>}
      {item.from && item.until && !item.from.startsWith("0001") && (
        <p className="patrol-panel__time">
          原报告范围 {formatDateTime(item.from)} 至 {formatDateTime(item.until)}
        </p>
      )}
      {item.reason && <p className="patrol-panel__reason">原因：{item.reason}</p>}
      {item.last_action && <p className="patrol-panel__action">最近动作：{item.last_action}</p>}
      {item.manual_hint && <p className="patrol-panel__hint">需人工处理：{item.manual_hint}</p>}
      {item.preview && (
        <p className="patrol-panel__action">
          建议{item.preview.action}。{item.preview.evidence}
        </p>
      )}
      {!hideEvidence && !item.preview && item.evidence && (
        <p className="patrol-panel__action">{item.evidence}</p>
      )}
      {item.entries?.length ? (
        <ul className="patrol-panel__action">
          {item.entries.map((entry) => (
            <li key={entry.episode_id}>
              <Link prefetch={false} href={`/episodes/${entry.episode_id}`}>
                单集 #{entry.episode_id}
              </Link>
              {" · "}
              {entry.reason}
              {entry.verified && entry.job_id && (
                <Link prefetch={false} href={`/workflows/${item.workflow_id}/reports/${entry.job_id}`}>
                  {" "}
                  · 查看收录期次 #{entry.job_id}
                </Link>
              )}
            </li>
          ))}
        </ul>
      ) : null}
      {item.reviews != null && (
        <p className="patrol-panel__time">
          已复查 {item.reviews} 次{item.checked_at && <> · 上次 {formatDateTime(item.checked_at)}</>}
          {item.due_at && <> · 下次 {formatDateTime(item.due_at)}</>}
        </p>
      )}
      <div className="patrol-panel__links">
        {!item.workflow_id && (
          <Link prefetch={false} href="/workflows">
            查看工作流列表
          </Link>
        )}
        {item.included_report_id && item.included_report_id !== item.report_id && (
          <span>后续已收录于报告 #{item.included_report_id}</span>
        )}
        {item.included_job_id && item.workflow_id > 0 && (
          <Link prefetch={false} href={`/workflows/${item.workflow_id}/reports/${item.included_job_id}`}>
            核对收录报告
          </Link>
        )}
        {item.workflow_id > 0 && (
          <Link prefetch={false} href={`/workflows/${item.workflow_id}?tab=jobs`}>
            打开工作流
          </Link>
        )}
        {item.report_id != null && item.job_id != null && (
          <Link prefetch={false} href={`/workflows/${item.workflow_id}/reports/${item.job_id}`}>
            打开报告
          </Link>
        )}
        {item.job_id != null && (
          <Link prefetch={false} href={`/workflows/${item.workflow_id}?tab=jobs&job=${item.job_id}`}>
            打开任务 {item.job_id}
          </Link>
        )}
      </div>
    </div>
  );
}

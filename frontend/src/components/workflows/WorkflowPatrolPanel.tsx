"use client";

// 工作流巡检面板（#756 §04）：在工作流管理页集中展示每日巡检的未处理
// 异常——影响、原因、最近动作与时间，并提供任务/报告的可追溯入口。
// 正常切源与无新内容不产生记录；巡检自身失败也在面板顶部提示。
import { PatrolCycles } from "./PatrolCycles";
import Link from "next/link";
import { useCallback, useEffect, useState } from "react";
import { api, handleVoidResponse } from "@/lib/api";
import type { ApiResponse } from "@/types";
import { formatDateTime } from "@/lib/timeUtils";
import { IconAlertTriangle, IconRefresh } from "@tabler/icons-react";

interface PatrolFinding {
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
  pending?: number;
  report_id?: number;
  included_report_id?: number;
  included_job_id?: number;
  entries?: {episode_id: number; job_id?: number; verified?: boolean; reason: string}[];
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

export default function WorkflowPatrolPanel() {
  const [data, setData] = useState<PatrolFindingsResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [running, setRunning] = useState(false);
  const [error, setError] = useState<"load" | "run" | null>(null);
  const [expanded, setExpanded] = useState(false);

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
              items: [...old.items, ...page.items.filter((it) => !old.items.some((prev) => prev.id === it.id))],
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

  const items = data?.items ?? [];
  const patrolFailures = data?.patrol_failures ?? 0;
  if (loading && !data) {
    return <p role="status">正在读取巡检结果…</p>;
  }
  const counts = data?.counts;

  const visible = expanded ? items : items.slice(0, 3);

  return (
    <section className="patrol-panel" aria-label="工作流巡检">
      <div className="patrol-panel__head">
        <h2 className="patrol-panel__title">
          <IconAlertTriangle size={16} aria-hidden="true" />
          {data && (counts?.open ?? items.length) > 0 ? "巡检发现" : "工作流巡检"}
          {data && <span className="patrol-panel__count">{counts?.open ?? items.length}</span>}
        </h2>
        <button
          type="button"
          className="editorial-quiet-action"
          onClick={error === "load" ? () => load() : runNow}
          disabled={running || loading}
        >
          <IconRefresh size={14} aria-hidden="true" />
          {loading ? "读取中…" : running ? "巡检中…" : error === "load" ? "重新读取" : "立即巡检"}
        </button>
      </div>
      {error && (
        <p role="alert" className="patrol-panel__failure">
          {error === "load" ? "巡检结果读取失败，请重新读取。" : "本次巡检未完成，请稍后再试。"}
          {data && "下方保留上次读取的结果。"}
        </p>
      )}
      {data && <PatrolCycles key={data.finished_at} />}
      {data?.finished_at && <p className="patrol-panel__time">最近成功巡检 {formatDateTime(data.finished_at)}</p>}
      {!!counts?.open && (
        <button
          type="button"
          disabled={running || loading}
          className="editorial-quiet-action"
          onClick={() => load("", !preview)}
        >
          {preview ? "退出预览" : "只读预览处置建议"}
        </button>
      )}
      {preview && <p role="status">本次预览仅核对现有记录。展开各期可查看依据。</p>}
      {data?.pending_at && <p role="status">巡检尚未完成，结果可能有变化</p>}
      {counts && (
        <div className="patrol-panel__reason">
          <p>
            未解决 {counts.open} 期（本轮新增 {counts.new}，持续 {counts.ongoing}）
          </p>
          <p>
            其中需人工处理 {counts.manual}，自动恢复中 {counts.recovering}，待核对内容 {counts.checking}
          </p>
          <p>
            已恢复 {counts.resolved} 期 · 性能历史 {counts.performance} 期
          </p>
        </div>
      )}
      {data && !items.length && patrolFailures === 0 && <p>暂无巡检异常</p>}
      {patrolFailures > 0 && (
        <p className="patrol-panel__failure" role="status">
          每日巡检自身有 {patrolFailures} 条未完成记录，下一轮仍会按计划执行。
        </p>
      )}
      <ul className="patrol-panel__list">
        {visible.map((item) => (
          <li key={item.id} className="patrol-panel__item">
            {item.periods ? (
              <details>
                <summary className="cursor-pointer break-words" style={{ overflowWrap: "anywhere" }}>
                  <strong>{categories[item.category ?? ""]}</strong> · {item.impact}
                  <span className="patrol-panel__times">
                    {item.kind === "feed_failed" ? "抓取失败 " : "涉及 "}
                    {item.periods.length} 期
                    {item.open_periods != null && item.open_periods < item.periods.length && (
                      <> · 未解决 {item.open_periods} 期</>
                    )}
                  </span>
                </summary>
                {item.periods.map((period) => (
                  <Period key={period.id} item={period} />
                ))}
              </details>
            ) : (
              <Period item={item} />
            )}
          </li>
        ))}
      </ul>
      {(items.length > visible.length || data?.next) && !expanded && (
        <button
          type="button"
          className="editorial-quiet-action patrol-panel__more"
          onClick={() => setExpanded(true)}
        >
          显示其余 {(data?.groups ?? items.length) - visible.length} 组
        </button>
      )}
      {data?.next && expanded && !error && (
        <button
          className="editorial-quiet-action patrol-panel__more"
          type="button"
          disabled={loading}
          onClick={() => load(data.next, preview)}
        >
          加载下一页
        </button>
      )}
    </section>
  );
}

const categories: Record<string, string> = {
  manual: "需人工处理",
  recovering: "自动恢复中",
  checking: "待核对内容",
  resolved: "已恢复",
  performance: "性能历史",
};

function Period({ item }: { item: PatrolFinding }) {
  return (
    <div className="patrol-panel__item">
      {item.category && <span className="patrol-panel__reason">{categories[item.category]}</span>}
      <div className="patrol-panel__row">
        <span className="patrol-panel__kind">{item.kind_label}</span>
        {item.occurrences > 1 && <span className="patrol-panel__times">巡检检出 {item.occurrences} 次</span>}
        <time className="patrol-panel__time">{formatDateTime(item.last_seen_at)}</time>
      </div>
      <p className="patrol-panel__impact">{item.impact}</p>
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
      {!item.preview && item.evidence && <p className="patrol-panel__action">{item.evidence}</p>}
      {item.entries?.length ? (
        <ul className="patrol-panel__action">
          {item.entries.map((entry) => (
            <li key={entry.episode_id}>
              <Link prefetch={false} href={`/episodes/${entry.episode_id}`}>单集 #{entry.episode_id}</Link>
              {" · "}{entry.reason}
              {entry.verified && entry.job_id && <Link prefetch={false} href={`/workflows/${item.workflow_id}/reports/${entry.job_id}`}> · 查看收录期次 #{entry.job_id}</Link>}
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
        {!item.workflow_id && <Link prefetch={false} href="/workflows">查看工作流列表</Link>}
        {item.included_report_id && item.included_report_id !== item.report_id && (
          <span>后续已收录于报告 #{item.included_report_id}</span>
        )}
        {item.included_job_id && item.workflow_id > 0 && (
          <Link prefetch={false} href={`/workflows/${item.workflow_id}/reports/${item.included_job_id}`}>核对收录报告</Link>
        )}
        {item.workflow_id > 0 && <Link prefetch={false} href={`/workflows/${item.workflow_id}?tab=jobs`}>打开工作流</Link>}
        {item.report_id != null && item.job_id != null && (
          <Link prefetch={false} href={`/workflows/${item.workflow_id}/reports/${item.job_id}`}>打开报告</Link>
        )}
        {item.job_id != null && (
          <Link prefetch={false} href={`/workflows/${item.workflow_id}?tab=jobs&job=${item.job_id}`}>打开任务 {item.job_id}</Link>
        )}
      </div>
    </div>
  );
}

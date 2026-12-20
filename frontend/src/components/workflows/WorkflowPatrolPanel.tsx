"use client";

// 工作流巡检面板（#756 §04）：在工作流管理页集中展示每日巡检的未处理
// 异常——影响、原因、最近动作与时间，并提供任务/报告的可追溯入口。
// 正常切源与无新内容不产生记录；巡检自身失败也在面板顶部提示。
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
  report_id?: number;
}

interface PatrolFindingsResponse {
  items: PatrolFinding[];
  patrol_failures: number;
}

export default function WorkflowPatrolPanel() {
  const [data, setData] = useState<PatrolFindingsResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [running, setRunning] = useState(false);
  const [error, setError] = useState<"load" | "run" | null>(null);
  const [expanded, setExpanded] = useState(false);

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const response = await api.get<ApiResponse<PatrolFindingsResponse>>(
        "/api/v1/workflows/patrol/findings?status=open&limit=50"
      );
      if (!response.data?.data) throw new Error("巡检结果不可用");
      setData(response.data.data);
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
  if (!error && items.length === 0 && patrolFailures === 0) return null;

  const visible = expanded ? items : items.slice(0, 3);

  return (
    <section className="patrol-panel" aria-label="工作流巡检">
      <div className="patrol-panel__head">
        <h2 className="patrol-panel__title">
          <IconAlertTriangle size={16} aria-hidden="true" />
          {data ? "巡检发现" : "工作流巡检"}
          {data && <span className="patrol-panel__count">{items.length}</span>}
        </h2>
        <button
          type="button"
          className="editorial-quiet-action"
          onClick={error === "load" ? load : runNow}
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
      {patrolFailures > 0 && (
        <p className="patrol-panel__failure" role="status">
          每日巡检自身有 {patrolFailures} 条未完成记录，下一轮仍会按计划执行。
        </p>
      )}
      <ul className="patrol-panel__list">
        {visible.map((item) => (
          <li key={item.id} className="patrol-panel__item">
            <div className="patrol-panel__row">
              <span className="patrol-panel__kind">{item.kind_label}</span>
              {item.occurrences > 1 && (
                <span className="patrol-panel__times">×{item.occurrences}</span>
              )}
              <time className="patrol-panel__time">{formatDateTime(item.last_seen_at)}</time>
            </div>
            <p className="patrol-panel__impact">{item.impact}</p>
            {item.reason && <p className="patrol-panel__reason">原因：{item.reason}</p>}
            {item.last_action && <p className="patrol-panel__action">最近动作：{item.last_action}</p>}
            {item.manual_hint && <p className="patrol-panel__hint">需人工处理：{item.manual_hint}</p>}
            <div className="patrol-panel__links">
              {item.workflow_id > 0 && (
                <a href={`/workflows/${item.workflow_id}?tab=jobs`}>打开工作流</a>
              )}
              {item.report_id != null && item.job_id != null && (
                <a href={`/workflows/${item.workflow_id}/reports/${item.job_id}`}>打开报告</a>
              )}
              {item.job_id != null && (
                <a href={`/workflows/${item.workflow_id}?tab=jobs&job=${item.job_id}`}>
                  打开任务 {item.job_id}
                </a>
              )}
            </div>
          </li>
        ))}
      </ul>
      {items.length > visible.length && (
        <button
          type="button"
          className="editorial-quiet-action patrol-panel__more"
          onClick={() => setExpanded(true)}
        >
          显示其余 {items.length - visible.length} 条
        </button>
      )}
    </section>
  );
}

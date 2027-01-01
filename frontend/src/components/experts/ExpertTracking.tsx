"use client";

import Link from "next/link";
import { useEffect, useState } from "react";
import useSWR from "swr";
import { api, handleResponse, inlineApiErrorConfig } from "@/lib/api/client";
import type { ApiResponse } from "@/types";
import type { ExpertSpeechSample } from "@/lib/api/expert";
import styles from "./ExpertTracking.module.css";

const statusLabels = {
  review: "待核对",
  conflict: "需单独核对",
  deferred: "暂缓",
  verified: "系统核验",
  confirmed: "用户确认",
  rejected: "已排除",
  failed: "核验失败",
};

type Item = {
  id: number;
  revision: number;
  episode_id: number;
  artifact_id: number;
  title: string;
  podcast: string;
  name: string;
  speaker: string;
  status: keyof typeof statusLabels;
  reason: string;
  warning: string;
  fragments: number;
  samples: ExpertSpeechSample[];
};

type Overview = {
  paused: boolean;
  total: number;
  checked: number;
  missing: number;
  waiting: number;
  allowance: number;
  requests: number;
  extractions: number;
  items: Item[];
};

const fetchOverview = async (url: string) =>
  handleResponse(await api.get<ApiResponse<Overview>>(url, inlineApiErrorConfig));

function stamp(ms: number) {
  const t = Math.floor(ms / 1000);
  return Math.floor(t / 60) + ":" + String(t % 60).padStart(2, "0");
}

const keyOf = (item: Item) => item.id + "/" + item.revision;

export function ExpertTracking({ expertId, onChange }: { expertId: number; onChange: () => void }) {
  const url = "/api/v1/experts/" + expertId + "/tracking";
  const { data, error, mutate } = useSWR<Overview>(url, fetchOverview, {
    refreshInterval: (latest) => latest?.paused ? 0 : 30000,
    shouldRetryOnError: false,
  });
  const [selected, setSelected] = useState<string[]>([]);
  const [busy, setBusy] = useState(false);
  const [issue, setIssue] = useState("");
  const [playing, setPlaying] = useState("");
  const [history, setHistory] = useState(false);

  // 档案改判也会使未收录的候选失去参照。暂停追踪时同样要即时复核，并仅撤下已失效的勾选与试听。
  useEffect(() => {
    const recheck = (event: Event) => {
      if ((event as CustomEvent<number>).detail !== expertId) return;
      void mutate();
    };
    window.addEventListener("expert-public-changed", recheck);
    return () => window.removeEventListener("expert-public-changed", recheck);
  }, [expertId, mutate]);

  useEffect(() => {
    if (!data) return;
    const validSelect = new Set(
      data.items
        .filter((item) => item.status === "review" && item.samples.length > 0)
        .map(keyOf),
    );
    const validPlay = new Set(
      data.items.flatMap((item) =>
        item.samples.map((sample) => keyOf(item) + "/" + sample.fragment_order),
      ),
    );
    setSelected((prev) => {
      const next = prev.filter((key) => validSelect.has(key));
      return next.length === prev.length ? prev : next;
    });
    setPlaying((prev) => (prev && !validPlay.has(prev) ? "" : prev));
  }, [data]);


  if (!data) {
    return error ? (
      <p className="expert-appearance-reason">
        追踪进度暂时无法读取。
        <button type="button" className="editorial-quiet-action" onClick={() => void mutate()}>重新加载</button>
      </p>
    ) : <p className="expert-detail-stats">正在读取追踪进度…</p>;
  }

  const pending = data.items.filter((item) => ["review", "conflict", "failed"].includes(item.status));
  const prior = data.items.filter((item) => !pending.includes(item));
  const chosen = pending.filter((item) => item.status === "review" && selected.includes(keyOf(item)));

  async function act(action: "confirm" | "defer" | "undo" | "reject" | "retry", rows: Item[]) {
    if (!rows.length || busy) return;
    setBusy(true);
    setIssue("");
    try {
      const body = { action, items: rows.map(({ id, revision }) => ({ id, revision })) };
      const result = handleResponse(await api.post<ApiResponse<Overview>>(url, body, inlineApiErrorConfig));
      await mutate(result, { revalidate: false });
      setSelected([]);
      setPlaying("");
      onChange();
    } catch {
      setIssue("操作未完成。请刷新进度，核对最新的出场和发言。");
    } finally {
      setBusy(false);
    }
  }

  function renderItem(item: Item) {
    const { status } = item;
    const confirmable = status === "review" && item.samples.length > 0;
    const accepted = status === "confirmed" || status === "verified";
    return (
      <li className="expert-appearance" key={keyOf(item)}>
        <div className="expert-appearance-main">
          <div className="expert-appearance-head">
            {confirmable && (
              <input
                type="checkbox"
                aria-label={"选择「" + item.title + "」的 " + item.fragments + " 段发言"}
                checked={selected.includes(keyOf(item))}
                disabled={busy}
                onChange={(event) => setSelected(event.target.checked
                  ? [...selected, keyOf(item)] : selected.filter((key) => key !== keyOf(item)))}
              />
            )}
            <Link href={"/episodes/" + item.episode_id + "?tab=transcript"} prefetch={false} className="expert-appearance-episode">
              {item.podcast} · {item.title}
            </Link>
            <span className={"expert-appearance-validity is-" + (accepted ? "valid" : "version_drifted")}>
              {statusLabels[status]}
            </span>
          </div>
          <p className={styles.reason}>
            {[item.name, item.speaker, item.fragments ? item.fragments + " 段发言" : "", item.reason].filter(Boolean).join(" · ")}
          </p>
          {item.warning && !accepted && <p className="expert-appearance-reason">{item.warning}</p>}
          {item.samples.map((sample) => {
            const key = keyOf(item) + "/" + sample.fragment_order;
            const href = "/episodes/" + item.episode_id + "?tab=transcript&artifact=transcript&source=" +
              encodeURIComponent(sample.source_version) + "&fragment=" + sample.fragment_order;
            return (
              <div key={key}>
                <div className="expert-sample">
                  <blockquote>{sample.text}</blockquote>
                  <Link className="expert-sample-jump" href={href} prefetch={false}>{stamp(sample.start_ms)} ↗</Link>
                  <button className="editorial-quiet-action" type="button" onClick={() => setPlaying(playing === key ? "" : key)}>
                    {playing === key ? "收起" : "试听"}
                  </button>
                </div>
                {playing === key && (
                  <audio
                    className={styles.player}
                    controls
                    autoPlay
                    aria-label={"试听 " + stamp(sample.start_ms)}
                    src={"/api/v1/artifact-sets/" + item.artifact_id + "/audio#t=" + sample.start_ms / 1000}
                  />
                )}
              </div>
            );
          })}
          <div className="expert-detail-actions">
            {status === "conflict" && (
              <Link className="expert-sample-jump" href={"/episodes/" + item.episode_id + "?tab=transcript"} prefetch={false}>
                去单集核对人物与发言 ↗
              </Link>
            )}
            {confirmable && (
              <button type="button" className="editorial-quiet-action" disabled={busy} onClick={() => void act("confirm", [item])}>
                确认本人及 {item.fragments} 段发言
              </button>
            )}
            {status === "review" && (
              <button type="button" className="editorial-quiet-action" disabled={busy} onClick={() => void act("defer", [item])}>暂缓</button>
            )}
            {(status === "review" || status === "conflict" || accepted) && (
              <button type="button" className="editorial-quiet-action" disabled={busy} onClick={() => void act("reject", [item])}>
                {accepted ? "撤销收录" : "排除本集"}
              </button>
            )}
            {(status === "rejected" || status === "deferred") && (
              <button type="button" className="editorial-quiet-action" disabled={busy} onClick={() => void act("undo", [item])}>恢复待核对</button>
            )}
            {status === "failed" && (
              <button type="button" className="editorial-quiet-action" disabled={busy || data?.paused} onClick={() => void act("retry", [item])}>重新排队</button>
            )}
          </div>
        </div>
      </li>
    );
  }

  return (
    <section className={"expert-appearances " + styles.panel} aria-label="出场追踪">
      <div className="expert-section-head">
        <h2 className="expert-section-title">出场追踪{data.paused && " · 已暂停"}</h2>
        <button type="button" className="editorial-quiet-action" disabled={busy} onClick={() => { void mutate(); onChange(); }}>刷新进度</button>
      </div>
      <p className="expert-detail-stats">
        已检查 {data.checked} / {data.total} 集 · 库内另有 {data.missing} 集无逐字稿
      </p>
      <p className={styles.reason}>
        订阅识别 {data.requests} 次 · 观点整理 {data.extractions} 次 · 全库自动任务剩余 {data.allowance} 次
        {data.waiting > 0 && " · " + data.waiting + " 集等待额度"}
      </p>
      {issue && <p role="alert" className="expert-appearance-reason">{issue}</p>}
      {chosen.length > 0 && (
        <div className="expert-detail-actions">
          <button type="button" className="editorial-btn editorial-btn--primary" disabled={busy} onClick={() => void act("confirm", chosen)}>
            确认所选 {chosen.length} 集 · 共 {chosen.reduce((sum, item) => sum + item.fragments, 0)} 段发言
          </button>
          <button type="button" className="editorial-quiet-action" disabled={busy} onClick={() => void act("defer", chosen)}>暂缓所选</button>
        </div>
      )}
      {pending.length > 0 ? <ul>{pending.map(renderItem)}</ul> : <p className={styles.reason}>暂无待核对的出场。</p>}
      {prior.length > 0 && (
        <>
          <button type="button" className="editorial-quiet-action" aria-expanded={history} onClick={() => setHistory(!history)}>
            {history ? "收起" : "查看"}已处理与暂缓记录（{prior.length}）
          </button>
          {history && <ul>{prior.map(renderItem)}</ul>}
        </>
      )}
    </section>
  );
}

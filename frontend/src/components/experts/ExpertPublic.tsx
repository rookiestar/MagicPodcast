"use client";

import { useCallback, useEffect, useRef, useState } from "react";
import { api, handleResponse, inlineApiErrorConfig } from "@/lib/api/client";
import type { ApiResponse } from "@/types";

const kinds = {
  authored: "本人署名",
  interview: "原始访谈",
  institution: "履历 · 仅代表当时",
  media: "媒体转述",
};

const statuses: Record<string, string> = {
  disabled: "尚未启用公开资料核查",
  pending: "已排队，等待核查",
  running: "正在核查原文",
  paused: "已暂停追踪",
  checked: "核查完成",
  no_clue: "公开节目介绍中缺少可核对的姓名或身份线索",
  unavailable: "部分资料暂时无法核查，稍后会重试",
  limited: "今天的核查次数已用完，明天自动继续",
  budget: "订阅暂不可用，已暂停核查",
};

type PublicSource = {
  id: number;
  url: string;
  title: string;
  author: string;
  published_at: string;
  checked_at: string;
  identity_evidence: string;
  kind: keyof typeof kinds;
  topic: string;
  quote: string;
  status: "active" | "expired" | "excluded" | "review";
};

type PublicDetail = {
  sources: PublicSource[];
  check: { status: string; checked_at?: string; next_at?: string };
  can_refresh: boolean;
};

function shortDate(value: string) {
  return new Date(value).toLocaleDateString("zh-CN");
}

export default function ExpertPublic({ expertID }: { expertID: number }) {
  const path = `/api/v1/experts/${expertID}/public`;
  const [detail, setDetail] = useState<PublicDetail>();
  const [error, setError] = useState("");
  const [excluding, setExcluding] = useState<number>();
  const [busy, setBusy] = useState(false);
  const generation = useRef<symbol | null>(null);
  const activeSources = useRef<string | null>(null);
  const load = useCallback(async (action?: string) => {
    const token = Symbol();
    generation.current = token;
    setBusy(Boolean(action));
    try {
      const response = action
        ? await api.post<ApiResponse<PublicDetail>>(`${path}/${action}`, {}, inlineApiErrorConfig)
        : await api.get<ApiResponse<PublicDetail>>(path, inlineApiErrorConfig);
      if (token !== generation.current) return;
      const next = handleResponse(response);
      const ids = next.sources.filter((s) => s.status === "active").map((s) => s.id).join(",");
      if (activeSources.current !== null && activeSources.current !== ids) {
        window.dispatchEvent(new CustomEvent("expert-public-changed", { detail: expertID }));
      }
      activeSources.current = ids;
      setDetail(next);
      setError("");
      if (action) setExcluding(undefined);
    } catch {
      if (token === generation.current) {
        setError(action ? "操作没有完成，请稍后重试。" : "暂时无法读取公开资料。");
      }
    } finally {
      if (token === generation.current) setBusy(false);
    }
  }, [expertID, path]);

  const status = detail?.check.status;
  useEffect(() => {
    void load();
    return () => { generation.current = null; };
  }, [load]);

  useEffect(() => {
    if (!detail || busy || status === "disabled" || status === "paused") return;
    const interval = window.setInterval(() => {
      if (!document.hidden) void load();
    }, status === "running" || status === "pending" ? 10_000 : 60_000);
    return () => window.clearInterval(interval);
  }, [detail, status, busy, load]);

  const topics = new Map<string, PublicSource[]>();
  const review: PublicSource[] = [];
  const inactive: PublicSource[] = [];
  for (const source of detail?.sources ?? []) {
    if (source.status === "review") review.push(source);
    else if (source.status !== "active") inactive.push(source);
    else {
      const topic = source.kind === "institution" ? "履历" : source.topic;
      if (!topics.has(topic)) topics.set(topic, []);
      topics.get(topic)?.push(source);
    }
  }

  function sources(items: PublicSource[]) {
    return (
      <ol className="expert-statements">
        {items.map((item) => (
          <li key={item.id} className="expert-statement" style={{ overflowWrap: "anywhere" }}>
            <div className="expert-statement-head">
              <span className="expert-kind-badge is-quote">{kinds[item.kind]}</span>
              <time className="expert-statement-time">{item.published_at}</time>
              <span className="expert-statement-source">{item.author}</span>
              {item.status === "excluded" && <span className="expert-relation-badge">已排除</span>}
              {item.status === "expired" && <span className="expert-relation-badge">已失效</span>}
            </div>
            <p className="expert-statement-text">{item.quote}</p>
            <p className="expert-statement-conditions">
              <a href={item.url} target="_blank" rel="noopener noreferrer" className="expert-sample-jump">
                {item.title} ↗
              </a>
            </p>
            <details className="expert-statement-source">
              <summary>身份依据 · {shortDate(item.checked_at)} 核实</summary>
              <p>{item.identity_evidence}</p>
              {item.status !== "excluded" && (
                excluding === item.id ? (
                  <>
                    <p>排除后，问答会停用这篇原文，以后也不会自动加回。</p>
                    <div className="expert-statement-actions">
                      <button type="button" className="editorial-quiet-action expert-danger-action" disabled={busy}
                        onClick={() => void load(`${item.id}/exclude`)}>确认排除</button>
                      <button type="button" className="editorial-quiet-action" disabled={busy}
                        onClick={() => setExcluding(undefined)}>取消</button>
                    </div>
                  </>
                ) : (
                  <button type="button" className="editorial-quiet-action" disabled={busy}
                    onClick={() => setExcluding(item.id)}>排除本页</button>
                )
              )}
            </details>
          </li>
        ))}
      </ol>
    );
  }

  return (
    <section aria-label="公开资料" className="expert-timeline">
      <div className="expert-section-head">
        <h2 className="expert-section-title">公开资料</h2>
        {detail?.can_refresh && (
          <button type="button" className="editorial-quiet-action" disabled={busy}
            onClick={() => void load("refresh")}>重新核查</button>
        )}
      </div>
      {error && (
        <p role="alert" className="expert-empty-hint">
          {error}
          <button type="button" className="editorial-quiet-action" onClick={() => void load()}>重新读取</button>
        </p>
      )}
      {detail && (
        <p className="expert-empty-hint" role="status">
          {statuses[detail.check.status]}
          {detail.check.checked_at && ` · 上次核查 ${shortDate(detail.check.checked_at)}`}
          {status === "checked" && topics.size === 0 && " · 暂无可引用原文"}
        </p>
      )}
      {Array.from(topics, ([topic, items]) => (
        <div key={topic} className="expert-topic">
          <h3 className="expert-topic-title">{topic}</h3>
          {sources(items)}
        </div>
      ))}
      {review.length > 0 && (
        <details className="expert-topic">
          <summary className="expert-topic-title">待核对（{review.length}）</summary>
          <p className="expert-empty-hint">转述或仍有分歧的材料仅供核对，问答不会引用。</p>
          {sources(review)}
        </details>
      )}
      {inactive.length > 0 && (
        <details className="expert-topic">
          <summary className="expert-topic-title">已停用（{inactive.length}）</summary>
          {sources(inactive)}
        </details>
      )}
    </section>
  );
}

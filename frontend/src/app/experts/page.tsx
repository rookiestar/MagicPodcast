"use client";

// 专家库一级入口（#766 #768）：按姓名、别名、机构或议题查找专家；
// 查询条件保存在网址参数，返回列表时恢复查询与位置。

import Link from "next/link";
import { Suspense, useEffect, useMemo, useRef, useState } from "react";
import PageLayout from "@/components/layout/PageLayout";
import { useRouter } from "next/navigation";
import { expertApi, type DiscoveryEpisode, type ExpertListItem } from "@/lib/api/expert";
import { getApiErrorMessage } from "@/lib/api/errorHandler";
import { singleParam, updateQuery, useLocationHref } from "@/lib/navigation";
import { ExpertsGridSkeleton } from "./ExpertsGridSkeleton";

function RecentEpisodes() {
  const [episodes, setEpisodes] = useState<DiscoveryEpisode[]>([]);
  const [message, setMessage] = useState("");
  const [retry, setRetry] = useState(0);
  useEffect(() => {
    const controller = new AbortController();
    async function load() {
      const config = { signal: controller.signal, errorPresentation: "inline" as const };
      const scope = {
        mode: "episode" as const,
        query: "",
        podcast_tags: [],
        episode_tags: [],
        from: "",
        until: "",
        transcript: "yes",
        confirmed: "yes",
        offset: 0,
      };
      try {
        let data = await expertApi.discover(scope, config);
        if (!data.items.some((item) => item.people?.length)) {
          data = await expertApi.discover({ ...scope, confirmed: "" }, config);
        }
        if (!controller.signal.aborted) {
          setEpisodes(data.items.slice(0, 4));
          setMessage(data.items.length ? "" : "还没有逐字稿，先去播客挑选一集。");
        }
      } catch (error) {
        if (!controller.signal.aborted) setMessage(getApiErrorMessage(error));
      }
    }
    void load();
    return () => controller.abort();
  }, [retry]);
  return (
    <section className="expert-recent">
      {message && (
        <p>
          {message}{" "}
          {message.startsWith("还没有") ? (
            <Link href="/podcasts">我的播客</Link>
          ) : (
            <button className="editorial-quiet-action" onClick={() => setRetry(retry + 1)}>
              重试
            </button>
          )}
        </p>
      )}
      {episodes.map((item) => (
        <article key={item.id} className="expert-result">
          <p className="type-secondary">
            {item.podcast} · {item.title}
          </p>
          <div className="expert-topics">
            {item.people?.length ? (
              item.people.map((row) => (
                <Link
                  key={row.person_id}
                  className="editorial-quiet-action"
                  href={
                    row.holder
                      ? "/experts/" + row.holder.id
                      : `/experts/new?episode=${item.id}&person=${row.person_id}`
                  }
                >
                  {row.person_name}
                  {row.identity_note && " · " + row.identity_note}
                </Link>
              ))
            ) : (
              <Link href={`/episodes/${item.id}?tab=transcript`}>核对人物与发言</Link>
            )}
          </div>
        </article>
      ))}
    </section>
  );
}

function ExpertsContent() {
  const href = useLocationHref();
  const searchParams = useMemo(
    () => new URL(href || "/experts", "http://navigation.local").searchParams,
    [href],
  );
  const query = singleParam(searchParams, "q") ?? "";
  const topic = singleParam(searchParams, "topic") ?? "";
  const [inputValue, setInputValue] = useState(query);
  const composing = useRef(false);
  const [allTopics, setAllTopics] = useState<string[]>([]);
  const [items, setItems] = useState<ExpertListItem[]>([]);
  const [total, setTotal] = useState<number | null>(null);
  const [loading, setLoading] = useState(true);
  const [loadingMore, setLoadingMore] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const router = useRouter();
  const [reloadKey, setReloadKey] = useState(0);
  const pageVersion = useRef(0);
  const nextOffset = useRef(0);
  const restoreFocusID = useRef(0);
  const [failedMore, setFailedMore] = useState(false);
  const debounceRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  // 外部地址变化（如浏览器返回）时同步输入框。
  useEffect(() => {
    setInputValue(query);
  }, [query]);

  useEffect(() => {
    pageVersion.current++;
    nextOffset.current = 0;
    restoreFocusID.current = 0;
    setFailedMore(false);
    setLoadingMore(false);
    let cancelled = false;
    setLoading(true);
    let frame: number;
    async function load() {
      let cursor = 0;
      let focusID = 0;
      try {
        const saved = JSON.parse(sessionStorage.getItem("expert-list-origin") ?? "null");
        if (saved && saved.query === query && saved.topic === topic) {
          cursor = Number(saved.index) || 0;
          focusID = Number(saved.id) || 0;
          restoreFocusID.current = focusID;
        }
      } catch {
        // 禁用会话存储时，网址仍然保留检索条件。
      }
      const records = new Map<number, ExpertListItem>();
      let offset = 0;
      for (;;) {
        const result = await expertApi.list({
          q: query || undefined,
          ...(topic && { topic }),
          ...(offset && { offset }),
          limit: 200,
        });
        if (cancelled) return;
        for (const row of result.items) records.set(row.id, row);
        const rows = Array.from(records.values());
        setItems(rows);
        if (!topic) setAllTopics(Array.from(new Set(rows.flatMap((row) => row.topics ?? []))));
        setTotal(result.total);
        setError(null);
        offset += result.items.length;
        nextOffset.current = offset;
        if (
          !result.items.length ||
          !focusID ||
          records.has(focusID) ||
          offset > cursor ||
          offset >= result.total
        )
          break;
      }
      if (focusID) {
        restoreFocusID.current = 0;
        frame = requestAnimationFrame(() => {
          if (cancelled) return;
          restoreCard(focusID);
        });
      }
    }
    load()
      .catch((cause) => {
        if (cancelled) return;
        if (nextOffset.current) setFailedMore(true);
        else setError(getApiErrorMessage(cause));
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
      if (frame !== undefined) cancelAnimationFrame(frame);
    };
  }, [query, topic, reloadKey]);

  const handleInputChange = (value: string) => {
    setInputValue(value);
    if (debounceRef.current) clearTimeout(debounceRef.current);
    if (composing.current) return;
    debounceRef.current = setTimeout(() => {
      updateQuery({ q: value.trim() === "" ? null : value.trim() }, false);
    }, 300);
  };

  useEffect(() => {
    return () => {
      if (debounceRef.current) clearTimeout(debounceRef.current);
    };
  }, []);

  function restoreCard(id: number) {
    const target = document.getElementById("expert-card-" + id);
    target?.scrollIntoView?.({ block: "nearest" });
    target?.focus({ preventScroll: true });
    try {
      sessionStorage.removeItem("expert-list-origin");
    } catch {
      /* 恢复位置不影响列表阅读。 */
    }
  }

  async function loadNext() {
    if (loading || loadingMore) return;
    const version = pageVersion.current;
    setLoadingMore(true);
    try {
      const next = await expertApi.list({
        q: query || undefined,
        topic: topic || undefined,
        offset: nextOffset.current,
        limit: 200,
      });
      if (version !== pageVersion.current) return;
      setItems((prev) =>
        Array.from(new Map([...prev, ...next.items].map((item) => [item.id, item])).values()),
      );
      nextOffset.current += next.items.length;
      setFailedMore(false);
      const focusID = restoreFocusID.current;
      if (focusID && next.items.some((row) => row.id === focusID)) {
        restoreFocusID.current = 0;
        requestAnimationFrame(() => {
          if (version !== pageVersion.current) return;
          restoreCard(focusID);
        });
      }
      setTotal(next.total);
      setError(null);
    } catch {
      if (version === pageVersion.current) setFailedMore(true);
    } finally {
      if (version === pageVersion.current) setLoadingMore(false);
    }
  }

  const summary = total === null ? null : total === 0 ? null : `${total} 位专家`;

  return (
    <div className="expert-shell">
      <header className="editorial-page-toolbar expert-toolbar">
        <div className="expert-toolbar-heading">
          <h1 className="expert-toolbar-title">专家库</h1>
          {summary && <span className="expert-toolbar-meta">{summary}</span>}
        </div>
        <div className="expert-toolbar-actions">
          <input
            type="search"
            className="expert-search-input"
            placeholder="按姓名、别名、机构或议题查找"
            aria-label="查找专家"
            value={inputValue}
            onCompositionStart={() => {
              composing.current = true;
              if (debounceRef.current) clearTimeout(debounceRef.current);
            }}
            onCompositionEnd={(event) => {
              composing.current = false;
              handleInputChange(event.currentTarget.value);
            }}
            onChange={(event) => handleInputChange(event.target.value)}
          />
          <button
            type="button"
            className="editorial-btn editorial-btn--primary"
            onClick={() => {
              if (debounceRef.current) clearTimeout(debounceRef.current);
              const name = inputValue.trim();
              router.push(name ? "/experts/new?q=" + encodeURIComponent(name) : "/experts/new");
            }}
          >
            {!loading && !error && query && total === 0 ? `在单集中查找「${query}」` : "建立专家档案"}
          </button>
        </div>
      </header>

      {(topic || items.some((item) => item.topics?.length)) && (
        <nav className="expert-topics" aria-label="按议题筛选">
          <button
            type="button"
            className="editorial-tab"
            aria-pressed={!topic}
            onClick={() => updateQuery({ topic: null }, false)}
          >
            全部议题
          </button>
          {Array.from(
            new Set(
              [topic, ...allTopics, ...items.flatMap((item) => item.topics ?? [])].filter(Boolean),
            ),
          ).map((name) => (
            <button
              key={name}
              type="button"
              className="editorial-tab"
              aria-pressed={topic === name}
              onClick={() => updateQuery({ topic: topic === name ? null : name }, false)}
            >
              {name}
            </button>
          ))}
        </nav>
      )}

      {error && (
        <div className="expert-state" role="alert">
          <p>{error}</p>
          <button
            type="button"
            className="editorial-btn editorial-btn--ghost"
            onClick={() => setReloadKey((value) => value + 1)}
          >
            重试
          </button>
        </div>
      )}

      {!error && loading && items.length === 0 && <ExpertsGridSkeleton />}

      {!error && !loading && items.length === 0 && (
        <div className="expert-empty">
          {query || topic ? (
            <>
              <p className="expert-empty-title">没有匹配「{query || topic}」的专家</p>
              <p className="expert-empty-hint">
                <button
                  type="button"
                  className="editorial-quiet-action"
                  onClick={() => updateQuery({ q: null, topic: null }, false)}
                >
                  清除搜索
                </button>
              </p>
            </>
          ) : (
            <>
              <h2 className="type-section-title">还没有专家档案</h2>
              <p className="expert-empty-hint">
                从最近的单集中选一位发言人。 系统不会自动为库中人物建档。
              </p>
              <RecentEpisodes />
            </>
          )}
        </div>
      )}

      {items.length > 0 && (
        <ul className="expert-list">
          {items.map((expert, index) => (
            <li key={expert.id}>
              <Link
                id={"expert-card-" + expert.id}
                href={`/experts/${expert.id}`}
                prefetch={false}
                className="expert-card"
                onClick={(event) => {
                  if (event.metaKey || event.ctrlKey || event.altKey || event.shiftKey) return;
                  try {
                    sessionStorage.setItem(
                      "expert-list-origin",
                      JSON.stringify({ query, topic, id: expert.id, index }),
                    );
                  } catch {
                    /* 无法保存位置时仍可打开档案。 */
                  }
                }}
              >
                <div className="expert-card-main">
                  <span className="expert-card-name">
                    {expert.display_name}
                    {expert.status === "paused" && <span className="expert-card-badge">已暂停</span>}
                  </span>
                  {expert.affiliation && (
                    <span className="expert-card-affiliation">{expert.affiliation}</span>
                  )}
                  {expert.topics?.length ? (
                    <span className="expert-card-topics">{expert.topics.slice(0, 3).join(" · ")}</span>
                  ) : null}
                  {expert.disambiguation_note && (
                    <span className="expert-card-note">{expert.disambiguation_note}</span>
                  )}
                  {(expert.aliases?.length ?? 0) > 0 && (
                    <span className="expert-card-aliases">
                      {(expert.aliases ?? []).map((alias) => (
                        <span key={alias} className="expert-card-alias">
                          {alias}
                        </span>
                      ))}
                    </span>
                  )}
                </div>
                <span className="expert-card-count">
                  {expert.valid_count ?? expert.episode_count} 集
                  {!!expert.review_count && <small>待核对 {expert.review_count} 集</small>}
                  {expert.completed_count != null && (
                    <small style={{ display: "block" }}>
                      已整理 {expert.completed_count} 集
                      {expert.last_extraction && ` · ${expert.last_extraction}`}
                    </small>
                  )}
                </span>
              </Link>
            </li>
          ))}
        </ul>
      )}
      {!!total && items.length < total && (
        <button
          type="button"
          aria-disabled={loadingMore || loading}
          className="editorial-quiet-action"
          onClick={() => void loadNext()}
        >
          {loadingMore ? "加载中…" : failedMore ? "加载失败，重试本页" : "加载更多专家"}
        </button>
      )}
    </div>
  );
}

export default function ExpertsPage() {
  return (
    <PageLayout rootClassName="editorial-page-shell" className="expert-page">
      <Suspense fallback={<ExpertsGridSkeleton />}>
        <ExpertsContent />
      </Suspense>
    </PageLayout>
  );
}

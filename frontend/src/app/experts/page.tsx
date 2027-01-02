"use client";

// 专家库一级入口（#766 #768）：按姓名、别名、机构或议题查找专家；
// 查询条件保存在网址参数，返回列表时恢复查询与位置。

import {
  IconArrowRight,
  IconArrowUpRight,
  IconPlus,
} from "@tabler/icons-react";
import { NameSeal, EpisodeArt } from "./ExpertMedia";
import "./experts.css";
import Link from "next/link";
import { Suspense, useEffect, useMemo, useRef, useState } from "react";
import PageLayout from "@/components/layout/PageLayout";
import { useRouter } from "next/navigation";
import {
  expertApi,
  type DiscoveryEpisode,
  type ExpertListItem,
} from "@/lib/api/expert";
import { getApiErrorMessage } from "@/lib/api/errorHandler";
import { singleParam, updateQuery, useLocationHref } from "@/lib/navigation";
import { ExpertsGridSkeleton } from "./ExpertsGridSkeleton";

function RecentEpisodes({ collapsible = false }: { collapsible?: boolean }) {
  const [expanded, setExpanded] = useState(false);
  const [episodes, setEpisodes] = useState<DiscoveryEpisode[]>([]);
  const [message, setMessage] = useState("");
  const [retry, setRetry] = useState(0);
  useEffect(() => {
    const controller = new AbortController();
    async function load() {
      setMessage("");
      const config = {
        signal: controller.signal,
        errorPresentation: "inline" as const,
      };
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
          setEpisodes(data.items);
          setMessage(
            data.items.length ? "" : "还没有逐字稿，先去播客挑选一集。",
          );
        }
      } catch (error) {
        if (!controller.signal.aborted) setMessage(getApiErrorMessage(error));
      }
    }
    void load();
    return () => controller.abort();
  }, [retry]);
  return (
    <section className="expert-recent" aria-label="最近出场">
      <div className="wiki-section">
        {!collapsible && <h2>最近出场</h2>}
        <Link className="editorial-quiet-action" href="/experts/new?episodes=1">
          从节目中找人 <IconArrowRight size={17} />
        </Link>
      </div>
      {!episodes.length && !message && <p role="status">正在查找近期人物…</p>}
      {message && (
        <p>
          {message}{" "}
          {message.startsWith("还没有") ? (
            <Link href="/podcasts">我的播客</Link>
          ) : (
            <button
              className="editorial-quiet-action"
              onClick={() => setRetry(retry + 1)}
            >
              重试
            </button>
          )}
        </p>
      )}
      <div className="wiki-gallery">
        {episodes.slice(0, expanded ? undefined : 6).map((item) => (
          <article className="wiki-feature" key={item.id}>
            <Link
              prefetch={false}
              href={`/episodes/${item.id}?tab=transcript&panel=people`}
              aria-label={item.title + " · 查看本集发言人"}
            >
              <EpisodeArt item={item} />
            </Link>
            <div>
              <p className="wiki-meta">
                {item.podcast}
                <time>{item.date}</time>
              </p>
              <h3>
                <Link prefetch={false} href={`/episodes/${item.id}`}>
                  {item.title}
                </Link>
              </h3>
              <div className="wiki-names">
                {item.people?.length ? (
                  item.people.map((person) => (
                    <Link
                      key={person.person_id}
                      prefetch={false}
                      className="wiki-person"
                      title={[person.identity_note, person.holder?.display_name]
                        .filter(Boolean)
                        .join(" · ")}
                      href={
                        person.holder
                          ? "/experts/" + person.holder.id
                          : `/experts/new?episode=${item.id}&person=${person.person_id}`
                      }
                    >
                      <NameSeal
                        id={person.person_id}
                        name={person.person_name}
                      />
                      {person.person_name}
                      {person.holder && <small>已建档</small>}
                      <IconArrowUpRight size={15} />
                    </Link>
                  ))
                ) : (
                  <Link
                    href={`/episodes/${item.id}?tab=transcript&panel=people`}
                    className="editorial-quiet-action"
                  >
                    核对人物与发言
                  </Link>
                )}
              </div>
            </div>
          </article>
        ))}
      </div>
      {episodes.length > 6 && (
        <button
          className="editorial-quiet-action wiki-more"
          aria-expanded={expanded}
          onClick={() => setExpanded(!expanded)}
        >
          {expanded ? "收起" : "更多出场 ↓"}
        </button>
      )}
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
  const [counts, setCounts] = useState<Record<string, number>>({});
  const [showRecent, setShowRecent] = useState(false);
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
        const saved = JSON.parse(
          sessionStorage.getItem("expert-list-origin") ?? "null",
        );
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
        if (!topic)
          setAllTopics(
            Array.from(new Set(rows.flatMap((row) => row.topics ?? []))),
          );
        if (result.topic_counts) {
          setCounts(result.topic_counts);
          setAllTopics(Object.keys(result.topic_counts));
        }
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
        Array.from(
          new Map(
            [...prev, ...next.items].map((item) => [item.id, item]),
          ).values(),
        ),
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

  const summary =
    total === null ? null : total === 0 ? null : `${total} 位专家`;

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
              router.push(
                name
                  ? "/experts/new?q=" + encodeURIComponent(name)
                  : "/experts/new",
              );
            }}
          >
            <IconPlus size={18} />
            {!loading && !error && query && total === 0
              ? `在单集中查找「${query}」`
              : "建立专家档案"}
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
            全部议题 {!topic && !!total && <small>{total}</small>}
          </button>
          {Array.from(
            new Set(
              [
                topic,
                ...allTopics,
                ...items.flatMap((item) => item.topics ?? []),
              ].filter(Boolean),
            ),
          ).map((name) => (
            <button
              key={name}
              type="button"
              className="editorial-tab"
              aria-pressed={topic === name}
              onClick={() =>
                updateQuery({ topic: topic === name ? null : name }, false)
              }
            >
              {name} {counts[name] != null && <small>{counts[name]}</small>}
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
              <p className="expert-empty-title">
                没有匹配「{query || topic}」的专家
              </p>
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
              <RecentEpisodes />
            </>
          )}
        </div>
      )}

      {items.length > 0 && (
        <div className="wiki-index">
          <div className="wiki-columns" aria-hidden="true">
            <span>专家 · 议题</span>
            <span>最近观点</span>
            <span>收录单集</span>
            <span>最近出场</span>
          </div>
          <ul className="expert-list">
            {items.map((expert, index) => (
              <li key={expert.id}>
                <Link
                  id={"expert-card-" + expert.id}
                  href={`/experts/${expert.id}`}
                  prefetch={false}
                  className="expert-card"
                  onClick={(event) => {
                    if (
                      event.metaKey ||
                      event.ctrlKey ||
                      event.altKey ||
                      event.shiftKey
                    )
                      return;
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
                    <NameSeal id={expert.id} name={expert.display_name} />
                    <div>
                      <span className="expert-card-name">
                        {expert.display_name}
                        {expert.status === "paused" && (
                          <span className="expert-card-badge">已暂停</span>
                        )}
                      </span>
                      {expert.affiliation && (
                        <span className="expert-card-affiliation">
                          {expert.affiliation}
                        </span>
                      )}
                      {expert.topics?.length ? (
                        <span className="expert-card-topics">
                          {expert.topics.slice(0, 3).join(" · ")}
                        </span>
                      ) : null}
                      {expert.disambiguation_note && (
                        <span className="expert-card-note">
                          {expert.disambiguation_note}
                        </span>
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
                  </div>
                  <span className="wiki-view">
                    {expert.latest_view || "暂无已核实观点"}
                  </span>
                  <span className="expert-card-count">
                    {expert.valid_count ?? expert.episode_count} 集
                    {!!expert.review_count && (
                      <small>待核对 {expert.review_count} 集</small>
                    )}
                  </span>
                  <time>{expert.latest_date?.slice(0, 10) || "—"}</time>
                </Link>
              </li>
            ))}
          </ul>
        </div>
      )}
      {!!total && items.length < total && (
        <button
          type="button"
          aria-disabled={loadingMore || loading}
          className="editorial-quiet-action"
          onClick={() => void loadNext()}
        >
          {loadingMore
            ? "加载中…"
            : failedMore
              ? "加载失败，重试本页"
              : "加载更多专家"}
        </button>
      )}
      {!!total && !topic && !query && (
        <details
          className="wiki-recent-toggle"
          onToggle={(event) => setShowRecent(event.currentTarget.open)}
        >
          <summary>最近出场</summary>
          {showRecent && <RecentEpisodes collapsible />}
        </details>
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

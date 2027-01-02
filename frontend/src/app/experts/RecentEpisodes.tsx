"use client";

import Link from "next/link";
import { useCallback, useEffect, useRef, useState } from "react";
import { expertApi, type DiscoveryEpisode, type DiscoveryQuery } from "@/lib/api/expert";
import { getApiErrorMessage } from "@/lib/api/errorHandler";

const recentBaseScope: DiscoveryQuery = {
  mode: "episode",
  detail: "summary",
  limit: 4,
  skip_total: true,
  query: "",
  podcast_tags: [],
  episode_tags: [],
  from: "",
  until: "",
  transcript: "yes",
  confirmed: "yes",
  offset: 0,
};

function hasMoreDiscovery(
  offset: number,
  itemsLength: number,
  total: number,
  totalKnown?: boolean,
  hasMore?: boolean,
): boolean {
  if (typeof hasMore === "boolean") return hasMore;
  const known = totalKnown ?? (typeof total === "number" && total >= 0);
  return known ? offset + itemsLength < total : false;
}

export function RecentEpisodes({ targetCount = 4 }: { targetCount?: 4 | 6 }) {
  const [episodes, setEpisodes] = useState<DiscoveryEpisode[]>([]);
  const [loadingInitial, setLoadingInitial] = useState(true);
  const [loadingMore, setLoadingMore] = useState(false);
  const [error, setError] = useState("");
  const [moreError, setMoreError] = useState("");
  const [empty, setEmpty] = useState(false);
  const [hasMore, setHasMore] = useState(false);
  const [confirmedMode, setConfirmedMode] = useState<"yes" | "">("yes");
  const [retry, setRetry] = useState(0);
  const generationRef = useRef(0);
  const moreControllerRef = useRef<AbortController | null>(null);
  const autoExpandedRef = useRef(false);

  useEffect(() => {
    const generation = ++generationRef.current;
    moreControllerRef.current?.abort();
    moreControllerRef.current = null;
    autoExpandedRef.current = false;
    const controller = new AbortController();
    setLoadingInitial(true);
    setLoadingMore(false);
    setError("");
    setMoreError("");
    setEmpty(false);

    async function load() {
      const config = { signal: controller.signal, errorPresentation: "inline" as const };
      try {
        let usedConfirmed: "yes" | "" = "yes";
        let data = await expertApi.discover(recentBaseScope, config);
        if (controller.signal.aborted || generation !== generationRef.current) return;
        if (!data.items.some((item) => item.people?.length)) {
          usedConfirmed = "";
          data = await expertApi.discover({ ...recentBaseScope, confirmed: "" }, config);
          if (controller.signal.aborted || generation !== generationRef.current) return;
        }
        const firstBatch = data.items.slice(0, 4);
        const more =
          data.items.length > 4 ||
          hasMoreDiscovery(0, firstBatch.length, data.total, data.total_known, data.has_more);
        setConfirmedMode(usedConfirmed);
        setEpisodes(firstBatch);
        setHasMore(more);
        setEmpty(firstBatch.length === 0);
        setError("");
      } catch (cause) {
        if (!controller.signal.aborted && generation === generationRef.current) {
          setError(getApiErrorMessage(cause));
          setEmpty(false);
        }
      } finally {
        if (!controller.signal.aborted && generation === generationRef.current) {
          setLoadingInitial(false);
        }
      }
    }
    void load();
    return () => {
      controller.abort();
      moreControllerRef.current?.abort();
      moreControllerRef.current = null;
    };
  }, [retry]);

  const loadMore = useCallback(async () => {
    if (
      loadingInitial ||
      loadingMore ||
      moreControllerRef.current ||
      episodes.length === 0 ||
      episodes.length >= 6
    ) {
      return;
    }
    const generation = generationRef.current;
    const controller = new AbortController();
    moreControllerRef.current = controller;
    const offset = episodes.length;
    const needed = Math.min(2, 6 - offset);
    setLoadingMore(true);
    setMoreError("");
    try {
      const data = await expertApi.discover(
        {
          ...recentBaseScope,
          confirmed: confirmedMode,
          offset,
          limit: needed,
        },
        { signal: controller.signal, errorPresentation: "inline" as const },
      );
      if (controller.signal.aborted || generation !== generationRef.current) return;
      const seenBefore = new Set(episodes.map((row) => row.id));
      const uniqueIncoming = data.items.filter((row) => !seenBefore.has(row.id));
      const appended = uniqueIncoming.slice(0, needed);
      setEpisodes((prev) => {
        const seen = new Set(prev.map((row) => row.id));
        const unique = data.items.filter((row) => !seen.has(row.id));
        const remaining = Math.max(0, 6 - prev.length);
        return unique.length ? [...prev, ...unique.slice(0, remaining)] : prev;
      });
      const more =
        uniqueIncoming.length > appended.length ||
        hasMoreDiscovery(offset, data.items.length, data.total, data.total_known, data.has_more);
      setHasMore(more);
      setMoreError("");
    } catch (cause) {
      if (!controller.signal.aborted && generation === generationRef.current) {
        setMoreError(getApiErrorMessage(cause));
      }
    } finally {
      if (moreControllerRef.current === controller) {
        moreControllerRef.current = null;
      }
      if (!controller.signal.aborted && generation === generationRef.current) {
        setLoadingMore(false);
      }
    }
  }, [confirmedMode, episodes, loadingInitial, loadingMore]);

  useEffect(() => {
    if (
      targetCount > 4 &&
      !autoExpandedRef.current &&
      !loadingInitial &&
      !loadingMore &&
      !error &&
      !moreError &&
      hasMore &&
      episodes.length > 0 &&
      episodes.length < targetCount
    ) {
      autoExpandedRef.current = true;
      void loadMore();
    }
  }, [targetCount, loadingInitial, loadingMore, error, moreError, hasMore, episodes.length, loadMore]);

  return (
    <section className="expert-recent" aria-label="近期出场">
      {loadingInitial && episodes.length === 0 && (
        <p role="status" className="type-secondary">
          正在加载近期出场…
        </p>
      )}
      {error && (
        <p role="alert">
          {error}{" "}
          <button
            type="button"
            className="editorial-quiet-action"
            onClick={() => setRetry((value) => value + 1)}
          >
            重试
          </button>
        </p>
      )}
      {!loadingInitial && !error && empty && (
        <p>
          还没有逐字稿，先去播客挑选一集。 <Link href="/podcasts">我的播客</Link>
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
      {!loadingInitial && !error && episodes.length > 0 && hasMore && episodes.length < 6 && (
        <div className="expert-filters">
          {moreError ? (
            <p role="alert">
              补齐近期出场失败：{moreError}{" "}
              <button
                type="button"
                className="editorial-quiet-action"
                aria-disabled={loadingMore}
                onClick={() => void loadMore()}
              >
                {loadingMore ? "重试中…" : "重试加载更多"}
              </button>
            </p>
          ) : (
            <button
              type="button"
              className="editorial-quiet-action"
              aria-disabled={loadingMore}
              onClick={() => void loadMore()}
            >
              {loadingMore ? "正在补齐近期出场…" : "再看 2 集近期出场"}
            </button>
          )}
        </div>
      )}
      {!loadingInitial && !error && episodes.length >= 6 && hasMore && (
        <div className="expert-filters">
          <Link href="/experts/new" className="editorial-quiet-action">
            查看更多出场
          </Link>
        </div>
      )}
    </section>
  );
}

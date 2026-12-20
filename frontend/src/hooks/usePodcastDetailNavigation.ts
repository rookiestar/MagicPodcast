import { useCallback, useEffect, useRef } from "react";
import { positiveID } from "@/lib/navigationParams";
import type { Episode } from "@/types";

const HIGHLIGHT_CLASSES = ["ring-2", "ring-blue-500", "ring-offset-2"];
const TARGET_SCROLL_SETTLE_DELAY_MS = 700;
const TARGET_VISIBLE_TOP_PADDING_PX = 96;
const TARGET_VISIBLE_BOTTOM_PADDING_PX = 32;

interface PodcastListBackUrlOptions {
  sortBy?: string | null;
  tagIds?: string | string[] | null;
}

interface UseTargetEpisodeNavigationOptions {
  targetEpisodeId: string | null;
  /** 节目资料是否就绪（列表实际挂载后才执行定位；#714 并行读取） */
  podcastReady?: boolean;
  episodes: Episode[];
  episodesLoading: boolean;
  totalEpisodes: number;
  hasMoreEpisodes: boolean;
  isLoadingMore: boolean;
  loadMoreEpisodes: () => Promise<void>;
  scrollDelayMs?: number;
  highlightDurationMs?: number;
}

type TargetEpisodeNavigationAction = "wait" | "load-more" | "focus";

export function normalizePodcastListBackTagIds(
  tagIds?: string | string[] | null,
) {
  const rawIds = Array.isArray(tagIds) ? tagIds : tagIds?.split(",");
  if (!rawIds) {
    return [];
  }

  const seen = new Set<string>();
  return rawIds
    .map((id) => id.trim())
    .filter(Boolean)
    .filter((id) => {
      if (seen.has(id)) {
        return false;
      }

      seen.add(id);
      return true;
    });
}

export function buildPodcastListBackUrl({
  sortBy,
  tagIds,
}: PodcastListBackUrlOptions) {
  const params = new URLSearchParams();

  if (sortBy) {
    params.append("sort_by", sortBy);
  }

  normalizePodcastListBackTagIds(tagIds).forEach((id) => {
    params.append("tag_id", id);
  });

  const queryString = params.toString();
  return `/podcasts${queryString ? `?${queryString}` : ""}`;
}

export function parseTargetEpisodeId(value: string | null) {
  return positiveID(value);
}

function scrollEpisodeIntoView(element: HTMLElement) {
  const rect = element.getBoundingClientRect();
  const targetTop = Math.max(
    0,
    rect.top + window.scrollY - window.innerHeight / 2 + rect.height / 2,
  );

  try {
    if (typeof window.scrollTo === "function") {
      window.scrollTo(0, targetTop);
      document.documentElement.scrollTop = targetTop;
      document.body.scrollTop = targetTop;
      return;
    }
  } catch {
    // Fall through to more primitive scrolling methods.
  }

  try {
    if (typeof element.scrollIntoView === "function") {
      element.scrollIntoView({ behavior: "smooth", block: "center" });
      return;
    }
  } catch {
    // Fall through to direct scroll offsets.
  }

  try {
    document.documentElement.scrollTop = targetTop;
    document.body.scrollTop = targetTop;
    return;
  } catch {
    // Fall through to hash navigation.
  }

  try {
    window.location.hash = element.id;
  } catch {
    // Some test browsers expose read-only scroll primitives; highlighting still helps.
  }
}

function isEpisodeElementVisible(element: HTMLElement) {
  const rect = element.getBoundingClientRect();
  const viewportHeight =
    window.innerHeight || document.documentElement.clientHeight;

  return (
    rect.bottom > TARGET_VISIBLE_TOP_PADDING_PX &&
    rect.top < viewportHeight - TARGET_VISIBLE_BOTTOM_PADDING_PX
  );
}

export function getTargetEpisodeNavigationAction({
  targetEpisodeId,
  episodes,
  episodesLoading,
  totalEpisodes,
  hasMoreEpisodes,
  isLoadingMore,
}: {
  targetEpisodeId: string | null;
  episodes: Episode[];
  episodesLoading: boolean;
  totalEpisodes: number;
  hasMoreEpisodes: boolean;
  isLoadingMore: boolean;
}): TargetEpisodeNavigationAction | null {
  const targetEpisodeIdNum = parseTargetEpisodeId(targetEpisodeId);
  if (!targetEpisodeIdNum || episodesLoading) {
    return "wait";
  }

  const targetExists = episodes.some(
    (episode) => episode.id === targetEpisodeIdNum,
  );
  if (targetExists) {
    return "focus";
  }

  if (episodes.length === 0 && totalEpisodes === 0) {
    return null;
  }

  if (hasMoreEpisodes && !isLoadingMore) {
    return "load-more";
  }

  return "wait";
}

export function useTargetEpisodeNavigation({
  targetEpisodeId,
  episodes,
  episodesLoading,
  totalEpisodes,
  hasMoreEpisodes,
  isLoadingMore,
  loadMoreEpisodes,
  scrollDelayMs = 300,
  highlightDurationMs = 2000,
  /** 节目资料是否就绪（列表实际挂载后才执行定位；#714 并行读取） */
  podcastReady = true,
}: UseTargetEpisodeNavigationOptions) {
  const highlightedEpisodeIdRef = useRef<number | null>(null);
  const timersRef = useRef<ReturnType<typeof setTimeout>[]>([]);

  const clearTimers = useCallback(() => {
    timersRef.current.forEach((timer) => clearTimeout(timer));
    timersRef.current = [];
  }, []);

  useEffect(() => clearTimers, [clearTimers]);

  useEffect(() => {
    const targetEpisodeIdNum = parseTargetEpisodeId(targetEpisodeId);
    const action = getTargetEpisodeNavigationAction({
      targetEpisodeId,
      episodes,
      episodesLoading,
      totalEpisodes,
      hasMoreEpisodes,
      isLoadingMore,
    });

    if (!targetEpisodeIdNum || !action || action === "wait") {
      return;
    }

    if (action === "load-more") {
      void loadMoreEpisodes();
      return;
    }

    if (highlightedEpisodeIdRef.current === targetEpisodeIdNum) {
      return;
    }

    clearTimers();

    const scrollTimer = setTimeout(() => {
      const element = document.getElementById(`episode-${targetEpisodeIdNum}`);
      if (!element) {
        // #714：列表尚未挂载（例如节目资料仍在等待）时不消耗定位机会，
        // 释放标记并在依赖变化（资料就绪、列表挂载）后重新定位。
        highlightedEpisodeIdRef.current = null;
        return;
      }

      highlightedEpisodeIdRef.current = targetEpisodeIdNum;
      scrollEpisodeIntoView(element);
      element.classList.add(...HIGHLIGHT_CLASSES);

      const settleTimer = setTimeout(() => {
        const settledElement = document.getElementById(
          `episode-${targetEpisodeIdNum}`,
        );
        if (settledElement && !isEpisodeElementVisible(settledElement)) {
          scrollEpisodeIntoView(settledElement);
        }
      }, TARGET_SCROLL_SETTLE_DELAY_MS);

      const highlightTimer = setTimeout(() => {
        element.classList.remove(...HIGHLIGHT_CLASSES);
      }, highlightDurationMs);

      timersRef.current.push(settleTimer);
      timersRef.current.push(highlightTimer);
    }, scrollDelayMs);

    timersRef.current.push(scrollTimer);
  }, [
    clearTimers,
    episodes,
    episodesLoading,
    hasMoreEpisodes,
    highlightDurationMs,
    isLoadingMore,
    loadMoreEpisodes,
    podcastReady,
    scrollDelayMs,
    targetEpisodeId,
    totalEpisodes,
  ]);
}

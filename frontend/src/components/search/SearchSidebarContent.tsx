"use client";

import { useLayoutEffect, useRef, type RefObject } from "react";
import {
  IconAlertCircle,
  IconArrowUpLeft,
  IconChevronDown,
  IconClock,
  IconSearch,
  IconSearchOff,
} from "@tabler/icons-react";
import EditorialTitle, { pageTitleFontWaitMs } from "@/components/layout/EditorialTitle";
import { SearchEpisodeResultCard } from "@/components/search/SearchEpisodeResultCard";
import { SearchPodcastResultCard } from "@/components/search/SearchPodcastResultCard";
import {
  getSearchExpandButtonLabel,
  getVisibleSearchResults,
  shouldShowEpisodeSearchResults,
  shouldShowPodcastSearchResults,
  shouldShowSearchExpandButton,
  shouldShowSearchSectionHeading,
} from "@/lib/searchResultDisplay";
import type {
  SearchResultsData,
  SearchSidebarPanelState,
  SearchType,
} from "@/lib/searchSidebarState";

const MIXED_PODCAST_LIMIT = 3;
const RESULTS_PER_GROUP = 10;

type ResultGroup = "episodes" | "podcasts";

const resultListIds = {
  episodes: "search-episode-results",
  podcasts: "search-podcast-results",
};

interface SearchSidebarContentProps {
  more?: (group: ResultGroup) => boolean | undefined;
  paging?: { group: ResultGroup; error?: "refresh" | "retry" } | null;
  onLoadMore?: (group: ResultGroup) => void;
  contentRef: RefObject<HTMLDivElement>;
  panelState: SearchSidebarPanelState;
  query: string;
  searchType: SearchType;
  results: Omit<SearchResultsData, "pagination">;
  searchError: string | null;
  searchHistory: string[];
  expandedPodcasts: boolean;
  expandedEpisodes: boolean;
  onHistoryClick: (historyQuery: string) => void;
  onClearHistory: () => void;
  onRetry: () => void;
  onOpenEpisode: () => void;
  onTogglePodcasts: () => void;
  onToggleEpisodes: () => void;
}

export function SearchSidebarContent({
  contentRef,
  panelState,
  query,
  searchType,
  results,
  searchError,
  searchHistory,
  expandedPodcasts,
  expandedEpisodes,
  onHistoryClick,
  onClearHistory,
  onRetry,
  onOpenEpisode,
  onTogglePodcasts,
  onToggleEpisodes,
  more, paging, onLoadMore,
}: SearchSidebarContentProps) {
  const pendingFocus = useRef<{ button: HTMLButtonElement; group: ResultGroup; offset: number } | null>(null);
  const loadingMore = Boolean(paging && !paging.error);

  useLayoutEffect(() => {
    const pending = pendingFocus.current;
    if (!pending || loadingMore) return;
    pendingFocus.current = null;
    if (paging?.error || panelState !== "results") return;

    // The last page removes its button. Leave readers who moved elsewhere alone.
    const { button, group, offset } = pending;
    if (document.activeElement !== button && (button.isConnected || document.activeElement !== document.body)) return;
    const list = contentRef.current?.querySelector(`#${resultListIds[group]}`);
    list?.children[offset]?.querySelector<HTMLAnchorElement>("a[href]")?.focus();
  }, [contentRef, loadingMore, paging, panelState, results]);

  const nextButton = (group: ResultGroup, expanded: boolean, limit: number) => {
    const count = results[group].length;
    if (!expanded && count > limit) return null;
    const hasNext = more?.(group);
    if (hasNext === undefined || count === 0) return null;
    const unit = group === "episodes" ? "单集" : "节目";
    if (!hasNext) {
      return (
        <div className="search-next-page">
          <span className="type-label">已显示全部 {count} 个{unit}</span>
        </div>
      );
    }
    const failed = paging?.group === group ? paging.error : undefined;
    const refresh = failed === "refresh";
    const busy = paging?.group === group && !failed;
    return (
      <div className="search-next-page">
        {failed && <p role="alert">{refresh ? "结果已更新，请重新搜索。" : "后续结果加载失败。"}</p>}
        <button
          type="button"
          className="search-expand-results editorial-quiet-action type-label"
          aria-disabled={loadingMore || undefined}
          onBlur={(event) => {
            if (pendingFocus.current?.button === event.currentTarget) pendingFocus.current = null;
          }}
          onClick={(event) => {
            if (loadingMore) return;
            if (refresh) return onRetry();
            const button = event.currentTarget;
            if (button === document.activeElement) {
              pendingFocus.current = { button, group, offset: results[group].length };
            }
            onLoadMore?.(group);
          }}
        >
          {busy ? "正在读取…" : failed ? (refresh ? "重新搜索" : "重试加载") : "加载更多" + unit}
        </button>
        <span className="type-label">已加载 {count} 个{unit}</span>
      </div>
    );
  };
  const showPodcasts = shouldShowPodcastSearchResults(searchType, results.podcasts.length);
  const showEpisodes = shouldShowEpisodeSearchResults(searchType, results.episodes.length);
  const showBoth = showEpisodes && shouldShowSearchSectionHeading(searchType, results.podcasts.length);
  const podcastLimit = showBoth ? MIXED_PODCAST_LIMIT : RESULTS_PER_GROUP;
  const visiblePodcasts = showPodcasts ? getVisibleSearchResults(results.podcasts, expandedPodcasts, podcastLimit) : [];
  const visibleEpisodes = showEpisodes ? getVisibleSearchResults(results.episodes, expandedEpisodes, RESULTS_PER_GROUP) : [];
  const resultCount = (showPodcasts ? results.podcasts.length : 0) + (showEpisodes ? results.episodes.length : 0);
  const visibleCount = visiblePodcasts.length + visibleEpisodes.length;
  const resultTitleTag = showBoth ? "h3" : "h2";
  const notice = panelState === "error"
    ? { icon: IconAlertCircle, message: "搜索失败", detail: searchError }
    : panelState === "empty"
      ? { icon: IconSearchOff, message: "未找到相关结果", detail: "试试更短的关键词，或切换搜索范围。" }
      : panelState === "prompt"
        ? { icon: IconSearch, message: query.trim() ? "请输入至少 2 个字符" : "输入关键词开始搜索", detail: null }
        : null;

  return (
    <div className="search-workbench-content" ref={contentRef}>
      <p className="sr-only" role="status">
        {panelState === "results" && `已获取 ${resultCount} 项结果，当前显示 ${visibleCount} 项`}
      </p>
      {panelState === "history" && (
        <section className="search-history" aria-labelledby="search-history-heading">
          <div className="search-history-heading">
            <EditorialTitle as="h2" id="search-history-heading" className="search-section-title" fontWaitMs={pageTitleFontWaitMs}>
              最近搜索
            </EditorialTitle>
            <button type="button" onClick={onClearHistory} className="search-clear-history editorial-quiet-action type-label">
              清空记录
            </button>
          </div>
          <ul className="search-history-list" role="list">
            {searchHistory.map((historyQuery, index) => (
              <li key={`${historyQuery}-${index}`}>
                <button type="button" className="type-body" onClick={() => onHistoryClick(historyQuery)}>
                  <IconClock className="search-history-icon" size={17} stroke={1.6} aria-hidden="true" />
                  <span>{historyQuery}</span>
                  <IconArrowUpLeft className="search-history-icon" size={17} stroke={1.6} aria-hidden="true" />
                </button>
              </li>
            ))}
          </ul>
        </section>
      )}

      {notice && (
        <div className="search-workbench-state" data-state={panelState}>
          <span className="search-state-icon">
            <notice.icon size={18} stroke={1.65} aria-hidden="true" />
          </span>
          <div className="search-state-copy" role={panelState === "error" ? "alert" : "status"}>
            <p className="search-state-message type-body">{notice.message}</p>
            {notice.detail && <p className="type-secondary">{notice.detail}</p>}
          </div>
          {panelState === "error" && (
            <button type="button" onClick={onRetry} className="editorial-btn editorial-btn--primary">
              重试
            </button>
          )}
        </div>
      )}

      {panelState === "loading" && (
        <div className="search-workbench-loading type-body" role="status">
          <span className="editorial-spinner" aria-hidden="true" />
          正在搜索
        </div>
      )}

      {panelState === "results" && (
        <div className={`search-results${showBoth ? " search-results--mixed" : ""}`}>
          {showPodcasts && (
            <section className="search-results-group search-results-group--podcasts" aria-label="节目结果">
              {showBoth && (
                <EditorialTitle as="h2" className="search-results-heading search-section-title" fontWaitMs={pageTitleFontWaitMs}>
                  节目
                </EditorialTitle>
              )}
              <ul className="search-result-list" id={resultListIds.podcasts} role="list">
                {visiblePodcasts.map((podcast, index) => (
                  <li key={podcast.id}>
                    <SearchPodcastResultCard podcast={podcast} index={index} query={query} titleTag={resultTitleTag} />
                  </li>
                ))}
              </ul>
              {shouldShowSearchExpandButton(results.podcasts.length, podcastLimit) && (
                <button
                  type="button"
                  onClick={onTogglePodcasts}
                  className="search-expand-results editorial-quiet-action type-label"
                  aria-expanded={expandedPodcasts}
                  aria-controls={resultListIds.podcasts}
                >
                  {more?.("podcasts") && !expandedPodcasts ? "展开已加载的节目" : getSearchExpandButtonLabel(expandedPodcasts, results.podcasts.length, "节目")}
                  <IconChevronDown size={16} stroke={1.7} aria-hidden="true" />
                </button>
              )}
            {nextButton("podcasts", expandedPodcasts, podcastLimit)}
            </section>
          )}

          {showEpisodes && (
            <section className="search-results-group search-results-group--episodes" aria-label="单集结果">
              {showBoth && (
                <EditorialTitle as="h2" className="search-results-heading search-section-title" fontWaitMs={pageTitleFontWaitMs}>
                  单集
                </EditorialTitle>
              )}
              <ul className="search-result-list" id={resultListIds.episodes} role="list">
                {visibleEpisodes.map((episode) => (
                  <li key={episode.id}>
                    <SearchEpisodeResultCard episode={episode} query={query} onOpen={onOpenEpisode} titleTag={resultTitleTag} />
                  </li>
                ))}
              </ul>
              {shouldShowSearchExpandButton(results.episodes.length, RESULTS_PER_GROUP) && (
                <button
                  type="button"
                  onClick={onToggleEpisodes}
                  className="search-expand-results editorial-quiet-action type-label"
                  aria-expanded={expandedEpisodes}
                  aria-controls={resultListIds.episodes}
                >
                  {more?.("episodes") && !expandedEpisodes ? "展开已加载的单集" : getSearchExpandButtonLabel(expandedEpisodes, results.episodes.length, "单集")}
                  <IconChevronDown size={16} stroke={1.7} aria-hidden="true" />
                </button>
              )}
            {nextButton("episodes", expandedEpisodes, RESULTS_PER_GROUP)}
            </section>
          )}
        </div>
      )}
    </div>
  );
}

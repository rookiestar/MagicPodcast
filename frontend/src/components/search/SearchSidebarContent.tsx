"use client";

import type { RefObject } from "react";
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

interface SearchSidebarContentProps {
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
}: SearchSidebarContentProps) {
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
    ? { icon: IconAlertCircle, title: "搜索失败", detail: searchError }
    : panelState === "empty"
      ? { icon: IconSearchOff, title: "未找到相关结果", detail: "试试更短的关键词，或切换搜索范围。" }
      : panelState === "prompt"
        ? { icon: IconSearch, title: query.trim() ? "请输入至少 2 个字符" : "输入关键词开始搜索", detail: null }
        : null;

  return (
    <div className="search-workbench-content" ref={contentRef}>
      <p className="sr-only" role="status">
        {panelState === "results" && `已获取 ${resultCount} 项结果，当前显示 ${visibleCount} 项`}
      </p>
      {panelState === "history" && (
        <section className="search-history" aria-labelledby="search-history-heading">
          <div className="search-history-heading">
            <EditorialTitle as="h2" id="search-history-heading" className="type-section-title" fontWaitMs={pageTitleFontWaitMs}>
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
            <notice.icon size={23} stroke={1.5} aria-hidden="true" />
          </span>
          <div className="search-state-copy" role={panelState === "error" ? "alert" : "status"}>
            <EditorialTitle as="h2" className="type-section-title" fontWaitMs={pageTitleFontWaitMs}>
              {notice.title}
            </EditorialTitle>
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
                <EditorialTitle as="h2" className="search-results-heading type-section-title" fontWaitMs={pageTitleFontWaitMs}>
                  节目
                </EditorialTitle>
              )}
              <ul className="search-result-list" id="search-podcast-results" role="list">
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
                  aria-controls="search-podcast-results"
                >
                  {getSearchExpandButtonLabel(expandedPodcasts, results.podcasts.length, "节目")}
                  <IconChevronDown size={16} stroke={1.7} aria-hidden="true" />
                </button>
              )}
            </section>
          )}

          {showEpisodes && (
            <section className="search-results-group search-results-group--episodes" aria-label="单集结果">
              {showBoth && (
                <EditorialTitle as="h2" className="search-results-heading type-section-title" fontWaitMs={pageTitleFontWaitMs}>
                  单集
                </EditorialTitle>
              )}
              <ul className="search-result-list" id="search-episode-results" role="list">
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
                  aria-controls="search-episode-results"
                >
                  {getSearchExpandButtonLabel(expandedEpisodes, results.episodes.length, "单集")}
                  <IconChevronDown size={16} stroke={1.7} aria-hidden="true" />
                </button>
              )}
            </section>
          )}
        </div>
      )}
    </div>
  );
}

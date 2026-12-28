"use client";

import { useState, useEffect, useRef, useMemo } from "react";
import { readSearchExpansion, SEARCH_EXPANSION_KEY, singleParam, updateQuery, useLocationHref } from "@/lib/navigation";
import type { SearchType } from "@/lib/searchSidebarState";
import { SearchSidebarContent } from "@/components/search/SearchSidebarContent";
import { SearchSidebarHeader } from "@/components/search/SearchSidebarHeader";
import { useSearchSidebar } from "@/hooks/useSearchSidebar";
import { getSearchSidebarPanelState } from "@/lib/searchSidebarState";
import { readSearchReturn, saveSearchReturn } from "@/lib/searchReturnState";

const COLLAPSED_RESULTS = { podcasts: false, episodes: false };

interface SearchExpansion {
  query: string;
  type: SearchType;
  groups: typeof COLLAPSED_RESULTS;
}

function readExpansion(query: string, type: SearchType) {
  const saved = readSearchExpansion() as SearchExpansion | undefined;
  return saved?.query === query && saved.type === type ? saved.groups : COLLAPSED_RESULTS;
}

interface SearchSidebarProps {
  isOpen: boolean;
  onClose?: () => void;
  standalone?: boolean;
}

export default function SearchSidebar({ isOpen, onClose, standalone = false }: SearchSidebarProps) {
  const href = useLocationHref();
  const params = useMemo(() => new URL(href || "/search", "http://navigation.local").searchParams, [href]);
  const committedQuery = (singleParam(params, "q") ?? "").trim();
  const rawType = singleParam(params, "type");
  const searchType: SearchType = rawType === "podcasts" || rawType === "episodes" ? rawType : "all";
  const returnedResults = useMemo(() => isOpen && href ? readSearchReturn(href) : undefined, [isOpen, href]);
  // Search opened as an overlay should keep one history entry while the user
  // refines the query/type, so closing it returns directly to its source page.
  // The standalone search page keeps normal back-navigation between queries.
  const updateSearchQuery = (values: Record<string, string | null>) =>
    updateQuery(values, !standalone);
  useEffect(() => {
    if (!isOpen || !href) return;
    const patch: Record<string, string | null> = {};
    if (params.has("q") && (params.getAll("q").length !== 1 || params.get("q") !== committedQuery || !committedQuery)) patch.q = committedQuery || null;
    if (params.has("type") && !["all", "podcasts", "episodes"].includes(rawType ?? "")) patch.type = null;
    if (Object.keys(patch).length) updateQuery(patch, true);
  }, [isOpen, href, params, committedQuery, rawType]);
  const searchInputRef = useRef<HTMLInputElement>(null);
  const sidebarRef = useRef<HTMLDivElement>(null);
  const contentRef = useRef<HTMLDivElement>(null);
  const [expandedGroups, setExpandedGroups] = useState(
    () => returnedResults ? readExpansion(committedQuery, searchType) : COLLAPSED_RESULTS,
  );
  const {
    query,
    setQuery,
    allResults,
    results,
    loading,
    searchError,
    searchHistory,
    hasResults,
    isQueryTooShort,
    showHistory,
    selectHistory,
    clearHistory,
    retrySearch,
    more, paging, loadMore,
  } = useSearchSidebar({
    isOpen,
    type: searchType,
    initialReturn: returnedResults && { query: committedQuery, results: returnedResults },
  });
  useEffect(() => {
    if (!isOpen) return;
    if (returnedResults) setQuery(committedQuery, returnedResults);
    else setQuery(committedQuery);
  }, [committedQuery, isOpen, returnedResults, setQuery]);
  const setSearchType = (value: SearchType) => {
    const type = value === "all" ? null : value;
    // 返回单集列表后切换范围会离开旧结果快照，避免用旧地址覆盖刚输入的新词。
    if (returnedResults && query.trim() !== committedQuery) {
      updateSearchQuery({ type, q: query.trim() || null });
    } else {
      updateSearchQuery({ type });
    }
  };
  const submitQuery = () =>
    query.trim() === committedQuery || updateSearchQuery({ q: query.trim() || null });

  useEffect(() => {
    if (!isOpen || standalone) return;
    const previous = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    const previousOverflow = document.body.style.overflow;
    document.body.style.overflow = "hidden";
    searchInputRef.current?.focus();
    return () => {
      document.body.style.overflow = previousOverflow;
      if (previous?.isConnected) previous.focus({ preventScroll: true });
    };
  }, [isOpen, standalone]);

  useEffect(() => {
    setExpandedGroups(isOpen ? readExpansion(query.trim(), searchType) : COLLAPSED_RESULTS);
    if (contentRef.current) contentRef.current.scrollTop = 0;
  }, [isOpen, query, searchType]);

  useEffect(() => {
    if (!isOpen || standalone) return;

    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.defaultPrevented || event.isComposing) return;
      if (event.key === "Escape") {
        event.preventDefault();
        onClose?.();
        return;
      }
      if (event.key !== "Tab" || !sidebarRef.current) return;
      const controls = Array.from(sidebarRef.current.querySelectorAll<HTMLElement>(
        'button:not([disabled]), input:not([disabled]), a[href], [tabindex="0"]',
      )).filter((element) => !element.closest('[hidden], [inert]'));
      const first = controls[0];
      const last = controls.at(-1);
      const focusIsInside = sidebarRef.current.contains(document.activeElement);
      if (event.shiftKey && (!focusIsInside || document.activeElement === first)) {
        event.preventDefault();
        last?.focus();
      } else if (!event.shiftKey && (!focusIsInside || document.activeElement === last)) {
        event.preventDefault();
        first?.focus();
      }
    };

    window.addEventListener("keydown", handleKeyDown);
    return () => window.removeEventListener("keydown", handleKeyDown);
  }, [isOpen, onClose, standalone]);

  const focusQuery = () => searchInputRef.current?.focus({ preventScroll: true });
  const handleClearQuery = () => {
    setQuery("");
    updateSearchQuery({ q: null });
    focusQuery();
  };

  const handleHistoryClick = (historyQuery: string) => {
    selectHistory(historyQuery);
    updateSearchQuery({ q: historyQuery.trim() || null });
    focusQuery();
  };

  const handleClearHistory = () => {
    clearHistory();
    focusQuery();
  };

  const handleOpenEpisode = () => {
    if (!submitQuery()) return;
    const savedGroups = readExpansion(query.trim(), searchType);
    if (savedGroups.podcasts !== expandedGroups.podcasts || savedGroups.episodes !== expandedGroups.episodes) {
      const expansion: SearchExpansion = { query: query.trim(), type: searchType, groups: expandedGroups };
      window.history.replaceState({ ...window.history.state, [SEARCH_EXPANSION_KEY]: expansion }, "");
    }
    saveSearchReturn(allResults);
  };

  if (!isOpen) return null;

  const panelState = getSearchSidebarPanelState({
    loading,
    isQueryTooShort,
    showHistory,
    searchError,
    hasResults,
  });
  const showCounts = panelState === "results" || panelState === "empty";
  const pageParams = new URLSearchParams();
  if (query.trim()) pageParams.set("q", query.trim());
  if (searchType !== "all") pageParams.set("type", searchType);
  const fullPageHref = "/search" + (pageParams.size ? `?${pageParams}` : "");
  const Root = standalone ? "main" : "div";

  return (
    <>
      {!standalone && (
        <div className="search-workbench-backdrop" onClick={onClose} aria-hidden="true" />
      )}
      <Root
        ref={sidebarRef}
        role={standalone ? undefined : "dialog"}
        aria-modal={standalone ? undefined : true}
        aria-labelledby="search-workbench-title"
        className={`search-workbench search-workbench--${standalone ? "page" : "drawer"}`}
      >
        <SearchSidebarHeader
          inputRef={searchInputRef}
          query={query}
          searchType={searchType}
          podcastCount={showCounts ? allResults.podcasts.length : 0}
          episodeCount={showCounts ? allResults.episodes.length : 0}
          fullPageHref={standalone ? undefined : fullPageHref}
          onQueryChange={setQuery}
          onClearQuery={handleClearQuery}
          onSearchTypeChange={setSearchType}
          onClose={standalone ? undefined : onClose}
          onSubmit={() => {
            submitQuery();
            if (panelState === "error") retrySearch();
          }}
        />

        <SearchSidebarContent
          contentRef={contentRef}
          panelState={panelState}
          query={query}
          searchType={searchType}
          results={results}
          more={more}
          paging={paging}
          onLoadMore={loadMore}
          searchError={searchError}
          searchHistory={searchHistory}
          expandedPodcasts={expandedGroups.podcasts}
          expandedEpisodes={expandedGroups.episodes}
          onHistoryClick={handleHistoryClick}
          onClearHistory={handleClearHistory}
          onRetry={() => {
            retrySearch();
            focusQuery();
          }}
          onOpenEpisode={handleOpenEpisode}
          onTogglePodcasts={() => setExpandedGroups((groups) => ({ ...groups, podcasts: !groups.podcasts }))}
          onToggleEpisodes={() => setExpandedGroups((groups) => ({ ...groups, episodes: !groups.episodes }))}
        />
      </Root>
    </>
  );
}

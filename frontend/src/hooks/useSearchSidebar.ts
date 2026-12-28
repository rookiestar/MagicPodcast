import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { searchApi } from "@/lib/api";
import {
  addToSearchHistory,
  clearSearchHistory,
  getSearchHistory,
} from "@/lib/searchHistoryState";
import {
  createEmptySearchData,
  filterSearchResults,
  isCanceledSearchError,
  normalizeSearchData,
  type SearchResultsData,
  type SearchType,
} from "@/lib/searchSidebarState";

const DEFAULT_DEBOUNCE_MS = 200;
const DEFAULT_MIN_QUERY_LENGTH = 2;
const DEFAULT_SEARCH_PAGE_SIZE = 20;

export type { SearchResultsData, SearchType } from "@/lib/searchSidebarState";
interface UseSearchSidebarOptions {
  isOpen: boolean;
  debounceMs?: number;
  minQueryLength?: number;
  pageSize?: number;
  type?: SearchType;
  initialReturn?: { query: string; results: SearchResultsData };
}

export function useSearchSidebar({
  isOpen,
  type,
  debounceMs = DEFAULT_DEBOUNCE_MS,
  minQueryLength = DEFAULT_MIN_QUERY_LENGTH,
  pageSize = DEFAULT_SEARCH_PAGE_SIZE,
  initialReturn,
}: UseSearchSidebarOptions) {
  const [query, setQueryState] = useState(initialReturn?.query ?? "");
  const [localType, setSearchType] = useState<SearchType>("all");
  const searchType = type ?? localType;
  const [allResults, setAllResults] = useState<SearchResultsData>(
    () => initialReturn?.results ?? createEmptySearchData(),
  );
  const [loading, setLoading] = useState(false);
  const [searchError, setSearchError] = useState<string | null>(null);
  const [retryAttempt, setRetryAttempt] = useState(0);
  const activeRequestIdRef = useRef(0);
  const activeAbortControllerRef = useRef<AbortController | null>(null);
  const [paging, setPaging] = useState<{ group: "episodes" | "podcasts"; error?: "refresh" | "retry" } | null>(null);
  const moreController = useRef<AbortController | null>(null);
  const resetPaging = useCallback(() => {
    moreController.current?.abort();
    moreController.current = null;
    setPaging(null);
  }, []);
  const restoredResultsRef = useRef(initialReturn?.results);
  const queryRef = useRef(query);
  queryRef.current = query;
  const setQuery = useCallback((value: string, restoredResults?: SearchResultsData) => {
    if (queryRef.current === value && (!restoredResults || restoredResultsRef.current === restoredResults)) return;
    // Invalidate before React commits the new input. An old promise can settle
    // before the effect that starts the next debounced request.
    activeRequestIdRef.current += 1;
    activeAbortControllerRef.current?.abort();
    activeAbortControllerRef.current = null;
    resetPaging();
    queryRef.current = value;
    restoredResultsRef.current = restoredResults;
    setQueryState(value);
    setLoading(!restoredResults && value.trim().length >= minQueryLength);
    setAllResults(restoredResults ?? createEmptySearchData());
    setSearchError(null);
  }, [minQueryLength, resetPaging]);
  const [searchHistory, setSearchHistory] = useState<string[]>([]);

  const results = useMemo(
    () => filterSearchResults(allResults, searchType),
    [allResults, searchType],
  );

  const hasResults =
    results.podcasts.length > 0 || results.episodes.length > 0;
  const isQueryTooShort = query.trim().length < minQueryLength;
  const showHistory =
    !query.trim() &&
    searchHistory.length > 0 &&
    !loading &&
    !hasResults &&
    !searchError;

  useEffect(() => {
    if (!isOpen) {
      activeRequestIdRef.current += 1;
      activeAbortControllerRef.current?.abort();
      activeAbortControllerRef.current = null;
      resetPaging();
      setQuery("");
      setSearchType("all");
      setAllResults(createEmptySearchData());
      setSearchError(null);
      setLoading(false);
      return;
    }

    setSearchHistory(getSearchHistory());
  }, [isOpen, setQuery, resetPaging]);

  const performSearch = useCallback(
    async (
      searchQuery: string,
      requestId: number,
      signal: AbortSignal,
    ) => {
      setLoading(true);
      setSearchError(null);

      try {
        const response = await searchApi.search({
          q: searchQuery,
          type: "all",
          page: 1,
          page_size: pageSize,
          episode_page: 1,
          episode_page_size: pageSize,
          include_totals: false,
        }, { signal });

        if (signal.aborted || requestId !== activeRequestIdRef.current) return;

        setAllResults(normalizeSearchData(response.data));
        setSearchHistory(addToSearchHistory(searchQuery));
      } catch (error) {
        if (isCanceledSearchError(error)) {
          return;
        }

        if (signal.aborted || requestId !== activeRequestIdRef.current) return;

        console.error("Search failed:", error);
        setAllResults(createEmptySearchData());
        setSearchError("请稍后重试。");
      } finally {
        if (!signal.aborted && requestId === activeRequestIdRef.current) {
          setLoading(false);
        }
      }
    },
    [pageSize],
  );

  useEffect(() => {
    if (!isOpen || restoredResultsRef.current) return;

    const requestId = activeRequestIdRef.current + 1;
    activeRequestIdRef.current = requestId;
    activeAbortControllerRef.current?.abort();
    activeAbortControllerRef.current = null;

    const timer = setTimeout(() => {
      if (requestId !== activeRequestIdRef.current) return;
      const searchQuery = query.trim();

      if (searchQuery.length >= minQueryLength) {
        const controller = new AbortController();
        activeAbortControllerRef.current = controller;
        void performSearch(searchQuery, requestId, controller.signal);
      } else {
        setAllResults(createEmptySearchData());
        setSearchError(null);
        setLoading(false);
      }
    }, debounceMs);

    return () => clearTimeout(timer);
  }, [debounceMs, isOpen, minQueryLength, performSearch, query, retryAttempt]);

  useEffect(() => {
    return () => {
      activeAbortControllerRef.current?.abort();
      moreController.current?.abort();
      activeAbortControllerRef.current = null;
    };
  }, []);

  const more = (group: "episodes" | "podcasts") => {
    const page = allResults.pagination?.[group];
    return page ? page.page < page.total_pages : undefined;
  };

  const loadMore = async (group: "episodes" | "podcasts") => {
    const previous = allResults.pagination?.[group];
    if (moreController.current || !previous || !more(group) || loading) return;
    const controller = new AbortController();
    moreController.current = controller;
    const page = previous.page + 1;
    setPaging({ group });
    try {
      const { data } = await searchApi.search({
        q: query.trim(),
        type: group,
        page: group === "podcasts" ? page : 1,
        page_size: pageSize,
        episode_page: group === "episodes" ? page : 1,
        episode_page_size: pageSize,
        include_totals: false,
      }, { signal: controller.signal });
      if (controller.signal.aborted || moreController.current !== controller) return;
      const incoming = normalizeSearchData(data);
      const next = incoming.pagination?.[group];
      if (!next || next.page !== page) throw new Error("返回的页码已改变");
      const seen = new Set(allResults[group].map((item) => item.id));
      if (incoming[group].some((item) => seen.has(item.id))) {
        setPaging({ group, error: "refresh" });
        return;
      }
      setAllResults((current) => ({
        ...current,
        [group]: [...current[group], ...incoming[group]],
        pagination: current.pagination && { ...current.pagination, [group]: next },
      }));
      setPaging(null);
    } catch {
      if (!controller.signal.aborted) setPaging({ group, error: "retry" });
    } finally {
      if (moreController.current === controller) moreController.current = null;
    }
  };

  const selectHistory = useCallback((historyQuery: string) => {
    setQuery(historyQuery);
  }, [setQuery]);

  const clearHistory = useCallback(() => {
    clearSearchHistory();
    setSearchHistory([]);
  }, []);

  const retrySearch = () => {
    if (isQueryTooShort || loading) return;
    restoredResultsRef.current = undefined;
    resetPaging();
    setLoading(true);
    setRetryAttempt((attempt) => attempt + 1);
  };

  return {
    query,
    setQuery,
    searchType,
    setSearchType,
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
    loadMore,
    paging,
    more,
  };
}

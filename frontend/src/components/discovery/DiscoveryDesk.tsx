"use client";

import { flushSync } from "react-dom";
import useSWR, { useSWRConfig } from "swr";
import { fetchDiscoveryCandidatesWithRetry } from "@/lib/discoveryCandidates";
import DiscoveryEpisodeCover from "./DiscoveryEpisodeCover";
import EditorialTitle from "@/components/layout/EditorialTitle";
import {
  Fragment,
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useReducer,
  useRef,
  useState,
} from "react";
import type { ReactNode, TouchEvent } from "react";
import {
  IconBookmarkFilled,
  IconBookmarkPlus,
  IconChevronLeft,
  IconChevronRight,
  IconEye,
  IconEyeOff,
  IconExternalLink,
  IconPencil,
  IconX,
} from "@tabler/icons-react";
import dynamic from "next/dynamic";
import Link from "next/link";
import EpisodeLink from "@/components/episodes/EpisodeLink";
import { closeTo, positiveID, singleParam, updateQuery, useLocationHref } from "@/lib/navigation";
import { OriginalEpisodeActions } from "@/components/common/OriginalEpisodeActions";
import DiscoveryMetadataEditor from "@/components/discovery/DiscoveryMetadataEditor";
import { formatEpisodeNumber } from "@/lib/episodeDisplay";
import {
  ORIGINAL_EPISODE_MISSING_TEXT,
  originalEpisodeAccessText,
  planOriginalEpisodeAccess,
} from "@/lib/originalEpisodeOpen";
import type {
  DiscoveryConsumptionResponse,
  DiscoveryCandidate,
  TriageDecisionResponse,
  TriageDecisionState,
} from "@/types/discovery";

const RichText = dynamic(() => import("@/components/RichText"), {
  ssr: false,
  loading: () => (
    <p className="discovery-show-notes-loading">正在加载 Show Notes…</p>
  ),
});

type PreviewPage = { url: string; candidate: DiscoveryCandidate };

type RecentCounts = Record<RecentFilter, number> & { position?: number };

async function readCounts(path: string): Promise<RecentCounts> {
  // Let the page summary start first on the single database connection.
  await Promise.resolve();
  const response = await fetch(path, { cache: "no-store", signal: AbortSignal.timeout(8000) });
  if (!response.ok) throw new Error("计数失败");
  const { counts, position } = await response.json();
  if (![counts?.all, counts?.unread, counts?.uncollected].every(Number.isSafeInteger)) {
    throw new Error("计数失败");
  }
  if (position !== undefined && (!Number.isSafeInteger(position) || position < 0)) {
    throw new Error("单集位置无效");
  }
  return position === undefined ? counts : { ...counts, position };
}

interface DiscoveryDeskProps {
  changes?: Record<number, DiscoveryConsumptionResponse>;
  recentUntil?: number;
  recentThroughID?: string;
  candidates: DiscoveryCandidate[];
  candidatesLoading?: boolean;
  candidatesIncomplete?: boolean;
  onRequestFullCandidates?: () => void;
  initialHref?: string;
  reportContent?: ReactNode;
  focusContent?: ReactNode;
  noticeContent?: ReactNode;
  previewFailed?: boolean;
  onDecision?: (
    episodeID: number,
    state: TriageDecisionState,
  ) => Promise<TriageDecisionResponse>;
  onRead?: (episodeID: number) => Promise<DiscoveryConsumptionResponse>;
  onLoadCandidateDetails?: (
    episodeID: number,
  ) => Promise<DiscoveryCandidate>;
}

type RecentFilter = "all" | "unread" | "uncollected";

interface RecentPaginationState {
  locationPage: number;
  page: number;
  pageSize: number;
}

type RecentPaginationAction =
  | { type: "restore"; page: number }
  | { type: "set-page"; page: number }
  | { type: "reset-page" }
  | { type: "resize"; pageSize: number; preferredIndex?: number };

const DEFAULT_RECENT_PAGE_SIZE = 4;

const recentFilterLabels: Record<RecentFilter, string> = {
  all: "全部",
  unread: "未读",
  uncollected: "未收集",
};

function focusQuery(id: number, filter: RecentFilter) {
  return `&focus_id=${id}&filter=${filter}`;
}

function recentPageSizeForViewport(width: number, height: number) {
  const heightBasedSize =
    height < 700
      ? 3
      : height < 900
        ? 4
        : height < 1000
          ? 5
          : height < 1200
            ? 6
            : 8;
  const widthCap = width <= 480 ? 4 : width <= 1100 ? 5 : 8;
  return Math.min(heightBasedSize, widthCap);
}

function recentPaginationReducer(
  state: RecentPaginationState,
  action: RecentPaginationAction,
): RecentPaginationState {
  if (action.type === "restore") {
    return { ...state, locationPage: action.page, page: action.page };
  }
  if (action.type === "set-page") {
    return action.page === state.page ? state : { ...state, page: action.page };
  }
  if (action.type === "reset-page") {
    return state.page === 0 ? state : { ...state, page: 0 };
  }
  if (action.pageSize === state.pageSize) return state;

  const anchorIndex = action.preferredIndex ?? state.page * state.pageSize;
  return {
    ...state,
    page: Math.floor(anchorIndex / action.pageSize),
    pageSize: action.pageSize,
  };
}

const queueLabels = {
  inbox: "Inbox",
  focus: "Focus",
  someday: "Someday",
  done: "Done",
} as const;

function formatCandidateEpisodeMeta(episodeNo: string, duration: number) {
  return [formatEpisodeNumber(episodeNo), formatDuration(duration)]
    .filter(Boolean)
    .join(" · ");
}

function formatDuration(seconds: number) {
  if (seconds <= 0) return "时长未知";
  return `${Math.round(seconds / 60)} 分钟`;
}

function formatCandidateDate(value: string) {
  return new Intl.DateTimeFormat("zh-CN", {
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
  }).format(new Date(value));
}

function candidateDateGroup(value: string) {
  const date = new Date(value);
  const today = new Date();
  const startOfToday = new Date(
    today.getFullYear(),
    today.getMonth(),
    today.getDate(),
  );
  const startOfCandidate = new Date(
    date.getFullYear(),
    date.getMonth(),
    date.getDate(),
  );
  const dayDifference = Math.round(
    (startOfToday.getTime() - startOfCandidate.getTime()) / 86_400_000,
  );
  if (dayDifference === 0) return "今天";
  if (dayDifference === 1) return "昨天";
  return new Intl.DateTimeFormat("zh-CN", {
    month: "long",
    day: "numeric",
    weekday: "short",
  }).format(date);
}

function candidateExcerpt(candidate: DiscoveryCandidate) {
  if (candidate.excerpt?.trim()) return candidate.excerpt.trim();

  const summary = candidate.pre_reads?.find(
    (preRead) => preRead.kind === "summary",
  )?.content;
  if (summary?.trim()) return summary.trim();

  const showNotesText = (candidate.show_notes ?? "")
    .replace(/<br\s*\/?>|<\/(?:p|div|li)>/gi, "\n")
    .replace(/<[^>]*>/g, "")
    .trim();
  return showNotesText || "暂无文字摘要";
}

export default function DiscoveryDesk({
  candidates,
  changes,
  recentUntil,
  recentThroughID,
  candidatesLoading = false,
  candidatesIncomplete = false,
  onRequestFullCandidates,
  initialHref = "",
  reportContent,
  focusContent,
  noticeContent,
  previewFailed = false,
  onDecision,
  onRead,
  onLoadCandidateDetails,
}: DiscoveryDeskProps) {
  const href = useLocationHref() || initialHref;
  const params = useMemo(() => new URL(href || "/discovery", "http://navigation.local").searchParams, [href]);
  const filter = singleParam(params, "filter");
  const activeFilter: RecentFilter = filter === "unread" || filter === "uncollected" ? filter : "all";
  const rawPage = singleParam(params, "page");
  const pageParam = positiveID(rawPage);
  const requestedRecentPage = pageParam === null ? 0 : pageParam - 1;
  useEffect(() => {
    if (params.has("filter") && !["all", "unread", "uncollected"].includes(filter ?? "")) updateQuery({ filter: null }, true);
  }, [params, filter]);
  const [recentPagination, dispatchRecentPagination] = useReducer(
    recentPaginationReducer,
    { page: requestedRecentPage, locationPage: requestedRecentPage, pageSize: DEFAULT_RECENT_PAGE_SIZE },
  );
  const selectedID = positiveID(singleParam(params, "episode"));
  const setSelectedID = (id: number | null) => updateQuery({ episode: id === null ? null : String(id) });
  const [outsideCandidate, setOutsideCandidate] = useState<DiscoveryCandidate | null>(null);
  const [outsideError, setOutsideError] = useState("");
  const [savingEpisodeID, setSavingEpisodeID] = useState<number | null>(null);
  const [decisionError, setDecisionError] = useState("");
  const [detailErrorEpisodeID, setDetailErrorEpisodeID] = useState<
    number | null
  >(null);
  const [detailRetryVersion, setDetailRetryVersion] = useState(0);
  const [isMetadataEditorOpen, setIsMetadataEditorOpen] = useState(false);
  const [metadataDirty, setMetadataDirty] = useState(false);
  const candidateLinkRefs = useRef(new Map<number, HTMLAnchorElement>());
  const candidateActionRefs = useRef(new Map<number, HTMLButtonElement>());
  const previewRef = useRef<HTMLElement>(null);
  const previewCloseRef = useRef<HTMLButtonElement>(null);
  const showNotesPaneRef = useRef<HTMLElement>(null);
  const touchStartX = useRef<number | null>(null);
  const [revision, refreshWindow] = useReducer((n: number) => n + 1, 0);
  const [rowRevision, refreshRows] = useReducer((n: number) => n + 1, 0);
  const previousChanges = useRef(changes);
  const { page: recentPage, pageSize: recentPageSize } = recentPagination;
  const fence = recentThroughID === undefined ? "" : `&through_id=${encodeURIComponent(recentThroughID)}`;
  const windowPath = `/api/v1/discovery/candidates?paged=1&until=${recentUntil}${fence}&v=${revision}`;
  const rowsPath = rowRevision ? windowPath + "&rows=" + rowRevision : windowPath;
  const options = { revalidateOnFocus: false, shouldRetryOnError: false };
  const locate = selectedID ? `&focus_id=${selectedID}&filter=${activeFilter}` : "";
  // The preview controls already know the adjacent row and its page.
  // Keep the same totals while stepping, so routing cannot start a rank
  // read before the read receipt is saved and then repeat it afterwards.
  const [previewStep, setPreviewStep] = useState<{
    target: string;
    source: string;
    index?: number;
    page?: PreviewPage;
  }>();
  const focusKey = recentUntil && selectedID ? windowPath + locate : null;
  const stepping = previewStep?.target === focusKey;
  const countsPath = stepping ? previewStep.source : locate;
  const totals = useSWR(recentUntil ? windowPath + "&view=counts" + countsPath : null, readCounts, options);
  const counts = recentUntil ? totals.data : undefined;
  const count = counts?.[activeFilter];
  const recentPageParamRef = useRef(requestedRecentPage);
  // Do not normalize the URL against the old page while a preview move
  // is waiting for its state update to land.
  const restoringLocation = recentPagination.locationPage !== requestedRecentPage;
  const alignedFocus = useRef<string | null>(null);
  const focusIndex = stepping && previewStep.index !== undefined
    ? previewStep.index : counts?.position ? counts.position - 1 : -1;
  // Reposition once per selection/window, without undoing later manual paging.
  useEffect(() => {
    if (!stepping && previewStep) setPreviewStep(undefined);
    if (!focusKey) {
      alignedFocus.current = null;
      return;
    }
    if (!counts || restoringLocation || alignedFocus.current === focusKey) return;
    alignedFocus.current = focusKey;
    if (focusIndex < 0) return;
    const target = Math.floor(focusIndex / recentPageSize);
    if (target !== recentPage) {
      dispatchRecentPagination({ type: "set-page", page: target });
    }
  }, [counts, focusIndex, focusKey, recentPage, recentPageSize, restoringLocation, stepping, previewStep]);
  // Match the cursor to the requested page before applying the count clamp.
  // A sync can remove rows already seen, leaving an extra page on this walk.
  const [resumePoint, setResumePoint] = useState<{ path: string; token: string; direction: "before" | "after" }>();
  const pagePath = (page: number, limit = recentPageSize) =>
    `${rowsPath}&view=summary&filter=${activeFilter}&offset=${page * recentPageSize}&limit=${limit}`;
  const cursor = resumePoint?.path === pagePath(recentPage) ? resumePoint : undefined;
  const remotePage = count === undefined || cursor
    ? recentPage
    : Math.min(recentPage, Math.max(0, Math.ceil(count / recentPageSize) - 1));
  const firstBatch = activeFilter === "all" && remotePage === 0 && revision === 0 && rowRevision === 0;
  const setActiveFilter = (value: RecentFilter) => {
    if (candidatesIncomplete) onRequestFullCandidates?.();
    // A page-one preview is no longer authoritative after the user
    // returns from a different filter. Reload within the same window.
    if (recentUntil && value !== activeFilter) {
      setResumePoint(undefined);
      refreshWindow();
    }
    updateQuery({
      filter: value === "all" ? null : value,
      page: null,
    });
  };
  // Probe one extra row only in the forward direction. A reverse query
  // takes the closest rows before its anchor, so a larger limit would shift it.
  const summaryPath = (page: number, anchor: typeof resumePoint) => {
    const limit = anchor?.direction === "after" ? recentPageSize + 1 : recentPageSize;
    const bound = anchor ? `&${anchor.direction}=${encodeURIComponent(anchor.token)}` : "";
    return pagePath(page, limit) + bound;
  };
  const path = recentUntil && (!firstBatch || cursor) ? summaryPath(remotePage, cursor) : null;
  const { mutate: cachePage } = useSWRConfig();
  const pageRequest = useSWR(path, (url: string) =>
    fetchDiscoveryCandidatesWithRetry(fetch, [], undefined, undefined, url), {
      ...options,
      revalidateIfStale: !(stepping && previewStep.page?.url === path),
    });
  const currentCandidates = useMemo(() => {
    if (!path) return candidates;
    if (!pageRequest.data) return null;
    return pageRequest.data.slice(0, recentPageSize).map((item) => {
      const state = changes?.[item.episode_id];
      return state ? { ...item, read_at: state.read_at, queue_state: state.queue_state, dismissed_at: state.dismissed_at } : item;
    });
  }, [candidates, changes, path, pageRequest.data, recentPageSize]);
  const countsPending = candidatesIncomplete || Boolean(recentUntil && !totals.data);
  const pageFailed = Boolean(path && pageRequest.error);
  const countsFailed = Boolean(recentUntil && totals.error);
  const failedReads = [
    previewFailed && "预览",
    pageFailed && "本页",
    countsFailed && "总数",
  ].filter(Boolean);
  const retryReads = () => {
    if (previewFailed) onRequestFullCandidates?.();
    if (pageFailed && !pageRequest.isValidating) void pageRequest.mutate();
    if (countsFailed && !totals.isValidating) void totals.mutate();
  };
  // Keep the applied rows, page number and filter together. A URL change
  // starts a request, but only a usable response replaces the list.
  const [displayCandidates, setDisplayCandidates] = useState(currentCandidates ?? candidates);
  const [appliedPage, setAppliedPage] = useState({
    rows: currentCandidates ?? candidates,
    page: currentCandidates ? remotePage : 0,
    filter: currentCandidates ? activeFilter : ("all" as RecentFilter),
  });
  const appliedCandidates = appliedPage.rows;
  const changingPage = Boolean(recentUntil && (
    !currentCandidates || appliedCandidates !== currentCandidates ||
    appliedPage.page !== remotePage || appliedPage.filter !== activeFilter
  ));
  const shownFilter = changingPage ? appliedPage.filter : activeFilter;
  const shownCount = counts?.[shownFilter];
  // Compare the acknowledged state with the last applied server rows,
  // before the optimistic icon or a later request replaces them.
  const { mutate: updateCounts } = totals;
  // Commit the page clamp and row key together before SWR observes the
  // new total. Otherwise removing a one-row tail reads its predecessor twice.
  useLayoutEffect(() => {
    const previous = previousChanges.current;
    previousChanges.current = changes;
    if (!recentUntil || previous === changes) return;

    const saved = Object.values(changes ?? {}).filter((item) => previous?.[item.episode_id] !== item);
    const delta = { all: 0, unread: 0, uncollected: 0 };
    // A fast read save can arrive before the destination page is applied.
    const adjacent = stepping ? previewStep.page?.candidate : undefined;
    let known = saved.length > 0;
    let refill = false;
    for (const state of saved) {
      const row = previous?.[state.episode_id] ??
        appliedCandidates.find((candidate) => candidate.episode_id === state.episode_id) ??
        (adjacent?.episode_id === state.episode_id ? adjacent : undefined);
      if (!row) {
        known = false;
        break;
      }
      const unread = Number(!state.read_at) - Number(!row.read_at);
      const uncollected = Number(!state.queue_state && !state.dismissed_at)
        - Number(!row.queue_state && !row.dismissed_at);
      delta.unread += unread;
      delta.uncollected += uncollected;
      refill ||= (activeFilter === "unread" && unread !== 0) ||
        (activeFilter === "uncollected" && uncollected !== 0);
    }
    // A cross-tab invalidation or an off-page action has no known before-state.
    if (!known) {
      setResumePoint(undefined);
      refreshWindow();
      return;
    }
    if (refill) {
      setResumePoint(undefined);
      if (count !== undefined && remotePage > 0 && count + delta[activeFilter] <= remotePage * recentPageSize) {
        dispatchRecentPagination({ type: "set-page", page: remotePage - 1 });
      }
      refreshRows();
    }
    if (counts && !totals.error && !totals.isValidating) {
      void updateCounts({
        ...counts,
        unread: counts.unread + delta.unread,
        uncollected: counts.uncollected + delta.uncollected,
        ...(refill && selectedID ? { position: 0 } : {}),
      }, { revalidate: false });
    } else {
      void updateCounts();
    }
  }, [changes, recentUntil, appliedCandidates, stepping, previewStep, counts, activeFilter, selectedID, totals.error,
    totals.isValidating, updateCounts, count, remotePage, recentPageSize]);

  const visibleCandidatesRef = useRef<DiscoveryCandidate[]>([]);
  const selectedIDRef = useRef<number | null>(null);
  const recentPageSizeRef = useRef(DEFAULT_RECENT_PAGE_SIZE);
  const pendingResizeFocusRef = useRef<{
    episodeID: number;
    control: "candidate" | "action";
  } | null>(null);

  useEffect(() => {
    if (!currentCandidates) return;
    // Another reader can remove the entire tail after we counted it.
    // Keep the readable page until a fresh count and summary can replace it.
    if (recentUntil && remotePage > 0 && currentCandidates.length === 0) {
      // A restored deep link can resolve before its count. Let the count
      // clamp the offset instead of fetching each intervening page.
      if (count === undefined && !totals.error) return;
      setResumePoint(undefined);
      dispatchRecentPagination({ type: "set-page", page: totals.error ? 0 : remotePage - 1 });
      refreshWindow();
      return;
    }
    setAppliedPage({ rows: currentCandidates, page: recentUntil ? remotePage : 0, filter: activeFilter });
    setDisplayCandidates((previous) => {
      const currentByEpisodeID = new Map(
        previous.map((candidate) => [candidate.episode_id, candidate]),
      );
      return currentCandidates.map((candidate) => {
        const current = currentByEpisodeID.get(candidate.episode_id);
        if (!candidate.metadata_only || !current || current.metadata_only) {
          return candidate;
        }
        return {
          ...candidate,
          metadata_only: false,
          show_notes: current.show_notes,
          pre_reads: current.pre_reads,
        };
      });
    });
  }, [currentCandidates, recentUntil, remotePage, activeFilter, count, totals.error]);

  const filterCounts = useMemo(
    () => ({
      all: displayCandidates.length,
      unread: displayCandidates.filter((candidate) => !candidate.read_at)
        .length,
      uncollected: displayCandidates.filter(
        (candidate) => !candidate.queue_state && !candidate.dismissed_at,
      ).length,
    }),
    [displayCandidates],
  );
  const visibleCandidates = useMemo(
    () =>
      displayCandidates.filter((candidate) => {
        if (shownFilter === "unread") return !candidate.read_at;
        if (shownFilter === "uncollected") {
          return !candidate.queue_state && !candidate.dismissed_at;
        }
        return true;
      }),
    [shownFilter, displayCandidates],
  );
  visibleCandidatesRef.current = visibleCandidates;
  selectedIDRef.current = selectedID;
  recentPageSizeRef.current = recentPagination.pageSize;

  useEffect(() => {
    const visualViewport = window.visualViewport;
    let initialResize = true;
    const updatePageSize = () => {
      const width = visualViewport?.width ?? window.innerWidth;
      const height = visualViewport?.height ?? window.innerHeight;
      const nextPageSize = recentPageSizeForViewport(width, height);
      const restoringPage = initialResize;
      initialResize = false;
      if (nextPageSize === recentPageSizeRef.current) return;

      const focusedCandidateID = Array.from(
        candidateLinkRefs.current.entries(),
      ).find(([, button]) => button === document.activeElement)?.[0];
      const focusedActionID = Array.from(
        candidateActionRefs.current.entries(),
      ).find(([, button]) => button === document.activeElement)?.[0];
      const focusedControl =
        focusedCandidateID !== undefined
          ? { episodeID: focusedCandidateID, control: "candidate" as const }
          : focusedActionID !== undefined
            ? { episodeID: focusedActionID, control: "action" as const }
            : null;
      const preferredEpisodeID =
        selectedIDRef.current ?? focusedControl?.episodeID;
      const preferredIndex =
        preferredEpisodeID === undefined || preferredEpisodeID === null
          ? -1
          : visibleCandidatesRef.current.findIndex(
              (candidate) => candidate.episode_id === preferredEpisodeID,
            );

      pendingResizeFocusRef.current =
        selectedIDRef.current === null ? focusedControl : null;

      dispatchRecentPagination({
        type: "resize",
        pageSize: nextPageSize,
        preferredIndex: restoringPage
          ? recentPageParamRef.current * nextPageSize
          : preferredIndex >= 0 ? preferredIndex + (recentUntil ? recentPageParamRef.current * recentPageSizeRef.current : 0) : undefined,
      });
    };

    updatePageSize();
    window.addEventListener("resize", updatePageSize);
    visualViewport?.addEventListener("resize", updatePageSize);
    return () => {
      window.removeEventListener("resize", updatePageSize);
      visualViewport?.removeEventListener("resize", updatePageSize);
    };
  }, [recentUntil]);

  useEffect(() => {
    if (!restoringLocation) return;
    recentPageParamRef.current = requestedRecentPage;
    dispatchRecentPagination({ type: "restore", page: requestedRecentPage });
  }, [requestedRecentPage, restoringLocation]);
  useEffect(() => {
    if (selectedID === null || recentUntil) return;
    const index = visibleCandidates.findIndex((candidate) => candidate.episode_id === selectedID);
    if (index >= 0) dispatchRecentPagination({ type: "set-page", page: Math.floor(index / recentPageSize) });
  }, [selectedID, visibleCandidates, recentPageSize, recentUntil]);
  // Counts may be stale in either direction. An exhausted forward query
  // is final even when the old total still predicts another page.
  const forwardRows = cursor?.direction === "after" ? pageRequest.data : undefined;
  const walkedPages = appliedPage.page + 1;
  const canProbeNext = countsPending && !candidatesIncomplete &&
    (forwardRows ? forwardRows.length > recentPageSize : visibleCandidates.length >= recentPageSize);
  const recentPageCount = forwardRows && forwardRows.length <= recentPageSize
    ? walkedPages
    : Math.max(
        recentUntil ? walkedPages + (cursor || canProbeNext ? 1 : 0) : 1,
        Math.ceil((shownCount ?? visibleCandidates.length) / recentPageSize),
      );
  const safeRecentPage = recentUntil ? appliedPage.page : Math.min(
    Math.max(recentPage, 0),
    recentPageCount - 1,
  );
  const recentPageStart = safeRecentPage * recentPageSize;
  const pagedCandidates = visibleCandidates.slice(
    recentUntil ? 0 : recentPageStart,
    (recentUntil ? 0 : recentPageStart) + recentPageSize,
  );

  useEffect(() => {
    if (restoringLocation || changingPage || candidatesLoading || appliedCandidates !== currentCandidates || countsPending || (!recentUntil && visibleCandidates.length === 0)) return;
    const normalizedPage = safeRecentPage > 0 ? String(safeRecentPage + 1) : null;
    const currentPage = pageParam === null ? (rawPage === null ? null : "invalid") : String(pageParam);
    if (currentPage === normalizedPage) return;
    updateQuery({ page: normalizedPage }, true);
  }, [restoringLocation, changingPage, candidatesLoading, currentCandidates, countsPending, recentUntil, appliedCandidates, pageParam, rawPage, safeRecentPage, visibleCandidates.length]);

  const adjacentCursor = (page: number): typeof resumePoint => {
    const backwards = page === safeRecentPage - 1;
    const edge = pagedCandidates.at(backwards ? 0 : -1)?.recent_after;
    if (!recentThroughID || !edge || (!backwards && page !== safeRecentPage + 1)) return;
    return {
      path: pagePath(page),
      token: edge,
      direction: backwards ? "before" : "after",
    };
  };

  const setRecentPage = (page: number) => {
    if (candidatesIncomplete) onRequestFullCandidates?.();
    const nextPage = candidatesIncomplete
      ? Math.max(page, 0)
      : Math.min(Math.max(page, 0), recentPageCount - 1);
    setResumePoint(adjacentCursor(nextPage));
    dispatchRecentPagination({ type: "set-page", page: nextPage });
    updateQuery({ page: nextPage > 0 ? String(nextPage + 1) : null });
  };

  useEffect(() => {
    const pendingFocus = pendingResizeFocusRef.current;
    if (!pendingFocus) return;

    const frame = requestAnimationFrame(() => {
      const refs =
        pendingFocus.control === "candidate"
          ? candidateLinkRefs.current
          : candidateActionRefs.current;
      const control = refs.get(pendingFocus.episodeID);
      pendingResizeFocusRef.current = null;
      if (!control) return;
      control.focus();
    });

    return () => cancelAnimationFrame(frame);
  }, [recentPageSize, safeRecentPage]);
  const selected = useMemo(
    () =>
      selectedID === null
        ? undefined
        : displayCandidates.find(
            (candidate) => candidate.episode_id === selectedID,
          ) ?? (outsideCandidate?.episode_id === selectedID ? outsideCandidate : undefined),
    [displayCandidates, selectedID, outsideCandidate],
  );
  const selectedIndex = selected
    ? displayCandidates.findIndex(
        (candidate) => candidate.episode_id === selected.episode_id,
      )
    : -1;
  const selectedOriginalAccess = selected
    ? planOriginalEpisodeAccess(selected.original_url)
    : null;

  const selectedInList = displayCandidates.some((candidate) => candidate.episode_id === selectedID);
  useEffect(() => {
    setOutsideError("");
    if (!selectedID || selectedInList || !onLoadCandidateDetails) return;
    let active = true;
    onLoadCandidateDetails(selectedID).then((candidate) => {
      if (active) setOutsideCandidate(candidate);
    }).catch((error: { response?: { status?: number } }) => {
      if (active) setOutsideError(error.response?.status === 404 ? "单集不存在或已不在发现范围。" : "单集读取失败，请重试。");
    });
    return () => { active = false; };
  }, [selectedID, selectedInList, onLoadCandidateDetails, detailRetryVersion]);

  useEffect(() => {
    if (showNotesPaneRef.current) {
      showNotesPaneRef.current.scrollTop = 0;
    }
  }, [selected?.episode_id]);

  useEffect(() => {
    if (!countsPending && !changingPage && !candidatesLoading && appliedCandidates === currentCandidates && recentPage !== safeRecentPage) {
      dispatchRecentPagination({ type: "set-page", page: safeRecentPage });
    }
  }, [activeFilter, changingPage, candidatesLoading, countsPending, currentCandidates, appliedCandidates, recentPage, safeRecentPage]);

  const selectedEpisodeID = selected?.episode_id;
  const selectedMetadataOnly = Boolean(selected?.metadata_only);

  useEffect(() => {
    setDetailErrorEpisodeID(null);
    if (
      selectedEpisodeID === undefined ||
      !selectedMetadataOnly ||
      !onLoadCandidateDetails
    ) {
      return;
    }

    let active = true;
    void onLoadCandidateDetails(selectedEpisodeID)
      .then((details) => {
        if (!active) return;
        setDisplayCandidates((items) =>
          items.map((item) =>
            item.episode_id === selectedEpisodeID
              ? {
                  ...details,
                  excerpt: item.excerpt ?? details.excerpt,
                  metadata_only: false,
                  decision_state: item.decision_state,
                  decision_updated_at: item.decision_updated_at,
                  queue_state: item.queue_state,
                  dismissed_at: item.dismissed_at,
                  queue_updated_at: item.queue_updated_at,
                  in_progress_at: item.in_progress_at,
                  read_at: item.read_at,
                }
              : item,
          ),
        );
      })
      .catch(() => {
        if (active) setDetailErrorEpisodeID(selectedEpisodeID);
      });

    return () => {
      active = false;
    };
  }, [
    detailRetryVersion,
    onLoadCandidateDetails,
    selectedEpisodeID,
    selectedMetadataOnly,
  ]);

  const confirmDiscard = useCallback(() => {
    if (window.confirm("有未保存的修改，确定放弃？")) return true;
    previewRef.current?.querySelector<HTMLTextAreaElement>("#discovery-metadata-editor textarea")?.focus({ preventScroll: true });
    return false;
  }, []);

  const closeMetadataEditor = useCallback(() => {
    if (!isMetadataEditorOpen || (metadataDirty && !confirmDiscard())) return;
    setIsMetadataEditorOpen(false);
  }, [confirmDiscard, isMetadataEditorOpen, metadataDirty]);

  const closePreview = useCallback(() => {
    if (isMetadataEditorOpen && metadataDirty && !confirmDiscard()) return;
    const episodeID = selectedEpisodeID;
    const parent = new URL(window.location.href);
    parent.searchParams.delete("episode");
    if (!closeTo(parent.pathname + parent.search + parent.hash)) return;
    setIsMetadataEditorOpen(false);
    requestAnimationFrame(() => {
      if (episodeID !== undefined) {
        candidateLinkRefs.current.get(episodeID)?.focus();
      }
    });
  }, [confirmDiscard, selectedEpisodeID, isMetadataEditorOpen, metadataDirty]);

  useEffect(() => {
    if (selectedEpisodeID === undefined) return;

    const previousOverflow = document.body.style.overflow;
    document.body.style.overflow = "hidden";
    previewCloseRef.current?.focus();
    return () => {
      document.body.style.overflow = previousOverflow;
    };
  }, [selectedEpisodeID]);

  useEffect(() => {
    if (selectedEpisodeID === undefined) return;
    const handleKeyDown = (event: globalThis.KeyboardEvent) => {
      // Escape and Tab can belong to a candidate window or a nested control.
      if (event.defaultPrevented || event.isComposing || event.keyCode === 229) return;
      if (event.key === "Escape") {
        event.preventDefault();
        if (isMetadataEditorOpen) {
          closeMetadataEditor();
        } else {
          closePreview();
        }
        return;
      }
      if (event.key !== "Tab" || !previewRef.current) return;
      const focusable = previewRef.current.querySelectorAll<HTMLElement>(
        'button:not([disabled]), [href], input, select, textarea, [tabindex]:not([tabindex="-1"])',
      );
      if (focusable.length === 0) return;
      const first = focusable[0];
      const last = focusable[focusable.length - 1];
      if (event.shiftKey && document.activeElement === first) {
        event.preventDefault();
        last.focus();
      } else if (!event.shiftKey && document.activeElement === last) {
        event.preventDefault();
        first.focus();
      }
    };

    window.addEventListener("keydown", handleKeyDown);
    return () => {
      window.removeEventListener("keydown", handleKeyDown);
    };
  }, [closePreview, closeMetadataEditor, isMetadataEditorOpen, selectedEpisodeID]);

  const updateDecision = async (
    candidate: DiscoveryCandidate,
    state: TriageDecisionState,
  ) => {
    if (!onDecision || savingEpisodeID !== null) return;

    const previous = candidate;
    setDecisionError("");
    setSavingEpisodeID(candidate.episode_id);
    setDisplayCandidates((items) =>
      items.map((candidate) =>
        candidate.episode_id === previous.episode_id
          ? {
              ...candidate,
              decision_state: state,
              queue_state: state === "shortlisted" ? "inbox" : null,
              dismissed_at:
                state === "discarded" ? new Date().toISOString() : undefined,
            }
          : candidate,
      ),
    );

    try {
      const serverDecision = await onDecision(previous.episode_id, state);
      setDisplayCandidates((items) =>
        items.map((candidate) =>
          candidate.episode_id === previous.episode_id
            ? {
                ...candidate,
                decision_state: serverDecision.state,
                decision_updated_at: serverDecision.decision_updated_at,
              }
            : candidate,
        ),
      );
    } catch {
      setDisplayCandidates((items) =>
        items.map((candidate) =>
          candidate.episode_id === previous.episode_id ? previous : candidate,
        ),
      );
      setDecisionError(
        state === "shortlisted"
          ? "收集失败，已恢复服务端原状态，可重试。"
          : state === "pending" && previous.queue_state === "inbox"
            ? "移除失败，已恢复服务端原状态，可重试。"
            : "状态保存失败，已恢复服务端原状态，可重试。",
      );
    } finally {
      setSavingEpisodeID(null);
    }
  };

  const markCandidateRead = (candidate: DiscoveryCandidate) => {
    if (candidate.read_at || !onRead) return;
    const previousReadAt = candidate.read_at;
    const optimisticReadAt = new Date().toISOString();
    setDisplayCandidates((items) =>
      items.map((item) =>
        item.episode_id === candidate.episode_id
          ? { ...item, read_at: optimisticReadAt }
          : item,
      ),
    );
    void onRead(candidate.episode_id)
      .then((state) => {
          setDisplayCandidates((items) =>
          items.map((item) =>
            item.episode_id === candidate.episode_id
              ? { ...item, read_at: state.read_at }
              : item,
          ),
        );
      })
      .catch(() => {
        setDisplayCandidates((items) =>
          items.map((item) =>
            item.episode_id === candidate.episode_id
              ? { ...item, read_at: previousReadAt }
              : item,
          ),
        );
        setDecisionError("已打开单集，但未读状态未能保存，可稍后重试。");
      });
  };

  const listSize = shownCount ?? displayCandidates.length;
  // The counts query reports the selected episode's current rank. A cursor
  // walk can span more pages than an offset calculated from that rank.
  const position = selectedIndex < 0 ? -1 : focusIndex >= 0
    ? focusIndex
    : selectedIndex + (recentUntil ? recentPageStart : 0);
  const canAdvance = selectedIndex >= 0 && (
    selectedIndex + 1 < displayCandidates.length ||
    (cursor
      ? cursor.direction === "before" || (forwardRows?.length ?? 0) > recentPageSize
      : position < listSize - 1)
  );
  const [adjacentError, setAdjacentError] = useState("");
  const retainPreviewPage = (id: number, index: number, page?: PreviewPage) => {
    if (!recentUntil) return;
    const query = focusQuery(id, activeFilter);
    const target = windowPath + query;
    alignedFocus.current = target;
    // An anchored walk can end at row 9 on screen but rank 7 in the
    // window. Advance from the last known rank, never the page offset.
    // If the previous episode has left the window, only the server
    // knows the first surviving row's position.
    setPreviewStep(focusIndex < 0
      ? { target, source: query, page }
      : { target, source: countsPath, index: position + index - selectedIndex, page });
  };
  const selectCandidateAt = async (index: number) => {
    setAdjacentError("");
    if (recentUntil && (index < 0 || index >= displayCandidates.length)) {
      if (index < 0 ? position <= 0 : !canAdvance) return;
      const page = safeRecentPage + (index < 0 ? -1 : 1);
      const anchor = adjacentCursor(page);
      const url = summaryPath(page, anchor);
      try {
        // Read the destination once. A reverse slice ends with the nearest row.
        const batch = await fetchDiscoveryCandidatesWithRetry(fetch, [], undefined, undefined, url);
        const next = batch.at(index < 0 ? -1 : 0);
        if (selectedIDRef.current !== selectedID) return;
        if (!next) return;
        // History subscribers are synchronous, even after an async read.
        // Publish the target, page cache and cursor in the same commit.
        let moved = false;
        flushSync(() => {
          moved = updateQuery({ episode: String(next.episode_id), page: page ? String(page + 1) : null });
          if (!moved) return;
          void cachePage(url, batch, { revalidate: false });
          setResumePoint(anchor);
          dispatchRecentPagination({ type: "set-page", page });
          retainPreviewPage(next.episode_id, index, { url, candidate: next });
        });
        if (!moved) return;
        markCandidateRead(next);
      } catch {
        setAdjacentError("切换单集失败，请重试。");
      }
      return;
    }
    const candidate = displayCandidates[index];
    if (!candidate || !setSelectedID(candidate.episode_id)) return;
    retainPreviewPage(candidate.episode_id, index);
    const visibleIndex = visibleCandidates.findIndex(
      (item) => item.episode_id === candidate.episode_id,
    );
    if (visibleIndex >= 0) {
      dispatchRecentPagination({
        type: "set-page",
        page: recentUntil ? safeRecentPage : Math.floor(visibleIndex / recentPageSize),
      });
    }
    markCandidateRead(candidate);
  };

  const openMetadataEditor = () => {
    if (isMetadataEditorOpen) return;
    setIsMetadataEditorOpen(true);
  };

  const handleTouchStart = (event: TouchEvent<HTMLElement>) => {
    const touch = event.touches[0];
    if (!touch) return;
    const bounds = event.currentTarget.getBoundingClientRect();
    if (touch.clientX - bounds.left < 32 || bounds.right - touch.clientX < 32) {
      touchStartX.current = null;
      return;
    }
    touchStartX.current = touch.clientX;
  };

  const handleTouchEnd = (event: TouchEvent<HTMLElement>) => {
    const startX = touchStartX.current;
    touchStartX.current = null;
    const touch = event.changedTouches[0];
    if (startX === null || !touch) return;
    const distance = touch.clientX - startX;
    if (Math.abs(distance) < 56) return;
    selectCandidateAt(selectedIndex + (distance < 0 ? 1 : -1));
  };

  const discardActionLabel = selected?.dismissed_at ? "恢复显示" : "不感兴趣";
  const collectActionLabel =
    selected?.queue_state === "inbox"
      ? "从 Inbox 移除"
      : selected?.queue_state
        ? `已在 ${queueLabels[selected.queue_state]}`
        : "收集到 Inbox";
  const candidateWorkbenchHref = (episodeID: number) => {
    const query = new URLSearchParams({ from: "discovery", mark_read: "1" });
    if (safeRecentPage > 0) {
      query.set("return_page", String(safeRecentPage + 1));
    }
    if (shownFilter !== "all") {
      query.set("return_filter", shownFilter);
    }
    return `/episodes/${episodeID}?${query.toString()}`;
  };

  return (
    <main className="discovery-desk discovery-unified-layout">
      {params.has("episode") && !selectedID && <p role="alert">单集地址无效，无法定位。</p>}
      {outsideError && <p role="alert">{outsideError}<button onClick={() => setDetailRetryVersion((value) => value + 1)}>重试定位</button></p>}
      <aside className="discovery-sidebar" aria-label="Discovery 导航与筛选">
        <div className="discovery-workbench-copy editorial-title-group">
          <h1 className="editorial-section-title">Discovery</h1>
          <span className="discovery-source-label">最近更新 · 14 天</span>
        </div>
        <Link
          href="/collections"
          prefetch={false}
          className="discovery-collections-entry"
          aria-label="Curated Lists"
        >
          <span>Curated Lists</span>
        </Link>
        <div className="discovery-status-filters" aria-label="最近更新筛选">
          {(
            [
              ["all", "全部"],
              ["unread", "未读"],
              ["uncollected", "未收集"],
            ] as const
          ).map(([value, label]) => (
            <button
              key={value}
              type="button"
              className={activeFilter === value ? "is-active" : ""}
              aria-pressed={activeFilter === value}
              onClick={() => {
                setActiveFilter(value);
                dispatchRecentPagination({ type: "reset-page" });
              }}
            >
              <span>{label}</span>
              <strong>{recentUntil && countsPending ? "—" : (counts ?? filterCounts)[value]}</strong>
            </button>
          ))}
        </div>
        <section
          className="discovery-focus-rail"
          aria-label="Focus 快捷区域"
        >
          {focusContent}
        </section>
      </aside>

      <section className="discovery-stream">
        {reportContent}
        <section className="discovery-list-section" aria-label="工作流最近更新">
          <header className="discovery-section-heading">
            <div>
              <p className="discovery-kicker">RECENT UPDATES</p>
              <h2>最近更新</h2>
            </div>
            <span>按工作流同步时间 · 最近 14 天</span>
          </header>
          {failedReads.length && recentUntil ? (
            <div className="discovery-refresh-notice is-stale" role="alert">
              <span>{failedReads.join("、")}读取失败，保留已加载内容。</span>
              <button type="button" onClick={retryReads}>重试</button>
            </div>
          ) : noticeContent}

          {adjacentError && <p role="alert">{adjacentError}</p>}
          {decisionError && !selected && (
            <p className="discovery-decision-error" role="alert">
              {decisionError}
            </p>
          )}

          <div
            className="discovery-candidate-viewport"
            data-testid="discovery-candidate-viewport"
          >
            {changingPage && !pageFailed ? (
              <p role="status">正在读取本页…</p>
            ) : null}
            {candidatesIncomplete && (requestedRecentPage > safeRecentPage ||
              (activeFilter !== "all" && visibleCandidates.length === 0)) ? (
              <p className="discovery-inline-empty" role="status">正在加载完整的最近更新…</p>
            ) : (changingPage || previewFailed) && !visibleCandidates.length ? null : countsPending && !visibleCandidates.length && !countsFailed ? (
              <p role="status">正在核对最近更新…</p>
            ) : (counts?.all ?? displayCandidates.length) === 0 ? (
              <div className="discovery-inline-empty" aria-live="polite">
                <h3>工作流暂时没有同步到新单集</h3>
                <p>工作流抓取到的新单集会按系统同步时间显示在这里。</p>
              </div>
            ) : visibleCandidates.length === 0 ? (
              <div className="discovery-inline-empty" aria-live="polite">
                <h3>当前筛选没有单集</h3>
                <p>切换到“全部”继续浏览最近 14 天更新。</p>
                <button
                  type="button"
                  onClick={() => {
                    setActiveFilter("all");
                    dispatchRecentPagination({ type: "reset-page" });
                  }}
                >
                  查看全部
                </button>
              </div>
            ) : (
              <ol
                className="discovery-candidate-list"
                data-testid="discovery-candidate-list"
              >
                {pagedCandidates.map((candidate, index) => {
                const isSelected =
                  candidate.episode_id === selected?.episode_id;
                const isInInbox = candidate.queue_state === "inbox";
                const hasProtectedQueue = Boolean(
                  candidate.queue_state && !isInInbox,
                );
                const queueActionLabel = isInInbox
                  ? "从 Inbox 移除"
                  : candidate.queue_state
                    ? `已在 ${queueLabels[candidate.queue_state]}`
                    : candidate.dismissed_at
                      ? "不感兴趣"
                      : "收集到 Inbox";
                const dateGroup = candidateDateGroup(candidate.candidate_time);
                const previousDateGroup =
                  index > 0
                    ? candidateDateGroup(
                        pagedCandidates[index - 1].candidate_time,
                      )
                    : "";

                return (
                  <Fragment key={candidate.episode_id}>
                    {dateGroup !== previousDateGroup && (
                      <li
                        className="discovery-date-group"
                        aria-label={`${dateGroup}更新`}
                      >
                        <span>{dateGroup}</span>
                      </li>
                    )}
                    <li>
                      <article
                        className="discovery-candidate-card"
                        data-selected={isSelected || undefined}
                      >
                        <EpisodeLink
                          ref={(node) => {
                            if (node) {
                              candidateLinkRefs.current.set(
                                candidate.episode_id,
                                node,
                              );
                            } else {
                              candidateLinkRefs.current.delete(
                                candidate.episode_id,
                              );
                            }
                          }}
                          episodeID={candidate.episode_id}
                          source="discovery"
                          href={candidateWorkbenchHref(candidate.episode_id)}
                          id={`episode-entry-discovery-card-${candidate.episode_id}`}
                          className="discovery-candidate"
                          aria-label={`打开单集工作台：${candidate.episode_title}`}
                          title="打开单集工作台"
                        >
                          <span className="discovery-index">
                            <span>
                              {String(recentPageStart + index + 1).padStart(
                                2,
                                "0",
                              )}
                            </span>
                            {!candidate.read_at && (
                              <span
                                className="discovery-unread-dot"
                                aria-hidden="true"
                                title="未读"
                              />
                            )}
                          </span>
                          <DiscoveryEpisodeCover
                            episode={candidate}
                            className="discovery-list-cover"
                            sizes="(max-width: 360px) 50px, (max-width: 900px) 60px, 72px"
                          />
                          <span className="discovery-candidate-copy">
                            <span className="discovery-meta-line">
                              <span>{candidate.podcast_title}</span>
                              <time
                                dateTime={candidate.candidate_time}
                                title={
                                  candidate.time_basis === "imported"
                                    ? "首次入库"
                                    : candidate.time_basis === "content_changed"
                                      ? "标题、简介或正文有更新"
                                      : "沿用先前记录的时间"
                                }
                              >
                                {formatCandidateDate(candidate.candidate_time)}
                              </time>
                            </span>
                            <EditorialTitle as="strong" data-editorial-display-text="true">
                              {candidate.episode_title}
                            </EditorialTitle>
                            <span
                              className="discovery-candidate-excerpt"
                              data-testid={`candidate-excerpt-${candidate.episode_id}`}
                            >
                              {candidateExcerpt(candidate)}
                            </span>
                            <span className="discovery-candidate-details">
                              {formatCandidateEpisodeMeta(
                                candidate.episode_no,
                                candidate.duration,
                              )}
                            </span>
                          </span>
                        </EpisodeLink>
                        <span className="discovery-candidate-state">
                          <button
                            ref={(node) => {
                              if (node) {
                                candidateActionRefs.current.set(
                                  candidate.episode_id,
                                  node,
                                );
                              } else {
                                candidateActionRefs.current.delete(
                                  candidate.episode_id,
                                );
                              }
                            }}
                            type="button"
                            className="editorial-quiet-action editorial-quiet-action--icon discovery-card-action"
                            data-state={
                              candidate.queue_state ??
                              (candidate.dismissed_at ? "discarded" : "pending")
                            }
                            aria-label={queueActionLabel}
                            aria-pressed={isInInbox}
                            aria-busy={
                              savingEpisodeID === candidate.episode_id ||
                              undefined
                            }
                            title={queueActionLabel}
                            disabled={
                              !onDecision ||
                              savingEpisodeID !== null ||
                              Boolean(candidate.dismissed_at) ||
                              hasProtectedQueue
                            }
                            onClick={() =>
                              void updateDecision(
                                candidate,
                                isInInbox ? "pending" : "shortlisted",
                              )
                            }
                          >
                            {candidate.dismissed_at ? (
                              <IconEyeOff aria-hidden="true" />
                            ) : candidate.queue_state ? (
                              <IconBookmarkFilled aria-hidden="true" />
                            ) : (
                              <IconBookmarkPlus aria-hidden="true" />
                            )}
                          </button>
                        </span>
                      </article>
                    </li>
                  </Fragment>
                );
                })}
              </ol>
            )}
          </div>

          <footer className="discovery-list-footer">
            <span>{countsPending ? (countsFailed ? "总数未知" : "正在读取总数…") : `共 ${String(shownCount ?? visibleCandidates.length).padStart(2, "0")} 集`}</span>
            <div
              className="discovery-list-pagination"
              role="group"
              aria-label="最近更新翻页"
            >
              <button
                type="button"
                className="editorial-quiet-action editorial-quiet-action--icon"
                aria-label="上一页"
                title="上一页"
                disabled={(candidatesIncomplete ? requestedRecentPage : safeRecentPage) <= 0}
                onClick={() => setRecentPage((candidatesIncomplete ? requestedRecentPage : safeRecentPage) - 1)}
              >
                <IconChevronLeft aria-hidden="true" />
              </button>
              <span role="status" aria-live="polite" aria-atomic="true">
                <span aria-hidden="true">
                  {safeRecentPage + 1} / {countsPending ? "—" : recentPageCount}
                </span>
                <span className="sr-only">
                  {countsPending
                    ? "完整页数正在加载"
                    : `当前筛选${recentFilterLabels[shownFilter]}，共${shownCount ?? visibleCandidates.length} 集，第 ${safeRecentPage + 1} 页，共${recentPageCount} 页，本页显示 ${pagedCandidates.length} 集`}
                </span>
              </span>
              <button
                type="button"
                className="editorial-quiet-action editorial-quiet-action--icon"
                aria-label="下一页"
                title="下一页"
                disabled={changingPage || (countsPending ? (!candidatesIncomplete && !canProbeNext) || requestedRecentPage > safeRecentPage : safeRecentPage >= recentPageCount - 1)}
                onClick={() => setRecentPage(safeRecentPage + 1)}
              >
                <IconChevronRight aria-hidden="true" />
              </button>
            </div>
          </footer>
        </section>
      </section>

      {selected && (
        <div className="discovery-preview-overlay" role="presentation">
          <button
            type="button"
            className="discovery-preview-backdrop"
            aria-label="关闭单集预读"
            tabIndex={-1}
            onClick={closePreview}
          />
          <aside
            ref={previewRef}
            className="discovery-preview"
            data-editor-open={isMetadataEditorOpen}
            role="dialog"
            aria-modal="true"
            aria-labelledby="discovery-preview-title"
            data-testid="discovery-mobile-card"
            onTouchStart={handleTouchStart}
            onTouchEnd={handleTouchEnd}
          >
            <header className="discovery-preview-heading">
              <div className="discovery-preview-identity">
                <span>{selected.podcast_title}</span>
                <EditorialTitle as="h2" id="discovery-preview-title">{selected.episode_title}</EditorialTitle>
                <small>
                  {formatCandidateEpisodeMeta(
                    selected.episode_no,
                    selected.duration,
                  )}
                </small>
                {selectedOriginalAccess?.state !== "openable" && (
                  <span
                    className="discovery-original-link-state"
                    data-original-access={selectedOriginalAccess?.state}
                  >
                    {selectedOriginalAccess
                      ? originalEpisodeAccessText(selectedOriginalAccess)
                      : ORIGINAL_EPISODE_MISSING_TEXT}
                  </span>
                )}
              </div>
              <div className="discovery-preview-heading-tools">
                <strong className="discovery-current-count">
                  {String(position + 1).padStart(2, "0")} /{" "}
                  {String(listSize).padStart(2, "0")}
                </strong>
                <div
                  className="discovery-quick-actions"
                  aria-label="单集快捷操作"
                >
                  {selectedOriginalAccess?.state === "openable" ? (
                    <OriginalEpisodeActions access={selectedOriginalAccess} />
                  ) : (
                    <button
                      type="button"
                      className="discovery-action-button"
                      aria-label={
                        selectedOriginalAccess
                          ? originalEpisodeAccessText(selectedOriginalAccess)
                          : ORIGINAL_EPISODE_MISSING_TEXT
                      }
                      data-tooltip={
                        selectedOriginalAccess
                          ? originalEpisodeAccessText(selectedOriginalAccess)
                          : ORIGINAL_EPISODE_MISSING_TEXT
                      }
                      title={
                        selectedOriginalAccess
                          ? originalEpisodeAccessText(selectedOriginalAccess)
                          : ORIGINAL_EPISODE_MISSING_TEXT
                      }
                      data-original-access={selectedOriginalAccess?.state}
                      disabled
                    >
                      <IconExternalLink aria-hidden="true" stroke={1.8} />
                    </button>
                  )}
                  <button
                    type="button"
                    className="discovery-action-button"
                    aria-label={discardActionLabel}
                    aria-pressed={Boolean(selected.dismissed_at)}
                    aria-busy={
                      savingEpisodeID === selected.episode_id || undefined
                    }
                    data-tooltip={discardActionLabel}
                    title={discardActionLabel}
                    disabled={
                      !onDecision ||
                      savingEpisodeID !== null ||
                      Boolean(selected.queue_state)
                    }
                    onClick={() =>
                      void updateDecision(
                        selected,
                        selected.dismissed_at ? "pending" : "discarded",
                      )
                    }
                  >
                    {selected.dismissed_at ? (
                      <IconEye aria-hidden="true" stroke={1.8} />
                    ) : (
                      <IconEyeOff aria-hidden="true" stroke={1.8} />
                    )}
                  </button>
                  <button
                    type="button"
                    className="discovery-action-button is-primary"
                    aria-label={collectActionLabel}
                    aria-pressed={selected.queue_state === "inbox"}
                    aria-busy={
                      savingEpisodeID === selected.episode_id || undefined
                    }
                    data-tooltip={collectActionLabel}
                    title={collectActionLabel}
                    disabled={
                      !onDecision ||
                      savingEpisodeID !== null ||
                      Boolean(
                        selected.queue_state &&
                          selected.queue_state !== "inbox",
                      )
                    }
                    onClick={() =>
                      void updateDecision(
                        selected,
                        selected.queue_state === "inbox"
                          ? "pending"
                          : "shortlisted",
                      )
                    }
                  >
                    {selected.queue_state ? (
                      <IconBookmarkFilled aria-hidden="true" />
                    ) : (
                      <IconBookmarkPlus aria-hidden="true" stroke={1.8} />
                    )}
                  </button>
                </div>
                <button
                  type="button"
                  className="discovery-edit-toggle"
                  aria-label={
                    isMetadataEditorOpen ? "收起编辑" : "编辑标签与备注"
                  }
                  aria-expanded={isMetadataEditorOpen}
                  aria-controls="discovery-metadata-editor"
                  title={isMetadataEditorOpen ? "收起编辑" : "编辑标签与备注"}
                  onClick={
                    isMetadataEditorOpen
                      ? closeMetadataEditor
                      : openMetadataEditor
                  }
                >
                  <IconPencil aria-hidden="true" stroke={1.8} />
                </button>
                <button
                  ref={previewCloseRef}
                  type="button"
                  className="discovery-preview-close"
                  aria-label="关闭单集预读"
                  title="关闭"
                  onClick={closePreview}
                >
                  <IconX aria-hidden="true" stroke={1.8} />
                </button>
              </div>
              <div className="discovery-mobile-progress">
                <button
                  type="button"
                  aria-label="上一项"
                  disabled={position <= 0}
                  onClick={() => selectCandidateAt(selectedIndex - 1)}
                >
                  上一项
                </button>
                <strong>
                  {position + 1} / {listSize}
                </strong>
                <button
                  type="button"
                  aria-label="下一项"
                  disabled={!canAdvance}
                  onClick={() => selectCandidateAt(selectedIndex + 1)}
                >
                  下一项
                </button>
              </div>
            </header>

            <div
              className={`discovery-preview-workarea ${
                isMetadataEditorOpen ? "is-editing" : ""
              }`}
            >
              <div className="discovery-preview-primary">
                <div className="px-4 py-3"><EpisodeLink episodeID={selected.episode_id} source="discovery" href={`/episodes/${selected.episode_id}?from=discovery`}>打开单集工作台</EpisodeLink></div>
                <section
                  ref={showNotesPaneRef}
                  className="discovery-show-notes"
                  aria-label="Show Notes"
                  aria-busy={
                    selected.metadata_only &&
                    detailErrorEpisodeID !== selected.episode_id
                  }
                >
                  {decisionError && (
                    <p className="discovery-decision-error" role="alert">
                      {decisionError}
                    </p>
                  )}
                  {selected.metadata_only ? (
                    detailErrorEpisodeID === selected.episode_id ? (
                      <div className="discovery-show-notes-error" role="alert">
                        <p>
                          Show Notes 暂时无法加载，最近更新列表仍可继续使用。
                        </p>
                        <button
                          type="button"
                          onClick={() => {
                            setDetailErrorEpisodeID(null);
                            setDetailRetryVersion((version) => version + 1);
                          }}
                        >
                          重新加载 Show Notes
                        </button>
                      </div>
                    ) : (
                      <p className="discovery-show-notes-loading">
                        正在加载 Show Notes…
                      </p>
                    )
                  ) : selected.show_notes_status === "available" &&
                    selected.show_notes?.trim() ? (
                    <RichText
                      html={selected.show_notes}
                      className="discovery-show-notes-content"
                      preserveLineBreaks
                    />
                  ) : (
                    <p className="discovery-show-notes-empty">
                      暂无 Show Notes
                    </p>
                  )}
                </section>
              </div>
              {isMetadataEditorOpen ? (
                <DiscoveryMetadataEditor
                  episodeId={selected.episode_id}
                  podcastId={selected.podcast_id}
                  onClose={closeMetadataEditor}
                  confirmDiscard={confirmDiscard}
                  onDirtyChange={setMetadataDirty}
                />
              ) : null}
            </div>
          </aside>
        </div>
      )}
    </main>
  );
}

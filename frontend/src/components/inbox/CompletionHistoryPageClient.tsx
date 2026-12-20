"use client";

import EditorialTitle, { pageTitleFontWaitMs } from "@/components/layout/EditorialTitle";
import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type FormEvent,
} from "react";
import { createPortal } from "react-dom";
import Link from "next/link";
import EpisodeLink from "@/components/episodes/EpisodeLink";
import PodcastCover from "@/components/podcasts/PodcastCover";
import { getPodcastCoverSource } from "@/lib/imageProxy";
import { singleParam, updateQuery, useLocationHref } from "@/lib/navigation";
import {
  IconAlertTriangle,
  IconArrowLeft,
  IconArrowRight,
  IconBookmarkPlus,
  IconCircleCheck,
  IconClock,
  IconDots,
  IconRefresh,
  IconSearch,
  IconTargetArrow,
  IconX,
} from "@tabler/icons-react";
import PageLayout from "@/components/layout/PageLayout";
import {
  consumptionApi,
  getConsumptionErrorDetails,
  requiresFocusConfirmation,
} from "@/lib/api/consumption";
import type {
  CompletionHistoryItem,
  CompletionHistoryStatus,
  ConsumptionQueue,
  TranscriptFilterValue,
} from "@/types/consumption";
import { CONSUMPTION_QUEUES } from "@/types/consumption";
import { formatCompletedDate, QUEUE_PRESENTATION } from "./presentation";
import { TranscriptFilter, TranscriptStatus } from "./TranscriptControls";
import { useMenuPopover } from "./useMenuPopover";
import styles from "./CompletionHistoryPage.module.css";

const ACTION_QUEUES: ConsumptionQueue[] = ["inbox", "focus", "someday"];

const REPROCESS_TARGETS: {
  queue: ConsumptionQueue;
  label: string;
}[] = [
  { queue: "inbox", label: "加入 Inbox" },
  { queue: "focus", label: "加入 Focus" },
  { queue: "someday", label: "加入 Someday" },
];

function queueIcon(queue: ConsumptionQueue) {
  const props = { size: 16, stroke: 1.8, "aria-hidden": true } as const;
  switch (queue) {
    case "inbox":
      return <IconBookmarkPlus {...props} />;
    case "focus":
      return <IconTargetArrow {...props} />;
    case "someday":
      return <IconClock {...props} />;
    default:
      return <IconCircleCheck {...props} />;
  }
}

function statusHint(status: CompletionHistoryStatus) {
  if (status === "dismissed") return "当前不感兴趣";
  if (status === "unassigned") return "当前未安排";
  return "";
}

function locateLabel(status: CompletionHistoryStatus) {
  switch (status) {
    case "inbox":
      return "已在 Inbox";
    case "focus":
      return "已在 Focus";
    case "someday":
      return "已在 Someday";
    default:
      return "";
  }
}

interface FocusPrompt {
  item: CompletionHistoryItem;
  currentCount: number;
  limit: number;
}

function appendUniqueHistoryItems(
  current: CompletionHistoryItem[],
  incoming: CompletionHistoryItem[],
) {
  const seen = new Set(current.map((item) => item.episode_id));
  return [
    ...current,
    ...incoming.filter((item) => {
      if (seen.has(item.episode_id)) return false;
      seen.add(item.episode_id);
      return true;
    }),
  ];
}

/** 次要操作菜单：选择目标即触发重新处理；portal 挂到 body，避免被列表裁切。 */
function ReprocessMenu({
  item,
  busy,
  onSelect,
}: {
  item: CompletionHistoryItem;
  busy: boolean;
  onSelect: (item: CompletionHistoryItem, target: ConsumptionQueue) => void;
}) {
  const {
    open,
    menuId,
    triggerRef,
    menuRef,
    closeMenu,
    toggleMenu,
    handleMenuKeyDown,
  } = useMenuPopover();
  // 首帧以离屏位置挂载 portal，保证 useMenuPopover 的聚焦 effect 能拿到 menuRef；
  // useLayoutEffect 会在 paint 前把菜单移到触发器旁，用户看不到离屏帧。
  const [position, setPosition] = useState<{ top: number; right: number }>(
    () => ({ top: -9999, right: 8 }),
  );

  const updatePosition = useCallback(() => {
    const trigger = triggerRef.current;
    if (!trigger) return;
    const rect = trigger.getBoundingClientRect();
    const menuHeight = menuRef.current?.getBoundingClientRect().height ?? 0;
    const viewportMargin = 8;
    const triggerGap = 5;
    const belowTop = rect.bottom + triggerGap;
    const fitsBelow =
      menuHeight === 0 ||
      belowTop + menuHeight <= window.innerHeight - viewportMargin;
    setPosition({
      top: fitsBelow
        ? belowTop
        : Math.max(viewportMargin, rect.top - menuHeight - triggerGap),
      right: Math.max(viewportMargin, window.innerWidth - rect.right),
    });
  }, [menuRef, triggerRef]);

  useLayoutEffect(() => {
    if (!open) return;
    updatePosition();
    const onViewportChange = () => updatePosition();
    window.addEventListener("resize", onViewportChange);
    window.addEventListener("scroll", onViewportChange, true);
    return () => {
      window.removeEventListener("resize", onViewportChange);
      window.removeEventListener("scroll", onViewportChange, true);
    };
  }, [open, updatePosition]);

  const select = (target: ConsumptionQueue) => {
    closeMenu();
    onSelect(item, target);
  };

  return (
    <>
      <button
        ref={triggerRef}
        type="button"
        className="editorial-quiet-action editorial-quiet-action--icon"
        title="更多操作"
        aria-label={
          busy
            ? `正在保存《${item.episode_title}》的队列调整`
            : `《${item.episode_title}》的更多操作`
        }
        aria-haspopup="menu"
        aria-expanded={open}
        aria-controls={open ? menuId : undefined}
        aria-disabled={busy}
        onClick={() => {
          if (!busy) toggleMenu();
        }}
      >
        <IconDots size={19} stroke={1.9} aria-hidden="true" />
      </button>
      {open && typeof document !== "undefined"
        ? createPortal(
            <div
              ref={menuRef}
              id={menuId}
              className={styles.rowMenuPopover}
              style={position}
              role="menu"
              aria-label={`重新处理《${item.episode_title}》`}
              onKeyDown={handleMenuKeyDown}
            >
              <span className={styles.rowMenuTitle} aria-hidden="true">
                重新处理到
              </span>
              {REPROCESS_TARGETS.map(({ queue, label }) => (
                <button
                  key={queue}
                  type="button"
                  role="menuitem"
                  aria-disabled={busy}
                  onClick={() => select(queue)}
                >
                  {queueIcon(queue)}
                  {label}
                </button>
              ))}
            </div>,
            document.body,
          )
        : null}
      {busy && (
        <span className={styles.srOnly} role="status">
          正在保存队列调整…
        </span>
      )}
    </>
  );
}

export default function CompletionHistoryPageClient() {
  const [items, setItems] = useState<CompletionHistoryItem[]>([]);
  const [draftQuery, setDraftQuery] = useState("");
  const href = useLocationHref();
  const queryParams = new URL(href || "/", "http://navigation.local").searchParams;
  const activeQuery = (singleParam(queryParams, "q") ?? "").trim();
  const rawTranscript = singleParam(queryParams, "transcript");
  const transcript = rawTranscript === "1" || rawTranscript === "0" ? rawTranscript : null;
  const transcriptLabel = transcript === "0" ? "未转写" : "已转写";
  const boardParams = new URLSearchParams();
  const fromQueue = CONSUMPTION_QUEUES.find(queue => queue === singleParam(queryParams, "fromQueue"));
  if (fromQueue) boardParams.set("queue", fromQueue);
  if (singleParam(queryParams, "fromTranscript") === "1") boardParams.set("transcript", "1");
  const boardHref = boardParams.size ? `/inbox?${boardParams}` : "/inbox";
  const locationReady = Boolean(href);
  const [totalCount, setTotalCount] = useState<number | null>(null);
  const [matchCount, setMatchCount] = useState<number | null>(null);
  const [transcriptCounts, setTranscriptCounts] = useState<{
    query: string;
    transcribed: number | null;
    untranscribed: number | null;
  } | null>(null);
  const [nextCursor, setNextCursor] = useState<string | null>(null);
  const [hasMore, setHasMore] = useState(false);
  const [isInitialLoading, setIsInitialLoading] = useState(true);
  const [isRefreshing, setIsRefreshing] = useState(false);
  const [isLoadingMore, setIsLoadingMore] = useState(false);
  const [initialError, setInitialError] = useState<string | null>(null);
  const [refreshError, setRefreshError] = useState<string | null>(null);
  const [pageError, setPageError] = useState<string | null>(null);
  const [pageCursorInvalid, setPageCursorInvalid] = useState(false);
  const [actionError, setActionError] = useState<string | null>(null);
  const [announcement, setAnnouncement] = useState("");
  const [busyEpisodes, setBusyEpisodes] = useState<Set<number>>(
    () => new Set(),
  );
  const [focusPrompt, setFocusPrompt] = useState<FocusPrompt | null>(null);
  const itemsRef = useRef(items);
  const requestVersion = useRef(0);
  const searchInputRef = useRef<HTMLInputElement>(null);
  const focusCancelRef = useRef<HTMLButtonElement>(null);
  const actionCells = useRef(new Map<number, HTMLDivElement>());
  const restoreActionFocus = useRef<number | null>(null);

  useLayoutEffect(() => {
    const episodeID = restoreActionFocus.current;
    if (episodeID === null) return;
    restoreActionFocus.current = null;
    actionCells.current.get(episodeID)?.querySelector<HTMLAnchorElement>("a")?.focus({ preventScroll: true });
  }, [items]);

  useEffect(() => {
    itemsRef.current = items;
  }, [items]);

  useEffect(() => {
    if (!focusPrompt) return;
    const trigger = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    focusCancelRef.current?.focus();
    return () => {
      if (trigger?.isConnected) trigger.focus({ preventScroll: true });
    };
  }, [focusPrompt]);

  const loadFirstPage = useCallback(async (query: string, filter: TranscriptFilterValue) => {
    const version = ++requestVersion.current;
    const hasCurrentItems = itemsRef.current.length > 0;
    if (hasCurrentItems) {
      setIsRefreshing(true);
    } else {
      setIsInitialLoading(true);
    }
    setIsLoadingMore(false);
    setHasMore(false);
    setNextCursor(null);
    setInitialError(null);
    setRefreshError(null);
    setPageError(null);
    setPageCursorInvalid(false);
    try {
      const payload = await consumptionApi.listCompletionHistory({
        query,
        ...(filter && { transcript: filter }),
      });
      if (version !== requestVersion.current) return;
      setItems(payload.items);
      setTotalCount(payload.total_count);
      setMatchCount(payload.match_count);
      setTranscriptCounts({
        query,
        transcribed: payload.transcribed_count ?? null,
        untranscribed: payload.untranscribed_count ?? null,
      });
      setHasMore(payload.has_more);
      setNextCursor(payload.next_cursor ?? null);

    } catch (error) {
      if (version !== requestVersion.current) return;
      const message = getConsumptionErrorDetails(error).message;
      if (hasCurrentItems) {
        setRefreshError(message);
      } else {
        setInitialError(message);
      }
    } finally {
      if (version === requestVersion.current) {
        setIsInitialLoading(false);
        setIsRefreshing(false);
      }
    }
  }, []);

  useEffect(() => {
    if (!href) return;
    const params = new URL(href, "http://navigation.local").searchParams;
    if (
      (params.has("q") && (params.getAll("q").length !== 1 || params.get("q") !== activeQuery || !activeQuery)) ||
      (params.has("transcript") && transcript === null)
    ) {
      updateQuery({ q: activeQuery || null, transcript }, true);
    }
  }, [href, activeQuery, transcript]);

  useEffect(() => {
    if (locationReady) setDraftQuery(activeQuery);
  }, [activeQuery, locationReady]);

  useEffect(() => {
    if (!locationReady) return;
    void loadFirstPage(activeQuery, transcript);
    const version = requestVersion;
    return () => { version.current++; };
  }, [activeQuery, transcript, locationReady, loadFirstPage]);

  const loadNextPage = useCallback(async () => {
    if (!hasMore || !nextCursor || isLoadingMore) return;
    const version = ++requestVersion.current;
    setIsLoadingMore(true);
    setPageError(null);
    setPageCursorInvalid(false);
    try {
      const payload = await consumptionApi.listCompletionHistory({
        query: activeQuery,
        ...(transcript && { transcript }),
        cursor: nextCursor,
      });
      if (version !== requestVersion.current) return;
      setItems((current) => appendUniqueHistoryItems(current, payload.items));
      setTotalCount(payload.total_count);
      setMatchCount(payload.match_count);
      setTranscriptCounts({
        query: activeQuery,
        transcribed: payload.transcribed_count ?? null,
        untranscribed: payload.untranscribed_count ?? null,
      });
      setHasMore(payload.has_more);
      setNextCursor(payload.next_cursor ?? null);
    } catch (error) {
      if (version !== requestVersion.current) return;
      const details = getConsumptionErrorDetails(error);
      setPageError(details.message);
      setPageCursorInvalid(details.code === "INVALID_CURSOR");
    } finally {
      if (version === requestVersion.current) {
        setIsLoadingMore(false);
      }
    }
  }, [activeQuery, hasMore, isLoadingMore, nextCursor, transcript]);

  const handleSearch = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    const query = draftQuery.trim();
    if (query === activeQuery) void loadFirstPage(query, transcript);
    else updateQuery({ q: query || null });
  };

  const clearSearch = () => {
    setDraftQuery("");
    searchInputRef.current?.focus();
    if (activeQuery) updateQuery({ q: null });
  };

  const resetFilters = () => {
    setDraftQuery("");
    updateQuery({ q: null, transcript: null });
    searchInputRef.current?.focus();
  };

  const performReprocess = useCallback(
    async (
      item: CompletionHistoryItem,
      target: ConsumptionQueue,
      acknowledgeFocusLimit = false,
    ) => {
      if (busyEpisodes.has(item.episode_id)) return;
      setBusyEpisodes((current) => new Set(current).add(item.episode_id));
      setActionError(null);
      try {
        const updated = await consumptionApi.setQueue(item.episode_id, target, {
          acknowledgeFocusLimit,
        });
        if (actionCells.current.get(item.episode_id)?.contains(document.activeElement)) {
          restoreActionFocus.current = item.episode_id;
        }
        setItems((current) =>
          current.map((candidate) =>
            candidate.episode_id === item.episode_id
              ? {
                  ...candidate,
                  current_status: updated.queue_state ?? target,
                }
              : candidate,
          ),
        );
        setAnnouncement(
          `《${item.episode_title}》已移至 ${QUEUE_PRESENTATION[target].label}。`,
        );
      } catch (error) {
        const details = getConsumptionErrorDetails(error);
        if (target === "focus" && requiresFocusConfirmation(error)) {
          setFocusPrompt({
            item,
            currentCount: details.currentCount ?? 7,
            limit: details.focusLimit ?? 7,
          });
        } else {
          setActionError(
            `《${item.episode_title}》重新处理失败：${details.message}`,
          );
        }
      } finally {
        setBusyEpisodes((current) => {
          const next = new Set(current);
          next.delete(item.episode_id);
          return next;
        });
      }
    },
    [busyEpisodes],
  );

  const groups = new Map<number, { title: string; cover: string; items: CompletionHistoryItem[] }>();
  for (const item of items) {
    const group = groups.get(item.podcast_id);
    if (group) group.items.push(item);
    else groups.set(item.podcast_id, {
      title: item.podcast_title,
      cover: item.podcast_cover_url,
      items: [item],
    });
  }

  const hasFilters = Boolean(activeQuery || transcript);
  const counts = transcriptCounts?.query === activeQuery ? transcriptCounts : null;
  const reloadHistory = () => void loadFirstPage(activeQuery, transcript);
  const showInitialLoading = isInitialLoading && items.length === 0;
  const showInitialError = Boolean(initialError) && items.length === 0;
  const showEmpty =
    !showInitialLoading && !showInitialError && items.length === 0;

  return (
    <PageLayout
      toolbar={false}
      maxWidth={false}
      rootClassName={styles.shell}
      className={styles.layout}
    >
      <main className={styles.page}>
        <header>
          <nav className={styles.contextNav} aria-label="完成历史路径">
            <Link href={boardHref} prefetch={false} className="editorial-quiet-action editorial-back-link">
              <IconArrowLeft size={17} stroke={1.8} aria-hidden="true" />
              返回 Inbox
            </Link>
          </nav>
          <div className={styles.titleRow}>
            <EditorialTitle as="h1" fontWaitMs={pageTitleFontWaitMs}>完成历史</EditorialTitle>
            <span className={styles.totalCount} aria-live="polite">
              {totalCount === null ? "…" : totalCount} 个单集
            </span>
          </div>
        </header>

        <div className={styles.toolbar}>
          <TranscriptFilter
            value={transcript}
            transcribedCount={counts?.transcribed ?? null}
            untranscribedCount={counts?.untranscribed ?? null}
            onChange={(value) => {
              if (value !== transcript) updateQuery({ transcript: value });
            }}
          />
          <form className={styles.searchBar} role="search" aria-label="搜索完成历史" onSubmit={handleSearch}>
            <div className={`${styles.searchControl} editorial-search-focus`}>
              <IconSearch size={17} stroke={1.8} aria-hidden="true" />
              <input
                ref={searchInputRef}
                id="completion-history-search"
                type="search"
                className="editorial-field"
                value={draftQuery}
                onChange={(event) => setDraftQuery(event.target.value)}
                placeholder="搜索单集或节目…"
                aria-label="搜索单集或节目"
                autoComplete="off"
                enterKeyHint="search"
              />
              {(draftQuery || activeQuery) && (
                <button
                  type="button"
                  className="editorial-quiet-action editorial-quiet-action--icon"
                  onClick={clearSearch}
                  aria-label="清除完成历史搜索"
                  title="清除搜索"
                >
                  <IconX size={17} stroke={1.8} aria-hidden="true" />
                </button>
              )}
            </div>
            <button type="submit" className="editorial-btn editorial-btn--primary">
              搜索
            </button>
          </form>
        </div>

        {isRefreshing ? (
          <p className={styles.resultBar} role="status">正在更新，现有记录保持可用</p>
        ) : hasFilters && !refreshError && matchCount !== null && (
          <p className={styles.resultBar} role="status">
            {activeQuery
              ? `“${activeQuery}”找到 ${matchCount} 个${transcript ? transcriptLabel : ""}单集`
              : `${matchCount} 个${transcriptLabel}单集`}
          </p>
        )}

        {refreshError && (
          <div className={styles.inlineError} role="alert">
            <IconAlertTriangle size={18} stroke={1.8} aria-hidden="true" />
            <span>更新失败，当前记录仍可用：{refreshError}</span>
            <button type="button" className="editorial-quiet-action" onClick={reloadHistory}>
              重试
            </button>
          </div>
        )}

        {actionError && (
          <div className={styles.inlineError} role="alert">
            <IconAlertTriangle size={18} stroke={1.8} aria-hidden="true" />
            <span>{actionError}</span>
            <button type="button" onClick={() => setActionError(null)}>
              关闭
            </button>
          </div>
        )}

        {showInitialLoading && (
          <section className={`${styles.loadingList} editorial-loading-rows`} aria-label="正在加载完成历史">
            <p className={styles.srOnly} role="status">正在加载完成历史…</p>
            {Array.from({ length: 8 }, (_, index) => (
              <div key={index} className={styles.loadingRow} aria-hidden="true" />
            ))}
          </section>
        )}

        {showInitialError && (
          <section className={styles.centerState} role="alert">
            <IconAlertTriangle size={28} stroke={1.6} aria-hidden="true" />
            <h2>完成历史暂时无法加载</h2>
            <p>{initialError}</p>
            <button type="button" className="editorial-btn editorial-btn--primary" onClick={reloadHistory}>
              <IconRefresh size={17} stroke={1.8} aria-hidden="true" />
              重试加载
            </button>
          </section>
        )}

        {showEmpty && (
          <section className={styles.centerState}>
            <IconCircleCheck size={28} stroke={1.6} aria-hidden="true" />
            <h2>{hasFilters ? "没有匹配的完成记录" : "还没有完成记录"}</h2>
            <p>
              {activeQuery
                ? "换一个单集标题或节目名称试试。"
                : transcript === "1"
                  ? "已保存逐字稿的完成记录会显示在这里。"
                  : transcript === "0"
                    ? "未保存逐字稿的完成记录会显示在这里。"
                    : "在 Inbox 标记 Done 的单集会保存在这里。"}
            </p>
            {hasFilters && (
              <button type="button" className="editorial-btn editorial-btn--primary" onClick={resetFilters}>
                查看全部历史
              </button>
            )}
          </section>
        )}

        {items.length > 0 && (
          <section className={styles.historyList} aria-label="完成历史记录">
            {Array.from(groups, ([podcastID, group]) => (
              <section key={podcastID} className={styles.podcastGroup} aria-labelledby={`history-podcast-${podcastID}`}>
                <header className={styles.groupHeader}>
                  <div className={styles.groupCover} aria-hidden="true">
                    <PodcastCover
                      title={group.title}
                      coverUrl={getPodcastCoverSource({ id: podcastID, cover_url: group.cover })}
                      sizes="32px"
                      followViewport
                      priority="low"
                    />
                  </div>
                  <EditorialTitle
                    as="h2"
                    visibleListTitle
                    id={`history-podcast-${podcastID}`}
                    className={styles.groupTitle}
                    fontWaitMs={pageTitleFontWaitMs}
                  >
                    {group.title}
                  </EditorialTitle>
                </header>
                {group.items.map((item) => {
                  const isActionQueue = ACTION_QUEUES.includes(
                    item.current_status as ConsumptionQueue,
                  );
                  const hint = statusHint(item.current_status);
                  const transcriptStatusId = `history-transcript-${item.episode_id}`;
                  return (
                    <article
                      key={item.episode_id}
                      className={styles.historyRow}
                      data-episode-id={item.episode_id}
                    >
                      <h3 className={styles.titleCell}>
                        <EpisodeLink
                          episodeID={item.episode_id}
                          source="history"
                          href={`/episodes/${item.episode_id}?from=history${transcript === "1" && item.has_transcript ? "&tab=transcript" : ""}`}
                          aria-describedby={item.has_transcript ? transcriptStatusId : undefined}
                        >
                          {item.episode_title}
                        </EpisodeLink>
                      </h3>
                      <div className={styles.metadata}>
                        <time dateTime={item.completed_at} className={styles.dateCell}>
                          <span className={styles.srOnly}>最近完成于 </span>
                          {formatCompletedDate(item.completed_at, true)}
                        </time>
                        {item.has_transcript && <TranscriptStatus id={transcriptStatusId} />}
                        {hint && <span className={styles.statusHint}>{hint}</span>}
                      </div>
                      <div className={styles.actionCell} ref={(node) => {
                        if (node) actionCells.current.set(item.episode_id, node);
                        else actionCells.current.delete(item.episode_id);
                      }}>
                        {isActionQueue ? (
                          <Link
                            className={`editorial-quiet-action ${styles.locateLink}`}
                            href={`/inbox?queue=${item.current_status}&episode=${item.episode_id}`}
                            prefetch={false}
                          >
                            {locateLabel(item.current_status)}
                            <IconArrowRight
                              size={14}
                              stroke={1.8}
                              aria-hidden="true"
                            />
                          </Link>
                        ) : (
                          <ReprocessMenu
                            item={item}
                            busy={busyEpisodes.has(item.episode_id)}
                            onSelect={(menuItem, queue) =>
                              void performReprocess(menuItem, queue)
                            }
                          />
                        )}
                      </div>
                    </article>
                  );
                })}
              </section>
            ))}
          </section>
        )}

        {items.length > 0 && (hasMore || pageError) && (
          <div className={styles.pagination}>
            {pageError && (
              <p role="alert">
                下一页加载失败，已加载的 {items.length} 条记录保持可用：
                {pageError}
              </p>
            )}
            <button
              type="button"
              className="editorial-quiet-action"
              disabled={isLoadingMore || isRefreshing}
              onClick={() => pageCursorInvalid
                ? reloadHistory()
                : void loadNextPage()}
            >
              {isLoadingMore
                ? "正在加载下一页…"
                : pageCursorInvalid
                  ? "重新加载历史"
                  : pageError
                    ? "重试加载下一页"
                    : "继续加载"}
              {!isLoadingMore && (
                <IconArrowRight size={17} stroke={1.8} aria-hidden="true" />
              )}
            </button>
          </div>
        )}

        <p className={styles.srOnly} aria-live="polite">
          {announcement}
        </p>
      </main>

      {focusPrompt && (
        <div
          className={styles.dialogBackdrop}
          onMouseDown={(event) => {
            if (event.currentTarget === event.target) setFocusPrompt(null);
          }}
          onKeyDown={(event) => {
            if (event.key === "Escape") setFocusPrompt(null);
            if (event.key !== "Tab") return;
            const buttons = event.currentTarget.querySelectorAll<HTMLButtonElement>("button");
            const first = buttons[0];
            const last = buttons[buttons.length - 1];
            if (event.shiftKey && document.activeElement === first) {
              event.preventDefault();
              last.focus();
            } else if (!event.shiftKey && document.activeElement === last) {
              event.preventDefault();
              first.focus();
            }
          }}
        >
          <section
            className={styles.confirmDialog}
            role="dialog"
            aria-modal="true"
            aria-labelledby="completion-history-focus-title"
            aria-describedby="completion-history-focus-description"
          >
            <span className={styles.dialogMark} aria-hidden="true">
              <IconTargetArrow size={22} stroke={1.8} />
            </span>
            <EditorialTitle as="h2" id="completion-history-focus-title">Focus 已有明确承诺</EditorialTitle>
            <p id="completion-history-focus-description">
              当前已有 {focusPrompt.currentCount} 项，建议上限为{" "}
              {focusPrompt.limit} 项。仍要把《{focusPrompt.item.episode_title}》
              加入 Focus 吗？
            </p>
            <div className={styles.dialogActions}>
              <button
                ref={focusCancelRef}
                type="button"
                className="editorial-quiet-action"
                onClick={() => setFocusPrompt(null)}
              >
                取消
              </button>
              <button
                type="button"
                className="editorial-btn editorial-btn--primary"
                onClick={() => {
                  const prompt = focusPrompt;
                  setFocusPrompt(null);
                  void performReprocess(prompt.item, "focus", true);
                }}
              >
                仍然加入 Focus
              </button>
            </div>
          </section>
        </div>
      )}
    </PageLayout>
  );
}

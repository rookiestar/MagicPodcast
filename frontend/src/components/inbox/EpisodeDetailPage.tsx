"use client";

import { useEffect, useState } from "react";
import { useEditorialLoadingHint } from "@/hooks/useEditorialLoadingStage";
import EditorialLoadingHint from "@/components/ui/EditorialLoadingHint";
import { useRouter } from "next/navigation";
import PageLayout from "@/components/layout/PageLayout";
import {
  consumptionApi,
  getConsumptionErrorDetails,
  requiresFocusConfirmation,
} from "@/lib/api/consumption";
import {
  episodeHref,
  episodeIDFromHref,
  attachEpisodeOrigin,
  closeTo,
  readEpisodeOrigin,
  readSearchDrawerSource,
  returnToSearchOrigin,
  episodeOriginIsPrevious,
  queueEpisodeReturn,
  navigate,
  normalizeEpisodeQuery,
  parseEpisodeRoute,
  positiveID,
  singleParam,
  updateQuery,
  useLocationHref,
} from "@/lib/navigation";
import { createEpisodeShowNotesStore, type EpisodeShowNotesStore } from "@/lib/episodeShowNotesStore";
import type { ConsumptionItem, ConsumptionQueue } from "@/types/consumption";
import ConsumptionDetailPanel from "./ConsumptionDetailPanel";
import { useCompletionUndo } from "./CompletionUndoProvider";
import FocusLimitDialog from "./FocusLimitDialog";
import styles from "./InboxPage.module.css";

// Keep the loaded source for the most recent drawer session in this tab.
let savedDrawerEpisode: {
  sourceHref: string;
  openedAt: number;
  item: ConsumptionItem;
  showNotes: EpisodeShowNotesStore;
} | undefined;

function readSavedDrawerEpisode(source: ReturnType<typeof readSearchDrawerSource>) {
  return source && savedDrawerEpisode?.sourceHref === source.href &&
    savedDrawerEpisode.openedAt === source.openedAt &&
    Date.now() - source.openedAt < 30 * 60 * 1000
    ? savedDrawerEpisode : undefined;
}

export default function EpisodeDetailPage() {
  const router = useRouter();
  const href = useLocationHref();
  // History can point at the list before Next replaces this page. Keep the
  // last episode tab on screen, but stop its requests and URL updates.
  const episodeHrefNow = href.startsWith("/episodes/") ? href : "";
  const source = readSearchDrawerSource(href);
  const background = source && episodeIDFromHref(source.href) ? source : undefined;
  const detailHref = episodeHrefNow || background?.href || "";
  const [lastEpisodeHref, setLastEpisodeHref] = useState(detailHref);
  if (detailHref && detailHref !== lastEpisodeHref) setLastEpisodeHref(detailHref);
  const leaving = Boolean(href && !episodeHrefNow);
  const route = parseEpisodeRoute(detailHref);
  const visibleRoute = !detailHref ? parseEpisodeRoute(lastEpisodeHref) : route;
  const episodeParams = new URL(
    episodeHrefNow || "/episodes",
    "http://navigation.local",
  ).searchParams;
  const markReadRequested = singleParam(episodeParams, "mark_read") === "1";
  const activeEpisodeID = episodeIDFromHref(episodeHrefNow);
  useEffect(() => attachEpisodeOrigin(activeEpisodeID), [activeEpisodeID]);
  useEffect(() => { if (episodeHrefNow) normalizeEpisodeQuery(); }, [episodeHrefNow]);
  useEffect(() => {
    if (!activeEpisodeID || !markReadRequested) return;
    let active = true;
    void consumptionApi.markRead(activeEpisodeID)
      .catch(() => undefined)
      .finally(() => {
        if (active) updateQuery({ mark_read: null }, true);
      });
    return () => {
      active = false;
    };
  }, [markReadRequested, activeEpisodeID]);
  const cached = readSavedDrawerEpisode(background);
  const [readingPosition, setReadingPosition] = useState(background);
  if (background && background.openedAt !== readingPosition?.openedAt) {
    setReadingPosition(background);
  } else if (!background && readingPosition && detailHref !== readingPosition.href) {
    setReadingPosition(undefined);
  }
  const [showNotesStore] = useState(() => cached?.showNotes ?? createEpisodeShowNotesStore());
  const [item, setItem] = useState<ConsumptionItem | null>(() => cached?.item ?? null);
  const [failure, setFailure] = useState<{ id: number | null; message: string }>();
  const error = failure?.id === visibleRoute.id ? failure.message : "";
  const currentItem = item?.episode_id === visibleRoute.id ? item : cached?.item;
  const backLabel = singleParam(episodeParams, "from") === "search" ||
    (activeEpisodeID !== null && readEpisodeOrigin(activeEpisodeID)?.href.split(/[?#]/, 1)[0] === "/search")
    ? "返回搜索结果"
    : "返回列表";

  useEffect(() => {
    if (background && currentItem) {
      savedDrawerEpisode = {
        sourceHref: background.href, openedAt: background.openedAt, item: currentItem, showNotes: showNotesStore,
      };
    }
  }, [background, currentItem, showNotesStore]);
  const [retry, setRetry] = useState(0);
  const {
    busyEpisodes,
    beginQueueAction,
    finishQueueAction,
    recordQueueChange,
    subscribe: subscribeToUndo,
  } = useCompletionUndo();
  const busy = route.id !== null && busyEpisodes.has(route.id);
  const [moveError, setMoveError] = useState("");
  const [focus, setFocus] = useState<{ count: number; limit: number } | null>(
    null,
  );
  const hasDetail = Boolean(detailHref);
  useEffect(() => {
    if (!hasDetail) return;
    const id = route.id;
    if (!id) {
      setFailure({ id, message: "单集地址无效。" });
      return;
    }
    if (currentItem) {
      if (item !== currentItem) setItem(currentItem);
      return;
    }
    let active = true;
    setFailure(undefined);
    consumptionApi.getItem(id)
      .then((value) => {
        if (active) setItem(value);
      })
      .catch((reason: unknown) => {
        if (active) setFailure({
          id,
          message: getConsumptionErrorDetails(reason).status === 404
            ? "该单集不存在。"
            : "单集读取失败，请重试。",
        });
      });
    return () => { active = false; };
  }, [route.id, retry, hasDetail, item, currentItem]);

  useEffect(() => subscribeToUndo(async ({ episodeId, restoredItem }) => {
    if (route.id !== episodeId) return;
    const next = restoredItem ?? await consumptionApi.getItem(episodeId).catch(() => undefined);
    if (next) {
      setItem((previous) => previous?.episode_id === episodeId ? next : previous);
    }
  }), [route.id, subscribeToUndo]);

  const close = () => {
    const from = singleParam(
      new URLSearchParams(window.location.search),
      "from",
    );
    const returnPage = positiveID(
      singleParam(new URLSearchParams(window.location.search), "return_page"),
    );
    const returnFilter = singleParam(
      new URLSearchParams(window.location.search),
      "return_filter",
    );
    const discoveryParams = new URLSearchParams();
    if (returnFilter === "unread" || returnFilter === "uncollected") {
      discoveryParams.set("filter", returnFilter);
    }
    if (returnPage && returnPage > 1) {
      discoveryParams.set("page", String(returnPage));
    }
    const discoveryTarget = `/discovery${
      discoveryParams.size ? `?${discoveryParams.toString()}` : ""
    }`;
    const origin = readEpisodeOrigin(route.id);
    if (origin && returnToSearchOrigin(origin)) return;
    const target = origin?.href ?? (
      from === "discovery"
        ? discoveryTarget
        : from === "history"
          ? "/inbox/history"
          : from === "podcast"
            ? "/podcasts"
            : from === "search"
              ? "/search"
              : "/inbox");
    // Approval is performed before Next unmounts the editor.
    if (origin && !origin.search && episodeOriginIsPrevious(origin)) {
      if (closeTo(target)) queueEpisodeReturn(origin);
    } else if (navigate(target, { replace: true })) {
      if (origin) queueEpisodeReturn(origin);
      router.replace(target);
    }
  };
  const move = async (
    current: ConsumptionItem,
    target: ConsumptionQueue,
    acknowledge = false,
  ) => {
    if (!beginQueueAction(current.episode_id)) return undefined;
    setMoveError("");
    try {
      const next = await consumptionApi.setQueue(current.episode_id, target, {
        acknowledgeFocusLimit: acknowledge,
      });
      const canonical = { ...next, completion_undo: undefined };
      setItem((previous) => previous?.episode_id === current.episode_id ? canonical : previous);
      recordQueueChange(next, next.completion_undo);
      setFocus(null);
      return canonical;
    } catch (reason) {
      const details = getConsumptionErrorDetails(reason);
      if (requiresFocusConfirmation(reason))
        setFocus({
          count: details.currentCount ?? 0,
          limit: details.focusLimit ?? 7,
        });
      else setMoveError(details.message);
      return undefined;
    } finally {
      finishQueueAction(current.episode_id);
    }
  };
  const hintReady = useEditorialLoadingHint(!currentItem && !error, route.id);
  return (
    <PageLayout toolbar={false} rootClassName={styles.shell} className={styles.layout} maxWidth={false}>
      {currentItem && !error ? (
        <ConsumptionDetailPanel
          item={currentItem}
          showNotesCache={showNotesStore}
          restoreScrollTop={readingPosition?.scrollTop}
          backLabel={backLabel}
          routeState={visibleRoute}
          leaving={leaving}
          isQueueBusy={busy}
          queueMoveFailure={moveError}
          onClose={close}
          onItemChange={(next) => {
            setItem((previous) => previous?.episode_id === next.episode_id ? next : previous);
          }}
          onMove={move}
          onOpenSourceEpisode={(id) => {
            navigate(episodeHref(id, { tab: "transcript" }));
          }}
        />
      ) : (
        <main className={styles.episodePage} inert={leaving}>
          <h1>单集详情</h1>
          {error ? (
            <div role="alert">
              <p>{error}</p>
              <button onClick={() => setRetry((value) => value + 1)}>重试</button>
              <button onClick={close}>{backLabel}</button>
            </div>
          ) : (
            <div className="episode-pending-skeleton" aria-busy="true">
              <span className="editorial-skeleton-line is-ep-title" aria-hidden="true" />
              <span className="editorial-skeleton-note is-ep-meta" aria-hidden="true" />
              <div className="editorial-skeleton-line is-ep-tabs" aria-hidden="true">
                <span className="editorial-skeleton-note is-ep-tab is-current" />
                <span className="editorial-skeleton-note is-ep-tab" />
                <span className="editorial-skeleton-note is-ep-tab" />
              </div>
              <p className="episode-pending-hint">
                {hintReady ? (
                  <EditorialLoadingHint>正在读取单集…</EditorialLoadingHint>
                ) : (
                  "\u00A0"
                )}
              </p>
              {[0, 1, 2].map((row) => (
                <span key={row} className="editorial-skeleton-note is-ep-body" aria-hidden="true" style={{ width: `${88 - row * 14}%` }} />
              ))}
            </div>
          )}
        </main>
      )}
      {item && focus && (
        <FocusLimitDialog
          item={item}
          currentCount={focus.count}
          limit={focus.limit}
          isSaving={busy}
          onCancel={() => setFocus(null)}
          onConfirm={() => {
            void move(item, "focus", true);
          }}
        />
      )}
    </PageLayout>
  );
}

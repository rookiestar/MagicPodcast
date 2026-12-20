"use client";

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  DndContext,
  DragOverlay,
  MouseSensor,
  TouchSensor,
  useSensor,
  useSensors,
  type DragCancelEvent,
  type DragEndEvent,
  type DragMoveEvent,
  type DragOverEvent,
  type DragStartEvent,
} from "@dnd-kit/core";
import {
  IconAlertTriangle,
  IconArrowRight,
  IconCircleCheck,
  IconRefresh,
} from "@tabler/icons-react";
import {
  closeTo,
  rememberEpisodeOrigin,
  attachEpisodeOrigin,
  episodeHref,
  navigate,
  normalizeEpisodeQuery,
  parseEpisodeRoute,
  positiveID,
  singleParam,
  useLocationHref,
  updateQuery,
} from "@/lib/navigation";
import PageLayout from "@/components/layout/PageLayout";
import { inlineApiErrorConfig } from "@/lib/api/client";
import {
  consumptionApi,
  getConsumptionErrorDetails,
  isQueueOrderConflict,
  requiresFocusConfirmation,
} from "@/lib/api/consumption";
import {
  CONSUMPTION_QUEUES,
  type ConsumptionErrorDetails,
  type ConsumptionItem,
  type ConsumptionQueue,
  type ConsumptionSummary,
} from "@/types/consumption";
import type { EpisodeCopilotProfileID } from "@/types/episodeCopilot";
import ConsumptionDetailPanel from "./ConsumptionDetailPanel";
import { useCompletionUndo } from "./CompletionUndoProvider";
import ConsumptionQueueColumn from "./ConsumptionQueueColumn";
import EditorialLoadingHint from "@/components/ui/EditorialLoadingHint";
import { useEditorialLoadingHint } from "@/hooks/useEditorialLoadingStage";
import FocusLimitDialog from "./FocusLimitDialog";
import {
  queueCollisionDetection,
  isNoOpQueuePlacement,
  resolveQueuePlacement,
  type QueueDragData,
  type QueuePlacementPreview,
} from "./drag";
import { QUEUE_PRESENTATION } from "./presentation";
import { TranscriptFilter } from "./TranscriptControls";
import styles from "./InboxPage.module.css";

interface QueueViewState {
  items: ConsumptionItem[];
  revision: number | null;
  hasMore: boolean;
  isLoading: boolean;
  error: string | null;
}

type QueueViewStateMap = Record<ConsumptionQueue, QueueViewState>;

interface FocusPrompt {
  item: ConsumptionItem;
  currentCount: number;
  limit: number;
  placement?: QueuePlacementPreview;
}

interface FailedAction {
  item: ConsumptionItem;
  target: ConsumptionQueue;
  acknowledgeFocusLimit: boolean;
  message?: string;
  details?: ConsumptionErrorDetails;
  placement?: QueuePlacementPreview;
  isQueueOrderConflict?: boolean;
}

function FailedActionContent({ action }: { action: FailedAction }) {
  const message =
    action.message ??
    (action.placement
      ? "这次调整没有保存，卡片已回到原位。请刷新页面后再试。"
      : "这次移动没有保存，单集仍在原队列。请刷新页面后再试。");
  const details = action.details;

  return (
    <>
      <p className={styles.queueFailureMessage}>{message}</p>
      {details && (
        <details className={styles.queueFailureDetails}>
          <summary>排障详情</summary>
          {details.status !== undefined && <div>HTTP {details.status}</div>}
          {details.code && <div>{details.code}</div>}
          <div>{details.message}</div>
        </details>
      )}
    </>
  );
}

interface ActiveQueueDrag {
  item: ConsumptionItem;
  source: ConsumptionQueue;
}

interface InboxLocateTarget {
  queue: ConsumptionQueue;
  episodeId: number;
}

interface DetailListSnapshot {
  windowX: number;
  windowY: number;
  viewportScrollLeft: number;
  viewportScrollTop: number;
}

function isSameQueuePlacement(
  left: QueuePlacementPreview | null,
  right: QueuePlacementPreview | null,
) {
  return (
    left?.queue === right?.queue &&
    left?.beforeEpisodeId === right?.beforeEpisodeId
  );
}

function makeInitialQueues(): QueueViewStateMap {
  return {
    inbox: {
      items: [],
      revision: null,
      hasMore: false,
      isLoading: true,
      error: null,
    },
    focus: {
      items: [],
      revision: null,
      hasMore: false,
      isLoading: true,
      error: null,
    },
    someday: {
      items: [],
      revision: null,
      hasMore: false,
      isLoading: true,
      error: null,
    },
    done: {
      items: [],
      revision: null,
      hasMore: false,
      isLoading: true,
      error: null,
    },
  };
}

function cloneQueues(previous: QueueViewStateMap): QueueViewStateMap {
  return {
    inbox: { ...previous.inbox, items: [...previous.inbox.items] },
    focus: { ...previous.focus, items: [...previous.focus.items] },
    someday: { ...previous.someday, items: [...previous.someday.items] },
    done: { ...previous.done, items: [...previous.done.items] },
  };
}

function replaceQueueSnapshots(
  previous: QueueViewStateMap,
  snapshots: Partial<
    Record<
      ConsumptionQueue,
      { revision: number; items: ConsumptionItem[]; has_more: boolean }
    >
  >,
): QueueViewStateMap {
  const next = cloneQueues(previous);
  for (const queue of CONSUMPTION_QUEUES) {
    const snapshot = snapshots[queue];
    const revision = previous[queue].revision;
    if (!snapshot || (revision !== null && snapshot.revision < revision)) continue;
    next[queue] = {
      ...next[queue],
      items: snapshot.items,
      revision: snapshot.revision,
      hasMore: snapshot.has_more,
      isLoading: false,
      error: null,
    };
  }
  return next;
}

function affectedQueues(
  source: ConsumptionQueue | null,
  target: ConsumptionQueue,
) {
  return source && source !== target ? [source, target] : [target];
}

function queuesForRefresh(
  ...candidates: Array<ConsumptionQueue | null | undefined>
) {
  return CONSUMPTION_QUEUES.filter((queue) => candidates.includes(queue));
}

function expectedRevisionsForPlacement(
  source: ConsumptionQueue | null,
  target: ConsumptionQueue,
  queues: QueueViewStateMap,
) {
  const revisions: Partial<Record<ConsumptionQueue, number>> = {};
  for (const queue of affectedQueues(source, target)) {
    const revision = queues[queue].revision;
    if (revision !== null) revisions[queue] = revision;
  }
  return revisions;
}

function hasExpectedRevisions(
  source: ConsumptionQueue | null,
  target: ConsumptionQueue,
  revisions: Partial<Record<ConsumptionQueue, number>>,
) {
  return affectedQueues(source, target).every(
    (queue) => typeof revisions[queue] === "number" && revisions[queue]! > 0,
  );
}

function previewQueuePlacement(
  previous: QueueViewStateMap,
  item: ConsumptionItem,
  source: ConsumptionQueue | null,
  placement: QueuePlacementPreview,
): QueueViewStateMap {
  const next = cloneQueues(previous);
  const target = placement.queue;
  const movedItem: ConsumptionItem =
    source === target
      ? item
      : {
          ...item,
          queue_state: target,
          queue_updated_at: new Date().toISOString(),
          completed_at:
            target === "done" ? new Date().toISOString() : item.completed_at,
          in_progress_at: target === "done" ? undefined : item.in_progress_at,
          attention: "",
        };

  if (source) {
    next[source] = {
      ...next[source],
      items: next[source].items.filter(
        (candidate) => candidate.episode_id !== item.episode_id,
      ),
    };
  }

  const targetItems = next[target].items.filter(
    (candidate) => candidate.episode_id !== item.episode_id,
  );
  const insertionIndex =
    target === "done"
      ? 0
      : placement.beforeEpisodeId === null
      ? targetItems.length
      : targetItems.findIndex(
          (candidate) => candidate.episode_id === placement.beforeEpisodeId,
        );
  targetItems.splice(
    insertionIndex < 0 ? targetItems.length : insertionIndex,
    0,
    movedItem,
  );
  next[target] = { ...next[target], items: targetItems };
  return next;
}

function readQueueDragData(value: unknown): QueueDragData | null {
  if (!value || typeof value !== "object") return null;
  const candidate = value as Partial<QueueDragData>;
  if (
    (candidate.kind !== "item" && candidate.kind !== "queue") ||
    !candidate.queue ||
    !CONSUMPTION_QUEUES.includes(candidate.queue)
  ) {
    return null;
  }
  if (candidate.kind === "item" && typeof candidate.episodeId !== "number") {
    return null;
  }
  return candidate as QueueDragData;
}

function updateItemAcrossQueues(
  previous: QueueViewStateMap,
  item: ConsumptionItem,
): QueueViewStateMap {
  const next = { ...previous };
  for (const queue of CONSUMPTION_QUEUES) {
    next[queue] = {
      ...previous[queue],
      items: previous[queue].items.filter(
        (candidate) => candidate.episode_id !== item.episode_id,
      ),
    };
  }
  if (item.queue_state) {
    const existingIndex = previous[item.queue_state].items.findIndex(
      (candidate) => candidate.episode_id === item.episode_id,
    );
    const targetItems = [...next[item.queue_state].items];
    targetItems.splice(existingIndex >= 0 ? existingIndex : 0, 0, item);
    next[item.queue_state] = {
      ...next[item.queue_state],
      items: targetItems,
    };
  }
  return next;
}

function adjustSummary(
  previous: ConsumptionSummary | null,
  source: ConsumptionQueue | null,
  target: ConsumptionQueue,
  direction: 1 | -1,
) {
  if (!previous || source === target) return previous;
  const counts = { ...previous.counts };
  if (source) {
    counts[source] = Math.max(0, counts[source] - direction);
  }
  counts[target] = Math.max(0, counts[target] + direction);
  return {
    ...previous,
    counts,
    focus_over_limit: counts.focus > previous.focus_limit,
  };
}

export default function InboxPageClient() {
  const href = useLocationHref();
  const route = parseEpisodeRoute(href);
  useEffect(() => { if (href.startsWith("/episodes/")) normalizeEpisodeQuery(); }, [href]);
  const returnHref = useRef("/inbox");
  const [routeError, setRouteError] = useState<string | null>(null);
  const [routeRetry, setRouteRetry] = useState(0);
  const [queues, setQueues] = useState<QueueViewStateMap>(makeInitialQueues);
  const [mobileQueue, setMobileQueue] = useState<ConsumptionQueue>("inbox");
  const [transcriptOnly, setTranscriptOnly] = useState(false);
  const [summary, setSummary] = useState<ConsumptionSummary | null>(null);
  const [summaryError, setSummaryError] = useState<string | null>(null);
  const {
    busyEpisodes,
    isEpisodeBusy,
    beginQueueAction,
    finishQueueAction,
    recordQueueChange,
    subscribe: subscribeToUndo,
  } = useCompletionUndo();
  const [detailItem, setDetailItem] = useState<ConsumptionItem | null>(null);
  // The choice belongs to this page session, not to a detail panel instance;
  // closing one episode and opening another must not silently reset it.
  const [selectedCopilotProfileID, setSelectedCopilotProfileID] =
    useState<EpisodeCopilotProfileID | null>(null);
  // A confirmed unavailable tier stays blocked for this Inbox page session;
  // the state naturally resets when the page is refreshed.
  const [rejectedCopilotProfileIDs, setRejectedCopilotProfileIDs] = useState<
    ReadonlySet<EpisodeCopilotProfileID>
  >(() => new Set());
  const rememberRejectedCopilotProfile = useCallback(
    (profileID: EpisodeCopilotProfileID) => {
      setRejectedCopilotProfileIDs((current) => {
        if (current.has(profileID)) return current;
        return new Set([...current, profileID]);
      });
    },
    [],
  );
  const [focusPrompt, setFocusPrompt] = useState<FocusPrompt | null>(null);
  const [failedAction, setFailedAction] = useState<FailedAction | null>(null);
  const [announcement, setAnnouncement] = useState("");
  const [dragEnabled, setDragEnabled] = useState(false);
  const [activeDrag, setActiveDrag] = useState<ActiveQueueDrag | null>(null);
  const [dragPreview, setDragPreview] = useState<QueuePlacementPreview | null>(
    null,
  );
  const [locateTarget, setLocateTarget] = useState<InboxLocateTarget | null>(
    null,
  );
  const queuesRef = useRef(queues);
  const updateQueues = useCallback((update: (current: QueueViewStateMap) => QueueViewStateMap) => {
    const next = update(queuesRef.current);
    queuesRef.current = next;
    setQueues(next);
    return next;
  }, []);
  const summaryRef = useRef(summary);
  const dragSnapshotRef = useRef<QueueViewStateMap | null>(null);
  const queueRequestVersion = useRef<Record<ConsumptionQueue, number>>({
    inbox: 0,
    focus: 0,
    someday: 0,
    done: 0,
  });
  const summaryRequestVersion = useRef(0);
  const detailTriggerRef = useRef<HTMLButtonElement | null>(null);
  const boardViewportRef = useRef<HTMLElement | null>(null);
  const detailListSnapshotRef = useRef<DetailListSnapshot | null>(null);
  const locatedEpisodeRef = useRef<number | null>(null);

  useEffect(() => {
    const location = new URL(href || "/inbox", "http://navigation.local");
    if (location.pathname !== "/inbox") return;
    const queue = singleParam(location.searchParams, "queue");
    setMobileQueue(CONSUMPTION_QUEUES.find((candidate) => candidate === queue) ?? "inbox");
    setTranscriptOnly(singleParam(location.searchParams, "transcript") === "1");
  }, [href]);

  // On tablets several columns share a horizontally scrollable board.
  const revealQueue = useCallback((queue: ConsumptionQueue, showHeading = false) => {
    const viewport = boardViewportRef.current;
    const column = viewport?.querySelector<HTMLElement>(`[data-queue="${queue}"]`);
    if (!viewport || !column || viewport.scrollWidth <= viewport.clientWidth) return;
    const panel = column.getBoundingClientRect();
    const board = viewport.getBoundingClientRect();
    if (panel.left < board.left || panel.right > board.right) {
      viewport.scrollLeft += panel.left - board.left;
    }
    if (showHeading) {
      const tabs = document.getElementById(`queue-tab-${queue}`)?.closest("nav");
      const tabsBottom = tabs?.getBoundingClientRect().bottom ?? 0;
      if (board.top < tabsBottom) window.scrollBy(0, board.top - tabsBottom);
    }
  }, []);

  useEffect(() => { revealQueue(mobileQueue); }, [mobileQueue, revealQueue]);

  useEffect(() => {
    const viewport = boardViewportRef.current;
    if (!viewport || activeDrag) return;
    const syncVisibleQueue = () => {
      if (viewport.scrollWidth <= viewport.clientWidth) return;
      const board = viewport.getBoundingClientRect();
      const visible = CONSUMPTION_QUEUES.filter(queue => {
        const panel = viewport.querySelector(`[data-queue="${queue}"]`)?.getBoundingClientRect();
        return panel && panel.left >= board.left - 1 && panel.right <= board.right + 1;
      });
      if (!visible.length || visible.includes(mobileQueue)) return;
      const queue = viewport.scrollLeft < 1 ? visible[0] : visible[visible.length - 1];
      updateQuery({ queue, episode: null }, true);
    };
    viewport.addEventListener("scrollend", syncVisibleQueue);
    return () => viewport.removeEventListener("scrollend", syncVisibleQueue);
  }, [activeDrag, mobileQueue]);

  const selectMobileQueue = (queue: ConsumptionQueue) => {
    setMobileQueue(queue);
    updateQuery({ queue, episode: null }, true);
    revealQueue(queue, true);
  };

  useEffect(() => {
    summaryRef.current = summary;
  }, [summary]);

  useEffect(() => {
    if (typeof window === "undefined" || !window.matchMedia) return;
    const media = window.matchMedia(
      "(min-width: 900px) and (orientation: landscape)",
    );
    const updateDragEnabled = () => setDragEnabled(media.matches);
    updateDragEnabled();
    if (media.addEventListener) {
      media.addEventListener("change", updateDragEnabled);
      return () => media.removeEventListener("change", updateDragEnabled);
    }
    media.addListener(updateDragEnabled);
    return () => media.removeListener(updateDragEnabled);
  }, []);

  useEffect(() => {
    const params = new URLSearchParams(window.location.search);
    const id = positiveID(singleParam(params, "episode"));
    if (id && singleParam(params, "detail") === "1") {
      navigate(episodeHref(id, { from: "inbox" }), { replace: true });
      return;
    }
    const queue = singleParam(params, "queue");
    if (id && (queue === "inbox" || queue === "focus" || queue === "someday"))
      setLocateTarget({ queue, episodeId: id });
  }, []);

  const restoreDetailListSnapshot = useCallback(() => {
    const snapshot = detailListSnapshotRef.current;
    detailListSnapshotRef.current = null;
    if (!snapshot) return;
    window.requestAnimationFrame(() => {
      const viewport = boardViewportRef.current;
      if (viewport) {
        viewport.scrollLeft = snapshot.viewportScrollLeft;
        viewport.scrollTop = snapshot.viewportScrollTop;
      }
      if (
        window.scrollX !== snapshot.windowX ||
        window.scrollY !== snapshot.windowY
      ) {
        window.scrollTo(snapshot.windowX, snapshot.windowY);
      }
    });
  }, []);

  useEffect(() => {
    if (!href) return;
    setRouteError(null);
    if (!route.id) {
      restoreDetailListSnapshot();
      setDetailItem(null);
      if (detailItem) {
        const episodeId = detailItem.episode_id;
        window.requestAnimationFrame(() => {
          const originalTrigger = detailTriggerRef.current;
          const trigger = originalTrigger?.isConnected
            ? originalTrigger
            : boardViewportRef.current?.querySelector<HTMLButtonElement>(
                `[data-episode-id="${episodeId}"] button[aria-label^="打开 "]`,
              );
          (trigger ?? boardViewportRef.current)?.focus({ preventScroll: true });
        });
      }
      return;
    }
    let active = true;
    void consumptionApi
      .getItem(route.id)
      .then((item) => {
        if (active) setDetailItem(item);
      })
      .catch((error: unknown) => {
        if (active) {
          setRouteError(
            getConsumptionErrorDetails(error).status === 404
              ? "该单集不存在。"
              : "单集读取失败，请重试。",
          );
        }
      });
    return () => {
      active = false;
    };
    // A query navigation must not reload the object or discard its editor.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [route.id, routeRetry]);

  useEffect(() => {
    if (!locateTarget || mobileQueue !== locateTarget.queue || locatedEpisodeRef.current === locateTarget.episodeId) {
      return;
    }
    const queueState = queues[locateTarget.queue];
    if (queueState.isLoading || queueState.error) return;
    const item = queueState.items.find(
      (candidate) => candidate.episode_id === locateTarget.episodeId,
    );
    if (!item) {
      locatedEpisodeRef.current = locateTarget.episodeId;
      setAnnouncement("该单集已不在原行动队列；当前工作台已刷新。");
      return;
    }
    if (transcriptOnly && !item.has_transcript) {
      updateQuery({ transcript: null }, true);
      return;
    }
    const card = document.querySelector<HTMLElement>(
      `[data-episode-id="${locateTarget.episodeId}"]`,
    );
    const trigger = card?.querySelector<HTMLButtonElement>(
      'button[aria-label^="打开 "]',
    );
    if (!card || !trigger) return;
    locatedEpisodeRef.current = locateTarget.episodeId;
    card.scrollIntoView({
      behavior: "auto",
      block: "center",
      inline: "center",
    });
    trigger.focus({ preventScroll: true });
    if (new URLSearchParams(window.location.search).get("detail") === "1") {
      detailTriggerRef.current = trigger;
      setDetailItem(item);
    }
    setAnnouncement(
      `已定位《${item.episode_title}》到 ${locateTarget.queue} 队列。`,
    );
  }, [locateTarget, queues, mobileQueue, transcriptOnly]);

  const sensors = useSensors(
    useSensor(MouseSensor, { activationConstraint: { distance: 6 } }),
    useSensor(TouchSensor, {
      activationConstraint: { delay: 250, tolerance: 5 },
    }),
  );

  const loadSummary = useCallback(async () => {
    const requestVersion = ++summaryRequestVersion.current;
    setSummaryError(null);
    try {
      const nextSummary = await consumptionApi.getSummary();
      if (requestVersion !== summaryRequestVersion.current) return;
      setSummary(nextSummary);
    } catch (error) {
      if (requestVersion !== summaryRequestVersion.current) return;
      setSummaryError(getConsumptionErrorDetails(error).message);
    }
  }, []);

  const loadQueue = useCallback(async (queue: ConsumptionQueue) => {
    const requestVersion = ++queueRequestVersion.current[queue];
    const summaryVersion = summaryRequestVersion.current;
    updateQueues((previous) => ({
      ...previous,
      [queue]: {
        ...previous[queue],
        isLoading: true,
        error: null,
      },
    }));
    try {
      const payload = await consumptionApi.listQueue(queue);
      if (requestVersion !== queueRequestVersion.current[queue]) return;
      const currentRevision = queuesRef.current[queue].revision;
      if (currentRevision !== null && payload.revision < currentRevision) return;
      if (queue === "focus" && summaryVersion === summaryRequestVersion.current) {
        if (payload.summary) {
          setSummary(payload.summary);
          setSummaryError(null);
        } else {
          void loadSummary();
        }
      }
      updateQueues((previous) => ({
        ...previous,
        [queue]: {
          items: payload.items,
          revision: payload.revision,
          hasMore: payload.has_more,
          isLoading: false,
          error: null,
        },
      }));
    } catch (error) {
      if (requestVersion !== queueRequestVersion.current[queue]) return;
      if (queue === "focus" && summaryVersion === summaryRequestVersion.current) {
        void loadSummary();
      }
      updateQueues((previous) => ({
        ...previous,
        [queue]: {
          ...previous[queue],
          isLoading: false,
          error: getConsumptionErrorDetails(error).message,
        },
      }));
    }
  }, [loadSummary, updateQueues]);

  useEffect(() => {
    // Transcription can finish while the episode is open without changing queue order.
    if (!route.id && detailItem?.queue_state) {
      void loadQueue(detailItem.queue_state);
    }
  }, [route.id, detailItem?.queue_state, loadQueue]);

  useEffect(() => {
    for (const queue of CONSUMPTION_QUEUES) {
      void loadQueue(queue);
    }
  }, [loadQueue]);

  const reconcileItem = useCallback((item: ConsumptionItem) => {
    updateQueues((previous) => updateItemAcrossQueues(previous, item));
    setDetailItem((previous) =>
      previous?.episode_id === item.episode_id ? item : previous,
    );
  }, [updateQueues]);

  const performMove = useCallback(
    async (
      item: ConsumptionItem,
      target: ConsumptionQueue,
      acknowledgeFocusLimit = false,
    ): Promise<ConsumptionItem | undefined> => {
      if (isEpisodeBusy(item.episode_id)) return undefined;

      const source = item.queue_state;
      const currentSummary = summaryRef.current;
      const focusLimit = currentSummary?.focus_limit ?? 7;
      const focusCount =
        currentSummary?.counts.focus ?? queuesRef.current.focus.items.length;

      if (
        target === "focus" &&
        source !== "focus" &&
        !acknowledgeFocusLimit &&
        focusCount >= focusLimit
      ) {
        setFocusPrompt({
          item,
          currentCount: focusCount,
          limit: focusLimit,
        });
        return undefined;
      }

      beginQueueAction(item.episode_id);
      setFailedAction(null);

      const optimistic: ConsumptionItem = {
        ...item,
        queue_state: target,
        queue_updated_at: new Date().toISOString(),
        completed_at:
          target === "done" ? new Date().toISOString() : item.completed_at,
        in_progress_at: target === "done" ? undefined : item.in_progress_at,
        attention: "",
      };
      updateQueues((previous) => updateItemAcrossQueues(previous, optimistic));
      setDetailItem((previous) =>
        previous?.episode_id === item.episode_id ? optimistic : previous,
      );
      setSummary((previous) => adjustSummary(previous, source, target, 1));

      try {
        const canonical = await consumptionApi.setQueue(
          item.episode_id,
          target,
          { acknowledgeFocusLimit, ...inlineApiErrorConfig },
        );
        const canonicalItem = { ...canonical, completion_undo: undefined };
        reconcileItem(canonicalItem);
        recordQueueChange(canonical, canonical.completion_undo);
        setAnnouncement(
          `${item.episode_title} ${target === "done" ? "已完成" : `已移至 ${target}`}。`,
        );
        void loadSummary();
        const queuesToReload = new Set<ConsumptionQueue>([target]);
        if (source) queuesToReload.add(source);
        void Promise.allSettled(
          Array.from(queuesToReload).map((queue) => loadQueue(queue)),
        );
        return canonicalItem;
      } catch (error) {
        updateQueues((previous) => updateItemAcrossQueues(previous, item));
        setDetailItem((previous) =>
          previous?.episode_id === item.episode_id ? item : previous,
        );
        setSummary((previous) => adjustSummary(previous, source, target, -1));

        const details = getConsumptionErrorDetails(error);
        if (target === "focus" && requiresFocusConfirmation(error)) {
          setFocusPrompt({
            item,
            currentCount: details.currentCount ?? focusCount,
            limit: details.focusLimit ?? focusLimit,
          });
        } else {
          setFailedAction({
            item,
            target,
            acknowledgeFocusLimit,
            details,
          });
        }

        const queuesToReload = new Set<ConsumptionQueue>([target]);
        if (source) queuesToReload.add(source);
        void Promise.allSettled([
          ...Array.from(queuesToReload).map((queue) => loadQueue(queue)),
          loadSummary(),
        ]);
        return undefined;
      } finally {
        finishQueueAction(item.episode_id);
      }
    },
    [beginQueueAction, finishQueueAction, isEpisodeBusy, loadQueue, loadSummary, reconcileItem, recordQueueChange, updateQueues],
  );

  const requestMove = useCallback(
    (item: ConsumptionItem, target: ConsumptionQueue) =>
      performMove(item, target),
    [performMove],
  );

  const performPlacement = useCallback(
    async (
      item: ConsumptionItem,
      source: ConsumptionQueue | null,
      placement: QueuePlacementPreview,
      rollback: QueueViewStateMap,
      expectedRevisions: Partial<Record<ConsumptionQueue, number>>,
      acknowledgeFocusLimit = false,
    ) => {
      if (isEpisodeBusy(item.episode_id)) return;
      const target = placement.queue;
      if (!hasExpectedRevisions(source, target, expectedRevisions)) {
        setFailedAction({
          item,
          target,
          acknowledgeFocusLimit,
          placement,
          message: "队列正在刷新，请重新拖放。",
        });
        return;
      }

      const currentSummary = summaryRef.current;
      const focusLimit = currentSummary?.focus_limit ?? 7;
      const focusCount =
        currentSummary?.counts.focus ?? queuesRef.current.focus.items.length;
      if (
        target === "focus" &&
        source !== "focus" &&
        !acknowledgeFocusLimit &&
        focusCount >= focusLimit
      ) {
        setFocusPrompt({
          item,
          currentCount: focusCount,
          limit: focusLimit,
          placement,
        });
        return;
      }

      beginQueueAction(item.episode_id);
      setFailedAction(null);

      const optimistic = updateQueues((previous) =>
        previewQueuePlacement(previous, item, source, placement),
      );
      const optimisticItem = optimistic[target].items.find(
        (candidate) => candidate.episode_id === item.episode_id,
      );
      if (optimisticItem) {
        setDetailItem((previous) =>
          previous?.episode_id === item.episode_id ? optimisticItem : previous,
        );
      }
      setSummary((previous) => adjustSummary(previous, source, target, 1));

      try {
        const result = await consumptionApi.placeQueue(item.episode_id, {
          queue_state: target,
          before_episode_id: placement.beforeEpisodeId,
          expected_revisions: expectedRevisions,
          acknowledge_focus_limit: acknowledgeFocusLimit,
        });
        updateQueues((previous) => replaceQueueSnapshots(previous, result.queues));
        let canonicalItem: ConsumptionItem | undefined;
        for (const snapshot of Object.values(result.queues)) {
          canonicalItem = snapshot?.items.find(
            (candidate) => candidate.episode_id === item.episode_id,
          );
          if (canonicalItem) break;
        }
        if (canonicalItem) {
          setDetailItem((previous) =>
            previous?.episode_id === item.episode_id ? canonicalItem : previous,
          );
        }
        recordQueueChange(item, result.completion_undo);
        setAnnouncement(
          `${item.episode_title} ${
            target === "done"
              ? "已完成"
              : source === target
                ? "已调整顺序"
                : `已移至 ${target}`
          }。`,
        );
        void loadSummary();
      } catch (error) {
        const restored = updateQueues((previous) =>
          target === "done" ? updateItemAcrossQueues(previous, item) : cloneQueues(rollback),
        );
        const restoredItem = (
          source ? restored[source] : restored[target]
        ).items.find((candidate) => candidate.episode_id === item.episode_id);
        if (restoredItem) {
          setDetailItem((previous) =>
            previous?.episode_id === item.episode_id ? restoredItem : previous,
          );
        }
        setSummary((previous) => adjustSummary(previous, source, target, -1));

        const details = getConsumptionErrorDetails(error);
        const queueOrderConflict = isQueueOrderConflict(error);
        if (target === "focus" && requiresFocusConfirmation(error)) {
          setFocusPrompt({
            item,
            currentCount: details.currentCount ?? focusCount,
            limit: details.focusLimit ?? focusLimit,
            placement,
          });
        } else if (queueOrderConflict) {
          setFailedAction({
            item,
            target,
            acknowledgeFocusLimit,
            placement,
            isQueueOrderConflict: true,
            message: "队列顺序已在另一设备修改，请重新拖放。",
            details,
          });
        } else {
          setFailedAction({
            item,
            target,
            acknowledgeFocusLimit,
            placement,
            details,
          });
        }

        const queuesToRefresh = queueOrderConflict
          ? CONSUMPTION_QUEUES
          : affectedQueues(source, target);
        void Promise.allSettled([
          ...queuesToRefresh.map((queue) => loadQueue(queue)),
          loadSummary(),
        ]);
      } finally {
        finishQueueAction(item.episode_id);
      }
    },
    [beginQueueAction, finishQueueAction, isEpisodeBusy, loadQueue, loadSummary, recordQueueChange, updateQueues],
  );

  const retryPlacement = useCallback(
    (action: FailedAction) => {
      if (!action.placement) return;
      const rollback = cloneQueues(queuesRef.current);
      let currentItem: ConsumptionItem | undefined;
      for (const queue of CONSUMPTION_QUEUES) {
        currentItem = rollback[queue].items.find(
          (candidate) => candidate.episode_id === action.item.episode_id,
        );
        if (currentItem) break;
      }
      const item = currentItem ?? action.item;
      const source = item.queue_state;
      const expectedRevisions = expectedRevisionsForPlacement(
        source,
        action.placement.queue,
        rollback,
      );
      void performPlacement(
        item,
        source,
        action.placement,
        rollback,
        expectedRevisions,
        action.acknowledgeFocusLimit,
      );
    },
    [performPlacement],
  );

  const retryFailedAction = useCallback(
    (action: FailedAction) => {
      setFailedAction(null);
      if (action.placement) {
        retryPlacement(action);
        return;
      }
      void performMove(
        action.item,
        action.target,
        action.acknowledgeFocusLimit,
      );
    },
    [performMove, retryPlacement],
  );

  const confirmFocusPlacement = useCallback(
    async (prompt: FocusPrompt) => {
      if (!prompt.placement) {
        await performMove(prompt.item, "focus", true);
        return;
      }

      const target = prompt.placement.queue;
      const source = prompt.item.queue_state;
      try {
        const latestItem = await consumptionApi.getItem(prompt.item.episode_id);
        const queueStates = queuesForRefresh(
          source,
          latestItem.queue_state,
          target,
        );
        for (const queue of queueStates) {
          queueRequestVersion.current[queue] += 1;
        }
        const payloads = await Promise.all(
          queueStates.map(
            async (queue) =>
              [queue, await consumptionApi.listQueue(queue)] as const,
          ),
        );
        const snapshots: Partial<
          Record<
            ConsumptionQueue,
            { revision: number; items: ConsumptionItem[]; has_more: boolean }
          >
        > = {};
        for (const [queue, payload] of payloads) snapshots[queue] = payload;
        const freshQueues = updateQueues((previous) => replaceQueueSnapshots(previous, snapshots));

        if (!source || latestItem.queue_state !== source) {
          setFailedAction({
            item: prompt.item,
            target,
            acknowledgeFocusLimit: true,
            placement: prompt.placement,
            isQueueOrderConflict: true,
            message: "队列顺序已在另一设备修改，请重新拖放。",
          });
          void Promise.allSettled([
            ...CONSUMPTION_QUEUES.map((queue) => loadQueue(queue)),
            loadSummary(),
          ]);
          return;
        }

        const listedItem = freshQueues[source].items.find(
          (candidate) => candidate.episode_id === latestItem.episode_id,
        );
        if (!listedItem) {
          setFailedAction({
            item: prompt.item,
            target,
            acknowledgeFocusLimit: true,
            placement: prompt.placement,
            isQueueOrderConflict: true,
            message: "队列顺序已在另一设备修改，请重新拖放。",
          });
          void Promise.allSettled([
            ...CONSUMPTION_QUEUES.map((queue) => loadQueue(queue)),
            loadSummary(),
          ]);
          return;
        }

        await performPlacement(
          listedItem,
          source,
          prompt.placement,
          freshQueues,
          expectedRevisionsForPlacement(source, target, freshQueues),
          true,
        );
      } catch (error) {
        const details = getConsumptionErrorDetails(error);
        setFailedAction({
          item: prompt.item,
          target,
          acknowledgeFocusLimit: true,
          placement: prompt.placement,
          details,
        });
        void Promise.allSettled([
          ...affectedQueues(prompt.item.queue_state, target).map((queue) =>
            loadQueue(queue),
          ),
          loadSummary(),
        ]);
      }
    },
    [loadQueue, loadSummary, performMove, performPlacement, updateQueues],
  );

  useEffect(() => subscribeToUndo(async ({ episodeId, result, restoredItem }) => {
    if (result) {
      updateQueues((previous) => replaceQueueSnapshots(previous, result.queues));
      void loadSummary();
    } else {
      void Promise.allSettled([
        ...CONSUMPTION_QUEUES.map((queue) => loadQueue(queue)),
        loadSummary(),
      ]);
    }

    if (route.id !== episodeId) return;
    const item = restoredItem ?? await consumptionApi.getItem(episodeId).catch(() => undefined);
    if (item) {
      setDetailItem((previous) =>
        previous?.episode_id === episodeId ? item : previous,
      );
    }
  }), [loadQueue, loadSummary, route.id, subscribeToUndo, updateQueues]);

  const resolvePlacementFromDragEvent = useCallback(
    (
      event: DragMoveEvent | DragOverEvent | DragEndEvent,
      view: QueueViewStateMap,
    ) => {
      if (!event.over) return null;
      const activeData = readQueueDragData(event.active.data.current);
      const overData = readQueueDragData(event.over.data.current);
      if (activeData?.kind !== "item" || !overData) return null;

      const overEpisodeId =
        overData.kind === "item" ? (overData.episodeId ?? null) : null;
      const translated = event.active.rect.current.translated;
      const initial = event.active.rect.current.initial;
      const activeCenter = translated
        ? translated.top + translated.height / 2
        : initial
          ? initial.top + initial.height / 2 + event.delta.y
          : event.over.rect.top;
      return resolveQueuePlacement({
        sourceQueue: activeData.queue,
        targetQueue: overData.queue,
        activeEpisodeId: activeData.episodeId,
        targetItems: view[overData.queue].items,
        overEpisodeId,
        placeAfter:
          overEpisodeId !== null &&
          activeCenter > event.over.rect.top + event.over.rect.height / 2,
      });
    },
    [],
  );

  const handleDragStart = useCallback((event: DragStartEvent) => {
    const activeData = readQueueDragData(event.active.data.current);
    if (activeData?.kind !== "item") return;
    if (isEpisodeBusy(activeData.episodeId)) return;
    const snapshot = cloneQueues(queuesRef.current);
    const item = snapshot[activeData.queue].items.find(
      (candidate) => candidate.episode_id === activeData.episodeId,
    );
    if (!item) return;
    dragSnapshotRef.current = snapshot;
    setFailedAction(null);
    setActiveDrag({ item, source: activeData.queue });
    setDragPreview(null);
  }, [isEpisodeBusy]);

  const handleDragMove = useCallback(
    (event: DragMoveEvent | DragOverEvent) => {
      const next = resolvePlacementFromDragEvent(event, queuesRef.current);
      setDragPreview((current) =>
        isSameQueuePlacement(current, next) ? current : next,
      );
    },
    [resolvePlacementFromDragEvent],
  );

  const handleDragEnd = useCallback(
    (event: DragEndEvent) => {
      const snapshot = dragSnapshotRef.current;
      const activeData = readQueueDragData(event.active.data.current);
      const placement = snapshot
        ? resolvePlacementFromDragEvent(event, snapshot)
        : null;
      dragSnapshotRef.current = null;
      setActiveDrag(null);
      setDragPreview(null);
      if (activeData?.kind !== "item" || !snapshot || !placement) return;

      const sourceItems = snapshot[activeData.queue].items;
      const item = sourceItems.find(
        (candidate) => candidate.episode_id === activeData.episodeId,
      );
      if (!item) return;
      if (
        isNoOpQueuePlacement(
          activeData.queue,
          placement.queue,
          sourceItems,
          item.episode_id,
          placement.beforeEpisodeId,
        )
      ) {
        return;
      }
      void performPlacement(
        item,
        activeData.queue,
        placement,
        snapshot,
        expectedRevisionsForPlacement(
          activeData.queue,
          placement.queue,
          snapshot,
        ),
      );
    },
    [performPlacement, resolvePlacementFromDragEvent],
  );

  const handleDragCancel = useCallback((_event: DragCancelEvent) => {
    dragSnapshotRef.current = null;
    setActiveDrag(null);
    setDragPreview(null);
  }, []);

  const openDetail = (item: ConsumptionItem, trigger: HTMLButtonElement) => {
    const openingFromList = !route.id;
    const viewport = boardViewportRef.current;
    const listSnapshot = {
      windowX: window.scrollX,
      windowY: window.scrollY,
      viewportScrollLeft: viewport?.scrollLeft ?? 0,
      viewportScrollTop: viewport?.scrollTop ?? 0,
    };
    if (openingFromList) {
      returnHref.current = window.location.pathname + window.location.search;
      rememberEpisodeOrigin(item.episode_id, trigger.id);
    }
    const params: Record<string, string> = { from: "inbox" };
    if (transcriptOnly && item.has_transcript) params.tab = "transcript";
    if (!navigate(episodeHref(item.episode_id, params))) return;
    if (openingFromList) detailListSnapshotRef.current = listSnapshot;
    attachEpisodeOrigin(item.episode_id);
    detailTriggerRef.current = trigger;
    setDetailItem(item);
  };

  const openSourceEpisode = useCallback(
    (episodeId: number) => {
      if (detailItem?.episode_id !== episodeId)
        navigate(episodeHref(episodeId, { from: "inbox", tab: "transcript" }));
    },
    [detailItem?.episode_id],
  );

  const closeDetail = () => {
    closeTo(returnHref.current);
  };

  const focusLimit = summary?.focus_limit ?? 7;
  const focusCount = summary?.counts.focus ?? queues.focus.items.length;
  const isFocusOverLimit = summary?.focus_over_limit ?? focusCount > focusLimit;
  const detailFailedAction =
    detailItem && failedAction?.item.episode_id === detailItem.episode_id
      ? failedAction
      : null;
  const queueViews = useMemo(() =>
    CONSUMPTION_QUEUES.map((queue) => {
      const state = queues[queue];
      const transcribed = state.items.filter((item) => item.has_transcript);
      const items = transcriptOnly ? transcribed : state.items;
      // #714：首批读取期间数量未知——显示「—」而不是把空列表当成 0；
      // 已有数据或总数同步后沿用原口径（总数优先，退回已加载条数）。
      const countKnown = state.items.length > 0 || state.revision !== null ||
        (queue !== "done" && !transcriptOnly && summary != null);
      const count = countKnown
        ? (transcriptOnly || queue === "done"
          ? items.length
          : (summary?.counts[queue] ?? items.length))
        : null;
      return { queue, state, items, count, transcribedCount: transcribed.length };
    }), [queues, summary, transcriptOnly]);
  const anyQueueLoading = CONSUMPTION_QUEUES.some(
    (queue) => queues[queue].isLoading && queues[queue].items.length === 0 && !queues[queue].error,
  );
  const transcribedCount = queueViews.every(({ state }) => state.revision !== null && !state.error)
    ? queueViews.reduce((total, view) => total + view.transcribedCount, 0)
    : null;
  // Filtering hides ordering anchors. Move menus remain available.
  const canReorder = dragEnabled && !transcriptOnly;
  const otherMatches = queueViews.find(view => !view.state.error && view.transcribedCount > 0);
  const historyParams = new URLSearchParams();
  if (mobileQueue !== "inbox") historyParams.set("fromQueue", mobileQueue);
  if (transcriptOnly) {
    historyParams.set("transcript", "1");
    historyParams.set("fromTranscript", "1");
  }
  const historyHref = historyParams.size ? `/inbox/history?${historyParams}` : "/inbox/history";
  const board = (
    <div className={styles.board} data-active-queue={mobileQueue}>
      {queueViews.map(({ queue, state, items, count }) => (
        <ConsumptionQueueColumn
          key={queue}
          queue={queue}
          items={items}
          count={count}
          transcriptOnly={transcriptOnly}
          historyHref={historyHref}
          emptyAction={transcriptOnly && items.length === 0 && otherMatches && (
            <button
              type="button"
              className={styles.emptyQueueJump}
              onClick={() => {
                selectMobileQueue(otherMatches.queue);
                document.getElementById(`queue-tab-${otherMatches.queue}`)?.focus({ preventScroll: true });
              }}
            >
              查看 {QUEUE_PRESENTATION[otherMatches.queue].label} 的 {otherMatches.transcribedCount} 集
            </button>
          )}
          hasMore={state.hasMore}
          isLoading={state.isLoading}
          error={state.error}
          focusLimit={focusLimit}
          isFocusOverLimit={isFocusOverLimit}
          busyEpisodes={busyEpisodes}
          onRetry={() => void loadQueue(queue)}
          onOpen={openDetail}
          onMove={requestMove}
          dragEnabled={canReorder}
          dragPreview={dragPreview}
        />
      ))}
    </div>
  );

  return (
    <PageLayout
      toolbar={false}
      maxWidth={false}
      rootClassName={styles.shell}
      className={styles.layout}
    >
      <main className={styles.page} hidden={Boolean(route.id)}>
        <h1 className={styles.srOnly}>Inbox</h1>
        <div className={styles.transcriptFilters}>
          <TranscriptFilter
            value={transcriptOnly ? "1" : null}
            transcribedCount={transcribedCount}
            disabled={activeDrag !== null}
            onChange={transcript => updateQuery({ transcript }, true)}
          />
          <InboxQueueLoadingHint waiting={anyQueueLoading} />
        </div>
        <nav className={styles.mobileQueueNav} aria-label="行动队列切换">
          {queueViews.map(({ queue, count }) => (
            <button
              key={queue}
              id={`queue-tab-${queue}`}
              type="button"
              aria-pressed={mobileQueue === queue}
              aria-controls={`queue-panel-${queue}`}
              onClick={() => selectMobileQueue(queue)}
            >
              <span>{QUEUE_PRESENTATION[queue].label}</span>
              <small>{count == null ? "—" : count}</small>
            </button>
          ))}
        </nav>

        {summaryError && (
          <div className={styles.summaryError} role="alert">
            <IconAlertTriangle size={18} stroke={1.8} aria-hidden="true" />
            <span>总数暂未同步；各队列仍可独立使用。</span>
            <button
              type="button"
              className={styles.iconButton}
              onClick={() => void loadSummary()}
              aria-label="重试加载队列总数"
              title="重试"
            >
              <IconRefresh size={18} stroke={1.8} aria-hidden="true" />
            </button>
          </div>
        )}

        {failedAction && failedAction !== detailFailedAction && (
          <div className={styles.actionError} role="alert">
            <IconAlertTriangle size={18} stroke={1.8} aria-hidden="true" />
            <div className={styles.queueFailureContent}>
              <FailedActionContent action={failedAction} />
            </div>
            {!failedAction.isQueueOrderConflict && (
              <button
                type="button"
                className={styles.iconButton}
                onClick={() => retryFailedAction(failedAction)}
                aria-label={`重试移动 ${failedAction.item.episode_title}`}
                title="重试移动"
              >
                <IconRefresh size={18} stroke={1.8} aria-hidden="true" />
              </button>
            )}
          </div>
        )}

        <section
          ref={boardViewportRef}
          className={styles.boardViewport}
          aria-label="行动工作台"
          tabIndex={0}
        >
          {dragEnabled ? (
            <DndContext
              sensors={sensors}
              collisionDetection={queueCollisionDetection}
              onDragStart={handleDragStart}
              onDragMove={handleDragMove}
              onDragOver={handleDragMove}
              onDragEnd={handleDragEnd}
              onDragCancel={handleDragCancel}
            >
              {board}
              <DragOverlay>
                {activeDrag && (
                  <div className={styles.dragOverlay} aria-hidden="true">
                    <span>{activeDrag.item.podcast_title}</span>
                    <strong data-editorial-display-text="true">
                      {activeDrag.item.episode_title}
                    </strong>
                  </div>
                )}
              </DragOverlay>
            </DndContext>
          ) : (
            board
          )}
        </section>

        <footer className={styles.pageFooter}>
          <p>
            <span>
              <IconArrowRight size={14} stroke={1.8} aria-hidden="true" />
              打开原节目只记录“进行中”
            </span>
            <span className={styles.pageFooterDivider} aria-hidden="true">
              ·
            </span>
            <span>
              <IconCircleCheck size={14} stroke={1.8} aria-hidden="true" />
              最近完成只来自手动确认
            </span>
          </p>
        </footer>

        <p className={styles.srOnly} aria-live="polite">
          {announcement}
        </p>
      </main>

      {route.id && routeError && detailItem?.episode_id !== route.id && (
        <main className={styles.episodePage}>
          <div role="alert">
            <p>{routeError}</p>
            <button onClick={() => setRouteRetry((value) => value + 1)}>
              重试
            </button>
            <button onClick={closeDetail}>返回列表</button>
          </div>
        </main>
      )}
      {route.id &&
        detailItem?.episode_id !== route.id &&
        !routeError && (
          <main className={styles.episodePage}>
            <p role="status">正在读取单集…</p>
          </main>
        )}
      {detailItem && detailItem.episode_id === route.id && (
        <ConsumptionDetailPanel
          item={detailItem}
          routeState={route}
          readFailure={routeError ?? undefined}
          onRetryRead={() => setRouteRetry((value) => value + 1)}
          isQueueBusy={busyEpisodes.has(detailItem.episode_id)}
          queueMoveFailure={
            detailFailedAction
              ? <FailedActionContent action={detailFailedAction} />
              : undefined
          }
          onClose={closeDetail}
          onItemChange={reconcileItem}
          onMove={requestMove}
          onRetryQueueMove={
            detailFailedAction && !detailFailedAction.isQueueOrderConflict
              ? () => retryFailedAction(detailFailedAction)
              : undefined
          }
          selectedCopilotProfileID={selectedCopilotProfileID}
          onSelectedCopilotProfileIDChange={setSelectedCopilotProfileID}
          rejectedCopilotProfileIDs={rejectedCopilotProfileIDs}
          onRejectedCopilotProfileID={rememberRejectedCopilotProfile}
          onOpenSourceEpisode={openSourceEpisode}
        />
      )}

      {focusPrompt && (
        <FocusLimitDialog
          item={focusPrompt.item}
          currentCount={focusPrompt.currentCount}
          limit={focusPrompt.limit}
          isSaving={busyEpisodes.has(focusPrompt.item.episode_id)}
          onCancel={() => setFocusPrompt(null)}
          onConfirm={() => {
            const prompt = focusPrompt;
            setFocusPrompt(null);
            void confirmFocusPlacement(prompt);
          }}
        />
      )}
    </PageLayout>
  );
}


// #714：全页唯一的队列加载说明（约 1s 后出现）。作为独立叶子组件，
// 提示自身的状态翻转只重渲染该节点，不影响页面其余部分（包括打开
// 中的单集工作台与音频播放器）的重渲染时序。
function InboxQueueLoadingHint({ waiting }: { waiting: boolean }) {
  const ready = useEditorialLoadingHint(waiting);
  if (!waiting || !ready) return null;
  return (
    <span className={styles.queueGlobalHint} role="status">
      <EditorialLoadingHint>正在读取队列…</EditorialLoadingHint>
    </span>
  );
}

import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { fetchCollectionCoverStatus } from "@/lib/collections";
import type { CollectionCoverCollage, CollectionSummary } from "@/types/collection";

const STATUS_LIMIT = 24;
const STATUS_CHECKS = 14;
const STATUS_INTERVAL = 1800;
const SLOW_STATUS_INTERVAL = 5000;
const NEARBY_MARGIN = 144;
export type CollectionCoverPriority = "visible" | "nearby";

type CoverLookup = { summaryKey: string; cover: CollectionCoverCollage };
type FailedCover = { summaryKey: string; url: string };

function summaryKey(cover: CollectionCoverCollage) {
  return JSON.stringify([cover.expected_version, cover.state, cover.url]);
}

function intersects(rect: DOMRect, margin: number) {
  return rect.width > 0 && rect.height > 0 && rect.bottom > -margin &&
    rect.top < window.innerHeight + margin && rect.right > 0 && rect.left < window.innerWidth;
}

export default function useCollectionCoverStatus(collections: CollectionSummary[]) {
  const listRef = useRef<HTMLUListElement>(null);
  const [priorities, setPriorities] = useState<Map<number, CollectionCoverPriority>>(new Map());
  const [visibleTitleIds, setVisibleTitleIds] = useState<Set<number>>(new Set());
  const [statuses, setStatuses] = useState<Record<number, CoverLookup>>({});
  const [failedCovers, setFailedCovers] = useState<Record<number, FailedCover>>({});
  const [exhaustedBatch, setExhaustedBatch] = useState("");
  const [retryRound, setRetryRound] = useState(0);

  useLayoutEffect(() => {
    const list = listRef.current;
    if (!list) return;
    const titles = [...list.querySelectorAll<HTMLElement>("[data-collection-title]")];
    if (typeof IntersectionObserver === "undefined") {
      setVisibleTitleIds(new Set(titles.map((title) => Number(title.dataset.collectionTitle))));
      return;
    }
    const covers = [...list.querySelectorAll<HTMLElement>("[data-collection-cover]")];
    const inViewport = new Set<Element>();
    const nearby = new Set<Element>();
    const publish = () => {
      const next = new Map<number, CollectionCoverPriority>();
      for (const cover of covers) {
        const id = Number(cover.dataset.collectionCover);
        if (inViewport.has(cover)) next.set(id, "visible");
        else if (nearby.has(cover)) next.set(id, "nearby");
      }
      setPriorities((previous) => previous.size === next.size &&
        [...next].every(([id, priority]) => previous.get(id) === priority) ? previous : next);
      const nextTitleIds = new Set(titles.filter((title) => inViewport.has(title))
        .map((title) => Number(title.dataset.collectionTitle)));
      setVisibleTitleIds((previous) => previous.size === nextTitleIds.size &&
        [...nextTitleIds].every((id) => previous.has(id)) ? previous : nextTitleIds);
    };
    const observe = (tracked: Set<Element>, margin: number) => new IntersectionObserver((entries) => {
      for (const { target, isIntersecting, intersectionRatio } of entries) {
        if (isIntersecting && intersectionRatio > 0) tracked.add(target);
        else tracked.delete(target);
      }
      publish();
    }, { rootMargin: `${margin}px 0px`, threshold: [0, 0.01] });
    const viewportObserver = observe(inViewport, 0);
    const nearbyObserver = observe(nearby, NEARBY_MARGIN);

    // Measure the initial layout before the first asynchronous observer callback.
    for (const cover of covers) {
      const rect = cover.getBoundingClientRect();
      if (intersects(rect, 0)) inViewport.add(cover);
      if (intersects(rect, NEARBY_MARGIN)) nearby.add(cover);
      viewportObserver.observe(cover);
      nearbyObserver.observe(cover);
    }
    // A wrapped title can enter the viewport before its vertically centered cover.
    for (const title of titles) {
      if (intersects(title.getBoundingClientRect(), 0)) inViewport.add(title);
      viewportObserver.observe(title);
    }
    publish();
    return () => {
      viewportObserver.disconnect();
      nearbyObserver.disconnect();
    };
  }, [collections]);

  const batchKey = JSON.stringify((["visible", "nearby"] as const).flatMap((priority) =>
    collections.flatMap(({ id, cover_collage: cover }) => {
      if (!cover || priorities.get(id) !== priority) return [];
      const key = summaryKey(cover);
      const failed = failedCovers[id]?.summaryKey === key ? failedCovers[id].url : undefined;
      return cover.state === "pending" || failed ? [{ id, key, failed }] : [];
    }),
  ).slice(0, STATUS_LIMIT));

  useEffect(() => {
    const targets: { id: number; key: string }[] = JSON.parse(batchKey);
    if (!targets.length) return;
    const ids = targets.map(({ id }) => id);
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    let checks = 0;

    async function check() {
      let settled = false;
      try {
        const results = await fetchCollectionCoverStatus(ids, controller.signal);
        if (controller.signal.aborted) return;
        setStatuses((previous) => {
          const next = { ...previous };
          for (const { id, key } of targets) {
            if (results[id]) next[id] = { summaryKey: key, cover: results[id] };
          }
          return next;
        });
        settled = ids.every((id) => results[id]?.state !== "pending");
      } catch {
        // A temporary status failure must leave readable rows in place.
      }
      if (controller.signal.aborted) return;
      if (settled) {
        setExhaustedBatch("");
      } else if (++checks < STATUS_CHECKS) {
        timer = setTimeout(check, checks <= 4 ? STATUS_INTERVAL : SLOW_STATUS_INTERVAL);
      } else {
        setExhaustedBatch(batchKey);
      }
    }

    void check();
    return () => {
      controller.abort();
      clearTimeout(timer);
    };
  }, [batchKey, retryRound]);

  function coverFor(collection: CollectionSummary) {
    const initial = collection.cover_collage;
    const latest = statuses[collection.id];
    // Bind each response to the exact summary it was requested for. The
    // server may legitimately report a newer version than that summary.
    return initial && latest?.summaryKey === summaryKey(initial) ? latest.cover : initial;
  }

  function recoverCover(collection: CollectionSummary, url: string) {
    if (!collection.cover_collage) return;
    const key = summaryKey(collection.cover_collage);
    setFailedCovers((previous) => {
      if (previous[collection.id]?.summaryKey === key && previous[collection.id].url === url) {
        return previous;
      }
      return { ...previous, [collection.id]: { summaryKey: key, url } };
    });
  }

  function retryPendingCovers() {
    setExhaustedBatch("");
    setRetryRound((round) => round + 1);
  }

  return { listRef, coverFor, priorities, visibleTitleIds, recoverCover, retryPendingCovers,
    canRetryCovers: exhaustedBatch === batchKey };
}

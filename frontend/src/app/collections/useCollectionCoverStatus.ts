import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { fetchCollectionCoverStatus } from "@/lib/collections";
import type { CollectionCoverCollage, CollectionSummary } from "@/types/collection";

const STATUS_LIMIT = 24;
const STATUS_CHECKS = 14;
const STATUS_INTERVAL = 1800;
const NEARBY_MARGIN = 144;
export type CollectionCoverPriority = "visible" | "nearby";

function intersects(rect: DOMRect, margin: number) {
  return rect.width > 0 && rect.height > 0 && rect.bottom > -margin &&
    rect.top < window.innerHeight + margin && rect.right > 0 && rect.left < window.innerWidth;
}

export default function useCollectionCoverStatus(collections: CollectionSummary[]) {
  const listRef = useRef<HTMLUListElement>(null);
  const [priorities, setPriorities] = useState<Map<number, CollectionCoverPriority>>(new Map());
  const [statuses, setStatuses] = useState<Record<number, CollectionCoverCollage>>({});
  const versionKey = useMemo(() => collections
    .filter(({ cover_collage }) => cover_collage?.state === "pending")
    .map(({ id, cover_collage }) => [id, cover_collage?.expected_version] as const), [collections]);

  useLayoutEffect(() => {
    const list = listRef.current;
    if (!list || typeof IntersectionObserver === "undefined") return;
    const targets = [...list.querySelectorAll<HTMLElement>("[data-collection-cover]")];
    const inViewport = new Set<number>();
    const nearby = new Set<number>();
    const publish = () => {
      const next = new Map<number, CollectionCoverPriority>();
      for (const target of targets) {
        const id = Number(target.dataset.collectionCover);
        if (inViewport.has(id)) next.set(id, "visible");
        else if (nearby.has(id)) next.set(id, "nearby");
      }
      setPriorities((previous) => previous.size === next.size &&
        [...next].every(([id, priority]) => previous.get(id) === priority) ? previous : next);
    };
    const observe = (tracked: Set<number>, margin: number) => new IntersectionObserver((entries) => {
      for (const entry of entries) {
        const id = Number((entry.target as HTMLElement).dataset.collectionCover);
        if (entry.isIntersecting && entry.intersectionRatio > 0) tracked.add(id);
        else tracked.delete(id);
      }
      publish();
    }, { rootMargin: `${margin}px 0px`, threshold: [0, 0.01] });
    const viewportObserver = observe(inViewport, 0);
    const nearbyObserver = observe(nearby, NEARBY_MARGIN);

    // Start the visible images in the initial layout pass rather than waiting
    // for the first asynchronous observer callback.
    for (const target of targets) {
      const id = Number(target.dataset.collectionCover);
      const rect = target.getBoundingClientRect();
      if (intersects(rect, 0)) inViewport.add(id);
      if (intersects(rect, NEARBY_MARGIN)) nearby.add(id);
      viewportObserver.observe(target);
      nearbyObserver.observe(target);
    }
    publish();
    return () => {
      viewportObserver.disconnect();
      nearbyObserver.disconnect();
    };
  }, [collections]);

  const batchKey = (["visible", "nearby"] as const).flatMap((priority) =>
    versionKey.filter(([id]) => priorities.get(id) === priority),
  ).slice(0, STATUS_LIMIT).map(([id, version]) => `${id}:${version}`).join(",");

  useEffect(() => {
    if (!batchKey) return;
    const ids = batchKey.split(",").map((item) => Number(item.split(":")[0]));
    const controller = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    let checks = 0;

    async function check() {
      let settled = false;
      try {
        const results = await fetchCollectionCoverStatus(ids, controller.signal);
        if (controller.signal.aborted) return;
        setStatuses((previous) => ({ ...previous, ...results }));
        settled = ids.every((id) => results[id]?.state !== "pending");
      } catch {
        // A temporary status failure must leave readable rows in place.
      }
      if (!settled && !controller.signal.aborted && ++checks < STATUS_CHECKS) {
        timer = setTimeout(check, STATUS_INTERVAL);
      }
    }

    void check();
    return () => {
      controller.abort();
      clearTimeout(timer);
    };
  }, [batchKey]);

  function coverFor(collection: CollectionSummary) {
    const initial = collection.cover_collage;
    const latest = statuses[collection.id];
    if (initial?.state === "pending" && latest?.expected_version === initial.expected_version) {
      return latest;
    }
    return initial;
  }

  return { listRef, coverFor, priorities };
}

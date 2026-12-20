"use client";

import { useEffect, useState, type RefObject } from "react";

type Update = (intersects: boolean) => void;

const observers = new Map<number, {
  observer: IntersectionObserver;
  targets: Map<Element, Set<Update>>;
}>();

// The implicit viewport also clips at nested scroll containers and hidden
// columns. Reuse the observers across rows instead of creating one per card.
function observe(element: Element, margin: number, update: Update) {
  let group = observers.get(margin);
  if (!group) {
    const targets = new Map<Element, Set<Update>>();
    const observer = new IntersectionObserver((entries) => {
      for (const entry of entries) {
        for (const receive of targets.get(entry.target) ?? []) {
          receive(entry.isIntersecting && entry.intersectionRatio > 0);
        }
      }
    }, { rootMargin: `${margin}px 0px`, threshold: [0, 0.001] });
    group = { observer, targets };
    observers.set(margin, group);
  }
  const { observer, targets } = group;
  let updates = targets.get(element);
  if (!updates) {
    updates = new Set();
    targets.set(element, updates);
    observer.observe(element);
  }
  updates.add(update);
  return () => {
    updates.delete(update);
    if (updates.size) return;
    observer.unobserve(element);
    targets.delete(element);
    if (!targets.size) {
      observer.disconnect();
      observers.delete(margin);
    }
  };
}

export function useViewportIntersection(
  ref: RefObject<Element>,
  enabled: boolean,
  margin = 0,
) {
  const [intersects, setIntersects] = useState(false);
  useEffect(() => {
    if (!enabled) return;
    const element = ref.current;
    if (!element) return;
    if (typeof IntersectionObserver !== "function") {
      setIntersects(true);
      return;
    }
    return observe(element, margin, setIntersects);
  }, [enabled, margin, ref]);
  return intersects;
}

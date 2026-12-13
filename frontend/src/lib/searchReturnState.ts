import { readSearchReturnKey, rememberSearchReturnKey } from "@/lib/navigation";
import type { SearchResultsData } from "@/lib/searchSidebarState";

const MAX_SAVED_SEARCHES = 10;
const RETENTION_MS = 30 * 60 * 1000;

// Only the key travels with the history entry. Reloading or opening a new tab
// starts with an empty in-memory cache, even if the browser copied the entry.
const savedResults = new Map<string, { results: SearchResultsData; expiresAt: number }>();

export function readSearchReturn(href: string) {
  const key = readSearchReturnKey(href);
  const saved = key ? savedResults.get(key) : undefined;
  return saved && saved.expiresAt > Date.now() ? saved.results : undefined;
}

export function saveSearchReturn(results: SearchResultsData) {
  const { pathname, search, hash } = window.location;
  const existingKey = readSearchReturnKey(pathname + search + hash);
  const key = existingKey ?? window.crypto.getRandomValues(new Uint32Array(4)).join("-");
  savedResults.delete(key);
  savedResults.set(key, { results, expiresAt: Date.now() + RETENTION_MS });
  if (savedResults.size > MAX_SAVED_SEARCHES) {
    const oldest = savedResults.keys().next().value;
    if (oldest !== undefined) savedResults.delete(oldest);
  }
  if (!existingKey) rememberSearchReturnKey(key);
}

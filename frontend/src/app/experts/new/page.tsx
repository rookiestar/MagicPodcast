"use client";

import {
  IconUserSearch,
  IconMicrophone,
  IconListSearch,
  IconSearch,
  IconChevronUp,
  IconCheck,
  IconChevronRight,
} from "@tabler/icons-react";
import { EpisodeArt, NameSeal } from "../ExpertMedia";
import SearchFilters from "./SearchFilters";
import "../experts.css";
import Link from "next/link";
import { Suspense, useCallback, useEffect, useRef, useState } from "react";
import { useSearchParams } from "next/navigation";
import PageLayout from "@/components/layout/PageLayout";
import ExpertCreateDialog from "@/components/experts/ExpertCreateDialog";
import {
  expertApi,
  type DiscoveryQuery,
  type DiscoveryEpisode,
  type ExpertSeedPreview,
  type AppearanceSeed,
} from "@/lib/api/expert";
import { tagApi } from "@/lib/api/tag";
import { getApiErrorMessage } from "@/lib/api/errorHandler";
import { episodeIDFromHref } from "@/lib/navigation";
import type { Tag } from "@/types";

const defaults: DiscoveryQuery = {
  mode: "person",
  query: "",
  podcast_tags: [],
  episode_tags: [],
  from: "",
  until: "",
  transcript: "",
  confirmed: "",
  offset: 0,
};

type QuoteState = {
  scopeKey: string;
  loading?: boolean;
  error?: string;
  preview?: ExpertSeedPreview;
  expanded?: boolean;
};

function sameSeed(a: AppearanceSeed, b: AppearanceSeed) {
  return a.episode_id === b.episode_id && a.person_id === b.person_id;
}

function sameNameOrAlias(
  person: ExpertSeedPreview,
  reference: ExpertSeedPreview,
) {
  if (person.person_id === reference.person_id) return true;
  const names = new Set(
    [reference.person_name, ...(reference.aliases ?? [])]
      .map((name) => name.trim().toLowerCase())
      .filter(Boolean),
  );
  return [person.person_name, ...(person.aliases ?? [])].some((value) =>
    names.has(value.trim().toLowerCase()),
  );
}

function speakerRole(role: string) {
  return role === "host" ? "主持人" : role === "guest" ? "嘉宾" : "发言人";
}

function isRequestCancelled(error: unknown): boolean {
  if (!error || typeof error !== "object") return false;
  const err = error as { name?: string; code?: string };
  return (
    err.name === "AbortError" ||
    err.name === "CanceledError" ||
    err.code === "ERR_CANCELED"
  );
}

function filterSignature(
  q: DiscoveryQuery,
  target: number | undefined,
  hasReference: boolean,
): string {
  return JSON.stringify({
    mode: q.mode,
    query: q.query.trim(),
    aliases: q.aliases ?? [],
    tags: q.tags ?? [],
    podcast_tags: q.podcast_tags,
    episode_tags: q.episode_tags,
    person_id: q.person_id ?? 0,
    from: q.from,
    until: q.until,
    transcript: q.transcript,
    confirmed: q.confirmed,
    target: target ?? 0,
    hasReference,
  });
}

function describeCondition(q: DiscoveryQuery): string {
  const modeLabel =
    q.mode === "person"
      ? "找人物"
      : q.mode === "episode"
        ? "找节目"
        : "相关线索";
  const term = q.query.trim();
  return term ? `${modeLabel}「${term}」` : modeLabel;
}

function quoteInvalidReason(reason?: string): string {
  switch (reason) {
    case "rejected":
      return "已人工排除，请在原档案追踪记录中撤销排除。";
    case "excluded":
      return "该人物在当前单集已被排除。";
    case "not_confirmed":
      return "该人物归属已变更或待核对，不能继续选择。";
    case "no_person":
      return "该单集已无此已确认人物。";
    case "episode_missing":
      return "该单集已不存在或已删除。";
    default:
      return "该出场状态已变化，无法直接选择。";
  }
}

function formatStartMS(ms: number): string {
  const mins = Math.floor(ms / 60000);
  const secs = Math.floor(ms / 1000) % 60;
  return `${mins}:${String(secs).padStart(2, "0")}`;
}

function ChoiceDialog({
  title,
  children,
  apply,
  cancel,
  action,
  disabled,
}: {
  title: string;
  children: React.ReactNode;
  apply: () => void;
  cancel: () => void;
  action: string;
  disabled?: boolean;
}) {
  const ref = useRef<HTMLDialogElement>(null);
  useEffect(() => {
    const el = ref.current!;
    if (el.showModal) el.showModal();
    else el.setAttribute("open", "");
    return () => el.close?.();
  }, []);
  return (
    <dialog ref={ref} className="wiki-box" aria-label={title} onCancel={cancel}>
      <h2>{title}</h2>
      {children}
      <div className="wiki-actions">
        <button className="editorial-quiet-action" onClick={cancel}>
          返回
        </button>
        <button
          className="editorial-btn editorial-btn--primary"
          disabled={disabled}
          onClick={apply}
        >
          {action}
        </button>
      </div>
    </dialog>
  );
}

function Selection() {
  const params = useSearchParams();
  const target = Number(params.get("target")) || undefined;
  const key = "expert-selection:" + params.toString();
  const initialQuery: DiscoveryQuery = {
    ...defaults,
    mode: params.has("episodes") ? "episode" : "person",
    query: params.get("q") ?? "",
  };
  const [excluded, setExcluded] = useState<ExpertSeedPreview[]>([]);
  const [drawer, setDrawer] = useState(false);
  const resultTop = useRef<HTMLDivElement>(null);
  const savedScroll = useRef(0);
  const [lastPerson, setLastPerson] = useState<number>();
  const [returnOffset, setReturnOffset] = useState(0);
  const [restoreScroll, setRestoreScroll] = useState(false);

  const [compare, setCompare] = useState<ExpertSeedPreview>();
  const [removeRef, setRemoveRef] = useState<ExpertSeedPreview>();
  const [selectedPrograms, setSelectedPrograms] = useState(false);
  const [query, setQuery] = useState<DiscoveryQuery>(initialQuery);
  const [searchInput, setSearchInput] = useState(initialQuery.query);
  const [selected, setSelected] = useState<ExpertSeedPreview[]>([]);
  const hasReference = selected.length > 0;
  const [needsAnchor, setNeedsAnchor] = useState(false);
  useEffect(() => {
    if (needsAnchor) setDrawer(true);
  }, [needsAnchor]);
  const [pending, setPending] = useState<string[]>([]);
  const [programs, setPrograms] = useState<DiscoveryEpisode[]>([]);
  const [refreshKey, setRefreshKey] = useState(0);
  const [checkingPrograms, setCheckingPrograms] = useState(false);
  const [refreshFailed, setRefreshFailed] = useState<number[]>([]);
  const [freshPrograms, setFreshPrograms] = useState(
    new Map<number, DiscoveryEpisode>(),
  );
  const [missing, setMissing] = useState<number[]>([]);
  const [grouped, setGrouped] = useState(false);
  const [selectionError, setSelectionError] = useState("");
  const [ready, setReady] = useState(false);
  const loadedTags = useRef(false);
  const [availableTags, setAvailableTags] = useState<number[]>();
  const [tags, setTags] = useState<Tag[]>([]);
  const [tagError, setTagError] = useState(false);
  const [retry, setRetry] = useState(0);
  const pagination = useRef<HTMLElement>(null);
  const retryButton = useRef<HTMLButtonElement>(null);
  const restorePageFocus = useRef(false);
  const requestSeq = useRef(0);
  const composingRef = useRef(false);
  const lastImeCommittedRef = useRef<string | null>(null);
  const pendingTriggerRef = useRef<"immediate" | "typing">("immediate");
  const pageFallbackDoneRef = useRef(false);
  const loadingRef = useRef(true);
  const [shownOffset, setShownOffset] = useState<number | null>(null);
  const [shownFilterKey, setShownFilterKey] = useState<string | null>(null);
  const [shownCondition, setShownCondition] = useState("");
  const [items, setItems] = useState<DiscoveryEpisode[]>([]);
  const [total, setTotal] = useState(0);
  const [totalKnown, setTotalKnown] = useState(false);
  const [hasMore, setHasMore] = useState(false);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [targetError, setTargetError] = useState("");
  const [targetName, setTargetName] = useState("");
  const [preview, setPreview] = useState<AppearanceSeed[] | null>(null);
  const [quotes, setQuotes] = useState<Record<string, QuoteState>>({});
  const [quoteInvalidated, setQuoteInvalidated] = useState<number[]>([]);
  const quoteControllers = useRef<Record<string, AbortController>>({});

  useEffect(() => {
    const controllers = quoteControllers.current;
    return () => {
      Object.values(controllers).forEach((controller) => controller.abort());
    };
  }, []);

  useEffect(() => {
    Object.values(quoteControllers.current).forEach((controller) =>
      controller.abort(),
    );
    quoteControllers.current = {};
    setQuotes({});
    setQuoteInvalidated([]);
  }, [target]);

  useEffect(() => {
    let cancelled = false;
    let saved: string | null = null;
    try {
      saved = sessionStorage.getItem(key);
      if (saved) {
        const draft = JSON.parse(saved);
        if (
          !draft ||
          !Array.isArray(draft.selected) ||
          !Array.isArray(draft.programs) ||
          !draft.query ||
          !Array.isArray(draft.query.episode_tags) ||
          !Array.isArray(draft.query.podcast_tags)
        )
          saved = null;
      }
    } catch {
      saved = null;
    }
    if (saved) {
      const draft = JSON.parse(saved);
      const restoredQuery: DiscoveryQuery = { ...defaults, ...draft.query };
      pendingTriggerRef.current = "immediate";
      setQuery(restoredQuery);
      setSearchInput(restoredQuery.query ?? "");
      setExcluded(Array.isArray(draft.excluded) ? draft.excluded : []);
      setSelected(draft.selected);
      setNeedsAnchor(!!draft.needsAnchor);
      setPending(Array.isArray(draft.pending) ? draft.pending : []);
      setPrograms(draft.programs);
      setGrouped(draft.grouped);
      setRefreshKey((value) => value + 1);
      setCheckingPrograms(true);
    }
    const episode = Number(params.get("episode"));
    const person = Number(params.get("person"));
    if (!saved && episode && person) {
      expertApi
        .previewSeeds([{ episode_id: episode, person_id: person }])
        .then(({ previews }) => {
          if (cancelled) return;
          const first = previews[0];
          if (first?.ok) {
            setSelected([first]);
            pendingTriggerRef.current = "immediate";
            setQuery({
              ...defaults,
              query: first.person_name,
              aliases: first.aliases,
            });
            setSearchInput(first.person_name);
          } else setError("参照人物已变化，请重新选择");
        })
        .catch((cause) => {
          if (!cancelled) setError(getApiErrorMessage(cause));
        })
        .finally(() => {
          if (!cancelled) setReady(true);
        });
    } else setReady(true);
    return () => {
      cancelled = true;
    };
  }, [key, params]);

  useEffect(() => {
    if (!target) return;
    let cancelled = false;
    let hasDraft = false;
    try {
      hasDraft = !!sessionStorage.getItem(key);
    } catch {
      hasDraft = false;
    }
    setTargetError("");
    expertApi
      .get(target)
      .then((detail) => {
        if (!cancelled) {
          setTargetName(detail.display_name);
          if (!hasDraft) {
            pendingTriggerRef.current = "immediate";
            setQuery((current) =>
              current.query
                ? current
                : {
                    ...defaults,
                    query: detail.display_name,
                    aliases: detail.aliases,
                  },
            );
            setSearchInput((current) => current || detail.display_name);
          }
        }
      })
      .catch((cause) => {
        if (!cancelled) setTargetError(getApiErrorMessage(cause));
      });
    return () => {
      cancelled = true;
    };
  }, [key, retry, target]);

  useEffect(() => {
    if (!ready) return;
    try {
      sessionStorage.setItem(
        key,
        JSON.stringify({
          query,
          selected,
          programs,
          grouped,
          pending,
          needsAnchor,
          excluded,
        }),
      );
    } catch {
      setError("浏览器暂时无法保存选择，请在本页完成核对。");
    }
  }, [
    ready,
    key,
    query,
    selected,
    programs,
    grouped,
    pending,
    needsAnchor,
    excluded,
  ]);

  useEffect(() => {
    let cancelled = false;
    tagApi
      .list()
      .then((data) => {
        if (!cancelled) {
          setTags(data);
          setTagError(false);
        }
      })
      .catch(() => {
        if (!cancelled) setTagError(true);
      });
    return () => {
      cancelled = true;
    };
  }, [retry]);

  const needsKeyword =
    query.mode === "content" &&
    !query.query.trim() &&
    !query.tags?.length &&
    !query.podcast_tags.length &&
    !query.episode_tags.length;

  const currentFilterKey = filterSignature(query, target, hasReference);

  useEffect(() => {
    if (!ready || grouped) return;
    if (query.from && query.until && query.from > query.until) {
      requestSeq.current++;
      loadingRef.current = false;
      setLoading(false);
      setError("起始日期不能晚于截止日期。");
      return;
    }
    if (needsKeyword) {
      requestSeq.current++;
      loadingRef.current = false;
      setItems([]);
      setTotal(0);
      setTotalKnown(true);
      setHasMore(false);
      setShownOffset(null);
      setShownFilterKey(currentFilterKey);
      setShownCondition(describeCondition(query));
      setLoading(false);
      setError("");
      return;
    }
    const seq = ++requestSeq.current;
    const controller = new AbortController();
    const delay = pendingTriggerRef.current === "typing" ? 180 : 0;
    pendingTriggerRef.current = "immediate";
    loadingRef.current = true;
    setError("");
    setLoading(true);

    const run = async () => {
      try {
        const term = query.query.trim();
        const id =
          episodeIDFromHref(term.replace(/^https?:\/\/[^/]+/i, "")) ??
          (query.mode === "episode" && /^[1-9]\d*$/.test(term)
            ? Number(term)
            : null);
        const request: DiscoveryQuery = id
          ? {
              ...query,
              mode: "episode" as const,
              person_id: undefined,
              group_people: false,
              episodes: [id],
              query: "",
              offset: 0,
              detail: "summary",
              skip_total: true,
            }
          : {
              ...query,
              detail: "summary",
              skip_total: true,
              group_people:
                !hasReference &&
                query.mode === "person" &&
                !query.person_id &&
                query.confirmed !== "no" &&
                query.transcript !== "no",
            };
        request.list_tags = !loadedTags.current;
        const result = await expertApi.discover(
          target ? { ...request, expert_id: target } : request,
          {
            signal: controller.signal,
            errorPresentation: "inline",
          },
        );
        if (controller.signal.aborted || seq !== requestSeq.current) return;
        const known =
          result.total_known ??
          (typeof result.total === "number" && result.total >= 0);
        const more =
          result.has_more ??
          (known ? query.offset + result.items.length < result.total : false);
        if (query.offset > 0 && result.items.length === 0) {
          const fallbackOffset =
            known && result.total > 0
              ? Math.max(0, Math.floor((result.total - 1) / 12) * 12)
              : !pageFallbackDoneRef.current && query.offset > 12
                ? query.offset - 12
                : 0;
          pageFallbackDoneRef.current = true;
          pendingTriggerRef.current = "immediate";
          setQuery((previous) => ({ ...previous, offset: fallbackOffset }));
          return;
        }
        if (known && query.offset > 0 && query.offset >= result.total) {
          pendingTriggerRef.current = "immediate";
          setQuery((previous) => ({ ...previous, offset: 0 }));
          return;
        }
        pageFallbackDoneRef.current = false;
        if (
          restorePageFocus.current &&
          document.activeElement === document.body
        ) {
          pagination.current?.focus({ preventScroll: true });
        }
        restorePageFocus.current = false;
        setShownOffset(query.offset);
        setShownFilterKey(currentFilterKey);
        setShownCondition(describeCondition(query));
        if (result.available_tags) {
          loadedTags.current = true;
          setAvailableTags(result.available_tags);
        }
        setItems(result.items);
        setTotal(known ? result.total : -1);
        setTotalKnown(known);
        setHasMore(more);
      } catch (cause) {
        if (
          controller.signal.aborted ||
          seq !== requestSeq.current ||
          isRequestCancelled(cause)
        ) {
          return;
        }
        setError(getApiErrorMessage(cause));
      } finally {
        if (!controller.signal.aborted && seq === requestSeq.current) {
          loadingRef.current = false;
          setLoading(false);
        }
      }
    };

    if (delay === 0) {
      void run();
      return () => {
        controller.abort();
      };
    }
    const timer = setTimeout(() => {
      void run();
    }, delay);
    return () => {
      clearTimeout(timer);
      controller.abort();
    };
  }, [
    query,
    ready,
    retry,
    grouped,
    target,
    hasReference,
    needsKeyword,
    currentFilterKey,
  ]);

  const refreshIDs = Array.from(
    new Set([
      ...programs.map((row) => row.id),
      ...selected.map((row) => row.episode_id),
    ]),
  ).join(",");
  useEffect(() => {
    const refreshOnReturn = () => {
      if (document.visibilityState === "visible" && refreshIDs)
        setRefreshKey((value) => value + 1);
    };
    window.addEventListener("pageshow", refreshOnReturn);
    document.addEventListener("visibilitychange", refreshOnReturn);
    return () => {
      window.removeEventListener("pageshow", refreshOnReturn);
      document.removeEventListener("visibilitychange", refreshOnReturn);
    };
  }, [refreshIDs]);

  useEffect(() => {
    if (!ready || (!grouped && !refreshKey)) {
      setCheckingPrograms(false);
      return;
    }
    const ids = refreshIDs.split(",").filter(Boolean).map(Number);
    if (!ids.length) {
      setCheckingPrograms(false);
      setMissing([]);
      setFreshPrograms(new Map());
      setRefreshFailed([]);
      return;
    }
    const controller = new AbortController();
    setCheckingPrograms(true);
    setPreview(null);
    async function refreshPrograms() {
      const refreshed = new Map<number, DiscoveryEpisode>();
      const failed: number[] = [];
      for (let i = 0; i < ids.length; i += 12) {
        const episodes = ids.slice(i, i + 12);
        try {
          const result = await expertApi.discover(
            {
              ...defaults,
              mode: "episode",
              episodes,
              detail: "summary",
              skip_total: true,
              ...(target ? { expert_id: target } : {}),
            },
            { signal: controller.signal, errorPresentation: "inline" },
          );
          for (const row of result.items) refreshed.set(row.id, row);
        } catch (cause) {
          if (controller.signal.aborted || isRequestCancelled(cause)) return;
          failed.push(...episodes);
        }
        if (controller.signal.aborted) return;
      }
      setPrograms((current) =>
        current.map((row) => refreshed.get(row.id) ?? row),
      );
      setRefreshFailed(failed);
      setMissing(
        ids.filter((id) => !failed.includes(id) && !refreshed.has(id)),
      );
      setFreshPrograms(refreshed);
      setCheckingPrograms(false);
    }
    void refreshPrograms();
    return () => controller.abort();
  }, [ready, grouped, refreshIDs, refreshKey, target]);

  const loadQuote = useCallback(
    async (person: ExpertSeedPreview, force = false) => {
      const rowKey = `${person.episode_id}:${person.person_id}`;
      const scopeKey = `${target ?? 0}:${person.source_version ?? ""}`;
      if (!force && !person.samples_deferred && (person.samples?.length ?? 0) > 0) {
        return;
      }
      const existing = quotes[rowKey];
      if (
        !force &&
        existing &&
        existing.scopeKey === scopeKey &&
        (existing.loading || (existing.preview && !existing.error))
      ) {
        return;
      }
      quoteControllers.current[rowKey]?.abort();
      const controller = new AbortController();
      quoteControllers.current[rowKey] = controller;
      setQuotes((current) => ({
        ...current,
        [rowKey]: { scopeKey, loading: true, expanded: true },
      }));
      try {
        const data = await expertApi.previewSeeds(
          [{ episode_id: person.episode_id, person_id: person.person_id }],
          target,
          { signal: controller.signal, errorPresentation: "inline" },
        );
        if (controller.signal.aborted) return;
        const fresh = data.previews[0];
        const drifted =
          !fresh ||
          !fresh.ok ||
          fresh.reason === "rejected" ||
          (!!person.source_version &&
            !!fresh.source_version &&
            fresh.source_version !== person.source_version);
        if (drifted) {
          setQuoteInvalidated((ids) =>
            ids.includes(person.episode_id) ? ids : [...ids, person.episode_id],
          );
        }
        setQuotes((current) => ({
          ...current,
          [rowKey]: { scopeKey, loading: false, preview: fresh, expanded: true },
        }));
      } catch (cause) {
        if (controller.signal.aborted || isRequestCancelled(cause)) return;
        setQuotes((current) => ({
          ...current,
          [rowKey]: {
            scopeKey,
            loading: false,
            error: getApiErrorMessage(cause),
            expanded: true,
          },
        }));
      } finally {
        if (quoteControllers.current[rowKey] === controller) {
          delete quoteControllers.current[rowKey];
        }
      }
    },
    [quotes, target],
  );

  const expired = Array.from(
    new Set([
      ...selected
        .filter((old) => {
          const episode = freshPrograms.get(old.episode_id);
          if (!episode) return false;
          const current = episode.people?.find((row) => sameSeed(row, old));
          return (
            !current?.ok ||
            current.reason === "rejected" ||
            (!!old.revision &&
              !!current.revision &&
              current.revision !== old.revision) ||
            (!!old.source_version &&
              !!current.source_version &&
              current.source_version !== old.source_version) ||
            current.confirmed_speech !== old.confirmed_speech ||
            current.holder?.id !== old.holder?.id
          );
        })
        .map((row) => row.episode_id),
      ...quoteInvalidated.filter((epID) =>
        selected.some((row) => row.episode_id === epID),
      ),
    ]),
  );

  function unavailable(id: number) {
    return (
      refreshFailed.includes(id) || missing.includes(id) || expired.includes(id)
    );
  }

  useEffect(() => {
    if (!ready) return;
    if (grouped) {
      resultTop.current?.focus({ preventScroll: true });
      resultTop.current?.scrollIntoView?.({ block: "start" });
    } else if (restoreScroll && !loading && shownOffset !== null) {
      const frame = requestAnimationFrame(() => {
        window.scrollTo(0, savedScroll.current);
        resultTop.current?.focus({ preventScroll: true });
        setRestoreScroll(false);
      });
      return () => cancelAnimationFrame(frame);
    }
  }, [grouped, ready, restoreScroll, loading, shownOffset]);

  function filter(
    changes: Partial<DiscoveryQuery>,
    trigger: "immediate" | "typing" = "immediate",
  ) {
    pendingTriggerRef.current = trigger;
    if (changes.mode) setDrawer(false);
    if (changes.query !== undefined || changes.mode) setLastPerson(undefined);
    if (changes.offset === undefined) {
      pageFallbackDoneRef.current = false;
    }
    if (changes.query !== undefined) {
      setSearchInput(changes.query);
    }
    setGrouped(false);
    setSelectionError("");
    setQuery((current) => ({
      ...current,
      person_id:
        changes.mode || changes.query !== undefined
          ? undefined
          : current.person_id,
      offset: 0,
      aliases:
        changes.mode || changes.query !== undefined
          ? undefined
          : current.aliases,
      ...changes,
    }));
  }

  function triggerImmediateRetry() {
    if (loading || loadingRef.current) return;
    loadingRef.current = true;
    pendingTriggerRef.current = "immediate";
    setLoading(true);
    setRetry((value) => value + 1);
  }

  function removePerson(person: ExpertSeedPreview) {
    if (
      !target &&
      selected.length > 1 &&
      sameSeed(person, selected[0]) &&
      !needsAnchor
    ) {
      setSelectedPrograms(false);
      setRemoveRef(person);
      return;
    }
    pick(person);
  }

  function pick(person: ExpertSeedPreview) {
    setSelectionError("");
    if (selected.some((item) => sameSeed(item, person))) {
      const removedAnchor =
        !needsAnchor && !target && selected[0] && sameSeed(selected[0], person);
      if (removedAnchor) setNeedsAnchor(selected.length > 1);
      setPending((values) =>
        removedAnchor ? [] : values.filter((id) => id !== person.revision),
      );
      setSelected(selected.filter((item) => !sameSeed(item, person)));
      return;
    }
    if (selected.some((row) => row.episode_id === person.episode_id)) {
      setSelectionError("同一集已选其他发言人，请先移除后再选择。");
      return;
    }
    if (needsAnchor) setNeedsAnchor(false);
    setSelected(needsAnchor ? [person, ...selected] : [...selected, person]);
    setDrawer(false);
    if ((!selected.length || needsAnchor) && !target && !grouped) {
      filter(
        {
          mode: "person",
          query: person.person_name,
          aliases: person.aliases,
        },
        "immediate",
      );
    }
  }

  function toggleProgram(item: DiscoveryEpisode, confirmed = false) {
    if (
      !confirmed &&
      !target &&
      !needsAnchor &&
      selected.length > 1 &&
      selected[0]?.episode_id === item.id &&
      programs.some((p) => p.id === item.id)
    ) {
      setRemoveRef(selected[0]);
      setSelectedPrograms(true);
      return;
    }
    if (programs.some((row) => row.id === item.id)) {
      const removed = selected.find((row) => row.episode_id === item.id);
      const removedAnchor =
        !needsAnchor && !target && selected[0]?.episode_id === item.id;
      if (removedAnchor) setNeedsAnchor(selected.length > 1);
      setPending((values) =>
        removedAnchor ? [] : values.filter((id) => id !== removed?.revision),
      );
      if (programs.length === 1) setGrouped(false);
      setPrograms(programs.filter((row) => row.id !== item.id));
      setSelected(selected.filter((row) => row.episode_id !== item.id));
      setSelectionError("");
      return;
    }
    setPrograms([...programs, item]);
  }

  const anchor = needsAnchor ? undefined : selected[0];
  useEffect(() => {
    if (!compare || !anchor) return;
    if (anchor.samples_deferred) void loadQuote(anchor);
    if (compare.samples_deferred) void loadQuote(compare);
  }, [anchor, compare, loadQuote]);

  const groupedConflicts =
    new Set(selected.map((row) => row.episode_id)).size !== selected.length;
  const candidates = selected.filter((row) => !row.holder);
  const holder = selected.find((row) => row.holder)?.holder;
  const linkID = target ?? holder?.id;
  const conflicts =
    groupedConflicts ||
    selected.some((row) => row.holder && row.holder.id !== linkID);
  const rows = grouped ? programs : items;
  const isStaleFilter =
    !grouped && shownFilterKey !== null && shownFilterKey !== currentFilterKey;
  const offset = shownOffset ?? query.offset;
  const turning = !isStaleFilter && shownOffset !== null && offset !== query.offset;
  const canGoNext = hasMore || (totalKnown && offset + 12 < total);
  const showPager =
    !grouped &&
    !isStaleFilter &&
    shownOffset !== null &&
    (offset > 0 || hasMore || (totalKnown && total > 12));

  const speakerGroups = new Map<string, ExpertSeedPreview[]>();
  if (grouped) {
    for (const item of programs) {
      if (missing.includes(item.id)) continue;
      for (const person of item.people ?? []) {
        if (
          excluded.some((x) => sameSeed(x, person)) ||
          (anchor && !sameNameOrAlias(person, anchor))
        )
          continue;
        const id = String(person.person_id);
        const entries = speakerGroups.get(id) ?? [];
        entries.push(person);
        speakerGroups.set(id, entries);
      }
    }
  }
  const candidateRows = grouped
    ? [...speakerGroups.values()].flat()
    : rows.flatMap((item) => item.people ?? []);
  const eligible = candidateRows.filter(
    (person) =>
      anchor &&
      person.person_id === anchor.person_id &&
      !excluded.some((row) => sameSeed(row, person)) &&
      person.ok &&
      person.reason !== "rejected" &&
      !unavailable(person.episode_id) &&
      !selected.some((r) => r.episode_id === person.episode_id) &&
      (!person.holder || person.holder.id === linkID),
  );
  const showingPeople =
    !grouped && query.mode === "person" && rows.some((row) => row.match_id);
  const hasSelection = !!(programs.length || selected.length || selectionError);
  const laterCount = candidates.filter(
    (item) => item.revision && pending.includes(item.revision),
  ).length;

  function chooseMatching() {
    if (!anchor || checkingPrograms || needsAnchor || isStaleFilter) return;
    const seen = new Set(selected.map((r) => r.episode_id));
    const add = eligible.filter((row) => {
      if (seen.has(row.episode_id)) return false;
      seen.add(row.episode_id);
      return true;
    });
    setSelected([...selected, ...add]);
  }
  const destination = target ? "/experts/" + target : "/experts";
  const count = new Set(candidates.map((row) => row.episode_id)).size;

  function quoteStatus(person: ExpertSeedPreview) {
    const rowKey = `${person.episode_id}:${person.person_id}`;
    const scopeKey = `${target ?? 0}:${person.source_version ?? ""}`;
    const entry =
      quotes[rowKey]?.scopeKey === scopeKey ? quotes[rowKey] : undefined;
    const loaded = entry?.preview;
    const effective = loaded ?? person;
    const versionDrifted =
      !!loaded &&
      !!person.source_version &&
      !!loaded.source_version &&
      loaded.source_version !== person.source_version;
    const invalid =
      !!loaded && (!loaded.ok || loaded.reason === "rejected" || versionDrifted);
    return { entry, loaded, effective, versionDrifted, invalid };
  }

  function renderQuoteContent(person: ExpertSeedPreview, disabled: boolean) {
    const { entry, loaded, effective, versionDrifted, invalid } =
      quoteStatus(person);
    const deferred = !loaded && !!person.samples_deferred;

    if (entry?.loading) {
      return (
        <p role="status" className="type-secondary">
          正在读取原话…
        </p>
      );
    }
    if (entry?.error) {
      return (
        <p role="alert">
          原话读取失败：{entry.error}{" "}
          <button
            type="button"
            className="editorial-quiet-action"
            disabled={disabled}
            onClick={() => void loadQuote(person, true)}
          >
            重试读取原话
          </button>
        </p>
      );
    }
    if (invalid) {
      return (
        <p role="alert">
          {versionDrifted
            ? "该单集逐字稿或归属已换版，请刷新列表后重新核对。"
            : quoteInvalidReason(loaded?.reason)}
        </p>
      );
    }
    if (deferred) {
      return (
        <p className="type-secondary">
          {person.confirmed_speech > 0
            ? `已确认 ${person.confirmed_speech} 段发言，展开后按需读取原话`
            : "展开后按需读取原话"}
        </p>
      );
    }
    if (effective.samples?.length) {
      return effective.samples.map((sample) => (
        <blockquote key={sample.fragment_order}>
          {sample.speaker && <small>{sample.speaker} · </small>}
          「{sample.text}」{" "}
          <small>{formatStartMS(sample.start_ms)}</small>{" "}
          <Link
            prefetch={false}
            href={`/episodes/${person.episode_id}?tab=transcript&artifact=transcript&source=${encodeURIComponent(sample.source_version)}&fragment=${sample.fragment_order}`}
          >
            回看逐字稿 ↗
          </Link>
        </blockquote>
      ));
    }
    return <p>暂无可靠发言，不能提炼观点</p>;
  }

  return (
    <div
      className={
        "expert-shell wiki-create" + (hasSelection ? " has-selection" : "")
      }
    >
      <Link
        href={destination}
        className="editorial-quiet-action expert-back-link"
      >
        ← {target ? "返回档案" : "专家库"}
      </Link>
      <header className="editorial-page-toolbar expert-toolbar">
        <h1 className="type-page-title">
          {target
            ? "给" + (targetName || "已有档案") + "补充单集"
            : "建立专家档案"}
        </h1>
        <ol className="wiki-steps" aria-label="建档步骤">
          {["找人或选集", "核对出场", "保存档案"].map((text, index) => (
            <li
              key={text}
              aria-current={index === (preview ? 1 : 0) ? "step" : undefined}
            >
              <span>{index + 1}</span>
              {text}
            </li>
          ))}
        </ol>
      </header>
      {targetError && (
        <p role="alert">
          {targetError}{" "}
          <button
            className="editorial-quiet-action"
            onClick={() => triggerImmediateRetry()}
          >
            重新加载档案
          </button>
        </p>
      )}
      <div className="expert-picker">
        <section aria-label="查找人物与单集">
          <div className="wiki-controls" hidden={grouped}>
            <nav aria-label="查找方式" className="expert-topics">
              {(
                [
                  ["person", "找人物"],
                  ["episode", "找节目"],
                  ["content", "相关线索"],
                ] as const
              ).map(([mode, label]) => (
                <button
                  key={mode}
                  className="editorial-tab"
                  type="button"
                  aria-pressed={!grouped && query.mode === mode}
                  onClick={() => filter({ mode, query: "" }, "immediate")}
                >
                  {mode === "person" ? (
                    <IconUserSearch />
                  ) : mode === "episode" ? (
                    <IconMicrophone />
                  ) : (
                    <IconListSearch />
                  )}
                  {label}
                </button>
              ))}
            </nav>
            <div className="wiki-search">
              <IconSearch aria-hidden />
              <input
                type="search"
                aria-label="查找出场"
                className="expert-search-input"
                value={searchInput}
                onCompositionStart={() => {
                  composingRef.current = true;
                  lastImeCommittedRef.current = null;
                }}
                onCompositionEnd={(event) => {
                  composingRef.current = false;
                  const committed = event.currentTarget.value;
                  lastImeCommittedRef.current = committed;
                  setSearchInput(committed);
                  filter({ query: committed }, "immediate");
                }}
                onChange={(event) => {
                  const value = event.target.value;
                  setSearchInput(value);
                  if (composingRef.current) return;
                  if (
                    lastImeCommittedRef.current !== null &&
                    lastImeCommittedRef.current === value
                  ) {
                    lastImeCommittedRef.current = null;
                    return;
                  }
                  lastImeCommittedRef.current = null;
                  filter({ query: value }, "typing");
                }}
                placeholder={
                  {
                    person: "姓名、别名或单集链接",
                    episode: "播客或单集标题",
                    content: "在简介、逐字稿中查找",
                  }[query.mode]
                }
              />
            </div>
            <SearchFilters
              tags={
                availableTags
                  ? tags.filter(
                      (tag) =>
                        availableTags.includes(tag.id) ||
                        [
                          ...(query.tags ?? []),
                          ...query.episode_tags,
                          ...query.podcast_tags,
                        ].includes(tag.id),
                    )
                  : tags
              }
              query={query}
              filter={filter}
            />
            {tagError && (
              <button
                className="editorial-quiet-action"
                onClick={() => triggerImmediateRetry()}
              >
                标签加载失败，重试
              </button>
            )}
          </div>
          {anchor && (
            <div className="wiki-anchor">
              <NameSeal id={anchor.person_id} name={anchor.person_name} />
              <div>
                <strong>{anchor.person_name}</strong>
                <small>
                  {anchor.identity_note || speakerRole(anchor.role)}
                </small>
              </div>
              <span>
                {anchor.podcast_title} · {anchor.episode_title}
              </span>
              <details
                onToggle={(event) => {
                  if (event.currentTarget.open && anchor.samples_deferred) {
                    void loadQuote(anchor);
                  }
                }}
              >
                <summary
                  onClick={(event) => {
                    if (
                      !event.currentTarget.parentElement?.hasAttribute("open") &&
                      anchor.samples_deferred
                    ) {
                      void loadQuote(anchor);
                    }
                  }}
                >
                  本人原话
                </summary>
                {renderQuoteContent(anchor, false)}
              </details>
            </div>
          )}

          {excluded.length > 0 && (
            <details className="wiki-exclusions">
              <summary>本次已排除 {excluded.length} 个出场</summary>
              {excluded.map((row) => (
                <button
                  className="editorial-quiet-action"
                  key={row.episode_id + ":" + row.person_id}
                  onClick={() =>
                    setExcluded((values) =>
                      values.filter((other) => !sameSeed(row, other)),
                    )
                  }
                >
                  恢复候选 · {row.person_name} · {row.episode_title}
                </button>
              ))}
            </details>
          )}
          <div ref={resultTop} tabIndex={-1} className="wiki-bulk">
            {grouped && (
              <button
                className="editorial-quiet-action"
                disabled={checkingPrograms}
                onClick={() => {
                  setGrouped(false);
                  setRestoreScroll(true);
                }}
              >
                ← 返回所选节目
              </button>
            )}
            {!grouped && query.person_id && (
              <button
                className="editorial-quiet-action"
                onClick={() => {
                  filter(
                    {
                      person_id: undefined,
                      offset: lastPerson ? returnOffset : 0,
                    },
                    "immediate",
                  );
                  setRestoreScroll(true);
                }}
              >
                ← 返回人物汇总
              </button>
            )}
            {anchor && eligible.length > 0 && (
              <button
                className="editorial-btn editorial-btn--ghost"
                onClick={() => chooseMatching()}
                disabled={checkingPrograms || isStaleFilter}
              >
                选中本页同一人物的 {eligible.length} 集
              </button>
            )}
          </div>
          {grouped ? (
            <h2 className="type-section-title">
              选择一位发言人 ·{" "}
              {checkingPrograms
                ? "核对中"
                : programs.filter((row) => !unavailable(row.id)).length +
                  " 集可用"}
            </h2>
          ) : isStaleFilter ? (
            error ? (
              <p role="alert">
                新条件加载失败（当前仍显示「{shownCondition}」的旧结果，暂不可操作）。
                {error}{" "}
                <button
                  type="button"
                  className="editorial-quiet-action"
                  aria-disabled={loading}
                  onClick={() => triggerImmediateRetry()}
                >
                  重试
                </button>
              </p>
            ) : (
              <p role="status" className="type-secondary">
                正在按新条件查找…（当前仍显示「{shownCondition}」的旧结果，加载完成前暂不可选）
              </p>
            )
          ) : error ? (
            turning ? null : (
              <p role="alert">
                {error}{" "}
                <button
                  type="button"
                  className="editorial-quiet-action"
                  aria-disabled={loading}
                  onClick={() => triggerImmediateRetry()}
                >
                  重试
                </button>
              </p>
            )
          ) : loading ? (
            <div aria-busy="true">
              <p role="status">正在查找…</p>
              {shownFilterKey === null && (
                <div aria-hidden="true">
                  {[0, 1, 2].map((slot) => (
                    <article key={slot} className="expert-result is-skeleton">
                      <span className="editorial-skeleton-line editorial-skeleton-line--short" />
                      <span className="editorial-skeleton-line editorial-skeleton-line--wide" />
                    </article>
                  ))}
                </div>
              )}
            </div>
          ) : (
            <p className="type-secondary" role="status">
              {needsKeyword
                ? "输入简介或逐字稿中的关键词"
                : totalKnown
                  ? total > 0
                    ? "找到 " + total + (showingPeople ? " 位发言人" : " 集")
                    : "未找到匹配的单集"
                  : items.length > 0
                    ? `第 ${offset / 12 + 1} 页${hasMore ? " · 还有更多" : ""}`
                    : "未找到匹配的单集"}
            </p>
          )}
          {checkingPrograms && (
            <p role="status">正在刷新所选单集的人物与发言…</p>
          )}
          {refreshFailed.length > 0 && (
            <p role="alert">
              {refreshFailed.length} 集刷新失败，旧记录仅供查看。
              <button
                className="editorial-quiet-action"
                disabled={checkingPrograms}
                onClick={() => setRefreshKey((value) => value + 1)}
              >
                重试刷新
              </button>
            </p>
          )}
          {missing.length > 0 && (
            <p role="alert">{missing.length} 集已不可用，请从已选清单移除。</p>
          )}
          {expired.length > 0 && (
            <p role="alert">
              已选发言人或来源已变化，请移除失效出场后重新选择。
            </p>
          )}
          {grouped &&
            [...speakerGroups].map(([id, entries]) => (
              <article key={id} className="expert-result">
                <h2>
                  <NameSeal
                    id={entries[0].person_id}
                    name={entries[0].person_name}
                  />
                  {entries[0].person_name} · {entries.length} 集
                </h2>
                {entries.map((row) => {
                  const { effective, invalid } = quoteStatus(row);
                  return (
                    <div className="expert-candidate" key={row.episode_id}>
                      <div>
                        <p>
                          {row.podcast_title} · {row.episode_title}
                        </p>
                        <p>
                          {speakerRole(row.role)}
                          {row.identity_note && " · " + row.identity_note}
                        </p>
                        {effective.reason === "rejected" && (
                          <p>已人工排除，请在原档案追踪记录中撤销排除。</p>
                        )}
                        <details
                          onToggle={(event) => {
                            if (event.currentTarget.open && row.samples_deferred) {
                              void loadQuote(row);
                            }
                          }}
                        >
                          <summary
                            onClick={(event) => {
                              if (
                                !event.currentTarget.parentElement?.hasAttribute("open") &&
                                row.samples_deferred
                              ) {
                                void loadQuote(row);
                              }
                            }}
                          >
                            看原话
                          </summary>
                          {renderQuoteContent(
                            row,
                            checkingPrograms || unavailable(row.episode_id),
                          )}
                        </details>
                        {anchor && anchor.person_id !== row.person_id && (
                          <button
                            className="editorial-quiet-action"
                            onClick={() => setCompare(effective)}
                          >
                            同名比对
                          </button>
                        )}
                      </div>
                      <button
                        type="button"
                        className="editorial-btn editorial-btn--ghost"
                        aria-pressed={selected.some((person) =>
                          sameSeed(person, row),
                        )}
                        disabled={
                          checkingPrograms ||
                          unavailable(row.episode_id) ||
                          effective.reason === "rejected" ||
                          !effective.ok ||
                          invalid
                        }
                        onClick={() =>
                          selected.some((person) => sameSeed(person, row))
                            ? removePerson(effective)
                            : pick(effective)
                        }
                      >
                        {checkingPrograms
                          ? "正在核对"
                          : unavailable(row.episode_id) || invalid
                            ? "需重新核对"
                            : selected.some((person) => sameSeed(person, row))
                              ? "已选择"
                              : "选择"}
                      </button>
                    </div>
                  );
                })}
              </article>
            ))}
          {grouped &&
            programs
              .filter((item) => !item.people?.length)
              .map((item) => (
                <p className="type-secondary" key={item.id}>
                  {item.title} ·{" "}
                  <Link
                    prefetch={false}
                    href={`/episodes/${item.id}?tab=transcript`}
                  >
                    核对本集人物
                  </Link>
                </p>
              ))}
          {!grouped && programs.length > 0 && selected.length > 0 && (
            <button
              className="editorial-quiet-action"
              disabled={checkingPrograms}
              onClick={() => {
                savedScroll.current = window.scrollY;
                setDrawer(false);
                setGrouped(true);
              }}
            >
              查看所选 {programs.length} 集的发言人
            </button>
          )}
          {grouped && anchor && (
            <button
              type="button"
              className="editorial-quiet-action"
              onClick={() =>
                filter(
                  {
                    ...defaults,
                    tags: [],
                    person_id: undefined,
                    mode: "person",
                    query: anchor.person_name,
                    aliases: anchor.aliases,
                  },
                  "immediate",
                )
              }
            >
              从全库找「{anchor.person_name}」的其他出场
            </button>
          )}
          {grouped && speakerGroups.size === 0 && (
            <p>所选单集尚无已确认人物，去单集核对后再试。</p>
          )}
          {!grouped &&
            shownOffset !== null &&
            rows.map((item) => {
              const speaker = item.people?.find(
                (row) => row.person_id === item.speaker,
              );
              return (
                <article
                  className={"expert-result wiki-result mode-" + query.mode}
                  key={item.id + ":" + (item.match_id || 0)}
                  data-stale={isStaleFilter ? "true" : undefined}
                >
                  {query.mode !== "person" && (
                    <Link
                      prefetch={false}
                      href={`/episodes/${item.id}`}
                      className="wiki-episode-cover"
                    >
                      <EpisodeArt item={item} />
                    </Link>
                  )}
                  <div
                    className="wiki-origin"
                    hidden={query.mode === "person" && !!item.people?.length}
                  >
                    {item.tags?.length && query.mode === "episode" ? (
                      <div className="wiki-match-tags">
                        {item.tags
                          .filter(
                            (name) =>
                              !tags.some(
                                (tag) =>
                                  tag.name === name &&
                                  [
                                    ...(query.tags ?? []),
                                    ...query.episode_tags,
                                    ...query.podcast_tags,
                                  ].includes(tag.id),
                              ),
                          )
                          .map((name) => (
                            <small key={name}>{name}</small>
                          ))}
                      </div>
                    ) : null}
                    <p className="type-secondary">
                      {item.podcast}
                      {item.date && " · " + item.date}
                    </p>
                    <h2>
                      <Link href={"/episodes/" + item.id} prefetch={false}>
                        {item.title}
                      </Link>
                    </h2>
                  </div>
                  <div className="wiki-match-tags wiki-origins">
                    {tags
                      .filter(
                        (tag) =>
                          [
                            ...(query.tags ?? []),
                            ...query.episode_tags,
                            ...query.podcast_tags,
                          ].includes(tag.id) && item.tag_sources?.[tag.id],
                      )
                      .map((tag) => (
                        <small key={tag.id}>
                          {tag.name} · {item.tag_sources?.[tag.id]}
                        </small>
                      ))}
                  </div>
                  {query.mode === "episode" && (
                    <label className="expert-identity-check">
                      <input
                        type="checkbox"
                        disabled={
                          isStaleFilter ||
                          turning ||
                          checkingPrograms ||
                          (!programs.some((p) => p.id === item.id) &&
                            (!item.transcript ||
                              !item.people?.some(
                                (person) =>
                                  person.ok && person.reason !== "rejected",
                              )))
                        }
                        checked={programs.some((row) => row.id === item.id)}
                        onChange={() => {
                          if (!isStaleFilter) toggleProgram(item);
                        }}
                      />
                      选择本集
                    </label>
                  )}
                  {item.notes && (
                    <p className="type-body">
                      <Link href={`/episodes/${item.id}`}>
                        简介 · {item.notes}
                      </Link>
                      <small>仅作查找线索，需核实本人是否参与</small>
                    </p>
                  )}
                  {item.hit && (
                    <p className="type-body">
                      <Link
                        href={`/episodes/${item.id}?tab=transcript&artifact=transcript&source=${encodeURIComponent(item.source ?? "")}&fragment=${item.fragment ?? 0}`}
                      >
                        逐字稿 · {item.hit}
                      </Link>
                      <small>
                        {speaker?.person_name
                          ? "这段发言已确认属于「" +
                            speaker.person_name +
                            "」，文中提及的人需另行核实"
                          : "命中片段尚待核对，提及他人不能作为本人出场"}
                      </small>
                    </p>
                  )}
                  {!item.people?.length && (
                    <Link
                      href={`/episodes/${item.id}?tab=transcript`}
                      className="editorial-quiet-action"
                    >
                      {item.transcript
                        ? "暂无已确认发言人，去「人物与发言」核对"
                        : "缺少逐字稿，查看单集"}
                    </Link>
                  )}
                  {query.mode === "episode" &&
                    !!item.people?.length &&
                    !item.people.some(
                      (p) => p.ok && p.reason !== "rejected",
                    ) && <small>本集人物已排除，无法选择</small>}
                  {query.mode === "episode" && item.people?.length ? (
                    <p className="type-secondary">
                      {item.people.map((p) => p.person_name).join("、")}
                    </p>
                  ) : null}
                  {query.mode !== "episode" &&
                    item.people
                      ?.filter(
                        (person) =>
                          query.mode !== "content" ||
                          person.person_id === item.speaker,
                      )
                      .map((person) => {
                        if (excluded.some((x) => sameSeed(x, person)))
                          return null;
                        const { effective, invalid } = quoteStatus(person);
                        const chosen = selected.some((row) =>
                          sameSeed(row, person),
                        );
                        return (
                          <div
                            key={person.person_id}
                            className="expert-candidate wiki-person-result"
                          >
                            <NameSeal
                              id={effective.person_id}
                              name={effective.person_name}
                            />
                            <div>
                              {effective.reason === "rejected" && (
                                <p>
                                  已人工排除，请在原档案追踪记录中撤销排除。
                                </p>
                              )}
                              <strong>{effective.person_name}</strong> ·{" "}
                              {speakerRole(effective.role)}
                              {effective.identity_note && (
                                <span> · {effective.identity_note}</span>
                              )}
                              {query.mode === "person" && query.query && (
                                <p className="type-secondary">
                                  {anchor &&
                                  effective.person_id === anchor.person_id
                                    ? "同一人物记录"
                                    : effective.person_name
                                          .toLowerCase()
                                          .includes(
                                            query.query.trim().toLowerCase(),
                                          )
                                      ? "姓名匹配，需核对是否同一人"
                                      : "别名匹配 · " +
                                        (effective.aliases ?? []).join("、")}
                                  {anchor &&
                                    anchor.podcast_title === item.podcast &&
                                    " · 同一节目"}
                                </p>
                              )}
                              {!!item.appearances && (
                                <span className="wiki-num">
                                  共 {item.appearances} 集
                                </span>
                              )}
                              {query.mode === "person" && (
                                <span className="wiki-source">
                                  <EpisodeArt item={item} />
                                  {item.podcast} ·{" "}
                                  <Link
                                    href={`/episodes/${item.id}`}
                                    prefetch={false}
                                  >
                                    {item.title}
                                  </Link>
                                </span>
                              )}
                              <details
                                onToggle={(event) => {
                                  if (
                                    event.currentTarget.open &&
                                    person.samples_deferred
                                  ) {
                                    void loadQuote(person);
                                  }
                                }}
                              >
                                <summary
                                  onClick={(event) => {
                                    if (
                                      !event.currentTarget.parentElement?.hasAttribute("open") &&
                                      person.samples_deferred
                                    ) {
                                      void loadQuote(person);
                                    }
                                  }}
                                >
                                  看原话
                                </summary>
                                {renderQuoteContent(person, isStaleFilter)}
                              </details>
                              {anchor &&
                                anchor.person_id !== person.person_id && (
                                  <button
                                    type="button"
                                    className="editorial-quiet-action"
                                    disabled={isStaleFilter}
                                    onClick={() => setCompare(effective)}
                                  >
                                    比对身份
                                  </button>
                                )}
                              {item.appearances &&
                                item.appearances > 1 &&
                                !query.person_id && (
                                  <button
                                    type="button"
                                    className="editorial-quiet-action"
                                    disabled={isStaleFilter}
                                    onClick={() => {
                                      setReturnOffset(query.offset);
                                      setLastPerson(person.person_id);
                                      savedScroll.current = window.scrollY;
                                      filter(
                                        { person_id: person.person_id },
                                        "immediate",
                                      );
                                    }}
                                  >
                                    查看全部 {item.appearances} 集
                                  </button>
                                )}
                              {anchor &&
                                anchor.person_id !== person.person_id && (
                                  <small className="wiki-distinct">
                                    不同人物记录，需逐集核对
                                  </small>
                                )}
                              {effective.holder && (
                                <Link href={"/experts/" + effective.holder.id}>
                                  已收录于「{effective.holder.display_name}」
                                </Link>
                              )}
                            </div>
                            <button
                              type="button"
                              aria-pressed={chosen}
                              className="editorial-btn editorial-btn--ghost"
                              disabled={
                                isStaleFilter ||
                                turning ||
                                !effective.ok ||
                                effective.reason === "rejected" ||
                                invalid ||
                                checkingPrograms ||
                                unavailable(item.id)
                              }
                              onClick={() => {
                                if (isStaleFilter) return;
                                if (chosen) removePerson(effective);
                                else pick(effective);
                              }}
                            >
                              {chosen
                                ? "已选择"
                                : anchor || target
                                  ? "加入核对"
                                  : "选定本人"}
                            </button>
                          </div>
                        );
                      })}
                </article>
              );
            })}

          {showPager && (
            <nav
              ref={pagination}
              tabIndex={-1}
              className="expert-filters"
              aria-label="翻页"
            >
              {turning && error && (
                <p role="alert" className="basis-full">
                  仍显示第 {offset / 12 + 1} 页，第 {query.offset / 12 + 1}{" "}
                  页加载失败。{error}{" "}
                  <button
                    ref={retryButton}
                    type="button"
                    className="editorial-quiet-action"
                    aria-disabled={loading}
                    onClick={() => {
                      if (loading || loadingRef.current) return;
                      restorePageFocus.current =
                        document.activeElement === retryButton.current;
                      triggerImmediateRetry();
                    }}
                  >
                    重试
                  </button>
                </p>
              )}
              <button
                type="button"
                className="editorial-quiet-action"
                aria-disabled={!offset || loading}
                onClick={() => {
                  if (offset && !loading && !loadingRef.current) {
                    loadingRef.current = true;
                    filter({ offset: offset - 12 }, "immediate");
                  }
                }}
              >
                上一页
              </button>
              <span>
                {totalKnown
                  ? `${offset / 12 + 1} / ${Math.ceil(total / 12)}`
                  : `第 ${offset / 12 + 1} 页`}
              </span>
              <button
                type="button"
                className="editorial-quiet-action"
                aria-disabled={!canGoNext || loading}
                onClick={() => {
                  if (canGoNext && !loading && !loadingRef.current) {
                    loadingRef.current = true;
                    filter({ offset: offset + 12 }, "immediate");
                  }
                }}
              >
                下一页
              </button>
            </nav>
          )}
        </section>
        {hasSelection && (
          <aside
            className="expert-picked"
            aria-label="已选出场"
            aria-live="polite"
            onKeyDown={(event) => {
              if (event.key === "Escape" && drawer) {
                setDrawer(false);
                event.currentTarget.querySelector("summary")?.focus();
              }
            }}
          >
            {needsAnchor && (
              <p role="alert">
                参照出场已移除，请从已选清单重新指定本人或选择新的出场。
              </p>
            )}
            <details
              open={drawer}
              onToggle={(e) => setDrawer(e.currentTarget.open)}
            >
              <summary title="展开或收起已选清单">
                <b>{targetName || anchor?.person_name || "已选"}</b> ·{" "}
                {selected.length
                  ? selected.length + " 个出场"
                  : programs.length + " 集"}
                {laterCount > 0 && ` · 待核对 ${laterCount}`}
                <IconChevronUp size={16} />
              </summary>
              <div className="wiki-scroll-list">
                {programs.map((row) => (
                  <button
                    className="editorial-quiet-action"
                    key={row.id}
                    onClick={() => toggleProgram(row)}
                  >
                    移除单集 · {row.title}
                    {missing.includes(row.id)
                      ? " · 已失效"
                      : refreshFailed.includes(row.id)
                        ? " · 刷新失败"
                        : ""}
                  </button>
                ))}
                {selected.map((row) => (
                  <div
                    key={row.episode_id + ":" + row.person_id}
                    className="expert-candidate"
                  >
                    <span>
                      {row.person_name} · {row.episode_title}
                      {unavailable(row.episode_id) && " · 需重新核对"}
                      {row.holder && " · 已关联" + row.holder.display_name}
                      {pending.includes(row.revision ?? "") && " · 留待核对"}
                    </span>
                    {needsAnchor && (
                      <button
                        className="editorial-quiet-action"
                        onClick={() => {
                          setSelected([
                            row,
                            ...selected.filter((item) => !sameSeed(item, row)),
                          ]);
                          setNeedsAnchor(false);
                        }}
                      >
                        指定本人 · {row.episode_title}
                      </button>
                    )}
                    <button
                      className="editorial-quiet-action"
                      aria-label={
                        "移除" + row.episode_title + "的" + row.person_name
                      }
                      onClick={() => removePerson(row)}
                    >
                      移除
                    </button>
                  </div>
                ))}
              </div>
            </details>
            {programs.length > 0 && !selected.length && !grouped && (
              <button
                className="editorial-btn editorial-btn--primary"
                disabled={checkingPrograms}
                onClick={() => {
                  savedScroll.current = window.scrollY;
                  setDrawer(false);
                  setGrouped(true);
                }}
              >
                <IconCheck size={16} />
                查看所选 {programs.length} 集的发言人
                <IconChevronRight size={16} />
              </button>
            )}
            {anchor && !target && (
              <p className="type-secondary">
                参照：{anchor.person_name} · {anchor.episode_title}
              </p>
            )}
            {holder && !conflicts && count > 0 && (
              <p className="type-secondary">
                已收录 {selected.length - count} 集 · 可新增 {count} 集
              </p>
            )}
            {selectionError && <p role="alert">{selectionError}</p>}
            {conflicts && (
              <p role="alert">所选出场分属不同档案，请分别处理。</p>
            )}
            {holder && !conflicts && (
              <Link
                className="editorial-quiet-action"
                href={"/experts/" + holder.id}
              >
                查看「{holder.display_name}」
              </Link>
            )}
            {selected.length > 0 && (count > 0 || !holder || conflicts) && (
              <button
                className="editorial-btn editorial-btn--primary"
                disabled={
                  checkingPrograms ||
                  selected.some((row) => unavailable(row.episode_id)) ||
                  needsAnchor ||
                  !count ||
                  conflicts ||
                  (!!target && !targetName)
                }
                onClick={() =>
                  setPreview(
                    candidates.map((row) => ({
                      episode_id: row.episode_id,
                      person_id: row.person_id,
                      ...(row.revision && pending.includes(row.revision)
                        ? { pending: true, reviewed: row.revision }
                        : {}),
                    })),
                  )
                }
              >
                {linkID ? "核对新增" : "核对已选"} {count} 集
              </button>
            )}
          </aside>
        )}
        {removeRef && (
          <ChoiceDialog
            title="移除本人参照？"
            cancel={() => {
              setRemoveRef(undefined);
              setSelectedPrograms(false);
            }}
            apply={() => {
              const program = programs.find(
                (item) => item.id === removeRef.episode_id,
              );
              if (program && selectedPrograms) toggleProgram(program, true);
              else pick(removeRef);
              setSelectedPrograms(false);
              setRemoveRef(undefined);
              setDrawer(true);
            }}
            action="移除并重选"
          >
            <p>其他候选会保留，请重新指定本人并逐集核对。</p>
          </ChoiceDialog>
        )}
        {compare && anchor && (
          <ChoiceDialog
            title="同名出场比对"
            cancel={() => setCompare(undefined)}
            action={
              selected.some((row) => sameSeed(row, compare))
                ? "移出清单"
                : "加入核对"
            }
            disabled={
              checkingPrograms ||
              unavailable(compare.episode_id) ||
              compare.reason === "rejected" ||
              quoteStatus(compare).invalid
            }
            apply={() => {
              pick(quoteStatus(compare).effective);
              setCompare(undefined);
            }}
          >
            {[anchor, compare].map((row, index) => (
              <article key={index} className="wiki-compare">
                <strong>
                  {row.person_name} ·{" "}
                  {row.identity_note || speakerRole(row.role)}
                </strong>
                <small>
                  {index ? "待比对" : "本人参照"} · {row.podcast_title} ·{" "}
                  {row.episode_title}
                </small>
                {renderQuoteContent(row, false)}
              </article>
            ))}
            <button
              className="editorial-quiet-action"
              onClick={() => {
                if (selected.some((row) => sameSeed(row, compare)))
                  removePerson(compare);
                setExcluded((old) => [...old, compare]);
                setCompare(undefined);
              }}
            >
              排除这次出场
            </button>
          </ChoiceDialog>
        )}
      </div>
      {preview && (
        <ExpertCreateDialog
          fullPage
          isOpen
          entry="expert_list"
          initialSeeds={preview}
          onRemoveSeed={(episodeID, personID) => {
            const removed = selected.find(
              (row) =>
                row.episode_id === episodeID && row.person_id === personID,
            );
            if (removed) pick(removed);
          }}
          onRemoveReference={() => {
            if (anchor) pick(anchor);
            setPreview(null);
          }}
          onDeferredChange={(revision, defer) => {
            setPending((values) =>
              defer
                ? values.includes(revision)
                  ? values
                  : [...values, revision]
                : values.filter((id) => id !== revision),
            );
          }}
          targetID={linkID}
          onCreated={() => {
            try {
              sessionStorage.removeItem(key);
            } catch {
              /* 已保存的档案仍然可以打开。 */
            }
          }}
          onClose={() => setPreview(null)}
        />
      )}
    </div>
  );
}

export default function ExpertSelectionPage() {
  return (
    <PageLayout rootClassName="editorial-page-shell" className="expert-page">
      <Suspense fallback={<p role="status">正在加载…</p>}>
        <Selection />
      </Suspense>
    </PageLayout>
  );
}

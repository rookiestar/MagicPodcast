"use client";

import {
  useCallback,
  useMemo,
  useEffect,
  useRef,
  useState,
  type KeyboardEvent,
} from "react";
import { createPortal } from "react-dom";
import Link from "next/link";
import { IconPencil, IconUsers, IconX } from "@tabler/icons-react";
import {
  episodeCopilotApi,
  PersonPreparationFailure,
  type PersonPreparationEvent,
  type PersonRuntimePhase,
} from "@/lib/api/episodeCopilot";
import type {
  EpisodePeoplePayload,
  PersonReviewDraft,
  PersonReviewMatch,
} from "@/types/episodeCopilot";
import type { TranscriptSegment } from "@/types/processing";
import { type EpisodeRoute, parseEpisodeRoute, updateQuery, useUnsavedNavigation } from "@/lib/navigation";
import EpisodePersonEvidence, { personEvidence } from "./EpisodePersonEvidence";
import ExpertCreateDialog from "@/components/experts/ExpertCreateDialog";
import { expertApi } from "@/lib/api/expert";
import ReadingGroup, { ReadingPreview, readingRange } from "./ReadingGroup";
import SpeakerRelationReview from "./SpeakerRelationReview";
import styles from "./TranscriptPeople.module.css";

const preparationStages = [
  ["read", "读取节目资料"], ["identify", "匹配人物与发言"],
  ["save", "保存识别草稿"],
] as const;

// Waiting states mirror provider-neutral runtime phases. Heartbeats never
// advance them: only the recognition and recovery signals do.
const waitingPhases: Record<string, string> = {
  "": "正在连接识别服务",
  ready: "已提交，等待识别结果",
  active: "识别服务正在分析",
  generating: "正在生成建议",
  reconnecting: "连接暂时中断，正在重连",
  retrying: "正在自动重试",
};

type PreparationState = {
  stage: string;
  started: number;
  phase: PersonRuntimePhase | "";
  willRetry?: boolean;
  classification?: string;
  retryReason?: string;
};

function recognitionRetryReason(classification?: string) {
  if (classification === "stalled_before_output") return "上次识别迟迟没有开始输出";
  if (classification === "stalled_during_output") return "上次识别输出中途停住了";
  return "上次识别长时间没有新进展";
}

function recognitionWaitingMessage(preparation: PreparationState) {
  if (preparation.phase !== "reconnecting" || preparation.willRetry !== false) {
    return waitingPhases[preparation.phase] ?? waitingPhases[""];
  }
  switch (preparation.classification) {
    case "authentication_failed": return "识别服务需要重新授权，正在核对已保存结果";
    case "quota_exceeded": return "识别服务额度或频率受限，正在核对已保存结果";
    default: return "识别服务连接失败，正在核对结果";
  }
}

function beginPersonReadback(requestId: string | undefined, episodeId: number) {
  const started = performance.now();
  return (outcome: string) => console.info("person_identity_reconcile", {
    request_id: requestId ?? "unknown", episode_id: episodeId,
    reconcile_ms: Math.max(0, Math.round(performance.now() - started)), outcome,
  });
}

function PreparationStatus({ preparation, requestId }: { preparation: PreparationState; requestId?: string }) {
  const [now, setNow] = useState<number | null>(null);
  useEffect(() => {
    const update = () => setNow(performance.now());
    update();
    const timer = setInterval(update, 1000);
    return () => clearInterval(timer);
  }, [preparation.started]);
  const elapsed = now === null ? 0 : Math.max(0, Math.floor((now - preparation.started) / 1000));
  const index = preparationStages.findIndex(([key]) => key === preparation.stage);
  const identifying = index < 0 || preparation.stage === "identify";
  const status = identifying
    ? recognitionWaitingMessage(preparation)
    : `正在${preparationStages[index][1]}`;
  return <section className={styles.progress} aria-label="人物识别进度">
    <div className={styles.progressHeading}><span className={styles.spinner} aria-hidden="true" />
      <div><strong role="status">{status}</strong>
        {identifying && preparation.retryReason && <p>{preparation.retryReason}</p>}
        {requestId && (preparation.retryReason || preparation.phase === "reconnecting") && <p>识别编号 {requestId}</p>}
        <p aria-live="off">已用时 {String(Math.floor(elapsed / 60)).padStart(2, "0")}:{String(elapsed % 60).padStart(2, "0")}</p></div></div>
    <ol>{preparationStages.map(([key, title], i) => <li key={key} data-state={i < index ? "done" : i === index ? "active" : "waiting"}>
      <span className={styles.stepDot} aria-hidden="true">{i < index ? "✓" : ""}</span>
      <div>{title}<small>{i < index ? "已完成" : i === index ? "正在处理" : "等待进行"}</small></div>
    </li>)}</ol>
  </section>;
}

function trapTab(event: KeyboardEvent<HTMLElement>) {
  if (event.key !== "Tab") return;
  const controls = Array.from(
    event.currentTarget.querySelectorAll<HTMLElement>(
      'button:not(:disabled), input:not(:disabled), select:not(:disabled), summary, a[href], [tabindex="0"]',
    ),
  ).filter((el) => el.getClientRects().length > 0);
  const first = controls[0],
    last = controls.at(-1);
  if (event.shiftKey && document.activeElement === first) {
    event.preventDefault();
    last?.focus();
  } else if (!event.shiftKey && document.activeElement === last) {
    event.preventDefault();
    first?.focus();
  }
}

export function useTranscriptPeople(
  episodeId: number | undefined,
  artifactSetId: number,
  segments: TranscriptSegment[],
  locate: (order: number) => void,
  routeState?: EpisodeRoute,
  readOnly = false,
) {
  const [people, setPeople] = useState<EpisodePeoplePayload | null>(null);
  const [draft, setDraft] = useState<PersonReviewDraft | null>(null);
  const [history, setHistory] = useState<PersonReviewDraft[]>([]);
  const [localOpen, setLocalOpen] = useState(false);
  const [expertLinks, setExpertLinks] = useState<Record<number, { id: number; display_name: string } | null>>({});
  const [expertSeeds, setExpertSeeds] = useState<{ episode_id: number; person_id: number }[] | null>(null);
  const [expertDialogOpen, setExpertDialogOpen] = useState(false);
  const open = routeState?.peopleOpen ?? localOpen;
  const setOpen = useCallback((value: boolean) => {
    if (routeState) {
      updateQuery({
        tab: "transcript",
        artifact: "transcript",
        panel: value ? "people" : null,
        ...(value ? {} : { person: null }),
      });
    } else {
      setLocalOpen(value);
    }
  }, [routeState]);
  const [editingMatch, setEditingMatch] = useState<string | null>(null);
  const [busy, setBusy] = useState("");
  const [progress, setProgress] = useState<PreparationState | null>(null);
  const [needsReadback, setNeedsReadback] = useState(false);
  const [error, setError] = useState("");
  const [dirty, setDirty] = useState(false);
  const [closeAfterApply, setCloseAfterApply] = useState(false);
  const [saved, setSaved] = useState("");
  // SSR 不能渲染 Portal；延迟到客户端挂载后再建立，且之后保持挂载，
  // 使关闭弹层仍只隐藏而不丢失审阅滚动与 details 展开状态。
  const [portalHost, setPortalHost] = useState<HTMLElement | null>(null);
  useEffect(() => {
    setPortalHost(document.body);
  }, []);
  const [editor, setEditor] = useState<{
    order: number;
    name: string;
    personId: number;
    scope: string;
  } | null>(null);
  useUnsavedNavigation(dirty || editor !== null, (href) => {
    const target = parseEpisodeRoute(href);
    return target.id === episodeId && target.tab === "transcript" && target.peopleOpen && (!target.sourceID || target.sourceID === artifactSetId);
  });
  const pending = draft?.matches.some((m) => !m.applied) ?? false;
  const panelElement = useRef<HTMLElement>(null);
  const editorElement = useRef<HTMLElement>(null);
  const panelBodyElement = useRef<HTMLDivElement>(null);
  const panelScroll = useRef(0);
  const request = useRef<AbortController | null>(null);
  const generation = useRef(0);
  const operation = useRef(false);
  useEffect(() => {
    if (!open) return;
    const previous =
      document.activeElement instanceof HTMLElement
        ? document.activeElement
        : null;
    panelElement.current?.querySelector<HTMLButtonElement>("button")?.focus();
    if (panelBodyElement.current) panelBodyElement.current.scrollTop = panelScroll.current;
    return () => previous?.focus();
  }, [open]);
  useEffect(() => {
    if (!open || !people || !episodeId) return;
    const confirmed = people.people.filter((person) => person.status === "confirmed");
    let cancelled = false;
    confirmed.forEach((person) => {
      void expertApi
        .byPerson(person.id, episodeId)
        .then((ref) => {
          if (!cancelled) {
            setExpertLinks((current) => ({ ...current, [person.id]: ref }));
          }
        })
        .catch(() => {
          /* 专家库不可用时不阻塞人物面板 */
        });
    });
    return () => {
      cancelled = true;
    };
  }, [open, people, episodeId]);
  const editing = editor !== null;
  useEffect(() => {
    if (!editing) return;
    const previous =
      document.activeElement instanceof HTMLElement
        ? document.activeElement
        : null;
    editorElement.current
      ?.querySelector<HTMLInputElement>('input[type="text"],input:not([type])')
      ?.focus();
    const panel = panelElement.current;
    return () => queueMicrotask(() => {
      if (previous?.isConnected) previous.focus();
      else panel?.querySelector<HTMLButtonElement>("button")?.focus();
    });
  }, [editing]);
  const sourceVersion = `artifact-${artifactSetId}`;
  const accept = useCallback((value: EpisodePeoplePayload) => {
    setPeople(value);
    setDraft(value.draft ?? null);
    setDirty(false);
  }, []);
  useEffect(() => {
    if (!episodeId) return;
    const controller = new AbortController();
    const requestGeneration = generation;
    const initialGeneration = generation.current;
    operation.current = false;
    setBusy("");
    setProgress(null);
    setNeedsReadback(false);
    setSaved("");
    setEditingMatch(null);
    panelScroll.current = 0;
    setHistory([]);
    setPeople(null);
    setDraft(null);
    setLocalOpen(false);
    setEditor(null);
    setDirty(false);
    setCloseAfterApply(false);
    setError("");
    episodeCopilotApi
      .getPeople(episodeId, controller.signal)
      .then((value) => {
        if (!controller.signal.aborted && generation.current === initialGeneration) accept(value);
      })
      .catch(() => {
        if (!controller.signal.aborted && generation.current === initialGeneration)
          setError("人物资料读取失败，可重试；逐字稿仍可阅读。");
      });
    return () => {
      controller.abort();
      request.current?.abort();
      requestGeneration.current++;
    };
  }, [episodeId, artifactSetId, accept]);
  const current = people?.source_version === sourceVersion;
  const draftOutdated = !!draft && (draft.outdated || draft.source_version !== sourceVersion || !current);
  const applied = useMemo(() => current
    ? (people?.attributions ?? []).filter(
        (a) => a.status === "confirmed" && a.user_confirmed && a.person_id,
      )
    : [], [current, people?.attributions]);
  // Long transcripts resolve the same speaker names on every playback update.
  const byOrder = useMemo(
    () => new Map(applied.map(a => [a.fragment_order, a])),
    [applied],
  );
  const readingSpeaker = useCallback((segment: TranscriptSegment) =>
    (current && people?.reading_speakers?.[segment.speaker]) || segment.reading_speaker || segment.speaker,
  [current, people?.reading_speakers]);
  const nameFor = (segment: TranscriptSegment) =>
    byOrder.get(segment.order)?.display_name || readingSpeaker(segment);
  const reading = !!segments[0]?.reading_speaker;
  const { groups, labels } = useMemo(() => {
    const groups = new Map<string, TranscriptSegment[]>();
    const labels = new Map<string, string>();
    for (const segment of segments) {
      const label = readingSpeaker(segment);
      labels.set(segment.speaker, label);
      if (!groups.has(label)) groups.set(label, []);
      groups.get(label)!.push(segment);
    }
    return { groups, labels };
  }, [segments, readingSpeaker]);
  const protectedOrders = useMemo(() => {
    const orders = new Set<number>();
    if (reading && current) {
      for (const row of people?.attributions ?? []) {
        if (row.user_confirmed) orders.add(row.fragment_order);
      }
      for (const order of Object.keys(people?.speaker_exceptions ?? {})) orders.add(Number(order));
    }
    return orders;
  }, [reading, current, people]);
  const matches = useMemo(() => draft?.matches.map(match => {
    if (!reading || draftOutdated) return match;
    if (match.applied) return { ...match, selected: false };
    const orders = match.orders.filter(order => !protectedOrders.has(order));
    return { ...match, orders, selected: match.selected && orders.length > 0 };
  }), [draft, reading, draftOutdated, protectedOrders]);
  const notify = () =>
    window.dispatchEvent(
      new CustomEvent("episode-people-changed", { detail: episodeId }),
    );
  const close = useCallback(() => {
    setCloseAfterApply(false);
    setOpen(false);
  }, [setOpen]);
  useEffect(() => {
    if (!closeAfterApply || dirty) return;
    setCloseAfterApply(false);
    close();
  }, [close, closeAfterApply, dirty]);
  const run = async (
    label: string,
    action: () => Promise<EpisodePeoplePayload>,
    appliedChange = false,
  ) => {
    if (operation.current) return false;
    operation.current = true;
    const version = ++generation.current;
    setBusy(label);
    setError("");
    try {
      const value = await action();
      if (generation.current !== version) return false;
      accept(value);
      setSaved(appliedChange ? "已应用" : "已保存");
      if (appliedChange) notify();
      return true;
    } catch (e) {
      if (generation.current === version)
        setError(
          e instanceof Error ? e.message : "保存失败，修改尚未应用，请重试。",
        );
      return false;
    } finally {
      if (generation.current === version) { setBusy(""); operation.current = false; }
    }
  };
  const loadHistory = async () => {
    if (!episodeId) return;
    const version = generation.current;
    try {
      const result = await episodeCopilotApi.peopleDrafts(episodeId);
      if (generation.current === version) setHistory(result);
    } catch {
      if (generation.current === version) setError("草稿读取失败，请重试。");
    }
  };
  const recognitionRequestId = useRef<string | undefined>(undefined);
  const reconcile = async (version: number, cancelled: boolean, previousDraft = people?.draft, failureText = "") => {
    if (!episodeId) return;
    operation.current = true;
    setBusy("正在核对已保存结果…");
    setProgress(null);
    const controller = new AbortController();
    request.current = controller;
    const reportReadback = beginPersonReadback(recognitionRequestId.current, episodeId);
    let readbackOutcome = "unknown";
    try {
      const value = await episodeCopilotApi.getPeople(episodeId, controller.signal);
      if (generation.current !== version) return;
      accept(value);
      setNeedsReadback(false);
      const newDraft = value.draft && (value.draft.id !== previousDraft?.id || value.draft.revision !== previousDraft?.revision);
      readbackOutcome = newDraft ? "new_draft" : "no_new_draft";
      setError(newDraft || cancelled ? "" : failureText || "识别未完成或连接中断，已保存结果保留，可重试。");
      setSaved(newDraft ? "已核对：草稿已保存，等待你确认" : cancelled
        ? "已请求取消；未发现新的已保存草稿。已有结果保留。"
        : "已核对：本次未生成新草稿，已有结果保留。");
      await loadHistory();
    } catch {
      if (generation.current === version) {
        setNeedsReadback(true);
        setError(`结果状态尚未确认，请重新读取后再决定是否重试。${recognitionRequestId.current ? `（识别编号 ${recognitionRequestId.current}）` : ""}`);
      }
    } finally {
      reportReadback(generation.current === version ? readbackOutcome : "superseded");
      if (generation.current === version) { setBusy(""); operation.current = false; }
    }
  };
  const prepare = async (started: number) => {
    if (!episodeId || dirty || operation.current || needsReadback || readOnly) return;
    operation.current = true;
    const controller = new AbortController();
    request.current = controller;
    const version = ++generation.current;
    let streamID: string | undefined;
    let retried = false;
    recognitionRequestId.current = undefined;
    setOpen(true);
    setBusy("正在识别人物…");
    setError("");
    setSaved("");
    panelScroll.current = 0;
    if (panelBodyElement.current) panelBodyElement.current.scrollTop = 0;
    setProgress({stage: "", started, phase: ""});
    try {
      const value = await episodeCopilotApi.preparePeople(episodeId, controller.signal, (event: PersonPreparationEvent) => {
        if (generation.current !== version || controller.signal.aborted) return;
        if (streamID && streamID !== event.request_id) return;
        streamID = event.request_id;
        recognitionRequestId.current = event.request_id;
        if (event.source_version && event.source_version !== sourceVersion) return;
        // Heartbeats only prove the page-backend connection; they are not
        // upstream activity and never advance the waiting phase.
        if (event.type === "stage" && event.stage) {
          setProgress((p) => p ? {...p, stage: event.stage!} : null);
        }
        if (event.type === "runtime" && event.runtime) {
          const { phase, will_retry: willRetry, classification } = event.runtime;
          if (phase === "retrying") retried = true;
          setProgress((p) => p ? {
            ...p, phase, willRetry, classification,
            retryReason: phase === "retrying" ? recognitionRetryReason(classification) : p.retryReason,
          } : null);
        }
      });
      if (generation.current !== version || controller.signal.aborted) return;
      if (value.source_version !== sourceVersion) throw new PersonPreparationFailure({ message: "逐字稿来源已变化", classification: "sources_changed", retryable: false });
      accept(value);
      setSaved("草稿已保存，等待你确认");
      await loadHistory();
    } catch (e) {
      if (generation.current === version) {
        if (e instanceof PersonPreparationFailure && e.requestId) recognitionRequestId.current = e.requestId;
        const failureMessage = e instanceof PersonPreparationFailure
          ? e.message
          : "识别连接中断，请核对已保存结果。";
        const requestId = recognitionRequestId.current;
        const failureText = failureMessage + (retried ? "本次已自动重试。" : "")
          + (requestId ? `（识别编号 ${requestId}）` : "");
        await reconcile(version, controller.signal.aborted, people?.draft, failureText);
      }
    } finally {
      if (generation.current === version) { setBusy(""); setProgress(null); operation.current = false; }
    }
  };
  const cancelPreparation = () => {
    if (!progress) return;
    request.current?.abort();
    void reconcile(++generation.current, true);
  };
  const review = async (apply: boolean) => {
    if (!episodeId || !draft || draftOutdated || readOnly) return;
    const selected = draft.matches.filter((m) => m.selected);
    if (apply && selected.length === 0) return;
    const success = await run(
      apply ? "正在应用…" : "正在保存…",
      () =>
        episodeCopilotApi.reviewPeople(
          episodeId,
          {
            draft_id: draft.id,
            revision: people?.revision ?? 0,
            source_version: draft.source_version,
            matches: apply && matches
              ? matches.map((match, index) => match.selected ? match : { ...draft.matches[index], selected: false })
              : draft.matches,
          },
          apply,
        ),
      apply,
    );
    if (success) {
      if (apply) setCloseAfterApply(true);
      await loadHistory();
    }
  };
  const relationCandidates = useMemo(() => {
    const choices = new Map<string, import("@/types/episodeCopilot").SpeakerRelationCandidate>();
    for (const match of draft?.matches ?? []) {
      for (const candidate of match.relation?.candidates ?? []) choices.set(candidate.id, candidate);
    }
    return [...choices.values()];
  }, [draft]);
  const editMatch = (key: string, patch: Partial<PersonReviewMatch>) => {
    setDraft((d) =>
      d
        ? {
            ...d,
            matches: d.matches.map((m) =>
              m.key === key ? { ...m, ...patch, applied: false } : m,
            ),
          }
        : d,
    );
    setDirty(true);
    setSaved("");
  };
  const editSpeaker = (segment: TranscriptSegment) => {
    if (busy || !current || readOnly) return;
    if (dirty) {
      setError("草稿尚未保存，请先保存或放弃本次修改。");
      return;
    }
    const assigned = byOrder.get(segment.order);
    const group = groups.get(readingSpeaker(segment)) ?? [];
    const ids = new Set(group.map(s => byOrder.get(s.order)?.person_id));
    const mixed = ids.size > 1 || (reading && people?.speaker_exceptions?.[segment.order]);
    setEditor({
      order: segment.order,
      name: assigned?.display_name ?? "",
      personId: assigned?.person_id ?? 0,
      scope: mixed ? "fragment" : reading ? "reading" : "speaker",
    });
    setError("");
  };
  const separate = (source: TranscriptSegment[], restore: boolean) => {
    if (!episodeId || !current || dirty || readOnly || busy) return;
    void run(restore ? "正在撤销拆分…" : "正在拆分…", () =>
      episodeCopilotApi.manualPerson(episodeId, {
        revision: people?.revision ?? 0,
        source_version: sourceVersion,
        fragment_order: source[0].order,
        expected_orders: source.map(s => s.order),
        scope: restore ? "restore" : "split",
        person_id: 0, display_name: "", clear: false,
      }), true);
  };
  const anchor = editor && segments.find((s) => s.order === editor.order);
  const affected = (clear: boolean) => {
    if (!anchor || !editor) return [];
    if (editor.scope === "fragment") return [anchor];
    const group = groups.get(readingSpeaker(anchor)) ?? [];
    if (!reading) return group;
    const id = byOrder.get(anchor.order)?.person_id;
    return group.filter(s => {
      const assigned = byOrder.get(s.order)?.person_id;
      return !people?.speaker_exceptions?.[s.order] && (assigned || !protectedOrders.has(s.order)) &&
        (assigned === id || (!clear && !assigned));
    });
  };
  const preview = affected(false);
  const clearPreview = affected(true);
  const count = preview.length;
  const saveManual = async (clear = false) => {
    if (!episodeId || !editor) return;
    if (dirty) {
      setError("草稿尚未保存，请先保存或放弃本次修改。");
      return;
    }
    const success = await run(
      clear ? "正在解除匹配…" : "正在应用…",
      () =>
        episodeCopilotApi.manualPerson(episodeId, {
          revision: people?.revision ?? 0,
          source_version: sourceVersion,
          fragment_order: editor.order,
          scope: editor.scope,
          ...(editor.scope === "reading" && { expected_orders: (clear ? clearPreview : preview).map(s => s.order) }),
          person_id: editor.personId,
          display_name: editor.name.trim(),
          clear,
        }),
      true,
    );
    if (success) setEditor(null);
  };
  const names = [
    ...new Set(applied.map((a) => a.display_name).filter(Boolean)),
  ];
  const locateFromPanel = (order: number) => {
    close();
    locate(order);
  };
  const speakers = [...groups.keys()];
  const unmatched = speakers.filter((speaker) =>
    !applied.some((a) => labels.get(a.speaker_label) === speaker) &&
    !draft?.matches.some((m) => labels.get(m.speaker_label) === speaker && (m.relation ? !!m.choice : m.orders.length > 0)),
  );
  const selectedCount = draftOutdated ? 0 : new Set(matches?.filter((m) => m.selected && !m.applied)
    .flatMap((m) => m.orders) ?? []).size;
  const reload = () => {
    if (operation.current) return;
    if (dirty) { setError("草稿尚未保存，请先保存或放弃修改。"); return; }
    void reconcile(++generation.current, false);
  };
  const routePerson = routeState?.person
    ? people?.people.find((person) => person.id === routeState.person)
    : undefined;
  useEffect(() => {
    if (open && !readOnly) void loadHistory();
    // Opening from a URL performs reads only, never prepare().
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, episodeId, readOnly]);
  useEffect(() => {
    if (!open || !people || !routeState?.person) return;
    const element = panelElement.current?.querySelector<HTMLElement>(`[data-person-id="${routeState.person}"]`);
    element?.scrollIntoView({ block: "nearest" });
    element?.focus({ preventScroll: true });
  }, [open, people, routeState?.person]);
  const renderMatch = (match: PersonReviewMatch) => {
    const original = segments.filter(segment => segment.speaker === match.speaker_label);
    const group = reading && !match.applied ? original.filter(s => !protectedOrders.has(s.order)) : original;
    const label = reading ? (readingRange(original) || "旧记录") : match.speaker_label;
    if (match.relation?.state === "unbound") return null;
    if (match.relation) return <SpeakerRelationReview key={match.key}
      match={match} label={label} aliases={reading ? labels : undefined} candidates={relationCandidates}
      adjusted={!!match.applied && match.orders.some(order => applied.find(a => a.fragment_order === order)?.person_id !== match.person_id)}
      group={group}
      disabled={!!busy || draftOutdated || readOnly || (reading && !!match.applied)}
      currentName={nameFor} onLocate={locateFromPanel}
      panelBodyRef={panelBodyElement}
      onChange={patch => editMatch(match.key, patch)} />;
    const before = [
      ...new Set(
        match.orders.map(
          (order) =>
            applied.find((a) => a.fragment_order === order)
              ?.display_name ||
            labels.get(match.speaker_label) ||
            "未匹配",
        ),
      ),
    ];
    const adjusted =
      match.applied &&
      match.orders.some(
        (order) =>
          applied.find((a) => a.fragment_order === order)
            ?.person_id !== match.person_id,
      );
    return (
      <section className={styles.match} key={match.key}>
        <div className={styles.matchHeader}>
        <label className={styles.matchTitle}>
          <input
            type="checkbox"
            checked={match.selected}
            disabled={
              !!busy || draftOutdated || !match.orders.length || readOnly || (reading && !!match.applied)
            }
            onChange={(e) =>
              editMatch(match.key, { selected: e.target.checked })
            }
          />
          {label || "尚未匹配 Speaker"}
          <span>→</span>
          {match.display_name}
        </label>
        <button type="button" className={styles.editAction}
          aria-label={`编辑匹配 ${match.display_name}`} disabled={!!busy || draftOutdated || readOnly}
          aria-expanded={editingMatch === match.key}
          onClick={() => setEditingMatch(editingMatch === match.key ? null : match.key)}>
          {editingMatch === match.key ? "收起编辑" : "编辑"}
        </button>
        </div>
        <p>
          {match.applied
            ? adjusted
              ? "曾应用，当前归属已有调整"
              : "已应用"
            : match.uncertain
              ? "存在不确定项，请核对"
              : "识别建议，尚需确认"}{" "}
          · {match.role === "host" ? "主持人" : match.role === "guest" ? "嘉宾" : "角色待确认"} · {match.orders.length} 段
          {group.length === match.orders.length && group.length > 0
            ? "（该范围全部发言）"
            : "（局部或未匹配）"}
        </p>
        {before.length > 0 && (
          <p>
            当前：{before.join("、")} → 建议：{match.display_name}
          </p>
        )}
        {editingMatch === match.key && <div className={styles.fields}>
          <label>
            姓名
            <input
              aria-label={`姓名 ${reading ? label : match.key}`}
              value={match.display_name}
              disabled={!!busy || draftOutdated || readOnly}
              onChange={(e) =>
                editMatch(match.key, { display_name: e.target.value })
              }
            />
          </label>
          <label>
            角色
            <select
              value={match.role}
              disabled={!!busy || draftOutdated || readOnly}
              onChange={(e) =>
                editMatch(match.key, {
                  role: e.target.value,
                  role_edited: true,
                })
              }
            >
              <option value="unknown">未确认</option>
              <option value="host">主持人</option>
              <option value="guest">嘉宾</option>
            </select>
          </label>
        </div>}
        {personEvidence(match.evidence_locator).filter((e) => e.label === "发言归属依据").slice(0, 1).map((e) =>
          <div className={styles.evidencePreview} key={e.quote}>
            <blockquote className="whitespace-pre-line">“{e.quote}”</blockquote>
            <span>发言归属依据 · {e.fragment ? `片段 ${e.fragment}` : e.source}</span>
          </div>)}
        <EpisodePersonEvidence
          name={match.display_name}
          locator={match.evidence_locator}
          onLocate={locateFromPanel}
        />
        <details>
          <summary>核对匹配范围 · {match.role === "host" ? "主持人" : match.role === "guest" ? "嘉宾" : "角色待确认"} · {match.orders.length} 段</summary>
          {group.length === 0 && (
            <p>尚无可靠发言绑定，可在逐字稿手动编辑 Speaker。</p>
          )}
          {group.map((seg) => (
            <div className={styles.fragment} key={seg.order}>
              <label>
                <input
                  type="checkbox"
                  checked={match.orders.includes(seg.order)}
                  disabled={!!busy || draftOutdated || readOnly}
                  onChange={(e) =>
                    editMatch(match.key, {
                      orders: e.target.checked
                        ? [...match.orders, seg.order].sort(
                            (a, b) => a - b,
                          )
                        : match.orders.filter((n) => n !== seg.order),
                    })
                  }
                />
                {seg.text}
              </label>
              <small>当前：{nameFor(seg)} → {match.orders.includes(seg.order) ? match.display_name : "保持原状"}</small>
              <button type="button" onClick={() => locateFromPanel(seg.order)}>
                定位 / 试听
              </button>
            </div>
          ))}
        </details>
        {group.length > match.orders.length && <p className={styles.exception}>另有 {group.length - match.orders.length} 段未选入本次应用；可在匹配范围中手动调整。</p>}
      </section>
    );
  };
  return {
    open,
    nameFor,
    readingSpeaker,
    speakerLabel: (segment: TranscriptSegment) =>
      episodeId && !readOnly ? (
        <span className={styles.label}>
          <button
            type="button"
            className={styles.name}
            onDoubleClick={() => editSpeaker(segment)}
            onClick={(e) => e.stopPropagation()}
            title="双击编辑姓名"
          >
            {nameFor(segment)}
          </button>
          <button
            type="button"
            className={styles.pencil}
            aria-label={`编辑${nameFor(segment)}，片段 ${segment.order}`}
            onClick={() => editSpeaker(segment)}
          >
            <IconPencil size={14} />
          </button>
        </span>
      ) : (
        <span>{nameFor(segment)}</span>
      ),
    toolbar: episodeId && !readOnly ? (
      <div className={styles.toolbar}>
        <span className={styles.heading}>
          <IconUsers size={17} />
          人物与发言
        </span>
        <span className={styles.summary}>
          {names.length
            ? `${names.slice(0, 3).join(" · ")}${names.length > 3 ? ` 等 ${names.length} 人` : ""}`
            : "尚未确认人物"}
        </span>
        {draft && (
          <span className={styles.status}>
            {draft.outdated ? "需重新核对" : pending ? "待确认" : "已确认"}
          </span>
        )}
        <button
          type="button"
          onClick={() => {
            setOpen(true);
            if (!routeState) void loadHistory();
          }}
        >
          {busy ? "查看进度" : dirty ? "继续编辑" : pending ? "继续核对" : names.length || draft ? "管理" : "识别人物"}
        </button>
        {error && !open && !editor && (
          <span role="alert">
            {error}{" "}
            <button type="button" onClick={() => void reload()}>
              重试
            </button>
          </span>
        )}
      </div>
    ) : null,
    panel:
      episodeId && portalHost ? createPortal(
        <div className={styles.backdrop} style={open ? undefined : { display: "none" }} onMouseDown={(e) => {
          if (e.target === e.currentTarget) close();
        }} onClick={(e) => e.stopPropagation()}>
        <section
          ref={panelElement}
          className={styles.panel}
          data-preparing={!!progress}
          role="dialog"
          aria-modal={!editing}
          aria-label="人物与发言核对"
          onKeyDown={(e) => {
            e.stopPropagation();
            if (e.key === "Escape") close();
            trapTab(e);
          }}
        >
          <header>
            <div>
              <h3>人物与发言</h3>
              <p>核对姓名与发言归属，确认后更新逐字稿。</p>
            </div>
            <button type="button" aria-label="关闭人物核对" onClick={close}>
              <IconX size={18} />
            </button>
          </header>
          <div className={styles.panelBody} ref={panelBodyElement} onScroll={(event) => { panelScroll.current = event.currentTarget.scrollTop; }}>
            {routeState?.person && people && (
              routePerson ? (
                <p data-person-id={routePerson.id} tabIndex={-1} aria-current="true">
                  当前人物：{routePerson.display_name}
                </p>
              ) : (
                <p role="alert">指定人物不在本集可见人物中，请重新选择。</p>
              )
            )}
            {error && (
              <p role="alert" className={styles.error}>
                {error}
                <button type="button" onClick={() => void reload()}>
                  重新读取
                </button>
              </p>
            )}
            {progress && <PreparationStatus preparation={progress} requestId={recognitionRequestId.current} />}
            <div hidden={!!progress}>
            <div className={styles.overview}>
              <span>{speakers.length} 位说话人</span>
              <span>{unmatched.length ? `${unmatched.length} 位待确认姓名` : "核对姓名与发言范围"}</span>
            </div>
            {!draft && !busy && <p>识别人物并核对发言，或手动填写姓名。确认后才会更新逐字稿。</p>}
            {!draft && <div className={styles.actions}>
              <button type="button" className="editorial-btn editorial-btn--primary" disabled={!!busy || dirty || needsReadback || readOnly}
                onClick={(event) => void prepare(event.timeStamp)}>开始识别</button>
            </div>}
            <p role="status">{progress ? "" : busy || (dirty ? "修改尚未保存" : saved)}</p>
            {history.length > 1 && (
              <label>
                识别记录
                <select
                  aria-label="选择识别记录"
                  value={draft?.id ?? ""}
                  disabled={dirty || !!busy || readOnly}
                  onChange={(e) =>
                    setDraft(
                      history.find((d) => d.id === Number(e.target.value)) ??
                        null,
                    )
                  }
                >
                  {history.map((d) => (
                    <option key={d.id} value={d.id}>
                      记录 {d.id}
                      {d.outdated ? " · 旧来源" : ""}
                    </option>
                  ))}
                </select>
              </label>
            )}
            {draftOutdated && (
              <p className={styles.error}>
                来源已变化，此记录仅供核对。请重新识别当前逐字稿。
              </p>
            )}
            {!reading && speakers.filter((speaker) => !draft?.matches.some((m) => m.speaker_label === speaker && (m.relation || m.orders.length))).map((speaker, i) => {
              const group = segments.filter((s) => s.speaker === speaker);
              const assigned = applied.filter((a) => a.speaker_label === speaker);
              const assignedNames = [...new Set(assigned.map((a) => a.display_name))];
              const appliedCount = new Set(assigned.map((a) => a.fragment_order)).size;
              const allApplied = group.length > 0 && appliedCount === group.length;
              // 每个已应用人物各给一个入口，定位到该人物实际已应用的片段；
              // 混合多人归属时不能任取首段，否则会打开错误的人物。
              const editTargets: typeof applied = [];
              const seenPersons = new Set<number>();
              for (const a of assigned) {
                if (!a.person_id || seenPersons.has(a.person_id)) continue;
                if (!segments.some((s) => s.order === a.fragment_order)) continue;
                seenPersons.add(a.person_id);
                editTargets.push(a);
              }
              return <section className={styles.unmatched} key={speaker}>
                <span className={styles.avatar}>{String(i + 1).padStart(2, "0")}</span>
                <div><strong>{speaker}{assignedNames.length ? ` → ${assignedNames.join("、")}` : ""}</strong> <span className={styles.badge}>{allApplied ? "已应用" : assignedNames.length ? "局部已应用" : "姓名待确认"}</span>
                  <p>{group.length} 段发言 · {assignedNames.length ? (allApplied ? "可修改或解除匹配" : `已应用 ${appliedCount} 段，其余 ${group.length - appliedCount} 段待确认`) : "尚无可靠姓名匹配"}</p></div>
                {editTargets.length ? editTargets.map((a) => {
                  const duplicate = editTargets.some(other =>
                    other.person_id !== a.person_id && other.display_name === a.display_name);
                  const detail = duplicate ? `（片段 ${a.fragment_order}）` : "";
                  return <span className={styles.editTarget} key={a.id}>
                    {editTargets.length > 1 && <span>{a.display_name}{detail}</span>}
                    <button type="button" aria-label={`修改「${a.display_name}」${detail}`}
                      disabled={!!busy || dirty || !current || readOnly}
                      onClick={() => {
                        const target = segments.find((s) => s.order === a.fragment_order);
                        if (target) editSpeaker(target);
                      }}>修改</button>
                  </span>;
                }) : (
                  <button type="button" disabled={!!busy || dirty || !current || readOnly}
                    onClick={() => editSpeaker(group[0])}>填写姓名</button>
                )}
              </section>;
            })}
            {reading && speakers.map(speaker => <ReadingGroup
              key={speaker} label={speaker} group={groups.get(speaker)!}
              nameFor={nameFor} locate={locateFromPanel} edit={editSpeaker}
              disabled={!!busy || dirty || !current || readOnly}
              split={people?.split_speakers} separate={separate}>
              {matches?.filter(match => labels.get(match.speaker_label) === speaker).map(renderMatch)}
            </ReadingGroup>)}
            {matches?.filter(match => !reading || !labels.has(match.speaker_label)).map(renderMatch)}
            {draft && draft.matches.length === 0 && (
              <p>没有识别出可核对的人物，可直接编辑逐字稿中的 Speaker。</p>
            )}
            {people && episodeId && !readOnly && (
              people.people.filter((person) => person.status === "confirmed").length > 0 && (
              <details className={styles.expertSection} data-testid="expert-library-section">
                <summary>专家库</summary>
                <p className={styles.expertHint}>
                  将已确认人物跨集追踪为专家档案；档案可从专家库一级入口浏览。
                </p>
                <ul className={styles.expertList}>
                  {people.people
                    .filter((person) => person.status === "confirmed")
                    .map((person) => {
                      const link = expertLinks[person.id];
                      return (
                        <li key={person.id} data-expert-person={person.id}>
                          <span>{person.display_name}</span>
                          {link ? (
                            <Link href={`/experts/${link.id}`} prefetch={false}>查看档案「{link.display_name}」</Link>
                          ) : (
                            <button
                              type="button"
                              disabled={!!busy}
                              onClick={() => {
                                setExpertSeeds([{ episode_id: episodeId, person_id: person.id }]);
                                setExpertDialogOpen(true);
                              }}
                            >
                              建立专家档案
                            </button>
                          )}
                        </li>
                      );
                    })}
                </ul>
              </details>
              )
            )}
            {!!people?.excluded_people?.length && (
              <details>
                <summary>已排除人物（{people.excluded_people.length}）</summary>
                {people.excluded_people.map((person) => (
                  <p key={person.id}>
                    {person.display_name}{" "}
                    <button
                      type="button"
                      disabled={!!busy || dirty || readOnly}
                      onClick={() =>
                        void run(
                          "正在恢复参与…",
                          () =>
                            episodeCopilotApi.correctAppearance(
                              episodeId,
                              person.id,
                              { excluded: false },
                            ),
                          true,
                        )
                      }
                    >
                      恢复参与
                    </button>
                  </p>
                ))}
              </details>
            )}
            {names.length > 0 && (
              <p>
                已应用人物：{names.join("、")}。双击逐字稿姓名可修改或解除匹配。
              </p>
            )}
            </div>
          </div>
          {expertDialogOpen && (
            <ExpertCreateDialog
              isOpen={expertDialogOpen}
              onClose={() => {
                setExpertDialogOpen(false);
                setExpertSeeds(null);
              }}
              initialSeeds={expertSeeds ?? undefined}
              entry="single_episode"
              redirectToDetail={false}
              zIndex={1300}
              onCreated={() => {
                if (people && episodeId) {
                  const confirmed = people.people.filter((person) => person.status === "confirmed");
                  confirmed.forEach((person) => {
                    void expertApi.byPerson(person.id, episodeId).then((ref) => {
                      setExpertLinks((current) => ({ ...current, [person.id]: ref }));
                    });
                  });
                }
              }}
            />
          )}
          {progress ? <footer className={styles.progressFooter}>
            <span>收起后，识别会继续。</span>
            <button type="button" onClick={cancelPreparation}>取消识别</button>
            <button type="button" className="editorial-btn editorial-btn--primary" onClick={close}>收起</button>
          </footer> : draft && (
            <footer>
              <span className={styles.footerSummary}>本次将更新 {selectedCount} 段发言<small>{reading ? "保留已确认的姓名和单条例外。" : "仅覆盖所选发言的现有归属。"}</small></span>
              {!dirty && <button type="button" className={styles.reidentify} disabled={!!busy || needsReadback || readOnly}
                onClick={(event) => void prepare(event.timeStamp)}>重新识别</button>}
              {dirty && (
                <button
                  type="button"
                  className={styles.reidentify}
                  disabled={!!busy || readOnly}
                  onClick={() => {
                    setDraft(people?.draft ?? null);
                    setDirty(false);
                    setError("");
                  }}
                >
                  放弃修改
                </button>
              )}
              <button
                type="button"
                disabled={!dirty || !!busy || draftOutdated || readOnly}
                onClick={() => void review(false)}
              >
                保存草稿
              </button>
              <button
                type="button"
                className="editorial-btn editorial-btn--primary"
                disabled={
                  !!busy ||
                  readOnly ||
                  draftOutdated ||
                  selectedCount === 0
                }
                onClick={() => void review(true)}
              >
                确认并应用
              </button>
            </footer>
          )}
        </section>
        </div>, portalHost
      ) : null,
    editor:
      editor && anchor && portalHost
        ? createPortal(
            <div
              className={styles.editorBackdrop}
              onKeyDown={(e) => {
                e.stopPropagation();
                if (e.key === "Escape" && !busy) {
                  e.preventDefault();
                  setEditor(null);
                }
                trapTab(e);
              }}
            >
              <section
                ref={editorElement}
                className={styles.editor}
                role="dialog"
                aria-modal="true"
                aria-label="编辑发言人物"
              >
                <h3>编辑发言人物</h3>
                <p>
                  {readingSpeaker(anchor)} · 片段 {anchor.order}
                </p>
                <label>
                  选择本集人物
                  <select
                    value={editor.personId}
                    disabled={!!busy}
                    onChange={(e) => {
                      const id = Number(e.target.value);
                      const person = people?.people.find((p) => p.id === id);
                      setEditor({
                        ...editor,
                        personId: id,
                        name: person?.display_name ?? "",
                      });
                    }}
                  >
                    <option value={0}>输入新姓名或称呼</option>
                    {people?.people.map((p) => (
                      <option key={p.id} value={p.id}>
                        {p.display_name} · 人物 {p.id}
                      </option>
                    ))}
                  </select>
                </label>
                <label>
                  姓名或称呼
                  <input
                    autoFocus
                    aria-label="姓名或称呼"
                    value={editor.name}
                    maxLength={200}
                    disabled={!!busy}
                    onChange={(e) =>
                      setEditor({ ...editor, name: e.target.value })
                    }
                  />
                </label>
                <fieldset>
                  <legend>应用范围</legend>
                  {[
                    [reading ? "reading" : "speaker", "该说话人的全部发言"],
                    ["fragment", "仅此段"],
                  ].map(([value, label]) => (
                    <label key={value}>
                      <input
                        type="radio"
                        name="speaker-scope"
                        checked={editor.scope === value}
                        disabled={!!busy}
                        onChange={() => setEditor({ ...editor, scope: value })}
                      />
                      {label}
                    </label>
                  ))}
                </fieldset>
                <p>将更新本集 {count} 段发言的归属。</p>
                {reading && <>
                  {editor.scope === "reading" && <p>保留已单独纠正、解除或确认给其他人的发言。</p>}
                  <ReadingPreview group={preview} nameFor={nameFor} locate={order => {
                    setEditor(null);
                    locateFromPanel(order);
                  }} />
                  {editor.scope === "reading" && byOrder.has(anchor.order) && <p>解除匹配仅影响其中 {clearPreview.length} 条已确认发言。</p>}
                </>}
                {error && (
                  <p role="alert" className={styles.error}>
                    {error}
                  </p>
                )}
                <div className={styles.actions}>
                  <button
                    type="button"
                    disabled={!!busy}
                    onClick={() => setEditor(null)}
                  >
                    取消
                  </button>
                  <button
                    type="button"
                    disabled={
                      !!busy ||
                      !clearPreview.length || !applied.some((a) => a.fragment_order === editor.order)
                    }
                    onClick={() => void saveManual(true)}
                  >
                    解除匹配
                  </button>
                  <button
                    type="button"
                    className="editorial-btn editorial-btn--primary"
                    disabled={!!busy || !editor.name.trim() || !people || !count}
                    onClick={() => void saveManual()}
                  >
                    确认应用
                  </button>
                </div>
              </section>
            </div>,
            portalHost,
          )
        : null,
  };
}

"use client";

import ReportCoverage, { isOlderPublication } from "@/components/reports/ReportCoverage";
import DiscoveryEpisodeCover from "./DiscoveryEpisodeCover";
import EditorialTitle from "@/components/layout/EditorialTitle";
import {
  useCallback,
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  type CSSProperties,
  type KeyboardEvent,
  type MouseEvent,
} from "react";
import useSWR from "swr";
import {
  IconAdjustmentsHorizontal,
  IconBookmarkFilled,
  IconBookmarkPlus,
  IconChevronLeft,
  IconChevronRight,
  IconChevronDown,
  IconHistory,
  IconSearch,
  IconX,
} from "@tabler/icons-react";
import { acquireDocumentScrollLock } from "@/lib/documentScrollLock";
import { closeTo, positiveID, singleParam, updateQuery, useLocationHref } from "@/lib/navigation";
import { useEditorialLoadingHint } from "@/hooks/useEditorialLoadingStage";
import EditorialLoadingHint from "@/components/ui/EditorialLoadingHint";
import EpisodeLink from "@/components/episodes/EpisodeLink";
import { OriginalEpisodeActions } from "@/components/common/OriginalEpisodeActions";
import MarkdownViewer from "@/components/workflows/MarkdownViewer";
import {
  DISCOVERY_REPORT_HISTORY_PATH,
  fetchHomepageReports,
  fetchHomepageReportDetail,
  fetchHomepageReportByJob,
  formatReportDay,
  formatReportDate,
  formatReportTime,
  reportDayKey,
  reportTypeLabel,
} from "@/lib/discoveryReports";
import {
  buildWorkflowFilterOptions,
  filterReportsByWorkflowSelection,
  workflowOptionMatchesKeyword,
  type WorkflowFilterOption,
} from "@/lib/homepageReportWorkflowFilter";
import {
  originalEpisodeAccessText,
  planOriginalEpisodeAccess,
} from "@/lib/originalEpisodeOpen";
import { stripReportSystemMetadata } from "@/lib/reportStats";
import { getReportOpening } from "@/lib/discoveryReportOpening";
import { useReportTypography } from "@/components/reports/useReportTypography";
import type {
  DiscoveryConsumptionResponse,
  HomepageReport,
  HomepageReportEpisode,
  QueueState,
  TriageDecisionResponse,
  TriageDecisionState,
} from "@/types/discovery";

export type InitialRequestedReport = { jobID: number } & (
  | { report: HomepageReport; failure?: never }
  | { report?: never; failure: "not-found" | "unavailable" }
);

export interface WorkflowReportWorkbenchProps {
  todayReports: HomepageReport[];
  initialHref?: string;
  initialRequestedReport?: InitialRequestedReport;
  historyReports?: HomepageReport[];
  latestReports?: HomepageReport[];
  loadHistory?: boolean;
  timezone?: string;
  onDecision?: (
    episodeID: number,
    state: TriageDecisionState,
  ) => Promise<TriageDecisionResponse>;
  decisionOverrides?: Record<number, TriageDecisionState>;
  consumptionOverrides?: Record<number, DiscoveryConsumptionResponse>;
  failed?: boolean;
  loading?: boolean;
  onRetry?: () => void;
}

const queueLabels: Record<QueueState, string> = {
  inbox: "Inbox",
  focus: "Focus",
  someday: "Someday",
  done: "Done",
};

function episodeMeta(episode: HomepageReportEpisode) {
  const parts: string[] = [];
  if (episode.episode_no) parts.push(`第 ${episode.episode_no} 期`);
  if (episode.duration && episode.duration > 0) {
    parts.push(`${Math.round(episode.duration / 60)} 分钟`);
  }
  return parts.join(" · ");
}

function episodeShowNotesPreview(episode: HomepageReportEpisode) {
  return (episode.context || episode.excerpt || "").trim();
}

function reportDisplayTitle(report: HomepageReport): string {
  const workflowName = report.workflow_name?.trim();
  if (workflowName) return workflowName;
  const title = report.title?.trim();
  if (title) return title;
  return "工作流报告";
}

function formatTokenCount(tokens: number): string {
  if (tokens < 1000) return String(tokens);
  if (tokens < 1000000) return `${(tokens / 1000).toFixed(1)}K`;
  return `${(tokens / 1000000).toFixed(1)}M`;
}

function reportMetadataLine(report: HomepageReport, timezone?: string): string {
  const parts = [
    reportTypeLabel(report.report_type),
    formatReportDate(report.completed_at, timezone),
  ];
  const stats = report.report_stats;
  if (stats) {
    parts.push(`${stats.podcasts_count} 个节目 / ${stats.episodes_count} 集`);
    if (stats.tokens_status !== "unused") {
      parts.push(
        stats.tokens_status === "known" && stats.tokens != null && stats.tokens > 0
          ? `${formatTokenCount(stats.tokens)}\u00a0Token`
          : "Token\u00a0未知",
      );
    }
    if (
      stats.tokens_status === "unused" ||
      stats.ai_status === "incomplete" ||
      stats.ai_status === "not_generated"
    ) {
      if (!["pending", "uncertain", "failed"].includes(report.coverage?.summary ?? "")) parts.push(stats.ai_status_label);
    }
  }
  return parts.join(" · ");
}

function stripLeadingMarkdownH1(content: string): string {
  const match = content.match(
    /^(?:[ \t]*\r?\n)* {0,3}#[ \t]+[^\r\n]+(?:\r?\n+|$)/,
  );
  if (!match) return content;
  return content.slice(match[0].length);
}

function reportMarkdown(report: HomepageReport) {
  return stripReportSystemMetadata(stripLeadingMarkdownH1(report.content || ""))
    .replace(/^\s*#{1,6}[ \t]+(?:🤖[ \t]*)?AI[ \t]*智能摘要[ \t]*(?:\r?\n|$)/, "")
    .replace(/^\s*#{1,6}[ \t]+播客内容分析报告[ \t]*(?:\r?\n|$)/, "");
}

function isTypingTarget(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) return false;
  if (target.isContentEditable) return true;
  const tag = target.tagName;
  return tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT";
}

const noReports: HomepageReport[] = [];
const reportNotFound = "报告不存在或尚未发布。";
const reportUnavailable = "报告读取失败，请重试。";

// #714：报告等待态与完成态同一版式。折叠态（手机）预留标题与操作行，
// 桌面另预留报告开头（标题行与首批单集行），正文按真实长度自然接续。
// 约持续 1s 后在操作行位置补「正在读取报告…」，不新增一行挤动正文。
export function HomepageReportLoading() {
  const hintReady = useEditorialLoadingHint(true);
  return (
    <section
      className="workflow-report-workbench is-loading is-skeleton"
      aria-label="正在读取精选报告"
      aria-busy="true"
      data-mobile-expanded="false"
    >
      <header className="workflow-report-header">
        <div className="workflow-report-header-copy editorial-title-group">
          <p className="workflow-report-kicker">CURATED REPORTS</p>
          <h2 className="editorial-section-title">精选报告</h2>
        </div>
        {/* 操作位沿用真实按钮的盒模型与分组（静态、不可交互），折行
            行为与完成态一致；提示占用「展开报告」的位置，不新增一行。
            桌面提示与手机提示互斥显示（display:none 侧对读屏不可见）。 */}
        <div className="workflow-report-header-actions">
          {hintReady ? (
            <>
              <EditorialLoadingHint className="workflow-report-skeleton-hint is-desktop-hint">
                正在读取报告…
              </EditorialLoadingHint>
              <span className="workflow-report-mobile-toggle is-mock is-mobile-hint" aria-hidden="true">
                <EditorialLoadingHint announce={false}>正在读取…</EditorialLoadingHint>
              </span>
            </>
          ) : (
            <span className="workflow-report-mobile-toggle is-mock" aria-hidden="true">
              <span className="editorial-skeleton-note" style={{ width: 72 }} />
            </span>
          )}
          <span className="workflow-report-history-actions is-mock" aria-hidden="true">
            <span className="editorial-quiet-action workflow-report-history-trigger">
              <IconHistory size={18} aria-hidden />
              往期
            </span>
            <span className="workflow-report-switchers">
              <span className="editorial-quiet-action editorial-quiet-action--icon">
                <IconChevronLeft size={20} aria-hidden />
              </span>
              <span className="workflow-report-position">— / —</span>
              <span className="editorial-quiet-action editorial-quiet-action--icon">
                <IconChevronRight size={20} aria-hidden />
              </span>
            </span>
          </span>
        </div>
      </header>
      <div className="workflow-report-preview workflow-report-skeleton-preview" aria-hidden="true">
        <div className="workflow-report-title">
          <span className="editorial-skeleton-line workflow-report-skeleton-title" />
          <span className="editorial-skeleton-note workflow-report-skeleton-meta" />
        </div>
        <div className="workflow-report-episodes">
          {[0, 1].map((row) => (
            <div className="workflow-report-skeleton-episode" key={row}>
              <div className="workflow-report-skeleton-episode-copy">
                <span className="editorial-skeleton-note is-wide" />
                <span className="editorial-skeleton-line" />
              </div>
              <span className="discovery-list-cover is-skeleton" />
            </div>
          ))}
        </div>
        <div className="workflow-report-body workflow-report-skeleton-body">
          <span className="editorial-skeleton-note" style={{ width: "94%" }} />
          <span className="editorial-skeleton-note" style={{ width: "62%" }} />
        </div>
      </div>
    </section>
  );
}

export default function WorkflowReportWorkbench({
  todayReports,
  initialHref = "",
  initialRequestedReport,
  historyReports: initialHistory = noReports,
  latestReports,
  loadHistory = false,
  timezone,
  onDecision,
  decisionOverrides,
  consumptionOverrides,
  failed = false,
  loading = false,
  onRetry,
}: WorkflowReportWorkbenchProps) {
  const href = useLocationHref() || initialHref;
  const query = useMemo(() => new URL(href || "/discovery", "http://navigation.local").searchParams, [href]);
  const requestedJob = positiveID(singleParam(query, "report"));
  const historyOpen = singleParam(query, "report_history") === "1";
  const { data: history, error: historyError, isValidating: historyValidating, mutate: retryHistory } = useSWR(
    historyOpen && loadHistory ? DISCOVERY_REPORT_HISTORY_PATH : null,
    fetchHomepageReports,
    { revalidateOnFocus: false, shouldRetryOnError: false },
  );
  const historyRows = loadHistory ? history?.history ?? noReports : initialHistory;
  const [requestedDetails, setRequestedDetails] = useState<Record<number, HomepageReport>>({});
  const [reportRetry, setReportRetry] = useState(0);
  const [historyDayDetails, setHistoryDayDetails] = useState<
    Record<number, HomepageReport>
  >({});
  const [latestHistoryLoading, setLatestHistoryLoading] = useState(false);
  const [latestHistoryLoadError, setLatestHistoryLoadError] = useState("");
  const [historyLoading, setHistoryLoading] = useState(false);
  const [historyLoadError, setHistoryLoadError] = useState("");
  const workflowFilterIds = useMemo(() => new Set(query.getAll("workflow").map(positiveID).filter((id): id is number => id !== null)), [query]);
  const setWorkflowFilterIds = (ids: Set<number>) => updateQuery({ workflow: [...ids].sort((a,b) => a-b).map(String) });
  useEffect(() => {
    const patch: Record<string, string[] | string | null> = {};
    const sorted = [...workflowFilterIds].sort((a,b) => a-b).map(String);
    if (JSON.stringify(query.getAll("workflow")) !== JSON.stringify(sorted)) patch.workflow = sorted;
    if (query.has("report_history") && singleParam(query, "report_history") !== "1") patch.report_history = null;
    if (Object.keys(patch).length) updateQuery(patch, true);
  }, [query, workflowFilterIds]);
  const [expandedEpisodeIDs, setExpandedEpisodeIDs] = useState<Set<number>>(
    () => new Set(),
  );
  const [mobileReportExpanded, setMobileReportExpanded] = useState<boolean | null>(null);
  const [expandedBodyReportID, setExpandedBodyReportID] = useState<number | null>(null);
  const reportBodyRef = useRef<HTMLDivElement>(null);
  const readingButtonRef = useRef<HTMLButtonElement>(null);
  const previewButtonTop = useRef<number | null>(null);
  const [desktop, setDesktop] = useState(false);
  useEffect(() => {
    const media = window.matchMedia?.("(min-width: 901px)");
    if (!media) return;
    const sync = () => setDesktop(media.matches);
    sync();
    media.addEventListener("change", sync);
    return () => media.removeEventListener("change", sync);
  }, []);
  const reportExpanded = mobileReportExpanded ?? query.has("report");
  useEffect(() => setMobileReportExpanded(null), [requestedJob]);
  const [savingEpisodeID, setSavingEpisodeID] = useState<number | null>(null);
  const [decisionError, setDecisionError] = useState("");
  const [localDecisions, setLocalDecisions] = useState<
    Record<number, TriageDecisionState>
  >({});
  const [localQueues, setLocalQueues] = useState<
    Record<number, QueueState | null>
  >({});
  const previewID = useId();
  const defaultReportBeforeHistory = useRef<number | null>(null);
  const historyTriggerRef = useRef<HTMLButtonElement>(null);

  const [refreshed, setRefreshed] = useState<Record<number, HomepageReport>>({});
  const historyReports = useMemo(() => historyRows.map((row) => {
    const candidates = [refreshed[row.id], requestedDetails[row.job_id], historyDayDetails[row.id],
      initialRequestedReport?.report, todayReports.find((report) => report.id === row.id)];
    return candidates.reduce<HomepageReport>((latest, candidate) =>
      candidate?.id === row.id && candidate.job_id === row.job_id && isOlderPublication(latest.coverage, candidate.coverage)
        ? candidate : latest, row);
  }), [historyRows, refreshed, requestedDetails, historyDayDetails, initialRequestedReport, todayReports]);
  const hasToday = todayReports.length > 0;
  const workflowFilterOptions = useMemo(
    () => buildWorkflowFilterOptions(historyReports),
    [historyReports],
  );
  const effectiveWorkflowFilterIds = workflowFilterIds;
  const filteredHistoryReports = useMemo(
    () =>
      filterReportsByWorkflowSelection(
        historyReports,
        effectiveWorkflowFilterIds,
      ),
    [historyReports, effectiveWorkflowFilterIds],
  );

  const latestHistoryDay = initialHistory[0]
    ? reportDayKey(initialHistory[0].completed_at, timezone)
    : "";
  const latestHistoryDayReports = latestHistoryDay
    ? initialHistory.filter(
        (report) =>
          reportDayKey(report.completed_at, timezone) === latestHistoryDay,
      )
    : [];
  const initialDefaultReports = hasToday ? todayReports : latestReports ?? latestHistoryDayReports;
  const defaultReports = initialDefaultReports.map((report) =>
      report.opening_only || report.metadata_only ? historyDayDetails[report.id] ?? report : report,
    );

  const knownReport = defaultReports.find((report) => report.job_id === requestedJob)
    ?? historyReports.find((report) => report.job_id === requestedJob);
  const initialSelection = initialRequestedReport?.jobID === requestedJob
    ? initialRequestedReport
    : undefined;
  const cachedReport = requestedJob
    ? requestedDetails[requestedJob] ?? initialSelection?.report ?? knownReport
    : undefined;
  const requestedReport = knownReport && isOlderPublication(cachedReport?.coverage, knownReport.coverage)
    ? knownReport : cachedReport;
  const activeIndex = requestedJob ? defaultReports.findIndex((report) => report.job_id === requestedJob) : 0;
  const historySelection = requestedJob && activeIndex < 0 ? requestedReport ?? null : null;
  const safeIndex = Math.max(activeIndex, 0);
  const selectedReport = query.has("report") ? requestedReport ?? null : defaultReports[safeIndex] ?? null;
  const reportId = selectedReport?.id;
  const refreshedReport = reportId ? refreshed[reportId] : undefined;
  const activeReport = refreshedReport && !isOlderPublication(refreshedReport.coverage, selectedReport?.coverage)
    ? refreshedReport : selectedReport;
  const trackRevision = Boolean(selectedReport?.coverage);
  useEffect(() => {
    if (!reportId || !trackRevision) return;
    const controller = new AbortController();
    const refresh = async () => {
      if (document.hidden) return;
      try {
        const next = await fetchHomepageReportDetail(reportId, { signal: controller.signal });
        if (controller.signal.aborted || next.id !== reportId || next.job_id !== selectedReport?.job_id || next.metadata_only || next.opening_only) return;
        setRefreshed((current) => {
          const prior = current[reportId] ?? selectedReport;
          if (isOlderPublication(next.coverage, prior?.coverage)) return current;
          return { ...current, [reportId]: next };
        });
      } catch {
        // Keep the last complete body and its matching header together.
      }
    };
    const timer = window.setInterval(refresh, 30000);
    document.addEventListener("visibilitychange", refresh);
    return () => {
      controller.abort();
      window.clearInterval(timer);
      document.removeEventListener("visibilitychange", refresh);
    };
  }, [reportId, trackRevision, selectedReport]);
  const canSwitch = !historySelection && activeIndex >= 0 && defaultReports.length > 1;
  const knownReportId = requestedReport?.id;
  const needsRequestedDetail = Boolean(
    requestedJob && (!requestedReport || requestedReport.metadata_only || requestedReport.opening_only),
  );
  const initialLoadError = needsRequestedDetail && reportRetry === 0 && initialSelection?.failure
    ? initialSelection.failure === "not-found" ? reportNotFound : reportUnavailable
    : "";
  const requestedReportError = historyLoadError || initialLoadError;
  useEffect(() => {
    setHistoryLoadError("");
    if (!requestedJob || !needsRequestedDetail || initialLoadError) {
      setHistoryLoading(false);
      return;
    }
    let active = true;
    setHistoryLoading(true);
    const request = knownReportId
      ? fetchHomepageReportDetail(knownReportId)
      : fetchHomepageReportByJob(requestedJob);
    request.then((report) => {
      if (report.job_id !== requestedJob) throw new Error("报告执行归属不匹配");
      if (active) setRequestedDetails((current) => ({ ...current, [requestedJob]: report }));
    }).catch((error: { response?: { status?: number } }) => {
      if (active) setHistoryLoadError(error.response?.status === 404 ? reportNotFound : reportUnavailable);
    }).finally(() => { if (active) setHistoryLoading(false); });
    return () => { active = false; };
  }, [requestedJob, needsRequestedDetail, knownReportId, reportRetry, initialLoadError]);

  const defaultBodyId = !requestedJob && activeReport &&
    (activeReport.opening_only || (!hasToday && activeReport.metadata_only))
    ? activeReport.id
    : undefined;
  const openingOnly = Boolean(activeReport?.opening_only);
  useEffect(() => {
    setLatestHistoryLoadError("");
    if (!defaultBodyId) {
      setLatestHistoryLoading(false);
      return;
    }

    let cancelled = false;
    setLatestHistoryLoading(true);
    const loadBody = () => {
      void fetchHomepageReportDetail(defaultBodyId)
        .then((report) => {
          if (!cancelled) setHistoryDayDetails((current) => ({ ...current, [report.id]: report }));
        })
        .catch(() => {
          if (!cancelled) setLatestHistoryLoadError("报告正文暂时无法完整读取。");
        })
        .finally(() => {
          if (!cancelled) setLatestHistoryLoading(false);
        });
    };

    // Keep the opening readable before downloading the remaining body.
    let followingFrame: number | undefined;
    const firstFrame = openingOnly ? requestAnimationFrame(() => {
      followingFrame = requestAnimationFrame(loadBody);
    }) : undefined;
    if (!openingOnly) loadBody();

    return () => {
      cancelled = true;
      if (firstFrame !== undefined) cancelAnimationFrame(firstFrame);
      if (followingFrame !== undefined) cancelAnimationFrame(followingFrame);
    };
  }, [defaultBodyId, openingOnly, reportRetry]);

  useEffect(() => {
    setExpandedEpisodeIDs(new Set());
  }, [safeIndex, historySelection?.id]);

  const resolveDecision = useCallback(
    (episode: HomepageReportEpisode): TriageDecisionState => {
      if (decisionOverrides?.[episode.episode_id]) {
        return decisionOverrides[episode.episode_id];
      }
      if (localDecisions[episode.episode_id]) {
        return localDecisions[episode.episode_id];
      }
      return episode.decision_state || "pending";
    },
    [decisionOverrides, localDecisions],
  );

  const resolveQueue = useCallback(
    (episode: HomepageReportEpisode): QueueState | null => {
      if (episode.episode_id in localQueues) {
        return localQueues[episode.episode_id] ?? null;
      }
      const override = consumptionOverrides?.[episode.episode_id];
      if (override) return override.queue_state;
      if (episode.queue_state) return episode.queue_state;
      return resolveDecision(episode) === "shortlisted" ? "inbox" : null;
    },
    [consumptionOverrides, localQueues, resolveDecision],
  );

  const selectReport = (index: number) => {
    if (!canSwitch) return;
    const next = Math.min(Math.max(index, 0), defaultReports.length - 1);
    if (next === safeIndex) return;
    updateQuery({ report: String(defaultReports[next].job_id) });
  };

  const goPrev = () => selectReport(safeIndex - 1);
  const goNext = () => selectReport(safeIndex + 1);

  const handleWorkbenchKeyDown = (event: KeyboardEvent<HTMLElement>) => {
    if (historyOpen || !canSwitch || isTypingTarget(event.target)) return;
    if (event.key === "ArrowLeft") {
      event.preventDefault();
      goPrev();
    } else if (event.key === "ArrowRight") {
      event.preventDefault();
      goNext();
    }
  };

  const toggleExpand = (episodeID: number) => {
    setExpandedEpisodeIDs((current) => {
      const next = new Set(current);
      if (next.has(episodeID)) next.delete(episodeID);
      else next.add(episodeID);
      return next;
    });
  };

  const toggleInbox = async (
    event: MouseEvent<HTMLButtonElement>,
    episode: HomepageReportEpisode,
  ) => {
    event.preventDefault();
    event.stopPropagation();
    if (!onDecision || savingEpisodeID !== null) return;

    const previousDecision = resolveDecision(episode);
    const previousQueue = resolveQueue(episode);
    if (previousQueue && previousQueue !== "inbox") return;
    const removing = previousQueue === "inbox";
    const nextDecision = removing ? "pending" : "shortlisted";
    const nextQueue = removing ? null : "inbox";
    setDecisionError("");
    setSavingEpisodeID(episode.episode_id);
    setLocalDecisions((map) => ({
      ...map,
      [episode.episode_id]: nextDecision,
    }));
    setLocalQueues((map) => ({
      ...map,
      [episode.episode_id]: nextQueue,
    }));

    try {
      const result = await onDecision(episode.episode_id, nextDecision);
      setLocalDecisions((map) => ({
        ...map,
        [episode.episode_id]: result.state,
      }));
      setLocalQueues((map) => {
        const next = { ...map };
        delete next[episode.episode_id];
        return next;
      });
    } catch {
      setLocalDecisions((map) => ({
        ...map,
        [episode.episode_id]: previousDecision,
      }));
      setLocalQueues((map) => ({
        ...map,
        [episode.episode_id]: previousQueue,
      }));
      setDecisionError(
        removing
          ? "移除失败，已恢复原状态，可重试。"
          : "收集失败，已恢复原状态，可重试。",
      );
    } finally {
      setSavingEpisodeID(null);
    }
  };

  const openHistory = () => {
    if (!historySelection) defaultReportBeforeHistory.current = activeReport?.job_id ?? null;
    updateQuery({ report_history: "1" });
  };

  const closeHistory = useCallback(() => {
    const parent = new URL(window.location.href);
    parent.searchParams.delete("report_history");
    closeTo(parent.pathname + parent.search + parent.hash);
    // Restore focus to trigger after close (#94).
    requestAnimationFrame(() => {
      historyTriggerRef.current?.focus({ preventScroll: true });
    });
  }, []);

  const toggleWorkflowFilterSelection = (
    workflowId: number,
    checked: boolean,
  ) => {
    const next = new Set(workflowFilterIds);
    if (checked) next.add(workflowId); else next.delete(workflowId);
    setWorkflowFilterIds(next);
  };

  const clearWorkflowFilterSelection = () => {
    setWorkflowFilterIds(new Set());
  };

  const pickHistoryReport = (report: HomepageReport) => {
    setRequestedDetails((current) => ({
      ...current,
      [report.job_id]: current[report.job_id] ?? report,
    }));
    updateQuery({ report: String(report.job_id), report_history: null });
    requestAnimationFrame(() => historyTriggerRef.current?.focus({ preventScroll: true }));
  };
  const clearHistorySelection = () => updateQuery({ report: defaultReportBeforeHistory.current ? String(defaultReportBeforeHistory.current) : null });

  const historyFilter = {
    options: workflowFilterOptions,
    selectedIds: effectiveWorkflowFilterIds,
    onToggleSelection: toggleWorkflowFilterSelection,
    onClearSelection: clearWorkflowFilterSelection,
  };

  const historyDrawer = historyOpen ? (
    <HistoryDrawer
      reports={filteredHistoryReports}
      currentReportId={historySelection?.id}
      timezone={timezone}
      onClose={closeHistory}
      onSelect={pickHistoryReport}
      filter={historyFilter}
      loading={loadHistory && !history && (historyValidating || !historyError)}
      onRetry={historyError && !historyValidating && !history ? () => void retryHistory() : undefined}
    />
  ) : null;

  const hasAvailableReport = defaultReports.length > 0;
  const [openedReportId, setOpenedReportId] = useState<number>();
  const initialOpening = initialDefaultReports.find(
    (report) => report.id === activeReport?.id && report.opening_only && !isOlderPublication(report.coverage, activeReport.coverage),
  );
  const stagedOpening = useMemo(
    () => activeReport && openedReportId !== activeReport.id
      ? initialOpening ?? (requestedJob ? getReportOpening(activeReport) : null)
      : null,
    [initialOpening, requestedJob, activeReport, openedReportId],
  );
  const nextPreview = stagedOpening ?? activeReport;
  const typography = useReportTypography(
    nextPreview,
    nextPreview
      ? [reportDisplayTitle(nextPreview), ...nextPreview.episodes.map((episode) => episode.episode_title)].join("\n")
      : "",
    nextPreview
      ? [reportMarkdown(nextPreview), ...nextPreview.episodes.map((episode) => episode.podcast_title)].join("\n")
      : "",
  );
  useEffect(() => {
    if (!stagedOpening || typography.pending) return;
    let followingFrame: number | undefined;
    const firstFrame = requestAnimationFrame(() => {
      followingFrame = requestAnimationFrame(() => setOpenedReportId(stagedOpening.id));
    });
    return () => {
      cancelAnimationFrame(firstFrame);
      if (followingFrame !== undefined) cancelAnimationFrame(followingFrame);
    };
  }, [stagedOpening, typography.pending]);

  if (loading && !hasAvailableReport && !failed && !query.has("report") && !historyOpen) {
    return <HomepageReportLoading />;
  }

  if (failed && !hasAvailableReport && !query.has("report") && !historyOpen) {
    return (
      <section
        className="workflow-report-workbench is-error"
        aria-label="精选报告"
        role="alert"
      >
        <div className="workflow-report-error">
          <span>
            <strong>精选报告暂时无法读取</strong>
            <small>最近更新仍可继续使用。</small>
          </span>
          {onRetry && (
            <button type="button" onClick={onRetry}>
              重新尝试
            </button>
          )}
        </div>
      </section>
    );
  }

  if (!activeReport) {
    if (!query.has("report")) return historyDrawer;
    return <section aria-label="精选报告"><p role={requestedReportError || !requestedJob ? "alert" : "status"}>{!requestedJob ? "报告地址无效，无法定位。" : requestedReportError || "正在读取指定报告…"}</p>{requestedJob && <button onClick={() => setReportRetry((value) => value + 1)}>重试读取报告</button>}<button onClick={clearHistorySelection}>查看默认报告</button>{historyDrawer}</section>;
  }

  const previewReport = typography.report ?? activeReport;
  const waitForFonts = typography.pending && !requestedJob;
  const hasEpisodes = previewReport.episodes.length > 0;
  const reportTitle = reportDisplayTitle(previewReport);
  const reportMeta = reportMetadataLine(previewReport, timezone);
  const previewBodyMarkdown = reportMarkdown(previewReport);
  const canContinueReading = previewBodyMarkdown.length > 800 &&
    /\n[\t ]*\n\S/.test(previewBodyMarkdown.trim());
  const showFullBody = expandedBodyReportID === activeReport.id;
  const reportBodyID = `${previewID}-body`;

  const readingLabel = showFullBody ? "收起正文" : "继续阅读完整报告";
  const readingButton = canContinueReading && !previewReport.opening_only && (
    <button
      ref={readingButtonRef}
      type="button"
      className="editorial-quiet-action workflow-report-continue"
      aria-expanded={showFullBody}
      aria-controls={reportBodyID}
      aria-label={desktop ? readingLabel : undefined}
      onClick={(event) => {
        if (!desktop) {
          const body = reportBodyRef.current;
          body?.focus({ preventScroll: true });
          setExpandedBodyReportID(showFullBody ? null : activeReport.id);
          if (showFullBody) {
            requestAnimationFrame(() => body?.scrollIntoView({ block: "nearest" }));
          }
          return;
        }

        if (!showFullBody) previewButtonTop.current = event.currentTarget.getBoundingClientRect().top;
        setExpandedBodyReportID(showFullBody ? null : activeReport.id);
        requestAnimationFrame(() => {
          const button = readingButtonRef.current;
          if (!button) return;
          button.focus({ preventScroll: true });
          if (!showFullBody) return;

          // Restore the trigger's viewport position after the full text has been removed.
          const top = previewButtonTop.current;
          if (top === null) {
            reportBodyRef.current?.scrollIntoView({ block: "nearest" });
          } else {
            window.scrollBy({ top: button.getBoundingClientRect().top - top, behavior: "instant" });
          }
          previewButtonTop.current = null;
        });
      }}
    >
      {desktop ? (showFullBody ? "收起" : "展开") : readingLabel}
      <IconChevronDown size={16} aria-hidden="true" />
    </button>
  );

  return (
    <section
      className="workflow-report-workbench"
      data-mobile-expanded={reportExpanded}
      aria-label="精选报告"
      tabIndex={canSwitch && !historyOpen ? 0 : undefined}
      onKeyDown={handleWorkbenchKeyDown}
    >
      <header className="workflow-report-header">
        <div className="workflow-report-header-copy editorial-title-group">
          <p className="workflow-report-kicker">CURATED REPORTS</p>
          <h2 className="editorial-section-title">精选报告</h2>
        </div>
        <div className="workflow-report-header-actions">
          <button
            type="button"
            className="workflow-report-mobile-toggle"
            aria-controls={previewID}
            aria-expanded={reportExpanded}
            onClick={() => setMobileReportExpanded(!reportExpanded)}
          >
            <IconChevronDown
              size={18}
              aria-hidden
              className={reportExpanded ? "is-open" : ""}
            />
            {reportExpanded ? "收起报告" : "展开报告"}
          </button>
          {historySelection && (
            <button
              type="button"
              className="workflow-report-back-today"
              onClick={clearHistorySelection}
            >
              {hasToday ? "回到今日" : "回到最新"}
            </button>
          )}
          <div className="workflow-report-history-actions">
            <button
              ref={historyTriggerRef}
              type="button"
              className="editorial-quiet-action workflow-report-history-trigger"
              onClick={openHistory}
              aria-haspopup="dialog"
              aria-expanded={historyOpen}
            >
              <IconHistory size={18} aria-hidden />
              往期
            </button>
            {canSwitch && (
              <div
                className="workflow-report-switchers"
                role="group"
                aria-label="按完成时间浏览报告"
              >
                <button
                  type="button"
                  className="editorial-quiet-action editorial-quiet-action--icon"
                  onClick={goPrev}
                  disabled={safeIndex <= 0}
                  aria-label="查看更新一份报告"
                  title="查看更新一份报告"
                >
                  <IconChevronLeft size={20} aria-hidden />
                </button>
                <span
                  className="workflow-report-position"
                  role="status"
                  aria-live="polite"
                  aria-atomic="true"
                >
                  {safeIndex + 1} / {defaultReports.length}
                </span>
                <button
                  type="button"
                  className="editorial-quiet-action editorial-quiet-action--icon"
                  onClick={goNext}
                  disabled={safeIndex >= defaultReports.length - 1}
                  aria-label="查看更早一份报告"
                  title="查看更早一份报告"
                >
                  <IconChevronRight size={20} aria-hidden />
                </button>
              </div>
            )}
          </div>
        </div>
      </header>

      {decisionError && (
        <div className="workflow-report-inline-error" role="alert">
          {decisionError}
        </div>
      )}
      {latestHistoryLoadError && (
        <div className="workflow-report-inline-error" role="alert">
          {latestHistoryLoadError}
          <button onClick={() => setReportRetry((value) => value + 1)}>重试读取报告</button>
        </div>
      )}
      <div
        id={previewID}
        className="workflow-report-preview"
        data-font-pending={waitForFonts || undefined}
        style={{
          "--report-wenkai": typography.fontFamily,
          "--report-newsreader": typography.newsreader,
        } as CSSProperties}
      >
        {waitForFonts && (
          <p className="workflow-report-font-status" role="status">正在准备报告排版…</p>
        )}
        <div className="workflow-report-title">
          {requestedJob ? (
            <h3 className="workflow-report-heading type-section-title">{reportTitle}</h3>
          ) : (
            <EditorialTitle as="h3" className="workflow-report-heading type-section-title">
              {reportTitle}
            </EditorialTitle>
          )}
          <p className="workflow-report-heading-meta">{reportMeta}</p>
              <ReportCoverage value={previewReport.coverage} />
        </div>

        {requestedReportError && (
          <div className="workflow-report-inline-error" role="alert">
            {requestedReportError}<button onClick={() => setReportRetry((value) => value + 1)}>重试读取报告</button>
          </div>
        )}
        {latestHistoryLoading && !openingOnly && activeReport.metadata_only && (
          <p className="workflow-report-history-loading" role="status">正在加载报告正文…</p>
        )}
        {historyLoading && needsRequestedDetail && (
          <p className="workflow-report-history-loading" role="status">正在加载往期报告…</p>
        )}

        {hasEpisodes && (
          <div className="workflow-report-episodes" aria-label="报告单集">
            {previewReport.episodes.map((episode) => {
              const expanded = expandedEpisodeIDs.has(episode.episode_id);
              const queue = resolveQueue(episode);
              const saving = savingEpisodeID === episode.episode_id;
              const collectLabel =
                queue === "inbox"
                  ? "从 Inbox 移除"
                  : queue
                    ? `已在 ${queueLabels[queue]}`
                    : "收集到 Inbox";
              const showNotesPreview = episodeShowNotesPreview(episode);
              const originalAccess = planOriginalEpisodeAccess(episode.link);

              return (
                <article
                  key={`${activeReport.id}-${episode.episode_id}-${episode.order}`}
                  className={`workflow-report-episode ${expanded ? "is-expanded" : ""}`}
                >
                  {/* Navigation, expansion and collection are independent controls. */}
                  <div className="workflow-report-episode-row">
                    <EpisodeLink
                      className="workflow-report-episode-main"
                      episodeID={episode.episode_id}
                      source={`report-${activeReport.job_id}`}
                      href={`/episodes/${episode.episode_id}?from=discovery`}
                    >
                      <DiscoveryEpisodeCover
                        episode={episode}
                        className="workflow-report-episode-cover"
                        sizes="(max-width: 767px) 40px, 56px"
                      />
                      <div className="workflow-report-episode-copy">
                        <p className="workflow-report-episode-podcast">
                          {episode.podcast_title}
                        </p>
                        <h3 className="workflow-report-episode-title">
                          {episode.episode_title}
                        </h3>
                        {episodeMeta(episode) && (
                          <p className="workflow-report-episode-meta">
                            {episodeMeta(episode)}
                          </p>
                        )}
                      </div>
                    </EpisodeLink>
                    <button
                      type="button"
                      className="editorial-quiet-action editorial-quiet-action--icon workflow-report-episode-toggle"
                      aria-label={`${expanded ? "收起" : "展开"}单集详情：${episode.episode_title}`}
                      aria-expanded={expanded}
                      aria-controls={`report-ep-detail-${activeReport.id}-${episode.episode_id}`}
                      onClick={() => toggleExpand(episode.episode_id)}
                    >
                      <IconChevronDown
                        size={18}
                        aria-hidden
                        className={`workflow-report-episode-chevron ${expanded ? "is-open" : ""}`}
                      />
                      <span className="sr-only">
                        {expanded ? "收起单集详情" : "展开单集详情"}
                      </span>
                    </button>
                    <button
                      type="button"
                      className="editorial-quiet-action editorial-quiet-action--icon workflow-report-shortlist"
                      data-state={queue ?? "pending"}
                      aria-label={collectLabel}
                      aria-pressed={queue === "inbox"}
                      aria-busy={saving || undefined}
                      title={collectLabel}
                      disabled={
                        savingEpisodeID !== null ||
                        !onDecision ||
                        Boolean(queue && queue !== "inbox")
                      }
                      onClick={(event) => void toggleInbox(event, episode)}
                    >
                      {queue ? (
                        <IconBookmarkFilled size={20} aria-hidden />
                      ) : (
                        <IconBookmarkPlus size={20} aria-hidden />
                      )}
                    </button>
                  </div>
                  {expanded && (
                    <div
                      id={`report-ep-detail-${activeReport.id}-${episode.episode_id}`}
                      className="workflow-report-episode-detail"
                    >
                      {showNotesPreview && (
                        <p className="workflow-report-episode-show-notes">
                          <strong>Show Notes</strong>
                          {showNotesPreview}
                        </p>
                      )}
                      {originalAccess.state === "openable" ? (
                        <OriginalEpisodeActions access={originalAccess} />
                      ) : (
                        <span
                          className="workflow-report-episode-link-state"
                          data-original-access={originalAccess.state}
                        >
                          {originalEpisodeAccessText(originalAccess)}
                        </span>
                      )}
                    </div>
                  )}
                </article>
              );
            })}
          </div>
        )}

        {previewBodyMarkdown && (
          <div
            className={`workflow-report-body ${
              hasEpisodes ? "is-continuation" : ""
            }`}
          >
            {desktop && showFullBody && readingButton && (
              <div className="workflow-report-collapse">{readingButton}</div>
            )}
            <div id={reportBodyID} ref={reportBodyRef} tabIndex={-1}>
              <MarkdownViewer
                content={previewBodyMarkdown}
                density="report"
                openingOnly={previewReport.opening_only}
                compactOpening={canContinueReading && !showFullBody}
                summaryOpening={desktop && !showFullBody}
                normalizeThematicBreaks
                prepareHeadings={false}
                preserveLineBreaks
              />
            </div>
            {(!desktop || !showFullBody) && readingButton}
          </div>
        )}
        {previewReport.opening_only && !activeReport.opening_only && (
          <p className="workflow-report-history-loading" role="status">正在加载其余正文…</p>
        )}
      </div>

      {historyDrawer}
    </section>
  );
}

/** Filter state and callbacks the history drawer renders (#144). */
interface HistoryDrawerFilter {
  options: WorkflowFilterOption[];
  selectedIds: ReadonlySet<number>;
  onToggleSelection: (workflowId: number, checked: boolean) => void;
  onClearSelection: () => void;
}

function workflowSelectionSummary(names: string[], count: number) {
  if (!count) return { label: "全部工作流" };
  if (!names.length) return { label: `已选 ${count} 项` };
  if (count === 1) return { label: names[0] };

  const [first, second] = names.slice(0, 2).map(
    (name) => name.match(/^【([^】]+)】/)?.[1] ?? name,
  );
  if (!second || first === second || first.length + second.length > 9) {
    return { label: names[0], suffix: `另 ${count - 1} 项` };
  }
  return {
    label: `${first}、${second}`,
    suffix: count > 2 ? `等 ${count} 项` : undefined,
  };
}

// Exported for component tests that exercise the drawer's rendering
// contract directly (e.g. the defensive empty-result state).
export function HistoryDrawer({
  reports,
  currentReportId,
  timezone,
  onClose,
  onSelect,
  filter,
  loading = false,
  onRetry,
}: {
  reports: HomepageReport[];
  currentReportId?: number;
  timezone?: string;
  onClose: () => void;
  onSelect: (report: HomepageReport) => void;
  filter: HistoryDrawerFilter;
  loading?: boolean;
  onRetry?: () => void;
}) {
  const {
    options: filterOptions,
    selectedIds: filterSelectedIds,
    onToggleSelection: onToggleFilterSelection,
    onClearSelection: onClearFilterSelection,
  } = filter;
  // Only selections belong in the URL. A collapsed or unmounted filter has no search draft.
  const [filterKeyword, setFilterKeyword] = useState<string | null>(null);
  const filterOpen = filterKeyword !== null;
  const titleId = useId();
  const filterPanelId = useId();
  const drawerRef = useRef<HTMLElement>(null);
  const closeButtonRef = useRef<HTMLButtonElement>(null);
  const currentReportRef = useRef<HTMLButtonElement>(null);

  const filterSummaryId = useId();
  const resultsRef = useRef<HTMLDivElement>(null);
  const filterButtonRef = useRef<HTMLButtonElement>(null);
  const searchRef = useRef<HTMLInputElement>(null);
  const historyCount = filterOptions.reduce((sum, option) => sum + option.reportCount, 0);
  const selectedNames = filterOptions
    .filter((option) => filterSelectedIds.has(option.workflowId))
    .map((option) => option.label);
  const hasFilterSelection = filterSelectedIds.size > 0;
  const filterSummary = workflowSelectionSummary(selectedNames, filterSelectedIds.size);
  const selectionDescription = [
    `已选 ${filterSelectedIds.size} 项`,
    ...selectedNames,
  ].join("，");
  const showFilterEntry = filterOptions.length >= 2 || hasFilterSelection;
  const visibleFilterOptions = useMemo(
    () =>
      filterOptions.filter((option) =>
        workflowOptionMatchesKeyword(option, filterKeyword ?? ""),
      ),
    [filterOptions, filterKeyword],
  );

  const ordered = useMemo(
    () =>
      [...reports].sort(
        (a, b) =>
          new Date(b.completed_at).getTime() -
          new Date(a.completed_at).getTime(),
      ),
    [reports],
  );
  const groups = useMemo(() => {
    const result: Array<{
      key: string;
      label: string;
      reports: HomepageReport[];
    }> = [];

    for (const report of ordered) {
      const key = reportDayKey(report.completed_at, timezone);
      const previous = result[result.length - 1];
      if (previous?.key === key) {
        previous.reports.push(report);
        continue;
      }
      result.push({
        key,
        label: formatReportDay(report.completed_at, timezone),
        reports: [report],
      });
    }

    return result;
  }, [ordered, timezone]);

  // Locate once on opening, including when the directory arrives later.
  // Changing the selection starts a new list. Toggling the panel keeps its place.
  const selectionKey = [...filterSelectedIds].join(",");
  const lastSelection = useRef(selectionKey);
  const shouldLocate = useRef(true);
  useEffect(() => {
    const list = resultsRef.current;
    if (!list) return;
    if (selectionKey !== lastSelection.current) {
      lastSelection.current = selectionKey;
      shouldLocate.current = false;
      list.scrollTop = 0;
      return;
    }
    const current = currentReportRef.current;
    if (!shouldLocate.current || !current) return;
    shouldLocate.current = false;
    const group = current.closest<HTMLElement>("section");
    if (!group || !list.clientHeight || group.offsetHeight > list.clientHeight) {
      current.scrollIntoView({ behavior: "auto", block: "center" });
    } else if (group.offsetTop + group.offsetHeight > list.clientHeight) {
      list.scrollTop = group.offsetTop;
    }
  }, [currentReportId, reports, selectionKey]);

  useEffect(() => {
    const previouslyFocused = document.activeElement as HTMLElement | null;
    const unlock = acquireDocumentScrollLock({ lockDocumentElement: true });
    closeButtonRef.current?.focus({ preventScroll: true });
    return () => {
      unlock();
      previouslyFocused?.focus?.({ preventScroll: true });
    };
  }, []);

  useEffect(() => {
    if (filterOpen) searchRef.current?.focus({ preventScroll: true });
  }, [filterOpen]);

  useEffect(() => {
    const onKey = (event: globalThis.KeyboardEvent) => {
      if (event.isComposing) return;
      if (event.key === "Escape") {
        event.preventDefault();
        event.stopPropagation();
        if (filterOpen) {
          setFilterKeyword(null);
          filterButtonRef.current?.focus();
        } else {
          onClose();
        }
        return;
      }
      // Block background report arrow keys while drawer is open (#94).
      if (event.key === "ArrowLeft" || event.key === "ArrowRight") {
        const target = event.target as Node | null;
        if (drawerRef.current && target && drawerRef.current.contains(target)) {
          return;
        }
        event.preventDefault();
        event.stopPropagation();
      }
      if (event.key !== "Tab" || !drawerRef.current) return;
      const focusable = drawerRef.current.querySelectorAll<HTMLElement>(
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

    window.addEventListener("keydown", onKey, true);
    return () => {
      window.removeEventListener("keydown", onKey, true);
    };
  }, [filterOpen, onClose]);

  const yearPrefix = reportDayKey(new Date().toISOString(), timezone).slice(0, 4) + "年";
  return (
    <div className="workflow-report-history-overlay" role="presentation">
      <button
        type="button"
        className="workflow-report-history-backdrop"
        aria-label="关闭往期抽屉"
        onClick={onClose}
        tabIndex={-1}
      />
      <aside
        ref={drawerRef}
        className="workflow-report-history-drawer"
        role="dialog"
        aria-modal="true"
        aria-labelledby={titleId}
      >
        <header className="workflow-report-history-header">
          <EditorialTitle as="h2" className="type-page-title" id={titleId}>往期报告</EditorialTitle>
          {historyCount > 0 && (
            <span className="workflow-report-history-scope">最近 {historyCount} 份</span>
          )}
          <button
            ref={closeButtonRef}
            type="button"
            className="editorial-quiet-action editorial-quiet-action--icon"
            onClick={onClose}
            aria-label="关闭"
            title="关闭"
          >
            <IconX aria-hidden stroke={1.8} />
          </button>
        </header>
        {showFilterEntry && (
          <section
            className="workflow-report-history-filter"
            aria-label="工作流筛选"
          >
            <div className="workflow-report-history-filter-bar">
              <button
                type="button"
                className="workflow-report-history-filter-toggle editorial-quiet-action"
                ref={filterButtonRef}
                aria-label="筛选工作流"
                aria-describedby={hasFilterSelection ? filterSummaryId : undefined}
                title={selectedNames.join("、") || "筛选工作流"}
                data-filtered={hasFilterSelection}
                aria-expanded={filterOpen}
                aria-controls={filterPanelId}
                onClick={() => setFilterKeyword(filterOpen ? null : "")}
              >
                <IconAdjustmentsHorizontal size={18} aria-hidden />
                <span className="workflow-report-history-filter-summary">
                  {filterSummary.label}
                </span>
                {filterSummary.suffix && (
                  <span className="workflow-report-history-extra">{filterSummary.suffix}</span>
                )}
                {hasFilterSelection && (
                  <span id={filterSummaryId} className="sr-only">{selectionDescription}</span>
                )}
                <IconChevronDown
                  size={16}
                  aria-hidden
                  className={`workflow-report-history-filter-chevron ${filterOpen ? "is-open" : ""}`}
                />
              </button>
              {hasFilterSelection && (
                <>
                  <span className="workflow-report-history-results" role="status">
                    {reports.length} 份
                  </span>
                  <button
                    type="button"
                    className="workflow-report-history-filter-clear editorial-quiet-action"
                    aria-label="清除筛选"
                    onClick={() => {
                      onClearFilterSelection();
                      if (filterOpen) setFilterKeyword("");
                      const target = filterOptions.length >= 2 ? filterButtonRef : closeButtonRef;
                      target.current?.focus({ preventScroll: true });
                    }}
                  >
                    清除
                  </button>
                </>
              )}
            </div>
            {filterOpen && (
              <div
                id={filterPanelId}
                className="workflow-report-history-filter-panel"
              >
                <label className="workflow-report-history-filter-search editorial-search-focus">
                  <IconSearch size={18} aria-hidden />
                  <input
                    ref={searchRef}
                    type="search"
                    value={filterKeyword}
                    onChange={(event) => setFilterKeyword(event.target.value)}
                    placeholder="搜索工作流名称"
                    aria-label="搜索工作流名称"
                  />
                </label>
                {visibleFilterOptions.length === 0 ? (
                  <p className="workflow-report-history-filter-empty">
                    没有匹配的工作流。
                  </p>
                ) : (
                  <ul className="workflow-report-history-filter-options">
                    {visibleFilterOptions.map((option) => (
                      <li key={option.workflowId}>
                        <label
                          className="workflow-report-history-filter-option"
                        >
                          <input
                            type="checkbox"
                            checked={filterSelectedIds.has(option.workflowId)}
                            onChange={(event) =>
                              onToggleFilterSelection(
                                option.workflowId,
                                event.target.checked,
                              )
                            }
                          />
                          <span
                            className="workflow-report-history-filter-name"
                            data-editorial-display-text="true"
                          >
                            {option.label}
                          </span>
                          <span className="workflow-report-history-filter-count">
                            {option.reportCount} 份
                          </span>
                        </label>
                      </li>
                    ))}
                  </ul>
                )}
              </div>
            )}
          </section>
        )}
        <div ref={resultsRef} className="workflow-report-history-results-pane">
          {loading ? (
            <p role="status">正在读取往期报告…</p>
          ) : onRetry ? (
            <div role="alert">
              <p>往期报告暂时无法读取。</p>
              <button type="button" className="editorial-quiet-action" onClick={onRetry}>重新尝试</button>
            </div>
          ) : reports.length === 0 && hasFilterSelection ? (
            <div className="workflow-report-history-filter-noresults">
              <p>没有符合所选工作流的报告。</p>
            </div>
          ) : groups.length === 0 ? (
            <p className="workflow-report-history-empty">暂无往期报告。</p>
          ) : (
            <>
              {groups.map((group) => (
                <section
                  key={group.key}
                  className="workflow-report-history-group"
                  aria-label={group.label}
                >
                  <header className="workflow-report-history-day">
                    <h3>
                      <time dateTime={group.key}>
                        {group.label.startsWith(yearPrefix) ? group.label.slice(yearPrefix.length) : group.label}
                      </time>
                    </h3>
                    <span>{group.reports.length} 份</span>
                  </header>
                  <ul className="workflow-report-history-list">
                    {group.reports.map((report) => {
                      const isCurrent = report.id === currentReportId;
                      return (
                        <li key={report.id}>
                          <button
                            ref={isCurrent ? currentReportRef : undefined}
                            type="button"
                            className={`workflow-report-history-item${
                              isCurrent ? " is-current" : ""
                            }`}
                            onClick={isCurrent ? onClose : () => onSelect(report)}
                            aria-current={isCurrent ? "true" : undefined}
                          >
                            <time dateTime={report.completed_at}>
                              {formatReportTime(report.completed_at, timezone)}
                            </time>
                            <EditorialTitle
                              as="span"
                              className="workflow-report-history-name"
                              data-editorial-display-text="true"
                            >
                              {report.workflow_name}
                            </EditorialTitle>
                            <span className="workflow-report-history-meta">
                              {isCurrent ? (
                                <span className="workflow-report-history-current">
                                  当前查看
                                </span>
                              ) : (
                                <>{reportTypeLabel(report.report_type)} · </>
                              )}
                              {report.episode_count} 集
                            </span>
                            {report.coverage && (
                              <span className="workflow-report-history-coverage">
                                <ReportCoverage value={report.coverage} compact />
                              </span>
                            )}
                          </button>
                        </li>
                      );
                    })}
                  </ul>
                </section>
              ))}
            </>
          )}
        </div>
      </aside>
    </div>
  );
}

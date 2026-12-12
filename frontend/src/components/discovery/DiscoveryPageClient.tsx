"use client";

import {
  Suspense,
  use,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import useSWR from "swr";
import Link from "next/link";
import { positiveID, singleParam, useLocationHref } from "@/lib/navigation";
import DiscoveryDesk from "@/components/discovery/DiscoveryDesk";
import DiscoveryFocusSummary from "@/components/discovery/DiscoveryFocusSummary";
import WorkflowReportWorkbench, { HomepageReportLoading, type InitialRequestedReport } from "@/components/discovery/WorkflowReportWorkbench";
import { SimplePageLayout } from "@/components/layout/PageLayout";
import {
  DISCOVERY_CANDIDATES_PATH,
  fetchDiscoveryCandidateDetails,
  fetchDiscoveryCandidatesWithRetry,
  readDiscoveryCandidatesCache,
  writeDiscoveryCandidatesCache,
} from "@/lib/discoveryCandidates";
import {
  INITIAL_DISCOVERY_REPORTS_PATH,
  fetchHomepageReports,
} from "@/lib/discoveryReports";
import { revalidateConsumptionSummary } from "@/lib/api/consumption";
import { apiClient } from "@/lib/fetcher";
import type {
  DiscoveryConsumptionResponse,
  DiscoveryCandidate,
  HomepageReportsData,
  TriageDecisionResponse,
  TriageDecisionState,
} from "@/types/discovery";
import type { ConsumptionItem } from "@/types/consumption";

interface DiscoveryPageClientProps {
  initialCandidates?: DiscoveryCandidate[];
  initialReports?: HomepageReportsData | Promise<HomepageReportsData | undefined>;
  initialRequestedReport?: InitialRequestedReport;
  initialHref?: string;
  headingFontClassName?: string;
}

const SKELETON_ROWS = [0, 1, 2, 3, 4];


function legacyStateFromConsumption(
  state: DiscoveryConsumptionResponse,
): TriageDecisionState {
  if (state.queue_state) return "shortlisted";
  if (state.dismissed_at) return "discarded";
  return "pending";
}

function applyConsumptionToCandidate(
  candidate: DiscoveryCandidate,
  state: DiscoveryConsumptionResponse,
): DiscoveryCandidate {
  return {
    ...candidate,
    decision_state: legacyStateFromConsumption(state),
    decision_updated_at:
      state.queue_updated_at ??
      state.dismissed_at ??
      candidate.decision_updated_at,
    queue_state: state.queue_state,
    dismissed_at: state.dismissed_at,
    queue_updated_at: state.queue_updated_at,
    in_progress_at: state.in_progress_at,
    read_at: state.read_at,
  };
}

function DiscoveryReports({
  initialReports,
  ...props
}: Pick<DiscoveryPageClientProps, "initialReports" | "initialRequestedReport" | "initialHref"> &
  Pick<React.ComponentProps<typeof WorkflowReportWorkbench>, "onDecision" | "decisionOverrides" | "consumptionOverrides">) {
  const initialData = initialReports && "then" in initialReports
    ? use(initialReports)
    : initialReports;
  const href = useLocationHref() || props.initialHref;
  const query = new URL(href || "/", "http://navigation.local").searchParams;
  const { data, error, isValidating, mutate } = useSWR<HomepageReportsData>(
    INITIAL_DISCOVERY_REPORTS_PATH,
    fetchHomepageReports,
    {
      fallbackData: initialData,
      revalidateOnMount: initialData === undefined,
      revalidateOnFocus: false,
      revalidateOnReconnect: true,
      shouldRetryOnError: false,
    },
  );
  // SWR's existing cache takes precedence over fallbackData on repeat visits.
  useEffect(() => {
    if (initialData !== undefined) void mutate(initialData, { revalidate: false });
  }, [initialData, mutate]);

  const failed = Boolean(error && !isValidating);
  if (data && !data.today.length && !data.latest?.length && !data.history?.length &&
      !query.has("report") && !query.has("report_history")) {
    return null;
  }
  return (
    <WorkflowReportWorkbench
      {...props}
      todayReports={data?.today ?? []}
      latestReports={data?.latest}
      historyReports={data?.history}
      loadHistory={data?.history === undefined}
      timezone={data?.timezone}
      failed={failed}
      loading={!data && !failed}
      onRetry={() => void mutate()}
    />
  );
}

function DiscoveryPageSkeleton({
  failed,
  onRetry,
  reportContent,
  focusContent,
}: {
  failed: boolean;
  onRetry: () => void;
  reportContent?: ReactNode;
  focusContent?: ReactNode;
}) {
  return (
    <main
      className="discovery-desk discovery-unified-layout discovery-page-skeleton"
      aria-label="正在读取工作流最近更新"
      aria-busy={!failed}
    >
      <p className="sr-only" aria-live="polite">
        {failed
          ? "最近更新暂时无法读取，可以重新尝试。"
          : "正在后台读取工作流最近更新。"}
      </p>

      <aside className="discovery-sidebar" aria-label="Discovery 导航与筛选">
        <div className="discovery-workbench-copy editorial-title-group">
          <h1 className="editorial-section-title">Discovery</h1>
          <span className="discovery-source-label">最近更新 · 14 天</span>
        </div>
        <Link
          href="/collections"
          prefetch={false}
          className="discovery-collections-entry"
          aria-label="Curated Lists"
        >
          <span>Curated Lists</span>
        </Link>
        <div className="discovery-status-filters" aria-hidden="true">
          {["全部", "未读", "未收集"].map((label) => (
            <span key={label}>
              {label}
              <strong>—</strong>
            </span>
          ))}
        </div>
        <section
          className="discovery-focus-rail"
          aria-label="Focus 快捷区域"
        >
          {focusContent}
        </section>
      </aside>

      <section className="discovery-stream">
        {reportContent}
        {failed && (
          <div className="discovery-load-notice is-error" role="alert">
            <span>
              <strong data-editorial-display-text="true">
                最近更新暂时无法读取
              </strong>
              <small>连接多次未成功，页面其他功能仍可继续使用。</small>
            </span>
            <button type="button" onClick={onRetry}>
              重新尝试
            </button>
          </div>
        )}

        <section className="discovery-loading-list" aria-hidden="true">
          <div className="discovery-loading-header">
            <span className="discovery-skeleton-block discovery-skeleton-heading" />
            <span className="discovery-skeleton-block discovery-skeleton-count" />
          </div>
          <div className="discovery-loading-workspace">
            {SKELETON_ROWS.map((row) => (
              <div className="discovery-loading-row" key={row}>
                <span className="discovery-skeleton-block discovery-skeleton-index" />
                <span className="discovery-skeleton-block discovery-skeleton-cover" />
                <span className="discovery-loading-copy">
                  <span className="discovery-skeleton-block is-short" />
                  <span className="discovery-skeleton-block is-title" />
                  <span className="discovery-skeleton-block is-body" />
                </span>
              </div>
            ))}
          </div>
        </section>
      </section>

    </main>
  );
}

export default function DiscoveryPageClient({
  initialCandidates,
  initialReports,
  initialRequestedReport,
  initialHref = "",
  headingFontClassName = "",
}: DiscoveryPageClientProps) {
  const [cachedCandidates, setCachedCandidates] = useState<
    DiscoveryCandidate[] | undefined
  >();
  const [consumptionOverrides, setConsumptionOverrides] = useState<
    Record<number, DiscoveryConsumptionResponse>
  >({});
  const decisionRequestsRef = useRef<
    Map<
      number,
      {
        state: TriageDecisionState;
        promise: Promise<TriageDecisionResponse>;
      }
    >
  >(new Map());

  const href = useLocationHref() || initialHref;
  const params = new URL(href || "/discovery", "http://navigation.local").searchParams;
  const filter = singleParam(params, "filter");
  const needsFullList = filter === "unread" || filter === "uncollected" ||
    (positiveID(singleParam(params, "page")) ?? 0) > 1 ||
    positiveID(singleParam(params, "episode")) !== null;

  const candidatesRequest = useRef<AbortController | null>(null);
  const fetchCandidates = useCallback(async () => {
    candidatesRequest.current?.abort();
    const controller = new AbortController();
    candidatesRequest.current = controller;
    try {
      return await fetchDiscoveryCandidatesWithRetry(fetch, undefined, controller.signal);
    } finally {
      if (candidatesRequest.current === controller) candidatesRequest.current = null;
    }
  }, []);

  useEffect(() => () => candidatesRequest.current?.abort(), []);

  const { data, error, isLoading, isValidating, mutate } = useSWR<DiscoveryCandidate[]>(
    DISCOVERY_CANDIDATES_PATH,
    fetchCandidates,
    {
      revalidateOnMount: initialCandidates === undefined,
      revalidateOnFocus: false,
      revalidateOnReconnect: true,
      shouldRetryOnError: false,
      keepPreviousData: true,
    },
  );

  const refreshScheduled = useRef(false);
  const requestFullCandidates = useCallback(() => {
    if (refreshScheduled.current) return;
    refreshScheduled.current = true;
    if (!candidatesRequest.current) void mutate();
  }, [mutate]);

  useEffect(() => {
    // Without a server list, SWR starts immediately to fill the empty page.
    if (initialCandidates === undefined || refreshScheduled.current) return;
    if (needsFullList) {
      requestFullCandidates();
      return;
    }
    let secondFrame: number | undefined;
    let idle: number | undefined;
    let timer: number | undefined;
    const firstFrame = requestAnimationFrame(() => {
      secondFrame = requestAnimationFrame(() => {
        if (typeof window.requestIdleCallback === "function") {
          idle = window.requestIdleCallback(requestFullCandidates, { timeout: 800 });
        } else {
          timer = window.setTimeout(requestFullCandidates, 0);
        }
      });
    });
    return () => {
      cancelAnimationFrame(firstFrame);
      if (secondFrame !== undefined) cancelAnimationFrame(secondFrame);
      if (idle !== undefined) window.cancelIdleCallback(idle);
      if (timer !== undefined) window.clearTimeout(timer);
    };
  }, [initialCandidates, needsFullList, requestFullCandidates]);

  useEffect(() => {
    if (initialCandidates === undefined) {
      setCachedCandidates(readDiscoveryCandidatesCache(window.sessionStorage));
    }
  }, [initialCandidates]);

  useEffect(() => {
    if (data !== undefined) {
      writeDiscoveryCandidatesCache(window.sessionStorage, data);
    }
  }, [data]);

  const saveDecision = useCallback(
    (
      episodeID: number,
      state: TriageDecisionState,
      removingReportFromInbox = false,
    ): Promise<TriageDecisionResponse> => {
      const existing = decisionRequestsRef.current.get(episodeID);
      if (existing?.state === state) return existing.promise;

      const request = (async () => {
        if (existing) {
          await existing.promise.catch(() => undefined);
        }
        let response;
        let revalidateDiscoveryContent = false;
        if (state === "shortlisted") {
          response = await apiClient.put<{
            success: boolean;
            data: DiscoveryConsumptionResponse;
          }>(`/api/v1/consumption/episodes/${episodeID}/queue`, {
            queue_state: "inbox",
          });
        } else if (state === "discarded") {
          revalidateDiscoveryContent = true;
          response = await apiClient.put<{
            success: boolean;
            data: DiscoveryConsumptionResponse;
          }>(`/api/v1/consumption/episodes/${episodeID}/dismissed`, {
            dismissed: true,
          });
        } else {
          const candidateState =
            consumptionOverrides[episodeID] ??
            (data ?? initialCandidates ?? cachedCandidates)?.find((candidate) => candidate.episode_id === episodeID);
          const restoringDismissed =
            !removingReportFromInbox &&
            existing?.state !== "shortlisted" &&
            Boolean(candidateState?.dismissed_at);
          revalidateDiscoveryContent = restoringDismissed;
          response = restoringDismissed
            ? await apiClient.put<{
                success: boolean;
                data: DiscoveryConsumptionResponse;
              }>(`/api/v1/consumption/episodes/${episodeID}/dismissed`, {
                dismissed: false,
              })
            : await apiClient.delete<{
                success: boolean;
                data: DiscoveryConsumptionResponse;
              }>(`/api/v1/consumption/episodes/${episodeID}/queue`);
        }
        const consumption = response.data.data;
        void revalidateConsumptionSummary();
        setConsumptionOverrides((current) => ({
          ...current,
          [episodeID]: consumption,
        }));
        await mutate(
          (current) =>
            current?.map((candidate) =>
              candidate.episode_id === episodeID
                ? applyConsumptionToCandidate(candidate, consumption)
                : candidate,
            ),
          { revalidate: revalidateDiscoveryContent },
        );
        const decision: TriageDecisionResponse = {
          state: legacyStateFromConsumption(consumption),
          decision_updated_at:
            consumption.queue_updated_at ??
            consumption.dismissed_at ??
            new Date().toISOString(),
        };
        return decision;
      })();

      decisionRequestsRef.current.set(episodeID, { state, promise: request });
      const cleanup = () => {
        if (decisionRequestsRef.current.get(episodeID)?.promise === request) {
          decisionRequestsRef.current.delete(episodeID);
        }
      };
      void request.then(cleanup, cleanup);
      return request;
    },
    [cachedCandidates, consumptionOverrides, data, initialCandidates, mutate],
  );

  const markRead = useCallback(
    async (episodeID: number) => {
      const response = await apiClient.post<{
        success: boolean;
        data: DiscoveryConsumptionResponse;
      }>(`/api/v1/consumption/episodes/${episodeID}/read`);
      const consumption = response.data.data;
      setConsumptionOverrides((current) => ({
        ...current,
        [episodeID]: consumption,
      }));
      await mutate(
        (current) =>
          current?.map((candidate) =>
            candidate.episode_id === episodeID
              ? applyConsumptionToCandidate(candidate, consumption)
              : candidate,
          ),
        { revalidate: false },
      );
      return consumption;
    },
    [mutate],
  );

  const applyQueueChange = useCallback(
    async (item: ConsumptionItem) => {
      const consumption: DiscoveryConsumptionResponse = {
        episode_id: item.episode_id,
        queue_state: item.queue_state,
        dismissed_at: item.dismissed_at,
        queue_updated_at: item.queue_updated_at,
        in_progress_at: item.in_progress_at,
        read_at: item.read_at,
      };
      setConsumptionOverrides((current) => ({
        ...current,
        [item.episode_id]: consumption,
      }));
      await mutate(
        (current) =>
          current?.map((candidate) =>
            candidate.episode_id === item.episode_id
              ? applyConsumptionToCandidate(candidate, consumption)
              : candidate,
          ),
        { revalidate: false },
      );
    },
    [mutate],
  );

  const displayCandidates = useMemo(() => {
    const base = data ?? initialCandidates ?? cachedCandidates;
    if (!base) return undefined;
    if (Object.keys(consumptionOverrides).length === 0) return base;
    return base.map((candidate) => {
      const override = consumptionOverrides[candidate.episode_id];
      return override
        ? applyConsumptionToCandidate(candidate, override)
        : candidate;
    });
  }, [data, initialCandidates, cachedCandidates, consumptionOverrides]);

  const decisionOverrides = useMemo(
    () =>
      Object.fromEntries(
        Object.entries(consumptionOverrides).map(([episodeID, state]) => [
          Number(episodeID),
          legacyStateFromConsumption(state),
        ]),
      ) as Record<number, TriageDecisionState>,
    [consumptionOverrides],
  );

  const hasCandidates = displayCandidates !== undefined;
  const isUsingCachedCandidates =
    data === undefined && initialCandidates === undefined && cachedCandidates !== undefined;
  const candidatesIncomplete = data === undefined && !isUsingCachedCandidates;
  const retry = () => {
    if (candidatesRequest.current) return;
    refreshScheduled.current = true;
    void mutate();
  };
  const refreshMessage = isValidating
    ? isUsingCachedCandidates
      ? "正在后台更新，当前显示上次加载结果…"
      : "正在后台更新最近内容…"
    : error
      ? "最近更新暂时无法刷新，当前显示上次加载结果。"
      : "";

  const reports = (
    <DiscoveryReports
      initialReports={initialReports}
      initialRequestedReport={initialRequestedReport}
      initialHref={initialHref}
      onDecision={(episodeID, state) => saveDecision(episodeID, state, state === "pending")}
      decisionOverrides={decisionOverrides}
      consumptionOverrides={consumptionOverrides}
    />
  );
  const reportContent = initialReports && "then" in initialReports
    ? <Suspense fallback={<HomepageReportLoading />}>{reports}</Suspense>
    : reports;
  const focusContent = (
    <DiscoveryFocusSummary onQueueChange={applyQueueChange} />
  );
  const noticeContent = refreshMessage ? (
    <div
      className={`discovery-refresh-notice ${
        error && !isValidating ? "is-stale" : ""
      }`}
    >
      <span role="status" aria-live="polite">
        {refreshMessage}
      </span>
      {error && !isValidating && (
        <button type="button" onClick={retry}>
          重新尝试
        </button>
      )}
    </div>
  ) : null;

  return (
    <SimplePageLayout
      maxWidth={false}
      className={`discovery-page-shell ${headingFontClassName}`}
    >
      {!hasCandidates ? (
        <DiscoveryPageSkeleton
          failed={Boolean(error && !isValidating)}
          onRetry={retry}
          reportContent={reportContent}
          focusContent={focusContent}
        />
      ) : (
        <DiscoveryDesk
          candidatesLoading={
            isLoading || candidatesIncomplete ||
            (initialCandidates !== undefined && isValidating) ||
            Boolean(error)
          }
          candidatesIncomplete={candidatesIncomplete}
          onRequestFullCandidates={error ? retry : requestFullCandidates}
          initialHref={initialHref}
          candidates={displayCandidates}
          reportContent={reportContent}
          focusContent={focusContent}
          noticeContent={noticeContent}
          onDecision={saveDecision}
          onRead={markRead}
          onLoadCandidateDetails={fetchDiscoveryCandidateDetails}
        />
      )}
    </SimplePageLayout>
  );
}

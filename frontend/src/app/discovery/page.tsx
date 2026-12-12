import { fixedCjk } from "../fixedCjk";
import DiscoveryPageClient from "@/components/discovery/DiscoveryPageClient";
import type { InitialRequestedReport } from "@/components/discovery/WorkflowReportWorkbench";
import { resolveApiBaseUrl } from "@/lib/apiBaseUrl";
import { getReportOpening } from "@/lib/discoveryReportOpening";
import { fetchHomepageReportByJob, INITIAL_DISCOVERY_REPORTS_PATH } from "@/lib/discoveryReports";
import { positiveID, singleParam } from "@/lib/navigationParams";
import type { DiscoveryCandidate, HomepageReportsData } from "@/types/discovery";

const INITIAL_CANDIDATE_LIMIT = 5;
const INITIAL_CANDIDATES_PATH =
  `/api/v1/discovery/candidates?limit=${INITIAL_CANDIDATE_LIMIT}&view=summary`;
const INITIAL_FETCH_TIMEOUT_MS = 2500;
const REPORT_HEAD_START_MS = 12;
const REPORT_JOIN_BUDGET_MS = 12;
const REPORT_PENDING = Symbol("report pending");

function withReportOpening(data: HomepageReportsData): HomepageReportsData {
  const group = data.today.length ? "today" : "latest";
  const [report, ...others] = data[group] ?? [];
  const opening = report && getReportOpening(report);
  return opening ? { ...data, [group]: [opening, ...others] } : data;
}

interface DiscoveryCandidatesResponse {
  success: boolean;
  data?: DiscoveryCandidate[];
}

async function loadInitialCandidates(): Promise<
  DiscoveryCandidate[] | undefined
> {
  try {
    const response = await fetch(
      `${resolveApiBaseUrl(false)}${INITIAL_CANDIDATES_PATH}`,
      {
        cache: "no-store",
        headers: { Accept: "application/json" },
        signal: AbortSignal.timeout(INITIAL_FETCH_TIMEOUT_MS),
      },
    );
    if (!response.ok) {
      return undefined;
    }

    const payload = (await response.json()) as DiscoveryCandidatesResponse;
    if (!payload.success || !Array.isArray(payload.data)) {
      return undefined;
    }
    return payload.data;
  } catch {
    return undefined;
  }
}

async function loadInitialReports(showOpening: boolean): Promise<HomepageReportsData | undefined> {
  try {
    const response = await fetch(
      `${resolveApiBaseUrl(false)}${INITIAL_DISCOVERY_REPORTS_PATH}`,
      {
        cache: "no-store",
        headers: { Accept: "application/json" },
        signal: AbortSignal.timeout(INITIAL_FETCH_TIMEOUT_MS),
      },
    );
    if (!response.ok) return undefined;
    const payload = (await response.json()) as { success: boolean; data?: HomepageReportsData };
    if (!payload.success || !Array.isArray(payload.data?.today)) return undefined;
    return showOpening ? withReportOpening(payload.data) : payload.data;
  } catch {
    return undefined;
  }
}

async function loadRequestedReport(jobID: number): Promise<InitialRequestedReport> {
  try {
    const report = await fetchHomepageReportByJob(jobID, {
      baseURL: resolveApiBaseUrl(false),
      signal: AbortSignal.timeout(INITIAL_FETCH_TIMEOUT_MS),
    });
    return { jobID, report };
  } catch (error) {
    const status = (error as { response?: { status?: number } } | null)?.response?.status;
    return { jobID, failure: status === 404 ? "not-found" : "unavailable" };
  }
}

async function reportWithin(
  report: Promise<HomepageReportsData | undefined>,
  budgetMs: number,
): Promise<HomepageReportsData | undefined | typeof REPORT_PENDING> {
  let timer: ReturnType<typeof setTimeout> | undefined;
  try {
    return await Promise.race([
      report,
      new Promise<typeof REPORT_PENDING>((resolve) => {
        timer = setTimeout(() => resolve(REPORT_PENDING), budgetMs);
      }),
    ]);
  } finally {
    clearTimeout(timer);
  }
}

export default async function DiscoveryPage({ searchParams }: {
  searchParams?: Promise<Record<string, string | string[] | undefined>>;
} = {}) {
  const params = await searchParams ?? {};
  const query = new URLSearchParams();
  for (const [key, value] of Object.entries(params)) {
    for (const item of Array.isArray(value) ? value : value === undefined ? [] : [value]) query.append(key, item);
  }
  const requestedJob = positiveID(singleParam(query, "report"));
  const pendingReports = loadInitialReports(!query.has("report"));
  // SQLite uses one connection. A short head start lets the report read
  // finish before the recent-candidate scan can occupy that connection.
  const earlyReports = await reportWithin(pendingReports, REPORT_HEAD_START_MS);
  const defaultReports = earlyReports === REPORT_PENDING
    ? undefined
    : earlyReports?.today.length ? earlyReports.today : earlyReports?.latest;
  const alreadyLoaded = defaultReports?.some(
    (report) => report.job_id === requestedJob && !report.metadata_only && !report.opening_only,
  );
  const pendingRequestedReport = requestedJob && !alreadyLoaded
    ? loadRequestedReport(requestedJob)
    : undefined;
  const [initialCandidates, initialRequestedReport] = await Promise.all([
    loadInitialCandidates(),
    pendingRequestedReport,
  ]);
  // Include a report that finishes just after the candidates in the HTML.
  // A genuinely slow report can still stream independently.
  const initialReports = earlyReports === REPORT_PENDING
    ? await reportWithin(pendingReports, REPORT_JOIN_BUDGET_MS)
    : earlyReports;
  // A late default list must not suspend the report already ready for this URL.
  const reportList = initialReports === REPORT_PENDING
    ? (initialRequestedReport ? undefined : pendingReports)
    : initialReports;
  return (
    <DiscoveryPageClient
      initialCandidates={initialCandidates}
      initialReports={reportList}
      initialRequestedReport={initialRequestedReport}
      initialHref={`/discovery${query.size ? `?${query}` : ""}`}
      headingFontClassName={fixedCjk.variable}
    />
  );
}

import localFont from "next/font/local";
import DiscoveryPageClient from "@/components/discovery/DiscoveryPageClient";
import { resolveApiBaseUrl } from "@/lib/apiBaseUrl";
import { INITIAL_DISCOVERY_REPORTS_PATH } from "@/lib/discoveryReports";
import type { DiscoveryCandidate, HomepageReport, HomepageReportsData } from "@/types/discovery";

const INITIAL_CANDIDATE_LIMIT = 5;
const INITIAL_CANDIDATES_PATH =
  `/api/v1/discovery/candidates?limit=${INITIAL_CANDIDATE_LIMIT}&view=summary`;
const INITIAL_FETCH_TIMEOUT_MS = 2500;
const REPORT_HEAD_START_MS = 12;
const REPORT_JOIN_BUDGET_MS = 12;
const REPORT_PENDING = Symbol("report pending");
const LONG_REPORT_LENGTH = 4000;
const OPENING_LENGTH = 2048;

function withReportOpening(data: HomepageReportsData): HomepageReportsData {
  const group = data.today.length ? "today" : "latest";
  const [report, ...others] = data[group] ?? [];
  const content = report?.content;
  if (!content || content.length <= LONG_REPORT_LENGTH) return data;

  const boundary = content.lastIndexOf("\n\n", OPENING_LENGTH);
  if (boundary < 0) return data;

  const opening = content.slice(0, boundary);
  // Leave complex openings intact. Link definitions and fenced blocks may
  // extend beyond the introductory paragraphs.
  if (/\[[^\]\n]+\](?!\()|^[ \t]{0,3}(?:```|~~~)/m.test(opening)) return data;
  const hasProse = opening.split(/\n\s*\n/).some((block) =>
    block.trim().length >= 24 && !/^(?:#|!\[| {4}|\t)/.test(block),
  );
  if (!hasProse) return data;

  const preview: HomepageReport = { ...report, content: opening, opening_only: true };
  return { ...data, [group]: [preview, ...others] };
}

const fixedCjk = localFont({
  src: "../../assets/fonts/fixed-cjk.woff2",
  weight: "400",
  display: "optional",
  variable: "--font-fixed-cjk",
  adjustFontFallback: false,
});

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
  const pendingReports = loadInitialReports(!query.has("report"));
  // SQLite uses one connection. A short head start lets the report read
  // finish before the recent-candidate scan can occupy that connection.
  const earlyReports = await reportWithin(pendingReports, REPORT_HEAD_START_MS);
  const initialCandidates = await loadInitialCandidates();
  // Include a report that finishes just after the candidates in the HTML.
  // A genuinely slow report can still stream independently.
  const initialReports = earlyReports === REPORT_PENDING
    ? await reportWithin(pendingReports, REPORT_JOIN_BUDGET_MS)
    : earlyReports;
  return (
    <DiscoveryPageClient
      initialCandidates={initialCandidates}
      initialReports={initialReports === REPORT_PENDING ? pendingReports : initialReports}
      initialHref={`/discovery${query.size ? `?${query}` : ""}`}
      headingFontClassName={fixedCjk.variable}
    />
  );
}

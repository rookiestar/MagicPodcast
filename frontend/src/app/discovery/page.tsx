import localFont from "next/font/local";
import DiscoveryPageClient from "@/components/discovery/DiscoveryPageClient";
import { resolveApiBaseUrl } from "@/lib/apiBaseUrl";
import { INITIAL_DISCOVERY_REPORTS_PATH } from "@/lib/discoveryReports";
import type { DiscoveryCandidate, HomepageReportsData } from "@/types/discovery";

const INITIAL_CANDIDATE_LIMIT = 5;
const INITIAL_CANDIDATES_PATH =
  `/api/v1/discovery/candidates?limit=${INITIAL_CANDIDATE_LIMIT}&view=summary`;
const INITIAL_FETCH_TIMEOUT_MS = 2500;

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

async function loadInitialReports(): Promise<HomepageReportsData | undefined> {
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
    return payload.success && Array.isArray(payload.data?.today) ? payload.data : undefined;
  } catch {
    return undefined;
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
  let settledReports: { data: HomepageReportsData | undefined } | undefined;
  const pendingReports = loadInitialReports().then((data) => {
    settledReports = { data };
    return data;
  });
  const initialCandidates = await loadInitialCandidates();
  return (
    <DiscoveryPageClient
      initialCandidates={initialCandidates}
      initialReports={settledReports ? settledReports.data : pendingReports}
      initialHref={`/discovery${query.size ? `?${query}` : ""}`}
      headingFontClassName={fixedCjk.variable}
    />
  );
}

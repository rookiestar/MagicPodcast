import { Suspense } from "react";
import PodcastsLoading from "./PodcastsLoading";
import { fixedCjk } from "../fixedCjk";
import { positiveID } from "@/lib/navigationParams";
import { PODCAST_SORT_OPTIONS } from "@/lib/podcastListState";
import PodcastsContent from "./PodcastsContent";
import { resolveApiBaseUrl } from "@/lib/apiBaseUrl";
import { buildPodcastListPath } from "@/lib/podcastApiPaths";
import {
  parsePodcastListApiPayload,
  type PodcastListApiPayload,
  type PodcastListPage,
} from "@/lib/podcastListState";
import type { Podcast } from "@/types";

const INITIAL_PODCAST_PAGE_SIZE = 10;
const INITIAL_FETCH_TIMEOUT_MS = 2_500;

async function loadInitialPodcastPage(path: string): Promise<
  PodcastListPage<Podcast> | undefined
> {
  try {
    const response = await fetch(
      `${resolveApiBaseUrl(false)}${path}`,
      {
        cache: "no-store",
        headers: { Accept: "application/json" },
        signal: AbortSignal.timeout(INITIAL_FETCH_TIMEOUT_MS),
      },
    );
    if (!response.ok) {
      return undefined;
    }

    const payload =
      (await response.json()) as PodcastListApiPayload<Podcast>;
    return parsePodcastListApiPayload(payload);
  } catch {
    return undefined;
  }
}

async function readInitialPage(path: string) {
  const started = performance.now();
  const initialPage = await loadInitialPodcastPage(path);
  return { initialPage, initialWaitMs: Math.floor(performance.now() - started) };
}

// 快请求直接随首份 HTML 返回，避免流式占位抢先绘制造成约 300ms 的揭示等待。
// 到时仍未就绪才流式发送过渡页，复用同一个请求，不推迟内容或重启超时。
async function withLoadingShell(content: Promise<React.ReactElement>) {
  let timer: ReturnType<typeof setTimeout> | undefined;
  const pending = new Promise<null>((resolve) => {
    timer = setTimeout(() => resolve(null), 32);
  });
  try {
    const ready = await Promise.race([content, pending]);
    return ready ?? <Suspense fallback={<PodcastsLoading />}>{content}</Suspense>;
  } finally {
    clearTimeout(timer);
  }
}

export default async function PodcastsPage({ searchParams }: {
  searchParams?: Promise<Record<string, string | string[] | undefined>>;
} = {}) {
  const params = await searchParams ?? {};
  const sort = typeof params.sort_by === "string" && PODCAST_SORT_OPTIONS.some((option) => option.value === params.sort_by) ? params.sort_by : "recent_update";
  const rawTags = Array.isArray(params.tag_id) ? params.tag_id : params.tag_id ? [params.tag_id] : [];
  const tags = [...new Set(rawTags.map(positiveID).filter((id): id is number => id !== null))].sort((a,b) => a-b);
  const query = new URLSearchParams();
  for (const [key, value] of Object.entries(params)) {
    for (const item of Array.isArray(value) ? value : value === undefined ? [] : [value]) query.append(key, item);
  }
  const path = buildPodcastListPath({ page: 1, page_size: INITIAL_PODCAST_PAGE_SIZE, sort_by: sort, view: "summary", tag_id: tags });
  return withLoadingShell(readInitialPage(path).then((initial) => (
    <PodcastsContent
      {...initial}
      headingFontClassName={fixedCjk.variable}
      initialHref={`/podcasts${query.size ? `?${query}` : ""}`}
      initialScope={`${sort}:${tags.join(",")}`}
    />
  )));
}

import { positiveID } from "@/lib/navigationParams";
import { getEffectiveCoverUrl } from "@/lib/imageProxy";
import type { Podcast } from "@/types";

export function parsePodcastDetailId(value: string | string[] | undefined) {
  return Array.isArray(value) ? (value.length === 1 ? positiveID(value[0]) : null) : positiveID(value);
}

export function getPodcastDetailErrorMessage(podcastError: boolean) {
  return podcastError ? "加载播客失败" : null;
}

export function getPodcastDetailCoverUrl(
  podcast:
    | Pick<Podcast, "custom_cover_url" | "cover_url">
    | null
    | undefined,
) {
  if (!podcast) {
    return undefined;
  }

  return getEffectiveCoverUrl(podcast.custom_cover_url, podcast.cover_url);
}

interface CanAutoLoadMorePodcastEpisodesParams {
  episodeCount: number;
  episodesLoading: boolean;
  isLoadingMore: boolean;
  hasMoreEpisodes: boolean;
  episodesError?: string | null;
}

export function canAutoLoadMorePodcastEpisodes({
  episodeCount,
  episodesLoading,
  isLoadingMore,
  hasMoreEpisodes,
  episodesError,
}: CanAutoLoadMorePodcastEpisodesParams) {
  return Boolean(
    episodeCount > 0 &&
      !episodesLoading &&
      !isLoadingMore &&
      hasMoreEpisodes &&
      !episodesError,
  );
}

"use client";

import PodcastCover from "@/components/podcasts/PodcastCover";
import { getStoredCoverSource } from "@/lib/imageProxy";
import type { Episode } from "@/types";

export function EpisodeThumbnail({ episode, podcastCover, sharedCover }: {
  episode: Episode;
  podcastCover?: string;
  sharedCover?: string;
}) {
  return (
    <div className="flex-shrink-0 w-8 h-8 sm:w-10 sm:h-10 md:w-12 md:h-12 lg:w-14 lg:h-14 rounded-lg overflow-hidden bg-slate-200 relative">
      <PodcastCover
        followViewport
        priority="low"
        coverUrl={sharedCover || getStoredCoverSource("episodes", episode.id, episode.image_url)}
        fallbackCoverUrl={podcastCover}
        title={episode.title}
        sizes="(max-width: 639px) 32px, (max-width: 767px) 40px, (max-width: 1023px) 48px, 56px"
      />
    </div>
  );
}

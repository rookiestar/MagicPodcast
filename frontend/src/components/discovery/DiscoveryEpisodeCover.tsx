"use client";

import { useCallback, useState } from "react";
import PlainImage from "@/components/ui/PlainImage";
import { getOptimizedImageUrl, isOptimizableImageUrl } from "@/lib/imageOptimization";
import { getStoredCoverSource } from "@/lib/imageProxy";
import type { HomepageReportEpisode } from "@/types/discovery";

export default function DiscoveryEpisodeCover({
  episode,
  className,
  sizes,
}: {
  episode: Pick<HomepageReportEpisode, "episode_id" | "podcast_id" | "podcast_title" | "image_url" | "podcast_cover_url">;
  className: string;
  sizes: string;
}) {
  const podcastCover = getStoredCoverSource(
    "podcasts",
    episode.podcast_id,
    episode.podcast_cover_url,
    "small",
  );
  const episodeCover = episode.image_url?.trim() === episode.podcast_cover_url?.trim()
    ? undefined
    : getStoredCoverSource("episodes", episode.episode_id, episode.image_url, "small");
  return (
    <DiscoveryEpisodeCoverImage
      key={JSON.stringify([episodeCover, podcastCover])}
      episodeCover={episodeCover}
      podcastCover={podcastCover}
      alt={`${episode.podcast_title}封面`}
      className={className}
      sizes={sizes}
    />
  );
}

function DiscoveryEpisodeCoverImage({
  episodeCover,
  podcastCover,
  alt,
  className,
  sizes,
}: {
  episodeCover?: string;
  podcastCover?: string;
  alt: string;
  className: string;
  sizes: string;
}) {
  const [episodeFailed, setEpisodeFailed] = useState(false);
  const [podcastFailed, setPodcastFailed] = useState(false);
  const showingEpisode = Boolean(episodeCover && !episodeFailed);
  const cover = showingEpisode ? episodeCover : podcastFailed ? undefined : podcastCover;
  const handleError = useCallback(() => {
    if (showingEpisode) setEpisodeFailed(true);
    else setPodcastFailed(true);
  }, [showingEpisode]);
  const attachImage = useCallback((image: HTMLImageElement | null) => {
    // A server-rendered image may finish unsuccessfully before React hears its error.
    if (image?.complete && image.naturalWidth === 0) handleError();
  }, [handleError]);

  if (!cover) {
    return (
      <div className={`${className} discovery-cover-missing`}>
        <span>暂无封面</span>
      </div>
    );
  }

  return (
    <PlainImage
      key={cover}
      ref={attachImage}
      sizes={sizes}
      srcSet={isOptimizableImageUrl(cover)
        ? `${getOptimizedImageUrl(cover, 128)} 128w, ${getOptimizedImageUrl(cover, 256)} 256w`
        : undefined}
      src={getOptimizedImageUrl(cover, 128)}
      alt={alt}
      className={`${className} object-cover`}
      loading="lazy"
      decoding="async"
      onError={handleError}
    />
  );
}

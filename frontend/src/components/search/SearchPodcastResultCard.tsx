"use client";

import { getPodcastCoverSource } from "@/lib/imageProxy";
import { IconArrowUpRight } from "@tabler/icons-react";
import PodcastCover from "@/components/podcasts/PodcastCover";
import { SearchHighlightedText } from "@/components/search/SearchHighlightedText";
import {
  buildPodcastSearchResultHref,
  getPodcastSearchSnippet,
  getSearchResultImagePriority,
} from "@/lib/searchResultDisplay";
import type { PodcastSearchResult } from "@/types";

interface SearchPodcastResultCardProps {
  podcast: PodcastSearchResult;
  index: number;
  query: string;
  titleTag: "h2" | "h3";
}

export function SearchPodcastResultCard({
  podcast,
  index,
  query,
  titleTag: Title,
}: SearchPodcastResultCardProps) {
  const snippetToShow = getPodcastSearchSnippet(podcast);

  return (
    <a
      href={buildPodcastSearchResultHref(podcast.id)}
      target="_blank"
      rel="noopener noreferrer"
      className="search-podcast-result"
    >
      <div className="search-result-cover" aria-hidden="true">
        <PodcastCover
          coverUrl={getPodcastCoverSource(podcast)}
          title={podcast.title}
          index={index}
          priority={getSearchResultImagePriority(index)}
          sizes="64px"
        />
      </div>
      <div className="search-result-copy">
        <Title className="search-result-title" aria-label={podcast.title}>
          <SearchHighlightedText text={podcast.title} keyword={query} />
        </Title>
        <p className="search-result-meta type-secondary">
          {[podcast.author?.trim(), `${podcast.episode_count} 集`].filter(Boolean).join(" · ")}
        </p>
        {snippetToShow ? (
          <p className="search-result-snippet type-secondary line-clamp-2">
            <SearchHighlightedText text={snippetToShow} keyword={query} />
          </p>
        ) : null}
      </div>
      <IconArrowUpRight className="search-result-arrow" size={17} stroke={1.65} aria-hidden="true" />
    </a>
  );
}

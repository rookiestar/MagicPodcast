"use client";

import { getPodcastCoverSource } from "@/lib/imageProxy";
import EditorialTitle from "@/components/layout/EditorialTitle";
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
}

export function SearchPodcastResultCard({
  podcast,
  index,
  query,
}: SearchPodcastResultCardProps) {
  const snippetToShow = getPodcastSearchSnippet(podcast);

  return (
    <a
      href={buildPodcastSearchResultHref(podcast.id)}
      target="_blank"
      rel="noopener noreferrer"
      className="search-podcast-result"
    >
      <div className="search-result-cover">
        <PodcastCover
          coverUrl={getPodcastCoverSource(podcast)}
          title={podcast.title}
          index={index}
          priority={getSearchResultImagePriority(index)}
        />
      </div>
      <div className="search-result-copy">
        <EditorialTitle as="h3" text={podcast.title}
          className="search-result-title line-clamp-1"
          data-editorial-display-text="true"
        >
          <SearchHighlightedText text={podcast.title} keyword={query} />
        </EditorialTitle>
        <p className="search-result-meta">
          {podcast.author} · {podcast.episode_count} 集
        </p>
        {snippetToShow ? (
          <p className="search-result-snippet line-clamp-2">
            <SearchHighlightedText text={snippetToShow} keyword={query} />
          </p>
        ) : null}
      </div>
    </a>
  );
}

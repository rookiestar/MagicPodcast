"use client";

import EditorialTitle from "@/components/layout/EditorialTitle";
import EpisodeLink from "@/components/episodes/EpisodeLink";
import { SearchHighlightedText } from "@/components/search/SearchHighlightedText";
import {
  buildEpisodeSearchResultHref,
  getEpisodeSearchMetadata,
  getEpisodeSearchSnippet,
} from "@/lib/searchResultDisplay";
import type { EpisodeSearchResult } from "@/types";

interface SearchEpisodeResultCardProps {
  episode: EpisodeSearchResult;
  query: string;
}

export function SearchEpisodeResultCard({
  episode,
  query,
}: SearchEpisodeResultCardProps) {
  const snippetToShow = getEpisodeSearchSnippet(episode);

  return (
    <EpisodeLink
      episodeID={episode.id}
      source="search"
      href={buildEpisodeSearchResultHref(episode.id)}
      className="search-episode-result"
    >
      <EditorialTitle as="h3" text={episode.title}
        className="search-result-title"
        data-editorial-display-text="true"
      >
        <SearchHighlightedText text={episode.title} keyword={query} />
      </EditorialTitle>
      <p className="search-result-meta">
        {getEpisodeSearchMetadata(episode)}
      </p>
      {snippetToShow ? (
        <p className="search-result-snippet line-clamp-2 whitespace-pre-line">
          <SearchHighlightedText text={snippetToShow} keyword={query} />
        </p>
      ) : null}
    </EpisodeLink>
  );
}

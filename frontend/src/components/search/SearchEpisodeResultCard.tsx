"use client";

import { IconArrowRight } from "@tabler/icons-react";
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
  onOpen: () => void;
  titleTag: "h2" | "h3";
}

export function SearchEpisodeResultCard({
  episode,
  query,
  onOpen,
  titleTag: Title,
}: SearchEpisodeResultCardProps) {
  const snippetToShow = getEpisodeSearchSnippet(episode);
  const metadata = getEpisodeSearchMetadata(episode);

  return (
    <EpisodeLink
      episodeID={episode.id}
      source="search"
      href={buildEpisodeSearchResultHref(episode.id)}
      className="search-episode-result"
      onClick={(event) => {
        if (event.button === 0 && !event.metaKey && !event.ctrlKey && !event.shiftKey && !event.altKey) {
          onOpen();
        }
      }}
    >
      <div className="search-result-copy">
        <Title className="search-result-title" aria-label={episode.title}>
          <SearchHighlightedText text={episode.title} keyword={query} />
        </Title>
        {metadata && <p className="search-result-meta type-secondary">{metadata}</p>}
        {snippetToShow && (
          <p className="search-result-snippet type-secondary line-clamp-2 whitespace-pre-line">
            <SearchHighlightedText text={snippetToShow} keyword={query} />
          </p>
        )}
      </div>
      <IconArrowRight className="search-result-arrow" size={17} stroke={1.65} aria-hidden="true" />
    </EpisodeLink>
  );
}

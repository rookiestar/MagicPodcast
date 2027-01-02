import PodcastCover from "@/components/podcasts/PodcastCover";
import type { DiscoveryEpisode } from "@/lib/api/expert";

export function EpisodeArt({ item }: { item: DiscoveryEpisode }) {
  return (
    <span className="wiki-art">
      <PodcastCover
        coverUrl={item.cover}
        title={item.podcast || item.title}
        sizes="144px"
        className="size-full"
      />
    </span>
  );
}

export function NameSeal({ name, id }: { name: string; id: number }) {
  return (
    <span className={"wiki-seal seal-" + (id % 5)} aria-hidden="true">
      {Array.from(name.trim())[0]}
    </span>
  );
}

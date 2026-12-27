"use client";

import type { Episode, Podcast, Tag } from "@/types";
import EpisodeListSection from "@/components/episodes/EpisodeListSection";
import type { PodcastSyncControl } from "@/lib/podcastSyncControl";
import PodcastDetailInfo from "@/components/podcasts/PodcastDetailInfo";
import { useEditorialLoadingHint } from "@/hooks/useEditorialLoadingStage";
import EditorialLoadingHint from "@/components/ui/EditorialLoadingHint";

interface PodcastDetailContentProps {
  error: string | null;
  onRetryPodcast?: () => void;
  podcast?: Podcast | null;
  tags: Tag[];
  notes: string;
  notesStatus?: "loading" | "error" | "ready";
  onReloadNotes?: () => void;
  isEditingNotes: boolean;
  isSavingNotes?: boolean;
  notesSaveError?: string;
  isUpdatingTags?: boolean;
  onQueueChange?: (episodeId: number, queue: Episode["queue_state"]) => void;
  episodes: Episode[];
  episodesLoading: boolean;
  isLoadingMore: boolean;
  hasMoreEpisodes: boolean;
  totalEpisodes: number;
  episodesError?: string | null;
  podcastCover?: string;
  loadMoreRef: (element: HTMLDivElement | null) => void;
  onNotesChange: (notes: string) => void;
  onEditNotes: () => void;
  onSaveNotes: () => void;
  onCancelNotesEdit: () => void;
  onTagsChange: (tags: Tag[]) => void;
  onRetryEpisodes: () => void;
  syncControl?: PodcastSyncControl | null;
}

function PodcastDetailError({ message, onRetry }: { message: string; onRetry?: () => void }) {
  return (
    <div
      role="alert"
      className="rounded-lg border border-red-200 bg-red-50 p-6"
    >
      <h3 className="mb-2 font-semibold text-red-800">加载失败</h3>
      <p className="text-red-600">{message}</p>
      {onRetry && (
        <button type="button" className="editorial-quiet-action" onClick={onRetry}>
          重试节目资料
        </button>
      )}
    </div>
  );
}

export default function PodcastDetailContent({
  error,
  onRetryPodcast,
  podcast,
  tags,
  notes,
  notesStatus,
  onReloadNotes,
  isEditingNotes,
  isSavingNotes,
  notesSaveError,
  isUpdatingTags,
  onQueueChange,
  episodes,
  episodesLoading,
  isLoadingMore,
  hasMoreEpisodes,
  totalEpisodes,
  episodesError,
  podcastCover,
  loadMoreRef,
  onNotesChange,
  onEditNotes,
  onSaveNotes,
  onCancelNotesEdit,
  onTagsChange,
  onRetryEpisodes,
  syncControl,
}: PodcastDetailContentProps) {
  if (error && !onRetryPodcast) return <PodcastDetailError message={error} />;

  return (
    <>
      {podcast ? (
        <PodcastDetailInfo
          podcast={podcast}
          tags={tags}
          notesStatus={notesStatus}
          onReloadNotes={onReloadNotes}
          notes={notes}
          isEditingNotes={isEditingNotes}
          isSavingNotes={isSavingNotes}
          notesSaveError={notesSaveError}
          isUpdatingTags={isUpdatingTags}
          onNotesChange={onNotesChange}
          onEditNotes={onEditNotes}
          onSaveNotes={onSaveNotes}
          onCancelNotesEdit={onCancelNotesEdit}
          onTagsChange={onTagsChange}
        />
      ) : error ? (
        <PodcastDetailError message={error} onRetry={onRetryPodcast} />
      ) : (
        <PodcastDetailInfoSkeleton />
      )}
      <EpisodeListSection
        onQueueChange={onQueueChange}
        episodes={episodes}
        episodesLoading={episodesLoading}
        isLoadingMore={isLoadingMore}
        hasMoreEpisodes={hasMoreEpisodes}
        totalEpisodes={totalEpisodes}
        episodesError={episodesError}
        podcastCover={podcastCover}
        loadMoreRef={loadMoreRef}
        onRetry={onRetryEpisodes}
        syncControl={syncControl}
      />
    </>
  );
}


// #714：节目资料等待骨架——沿用 podcast-reading-hero 版式（封面、
// 标题、描述、标签位），约 1s 后在标题位补「正在读取节目…」。
export function PodcastDetailInfoSkeleton() {
  const hintReady = useEditorialLoadingHint(true);
  return (
    <article className="podcast-reading-hero is-skeleton" aria-busy="true">
      <div className="podcast-reading-copy">
        <figure className="podcast-reading-cover" aria-hidden="true">
          <span className="editorial-skeleton-cover is-reading-cover" />
        </figure>
        <header className="podcast-reading-heading">
          <h1 className="type-section-title" aria-hidden="true">
            {hintReady ? (
              <EditorialLoadingHint announce={false}>正在读取节目…</EditorialLoadingHint>
            ) : (
              <span className="editorial-skeleton-line is-reading-title" />
            )}
          </h1>
          <p className="podcast-reading-meta type-secondary" aria-hidden="true">
            <span className="editorial-skeleton-note is-reading-meta" />
            <span className="editorial-skeleton-note is-reading-meta is-second" />
          </p>
        </header>
        <span className="editorial-skeleton-note is-reading-desc" aria-hidden="true" />
        <span className="editorial-skeleton-note is-reading-desc is-second" aria-hidden="true" />
      </div>
    </article>
  );
}

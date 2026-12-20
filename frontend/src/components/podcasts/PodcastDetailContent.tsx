"use client";

import type { Episode, Podcast, Tag } from "@/types";
import EpisodeListSection, { EpisodeListSkeleton } from "@/components/episodes/EpisodeListSection";
import type { PodcastSyncControl } from "@/lib/podcastSyncControl";
import PodcastDetailInfo from "@/components/podcasts/PodcastDetailInfo";
import { useEditorialLoadingHint } from "@/hooks/useEditorialLoadingStage";
import EditorialLoadingHint from "@/components/ui/EditorialLoadingHint";

interface PodcastDetailContentProps {
  error: string | null;
  podcast?: Podcast | null;
  tags: Tag[];
  notes: string;
  isEditingNotes: boolean;
  isSavingNotes?: boolean;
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

function PodcastDetailError({ message }: { message: string }) {
  return (
    <div
      role="alert"
      className="rounded-lg border border-red-200 bg-red-50 p-6"
    >
      <h3 className="mb-2 font-semibold text-red-800">加载失败</h3>
      <p className="text-red-600">{message}</p>
    </div>
  );
}

export default function PodcastDetailContent({
  error,
  podcast,
  tags,
  notes,
  isEditingNotes,
  isSavingNotes,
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
  if (error) {
    return <PodcastDetailError message={error} />;
  }

  if (!podcast) {
    // #714：节目资料等待骨架——返回入口在页面层保持可见；资料区按
    // 完成态版式预留；列表区依据自身状态渲染（先到的单集立即可读，
    // 列表错误与重试不被资料请求阻塞），仅双方都在等待时才整体留位。
    const episodesPending = episodes.length === 0 && !episodesError && episodesLoading;
    return (
      <>
        <PodcastDetailInfoSkeleton />
        {episodesPending ? (
          <EpisodeListPendingBlock />
        ) : (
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
          />
        )}
      </>
    );
  }

  return (
    <>
      <PodcastDetailInfo
        podcast={podcast}
        tags={tags}
        notes={notes}
        isEditingNotes={isEditingNotes}
        isSavingNotes={isSavingNotes}
        isUpdatingTags={isUpdatingTags}
        onNotesChange={onNotesChange}
        onEditNotes={onEditNotes}
        onSaveNotes={onSaveNotes}
        onCancelNotesEdit={onCancelNotesEdit}
        onTagsChange={onTagsChange}
      />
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


// #714：单集列表区在节目资料未就绪时同样按完成态版式预留，
// 约 1s 后在列表标题位补一句说明（与资料区提示互不重复）。
function EpisodeListPendingBlock() {
  const hintReady = useEditorialLoadingHint(true);
  return (
    <section className="podcast-episode-ledger is-skeleton">
      <div className="podcast-episode-ledger-header" aria-hidden="true">
        <h2 className="podcast-episode-ledger-title type-page-title">
          单集列表{" "}
          <span className="type-secondary">
            {hintReady ? (
              <EditorialLoadingHint announce={false}>正在读取单集…</EditorialLoadingHint>
            ) : (
              "\u00A0"
            )}
          </span>
        </h2>
      </div>
      <EpisodeListSkeleton />
    </section>
  );
}

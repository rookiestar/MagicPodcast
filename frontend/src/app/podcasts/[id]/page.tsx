"use client";

import Link from "next/link";
import { IconArrowLeft } from "@tabler/icons-react";
import { positiveID, singleParam } from "@/lib/navigation";
import { useParams, useSearchParams } from "next/navigation";
import { useCallback } from "react";
import {
  buildPodcastListBackUrl,
  useTargetEpisodeNavigation,
} from "@/hooks/usePodcastDetailNavigation";
import {
  usePodcast,
  usePodcastNotes,
  usePodcastTags,
} from "@/hooks/usePodcastSWR";
import { usePodcastEpisodes } from "@/hooks/usePodcastEpisodes";
import { usePodcastHistorySync } from "@/hooks/usePodcastHistorySync";
import { usePodcastMetadataEditing } from "@/hooks/usePodcastMetadataEditing";
import { useInfiniteScrollTrigger } from "@/hooks/usePagination";
import { getPodcastSyncControl } from "@/lib/podcastSyncControl";
import {
  canAutoLoadMorePodcastEpisodes,
  getPodcastDetailCoverUrl,
  getPodcastDetailErrorMessage,
  parsePodcastDetailId,
} from "@/lib/podcastDetailState";
import PageLayout from "@/components/layout/PageLayout";
import PodcastDetailContent from "@/components/podcasts/PodcastDetailContent";

const PAGE_SIZE = 20;
const EPISODE_SCROLL_OPTIONS: IntersectionObserverInit = {
  rootMargin: "300px",
};

export default function PodcastDetailPage() {
  const params = useParams();
  const podcastId = parsePodcastDetailId(params.id);
  return <PodcastDetail key={podcastId} podcastId={podcastId} />;
}

function PodcastDetail({ podcastId }: { podcastId: number | null }) {
  const searchParams = useSearchParams();
  const targetEpisodeId = singleParam(searchParams, "episode_id");
  const sortBy = searchParams.get("sort_by") || "";
  const tagIds = searchParams.get("tag_ids") || searchParams.getAll("tag_id");
  const backUrl = buildPodcastListBackUrl({ sortBy, tagIds });

  const {
    podcast,
    isLoading: podcastLoading,
    isError: podcastError,
    mutate: mutatePodcast,
  } = usePodcast(podcastId);
  const { tags, mutate: mutateTags } = usePodcastTags(podcastId);
  const { notes: swrNotes, mutate: mutateNotes, isError: notesFailed } = usePodcastNotes(podcastId);

  const {
    updateEpisodeQueue,
    episodes,
    episodesLoading,
    isLoadingMore,
    hasMoreEpisodes,
    totalEpisodes,
    episodesError,
    loadMoreEpisodes,
    retryEpisodes,
    refreshEpisodes,
  } = usePodcastEpisodes({
    podcastId: podcastId ?? 0,
    // #714：节目资料与单集列表分开读取（同端点，仅解除串行门），
    // 先到的部分先可读；请求本身与顺序不变。
    enabled: Boolean(podcastId),
    pageSize: PAGE_SIZE,
  });

  // 历史同步任务到达终态后刷新节目详情与单集列表，保持列表/详情与入库
  // 结果一致（#465）。
  const refreshAfterSyncSettled = useCallback(() => {
    mutatePodcast();
    refreshEpisodes();
  }, [mutatePodcast, refreshEpisodes]);

  const {
    task: historySyncTask,
    starting: historySyncStarting,
    actionError: historySyncActionError,
    start: startHistorySync,
  } = usePodcastHistorySync({
    podcastId: podcastId ?? 0,
    enabled: Boolean(podcastId && podcast),
    onSettled: refreshAfterSyncSettled,
  });

  const syncControl = podcast
    ? getPodcastSyncControl({
        podcast,
        task: historySyncTask,
        starting: historySyncStarting,
        startError: historySyncActionError,
        onStart: startHistorySync,
      })
    : null;

  const {
    notes,
    setNotes,
    isEditingNotes,
    setIsEditingNotes,
    isSavingNotes,
    notesSaveError,
    isUpdatingTags,
    handleTagsChange,
    handleNotesSave,
    cancelNotesEdit,
  } = usePodcastMetadataEditing({
    podcastId: podcastId ?? 0,
    tags,
    swrNotes,
    mutateTags,
    mutateNotes,
  });

  const error = !podcastId ? "节目地址无效。" : getPodcastDetailErrorMessage(podcastError);
  const canAutoLoadMoreEpisodes = canAutoLoadMorePodcastEpisodes({
    episodeCount: episodes.length,
    episodesLoading,
    isLoadingMore,
    hasMoreEpisodes,
    episodesError,
  });

  const { ref: loadMoreRef } = useInfiniteScrollTrigger(
    loadMoreEpisodes,
    {
      ...EPISODE_SCROLL_OPTIONS,
      enabled: canAutoLoadMoreEpisodes,
    },
  );

  useTargetEpisodeNavigation({
    targetEpisodeId,
    episodes,
    episodesLoading,
    totalEpisodes,
    hasMoreEpisodes,
    isLoadingMore,
    loadMoreEpisodes,
  });

  return (
    <PageLayout
      rootClassName="editorial-page-shell"
      className="podcast-detail-page"
    >
      <main className="podcast-detail-content">
        <nav aria-label="返回播客列表" className="podcast-detail-back">
          <Link href={backUrl} prefetch={false} className="editorial-quiet-action editorial-back-link">
            <IconArrowLeft size={17} stroke={1.8} aria-hidden="true" />
            返回列表
          </Link>
        </nav>
        {searchParams.has("episode_id") && !positiveID(targetEpisodeId) && <p role="alert">单集卡片地址无效，无法定位。</p>}
        <PodcastDetailContent
          onQueueChange={updateEpisodeQueue}
          error={podcastLoading ? null : error}
          onRetryPodcast={podcastId ? () => void mutatePodcast().catch(() => undefined) : undefined}
          podcast={podcast}
          tags={tags}
          notesStatus={isEditingNotes || swrNotes !== undefined ? "ready" : notesFailed ? "error" : "loading"}
          onReloadNotes={() => void mutateNotes()}
          notes={notes}
          isEditingNotes={isEditingNotes}
          isSavingNotes={isSavingNotes}
          notesSaveError={notesSaveError}
          isUpdatingTags={isUpdatingTags}
          episodes={episodes}
          episodesLoading={episodesLoading}
          isLoadingMore={isLoadingMore}
          hasMoreEpisodes={hasMoreEpisodes}
          totalEpisodes={totalEpisodes}
          episodesError={episodesError}
          podcastCover={getPodcastDetailCoverUrl(podcast)}
          loadMoreRef={loadMoreRef}
          onNotesChange={setNotes}
          onEditNotes={() => setIsEditingNotes(true)}
          onSaveNotes={handleNotesSave}
          onCancelNotesEdit={cancelNotesEdit}
          onTagsChange={handleTagsChange}
          onRetryEpisodes={retryEpisodes}
          syncControl={syncControl}
        />
      </main>
    </PageLayout>
  );
}

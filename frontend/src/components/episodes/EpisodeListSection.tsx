"use client";

import { useCallback, useMemo, useState, type CSSProperties } from "react";
import {
  getEpisodeListDisplayTotal,
  getEpisodeListFinishedMessage,
  getEpisodeListStatus,
  shouldShowEpisodeListFinished,
  shouldShowEpisodeListFooter,
  shouldShowEpisodeListHeading,
} from "@/lib/episodeListState";
import { IconRefresh } from "@tabler/icons-react";
import EditorialTitle, { pageTitleFontWaitMs } from "@/components/layout/EditorialTitle";
import { useEditorialLoadingHint } from "@/hooks/useEditorialLoadingStage";
import EditorialLoadingHint from "@/components/ui/EditorialLoadingHint";
import { getStoredCoverSource } from "@/lib/imageProxy";
import { createEpisodeShowNotesStore } from "@/lib/episodeShowNotesStore";
import type { PodcastSyncControl } from "@/lib/podcastSyncControl";
import type { Episode } from "@/types";
import EpisodeCard from "./EpisodeCard";

interface EpisodeListSectionProps {
  onQueueChange?: (episodeId: number, queue: Episode["queue_state"]) => void;
  episodes: Episode[];
  episodesLoading: boolean;
  isLoadingMore: boolean;
  hasMoreEpisodes: boolean;
  totalEpisodes: number;
  episodesError?: string | null;
  podcastCover?: string;
  loadMoreRef: (element: HTMLDivElement | null) => void;
  onRetry?: () => void;
  /** 节目历史同步控件：标题行常驻同步入口与空态按钮共享同一动作（#465） */
  syncControl?: PodcastSyncControl | null;
}

const EPISODE_CARD_VISIBILITY_STYLE: CSSProperties = {
  contentVisibility: "auto",
  containIntrinsicSize: "auto 150px",
};

// #714：单集列表等待骨架——沿用完成态行几何（封面 + 两级短线），
// 静态、不循环脉冲；作为节目资料未就绪时的整块预留复用。
export function EpisodeListSkeleton() {
  return (
    <div className="podcast-episode-list is-skeleton" aria-hidden="true">
      {[1, 2, 3, 4].map((item) => (
        <div key={item}>
          <div className="podcast-episode-skeleton" aria-hidden="true">
            <div />
            <div><span /><span /></div>
          </div>
        </div>
      ))}
    </div>
  );
}

// EmptyEpisodeList 空态：提供直接可见的「同步历史单集」按钮（与标题行常驻
// 入口共享同一动作）。合法空源的来源说明在按钮上方如实展示（#465）。
function EmptyEpisodeList({
  syncControl,
}: {
  syncControl?: PodcastSyncControl | null;
}) {
  return (
    <div className="podcast-episode-state">
      <p className="type-body">暂无单集</p>
      {syncControl?.sourceNote && (
        <p className="type-secondary" role="status">
          {syncControl.sourceNote}
        </p>
      )}
      {syncControl && (
        <button
          type="button"
          onClick={syncControl.onStart}
          disabled={syncControl.disabled}
          className="editorial-btn editorial-btn--primary mt-2"
        >
          {syncControl.label}
        </button>
      )}
    </div>
  );
}

// PodcastSyncControlView 标题行的常驻同步入口：排队/运行中禁用并展示进度，
// 失败展示原因。读取失败的「重试加载」是另一个操作，二者不混用。
function PodcastSyncControlView({
  control,
}: {
  control: PodcastSyncControl;
}) {
  return (
    <div className="podcast-episode-sync">
      {control.progressText && (
        <span className="podcast-episode-sync-progress type-secondary" role="status">
          {control.progressText}
        </span>
      )}
      {control.errorMessage && (
        <span className="podcast-episode-sync-error type-secondary" role="alert">
          {control.errorMessage}
        </span>
      )}
      <button
        type="button"
        onClick={control.onStart}
        disabled={control.disabled}
        className="editorial-quiet-action type-label"
      >
        <IconRefresh size={16} aria-hidden="true" />
        {control.label}
      </button>
    </div>
  );
}

function EpisodeErrorState({
  message,
  onRetry,
  compact = false,
}: {
  message: string;
  onRetry?: () => void;
  compact?: boolean;
}) {
  return (
    <div
      role="alert"
      className={`podcast-episode-state ${compact ? "mt-3" : ""}`}
    >
      <p className="type-label text-[#8f2f26]">单集加载失败</p>
      <p className="type-secondary">{message}</p>
      {onRetry && (
        <button
          type="button"
          onClick={onRetry}
          className="editorial-quiet-action type-label"
        >
          重试
        </button>
      )}
    </div>
  );
}

function EpisodeListFooter({
  hasMoreEpisodes,
  isLoadingMore,
  loadMoreRef,
}: {
  hasMoreEpisodes: boolean;
  isLoadingMore: boolean;
  loadMoreRef: (element: HTMLDivElement | null) => void;
}) {
  if (!shouldShowEpisodeListFooter(hasMoreEpisodes, isLoadingMore)) {
    return null;
  }

  return (
    <div
      ref={hasMoreEpisodes ? loadMoreRef : undefined}
      className="mt-8 flex min-h-14 items-center justify-center text-center"
      aria-live="polite"
    >
      {isLoadingMore ? (
        <p className="type-secondary flex items-center justify-center gap-2 text-[var(--editorial-muted)]">
          <IconRefresh size={16} aria-hidden="true" className="motion-safe:animate-spin" />
          正在加载更多单集...
        </p>
      ) : (
        <span className="sr-only">继续加载更多单集</span>
      )}
    </div>
  );
}

export default function EpisodeListSection({
  onQueueChange,
  episodes,
  episodesLoading,
  isLoadingMore,
  hasMoreEpisodes,
  totalEpisodes,
  episodesError,
  podcastCover,
  loadMoreRef,
  onRetry,
  syncControl,
}: EpisodeListSectionProps) {
  // Independent writes may reach the Focus limit together. Present their
  // confirmations one at a time instead of stacking modal dialogs.
  const [focusPromptIds, setFocusPromptIds] = useState<number[]>([]);
  const onFocusPromptChange = useCallback((episodeId: number, open: boolean) => {
    setFocusPromptIds((previous) => {
      if (open) return previous.includes(episodeId) ? previous : [...previous, episodeId];
      return previous.includes(episodeId)
        ? previous.filter((id) => id !== episodeId)
        : previous;
    });
  }, []);
  const showNotesStore = useMemo(() => createEpisodeShowNotesStore(), []);
  const coversBySource = useMemo(() => {
    const covers = new Map<string, string>();
    // Use the full source within this programme and one output size. Keep the
    // first representative so appending another page doesn't change its URL.
    for (const episode of episodes) {
      const source = episode.image_url?.trim();
      if (!source || covers.has(source)) continue;
      const cover = getStoredCoverSource("episodes", episode.id, source);
      if (cover) covers.set(source, cover);
    }
    return covers;
  }, [episodes]);
  const episodeListStatus = getEpisodeListStatus({
    episodeCount: episodes.length,
    episodesLoading,
    episodesError,
  });
  const displayTotal = getEpisodeListDisplayTotal(
    totalEpisodes,
    episodes.length,
  );
  // #714：列表标题与数量位在等待期间保持可见（数量未知显示提示，
  // 不显示假 0），单集列表框架从首帧起稳定。
  const showHeading = episodeListStatus === "initial-loading"
    || shouldShowEpisodeListHeading(totalEpisodes, episodesLoading);
  const listHintReady = useEditorialLoadingHint(
    episodeListStatus === "initial-loading",
  );
  const showFinishedMessage = shouldShowEpisodeListFinished({
    episodeCount: episodes.length,
    episodesError,
    hasMoreEpisodes,
  });

  return (
    <section className="podcast-episode-ledger" aria-label="单集列表">
      {showHeading && (
        <div className="podcast-episode-ledger-header">
          <h2 className="podcast-episode-ledger-title type-page-title">
            <EditorialTitle fontWaitMs={pageTitleFontWaitMs} visibleListTitle>单集列表</EditorialTitle>{" "}
            <span className="type-secondary">
              {episodeListStatus === "initial-loading"
                ? (listHintReady
                  ? <EditorialLoadingHint>正在读取单集…</EditorialLoadingHint>
                  : "\u00A0")
                : episodeListStatus === "initial-error" ? "—" : `${displayTotal} 集`}
            </span>
          </h2>
          {syncControl && <PodcastSyncControlView control={syncControl} />}
        </div>
      )}

      {episodeListStatus === "initial-loading" ? (
        <EpisodeListSkeleton />
      ) : episodeListStatus === "initial-error" ? (
        <EpisodeErrorState message={episodesError} onRetry={onRetry} />
      ) : episodeListStatus === "empty" ? (
        <EmptyEpisodeList syncControl={syncControl} />
      ) : (
        <>
          <div className="podcast-episode-list">
            {episodes.map((episode) => (
              <div
                key={episode.id}
                id={`episode-${episode.id}`}
                style={EPISODE_CARD_VISIBILITY_STYLE}
              >
                <EpisodeCard
                  episode={episode}
                  onQueueChange={onQueueChange}
                  activeFocusEpisodeId={focusPromptIds[0] ?? null}
                  onFocusPromptChange={onFocusPromptChange}
                  podcastCover={podcastCover}
                  sharedCover={coversBySource.get(episode.image_url?.trim())}
                  showNotesStore={showNotesStore}
                />
              </div>
            ))}
          </div>

          {episodesError && (
            <EpisodeErrorState
              message={episodesError}
              onRetry={onRetry}
              compact
            />
          )}

          {!episodesError && (
            <EpisodeListFooter
              hasMoreEpisodes={hasMoreEpisodes}
              isLoadingMore={isLoadingMore}
              loadMoreRef={loadMoreRef}
            />
          )}

          {showFinishedMessage && (
            <div className="podcast-episode-state type-secondary">
              {getEpisodeListFinishedMessage(episodes.length)}
            </div>
          )}
        </>
      )}
    </section>
  );
}

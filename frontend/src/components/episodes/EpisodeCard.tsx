"use client";

import EpisodeQueueMenu from "./EpisodeQueueMenu";
import EpisodeLink from "./EpisodeLink";
import { IconBrandYoutube, IconPlayerPlay } from "@tabler/icons-react";
import { memo } from "react";
import { OriginalEpisodeActions } from "@/components/common/OriginalEpisodeActions";
import { EpisodeShowNotes } from "@/components/episodes/EpisodeShowNotes";
import { EpisodeThumbnail } from "@/components/episodes/EpisodeThumbnail";
import { useEpisodeShowNotes } from "@/hooks/useEpisodeShowNotes";
import {
  formatEpisodeDuration,
  formatEpisodeFileSize,
  formatEpisodeNumber,
  planEpisodeVideoAction,
  shouldShowEpisodePlayButton,
  shouldShowEpisodeShowNotes,
  type EpisodeImagePriority,
} from "@/lib/episodeDisplay";
import {
  originalEpisodeAccessText,
  planOriginalEpisodeAccess,
} from "@/lib/originalEpisodeOpen";
import type { EpisodeShowNotesStore } from "@/lib/episodeShowNotesStore";
import { formatDate } from "@/lib/timeUtils";
import type { Episode } from "@/types";

interface EpisodeCardProps {
  episode: Episode;
  onQueueChange?: (episodeId: number, queue: Episode["queue_state"]) => void;
  activeFocusEpisodeId?: number | null;
  onFocusPromptChange?: (episodeId: number, open: boolean) => void;
  podcastCover?: string;
  index?: number;
  priority?: EpisodeImagePriority;
  showNotesStore: EpisodeShowNotesStore;
}

function EpisodeCard({
  episode,
  onQueueChange,
  activeFocusEpisodeId,
  onFocusPromptChange,
  podcastCover,
  index = 0,
  priority = "medium",
  showNotesStore,
}: EpisodeCardProps) {
  const durationLabel = formatEpisodeDuration(episode.duration);
  const fileSizeLabel = formatEpisodeFileSize(episode.enclosure_length);
  const titleNumber = episode.title.trimStart().match(/^#?(\d+)\s*[.．、:：]/u)?.[1];
  const episodeNumberLabel = formatEpisodeNumber(episode.episode_no);
  const notes = episode.show_notes ?? "";
  const summary = notes.trimStart()
    .replace(/^【([^】]+)】\s*(?=\1[：:])/u, "")
    .replace(/\s+/gu, " ")
    .trim();
  const originalAccess = planOriginalEpisodeAccess(episode.link);
  const originalOpenUrl =
    originalAccess.state === "openable" ? originalAccess.openUrl : null;
  const showPlayButton = shouldShowEpisodePlayButton(episode.medium_url);
  const videoAction = planEpisodeVideoAction(
    episode.video_availability,
    originalOpenUrl,
  );
  const showNotes = shouldShowEpisodeShowNotes(
    notes,
    episode.has_show_notes,
  );
  const showNotesState = useEpisodeShowNotes(
    episode.id,
    showNotes,
    showNotesStore,
  );
  return (
    <article className="podcast-episode-card">
      <EpisodeThumbnail
        episode={episode}
        podcastCover={podcastCover}
        index={index}
        priority={priority}
      />
      <div className="podcast-episode-copy">
        <h3 className="type-reading">
          <EpisodeLink
            episodeID={episode.id}
            source="podcast"
            href={`/episodes/${episode.id}?from=podcast`}
            className="podcast-episode-title"
            title={episode.title}
          >
            {episode.title}
          </EpisodeLink>
        </h3>
        <div className="podcast-episode-meta type-secondary">
          {episodeNumberLabel && (!titleNumber || episodeNumberLabel !== `#${titleNumber}`) && (
            <span>{episodeNumberLabel}</span>
          )}
          <span>{formatDate(episode.published_date)}</span>
          {durationLabel && <span>{durationLabel}</span>}
          {fileSizeLabel && <span>{fileSizeLabel}</span>}
          {originalAccess.state !== "openable" && (
            <span data-original-access={originalAccess.state}>
              {originalEpisodeAccessText(originalAccess)}
            </span>
          )}
        </div>
        {showNotes && summary && (
          <p className="podcast-episode-show-notes-preview type-secondary">
            {summary}
          </p>
        )}
      </div>
      <div className="podcast-episode-actions">
        {showNotes && (
          <EpisodeShowNotes
            title={episode.title}
            summary={notes}
            isExpanded={showNotesState.isExpanded}
            status={showNotesState.status}
            document={showNotesState.document}
            onToggle={showNotesState.toggle}
            onRetry={() => void showNotesState.retry()}
          />
        )}
        <div className="podcast-episode-media-actions">
          <EpisodeQueueMenu
            key={episode.id}
            episode={episode}
            onQueueChange={onQueueChange}
            activeFocusEpisodeId={activeFocusEpisodeId}
            onFocusPromptChange={onFocusPromptChange}
          />
          {showPlayButton && (
            <button
              type="button"
              onClick={() => window.open(episode.medium_url, "_blank")}
              className="editorial-quiet-action editorial-quiet-action--icon"
              aria-label="听音频"
              title="听音频"
            >
              <IconPlayerPlay size={19} aria-hidden="true" stroke={1.8} />
            </button>
          )}
          {videoAction.show && (
            <a
              href={videoAction.href}
              target="_blank"
              rel="noopener noreferrer"
              className="editorial-quiet-action editorial-quiet-action--icon"
              aria-label="看视频"
              title="看视频"
            >
              <IconBrandYoutube size={19} aria-hidden="true" stroke={1.8} />
            </a>
          )}
          {originalAccess.state === "openable" && (
            <OriginalEpisodeActions access={originalAccess} />
          )}
        </div>
      </div>
    </article>
  );
}

// 自定义比较函数：只在关键 props 变化时才重新渲染
function arePropsEqual(
  prevProps: Readonly<EpisodeCardProps>,
  nextProps: Readonly<EpisodeCardProps>,
) {
  return (
    prevProps.episode.id === nextProps.episode.id &&
    prevProps.episode.queue_state === nextProps.episode.queue_state &&
    prevProps.onQueueChange === nextProps.onQueueChange &&
    prevProps.activeFocusEpisodeId === nextProps.activeFocusEpisodeId &&
    prevProps.onFocusPromptChange === nextProps.onFocusPromptChange &&
    prevProps.episode.title === nextProps.episode.title &&
    prevProps.episode.image_url === nextProps.episode.image_url &&
    prevProps.episode.medium_url === nextProps.episode.medium_url &&
    prevProps.episode.link === nextProps.episode.link &&
    prevProps.episode.episode_no === nextProps.episode.episode_no &&
    prevProps.episode.published_date === nextProps.episode.published_date &&
    prevProps.episode.duration === nextProps.episode.duration &&
    prevProps.episode.enclosure_length === nextProps.episode.enclosure_length &&
    prevProps.episode.show_notes === nextProps.episode.show_notes &&
    prevProps.episode.has_show_notes === nextProps.episode.has_show_notes &&
    prevProps.episode.video_availability ===
      nextProps.episode.video_availability &&
    prevProps.podcastCover === nextProps.podcastCover &&
    prevProps.index === nextProps.index &&
    prevProps.priority === nextProps.priority &&
    prevProps.showNotesStore === nextProps.showNotesStore
  );
}

// 使用 React.memo 包装组件
export default memo(EpisodeCard, arePropsEqual);

// 添加 displayName 用于调试
EpisodeCard.displayName = "EpisodeCard";

"use client";

import { IconExternalLink, IconFlame, IconPlus } from "@tabler/icons-react";
import EditorialTitle, { pageTitleFontWaitMs } from "@/components/layout/EditorialTitle";
import {
  formatPodcastDetailMetaLine,
  getPodcastDetailInfoCoverUrl,
  getPodcastDetailUpdateText,
  shouldShowPodcastPopularityBadge,
  shouldShowPodcastWebsiteLink,
} from "@/lib/podcastDetailDisplay";
import { getPodcastCardEpisodeCountText } from "@/lib/podcastCardDisplay";
import { formatDate, isValidDisplayDate } from "@/lib/timeUtils";
import type { Podcast, Tag } from "@/types";
import { PodcastDescription } from "./PodcastDescription";
import PodcastCover from "./PodcastCover";
import PodcastNotesEditor from "./PodcastNotesEditor";
import { PodcastTagPicker } from "./PodcastTagPicker";

interface PodcastDetailInfoProps {
  podcast: Podcast;
  tags: Tag[];
  notes: string;
  notesStatus?: "loading" | "error" | "ready";
  onReloadNotes?: () => void;
  isEditingNotes: boolean;
  isSavingNotes?: boolean;
  notesSaveError?: string;
  isUpdatingTags?: boolean;
  onNotesChange: (notes: string) => void;
  onEditNotes: () => void;
  onSaveNotes: () => void;
  onCancelNotesEdit: () => void;
  onTagsChange: (tags: Tag[]) => void;
}

export default function PodcastDetailInfo({
  podcast,
  tags,
  notes,
  notesStatus,
  onReloadNotes,
  isEditingNotes,
  isSavingNotes,
  notesSaveError,
  isUpdatingTags,
  onNotesChange,
  onEditNotes,
  onSaveNotes,
  onCancelNotesEdit,
  onTagsChange,
}: PodcastDetailInfoProps) {
  const oldestEpisodeDate = isValidDisplayDate(podcast.oldest_episode_date)
    ? formatDate(podcast.oldest_episode_date)
    : null;
  const showPopularity = shouldShowPodcastPopularityBadge(podcast.popularity_score);
  const showWebsite = shouldShowPodcastWebsiteLink(podcast.link);

  return (
    <article className="podcast-reading-hero" aria-label={podcast.title}>
      <div className="podcast-reading-copy">
        <figure className="podcast-reading-cover">
          <PodcastCover
            coverUrl={getPodcastDetailInfoCoverUrl(podcast)}
            title={podcast.title}
            priority="high"
            sizes="(max-width: 767px) 72px, 96px"
          />
        </figure>
        <header className="podcast-reading-heading">
          <EditorialTitle as="h1" fontWaitMs={pageTitleFontWaitMs} className="type-section-title">
            {podcast.title}
          </EditorialTitle>
          <p className="podcast-reading-meta type-secondary">
            {formatPodcastDetailMetaLine(
              podcast.author,
              podcast.episode_count,
              podcast.newest_episode_date,
              getPodcastCardEpisodeCountText(podcast),
              getPodcastDetailUpdateText(podcast),
            )}
          </p>
          {(oldestEpisodeDate || showPopularity || showWebsite) && (
            <div className="podcast-reading-facts type-secondary">
              {oldestEpisodeDate && <span>最早单集 {oldestEpisodeDate}</span>}
              {(showPopularity || showWebsite) && (
                <div className="podcast-reading-fact-actions">
                  {showPopularity && (
                    <span className="podcast-reading-popularity type-label">
                      <IconFlame size={16} aria-hidden="true" stroke={1.7} />
                      热度 {podcast.popularity_score}/10
                    </span>
                  )}
                  {showWebsite && (
                    <a
                      href={podcast.link}
                      target="_blank"
                      rel="noopener noreferrer"
                      className="editorial-quiet-action type-label"
                    >
                      节目官网
                      <IconExternalLink size={15} aria-hidden="true" stroke={1.7} />
                    </a>
                  )}
                </div>
              )}
            </div>
          )}
        </header>

        <PodcastDescription description={podcast.description} />
      </div>

      <div className="podcast-reading-management" role="region" aria-label="标签与备注">
        <div className="podcast-reading-tags">
          <p className="podcast-tag-heading type-label">标签</p>
          <PodcastTagPicker
            tags={tags}
            isUpdatingTags={isUpdatingTags}
            onTagsChange={onTagsChange}
          />
        </div>
        {notesStatus === "loading" ? (
          <p role="status">正在读取节目备注…</p>
        ) : notesStatus === "error" ? (
          <div role="alert">
            节目备注读取失败。 <button type="button" className="editorial-quiet-action" onClick={onReloadNotes}>重试读取备注</button>
          </div>
        ) : (
        <PodcastNotesEditor
          notes={notes}
          isEditingNotes={isEditingNotes}
          isSavingNotes={isSavingNotes}
          notesSaveError={notesSaveError}
          textareaRows={3}
          editButtonClassName="editorial-quiet-action type-label"
          saveButtonClassName="editorial-btn editorial-btn--primary"
          cancelButtonClassName="editorial-btn editorial-btn--ghost"
          readOnlyClassName="podcast-notes-readonly"
          emptyClassName="editorial-quiet-action editorial-quiet-action--icon podcast-add-action"
          addButtonContent={<IconPlus stroke={2.2} aria-hidden="true" />}
          onNotesChange={onNotesChange}
          onEditNotes={onEditNotes}
          onSaveNotes={onSaveNotes}
          onCancelNotesEdit={onCancelNotesEdit}
        />
        )}
      </div>
    </article>
  );
}

"use client";

import { IconCheck, IconChevronDown, IconChevronUp } from "@tabler/icons-react";
import { useId } from "react";
import type { Tag } from "@/types";

interface PodcastTagFilterProps {
  displayTags: Tag[];
  selectedTagIds: number[];
  hasMoreTags: boolean;
  showAllTags: boolean;
  /** 标签列表尚未到达（首次读取）。按默认折叠布局预留位置。 */
  pending?: boolean;
  initialWaitMs?: number;
  failed?: boolean;
  onRetry?: () => void;
  onTagToggle: (tagId: number | null) => void;
  onShowAllTagsChange: (showAllTags: boolean) => void;
}

// 预留占位芯片：数量与宽度接近默认折叠行的真实疏密（换行由 CSS 决定）。
const PENDING_TAG_WIDTHS = [86, 87, 88];

export default function PodcastTagFilter({
  displayTags,
  selectedTagIds,
  hasMoreTags,
  showAllTags,
  pending = false,
  initialWaitMs = 0,
  failed = false,
  onRetry,
  onTagToggle,
  onShowAllTagsChange,
}: PodcastTagFilterProps) {
  const listId = useId();

  if (pending && !failed) {
    return (
      <section className="podcast-library-filters is-pending" aria-label="标签筛选">
        <span className="podcast-library-filter-label">标签</span>
        <div
          className="podcast-library-filter-list"
          style={{ animationDelay: `-${initialWaitMs}ms` }}
          aria-hidden="true"
        >
          {PENDING_TAG_WIDTHS.map((width, index) => (
            <span
              key={index}
              className="podcast-library-filter-tag is-skeleton"
            >
              <span className="podcast-library-filter-chip">
                <span
                  className="editorial-skeleton-note"
                  style={{ width }}
                />
              </span>
            </span>
          ))}
        </div>
      </section>
    );
  }

  if (!failed && !selectedTagIds.length && displayTags.length === 0) {
    return null;
  }

  return (
    <section className="podcast-library-filters" aria-label="标签筛选">
      <span className="podcast-library-filter-label">标签</span>
      <div className="podcast-library-filter-actions">
        {selectedTagIds.length > 0 && (
          <button
            type="button"
            className="editorial-quiet-action"
            aria-label="清除标签"
            onClick={() => onTagToggle(null)}
          >
            清除
          </button>
        )}
        {hasMoreTags && (
          <button
            type="button"
            className="editorial-quiet-action"
            aria-controls={listId}
            aria-expanded={showAllTags}
            onClick={() => onShowAllTagsChange(!showAllTags)}
          >
            {showAllTags ? "收起标签" : "更多标签"}
            {showAllTags ? (
              <IconChevronUp aria-hidden="true" stroke={1.8} />
            ) : (
              <IconChevronDown aria-hidden="true" stroke={1.8} />
            )}
          </button>
        )}
      </div>
      <div id={listId} className="podcast-library-filter-list">
        {failed && (
          <>
            <span role="alert">标签读取失败</span>
            <button type="button" className="editorial-quiet-action" disabled={pending} onClick={onRetry}>
              {pending ? "正在重试" : "重试标签"}
            </button>
          </>
        )}
        {displayTags.map((tag) => {
          const isSelected = selectedTagIds.includes(tag.id);

          return (
            <button
              key={tag.id}
              type="button"
              className="podcast-library-filter-tag"
              onClick={() => onTagToggle(tag.id)}
              aria-pressed={isSelected}
            >
              <span className="podcast-library-filter-chip">
                <span className="podcast-library-filter-marker" aria-hidden="true">
                  {isSelected ? (
                    <IconCheck stroke={2.25} />
                  ) : (
                    <span
                      className="podcast-library-filter-dot"
                      style={{ backgroundColor: tag.color }}
                    />
                  )}
                </span>
                <span>{tag.name}</span>
              </span>
            </button>
          );
        })}
      </div>
    </section>
  );
}

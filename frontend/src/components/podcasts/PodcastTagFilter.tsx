"use client";

import { IconCheck, IconChevronDown, IconChevronUp } from "@tabler/icons-react";
import { useId } from "react";
import type { Tag } from "@/types";

interface PodcastTagFilterProps {
  displayTags: Tag[];
  selectedTagIds: number[];
  hasMoreTags: boolean;
  showAllTags: boolean;
  onTagToggle: (tagId: number | null) => void;
  onShowAllTagsChange: (showAllTags: boolean) => void;
}

export default function PodcastTagFilter({
  displayTags,
  selectedTagIds,
  hasMoreTags,
  showAllTags,
  onTagToggle,
  onShowAllTagsChange,
}: PodcastTagFilterProps) {
  const listId = useId();

  if (displayTags.length === 0) {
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

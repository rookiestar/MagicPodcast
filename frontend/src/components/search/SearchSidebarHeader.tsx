"use client";

import { IconArrowsDiagonal, IconSearch, IconX } from "@tabler/icons-react";
import { useRef, useState, type RefObject } from "react";
import EditorialTitle, { pageTitleFontWaitMs } from "@/components/layout/EditorialTitle";
import {
  getSearchTypeOptionConfigs,
  getSearchTypeOptionCount,
  getSearchTypeOptionLabel,
} from "@/lib/searchResultDisplay";
import type { SearchType } from "@/lib/searchSidebarState";

export const SEARCH_INPUT_ID = "search-workbench-input";

interface SearchSidebarHeaderProps {
  inputRef: RefObject<HTMLInputElement>;
  query: string;
  searchType: SearchType;
  podcastCount: number;
  episodeCount: number;
  fullPageHref?: string;
  onQueryChange: (query: string) => void;
  onClearQuery: () => void;
  onSearchTypeChange: (searchType: SearchType) => void;
  onClose?: () => void;
  onSubmit: () => void;
}

export function SearchSidebarHeader({
  inputRef,
  query,
  searchType,
  podcastCount,
  episodeCount,
  fullPageHref,
  onQueryChange,
  onClearQuery,
  onSearchTypeChange,
  onClose,
  onSubmit,
}: SearchSidebarHeaderProps) {
  const counts = { podcastCount, episodeCount };
  const isComposing = useRef(false);
  const [compositionText, setCompositionText] = useState<string | null>(null);
  const inputValue = compositionText ?? query;

  return (
    <header className="search-workbench-header">
      <div className="search-workbench-titlebar">
        <EditorialTitle as="h1" id="search-workbench-title" className="type-page-title" fontWaitMs={pageTitleFontWaitMs}>
          全站搜索
        </EditorialTitle>
        {fullPageHref && (
          // A document navigation opens the standalone route even when the drawer already owns its URL.
          <a className="search-full-page editorial-quiet-action type-label" href={fullPageHref}>
            打开搜索页
            <IconArrowsDiagonal size={15} stroke={1.7} aria-hidden="true" />
          </a>
        )}
        {onClose && (
          <button
            type="button"
            onClick={onClose}
            className="search-close editorial-quiet-action editorial-quiet-action--icon"
            aria-label="关闭搜索"
            title="关闭搜索（Esc）"
          >
            <IconX size={20} stroke={1.7} aria-hidden="true" />
          </button>
        )}
      </div>

      <form
        role="search"
        className="search-workbench-query"
        onSubmit={(event) => {
          event.preventDefault();
          if (!isComposing.current) onSubmit();
        }}
      >
        <div className="search-query-field editorial-search-focus">
          <IconSearch size={21} stroke={1.65} aria-hidden="true" />
          <input
            id={SEARCH_INPUT_ID}
            ref={inputRef}
            type="text"
            inputMode="search"
            enterKeyHint="search"
            autoComplete="off"
            value={inputValue}
            onCompositionStart={() => {
              isComposing.current = true;
            }}
            onChange={(event) => {
              const value = event.currentTarget.value;
              // Keep the IME draft in the input until the user confirms it.
              if (isComposing.current) {
                setCompositionText(value);
              } else {
                onQueryChange(value);
              }
            }}
            onCompositionEnd={(event) => {
              isComposing.current = false;
              setCompositionText(null);
              onQueryChange(event.currentTarget.value);
            }}
            placeholder="搜索节目、作者或单集"
            aria-label="搜索节目和单集"
          />
          {inputValue && (
            <button
              type="button"
              className="search-clear-query editorial-quiet-action editorial-quiet-action--icon"
              onClick={onClearQuery}
              aria-label="清除关键词"
              title="清除关键词"
            >
              <IconX size={16} stroke={1.7} aria-hidden="true" />
            </button>
          )}
        </div>
        <button type="submit" className="editorial-btn editorial-btn--primary" aria-label="提交搜索">
          搜索
        </button>
      </form>

      <div className="search-workbench-tabs editorial-tabs" role="group" aria-label="搜索范围">
        {getSearchTypeOptionConfigs().map((option) => {
          const count = getSearchTypeOptionCount(option.type, counts);
          return (
            <button
              key={option.type}
              type="button"
              className="editorial-tab"
              onClick={() => onSearchTypeChange(option.type)}
              aria-label={getSearchTypeOptionLabel(option.type, counts)}
              aria-pressed={searchType === option.type}
            >
              {option.label}
              {count > 0 && <span className="search-tab-count type-meta" aria-hidden="true">{count}</span>}
            </button>
          );
        })}
      </div>
    </header>
  );
}

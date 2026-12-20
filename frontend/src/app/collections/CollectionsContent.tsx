"use client";

import { getStoredCoverSource } from "@/lib/imageProxy";
import EditorialTitle, { pageTitleFontWaitMs } from "@/components/layout/EditorialTitle";
import { useMemo, useState, useEffect } from "react";
import Link from "next/link";
import { useRouter, useSearchParams } from "next/navigation";
import useSWR from "swr";
import { IconSearch } from "@tabler/icons-react";
import PageLayout from "@/components/layout/PageLayout";
import { useEditorialLoadingHint } from "@/hooks/useEditorialLoadingStage";
import EditorialLoadingHint from "@/components/ui/EditorialLoadingHint";
import PodcastCover from "@/components/podcasts/PodcastCover";
import CollectionCardCover from "./CollectionCardCover";
import useCollectionCoverStatus from "./useCollectionCoverStatus";
import CollectionImportForm from "@/components/collections/CollectionImportForm";
import {
  COLLECTIONS_PATH,
  collectionErrorMessage,
  fetchCollectionSummaries,
  formatCollectionDate,
} from "@/lib/collections";
import type { CollectionSummary } from "@/types/collection";

const collectionListFetcher = ([, search]: readonly [string, string]) =>
  fetchCollectionSummaries(search);

// 骨架行短线宽度（%），有限变化避免整屏等长。
const COLLECTION_SKELETON_ROWS: Array<[string, string, string]> = [
  ["64%", "82%", "48%"],
  ["52%", "74%", "44%"],
  ["70%", "86%", "52%"],
  ["48%", "78%", "40%"],
  ["62%", "84%", "46%"],
  ["56%", "76%", "42%"],
  ["66%", "88%", "50%"],
  ["50%", "72%", "44%"],
];

/**
 * 播客清单列表：标题搜索、导入入口与真实收录计数。
 * 仅展示外部发现资料，不改变个人播客库。
 */
export default function CollectionsContent() {
  const params = useSearchParams();
  const query = params.toString();
  const [searchDraft, setSearchDraft] = useState(params.get("search") ?? "");
  const [search, setSearch] = useState(params.get("search") ?? "");
  useEffect(() => {
    const value = new URLSearchParams(query).get("search") ?? "";
    setSearch(value);
    setSearchDraft(value);
  }, [query]);
  const router = useRouter();

  const { data, error, isLoading, mutate } = useSWR<CollectionSummary[]>(
    [COLLECTIONS_PATH, search],
    collectionListFetcher,
    {
      keepPreviousData: true,
      revalidateOnFocus: false,
      shouldRetryOnError: false,
    },
  );

  const collections = useMemo(() => data ?? [], [data]);
  const { listRef, coverFor, priorities, visibleTitleIds, recoverCover, retryPendingCovers, canRetryCovers } = useCollectionCoverStatus(collections);
  const failed = Boolean(error && !isLoading && collections.length === 0);
  // #714：首次读取期间清单位以浅色四格封面与短线预留，说明放首行；
  // 无清单、筛选无结果与读取失败各有其态（见下方分支）。
  const pending = isLoading && !data;
  const listHintReady = useEditorialLoadingHint(pending);

  const applySearch = (value: string) => {
    setSearchDraft(value);
    setSearch(value.trim());
    const next = new URLSearchParams(params.toString());
    if (value.trim()) next.set("search", value.trim());
    else next.delete("search");
    router.replace(`/collections${next.size ? `?${next}` : ""}`, {
      scroll: false,
    });
  };

  return (
    <PageLayout
      rootClassName="editorial-page-shell podcast-library-shell"
      className="collection-page"
    >
      <header className="collection-list-header editorial-page-toolbar sticky top-16 z-40">
        <div className="page-toolbar-desktop editorial-inset-rule">
          <div className="page-toolbar-title-group flex">
            <h1 className="editorial-section-title" data-editorial-display-text="true">
              播客清单
            </h1>
            {pending ? (
              listHintReady ? (
                <p className="page-toolbar-description hidden md:block">
                  <EditorialLoadingHint>正在读取清单…</EditorialLoadingHint>
                </p>
              ) : (
                <p className="page-toolbar-description hidden md:block">\u00A0</p>
              )
            ) : data ? (
              <p className="page-toolbar-description hidden md:block">
                {`${search ? "匹配" : "共"} ${collections.length} 份清单`}
              </p>
            ) : null}
          </div>
          <CollectionImportForm
            onImported={(id) => router.push(`/collections/${id}`)}
          />
        </div>
      </header>

      <div className="collection-toolbar">
        <div className="collection-search">
          <IconSearch size={17} aria-hidden="true" />
          <input
            type="search"
            value={searchDraft}
            onChange={(event) => applySearch(event.target.value)}
            placeholder="按清单标题搜索"
            aria-label="按清单标题搜索"
            className="editorial-field"
          />
          {searchDraft && (
            <button
              type="button"
              className="editorial-quiet-action"
              onClick={() => applySearch("")}
              aria-label="清空搜索并恢复列表"
            >
              清空
            </button>
          )}
        </div>
        {canRetryCovers && (
          <button type="button" className="editorial-quiet-action" onClick={retryPendingCovers}>
            重试加载封面
          </button>
        )}
      </div>

      {error && collections.length > 0 && (
        <p className="collection-form-error" role="alert">
          清单暂时无法刷新，保留上次内容。
          <button
            type="button"
            className="editorial-quiet-action"
            onClick={() => void mutate()}
          >
            重新尝试
          </button>
        </p>
      )}
      {pending ? (
        <ul className="collection-card-list is-skeleton" aria-busy="true">
          {COLLECTION_SKELETON_ROWS.map((widths, index) => {
            // 首行可访问：读屏提示放在这里（手机端唯一的加载说明），
            // 其余装饰占位与后续行整体对读屏隐藏。
            const isFirst = index === 0;
            return (
              <li
                key={index}
                className="collection-card is-skeleton"
                aria-hidden={isFirst ? undefined : true}
              >
                <div className="collection-card-covers is-skeleton" aria-hidden={isFirst || undefined}>
                  {[0, 1, 2, 3].map((cell) => (
                    <span key={cell} className="editorial-skeleton-cover" />
                  ))}
                </div>
                <div className="collection-card-main">
                  {isFirst ? (
                    <span className="collection-card-skeleton-hint md:hidden">
                      {listHintReady ? (
                        <EditorialLoadingHint>正在读取清单…</EditorialLoadingHint>
                      ) : (
                        "\u00A0"
                      )}
                    </span>
                  ) : (
                    <span
                      className="editorial-skeleton-line is-collection-title"
                      style={{ width: widths[0] }}
                      aria-hidden="true"
                    />
                  )}
                  <span
                    className="editorial-skeleton-note is-collection-desc"
                    style={{ width: widths[1] }}
                    aria-hidden={isFirst || undefined}
                  />
                  <span
                    className="editorial-skeleton-note is-collection-meta"
                    style={{ width: widths[2] }}
                    aria-hidden={isFirst || undefined}
                  />
                </div>
                <span
                  className="editorial-skeleton-note is-collection-date"
                  aria-hidden={isFirst || undefined}
                />
              </li>
            );
          })}
        </ul>
      ) : failed ? (
        <div className="collection-empty" role="alert">
          <h3>清单暂时无法读取</h3>
          <p>{collectionErrorMessage(error, "连接未成功，可稍后重试。")}</p>
          <button
            type="button"
            className="editorial-quiet-action"
            onClick={() => void mutate()}
          >
            重新尝试
          </button>
        </div>
      ) : collections.length === 0 && !isLoading ? (
        <div className="collection-empty" aria-live="polite">
          {search ? (
            <>
              <h3>没有匹配的清单</h3>
              <p>换个标题关键词，或清空搜索查看全部清单。</p>
            </>
          ) : (
            <>
              <h3>还没有导入任何清单</h3>
              <p>在上方粘贴小宇宙清单链接，即可导入。</p>
            </>
          )}
        </div>
      ) : (
        <ul ref={listRef} className="collection-card-list" aria-busy={isLoading}>
          {collections.map((collection) => {
            const cover = coverFor(collection);
            const priority = priorities.get(collection.id);
            return (
              <li key={collection.id} className="collection-card">
                {cover ? (
                  <CollectionCardCover
                    id={collection.id}
                    cover={cover}
                    priority={priority}
                    onUnavailable={(url) => recoverCover(collection, url)}
                  />
                ) : (
                  <div className="collection-card-covers">
                    {(collection.covers?.length ? collection.covers : [""])
                      .slice(0, 4)
                      .map((cover, index) => (
                        <PodcastCover
                          key={`${cover}-${index}`}
                          coverUrl={collection.cover_item_ids?.[index]
                            ? getStoredCoverSource("collection-items", collection.cover_item_ids[index], cover)
                            : cover}
                          title={`${collection.title}单集封面`}
                          index={index}
                          sizes="68px"
                        />
                      ))}
                  </div>
                )}
                <div className="collection-card-main">
                  <Link
                    href={`/collections/${collection.id}`}
                    className="collection-card-title"
                    data-collection-title={collection.id}
                    aria-label={collection.title}
                    prefetch={false}
                  >
                    <EditorialTitle
                      fontWaitMs={pageTitleFontWaitMs}
                      prepareFonts={visibleTitleIds.has(collection.id)}
                      collectionList
                    >
                      {collection.title}
                    </EditorialTitle>
                  </Link>
                  {collection.description && (
                    <p className="collection-card-description">
                      {collection.description}
                    </p>
                  )}
                  <p className="collection-card-meta">
                    {collection.total_known
                      ? `共 ${collection.item_count} 集`
                      : `已读取 ${collection.item_count} 集`}
                    <span>已收录 {collection.adopted_count} 集</span>
                    <a
                      href={collection.source_url}
                      target="_blank"
                      rel="noopener noreferrer"
                    >
                      {collection.platform === "xiaoyuzhoufm"
                        ? "小宇宙"
                        : collection.platform}{" "}
                      ↗
                    </a>
                  </p>
                </div>
                <time
                  className="collection-card-date"
                  dateTime={collection.created_at}
                >
                  {formatCollectionDate(collection.created_at)}导入
                </time>
              </li>
            );
          })}
        </ul>
      )}
    </PageLayout>
  );
}

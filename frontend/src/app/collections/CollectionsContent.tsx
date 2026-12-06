"use client";

import { getStoredCoverSource } from "@/lib/imageProxy";
import EditorialTitle from "@/components/layout/EditorialTitle";
import { useMemo, useState, useEffect } from "react";
import Link from "next/link";
import { useRouter, useSearchParams } from "next/navigation";
import useSWR from "swr";
import { IconSearch } from "@tabler/icons-react";
import PageLayout from "@/components/layout/PageLayout";
import PodcastCover from "@/components/podcasts/PodcastCover";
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
  const failed = Boolean(error && !isLoading && collections.length === 0);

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
            {data && (
              <p className="page-toolbar-description hidden md:block">
                {`${search ? "匹配" : "共"} ${collections.length} 份清单`}
              </p>
            )}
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
      {isLoading && !data && <p role="status">正在读取清单…</p>}
      {failed ? (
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
        <ul className="collection-card-list" aria-busy={isLoading}>
          {collections.map((collection) => (
            <li key={collection.id} className="collection-card">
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
              <div className="collection-card-main">
                <Link
                  href={`/collections/${collection.id}`}
                  className="collection-card-title"
                >
                  <EditorialTitle>{collection.title}</EditorialTitle>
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
          ))}
        </ul>
      )}
    </PageLayout>
  );
}

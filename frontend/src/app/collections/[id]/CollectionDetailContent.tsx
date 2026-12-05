"use client";

import EditorialTitle from "@/components/layout/EditorialTitle";
import { useMemo, useState, useEffect } from "react";
import Link from "next/link";
import { useRouter, useSearchParams } from "next/navigation";
import useSWR from "swr";
import {
  IconBookmarkPlus,
  IconChevronDown,
  IconChevronRight,
  IconExternalLink,
  IconRefresh,
  IconTrash,
} from "@tabler/icons-react";
import { OriginalEpisodeActions } from "@/components/common/OriginalEpisodeActions";
import PageLayout from "@/components/layout/PageLayout";
import PodcastCover from "@/components/podcasts/PodcastCover";
import RichText from "@/components/RichText";
import RefreshCollectionModal from "@/components/collections/RefreshCollectionModal";
import { planOriginalEpisodeAccess } from "@/lib/originalEpisodeOpen";
import { stripHtml } from "@/lib/textUtils";
import { positiveID } from "@/lib/navigation";
import { requestTypedConfirmation } from "@/lib/confirmation";
import {
  ADOPTED_FILTERS,
  adoptCollectionItem,
  collectionErrorMessage,
  collectionErrorCode,
  deleteCollection,
  fetchCollectionDetail,
  filterItemsByAdoptedState,
  formatCollectionDate,
  formatCollectionDuration,
} from "@/lib/collections";
import type {
  CollectionAdoptedFilter,
  CollectionItemDetail,
} from "@/types/collection";

const QUEUE_LABELS: Record<string, string> = {
  inbox: "已在 Inbox",
  focus: "已在 Focus",
  someday: "已在 Someday",
  done: "已完成",
};

function adoptedState(item: CollectionItemDetail): string {
  if (!item.adopted_episode_id) return "未收录";
  if (item.adopted_episode_queue && QUEUE_LABELS[item.adopted_episode_queue]) {
    return QUEUE_LABELS[item.adopted_episode_queue];
  }
  if (item.adopted_episode_dismissed_at) return "不感兴趣";
  return "已收录";
}

interface CollectionDetailContentProps {
  collectionID: number;
}

/**
 * 清单详情：保留原始顺序与逐集推荐语，区分推荐语、Show Notes 与
 * 真实个人收录状态。地址直达与刷新只读取，不写库、不触发加工。
 */
export default function CollectionDetailContent({
  collectionID,
}: CollectionDetailContentProps) {
  const [filter, setFilter] = useState<CollectionAdoptedFilter>("all");
  const params = useSearchParams();
  const query = params.toString();
  const [selectedItemID, setSelectedItemID] = useState<number | null>(
    positiveID(params.get("item")) ?? null,
  );
  const [adoptingItemIDs, setAdoptingItemIDs] = useState<Set<number>>(
    () => new Set(),
  );
  const [readbackNotice, setReadbackNotice] = useState("");
  useEffect(() => {
    const parsed = new URLSearchParams(query);
    const requested = parsed.get("filter");
    setFilter(
      requested === "adopted" || requested === "unadopted" ? requested : "all",
    );
    setSelectedItemID(positiveID(parsed.get("item")) ?? null);
  }, [query, collectionID]);
  const [adoptError, setAdoptError] = useState<{
    itemID: number;
    message: string;
  } | null>(null);
  const [isRefreshOpen, setRefreshOpen] = useState(false);
  const [refreshNotice, setRefreshNotice] = useState("");
  const [isDeleting, setDeleting] = useState(false);
  const router = useRouter();

  const { data, error, isLoading, mutate } = useSWR(
    collectionID > 0 ? `/api/v1/collections/${collectionID}` : null,
    () => fetchCollectionDetail(collectionID),
    {
      revalidateOnFocus: false,
      shouldRetryOnError: false,
    },
  );

  useEffect(() => {
    if (selectedItemID && data) {
      document
        .getElementById(`collection-item-${selectedItemID}`)
        ?.scrollIntoView?.({ block: "center" });
    }
  }, [selectedItemID, data, filter]);

  const confirmDelete = () => {
    const ack = requestTypedConfirmation({
      action: "删除清单",
      impact:
        "只删除清单及其未收录条目；已收录单集、队列、笔记与来源记录全部保留。",
      phrase: "删除清单",
    });
    if (!ack || isDeleting) return;
    setDeleting(true);
    void deleteCollection(collectionID)
      .then(() => {
        router.push("/collections");
      })
      .catch(() => {
        setDeleting(false);
        setRefreshNotice("删除失败，清单保持原样，可稍后重试。");
      });
  };

  const items = useMemo(() => data?.items ?? [], [data]);
  const visibleItems = useMemo(
    () => filterItemsByAdoptedState(items, filter),
    [items, filter],
  );

  const adopt = async (item: CollectionItemDetail) => {
    if (adoptingItemIDs.has(item.id)) return;
    setAdoptingItemIDs((current) => new Set([...current, item.id]));
    setAdoptError(null);
    try {
      // 收录后以服务端返回的真实状态刷新详情，不本地伪造队列状态。
      const result = await adoptCollectionItem(collectionID, item.id);
      await mutate((current) => {
        if (!current) return current;
        const updated = current.items.map((entry) =>
          entry.id === item.id
            ? {
                ...entry,
                adopted_episode_id: result.episode_id,
                adopted_episode_queue: result.queue_state,
                adopted_episode_dismissed_at: result.dismissed_at,
              }
            : entry,
        );
        return {
          ...current,
          items: updated,
          adopted_count: updated.filter(
            (entry) => entry.adopted_episode_id !== null,
          ).length,
        };
      }, false);
      setReadbackNotice("");
      void mutate().catch(() =>
        setReadbackNotice("已收录，最新清单暂时无法读取，可重试。"),
      );
    } catch (caught) {
      const code = collectionErrorCode(caught);
      setAdoptError({
        itemID: item.id,
        message:
          code === "EPISODE_DELETED"
            ? "这一集曾从个人库删除，收录不会自动恢复。"
            : collectionErrorMessage(caught, "收录失败，可稍后重试。"),
      });
    } finally {
      setAdoptingItemIDs((current) => {
        const next = new Set(current);
        next.delete(item.id);
        return next;
      });
    }
  };

  if (collectionID === 0) {
    return (
      <PageLayout
        rootClassName="editorial-page-shell podcast-library-shell"
        className="collection-page"
      >
        <div className="collection-empty" role="alert">
          <h3>清单地址无效</h3>
          <button
            type="button"
            className="editorial-quiet-action"
            onClick={() => void mutate()}
          >
            重新尝试
          </button>
          <Link href="/collections" className="editorial-quiet-action">
            返回播客清单
          </Link>
        </div>
      </PageLayout>
    );
  }

  if (error && !data) {
    return (
      <PageLayout
        rootClassName="editorial-page-shell podcast-library-shell"
        className="collection-page"
      >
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
          <Link href="/collections" className="editorial-quiet-action">
            返回播客清单
          </Link>
        </div>
      </PageLayout>
    );
  }

  if (isLoading || !data) {
    return (
      <PageLayout
        rootClassName="editorial-page-shell podcast-library-shell"
        className="collection-page"
      >
        <div className="collection-empty" aria-live="polite" aria-busy="true">
          <h3>正在读取清单…</h3>
        </div>
      </PageLayout>
    );
  }

  const failedFilterCount = items.length - visibleItems.length;

  return (
    <PageLayout
      rootClassName="editorial-page-shell podcast-library-shell"
      className="collection-page"
      toolbar={{
        title: data.title,
        description: `${
          data.total_known
            ? `共 ${data.item_count} 集`
            : `已读取 ${data.item_count} 集`
        } · 已收录 ${data.adopted_count} 集`,
        mobileDescription: `已收录 ${data.adopted_count} 集`,
        breadcrumbs: [{ label: "播客清单", href: "/collections" }],
        rightContent: (
          <div className="collection-toolbar-actions">
            <button
              className="editorial-quiet-action"
              onClick={() => setRefreshOpen(true)}
            >
              <IconRefresh size={18} aria-hidden="true" /> 刷新清单
            </button>
            <a
              href={data.source_url}
              target="_blank"
              rel="noopener noreferrer"
              aria-label="在小宇宙查看清单"
              title="在小宇宙查看清单"
              className="editorial-quiet-action editorial-quiet-action--icon"
            >
              <IconExternalLink size={18} aria-hidden="true" />
            </a>
            <button
              className="editorial-quiet-action editorial-quiet-action--icon"
              title="删除清单"
              aria-label="删除清单"
              disabled={isDeleting}
              onClick={confirmDelete}
            >
              <IconTrash size={18} aria-hidden="true" />
            </button>
          </div>
        ),
        className: "editorial-page-toolbar",
      }}
    >
      {(error || readbackNotice) && (
        <p className="collection-form-error" role="alert">
          {readbackNotice || "最新清单暂时无法读取，保留上次内容。"}
          <button
            type="button"
            className="editorial-quiet-action"
            onClick={() => void mutate()}
          >
            重新尝试
          </button>
        </p>
      )}
      {data.description && (
        <p className="collection-detail-description">{data.description}</p>
      )}

      {refreshNotice && (
        <p className="collection-form-error" role="alert">
          {refreshNotice}
        </p>
      )}

      <RefreshCollectionModal
        isOpen={isRefreshOpen}
        collectionID={collectionID}
        onClose={() => setRefreshOpen(false)}
        onApplied={(result) => {
          setRefreshNotice(
            result.no_changes
              ? "没有变化，已记录本次检查时间。"
              : `已应用刷新，当前 ${result.item_count} 条，已收录关联保留 ${result.adopted_kept_count} 条。`,
          );
          void mutate().catch(() =>
            setReadbackNotice("刷新已保存，最新清单暂时无法读取，可重试。"),
          );
        }}
      />

      <div className="collection-toolbar">
        <div
          className="podcast-subscription-filter collection-status-filters"
          role="group"
          aria-label="收录状态筛选"
        >
          {ADOPTED_FILTERS.map((option) => (
            <button
              key={option.value}
              type="button"
              className={filter === option.value ? "is-active" : ""}
              aria-pressed={filter === option.value}
              onClick={() => {
                setFilter(option.value);
                const next = new URLSearchParams(params.toString());
                next.set("filter", option.value);
                router.push(`/collections/${collectionID}?${next}`, {
                  scroll: false,
                });
              }}
            >
              <span>{option.label}</span>
              <strong>
                {option.value === "all"
                  ? data.item_count
                  : option.value === "adopted"
                    ? data.adopted_count
                    : data.item_count - data.adopted_count}
              </strong>
            </button>
          ))}
        </div>
      </div>

      {visibleItems.length === 0 ? (
        <div className="collection-empty" aria-live="polite">
          <h3>当前筛选没有条目</h3>
          {failedFilterCount > 0 && (
            <p>切回“全部”查看清单中的 {items.length} 个条目。</p>
          )}
        </div>
      ) : (
        <ol className="collection-item-list">
          {visibleItems.map((item) => {
            const expanded = selectedItemID === item.id;
            const meta = [
              item.podcast_title,
              item.podcast_author,
              formatCollectionDuration(item.duration),
              formatCollectionDate(item.published_at),
              item.pay_type && item.pay_type !== "FREE" && "付费单集",
              item.is_private_media
                ? "私密音频"
                : item.audio_available === false && "暂无可用音频",
            ]
              .filter(Boolean)
              .join(" · ");
            return (
              <li
                key={item.id}
                id={`collection-item-${item.id}`}
                className="collection-item"
                data-testid="collection-item"
              >
                <span className="collection-item-index">
                  {item.position + 1}
                </span>
                <div className="collection-item-cover">
                  <PodcastCover
                    coverUrl={item.image_url || item.podcast_cover_url}
                    title={item.episode_title}
                    sizes="48px"
                  />
                </div>
                <div className="collection-item-main">
                  <h3 className="collection-item-title">
                    <button
                      type="button"
                      aria-expanded={expanded}
                      aria-controls={`collection-expanded-${item.id}`}
                      onClick={() => {
                        const next = new URLSearchParams(params.toString());
                        if (expanded) next.delete("item");
                        else next.set("item", String(item.id));
                        setSelectedItemID(expanded ? null : item.id);
                        router.push(
                          `/collections/${collectionID}${next.size ? `?${next}` : ""}`,
                          { scroll: false },
                        );
                      }}
                    >
                      <EditorialTitle>{item.episode_title}</EditorialTitle>
                      <IconChevronDown size={15} aria-hidden="true" />
                    </button>
                  </h3>
                  <p className="collection-item-meta">{meta}</p>
                  {item.recommendation ? (
                    <p
                      className={`collection-excerpt ${expanded ? "is-expanded" : ""}`}
                    >
                      <span>推荐语</span>
                      {item.recommendation}
                    </p>
                  ) : !expanded && item.shownotes ? (
                    <p className="collection-excerpt">
                      <span>节目简介</span>
                      {stripHtml(item.shownotes, 140)}
                    </p>
                  ) : null}
                </div>
                <div className="collection-row-action">
                  {item.adopted_episode_id ? (
                    <Link
                      href={`/episodes/${item.adopted_episode_id}`}
                      className="editorial-quiet-action"
                      title="查看收录单集"
                    >
                      <span>{adoptedState(item)}</span>
                      <IconChevronRight size={15} aria-hidden="true" />
                    </Link>
                  ) : (
                    <button
                      type="button"
                      className="editorial-quiet-action"
                      title="加入 Inbox"
                      disabled={adoptingItemIDs.has(item.id)}
                      onClick={() => void adopt(item)}
                    >
                      <IconBookmarkPlus size={18} aria-hidden="true" />
                      <span>
                        {adoptingItemIDs.has(item.id)
                          ? "正在收录…"
                          : "加入 Inbox"}
                      </span>
                    </button>
                  )}
                </div>
                {adoptError?.itemID === item.id && (
                  <p className="collection-form-error" role="alert">
                    {adoptError.message}
                  </p>
                )}
                <div
                  id={`collection-expanded-${item.id}`}
                  hidden={!expanded}
                  className="collection-expanded"
                >
                  {expanded && (
                    <>
                      {item.shownotes && (
                        <>
                          <h4>Show Notes</h4>
                          <RichText html={item.shownotes} preserveLineBreaks />
                        </>
                      )}
                      <OriginalEpisodeActions
                        access={planOriginalEpisodeAccess(item.episode_url)}
                      />
                    </>
                  )}
                </div>
              </li>
            );
          })}
        </ol>
      )}
    </PageLayout>
  );
}

export function parseCollectionID(raw: string | string[] | undefined): number {
  return positiveID(Array.isArray(raw) ? raw[0] : raw) ?? 0;
}

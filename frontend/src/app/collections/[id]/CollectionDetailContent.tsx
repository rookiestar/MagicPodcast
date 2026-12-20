"use client";

import { getStoredCoverSource } from "@/lib/imageProxy";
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
import { useEditorialLoadingHint } from "@/hooks/useEditorialLoadingStage";
import EditorialLoadingHint from "@/components/ui/EditorialLoadingHint";
import RichText from "@/components/RichText";
import RefreshCollectionModal from "@/components/collections/RefreshCollectionModal";
import { planOriginalEpisodeAccess } from "@/lib/originalEpisodeOpen";
import { stripHtml } from "@/lib/textUtils";
import { positiveID } from "@/lib/navigation";
import { requestTypedConfirmation } from "@/lib/confirmation";
import { toast } from "@/lib/toast";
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
  const [deleteError, setDeleteError] = useState("");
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

  // #714：等待期间标题位约 1s 后补说明（hook 需无条件调用）。
  const detailHintReady = useEditorialLoadingHint(isLoading, collectionID);

  const confirmDelete = () => {
    const ack = requestTypedConfirmation({
      action: "删除清单",
      impact:
        "只删除清单及其未收录条目；已收录单集、队列、笔记与来源记录全部保留。",
      phrase: "删除清单",
    });
    if (!ack || isDeleting) return;
    setDeleteError("");
    setDeleting(true);
    void deleteCollection(collectionID)
      .then(() => {
        router.push("/collections");
      })
      .catch(() => {
        setDeleting(false);
        setDeleteError("删除失败，清单保持原样，可稍后重试。");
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
      void mutate();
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
          <Link href="/collections" className="editorial-quiet-action editorial-back-link">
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
          <Link href="/collections" className="editorial-quiet-action editorial-back-link">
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
        toolbar={{
          title: detailHintReady ? (
            <EditorialLoadingHint>正在读取清单…</EditorialLoadingHint>
          ) : (
            "\u00A0"
          ),
          breadcrumbs: [{ label: "播客清单", href: "/collections" }],
          rightContent: (
            <div className="collection-toolbar-actions" aria-hidden="true">
              <span className="editorial-quiet-action">刷新清单</span>
            </div>
          ),
          className: "editorial-page-toolbar",
        }}
      >
        <p className="collection-detail-description" aria-hidden="true">
          <span className="editorial-skeleton-note is-detail-desc" />
        </p>
        <div className="collection-detail-filters" aria-hidden="true">
          {["全部", "未收录", "已收录"].map((label) => (
            <span
              key={label}
              className="collection-detail-filter is-skeleton"
            >
              {label}
              <strong>—</strong>
            </span>
          ))}
        </div>
        <ol className="collection-item-list is-skeleton" aria-hidden="true">
          {COLLECTION_ITEM_SKELETON_ROWS.map((width, index) => (
            <li key={index} className="collection-item is-skeleton">
              <span className="collection-item-index is-skeleton">{index + 1}</span>
              <div className="collection-item-cover is-skeleton">
                <span className="editorial-skeleton-cover" />
              </div>
              <div className="collection-item-main">
                <h3 className="collection-item-title">
                  <span className="editorial-skeleton-line is-item-title" style={{ width }} />
                </h3>
                <p className="collection-item-meta">
                  <span className="editorial-skeleton-note is-item-meta" />
                  <span className="editorial-skeleton-note is-item-meta is-second" />
                </p>
                <p className="collection-excerpt">
                  <span className="editorial-skeleton-note is-item-excerpt" />
                </p>
              </div>
            </li>
          ))}
        </ol>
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
      {error && (
        <p className="collection-form-error" role="alert">
          最新清单暂时无法读取，保留上次内容。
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

      {deleteError && (
        <p className="collection-form-error" role="alert">
          {deleteError}
        </p>
      )}

      <RefreshCollectionModal
        isOpen={isRefreshOpen}
        collectionID={collectionID}
        onClose={() => setRefreshOpen(false)}
        onApplied={(result) => {
          if (result.no_changes) {
            toast.info("清单暂无变化，已记录检查时间。");
          } else {
            toast.success(
              `清单已刷新，共 ${result.item_count} 集，保留 ${result.adopted_kept_count} 集已收录记录。`,
            );
          }
          void mutate();
        }}
      />

      <div
        className="editorial-tabs collection-status-filters"
        role="group"
        aria-label="收录状态筛选"
      >
        {ADOPTED_FILTERS.map((option) => (
          <button
            key={option.value}
            type="button"
            className="editorial-tab"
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
            <span className="collection-filter-count">
              {option.value === "all"
                ? data.item_count
                : option.value === "adopted"
                  ? data.adopted_count
                  : data.item_count - data.adopted_count}
            </span>
          </button>
        ))}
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
                    coverUrl={getStoredCoverSource("collection-items", item.id, item.image_url || item.podcast_cover_url)}
                    title={item.episode_title}
                    sizes="48px"
                    followViewport
                    priority="low"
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
                      <EditorialTitle visibleListTitle>{item.episode_title}</EditorialTitle>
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


// #714：清单详情骨架行标题宽度序列（有限变化，避免整屏等长）。
const COLLECTION_ITEM_SKELETON_ROWS = ["58%", "44%", "66%", "38%", "52%", "60%", "46%", "55%"];

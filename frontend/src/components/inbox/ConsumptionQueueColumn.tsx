"use client";

import { getEpisodeCoverSource } from "@/lib/imageProxy";
import EditorialTitle from "@/components/layout/EditorialTitle";
import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type CSSProperties,
  type KeyboardEvent as ReactKeyboardEvent,
  type ReactNode,
} from "react";
import { createPortal } from "react-dom";
import Link from "next/link";
import { useDraggable, useDroppable } from "@dnd-kit/core";
import {
  SortableContext,
  useSortable,
  verticalListSortingStrategy,
} from "@dnd-kit/sortable";
import {
  IconAlertTriangle,
  IconArrowRight,
  IconArrowsExchange,
  IconCircleCheck,
  IconClock,
  IconGripVertical,
  IconRefresh,
} from "@tabler/icons-react";
import PlainImage from "@/components/ui/PlainImage";
import { getOptimizedImageUrl } from "@/lib/imageOptimization";
import {
  CONSUMPTION_QUEUES,
  type ConsumptionItem,
  type ConsumptionQueue,
} from "@/types/consumption";
import {
  formatActivityDate,
  formatCompletedDate,
  formatDuration,
  formatPublishedDate,
  QUEUE_PRESENTATION,
} from "./presentation";
import {
  episodeDragId,
  queueDropId,
  type QueueDragData,
  type QueuePlacementPreview,
} from "./drag";
import QueueIcon from "./QueueIcon";
import { TranscriptStatus } from "./TranscriptControls";
import styles from "./InboxPage.module.css";

interface ConsumptionQueueColumnProps {
  queue: ConsumptionQueue;
  items: ConsumptionItem[];
  count: number | null;
  transcriptOnly: boolean;
  historyHref: string;
  emptyAction: ReactNode;
  hasMore: boolean;
  isLoading: boolean;
  error: string | null;
  focusLimit: number;
  isFocusOverLimit: boolean;
  busyEpisodes: ReadonlySet<number>;
  onRetry: () => void;
  onOpen: (item: ConsumptionItem, trigger: HTMLButtonElement) => void;
  onMove: (
    item: ConsumptionItem,
    target: ConsumptionQueue,
  ) => Promise<ConsumptionItem | undefined>;
  dragEnabled: boolean;
  dragPreview: QueuePlacementPreview | null;
}

function ConsumptionCard({
  item,
  busy,
  onOpen,
  onMove,
  cardRef,
  cardStyle,
  isDragging = false,
  dragHandle,
  showInsertBefore = false,
  showInsertAfter = false,
}: {
  item: ConsumptionItem;
  busy: boolean;
  onOpen: (item: ConsumptionItem, trigger: HTMLButtonElement) => void;
  onMove: (
    item: ConsumptionItem,
    target: ConsumptionQueue,
  ) => Promise<ConsumptionItem | undefined>;
  cardRef?: (node: HTMLElement | null) => void;
  cardStyle?: CSSProperties;
  isDragging?: boolean;
  dragHandle?: ReactNode;
  showInsertBefore?: boolean;
  showInsertAfter?: boolean;
}) {
  const [menuOpen, setMenuOpen] = useState(false);
  const [menuPosition, setMenuPosition] = useState<{
    top: number;
    right: number;
  } | null>(null);
  const menuRef = useRef<HTMLDivElement>(null);
  const menuTriggerRef = useRef<HTMLButtonElement>(null);
  const currentQueue = item.queue_state;
  const menuId = `consumption-move-menu-${item.episode_id}`;
  const transcriptStatusId = `consumption-transcript-${item.episode_id}`;
  const coverSource = getOptimizedImageUrl(
    getEpisodeCoverSource(item) || "",
    96,
  );

  const updateMenuPosition = useCallback(() => {
    const trigger = menuTriggerRef.current;
    if (!trigger) return;
    const rect = trigger.getBoundingClientRect();
    const menuHeight = menuRef.current?.getBoundingClientRect().height ?? 0;
    const viewportMargin = 8;
    const triggerGap = 5;
    const belowTop = rect.bottom + triggerGap;
    const fitsBelow =
      menuHeight === 0 ||
      belowTop + menuHeight <= window.innerHeight - viewportMargin;
    setMenuPosition({
      top: fitsBelow
        ? belowTop
        : Math.max(viewportMargin, rect.top - menuHeight - triggerGap),
      right: Math.max(viewportMargin, window.innerWidth - rect.right),
    });
  }, []);

  useLayoutEffect(() => {
    if (!menuOpen) return;
    updateMenuPosition();
  }, [menuOpen, updateMenuPosition]);

  useEffect(() => {
    if (!menuOpen) return;
    menuRef.current
      ?.querySelector<HTMLButtonElement>('[role="menuitem"]')
      ?.focus();
    const closeOnOutsidePointerDown = (event: PointerEvent) => {
      const target = event.target;
      if (
        target instanceof Node &&
        (menuRef.current?.contains(target) ||
          menuTriggerRef.current?.contains(target))
      ) {
        return;
      }
      setMenuOpen(false);
    };
    const closeOnEscape = (event: KeyboardEvent) => {
      if (event.key !== "Escape") return;
      setMenuOpen(false);
      menuTriggerRef.current?.focus();
    };
    const visualViewport = window.visualViewport;
    document.addEventListener("pointerdown", closeOnOutsidePointerDown, true);
    document.addEventListener("keydown", closeOnEscape);
    window.addEventListener("resize", updateMenuPosition);
    window.addEventListener("scroll", updateMenuPosition, true);
    visualViewport?.addEventListener("resize", updateMenuPosition);
    visualViewport?.addEventListener("scroll", updateMenuPosition);
    return () => {
      document.removeEventListener(
        "pointerdown",
        closeOnOutsidePointerDown,
        true,
      );
      document.removeEventListener("keydown", closeOnEscape);
      window.removeEventListener("resize", updateMenuPosition);
      window.removeEventListener("scroll", updateMenuPosition, true);
      visualViewport?.removeEventListener("resize", updateMenuPosition);
      visualViewport?.removeEventListener("scroll", updateMenuPosition);
    };
  }, [menuOpen, updateMenuPosition]);

  const handleMove = async (target: ConsumptionQueue) => {
    setMenuOpen(false);
    await onMove(item, target);
  };

  const handleMenuKeyDown = (
    event: ReactKeyboardEvent<HTMLDivElement>,
  ) => {
    const items = Array.from(
      menuRef.current?.querySelectorAll<HTMLButtonElement>(
        '[role="menuitem"]:not(:disabled)',
      ) ?? [],
    );
    if (items.length === 0) return;

    const currentIndex = items.indexOf(
      document.activeElement as HTMLButtonElement,
    );
    let nextIndex: number;
    switch (event.key) {
      case "ArrowDown":
        nextIndex = (currentIndex + 1) % items.length;
        break;
      case "ArrowUp":
        nextIndex = (currentIndex - 1 + items.length) % items.length;
        break;
      case "Home":
        nextIndex = 0;
        break;
      case "End":
        nextIndex = items.length - 1;
        break;
      default:
        return;
    }

    event.preventDefault();
    items[nextIndex]?.focus();
  };

  const toggleMenu = () => {
    if (menuOpen) {
      setMenuOpen(false);
      return;
    }
    updateMenuPosition();
    setMenuOpen(true);
  };

  return (
    <article
      ref={cardRef}
      style={cardStyle}
      className={`${styles.card}${isDragging ? ` ${styles.cardDragging}` : ""}${
        showInsertBefore ? ` ${styles.cardInsertBefore}` : ""
      }${
        showInsertAfter ? ` ${styles.cardInsertAfter}` : ""
      }`}
      aria-busy={busy}
      data-episode-id={item.episode_id}
    >
      <button
        type="button"
        className={styles.cardMain}
        onClick={(event) => onOpen(item, event.currentTarget)}
        id={`episode-entry-inbox-${item.episode_id}`}
        aria-label={`打开 ${item.episode_title} 明细`}
        aria-describedby={item.has_transcript ? transcriptStatusId : undefined}
      >
        <span className={styles.coverFrame} aria-hidden="true">
          {coverSource ? (
            <PlainImage
              src={coverSource}
              alt=""
              width={54}
              height={54}
              loading="lazy"
              decoding="async"
              className={styles.cover}
            />
          ) : (
            <span className={styles.coverFallback}>
              {item.podcast_title.trim().slice(0, 1) || "M"}
            </span>
          )}
        </span>
        <span className={styles.cardCopy}>
          <span className={styles.podcastLine}>
            {item.podcast_title}
            {item.episode_no ? ` · ${item.episode_no}` : ""}
          </span>
          <EditorialTitle as="span"
            className={styles.episodeTitle}
            data-editorial-display-text="true"
          >
            {item.episode_title}
          </EditorialTitle>
          <span className={styles.cardMeta}>
            {formatDuration(item.duration)}
            <span aria-hidden="true">·</span>
            {formatPublishedDate(item.published_date)}
          </span>
        </span>
      </button>

      <div className={styles.cardFooter}>
        <div className={styles.cardStatus}>
          <div className={styles.cardSignals}>
            {item.in_progress_at && currentQueue !== "done" && (
              <span className={styles.progressSignal}>
                <IconArrowRight size={14} stroke={1.8} aria-hidden="true" />
                进行中
              </span>
            )}
            {currentQueue === "done" && item.completed_at && (
              <span className={styles.completedSignal}>
                <IconCircleCheck size={14} stroke={1.8} aria-hidden="true" />
                完成于 {formatCompletedDate(item.completed_at)}
              </span>
            )}
            {item.attention === "stale" && (
              <span className={styles.staleSignal}>
                <IconClock size={14} stroke={1.8} aria-hidden="true" />
                已放置 7 天
              </span>
            )}
            {item.attention === "review" && (
              <span className={styles.reviewSignal}>
                <IconAlertTriangle size={14} stroke={1.8} aria-hidden="true" />
                需要复盘
              </span>
            )}
            {currentQueue !== "done" &&
              !item.in_progress_at &&
              !item.attention &&
              item.activity_at && (
                <span className={styles.activitySignal}>
                  更新于 {formatActivityDate(item.activity_at)}
                </span>
              )}
          </div>
          {item.has_transcript && (
            <TranscriptStatus id={transcriptStatusId} iconOnly />
          )}
        </div>

        <div className={styles.cardActions}>
          {dragHandle}
          {currentQueue !== "done" && (
            <button
              type="button"
              className="editorial-quiet-action editorial-quiet-action--icon"
              disabled={busy}
              onClick={() => void handleMove("done")}
              aria-label={`将 ${item.episode_title} 标记完成`}
              title="标记完成"
            >
              <IconCircleCheck size={16} stroke={1.8} aria-hidden="true" />
            </button>
          )}
          <button
            ref={menuTriggerRef}
            type="button"
            className="editorial-quiet-action editorial-quiet-action--icon"
            disabled={busy}
            onClick={toggleMenu}
            aria-label={`将 ${item.episode_title} 移动到其他队列`}
            aria-haspopup="menu"
            aria-expanded={menuOpen}
            aria-controls={menuOpen ? menuId : undefined}
            title="移动到其他队列"
          >
            <IconArrowsExchange size={16} stroke={1.8} aria-hidden="true" />
          </button>
        </div>
      </div>
      {menuOpen && menuPosition && typeof document !== "undefined"
        ? createPortal(
            <div
              ref={menuRef}
              id={menuId}
              className={styles.moveMenuPopover}
              style={menuPosition}
              role="menu"
              aria-label={`移动 ${item.episode_title}`}
              onKeyDown={handleMenuKeyDown}
            >
              {CONSUMPTION_QUEUES.filter(
                (queue) => queue !== currentQueue,
              ).map((queue) => (
                <button
                  key={queue}
                  type="button"
                  role="menuitem"
                  onClick={() => void handleMove(queue)}
                >
                  <QueueIcon queue={queue} size={16} />
                  {queue === "done"
                    ? "标记完成"
                    : `移至 ${QUEUE_PRESENTATION[queue].label}`}
                </button>
              ))}
            </div>,
            document.body,
          )
        : null}
      {busy && (
        <span className={styles.cardBusy} role="status">
          正在保存队列状态…
        </span>
      )}
    </article>
  );
}

function SortableConsumptionCard({
  item,
  queue,
  busy,
  onOpen,
  onMove,
  showInsertBefore,
  showInsertAfter,
}: {
  item: ConsumptionItem;
  queue: ConsumptionQueue;
  busy: boolean;
  onOpen: (item: ConsumptionItem, trigger: HTMLButtonElement) => void;
  onMove: (
    item: ConsumptionItem,
    target: ConsumptionQueue,
  ) => Promise<ConsumptionItem | undefined>;
  showInsertBefore: boolean;
  showInsertAfter: boolean;
}) {
  const {
    attributes,
    listeners,
    setActivatorNodeRef,
    setNodeRef,
    transform,
    transition,
    isDragging,
  } = useSortable({
    id: episodeDragId(item.episode_id),
    disabled: busy,
    data: {
      kind: "item",
      queue,
      episodeId: item.episode_id,
    } satisfies QueueDragData,
  });

  const cardStyle: CSSProperties = {
    transform: transform
      ? `translate3d(${transform.x}px, ${transform.y}px, 0)`
      : undefined,
    transition,
  };

  return (
    <ConsumptionCard
      item={item}
      busy={busy}
      onOpen={onOpen}
      onMove={onMove}
      cardRef={setNodeRef}
      cardStyle={cardStyle}
      isDragging={isDragging}
      showInsertBefore={showInsertBefore}
      showInsertAfter={showInsertAfter}
      dragHandle={
        <button
          ref={setActivatorNodeRef}
          type="button"
          className={styles.dragHandle}
          disabled={busy}
          aria-label={`拖动《${item.episode_title}》调整队列`}
          title="拖动调整队列"
          {...attributes}
          {...listeners}
        >
          <IconGripVertical size={18} stroke={1.9} aria-hidden="true" />
        </button>
      }
    />
  );
}

function DraggableCompletedCard({
  item,
  busy,
  onOpen,
  onMove,
}: {
  item: ConsumptionItem;
  busy: boolean;
  onOpen: (item: ConsumptionItem, trigger: HTMLButtonElement) => void;
  onMove: (
    item: ConsumptionItem,
    target: ConsumptionQueue,
  ) => Promise<ConsumptionItem | undefined>;
}) {
  const {
    attributes,
    listeners,
    setNodeRef,
    setActivatorNodeRef,
    transform,
    isDragging,
  } = useDraggable({
    id: episodeDragId(item.episode_id),
    disabled: busy,
    data: {
      kind: "item",
      queue: "done",
      episodeId: item.episode_id,
    } satisfies QueueDragData,
  });

  return (
    <ConsumptionCard
      item={item}
      busy={busy}
      onOpen={onOpen}
      onMove={onMove}
      cardRef={setNodeRef}
      cardStyle={{
        transform: transform
          ? `translate3d(${transform.x}px, ${transform.y}px, 0)`
          : undefined,
      }}
      isDragging={isDragging}
      dragHandle={
        <button
          ref={setActivatorNodeRef}
          type="button"
          className={styles.dragHandle}
          disabled={busy}
          aria-label={`拖动《${item.episode_title}》重新处理`}
          title="拖出最近完成以重新处理"
          {...attributes}
          {...listeners}
        >
          <IconGripVertical size={18} stroke={1.9} aria-hidden="true" />
        </button>
      }
    />
  );
}

function QueueCards({
  queue,
  items,
  busyEpisodes,
  onOpen,
  onMove,
  dragEnabled,
  dragPreview,
}: {
  queue: ConsumptionQueue;
  items: ConsumptionItem[];
  busyEpisodes: ReadonlySet<number>;
  onOpen: (item: ConsumptionItem, trigger: HTMLButtonElement) => void;
  onMove: (
    item: ConsumptionItem,
    target: ConsumptionQueue,
  ) => Promise<ConsumptionItem | undefined>;
  dragEnabled: boolean;
  dragPreview: QueuePlacementPreview | null;
}) {
  const previewForQueue =
    queue !== "done" && dragPreview?.queue === queue ? dragPreview : null;
  const renderCard = (item: ConsumptionItem, index: number) => {
    const showInsertBefore =
      previewForQueue?.beforeEpisodeId === item.episode_id;
    const showInsertAfter =
      previewForQueue?.beforeEpisodeId === null && index === items.length - 1;

    return dragEnabled && queue === "done" ? (
      <DraggableCompletedCard
        key={item.episode_id}
        item={item}
        busy={busyEpisodes.has(item.episode_id)}
        onOpen={onOpen}
        onMove={onMove}
      />
    ) : dragEnabled ? (
      <SortableConsumptionCard
        key={item.episode_id}
        item={item}
        queue={queue}
        busy={busyEpisodes.has(item.episode_id)}
        onOpen={onOpen}
        onMove={onMove}
        showInsertBefore={showInsertBefore}
        showInsertAfter={showInsertAfter}
      />
    ) : (
      <ConsumptionCard
        key={item.episode_id}
        item={item}
        busy={busyEpisodes.has(item.episode_id)}
        onOpen={onOpen}
        onMove={onMove}
        showInsertBefore={showInsertBefore}
        showInsertAfter={showInsertAfter}
      />
    );
  };

  const content = <>{items.map(renderCard)}</>;

  if (!dragEnabled || queue === "done") return content;
  return (
    <SortableContext
      items={items.map((item) => episodeDragId(item.episode_id))}
      strategy={verticalListSortingStrategy}
    >
      {content}
    </SortableContext>
  );
}

export default function ConsumptionQueueColumn({
  queue,
  items,
  count,
  transcriptOnly,
  historyHref,
  emptyAction,
  hasMore,
  isLoading,
  error,
  focusLimit,
  isFocusOverLimit,
  busyEpisodes,
  onRetry,
  onOpen,
  onMove,
  dragEnabled,
  dragPreview,
}: ConsumptionQueueColumnProps) {
  const presentation = QUEUE_PRESENTATION[queue];
  const canDragInQueue = dragEnabled && !isLoading && !error;
  const { isOver, setNodeRef } = useDroppable({
    id: queueDropId(queue),
    disabled: !canDragInQueue,
    data: { kind: "queue", queue } satisfies QueueDragData,
  });

  return (
    <section
      className={`${styles.queueColumn} ${styles[`queue_${queue}`]}`}
      aria-labelledby={`consumption-queue-${queue}`}
      aria-busy={isLoading && items.length === 0 ? true : undefined}
      data-queue={queue}
      id={`queue-panel-${queue}`}
    >
      <header className={styles.queueHeader}>
        <div className={styles.queueHeading}>
          <span className={styles.queueIcon}>
            <QueueIcon queue={queue} />
          </span>
          <EditorialTitle as="h2" id={`consumption-queue-${queue}`}>{presentation.label}</EditorialTitle>
          {queue === "done" && <small className={styles.recentPeriod}>近 7 天</small>}
        </div>
        <div className={styles.queueHeaderActions}>
          {queue === "done" && (
            <Link
              href={historyHref}
              prefetch={false}
              className={styles.historyLink}
            >
              完成历史
            </Link>
          )}
          <span
            className={styles.queueCount}
            aria-label={count == null ? "数量待确认" : `${count} 项${transcriptOnly ? "已转写" : ""}`}
          >
            {count == null
              ? "—"
              : queue === "focus" && !transcriptOnly
                ? `${count} / ${focusLimit}`
                : count}
          </span>
        </div>
      </header>
      <p className={styles.queuePolicy}>{presentation.policy}</p>

      {queue === "focus" && isFocusOverLimit && (
        <div className={styles.focusOverLimit} role="status">
          <IconAlertTriangle size={17} stroke={1.8} aria-hidden="true" />
          <span>
            已超过 {focusLimit} 项。请主动移出低优先内容；系统不会自动处理。
          </span>
        </div>
      )}

      {error && (
        <div className={styles.queueError} role="alert">
          <p>{presentation.label} 加载失败，不影响其他队列。</p>
          <button
            type="button"
            className={styles.iconButton}
            onClick={onRetry}
            aria-label={`重试加载 ${presentation.label}`}
            title="重试"
          >
            <IconRefresh size={18} stroke={1.8} aria-hidden="true" />
          </button>
        </div>
      )}
      {isLoading && items.length === 0 ? (
        <div className={styles.queueItems} aria-hidden="true">
          {[0, 1, 2].map((index) => (
            <QueueCardSkeleton key={index} />
          ))}
        </div>
      ) : items.length === 0 && !error ? (
        <div
          ref={setNodeRef}
          data-queue-drop={canDragInQueue ? queue : undefined}
          className={`${styles.queueItems}${
            canDragInQueue && (isOver || dragPreview?.queue === queue)
              ? ` ${styles.queueItemsDropActive}`
              : ""
          }`}
        >
          <p className={styles.queueEmpty}>
            <span>{transcriptOnly ? "此队列暂无已转写的单集。" : presentation.empty}</span>
            {emptyAction}
          </p>
        </div>
      ) : (
        <div
          ref={setNodeRef}
          data-queue-drop={canDragInQueue ? queue : undefined}
          className={`${styles.queueItems}${
            canDragInQueue && (isOver || dragPreview?.queue === queue)
              ? ` ${styles.queueItemsDropActive}`
              : ""
          }`}
        >
          <QueueCards
            queue={queue}
            items={items}
            busyEpisodes={busyEpisodes}
            onOpen={onOpen}
            onMove={onMove}
            dragEnabled={canDragInQueue}
            dragPreview={dragPreview}
          />
        </div>
      )}
      {queue === "done" && hasMore && !error && (
        <p className={styles.recentOverflow} role="status">
          最近 7 天还有未展示的完成记录。
        </p>
      )}
    </section>
  );
}


// #714：队列卡片等待骨架——与 ConsumptionCard 同结构（封面、播客行、
// 标题、元信息、状态脚注），静态短线示意未知内容；数量与状态以真实
// 数据为准。提示由页面级单一节点负责，不在每列重复播报。
function QueueCardSkeleton() {
  return (
    <article className={`${styles.card} ${styles.cardSkeleton}`}>
      <span className={styles.cardMain}>
        <span className={styles.coverFrameSkeleton} />
        <span className={styles.cardCopy}>
          <span className="editorial-skeleton-note is-queue-podcast" />
          <span className="editorial-skeleton-line is-queue-title" />
          <span className="editorial-skeleton-note is-queue-meta" />
        </span>
      </span>
      <span className={styles.cardFooter}>
        <span className="editorial-skeleton-note is-queue-status" />
        <span className="editorial-skeleton-note is-queue-action" />
      </span>
    </article>
  );
}

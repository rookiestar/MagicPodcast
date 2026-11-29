"use client";

import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent,
} from "react";
import {
  IconArrowLeft,
  IconCheck,
  IconCircleCheck,
  IconChevronDown,
  IconEdit,
  IconExternalLink,
  IconMessage2Star,
  IconPlus,
  IconRefresh,
  IconX,
} from "@tabler/icons-react";
import { OriginalEpisodeRecovery } from "@/components/common/OriginalEpisodeRecovery";
import { ShowNotesDocumentView } from "@/components/common/ShowNotesDocumentView";
import { useOriginalEpisodeRecovery } from "@/hooks/useOriginalEpisodeRecovery";
import { episodeApi, tagApi } from "@/lib/api";
import {
  consumptionApi,
  getConsumptionErrorDetails,
} from "@/lib/api/consumption";
import { getErrorMessage } from "@/lib/errorMessage";
import {
  openOriginalEpisodeTab,
  originalEpisodeAccessText,
  planOriginalEpisodeAccess,
} from "@/lib/originalEpisodeOpen";
import { createEpisodeShowNotesStore } from "@/lib/episodeShowNotesStore";
import type { Tag } from "@/types";
import type { EpisodeCopilotProfileID } from "@/types/episodeCopilot";
import {
  CONSUMPTION_QUEUES,
  type ConsumptionItem,
  type ConsumptionQueue,
} from "@/types/consumption";
import type { ShowNotesDocument } from "@/types/showNotes";
import {
  formatDuration,
  formatPublishedDate,
  QUEUE_PRESENTATION,
} from "./presentation";
import {
  type EpisodeRoute,
  episodeIDFromHref,
  updateQuery,
  useUnsavedNavigation,
} from "@/lib/navigation";
import EpisodeCopilotPanel from "./EpisodeCopilotPanel";
import EpisodeProcessingPanel, {
  type EpisodeProcessingHeaderState,
} from "./EpisodeProcessingPanel";
import styles from "./InboxPage.module.css";
import { useMenuPopover } from "./useMenuPopover";

interface ConsumptionDetailPanelProps {
  readFailure?: string;
  onRetryRead?: () => void;
  routeState?: EpisodeRoute;
  item: ConsumptionItem;
  isQueueBusy: boolean;
  queueMoveFailure?: string;
  onClose: () => void;
  onItemChange: (item: ConsumptionItem) => void;
  onMove: (
    item: ConsumptionItem,
    target: ConsumptionQueue,
  ) => Promise<ConsumptionItem | undefined>;
  onRetryQueueMove?: () => void;
  selectedCopilotProfileID?: EpisodeCopilotProfileID | null;
  onSelectedCopilotProfileIDChange?: (
    profileID: EpisodeCopilotProfileID,
  ) => void;
  rejectedCopilotProfileIDs?: ReadonlySet<EpisodeCopilotProfileID>;
  onRejectedCopilotProfileID?: (profileID: EpisodeCopilotProfileID) => void;
  onOpenSourceEpisode?: (episodeId: number) => void | Promise<void>;
}

const DETAIL_TABS = [
  { id: "show-notes", label: "Show Notes" },
  { id: "transcript", label: "转写" },
  { id: "notes", label: "笔记" },
] as const;

type DetailTab = (typeof DETAIL_TABS)[number]["id"];

type ShowNotesLoadState =
  | { episodeId: number; status: "loading" }
  | { episodeId: number; status: "success"; document: ShowNotesDocument }
  | { episodeId: number; status: "error"; message: string };

const INITIAL_PROCESSING_HEADER: EpisodeProcessingHeaderState = {
  kind: "loading",
  label: "正在读取",
};

function EpisodeMetadata({
  item,
  onItemChange,
  active,
}: {
  item: ConsumptionItem;
  active: boolean;
  onItemChange: (item: ConsumptionItem) => void;
}) {
  const [notes, setNotes] = useState(item.notes ?? "");
  const [savedNotes, setSavedNotes] = useState(item.notes ?? "");
  useUnsavedNavigation(
    notes !== savedNotes,
    (href) => episodeIDFromHref(href) === item.episode_id,
  );
  const [tags, setTags] = useState<Tag[]>(item.tags ?? []);
  const [allTags, setAllTags] = useState<Tag[]>([]);
  const [tagQuery, setTagQuery] = useState("");
  const tagSearchRef = useRef<HTMLInputElement>(null);
  const tagPicker = useMenuPopover(tagSearchRef);
  const { dismissMenu } = tagPicker;
  const [tagPickerAbove, setTagPickerAbove] = useState(false);
  const editorRef = useRef<HTMLTextAreaElement>(null);
  const editButtonRef = useRef<HTMLButtonElement>(null);
  const restoreEditFocus = useRef(false);
  const [isLoading, setIsLoading] = useState(true);
  const [isEditingNotes, setIsEditingNotes] = useState(false);
  const [isSavingNotes, setIsSavingNotes] = useState(false);
  const [isUpdatingTags, setIsUpdatingTags] = useState(false);
  const [loadError, setLoadError] = useState("");
  const [error, setError] = useState("");
  const [retry, setRetry] = useState(0);
  const latestItem = useRef(item);
  useLayoutEffect(() => {
    latestItem.current = item;
  }, [item]);

  useLayoutEffect(() => {
    if (isEditingNotes) {
      editorRef.current?.focus({ preventScroll: true });
    } else if (restoreEditFocus.current) {
      restoreEditFocus.current = false;
      editButtonRef.current?.focus({ preventScroll: true });
    }
  }, [isEditingNotes]);

  useEffect(() => {
    if (!active) dismissMenu();
  }, [active, dismissMenu]);

  useEffect(() => {
    let active = true;
    setIsLoading(true);
    setLoadError("");

    void Promise.all([
      episodeApi.getNotes(item.episode_id),
      episodeApi.getTags(item.episode_id),
      tagApi.list(),
    ])
      .then(([nextNotes, nextTags, availableTags]) => {
        if (!active) return;
        setNotes(nextNotes);
        setSavedNotes(nextNotes);
        setTags(nextTags);
        setAllTags(availableTags);
        onItemChange({ ...latestItem.current, notes: nextNotes, tags: nextTags });
      })
      .catch((loadError: unknown) => {
        if (!active) return;
        setLoadError(`备注与标签加载失败：${getErrorMessage(loadError)}`);
      })
      .finally(() => {
        if (active) setIsLoading(false);
      });

    return () => {
      active = false;
    };
    // A new episode identity owns a new metadata session. Item updates from
    // queue writes should not restart an in-flight note edit.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [item.episode_id, retry]);

  const openTagPicker = () => {
    if (!tagPicker.open) {
      const trigger = tagPicker.triggerRef.current;
      const triggerBounds = trigger?.getBoundingClientRect();
      const scrollBounds = trigger?.closest("[data-detail-scroll]")?.getBoundingClientRect();
      if (triggerBounds && scrollBounds) {
        const spaceBelow = Math.min(scrollBounds.bottom, window.innerHeight) - triggerBounds.bottom;
        const spaceAbove = triggerBounds.top - Math.max(scrollBounds.top, 0);
        setTagPickerAbove(spaceBelow < 280 && spaceAbove > spaceBelow);
      }
      setTagQuery("");
    }
    tagPicker.toggleMenu();
  };

  const selectedTagIds = new Set(tags.map((tag) => tag.id));
  const quickTags = allTags.slice(0, 3).filter((tag) => !selectedTagIds.has(tag.id));
  const query = tagQuery.trim().toLocaleLowerCase();
  // Keep attached tags selectable even if the library changed after loading.
  const tagChoices = [
    ...allTags,
    ...tags.filter((tag) => !allTags.some((entry) => entry.id === tag.id)),
  ];
  const matchingTags = tagChoices.filter((tag) => tag.name.toLocaleLowerCase().includes(query));
  const writePending = isSavingNotes || isUpdatingTags;

  const finishEditing = () => {
    restoreEditFocus.current = true;
    setIsEditingNotes(false);
  };

  const saveNotes = async () => {
    if (writePending) return;
    setIsSavingNotes(true);
    setError("");
    try {
      await episodeApi.updateNotes(item.episode_id, notes);
      setSavedNotes(notes);
      finishEditing();
      onItemChange({ ...latestItem.current, notes });
    } catch (saveError) {
      setError(`备注保存失败：${getErrorMessage(saveError)}`);
    } finally {
      setIsSavingNotes(false);
    }
  };

  const toggleTag = async (tag: Tag) => {
    if (isLoading || writePending) return;
    const selected = selectedTagIds.has(tag.id);
    const next = selected
      ? tags.filter((entry) => entry.id !== tag.id)
      : [...tags, tag];

    setTags(next);
    setIsUpdatingTags(true);
    setError("");
    try {
      if (selected) await episodeApi.removeTag(item.episode_id, tag.id);
      else await episodeApi.addTag(item.episode_id, tag.id);
      onItemChange({ ...latestItem.current, tags: next });
    } catch (tagError) {
      setTags(tags);
      setError(`标签更新失败：${getErrorMessage(tagError)}`);
    } finally {
      setIsUpdatingTags(false);
    }
  };

  return (
    <section
      className={styles.metadataSection}
      aria-label="单集笔记与标签"
      aria-busy={isLoading}
    >
      {error && <div className={styles.inlineError} role="alert">{error}</div>}
      {loadError && (
        <div className={styles.inlineError} role="alert">
          <span>{loadError}</span>
          <button
            type="button"
            className="editorial-quiet-action editorial-quiet-action--icon"
            disabled={isEditingNotes || writePending}
            onClick={() => setRetry((value) => value + 1)}
            aria-label="重试加载备注与标签"
            title="重试"
          >
            <IconRefresh size={18} stroke={1.8} aria-hidden="true" />
          </button>
        </div>
      )}

      <div className={styles.metadataGrid}>
        <div className={styles.metadataBlock}>
          <div className={styles.metadataCardHeader}>
            <h3>我的备注</h3>
            {isLoading ? (
              <span className={styles.metadataStatus} role="status">同步中…</span>
            ) : !isEditingNotes && (
              <button
                ref={editButtonRef}
                type="button"
                className={`editorial-quiet-action ${styles.metadataAction}`}
                disabled={writePending}
                onClick={() => setIsEditingNotes(true)}
                aria-label="编辑单集备注"
              >
                <IconEdit size={16} stroke={1.8} aria-hidden="true" />
                编辑
              </button>
            )}
          </div>
          {isEditingNotes ? (
            <div>
              <textarea
                ref={editorRef}
                className={styles.notesTextarea}
                value={notes}
                rows={4}
                readOnly={isSavingNotes}
                onChange={(event) => setNotes(event.target.value)}
                aria-label="单集备注"
                placeholder="记下这一集值得留下的想法…"
              />
              <div className={styles.metadataActions}>
                {isSavingNotes && <span role="status">正在保存备注…</span>}
                <button
                  type="button"
                  className="editorial-quiet-action"
                  disabled={isSavingNotes}
                  onClick={() => {
                    setNotes(savedNotes);
                    finishEditing();
                  }}
                  aria-label="取消编辑单集备注"
                >
                  取消
                </button>
                <button
                  type="button"
                  className="editorial-btn editorial-btn--primary"
                  disabled={writePending}
                  onClick={() => void saveNotes()}
                  aria-label="保存单集备注"
                >
                  保存备注
                </button>
              </div>
            </div>
          ) : (
            <p className={styles.notesReadOnly} data-empty={!savedNotes.trim()}>
              {savedNotes.trim() || "记下这一集值得留下的想法…"}
            </p>
          )}
        </div>

        <div className={`${styles.metadataBlock} ${styles.metadataTags}`}>
          <div className={styles.metadataCardHeader}>
            <h3>标签</h3>
            <div className={styles.tagPicker}>
              <button
                ref={tagPicker.triggerRef}
                type="button"
                className={`editorial-quiet-action ${styles.metadataAction}`}
                disabled={isLoading}
                aria-expanded={tagPicker.open}
                aria-controls={tagPicker.menuId}
                onClick={openTagPicker}
              >
                <IconPlus size={16} aria-hidden="true" />
                选择标签
              </button>
              <div
                ref={tagPicker.menuRef}
                id={tagPicker.menuId}
                className={styles.tagPopover}
                data-above={tagPickerAbove}
                hidden={!tagPicker.open}
              >
                <input
                  ref={tagSearchRef}
                  type="search"
                  value={tagQuery}
                  aria-label="搜索已有标签"
                  placeholder="搜索已有标签"
                  onChange={(event) => setTagQuery(event.target.value)}
                />
                <div
                  className={styles.tagOptions}
                  style={{ minHeight: Math.min(210, Math.max(1, tagChoices.length) * 44 + 8) }}
                >
                  {matchingTags.map((tag) => (
                    <button
                      type="button"
                      key={tag.id}
                      className="editorial-quiet-action"
                      aria-pressed={selectedTagIds.has(tag.id)}
                      aria-disabled={writePending}
                      onClick={() => void toggleTag(tag)}
                    >
                      <span>{tag.name}</span>
                      {selectedTagIds.has(tag.id)
                        ? <IconCheck size={16} aria-hidden="true" />
                        : <IconPlus size={16} aria-hidden="true" />}
                    </button>
                  ))}
                  {matchingTags.length === 0 && (
                    <p role="status">{query ? "没有匹配的标签" : "暂无可选标签"}</p>
                  )}
                </div>
              </div>
            </div>
          </div>
          {isUpdatingTags && <span className="sr-only" role="status">正在更新标签…</span>}
          {tags.length === 0 ? (
            <p className={styles.metadataEmpty}>尚未添加标签</p>
          ) : (
            <ul className={styles.tagList} aria-label="现有单集标签">
              {tags.map((tag) => (
                <li className={styles.tagChip} key={tag.id}>
                  <span
                    className={styles.tagDot}
                    style={{ backgroundColor: tag.color || "#d7681d" }}
                    aria-hidden="true"
                  />
                  <span>{tag.name}</span>
                  <button
                    type="button"
                    className="editorial-quiet-action editorial-quiet-action--icon"
                    disabled={writePending}
                    onClick={() => {
                      tagPicker.triggerRef.current?.focus({ preventScroll: true });
                      void toggleTag(tag);
                    }}
                    aria-label={`移除标签 ${tag.name}`}
                    title="移除标签"
                  >
                    <IconX size={14} stroke={1.9} aria-hidden="true" />
                  </button>
                </li>
              ))}
            </ul>
          )}
          {quickTags.length > 0 && (
            <div className={styles.quickTags} aria-label="快捷添加标签">
              {quickTags.map((tag) => (
                <button
                  type="button"
                  key={tag.id}
                  className={`editorial-quiet-action ${styles.metadataAction}`}
                  disabled={writePending || isLoading}
                  onClick={() => {
                    tagPicker.triggerRef.current?.focus({ preventScroll: true });
                    void toggleTag(tag);
                  }}
                  aria-label={`添加标签 ${tag.name}`}
                >
                  <IconPlus size={14} aria-hidden="true" />
                  <span>{tag.name}</span>
                </button>
              ))}
            </div>
          )}
        </div>
      </div>
    </section>
  );
}

// Replaces the former three-dot menu: the current action queue or status is
// the trigger's own label, and one click on a popup target runs the existing
// queue write. Done remains a separate completion state rather than a fourth
// action queue.
function QueueSwitchMenu({
  item,
  disabled,
  onMove,
}: {
  item: ConsumptionItem;
  disabled: boolean;
  onMove: (target: ConsumptionQueue) => Promise<ConsumptionItem | undefined>;
}) {
  const {
    open,
    menuId,
    triggerRef,
    menuRef,
    closeMenu,
    toggleMenu,
    handleMenuKeyDown,
  } = useMenuPopover();
  const [displayQueue, setDisplayQueue] = useState(item.queue_state);
  const [pendingTarget, setPendingTarget] = useState<ConsumptionQueue | null>(
    null,
  );
  const busy = disabled || pendingTarget !== null;

  useEffect(() => {
    if (!busy) setDisplayQueue(item.queue_state);
  }, [busy, item.queue_state]);

  const currentQueue = displayQueue;
  const isDone = currentQueue === "done";
  const isActionQueue = currentQueue !== null && !isDone;
  const currentLabel = currentQueue
    ? QUEUE_PRESENTATION[currentQueue].label
    : "未收集";
  const triggerContext = isActionQueue ? "当前队列" : "当前状态";
  const showInlineBusy = busy && !open;
  // From Done, every action queue is a reprocess target that keeps the
  // completion record. Inside the action queues, Done is a separate command.
  const targetQueues = CONSUMPTION_QUEUES.filter(
    (queue) => queue !== currentQueue && queue !== "done",
  );

  const move = async (target: ConsumptionQueue) => {
    if (busy) return;
    setPendingTarget(target);
    const updated = await onMove(target);
    if (updated) {
      setDisplayQueue(updated.queue_state);
    }
    closeMenu();
    setPendingTarget(null);
  };

  return (
    <div className={styles.queueMenu}>
      <button
        ref={triggerRef}
        type="button"
        data-queue-switch-trigger
        className={`editorial-quiet-action ${styles.queueMenuTrigger}`}
        aria-label={
          showInlineBusy
            ? `${triggerContext} ${currentLabel}，正在保存队列`
            : `${triggerContext} ${currentLabel}，打开切换菜单`
        }
        aria-haspopup="menu"
        aria-expanded={open}
        aria-controls={open ? menuId : undefined}
        aria-disabled={busy}
        onClick={() => {
          if (!busy) toggleMenu();
        }}
      >
        {showInlineBusy ? `${currentLabel} · 保存中…` : currentLabel}
        {!showInlineBusy && (
          <IconChevronDown size={15} stroke={1.8} aria-hidden="true" />
        )}
      </button>
      {showInlineBusy && (
        <span
          className={styles.srOnly}
          role="status"
          aria-label="队列保存状态"
        >
          正在保存队列
        </span>
      )}
      {open && (
        <div
          ref={menuRef}
          id={menuId}
          className={styles.queueMenuPopup}
          role="menu"
          aria-label="切换至"
          onKeyDown={handleMenuKeyDown}
        >
          <span className={styles.queueMenuTitle} aria-hidden="true">
            切换至
          </span>
          {targetQueues.map((queue) => (
            <button
              key={queue}
              type="button"
              role="menuitem"
              disabled={busy}
              onClick={() => void move(queue)}
            >
              {QUEUE_PRESENTATION[queue].label}
            </button>
          ))}
          {!isDone && (
            <>
              <div className={styles.queueMenuSeparator} role="separator" />
              <button
                type="button"
                role="menuitem"
                disabled={busy}
                onClick={() => void move("done")}
              >
                <IconCircleCheck size={17} stroke={1.8} aria-hidden="true" />
                标记完成
              </button>
            </>
          )}
          {busy && (
            <span className={styles.commandStatus} role="status">
              正在保存队列…
            </span>
          )}
        </div>
      )}
    </div>
  );
}

export default function ConsumptionDetailPanel({
  item,
  isQueueBusy,
  queueMoveFailure,
  onClose,
  onItemChange,
  onMove,
  onRetryQueueMove,
  selectedCopilotProfileID,
  onSelectedCopilotProfileIDChange,
  rejectedCopilotProfileIDs,
  onRejectedCopilotProfileID,
  onOpenSourceEpisode,
  routeState,
  readFailure,
  onRetryRead,
}: ConsumptionDetailPanelProps) {
  const copilotWorkspaceRef = useRef<HTMLElement>(null);
  const detailScrollRef = useRef<HTMLDivElement>(null);
  const closeButtonRef = useRef<HTMLButtonElement>(null);
  const copilotTriggerRef = useRef<HTMLButtonElement>(null);
  const copilotReturnRef = useRef<HTMLButtonElement>(null);
  const wasCopilotOpen = useRef(false);
  const mobileScrollTop = useRef<number | null>(null);
  const detailTabScrollTopRef = useRef<Partial<Record<DetailTab, number>>>({});
  const showNotesRequestSequence = useRef(0);
  const tabRefs = useRef<Record<DetailTab, HTMLButtonElement | null>>({
    "show-notes": null,
    transcript: null,
    notes: null,
  });
  const [isMobileViewport, setIsMobileViewport] = useState(false);
  const [localCopilotOpen, setLocalCopilotOpen] = useState(false);
  const isCopilotOpen = routeState?.assistant ?? localCopilotOpen;
  const setIsCopilotOpen = useCallback((open: boolean) => {
    if (routeState) updateQuery({ assistant: open ? "1" : null });
    else setLocalCopilotOpen(open);
  }, [routeState]);
  const [detailError, setDetailError] = useState<string | null>(null);
  const [localTab, setLocalTab] = useState<DetailTab>("show-notes");
  const activeTab = routeState?.tab ?? localTab;
  const setActiveTab = useCallback(
    (tab: DetailTab) => {
      if (!routeState) {
        setLocalTab(tab);
        return;
      }
      updateQuery({
        tab: tab === "show-notes" ? null : tab,
        ...(tab !== "transcript"
          ? {
              artifact: null,
              panel: null,
              person: null,
              source: null,
              fragment: null,
              t: null,
            }
          : {}),
      });
    },
    [routeState],
  );
  // One-shot “转写已完成” notice: fires only when this detail session observed
  // the run go from in-progress to completed — never on first load, polling,
  // or tab switches (#314).
  const [completionNotice, setCompletionNotice] = useState(false);
  const processingTurnedActiveRef = useRef(false);
  const [loadedShowNotes, setLoadedShowNotes] = useState<ShowNotesLoadState>({
    episodeId: item.episode_id,
    status: "loading",
  });
  const [processingHeader, setProcessingHeader] =
    useState<EpisodeProcessingHeaderState>(INITIAL_PROCESSING_HEADER);
  const [externalState, setExternalState] = useState<
    "idle" | "saving" | "failed"
  >("idle");
  const originalAccess = useMemo(
    () => planOriginalEpisodeAccess(item.original_url),
    [item.original_url],
  );
  const originalRecovery = useOriginalEpisodeRecovery();
  const showNotesStore = useMemo(
    () => createEpisodeShowNotesStore(episodeApi.getShowNotes),
    [],
  );

  const loadShowNotes = useCallback(async () => {
    const episodeId = item.episode_id;
    const requestSequence = ++showNotesRequestSequence.current;
    setLoadedShowNotes({ episodeId, status: "loading" });
    try {
      const document = await showNotesStore.load(episodeId);
      if (showNotesRequestSequence.current === requestSequence) {
        setLoadedShowNotes({
          episodeId,
          status: "success",
          document,
        });
      }
    } catch (error) {
      if (showNotesRequestSequence.current === requestSequence) {
        setLoadedShowNotes({
          episodeId,
          status: "error",
          message: getErrorMessage(error),
        });
      }
    }
  }, [item.episode_id, showNotesStore]);

  useEffect(() => {
    if (!wasCopilotOpen.current) {
      closeButtonRef.current?.focus({ preventScroll: true });
    }
  }, []);

  useEffect(() => {
    const updateViewport = () => {
      setIsMobileViewport(window.innerWidth <= 900);
    };
    updateViewport();
    window.addEventListener("resize", updateViewport, { passive: true });
    return () => window.removeEventListener("resize", updateViewport);
  }, []);

  useEffect(() => {
    setLocalCopilotOpen(false);
    mobileScrollTop.current = null;
    detailTabScrollTopRef.current = {};
    setLocalTab("show-notes");
    setProcessingHeader(INITIAL_PROCESSING_HEADER);
    setCompletionNotice(false);
    processingTurnedActiveRef.current = false;
  }, [item.episode_id]);

  useEffect(() => {
    void loadShowNotes();
    return () => {
      showNotesRequestSequence.current += 1;
    };
  }, [loadShowNotes]);

  useEffect(() => {
    if (routeState) return;
    let active = true;
    setDetailError(null);
    void consumptionApi
      .getItem(item.episode_id)
      .then((canonicalItem) => {
        if (active) onItemChange(canonicalItem);
      })
      .catch((error: unknown) => {
        if (active) {
          setDetailError(
            `最新状态读取失败，当前内容仍可查看：${
              getConsumptionErrorDetails(error).message
            }`,
          );
        }
      });
    return () => {
      active = false;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [item.episode_id]);

  const handlePanelKeyDown = (event: KeyboardEvent<HTMLElement>) => {
    if (
      event.key !== "Escape" ||
      event.defaultPrevented ||
      event.nativeEvent.isComposing
    ) return;
    event.preventDefault();
    if (routeState?.peopleOpen) {
      updateQuery({ panel: null, person: null });
    } else if (isCopilotOpen) {
      closeCopilot();
    } else {
      onClose();
    }
  };

  const openOriginal = async () => {
    if (originalAccess.state !== "openable" || externalState === "saving")
      return;
    setExternalState("saving");
    setDetailError(null);

    const saveIntent = consumptionApi.markInProgress(item.episode_id);
    openOriginalEpisodeTab(originalAccess.openUrl);
    originalRecovery.activate(item.episode_id, originalAccess.plan);

    try {
      const updated = await saveIntent;
      onItemChange(updated);
      setExternalState("idle");
    } catch {
      setExternalState("failed");
    }
  };

  const retryInProgress = async () => {
    setExternalState("saving");
    try {
      const updated = await consumptionApi.markInProgress(item.episode_id);
      onItemChange(updated);
      setExternalState("idle");
    } catch {
      setExternalState("failed");
    }
  };

  const moveItem = async (target: ConsumptionQueue) => {
    const updated = await onMove(item, target);
    if (updated) onItemChange(updated);
    return updated;
  };

  const retryQueueMove = () => {
    detailScrollRef.current
      ?.querySelector<HTMLButtonElement>("[data-queue-switch-trigger]")
      ?.focus({ preventScroll: true });
    onRetryQueueMove?.();
  };

  // One shared control: it sits in the merged nav row on desktop and inside
  // the hero meta area on mobile, so only one focusable copy ever exists
  // (#314).
  const originalEpisodeControl =
    originalAccess.state === "openable" ? (
      <button
        type="button"
        className={styles.originalLink}
        disabled={externalState === "saving"}
        onClick={() => void openOriginal()}
      >
        原节目
        <IconExternalLink size={16} stroke={1.8} aria-hidden="true" />
      </button>
    ) : (
      <span
        className={styles.unsafeOriginal}
        data-original-access={originalAccess.state}
      >
        {originalEpisodeAccessText(originalAccess)}
      </span>
    );

  const queueSwitchMenu = (
    <QueueSwitchMenu item={item} disabled={isQueueBusy} onMove={moveItem} />
  );

  const showNotesState =
    loadedShowNotes.episodeId === item.episode_id
      ? loadedShowNotes
      : ({ episodeId: item.episode_id, status: "loading" } as const);

  const selectTab = useCallback(
    (tab: DetailTab, shouldFocus = false) => {
      const currentScrollTop = detailScrollRef.current?.scrollTop;
      if (currentScrollTop !== undefined) {
        detailTabScrollTopRef.current[activeTab] = currentScrollTop;
      }
      const savedScrollTop = detailTabScrollTopRef.current[tab];
      setActiveTab(tab);
      if (savedScrollTop !== undefined || shouldFocus) {
        window.requestAnimationFrame(() => {
          const detailScroll = detailScrollRef.current;
          if (detailScroll && savedScrollTop !== undefined) {
            detailScroll.scrollTop = savedScrollTop;
          }
          if (shouldFocus) tabRefs.current[tab]?.focus();
        });
      }
    },
    [activeTab, setActiveTab],
  );

  // The transcript entry is fixed, so completion is announced once per session
  // instead of steering the active tab.
  useEffect(() => {
    if (processingHeader.kind === "active") {
      processingTurnedActiveRef.current = true;
    } else if (
      processingHeader.kind === "completed" &&
      processingTurnedActiveRef.current
    ) {
      processingTurnedActiveRef.current = false;
      setCompletionNotice(true);
    }
  }, [processingHeader.kind]);

  const openCopilot = () => {
    if (isMobileViewport) {
      mobileScrollTop.current = detailScrollRef.current?.scrollTop ?? 0;
    }
    setIsCopilotOpen(true);
  };

  const closeCopilot = useCallback(() => setIsCopilotOpen(false), [setIsCopilotOpen]);

  useLayoutEffect(() => {
    if (isCopilotOpen && !wasCopilotOpen.current) {
      const trigger = copilotTriggerRef.current;
      const workspace = copilotWorkspaceRef.current;
      if (
        trigger && workspace?.animate &&
        !isMobileViewport &&
        !window.matchMedia("(prefers-reduced-motion: reduce)").matches
      ) {
        const from = trigger.getBoundingClientRect();
        const to = workspace.getBoundingClientRect();
        const origin = `${from.left + from.width / 2 - to.left}px ${from.top + from.height / 2 - to.top}px`;
        workspace.animate(
          [
            { transformOrigin: origin, transform: "scale(.94)", opacity: 0 },
            { transformOrigin: origin, transform: "scale(1)", opacity: 1 },
          ],
          { duration: 200, easing: "ease-out" },
        );
      }
      copilotReturnRef.current?.focus({ preventScroll: true });
    } else if (!isCopilotOpen && wasCopilotOpen.current) {
      if (detailScrollRef.current && mobileScrollTop.current !== null) {
        detailScrollRef.current.scrollTop = mobileScrollTop.current;
      }
      mobileScrollTop.current = null;
      copilotTriggerRef.current?.focus({ preventScroll: true });
    }
    wasCopilotOpen.current = isCopilotOpen;
  }, [isCopilotOpen, isMobileViewport]);

  const openCopilotSource = useCallback(
    async (episodeId: number) => {
      if (isMobileViewport) {
        mobileScrollTop.current = null;
        closeCopilot();
      }
      await onOpenSourceEpisode?.(episodeId);
      if (episodeId === item.episode_id) setActiveTab("transcript");
    },
    [
      isMobileViewport,
      closeCopilot,
      onOpenSourceEpisode,
      item.episode_id,
      setActiveTab,
    ],
  );

  const handleTabKeyDown = (
    event: KeyboardEvent<HTMLButtonElement>,
    currentTab: DetailTab,
  ) => {
    const currentIndex = DETAIL_TABS.findIndex(
      (candidate) => candidate.id === currentTab,
    );
    if (currentIndex < 0) return;
    let nextIndex = currentIndex;
    if (event.key === "ArrowRight") {
      nextIndex = (currentIndex + 1) % DETAIL_TABS.length;
    } else if (event.key === "ArrowLeft") {
      nextIndex = (currentIndex - 1 + DETAIL_TABS.length) % DETAIL_TABS.length;
    } else if (event.key === "Home") {
      nextIndex = 0;
    } else if (event.key === "End") {
      nextIndex = DETAIL_TABS.length - 1;
    } else {
      return;
    }
    event.preventDefault();
    selectTab(DETAIL_TABS[nextIndex].id, true);
  };

  const [episodeTitle, ...titleDetails] = item.episode_title.split(/\s+[|｜]\s+|\s*｜\s*/u);
  const titleDetail = episodeTitle.trim() && titleDetails.length === 1
    ? titleDetails[0].trim()
    : "";

  const showMobileCopilot = isCopilotOpen && isMobileViewport;

  return (
    <main
      className={styles.episodePage}
      aria-labelledby={
        showMobileCopilot ? "episode-copilot-workspace-title" : "consumption-detail-title"
      }
      onKeyDown={handlePanelKeyDown}
    >
      <button
        ref={closeButtonRef}
        type="button"
        className={styles.detailBack}
        onClick={onClose}
      >
        <IconArrowLeft size={18} stroke={1.8} aria-hidden="true" />
        返回列表
      </button>

      <div className={styles.detailPanel}>
        <div
          ref={detailScrollRef}
          className={styles.detailScroll}
          data-detail-scroll=""
          hidden={showMobileCopilot}
        >
          <header className={styles.detailHero}>
            <p className={styles.detailSeries}>{item.podcast_title}</p>
            <h1 id="consumption-detail-title" className={styles.detailTitle}>
              {titleDetail ? (
                <>
                  {episodeTitle}
                  <span className={styles.detailSubtitle}>
                    <span className="sr-only"> | </span>{titleDetail}
                  </span>
                </>
              ) : item.episode_title}
            </h1>
            <div className={styles.detailMetaLine}>
              {item.episode_no && <span>{item.episode_no}</span>}
              {item.podcast_author && item.podcast_author !== item.podcast_title && (
                <span>{item.podcast_author}</span>
              )}
              <span><span className="sr-only">时长 </span>{formatDuration(item.duration)}</span>
              <span><span className="sr-only">发布日期 </span>{formatPublishedDate(item.published_date)}</span>
            </div>

            {item.collection_sources?.[0] && (
              <p className={styles.detailCollectionSource}>
                来自清单{" "}
                {item.collection_sources[0].collection_id ? <a href={`/collections/${item.collection_sources[0].collection_id}`}>《{item.collection_sources[0].collection_title}》</a> : <span>《{item.collection_sources[0].collection_title}》（本地清单已删除）</span>}
                {" "}
                <a
                  href={item.collection_sources[0].collection_url}
                  target="_blank"
                  rel="noopener noreferrer"
                >
                  打开源站
                </a>
              </p>
            )}

            {isMobileViewport && (
              <div className={styles.detailHeroActions}>
                {originalEpisodeControl}
                {queueSwitchMenu}
              </div>
            )}
          </header>

          {queueMoveFailure && (
            <div className={styles.detailNotice} role="alert">
              <span>{queueMoveFailure}</span>
              {onRetryQueueMove && (
                <button
                  type="button"
                  className={styles.iconButton}
                  onClick={retryQueueMove}
                  aria-label={`重试移动 ${item.episode_title}`}
                  title="重试移动"
                >
                  <IconRefresh size={18} stroke={1.8} aria-hidden="true" />
                </button>
              )}
            </div>
          )}

          {(detailError || readFailure || externalState === "failed") && (
            <div className={styles.detailNotice} role="alert">
              <span>
                {externalState === "failed"
                  ? "原节目已打开，但进行中记录未保存。队列没有改变。"
                  : detailError || readFailure}
              </span>
              {readFailure && onRetryRead && (
                <button onClick={onRetryRead}>重试读取单集</button>
              )}
              {externalState === "failed" && (
                <button
                  type="button"
                  className={styles.iconButton}
                  onClick={() => void retryInProgress()}
                  aria-label="重试保存进行中记录"
                  title="重试记录"
                >
                  <IconRefresh size={18} stroke={1.8} aria-hidden="true" />
                </button>
              )}
            </div>
          )}

          {originalRecovery.plan &&
            originalRecovery.activeKey === item.episode_id && (
              <div className={styles.recoverySlot}>
                <OriginalEpisodeRecovery
                  copyError={originalRecovery.copyError}
                  onRetry={originalRecovery.retry}
                  onOpenApp={originalRecovery.openApp}
                  onCopy={() => void originalRecovery.copy()}
                  onDismiss={originalRecovery.dismiss}
                />
              </div>
            )}

          {completionNotice && (
            <div className={styles.completionNotice} role="status">
              <span>转写已完成</span>
              <button
                type="button"
                className={styles.iconButton}
                onClick={() => setCompletionNotice(false)}
                aria-label="关闭转写完成提示"
                title="关闭提示"
              >
                <IconX size={18} stroke={1.8} aria-hidden="true" />
              </button>
            </div>
          )}

          <div className={styles.detailNavBar}>
            <div
              className={styles.detailTabs}
              role="tablist"
              aria-label="单集详情内容"
            >
              {DETAIL_TABS.map((tab) => {
                const transcriptActive =
                  tab.id === "transcript" &&
                  processingHeader.kind === "active";
                const transcriptFailed =
                  tab.id === "transcript" &&
                  processingHeader.kind === "failed";
                const transcriptMarked =
                  transcriptActive || transcriptFailed;
                return (
                  <button
                    key={tab.id}
                    ref={(node) => {
                      tabRefs.current[tab.id] = node;
                    }}
                    id={`detail-tab-${tab.id}`}
                    type="button"
                    role="tab"
                    aria-selected={activeTab === tab.id}
                    aria-controls={`detail-panel-${tab.id}`}
                    aria-label={
                      transcriptMarked
                        ? `转写，${processingHeader.label}`
                        : undefined
                    }
                    tabIndex={activeTab === tab.id ? 0 : -1}
                    onClick={() => selectTab(tab.id)}
                    onKeyDown={(event) => handleTabKeyDown(event, tab.id)}
                  >
                    {transcriptMarked && (
                      <span
                        className={styles.processingArtifactTabDot}
                        data-state={transcriptFailed ? "failed" : "working"}
                        aria-hidden="true"
                      />
                    )}
                    {tab.label}
                  </button>
                );
              })}
            </div>

            <div className={styles.detailNavActions}>
              {!isMobileViewport && originalEpisodeControl}
              {!isMobileViewport && queueSwitchMenu}
              <button
                ref={copilotTriggerRef}
                type="button"
                className="editorial-quiet-action editorial-quiet-action--icon"
                aria-label="单集助手"
                aria-expanded={isCopilotOpen}
                aria-controls="episode-copilot-workspace"
                title="单集助手"
                onClick={isCopilotOpen ? closeCopilot : openCopilot}
              >
                <IconMessage2Star size={22} stroke={1.65} aria-hidden="true" />
              </button>
            </div>
          </div>

          <section
            id="detail-panel-show-notes"
            className={styles.showNotesSection}
            role="tabpanel"
            aria-labelledby="detail-tab-show-notes"
            hidden={activeTab !== "show-notes"}
            data-copilot-source="show_notes"
            data-copilot-episode-id={item.episode_id}
          >
            {showNotesState.status === "loading" && (
              <p className={styles.showNotesEmpty} role="status">
                正在读取 Show Notes…
              </p>
            )}
            {showNotesState.status === "error" && (
              <div className={styles.showNotesState} role="alert">
                <p className={styles.showNotesEmpty}>
                  Show Notes 读取失败：{showNotesState.message}
                </p>
                <button
                  type="button"
                  className={styles.iconButton}
                  onClick={() => void loadShowNotes()}
                  aria-label="重试读取 Show Notes"
                  title="重试读取"
                >
                  <IconRefresh size={18} stroke={1.8} aria-hidden="true" />
                </button>
              </div>
            )}
            {showNotesState.status === "success" && (
              <ShowNotesDocumentView
                document={showNotesState.document}
                className={styles.showNotesRichText}
                emptyFallback={
                  <p className={styles.showNotesEmpty}>
                    该单集暂无 Show Notes。
                  </p>
                }
              />
            )}
          </section>

          <div
            id="detail-panel-transcript"
            role="tabpanel"
            aria-labelledby="detail-tab-transcript"
            hidden={activeTab !== "transcript"}
          >
            <EpisodeProcessingPanel
              routeState={routeState}
              routeArtifact={routeState?.artifact}
              onRouteArtifactChange={
                routeState?.tab === "transcript"
                  ? (artifact, replace) => updateQuery({ tab: "transcript", artifact, ...(artifact !== "transcript" ? { source: null, fragment: null, t: null, panel: null, person: null } : {}) }, replace)
                  : undefined
              }
              item={item}
              onHeaderStateChange={setProcessingHeader}
            />
          </div>

          <div
            id="detail-panel-notes"
            role="tabpanel"
            aria-labelledby="detail-tab-notes"
            hidden={activeTab !== "notes"}
          >
            <EpisodeMetadata
              key={item.episode_id}
              item={item}
              active={activeTab === "notes" && !showMobileCopilot}
              onItemChange={onItemChange}
            />
          </div>
        </div>

        <aside
          ref={copilotWorkspaceRef}
          id="episode-copilot-workspace"
          className={styles.copilotWorkspace}
          aria-labelledby="episode-copilot-workspace-title"
          hidden={!isCopilotOpen}
        >
          <header className={styles.copilotWorkspaceHeader}>
            <div>
              <h2 id="episode-copilot-workspace-title">本集问答</h2>
              <p>{item.episode_title}</p>
            </div>
            <button
              ref={copilotReturnRef}
              type="button"
              className="editorial-quiet-action editorial-quiet-action--icon"
              onClick={closeCopilot}
              aria-label={isMobileViewport ? "返回单集" : "关闭助手"}
              title={isMobileViewport ? "返回单集" : "关闭助手"}
            >
              <IconX size={20} stroke={1.7} aria-hidden="true" />
            </button>
          </header>
          <div className={styles.copilotWorkspaceScroll}>
            <EpisodeCopilotPanel
              item={item}
              routeState={routeState}
              selectedProfileID={selectedCopilotProfileID}
              onSelectedProfileIDChange={onSelectedCopilotProfileIDChange}
              rejectedProfileIDs={rejectedCopilotProfileIDs}
              onRejectedProfileID={onRejectedCopilotProfileID}
              onOpenSourceEpisode={openCopilotSource}
              onManagePeople={() => routeState ? updateQuery({ tab: "transcript", artifact: "transcript", panel: "people", source: null, fragment: null, t: null }) : setActiveTab("transcript")}
            />
          </div>
        </aside>
      </div>
    </main>
  );
}

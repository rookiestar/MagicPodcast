"use client";

import EditorialTitle from "@/components/layout/EditorialTitle";
import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent,
  type ReactNode,
} from "react";
import {
  IconArrowLeft,
  IconCheck,
  IconChevronDown,
  IconEdit,
  IconPlus,
  IconRefresh,
  IconX,
} from "@tabler/icons-react";
import { isAxiosError } from "axios";
import { OriginalEpisodeActions } from "@/components/common/OriginalEpisodeActions";
import { ShowNotesDocumentView } from "@/components/common/ShowNotesDocumentView";
import PrefetchLink from "@/components/common/PrefetchLink";
import { episodeApi, tagApi } from "@/lib/api";
import { inlineApiErrorConfig } from "@/lib/api/client";
import {
  consumptionApi,
  getConsumptionErrorDetails,
} from "@/lib/api/consumption";
import { getErrorMessage, getNoteSaveError } from "@/lib/errorMessage";
import { useNoteDraftRef } from "@/hooks/useNoteDraftRef";
import {
  originalEpisodeAccessText,
  planOriginalEpisodeAccess,
} from "@/lib/originalEpisodeOpen";
import { createEpisodeShowNotesStore, type EpisodeShowNotesStore } from "@/lib/episodeShowNotesStore";
import { pickTagCreationColor } from "@/lib/tagInputState";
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
import EpisodeCopilotMark from "./EpisodeCopilotMark";
import EpisodeCopilotPanel from "./EpisodeCopilotPanel";
import EpisodeProcessingPanel, {
  type EpisodeProcessingHeaderState,
} from "./EpisodeProcessingPanel";
import QueueIcon from "./QueueIcon";
import { useCompletionUndo } from "./CompletionUndoProvider";
import styles from "./InboxPage.module.css";
import { useMenuPopover } from "./useMenuPopover";

interface ConsumptionDetailPanelProps {
  readFailure?: string;
  onRetryRead?: () => void;
  routeState?: EpisodeRoute;
  leaving?: boolean;
  showNotesCache?: EpisodeShowNotesStore;
  restoreScrollTop?: number;
  backLabel?: string;
  item: ConsumptionItem;
  isQueueBusy: boolean;
  queueMoveFailure?: ReactNode;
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
  const [tagPickerFailure, setTagPickerFailure] = useState<{ tag?: Tag } | null>(null);
  const tagWriteInFlight = useRef(false);
  const tagSearchRef = useRef<HTMLInputElement>(null);
  const tagPicker = useMenuPopover(tagSearchRef);
  const { dismissMenu } = tagPicker;
  const [tagPickerAbove, setTagPickerAbove] = useState(false);
  const editButtonRef = useRef<HTMLButtonElement>(null);
  const restoreEditFocus = useRef(false);
  const [isLoading, setIsLoading] = useState(true);
  const [isEditingNotes, setIsEditingNotes] = useState(false);
  const [isSavingNotes, setIsSavingNotes] = useState(false);
  const editorRef = useNoteDraftRef(isSavingNotes);
  const [isUpdatingTags, setIsUpdatingTags] = useState(false);
  const [isSubmittingTag, setIsSubmittingTag] = useState(false);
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
  }, [isEditingNotes, editorRef]);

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
      if (!tagPickerFailure && !isSubmittingTag) setTagQuery("");
    }
    tagPicker.toggleMenu();
  };

  const selectedTagIds = new Set(tags.map((tag) => tag.id));
  const quickTags = allTags.slice(0, 3).filter((tag) => !selectedTagIds.has(tag.id));
  const tagName = tagQuery.trim();
  const query = tagName.toLocaleLowerCase();
  // Keep attached tags selectable even if the library changed after loading.
  const tagChoices = [
    ...allTags,
    ...tags.filter((tag) => !allTags.some((entry) => entry.id === tag.id)),
  ];
  const matchingTags = tagChoices.filter((tag) => tag.name.toLocaleLowerCase().includes(query));
  const nameTooLong = [...tagName].length > 64;
  const canSubmitTag = !isLoading && !loadError && (
    !!tagPickerFailure?.tag || (tagName !== "" && matchingTags.length === 0 && !nameTooLong)
  );
  const writePending = isSavingNotes || isUpdatingTags || isSubmittingTag;
  const tagPickerError = tagPickerFailure && !isSubmittingTag
    ? (tagPickerFailure.tag ? "添加失败" : "新建失败")
    : "";
  const tagEmptyMessage = loadError ? "标签尚未同步"
    : isLoading ? "加载中…"
    : nameTooLong ? "最多 64 个字符" : "暂无标签";

  const finishEditing = () => {
    restoreEditFocus.current = true;
    setIsEditingNotes(false);
  };

  const saveNotes = async () => {
    if (writePending || tagWriteInFlight.current) return;
    setIsSavingNotes(true);
    setError("");
    try {
      await episodeApi.updateNotes(item.episode_id, notes);
      setSavedNotes(notes);
      finishEditing();
      onItemChange({ ...latestItem.current, notes });
    } catch (saveError) {
      setError(`备注保存失败：${getNoteSaveError(saveError)}`);
    } finally {
      setIsSavingNotes(false);
    }
  };

  const toggleTag = async (tag: Tag) => {
    if (isLoading || writePending || tagWriteInFlight.current) return;
    const selected = selectedTagIds.has(tag.id);
    const next = selected
      ? tags.filter((entry) => entry.id !== tag.id)
      : [...tags, tag];

    tagWriteInFlight.current = true;
    setTags(next);
    setIsUpdatingTags(true);
    setError("");
    setTagPickerFailure(null);
    try {
      if (selected) await episodeApi.removeTag(item.episode_id, tag.id);
      else await episodeApi.addTag(item.episode_id, tag.id);
      onItemChange({ ...latestItem.current, tags: next });
    } catch (tagError) {
      setTags(tags);
      setError(`标签更新失败：${getErrorMessage(tagError)}`);
    } finally {
      tagWriteInFlight.current = false;
      setIsUpdatingTags(false);
    }
  };

  const createAndAttachTag = async () => {
    if (!canSubmitTag || writePending || tagWriteInFlight.current) return;
    tagWriteInFlight.current = true;
    setIsSubmittingTag(true);
    setError("");
    let tag = tagPickerFailure?.tag;
    try {
      tag ??= await tagApi.create({ name: tagName, color: pickTagCreationColor() }, inlineApiErrorConfig)
        .catch(async (createError: unknown) => {
          if (!isAxiosError(createError) || createError.response?.status !== 409) throw createError;
          const refreshed = await tagApi.list({
            ...inlineApiErrorConfig,
            headers: { "Cache-Control": "no-cache" },
          });
          const existing = refreshed.find((entry) => entry.name === tagName);
          if (!existing) throw createError;
          return existing;
        });

      await episodeApi.addTag(item.episode_id, tag.id, inlineApiErrorConfig);
      const next = [...tags, tag];
      setTags(next);
      onItemChange({ ...latestItem.current, tags: next });
      if (tagPicker.menuRef.current?.contains(document.activeElement)) {
        tagSearchRef.current?.focus({ preventScroll: true });
      }
      setTagPickerFailure(null);
      setTagQuery("");
    } catch {
      setTagPickerFailure({ tag });
    } finally {
      if (tag) {
        const savedTag = tag;
        setAllTags((current) => current.some((entry) => entry.id === savedTag.id)
          ? current
          : [...current, savedTag]);
      }
      tagWriteInFlight.current = false;
      setIsSubmittingTag(false);
    }
  };

  const handleTagPickerKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    if (event.key !== "Tab") return;
    const search = tagSearchRef.current;
    const options = event.currentTarget.querySelectorAll("button");
    const lastOption = options[options.length - 1];
    if (event.shiftKey && event.target === search) {
      event.preventDefault();
      lastOption?.focus();
    } else if (!event.shiftKey && (!lastOption || event.target === lastOption)) {
      event.preventDefault();
      search?.focus();
    }
  };

  return (
    <section
      className={styles.metadataSection}
      aria-label="单集笔记与标签"
      aria-busy={isLoading}
    >
      {error && <div className={styles.inlineError} role="alert">{error}</div>}
      {!tagPicker.open && tagPickerError && (
        <div className={styles.inlineError} role="alert">{tagPickerError}</div>
      )}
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
                onKeyDown={handleTagPickerKeyDown}
              >
                <input
                  ref={tagSearchRef}
                  type="search"
                  value={tagQuery}
                  aria-label="搜索标签"
                  placeholder="搜索或新建"
                  readOnly={isSubmittingTag}
                  onChange={(event) => {
                    setTagQuery(event.target.value);
                    setTagPickerFailure(null);
                  }}
                  onKeyDown={(event) => {
                    if (event.key !== "Enter" || event.nativeEvent.isComposing || event.keyCode === 229 || !canSubmitTag) return;
                    event.preventDefault();
                    void createAndAttachTag();
                  }}
                />
                <div
                  className={styles.tagOptions}
                  style={query ? undefined : { minHeight: Math.min(210, Math.max(1, tagChoices.length) * 44 + 8) }}
                >
                  {canSubmitTag ? (
                    <button
                      type="button"
                      className={`editorial-btn editorial-btn--primary ${styles.tagCreate}`}
                      aria-disabled={writePending}
                      onMouseDown={(event) => event.preventDefault()}
                      onClick={() => void createAndAttachTag()}
                    >
                      {isSubmittingTag ? "添加中…" : tagPickerFailure ? "重试" : "新建并添加"}
                    </button>
                  ) : matchingTags.map((tag) => (
                    <button
                      type="button"
                      key={tag.id}
                      className="editorial-quiet-action"
                      aria-pressed={selectedTagIds.has(tag.id)}
                      aria-disabled={writePending}
                      onMouseDown={(event) => {
                        // Keep Safari from moving focus out and dismissing the picker before click.
                        event.preventDefault();
                      }}
                      onClick={() => void toggleTag(tag)}
                    >
                      <span>{tag.name}</span>
                      {selectedTagIds.has(tag.id)
                        ? <IconCheck size={16} aria-hidden="true" />
                        : <IconPlus size={16} aria-hidden="true" />}
                    </button>
                  ))}
                  {!canSubmitTag && matchingTags.length === 0 && (
                    <p role="status">{tagEmptyMessage}</p>
                  )}
                  {tagPickerError && <p className={styles.tagPickerError} role="alert">{tagPickerError}</p>}
                </div>
              </div>
            </div>
          </div>
          <span className="sr-only" role="status">{isSubmittingTag ? "正在添加标签" : ""}</span>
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
        {currentLabel}{showInlineBusy && <span className={styles.queueSaving}> · 保存中…</span>}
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
          onMouseDown={(event) => {
            // Safari can focus the surrounding page and dismiss the menu before click.
            event.preventDefault();
          }}
          onKeyDown={handleMenuKeyDown}
        >
          {targetQueues.map((queue) => (
            <button
              key={queue}
              type="button"
              role="menuitem"
              disabled={busy}
              onClick={() => void move(queue)}
            >
              <QueueIcon queue={queue} size={16} />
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
                <QueueIcon queue="done" size={16} />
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
  leaving,
  showNotesCache,
  restoreScrollTop,
  backLabel = "返回列表",
  readFailure,
  onRetryRead,
}: ConsumptionDetailPanelProps) {
  const { recordTranscriptionCompletion } = useCompletionUndo();
  const { episode_id: episodeId, episode_title: fullEpisodeTitle } = item;
  const detailScrollRef = useRef<HTMLDivElement>(null);
  const showNotesSectionRef = useRef<HTMLElement>(null);
  const [showNotesLocation, setShowNotesLocation] = useState<{ timestamp?: string } | null>(null);
  const pageRef = useRef<HTMLElement>(null);
  const closeButtonRef = useRef<HTMLButtonElement>(null);
  const copilotTriggerRef = useRef<HTMLButtonElement>(null);
  const copilotReturnRef = useRef<HTMLButtonElement>(null);
  const wasCopilotOpen = useRef(false);
  const mobileScrollTop = useRef<number | null>(null);
  const detailTabScrollTopRef = useRef<Partial<Record<DetailTab, number>>>({});
  const showNotesRequestSequence = useRef(0);
  const queueMoveVersion = useRef(0);
  const tabRefs = useRef<Record<DetailTab, HTMLButtonElement | null>>({
    "show-notes": null,
    transcript: null,
    notes: null,
  });
  const [isMobileViewport, setIsMobileViewport] = useState(false);
  const [localCopilotOpen, setLocalCopilotOpen] = useState(false);
  const [returnToConversation, setReturnToConversation] = useState(false);
  const isCopilotOpen = routeState?.assistant ?? localCopilotOpen;
  const showMobileCopilot = isCopilotOpen && isMobileViewport;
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
  const showNotesStore = useMemo(
    () => showNotesCache ?? createEpisodeShowNotesStore(episodeApi.getShowNotes),
    [showNotesCache],
  );

  const loadShowNotes = useCallback(async () => {
    const episodeId = item.episode_id;
    const requestSequence = ++showNotesRequestSequence.current;
    const cached = showNotesStore.get(episodeId);
    if (cached) {
      setLoadedShowNotes({ episodeId, status: "success", document: cached });
      return;
    }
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
      const entry = window.innerWidth <= 900 ? pageRef.current : closeButtonRef.current;
      entry?.focus({ preventScroll: true });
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
    setShowNotesLocation(null);
    setReturnToConversation(false);
    detailTabScrollTopRef.current = {};
    setLocalTab("show-notes");
    setProcessingHeader(INITIAL_PROCESSING_HEADER);
    processingTurnedActiveRef.current = false;
  }, [item.episode_id]);

  useEffect(() => {
    void loadShowNotes();
    return () => {
      showNotesRequestSequence.current += 1;
    };
  }, [loadShowNotes]);

  useLayoutEffect(() => {
    const scroller = detailScrollRef.current;
    if (!scroller || !restoreScrollTop) return;
    const restore = () => {
      scroller.scrollTop = restoreScrollTop;
      return Math.abs(scroller.scrollTop - restoreScrollTop) < 2;
    };
    if (restore()) return;
    // The active tab may not have rendered enough content to reach the saved position.
    const observer = new ResizeObserver(() => {
      if (restore()) observer.disconnect();
    });
    for (const child of scroller.children) observer.observe(child);
    const stop = () => observer.disconnect();
    scroller.addEventListener("wheel", stop, { passive: true });
    scroller.addEventListener("pointerdown", stop);
    scroller.addEventListener("keydown", stop);
    return () => {
      stop();
      scroller.removeEventListener("wheel", stop);
      scroller.removeEventListener("pointerdown", stop);
      scroller.removeEventListener("keydown", stop);
    };
  }, [restoreScrollTop, activeTab, item.episode_id]);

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

  const recordOriginalOpen = async () => {
    if (externalState === "saving") return;
    setExternalState("saving");
    setDetailError(null);
    const version = queueMoveVersion.current;

    try {
      const updated = await consumptionApi.markInProgress(item.episode_id);
      // A response from before a queue move can still contain the old queue.
      if (version === queueMoveVersion.current) onItemChange(updated);
      setExternalState("idle");
    } catch {
      setExternalState(version === queueMoveVersion.current ? "failed" : "idle");
    }
  };

  const moveItem = async (target: ConsumptionQueue) => {
    const updated = await onMove(item, target);
    if (updated) {
      queueMoveVersion.current += 1;
      onItemChange(updated);
    }
    return updated;
  };

  const retryQueueMove = () => {
    pageRef.current
      ?.querySelector<HTMLButtonElement>("[data-queue-switch-trigger]")
      ?.focus({ preventScroll: true });
    onRetryQueueMove?.();
  };

  const originalEpisodeControl =
    originalAccess.state === "openable" ? (
      <OriginalEpisodeActions
        access={originalAccess}
        onOpen={() => void recordOriginalOpen()}
      />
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

  // Announce only when the open detail observed the run in progress (#314).
  useEffect(() => {
    if (processingHeader.kind === "active") {
      processingTurnedActiveRef.current = true;
    } else if (
      processingHeader.kind === "completed" &&
      processingTurnedActiveRef.current
    ) {
      processingTurnedActiveRef.current = false;
      recordTranscriptionCompletion(episodeId, fullEpisodeTitle);
    }
  }, [episodeId, fullEpisodeTitle, processingHeader.kind, recordTranscriptionCompletion]);

  const openCopilot = () => {
    setReturnToConversation(false);
    if (isMobileViewport) {
      mobileScrollTop.current = detailScrollRef.current?.scrollTop ?? 0;
    }
    setIsCopilotOpen(true);
  };

  const closeCopilot = useCallback(() => setIsCopilotOpen(false), [setIsCopilotOpen]);

  useLayoutEffect(() => {
    if (isCopilotOpen && !wasCopilotOpen.current) {
      copilotReturnRef.current?.focus({ preventScroll: true });
    } else if (!isCopilotOpen && wasCopilotOpen.current) {
      if (detailScrollRef.current && mobileScrollTop.current !== null) {
        detailScrollRef.current.scrollTop = mobileScrollTop.current;
      }
      mobileScrollTop.current = null;
      copilotTriggerRef.current?.focus({ preventScroll: true });
    }
    wasCopilotOpen.current = isCopilotOpen;
  }, [isCopilotOpen]);

  useEffect(() => {
    if (
      !showNotesLocation || showMobileCopilot || activeTab !== "show-notes" ||
      loadedShowNotes.episodeId !== item.episode_id || loadedShowNotes.status === "loading"
    ) return;
    const section = showNotesSectionRef.current;
    if (!section) return;
    const timestamp = showNotesLocation.timestamp;
    const matches = timestamp
      ? Array.from(section.querySelectorAll<HTMLElement>("p, li, h2, h3, h4")).filter((node) => {
          if (node.querySelector("p, li, h2, h3, h4")) return false;
          return node.textContent?.trim().match(/^\[?((?:\d{1,2}:)?\d{1,2}:[0-5]\d)(?![\d:])/u)?.[1] === timestamp;
        })
      : [];
    const target = matches.length === 1 ? matches[0] : section;
    const scroller = detailScrollRef.current;
    if (scroller) {
      const stickyHeight = scroller.querySelector<HTMLElement>('[role="tablist"]')?.offsetHeight ?? 0;
      scroller.scrollTop += target.getBoundingClientRect().top -
        scroller.getBoundingClientRect().top - stickyHeight - 22;
    }
    if (target !== section) target.dataset.copilotHighlight = "";
    target.tabIndex = -1;
    target.focus({ preventScroll: true });
    return () => { delete target.dataset.copilotHighlight; };
  }, [activeTab, item.episode_id, loadedShowNotes, showMobileCopilot, showNotesLocation]);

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

  const showConversationReturn = isMobileViewport && returnToConversation;
  const copilotLabel = showConversationReturn ? "返回对话" : "单集助手";
  const copilotButton = (
    <button
      ref={copilotTriggerRef}
      type="button"
      className={showConversationReturn
        ? "editorial-quiet-action"
        : "editorial-quiet-action editorial-quiet-action--icon"}
      aria-label={copilotLabel}
      aria-expanded={isCopilotOpen}
      aria-controls="episode-copilot-workspace"
      title={copilotLabel}
      onClick={isCopilotOpen ? closeCopilot : openCopilot}
    >
      <EpisodeCopilotMark />
      {showConversationReturn && <span>{copilotLabel}</span>}
    </button>
  );

  return (
    <main
      ref={pageRef}
      inert={leaving}
      tabIndex={-1}
      className={styles.episodePage}
      aria-labelledby={
        showMobileCopilot ? "episode-copilot-workspace-title" : "consumption-detail-title"
      }
      onKeyDown={handlePanelKeyDown}
    >
      <div className={styles.detailTopBar} hidden={showMobileCopilot}>
        <button
          ref={closeButtonRef}
          type="button"
          className={`editorial-quiet-action editorial-back-link ${styles.detailBack}`}
          onClick={onClose}
          aria-label={backLabel}
          title={backLabel}
        >
          <IconArrowLeft size={20} stroke={1.8} aria-hidden="true" />
          <span>{backLabel}</span>
        </button>
        {isMobileViewport && (
          <div className={styles.detailTools} role="group" aria-label="单集操作">
            {originalAccess.state === "openable" && originalEpisodeControl}
            {queueSwitchMenu}
            {copilotButton}
          </div>
        )}
      </div>

      <div className={styles.detailPanel}>
        <div
          ref={detailScrollRef}
          className={styles.detailScroll}
          data-detail-scroll=""
          hidden={showMobileCopilot}
        >
          <header className={styles.detailHero}>
            <p className={styles.detailSeries}>
              {item.podcast_id ? (
                <PrefetchLink
                  href={`/podcasts/${item.podcast_id}`}
                  prefetchId={item.podcast_id}
                  prefetchType="podcast"
                >
                  {item.podcast_title}
                </PrefetchLink>
              ) : item.podcast_title}
            </p>
            <EditorialTitle as="h1" id="consumption-detail-title" className={styles.detailTitle}>
              {titleDetail ? (
                <>
                  {episodeTitle}
                  <span className={styles.detailSubtitle}>
                    <span className="sr-only"> | </span>{titleDetail}
                  </span>
                </>
              ) : item.episode_title}
            </EditorialTitle>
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

            {isMobileViewport && originalAccess.state !== "openable" && originalEpisodeControl}
          </header>

          {queueMoveFailure && (
            <div className={styles.detailNotice} role="alert">
              <div className={styles.queueFailureContent}>{queueMoveFailure}</div>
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
                  ? "进行中记录未保存。队列保持原位。"
                  : detailError || readFailure}
              </span>
              {readFailure && onRetryRead && (
                <button onClick={onRetryRead}>重试读取单集</button>
              )}
              {externalState === "failed" && (
                <button
                  type="button"
                  className={styles.iconButton}
                  onClick={() => void recordOriginalOpen()}
                  aria-label="重试保存进行中记录"
                  title="重试记录"
                >
                  <IconRefresh size={18} stroke={1.8} aria-hidden="true" />
                </button>
              )}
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

                    {tab.label}
                    {transcriptMarked && activeTab !== tab.id && <small>{processingHeader.label}</small>}
                  </button>
                );
              })}
            </div>

            {!isMobileViewport && (
              <div className={styles.detailNavActions}>
                {originalEpisodeControl}
                {queueSwitchMenu}
                {copilotButton}
              </div>
            )}
          </div>

          <section
            ref={showNotesSectionRef}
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
                showImages={activeTab === "show-notes"}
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
                routeState?.tab === "transcript" && !leaving
                  ? (artifact, replace) => {
                      if (episodeIDFromHref(window.location.pathname) !== item.episode_id) return;
                      updateQuery({ tab: "transcript", artifact, ...(artifact !== "transcript" ? { source: null, fragment: null, t: null, panel: null, person: null } : {}) }, replace);
                    }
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
          id="episode-copilot-workspace"
          className={styles.copilotWorkspace}
          aria-labelledby="episode-copilot-workspace-title"
          hidden={!isCopilotOpen}
        >
          <header className={styles.copilotWorkspaceHeader}>
            <h2 id="episode-copilot-workspace-title">
              <EpisodeCopilotMark size={25} />
              单集助手
            </h2>
            <button
              ref={copilotReturnRef}
              type="button"
              className="editorial-quiet-action editorial-quiet-action--icon"
              onClick={closeCopilot}
              aria-label={isMobileViewport ? "返回单集" : "关闭助手"}
              title={isMobileViewport ? "返回单集" : "关闭助手"}
            >
              {isMobileViewport
                ? <IconArrowLeft size={20} stroke={1.7} aria-hidden="true" />
                : <IconX size={20} stroke={1.7} aria-hidden="true" />}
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
              onOpenEpisodeMaterial={(source, location) => {
                if (isMobileViewport) {
                  mobileScrollTop.current = null;
                  setReturnToConversation(true);
                }
                if (source === "show_notes") {
                  setShowNotesLocation(location && "timestamp" in location ? location : {});
                }
                const fragment = location && "sourceVersion" in location ? location : null;
                const tab = source === "show_notes" ? "show-notes" : "transcript";
                if (routeState) {
                  updateQuery({
                    tab: tab === "show-notes" ? null : tab,
                    artifact: tab === "transcript" ? "transcript" : null,
                    source: fragment?.sourceVersion ?? null,
                    fragment: fragment ? String(fragment.fragmentOrder) : null,
                    t: null,
                    panel: null,
                    person: null,
                    ...(isMobileViewport ? { assistant: null } : {}),
                  });
                } else {
                  if (isMobileViewport) closeCopilot();
                  setActiveTab(tab);
                }
              }}
              onManagePeople={() => {
                if (isMobileViewport) mobileScrollTop.current = null;
                if (routeState) {
                  updateQuery({
                    tab: "transcript", artifact: "transcript", panel: "people",
                    source: null, fragment: null, t: null,
                    ...(isMobileViewport ? { assistant: null } : {}),
                  });
                } else {
                  if (isMobileViewport) closeCopilot();
                  setActiveTab("transcript");
                }
              }}
            />
          </div>
        </aside>
      </div>
    </main>
  );
}

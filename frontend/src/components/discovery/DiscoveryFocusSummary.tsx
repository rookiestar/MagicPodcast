"use client";

import EditorialTitle from "@/components/layout/EditorialTitle";
import { useEffect, useId, useRef, useState, type KeyboardEvent } from "react";
import Link from "next/link";
import { createPortal } from "react-dom";
import EpisodeLink from "@/components/episodes/EpisodeLink";
import { IconPlus, IconTargetArrow, IconX } from "@tabler/icons-react";
import useSWR from "swr";
import {
  consumptionApi,
  getConsumptionErrorDetails,
  requiresFocusConfirmation,
} from "@/lib/api/consumption";
import type {
  ConsumptionItem,
  ConsumptionQueuePayload,
  ConsumptionSummary,
} from "@/types/consumption";

const FOCUS_KEY = "/api/v1/consumption/queues/focus";
const INBOX_KEY = "/api/v1/consumption/queues/inbox";

interface DiscoveryFocusSummaryProps {
  changeSender?: { current: BroadcastChannel | undefined };
  onQueueChange?: (item: ConsumptionItem) => void | Promise<void>;
}

export default function DiscoveryFocusSummary({
  onQueueChange,
  changeSender,
}: DiscoveryFocusSummaryProps) {
  const selectorId = useId();
  const titleId = useId();
  const selectorTriggerRef = useRef<HTMLButtonElement>(null);
  const closeButtonRef = useRef<HTMLButtonElement>(null);
  const confirmationRef = useRef<HTMLDivElement>(null);
  const cancelConfirmationRef = useRef<HTMLButtonElement>(null);
  const [selectorOpen, setSelectorOpen] = useState(false);
  const [savingEpisodeId, setSavingEpisodeId] = useState<number | null>(null);
  const [pendingConfirmation, setPendingConfirmation] =
    useState<ConsumptionItem | null>(null);
  const [errorMessage, setErrorMessage] = useState("");

  const {
    data: focus,
    error: focusError,
    isLoading: focusLoading,
    mutate: mutateFocus,
  } = useSWR<ConsumptionQueuePayload>(
    FOCUS_KEY,
    () => consumptionApi.listQueue("focus"),
    {
      revalidateOnFocus: false,
      shouldRetryOnError: false,
    },
  );
  const {
    data: legacySummary,
    error: summaryError,
    isLoading: legacySummaryLoading,
  } = useSWR<ConsumptionSummary>(
    focus && !focus.summary ? "/api/v1/consumption/summary" : null,
    consumptionApi.getSummary,
    {
      revalidateOnFocus: false,
      shouldRetryOnError: false,
    },
  );
  const summary = focus?.summary ?? legacySummary;
  const summaryLoading = focusLoading || legacySummaryLoading;
  const {
    data: inbox,
    error: inboxError,
    isLoading: inboxLoading,
    mutate: mutateInbox,
  } = useSWR<ConsumptionQueuePayload>(
    selectorOpen ? INBOX_KEY : null,
    () => consumptionApi.listQueue("inbox"),
    {
      revalidateOnFocus: false,
      shouldRetryOnError: false,
    },
  );

  const focusCount = summary?.counts.focus ?? focus?.items.length ?? 0;
  const focusLimit = summary?.focus_limit ?? 7;
  const focusItems = focus?.items ?? [];

  useEffect(() => {
    if (!selectorOpen) return;
    const trigger = selectorTriggerRef.current;
    closeButtonRef.current?.focus({ preventScroll: true });
    return () => trigger?.focus({ preventScroll: true });
  }, [selectorOpen]);

  useEffect(() => {
    if (!pendingConfirmation) return;
    const previous = document.activeElement;
    cancelConfirmationRef.current?.focus({ preventScroll: true });
    return () => {
      if (previous instanceof HTMLElement && previous.isConnected) {
        previous.focus({ preventScroll: true });
      }
    };
  }, [pendingConfirmation]);

  function closeSelector() {
    setSelectorOpen(false);
    setPendingConfirmation(null);
  }

  function handleSelectorKeyDown(event: KeyboardEvent<HTMLElement>) {
    if (event.key === "Escape") {
      event.preventDefault();
      event.stopPropagation();
      if (pendingConfirmation) setPendingConfirmation(null);
      else closeSelector();
      return;
    }

    if (event.key !== "Tab") return;
    const scope = confirmationRef.current ?? event.currentTarget;
    const buttons = scope.querySelectorAll<HTMLButtonElement>("button:not(:disabled)");
    if (buttons.length === 0) {
      event.preventDefault();
      return;
    }
    const first = buttons[0];
    const last = buttons[buttons.length - 1];
    if (event.shiftKey && document.activeElement === first) {
      event.preventDefault();
      last.focus();
    } else if (!event.shiftKey && document.activeElement === last) {
      event.preventDefault();
      first.focus();
    }
  }

  const refreshQueues = async (item: ConsumptionItem) => {
    await Promise.all([
      mutateFocus(),
      mutateInbox(),
      onQueueChange?.(item),
    ]);
  };

  const addToFocus = async (
    item: ConsumptionItem,
    acknowledgeFocusLimit: boolean,
  ) => {
    setErrorMessage("");
    setSavingEpisodeId(item.episode_id);
    try {
      const updated = await consumptionApi.setQueue(item.episode_id, "focus", {
        acknowledgeFocusLimit,
        changeSender: changeSender?.current,
      });
      await refreshQueues(updated);
      closeSelector();
    } catch (error) {
      if (!acknowledgeFocusLimit && requiresFocusConfirmation(error)) {
        setPendingConfirmation(item);
      } else {
        setErrorMessage(getConsumptionErrorDetails(error).message);
      }
    } finally {
      setSavingEpisodeId(null);
    }
  };

  const requestAdd = (item: ConsumptionItem) => {
    if (focusCount >= focusLimit) {
      setPendingConfirmation(item);
      return;
    }
    void addToFocus(item, false);
  };

  return (
    <>
      <section
        className="discovery-focus-summary"
        aria-label="Focus 快捷摘要"
        aria-busy={summaryLoading}
      >
        <Link href="/inbox?queue=focus" className="discovery-focus-heading" aria-label="打开 Inbox Focus 队列">
          <IconTargetArrow aria-hidden="true" stroke={1.8} />
          <span>
            <EditorialTitle as="strong" data-editorial-display-text="true">Focus</EditorialTitle>
            <small>
              {focusCount} / {focusLimit}
            </small>
          </span>
        </Link>
        <div className="discovery-focus-items">
          {focusItems.length > 0 ? (
            focusItems.map((item) => (
              <EpisodeLink
                key={item.episode_id}
                episodeID={item.episode_id}
                source="focus"
                href={`/episodes/${item.episode_id}?from=discovery`}
                title={item.episode_title}
              >
                {item.episode_title}
              </EpisodeLink>
            ))
          ) : (
            <span>{summaryLoading ? "正在读取…" : "尚未投入内容"}</span>
          )}
        </div>
        <button
          ref={selectorTriggerRef}
          type="button"
          className="editorial-quiet-action editorial-quiet-action--icon discovery-focus-add"
          aria-haspopup="dialog"
          aria-expanded={selectorOpen}
          aria-controls={selectorOpen ? selectorId : undefined}
          aria-label="从 Inbox 添加到 Focus"
          title="从 Inbox 添加到 Focus"
          onClick={() => {
            setErrorMessage("");
            setSelectorOpen(true);
          }}
        >
          <IconPlus aria-hidden="true" stroke={1.8} />
        </button>
        {(summaryError || focusError) && (
          <p className="discovery-focus-error" role="status">
            Focus 摘要暂时无法读取
          </p>
        )}
      </section>

      {selectorOpen && createPortal(
        <div className="discovery-focus-selector-overlay">
          <button
            type="button"
            className="discovery-focus-selector-backdrop"
            aria-label="关闭 Focus 添加"
            tabIndex={-1}
            onClick={closeSelector}
          />
          <section
            id={selectorId}
            className="discovery-focus-selector"
            role="dialog"
            aria-modal="true"
            aria-labelledby={titleId}
            onKeyDown={handleSelectorKeyDown}
          >
            <header>
              <div>
                <EditorialTitle as="h2" id={titleId}>从 Inbox 添加</EditorialTitle>
              </div>
              <button
                ref={closeButtonRef}
                type="button"
                className="editorial-quiet-action editorial-quiet-action--icon"
                aria-label="关闭"
                title="关闭"
                onClick={closeSelector}
              >
                <IconX aria-hidden="true" />
              </button>
            </header>

            {errorMessage && (
              <p className="discovery-focus-selector-error" role="alert">
                {errorMessage}
              </p>
            )}
            {inboxError ? (
              <div className="discovery-focus-selector-state">
                <p>Inbox 暂时无法读取。</p>
                <button type="button" onClick={() => void mutateInbox()}>
                  重新尝试
                </button>
              </div>
            ) : inboxLoading ? (
              <p className="discovery-focus-selector-state" role="status">
                正在读取 Inbox…
              </p>
            ) : (inbox?.items.length ?? 0) === 0 ? (
              <p className="discovery-focus-selector-state">
                Inbox 中暂无可添加内容。
              </p>
            ) : (
              <ul className="discovery-focus-selector-list">
                {inbox?.items.map((item) => (
                  <li key={item.episode_id}>
                    <span>
                      <small>{item.podcast_title}</small>
                      <EditorialTitle as="strong" data-editorial-display-text="true">
                        {item.episode_title}
                      </EditorialTitle>
                    </span>
                    <button
                      type="button"
                      className="editorial-quiet-action editorial-quiet-action--icon"
                      aria-label={`将 ${item.episode_title} 添加到 Focus`}
                      title="添加到 Focus"
                      disabled={savingEpisodeId !== null}
                      onClick={() => requestAdd(item)}
                    >
                      <IconPlus aria-hidden="true" />
                    </button>
                  </li>
                ))}
              </ul>
            )}

            {pendingConfirmation && (
              <div
                ref={confirmationRef}
                className="discovery-focus-confirmation"
                role="alertdialog"
                aria-label="确认超过 Focus 软上限"
              >
                <p>Focus 已有 {focusCount} 项。仍加入不会自动移出任何内容。</p>
                <div>
                  <button
                    ref={cancelConfirmationRef}
                    type="button"
                    onClick={() => setPendingConfirmation(null)}
                  >
                    先不加入
                  </button>
                  <button
                    type="button"
                    disabled={savingEpisodeId !== null}
                    onClick={() => void addToFocus(pendingConfirmation, true)}
                  >
                    仍加入 Focus
                  </button>
                </div>
              </div>
            )}
          </section>
        </div>,
        document.body,
      )}
    </>
  );
}

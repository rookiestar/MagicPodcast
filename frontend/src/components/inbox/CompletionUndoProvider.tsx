"use client";

import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import {
  consumptionApi,
  isCompletionUndoConflict,
  isCompletionUndoExpired,
} from "@/lib/api/consumption";
import type {
  CompletionUndo,
  ConsumptionItem,
  ConsumptionQueuePlacementResult,
} from "@/types/consumption";
import styles from "@/components/layout/FeedbackNotice.module.css";

interface QueueNotice {
  kind: "queue";
  episodeId: number;
  episodeTitle: string;
  token: string;
  expiresAt: number;
  error?: string;
}

type Notice = QueueNotice | {
  kind: "transcription";
  episodeId: number;
  episodeTitle: string;
  expiresAt: number;
};

interface UndoEvent {
  episodeId: number;
  result?: ConsumptionQueuePlacementResult;
  restoredItem?: ConsumptionItem;
}

type UndoListener = (event: UndoEvent) => void | Promise<void>;

interface CompletionUndoContextValue {
  busyEpisodes: ReadonlySet<number>;
  isEpisodeBusy: (episodeId: number) => boolean;
  beginQueueAction: (episodeId: number) => boolean;
  finishQueueAction: (episodeId: number) => void;
  recordQueueChange: (
    item: Pick<ConsumptionItem, "episode_id" | "episode_title">,
    undo?: CompletionUndo,
  ) => void;
  recordTranscriptionCompletion: (episodeId: number, episodeTitle: string) => void;
  subscribe: (listener: UndoListener) => () => void;
}

const CompletionUndoContext = createContext<CompletionUndoContextValue | null>(
  null,
);

export function CompletionUndoProvider({
  children,
  additionalNotices,
}: {
  children: ReactNode;
  additionalNotices?: ReactNode;
}) {
  const [notices, setNotices] = useState<Notice[]>([]);
  const [busyEpisodes, setBusyEpisodes] = useState(() => new Set<number>());
  const busy = useRef(new Set<number>());
  const listeners = useRef(new Set<UndoListener>());

  useEffect(() => {
    if (!notices.length) return;
    const nextExpiry = Math.min(...notices.map((notice) => notice.expiresAt));
    const timer = window.setTimeout(() => {
      const now = Date.now();
      setNotices((current) => current.filter((notice) => notice.expiresAt > now));
    }, Math.max(0, nextExpiry - Date.now()));
    return () => window.clearTimeout(timer);
  }, [notices]);

  const isEpisodeBusy = useCallback((episodeId: number) => busy.current.has(episodeId), []);
  const beginQueueAction = useCallback((episodeId: number) => {
    if (busy.current.has(episodeId)) return false;
    busy.current.add(episodeId);
    setBusyEpisodes(new Set(busy.current));
    return true;
  }, []);
  const finishQueueAction = useCallback((episodeId: number) => {
    busy.current.delete(episodeId);
    setBusyEpisodes(new Set(busy.current));
  }, []);
  const recordQueueChange = useCallback<CompletionUndoContextValue["recordQueueChange"]>(
    (item, undo) => {
      const now = Date.now();
      const expiresAt = undo ? new Date(undo.expires_at).getTime() : 0;
      setNotices((current) => {
        const remaining = current.filter(
          (notice) =>
            notice.expiresAt > now &&
            (notice.kind !== "queue" || notice.episodeId !== item.episode_id),
        );
        if (undo && Number.isFinite(expiresAt) && expiresAt > now) {
          remaining.push({
            kind: "queue",
            episodeId: item.episode_id,
            episodeTitle: item.episode_title,
            token: undo.token,
            expiresAt,
          });
        }
        return remaining;
      });
    },
    [],
  );
  const recordTranscriptionCompletion = useCallback((episodeId: number, episodeTitle: string) => {
    const now = Date.now();
    setNotices((current) => [
      ...current.filter((notice) =>
        notice.expiresAt > now &&
        (notice.kind !== "transcription" || notice.episodeId !== episodeId),
      ),
      { kind: "transcription", episodeId, episodeTitle, expiresAt: now + 5000 },
    ]);
  }, []);

  function dismissTranscriptionCompletion(episodeId: number) {
    setNotices((current) => current.filter(
      (notice) => notice.kind !== "transcription" || notice.episodeId !== episodeId,
    ));
  }

  const subscribe = useCallback((listener: UndoListener) => {
    listeners.current.add(listener);
    return () => { listeners.current.delete(listener); };
  }, []);

  const undoCompletion = useCallback(async (notice: QueueNotice) => {
    const { episodeId, episodeTitle, token, expiresAt } = notice;
    if (Date.now() >= expiresAt || !beginQueueAction(episodeId)) return;
    const publish = (event: UndoEvent) =>
      Promise.allSettled(Array.from(listeners.current, async (listener) => listener(event)));
    try {
      const result = await consumptionApi.undoCompletion(episodeId, token);
      setNotices((current) => current.filter(
        (candidate) => candidate.kind !== "queue" || candidate.token !== token,
      ));
      const restoredItem = Object.values(result.queues)
        .flatMap((queue) => queue.items)
        .find((item) => item.episode_id === episodeId);
      await publish({ episodeId, result, restoredItem });
    } catch (error) {
      const expired = isCompletionUndoExpired(error);
      const message = expired
        ? "撤销已过期，可在最近完成重新处理。"
        : isCompletionUndoConflict(error)
          ? "状态已变更，无法撤销。"
          : "撤销失败。";
      setNotices((current) => [
        ...current.filter((candidate) => candidate.kind !== "queue" || candidate.token !== token),
        { ...notice, error: `《${episodeTitle}》${message}`, expiresAt: Date.now() + 5000 },
      ]);
      if (!expired) await publish({ episodeId });
    } finally {
      finishQueueAction(episodeId);
    }
  }, [beginQueueAction, finishQueueAction]);

  const value = useMemo(
    () => ({
      busyEpisodes,
      isEpisodeBusy,
      beginQueueAction,
      finishQueueAction,
      recordQueueChange,
      recordTranscriptionCompletion,
      subscribe,
    }),
    [busyEpisodes, isEpisodeBusy, beginQueueAction, finishQueueAction, recordQueueChange, recordTranscriptionCompletion, subscribe],
  );
  const queueNotices = notices.filter((notice) => notice.kind === "queue");
  const transcriptionNotices = notices.filter((notice) => notice.kind === "transcription");
  return (
    <CompletionUndoContext.Provider value={value}>
      {children}
      <div className={styles.viewport}>
        {notices.length > 0 && (
          <aside className={styles.notice} aria-label="完成提示">
            {queueNotices.length > 0 && (
              <>
                {queueNotices.some((notice) => !notice.error) && (
                  <div className={styles.heading}>已移至 Done</div>
                )}
                <ul className={styles.list}>
                  {queueNotices.map((notice) => (
                    <li key={notice.token} className={styles.row}>
                      {notice.error ? (
                        <span role="alert" className={styles.error}>{notice.error}</span>
                      ) : (
                        <>
                          <span className={styles.title} role="status" aria-label={`${notice.episodeTitle} 已移至 Done`}>
                            {notice.episodeTitle}
                          </span>
                          <button
                            type="button"
                            className={styles.action}
                            aria-label={`撤销完成 ${notice.episodeTitle}`}
                            disabled={busyEpisodes.has(notice.episodeId)}
                            onClick={() => void undoCompletion(notice)}
                          >
                            撤销
                          </button>
                        </>
                      )}
                    </li>
                  ))}
                </ul>
              </>
            )}
            {transcriptionNotices.length > 0 && (
              <>
                <div className={styles.heading}>转写已完成</div>
                <ul className={styles.list}>
                  {transcriptionNotices.map((notice) => (
                    <li key={notice.episodeId} className={styles.row}>
                      <span className={styles.title} role="status" aria-label={`${notice.episodeTitle} 转写已完成`}>
                        {notice.episodeTitle}
                      </span>
                      <button
                        type="button"
                        className={styles.action}
                        aria-label={`关闭转写完成提示 ${notice.episodeTitle}`}
                        onClick={() => dismissTranscriptionCompletion(notice.episodeId)}
                      >
                        关闭
                      </button>
                    </li>
                  ))}
                </ul>
              </>
            )}
          </aside>
        )}
        {additionalNotices}
      </div>
    </CompletionUndoContext.Provider>
  );
}

export function useCompletionUndo() {
  const context = useContext(CompletionUndoContext);
  if (!context) throw new Error("CompletionUndoProvider is required");
  return context;
}

"use client";

import { useEffect, useId, useRef, useState } from "react";
import { IconChevronRight, IconX } from "@tabler/icons-react";
import EditorialTitle, { pageTitleFontWaitMs } from "@/components/layout/EditorialTitle";
import { ShowNotesDocumentView } from "@/components/common/ShowNotesDocumentView";
import type { ShowNotesDocument } from "@/types/showNotes";

interface EpisodeShowNotesProps {
  title?: string;
  summary: string;
  isExpanded: boolean;
  status: "idle" | "loading" | "success" | "error";
  document?: ShowNotesDocument;
  onToggle: () => void;
  onRetry: () => void;
}

export function EpisodeShowNotes({
  title = "单集简介", summary, isExpanded, status,
  document: notesDocument, onToggle, onRetry,
}: EpisodeShowNotesProps) {
  const titleId = useId();
  const dialogRef = useRef<HTMLDialogElement>(null);
  const triggerRef = useRef<HTMLButtonElement>(null);
  const closeRef = useRef<HTMLButtonElement>(null);
  const closeTimer = useRef<ReturnType<typeof setTimeout> | null>(null);
  const [closing, setClosing] = useState(false);

  useEffect(() => {
    if (!isExpanded) return;
    const dialog = dialogRef.current;
    if (!dialog) return;
    const oldOverflow = document.body.style.overflow;
    document.body.style.overflow = "hidden";
    dialog.showModal();
    closeRef.current?.focus({ preventScroll: true });
    const trigger = triggerRef.current;
    return () => {
      if (closeTimer.current) clearTimeout(closeTimer.current);
      closeTimer.current = null;
      dialog.close();
      document.body.style.overflow = oldOverflow;
      requestAnimationFrame(() => {
        if (trigger?.isConnected) trigger.focus({ preventScroll: true });
      });
    };
  }, [isExpanded]);

  const close = () => {
    if (closeTimer.current) return;
    if (window.matchMedia("(prefers-reduced-motion: reduce)").matches) {
      onToggle();
      return;
    }
    setClosing(true);
    closeTimer.current = setTimeout(() => {
      closeTimer.current = null;
      onToggle();
    }, 200);
  };

  return (
    <div className="podcast-episode-show-notes">
      <button ref={triggerRef} type="button" className="editorial-quiet-action type-label"
        aria-haspopup="dialog" onClick={() => { setClosing(false); onToggle(); }}>
        阅读简介
        <IconChevronRight size={14} aria-hidden="true" />
      </button>
      {isExpanded && (
        <dialog ref={dialogRef} className={`podcast-notes-dialog${closing ? " is-closing" : ""}`}
          aria-labelledby={titleId}
          onKeyDown={(event) => {
            if (event.key !== "Tab") return;
            const targets = Array.from(event.currentTarget.querySelectorAll<HTMLElement>(
              'button:not([disabled]), a[href], [tabindex="0"]',
            ));
            const first = targets[0];
            const last = targets[targets.length - 1];
            if (event.shiftKey && document.activeElement === first) {
              event.preventDefault();
              last?.focus();
            } else if (!event.shiftKey && document.activeElement === last) {
              event.preventDefault();
              first?.focus();
            }
          }}
          onCancel={(event) => { event.preventDefault(); close(); }}
          onClick={(event) => {
            if (event.target !== event.currentTarget) return;
            const rect = event.currentTarget.getBoundingClientRect();
            if (event.clientX < rect.left || event.clientX > rect.right ||
                event.clientY < rect.top || event.clientY > rect.bottom) close();
          }}>
          <header className="podcast-notes-dialog-heading">
            <div>
              <p className="type-label">单集简介</p>
              <EditorialTitle as="h2" id={titleId} fontWaitMs={pageTitleFontWaitMs} className="type-page-title">{title}</EditorialTitle>
            </div>
            <button ref={closeRef} type="button" aria-label="关闭简介" onClick={close}
              className="editorial-quiet-action editorial-quiet-action--icon">
              <IconX size={20} aria-hidden="true" />
            </button>
          </header>
          <div className="podcast-notes-dialog-content" tabIndex={0} role="region" aria-label="完整 Show Notes">
            {status !== "success" && <p className="podcast-notes-dialog-summary">{summary}</p>}
            {status === "loading" && <p role="status">正在读取完整 Show Notes…</p>}
            {status === "error" && (
              <div className="podcast-episode-show-notes-state" role="alert">
                <p>完整 Show Notes 读取失败，预览仍可查看。</p>
                <button type="button" className="editorial-quiet-action type-label" onClick={onRetry}>重试全文</button>
              </div>
            )}
            {status === "success" && notesDocument && (
              <ShowNotesDocumentView document={notesDocument} density="compact"
                emptyFallback={<p>该单集暂无完整 Show Notes。</p>} />
            )}
          </div>
        </dialog>
      )}

    </div>
  );
}

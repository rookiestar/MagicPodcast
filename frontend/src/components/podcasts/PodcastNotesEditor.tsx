import { useId, type ReactNode } from "react";
import { useNoteDraftRef } from "@/hooks/useNoteDraftRef";
import {
  arePodcastNotesControlsDisabled,
  getPodcastNotesReadOnlyText,
  getPodcastNotesSaveButtonLabel,
  hasPodcastNotes,
  shouldShowPodcastNotesAddButton,
  shouldShowPodcastNotesEditButton,
} from "@/lib/podcastNotesEditorState";

interface PodcastNotesEditorProps {
  notes: string;
  isEditingNotes: boolean;
  isSavingNotes?: boolean;
  notesSaveError?: string;
  textareaRows: number;
  editButtonClassName: string;
  saveButtonClassName: string;
  cancelButtonClassName: string;
  readOnlyClassName: string;
  emptyClassName: string;
  addButtonContent?: ReactNode;
  onNotesChange: (notes: string) => void;
  onEditNotes: () => void;
  onSaveNotes: () => void;
  onCancelNotesEdit: () => void;
}

export default function PodcastNotesEditor({
  notes,
  isEditingNotes,
  isSavingNotes = false,
  notesSaveError,
  textareaRows,
  editButtonClassName,
  saveButtonClassName,
  cancelButtonClassName,
  readOnlyClassName,
  emptyClassName,
  addButtonContent,
  onNotesChange,
  onEditNotes,
  onSaveNotes,
  onCancelNotesEdit,
}: PodcastNotesEditorProps) {
  const draftRef = useNoteDraftRef(isSavingNotes);
  const problemId = useId();
  const hasNotes = hasPodcastNotes(notes);
  const showEditButton = shouldShowPodcastNotesEditButton(
    isEditingNotes,
    hasNotes,
  );
  const showAddButton = shouldShowPodcastNotesAddButton(
    isEditingNotes,
    hasNotes,
  );
  const controlsDisabled = arePodcastNotesControlsDisabled(isSavingNotes);
  const saveButtonLabel = getPodcastNotesSaveButtonLabel(isSavingNotes);
  const readOnlyText = getPodcastNotesReadOnlyText(notes);
  const addButtonLabel = addButtonContent == null ? undefined : "添加备注";

  return (
    <div className="podcast-notes-editor">
      <div className="podcast-notes-heading mb-2 flex items-center justify-between">
        <span className="podcast-management-label">备注</span>
        {showEditButton && (
          <button
            type="button"
            onClick={onEditNotes}
            className={editButtonClassName}
          >
            编辑
          </button>
        )}
      </div>
      {isEditingNotes ? (
        <div className="space-y-2">
          <textarea
            ref={draftRef}
            aria-describedby={notesSaveError ? problemId : undefined}
            value={notes}
            onChange={(event) => onNotesChange(event.target.value)}
            disabled={controlsDisabled}
            className="podcast-notes-textarea editorial-field-focus"
            rows={textareaRows}
            placeholder="添加备注..."
          />
          {notesSaveError && (
            <p id={problemId} className="podcast-notes-error" role="alert">
              {notesSaveError}
            </p>
          )}
          <div className="flex gap-2">
            <button
              type="button"
              onClick={onSaveNotes}
              disabled={controlsDisabled}
              className={`${saveButtonClassName} disabled:cursor-not-allowed disabled:opacity-60`}
            >
              {saveButtonLabel}
            </button>
            <button
              type="button"
              onClick={onCancelNotesEdit}
              disabled={controlsDisabled}
              className={`${cancelButtonClassName} disabled:cursor-not-allowed disabled:opacity-60`}
            >
              取消
            </button>
          </div>
        </div>
      ) : showAddButton ? (
        <button
          type="button"
          className={`podcast-notes-add ${emptyClassName}`}
          aria-label={addButtonLabel}
          title={addButtonLabel}
          onClick={onEditNotes}
        >
          {addButtonContent ?? "＋ 添加备注"}
        </button>
      ) : (
        <p className={readOnlyClassName}>{readOnlyText}</p>
      )}
    </div>
  );
}
